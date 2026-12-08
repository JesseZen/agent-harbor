package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func freshTestHerdr(t *testing.T, base, root string) {
	t.Helper()
	path := filepath.Join(base, "herdr-fixture")
	writeExecScript(t, path, `#!/bin/sh
case "$*" in
  "--version") printf 'herdr 0.9.5\n';;
  *"session list --json")
    if test -f "$HOME/started"; then
      printf '{"sessions":[{"name":"agent-harbor","running":true}]}\n'
    else
      printf '{"sessions":[]}\n'
    fi;;
  *" server") touch "$HOME/started";;
esac
`)
	t.Setenv("AGENT_HARBOR_HERDR_BIN", path)
	t.Cleanup(func() {
		if alias, err := managedConfigContext(root); err == nil && alias != filepath.Join(root, "herdr", "config") {
			_ = os.Remove(alias)
		}
	})
}

func freshTestAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s should be absent: %v", path, err)
		}
	}
}

func TestFirstRunStartupAndLegacyWorkspace(t *testing.T) {
	h := harborService{}
	for _, mode := range []string{"local", "legacy shell", "legacy data", "remote", "legacy remote"} {
		t.Run(mode, func(t *testing.T) {
			base, root, _ := backupRestoreFixture(t)
			freshTestHerdr(t, base, root)
			legacy, remote := strings.HasPrefix(mode, "legacy"), strings.HasSuffix(mode, "remote")
			if legacy {
				if err := ensureHome(root); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "legacy data" || mode == "legacy remote" {
				backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: restoreFixtureWorkspace})
				backupFixtureJSON(t, filepath.Join(root, "sessions.json"), []session{})
			}
			var workspace remoteWorkspace
			if remote {
				var err error
				workspace, err = prepareRemoteWorkspace(root, true)
				if err != nil {
					t.Fatal(err)
				}
			} else if err := openHerdrMode(true); err != nil {
				t.Fatal(err)
			}
			if !legacy {
				for _, name := range []string{"cli-bin/codex/current/codex", "cli-jobs/codex.lock", "cli-clients.lock", "cli-update-cache.lock"} {
					backupFixtureWrite(t, filepath.Join(root, name), "fixture")
				}
				backupFixtureJSON(t, cliStatePath(root), cliClientsState{Version: 1})
				backupFixtureJSON(t, filepath.Join(root, "cli-update-cache.json"), map[string]any{})
			}
			status, err := h.FirstRunStatus()
			if err != nil || status.ShowWelcome == legacy || status.Remote != remote {
				t.Fatalf("first-run status: %+v, %v", status, err)
			}
			if remote && status.WorkspaceID != workspace.ID[:8] {
				t.Fatalf("short workspace ID: %+v", status)
			}
			if legacy {
				freshTestAbsent(t, workspaceStatePath(root))
				return
			}
			freshTestAbsent(t, filepath.Join(root, "profiles.json"), backupRootDir(root), freshRestoreStageDir(root))
			if stat, err := os.Stat(workspaceStatePath(root)); err != nil || stat.Mode().Perm() != 0600 || status.State != firstRunPending {
				t.Fatalf("pending file: %v, %+v, %v", stat, status, err)
			}
			if err := h.CompleteFirstRunFresh(); err != nil {
				t.Fatal(err)
			}
			if status, err := h.FirstRunStatus(); err != nil || status.State != firstRunFresh || status.ShowWelcome {
				t.Fatalf("fresh completion: %+v, %v", status, err)
			}
			req := freshRestoreRequest{SnapshotID: restoreFixtureSnapshot, Repository: filepath.Join(base, "repository"),
				PasswordFromStdin: []byte("fixture"), ExpectedProjectTargets: []restoreProjectPlan{}}
			if _, err := h.StartFreshRestore(req); !errors.Is(err, errFreshRestoreTarget) {
				t.Fatalf("start after fresh completion: %v", err)
			}
		})
	}
}

