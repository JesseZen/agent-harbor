package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const backupTestWorkspace = "0123456789abcdef0123456789abcdef"
const backupTestProfile = "1123456789abcdef0123456789abcdef"
const backupTestEnvironment = "2123456789abcdef0123456789abcdef"

func backupTestDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func backupTestWrite(t *testing.T, path, value string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), mode); err != nil {
		t.Fatal(err)
	}
}

func backupTestRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func backupTestRegistry(t *testing.T, root string, profiles []profile) {
	t.Helper()
	registry := profileRegistry{Version: 1, WorkspaceID: backupTestWorkspace, Profiles: profiles}
	data, err := json.Marshal(registry)
	if err != nil {
		t.Fatal(err)
	}
	backupTestWrite(t, filepath.Join(root, "profiles.json"), string(data), 0600)
}

func backupTestWorkspaceSetup(t *testing.T) (string, string, backupConfig) {
	t.Helper()
	dir := backupTestDir(t)
	root := filepath.Join(dir, "harbor")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	t.Setenv("HOME", filepath.Join(dir, "home"))
	t.Setenv("AGENT_HARBOR_BACKUP_PASSWORD_FILE", "")
	if _, err := ensureBackupDir(root); err != nil {
		t.Fatal(err)
	}
	backupTestRegistry(t, root, []profile{})
	cfg := defaultBackupConfig()
	cfg.Repository = filepath.Join(dir, "repo")
	cfg.WriterWorkspaceID = backupTestWorkspace
	cfg.PasswordFile = filepath.Join(dir, "pass")
	backupTestWrite(t, cfg.PasswordFile, "test-repo-password\n", 0600)
	return dir, root, cfg
}

func TestBackupCoreProjectStagePreservesBytesAfterSourceEdit(t *testing.T) {
	root := backupTestDir(t)
	source := filepath.Join(root, "source.txt")
	target := filepath.Join(root, "stage", "source.txt")
	backupTestWrite(t, source, "staged\n", 0640)
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	info, err := os.Lstat(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := stageBackupProjectFile(t.Context(), dir, source, target, info); err != nil {
		t.Fatal(err)
	}
	backupTestWrite(t, source, "edited\n", 0640)
	if got := string(backupTestRead(t, target)); got != "staged\n" {
		t.Fatalf("source edit changed the staged checkpoint to %q", got)
	}
	staged, err := os.Stat(target)
	if err != nil || staged.Mode().Perm() != info.Mode().Perm() || !staged.ModTime().Equal(info.ModTime()) {
		t.Fatalf("stage did not preserve permissions and modification time: %v, %v", staged, err)
	}
}

func TestBackupCoreProfileChangesPreventMixedCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changed bool
	}{
		{"edited registry", true},
		{"same bytes in a new registry file", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, root, cfg := backupTestWorkspaceSetup(t)
			home := filepath.Join(root, "profiles", backupTestProfile, "codex")
			before := profile{ID: backupTestProfile, Name: "before", Kind: profileIsolated, Clients: []profileClientHome{
				{ID: backupTestEnvironment, Client: "codex", Home: home},
			}}
			backupTestRegistry(t, root, []profile{before})
			backupTestWrite(t, filepath.Join(home, "state.sqlite"), "fixture database", 0600)
			after := before
			if tc.changed {
				after.Name = "after"
			}
			raw, err := json.Marshal(profileRegistry{Version: 1, WorkspaceID: backupTestWorkspace, Profiles: []profile{after}})
			if err != nil {
				t.Fatal(err)
			}
			updatedPath := filepath.Join(root, "profiles.fixture-next")
			backupTestWrite(t, updatedPath, string(raw), 0600)
			sqlite := filepath.Join(dir, "sqlite3-fixture")
			writeExecScript(t, sqlite, "#!/bin/sh\nexec /bin/mv "+shellQuote(updatedPath)+" "+shellQuote(filepath.Join(root, "profiles.json"))+"\n")
			t.Setenv("AGENT_HARBOR_SQLITE3_BIN", sqlite)

			var manifest backupManifest
			cleanup, err := stageBackup(t.Context(), root, cfg, backupRunOptions{}, &manifest)
			defer cleanup()
			if err == nil || !strings.Contains(err.Error(), "Profiles changed during checkpoint capture") {
				t.Fatalf("staging accepted changed Profile metadata: %v", err)
			}
			if _, err := os.Stat(filepath.Join(backupStageHarborDir(root), "manifest.json")); !os.IsNotExist(err) {
				t.Fatalf("a mixed checkpoint produced a manifest: %v", err)
			}
		})
	}
}

