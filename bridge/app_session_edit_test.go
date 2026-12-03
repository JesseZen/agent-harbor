package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func testEditableSessions() (*fakeApplicationService, profileBinding, profileBinding) {
	codexBinding := profileBinding{WorkspaceID: "ws-1", ProfileID: "prof-codex", EnvironmentID: "env-codex", Client: "codex"}
	agyBinding := profileBinding{WorkspaceID: "ws-1", ProfileID: "prof-agy", EnvironmentID: "env-agy", Client: agyClient}
	ended := time.Now().UTC()
	now := time.Now().UTC()
	codexConv := &conversationEvidence{
		Reference:      herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "01912345-6789-7abc-8def-0123456789ab"},
		Provenance:     "herdr-pane-observation",
		ObservedAt:     now,
		Pane:           "pane-1",
		SocketIdentity: "1:2",
		RunToken:       "tok-1",
		Status:         "observed",
	}
	agyConv := &conversationEvidence{
		Reference:      herdrIdentity{Source: "herdr:antigravity_cli", Agent: agyClient, Kind: "id", Value: "conv-agy-1"},
		Provenance:     "herdr-pane-observation",
		ObservedAt:     now,
		Pane:           "pane-2",
		SocketIdentity: "1:2",
		RunToken:       "tok-2",
		Status:         "observed",
	}

	svc := &fakeApplicationService{
		ProfileRecords: []profile{
			{ID: "prof-codex", WorkspaceID: "ws-1", Name: "Codex", Kind: profileIsolated, Clients: []profileClientHome{{ID: "env-codex", Client: "codex"}}},
			{ID: "prof-agy", WorkspaceID: "ws-1", Name: "Antigravity", Kind: profileExisting, Clients: []profileClientHome{{ID: "env-agy", Client: agyClient}}},
		},
		Models: []catalogModel{
			{ID: "aihub/gpt-6.2-sol", Description: "Primary model", SupportsResponsesLite: true, SupportedEfforts: []string{"low", "high"}},
			{ID: "relay/alt-model", Description: "Alternate route", SupportsResponsesLite: false, SupportedEfforts: []string{"medium"}},
		},
		Sessions: []sessionView{
			{
				session: session{
					Version:            3,
					ID:                 "11111111111111111111111111111111",
					Name:               "running-codex-idle",
					WorkingDirectory:   "/tmp/proj",
					CLI:                "codex",
					Mode:               "magpie",
					CodexConnection:    "caller",
					InstanceID:         "mp-1",
					MagpieModel:        "aihub/gpt-6.2-sol",
					ResponsesFormat:    responsesAutomatic,
					ResponsesLiteModel: "aihub/gpt-6.2-sol",
					Profile:            &codexBinding,
					Started:            true,
					Conversation:       codexConv,
					CodexSessionID:     codexConv.Reference.Value,
					Recovery:           "ready",
				},
				Running: true,
				Status:  "Idle",
				Runtime: runtimeObservation{Presence: "observed", Activity: "idle"},
			},
			{
				session: session{
					Version:          3,
					ID:               "22222222222222222222222222222222",
					Name:             "stopped-codex-magpie",
					WorkingDirectory: "/tmp/proj",
					CLI:              "codex",
					Mode:             "magpie",
					CodexConnection:  "caller",
					InstanceID:       "mp-1",
					MagpieModel:      "aihub/gpt-6.2-sol",
					ResponsesFormat:  responsesAutomatic,
					Profile:          &codexBinding,
					Started:          true,
					LastExitAt:       &ended,
					Conversation:     codexConv,
					CodexSessionID:   codexConv.Reference.Value,
					Recovery:         "ready",
				},
				Running: false,
				Status:  "Stopped",
				Runtime: runtimeObservation{Presence: "confirmed_exit", Activity: "unknown"},
			},
			{
				session: session{
					Version:          3,
					ID:               "33333333333333333333333333333333",
					Name:             "running-agy-working",
					WorkingDirectory: "/tmp/proj",
					CLI:              agyClient,
					Mode:             "local",
					Profile:          &agyBinding,
					Started:          true,
					Conversation:     agyConv,
					Recovery:         "ready",
				},
				Running: true,
				Status:  "Working",
				Runtime: runtimeObservation{Presence: "observed", Activity: "working"},
			},
			{
				session: session{
					Version:          3,
					ID:               "44444444444444444444444444444444",
					Name:             "running-codex-blocked",
					WorkingDirectory: "/tmp/proj",
					CLI:              "codex",
					Mode:             "local",
					Profile:          &codexBinding,
					Started:          true,
					Conversation:     codexConv,
					CodexSessionID:   codexConv.Reference.Value,
					Recovery:         "ready",
				},
				Running: true,
				Status:  "Needs approval",
				Runtime: runtimeObservation{Presence: "observed", Activity: "blocked"},
			},
		},
	}
	return svc, codexBinding, agyBinding
}

