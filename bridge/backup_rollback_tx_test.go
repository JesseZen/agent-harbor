package main

import (
	"context"
	"errors"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const rollbackCrashPoint = "AH_TEST_ROLLBACK_CRASH_POINT"
const rollbackTestSessionID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const rollbackTestOldProjectID = "cccccccccccccccccccccccccccccccc"
const rollbackTestSnapshotProjectID = "dddddddddddddddddddddddddddddddd"

func TestBackupRestoreRollbackProcessCrash(t *testing.T) {
	if point := os.Getenv(rollbackCrashPoint); point != "" {
		runRollbackCrashFixture(t, point)
		return
	}
	for _, point := range []string{"extracting", "switching", "committed"} {
		t.Run(point, func(t *testing.T) {
			base, root, home := backupRestoreFixture(t)
			project, repo := filepath.Join(home, "project"), filepath.Join(base, "repo")
			if err := ensureHome(root); err != nil {
				t.Fatal(err)
			}
			backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{
				Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{},
			})
			cfg := defaultBackupConfig()
			cfg.Repository = repo
			if err := writeBackupConfig(root, cfg); err != nil {
				t.Fatal(err)
			}
			backupFixtureWrite(t, filepath.Join(root, "shortcuts.json"), "before")
			backupFixtureWrite(t, filepath.Join(project, "file"), "before")
			backupFixtureWrite(t, filepath.Join(project, "untouched"), "external")
			records := workspaceSessionRows{
				records: []session{{
					ID: rollbackTestSessionID, Version: 3, Name: "before", WorkingDirectory: project, ProjectID: rollbackTestOldProjectID,
				}},
				projects: workspaceProjectBindings{project: rollbackTestOldProjectID},
			}
			if err := records.install(root, root); err != nil {
				t.Fatal(err)
			}
			oldSet, err := readSessionSet(root)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBackupRestoreRollbackProcessCrash$")
			cmd.Env = append(os.Environ(), rollbackCrashPoint+"="+point)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL || ctx.Err() != nil {
				t.Fatalf("rollback did not reach the crash point: %v\n%s", err, out)
			}
			stage := rollbackStageDir(root)
			var journal restoreReplaceJournal
			err = readRestoreJSON(restoreReplaceJournalFile(stage), &journal)
			switch point {
			case "extracting":
				if !os.IsNotExist(err) || backupFixtureMustRead(t, filepath.Join(project, "file")) != "before" {
					t.Fatalf("extraction reached live state: %+v / %v", journal, err)
				}
				backupFixtureHooks(t, backupFixtureManifest(root), nil)
				if _, err := (harborService{}).RestoreWorkspace(ctx, restoreOptions{DryRun: true}); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(stage); err != nil {
					t.Fatalf("dry-run recovered a previous operation: %v", err)
				}
			case "switching":
				if err != nil || journal.Phase != point || backupFixtureMustRead(t, filepath.Join(project, "file")) != "snapshot" {
					t.Fatalf("rollback interrupted before overlay/state switch: %+v / %v", journal, err)
				}
				if _, err := readRestoreRegistry(root); !os.IsNotExist(err) {
					t.Fatalf("expected the previous registry to have moved: %v\n%s", err, out)
				}
				if _, err := getSession(rollbackTestSessionID); err == nil || !strings.Contains(err.Error(), "needs restore recovery") {
					t.Fatalf("Session lookup accepted partially switched state: %v", err)
				}
			case "committed":
				if err != nil || journal.Phase != point {
					t.Fatalf("rollback interrupted before commit: %+v / %v", journal, err)
				}
				// If retirement cannot be synced, the previous files must still be
				// intact in the retired directory. Reopening should only remove it.
				injected := errors.New("interrupted journal retirement")
				syncDir := syncRestoreDirectory
				syncRestoreDirectory = func(dir string) error {
					if dir == filepath.Dir(stage) {
						return injected
					}
					return syncDir(dir)
				}
				err := recoverRollbackStageIfPresent(ctx, root)
				syncRestoreDirectory = syncDir
				var cleanup restoreCleanupError
				if !errors.Is(err, injected) || !errors.As(err, &cleanup) {
					t.Fatalf("expected the retirement sync interruption: %v", err)
				}
				prior, err := readSessionSet(filepath.Join(stage+".discard", "prev"))
				if err != nil || prior != oldSet {
					t.Fatalf("preimages disappeared before retirement was durable: %q / %v", prior, err)
				}
			}
			for range 2 {
				if err := recoverRollbackStageIfPresent(ctx, root); err != nil {
					t.Fatalf("recover interrupted rollback: %v", err)
				}
			}
			want := "before"
			projectID := rollbackTestOldProjectID
			if point == "committed" {
				want = "snapshot"
				projectID = rollbackTestSnapshotProjectID
				if got := backupFixtureMustRead(t, filepath.Join(project, "new", "file")); got != want {
					t.Fatalf("committed project file lost: %q", got)
				}
			} else if _, err := os.Stat(filepath.Join(project, "new")); !os.IsNotExist(err) {
				t.Fatalf("uncommitted project directory survived: %v", err)
			}
			set, err := readSessionSet(root)
			if err != nil || (set == oldSet) != (point != "committed") {
				t.Fatalf("recovered wrong Session selector: %q (previous %q) / %v", set, oldSet, err)
			}
			if s, err := getSession(rollbackTestSessionID); err != nil || s.Name != want || s.ProjectID != projectID {
				t.Fatalf("wrong Session after recovery: %+v / %v", s, err)
			}
			if bindings, err := loadWorkspaceProjectBindings(root, set); err != nil || bindings[project] != projectID {
				t.Fatalf("wrong project binding after recovery: %+v / %v", bindings, err)
			}
			if _, err := readRestoreRegistry(root); err != nil {
				t.Fatalf("Profile registry missing after recovery: %v", err)
			}
			for path, expected := range map[string]string{
				filepath.Join(root, "shortcuts.json"): want,
				filepath.Join(project, "file"):        want,
				filepath.Join(project, "untouched"):   "external",
			} {
				if got := backupFixtureMustRead(t, path); got != expected {
					t.Errorf("%s = %q, want %q", path, got, expected)
				}
			}
			for _, path := range []string{stage, stage + ".discard", filepath.Join(root, replaceArchivesRel)} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("unexpected remaining rollback data at %s: %v", path, err)
				}
			}
		})
	}
}

