package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	restoreRollback  = "rollback"
	restoreCrossHost = "cross_host_restore"
	restoreReplace   = "replace_current_workspace"
)

var restoreReadManifestHook = func(ctx context.Context, snapshot string, opts backupListOptions) (backupManifest, string, error) {
	return backupManifest{}, "", errors.New("backup manifest reader is unavailable")
}

// The extractor uses restic's target layout, preserving absolute snapshot paths
// relative to extractDir, and returns the verified complete snapshot's manifest.
var restoreExtractSnapshotHook = func(ctx context.Context, snapshot, extractDir string, opts backupListOptions) (backupManifest, string, error) {
	return backupManifest{}, "", errors.New("backup snapshot extractor is unavailable")
}

// The caller holds backup.lock. Wire this to the lock-held backup path, which
// returns an ID only once the pre-rollback snapshot is marked complete.
var restorePreRollbackHook = func(ctx context.Context, opts restoreOptions, projects []restoreOverlay) (backupRunResult, error) {
	return backupRunResult{}, errors.New("pre-rollback backup is unavailable")
}

var restoreStopReviewedHook = (harborService).stopForRestoreExpected
var restoreStopSessionsHook = (harborService).restoreStopSessions

type restoreTarget struct {
	mode, workspaceID string
	initial           map[string]bool
	freshShell        bool
}

