package main

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/cursor"
	tea "charm.land/bubbletea/v2"
)

const (
	firstRunOpeningScreen  = "first-run-opening"
	firstRunWelcomeScreen  = "first-run-welcome"
	firstRunRepoScreen     = "first-run-repo"
	firstRunSnapshotScreen = "first-run-snapshot"
	firstRunProgressScreen = "first-run-progress"
	firstRunReceiptScreen  = "first-run-receipt"
	firstRunTakeoverScreen = "first-run-takeover"
)

const (
	firstRunRepoReview = iota
	firstRunProjectReview
)

const (
	firstRunKeep = iota
	firstRunSibling
	firstRunOverwrite
)

const (
	firstRunSnapshotFocus = iota
	firstRunModeFocus
	firstRunConfirmFocus
)

const (
	firstRunModeID    = "first-run-mode"
	firstRunConfirmID = "first-run-confirm"
)

type firstRunUIState struct {
	status  firstRunStatus
	form    backupInitForm
	backup  backupUIController
	spinner uiSpinner

	generation                          uint64
	welcome, cursor, selected, strategy int
	snapshotFocus                       int
	savePassword, confirmOverwrite      bool
	snapshots                           []backupSnapshot
	base, plan                          *freshRestorePreview
	job                                 freshRestoreJobStatus
	backupTask                          *workspaceBackupJob

	loading, submitting, writing          bool
	cleanFailure, canTakeOver, authorized bool
	writer                                *backupWriterReview
	message                               string
	exitConfirm                           string
	pendingSnapshots                      *firstRunSnapshotsMsg
}

type firstRunStatusMsg struct {
	status firstRunStatus
	err    error
}

type firstRunOpenedMsg struct{ err error }

type firstRunSnapshotsMsg struct {
	gen       uint64
	snapshots []backupSnapshot
	err       error
}

type firstRunPreviewMsg struct {
	gen     uint64
	kind    int
	preview freshRestorePreview
	err     error
}

type firstRunJobMsg struct {
	gen         uint64
	job         freshRestoreJobStatus
	clean       bool
	err         error
	emptyStatus *firstRunStatus
}

type firstRunBackupOverviewMsg struct {
	gen      uint64
	overview backupOverview
	err      error
}

type firstRunWriterMsg struct {
	gen    uint64
	review backupWriterReview
	err    error
}

type firstRunBackupDoneMsg struct {
	gen    uint64
	result backupRunResult
	err    error
}

func (m harborModel) inFirstRun() bool {
	return strings.HasPrefix(m.screen, "first-run-")
}

func (m harborModel) readFirstRunStatus() tea.Cmd {
	return func() tea.Msg {
		status, err := m.service.FirstRunStatus()
		return firstRunStatusMsg{status, err}
	}
}

func (m harborModel) openFirstRunWorkspace() (harborModel, tea.Cmd) {
	m.firstRun.form.clearSensitive()
	m.firstRun = nil
	m.screen, m.refreshing, m.scroll, m.uiFocus = "sessions", true, 0, "list"
	return m, m.load()
}

func (m harborModel) leaveFirstRunWorkspace() (harborModel, tea.Cmd) {
	w := m.firstRun
	if w.loading {
		return m, nil
	}
	w.loading, w.message = true, ""
	markReceipt := m.screen == firstRunReceiptScreen
	return m, func() tea.Msg {
		if markReceipt {
			return firstRunOpenedMsg{m.service.MarkFirstRunReceiptSeen()}
		}
		return firstRunOpenedMsg{m.service.CompleteFirstRunFresh()}
	}
}

func (m harborModel) enterFirstRunRepo() (harborModel, tea.Cmd) {
	w := m.firstRun
	if w.form.repoInput.CharLimit == 0 {
		w.form = newBackupInitForm()
		w.form.repoInput.CharLimit = 4096
		w.form.passwordInput.CharLimit = 4096
	}
	m.screen, m.scroll, w.loading, w.message = firstRunRepoScreen, 0, false, ""
	w.generation++
	cmd := w.form.focusField(initFieldRepo)
	return m, cmd
}

func (w firstRunUIState) request() freshRestoreRequest {
	req := freshRestoreRequest{
		Repository:   strings.TrimSpace(w.form.repoInput.Value()),
		PasswordFile: strings.TrimSpace(w.form.passwordFileInput.Value()),
		RcloneConfig: strings.TrimSpace(w.form.rcloneConfigInput.Value()),
		SavePassword: w.savePassword,
	}
	if value := w.form.passwordInput.Value(); value != "" {
		req.PasswordFromStdin = []byte(value)
	}
	return req
}