func TestFreshRestoreCLIProtectsTargetClients(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHomeForOpen(root, true); err != nil {
		t.Fatal(err)
	}
	registry := cliStatePath(root)
	backupFixtureJSON(t, registry, cliClientsState{Version: 1, Clients: map[string]cliClientRecord{
		"codex": {CustomPath: "/target/codex"},
	}})
	before := backupFixtureMustRead(t, registry)
	backupFixtureWrite(t, filepath.Join(root, "cli-bin", "codex", "current", "codex"), "target client")
	m := backupFixtureManifest(filepath.Join(base, "source"))
	repo := filepath.Join(base, "repo")
	backupFixtureHooks(t, m, func(_, payload string) {
		backupFixtureStage(t, payload, repo, nil, nil)
		backupFixtureJSON(t, filepath.Join(payload, "state", restoreCLIClientsPath), cliClientsState{Version: 1,
			Clients: map[string]cliClientRecord{"codex": {CustomPath: "/source/codex"}}})
	})
	if err := runRestoreCommand([]string{"--repo", repo, "--yes", "--harbor-only"}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := backupFixtureMustRead(t, registry); got != before {
		t.Fatalf("CLI restore replaced the target registry: %s", got)
	}
}

func TestFreshRestoreReceiptPublicationGate(t *testing.T) {
	_, root, _ := backupRestoreFixture(t)
	if err := ensureHomeForOpen(root, true); err != nil {
		t.Fatal(err)
	}
	id := restoreFixtureWorkspace
	job := freshRestoreJob{
		freshRestoreJobStatus: freshRestoreJobStatus{JobID: id, Phase: freshRestoreSwitching},
		Request:               freshRestoreRequest{SnapshotID: restoreFixtureSnapshot},
	}
	err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		if err := insertFreshRestoreJob(tx, job); err != nil {
			return err
		}
		if err := saveFirstRun(tx, firstRunRecord{State: firstRunPending, JobID: id}); err != nil {
			return err
		}
		_, err := tx.Exec(`
			CREATE TRIGGER fail_publication BEFORE UPDATE ON first_run
			WHEN NEW.state = 'restored' BEGIN SELECT RAISE(ABORT, 'test fail publication'); END
		`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	result := &restoreResult{SnapshotID: restoreFixtureSnapshot}
	if err := publishFreshRestoreReceipt(root, id, result); err == nil {
		t.Fatal("receipt survived a failed workspace commit")
	}
	if got, err := readFreshRestoreJob(root); err != nil || got.Phase != freshRestoreSwitching || got.Result != nil {
		t.Fatalf("receipt became visible before workspace commit: %+v / %v", got, err)
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("DROP TRIGGER fail_publication")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := publishFreshRestoreReceipt(root, id, result); err != nil {
		t.Fatal(err)
	}
	got, err := (harborService{}).FreshRestoreStatus()
	if err != nil || got.Phase != freshRestoreCommitted || got.Result == nil || got.Result.SnapshotID != result.SnapshotID {
		t.Fatalf("committed receipt missing: %+v / %v", got, err)
	}
}

func TestFreshRestoreTargetGuards(t *testing.T) {
	h := harborService{}
	for _, name := range []string{"notes.txt", "sessions.json", "backup/backup.json", "backup/repo.key", "same workspace", "unfinished replace"} {
		t.Run(name, func(t *testing.T) {
			base, root, _ := backupRestoreFixture(t)
			if err := ensureHomeForOpen(root, true); err != nil {
				t.Fatal(err)
			}
			m := backupFixtureManifest(filepath.Join(base, "source"))
			repo := filepath.Join(base, "repo")
			switch name {
			case "sessions.json":
				backupFixtureJSON(t, filepath.Join(root, name), []session{{ID: restoreFixtureWorkspace}})
			case "backup/backup.json":
				cfg := defaultBackupConfig()
				cfg.Repository, cfg.WriterWorkspaceID = repo, restoreFixtureWorkspace
				backupFixtureJSON(t, backupConfigPath(root), cfg)
			case "same workspace":
				m = backupFixtureManifest(root)
				backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: m.SourceWorkspaceID})
			case "unfinished replace":
				backupFixtureWrite(t, restoreReplaceJournalFile(backupRestoreStageDir(root)), "unfinished replacement")
			default:
				backupFixtureWrite(t, filepath.Join(root, name), "unrelated state")
			}
			status, err := h.FirstRunStatus()
			if err != nil || status.ShowWelcome {
				t.Fatalf("non-empty first-run workspace: %+v / %v", status, err)
			}
			backupFixtureHooks(t, m, nil)
			_, err = h.PreviewFreshRestore(freshRestoreRequest{Repository: repo, SnapshotID: restoreFixtureSnapshot})
			if name == "same workspace" {
				if !errors.Is(err, errFreshRestoreTarget) {
					t.Fatalf("first-run preview fell through to rollback: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "contains unrelated state") {
				t.Fatalf("unexpected restore target result: %v", err)
			}
			if name == "unfinished replace" && backupFixtureMustRead(t, restoreReplaceJournalFile(backupRestoreStageDir(root))) != "unfinished replacement" {
				t.Fatal("preview modified interrupted replacement staging")
			}
			if _, err := readFreshRestoreJob(root); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("preview created a restore job: %v", err)
			}
		})
	}
}

func freshTestRepository(t *testing.T, base string, m backupManifest) freshRestoreRequest {
	t.Helper()
	repo := filepath.Join(base, "repo")
	backupFixtureWrite(t, filepath.Join(repo, "config"), "{}")
	payload := filepath.Join(base, "payload")
	backupFixtureStage(t, payload, repo, []profile{{
		ID: strings.Repeat("c", 32), WorkspaceID: m.SourceWorkspaceID, Kind: profileExisting, Name: "Fixture",
	}}, []session{{
		ID: strings.Repeat("b", 32), WorkingDirectory: m.Projects[0].OriginalPath, CreatedAt: time.Now().UTC(),
	}})
	backupFixtureJSON(t, filepath.Join(payload, "manifest.json"), m)
	backupFixtureJSON(t, filepath.Join(payload, "state", restoreCLIClientsPath),
		cliClientsState{Version: 1, Clients: map[string]cliClientRecord{"codex": {CustomPath: "/source/codex"}}})
	backupFixtureWrite(t, filepath.Join(base, "projects", "workspace", "README"), "from snapshot")
	password := []byte("unique-fixture-repository-password\n")
	backupFixtureWrite(t, filepath.Join(base, "password"), string(password))
	t.Setenv("FRESH_TEST_BASE", base)
	t.Setenv("FRESH_TEST_STAGE", m.StageHarborPath)
	t.Setenv("FRESH_TEST_WS", m.SourceWorkspaceID)
	t.Setenv("FRESH_TEST_SNAPSHOT", restoreFixtureSnapshot)
	restic := filepath.Join(base, "restic")
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	t.Setenv("AGENT_HARBOR_RCLONE_BIN", restic)
	writeExecScript(t, restic, `#!/bin/sh
set -eu
cmp -s "$RESTIC_PASSWORD_FILE" "$FRESH_TEST_BASE/password" || exit 12
case "$3" in
  snapshots) printf '[{"id":"%s","tags":["harbor-complete","ws:%s"]}]\n' "$FRESH_TEST_SNAPSHOT" "$FRESH_TEST_WS";;
  ls) printf '{"type":"file","path":"%s/manifest.json"}\n' "$FRESH_TEST_STAGE";;
  dump) cat "$FRESH_TEST_BASE/payload/manifest.json";;
  restore)
    test "$4" = "$FRESH_TEST_SNAPSHOT"
    test "$5" = --target
    mkdir -p "$6$FRESH_TEST_STAGE"
    cp -R "$FRESH_TEST_BASE/payload/." "$6$FRESH_TEST_STAGE"
    cp -R "$FRESH_TEST_BASE/projects" "$6${FRESH_TEST_STAGE%/*}"
    ;;
  *) exit 1;;
esac
`)
	command := detachedRestoreCommand
	detachedRestoreCommand = func(bin string, args ...string) *exec.Cmd {
		return exec.Command(bin, append([]string{"-test.run=^TestFreshRestoreWorkerProcess$", "--"}, args...)...)
	}
	t.Cleanup(func() { detachedRestoreCommand = command })
	return freshRestoreRequest{SnapshotID: restoreFixtureSnapshot, Repository: repo, PasswordFromStdin: password}
}

func TestFreshRestoreWorkerProcess(t *testing.T) {
	if len(os.Args) != 5 || os.Args[3] != "_fresh-restore-worker" {
		return
	}
	base := os.Getenv("FRESH_TEST_BASE")
	password, err := os.ReadFile(filepath.Join(base, "password"))
	if err != nil || strings.Contains(strings.Join(append(os.Environ(), os.Args...), "\n"), strings.TrimSpace(string(password))) {
		os.Exit(98)
	}
	root, _ := bridgeHome()
	extract := restoreExtractSnapshotHook
	restoreExtractSnapshotHook = func(ctx context.Context, snapshot, target string, opts backupListOptions) (backupManifest, string, error) {
		job, err := readFreshRestoreJob(root)
		if err != nil {
			return backupManifest{}, "", err
		}
		if err := writeRestoreJSON(filepath.Join(base, "extract-phase.json"), job); err != nil {
			return backupManifest{}, "", err
		}
		if os.Getenv("FRESH_TEST_CRASH") == "switching-once" && job.Attempt == 2 {
			content, err := os.ReadFile(filepath.Join(base, "workspace", "README"))
			if err != nil || string(content) != "before restore" {
				return backupManifest{}, "", errors.New("retry began before restoring the project preimage")
			}
		}
		return extract(ctx, snapshot, target, opts)
	}
	write := updateReplaceRestoreJournal
	updateReplaceRestoreJournal = func(stage string, journal restoreReplaceJournal) error {
		if err := write(stage, journal); err != nil {
			return err
		}
		if os.Getenv("FRESH_TEST_CRASH") == "committed" && journal.Phase == freshRestoreCommitted {
			os.Exit(93)
		}
		if os.Getenv("FRESH_TEST_PAUSE") == "1" && journal.Phase == freshRestoreSwitching {
			for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(base, "release")); err == nil {
					return nil
				}
			}
			os.Exit(94)
		}
		return nil
	}
	restoreReplaceRename = func(from, to string) error {
		err := os.Rename(from, to)
		if err == nil && to == filepath.Join(root, "profiles.json") {
			mode := os.Getenv("FRESH_TEST_CRASH")
			if job, err := readFreshRestoreJob(root); err == nil && (mode == "switching" || mode == "switching-once" && job.Attempt == 1) {
				_ = os.WriteFile(filepath.Join(base, "swap-phase"), []byte(job.Phase), 0600)
				os.Exit(92)
			}
		}
		return err
	}
	os.Exit(main1(os.Args[3:]))
}

