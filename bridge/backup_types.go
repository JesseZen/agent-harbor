package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	backupConfigVersion   = 1
	backupManifestVersion = 1

	suppressBackupHookEnv = "AGENT_HARBOR_SUPPRESS_BACKUP_HOOK"

	backupTagNamespace = "agent-harbor"
	backupTagPending   = "harbor-pending"
	backupTagComplete  = "harbor-complete"

	backupTriggerManual      = "manual"
	backupTriggerSchedule    = "schedule"
	backupTriggerStop        = "stop"
	backupTriggerPreUpdate   = "pre-update"
	backupTriggerPreRollback = "pre-rollback"

	defaultBackupMaxFileSizeMB = 100
)

var (
	errBackupNotConfigured   = errors.New("backup is not configured; run 'agent-harbor backup init --repo <URI>' first")
	errBackupWriteNotAllowed = errors.New("backup write is not authorized for this workspace; verify the repository and pass --allow-new-writer to claim write ownership")
	errBackupBusy            = errors.New("another backup or restore operation is currently in progress")
	errBackupUnmounted       = errors.New("backup repository path is unavailable or unmounted")
)

type backupRetention struct {
	KeepLast   int `json:"keep_last,omitempty"`
	KeepHourly int `json:"keep_hourly,omitempty"`
	KeepDaily  int `json:"keep_daily,omitempty"`
	KeepWeekly int `json:"keep_weekly,omitempty"`
}

type backupConfig struct {
	Version                int                     `json:"version"`
	Repository             string                  `json:"repository"`
	TargetFilesystemID     string                  `json:"target_filesystem_id,omitempty"`
	PasswordFile           string                  `json:"password_file,omitempty"`
	RcloneConfig           string                  `json:"rclone_config,omitempty"`
	WriterWorkspaceID      string                  `json:"writer_workspace_id,omitempty"`
	WriteAuthorized        bool                    `json:"write_authorized"`
	S3NeedsInit            bool                    `json:"s3_needs_init,omitempty"`
	ParentCheckpoint       *workspaceCheckpointRef `json:"parent_checkpoint,omitempty"`
	ScheduleMinutes        int                     `json:"schedule_minutes"`
	AutoOnStop             bool                    `json:"auto_on_stop"`
	AutoPreUpdate          bool                    `json:"auto_pre_update"`
	IncludeCredentials     bool                    `json:"include_credentials"`
	IncludeProjects        bool                    `json:"include_projects"`
	IncludeSharedSkills    bool                    `json:"include_shared_skills"`
	IncludeExistingClients bool                    `json:"include_existing_clients"`
	RespectGitignore       bool                    `json:"respect_gitignore"`
	MaxFileSizeMB          int                     `json:"max_file_size_mb"`
	ExtraProjectDirs       []string                `json:"extra_project_dirs,omitempty"`
	ExcludedProjectDirs    []string                `json:"excluded_project_dirs,omitempty"`
	Retention              backupRetention         `json:"retention"`
}

type backupStatus struct {
	LastAttemptAt  *time.Time `json:"last_attempt_at,omitempty"`
	LastSuccessAt  *time.Time `json:"last_success_at,omitempty"`
	LastSnapshotID string     `json:"last_snapshot_id,omitempty"`
	LastTrigger    string     `json:"last_trigger,omitempty"`
	LastState      string     `json:"last_state,omitempty"` // "ok" | "skipped_unmounted" | "error" | "running"
	LastError      string     `json:"last_error,omitempty"`
	LastDurationMS int64      `json:"last_duration_ms,omitempty"`
	LastBytesAdded int64      `json:"last_bytes_added,omitempty"`
	LastFilesTotal int        `json:"last_files_total,omitempty"`
	LastWarnings   []string   `json:"last_warnings,omitempty"`
}