func (m harborModel) connectFirstRunRepo() (harborModel, tea.Cmd) {
	w := m.firstRun
	if w.loading {
		return m, nil
	}
	if w.job.AwaitingCredentials && w.job.Request != nil {
		req := *w.job.Request
		value := w.form.passwordInput.Value()
		if value == "" {
			w.message = "Enter the repository password to resume this restore."
			return m, nil
		}
		req.PasswordFromStdin = []byte(value)
		return m.submitFirstRunRestore(req)
	}
	req := w.request()
	switch {
	case req.Repository == "":
		w.message = "Enter a repository URI."
	case len(req.PasswordFromStdin) > 0 && req.PasswordFile != "":
		w.message = "Use either a password or a password file."
	case len(req.PasswordFromStdin) == 0 && req.PasswordFile == "":
		w.message = "Enter the repository password or a password file."
	default:
		w.generation++
		gen := w.generation
		w.loading, w.message = true, ""
		return m, func() tea.Msg {
			defer clear(req.PasswordFromStdin)
			ctx, cancel := context.WithTimeout(m.refreshContext, 30*time.Second)
			defer cancel()
			_, scoped, _ := parseWorkspaceS3(req.Repository)
			snapshots, err := m.service.BackupSnapshots(ctx, backupListOptions{
				Repository: req.Repository, PasswordFile: req.PasswordFile, PasswordFromStdin: req.PasswordFromStdin,
				RcloneConfig: req.RcloneConfig, WorkspaceHistory: scoped, noLock: true,
			})
			return firstRunSnapshotsMsg{gen, snapshots, err}
		}
	}
	clear(req.PasswordFromStdin)
	m.scroll = m.firstRunPage().MaxScroll
	return m, nil
}

func (w firstRunUIState) conflicts() bool {
	return w.base != nil && slices.ContainsFunc(w.base.Projects, func(p restoreProjectPlan) bool { return p.ExistingNonEmpty })
}

func (w firstRunUIState) siblingOccupied() bool {
	return w.plan != nil && w.conflicts() && w.strategy == firstRunSibling &&
		slices.ContainsFunc(w.plan.Projects, func(p restoreProjectPlan) bool { return p.ExistingNonEmpty && !p.WillWrite })
}

func (w firstRunUIState) showOverwriteConfirmation() bool {
	return w.conflicts() && w.strategy == firstRunOverwrite
}

func (w firstRunUIState) restoreDisabled() string {
	switch {
	case w.loading:
		return "Waiting for preview"
	case w.plan == nil:
		return "Preview required"
	case w.siblingOccupied():
		return "Sibling target occupied"
	case w.showOverwriteConfirmation() && !w.confirmOverwrite:
		return "Confirm overwrite"
	default:
		return ""
	}
}

func (w firstRunUIState) projectRequest() freshRestoreRequest {
	req := w.request()
	snapshot := w.snapshots[w.selected]
	req.SnapshotID = snapshot.ID
	if snapshot.Repository != "" {
		req.Repository = snapshot.Repository
	}
	if w.conflicts() {
		switch w.strategy {
		case firstRunKeep:
			req.HarborOnly = true
		case firstRunSibling:
			req.MapDirs = w.base.SuggestedProjectTargets
		case firstRunOverwrite:
			req.OverwriteProjects = true
		}
	}
	return req
}

func (m harborModel) previewFirstRun(kind int) (harborModel, tea.Cmd) {
	w := m.firstRun
	if kind == firstRunRepoReview {
		w.base = nil
		w.snapshotFocus, m.scroll = firstRunSnapshotFocus, 0
	}
	w.plan, w.loading, w.confirmOverwrite, w.message = nil, true, false, ""
	w.generation++
	gen, req := w.generation, w.projectRequest()
	return m, func() tea.Msg {
		defer clear(req.PasswordFromStdin)
		plan, err := m.service.PreviewFreshRestore(req)
		return firstRunPreviewMsg{gen, kind, plan, err}
	}
}

func (m harborModel) selectFirstRunSnapshot(index int) (harborModel, tea.Cmd) {
	w := m.firstRun
	if index < 0 || index >= len(w.snapshots) {
		return m, nil
	}
	if index == w.selected {
		return m, nil
	}
	w.selected, w.strategy = index, firstRunKeep
	return m.previewFirstRun(firstRunRepoReview)
}

func (w *firstRunUIState) focusSnapshot(index int) {
	w.snapshotFocus = firstRunSnapshotFocus
	w.cursor = max(0, min(index, len(w.snapshots)-1))
}

func (w firstRunUIState) browsingSnapshot() bool {
	return w.snapshotFocus == firstRunSnapshotFocus && w.cursor != w.selected
}

func (m harborModel) selectFirstRunStrategy(strategy int) (harborModel, tea.Cmd) {
	w := m.firstRun
	if !w.conflicts() || strategy == w.strategy {
		return m, nil
	}
	w.strategy, m.scroll = strategy, 0
	return m.previewFirstRun(firstRunProjectReview)
}

