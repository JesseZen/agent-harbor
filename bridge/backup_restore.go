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

var restoreStopReviewedHook = func(h harborService, ctx context.Context, root string, sessionIDs []string) error {
	return h.stopForRestoreReviewed(ctx, root, sessionIDs)
}

var restoreStopSessionsHook = func(h harborService, ctx context.Context, root string) ([]restoreStopSession, error) {
	return h.restoreStopSessions(ctx, root)
}

var restoreStatePaths = []string{
	"sessions.json", "session_organization.json", "session_responses.json",
	"profiles.json", "magpie.json", "shortcuts.json", "workspace-hooks.json",
	"cli-clients.json", "stopped-previews", "model-race",
}

type restoreTarget struct {
	mode, workspaceID string
	initial           map[string]bool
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
	if err := recoverReplaceRestoreStageIfPresent(root); err != nil {
		return result, err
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
	}
	manifest, id, err := restoreReadManifestHook(ctx, opts.Snapshot, list)
	if err != nil {
		return result, err
	}
	if err := validateRestoreManifest(manifest, id); err != nil {
		return result, err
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
	if opts.ReplaceCurrentWorkspace && (!validID(opts.ExpectedTargetWorkspaceID) || opts.ExpectedTargetWorkspaceID != target.workspaceID) {
		return result, errors.New("current workspace identity changed; review the replacement again")
	}
	local, err := restoreLocalBackupConfig(root, target.mode, opts)
	if err != nil {
		return result, err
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
		result.StopSessions, err = restoreStopSessionsHook(h, ctx, root)
		if err != nil {
			return result, err
		}
		action, actionErr := restoreManagedAction(root)
		if actionErr != nil {
			return result, actionErr
		}
		if action == managedStopForeign || action == managedStopUnverifiable {
			return result, errors.New("managed Magpie ownership is foreign or unverifiable; inspect it before replacing the workspace")
		}
		result.StopManagedMagpie = action == managedStopOwn
		if opts.ExpectedStopSessionIDs != nil && !sameRestoreStopSessionIDs(result.StopSessions, opts.ExpectedStopSessionIDs) {
			return result, errors.New("the sessions to stop changed after preview; review the replacement again")
		}
		if !opts.DryRun && result.StopManagedMagpie != opts.ExpectedStopManagedMagpie {
			return result, errors.New("managed gateway stop requirements changed after preview; review the replacement again")
		}
	}
	if target.mode == restoreReplace && opts.OverwriteProjects && !opts.DryRun && !opts.Confirmed {
		return result, errors.New("overwriting current project files requires a separate explicit confirmation")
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
	result.Projects, err = planRestoreProjects(opts, manifest, protected)
	if err != nil {
		return result, err
	}
	if target.mode == restoreReplace && opts.ExpectedProjectTargets != nil &&
		!restoreProjectsMatchTargets(result.Projects, opts.ExpectedProjectTargets) {
		return result, errors.New("project restore targets changed after preview; review the replacement again")
	}
	if target.mode == restoreReplace && !opts.DryRun && opts.RestoreProjectsToNewDirs {
		for _, project := range result.Projects {
			if !project.WillWrite {
				return result, fmt.Errorf("new project restore target is no longer available: %s", project.TargetPath)
			}
		}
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
	if err := ctx.Err(); err != nil {
		return result, err
	}

	// Serialize bootstrapping with other restores of the same target. The
	// parent inode exists before a fresh target has a backup.lock.
	parent := filepath.Dir(root)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return result, err
	}
	parentLock, _, _, err := openVerifiedDirectory(parent, false)
	if err != nil {
		return result, err
	}
	defer parentLock.Close()
	if err := syscall.Flock(int(parentLock.Fd()), syscall.LOCK_EX); err != nil {
		return result, err
	}
	current, err := classifyRestoreTargetMode(root, manifest, nil, opts.ReplaceCurrentWorkspace)
	if err != nil {
		return result, err
	}
	if current.mode != target.mode || current.workspaceID != target.workspaceID {
		return result, errors.New("restore target changed while planning; review it again")
	}
	if target.mode == restoreReplace && current.workspaceID != opts.ExpectedTargetWorkspaceID {
		return result, errors.New("current workspace identity changed while planning; review the replacement again")
	}
	target = current
	if target.workspaceID == "" {
		target.workspaceID, err = opaqueProfileID()
		if err != nil {
			return result, err
		}
	}
	result.TargetWorkspaceID = target.workspaceID

	committed := false
	if target.mode == restoreCrossHost {
		defer func() {
			if !committed {
				cleanupRestoreBootstrap(root, target.initial)
			}
		}()
	}
	if err := ensureHome(root); err != nil {
		return result, err
	}
	if err := restoreCheckBackupPaths(root); err != nil {
		return result, err
	}
	unlock, err := acquireBackupLock(root, false)
	if err != nil {
		return result, err
	}
	defer unlock()
	if err := verifyRestoreTarget(root, manifest, target); err != nil {
		return result, err
	}
	local, err = restoreLocalBackupConfig(root, target.mode, opts)
	if err != nil {
		return result, err
	}
	opts.backendProtected, err = restoreBackendProtectedPaths(root, home, local, opts, manifest, target)
	if err != nil {
		return result, err
	}
	protected, err = restoreProtectedPaths(root, home, env, local, opts, manifest)
	if err != nil {
		return result, err
	}
	result.Projects, err = planRestoreProjects(opts, manifest, protected)
	if err != nil {
		return result, err
	}

	stage := backupRestoreStageDir(root)
	if _, err := os.Lstat(stage); !os.IsNotExist(err) {
		if err != nil {
			return result, err
		}
		return result, fmt.Errorf("unfinished restore staging exists at %s; inspect it before retrying", stage)
	}

	if opts.StopRunning && target.mode != restoreReplace {
		if err := h.stopForRestore(ctx, root); err != nil {
			return result, err
		}
	}
	if target.mode != restoreReplace {
		if err := checkRestoreQuiescent(ctx, root); err != nil {
			return result, err
		}
	} else {
		if !opts.StopRunning || opts.ExpectedStopSessionIDs == nil {
			return result, errors.New("replacement requires a reviewed stop confirmation")
		}
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		if os.IsExist(err) {
			return result, fmt.Errorf("unfinished restore staging exists at %s; inspect it before retrying", stage)
		}
		return result, err
	}
	preserveStage := false
	defer func() {
		if !preserveStage {
			if cleanupErr := os.RemoveAll(stage); cleanupErr != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("Remove the restore staging directory %s: %v", stage, cleanupErr))
			}
		}
	}()
	extract, next, prev := filepath.Join(stage, "extract"), filepath.Join(stage, "next"), filepath.Join(stage, "prev")
	for _, path := range []string{extract, next, prev} {
		if err := os.Mkdir(path, 0700); err != nil {
			return result, err
		}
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
	if err := stageRestoreState(ctx, payload, next, manifest); err != nil {
		return result, err
	}
	if err := stageRestoreBackupConfig(root, next, opts, local, target, result.Projects); err != nil {
		return result, err
	}

	rebind, err := readRestoreRebind(next, manifest)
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
	if result.Projects, err = planRestoreProjects(opts, manifest, protected); err != nil {
		return result, err
	}
	if target.mode == restoreReplace && opts.ExpectedProjectTargets != nil &&
		!restoreProjectsMatchTargets(result.Projects, opts.ExpectedProjectTargets) {
		return result, errors.New("project restore targets changed after preview; review the replacement again")
	}
	if target.mode == restoreReplace && !opts.DryRun && opts.RestoreProjectsToNewDirs {
		for _, project := range result.Projects {
			if !project.WillWrite {
				return result, fmt.Errorf("new project restore target is no longer available: %s", project.TargetPath)
			}
		}
	}
	overlays, err := planRestoreOverlays(extract, payload, home, opts, local, &result, &rebind)
	if err != nil {
		return result, err
	}
	if target.mode == restoreReplace {
		if err := rebind.write(root, next, opts, &result, time.Now().UTC()); err != nil {
			return result, err
		}
	}
	preserveCredentials := (target.mode == restoreRollback || target.mode == restoreReplace) && !manifest.IncludeCredentials
	var replaceJournal *restoreReplaceJournal
	if target.mode == restoreReplace {
		journal, journalErr := writeReplaceRestoreJournal(root, stage, next, id, manifest, opts, preserveCredentials)
		if journalErr != nil {
			return result, journalErr
		}
		replaceJournal = &journal
		replaceJournal.ManualSteps = append([]string(nil), result.ManualSteps...)
		replaceJournal.Warnings = append([]string(nil), result.Warnings...)
		if err := updateReplaceRestoreJournal(stage, *replaceJournal); err != nil {
			return result, err
		}
		defer func() {
			if !committed && !preserveStage {
				_ = os.RemoveAll(filepath.Join(root, journal.ArchiveRel))
			}
		}()
	}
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
		if err := verifyRestoreTarget(root, manifest, target); err != nil {
			return result, err
		}
		currentSessions, err := restoreStopSessionsHook(h, ctx, root)
		if err != nil {
			return result, err
		}
		if !sameRestoreStopSessionIDs(currentSessions, opts.ExpectedStopSessionIDs) {
			return result, errors.New("the sessions to stop changed after preview; review the replacement again")
		}
		action, err := restoreManagedAction(root)
		if err != nil || action == managedStopForeign || action == managedStopUnverifiable ||
			(action == managedStopOwn) != opts.ExpectedStopManagedMagpie {
			return result, errors.New("managed gateway stop requirements changed after preview; review the replacement again")
		}
		if err := restoreStopReviewedHook(h, ctx, root, opts.ExpectedStopSessionIDs); err != nil {
			return result, err
		}
	}

	unlockCommit, err := lockRestoreCommit(ctx, root)
	if err != nil {
		return result, err
	}
	defer unlockCommit()
	if err := verifyRestoreTarget(root, manifest, target); err != nil {
		return result, err
	}
	if err := checkRestoreQuiescent(ctx, root); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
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

	if preserveCredentials {
		if err := preserveRestoreCredentials(ctx, root, next, rebind.registry, &result); err != nil {
			return result, err
		}
	}
	if replaceJournal != nil {
		if err := archiveReplaceProjectOverlays(ctx, root, stage, replaceJournal, overlays); err != nil {
			return result, err
		}
		replaceJournal.Warnings = append([]string(nil), result.Warnings...)
		if err := updateReplaceRestoreJournal(stage, *replaceJournal); err != nil {
			return result, err
		}
	}
	var overlayChanges []restoreOverlayChange
	defer func() {
		if target.mode == restoreReplace {
			if committed {
				for i := len(overlayChanges) - 1; i >= 0; i-- {
					if cleanupErr := overlayChanges[i].finish(true); cleanupErr != nil {
						result.Warnings = append(result.Warnings, cleanupErr.Error())
					}
				}
				return
			}
			for i := len(overlayChanges) - 1; i >= 0; i-- {
				if cleanupErr := overlayChanges[i].finish(false); cleanupErr != nil {
					err = errors.Join(err, cleanupErr)
				}
			}
			if replaceJournal == nil {
				return
			}
			archive, recovered, recoveryErr := recoverInterruptedReplace(root)
			if recoveryErr != nil {
				preserveStage = true
				result.OldStateArchive = filepath.Join(stage, "prev")
				result.Warnings = append(result.Warnings, fmt.Sprintf("Could not restore the previous workspace state; recovery data remains at %s: %v", stage, recoveryErr))
				err = errors.Join(err, recoveryErr)
			} else if recovered {
				preserveStage = false
				if archive != "" {
					committed, result.OldStateArchive, err = true, archive, nil
				}
			}
			return
		}
		for i := len(overlayChanges) - 1; i >= 0; i-- {
			if cleanupErr := overlayChanges[i].finish(committed); cleanupErr != nil {
				if committed {
					result.Warnings = append(result.Warnings, cleanupErr.Error())
				} else {
					err = errors.Join(err, cleanupErr)
				}
			}
		}
	}()
	for _, overlay := range overlays {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		change, err := overlay.apply(ctx)
		if change.root != nil || len(change.directories) != 0 {
			overlayChanges = append(overlayChanges, change)
		}
		if err != nil {
			return result, err
		}
	}
	if target.mode == restoreReplace {
		if err := refreshReboundProjectIdentities(next); err != nil {
			return result, err
		}
	} else if err := rebind.write(root, next, opts, &result, time.Now().UTC()); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if target.mode == restoreReplace {
		preserveStage, err = swapRestoreState(root, next, prev, manifest, opts.SavePassword, preserveCredentials, restoreReplaceRename)
		if err != nil {
			return result, err
		}
		replaceJournal.Phase = "committed"
		if err = updateReplaceRestoreJournal(stage, *replaceJournal); err != nil {
			replaceJournal.Phase = "switching"
			return result, err
		}
		committed = true
		result.OldStateArchive, err = archiveReplacedState(root, stage, prev, *replaceJournal)
		if err != nil {
			preserveStage = true
			result.OldStateArchive = filepath.Join(stage, "prev")
			result.Warnings = append(result.Warnings, fmt.Sprintf("The replacement is active, but its old-state archive needs recovery at %s: %v", result.OldStateArchive, err))
			return result, err
		}
		preserveStage = false
	} else {
		preserveStage, err = swapRestoreState(root, next, prev, manifest, opts.SavePassword, preserveCredentials, os.Rename)
	}
	if err != nil {
		return result, err
	}
	committed = true
	if root != manifest.SourceBridgeHome {
		rebind.installHooks(ctx, root, &result)
	}
	return result, nil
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
	if m.Version != backupManifestVersion || !validID(m.SourceWorkspaceID) ||
		!cleanRestorePath(m.SourceBridgeHome) || m.SourceBridgeHome == "/" ||
		m.StageHarborPath != backupStageHarborDir(m.SourceBridgeHome) {
		return errors.New("invalid or unsupported Harbor snapshot manifest")
	}
	return nil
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
		f, err := openPrivateRegularReadOnly(filepath.Join(root, ".agent-harbor-bridge"), 64)
		if err != nil {
			return t, err
		}
		info, statErr := f.Stat()
		data, err := io.ReadAll(f)
		_ = f.Close()
		if statErr != nil || info.Mode().Perm() != 0600 || err != nil || string(data) != "agent-harbor-bridge-state-v1\n" {
			return t, errors.New("invalid bridge state ownership marker")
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
	prepared := remote.ID != "" && t.initial["herdr"] && t.initial[".agent-harbor-bridge"]
	if prepared && t.initial["sessions.json"] {
		var existingSessions []session
		if err := readRestoreJSON(filepath.Join(root, "sessions.json"), &existingSessions); err != nil || len(existingSessions) > 0 {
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
			name == "sessions.json" || name == "cli-clients.json" || name == "cli-update-cache.json" ||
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
	if current.mode != expected.mode || (expected.mode == restoreReplace && current.workspaceID != expected.workspaceID) ||
		(expected.mode != restoreReplace && current.workspaceID != "" && current.workspaceID != expected.workspaceID) ||
		(expected.initial["remote-context.json"] && current.workspaceID != expected.workspaceID) {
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
	var match, target string
	for from, to := range mappings {
		if len(from) > len(match) && restoreContains(from, path) {
			match, target = from, to
		}
	}
	if match == "" {
		return path
	}
	rel, _ := filepath.Rel(match, path)
	return filepath.Join(target, rel)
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
		target := restoreMappedPath(p.OriginalPath, opts.MapDirs)
		explicit := false
		for source := range opts.MapDirs {
			explicit = explicit || restoreContains(source, p.OriginalPath)
		}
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

func stageRestoreBackupConfig(root, next string, opts restoreOptions, local backupConfig, t restoreTarget, projects []restoreProjectPlan) error {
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
	}
	if (t.mode == restoreRollback || t.mode == restoreReplace) && local.Version != 0 {
		// A read-only repository override must not redirect the live
		// schedule or repurpose that repository's credential files.
		cfg.Repository, cfg.TargetFilesystemID = local.Repository, local.TargetFilesystemID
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
	if err := validateBackupConfig(cfg); err != nil {
		return err
	}
	if err := checkBackupStorageLocations(root, cfg, false); err != nil {
		return err
	}
	mappings := restoreSessionMappings(projects, opts.MapDirs)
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

func checkRestoreQuiescent(ctx context.Context, root string) error {
	var sessions []session
	if err := readRestoreJSON(filepath.Join(root, "sessions.json"), &sessions); err != nil && !os.IsNotExist(err) {
		return err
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
	action, err := restoreManagedAction(root)
	if err != nil {
		return err
	}
	switch action {
	case managedStopOwn:
		return errors.New("managed Magpie is running; stop it before restoring")
	case managedStopForeign, managedStopUnverifiable:
		return errors.New("managed Magpie ownership is foreign or unverifiable; inspect it before restoring")
	}
	return ctx.Err()
}

var restoreStopEnvironment sync.Mutex

func (h harborService) stopForRestore(ctx context.Context, root string) error {
	return h.stopForRestoreExpected(ctx, root, nil)
}

func (h harborService) stopForRestoreReviewed(ctx context.Context, root string, expected []string) error {
	return h.stopForRestoreExpected(ctx, root, expected)
}

func (h harborService) restoreStopSessions(ctx context.Context, root string) ([]restoreStopSession, error) {
	var saved []session
	if err := readRestoreJSON(filepath.Join(root, "sessions.json"), &saved); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(saved) == 0 {
		return []restoreStopSession{}, nil
	}
	views, err := h.ListContext(ctx)
	if err != nil {
		return nil, err
	}
	return restoreStopSessionsFromViews(views), nil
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

func sameRestoreStopSessionIDs(sessions []restoreStopSession, expected []string) bool {
	if expected == nil {
		return false
	}
	actual := make([]string, 0, len(sessions))
	for _, session := range sessions {
		actual = append(actual, session.ID)
	}
	sort.Strings(actual)
	expected = append([]string(nil), expected...)
	sort.Strings(expected)
	return slices.Equal(actual, expected)
}

func restoreSessionIDs(sessions []restoreStopSession) []string {
	result := make([]string, 0, len(sessions))
	for _, session := range sessions {
		result = append(result, session.ID)
	}
	sort.Strings(result)
	return result
}

func (h harborService) stopForRestoreExpected(ctx context.Context, root string, expected []string) error {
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
	if action == managedStopForeign || action == managedStopUnverifiable {
		return errors.New("managed Magpie ownership is foreign or unverifiable; inspect it before restoring")
	}
	// Avoid calling the session service on a fresh workspace. It creates
	// session locks and can populate legacy state as part of normal reads.
	var sessions []session
	if err := readRestoreJSON(filepath.Join(root, "sessions.json"), &sessions); err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(sessions) != 0 {
		views, err := h.ListContext(ctx)
		if err != nil {
			return err
		}
		active := restoreStopSessionsFromViews(views)
		if expected != nil && !slices.Equal(restoreSessionIDs(active), sortedRestoreIDs(expected)) {
			return errors.New("the sessions to stop changed before shutdown; review the replacement again")
		}
		for _, v := range views {
			if !v.External && containsRestoreSessionID(expected, v.ID) && (v.Running || v.ProcessGroup > 1 && processGroupActive(v.ProcessGroup)) {
				if err := h.stop(sessionApproval{Session: v.session, Observation: &v.Runtime, Confirmed: true}, false); err != nil {
					return fmt.Errorf("stop session %s for restore: %w", v.ID, err)
				}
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

func containsRestoreSessionID(expected []string, id string) bool {
	if expected == nil {
		return true
	}
	return slices.Contains(expected, id)
}

func restoreStateSwapPaths(m backupManifest, savePassword, saveBackendEnv, preserveCredentials bool) []string {
	paths := append(append([]string{}, restoreStatePaths...), "profiles", "backup/backup.json")
	if savePassword {
		paths = append(paths, "backup/repo.key")
	}
	if saveBackendEnv {
		paths = append(paths, "backup/backend.env")
	}
	if m.ManagedMagpie != nil && m.IncludeCredentials || preserveCredentials {
		paths = append(paths, "magpie/bin/data", "magpie/home", "magpie/web.key", "magpie/instance.json")
	}
	return paths
}

// Stage every previous path before publishing any replacement. Reverse
// completed renames on failure, keeping prev on disk if recovery itself fails.
func swapRestoreState(root, next, prev string, m backupManifest, savePassword, preserveCredentials bool, rename func(string, string) error) (bool, error) {
	_, err := os.Lstat(backupBackendEnvPath(next))
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	paths := restoreStateSwapPaths(m, savePassword, err == nil, preserveCredentials)
	return swapRestorePaths(root, next, prev, paths, rename)
}

func swapRestorePaths(root, next, prev string, paths []string, rename func(string, string) error) (bool, error) {
	for _, rel := range paths {
		if err := restoreCheckPath(filepath.Dir(filepath.Join(root, rel))); err != nil {
			return false, err
		}
	}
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
		for _, rel := range paths {
			from, to := filepath.Join(pair[0], rel), filepath.Join(pair[1], rel)
			if _, err := os.Lstat(from); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return undo(err)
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
	var ordered []string
	for dir := range dirs {
		ordered = append(ordered, dir)
	}
	sort.Strings(ordered)
	for _, dir := range ordered {
		f, err := os.Open(dir)
		if err != nil {
			return undo(err)
		}
		err = f.Sync()
		_ = f.Close()
		if err != nil {
			return undo(err)
		}
	}
	return false, nil
}
