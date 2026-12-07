package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const workspaceBackupEndpoint = "/v1/backup"
const workspaceActiveBackupEndpoint = workspaceBackupEndpoint + "/active"

type workspaceBackupRequest struct {
	OperationID    string              `json:"operation_id"`
	Trigger        string              `json:"trigger,omitempty"`
	Repository     string              `json:"repository,omitempty"`
	StopDeadlineMS int64               `json:"stop_deadline_ms,omitempty"`
	Tags           []string            `json:"tags,omitempty"`
	AllowNewWriter bool                `json:"allow_new_writer,omitempty"`
	Prune          bool                `json:"prune,omitempty"`
	WriterReview   *backupWriterReview `json:"writer_review,omitempty"`
}

var workspaceS3EnvironmentKeys = [...]string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_DEFAULT_REGION", "AWS_SESSION_TOKEN", "AWS_REGION"}

func readWorkspaceS3Environment() map[string]string {
	env := make(map[string]string)
	for _, key := range workspaceS3EnvironmentKeys {
		if value, present := os.LookupEnv(key); present {
			env[key] = value
		}
	}
	return env
}

func validWorkspaceS3Environment(env map[string]string) bool {
	for key, value := range env {
		if !slices.Contains(workspaceS3EnvironmentKeys[:], key) || strings.ContainsAny(value, "\r\n\x00") {
			return false
		}
	}
	return true
}

func workspaceS3EnvironmentRequired(key string) bool {
	return key == "AWS_ACCESS_KEY_ID" || key == "AWS_SECRET_ACCESS_KEY" || key == "AWS_DEFAULT_REGION"
}

type workspaceBackupSubmission struct {
	workspaceBackupRequest
	Environment map[string]string `json:"s3_environment"`
}

type storedWorkspaceBackupRequest struct {
	workspaceBackupRequest
	NeedsCallerEnvironment bool   `json:"needs_caller_environment,omitempty"`
	ScheduleEpoch          string `json:"schedule_epoch,omitempty"`
}

type storedWorkspaceBackupResult struct {
	backupRunResult
	WriterReview *backupWriterReview `json:"writer_review,omitempty"`
}

type workspaceBackupJob struct {
	OperationID         string              `json:"operation_id"`
	Phase               string              `json:"phase"`
	Repository          string              `json:"repository"`
	Result              *backupRunResult    `json:"result,omitempty"`
	Error               string              `json:"error,omitempty"`
	WriterReview        *backupWriterReview `json:"writer_review,omitempty"`
	AwaitingCredentials bool                `json:"awaiting_credentials,omitempty"`
	request             storedWorkspaceBackupRequest
	candidate           *backupRunResult
}

func (job workspaceBackupJob) unfinished() bool {
	return job.Phase == "queued" || job.Phase == "running"
}

const workspaceBackupJobColumns = "id, phase, repository, request, result, error"

func scanWorkspaceBackupJob(row *sql.Row) (workspaceBackupJob, error) {
	var job workspaceBackupJob
	var request, result []byte
	err := row.Scan(&job.OperationID, &job.Phase, &job.Repository, &request, &result, &job.Error)
	if err != nil {
		return job, err
	}
	if err := json.Unmarshal(request, &job.request); err != nil || job.request.OperationID != job.OperationID {
		return workspaceBackupJob{}, errors.New("invalid stored backup request")
	}
	if len(result) != 0 {
		var saved storedWorkspaceBackupResult
		if err := json.Unmarshal(result, &saved); err != nil {
			return workspaceBackupJob{}, errors.New("invalid stored backup result")
		}
		if job.Phase == "running" {
			job.candidate = &saved.backupRunResult
		} else {
			job.Result = &saved.backupRunResult
			job.WriterReview = saved.WriterReview
		}
	}
	return job, nil
}

func readWorkspaceBackupJob(root, id string) (workspaceBackupJob, error) {
	var job workspaceBackupJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		if id == "" {
			job, err = scanWorkspaceBackupJob(tx.QueryRow("SELECT " + workspaceBackupJobColumns + " FROM backup_jobs ORDER BY rowid DESC LIMIT 1"))
		} else {
			job, err = scanWorkspaceBackupJob(tx.QueryRow("SELECT "+workspaceBackupJobColumns+" FROM backup_jobs WHERE id = ?", id))
		}
		return err
	})
	return job, err
}

