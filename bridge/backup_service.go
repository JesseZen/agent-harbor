package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

var backupDaemonStatusProvider = func(string) backupDaemonStatus { return backupDaemonStatus{} }

func backupConfigRequired(root string) (backupConfig, error) {
	cfg, ok, err := readBackupConfig(root)
	if err == nil && !ok {
		err = errBackupNotConfigured
	}
	if err == nil {
		err = checkBackupRepository(cfg.Repository)
	}
	if err == nil {
		err = checkBackupStorageLocations(root, cfg, true)
	}
	return cfg, err
}

func checkBackupStorageLocations(root string, cfg backupConfig, resolvePassword bool) error {
	canonical := restoreCanonicalPrefix(root)
	workspace := backupPaths{root}
	workspace.add(canonical)
	managed, canonicalManaged := backupRepoKeyPath(root), ""
	if canonical != "" {
		canonicalManaged = backupRepoKeyPath(canonical)
	}
	password := cfg.PasswordFile
	if resolvePassword {
		password = backupPasswordPath(root, password)
	}
	repo := cfg.Repository
	if isRemoteBackupRepository(repo) {
		repo = ""
	}
	for _, entry := range []struct{ label, path string }{
		{"local repository", repo}, {"password file", password}, {"rclone config", cfg.RcloneConfig},
	} {
		if entry.path == "" {
			continue
		}
		path := filepath.Clean(entry.path)
		resolved := restoreCanonicalPrefix(path)
		if entry.label == "password file" && (path == managed || path == canonicalManaged) &&
			(resolved == "" || resolved == canonicalManaged) {
			continue
		}
		if workspace.overlaps(path) || resolved != "" && workspace.overlaps(resolved) {
			return fmt.Errorf("%s overlaps the Harbor workspace", entry.label)
		}
	}
	return nil
}

func waitBackupLock(ctx context.Context, try func() error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := try(); !errors.Is(err, errBackupBusy) {
			return err
		}
		timer := time.NewTimer(40 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func lockBackupContext(ctx context.Context, root string, nonBlocking bool) (func(), error) {
	if nonBlocking {
		return acquireBackupLock(root, true)
	}
	var unlock func()
	err := waitBackupLock(ctx, func() error {
		var err error
		unlock, err = acquireBackupLock(root, true)
		return err
	})
	return unlock, err
}

func (harborService) BackupOverview(ctx context.Context) (backupOverview, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupOverview{}, err
	}
	overview := backupOverview{BridgeHome: root}
	cfg, configured, err := readBackupConfig(root)
	if err != nil {
		return overview, err
	}
	if configured {
		if err := checkBackupRepository(cfg.Repository); err != nil {
			return overview, err
		}
		overview.Config = &cfg
	}
	overview.Configured = configured
	if profiles, err := readBackupProfiles(root); err == nil {
		overview.WorkspaceID = profiles.WorkspaceID
	} else if !os.IsNotExist(err) {
		return overview, err
	}
	if key, err := openPrivateRegularReadOnly(backupRepoKeyPath(root), 4096); err == nil {
		overview.HasManagedRepoKey = true
		key.Close()
	}
	_, overview.BackendEnvKeys, err = readBackupBackendEnv(root, cfg.Repository)
	if err != nil {
		return overview, err
	}
	overview.Status, err = readBackupStatus(root)
	if err != nil {
		return overview, err
	}
	overview.Daemon = backupDaemonStatusProvider(root)
	overview.Tools = []backupToolStatus{
		backupTool(root, "restic", true),
		backupTool(root, "rclone", strings.HasPrefix(cfg.Repository, "rclone:")),
		backupTool(root, "sqlite3", false),
	}
	if !configured {
		overview.RepositoryNotice = errBackupNotConfigured.Error()
		return overview, nil
	}
	if name, ok, _ := parseBackupPluginRepository(cfg.Repository); ok {
		overview.Tools = append(overview.Tools, resolveBackupPlugin(root, name))
	}
	if err := verifyBackupTarget(cfg); err != nil {
		overview.RepositoryNotice = err.Error()
		return overview, nil
	}
	// Bound the status probe so an unavailable backend cannot hang the CLI/UI.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := newBackupRestic(root, cfg, nil)
	if err == nil {
		err = r.run(ctx, nil, "cat", "config")
	}
	overview.RepositoryReady = err == nil
	if err != nil {
		overview.RepositoryNotice = err.Error()
	}
	return overview, nil
}

func (harborService) BackupInit(ctx context.Context, req backupInitRequest) (backupConfig, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupConfig{}, err
	}
	if err := checkBackupRepository(req.Repository); err != nil {
		return backupConfig{}, err
	}
	if req.PasswordFile != "" && req.PasswordFromStdin != nil {
		return backupConfig{}, errors.New("choose either a password file or a password from stdin")
	}
	unlock, err := lockBackupContext(ctx, root, false)
	if err != nil {
		return backupConfig{}, err
	}
	defer unlock()
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return backupConfig{}, err
	}
	root = canonical

	old, configured, err := readBackupConfig(root)
	if err != nil {
		return backupConfig{}, err
	}
	registry, err := readBackupProfiles(root)
	if os.IsNotExist(err) {
		if err = withProfiles(true, func(*profileRegistry) (bool, error) { return true, nil }); err == nil {
			registry, err = readBackupProfiles(root)
		}
	}
	if err != nil {
		return backupConfig{}, err
	}
	if req.IsolatedS3 {
		req.Repository, err = scopedS3Repository(req.Repository, registry.WorkspaceID)
		if err != nil {
			return backupConfig{}, err
		}
	}
	cfg := defaultBackupConfig()
	if configured {
		cfg = old
	}
	cfg.Repository = req.Repository
	cfg.S3NeedsInit = false
	if old.Repository != cfg.Repository {
		cfg.ParentCheckpoint = nil
	}
	cfg.TargetFilesystemID = ""
	if !configured || old.Repository != req.Repository || req.PasswordFile != "" || req.PasswordFromStdin != nil {
		cfg.PasswordFile = req.PasswordFile
	}
	if !configured || old.Repository != req.Repository || req.RcloneConfig != "" {
		cfg.RcloneConfig = req.RcloneConfig
	}
	cfg.ScheduleMinutes, cfg.IncludeCredentials = req.ScheduleMinutes, req.IncludeCredentials
	if req.IncludeProjects != nil {
		cfg.IncludeProjects = *req.IncludeProjects
	}
	if err := validateBackupConfig(cfg); err != nil {
		return backupConfig{}, err
	}
	if err := checkBackupStorageLocations(root, cfg, req.PasswordFromStdin == nil); err != nil {
		return backupConfig{}, err
	}
	values, before, after, err := req.backendEnv.prepare(root, cfg.Repository, configured && old.Repository != cfg.Repository)
	if err != nil {
		return backupConfig{}, err
	}
	r, err := newBackupResticWithBackendEnv(root, cfg, req.PasswordFromStdin, values)
	if err != nil {
		return backupConfig{}, err
	}
	cfg, writeErr := authorizeBackupWriter(cfg, registry.WorkspaceID, req.AllowNewWriter)
	if writeErr != nil && !req.reviewWriter {
		return backupConfig{}, writeErr
	}
	if req.writerReview != nil && req.writerReview.Repository != cfg.Repository {
		return backupConfig{}, errors.New("backup repository changed; review the repository again")
	}

	if !isRemoteBackupRepository(cfg.Repository) {
		if err := prepareBackupRepositoryPath(cfg.Repository); err != nil {
			return backupConfig{}, err
		}
	}
	snapshots, err := r.snapshots(ctx, backupListOptions{})
	var resticErr backupResticError
	if errors.As(err, &resticErr) && resticErr.code == 10 {
		if req.writerReview != nil {
			return backupConfig{}, err
		}
		if writeErr != nil {
			return backupConfig{}, writeErr
		}
		if err = r.initUnpublishedRepository(ctx); err != nil {
			return backupConfig{}, err
		}
	} else if err != nil {
		return backupConfig{}, err
	}
	foreignWriter := len(snapshots) > 0 && snapshots[0].WorkspaceID != registry.WorkspaceID &&
		(!configured || !old.WriteAuthorized || old.WriterWorkspaceID != registry.WorkspaceID || old.Repository != cfg.Repository)
	if writeErr != nil || foreignWriter && !req.AllowNewWriter {
		if !req.reviewWriter {
			return backupConfig{}, errBackupWriteNotAllowed
		}
		return backupConfig{}, &backupWriterReviewRequired{review: newBackupWriterReview(cfg.Repository, snapshots)}
	}
	if req.writerReview != nil {
		if err := checkBackupWriterReview(*req.writerReview, snapshots); err != nil {
			return backupConfig{}, err
		}
	}
	if !isRemoteBackupRepository(cfg.Repository) {
		cfg.TargetFilesystemID, err = backupRepositoryFilesystem(cfg.Repository, true)
		if err != nil {
			return backupConfig{}, fmt.Errorf("verify initialized local repository: %w", err)
		}
	}
	err = saveBackupConfigWithBackendEnv(root, cfg, before, after, func() error {
		if req.PasswordFromStdin != nil {
			return saveBackupInitConfig(root, cfg, old, r.password)
		}
		return writeBackupConfig(root, cfg)
	})
	if err != nil {
		return backupConfig{}, err
	}
	return cfg, nil
}