func runSyncCmd(m harborModel, cmd tea.Cmd) harborModel {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if msg == nil {
		return m
	}
	next, _ := m.Update(msg)
	return next.(harborModel)
}

func TestTUISessionsOptionsEntryAndStoppedMagpieModelEdit(t *testing.T) {
	svc, _, _ := testEditableSessions()
	m := newHarborModel(svc)
	m.width, m.height = 105, 33
	m.sessions = svc.Sessions
	m.cursor = 0

	// Sessions More menu exposes Options (O) for running sessions too.
	more := m.sessionActions(true)
	foundO := false
	for _, a := range more {
		if a.Key == "O" && a.Label == "Options" {
			foundO = true
		}
	}
	if !foundO {
		t.Fatalf("expected Options (O) in Sessions More menu, got %+v", more)
	}

	// Open Details on running session: `o` Codex options is visible.
	m.screen = "detail"
	_, _, detailActions, ok := m.secondaryContent()
	if !ok {
		t.Fatal("expected detail page")
	}
	hasDetailO := false
	for _, a := range detailActions {
		if a.Key == "o" && a.Label == "Codex options" {
			hasDetailO = true
		}
	}
	if !hasDetailO {
		t.Fatalf("expected Codex options (o) on running session detail, got %+v", detailActions)
	}

	// Switch to stopped Codex Magpie session and press Shift+O directly from Sessions list.
	m.screen = "sessions"
	m.focusSessionRowID("22222222222222222222222222222222")
	next, cmd := m.Update(uiKey("O"))
	m = next.(harborModel)
	if m.screen != codexOptionsScreen || m.codexEditor.returnScreen != "sessions" {
		t.Fatalf("expected codex-options returning to sessions, got screen=%q return=%q", m.screen, m.codexEditor.returnScreen)
	}
	// Resolve async catalog load.
	m = runSyncCmd(m, cmd)
	if m.codexEditor.field != optionModel || m.codexEditor.model != "aihub/gpt-6.2-sol" {
		t.Fatalf("expected initial Model field aihub/gpt-6.2-sol, got field=%d model=%q", m.codexEditor.field, m.codexEditor.model)
	}
	if m.hasUnsavedOptionsOnClose() {
		t.Fatal("freshly opened options should not be marked unsaved")
	}

	// Cycle model right -> relay/alt-model.
	next, _ = m.Update(uiKey("right"))
	m = next.(harborModel)
	if m.codexEditor.model != "relay/alt-model" {
		t.Fatalf("expected relay/alt-model after cycling right, got %q", m.codexEditor.model)
	}
	if !m.hasUnsavedOptionsOnClose() {
		t.Fatal("expected unsaved flag after changing model")
	}

	// Apply with Ctrl+S -> calls SaveSessionCodexUpdate with ModelSet=true.
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = runSyncCmd(next.(harborModel), cmd)
	if svc.SavedCodexUpdate == nil || !svc.SavedCodexUpdate.ModelSet || svc.SavedCodexUpdate.Model != "relay/alt-model" {
		t.Fatalf("expected SaveSessionCodexUpdate with relay/alt-model, got %+v", svc.SavedCodexUpdate)
	}
	if m.screen != "sessions" || m.notice != codexOptionsSaved {
		t.Fatalf("expected return to sessions with saved notice, got screen=%q notice=%q", m.screen, m.notice)
	}
}