func readActiveWorkspaceBackupJob(root, repository string) (workspaceBackupJob, error) {
	var job workspaceBackupJob
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		job, err = scanWorkspaceBackupJob(tx.QueryRow("SELECT "+workspaceBackupJobColumns+
			" FROM backup_jobs WHERE repository = ? AND phase IN ('queued', 'running') ORDER BY phase = 'running' DESC, rowid LIMIT 1", repository))
		return err
	})
	return job, err
}

// The caller holds q.mu until any transient credentials are attached.
func (q *workspaceBackupQueue) submit(root string, submission workspaceBackupSubmission) (workspaceBackupJob, error) {
	request := submission.workspaceBackupRequest
	if !validID(request.OperationID) {
		return workspaceBackupJob{}, errors.New("workspace backup requires a valid operation ID")
	}
	if request.WriterReview != nil && !request.AllowNewWriter {
		return workspaceBackupJob{}, errors.New("writer review requires authorization to take over backup writes")
	}
	if err := validateLifecycleBackupRequest(request); err != nil {
		return workspaceBackupJob{}, err
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return workspaceBackupJob{}, err
	}
	checkRequest := func(job workspaceBackupJob) (workspaceBackupJob, error) {
		previous, err := json.Marshal(job.request.workspaceBackupRequest)
		if err != nil || !bytes.Equal(encoded, previous) {
			return workspaceBackupJob{}, errors.New("backup operation ID is already bound to another request")
		}
		return job, nil
	}
	job, err := readWorkspaceBackupJob(root, request.OperationID)
	if err == nil {
		if job, err = checkRequest(job); err == nil && job.unfinished() {
			_, err = workspaceBackupCredentialSource(root, job.Repository, submission.Environment)
		}
		return job, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return workspaceBackupJob{}, err
	}
	cfg, err := backupConfigRequired(root)
	if err != nil {
		return workspaceBackupJob{}, err
	}
	if _, scoped, err := parseWorkspaceS3(cfg.Repository); err != nil {
		return workspaceBackupJob{}, err
	} else if !scoped {
		return workspaceBackupJob{}, errors.New("workspace backup jobs require an isolated S3 repository")
	}
	if request.Repository != "" && cfg.Repository != request.Repository {
		return workspaceBackupJob{}, errors.New("backup repository changed before submitting the lifecycle operation")
	}
	callerCredentials, err := workspaceBackupCredentialSource(root, cfg.Repository, submission.Environment)
	if err != nil {
		return workspaceBackupJob{}, err
	}
	stored, err := json.Marshal(storedWorkspaceBackupRequest{
		workspaceBackupRequest: request, NeedsCallerEnvironment: callerCredentials,
	})
	if err != nil {
		return workspaceBackupJob{}, err
	}
	var busy bool
	if request.Trigger == backupTriggerStop {
		busy, err = restoreFileLockHeld(backupLockPath(root))
		if err != nil {
			return workspaceBackupJob{}, err
		}
	}
	err = writeWorkspaceState(root, func(tx *sql.Tx) error {
		phase := "queued"
		var result any
		if request.Trigger == backupTriggerStop {
			reason, err := q.stopAdmission(tx, request, busy, time.Now())
			if err != nil {
				return err
			}
			if reason != "" {
				phase = "completed"
				result, err = json.Marshal(skippedWorkspaceBackup(backupTriggerStop, reason))
				if err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec("INSERT INTO backup_jobs (id, phase, repository, request, result) VALUES (?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING", request.OperationID, phase, cfg.Repository, stored, result); err != nil {
			return err
		}
		job, err = scanWorkspaceBackupJob(tx.QueryRow("SELECT "+workspaceBackupJobColumns+" FROM backup_jobs WHERE id = ?", request.OperationID))
		return err
	})
	if err != nil {
		return workspaceBackupJob{}, err
	}
	return checkRequest(job)
}

func workspaceBackupCredentialSource(root, repository string, caller map[string]string) (bool, error) {
	if caller == nil {
		return false, errors.New("workspace backup submission requires the caller's S3 environment")
	}
	file, _, err := readBackupBackendEnv(root, repository)
	if err != nil {
		return false, err
	}
	needsCaller := false
	for _, key := range workspaceS3EnvironmentKeys {
		if value, present := file[key]; present {
			if workspaceS3EnvironmentRequired(key) && value == "" {
				return false, errors.New("isolated S3 requires a non-empty " + key + " in backend.env")
			}
			continue
		}
		if workspaceS3EnvironmentRequired(key) && caller[key] == "" {
			return false, errors.New("isolated S3 requires " + key)
		}
		needsCaller = needsCaller || caller[key] != ""
	}
	return needsCaller, nil
}

// Keep caller credentials in the service process only. Jobs that need them
// can rejoin with the same operation ID after a service restart.
type workspaceBackupQueue struct {
	mu                  sync.Mutex
	environment         map[string]map[string]string
	scheduleEpoch       string
	scheduleEnvironment map[string]string
	activeSchedule      *runningScheduledBackup
}

func (q *workspaceBackupQueue) next(root string) (workspaceBackupJob, map[string]string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var job workspaceBackupJob
	err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		job, err = q.readyJob(tx, time.Now())
		if err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE backup_jobs SET phase = 'running' WHERE id = ?", job.OperationID)
		return err
	})
	env, ok := q.environment[job.OperationID]
	if !ok {
		env = q.scheduleEnvironment
		if job.request.ScheduleEpoch == "" || job.request.ScheduleEpoch != q.scheduleEpoch || env == nil {
			env = map[string]string{}
		} else {
			// Keep this attempt's credentials for recovery if the schedule is
			// stopped while the outcome of publication is still unknown.
			q.environment[job.OperationID] = env
		}
	}
	return job, env, err
}