func (m harborModel) moveFirstRunSnapshotFocus(delta int) (harborModel, tea.Cmd) {
	w := m.firstRun
	switch w.snapshotFocus {
	case firstRunSnapshotFocus:
		if delta > 0 && w.cursor == len(w.snapshots)-1 && w.conflicts() {
			w.snapshotFocus = firstRunModeFocus
			break
		}
		w.focusSnapshot(w.cursor + delta)
	case firstRunModeFocus:
		if delta < 0 {
			w.focusSnapshot(len(w.snapshots) - 1)
			break
		}
		if w.showOverwriteConfirmation() {
			w.snapshotFocus = firstRunConfirmFocus
		}
	case firstRunConfirmFocus:
		if delta < 0 {
			w.snapshotFocus = firstRunModeFocus
		}
	}
	return m, nil
}

func (m harborModel) startFirstRunRestore() (harborModel, tea.Cmd) {
	w := m.firstRun
	if w.restoreDisabled() != "" {
		return m, nil
	}
	id, err := opaqueProfileID()
	if err != nil {
		w.message = err.Error()
		return m, nil
	}
	req := w.projectRequest()
	req.OperationID = id
	req.SnapshotID, req.ExpectedProjectTargets = w.plan.SnapshotID, w.plan.Projects
	req.ExpectedWorkspaceID = &w.plan.TargetWorkspaceID
	return m.submitFirstRunRestore(req)
}

func (m harborModel) submitFirstRunRestore(req freshRestoreRequest) (harborModel, tea.Cmd) {
	w := m.firstRun
	w.job = freshRestoreJobStatus{JobID: req.OperationID, Phase: freshRestoreChecking}
	w.generation++
	gen := w.generation
	w.submitting, w.message = true, ""
	m.screen, m.scroll = firstRunProgressScreen, 0
	return m, func() tea.Msg {
		defer clear(req.PasswordFromStdin)
		job, err := m.service.StartFreshRestore(req)
		if err != nil && !errors.Is(err, errFreshRestoreBusy) && !errors.Is(err, errWorkspaceDelivery) {
			status, _ := m.service.FirstRunStatus()
			return firstRunJobMsg{gen: gen, job: job, clean: status.ShowWelcome && !status.RestoreRunning && !status.ReceiptUnseen, err: err}
		}
		return firstRunJobMsg{gen: gen, job: job, err: err}
	}
}

func (m harborModel) pollFirstRunRestore(delay time.Duration) tea.Cmd {
	gen := m.firstRun.generation
	return func() tea.Msg {
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-m.refreshContext.Done():
				return nil
			case <-timer.C:
			}
		}
		job, err := m.service.FreshRestoreStatus()
		if err == nil && job.JobID == "" && job.Phase == "" {
			status, err := m.service.FirstRunStatus()
			return firstRunJobMsg{gen: gen, err: err, emptyStatus: &status}
		}
		clean := false
		if job.Phase == freshRestoreFailed {
			status, statusErr := m.service.FirstRunStatus()
			clean = statusErr == nil && status.ShowWelcome && !status.RestoreRunning && !status.ReceiptUnseen
		}
		return firstRunJobMsg{gen: gen, job: job, clean: clean, err: err}
	}
}

func (m harborModel) retryFirstRunRestore() (harborModel, tea.Cmd) {
	w := m.firstRun
	if w.job.AwaitingCredentials && w.job.Request != nil {
		req := *w.job.Request
		if req.PasswordFile != "" {
			return m.submitFirstRunRestore(req)
		}
		if value := w.form.passwordInput.Value(); value != "" {
			req.PasswordFromStdin = []byte(value)
			return m.submitFirstRunRestore(req)
		}
		m, _ = m.enterFirstRunRepo()
		return m.focusFirstRunField(initFieldPassword)
	}
	if len(w.snapshots) > 0 {
		m.screen, m.scroll = firstRunSnapshotScreen, 0
		w.strategy = firstRunKeep
		w.focusSnapshot(w.selected)
		return m.previewFirstRun(firstRunRepoReview)
	}
	m, focus := m.enterFirstRunRepo()
	w = m.firstRun
	if req := w.job.Request; req != nil {
		w.form.repoInput.SetValue(req.Repository)
		w.form.passwordFileInput.SetValue(req.PasswordFile)
		w.form.rcloneConfigInput.SetValue(req.RcloneConfig)
		w.savePassword = req.SavePassword
		if req.PasswordFile != "" {
			return m.connectFirstRunRepo()
		}
		w.message = "Enter the repository password to preview the restore again."
		focus = w.form.focusField(initFieldPassword)
	}
	return m, focus
}

func (m harborModel) firstRunBackupController() backupUIController {
	if m.firstRun.backup != nil {
		return m.firstRun.backup
	}
	return newDefaultBackupUIController()
}

func (m harborModel) loadFirstRunBackupOverview() tea.Cmd {
	gen, ctrl := m.firstRun.generation, m.firstRunBackupController()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.refreshContext, 10*time.Second)
		defer cancel()
		overview, err := ctrl.Overview(ctx)
		return firstRunBackupOverviewMsg{gen, overview, err}
	}
}

