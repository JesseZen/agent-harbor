package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

func summarizeArchivedProjects(files []restoreReplaceProjectFile) []restoreProjectPlan {
	counts := map[string]int{}
	for _, file := range files {
		counts[file.Directory]++
	}
	projects := make([]restoreProjectPlan, 0, len(counts))
	for directory, count := range counts {
		projects = append(projects, restoreProjectPlan{SourcePath: directory, TargetPath: directory,
			FileCount: count, WillWrite: true, ExistingNonEmpty: true})
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].TargetPath < projects[j].TargetPath })
	return projects
}

func formatReplacementRollbackPreview(result restoreResult) string {
	var output strings.Builder
	fmt.Fprintf(&output, "Rollback preview for workspace %s\n", result.TargetWorkspaceID)
	fmt.Fprintf(&output, "Managed sessions to stop: %d\n", len(result.StopSessions))
	if result.StopManagedMagpie {
		output.WriteString("Managed Magpie gateway will stop.\n")
	}
	for _, session := range result.StopSessions {
		name := session.Name
		if name == "" {
			name = shortBackupID("", session.ID)
		}
		fmt.Fprintf(&output, "  • %s · %s · %s\n", name, session.Client, session.State)
	}
	for _, project := range result.Projects {
		fmt.Fprintf(&output, "Restore %d files to %s (existing files will be replaced)\n", project.FileCount, project.TargetPath)
	}
	return output.String()
}

