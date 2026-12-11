package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
)

const (
	firstRunPending  = "pending"
	firstRunFresh    = "fresh"
	firstRunRestored = "restored"
)

type firstRunRecord struct {
	State       string `json:"state"`
	ReceiptSeen bool   `json:"receipt_seen"`
	JobID       string `json:"job_id,omitempty"`
}

type firstRunStatus struct {
	State          string
	ShowWelcome    bool
	Remote         bool
	WorkspaceID    string // Short remote workspace ID.
	Restic, Rclone backupToolStatus
	JobID          string
	ReceiptUnseen  bool
	RestoreRunning bool
}

func readFirstRun(root string) (firstRunRecord, error) {
	var record firstRunRecord
	err := readWorkspaceState(root, func(tx *sql.Tx) error {
		var err error
		record, err = loadFirstRun(tx)
		return err
	})
	if os.IsNotExist(err) {
		err = nil
	}
	return record, err
}

func loadFirstRun(tx *sql.Tx) (firstRunRecord, error) {
	var record firstRunRecord
	err := tx.QueryRow("SELECT state, receipt_seen, job_id FROM first_run WHERE singleton = 1").
		Scan(&record.State, &record.ReceiptSeen, &record.JobID)
	if errors.Is(err, sql.ErrNoRows) {
		return firstRunRecord{}, nil
	}
	if err != nil {
		return record, err
	}
	if record.State != firstRunPending && record.State != firstRunFresh && record.State != firstRunRestored ||
		record.JobID != "" && !validID(record.JobID) ||
		record.State == firstRunRestored && record.JobID == "" ||
		record.State == firstRunFresh && record.JobID != "" ||
		record.ReceiptSeen && record.State != firstRunRestored {
		return firstRunRecord{}, errors.New("invalid first-run state")
	}
	return record, nil
}

func writeFirstRun(root string, record firstRunRecord) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		return saveFirstRun(tx, record)
	})
}

func saveFirstRun(tx *sql.Tx, record firstRunRecord) error {
	_, err := tx.Exec(`
		INSERT INTO first_run (singleton, state, receipt_seen, job_id) VALUES (1, ?, ?, ?)
		ON CONFLICT (singleton) DO UPDATE SET state = excluded.state,
			receipt_seen = excluded.receipt_seen, job_id = excluded.job_id
	`, record.State, record.ReceiptSeen, record.JobID)
	return err
}

func emptyFirstRunWorkspace(root, remoteID string, remoteShell, submitted, restoring bool) (bool, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case (name == "herdr" || name == "runtime" || name == "cli-bin" || name == "cli-jobs") && entry.IsDir():
		case (name == ".agent-harbor-bridge" || name == "herdr-open.lock" ||
			name == "profiles-init.lock" || name == profileClientLockGate || name == "sessions.lock" ||
			name == "magpie.lock" || name == restoreCLIClientsPath || name == "cli-update-cache.json" ||
			name == "cli-clients.lock" || name == "cli-update-cache.lock" ||
			remoteShell && (name == "remote-context.json" || name == "remote-prepare.lock")) && entry.Type().IsRegular():
		case (name == "sessions.json" || name == sessionSetPath) && entry.Type().IsRegular():
			if sessions, err := readRestoreSessionRecords(root, root); err != nil || len(sessions) != 0 {
				return false, err
			}
		case name == "profiles.json" && remoteID != "" && entry.Type().IsRegular():
			reg, err := readRestoreRegistry(root)
			if err != nil || len(reg.Profiles) != 0 || reg.WorkspaceID != remoteID {
				return false, err
			}
		case (submitted || restoring) && (name == "backup" || name == "magpie") && isRestoreBootstrapEntry(root, name, entry):
			if name == "backup" && !restoring {
				if _, err := os.Lstat(backupRestoreStageDir(root)); !os.IsNotExist(err) {
					return false, err
				}
			}
		default:
			return false, nil
		}
	}
	return true, nil
}

func (harborService) FirstRunStatus() (firstRunStatus, error) {
	root, err := bridgeHome()
	if err != nil {
		return firstRunStatus{}, err
	}
	remote, err := readRemoteWorkspace(root)
	if err != nil && !os.IsNotExist(err) {
		return firstRunStatus{}, err
	}
	record, job, err := readFirstRunRestore(root)
	if err != nil {
		return firstRunStatus{}, err
	}
	status := firstRunStatus{
		State: record.State, Remote: remote.ID != "", JobID: record.JobID,
		Restic: backupTool(root, "restic", true), Rclone: backupTool(root, "rclone", false),
		ReceiptUnseen: record.State == firstRunRestored && !record.ReceiptSeen,
	}
	if status.Remote {
		status.WorkspaceID = remote.ID[:8]
	}
	status.ShowWelcome = status.ReceiptUnseen
	if record.State != firstRunPending {
		return status, nil
	}
	if err := checkRestoreOwnershipMarker(root); err != nil {
		return status, err
	}
	status.RestoreRunning = job.pending()
	if status.RestoreRunning {
		status.ShowWelcome = true
		return status, nil
	}
	status.ShowWelcome, err = emptyFirstRunWorkspace(root, remote.ID, status.Remote, record.JobID != "", false)
	return status, err
}

func (harborService) CompleteFirstRunFresh() error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	record, err := readFirstRun(root)
	if err != nil || record.State == "" {
		return err
	}
	lease, err := lockFreshRestoreWorker(root)
	if err != nil {
		return err
	}
	defer lease.Close()
	record, job, err := recoverFreshRestore(root, nil)
	if err != nil {
		return err
	}
	switch record.State {
	case firstRunFresh:
		return nil
	case firstRunPending:
		if job.Phase == freshRestoreInterrupted {
			job.Phase, job.Error = freshRestoreFailed, "The workspace was opened without completing this restore."
			return writeWorkspaceState(root, func(tx *sql.Tx) error {
				if err := updateFreshRestoreJob(tx, job); err != nil {
					return err
				}
				return saveFirstRun(tx, firstRunRecord{State: firstRunFresh})
			})
		}
		return writeFirstRun(root, firstRunRecord{State: firstRunFresh})
	default:
		return fmt.Errorf("first run already completed with restore job %s", record.JobID)
	}
}

func (harborService) MarkFirstRunReceiptSeen() error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(workspaceStatePath(root)); os.IsNotExist(err) {
		return errors.New("no committed first-run restore receipt")
	} else if err != nil {
		return err
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		result, err := tx.Exec("UPDATE first_run SET receipt_seen = 1 WHERE singleton = 1 AND state = 'restored'")
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err == nil && count != 1 {
			return errors.New("no committed first-run restore receipt")
		}
		return err
	})
}