func firstRunBackupRepository(result *restoreResult) string {
	if result.BackupRepository != "" {
		return result.BackupRepository
	}
	return result.Repository
}

func (m harborModel) reviewFirstRunWriter() (harborModel, tea.Cmd) {
	w := m.firstRun
	if m.screen == firstRunReceiptScreen && !w.loading && w.backupTask != nil {
		m.screen, m.scroll = firstRunTakeoverScreen, 0
		w.generation++
		ctrl, id := m.firstRunBackupController(), w.backupTask.OperationID
		return m.runFirstRunBackup(func(ctx context.Context) (backupRunResult, error) {
			return ctrl.ResumeBackup(ctx, id)
		})
	}
	if m.screen == firstRunReceiptScreen && (w.authorized || !w.canTakeOver || w.loading) {
		return m, nil
	}
	w.generation++
	w.loading, w.message, w.writer = true, "", nil
	m.screen, m.scroll = firstRunTakeoverScreen, 0
	gen, repo, ctrl := w.generation, firstRunBackupRepository(w.job.Result), m.firstRunBackupController()
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.refreshContext, 20*time.Second)
		defer cancel()
		review, err := reviewBackupWriter(ctx, ctrl, repo)
		return firstRunWriterMsg{gen, review, err}
	}
}

func (m harborModel) confirmFirstRunWriter() (harborModel, tea.Cmd) {
	w := m.firstRun
	if w.writer == nil || w.loading {
		return m, nil
	}
	review, ctrl := *w.writer, m.firstRunBackupController()
	return m.runFirstRunBackup(func(ctx context.Context) (backupRunResult, error) {
		return ctrl.RunNow(ctx, &review)
	})
}

func (m harborModel) runFirstRunBackup(run func(context.Context) (backupRunResult, error)) (harborModel, tea.Cmd) {
	w := m.firstRun
	w.writing, w.loading, w.message = true, true, ""
	gen := w.generation
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.refreshContext, 5*time.Minute)
		defer cancel()
		result, err := run(ctx)
		return firstRunBackupDoneMsg{gen, result, err}
	}
}