func TestBackupCoreNativeHistoryChangesDoNotPublishMixedCheckpoint(t *testing.T) {
	for _, always := range []bool{false, true} {
		name := "retry captures a stable Profile"
		if always {
			name = "continuing writes reject the checkpoint"
		}
		t.Run(name, func(t *testing.T) {
			dir, root, cfg := backupTestWorkspaceSetup(t)
			profileRoot := filepath.Join(root, "profiles", backupTestProfile)
			home, db := filepath.Join(profileRoot, "codex"), filepath.Join(profileRoot, "sqlite")
			transcript := filepath.Join(home, "sessions", "rollout-fixture.jsonl")
			const first, next = "{\"type\":\"first\"}\n", "{\"type\":\"next\"}\n"
			backupTestWrite(t, transcript, first, 0600)
			backupTestWrite(t, filepath.Join(db, "state_5.sqlite"), "fixture database", 0600)
			backupTestRegistry(t, root, []profile{{ID: backupTestProfile, Kind: profileIsolated, Clients: []profileClientHome{{
				ID: backupTestEnvironment, Client: "codex", Home: home, SQLite: db,
			}}}})
			marker := filepath.Join(dir, "once")
			mutate := "printf '%s' " + shellQuote(next) + " >> " + shellQuote(transcript) + "\n"
			if !always {
				mutate = "if [ ! -e " + shellQuote(marker) + " ]; then\n" + mutate + ": > " + shellQuote(marker) + "\nfi\n"
			}
			sqlite := filepath.Join(dir, "sqlite3-fixture")
			writeExecScript(t, sqlite, "#!/bin/sh\n"+mutate)
			t.Setenv("AGENT_HARBOR_SQLITE3_BIN", sqlite)
			var manifest backupManifest
			cleanup, err := stageBackup(t.Context(), root, cfg, backupRunOptions{}, &manifest)
			defer cleanup()
			if always {
				if err == nil || !strings.Contains(err.Error(), "native conversation history changed") {
					t.Fatalf("mixed native history was accepted: %v", err)
				}
				if _, err := os.Stat(filepath.Join(manifest.StageHarborPath, "manifest.json")); !os.IsNotExist(err) {
					t.Fatalf("a mixed checkpoint has a staged manifest: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			relative, err := filepath.Rel(root, transcript)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(backupTestRead(t, filepath.Join(manifest.StageHarborPath, relative))); got != first+next {
				t.Fatalf("retry staged stale history: %q", got)
			}
		})
	}
}

func TestBackupCoreAGYConversationWALPreventsMixedCheckpoint(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	cfg.IncludeExistingClients = true
	home := filepath.Join(dir, "agy-home")
	database := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", "fixture.db")
	wal := database + "-wal"
	backupTestWrite(t, database, "fixture database", 0600)
	backupTestWrite(t, wal, "first", 0600)
	identity, err := profileDirectory(home, false)
	if err != nil {
		t.Fatal(err)
	}
	backupTestRegistry(t, root, []profile{{ID: backupTestProfile, Kind: profileExisting, Clients: []profileClientHome{{
		ID: backupTestEnvironment, Client: agyClient, Home: home, HomeIdentity: identity,
	}}}})
	sqlite := filepath.Join(dir, "sqlite3-fixture")
	writeExecScript(t, sqlite, "#!/bin/sh\nprintf '%s' '+write' >> "+shellQuote(wal)+"\n")
	t.Setenv("AGENT_HARBOR_SQLITE3_BIN", sqlite)
	var manifest backupManifest
	cleanup, err := stageBackup(t.Context(), root, cfg, backupRunOptions{}, &manifest)
	defer cleanup()
	if err == nil || !strings.Contains(err.Error(), "native conversation history changed") {
		t.Fatalf("mixed Antigravity history was accepted: %v", err)
	}
	if got := string(backupTestRead(t, wal)); got != "first+write+write" {
		t.Fatalf("expected one retry, WAL fixture contains %q", got)
	}
	if _, err := os.Stat(filepath.Join(manifest.StageHarborPath, "manifest.json")); !os.IsNotExist(err) {
		t.Fatalf("a mixed checkpoint has a staged manifest: %v", err)
	}
}

func FuzzBackupCoreAGYDatabaseKeepsCommittedTurns(f *testing.F) {
	f.Add([]byte("saved turn"), false)
	f.Add([]byte("活跃会话's turn"), true)
	f.Fuzz(func(t *testing.T, turn []byte, liveWriter bool) {
		dir, root, cfg := backupTestWorkspaceSetup(t)
		t.Setenv("AGENT_HARBOR_SQLITE3_BIN", "")
		cfg.IncludeExistingClients = true
		home := filepath.Join(dir, "agy-home")
		database := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", "fixture.db")
		if err := os.MkdirAll(filepath.Dir(database), 0700); err != nil {
			t.Fatal(err)
		}
		writer, err := sql.Open("sqlite3", database)
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		if _, err := writer.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE history(value);`); err != nil {
			t.Fatal(err)
		}
		committed := string(turn[:min(len(turn), 4096)])
		if _, err := writer.Exec(`INSERT INTO history VALUES (?)`, committed); err != nil {
			t.Fatal(err)
		}
		if liveWriter {
			tx, err := writer.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`INSERT INTO history VALUES ('uncommitted turn')`); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(database + "-wal"); err != nil || info.Size() == 0 {
				t.Fatalf("live fixture requires a nonempty WAL: %v", err)
			}
		} else {
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(database + "-wal"); !os.IsNotExist(err) {
				t.Fatalf("closed fixture must begin without a WAL: %v", err)
			}
		}
		original := backupTestRead(t, database)
		identity, err := profileDirectory(home, false)
		if err != nil {
			t.Fatal(err)
		}
		backupTestRegistry(t, root, []profile{{ID: backupTestProfile, Kind: profileExisting, Clients: []profileClientHome{{
			ID: backupTestEnvironment, Client: agyClient, Home: home, HomeIdentity: identity,
		}}}})
		var manifest backupManifest
		cleanup, err := stageBackup(t.Context(), root, cfg, backupRunOptions{}, &manifest)
		defer cleanup()
		if err != nil || len(manifest.ExistingClients) != 1 || manifest.ExistingClients[0].Incomplete {
			t.Fatalf("stage an Antigravity database: %v / %v", manifest.ExistingClients, err)
		}
		if !bytes.Equal(backupTestRead(t, database), original) {
			t.Fatal("backup changed the original database bytes")
		}
		dest := filepath.Join(manifest.StageHarborPath, manifest.ExistingClients[0].StageRelPath,
			"home", ".gemini", "antigravity-cli", "conversations", "fixture.db")
		uri := url.URL{Scheme: "file", Path: dest, RawQuery: "immutable=1"}
		copy, err := sql.Open("sqlite3", uri.String())
		if err != nil {
			t.Fatal(err)
		}
		defer copy.Close()
		var rows int
		var value string
		if err := copy.QueryRow("SELECT count(*), min(value) FROM history").Scan(&rows, &value); err != nil || rows != 1 || value != committed {
			t.Fatalf("checkpoint rows: %d, saved turn: %q, wanted: %q, error: %v", rows, value, committed, err)
		}
	})
}

func TestBackupCoreProjectAndProfileStaging(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	project := filepath.Join(dir, "source")
	privateProject := filepath.Join(dir, "project-with-client")
	privateClient := filepath.Join(privateProject, "custom")
	excluded := filepath.Join(project, "omit")
	cfg.ExtraProjectDirs = []string{dir, project, filepath.Join(project, "nested"), privateProject, privateClient}
	cfg.ExcludedProjectDirs = []string{excluded}
	cfg.MaxFileSizeMB = 1
	cfg.IncludeExistingClients = true
	cfg.Repository = filepath.Join(dir, "fixture-repo")
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	isolated := filepath.Join(root, "profiles", backupTestProfile)
	existing := "3123456789abcdef0123456789abcdef"
	existingCodexID := "5123456789abcdef0123456789abcdef"
	existingCodex := filepath.Join(dir, "existing-codex")
	for _, home := range []string{filepath.Join(isolated, "codex"), existingCodex} {
		backupTestWrite(t, filepath.Join(home, "accounts", "saved.auth.json"), "saved token", 0600)
		backupTestWrite(t, filepath.Join(home, "accounts", "backups", "saved.auth.json.bak"), "token backup", 0600)
	}
	backupTestWrite(t, filepath.Join(existingCodex, "history.jsonl"), "external Codex history", 0600)
	codexIdentity, err := profileDirectory(existingCodex, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(privateClient, 0700); err != nil {
		t.Fatal(err)
	}
	claudeIdentity, err := profileDirectory(privateClient, false)
	if err != nil {
		t.Fatal(err)
	}
	backupTestRegistry(t, root, []profile{
		{ID: backupTestProfile, Kind: profileIsolated, Clients: []profileClientHome{{
			ID: backupTestEnvironment, Client: "codex", Home: filepath.Join(isolated, "codex"), SQLite: filepath.Join(isolated, "sqlite"),
			Runtime: filepath.Join(isolated, "runtime"),
		}}},
		{ID: existing, Kind: profileExisting, Clients: []profileClientHome{{ID: "4123456789abcdef0123456789abcdef", Client: "claude", Home: privateClient, HomeIdentity: claudeIdentity}}},
		{ID: existingCodexID, Kind: profileExisting, Clients: []profileClientHome{{
			ID: backupTestEnvironment, Client: "codex", Home: existingCodex, HomeIdentity: codexIdentity,
			SQLite: existingCodex, SQLiteIdentity: codexIdentity,
		}}},
	})
	for name, data := range map[string]string{
		".gitignore":            "ignored/\n*.log\n!important.log\nnested/**/blocked?.txt\n",
		".harbor-backup-ignore": "*.harbor\n", ".harbor-backup-include": ".env\nignored/allow.txt\n",
		".env": "explicit", ".env.local": "ignored", "source.go": "package source", "with\nnewline": "kept",
		"debug.log": "ignored", "important.log": "kept", "other.harbor": "ignored",
		"ignored/hide.txt": "ignored", "ignored/allow.txt": "kept", "nested/a/blocked1.txt": "ignored",
		"nested/a/allow.txt": "kept", "node_modules/package/code.js": "ignored",
		".git": "gitdir: /fixture/git/worktrees/source", "omit/config": "ignored",
	} {
		backupTestWrite(t, filepath.Join(project, name), data, 0600)
	}
	if err := os.Mkdir(filepath.Join(project, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(project, "large.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1024*1024 + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	for name, target := range map[string]string{"internal": "source.go", "internal-dir": "nested", "external": "../pass", "absolute": filepath.Join(project, "source.go")} {
		if err := os.Symlink(target, filepath.Join(project, name)); err != nil {
			t.Fatal(err)
		}
	}
	backupTestWrite(t, filepath.Join(privateProject, ".harbor-backup-include"), "**\n", 0600)
	backupTestWrite(t, filepath.Join(privateClient, "thread.jsonl"), "external history", 0600)
	backupTestWrite(t, filepath.Join(privateClient, ".credentials.json"), "external credential", 0600)
	backupTestWrite(t, filepath.Join(isolated, "codex", "auth.json"), "native credential", 0600)
	backupTestWrite(t, filepath.Join(isolated, "codex", "thread.jsonl"), "isolated history", 0600)
	backupTestWrite(t, filepath.Join(isolated, "runtime", "cache"), "runtime", 0600)
	backupTestWrite(t, filepath.Join(root, "stopped-previews", backupTestProfile+".json"), "{}", 0600)
	backupTestWrite(t, filepath.Join(root, "stopped-previews", "ignored.txt"), "ignored", 0600)
	backupTestWrite(t, filepath.Join(root, "magpie", "instance.json"), `{"address":"http://127.0.0.1:3425","codex_caller_only":true,"pid":54321}`, 0600)
	backupTestWrite(t, filepath.Join(root, "magpie", "bin", "data", "config.json"), "{}", 0600)
	backupTestWrite(t, filepath.Join(dir, "home", ".agents", "skills", "test", "SKILL.md"), "shared", 0600)
	backupTestWrite(t, filepath.Join(root, "sessions.json"), fmt.Sprintf(`[{"id":%q,"working_directory":%q}]`, restoreFixtureWorkspace, project), 0600)

	m := backupManifest{}
	cleanup, err := stageBackup(context.Background(), root, cfg, backupRunOptions{}, &m)
	defer cleanup()
	if err != nil {
		t.Fatal(err)
	}
	if m.SessionsCount != 1 || len(m.Projects) != 1 || len(m.SkippedProjects) != 3 ||
		len(m.ExistingClients) != 2 || !m.SharedSkillsIncluded || m.ManagedMagpie == nil ||
		!m.ManagedMagpie.CodexCallerOnly || m.ManagedMagpie.DataIncluded {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	p := m.Projects[0]
	if !p.LinkedGitWorktree || !slices.Equal(p.EmptyDirs, []string{"empty"}) || !slices.Equal(p.SkippedLargeFiles, []string{"large.bin"}) {
		t.Fatalf("unexpected project manifest: %+v", p)
	}
	stagedProject := filepath.Join(backupStageDir(root), "projects", p.ID)
	var paths []string
	if err := filepath.WalkDir(stagedProject, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() && entry.Type()&os.ModeSymlink == 0 {
			t.Fatalf("staged project includes a non-file: %q", path)
		}
		rel, err := filepath.Rel(stagedProject, path)
		paths = append(paths, rel)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(project, "source.go")); err != nil {
		t.Fatal(err)
	}
	backupTestWrite(t, filepath.Join(project, "source.go", "unfiltered"), "do not include", 0600)
	if got := string(backupTestRead(t, filepath.Join(stagedProject, "source.go"))); got != "package source" {
		t.Fatalf("staged source changed after live replacement: %q", got)
	}
	slices.Sort(paths)
	want := []string{".env", ".gitignore", ".harbor-backup-ignore", ".harbor-backup-include", "ignored/allow.txt", "important.log",
		"internal", "internal-dir", "nested/a/allow.txt", "source.go", "with\nnewline"}
	if !slices.Equal(want, paths) || p.FileCount != len(want) {
		t.Fatalf("staged project: got %q, want %q", paths, want)
	}
	for _, path := range []string{"profiles/" + backupTestProfile + "/codex/thread.jsonl", m.ExistingClients[0].StageRelPath + "/home/thread.jsonl",
		m.ExistingClients[1].StageRelPath + "/home/history.jsonl",
		"state/stopped-previews/" + backupTestProfile + ".json", "shared/skills/test/SKILL.md", "state/backup/backup.json"} {
		backupTestRead(t, filepath.Join(m.StageHarborPath, path))
	}
	for _, path := range []string{"profiles/" + backupTestProfile + "/codex/auth.json", "profiles/" + backupTestProfile + "/runtime",
		"profiles/" + backupTestProfile + "/codex/accounts",
		m.ExistingClients[1].StageRelPath + "/home/accounts", m.ExistingClients[1].StageRelPath + "/sqlite/accounts",
		m.ExistingClients[0].StageRelPath + "/home/.credentials.json", "state/backup/repo.key", "magpie", "state/stopped-previews/ignored.txt"} {
		if _, err := os.Lstat(filepath.Join(m.StageHarborPath, path)); !os.IsNotExist(err) {
			t.Fatalf("unexpected staged path %q: %v", path, err)
		}
	}
}

func TestBackupCoreAGYHomeDoesNotProtectWorkspaceOrProject(t *testing.T) {
	dir, _, cfg := backupTestWorkspaceSetup(t)
	home := filepath.Join(dir, "home")
	root, project := filepath.Join(home, ".local", "state", "harbor"), filepath.Join(home, "proj")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	cfg.ExtraProjectDirs = []string{project}
	cfg.IncludeExistingClients = true
	for name, content := range map[string]string{
		"source": "project", ".gitignore": ".git/\n", ".harbor-backup-ignore": ".git/\n.git/private\n",
		".git/HEAD": "ref: refs/heads/main", ".git/private": "ignored",
	} {
		backupTestWrite(t, filepath.Join(project, name), content, 0600)
	}
	isolated := filepath.Join(root, "profiles", backupTestProfile, "codex")
	backupTestWrite(t, filepath.Join(isolated, "history.jsonl"), "isolated", 0600)
	backupTestWrite(t, filepath.Join(home, ".gemini", "antigravity-cli", "history"), "AGY", 0600)
	identity, err := profileDirectory(home, false)
	if err != nil {
		t.Fatal(err)
	}
	backupTestRegistry(t, root, []profile{
		{ID: backupTestProfile, Kind: profileIsolated, Clients: []profileClientHome{{ID: backupTestEnvironment, Client: "codex", Home: isolated}}},
		{ID: strings.Repeat("a", 32), Kind: profileExisting, Clients: []profileClientHome{
			{ID: strings.Repeat("b", 32), Client: agyClient, Home: home, HomeIdentity: identity},
		}},
	})
	var m backupManifest
	cleanup, err := stageBackup(context.Background(), root, cfg, backupRunOptions{}, &m)
	defer cleanup()
	if err != nil || len(m.Projects) != 1 || len(m.ExistingClients) != 1 || m.ExistingClients[0].Incomplete || len(m.Warnings) != 0 {
		t.Fatalf("backup with an AGY home: %#v, %v", m, err)
	}
	staged := filepath.Join(backupStageDir(root), "projects", m.Projects[0].ID)
	for _, path := range []string{filepath.Join(staged, "source"), filepath.Join(staged, ".git", "HEAD"),
		filepath.Join(m.StageHarborPath, "profiles", backupTestProfile, "codex", "history.jsonl"),
		filepath.Join(m.StageHarborPath, m.ExistingClients[0].StageRelPath, "home", ".gemini", "antigravity-cli", "history"),
	} {
		backupTestRead(t, path)
	}
	if _, err := os.Lstat(filepath.Join(staged, ".git", "private")); !os.IsNotExist(err) {
		t.Fatalf(".git file matched by .harbor-backup-ignore was staged: %v", err)
	}
}

func TestBackupCoreExistingClientReplacedSQLiteRoot(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	cfg.IncludeExistingClients = true
	home, sqlite := filepath.Join(dir, "codex"), filepath.Join(dir, "codex", "sqlite")
	backupTestWrite(t, filepath.Join(home, "history.jsonl"), "verified", 0600)
	backupTestWrite(t, filepath.Join(sqlite, "original"), "registered", 0600)
	homeID, err := profileDirectory(home, false)
	if err != nil {
		t.Fatal(err)
	}
	sqliteID, err := profileDirectory(sqlite, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(sqlite, filepath.Join(dir, "old-sqlite")); err != nil {
		t.Fatal(err)
	}
	backupTestWrite(t, filepath.Join(sqlite, "replacement"), "unverified", 0600)
	backupTestRegistry(t, root, []profile{{ID: backupTestProfile, Kind: profileExisting, Clients: []profileClientHome{{
		ID: backupTestEnvironment, Client: "codex", Home: home, HomeIdentity: homeID, SQLite: sqlite, SQLiteIdentity: sqliteID,
	}}}})
	var m backupManifest
	cleanup, err := stageBackup(context.Background(), root, cfg, backupRunOptions{}, &m)
	defer cleanup()
	if err != nil || len(m.ExistingClients) != 1 || !m.ExistingClients[0].Incomplete ||
		len(m.Warnings) != 1 || !strings.Contains(m.Warnings[0], sqlite) {
		t.Fatalf("replaced client root: %#v, %v", m, err)
	}
	staged := filepath.Join(m.StageHarborPath, m.ExistingClients[0].StageRelPath)
	backupTestRead(t, filepath.Join(staged, "home", "history.jsonl"))
	for _, path := range []string{"sqlite", "home/sqlite"} {
		if _, err := os.Lstat(filepath.Join(staged, path)); !os.IsNotExist(err) {
			t.Fatalf("replaced directory was staged at %s: %v", path, err)
		}
	}
}

func TestBackupCoreExistingClientSQLiteRootReplacedDuringCollection(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	cfg.IncludeExistingClients = true
	home, sqlite := filepath.Join(dir, "codex"), filepath.Join(dir, "sqlite")
	backupTestWrite(t, filepath.Join(home, "history.db"), "triggers the SQLite wrapper", 0600)
	backupTestWrite(t, filepath.Join(sqlite, "original"), "registered", 0600)
	homeID, err := profileDirectory(home, false)
	if err != nil {
		t.Fatal(err)
	}
	sqliteID, err := profileDirectory(sqlite, false)
	if err != nil {
		t.Fatal(err)
	}
	backupTestRegistry(t, root, []profile{{ID: backupTestProfile, Kind: profileExisting, Clients: []profileClientHome{{
		ID: backupTestEnvironment, Client: "codex", Home: home, HomeIdentity: homeID, SQLite: sqlite, SQLiteIdentity: sqliteID,
	}}}})
	// Home collection invokes the SQLite tool after both roots have passed
	// the initial identity checks and before the separate root is opened.
	wrapper := filepath.Join(dir, "sqlite-replace-root")
	backupTestWrite(t, wrapper, `#!/bin/sh
set -eu
mv "$BACKUP_TEST_SQLITE_ROOT" "$BACKUP_TEST_SQLITE_ROOT.old"
mkdir "$BACKUP_TEST_SQLITE_ROOT"
printf '%s\n' unverified > "$BACKUP_TEST_SQLITE_ROOT/replacement"
`, 0700)
	t.Setenv("BACKUP_TEST_SQLITE_ROOT", sqlite)
	t.Setenv("AGENT_HARBOR_SQLITE3_BIN", wrapper)
	var m backupManifest
	cleanup, err := stageBackup(context.Background(), root, cfg, backupRunOptions{}, &m)
	defer cleanup()
	if err != nil || len(m.ExistingClients) != 1 || !m.ExistingClients[0].Incomplete ||
		len(m.Warnings) != 1 || !strings.Contains(m.Warnings[0], sqlite) {
		t.Fatalf("replaced client root: %#v, %v", m, err)
	}
	staged := filepath.Join(m.StageHarborPath, m.ExistingClients[0].StageRelPath)
	backupTestRead(t, filepath.Join(staged, "home", "history.db"))
	if _, err := os.Lstat(filepath.Join(staged, "sqlite")); !os.IsNotExist(err) {
		t.Fatalf("replaced SQLite root was staged: %v", err)
	}
}

func TestBackupCoreStorageOverlapAndMaximumPassword(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	ctx, service := context.Background(), harborService{}
	for _, bad := range []backupConfig{
		{Repository: dir, PasswordFile: cfg.PasswordFile},
		{Repository: filepath.Join(root, "profiles", "repo"), PasswordFile: cfg.PasswordFile},
		{Repository: cfg.Repository, PasswordFile: filepath.Join(root, "secret")},
		{Repository: "rclone:fixture:repo", PasswordFile: cfg.PasswordFile, RcloneConfig: filepath.Join(root, "rclone.conf")},
	} {
		_, err := service.BackupInit(ctx, backupInitRequest{Repository: bad.Repository, PasswordFile: bad.PasswordFile, RcloneConfig: bad.RcloneConfig})
		if err == nil || !strings.Contains(err.Error(), "overlaps the Harbor workspace") {
			t.Fatalf("init accepted overlapping storage %+v: %v", bad, err)
		}
		bad.Version = cfg.Version
		if err := writeBackupConfig(root, bad); err != nil {
			t.Fatal(err)
		}
		if _, err := service.BackupRun(ctx, backupRunOptions{}); err == nil || !strings.Contains(err.Error(), "overlaps the Harbor workspace") {
			t.Fatalf("run accepted overlapping storage %+v: %v", bad, err)
		}
	}
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := service.BackupUpdateConfig(func(next *backupConfig) error {
		next.RcloneConfig = filepath.Join(root, "rclone.conf")
		return nil
	}); err == nil || !strings.Contains(err.Error(), "overlaps the Harbor workspace") {
		t.Fatalf("config accepted an overlapping credential path: %v", err)
	}
	maxPassword := bytes.Repeat([]byte("a"), 4096)
	cfg.PasswordFile = ""
	if err := saveBackupInitConfig(root, cfg, backupConfig{}, maxPassword); err != nil {
		t.Fatal(err)
	}
	if saved, err := readValidatedPasswordBytes(backupRepoKeyPath(root)); err != nil || !bytes.Equal(saved, maxPassword) {
		t.Fatalf("maximum-length managed password has %d bytes: %v", len(saved), err)
	}
}

func TestBackupCoreToolEnvironment(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	cfg.Repository = "rclone:fixture:encrypted"
	cfg.RcloneConfig = filepath.Join(dir, "rclone.conf")
	backupTestWrite(t, cfg.RcloneConfig, "[fixture]\ntype = local\n", 0600)
	backupTestWrite(t, backupBackendEnvPath(root), "# fixture assignments\nZ_TOKEN=secret=value\nA_TOKEN=another secret\n", 0600)
	restic, rclone := filepath.Join(dir, "fake-restic"), filepath.Join(dir, "renamed-rclone")
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	t.Setenv("AGENT_HARBOR_RCLONE_BIN", rclone)
	t.Setenv("RESTIC_PASSWORD", "ambient-password")
	t.Setenv("RESTIC_PASSWORD_COMMAND", "ambient-command")
	t.Setenv("RESTIC_PASSWORD_EXTRA", "ambient-other")
	t.Setenv("RESTIC_REPOSITORY", "ambient-repository")
	t.Setenv("RESTIC_REPOSITORY_FILE", "ambient-repository-file")
	t.Setenv("RESTIC_PASSWORD_FILE", cfg.PasswordFile)
	t.Setenv("EXPECTED_CONFIG", cfg.RcloneConfig)
	t.Setenv("EXPECTED_RCLONE", rclone)
	t.Setenv("SOURCE_PASSWORD", cfg.PasswordFile)
	trace := filepath.Join(dir, "ephemeral-file")
	t.Setenv("PASSWORD_TRACE", trace)
	backupTestWrite(t, restic, `#!/bin/sh
set -eu
[ "$1" = -r ] && [ "$2" = rclone:fixture:encrypted ] && [ "$3" = -o ] && [ "$4" = "rclone.program=$EXPECTED_RCLONE" ]
[ "$RCLONE_CONFIG" = "$EXPECTED_CONFIG" ]
[ "$Z_TOKEN" = 'secret=value' ] && [ "$A_TOKEN" = 'another secret' ]
[ -z "${RESTIC_PASSWORD+x}${RESTIC_PASSWORD_COMMAND+x}${RESTIC_PASSWORD_EXTRA+x}${RESTIC_REPOSITORY+x}${RESTIC_REPOSITORY_FILE+x}" ]
[ "$RESTIC_PASSWORD_FILE" != "$SOURCE_PASSWORD" ] && [ "$(cat "$RESTIC_PASSWORD_FILE")" = 'test-repo-password' ]
printf '%s' "$RESTIC_PASSWORD_FILE" > "$PASSWORD_TRACE"
if [ "${FAIL_RESTIC:-}" = 1 ]; then
    printf '%s\n' "$Z_TOKEN" >&2
    exit 12
fi
`, 0700)
	backupTestWrite(t, rclone, "#!/bin/sh\nexit 0\n", 0700)
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	service := harborService{}
	overview, err := service.BackupOverview(context.Background())
	if err != nil || !overview.RepositoryReady || !slices.Equal(overview.BackendEnvKeys, []string{"A_TOKEN", "Z_TOKEN"}) {
		t.Fatalf("overview: %+v, %v", overview, err)
	}
	ephemeral := string(backupTestRead(t, trace))
	if _, err := os.Stat(ephemeral); !os.IsNotExist(err) {
		t.Fatalf("ephemeral password remains after command: %v", err)
	}
	t.Setenv("FAIL_RESTIC", "1")
	overview, err = service.BackupOverview(context.Background())
	data, marshalErr := json.Marshal(overview)
	if err != nil || marshalErr != nil || overview.RepositoryReady || bytes.Contains(data, []byte("secret=value")) || !bytes.Contains(data, []byte("rejected")) {
		t.Fatalf("unsafe or incorrect overview: %s, %v, %v", data, err, marshalErr)
	}
	for _, repo := range []string{"rclone::s3,access_key_id=secret:x", "rclone:fixture:path with space", "rest:https://user@host/repo", "s3:https://host/repo?key=secret"} {
		if err := checkBackupRepository(repo); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("unsafe repository accepted or echoed: %v", err)
		}
	}
}

func TestBackupCoreMountWriterAndLock(t *testing.T) {
	_, root, cfg := backupTestWorkspaceSetup(t)
	cfg.TargetFilesystemID = "fixture missing volume"
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	service, ctx := harborService{}, context.Background()
	for _, trigger := range []string{backupTriggerSchedule, backupTriggerStop, backupTriggerManual, backupTriggerPreUpdate} {
		res, err := service.BackupRun(ctx, backupRunOptions{Trigger: trigger})
		if trigger == backupTriggerSchedule || trigger == backupTriggerStop {
			if err != nil || !res.Skipped || res.SkipReason != "skipped_unmounted" {
				t.Fatalf("%s: %+v, %v", trigger, res, err)
			}
			status, err := readBackupStatus(root)
			if err != nil || status.LastState != res.SkipReason {
				t.Fatalf("status: %+v, %v", status, err)
			}
		} else if !errors.Is(err, errBackupUnmounted) {
			t.Fatalf("%s: expected mount error, got %v", trigger, err)
		}
	}
	if _, err := service.BackupPrune(ctx, backupPruneOptions{}); !errors.Is(err, errBackupUnmounted) {
		t.Fatalf("prune: %v", err)
	}
	if _, err := os.Stat(cfg.Repository); !os.IsNotExist(err) {
		t.Fatalf("backup created a missing repository: %v", err)
	}
	unlock, err := acquireBackupLock(root, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := service.BackupRun(ctx, backupRunOptions{Trigger: backupTriggerStop, NonBlocking: true})
	unlock()
	if err != nil || !res.Skipped || res.SkipReason != "busy" {
		t.Fatalf("nonblocking run: %+v, %v", res, err)
	}
	backupTestWrite(t, filepath.Join(cfg.Repository, "config"), "{}", 0600)
	result, err := service.BackupRun(ctx, backupRunOptions{Trigger: backupTriggerSchedule})
	if err != nil || !result.Skipped {
		t.Fatalf("volume id mismatch not detected: %+v, %v", result, err)
	}
	cfg.WriteAuthorized = false
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := service.BackupRun(ctx, backupRunOptions{}); !errors.Is(err, errBackupWriteNotAllowed) {
		t.Fatalf("writer guard: %v", err)
	}
	if _, err := service.BackupUpdateConfig(func(c *backupConfig) error { c.WriteAuthorized = true; return nil }); err == nil {
		t.Fatal("settings update bypassed the writer guard")
	}
	t.Setenv(suppressBackupHookEnv, "1")
	maybeRunStopBackupHook()
}

func TestBackupCoreWriterReviewChecksSnapshotAfterStaging(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	cfg.WriteAuthorized = false
	backupTestWrite(t, filepath.Join(cfg.Repository, "config"), "{}", 0600)
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	reviewed, latest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	restic, trace := filepath.Join(dir, "restic"), filepath.Join(dir, "restic-calls")
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	t.Setenv("BACKUP_RESTIC_CALLS", trace)
	t.Setenv("BACKUP_STAGE_MANIFEST", filepath.Join(backupStageHarborDir(root), "manifest.json"))
	t.Setenv("BACKUP_REVIEWED_SNAPSHOT", reviewed)
	t.Setenv("BACKUP_LATEST_SNAPSHOT", latest)
	backupTestWrite(t, restic, `#!/bin/sh
set -eu
printf '%s\n' "$3" >> "$BACKUP_RESTIC_CALLS"
[ "$3" = snapshots ]
id=$BACKUP_REVIEWED_SNAPSHOT
if [ -f "$BACKUP_STAGE_MANIFEST" ]; then
  id=$BACKUP_LATEST_SNAPSHOT
fi
printf '[{"id":"%s","tags":["harbor-complete"]}]\n' "$id"
`, 0700)

	_, err := (harborService{}).BackupRun(context.Background(), backupRunOptions{
		AllowNewWriter: true,
		writerReview:   &backupWriterReview{Repository: cfg.Repository, Latest: backupSnapshot{ID: reviewed}},
	})
	var required *backupWriterReviewRequired
	if !errors.As(err, &required) || required.review.Latest.ID != latest {
		t.Fatalf("expected review of post-staging snapshot %s, got %v", latest, err)
	}
	if calls := string(backupTestRead(t, trace)); calls != "snapshots\nsnapshots\n" {
		t.Fatalf("expected only the two existing snapshot reads, got %q", calls)
	}
	if saved, err := backupConfigRequired(root); err != nil || saved.WriteAuthorized {
		t.Fatalf("writer authorization changed before the new review: %t, %v", saved.WriteAuthorized, err)
	}
}

func TestBackupCorePublicationAndRead(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	project := filepath.Join(dir, "project")
	cfg.ExtraProjectDirs = []string{project}
	backupTestWrite(t, filepath.Join(project, "README"), "project", 0600)
	backupTestWrite(t, filepath.Join(cfg.Repository, "config"), "{}", 0600)
	restic := filepath.Join(dir, "restic")
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	t.Setenv("FAKE_STATE", filepath.Join(dir, "child"))
	t.Setenv("FAKE_STAGE", backupStageHarborDir(root))
	t.Setenv("FAKE_WS", backupTestWorkspace)
	const pending = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const complete = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	t.Setenv("FAKE_PENDING", pending)
	t.Setenv("FAKE_COMPLETE", complete)
	backupTestWrite(t, restic, `#!/bin/sh
set -eu
shift 2
cmd=$1; shift
case "$cmd" in
  snapshots)
    if [ -f "$FAKE_STATE/tagged" ]; then
      printf '[{"id":"%s","time":"2025-11-01T11:30:00Z","tags":["harbor-pending"]},{"id":"%s","original":"%s","time":"2025-11-01T10:30:00Z","tags":["agent-harbor","harbor-complete","ws:%s","trigger:manual"]}]\n' \
        "$FAKE_PENDING" "$FAKE_COMPLETE" "$FAKE_PENDING" "$FAKE_WS"
    else
      printf '[]\n'
    fi
    ;;
  backup)
    mkdir -p "$FAKE_STATE"
    cp "$FAKE_STAGE/manifest.json" "$FAKE_STATE/manifest.json"
    printf '%s\n' "$@" > "$FAKE_STATE/backup-args"
    printf '{"message_type":"summary","snapshot_id":"%s","data_added":9,"total_files_processed":7}\n' "$FAKE_PENDING"
    exit "${BACKUP_EXIT:-0}"
    ;;
  ls)
    [ "$1" = --json ]
    [ "$2" = "$FAKE_PENDING" ] || [ "$2" = "$FAKE_COMPLETE" ]
    if [ "${MISSING_MANIFEST:-0}" = 0 ]; then
      printf '{"type":"file","path":"%s/manifest.json"}\n' "$FAKE_STAGE"
    fi
    if [ "${MISSING_PROJECT:-0}" = 0 ] && [ "$2" = "$FAKE_PENDING" ]; then
      for file in "${FAKE_STAGE%/*}"/projects/*/README; do
        printf '{"type":"file","path":"%s"}\n' "$file"
      done
    fi
    ;;
  dump)
    [ "$2" = "$FAKE_STAGE/manifest.json" ]
    if [ "${CHANGED_CHECKPOINT_MANIFEST:-0}" = 1 ]; then
      sed 's/"sessions_count": [0-9]*/"sessions_count": 17/' "$FAKE_STATE/manifest.json"
    else
      cat "$FAKE_STATE/manifest.json"
    fi
    ;;
  tag)
    [ "$*" = "--add harbor-complete --remove harbor-pending $FAKE_PENDING" ]
    touch "$FAKE_STATE/tagged"
    ;;
  restore)
    [ "$1" = "$FAKE_COMPLETE" ] && [ "$2" = --target ]
    mkdir -p "$3$FAKE_STAGE"
    cp "$FAKE_STATE/manifest.json" "$3$FAKE_STAGE/manifest.json"
    ;;
  forget)
    printf '%s\n' "$@" > "$FAKE_STATE/forget-args"
    printf '[{"remove":[{"id":"%s"}]}]\nprune output\n' "$FAKE_COMPLETE"
    ;;
  *) exit 1 ;;