func (q *workspaceBackupQueue) readyJob(tx *sql.Tx, now time.Time) (workspaceBackupJob, error) {
	ids := make([]string, 0, len(q.environment))
	for id := range q.environment {
		ids = append(ids, id)
	}
	ready, err := json.Marshal(ids)
	if err != nil {
		return workspaceBackupJob{}, err
	}
	return scanWorkspaceBackupJob(tx.QueryRow("SELECT "+workspaceBackupJobColumns+`
		FROM backup_jobs WHERE phase IN ('queued', 'running')
		AND (json_extract(CAST(request AS TEXT), '$.needs_caller_environment') IS NOT TRUE OR id IN (SELECT value FROM json_each(?))
		OR json_extract(CAST(request AS TEXT), '$.schedule_epoch') = ?
		OR (result IS NULL AND json_extract(CAST(request AS TEXT), '$.schedule_epoch') IS NOT NULL
			AND json_extract(CAST(request AS TEXT), '$.schedule_epoch') NOT IN (SELECT epoch FROM backup_schedule))
		OR (result IS NULL AND json_extract(CAST(request AS TEXT), '$.stop_deadline_ms') <= ?))
		ORDER BY rowid LIMIT 1`, string(ready), q.scheduleEpoch, now.UnixMilli()))
}

func saveWorkspaceBackupCandidate(root, operation string, candidate backupRunResult) error {
	data, err := json.Marshal(candidate)
	if err != nil {
		return err
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		// This transaction grants publication of the verified upload. A stop
		// either wins here or lets the specific granted upload reconcile.
		updated, err := tx.Exec(`UPDATE backup_jobs SET result = ? WHERE id = ? AND phase = 'running' AND result IS NULL
			AND (json_extract(CAST(request AS TEXT), '$.schedule_epoch') IS NULL OR EXISTS (
				SELECT 1 FROM backup_schedule WHERE epoch = json_extract(CAST(backup_jobs.request AS TEXT), '$.schedule_epoch')
				AND repository = backup_jobs.repository
			)) AND (json_extract(CAST(request AS TEXT), '$.stop_deadline_ms') IS NULL
				OR json_extract(CAST(request AS TEXT), '$.stop_deadline_ms') > ?)`, data, operation, time.Now().UnixMilli())
		if err != nil {
			return err
		}
		count, err := updated.RowsAffected()
		if err == nil && count != 1 {
			return errors.New("backup operation could not record its upload")
		}
		return err
	})
}