func newBackupWriterReview(repo string, snapshots []resticBackupSnapshot) backupWriterReview {
	review := backupWriterReview{Repository: repo}
	if len(snapshots) > 0 {
		review.Latest = snapshots[0].backupSnapshot
	}
	return review
}

func checkBackupWriterReview(expected backupWriterReview, snapshots []resticBackupSnapshot) error {
	current := newBackupWriterReview(expected.Repository, snapshots)
	if current.Latest.ID != expected.Latest.ID {
		return &backupWriterReviewRequired{review: current}
	}
	return nil
}

// The caller holds backup.lock. Readers see a complete backend.env on each
// open. If publishing the configuration fails, restore the previous env
// unless the new configuration is already visible.
func saveBackupConfigWithBackendEnv(root string, cfg backupConfig, before, after []byte, saveConfig func() error) error {
	if after == nil || bytes.Equal(before, after) {
		return saveConfig()
	}
	path := backupBackendEnvPath(root)
	restoreEnv := func() error {
		if before != nil {
			return writeStateFile(path, before)
		}
		err := os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := writeStateFile(path, after); err != nil {
		// A directory sync failure can be reported after the rename.
		if current, readErr := readBackupBackendEnvData(root); readErr == nil && bytes.Equal(current, after) {
			return errors.Join(err, restoreEnv())
		}
		return err
	}
	if err := saveConfig(); err != nil {
		if persisted, ok, readErr := readBackupConfig(root); readErr == nil && ok && reflect.DeepEqual(persisted, cfg) {
			return err
		}
		return errors.Join(err, restoreEnv())
	}
	return nil
}

func saveBackupInitConfig(root string, cfg, previous backupConfig, password []byte) error {
	keyPath := backupRepoKeyPath(root)
	var oldKey []byte
	if previous.Repository != "" && previous.PasswordFile == "" {
		var err error
		oldKey, err = readValidatedPasswordBytes(keyPath)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := writeStateFile(keyPath, backupManagedPasswordBytes(password)); err != nil {
		return err
	}
	if err := writeBackupConfig(root, cfg); err != nil {
		// writeStateFile may report a directory sync error after publishing
		// the new configuration. Restore the old key only when the previous
		// configuration is still visible and depends on it.
		if persisted, ok, readErr := readBackupConfig(root); len(oldKey) > 0 && readErr == nil && ok &&
			persisted.Repository != cfg.Repository && persisted.PasswordFile == "" {
			err = errors.Join(err, writeStateFile(keyPath, backupManagedPasswordBytes(oldKey)))
		}
		return err
	}
	return nil
}

func backupManagedPasswordBytes(password []byte) []byte {
	key := slices.Clone(password)
	if len(key) < 4096 {
		key = append(key, '\n')
	}
	return key
}

func (h harborService) BackupUpdateConfig(update func(*backupConfig) error) (backupConfig, error) {
	return h.backupUpdateConfig(update, nil)
}

func (harborService) backupUpdateConfig(update func(*backupConfig) error, changes backupBackendEnvChanges) (backupConfig, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupConfig{}, err
	}
	unlock, err := acquireBackupLock(root, false)
	if err != nil {
		return backupConfig{}, err
	}
	defer unlock()
	cfg, err := backupConfigRequired(root)
	if err != nil {
		return backupConfig{}, err
	}
	original := cfg
	if err := update(&cfg); err != nil {
		return backupConfig{}, err
	}
	if cfg.Repository != original.Repository || cfg.TargetFilesystemID != original.TargetFilesystemID ||
		cfg.WriterWorkspaceID != original.WriterWorkspaceID || cfg.WriteAuthorized != original.WriteAuthorized {
		return backupConfig{}, errors.New("use backup init or --allow-new-writer to change the repository or its writer")
	}
	if err := checkBackupStorageLocations(root, cfg, true); err != nil {
		return backupConfig{}, err
	}
	if len(changes) == 0 {
		return cfg, writeBackupConfig(root, cfg)
	}
	if err := validateBackupConfig(cfg); err != nil {
		return backupConfig{}, err
	}
	_, before, after, err := changes.prepare(root, cfg.Repository, false)
	if err != nil {
		return backupConfig{}, err
	}
	return cfg, saveBackupConfigWithBackendEnv(root, cfg, before, after, func() error {
		return writeBackupConfig(root, cfg)
	})
}

func authorizeBackupWriter(cfg backupConfig, workspaceID string, allow bool) (backupConfig, error) {
	if target, scoped, err := parseWorkspaceS3(cfg.Repository); err != nil {
		return cfg, err
	} else if scoped && target.instanceID != workspaceID {
		return cfg, errors.New("isolated S3 repository belongs to another workspace instance")
	}
	if !allow && (!cfg.WriteAuthorized || cfg.WriterWorkspaceID != "" && cfg.WriterWorkspaceID != workspaceID) {
		return cfg, errBackupWriteNotAllowed
	}
	cfg.WriteAuthorized, cfg.WriterWorkspaceID = true, workspaceID
	return cfg, nil
}

func (harborService) BackupRun(ctx context.Context, opts backupRunOptions) (backupRunResult, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupRunResult{}, err
	}
	unlock, err := lockBackupContext(ctx, root, opts.NonBlocking)
	if opts.NonBlocking && errors.Is(err, errBackupBusy) {
		return backupRunResult{Skipped: true, SkipReason: "busy", Trigger: opts.Trigger}, nil
	}
	if err != nil {
		return backupRunResult{}, err
	}
	defer unlock()
	return backupRunLocked(ctx, root, opts)
}

