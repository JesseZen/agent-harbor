package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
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

type rollbackResumeTestService struct {
	harborService
	expected freshRestoreJob
	received chan bool
}

func (s rollbackResumeTestService) StartFreshRestore(req freshRestoreRequest) (freshRestoreJobStatus, error) {
	if err := matchFreshRestoreRequest(s.expected.Request, req); err != nil {
		return freshRestoreJobStatus{}, err
	}
	s.received <- string(req.PasswordFromStdin) == "fixture-password" &&
		req.s3Environment["AWS_ACCESS_KEY_ID"] == "fixture-key" &&
		req.s3Environment["AWS_SECRET_ACCESS_KEY"] == "fixture-secret"
	job := s.expected
	job.Phase, job.Attempt = freshRestoreChecking, 2
	return job.status(), nil
}

func TestWorkspaceRollbackLatestAndResumeOverSocket(t *testing.T) {
	root, oldRollback := workspaceRollbackJobFixture(t, freshRestoreInterrupted)
	firstID := strings.Repeat("a", 32)
	first := freshRestoreJob{
		freshRestoreJobStatus: freshRestoreJobStatus{
			JobID: firstID, Phase: freshRestoreCommitted,
			Result: &restoreResult{SnapshotID: restoreFixtureSnapshot},
		},
		Request: freshRestoreRequest{OperationID: firstID, SnapshotID: restoreFixtureSnapshot},
	}
	job := oldRollback
	job.JobID = strings.Repeat("c", 32)
	job.Request.OperationID = job.JobID
	job.Request.StopRunning = true
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		pending := first
		pending.Phase, pending.Result = freshRestoreSwitching, nil
		if err := insertFreshRestoreJob(tx, pending); err != nil {
			return err
		}
		if err := saveFirstRun(tx, firstRunRecord{State: firstRunRestored, JobID: firstID}); err != nil {
			return err
		}
		if err := updateFreshRestoreJob(tx, first); err != nil {
			return err
		}
		return insertFreshRestoreJob(tx, job)
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	svc := rollbackResumeTestService{expected: job, received: make(chan bool, 1)}
	socket := startWorkspaceRestoreTestAPI(t, root, svc)
	ctx := context.Background()
	for _, tc := range []struct{ query, id, mode string }{
		{"", firstID, restoreCrossHost},
		{latestWorkspaceRestoreQuery, job.JobID, restoreRollback},
		{oldRollback.JobID, oldRollback.JobID, restoreRollback},
	} {
		got, err := callWorkspaceRestore(ctx, socket, tc.query, nil)
		if err != nil || got.JobID != tc.id || got.Mode != tc.mode ||
			got.AwaitingCredentials != (tc.mode == restoreRollback) {
			t.Fatalf("status query %q: %+v / %v", tc.query, got, err)
		}
	}
	var out bytes.Buffer
	if err := workspaceCommand([]string{"restore-status"}, &out); err != nil {
		t.Fatal(err)
	}
	var latest freshRestoreJobStatus
	if err := json.Unmarshal(out.Bytes(), &latest); err != nil || latest.JobID != job.JobID || latest.Mode != restoreRollback {
		t.Fatalf("CLI did not discover the latest rollback: %+v / %v", latest, err)
	}
	controller := harborBackupUIController{}
	if _, err := controller.ResumeRollback(ctx, job.JobID, nil); err == nil {
		t.Fatal("resume accepted missing password")
	}
	got, err := controller.ResumeRollback(ctx, job.JobID, []byte("fixture-password"))
	if err != nil || got.JobID != job.JobID || got.Attempt != 2 || got.AwaitingCredentials {
		t.Fatalf("did not resume the reviewed rollback: %+v / %v", got, err)
	}
	select {
	case ok := <-svc.received:
		if !ok {
			t.Fatal("socket submission did not deliver caller credentials")
		}
	default:
		t.Fatal("resume did not submit over the workspace socket")
	}
	stored, err := findFreshRestoreJob(root, job.JobID)
	if err != nil || len(stored.Request.PasswordFromStdin) != 0 || stored.Request.s3Environment != nil {
		t.Fatal("saved operation had temporary credentials")
	}
	if got.Request == nil || len(got.Request.PasswordFromStdin) != 0 || got.Request.s3Environment != nil {
		t.Fatal("operation status exposed temporary credentials")
	}
}