func runWorkspaceBackup(ctx context.Context, root string, job workspaceBackupJob, environment map[string]string) error {
	scheduled := job.request.ScheduleEpoch != ""
	trigger := job.request.Trigger
	if scheduled {
		trigger = backupTriggerSchedule
	}
	nonBlocking := job.candidate == nil && (scheduled || trigger == backupTriggerStop)
	if trigger == backupTriggerStop && job.candidate == nil {
		deadline := time.UnixMilli(job.request.StopDeadlineMS)
		if !time.Now().Before(deadline) {
			return finishWorkspaceBackupJob(root, job, skippedWorkspaceBackup(trigger, "deadline_exceeded"), nil)
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	unlock, err := lockBackupContext(ctx, root, nonBlocking)
	if nonBlocking && errors.Is(err, errBackupBusy) {
		return finishWorkspaceBackupJob(root, job, skippedWorkspaceBackup(trigger, "busy"), nil)
	}
	if err != nil {
		return err
	}
	defer unlock()
	opts := backupRunOptions{
		Trigger: trigger, ExtraTags: job.request.Tags, AllowNewWriter: job.request.AllowNewWriter,
		writerReview: job.request.WriterReview, s3Environment: environment,
		Prune: job.request.Prune, operationID: job.OperationID, operationRepo: job.Repository, operationCandidate: job.candidate,
	}
	if scheduled {
		current, err := readWorkspaceSchedule(root)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		cfg, cfgErr := backupConfigRequired(root)
		if job.candidate == nil && (current.epoch != job.request.ScheduleEpoch || cfgErr != nil || !current.matches(cfg)) {
			return finishWorkspaceBackupJob(root, job, skippedWorkspaceBackup(trigger, "schedule_stopped"), nil)
		}
		if job.candidate != nil && (cfgErr != nil || cfg.Repository != job.Repository || !cfg.WriteAuthorized) {
			result, runErr := reconcileRevokedWorkspaceBackup(ctx, root, job, environment, trigger)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return finishWorkspaceBackupJob(root, job, result, runErr)
		}
	} else if trigger != "" {
		cfg, err := backupConfigRequired(root)
		if err == nil && cfg.Repository != job.Repository {
			err = errors.New("backup repository changed before running the lifecycle operation")
		}
		if err != nil {
			return finishWorkspaceBackupJob(root, job, backupRunResult{Trigger: trigger}, err)
		}
		if job.candidate == nil && !lifecycleBackupEnabled(cfg, trigger) {
			var policyErr error
			if trigger == backupTriggerPreUpdate {
				policyErr = errors.New("pre-update backup policy or write authorization changed")
			}
			return finishWorkspaceBackupJob(root, job, skippedWorkspaceBackup(trigger, "backup_disabled"), policyErr)
		}
		if job.candidate != nil && !cfg.WriteAuthorized {
			result, runErr := reconcileRevokedWorkspaceBackup(ctx, root, job, environment, trigger)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return finishWorkspaceBackupJob(root, job, result, runErr)
		}
	}
	result, runErr := backupRunLocked(ctx, root, opts)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if runErr != nil && trigger == backupTriggerStop && job.candidate == nil && time.Now().UnixMilli() >= job.request.StopDeadlineMS {
		return context.DeadlineExceeded
	}
	return finishWorkspaceBackupJob(root, job, result, runErr)
}

func finishWorkspaceBackupJob(root string, job workspaceBackupJob, result backupRunResult, runErr error) error {
	if errors.Is(runErr, errWorkspaceS3PublicationUnconfirmed) {
		// Keep the verified upload while its publication outcome is unknown.
		// Another attempt reconciles the same conditional S3 object.
		err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE backup_jobs SET error = ? WHERE id = ? AND phase = 'running'", runErr.Error(), job.OperationID)
			return err
		})
		return errors.Join(runErr, err)
	}
	phase, detail := "completed", ""
	if runErr != nil {
		phase, detail = "failed", runErr.Error()
	}
	outcome := storedWorkspaceBackupResult{backupRunResult: result}
	var review *backupWriterReviewRequired
	if errors.As(runErr, &review) {
		outcome.WriterReview = &review.review
	}
	data, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE backup_jobs SET phase = ?, result = ?, error = ? WHERE id = ? AND phase = 'running'", phase, data, detail, job.OperationID)
		return err
	})
}

func (q *workspaceBackupQueue) drain(ctx context.Context, root string, wake <-chan struct{}) {
	for ctx.Err() == nil {
		job, env, err := q.next(root)
		if err == nil {
			err = q.run(ctx, root, job, env)
			if err == nil {
				q.mu.Lock()
				delete(q.environment, job.OperationID)
				q.mu.Unlock()
				continue
			}
		}
		var retry <-chan time.Time
		if errors.Is(err, errWorkspaceS3PublicationUnconfirmed) {
			retry = time.After(10 * time.Second)
		} else if !errors.Is(err, sql.ErrNoRows) {
			retry = time.After(time.Second)
		} else {
			retry = workspaceStopDeadlineWake(root)
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-retry:
		}
	}
}