func freshTestWait(t *testing.T, match func(freshRestoreJobStatus) bool) freshRestoreJobStatus {
	t.Helper()
	h := harborService{}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		job, err := h.FreshRestoreStatus()
		if err != nil {
			t.Fatal(err)
		}
		if match(job) {
			if !job.running() {
				root, err := bridgeHome()
				if err != nil {
					t.Fatal(err)
				}
				held, err := restoreFileLockHeld(freshRestoreJobLockPath(root))
				if err != nil {
					t.Fatal(err)
				}
				if held {
					continue
				}
			}
			return job
		}
		if job.Phase == freshRestoreFailed || job.Phase == freshRestoreCommitted {
			t.Fatalf("unexpected terminal job: %+v", job)
		}
	}
	t.Fatal("first-run restore status timed out")
	return freshRestoreJobStatus{}
}

func TestFreshRestoreProjectsAndReadOnlyPreview(t *testing.T) {
	h := harborService{}
	for _, choice := range []string{"harbor-only", "sibling", "overwrite", "became non-empty", "occupied"} {
		t.Run(choice, func(t *testing.T) {
			base, root, _ := backupRestoreFixture(t)
			if err := ensureHomeForOpen(root, true); err != nil {
				t.Fatal(err)
			}
			workspace := filepath.Join(base, "workspace")
			existing := filepath.Join(workspace, "README")
			backupFixtureWrite(t, existing, "pre-existing workspace")
			m := backupFixtureManifest(filepath.Join(base, "source"))
			m.Hostname, m.IncludeCredentials, m.SessionsCount = "old-machine", true, 1
			m.Projects = []backupProjectManifest{{ID: "workspace", OriginalPath: workspace, FileCount: 1}}
			req := freshTestRepository(t, base, m)
			hookGate := filepath.Join(base, "hook-refresh")
			if choice == "sibling" {
				req.PasswordFile, req.PasswordFromStdin = filepath.Join(base, "password"), nil
				herdr := filepath.Join(base, "herdr-hook-fixture")
				writeExecScript(t, herdr, "#!/bin/sh\ntouch "+shellQuote(hookGate)+"\n"+
					"while ! test -f "+shellQuote(hookGate+".released")+"; do sleep 0.02; done\n"+
					"printf 'herdr 0.9.5\\n'\n")
				t.Setenv("AGENT_HARBOR_HERDR_BIN", herdr)
				defer os.WriteFile(hookGate+".released", nil, 0600)
			}
			list, err := h.BackupSnapshots(context.Background(), backupListOptions{
				Repository: req.Repository, PasswordFile: req.PasswordFile, PasswordFromStdin: req.PasswordFromStdin,
			})
			if err != nil || len(list) != 1 || list[0].ID != restoreFixtureSnapshot {
				t.Fatalf("snapshot list: %+v / %v", list, err)
			}
			preview, err := h.PreviewFreshRestore(req)
			if err != nil || preview.SnapshotID != restoreFixtureSnapshot || preview.SourceHostname != m.Hostname || !preview.HasSavedCredentials ||
				len(preview.Projects) != 1 || !preview.Projects[0].ExistingNonEmpty || preview.Projects[0].WillWrite || len(preview.Warnings) == 0 {
				t.Fatalf("conflict preview: %+v / %v", preview, err)
			}
			project := workspace
			switch choice {
			case "harbor-only":
				req.HarborOnly = true
			case "overwrite":
				req.OverwriteProjects = true
			default:
				project = preview.SuggestedProjectTargets[workspace]
				if project != workspace+".restored-"+restoreFixtureSnapshot[:8] {
					t.Fatalf("unexpected sibling %q", project)
				}
				req.MapDirs = map[string]string{workspace: project}
				req.OverwriteProjects = choice == "became non-empty"
			}
			preview, err = h.PreviewFreshRestore(req)
			if err != nil || preview.Projects[0].TargetPath != project || preview.Projects[0].WillWrite == req.HarborOnly {
				t.Fatalf("reviewed project: %+v / %v", preview, err)
			}
			req.ExpectedProjectTargets = preview.Projects
			freshTestAbsent(t, backupRootDir(root), filepath.Join(root, "profiles.json"), freshRestoreStageDir(root), freshRestoreJobLockPath(root))
			if _, err := readFreshRestoreJob(root); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("preview persisted a job: %v", err)
			}
			switch choice {
			case "became non-empty":
				backupFixtureWrite(t, filepath.Join(project, "README"), "after preview")
			case "occupied":
				backupFixtureWrite(t, project, "occupied")
			}
			started, err := h.StartFreshRestore(req)
			if err != nil || started.Phase != freshRestoreChecking || !validID(started.TargetWorkspaceID) {
				t.Fatalf("start: %+v / %v", started, err)
			}
			if choice == "sibling" {
				freshTestWait(t, func(s freshRestoreJobStatus) bool {
					_, err := os.Stat(hookGate)
					return s.Phase == freshRestoreSwitching && err == nil
				})
				if held, err := restoreFileLockHeld(filepath.Join(root, "sessions.lock")); err != nil || held {
					t.Fatalf("hook refresh holds sessions.lock: %v / %v", held, err)
				}
				if held, err := restoreFileLockHeld(freshRestoreJobLockPath(root)); err != nil || !held {
					t.Fatalf("hook refresh lost worker lease: %v / %v", held, err)
				}
				backupFixtureWrite(t, hookGate+".released", "")
			}
			job := freshTestWait(t, func(s freshRestoreJobStatus) bool { return !s.running() && s.Phase != "" })
			if choice == "became non-empty" || choice == "occupied" {
				if job.Phase != freshRestoreFailed || !strings.Contains(job.Error, "preview the first-run restore again") {
					t.Fatalf("stale project approval: %+v", job)
				}
				freshTestAbsent(t, backupConfigPath(root), backupRepoKeyPath(root), filepath.Join(root, "profiles.json"))
				return
			}
			if job.Phase != freshRestoreCommitted || job.Result.TargetWorkspaceID != started.TargetWorkspaceID ||
				job.Result.RestoredSessions != 1 || job.Result.Projects[0] != preview.Projects[0] {
				t.Fatalf("committed receipt: %+v", job)
			}
			if !req.HarborOnly && backupFixtureMustRead(t, filepath.Join(project, "README")) != "from snapshot" {
				t.Fatal("snapshot project was not restored")
			}
			if choice != "overwrite" && backupFixtureMustRead(t, existing) != "pre-existing workspace" {
				t.Fatal("pre-existing project changed")
			}
			if req.PasswordFile != "" {
				cfg, err := backupConfigRequired(root)
				if err != nil || cfg.PasswordFile != req.PasswordFile || job.Request == nil || job.Request.PasswordFile != req.PasswordFile {
					t.Fatalf("restore did not retain the repository password file: %+v / %v", cfg, err)
				}
			}
			freshTestAbsent(t, cliStatePath(root), filepath.Join(root, replaceArchivesRel))
		})
	}
}