type backupToolStatus struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Required  bool   `json:"required"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
	args      []string
}

type backupDaemonStatus struct {
	Running             bool       `json:"running"`
	PID                 int        `json:"pid,omitempty"`
	StartedAt           *time.Time `json:"started_at,omitempty"`
	WorkspaceID         string     `json:"workspace_id,omitempty"`
	IntervalMinutes     int        `json:"interval_minutes,omitempty"`
	AwaitingCredentials bool       `json:"awaiting_credentials,omitempty"`
}

type backupOverview struct {
	Configured        bool                   `json:"configured"`
	BridgeHome        string                 `json:"bridge_home"`
	WorkspaceID       string                 `json:"workspace_id,omitempty"`
	Config            *backupConfig          `json:"config,omitempty"`
	HasManagedRepoKey bool                   `json:"has_managed_repo_key"`
	BackendEnvKeys    []string               `json:"backend_env_keys,omitempty"`
	RepositoryReady   bool                   `json:"repository_ready"`
	RepositoryNotice  string                 `json:"repository_notice,omitempty"`
	Status            backupStatus           `json:"status"`
	Daemon            backupDaemonStatus     `json:"daemon"`
	Tools             []backupToolStatus     `json:"tools"`
	ActiveBackup      *workspaceBackupJob    `json:"active_backup,omitempty"`
	LatestReplacement *backupReplaceJob      `json:"latest_replacement,omitempty"`
	LatestRollback    *freshRestoreJobStatus `json:"latest_rollback,omitempty"`
}

type backupManagedMagpie struct {
	Address         string `json:"address"`
	WebAddress      string `json:"web_address,omitempty"`
	CodexCallerOnly bool   `json:"codex_caller_only,omitempty"`
	DataIncluded    bool   `json:"data_included"`
}

type backupProjectManifest struct {
	ID                string   `json:"id"`
	OriginalPath      string   `json:"original_path"`
	GitHead           string   `json:"git_head,omitempty"`
	LinkedGitWorktree bool     `json:"linked_git_worktree,omitempty"`
	FileCount         int      `json:"file_count"`
	TotalBytes        int64    `json:"total_bytes"`
	EmptyDirs         []string `json:"empty_dirs,omitempty"`
	SkippedLargeFiles []string `json:"skipped_large_files,omitempty"`
}

type backupSkippedProject struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type backupExistingClientManifest struct {
	ProfileID     string `json:"profile_id"`
	EnvironmentID string `json:"environment_id"`
	Client        string `json:"client"`
	OriginalHome  string `json:"original_home"`
	OriginalSQL   string `json:"original_sqlite,omitempty"`
	StageRelPath  string `json:"stage_rel_path"`
	Incomplete    bool   `json:"incomplete,omitempty"`
}

type backupProfileSummary struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Kind    profileKind `json:"kind"`
	Clients []string    `json:"clients"`
}

type backupManifest struct {
	Version                int                            `json:"version"`
	CreatedAt              time.Time                      `json:"created_at"`
	HarborVersion          string                         `json:"harbor_version"`
	GOOS                   string                         `json:"goos"`
	GOARCH                 string                         `json:"goarch"`
	Hostname               string                         `json:"hostname,omitempty"`
	Trigger                string                         `json:"trigger"`
	StageHarborPath        string                         `json:"stage_harbor_path"`
	SourceBridgeHome       string                         `json:"source_bridge_home"`
	SourceHomeDir          string                         `json:"source_home_dir,omitempty"`
	SourceWorkspaceID      string                         `json:"source_workspace_id"`
	BackupOperationID      string                         `json:"backup_operation_id,omitempty"`
	LogicalWorkspaceID     string                         `json:"logical_workspace_id,omitempty"`
	ParentCheckpoint       *workspaceCheckpointRef        `json:"parent_checkpoint,omitempty"`
	IncludeCredentials     bool                           `json:"include_credentials"`
	IncludeProjects        bool                           `json:"include_projects"`
	IncludeSharedSkills    bool                           `json:"include_shared_skills"`
	IncludeExistingClients bool                           `json:"include_existing_clients"`
	SharedSkillsIncluded   bool                           `json:"shared_skills_included,omitempty"`
	ManagedMagpie          *backupManagedMagpie           `json:"managed_magpie,omitempty"`
	Profiles               []backupProfileSummary         `json:"profiles"`
	SessionStore           string                         `json:"session_store,omitempty"`
	SessionsCount          int                            `json:"sessions_count"`
	ProjectBindings        workspaceProjectBindings       `json:"project_bindings,omitempty"`
	Projects               []backupProjectManifest        `json:"projects,omitempty"`
	SkippedProjects        []backupSkippedProject         `json:"skipped_projects,omitempty"`
	ExistingClients        []backupExistingClientManifest `json:"existing_clients,omitempty"`
	Warnings               []string                       `json:"warnings,omitempty"`
}

type backupSnapshot struct {
	ID          string    `json:"id"`
	ShortID     string    `json:"short_id"`
	Time        time.Time `json:"time"`
	Hostname    string    `json:"hostname,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	Repository  string    `json:"repository,omitempty"`
	Trigger     string    `json:"trigger,omitempty"`
	Complete    bool      `json:"complete"`
	Tags        []string  `json:"tags,omitempty"`
}

