package main

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceStopBackupAdmissionAndDeadline(t *testing.T) {
	_, root, cfg := backupTestWorkspaceSetup(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	repo, err := scopedS3Repository("s3:https://localhost/fixture/checkpoints", backupTestWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Repository = repo
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkspaceState(root, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AWS_DEFAULT_REGION": "us-east-1", "AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "test"}
	queue := &workspaceBackupQueue{environment: make(map[string]map[string]string)}
	submitStop := func(id string, deadline time.Time) workspaceBackupJob {
		t.Helper()
		job, err := queue.submit(root, workspaceBackupSubmission{
			workspaceBackupRequest: workspaceBackupRequest{
				OperationID: id, Trigger: backupTriggerStop, Repository: repo, StopDeadlineMS: deadline.UnixMilli(),
			},
			Environment: env,
		})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	unlock, err := acquireBackupLock(root, false)
	if err != nil {
		t.Fatal(err)
	}
	busyID := strings.Repeat("1", 32)
	var busy workspaceBackupJob
	func() {
		defer unlock()
		busy = submitStop(busyID, time.Now().Add(stopBackupBudget))
	}()
	if busy.Phase != "completed" || busy.Result == nil || busy.Result.SkipReason != "busy" {
		t.Fatalf("stop waited behind locked repository: %+v", busy)
	}
	expired := submitStop(strings.Repeat("2", 32), time.Now().Add(-time.Second))
	if expired.Phase != "completed" || expired.Result == nil || expired.Result.SkipReason != "deadline_exceeded" {
		t.Fatalf("expired stop was accepted for execution: %+v", expired)
	}

	// A manual job waiting for credentials does not occupy the executor.
	manualID := strings.Repeat("3", 32)
	if _, err := queue.submit(root, workspaceBackupSubmission{
		workspaceBackupRequest: workspaceBackupRequest{OperationID: manualID}, Environment: env,
	}); err != nil {
		t.Fatal(err)
	}
	stop := submitStop(strings.Repeat("4", 32), time.Now().Add(stopBackupBudget))
	if stop.Phase != "queued" {
		t.Fatalf("unready manual job blocked a stop backup: %+v", stop)
	}
	queue.environment[stop.OperationID] = env
	following := submitStop(strings.Repeat("5", 32), time.Now().Add(stopBackupBudget))
	if following.Phase != "completed" || following.Result == nil || following.Result.SkipReason != "busy" {
		t.Fatalf("stop queued behind an accepted backup: %+v", following)
	}
	claimed, _, err := queue.next(root)
	if err != nil || claimed.OperationID != stop.OperationID {
		t.Fatalf("expected the first stop operation: %+v / %v", claimed, err)
	}
	// Advance the stored deadline in the fixture without waiting 30 seconds.
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE backup_jobs SET request = CAST(json_set(CAST(request AS TEXT), '$.stop_deadline_ms', ?) AS BLOB)
			WHERE id = ?`, time.Now().Add(-time.Second).UnixMilli(), stop.OperationID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveWorkspaceBackupCandidate(root, stop.OperationID, backupRunResult{SnapshotID: restoreFixtureSnapshot}); err == nil {
		t.Fatal("an expired stop granted a new publication")
	}
	restarted := &workspaceBackupQueue{environment: make(map[string]map[string]string)}
	claimed, credentials, err := restarted.next(root)
	if err != nil || claimed.OperationID != stop.OperationID || len(credentials) != 0 {
		t.Fatalf("restart could not settle expired work without caller credentials: %+v / %v", claimed, err)
	}
	if err := runWorkspaceBackup(t.Context(), root, claimed, credentials); err != nil {
		t.Fatal(err)
	}
	settled, err := readWorkspaceBackupJob(root, claimed.OperationID)
	if err != nil || settled.Result == nil || settled.Result.SkipReason != "deadline_exceeded" {
		t.Fatalf("restart ran a stale stop: %+v / %v", settled, err)
	}
	if _, _, err := restarted.next(root); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a manual job bypassed its credential requirement: %v", err)
	}
	waiting := submitStop(strings.Repeat("6", 32), time.Now().Add(2*time.Second))
	startWorkspaceRestoreTestService(t, root)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		job, err := readWorkspaceBackupJob(root, waiting.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Result != nil && job.Phase == "completed" && job.Result.SkipReason == "deadline_exceeded" {
			return
		}
	}
	t.Fatal("service restart never settled the stop deadline without a client waking it")
}

func TestWorkspacePreUpdateBackupBindsPolicyAndRepository(t *testing.T) {
	_, root, cfg := backupTestWorkspaceSetup(t)
	repo, err := scopedS3Repository("s3:https://localhost/fixture/checkpoints", backupTestWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Repository = repo
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkspaceState(root, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AWS_DEFAULT_REGION": "us-east-1", "AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "test"}
	q := &workspaceBackupQueue{environment: make(map[string]map[string]string)}
	for _, change := range []string{"auto-backup policy disabled", "repository changed"} {
		t.Run(change, func(t *testing.T) {
			original := cfg
			t.Cleanup(func() {
				if err := writeBackupConfig(root, original); err != nil {
					t.Error(err)
				}
			})
			id, err := opaqueProfileID()
			if err != nil {
				t.Fatal(err)
			}
			request := workspaceBackupRequest{OperationID: id, Trigger: backupTriggerPreUpdate, Repository: repo}
			submission := workspaceBackupSubmission{workspaceBackupRequest: request, Environment: env}
			if _, err := q.submit(root, submission); err != nil {
				t.Fatal(err)
			}
			submission.Trigger = ""
			submission.Repository = ""
			if _, err := q.submit(root, submission); err == nil {
				t.Fatal("allowed duplicate operation ID to change its trigger")
			}
			changed := original
			if change == "repository changed" {
				changed.Repository, err = scopedS3Repository("s3:https://localhost/fixture/other", backupTestWorkspace)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				changed.AutoPreUpdate = false
			}
			if err := writeBackupConfig(root, changed); err != nil {
				t.Fatal(err)
			}
			q.environment[id] = env
			job, env, err := q.next(root)
			if err != nil || job.OperationID != id {
				t.Fatalf("pre-update job not selected: %+v / %v", job, err)
			}
			if err := runWorkspaceBackup(t.Context(), root, job, env); err != nil {
				t.Fatal(err)
			}
			final, err := readWorkspaceBackupJob(root, id)
			if err != nil || final.Phase != "failed" || final.Result == nil || final.Result.SnapshotID != "" {
				t.Fatalf("update barrier accepted a job after %s: %+v / %v", change, final, err)
			}
		})
	}
}

func TestWorkspaceBackupRequestAuthorityMatrix(t *testing.T) {
	now := time.Now()
	deadlines := []struct {
		ms        int64
		validStop bool
	}{
		{0, false},
		{-1, false},
		{now.Add(-time.Second).UnixMilli(), true},
		{now.Add(time.Second).UnixMilli(), true},
		{now.Add(time.Minute).UnixMilli(), false},
	}
	for _, trigger := range []string{"", backupTriggerStop, backupTriggerPreUpdate, backupTriggerSchedule, backupTriggerPreRollback} {
		for _, repository := range []string{"", "s3:https://localhost/fixture/checkpoints"} {
			for _, deadline := range deadlines {
				for mask := range 16 {
					request := workspaceBackupRequest{
						Trigger: trigger, Repository: repository, StopDeadlineMS: deadline.ms,
						AllowNewWriter: mask&1 != 0, Prune: mask&2 != 0,
					}
					if mask&4 != 0 {
						request.Tags = []string{"fixture"}
					}
					if mask&8 != 0 {
						request.WriterReview = &backupWriterReview{}
					}
					// Lifecycle callers cannot claim writes, change retention,
					// or submit an internal schedule or pre-rollback trigger.
					want := trigger == "" && repository == "" && deadline.ms == 0
					if repository != "" && mask == 0 {
						want = trigger == backupTriggerStop && deadline.validStop ||
							trigger == backupTriggerPreUpdate && deadline.ms == 0
					}
					if err := validateLifecycleBackupRequest(request); (err == nil) != want {
						t.Fatalf("trigger=%q repository=%q deadline=%d options=%04b: error=%v, want accepted=%v",
							trigger, repository, deadline.ms, mask, err, want)
					}
				}
			}
		}
	}
}
