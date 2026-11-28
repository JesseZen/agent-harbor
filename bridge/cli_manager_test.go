package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func buildNativeStub(t *testing.T, dest, versionOut, helpOut, appHelpOut string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "main.go")
	code := fmt.Sprintf(`package main
import (
	"fmt"
	"os"
)
func main() {
	if len(os.Args) >= 2 && os.Args[1] == "--version" {
		fmt.Println(%q)
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "--help" {
		fmt.Println(%q)
		return
	}
	if len(os.Args) >= 3 && os.Args[1] == "app-server" && os.Args[2] == "--help" {
		fmt.Println(%q)
		return
	}
	fmt.Println(%q)
}
`, versionOut, helpOut, appHelpOut, versionOut)
	if err := os.WriteFile(src, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", dest, src)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build stub %s: %v\n%s", dest, err, string(out))
	}
}

func makeTarGzBytes(t *testing.T, entries []struct {
	Name     string
	Body     []byte
	Mode     int64
	Typeflag byte
	Linkname string
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.Typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		mode := e.Mode
		if mode == 0 {
			mode = 0755
		}
		hdr := &tar.Header{
			Name:     e.Name,
			Mode:     mode,
			Size:     int64(len(e.Body)),
			Typeflag: tf,
			Linkname: e.Linkname,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg {
			if _, err := tw.Write(e.Body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSemverParseAndComparison(t *testing.T) {
	cases := []struct {
		cur, lat string
		want     bool
	}{
		{"0.169.0", "0.172.0", true},
		{"0.172.0", "0.172.0", false},
		{"0.172.0", "0.169.0", false},
		{"0.172.0", "0.173.0-preview.1", false}, // stable should not prompt prerelease
		{"0.172.0-rc.1", "0.172.0", true},
		{"2.1.89", "2.1.331", true},
		{"1.19.6", "2.4.1", true},
	}
	for _, tc := range cases {
		if got := isNewerVersion(tc.cur, tc.lat); got != tc.want {
			t.Fatalf("isNewerVersion(%q, %q) = %v, want %v", tc.cur, tc.lat, got, tc.want)
		}
	}
	// Verify v-prefixed outputs observed in real CLIs/tags.
	for input, want := range map[string]string{
		"opencode v2.3.0":       "2.3.0",
		"rust-v0.172.0":         "0.172.0",
		"v1.6.1":                "1.6.1",
		"2.1.322 (Claude Code)": "2.1.322",
	} {
		if got := parseSemver(input).String(); got != want {
			t.Fatalf("parseSemver(%q) = %q, want %q", input, got, want)
		}
	}
	// Verify Homebrew Node global npm packages classify as npm while Cellar classifies as Homebrew.
	if src, _ := classifyInstallSource("/opt/homebrew/bin/pi", "/opt/homebrew/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js"); src != cliSourceNPM {
		t.Fatalf("expected npm for /opt/homebrew/lib/node_modules, got %q", src)
	}
	if src, _ := classifyInstallSource("/opt/homebrew/bin/gemini", "/opt/homebrew/Cellar/gemini-cli/0.32.1/libexec/lib/node_modules/@google/gemini-cli/dist/index.js"); src != cliSourceHomebrew {
		t.Fatalf("expected homebrew for /opt/homebrew/Cellar, got %q", src)
	}
}

func TestCLIProbeCapabilitiesAndSources(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	binDir := filepath.Join(t.TempDir(), "bin")

	// 1. Full-capability Codex binary
	codexBin := filepath.Join(binDir, "codex")
	buildNativeStub(t, codexBin, "codex-cli 0.172.0", "usage: codex [--remote URL] [--no-daemon]", "usage: codex app-server [--listen ADDR]")

	// 2. Claude script stub (simulating Homebrew path)
	brewDir := filepath.Join(t.TempDir(), "homebrew", "Caskroom", "claude-code", "2.1.331")
	if err := os.MkdirAll(brewDir, 0700); err != nil {
		t.Fatal(err)
	}
	claudeReal := filepath.Join(brewDir, "claude")
	if err := os.WriteFile(claudeReal, []byte("#!/bin/sh\necho '2.1.331 (Claude Code)'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(claudeReal, filepath.Join(binDir, "claude")); err != nil {
		t.Fatal(err)
	}

	// 3. Deprecated Pi npm stub
	piPkgDir := filepath.Join(t.TempDir(), "node_modules", "@mariozechner", "pi-coding-agent")
	if err := os.MkdirAll(filepath.Join(piPkgDir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piPkgDir, "package.json"), []byte(`{"name":"@mariozechner/pi-coding-agent"}`), 0600); err != nil {
		t.Fatal(err)
	}
	piReal := filepath.Join(piPkgDir, "bin", "pi")
	if err := os.WriteFile(piReal, []byte("#!/bin/sh\necho '0.73.1'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(piReal, filepath.Join(binDir, "pi")); err != nil {
		t.Fatal(err)
	}

	// 4. OpenCode V1 stub
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte("#!/bin/sh\necho 'opencode 1.19.6'\n"), 0700); err != nil {
		t.Fatal(err)
	}

	env := []string{"PATH=" + binDir}
	all := probeAllCLIClients(context.Background(), env)
	if len(all) != 5 {
		t.Fatalf("expected 5 clients, got %d", len(all))
	}

	byID := map[string]cliStatus{}
	for _, st := range all {
		byID[st.ID] = st
	}

	codex := byID["codex"]
	if !codex.Installed || codex.Compatibility != cliCompatCompatible || codex.Version != "0.172.0" || codex.Capabilities == nil || !codex.Capabilities.AppServer || !codex.Capabilities.RemoteSocket || !codex.Capabilities.NoDaemon {
		t.Fatalf("unexpected codex probe: %+v", codex)
	}
	if len(codex.SHA256) != 64 {
		t.Fatalf("expected sha256 digest, got %q", codex.SHA256)
	}

	claude := byID["claude"]
	if !claude.Installed || claude.Source != cliSourceHomebrew || claude.Version != "2.1.331" || claude.Compatibility != cliCompatCompatible {
		t.Fatalf("unexpected claude probe: %+v", claude)
	}

	pi := byID["pi"]
	if !pi.Installed || pi.Compatibility != cliCompatLimited || !strings.Contains(pi.Warning, "@mariozechner/pi-coding-agent") {
		t.Fatalf("expected deprecated Pi warning, got %+v", pi)
	}

	gemini := byID["gemini"]
	if gemini.Installed || gemini.Compatibility != cliCompatMissing {
		t.Fatalf("expected missing gemini, got %+v", gemini)
	}

	oc := byID["opencode"]
	if !oc.Installed || oc.Compatibility != cliCompatLimited || !strings.Contains(oc.Warning, "V1") {
		t.Fatalf("expected OpenCode V1 warning, got %+v", oc)
	}

	// Limited Codex missing app-server --listen
	limitedDir := filepath.Join(t.TempDir(), "limited-bin")
	buildNativeStub(t, filepath.Join(limitedDir, "codex"), "codex-cli 0.90.0", "usage: codex", "unknown command")
	lim, err := probeCLIClient(context.Background(), "codex", []string{"PATH=" + limitedDir})
	if err != nil {
		t.Fatal(err)
	}
	if lim.Compatibility != cliCompatLimited || !strings.Contains(lim.Warning, "app-server") {
		t.Fatalf("expected limited codex warning, got %+v", lim)
	}
}

func TestCLICustomPathOverrideAndFailClosed(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)

	pathDir := filepath.Join(t.TempDir(), "path-bin")
	buildNativeStub(t, filepath.Join(pathDir, "codex"), "codex-cli 0.172.0", "--remote --no-daemon", "--listen")

	customDir := filepath.Join(t.TempDir(), "custom-bin")
	customBin := filepath.Join(customDir, "codex")
	buildNativeStub(t, customBin, "codex-cli 0.169.0", "--remote --no-daemon", "--listen")
	t.Setenv("PATH", pathDir)

	// Reject relative path and non-native shell wrapper
	if _, err := setCLICustomPath(context.Background(), "codex", "relative/codex"); err == nil {
		t.Fatal("accepted relative custom path")
	}
	badWrapper := filepath.Join(customDir, "bad-codex")
	if err := os.WriteFile(badWrapper, []byte("#!/bin/sh\necho codex-cli 0.169.0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := setCLICustomPath(context.Background(), "codex", badWrapper); err == nil {
		t.Fatal("accepted shell wrapper for codex custom path")
	}

	// Set valid custom path -> overrides PATH everywhere
	st, err := setCLICustomPath(context.Background(), "codex", customBin)
	if err != nil {
		t.Fatalf("setCLICustomPath failed: %v", err)
	}
	if st.Source != cliSourceCustom || st.Version != "0.169.0" || st.CustomPath != customBin {
		t.Fatalf("unexpected custom status: %+v", st)
	}
	gotPath, err := nativeCodexPath()
	if err != nil || gotPath != customBin {
		t.Fatalf("nativeCodexPath did not honor custom path: got %q err %v", gotPath, err)
	}
	gotProf, err := profileAccountCodex(profileClientEnvironment{Environment: []string{"PATH=" + pathDir}})
	if err != nil || gotProf != customBin {
		t.Fatalf("profileAccountCodex did not honor custom path: got %q err %v", gotProf, err)
	}

	// Fail closed if custom binary disappears (must NOT silently fall back to PATH!)
	if err := os.Remove(customBin); err != nil {
		t.Fatal(err)
	}
	if _, err := nativeCodexPath(); err == nil {
		t.Fatal("missing custom path silently fell back to PATH")
	}
	broken, err := probeCLIClient(context.Background(), "codex", os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	if broken.Compatibility != cliCompatUnsupported || broken.Error == "" {
		t.Fatalf("expected fail-closed unsupported status, got %+v", broken)
	}

	// Clearing custom path restores PATH
	cleared, err := clearCLICustomPath(context.Background(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	if cleared.CustomPath != "" || cleared.Version != "0.172.0" || cleared.Source == cliSourceCustom {
		t.Fatalf("clearing custom path did not restore PATH: %+v", cleared)
	}
}

func TestCLICheckUpdatesAndCacheTTL(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	binDir := filepath.Join(t.TempDir(), "bin")
	buildNativeStub(t, filepath.Join(binDir, "codex"), "codex-cli 0.170.0", "--remote --no-daemon", "--listen")

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/codex/channels/latest":
			_, _ = w.Write([]byte(`{"version":"0.175.0"}`))
		case "/claude/latest":
			_, _ = w.Write([]byte("2.2.0\n"))
		case "/pi/releases/latest":
			_, _ = w.Write([]byte(`{"version":"1.7.0"}`))
		default:
			_, _ = w.Write([]byte(`{"version":"9.9.9"}`))
		}
	}))
	defer srv.Close()

	t.Setenv("AGENT_HARBOR_CODEX_RELEASE_BASE", srv.URL+"/codex")
	t.Setenv("AGENT_HARBOR_CLAUDE_CDN_BASE", srv.URL+"/claude")
	t.Setenv("AGENT_HARBOR_PI_RELEASE_BASE", srv.URL+"/pi")
	t.Setenv("AGENT_HARBOR_NPM_REGISTRY_BASE", srv.URL+"/npm")

	env := []string{"PATH=" + binDir}
	res1, err := checkCLIUpdates(context.Background(), "codex", env, false)
	if err != nil || len(res1) != 1 {
		t.Fatalf("checkCLIUpdates failed: %v %+v", err, res1)
	}
	if !res1[0].UpdateAvailable || res1[0].LatestVersion != "0.175.0" {
		t.Fatalf("expected update to 0.175.0, got %+v", res1[0])
	}
	firstHits := hits.Load()
	if firstHits != 1 {
		t.Fatalf("expected 1 upstream hit, got %d", firstHits)
	}

	// Second call with force=false uses cache (0 new HTTP hits)
	res2, err := checkCLIUpdates(context.Background(), "codex", env, false)
	if err != nil || !res2[0].UpdateAvailable {
		t.Fatalf("cached check failed: %v %+v", err, res2)
	}
	if hits.Load() != firstHits {
		t.Fatalf("cache was not reused: hits=%d", hits.Load())
	}

	// Force=true bypasses cache
	if _, err := checkCLIUpdates(context.Background(), "codex", env, true); err != nil {
		t.Fatal(err)
	}
	if hits.Load() <= firstHits {
		t.Fatalf("force check did not hit upstream: hits=%d", hits.Load())
	}
}

func TestSafeExtractTarGzRejectsTraversalAndEscapingSymlink(t *testing.T) {
	badArchives := []struct {
		name  string
		bytes []byte
	}{
		{
			name: "dotdot",
			bytes: makeTarGzBytes(t, []struct {
				Name     string
				Body     []byte
				Mode     int64
				Typeflag byte
				Linkname string
			}{{Name: "../escape.txt", Body: []byte("bad")}}),
		},
		{
			name: "abs",
			bytes: makeTarGzBytes(t, []struct {
				Name     string
				Body     []byte
				Mode     int64
				Typeflag byte
				Linkname string
			}{{Name: "/etc/evil", Body: []byte("bad")}}),
		},
		{
			name: "symlink-escape",
			bytes: makeTarGzBytes(t, []struct {
				Name     string
				Body     []byte
				Mode     int64
				Typeflag byte
				Linkname string
			}{{Name: "sub/link", Typeflag: tar.TypeSymlink, Linkname: "../../../etc/passwd"}}),
		},
		{
			name: "chained-symlink-parent-traversal",
			bytes: makeTarGzBytes(t, []struct {
				Name     string
				Body     []byte
				Mode     int64
				Typeflag byte
				Linkname string
			}{
				{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "sub"},
				{Name: "a/evil.txt", Body: []byte("pwn")},
			}),
		},
	}
	for _, tc := range badArchives {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), tc.name+".tar.gz")
			if err := os.WriteFile(p, tc.bytes, 0600); err != nil {
				t.Fatal(err)
			}
			if err := safeExtractTarGz(p, t.TempDir()); err == nil {
				t.Fatalf("expected error for unsafe archive %s", tc.name)
			}
		})
	}
}

func TestCLIManagedInstallAtomicSwapAndCrossPlatformDownload(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	cacheDir := filepath.Join(t.TempDir(), "xdg-cache")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	hostTriple, err := codexTargetTriple(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	crossOS, crossArch := "linux", "amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		crossOS, crossArch = "darwin", "arm64"
	}
	crossTriple, err := codexTargetTriple(crossOS, crossArch)
	if err != nil {
		t.Fatal(err)
	}
	stubV1 := filepath.Join(t.TempDir(), "codex-v1")
	stubV2 := filepath.Join(t.TempDir(), "codex-v2")
	stubV3 := filepath.Join(t.TempDir(), "codex-v3")
	buildNativeStub(t, stubV1, "codex-cli 0.172.0", "--remote --no-daemon", "--listen")
	buildNativeStub(t, stubV2, "codex-cli 0.174.0", "--remote --no-daemon", "--listen")
	buildNativeStub(t, stubV3, "codex-cli 0.175.0", "--remote --no-daemon", "--listen")
	t.Setenv("PATH", "") // No system Codex on PATH at all!
	b1, _ := os.ReadFile(stubV1)
	b2, _ := os.ReadFile(stubV2)
	b3, _ := os.ReadFile(stubV3)

	tarV1 := makeTarGzBytes(t, []struct {
		Name     string
		Body     []byte
		Mode     int64
		Typeflag byte
		Linkname string
	}{{Name: "codex-package/bin/codex", Body: b1, Mode: 0755}})
	tarV2 := makeTarGzBytes(t, []struct {
		Name     string
		Body     []byte
		Mode     int64
		Typeflag byte
		Linkname string
	}{{Name: "codex-package/bin/codex", Body: b2, Mode: 0755}})
	tarV3 := makeTarGzBytes(t, []struct {
		Name     string
		Body     []byte
		Mode     int64
		Typeflag byte
		Linkname string
	}{{Name: "codex-package/bin/codex", Body: b3, Mode: 0755}})
	tarCross := makeTarGzBytes(t, []struct {
		Name     string
		Body     []byte
		Mode     int64
		Typeflag byte
		Linkname string
	}{{Name: "codex", Body: []byte("\x7fELFdummy-cross-binary"), Mode: 0755}})

	shaHex := func(data []byte) string {
		s := sha256.Sum256(data)
		return hex.EncodeToString(s[:])
	}

	var currentRelease atomic.Value
	currentRelease.Store("0.172.0")
	var corruptChecksum atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := currentRelease.Load().(string)
		switch r.URL.Path {
		case "/codex/channels/latest":
			_, _ = fmt.Fprintf(w, `{"version":%q}`, rel)
		case fmt.Sprintf("/codex/releases/%s/codex-package_SHA256SUMS", rel):
			payload := tarV1
			if rel == "0.174.0" {
				payload = tarV2
			} else if rel == "0.175.0" {
				payload = tarV3
			}
			hostSum := shaHex(payload)
			if corruptChecksum.Load() {
				hostSum = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, "%s  codex-package-%s.tar.gz\n%s  codex-package-%s.tar.gz\n",
				hostSum, hostTriple, shaHex(tarCross), crossTriple)
		case fmt.Sprintf("/codex/releases/0.172.0/codex-package-%s.tar.gz", hostTriple):
			_, _ = w.Write(tarV1)
		case fmt.Sprintf("/codex/releases/0.174.0/codex-package-%s.tar.gz", hostTriple):
			_, _ = w.Write(tarV2)
		case fmt.Sprintf("/codex/releases/0.175.0/codex-package-%s.tar.gz", hostTriple):
			_, _ = w.Write(tarV3)
		case fmt.Sprintf("/codex/releases/%s/codex-package-%s.tar.gz", rel, crossTriple):
			_, _ = w.Write(tarCross)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("AGENT_HARBOR_CODEX_RELEASE_BASE", srv.URL+"/codex")

	// 1. Checksum mismatch must fail cleanly
	corruptChecksum.Store(true)
	if _, err := installManagedCLI(context.Background(), "codex"); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	corruptChecksum.Store(false)

	// 2. Install managed v0.172.0 on a system with empty PATH
	st1, err := installManagedCLI(context.Background(), "codex")
	if err != nil {
		t.Fatalf("installManagedCLI v1 failed: %v", err)
	}
	if !st1.Installed || st1.Source != cliSourceManaged || st1.Version != "0.172.0" || st1.Compatibility != cliCompatCompatible {
		t.Fatalf("unexpected managed v1 status: %+v", st1)
	}
	// Verify nativeCodexPath pins the immutable releases/<token>/codex path
	gotBin, err := nativeCodexPath()
	if err != nil || !strings.Contains(filepath.ToSlash(gotBin), "/cli-bin/codex/releases/") || filepath.Base(gotBin) != "codex" {
		t.Fatalf("nativeCodexPath did not pin immutable release binary: %q %v", gotBin, err)
	}

	// Hold a live-session in-use lock on V1 across two updates (V2 + V3): V1 must NOT be pruned while locked.
	releaseV1Lock := acquireManagedReleaseUseLock(gotBin)
	v1ReleaseDir := filepath.Dir(gotBin)

	// 3. Upgrade to v0.174.0 -> atomic symlink swap creates previous/ backup
	currentRelease.Store("0.174.0")
	st2, err := installManagedCLI(context.Background(), "codex")
	if err != nil {
		t.Fatalf("installManagedCLI v2 failed: %v", err)
	}
	if st2.Version != "0.174.0" || st2.Source != cliSourceManaged {
		t.Fatalf("unexpected managed v2 status: %+v", st2)
	}
	if _, err := os.Stat(filepath.Join(home, "cli-bin", "codex", "previous", "codex")); err != nil {
		t.Fatalf("previous backup missing after atomic swap: %v", err)
	}

	// 4. Upgrade to v0.175.0 while V1 is still locked -> V1 release dir MUST survive pruning!
	currentRelease.Store("0.175.0")
	if _, err := installManagedCLI(context.Background(), "codex"); err != nil {
		t.Fatalf("installManagedCLI v3 failed: %v", err)
	}
	if _, err := os.Stat(v1ReleaseDir); err != nil {
		t.Fatalf("locked live-session release dir was pruned prematurely: %v", err)
	}
	releaseV1Lock()

	// 5. Cross-platform download for SSH upload (guaranteed non-host target) + cache hit
	art1, err := cliDownloadPackage(context.Background(), "codex", crossOS, crossArch)
	if err != nil {
		t.Fatalf("cross-platform download failed: %v", err)
	}
	if art1.OS != crossOS || art1.Arch != crossArch || art1.Cached || art1.SHA256 != shaHex(tarCross) {
		t.Fatalf("unexpected artifact: %+v", art1)
	}
	art2, err := cliDownloadPackage(context.Background(), "codex", crossOS, crossArch)
	if err != nil || !art2.Cached || art2.ArchivePath != art1.ArchivePath {
		t.Fatalf("expected cache hit on second download: %+v %v", art2, err)
	}

	// 6. Offline verified import via --state + --from-archive + --sha256
	remoteState := filepath.Join(t.TempDir(), "remote-state")
	archiveFile := filepath.Join(t.TempDir(), "uploaded-codex.tar.gz")
	if err := os.WriteFile(archiveFile, tarV2, 0600); err != nil {
		t.Fatal(err)
	}
	// Wrong SHA must fail
	if err := cliCommand([]string{"install", "codex", "--state", remoteState, "--from-archive", archiveFile, "--sha256", strings.Repeat("f", 64)}); err == nil {
		t.Fatal("accepted wrong sha256 on --from-archive")
	}
	// Correct SHA installs into explicit remoteState
	if err := cliCommand([]string{"install", "codex", "--state", remoteState, "--from-archive", archiveFile, "--sha256", shaHex(tarV2)}); err != nil {
		t.Fatalf("--from-archive install failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(remoteState, "cli-bin", "codex", "current", "codex")); err != nil {
		t.Fatalf("remote state managed binary missing: %v", err)
	}
}

func TestCLISubcommandJSONOutput(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	binDir := filepath.Join(t.TempDir(), "bin")
	buildNativeStub(t, filepath.Join(binDir, "codex"), "codex-cli 0.172.0", "--remote --no-daemon", "--listen")
	t.Setenv("PATH", binDir)

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	cmdErr := cliCommand([]string{"probe", "codex", "--json"})
	_ = w.Close()
	os.Stdout = oldStdout
	if cmdErr != nil {
		t.Fatalf("cli probe codex --json failed: %v", cmdErr)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	var st cliStatus
	if err := json.Unmarshal(buf.Bytes(), &st); err != nil {
		t.Fatalf("invalid json output %q: %v", buf.String(), err)
	}
	if st.ID != "codex" || st.Version != "0.172.0" || st.Compatibility != cliCompatCompatible {
		t.Fatalf("unexpected probe JSON: %+v", st)
	}

	// Update without --yes must refuse cleanly
	if err := cliCommand([]string{"update", "codex"}); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes confirmation error, got %v", err)
	}
}

func TestCLICorruptedStateFailsClosedAndNeverOverwrites(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	if err := ensureHome(home); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(t.TempDir(), "bin")
	codexBin := filepath.Join(binDir, "codex")
	buildNativeStub(t, codexBin, "codex-cli 0.172.0", "--remote --no-daemon", "--listen")
	t.Setenv("PATH", binDir)

	corrupt := []byte("{corrupt json")
	if err := os.WriteFile(cliStatePath(home), corrupt, 0600); err != nil {
		t.Fatal(err)
	}

	// Resolution must fail closed instead of falling back to PATH.
	if _, err := nativeCodexPath(); err == nil {
		t.Fatal("corrupted cli-clients.json fell back to PATH")
	}
	// Mutations must refuse to overwrite unreadable state.
	if _, err := setCLICustomPath(context.Background(), "codex", codexBin); err == nil {
		t.Fatal("setCLICustomPath overwrote unreadable cli-clients.json")
	}
	if _, err := clearCLICustomPath(context.Background(), "codex"); err == nil {
		t.Fatal("clearCLICustomPath overwrote unreadable cli-clients.json")
	}
	after, err := os.ReadFile(cliStatePath(home))
	if err != nil || !bytes.Equal(after, corrupt) {
		t.Fatalf("corrupted state file was mutated: %q err=%v", string(after), err)
	}
}

func TestCLIConcurrentUpdateCheckFailureHasNoRaceAndStatusCheckForcesRefresh(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	binDir := filepath.Join(t.TempDir(), "bin")
	buildNativeStub(t, filepath.Join(binDir, "codex"), "codex-cli 0.170.0", "--remote --no-daemon", "--listen")
	t.Setenv("PATH", binDir)

	var hits atomic.Int32
	var failUpstream atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if failUpstream.Load() {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/codex/channels/latest":
			_, _ = w.Write([]byte(`{"version":"0.176.0"}`))
		case "/claude/latest":
			_, _ = w.Write([]byte("2.2.0\n"))
		case "/pi/releases/latest":
			_, _ = w.Write([]byte(`{"version":"1.7.0"}`))
		default:
			_, _ = w.Write([]byte(`{"version":"9.9.9"}`))
		}
	}))
	defer srv.Close()

	t.Setenv("AGENT_HARBOR_CODEX_RELEASE_BASE", srv.URL+"/codex")
	t.Setenv("AGENT_HARBOR_CLAUDE_CDN_BASE", srv.URL+"/claude")
	t.Setenv("AGENT_HARBOR_PI_RELEASE_BASE", srv.URL+"/pi")
	t.Setenv("AGENT_HARBOR_NPM_REGISTRY_BASE", srv.URL+"/npm")

	// Seed cache across all clients, then force concurrent failing checks under -race.
	if _, err := checkCLIUpdates(context.Background(), "", os.Environ(), true); err != nil {
		t.Fatal(err)
	}
	failUpstream.Store(true)
	res, err := checkCLIUpdates(context.Background(), "", os.Environ(), true)
	if err != nil {
		t.Fatal(err)
	}
	// Cached latest version should be preserved on offline failure without racing.
	for _, st := range res {
		if st.ID == "codex" && (st.LatestVersion != "0.176.0" || st.CheckError == "") {
			t.Fatalf("expected retained latest + check error, got %+v", st)
		}
	}

	// Verify `cli status codex --check --json` forces a fresh upstream hit even when cached.
	failUpstream.Store(false)
	if _, err := checkCLIUpdates(context.Background(), "codex", os.Environ(), true); err != nil {
		t.Fatal(err)
	}
	before := hits.Load()
	oldStdout := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	err = cliCommand([]string{"status", "codex", "--check", "--json"})
	_ = w.Close()
	os.Stdout = oldStdout
	_, _ = io.ReadAll(r)
	if err != nil {
		t.Fatalf("cli status --check failed: %v", err)
	}
	if hits.Load() <= before {
		t.Fatalf("cli status --check did not force fresh upstream check (before=%d after=%d)", before, hits.Load())
	}
}