type backupInitRequest struct {
	Repository         string
	IsolatedS3         bool
	PasswordFile       string
	PasswordFromStdin  []byte
	RcloneConfig       string
	ScheduleMinutes    int
	IncludeCredentials bool
	IncludeProjects    *bool
	AllowNewWriter     bool
	backendEnv         backupBackendEnvChanges
	reviewWriter       bool
	writerReview       *backupWriterReview
}

type backupWriterReview struct {
	Repository string
	Latest     backupSnapshot
}

type backupWriterReviewRequired struct {
	review backupWriterReview
}

func (e *backupWriterReviewRequired) Error() string { return errBackupWriteNotAllowed.Error() }
func (e *backupWriterReviewRequired) Unwrap() error { return errBackupWriteNotAllowed }

type backupRunOptions struct {
	Trigger            string
	ExtraTags          []string
	Prune              bool
	AllowNewWriter     bool
	NonBlocking        bool
	forceProjects      bool
	projectOverlays    []restoreOverlay
	writerReview       *backupWriterReview
	operationID        string
	operationRepo      string
	operationCandidate *backupRunResult
	s3Environment      map[string]string
}

type backupRunResult struct {
	Skipped       bool            `json:"skipped,omitempty"`
	SkipReason    string          `json:"skip_reason,omitempty"`
	SnapshotID    string          `json:"snapshot_id,omitempty"`
	ShortID       string          `json:"short_id,omitempty"`
	Trigger       string          `json:"trigger"`
	CreatedAt     time.Time       `json:"created_at"`
	DurationMS    int64           `json:"duration_ms"`
	BytesAdded    int64           `json:"bytes_added"`
	FilesTotal    int             `json:"files_total"`
	SessionsCount int             `json:"sessions_count"`
	ProjectsCount int             `json:"projects_count"`
	Warnings      []string        `json:"warnings,omitempty"`
	PrunedCount   int             `json:"pruned_count,omitempty"`
	Manifest      *backupManifest `json:"manifest,omitempty"`
}

type backupListOptions struct {
	Repository        string
	PasswordFile      string
	PasswordFromStdin []byte
	RcloneConfig      string
	OCITokenFile      string
	Limit             int
	IncludeIncomplete bool
	WorkspaceHistory  bool
	noLock            bool
	s3Environment     map[string]string
}

type backupPruneOptions struct {
	DryRun         bool
	AllowNewWriter bool
}

type backupPruneResult struct {
	DryRun       bool     `json:"dry_run"`
	RemovedIDs   []string `json:"removed_ids"`
	RemovedCount int      `json:"removed_count"`
}

type restoreProjectPlan struct {
	ID                string `json:"id"`
	SourcePath        string `json:"source_path"`
	TargetPath        string `json:"target_path"`
	FileCount         int    `json:"file_count"`
	ExistingNonEmpty  bool   `json:"existing_non_empty,omitempty"`
	WillWrite         bool   `json:"will_write"`
	LinkedGitWorktree bool   `json:"linked_git_worktree,omitempty"`
	TargetExists      bool   `json:"target_exists,omitempty"`
}