type workspaceBackupResponse struct {
	Job     workspaceBackupJob      `json:"job"`
	Request *workspaceBackupRequest `json:"request,omitempty"`
	Error   string                  `json:"error,omitempty"`
}

func (q *workspaceBackupQueue) register(mux *http.ServeMux, root string, wake chan<- struct{}) {
	reply := func(w http.ResponseWriter, job workspaceBackupJob, err error) {
		response := workspaceBackupResponse{Job: job}
		if job.OperationID != "" {
			response.Request = &job.request.workspaceBackupRequest
		}
		if err != nil {
			response.Error = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}
	mux.HandleFunc("GET "+workspaceBackupEndpoint, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("operation")
		if id != "" && !validID(id) {
			reply(w, workspaceBackupJob{}, errors.New("invalid backup operation ID"))
			return
		}
		q.mu.Lock()
		job, err := readWorkspaceBackupJob(root, id)
		job.AwaitingCredentials = q.awaitingCredentials(job)
		q.mu.Unlock()
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) {
			err = errors.New("backup operation was not found")
		}
		reply(w, job, err)
	})
	mux.HandleFunc("GET "+workspaceActiveBackupEndpoint, func(w http.ResponseWriter, r *http.Request) {
		cfg, configured, err := readBackupConfig(root)
		if err != nil || !configured {
			reply(w, workspaceBackupJob{}, err)
			return
		}
		q.mu.Lock()
		job, err := readActiveWorkspaceBackupJob(root, cfg.Repository)
		job.AwaitingCredentials = q.awaitingCredentials(job)
		q.mu.Unlock()
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		reply(w, job, err)
	})
	mux.HandleFunc("POST "+workspaceBackupEndpoint, func(w http.ResponseWriter, r *http.Request) {
		var request workspaceBackupSubmission
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, workspaceRequestLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&request); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			reply(w, workspaceBackupJob{}, errors.New("invalid workspace backup request"))
			return
		}
		if !validWorkspaceS3Environment(request.Environment) {
			reply(w, workspaceBackupJob{}, errors.New("invalid workspace backup S3 environment"))
			return
		}
		q.mu.Lock()
		job, err := q.submit(root, request)
		if err == nil && job.unfinished() {
			q.environment[job.OperationID] = request.Environment
		}
		q.mu.Unlock()
		if err == nil {
			wakeWorkspaceBackups(wake)
		}
		reply(w, job, err)
	})
}

func requestWorkspaceBackup(ctx context.Context, operation string, submitted *workspaceBackupRequest) (workspaceBackupJob, error) {
	return callWorkspaceBackup(ctx, workspaceBackupEndpoint, operation, submitted)
}

func callWorkspaceBackup(ctx context.Context, endpoint, operation string, submitted *workspaceBackupRequest) (workspaceBackupJob, error) {
	root, err := bridgeHome()
	if err != nil {
		return workspaceBackupJob{}, err
	}
	connect, cancelConnect := context.WithTimeout(ctx, 5*time.Second)
	defer cancelConnect()
	socket, err := connectWorkspaceService(connect, root)
	if err != nil {
		return workspaceBackupJob{}, err
	}
	var payload any
	if submitted != nil {
		payload = workspaceBackupSubmission{workspaceBackupRequest: *submitted, Environment: readWorkspaceS3Environment()}
	}
	request, cancelRequest := context.WithTimeout(ctx, 15*time.Second)
	defer cancelRequest()
	var result workspaceBackupResponse
	if err := callWorkspaceEndpoint(request, socket, endpoint, operation, payload, &result); err != nil {
		return workspaceBackupJob{}, err
	}
	if result.Error != "" {
		return result.Job, errors.New(result.Error)
	}
	if result.Request != nil && result.Request.OperationID == result.Job.OperationID {
		result.Job.request.workspaceBackupRequest = *result.Request
	}
	return result.Job, nil
}

