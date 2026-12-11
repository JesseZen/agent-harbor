package main

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestNewSessionResizeKeepsModelDrawerEscapeLayers(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.width, m.height = 160, 45
	m.screen, m.formActive, m.formFocus = "new-form", true, formModel
	m.draft = sessionDraft{
		Name: "Keep this draft", Client: agyClient, Connection: "local",
		AGYOptions: &agyOptions{Model: "gemini-4-neon-high"},
	}
	m.agyModels = []agyModelCandidate{{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)"}}
	next, _ := m.Update(uiKey("enter"))
	next, _ = next.Update(uiKey("/"))
	next, _ = next.Update(uiKey("neon"))
	m = next.(harborModel)
	if m.formPane != "right" || m.formDrawerMode != "search" || m.input.Value() != "neon" {
		t.Fatalf("search did not open: pane=%q mode=%q query=%q", m.formPane, m.formDrawerMode, m.input.Value())
	}
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(harborModel)
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Antigravity model") || !strings.Contains(view, "neon") {
		t.Errorf("resize hid the active model drawer:\n%s", view)
	}
	for _, step := range []struct{ pane, mode string }{{"right", "search"}, {"right", ""}, {"left", ""}} {
		next, _ = m.Update(uiKey("esc"))
		m = next.(harborModel)
		if m.screen != "new-form" || !m.formActive || m.formPane != step.pane || m.formDrawerMode != step.mode || m.input.Value() != "" {
			t.Fatalf("Esc wanted pane=%q mode=%q, got screen=%q active=%v pane=%q mode=%q query=%q",
				step.pane, step.mode, m.screen, m.formActive, m.formPane, m.formDrawerMode, m.input.Value())
		}
		if m.draft.Name != "Keep this draft" || m.draft.AGYOptions.Model != "gemini-4-neon-high" {
			t.Fatalf("Esc changed the draft: %+v", m.draft)
		}
	}
	m = appKey(m, "esc").(harborModel)
	if m.screen != "new-form" || !strings.Contains(ansi.Strip(m.View().Content), "Discard session draft?") {
		t.Fatalf("leaving an edited form did not request confirmation:\n%s", ansi.Strip(m.View().Content))
	}
	m = appKey(m, "esc").(harborModel)
	if m.screen != "new-form" || strings.Contains(ansi.Strip(m.View().Content), "Discard session draft?") ||
		m.draft.Name != "Keep this draft" || m.draft.AGYOptions.Model != "gemini-4-neon-high" {
		t.Fatalf("cancelling discard did not restore the draft: screen=%q draft=%+v", m.screen, m.draft)
	}
	m = appKey(appKey(m, "esc"), "y").(harborModel)
	if m.screen != "sessions" || m.formActive {
		t.Fatalf("confirmed discard did not leave the form: screen=%q active=%v", m.screen, m.formActive)
	}
}

func TestNewSessionStartsWithCleanDraft(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "new-project-loading"
	m.draft.Name = "old draft"
	m.formDiscardConfirm = true
	next, _ := m.Update(appNewReady{
		generation: m.generation,
		environment: appEnvironment{
			Directory: t.TempDir(), CodexOptions: codexOptions{ReasoningEffort: "high"},
		},
	})
	m = next.(harborModel)
	if m.screen != "new-form" || !m.formActive || m.formDiscardConfirm || m.draft.Name != "" {
		t.Fatalf("new form reused an old draft or prompt: screen=%q active=%v confirm=%v draft=%+v",
			m.screen, m.formActive, m.formDiscardConfirm, m.draft)
	}
	m = appKey(m, "esc").(harborModel)
	if m.screen != "sessions" || m.formActive || m.formDiscardConfirm {
		t.Fatal("Esc prompted to discard an untouched form with prefilled defaults")
	}
}

func TestNewSessionDiscardConfirmationActions(t *testing.T) {
	for _, tc := range []struct {
		action         string
		focusKeys      []string
		mouse, discard bool
	}{
		{action: "esc"}, {action: "n"}, {action: "enter"},
		{action: "new-keep-draft", mouse: true},
		{action: "y", discard: true}, {action: "new-discard", mouse: true, discard: true},
		{action: "enter", focusKeys: []string{"tab"}, discard: true},
		{action: "enter", focusKeys: []string{"left", "shift+tab"}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			m := newHarborModel(&fakeApplicationService{})
			m.screen, m.formActive, m.draft.Name = "new-form", true, "keep-draft"
			base := m.renderedPage()
			m = appKey(m, "esc").(harborModel)
			if !m.formDiscardConfirm {
				t.Fatal("Esc did not open the discard confirmation")
			}
			for _, id := range []string{winBackID, winCloseID} {
				hit, ok := findPageHit(base, id)
				if !ok || m.renderedPage().target(hit.X, hit.Y) != "" {
					t.Fatalf("window control %q was missing from the workbench or active under the modal", id)
				}
				next, cmd := m.Update(tea.MouseClickMsg{X: hit.X, Y: hit.Y, Button: tea.MouseLeft})
				m = next.(harborModel)
				if !m.formDiscardConfirm || isQuitCmd(cmd) {
					t.Fatalf("clicking %q behind the modal changed the draft flow", id)
				}
			}
			for _, key := range tc.focusKeys {
				m = appKey(m, key).(harborModel)
			}
			var msg tea.Msg = uiKey(tc.action)
			if tc.mouse {
				hit, ok := findPageHit(m.renderedPage(), tc.action)
				if !ok {
					t.Fatalf("confirmation is missing %q", tc.action)
				}
				msg = tea.MouseClickMsg{X: hit.X, Y: hit.Y, Button: tea.MouseLeft}
			}
			next, cmd := m.Update(msg)
			m = next.(harborModel)
			if m.formDiscardConfirm || isQuitCmd(cmd) {
				t.Fatal("action left the confirmation open or closed the popup")
			}
			if tc.discard {
				if m.screen != "sessions" || m.formActive {
					t.Fatal("confirm did not discard the draft")
				}
			} else if m.screen != "new-form" || !m.formActive || m.draft.Name != "keep-draft" {
				t.Fatal("dismissal did not return to the edited draft")
			}
		})
	}
}

