package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const detachedRestoreWorkerLockFD = 3

var launchBackupReplaceWorker = launchBackupReplaceProcess
var detachedRestoreCommand = exec.Command

func backupReplaceJobsDir(root string) string {
	return filepath.Join(backupRootDir(root), "replace-jobs")
}

func backupReplaceJobPath(root, id string) string {
	return filepath.Join(backupReplaceJobsDir(root), id+".json")
}

func backupReplaceJobLockPath(root string) string {
	return filepath.Join(backupReplaceJobsDir(root), "worker.lock")
}

func lockBackupReplaceWorker(root string) (*os.File, error) {
	return lockDetachedRestoreWorker(backupReplaceJobLockPath(root))
}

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

func startBackupReplaceJob(request backupReplaceRequest) (backupReplaceJob, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupReplaceJob{}, err
	}
	if !validRestoreSnapshotID(request.SnapshotID) || !validID(request.TargetWorkspaceID) || request.ExpectedStopSessionIDs == nil {
		return backupReplaceJob{}, errors.New("replacement requires a reviewed snapshot, workspace, and stop list")
	}
	if request.OverwriteProjects && request.RestoreProjects {
		return backupReplaceJob{}, errors.New("choose either new project directories or explicit project overwrite")
	}
	if _, err := ensureBackupDir(root); err != nil {
		return backupReplaceJob{}, err
	}
	jobsDir := backupReplaceJobsDir(root)
	if err := os.Mkdir(jobsDir, 0700); err != nil && !os.IsExist(err) {
		return backupReplaceJob{}, err
	}
	info, err := os.Lstat(jobsDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0700 {
		return backupReplaceJob{}, errors.New("replacement job directory must be private")
	}
	lock, err := lockBackupReplaceWorker(root)
	if errors.Is(err, errBackupBusy) {
		return backupReplaceJob{}, errors.New("a workspace replacement is already running")
	}
	if err != nil {
		return backupReplaceJob{}, err
	}
	defer lock.Close()
	if request.RollbackArchiveJobID != "" {
		if err := restoreCheckBackupPaths(root); err != nil {
			return backupReplaceJob{}, err
		}
		unlock, err := acquireBackupLock(root, false)
		if err != nil {
			return backupReplaceJob{}, err
		}
		defer unlock()
		archive, _, err := replacementArchiveForJob(root, request.RollbackArchiveJobID)
		if err != nil {
			return backupReplaceJob{}, err
		}
		if archive.SnapshotID != request.SnapshotID || archive.WorkspaceID != request.TargetWorkspaceID {
			return backupReplaceJob{}, errors.New("rollback archive does not match the reviewed workspace")
		}
	}
	jobID, err := opaqueProfileID()
	if err != nil {
		return backupReplaceJob{}, err
	}
	request.JobID = jobID
	job := backupReplaceJob{Request: request, Status: backupReplaceJobRunning, StartedAt: time.Now().UTC()}
	if err := writeBackupReplaceJob(root, job); err != nil {
		return backupReplaceJob{}, err
	}
	if err := launchBackupReplaceWorker(root, jobID, lock); err != nil {
		job.Status, job.Error = backupReplaceJobFailed, err.Error()
		finished := time.Now().UTC()
		job.FinishedAt = &finished
		_ = writeBackupReplaceJob(root, job)
		return job, err
	}
	return job, nil
}

