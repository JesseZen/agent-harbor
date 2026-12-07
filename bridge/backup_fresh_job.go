package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

var (
	errFreshRestoreBusy         = errors.New("a first-run restore is already running")
	errFreshRestoreTarget       = errors.New("first-run restore requires an empty pending Harbor workspace")
	errRestoreOperationNotFound = errors.New("restore operation was not found")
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

func freshRestoreJobLockPath(root string) string {
	return filepath.Join(root, "runtime", "fresh-restore-job.lock")
}

func freshRestoreStageDir(root string) string {
	return filepath.Join(root, "runtime", "fresh-restore-stage")
}

func lockFreshRestoreWorker(root string) (*os.File, error) {
	if err := workspaceRuntimeDir(root, true); err != nil {
		return nil, err
	}
	lease, err := lockDetachedRestoreWorker(freshRestoreJobLockPath(root))
	if errors.Is(err, errBackupBusy) {
		return nil, errFreshRestoreBusy
	}
	return lease, err
}

func readFreshRestoreJob(root string) (freshRestoreJob, error) {
	var job freshRestoreJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		job, err = loadFreshRestoreJob(tx.QueryRow(`
			SELECT j.id, j.phase, j.request, j.result, j.error FROM restore_jobs AS j
			JOIN first_run ON first_run.job_id = j.id WHERE first_run.singleton = 1
		`))
		return err
	})
	return job, err
}

// Read the selected job and its workspace state from the same SQLite snapshot.
func readFirstRunRestore(root string) (firstRunRecord, freshRestoreJob, error) {
	var record firstRunRecord
	var job freshRestoreJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		record, err = loadFirstRun(tx)
		if err != nil || record.JobID == "" {
			return err
		}
		job, err = loadFreshRestoreJob(tx.QueryRow(`
			SELECT id, phase, request, result, error FROM restore_jobs WHERE id = ?
		`, record.JobID))
		if err == nil && (record.State == firstRunRestored) != (job.Phase == freshRestoreCommitted) {
			return errors.New("first-run restore receipt does not match the workspace state")
		}
		return err
	})
	if os.IsNotExist(err) {
		err = nil
	}
	return record, job, err
}

func loadFreshRestoreJob(row *sql.Row) (freshRestoreJob, error) {
	var job freshRestoreJob
	var request, result []byte
	if err := row.Scan(&job.JobID, &job.Phase, &request, &result, &job.Error); err != nil {
		return job, err
	}
	if err := json.Unmarshal(request, &job.Request); err != nil {
		return job, err
	}
	if result != nil {
		if err := json.Unmarshal(result, &job.Result); err != nil {
			return job, err
		}
	}
	if !validID(job.JobID) || !validRestoreSnapshotID(job.Request.SnapshotID) ||
		!job.running() && job.Phase != freshRestoreCommitted && job.Phase != freshRestoreFailed ||
		job.Phase == freshRestoreCommitted && (job.Result == nil || job.Result.SnapshotID != job.Request.SnapshotID) {
		return freshRestoreJob{}, errors.New("invalid first-run restore job")
	}
	return job, nil
}

func insertFreshRestoreJob(tx *sql.Tx, job freshRestoreJob) error {
	request, err := json.Marshal(job.Request)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO restore_jobs (id, phase, request) VALUES (?, ?, ?)",
		job.JobID, job.Phase, request)
	return err
}

func updateFreshRestoreJob(tx *sql.Tx, job freshRestoreJob) error {
	var result []byte
	if job.Result != nil {
		var err error
		result, err = json.Marshal(job.Result)
		if err != nil {
			return err
		}
	}
	changed, err := tx.Exec(`
		UPDATE restore_jobs SET phase = ?, result = ?, error = ?
		WHERE id = (SELECT job_id FROM first_run WHERE singleton = 1) AND id = ?
	`, job.Phase, result, job.Error, job.JobID)
	if err != nil {
		return err
	}
	count, err := changed.RowsAffected()
	if err == nil && count != 1 {
		return errors.New("first-run restore job is no longer current")
	}
	return err
}

func writeFreshRestoreJob(root string, job freshRestoreJob) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		return updateFreshRestoreJob(tx, job)
	})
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

// Replaying an operation never starts a second worker. The password belongs to
// the first submission and is deliberately excluded from the persisted request.
func replayFreshRestore(root string, req freshRestoreRequest) (freshRestoreJobStatus, bool, error) {
	if req.OperationID == "" {
		return freshRestoreJobStatus{}, false, nil
	}
	job, err := findFreshRestoreJob(root, req.OperationID)
	if os.IsNotExist(err) || errors.Is(err, sql.ErrNoRows) {
		return freshRestoreJobStatus{}, false, nil
	}
	if err != nil {
		return freshRestoreJobStatus{}, false, err
	}
	if err := matchFreshRestoreRequest(job.Request, req); err != nil {
		return freshRestoreJobStatus{}, false, err
	}
	return job.status(), true, nil
}

func matchFreshRestoreRequest(stored, submitted freshRestoreRequest) error {
	saved, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	incoming, err := json.Marshal(submitted)
	if err != nil {
		return err
	}
	if !bytes.Equal(saved, incoming) {
		return errors.New("restore operation ID already belongs to a different request")
	}
	return nil
}

