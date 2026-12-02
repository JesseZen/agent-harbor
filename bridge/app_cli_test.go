package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

type fakeCLIService struct {
	fakeApplicationService
	statuses      []cliStatus
	checked       []cliStatus
	checkErr      error
	jobs          map[string]cliUpdateJob
	startJobErr   error
	focusErr      error
	cancelErr     error
	setPathResult cliStatus
	setPathErr    error
	probeCalls    int
	checkCalls    int
	forceChecks   int
	startCalls    []string
	focusCalls    []string
	cancelCalls   []string
	setPathCalls  []string
	clearCalls    []string
}

func (f *fakeCLIService) ProbeCLIClients(context.Context) []cliStatus {
	f.probeCalls++
	out := make([]cliStatus, len(f.statuses))
	copy(out, f.statuses)
	return out
}

func (f *fakeCLIService) CheckCLIUpdates(_ context.Context, force bool) ([]cliStatus, error) {
	f.checkCalls++
	if force {
		f.forceChecks++
	}
	if f.checkErr != nil {
		return nil, f.checkErr
	}
	if len(f.checked) > 0 {
		out := make([]cliStatus, len(f.checked))
		copy(out, f.checked)
		return out, nil
	}
	out := make([]cliStatus, len(f.statuses))
	copy(out, f.statuses)
	return out, nil
}

func (f *fakeCLIService) BuildCLIUpdatePlan(st cliStatus, preferManaged bool, installSource string) (cliUpdatePlan, error) {
	if installSource == "" {
		installSource = cliInstallSourceOfficial
	}
	return buildCLIUpdatePlanWithSource(st, preferManaged, installSource)
}

func (f *fakeCLIService) StartCLIUpdate(_ context.Context, plan cliUpdatePlan) (cliUpdateJob, error) {
	mode := plan.Method
	if mode == "command" {
		mode = "system"
	}
	f.startCalls = append(f.startCalls, plan.ClientID+":"+mode)
	if f.startJobErr != nil {
		return cliUpdateJob{}, f.startJobErr
	}
	if f.jobs == nil {
		f.jobs = map[string]cliUpdateJob{}
	}
	job := cliUpdateJob{
		JobID:          "job-1",
		ClientID:       plan.ClientID,
		ClientName:     plan.ClientName,
		FromVersion:    plan.CurrentVersion,
		TargetVersion:  plan.TargetVersion,
		Source:         plan.Source,
		Method:         plan.Method,
		DisplayCommand: plan.DisplayCommand,
		Status:         cliJobStatusRunning,
		Stage:          "downloading",
		Downloaded:     42 * 1024 * 1024,
		TotalBytes:     100 * 1024 * 1024,
		Percent:        42,
		SpeedBPS:       12 * 1024 * 1024,
		TabID:          "tab-bg-1",
		LogTail:        []string{"Downloading release archive…"},
		StartedAt:      time.Now().Add(-4 * time.Second).UTC(),
		UpdatedAt:      time.Now().UTC(),
	}
	f.jobs[plan.ClientID] = job
	return job, nil
}

func (f *fakeCLIService) ListCLIJobs() map[string]cliUpdateJob {
	out := map[string]cliUpdateJob{}
	for k, v := range f.jobs {
		out[k] = v
	}
	return out
}

func (f *fakeCLIService) FocusCLIJob(clientID, _ string) error {
	f.focusCalls = append(f.focusCalls, clientID)
	return f.focusErr
}

func (f *fakeCLIService) CancelCLIJob(clientID, _ string) (cliUpdateJob, error) {
	f.cancelCalls = append(f.cancelCalls, clientID)
	if f.cancelErr != nil {
		return cliUpdateJob{}, f.cancelErr
	}
	job := f.jobs[clientID]
	job.Status = cliJobStatusCancelled
	job.Stage = "cancelled"
	now := time.Now().UTC()
	job.FinishedAt = &now
	f.jobs[clientID] = job
	return job, nil
}

func (f *fakeCLIService) SetCLICustomPath(_ context.Context, clientID, path string) (cliStatus, error) {
	f.setPathCalls = append(f.setPathCalls, clientID+"="+path)
	if f.setPathErr != nil {
		return cliStatus{}, f.setPathErr
	}
	return f.setPathResult, nil
}

