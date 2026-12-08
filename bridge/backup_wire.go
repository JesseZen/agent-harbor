package main

import (
	"context"
	"errors"
	"fmt"
	"os"
)

func init() {
	backupDaemonSubcommand = backupDaemonCommand
	backupDaemonStatusProvider = readBackupDaemonStatus
	restoreReadManifestHook = (harborService{}).BackupReadManifest
	restoreExtractSnapshotHook = (harborService{}).BackupExtractSnapshot
	restorePreRollbackHook = func(ctx context.Context, opts restoreOptions, projects []restoreOverlay) (backupRunResult, error) {
		root, err := bridgeHome()
		if err != nil {
			return backupRunResult{}, err
		}
		run := backupRunOptions{
			Trigger: backupTriggerPreRollback, forceProjects: opts.OverwriteProjects && !opts.HarborOnly,
			s3Environment: opts.s3Environment,
		}
		if run.forceProjects {
			run.projectOverlays = projects
		}
		return backupRunLocked(ctx, root, run)
	}
	daemonScheduledBackupHook = func(ctx context.Context) (backupRunResult, error) {
		return (harborService{}).BackupRun(ctx, backupRunOptions{
			Trigger:     backupTriggerSchedule,
			NonBlocking: true,
		})
	}
	defaultBackupUIControllerFactory = func() backupUIController {
		return harborBackupUIController{}
	}
}

type harborBackupUIController struct{ harborService }

var _ firstRunService = harborBackupUIController{}

func (harborBackupUIController) Overview(ctx context.Context) (backupOverview, error) {
	ov, err := (harborService{}).BackupOverview(ctx)
	if err != nil {
		return ov, err
	}
	if _, err := os.Stat(workspaceStatePath(ov.BridgeHome)); err == nil {
		latest, err := requestWorkspaceRestoreContext(ctx, latestWorkspaceRestoreQuery, nil)
		if err != nil {
			ov.RepositoryNotice = err.Error()
		} else if latest.Mode == restoreRollback {
			ov.LatestRollback = &latest
		}
	}
	job, jobErr := latestBackupReplaceJob(ctx, ov.BridgeHome)
	if jobErr != nil {
		ov.RepositoryNotice = jobErr.Error()
	} else {
		ov.LatestReplacement = job
	}
	if ov.Config != nil {
		_, scoped, _ := parseWorkspaceS3(ov.Config.Repository)
		if scoped {
			job, err := callWorkspaceBackup(ctx, workspaceActiveBackupEndpoint, "", nil)
			if err != nil {
				return ov, err
			}
			if job.unfinished() && job.Repository == ov.Config.Repository {
				ov.ActiveBackup = &job
			}
		}
	}
	return ov, nil
}

func (harborBackupUIController) Init(ctx context.Context, req backupInitRequest) (backupConfig, error) {
	req.reviewWriter = true
	cfg, err := (harborService{}).BackupInit(ctx, req)
	if err != nil {
		return backupConfig{}, err
	}
	_ = syncBackupDaemonForConfig(cfg)
	return cfg, nil
}

func (harborBackupUIController) SaveConfig(next backupConfig) (backupConfig, error) {
	cfg, err := (harborService{}).BackupUpdateConfig(func(cur *backupConfig) error {
		cur.ScheduleMinutes = next.ScheduleMinutes
		cur.AutoOnStop = next.AutoOnStop
		cur.AutoPreUpdate = next.AutoPreUpdate
		cur.IncludeCredentials = next.IncludeCredentials
		cur.IncludeProjects = next.IncludeProjects
		cur.IncludeSharedSkills = next.IncludeSharedSkills
		cur.IncludeExistingClients = next.IncludeExistingClients
		cur.RespectGitignore = next.RespectGitignore
		cur.MaxFileSizeMB = next.MaxFileSizeMB
		if next.Retention != (backupRetention{}) {
			cur.Retention = next.Retention
		}
		return nil
	})
	if err != nil {
		return backupConfig{}, err
	}
	_ = syncBackupDaemonForConfig(cfg)
	return cfg, nil
}

func (harborBackupUIController) RunNow(ctx context.Context, review *backupWriterReview) (backupRunResult, error) {
	result, _, err := runManualWorkspaceBackup(ctx, backupRunOptions{
		Trigger: backupTriggerManual, AllowNewWriter: review != nil, writerReview: review,
	}, "", false)
	syncBackupWriterAfterRun(result, err, review != nil)
	return result, err
}

func (harborBackupUIController) BackupTask(ctx context.Context, operationID string) (workspaceBackupJob, error) {
	return requestWorkspaceBackup(ctx, operationID, nil)
}

func (harborBackupUIController) ResumeBackup(ctx context.Context, operationID string) (backupRunResult, error) {
	job, err := requestWorkspaceBackup(ctx, operationID, nil)
	if err != nil {
		return backupRunResult{}, err
	}
	job, err = waitWorkspaceBackup(ctx, job)
	if job.Result == nil {
		if err == nil {
			err = errors.New("workspace backup finished without a result")
		}
		return backupRunResult{}, err
	}
	result := *job.Result
	syncBackupWriterAfterRun(result, err, job.request.AllowNewWriter)
	return result, err
}