func TestTUIRunningSessionRestartConfirmCodexAndAGY(t *testing.T) {
	svc, _, _ := testEditableSessions()
	m := newHarborModel(svc)
	m.width, m.height = 105, 33
	m.sessions = svc.Sessions

	// 1. Running idle Codex session -> O -> edit Sandbox -> Ctrl+S -> restart-confirm -> Esc keeps edits -> Ctrl+S -> Enter calls ReconfigureRunningSession.
	m.focusSessionRowID("11111111111111111111111111111111")
	next, cmd := m.Update(uiKey("O"))
	m = runSyncCmd(next.(harborModel), cmd)
	if !m.codexEditor.isRunningSession() {
		t.Fatal("expected running session editor")
	}
	// Move down from Model to Sandbox and select read-only.
	next, _ = m.Update(uiKey("down"))
	m = next.(harborModel)
	next, _ = m.Update(uiKey("right"))
	m = next.(harborModel)
	if m.codexEditor.value.SandboxMode != "read-only" {
		t.Fatalf("expected SandboxMode=read-only, got %q", m.codexEditor.value.SandboxMode)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = next.(harborModel)
	if m.codexEditor.mode != "restart-confirm" {
		t.Fatalf("expected restart-confirm mode, got %q (notice=%q)", m.codexEditor.mode, m.notice)
	}
	if svc.LastReconfigure != nil {
		t.Fatal("must not call ReconfigureRunningSession before confirmation")
	}
	// Esc cancels confirmation while keeping the edited option.
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.codexEditor.mode != "" || m.codexEditor.value.SandboxMode != "read-only" {
		t.Fatalf("Esc should keep edits and return to editor, got mode=%q sandbox=%q", m.codexEditor.mode, m.codexEditor.value.SandboxMode)
	}
	// Confirm restart.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = next.(harborModel)
	next, cmd = m.Update(uiKey("enter"))
	m = runSyncCmd(next.(harborModel), cmd)
	if svc.LastReconfigure == nil || svc.LastReconfigure.Codex == nil || svc.LastReconfigure.Codex.Options.SandboxMode != "read-only" || !svc.LastReconfigure.AllowWorking {
		t.Fatalf("unexpected ReconfigureRunningSession request: %+v", svc.LastReconfigure)
	}
	if m.screen != "sessions" || m.notice != sessionReconfiguredNotice {
		t.Fatalf("expected return to sessions with notice, got screen=%q notice=%q", m.screen, m.notice)
	}

	// 2. Running working AGY session -> shows amber working warning in restart-confirm and calls ReconfigureRunningSession on confirm.
	svc.LastReconfigure = nil
	m.focusSessionRowID("33333333333333333333333333333333")
	next, cmd = m.Update(uiKey("O"))
	m = runSyncCmd(next.(harborModel), cmd)
	if m.screen != agyOptionsScreen {
		t.Fatalf("expected agy-options, got %q", m.screen)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = next.(harborModel)
	if m.agyEditor.mode != "restart-confirm" {
		t.Fatalf("expected agy restart-confirm, got %q", m.agyEditor.mode)
	}
	confirmView := ansi.Strip(m.View())
	if !strings.Contains(confirmView, "currently working") {
		t.Fatalf("expected working interruption warning in AGY restart-confirm:\n%s", confirmView)
	}
	next, cmd = m.Update(uiKey("enter"))
	m = runSyncCmd(next.(harborModel), cmd)
	if svc.LastReconfigure == nil || svc.LastReconfigure.AGY == nil {
		t.Fatalf("expected AGY ReconfigureRunningSession call, got %+v", svc.LastReconfigure)
	}

	// 3. Running blocked session refuses restart cleanly without entering confirm.
	svc.LastReconfigure = nil
	m.focusSessionRowID("44444444444444444444444444444444")
	next, cmd = m.Update(uiKey("O"))
	m = runSyncCmd(next.(harborModel), cmd)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = next.(harborModel)
	if m.codexEditor.mode == "restart-confirm" || !strings.Contains(m.notice, "interactive approval") {
		t.Fatalf("expected blocked session refusal, got mode=%q notice=%q", m.codexEditor.mode, m.notice)
	}
}

func TestTUISessionEditViewportsNoOverflowAndASCII(t *testing.T) {
	sizes := []struct{ w, h int }{
		{105, 33}, // outer 160x45
		{57, 21},  // outer 100x30
		{41, 16},  // outer 80x24
		{46, 15},  // outer 60x24
	}
	assertNoOverflow := func(t *testing.T, label string, w, h int, rendered string) {
		t.Helper()
		lines := strings.Split(ansi.Strip(rendered), "\n")
		if len(lines) > h {
			t.Fatalf("%s (%dx%d): line count %d exceeds height %d", label, w, h, len(lines), h)
		}
		for i, line := range lines {
			if sw := ansi.StringWidth(line); sw > w {
				t.Fatalf("%s (%dx%d): line %d width %d exceeds %d: %q", label, w, h, i, sw, w, line)
			}
		}
	}

	for _, mode := range []struct {
		name  string
		ascii string
		nocol string
	}{
		{"color", "", ""},
		{"ascii_nocolor", "1", "1"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Setenv("AGENT_HARBOR_ASCII", mode.ascii)
			t.Setenv("NO_COLOR", mode.nocol)
			svc, _, _ := testEditableSessions()
			for _, sz := range sizes {
				// Codex Magpie session options (running -> Apply & restart + Model row)
				m := newHarborModel(svc)
				m.width, m.height = sz.w, sz.h
				m.sessions = svc.Sessions
				m.focusSessionRowID("11111111111111111111111111111111")
				next, cmd := m.Update(uiKey("O"))
				m = runSyncCmd(next.(harborModel), cmd)
				assertNoOverflow(t, "codex-session-options", sz.w, sz.h, m.View())

				// Codex restart-confirm
				next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
				m = next.(harborModel)
				assertNoOverflow(t, "codex-restart-confirm", sz.w, sz.h, m.View())

				// AGY working restart-confirm
				m2 := newHarborModel(svc)
				m2.width, m2.height = sz.w, sz.h
				m2.sessions = svc.Sessions
				m2.focusSessionRowID("33333333333333333333333333333333")
				next, cmd = m2.Update(uiKey("O"))
				m2 = runSyncCmd(next.(harborModel), cmd)
				assertNoOverflow(t, "agy-session-options", sz.w, sz.h, m2.View())
				next, _ = m2.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
				m2 = next.(harborModel)
				assertNoOverflow(t, "agy-restart-confirm", sz.w, sz.h, m2.View())
			}
		})
	}
}

func TestSessionEditClaudeMagpie(t *testing.T) {
	for _, width := range []int{100, 60} {
		for _, activity := range []string{"stopped", "idle", "done", "working", "blocked", "missing UUID"} {
			t.Run(fmt.Sprintf("%d/%s", width, activity), func(t *testing.T) {
				f, _, view := claudeMagpieTUIFixture(t)
				if activity != "stopped" {
					view.Running = true
					view.Runtime.Presence, view.Runtime.Activity = "observed", activity
				}
				if activity == "missing UUID" {
					view.Runtime.Activity = "idle"
					view.Conversation = nil
				}
				f.Sessions[0] = view
				m := newHarborModel(f)
				m.width, m.height, m.sessions = width, 24, f.Sessions
				if activity == "stopped" {
					m = claudeTUIKey(m, "i")
					m = claudeTUIKey(m, "o")
				} else {
					m = claudeTUIKey(m, "O")
				}
				requireClaudeTUIView(t, m, "Change model", "gateway-a", "api/alpha", "api/beta")
				if m.screen != claudeModelScreen || m.claudeEditor.session.InstanceID != view.InstanceID {
					t.Fatalf("wrong editor target: %+v", m.claudeEditor)
				}
				m = claudeTUIKey(m, "down")
				m = claudeTUIKey(m, "enter")
				switch activity {
				case "stopped":
					if m.screen != "detail" || f.Sessions[0].MagpieModel != "api/beta" || f.LastReconfigure != nil {
						t.Fatalf("stopped edit failed: %v", f.Calls)
					}
				case "blocked", "missing UUID":
					if m.screen != claudeModelScreen || m.notice == "" || f.LastReconfigure != nil {
						t.Fatalf("unsafe restart was offered: %q", m.notice)
					}
				default:
					requireClaudeTUIView(t, m, "Restart session", "api/beta", "Stop, apply & resume")
					if activity == "working" {
						requireClaudeTUIView(t, m, "interrupt the current turn")
					}
					if f.LastReconfigure != nil {
						t.Fatal("restart ran before confirmation")
					}
					m = claudeTUIKey(m, "esc")
					if m.screen != claudeModelScreen || m.catalogCursor != 1 {
						t.Fatal("cancel lost the selected model")
					}
					m = claudeTUIKey(m, "enter")
					m = claudeTUIKey(m, "enter")
					req := f.LastReconfigure
					if req == nil || req.ClaudeModel != "api/beta" || req.AllowWorking != (activity == "working") ||
						req.Codex != nil || req.AGY != nil || !sameSession(req.Expected.session, view.session) || m.screen != "sessions" {
						t.Fatalf("wrong restart request: %+v", req)
					}
				}
				if f.Sessions[0].InstanceID != view.InstanceID || !sameProfileBinding(f.Sessions[0].Profile, view.Profile) ||
					f.Sessions[0].Conversation != view.Conversation {
					t.Fatal("editing changed the gateway, Profile or conversation")
				}
			})
		}
	}
}

func TestSessionRestartConfirmAlignedKVScrollClampingAndNarrowGap(t *testing.T) {
	f, _, view := claudeMagpieTUIFixture(t)
	view.Running = true
	view.Runtime.Presence, view.Runtime.Activity = "observed", "working"
	f.Sessions[0] = view

	for _, asciiMode := range []bool{false, true} {
		if asciiMode {
			t.Setenv("NO_COLOR", "1")
			t.Setenv("AGENT_HARBOR_ASCII", "1")
		} else {
			t.Setenv("NO_COLOR", "")
			t.Setenv("AGENT_HARBOR_ASCII", "")
		}
		m := newHarborModel(f)
		m.width, m.height = 46, 12
		m.sessions = f.Sessions
		m = claudeTUIKey(m, "O")
		m = claudeTUIKey(m, "down")
		m = claudeTUIKey(m, "enter")
		if m.screen != claudeRestartScreen {
			t.Fatalf("expected %s, got %s", claudeRestartScreen, m.screen)
		}
		plain := ansi.Strip(m.View())
		if hasLegacyFieldCursor(plain) {
			t.Fatalf("claude-restart leaked legacy p.field cursor:\n%s", plain)
		}
		if !assertScrollRailGapInView(t, fmt.Sprintf("claude-restart/ascii=%v", asciiMode), 46, plain) {
			t.Fatalf("expected active narrow scroll rail at 46x12:\n%s", plain)
		}
		// Spam down/wheel past bottom and verify clampScroll prevents phantom offset.
		for i := 0; i < 15; i++ {
			next, _ := m.Update(uiKey("j"))
			m = next.(harborModel)
		}
		p, _ := m.claudeSessionModelPage()
		if m.scroll != p.MaxScroll || p.MaxScroll == 0 {
			t.Fatalf("expected scroll clamped at %d, got %d", p.MaxScroll, m.scroll)
		}
		next, _ := m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp})
		m = next.(harborModel)
		if m.scroll != p.MaxScroll-1 {
			t.Fatalf("wheel up from bottom should step to %d, got %d", p.MaxScroll-1, m.scroll)
		}
	}
}
