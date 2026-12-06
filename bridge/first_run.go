package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	firstRunPending  = "pending"
	firstRunFresh    = "fresh"
	firstRunRestored = "restored"
	firstRunFile     = "first-run.json"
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
	err := readRestoreJSON(filepath.Join(root, firstRunFile), &record)
	if os.IsNotExist(err) {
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
	return writeRestoreJSON(filepath.Join(root, firstRunFile), record)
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
		case (name == ".agent-harbor-bridge" || name == firstRunFile || name == "herdr-open.lock" ||
			name == "profiles-init.lock" || name == profileClientLockGate || name == "sessions.lock" ||
			name == "magpie.lock" || name == restoreCLIClientsPath || name == "cli-update-cache.json" ||
			name == "cli-clients.lock" || name == "cli-update-cache.lock" ||
			remoteShell && (name == "remote-context.json" || name == "remote-prepare.lock")) && entry.Type().IsRegular():
		case name == "sessions.json" && entry.Type().IsRegular():
			var sessions []session
			if err := readRestoreJSON(filepath.Join(root, name), &sessions); err != nil || len(sessions) != 0 {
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
	record, err := readFirstRun(root)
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
	if record.JobID != "" {
		job, err := readFreshRestoreJob(root)
		if err != nil {
			return status, err
		}
		if job.JobID == record.JobID {
			status.RestoreRunning = job.running()
			status.ReceiptUnseen = job.Phase == freshRestoreCommitted
			if status.RestoreRunning || status.ReceiptUnseen {
				status.ShowWelcome = true
				return status, nil
			}
		}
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
	record, _, err = recoverFreshRestore(root, nil)
	if err != nil {
		return err
	}
	switch record.State {
	case firstRunFresh:
		return nil
	case firstRunPending:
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
	record, err := readFirstRun(root)
	if err != nil {
		return err
	}
	if record.State != firstRunRestored {
		return errors.New("no committed first-run restore receipt")
	}
	record.ReceiptSeen = true
	return writeFirstRun(root, record)
}