type restoreOptions struct {
	Snapshot                  string
	Repository                string
	PasswordFile              string
	PasswordFromStdin         []byte
	SavePassword              bool
	RcloneConfig              string
	OCITokenFile              string
	SaveOCITokenFile          bool
	MapDirs                   map[string]string // clean canonical OLD -> NEW
	ProjectsRoot              string
	HarborOnly                bool
	OverwriteProjects         bool
	OverwriteShared           bool
	StopRunning               bool
	ReplaceCurrentWorkspace   bool
	ExpectedTargetWorkspaceID string
	ExpectedStopSessionIDs    []string
	ExpectedStopManagedMagpie bool
	RestoreProjectsToNewDirs  bool
	ExpectedProjectTargets    map[string]string
	RequireCrossHost          bool
	ReplacementJobID          string
	SkipPreSnapshot           bool
	DryRun                    bool
	Confirmed                 bool
	backendProtected          backupPaths
	freshJobID                string
	expectedFreshProjects     []restoreProjectPlan
	freshTargetWorkspaceID    string
	freshPreparedWorkspaceID  string
	freshAttempt              int
	rollbackBackupRepository  string
	reviewedRollback          *restoreResult
	s3Environment             map[string]string
}

type restoreResult struct {
	Mode                string               `json:"mode"` // "rollback" | "cross_host_restore" | "replace_current_workspace"
	DryRun              bool                 `json:"dry_run"`
	SnapshotID          string               `json:"snapshot_id"`
	ShortID             string               `json:"short_id"`
	PreRollbackSnapshot string               `json:"pre_rollback_snapshot,omitempty"`
	SourceWorkspaceID   string               `json:"source_workspace_id"`
	TargetWorkspaceID   string               `json:"target_workspace_id"`
	TargetBridgeHome    string               `json:"target_bridge_home"`
	ReboundProfiles     int                  `json:"rebound_profiles"`
	RestoredSessions    int                  `json:"restored_sessions"`
	StopSessions        []restoreStopSession `json:"stop_sessions,omitempty"`
	StopManagedMagpie   bool                 `json:"stop_managed_magpie,omitempty"`
	OldStateArchive     string               `json:"old_state_archive,omitempty"`
	Projects            []restoreProjectPlan `json:"projects,omitempty"`
	WriteAuthorized     bool                 `json:"write_authorized"`
	Warnings            []string             `json:"warnings,omitempty"`
	ManualSteps         []string             `json:"manual_steps,omitempty"`
	Manifest            *backupManifest      `json:"manifest,omitempty"`
	Repository          string               `json:"repository,omitempty"`
	BackupRepository    string               `json:"backup_repository,omitempty"`
	SourceHostname      string               `json:"source_hostname,omitempty"`
	HasSavedCredentials bool                 `json:"has_saved_credentials,omitempty"`
}

type freshRestoreRequest struct {
	OperationID              string                `json:"operation_id,omitempty"`
	Mode                     string                `json:"mode,omitempty"`
	Replacement              *backupReplaceRequest `json:"replacement,omitempty"`
	SnapshotID               string                `json:"snapshot_id"`
	SnapshotSelector         string                `json:"snapshot_selector,omitempty"`
	Repository               string                `json:"repository"`
	PasswordFile             string                `json:"password_file,omitempty"`
	PasswordFromStdin        []byte                `json:"-"`
	SavePassword             bool                  `json:"save_password,omitempty"`
	RcloneConfig             string                `json:"rclone_config,omitempty"`
	OCITokenFile             string                `json:"oci_token_file,omitempty"`
	SaveOCITokenFile         bool                  `json:"save_oci_token_file,omitempty"`
	MapDirs                  map[string]string     `json:"map_dirs,omitempty"`
	ProjectsRoot             string                `json:"projects_root,omitempty"`
	HarborOnly               bool                  `json:"harbor_only,omitempty"`
	OverwriteProjects        bool                  `json:"overwrite_projects,omitempty"`
	OverwriteShared          bool                  `json:"overwrite_shared,omitempty"`
	StopRunning              bool                  `json:"stop_running,omitempty"`
	SkipPreSnapshot          bool                  `json:"skip_pre_snapshot,omitempty"`
	ConfiguredRepository     bool                  `json:"configured_repository,omitempty"`
	RollbackBackupRepository string                `json:"rollback_backup_repository,omitempty"`
	ExpectedProjectTargets   []restoreProjectPlan  `json:"expected_project_targets"`
	ExpectedWorkspaceID      *string               `json:"expected_workspace_id,omitempty"`
	s3Environment            map[string]string
}

