package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func workspaceRollbackJobFixture(t *testing.T, phase string) (string, freshRestoreJob) {
	t.Helper()
	_, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	repo, err := scopedS3Repository("s3:https://localhost/bucket/checkpoints", restoreFixtureWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("b", 32)
	workspace := restoreFixtureWorkspace
	job := freshRestoreJob{
		freshRestoreJobStatus: freshRestoreJobStatus{JobID: id, Phase: phase, TargetWorkspaceID: workspace, Attempt: 1},
		Request: freshRestoreRequest{
			Mode: restoreRollback, OperationID: id, SnapshotID: restoreFixtureSnapshot, Repository: repo,
			ExpectedWorkspaceID: &workspace, ExpectedProjectTargets: []restoreProjectPlan{},
		},
		needsCallerS3Environment: true,
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error { return insertFreshRestoreJob(tx, job) }); err != nil {
		t.Fatal(err)
	}
	return root, job
}

func TestWorkspaceRollbackReconcilesCommittedReceipt(t *testing.T) {
	root, job := workspaceRollbackJobFixture(t, freshRestoreSwitching)
	for _, corruptReceipt := range []bool{true, false} {
		t.Run(map[bool]string{true: "wrong-snapshot", false: "correct-snapshot"}[corruptReceipt], func(t *testing.T) {
			stage := rollbackStageDir(root)
			result := restoreResult{
				Mode: restoreRollback, SnapshotID: job.Request.SnapshotID, Repository: job.Request.Repository,
				SourceWorkspaceID: job.TargetWorkspaceID, TargetWorkspaceID: job.TargetWorkspaceID,
				PreRollbackSnapshot: restoreFixturePreSnapshot, WriteAuthorized: true,
			}
			if corruptReceipt {
				result.SnapshotID = restoreFixturePreSnapshot
			}
			journal := restoreReplaceJournal{
				restoreReplaceMetadata: restoreReplaceMetadata{
					Version: restoreReplaceJournalVersion, JobID: job.JobID, SnapshotID: result.SnapshotID,
					SourceWorkspaceID: job.TargetWorkspaceID, Paths: []restoreReplaceJournalEntry{{Path: "profiles.json", HadOld: true}},
				},
				Phase: "committed", TargetWorkspaceID: job.TargetWorkspaceID, Rollback: true, RollbackResult: &result,
			}
			backupFixtureJSON(t, restoreReplaceJournalFile(stage), journal)
			status, err := (harborService{}).FreshRestoreOperationStatus(job.JobID)
			if corruptReceipt {
				if err == nil || !strings.Contains(err.Error(), "does not match the submitted operation") {
					t.Fatalf("accepted a mismatched committed journal: %+v / %v", status, err)
				}
				if _, err := os.Stat(restoreReplaceJournalFile(stage)); err != nil {
					t.Fatalf("lost a journal before accepting its receipt: %v", err)
				}
				return
			}
			if err != nil || status.Phase != freshRestoreCommitted || status.Attempt != 1 || status.Result == nil ||
				status.Result.PreRollbackSnapshot != restoreFixturePreSnapshot || status.Result.SnapshotID != job.Request.SnapshotID {
				t.Fatalf("committed journal was not acknowledged exactly once: %+v / %v", status, err)
			}
			if _, err := os.Stat(stage); !os.IsNotExist(err) {
				t.Fatalf("committed staging remained after publication: %v", err)
			}
			replayed, err := (harborService{}).StartFreshRestore(job.Request)
			if err != nil || replayed.JobID != job.JobID || replayed.Phase != freshRestoreCommitted {
				t.Fatalf("completed rollback would run again: %+v / %v", replayed, err)
			}
		})
	}
	if first, err := readFirstRun(root); err != nil || first.JobID != "" {
		t.Fatalf("rollback changed first-run state: %+v / %v", first, err)
	}
}

func TestWorkspaceRollbackReconcilesInterruptedJobWithCredentials(t *testing.T) {
	root, job := workspaceRollbackJobFixture(t, freshRestoreExtracting)
	backupFixtureWrite(t, filepath.Join(rollbackStageDir(root), "extract-incomplete", "partial"), "bytes")
	status, err := (harborService{}).FreshRestoreOperationStatus(job.JobID)
	if err != nil || status.Phase != freshRestoreInterrupted || !status.AwaitingCredentials || status.Attempt != 1 {
		t.Fatalf("interrupted rollback did not wait for its original caller credentials: %+v / %v", status, err)
	}
	if _, err := os.Stat(rollbackStageDir(root)); !os.IsNotExist(err) {
		t.Fatalf("interrupted extraction staging was not retired: %v", err)
	}
	job.Request.OverwriteProjects = true
	if _, err := (harborService{}).StartFreshRestore(job.Request); err == nil || !strings.Contains(err.Error(), "already belongs to a different request") {
		t.Fatalf("accepted different project overwrite permissions for the same operation ID: %v", err)
	}
	if err := advanceFreshRestoreJob(root, job.JobID, freshRestoreSwitching); err == nil {
		t.Fatal("interrupted job advanced before a worker resumed it")
	}
	other := strings.Repeat("e", 32)
	if _, err := (harborService{}).FreshRestoreOperationStatus(other); !errors.Is(err, errRestoreOperationNotFound) {
		t.Fatalf("returned a job for a different operation ID: %v", err)
	}
}

func TestWorkspaceRollbackKeepsCommittedJournalWithoutReceipt(t *testing.T) {
	root, job := workspaceRollbackJobFixture(t, freshRestoreExtracting)
	stage := rollbackStageDir(root)
	result := restoreResult{
		Mode: restoreRollback, SnapshotID: job.Request.SnapshotID, Repository: job.Request.Repository,
		SourceWorkspaceID: job.TargetWorkspaceID, TargetWorkspaceID: job.TargetWorkspaceID,
	}
	journal := restoreReplaceJournal{
		restoreReplaceMetadata: restoreReplaceMetadata{
			Version: restoreReplaceJournalVersion, JobID: job.JobID, SnapshotID: result.SnapshotID,
			SourceWorkspaceID: job.TargetWorkspaceID, Paths: []restoreReplaceJournalEntry{{Path: "profiles.json"}},
		},
		Phase: "committed", TargetWorkspaceID: job.TargetWorkspaceID, Rollback: true, RollbackResult: &result,
	}
	backupFixtureJSON(t, restoreReplaceJournalFile(stage), journal)
	if err := recoverRollbackStageIfPresent(context.Background(), root); err == nil ||
		!strings.Contains(err.Error(), "before switching workspace state") {
		t.Fatalf("published a receipt before SQLite entered switching: %v", err)
	}
	if _, err := os.Stat(restoreReplaceJournalFile(stage)); err != nil {
		t.Fatalf("unpublished committed journal was retired: %v", err)
	}
}

func TestWorkspaceRollbackKeepsSettingsReview(t *testing.T) {
	base, root, home := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{
		Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{},
	})
	cfg := defaultBackupConfig()
	cfg.Repository = filepath.Join(base, "repo")
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(home, "project")
	manifest := backupFixtureManifest(root)
	manifest.Projects = []backupProjectManifest{{ID: "project", OriginalPath: project, FileCount: 1}}
	backupFixtureHooks(t, manifest, nil)
	controller := harborBackupUIController{}
	review, err := controller.PreviewRestore(context.Background(), restoreFixtureSnapshot, true)
	if err != nil || review.Repository != cfg.Repository || len(review.Projects) != 1 || !review.Projects[0].WillWrite {
		t.Fatalf("unexpected Settings preview: %+v / %v", review, err)
	}
	created := filepath.Join(project, "created-after-review")
	backupFixtureWrite(t, created, "keep")
	if _, err := controller.ExecuteRollback(context.Background(), review, true, false); err == nil ||
		!strings.Contains(err.Error(), "project restore targets changed after preview") {
		t.Fatalf("Settings accepted a project changed after review: %v", err)
	}
	if got := backupFixtureMustRead(t, created); got != "keep" {
		t.Fatalf("stale review changed user data: %q", got)
	}
}
