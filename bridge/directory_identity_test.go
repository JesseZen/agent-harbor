package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func mustStat(t *testing.T, path string) *syscall.Stat_t {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("stat_t unavailable for %s", path)
	}
	return st
}

func TestDirectoryIdentityFormat(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	st := mustStat(t, dir)
	got, err := profileDirectory(dir, true)
	if err != nil {
		t.Fatalf("profileDirectory: %v", err)
	}
	obs, err := observedDirectoryIdentity(dir)
	if err != nil {
		t.Fatalf("observedDirectoryIdentity: %v", err)
	}
	if got != obs {
		t.Fatalf("profileDirectory=%q != observedDirectoryIdentity=%q", got, obs)
	}
	suffix := fmt.Sprintf(":%d", st.Ino)
	if !strings.HasSuffix(got, suffix) {
		t.Fatalf("expected inode suffix %q in %q", suffix, got)
	}
	if runtime.GOOS == "darwin" {
		if !strings.HasPrefix(got, "vol:") {
			t.Fatalf("expected macOS volume UUID identity, got %q", got)
		}
		parts := strings.Split(got, ":")
		if len(parts) != 3 || len(parts[1]) != 32 {
			t.Fatalf("expected vol:<32-hex>:<ino>, got %q", got)
		}
		// devfs genuinely lacks ATTR_VOL_UUID and must fall back to ino:<ino>.
		devFile, err := os.Open("/dev")
		if err != nil {
			t.Fatalf("open /dev: %v", err)
		}
		defer devFile.Close()
		devSt := mustStat(t, "/dev")
		devID, err := directoryIdentityFromFD(int(devFile.Fd()), devSt)
		if err != nil {
			t.Fatalf("directoryIdentityFromFD(/dev): %v", err)
		}
		if want := fmt.Sprintf("ino:%d", devSt.Ino); devID != want {
			t.Fatalf("devfs identity = %q, want %q", devID, want)
		}
	}
	if runtime.GOOS == "linux" {
		if !strings.HasPrefix(got, "vol:") && !strings.HasPrefix(got, "fsid:") && !strings.HasPrefix(got, "ino:") {
			t.Fatalf("expected Linux vol/fsid/ino identity, got %q", got)
		}
	}
	// Unexpected kernel errors (e.g. bad fd) must fail closed, never degrade to ino:.
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if badID, err := directoryIdentityFromFD(-1, st); err == nil {
			t.Fatalf("bad fd degraded to %q instead of failing", badID)
		}
	}

	// Search-only (+x, non-readable 0100) project directories remain valid for
	// observedDirectoryIdentity, while profileDirectory still requires +rx.
	searchOnlyDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(searchOnlyDir, 0100); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(searchOnlyDir, 0700)
	if os.Getuid() != 0 {
		if _, err := profileDirectory(searchOnlyDir, false); !errors.Is(err, ErrProfileHome) {
			t.Fatalf("profileDirectory accepted non-readable 0100 dir: %v", err)
		}
	}
	if searchID, err := observedDirectoryIdentity(searchOnlyDir); err != nil || searchID == "" {
		t.Fatalf("observedDirectoryIdentity rejected 0100 project dir: id=%q err=%v", searchID, err)
	}
}

func TestDirectoryIdentityMatches(t *testing.T) {
	vol := "vol:255b6b69ae604b6682e4b8ab876f6940:126864357"
	linuxVol := "vol:255b6b69-ae60-4b66-82e4-b8ab876f6940:126864357"
	fsid := "fsid:0123456789abcdef:126864357"
	ino := "ino:126864357"

	cases := []struct {
		name     string
		recorded string
		current  string
		want     bool
	}{
		{"exact_vol", vol, vol, true},
		{"exact_linux_vol_uuid", linuxVol, linuxVol, true},
		{"exact_fsid", fsid, fsid, true},
		{"exact_ino", ino, ino, true},
		{"different_vol_uuid_same_ino", "vol:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa:126864357", vol, false},
		{"different_linux_vol_uuid_same_ino", "vol:11111111-2222-3333-4444-555555555555:126864357", linuxVol, false},
		{"different_fsid_same_ino", "fsid:fedcba9876543210:126864357", fsid, false},
		{"different_ino_same_vol", "vol:255b6b69ae604b6682e4b8ab876f6940:999999", vol, false},
		{"legacy_dev_shift_to_vol", "16777231:126864357", vol, true},
		{"legacy_dev_shift_to_linux_vol", "66306:126864357", linuxVol, true},
		{"legacy_dev_shift_to_fsid", "42:126864357", fsid, true},
		{"legacy_dev_shift_to_ino", "42:126864357", ino, true},
		{"legacy_replaced_dir_diff_ino", "16777231:126864358", vol, false},
		{"legacy_zero_zero", "0:0", vol, false},
		{"legacy_zero_dev", "0:126864357", vol, false},
		{"legacy_zero_ino", "16777231:0", vol, false},
		{"empty_recorded", "", vol, false},
		{"empty_current", vol, "", false},
		{"zero_exact_rejected", "0:0", "0:0", false},
		{"ino_to_vol_not_legacy", ino, vol, false},
		{"vol_to_ino_not_legacy", vol, ino, false},
		{"malformed_legacy", "abc:126864357", vol, false},
		{"extra_colon_legacy", "1:2:126864357", vol, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := directoryIdentityMatches(tc.recorded, tc.current); got != tc.want {
				t.Fatalf("directoryIdentityMatches(%q, %q) = %v, want %v", tc.recorded, tc.current, got, tc.want)
			}
		})
	}
}

func canonicalProfileFixture(t *testing.T) (harborService, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "state")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	t.Setenv(originalEnvKey, "")
	os.Unsetenv(originalEnvKey)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	return harborService{}, root
}