esac
`, 0700)
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	service, ctx := harborService{}, context.Background()
	t.Setenv("BACKUP_EXIT", "3")
	if res, err := service.BackupRun(ctx, backupRunOptions{}); err == nil || res.SnapshotID != "" || !strings.Contains(err.Error(), "exit 3") {
		t.Fatalf("partial backup: %+v, %v", res, err)
	}
	t.Setenv("BACKUP_EXIT", "0")
	t.Setenv("MISSING_MANIFEST", "1")
	if res, err := service.BackupRun(ctx, backupRunOptions{}); err == nil || res.SnapshotID != "" {
		t.Fatalf("backup without manifest: %+v, %v", res, err)
	}
	t.Setenv("MISSING_MANIFEST", "0")
	t.Setenv("MISSING_PROJECT", "1")
	if res, err := service.BackupRun(ctx, backupRunOptions{}); err == nil || res.SnapshotID != "" || !strings.Contains(err.Error(), "staged 1") {
		t.Fatalf("backup without expected project file: %+v, %v", res, err)
	}
	t.Setenv("MISSING_PROJECT", "0")
	t.Setenv("CHANGED_CHECKPOINT_MANIFEST", "1")
	if res, err := service.BackupRun(ctx, backupRunOptions{}); err == nil || res.SnapshotID != "" ||
		!strings.Contains(err.Error(), "manifest differs") {
		t.Fatalf("backup with a different manifest: %+v, %v", res, err)
	}
	t.Setenv("CHANGED_CHECKPOINT_MANIFEST", "0")
	if _, err := os.Stat(filepath.Join(dir, "child", "tagged")); !os.IsNotExist(err) {
		t.Fatalf("incomplete backup was tagged: %v", err)
	}
	res, err := service.BackupRun(ctx, backupRunOptions{ExtraTags: []string{"fixture"}})
	if err != nil || res.SnapshotID != complete || res.BytesAdded != 9 || res.FilesTotal != 7 {
		t.Fatalf("completed backup: %+v, %v", res, err)
	}
	args := string(backupTestRead(t, filepath.Join(dir, "child", "backup-args")))
	if strings.Contains(args, "--files-from") || !strings.HasSuffix(args, "\n"+backupStageDir(root)+"\n") {
		t.Fatalf("restic did not back up the single stage root: %q", args)
	}
	for _, tag := range []string{"agent-harbor", "harbor-pending", "trigger:manual", "ws:" + backupTestWorkspace, "fixture"} {
		if !strings.Contains(args, "--tag\n"+tag+"\n") {
			t.Fatalf("backup missing tag %q", tag)
		}
	}
	if _, err := os.Stat(backupStageDir(root)); !os.IsNotExist(err) {
		t.Fatalf("stage not cleaned: %v", err)
	}
	m, id, err := service.BackupReadManifest(ctx, "latest", backupListOptions{IncludeIncomplete: true})
	if err != nil || id != complete || m.SourceWorkspaceID != backupTestWorkspace {
		t.Fatalf("latest manifest: %+v, %q, %v", m, id, err)
	}
	if _, _, err := service.BackupReadManifest(ctx, pending, backupListOptions{}); err == nil {
		t.Fatal("read pending snapshot")
	}
	_, id, err = service.BackupExtractSnapshot(ctx, complete[:8], filepath.Join(dir, "extract"), backupListOptions{})
	if err != nil || id != complete {
		t.Fatalf("extract: %q, %v", id, err)
	}
	snapshots, err := service.BackupSnapshots(ctx, backupListOptions{IncludeIncomplete: true})
	if err != nil || len(snapshots) != 2 || snapshots[0].Complete || !snapshots[1].Complete {
		t.Fatalf("raw snapshots: %+v, %v", snapshots, err)
	}
	pruned, err := service.BackupPrune(ctx, backupPruneOptions{DryRun: true})
	if err != nil || pruned.RemovedCount != 1 {
		t.Fatalf("prune: %+v, %v", pruned, err)
	}
	args = string(backupTestRead(t, filepath.Join(dir, "child", "forget-args")))
	if !strings.Contains(args, "--tag\nharbor-complete,ws:"+backupTestWorkspace+"\n") ||
		!strings.Contains(args, "--group-by\ntags\n--prune\n--dry-run\n") {
		t.Fatalf("incorrect prune arguments: %s", args)
	}
}

func TestBackupCoreSQLiteWAL(t *testing.T) {
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is unavailable")
	}
	dir, _, cfg := backupTestWorkspaceSetup(t)
	root := filepath.Join(dir, "Harbor's state")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	if _, err := ensureBackupDir(root); err != nil {
		t.Fatal(err)
	}
	isolated := filepath.Join(root, "profiles", backupTestProfile)
	source := filepath.Join(isolated, "sqlite", "live-without-extension")
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	backupTestRegistry(t, root, []profile{{ID: backupTestProfile, Kind: profileIsolated, Clients: []profileClientHome{{
		ID: backupTestEnvironment, Client: "codex", SQLite: filepath.Dir(source),
	}}}})
	writerCtx, stopWriter := context.WithTimeout(context.Background(), 20*time.Second)
	defer stopWriter()
	writer := exec.CommandContext(writerCtx, sqlite, "-batch", "-init", os.DevNull, source)
	input, err := writer.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := writer.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		input.Close()
		writer.Wait()
	}()
	if _, err := io.WriteString(input, "PRAGMA journal_mode=WAL;\nPRAGMA wal_autocheckpoint=0;\nCREATE TABLE history(value TEXT);\nINSERT INTO history VALUES ('committed in WAL');\n"); err != nil {
		t.Fatal(err)
	}
	// The SQLite CLI flushes .print on pipes, which confirms INSERT completed.
	if _, err := io.WriteString(input, ".print ready\n"); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(output)
	for scanner.Scan() && scanner.Text() != "ready" {
	}
	if scanner.Text() != "ready" {
		t.Fatalf("initialize SQLite WAL: %q, %v", scanner.Text(), scanner.Err())
	}
	if info, err := os.Stat(source + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("source WAL missing: %v", err)
	}

	t.Setenv("AGENT_HARBOR_SQLITE3_BIN", sqlite)
	m := backupManifest{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lockPath := filepath.Join(root, "sessions.lock")
	// If the SQLite child finds the session lock held, staging violated the
	// lock order. The same test also exercises SQLite's own dot-command quoting.
	t.Setenv("BACKUP_LOCK_PROBE", lockPath)
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BACKUP_TEST_BINARY", testBin)
	t.Setenv("BACKUP_TEST_SQLITE", sqlite)
	sqliteWrapper := filepath.Join(dir, "sqlite-lock-probe")
	backupTestWrite(t, sqliteWrapper, `#!/bin/sh
