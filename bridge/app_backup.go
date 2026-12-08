package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// defaultBackupUIControllerFactory lets integration stages wire the live backup/restore
// engine into Settings › Snapshots & backup. When nil, a safe local read-only fallback
// reads backup.json and status.json from bridgeHome() and reports clear mutation errors.
var defaultBackupUIControllerFactory func() backupUIController

type localReadOnlyBackupUIController struct{}

var errBackupEngineNotWired = errors.New("backup engine is not wired in this build; run 'agent-harbor backup' from the CLI")

func (localReadOnlyBackupUIController) Overview(_ context.Context) (backupOverview, error) {
	root, err := bridgeHome()
	if err != nil {
		return backupOverview{}, err
	}
	ov := backupOverview{
		BridgeHome: root,
	}
	cfg, configured, err := readBackupConfig(root)
	if err != nil {
		return ov, err
	}
	st, stErr := readBackupStatus(root)
	if stErr != nil && !os.IsNotExist(stErr) {
		ov.RepositoryNotice = stErr.Error()
	}
	ov.Status = st
	if info, statErr := os.Lstat(backupRepoKeyPath(root)); statErr == nil && info.Mode().IsRegular() {
		ov.HasManagedRepoKey = true
	}
	if configured {
		cfgCopy := cfg
		ov.Configured = true
		ov.Config = &cfgCopy
		if profiles, profileErr := readBackupProfiles(root); profileErr == nil {
			ov.WorkspaceID = profiles.WorkspaceID
		} else if os.IsNotExist(profileErr) {
			ov.WorkspaceID = cfg.WriterWorkspaceID
		} else {
			return ov, profileErr
		}
		ov.RepositoryReady = st.LastState != "skipped_unmounted"
		if !ov.RepositoryReady && ov.RepositoryNotice == "" {
			ov.RepositoryNotice = "Backup drive or repository path is currently unmounted."
		}
	}
	return ov, nil
}