func (h harborService) RestoreWorkspace(ctx context.Context, opts restoreOptions) (result restoreResult, err error) {
	root, err := bridgeHome()
	if err != nil {
		return result, err
	}
	if err := restoreCheckPath(root); err != nil {
		return result, err
	}
	if err := restoreCheckPath(backupRootDir(root)); err != nil {
		return result, err
	}
	if !opts.DryRun && !opts.RequireCrossHost {
		if err := recoverRollbackStageIfPresent(ctx, root); err != nil {
			return result, err
		}
		if err := recoverWorkspaceReplacementStage(ctx, root); err != nil {
			return result, err
		}
		if _, err := os.Lstat(freshRestoreStageDir(root)); !os.IsNotExist(err) {
			if err != nil {
				return result, err
			}
			return result, errors.New("finish recovering the first-run restore before restoring again")
		}
		if err := recoverReplaceRestoreStageIfPresent(ctx, root); err != nil {
			return result, err
		}
	}
	if opts.Snapshot == "" {
		opts.Snapshot = "latest"
	}
	opts.Snapshot = strings.ToLower(opts.Snapshot)
	if err := validateRestoreOptions(opts); err != nil {
		return result, err
	}
	if _, err := restoreLocalBackupConfig(root, "", opts); err != nil {
		return result, err
	}
	list := backupListOptions{
		Repository: opts.Repository, PasswordFile: opts.PasswordFile, PasswordFromStdin: opts.PasswordFromStdin,
		RcloneConfig: opts.RcloneConfig, OCITokenFile: opts.OCITokenFile,
		s3Environment: opts.s3Environment,
	}
	manifest, id, err := restoreReadManifestHook(ctx, opts.Snapshot, list)
	if err != nil {
		return result, err
	}
	if err := validateRestoreManifest(manifest, id); err != nil {
		return result, err
	}
	if opts.freshJobID != "" && id != opts.Snapshot {
		return result, errors.New("snapshot changed after preview; preview the restore again")
	}
	result = restoreResult{
		DryRun: opts.DryRun, SnapshotID: id, ShortID: id[:8], SourceWorkspaceID: manifest.SourceWorkspaceID,
		TargetBridgeHome: root, Manifest: &manifest, ReboundProfiles: len(manifest.Profiles),
		RestoredSessions: manifest.SessionsCount, Warnings: append([]string(nil), manifest.Warnings...),
	}

	// Plan before touching the target, including for unconfirmed invocations.
	target, err := classifyRestoreTargetMode(root, manifest, nil, opts.ReplaceCurrentWorkspace)
	if err != nil {
		return result, err
	}
	if opts.RequireCrossHost {
		if !target.freshShell || target.mode != restoreCrossHost {
			return result, errFreshRestoreTarget
		}
		if opts.freshTargetWorkspaceID != "" && target.workspaceID != opts.freshPreparedWorkspaceID {
			return result, errors.New("restore workspace identity changed after submission; review the target again")
		}
		result.Repository, result.SourceHostname = opts.Repository, manifest.Hostname
		result.HasSavedCredentials = manifest.IncludeCredentials
	}
	if opts.freshJobID != "" && !opts.RequireCrossHost {
		if target.workspaceID != opts.freshTargetWorkspaceID || target.mode == restoreCrossHost {
			return result, errors.New("workspace no longer matches the reviewed restore target")
		}
	}
	if opts.ReplaceCurrentWorkspace && (!validID(opts.ExpectedTargetWorkspaceID) || opts.ExpectedTargetWorkspaceID != target.workspaceID) {
		return result, errors.New("current workspace identity changed; review the replacement again")
	}
	local, err := restoreLocalBackupConfig(root, target.mode, opts)
	if err != nil {
		return result, err
	}
	if target.mode != restoreCrossHost && result.Repository == "" {
		result.Repository = opts.Repository
		if result.Repository == "" {
			result.Repository = local.Repository
		}
	}
	if review := opts.reviewedRollback; review != nil &&
		(target.mode != restoreRollback || review.SnapshotID != id ||
			review.TargetWorkspaceID != target.workspaceID || review.Repository != result.Repository) {
		return result, errors.New("workspace or repository changed after preview; preview the rollback again")
	}
	env, err := userEnvironment()
	if err != nil {
		return result, err
	}
	home := environmentValue(env, "HOME")
	opts.backendProtected, err = restoreBackendProtectedPaths(root, home, local, opts, manifest, target)
	if err != nil {
		return result, err
	}
	protected, err := restoreProtectedPaths(root, home, env, local, opts, manifest)
	if err != nil {
		return result, err
	}
	result.Mode, result.TargetWorkspaceID = target.mode, target.workspaceID
	result.WriteAuthorized = target.mode == restoreRollback
	if target.mode == restoreReplace {
		if err := h.reviewReplacementStop(ctx, root, &result, opts.ExpectedStopSessionIDs, opts.ExpectedStopManagedMagpie, !opts.DryRun); err != nil {
			return result, err
		}
	}
	if target.mode == restoreReplace && !opts.RestoreProjectsToNewDirs && !opts.OverwriteProjects {
		opts.HarborOnly = true
	}
	if target.mode == restoreReplace && opts.RestoreProjectsToNewDirs {
		opts.HarborOnly = false
		if opts.ExpectedProjectTargets != nil {
			opts.MapDirs = opts.ExpectedProjectTargets
		} else {
			opts.MapDirs = replaceProjectDirectories(opts.MapDirs, manifest, id)
		}
	}
	if target.mode == restoreReplace && opts.OverwriteProjects {
		opts.HarborOnly = false
		opts.MapDirs = replaceProjectOriginalDirectories(opts.MapDirs, manifest)
	}
	result.Projects, err = planReviewedRestoreProjects(opts, manifest, protected)
	if err != nil {
		return result, err
	}
	if _, err := restoreWorkspaceProjectBindings(manifest, result.Projects, opts.MapDirs); err != nil {
		return result, err
	}
	if opts.DryRun {
		for _, project := range result.Projects {
			if project.ExistingNonEmpty && !opts.HarborOnly && !project.WillWrite {
				result.Warnings = append(result.Warnings, restoreProjectOverwriteMessage(project.TargetPath))
			}
		}
		return result, nil
	}
	if !opts.Confirmed {
		return result, errors.New("restore requires confirmation; review --dry-run and pass --yes")
	}
	if opts.RequireCrossHost && !validID(opts.freshJobID) {
		return result, errors.New("first-run restore requires a detached restore job")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}

	tx := restoreTransaction{root: root, fresh: opts.RequireCrossHost}
	if err := tx.lockParent(false); err != nil {
		return result, err
	}
	defer tx.closeParent()
	// Another rollback may have been interrupted while this request was planning.
	if _, err := os.Lstat(rollbackStageDir(root)); !os.IsNotExist(err) {
		if err != nil {
			return result, err
		}
		return result, errors.New("an interrupted rollback needs recovery before restoring again")
	}
	if _, err := os.Lstat(replacementOperationStageDir(root)); !os.IsNotExist(err) {
		if err != nil {
			return result, err
		}
		return result, errors.New("an interrupted replacement needs recovery before restoring again")
	}
	if target.mode == restoreRollback {
		tx.rollbackID = opts.freshJobID
		if tx.rollbackID == "" {
			tx.rollbackID, err = opaqueProfileID()
			if err != nil {
				return result, err
			}
		}
	}
	if target.mode == restoreReplace {
		tx.replacementID = opts.freshJobID
	}
	if target.mode != restoreReplace {
		current, err := classifyRestoreTarget(root, manifest, nil)
		if err != nil {
			return result, err
		}
		if current.mode != target.mode || current.workspaceID != target.workspaceID || target.freshShell && !current.freshShell {
			return result, errors.New("restore target changed while planning; review it again")
		}
		target = current
		if opts.freshTargetWorkspaceID != "" {
			target.workspaceID = opts.freshTargetWorkspaceID
		} else if target.workspaceID == "" {
			target.workspaceID, err = opaqueProfileID()
			if err != nil {
				return result, err
			}
		}
		result.TargetWorkspaceID = target.workspaceID
	}
	if target.mode == restoreCrossHost && !tx.fresh {
		defer func() {
			if !tx.committed {
				cleanupRestoreBootstrap(root, target.initial)
			}
		}()
	}
	keepCLIClients := target.freshShell && target.mode == restoreCrossHost
	if err := tx.lockBackup(target.mode == restoreReplace, false); err != nil {
		return result, err
	}
	defer tx.release()
	if err := verifyRestoreTarget(root, manifest, target); err != nil {
		return result, err
	}
	local, err = restoreLocalBackupConfig(root, target.mode, opts)
	if err != nil {
		return result, err
	}
	if opts.freshJobID != "" && target.mode == restoreRollback && !opts.SkipPreSnapshot &&
		local.Repository != opts.rollbackBackupRepository {
		return result, errors.New("backup repository changed after rollback preview")
	}
	if tx.replacementID != "" && local.Repository != opts.Repository {
		return result, errors.New("backup repository changed after replacement preview")
	}
	if review := opts.reviewedRollback; review != nil && opts.Repository == "" && local.Repository != review.Repository {
		return result, errors.New("backup repository changed after rollback preview")
	}
	opts.backendProtected, err = restoreBackendProtectedPaths(root, home, local, opts, manifest, target)
	if err != nil {
		return result, err
	}
	protected, err = restoreProtectedPaths(root, home, env, local, opts, manifest)
	if err != nil {
		return result, err
	}

	if err := tx.createStage(); err != nil {
		return result, err
	}
	var rebind restoreRebind
	defer func() {
		tx.finish(ctx, &result, &err)
		if err == nil && !tx.fresh && root != manifest.SourceBridgeHome {
			if keepCLIClients {
				tx.release()
			}
			rebind.installHooks(ctx, root, &result)
		}
	}()
	if target.mode == restoreReplace {
		if !opts.StopRunning || opts.ExpectedStopSessionIDs == nil {
			return result, errors.New("replacement requires a reviewed stop confirmation")
		}
	} else {
		if opts.StopRunning {
			if err := h.stopForRestore(ctx, root); err != nil {
				return result, err
			}
		}
		if err := checkRestoreQuiescent(ctx, root); err != nil {
			return result, err
		}
	}
	extract, next := filepath.Join(tx.stage, "extract"), tx.next
	if tx.rollbackID != "" {
		extract = filepath.Join(tx.stage, fmt.Sprintf("extract-%s-%d", tx.rollbackID, opts.freshAttempt))
	}
	if tx.replacementID != "" {
		extract = filepath.Join(tx.stage, fmt.Sprintf("extract-%s-%d", tx.replacementID, opts.freshAttempt))
	}
	if tx.fresh {
		// A restic child can outlive a killed worker. Each attempt extracts
		// into its own directory so a late write cannot reach the new payload.
		extract = filepath.Join(tx.stage, fmt.Sprintf("extract-%s-%d", opts.freshJobID, opts.freshAttempt))
	}
	if opts.freshJobID != "" {
		if err := advanceFreshRestoreJob(root, opts.freshJobID, freshRestoreExtracting); err != nil {
			return result, err
		}
	}
	if err := os.Mkdir(extract, 0700); err != nil {
		return result, err
	}
	extracted, extractedID, err := restoreExtractSnapshotHook(ctx, id, extract, list)
	if err != nil {
		return result, err
	}
	if extractedID != id || !reflect.DeepEqual(extracted, manifest) {
		return result, errors.New("extracted snapshot differs from the reviewed manifest")
	}
	payload := restoreExtractedPath(extract, manifest.StageHarborPath)
	if err := restoreCheckPath(payload); err != nil {
		return result, err
	}
	if err := stageRestoreState(ctx, payload, next, manifest, keepCLIClients); err != nil {
		return result, err
	}

	rebind, err = readRestoreRebind(ctx, payload, next, manifest)
	if err != nil {
		return result, err
	}
	for _, p := range rebind.registry.Profiles {
		if p.Kind == profileExisting {
			for _, c := range p.Clients {
				for _, path := range backupClientRoots(c) {
					if path != "" {
						protected = append(protected, path, restoreMappedPath(path, opts.MapDirs))
					}
				}
			}
		}
	}
	if result.Projects, err = planReviewedRestoreProjects(opts, manifest, protected); err != nil {
		return result, err
	}
	projectBindings, err := restoreWorkspaceProjectBindings(manifest, result.Projects, opts.MapDirs)
	if err != nil {
		return result, err
	}
	if err := stageRestoreBackupConfig(root, next, opts, local, target, &result); err != nil {
		return result, err
	}

	overlays, err := planRestoreOverlays(extract, payload, home, opts, local, &result, &rebind)
	if err != nil {
		return result, err
	}
	if target.mode == restoreReplace {
		if err := rebind.write(root, next, opts, &result, projectBindings, time.Now().UTC()); err != nil {
			return result, err
		}
	}
	preserveCredentials := (target.mode == restoreRollback || target.mode == restoreReplace) && !manifest.IncludeCredentials
	if target.mode == restoreRollback && !opts.SkipPreSnapshot {
		projectOverlays := 0
		for _, plan := range result.Projects {
			if plan.WillWrite {
				projectOverlays++
			}
		}
		projects := overlays[:projectOverlays]
		for i := range projects {
			if err := projects[i].captureDestinationFiles(ctx); err != nil {
				return result, err
			}
		}
		preCtx := ctx
		if opts.OCITokenFile != "" {
			preCtx = context.WithValue(ctx, backupStageTokenFileKey{}, opts.OCITokenFile)
		}
		pre, err := restorePreRollbackHook(preCtx, opts, projects)
		if err != nil {
			return result, fmt.Errorf("pre-rollback backup failed: %w", err)
		}
		if pre.Skipped || !validRestoreSnapshotID(pre.SnapshotID) {
			return result, errors.New("pre-rollback backup did not produce a complete snapshot")
		}
		result.PreRollbackSnapshot = pre.SnapshotID
	}
	if target.mode == restoreReplace {
		if err := tx.stopReviewed(ctx, h, manifest, target, opts.ExpectedStopSessionIDs, opts.ExpectedStopManagedMagpie); err != nil {
			return result, err
		}
	}
	if err := tx.lockCommit(ctx, manifest, target); err != nil {
		return result, err
	}
	if _, err := restoreLocalBackupConfig(root, target.mode, opts); err != nil {
		return result, err
	}

	currentProtected, err := restoreProtectedPaths(root, home, env, local, opts, manifest)
	if err != nil {
		return result, err
	}
	for _, p := range result.Projects {
		if err := restoreCheckOverlap(p.TargetPath, currentProtected); err != nil {
			return result, err
		}
	}
	if tx.fresh {
		if _, err := planReviewedRestoreProjects(opts, manifest, currentProtected); err != nil {
			return result, err
		}
	}
	if opts.freshJobID != "" && len(overlays) != 0 {
		if err := advanceFreshRestoreJob(root, opts.freshJobID, freshRestoreRestoringProjects); err != nil {
			return result, err
		}
	}

	if preserveCredentials {
		if err := preserveRestoreCredentials(ctx, root, next, rebind.registry, &result); err != nil {
			return result, err
		}
	}
	journaled := target.mode != restoreCrossHost || tx.fresh
	if journaled {
		paths, err := stagedRestoreSwapPaths(next, manifest, opts.SavePassword, preserveCredentials, keepCLIClients)
		if err != nil {
			return result, err
		}
		jobID := opts.ReplacementJobID
		if tx.fresh {
			jobID = opts.freshJobID
		} else if tx.rollbackID != "" {
			jobID = tx.rollbackID
		}
		if err := tx.prepareSwitch(result, jobID, paths); err != nil {
			return result, err
		}
		if err := tx.archiveReplaceProjectOverlays(ctx, overlays); err != nil {
			if tx.fresh {
				err = fmt.Errorf("could not prepare reviewed restore targets; preview the first-run restore again: %w", err)
			}
			return result, err
		}
	}
	for _, overlay := range overlays {
		change, err := overlay.apply(ctx, tx.projectScratch())
		tx.overlays = append(tx.overlays, change)
		if journaled {
			change.recordDirectories(tx.projectDirs)
		}
		if err != nil {
			tx.undoOverlays = journaled
			if tx.fresh {
				err = fmt.Errorf("could not apply reviewed restore targets; preview the first-run restore again: %w", err)
			}
			return result, err
		}
	}
	if target.mode == restoreReplace {
		if err := rebind.refreshProjectIdentities(next); err != nil {
			return result, err
		}
	} else if err := rebind.write(root, next, opts, &result, projectBindings, time.Now().UTC()); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	_, sessionSetErr := readSessionSet(root)
	if sessionSetErr != nil && !os.IsNotExist(sessionSetErr) {
		return result, sessionSetErr
	}
	useSessionSet := manifest.SessionStore == sessionCheckpointFormat || target.mode == restoreCrossHost || sessionSetErr == nil
	if useSessionSet {
		rows := rebind.rows
		if manifest.SessionStore != sessionCheckpointFormat {
			rows, err = (backupStager{ctx: ctx, root: next}).captureSessionRows()
			if err != nil {
				return result, err
			}
		}
		rows.projects = projectBindings
		if err := stageRestoreSessionSet(root, next, rows); err != nil {
			return result, err
		}
	}
	if target.mode != restoreCrossHost {
		if opts.freshJobID != "" {
			if target.mode == restoreRollback {
				tx.journal.RollbackResult = &result
			} else {
				tx.journal.ReplacementResult = replacementReceipt(result)
			}
			if err := advanceFreshRestoreJob(root, opts.freshJobID, freshRestoreSwitching); err != nil {
				return result, err
			}
		}
		return result, tx.switchState()
	}
	if tx.fresh {
		tx.journal.FreshResult = &result
		if err := advanceFreshRestoreJob(root, opts.freshJobID, freshRestoreSwitching); err != nil {
			return result, err
		}
		if err := tx.switchState(); err != nil {
			return result, err
		}
		tx.release()
		if root != manifest.SourceBridgeHome {
			before := len(result.Warnings)
			rebind.installHooks(ctx, root, &result)
			if len(result.Warnings) != before {
				if err := updateReplaceRestoreJournal(tx.stage, tx.journal); err != nil {
					return result, err
				}
			}
		}
		return result, nil
	}
	if useSessionSet {
		if err := writeStateFile(filepath.Join(tx.stage, sessionSwitchPending), nil); err != nil {
			return result, err
		}
	}
	tx.keepStage, err = swapRestoreState(root, next, tx.prev, manifest, opts.SavePassword, preserveCredentials, keepCLIClients, os.Rename)
	tx.committed = err == nil
	return result, err
}

