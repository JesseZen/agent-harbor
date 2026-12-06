package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

var (
	errFreshRestoreBusy   = errors.New("a first-run restore is already running")
	errFreshRestoreTarget = errors.New("first-run restore requires an empty pending Harbor workspace")
)

type freshRestoreJob struct {
	freshRestoreJobStatus
	Request freshRestoreRequest `json:"request"`
}

func (j freshRestoreJob) status() freshRestoreJobStatus {
	status := j.freshRestoreJobStatus
	if status.JobID != "" {
		status.Request = &j.Request
	}
	return status
}

func freshRestoreJobPath(root string) string {
	return filepath.Join(root, "runtime", "fresh-restore-job.json")
}

func freshRestoreJobLockPath(root string) string {
	return filepath.Join(root, "runtime", "fresh-restore-job.lock")
}

func freshRestoreStageDir(root string) string {
	return filepath.Join(root, "runtime", "fresh-restore-stage")
}

func lockFreshRestoreWorker(root string) (*os.File, error) {
	runtime := filepath.Dir(freshRestoreJobPath(root))
	if err := restoreCheckPath(runtime); err != nil {
		return nil, err
	}
	if err := os.Mkdir(runtime, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	if info, err := os.Lstat(runtime); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, errors.New("first-run restore runtime directory must be private (mode 0700)")
	}
	lease, err := lockDetachedRestoreWorker(freshRestoreJobLockPath(root))
	if errors.Is(err, errBackupBusy) {
		return nil, errFreshRestoreBusy
	}
	return lease, err
}

func readFreshRestoreJob(root string) (freshRestoreJob, error) {
	var job freshRestoreJob
	if err := restoreCheckPath(filepath.Dir(freshRestoreJobPath(root))); err != nil {
		return job, err
	}
	if err := readRestoreJSON(freshRestoreJobPath(root), &job); err != nil {
		return job, err
	}
	if !validID(job.JobID) || !validRestoreSnapshotID(job.Request.SnapshotID) ||
		!job.running() && job.Phase != freshRestoreCommitted && job.Phase != freshRestoreFailed ||
		job.Phase == freshRestoreCommitted && (job.Result == nil || job.Result.SnapshotID != job.Request.SnapshotID) {
		return freshRestoreJob{}, errors.New("invalid first-run restore job")
	}
	return job, nil
}

func writeFreshRestoreJob(root string, job freshRestoreJob) error {
	return writeRestoreJSON(freshRestoreJobPath(root), job)
}

func advanceFreshRestoreJob(root, id, phase string) error {
	job, err := readFreshRestoreJob(root)
	if err != nil {
		return err
	}
	if job.JobID != id || !job.running() {
		return errors.New("first-run restore phase does not match the running job")
	}
	job.Phase = phase
	return writeFreshRestoreJob(root, job)
}

func (harborService) StartFreshRestore(req freshRestoreRequest) (freshRestoreJobStatus, error) {
	if err := validateRestoreOptions(req.options(false)); err != nil {
		return freshRestoreJobStatus{}, err
	}
	if err := checkBackupRepository(req.Repository); err != nil {
		return freshRestoreJobStatus{}, err
	}
	if req.PasswordFile == "" && len(req.PasswordFromStdin) == 0 {
		return freshRestoreJobStatus{}, errors.New("first-run restore requires a repository password")
	}
	root, err := bridgeHome()
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if err := restoreCheckPath(root); err != nil {
		return freshRestoreJobStatus{}, err
	}
	record, err := readFirstRun(root)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if record.State != firstRunPending {
		return freshRestoreJobStatus{}, errFreshRestoreTarget
	}
	lease, err := lockFreshRestoreWorker(root)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	defer lease.Close()
	record, _, err = recoverFreshRestore(root, nil)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	target, err := classifyRestoreTarget(root, backupManifest{}, nil)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if record.State != firstRunPending || !target.freshShell {
		return freshRestoreJobStatus{}, errFreshRestoreTarget
	}
	id, err := opaqueProfileID()
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	password := req.PasswordFromStdin
	req.PasswordFromStdin = nil
	job := freshRestoreJob{freshRestoreJobStatus: freshRestoreJobStatus{JobID: id, Phase: freshRestoreChecking}, Request: req}
	if err := writeFreshRestoreJob(root, job); err != nil {
		return freshRestoreJobStatus{}, err
	}
	record.JobID = id
	if err := writeFirstRun(root, record); err != nil {
		return freshRestoreJobStatus{}, err
	}
	if err := launchFreshRestoreProcess(root, id, lease, password); err != nil {
		job.Phase, job.Error = freshRestoreFailed, err.Error()
		return job.status(), errors.Join(err, writeFreshRestoreJob(root, job))
	}
	return job.status(), nil
}

func launchFreshRestoreProcess(root, id string, lease *os.File, password []byte) error {
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	if err := launchDetachedRestoreProcess(root, "_fresh-restore-worker", "fresh-restore:"+id, id, lease, reader); err != nil {
		return err
	}
	_ = reader.Close()
	_, err = writer.Write(password)
	return err
}