func (f *fakeCLIService) ClearCLICustomPath(_ context.Context, clientID string) (cliStatus, error) {
	f.clearCalls = append(f.clearCalls, clientID)
	if f.setPathErr != nil {
		return cliStatus{}, f.setPathErr
	}
	return f.setPathResult, nil
}

func sampleCLIStatuses() []cliStatus {
	now := time.Now().UTC()
	return []cliStatus{
		{
			ID:               "codex",
			Name:             "Codex",
			BinaryName:       "codex",
			Installed:        true,
			Source:           cliSourceNPM,
			SourceDetail:     "npm (@openai/codex)",
			Path:             "/usr/local/bin/codex",
			ResolvedPath:     "/usr/local/lib/node_modules/@openai/codex-darwin-arm64/vendor/aarch64-apple-darwin/bin/codex",
			Version:          "0.172.0",
			RawVersion:       "codex-cli 0.172.0",
			SHA256:           strings.Repeat("a", 64),
			Compatibility:    cliCompatCompatible,
			Capabilities:     &cliCapabilities{AppServer: true, RemoteSocket: true, NoDaemon: true},
			LatestVersion:    "0.174.0",
			UpdateAvailable:  true,
			CheckedAt:        &now,
			UpdateCommand:    "npm install -g @openai/codex@latest",
			CanManageInstall: true,
		},
		{
			ID:            "claude",
			Name:          "Claude Code",
			BinaryName:    "claude",
			Installed:     true,
			Source:        cliSourceHomebrew,
			SourceDetail:  "Homebrew (claude-code)",
			Path:          "/opt/homebrew/bin/claude",
			Version:       "2.1.331",
			Compatibility: cliCompatCompatible,
			LatestVersion: "2.1.331",
			CheckedAt:     &now,
			UpdateCommand: "brew upgrade --cask claude-code",
		},
		{
			ID:            "pi",
			Name:          "Pi",
			BinaryName:    "pi",
			Installed:     false,
			Source:        cliSourceNone,
			Compatibility: cliCompatMissing,
			CheckedAt:     &now,
		},
		{
			ID:            "gemini",
			Name:          "Gemini CLI",
			BinaryName:    "gemini",
			Installed:     false,
			Source:        cliSourceNone,
			Compatibility: cliCompatMissing,
			CheckedAt:     &now,
		},
		{
			ID:            "opencode",
			Name:          "OpenCode",
			BinaryName:    "opencode",
			Installed:     true,
			Source:        cliSourceSystem,
			SourceDetail:  "System PATH",
			Path:          "/usr/local/bin/opencode",
			Version:       "1.19.6",
			Compatibility: cliCompatLimited,
			Warning:       "OpenCode V1 detected; back up V1 config first.",
			CheckedAt:     &now,
		},
	}
}

func TestSettingsCLIClientsNavigationAndReturn(t *testing.T) {
	svc := &fakeCLIService{statuses: sampleCLIStatuses()}
	m := newHarborModel(svc)
	m.width, m.height = 100, 30
	settings := m.openSettingsModel()
	m.settings = &settings
	m.settings.cursor = settingCLIClients

	// Verify Settings row label & description
	view := cleanUI(m.View())
	if !strings.Contains(view, "CLI clients") || !strings.Contains(view, "Manage CLI clients") {
		t.Fatalf("Settings missing CLI clients row/action:\n%s", view)
	}

	// Enter opens cli-clients and triggers probe
	next, cmd := m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "cli-clients" || m.cliReturn != "settings" || len(m.cli.statuses) != 5 {
		t.Fatalf("failed to open cli-clients: screen=%q return=%q count=%d", m.screen, m.cliReturn, len(m.cli.statuses))
	}
	if svc.probeCalls != 1 {
		t.Fatalf("expected 1 probe call, got %d", svc.probeCalls)
	}

	// Esc returns to Settings with cursor on settingCLIClients and refreshed summary
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.settings == nil || m.settings.cursor != settingCLIClients {
		t.Fatalf("Esc did not return to Settings CLI clients row: settings=%v", m.settings)
	}
	if !strings.Contains(m.settings.cliSummary, "Codex 0.172.0") || !strings.Contains(m.settings.cliSummary, "1 update") {
		t.Fatalf("Settings CLI summary not updated: %q", m.settings.cliSummary)
	}
}