func (localReadOnlyBackupUIController) Init(_ context.Context, _ backupInitRequest) (backupConfig, error) {
	return backupConfig{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) SaveConfig(_ backupConfig) (backupConfig, error) {
	return backupConfig{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) RunNow(_ context.Context, _ *backupWriterReview) (backupRunResult, error) {
	return backupRunResult{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) BackupTask(_ context.Context, _ string) (workspaceBackupJob, error) {
	return workspaceBackupJob{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) ResumeBackup(_ context.Context, _ string) (backupRunResult, error) {
	return backupRunResult{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) ListSnapshots(_ context.Context, _ backupListOptions) ([]backupSnapshot, error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	_, configured, err := readBackupConfig(root)
	if err != nil {
		return nil, err
	}
	if !configured {
		return nil, nil
	}
	return nil, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) PreviewRestore(_ context.Context, _ string, _ bool) (restoreResult, error) {
	return restoreResult{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) ExecuteRollback(_ context.Context, _ restoreResult, _, _ bool) (freshRestoreJobStatus, error) {
	return freshRestoreJobStatus{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) RollbackTask(_ context.Context, _ string) (freshRestoreJobStatus, error) {
	return freshRestoreJobStatus{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) ResumeRollback(_ context.Context, _ string, _ []byte) (freshRestoreJobStatus, error) {
	return freshRestoreJobStatus{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) PreviewReplace(_ context.Context, _ string, _ string, _, _ bool) (restoreResult, error) {
	return restoreResult{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) StartReplace(_ context.Context, _ backupReplaceRequest) (backupReplaceJob, error) {
	return backupReplaceJob{}, errBackupEngineNotWired
}

func (localReadOnlyBackupUIController) ReplaceJob(_ context.Context, _ string) (backupReplaceJob, error) {
	return backupReplaceJob{}, errBackupEngineNotWired
}

func newDefaultBackupUIController() backupUIController {
	if defaultBackupUIControllerFactory != nil {
		if ctrl := defaultBackupUIControllerFactory(); ctrl != nil {
			return ctrl
		}
	}
	return localReadOnlyBackupUIController{}
}

func readLocalBackupSummary() string {
	root, err := bridgeHome()
	if err != nil {
		return "Not configured"
	}
	cfg, configured, err := readBackupConfig(root)
	if err != nil || !configured {
		return "Not configured"
	}
	st, _ := readBackupStatus(root)
	repoReady := st.LastState != "skipped_unmounted"
	return formatBackupSummary(&cfg, st, repoReady, "")
}

func formatBackupOverviewSummary(ov backupOverview) string {
	if job := ov.LatestRollback; job != nil && job.pending() {
		return rollbackTaskPhase(*job)
	}
	if !ov.Configured || ov.Config == nil {
		return "Not configured"
	}
	if job := ov.ActiveBackup; job != nil {
		return backupTaskStatus(*job)
	}
	return formatBackupSummary(ov.Config, ov.Status, ov.RepositoryReady, ov.RepositoryNotice)
}

func backupTaskStatus(job workspaceBackupJob) string {
	if job.AwaitingCredentials {
		return "Backup needs credentials"
	}
	if job.Phase == "queued" {
		return "Backup queued"
	}
	return "Backup in progress"
}

func backupTaskAction(job workspaceBackupJob) string {
	if job.AwaitingCredentials {
		return "Resume backup"
	}
	return "Wait for backup"
}

func formatBackupSummary(cfg *backupConfig, st backupStatus, repoReady bool, repoNotice string) string {
	if cfg == nil || strings.TrimSpace(cfg.Repository) == "" {
		return "Not configured"
	}
	if st.LastState == "skipped_unmounted" || (!repoReady && (!isRemoteBackupRepository(cfg.Repository) || strings.Contains(strings.ToLower(repoNotice), "unmount"))) {
		return "Drive unmounted"
	}
	if st.LastState == "error" {
		return "Last backup failed"
	}
	sched := "Manual"
	if cfg.ScheduleMinutes > 0 {
		sched = fmt.Sprintf("Every %dm", cfg.ScheduleMinutes)
	}
	if !cfg.WriteAuthorized {
		return "Auth pending · " + sched
	}
	if st.LastSuccessAt != nil && !st.LastSuccessAt.IsZero() {
		return sched + " · Last " + st.LastSuccessAt.Local().Format("15:04")
	}
	return sched + " · Ready"
}

const (
	backupModeMain         = "main"
	backupModeInit         = "init"
	backupModeWriter       = "writer"
	backupModeRollback     = "rollback"
	backupModeRollbackTask = "rollback-task"
	backupModeReplace      = "replace"
)

const (
	backupRowRepo        = 0
	backupRowSchedule    = 1
	backupRowAutoStop    = 2
	backupRowPreUpdate   = 3
	backupRowProjects    = 4
	backupRowCredentials = 5
	backupConfigRowCount = 6
)

const (
	initFieldRepo         = 0
	initFieldPassword     = 1
	initFieldPasswordFile = 2
	initFieldRcloneConfig = 3
	initFieldIncludeCreds = 4
	initFieldCount        = 5
)

var backupSchedulePresets = []int{0, 5, 15, 30, 60}

func formatBackupScheduleValue(minutes int) string {
	if minutes <= 0 {
		return "Manual"
	}
	return fmt.Sprintf("%dm", minutes)
}

func stepBackupSchedule(current, delta int) int {
	if idx := slices.Index(backupSchedulePresets, current); idx >= 0 {
		n := len(backupSchedulePresets)
		return backupSchedulePresets[(idx+delta+n)%n]
	}
	if delta > 0 {
		for _, v := range backupSchedulePresets {
			if v > current {
				return v
			}
		}
		return backupSchedulePresets[0]
	}
	for i := len(backupSchedulePresets) - 1; i >= 0; i-- {
		if backupSchedulePresets[i] < current {
			return backupSchedulePresets[i]
		}
	}
	return backupSchedulePresets[len(backupSchedulePresets)-1]
}

type backupInitForm struct {
	focus              int
	repoInput          textinput.Model
	passwordInput      textinput.Model
	passwordFileInput  textinput.Model
	rcloneConfigInput  textinput.Model
	includeCredentials bool
	errMsg             string
}

func newBackupInitForm() backupInitForm {
	mk := func(limit int, masked bool) textinput.Model {
		in := textinput.New()
		in.CharLimit = limit
		if masked {
			in.EchoMode = textinput.EchoPassword
			in.EchoCharacter = '•'
		}
		return in
	}
	return backupInitForm{
		repoInput:         mk(512, false),
		passwordInput:     mk(256, true),
		passwordFileInput: mk(512, false),
		rcloneConfigInput: mk(512, false),
	}
}

func (f *backupInitForm) focusField(idx int) tea.Cmd {
	if idx < 0 {
		idx = 0
	}
	if idx >= initFieldCount {
		idx = initFieldCount - 1
	}
	f.focus = idx
	f.repoInput.Blur()
	f.passwordInput.Blur()
	f.passwordFileInput.Blur()
	f.rcloneConfigInput.Blur()
	switch idx {
	case initFieldRepo:
		return f.repoInput.Focus()
	case initFieldPassword:
		return f.passwordInput.Focus()
	case initFieldPasswordFile:
		return f.passwordFileInput.Focus()
	case initFieldRcloneConfig:
		return f.rcloneConfigInput.Focus()
	default:
		return nil
	}
}

func (f *backupInitForm) clearSensitive() {
	f.passwordInput.SetValue("")
}

type backupRollbackState struct {
	snapshot           backupSnapshot
	replace            bool
	targetWorkspaceID  string
	projectMode        int
	overwriteConfirmed bool
	replaceJobID       string
	cursor             int
	overwriteProjects  bool
	stopRunning        bool
	previewGen         uint64
	previewLoading     bool
	preview            *restoreResult
	reviewed           backupPreviewKey
	previewErr         string
	errMsg             string
}

type backupPreviewKey struct {
	snapshotID        string
	overwriteProjects bool
	replace           bool
	projectMode       int
	targetWorkspaceID string
	generation        uint64
}

func (r backupRollbackState) previewKey() backupPreviewKey {
	id := r.snapshot.ID
	if id == "" {
		id = r.snapshot.ShortID
	}
	return backupPreviewKey{id, r.overwriteProjects, r.replace, r.projectMode, r.targetWorkspaceID, r.previewGen}
}

func (r backupRollbackState) previewReady() bool {
	return !r.previewLoading && r.previewErr == "" && r.preview != nil && r.reviewed == r.previewKey()
}

type backupSettingsState struct {
	ctrl             backupUIController
	gen              uint64
	mode             string
	cursor           int
	loaded           bool
	loadingOverview  bool
	loadingSnapshots bool
	busy             bool
	busyLabel        string
	overview         backupOverview
	hasConfig        bool
	savedCfg         backupConfig
	draftCfg         backupConfig
	snapshots        []backupSnapshot
	snapshotsErr     string
	unsavedWarn      bool
	notice           string
	noticeErr        bool
	initForm         backupInitForm
	writer           backupWriterState
	rollback         backupRollbackState
	rollbackTask     backupRollbackTaskState
	mainScroll       int
}

type backupWriterState struct {
	repository   string
	review       *backupWriterReview
	returnMode   string
	returnScroll int
	previewGen   uint64
	message      string
}

func newBackupSettingsState(ctrl backupUIController) backupSettingsState {
	if ctrl == nil {
		ctrl = newDefaultBackupUIController()
	}
	return backupSettingsState{
		ctrl:     ctrl,
		mode:     backupModeMain,
		draftCfg: defaultBackupConfig(),
		savedCfg: defaultBackupConfig(),
		initForm: newBackupInitForm(),
	}
}

func (b backupSettingsState) hasUnsaved() bool {
	if !b.hasConfig {
		return false
	}
	return b.draftCfg.ScheduleMinutes != b.savedCfg.ScheduleMinutes ||
		b.draftCfg.AutoOnStop != b.savedCfg.AutoOnStop ||
		b.draftCfg.AutoPreUpdate != b.savedCfg.AutoPreUpdate ||
		b.draftCfg.IncludeProjects != b.savedCfg.IncludeProjects ||
		b.draftCfg.IncludeCredentials != b.savedCfg.IncludeCredentials
}

func (b backupSettingsState) writerPending() bool {
	cfg := b.overview.Config
	return cfg != nil && (!cfg.WriteAuthorized ||
		cfg.WriterWorkspaceID != "" && b.overview.WorkspaceID != "" && cfg.WriterWorkspaceID != b.overview.WorkspaceID)
}

func (b backupSettingsState) configRowModified(row int) bool {
	if !b.hasConfig {
		return false
	}
	switch row {
	case backupRowSchedule:
		return b.draftCfg.ScheduleMinutes != b.savedCfg.ScheduleMinutes
	case backupRowAutoStop:
		return b.draftCfg.AutoOnStop != b.savedCfg.AutoOnStop
	case backupRowPreUpdate:
		return b.draftCfg.AutoPreUpdate != b.savedCfg.AutoPreUpdate
	case backupRowProjects:
		return b.draftCfg.IncludeProjects != b.savedCfg.IncludeProjects
	case backupRowCredentials:
		return b.draftCfg.IncludeCredentials != b.savedCfg.IncludeCredentials
	default:
		return false
	}
}

func (b backupSettingsState) selectionChanged(other backupSettingsState) bool {
	return b.mode != other.mode ||
		b.cursor != other.cursor ||
		b.initForm.focus != other.initForm.focus ||
		b.rollback.cursor != other.rollback.cursor ||
		b.rollback.preview != other.rollback.preview ||
		b.rollback.previewErr != other.rollback.previewErr
}

func (b backupSettingsState) focusableMainRows() []int {
	rows := []int{backupRowRepo}
	if b.hasConfig {
		rows = append(rows, backupRowSchedule, backupRowAutoStop, backupRowPreUpdate, backupRowProjects, backupRowCredentials)
	}
	for i := range b.snapshots {
		rows = append(rows, backupConfigRowCount+i)
	}
	return rows
}

func (b *backupSettingsState) clampMainCursor() {
	rows := b.focusableMainRows()
	if len(rows) == 0 {
		b.cursor = backupRowRepo
		return
	}
	if slices.Contains(rows, b.cursor) {
		return
	}
	b.cursor = rows[0]
}

// Async messages for the Snapshots & backup subpage.
type backupOverviewLoadedMsg struct {
	gen      uint64
	overview backupOverview
	err      error
}

type backupSnapshotsLoadedMsg struct {
	gen       uint64
	snapshots []backupSnapshot
	err       error
}

type backupInitDoneMsg struct {
	gen uint64
	cfg backupConfig
	err error
}

type backupConfigSavedMsg struct {
	gen uint64
	cfg backupConfig
	err error
}

type backupRunDoneMsg struct {
	gen    uint64
	result backupRunResult
	err    error
}

type backupTaskMsg struct {
	gen         uint64
	operationID string
	job         workspaceBackupJob
	err         error
}

type backupWriterPreviewDoneMsg struct {
	gen    uint64
	review backupWriterReview
	err    error
}

type backupPreviewDoneMsg struct {
	gen    uint64
	key    backupPreviewKey
	result restoreResult
	err    error
}

type backupRollbackStartedMsg struct {
	gen uint64
	job freshRestoreJobStatus
	err error
}

type backupReplaceStartedMsg struct {
	gen uint64
	job backupReplaceJob
	err error
}

type backupReplaceJobMsg struct {
	gen   uint64
	jobID string
	job   backupReplaceJob
	err   error
}

func isBackupAsyncMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case backupOverviewLoadedMsg,
		backupSnapshotsLoadedMsg,
		backupInitDoneMsg,
		backupConfigSavedMsg,
		backupRunDoneMsg,
		backupTaskMsg,
		backupWriterPreviewDoneMsg,
		backupPreviewDoneMsg,
		backupRollbackStartedMsg,
		backupRollbackTaskMsg,
		backupReplaceStartedMsg,
		backupReplaceJobMsg:
		return true
	default:
		return false
	}
}

func (m settingsModel) backupCapturesKeys() bool {
	return m.backupOpen && !m.help && !m.details &&
		(m.backup.mode == backupModeInit && m.backup.initForm.focus != initFieldIncludeCreds ||
			m.backup.mode == backupModeRollbackTask && m.backup.rollbackTask.job.AwaitingCredentials)
}

func (m settingsModel) backupCapturesTab() bool {
	return m.backupOpen && !m.help && !m.details && m.backup.mode == backupModeInit
}

func (m settingsModel) backupController() backupUIController {
	if m.backup.ctrl != nil {
		return m.backup.ctrl
	}
	return newDefaultBackupUIController()
}

func (m settingsModel) openBackupSubpage() (settingsModel, tea.Cmd) {
	if m.backup.ctrl == nil {
		m.backup.ctrl = newDefaultBackupUIController()
	}
	m.backupOpen = true
	m.backup.mode = backupModeMain
	m.backup.unsavedWarn = false
	m.backup.notice = ""
	m.backup.noticeErr = false
	m.backup.snapshotsErr = ""
	m.overviewScroll, m.scroll = m.scroll, 0
	m.unsavedWarn = false
	return m.startBackupRefresh(false)
}

func (m settingsModel) startBackupRefresh(keepNotice bool) (settingsModel, tea.Cmd) {
	m.backup.gen++
	gen := m.backup.gen
	m.backup.loadingOverview = true
	m.backup.loadingSnapshots = true
	m.backup.snapshotsErr = ""
	if !keepNotice {
		m.backup.notice = ""
		m.backup.noticeErr = false
	}
	ctrl := m.backupController()
	loadOverview := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ov, err := ctrl.Overview(ctx)
		return backupOverviewLoadedMsg{gen: gen, overview: ov, err: err}
	}
	loadSnapshots := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		snaps, err := ctrl.ListSnapshots(ctx, backupListOptions{Limit: 20})
		return backupSnapshotsLoadedMsg{gen: gen, snapshots: snaps, err: err}
	}
	return m, tea.Batch(loadOverview, loadSnapshots)
}

func (m settingsModel) handleBackupMsg(msg tea.Msg) (settingsModel, tea.Cmd) {
	switch v := msg.(type) {
	case backupOverviewLoadedMsg:
		if v.gen != m.backup.gen {
			return m, nil
		}
		m.backup.loadingOverview = false
		if v.err != nil {
			m.backup.notice = v.err.Error()
			m.backup.noticeErr = true
			return m, nil
		}
		m.backup.loaded = true
		m.backup.overview = v.overview
		m.backupSummary = formatBackupOverviewSummary(v.overview)
		if v.overview.Configured && v.overview.Config != nil {
			wasUnsaved := m.backup.hasUnsaved()
			m.backup.hasConfig = true
			m.backup.savedCfg = *v.overview.Config
			if !wasUnsaved {
				m.backup.draftCfg = *v.overview.Config
			}
		} else {
			m.backup.hasConfig = false
			m.backup.savedCfg = defaultBackupConfig()
			m.backup.draftCfg = defaultBackupConfig()
		}
		m.backup.clampMainCursor()
		var polls []tea.Cmd
		if job := m.trackedRollbackTask(); job != nil && job.pending() {
			polls = append(polls, m.pollRollbackTask(job.JobID))
		}
		if job := v.overview.LatestReplacement; job != nil {
			if m.backup.notice == "" || job.Status == backupReplaceJobRunning {
				m.backup.notice, m.backup.noticeErr = replacementNotice(*job)
			}
			if job.Status == backupReplaceJobRunning {
				m.backup.rollback.replaceJobID = job.Request.JobID
				polls = append(polls, m.pollBackupReplaceJob(job.Request.JobID, m.backup.gen))
			}
		}
		if job := v.overview.ActiveBackup; job != nil {
			polls = append(polls, m.pollBackupTask(job.OperationID, v.gen))
		}
		return m, tea.Batch(polls...)

	case backupTaskMsg:
		active := m.backup.overview.ActiveBackup
		if v.gen != m.backup.gen || active == nil || active.OperationID != v.operationID {
			return m, nil
		}
		if v.err != nil {
			return m, m.pollBackupTask(v.operationID, v.gen)
		}
		if v.job.unfinished() {
			m.backup.overview.ActiveBackup = &v.job
			m.backupSummary = formatBackupOverviewSummary(m.backup.overview)
			return m, m.pollBackupTask(v.operationID, v.gen)
		}
		m.backup.overview.ActiveBackup = nil
		if m.backup.mode == backupModeMain && !m.backup.busy {
			if v.job.Error == "" && v.job.Result != nil {
				return m.handleBackupMsg(backupRunDoneMsg{gen: v.gen, result: *v.job.Result})
			}
			m.backup.notice, m.backup.noticeErr = v.job.Error, v.job.Error != ""
			return m.startBackupRefresh(true)
		}
		return m, nil

	case backupSnapshotsLoadedMsg:
		if v.gen != m.backup.gen {
			return m, nil
		}
		m.backup.loadingSnapshots = false
		if v.err != nil {
			m.backup.snapshotsErr = v.err.Error()
			m.backup.snapshots = nil
		} else {
			m.backup.snapshotsErr = ""
			m.backup.snapshots = append([]backupSnapshot(nil), v.snapshots...)
		}
		m.backup.clampMainCursor()
		return m, nil

	case backupInitDoneMsg:
		if v.gen != m.backup.gen {
			return m, nil
		}
		m.backup.busy = false
		m.backup.busyLabel = ""
		if v.err != nil {
			var reviewErr *backupWriterReviewRequired
			if errors.As(v.err, &reviewErr) {
				return m.showBackupWriterReview(reviewErr.review), nil
			}
			if m.backup.mode == backupModeWriter {
				m = m.leaveBackupWriterReview()
			}
			m.backup.initForm.errMsg = v.err.Error()
			return m, nil
		}
		m.backup.initForm.clearSensitive()
		m.backup.initForm.errMsg = ""
		cfgCopy := v.cfg
		m.backup.hasConfig = true
		m.backup.savedCfg = v.cfg
		m.backup.draftCfg = v.cfg
		m.backup.overview.Configured = true
		m.backup.overview.Config = &cfgCopy
		m.backup.overview.RepositoryReady = true
		m.backup.loaded = true
		m.backupSummary = formatBackupOverviewSummary(m.backup.overview)
		claimed := m.backup.mode == backupModeWriter
		if claimed {
			m = m.leaveBackupWriterReview()
		}
		m.backup.mode = backupModeMain
		m.backup.unsavedWarn = false
		m.backup.notice = "Backup repository initialized."
		if claimed {
			m.backup.notice = "This workspace can now write backups."
		}
		m.backup.noticeErr = false
		m.scroll = 0
		return m.startBackupRefresh(true)

	case backupConfigSavedMsg:
		if v.gen != m.backup.gen {
			return m, nil
		}
		m.backup.busy = false
		m.backup.busyLabel = ""
		if v.err != nil {
			m.backup.notice = v.err.Error()
			m.backup.noticeErr = true
			return m, nil
		}
		cfgCopy := v.cfg
		m.backup.hasConfig = true
		m.backup.savedCfg = v.cfg
		m.backup.draftCfg = v.cfg
		m.backup.overview.Configured = true
		m.backup.overview.Config = &cfgCopy
		m.backup.loaded = true
		m.backupSummary = formatBackupOverviewSummary(m.backup.overview)
		m.backup.unsavedWarn = false
		m.backup.notice = "Backup settings saved."
		m.backup.noticeErr = false
		return m, nil

	case backupRunDoneMsg:
		if v.gen != m.backup.gen {
			return m, nil
		}
		m.backup.busy = false
		m.backup.busyLabel = ""
		if v.err != nil {
			var reviewErr *backupWriterReviewRequired
			if errors.As(v.err, &reviewErr) {
				return m.showBackupWriterReview(reviewErr.review), nil
			}
			if m.backup.mode == backupModeWriter {
				m = m.leaveBackupWriterReview()
			} else if errors.Is(v.err, errBackupWriteNotAllowed) {
				return m.previewBackupWriter()
			}
			m.backup.notice = "Backup failed: " + v.err.Error()
			m.backup.noticeErr = true
			return m, nil
		}
		if v.result.Skipped {
			reason := strings.TrimSpace(v.result.SkipReason)
			if reason == "" {
				reason = "skipped"
			}
			m.backup.notice = "Backup skipped: " + reason
			m.backup.noticeErr = false
		} else {
			id := shortBackupID(v.result.ShortID, v.result.SnapshotID)
			if id != "" {
				m.backup.notice = fmt.Sprintf("Snapshot %s created (%d files).", id, v.result.FilesTotal)
			} else {
				m.backup.notice = "Snapshot created."
			}
			m.backup.noticeErr = false
		}
		if m.backup.mode == backupModeWriter {
			m = m.leaveBackupWriterReview()
		}
		return m.startBackupRefresh(true)

	case backupWriterPreviewDoneMsg:
		if m.backup.mode != backupModeWriter || v.gen != m.backup.writer.previewGen {
			return m, nil
		}
		if v.err != nil {
			m.backup.writer.message = v.err.Error()
			return m, nil
		}
		return m.showBackupWriterReview(v.review), nil

	case backupPreviewDoneMsg:
		if v.gen != m.backup.gen || (m.backup.mode != backupModeRollback && m.backup.mode != backupModeReplace) || v.key != m.backup.rollback.previewKey() {
			return m, nil
		}
		m.backup.rollback.previewLoading = false
		if v.err != nil {
			m.backup.rollback.previewErr = v.err.Error()
			return m, nil
		}
		if v.key.snapshotID == "" || !strings.HasPrefix(v.result.SnapshotID, v.key.snapshotID) {
			m.backup.rollback.previewErr = "Snapshot preview returned a different snapshot."
			return m, nil
		}
		if v.key.replace && (v.result.Mode != restoreReplace || v.result.SourceWorkspaceID != m.backup.rollback.snapshot.WorkspaceID ||
			v.result.TargetWorkspaceID != m.backup.rollback.targetWorkspaceID) {
			m.backup.rollback.previewErr = "Workspace identities changed while previewing; return to the snapshot list and retry."
			return m, nil
		}
		resCopy := v.result
		m.backup.rollback.preview = &resCopy
		m.backup.rollback.reviewed = v.key
		m.backup.rollback.previewErr = ""
		return m, nil

	case backupRollbackStartedMsg:
		if v.gen != m.backup.gen {
			return m, nil
		}
		m.backup.busy = false
		m.backup.busyLabel = ""
		if v.err != nil {
			m.backup.rollback.errMsg = v.err.Error()
			return m, nil
		}
		if v.job.JobID != "" {
			m.backup.overview.LatestRollback = &v.job
			m.backupSummary = formatBackupOverviewSummary(m.backup.overview)
			next, focus := m.openRollbackTask(v.job)
			return next, tea.Batch(focus, next.pollRollbackTask(v.job.JobID))
		}
		m.backup.mode = backupModeMain
		m.scroll = m.backup.mainScroll
		m.backup.notice, m.backup.noticeErr = rollbackTaskOutcome(v.job)
		return m.startBackupRefresh(true)

	case backupRollbackTaskMsg:
		return m.handleRollbackTask(v)

	case backupReplaceStartedMsg:
		if v.gen != m.backup.gen {
			return m, nil
		}
		if v.err != nil {
			m.backup.busy = false
			m.backup.busyLabel = ""
			m.backup.rollback.errMsg = v.err.Error()
			return m, nil
		}
		m.backup.rollback.replaceJobID = v.job.Request.JobID
		if v.job.Status != backupReplaceJobRunning {
			return m.finishBackupReplaceJob(v.job)
		}
		return m, m.pollBackupReplaceJob(v.job.Request.JobID, v.gen)

	case backupReplaceJobMsg:
		if v.gen != m.backup.gen || v.jobID != m.backup.rollback.replaceJobID {
			return m, nil
		}
		if v.err != nil {
			m.backup.busy = false
			m.backup.busyLabel = ""
			m.backup.notice = v.err.Error()
			m.backup.noticeErr = true
			return m, nil
		}
		if v.job.Status == backupReplaceJobRunning {
			return m, m.pollBackupReplaceJob(v.job.Request.JobID, v.gen)
		}
		return m.finishBackupReplaceJob(v.job)
	}
	return m, nil
}

func (m settingsModel) finishBackupReplaceJob(job backupReplaceJob) (settingsModel, tea.Cmd) {
	m.backup.busy = false
	m.backup.busyLabel = ""
	m.backup.rollback.replaceJobID = ""
	m.backup.mode = backupModeMain
	m.scroll = m.backup.mainScroll
	m.backup.notice, m.backup.noticeErr = replacementNotice(job)
	return m.startBackupRefresh(true)
}

func (m settingsModel) updateBackupSubpage(v tea.KeyPressMsg) (settingsModel, tea.Cmd) {
	if m.backup.busy {
		return m, nil
	}
	switch m.backup.mode {
	case backupModeInit:
		return m.updateBackupInitKey(v)
	case backupModeWriter:
		return m.updateBackupWriterKey(v)
	case backupModeRollback:
		return m.updateBackupRollbackKey(v)
	case backupModeRollbackTask:
		return m.updateRollbackTask(v)
	case backupModeReplace:
		return m.updateBackupReplaceKey(v)
	default:
		return m.updateBackupMainKey(v)
	}
}

func (m settingsModel) updateBackupMainKey(v tea.KeyPressMsg) (settingsModel, tea.Cmd) {
	key := v.String()
	switch key {
	case "?":
		m.help = true
		m.scroll = 0
		return m, nil
	case "i":
		m.details = true
		m.scroll = 0
		return m, nil
	case "esc", "q":
		if m.backup.hasUnsaved() && !m.backup.unsavedWarn {
			m.backup.unsavedWarn = true
			m.backup.notice = "Unsaved backup changes — press ^S to save, or Esc again to discard."
			m.backup.noticeErr = false
			return m, nil
		}
		m.backup.draftCfg = m.backup.savedCfg
		m.backup.unsavedWarn = false
		m.backup.gen++ // invalidate in-flight read-only loads
		m.backup.loadingOverview = false
		m.backup.loadingSnapshots = false
		m.backupOpen = false
		m.scroll = m.overviewScroll
		return m, nil
	case "up", "down":
		rows := m.backup.focusableMainRows()
		if len(rows) > 0 {
			delta := 1
			if key == "up" {
				delta = -1
			}
			at := slices.Index(rows, m.backup.cursor)
			if at < 0 {
				m.backup.cursor = rows[0]
			} else {
				m.backup.cursor = rows[(at+delta+len(rows))%len(rows)]
			}
		}
		m.backup.unsavedWarn = false
		return m, nil
	case "pgup", "pgdown":
		rows := m.backup.focusableMainRows()
		if len(rows) > 0 {
			at := max(0, slices.Index(rows, m.backup.cursor))
			step := max(1, m.height-6)
			if key == "pgup" {
				m.backup.cursor = rows[max(0, at-step)]
			} else {
				m.backup.cursor = rows[min(len(rows)-1, at+step)]
			}
		}
		m.backup.unsavedWarn = false
		return m, nil
	case "left", "right":
		delta := 1
		if key == "left" {
			delta = -1
		}
		if m.backup.hasConfig && m.backup.cursor >= backupRowSchedule && m.backup.cursor < backupConfigRowCount {
			m.stepBackupConfigRow(m.backup.cursor, delta)
			m.backup.unsavedWarn = false
		}
		return m, nil
	case "space":
		if m.backup.hasConfig && m.backup.cursor >= backupRowSchedule && m.backup.cursor < backupConfigRowCount {
			m.stepBackupConfigRow(m.backup.cursor, 1)
			m.backup.unsavedWarn = false
		}
		return m, nil
	case "c":
		return m.openBackupInitDialog()
	case "r":
		m.backup.unsavedWarn = false
		return m.startBackupRefresh(false)
	case "b":
		return m.triggerBackupRunNow()
	case "u":
		if job := m.backup.overview.LatestRollback; job != nil {
			return m.openRollbackTask(*job)
		}
	case "ctrl+s":
		return m.triggerBackupSaveConfig()
	case "enter":
		if m.backup.cursor == backupRowRepo {
			return m.openBackupInitDialog()
		}
		if m.backup.hasConfig && m.backup.cursor >= backupRowSchedule && m.backup.cursor < backupConfigRowCount {
			m.stepBackupConfigRow(m.backup.cursor, 1)
			m.backup.unsavedWarn = false
			return m, nil
		}
		snapIdx := m.backup.cursor - backupConfigRowCount
		if snapIdx >= 0 && snapIdx < len(m.backup.snapshots) {
			return m.openBackupRollbackView(m.backup.snapshots[snapIdx])
		}
	case "w":
		snapIdx := m.backup.cursor - backupConfigRowCount
		if snapIdx >= 0 && snapIdx < len(m.backup.snapshots) && m.backupCanReplace(m.backup.snapshots[snapIdx]) {
			return m.openBackupReplaceView(m.backup.snapshots[snapIdx])
		}
	}
	return m, nil
}

func (m *settingsModel) stepBackupConfigRow(row, delta int) {
	switch row {
	case backupRowSchedule:
		m.backup.draftCfg.ScheduleMinutes = stepBackupSchedule(m.backup.draftCfg.ScheduleMinutes, delta)
	case backupRowAutoStop:
		m.backup.draftCfg.AutoOnStop = !m.backup.draftCfg.AutoOnStop
	case backupRowPreUpdate:
		m.backup.draftCfg.AutoPreUpdate = !m.backup.draftCfg.AutoPreUpdate
	case backupRowProjects:
		m.backup.draftCfg.IncludeProjects = !m.backup.draftCfg.IncludeProjects
	case backupRowCredentials:
		m.backup.draftCfg.IncludeCredentials = !m.backup.draftCfg.IncludeCredentials
	}
	m.backup.notice = ""
	m.backup.noticeErr = false
}

func (m *settingsModel) setBackupConfigSegment(row, seg int) {
	switch row {
	case backupRowSchedule:
		if seg >= 0 && seg < len(backupSchedulePresets) {
			m.backup.draftCfg.ScheduleMinutes = backupSchedulePresets[seg]
		}
	case backupRowAutoStop:
		m.backup.draftCfg.AutoOnStop = seg == 0
	case backupRowPreUpdate:
		m.backup.draftCfg.AutoPreUpdate = seg == 0
	case backupRowProjects:
		m.backup.draftCfg.IncludeProjects = seg == 0
	case backupRowCredentials:
		m.backup.draftCfg.IncludeCredentials = seg == 1
	}
	m.backup.unsavedWarn = false
	m.backup.notice = ""
	m.backup.noticeErr = false
}

func (m settingsModel) triggerBackupSaveConfig() (settingsModel, tea.Cmd) {
	if !m.backup.hasConfig {
		m.backup.notice = "Configure a backup repository first (press c)."
		m.backup.noticeErr = true
		return m, nil
	}
	if !m.backup.hasUnsaved() {
		m.backup.notice = "No unsaved backup changes."
		m.backup.noticeErr = false
		return m, nil
	}
	cfg := m.backup.draftCfg
	if cfg.Version == 0 {
		cfg.Version = backupConfigVersion
	}
	if err := validateBackupConfig(cfg); err != nil {
		m.backup.notice = err.Error()
		m.backup.noticeErr = true
		return m, nil
	}
	m.backup.busy = true
	m.backup.busyLabel = "Saving backup settings…"
	m.backup.unsavedWarn = false
	gen := m.backup.gen
	ctrl := m.backupController()
	return m, func() tea.Msg {
		saved, err := ctrl.SaveConfig(cfg)
		return backupConfigSavedMsg{gen: gen, cfg: saved, err: err}
	}
}

func (m settingsModel) triggerBackupRunNow() (settingsModel, tea.Cmd) {
	if !m.backup.overview.Configured || !m.backup.hasConfig {
		m.backup.notice = "Configure a backup repository first (press c)."
		m.backup.noticeErr = true
		return m, nil
	}
	if job := m.backup.overview.ActiveBackup; job != nil {
		ctrl := m.backupController()
		return m.runBackupAction("Waiting for backup…", func(ctx context.Context) (backupRunResult, error) {
			return ctrl.ResumeBackup(ctx, job.OperationID)
		})
	}
	if m.backup.writerPending() {
		return m.previewBackupWriter()
	}
	return m.runBackupNow(nil)
}

func (m settingsModel) runBackupNow(review *backupWriterReview) (settingsModel, tea.Cmd) {
	ctrl := m.backupController()
	return m.runBackupAction("Running backup snapshot…", func(ctx context.Context) (backupRunResult, error) {
		return ctrl.RunNow(ctx, review)
	})
}

func (m settingsModel) runBackupAction(label string, run func(context.Context) (backupRunResult, error)) (settingsModel, tea.Cmd) {
	m.backup.busy = true
	m.backup.busyLabel = label
	m.backup.unsavedWarn = false
	m.backup.notice = ""
	m.backup.noticeErr = false
	gen := m.backup.gen
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		res, err := run(ctx)
		return backupRunDoneMsg{gen: gen, result: res, err: err}
	}
}

func (m settingsModel) pollBackupTask(operationID string, gen uint64) tea.Cmd {
	ctrl := m.backupController()
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		job, err := ctrl.BackupTask(ctx, operationID)
		return backupTaskMsg{gen: gen, operationID: operationID, job: job, err: err}
	})
}

func (m settingsModel) openBackupWriterReview(repo string) settingsModel {
	m.backup.writer = backupWriterState{
		repository: repo, returnMode: m.backup.mode, returnScroll: m.scroll,
		previewGen: m.backup.writer.previewGen + 1,
	}
	m.backup.mode = backupModeWriter
	m.scroll = 0
	return m
}

func (m settingsModel) previewBackupWriter() (settingsModel, tea.Cmd) {
	repo := m.backup.savedCfg.Repository
	m = m.openBackupWriterReview(repo)
	gen := m.backup.writer.previewGen
	ctrl := m.backupController()
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		review, err := reviewBackupWriter(ctx, ctrl, repo)
		return backupWriterPreviewDoneMsg{gen: gen, review: review, err: err}
	}
}

func reviewBackupWriter(ctx context.Context, ctrl backupUIController, repo string) (backupWriterReview, error) {
	snapshots, err := ctrl.ListSnapshots(ctx, backupListOptions{Repository: repo, Limit: 1})
	review := backupWriterReview{Repository: repo}
	if len(snapshots) > 0 {
		review.Latest = snapshots[0]
	}
	return review, err
}

func (m settingsModel) showBackupWriterReview(review backupWriterReview) settingsModel {
	if m.backup.mode != backupModeWriter {
		m = m.openBackupWriterReview(review.Repository)
	} else if m.backup.writer.review != nil {
		m.backup.writer.message = "Latest backup changed. Review it again."
	}
	m.backup.writer.review = &review
	m.scroll = 0
	return m
}

func (m settingsModel) leaveBackupWriterReview() settingsModel {
	writer := m.backup.writer
	m.backup.mode, m.scroll = writer.returnMode, writer.returnScroll
	m.backup.writer = backupWriterState{previewGen: writer.previewGen}
	return m
}

func (m settingsModel) updateBackupWriterKey(v tea.KeyPressMsg) (settingsModel, tea.Cmd) {
	switch v.String() {
	case "esc", "q":
		return m.leaveBackupWriterReview(), nil
	case "y":
		if m.backup.writer.review == nil {
			return m, nil
		}
		if m.backup.writer.returnMode == backupModeInit {
			return m.submitBackupInitForm()
		}
		return m.runBackupNow(m.backup.writer.review)
	case "up":
		m.scroll--
	case "down":
		m.scroll++
	case "pgup":
		m.scroll -= max(1, m.height/2)
	case "pgdown":
		m.scroll += max(1, m.height/2)
	}
	return m, nil
}

func (m settingsModel) openBackupInitDialog() (settingsModel, tea.Cmd) {
	form := newBackupInitForm()
	if m.backup.hasConfig {
		form.repoInput.SetValue(m.backup.draftCfg.Repository)
		form.repoInput.CursorEnd()
		form.passwordFileInput.SetValue(m.backup.draftCfg.PasswordFile)
		form.passwordFileInput.CursorEnd()
		form.rcloneConfigInput.SetValue(m.backup.draftCfg.RcloneConfig)
		form.rcloneConfigInput.CursorEnd()
		form.includeCredentials = m.backup.draftCfg.IncludeCredentials
	}
	cmd := form.focusField(initFieldRepo)
	m.backup.initForm = form
	m.backup.mainScroll = m.scroll
	m.backup.mode = backupModeInit
	m.backup.unsavedWarn = false
	m.scroll = 0
	return m, cmd
}

func (m settingsModel) updateBackupInitKey(v tea.Msg) (settingsModel, tea.Cmd) {
	key, _ := textInputKey(v)
	switch key {
	case "esc":
		m.backup.initForm.clearSensitive()
		m.backup.initForm.errMsg = ""
		m.backup.mode = backupModeMain
		m.scroll = m.backup.mainScroll
		return m, nil
	case "up", "shift+tab":
		next := (m.backup.initForm.focus - 1 + initFieldCount) % initFieldCount
		cmd := m.backup.initForm.focusField(next)
		return m, cmd
	case "down", "tab":
		next := (m.backup.initForm.focus + 1) % initFieldCount
		cmd := m.backup.initForm.focusField(next)
		return m, cmd
	case "ctrl+s", "enter":
		return m.submitBackupInitForm()
	}
	if m.backup.initForm.focus == initFieldIncludeCreds {
		switch key {
		case "left", "right", "space", "h", "l":
			m.backup.initForm.includeCredentials = !m.backup.initForm.includeCredentials
			m.backup.initForm.errMsg = ""
			return m, nil
		}
		return m, nil
	}
	var cmd tea.Cmd
	switch m.backup.initForm.focus {
	case initFieldRepo:
		m.backup.initForm.repoInput, cmd = m.backup.initForm.repoInput.Update(v)
	case initFieldPassword:
		m.backup.initForm.passwordInput, cmd = m.backup.initForm.passwordInput.Update(v)
	case initFieldPasswordFile:
		m.backup.initForm.passwordFileInput, cmd = m.backup.initForm.passwordFileInput.Update(v)
	case initFieldRcloneConfig:
		m.backup.initForm.rcloneConfigInput, cmd = m.backup.initForm.rcloneConfigInput.Update(v)
	}
	m.backup.initForm.errMsg = ""
	return m, cmd
}

func (m settingsModel) submitBackupInitForm() (settingsModel, tea.Cmd) {
	repo := strings.TrimSpace(m.backup.initForm.repoInput.Value())
	pw := m.backup.initForm.passwordInput.Value()
	pwFile := strings.TrimSpace(m.backup.initForm.passwordFileInput.Value())
	rcloneCfg := strings.TrimSpace(m.backup.initForm.rcloneConfigInput.Value())

	if err := validateBackupRepositoryURI(repo); err != nil {
		m.backup.initForm.errMsg = err.Error()
		cmd := m.backup.initForm.focusField(initFieldRepo)
		return m, cmd
	}
	if pwFile != "" && (!filepath.IsAbs(pwFile) || filepath.Clean(pwFile) != pwFile) {
		m.backup.initForm.errMsg = "Password file path must be a clean absolute path."
		cmd := m.backup.initForm.focusField(initFieldPasswordFile)
		return m, cmd
	}
	if rcloneCfg != "" && (!filepath.IsAbs(rcloneCfg) || filepath.Clean(rcloneCfg) != rcloneCfg) {
		m.backup.initForm.errMsg = "Rclone config path must be a clean absolute path."
		cmd := m.backup.initForm.focusField(initFieldRcloneConfig)
		return m, cmd
	}
	if pwFile == "" && strings.TrimSpace(pw) == "" && !m.backup.overview.HasManagedRepoKey {
		m.backup.initForm.errMsg = "Enter a repository password or provide a password file path."
		cmd := m.backup.initForm.focusField(initFieldPassword)
		return m, cmd
	}

	includeProjects := true
	scheduleMinutes := 0
	if m.backup.hasConfig {
		includeProjects = m.backup.draftCfg.IncludeProjects
		scheduleMinutes = m.backup.draftCfg.ScheduleMinutes
	}
	var pwBytes []byte
	if pw != "" {
		pwBytes = []byte(pw)
	}
	req := backupInitRequest{
		Repository:         repo,
		PasswordFile:       pwFile,
		PasswordFromStdin:  pwBytes,
		RcloneConfig:       rcloneCfg,
		ScheduleMinutes:    scheduleMinutes,
		IncludeCredentials: m.backup.initForm.includeCredentials,
		IncludeProjects:    &includeProjects,
	}
	if m.backup.mode == backupModeWriter {
		req.writerReview = m.backup.writer.review
		req.AllowNewWriter = req.writerReview != nil
	}
	m.backup.initForm.errMsg = ""
	m.backup.busy = true
	m.backup.busyLabel = "Initializing backup repository…"
	gen := m.backup.gen
	ctrl := m.backupController()
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cfg, err := ctrl.Init(ctx, req)
		return backupInitDoneMsg{gen: gen, cfg: cfg, err: err}
	}
}

func (m settingsModel) openBackupRollbackView(snap backupSnapshot) (settingsModel, tea.Cmd) {
	m.backup.mainScroll = m.scroll
	m.backup.mode = backupModeRollback
	m.backup.unsavedWarn = false
	m.backup.rollback = backupRollbackState{
		snapshot:          snap,
		cursor:            0,
		overwriteProjects: false,
		stopRunning:       false,
		previewGen:        m.backup.rollback.previewGen,
	}
	m.scroll = 0
	return m.startRollbackPreview()
}

func (m settingsModel) backupCanReplace(snapshot backupSnapshot) bool {
	current := m.backup.overview.WorkspaceID
	return validID(snapshot.WorkspaceID) && validID(current) && snapshot.WorkspaceID != current
}

func (m settingsModel) openBackupReplaceView(snapshot backupSnapshot) (settingsModel, tea.Cmd) {
	m.backup.mainScroll = m.scroll
	m.backup.mode = backupModeReplace
	m.backup.unsavedWarn = false
	m.backup.rollback = backupRollbackState{
		snapshot: snapshot, replace: true, targetWorkspaceID: m.backup.overview.WorkspaceID, cursor: 1,
		projectMode: 1, previewGen: m.backup.rollback.previewGen,
	}
	m.scroll = 0
	return m.startRollbackPreview()
}

func (m settingsModel) startRollbackPreview() (settingsModel, tea.Cmd) {
	m.backup.rollback.previewGen++
	m.backup.rollback.previewLoading = true
	m.backup.rollback.preview = nil
	m.backup.rollback.reviewed = backupPreviewKey{}
	m.backup.rollback.previewErr = ""
	m.backup.rollback.errMsg = ""
	gen := m.backup.gen
	key := m.backup.rollback.previewKey()
	ctrl := m.backupController()
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var res restoreResult
		var err error
		if key.replace {
			projectMode := key.projectMode
			res, err = ctrl.PreviewReplace(ctx, key.snapshotID, key.targetWorkspaceID, projectMode == 1, projectMode == 2)
		} else {
			res, err = ctrl.PreviewRestore(ctx, key.snapshotID, key.overwriteProjects)
		}
		return backupPreviewDoneMsg{gen: gen, key: key, result: res, err: err}
	}
}

