package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const restoreFixtureSnapshot = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
const restoreFixturePreSnapshot = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
const restoreFixtureWorkspace = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func scanRestorePathMapping(path string, mappings map[string]string) (string, bool) {
	var match, target string
	for from, to := range mappings {
		if len(from) > len(match) && restoreContains(from, path) {
			match, target = from, to
		}
	}
	if match == "" {
		return path, false
	}
	rel, _ := filepath.Rel(match, path)
	return filepath.Join(target, rel), true
}

func FuzzRestorePathMappingMatchesScan(f *testing.F) {
	f.Add(uint16(10), uint16(10), "src/nested/file", true)
	f.Add(uint16(1), uint16(10), "../shared", false)
	f.Add(uint16(10), uint16(1), "", false)
	f.Fuzz(func(t *testing.T, name, destination uint16, tail string, mapParent bool) {
		if len(tail) > 512 {
			return
		}
		root := fmt.Sprintf("/work/project-%d", name)
		target := fmt.Sprintf("/move/project-%d", destination)
		mappings := map[string]string{root: target, filepath.Join(root, "src"): filepath.Join(target, "sources")}
		if mapParent {
			mappings["/work"] = "/moved"
		}
		path := root + "/" + tail
		want, wantMapped := scanRestorePathMapping(path, mappings)
		got, mapped := resolveRestorePathMapping(path, mappings)
		if got != want || mapped != wantMapped {
			t.Fatalf("mapping %q = %q/%v, want %q/%v", path, got, mapped, want, wantMapped)
		}
	})
}

func backupRestoreFixture(t *testing.T) (base, root, home string) {
	t.Helper()
	base = t.TempDir()
	root, home = filepath.Join(base, "harbor"), filepath.Join(base, "home")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	t.Setenv("HOME", home)
	t.Setenv("HERDR_SOCKET_PATH", "")
	t.Setenv("AGENT_HARBOR_HERDR_BIN", filepath.Join(base, "no-herdr"))
	t.Setenv(originalEnvKey, "")
	if err := os.Unsetenv(originalEnvKey); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	return base, root, home
}

func backupFixtureWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func backupFixtureJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	backupFixtureWrite(t, path, string(data))
}

func backupFixtureManifest(source string) backupManifest {
	return backupManifest{Version: backupManifestVersion, SourceBridgeHome: source, SourceWorkspaceID: restoreFixtureWorkspace,
		StageHarborPath: backupStageHarborDir(source), IncludeProjects: true}
}

func backupFixtureHooks(t *testing.T, m backupManifest, build func(string, string)) {
	t.Helper()
	read, extract, pre := restoreReadManifestHook, restoreExtractSnapshotHook, restorePreRollbackHook
	t.Cleanup(func() {
		restoreReadManifestHook, restoreExtractSnapshotHook, restorePreRollbackHook = read, extract, pre
	})
	restoreReadManifestHook = func(_ context.Context, selector string, opts backupListOptions) (backupManifest, string, error) {
		if selector == "" || opts.IncludeIncomplete {
			t.Fatalf("unverified snapshot selection: %q %#v", selector, opts)
		}
		return m, restoreFixtureSnapshot, nil
	}
	restoreExtractSnapshotHook = func(_ context.Context, id, extractDir string, opts backupListOptions) (backupManifest, string, error) {
		if id != restoreFixtureSnapshot || opts.IncludeIncomplete {
			t.Fatalf("extraction did not pin a complete snapshot: %q %#v", id, opts)
		}
		if build == nil {
			t.Fatal("unexpected snapshot extraction")
		}
		build(extractDir, restoreExtractedPath(extractDir, m.StageHarborPath))
		return m, id, nil
	}
	restorePreRollbackHook = func(context.Context, restoreOptions, []restoreOverlay) (backupRunResult, error) {
		t.Fatal("unexpected pre-rollback snapshot")
		return backupRunResult{}, nil
	}
}

func backupFixtureStage(t *testing.T, payload, repo string, profiles []profile, sessions []session) {
	t.Helper()
	if profiles == nil {
		profiles = []profile{}
	}
	if sessions == nil {
		sessions = []session{}
	}
	backupFixtureJSON(t, filepath.Join(payload, "state", "profiles.json"), profileRegistry{
		Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: profiles,
	})
	backupFixtureJSON(t, filepath.Join(payload, "state", "sessions.json"), sessions)
	cfg := defaultBackupConfig()
	cfg.Repository, cfg.ScheduleMinutes, cfg.WriterWorkspaceID = repo, 30, restoreFixtureWorkspace
	backupFixtureJSON(t, filepath.Join(payload, "state", "backup", "backup.json"), cfg)
}

func backupFixtureMustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func FuzzBackupRestoreClaudeTranscriptFollowsReviewedProject(f *testing.F) {
	f.Add([]byte{1, 2})
	f.Add([]byte{1, 2, 0, 0, 2})
	f.Fuzz(func(t *testing.T, moves []byte) {
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		home := filepath.Join(base, "profile")
		unreviewed := filepath.Join(base, "unreviewed")
		const id = "01912345-6789-7abc-8def-0123456789ab"
		const otherID = "01912345-6789-7abc-8def-0123456789ac"
		path := filepath.Join(home, "projects", "fixture", id+".jsonl")
		s := session{CLI: claudeClient, WorkingDirectory: filepath.Join(base, "project-0"),
			Conversation: &conversationEvidence{Reference: herdrIdentity{Source: "herdr:claude", Agent: claudeClient, Kind: "id", Value: id}}}
		transcript := fmt.Sprintf("{\"cwd\":%q}\n", s.WorkingDirectory)
		backupFixtureWrite(t, path, transcript)
		if err := restoreClaudeTranscriptProject(&s, s.WorkingDirectory, ""); err == nil || s.ClaudeTranscriptProject != nil {
			t.Fatal("restore accepted a transcript missing from the checkpoint")
		}
		// Keep generated lines within Harbor's transcript header check.
		for _, move := range moves[:min(len(moves), 16)] {
			old, destination := s.WorkingDirectory, filepath.Join(base, fmt.Sprintf("project-%d", move))
			if old == destination {
				continue
			}
			s.WorkingDirectory = destination
			if err := restoreClaudeTranscriptProject(&s, old, home); err != nil {
				t.Fatal(err)
			}
			if got := backupFixtureMustRead(t, path); got != transcript {
				t.Fatal("restore rewrote the source transcript")
			}
			previous := s.claudeTranscriptPreviousProjects(destination, id)
			if err := checkClaudeTranscript(home, destination, id, previous...); err != nil {
				t.Fatal(err)
			}
			if s.claudeTranscriptPreviousProjects(destination, otherID) != nil || s.claudeTranscriptPreviousProjects(old, id) != nil {
				t.Fatal("reviewed mapping authorized a different transcript or destination")
			}
			transcript += fmt.Sprintf("{\"cwd\":%q}\n", destination)
			backupFixtureWrite(t, path, transcript)
		}
		backupFixtureWrite(t, path, transcript+fmt.Sprintf("{\"cwd\":%q}\n", unreviewed))
		previous := s.claudeTranscriptPreviousProjects(s.WorkingDirectory, id)
		if err := checkClaudeTranscript(home, s.WorkingDirectory, id, previous...); err == nil {
			t.Fatal("restored transcript accepted an unrelated directory")
		}
	})
}

func TestBackupRestoreRebindsCodexRolloutPathsWithBundledSQLite(t *testing.T) {
	dir := backupTestDir(t)
	t.Setenv("AGENT_HARBOR_SQLITE3_BIN", filepath.Join(dir, "no-external-sqlite"))
	oldHome, newHome := filepath.Join(dir, "原 Profile's home"), filepath.Join(dir, "新 Profile's home")
	suffix := filepath.Join("sessions", "rollout.jsonl")
	oldRollout := filepath.Join(oldHome, suffix)
	unrelated := filepath.Join(oldHome+"-other", suffix)
	source := filepath.Join(dir, "state_5.sqlite")
	db, err := sql.Open("sqlite3", source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE threads (id INTEGER PRIMARY KEY, rollout_path TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO threads VALUES (1, ?), (2, ?)", oldRollout, unrelated); err != nil {
		t.Fatal(err)
	}
	var result restoreResult
	rebindCodexSQLiteRolloutPaths(dir, oldHome, newHome, &result)
	if len(result.Warnings) != 0 {
		t.Fatalf("rebind returned warnings: %v", result.Warnings)
	}
	for index, want := range []string{filepath.Join(newHome, suffix), unrelated} {
		var got string
		if err := db.QueryRow("SELECT rollout_path FROM threads WHERE id = ?", index+1).Scan(&got); err != nil || got != want {
			t.Fatalf("rollout %d = %q, want %q: %v", index+1, got, want, err)
		}
	}
}

func backupReplaceFixture(t *testing.T, base, root string) (backupManifest, string, string, []profile, session) {
	t.Helper()
	const currentWorkspace = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	profileID, clientID := strings.Repeat("c", 32), strings.Repeat("d", 32)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	profileRoot := filepath.Join(root, "profiles", profileID)
	for _, path := range []string{filepath.Join(profileRoot, "codex"), filepath.Join(profileRoot, "sqlite"), filepath.Join(profileRoot, "runtime")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	homeID, err := profileDirectory(filepath.Join(profileRoot, "codex"), false)
	if err != nil {
		t.Fatal(err)
	}
	sqliteID, err := profileDirectory(filepath.Join(profileRoot, "sqlite"), false)
	if err != nil {
		t.Fatal(err)
	}
	runtimeID, err := profileDirectory(filepath.Join(profileRoot, "runtime"), false)
	if err != nil {
		t.Fatal(err)
	}
	currentProfile := profile{ID: profileID, WorkspaceID: currentWorkspace, Kind: profileIsolated, Clients: []profileClientHome{{
		ID: clientID, Client: "codex", Home: filepath.Join(profileRoot, "codex"), SQLite: filepath.Join(profileRoot, "sqlite"),
		Runtime: filepath.Join(profileRoot, "runtime"), HomeIdentity: homeID, SQLiteIdentity: sqliteID, RuntimeIdentity: runtimeID,
	}}}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: currentWorkspace, Profiles: []profile{currentProfile}})
	backupFixtureWrite(t, filepath.Join(root, "sessions.json"), "[]\n")
	backupFixtureWrite(t, filepath.Join(root, "shortcuts.json"), "current shortcuts")
	repo := filepath.Join(base, "repository")
	cfg := defaultBackupConfig()
	cfg.Repository, cfg.WriterWorkspaceID, cfg.ScheduleMinutes = repo, currentWorkspace, 45
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	remoteID := currentWorkspace
	remote := remoteWorkspace{
		Version: 1, ID: remoteID, State: root, Session: herdrSession,
		Executable: filepath.Join(root, "herdr", "bin", "remote-herdr-"+remoteID), Herdr: "/usr/bin/herdr",
		Environment: []string{"AGENT_HARBOR_BRIDGE_HOME=" + root, originalEnvKey + "=/old/bridge",
			"XDG_STATE_HOME=" + filepath.Join(root, "herdr", "state"), "HERDR_CONFIG_PATH=" + filepath.Join(root, "herdr", "config", "herdr.toml")},
	}
	backupFixtureJSON(t, remoteContextPath(root), remote)
	if err := os.MkdirAll(filepath.Dir(remote.Executable), 0700); err != nil {
		t.Fatal(err)
	}
	backupFixtureWrite(t, filepath.Join(root, "herdr", "startup"), "keep startup")
	project := filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	conversation := strings.Repeat("e", 36)
	saved := session{ID: strings.Repeat("f", 32), CLI: "codex", Mode: "magpie", WorkingDirectory: project,
		CodexSessionID: conversation, MagpieURL: "http://127.0.0.1:49123", MagpieModel: "fixture/model",
		Started: true, RunnerPID: 99, ProcessGroup: 88,
		Profile: &profileBinding{WorkspaceID: restoreFixtureWorkspace, ProfileID: profileID, EnvironmentID: clientID, Client: "codex"}}
	manifest := backupFixtureManifest(root)
	manifest.SourceWorkspaceID, manifest.SessionsCount = restoreFixtureWorkspace, 1
	profiles := []profile{{ID: profileID, WorkspaceID: restoreFixtureWorkspace, Kind: profileIsolated, Clients: []profileClientHome{{
		ID: clientID, Client: "codex", Home: filepath.Join(profileRoot, "codex"), SQLite: filepath.Join(profileRoot, "sqlite"), Runtime: filepath.Join(profileRoot, "runtime"),
	}}}}
	return manifest, repo, currentWorkspace, profiles, saved
}