func (m harborModel) firstRunReply(msg tea.Msg) (harborModel, tea.Cmd) {
	w := m.firstRun
	switch v := msg.(type) {
	case firstRunStatusMsg:
		if m.screen != firstRunOpeningScreen {
			break
		}
		w.loading = false
		if v.err != nil {
			w.message = v.err.Error()
			break
		}
		w.status = v.status
		switch {
		case !v.status.ShowWelcome:
			return m.openFirstRunWorkspace()
		case v.status.RestoreRunning || v.status.ReceiptUnseen:
			m.screen = firstRunProgressScreen
			w.job = freshRestoreJobStatus{JobID: v.status.JobID}
			return m, m.pollFirstRunRestore(0)
		default:
			m.screen = firstRunWelcomeScreen
		}
	case firstRunOpenedMsg:
		if !w.loading || (m.screen != firstRunWelcomeScreen && m.screen != firstRunReceiptScreen) {
			break
		}
		w.loading = false
		if v.err == nil {
			return m.openFirstRunWorkspace()
		}
		w.message = v.err.Error()
		if errors.Is(v.err, errFreshRestoreBusy) {
			m.screen, m.scroll = firstRunProgressScreen, 0
			return m, m.pollFirstRunRestore(0)
		}
	case firstRunSnapshotsMsg:
		if m.screen != firstRunRepoScreen || v.gen != w.generation {
			break
		}
		if w.exitConfirm != "" {
			w.pendingSnapshots = &v
			break
		}
		w.loading = false
		if v.err != nil {
			w.message = v.err.Error()
			m.scroll = m.firstRunPage().MaxScroll
			break
		}
		w.snapshots = slices.DeleteFunc(slices.Clone(v.snapshots), func(s backupSnapshot) bool {
			return !s.Complete || !validRestoreSnapshotID(s.ID)
		})
		slices.SortStableFunc(w.snapshots, func(a, b backupSnapshot) int { return b.Time.Compare(a.Time) })
		if len(w.snapshots) == 0 {
			w.message = "No completed Harbor snapshots were found in this repository."
			m.scroll = m.firstRunPage().MaxScroll
			break
		}
		m.screen, m.scroll, w.selected, w.strategy = firstRunSnapshotScreen, 0, 0, firstRunKeep
		if req := w.job.Request; req != nil {
			if index := slices.IndexFunc(w.snapshots, func(s backupSnapshot) bool { return s.ID == req.SnapshotID }); index >= 0 {
				w.selected = index
			}
		}
		w.focusSnapshot(w.selected)
		return m.previewFirstRun(firstRunRepoReview)
	case firstRunPreviewMsg:
		if m.screen != firstRunSnapshotScreen || v.gen != w.generation {
			break
		}
		w.loading = false
		if v.err != nil {
			w.message = v.err.Error()
			break
		}
		if v.preview.SnapshotID != w.snapshots[w.selected].ID {
			w.message = "The snapshot changed. Refresh the preview."
			break
		}
		if v.kind == firstRunRepoReview {
			w.base = &v.preview
			if w.conflicts() {
				return m.previewFirstRun(firstRunProjectReview)
			}
		}
		w.plan = &v.preview
	case firstRunJobMsg:
		if m.screen != firstRunProgressScreen || v.gen != w.generation {
			break
		}
		wasSubmitting := w.submitting
		w.submitting, w.cleanFailure, w.message = false, v.clean, ""
		if v.err == nil && v.emptyStatus != nil {
			status := *v.emptyStatus
			if status.State == firstRunFresh {
				return m.openFirstRunWorkspace()
			}
			if status.State == firstRunPending && !status.RestoreRunning && !status.ReceiptUnseen {
				w.status, w.job = status, freshRestoreJobStatus{}
				m.screen, m.scroll = firstRunWelcomeScreen, 0
				break
			}
		}
		if v.job.Phase != "" {
			w.job = v.job
		}
		if v.err != nil && !errors.Is(v.err, errFreshRestoreBusy) {
			w.message = v.err.Error()
			if w.job.Phase == freshRestoreFailed || wasSubmitting && !errors.Is(v.err, errWorkspaceDelivery) {
				w.job.Phase = freshRestoreFailed
				break
			}
		}
		switch {
		case v.err == nil && w.job.Phase == freshRestoreCommitted && w.job.Result != nil:
			w.form.clearSensitive()
			m.screen, m.scroll = firstRunReceiptScreen, 0
			if req := w.job.Request; req != nil {
				w.canTakeOver = req.SavePassword || req.PasswordFile != ""
			}
			return m, m.loadFirstRunBackupOverview()
		case w.job.Phase == freshRestoreFailed || w.job.AwaitingCredentials:
			if w.message == "" {
				w.message = w.job.Error
			}
		default:
			return m, m.pollFirstRunRestore(320 * time.Millisecond)
		}
	case firstRunBackupOverviewMsg:
		if m.screen != firstRunReceiptScreen || v.gen != w.generation || v.err != nil {
			break
		}
		cfg := v.overview.Config
		matches := cfg != nil && cfg.Repository == firstRunBackupRepository(w.job.Result)
		w.canTakeOver = matches && (v.overview.HasManagedRepoKey || cfg.PasswordFile != "")
		w.authorized = matches && cfg.WriteAuthorized
		w.backupTask = nil
		if job := v.overview.ActiveBackup; matches && job != nil && job.Repository == cfg.Repository {
			w.backupTask = job
		}
	case firstRunWriterMsg:
		if m.screen != firstRunTakeoverScreen || v.gen != w.generation {
			break
		}
		w.loading = false
		if v.err != nil {
			w.message = v.err.Error()
		} else {
			w.writer = &v.review
		}
	case firstRunBackupDoneMsg:
		if m.screen != firstRunTakeoverScreen || v.gen != w.generation {
			break
		}
		w.loading, w.writing = false, false
		var reviewErr *backupWriterReviewRequired
		switch {
		case errors.As(v.err, &reviewErr):
			w.writer = &reviewErr.review
			w.backupTask = nil
			w.message = "Latest backup changed. Review it again."
			m.scroll = 0
		case v.err != nil:
			w.message = v.err.Error()
			w.writer = nil
		case v.result.Skipped || !validRestoreSnapshotID(v.result.SnapshotID):
			w.message = "No completed snapshot was created. Review the repository and try again."
			w.writer = nil
		default:
			w.authorized, w.message = true, ""
			w.backupTask = nil
			m.screen, m.scroll = firstRunReceiptScreen, 0
		}
	}
	return m, nil
}