type freshRestorePreview struct {
	restoreResult
	SuggestedProjectTargets map[string]string
}

type freshRestoreJobStatus struct {
	JobID               string               `json:"job_id"`
	Mode                string               `json:"mode,omitempty"`
	Phase               string               `json:"phase"`
	TargetWorkspaceID   string               `json:"target_workspace_id,omitempty"`
	Attempt             int                  `json:"attempt,omitempty"`
	AwaitingCredentials bool                 `json:"awaiting_credentials,omitempty"`
	Error               string               `json:"error,omitempty"`
	Result              *restoreResult       `json:"result,omitempty"`
	StartedAt           time.Time            `json:"started_at,omitzero"`
	FinishedAt          *time.Time           `json:"finished_at,omitempty"`
	Request             *freshRestoreRequest `json:"-"`
}

const (
	freshRestoreChecking          = "checking"
	freshRestoreExtracting        = "extracting"
	freshRestoreRestoringProjects = "restoring_projects"
	freshRestoreSwitching         = "switching"
	freshRestoreInterrupted       = "interrupted"
	freshRestoreCommitted         = "committed"
	freshRestoreFailed            = "failed"
)

func (s freshRestoreJobStatus) running() bool {
	switch s.Phase {
	case freshRestoreChecking, freshRestoreExtracting, freshRestoreRestoringProjects, freshRestoreSwitching:
		return true
	}
	return false
}

func (s freshRestoreJobStatus) pending() bool {
	return s.running() || s.Phase == freshRestoreInterrupted
}

type restoreStopSession struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Client string `json:"client,omitempty"`
	State  string `json:"state"`
}

type backupReplaceRequest struct {
	JobID                  string            `json:"job_id,omitempty"`
	RollbackArchiveJobID   string            `json:"rollback_archive_job_id,omitempty"`
	SnapshotID             string            `json:"snapshot_id"`
	TargetWorkspaceID      string            `json:"target_workspace_id"`
	Repository             string            `json:"repository"`
	RestoreProjects        bool              `json:"restore_projects,omitempty"`
	OverwriteProjects      bool              `json:"overwrite_projects,omitempty"`
	ExpectedStopSessionIDs []string          `json:"expected_stop_session_ids"`
	StopManagedMagpie      bool              `json:"stop_managed_magpie,omitempty"`
	ProjectTargets         map[string]string `json:"project_targets"`
}

type backupReplaceJob struct {
	Request    backupReplaceRequest `json:"request"`
	Status     string               `json:"status"`
	StartedAt  time.Time            `json:"started_at"`
	FinishedAt *time.Time           `json:"finished_at,omitempty"`
	Error      string               `json:"error,omitempty"`
	Result     *restoreResult       `json:"result,omitempty"`
}

const (
	backupReplaceJobRunning   = "running"
	backupReplaceJobSucceeded = "succeeded"
	backupReplaceJobFailed    = "failed"
)