func planReviewedRestoreProjects(opts restoreOptions, m backupManifest, protected []string) ([]restoreProjectPlan, error) {
	projects, err := planRestoreProjects(opts, m, protected)
	if review := opts.reviewedRollback; review != nil && (err != nil || !slices.Equal(projects, review.Projects)) {
		return nil, errors.Join(errors.New("project restore targets changed after preview; preview the rollback again"), err)
	}
	if (opts.RequireCrossHost || opts.freshJobID != "" && !opts.ReplaceCurrentWorkspace) && !opts.DryRun &&
		(err != nil || !slices.Equal(projects, opts.expectedFreshProjects)) {
		correct := "project restore targets changed after preview; preview the rollback again"
		if opts.RequireCrossHost {
			correct = "project restore targets changed after preview; preview the first-run restore again"
		}
		return nil, errors.Join(errors.New(correct), err)
	}
	if err != nil {
		return nil, err
	}
	return projects, checkReviewedProjectTargets(opts, projects)
}

func checkReviewedProjectTargets(opts restoreOptions, projects []restoreProjectPlan) error {
	if opts.ReplaceCurrentWorkspace {
		if opts.ExpectedProjectTargets != nil && !restoreProjectsMatchTargets(projects, opts.ExpectedProjectTargets) {
			return errors.New("project restore targets changed after preview; review the replacement again")
		}
		if !opts.DryRun && opts.RestoreProjectsToNewDirs {
			for _, project := range projects {
				if !project.WillWrite {
					return fmt.Errorf("new project restore target is no longer available: %s", project.TargetPath)
				}
			}
		}
	}
	return nil
}

func (h harborService) reviewReplacementStop(ctx context.Context, root string, result *restoreResult, sessions []string, magpie, confirmed bool) error {
	var err error
	result.StopSessions, err = restoreStopSessionsHook(h, ctx, root)
	if err != nil {
		return err
	}
	action, err := restoreManagedAction(root)
	if err != nil {
		return err
	}
	if action == managedStopForeign || action == managedStopUnverifiable {
		return errors.New("managed Magpie ownership is foreign or unverifiable; inspect it before replacing the workspace")
	}
	result.StopManagedMagpie = action == managedStopOwn
	if sessions != nil && !slices.Equal(restoreSessionIDs(result.StopSessions), sortedRestoreIDs(sessions)) {
		return errors.New("the sessions to stop changed after preview; review the replacement again")
	}
	if confirmed && (sessions == nil || result.StopManagedMagpie != magpie) {
		return errors.New("replacement requires a reviewed stop list and matching managed gateway stop requirements")
	}
	return nil
}

func restoreLocalBackupConfig(root, mode string, opts restoreOptions) (backupConfig, error) {
	cfg, configured, err := readBackupConfig(root)
	if err != nil {
		return cfg, err
	}
	if configured {
		if err := checkBackupStorageLocations(root, cfg, true); err != nil {
			return cfg, err
		}
	}
	selected := selectBackupReadConfig(cfg, backupListOptions{
		Repository: opts.Repository, PasswordFile: opts.PasswordFile, RcloneConfig: opts.RcloneConfig,
	})
	if err := checkBackupStorageLocations(root, selected, opts.PasswordFromStdin == nil); err != nil {
		return cfg, err
	}
	if mode == restoreRollback && configured && opts.SavePassword && opts.Repository != "" && opts.Repository != cfg.Repository {
		return cfg, errors.New("--save-password cannot replace the configured backup password with a password for a different restore repository")
	}
	return cfg, nil
}