func (m harborModel) updateFirstRun(msg tea.Msg) (tea.Model, tea.Cmd) {
	previousState := m.firstRun
	state := *m.firstRun
	m.firstRun = &state
	previous := m.screen
	var cmd tea.Cmd
	if isMouseMotionMsg(msg) {
		m.updateMouseFrame(msg, false, false)
		return m, nil
	}
	if action, handled := m.confirmModalInput(msg); handled {
		m, cmd = m.finishFirstRunExit(action)
	} else {
		switch v := msg.(type) {
		case uiSpinnerTick:
			return m, m.firstRun.spinner.update(v)
		case tea.WindowSizeMsg:
			m.width, m.height = max(20, v.Width), max(10, v.Height)
			m.revealFirstRunFocus()
		case tea.KeyPressMsg:
			m, cmd = m.firstRunKey(v)
		case tea.MouseClickMsg:
			if v.Button == tea.MouseLeft {
				m, cmd = m.firstRunClick(m.cachedHitTarget(v.X, v.Y))
			}
		case tea.PasteMsg, cursor.BlinkMsg:
			if m.screen == firstRunRepoScreen {
				m, cmd = m.updateFirstRunField(msg)
			}
		default:
			if mouse, delta, ok := wheelDelta(msg); ok {
				page := m.mousePageState()
				x, y := mouse.Mouse().X, mouse.Mouse().Y
				switch page.wheel.region(x, y) {
				case wheelOutside:
				case wheelList:
					if m.screen == firstRunSnapshotScreen && strings.HasPrefix(page.target(x, y), "first-run-snapshot:") {
						state.focusSnapshot(state.cursor + delta)
					} else {
						m.scroll = clampScroll(m.scroll, delta, page.MaxScroll)
					}
				case wheelDetail:
					m.scroll = clampScroll(m.scroll, delta, page.MaxScroll)
				}
			} else {
				m, cmd = m.firstRunReply(msg)
			}
		}
	}
	if m.screen == firstRunSnapshotScreen && (previous != m.screen ||
		state.cursor != previousState.cursor || state.snapshotFocus != previousState.snapshotFocus) {
		m.revealFirstRunFocus()
	}
	m.invalidateHitCache()
	m.updateRowHover(previous, msg)
	if !m.inFirstRun() {
		return m, cmd
	}
	w := m.firstRun
	spin := w.loading || m.screen == firstRunProgressScreen && w.job.Phase != freshRestoreFailed && !w.job.AwaitingCredentials
	cmd = tea.Batch(cmd, w.spinner.sync(spin))
	return m, cmd
}

func (m harborModel) firstRunKey(key tea.KeyPressMsg) (harborModel, tea.Cmd) {
	w := m.firstRun
	k := key.String()
	switch k {
	case "ctrl+z":
		return m, tea.Suspend
	case "ctrl+c":
		return m.requestFirstRunExit(winCloseID)
	case "esc":
		return m.requestFirstRunExit(winBackID)
	case "pgup", "pgdown":
		delta := max(1, m.height/2)
		if k == "pgup" {
			delta = -delta
		}
		m.scroll = clampScroll(m.scroll, delta, m.firstRunPage().MaxScroll)
		return m, nil
	}
	switch m.screen {
	case firstRunOpeningScreen:
		if k == "r" && w.message != "" {
			w.message, w.loading = "", true
			return m, m.readFirstRunStatus()
		}
	case firstRunWelcomeScreen:
		if w.loading {
			break
		}
		switch k {
		case "1":
			w.welcome = 0
		case "2":
			w.welcome = 1
		case "enter":
			if w.welcome == 0 {
				return m.leaveFirstRunWorkspace()
			}
			return m.enterFirstRunRepo()
		case "up", "down", "j", "k":
			w.welcome = 1 - w.welcome
		case "q":
			return m.closeFirstRun()
		}
	case firstRunRepoScreen:
		if w.loading {
			break
		}
		if w.job.AwaitingCredentials {
			if k == "enter" || k == "ctrl+s" {
				return m.connectFirstRunRepo()
			}
			return m.updateFirstRunField(key)
		}
		switch k {
		case "ctrl+s":
			return m.connectFirstRunRepo()
		case "up", "shift+tab":
			return m.focusFirstRunField((w.form.focus + initFieldCount - 1) % initFieldCount)
		case "down", "tab":
			return m.focusFirstRunField((w.form.focus + 1) % initFieldCount)
		case "enter":
			if w.form.focus == initFieldRcloneConfig {
				return m.connectFirstRunRepo()
			}
			if w.form.focus < initFieldRcloneConfig {
				return m.focusFirstRunField(w.form.focus + 1)
			}
		}
		if w.form.focus == initFieldCount-1 {
			if k == "left" || k == "right" || k == " " || k == "space" || k == "enter" {
				w.savePassword = !w.savePassword
			}
			break
		}
		return m.updateFirstRunField(key)
	case firstRunSnapshotScreen:
		switch k {
		case "up", "k":
			return m.moveFirstRunSnapshotFocus(-1)
		case "down", "j":
			return m.moveFirstRunSnapshotFocus(1)
		case "tab", "shift+tab":
			if w.conflicts() {
				if w.snapshotFocus == firstRunSnapshotFocus {
					w.snapshotFocus = firstRunModeFocus
				} else {
					w.focusSnapshot(w.selected)
				}
			}
		case "enter":
			if w.browsingSnapshot() {
				return m.selectFirstRunSnapshot(w.cursor)
			}
			if w.snapshotFocus != firstRunConfirmFocus || w.confirmOverwrite {
				return m.startFirstRunRestore()
			}
			return m.firstRunKey(uiKey("space"))
		case "ctrl+s":
			return m.startFirstRunRestore()
		case "left", "h":
			if w.snapshotFocus == firstRunModeFocus {
				return m.selectFirstRunStrategy((w.strategy + 2) % 3)
			}
		case "right", "l", " ", "space":
			if w.snapshotFocus == firstRunModeFocus {
				return m.selectFirstRunStrategy((w.strategy + 1) % 3)
			}
			if k == " " || k == "space" {
				if w.snapshotFocus == firstRunSnapshotFocus {
					return m.selectFirstRunSnapshot(w.cursor)
				}
				if w.snapshotFocus == firstRunConfirmFocus && w.plan != nil {
					w.confirmOverwrite = !w.confirmOverwrite
				}
			}
		case "r":
			return m.previewFirstRun(firstRunRepoReview)
		}
	case firstRunProgressScreen:
		if w.job.Phase == freshRestoreFailed || w.job.AwaitingCredentials {
			switch k {
			case "r":
				return m.retryFirstRunRestore()
			case "q":
				return m.closeFirstRun()
			}
		}
		m.scroll = firstRunDocumentScroll(m.scroll, k, m.firstRunPage().MaxScroll)
	case firstRunReceiptScreen:
		switch k {
		case "enter":
			return m.leaveFirstRunWorkspace()
		case "b":
			return m.reviewFirstRunWriter()
		case "q":
			return m.closeFirstRun()
		}
		m.scroll = firstRunDocumentScroll(m.scroll, k, m.firstRunPage().MaxScroll)
	case firstRunTakeoverScreen:
		switch k {
		case "enter":
			if !w.loading || w.writing && w.job.Result.BackupRepository != "" {
				w.writing, w.loading = false, false
				m.screen, m.scroll = firstRunReceiptScreen, 0
				return m.leaveFirstRunWorkspace()
			}
		case "y":
			return m.confirmFirstRunWriter()
		case "r":
			if !w.loading {
				if w.backupTask != nil {
					return m.backFirstRun()
				}
				return m.reviewFirstRunWriter()
			}
		}
		m.scroll = firstRunDocumentScroll(m.scroll, k, m.firstRunPage().MaxScroll)
	}
	return m, nil
}

