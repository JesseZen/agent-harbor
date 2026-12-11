package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

var (
	errFreshRestoreBusy         = errors.New("a first-run restore is already running")
	errFreshRestoreTarget       = errors.New("first-run restore requires an empty pending Harbor workspace")
	errRestoreOperationNotFound = errors.New("restore operation was not found")
)

type freshRestoreJob struct {
	freshRestoreJobStatus
	Request                  freshRestoreRequest `json:"request"`
	preparedWorkspaceID      string
	needsCallerS3Environment bool
}

const maxFreshRestoreAttempts = 2

func (j freshRestoreJob) status() freshRestoreJobStatus {
	status := j.freshRestoreJobStatus
	status.AwaitingCredentials = status.Phase == freshRestoreInterrupted && !j.hasInput(freshRestoreWorkerInput{})
	if status.JobID != "" {
		status.Request = &j.Request
		status.Mode = j.Request.Mode
		if status.Mode == "" {
			status.Mode = restoreCrossHost
		}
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
	_, job, err := readFirstRunRestore(root)
	if err == nil && job.JobID == "" {
		err = sql.ErrNoRows
	}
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
		job, err = queryFreshRestoreJob(tx, record.JobID)
		if err == nil && (job.Request.Mode != "" || (record.State == firstRunRestored) != (job.Phase == freshRestoreCommitted)) {
			return errors.New("first-run restore receipt does not match the workspace state")
		}
		return err
	})
	if os.IsNotExist(err) {
		err = nil
	}
	return record, job, err
}

func queryFreshRestoreJob(tx *sql.Tx, id string) (freshRestoreJob, error) {
	version, err := workspaceStateVersion(tx)
	if err != nil {
		return freshRestoreJob{}, err
	}
	fields := "'', '', 0, 0"
	if version >= 4 {
		fields = "target_workspace_id, prepared_workspace_id, attempts, needs_caller_s3_environment"
	}
	if version >= 7 {
		fields += ", started_at_ms, finished_at_ms"
	} else {
		fields += ", 0, 0"
	}
	return loadFreshRestoreJob(tx.QueryRow("SELECT id, phase, request, result, error, "+fields+" FROM restore_jobs WHERE id = ?", id))
}