// backupRunLocked also serves a rollback that already holds backup.lock.
func backupRunLocked(ctx context.Context, root string, opts backupRunOptions) (result backupRunResult, runErr error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return result, err
	}
	cfg, err := backupConfigRequired(root)
	if err != nil {
		return result, err
	}
	if opts.operationID != "" && (!validID(opts.operationID) || opts.operationRepo != cfg.Repository) {
		return result, errors.New("backup operation repository changed or operation ID is invalid")
	}
	if opts.Trigger == "" {
		opts.Trigger = backupTriggerManual
	}
	switch opts.Trigger {
	case backupTriggerManual, backupTriggerSchedule, backupTriggerStop, backupTriggerPreUpdate, backupTriggerPreRollback:
	default:
		return result, errors.New("invalid backup trigger")
	}
	for _, tag := range opts.ExtraTags {
		if tag == "" || strings.TrimSpace(tag) != tag || strings.ContainsAny(tag, ",\r\n\x00") ||
			tag == backupTagNamespace || tag == backupTagComplete || tag == backupTagPending ||
			strings.HasPrefix(tag, "ws:") || strings.HasPrefix(tag, "trigger:") {
			return result, errors.New("invalid or reserved backup tag")
		}
	}

	if target, scoped, err := parseWorkspaceS3(cfg.Repository); err != nil {
		return result, err
	} else if scoped {
		if (opts.Trigger == backupTriggerSchedule || opts.Trigger == backupTriggerStop || opts.Trigger == backupTriggerPreUpdate) && opts.operationID == "" {
			return result, errors.New("isolated S3 automatic backups must run in the workspace service")
		}
		registry, err := readBackupProfiles(root)
		if err != nil {
			return result, err
		}
		if target.instanceID != registry.WorkspaceID {
			return result, errors.New("isolated S3 repository belongs to another workspace instance")
		}
	}
	reviewPending := opts.writerReview != nil && opts.operationCandidate == nil
	var r backupRestic
	if reviewPending {
		if opts.writerReview.Repository != cfg.Repository {
			return result, errors.New("backup repository changed; go back and refresh")
		}
		if err := verifyBackupTarget(cfg); err != nil {
			return result, err
		}
		r, err = newBackupResticWithCallerEnv(root, cfg, nil, opts.s3Environment)
		if err != nil {
			return result, err
		}
		snapshots, err := r.snapshots(ctx, backupListOptions{})
		if err != nil {
			return result, err
		}
		if err := checkBackupWriterReview(*opts.writerReview, snapshots); err != nil {
			return result, err
		}
	}

	started := time.Now().UTC()
	result.CreatedAt, result.Trigger = started, opts.Trigger
	status, err := readBackupStatus(root)
	if err != nil {
		return result, err
	}
	status.LastAttemptAt, status.LastTrigger, status.LastState = &started, opts.Trigger, "running"
	status.LastError = ""
	status.LastDurationMS, status.LastBytesAdded, status.LastFilesTotal, status.LastWarnings = 0, 0, 0, nil
	if err := writeBackupStatus(root, status); err != nil {
		return result, err
	}
	defer func() {
		result.DurationMS = time.Since(started).Milliseconds()
		status.LastDurationMS, status.LastWarnings = result.DurationMS, result.Warnings
		switch {
		case result.SnapshotID != "":
			now := time.Now().UTC()
			status.LastSuccessAt, status.LastSnapshotID, status.LastState = &now, result.SnapshotID, "ok"
			status.LastBytesAdded, status.LastFilesTotal = result.BytesAdded, result.FilesTotal
		case result.Skipped:
			status.LastState = result.SkipReason
		case runErr != nil:
			status.LastState = "error"
		}
		if runErr != nil {
			status.LastError = runErr.Error()
		}
		if err := writeBackupStatus(root, status); runErr == nil {
			runErr = err
		}
	}()
	if !cfg.WriteAuthorized && !opts.AllowNewWriter {
		return result, errBackupWriteNotAllowed
	}
	if !reviewPending {
		if err := verifyBackupTarget(cfg); err != nil {
			if opts.Trigger == backupTriggerSchedule || opts.Trigger == backupTriggerStop {
				result.Skipped, result.SkipReason = true, "skipped_unmounted"
				return result, nil
			}
			return result, err
		}
		r, err = newBackupResticWithCallerEnv(root, cfg, nil, opts.s3Environment)
		if err != nil {
			return result, err
		}
	}
	if r.s3Receipts != nil && cfg.S3NeedsInit {
		if err := ensureWorkspaceS3Destination(ctx, root, &cfg, &r); err != nil {
			return result, err
		}
	}
	if opts.operationCandidate != nil {
		if err := r.publishWorkspaceBackupCandidate(ctx, opts.operationID, *opts.operationCandidate, false); err != nil {
			return result, err
		}
		result = *opts.operationCandidate
		runErr = finishBackupRun(ctx, root, cfg, r, opts, &result)
		return result, runErr
	}
	manifest := backupManifest{
		Version: backupManifestVersion, CreatedAt: started, Trigger: opts.Trigger, BackupOperationID: opts.operationID,
		IncludeCredentials: cfg.IncludeCredentials, IncludeProjects: cfg.IncludeProjects || opts.forceProjects,
		IncludeSharedSkills: cfg.IncludeSharedSkills, IncludeExistingClients: cfg.IncludeExistingClients,
	}
	cleanup, err := stageBackup(ctx, root, cfg, opts, &manifest)
	defer cleanup()
	if err != nil {
		return result, err
	}
	result.Warnings, result.SessionsCount, result.ProjectsCount = manifest.Warnings, manifest.SessionsCount, len(manifest.Projects)
	workspaceTag := "ws:" + manifest.SourceWorkspaceID
	args := []string{"--json", "--tag", backupTagNamespace, "--tag", backupTagPending, "--tag", "trigger:" + opts.Trigger, "--tag", workspaceTag}
	for _, tag := range opts.ExtraTags {
		args = append(args, "--tag", tag)
	}
	snapshots, err := r.snapshots(ctx, backupListOptions{})
	if err != nil {
		return result, err
	}
	if opts.writerReview != nil {
		if err := checkBackupWriterReview(*opts.writerReview, snapshots); err != nil {
			return result, err
		}
	}
	// The staging root is fixed across runs. Prefer the previous complete
	// snapshot from this workspace when project file membership changes.
	if r.s3Receipts != nil {
		manifest.LogicalWorkspaceID = r.s3Receipts.target.logicalID
		manifest.ParentCheckpoint = cfg.ParentCheckpoint
	}
	for _, snapshot := range snapshots {
		if snapshot.WorkspaceID == manifest.SourceWorkspaceID {
			args = append(args, "--parent", snapshot.ID)
			if r.s3Receipts != nil {
				manifest.ParentCheckpoint = &workspaceCheckpointRef{InstanceID: snapshot.WorkspaceID, SnapshotID: snapshot.ID}
			}
			break
		}
	}
	if r.s3Receipts != nil {
		if err := writeBackupStageJSON(filepath.Join(manifest.StageHarborPath, "manifest.json"), manifest); err != nil {
			return result, err
		}
	}
	args = append(args, backupStageDir(root))
	var summary struct {
		Type           string `json:"message_type"`
		ID             string `json:"snapshot_id"`
		BytesAdded     int64  `json:"data_added"`
		FilesProcessed int    `json:"total_files_processed"`
	}
	if err := r.run(ctx, func(out io.Reader) error {
		return readBackupJSONLines(out, func(data json.RawMessage) error {
			var event struct {
				Type string `json:"message_type"`
			}
			if json.Unmarshal(data, &event) != nil {
				return errors.New("invalid JSON from restic backup")
			}
			if event.Type == "summary" && json.Unmarshal(data, &summary) != nil {
				return errors.New("invalid restic backup summary")
			}
			return nil
		})
	}, "backup", args...); err != nil {
		return result, err
	}
	if summary.Type != "summary" || !validBackupSnapshotID(summary.ID) {
		return result, errors.New("restic backup did not return a full snapshot ID")
	}
	manifestPath, err := r.snapshotContents(ctx, summary.ID, &manifest)
	if err != nil {
		return result, err
	}
	stored, err := r.dumpManifest(ctx, summary.ID, manifestPath, manifest.SourceWorkspaceID)
	if err != nil {
		return result, err
	}
	// Compare the serialized manifests so omitted empty fields have the same
	// representation in the staged record and the decoded repository copy.
	stagedJSON, err := verifiedBackupManifestJSON(manifest, stored)
	if err != nil {
		return result, err
	}
	if r.s3Receipts != nil {
		if opts.operationID != "" {
			candidate := result
			candidate.SnapshotID, candidate.ShortID = summary.ID, summary.ID[:8]
			candidate.BytesAdded, candidate.FilesTotal, candidate.Manifest = summary.BytesAdded, summary.FilesProcessed, &manifest
			if err := saveWorkspaceBackupCandidate(root, opts.operationID, candidate); err != nil {
				return result, err
			}
		}
		receipt := r.s3Receipts.receipt(summary.ID, manifest, stagedJSON)
		if err := r.s3Receipts.publish(ctx, receipt); err != nil {
			return result, err
		}
		result.SnapshotID, result.ShortID = summary.ID, summary.ID[:8]
	} else {
		if err := r.run(ctx, nil, "tag", "--add", backupTagComplete, "--remove", backupTagPending, summary.ID); err != nil {
			return result, err
		}
		// Restic rewrites the snapshot object when tags change, assigning a new ID.
		snapshots, err = r.snapshots(ctx, backupListOptions{})
		if err != nil {
			return result, err
		}
		for _, snapshot := range snapshots {
			if snapshot.WorkspaceID == manifest.SourceWorkspaceID &&
				(snapshot.Original == summary.ID || snapshot.ID == summary.ID) {
				result.SnapshotID, result.ShortID = snapshot.ID, snapshot.ShortID
				break
			}
		}
		if result.SnapshotID == "" {
			return result, errors.New("restic did not publish a completed snapshot ID")
		}
	}
	result.BytesAdded, result.FilesTotal, result.Manifest = summary.BytesAdded, summary.FilesProcessed, &manifest
	runErr = finishBackupRun(ctx, root, cfg, r, opts, &result)
	return result, runErr
}