func syncBackupWriterAfterRun(result backupRunResult, err error, authorizedWriter bool) {
	if err == nil && authorizedWriter && result.SnapshotID != "" {
		if root, rootErr := bridgeHome(); rootErr == nil {
			if cfg, cfgErr := backupConfigRequired(root); cfgErr == nil {
				_ = syncBackupDaemonForConfig(cfg)
			}
		}
	}
}

func (harborBackupUIController) ListSnapshots(ctx context.Context, opts backupListOptions) ([]backupSnapshot, error) {
	// Closing the popup can interrupt restic while listing a local repository.
	// Skip the local read lock so it cannot outlive the popup.
	opts.noLock = true
	return (harborService{}).BackupSnapshots(ctx, opts)
}

func (harborBackupUIController) PreviewRestore(ctx context.Context, snapshotID string, overwriteProjects bool) (restoreResult, error) {
	return (harborService{}).RestoreWorkspace(ctx, restoreOptions{
		Snapshot:          snapshotID,
		HarborOnly:        !overwriteProjects,
		OverwriteProjects: overwriteProjects,
		DryRun:            true,
	})
}

func (harborBackupUIController) ExecuteRollback(ctx context.Context, review restoreResult, overwriteProjects, stopRunning bool) (freshRestoreJobStatus, error) {
	root, err := bridgeHome()
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	cfg, _, err := readBackupConfig(root)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	_, scoped, err := parseWorkspaceS3(cfg.Repository)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if scoped {
		if review.Mode != restoreRollback || review.Repository != cfg.Repository {
			return freshRestoreJobStatus{}, errors.New("workspace or repository changed after preview; preview the rollback again")
		}
		id, err := opaqueProfileID()
		if err != nil {
			return freshRestoreJobStatus{}, err
		}
		req := freshRestoreRequest{
			OperationID: id, Mode: restoreRollback, SnapshotID: review.SnapshotID,
			Repository: review.Repository, PasswordFile: backupPasswordPath(root, cfg.PasswordFile),
			ConfiguredRepository: true, RollbackBackupRepository: cfg.Repository,
			ExpectedWorkspaceID: &review.TargetWorkspaceID, ExpectedProjectTargets: append([]restoreProjectPlan{}, review.Projects...),
			HarborOnly: !overwriteProjects, OverwriteProjects: overwriteProjects, StopRunning: stopRunning,
		}
		return submitWorkspaceRestore(ctx, req)
	}
	res, err := (harborService{}).RestoreWorkspace(ctx, restoreOptions{
		Snapshot:          review.SnapshotID,
		HarborOnly:        !overwriteProjects,
		OverwriteProjects: overwriteProjects,
		StopRunning:       stopRunning,
		Confirmed:         true,
		reviewedRollback:  &review,
	})
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if cfg, ok, cfgErr := readBackupConfig(root); cfgErr == nil && ok {
		if err := syncBackupDaemonForConfig(cfg); err != nil {
			res.Warnings = append(res.Warnings, err.Error())
		}
	}
	return freshRestoreJobStatus{Mode: restoreRollback, Phase: freshRestoreCommitted, Result: &res}, nil
}

func (harborBackupUIController) RollbackTask(ctx context.Context, id string) (freshRestoreJobStatus, error) {
	job, err := requestWorkspaceRestoreContext(ctx, id, nil)
	if err != nil {
		return job, err
	}
	if job.JobID != id || job.Mode != restoreRollback || job.Request == nil {
		return freshRestoreJobStatus{}, errors.New("operation is not the requested rollback")
	}
	return job, nil
}

func (s harborBackupUIController) ResumeRollback(ctx context.Context, id string, password []byte) (freshRestoreJobStatus, error) {
	job, err := s.RollbackTask(ctx, id)
	if err != nil || !job.AwaitingCredentials {
		return job, err
	}
	req := *job.Request
	if req.PasswordFile == "" && len(password) == 0 {
		return job, errors.New("enter the repository password to resume rollback")
	}
	req.PasswordFromStdin = password
	return submitWorkspaceRestore(ctx, req)
}

func (harborBackupUIController) PreviewReplace(ctx context.Context, snapshotID, targetWorkspaceID string, restoreProjects, overwriteProjects bool) (restoreResult, error) {
	return (harborService{}).RestoreWorkspace(ctx, restoreOptions{
		Snapshot: snapshotID, ReplaceCurrentWorkspace: true, ExpectedTargetWorkspaceID: targetWorkspaceID,
		RestoreProjectsToNewDirs: restoreProjects, OverwriteProjects: overwriteProjects, DryRun: true,
	})
}

func (harborBackupUIController) StartReplace(ctx context.Context, request backupReplaceRequest) (backupReplaceJob, error) {
	return submitBackupReplacement(ctx, request)
}

func (harborBackupUIController) ReplaceJob(ctx context.Context, jobID string) (backupReplaceJob, error) {
	return workspaceReplacementStatus(ctx, jobID)
}

var backupDaemonStartForConfig = startBackupDaemon

func syncBackupDaemonForConfig(cfg backupConfig) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if cfg.WriteAuthorized && cfg.ScheduleMinutes >= 5 {
		if err := backupDaemonStartForConfig(root); err != nil {
			return fmt.Errorf("start scheduled backup daemon: %w", err)
		}
		return nil
	}
	if err := stopBackupDaemon(root); err != nil {
		return fmt.Errorf("stop scheduled backup daemon: %w", err)
	}
	return nil
}