func validateRestoreOptions(opts restoreOptions) error {
	if opts.RequireCrossHost {
		if opts.ReplaceCurrentWorkspace || opts.Repository == "" {
			return errors.New("first-run restore requires a repository and an empty first-run workspace")
		}
		if !opts.DryRun && (!validRestoreSnapshotID(opts.Snapshot) || opts.expectedFreshProjects == nil) {
			return errors.New("first-run restore requires a full snapshot ID and reviewed project targets")
		}
	}
	if opts.OverwriteProjects && opts.ReplaceCurrentWorkspace && !opts.DryRun && !opts.Confirmed {
		return errors.New("overwriting current project files requires a separate explicit confirmation")
	}
	if opts.ReplaceCurrentWorkspace {
		if !validID(opts.ExpectedTargetWorkspaceID) {
			return errors.New("replace current workspace requires a reviewed target workspace ID")
		}
		if opts.RestoreProjectsToNewDirs && opts.OverwriteProjects {
			return errors.New("choose either new project directories or explicit project overwrite")
		}
	} else if opts.ExpectedTargetWorkspaceID != "" || opts.RestoreProjectsToNewDirs || len(opts.ExpectedStopSessionIDs) > 0 {
		return errors.New("replace-only options require explicit replace current workspace mode")
	}
	if opts.Snapshot != "latest" {
		if len(opts.Snapshot) == 0 || len(opts.Snapshot) > 64 || strings.Trim(opts.Snapshot, "0123456789abcdef") != "" {
			return errors.New("snapshot must be latest or a hexadecimal snapshot ID")
		}
	}
	if len(opts.PasswordFromStdin) > 0 {
		password := bytes.TrimRight(opts.PasswordFromStdin, "\r\n")
		if len(opts.PasswordFromStdin) > 4096 || len(bytes.TrimSpace(password)) == 0 || bytes.ContainsAny(password, "\r\n\x00") {
			return errors.New("repository password must be a non-empty single line of at most 4096 bytes")
		}
	}
	if opts.Repository != "" {
		if err := validateBackupRepositoryURI(opts.Repository); err != nil {
			return err
		}
	}
	if opts.PasswordFile != "" && len(opts.PasswordFromStdin) > 0 {
		return errors.New("choose either a password file or password from stdin")
	}
	if opts.SavePassword && opts.PasswordFile == "" && len(opts.PasswordFromStdin) == 0 {
		return errors.New("--save-password requires --password-file or --password-stdin")
	}
	if opts.SaveOCITokenFile && opts.OCITokenFile == "" {
		return errors.New("--save-oci-token-file requires --oci-token-file")
	}
	if opts.OCITokenFile != "" {
		if err := validateBackupOCITokenFile(opts.OCITokenFile); err != nil {
			return err
		}
	}
	for _, path := range []string{opts.PasswordFile, opts.RcloneConfig, opts.ProjectsRoot} {
		if path != "" && !cleanRestorePath(path) {
			return fmt.Errorf("restore path must be clean and absolute: %q", path)
		}
	}
	for from, to := range opts.MapDirs {
		if !cleanRestorePath(from) || !cleanRestorePath(to) || from == "/" || to == "/" {
			return errors.New("--map-dir requires clean absolute source and destination directories below the filesystem root")
		}
	}
	return nil
}

func validRestoreSnapshotID(id string) bool {
	_, err := hex.DecodeString(id)
	return len(id) == 64 && err == nil && id == strings.ToLower(id)
}

func validateRestoreManifest(m backupManifest, id string) error {
	if !validRestoreSnapshotID(id) {
		return errors.New("restore requires a complete snapshot with a full ID")
	}
	if m.Version != backupManifestVersion || !validSessionCheckpointManifest(m) || !validID(m.SourceWorkspaceID) ||
		!cleanRestorePath(m.SourceBridgeHome) || m.SourceBridgeHome == "/" ||
		m.StageHarborPath != backupStageHarborDir(m.SourceBridgeHome) {
		return errors.New("invalid or unsupported Harbor snapshot manifest")
	}
	return validateWorkspaceProjectBindings(m)
}

func cleanRestorePath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && utf8.ValidString(path) && !strings.ContainsRune(path, 0)
}

// Missing suffixes are allowed. Existing components must be real directories.
func restoreCheckPath(path string) error {
	if !cleanRestorePath(path) {
		return fmt.Errorf("expected a clean absolute directory: %q", path)
	}
	current := string(filepath.Separator)
	for _, name := range strings.Split(strings.TrimPrefix(path, current), string(filepath.Separator)) {
		current = filepath.Join(current, name)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("restore directory has a symlink or non-directory component: %s", current)
		}
	}
	return nil
}

func classifyRestoreTarget(root string, m backupManifest, setup map[string]bool) (restoreTarget, error) {
	return classifyRestoreTargetMode(root, m, setup, false)
}

func classifyRestoreTargetMode(root string, m backupManifest, setup map[string]bool, allowReplace bool) (restoreTarget, error) {
	t := restoreTarget{mode: restoreCrossHost, initial: map[string]bool{}}
	if root == "/" {
		return t, errors.New("choose a dedicated Harbor workspace directory")
	}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return t, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return t, errors.New("restore target must be a private directory (mode 0700)")
	}
	for _, e := range entries {
		t.initial[e.Name()] = true
	}
	if t.initial[".agent-harbor-bridge"] {
		if err := checkRestoreOwnershipMarker(root); err != nil {
			return t, err
		}
	}
	var remote remoteWorkspace
	if t.initial["remote-context.json"] {
		remote, err = readRemoteWorkspace(root)
		if err != nil {
			return t, err
		}
	}
	if allowReplace {
		if !t.initial[".agent-harbor-bridge"] || !t.initial["profiles.json"] {
			return t, errors.New("replace current workspace requires an initialized Harbor workspace")
		}
		registry, err := readRestoreRegistry(root)
		if err != nil {
			return t, err
		}
		if remote.ID != "" && remote.ID != registry.WorkspaceID {
			return t, errors.New("remote workspace identity does not match the current Harbor workspace")
		}
		if registry.WorkspaceID == m.SourceWorkspaceID {
			return t, errors.New("snapshot belongs to the current workspace; use the existing rollback flow")
		}
		t.mode, t.workspaceID = restoreReplace, registry.WorkspaceID
		return t, nil
	}
	if t.initial["profiles.json"] && t.initial[".agent-harbor-bridge"] && root == m.SourceBridgeHome {
		p, err := readRestoreRegistry(root)
		if err != nil {
			return t, err
		}
		if p.WorkspaceID == m.SourceWorkspaceID && (remote.ID == "" || remote.ID == p.WorkspaceID) {
			t.mode, t.workspaceID = restoreRollback, p.WorkspaceID
			return t, nil
		}
	}
	t.workspaceID = remote.ID
	if t.initial["runtime"] {
		first, err := readFirstRun(root)
		if err != nil {
			return t, err
		}
		if first.State == firstRunPending {
			empty, err := emptyFirstRunWorkspace(root, remote.ID, remote.ID != "", first.JobID != "", setup != nil)
			if err != nil {
				return t, err
			}
			if !empty {
				return t, errors.New("restore target contains unrelated state; choose an empty Harbor workspace directory")
			}
			t.freshShell = t.initial[".agent-harbor-bridge"]
			return t, nil
		}
	}
	prepared := remote.ID != "" && t.initial["herdr"] && t.initial[".agent-harbor-bridge"]
	if prepared && (t.initial["sessions.json"] || t.initial[sessionSetPath]) {
		if existingSessions, err := readRestoreSessionRecords(root, root); err != nil || len(existingSessions) > 0 {
			return t, errors.New("restore target contains unrelated state; choose an empty Harbor workspace directory")
		}
	}
	if prepared && t.initial["profiles.json"] {
		reg, err := readRestoreRegistry(root)
		if err != nil || reg.WorkspaceID != remote.ID {
			return t, errors.New("restore target contains unrelated state; choose an empty Harbor workspace directory")
		}
	}
	for _, entry := range entries {
		switch name := entry.Name(); {
		case prepared && (name == "herdr" || name == "runtime" || name == "profiles") && entry.IsDir():
		case prepared && (name == "remote-context.json" || name == ".agent-harbor-bridge" ||
			name == "onboarding.json" || name == "shortcuts.json" || name == "profiles.json" ||
			name == "sessions.json" || name == sessionSetPath || name == "cli-clients.json" || name == "cli-update-cache.json" ||
			name == "cli-clients.lock" || name == "cli-update-cache.lock" ||
			name == "remote-prepare.lock" || name == "herdr-open.lock" ||
			name == "profiles-init.lock" || name == "sessions.lock" ||
			strings.HasPrefix(name, "profile-client-") && strings.HasSuffix(name, ".lock")) && entry.Type().IsRegular():
		case setup != nil && !setup[name] && isRestoreBootstrapEntry(root, name, entry):
		default:
			return t, errors.New("restore target contains unrelated state; choose an empty Harbor workspace directory")
		}
	}
	return t, nil
}

