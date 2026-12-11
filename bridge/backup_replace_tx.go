package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"syscall"
	"time"
)

const restoreReplaceJournalVersion = 1

var restoreReplaceRename = os.Rename

type restoreReplaceMetadata struct {
	Version           int                          `json:"version"`
	SnapshotID        string                       `json:"snapshot_id"`
	JobID             string                       `json:"job_id,omitempty"`
	SourceWorkspaceID string                       `json:"source_workspace_id"`
	CreatedAt         time.Time                    `json:"created_at"`
	Paths             []restoreReplaceJournalEntry `json:"paths"`
	ProjectFiles      []restoreReplaceProjectFile  `json:"project_files,omitempty"`
	ManualSteps       []string                     `json:"manual_steps,omitempty"`
	Warnings          []string                     `json:"warnings,omitempty"`
}

type restoreReplaceJournal struct {
	restoreReplaceMetadata
	Phase                       string         `json:"phase"`
	TargetWorkspaceID           string         `json:"target_workspace_id"`
	ArchiveRel                  string         `json:"archive_rel"`
	ProjectDirectories          []string       `json:"project_directories,omitempty"`
	ProjectDirectoriesToRestore []string       `json:"project_directories_to_restore,omitempty"`
	FreshResult                 *restoreResult `json:"fresh_result,omitempty"`
	Rollback                    bool           `json:"rollback,omitempty"`
	RollbackResult              *restoreResult `json:"rollback_result,omitempty"`
	ReplacementResult           *restoreResult `json:"replacement_result,omitempty"`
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
	restoreReplaceMetadata
	WorkspaceID                string   `json:"workspace_id"`
	StateDirectory             string   `json:"state_directory"`
	ProjectDirectoriesToRemove []string `json:"project_directories_to_remove,omitempty"`
	ProjectDirectoriesToCreate []string `json:"project_directories_to_create,omitempty"`
}

func restoreReplaceJournalFile(stage string) string {
	return filepath.Join(stage, "replace-journal.json")
}

const replaceArchivesRel = "backup/replace-archives"

type restoreTransaction struct {
	root, stage, next, prev            string
	parent                             *os.File
	unlockBackup, unlockCommit         func()
	overlays                           []restoreOverlayChange
	journal                            restoreReplaceJournal
	journalReady, committed, keepStage bool
	undoOverlays                       bool
	projectDirs                        map[string]bool
	fresh                              bool
	rollbackID                         string
	replacementID                      string
}

func (t *restoreTransaction) lockParent(nonBlocking bool) error {
	parent := filepath.Dir(t.root)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	f, _, _, err := openVerifiedDirectory(parent, false)
	if err != nil {
		return err
	}
	flags := syscall.LOCK_EX
	if nonBlocking {
		flags |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), flags); err != nil {
		f.Close()
		if nonBlocking && errors.Is(err, syscall.EWOULDBLOCK) {
			return errBackupBusy
		}
		return err
	}
	t.parent = f
	return nil
}

func (t *restoreTransaction) closeParent() { _ = t.parent.Close() }

func checkInitializedRestoreRoot(root string) error {
	f, _, info, err := openVerifiedDirectory(root, false)
	if err != nil {
		return err
	}
	defer f.Close()
	if info.Mode().Perm() != 0700 {
		return errors.New("restore target must be a private directory (mode 0700)")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return checkRestoreOwnershipMarker(root)
}

func (t *restoreTransaction) lockBackup(replace, nonBlocking bool) error {
	checkRoot := ensureHome
	if replace {
		checkRoot = checkInitializedRestoreRoot
	}
	if err := checkRoot(t.root); err != nil {
		return err
	}
	if err := restoreCheckBackupPaths(t.root); err != nil {
		return err
	}
	var err error
	t.unlockBackup, err = acquireBackupLock(t.root, nonBlocking)
	return err
}

func (t *restoreTransaction) createStage() error {
	t.stage = backupRestoreStageDir(t.root)
	if t.fresh {
		t.stage = freshRestoreStageDir(t.root)
	} else if t.rollbackID != "" {
		t.stage = rollbackStageDir(t.root)
		if err := cleanRetiredRestoreStage(t.stage); err != nil {
			return err
		}
	} else if t.replacementID != "" {
		t.stage = replacementOperationStageDir(t.root)
		if err := cleanRetiredRestoreStage(t.stage); err != nil {
			return err
		}
	}
	if err := os.Mkdir(t.stage, 0700); err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("unfinished restore staging exists at %s; inspect it before retrying", t.stage)
		}
		return err
	}
	t.next, t.prev = filepath.Join(t.stage, "next"), filepath.Join(t.stage, "prev")
	for _, dir := range []string{t.next, t.prev} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return errors.Join(err, os.RemoveAll(t.stage))
		}
	}
	return nil
}

