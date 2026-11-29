package main

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func claudeTUIFixture(t *testing.T) (*fakeApplicationService, profileBinding, sessionView) {
	t.Helper()
	config := "/fixture/claude"
	p := profile{ID: "claude-profile", WorkspaceID: "fixture-ws", Name: "Claude environment", Kind: profileExisting,
		Clients: []profileClientHome{{ID: "claude-env", Client: claudeClient, Home: config}}}
	b, err := bindingOf(p, claudeClient)
	if err != nil {
		t.Fatal(err)
	}
	ref := claudeFixtureReference(claudeFixtureA)
	s := sessionView{session: session{
		ID: "claude-session", CLI: claudeClient, Name: "Claude fixture", Profile: &b, Started: true,
		WorkingDirectory: "/fixture/project", Mode: "local", Recovery: "ready",
		Conversation: &conversationEvidence{Reference: ref, Status: "observed"},
		ClaudeEnvironment: &claudeSessionEnvironment{ConfigDir: config, Executable: "/fixture/bin/claude", Version: "2.1.332",
			AuthMethod: "api_key", APIProvider: "firstParty", BaseURL: "http://127.0.0.1", ConnectionEnv: []string{"ANTHROPIC_API_KEY"}},
	}}
	f := &fakeApplicationService{ProfileRecords: []profile{p}, Sessions: []sessionView{s},
		Env: &appEnvironment{ClaudeVersion: "2.1.332", Directory: s.WorkingDirectory}}
	return f, b, s
}

func TestClaudeTUIClientActivationKeepsDraftOrActiveBinding(t *testing.T) {
	f, first, _ := claudeTUIFixture(t)
	secondProfile := f.ProfileRecords[0]
	secondProfile.ID, secondProfile.Name = "other-claude", "Other Claude"
	secondProfile.Clients = []profileClientHome{{ID: "other-env", Client: claudeClient, Home: "/fixture/other"}}
	f.ProfileRecords = append(f.ProfileRecords, secondProfile)
	second, _ := bindingOf(secondProfile, claudeClient)
	stale := second
	stale.EnvironmentID = "stale"
	for _, tc := range []struct {
		name          string
		draft, active *profileBinding
		want          profileBinding
	}{
		{name: "draft wins", draft: &second, active: &first, want: second},
		{name: "active wins over first registry entry", active: &second, want: second},
		{name: "invalid draft falls back to active", draft: &stale, active: &second, want: second},
		{name: "invalid active falls back to default", active: &stale, want: first},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newHarborModel(f)
			m.draft.Profile, m.activeProfile = tc.draft, tc.active
			next, cmd, _ := activateClient(m, clientCapability{Target: claudeClient, Command: claudeClient, Available: true})
			result := settleApp(next, cmd).(harborModel)
			if result.draft.Profile == nil || *result.draft.Profile != tc.want || result.notice != "" {
				t.Fatalf("Claude activation selected %+v, notice %q, want %+v", result.draft.Profile, result.notice, tc.want)
			}
		})
	}
}

func TestClaudeTUISwitchToNeutralPreservesCompatibleBinding(t *testing.T) {
	f, claude, _ := claudeTUIFixture(t)
	isolated := profile{ID: "isolated", WorkspaceID: claude.WorkspaceID, Kind: profileIsolated,
		Clients: []profileClientHome{{ID: "isolated-env", Client: "codex", Home: "/fixture/isolated"}}}
	savedCodex, _ := bindingOf(isolated, "codex")
	agy := profile{ID: "agy", WorkspaceID: claude.WorkspaceID, Kind: profileExisting,
		Clients: []profileClientHome{{ID: "agy-env", Client: agyClient, Home: "/fixture/agy"}}}
	existing := profile{ID: "existing", WorkspaceID: claude.WorkspaceID, Kind: profileExisting,
		Clients: []profileClientHome{{ID: "existing-env", Client: "codex", Home: "/fixture/existing"}}}
	for _, tc := range []struct {
		kind       string
		compatible bool
	}{{"pi", true}, {"opencode", true}, {"pi", false}} {
		f.ProfileRecords = append(f.ProfileRecords[:1], agy, isolated)
		if tc.compatible {
			f.ProfileRecords = append(f.ProfileRecords, existing)
		}
		m := newHarborModel(f)
		m.profiles, m.activeProfile = f.ProfileRecords, &claude
		m.formCodexProfile = &savedCodex
		m.draft = sessionDraft{Client: claudeClient, Profile: &claude, Connection: "local"}
		next, cmd, _ := activateClient(m, clientCapability{Target: tc.kind, Command: tc.kind, Available: true})
		result := settleApp(next, cmd).(harborModel)
		if result.formCodexProfile == nil || *result.formCodexProfile != savedCodex {
			t.Fatalf("switch to %s lost the saved Codex binding", tc.kind)
		}
		if tc.compatible {
			want, _ := bindingOf(existing, tc.kind)
			if result.draft.Profile == nil || *result.draft.Profile != want || result.selectedClient() != tc.kind {
				t.Fatalf("switch to %s selected %+v, want %+v", tc.kind, result.draft.Profile, want)
			}
		} else if result.draft.Profile == nil || *result.draft.Profile != claude || result.selectedClient() != claudeClient || !strings.Contains(result.notice, "Existing environment") {
			t.Fatalf("switch without a compatible Profile should show a notice and keep Claude: %+v, %q", result.draft, result.notice)
		}
	}
}