func verifiedBackupManifestJSON(staged, stored backupManifest) ([]byte, error) {
	stagedJSON, err := json.Marshal(staged)
	if err != nil {
		return nil, err
	}
	storedJSON, err := json.Marshal(stored)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(stagedJSON, storedJSON) {
		return nil, errors.New("uploaded workspace manifest differs from the staged checkpoint")
	}
	return stagedJSON, nil
}

func finishBackupRun(ctx context.Context, root string, cfg backupConfig, r backupRestic, opts backupRunOptions, result *backupRunResult) error {
	workspace := result.Manifest.SourceWorkspaceID
	if !cfg.WriteAuthorized || cfg.WriterWorkspaceID != workspace {
		var err error
		cfg, err = authorizeBackupWriter(cfg, workspace, true)
		if err != nil {
			return err
		}
		if err := writeBackupConfig(root, cfg); err != nil {
			return err
		}
	}
	if opts.Prune {
		if err := verifyBackupTarget(cfg); err != nil {
			return err
		}
		pruned, err := r.prune(ctx, cfg.Retention, workspace, false)
		result.PrunedCount = pruned.RemovedCount
		return err
	}
	return nil
}

type resticBackupSnapshot struct {
	backupSnapshot
	Original string `json:"original"`
}

func validBackupSnapshotID(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (r backupRestic) snapshots(ctx context.Context, opts backupListOptions) ([]resticBackupSnapshot, error) {
	args := []string{"--json"}
	if opts.noLock && !isRemoteBackupRepository(r.repository) {
		args = append(args, "--no-lock")
	}
	if !opts.IncludeIncomplete {
		tag := backupTagComplete
		if r.s3Receipts != nil {
			tag = backupTagNamespace
		}
		args = append(args, "--tag", tag)
	}
	var snapshots []resticBackupSnapshot
	if err := r.readJSON(ctx, &snapshots, "snapshots", args...); err != nil {
		if r.s3NeedsInit && isResticMissingRepository(err) {
			return nil, nil
		}
		return nil, err
	}
	var published map[string]bool
	if r.s3Receipts != nil && len(snapshots) != 0 {
		var err error
		published, err = r.s3Receipts.completed(ctx)
		if err != nil {
			return nil, err
		}
	}
	snapshots = slices.DeleteFunc(snapshots, func(s resticBackupSnapshot) bool {
		return !validBackupSnapshotID(s.ID)
	})
	for i := range snapshots {
		s := &snapshots[i]
		s.ShortID = s.ID[:8]
		s.Complete = slices.Contains(s.Tags, backupTagComplete) && !slices.Contains(s.Tags, backupTagPending)
		for _, tag := range s.Tags {
			if ws, ok := strings.CutPrefix(tag, "ws:"); ok {
				s.WorkspaceID = ws
			}
			if trigger, ok := strings.CutPrefix(tag, "trigger:"); ok {
				s.Trigger = trigger
			}
		}
		if r.s3Receipts != nil {
			s.Complete = published[s.ID] && s.WorkspaceID == r.s3Receipts.target.instanceID &&
				slices.Contains(s.Tags, backupTagNamespace)
		}
	}
	if !opts.IncludeIncomplete {
		snapshots = slices.DeleteFunc(snapshots, func(s resticBackupSnapshot) bool { return !s.Complete })
	}
	sortBackupSnapshots(snapshots)
	return snapshots, nil
}

func sortBackupSnapshots(snapshots []resticBackupSnapshot) {
	slices.SortFunc(snapshots, func(a, b resticBackupSnapshot) int {
		if cmp := b.Time.Compare(a.Time); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
}

func backupReader(opts backupListOptions) (backupRestic, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupRestic{}, err
	}
	if opts.PasswordFromStdin != nil && opts.PasswordFile != "" {
		return backupRestic{}, errors.New("choose either a password file or a password from stdin")
	}
	for _, path := range []string{opts.PasswordFile, opts.RcloneConfig} {
		if path != "" && (!filepath.IsAbs(path) || filepath.Clean(path) != path) {
			return backupRestic{}, errors.New("password and rclone configuration paths must be clean absolute paths")
		}
	}
	cfg, configured, err := readBackupConfig(root)
	if err != nil {
		return backupRestic{}, err
	}
	if opts.Repository == "" && !configured {
		return backupRestic{}, errBackupNotConfigured
	}
	useSavedEnv := opts.Repository == "" || opts.Repository == cfg.Repository
	cfg = selectBackupReadConfig(cfg, opts)
	if err := checkBackupRepository(cfg.Repository); err != nil {
		return backupRestic{}, err
	}
	if err := verifyBackupTarget(cfg); err != nil {
		return backupRestic{}, err
	}
	values := make(map[string]string)
	if useSavedEnv {
		values, _, err = readBackupBackendEnv(root, cfg.Repository)
		if err != nil {
			return backupRestic{}, err
		}
	}
	if name, _, _ := parseBackupPluginRepository(cfg.Repository); name == "oci" && opts.OCITokenFile != "" {
		values["OCI_TOKEN_FILE"] = opts.OCITokenFile
	}
	return newBackupResticWithEnv(root, cfg, opts.PasswordFromStdin, values, opts.s3Environment)
}

func selectBackupReadConfig(cfg backupConfig, opts backupListOptions) backupConfig {
	if opts.Repository != "" && opts.Repository != cfg.Repository {
		cfg = backupConfig{Repository: opts.Repository}
	}
	if opts.PasswordFile != "" {
		cfg.PasswordFile = opts.PasswordFile
	}
	if opts.RcloneConfig != "" {
		cfg.RcloneConfig = opts.RcloneConfig
	}
	return cfg
}

func (harborService) BackupSnapshots(ctx context.Context, opts backupListOptions) ([]backupSnapshot, error) {
	if opts.Limit < 0 {
		return nil, errors.New("snapshot limit must be nonnegative")
	}
	r, err := backupReader(opts)
	if err != nil {
		return nil, err
	}
	var raw []resticBackupSnapshot
	if opts.WorkspaceHistory {
		if opts.IncludeIncomplete {
			return nil, errors.New("workspace history lists completed checkpoints only")
		}
		raw, err = r.workspaceHistory(ctx)
	} else {
		raw, err = r.snapshots(ctx, opts)
	}
	if err != nil {
		return nil, err
	}
	if opts.Limit > 0 && len(raw) > opts.Limit {
		raw = raw[:opts.Limit]
	}
	snapshots := make([]backupSnapshot, 0, len(raw))
	for _, s := range raw {
		snapshots = append(snapshots, s.backupSnapshot)
	}
	return snapshots, nil
}

func (r freshRestoreRequest) options(dryRun bool) restoreOptions {
	opts := restoreOptions{
		Snapshot: r.SnapshotID, Repository: r.Repository, PasswordFile: r.PasswordFile,
		PasswordFromStdin: r.PasswordFromStdin, SavePassword: r.SavePassword,
		RcloneConfig: r.RcloneConfig, OCITokenFile: r.OCITokenFile, SaveOCITokenFile: r.SaveOCITokenFile,
		MapDirs: r.MapDirs, HarborOnly: r.HarborOnly, OverwriteProjects: r.OverwriteProjects,
		ProjectsRoot: r.ProjectsRoot, OverwriteShared: r.OverwriteShared, StopRunning: r.StopRunning,
		RequireCrossHost: r.Mode == "", DryRun: dryRun, Confirmed: !dryRun, expectedFreshProjects: r.ExpectedProjectTargets,
		SkipPreSnapshot: r.SkipPreSnapshot, rollbackBackupRepository: r.RollbackBackupRepository,
		s3Environment: r.s3Environment,
	}
	if replacement := r.Replacement; replacement != nil {
		opts.ReplaceCurrentWorkspace, opts.StopRunning = true, true
		opts.ExpectedTargetWorkspaceID, opts.ReplacementJobID = replacement.TargetWorkspaceID, replacement.JobID
		opts.ExpectedStopSessionIDs, opts.ExpectedStopManagedMagpie = replacement.ExpectedStopSessionIDs, replacement.StopManagedMagpie
		opts.RestoreProjectsToNewDirs, opts.OverwriteProjects = replacement.RestoreProjects, replacement.OverwriteProjects
		opts.MapDirs, opts.ExpectedProjectTargets = replacement.ProjectTargets, replacement.ProjectTargets
	}
	return opts
}

func (h harborService) PreviewFreshRestore(req freshRestoreRequest) (freshRestorePreview, error) {
	opts := req.options(true)
	opts.expectedFreshProjects = nil
	result, err := h.RestoreWorkspace(context.Background(), opts)
	preview := freshRestorePreview{restoreResult: result}
	if err == nil {
		preview.SuggestedProjectTargets = replaceProjectDirectories(nil, *result.Manifest, result.SnapshotID)
	}
	return preview, err
}

func (r backupRestic) resolveSnapshot(ctx context.Context, ref string) (backupSnapshot, error) {
	snapshots, err := r.snapshots(ctx, backupListOptions{})
	if err != nil {
		return backupSnapshot{}, err
	}
	if ref == "latest" && len(snapshots) > 0 {
		return snapshots[0].backupSnapshot, nil
	}
	var found backupSnapshot
	if ref != "" && ref != "latest" {
		ref = strings.ToLower(ref)
		for _, s := range snapshots {
			if !strings.HasPrefix(s.ID, ref) {
				continue
			}
			if found.ID != "" {
				return backupSnapshot{}, errors.New("snapshot ID is ambiguous; provide a longer ID")
			}
			found = s.backupSnapshot
		}
	}
	if found.ID == "" {
		return found, errors.New("no completed Harbor snapshot matches the requested ID")
	}
	return found, nil
}

func readBackupJSONLines(out io.Reader, handle func(json.RawMessage) error) error {
	decoder := json.NewDecoder(out)
	for {
		var event json.RawMessage
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errors.New("invalid JSON stream from restic")
		}
		if err := handle(event); err != nil {
			return err
		}
	}
}

const backupManifestSuffix = "/backup/stage/harbor/manifest.json"

func (r backupRestic) snapshotContents(ctx context.Context, id string, staged *backupManifest) (string, error) {
	var path, expected, projectRoot string
	var listedRoots []string
	counts := map[string]int{}
	args := []string{"--json", id}
	if staged != nil {
		expected = filepath.Join(staged.StageHarborPath, "manifest.json")
		args = append(args, expected)
		if len(staged.Projects) > 0 {
			projectRoot = filepath.Join(filepath.Dir(staged.StageHarborPath), "projects")
			args = append(args, "--recursive", projectRoot)
		}
	}
	err := r.run(ctx, func(out io.Reader) error {
		return readBackupJSONLines(out, func(data json.RawMessage) error {
			var node struct {
				Path       string   `json:"path"`
				Type       string   `json:"type"`
				Message    string   `json:"message_type"`
				StructType string   `json:"struct_type"`
				Paths      []string `json:"paths"`
			}
			if json.Unmarshal(data, &node) != nil {
				return errors.New("invalid entry from restic ls")
			}
			if node.Message == "snapshot" || node.StructType == "snapshot" {
				listedRoots = node.Paths
				return nil
			}
			if projectRoot != "" && (node.Type == "file" || node.Type == "symlink") {
				if rel, ok := strings.CutPrefix(node.Path, projectRoot+"/"); ok {
					projectID, _, _ := strings.Cut(rel, "/")
					counts[projectID]++
				}
			}
			if node.Type != "file" || !filepath.IsAbs(node.Path) || filepath.Clean(node.Path) != node.Path ||
				!strings.HasSuffix(node.Path, backupManifestSuffix) || expected != "" && expected != node.Path {
				return nil
			}
			if expected == "" && len(listedRoots) > 0 {
				harborDir := filepath.Dir(node.Path)
				if !slices.Contains(listedRoots, harborDir) && !slices.Contains(listedRoots, filepath.Dir(harborDir)) {
					return nil
				}
			}
			if path != "" && path != node.Path {
				return errors.New("snapshot contains multiple Harbor manifests")
			}
			path = node.Path
			return nil
		})
	}, "ls", args...)
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", errors.New("snapshot is missing its Harbor manifest")
	}
	if staged != nil {
		for _, project := range staged.Projects {
			if count := counts[project.ID]; count != project.FileCount {
				return "", fmt.Errorf("snapshot project %s has %d files; staged %d", project.OriginalPath, count, project.FileCount)
			}
			delete(counts, project.ID)
		}
		if len(counts) != 0 {
			return "", errors.New("snapshot contains unexpected staged project files")
		}
	}
	return path, nil
}

