package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const workspaceScheduleEndpoint = workspaceBackupEndpoint + "/schedule"

type workspaceSchedule struct {
	epoch, repository string
	startedAt, nextAt int64
	interval          int
	needsEnvironment  bool
}

func (s workspaceSchedule) matches(cfg backupConfig) bool {
	return s.epoch != "" && cfg.WriteAuthorized && cfg.Repository == s.repository && cfg.ScheduleMinutes == s.interval
}

func (s workspaceSchedule) period() time.Duration { return time.Duration(s.interval) * time.Minute }

func readWorkspaceSchedule(root string) (s workspaceSchedule, err error) {
	err = readWorkspaceState(root, func(tx *sql.Tx) error {
		version, err := workspaceStateVersion(tx)
		if err != nil {
			return err
		}
		if version < 6 {
			return sql.ErrNoRows
		}
		return tx.QueryRow(`SELECT epoch, repository, started_at, next_at, interval_minutes, needs_caller_environment
			FROM backup_schedule WHERE singleton = 1`).Scan(&s.epoch, &s.repository, &s.startedAt, &s.nextAt, &s.interval, &s.needsEnvironment)
	})
	return s, err
}

func enableWorkspaceSchedule(root string, environment map[string]string, now time.Time) (workspaceSchedule, error) {
	cfg, err := backupDaemonConfig(root)
	if err != nil {
		return workspaceSchedule{}, err
	}
	target, scoped, err := parseWorkspaceS3(cfg.Repository)
	if err != nil || !scoped {
		return workspaceSchedule{}, errors.New("workspace scheduling requires an isolated S3 repository")
	}
	registry, err := readRestoreRegistry(root)
	if err != nil {
		return workspaceSchedule{}, err
	}
	if target.instanceID != registry.WorkspaceID {
		return workspaceSchedule{}, errors.New("isolated S3 repository belongs to another workspace instance")
	}
	needs, err := workspaceBackupCredentialSource(root, cfg.Repository, environment)
	if err != nil {
		return workspaceSchedule{}, err
	}
	s, err := readWorkspaceSchedule(root)
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !os.IsNotExist(err) {
		return s, err
	}
	if s.matches(cfg) {
		s.needsEnvironment = needs
		err = writeWorkspaceState(root, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE backup_schedule SET needs_caller_environment = ? WHERE epoch = ?", needs, s.epoch)
			return err
		})
		return s, err
	}
	epoch, err := opaqueProfileID()
	if err != nil {
		return s, err
	}
	s = workspaceSchedule{epoch: epoch, repository: cfg.Repository, startedAt: now.UnixNano(), interval: cfg.ScheduleMinutes, needsEnvironment: needs}
	s.nextAt = now.Add(s.period()).UnixNano()
	err = writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO backup_schedule VALUES (1, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(singleton) DO UPDATE SET epoch = excluded.epoch, repository = excluded.repository,
			started_at = excluded.started_at, next_at = excluded.next_at, interval_minutes = excluded.interval_minutes,
			needs_caller_environment = excluded.needs_caller_environment`,
			s.epoch, s.repository, s.startedAt, s.nextAt, s.interval, s.needsEnvironment)
		return err
	})
	return s, err
}

func disableWorkspaceSchedule(root string) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM backup_schedule WHERE singleton = 1")
		return err
	})
}

// Advancing the clock and enqueuing its backup are one commit. A crash
// cannot leave an unrecorded due event or cause the same event to reappear.
func enqueueWorkspaceSchedule(root string, s workspaceSchedule, now time.Time) error {
	if s.epoch == "" || now.UnixNano() < s.nextAt {
		return nil
	}
	cfg, err := backupConfigRequired(root)
	if err != nil || !s.matches(cfg) {
		return err
	}
	busy, err := restoreFileLockHeld(backupLockPath(root))
	if err != nil {
		return err
	}
	id, err := opaqueProfileID()
	if err != nil {
		return err
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		var needs bool
		err := tx.QueryRow(`UPDATE backup_schedule SET next_at = ?
			WHERE singleton = 1 AND epoch = ? AND next_at = ?
			RETURNING needs_caller_environment`, now.Add(s.period()).UnixNano(), s.epoch, s.nextAt).Scan(&needs)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil || busy {
			return err
		}
		request, err := json.Marshal(storedWorkspaceBackupRequest{
			workspaceBackupRequest: workspaceBackupRequest{OperationID: id},
			NeedsCallerEnvironment: needs, ScheduleEpoch: s.epoch,
		})
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO backup_jobs (id, phase, repository, request)
			SELECT ?, 'queued', ?, ? WHERE NOT EXISTS (
				SELECT 1 FROM backup_jobs WHERE phase IN ('queued', 'running')
				AND json_extract(CAST(request AS TEXT), '$.schedule_epoch') = ?
			)`, id, s.repository, request, s.epoch)
		return err
	})
}