func TestClaudeTUIReviewShowsSettingsFileChange(t *testing.T) {
	f := newClaudeStageFixture(t)
	s := f.readySession(t)
	f.transcript(t, f.project)
	view, err := f.service.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	m := newHarborModel(f.service)
	m.width, m.height = 100, 30
	m.sessions = []sessionView{view}
	review := func() harborModel {
		next, cmd := m.inspectEnter(view, false)
		result := settleApp(next, cmd).(harborModel)
		if result.screen != "confirm" || result.recoveryBlocked != "" {
			t.Fatalf("could not review Claude recovery: %s, %q", result.screen, result.recoveryBlocked)
		}
		return result
	}
	before := review()
	if strings.Contains(before.confirmView(), claudeConnectionChangedNotice) {
		t.Fatal("unchanged settings triggered a connection notice")
	}
	writeClaudeFixture(t, filepath.Join(f.config, "settings.local.json"), `{"env":{"ANTHROPIC_BASE_URL":"https://example.test"}}`)
	after := review()
	if !strings.Contains(after.confirmView(), claudeConnectionChangedNotice) {
		t.Fatal("recovery confirmation did not show that the saved settings changed")
	}
}

func TestClaudeTUIFormReviewAndDetailsFit(t *testing.T) {
	for _, scenario := range []string{"color", "no-color", "ascii"} {
		t.Run(scenario, func(t *testing.T) {
			if scenario == "no-color" {
				t.Setenv("NO_COLOR", "1")
			}
			if scenario == "ascii" {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			}
			f, binding, view := claudeTUIFixture(t)
			for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {46, 15}} {
				m := newHarborModel(f)
				m.width, m.height = size[0], size[1]
				m = settleApp(m, m.prepareNewSession()).(harborModel)
				if m.selectedClient() != claudeClient || m.draft.Profile == nil || *m.draft.Profile != binding ||
					m.draft.Connection != "local" || !m.formFieldReadOnly(formConnection) || !m.formFieldReadOnly(formModel) || m.formFieldVisible(formOptions) {
					t.Fatalf("Claude-only form selected incompatible controls: %+v", m.draft)
				}
				m.sessions = f.Sessions
				ref := view.Conversation.Reference
				m.reviewed = view.session
				m.reviewedClaudeConnectionChanged = true
				m.recoveryCandidates = []recoveryCandidate{{Label: "Saved conversation", Reference: ref}}
				m.recoveryCursor, m.action = 0, "query-resume"
				assertFits := func(name string) {
					t.Helper()
					rendered, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					rows := strings.Split(rendered.View(), "\n")
					if len(rows) > size[1] {
						t.Fatalf("%s height exceeded %v", name, size)
					}
					for _, row := range rows {
						if ansi.StringWidth(row) > size[0] {
							t.Fatalf("%s width exceeded %v: %q", name, size, ansi.Strip(row))
						}
					}
				}
				for _, name := range []string{"new-form", "new-cli", "new-recovery", "new-connection"} {
					m.screen = name
					assertFits(name)
				}
				m.formActive = false
				for _, name := range []string{"accounts", "extensions", "confirm", "detail"} {
					m.screen = name
					assertFits(name)
				}
				body := m.confirmView()
				for _, want := range []string{"claude --resume " + ref.Value, "Config dir", claudeRecoveryUncertainty, claudeConnectionChangedNotice} {
					if !strings.Contains(body, want) {
						t.Fatalf("recovery missing %q", want)
					}
				}
				details := m.details(view)
				for _, want := range []string{"CLAUDE ENVIRONMENT", "Auth method", "API provider", "Base URL", "Connection env", ref.Value} {
					if !strings.Contains(details, want) {
						t.Fatalf("details missing %q", want)
					}
				}
				m.recoveryCandidates = []recoveryCandidate{{Label: "Originally saved", Reference: ref}, {Label: "Last reported", Reference: claudeFixtureReference(claudeFixtureB)}}
				m.recoveryCursor, m.screen = -1, "confirm"
				assertFits("conflict")
				next, _ := m.Update(uiKey("down"))
				cur := next.(harborModel)
				if !strings.Contains(cur.confirmView(), exactClaudeRecoveryCommand(cur.selectedRecoveryTarget())) || cur.recoveryCursor < 0 {
					t.Fatal("conflict candidate could not be selected")
				}
				m.reviewed, m.action = view.session, "remove"
				if !strings.Contains(m.confirmView(), "Claude history is kept") {
					t.Fatal("removal impact did not identify Claude history")
				}
			}
		})
	}
}