func decodeBackupManifest(out io.Reader, path, workspace string) (backupManifest, error) {
	var m backupManifest
	decoder := json.NewDecoder(out)
	if err := decoder.Decode(&m); err != nil {
		return m, errors.New("invalid Harbor backup manifest JSON")
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return m, errors.New("invalid data after Harbor backup manifest")
	}
	if m.Version != backupManifestVersion || !validSessionCheckpointManifest(m) ||
		m.BackupOperationID != "" && !validID(m.BackupOperationID) || !filepath.IsAbs(m.SourceBridgeHome) ||
		filepath.Clean(m.SourceBridgeHome) != m.SourceBridgeHome ||
		m.StageHarborPath != backupStageHarborDir(m.SourceBridgeHome) ||
		filepath.Join(m.StageHarborPath, "manifest.json") != path || !validID(m.SourceWorkspaceID) ||
		workspace != "" && m.SourceWorkspaceID != workspace {
		return m, errors.New("invalid Harbor backup manifest version, paths or workspace identity")
	}
	return m, validateWorkspaceProjectBindings(m)
}

func (r backupRestic) dumpManifest(ctx context.Context, id, path, workspace string) (m backupManifest, err error) {
	err = r.run(ctx, func(out io.Reader) error {
		var decodeErr error
		m, decodeErr = decodeBackupManifest(out, path, workspace)
		return decodeErr
	}, "dump", id, path)
	return m, err
}