func startWorkspaceRestoreTestService(t *testing.T, root string) string {
	t.Helper()
	return startWorkspaceRestoreTestAPI(t, root, harborService{})
}

func startWorkspaceRestoreTestAPI(t *testing.T, root string, service workspaceRestoreService) string {
	t.Helper()
	socket, _ := startWorkspaceTestAPIWithStop(t, root, service)
	return socket
}

func startWorkspaceTestAPIWithStop(t *testing.T, root string, service workspaceRestoreService) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveWorkspace(ctx, root, service) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("workspace service exit: %v", err)
		}
	})
	t.Cleanup(stop)
	socket, err := workspaceServiceSocket(root)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		conn, err := net.DialTimeout("unix", socket, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return socket, stop
		}
	}
	t.Fatal("workspace service did not start")
	return "", stop
}

func TestFreshRestoreDetachedCrashAndReceipt(t *testing.T) {
	h := harborService{}
	base, root, _ := backupRestoreFixture(t)
	freshTestHerdr(t, base, root)
	remote, err := prepareRemoteWorkspace(root, true)
	if err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: remote.ID, Profiles: []profile{}})
	cli := cliClientsState{Version: 1, Clients: map[string]cliClientRecord{"codex": {CustomPath: "/target/codex"}}}
	backupFixtureJSON(t, cliStatePath(root), cli)
	backupFixtureWrite(t, filepath.Join(root, "cli-bin", "codex", "current", "codex"), "target client")
	before := backupFixtureMustRead(t, cliStatePath(root))
	project := filepath.Join(base, "workspace")
	readme := filepath.Join(project, "README")
	backupFixtureWrite(t, readme, "before restore")
	m := backupFixtureManifest(filepath.Join(base, "source"))
	m.Hostname, m.IncludeCredentials, m.SessionsCount = "source-machine", true, 1
	m.Warnings = []string{"fixture warning"}
	m.Projects = []backupProjectManifest{{ID: "workspace", OriginalPath: project, FileCount: 1, LinkedGitWorktree: true}}
	req := freshTestRepository(t, base, m)
	req.OverwriteProjects, req.SavePassword = true, true
	preview, err := h.PreviewFreshRestore(req)
	if err != nil || preview.Mode != restoreCrossHost || preview.TargetWorkspaceID != remote.ID {
		t.Fatalf("prepared remote preview: %+v / %v", preview, err)
	}
	req.ExpectedProjectTargets = preview.Projects
	req.ExpectedWorkspaceID = &preview.TargetWorkspaceID
	req.OperationID = strings.Repeat("1", 32)
	socket := startWorkspaceRestoreTestService(t, root)
	start := func(req freshRestoreRequest) (freshRestoreJobStatus, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return callWorkspaceRestore(ctx, socket, "", &workspaceRestoreSubmission{Request: req, Password: req.PasswordFromStdin})
	}
	t.Setenv("FRESH_TEST_PAUSE", "1")
	t.Setenv("FRESH_TEST_CRASH", "switching")
	stale := req
	changedWorkspaceID := restoreFixtureWorkspace
	stale.ExpectedWorkspaceID = &changedWorkspaceID
	if _, err := start(stale); err == nil || !strings.Contains(err.Error(), "identity changed after preview") {
		t.Fatalf("accepted a different target workspace: %v", err)
	}
	first, err := start(req)
	if err != nil || first.TargetWorkspaceID != remote.ID {
		t.Fatalf("prepared workspace binding: %+v / %v", first, err)
	}
	freshTestWait(t, func(s freshRestoreJobStatus) bool { return s.Phase == freshRestoreRestoringProjects })
	if status, err := h.FirstRunStatus(); err != nil || !status.ShowWelcome || !status.RestoreRunning || !status.Restic.Available || !status.Rclone.Available {
		t.Fatalf("running first-run status: %+v / %v", status, err)
	}
	replay := req
	replay.PasswordFromStdin = nil
	if duplicate, err := start(replay); err != nil || duplicate.JobID != first.JobID || duplicate.Phase != freshRestoreRestoringProjects {
		t.Fatalf("duplicate submission did not read the running task: %+v / %v", duplicate, err)
	}
	other := req
	other.OperationID = strings.Repeat("2", 32)
	if _, err := start(other); !errors.Is(err, errFreshRestoreBusy) {
		t.Fatalf("overlapping worker: %v", err)
	}
	replay.Repository += "-different"
	if _, err := start(replay); err == nil || !strings.Contains(err.Error(), "already belongs") {
		t.Fatalf("operation ID reused for a different request: %v", err)
	}
	if err := h.CompleteFirstRunFresh(); !errors.Is(err, errFreshRestoreBusy) {
		t.Fatalf("fresh completion during restore: %v", err)
	}
	if disk := backupFixtureMustRead(t, workspaceStatePath(root)); strings.Contains(disk, strings.TrimSpace(string(req.PasswordFromStdin))) {
		t.Fatal("repository password appeared in job metadata")
	}
	backupFixtureWrite(t, filepath.Join(base, "release"), "")
	failed := freshTestWait(t, func(s freshRestoreJobStatus) bool { return s.Phase == freshRestoreFailed })
	if failed.JobID != first.JobID || backupFixtureMustRead(t, readme) != "before restore" {
		t.Fatalf("interrupted worker did not restore project preimage: %+v", failed)
	}
	var extracting freshRestoreJob
	if err := readRestoreJSON(filepath.Join(base, "extract-phase.json"), &extracting); err != nil || extracting.Phase != freshRestoreExtracting ||
		backupFixtureMustRead(t, filepath.Join(base, "swap-phase")) != freshRestoreSwitching {
		t.Fatalf("worker did not persist extracting and switching phases: %+v / %v", extracting, err)
	}
	freshTestAbsent(t, backupConfigPath(root), backupRepoKeyPath(root), freshRestoreStageDir(root), filepath.Join(root, sessionSetPath))
	if status, err := h.FirstRunStatus(); err != nil || status.State != firstRunPending || !status.ShowWelcome || status.RestoreRunning {
		t.Fatalf("first run should be retryable: %+v / %v", status, err)
	}

	t.Setenv("FRESH_TEST_PAUSE", "0")
	t.Setenv("FRESH_TEST_CRASH", "committed")
	firstRequest := req
	req.OperationID = other.OperationID
	second, err := start(req)
	if err != nil || second.JobID == first.JobID {
		t.Fatalf("retry start: %+v / %v", second, err)
	}
	job := freshTestWait(t, func(s freshRestoreJobStatus) bool { return s.Phase == freshRestoreCommitted })
	for _, previous := range []struct {
		req   freshRestoreRequest
		phase string
	}{{firstRequest, freshRestoreFailed}, {req, freshRestoreCommitted}} {
		previous.req.PasswordFromStdin = nil
		if replayed, err := start(previous.req); err != nil || replayed.JobID != previous.req.OperationID || replayed.Phase != previous.phase {
			t.Fatalf("terminal task replay: %+v / %v", replayed, err)
		}
	}
	for _, id := range []string{first.JobID, second.JobID} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		polled, err := callWorkspaceRestore(ctx, socket, id, nil)
		cancel()
		if err != nil || polled.JobID != id || polled.Request == nil || len(polled.Request.PasswordFromStdin) != 0 {
			t.Fatalf("reconnected operation status: %+v / %v", polled, err)
		}
	}
	r := job.Result
	if job.JobID != second.JobID || r == nil || r.Repository != req.Repository || r.SnapshotID != restoreFixtureSnapshot ||
		r.SourceHostname != m.Hostname || !r.HasSavedCredentials || r.RestoredSessions != 1 || r.ReboundProfiles != 1 || r.TargetWorkspaceID != remote.ID ||
		len(r.Projects) != 1 || r.Projects[0] != preview.Projects[0] || len(r.ManualSteps) == 0 || len(r.Warnings) == 0 {
		t.Fatalf("reconnected receipt: %+v / %+v", job, r)
	}
	reg, err := readRestoreRegistry(root)
	if err != nil || reg.WorkspaceID != remote.ID || len(reg.Profiles) != 1 || reg.Profiles[0].WorkspaceID != remote.ID ||
		backupFixtureMustRead(t, cliStatePath(root)) != before ||
		backupFixtureMustRead(t, readme) != "from snapshot" {
		t.Fatalf("committed workspace: %+v / %v", reg, err)
	}
	freshTestAbsent(t, freshRestoreStageDir(root), filepath.Join(root, replaceArchivesRel), filepath.Join(root, "sessions.json"))
	records, err := listSavedSessions()
	if err != nil || len(records) != 1 || records[0].ID != strings.Repeat("b", 32) || records[0].WorkingDirectory != project {
		t.Fatalf("recovered receipt did not publish rebound SQLite sessions: %+v / %v", records, err)
	}
	if key := backupFixtureMustRead(t, backupRepoKeyPath(root)); key != string(req.PasswordFromStdin) {
		t.Fatal("committed restore did not save the explicitly requested repository key")
	}
	if cfg, err := backupConfigRequired(root); err != nil || cfg.WriteAuthorized || cfg.ScheduleMinutes != 0 {
		t.Fatalf("cross-host restore enabled backup writes: %+v / %v", cfg, err)
	}
	if status, err := h.FirstRunStatus(); err != nil || status.State != firstRunRestored || status.JobID != second.JobID || !status.ReceiptUnseen || !status.ShowWelcome {
		t.Fatalf("unread receipt: %+v / %v", status, err)
	}
	if err := h.MarkFirstRunReceiptSeen(); err != nil {
		t.Fatal(err)
	}
	if status, err := h.FirstRunStatus(); err != nil || status.ReceiptUnseen || status.ShowWelcome {
		t.Fatalf("read receipt: %+v / %v", status, err)
	}
	discard := freshRestoreStageDir(root) + ".discard"
	backupFixtureWrite(t, filepath.Join(discard, "prev", "profiles.json"), "leftover cleanup")
	if status, err := h.FreshRestoreStatus(); err != nil || status.JobID != second.JobID || status.Result == nil {
		t.Fatalf("read receipt lost its result: %+v / %v", status, err)
	}
	freshTestAbsent(t, discard)
}