// backupUIController decouples the Settings › Snapshots & backup TUI model from
// live subprocess execution so UI unit tests and parallel development stay fast and deterministic.
type backupUIController interface {
	Overview(ctx context.Context) (backupOverview, error)
	Init(ctx context.Context, req backupInitRequest) (backupConfig, error)
	SaveConfig(cfg backupConfig) (backupConfig, error)
	RunNow(ctx context.Context, review *backupWriterReview) (backupRunResult, error)
	BackupTask(ctx context.Context, operationID string) (workspaceBackupJob, error)
	ResumeBackup(ctx context.Context, operationID string) (backupRunResult, error)
	ListSnapshots(ctx context.Context, opts backupListOptions) ([]backupSnapshot, error)
	PreviewRestore(ctx context.Context, snapshotID string, overwriteProjects bool) (restoreResult, error)
	ExecuteRollback(ctx context.Context, review restoreResult, overwriteProjects, stopRunning bool) (freshRestoreJobStatus, error)
	RollbackTask(ctx context.Context, operationID string) (freshRestoreJobStatus, error)
	ResumeRollback(ctx context.Context, operationID string, password []byte) (freshRestoreJobStatus, error)
	PreviewReplace(ctx context.Context, snapshotID, targetWorkspaceID string, restoreProjects, overwriteProjects bool) (restoreResult, error)
	StartReplace(ctx context.Context, request backupReplaceRequest) (backupReplaceJob, error)
	ReplaceJob(ctx context.Context, jobID string) (backupReplaceJob, error)
}

func defaultBackupRetention() backupRetention {
	return backupRetention{
		KeepLast:   10,
		KeepHourly: 24,
		KeepDaily:  7,
		KeepWeekly: 4,
	}
}

func defaultBackupConfig() backupConfig {
	return backupConfig{
		Version:             backupConfigVersion,
		WriteAuthorized:     true,
		ScheduleMinutes:     0,
		AutoOnStop:          true,
		AutoPreUpdate:       true,
		IncludeCredentials:  false,
		IncludeProjects:     true,
		IncludeSharedSkills: true,
		RespectGitignore:    true,
		MaxFileSizeMB:       defaultBackupMaxFileSizeMB,
		Retention:           defaultBackupRetention(),
	}
}

func backupRootDir(bridgeRoot string) string {
	return filepath.Join(filepath.Clean(bridgeRoot), "backup")
}

func backupConfigPath(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "backup.json")
}

func backupRepoKeyPath(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "repo.key")
}

func backupBackendEnvPath(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "backend.env")
}

func backupStatusPath(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "status.json")
}

func backupLockPath(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "backup.lock")
}

func backupDaemonLockPath(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "daemon.lock")
}

func backupDaemonStatePath(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "daemon.json")
}

func backupStageDir(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "stage")
}

func backupStageHarborDir(bridgeRoot string) string {
	return filepath.Join(backupStageDir(bridgeRoot), "harbor")
}

func backupRestoreStageDir(bridgeRoot string) string {
	return filepath.Join(backupRootDir(bridgeRoot), "restore-stage")
}

func ensureBackupDir(bridgeRoot string) (string, error) {
	if err := ensureHome(bridgeRoot); err != nil {
		return "", err
	}
	dir := backupRootDir(bridgeRoot)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0700 {
		return "", errors.New("backup state directory must be a private regular directory (mode 0700)")
	}
	return dir, nil
}