func checkRestoreOwnershipMarker(root string) error {
	f, err := openPrivateRegularReadOnly(filepath.Join(root, ".agent-harbor-bridge"), 64)
	if err != nil {
		return err
	}
	defer f.Close()
	info, statErr := f.Stat()
	data, err := io.ReadAll(f)
	if statErr != nil || info.Mode().Perm() != 0600 || err != nil || string(data) != "agent-harbor-bridge-state-v1\n" {
		return errors.New("invalid bridge state ownership marker")
	}
	return nil
}

func readRestoreRegistry(root string) (profileRegistry, error) {
	var r profileRegistry
	err := readRestoreJSON(filepath.Join(root, "profiles.json"), &r)
	if err == nil && (r.Version != 1 || !validID(r.WorkspaceID)) {
		err = ErrProfileIdentity
	}
	return r, err
}

func verifyRestoreTarget(root string, manifest backupManifest, expected restoreTarget) error {
	var setup map[string]bool
	if expected.mode == restoreCrossHost {
		setup = expected.initial
	}
	current, err := classifyRestoreTargetMode(root, manifest, setup, expected.mode == restoreReplace)
	if err != nil {
		return err
	}
	if current.mode != expected.mode || expected.freshShell && !current.freshShell || current.workspaceID != expected.workspaceID &&
		(expected.mode == restoreReplace || current.workspaceID != "" || expected.initial["remote-context.json"]) {
		return errors.New("restore workspace identity changed; review the target again")
	}
	return nil
}

func isRestoreBootstrapEntry(root, name string, entry os.DirEntry) bool {
	switch name {
	case ".agent-harbor-bridge", "herdr-open.lock", "profiles-init.lock", "sessions.lock", "magpie.lock", profileClientLockGate:
		return entry.Type().IsRegular()
	case "backup", "magpie":
		if !entry.IsDir() {
			return false
		}
		children, err := os.ReadDir(filepath.Join(root, name))
		if err != nil {
			return false
		}
		for _, child := range children {
			switch {
			case name == "backup" && child.Name() == "backup.lock" && child.Type().IsRegular():
			case name == "backup" && child.Name() == "restore-stage" && child.IsDir():
			case name == "magpie" && child.Name() == "lifecycle.lock" && child.Type().IsRegular():
			default:
				return false
			}
		}
		return true
	}
	return false
}

// Failed fresh restores should leave the original empty or prepared shell
// eligible for a retry. Keep any state written by another Harbor operation.
func cleanupRestoreBootstrap(root string, initial map[string]bool) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !initial[e.Name()] && !isRestoreBootstrapEntry(root, e.Name(), e) {
			return
		}
	}
	if _, err := os.Lstat(backupRestoreStageDir(root)); !os.IsNotExist(err) {
		return
	}
	for _, rel := range []string{"backup/backup.lock", "magpie/lifecycle.lock", "backup", "magpie", "herdr-open.lock", "profiles-init.lock", "sessions.lock", "magpie.lock", profileClientLockGate, ".agent-harbor-bridge"} {
		top, _, _ := strings.Cut(rel, "/")
		if !initial[top] {
			_ = os.Remove(filepath.Join(root, rel))
		}
	}
}

func restoreCheckBackupPaths(root string) error {
	if err := restoreCheckPath(backupRootDir(root)); err != nil {
		return err
	}
	return restorePrivateFileIfPresent(backupLockPath(root))
}

func restorePrivateFileIfPresent(path string) error {
	f, err := openPrivateRegularReadOnly(path, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("unsafe restore state file %s: %w", path, err)
	}
	return f.Close()
}

func restoreOCITokenFileToSave(local backupConfig, opts restoreOptions, mode string) string {
	if !opts.SaveOCITokenFile {
		return ""
	}
	repository := local.Repository
	if opts.Repository != "" {
		repository = opts.Repository
	}
	if mode == restoreRollback && local.Version != 0 && repository != local.Repository {
		return ""
	}
	if name, _, _ := parseBackupPluginRepository(repository); name == "oci" {
		return opts.OCITokenFile
	}
	return ""
}

func restoreBackendProtectedPaths(root, home string, local backupConfig, opts restoreOptions, m backupManifest, target restoreTarget) (backupPaths, error) {
	values, _, err := readBackupBackendEnv(root, "")
	if err != nil {
		return nil, err
	}
	protected := backupBackendCredentialPaths(values, home, opts.OCITokenFile)
	saveToken := restoreOCITokenFileToSave(local, opts, target.mode) != ""
	preserveCredentials := (target.mode == restoreRollback || target.mode == restoreReplace) && !m.IncludeCredentials
	paths := restoreStateSwapPaths(m, opts.SavePassword, saveToken, preserveCredentials)
	paths = append(paths, "backup/restore-stage", "backup/backup.lock")
	for _, rel := range paths {
		if err := restoreCheckOverlap(filepath.Join(root, rel), protected); err != nil {
			return nil, err
		}
	}
	return protected, nil
}