func TestFreshRestoreCLIRejoinsStoredLatestWithoutReadingRepository(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHomeForOpen(root, true); err != nil {
		t.Fatal(err)
	}
	repo, err := scopedS3Repository("s3:https://example.invalid/bucket/checkpoints", restoreFixtureWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("1", 32)
	password := filepath.Join(base, "unavailable-password-file")
	job := freshRestoreJob{
		freshRestoreJobStatus: freshRestoreJobStatus{
			JobID: id, Phase: freshRestoreCommitted,
			Result: &restoreResult{Mode: restoreCrossHost, SnapshotID: restoreFixtureSnapshot, TargetBridgeHome: root},
		},
		Request: freshRestoreRequest{
			OperationID: id, SnapshotID: restoreFixtureSnapshot, SnapshotSelector: "latest", Repository: repo,
			PasswordFile: password, HarborOnly: true, ExpectedProjectTargets: []restoreProjectPlan{},
		},
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		if err := insertFreshRestoreJob(tx, job); err != nil {
			return err
		}
		if err := saveFirstRun(tx, firstRunRecord{State: firstRunRestored, JobID: id}); err != nil {
			return err
		}
		return updateFreshRestoreJob(tx, job)
	}); err != nil {
		t.Fatal(err)
	}
	startWorkspaceRestoreTestService(t, root)
	args := []string{"--operation-id", id, "--repo", repo, "--password-file", password, "--harbor-only", "--yes", "--json"}
	var output bytes.Buffer
	if err := runRestoreCommand(args, strings.NewReader(""), &output); err != nil {
		t.Fatal(err)
	}
	var result restoreResult
	if err := json.Unmarshal(output.Bytes(), &result); err != nil || result.SnapshotID != restoreFixtureSnapshot {
		t.Fatalf("CLI did not return the recorded recovery point: %+v / %v", result, err)
	}
	if err := runRestoreCommand(append(args, "--snapshot", restoreFixtureSnapshot), strings.NewReader(""), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "already belongs to a different request") {
		t.Fatalf("CLI accepted a different snapshot selector: %v", err)
	}
}