func waitWorkspaceBackup(ctx context.Context, job workspaceBackupJob) (workspaceBackupJob, error) {
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for job.unfinished() {
		select {
		case <-ctx.Done():
			return job, ctx.Err()
		case <-ticker.C:
		}
		updated, err := requestWorkspaceBackup(ctx, job.OperationID, nil)
		if err == nil && updated.AwaitingCredentials {
			updated, err = requestWorkspaceBackup(ctx, "", &updated.request.workspaceBackupRequest)
		}
		if errors.Is(err, errWorkspaceDelivery) && ctx.Err() == nil {
			continue
		}
		if err != nil {
			return job, err
		}
		job = updated
	}
	if job.WriterReview != nil {
		return job, &backupWriterReviewRequired{review: *job.WriterReview}
	}
	if job.Error == errBackupWriteNotAllowed.Error() {
		return job, errBackupWriteNotAllowed
	}
	if job.Error != "" {
		return job, errors.New(job.Error)
	}
	return job, nil
}

func runManualWorkspaceBackup(ctx context.Context, opts backupRunOptions, operation string, detach bool) (backupRunResult, workspaceBackupJob, error) {
	if operation == "" && !detach {
		root, err := bridgeHome()
		if err != nil {
			return backupRunResult{}, workspaceBackupJob{}, err
		}
		unlock, err := lockBackupContext(ctx, root, false)
		if err != nil {
			return backupRunResult{}, workspaceBackupJob{}, err
		}
		cfg, cfgErr := backupConfigRequired(root)
		_, scoped, scopeErr := parseWorkspaceS3(cfg.Repository)
		if cfgErr == nil && scopeErr == nil && !scoped {
			result, runErr := backupRunLocked(ctx, root, opts)
			unlock()
			return result, workspaceBackupJob{}, runErr
		}
		unlock()
		if err := errors.Join(cfgErr, scopeErr); err != nil {
			return backupRunResult{}, workspaceBackupJob{}, err
		}
		operation, err = opaqueProfileID()
		if err != nil {
			return backupRunResult{}, workspaceBackupJob{}, err
		}
	}
	if !validID(operation) {
		return backupRunResult{}, workspaceBackupJob{}, errors.New("durable backup requires --operation-id with 32 lowercase hexadecimal characters")
	}
	request := workspaceBackupRequest{
		OperationID: operation, Tags: opts.ExtraTags, Prune: opts.Prune,
		AllowNewWriter: opts.AllowNewWriter, WriterReview: opts.writerReview,
	}
	return runSubmittedWorkspaceBackup(ctx, request, detach)
}

func runSubmittedWorkspaceBackup(ctx context.Context, request workspaceBackupRequest, detach bool) (backupRunResult, workspaceBackupJob, error) {
	job, err := requestWorkspaceBackup(ctx, "", &request)
	if errors.Is(err, errWorkspaceDelivery) && ctx.Err() == nil {
		job, err = requestWorkspaceBackup(ctx, "", &request)
	}
	if err != nil || detach {
		return backupRunResult{}, job, err
	}
	job, err = waitWorkspaceBackup(ctx, job)
	if job.Result != nil {
		return *job.Result, job, err
	}
	if err == nil {
		err = errors.New("workspace backup finished without a result")
	}
	return backupRunResult{}, job, err
}

func (r backupRestic) publishWorkspaceBackupCandidate(ctx context.Context, operation string, candidate backupRunResult, verifyOnly bool) error {
	manifest := candidate.Manifest
	if r.s3Receipts == nil || manifest == nil || manifest.BackupOperationID != operation || !validRestoreSnapshotID(candidate.SnapshotID) ||
		manifest.LogicalWorkspaceID != r.s3Receipts.target.logicalID || manifest.SourceWorkspaceID != r.s3Receipts.target.instanceID {
		return errors.New("recorded checkpoint does not match the backup operation")
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	receipt := r.s3Receipts.receipt(candidate.SnapshotID, *manifest, data)
	if err := r.s3Receipts.verify(ctx, receipt); err == nil {
		return nil
	} else if verifyOnly || !errors.Is(err, errWorkspaceS3ReceiptMissing) {
		return err
	}
	path, err := r.snapshotContents(ctx, candidate.SnapshotID, manifest)
	if err != nil {
		return err
	}
	stored, err := r.dumpManifest(ctx, candidate.SnapshotID, path, manifest.SourceWorkspaceID)
	if err != nil {
		return err
	}
	if _, err := verifiedBackupManifestJSON(*manifest, stored); err != nil {
		return err
	}
	return r.s3Receipts.publish(ctx, receipt)
}