func (t *restoreTransaction) stopReviewed(ctx context.Context, h harborService, manifest backupManifest, target restoreTarget, sessions []string, magpie bool) error {
	if err := verifyRestoreTarget(t.root, manifest, target); err != nil {
		return err
	}
	return restoreStopReviewedHook(h, ctx, t.root, sessions, magpie)
}

func (t *restoreTransaction) lockCommit(ctx context.Context, manifest backupManifest, target restoreTarget) error {
	var err error
	t.unlockCommit, err = lockRestoreCommit(ctx, t.root)
	if err != nil {
		return err
	}
	if err := verifyRestoreTarget(t.root, manifest, target); err != nil {
		return err
	}
	return checkRestoreQuiescent(ctx, t.root)
}

func (t *restoreTransaction) prepareSwitch(result restoreResult, jobID string, paths []string) error {
	journal := restoreReplaceJournal{
		restoreReplaceMetadata: restoreReplaceMetadata{Version: restoreReplaceJournalVersion, SnapshotID: result.SnapshotID,
			JobID: jobID, SourceWorkspaceID: result.SourceWorkspaceID, CreatedAt: time.Now().UTC(),
			ManualSteps: result.ManualSteps, Warnings: result.Warnings},
		Phase: "switching", TargetWorkspaceID: result.TargetWorkspaceID,
	}
	if t.fresh {
		journal.FreshResult = &result
	} else if t.rollbackID != "" {
		journal.Rollback = true
	} else {
		if err := restoreCheckPath(filepath.Join(t.root, replaceArchivesRel)); err != nil {
			return err
		}
		id, err := opaqueProfileID()
		if err != nil {
			return err
		}
		journal.ArchiveRel = filepath.Join(replaceArchivesRel, id)
	}
	inventory, err := restoreStateInventory(t.root, paths)
	if err != nil {
		return err
	}
	journal.Paths = inventory
	t.journal = journal
	t.projectDirs = map[string]bool{}
	return nil
}

func (t *restoreTransaction) switchState() error {
	if err := syncRestoreDirectories(t.projectDirs, false); err != nil {
		return err
	}
	if _, err := swapRestorePaths(t.root, t.next, t.prev, t.journal.Paths, restoreReplaceRename); err != nil {
		return err
	}
	t.journal.Phase = "committed"
	return updateReplaceRestoreJournal(t.stage, t.journal)
}

func (t *restoreTransaction) release() {
	if t.unlockCommit != nil {
		t.unlockCommit()
		t.unlockCommit = nil
	}
	if t.unlockBackup != nil {
		t.unlockBackup()
		t.unlockBackup = nil
	}
}

func (t *restoreTransaction) finish(ctx context.Context, result *restoreResult, runErr *error) {
	if t.journalReady && !t.undoOverlays {
		for _, change := range t.overlays {
			if change.root != nil {
				_ = change.root.Close()
			}
		}
		if t.rollbackID != "" {
			t.finishRollback(context.WithoutCancel(ctx), result, runErr)
			return
		}
		if t.fresh {
			var journal restoreReplaceJournal
			err := readRestoreJSON(restoreReplaceJournalFile(t.stage), &journal)
			if err == nil {
				err = t.recoverFreshJournal(context.WithoutCancel(ctx), journal, t.journal.JobID)
			}
			if err != nil {
				*runErr = errors.Join(*runErr, err)
			} else if journal.Phase == freshRestoreCommitted {
				t.committed = true
				*runErr = nil
			}
			return
		}
		// A failed writeStateFile may have already renamed the journal.
		archive, err := t.recoverInterruptedReplace(context.WithoutCancel(ctx), *runErr != nil)
		if archive != "" {
			result.OldStateArchive, *runErr = archive, nil
			if err := errors.Join(err, pruneReplaceArchives(t.root, archive)); err != nil {
				result.Warnings = append(result.Warnings, err.Error())
			}
		} else if err != nil {
			*runErr = errors.Join(*runErr, fmt.Errorf("restore recovery data remains at %s: %w", t.stage, err))
		}
		return
	}
	for _, change := range slices.Backward(t.overlays) {
		if err := change.finish(t.committed); err != nil {
			if t.committed {
				result.Warnings = append(result.Warnings, err.Error())
			} else {
				*runErr = errors.Join(*runErr, err)
				t.keepStage = t.keepStage || t.undoOverlays
			}
		}
	}
	if t.undoOverlays {
		if err := syncRestoreDirectories(t.projectDirs, true); err != nil {
			*runErr = errors.Join(*runErr, err)
			t.keepStage = true
		}
	}
	if !t.keepStage {
		remove := os.RemoveAll
		if t.fresh || t.rollbackID != "" || t.replacementID != "" {
			remove = discardRestoreStage
		}
		if err := remove(t.stage); err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("Remove the restore staging directory %s: %v", t.stage, err))
		}
	}
}