func TestFreshRestoreWorkerRestartsWithPinnedTarget(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHomeForOpen(root, true); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(base, "workspace")
	readme := filepath.Join(project, "README")
	backupFixtureWrite(t, readme, "before restore")
	manifest := backupFixtureManifest(filepath.Join(base, "source"))
	manifest.SessionsCount = 1
	manifest.Projects = []backupProjectManifest{{ID: "workspace", OriginalPath: project, FileCount: 1}}
	req := freshTestRepository(t, base, manifest)
	req.OperationID, req.OverwriteProjects = strings.Repeat("1", 32), true
	service := harborService{}
	preview, err := service.PreviewFreshRestore(req)
	if err != nil {
		t.Fatal(err)
	}
	req.ExpectedProjectTargets, req.ExpectedWorkspaceID = preview.Projects, &preview.TargetWorkspaceID
	t.Setenv("FRESH_TEST_CRASH", "switching-once")
	started, err := service.StartFreshRestore(req)
	if err != nil || started.Attempt != 1 || !validID(started.TargetWorkspaceID) {
		t.Fatalf("submit first attempt: %+v / %v", started, err)
	}
	final := freshTestWait(t, func(s freshRestoreJobStatus) bool {
		return s.Phase == freshRestoreCommitted || s.Phase == freshRestoreFailed
	})
	if final.Phase != freshRestoreCommitted || final.Attempt != 2 || final.JobID != started.JobID ||
		final.Result.TargetWorkspaceID != started.TargetWorkspaceID || final.Result.SnapshotID != req.SnapshotID {
		t.Fatalf("supervisor did not resume the bound operation: %+v", final)
	}
	if got := backupFixtureMustRead(t, readme); got != "from snapshot" {
		t.Fatalf("retry did not apply the checkpoint: %q", got)
	}
}