func TestLegacyDevShiftProfileResolutionAndReplacementDetection(t *testing.T) {
	h, root := canonicalProfileFixture(t)
	p := mustProfile(t, h, "coding")
	homeDir := p.Clients[0].Home
	sqliteDir := p.Clients[0].SQLite
	runtimeDir := p.Clients[0].Runtime

	homeSt := mustStat(t, homeDir)
	sqliteSt := mustStat(t, sqliteDir)
	runtimeSt := mustStat(t, runtimeDir)
	shiftedDev := uint64(homeSt.Dev) + 2

	// Simulate an existing profiles.json written before the fix on an older st_dev.
	profilesPath := filepath.Join(root, "profiles.json")
	raw, err := os.ReadFile(profilesPath)
	if err != nil {
		t.Fatal(err)
	}
	var reg profileRegistry
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	reg.Profiles[0].Clients[0].HomeIdentity = fmt.Sprintf("%d:%d", shiftedDev, homeSt.Ino)
	reg.Profiles[0].Clients[0].SQLiteIdentity = fmt.Sprintf("%d:%d", shiftedDev, sqliteSt.Ino)
	reg.Profiles[0].Clients[0].RuntimeIdentity = fmt.Sprintf("%d:%d", shiftedDev, runtimeSt.Ino)
	encoded, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilesPath, encoded, 0600); err != nil {
		t.Fatal(err)
	}

	// Resolving must succeed across the shifted st_dev and stay read-only.
	env, err := h.ResolveProfileClient(profileClientRequest{Binding: bindingFor(p)})
	if err != nil {
		t.Fatalf("ResolveProfileClient failed after st_dev shift: %v", err)
	}
	if env.Home != homeDir {
		t.Fatalf("unexpected resolved home: %q", env.Home)
	}
	after, err := os.ReadFile(profilesPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(encoded) {
		t.Fatal("ResolveProfileClient mutated profiles.json on read")
	}

	// Replacing the directory in place must still be rejected even for legacy records.
	if err := os.Rename(homeDir, homeDir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(homeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ResolveProfileClient(profileClientRequest{Binding: bindingFor(p)}); !errors.Is(err, ErrProfileIdentity) {
		t.Fatalf("replaced legacy profile directory was not rejected: %v", err)
	}
}

func TestLegacyDevShiftAGYProfileAndSessionRecovery(t *testing.T) {
	h, root := canonicalProfileFixture(t)
	userHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	agyData := filepath.Join(userHome, ".gemini", "antigravity-cli")
	annDir := filepath.Join(agyData, "annotations")
	if err := os.MkdirAll(annDir, 0700); err != nil {
		t.Fatal(err)
	}
	convID := "conv-legacy-dev-shift"
	if err := os.WriteFile(filepath.Join(annDir, convID+".pbtxt"), []byte("title: \"Survives macOS update\"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	binDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	agyBin := filepath.Join(binDir, agyClient)
	if err := writeNativeClientFixture(agyBin, []byte("#!/bin/sh\necho '1.5.17'\n"), 0700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", userHome)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	os.Unsetenv("ANTIGRAVITY_CLI_CONFIG_DIR")
	prevAdmin := setAGYAdminSettingsPaths(nil)
	defer setAGYAdminSettingsPaths(prevAdmin)

	p, err := h.ensureAGYProfile()
	if err != nil {
		t.Fatalf("ensureAGYProfile: %v", err)
	}
	binding, err := bindingOf(p, agyClient)
	if err != nil {
		t.Fatalf("bindingOf: %v", err)
	}

	// Rewrite AGY profile HomeIdentity to legacy shifted st_dev.
	homeSt := mustStat(t, userHome)
	shiftedDev := uint64(homeSt.Dev) + 2
	profilesPath := filepath.Join(root, "profiles.json")
	raw, err := os.ReadFile(profilesPath)
	if err != nil {
		t.Fatal(err)
	}
	var reg profileRegistry
	if err := json.Unmarshal(raw, &reg); err != nil {
		t.Fatal(err)
	}
	reg.Profiles[0].Clients[0].HomeIdentity = fmt.Sprintf("%d:%d", shiftedDev, homeSt.Ino)
	encoded, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilesPath, encoded, 0600); err != nil {
		t.Fatal(err)
	}

	env, err := h.ResolveProfileClient(profileClientRequest{Binding: binding})
	if err != nil {
		t.Fatalf("AGY ResolveProfileClient failed after st_dev shift: %v", err)
	}

	projectSt := mustStat(t, projectDir)
	historySt := mustStat(t, agyData)
	s := session{
		Version:          2,
		ID:               "agy-legacy-1",
		CLI:              agyClient,
		Mode:             "local",
		WorkingDirectory: projectDir,
		Profile:          &binding,
		AGYEnvironment: &agySessionEnvironment{
			Executable:      agyBin,
			ProjectIdentity: fmt.Sprintf("%d:%d", shiftedDev, projectSt.Ino),
			HistoryIdentity: fmt.Sprintf("%d:%d", shiftedDev, historySt.Ino),
		},
	}

	if err := checkAGYEnvironment(s, env); err != nil {
		t.Fatalf("checkAGYEnvironment failed after st_dev shift: %v", err)
	}
	if title := agyAnnotationTitle(s, convID); title != "Survives macOS update" {
		t.Fatalf("agyAnnotationTitle = %q, want %q", title, "Survives macOS update")
	}

	// Replacing the project directory must still fail checkAGYEnvironment.
	if err := os.Rename(projectDir, projectDir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYEnvironment(s, env); err == nil || !strings.Contains(err.Error(), "project was replaced") {
		t.Fatalf("replaced project directory was not rejected: %v", err)
	}
}
