package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const restoreReplaceJournalVersion = 1

var restoreReplaceRename = os.Rename

type restoreReplaceJournal struct {
	Version                     int                          `json:"version"`
	Phase                       string                       `json:"phase"`
	SnapshotID                  string                       `json:"snapshot_id"`
	JobID                       string                       `json:"job_id,omitempty"`
	SourceWorkspaceID           string                       `json:"source_workspace_id"`
	TargetWorkspaceID           string                       `json:"target_workspace_id"`
	ArchiveRel                  string                       `json:"archive_rel"`
	Paths                       []restoreReplaceJournalEntry `json:"paths"`
	ProjectFiles                []restoreReplaceProjectFile  `json:"project_files,omitempty"`
	ProjectDirectories          []string                     `json:"project_directories,omitempty"`
	ProjectDirectoriesToRestore []string                     `json:"project_directories_to_restore,omitempty"`
	ManualSteps                 []string                     `json:"manual_steps,omitempty"`
	Warnings                    []string                     `json:"warnings,omitempty"`
	CreatedAt                   time.Time                    `json:"created_at"`
}

type restoreReplaceJournalEntry struct {
	Path   string `json:"path"`
	HadOld bool   `json:"had_old"`
}

type restoreReplaceProjectFile struct {
	Directory   string `json:"directory"`
	Path        string `json:"path"`
	HadOld      bool   `json:"had_old"`
	ArchivePath string `json:"archive_path,omitempty"`
	Mode        uint32 `json:"mode,omitempty"`
}

type restoreReplaceArchive struct {
	Version                    int                          `json:"version"`
	SnapshotID                 string                       `json:"snapshot_id"`
	JobID                      string                       `json:"job_id,omitempty"`
	SourceWorkspaceID          string                       `json:"source_workspace_id"`
	WorkspaceID                string                       `json:"workspace_id"`
	CreatedAt                  time.Time                    `json:"created_at"`
	StateDirectory             string                       `json:"state_directory"`
	Paths                      []restoreReplaceJournalEntry `json:"paths"`
	ProjectFiles               []restoreReplaceProjectFile  `json:"project_files,omitempty"`
	ProjectDirectoriesToRemove []string                     `json:"project_directories_to_remove,omitempty"`
	ProjectDirectoriesToCreate []string                     `json:"project_directories_to_create,omitempty"`
	ManualSteps                []string                     `json:"manual_steps,omitempty"`
	Warnings                   []string                     `json:"warnings,omitempty"`
}

func restoreReplaceJournalFile(stage string) string {
	return filepath.Join(stage, "replace-journal.json")
}

func writeReplaceRestoreJournal(root, stage, next, snapshotID string, manifest backupManifest, opts restoreOptions, preserveCredentials bool) (restoreReplaceJournal, error) {
	var journal restoreReplaceJournal
	if !validID(opts.ExpectedTargetWorkspaceID) {
		return journal, errors.New("replace journal requires a verified current workspace ID")
	}
	_, backendEnvErr := os.Lstat(backupBackendEnvPath(next))
	if backendEnvErr != nil && !os.IsNotExist(backendEnvErr) {
		return journal, backendEnvErr
	}
	paths := restoreStateSwapPaths(manifest, opts.SavePassword, backendEnvErr == nil, preserveCredentials)
	archiveID, err := opaqueProfileID()
	if err != nil {
		return journal, err
	}
	journal = restoreReplaceJournal{
		Version: restoreReplaceJournalVersion, Phase: "switching", SnapshotID: snapshotID, JobID: opts.ReplacementJobID,
		SourceWorkspaceID: manifest.SourceWorkspaceID, TargetWorkspaceID: opts.ExpectedTargetWorkspaceID,
		ArchiveRel: filepath.Join("backup", "replace-archives", archiveID), CreatedAt: time.Now().UTC(),
	}
	for _, rel := range paths {
		if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
			return restoreReplaceJournal{}, errors.New("replace journal contains an unsafe state path")
		}
		_, err := os.Lstat(filepath.Join(root, rel))
		if err != nil && !os.IsNotExist(err) {
			return restoreReplaceJournal{}, err
		}
		journal.Paths = append(journal.Paths, restoreReplaceJournalEntry{Path: rel, HadOld: err == nil})
	}
	if err := writeRestoreJSON(restoreReplaceJournalFile(stage), journal); err != nil {
		return restoreReplaceJournal{}, err
	}
	return journal, syncRestoreDirectory(stage)
}

func syncRestoreDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = f.Sync()
	return errors.Join(err, f.Close())
}

func updateReplaceRestoreJournal(stage string, journal restoreReplaceJournal) error {
	if err := writeRestoreJSON(restoreReplaceJournalFile(stage), journal); err != nil {
		return err
	}
	return syncRestoreDirectory(stage)
}

func archiveReplacedState(root, stage, prev string, journal restoreReplaceJournal) (string, error) {
	archiveRoot := filepath.Join(root, journal.ArchiveRel)
	if err := os.MkdirAll(archiveRoot, 0700); err != nil {
		return "", err
	}
	paths := append([]restoreReplaceJournalEntry(nil), journal.Paths...)
	sort.Slice(paths, func(i, j int) bool { return paths[i].Path < paths[j].Path })
	archive := restoreReplaceArchive{
		Version: restoreReplaceJournalVersion, SnapshotID: journal.SnapshotID, JobID: journal.JobID,
		SourceWorkspaceID: journal.SourceWorkspaceID, WorkspaceID: journal.TargetWorkspaceID,
		CreatedAt: journal.CreatedAt, StateDirectory: filepath.Join(journal.ArchiveRel, "state"), Paths: paths,
		ProjectFiles:               journal.ProjectFiles,
		ProjectDirectoriesToRemove: journal.ProjectDirectories,
		ProjectDirectoriesToCreate: journal.ProjectDirectoriesToRestore,
		ManualSteps:                journal.ManualSteps,
		Warnings:                   journal.Warnings,
	}
	if err := writeRestoreJSON(filepath.Join(archiveRoot, "archive.json"), archive); err != nil {
		return "", err
	}
	statePath := filepath.Join(archiveRoot, "state")
	if _, err := os.Lstat(prev); err == nil {
		if _, stateErr := os.Lstat(statePath); stateErr == nil {
			return "", errors.New("replace archive state already exists")
		} else if !os.IsNotExist(stateErr) {
			return "", stateErr
		}
		if err := restoreReplaceRename(prev, statePath); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	} else if _, err := os.Lstat(statePath); os.IsNotExist(err) {
		return "", errors.New("previous workspace state is missing from the replace archive")
	}
	if err := syncRestoreDirectory(archiveRoot); err != nil {
		return "", err
	}
	journal.Phase = "archived"
	if err := updateReplaceRestoreJournal(stage, journal); err != nil {
		return "", err
	}
	return archiveRoot, nil
}

