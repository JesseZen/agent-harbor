package main

import (
	"context"
	"errors"
	"path/filepath"
)

func startWorkspaceReplacement(root string, req freshRestoreRequest) (freshRestoreJobStatus, error) {
	if replay, found, err := replayFreshRestore(root, req); err != nil || found && !replay.pending() {
		return replay, err
	}
	r := req.Replacement
	if r == nil || !validID(req.OperationID) || r.JobID != req.OperationID ||
		!validRestoreSnapshotID(req.SnapshotID) || req.SnapshotID != r.SnapshotID ||
		req.ExpectedWorkspaceID == nil || !validID(r.TargetWorkspaceID) ||
		r.TargetWorkspaceID != *req.ExpectedWorkspaceID || r.ExpectedStopSessionIDs == nil || r.Repository != req.Repository {
		return freshRestoreJobStatus{}, errors.New("replacement requires an operation ID and reviewed snapshot, workspace and stop list")
	}
	if r.OverwriteProjects && r.RestoreProjects || (r.OverwriteProjects || r.RestoreProjects) && r.ProjectTargets == nil {
		return freshRestoreJobStatus{}, errors.New("replacement requires one reviewed project action")
	}
	if req.Repository == "" {
		return freshRestoreJobStatus{}, errBackupNotConfigured
	}
	if r.RollbackArchiveJobID != "" {
		if !validID(r.RollbackArchiveJobID) || r.RestoreProjects || r.OverwriteProjects || len(r.ProjectTargets) != 0 {
			return freshRestoreJobStatus{}, errors.New("archive restoration requires a completed replacement job")
		}
	} else if err := validateRestoreOptions(req.options(false)); err != nil {
		return freshRestoreJobStatus{}, err
	} else if req.PasswordFile == "" && len(req.PasswordFromStdin) == 0 {
		return freshRestoreJobStatus{}, errors.New("replacement requires a repository password")
	}
	return startWorkspaceRestore(root, req)
}

func replacementOperationStageDir(root string) string {
	return filepath.Join(backupRootDir(root), "replacement-operation-stage")
}

func replacementReceipt(result restoreResult) *restoreResult {
	result.Manifest, result.StopSessions = nil, nil
	return &result
}

func recoverWorkspaceReplacementStage(ctx context.Context, root string) error {
	return recoverWorkspaceRestoreStage(ctx, root, replacementOperationStageDir(root))
}

func submitBackupReplacement(ctx context.Context, request backupReplaceRequest) (backupReplaceJob, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupReplaceJob{}, err
	}
	if request.JobID == "" {
		request.JobID, err = opaqueProfileID()
		if err != nil {
			return backupReplaceJob{}, err
		}
	}
	cfg, err := backupConfigRequired(root)
	if err != nil {
		return backupReplaceJob{}, err
	}
	if cfg.Repository != request.Repository {
		return backupReplaceJob{}, errors.New("backup repository changed after preview; preview the replacement again")
	}
	req := freshRestoreRequest{
		Mode: restoreReplace, OperationID: request.JobID, Replacement: &request,
		SnapshotID: request.SnapshotID, ExpectedWorkspaceID: &request.TargetWorkspaceID,
		Repository: request.Repository,
	}
	if request.RollbackArchiveJobID == "" {
		req.PasswordFile = backupPasswordPath(root, cfg.PasswordFile)
	}
	status, err := submitWorkspaceRestore(ctx, req)
	if err != nil {
		return backupReplaceJob{Request: request}, err
	}
	return replacementJobView(root, status)
}

func workspaceReplacementStatus(ctx context.Context, id string) (backupReplaceJob, error) {
	status, err := requestWorkspaceRestoreContext(ctx, id, nil)
	if err != nil {
		return backupReplaceJob{}, err
	}
	if status.Request != nil && status.Request.Replacement != nil && status.AwaitingCredentials {
		status, err = submitWorkspaceRestore(ctx, *status.Request)
		if err != nil {
			return backupReplaceJob{}, err
		}
	}
	root, err := bridgeHome()
	if err != nil {
		return backupReplaceJob{}, err
	}
	return replacementJobView(root, status)
}

func replacementJobView(root string, status freshRestoreJobStatus) (backupReplaceJob, error) {
	job, err := replacementJobRecord(status)
	if err == nil && job.Status == backupReplaceJobSucceeded {
		if _, _, err := replacementArchiveForRecord(root, job); err != nil {
			result := *job.Result
			result.OldStateArchive = ""
			job.Result = &result
		}
	}
	return job, err
}

func replacementJobRecord(status freshRestoreJobStatus) (backupReplaceJob, error) {
	if status.Request == nil || status.Request.Replacement == nil {
		return backupReplaceJob{}, errors.New("operation is not a workspace replacement")
	}
	job := backupReplaceJob{
		Request: *status.Request.Replacement, StartedAt: status.StartedAt, FinishedAt: status.FinishedAt,
		Status: backupReplaceJobRunning, Error: status.Error, Result: status.Result,
	}
	switch status.Phase {
	case freshRestoreFailed:
		job.Status = backupReplaceJobFailed
	case freshRestoreCommitted:
		job.Status = backupReplaceJobSucceeded
	}
	return job, nil
}