func (m settingsModel) updateBackupRollbackKey(v tea.KeyPressMsg) (settingsModel, tea.Cmd) {
	key := v.String()
	switch key {
	case "?":
		m.help = true
		m.scroll = 0
		return m, nil
	case "i":
		m.details = true
		m.scroll = 0
		return m, nil
	case "esc", "q":
		m.backup.mode = backupModeMain
		m.backup.rollback.errMsg = ""
		m.scroll = m.backup.mainScroll
		return m, nil
	case "1":
		m.backup.rollback.cursor = 0
		if m.backup.rollback.overwriteProjects {
			m.backup.rollback.overwriteProjects = false
			return m.startRollbackPreview()
		}
		return m, nil
	case "2":
		m.backup.rollback.cursor = 1
		if !m.backup.rollback.overwriteProjects {
			m.backup.rollback.overwriteProjects = true
			return m.startRollbackPreview()
		}
		return m, nil
	case "x":
		m.backup.rollback.stopRunning = !m.backup.rollback.stopRunning
		m.backup.rollback.errMsg = ""
		return m, nil
	case "r":
		return m.startRollbackPreview()
	case "up", "down":
		delta := 1
		if key == "up" {
			delta = -1
		}
		m.backup.rollback.cursor = (m.backup.rollback.cursor + delta + 3) % 3
		return m, nil
	case "space":
		switch m.backup.rollback.cursor {
		case 0:
			if m.backup.rollback.overwriteProjects {
				m.backup.rollback.overwriteProjects = false
				return m.startRollbackPreview()
			}
		case 1:
			if !m.backup.rollback.overwriteProjects {
				m.backup.rollback.overwriteProjects = true
				return m.startRollbackPreview()
			}
		case 2:
			m.backup.rollback.stopRunning = !m.backup.rollback.stopRunning
			m.backup.rollback.errMsg = ""
		}
		return m, nil
	case "enter":
		return m.triggerBackupExecuteRollback()
	}
	return m, nil
}