func (harborService) BackupReadManifest(ctx context.Context, snapshot string, opts backupListOptions) (backupManifest, string, error) {
	r, err := backupReader(opts)
	if err != nil {
		return backupManifest{}, "", err
	}
	resolved, err := r.resolveSnapshot(ctx, snapshot)
	if err != nil {
		return backupManifest{}, "", err
	}
	path, err := r.snapshotContents(ctx, resolved.ID, nil)
	if err != nil {
		return backupManifest{}, "", err
	}
	m, err := r.dumpManifest(ctx, resolved.ID, path, resolved.WorkspaceID)
	if err != nil {
		return backupManifest{}, "", err
	}
	if err := r.verifyWorkspaceS3Manifest(ctx, resolved.ID, m); err != nil {
		return backupManifest{}, "", err
	}
	return m, resolved.ID, nil
}

func (harborService) BackupExtractSnapshot(ctx context.Context, snapshot, extractDir string, opts backupListOptions) (backupManifest, string, error) {
	r, err := backupReader(opts)
	if err != nil {
		return backupManifest{}, "", err
	}
	resolved, err := r.resolveSnapshot(ctx, snapshot)
	if err != nil {
		return backupManifest{}, "", err
	}
	path, err := r.snapshotContents(ctx, resolved.ID, nil)
	if err != nil {
		return backupManifest{}, "", err
	}
	if !filepath.IsAbs(extractDir) || filepath.Clean(extractDir) != extractDir {
		return backupManifest{}, "", errors.New("snapshot extraction directory must be a clean absolute path")
	}
	if !isRemoteBackupRepository(r.repository) && (backupPaths{r.repository}).overlaps(extractDir) {
		return backupManifest{}, "", errors.New("snapshot extraction directory overlaps the backup repository")
	}
	if info, err := os.Lstat(extractDir); os.IsNotExist(err) {
		parent, _, _, err := openVerifiedDirectory(filepath.Dir(extractDir), false)
		if err != nil {
			return backupManifest{}, "", err
		}
		parent.Close()
		if err := os.Mkdir(extractDir, 0700); err != nil {
			return backupManifest{}, "", err
		}
	} else if err != nil || !info.IsDir() {
		return backupManifest{}, "", errors.New("snapshot extraction target must be a directory")
	}
	target, _, _, err := openVerifiedDirectory(extractDir, false)
	if err != nil {
		return backupManifest{}, "", err
	}
	defer target.Close()
	if _, err := target.ReadDir(1); !errors.Is(err, io.EOF) {
		return backupManifest{}, "", errors.New("snapshot extraction target must be empty")
	}
	if err := r.run(ctx, nil, "restore", resolved.ID, "--target", extractDir); err != nil {
		return backupManifest{}, "", err
	}
	local := filepath.Join(extractDir, strings.TrimPrefix(path, "/"))
	dir, _, _, err := openVerifiedDirectory(filepath.Dir(local), false)
	if err != nil {
		return backupManifest{}, "", err
	}
	defer dir.Close()
	f, err := openBackupRegular(local)
	if err != nil {
		return backupManifest{}, "", err
	}
	defer f.Close()
	m, err := decodeBackupManifest(f, path, resolved.WorkspaceID)
	if err != nil {
		return backupManifest{}, "", err
	}
	if err := r.verifyWorkspaceS3Manifest(ctx, resolved.ID, m); err != nil {
		return backupManifest{}, "", err
	}
	return m, resolved.ID, nil
}