type freshRestoreContendedSubmission struct {
	harborService
	root string
	once sync.Once
}

func (s *freshRestoreContendedSubmission) StartFreshRestore(req freshRestoreRequest) (freshRestoreJobStatus, error) {
	var lease *os.File
	var err error
	s.once.Do(func() { lease, err = lockFreshRestoreWorker(s.root) })
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if lease != nil {
		defer lease.Close()
	}
	return s.harborService.StartFreshRestore(req)
}

func TestFreshRestoreColdServiceReconcilesPendingAttempt(t *testing.T) {
	for _, fromStdin := range []bool{false, true} {
		name := "durable password file"
		if fromStdin {
			name = "transient password"
		}
		t.Run(name, func(t *testing.T) {
			base, root, _ := backupRestoreFixture(t)
			if err := ensureHomeForOpen(root, true); err != nil {
				t.Fatal(err)
			}
			manifest := backupFixtureManifest(filepath.Join(base, "source"))
			manifest.SessionsCount = 1
			manifest.Projects = []backupProjectManifest{{ID: "workspace", OriginalPath: filepath.Join(base, "workspace"), FileCount: 1}}
			req := freshTestRepository(t, base, manifest)
			req.OperationID, req.HarborOnly = restoreFixtureWorkspace, true
			preview, err := (harborService{}).PreviewFreshRestore(req)
			if err != nil {
				t.Fatal(err)
			}
			req.ExpectedProjectTargets = preview.Projects
			input := req.PasswordFromStdin
			req.PasswordFromStdin = nil
			if !fromStdin {
				req.PasswordFile = filepath.Join(base, "password")
			}
			id := strings.Repeat("f", 32)
			if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
				job := freshRestoreJob{
					freshRestoreJobStatus: freshRestoreJobStatus{
						JobID: req.OperationID, Phase: freshRestoreExtracting, TargetWorkspaceID: id, Attempt: 1,
					},
					Request: req,
				}
				if err := insertFreshRestoreJob(tx, job); err != nil {
					return err
				}
				return saveFirstRun(tx, firstRunRecord{State: firstRunPending, JobID: req.OperationID})
			}); err != nil {
				t.Fatal(err)
			}
			var service workspaceRestoreService = harborService{}
			if fromStdin {
				service = &freshRestoreContendedSubmission{root: root}
			}
			startWorkspaceRestoreTestAPI(t, root, service)
			if fromStdin {
				waiting := freshTestWait(t, func(s freshRestoreJobStatus) bool {
					return s.Phase == freshRestoreInterrupted
				})
				if !waiting.AwaitingCredentials || waiting.Attempt != 1 || waiting.TargetWorkspaceID != id {
					t.Fatalf("interrupted operation did not wait for its password: %+v", waiting)
				}
				// A status reader can still hold the lease after marking an attempt interrupted.
				lease, err := lockFreshRestoreWorker(root)
				if err != nil {
					t.Fatal(err)
				}
				busy, err := resumeFreshRestore(root, req.OperationID, freshRestoreWorkerInput{Password: input})
				_ = lease.Close()
				if !errors.Is(err, errFreshRestoreBusy) || busy.JobID != req.OperationID || busy.Phase != freshRestoreInterrupted {
					t.Fatalf("supervised resume lost its retry after lease contention: %+v / %v", busy, err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				req.PasswordFromStdin = input
				result, err := waitWorkspaceRestore(ctx, waiting, req)
				if err != nil || result.TargetWorkspaceID != id || result.SnapshotID != req.SnapshotID {
					t.Fatalf("CLI did not retry credential delivery after lease contention: %+v / %v", result, err)
				}
			}
			final := freshTestWait(t, func(s freshRestoreJobStatus) bool {
				return s.Phase == freshRestoreCommitted || s.Phase == freshRestoreFailed
			})
			if final.Phase != freshRestoreCommitted || final.Attempt != 2 || final.JobID != req.OperationID ||
				final.Result.TargetWorkspaceID != id || final.Result.SnapshotID != req.SnapshotID {
				t.Fatalf("cold service did not complete the original operation: %+v", final)
			}
		})
	}
}