func (m settingsModel) updateBackupReplaceKey(v tea.KeyPressMsg) (settingsModel, tea.Cmd) {
	key := v.String()
	switch key {
	case "?":
		m.help, m.scroll = true, 0
	case "i":
		m.details, m.scroll = true, 0
	case "esc", "q":
		m.backup.mode = backupModeMain
		m.backup.rollback.errMsg = ""
		m.scroll = m.backup.mainScroll
	case "r":
		return m.startRollbackPreview()
	case "pgup", "pgdown":
		delta := max(1, m.height/2)
		if key == "pgup" {
			delta = -delta
		}
		m.scroll = clampScroll(m.scroll, delta, m.backupLayout().MaxScroll)
	case "o":
		if m.backup.rollback.projectMode == 2 {
			m.backup.rollback.overwriteConfirmed = !m.backup.rollback.overwriteConfirmed
			m.backup.rollback.errMsg = ""
		}
	case "enter":
		return m.triggerBackupExecuteReplace()
	case "up", "down", "1", "2", "3", "space":
		mode := m.backup.rollback.projectMode
		switch key {
		case "up":
			mode = (mode + 2) % 3
		case "down":
			mode = (mode + 1) % 3
		case "1":
			mode = 0
		case "2":
			mode = 1
		case "3":
			mode = 2
		case "space":
			mode = (mode + 1) % 3
		}
		if mode != m.backup.rollback.projectMode {
			m.backup.rollback.projectMode = mode
			m.backup.rollback.cursor = mode
			m.backup.rollback.overwriteConfirmed = false
			return m.startRollbackPreview()
		}
	}
	return m, nil
}