set -eu
"$BACKUP_TEST_BINARY" -test.run '^TestBackupCoreSQLiteLockProbe$' >/dev/null
exec "$BACKUP_TEST_SQLITE" "$@"
`, 0700)
	for _, engine := range []struct{ name, override string }{{"built-in", ""}, {"explicit CLI", sqliteWrapper}} {
		t.Run(engine.name, func(t *testing.T) {
			t.Setenv("AGENT_HARBOR_SQLITE3_BIN", engine.override)
			cleanup, err := stageBackup(ctx, root, cfg, backupRunOptions{}, &m)
			defer cleanup()
			if err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(m.StageHarborPath, "profiles", backupTestProfile, "sqlite", filepath.Base(source))
			// Read only the staged output without creating sidecars.
			uri := (&url.URL{Scheme: "file", Path: dest, RawQuery: "immutable=1"}).String()
			res, err := exec.Command(sqlite, "-readonly", uri, "select value from history;").CombinedOutput()
			if err != nil || string(res) != "committed in WAL\n" {
				t.Fatalf("restored SQLite data: %s, %v", res, err)
			}
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				if _, err := os.Stat(dest + suffix); !os.IsNotExist(err) {
					t.Fatalf("snapshot contains SQLite sidecar %s: %v", suffix, err)
				}
			}
		})
	}
	t.Setenv("AGENT_HARBOR_SQLITE3_BIN", filepath.Join(dir, "unavailable"))
	cleanupMissing, err := stageBackup(ctx, root, cfg, backupRunOptions{}, &backupManifest{})
	defer cleanupMissing()
	if err == nil || !strings.Contains(err.Error(), "install sqlite3") {
		t.Fatalf("missing SQLite binary: %v", err)
	}
}

func TestBackupCoreSQLiteLockProbe(t *testing.T) {
	path := os.Getenv("BACKUP_LOCK_PROBE")
	if path == "" {
		return
	}
	lock, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
}

func TestDistributionBackupCommand(t *testing.T) {
	if os.Getenv("BACKUP_DISTRIBUTION_CHILD") == "1" {
		args := os.Args[slices.Index(os.Args, "--")+1:]
		if err := distributionCommand(args); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir, root, cfg := backupTestWorkspaceSetup(t)
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(dir, "prefix")
	testBinary := filepath.Join(prefix, "releases", "fixture", "agent-harbor")
	if err := os.MkdirAll(filepath.Dir(testBinary), 0700); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(executable)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target, err := os.OpenFile(testBinary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(target, source)
	closeErr := target.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("copy test executable: %v %v", err, closeErr)
	}
	t.Setenv("BACKUP_DISTRIBUTION_CHILD", "1")
	trace := filepath.Join(dir, "manage-args")
	t.Setenv("BACKUP_TEST_DISTRIBUTION_TRACE", trace)
	backupTestWrite(t, filepath.Join(prefix, "manage.sh"), `printf '%s\n' "$@" > "$BACKUP_TEST_DISTRIBUTION_TRACE"`, 0600)
	run := func(args ...string) (string, error) {
		out, err := exec.Command(testBinary, append([]string{"-test.run", "^TestDistributionBackupCommand$", "--"}, args...)...).CombinedOutput()
		return string(out), err
	}
	if out, err := run("update", "--skip-backup"); err == nil || !strings.Contains(out, "requires an installation managed by the official Agent Harbor script") {
		t.Fatalf("non-script installation: %s, %v", out, err)
	}
	if _, err := os.Stat(backupStatusPath(root)); !os.IsNotExist(err) {
		t.Fatalf("unsupported install triggered a backup: %v", err)
	}
	backupTestWrite(t, filepath.Join(prefix, ".agent-harbor-distribution"), "agent-harbor-distribution-v1\n", 0600)
	if out, err := run("update", "--version", "fixture"); err == nil || !strings.Contains(out, "version selection is unavailable") {
		t.Fatalf("update accepted a manually selected version: %s, %v", out, err)
	}
	if _, err := os.Stat(backupStatusPath(root)); !os.IsNotExist(err) {
		t.Fatalf("invalid update arguments triggered a backup: %v", err)
	}
	if out, err := run("update"); err == nil || !strings.Contains(out, "retry with --skip-backup") {
		t.Fatalf("failed automatic backup did not block update: %s, %v", out, err)
	}
	if _, err := os.Stat(trace); !os.IsNotExist(err) {
		t.Fatalf("failed backup reached manage.sh: %v", err)
	}
	if out, err := run("update", "--skip-backup"); err != nil {
		t.Fatalf("explicit bypass: %s, %v", out, err)
	}
	if got := string(backupTestRead(t, trace)); got != "update\n--prefix\n"+prefix+"\n" {
		t.Fatalf("unexpected manage.sh arguments: %q", got)
	}
	if out, err := run("uninstall", "--skip-backup"); err == nil || !strings.Contains(out, "usage:") {
		t.Fatalf("uninstall accepted update option: %s, %v", out, err)
	}
	if binary := os.Getenv("AGENT_HARBOR_TEST_RESTIC_BIN"); binary != "" {
		t.Setenv("AGENT_HARBOR_RESTIC_BIN", binary)
		ctx := context.Background()
		service := harborService{}
		if _, err := service.BackupInit(ctx, backupInitRequest{Repository: cfg.Repository, PasswordFile: cfg.PasswordFile}); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BACKUP_TEST_STATUS", backupStatusPath(root))
		backupTestWrite(t, filepath.Join(prefix, "manage.sh"), `set -eu