func TestNeutralClientLaunchHonorsCustomPathOverride(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	customDir := filepath.Join(t.TempDir(), "custom-claude")
	customBin := filepath.Join(customDir, "claude")
	buildNativeStub(t, customBin, "2.1.331 (Claude Code)", "", "")

	if _, err := setCLICustomPath(context.Background(), "claude", customBin); err != nil {
		t.Fatalf("setCLICustomPath claude failed: %v", err)
	}
	got, err := resolveNeutralCLIBinary("claude", "claude", []string{"PATH="})
	if err != nil || got != customBin {
		t.Fatalf("resolveNeutralCLIBinary did not honor custom path: got %q err %v", got, err)
	}
	// Herdr canonical target with Available=false must still be ready when Harbor has custom/managed Claude.
	cap := clientCapability{Target: "claude", Command: "claude", Available: false}
	if !cap.nativeExecutableReady() {
		t.Fatal("managed/custom Claude should satisfy nativeExecutableReady when Herdr target is canonical")
	}

	// Non-Codex script/Node wrapper (e.g. Pi) custom path must also launch cleanly via resolveNeutralCLIBinary.
	piScript := filepath.Join(t.TempDir(), "custom-pi", "pi")
	if err := os.MkdirAll(filepath.Dir(piScript), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(piScript, []byte("#!/bin/sh\necho '1.6.1'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := setCLICustomPath(context.Background(), "pi", piScript); err != nil {
		t.Fatalf("setCLICustomPath pi script failed: %v", err)
	}
	gotPi, err := resolveNeutralCLIBinary("pi", "pi", []string{"PATH="})
	if err != nil || gotPi != piScript {
		t.Fatalf("resolveNeutralCLIBinary rejected valid script custom path: got %q err %v", gotPi, err)
	}
	if !(clientCapability{Target: "pi", Command: "pi", Available: false}).nativeExecutableReady() {
		t.Fatal("custom script Pi should satisfy nativeExecutableReady")
	}
}

func TestNativeExecutableRejectsFIFOAndReviewedUpdateRejectsDrift(t *testing.T) {
	// Executable FIFO must return false immediately without blocking.
	fifo := filepath.Join(t.TempDir(), "codex-fifo")
	if err := syscall.Mkfifo(fifo, 0755); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	if nativeExecutable(fifo) {
		t.Fatal("FIFO accepted as native executable")
	}

	// Reviewed update plan must fail closed if client source/command changed before execution.
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	brewDir := filepath.Join(t.TempDir(), "homebrew", "Caskroom", "codex", "0.172.0")
	codexBin := filepath.Join(brewDir, "codex")
	buildNativeStub(t, codexBin, "codex-cli 0.172.0", "--remote --no-daemon", "--listen")
	t.Setenv("PATH", brewDir)

	reviewedPlan := cliUpdatePlan{
		ClientID:   "codex",
		ClientName: "Codex",
		Source:     cliSourceNPM,
		Method:     "command",
		Command:    []string{"npm", "install", "-g", "@openai/codex@latest"},
	}
	if _, _, err := executeReviewedCLIUpdate(context.Background(), reviewedPlan); err == nil || !strings.Contains(err.Error(), "changed since confirmation") {
		t.Fatalf("expected drift rejection error, got %v", err)
	}
}

func TestGenericCLIAutoInferenceAndCustomClient(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}

	// 1. Unknown npm CLI ("t3code") — zero hardcoded Go adapter!
	t3PkgDir := filepath.Join(t.TempDir(), "lib", "node_modules", "@t3", "t3code")
	if err := os.MkdirAll(filepath.Join(t3PkgDir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(t3PkgDir, "package.json"), []byte(`{"name":"@t3/t3code"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t3Real := filepath.Join(t3PkgDir, "bin", "t3code")
	if err := os.WriteFile(t3Real, []byte("#!/bin/sh\necho 't3code v1.2.3'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t3Link := filepath.Join(binDir, "t3code")
	if err := os.Symlink(t3Real, t3Link); err != nil {
		t.Fatal(err)
	}

	// 2. Unknown Homebrew Cellar CLI ("agy")
	agyDir := filepath.Join(t.TempDir(), "homebrew", "Cellar", "agy-cli", "0.5.0", "bin")
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	agyReal := filepath.Join(agyDir, "agy")
	if err := os.WriteFile(agyReal, []byte("#!/bin/sh\necho 'agy 0.5.0'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	agyLink := filepath.Join(binDir, "agy")
	if err := os.Symlink(agyReal, agyLink); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/npm/@t3/t3code/latest" {
			_, _ = w.Write([]byte(`{"version":"1.3.0"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv("AGENT_HARBOR_NPM_REGISTRY_BASE", srv.URL+"/npm")
	t.Setenv("PATH", binDir)

	// Probe unknown npm CLI directly via generic auto-inference.
	t3St, err := probeCLIClient(context.Background(), "t3code", []string{"PATH=" + binDir})
	if err != nil {
		t.Fatalf("probeCLIClient t3code failed: %v", err)
	}
	if !t3St.Installed || t3St.Source != cliSourceNPM || t3St.NPMPackage != "@t3/t3code" || t3St.Version != "1.2.3" {
		t.Fatalf("unexpected auto-inferred npm CLI: %+v", t3St)
	}
	if t3St.UpdateCommand != "npm install -g @t3/t3code@latest" {
		t.Fatalf("unexpected auto-inferred npm update cmd: %q", t3St.UpdateCommand)
	}
	// Verify Unicode path with multi-byte lowercasing shift never panics pathSegmentAfter.
	uniPath := "/" + strings.Repeat("Ⱥ", 40) + "/Cellar/foo-cli/1.0.0/bin/foo"
	if got := pathSegmentAfter(uniPath, "/cellar/"); got != "foo-cli" {
		t.Fatalf("pathSegmentAfter on multi-byte Unicode path = %q, want foo-cli", got)
	}
	checked, err := checkCLIUpdates(context.Background(), "t3code", []string{"PATH=" + binDir}, true)
	if err != nil || len(checked) != 1 || !checked[0].UpdateAvailable || checked[0].LatestVersion != "1.3.0" {
		t.Fatalf("expected auto-inferred npm latest check 1.3.0, got %+v err=%v", checked, err)
	}

	// Probe unknown Homebrew Cellar CLI directly via generic auto-inference.
	agySt, err := probeCLIClient(context.Background(), "agy", []string{"PATH=" + binDir})
	if err != nil {
		t.Fatalf("probeCLIClient agy failed: %v", err)
	}
	if !agySt.Installed || agySt.Source != cliSourceHomebrew || agySt.BrewFormula != "agy-cli" || agySt.UpdateCommand != "brew upgrade agy-cli" {
		t.Fatalf("unexpected auto-inferred brew CLI: %+v", agySt)
	}

	// Registering a custom path for a brand-new CLI persists it so discoverCLIAdapters includes it.
	if _, err := setCLICustomPath(context.Background(), "t3code", t3Real); err != nil {
		t.Fatalf("setCLICustomPath for new generic CLI failed: %v", err)
	}
	found := false
	for _, a := range discoverCLIAdapters() {
		if a.id() == "t3code" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("discoverCLIAdapters did not include user-registered t3code client")
	}
}

func TestCLIUpdateJobLifecycleAndCancellation(t *testing.T) {
	home := filepath.Join(t.TempDir(), "bridge-home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	// Ensure no managed Herdr socket is accidentally inherited so we test in-process runner deterministically.
	t.Setenv("HERDR_SOCKET", "")
	t.Setenv("AGENT_HARBOR_HERDR_BIN", "/nonexistent/herdr")

	// 1. Streaming command job succeeds and captures \r and \n output lines.
	fakeClaudeDir := filepath.Join(t.TempDir(), "standalone", ".local", "share", "claude", "versions", "2.1.1")
	if err := os.MkdirAll(fakeClaudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	fakeClaude := filepath.Join(fakeClaudeDir, "claude")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "2.1.1 (Claude Code)"
  exit 0
fi
if [ "$1" = "update" ]; then
  printf "Checking channel...\rDownloading 50%%\rDownloading 100%%\n"
  awk 'BEGIN{for(i=0;i<80000;i++) printf "x"; printf "\n"}'
  echo "Updated claude cleanly"
  exit 0
fi
`
	if err := os.WriteFile(fakeClaude, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeClaudeDir+":"+os.Getenv("PATH"))

	st, err := probeCLIClient(context.Background(), "claude", os.Environ())
	if err != nil {
		t.Fatalf("probe fake claude: %v", err)
	}
	plan, err := buildCLIUpdatePlan(st, false)
	if err != nil {
		t.Fatalf("buildCLIUpdatePlan: %v", err)
	}
	job, err := startCLIUpdateJob(context.Background(), plan)
	if err != nil {
		t.Fatalf("startCLIUpdateJob: %v", err)
	}
	if job.JobID == "" {
		t.Fatal("missing job ID")
	}

	deadline := time.Now().Add(10 * time.Second)
	var finalJob cliUpdateJob
	for time.Now().Before(deadline) {
		if cur, ok := readCLIUpdateJob(home, "claude"); ok && cur.Status != cliJobStatusRunning {
			finalJob = cur
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finalJob.Status != cliJobStatusSucceeded {
		t.Fatalf("expected succeeded job, got %+v", finalJob)
	}
	joinedLogs := strings.Join(finalJob.LogTail, "\n")
	if !strings.Contains(joinedLogs, "Downloading 100%") || !strings.Contains(joinedLogs, "Updated claude cleanly") {
		t.Fatalf("missing streamed output in LogTail: %q", joinedLogs)
	}
	if finalJob.Percent != 100 {
		t.Fatalf("expected streamed percentage 100%%, got %d", finalJob.Percent)
	}

	// 2. Cancellation cleanly terminates a long-running child process group.
	slowScript := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "2.1.1 (Claude Code)"
  exit 0
fi
echo "Starting slow update"
sleep 30
`
	if err := os.WriteFile(fakeClaude, []byte(slowScript), 0700); err != nil {
		t.Fatal(err)
	}
	job2, err := startCLIUpdateJob(context.Background(), plan)
	if err != nil {
		t.Fatalf("startCLIUpdateJob slow: %v", err)
	}
	// Wait until ChildPGID is recorded.
	var childPGID int
	waitPID := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitPID) {
		if cur, ok := readCLIUpdateJob(home, "claude"); ok && cur.ChildPGID > 1 {
			childPGID = cur.ChildPGID
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if childPGID <= 1 {
		t.Fatalf("ChildPGID not recorded for slow job %+v", job2)
	}
	cancelled, err := cancelCLIUpdateJob("claude", job2.JobID)
	if err != nil {
		t.Fatalf("cancelCLIUpdateJob: %v", err)
	}
	if cancelled.Status != cliJobStatusCancelled {
		t.Fatalf("expected cancelled status, got %+v", cancelled)
	}
	// Verify child process group actually exited.
	waitDead := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitDead) && processGroupAlive(childPGID) {
		time.Sleep(50 * time.Millisecond)
	}
	if processGroupAlive(childPGID) {
		t.Fatalf("child PGID %d still alive after cancellation", childPGID)
	}

	// 3. Stale dead-PID reconciliation transitions orphaned running job to failed.
	stale := cliUpdateJob{
		JobID:      "deadbeef01",
		ClientID:   "codex",
		ClientName: "Codex",
		Status:     cliJobStatusRunning,
		PID:        999999,
		StartedAt:  time.Now().Add(-10 * time.Second).UTC(),
		UpdatedAt:  time.Now().Add(-5 * time.Second).UTC(),
	}
	if err := os.MkdirAll(cliJobsDir(home), 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(stale)
	stalePath, err := cliJobPath(home, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stalePath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	reconciled, ok := readCLIUpdateJob(home, "codex")
	if !ok || reconciled.Status != cliJobStatusFailed {
		t.Fatalf("expected dead-PID job to reconcile as failed, got ok=%v job=%+v", ok, reconciled)
	}
}

func TestCLIChinaMirrorPlanAndPinManagedNestedBinary(t *testing.T) {
	st := cliStatus{
		ID:               "codex",
		Name:             "Codex",
		BinaryName:       "codex",
		Installed:        false,
		Source:           cliSourceNone,
		Compatibility:    cliCompatMissing,
		CanManageInstall: true,
	}
	plan, err := buildCLIUpdatePlanWithSource(st, true, cliInstallSourceCNMirror)
	if err != nil {
		t.Fatalf("buildCLIUpdatePlanWithSource cn-mirror: %v", err)
	}
	if plan.Method != "command" || plan.InstallSource != cliInstallSourceCNMirror {
		t.Fatalf("unexpected mirror plan: %+v", plan)
	}
	wantCmd := []string{"npm", "install", "--global", "@openai/codex@latest"}
	if strings.Join(plan.Command, " ") != strings.Join(wantCmd, " ") {
		t.Fatalf("unexpected mirror command: %#v", plan.Command)
	}
	if len(plan.Env) != 1 || plan.Env[0] != "npm_config_registry="+defaultCNNPMRegistry {
		t.Fatalf("unexpected mirror env: %#v", plan.Env)
	}
	if !strings.Contains(plan.DisplayCommand, "npm_config_registry=https://registry.npmmirror.com npm install --global @openai/codex@latest") {
		t.Fatalf("unexpected display command: %q", plan.DisplayCommand)
	}

	// Verify pinManagedBinaryPath resolves releases/<token>/codex -> releases/<token>/bin/codex
	// so codex-code-mode-host sibling lookup works inside full codex-package tarballs.
	root := t.TempDir()
	relDir := filepath.Join(root, "cli-bin", "codex", "releases", "abc123")
	binDir := filepath.Join(relDir, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	realBin := filepath.Join(binDir, "codex")
	if err := os.WriteFile(realBin, []byte("#!/bin/sh\necho codex-cli 0.172.0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("bin", "codex"), filepath.Join(relDir, "codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "abc123"), filepath.Join(root, "cli-bin", "codex", "current")); err != nil {
		t.Fatal(err)
	}
	pinned := pinManagedBinaryPath(root, "codex", "codex")
	evalReal, _ := filepath.EvalSymlinks(realBin)
	if pinned != evalReal {
		t.Fatalf("pinManagedBinaryPath = %q, want %q", pinned, evalReal)
	}
	releaseLock := acquireManagedReleaseUseLock(pinned)
	if !managedReleaseInUse(relDir) {
		releaseLock()
		t.Fatalf("expected nested bin/codex lock to hold release dir %q in use", relDir)
	}
	releaseLock()
}