func TestClaudeTUIProfileClaimAndCrossTabGuards(t *testing.T) {
	for _, borrowed := range []bool{false, true} {
		f, binding, view := claudeTUIFixture(t)
		view.Profile = nil
		if borrowed {
			original := view.ClaudeEnvironment.ConfigDir
			p := profile{ID: "old", WorkspaceID: binding.WorkspaceID, Name: "Existing environment", Kind: profileExisting,
				Clients:       []profileClientHome{{ID: "borrowed", Client: "codex", Home: "/fixture/codex"}},
				OriginalPaths: map[string]*string{"CLAUDE_CONFIG_DIR": &original}}
			view.Profile = &profileBinding{ProfileID: p.ID, WorkspaceID: p.WorkspaceID, EnvironmentID: "borrowed", Client: claudeClient}
			view.ClaudeEnvironment = nil
			f.ProfileRecords = append(f.ProfileRecords, p)
		}
		f.Sessions = []sessionView{view}
		m := newHarborModel(f)
		m.width, m.height, m.screen = 80, 24, "profile-list"
		m.sessions, m.profiles = f.Sessions, f.ProfileRecords
		m.activeProfile = &binding
		if !m.canReviewProfile(view.session) {
			t.Fatal("legacy Claude not eligible for claim")
		}
		next, cmd := m.Update(uiKey("b"))
		m = settleApp(next, cmd).(harborModel)
		if m.screen != "profile-bind" || !strings.Contains(ansi.Strip(m.View()), "Selected Claude config") || strings.Contains(m.View(), "SQLite:") {
			t.Fatalf("claim screen missing Claude config evidence:\n%s", m.View())
		}
		next, cmd = m.Update(uiKey("ctrl+y"))
		m = settleApp(next, cmd).(harborModel)
		if f.Sessions[0].Profile == nil || *f.Sessions[0].Profile != binding {
			t.Fatal("explicit original Profile claim did not persist")
		}
		staleCodex := profileBinding{WorkspaceID: binding.WorkspaceID, Client: "codex", ProfileID: "stale-codex"}
		m.ext.profile = &staleCodex
		if cmd := m.beginExtensionsInspect(); cmd != nil || m.ext.profile != nil {
			t.Fatal("Claude triggered Codex Extensions")
		}
		m.screen, m.accountProfile = "accounts", &staleCodex
		m.beginAccountInspect()
		next, _ = m.Update(appLoaded{profiles: m.profiles, initialProfile: &binding, generation: m.listGeneration})
		if next.(harborModel).accountProfile != nil {
			t.Fatal("Claude triggered Codex Accounts")
		}
		if !strings.Contains(ansi.Strip(next.View()), "Native terminal") {
			t.Fatal("Claude account management description missing")
		}
	}
}