func (m settingsModel) triggerBackupExecuteRollback() (settingsModel, tea.Cmd) {
	if m.backup.rollback.replace {
		return m.triggerBackupExecuteReplace()
	}
	if m.backup.rollback.previewErr != "" {
		m.backup.rollback.errMsg = "Snapshot preview failed; press r to retry before rolling back."
		return m, nil
	}
	if !m.backup.rollback.previewReady() {
		m.backup.rollback.errMsg = "Wait for snapshot preview to finish before rolling back."
		return m, nil
	}
	review := *m.backup.rollback.preview
	overwrite := m.backup.rollback.overwriteProjects
	stopRunning := m.backup.rollback.stopRunning
	m.backup.rollback.errMsg = ""
	m.backup.busy = true
	m.backup.busyLabel = "Executing rollback…"
	gen := m.backup.gen
	ctrl := m.backupController()
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		job, err := ctrl.ExecuteRollback(ctx, review, overwrite, stopRunning)
		return backupRollbackStartedMsg{gen: gen, job: job, err: err}
	}
}

func (m settingsModel) triggerBackupExecuteReplace() (settingsModel, tea.Cmd) {
	rb := m.backup.rollback
	if rb.previewErr != "" {
		rb.errMsg = "Snapshot preview failed; press r to retry before replacing the workspace."
		m.backup.rollback = rb
		return m, nil
	}
	if !rb.previewReady() || rb.preview.TargetWorkspaceID != rb.targetWorkspaceID ||
		rb.preview.SourceWorkspaceID != rb.snapshot.WorkspaceID || rb.preview.SourceWorkspaceID == rb.targetWorkspaceID {
		rb.errMsg = "Wait for a matching replacement preview before continuing."
		m.backup.rollback = rb
		return m, nil
	}
	if rb.projectMode == 2 && !rb.overwriteConfirmed {
		rb.errMsg = "Confirm project-file overwrite with o before replacing the workspace."
		m.backup.rollback = rb
		return m, nil
	}
	request := backupReplaceRequest{
		SnapshotID: rb.preview.SnapshotID, TargetWorkspaceID: rb.targetWorkspaceID,
		Repository:      rb.preview.Repository,
		RestoreProjects: rb.projectMode == 1, OverwriteProjects: rb.projectMode == 2,
		ExpectedStopSessionIDs: restoreSessionIDs(rb.preview.StopSessions), StopManagedMagpie: rb.preview.StopManagedMagpie,
	}
	if request.RestoreProjects || request.OverwriteProjects {
		request.ProjectTargets = make(map[string]string, len(rb.preview.Projects))
		for _, project := range rb.preview.Projects {
			request.ProjectTargets[project.SourcePath] = project.TargetPath
		}
	}
	m.backup.rollback.errMsg = ""
	m.backup.busy = true
	m.backup.busyLabel = "Starting server-side replacement…"
	gen, ctrl := m.backup.gen, m.backupController()
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		job, err := ctrl.StartReplace(ctx, request)
		return backupReplaceStartedMsg{gen: gen, job: job, err: err}
	}
}

