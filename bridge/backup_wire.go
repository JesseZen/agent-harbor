package main

import "context"

func init() {
	backupDaemonSubcommand = backupDaemonCommand
	backupDaemonStatusProvider = readBackupDaemonStatus
	restoreReadManifestHook = (harborService{}).BackupReadManifest
	restoreExtractSnapshotHook = (harborService{}).BackupExtractSnapshot
	restorePreRollbackHook = func(ctx context.Context) (backupRunResult, error) {
		root, err := bridgeHome()
		if err != nil {
			return backupRunResult{}, err
		}
		return backupRunLocked(ctx, root, backupRunOptions{Trigger: backupTriggerPreRollback})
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

type harborBackupUIController struct{}

func (harborBackupUIController) Overview(ctx context.Context) (backupOverview, error) {
	return (harborService{}).BackupOverview(ctx)
}

func (harborBackupUIController) Init(ctx context.Context, req backupInitRequest) (backupConfig, error) {
	cfg, err := (harborService{}).BackupInit(ctx, req)
	if err != nil {
		return backupConfig{}, err
	}
	syncBackupDaemonForConfig(cfg)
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
	syncBackupDaemonForConfig(cfg)
	return cfg, nil
}

func (harborBackupUIController) RunNow(ctx context.Context) (backupRunResult, error) {
	return (harborService{}).BackupRun(ctx, backupRunOptions{Trigger: backupTriggerManual})
}

func (harborBackupUIController) ListSnapshots(ctx context.Context, limit int) ([]backupSnapshot, error) {
	return (harborService{}).BackupSnapshots(ctx, backupListOptions{Limit: limit})
}

func (harborBackupUIController) PreviewRestore(ctx context.Context, snapshotID string, overwriteProjects bool) (restoreResult, error) {
	return (harborService{}).RestoreWorkspace(ctx, restoreOptions{
		Snapshot:          snapshotID,
		HarborOnly:        !overwriteProjects,
		OverwriteProjects: overwriteProjects,
		DryRun:            true,
	})
}

func (harborBackupUIController) ExecuteRollback(ctx context.Context, snapshotID string, overwriteProjects, stopRunning bool) (restoreResult, error) {
	res, err := (harborService{}).RestoreWorkspace(ctx, restoreOptions{
		Snapshot:          snapshotID,
		HarborOnly:        !overwriteProjects,
		OverwriteProjects: overwriteProjects,
		StopRunning:       stopRunning,
		Confirmed:         true,
	})
	if err != nil {
		return restoreResult{}, err
	}
	if root, rootErr := bridgeHome(); rootErr == nil {
		if cfg, ok, cfgErr := readBackupConfig(root); cfgErr == nil && ok {
			syncBackupDaemonForConfig(cfg)
		}
	}
	return res, nil
}

func syncBackupDaemonForConfig(cfg backupConfig) {
	root, err := bridgeHome()
	if err != nil {
		return
	}
	if cfg.WriteAuthorized && cfg.ScheduleMinutes >= 5 {
		ensureBackupDaemonRunning(root)
		return
	}
	_ = stopBackupDaemon(root)
}
