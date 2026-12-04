package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const backupReplaceWorkerLockFD = 3

var launchBackupReplaceWorker = launchBackupReplaceProcess

func backupReplaceJobsDir(root string) string {
	return filepath.Join(backupRootDir(root), "replace-jobs")
}

func backupReplaceJobPath(root, id string) string {
	return filepath.Join(backupReplaceJobsDir(root), id+".json")
}

func backupReplaceJobLockPath(root string) string {
	return filepath.Join(backupReplaceJobsDir(root), "worker.lock")
}

func startBackupReplaceJob(request backupReplaceRequest) (backupReplaceJob, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupReplaceJob{}, err
	}
	if !validRestoreSnapshotID(request.SnapshotID) || !validID(request.TargetWorkspaceID) || request.ExpectedStopSessionIDs == nil {
		return backupReplaceJob{}, errors.New("replacement requires a reviewed snapshot, workspace, and stop list")
	}
	if request.RollbackArchiveJobID != "" {
		_, archive, _, err := replacementArchiveForJob(root, request.RollbackArchiveJobID)
		if err != nil || archive.SnapshotID != request.SnapshotID || archive.WorkspaceID != request.TargetWorkspaceID {
			return backupReplaceJob{}, errors.New("rollback archive does not match the reviewed workspace")
		}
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
	lock, err := openRestoreLock(backupReplaceJobLockPath(root), true)
	if err != nil {
		return backupReplaceJob{}, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return backupReplaceJob{}, errors.New("a workspace replacement is already running")
	}
	jobID, err := opaqueProfileID()
	if err != nil {
		_ = lock.Close()
		return backupReplaceJob{}, err
	}
	request.JobID = jobID
	job := backupReplaceJob{Request: request, Status: backupReplaceJobRunning, StartedAt: time.Now().UTC()}
	if err := writeBackupReplaceJob(root, job); err != nil {
		_ = lock.Close()
		return backupReplaceJob{}, err
	}
	if err := launchBackupReplaceWorker(root, jobID, lock); err != nil {
		job.Status, job.Error = backupReplaceJobFailed, err.Error()
		finished := time.Now().UTC()
		job.FinishedAt = &finished
		_ = writeBackupReplaceJob(root, job)
		_ = lock.Close()
		return job, err
	}
	_ = lock.Close()
	return job, nil
}

func launchBackupReplaceProcess(root, jobID string, lock *os.File) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devNull.Close()
	token := "backup-replace:" + jobID
	cmd := exec.Command(bin, "_backup-replace-worker", jobID)
	cmd.Env = replaceEnvironment(os.Environ(), map[string]*string{
		"AGENT_HARBOR_BRIDGE_HOME": &root,
		processStartedAtVariable:   &token,
	})
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devNull, devNull, devNull
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func runBackupReplaceWorker(args []string) error {
	if len(args) != 1 || !validID(args[0]) {
		return errors.New("usage: _backup-replace-worker JOB_ID")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	lease := os.NewFile(backupReplaceWorkerLockFD, backupReplaceJobLockPath(root))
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

func latestBackupReplaceJob(root string) (*backupReplaceJob, error) {
	if err := restoreCheckPath(backupReplaceJobsDir(root)); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(backupReplaceJobsDir(root))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var jobs []backupReplaceJob
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		job, err := readBackupReplaceJob(root, strings.TrimSuffix(entry.Name(), ".json"))
		if err != nil {
			continue
		}
		jobs = append(jobs, job)
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].StartedAt.After(jobs[j].StartedAt) })
	job := jobs[0]
	if job.Status == backupReplaceJobRunning {
		if held, err := restoreFileLockHeld(backupReplaceJobLockPath(root)); err != nil {
			return nil, err
		} else if held {
			return &job, nil
		}
		job, err = reconcileInterruptedBackupReplace(root, job)
		if err != nil {
			return nil, err
		}
	}
	return &job, nil
}