func loadFreshRestoreJob(row *sql.Row) (freshRestoreJob, error) {
	var job freshRestoreJob
	var request, result []byte
	var started, finished int64
	if err := row.Scan(&job.JobID, &job.Phase, &request, &result, &job.Error, &job.TargetWorkspaceID, &job.preparedWorkspaceID,
		&job.Attempt, &job.needsCallerS3Environment, &started, &finished); err != nil {
		return job, err
	}
	if started != 0 {
		job.StartedAt = time.UnixMilli(started).UTC()
	}
	if finished != 0 {
		at := time.UnixMilli(finished).UTC()
		job.FinishedAt = &at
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
		job.Request.Mode != "" && job.Request.Mode != restoreRollback && job.Request.Mode != restoreReplace ||
		(job.Request.Mode == restoreReplace) != (job.Request.Replacement != nil) ||
		job.Request.Replacement != nil && (job.Request.Replacement.JobID != job.JobID ||
			job.Request.Replacement.TargetWorkspaceID != job.TargetWorkspaceID ||
			job.Request.Replacement.SnapshotID != job.Request.SnapshotID ||
			job.Request.Replacement.Repository != job.Request.Repository) ||
		job.TargetWorkspaceID != "" && !validID(job.TargetWorkspaceID) ||
		job.preparedWorkspaceID != "" && job.preparedWorkspaceID != job.TargetWorkspaceID ||
		job.Attempt < 0 || job.Attempt > maxFreshRestoreAttempts || job.Attempt > 0 && job.TargetWorkspaceID == "" ||
		job.Phase == freshRestoreInterrupted && (job.Attempt == 0 || job.Attempt >= maxFreshRestoreAttempts) ||
		!job.pending() && job.Phase != freshRestoreCommitted && job.Phase != freshRestoreFailed ||
		job.Phase == freshRestoreCommitted && (job.Result == nil || !job.matchesResult(job.Result)) {
		return freshRestoreJob{}, errors.New("invalid workspace restore job")
	}
	return job, nil
}

func (j freshRestoreJob) matchesResult(result *restoreResult) bool {
	if j.Request.Mode == restoreRollback && (result.Mode != restoreRollback ||
		result.SourceWorkspaceID != j.TargetWorkspaceID || result.Repository != j.Request.Repository) {
		return false
	}
	if j.Request.Mode == restoreReplace && (result.Mode != restoreReplace || result.Repository != j.Request.Repository) {
		return false
	}
	return result.SnapshotID == j.Request.SnapshotID &&
		(j.TargetWorkspaceID == "" || result.TargetWorkspaceID == j.TargetWorkspaceID)
}

func insertFreshRestoreJob(tx *sql.Tx, job freshRestoreJob) error {
	request, err := json.Marshal(job.Request)
	if err != nil {
		return err
	}
	started := job.StartedAt
	if started.IsZero() {
		started = time.Now()
	}
	_, err = tx.Exec(`INSERT INTO restore_jobs (id, phase, request, target_workspace_id, prepared_workspace_id, attempts,
		needs_caller_s3_environment, started_at_ms) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, job.JobID, job.Phase, request,
		job.TargetWorkspaceID, job.preparedWorkspaceID, job.Attempt, job.needsCallerS3Environment, started.UnixMilli())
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
	finished := int64(0)
	if !job.pending() {
		finished = time.Now().UnixMilli()
		if job.FinishedAt != nil {
			finished = job.FinishedAt.UnixMilli()
		}
	}
	changed, err := tx.Exec(`UPDATE restore_jobs SET phase = ?, result = ?, error = ?, attempts = ?, finished_at_ms = ?
		WHERE id = ? AND COALESCE(json_extract(request, '$.mode'), '') = ?
		AND (? != '' OR id = (SELECT job_id FROM first_run WHERE singleton = 1))`,
		job.Phase, result, job.Error, job.Attempt, finished, job.JobID, job.Request.Mode, job.Request.Mode)
	if err != nil {
		return err
	}
	count, err := changed.RowsAffected()
	if err == nil && count != 1 {
		return errors.New("restore job is no longer current")
	}
	return err
}

func writeFreshRestoreJob(root string, job freshRestoreJob) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		return updateFreshRestoreJob(tx, job)
	})
}

func advanceFreshRestoreJob(root, id, phase string) error {
	job, err := findFreshRestoreJob(root, id)
	if err != nil {
		return err
	}
	if job.JobID != id || !validFreshRestoreAdvance(job.Phase, phase) {
		return errors.New("first-run restore phase does not match the running job")
	}
	job.Phase = phase
	return writeFreshRestoreJob(root, job)
}

func validFreshRestoreAdvance(from, to string) bool {
	switch to {
	case freshRestoreExtracting:
		return from == freshRestoreChecking
	case freshRestoreRestoringProjects:
		return from == freshRestoreExtracting
	case freshRestoreSwitching:
		return from == freshRestoreExtracting || from == freshRestoreRestoringProjects
	default:
		return false
	}
}

// The operation ID is bound to the original request. Credentials can be
// resupplied when a later service process needs to relaunch the job.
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
	if req.Mode == restoreRollback {
		return startWorkspaceRollback(root, req)
	}
	if req.Mode == restoreReplace {
		return startWorkspaceReplacement(root, req)
	}
	if req.Mode != "" {
		return freshRestoreJobStatus{}, errors.New("unsupported workspace restore mode")
	}
	replay, found, err := replayFreshRestore(root, req)
	if err != nil || found && !replay.pending() {
		return replay, err
	}
	if !found {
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
	record, previous, err := recoverFreshRestore(root, nil)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	input := freshRestoreWorkerInput{Password: req.PasswordFromStdin, S3Environment: req.s3Environment}
	if replay, found, err := replayFreshRestore(root, req); found || err != nil {
		if err == nil && replay.Phase == freshRestoreInterrupted && previous.JobID == replay.JobID {
			return restartFreshRestore(root, previous, lease, input)
		}
		return replay, err
	}
	target, err := classifyRestoreTarget(root, backupManifest{}, nil)
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	if record.State != firstRunPending || !target.freshShell {
		return freshRestoreJobStatus{}, errFreshRestoreTarget
	}
	if req.ExpectedWorkspaceID != nil && *req.ExpectedWorkspaceID != target.workspaceID {
		return freshRestoreJobStatus{}, errors.New("restore workspace identity changed after preview; review the target again")
	}
	workspaceID := target.workspaceID
	if workspaceID == "" {
		workspaceID, err = opaqueProfileID()
		if err != nil {
			return freshRestoreJobStatus{}, err
		}
	}
	id := req.OperationID
	if id == "" {
		id, err = opaqueProfileID()
		if err != nil {
			return freshRestoreJobStatus{}, err
		}
		req.OperationID = id
	}
	req.PasswordFromStdin = nil
	req.s3Environment = nil
	job := freshRestoreJob{
		freshRestoreJobStatus: freshRestoreJobStatus{JobID: id, Phase: freshRestoreChecking, TargetWorkspaceID: workspaceID, Attempt: 1},
		Request:               req, preparedWorkspaceID: target.workspaceID, needsCallerS3Environment: input.S3Environment != nil,
	}
	record.JobID = id
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		if previous.Phase == freshRestoreInterrupted {
			previous.Phase, previous.Error = freshRestoreFailed, "A new restore superseded this operation."
			if err := updateFreshRestoreJob(tx, previous); err != nil {
				return err
			}
		}
		if err := insertFreshRestoreJob(tx, job); err != nil {
			return err
		}
		return saveFirstRun(tx, record)
	}); err != nil {
		return freshRestoreJobStatus{}, err
	}
	return launchFreshRestoreAttempt(root, job, lease, input)
}

type freshRestoreWorkerInput struct {
	Password      []byte
	S3Environment map[string]string
}

func (j freshRestoreJob) hasInput(input freshRestoreWorkerInput) bool {
	if j.Request.Replacement != nil && j.Request.Replacement.RollbackArchiveJobID != "" {
		return true
	}
	return (j.Request.PasswordFile != "" || len(input.Password) != 0) &&
		(!j.needsCallerS3Environment || input.S3Environment != nil)
}

func (j freshRestoreJob) validateInput(input freshRestoreWorkerInput) error {
	if !j.hasInput(input) || !validWorkspaceS3Environment(input.S3Environment) {
		return errors.New("first-run restore worker did not receive the required repository credentials")
	}
	if j.Request.PasswordFile != "" && len(input.Password) != 0 {
		return errors.New("choose either a password file or password from stdin")
	}
	return nil
}

func restartFreshRestore(root string, job freshRestoreJob, lease *os.File, input freshRestoreWorkerInput) (freshRestoreJobStatus, error) {
	if job.Phase != freshRestoreInterrupted || !job.hasInput(input) {
		return job.status(), nil
	}
	if err := job.validateInput(input); err != nil {
		return job.status(), err
	}
	job.Phase, job.Error = freshRestoreChecking, ""
	job.Attempt++
	if err := writeFreshRestoreJob(root, job); err != nil {
		return freshRestoreJobStatus{}, err
	}
	return launchFreshRestoreAttempt(root, job, lease, input)
}

func launchFreshRestoreAttempt(root string, job freshRestoreJob, lease *os.File, input freshRestoreWorkerInput) (freshRestoreJobStatus, error) {
	done, err := launchFreshRestoreProcess(root, job.JobID, lease, input)
	if done == nil {
		job.Phase, job.Error = freshRestoreFailed, err.Error()
		return job.status(), errors.Join(err, writeFreshRestoreJob(root, job))
	}
	// The HTTP handler clears its input on return. Keep a private copy for
	// the lifetime of this worker so a supervised retry can use its credentials.
	input.Password = bytes.Clone(input.Password)
	input.S3Environment = maps.Clone(input.S3Environment)
	go func() {
		defer clear(input.Password)
		<-done
		resume := resumeFreshRestore
		if job.Request.Mode != "" {
			resume = resumeWorkspaceRestore
		}
		for {
			current, err := resume(root, job.JobID, input)
			if !errors.Is(err, errFreshRestoreBusy) || current.JobID != job.JobID || current.Attempt != job.Attempt || !current.pending() {
				return
			}
			// A status reader can reconcile the job while holding the lease.
			// Keep the credentials until that reader releases it.
			time.Sleep(30 * time.Millisecond)
		}
	}()
	return job.status(), err
}

func launchFreshRestoreProcess(root, id string, lease *os.File, input freshRestoreWorkerInput) (<-chan struct{}, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	defer writer.Close()
	done, err := startDetachedRestoreProcess(root, "_fresh-restore-worker", "fresh-restore:"+id, id, lease, reader)
	if err != nil {
		return nil, err
	}
	_ = reader.Close()
	return done, json.NewEncoder(writer).Encode(input)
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
	job, err := findFreshRestoreJob(root, args[0])
	if err != nil {
		return err
	}
	if job.Request.Mode == "" {
		record, err := readFirstRun(root)
		if err != nil {
			return err
		}
		if record.State != firstRunPending || record.JobID != job.JobID {
			return errors.New("first-run restore worker job identity did not match")
		}
	}
	if job.JobID != args[0] || job.Phase != freshRestoreChecking {
		return errors.New("restore worker job identity did not match")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	var input freshRestoreWorkerInput
	runErr := json.NewDecoder(io.LimitReader(os.Stdin, workspaceRequestLimit)).Decode(&input)
	defer func() { clear(input.Password) }()
	if runErr == nil {
		runErr = job.validateInput(input)
	}
	if runErr == nil {
		opts := job.Request.options(false)
		if len(input.Password) != 0 {
			opts.PasswordFromStdin = input.Password
		}
		opts.s3Environment = input.S3Environment
		opts.freshJobID = job.JobID
		opts.freshTargetWorkspaceID = job.TargetWorkspaceID
		opts.freshPreparedWorkspaceID = job.preparedWorkspaceID
		opts.freshAttempt = job.Attempt
		if replacement := job.Request.Replacement; replacement != nil && replacement.RollbackArchiveJobID != "" {
			_, runErr = (harborService{}).restoreReplacementArchive(ctx, replacement.RollbackArchiveJobID, job.JobID,
				replacement.TargetWorkspaceID, replacement.ExpectedStopSessionIDs, replacement.StopManagedMagpie, true, &job)
		} else {
			_, runErr = (harborService{}).RestoreWorkspace(ctx, opts)
		}
	}
	if runErr == nil && job.Request.Mode == restoreReplace {
		if cfg, ok, readErr := readBackupConfig(root); readErr == nil && ok {
			_ = syncBackupDaemonForConfig(cfg)
		}
	}
	if runErr != nil {
		if job.Request.Mode != "" {
			_, err = reconcileWorkspaceRestore(root, job.JobID, runErr)
			return err
		}
		_, _, err = recoverFreshRestore(root, runErr)
	}
	return err
}

func findFreshRestoreJob(root, id string) (freshRestoreJob, error) {
	var job freshRestoreJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		job, err = queryFreshRestoreJob(tx, id)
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
	if err != nil || !job.pending() {
		return job.status(), err
	}
	if job.Request.Mode != "" {
		status, err := resumeWorkspaceRestore(root, id, freshRestoreWorkerInput{})
		if errors.Is(err, errFreshRestoreBusy) {
			err = nil
		}
		return status, err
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
	return resumeFreshRestore(root, "", freshRestoreWorkerInput{})
}

func (h harborService) LatestRestoreStatus() (freshRestoreJobStatus, error) {
	root, err := bridgeHome()
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	job, err := latestWorkspaceRestore(root, "", false)
	if err != nil || !job.pending() {
		return job.status(), err
	}
	return h.FreshRestoreOperationStatus(job.JobID)
}

func resumeFreshRestore(root, id string, input freshRestoreWorkerInput) (freshRestoreJobStatus, error) {
	_, job, err := readFirstRunRestore(root)
	if err != nil || job.JobID == "" || id != "" && job.JobID != id {
		return freshRestoreJobStatus{}, err
	}
	if !job.pending() && id != "" {
		return job.status(), nil
	}
	lease, err := lockFreshRestoreWorker(root)
	if errors.Is(err, errFreshRestoreBusy) {
		_, job, err = readFirstRunRestore(root)
		if err == nil && id != "" {
			err = errFreshRestoreBusy
		}
		return job.status(), err
	}
	if err != nil {
		return freshRestoreJobStatus{}, err
	}
	defer lease.Close()
	_, job, err = recoverFreshRestore(root, nil)
	if err != nil || id != "" && job.JobID != id {
		return freshRestoreJobStatus{}, err
	}
	return restartFreshRestore(root, job, lease, input)
}

func resumeOrphanedFreshRestore(ctx context.Context, root string) {
	for ctx.Err() == nil {
		job, err := resumeFreshRestore(root, "", freshRestoreWorkerInput{})
		if err != nil || !job.running() {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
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
	if err := cleanRetiredRestoreStage(stage); err != nil {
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
	if job.recordWorkerExit(cause) {
		err = writeFreshRestoreJob(root, job)
	}
	return record, job, err
}

func (j *freshRestoreJob) recordWorkerExit(cause error) bool {
	if !j.running() {
		return false
	}
	switch {
	case cause != nil:
		j.Phase, j.Error = freshRestoreFailed, cause.Error()
	case j.Attempt > 0 && j.Attempt < maxFreshRestoreAttempts:
		j.Phase, j.Error = freshRestoreInterrupted, ""
	default:
		j.Phase, j.Error = freshRestoreFailed, "Restore stopped before committing. Preview the restore again to retry."
	}
	return true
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
		return discardUnswitchedRestoreStage(stage, tx.prev)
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
	if record.JobID != id || job.JobID != id || !job.matchesResult(result) {
		return errors.New("first-run restore receipt does not match the submitted job")
	}
	if record.State == firstRunRestored {
		return nil
	}
	if job.Phase != freshRestoreSwitching {
		return errors.New("first-run restore cannot publish a receipt before switching workspace state")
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