func recoverInterruptedReplace(root string) (string, bool, error) {
	stage := backupRestoreStageDir(root)
	var journal restoreReplaceJournal
	if err := readRestoreJSON(restoreReplaceJournalFile(stage), &journal); err != nil {
		if os.IsNotExist(err) {
			return "", false, fmt.Errorf("unfinished restore staging exists at %s; inspect it before retrying", stage)
		}
		return "", false, err
	}
	if err := validateReplaceRestoreJournal(journal); err != nil {
		return "", false, err
	}
	if journal.Phase == "committed" || journal.Phase == "archived" {
		archive, err := archiveReplacedState(root, stage, filepath.Join(stage, "prev"), journal)
		if err != nil {
			return "", false, fmt.Errorf("replacement completed but its old-state archive needs recovery at %s: %w", stage, err)
		}
		if err := os.RemoveAll(stage); err != nil {
			return archive, true, err
		}
		return archive, true, nil
	}
	if journal.Phase != "switching" {
		return "", false, errors.New("replace journal has an unsupported transaction phase")
	}
	if err := restoreReplacedProjectFiles(root, journal); err != nil {
		return "", false, err
	}
	for _, directory := range journal.ProjectDirectoriesToRestore {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return "", false, err
		}
	}
	for i := len(journal.ProjectDirectories) - 1; i >= 0; i-- {
		directory := journal.ProjectDirectories[i]
		if err := restoreCheckPath(filepath.Dir(directory)); err != nil {
			return "", false, err
		}
		if err := os.Remove(directory); err != nil && !os.IsNotExist(err) {
			return "", false, err
		}
	}
	prev := filepath.Join(stage, "prev")
	for i := len(journal.Paths) - 1; i >= 0; i-- {
		item := journal.Paths[i]
		current := filepath.Join(root, item.Path)
		old := filepath.Join(prev, item.Path)
		if item.HadOld {
			if _, err := os.Lstat(old); err == nil {
				if err := os.RemoveAll(current); err != nil {
					return "", false, err
				}
				if err := os.MkdirAll(filepath.Dir(current), 0700); err != nil {
					return "", false, err
				}
				if err := restoreReplaceRename(old, current); err != nil {
					return "", false, err
				}
			} else if os.IsNotExist(err) {
				if _, currentErr := os.Lstat(current); os.IsNotExist(currentErr) {
					return "", false, fmt.Errorf("previous state for %s is missing from both target and restore journal", item.Path)
				} else if currentErr != nil {
					return "", false, currentErr
				}
			} else {
				return "", false, err
			}
		} else if err := os.RemoveAll(current); err != nil {
			return "", false, err
		}
	}
	if err := syncRestoreDirectory(root); err != nil {
		return "", false, err
	}
	if err := os.RemoveAll(stage); err != nil {
		return "", false, err
	}
	return "", true, nil
}

func validateReplaceRestoreJournal(journal restoreReplaceJournal) error {
	if journal.Version != restoreReplaceJournalVersion || journal.Phase == "" ||
		!validRestoreSnapshotID(journal.SnapshotID) || !validID(journal.SourceWorkspaceID) ||
		!validID(journal.TargetWorkspaceID) || journal.SourceWorkspaceID == journal.TargetWorkspaceID ||
		journal.JobID != "" && !validID(journal.JobID) ||
		filepath.Dir(journal.ArchiveRel) != filepath.Join("backup", "replace-archives") ||
		!validID(filepath.Base(journal.ArchiveRel)) {
		return errors.New("invalid replace restore journal")
	}
	allowed := map[string]bool{}
	for _, rel := range append(append([]string{}, restoreStatePaths...), "profiles", "backup/backup.json", "backup/repo.key", "backup/backend.env", "magpie/bin/data", "magpie/home", "magpie/web.key", "magpie/instance.json") {
		allowed[rel] = true
	}
	seen := map[string]bool{}
	for _, item := range journal.Paths {
		if !allowed[item.Path] || seen[item.Path] || !filepath.IsLocal(item.Path) || filepath.Clean(item.Path) != item.Path {
			return errors.New("replace journal contains an invalid state path")
		}
		seen[item.Path] = true
	}
	for _, file := range journal.ProjectFiles {
		if !cleanRestorePath(file.Directory) || file.Directory == "/" || file.Path == "." ||
			!filepath.IsLocal(file.Path) || filepath.Clean(file.Path) != file.Path ||
			file.HadOld && (!filepath.IsLocal(file.ArchivePath) || filepath.Clean(file.ArchivePath) != file.ArchivePath) ||
			file.Mode&^0777 != 0 {
			return errors.New("replace journal contains an invalid project path")
		}
	}
	for _, directory := range append(append([]string(nil), journal.ProjectDirectories...), journal.ProjectDirectoriesToRestore...) {
		if !cleanRestorePath(directory) || directory == "/" {
			return errors.New("replace journal contains an invalid project directory")
		}
	}
	if len(journal.Paths) == 0 {
		return errors.New("replace journal contains no state paths")
	}
	return nil
}

