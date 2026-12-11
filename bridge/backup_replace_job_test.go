package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackupReplaceJobPersistsBeforeLaunchingAndCanBeReadAgain(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{}})
	backupFixtureJSON(t, filepath.Join(root, "sessions.json"), []session{})
	cfg := defaultBackupConfig()
	cfg.Repository, cfg.WriterWorkspaceID, cfg.WriteAuthorized = filepath.Join(base, "repo"), restoreFixtureWorkspace, false
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	request := backupReplaceRequest{
		SnapshotID: restoreFixtureSnapshot, TargetWorkspaceID: restoreFixtureWorkspace,
		Repository:             cfg.Repository,
		ExpectedStopSessionIDs: []string{},
	}
	request.JobID = strings.Repeat("9", 32)
	originalCommand := detachedRestoreCommand
	t.Cleanup(func() { detachedRestoreCommand = originalCommand })
	var launched atomic.Int32
	req := freshRestoreRequest{
		Mode: restoreReplace, OperationID: request.JobID, Replacement: &request,
		SnapshotID: request.SnapshotID, ExpectedWorkspaceID: &request.TargetWorkspaceID,
		Repository: cfg.Repository, PasswordFromStdin: []byte("fixture"),
	}
	detachedRestoreCommand = func(_ string, _ ...string) *exec.Cmd {
		launched.Add(1)
		job, err := findFreshRestoreJob(root, request.JobID)
		if err != nil || job.Phase != freshRestoreChecking ||
			job.Request.SnapshotID != request.SnapshotID || job.TargetWorkspaceID != request.TargetWorkspaceID {
			t.Errorf("worker started before its request was persisted: %+v, %v", job, err)
		}
		if held, err := restoreFileLockHeld(freshRestoreJobLockPath(root)); err != nil || !held {
			t.Errorf("workspace worker lease was not acquired before launch: %t, %v", held, err)
		}
		competing := request
		competing.JobID = strings.Repeat("e", 32)
		other := req
		other.OperationID, other.Replacement = competing.JobID, &competing
		if _, err := (harborService{}).StartFreshRestore(other); !errors.Is(err, errFreshRestoreBusy) {
			t.Errorf("overlapping replacement was accepted: %v", err)
		}
		return exec.Command("/bin/sh", "-c", "cat >/dev/null")
	}
	started, err := (harborService{}).StartFreshRestore(req)
	if err != nil || started.JobID != request.JobID || started.Attempt != 1 {
		t.Fatalf("replacement job did not launch with a durable ID: %+v / %v", started, err)
	}
	var settled freshRestoreJob
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); time.Sleep(15 * time.Millisecond) {
		settled, err = findFreshRestoreJob(root, request.JobID)
		if err == nil && !settled.pending() {
			if held, err := restoreFileLockHeld(freshRestoreJobLockPath(root)); err == nil && !held {
				break
			}
		}
	}
	if settled.Phase != freshRestoreFailed || settled.Attempt != 2 || launched.Load() != 2 {
		t.Fatalf("worker exits did not settle the original operation: %+v / launches=%d", settled, launched.Load())
	}
	job := backupReplaceJob{Request: request, Status: backupReplaceJobSucceeded,
		Result: &restoreResult{Mode: restoreReplace, SnapshotID: request.SnapshotID, TargetWorkspaceID: request.TargetWorkspaceID}}
	archiveID := strings.Repeat("8", 32)
	archive := restoreReplaceArchive{
		restoreReplaceMetadata: restoreReplaceMetadata{Version: restoreReplaceJournalVersion, SnapshotID: request.SnapshotID,
			JobID: job.Request.JobID, SourceWorkspaceID: "cccccccccccccccccccccccccccccccc", CreatedAt: time.Now().UTC(),
			Paths: []restoreReplaceJournalEntry{{Path: "profiles.json", HadOld: true}, {Path: "sessions.json", HadOld: true},
				{Path: "shortcuts.json", HadOld: true}, {Path: "backup/backup.json", HadOld: true}}},
		WorkspaceID: request.TargetWorkspaceID, StateDirectory: filepath.Join(replaceArchivesRel, archiveID, "state"),
	}
	archiveRoot := filepath.Join(backupRootDir(root), "replace-archives", archiveID)
	backupFixtureJSON(t, filepath.Join(archiveRoot, "archive.json"), archive)
	backupFixtureJSON(t, filepath.Join(archiveRoot, "state", "profiles.json"), profileRegistry{Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{}})
	backupFixtureJSON(t, filepath.Join(archiveRoot, "state", "sessions.json"), []session{})
	backupFixtureJSON(t, filepath.Join(archiveRoot, "state", "backup", "backup.json"), cfg)
	backupFixtureWrite(t, filepath.Join(archiveRoot, "state", "shortcuts.json"), "previous shortcuts")
	job.Result.OldStateArchive = archiveRoot
	if err := saveBackupReplaceFixture(root, job); err != nil {
		t.Fatal(err)
	}
	loaded, err := latestBackupReplaceJob(context.Background(), root)
	if err != nil || loaded == nil || loaded.Status != backupReplaceJobSucceeded || loaded.Result == nil || loaded.Result.OldStateArchive != archiveRoot {
		t.Fatalf("replacement result was not available for reconnect: %+v, %v", loaded, err)
	}
	preview, err := (harborService{}).RestoreReplacementArchive(context.Background(), job.Request.JobID, "", request.TargetWorkspaceID, nil, false, false)
	if err != nil || preview.SnapshotID != request.SnapshotID {
		t.Fatalf("replacement archive rollback preview failed: %+v, %v", preview, err)
	}
	project, err := os.MkdirTemp(base, "project-")
	if err != nil {
		t.Fatal(err)
	}
	projectFile := filepath.Join(project, "README")
	backupFixtureWrite(t, projectFile, "current file")
	if err := os.Chmod(projectFile, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := (harborService{}).RestoreReplacementArchive(context.Background(), job.Request.JobID, "", request.TargetWorkspaceID, nil, false, false); err != nil {
		t.Fatal(err)
	}
	archive.ProjectFiles = []restoreReplaceProjectFile{{Directory: project, Path: "README", HadOld: true, ArchivePath: filepath.Join("projects", "0", "README")}}
	backupFixtureWrite(t, filepath.Join(archiveRoot, archive.ProjectFiles[0].ArchivePath), "prior file")
	archive.ProjectFiles[0].Mode = 0644
	if err := os.Chmod(filepath.Join(archiveRoot, archive.ProjectFiles[0].ArchivePath), 0644); err != nil {
		t.Fatal(err)
	}
	archive.ProjectDirectoriesToRemove = []string{filepath.Join(project, "new-empty"), filepath.Join(project, "already-gone")}
	if err := os.Mkdir(archive.ProjectDirectoriesToRemove[0], 0700); err != nil {
		t.Fatal(err)
	}
	archive.ProjectDirectoriesToCreate = []string{filepath.Join(project, "old-empty")}
	if err := os.Mkdir(archive.ProjectDirectoriesToCreate[0], 0700); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(archiveRoot, "archive.json"), archive)
	job.Result.OldStateArchive = archiveRoot
	if err := saveBackupReplaceFixture(root, job); err != nil {
		t.Fatal(err)
	}
	plan, err := (harborService{}).RestoreReplacementArchive(context.Background(), job.Request.JobID, "", request.TargetWorkspaceID, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Projects) != 1 || plan.Projects[0].FileCount != 1 || plan.Projects[0].TargetPath != project {
		t.Fatalf("archive rollback preview omitted project impact: %+v", plan.Projects)
	}
	if got := backupFixtureMustRead(t, filepath.Join(project, "README")); got != "current file" {
		t.Fatalf("rollback preview changed project files: %q", got)
	}
	oldSessionsHook, oldStopHook := restoreStopSessionsHook, restoreStopReviewedHook
	t.Cleanup(func() { restoreStopSessionsHook, restoreStopReviewedHook = oldSessionsHook, oldStopHook })
	assertCurrentProject := func() {
		t.Helper()
		if got := backupFixtureMustRead(t, projectFile); got != "current file" {
			t.Fatalf("failed rollback changed the active project: %q", got)
		}
		info, err := os.Stat(projectFile)
		if err != nil || info.Mode().Perm() != 0755 {
			t.Fatalf("failed rollback changed project permissions: %v, %v", info, err)
		}
		if got := backupFixtureMustRead(t, filepath.Join(archiveRoot, archive.ProjectFiles[0].ArchivePath)); got != "prior file" {
			t.Fatalf("failed rollback changed its source archive: %q", got)
		}
		archives, err := os.ReadDir(filepath.Join(backupRootDir(root), "replace-archives"))
		if err != nil || len(archives) != 1 || archives[0].Name() != filepath.Base(archiveRoot) {
			t.Fatalf("failed rollback left an orphan project archive: %v, %v", archives, err)
		}
	}
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		return []restoreStopSession{{ID: strings.Repeat("2", 32)}}, nil
	}
	restoreStopReviewedHook = func(h harborService, ctx context.Context, _ string, _ []string, _ bool) error {
		t.Fatal("rollback stopped sessions after the reviewed stop list changed")
		return nil
	}
	if _, err := (harborService{}).RestoreReplacementArchive(context.Background(), job.Request.JobID,
		strings.Repeat("7", 32), request.TargetWorkspaceID, []string{}, false, true); err == nil {
		t.Fatal("rollback accepted a changed stop list")
	}
	assertCurrentProject()
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		return []restoreStopSession{}, nil
	}
	restoreStopReviewedHook = func(h harborService, ctx context.Context, _ string, _ []string, _ bool) error {
		return errors.New("injected stop failure")
	}
	if _, err := (harborService{}).RestoreReplacementArchive(context.Background(), job.Request.JobID,
		strings.Repeat("7", 32), request.TargetWorkspaceID, []string{}, false, true); err == nil || !strings.Contains(err.Error(), "injected stop failure") {
		t.Fatalf("expected stop failure, got %v", err)
	}
	assertCurrentProject()
	restoreStopReviewedHook = func(h harborService, ctx context.Context, _ string, _ []string, _ bool) error {
		assertCurrentProject()
		return nil
	}
	oldRename := restoreReplaceRename
	t.Cleanup(func() { restoreReplaceRename = oldRename })
	failedRename := false
	restoreReplaceRename = func(from, to string) error {
		if !failedRename {
			failedRename = true
			return errors.New("injected rollback switch interruption")
		}
		return os.Rename(from, to)
	}
	if _, err := (harborService{}).RestoreReplacementArchive(context.Background(), job.Request.JobID,
		strings.Repeat("7", 32), request.TargetWorkspaceID, []string{}, false, true); err == nil || !strings.Contains(err.Error(), "injected rollback switch interruption") {
		t.Fatalf("expected interrupted rollback switch, got %v", err)
	}
	assertCurrentProject()
	if _, err := os.Stat(backupRestoreStageDir(root)); !os.IsNotExist(err) {
		t.Fatalf("interrupted rollback left staging after recovery: %v", err)
	}
	restoreReplaceRename = oldRename
	result, err := (harborService{}).RestoreReplacementArchive(context.Background(), job.Request.JobID, strings.Repeat("7", 32), request.TargetWorkspaceID, []string{}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := backupFixtureMustRead(t, filepath.Join(project, "README")); got != "prior file" {
		t.Fatalf("replacement rollback did not restore archived project: %q", got)
	}
	if info, err := os.Stat(projectFile); err != nil || info.Mode().Perm() != 0644 {
		t.Fatalf("replacement rollback did not restore project permissions: %v, %v", info, err)
	}
	if _, err := os.Stat(archive.ProjectDirectoriesToRemove[0]); !os.IsNotExist(err) {
		t.Fatalf("rollback left newly created project directory: %v", err)
	}
	if _, err := os.Stat(archive.ProjectDirectoriesToCreate[0]); err != nil {
		t.Fatalf("rollback did not recreate previous empty directory: %v", err)
	}
	inverse, err := readReplaceArchive(root, result.OldStateArchive)
	if err != nil || len(inverse.ProjectDirectoriesToCreate) != 1 || inverse.ProjectDirectoriesToCreate[0] != archive.ProjectDirectoriesToRemove[0] ||
		len(inverse.ProjectDirectoriesToRemove) != 0 {
		t.Fatalf("rollback recorded duplicate or untouched directories: %+v / %v", inverse, err)
	}
}