func restoreProtectedPaths(root, home string, env []string, local backupConfig, opts restoreOptions, m backupManifest) ([]string, error) {
	paths := append(restoreStoragePaths(root, local, opts),
		filepath.Join(home, ".codex"), filepath.Join(home, ".claude"),
		environmentValue(env, "CODEX_HOME"), environmentValue(env, "CODEX_SQLITE_HOME"), environmentValue(env, "CLAUDE_CONFIG_DIR"),
		environmentValue(env, "ANTIGRAVITY_CLI_CONFIG_DIR"))
	paths = append(paths, backupClientRoots(profileClientHome{Client: agyClient, Home: home})...)
	r, err := readRestoreRegistry(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, p := range r.Profiles {
		for _, c := range p.Clients {
			paths = append(paths, backupClientRoots(c)...)
		}
	}
	for _, c := range m.ExistingClients {
		for _, path := range backupClientRoots(profileClientHome{Client: c.Client, Home: c.OriginalHome, SQLite: c.OriginalSQL}) {
			if path != "" {
				paths = append(paths, path, restoreMappedPath(path, opts.MapDirs))
			}
		}
	}
	return paths, nil
}

func restoreStoragePaths(root string, local backupConfig, opts restoreOptions) []string {
	paths := []string{root, local.PasswordFile, local.RcloneConfig, opts.PasswordFile, opts.RcloneConfig}
	paths = append(paths, opts.backendProtected...)
	for _, repo := range []string{opts.Repository, local.Repository} {
		if repo != "" && !isRemoteBackupRepository(repo) {
			paths = append(paths, repo)
		}
	}
	repo, configuredPassword, rcloneConfig := local.Repository, local.PasswordFile, local.RcloneConfig
	if opts.Repository != "" && opts.Repository != repo {
		repo, configuredPassword, rcloneConfig = opts.Repository, "", ""
	}
	if opts.PasswordFile == "" && opts.PasswordFromStdin == nil && configuredPassword == "" {
		if _, err := os.Lstat(backupRepoKeyPath(root)); os.IsNotExist(err) {
			for _, variable := range []string{"AGENT_HARBOR_BACKUP_PASSWORD_FILE", "RESTIC_PASSWORD_FILE"} {
				if name := os.Getenv(variable); name != "" {
					if absolute, err := filepath.Abs(name); err == nil {
						paths = append(paths, absolute)
						break
					}
				}
			}
		}
	}
	if strings.HasPrefix(repo, "rclone:") && opts.RcloneConfig == "" && rcloneConfig == "" {
		if home, err := os.UserHomeDir(); err == nil {
			paths = append(paths, filepath.Join(home, ".rclone.conf"), filepath.Join(home, ".config", "rclone", "rclone.conf"))
		}
		if config, err := os.UserConfigDir(); err == nil {
			paths = append(paths, filepath.Join(config, "rclone", "rclone.conf"))
		}
	}
	return paths
}

func restoreContains(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func restoreOverlaps(a, b string) bool {
	return restoreContains(a, b) || restoreContains(b, a)
}

func restoreCheckOverlap(path string, paths []string) error {
	for _, protected := range paths {
		if !cleanRestorePath(protected) {
			continue
		}
		canonical := restoreCanonicalPrefix(protected)
		// Darwin's normal volume is case-insensitive. Also compare the
		// spelling of missing paths conservatively on that platform.
		if restoreOverlaps(path, protected) || canonical != "" && restoreOverlaps(path, canonical) ||
			restoreCaseOverlap(path, protected) || canonical != "" && restoreCaseOverlap(path, canonical) {
			return fmt.Errorf("restore destination %s overlaps %s", path, protected)
		}
	}
	return nil
}

// Protect the resolved spelling even when a configured file hasn't been
// created yet under an existing directory alias.
func restoreCanonicalPrefix(path string) string {
	for prefix := path; ; prefix = filepath.Dir(prefix) {
		canonical, err := filepath.EvalSymlinks(prefix)
		if err == nil {
			rel, _ := filepath.Rel(prefix, path)
			return filepath.Join(canonical, rel)
		}
		if !os.IsNotExist(err) || prefix == filepath.Dir(prefix) {
			return ""
		}
	}
}

func restoreMappedPath(path string, mappings map[string]string) string {
	mapped, _ := resolveRestorePathMapping(path, mappings)
	return mapped
}

// Reviewed source paths are clean and absolute. Walking ancestors finds the
// most specific mapping without scanning the unrelated project bindings.
func resolveRestorePathMapping(path string, mappings map[string]string) (string, bool) {
	if len(mappings) != 0 {
		clean := filepath.Clean(path)
		for from := clean; ; {
			if target, exists := mappings[from]; exists {
				rel, _ := filepath.Rel(from, clean)
				return filepath.Join(target, rel), true
			}
			parent := filepath.Dir(from)
			if parent == from {
				break
			}
			from = parent
		}
	}
	return path, false
}

func planRestoreProjects(opts restoreOptions, m backupManifest, protected []string) ([]restoreProjectPlan, error) {
	plans := make([]restoreProjectPlan, 0, len(m.Projects))
	seen := map[string]bool{}
	var destinations []string
	for _, p := range m.Projects {
		if !cleanRestorePath(p.OriginalPath) || p.OriginalPath == "/" || restoreOverlaps(p.OriginalPath, m.SourceBridgeHome) || seen[p.OriginalPath] {
			return nil, fmt.Errorf("invalid or duplicate project source: %q", p.OriginalPath)
		}
		seen[p.OriginalPath] = true
		target, explicit := resolveRestorePathMapping(p.OriginalPath, opts.MapDirs)
		if !explicit && opts.ProjectsRoot != "" {
			target = filepath.Join(opts.ProjectsRoot, filepath.Base(p.OriginalPath))
		}
		if err := restoreCheckPath(target); err != nil {
			return nil, err
		}
		if err := restoreCheckOverlap(target, protected); err != nil {
			return nil, err
		}
		if err := restoreCheckOverlap(target, destinations); err != nil {
			return nil, err
		}
		destinations = append(destinations, target)
		nonempty, err := restoreNonemptyDirectory(target)
		if err != nil {
			return nil, err
		}
		blocked := nonempty && !opts.HarborOnly && !(opts.OverwriteProjects && (opts.Confirmed || opts.DryRun))
		if blocked && !opts.DryRun {
			return nil, errors.New(restoreProjectOverwriteMessage(target))
		}
		plans = append(plans, restoreProjectPlan{ID: p.ID, SourcePath: p.OriginalPath, TargetPath: target, FileCount: p.FileCount,
			ExistingNonEmpty: nonempty, WillWrite: !opts.HarborOnly && !blocked, LinkedGitWorktree: p.LinkedGitWorktree})
		if opts.RequireCrossHost {
			_, err := os.Lstat(target)
			if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			plans[len(plans)-1].TargetExists = err == nil
		}
	}
	return plans, nil
}

func replaceProjectDirectories(existing map[string]string, manifest backupManifest, snapshotID string) map[string]string {
	mappings := make(map[string]string, len(existing)+len(manifest.Projects))
	for source, target := range existing {
		mappings[source] = target
	}
	suffix := shortBackupID("", snapshotID)
	for _, project := range manifest.Projects {
		if _, exists := mappings[project.OriginalPath]; !exists {
			base := project.OriginalPath + ".restored-" + suffix
			candidate := base
			for index := 2; ; index++ {
				if _, err := os.Lstat(candidate); os.IsNotExist(err) {
					break
				} else if err != nil {
					break
				}
				candidate = fmt.Sprintf("%s-%d", base, index)
			}
			mappings[project.OriginalPath] = candidate
		}
	}
	return mappings
}

func restoreProjectsMatchTargets(projects []restoreProjectPlan, expected map[string]string) bool {
	if len(projects) != len(expected) {
		return false
	}
	for _, project := range projects {
		if expected[project.SourcePath] != project.TargetPath {
			return false
		}
	}
	return true
}

func replaceProjectOriginalDirectories(existing map[string]string, manifest backupManifest) map[string]string {
	mappings := make(map[string]string, len(existing)+len(manifest.Projects))
	for source, target := range existing {
		mappings[source] = target
	}
	for _, project := range manifest.Projects {
		mappings[project.OriginalPath] = project.OriginalPath
	}
	return mappings
}

func restoreProjectOverwriteMessage(path string) string {
	return fmt.Sprintf("project %s is non-empty; pass --overwrite-projects --yes or --harbor-only", path)
}

func restoreNonemptyDirectory(path string) (bool, error) {
	f, _, _, err := openVerifiedDirectory(path, false)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	return err == nil, err
}

func restoreExtractedPath(extract, original string) string {
	return filepath.Join(extract, strings.TrimPrefix(original, string(filepath.Separator)))
}

func readRestoreJSON(path string, value any) error {
	f, err := openPrivateRegularReadOnly(path, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("invalid %s: %w", filepath.Base(path), err)
	}
	return nil
}

func writeRestoreJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(path, append(data, '\n'))
}

func stageRestoreBackupConfig(root, next string, opts restoreOptions, local backupConfig, t restoreTarget, result *restoreResult) error {
	cfg, exists, err := readBackupConfig(next)
	if err != nil {
		return err
	}
	if !exists {
		cfg = defaultBackupConfig()
	}
	if t.mode == restoreRollback {
		cfg.WriteAuthorized, cfg.WriterWorkspaceID = true, t.workspaceID
	} else if t.mode == restoreReplace {
		cfg.WriteAuthorized, cfg.ScheduleMinutes, cfg.WriterWorkspaceID = false, 0, t.workspaceID
		if local.Version != 0 {
			cfg.Repository, cfg.TargetFilesystemID = local.Repository, local.TargetFilesystemID
			cfg.PasswordFile, cfg.RcloneConfig = local.PasswordFile, local.RcloneConfig
		}
	} else {
		cfg.WriteAuthorized, cfg.ScheduleMinutes = false, 0
		cfg.PasswordFile, cfg.RcloneConfig, cfg.TargetFilesystemID = "", "", ""
		if opts.RequireCrossHost {
			cfg.PasswordFile = opts.PasswordFile
		}
	}
	if (t.mode == restoreRollback || t.mode == restoreReplace) && local.Version != 0 {
		// A read-only repository override must not redirect the live
		// schedule or repurpose that repository's credential files.
		cfg.Repository, cfg.TargetFilesystemID = local.Repository, local.TargetFilesystemID
		cfg.S3NeedsInit, cfg.ParentCheckpoint = local.S3NeedsInit, local.ParentCheckpoint
		if t.mode == restoreRollback {
			cfg.ScheduleMinutes = local.ScheduleMinutes
		} else {
			cfg.WriteAuthorized, cfg.ScheduleMinutes = false, 0
		}
		cfg.PasswordFile, cfg.RcloneConfig = local.PasswordFile, local.RcloneConfig
	} else {
		if opts.Repository != "" {
			cfg.Repository, cfg.TargetFilesystemID = opts.Repository, ""
		}
		if opts.RcloneConfig != "" {
			cfg.RcloneConfig = opts.RcloneConfig
		}
	}
	if t.mode == restoreCrossHost {
		source, scoped, err := parseWorkspaceS3(cfg.Repository)
		if err != nil {
			return err
		}
		cfg.S3NeedsInit, cfg.ParentCheckpoint = false, nil
		if scoped {
			if source.instanceID != result.SourceWorkspaceID || source.instanceID == t.workspaceID {
				return errors.New("isolated S3 restore requires a different workspace instance")
			}
			cfg.ParentCheckpoint = &workspaceCheckpointRef{InstanceID: source.instanceID, SnapshotID: result.SnapshotID}
			source.instanceID = t.workspaceID
			cfg.Repository = source.repository()
			cfg.S3NeedsInit, cfg.WriterWorkspaceID = true, t.workspaceID
			result.BackupRepository = cfg.Repository
		}
	}
	if err := validateBackupConfig(cfg); err != nil {
		return err
	}
	if err := checkBackupStorageLocations(root, cfg, false); err != nil {
		return err
	}
	mappings := restoreSessionMappings(result.Projects, opts.MapDirs)
	for _, paths := range [][]string{cfg.ExtraProjectDirs, cfg.ExcludedProjectDirs} {
		for i := range paths {
			paths[i] = restoreMappedPath(paths[i], mappings)
		}
	}
	if err := os.MkdirAll(backupRootDir(next), 0700); err != nil {
		return err
	}
	if opts.SavePassword {
		password := opts.PasswordFromStdin
		if opts.PasswordFile != "" {
			password, err = readValidatedPasswordBytes(opts.PasswordFile)
			if err != nil {
				return err
			}
			defer clear(password)
		}
		key := backupManagedPasswordBytes(bytes.TrimRight(password, "\r\n"))
		defer clear(key)
		if err := writeStateFile(backupRepoKeyPath(next), key); err != nil {
			return err
		}
		cfg.PasswordFile = ""
	}
	if tokenFile := restoreOCITokenFileToSave(local, opts, t.mode); tokenFile != "" {
		changes := backupBackendEnvChanges{{key: "OCI_TOKEN_FILE", value: tokenFile}}
		_, _, data, err := changes.prepare(root, cfg.Repository, local.Repository != cfg.Repository)
		if err != nil {
			return err
		}
		if err := writeStateFile(backupBackendEnvPath(next), data); err != nil {
			return err
		}
	}
	return writeRestoreJSON(backupConfigPath(next), cfg)
}

func openRestoreLock(path string, create bool) (*os.File, error) {
	flags := syscall.O_RDWR | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC
	if create {
		flags |= syscall.O_CREAT
	}
	fd, err := syscall.Open(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("unsafe lock file: %s", path)
	}
	return f, nil
}

func lockRestoreCommit(ctx context.Context, root string) (func(), error) {
	var unlocks []func()
	release := func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
	locked := false
	defer func() {
		if !locked {
			release()
		}
	}()
	take := func(f *os.File, err error) error {
		if err != nil {
			return err
		}
		if err := waitProfileFlock(ctx, f, syscall.LOCK_EX); err != nil {
			_ = f.Close()
			return err
		}
		unlocks = append(unlocks, func() { _ = f.Close() })
		return nil
	}
	for _, name := range []string{"herdr-open.lock", "profiles-init.lock", profileClientLockGate} {
		if err := take(openRestoreLock(filepath.Join(root, name), true)); err != nil {
			return nil, err
		}
	}
	// ReadDir sorts by filename. The creation gate keeps the inventory
	// stable while the per-client locks drain.
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "profile-client-") && strings.HasSuffix(name, ".lock") {
			if err := take(openRestoreLock(filepath.Join(root, name), false)); err != nil {
				return nil, err
			}
		}
	}
	if err := take(openRestoreLock(filepath.Join(root, "sessions.lock"), true)); err != nil {
		return nil, err
	}
	layout := managedLayoutFor(filepath.Join(root, "magpie"))
	if err := restoreCheckPath(layout.Root); err != nil {
		return nil, err
	}
	if err := restorePrivateFileIfPresent(filepath.Join(layout.Root, "lifecycle.lock")); err != nil {
		return nil, err
	}
	unlock, err := lockManagedLifecycle(layout)
	if err != nil {
		return nil, err
	}
	unlocks = append(unlocks, unlock)
	// Direct Profile edits use the root directory flock. Magpie registry
	// edits that don't start the process use their own registry lock.
	if err := take(os.Open(root)); err != nil {
		return nil, err
	}
	if err := take(openRestoreLock(filepath.Join(root, "magpie.lock"), true)); err != nil {
		return nil, err
	}
	locked = true
	return release, nil
}