func (m settingsModel) pollBackupReplaceJob(jobID string, gen uint64) tea.Cmd {
	ctrl := m.backupController()
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		job, err := ctrl.ReplaceJob(ctx, jobID)
		return backupReplaceJobMsg{gen: gen, jobID: jobID, job: job, err: err}
	})
}

func replacementNotice(job backupReplaceJob) (string, bool) {
	switch job.Status {
	case backupReplaceJobRunning:
		return "Workspace replacement continues on the server; reconnect to see its result.", false
	case backupReplaceJobSucceeded:
		archive := ""
		if job.Result != nil {
			archive = job.Result.OldStateArchive
		}
		message := "Workspace replaced."
		if job.Request.RollbackArchiveJobID != "" {
			message = "Previous workspace state restored."
		}
		if archive != "" {
			message += " Previous state: " + archive
			if job.Request.JobID != "" {
				message += fmt.Sprintf(" Use ah backup replace-rollback --job-id %s --yes to restore it.", job.Request.JobID)
			}
		}
		if job.Result != nil && len(job.Result.ManualSteps) > 0 {
			message += fmt.Sprintf(" Review %d client or connection item(s) before resuming.", len(job.Result.ManualSteps))
		}
		return message, false
	default:
		if job.Error == "" {
			job.Error = "replacement failed"
		}
		return "Workspace replacement failed: " + job.Error, true
	}
}