func TestBackupReplaceArchiveRetention(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, replaceArchivesRel)
	created := time.Now().UTC()
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	put := func(n int, when time.Time) string {
		path := filepath.Join(dir, id(n))
		archive := restoreReplaceArchive{
			restoreReplaceMetadata: restoreReplaceMetadata{Version: restoreReplaceJournalVersion, SnapshotID: restoreFixtureSnapshot,
				JobID: id(100 + n), SourceWorkspaceID: id(200), CreatedAt: when,
				Paths: []restoreReplaceJournalEntry{{Path: "profiles.json", HadOld: true}}},
			WorkspaceID: restoreFixtureWorkspace, StateDirectory: filepath.Join(replaceArchivesRel, id(n), "state"),
		}
		backupFixtureJSON(t, filepath.Join(path, "archive.json"), archive)
		backupFixtureWrite(t, filepath.Join(path, "state", "profiles.json"), "fixture")
		return path
	}
	for n := 1; n <= 7; n++ {
		put(n, created.Add(-time.Hour))
	}
	for n := 8; n <= 11; n++ {
		put(n, created) // IDs 9, 10 and 11 win the timestamp tie.
	}
	backupFixtureWrite(t, filepath.Join(dir, id(12), "archive.json"), "invalid metadata")
	backupFixtureWrite(t, filepath.Join(dir, "foreign", "state"), "invalid ID")
	linkTarget := filepath.Join(base, "external")
	backupFixtureWrite(t, filepath.Join(linkTarget, "keep"), "external")
	if err := os.Symlink(linkTarget, filepath.Join(dir, id(13))); err != nil {
		t.Fatal(err)
	}
	job := func(n int, status string, archive int, input string) {
		if err := saveBackupReplaceFixture(root, backupReplaceJob{
			Request: backupReplaceRequest{JobID: id(100 + n), SnapshotID: restoreFixtureSnapshot,
				TargetWorkspaceID: restoreFixtureWorkspace, RollbackArchiveJobID: input},
			Status: status, Result: &restoreResult{OldStateArchive: filepath.Join(dir, id(archive))},
		}); err != nil {
			t.Fatal(err)
		}
	}
	job(1, backupReplaceJobSucceeded, 1, "")
	job(2, backupReplaceJobRunning, 3, id(101)) // Protect input 1, job-owned output 2 and explicit output 3.
	journal := restoreReplaceJournal{
		restoreReplaceMetadata: restoreReplaceMetadata{Version: restoreReplaceJournalVersion, SnapshotID: restoreFixtureSnapshot,
			SourceWorkspaceID: id(200), Paths: []restoreReplaceJournalEntry{{Path: "profiles.json"}}},
		Phase: "switching", TargetWorkspaceID: restoreFixtureWorkspace, ArchiveRel: filepath.Join(replaceArchivesRel, id(4)),
	}
	journalPath := restoreReplaceJournalFile(backupRestoreStageDir(root))
	backupFixtureWrite(t, journalPath, "unreadable journal")
	published := filepath.Join(dir, id(5))
	if err := pruneReplaceArchives(root, published); err == nil {
		t.Fatal("pruning proceeded without verifying stage references")
	}
	if _, err := os.Stat(filepath.Join(dir, id(8))); err != nil {
		t.Fatalf("archive removed despite unknown stage reference: %v", err)
	}
	backupFixtureJSON(t, journalPath, journal)
	if err := pruneReplaceArchives(root, published); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2, 3, 4, 5, 9, 10, 11, 12, 13} {
		if _, err := os.Lstat(filepath.Join(dir, id(n))); err != nil {
			t.Errorf("archive %d should have been retained: %v", n, err)
		}
	}
	for _, n := range []int{6, 7, 8} {
		if _, err := os.Lstat(filepath.Join(dir, id(n))); !os.IsNotExist(err) {
			t.Errorf("archive %d should have been pruned: %v", n, err)
		}
	}
	if got := backupFixtureMustRead(t, filepath.Join(linkTarget, "keep")); got != "external" {
		t.Errorf("symlink target changed: %q", got)
	}
}