grep -q '"last_state": "ok"' "$BACKUP_TEST_STATUS"
grep -q '"last_trigger": "pre-update"' "$BACKUP_TEST_STATUS"
printf '%s\n' "$@" > "$BACKUP_TEST_DISTRIBUTION_TRACE"
`, 0600)
		if out, err := run("update"); err != nil {
			t.Fatalf("script update after completed backup: %s, %v", out, err)
		}
	}
}

func TestBackupCoreNativeRestic(t *testing.T) {
	binary := os.Getenv("AGENT_HARBOR_TEST_RESTIC_BIN")
	if binary == "" {
		t.Skip("set AGENT_HARBOR_TEST_RESTIC_BIN to run isolated native restic coverage")
	}
	for _, backend := range []string{"local", "rclone"} {
		t.Run(backend, func(t *testing.T) {
			dir, root, cfg := backupTestWorkspaceSetup(t)
			t.Setenv("AGENT_HARBOR_RESTIC_BIN", binary)
			if backend == "rclone" {
				rclone := os.Getenv("AGENT_HARBOR_TEST_RCLONE_BIN")
				if rclone == "" {
					t.Skip("set AGENT_HARBOR_TEST_RCLONE_BIN to cover the rclone local backend")
				}
				linked := filepath.Join(dir, "renamed rclone")
				if err := os.Symlink(rclone, linked); err != nil {
					t.Fatal(err)
				}
				t.Setenv("AGENT_HARBOR_RCLONE_BIN", linked)
				cfg.RcloneConfig = filepath.Join(dir, "rclone.conf")
				backupTestWrite(t, cfg.RcloneConfig, "[fixture]\ntype = local\n", 0600)
				cfg.Repository = "rclone:fixture:" + cfg.Repository
			}
			service, ctx := harborService{}, context.Background()
			init, err := service.BackupInit(ctx, backupInitRequest{
				Repository: cfg.Repository, PasswordFromStdin: []byte("fixture managed password\n"), RcloneConfig: cfg.RcloneConfig,
			})
			if err != nil {
				t.Fatal(err)
			}
			if init.WriterWorkspaceID != backupTestWorkspace ||
				backend == "local" && verifyBackupTarget(init) != nil ||
				string(backupTestRead(t, backupRepoKeyPath(root))) != "fixture managed password\n" {
				t.Fatalf("initialized repository: %+v", init)
			}
			project := filepath.Join(dir, "project")
			backupTestWrite(t, filepath.Join(project, "source"), "first", 0600)
			backupTestWrite(t, filepath.Join(project, "build", "private"), "ignored", 0600)
			backupTestWrite(t, filepath.Join(project, ".env"), "ignored", 0600)
			backupTestWrite(t, filepath.Join(project, "fixtures", "backup", "stage", "harbor", "manifest.json"), "fixture with the same path suffix", 0600)
			if err := os.Symlink("source", filepath.Join(project, "link")); err != nil {
				t.Fatal(err)
			}
			if _, err := service.BackupUpdateConfig(func(cfg *backupConfig) error {
				cfg.ExtraProjectDirs = []string{project}
				cfg.Retention = backupRetention{KeepLast: 1}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			first, err := service.BackupRun(ctx, backupRunOptions{})
			if err != nil || first.SnapshotID == "" {
				t.Fatalf("first backup: %+v, %v", first, err)
			}
			backupTestWrite(t, filepath.Join(project, "source"), "second", 0600)
			second, err := service.BackupRun(ctx, backupRunOptions{})
			if err != nil || second.SnapshotID == first.SnapshotID || second.SnapshotID == "" {
				t.Fatalf("second backup: %+v, %v", second, err)
			}
			_, id, err := service.BackupReadManifest(ctx, "latest", backupListOptions{})
			if err != nil || id != second.SnapshotID {
				t.Fatalf("read manifest: %q, %v", id, err)
			}
			extract := filepath.Join(dir, "extract")
			m, id, err := service.BackupExtractSnapshot(ctx, "latest", extract, backupListOptions{})
			if err != nil || id != second.SnapshotID || len(m.Projects) != 1 {
				t.Fatalf("extract snapshot: %q, %+v, %v", id, m, err)
			}
			extracted := filepath.Join(restoreExtractedPath(extract, backupStageDir(root)), "projects", m.Projects[0].ID)
			if got := string(backupTestRead(t, filepath.Join(extracted, "source"))); got != "second" {
				t.Fatalf("restored file has %q", got)
			}
			if target, err := os.Readlink(filepath.Join(extracted, "link")); err != nil || target != "source" {
				t.Fatalf("restored link: %q, %v", target, err)
			}
			for _, file := range []string{".env", "build/private"} {
				if _, err := os.Lstat(filepath.Join(extracted, file)); !os.IsNotExist(err) {
					t.Fatalf("filtered file included: %s, %v", file, err)
				}
			}
			pruned, err := service.BackupPrune(ctx, backupPruneOptions{DryRun: true})
			if err != nil || !slices.Equal(pruned.RemovedIDs, []string{first.SnapshotID}) {
				t.Fatalf("prune dry run: %+v, %v", pruned, err)
			}
			pruned, err = service.BackupPrune(ctx, backupPruneOptions{})
			if err != nil || !slices.Equal(pruned.RemovedIDs, []string{first.SnapshotID}) {
				t.Fatalf("prune: %+v, %v", pruned, err)
			}
			snapshots, err := service.BackupSnapshots(ctx, backupListOptions{})
			if err != nil || len(snapshots) != 1 || snapshots[0].ID != second.SnapshotID {
				t.Fatalf("snapshots after prune: %+v, %v", snapshots, err)
			}
		})
	}
}

func TestBackupCoreCLI(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	out, err := os.CreateTemp(dir, "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	original := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = original }()

	oldStart := backupDaemonStartForConfig
	t.Cleanup(func() { backupDaemonStartForConfig = oldStart })
	started := 0
	backupDaemonStartForConfig = func(gotRoot string) error {
		started++
		held, err := restoreFileLockHeld(backupLockPath(gotRoot))
		if gotRoot != root || held || err != nil {
			t.Fatalf("daemon reconciliation under backup.lock: %s, %t, %v", gotRoot, held, err)
		}
		return nil
	}

	project := filepath.Join(dir, "example project")
	err = backupCommand([]string{"config", "--schedule", "15", "--auto-on-stop=false",
		"--add-project", project, "--exclude-project", filepath.Join(project, "ignored"), "--keep-last", "3", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if started != 1 {
		t.Fatalf("scheduled backup daemon reconciled %d times, want 1", started)
	}
	var got backupConfig
	if err := json.Unmarshal(backupTestRead(t, out.Name()), &got); err != nil {
		t.Fatal(err)
	}
	if got.ScheduleMinutes != 15 || got.AutoOnStop || got.Retention.KeepLast != 3 || !slices.Equal(got.ExtraProjectDirs, []string{project}) ||
		!slices.Equal(got.ExcludedProjectDirs, []string{filepath.Join(project, "ignored")}) {
		t.Fatalf("unexpected CLI config: %+v", got)
	}
	if err := backupCommand([]string{"init", "--password-file", cfg.PasswordFile, "--password-stdin", "--repo", cfg.Repository}); err == nil {
		t.Fatal("CLI accepted two password inputs")
	}
	if err := backupCommand([]string{"snapshots", "--help"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(backupTestRead(t, out.Name()), []byte("Usage: ah backup snapshots")) {
		t.Fatal("missing snapshots help")
	}
	if err := backupCommand([]string{"replace-rollback", "--help"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(backupTestRead(t, out.Name()), []byte("Usage: ah backup replace-rollback")) {
		t.Fatal("missing replacement rollback help")
	}
	oldDaemon := backupDaemonSubcommand
	defer func() { backupDaemonSubcommand = oldDaemon }()
	called := false
	backupDaemonSubcommand = func(args []string) error {
		called = slices.Equal(args, []string{"status", "--json"})
		return nil
	}
	if err := backupCommand([]string{"daemon", "status", "--json"}); err != nil || !called {
		t.Fatalf("daemon delegation: called=%t, err=%v", called, err)
	}
}