func TestBackupRestoreDryRunCLIAndForeignTargets(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	source := filepath.Join(base, "source")
	project := filepath.Join(base, "old", "one")
	newRoot := filepath.Join(base, "projects")
	target := filepath.Join(newRoot, "one")
	repo := filepath.Join(base, "repo")
	rclone := filepath.Join(base, "rclone.conf")
	m := backupFixtureManifest(source)
	m.Projects = []backupProjectManifest{{ID: "project", OriginalPath: project, FileCount: 3}}
	backupFixtureHooks(t, m, nil)
	read := restoreReadManifestHook
	restoreReadManifestHook = func(ctx context.Context, snapshot string, opts backupListOptions) (backupManifest, string, error) {
		if snapshot != "01234567" || opts.Repository != repo || opts.RcloneConfig != rclone ||
			string(opts.PasswordFromStdin) != "fixture-password" {
			t.Errorf("restore flags did not reach the manifest reader")
		}
		return read(ctx, snapshot, opts)
	}
	args := []string{"--snapshot", "01234567", "--repo", repo, "--rclone-config", rclone,
		"--password-stdin", "--save-password", "--projects-root", newRoot, "--dry-run", "--json",
		"--map-dir", filepath.Join(base, "other") + "=" + filepath.Join(base, "different"),
		"--map-dir", filepath.Join(base, "another") + "=" + filepath.Join(base, "third")}
	var out bytes.Buffer
	if err := runRestoreCommand(args, strings.NewReader("fixture-password\r\n"), &out); err != nil {
		t.Fatal(err)
	}
	var result restoreResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Mode != restoreCrossHost || !result.DryRun || result.TargetWorkspaceID != "" || result.WriteAuthorized ||
		result.SnapshotID != restoreFixtureSnapshot || len(result.Projects) != 1 || result.Projects[0].TargetPath != target {
		t.Fatalf("unexpected plan: %#v", result)
	}
	for _, path := range []string{root, newRoot} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("preview wrote %s: %v", path, err)
		}
	}
	backupFixtureWrite(t, filepath.Join(root, "foreign"), "keep")
	out.Reset()
	if err := runRestoreCommand(args, strings.NewReader("fixture-password"), &out); err == nil || !strings.Contains(err.Error(), "unrelated state") {
		t.Fatalf("accepted foreign state: %v", err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "foreign")); got != "keep" {
		t.Fatal("foreign state changed")
	}
	if _, err := os.Stat(filepath.Join(root, ".agent-harbor-bridge")); !os.IsNotExist(err) {
		t.Fatalf("foreign workspace became initialized: %v", err)
	}
}

func TestBackupRestoreProjectPreflight(t *testing.T) {
	base, root, home := backupRestoreFixture(t)
	m := backupFixtureManifest(filepath.Join(base, "source"))
	oldA, oldB := filepath.Join(base, "one", "proj"), filepath.Join(base, "two", "proj")
	m.Projects = []backupProjectManifest{{OriginalPath: oldA}, {OriginalPath: oldB}}
	target := filepath.Join(base, "target")
	nonempty := filepath.Join(base, "nonempty")
	backupFixtureWrite(t, filepath.Join(nonempty, "node_modules", "existing"), "keep")
	link := filepath.Join(base, "link")
	if err := os.Symlink(base, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BACKUP_PASSWORD_FILE", filepath.Join(base, "secret", "pw"))
	protected := append(restoreStoragePaths(root, backupConfig{}, restoreOptions{}),
		filepath.Join(base, "repo"), filepath.Join(home, ".codex"), filepath.Join(base, "pw"))
	for _, tc := range []struct {
		name string
		opts restoreOptions
	}{
		{"same basename", restoreOptions{ProjectsRoot: target}},
		{"same mapping", restoreOptions{MapDirs: map[string]string{oldA: target, oldB: target}}},
		{"nested mapping", restoreOptions{MapDirs: map[string]string{oldA: target, oldB: filepath.Join(target, "nested")}}},
		{"symlink parent", restoreOptions{MapDirs: map[string]string{oldA: filepath.Join(link, "nested")}}},
		{"unclean target", restoreOptions{MapDirs: map[string]string{oldA: "/a//b"}}},
		{"overlapping Harbor", restoreOptions{MapDirs: map[string]string{oldA: filepath.Join(root, "inside")}}},
		{"overlapping repository", restoreOptions{MapDirs: map[string]string{oldA: filepath.Join(base, "repo")}}},
		{"overlapping client", restoreOptions{MapDirs: map[string]string{oldA: home}}},
		{"overlapping password", restoreOptions{MapDirs: map[string]string{oldA: filepath.Join(base, "pw")}}},
		{"overlapping inherited password", restoreOptions{MapDirs: map[string]string{oldA: filepath.Join(base, "secret")}}},
		{"unconfirmed overwrite", restoreOptions{OverwriteProjects: true, MapDirs: map[string]string{oldA: nonempty}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Snapshot = "latest"
			if err := validateRestoreOptions(tc.opts); err != nil {
				return
			}
			if _, err := planRestoreProjects(tc.opts, m, protected); err == nil {
				t.Fatalf("unsafe destination was accepted: %#v", tc.opts)
			}
		})
	}
	opts := restoreOptions{HarborOnly: true, MapDirs: map[string]string{oldA: nonempty}}
	plan, err := planRestoreProjects(opts, m, protected)
	if err != nil || !plan[0].ExistingNonEmpty || plan[0].WillWrite {
		t.Fatalf("Harbor-only mapping failed: %#v, %v", plan, err)
	}
}

func TestBackupRestoreDryRunReportsBlockedProject(t *testing.T) {
	base, root, home := backupRestoreFixture(t)
	project := filepath.Join(home, "proj")
	backupFixtureWrite(t, filepath.Join(project, "README"), "local")
	m := backupFixtureManifest(filepath.Join(base, "source"))
	m.Projects = []backupProjectManifest{{ID: "project", OriginalPath: project, FileCount: 1}}
	backupFixtureHooks(t, m, nil)
	service, ctx := harborService{}, context.Background()
	opts := restoreOptions{Repository: filepath.Join(base, "repo"), DryRun: true}
	res, err := service.RestoreWorkspace(ctx, opts)
	if err != nil || len(res.Projects) != 1 || !res.Projects[0].ExistingNonEmpty || res.Projects[0].WillWrite ||
		len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "--overwrite-projects --yes or --harbor-only") {
		t.Fatalf("dry-run plan for a non-empty project: %+v, %v", res, err)
	}
	opts.OverwriteProjects = true
	res, err = service.RestoreWorkspace(ctx, opts)
	if err != nil || len(res.Projects) != 1 || !res.Projects[0].WillWrite || len(res.Warnings) != 0 {
		t.Fatalf("dry-run overwrite plan: %+v, %v", res, err)
	}
	opts.DryRun, opts.OverwriteProjects, opts.Confirmed = false, false, true
	if _, err := service.RestoreWorkspace(ctx, opts); err == nil || !strings.Contains(err.Error(), "non-empty") {
		t.Fatalf("restore accepted unapproved overwrite: %v", err)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("planning changed the target workspace: %v", err)
	}
}

func TestBackupRestoreRejectsStorageOverlapBeforeReadingSnapshot(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	m := backupFixtureManifest(root)
	backupFixtureHooks(t, m, nil)
	restoreReadManifestHook = func(context.Context, string, backupListOptions) (backupManifest, string, error) {
		t.Fatal("restore read a repository before verifying storage paths")
		return backupManifest{}, "", nil
	}
	for _, opts := range []restoreOptions{
		{Repository: base},
		{Repository: filepath.Join(root, "profiles", "repo")},
		{Repository: filepath.Join(base, "repo"), PasswordFile: filepath.Join(root, "password")},
		{Repository: "rclone:fixture:repo", RcloneConfig: filepath.Join(root, "rclone.conf")},
	} {
		opts.StopRunning, opts.Confirmed = true, true
		if _, err := (harborService{}).RestoreWorkspace(context.Background(), opts); err == nil ||
			!strings.Contains(err.Error(), "overlaps the Harbor workspace") {
			t.Fatalf("restore accepted overlapping selected storage: %+v, %v", opts, err)
		}
	}
	cfg := defaultBackupConfig()
	cfg.Repository = filepath.Join(root, "profiles", "repo")
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	opts := restoreOptions{Repository: filepath.Join(base, "repo-override"), StopRunning: true, Confirmed: true}
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), opts); err == nil ||
		!strings.Contains(err.Error(), "local repository overlaps the Harbor workspace") {
		t.Fatalf("restore accepted overlapping active storage with a repository override: %v", err)
	}
}

func TestBackupRestoreRollbackSafetySnapshot(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	m := backupFixtureManifest(root)
	repo := filepath.Join(base, "repo")
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{
		Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{},
	})
	backupFixtureWrite(t, filepath.Join(root, "shortcuts.json"), "previous")
	cfg := defaultBackupConfig()
	cfg.Repository, cfg.ScheduleMinutes = repo, 17
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	ranPre := false
	backupFixtureHooks(t, m, func(_, payload string) {
		backupFixtureStage(t, payload, repo, nil, nil)
		backupFixtureWrite(t, filepath.Join(payload, "state", "shortcuts.json"), "snapshot")
	})
	opts := restoreOptions{Confirmed: true, Repository: filepath.Join(base, "read-only-override")}
	restorePreRollbackHook = func(context.Context, restoreOptions, []restoreOverlay) (backupRunResult, error) {
		return backupRunResult{Skipped: true}, nil
	}
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "complete") {
		t.Fatalf("rollback continued without safe snapshot: %v", err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "shortcuts.json")); got != "previous" {
		t.Fatal("failed pre-snapshot changed workspace")
	}
	restorePreRollbackHook = func(context.Context, restoreOptions, []restoreOverlay) (backupRunResult, error) {
		held, err := restoreFileLockHeld(backupLockPath(root))
		if !held || err != nil {
			t.Fatalf("pre-rollback hook was called outside backup.lock: %v", err)
		}
		ranPre = true
		return backupRunResult{SnapshotID: restoreFixturePreSnapshot}, nil
	}
	result, err := (harborService{}).RestoreWorkspace(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !ranPre || result.Mode != restoreRollback || result.TargetWorkspaceID != restoreFixtureWorkspace ||
		result.PreRollbackSnapshot != restoreFixturePreSnapshot || !result.WriteAuthorized {
		t.Fatalf("rollback result: %#v", result)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "shortcuts.json")); got != "snapshot" {
		t.Fatal("snapshot state did not replace local state")
	}
	saved, ok, err := readBackupConfig(root)
	if err != nil || !ok || !saved.WriteAuthorized || saved.ScheduleMinutes != cfg.ScheduleMinutes || saved.Repository != cfg.Repository {
		t.Fatalf("rollback configuration: %#v, %v", saved, err)
	}
	if _, err := os.Stat(rollbackStageDir(root)); !os.IsNotExist(err) {
		t.Fatalf("rollback staging remained: %v", err)
	}
}