func syncRestoreDirectories(dirs map[string]bool, allowMissing bool) error {
	for _, dir := range slices.Backward(slices.Sorted(maps.Keys(dirs))) {
		if err := syncRestoreDirectory(dir); err != nil && !(allowMissing && os.IsNotExist(err)) {
			return err
		}
	}
	return nil
}

var syncRestoreDirectory = func(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = f.Sync()
	return errors.Join(err, f.Close())
}

var updateReplaceRestoreJournal = func(stage string, journal restoreReplaceJournal) error {
	return writeRestoreJSON(restoreReplaceJournalFile(stage), journal)
}

func archiveReplacedState(root, stage, prev string, journal restoreReplaceJournal) (string, error) {
	archiveRoot := filepath.Join(root, journal.ArchiveRel)
	if err := restoreCheckPath(archiveRoot); err != nil {
		return "", err
	}
	if err := os.MkdirAll(archiveRoot, 0700); err != nil {
		return "", err
	}
	archive := restoreReplaceArchive{
		restoreReplaceMetadata: journal.restoreReplaceMetadata,
		WorkspaceID:            journal.TargetWorkspaceID, StateDirectory: filepath.Join(journal.ArchiveRel, "state"),
		ProjectDirectoriesToRemove: journal.ProjectDirectories, ProjectDirectoriesToCreate: journal.ProjectDirectoriesToRestore,
	}
	archive.Paths = slices.Clone(journal.Paths)
	sort.Slice(archive.Paths, func(i, j int) bool { return archive.Paths[i].Path < archive.Paths[j].Path })
	if err := writeRestoreJSON(filepath.Join(archiveRoot, "archive.json"), archive); err != nil {
		return "", err
	}
	for _, move := range [][2]string{{filepath.Join(stage, "projects"), filepath.Join(archiveRoot, "projects")},
		{prev, filepath.Join(archiveRoot, "state")}} {
		if _, err := os.Lstat(move[0]); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return "", err
		}
		if _, err := os.Lstat(move[1]); !os.IsNotExist(err) {
			return "", fmt.Errorf("cannot publish replacement archive directory %s: %w", move[1], errors.Join(err, os.ErrExist))
		}
		if err := restoreReplaceRename(move[0], move[1]); err != nil {
			return "", err
		}
	}
	if info, err := os.Lstat(filepath.Join(archiveRoot, "state")); err != nil || !info.IsDir() {
		return "", errors.New("previous workspace state is missing from the replace archive")
	}
	for _, dir := range []string{archiveRoot, filepath.Dir(archiveRoot), backupRootDir(root)} {
		if err := syncRestoreDirectory(dir); err != nil {
			return "", err
		}
	}
	journal.Phase = "archived"
	return archiveRoot, updateReplaceRestoreJournal(stage, journal)
}

func (t *restoreTransaction) recoverInterruptedReplace(ctx context.Context, retrySync bool) (string, error) {
	stage := t.replacementStage()
	if err := restoreCheckPath(stage); err != nil {
		return "", err
	}
	var journal restoreReplaceJournal
	if err := readRestoreJSON(restoreReplaceJournalFile(stage), &journal); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("unfinished restore staging exists at %s; inspect it before retrying", stage)
		}
		return "", err
	}
	return t.recoverReplaceJournal(ctx, journal, retrySync)
}