func firstRunDocumentScroll(scroll int, key string, maxScroll int) int {
	switch key {
	case "up", "k":
		return clampScroll(scroll, -1, maxScroll)
	case "down", "j":
		return clampScroll(scroll, 1, maxScroll)
	}
	return scroll
}

func (m harborModel) updateFirstRunField(msg tea.Msg) (harborModel, tea.Cmd) {
	w := m.firstRun
	if w.loading {
		return m, nil
	}
	var cmd tea.Cmd
	switch w.form.focus {
	case initFieldRepo:
		w.form.repoInput, cmd = w.form.repoInput.Update(msg)
	case initFieldPassword:
		w.form.passwordInput, cmd = w.form.passwordInput.Update(msg)
	case initFieldPasswordFile:
		w.form.passwordFileInput, cmd = w.form.passwordFileInput.Update(msg)
	case initFieldRcloneConfig:
		w.form.rcloneConfigInput, cmd = w.form.rcloneConfigInput.Update(msg)
	}
	return m, cmd
}

func (m harborModel) focusFirstRunField(index int) (harborModel, tea.Cmd) {
	cmd := m.firstRun.form.focusField(index)
	m.revealFirstRunFocus()
	return m, cmd
}

func (m *harborModel) revealFirstRunFocus() {
	if m.width >= 90 {
		return
	}
	var id string
	switch m.screen {
	case firstRunRepoScreen:
		id = "first-run-field:" + strconv.Itoa(m.firstRun.form.focus)
	case firstRunSnapshotScreen:
		switch m.firstRun.snapshotFocus {
		case firstRunSnapshotFocus:
			id = "first-run-snapshot:" + strconv.Itoa(m.firstRun.cursor)
		case firstRunModeFocus:
			id = firstRunModeID
		case firstRunConfirmFocus:
			id = firstRunConfirmID
		}
	default:
		return
	}
	p := m.firstRunPage()
	for _, hit := range p.document.hits {
		if hit.ID == id {
			if hit.Y < p.document.top {
				break
			}
			body := p.document.end - p.document.top
			start := hit.Y - p.document.top
			m.scroll = clampScroll(m.scroll, 0, p.MaxScroll)
			m.scroll = max(start+hit.H-body, min(start, m.scroll))
			break
		}
	}
}

func (m harborModel) requestFirstRunExit(target string) (harborModel, tea.Cmd) {
	w := m.firstRun
	dirty := false
	switch m.screen {
	case firstRunRepoScreen:
		dirty = w.savePassword || w.form.repoInput.Value() != "" || w.form.passwordInput.Value() != "" ||
			w.form.passwordFileInput.Value() != "" || w.form.rcloneConfigInput.Value() != ""
		if w.job.AwaitingCredentials {
			dirty = w.form.passwordInput.Value() != ""
		}
	case firstRunSnapshotScreen:
		dirty = w.strategy != firstRunKeep || w.confirmOverwrite
	}
	if dirty {
		w.exitConfirm, m.confirmModalFocus = target, 0
		return m, nil
	}
	if target == winCloseID {
		return m.closeFirstRun()
	}
	return m.backFirstRun()
}