func watchWorkspaceSchedule(ctx context.Context, root string, changed <-chan struct{}, wake chan<- struct{}) {
	for ctx.Err() == nil {
		s, err := readWorkspaceSchedule(root)
		var delay time.Duration
		switch {
		case errors.Is(err, sql.ErrNoRows):
			select {
			case <-changed:
			case <-ctx.Done():
			}
			continue
		case err != nil:
			delay = time.Second
		default:
			delay = time.Until(time.Unix(0, s.nextAt))
			if delay <= 0 {
				if err := enqueueWorkspaceSchedule(root, s, time.Now()); err == nil {
					wakeWorkspaceBackups(wake)
				}
				delay = time.Second
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-changed:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}
}

func wakeWorkspaceBackups(wake chan<- struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}

type runningScheduledBackup struct {
	epoch  string
	cancel context.CancelFunc
	done   chan struct{}
}

func (q *workspaceBackupQueue) awaitingCredentials(job workspaceBackupJob) bool {
	return job.unfinished() && job.request.NeedsCallerEnvironment && q.environment[job.OperationID] == nil &&
		(job.request.ScheduleEpoch == "" || job.request.ScheduleEpoch != q.scheduleEpoch)
}

func (q *workspaceBackupQueue) run(ctx context.Context, root string, job workspaceBackupJob, env map[string]string) error {
	if job.request.ScheduleEpoch == "" {
		return runWorkspaceBackup(ctx, root, job, env)
	}
	work, cancel := context.WithCancel(ctx)
	active := &runningScheduledBackup{epoch: job.request.ScheduleEpoch, cancel: cancel, done: make(chan struct{})}
	q.mu.Lock()
	q.activeSchedule = active
	q.mu.Unlock()
	defer func() {
		cancel()
		q.mu.Lock()
		q.activeSchedule = nil
		close(active.done)
		q.mu.Unlock()
	}()
	return runWorkspaceBackup(work, root, job, env)
}

func skippedWorkspaceBackup(trigger, reason string) backupRunResult {
	return backupRunResult{Skipped: true, SkipReason: reason, Trigger: trigger}
}

func reconcileRevokedWorkspaceBackup(ctx context.Context, root string, job workspaceBackupJob, env map[string]string, trigger string) (backupRunResult, error) {
	result := skippedWorkspaceBackup(trigger, "backup_disabled")
	if job.candidate == nil {
		return result, nil
	}
	cfg, err := backupConfigRequired(root)
	if err != nil || cfg.Repository != job.Repository {
		return result, errors.New("cannot verify the backup publication after its repository changed")
	}
	r, err := newBackupResticWithCallerEnv(root, cfg, nil, env)
	if err != nil {
		return result, err
	}
	err = r.publishWorkspaceBackupCandidate(ctx, job.OperationID, *job.candidate, true)
	if err == nil {
		return *job.candidate, nil
	}
	if errors.Is(err, errWorkspaceS3ReceiptMissing) {
		if trigger == backupTriggerPreUpdate {
			return result, errBackupWriteNotAllowed
		}
		return result, nil
	}
	return result, err
}

type workspaceScheduleControl struct {
	Start       bool              `json:"start"`
	Environment map[string]string `json:"s3_environment"`
}

type workspaceScheduleResponse struct {
	Status backupDaemonStatus `json:"status"`
	Error  string             `json:"error,omitempty"`
}

func (q *workspaceBackupQueue) registerSchedule(mux *http.ServeMux, root string, changed, wake chan<- struct{}) {
	reply := func(w http.ResponseWriter, err error) {
		var result workspaceScheduleResponse
		if err == nil {
			q.mu.Lock()
			result.Status, err = q.scheduleStatus(root)
			q.mu.Unlock()
		}
		if err != nil {
			result.Error = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	}
	mux.HandleFunc("GET "+workspaceScheduleEndpoint, func(w http.ResponseWriter, _ *http.Request) { reply(w, nil) })
	mux.HandleFunc("POST "+workspaceScheduleEndpoint, func(w http.ResponseWriter, r *http.Request) {
		var request workspaceScheduleControl
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, workspaceRequestLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&request); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF || !validWorkspaceS3Environment(request.Environment) {
			reply(w, errors.New("invalid workspace schedule request"))
			return
		}
		done, err := q.controlSchedule(root, request)
		if err == nil {
			wakeWorkspaceBackups(changed)
			wakeWorkspaceBackups(wake)
		}
		if done != nil {
			select {
			case <-done:
			case <-r.Context().Done():
				err = r.Context().Err()
			}
		}
		reply(w, err)
	})
}

func (q *workspaceBackupQueue) controlSchedule(root string, request workspaceScheduleControl) (<-chan struct{}, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var epoch string
	if request.Start {
		s, err := enableWorkspaceSchedule(root, request.Environment, time.Now())
		if err != nil {
			return nil, err
		}
		epoch = s.epoch
	} else if err := disableWorkspaceSchedule(root); err != nil {
		return nil, err
	}
	q.scheduleEpoch, q.scheduleEnvironment = epoch, request.Environment
	if active := q.activeSchedule; active != nil && active.epoch != epoch {
		active.cancel()
		return active.done, nil
	}
	return nil, nil
}

func (q *workspaceBackupQueue) scheduleStatus(root string) (backupDaemonStatus, error) {
	var status backupDaemonStatus
	s, err := readWorkspaceSchedule(root)
	if errors.Is(err, sql.ErrNoRows) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	cfg, err := backupConfigRequired(root)
	if errors.Is(err, errBackupNotConfigured) || err == nil && !s.matches(cfg) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	target, scoped, err := parseWorkspaceS3(s.repository)
	if err != nil || !scoped {
		return status, errors.New("invalid stored workspace schedule repository")
	}
	started := time.Unix(0, s.startedAt).UTC()
	return backupDaemonStatus{Running: true, PID: os.Getpid(), StartedAt: &started,
		WorkspaceID: target.instanceID, IntervalMinutes: s.interval,
		AwaitingCredentials: s.needsEnvironment && s.epoch != q.scheduleEpoch}, nil
}

func callWorkspaceSchedule(root string, request *workspaceScheduleControl) (backupDaemonStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	socket, err := workspaceServiceSocket(root)
	var payload any
	if err == nil && request != nil {
		payload = request
		if request.Start {
			socket, err = connectWorkspaceService(ctx, root)
		}
	}
	if err != nil {
		return backupDaemonStatus{}, err
	}
	for {
		var response workspaceScheduleResponse
		err := callWorkspaceEndpoint(ctx, socket, workspaceScheduleEndpoint, "", payload, &response)
		if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) || request != nil && request.Start {
			if err == nil && response.Error != "" {
				err = errors.New(response.Error)
			}
			return response.Status, err
		}
		if request == nil {
			return backupDaemonStatus{}, nil
		}
		// With no listener, claim the service lease before disabling
		// directly. A process starting or exiting can still own the lease.
		lock, err := lockDetachedRestoreWorker(filepath.Join(filepath.Dir(workspaceStatePath(root)), "workspace-service.lock"))
		if err == nil {
			defer lock.Close()
			return backupDaemonStatus{}, disableWorkspaceSchedule(root)
		}
		if !errors.Is(err, errBackupBusy) {
			return backupDaemonStatus{}, fmt.Errorf("stop workspace backup schedule: %w", err)
		}
		select {
		case <-ctx.Done():
			return backupDaemonStatus{}, fmt.Errorf("stop workspace backup schedule: %w", ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func stopWorkspaceBackupSchedule(root string) error {
	_, err := readWorkspaceSchedule(root)
	if errors.Is(err, sql.ErrNoRows) || os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = callWorkspaceSchedule(root, &workspaceScheduleControl{})
	return err
}
