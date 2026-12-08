package main

import (
	"context"
	"fmt"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

type backupRollbackTaskState struct {
	job      freshRestoreJobStatus
	password textinput.Model
	err      string
	resuming bool
}

type backupRollbackTaskMsg struct {
	gen      uint64
	id       string
	job      freshRestoreJobStatus
	resuming bool
	err      error
}

func rollbackTaskPhase(job freshRestoreJobStatus) string {
	if job.AwaitingCredentials {
		return "Rollback needs credentials"
	}
	switch job.Phase {
	case freshRestoreChecking:
		return "Checking rollback"
	case freshRestoreExtracting:
		return "Reading checkpoint"
	case freshRestoreRestoringProjects:
		return "Restoring project files"
	case freshRestoreSwitching:
		return "Switching workspace state"
	default:
		return "Rollback in progress"
	}
}

func rollbackTaskOutcome(job freshRestoreJobStatus) (string, bool) {
	if job.Phase == freshRestoreCommitted && job.Result != nil {
		id := shortBackupID(job.Result.ShortID, job.Result.SnapshotID)
		if safety := job.Result.PreRollbackSnapshot; safety != "" {
			return fmt.Sprintf("Restored snapshot %s (safety snapshot %s).", id, shortBackupID("", safety)), false
		}
		return fmt.Sprintf("Restored snapshot %s.", id), false
	}
	if job.Error != "" {
		return job.Error, true
	}
	return "Rollback finished without a receipt.", true
}

func rollbackPasswordRequired(job freshRestoreJobStatus) bool {
	return job.AwaitingCredentials && job.Request != nil && job.Request.PasswordFile == ""
}

func (m settingsModel) trackedRollbackTask() *freshRestoreJobStatus {
	if m.backup.mode == backupModeRollbackTask {
		return &m.backup.rollbackTask.job
	}
	return m.backup.overview.LatestRollback
}

func (m settingsModel) openRollbackTask(job freshRestoreJobStatus) (settingsModel, tea.Cmd) {
	if m.backup.mode == backupModeMain {
		m.backup.mainScroll = m.scroll
	}
	m.backup.mode = backupModeRollbackTask
	m.scroll = 0
	password := textinput.New()
	password.CharLimit = 4096
	password.EchoMode, password.EchoCharacter = textinput.EchoPassword, '•'
	if asciiUI() {
		password.EchoCharacter = '*'
	}
	m.backup.rollbackTask = backupRollbackTaskState{job: job, password: password}
	if rollbackPasswordRequired(job) {
		cmd := m.backup.rollbackTask.password.Focus()
		return m, cmd
	}
	return m, nil
}

func (m settingsModel) pollRollbackTask(id string) tea.Cmd {
	ctrl, gen := m.backupController(), m.backup.gen
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		job, err := ctrl.RollbackTask(ctx, id)
		return backupRollbackTaskMsg{gen: gen, id: id, job: job, err: err}
	})
}

func (m settingsModel) updateRollbackTask(msg tea.Msg) (settingsModel, tea.Cmd) {
	t := &m.backup.rollbackTask
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "esc":
			t.password.SetValue("")
			m.backup.mode, m.scroll = backupModeMain, m.backup.mainScroll
			return m, nil
		case "enter":
			if !t.job.AwaitingCredentials || t.resuming {
				return m, nil
			}
			value := t.password.Value()
			if rollbackPasswordRequired(t.job) && value == "" {
				t.err = "Enter the repository password to resume rollback."
				return m, nil
			}
			t.password.SetValue("")
			t.err, t.resuming = "", true
			ctrl, gen, id := m.backupController(), m.backup.gen, t.job.JobID
			return m, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				password := []byte(value)
				defer clear(password)
				job, err := ctrl.ResumeRollback(ctx, id, password)
				return backupRollbackTaskMsg{gen: gen, id: id, job: job, resuming: true, err: err}
			}
		}
	}
	if !rollbackPasswordRequired(t.job) || t.resuming {
		return m, nil
	}
	var cmd tea.Cmd
	t.password, cmd = t.password.Update(msg)
	return m, cmd
}

func (m settingsModel) handleRollbackTask(v backupRollbackTaskMsg) (settingsModel, tea.Cmd) {
	previous := m.trackedRollbackTask()
	if v.gen != m.backup.gen || previous == nil || previous.JobID != v.id || !previous.pending() {
		return m, nil
	}
	t := &m.backup.rollbackTask
	showing := m.backup.mode == backupModeRollbackTask
	if showing && t.resuming && !v.resuming {
		return m, m.pollRollbackTask(v.id)
	}
	if v.resuming {
		t.resuming = false
	}
	if v.err != nil {
		if showing {
			t.err = v.err.Error()
		} else if v.resuming {
			m.backup.notice, m.backup.noticeErr = v.err.Error(), true
		}
		if !v.resuming {
			return m, m.pollRollbackTask(v.id)
		}
		return m, nil
	}
	if v.job.JobID != v.id || v.job.Mode != restoreRollback || v.job.Attempt < previous.Attempt {
		return m, m.pollRollbackTask(v.id)
	}
	var focus tea.Cmd
	if showing {
		if !rollbackPasswordRequired(v.job) {
			t.password.SetValue("")
			t.password.Blur()
		} else if !t.password.Focused() {
			focus = t.password.Focus()
		}
		t.job = v.job
		if !v.job.AwaitingCredentials || v.resuming {
			t.err = ""
		}
	}
	if latest := m.backup.overview.LatestRollback; latest == nil || latest.JobID == v.id {
		m.backup.overview.LatestRollback = &v.job
		m.backupSummary = formatBackupOverviewSummary(m.backup.overview)
	}
	if v.job.pending() {
		if !v.resuming {
			return m, tea.Batch(focus, m.pollRollbackTask(v.id))
		}
		return m, focus
	}
	if !showing && m.backup.mode == backupModeMain && !m.backup.busy {
		m.backup.notice, m.backup.noticeErr = rollbackTaskOutcome(v.job)
	}
	if !m.backup.busy {
		return m.startBackupRefresh(true)
	}
	return m, nil
}