func TestBackupReplaceArchiveRetentionExpiredJob(t *testing.T) {
	_, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	startWorkspaceRestoreTestAPI(t, root, harborService{})
	jobID, archiveID := strings.Repeat("b", 32), strings.Repeat("c", 32)
	path := filepath.Join(root, replaceArchivesRel, archiveID)
	job := backupReplaceJob{Request: backupReplaceRequest{JobID: jobID, SnapshotID: restoreFixtureSnapshot,
		TargetWorkspaceID: restoreFixtureWorkspace}, Status: backupReplaceJobSucceeded,
		Result: &restoreResult{OldStateArchive: path, ManualSteps: []string{"Keep this step"}}, StartedAt: time.Now().UTC()}
	if err := saveBackupReplaceFixture(root, job); err != nil {
		t.Fatal(err)
	}
	for _, missing := range []string{"archive directory", "archive.json", "state directory"} {
		t.Run(missing, func(t *testing.T) {
			switch missing {
			case "archive.json":
				backupFixtureWrite(t, filepath.Join(path, "state", "profiles.json"), "fixture")
			case "state directory":
				if err := os.RemoveAll(filepath.Join(path, "state")); err != nil {
					t.Fatal(err)
				}
				backupFixtureJSON(t, filepath.Join(path, "archive.json"), restoreReplaceArchive{
					restoreReplaceMetadata: restoreReplaceMetadata{Version: restoreReplaceJournalVersion, SnapshotID: restoreFixtureSnapshot,
						JobID: jobID, SourceWorkspaceID: archiveID, CreatedAt: time.Now().UTC(),
						Paths: []restoreReplaceJournalEntry{{Path: "profiles.json", HadOld: true}}},
					WorkspaceID: restoreFixtureWorkspace, StateDirectory: filepath.Join(replaceArchivesRel, archiveID, "state"),
				})
			}
			status, err := (harborBackupUIController{}).ReplaceJob(context.Background(), jobID)
			if err != nil || status.Status != backupReplaceJobSucceeded || status.Result.OldStateArchive != "" {
				t.Fatalf("job status returned a missing archive: %+v / %v", status, err)
			}
			latest, err := latestBackupReplaceJob(context.Background(), root)
			if err != nil || latest == nil || latest.Result.OldStateArchive != "" {
				t.Fatalf("overview returned a missing archive: %+v / %v", latest, err)
			}
			if notice, _ := replacementNotice(status); strings.Contains(notice, "replace-rollback") || !strings.Contains(notice, "Review 1") {
				t.Errorf("replacement notice retained an invalid action or lost manual steps: %q", notice)
			}
			saved, err := readBackupReplaceJob(root, jobID)
			if err != nil || saved.Result.OldStateArchive != path || saved.Status != job.Status || len(saved.Result.ManualSteps) != 1 {
				t.Fatalf("saved job changed: %+v / %v", saved, err)
			}
			if err := backupCommand([]string{"replace-rollback", "--job-id", jobID}); err == nil ||
				!strings.Contains(err.Error(), "expired under the retention policy, was removed, or is incomplete") {
				t.Fatalf("CLI omitted the expired archive explanation: %v", err)
			}
		})
	}
}