func acquireBackupLock(bridgeRoot string, nonBlocking bool) (func(), error) {
	if _, err := ensureBackupDir(bridgeRoot); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(backupLockPath(bridgeRoot), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	flags := syscall.LOCK_EX
	if nonBlocking {
		flags |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), flags); err != nil {
		_ = f.Close()
		if nonBlocking && (errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)) {
			return nil, errBackupBusy
		}
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func isRemoteBackupRepository(repo string) bool {
	for _, prefix := range []string{"rclone:", "s3:", "sftp:", "rest:", "gs:", "azure:", "b2:", "swift:", "oci://", "plugin:"} {
		if strings.HasPrefix(repo, prefix) {
			return true
		}
	}
	return false
}

// validateBackupRepositoryURI enforces clean, credential-free repository locators.
func validateBackupRepositoryURI(repo string) error {
	if _, ok, err := parseBackupPluginRepository(repo); ok {
		return err
	}
	repo = strings.TrimSpace(repo)
	if _, ok, _ := parseBackupPluginRepository(repo); ok {
		return errors.New("plugin repository must not contain surrounding whitespace")
	}
	if repo == "" {
		return errors.New("backup repository URI is required")
	}
	for i := 0; i < len(repo); i++ {
		if repo[i] < 0x20 || repo[i] == 0x7f {
			return errors.New("backup repository URI contains control characters")
		}
	}
	if rest, ok := strings.CutPrefix(repo, "rclone:"); ok {
		if strings.HasPrefix(rest, ":") {
			return errors.New("inline rclone connection strings are not permitted; configure a named remote in rclone.conf")
		}
		remote, remotePath, hasColon := strings.Cut(rest, ":")
		if !hasColon || remote == "" || strings.TrimSpace(remotePath) == "" {
			return errors.New("rclone repository must have the form rclone:<remote>:<path>")
		}
		for i := 0; i < len(remote); i++ {
			c := remote[i]
			okChar := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
			if !okChar {
				return errors.New("rclone remote name may only contain letters, digits, '-' or '_'")
			}
		}
		return nil
	}
	if isRemoteBackupRepository(repo) {
		_, afterScheme, _ := strings.Cut(repo, ":")
		if strings.Contains(afterScheme, "://") {
			idx := strings.Index(repo, "://")
			rawURL := repo[strings.LastIndex(repo[:idx], ":")+1:]
			if strings.HasPrefix(repo, "sftp://") {
				rawURL = repo
			}
			u, err := url.Parse(rawURL)
			if err != nil {
				return errors.New("invalid backup repository URL")
			}
			if u.User != nil {
				if _, hasPass := u.User.Password(); hasPass {
					return errors.New("backup repository URL must not embed a password; use SSH keys, rclone.conf, or backend.env")
				}
			}
		}
		return nil
	}
	if !filepath.IsAbs(repo) || filepath.Clean(repo) != repo {
		return errors.New("local backup repository must be a clean absolute path")
	}
	if repo == "/" {
		return errors.New("backup repository cannot be filesystem root '/'")
	}
	return nil
}

func validateBackupConfig(cfg backupConfig) error {
	if cfg.Version != backupConfigVersion {
		return fmt.Errorf("unsupported backup configuration version %d", cfg.Version)
	}
	if err := validateBackupRepositoryURI(cfg.Repository); err != nil {
		return err
	}
	if target, scoped, err := parseWorkspaceS3(cfg.Repository); err != nil {
		return err
	} else if cfg.ParentCheckpoint != nil && (!scoped || !cfg.ParentCheckpoint.valid() ||
		cfg.ParentCheckpoint.InstanceID == target.instanceID) || cfg.S3NeedsInit && !scoped {
		return errors.New("invalid isolated S3 backup lineage or initialization state")
	}
	if cfg.ScheduleMinutes != 0 && (cfg.ScheduleMinutes < 5 || cfg.ScheduleMinutes > 1440) {
		return errors.New("backup schedule_minutes must be 0 (disabled) or between 5 and 1440")
	}
	if cfg.MaxFileSizeMB < 0 {
		return errors.New("max_file_size_mb must be >= 0")
	}
	if cfg.PasswordFile != "" && (!filepath.IsAbs(cfg.PasswordFile) || filepath.Clean(cfg.PasswordFile) != cfg.PasswordFile) {
		return errors.New("password_file must be a clean absolute path")
	}
	if cfg.RcloneConfig != "" && (!filepath.IsAbs(cfg.RcloneConfig) || filepath.Clean(cfg.RcloneConfig) != cfg.RcloneConfig) {
		return errors.New("rclone_config must be a clean absolute path")
	}
	for _, p := range cfg.ExtraProjectDirs {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return fmt.Errorf("extra project directory %q must be a clean absolute path", p)
		}
	}
	for _, p := range cfg.ExcludedProjectDirs {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return fmt.Errorf("excluded project directory %q must be a clean absolute path", p)
		}
	}
	if cfg.Retention.KeepLast < 0 || cfg.Retention.KeepHourly < 0 || cfg.Retention.KeepDaily < 0 || cfg.Retention.KeepWeekly < 0 {
		return errors.New("retention counts must be >= 0")
	}
	return nil
}

