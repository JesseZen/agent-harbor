package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
		ExpectedStopSessionIDs: []string{},
	}
	oldLauncher := launchBackupReplaceWorker
	t.Cleanup(func() { launchBackupReplaceWorker = oldLauncher })
	launched := false
	launchBackupReplaceWorker = func(workerRoot, jobID string, _ *os.File) error {
		launched = true
		job, err := readBackupReplaceJob(workerRoot, jobID)
		if err != nil || job.Status != backupReplaceJobRunning || job.Request.SnapshotID != request.SnapshotID || job.Request.TargetWorkspaceID != request.TargetWorkspaceID {
			t.Fatalf("worker started before its request was persisted: %+v, %v", job, err)
		}
		held, err := restoreFileLockHeld(backupReplaceJobLockPath(workerRoot))
		if err != nil || !held {
			t.Fatalf("worker lease was not acquired before launch: %t, %v", held, err)
		}
		if _, err := startBackupReplaceJob(request); err == nil || !strings.Contains(err.Error(), "already running") {
			t.Fatalf("overlapping replacement was accepted: %v", err)
		}
		return nil
	}
	job, err := startBackupReplaceJob(request)
	if err != nil || !launched || job.Status != backupReplaceJobRunning || job.Request.JobID == "" {
		t.Fatalf("replacement job did not launch with a durable ID: %+v, launched=%t, err=%v", job, launched, err)
	}
	settled, err := (harborBackupUIController{}).ReplaceJob(nil, job.Request.JobID)
	if err != nil || settled.Status != backupReplaceJobRecovered || !strings.Contains(settled.Error, "previous state remains active") {
		t.Fatalf("worker exit without a terminal write remained stuck as running: %+v, %v", settled, err)
	}
	finished := time.Now().UTC()
	job.Status, job.FinishedAt = backupReplaceJobSucceeded, &finished
	job.Result = &restoreResult{Mode: restoreReplace, SnapshotID: request.SnapshotID,
		TargetWorkspaceID: request.TargetWorkspaceID, OldStateArchive: base + "/old-state"}
	if err := writeBackupReplaceJob(root, job); err != nil {
		t.Fatal(err)
	}
	loaded, err := latestBackupReplaceJob(root)
	if err != nil || loaded == nil || loaded.Status != backupReplaceJobSucceeded || loaded.Result == nil || loaded.Result.OldStateArchive != job.Result.OldStateArchive {
		t.Fatalf("replacement result was not available for reconnect: %+v, %v", loaded, err)
	}
	archiveID := strings.Repeat("8", 32)
	archive := restoreReplaceArchive{Version: restoreReplaceJournalVersion, SnapshotID: request.SnapshotID, JobID: job.Request.JobID,
		SourceWorkspaceID: "cccccccccccccccccccccccccccccccc", WorkspaceID: request.TargetWorkspaceID,
		CreatedAt: time.Now().UTC(), StateDirectory: filepath.Join("backup", "replace-archives", archiveID, "state"),
		Paths: []restoreReplaceJournalEntry{{Path: "profiles.json", HadOld: true}, {Path: "sessions.json", HadOld: true},
			{Path: "shortcuts.json", HadOld: true}, {Path: "backup/backup.json", HadOld: true}}}
	archiveRoot := filepath.Join(backupRootDir(root), "replace-archives", archiveID)
	backupFixtureJSON(t, filepath.Join(archiveRoot, "archive.json"), archive)
	backupFixtureJSON(t, filepath.Join(archiveRoot, "state", "profiles.json"), profileRegistry{Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{}})
	backupFixtureJSON(t, filepath.Join(archiveRoot, "state", "sessions.json"), []session{})
	backupFixtureJSON(t, filepath.Join(archiveRoot, "state", "backup", "backup.json"), cfg)
	backupFixtureWrite(t, filepath.Join(archiveRoot, "state", "shortcuts.json"), "previous shortcuts")
	job.Result.OldStateArchive = archiveRoot
	if err := writeBackupReplaceJob(root, job); err != nil {
		t.Fatal(err)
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
	archive.ProjectDirectoriesToRemove = []string{filepath.Join(project, "new-empty")}
	if err := os.Mkdir(archive.ProjectDirectoriesToRemove[0], 0700); err != nil {
		t.Fatal(err)
	}
	archive.ProjectDirectoriesToCreate = []string{filepath.Join(project, "old-empty")}
	if err := os.Mkdir(archive.ProjectDirectoriesToCreate[0], 0700); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(archiveRoot, "archive.json"), archive)
	job.Result.OldStateArchive = archiveRoot
	if err := writeBackupReplaceJob(root, job); err != nil {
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
	var sessionChecks int
	restoreStopSessionsHook = func(h harborService, ctx context.Context, _ string) ([]restoreStopSession, error) {
		sessionChecks++
		if sessionChecks == 1 {
			return []restoreStopSession{}, nil
		}
		return []restoreStopSession{{ID: strings.Repeat("2", 32)}}, nil
	}
	restoreStopReviewedHook = func(h harborService, ctx context.Context, _ string, _ []string) error {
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
	restoreStopReviewedHook = func(h harborService, ctx context.Context, _ string, _ []string) error {
		return errors.New("injected stop failure")
	}
	if _, err := (harborService{}).RestoreReplacementArchive(context.Background(), job.Request.JobID,
		strings.Repeat("7", 32), request.TargetWorkspaceID, []string{}, false, true); err == nil || !strings.Contains(err.Error(), "injected stop failure") {
		t.Fatalf("expected stop failure, got %v", err)
	}
	assertCurrentProject()
	restoreStopReviewedHook = func(h harborService, ctx context.Context, _ string, _ []string) error {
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
	if result.OldStateArchive == "" {
		t.Fatalf("rollback did not retain the replaced workspace state: %+v", result)
	}
}