func (t *restoreTransaction) replacementStage() string {
	if t.stage != "" {
		return t.stage
	}
	return backupRestoreStageDir(t.root)
}

func (t *restoreTransaction) recoverReplaceJournal(ctx context.Context, journal restoreReplaceJournal, retrySync bool) (string, error) {
	root := t.root
	stage := t.replacementStage()
	durable := stage == replacementOperationStageDir(root)
	if journal.FreshResult != nil || journal.Rollback {
		return "", errors.New("unexpected restore journal in replacement staging")
	}
	if err := validateReplaceRestoreJournal(journal); err != nil {
		return "", err
	}
	if journal.ReplacementResult != nil && !durable || durable && journal.Phase != "switching" && journal.ReplacementResult == nil {
		return "", errors.New("unexpected replacement receipt in restore staging")
	}
	if journal.Phase != "switching" {
		if retrySync {
			if err := syncRestoreDirectory(stage); err != nil {
				return "", err
			}
		}
		archive := filepath.Join(root, journal.ArchiveRel)
		var err error
		if journal.Phase == "committed" {
			archive, err = archiveReplacedState(root, stage, filepath.Join(stage, "prev"), journal)
		} else if _, err := readReplaceArchive(root, archive); err != nil {
			return "", err
		}
		if err != nil {
			if durable {
				return "", fmt.Errorf("replacement archive finalization needs recovery at %s: %w", stage, err)
			}
			return archive, fmt.Errorf("replacement archive finalization needs recovery at %s: %w", stage, err)
		}
		if durable {
			if err := verifyInterruptedReplaceTarget(root, root, journal.TargetWorkspaceID); err != nil {
				return "", err
			}
			result := *journal.ReplacementResult
			result.OldStateArchive = archive
			if err := publishWorkspaceRestoreReceipt(root, journal.JobID, restoreReplace, &result); err != nil {
				return "", err
			}
		}
		if err := cleanupReplaceProjectScratch(journal, nil); err != nil {
			log.Printf("warning: remove replacement project staging: %v", err)
		}
		if durable {
			return archive, discardRestoreStage(stage)
		}
		return archive, os.RemoveAll(stage)
	}
	prev := filepath.Join(stage, "prev")
	if err := t.lockPreimageReplay(ctx, prev, journal.TargetWorkspaceID); err != nil {
		return "", err
	}
	preimages := filepath.Join(root, journal.ArchiveRel)
	if _, err := os.Lstat(filepath.Join(stage, "projects")); err == nil {
		preimages = stage
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := recoverRestorePreimages(ctx, root, prev, preimages, journal); err != nil {
		return "", err
	}
	remove := os.RemoveAll
	if durable {
		remove = discardRestoreStage
	}
	if err := remove(stage); err != nil {
		return "", err
	}
	if err := os.RemoveAll(filepath.Join(root, journal.ArchiveRel)); err != nil {
		log.Printf("warning: remove incomplete replacement archive: %v", err)
	}
	return "", nil
}

func recoverRestorePreimages(ctx context.Context, root, prev, preimages string, journal restoreReplaceJournal) error {
	dirs := map[string]bool{}
	if err := cleanupReplaceProjectScratch(journal, dirs); err != nil {
		return err
	}
	if err := restoreCheckPath(preimages); err != nil {
		return err
	}
	if err := applyReplacementArchiveProjects(ctx, preimages,
		journal.ProjectFiles, journal.ProjectDirectoriesToRestore, journal.ProjectDirectories, dirs, true); err != nil {
		return err
	}
	if err := restorePreviousState(root, prev, journal.Paths, dirs); err != nil {
		return err
	}
	return syncRestoreDirectories(dirs, true)
}

func (t *restoreTransaction) recoverFreshJournal(ctx context.Context, journal restoreReplaceJournal, jobID string) error {
	if err := validateReplaceRestoreJournal(journal); err != nil {
		return err
	}
	if journal.FreshResult == nil || journal.JobID != jobID {
		return errors.New("first-run restore journal does not match the submitted job")
	}
	record, job, err := readFirstRunRestore(t.root)
	if err != nil {
		return err
	}
	remote, err := readRemoteWorkspace(t.root)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if record.JobID != jobID || remote.ID != "" && remote.ID != journal.TargetWorkspaceID ||
		journal.Phase == "switching" && record.State != firstRunPending ||
		job.TargetWorkspaceID != "" && (!job.matchesResult(journal.FreshResult) || remote.ID != job.preparedWorkspaceID) {
		return errors.New("workspace identity changed during the first-run restore")
	}
	if journal.Phase == freshRestoreCommitted {
		if err := syncRestoreDirectory(t.stage); err != nil {
			return err
		}
		if err := publishFreshRestoreReceipt(t.root, jobID, journal.FreshResult); err != nil {
			return err
		}
		if err := cleanupReplaceProjectScratch(journal, nil); err != nil {
			return err
		}
	} else {
		if err := t.lockPreimageReplay(ctx, t.prev, ""); err != nil {
			return err
		}
		if err := recoverRestorePreimages(ctx, t.root, t.prev, t.stage, journal); err != nil {
			return err
		}
	}
	return discardRestoreStage(t.stage)
}

func (t *restoreTransaction) lockPreimageReplay(ctx context.Context, prev, workspaceID string) error {
	if t.unlockCommit != nil {
		return nil
	}
	if err := restoreCheckPath(prev); err != nil {
		return err
	}
	var err error
	t.unlockCommit, err = lockRestoreCommit(ctx, t.root)
	if err != nil {
		return err
	}
	if workspaceID != "" {
		if err := verifyInterruptedReplaceTarget(t.root, prev, workspaceID); err != nil {
			return err
		}
	}
	return checkRestoreQuiescent(ctx, t.root, prev)
}

func discardUnswitchedRestoreStage(stage, prev string) error {
	entries, err := os.ReadDir(prev)
	if len(entries) != 0 || err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("restore staging at %s contains previous state without a journal", stage)
	}
	return discardRestoreStage(stage)
}