func runRollbackCrashFixture(t *testing.T, point string) {
	root, err := bridgeHome()
	if err != nil {
		t.Fatal(err)
	}
	repo, project := filepath.Join(filepath.Dir(root), "repo"), filepath.Join(os.Getenv("HOME"), "project")
	kill := func() {
		if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		// The signal may reach another OS thread first. Stay at the crash point.
		time.Sleep(30 * time.Second)
		t.Fatal("kill did not stop the rollback process")
	}
	m := backupFixtureManifest(root)
	m.SessionStore, m.SessionsCount = sessionCheckpointFormat, 1
	m.ProjectBindings = workspaceProjectBindings{project: rollbackTestSnapshotProjectID}
	m.Projects = []backupProjectManifest{{ID: rollbackTestSnapshotProjectID, OriginalPath: project, FileCount: 2}}
	backupFixtureHooks(t, m, func(extract, payload string) {
		if !strings.HasPrefix(filepath.Base(extract), "extract-") {
			t.Fatalf("rollback reused an extraction directory: %s", extract)
		}
		if point == "extracting" {
			backupFixtureWrite(t, filepath.Join(extract, "partial"), "extracted bytes")
			kill()
		}
		backupFixtureStage(t, payload, repo, nil, nil)
		rows := workspaceSessionRows{records: []session{{
			ID: rollbackTestSessionID, Version: 3, Name: "snapshot", WorkingDirectory: project, ProjectID: rollbackTestSnapshotProjectID,
		}}}
		if err := writeSessionCheckpoint(context.Background(), filepath.Join(payload, "state", sessionCheckpointPath), rows); err != nil {
			t.Fatal(err)
		}
		backupFixtureWrite(t, filepath.Join(payload, "state", "shortcuts.json"), "snapshot")
		source := restoreExtractedPath(extract, project)
		backupFixtureWrite(t, filepath.Join(source, "file"), "snapshot")
		backupFixtureWrite(t, filepath.Join(source, "new", "file"), "snapshot")
	})
	if point == "switching" {
		restoreReplaceRename = func(from, to string) error {
			if from == filepath.Join(rollbackStageDir(root), "next", "profiles.json") {
				if _, err := os.Lstat(to); !os.IsNotExist(err) {
					t.Fatalf("fixture reached the swap before moving the old registry: %v", err)
				}
				kill()
			}
			return os.Rename(from, to)
		}
	}
	if point == "committed" {
		write := updateReplaceRestoreJournal
		updateReplaceRestoreJournal = func(stage string, journal restoreReplaceJournal) error {
			if err := write(stage, journal); err != nil {
				return err
			}
			if journal.Phase == "committed" {
				kill()
			}
			return nil
		}
	}
	result, err := (harborService{}).RestoreWorkspace(context.Background(), restoreOptions{
		Repository: repo, Confirmed: true, SkipPreSnapshot: true, OverwriteProjects: true,
	})
	t.Fatalf("fixture failed to interrupt the rollback at %s: %+v / %v", point, result, err)
}