func launchBackupReplaceProcess(root, jobID string, lock *os.File) error {
	_, err := startDetachedRestoreProcess(root, "_backup-replace-worker", "backup-replace:"+jobID, jobID, lock, nil)
	return err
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

func runBackupReplaceWorker(args []string) error {
	if len(args) != 1 || !validID(args[0]) {
		return errors.New("usage: _backup-replace-worker JOB_ID")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	lease := os.NewFile(detachedRestoreWorkerLockFD, backupReplaceJobLockPath(root))
	if lease == nil {
		return errors.New("replacement worker has no server-side job lease")
	}
	defer lease.Close()
	job, err := readBackupReplaceJob(root, args[0])
	if err != nil {
		return err
	}
	if job.Status != backupReplaceJobRunning || job.Request.JobID != args[0] || os.Getenv(processStartedAtVariable) != "backup-replace:"+args[0] {
		return errors.New("replacement worker job identity did not match")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	request := job.Request
	var result restoreResult
	var runErr error
	if request.RollbackArchiveJobID != "" {
		result, runErr = (harborService{}).RestoreReplacementArchive(ctx, request.RollbackArchiveJobID, request.JobID,
			request.TargetWorkspaceID, request.ExpectedStopSessionIDs, request.StopManagedMagpie, true)
	} else {
		result, runErr = (harborService{}).RestoreWorkspace(ctx, restoreOptions{
			Snapshot: request.SnapshotID, ReplaceCurrentWorkspace: true, ReplacementJobID: request.JobID,
			ExpectedTargetWorkspaceID: request.TargetWorkspaceID,
			ExpectedStopSessionIDs:    append([]string{}, request.ExpectedStopSessionIDs...),
			ExpectedStopManagedMagpie: request.StopManagedMagpie,
			RestoreProjectsToNewDirs:  request.RestoreProjects, OverwriteProjects: request.OverwriteProjects,
			ExpectedProjectTargets: request.ProjectTargets,
			MapDirs:                request.ProjectTargets,
			StopRunning:            true, Confirmed: true,
		})
	}
	if runErr == nil {
		if cfg, ok, cfgErr := readBackupConfig(root); cfgErr == nil && ok {
			if syncErr := syncBackupDaemonForConfig(cfg); syncErr != nil {
				result.Warnings = append(result.Warnings, syncErr.Error())
			}
		}
	}
	result.Manifest, result.StopSessions = nil, nil
	job.Result = &result
	if runErr != nil {
		job.Status, job.Error = backupReplaceJobFailed, runErr.Error()
	} else {
		job.Status = backupReplaceJobSucceeded
	}
	finished := time.Now().UTC()
	job.FinishedAt = &finished
	return writeBackupReplaceJob(root, job)
}

func writeBackupReplaceJob(root string, job backupReplaceJob) error {
	return writeRestoreJSON(backupReplaceJobPath(root, job.Request.JobID), job)
}

func readBackupReplaceJob(root, jobID string) (backupReplaceJob, error) {
	if !validID(jobID) {
		return backupReplaceJob{}, errors.New("invalid replacement job ID")
	}
	if err := restoreCheckPath(backupReplaceJobsDir(root)); err != nil {
		return backupReplaceJob{}, err
	}
	var job backupReplaceJob
	if err := readRestoreJSON(backupReplaceJobPath(root, jobID), &job); err != nil {
		return job, err
	}
	if job.Request.JobID != jobID || !validRestoreSnapshotID(job.Request.SnapshotID) || !validID(job.Request.TargetWorkspaceID) {
		return backupReplaceJob{}, errors.New("invalid replacement job record")
	}
	return job, nil
}

func backupReplaceJobIDs(root string) ([]string, error) {
	dir := backupReplaceJobsDir(root)
	if err := restoreCheckPath(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	var ids []string
	for _, entry := range entries {
		if id, ok := strings.CutSuffix(entry.Name(), ".json"); ok && validID(id) {
			ids = append(ids, id)
		}
	}
	return ids, err
}

func latestBackupReplaceJob(ctx context.Context, root string) (*backupReplaceJob, error) {
	ids, err := backupReplaceJobIDs(root)
	if err != nil {
		return nil, err
	}
	var latest *backupReplaceJob
	for _, id := range ids {
		job, err := readBackupReplaceJob(root, id)
		if err == nil && (latest == nil || job.StartedAt.After(latest.StartedAt)) {
			latest = &job
		}
	}
	if latest == nil {
		return nil, nil
	}
	job, err := backupReplaceJobStatus(ctx, root, *latest)
	return &job, err
}

func backupReplaceJobStatus(ctx context.Context, root string, job backupReplaceJob) (backupReplaceJob, error) {
	if job.Status == backupReplaceJobRunning {
		var err error
		job, err = reconcileInterruptedBackupReplace(ctx, root, job)
		if err != nil {
			return job, err
		}
	}
	if job.Result != nil && job.Result.OldStateArchive != "" {
		if _, _, err := replacementArchiveForRecord(root, job); err != nil {
			result := *job.Result
			result.OldStateArchive = ""
			job.Result = &result
		}
	}
	return job, nil
}

func reconcileInterruptedBackupReplace(ctx context.Context, root string, job backupReplaceJob) (backupReplaceJob, error) {
	lock, err := lockBackupReplaceWorker(root)
	if errors.Is(err, errBackupBusy) {
		return job, nil
	}
	if err != nil {
		return job, err
	}
	defer lock.Close()
	job, err = readBackupReplaceJob(root, job.Request.JobID)
	if err != nil || job.Status != backupReplaceJobRunning {
		return job, err
	}
	tx := restoreTransaction{root: root}
	if err := tx.lockRecovery(); err != nil {
		if errors.Is(err, errBackupBusy) {
			return job, nil
		}
		return job, err
	}
	defer tx.closeParent()
	defer tx.release()
	stage := backupRestoreStageDir(root)
	if err := restoreCheckPath(stage); err != nil {
		return job, err
	}
	var journal restoreReplaceJournal
	err = readRestoreJSON(restoreReplaceJournalFile(stage), &journal)
	message := "Replacement worker stopped before switching the workspace; the previous state remains active."
	job.Status, job.Error = backupReplaceJobRecovered, message
	if os.IsNotExist(err) {
		entries, readErr := os.ReadDir(filepath.Join(stage, "prev"))
		if len(entries) != 0 || readErr != nil && !os.IsNotExist(readErr) {
			err = errors.New("restore staging contains previous state without a replacement journal")
		} else {
			err = os.RemoveAll(stage)
		}
	} else if err == nil && journal.JobID == job.Request.JobID {
		var archive string
		archive, err = tx.recoverReplaceJournal(ctx, journal, true)
		if archive != "" {
			if warn := errors.Join(err, pruneReplaceArchives(root, archive)); warn != nil {
				log.Printf("warning: finalize recovered replacement archive: %v", warn)
			}
			err = nil
		}
		job.Error = "Replacement worker stopped; the previous workspace state was restored."
	}
	if err != nil {
		job.Status, job.Error = backupReplaceJobFailed, "Replacement worker stopped; recovery needs inspection: "+err.Error()
	} else {
		archives, err := completedReplaceArchives(root)
		if err != nil {
			return job, err
		}
		for _, item := range archives {
			archive := item.metadata
			if archive.JobID == job.Request.JobID && archive.SnapshotID == job.Request.SnapshotID && archive.WorkspaceID == job.Request.TargetWorkspaceID {
				job.Status, job.Error = backupReplaceJobSucceeded, ""
				job.Result = &restoreResult{Mode: restoreReplace, SnapshotID: archive.SnapshotID,
					ShortID: shortBackupID("", archive.SnapshotID), SourceWorkspaceID: archive.SourceWorkspaceID,
					TargetWorkspaceID: archive.WorkspaceID, OldStateArchive: item.path,
					ManualSteps: archive.ManualSteps, Warnings: archive.Warnings}
				break
			}
		}
	}
	finished := time.Now().UTC()
	job.FinishedAt = &finished
	return job, writeBackupReplaceJob(root, job)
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
	stage := backupRestoreStageDir(root)
	if _, err := os.Lstat(stage); !os.IsNotExist(err) {
		if err != nil {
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
	jobIDs, err := backupReplaceJobIDs(root)
	if err != nil {
		return err
	}
	running := map[string]bool{}
	for _, id := range jobIDs {
		job, err := readBackupReplaceJob(root, id)
		if err != nil {
			return err
		}
		if job.Status != backupReplaceJobRunning {
			continue
		}
		running[id] = true
		if input := job.Request.RollbackArchiveJobID; input != "" {
			_, path, err := replacementArchiveForJob(root, input)
			if err != nil {
				return err
			}
			protected[path] = true
		}
		if job.Result != nil && job.Result.OldStateArchive != "" {
			path := job.Result.OldStateArchive
			if !validReplaceArchivePath(root, path) {
				return errors.New("running replacement job has an invalid archive path")
			}
			protected[path] = true
		}
	}
	for _, item := range archives[3:] {
		if !protected[item.path] && !running[item.metadata.JobID] {
			err = errors.Join(err, os.RemoveAll(item.path))
		}
	}
	return err
}
