package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestWorkspaceBackupQueueCredentialPolicy(t *testing.T) {
	_, root, _ := backupTestWorkspaceSetup(t)
	repository := "s3:https://localhost/fixture/checkpoints"
	operation, generation, other := "0123456789abcdef0123456789abcdef", backupTestWorkspace, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const (
		needsCredentials = 1 << iota
		callerConnected
		hasUpload
		scheduleEnabled
		schedulerConnected
	)
	for _, scheduled := range []bool{false, true} {
		for flags := range 1 << 5 {
			t.Run(fmt.Sprintf("scheduled=%v/flags=%05b", scheduled, flags), func(t *testing.T) {
				needs := flags&needsCredentials != 0
				callerReady := flags&callerConnected != 0
				hasCandidate := flags&hasUpload != 0
				enabled := flags&scheduleEnabled != 0
				schedulerReady := flags&schedulerConnected != 0

				req := storedWorkspaceBackupRequest{
					workspaceBackupRequest: workspaceBackupRequest{OperationID: operation},
					NeedsCallerEnvironment: needs,
				}
				if scheduled {
					req.ScheduleEpoch = generation
				}
				request, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				active := ""
				if enabled {
					active = generation
				} else if schedulerReady {
					active = other
				}
				var candidate any
				if hasCandidate {
					candidate = []byte(`{"snapshot_id":"fixture"}`)
				}
				err = writeWorkspaceState(root, func(tx *sql.Tx) error {
					if _, err := tx.Exec("DELETE FROM backup_jobs; DELETE FROM backup_schedule"); err != nil {
						return err
					}
					if active != "" {
						if _, err := tx.Exec("INSERT INTO backup_schedule VALUES (1, ?, ?, 10, 20, 5, 1)", active, repository); err != nil {
							return err
						}
					}
					_, err := tx.Exec("INSERT INTO backup_jobs (id, phase, repository, request, result) VALUES (?, 'running', ?, ?, ?)",
						operation, repository, request, candidate)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				queue := workspaceBackupQueue{environment: make(map[string]map[string]string)}
				if callerReady {
					queue.environment[operation] = map[string]string{"AWS_ACCESS_KEY_ID": "caller"}
				}
				if schedulerReady {
					queue.scheduleEpoch = active
					queue.scheduleEnvironment = map[string]string{"AWS_ACCESS_KEY_ID": "scheduler"}
				}
				selected, env, err := queue.next(root)
				ownsSchedule := scheduled && enabled && schedulerReady
				// A stopped job can be skipped without credentials only
				// when there is no previously granted publication to reconcile.
				wantReady := !needs || callerReady || ownsSchedule || scheduled && !enabled && !hasCandidate
				if !wantReady {
					if !errors.Is(err, sql.ErrNoRows) {
						t.Fatalf("a job ran with missing credentials: %+v / %v", selected, err)
					}
					return
				}
				if err != nil || selected.OperationID != operation {
					t.Fatalf("a ready job did not run: %+v / %v", selected, err)
				}
				var credential string
				switch {
				case callerReady:
					credential = "caller"
				case ownsSchedule:
					credential = "scheduler"
				}
				if env["AWS_ACCESS_KEY_ID"] != credential {
					t.Fatalf("job used credentials from the wrong source: got %q, want %q", env["AWS_ACCESS_KEY_ID"], credential)
				}
			})
		}
	}
}

func TestWorkspaceScheduleOwnsOneDueOperation(t *testing.T) {
	_, root, cfg := backupTestWorkspaceSetup(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	var err error
	cfg.Repository, err = scopedS3Repository("s3:https://localhost/fixture/checkpoints", backupTestWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ScheduleMinutes = 5
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	credentials := map[string]string{"AWS_DEFAULT_REGION": "us-east-1", "AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "test"}
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	s, err := enableWorkspaceSchedule(root, credentials, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueWorkspaceSchedule(root, s, now); err != nil {
		t.Fatal(err)
	}
	if _, err := readWorkspaceBackupJob(root, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("schedule enqueued before its due time: %v", err)
	}
	due := now.Add(s.period())
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			if err := enqueueWorkspaceSchedule(root, s, due); err != nil {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	if err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRow("SELECT count(*) FROM backup_jobs").Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Errorf("one due event created %d jobs", count)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	after, err := enableWorkspaceSchedule(root, credentials, due)
	if err != nil || after.epoch != s.epoch || after.nextAt != due.Add(s.period()).UnixNano() {
		t.Fatalf("refreshing credentials changed the schedule cursor: %+v / %v", after, err)
	}

	queue := &workspaceBackupQueue{environment: make(map[string]map[string]string)}
	if _, _, err := queue.next(root); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("restarted service ran a schedule with no caller credentials: %v", err)
	}
	queue.scheduleEpoch, queue.scheduleEnvironment = s.epoch, credentials
	old, env, err := queue.next(root)
	if err != nil || old.request.ScheduleEpoch != s.epoch || env["AWS_ACCESS_KEY_ID"] != credentials["AWS_ACCESS_KEY_ID"] {
		t.Fatalf("ready scheduled operation: %+v / %v", old, err)
	}
	// Stop must persist even when there is no service process to notify.
	if err := stopBackupDaemon(root); err != nil {
		t.Fatal(err)
	}
	if current, err := backupConfigRequired(root); err != nil || current.ScheduleMinutes != cfg.ScheduleMinutes {
		t.Fatalf("stopping changed the configured interval: %+v / %v", current, err)
	}
	if err := saveWorkspaceBackupCandidate(root, old.OperationID, backupRunResult{}); err == nil {
		t.Fatal("a stopped schedule granted a new publication")
	}
	queue = &workspaceBackupQueue{environment: make(map[string]map[string]string)}
	resumed, env, err := queue.next(root)
	if err != nil || resumed.OperationID != old.OperationID || len(env) != 0 {
		t.Fatalf("restarted service could not skip obsolete work without credentials: %+v / %v", resumed, err)
	}
	if err := runWorkspaceBackup(t.Context(), root, resumed, env); err != nil {
		t.Fatal(err)
	}
	cancelled, err := readWorkspaceBackupJob(root, old.OperationID)
	if err != nil || cancelled.Result == nil || !cancelled.Result.Skipped || cancelled.Result.SkipReason != "schedule_stopped" {
		t.Fatalf("obsolete schedule job did not finish as skipped: %+v / %v", cancelled, err)
	}

	restarted, err := enableWorkspaceSchedule(root, credentials, due)
	if err != nil || restarted.epoch == s.epoch {
		t.Fatalf("explicit restart reused the old generation: %+v / %v", restarted, err)
	}
	if err := enqueueWorkspaceSchedule(root, s, due.Add(2*s.period())); err != nil {
		t.Fatal(err)
	}
	if latest, err := readWorkspaceBackupJob(root, ""); err != nil || latest.OperationID != old.OperationID {
		t.Fatalf("a stale timer enqueued work into a new schedule: %+v / %v", latest, err)
	}
	if err := enqueueWorkspaceSchedule(root, restarted, due.Add(s.period())); err != nil {
		t.Fatal(err)
	}
	queue.scheduleEpoch, queue.scheduleEnvironment = restarted.epoch, credentials
	granted, _, err := queue.next(root)
	if err != nil {
		t.Fatal(err)
	}
	candidate := backupRunResult{SnapshotID: restoreFixtureSnapshot, Trigger: backupTriggerSchedule}
	if err := saveWorkspaceBackupCandidate(root, granted.OperationID, candidate); err != nil {
		t.Fatal(err)
	}
	if err := disableWorkspaceSchedule(root); err != nil {
		t.Fatal(err)
	}
	granted, err = readWorkspaceBackupJob(root, granted.OperationID)
	if err != nil || granted.candidate == nil || granted.candidate.SnapshotID != candidate.SnapshotID {
		t.Fatalf("stop discarded the granted publication: %+v / %v", granted, err)
	}
}
