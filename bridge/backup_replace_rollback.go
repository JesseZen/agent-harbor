package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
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
	return h.restoreReplacementArchive(ctx, jobID, rollbackJobID, targetWorkspaceID, expectedSessions, expectedMagpie, confirmed, nil)
}

func (h harborService) restoreReplacementArchive(ctx context.Context, jobID, rollbackJobID, targetWorkspaceID string, expectedSessions []string, expectedMagpie, confirmed bool, operation *freshRestoreJob) (result restoreResult, err error) {
	root, err := bridgeHome()
	if err != nil {
		return restoreResult{}, err
	}
	tx := restoreTransaction{root: root}
	if confirmed {
		if err := tx.lockParent(false); err != nil {
			return result, err
		}
		defer tx.closeParent()
		if err := tx.lockBackup(true, false); err != nil {
			return result, err
		}
		defer tx.release()
		if operation != nil {
			for _, stage := range restoreStageDirs(root) {
				if _, err := os.Lstat(stage); !os.IsNotExist(err) {
					if err != nil {
						return result, err
					}
					return result, errors.New("an interrupted restore needs recovery before restoring an archive")
				}
			}
			tx.replacementID = operation.JobID
		}
	}
	archive, archiveRoot, err := replacementArchiveForJob(root, jobID)
	if err != nil {
		return result, err
	}
	manifest := backupManifest{SourceWorkspaceID: archive.SourceWorkspaceID}
	target, err := classifyRestoreTargetMode(root, manifest, nil, true)
	if err != nil {
		return result, err
	}
	if !validID(targetWorkspaceID) {
		targetWorkspaceID = target.workspaceID
	}
	if target.workspaceID != targetWorkspaceID || archive.WorkspaceID != targetWorkspaceID {
		return result, errors.New("current workspace identity changed; review the rollback again")
	}
	local, err := backupConfigRequired(root)
	if err != nil {
		return result, err
	}
	result = restoreResult{Mode: restoreReplace, SnapshotID: archive.SnapshotID,
		ShortID: shortBackupID("", archive.SnapshotID), SourceWorkspaceID: archive.SourceWorkspaceID,
		TargetWorkspaceID: targetWorkspaceID, TargetBridgeHome: root, Repository: local.Repository,
		ManualSteps: archive.ManualSteps, Warnings: archive.Warnings, Projects: summarizeArchivedProjects(archive.ProjectFiles)}
	if err := h.reviewReplacementStop(ctx, root, &result, expectedSessions, expectedMagpie, confirmed); err != nil || !confirmed {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if operation != nil {
		if result.SnapshotID != operation.Request.SnapshotID || local.Repository != operation.Request.Repository {
			return result, errors.New("the reviewed replacement archive or backup repository changed")
		}
		if err := advanceFreshRestoreJob(root, operation.JobID, freshRestoreExtracting); err != nil {
			return result, err
		}
	}
	if err := tx.createStage(); err != nil {
		return result, err
	}
	defer tx.finish(ctx, &result, &err)
	next := tx.next
	projectStage := filepath.Join(next, "rollback-projects")
	rollbackArchive := archive
	rollbackArchive.ProjectFiles = append([]restoreReplaceProjectFile(nil), archive.ProjectFiles...)
	for i, file := range rollbackArchive.ProjectFiles {
		if !file.HadOld {
			continue
		}
		source := filepath.Join(archiveRoot, file.ArchivePath)
		if err := checkRestoreProjectArchiveFile(source); err != nil {
			return result, err
		}
		stagedPath := filepath.Join("projects", fmt.Sprint(i))
		if err := copyRestoreTree(ctx, source, filepath.Join(projectStage, stagedPath), true); err != nil {
			return result, err
		}
		rollbackArchive.ProjectFiles[i].ArchivePath = stagedPath
	}
	stateRoot := filepath.Join(archiveRoot, "state")
	var paths []string
	for _, item := range archive.Paths {
		paths = append(paths, item.Path)
		if item.HadOld {
			if err := stageRestorePath(ctx, filepath.Join(stateRoot, item.Path), filepath.Join(next, item.Path)); err != nil {
				return result, err
			}
		}
	}
	if !slices.Contains(paths, sessionSetPath) {
		paths = append(paths, sessionSetPath)
	}
	nextRegistry, err := readRestoreRegistry(next)
	if err != nil || nextRegistry.WorkspaceID != targetWorkspaceID {
		return result, errors.New("rollback archive does not belong to the current workspace")
	}
	if err := rebindArchivedProfiles(root, next, nextRegistry, &result); err != nil {
		return result, err
	}
	local.WriteAuthorized, local.ScheduleMinutes, local.WriterWorkspaceID = false, 0, targetWorkspaceID
	if err := os.MkdirAll(backupRootDir(next), 0700); err != nil {
		return result, err
	}
	if err := writeRestoreJSON(backupConfigPath(next), local); err != nil {
		return result, err
	}
	if err := tx.stopReviewed(ctx, h, manifest, target, expectedSessions, expectedMagpie); err != nil {
		return result, err
	}
	if err := tx.lockCommit(ctx, manifest, target); err != nil {
		return result, err
	}
	if err := pruneUnreferencedSessionSets(root); err != nil {
		return result, err
	}
	if err := tx.prepareSwitch(result, rollbackJobID, paths); err != nil {
		return result, err
	}
	if err := tx.archiveRollbackProjects(ctx, archive); err != nil {
		return result, err
	}
	if operation != nil && len(rollbackArchive.ProjectFiles)+len(tx.journal.ProjectDirectories)+len(tx.journal.ProjectDirectoriesToRestore) != 0 {
		if err := advanceFreshRestoreJob(root, operation.JobID, freshRestoreRestoringProjects); err != nil {
			return result, err
		}
	}
	if err := applyReplacementArchiveProjects(ctx, projectStage, rollbackArchive.ProjectFiles,
		tx.journal.ProjectDirectories, tx.journal.ProjectDirectoriesToRestore, tx.projectDirs, false); err != nil {
		return result, err
	}
	if operation != nil {
		tx.journal.ReplacementResult = replacementReceipt(result)
		if err := advanceFreshRestoreJob(root, operation.JobID, freshRestoreSwitching); err != nil {
			return result, err
		}
	}
	return result, tx.switchState()
}

func (t *restoreTransaction) archiveRollbackProjects(ctx context.Context, archive restoreReplaceArchive) error {
	create, remove := map[string]bool{}, map[string]bool{}
	for _, directory := range archive.ProjectDirectoriesToCreate {
		if err := recordMissingProjectDirs(directory, create); err != nil {
			return err
		}
	}
	for _, file := range archive.ProjectFiles {
		if err := t.archiveProjectFile(ctx, file.Directory, file.Path); err != nil {
			return err
		}
		if file.HadOld {
			if err := recordMissingProjectDirs(filepath.Dir(filepath.Join(file.Directory, file.Path)), create); err != nil {
				return err
			}
		}
	}
	for _, directory := range archive.ProjectDirectoriesToRemove {
		if err := restoreCheckPath(directory); err != nil {
			return err
		}
		if _, err := os.Lstat(directory); err == nil {
			remove[directory] = true
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	t.journal.ProjectDirectories = slices.Sorted(maps.Keys(create))
	t.journal.ProjectDirectoriesToRestore = slices.Sorted(maps.Keys(remove))
	return t.flushProjectJournal()
}

func applyReplacementArchiveProjects(ctx context.Context, archiveRoot string, files []restoreReplaceProjectFile, create, remove []string, dirs map[string]bool, recovering bool) error {
	for _, directory := range create {
		if err := makeRestoreProjectDirs(directory, dirs); err != nil {
			return err
		}
		dirs[filepath.Dir(directory)] = true
	}
	if err := restoreReplacedProjectFiles(ctx, archiveRoot, files, dirs, recovering); err != nil {
		return err
	}
	for _, directory := range slices.Backward(slices.Sorted(slices.Values(remove))) {
		if err := restoreCheckPath(directory); err != nil {
			return err
		}
		err := os.Remove(directory)
		if err == nil || os.IsNotExist(err) {
			delete(dirs, directory)
			dirs[filepath.Dir(directory)] = true
		}
		if err != nil && !os.IsNotExist(err) && !(recovering && errors.Is(err, syscall.ENOTEMPTY)) {
			return err
		}
	}
	return nil
}