func restoreManagedAction(root string) (string, error) {
	layout := managedLayoutFor(filepath.Join(root, "magpie"))
	if err := restoreCheckPath(layout.Root); err != nil {
		return "", err
	}
	if err := restorePrivateFileIfPresent(layout.Record); err != nil {
		return "", err
	}
	record, err := readManagedRecord(layout)
	if err != nil {
		return "", err
	}
	var probe gatewayProbe
	if record != nil && record.PID > 1 {
		if _, err := parseGatewayAddress(record.Address); err != nil {
			return managedStopUnverifiable, nil
		}
		probe = probeGateway(record.Address)
	}
	return managedStopAction(record, probe, probeFacts(probe)), nil
}

func checkRestoreQuiescent(ctx context.Context, root string, previous ...string) error {
	roots := append([]string{root}, previous...)
	var sessions []session
	for _, dir := range roots {
		saved, err := readRestoreSessionRecords(root, dir)
		if err != nil {
			return err
		}
		sessions = append(sessions, saved...)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "running-") && strings.HasSuffix(e.Name(), ".lock") {
			f, err := openRestoreLock(filepath.Join(root, e.Name()), false)
			if err != nil {
				return err
			}
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			_ = f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return errors.New("a managed session is still running or changing; stop it before restoring")
			}
			if err != nil {
				return err
			}
		}
	}
	for _, s := range sessions {
		if s.ProcessGroup > 1 && processGroupActive(s.ProcessGroup) {
			return fmt.Errorf("session %s has a live process group; stop or review it before restoring", s.ID)
		}
	}
	sockets := map[string]bool{}
	if socket := stopCaptureSocket(root); socket != "" {
		sockets[socket] = true
	}
	for _, s := range sessions {
		if s.HerdrSocket != "" && managedSocket(root, s.HerdrSocket) {
			sockets[s.HerdrSocket] = true
		}
	}
	for socket := range sockets {
		identity, agents, err := herdrAgentSnapshotOnSocket(ctx, socket)
		if err != nil {
			dialCtx, cancel := context.WithTimeout(ctx, time.Second)
			conn, dialErr := (&net.Dialer{}).DialContext(dialCtx, "unix", socket)
			cancel()
			if conn != nil {
				_ = conn.Close()
			}
			if dialErr == nil || (!errors.Is(dialErr, syscall.ECONNREFUSED) && !errors.Is(dialErr, os.ErrNotExist)) {
				return fmt.Errorf("cannot verify Herdr session activity: %w", err)
			}
			continue
		}
		views := make([]sessionView, 0, len(sessions))
		for _, s := range sessions {
			views = append(views, sessionView{session: s})
		}
		for _, v := range mergeHerdrAgentsWithSnapshot(ctx, views, socket, identity, agents) {
			if !v.External && (v.Runtime.Presence == "observed" || v.Runtime.RunVerified) {
				return fmt.Errorf("session %s is active in Herdr; stop it before restoring", v.ID)
			}
		}
	}
	for _, dir := range roots {
		action, err := restoreManagedAction(dir)
		if err != nil {
			return err
		}
		switch action {
		case managedStopOwn:
			return errors.New("managed Magpie is running; stop it before restoring")
		case managedStopForeign, managedStopUnverifiable:
			return errors.New("managed Magpie ownership is foreign or unverifiable; inspect it before restoring")
		}
	}
	return ctx.Err()
}

