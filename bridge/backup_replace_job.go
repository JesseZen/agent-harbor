package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"syscall"
)

const detachedRestoreWorkerLockFD = 3

var detachedRestoreCommand = exec.Command

func lockDetachedRestoreWorker(path string) (*os.File, error) {
	lock, err := openRestoreLock(path, true)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errBackupBusy
		}
		return nil, err
	}
	return lock, nil
}

func startDetachedRestoreProcess(root, command, token, jobID string, lock, input *os.File) (<-chan struct{}, error) {
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return nil, err
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer devNull.Close()
	cmd := detachedRestoreCommand(bin, command, jobID)
	cmd.Env = replaceEnvironment(os.Environ(), map[string]*string{
		"AGENT_HARBOR_BRIDGE_HOME": &root,
		processStartedAtVariable:   &token,
	})
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devNull, devNull, devNull
	if input != nil {
		cmd.Stdin = input
	}
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return done, nil
}

func readBackupReplaceJob(root, id string) (backupReplaceJob, error) {
	if !validID(id) {
		return backupReplaceJob{}, errors.New("invalid replacement job ID")
	}
	job, err := findFreshRestoreJob(root, id)
	if os.IsNotExist(err) || errors.Is(err, sql.ErrNoRows) {
		return backupReplaceJob{}, errRestoreOperationNotFound
	}
	if err != nil {
		return backupReplaceJob{}, err
	}
	return replacementJobRecord(job.status())
}

func latestBackupReplaceJob(ctx context.Context, root string) (*backupReplaceJob, error) {
	job, err := latestWorkspaceRestore(root, restoreReplace, false)
	if err != nil || job.JobID == "" {
		return nil, err
	}
	if job.pending() {
		projected, err := workspaceReplacementStatus(ctx, job.JobID)
		return &projected, err
	}
	projected, err := replacementJobView(root, job.status())
	return &projected, err
}

type completedReplaceArchive struct {
	path     string
	metadata restoreReplaceArchive
}

func completedReplaceArchives(root string) ([]completedReplaceArchive, error) {
	dir := filepath.Join(root, replaceArchivesRel)
	if err := restoreCheckPath(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	var archives []completedReplaceArchive
	for _, entry := range entries {
		if entry.IsDir() && validID(entry.Name()) {
			path := filepath.Join(dir, entry.Name())
			if archive, err := readReplaceArchive(root, path); err == nil {
				archives = append(archives, completedReplaceArchive{path, archive})
			}
		}
	}
	sort.Slice(archives, func(i, j int) bool {
		a, b := archives[i], archives[j]
		if a.metadata.CreatedAt.Equal(b.metadata.CreatedAt) {
			return a.path > b.path
		}
		return a.metadata.CreatedAt.After(b.metadata.CreatedAt)
	})
	return archives, err
}

func replacementArchiveForJob(root, jobID string) (restoreReplaceArchive, string, error) {
	job, err := readBackupReplaceJob(root, jobID)
	if err != nil {
		return restoreReplaceArchive{}, "", err
	}
	return replacementArchiveForRecord(root, job)
}

func replacementArchiveForRecord(root string, job backupReplaceJob) (restoreReplaceArchive, string, error) {
	if job.Status != backupReplaceJobSucceeded || job.Result == nil || job.Result.OldStateArchive == "" {
		return restoreReplaceArchive{}, "", errors.New("replacement job has no completed rollback archive")
	}
	path := job.Result.OldStateArchive
	archive, err := readReplaceArchive(root, path)
	if err == nil && (archive.JobID != job.Request.JobID || archive.WorkspaceID != job.Request.TargetWorkspaceID || archive.SnapshotID != job.Request.SnapshotID) {
		err = errors.New("replacement archive does not belong to this job")
	}
	return archive, path, err
}

func validReplaceArchivePath(root, path string) bool {
	return filepath.Dir(path) == filepath.Join(root, replaceArchivesRel) &&
		validID(filepath.Base(path)) && filepath.Clean(path) == path
}

var errReplaceArchiveUnavailable = errors.New("replacement archive has expired under the retention policy, was removed, or is incomplete")

func readReplaceArchive(root, path string) (restoreReplaceArchive, error) {
	var archive restoreReplaceArchive
	if !validReplaceArchivePath(root, path) {
		return archive, errors.New("replacement archive path is invalid")
	}
	if err := restoreCheckPath(path); err != nil {
		return archive, err
	}
	if err := readRestoreJSON(filepath.Join(path, "archive.json"), &archive); err != nil {
		if os.IsNotExist(err) {
			return archive, errReplaceArchiveUnavailable
		}
		return archive, err
	}
	journal := restoreReplaceJournal{
		restoreReplaceMetadata: archive.restoreReplaceMetadata, Phase: "switching", TargetWorkspaceID: archive.WorkspaceID,
		ArchiveRel:         filepath.Join(replaceArchivesRel, filepath.Base(path)),
		ProjectDirectories: archive.ProjectDirectoriesToRemove, ProjectDirectoriesToRestore: archive.ProjectDirectoriesToCreate,
	}
	if archive.CreatedAt.IsZero() || archive.StateDirectory != filepath.Join(journal.ArchiveRel, "state") || validateReplaceRestoreJournal(journal) != nil {
		return archive, errors.New("replacement archive metadata is invalid")
	}
	state := filepath.Join(root, archive.StateDirectory)
	if info, err := os.Lstat(state); err != nil || !info.IsDir() {
		return archive, errReplaceArchiveUnavailable
	}
	return archive, nil
}

func pruneReplaceArchives(root, published string) error {
	archives, err := completedReplaceArchives(root)
	if err != nil || len(archives) <= 3 {
		return err
	}
	protected := map[string]bool{published: true}
	for _, stage := range []string{backupRestoreStageDir(root), replacementOperationStageDir(root)} {
		if _, err := os.Lstat(stage); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := restoreCheckPath(stage); err != nil {
			return err
		}
		var journal restoreReplaceJournal
		if err := readRestoreJSON(restoreReplaceJournalFile(stage), &journal); err != nil {
			return err
		}
		if err := validateReplaceRestoreJournal(journal); err != nil {
			return err
		}
		protected[filepath.Join(root, journal.ArchiveRel)] = true
	}
	active, err := latestWorkspaceRestore(root, restoreReplace, true)
	if err != nil {
		return err
	}
	if active.Request.Replacement != nil {
		if input := active.Request.Replacement.RollbackArchiveJobID; input != "" {
			_, path, err := replacementArchiveForJob(root, input)
			if err != nil {
				return err
			}
			protected[path] = true
		}
		if active.Result != nil && active.Result.OldStateArchive != "" {
			path := active.Result.OldStateArchive
			if !validReplaceArchivePath(root, path) {
				return errors.New("running replacement job has an invalid archive path")
			}
			protected[path] = true
		}
	}
	for _, item := range archives[3:] {
		if !protected[item.path] && item.metadata.JobID != active.JobID {
			err = errors.Join(err, os.RemoveAll(item.path))
		}
	}
	return err
}