func reconcileInterruptedBackupReplace(root string, job backupReplaceJob) (backupReplaceJob, error) {
	stage := backupRestoreStageDir(root)
	if _, err := os.Lstat(stage); os.IsNotExist(err) {
		archive, record, err := findReplaceArchive(root, job.Request)
		if err != nil {
			return job, err
		}
		if archive != "" {
			job.Status = backupReplaceJobSucceeded
			job.Result = &restoreResult{Mode: restoreReplace, SnapshotID: job.Request.SnapshotID,
				ShortID: shortBackupID("", job.Request.SnapshotID), TargetWorkspaceID: job.Request.TargetWorkspaceID,
				OldStateArchive: archive, WriteAuthorized: false,
				ManualSteps: record.ManualSteps, Warnings: record.Warnings}
		} else {
			job.Status, job.Error = backupReplaceJobRecovered, "Replacement worker stopped before switching the workspace; the previous state remains active."
		}
		finished := time.Now().UTC()
		job.FinishedAt = &finished
		return job, writeBackupReplaceJob(root, job)
	} else if err != nil {
		return job, err
	}
	unlock, err := acquireBackupLock(root, true)
	if errors.Is(err, errBackupBusy) {
		return job, nil
	}
	if err != nil {
		return job, err
	}
	var journal restoreReplaceJournal
	journalErr := readRestoreJSON(restoreReplaceJournalFile(stage), &journal)
	if os.IsNotExist(journalErr) {
		recoveryErr := os.RemoveAll(stage)
		unlock()
		if recoveryErr != nil {
			job.Status, job.Error = backupReplaceJobFailed, "Replacement stopped before switching; staging cleanup failed: "+recoveryErr.Error()
		} else {
			job.Status, job.Error = backupReplaceJobRecovered, "Replacement stopped before switching; the current workspace remains active."
		}
		finished := time.Now().UTC()
		job.FinishedAt = &finished
		return job, writeBackupReplaceJob(root, job)
	}
	if journalErr != nil {
		unlock()
		return job, journalErr
	}
	archive, recovered, recoveryErr := recoverInterruptedReplace(root)
	unlock()
	if recoveryErr != nil {
		job.Status, job.Error = backupReplaceJobFailed, "Replacement worker stopped; recovery needs inspection: "+recoveryErr.Error()
	} else if recovered && archive != "" {
		_, record, archiveErr := findReplaceArchive(root, job.Request)
		if archiveErr != nil {
			return job, archiveErr
		}
		job.Status = backupReplaceJobSucceeded
		job.Result = &restoreResult{Mode: restoreReplace, SnapshotID: job.Request.SnapshotID,
			ShortID: shortBackupID("", job.Request.SnapshotID), TargetWorkspaceID: job.Request.TargetWorkspaceID,
			OldStateArchive: archive, WriteAuthorized: false}
		if record != nil {
			job.Result.ManualSteps, job.Result.Warnings = record.ManualSteps, record.Warnings
		}
	} else {
		job.Status, job.Error = backupReplaceJobRecovered, "Replacement worker stopped; the previous workspace state was restored."
	}
	finished := time.Now().UTC()
	job.FinishedAt = &finished
	return job, writeBackupReplaceJob(root, job)
}

func findReplaceArchive(root string, request backupReplaceRequest) (string, *restoreReplaceArchive, error) {
	dir := filepath.Join(backupRootDir(root), "replace-archives")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	var found string
	var foundArchive *restoreReplaceArchive
	var latest time.Time
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		var archive restoreReplaceArchive
		if err := readRestoreJSON(filepath.Join(dir, entry.Name(), "archive.json"), &archive); err != nil {
			continue
		}
		if archive.SnapshotID == request.SnapshotID && archive.WorkspaceID == request.TargetWorkspaceID &&
			(request.JobID == "" || archive.JobID == request.JobID) && archive.CreatedAt.After(latest) {
			latest = archive.CreatedAt
			found = filepath.Join(dir, entry.Name())
			foundArchive = &archive
		}
	}
	return found, foundArchive, nil
}

func replacementArchiveForJob(root, jobID string) (backupReplaceJob, restoreReplaceArchive, string, error) {
	job, err := readBackupReplaceJob(root, jobID)
	if err != nil {
		return job, restoreReplaceArchive{}, "", err
	}
	if job.Status != backupReplaceJobSucceeded || job.Result == nil || job.Result.OldStateArchive == "" {
		return job, restoreReplaceArchive{}, "", errors.New("replacement job has no completed rollback archive")
	}
	archiveRoot := job.Result.OldStateArchive
	if !cleanRestorePath(archiveRoot) || !restoreContains(root, archiveRoot) ||
		filepath.Dir(archiveRoot) != filepath.Join(backupRootDir(root), "replace-archives") {
		return job, restoreReplaceArchive{}, "", errors.New("replacement archive path is invalid")
	}
	var archive restoreReplaceArchive
	if err := readRestoreJSON(filepath.Join(archiveRoot, "archive.json"), &archive); err != nil {
		return job, archive, "", err
	}
	if archive.JobID != job.Request.JobID {
		return job, archive, "", errors.New("replacement archive does not belong to this job")
	}
	journal := restoreReplaceJournal{
		Version: restoreReplaceJournalVersion, Phase: "switching", SnapshotID: archive.SnapshotID, JobID: archive.JobID,
		SourceWorkspaceID: archive.SourceWorkspaceID, TargetWorkspaceID: archive.WorkspaceID,
		ArchiveRel: filepath.Join("backup", "replace-archives", filepath.Base(archiveRoot)),
		Paths:      archive.Paths, ProjectFiles: archive.ProjectFiles,
		ProjectDirectories:          archive.ProjectDirectoriesToRemove,
		ProjectDirectoriesToRestore: archive.ProjectDirectoriesToCreate,
	}
	if archive.StateDirectory != filepath.Join(journal.ArchiveRel, "state") || validateReplaceRestoreJournal(journal) != nil {
		return job, archive, "", errors.New("replacement archive metadata is invalid")
	}
	if _, err := os.Stat(filepath.Join(root, archive.StateDirectory)); err != nil {
		return job, archive, "", errors.New("replacement archive has already been applied or is incomplete")
	}
	return job, archive, archiveRoot, nil
}