func TestBackupRestoreReplaceCurrentWorkspacePreservesIdentityAndArchive(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	manifest, repo, targetWorkspace, snapshotProfiles, saved := backupReplaceFixture(t, base, root)
	oldSession := saved
	binding := *saved.Profile
	binding.WorkspaceID = targetWorkspace
	oldSession.Profile, oldSession.RunnerPID, oldSession.ProcessGroup = &binding, 0, 0
	backupFixtureJSON(t, filepath.Join(root, "sessions.json"), []session{oldSession})
	manifest.Projects = []backupProjectManifest{{ID: "project", OriginalPath: saved.WorkingDirectory, FileCount: 1}}
	backupFixtureWrite(t, filepath.Join(saved.WorkingDirectory, "README"), "current project")
	backupFixtureHooks(t, manifest, func(_, payload string) {
		backupFixtureStage(t, payload, repo, snapshotProfiles, []session{saved})
		backupFixtureWrite(t, filepath.Join(payload, "state", "shortcuts.json"), "snapshot shortcuts")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", snapshotProfiles[0].ID, "codex", "history"), "conversation history")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", snapshotProfiles[0].ID, "sqlite", "threads.db"), "sqlite fixture")
		backupFixtureWrite(t, filepath.Join(filepath.Dir(payload), "projects", "project", "README"), "snapshot project")
	})
	var stopSawReboundStage bool
	oldStop := restoreStopReviewedHook
	oldSessions := restoreStopSessionsHook
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		return []restoreStopSession{{ID: strings.Repeat("1", 32), Name: "old current run", Client: "codex", State: "Working"}}, nil
	}
	restoreStopReviewedHook = func(_ harborService, _ context.Context, _ string, ids []string, _ bool) error {
		if len(ids) != 1 || ids[0] != strings.Repeat("1", 32) {
			t.Errorf("unexpected sessions to stop: %v", ids)
		}
		stage := filepath.Join(backupRestoreStageDir(root), "next")
		registry, err := readRestoreRegistry(stage)
		if err != nil || registry.WorkspaceID != targetWorkspace {
			t.Errorf("replacement stop ran before Profile rebind was staged: %+v, %v", registry, err)
		}
		var sessions []session
		if err := readRestoreJSON(filepath.Join(stage, "sessions.json"), &sessions); err != nil || len(sessions) != 1 {
			t.Errorf("replacement stop ran before session rebind was staged: %v, %v", sessions, err)
		} else if sessions[0].CodexSessionID != saved.CodexSessionID || sessions[0].Mode != saved.Mode ||
			sessions[0].MagpieURL != saved.MagpieURL || sessions[0].MagpieModel != saved.MagpieModel ||
			sessions[0].WorkingDirectory != saved.WorkingDirectory+".restored-"+shortBackupID("", restoreFixtureSnapshot) ||
			sessions[0].Profile.WorkspaceID != targetWorkspace || sessions[0].RunnerPID != 0 || sessions[0].ProcessGroup != 0 {
			t.Errorf("rebound session did not preserve connection and conversation identity: %+v", sessions[0])
		}
		stopSawReboundStage = true
		return nil
	}
	t.Cleanup(func() { restoreStopReviewedHook, restoreStopSessionsHook = oldStop, oldSessions })
	preview, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace,
		RestoreProjectsToNewDirs: true, DryRun: true,
	})
	if err != nil || len(preview.StopSessions) != 1 || preview.StopSessions[0].ID != strings.Repeat("1", 32) {
		t.Fatalf("replace preview did not report its reviewed sessions: %+v, %v", preview, err)
	}
	result, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace,
		ExpectedStopSessionIDs: []string{strings.Repeat("1", 32)}, RestoreProjectsToNewDirs: true, StopRunning: true, Confirmed: true, SkipPreSnapshot: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stopSawReboundStage || result.Mode != restoreReplace || result.TargetWorkspaceID != targetWorkspace || result.WriteAuthorized || result.OldStateArchive == "" {
		t.Fatalf("replacement result or stop ordering: %+v, stopped=%t", result, stopSawReboundStage)
	}
	registry, err := readRestoreRegistry(root)
	if err != nil || registry.WorkspaceID != targetWorkspace || registry.Profiles[0].WorkspaceID != targetWorkspace {
		t.Fatalf("replacement did not retain the current WorkspaceID: %+v, %v", registry, err)
	}
	var sessions []session
	if err := readRestoreJSON(filepath.Join(root, "sessions.json"), &sessions); err != nil || len(sessions) != 1 ||
		sessions[0].CodexSessionID != saved.CodexSessionID || sessions[0].MagpieURL != saved.MagpieURL || sessions[0].MagpieModel != saved.MagpieModel ||
		sessions[0].Profile.WorkspaceID != targetWorkspace || sessions[0].RunnerPID != 0 {
		t.Fatalf("replacement lost recovery identity or connection: %+v, %v", sessions, err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "shortcuts.json")); got != "snapshot shortcuts" {
		t.Fatalf("snapshot state was not installed: %q", got)
	}
	projectTarget := saved.WorkingDirectory + ".restored-" + shortBackupID("", restoreFixtureSnapshot)
	if got := backupFixtureMustRead(t, filepath.Join(projectTarget, "README")); got != "snapshot project" {
		t.Fatalf("project snapshot was not restored into a new directory: %q", got)
	}
	if got := backupFixtureMustRead(t, filepath.Join(saved.WorkingDirectory, "README")); got != "current project" {
		t.Fatalf("replacement overwrote the existing project: %q", got)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "herdr", "startup")); got != "keep startup" {
		t.Fatalf("remote Herdr startup entry changed: %q", got)
	}
	if remote, err := readRemoteWorkspace(root); err != nil || remote.ID != targetWorkspace {
		t.Fatalf("remote workspace identity changed: %+v, %v", remote, err)
	}
	cfg, ok, err := readBackupConfig(root)
	if err != nil || !ok || cfg.WriteAuthorized || cfg.ScheduleMinutes != 0 || cfg.WriterWorkspaceID != targetWorkspace || cfg.Repository != repo {
		t.Fatalf("replacement backup handover was not paused on the current repository: %+v, %v", cfg, err)
	}
	archive := result.OldStateArchive
	var oldProfiles profileRegistry
	if err := readRestoreJSON(filepath.Join(archive, "state", "profiles.json"), &oldProfiles); err != nil || oldProfiles.WorkspaceID != targetWorkspace {
		t.Fatalf("previous state was not retained for rollback: %+v, %v", oldProfiles, err)
	}
	jobID := strings.Repeat("9", 32)
	if err := saveBackupReplaceFixture(root, backupReplaceJob{Request: backupReplaceRequest{JobID: jobID, SnapshotID: restoreFixtureSnapshot, TargetWorkspaceID: targetWorkspace},
		Status: backupReplaceJobSucceeded, Result: &result}); err != nil {
		t.Fatal(err)
	}
	oldSessionsHook, oldStopHook := restoreStopSessionsHook, restoreStopReviewedHook
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		return []restoreStopSession{}, nil
	}
	restoreStopReviewedHook = func(_ harborService, _ context.Context, _ string, _ []string, _ bool) error { return nil }
	t.Cleanup(func() { restoreStopSessionsHook, restoreStopReviewedHook = oldSessionsHook, oldStopHook })
	var archivedRecord restoreReplaceArchive
	if err := readRestoreJSON(filepath.Join(archive, "archive.json"), &archivedRecord); err != nil {
		t.Fatal(err)
	}
	archivedRecord.JobID = jobID
	if err := writeRestoreJSON(filepath.Join(archive, "archive.json"), archivedRecord); err != nil {
		t.Fatal(err)
	}
	rolledBack, err := (harborService{}).RestoreReplacementArchive(context.Background(), jobID, strings.Repeat("8", 32), targetWorkspace, []string{}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	registry, err = readRestoreRegistry(root)
	if err != nil || registry.WorkspaceID != targetWorkspace || registry.Profiles[0].ID != snapshotProfiles[0].ID {
		t.Fatalf("replacement archive rollback did not restore the previous Profile state: %+v, %v", registry, err)
	}
	if err := readRestoreJSON(filepath.Join(root, "sessions.json"), &sessions); err != nil || len(sessions) != 1 || sessions[0].Profile == nil {
		t.Fatalf("rollback did not restore the original session binding: %+v / %v", sessions, err)
	}
	env, err := (harborService{}).ResolveProfileClient(profileClientRequest{Binding: *sessions[0].Profile})
	if err != nil || sessions[0].CodexHome != env.Home || sessions[0].CodexSessionID != oldSession.CodexSessionID {
		t.Fatalf("rolled-back Codex Profile cannot resolve the restored session: %+v / %v", env, err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "shortcuts.json")); got != "current shortcuts" {
		t.Fatalf("replacement archive rollback did not restore previous state: %q", got)
	}
	if got := backupFixtureMustRead(t, filepath.Join(saved.WorkingDirectory, "README")); got != "current project" {
		t.Fatalf("replacement archive rollback changed the original project: %q", got)
	}
	if _, err := os.Stat(projectTarget); !os.IsNotExist(err) {
		t.Fatalf("replacement archive rollback left new project files behind: %v", err)
	}
	if rolledBack.OldStateArchive == "" {
		t.Fatal("rollback did not retain the replaced workspace state for another rollback")
	}
	if _, err := os.Stat(backupRestoreStageDir(root)); !os.IsNotExist(err) {
		t.Fatalf("successful replacement left temporary staging: %v", err)
	}
}

func TestBackupRestoreReplaceRejectsChangedTargetAndRecoversInterruptedSwitch(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	manifest, repo, targetWorkspace, snapshotProfiles, saved := backupReplaceFixture(t, base, root)
	manifest.Projects = []backupProjectManifest{{ID: "project", OriginalPath: saved.WorkingDirectory, FileCount: 1}}
	backupFixtureWrite(t, filepath.Join(saved.WorkingDirectory, "README"), "current project")
	currentRegistry, err := readRestoreRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	backupFixtureHooks(t, manifest, func(_, payload string) {
		backupFixtureStage(t, payload, repo, snapshotProfiles, []session{saved})
		backupFixtureWrite(t, filepath.Join(payload, "state", "shortcuts.json"), "snapshot shortcuts")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", snapshotProfiles[0].ID, "codex", "history"), "conversation history")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", snapshotProfiles[0].ID, "sqlite", "threads.db"), "sqlite fixture")
		backupFixtureWrite(t, filepath.Join(filepath.Dir(payload), "projects", "project", "README"), "snapshot project")
	})
	preview, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace, DryRun: true,
	})
	if err != nil || preview.TargetWorkspaceID != targetWorkspace {
		t.Fatalf("replacement preview failed: %+v, %v", preview, err)
	}
	oldSessionsHook, oldStopHook := restoreStopSessionsHook, restoreStopReviewedHook
	t.Cleanup(func() { restoreStopSessionsHook, restoreStopReviewedHook = oldSessionsHook, oldStopHook })
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		return []restoreStopSession{{ID: strings.Repeat("1", 32)}}, nil
	}
	checked, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace, DryRun: true,
	})
	if err != nil || len(checked.StopSessions) != 1 {
		t.Fatalf("stop-list preview failed: %+v, %v", checked, err)
	}
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		return []restoreStopSession{{ID: strings.Repeat("2", 32)}}, nil
	}
	restoreStopReviewedHook = func(h harborService, ctx context.Context, root string, ids []string, _ bool) error {
		t.Fatal("replacement stopped a session after its reviewed stop list changed")
		return nil
	}
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace,
		ExpectedStopSessionIDs: []string{strings.Repeat("1", 32)}, StopRunning: true, Confirmed: true,
	}); err == nil || !strings.Contains(err.Error(), "sessions to stop changed") {
		t.Fatalf("replacement accepted a changed stop list: %v", err)
	}
	restoreStopSessionsHook, restoreStopReviewedHook = oldSessionsHook, oldStopHook
	changed := profileRegistry{Version: 1, WorkspaceID: "cccccccccccccccccccccccccccccccc", Profiles: []profile{}}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), changed)
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace,
		ExpectedStopSessionIDs: []string{}, StopRunning: true, Confirmed: true,
	}); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("replacement accepted a target changed after preview: %v", err)
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), currentRegistry)
	backupFixtureWrite(t, filepath.Join(root, "shortcuts.json"), "current shortcuts")
	oldStop := restoreStopReviewedHook
	restoreStopReviewedHook = func(_ harborService, _ context.Context, _ string, _ []string, _ bool) error { return nil }
	t.Cleanup(func() { restoreStopReviewedHook = oldStop })
	oldRename := restoreReplaceRename
	defer func() { restoreReplaceRename = oldRename }()
	calls := 0
	restoreReplaceRename = func(from, to string) error {
		calls++
		if calls == 5 {
			return errors.New("injected workspace switch interruption")
		}
		return os.Rename(from, to)
	}
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace,
		ExpectedStopSessionIDs: []string{}, RestoreProjectsToNewDirs: true, StopRunning: true, Confirmed: true,
	}); err == nil || !strings.Contains(err.Error(), "injected workspace switch interruption") {
		t.Fatalf("expected injected switch failure, got %v", err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "shortcuts.json")); got != "current shortcuts" {
		t.Fatalf("interrupted replacement did not roll back existing state: %q", got)
	}
	projectTarget := saved.WorkingDirectory + ".restored-" + shortBackupID("", restoreFixtureSnapshot)
	if _, err := os.Stat(projectTarget); !os.IsNotExist(err) {
		t.Fatalf("interrupted replacement left restored project files behind: %v", err)
	}
	registry, err := readRestoreRegistry(root)
	if err != nil || registry.WorkspaceID != targetWorkspace || len(registry.Profiles) != len(currentRegistry.Profiles) {
		t.Fatalf("interrupted replacement left the new state installed: %+v, %v", registry, err)
	}
	if _, err := os.Stat(backupRestoreStageDir(root)); !os.IsNotExist(err) {
		t.Fatalf("successful interrupted-switch recovery left staging: %v", err)
	}
}