func FuzzRestoreOperationBinding(f *testing.F) {
	f.Add(uint8(0), []byte("new repository password"))
	f.Add(uint8(1), []byte{})
	f.Add(uint8(62), []byte("new secret"))
	f.Fuzz(func(t *testing.T, changes uint8, secret []byte) {
		stored := freshRestoreRequest{
			OperationID: strings.Repeat("1", 32), SnapshotID: restoreFixtureSnapshot,
			SnapshotSelector: "latest", Repository: "s3:https://example.invalid/checkpoints",
			MapDirs:                map[string]string{"/old/project": "/new/project"},
			ExpectedProjectTargets: []restoreProjectPlan{{TargetPath: "/new/project", WillWrite: true}},
		}
		submitted := stored
		submitted.PasswordFromStdin = secret
		submitted.s3Environment = map[string]string{"AWS_SECRET_ACCESS_KEY": string(secret)}
		if changes&1 != 0 {
			submitted.SnapshotSelector = restoreFixtureSnapshot
		}
		if changes&2 != 0 {
			submitted.SnapshotID = restoreFixturePreSnapshot
		}
		if changes&4 != 0 {
			submitted.Repository += "-changed"
		}
		if changes&8 != 0 {
			submitted.MapDirs = map[string]string{"/old/project": "/new/elsewhere"}
		}
		if changes&16 != 0 {
			submitted.OverwriteShared = true
		}
		if changes&32 != 0 {
			submitted.ExpectedProjectTargets = []restoreProjectPlan{{TargetPath: "/new/project", WillWrite: false}}
		}
		if changes&64 != 0 {
			differentWorkspace := strings.Repeat("a", 32)
			submitted.ExpectedWorkspaceID = &differentWorkspace
		}
		if err := matchFreshRestoreRequest(stored, submitted); (err == nil) != (changes&127 == 0) {
			t.Fatalf("incorrect binding decision for mask %d: %v", changes&127, err)
		}
		data, err := json.Marshal(submitted)
		if err != nil {
			t.Fatal(err)
		}
		var persisted freshRestoreRequest
		if err := json.Unmarshal(data, &persisted); err != nil {
			t.Fatal(err)
		}
		if persisted.PasswordFromStdin != nil || persisted.s3Environment != nil ||
			bytes.Contains(data, []byte("AWS_SECRET_ACCESS_KEY")) || bytes.Contains(data, []byte("PasswordFromStdin")) {
			t.Fatal("restore operation metadata contains credentials")
		}
	})
}

func FuzzFreshRestoreWorkerExit(f *testing.F) {
	f.Add(uint8(0), uint8(1), false)
	f.Add(uint8(1), uint8(2), false)
	f.Add(uint8(3), uint8(1), true)
	f.Add(uint8(5), uint8(1), false)
	f.Fuzz(func(t *testing.T, selector, attempt uint8, applicationFailure bool) {
		phases := [...]string{freshRestoreChecking, freshRestoreExtracting, freshRestoreRestoringProjects,
			freshRestoreSwitching, freshRestoreInterrupted, freshRestoreCommitted, freshRestoreFailed}
		phaseIndex := int(selector) % len(phases)
		before := freshRestoreJobStatus{
			JobID: restoreFixtureWorkspace, TargetWorkspaceID: strings.Repeat("f", 32),
			Phase: phases[phaseIndex], Attempt: int(attempt % uint8(maxFreshRestoreAttempts+1)),
		}
		job := freshRestoreJob{freshRestoreJobStatus: before, Request: freshRestoreRequest{SnapshotID: restoreFixtureSnapshot}}
		var cause error
		if applicationFailure {
			cause = errors.New("project targets changed")
		}
		changed := job.recordWorkerExit(cause)
		if phaseIndex >= 4 {
			if changed || job.freshRestoreJobStatus != before {
				t.Fatal("a worker exit modified an inactive operation")
			}
			return
		}
		wantPhase := freshRestoreFailed
		if !applicationFailure && before.Attempt > 0 && before.Attempt < maxFreshRestoreAttempts {
			wantPhase = freshRestoreInterrupted
		}
		if !changed || job.Phase != wantPhase || job.Attempt != before.Attempt ||
			job.JobID != before.JobID || job.TargetWorkspaceID != before.TargetWorkspaceID || job.Request.SnapshotID != restoreFixtureSnapshot {
			t.Fatalf("worker exit violated restore invariants: before %+v, after %+v", before, job)
		}
	})
}

func TestFreshRestoreWorkerPhasesOnlyAdvanceInOrder(t *testing.T) {
	phases := []string{freshRestoreChecking, freshRestoreExtracting, freshRestoreRestoringProjects,
		freshRestoreSwitching, freshRestoreInterrupted, freshRestoreCommitted, freshRestoreFailed}
	edges := map[[2]string]bool{
		{freshRestoreChecking, freshRestoreExtracting}:          true,
		{freshRestoreExtracting, freshRestoreRestoringProjects}: true,
		{freshRestoreExtracting, freshRestoreSwitching}:         true,
		{freshRestoreRestoringProjects, freshRestoreSwitching}:  true,
	}
	for _, from := range phases {
		for _, to := range phases {
			if got, want := validFreshRestoreAdvance(from, to), edges[[2]string{from, to}]; got != want {
				t.Errorf("advance from %s to %s = %t, want %t", from, to, got, want)
			}
		}
	}
}
