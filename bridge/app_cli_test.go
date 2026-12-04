package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type fakeCLIService struct {
	fakeApplicationService
	mockCLIManagerService
	statuses []cliStatus
}

func (f *fakeCLIService) syncStatuses() {
	if len(f.statuses) > 0 && len(f.mockCLIManagerService.Statuses) == 0 {
		f.mockCLIManagerService.Statuses = f.statuses
	}
}

func (f *fakeCLIService) ProbeCLIClients(ctx context.Context) []cliStatus {
	f.syncStatuses()
	return f.mockCLIManagerService.ProbeCLIClients(ctx)
}

func (f *fakeCLIService) CheckCLIUpdates(ctx context.Context, force bool) ([]cliStatus, error) {
	f.syncStatuses()
	return f.mockCLIManagerService.CheckCLIUpdates(ctx, force)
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
	view := cleanUI(m.View().Content)
	if !strings.Contains(view, "CLI clients") || !strings.Contains(view, "Manage CLI clients") {
		t.Fatalf("Settings missing CLI clients row/action:\n%s", view)
	}

	// Enter opens cli-clients and triggers probe
	next, cmd := m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "cli-clients" || m.cliReturn != "settings" || len(m.cli.statuses) != 5 {
		t.Fatalf("failed to open cli-clients: screen=%q return=%q count=%d", m.screen, m.cliReturn, len(m.cli.statuses))
	}
	if svc.ProbeCalls != 1 {
		t.Fatalf("expected 1 probe call, got %d", svc.ProbeCalls)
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
		mockCLIManagerService: mockCLIManagerService{
			Statuses:      statuses,
			SetPathResult: &customCodex,
		},
	}

	m := newHarborModel(svc)
	m.width, m.height = 100, 30
	m.screen = "cli-clients"
	m.cliReturn = "settings"
	cmd := m.beginCLIInspect()
	// Regression check: initial loading view must NOT render duplicate "Probing installed CLI clients…" lines!
	initialLoadingView := cleanUI(m.View().Content)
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
	next, _ = m.Update(tea.MouseClickMsg{X: claudeHit.X, Y: claudeHit.Y, Button: tea.MouseLeft})
	m = next.(harborModel)
	if m.cli.cursor != 1 || m.screen != "cli-clients" {
		t.Fatalf("first click should focus claude row: cursor=%d screen=%q", m.cli.cursor, m.screen)
	}
	next, _ = m.Update(tea.MouseClickMsg{X: claudeHit.X, Y: claudeHit.Y, Button: tea.MouseLeft})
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
	if len(svc.StartCalls) != 1 || svc.StartCalls[0] != "codex:managed" {
		t.Fatalf("StartCLIUpdate not called properly: %v", svc.StartCalls)
	}
	updatingView := cleanUI(m.View().Content)
	if !strings.Contains(updatingView, "42%") || !strings.Contains(updatingView, "Back (keep running)") || !strings.Contains(updatingView, "Focus tab") {
		t.Fatalf("live progress view missing expected controls/progress:\n%s", updatingView)
	}

	// Pressing Esc on cli-updating returns to cli-clients while job keeps running!
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "cli-clients" || !m.hasRunningCLIJob() {
		t.Fatalf("Esc should return to cli-clients keeping job running: screen=%q running=%v", m.screen, m.hasRunningCLIJob())
	}
	listWhileUpdating := cleanUI(m.View().Content)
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
	if len(svc.FocusCalls) != 1 || svc.FocusCalls[0] != "codex" {
		t.Fatalf("f did not focus background tab: %v", svc.FocusCalls)
	}

	// When polled job transitions running -> succeeded, UI auto-triggers re-probe and sets success notice!
	doneJob := svc.Jobs["codex"]
	doneJob.Status = cliJobStatusSucceeded
	doneJob.Stage = "done"
	doneJob.Percent = 100
	doneJob.Message = "Installed Harbor-managed Codex 0.174.0"
	now := time.Now().UTC()
	doneJob.FinishedAt = &now
	svc.Jobs["codex"] = doneJob
	svc.Statuses[0].Version = "0.174.0"
	svc.Statuses[0].UpdateAvailable = false
	beforeProbes := svc.ProbeCalls

	next, cmd = m.Update(appCLIJobsPolled{generation: m.cli.pollGen, jobs: svc.ListCLIJobs()})
	m = settleApp(next, cmd).(harborModel)
	if svc.ProbeCalls <= beforeProbes {
		t.Fatal("job completion did not trigger automatic re-probe")
	}
	if m.cli.statuses[0].Version != "0.174.0" || !strings.Contains(m.cli.notice, "Installed Harbor-managed Codex 0.174.0") {
		t.Fatalf("completed job state not reflected: ver=%q notice=%q", m.cli.statuses[0].Version, m.cli.notice)
	}

	// Return to list and verify Cancel (x) on a running job works cleanly.
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	runningJob := svc.Jobs["codex"]
	runningJob.Status = cliJobStatusRunning
	runningJob.FinishedAt = nil
	svc.Jobs["codex"] = runningJob
	m.cli.jobs["codex"] = runningJob
	next, cmd = m.Update(uiKey("x"))
	m = settleApp(next, cmd).(harborModel)
	if len(svc.CancelCalls) != 1 || svc.CancelCalls[0] != "codex" {
		t.Fatalf("x on running row did not cancel job: %v", svc.CancelCalls)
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
	svc.SetPathErr = errors.New("not a valid codex executable")
	next, cmd = m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "cli-set-path" || !strings.Contains(m.cli.pathErr, "not a valid") {
		t.Fatalf("invalid path should remain in editor with inline error: screen=%q err=%q", m.screen, m.cli.pathErr)
	}
	svc.SetPathErr = nil
	next, cmd = m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "cli-clients" || m.cli.statuses[0].CustomPath != "/opt/pinned/codex" {
		t.Fatalf("valid path did not save: screen=%q st=%+v", m.screen, m.cli.statuses[0])
	}

	// Force check updates (c)
	next, cmd = m.Update(uiKey("c"))
	m = settleApp(next, cmd).(harborModel)
	if svc.ForceChecks != 1 {
		t.Fatalf("expected 1 forced check, got %d", svc.ForceChecks)
	}

	// Verify collapsible "Not installed (N)" section starts collapsed and toggles with Enter.
	entries := m.cliVisibleEntries()
	// sampleCLIStatuses has 3 installed (codex, claude, opencode) + 2 missing (pi, gemini) -> 3 + 1 toggle = 4 entries.
	if len(entries) != 4 || !entries[3].isToggle || entries[3].hiddenCount != 2 {
		t.Fatalf("expected 3 active + 1 collapsed toggle (2 missing), got %+v", entries)
	}
	collapsedView := cleanUI(m.View().Content)
	if !strings.Contains(collapsedView, "Not installed (2)") || strings.Contains(collapsedView, "Gemini CLI") {
		t.Fatalf("collapsed view should show toggle and hide missing clients:\n%s", collapsedView)
	}
	m.cli.cursor = 3
	next, _ = m.Update(uiKey("enter"))
	m = next.(harborModel)
	if !m.cli.showMissing || len(m.cliVisibleEntries()) != 6 {
		t.Fatalf("Enter on toggle did not expand missing clients: show=%v count=%d", m.cli.showMissing, len(m.cliVisibleEntries()))
	}
	expandedView := cleanUI(m.View().Content)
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
	if m.screen != "help" || !strings.Contains(cleanUI(m.View().Content), "Update") {
		t.Fatalf("help missing CLI page actions: screen=%q\n%s", m.screen, cleanUI(m.View().Content))
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "cli-clients" {
		t.Fatalf("Esc from help did not return to cli-clients: %q", m.screen)
	}
}

func TestCLIClientsTUILayoutsAllSizesColorASCII(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()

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
					out := m.View().Content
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

func TestCLIClientsDualPaneFocusCycleViewportScrollAndMouse(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	_ = os.Unsetenv("NO_COLOR")

	statuses := sampleCLIStatuses()
	statuses[0].Warning = "Long advisory note explaining binary verification, symlink resolution, and compatibility checks across multiple wrapped lines in the right pane."
	svc := &fakeCLIService{
		mockCLIManagerService: mockCLIManagerService{
			Statuses: statuses,
		},
	}
	m := newHarborModel(svc)
	m.width, m.height = 100, 14 // Split mode with short bodyH so right details overflow and show scrollRail.
	m.screen = "cli-clients"
	m.cliReturn = "settings"
	m.cli.statuses = statuses

	if !m.cliIsSplit() {
		t.Fatal("expected 100x14 cli-clients to use split mode")
	}

	// Left pane active initially: "> ● Codex" on left, inactive header (no ▸) on right, "⇥ pane" hint.
	leftRaw := m.View().Content
	leftView := cleanUI(leftRaw)
	if !strings.Contains(leftView, "> ● Codex") || strings.Contains(leftView, "▸ Codex") {
		t.Fatalf("initial split view should focus left pane, not right:\n%s", leftView)
	}
	if !strings.Contains(leftView, "⇥ pane") {
		t.Fatalf("initial split footer missing ⇥ pane hint:\n%s", leftView)
	}
	if !strings.Contains(leftView, "█") {
		t.Fatalf("overflowing right detail pane missing scrollRail thumb:\n%s", leftView)
	}
	for idx, rawLine := range strings.Split(leftRaw, "\n") {
		line := ansi.Strip(rawLine)
		if strings.Contains(line, "…█") || strings.Contains(line, "…│") {
			t.Fatalf("split right pane line %d collided ellipsis with scrollRail: %q", idx, line)
		}
	}

	// Tab through real harborModel.Update (via updatePage allowlist) switches focus to right pane:
	// right header shows "▸ Codex", left dims "> ", footer shows "⇥ list".
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(harborModel)
	if !m.cli.rightActive {
		t.Fatal("Tab through harborModel.Update did not activate right pane")
	}
	rightView := cleanUI(m.View().Content)
	if !strings.Contains(rightView, "▸ Codex") || strings.Contains(rightView, "> ● Codex") {
		t.Fatalf("right-active split view should show ▸ Codex and dim left cursor:\n%s", rightView)
	}
	if !strings.Contains(rightView, "⇥ list") {
		t.Fatalf("right-active split footer missing ⇥ list hint:\n%s", rightView)
	}

	// Scroll right pane with down/j/pgdown and ensure clampScroll prevents phantom offset past bottom.
	page, _ := m.cliPage()
	if page.MaxScroll <= 0 {
		t.Fatalf("expected overflowing right pane MaxScroll > 0, got %d", page.MaxScroll)
	}
	for i := 0; i < 30; i++ {
		next, _ = m.Update(uiKey("j"))
		m = next.(harborModel)
	}
	if m.cli.previewScroll != page.MaxScroll {
		t.Fatalf("previewScroll accumulated phantom offset: got %d want %d", m.cli.previewScroll, page.MaxScroll)
	}
	next, _ = m.Update(uiKey("k"))
	m = next.(harborModel)
	if m.cli.previewScroll != page.MaxScroll-1 {
		t.Fatalf("single k from bottom did not step back cleanly: got %d want %d", m.cli.previewScroll, page.MaxScroll-1)
	}

	// Esc while rightActive returns focus to left pane without exiting cli-clients!
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "cli-clients" || m.cli.rightActive {
		t.Fatalf("Esc from right pane should return to left list: screen=%q rightActive=%v", m.screen, m.cli.rightActive)
	}

	// Shift+Tab through harborModel.Update toggles rightActive back on, and Tab toggles back to left pane.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	m = next.(harborModel)
	if !m.cli.rightActive {
		t.Fatal("Shift+Tab through harborModel.Update did not toggle rightActive back on")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(harborModel)
	if m.cli.rightActive {
		t.Fatal("Tab through harborModel.Update did not return focus to left pane")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(harborModel)

	// Clicking a left row while rightActive focuses left pane first without opening cli-detail.
	page, _ = m.cliPage()
	var codexHit, rightPaneHit uiRect
	for _, h := range page.Hits {
		if h.ID == "cli-row:codex" {
			codexHit = h
		}
		if h.ID == "cli-pane:right" {
			rightPaneHit = h
		}
	}
	if codexHit.W == 0 || rightPaneHit.W == 0 {
		t.Fatalf("missing split hits: codex=%+v rightPane=%+v", codexHit, rightPaneHit)
	}
	next, _ = m.Update(tea.MouseClickMsg{X: codexHit.X, Y: codexHit.Y, Button: tea.MouseLeft})
	m = next.(harborModel)
	if m.screen != "cli-clients" || m.cli.rightActive {
		t.Fatalf("clicking left row while rightActive should return to left pane: screen=%q right=%v", m.screen, m.cli.rightActive)
	}

	// Clicking right pane sets rightActive = true; wheel over right pane scrolls previewScroll; wheel over left moves cursor & resets previewScroll.
	next, _ = m.Update(tea.MouseClickMsg{X: rightPaneHit.X + 1, Y: rightPaneHit.Y + 1, Button: tea.MouseLeft})
	m = next.(harborModel)
	if !m.cli.rightActive {
		t.Fatal("left-clicking right pane did not set rightActive")
	}
	m.cli.previewScroll = 0
	next, _ = m.Update(tea.MouseWheelMsg{X: rightPaneHit.X + 1, Y: rightPaneHit.Y + 1, Button: tea.MouseWheelDown})
	m = next.(harborModel)
	if m.cli.previewScroll != 1 || m.cli.cursor != 0 {
		t.Fatalf("wheel over right pane should scroll preview only: scroll=%d cursor=%d", m.cli.previewScroll, m.cli.cursor)
	}
	next, _ = m.Update(tea.MouseWheelMsg{X: codexHit.X, Y: codexHit.Y, Button: tea.MouseWheelDown})
	m = next.(harborModel)
	if m.cli.cursor != 1 || m.cli.previewScroll != 0 {
		t.Fatalf("wheel over left pane should move cursor and reset previewScroll: cursor=%d scroll=%d", m.cli.cursor, m.cli.previewScroll)
	}

	// Esc while rightActive -> leftActive -> second Esc exits cli-clients to Settings.
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "cli-clients" || m.cli.rightActive {
		t.Fatalf("first Esc should return to left pane: screen=%q right=%v", m.screen, m.cli.rightActive)
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.settings == nil || m.screen != "sessions" {
		t.Fatalf("second Esc should exit cli-clients to Settings: screen=%q settings=%v", m.screen, m.settings)
	}
}

func TestCLIUpdatingSharedProgressBarViewportScrollAndClamp(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")

	longLogs := make([]string, 35)
	for i := range longLogs {
		longLogs[i] = fmt.Sprintf("step-%02d: downloading %s 80%%", i, strings.Repeat("chunk", 12))
	}
	job := cliUpdateJob{
		JobID:          "job-vp",
		ClientID:       "codex",
		ClientName:     "Codex",
		FromVersion:    "0.172.0",
		TargetVersion:  "0.174.0",
		Method:         "managed",
		DisplayCommand: "Harbor-managed install",
		Status:         cliJobStatusRunning,
		Stage:          cliStageDownloading,
		Downloaded:     42 * 1024 * 1024,
		TotalBytes:     100 * 1024 * 1024,
		Percent:        42,
		SpeedBPS:       10 * 1024 * 1024,
		TabID:          "tab-1",
		LogTail:        longLogs,
		StartedAt:      time.Now().Add(-5 * time.Second).UTC(),
	}

	svc := &fakeCLIService{
		mockCLIManagerService: mockCLIManagerService{
			Statuses: sampleCLIStatuses(),
			Jobs:     map[string]cliUpdateJob{"codex": job},
		},
	}
	m := newHarborModel(svc)
	m.screen = "cli-updating"
	m.cli.statuses = sampleCLIStatuses()
	m.cli.jobs = map[string]cliUpdateJob{"codex": job}
	m.cli.watchingClientID = "codex"

	// 1. Unicode mode: shared uiProgressBar uses ▆ and %, with viewport scroll + clampScroll.
	t.Setenv("AGENT_HARBOR_ASCII", "")
	_ = os.Unsetenv("NO_COLOR")
	for _, sz := range [][2]int{{100, 20}, {80, 24}, {60, 24}} {
		m.width, m.height = sz[0], sz[1]
		m.cli.updatingScroll = 0
		page, ok := m.cliPage()
		if !ok || page.MaxScroll <= 0 {
			t.Fatalf("%dx%d expected overflowing cli-updating MaxScroll > 0, got ok=%v max=%d", sz[0], sz[1], ok, page.MaxScroll)
		}
		raw := page.view()
		plain := cleanUI(raw)
		if !strings.Contains(plain, "▆") || !strings.Contains(plain, "42%") {
			t.Fatalf("%dx%d missing shared uiProgressBar ▆ or 42%%:\n%s", sz[0], sz[1], plain)
		}
		if !strings.Contains(plain, "█") {
			t.Fatalf("%dx%d missing viewport scrollRail:\n%s", sz[0], sz[1], plain)
		}
		for idx, rawLine := range strings.Split(raw, "\n") {
			if w := ansi.StringWidth(rawLine); w > sz[0] {
				t.Fatalf("%dx%d line %d overflowed (%d > %d): %q", sz[0], sz[1], idx, w, sz[0], rawLine)
			}
			line := ansi.Strip(rawLine)
			if sz[0] < 90 && (strings.Contains(line, "…█") || strings.Contains(line, "…│") || strings.Contains(line, "%█") || strings.Contains(line, "%│")) {
				t.Fatalf("%dx%d line %d violated 1-cell breathing gap before scrollRail: %q", sz[0], sz[1], idx, line)
			}
		}

		// Repeated pgdown/j/wheel past bottom must clamp to MaxScroll with zero phantom offset.
		for i := 0; i < 20; i++ {
			next, _ := m.Update(uiKey("pgdown"))
			m = next.(harborModel)
		}
		if m.cli.updatingScroll != page.MaxScroll {
			t.Fatalf("%dx%d updatingScroll exceeded MaxScroll: got %d want %d", sz[0], sz[1], m.cli.updatingScroll, page.MaxScroll)
		}
		next, _ := m.Update(uiKey("k"))
		m = next.(harborModel)
		if m.cli.updatingScroll != page.MaxScroll-1 {
			t.Fatalf("%dx%d k from bottom did not step back immediately: got %d want %d", sz[0], sz[1], m.cli.updatingScroll, page.MaxScroll-1)
		}
		next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
		m = next.(harborModel)
		if m.cli.updatingScroll != page.MaxScroll-2 {
			t.Fatalf("%dx%d wheel up did not decrement updatingScroll: got %d want %d", sz[0], sz[1], m.cli.updatingScroll, page.MaxScroll-2)
		}
		// Title stays pinned at row 0 even when scrolled to bottom!
		scrolledLines := strings.Split(m.View().Content, "\n")
		if !strings.Contains(ansi.Strip(scrolledLines[0]), "Updating Codex") {
			t.Fatalf("%dx%d title was not pinned while scrolled: row 0 = %q", sz[0], sz[1], ansi.Strip(scrolledLines[0]))
		}
	}

	// 2. Succeeded state renders 100%, ASCII mode renders # and -, NO_COLOR emits zero ANSI.
	doneJob := job
	doneJob.Status = cliJobStatusSucceeded
	doneJob.Stage = cliStageDone
	doneJob.Percent = 100
	doneJob.Message = "Updated Codex"
	m.cli.jobs["codex"] = doneJob
	m.cli.updatingScroll = 0
	m.width, m.height = 80, 24

	t.Setenv("AGENT_HARBOR_ASCII", "1")
	asciiView := cleanUI(m.View().Content)
	if !strings.Contains(asciiView, "#") || !strings.Contains(asciiView, "100%") || strings.Contains(asciiView, "▆") {
		t.Fatalf("ASCII succeeded view missing # / 100%% or leaked ▆:\n%s", asciiView)
	}

	t.Setenv("AGENT_HARBOR_ASCII", "")
	t.Setenv("NO_COLOR", "1")
	noColorRaw := m.View().Content
	if strings.Contains(noColorRaw, "\x1b[") {
		t.Fatalf("cli-updating NO_COLOR=1 emitted ANSI escapes:\n%q", noColorRaw)
	}
	if !strings.Contains(noColorRaw, "100%") {
		t.Fatalf("cli-updating NO_COLOR=1 missing 100%%:\n%s", noColorRaw)
	}
	m.cli.jobs["codex"] = cliUpdateJob{
		ClientID: "codex", ClientName: "Codex", Status: cliJobStatusRunning,
		Stage: cliStageRunning, DisplayCommand: "codex update",
		LogTail: []string{"Starting: codex update", "Checking release channel"},
	}
	indeterminate := m.View().Content
	if !strings.Contains(indeterminate, "Running command") || !strings.Contains(indeterminate, "Checking release channel") ||
		strings.Contains(indeterminate, "0%") || strings.Contains(indeterminate, "Starting:") {
		t.Fatalf("indeterminate job must show one current phase and its output:\n%s", indeterminate)
	}
	const reason = "Simulated network failure"
	failed := m.cli.jobs["codex"]
	failed.Status, failed.Error = cliJobStatusFailed, "update failed: exit status 1 ("+reason+")"
	failed.LogTail = append(failed.LogTail, reason, "Error: "+failed.Error)
	m.cli.jobs["codex"] = failed
	for _, width := range []int{105, 39} {
		m.width = width
		view := ansi.Strip(m.View().Content)
		if strings.Count(view, reason) != 1 || strings.Contains(view, "Error: update failed") || !strings.Contains(view, "Checking release channel") {
			t.Fatalf("failed update at width %d must show its reason once and keep other output:\n%s", width, view)
		}
	}
}

func TestCLIClientsNarrowOverflowRailBreathingGapAndDetailClamp(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	_ = os.Unsetenv("NO_COLOR")

	now := time.Now().UTC()
	many := make([]cliStatus, 24)
	for i := range many {
		many[i] = cliStatus{
			ID:              fmt.Sprintf("cli-%02d", i),
			Name:            fmt.Sprintf("Client LongName %02d", i),
			BinaryName:      fmt.Sprintf("cli%02d", i),
			Installed:       true,
			Source:          cliSourceSystem,
			SourceDetail:    "System PATH",
			Path:            fmt.Sprintf("/usr/local/bin/cli-%02d-very-long-executable-path", i),
			Version:         fmt.Sprintf("1.2.%02d-beta.20261202", i),
			LatestVersion:   "2.0.0",
			UpdateAvailable: true,
			Compatibility:   cliCompatCompatible,
			CheckedAt:       &now,
			Warning:         strings.Repeat("Detailed warning text for scroll clamping verification. ", 12),
		}
	}

	svc := &fakeCLIService{
		mockCLIManagerService: mockCLIManagerService{Statuses: many},
	}
	m := newHarborModel(svc)
	m.screen = "cli-clients"
	m.cli.statuses = many

	for _, sz := range [][2]int{{80, 24}, {60, 24}} {
		m.width, m.height = sz[0], sz[1]
		if m.cliIsSplit() {
			t.Fatalf("%dx%d should not split", sz[0], sz[1])
		}
		raw := m.View().Content
		out := cleanUI(raw)
		if !strings.Contains(out, "█") {
			t.Fatalf("%dx%d narrow list with 24 items missing scrollRail thumb:\n%s", sz[0], sz[1], out)
		}
		for idx, rawLine := range strings.Split(raw, "\n") {
			if w := ansi.StringWidth(rawLine); w > sz[0] {
				t.Fatalf("%dx%d line %d overflowed (%d > %d): %q", sz[0], sz[1], idx, w, sz[0], rawLine)
			}
			line := ansi.Strip(rawLine)
			if strings.Contains(line, "…█") || strings.Contains(line, "…│") || strings.Contains(line, "↑█") || strings.Contains(line, "↑│") {
				t.Fatalf("%dx%d line %d violated 1-cell breathing gap before scrollRail: %q", sz[0], sz[1], idx, line)
			}
			// Check every body row ending in a rail glyph has a space immediately before it.
			runes := []rune(line)
			if len(runes) >= 2 && (runes[len(runes)-1] == '█' || runes[len(runes)-1] == '│') {
				if runes[len(runes)-2] != ' ' {
					t.Fatalf("%dx%d line %d touched scrollRail (%q): %q", sz[0], sz[1], idx, string(runes[len(runes)-2:]), line)
				}
			}
		}
	}

	// Verify cli-detail and cli-confirm-update clamp scroll cleanly without phantom offset.
	m.width, m.height = 60, 14
	m.screen = "cli-detail"
	m.cli.detailScroll = 0
	detailPage, _ := m.cliPage()
	if detailPage.MaxScroll <= 0 {
		t.Fatalf("expected cli-detail MaxScroll > 0 at 60x14, got %d", detailPage.MaxScroll)
	}
	for i := 0; i < 20; i++ {
		next, _ := m.Update(uiKey("j"))
		m = next.(harborModel)
	}
	if m.cli.detailScroll != detailPage.MaxScroll {
		t.Fatalf("cli-detail detailScroll exceeded MaxScroll: got %d want %d", m.cli.detailScroll, detailPage.MaxScroll)
	}

	m.screen = "cli-confirm-update"
	plan := cliUpdatePlan{
		ClientID:       "cli-00",
		ClientName:     "Client LongName 00",
		CurrentVersion: "1.2.00",
		TargetVersion:  "2.0.0",
		InstallSource:  cliInstallSourceOfficial,
		Method:         "command",
		DisplayCommand: "brew upgrade cli-00",
		Warning:        strings.Repeat("Important update warning message. ", 10),
		Note:           strings.Repeat("Additional operational guidance note. ", 10),
	}
	m.cli.plan = &plan
	m.cli.confirmScroll = 0
	confirmPage, _ := m.cliPage()
	if confirmPage.MaxScroll <= 0 {
		t.Fatalf("expected cli-confirm-update MaxScroll > 0 at 60x14, got %d", confirmPage.MaxScroll)
	}
	for i := 0; i < 20; i++ {
		next, _ := m.Update(uiKey("pgdown"))
		m = next.(harborModel)
	}
	if m.cli.confirmScroll != confirmPage.MaxScroll {
		t.Fatalf("cli-confirm-update confirmScroll exceeded MaxScroll: got %d want %d", m.cli.confirmScroll, confirmPage.MaxScroll)
	}
}

func TestCLIClientsWheelBurstAndNoSpuriousPreviewEllipsis(t *testing.T) {
	statuses := sampleCLIStatuses()
	// Short path so right preview rows fit well inside 140-col split without legitimate truncation.
	statuses[0].Path = "/bin/codex"
	statuses[0].ResolvedPath = "/bin/codex"
	statuses[0].SHA256 = "abcd1234"
	svc := &fakeCLIService{
		statuses:              statuses,
		mockCLIManagerService: mockCLIManagerService{Statuses: statuses},
	}
	m := newHarborModel(svc)
	m.width, m.height = 140, 32
	m.screen = "cli-clients"
	m.cli.statuses = statuses

	plain := cleanUI(m.View().Content)
	for idx, ln := range strings.Split(plain, "\n") {
		if idx >= 1 && idx <= 12 && strings.Contains(ln, "│") {
			_, rightPart, _ := strings.Cut(ln, "│")
			if strings.HasSuffix(strings.TrimRight(rightPart, " "), "…") {
				t.Fatalf("short preview line %d has spurious trailing ellipsis: %q", idx, ln)
			}
		}
	}

	// Coalesced wheelBurstMsg moves left list cursor by accumulated steps.
	next, _ := m.Update(wheelBurstMsg{mouse: tea.MouseWheelMsg{X: 4, Y: 4}, steps: 2})
	m = next.(harborModel)
	if m.cli.cursor != 2 {
		t.Fatalf("expected wheelBurstMsg(steps=2) on left pane to move cursor to 2, got %d", m.cli.cursor)
	}

	// Coalesced wheelBurstMsg over right pane scrolls previewScroll when content overflows.
	m.cli.statuses[0].Warning = strings.Repeat("Compat note requiring vertical scroll in compact split pane. ", 4)
	m.width, m.height = 100, 13
	m.cli.cursor = 0
	layout, _, _ := m.cliListLayout()
	rightX := 1 + layout.LeftWidth + uiColumnDividerWidth + 2
	next, _ = m.Update(wheelBurstMsg{mouse: tea.MouseWheelMsg{X: rightX, Y: 3}, steps: 3})
	m = next.(harborModel)
	if m.cli.previewScroll != 3 {
		t.Fatalf("expected wheelBurstMsg(steps=3) over right pane to set previewScroll=3, got %d", m.cli.previewScroll)
	}
}