func TestNewSessionCloseKeepsInlineDraftUntilConfirmed(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen, m.formActive, m.formNameEditing = "new-form", true, true
	m.input.SetValue("unsaved-name")
	base := m.renderedPage()
	hit, ok := findPageHit(base, winCloseID)
	if !ok {
		t.Fatal("workbench has no close control")
	}
	close := tea.MouseClickMsg{X: hit.X, Y: hit.Y, Button: tea.MouseLeft}
	next, _ := m.Update(close)
	m = next.(harborModel)
	if !m.formDiscardConfirm || !strings.Contains(ansi.Strip(m.View().Content), "Discard the draft and close Harbor?") {
		t.Fatal("closing an edited name opens the wrong confirmation")
	}
	m = appKey(m, "enter").(harborModel)
	if m.formDiscardConfirm || !m.formNameEditing || m.input.Value() != "unsaved-name" {
		t.Fatal("cancelling Close lost the inline name edit")
	}
	m = appKey(m, "ctrl+c").(harborModel)
	_, cmd := m.Update(uiKey("y"))
	if !isQuitCmd(cmd) {
		t.Fatal("confirmed Close did not quit")
	}
}

func TestNewSessionWorkbenchDualPaneSteppersTabDrawersAndNarrowFallback(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("HERDR_ACTIVE_PANE_CWD", "")
	t.Setenv("AGENT_HARBOR_BRIDGE_LAUNCH_CWD", "")
	t.Setenv("NO_COLOR", "")
	_ = os.Unsetenv("NO_COLOR")

	projA := t.TempDir()
	projB := t.TempDir()

	codexA := profileBinding{WorkspaceID: "ws", ProfileID: "prof-a", Client: "codex", EnvironmentID: "env-a"}

	fake := &fakeApplicationService{
		ProfileRecords: []profile{
			{ID: "prof-a", WorkspaceID: "ws", Name: "Default", Kind: profileExisting, Clients: []profileClientHome{{ID: "env-a", Client: "codex", Home: "/tmp/codex-a"}}},
			{ID: "prof-b", WorkspaceID: "ws", Name: "Work", Kind: profileIsolated, Clients: []profileClientHome{{ID: "env-b", Client: "codex", Home: "/tmp/codex-b", LastCodexOptions: (&codexOptions{ServiceTier: "fast"}).saved()}}},
			{ID: "prof-agy", WorkspaceID: "ws", Name: "Antigravity environment", Kind: profileExisting, Clients: []profileClientHome{{ID: "env-agy", Client: agyClient, Home: "/tmp/agy"}}},
		},
		Reports: []instanceReport{
			{magpieInstance: magpieInstance{ID: "managed", Kind: "managed", Name: "Harbor gateway", Address: "http://127.0.0.1:3425"}, Health: instanceVerified},
		},
		Models: []catalogModel{
			{ID: "auto/coding", MagpieLabel: "Coding · routing group", SupportedEfforts: []string{"low", "high"}},
			{ID: "aihub/gpt-6.2-sol", OwnedBy: "aihub", SupportsResponsesLite: true, SupportedEfforts: []string{"low", "medium", "high", "xhigh"}},
		},
	}
	agySvc := &agyOptionUIService{
		fakeApplicationService: fake,
		modelChoices: agyModelChoices{
			Models: []agyModelCandidate{
				{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)"},
				{ID: "gemini-4-neon-low", DisplayName: "Gemini 4 Neon (Low)"},
				{ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6 (Thinking)"},
			},
		},
	}

	m := newHarborModel(agySvc)
	m.width, m.height = 105, 33
	m.formActive = true
	m.screen = "new-form"
	m.formFocus = formProject
	m.profiles = fake.ProfileRecords
	m.environment = appEnvironment{
		Profile:      &codexA,
		Directory:    projA,
		Projects:     []string{projA, projB},
		CodexVersion: "0.172.0",
		AGYVersion:   "1.5.18",
		Clients:      []clientCapability{{Target: agyIntegrationTarget, Label: agyLabel, Command: agyClient, Available: true}},
	}
	m.draft = sessionDraft{
		Profile:    &codexA,
		Client:     "codex",
		Connection: "local",
		Directory:  projA,
	}

	var state tea.Model = m
	press := func(keys ...string) {
		for _, k := range keys {
			next, cmd := state.Update(uiKey(k))
			state = settleApp(next, cmd)
		}
	}
	pressKey := func(msg tea.KeyPressMsg) {
		next, cmd := state.Update(msg)
		state = settleApp(next, cmd)
	}

	// 1. Wide workbench renders split divider, Workspace/Runtime bands, no decorative field emojis, and Project drawer on right.
	view := cleanUI(state.View().Content)
	for _, want := range []string{"Workspace", "Runtime", "Project", "Client", "Profile", "Connection", "Model", "Options", "Name", "Project directory", "Ready · ^S Create", "│"} {
		if !strings.Contains(view, want) {
			t.Fatalf("wide workbench missing %q:\n%s", want, view)
		}
	}
	for _, emoji := range []string{"📂", "🤖", "🔌", "🧠", "🎛️", "💬"} {
		if strings.Contains(view, emoji) {
			t.Fatalf("unexpected legacy field emoji %q in workbench:\n%s", emoji, view)
		}
	}

	// 2. Tab enters Right Project Drawer -> select projB -> Enter applies and returns to Left!
	pressKey(tea.KeyPressMsg{Code: tea.KeyTab})
	if cur := state.(harborModel); cur.formPane != "right" {
		t.Fatalf("Tab did not focus right pane: %q", cur.formPane)
	}
	press("down", "enter")
	if cur := state.(harborModel); cur.formPane != "left" || cur.draft.Directory != projB {
		t.Fatalf("Project drawer did not apply projB and return left: pane=%q dir=%q want=%q", cur.formPane, cur.draft.Directory, projB)
	}

	// 3. Move down to Client, then Profile -> inline ←/→ switches Profile Default -> Work!
	press("down", "down", "right")
	if cur := state.(harborModel); cur.draft.Profile == nil || cur.draft.Profile.ProfileID != "prof-b" || codexOptionsValue(cur.draft.CodexOptions).ServiceTier != "fast" {
		t.Fatalf("inline Profile stepper did not switch to Work profile: profile=%+v opts=%+v", state.(harborModel).draft.Profile, state.(harborModel).draft.CodexOptions)
	}

	// 4. Move down to Connection -> inline → switches Native -> Magpie and prefetches gateway & models!
	press("down", "right")
	cur := state.(harborModel)
	if cur.draft.Connection != "magpie" || cur.draft.Instance != "managed" || len(cur.models) != 2 {
		t.Fatalf("inline Connection stepper did not switch to Magpie and prefetch catalog: conn=%q inst=%q models=%d", cur.draft.Connection, cur.draft.Instance, len(cur.models))
	}
	// Readiness warns that a model still needs to be chosen!
	if !strings.Contains(cleanUI(state.View().Content), "Select a Magpie model") {
		t.Fatalf("expected readiness hint to select a Magpie model:\n%s", cleanUI(state.View().Content))
	}

	// 5. Move down to Model -> Enter focuses Right Magpie Model Drawer -> ↓ to aihub/gpt-6.2-sol -> → sets effort low -> → medium -> → high -> Enter applies!
	press("down", "enter")
	if state.(harborModel).formPane != "right" {
		t.Fatal("Enter on Model in wide mode did not focus right Model drawer")
	}
	press("down", "right", "right", "right", "enter")
	cur = state.(harborModel)
	if cur.formPane != "left" || cur.draft.Model != "aihub/gpt-6.2-sol" || codexOptionsValue(cur.draft.CodexOptions).ReasoningEffort != "high" || !fake.Acknowledged["managed"] {
		t.Fatalf("right Magpie Model drawer apply failed: pane=%q model=%q opts=%+v", cur.formPane, cur.draft.Model, cur.draft.CodexOptions)
	}
	if !strings.Contains(cleanUI(state.View().Content), "Ready · ^S Create") || !strings.Contains(cleanUI(state.View().Content), "Lite") {
		t.Fatalf("expected Ready + Lite summary after picking Lite model:\n%s", cleanUI(state.View().Content))
	}

	// 6. Move down to Options -> Tab enters Right Quick Options Drawer -> adjust Status line to Harbor inline -> Tab returns left!
	press("down")
	pressKey(tea.KeyPressMsg{Code: tea.KeyTab})
	if state.(harborModel).formPane != "right" {
		t.Fatal("Tab on Options did not focus right Options drawer")
	}
	// Navigate to last option (Status line) via up (wraps to last) and cycle right -> Harbor!
	press("up", "right")
	pressKey(tea.KeyPressMsg{Code: tea.KeyTab})
	cur = state.(harborModel)
	if cur.formPane != "left" || codexOptionsValue(cur.draft.CodexOptions).StatusLine != "harbor" {
		t.Fatalf("inline right Options drawer did not toggle Status line=harbor: pane=%q opts=%+v", cur.formPane, cur.draft.CodexOptions)
	}

	// 7. Move down to Name -> Enter edits inline -> type name -> Enter saves!
	press("down", "enter")
	for _, r := range "workbench-run" {
		pressKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	press("enter")
	if cur := state.(harborModel); cur.formNameEditing || cur.draft.Name != "workbench-run" {
		t.Fatalf("inline Name save failed: editing=%v name=%q", cur.formNameEditing, cur.draft.Name)
	}

	// 8. Switch Client inline (Codex -> Antigravity): Connection becomes readonly & skipped by Up/Down, AGY model drawer works in right pane!
	cur = state.(harborModel)
	cur.formFocus = formClient
	state = cur
	press("right")
	cur = state.(harborModel)
	if cur.selectedClient() != agyClient || cur.draft.Profile == nil || cur.draft.Profile.ProfileID != "prof-agy" {
		t.Fatalf("inline Client stepper did not switch to AGY: client=%q profile=%+v", cur.selectedClient(), cur.draft.Profile)
	}
	// Down from Client must skip readonly Connection and land directly on Model!
	press("down")
	if state.(harborModel).formFocus != formModel {
		t.Fatalf("Down from AGY Client did not skip readonly Connection to Model: got focus=%d", state.(harborModel).formFocus)
	}
	press("enter", "down", "left", "right", "enter")
	if cur := state.(harborModel); cur.formPane != "left" || cur.draft.AGYOptions == nil || cur.draft.AGYOptions.Model != "gemini-4-neon-high" {
		t.Fatalf("right AGY Model drawer apply failed: pane=%q opts=%+v", cur.formPane, cur.draft.AGYOptions)
	}

	// 9. Pressure-test all sizes (160x45, 105x33, 100x30, 80x24, 60x24, 48x12, 45x12) + NO_COLOR + ASCII for zero overflow.
	for _, mode := range []string{"color", "no-color", "ascii"} {
		switch mode {
		case "color":
			_ = os.Unsetenv("NO_COLOR")
			_ = os.Unsetenv("AGENT_HARBOR_ASCII")
		case "no-color":
			t.Setenv("NO_COLOR", "1")
			_ = os.Unsetenv("AGENT_HARBOR_ASCII")
		case "ascii":
			t.Setenv("NO_COLOR", "1")
			t.Setenv("AGENT_HARBOR_ASCII", "1")
		}
		for _, sz := range [][2]int{{160, 45}, {105, 33}, {100, 30}, {80, 24}, {60, 24}, {48, 12}, {45, 12}} {
			resized, _ := state.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			frame := resized.View().Content
			lines := strings.Split(frame, "\n")
			if len(lines) != sz[1] {
				t.Fatalf("mode=%s size=%v height=%d want %d", mode, sz, len(lines), sz[1])
			}
			for _, ln := range lines {
				if ansi.StringWidth(ln) > sz[0] {
					t.Fatalf("mode=%s size=%v overflow (%d > %d): %q", mode, sz, ansi.StringWidth(ln), sz[0], ln)
				}
				if mode == "ascii" {
					for _, r := range ln {
						if r > 127 {
							t.Fatalf("ascii size=%v non-ASCII rune %q in %q", sz, r, ln)
						}
					}
				}
			}
		}
	}
}

func TestOptionsSteppersTabPaneAndCLIClientsJumpFromNewSession(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	svc := &fakeCLIService{statuses: sampleCLIStatuses()}
	m := newHarborModel(svc)
	m.width, m.height = 105, 33
	m.formActive = true
	m.screen = "new-form"
	m.formFocus = formClient
	m.environment = appEnvironment{Directory: t.TempDir(), CodexVersion: "0.172.0"}
	m.formInitialDraft = sessionDraft{Directory: m.environment.Directory, Connection: "local"}
	m.draft = m.formInitialDraft
	m.draft.Name = "keep-draft"

	// 1. Press 'c' on Client in New session -> jumps to CLI clients; Esc returns straight back to New session preserving draft!
	var state tea.Model = m
	next, cmd := state.Update(uiKey("c"))
	state = settleApp(next, cmd)
	if cur := state.(harborModel); cur.screen != "cli-clients" || cur.cliReturn != "new-form" {
		t.Fatalf("pressing c on Client did not jump to cli-clients: screen=%q return=%q", cur.screen, cur.cliReturn)
	}
	// On wide CLI clients, Codex (row 0) has UpdateAvailable=true -> Enter opens cli-confirm-update directly, while 'i' opens Details!
	cliView := cleanUI(state.View().Content)
	if !strings.Contains(cliView, "Installed") || strings.Count(cliView, "Compatible") != 1 {
		t.Fatalf("CLI clients view missing Installed band or duplicated Compatible:\n%s", cliView)
	}
	next, _ = state.Update(uiKey("i"))
	if next.(harborModel).screen != "cli-detail" {
		t.Fatalf("i did not open cli-detail: %q", next.(harborModel).screen)
	}
	next, _ = next.Update(uiKey("esc"))
	next, _ = next.Update(uiKey("enter"))
	if next.(harborModel).screen != "cli-confirm-update" {
		t.Fatalf("Enter on updatable client in wide mode did not open cli-confirm-update: %q", next.(harborModel).screen)
	}
	next, _ = next.Update(uiKey("esc"))
	next, _ = next.Update(uiKey("esc"))
	returned := next.(harborModel)
	if returned.screen != "new-form" || !returned.formActive || returned.draft.Name != "keep-draft" {
		t.Fatalf("Esc from CLI clients did not return to new-form with draft preserved: screen=%q active=%v draft=%+v", returned.screen, returned.formActive, returned.draft)
	}
	if returned.formDiscardConfirm || !appKey(returned, "esc").(harborModel).formDiscardConfirm {
		t.Fatal("CLI clients return changed the discard prompt or marked the edited draft clean")
	}

	// 2. Open Codex Options -> verify ◀ / ▶ stepper arrows, Tab pane switching, and single-click choice application!
	returned.openCodexOptions(codexOptionEditor{returnScreen: "new-form"})
	optView := cleanUI(returned.View().Content)
	if !strings.Contains(optView, "◀ Inherited ▶") {
		t.Fatalf("Codex Options missing focused ◀ Inherited ▶ stepper:\n%s", optView)
	}
	// Tab switches focus to right pane ("choose"), Tab again returns to left pane ("")!
	s1, _ := returned.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if s1.(harborModel).codexEditor.mode != "choose" {
		t.Fatalf("Tab did not focus right Options pane: mode=%q", s1.(harborModel).codexEditor.mode)
	}
	s2, _ := s1.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if s2.(harborModel).codexEditor.mode != "" {
		t.Fatalf("second Tab did not return to left Options pane: mode=%q", s2.(harborModel).codexEditor.mode)
	}
	// Single-click a choice in the right pane while left pane is active -> immediately selects it!
	optModel := s2.(harborModel)
	optPage, _ := optModel.codexOptionsPage()
	clicked := false
	for _, h := range optPage.Hits {
		if h.ID == "option-choice:2" { // Workspace write
			res, _, _ := optModel.codexOptionsInput(tea.MouseClickMsg{X: h.X, Y: h.Y, Button: tea.MouseLeft})
			optModel = res.(harborModel)
			clicked = true
			break
		}
	}
	if !clicked || optModel.codexEditor.value.SandboxMode != "workspace-write" || optModel.codexEditor.mode != "" {
		t.Fatalf("single-click right-pane choice did not immediately apply workspace-write: clicked=%v mode=%q val=%q", clicked, optModel.codexEditor.mode, optModel.codexEditor.value.SandboxMode)
	}
	if !optModel.codexEditor.fieldModified(optionSandbox) {
		t.Fatal("modified Sandbox option was not flagged as modified")
	}
	optModel.width, optModel.height = 39, 16
	optModel.codexEditor.session = &sessionView{session: session{CLI: "codex", Mode: "magpie"}}
	optModel.codexEditor.model = "aihub/gpt-6.2-sol"
	compact := ansi.Strip(optModel.View().Content)
	if !strings.Contains(compact, "Workspace write") || !strings.Contains(compact, "aihub/gpt-6.2-sol") {
		t.Fatalf("narrow Codex Options truncated the selected values:\n%s", compact)
	}
}

func TestWorkbenchClientDrawerTieredOrderingFoldingAndFirstClassStepper(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	fake := &fakeApplicationService{}
	m := newHarborModel(fake)
	m.width, m.height = 110, 34
	m.formActive = true
	m.screen = "new-form"
	m.formFocus = formClient
	m.environment = appEnvironment{
		Directory:    t.TempDir(),
		CodexVersion: "codex-cli 0.172.0",
		AGYVersion:   "1.5.19",
		Clients: []clientCapability{
			{Target: "pi", Label: "pi", Command: "pi", Available: true},
			{Target: "omp", Label: "omp", Command: "omp", Available: true},
			{Target: "claude", Label: "claude", Command: "claude", Available: true},
			{Target: "copilot", Label: "copilot"},
			{Target: "devin", Label: "devin"},
			{Target: "droid", Label: "droid"},
			{Target: "kimi", Label: "kimi", Command: "kimi", Available: true},
			{Target: "opencode", Label: "opencode", Command: "opencode", Available: true},
			{Target: "kilo", Label: "kilo"},
			{Target: "hermes", Label: "hermes"},
			{Target: "qodercli", Label: "qodercli"},
			{Target: "qwen", Label: "qwen"},
			{Target: "cursor", Label: "cursor"},
			{Target: "mastracode", Label: "mastracode"},
			{Target: agyIntegrationTarget, Label: agyIntegrationTarget, Command: agyClient, Available: true},
			{Target: "grok", Label: "grok", Command: "grok", Available: true},
		},
	}
	m.draft = sessionDraft{Directory: m.environment.Directory, Connection: "local"}

	view := cleanUI(m.View().Content)
	// 1. Even with 8 installed executables, left-column stepper exposes the current client and its selector!
	if !strings.Contains(strings.Join(strings.Fields(view), " "), "◀ Codex ▶") {
		t.Fatalf("left Client stepper does not expose client switching:\n%s", view)
	}
	// 2. Right drawer places Supported (Codex 0.172.0, Antigravity CLI 1.5.19) at top, Installed · experimental next, and folds 9 hook-only items at bottom!
	for _, want := range []string{"Supported", "Native + Magpie · 0.172.0", "Antigravity CLI", "Native only · 1.5.19", "Installed · experimental", "Claude Code", "OpenCode", "Not installed / hook only (9)"} {
		if !strings.Contains(view, want) {
			t.Fatalf("client drawer missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "codex-cli 0.172.0") || strings.Contains(view, "mastracode") {
		t.Fatalf("expected deduplicated Codex version and folded hook-only items:\n%s", view)
	}
	idxSupported := strings.Index(view, "Claude Code")
	idxExp := strings.Index(view, "Installed · experimental")
	idxFold := strings.Index(view, "Not installed / hook only (9)")
	if !(idxSupported < idxExp && idxExp < idxFold) {
		t.Fatalf("wrong tier ordering: supported=%d exp=%d fold=%d\n%s", idxSupported, idxExp, idxFold, view)
	}

	// 3. Expanding the folded row in the right drawer reveals mastracode; Enter again collapses it.
	var state tea.Model = m
	state, _ = state.Update(tea.KeyPressMsg{Code: tea.KeyTab}) // focus right drawer
	// Move down to toggle row (0=Codex, 1=AGY, 2..7=6 experimental -> 8=toggle)
	for range 8 {
		state, _ = state.Update(uiKey("down"))
	}
	state, _ = state.Update(uiKey("enter"))
	if !strings.Contains(cleanUI(state.View().Content), "mastracode") {
		t.Fatalf("expanding toggle row did not reveal hook-only targets:\n%s", cleanUI(state.View().Content))
	}
	state, _ = state.Update(uiKey("enter"))
	if strings.Contains(cleanUI(state.View().Content), "mastracode") {
		t.Fatalf("collapsing toggle row did not hide hook-only targets:\n%s", cleanUI(state.View().Content))
	}
}

func TestWorkbenchInlineChoiceBarMouseAndSharedColumnsScroll(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	_ = os.Unsetenv("NO_COLOR")

	codexA := profileBinding{WorkspaceID: "ws", ProfileID: "prof-a", Client: "codex", EnvironmentID: "env-a"}
	fake := &fakeApplicationService{
		Reports: []instanceReport{
			{magpieInstance: magpieInstance{ID: "managed", Kind: "managed", Name: "Harbor gateway", Address: "http://127.0.0.1:3425"}, Health: instanceVerified},
		},
		Models: []catalogModel{
			{ID: "aihub/gpt-6.2-sol", OwnedBy: "aihub", SupportsResponsesLite: true, SupportedEfforts: []string{"low", "medium", "high", "xhigh"}},
		},
	}
	agySvc := &agyOptionUIService{
		fakeApplicationService: fake,
		modelChoices: agyModelChoices{
			Models: []agyModelCandidate{
				{ID: "gemini-4-neon-low", DisplayName: "Gemini 4 Neon (Low)"},
				{ID: "gemini-4-neon-medium", DisplayName: "Gemini 4 Neon (Medium)"},
				{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)"},
			},
		},
	}

	m := newHarborModel(agySvc)
	m.width, m.height = 105, 30
	m.formActive = true
	m.screen = "new-form"
	m.formFocus = formModel
	m.formPane = "right"
	m.environment = appEnvironment{
		Profile:      &codexA,
		Directory:    t.TempDir(),
		CodexVersion: "0.172.0",
		AGYVersion:   "1.5.19",
		Clients:      []clientCapability{{Target: agyIntegrationTarget, Label: agyLabel, Command: agyClient, Available: true}},
	}
	m.draft = sessionDraft{
		Profile:    &codexA,
		Client:     "codex",
		Connection: "magpie",
		Instance:   "managed",
		Directory:  m.environment.Directory,
	}
	m.models = fake.Models
	m.modelsInstance = "managed"

	clickTarget := func(mod harborModel, id string) harborModel {
		t.Helper()
		p := mod.renderedPage()
		for _, h := range p.Hits {
			if h.ID == id {
				next, cmd := mod.Update(tea.MouseClickMsg{X: h.X, Y: h.Y, Button: tea.MouseLeft})
				return settleApp(next, cmd).(harborModel)
			}
		}
		t.Fatalf("missing hit target %q in hits=%+v", id, p.Hits)
		return mod
	}

	// 1. Click Codex inline Reasoning bar segment + next + prev in right Magpie model drawer.
	m = clickTarget(m, "wb-codex-effort:seg:2") // medium (0=Inherited, 1=low, 2=medium)
	if got := m.catalogEfforts["aihub/gpt-6.2-sol"]; got != "medium" {
		t.Fatalf("wb-codex-effort:seg:2 got %q, want medium", got)
	}
	m = clickTarget(m, "wb-codex-effort:next")
	if got := m.catalogEfforts["aihub/gpt-6.2-sol"]; got != "high" {
		t.Fatalf("wb-codex-effort:next got %q, want high", got)
	}
	m = clickTarget(m, "wb-codex-effort:prev")
	if got := m.catalogEfforts["aihub/gpt-6.2-sol"]; got != "medium" {
		t.Fatalf("wb-codex-effort:prev got %q, want medium", got)
	}

	// 2. Right Options drawer scrolls cleanly when bodyH is tight (100x16) and translates wb-codex-opt hits.
	m.width, m.height = 100, 16
	m.formFocus = formOptions
	m.formPane = "right"
	fields := m.buildDraftCodexEditor().fields()
	m.formOptionsField = len(fields) - 1 // bottom option (Status line)
	optPage, _ := m.newSessionPage()
	wantHit := "wb-codex-opt:" + string(rune('0'+len(fields)-1)) + ":next"
	if len(fields)-1 >= 10 {
		wantHit = ""
	}
	foundBottom := false
	for _, h := range optPage.Hits {
		if strings.HasPrefix(h.ID, "wb-codex-opt:") && strings.HasSuffix(h.ID, ":next") {
			foundBottom = true
			if wantHit == "" || h.ID == wantHit {
				break
			}
		}
	}
	if !foundBottom {
		t.Fatalf("expected scrollable right Options drawer to keep focused bottom option hit visible: %+v", optPage.Hits)
	}

	// 3. Right AGY model drawer inline variant choice bar clicks (seg, next, prev).
	m.width, m.height = 105, 30
	m.draft.Client = agyClient
	m.draft.Connection = "local"
	m.agyModels = agySvc.modelChoices.Models
	m.agyModelsLoaded = true
	m.formFocus = formModel
	m.formPane = "right"
	m.agyModelsCursor = 1 // Gemini 4 Neon family (0=Inherited, 1=Gemini 4 Neon)
	m = clickTarget(m, "wb-agy-variant:seg:2")
	rows := m.visibleAGYModelRows()
	if rows[1].Family == nil || m.agyModelVariants[rows[1].Family.Key] != 2 {
		t.Fatalf("wb-agy-variant:seg:2 did not select index 2: %+v", m.agyModelVariants)
	}
	m = clickTarget(m, "wb-agy-variant:prev")
	if m.agyModelVariants[rows[1].Family.Key] != 1 {
		t.Fatalf("wb-agy-variant:prev did not select index 1: %+v", m.agyModelVariants)
	}
	m = clickTarget(m, "wb-agy-variant:next")
	if m.agyModelVariants[rows[1].Family.Key] != 2 {
		t.Fatalf("wb-agy-variant:next did not select index 2: %+v", m.agyModelVariants)
	}

	// 4. Standalone narrow new-agy-model screen inline variant choice bar clicks.
	m.width, m.height = 60, 20
	m.screen = "new-agy-model"
	m.agyModelsCursor = 1
	m = clickTarget(m, "new-agy-variant:seg:0")
	if m.agyModelVariants[rows[1].Family.Key] != 0 {
		t.Fatalf("new-agy-variant:seg:0 did not select index 0: %+v", m.agyModelVariants)
	}
	m = clickTarget(m, "new-agy-variant:next")
	if m.agyModelVariants[rows[1].Family.Key] != 1 {
		t.Fatalf("new-agy-variant:next did not select index 1: %+v", m.agyModelVariants)
	}

	// 5. Narrow singleColumn fallback keeps focused Name field visible at 45x12.
	m.screen = "new-form"
	m.width, m.height = 45, 12
	m.formFocus, m.formPane = formName, "left"
	if m.newSessionIsSplit() {
		t.Fatal("expected 45x12 to be single-column")
	}
	narrowPage, _ := m.newSessionPage()
	if !strings.Contains(cleanUI(narrowPage.view()), "Name") {
		t.Fatalf("expected narrow singleColumn to scroll focused Name row into view:\n%s", cleanUI(narrowPage.view()))
	}

	// 6. Narrow standalone new-catalog attaches inline Codex reasoning choice bar click targets.
	m.width, m.height = 60, 20
	m.screen = "new-catalog"
	m.draft.Client = "codex"
	m.draft.Connection = "magpie"
	m.draft.Instance = "managed"
	m.models = fake.Models
	m.modelsInstance = "managed"
	m.catalogCursor = 1                            // aihub/gpt-6.2-sol
	m = clickTarget(m, "new-catalog-effort:seg:1") // low (0=Inherited, 1=low)
	if got := m.catalogEfforts["aihub/gpt-6.2-sol"]; got != "low" {
		t.Fatalf("new-catalog-effort:seg:1 got %q, want low", got)
	}
	m = clickTarget(m, "new-catalog-effort:next")
	if got := m.catalogEfforts["aihub/gpt-6.2-sol"]; got != "medium" {
		t.Fatalf("new-catalog-effort:next got %q, want medium", got)
	}
	m = clickTarget(m, "new-catalog-effort:prev")
	if got := m.catalogEfforts["aihub/gpt-6.2-sol"]; got != "low" {
		t.Fatalf("new-catalog-effort:prev got %q, want low", got)
	}

	// 7. Scrolled right Options drawer at 90x15 keeps clicked stepper row stationary at the same Y across repeated clicks.
	m.screen = "new-form"
	m.width, m.height = 90, 15
	m.formFocus = formOptions
	m.formPane = "right"
	m.mouseListScreen = ""
	optFields := m.buildDraftCodexEditor().fields()
	m.formOptionsField = len(optFields) - 1 // scroll bottom option into view
	pScrolled, _ := m.newSessionPage()
	var firstVisibleNext uiRect
	foundVisibleOpt := false
	for _, h := range pScrolled.Hits {
		if strings.HasPrefix(h.ID, "wb-codex-opt:") && strings.HasSuffix(h.ID, ":next") {
			firstVisibleNext = h
			foundVisibleOpt = true
			break
		}
	}
	if !foundVisibleOpt {
		t.Fatalf("expected visible wb-codex-opt:*:next hit in scrolled 90x15 Options drawer: %+v", pScrolled.Hits)
	}
	nextMod, cmd, handled := m.newSessionPageInput(tea.MouseClickMsg{X: firstVisibleNext.X, Y: firstVisibleNext.Y, Button: tea.MouseLeft})
	if !handled {
		t.Fatalf("first click on %s at (%d,%d) unhandled", firstVisibleNext.ID, firstVisibleNext.X, firstVisibleNext.Y)
	}
	m = settleApp(nextMod, cmd).(harborModel)
	pAfterFirst, _ := m.newSessionPage()
	sameY := false
	for _, h := range pAfterFirst.Hits {
		if h.ID == firstVisibleNext.ID && h.Y == firstVisibleNext.Y {
			sameY = true
			break
		}
	}
	if !sameY {
		t.Fatalf("clicked right-drawer option %s jumped vertically from Y=%d after click; hits=%+v", firstVisibleNext.ID, firstVisibleNext.Y, pAfterFirst.Hits)
	}
}

func TestDualPaneWorkbenchSymmetricInactiveDimming(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	_ = os.Unsetenv("NO_COLOR")

	mutedFG := terminalColorSequence(harborPalette["muted"], false)
	textFG := terminalColorSequence(harborPalette["text"], false)
	sectionFG := terminalColorSequence(harborPalette["section"], false)
	brandFG := terminalColorSequence(harborPalette["brand"], false)

	splitLine := func(line string) (left, right string) {
		divider := uiColumnDivider()
		l, r, ok := strings.Cut(line, divider)
		if !ok {
			return line, ""
		}
		return l, r
	}
	findSide := func(page uiPage, rightSide bool, needle string) string {
		for _, ln := range page.Lines {
			l, r := splitLine(ln)
			side := l
			if rightSide {
				side = r
			}
			if strings.Contains(ansi.Strip(side), needle) {
				return side
			}
		}
		t.Fatalf("missing %q on rightSide=%v in:\n%s", needle, rightSide, ansi.Strip(page.view()))
		return ""
	}

	// 1. New session: Left focused on Client -> right AI CLI clients drawer dims symmetrically,
	// preserving section anchor on ✓ Codex while dimming unselected clients, bands, header, and link.
	m := newHarborModel(&fakeApplicationService{})
	m.width, m.height = 140, 32
	m.screen, m.formActive = "new-form", true
	m.formFocus, m.formPane = formClient, "left"
	m.environment = appEnvironment{
		Directory:     "/Users/test/project",
		CodexVersion:  "0.174.0",
		ClaudeVersion: "2.1.339",
		AGYVersion:    "1.5.26",
		Clients: []clientCapability{
			{Target: "codex", Label: "Codex", Command: "codex", Available: true},
			{Target: "claude", Label: "Claude Code", Command: "claude", Available: true},
			{Target: "agy", Label: "Antigravity CLI", Command: "agy", Available: true},
			{Target: "pi", Label: "Pi", Command: "pi", Available: true},
		},
	}
	m.draft = sessionDraft{Directory: m.environment.Directory, Client: "codex", Connection: "local"}

	leftFocusedPage := m.newFormWorkbenchPage()
	if side := findSide(leftFocusedPage, true, "AI CLI clients"); !strings.Contains(side, mutedFG) || strings.Contains(side, brandFG) {
		t.Fatalf("inactive right drawer header should dim to muted: %q", side)
	}
	if side := findSide(leftFocusedPage, true, "Supported"); !strings.Contains(side, mutedFG) || strings.Contains(side, textFG) {
		t.Fatalf("inactive right groupBand should dim to muted: %q", side)
	}
	if side := findSide(leftFocusedPage, true, "Codex"); !strings.Contains(side, sectionFG) || strings.Contains(ansi.Strip(side), "> ") {
		t.Fatalf("inactive right selected client should keep section anchor without cursor: %q", side)
	}
	if side := findSide(leftFocusedPage, true, "Claude Code"); !strings.Contains(side, mutedFG) || strings.Contains(side, textFG) {
		t.Fatalf("inactive right unselected client should dim to muted: %q", side)
	}
	if side := findSide(leftFocusedPage, true, "Manage versions"); !strings.Contains(side, mutedFG) || strings.Contains(side, brandFG) {
		t.Fatalf("inactive right manage link should dim from brand to muted: %q", side)
	}
	// Active left pane stays bright.
	if side := findSide(leftFocusedPage, false, "Workspace"); !strings.Contains(side, textFG) {
		t.Fatalf("active left groupBand should stay bright text: %q", side)
	}

	// 2. Enter right pane -> right brightens, left groupBand & unselected fields dim symmetrically.
	m.formPane = "right"
	rightFocusedPage := m.newFormWorkbenchPage()
	if side := findSide(rightFocusedPage, true, "▸ AI CLI clients"); !strings.Contains(side, brandFG) {
		t.Fatalf("active right drawer header should brighten with brand: %q", side)
	}
	if side := findSide(rightFocusedPage, true, "Supported"); !strings.Contains(side, textFG) {
		t.Fatalf("active right groupBand should brighten to text: %q", side)
	}
	if side := findSide(rightFocusedPage, true, "Claude Code"); !strings.Contains(side, textFG) {
		t.Fatalf("active right unselected client should brighten to text: %q", side)
	}
	if side := findSide(rightFocusedPage, false, "Workspace"); !strings.Contains(side, mutedFG) || strings.Contains(side, textFG) {
		t.Fatalf("inactive left groupBand should dim to muted: %q", side)
	}
	if side := findSide(rightFocusedPage, false, "Client"); !strings.Contains(side, sectionFG) {
		t.Fatalf("inactive left anchored field should preserve section anchor: %q", side)
	}

	// 3. Pure read-only preview (Launch summary on formName) stays un-dimmed when left is focused.
	m.formFocus, m.formPane = formName, "left"
	summaryPage := m.newFormWorkbenchPage()
	if side := findSide(summaryPage, true, "Launch summary"); !strings.Contains(side, sectionFG) {
		t.Fatalf("read-only Launch summary header should stay readable section color: %q", side)
	}

	// 4. Codex Options: left focused dims right candidates; right focused dims left pane.
	m.screen = codexOptionsScreen
	m.codexEditor = codexOptionEditor{field: optionSandbox, mode: ""}
	optLeftPage, ok := m.codexOptionsPage()
	if !ok {
		t.Fatal("expected codex options page")
	}
	if side := findSide(optLeftPage, true, "Sandbox"); !strings.Contains(side, mutedFG) {
		t.Fatalf("inactive Codex Options right header should dim to muted: %q", side)
	}
	if side := findSide(optLeftPage, true, "Read only"); !strings.Contains(side, mutedFG) || strings.Contains(side, textFG) {
		t.Fatalf("inactive Codex Options right candidate should dim to muted: %q", side)
	}
	m.codexEditor.mode = "choose"
	optRightPage, _ := m.codexOptionsPage()
	if side := findSide(optRightPage, true, "▸ Sandbox"); !strings.Contains(side, brandFG) {
		t.Fatalf("active Codex Options right header should brighten to brand: %q", side)
	}
	if side := findSide(optRightPage, false, "Execution"); !strings.Contains(side, mutedFG) || strings.Contains(side, textFG) {
		t.Fatalf("inactive Codex Options left groupBand should dim to muted: %q", side)
	}
}
