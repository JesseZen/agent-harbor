package main

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const stopBackupBudget = 30 * time.Second

func validateLifecycleBackupRequest(req workspaceBackupRequest) error {
	switch req.Trigger {
	case "":
		if req.Repository == "" && req.StopDeadlineMS == 0 {
			return nil
		}
	case backupTriggerStop, backupTriggerPreUpdate:
		if req.Repository == "" || len(req.Tags) != 0 || req.Prune || req.AllowNewWriter || req.WriterReview != nil {
			break
		}
		if req.Trigger == backupTriggerPreUpdate && req.StopDeadlineMS == 0 ||
			req.Trigger == backupTriggerStop && req.StopDeadlineMS > 0 &&
				req.StopDeadlineMS <= time.Now().Add(stopBackupBudget).UnixMilli() {
			return nil
		}
	}
	return errors.New("invalid workspace lifecycle backup request")
}

func lifecycleBackupEnabled(cfg backupConfig, trigger string) bool {
	return cfg.WriteAuthorized && (trigger == backupTriggerStop && cfg.AutoOnStop ||
		trigger == backupTriggerPreUpdate && cfg.AutoPreUpdate)
}

func (q *workspaceBackupQueue) stopAdmission(tx *sql.Tx, req workspaceBackupRequest, busy bool, now time.Time) (string, error) {
	if now.UnixMilli() >= req.StopDeadlineMS {
		return "deadline_exceeded", nil
	}
	if busy {
		return "busy", nil
	}
	if _, err := q.readyJob(tx, now); err == nil {
		return "busy", nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return "", nil
}

// A service restarted before the deadline may be waiting for credentials.
// Wake at the earliest deadline even if no client reconnects.
func workspaceStopDeadlineWake(root string) <-chan time.Time {
	var due sql.NullInt64
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT MIN(json_extract(CAST(request AS TEXT), '$.stop_deadline_ms'))
			FROM backup_jobs WHERE phase IN ('queued', 'running') AND result IS NULL`).Scan(&due)
	})
	if err != nil {
		return time.After(time.Second)
	}
	if due.Valid {
		return time.After(time.Until(time.UnixMilli(due.Int64)))
	}
	return nil
}

func runLifecycleBackup(ctx context.Context, root string, cfg backupConfig, trigger string) (backupRunResult, error) {
	_, scoped, err := parseWorkspaceS3(cfg.Repository)
	if err != nil {
		return backupRunResult{}, err
	}
	if scoped {
		id, err := opaqueProfileID()
		if err != nil {
			return backupRunResult{}, err
		}
		request := workspaceBackupRequest{OperationID: id, Trigger: trigger, Repository: cfg.Repository}
		if deadline, ok := ctx.Deadline(); trigger == backupTriggerStop && ok {
			request.StopDeadlineMS = deadline.UnixMilli()
		}
		result, _, err := runSubmittedWorkspaceBackup(ctx, request, false)
		return result, err
	}
	unlock, err := lockBackupContext(ctx, root, trigger == backupTriggerStop)
	if err != nil {
		return backupRunResult{}, err
	}
	defer unlock()
	current, configured, err := readBackupConfig(root)
	if err != nil || !configured || !lifecycleBackupEnabled(current, trigger) {
		return skippedWorkspaceBackup(trigger, "backup_disabled"), err
	}
	if current.Repository != cfg.Repository {
		return backupRunResult{}, errors.New("backup repository changed before running the lifecycle operation")
	}
	return backupRunLocked(ctx, root, backupRunOptions{Trigger: trigger})
}