func (harborService) StartFreshRestore(req freshRestoreRequest) (freshRestoreJobStatus, error) {
	if req.OperationID != "" && !validID(req.OperationID) {
		return freshRestoreJobStatus{}, errors.New("invalid restore operation ID")
	}
	root, err := bridgeHome()
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if err := restoreCheckPath(root); err != nil {
		return freshRestoreJobStatus{}, err
	}
	if replay, found, err := replayFreshRestore(root, req); found || err != nil {
		return replay, err
	}
	if err := validateRestoreOptions(req.options(false)); err != nil {
		return freshRestoreJobStatus{}, err
	}
	if err := checkBackupRepository(req.Repository); err != nil {
		return freshRestoreJobStatus{}, err
	}
	if req.PasswordFile == "" && len(req.PasswordFromStdin) == 0 {
		return freshRestoreJobStatus{}, errors.New("first-run restore requires a repository password")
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
		if errors.Is(err, errFreshRestoreBusy) {
			if replay, found, replayErr := replayFreshRestore(root, req); found || replayErr != nil {
				return replay, replayErr
			}
		}
		return freshRestoreJobStatus{}, err
	}
	defer lease.Close()
	if replay, found, err := replayFreshRestore(root, req); found || err != nil {
		return replay, err
	}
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
	id := req.OperationID
	if id == "" {
		id, err = opaqueProfileID()
		if err != nil {
			return freshRestoreJobStatus{}, err
		}
		req.OperationID = id
	}
	input := freshRestoreWorkerInput{Password: req.PasswordFromStdin, S3Environment: req.s3Environment}
	req.PasswordFromStdin = nil
	req.s3Environment = nil
	job := freshRestoreJob{freshRestoreJobStatus: freshRestoreJobStatus{JobID: id, Phase: freshRestoreChecking}, Request: req}
	record.JobID = id
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		if err := insertFreshRestoreJob(tx, job); err != nil {
			return err
		}
		return saveFirstRun(tx, record)
	}); err != nil {
		return freshRestoreJobStatus{}, err
	}
	if err := launchFreshRestoreProcess(root, id, lease, input); err != nil {
		job.Phase, job.Error = freshRestoreFailed, err.Error()
		return job.status(), errors.Join(err, writeFreshRestoreJob(root, job))
	}
	return job.status(), nil
}

type freshRestoreWorkerInput struct {
	Password      []byte
	S3Environment map[string]string
}

func launchFreshRestoreProcess(root, id string, lease *os.File, input freshRestoreWorkerInput) error {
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
	return json.NewEncoder(writer).Encode(input)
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
	var input freshRestoreWorkerInput
	runErr := json.NewDecoder(io.LimitReader(os.Stdin, workspaceRequestLimit)).Decode(&input)
	defer func() { clear(input.Password) }()
	if runErr == nil && len(input.Password) == 0 && job.Request.PasswordFile == "" {
		runErr = errors.New("first-run restore worker did not receive a repository password")
	}
	if runErr == nil {
		opts := job.Request.options(false)
		if len(input.Password) != 0 {
			opts.PasswordFromStdin = input.Password
		}
		opts.s3Environment = input.S3Environment
		opts.freshJobID = job.JobID
		_, runErr = (harborService{}).RestoreWorkspace(ctx, opts)
	}
	if runErr != nil {
		_, _, err = recoverFreshRestore(root, runErr)
	}
	return err
}

func findFreshRestoreJob(root, id string) (freshRestoreJob, error) {
	var job freshRestoreJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		job, err = loadFreshRestoreJob(tx.QueryRow(`
			SELECT id, phase, request, result, error FROM restore_jobs WHERE id = ?
		`, id))
		return err
	})
	return job, err
}

func (h harborService) FreshRestoreOperationStatus(id string) (freshRestoreJobStatus, error) {
	if !validID(id) {
		return freshRestoreJobStatus{}, errors.New("invalid restore operation ID")
	}
	root, err := bridgeHome()
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	job, err := findFreshRestoreJob(root, id)
	if os.IsNotExist(err) || errors.Is(err, sql.ErrNoRows) {
		return freshRestoreJobStatus{}, errRestoreOperationNotFound
	}
	if err != nil || !job.running() {
		return job.status(), err
	}
	// Reconcile the filesystem journal if this is still the active operation.
	active, err := h.FreshRestoreStatus()
	if err != nil || active.JobID == id {
		return active, err
	}
	job, err = findFreshRestoreJob(root, id)
	return job.status(), err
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
		_, job, err = readFirstRunRestore(root)
	} else if err != nil {
		return freshRestoreJobStatus{}, err
	} else {
		defer lease.Close()
		_, job, err = recoverFreshRestore(root, nil)
	}
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	return job.status(), nil
}

// The caller holds the worker lease. A surviving committed journal takes
// precedence over the job phase, which can lag behind the state swap.
func recoverFreshRestore(root string, cause error) (firstRunRecord, freshRestoreJob, error) {
	record, job, err := readFirstRunRestore(root)
	if err != nil || record.JobID == "" {
		return record, job, err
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
		record, job, err = readFirstRunRestore(root)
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
	record.State = firstRunRestored
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		if err := updateFreshRestoreJob(tx, job); err != nil {
			return err
		}
		return saveFirstRun(tx, record)
	})
}