func TestBackupRestoreReplaceRequiresProjectOverwriteAndArchivesPreviousFiles(t *testing.T) {
	base, root, home := backupRestoreFixture(t)
	manifest, repo, targetWorkspace, snapshotProfiles, saved := backupReplaceFixture(t, base, root)
	manifest.Projects = []backupProjectManifest{{ID: "project", OriginalPath: saved.WorkingDirectory, FileCount: 1}}
	backupFixtureWrite(t, filepath.Join(saved.WorkingDirectory, "README"), "before overwrite")
	backupFixtureWrite(t, filepath.Join(home, ".agents", "skills", "keep"), "shared config")
	manifest.SharedSkillsIncluded = true
	backupFixtureHooks(t, manifest, func(_, payload string) {
		backupFixtureStage(t, payload, repo, snapshotProfiles, []session{saved})
		backupFixtureWrite(t, filepath.Join(payload, "profiles", snapshotProfiles[0].ID, "codex", "history"), "conversation history")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", snapshotProfiles[0].ID, "sqlite", "threads.db"), "sqlite fixture")
		backupFixtureWrite(t, filepath.Join(filepath.Dir(payload), "projects", "project", "README"), "snapshot project")
		backupFixtureWrite(t, filepath.Join(payload, "shared", "skills", "restored"), "must not overwrite shared config")
	})
	oldStopSessions, oldStop := restoreStopSessionsHook, restoreStopReviewedHook
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		return []restoreStopSession{}, nil
	}
	restoreStopReviewedHook = func(_ harborService, _ context.Context, _ string, _ []string, _ bool) error {
		backupFixtureWrite(t, filepath.Join(saved.WorkingDirectory, "README"), "written while stopping")
		return nil
	}
	t.Cleanup(func() { restoreStopSessionsHook, restoreStopReviewedHook = oldStopSessions, oldStop })
	result, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace,
		ExpectedStopSessionIDs: []string{}, OverwriteProjects: true, StopRunning: true, Confirmed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(saved.WorkingDirectory, "README")); got != "snapshot project" {
		t.Fatalf("explicit project overwrite did not apply the snapshot: %q", got)
	}
	var sessions []session
	if err := readRestoreJSON(filepath.Join(root, "sessions.json"), &sessions); err != nil || len(sessions) != 1 ||
		sessions[0].WorkingDirectory != saved.WorkingDirectory || sessions[0].Profile.WorkspaceID != targetWorkspace ||
		sessions[0].CodexSessionID != saved.CodexSessionID || sessions[0].RunnerPID != 0 {
		t.Fatalf("same-path replacement did not rebind by WorkspaceID while preserving the conversation: %+v, %v", sessions, err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(home, ".agents", "skills", "keep")); got != "shared config" {
		t.Fatalf("replacement changed shared configuration: %q", got)
	}
	var archive restoreReplaceArchive
	if err := readRestoreJSON(filepath.Join(result.OldStateArchive, "archive.json"), &archive); err != nil || len(archive.ProjectFiles) != 1 || !archive.ProjectFiles[0].HadOld {
		t.Fatalf("old project file is not recorded in replacement archive: %+v, %v", archive, err)
	}
	oldFile := filepath.Join(result.OldStateArchive, archive.ProjectFiles[0].ArchivePath)
	if got := backupFixtureMustRead(t, oldFile); got != "written while stopping" {
		t.Fatalf("replacement archive did not preserve the prior project file: %q", got)
	}
}

func TestBackupRestoreReplaceRejectsProjectTargetChangedAfterPreview(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	manifest, repo, targetWorkspace, profiles, saved := backupReplaceFixture(t, base, root)
	manifest.Projects = []backupProjectManifest{{ID: "project", OriginalPath: saved.WorkingDirectory, FileCount: 1}}
	backupFixtureHooks(t, manifest, func(extract, payload string) {
		backupFixtureStage(t, payload, repo, profiles, []session{saved})
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profiles[0].ID, "codex", "history"), "conversation history")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profiles[0].ID, "sqlite", "threads.db"), "sqlite fixture")
		backupFixtureWrite(t, filepath.Join(filepath.Dir(payload), "projects", "project", "README"), "snapshot project")
	})
	preview, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace,
		RestoreProjectsToNewDirs: true, DryRun: true,
	})
	if err != nil || len(preview.Projects) != 1 || !preview.Projects[0].WillWrite {
		t.Fatalf("project replacement preview failed: %+v, %v", preview, err)
	}
	projectTarget := preview.Projects[0].TargetPath
	backupFixtureWrite(t, filepath.Join(projectTarget, "raced"), "user data")
	oldStopSessions, oldStop := restoreStopSessionsHook, restoreStopReviewedHook
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		return []restoreStopSession{}, nil
	}
	restoreStopReviewedHook = func(_ harborService, _ context.Context, _ string, _ []string, _ bool) error {
		t.Fatal("replacement stopped sessions after its reviewed project target changed")
		return nil
	}
	t.Cleanup(func() { restoreStopSessionsHook, restoreStopReviewedHook = oldStopSessions, oldStop })
	_, err = (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspace,
		ExpectedStopSessionIDs: []string{}, RestoreProjectsToNewDirs: true,
		ExpectedProjectTargets: map[string]string{saved.WorkingDirectory: projectTarget}, StopRunning: true, Confirmed: true,
	})
	if err == nil || !strings.Contains(err.Error(), "non-empty") {
		t.Fatalf("replacement accepted a new non-empty project target after preview: %v", err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(projectTarget, "raced")); got != "user data" {
		t.Fatalf("replacement modified the raced project target: %q", got)
	}
}

func TestBackupRestoreReplacePreflightPreservesNewProjectFile(t *testing.T) {
	for _, afterJournal := range []bool{false, true} {
		t.Run(fmt.Sprintf("afterJournal=%t", afterJournal), func(t *testing.T) {
			base, root, _ := backupRestoreFixture(t)
			manifest, repo, workspace, profiles, saved := backupReplaceFixture(t, base, root)
			manifest.Projects = []backupProjectManifest{{ID: "project", OriginalPath: saved.WorkingDirectory, FileCount: 1}}
			backupFixtureHooks(t, manifest, func(_, payload string) {
				backupFixtureStage(t, payload, repo, profiles, []session{saved})
				backupFixtureWrite(t, filepath.Join(payload, "profiles", profiles[0].ID, "codex", "history"), "history")
				backupFixtureWrite(t, filepath.Join(payload, "profiles", profiles[0].ID, "sqlite", "threads.db"), "database")
				backupFixtureWrite(t, filepath.Join(filepath.Dir(payload), "projects", "project", "README"), "snapshot")
			})
			target := saved.WorkingDirectory + ".restored-" + shortBackupID("", restoreFixtureSnapshot)
			file := filepath.Join(target, "README")
			stop, write := restoreStopReviewedHook, updateReplaceRestoreJournal
			t.Cleanup(func() { restoreStopReviewedHook, updateReplaceRestoreJournal = stop, write })
			restoreStopReviewedHook = func(h harborService, ctx context.Context, root string, ids []string, magpie bool) error {
				if !afterJournal {
					backupFixtureWrite(t, file, "external")
				}
				return stop(h, ctx, root, ids, magpie)
			}
			journalWrites := 0
			updateReplaceRestoreJournal = func(stage string, journal restoreReplaceJournal) error {
				journalWrites++
				err := write(stage, journal)
				if err == nil && afterJournal {
					backupFixtureWrite(t, file, "external")
				}
				return err
			}
			_, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
				Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: workspace,
				ExpectedStopSessionIDs: []string{}, RestoreProjectsToNewDirs: true, StopRunning: true, Confirmed: true,
			})
			if err == nil || !strings.Contains(err.Error(), "non-empty") {
				t.Fatalf("replacement did not reject the raced target: %v", err)
			}
			if journalWrites > 1 || (journalWrites == 1) != afterJournal || backupFixtureMustRead(t, file) != "external" {
				t.Fatalf("preflight changed the external file or wrote an unexpected journal: writes=%d", journalWrites)
			}
			if _, err := os.Stat(backupRestoreStageDir(root)); !os.IsNotExist(err) {
				t.Fatalf("failed preflight left staging behind: %v", err)
			}
		})
	}
}

func TestBackupRestoreRollbackRejectsProjectChangesAfterSafetySnapshotStarts(t *testing.T) {
	for _, change := range []string{"modified", "created"} {
		t.Run(change, func(t *testing.T) {
			base, root, home := backupRestoreFixture(t)
			if err := ensureHome(root); err != nil {
				t.Fatal(err)
			}
			backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{
				Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{},
			})
			state := filepath.Join(root, "shortcuts.json")
			backupFixtureWrite(t, state, "live shortcuts")
			repo, project := filepath.Join(base, "repo"), filepath.Join(home, "project")
			first, edited := filepath.Join(project, "a.txt"), filepath.Join(project, "b.txt")
			backupFixtureWrite(t, first, "live first file")
			if change == "modified" {
				backupFixtureWrite(t, edited, "original")
				old := time.Unix(1000, 0)
				if err := os.Chtimes(edited, old, old); err != nil {
					t.Fatal(err)
				}
			}
			m := backupFixtureManifest(root)
			m.Projects = []backupProjectManifest{{ID: "project", OriginalPath: project, FileCount: 2}}
			backupFixtureHooks(t, m, func(extract, payload string) {
				backupFixtureStage(t, payload, repo, nil, nil)
				backupFixtureWrite(t, filepath.Join(payload, "state", "shortcuts.json"), "snapshot shortcuts")
				source := restoreExtractedPath(extract, project)
				backupFixtureWrite(t, filepath.Join(source, "a.txt"), "snapshot first file")
				backupFixtureWrite(t, filepath.Join(source, "b.txt"), "snapshot second file")
			})
			restorePreRollbackHook = func(_ context.Context, _ restoreOptions, projects []restoreOverlay) (backupRunResult, error) {
				if len(projects) != 1 || projects[0].target != project {
					t.Fatalf("pre-rollback projects: %+v", projects)
				}
				backupFixtureWrite(t, edited, "new edit")
				return backupRunResult{SnapshotID: restoreFixturePreSnapshot}, nil
			}
			result, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
				Repository: repo, Confirmed: true, OverwriteProjects: true,
			})
			if err == nil || !strings.Contains(err.Error(), "changed since the pre-rollback backup started: "+edited) ||
				result.PreRollbackSnapshot != restoreFixturePreSnapshot {
				t.Fatalf("rollback result: %+v, %v", result, err)
			}
			for path, want := range map[string]string{first: "live first file", edited: "new edit", state: "live shortcuts"} {
				if got := backupFixtureMustRead(t, path); got != want {
					t.Errorf("%s contains %q, want %q", path, got, want)
				}
			}
			if entries, err := os.ReadDir(project); err != nil || len(entries) != 2 {
				t.Errorf("project journal cleanup: %v, %v", entries, err)
			}
			if _, err := os.Lstat(rollbackStageDir(root)); !os.IsNotExist(err) {
				t.Errorf("restore staging cleanup: %v", err)
			}
		})
	}
}