func (harborService) BackupPrune(ctx context.Context, opts backupPruneOptions) (backupPruneResult, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupPruneResult{}, err
	}
	unlock, err := lockBackupContext(ctx, root, false)
	if err != nil {
		return backupPruneResult{}, err
	}
	defer unlock()
	cfg, err := backupConfigRequired(root)
	if err != nil {
		return backupPruneResult{}, err
	}
	if err := verifyBackupTarget(cfg); err != nil {
		return backupPruneResult{}, err
	}
	registry, err := readBackupProfiles(root)
	if err != nil {
		return backupPruneResult{}, err
	}
	authorized, err := authorizeBackupWriter(cfg, registry.WorkspaceID, opts.AllowNewWriter)
	if err != nil {
		return backupPruneResult{}, err
	}
	r, err := newBackupRestic(root, cfg, nil)
	if err != nil {
		return backupPruneResult{}, err
	}
	result, err := r.prune(ctx, cfg.Retention, registry.WorkspaceID, opts.DryRun)
	if err == nil && !opts.DryRun && (cfg.WriteAuthorized != authorized.WriteAuthorized || cfg.WriterWorkspaceID != authorized.WriterWorkspaceID) {
		err = writeBackupConfig(root, authorized)
	}
	return result, err
}

func (r backupRestic) prune(ctx context.Context, retention backupRetention, workspace string, dryRun bool) (backupPruneResult, error) {
	result := backupPruneResult{DryRun: dryRun, RemovedIDs: []string{}}
	if r.s3Receipts != nil {
		return r.pruneWorkspaceS3(ctx, retention, workspace, dryRun)
	}
	// Repeated --tag filters broaden a restic forget policy (OR). A single
	// comma-separated list limits removal to our completed workspace snapshots.
	args := []string{"--json", "--tag", backupTagComplete + ",ws:" + workspace, "--group-by", "tags", "--prune"}
	if dryRun {
		args = append(args, "--dry-run")
		if isRemoteBackupRepository(r.repository) {
			args = append(args, "--no-lock")
		}
	}
	haveRetention := false
	for _, keep := range []struct {
		option string
		count  int
	}{
		{"--keep-last", retention.KeepLast}, {"--keep-hourly", retention.KeepHourly},
		{"--keep-daily", retention.KeepDaily}, {"--keep-weekly", retention.KeepWeekly},
	} {
		if keep.count > 0 {
			haveRetention = true
			args = append(args, keep.option, strconv.Itoa(keep.count))
		}
	}
	if !haveRetention {
		return result, errors.New("set at least one backup retention count before pruning")
	}
	var groups []struct {
		Remove []resticBackupSnapshot `json:"remove"`
	}
	if err := r.readJSON(ctx, &groups, "forget", args...); err != nil {
		return result, err
	}
	for _, group := range groups {
		for _, s := range group.Remove {
			if validBackupSnapshotID(s.ID) {
				result.RemovedIDs = append(result.RemovedIDs, s.ID)
			}
		}
	}
	slices.Sort(result.RemovedIDs)
	result.RemovedCount = len(result.RemovedIDs)
	return result, nil
}

func maybeRunStopBackupHook() {
	if os.Getenv(suppressBackupHookEnv) == "1" {
		return
	}
	root, err := bridgeHome()
	if err != nil {
		return
	}
	cfg, ok, err := readBackupConfig(root)
	if err != nil || !ok || !lifecycleBackupEnabled(cfg, backupTriggerStop) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopBackupBudget)
	defer cancel()
	_, _ = runLifecycleBackup(ctx, root, cfg, backupTriggerStop)
}

func maybeRunPreUpdateBackup() error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	cfg, configured, err := readBackupConfig(root)
	if err != nil || !configured || !lifecycleBackupEnabled(cfg, backupTriggerPreUpdate) {
		return err
	}
	result, err := runLifecycleBackup(context.Background(), root, cfg, backupTriggerPreUpdate)
	if err == nil && !validRestoreSnapshotID(result.SnapshotID) && result.SkipReason != "backup_disabled" {
		err = errors.New("pre-update backup did not produce a complete snapshot")
	}
	return err
}