func TestCLIClientsTUIInteractionsAndBackgroundJobs(t *testing.T) {
	statuses := sampleCLIStatuses()
	customCodex := statuses[0]
	customCodex.CustomPath = "/opt/pinned/codex"
	customCodex.Source = cliSourceCustom
	customCodex.SourceDetail = "Custom path"

	svc := &fakeCLIService{
		statuses:      statuses,
		setPathResult: customCodex,
	}

	m := newHarborModel(svc)
	m.width, m.height = 100, 30
	m.screen = "cli-clients"
	m.cliReturn = "settings"
	cmd := m.beginCLIInspect()
	// Regression check: initial loading view must NOT render duplicate "Probing installed CLI clients…" lines!
	initialLoadingView := cleanUI(m.View())
	if got := strings.Count(initialLoadingView, "Probing installed CLI clients"); got != 1 {
		t.Fatalf("expected exactly 1 loading line, got %d:\n%s", got, initialLoadingView)
	}
	m = settleApp(m, cmd).(harborModel)

	// Stale probe generation must be ignored
	next, _ := m.Update(appCLIProbed{generation: m.cli.generation - 1, statuses: nil})
	m = next.(harborModel)
	if len(m.cli.statuses) != 5 {
		t.Fatal("stale probe overwrote statuses")
	}

	// Out-of-order check result started before a Refresh must be dropped
	oldCheckGen := m.cli.checkGen
	m.beginCLIInspect()
	next, _ = m.Update(appCLIChecked{generation: oldCheckGen, statuses: []cliStatus{{ID: "codex", Version: "0.0.1"}}})
	m = next.(harborModel)
	if m.cli.statuses[0].Version == "0.0.1" {
		t.Fatal("stale check result overwrote fresher refresh state")
	}
	m.cli.loading = false

	// Background Sessions refresh ticks and appLoaded must NOT be swallowed by cliPageInput.
	if _, _, handled := m.cliPageInput(appRefreshTick{}); handled {
		t.Fatal("cliPageInput swallowed appRefreshTick")
	}
	if _, _, handled := m.cliPageInput(appLoaded{}); handled {
		t.Fatal("cliPageInput swallowed appLoaded")
	}

	// Mouse click unfocused row moves cursor; clicking focused row opens Details
	page, ok := m.cliPage()
	if !ok {
		t.Fatal("cliPage not active")
	}
	var claudeHit uiRect
	for _, h := range page.Hits {
		if h.ID == "cli-row:claude" {
			claudeHit = h
		}
	}
	if claudeHit.W == 0 {
		t.Fatal("missing mouse hit for claude row")
	}
	next, _ = m.Update(tea.MouseMsg{X: claudeHit.X, Y: claudeHit.Y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = next.(harborModel)
	if m.cli.cursor != 1 || m.screen != "cli-clients" {
		t.Fatalf("first click should focus claude row: cursor=%d screen=%q", m.cli.cursor, m.screen)
	}
	next, _ = m.Update(tea.MouseMsg{X: claudeHit.X, Y: claudeHit.Y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = next.(harborModel)
	if m.screen != "cli-detail" {
		t.Fatalf("second click should open details, got %q", m.screen)
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "cli-clients" {
		t.Fatalf("Esc from details did not return to list: %q", m.screen)
	}

	// Move back to Codex, press u -> confirm update -> m toggles to Harbor-managed -> Enter starts background job
	next, _ = m.Update(uiKey("up"))
	m = next.(harborModel)
	next, _ = m.Update(uiKey("u"))
	m = next.(harborModel)
	if m.screen != "cli-confirm-update" || m.cli.plan == nil || m.cli.plan.Method != "command" {
		t.Fatalf("expected system command plan for npm Codex, got screen=%q plan=%+v", m.screen, m.cli.plan)
	}
	next, _ = m.Update(uiKey("m"))
	m = next.(harborModel)
	if m.cli.plan.Method != "managed" {
		t.Fatalf("m did not switch to managed method: %+v", m.cli.plan)
	}
	next, cmd = m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.screen != "cli-updating" {
		t.Fatalf("expected cli-updating live progress screen, got %q", m.screen)
	}
	// Run the immediate StartCLIUpdate command (don't loop on 350ms timer tick).
	if cmd != nil {
		msg := cmd()
		next, _ = m.Update(msg)
		m = next.(harborModel)
	}
	if len(svc.startCalls) != 1 || svc.startCalls[0] != "codex:managed" {
		t.Fatalf("StartCLIUpdate not called properly: %v", svc.startCalls)
	}
	updatingView := cleanUI(m.View())
	if !strings.Contains(updatingView, "42%") || !strings.Contains(updatingView, "Back (keep running)") || !strings.Contains(updatingView, "Focus tab") {
		t.Fatalf("live progress view missing expected controls/progress:\n%s", updatingView)
	}

	// Pressing Esc on cli-updating returns to cli-clients while job keeps running!
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "cli-clients" || !m.hasRunningCLIJob() {
		t.Fatalf("Esc should return to cli-clients keeping job running: screen=%q running=%v", m.screen, m.hasRunningCLIJob())
	}
	listWhileUpdating := cleanUI(m.View())
	if !strings.Contains(listWhileUpdating, "Updating 42%") || !strings.Contains(listWhileUpdating, "Watch progress") {
		t.Fatalf("list view missing running job badge/footer:\n%s", listWhileUpdating)
	}

	// Pressing Enter on running row jumps back to cli-updating; f focuses background tab and quits popup cleanly!
	next, _ = m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.screen != "cli-updating" {
		t.Fatalf("Enter on running row did not open cli-updating: %q", m.screen)
	}
	next, cmd = m.Update(uiKey("f"))
	m = next.(harborModel)
	if cmd != nil {
		var quitCmd tea.Cmd
		next, quitCmd = m.Update(cmd())
		m = next.(harborModel)
		if quitCmd == nil {
			t.Fatal("expected f Focus tab to return tea.Quit so popup closes cleanly")
		}
	}
	if len(svc.focusCalls) != 1 || svc.focusCalls[0] != "codex" {
		t.Fatalf("f did not focus background tab: %v", svc.focusCalls)
	}

	// When polled job transitions running -> succeeded, UI auto-triggers re-probe and sets success notice!
	doneJob := svc.jobs["codex"]
	doneJob.Status = cliJobStatusSucceeded
	doneJob.Stage = "done"
	doneJob.Percent = 100
	doneJob.Message = "Installed Harbor-managed Codex 0.174.0"
	now := time.Now().UTC()
	doneJob.FinishedAt = &now
	svc.jobs["codex"] = doneJob
	svc.statuses[0].Version = "0.174.0"
	svc.statuses[0].UpdateAvailable = false
	beforeProbes := svc.probeCalls

	next, cmd = m.Update(appCLIJobsPolled{generation: m.cli.pollGen, jobs: svc.ListCLIJobs()})
	m = settleApp(next, cmd).(harborModel)
	if svc.probeCalls <= beforeProbes {
		t.Fatal("job completion did not trigger automatic re-probe")
	}
	if m.cli.statuses[0].Version != "0.174.0" || !strings.Contains(m.cli.notice, "Installed Harbor-managed Codex 0.174.0") {
		t.Fatalf("completed job state not reflected: ver=%q notice=%q", m.cli.statuses[0].Version, m.cli.notice)
	}

	// Return to list and verify Cancel (x) on a running job works cleanly.
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	runningJob := svc.jobs["codex"]
	runningJob.Status = cliJobStatusRunning
	runningJob.FinishedAt = nil
	svc.jobs["codex"] = runningJob
	m.cli.jobs["codex"] = runningJob
	next, cmd = m.Update(uiKey("x"))
	m = settleApp(next, cmd).(harborModel)
	if len(svc.cancelCalls) != 1 || svc.cancelCalls[0] != "codex" {
		t.Fatalf("x on running row did not cancel job: %v", svc.cancelCalls)
	}

	// Custom path editor: owns h/j/k/l input, inline error stays in editor, valid saves
	next, _ = m.Update(uiKey("p"))
	m = next.(harborModel)
	if m.screen != "cli-set-path" || !m.editingText() {
		t.Fatalf("p did not open text editor: screen=%q editing=%v", m.screen, m.editingText())
	}
	for _, r := range "/hjkl/codex" {
		next, _ = m.Update(uiKey(string(r)))
		m = next.(harborModel)
	}
	if m.cli.pathInput.Value() != "/hjkl/codex" {
		t.Fatalf("path editor lost hjkl input: %q", m.cli.pathInput.Value())
	}
	svc.setPathErr = errors.New("not a valid codex executable")
	next, cmd = m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "cli-set-path" || !strings.Contains(m.cli.pathErr, "not a valid") {
		t.Fatalf("invalid path should remain in editor with inline error: screen=%q err=%q", m.screen, m.cli.pathErr)
	}
	svc.setPathErr = nil
	next, cmd = m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "cli-clients" || m.cli.statuses[0].CustomPath != "/opt/pinned/codex" {
		t.Fatalf("valid path did not save: screen=%q st=%+v", m.screen, m.cli.statuses[0])
	}

	// Force check updates (c)
	next, cmd = m.Update(uiKey("c"))
	m = settleApp(next, cmd).(harborModel)
	if svc.forceChecks != 1 {
		t.Fatalf("expected 1 forced check, got %d", svc.forceChecks)
	}

	// Verify collapsible "Not installed (N)" section starts collapsed and toggles with Enter.
	entries := m.cliVisibleEntries()
	// sampleCLIStatuses has 3 installed (codex, claude, opencode) + 2 missing (pi, gemini) -> 3 + 1 toggle = 4 entries.
	if len(entries) != 4 || !entries[3].isToggle || entries[3].hiddenCount != 2 {
		t.Fatalf("expected 3 active + 1 collapsed toggle (2 missing), got %+v", entries)
	}
	collapsedView := cleanUI(m.View())
	if !strings.Contains(collapsedView, "Not installed (2)") || strings.Contains(collapsedView, "Gemini CLI") {
		t.Fatalf("collapsed view should show toggle and hide missing clients:\n%s", collapsedView)
	}
	m.cli.cursor = 3
	next, _ = m.Update(uiKey("enter"))
	m = next.(harborModel)
	if !m.cli.showMissing || len(m.cliVisibleEntries()) != 6 {
		t.Fatalf("Enter on toggle did not expand missing clients: show=%v count=%d", m.cli.showMissing, len(m.cliVisibleEntries()))
	}
	expandedView := cleanUI(m.View())
	if !strings.Contains(expandedView, "Gemini CLI") {
		t.Fatalf("expanded view missing unfolded client:\n%s", expandedView)
	}
	next, _ = m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.cli.showMissing {
		t.Fatal("second Enter on toggle did not collapse missing clients")
	}
	m.cli.cursor = 0

	// Contextual help (?) opens and Esc returns
	next, _ = m.Update(uiKey("?"))
	m = next.(harborModel)
	if m.screen != "help" || !strings.Contains(cleanUI(m.View()), "Update") {
		t.Fatalf("help missing CLI page actions: screen=%q\n%s", m.screen, cleanUI(m.View()))
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "cli-clients" {
		t.Fatalf("Esc from help did not return to cli-clients: %q", m.screen)
	}
}

func TestCLIClientsTUILayoutsAllSizesColorASCII(t *testing.T) {
	oldProfile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(oldProfile)

	svc := &fakeCLIService{statuses: sampleCLIStatuses()}
	m := newHarborModel(svc)
	m.screen = "cli-clients"
	m.cli.statuses = sampleCLIStatuses()

	managedJob := cliUpdateJob{
		JobID:          "job-m",
		ClientID:       "codex",
		ClientName:     "Codex",
		FromVersion:    "0.172.0",
		TargetVersion:  "0.174.0",
		Method:         "managed",
		DisplayCommand: "Harbor-managed install (latest verified release)",
		Status:         cliJobStatusRunning,
		Stage:          "downloading",
		Downloaded:     68 * 1024 * 1024,
		TotalBytes:     179 * 1024 * 1024,
		Percent:        38,
		SpeedBPS:       14 * 1024 * 1024,
		TabID:          "tab-1",
		LogTail:        []string{"Fetching release metadata...", "Downloading codex-package.tar.gz..."},
		StartedAt:      time.Now().Add(-12 * time.Second).UTC(),
	}
	commandJob := cliUpdateJob{
		JobID:          "job-c",
		ClientID:       "claude",
		ClientName:     "Claude Code",
		FromVersion:    "2.1.322",
		TargetVersion:  "2.1.332",
		Method:         "command",
		DisplayCommand: "claude update",
		Status:         cliJobStatusRunning,
		Stage:          "running",
		TabID:          "tab-2",
		LogTail:        []string{"Checking for updates...", "Downloading Claude Code 2.1.332..."},
		StartedAt:      time.Now().Add(-7 * time.Second).UTC(),
	}

	sizes := [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {45, 12}}
	for _, sz := range sizes {
		m.width, m.height = sz[0], sz[1]
		for _, mode := range []string{"color", "no-color", "ascii"} {
			t.Run(mode, func(t *testing.T) {
				t.Setenv("TERM", "xterm-256color")
				prevNoColor, hadNoColor := os.LookupEnv("NO_COLOR")
				t.Cleanup(func() {
					if hadNoColor {
						_ = os.Setenv("NO_COLOR", prevNoColor)
					} else {
						_ = os.Unsetenv("NO_COLOR")
					}
				})
				if mode == "no-color" {
					_ = os.Setenv("NO_COLOR", "1")
				} else {
					_ = os.Unsetenv("NO_COLOR")
				}
				if mode == "ascii" {
					t.Setenv("AGENT_HARBOR_ASCII", "1")
				} else {
					t.Setenv("AGENT_HARBOR_ASCII", "")
				}
				for _, screen := range []string{"cli-clients", "cli-clients-running", "cli-detail", "cli-confirm-update", "cli-set-path", "cli-updating-managed", "cli-updating-command"} {
					m.cli.jobs = nil
					m.cli.watchingClientID = ""
					switch screen {
					case "cli-clients-running":
						m.screen = "cli-clients"
						m.cli.jobs = map[string]cliUpdateJob{"codex": managedJob}
					case "cli-updating-managed":
						m.screen = "cli-updating"
						m.cli.jobs = map[string]cliUpdateJob{"codex": managedJob}
						m.cli.watchingClientID = "codex"
					case "cli-updating-command":
						m.screen = "cli-updating"
						m.cli.jobs = map[string]cliUpdateJob{"claude": commandJob}
						m.cli.watchingClientID = "claude"
					default:
						m.screen = screen
					}
					if m.screen == "cli-confirm-update" {
						plan, _ := buildCLIUpdatePlan(m.cli.statuses[0], false)
						m.cli.plan = &plan
					}
					if m.screen == "cli-set-path" {
						m.cli.pathClientID = "codex"
					}
					out := m.View()
					lines := strings.Split(out, "\n")
					if len(lines) != sz[1] {
						t.Fatalf("%s %dx%d %s: got %d lines, want %d", screen, sz[0], sz[1], mode, len(lines), sz[1])
					}
					for idx, line := range lines {
						if w := ansi.StringWidth(line); w > sz[0] {
							t.Fatalf("%s %dx%d %s line %d overflowed (%d > %d): %q", screen, sz[0], sz[1], mode, idx, w, sz[0], line)
						}
					}
					if screen == "cli-clients" && mode == "color" {
						if !strings.Contains(out, "\x1b[") {
							t.Fatalf("color mode %dx%d emitted no ANSI color escapes", sz[0], sz[1])
						}
						plain := cleanUI(out)
						if sz[0] >= 90 && !strings.Contains(plain, "│") {
							t.Fatalf("wide %dx%d cli-clients missing split divider:\n%s", sz[0], sz[1], plain)
						}
						if sz[0] < 90 && strings.Contains(plain, "│") {
							t.Fatalf("narrow %dx%d cli-clients should collapse split divider:\n%s", sz[0], sz[1], plain)
						}
					}
					if screen == "cli-clients" && mode == "no-color" && strings.Contains(out, "\x1b[") {
						t.Fatalf("no-color mode %dx%d unexpectedly emitted ANSI color escapes", sz[0], sz[1])
					}
				}
			})
		}
	}
}