func TestBackupRestoreRollbackPreservesLocalCredentials(t *testing.T) {
	base, root, home := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	repo, project := filepath.Join(base, "repo"), filepath.Join(home, "proj")
	backupFixtureWrite(t, filepath.Join(project, "README"), "local project")
	profileID := strings.Repeat("b", 32)
	profilePath := filepath.Join("profiles", profileID)
	homeID, err := profileDirectory(home, false)
	if err != nil {
		t.Fatal(err)
	}
	profiles := []profile{
		{ID: profileID, WorkspaceID: restoreFixtureWorkspace, Kind: profileIsolated, Clients: []profileClientHome{
			{ID: strings.Repeat("c", 32), Client: "codex", Home: filepath.Join(root, profilePath, "codex")},
			{ID: strings.Repeat("d", 32), Client: claudeClient, Home: filepath.Join(root, profilePath, "claude")},
		}},
		{ID: strings.Repeat("e", 32), WorkspaceID: restoreFixtureWorkspace, Kind: profileExisting, Clients: []profileClientHome{
			{ID: strings.Repeat("f", 32), Client: agyClient, Home: home, HomeIdentity: homeID},
		}},
	}
	credentials := map[string]string{
		filepath.Join(profilePath, "codex", "auth.json"):                         "current Codex login",
		filepath.Join(profilePath, "codex", "accounts", "saved.auth.json"):       "saved Codex login",
		filepath.Join(profilePath, "codex", "accounts", "backups", "saved.json"): "saved backup",
		filepath.Join(profilePath, "claude", ".credentials.json"):                "current Claude login",
		filepath.Join(profilePath, "claude", ".credentials.json.backup"):         "Claude backup",
		filepath.Join(profilePath, "claude", "nested", "Client-OAuth.json"):      "nested login",
		"magpie/bin/data/providers.json":                                         "current providers",
		"magpie/home/settings.json":                                              "current preferences",
		"magpie/web.key":                                                         "current web key",
	}
	for path, content := range credentials {
		backupFixtureWrite(t, filepath.Join(root, path), content)
	}
	for i := range profiles[0].Clients {
		client := &profiles[0].Clients[i]
		client.HomeIdentity, err = profileDirectory(client.Home, true)
		if err != nil {
			t.Fatal(err)
		}
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{
		Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: profiles,
	})
	layout := managedLayoutFor(filepath.Join(root, "magpie"))
	record := managedRecord{Address: "127.0.0.1:11111", WebAddress: "127.0.0.1:22222", ConfigDir: layout.DataDir, CodexCallerOnly: true}
	backupFixtureJSON(t, layout.Record, record)
	m := backupFixtureManifest(root)
	m.ManagedMagpie = &backupManagedMagpie{Address: "127.0.0.1:33333"}
	m.Projects = []backupProjectManifest{{ID: "project", OriginalPath: project, FileCount: 1}}
	backupFixtureHooks(t, m, func(extract, payload string) {
		backupFixtureStage(t, payload, repo, profiles, nil)
		backupFixtureWrite(t, filepath.Join(payload, profilePath, "codex", "history.jsonl"), "snapshot history")
		backupFixtureWrite(t, filepath.Join(payload, profilePath, "sqlite", "history.db"), "snapshot sqlite")
		backupFixtureWrite(t, filepath.Join(payload, profilePath, "claude", "settings.json"), "snapshot settings")
		backupFixtureWrite(t, filepath.Join(restoreExtractedPath(extract, project), "README"), "snapshot project")
	})
	opts := restoreOptions{Repository: repo, Confirmed: true, OverwriteProjects: true, SkipPreSnapshot: true}
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	for path, want := range credentials {
		if got := backupFixtureMustRead(t, filepath.Join(root, path)); got != want {
			t.Fatalf("local credential %s changed", path)
		}
	}
	if got, err := readManagedRecord(layout); err != nil || got == nil || *got != record {
		t.Fatalf("stopped local Magpie preferences changed: %+v, %v", got, err)
	}
	if backupFixtureMustRead(t, filepath.Join(root, profilePath, "codex", "history.jsonl")) != "snapshot history" ||
		backupFixtureMustRead(t, filepath.Join(project, "README")) != "snapshot project" {
		t.Fatal("rollback did not restore history and project files")
	}
}

func TestBackupRestoreRollbackSkipsCredentialsFromReplacedProfileHome(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	profileID := strings.Repeat("b", 32)
	rel := filepath.Join("profiles", profileID, "codex")
	liveHome := filepath.Join(root, rel)
	backupFixtureWrite(t, filepath.Join(liveHome, "auth.json"), "original login")
	identity, err := profileDirectory(liveHome, true)
	if err != nil {
		t.Fatal(err)
	}
	profiles := []profile{{ID: profileID, WorkspaceID: restoreFixtureWorkspace, Kind: profileIsolated,
		Clients: []profileClientHome{{ID: strings.Repeat("c", 32), Client: "codex", Home: liveHome, HomeIdentity: identity}},
	}}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{
		Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: profiles,
	})
	if err := os.Rename(liveHome, filepath.Join(base, "original-codex")); err != nil {
		t.Fatal(err)
	}
	candidates := []string{"auth.json", "accounts/saved.auth.json", "nested/Client-OAuth.json"}
	for _, path := range candidates {
		backupFixtureWrite(t, filepath.Join(liveHome, path), "replacement credential")
	}
	repo := filepath.Join(base, "repo")
	backupFixtureHooks(t, backupFixtureManifest(root), func(_, payload string) {
		backupFixtureStage(t, payload, repo, profiles, nil)
		backupFixtureWrite(t, filepath.Join(payload, rel, "history.jsonl"), "snapshot history")
		if err := os.Mkdir(filepath.Join(payload, "profiles", profileID, "sqlite"), 0700); err != nil {
			t.Fatal(err)
		}
	})
	result, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Repository: repo, Confirmed: true, SkipPreSnapshot: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], liveHome) ||
		!strings.Contains(result.Warnings[0], "directory identity") {
		t.Fatalf("credential warning: %v", result.Warnings)
	}
	for _, path := range candidates {
		if _, err := os.Lstat(filepath.Join(liveHome, path)); !os.IsNotExist(err) {
			t.Errorf("replacement credential %s was carried forward: %v", path, err)
		}
	}
	if got := backupFixtureMustRead(t, filepath.Join(liveHome, "history.jsonl")); got != "snapshot history" {
		t.Errorf("restored history: %q", got)
	}
}