func archiveReplaceProjectOverlays(ctx context.Context, root, stage string, journal *restoreReplaceJournal, overlays []restoreOverlay) error {
	archiveRoot := filepath.Join(root, journal.ArchiveRel)
	for projectIndex, overlay := range overlays {
		if _, err := os.Lstat(overlay.target); os.IsNotExist(err) {
			journal.ProjectDirectories = append(journal.ProjectDirectories, overlay.target)
		} else if err != nil {
			return err
		}
		for _, entry := range overlay.entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			target := filepath.Join(overlay.target, entry.rel)
			info, err := os.Lstat(target)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if entry.mode.IsDir() {
				if os.IsNotExist(err) {
					journal.ProjectDirectories = append(journal.ProjectDirectories, target)
					if err := updateReplaceRestoreJournal(stage, *journal); err != nil {
						return err
					}
				}
				continue
			}
			file := restoreReplaceProjectFile{Directory: overlay.target, Path: entry.rel, HadOld: err == nil}
			if file.HadOld && !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
				return fmt.Errorf("unsupported existing project file: %s", target)
			}
			if file.HadOld {
				if info.Mode().IsRegular() {
					file.Mode = uint32(info.Mode().Perm())
				}
				file.ArchivePath = filepath.Join("projects", fmt.Sprintf("%d", projectIndex), entry.rel)
				if err := copyRestoreTree(ctx, target, filepath.Join(archiveRoot, file.ArchivePath), true); err != nil {
					return err
				}
			}
			journal.ProjectFiles = append(journal.ProjectFiles, file)
			if err := updateReplaceRestoreJournal(stage, *journal); err != nil {
				return err
			}
		}
	}
	sort.Strings(journal.ProjectDirectories)
	if err := updateReplaceRestoreJournal(stage, *journal); err != nil {
		return err
	}
	return nil
}

func restoreReplacedProjectFiles(root string, journal restoreReplaceJournal) error {
	archiveRoot := filepath.Join(root, journal.ArchiveRel)
	for i := len(journal.ProjectFiles) - 1; i >= 0; i-- {
		file := journal.ProjectFiles[i]
		target := filepath.Join(file.Directory, file.Path)
		if err := restoreCheckPath(filepath.Dir(target)); err != nil {
			return err
		}
		archiveFile := filepath.Join(archiveRoot, file.ArchivePath)
		if file.HadOld {
			if err := checkRestoreProjectArchiveFile(archiveFile); err != nil {
				return err
			}
		}
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
		if file.HadOld {
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err := restoreReplaceProjectFileFromArchive(context.Background(), archiveFile, target, file); err != nil {
				return err
			}
		}
	}
	return nil
}

func restoreReplaceProjectFileFromArchive(ctx context.Context, source, target string, file restoreReplaceProjectFile) error {
	if err := copyRestoreTree(ctx, source, target, true); err != nil {
		return err
	}
	if file.Mode == 0 {
		return nil
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	return os.Chmod(target, os.FileMode(file.Mode))
}

func checkRestoreProjectArchiveFile(path string) error {
	if err := restoreCheckPath(filepath.Dir(path)); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("archived project entry is not a regular file: %s", path)
	}
	return nil
}

func recoverReplaceRestoreStageIfPresent(root string) error {
	if _, err := os.Lstat(backupRestoreStageDir(root)); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	unlock, err := acquireBackupLock(root, true)
	if err != nil {
		return err
	}
	defer unlock()
	_, _, err = recoverInterruptedReplace(root)
	return err
}