func readBackupConfig(bridgeRoot string) (backupConfig, bool, error) {
	path := backupConfigPath(bridgeRoot)
	f, err := openPrivateRegularReadOnly(path, 65536)
	if os.IsNotExist(err) {
		return backupConfig{}, false, nil
	}
	if err != nil {
		return backupConfig{}, false, fmt.Errorf("cannot read backup.json: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65536+1))
	if err != nil || len(data) > 65536 {
		return backupConfig{}, false, errors.New("backup.json exceeds maximum size")
	}
	var cfg backupConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return backupConfig{}, false, fmt.Errorf("invalid backup.json: %w", err)
	}
	if err := validateBackupConfig(cfg); err != nil {
		return backupConfig{}, false, err
	}
	return cfg, true, nil
}

func writeBackupConfig(bridgeRoot string, cfg backupConfig) error {
	if cfg.Version == 0 {
		cfg.Version = backupConfigVersion
	}
	if err := validateBackupConfig(cfg); err != nil {
		return err
	}
	if _, err := ensureBackupDir(bridgeRoot); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(backupConfigPath(bridgeRoot), append(data, '\n'))
}

func readBackupStatus(bridgeRoot string) (backupStatus, error) {
	path := backupStatusPath(bridgeRoot)
	f, err := openPrivateRegularReadOnly(path, 65536)
	if os.IsNotExist(err) {
		return backupStatus{}, nil
	}
	if err != nil {
		return backupStatus{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65536+1))
	if err != nil || len(data) > 65536 {
		return backupStatus{}, errors.New("backup status.json exceeds maximum size")
	}
	var st backupStatus
	if err := json.Unmarshal(data, &st); err != nil {
		return backupStatus{}, err
	}
	return st, nil
}

func writeBackupStatus(bridgeRoot string, st backupStatus) error {
	if _, err := ensureBackupDir(bridgeRoot); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(backupStatusPath(bridgeRoot), append(data, '\n'))
}

// openPrivateRegularReadOnly opens path without following symlinks, rejects FIFOs/devices,
// requires private permissions (no group/other access), and enforces a byte size ceiling.
func openPrivateRegularReadOnly(path string, maxBytes int64) (*os.File, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, errors.New("file changed during open")
	}
	if finfo.Mode().Perm()&0077 != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("private file %q must not grant group or world permissions", filepath.Base(path))
	}
	if maxBytes > 0 && finfo.Size() > maxBytes {
		_ = f.Close()
		return nil, fmt.Errorf("file %q exceeds %d bytes", filepath.Base(path), maxBytes)
	}
	return f, nil
}

// readValidatedPasswordBytes reads a non-empty single-line password from a verified private FD.
func readValidatedPasswordBytes(path string) ([]byte, error) {
	f, err := openPrivateRegularReadOnly(path, 4096)
	if err != nil {
		return nil, fmt.Errorf("password file: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 {
		return nil, errors.New("password file could not be read within 4096 bytes")
	}
	trimmed := bytes.TrimRight(raw, "\r\n")
	if len(bytes.TrimSpace(trimmed)) == 0 {
		return nil, errors.New("repository password cannot be empty")
	}
	if bytes.ContainsAny(trimmed, "\r\n\x00") {
		return nil, errors.New("repository password must be a single line without NUL bytes")
	}
	return append([]byte(nil), trimmed...), nil
}

// stageEphemeralPasswordFile writes validated password bytes to a one-shot 0600 temp file
// so restic never re-opens a user-replaceable path directly.
func stageEphemeralPasswordFile(tempDir string, password []byte) (string, func(), error) {
	trimmed := bytes.TrimRight(password, "\r\n")
	if len(bytes.TrimSpace(trimmed)) == 0 || bytes.ContainsAny(trimmed, "\r\n\x00") {
		return "", nil, errors.New("repository password must be a non-empty single line")
	}
	f, err := os.CreateTemp(tempDir, ".harbor-restic-pw-*")
	if err != nil {
		return "", nil, err
	}
	name := f.Name()
	cleanup := func() { _ = os.Remove(name) }
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		cleanup()
		return "", nil, err
	}
	_, err = f.Write(trimmed)
	if err == nil {
		_, err = f.WriteString("\n")
	}
	if err != nil {
		_ = f.Close()
		cleanup()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return name, cleanup, nil
}