// Retire the journal before recursive cleanup so another interruption cannot
// replay a transaction whose preimages were already discarded.
func discardRestoreStage(stage string) error {
	discard := stage + ".discard"
	if err := os.Rename(stage, discard); err != nil {
		return err
	}
	return cleanRetiredRestoreStage(stage)
}

func cleanRetiredRestoreStage(stage string) error {
	discard := stage + ".discard"
	if _, err := os.Lstat(discard); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := syncRestoreDirectory(filepath.Dir(stage)); err != nil {
		return err
	}
	return os.RemoveAll(discard)
}

func verifyInterruptedReplaceTarget(root, prev, workspaceID string) error {
	if err := restoreCheckPath(prev); err != nil {
		return err
	}
	registry, err := readRestoreRegistry(root)
	if os.IsNotExist(err) {
		registry, err = readRestoreRegistry(prev)
	}
	if err != nil {
		return err
	}
	if registry.WorkspaceID != workspaceID {
		return errors.New("current workspace identity differs from the interrupted replacement")
	}
	remote, err := readRemoteWorkspace(root)
	if err == nil && remote.ID != workspaceID {
		return errors.New("remote workspace identity differs from the interrupted replacement")
	}
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func restoreStateInventory(root string, paths []string) ([]restoreReplaceJournalEntry, error) {
	var state []restoreReplaceJournalEntry
	for _, rel := range paths {
		path := filepath.Join(root, rel)
		if err := restoreCheckPath(filepath.Dir(path)); err != nil {
			return nil, err
		}
		_, err := os.Lstat(path)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		state = append(state, restoreReplaceJournalEntry{Path: rel, HadOld: err == nil})
	}
	return state, nil
}

func restorePreviousState(root, prev string, state []restoreReplaceJournalEntry, dirs map[string]bool) error {
	for _, item := range slices.Backward(state) {
		current, old := filepath.Join(root, item.Path), filepath.Join(prev, item.Path)
		for _, base := range []string{root, prev} {
			for dir := filepath.Join(base, filepath.Dir(item.Path)); dir != filepath.Dir(base); dir = filepath.Dir(dir) {
				dirs[dir] = true
			}
		}
		if err := restoreCheckPath(filepath.Dir(current)); err != nil {
			return err
		}
		if item.HadOld {
			if _, err := os.Lstat(old); os.IsNotExist(err) {
				if _, err := os.Lstat(current); err != nil {
					return fmt.Errorf("previous state for %s is missing or unreadable: %w", item.Path, err)
				}
				continue
			} else if err != nil {
				return err
			}
		}
		if err := os.RemoveAll(current); err != nil {
			return err
		}
		if item.HadOld {
			if err := os.MkdirAll(filepath.Dir(current), 0700); err != nil {
				return err
			}
			if err := restoreReplaceRename(old, current); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateReplaceRestoreJournal(journal restoreReplaceJournal) error {
	if journal.Version != restoreReplaceJournalVersion ||
		journal.Phase != "switching" && journal.Phase != "committed" && journal.Phase != "archived" ||
		!validRestoreSnapshotID(journal.SnapshotID) || !validID(journal.SourceWorkspaceID) ||
		!validID(journal.TargetWorkspaceID) || journal.JobID != "" && !validID(journal.JobID) {
		return errors.New("invalid replace restore journal")
	}
	if journal.Rollback {
		if !validID(journal.JobID) || journal.ArchiveRel != "" || journal.FreshResult != nil ||
			journal.Phase == "archived" || journal.SourceWorkspaceID != journal.TargetWorkspaceID {
			return errors.New("invalid same-host rollback journal")
		}
		if result := journal.RollbackResult; result != nil &&
			(journal.Phase != "committed" || result.DryRun || result.Mode != restoreRollback ||
				result.SnapshotID != journal.SnapshotID || result.SourceWorkspaceID != journal.SourceWorkspaceID ||
				result.TargetWorkspaceID != journal.TargetWorkspaceID) {
			return errors.New("invalid same-host rollback receipt")
		}
	} else if journal.RollbackResult != nil {
		return errors.New("rollback receipt requires a same-host rollback journal")
	} else if result := journal.FreshResult; result != nil {
		if !validID(journal.JobID) || journal.ArchiveRel != "" || journal.Phase == "archived" ||
			result.DryRun || result.Mode != restoreCrossHost || result.SnapshotID != journal.SnapshotID ||
			result.SourceWorkspaceID != journal.SourceWorkspaceID || result.TargetWorkspaceID != journal.TargetWorkspaceID {
			return errors.New("invalid first-run restore journal")
		}
	} else if journal.SourceWorkspaceID == journal.TargetWorkspaceID || !validReplaceArchivePath(".", journal.ArchiveRel) {
		return errors.New("invalid replace restore journal")
	}
	if result := journal.ReplacementResult; result != nil &&
		(journal.Rollback || journal.FreshResult != nil || journal.Phase == "switching" ||
			!validID(journal.JobID) || result.DryRun || result.Mode != restoreReplace ||
			result.SnapshotID != journal.SnapshotID || result.SourceWorkspaceID != journal.SourceWorkspaceID ||
			result.TargetWorkspaceID != journal.TargetWorkspaceID || result.OldStateArchive != "") {
		return errors.New("invalid durable replacement receipt")
	}
	seen := map[string]bool{}
	for _, item := range journal.Paths {
		if !slices.Contains(restoreAllSwapPaths, item.Path) || seen[item.Path] ||
			journal.FreshResult != nil && item.Path == restoreCLIClientsPath {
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

func (t *restoreTransaction) archiveReplaceProjectOverlays(ctx context.Context, overlays []restoreOverlay) error {
	dirs := map[string]bool{}
	for _, overlay := range overlays {
		if err := recordMissingProjectDirs(overlay.target, dirs); err != nil {
			return err
		}
		for _, entry := range overlay.entries {
			if entry.mode.IsDir() {
				if err := recordMissingProjectDirs(filepath.Join(overlay.target, entry.rel), dirs); err != nil {
					return err
				}
			} else if err := t.archiveProjectFile(ctx, overlay.target, entry.rel); err != nil {
				return err
			}
		}
	}
	for _, overlay := range overlays {
		if err := overlay.preflight(); err != nil {
			return err
		}
	}
	t.journal.ProjectDirectories = slices.Sorted(maps.Keys(dirs))
	return t.flushProjectJournal()
}

func (t *restoreTransaction) archiveProjectFile(ctx context.Context, dir, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target := filepath.Join(dir, rel)
	if err := restoreCheckPath(filepath.Dir(target)); err != nil {
		return err
	}
	info, err := os.Lstat(target)
	file := restoreReplaceProjectFile{Directory: dir, Path: rel, HadOld: err == nil}
	if file.HadOld {
		if info.Mode().IsRegular() {
			file.Mode = uint32(info.Mode().Perm())
		} else if info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("unsupported existing project file: %s", target)
		}
		file.ArchivePath = filepath.Join("projects", strconv.Itoa(len(t.journal.ProjectFiles)))
		if err := copyRestoreTree(ctx, target, filepath.Join(t.stage, file.ArchivePath), true); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	t.journal.ProjectFiles = append(t.journal.ProjectFiles, file)
	return nil
}

func (t *restoreTransaction) flushProjectJournal() error {
	if err := validateReplaceRestoreJournal(t.journal); err != nil {
		return err
	}
	if err := syncRestoreDirectory(filepath.Join(t.stage, "projects")); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := updateReplaceRestoreJournal(t.stage, t.journal); err != nil {
		return err
	}
	t.journalReady = true
	return syncRestoreDirectory(filepath.Dir(t.stage))
}

func recordMissingProjectDirs(dir string, dirs map[string]bool) error {
	if err := restoreCheckPath(dir); err != nil {
		return err
	}
	for !dirs[dir] {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			return err
		}
		dirs[dir] = true
		dir = filepath.Dir(dir)
	}
	return nil
}

func (t *restoreTransaction) projectScratch() string {
	if t.journal.ArchiveRel == "" && t.journal.FreshResult == nil && !t.journal.Rollback {
		return ""
	}
	return replaceProjectScratch(t.journal)
}

func replaceProjectScratch(journal restoreReplaceJournal) string {
	if journal.FreshResult != nil || journal.Rollback {
		return ".harbor-restore-" + journal.JobID
	}
	return ".harbor-restore-" + filepath.Base(journal.ArchiveRel)
}

func cleanupReplaceProjectScratch(journal restoreReplaceJournal, dirs map[string]bool) error {
	done := map[string]bool{}
	for _, file := range journal.ProjectFiles {
		if !done[file.Directory] {
			if err := restoreCheckPath(file.Directory); err != nil {
				return err
			}
			if err := os.RemoveAll(filepath.Join(file.Directory, replaceProjectScratch(journal))); err != nil {
				return err
			}
			if dirs != nil {
				dirs[file.Directory] = true
			}
			done[file.Directory] = true
		}
	}
	return nil
}

func restoreReplacedProjectFiles(ctx context.Context, archiveRoot string, files []restoreReplaceProjectFile, dirs map[string]bool, recovering bool) error {
	for _, file := range slices.Backward(files) {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := filepath.Join(file.Directory, file.Path)
		dir := filepath.Dir(target)
		if err := restoreCheckPath(dir); err != nil {
			return err
		}
		archiveFile := filepath.Join(archiveRoot, file.ArchivePath)
		if file.HadOld {
			if err := checkRestoreProjectArchiveFile(archiveFile); err != nil {
				return err
			}
			if err := makeRestoreProjectDirs(dir, dirs); err != nil {
				return err
			}
		}
		if info, err := os.Lstat(target); err == nil && info.IsDir() {
			return fmt.Errorf("project file became a directory: %s", target)
		}
		if err := os.Remove(target); err == nil || (file.HadOld || recovering) && os.IsNotExist(err) {
			dirs[dir] = true
		} else if !os.IsNotExist(err) {
			return err
		}
		if file.HadOld {
			if err := restoreReplaceProjectFileFromArchive(ctx, archiveFile, target, file); err != nil {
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

func (t *restoreTransaction) lockRecovery() error {
	if err := t.lockParent(true); err != nil {
		return err
	}
	if err := t.lockBackup(true, true); err != nil {
		t.closeParent()
		return err
	}
	return nil
}

func recoverReplaceRestoreStageIfPresent(ctx context.Context, root string) error {
	stage := backupRestoreStageDir(root)
	if _, err := os.Lstat(stage); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	tx := restoreTransaction{root: root}
	if err := tx.lockRecovery(); err != nil {
		return err
	}
	defer tx.closeParent()
	defer tx.release()
	if _, err := os.Lstat(stage); os.IsNotExist(err) {
		return nil
	}
	archive, err := tx.recoverInterruptedReplace(ctx, true)
	if archive != "" {
		if pruneErr := pruneReplaceArchives(root, archive); pruneErr != nil {
			log.Printf("warning: prune replacement archives: %v", pruneErr)
		}
	}
	return err
}