// Seed owned operation records for archive and retention tests that exercise
// the filesystem without launching a worker.
func saveBackupReplaceFixture(root string, view backupReplaceJob) error {
	request := view.Request
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		job, err := queryFreshRestoreJob(tx, request.JobID)
		if errors.Is(err, sql.ErrNoRows) {
			if request.Repository == "" {
				request.Repository = filepath.Join(filepath.Dir(root), "repo")
			}
			job = freshRestoreJob{
				freshRestoreJobStatus: freshRestoreJobStatus{
					JobID: request.JobID, Phase: freshRestoreChecking, TargetWorkspaceID: request.TargetWorkspaceID,
					Attempt: 1, StartedAt: view.StartedAt,
				},
				Request: freshRestoreRequest{
					Mode: restoreReplace, OperationID: request.JobID, Replacement: &request,
					SnapshotID: request.SnapshotID, ExpectedWorkspaceID: &request.TargetWorkspaceID,
					Repository: request.Repository,
				},
			}
			err = insertFreshRestoreJob(tx, job)
		}
		if err != nil {
			return err
		}
		job.Error, job.FinishedAt = view.Error, view.FinishedAt
		switch view.Status {
		case backupReplaceJobSucceeded:
			job.Phase = freshRestoreCommitted
		case backupReplaceJobFailed:
			job.Phase = freshRestoreFailed
		default:
			job.Phase = freshRestoreChecking
		}
		if view.Result != nil {
			result := *view.Result
			result.Mode, result.Repository = restoreReplace, job.Request.Repository
			result.SnapshotID, result.TargetWorkspaceID = job.Request.SnapshotID, job.TargetWorkspaceID
			job.Result = &result
		}
		return updateFreshRestoreJob(tx, job)
	})
}