func runFreshRestoreWorker(args []string) error {
	if len(args) != 1 || !validID(args[0]) || os.Getenv(processStartedAtVariable) != "fresh-restore:"+args[0] {
		return errors.New("invalid first-run restore worker invocation")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	lease := os.NewFile(detachedRestoreWorkerLockFD, "first-run restore lease")
	syscall.CloseOnExec(detachedRestoreWorkerLockFD)
	defer lease.Close()
	job, err := readFreshRestoreJob(root)
	if err != nil {
		return err
	}
	record, err := readFirstRun(root)
	if err != nil {
		return err
	}
	if record.State != firstRunPending || record.JobID != args[0] || job.JobID != args[0] || job.Phase != freshRestoreChecking {
		return errors.New("first-run restore worker job identity did not match")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	password, runErr := io.ReadAll(io.LimitReader(os.Stdin, 4097))
	defer clear(password)
	if runErr == nil && len(password) == 0 && job.Request.PasswordFile == "" {
		runErr = errors.New("first-run restore worker did not receive a repository password")
	}
	if runErr == nil {
		opts := job.Request.options(false)
		if len(password) != 0 {
			opts.PasswordFromStdin = password
		}
		opts.freshJobID = job.JobID
		_, runErr = (harborService{}).RestoreWorkspace(ctx, opts)
	}
	if runErr != nil {
		_, _, err = recoverFreshRestore(root, runErr)
	}
	return err
}

func (harborService) FreshRestoreStatus() (freshRestoreJobStatus, error) {
	root, err := bridgeHome()
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	record, err := readFirstRun(root)
	if err != nil || record.JobID == "" {
		return freshRestoreJobStatus{}, err
	}
	lease, err := lockFreshRestoreWorker(root)
	var job freshRestoreJob
	if errors.Is(err, errFreshRestoreBusy) {
		job, err = readFreshRestoreJob(root)
		if err == nil && job.Phase == freshRestoreCommitted {
			record, err = readFirstRun(root)
		}
	} else if err != nil {
		return freshRestoreJobStatus{}, err
	} else {
		defer lease.Close()
		record, job, err = recoverFreshRestore(root, nil)
	}
	if job.Phase == freshRestoreCommitted && (err != nil || record.State != firstRunRestored || record.JobID != job.JobID) {
		job.Phase, job.Result = freshRestoreSwitching, nil
	}
	return job.status(), err
}

// The caller holds the worker lease. A surviving committed journal takes
// precedence over the job phase, which can lag behind the state swap.
func recoverFreshRestore(root string, cause error) (firstRunRecord, freshRestoreJob, error) {
	record, err := readFirstRun(root)
	if err != nil || record.JobID == "" {
		return record, freshRestoreJob{}, err
	}
	job, err := readFreshRestoreJob(root)
	if err != nil {
		return record, job, err
	}
	if job.JobID != record.JobID {
		// A new submission can die after replacing the job file but before
		// publishing its ID. The worker is launched only after both writes.
		return record, freshRestoreJob{}, nil
	}
	stage := freshRestoreStageDir(root)
	if err := restoreCheckPath(stage); err != nil {
		return record, job, err
	}
	if err := os.RemoveAll(stage + ".discard"); err != nil {
		return record, job, err
	}
	if _, err := os.Lstat(stage); err == nil {
		if err := recoverFreshRestoreStage(root, stage, job.JobID); err != nil {
			return record, job, err
		}
		record, err = readFirstRun(root)
		if err != nil {
			return record, job, err
		}
		job, err = readFreshRestoreJob(root)
		if err != nil {
			return record, job, err
		}
	} else if !os.IsNotExist(err) {
		return record, job, err
	}
	if job.running() {
		job.Phase, job.Error = freshRestoreFailed, "First-run restore stopped before committing. Preview the restore again to retry."
		if cause != nil {
			job.Error = cause.Error()
		}
		err = writeFreshRestoreJob(root, job)
	}
	return record, job, err
}

func recoverFreshRestoreStage(root, stage, jobID string) error {
	tx := restoreTransaction{root: root, stage: stage, prev: filepath.Join(stage, "prev"), fresh: true}
	if err := tx.lockRecovery(); err != nil {
		return err
	}
	defer tx.closeParent()
	defer tx.release()
	var journal restoreReplaceJournal
	err := readRestoreJSON(restoreReplaceJournalFile(stage), &journal)
	if os.IsNotExist(err) {
		entries, err := os.ReadDir(tx.prev)
		if len(entries) != 0 || err != nil && !os.IsNotExist(err) {
			return errors.New("first-run restore staging contains previous state without a journal")
		}
		return discardFreshRestoreStage(stage)
	}
	if err != nil {
		return err
	}
	return tx.recoverFreshJournal(context.Background(), journal, jobID)
}

func freshRestoreReceipt(result restoreResult) *restoreResult {
	result.Manifest = nil
	return &result
}

func publishFreshRestoreReceipt(root, id string, result *restoreResult) error {
	record, err := readFirstRun(root)
	if err != nil {
		return err
	}
	job, err := readFreshRestoreJob(root)
	if err != nil {
		return err
	}
	if record.JobID != id || job.JobID != id || result.SnapshotID != job.Request.SnapshotID {
		return errors.New("first-run restore receipt does not match the submitted job")
	}
	if record.State == firstRunRestored {
		return nil
	}
	job.Phase, job.Result, job.Error = freshRestoreCommitted, result, ""
	if err := writeFreshRestoreJob(root, job); err != nil {
		return err
	}
	record.State = firstRunRestored
	return writeFirstRun(root, record)
}