func TestBackupRestoreRollbackRefusesUnjournaledPreviousState(t *testing.T) {
	_, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(rollbackStageDir(root), "prev", "profiles.json")
	backupFixtureWrite(t, state, "previous registry")
	if err := recoverRollbackStageIfPresent(context.Background(), root); err == nil || !strings.Contains(err.Error(), "previous state without a journal") {
		t.Fatalf("rollback accepted unexplained previous state: %v", err)
	}
	if got := backupFixtureMustRead(t, state); got != "previous registry" {
		t.Fatalf("recovery modified the unexplained state: %q", got)
	}
}

func FuzzBackupRestoreRollbackReplaysEveryStateRenamePrefix(f *testing.F) {
	// Cover every presence combination and interrupted rename prefix both
	// with and without the Profile directory in the transaction.
	for _, pathCount := range []int{2, 3} {
		for mask := range uint8(1 << (2 * pathCount)) {
			for cut := range bits.OnesCount8(mask) + 1 {
				f.Add(mask, uint8(cut), pathCount == 3)
			}
		}
	}
	f.Fuzz(func(t *testing.T, mask, cut uint8, withProfiles bool) {
		paths := []string{sessionSetPath, "backup/backup.json"}
		if withProfiles {
			paths = append(paths, "profiles")
		}
		mask &= (1 << (2 * len(paths))) - 1
		cut %= uint8(bits.OnesCount8(mask) + 1)
		has := func(path, side int) bool { return mask&(1<<(2*path+side)) != 0 }
		base := t.TempDir()
		root, next, prev := filepath.Join(base, "live"), filepath.Join(base, "next"), filepath.Join(base, "prev")
		unrelated := filepath.Join(root, "backup", "unrelated")
		backupFixtureWrite(t, unrelated, "keep")
		for _, dir := range []string{next, prev} {
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		for i, path := range paths {
			before, after := filepath.Join(root, path), filepath.Join(next, path)
			if path == "profiles" {
				before, after = filepath.Join(before, "old", "config"), filepath.Join(after, "new", "config")
			}
			if has(i, 0) {
				backupFixtureWrite(t, before, "before")
			}
			if has(i, 1) {
				backupFixtureWrite(t, after, "snapshot")
			}
		}
		inventory, err := restoreStateInventory(root, paths)
		if err != nil {
			t.Fatal(err)
		}
		if cut > 0 {
			killed := errors.New("fixture interrupt after rename")
			func() {
				defer func() {
					if r := recover(); r != nil && r != killed {
						panic(r)
					}
				}()
				count := 0
				_, err := swapRestorePaths(root, next, prev, inventory, func(from, to string) error {
					if err := os.Rename(from, to); err != nil {
						return err
					}
					count++
					if count == int(cut) {
						panic(killed)
					}
					return nil
				})
				t.Fatalf("switch did not reach rename %d: %v", cut, err)
			}()
		}
		for range 2 {
			if err := recoverRestorePreimages(t.Context(), root, prev, base, restoreReplaceJournal{
				restoreReplaceMetadata: restoreReplaceMetadata{Paths: inventory},
			}); err != nil {
				t.Fatal(err)
			}
			for i, path := range paths {
				live := filepath.Join(root, path)
				if !has(i, 0) {
					freshTestAbsent(t, live)
					continue
				}
				if path == "profiles" {
					freshTestAbsent(t, filepath.Join(live, "new"))
					live = filepath.Join(live, "old", "config")
				}
				if got := backupFixtureMustRead(t, live); got != "before" {
					t.Fatalf("previous state for %s was not recovered: %q", path, got)
				}
			}
		}
		if got := backupFixtureMustRead(t, unrelated); got != "keep" {
			t.Fatalf("unrelated state was changed: %q", got)
		}
	})
}