var restoreStopEnvironment sync.Mutex

func (h harborService) stopForRestore(ctx context.Context, root string) error {
	return h.stopForRestoreExpected(ctx, root, nil, false)
}

func (h harborService) restoreStopSessions(ctx context.Context, root string) ([]restoreStopSession, error) {
	views, err := h.restoreRunningViews(ctx, root)
	return restoreStopSessionsFromViews(views), err
}

func (h harborService) restoreRunningViews(ctx context.Context, root string) ([]sessionView, error) {
	saved, err := readRestoreSessionRecords(root, root)
	if err != nil {
		return nil, err
	}
	// Listing a fresh workspace would initialize its session state.
	if len(saved) == 0 {
		return nil, nil
	}
	return h.ListContext(ctx)
}

func restoreStopSessionsFromViews(views []sessionView) []restoreStopSession {
	result := make([]restoreStopSession, 0)
	for _, view := range views {
		if view.External || !(view.Running || view.ProcessGroup > 1 && processGroupActive(view.ProcessGroup)) {
			continue
		}
		result = append(result, restoreStopSession{ID: view.ID, Name: view.Name, Client: view.CLI, State: view.Status})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func restoreSessionIDs(sessions []restoreStopSession) []string {
	result := make([]string, 0, len(sessions))
	for _, session := range sessions {
		result = append(result, session.ID)
	}
	sort.Strings(result)
	return result
}

func (h harborService) stopForRestoreExpected(ctx context.Context, root string, expected []string, expectedMagpie bool) error {
	restoreStopEnvironment.Lock()
	defer restoreStopEnvironment.Unlock()
	old, set := os.LookupEnv(suppressBackupHookEnv)
	if err := os.Setenv(suppressBackupHookEnv, "1"); err != nil {
		return err
	}
	defer func() {
		if set {
			_ = os.Setenv(suppressBackupHookEnv, old)
		} else {
			_ = os.Unsetenv(suppressBackupHookEnv)
		}
	}()
	action, err := restoreManagedAction(root)
	if err != nil {
		return err
	}
	if expected != nil && (action == managedStopOwn) != expectedMagpie {
		return errors.New("managed gateway stop requirements changed before shutdown; review the replacement again")
	}
	if action == managedStopForeign || action == managedStopUnverifiable {
		return errors.New("managed Magpie ownership is foreign or unverifiable; inspect it before restoring")
	}
	views, err := h.restoreRunningViews(ctx, root)
	if err != nil {
		return err
	}
	if expected != nil && !slices.Equal(restoreSessionIDs(restoreStopSessionsFromViews(views)), sortedRestoreIDs(expected)) {
		return errors.New("the sessions to stop changed before shutdown; review the replacement again")
	}
	for _, v := range views {
		if !v.External && (expected == nil || slices.Contains(expected, v.ID)) && (v.Running || v.ProcessGroup > 1 && processGroupActive(v.ProcessGroup)) {
			if err := h.stop(sessionApproval{Session: v.session, Observation: &v.Runtime, Confirmed: true}, false); err != nil {
				return fmt.Errorf("stop session %s for restore: %w", v.ID, err)
			}
		}
	}
	if action == managedStopOwn {
		// The existing magpie stop command calls stopManagedMagpie. Keep
		// its human-readable output separate from the restore JSON result.
		bin, err := resolvedExecutable()
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, bin, "magpie", "stop")
		cmd.Env = replaceEnvironment(os.Environ(), map[string]*string{"AGENT_HARBOR_BRIDGE_HOME": &root})
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("stop managed Magpie for restore: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func sortedRestoreIDs(ids []string) []string {
	result := append([]string(nil), ids...)
	sort.Strings(result)
	return result
}

func swapRestoreState(root, next, prev string, m backupManifest, savePassword, preserveCredentials, keepCLIClients bool, rename func(string, string) error) (bool, error) {
	paths, err := stagedRestoreSwapPaths(next, m, savePassword, preserveCredentials, keepCLIClients)
	if err != nil {
		return false, err
	}
	state, err := restoreStateInventory(root, paths)
	if err != nil {
		return false, err
	}
	return swapRestorePaths(root, next, prev, state, rename)
}

// Stage every previous path before publishing any replacement. Reverse
// completed renames on failure, keeping prev on disk if recovery itself fails.
func swapRestorePaths(root, next, prev string, state []restoreReplaceJournalEntry, rename func(string, string) error) (bool, error) {
	type move struct{ from, to string }
	var moved []move
	var created []string
	undo := func(cause error) (bool, error) {
		var recoveryErr error
		for i := len(moved) - 1; i >= 0; i-- {
			op := moved[i]
			if err := rename(op.to, op.from); err != nil {
				recoveryErr = errors.Join(recoveryErr, err)
			}
		}
		if recoveryErr != nil {
			return true, errors.Join(cause, fmt.Errorf("restore rollback incomplete; previous state is staged at %s: %w", prev, recoveryErr))
		}
		for i := len(created) - 1; i >= 0; i-- {
			cause = errors.Join(cause, os.Remove(created[i]))
		}
		return false, cause
	}
	for _, pair := range [][2]string{{root, prev}, {next, root}} {
		for _, item := range state {
			rel := item.Path
			from, to := filepath.Join(pair[0], rel), filepath.Join(pair[1], rel)
			if pair[0] == root && !item.HadOld {
				continue
			}
			if pair[0] == next {
				if _, err := os.Lstat(from); os.IsNotExist(err) {
					continue
				} else if err != nil {
					return undo(err)
				}
			}
			if err := makeRestoreDirectories(filepath.Dir(to), &created); err != nil {
				return undo(err)
			}
			if err := rename(from, to); err != nil {
				return undo(fmt.Errorf("swap restore state %s: %w", rel, err))
			}
			moved = append(moved, move{from, to})
		}
	}
	dirs := map[string]bool{prev: true, root: true}
	for _, op := range moved {
		dirs[filepath.Dir(op.from)] = true
		dirs[filepath.Dir(op.to)] = true
	}
	recordCreatedRestoreDirs(dirs, created)
	if err := syncRestoreDirectories(dirs, false); err != nil {
		return undo(err)
	}
	return false, nil
}