func (m settingsModel) updateBackupMouse(target string) (settingsModel, tea.Cmd) {
	if m.backup.busy {
		return m, nil
	}
	switch target {
	case "backup:back":
		return m.updateBackupSubpage(uiKey("esc"))
	case "backup:save":
		return m.updateBackupSubpage(uiKey("ctrl+s"))
	case "backup:now":
		return m.updateBackupSubpage(uiKey("b"))
	case "backup:rollback-status":
		return m.updateBackupMainKey(uiKey("u"))
	case "backup:rollback-resume":
		return m.updateRollbackTask(uiKey("enter"))
	case "backup:config":
		return m.updateBackupSubpage(uiKey("c"))
	case "backup:refresh":
		return m.updateBackupSubpage(uiKey("r"))
	case "backup:enter":
		return m.updateBackupSubpage(uiKey("enter"))
	case "backup:replace":
		idx := m.backup.cursor - backupConfigRowCount
		if idx >= 0 && idx < len(m.backup.snapshots) && m.backupCanReplace(m.backup.snapshots[idx]) {
			return m.openBackupReplaceView(m.backup.snapshots[idx])
		}
	case "backup:init:submit":
		return m.updateBackupSubpage(uiKey("ctrl+s"))
	case "backup:writer:confirm":
		return m.updateBackupSubpage(uiKey("y"))
	case "backup:rb:opt:0":
		return m.updateBackupRollbackKey(uiKey("1"))
	case "backup:rb:opt:1":
		return m.updateBackupRollbackKey(uiKey("2"))
	case "backup:rb:stop":
		m.backup.rollback.cursor = 2
		return m.updateBackupRollbackKey(uiKey("x"))
	case "backup:rb:execute":
		return m.triggerBackupExecuteRollback()
	case "backup:rb:refresh":
		return m.startRollbackPreview()
	case "backup:replace:execute":
		return m.triggerBackupExecuteReplace()
	case "backup:replace:confirm":
		return m.updateBackupReplaceKey(uiKey("o"))
	case "backup:replace:refresh":
		return m.startRollbackPreview()
	}
	if rest, ok := strings.CutPrefix(target, "backup:replace:project:"); ok {
		if mode, err := strconv.Atoi(rest); err == nil && mode >= 0 && mode <= 2 {
			return m.updateBackupReplaceKey(uiKey(strconv.Itoa(mode + 1)))
		}
	}

	if rest, ok := strings.CutPrefix(target, "backup:cfg:"); ok {
		parts := strings.Split(rest, ":")
		row, err := strconv.Atoi(parts[0])
		if err != nil || row < 0 || row >= backupConfigRowCount {
			return m, nil
		}
		if row > 0 && !m.backup.hasConfig {
			return m, nil
		}
		if len(parts) == 2 {
			m.backup.cursor = row
			if parts[1] == "prev" {
				m.stepBackupConfigRow(row, -1)
				m.backup.unsavedWarn = false
				return m, nil
			}
			if parts[1] == "next" {
				m.stepBackupConfigRow(row, 1)
				m.backup.unsavedWarn = false
				return m, nil
			}
		}
		if len(parts) == 3 && parts[1] == "seg" {
			if seg, err := strconv.Atoi(parts[2]); err == nil {
				m.backup.cursor = row
				m.setBackupConfigSegment(row, seg)
				return m, nil
			}
		}
		if m.backup.cursor == row {
			return m.updateBackupMainKey(uiKey("enter"))
		}
		m.backup.cursor = row
		m.backup.unsavedWarn = false
		return m, nil
	}

	if rest, ok := strings.CutPrefix(target, "backup:snap:"); ok {
		idx, err := strconv.Atoi(rest)
		if err != nil || idx < 0 || idx >= len(m.backup.snapshots) {
			return m, nil
		}
		row := backupConfigRowCount + idx
		if m.backup.cursor == row {
			return m.openBackupRollbackView(m.backup.snapshots[idx])
		}
		m.backup.cursor = row
		m.backup.unsavedWarn = false
		return m, nil
	}

	if rest, ok := strings.CutPrefix(target, "backup:init:"); ok {
		parts := strings.Split(rest, ":")
		field, err := strconv.Atoi(parts[0])
		if err != nil || field < 0 || field >= initFieldCount {
			return m, nil
		}
		if field == initFieldIncludeCreds {
			cmd := m.backup.initForm.focusField(field)
			if len(parts) == 2 && (parts[1] == "prev" || parts[1] == "next") {
				m.backup.initForm.includeCredentials = !m.backup.initForm.includeCredentials
				return m, cmd
			}
			if len(parts) == 3 && parts[1] == "seg" {
				if seg, err := strconv.Atoi(parts[2]); err == nil {
					m.backup.initForm.includeCredentials = seg == 1
					return m, cmd
				}
			}
			m.backup.initForm.includeCredentials = !m.backup.initForm.includeCredentials
			return m, cmd
		}
		cmd := m.backup.initForm.focusField(field)
		return m, cmd
	}

	return m, nil
}

func shortBackupID(shortID, fullID string) string {
	if s := strings.TrimSpace(shortID); s != "" {
		return s
	}
	s := strings.TrimSpace(fullID)
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