func TestBackupRestoreNativePreRollbackCapturesOverwrite(t *testing.T) {
	restic := os.Getenv("AGENT_HARBOR_TEST_RESTIC_BIN")
	if restic == "" {
		t.Skip("set AGENT_HARBOR_TEST_RESTIC_BIN to run isolated native restic coverage")
	}
	base, root, home := backupRestoreFixture(t)
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	oldProject, target := filepath.Join(base, "original-project"), filepath.Join(home, "proj")
	backupFixtureWrite(t, filepath.Join(oldProject, "README"), "snapshot project")
	backupFixtureWrite(t, filepath.Join(target, "README"), "live project before overwrite")
	backupFixtureWrite(t, filepath.Join(target, ".harbor-backup-ignore"), "README\n")
	service, ctx := harborService{}, context.Background()
	if _, err := service.BackupInit(ctx, backupInitRequest{
		Repository: filepath.Join(base, "repo"), PasswordFromStdin: []byte("fixture password"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.BackupUpdateConfig(func(cfg *backupConfig) error {
		cfg.ExtraProjectDirs = []string{oldProject}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.BackupRun(ctx, backupRunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.BackupUpdateConfig(func(cfg *backupConfig) error {
		cfg.IncludeProjects = false
		cfg.ExtraProjectDirs = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	result, err := service.RestoreWorkspace(ctx, restoreOptions{
		Snapshot: snapshot.SnapshotID, Confirmed: true, OverwriteProjects: true, MapDirs: map[string]string{oldProject: target},
	})
	if err != nil || result.PreRollbackSnapshot == "" {
		t.Fatalf("rollback failed to make its safety snapshot: %+v, %v", result, err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(target, "README")); got != "snapshot project" {
		t.Fatalf("rollback did not overwrite the selected file: %q", got)
	}
	extract := filepath.Join(base, "safety-snapshot")
	safety, _, err := service.BackupExtractSnapshot(ctx, result.PreRollbackSnapshot, extract, backupListOptions{})
	if err != nil || !safety.IncludeProjects || len(safety.Projects) != 1 || safety.Projects[0].OriginalPath != target {
		t.Fatalf("safety snapshot omitted the overwrite target: %+v, %v", safety, err)
	}
	path := filepath.Join(restoreExtractedPath(extract, backupStageDir(root)), "projects", safety.Projects[0].ID, "README")
	if got := backupFixtureMustRead(t, path); got != "live project before overwrite" {
		t.Fatalf("safety snapshot contains %q", got)
	}
}

func TestBackupRestoreSwapFailureRecoversPreviousState(t *testing.T) {
	for _, failUndo := range []bool{false, true} {
		t.Run(fmt.Sprintf("recovery failure=%t", failUndo), func(t *testing.T) {
			base := t.TempDir()
			root, next, prev := filepath.Join(base, "root"), filepath.Join(base, "next"), filepath.Join(base, "prev")
			for dir, value := range map[string]string{root: "old", next: "new"} {
				backupFixtureWrite(t, filepath.Join(dir, "profiles.json"), value)
				backupFixtureWrite(t, filepath.Join(dir, "profiles", "payload"), value)
				backupFixtureWrite(t, backupConfigPath(dir), value)
			}
			fail := errors.New("injected rename failure")
			rename := func(from, to string) error {
				if from == filepath.Join(next, "profiles") ||
					failUndo && from == filepath.Join(prev, "profiles") {
					return fail
				}
				return os.Rename(from, to)
			}
			keep, err := swapRestoreState(root, next, prev, backupManifest{}, false, false, false, rename)
			if keep != failUndo || !errors.Is(err, fail) {
				t.Fatalf("swap failure recovery: %t, %v", keep, err)
			}
			if backupFixtureMustRead(t, filepath.Join(root, "profiles.json")) != "old" ||
				backupFixtureMustRead(t, backupConfigPath(root)) != "old" {
				t.Fatal("prior state files were lost")
			}
			profiles := root
			if failUndo {
				profiles = prev
			}
			if backupFixtureMustRead(t, filepath.Join(profiles, "profiles", "payload")) != "old" {
				t.Fatal("prior Profile payload was lost")
			}
		})
	}
}

func TestBackupRestoreRejectsRunningAndForeignMagpie(t *testing.T) {
	_, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	m := backupFixtureManifest(root)
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{}})
	backupFixtureHooks(t, m, nil)
	running, err := openRestoreLock(filepath.Join(root, "running-unrecorded.lock"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(running.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{Confirmed: true}); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Errorf("accepted a locked session runner: %v", err)
	}
	_ = running.Close()
	layout := managedLayoutFor(filepath.Join(root, "magpie"))
	if err := writeManagedRecord(layout, managedRecord{PID: os.Getpid(), Address: "https://foreign.invalid"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(suppressBackupHookEnv, "previous")
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{Confirmed: true, StopRunning: true}); err == nil || !strings.Contains(err.Error(), "unverifiable") {
		t.Fatalf("accepted unverified Magpie: %v", err)
	}
	if os.Getenv(suppressBackupHookEnv) != "previous" {
		t.Fatal("restore left backup hooks suppressed")
	}
}

func TestBackupRestoreDrainsProfileClientsBeforeSessions(t *testing.T) {
	_, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	binding := profileBinding{ProfileID: strings.Repeat("a", 32), EnvironmentID: strings.Repeat("b", 32), Client: "codex"}
	releaseClient, err := acquireProfileClient(ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseClient()
	type gateResult struct {
		release func()
		err     error
	}
	got := make(chan gateResult, 1)
	go func() {
		release, err := lockRestoreCommit(ctx, root)
		got <- gateResult{release, err}
	}()
	for {
		held, err := restoreFileLockHeld(filepath.Join(root, profileClientLockGate))
		if err != nil {
			t.Fatal(err)
		}
		if held {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("restore did not close the Profile lock gate")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if held, err := restoreFileLockHeld(filepath.Join(root, "sessions.lock")); held || err != nil {
		t.Fatalf("restore acquired sessions.lock before the active client drained: %t, %v", held, err)
	}
	binding.EnvironmentID = strings.Repeat("c", 32)
	clientCtx, cancelClient := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancelClient()
	if release, err := acquireProfileClient(clientCtx, binding); !errors.Is(err, context.DeadlineExceeded) {
		if release != nil {
			release()
		}
		t.Fatalf("new Profile lock bypassed the maintenance gate: %v", err)
	}
	releaseClient()
	result := <-got
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer result.release()
	if held, err := restoreFileLockHeld(filepath.Join(root, "sessions.lock")); !held || err != nil {
		t.Fatalf("restore did not acquire sessions.lock: %t, %v", held, err)
	}
}

func TestBackupRestoreReachableHerdrMustAnswer(t *testing.T) {
	backupRestoreFixture(t)
	// Keep the socket below Darwin's UNIX address length limit.
	root, err := os.MkdirTemp(os.TempDir(), "hr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	m := backupFixtureManifest(root)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{}})
	socket := filepath.Join(root, "herdr", "s")
	if err := os.Mkdir(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	server, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	t.Setenv("HERDR_SOCKET_PATH", socket)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := server.Accept()
			if err != nil {
				return
			}
			_ = c.Close() // Reachable server, unusable agent.list reply.
		}
	}()
	defer func() { _ = server.Close(); <-done }()
	backupFixtureHooks(t, m, nil)
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{Confirmed: true, SkipPreSnapshot: true}); err == nil || !strings.Contains(err.Error(), "verify Herdr") {
		t.Fatalf("restore ignored an invalid agent.list reply: %v", err)
	}
}

func TestBackupRestoreExtractionFailureRetry(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	m := backupFixtureManifest(filepath.Join(base, "source"))
	backupFixtureHooks(t, m, nil)
	extractErr := errors.New("fixture extraction error")
	restoreExtractSnapshotHook = func(context.Context, string, string, backupListOptions) (backupManifest, string, error) {
		return backupManifest{}, "", extractErr
	}
	opts := restoreOptions{Confirmed: true, Repository: filepath.Join(base, "repo")}
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), opts); !errors.Is(err, extractErr) {
		t.Fatalf("unexpected extraction result: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed fresh restore left state: %v %v", entries, err)
	}
	restoreExtractSnapshotHook = func(_ context.Context, id, extract string, _ backupListOptions) (backupManifest, string, error) {
		backupFixtureStage(t, restoreExtractedPath(extract, m.StageHarborPath), opts.Repository, nil, nil)
		return m, id, nil
	}
	if _, err := (harborService{}).RestoreWorkspace(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRebindRestoresProjectProfilesAndConnections(t *testing.T) {
	base, root, home := backupRestoreFixture(t)
	source := filepath.Join(base, "old-harbor")
	oldProject, newProject := filepath.Join(base, "old-project"), filepath.Join(base, "project")
	oldAGY, newAGY := filepath.Join(base, "old-agy"), filepath.Join(base, "new-agy")
	oldOther := filepath.Join(base, "old-codex")
	repo := filepath.Join(base, "repo")
	profileID, codexID, claudeID := strings.Repeat("b", 32), strings.Repeat("c", 32), strings.Repeat("d", 32)
	agyProfileID, agyID := strings.Repeat("e", 32), strings.Repeat("f", 32)
	existingProfile, existingID := strings.Repeat("1", 32), strings.Repeat("2", 32)
	relAGY := filepath.Join("shared", "existing", agyProfileID, agyID)
	backupFixtureWrite(t, filepath.Join(newProject, "node_modules", "keep"), "unchanged")
	backupFixtureWrite(t, filepath.Join(newProject, "README"), "before")
	backupFixtureWrite(t, filepath.Join(home, ".agents", "skills", "local"), "keep")
	backupFixtureWrite(t, filepath.Join(oldOther, "auth.json"), "unrelated login")
	m := backupFixtureManifest(source)
	m.IncludeCredentials, m.IncludeExistingClients, m.SharedSkillsIncluded = true, true, true
	m.ManagedMagpie = &backupManagedMagpie{Address: "127.0.0.1:49123", WebAddress: "http://127.0.0.1:49124", CodexCallerOnly: true, DataIncluded: true}
	m.Projects = []backupProjectManifest{{ID: "proj", OriginalPath: oldProject, FileCount: 2, EmptyDirs: []string{"empty/subdir"}}}
	m.ExistingClients = []backupExistingClientManifest{{ProfileID: agyProfileID, EnvironmentID: agyID, Client: agyClient,
		OriginalHome: oldAGY, StageRelPath: relAGY}}
	oldProfileDir := filepath.Join(source, "profiles", profileID)
	profiles := []profile{
		{ID: profileID, WorkspaceID: restoreFixtureWorkspace, Kind: profileIsolated, Clients: []profileClientHome{
			{ID: codexID, Client: "codex", Home: filepath.Join(oldProfileDir, "codex"), SQLite: filepath.Join(oldProfileDir, "sqlite")},
			{ID: claudeID, Client: claudeClient, Home: filepath.Join(oldProfileDir, "claude")},
		}},
		{ID: agyProfileID, WorkspaceID: restoreFixtureWorkspace, Kind: profileExisting, Clients: []profileClientHome{
			{ID: agyID, Client: agyClient, Home: oldAGY, HomeIdentity: "source-id"},
		}},
		{ID: existingProfile, WorkspaceID: restoreFixtureWorkspace, Kind: profileExisting,
			OriginalPaths: map[string]*string{"CODEX_HOME": &oldOther}, Clients: []profileClientHome{
				{ID: existingID, Client: "codex", Home: oldOther, SQLite: oldOther, HomeIdentity: "source-id", SQLiteIdentity: "source-id"},
			}},
	}
	start := time.Now().UTC().Add(time.Hour)
	codex := session{ID: strings.Repeat("3", 32), CLI: "codex", WorkingDirectory: oldProject, Started: true, LastStartedAt: &start,
		Profile:   &profileBinding{WorkspaceID: restoreFixtureWorkspace, ProfileID: profileID, EnvironmentID: codexID, Client: "codex"},
		CodexHome: filepath.Join(oldProfileDir, "codex"), RunToken: "saved-run", HerdrPane: "p3", HerdrTab: "t2", HerdrSocketIdentity: "saved-socket-id",
		RunnerPID: 111, ProcessGroup: 222, StopRequested: true, HerdrSocket: "/old.sock", HerdrAgentName: "old",
		CodexServerPID: 333, CodexServerSocket: "/app.sock", CodexServerSocketID: "app-id", Ended: &endedEvidence{Source: "old-shell"},
		InstanceSnapshot: &magpieInstance{ID: managedInstanceID, Kind: "managed", ConfigDir: filepath.Join(source, "magpie", "bin", "data")},
		Candidates:       []candidateEvidence{{ID: "old", Directory: oldProject}},
		CodexOptions:     &codexOptions{WritableDirs: []string{oldProject, oldProject}}}
	claude := session{ID: strings.Repeat("4", 32), CLI: claudeClient, WorkingDirectory: oldProject,
		Profile:           &profileBinding{WorkspaceID: restoreFixtureWorkspace, ProfileID: profileID, EnvironmentID: claudeID, Client: claudeClient},
		ClaudeEnvironment: &claudeSessionEnvironment{AuthMethod: "oauth", BaseURL: "https://fixture.invalid"}}
	agy := session{ID: strings.Repeat("5", 32), CLI: agyClient, WorkingDirectory: oldProject,
		Profile:        &profileBinding{WorkspaceID: restoreFixtureWorkspace, ProfileID: agyProfileID, EnvironmentID: agyID, Client: agyClient},
		AGYEnvironment: &agySessionEnvironment{ProjectIdentity: "old", HistoryIdentity: "old"},
		AGYOptions:     &agyOptions{AdditionalDirs: []string{oldProject, oldProject}}}
	m.SessionsCount = 3
	const preview = "{\"workspace\":\"w2\",\"run_token\":\"saved-run\"}\n"
	hookLog := filepath.Join(base, "hook.log")
	program := filepath.Join(base, "fake-herdr")
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'herdr 0.9.5'; exit 0; fi\n" +
		"printf '%s|%s|%s|%s\\n' \"$3\" \"$CODEX_HOME\" \"$CLAUDE_CONFIG_DIR\" \"$TMPDIR\" >> \"$BACKUP_RESTORE_HOOK_LOG\"\nexit 1\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_HERDR_BIN", program)
	t.Setenv("BACKUP_RESTORE_HOOK_LOG", hookLog)

	backupFixtureHooks(t, m, func(extract, payload string) {
		backupFixtureStage(t, payload, repo, profiles, []session{codex, claude, agy})
		path := filepath.Join(payload, "state", "sessions.json")
		data := strings.Replace(backupFixtureMustRead(t, path), "[{", "[{\"future_field\":42,", 1)
		backupFixtureWrite(t, path, data)
		backupFixtureWrite(t, filepath.Join(payload, "state", "stopped-previews", codex.ID+".json"), preview)
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profileID, "codex", "config.toml"), "sqlite_home = '/old/sqlite'\nlog_dir = '/old/log'\n")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profileID, "sqlite", "history.sqlite"), "fixture")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profileID, "claude", "settings.json"), "{\"disableAllHooks\":true}")
		backupFixtureWrite(t, filepath.Join(payload, relAGY, "home", ".gemini", "antigravity-cli", "history"), "fixture")
		backupFixtureWrite(t, filepath.Join(payload, "shared", "skills", "restored"), "skill")
		backupFixtureWrite(t, filepath.Join(payload, "magpie", "bin", "data", "settings"), "fixture")
		backupFixtureWrite(t, filepath.Join(payload, "magpie", "home", "settings"), "fixture")
		backupFixtureWrite(t, filepath.Join(payload, "magpie", "web.key"), "fixture")
		backupFixtureJSON(t, filepath.Join(payload, "state", "magpie.json"), magpieRegistry{Instances: []magpieInstance{*codex.InstanceSnapshot}})
		src := filepath.Join(filepath.Dir(payload), "projects", m.Projects[0].ID)
		backupFixtureWrite(t, filepath.Join(src, "README"), "snapshot")
		if err := os.Symlink("README", filepath.Join(src, "link")); err != nil {
			t.Fatal(err)
		}
	})
	opts := restoreOptions{Confirmed: true, OverwriteProjects: true, OverwriteShared: true, SavePassword: true,
		PasswordFromStdin: []byte("fixture-password"), Repository: repo, MapDirs: map[string]string{oldProject: newProject, oldAGY: newAGY}}
	result, err := (harborService{}).RestoreWorkspace(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if result.Mode != restoreCrossHost || result.TargetWorkspaceID == m.SourceWorkspaceID || !validID(result.TargetWorkspaceID) ||
		result.WriteAuthorized || result.ReboundProfiles != 3 || result.RestoredSessions != 3 {
		t.Fatalf("cross-host result: %#v", result)
	}
	for file, content := range map[string]string{
		filepath.Join(newProject, "node_modules", "keep"): "unchanged",
		filepath.Join(newProject, "README"):               "snapshot", filepath.Join(newProject, "link"): "snapshot",
		filepath.Join(home, ".agents", "skills", "local"): "keep", filepath.Join(home, ".agents", "skills", "restored"): "skill",
		filepath.Join(root, "stopped-previews", codex.ID+".json"): preview, backupRepoKeyPath(root): "fixture-password\n",
	} {
		if backupFixtureMustRead(t, file) != content {
			t.Fatalf("unexpected contents at %s", file)
		}
	}
	if info, err := os.Stat(filepath.Join(newProject, "empty", "subdir")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory was not restored: %v", err)
	}

	registry, err := readRestoreRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	c, cl := registry.Profiles[0].Clients[0], registry.Profiles[0].Clients[1]
	for _, pair := range [][2]string{{c.Home, c.HomeIdentity}, {c.SQLite, c.SQLiteIdentity}, {c.Runtime, c.RuntimeIdentity}, {cl.Runtime, cl.RuntimeIdentity}} {
		identity, err := profileDirectory(pair[0], true)
		if err != nil || identity != pair[1] || !restoreContains(filepath.Join(root, "profiles", profileID), pair[0]) {
			t.Fatalf("Profile directory mismatch: %v, %v", pair, err)
		}
	}
	if c := registry.Profiles[2].Clients[0]; c.HomeIdentity != "" || c.SQLiteIdentity != "" ||
		*registry.Profiles[2].OriginalPaths["CODEX_HOME"] != oldOther {
		t.Fatal("an unrestored existing client was trusted or its original path changed")
	}
	set, err := readSessionSet(root)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := exportLiveSessions(root, set)
	if err != nil {
		t.Fatal(err)
	}
	sessions := rows.records
	got, gotClaude, gotAGY := sessions[0], sessions[1], sessions[2]
	if got.Profile.WorkspaceID != result.TargetWorkspaceID || got.WorkingDirectory != newProject ||
		got.CodexHome != c.Home || len(got.Candidates) != 1 || got.Candidates[0].Directory != newProject ||
		len(got.CodexOptions.WritableDirs) != 1 || got.CodexOptions.WritableDirs[0] != newProject ||
		got.RunnerPID != 0 || got.ProcessGroup != 0 || got.CodexServerPID != 0 || got.HerdrSocket != "" ||
		got.HerdrAgentName != "" || got.CodexServerSocket != "" || got.CodexServerSocketID != "" || got.StopRequested || got.Ended != nil ||
		got.RunToken != codex.RunToken || got.HerdrSocketIdentity != codex.HerdrSocketIdentity || got.HerdrTab != codex.HerdrTab || got.HerdrPane != codex.HerdrPane ||
		got.LastExitAt == nil || !got.LastExitAt.Equal(start) || len(got.Overrides) != 1 || string(rows.extras[got.ID]["future_field"]) != "42" {
		t.Fatalf("incorrect rebound session: %#v", got)
	}
	projectID, err := observedDirectoryIdentity(newProject)
	if err != nil {
		t.Fatal(err)
	}
	historyID, err := profileDirectory(filepath.Join(newAGY, ".gemini", "antigravity-cli"), false)
	if err != nil {
		t.Fatal(err)
	}
	if a := gotAGY.AGYEnvironment; a.HistoryIdentity != historyID || a.ProjectIdentity != projectID ||
		len(gotAGY.AGYOptions.AdditionalDirs) != 1 || gotAGY.AGYOptions.AdditionalDirs[0] != newProject {
		t.Fatalf("incorrect rebound AGY evidence: %#v", a)
	}
	if clEnv := gotClaude.ClaudeEnvironment; clEnv.ConfigDir != cl.Home || clEnv.ConfigIdentity != cl.HomeIdentity ||
		clEnv.ProjectIdentity != projectID || clEnv.AuthMethod != "oauth" || clEnv.BaseURL != "https://fixture.invalid" {
		t.Fatalf("incorrect rebound Claude evidence: %#v", clEnv)
	}
	if gotClaude.ClaudeTranscriptProject != nil ||
		!strings.Contains(strings.Join(result.ManualSteps, "\n"), "the snapshot did not supply the original Profile transcript and Conversation ID") ||
		!strings.Contains(strings.Join(result.Warnings, "\n"), "sqlite_home") ||
		!strings.Contains(strings.Join(result.Warnings, "\n"), "log_dir") ||
		!strings.Contains(strings.Join(result.Warnings, "\n"), "Could not refresh Herdr codex hooks") {
		t.Fatalf("missing rebind warnings: %#v", result)
	}
	if hook := backupFixtureMustRead(t, hookLog); hook != "codex|"+c.Home+"||"+c.Runtime+"\n" {
		t.Fatalf("hook installer used the wrong Profile environment: %q", hook)
	}
	layout := managedLayoutFor(filepath.Join(root, "magpie"))
	record, err := readManagedRecord(layout)
	if err != nil || record == nil || record.PID != 0 || record.Executable != "" || record.Digest != "" ||
		record.ConfigDir != layout.DataDir || record.Address != m.ManagedMagpie.Address || record.WebAddress != m.ManagedMagpie.WebAddress ||
		!record.CodexCallerOnly || got.InstanceSnapshot.ConfigDir != layout.DataDir {
		t.Fatalf("invalid managed Magpie record: %#v, %v", record, err)
	}
	var magpie magpieRegistry
	if err := readRestoreJSON(filepath.Join(root, "magpie.json"), &magpie); err != nil || magpie.Instances[0].ConfigDir != layout.DataDir {
		t.Fatalf("invalid rebound Magpie registry: %#v, %v", magpie, err)
	}
	cfg, ok, err := readBackupConfig(root)
	if err != nil || !ok || cfg.WriteAuthorized || cfg.ScheduleMinutes != 0 || cfg.WriterWorkspaceID != restoreFixtureWorkspace {
		t.Fatalf("unexpected restored backup config: %#v, %v", cfg, err)
	}
}

func TestBackupRebindPreparedRemoteWorkspace(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "herdr"), 0700); err != nil {
		t.Fatal(err)
	}
	remoteID := strings.Repeat("2", 32)
	remote := remoteWorkspace{Version: 1, ID: remoteID, State: root, Session: herdrSession,
		Herdr: filepath.Join(root, "herdr", "native"), Executable: filepath.Join(root, "herdr", "bin", "remote-herdr-"+remoteID),
		Environment: []string{originalEnvKey + "=prepared", "AGENT_HARBOR_BRIDGE_HOME=" + root,
			"XDG_STATE_HOME=" + filepath.Join(root, "herdr", "state"), "HERDR_CONFIG_PATH=" + filepath.Join(root, "herdr", "config", "herdr.toml")}}
	backupFixtureJSON(t, remoteContextPath(root), remote)
	for _, name := range []string{"remote-prepare.lock", "herdr-open.lock"} {
		backupFixtureWrite(t, filepath.Join(root, name), "")
	}
	m := backupFixtureManifest(filepath.Join(base, "source"))
	m.ManagedMagpie = &backupManagedMagpie{Address: "127.0.0.1:49123"}
	repo := filepath.Join(base, "repo")
	backupFixtureHooks(t, m, func(_, payload string) { backupFixtureStage(t, payload, repo, nil, nil) })
	result, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{Confirmed: true, HarborOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Mode != restoreCrossHost || result.TargetWorkspaceID != remoteID || len(result.ManualSteps) != 1 {
		t.Fatalf("prepared workspace restore: %#v", result)
	}
	registry, err := readRestoreRegistry(root)
	if err != nil || registry.WorkspaceID != remoteID {
		t.Fatalf("prepared workspace Profile registry: %#v, %v", registry, err)
	}
	workspace, err := readRemoteWorkspace(root)
	if err != nil || workspace.ID != remoteID {
		t.Fatalf("remote context was changed: %#v, %v", workspace, err)
	}
}

func TestBackupRestoreExternalOverlayUndo(t *testing.T) {
	base := t.TempDir()
	src, target := filepath.Join(base, "src"), filepath.Join(base, "target")
	backupFixtureWrite(t, filepath.Join(src, "file"), "new")
	backupFixtureWrite(t, filepath.Join(target, "file"), "old")
	backupFixtureWrite(t, filepath.Join(target, "node_modules", "keep"), "keep")
	o, _, err := newRestoreOverlay(src, target, []string{"empty/sub"}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	change, err := o.apply(context.Background(), "")
	if err != nil {
		_ = change.finish(false)
		t.Fatal(err)
	}
	if backupFixtureMustRead(t, filepath.Join(target, "file")) != "new" {
		t.Fatal("restored file was not written")
	}
	if err := change.finish(false); err != nil {
		t.Fatal(err)
	}
	if backupFixtureMustRead(t, filepath.Join(target, "file")) != "old" ||
		backupFixtureMustRead(t, filepath.Join(target, "node_modules", "keep")) != "keep" {
		t.Fatal("previous project files were lost")
	}
	if _, err := os.Lstat(filepath.Join(target, "empty")); !os.IsNotExist(err) {
		t.Fatalf("failed restore left an empty directory: %v", err)
	}
	if _, _, err := newRestoreOverlay(src, target, []string{"../escape"}, false, true); err == nil {
		t.Fatal("accepted an escaping empty directory")
	}
	if err := os.Symlink("../escape", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := newRestoreOverlay(src, target, nil, true, true); err == nil {
		t.Fatal("accepted an escaping symbolic link")
	}
}

func TestBackupDaemonSchedule(t *testing.T) {
	old := daemonScheduledBackupHook
	t.Cleanup(func() { daemonScheduledBackupHook = old })
	now := time.Now()
	ticks := make(chan time.Time, 6)
	for _, elapsed := range []int{1, 5, 6, 9, 10, 11} {
		ticks <- now.Add(time.Duration(elapsed) * time.Minute)
	}
	close(ticks)
	calls, reads := 0, 0
	daemonScheduledBackupHook = func(ctx context.Context) (backupRunResult, error) {
		if ctx.Err() != nil {
			t.Fatal("scheduler ran a cancelled backup")
		}
		calls++
		if calls == 1 {
			return backupRunResult{}, errors.New("fixture repository failure")
		}
		return backupRunResult{Skipped: true, SkipReason: "unmounted"}, nil
	}
	err := backupDaemonSchedule(context.Background(), now, ticks, func() (int, error) {
		reads++
		if reads == 6 {
			return 0, errBackupWriteNotAllowed
		}
		return 5, nil
	})
	if err != nil || calls != 2 || reads != 6 {
		t.Fatalf("schedule called backup %d times over %d ticks: %v", calls, reads, err)
	}
}

func TestBackupDaemonChild(t *testing.T) {
	if !strings.HasPrefix(os.Getenv(processStartedAtVariable), "backup-daemon:") {
		return
	}
	if err := runBackupDaemonWorker(nil); err != nil {
		t.Fatal(err)
	}
}

func TestBackupDaemonOwnershipAndLifecycle(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{}})
	cfg := defaultBackupConfig()
	cfg.Repository, cfg.ScheduleMinutes = filepath.Join(base, "repo"), 5
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if executable, err = filepath.EvalSymlinks(executable); err != nil {
		t.Fatal(err)
	}
	const testChild = "-test.run=^TestBackupDaemonChild$"
	if err := launchBackupDaemon(root, executable, testChild); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stopBackupDaemon(root) })
	first := readBackupDaemonStatus(root)
	if !first.Running || first.PID == os.Getpid() || first.WorkspaceID != restoreFixtureWorkspace || first.IntervalMinutes != 5 {
		t.Fatalf("unverified daemon status: %#v", first)
	}
	if err := launchBackupDaemon(root, executable, testChild); err != nil || readBackupDaemonStatus(root).PID != first.PID {
		t.Fatalf("starting the daemon twice changed the worker: %v", err)
	}
	var out bytes.Buffer
	if err := runBackupDaemonCommand([]string{"status", "--json"}, &out); err != nil || !strings.Contains(out.String(), "\"running\":true") {
		t.Fatalf("daemon status command: %q, %v", out.String(), err)
	}
	if err := stopBackupDaemon(root); err != nil || readBackupDaemonStatus(root).Running {
		t.Fatalf("failed to stop the owned daemon: %v", err)
	}
	// A locked file and a PID alone cannot authorize signalling a process.
	nonce := strings.Repeat("9", 32)
	forged := backupDaemonRecord{backupDaemonStatus: first, Executable: executable, Token: "backup-daemon:" + restoreFixtureWorkspace + ":" + nonce}
	forged.PID = os.Getpid()
	backupFixtureJSON(t, backupDaemonStatePath(root), forged)
	if status := readBackupDaemonStatus(root); status.Running {
		t.Fatal("stale daemon.json appeared to be running without the lock")
	}
	lock, err := openRestoreLock(backupDaemonLockPath(root), false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if err := stopBackupDaemon(root); err == nil || !strings.Contains(err.Error(), "ownership") {
		t.Fatalf("a foreign PID was accepted: %v", err)
	}
	cfg.WriteAuthorized = false
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	if err := launchBackupDaemon(root, executable, testChild); !errors.Is(err, errBackupWriteNotAllowed) {
		t.Fatalf("daemon starts without write authorization: %v", err)
	}
}

func TestBackupRestoreCLIHelpAndInvalidInput(t *testing.T) {
	var out bytes.Buffer
	if err := runRestoreCommand([]string{"--help"}, strings.NewReader(""), &out); err != nil || !strings.Contains(out.String(), "-overwrite-shared") {
		t.Fatalf("restore help: %q, %v", out.String(), err)
	}
	for _, args := range [][]string{
		{"--map-dir", "x=/a"}, {"--map-dir", "/a=/b", "--map-dir", "/a=/c"},
		{"--password-file", "/p", "--password-stdin"}, {"--password-stdin"}, {"extra"}, {"--unknown"},
	} {
		if err := runRestoreCommand(args, strings.NewReader(""), &out); err == nil {
			t.Errorf("accepted invalid flags: %v", args)
		}
	}
	out.Reset()
	if err := runBackupDaemonCommand([]string{"-h"}, &out); err != nil || !strings.Contains(out.String(), "start|stop|status") {
		t.Fatalf("daemon help: %q, %v", out.String(), err)
	}
}

func TestBackupRestoreWorkspaceIdentityGate(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{
		Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{},
	})
	m := backupFixtureManifest(root)
	target, err := classifyRestoreTarget(root, m, nil)
	if err != nil || target.mode != restoreRollback || target.workspaceID != restoreFixtureWorkspace {
		t.Fatalf("initialized workspace was not recognized: %#v, %v", target, err)
	}
	if _, err := classifyRestoreTargetMode(root, m, nil, true); err == nil || !strings.Contains(err.Error(), "use the existing rollback flow") {
		t.Fatalf("same-workspace snapshot was accepted for replacement: %v", err)
	}
	foreignID := m
	foreignID.SourceWorkspaceID = strings.Repeat("e", 32)
	if replace, err := classifyRestoreTargetMode(root, foreignID, nil, true); err != nil || replace.mode != restoreReplace || replace.workspaceID != restoreFixtureWorkspace {
		t.Fatalf("foreign snapshot did not target the current workspace by ID: %+v, %v", replace, err)
	}
	for _, foreign := range []backupManifest{foreignID, backupFixtureManifest(filepath.Join(base, "another-harbor"))} {
		if _, err := classifyRestoreTarget(root, foreign, nil); err == nil || !strings.Contains(err.Error(), "unrelated state") {
			t.Errorf("accepted foreign workspace %s at %s: %v", foreign.SourceWorkspaceID, foreign.SourceBridgeHome, err)
		}
	}
}

func TestBackupRestoreRejectsChangedExtraction(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	m := backupFixtureManifest(filepath.Join(base, "source"))
	backupFixtureHooks(t, m, nil)
	restoreExtractSnapshotHook = func(_ context.Context, id, _ string, _ backupListOptions) (backupManifest, string, error) {
		altered := m
		altered.SessionsCount++
		return altered, id, nil
	}
	_, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{Confirmed: true})
	if err == nil || !strings.Contains(err.Error(), "differs from the reviewed manifest") {
		t.Fatalf("restore accepted substituted snapshot state: %v", err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("substituted snapshot left workspace state: %v %v", entries, err)
	}
}

func TestBackupRestoreReplaceCrashBatchJournal(t *testing.T) {
	for _, point := range []string{"before batch", "before project changes", "partial project and state changes", "legacy v1 preimages"} {
		t.Run(point, func(t *testing.T) {
			base, root, _ := backupRestoreFixture(t)
			if err := ensureHome(root); err != nil {
				t.Fatal(err)
			}
			tx := restoreTransaction{root: root}
			if point == "before batch" {
				tx.replacementID = strings.Repeat("c", 32)
			}
			if err := os.MkdirAll(backupRootDir(root), 0700); err != nil {
				t.Fatal(err)
			}
			if err := tx.createStage(); err != nil {
				t.Fatal(err)
			}
			targetWorkspace := strings.Repeat("b", 32)
			backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: targetWorkspace})
			state := backupConfigPath(root)
			project := filepath.Join(base, "project")
			backupFixtureWrite(t, state, "old state")
			backupFixtureWrite(t, filepath.Join(project, "old"), "before")
			backupFixtureWrite(t, filepath.Join(project, "untouched"), "unchanged")
			if err := os.Chmod(filepath.Join(project, "old"), 0755); err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(tx.next, "project")
			backupFixtureWrite(t, filepath.Join(source, "old"), "overlay")
			backupFixtureWrite(t, filepath.Join(source, "new", "file"), "new file")
			backupFixtureWrite(t, filepath.Join(source, "untouched"), "future overlay")
			overlay, _, err := newRestoreOverlay(source, project, []string{"empty/nested"}, false, true)
			if err != nil {
				t.Fatal(err)
			}
			result := restoreResult{SnapshotID: restoreFixtureSnapshot, SourceWorkspaceID: restoreFixtureWorkspace,
				TargetWorkspaceID: targetWorkspace}
			writes := 0
			write := updateReplaceRestoreJournal
			updateReplaceRestoreJournal = func(stage string, journal restoreReplaceJournal) error {
				writes++
				return write(stage, journal)
			}
			t.Cleanup(func() { updateReplaceRestoreJournal = write })
			if err := tx.prepareSwitch(result, "", []string{"profiles.json", "backup/backup.json"}); err != nil {
				t.Fatal(err)
			}
			if point == "before batch" {
				if err := tx.archiveProjectFile(context.Background(), project, "old"); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := tx.archiveReplaceProjectOverlays(context.Background(), []restoreOverlay{overlay}); err != nil {
					t.Fatal(err)
				}
				var journal restoreReplaceJournal
				if err := readRestoreJSON(restoreReplaceJournalFile(tx.stage), &journal); err != nil ||
					writes != 1 || len(journal.ProjectFiles) != 3 || len(journal.ProjectDirectories) != 3 {
					t.Fatalf("expected one batch write with all preimages: %+v, writes=%d, err=%v", journal, writes, err)
				}
				if point == "legacy v1 preimages" {
					legacy := filepath.Join(root, tx.journal.ArchiveRel)
					if err := os.MkdirAll(legacy, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(filepath.Join(tx.stage, "projects"), filepath.Join(legacy, "projects")); err != nil {
						t.Fatal(err)
					}
				}
				if point == "partial project and state changes" || point == "legacy v1 preimages" {
					overlay.entries = overlay.entries[:len(overlay.entries)-1]
					change, err := overlay.apply(context.Background(), tx.projectScratch())
					if err != nil {
						t.Fatal(err)
					}
					_ = change.root.Close()
					if err := os.MkdirAll(backupRootDir(tx.prev), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(state, backupConfigPath(tx.prev)); err != nil {
						t.Fatal(err)
					}
					backupFixtureWrite(t, state, "new state")
					if err := os.Rename(filepath.Join(root, "profiles.json"), filepath.Join(tx.prev, "profiles.json")); err != nil {
						t.Fatal(err)
					}
					backupFixtureWrite(t, filepath.Join(project, "new", "external"), "keep external data")
				}
			}
			if point == "partial project and state changes" {
				running, err := openRestoreLock(filepath.Join(root, "running-fixture.lock"), true)
				if err != nil {
					t.Fatal(err)
				}
				defer running.Close()
				if err := syscall.Flock(int(running.Fd()), syscall.LOCK_EX); err != nil {
					t.Fatal(err)
				}
				if err := recoverReplaceRestoreStageIfPresent(context.Background(), root); err == nil ||
					!strings.Contains(err.Error(), "still running") || backupFixtureMustRead(t, state) != "new state" {
					t.Fatalf("recovery touched live state before quiescence: %v", err)
				}
				if err := running.Close(); err != nil {
					t.Fatal(err)
				}
				rename, fail := restoreReplaceRename, errors.New("injected interruption while restoring state")
				restoreReplaceRename = func(_, _ string) error { return fail }
				err = recoverReplaceRestoreStageIfPresent(context.Background(), root)
				restoreReplaceRename = rename
				if !errors.Is(err, fail) {
					t.Fatalf("expected interrupted recovery, got %v", err)
				}
			}
			synced := map[string]int{}
			syncDir := syncRestoreDirectory
			syncRestoreDirectory = func(dir string) error {
				err := syncDir(dir)
				if err == nil {
					synced[dir]++
				}
				return err
			}
			t.Cleanup(func() { syncRestoreDirectory = syncDir })
			// Simulate a process exit by recovering without calling tx.finish.
			if point == "before batch" {
				if _, err := os.Lstat(restoreReplaceJournalFile(tx.stage)); !os.IsNotExist(err) || writes != 0 {
					t.Fatalf("staging a preimage prematurely published the journal: %v, writes=%d", err, writes)
				}
				if err := recoverWorkspaceReplacementStage(context.Background(), root); err != nil {
					t.Fatalf("recover stage before journal: %v", err)
				}
			} else if err := recoverReplaceRestoreStageIfPresent(context.Background(), root); err != nil {
				t.Fatalf("recover: %v", err)
			}
			if point == "partial project and state changes" {
				for _, dir := range []string{project, filepath.Join(project, "new"), backupRootDir(root), backupRootDir(tx.prev)} {
					if synced[dir] != 1 {
						t.Errorf("replay synced %s %d times, want once", dir, synced[dir])
					}
				}
			}
			if err := recoverReplaceRestoreStageIfPresent(context.Background(), root); err != nil {
				t.Fatalf("second recovery: %v", err)
			}
			for path, want := range map[string]string{state: "old state", filepath.Join(project, "old"): "before",
				filepath.Join(project, "untouched"): "unchanged"} {
				if got := backupFixtureMustRead(t, path); got != want {
					t.Errorf("%s = %q, want %q", path, got, want)
				}
			}
			if info, err := os.Stat(filepath.Join(project, "old")); err != nil || info.Mode().Perm() != 0755 {
				t.Fatalf("project mode changed during recovery: %v, %v", info, err)
			}
			for _, path := range []string{tx.stage, filepath.Join(project, tx.projectScratch()),
				filepath.Join(project, "new", "file"), filepath.Join(project, "empty"), filepath.Join(root, tx.journal.ArchiveRel)} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Errorf("%s should be absent: %v", path, err)
				}
			}
			if point == "partial project and state changes" || point == "legacy v1 preimages" {
				if got := backupFixtureMustRead(t, filepath.Join(project, "new", "external")); got != "keep external data" {
					t.Errorf("external directory content changed: %q", got)
				}
			}
		})
	}
}