func (h harborService) RestoreReplacementArchive(ctx context.Context, jobID, rollbackJobID, targetWorkspaceID string, expectedSessions []string, expectedMagpie, confirmed bool) (result restoreResult, err error) {
	root, err := bridgeHome()
	if err != nil {
		return restoreResult{}, err
	}
	_, archive, archiveRoot, err := replacementArchiveForJob(root, jobID)
	if err != nil {
		return restoreResult{}, err
	}
	current, err := readRestoreRegistry(root)
	if err != nil {
		return restoreResult{}, err
	}
	if !validID(targetWorkspaceID) {
		targetWorkspaceID = current.WorkspaceID
	}
	if current.WorkspaceID != targetWorkspaceID || archive.WorkspaceID != targetWorkspaceID {
		return restoreResult{}, errors.New("current workspace identity changed; review the rollback again")
	}
	if remote, err := readRemoteWorkspace(root); err == nil && remote.ID != targetWorkspaceID {
		return restoreResult{}, errors.New("remote workspace identity does not match the current Harbor workspace")
	} else if err != nil && !os.IsNotExist(err) {
		return restoreResult{}, err
	}
	stopSessions, err := restoreStopSessionsHook(h, ctx, root)
	if err != nil {
		return restoreResult{}, err
	}
	action, err := restoreManagedAction(root)
	if err != nil {
		return restoreResult{}, err
	}
	if action == managedStopForeign || action == managedStopUnverifiable {
		return restoreResult{}, errors.New("managed Magpie ownership is foreign or unverifiable; inspect it before rollback")
	}
	result = restoreResult{Mode: restoreReplace, SnapshotID: archive.SnapshotID,
		ShortID: shortBackupID("", archive.SnapshotID), SourceWorkspaceID: archive.SourceWorkspaceID,
		TargetWorkspaceID: targetWorkspaceID, TargetBridgeHome: root, StopSessions: stopSessions,
		StopManagedMagpie: action == managedStopOwn, WriteAuthorized: false,
		ManualSteps: append([]string(nil), archive.ManualSteps...), Warnings: append([]string(nil), archive.Warnings...)}
	projectCounts := map[string]int{}
	for _, file := range archive.ProjectFiles {
		projectCounts[file.Directory]++
	}
	for directory, count := range projectCounts {
		result.Projects = append(result.Projects, restoreProjectPlan{SourcePath: directory, TargetPath: directory,
			FileCount: count, WillWrite: true, ExistingNonEmpty: true})
	}
	sort.Slice(result.Projects, func(i, j int) bool { return result.Projects[i].TargetPath < result.Projects[j].TargetPath })
	if !confirmed {
		return result, nil
	}
	if expectedSessions == nil || !sameRestoreStopSessionIDs(stopSessions, expectedSessions) || result.StopManagedMagpie != expectedMagpie {
		return result, errors.New("sessions or managed gateway changed after rollback preview; review it again")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	parent := filepath.Dir(root)
	parentFile, _, _, err := openVerifiedDirectory(parent, false)
	if err != nil {
		return result, err
	}
	defer parentFile.Close()
	if err := syscall.Flock(int(parentFile.Fd()), syscall.LOCK_EX); err != nil {
		return result, err
	}
	if err := verifyReplacementRollbackTarget(root, targetWorkspaceID); err != nil {
		return result, err
	}
	unlockBackup, err := acquireBackupLock(root, false)
	if err != nil {
		return result, err
	}
	defer unlockBackup()
	if err := verifyReplacementRollbackTarget(root, targetWorkspaceID); err != nil {
		return result, err
	}
	local, ok, err := readBackupConfig(root)
	if err != nil || !ok {
		if err == nil {
			err = errBackupNotConfigured
		}
		return result, err
	}
	stage := backupRestoreStageDir(root)
	if _, err := os.Lstat(stage); !os.IsNotExist(err) {
		if err != nil {
			return result, err
		}
		return result, fmt.Errorf("unfinished restore staging exists at %s; inspect it before rollback", stage)
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return result, err
	}
	var archiveRel string
	keepStage, journalWritten, committed := false, false, false
	defer func() {
		if journalWritten && !committed && !keepStage {
			archive, recovered, recoveryErr := recoverInterruptedReplace(root)
			if recoveryErr != nil {
				keepStage = true
				result.Warnings = append(result.Warnings, fmt.Sprintf("Rollback recovery data remains at %s: %v", stage, recoveryErr))
				err = errors.Join(err, recoveryErr)
			} else if recovered && archive != "" {
				committed, result.OldStateArchive, err = true, archive, nil
			}
		}
		if !keepStage {
			if !committed && archiveRel != "" {
				_ = os.RemoveAll(filepath.Join(root, archiveRel))
			}
			_ = os.RemoveAll(stage)
		}
	}()
	next, prev := filepath.Join(stage, "next"), filepath.Join(stage, "prev")
	if err := os.Mkdir(next, 0700); err != nil {
		return result, err
	}
	if err := os.Mkdir(prev, 0700); err != nil {
		return result, err
	}
	projectStage := filepath.Join(next, "rollback-projects")
	rollbackArchive := archive
	rollbackArchive.ProjectFiles = append([]restoreReplaceProjectFile(nil), archive.ProjectFiles...)
	for i, file := range rollbackArchive.ProjectFiles {
		if !file.HadOld {
			continue
		}
		source := filepath.Join(archiveRoot, file.ArchivePath)
		if err := restoreCheckPath(filepath.Dir(source)); err != nil {
			return result, err
		}
		info, err := os.Lstat(source)
		if err != nil {
			return result, fmt.Errorf("replacement project archive is missing %s: %w", file.Path, err)
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return result, fmt.Errorf("replacement project archive is not a regular file: %s", file.Path)
		}
		stagedPath := filepath.Join("projects", fmt.Sprintf("%d", i), file.Path)
		if err := copyRestoreTree(ctx, source, filepath.Join(projectStage, stagedPath), true); err != nil {
			return result, err
		}
		rollbackArchive.ProjectFiles[i].ArchivePath = stagedPath
	}
	stateRoot := filepath.Join(archiveRoot, "state")
	for _, item := range archive.Paths {
		if item.HadOld {
			if err := stageRestorePath(ctx, filepath.Join(stateRoot, item.Path), filepath.Join(next, item.Path)); err != nil {
				return result, err
			}
		}
	}
	nextRegistry, err := readRestoreRegistry(next)
	if err != nil || nextRegistry.WorkspaceID != targetWorkspaceID {
		return result, errors.New("rollback archive does not belong to the current workspace")
	}
	var sessions []session
	if err := readRestoreJSON(filepath.Join(next, "sessions.json"), &sessions); err != nil && !os.IsNotExist(err) {
		return result, err
	}
	result.ReboundProfiles, result.RestoredSessions = len(nextRegistry.Profiles), len(sessions)
	local.WriteAuthorized, local.ScheduleMinutes, local.WriterWorkspaceID = false, 0, targetWorkspaceID
	if err := os.MkdirAll(backupRootDir(next), 0700); err != nil {
		return result, err
	}
	if err := writeRestoreJSON(backupConfigPath(next), local); err != nil {
		return result, err
	}
	archiveID, err := opaqueProfileID()
	if err != nil {
		return result, err
	}
	archiveRel = filepath.Join("backup", "replace-archives", archiveID)
	journal := restoreReplaceJournal{Version: restoreReplaceJournalVersion, Phase: "switching",
		SnapshotID: archive.SnapshotID, JobID: rollbackJobID, SourceWorkspaceID: archive.SourceWorkspaceID,
		TargetWorkspaceID: targetWorkspaceID, ArchiveRel: archiveRel,
		CreatedAt: time.Now().UTC(), ProjectDirectoriesToRestore: append([]string(nil), archive.ProjectDirectoriesToRemove...)}
	for _, item := range archive.Paths {
		_, statErr := os.Lstat(filepath.Join(root, item.Path))
		if statErr != nil && !os.IsNotExist(statErr) {
			return result, statErr
		}
		journal.Paths = append(journal.Paths, restoreReplaceJournalEntry{Path: item.Path, HadOld: statErr == nil})
	}
	archiveTarget := filepath.Join(root, journal.ArchiveRel)
	if err := updateReplaceRestoreJournal(stage, journal); err != nil {
		return result, err
	}
	journalWritten = true
	if err := verifyReplacementRollbackTarget(root, targetWorkspaceID); err != nil {
		return result, err
	}
	currentSessions, err := restoreStopSessionsHook(h, ctx, root)
	if err != nil || !sameRestoreStopSessionIDs(currentSessions, expectedSessions) {
		return result, errors.New("sessions to stop changed after rollback preview; review it again")
	}
	currentAction, err := restoreManagedAction(root)
	if err != nil || currentAction == managedStopForeign || currentAction == managedStopUnverifiable ||
		(currentAction == managedStopOwn) != expectedMagpie {
		return result, errors.New("managed gateway stop requirements changed after rollback preview; review it again")
	}
	if err := restoreStopReviewedHook(h, ctx, root, expectedSessions); err != nil {
		return result, err
	}
	unlockCommit, err := lockRestoreCommit(ctx, root)
	if err != nil {
		return result, err
	}
	defer unlockCommit()
	if err := verifyReplacementRollbackTarget(root, targetWorkspaceID); err != nil {
		return result, err
	}
	if err := checkRestoreQuiescent(ctx, root); err != nil {
		return result, err
	}
	if err := os.MkdirAll(archiveTarget, 0700); err != nil {
		return result, err
	}
	for i, file := range archive.ProjectFiles {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		target := filepath.Join(file.Directory, file.Path)
		if err := restoreCheckPath(filepath.Dir(target)); err != nil {
			return result, err
		}
		info, statErr := os.Lstat(target)
		if statErr != nil && !os.IsNotExist(statErr) {
			return result, statErr
		}
		previous := restoreReplaceProjectFile{Directory: file.Directory, Path: file.Path, HadOld: statErr == nil}
		if previous.HadOld {
			if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
				return result, fmt.Errorf("rollback project destination is not a regular file: %s", target)
			}
			if info.Mode().IsRegular() {
				previous.Mode = uint32(info.Mode().Perm())
			}
			previous.ArchivePath = filepath.Join("projects", fmt.Sprintf("%d", i), file.Path)
			if err := copyRestoreTree(ctx, target, filepath.Join(archiveTarget, previous.ArchivePath), true); err != nil {
				return result, err
			}
		}
		journal.ProjectFiles = append(journal.ProjectFiles, previous)
		if err := updateReplaceRestoreJournal(stage, journal); err != nil {
			return result, err
		}
	}
	if err := applyReplacementArchiveProjects(ctx, projectStage, rollbackArchive, &journal, stage); err != nil {
		return result, err
	}
	paths := make([]string, 0, len(archive.Paths))
	for _, item := range archive.Paths {
		paths = append(paths, item.Path)
	}
	if _, err := swapRestorePaths(root, next, prev, paths, restoreReplaceRename); err != nil {
		return result, err
	}
	journal.Phase = "committed"
	if err := updateReplaceRestoreJournal(stage, journal); err != nil {
		journal.Phase = "switching"
		return result, err
	}
	committed = true
	result.OldStateArchive, err = archiveReplacedState(root, stage, prev, journal)
	if err != nil {
		keepStage = true
		return result, err
	}
	keepStage = false
	return result, nil
}