func (m harborModel) finishFirstRunExit(action string) (harborModel, tea.Cmd) {
	w := m.firstRun
	switch action {
	case firstRunKeepEditingID:
		w.exitConfirm = ""
		if pending := w.pendingSnapshots; pending != nil {
			w.pendingSnapshots = nil
			return m.firstRunReply(*pending)
		}
	case firstRunDiscardID:
		target := w.exitConfirm
		w.exitConfirm, w.pendingSnapshots = "", nil
		if target == winCloseID {
			return m.closeFirstRun()
		}
		if m.screen == firstRunRepoScreen {
			w.form.clearSensitive()
			w.form, w.savePassword = backupInitForm{}, false
		} else {
			w.strategy, w.confirmOverwrite = firstRunKeep, false
		}
		return m.backFirstRun()
	}
	return m, nil
}

func (m harborModel) backFirstRun() (harborModel, tea.Cmd) {
	w := m.firstRun
	switch m.screen {
	case firstRunRepoScreen:
		w.generation++
		w.loading, w.message = false, ""
		m.screen, m.scroll = firstRunWelcomeScreen, 0
		if w.job.AwaitingCredentials {
			m.screen = firstRunProgressScreen
		}
	case firstRunSnapshotScreen:
		return m.enterFirstRunRepo()
	case firstRunProgressScreen:
		if w.job.Phase == freshRestoreFailed {
			return m.retryFirstRunRestore()
		}
		return m.closeFirstRun()
	case firstRunTakeoverScreen:
		if !w.writing {
			w.generation++
			w.loading, w.message = false, ""
			m.screen, m.scroll = firstRunReceiptScreen, 0
			if w.backupTask != nil {
				return m, m.loadFirstRunBackupOverview()
			}
		}
	default:
		return m.closeFirstRun()
	}
	return m, nil
}

func (m harborModel) closeFirstRun() (harborModel, tea.Cmd) {
	if m.firstRun.submitting || m.firstRun.writing ||
		(m.screen == firstRunWelcomeScreen || m.screen == firstRunReceiptScreen) && m.firstRun.loading {
		return m, nil
	}
	m.firstRun.form.clearSensitive()
	if m.cancelRefresh != nil {
		m.cancelRefresh()
	}
	return m, tea.Quit
}

func (m harborModel) firstRunClick(target string) (harborModel, tea.Cmd) {
	if target == winBackID || target == winCloseID {
		return m.requestFirstRunExit(target)
	}
	if key, ok := strings.CutPrefix(target, "first-run-action:"); ok {
		return m.firstRunKey(uiKey(key))
	}
	if m.screen == firstRunSnapshotScreen {
		w := m.firstRun
		switch {
		case target == firstRunConfirmID:
			w.snapshotFocus = firstRunConfirmFocus
			return m.firstRunKey(uiKey("space"))
		case target == firstRunModeID || strings.HasPrefix(target, firstRunModeID+":"):
			w.snapshotFocus = firstRunModeFocus
			if index, ok := strings.CutPrefix(target, firstRunModeID+":seg:"); ok {
				strategy, _ := strconv.Atoi(index)
				return m.selectFirstRunStrategy(strategy)
			}
			if target == firstRunModeID+":prev" {
				return m.firstRunKey(uiKey("left"))
			}
			return m.firstRunKey(uiKey("right"))
		}
	}
	if step, ok := strings.CutPrefix(target, "first-run-field:4:"); ok && !m.firstRun.loading {
		switch step {
		case "seg:0":
			m.firstRun.savePassword = false
		case "seg:1":
			m.firstRun.savePassword = true
		case "prev", "next":
			m.firstRun.savePassword = !m.firstRun.savePassword
		}
		return m.focusFirstRunField(initFieldCount - 1)
	}
	kind, value, ok := strings.Cut(target, ":")
	if !ok {
		return m, nil
	}
	index, _ := strconv.Atoi(value)
	switch kind {
	case "first-run-welcome":
		if m.firstRun.loading {
			break
		}
		if m.firstRun.welcome == index {
			return m.firstRunKey(uiKey("enter"))
		}
		m.firstRun.welcome = index
	case "first-run-field":
		if !m.firstRun.loading {
			return m.focusFirstRunField(index)
		}
	case "first-run-snapshot":
		w := m.firstRun
		if w.snapshotFocus == firstRunSnapshotFocus && w.cursor == index {
			return m.selectFirstRunSnapshot(index)
		}
		w.focusSnapshot(index)
	}
	return m, nil
}