func TestBackupRestoreReplaceCrashAfterJournalRename(t *testing.T) {
	for _, phase := range []string{"committed", "archived"} {
		t.Run(phase, func(t *testing.T) { testBackupRestoreReplaceJournalRename(t, phase) })
	}
}

func testBackupRestoreReplaceJournalRename(t *testing.T, phase string) {
	t.Helper()
	base, root, _ := backupRestoreFixture(t)
	manifest, repo, workspaceID, profiles, saved := backupReplaceFixture(t, base, root)
	manifest.Projects = []backupProjectManifest{{ID: "project", OriginalPath: saved.WorkingDirectory, FileCount: 1}}
	project := filepath.Join(saved.WorkingDirectory, "README")
	backupFixtureWrite(t, project, "current project")
	backupFixtureHooks(t, manifest, func(_, payload string) {
		backupFixtureStage(t, payload, repo, profiles, []session{saved})
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profiles[0].ID, "codex", "history"), "fixture history")
		backupFixtureWrite(t, filepath.Join(payload, "profiles", profiles[0].ID, "sqlite", "threads.db"), "fixture database")
		backupFixtureWrite(t, filepath.Join(payload, "state", "shortcuts.json"), "snapshot shortcuts")
		backupFixtureWrite(t, filepath.Join(filepath.Dir(payload), "projects", "project", "README"), "snapshot project")
	})
	syncDir := syncRestoreDirectory
	projectSyncs := 0
	syncRestoreDirectory = func(dir string) error {
		err := syncDir(dir)
		if err == nil && dir == filepath.Dir(project) {
			projectSyncs++
		}
		return err
	}
	t.Cleanup(func() { syncRestoreDirectory = syncDir })
	write := updateReplaceRestoreJournal
	t.Cleanup(func() { updateReplaceRestoreJournal = write })
	updateReplaceRestoreJournal = func(stage string, journal restoreReplaceJournal) error {
		if journal.Phase == "committed" && projectSyncs != 1 {
			t.Errorf("wrote committed journal after %d project-directory syncs, want once", projectSyncs)
		}
		if err := write(stage, journal); err != nil {
			return err
		}
		if journal.Phase == phase {
			return errors.New("injected directory sync failure after journal rename")
		}
		return nil
	}
	result, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Snapshot: restoreFixtureSnapshot, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: workspaceID,
		ExpectedStopSessionIDs: []string{}, OverwriteProjects: true, StopRunning: true, Confirmed: true,
	})
	if err != nil || result.OldStateArchive == "" {
		t.Fatalf("replacement did not finish from committed journal: %+v / %v", result, err)
	}
	if got := backupFixtureMustRead(t, project); got != "snapshot project" {
		t.Errorf("committed project was reverted: %q", got)
	}
	if got := backupFixtureMustRead(t, filepath.Join(root, "shortcuts.json")); got != "snapshot shortcuts" {
		t.Errorf("committed state was reverted: %q", got)
	}
	archive, err := readReplaceArchive(root, result.OldStateArchive)
	if err != nil || len(archive.ProjectFiles) != 1 {
		t.Fatalf("archive not published: %+v / %v", archive, err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(result.OldStateArchive, archive.ProjectFiles[0].ArchivePath)); got != "current project" {
		t.Errorf("old project preimage was lost: %q", got)
	}
	if err := recoverReplaceRestoreStageIfPresent(context.Background(), root); err != nil {
		t.Fatalf("retry archive finalization: %v", err)
	}
	if _, err := os.Lstat(backupRestoreStageDir(root)); !os.IsNotExist(err) {
		t.Errorf("replacement staging was left behind: %v", err)
	}
}
