package main

import (
	"context"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

const cliJobPollInterval = 350 * time.Millisecond

// Async messages for CLI clients TUI.
type appCLIProbed struct {
	generation uint64
	statuses   []cliStatus
}

type appCLIChecked struct {
	generation uint64
	statuses   []cliStatus
	err        error
}

type appCLIJobStarted struct {
	generation uint64
	clientID   string
	job        cliUpdateJob
	err        error
}

type appCLIJobsPolled struct {
	generation uint64
	jobs       map[string]cliUpdateJob
}

type appCLIJobTick struct {
	generation uint64
}

type appCLIJobCancelled struct {
	generation uint64
	clientID   string
	job        cliUpdateJob
	err        error
}

type appCLIJobFocused struct {
	clientID string
	err      error
}

type appCLIPathSaved struct {
	generation uint64
	clientID   string
	status     cliStatus
	cleared    bool
	err        error
}

type cliUIState struct {
	generation       uint64
	checkGen         uint64
	actionGen        uint64
	startGen         uint64
	pollGen          uint64
	pollTimerGen     uint64
	statuses         []cliStatus
	jobs             map[string]cliUpdateJob
	cursor           int
	showMissing      bool
	loading          bool
	checking         bool
	jobStarting      bool
	jobStartingName  string
	watchingClientID string
	pollingJobs      bool
	notice           string
	noticeIsErr      bool
	plan             *cliUpdatePlan
	confirmScroll    int
	preferManaged    bool
	installSource    string
	pathClientID     string
	pathInput        textinput.Model
	pathErr          string
	detailScroll     int
	rightActive      bool
	previewScroll    int
	updatingScroll   int
	lastLoaded       time.Time
}

func (m harborModel) cliService() cliManagerService {
	if svc, ok := m.service.(cliManagerService); ok {
		return svc
	}
	return nil
}

func (m harborModel) cliBuildUpdatePlan(st cliStatus, preferManaged bool, source string) (cliUpdatePlan, error) {
	if source == "" {
		source = cliInstallSourceOfficial
	}
	if svc := m.cliService(); svc != nil {
		return svc.BuildCLIUpdatePlan(st, preferManaged, source)
	}
	return buildCLIUpdatePlanWithSource(st, preferManaged, source)
}

type cliListEntry struct {
	isToggle    bool
	hiddenCount int
	expanded    bool
	status      cliStatus
}

func (e cliListEntry) hitID() string {
	if e.isToggle {
		return "cli-toggle:missing"
	}
	return "cli-row:" + e.status.ID
}

func (m harborModel) cliVisibleEntries() []cliListEntry {
	var active []cliStatus
	var missing []cliStatus
	for _, st := range m.cli.statuses {
		job, hasJob := m.cliJobFor(st.ID)
		isActive := st.Installed || st.CustomPath != "" || st.Error != "" || (hasJob && job.Status == cliJobStatusRunning)
		if isActive {
			active = append(active, st)
		} else {
			missing = append(missing, st)
		}
	}
	// If nothing is installed yet, show all missing clients directly instead of an empty list.
	if len(active) == 0 {
		out := make([]cliListEntry, 0, len(missing))
		for _, st := range missing {
			out = append(out, cliListEntry{status: st})
		}
		return out
	}
	out := make([]cliListEntry, 0, len(active)+1+len(missing))
	for _, st := range active {
		out = append(out, cliListEntry{status: st})
	}
	if len(missing) > 0 {
		out = append(out, cliListEntry{
			isToggle:    true,
			hiddenCount: len(missing),
			expanded:    m.cli.showMissing,
		})
		if m.cli.showMissing {
			for _, st := range missing {
				out = append(out, cliListEntry{status: st})
			}
		}
	}
	return out
}

func (m harborModel) selectedCLIEntry() (cliListEntry, bool) {
	entries := m.cliVisibleEntries()
	if len(entries) == 0 {
		return cliListEntry{}, false
	}
	idx := max(0, min(m.cli.cursor, len(entries)-1))
	return entries[idx], true
}

func (m harborModel) selectedCLIStatus() (cliStatus, bool) {
	entry, ok := m.selectedCLIEntry()
	if !ok || entry.isToggle {
		return cliStatus{}, false
	}
	return entry.status, true
}

func (m *harborModel) clampCLICursor() {
	prev := m.cli.cursor
	n := len(m.cliVisibleEntries())
	if n == 0 {
		m.cli.cursor = 0
		m.cli.previewScroll = 0
		return
	}
	m.cli.cursor = max(0, min(m.cli.cursor, n-1))
	if m.cli.cursor != prev {
		m.cli.previewScroll = 0
	}
}

func (m harborModel) cliJobFor(clientID string) (cliUpdateJob, bool) {
	if clientID == "" || len(m.cli.jobs) == 0 {
		return cliUpdateJob{}, false
	}
	job, ok := m.cli.jobs[clientID]
	return job, ok
}

func (m harborModel) hasRunningCLIJob() bool {
	for _, job := range m.cli.jobs {
		if job.Status == cliJobStatusRunning {
			return true
		}
	}
	return false
}

func (m *harborModel) beginCLIInspect() tea.Cmd {
	svc := m.cliService()
	if svc == nil {
		m.cli.notice = "CLI client service is unavailable."
		m.cli.noticeIsErr = true
		return nil
	}
	m.cli.loading = true
	m.cli.checking = false
	m.cli.generation++
	m.cli.checkGen++
	gen := m.cli.generation
	probeCmd := func() tea.Msg {
		statuses := svc.ProbeCLIClients(context.Background())
		return appCLIProbed{generation: gen, statuses: statuses}
	}
	return tea.Batch(probeCmd, m.beginCLIPollJobs())
}

func (m *harborModel) beginCLIPollJobs() tea.Cmd {
	svc := m.cliService()
	if svc == nil {
		return nil
	}
	m.cli.pollGen++
	gen := m.cli.pollGen
	return func() tea.Msg {
		return appCLIJobsPolled{generation: gen, jobs: svc.ListCLIJobs()}
	}
}

func (m *harborModel) scheduleCLIJobPoll() tea.Cmd {
	if m.cli.pollingJobs || !m.hasRunningCLIJob() || !strings.HasPrefix(m.screen, "cli-") {
		return nil
	}
	m.cli.pollingJobs = true
	m.cli.pollTimerGen++
	gen := m.cli.pollTimerGen
	return tea.Tick(cliJobPollInterval, func(time.Time) tea.Msg {
		return appCLIJobTick{generation: gen}
	})
}

func (m *harborModel) beginCLICheckUpdates(force bool) tea.Cmd {
	svc := m.cliService()
	if svc == nil || m.cli.checking {
		return nil
	}
	m.cli.checking = true
	m.cli.checkGen++
	gen := m.cli.checkGen
	return func() tea.Msg {
		statuses, err := svc.CheckCLIUpdates(context.Background(), force)
		return appCLIChecked{generation: gen, statuses: statuses, err: err}
	}
}

func (m *harborModel) beginCLIStartUpdate(plan cliUpdatePlan) tea.Cmd {
	svc := m.cliService()
	if svc == nil || m.cli.jobStarting {
		return nil
	}
	m.cli.jobStarting = true
	m.cli.jobStartingName = plan.ClientName
	m.cli.watchingClientID = plan.ClientID
	m.cli.checking = false
	m.cli.checkGen++
	m.cli.startGen++
	gen := m.cli.startGen
	return func() tea.Msg {
		job, err := svc.StartCLIUpdate(context.Background(), plan)
		return appCLIJobStarted{generation: gen, clientID: plan.ClientID, job: job, err: err}
	}
}

func (m *harborModel) beginCLICancelJob(clientID, jobID string) tea.Cmd {
	svc := m.cliService()
	if svc == nil || clientID == "" {
		return nil
	}
	m.cli.actionGen++
	gen := m.cli.actionGen
	return func() tea.Msg {
		job, err := svc.CancelCLIJob(clientID, jobID)
		return appCLIJobCancelled{generation: gen, clientID: clientID, job: job, err: err}
	}
}

func (m *harborModel) beginCLIFocusJob(clientID, jobID string) tea.Cmd {
	svc := m.cliService()
	if svc == nil || clientID == "" {
		return nil
	}
	return func() tea.Msg {
		return appCLIJobFocused{clientID: clientID, err: svc.FocusCLIJob(clientID, jobID)}
	}
}

func (m *harborModel) beginCLISetPath(clientID, rawPath string) tea.Cmd {
	svc := m.cliService()
	if svc == nil {
		return nil
	}
	m.cli.checking = false
	m.cli.checkGen++
	m.cli.actionGen++
	gen := m.cli.actionGen
	trimmed := strings.TrimSpace(rawPath)
	return func() tea.Msg {
		if trimmed == "" {
			st, err := svc.ClearCLICustomPath(context.Background(), clientID)
			return appCLIPathSaved{generation: gen, clientID: clientID, status: st, cleared: true, err: err}
		}
		st, err := svc.SetCLICustomPath(context.Background(), clientID, trimmed)
		return appCLIPathSaved{generation: gen, clientID: clientID, status: st, cleared: false, err: err}
	}
}

func (m *harborModel) replaceCLIStatus(updated cliStatus) {
	for i := range m.cli.statuses {
		if m.cli.statuses[i].ID == updated.ID {
			m.cli.statuses[i] = updated
			return
		}
	}
	m.cli.statuses = append(m.cli.statuses, updated)
}

func (m *harborModel) syncEnvironmentFromCLIStatuses() {
	for _, st := range m.cli.statuses {
		switch st.ID {
		case "codex":
			if st.Installed && st.Version != "" {
				m.environment.CodexVersion = st.Version
			}
		case claudeClient:
			if st.Installed && st.Version != "" {
				m.environment.ClaudeVersion = st.Version
			}
		case agyClient, "antigravity":
			if st.Installed && st.Version != "" {
				m.environment.AGYVersion = st.Version
			}
		}
		for i := range m.environment.Clients {
			c := &m.environment.Clients[i]
			if c.clientKind() == st.ID || (st.ID == "antigravity" && c.clientKind() == agyClient) {
				if st.Installed && st.Path != "" {
					c.Available = true
					if c.Command == "" {
						c.Command = st.BinaryName
					}
				}
			}
		}
	}
}

func (m harborModel) cliActivatePrimary(st cliStatus) (tea.Model, tea.Cmd, bool) {
	if job, ok := m.cliJobFor(st.ID); ok && job.Status == cliJobStatusRunning {
		m.cli.watchingClientID = st.ID
		m.cli.updatingScroll = 0
		m.screen = "cli-updating"
		return m, m.scheduleCLIJobPoll(), true
	}
	if m.cliIsSplit() && (st.UpdateAvailable || !st.Installed) {
		if _, err := m.cliBuildUpdatePlan(st, st.Source == cliSourceManaged || !st.Installed, m.cli.installSource); err == nil {
			return m.openCLIUpdateConfirm()
		}
	}
	m.screen = "cli-detail"
	m.cli.detailScroll = 0
	return m, nil, true
}

func (m *harborModel) returnFromCLI() {
	m.cli.plan = nil
	m.cli.pathErr = ""
	m.cli.pollingJobs = false
	m.cli.rightActive = false
	m.cli.previewScroll = 0
	m.cli.updatingScroll = 0
	m.syncEnvironmentFromCLIStatuses()
	if m.cliReturn == "settings" {
		settings := m.openSettingsModel()
		settings.cursor = settingCLIClients
		m.settings = &settings
		m.screen = "sessions"
		m.cliReturn = ""
		return
	}
	if m.cliReturn == "new-form" {
		m.formActive = true
		m.screen = "new-form"
		m.cliReturn = ""
		return
	}
	m.screen = "sessions"
	m.cliReturn = ""
}

func (m harborModel) cliPageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch v := msg.(type) {
	case appCLIProbed:
		if v.generation != m.cli.generation {
			return m, nil, true
		}
		m.cli.loading = false
		m.cli.statuses = v.statuses
		m.cli.lastLoaded = time.Now()
		m.clampCLICursor()
		if m.settings != nil {
			m.settings.cliSummary = cliClientsSummaryText(m.cli.statuses)
		}
		var cmds []tea.Cmd
		if cmd := m.scheduleCLIJobPoll(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// Trigger non-blocking cached update check if any client lacks fresh check info.
		if m.screen == "cli-clients" && !m.cli.checking && needsCachedCLIUpdateCheck(m.cli.statuses, time.Now()) {
			if cmd := m.beginCLICheckUpdates(false); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return m, tea.Batch(cmds...), true

	case appCLIChecked:
		if v.generation != m.cli.checkGen {
			return m, nil, true
		}
		m.cli.checking = false
		if v.err != nil {
			m.cli.notice = v.err.Error()
			m.cli.noticeIsErr = true
			return m, nil, true
		}
		if len(v.statuses) > 0 {
			m.cli.statuses = v.statuses
			m.clampCLICursor()
		}
		if m.settings != nil {
			m.settings.cliSummary = cliClientsSummaryText(m.cli.statuses)
		}
		m.cli.notice, m.cli.noticeIsErr = summarizeCLICheckOutcome(m.cli.statuses)
		return m, nil, true

	case appCLIJobStarted:
		if v.generation != m.cli.startGen {
			return m, nil, true
		}
		m.cli.jobStarting = false
		m.cli.jobStartingName = ""
		m.cli.plan = nil
		if v.err != nil {
			if v.job.JobID != "" && v.job.Status == cliJobStatusRunning {
				if m.cli.jobs == nil {
					m.cli.jobs = map[string]cliUpdateJob{}
				}
				m.cli.jobs[v.job.ClientID] = v.job
				if m.screen == "cli-updating" {
					m.cli.watchingClientID = v.job.ClientID
				}
				m.cli.notice = v.err.Error()
				m.cli.noticeIsErr = false
				return m, m.scheduleCLIJobPoll(), true
			}
			if m.screen == "cli-updating" {
				m.screen = "cli-clients"
			}
			m.cli.notice = v.err.Error()
			m.cli.noticeIsErr = true
			return m, nil, true
		}
		if m.cli.jobs == nil {
			m.cli.jobs = map[string]cliUpdateJob{}
		}
		m.cli.jobs[v.job.ClientID] = v.job
		m.cli.notice = ""
		m.cli.noticeIsErr = false
		// Only keep focus on cli-updating if the user didn't already navigate away while starting.
		if m.screen == "cli-updating" {
			m.cli.watchingClientID = v.job.ClientID
		}
		return m, m.scheduleCLIJobPoll(), true

	case appCLIJobTick:
		m.cli.pollingJobs = false
		if v.generation != m.cli.pollTimerGen || !strings.HasPrefix(m.screen, "cli-") || !m.hasRunningCLIJob() {
			return m, nil, true
		}
		return m, m.beginCLIPollJobs(), true

	case appCLIJobsPolled:
		if v.generation != m.cli.pollGen {
			return m, nil, true
		}
		prev := m.cli.jobs
		if v.jobs == nil {
			m.cli.jobs = map[string]cliUpdateJob{}
		} else {
			m.cli.jobs = v.jobs
		}
		var cmds []tea.Cmd
		diff := reconcileCLIJobsPoll(prev, m.cli.jobs)
		if diff.Notice != "" {
			m.cli.notice = diff.Notice
			m.cli.noticeIsErr = diff.NoticeIsErr
		}
		if diff.Reprobe {
			if cmd := m.beginCLIInspect(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if cmd := m.scheduleCLIJobPoll(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...), true

	case appCLIJobCancelled:
		if v.generation != m.cli.actionGen {
			return m, nil, true
		}
		if v.err != nil {
			m.cli.notice = v.err.Error()
			m.cli.noticeIsErr = true
			return m, nil, true
		}
		if m.cli.jobs == nil {
			m.cli.jobs = map[string]cliUpdateJob{}
		}
		if v.job.ClientID != "" {
			m.cli.jobs[v.job.ClientID] = v.job
		}
		m.cli.notice = "Cancelled update for " + v.job.ClientName
		m.cli.noticeIsErr = false
		if m.screen == "cli-updating" && m.cli.watchingClientID == v.clientID {
			m.screen = "cli-clients"
		}
		return m, m.beginCLIInspect(), true

	case appCLIJobFocused:
		if v.err != nil {
			m.cli.notice = v.err.Error()
			m.cli.noticeIsErr = true
			return m, nil, true
		}
		if m.cancelRefresh != nil {
			m.cancelRefresh()
		}
		return m, tea.Quit, true

	case appCLIPathSaved:
		if v.generation != m.cli.actionGen {
			return m, nil, true
		}
		if v.err != nil {
			if m.screen == "cli-set-path" && m.cli.pathClientID == v.clientID {
				m.cli.pathErr = v.err.Error()
			} else {
				m.cli.notice = v.err.Error()
				m.cli.noticeIsErr = true
			}
			return m, nil, true
		}
		m.replaceCLIStatus(v.status)
		if m.settings != nil {
			m.settings.cliSummary = cliClientsSummaryText(m.cli.statuses)
		}
		if m.screen == "cli-set-path" && m.cli.pathClientID == v.clientID {
			m.cli.pathErr = ""
			m.screen = "cli-clients"
		}
		if v.cleared {
			m.cli.notice = "Cleared custom path for " + v.status.Name
		} else {
			m.cli.notice = "Saved custom path for " + v.status.Name
		}
		m.cli.noticeIsErr = false
		return m, nil, true
	}

	if !strings.HasPrefix(m.screen, "cli-") {
		return m, nil, false
	}
	if _, ok := msg.(tea.KeyMsg); !ok {
		if _, ok := msg.(tea.MouseMsg); !ok {
			return m, nil, false
		}
	}

	// Sub-screen: live progress page (Esc returns to list while update keeps running in background).
	if m.screen == "cli-updating" {
		watchID := m.cli.watchingClientID
		job, hasJob := m.cliJobFor(watchID)
		scrollUpdating := func(delta int) {
			if page, ok := m.cliPage(); ok {
				m.cli.updatingScroll = clampScroll(m.cli.updatingScroll, delta, page.MaxScroll)
			}
		}
		if mouse, ok := msg.(tea.MouseMsg); ok {
			if mouse.Button == tea.MouseButtonWheelDown {
				scrollUpdating(1)
				return m, nil, true
			}
			if mouse.Button == tea.MouseButtonWheelUp {
				scrollUpdating(-1)
				return m, nil, true
			}
			if mouse.Action == tea.MouseActionPress && mouse.Button == tea.MouseButtonLeft {
				if page, ok := m.cliPage(); ok {
					switch page.target(mouse.X, mouse.Y) {
					case "cli:esc":
						return m.leaveCLIUpdatingToList()
					case "cli:focus-tab":
						if hasJob && job.TabID != "" {
							return m, m.beginCLIFocusJob(watchID, job.JobID), true
						}
					case "cli:cancel-job":
						if hasJob && job.Status == cliJobStatusRunning {
							return m, m.beginCLICancelJob(watchID, job.JobID), true
						}
					}
				}
			}
			return m, nil, true
		}
		if key, ok := msg.(tea.KeyMsg); ok {
			if key.Type == tea.KeyCtrlC {
				return m, tea.Quit, true
			}
			switch key.String() {
			case "esc", "q":
				return m.leaveCLIUpdatingToList()
			case "f":
				if hasJob && job.TabID != "" {
					return m, m.beginCLIFocusJob(watchID, job.JobID), true
				}
			case "x":
				if hasJob && job.Status == cliJobStatusRunning {
					return m, m.beginCLICancelJob(watchID, job.JobID), true
				}
			case "up", "k":
				scrollUpdating(-1)
			case "down", "j":
				scrollUpdating(1)
			case "pgup":
				scrollUpdating(-max(1, m.height/2))
			case "pgdown":
				scrollUpdating(max(1, m.height/2))
			}
		}
		return m, nil, true
	}

	// Sub-screen: Details document.
	if m.screen == "cli-detail" {
		st, hasSel := m.selectedCLIStatus()
		job, hasJob := m.cliJobFor(st.ID)
		scrollDetail := func(delta int) {
			if page, ok := m.cliPage(); ok {
				m.cli.detailScroll = clampScroll(m.cli.detailScroll, delta, page.MaxScroll)
			}
		}
		if mouse, ok := msg.(tea.MouseMsg); ok {
			if mouse.Button == tea.MouseButtonWheelDown {
				scrollDetail(1)
				return m, nil, true
			}
			if mouse.Button == tea.MouseButtonWheelUp {
				scrollDetail(-1)
				return m, nil, true
			}
			if mouse.Action == tea.MouseActionPress && mouse.Button == tea.MouseButtonLeft {
				if page, ok := m.cliPage(); ok {
					switch page.target(mouse.X, mouse.Y) {
					case "cli:esc":
						m.screen = "cli-clients"
						m.cli.detailScroll = 0
						return m, m.scheduleCLIJobPoll(), true
					case "cli:update":
						return m.openCLIUpdateConfirm()
					case "cli:watch":
						if hasSel && hasJob && job.Status == cliJobStatusRunning {
							m.cli.watchingClientID = st.ID
							m.cli.updatingScroll = 0
							m.screen = "cli-updating"
							return m, m.scheduleCLIJobPoll(), true
						}
					case "cli:focus-tab":
						if hasSel && hasJob && job.TabID != "" {
							return m, m.beginCLIFocusJob(st.ID, job.JobID), true
						}
					}
				}
			}
			return m, nil, true
		}
		if key, ok := msg.(tea.KeyMsg); ok {
			switch key.String() {
			case "esc", "i", "q":
				m.screen = "cli-clients"
				m.cli.detailScroll = 0
				return m, m.scheduleCLIJobPoll(), true
			case "u":
				return m.openCLIUpdateConfirm()
			case "f":
				if hasSel && hasJob && job.TabID != "" {
					return m, m.beginCLIFocusJob(st.ID, job.JobID), true
				}
			case "up", "k":
				scrollDetail(-1)
			case "down", "j":
				scrollDetail(1)
			case "pgup":
				scrollDetail(-max(1, m.height/2))
			case "pgdown":
				scrollDetail(max(1, m.height/2))
			}
			return m, nil, true
		}
		return m, nil, true
	}

	// Sub-screen: Set custom path editor.
	if m.screen == "cli-set-path" {
		if mouse, ok := msg.(tea.MouseMsg); ok {
			if mouse.Action == tea.MouseActionPress && mouse.Button == tea.MouseButtonLeft {
				if page, ok := m.cliPage(); ok {
					switch page.target(mouse.X, mouse.Y) {
					case "cli:save-path":
						return m, m.beginCLISetPath(m.cli.pathClientID, m.cli.pathInput.Value()), true
					case "cli:esc":
						m.cli.pathErr = ""
						m.screen = "cli-clients"
						return m, m.scheduleCLIJobPoll(), true
					}
				}
			}
			return m, nil, true
		}
		if key, ok := msg.(tea.KeyMsg); ok {
			switch key.String() {
			case "esc":
				m.cli.pathErr = ""
				m.screen = "cli-clients"
				return m, m.scheduleCLIJobPoll(), true
			case "enter":
				return m, m.beginCLISetPath(m.cli.pathClientID, m.cli.pathInput.Value()), true
			default:
				var cmd tea.Cmd
				m.cli.pathInput, cmd = m.cli.pathInput.Update(key)
				m.cli.pathErr = ""
				return m, cmd, true
			}
		}
		return m, nil, true
	}

	// Sub-screen: Confirm update / install (scrollable so warnings are never hidden in short popups).
	if m.screen == "cli-confirm-update" {
		scrollConfirm := func(delta int) {
			if page, ok := m.cliPage(); ok {
				m.cli.confirmScroll = clampScroll(m.cli.confirmScroll, delta, page.MaxScroll)
			}
		}
		if mouse, ok := msg.(tea.MouseMsg); ok {
			if mouse.Button == tea.MouseButtonWheelDown {
				scrollConfirm(1)
				return m, nil, true
			}
			if mouse.Button == tea.MouseButtonWheelUp {
				scrollConfirm(-1)
				return m, nil, true
			}
			if mouse.Action == tea.MouseActionPress && mouse.Button == tea.MouseButtonLeft {
				if page, ok := m.cliPage(); ok {
					switch page.target(mouse.X, mouse.Y) {
					case "cli:confirm-update":
						return m.executeConfirmedCLIUpdate()
					case "cli:toggle-method":
						return m.toggleCLIUpdateMethod()
					case "cli:toggle-source":
						return m.toggleCLIInstallSource()
					case "cli:esc":
						m.cli.plan = nil
						m.cli.confirmScroll = 0
						m.screen = "cli-clients"
						return m, m.scheduleCLIJobPoll(), true
					}
				}
			}
			return m, nil, true
		}
		if key, ok := msg.(tea.KeyMsg); ok {
			switch key.String() {
			case "esc":
				m.cli.plan = nil
				m.cli.confirmScroll = 0
				m.screen = "cli-clients"
				return m, m.scheduleCLIJobPoll(), true
			case "m":
				return m.toggleCLIUpdateMethod()
			case "s":
				return m.toggleCLIInstallSource()
			case "enter":
				return m.executeConfirmedCLIUpdate()
			case "up", "k":
				scrollConfirm(-1)
			case "down", "j":
				scrollConfirm(1)
			case "pgup":
				scrollConfirm(-max(1, m.height/2))
			case "pgdown":
				scrollConfirm(max(1, m.height/2))
			}
			return m, nil, true
		}
		return m, nil, true
	}

	// Main screen: cli-clients.
	entries := m.cliVisibleEntries()
	layout, _, _ := m.cliListLayout()
	split := layout.Split
	scrollPreview := func(delta int) {
		if page, ok := m.cliPage(); ok {
			m.cli.previewScroll = clampScroll(m.cli.previewScroll, delta, page.MaxScroll)
		}
	}
	if mouse, ok := msg.(tea.MouseMsg); ok {
		if mouse.Button == tea.MouseButtonWheelDown {
			if layout.ContainsRight(mouse.X) {
				scrollPreview(1)
			} else if len(entries) > 0 {
				nextCur := min(len(entries)-1, m.cli.cursor+1)
				if nextCur != m.cli.cursor {
					m.cli.cursor = nextCur
					m.cli.previewScroll = 0
				}
			}
			return m, nil, true
		}
		if mouse.Button == tea.MouseButtonWheelUp {
			if layout.ContainsRight(mouse.X) {
				scrollPreview(-1)
			} else if len(entries) > 0 {
				nextCur := max(0, m.cli.cursor-1)
				if nextCur != m.cli.cursor {
					m.cli.cursor = nextCur
					m.cli.previewScroll = 0
				}
			}
			return m, nil, true
		}
		if mouse.Action != tea.MouseActionPress || mouse.Button != tea.MouseButtonLeft {
			return m, nil, true
		}
		page, _ := m.cliPage()
		target := page.target(mouse.X, mouse.Y)
		if target == "cli-pane:right" {
			if split {
				m.cli.rightActive = true
			}
			return m, nil, true
		}
		if target == "cli-toggle:missing" {
			wasRight := m.cli.rightActive && split
			m.cli.rightActive = false
			for i, entry := range entries {
				if entry.isToggle {
					if !wasRight && m.cli.cursor == i {
						m.cli.showMissing = !m.cli.showMissing
						m.clampCLICursor()
						m.cli.previewScroll = 0
						return m, nil, true
					}
					if m.cli.cursor != i {
						m.cli.cursor = i
						m.cli.previewScroll = 0
					}
					return m, nil, true
				}
			}
		}
		if strings.HasPrefix(target, "cli-row:") {
			id := strings.TrimPrefix(target, "cli-row:")
			wasRight := m.cli.rightActive && split
			m.cli.rightActive = false
			for i, entry := range entries {
				if !entry.isToggle && entry.status.ID == id {
					if !wasRight && m.cli.cursor == i {
						return m.cliActivatePrimary(entry.status)
					}
					if m.cli.cursor != i {
						m.cli.cursor = i
						m.cli.previewScroll = 0
					}
					return m, nil, true
				}
			}
		}
		switch target {
		case "cli:toggle-missing":
			m.cli.showMissing = !m.cli.showMissing
			m.clampCLICursor()
			m.cli.previewScroll = 0
		case "cli:watch":
			if st, ok := m.selectedCLIStatus(); ok {
				m.cli.watchingClientID = st.ID
				m.cli.updatingScroll = 0
				m.screen = "cli-updating"
				return m, m.scheduleCLIJobPoll(), true
			}
		case "cli:focus-tab":
			if st, ok := m.selectedCLIStatus(); ok {
				if job, ok := m.cliJobFor(st.ID); ok && job.TabID != "" {
					return m, m.beginCLIFocusJob(st.ID, job.JobID), true
				}
			}
		case "cli:cancel-job":
			if st, ok := m.selectedCLIStatus(); ok {
				if job, ok := m.cliJobFor(st.ID); ok && job.Status == cliJobStatusRunning {
					return m, m.beginCLICancelJob(st.ID, job.JobID), true
				}
			}
		case "cli:detail":
			if _, ok := m.selectedCLIStatus(); ok {
				m.screen = "cli-detail"
				m.cli.detailScroll = 0
			}
		case "cli:update":
			return m.openCLIUpdateConfirm()
		case "cli:check":
			m.cli.notice = ""
			return m, m.beginCLICheckUpdates(true), true
		case "cli:path":
			return m.openCLISetPath()
		case "cli:clear-path":
			if st, ok := m.selectedCLIStatus(); ok && st.CustomPath != "" {
				return m, m.beginCLISetPath(st.ID, ""), true
			}
		case "cli:refresh":
			m.cli.notice = ""
			return m, m.beginCLIInspect(), true
		case "cli:esc":
			if m.cli.rightActive && split {
				m.cli.rightActive = false
				return m, nil, true
			}
			m.returnFromCLI()
		}
		return m, nil, true
	}

	if key, ok := msg.(tea.KeyMsg); ok {
		switch key.String() {
		case "tab", "shift+tab":
			if split {
				m.cli.rightActive = !m.cli.rightActive
			}
			return m, nil, true
		case "esc":
			if m.cli.rightActive && split {
				m.cli.rightActive = false
				return m, nil, true
			}
			m.returnFromCLI()
			return m, nil, true
		case "q":
			m.returnFromCLI()
			return m, nil, true
		case "up", "k":
			if m.cli.rightActive && split {
				scrollPreview(-1)
			} else if len(entries) > 0 {
				m.cli.cursor = (m.cli.cursor - 1 + len(entries)) % len(entries)
				m.cli.previewScroll = 0
			}
		case "down", "j":
			if m.cli.rightActive && split {
				scrollPreview(1)
			} else if len(entries) > 0 {
				m.cli.cursor = (m.cli.cursor + 1) % len(entries)
				m.cli.previewScroll = 0
			}
		case "pgup":
			step := max(1, m.height/2)
			if m.cli.rightActive && split {
				scrollPreview(-step)
			} else if len(entries) > 0 {
				nextCur := max(0, m.cli.cursor-step)
				if nextCur != m.cli.cursor {
					m.cli.cursor = nextCur
					m.cli.previewScroll = 0
				}
			}
		case "pgdown":
			step := max(1, m.height/2)
			if m.cli.rightActive && split {
				scrollPreview(step)
			} else if len(entries) > 0 {
				nextCur := min(len(entries)-1, m.cli.cursor+step)
				if nextCur != m.cli.cursor {
					m.cli.cursor = nextCur
					m.cli.previewScroll = 0
				}
			}
		case "enter", " ":
			if entry, ok := m.selectedCLIEntry(); ok {
				if entry.isToggle {
					m.cli.showMissing = !m.cli.showMissing
					m.clampCLICursor()
					m.cli.previewScroll = 0
					return m, nil, true
				}
				if key.String() == "enter" {
					return m.cliActivatePrimary(entry.status)
				}
			}
		case "i":
			if _, ok := m.selectedCLIStatus(); ok {
				m.screen = "cli-detail"
				m.cli.detailScroll = 0
			}
		case "u":
			return m.openCLIUpdateConfirm()
		case "f":
			if st, ok := m.selectedCLIStatus(); ok {
				if job, ok := m.cliJobFor(st.ID); ok && job.TabID != "" {
					return m, m.beginCLIFocusJob(st.ID, job.JobID), true
				}
			}
		case "c":
			m.cli.notice = ""
			return m, m.beginCLICheckUpdates(true), true
		case "p":
			return m.openCLISetPath()
		case "x":
			if st, ok := m.selectedCLIStatus(); ok {
				if job, ok := m.cliJobFor(st.ID); ok && job.Status == cliJobStatusRunning {
					return m, m.beginCLICancelJob(st.ID, job.JobID), true
				}
				if st.CustomPath != "" {
					return m, m.beginCLISetPath(st.ID, ""), true
				}
			}
		case "r":
			m.cli.notice = ""
			return m, m.beginCLIInspect(), true
		}
		return m, nil, true
	}

	return m, nil, true
}

func (m harborModel) leaveCLIUpdatingToList() (tea.Model, tea.Cmd, bool) {
	if job, ok := m.cliJobFor(m.cli.watchingClientID); ok && job.Status == cliJobStatusRunning {
		if job.TabID != "" {
			m.cli.notice = "Updating " + job.ClientName + " in background tab"
		} else {
			m.cli.notice = "Updating " + job.ClientName + " in background"
		}
		m.cli.noticeIsErr = false
	}
	m.cli.updatingScroll = 0
	m.screen = "cli-clients"
	return m, m.scheduleCLIJobPoll(), true
}

func (m harborModel) openCLIUpdateConfirm() (tea.Model, tea.Cmd, bool) {
	st, ok := m.selectedCLIStatus()
	if !ok {
		return m, nil, true
	}
	// If an update is already running for this client, jump straight to live progress.
	if job, ok := m.cliJobFor(st.ID); ok && job.Status == cliJobStatusRunning {
		m.cli.watchingClientID = st.ID
		m.cli.updatingScroll = 0
		m.screen = "cli-updating"
		return m, m.scheduleCLIJobPoll(), true
	}
	preferManaged := st.Source == cliSourceManaged || !st.Installed
	source := m.cli.installSource
	if source == "" {
		source = cliInstallSourceOfficial
	}
	plan, err := m.cliBuildUpdatePlan(st, preferManaged, source)
	if err != nil {
		m.cli.notice = err.Error()
		m.cli.noticeIsErr = true
		return m, nil, true
	}
	m.cli.preferManaged = plan.Method == "managed"
	m.cli.installSource = plan.InstallSource
	m.cli.plan = &plan
	m.cli.confirmScroll = 0
	m.screen = "cli-confirm-update"
	return m, nil, true
}

func (m harborModel) toggleCLIUpdateMethod() (tea.Model, tea.Cmd, bool) {
	if m.cli.plan == nil {
		return m, nil, true
	}
	if !m.cli.plan.CanSwitchToManaged && !m.cli.plan.CanSwitchToSystem {
		return m, nil, true
	}
	st, ok := m.selectedCLIStatus()
	if !ok {
		return m, nil, true
	}
	nextManaged := !m.cli.preferManaged
	nextSource := m.cli.installSource
	if nextManaged && nextSource == cliInstallSourceCNMirror {
		nextSource = cliInstallSourceOfficial
	}
	plan, err := m.cliBuildUpdatePlan(st, nextManaged, nextSource)
	if err != nil {
		return m, nil, true
	}
	m.cli.preferManaged = plan.Method == "managed"
	m.cli.installSource = plan.InstallSource
	m.cli.plan = &plan
	return m, nil, true
}

func (m harborModel) toggleCLIInstallSource() (tea.Model, tea.Cmd, bool) {
	if m.cli.plan == nil || !m.cli.plan.CanToggleSource {
		return m, nil, true
	}
	st, ok := m.selectedCLIStatus()
	if !ok {
		return m, nil, true
	}
	nextSource := cliInstallSourceCNMirror
	if m.cli.installSource == cliInstallSourceCNMirror {
		nextSource = cliInstallSourceOfficial
	}
	plan, err := m.cliBuildUpdatePlan(st, m.cli.preferManaged, nextSource)
	if err != nil {
		return m, nil, true
	}
	m.cli.installSource = plan.InstallSource
	m.cli.preferManaged = plan.Method == "managed"
	m.cli.plan = &plan
	return m, nil, true
}

func (m harborModel) executeConfirmedCLIUpdate() (tea.Model, tea.Cmd, bool) {
	if m.cli.plan == nil {
		m.screen = "cli-clients"
		return m, nil, true
	}
	plan := *m.cli.plan
	m.cli.updatingScroll = 0
	m.screen = "cli-updating"
	return m, m.beginCLIStartUpdate(plan), true
}

func (m harborModel) openCLISetPath() (tea.Model, tea.Cmd, bool) {
	st, ok := m.selectedCLIStatus()
	if !ok {
		return m, nil, true
	}
	ti := textinput.New()
	ti.CharLimit = 512
	ti.SetValue(st.CustomPath)
	ti.CursorEnd()
	ti.Focus()
	m.cli.pathClientID = st.ID
	m.cli.pathInput = ti
	m.cli.pathErr = ""
	m.screen = "cli-set-path"
	return m, ti.Focus(), true
}
