package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"
)

func startWorkspaceRollback(root string, req freshRestoreRequest) (freshRestoreJobStatus, error) {
	replay, found, err := replayFreshRestore(root, req)
	if err != nil || found && !replay.pending() {
		return replay, err
	}
	if !validID(req.OperationID) || !validRestoreSnapshotID(req.SnapshotID) ||
		req.ExpectedWorkspaceID == nil || !validID(*req.ExpectedWorkspaceID) || req.ExpectedProjectTargets == nil {
		return freshRestoreJobStatus{}, errors.New("rollback requires an operation ID, full snapshot ID and reviewed workspace and project targets")
	}
	if _, isolated, err := parseWorkspaceS3(req.Repository); err != nil || !isolated {
		return freshRestoreJobStatus{}, errors.Join(errors.New("durable rollback requires an isolated S3 repository"), err)
	}
	if err := validateRestoreOptions(req.options(false)); err != nil {
		return freshRestoreJobStatus{}, err
	}
	if req.PasswordFile == "" && len(req.PasswordFromStdin) == 0 {
		return freshRestoreJobStatus{}, errors.New("rollback requires a repository password")
	}
	return startWorkspaceRestore(root, req)
}

func startWorkspaceRestore(root string, req freshRestoreRequest) (freshRestoreJobStatus, error) {
	lease, err := lockFreshRestoreWorker(root)
	if errors.Is(err, errFreshRestoreBusy) {
		if replay, found, replayErr := replayFreshRestore(root, req); found || replayErr != nil {
			return replay, replayErr
		}
	}
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	defer lease.Close()
	active, err := latestWorkspaceRestore(root, "", true)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if active.JobID != "" {
		active, err = reconcileWorkspaceRestore(root, active.JobID, nil)
		if err != nil {
			return freshRestoreJobStatus{}, err
		}
	}
	input := freshRestoreWorkerInput{Password: req.PasswordFromStdin, S3Environment: req.s3Environment}
	if replay, found, err := replayFreshRestore(root, req); found || err != nil {
		if err == nil && active.JobID == replay.JobID && replay.Phase == freshRestoreInterrupted {
			return restartFreshRestore(root, active, lease, input)
		}
		return replay, err
	}
	registry, err := readRestoreRegistry(root)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if registry.WorkspaceID != *req.ExpectedWorkspaceID {
		return freshRestoreJobStatus{}, errors.New("workspace no longer matches the reviewed restore target")
	}
	if replacement := req.Replacement; replacement != nil && replacement.RollbackArchiveJobID != "" {
		unlock, err := acquireBackupLock(root, false)
		if err != nil {
			return freshRestoreJobStatus{}, err
		}
		defer unlock()
		archive, _, err := replacementArchiveForJob(root, replacement.RollbackArchiveJobID)
		if err != nil {
			return freshRestoreJobStatus{}, err
		}
		if archive.SnapshotID != req.SnapshotID || archive.WorkspaceID != registry.WorkspaceID {
			return freshRestoreJobStatus{}, errors.New("rollback archive does not match the reviewed workspace")
		}
	}
	req.PasswordFromStdin = nil
	req.s3Environment = nil
	job := freshRestoreJob{
		freshRestoreJobStatus: freshRestoreJobStatus{
			JobID: req.OperationID, Phase: freshRestoreChecking, TargetWorkspaceID: registry.WorkspaceID, Attempt: 1,
			StartedAt: time.Now().UTC().Truncate(time.Millisecond),
		},
		Request: req, needsCallerS3Environment: input.S3Environment != nil,
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		if active.Phase == freshRestoreInterrupted {
			active.Phase, active.Error = freshRestoreFailed, "A new workspace restore superseded this operation."
			if err := updateFreshRestoreJob(tx, active); err != nil {
				return err
			}
		}
		return insertFreshRestoreJob(tx, job)
	}); err != nil {
		return freshRestoreJobStatus{}, err
	}
	return launchFreshRestoreAttempt(root, job, lease, input)
}

func latestWorkspaceRestore(root, mode string, pending bool) (freshRestoreJob, error) {
	var job freshRestoreJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var id string
		err := tx.QueryRow(`
			SELECT id FROM restore_jobs WHERE (? = '' OR json_extract(request, '$.mode') = ?)
			AND (NOT ? OR (json_extract(request, '$.mode') IN (?, ?) AND phase NOT IN (?, ?)))
			ORDER BY rowid DESC LIMIT 1
		`, mode, mode, pending, restoreRollback, restoreReplace, freshRestoreCommitted, freshRestoreFailed).Scan(&id)
		if err != nil {
			return err
		}
		job, err = queryFreshRestoreJob(tx, id)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) || os.IsNotExist(err) {
		err = nil
	}
	return job, err
}

func resumeWorkspaceRestore(root, id string, input freshRestoreWorkerInput) (freshRestoreJobStatus, error) {
	job, err := findFreshRestoreJob(root, id)
	if err != nil || !job.pending() {
		return job.status(), err
	}
	lease, err := lockFreshRestoreWorker(root)
	if err != nil {
		return job.status(), err
	}
	defer lease.Close()
	job, err = reconcileWorkspaceRestore(root, id, nil)
	if errors.Is(err, errBackupBusy) {
		return job.status(), errFreshRestoreBusy
	}
	if err != nil {
		return job.status(), err
	}
	return restartFreshRestore(root, job, lease, input)
}

// The caller holds the worker lease. The journal can publish the receipt
// before we decide whether an unfinished operation needs another attempt.
func reconcileWorkspaceRestore(root, id string, cause error) (freshRestoreJob, error) {
	job, err := findFreshRestoreJob(root, id)
	if err != nil {
		return job, err
	}
	recoverStage := recoverRollbackStageIfPresent
	if job.Request.Mode == restoreReplace {
		recoverStage = recoverWorkspaceReplacementStage
	}
	if err := recoverStage(context.Background(), root); err != nil {
		var cleanup restoreCleanupError
		if !errors.As(err, &cleanup) {
			return job, err
		}
	}
	err = writeWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		job, err = queryFreshRestoreJob(tx, id)
		if err == nil && job.recordWorkerExit(cause) {
			err = updateFreshRestoreJob(tx, job)
		}
		return err
	})
	return job, err
}

func publishRollbackRestoreReceipt(root, id string, result *restoreResult) error {
	return publishWorkspaceRestoreReceipt(root, id, restoreRollback, result)
}

func publishWorkspaceRestoreReceipt(root, id, mode string, result *restoreResult) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		job, err := queryFreshRestoreJob(tx, id)
		if err != nil {
			return err
		}
		if job.Request.Mode != mode || !job.matchesResult(result) {
			return errors.New("restore receipt does not match the submitted operation")
		}
		if job.Phase == freshRestoreCommitted {
			return nil
		}
		if job.Phase != freshRestoreSwitching {
			return errors.New("restore cannot publish a receipt before switching workspace state")
		}
		job.Phase, job.Result, job.Error = freshRestoreCommitted, result, ""
		return updateFreshRestoreJob(tx, job)
	})
}