func verifyReplacementRollbackTarget(root, expectedWorkspaceID string) error {
	registry, err := readRestoreRegistry(root)
	if err != nil {
		return err
	}
	if registry.WorkspaceID != expectedWorkspaceID {
		return errors.New("current workspace identity changed; review the rollback again")
	}
	if remote, err := readRemoteWorkspace(root); err == nil && remote.ID != expectedWorkspaceID {
		return errors.New("remote workspace identity does not match the current Harbor workspace")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func applyReplacementArchiveProjects(ctx context.Context, archiveRoot string, archive restoreReplaceArchive, journal *restoreReplaceJournal, stage string) error {
	for _, directory := range archive.ProjectDirectoriesToCreate {
		if _, err := os.Lstat(directory); os.IsNotExist(err) {
			journal.ProjectDirectories = append(journal.ProjectDirectories, directory)
			if err := updateReplaceRestoreJournal(stage, *journal); err != nil {
				return err
			}
			if err := os.MkdirAll(directory, 0700); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	for _, file := range archive.ProjectFiles {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := filepath.Join(file.Directory, file.Path)
		if err := restoreCheckPath(filepath.Dir(target)); err != nil {
			return err
		}
		if file.HadOld {
			source := filepath.Join(archiveRoot, file.ArchivePath)
			if err := checkRestoreProjectArchiveFile(source); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				return err
			}
			if err := restoreReplaceProjectFileFromArchive(ctx, source, target, file); err != nil {
				return err
			}
		} else if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for i := len(archive.ProjectDirectoriesToRemove) - 1; i >= 0; i-- {
		directory := archive.ProjectDirectoriesToRemove[i]
		if err := restoreCheckPath(filepath.Dir(directory)); err != nil {
			return err
		}
		journal.ProjectDirectoriesToRestore = append(journal.ProjectDirectoriesToRestore, directory)
		if err := updateReplaceRestoreJournal(stage, *journal); err != nil {
			return err
		}
		if err := os.Remove(directory); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
