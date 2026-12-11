package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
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
	f := newClaudeStageFixture(t)
	first := f.createProfile(t)
	otherHome := filepath.Join(f.root, "other-claude")
	claudeFixtureMkdir(t, otherHome)
	secondProfile, err := f.service.CreateProfile(profileCreateRequest{Name: "Other Claude", Kind: profileExisting, Client: claudeClient, ExistingHome: otherHome})
	if err != nil {
		t.Fatal(err)
	}
	second, _ := bindingOf(secondProfile, claudeClient)
	for _, tc := range []struct {
		name          string
		draft, active *profileBinding
		want          *profileBinding
		missingRoot   bool
	}{
		{name: "draft wins", draft: &second, active: &first, want: &second},
		{name: "active wins over first registry entry", active: &second, want: &second},
		{name: "missing draft root", draft: &second, active: &first, want: &second, missingRoot: true},
		{name: "missing active root", active: &second, missingRoot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wantNotice string
			if tc.missingRoot {
				if err := os.Rename(otherHome, otherHome+"-away"); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := os.Rename(otherHome+"-away", otherHome); err != nil {
						t.Error(err)
					}
				}()
				_, err := f.service.ResolveProfileClient(profileClientRequest{Binding: second})
				if err == nil {
					t.Fatal("missing Claude root resolved")
				}
				wantNotice = err.Error()
			}
			m := newHarborModel(f.service)
			m.draft.Profile, m.activeProfile = tc.draft, tc.active
			next, cmd, _ := activateClient(m, clientCapability{Target: claudeClient, Command: claudeClient, Available: true})
			result := settleApp(next, cmd).(harborModel)
			if !sameProfileBinding(result.draft.Profile, tc.want) || result.notice != wantNotice {
				t.Fatalf("Claude activation selected %+v with notice %q, want %+v with notice %q", result.draft.Profile, result.notice, tc.want, wantNotice)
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
	fallback := profile{ID: "fallback", WorkspaceID: claude.WorkspaceID, Kind: profileExisting,
		Clients: []profileClientHome{{ID: "fallback-env", Client: "codex", Home: "/fixture/fallback"}}}
	for _, tc := range []struct {
		kind       string
		compatible bool
	}{{"pi", true}, {"opencode", true}, {"pi", false}} {
		f.ProfileRecords = append(f.ProfileRecords[:1], agy, isolated)
		m := newHarborModel(f)
		m.activeProfile = &claude
		if tc.compatible {
			f.ProfileRecords = append(f.ProfileRecords, fallback, existing)
			active, _ := bindingOf(existing, "codex")
			m.activeProfile = &active
		}
		m.profiles = f.ProfileRecords
		m.formCodexProfile = &savedCodex
		m.draft = sessionDraft{Client: claudeClient, Profile: &claude, Connection: "local", RecoveryChoice: "skip"}
		next, cmd, _ := activateClient(m, clientCapability{Target: tc.kind, Command: tc.kind, Available: true})
		result := settleApp(next, cmd).(harborModel)
		if result.formCodexProfile == nil || *result.formCodexProfile != savedCodex {
			t.Fatalf("switch to %s lost the saved Codex binding", tc.kind)
		}
		if tc.compatible {
			want, _ := bindingOf(existing, tc.kind)
			if result.draft.Profile == nil || *result.draft.Profile != want || result.selectedClient() != tc.kind || result.draft.RecoveryChoice != "" {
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
					m.draft.Connection != "local" || m.formFieldReadOnly(formConnection) || !m.formFieldReadOnly(formModel) || !m.formFieldVisible(formOptions) {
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
					rows := strings.Split(rendered.View().Content, "\n")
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
		if m.screen != "profile-bind" || !strings.Contains(ansi.Strip(m.View().Content), "Selected Claude config") || strings.Contains(m.View().Content, "SQLite:") {
			t.Fatalf("claim screen missing Claude config evidence:\n%s", m.View().Content)
		}
		next, cmd = m.Update(uiKey("ctrl+y"))
		m = settleApp(next, cmd).(harborModel)
		if f.Sessions[0].Profile == nil || *f.Sessions[0].Profile != binding {
			t.Fatal("explicit original Profile claim did not persist")
		}
		staleCodex := profileBinding{WorkspaceID: binding.WorkspaceID, Client: "codex", ProfileID: "stale-codex"}
		m.screen, m.accountProfile = "accounts", &staleCodex
		m.beginAccountInspect()
		next, _ = m.Update(appLoaded{profiles: m.profiles, initialProfile: &binding, generation: m.listGeneration})
		if next.(harborModel).accountProfile != nil {
			t.Fatal("Claude triggered Codex Accounts")
		}
		accountView := ansi.Strip(next.View().Content)
		if !strings.Contains(accountView, "Profile: Claude environment") || !strings.Contains(accountView, "Run /login") {
			t.Fatalf("Claude account status and guidance missing:\n%s", accountView)
		}
	}
}

func TestClaudeExtensionsProfileSelectionUsesSharedScope(t *testing.T) {
	for _, kind := range []profileKind{profileExisting, profileIsolated} {
		t.Run(string(kind), func(t *testing.T) {
			f, claude, view := claudeTUIFixture(t)
			f.ProfileRecords[0].Kind = kind
			codex := profileBinding{WorkspaceID: claude.WorkspaceID, ProfileID: "codex-profile", Client: "codex"}
			m := newHarborModel(f)
			m.width, m.height, m.screen = 80, 24, "profile-list"
			m.profiles, m.sessions = f.ProfileRecords, f.Sessions
			m.activeProfile, m.profileReturn = &codex, "extensions"
			m.ext.initialized = true
			m.ext.scope = extensionScope{EnvKind: extEnvCodex, Binding: &codex, ProjectDir: view.WorkingDirectory}

			next, cmd := m.Update(uiKey("enter"))
			m = settleApp(next, cmd).(harborModel)
			wantScope := extensionScope{EnvKind: extEnvShared, ProjectDir: view.WorkingDirectory}
			if m.screen != "extensions" || !sameProfileBinding(m.activeProfile, &claude) || !m.ext.scope.Equal(wantScope) {
				t.Fatalf("selection left screen %q, Profile %+v, scope %+v", m.screen, m.activeProfile, m.ext.scope)
			}
			if m.ext.skills == nil || m.ext.err != "" || countCall(f.Calls, "ext-skills-rpc") != 0 {
				t.Fatalf("shared Skills did not load independently of Codex: %q, calls %v", m.ext.err, f.Calls)
			}
		})
	}
}

func TestClaudeTUIMultiProfileWorkbench(t *testing.T) {
	for _, mode := range []string{"color", "no-color", "ascii"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "no-color" {
				t.Setenv("NO_COLOR", "1")
			}
			if mode == "ascii" {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			}
			for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {46, 15}} {
				f, shared, view := claudeTUIFixture(t)
				a := profile{ID: "a", WorkspaceID: shared.WorkspaceID, Name: "Profile A", Kind: profileIsolated,
					Clients: []profileClientHome{{ID: "codex-a", Client: "codex"}}}
				b := profile{ID: "b", WorkspaceID: shared.WorkspaceID, Name: "Profile B", Kind: profileIsolated,
					Clients: []profileClientHome{{ID: "codex-b", Client: "codex"}}}
				addFakeClaudeHome(&b)
				f.ProfileRecords = append(f.ProfileRecords, a, b,
					profile{ID: "other", WorkspaceID: shared.WorkspaceID, Name: "Other environment", Kind: profileExisting,
						Clients: []profileClientHome{{ID: "codex-other", Client: "codex"}}})
				m := newHarborModel(f)
				m.width, m.height, m.activeProfile = size[0], size[1], &shared
				m = settleApp(m, m.prepareNewSession()).(harborModel)
				key := func(k string) {
					t.Helper()
					next, cmd := m.Update(uiKey(k))
					m = settleApp(next, cmd).(harborModel)
					if m.notice != "" {
						t.Fatalf("%v key %q: %s", size, k, m.notice)
					}
				}
				checkPage := func(name, want string, rows []string) {
					t.Helper()
					if mode == "ascii" {
						want = chromeText(want)
					}
					assertClaudeTUIFits(t, size, name, strings.Join(rows, "\n"))
					var visible []string
					for _, row := range rows {
						row = ansi.Strip(row)
						if m.newSessionIsSplit() && name == "summary" {
							_, row, _ = strings.Cut(row, chromeText(" │ "))
						}
						visible = append(visible, strings.TrimRight(row, " █│#|"))
					}
					got := strings.Join(strings.Fields(strings.Join(visible, " ")), " ")
					if !strings.Contains(got, want) {
						t.Fatalf("%v %s missing %q:\n%s", size, name, want, strings.Join(rows, "\n"))
					}
				}
				checkDraft := func(id, disclosure string) {
					t.Helper()
					if m.draft.Profile == nil || m.draft.Profile.ProfileID != id || m.draft.Profile.Client != claudeClient || m.draft.Connection != "local" {
						t.Fatalf("%v expected Claude draft for %s, got %+v", size, id, m.draft)
					}
					checkPage("workbench", disclosure, strings.Split(m.View().Content, "\n"))
				}
				if len(m.claudeSelectableProfiles()) != 3 || m.formHasRightDrawer(formProfile) != m.newSessionIsSplit() {
					t.Fatalf("%v wrong Claude Profile choices or drawer", size)
				}
				checkDraft(shared.ProfileID, claudeSharedConfigNote)
				m.screen = "new-recovery"
				checkPage("shared setup", claudeSharedConfigNote, strings.Split(m.View().Content, "\n"))
				m.screen = "new-form"
				key("down")
				key("down")
				if m.formFocus != formProfile {
					t.Fatalf("%v Profile row did not receive focus", size)
				}
				key("right")
				checkDraft(a.ID, claudeIsolatedConfigNote)
				if m.draft.Profile.EnvironmentID != "" || len(f.ProfileRecords[1].Clients) != 1 {
					t.Fatalf("%v stepper unexpectedly provisioned the legacy Profile", size)
				}
				key("right")
				checkDraft(b.ID, claudeIsolatedConfigNote)
				m.draft.RecoveryChoice = "yes"
				key("right")
				checkDraft(shared.ProfileID, claudeSharedConfigNote)
				if m.draft.RecoveryChoice != "" {
					t.Fatalf("%v Profile stepper carried approval into the shared Profile", size)
				}
				key("left")
				checkDraft(b.ID, claudeIsolatedConfigNote)
				if m.newSessionIsSplit() {
					key("tab")
					page := m.newFormWorkbenchPage()
					for _, want := range []string{"Claude Profiles", "Claude environment", "Profile A", "Profile B"} {
						if !strings.Contains(ansi.Strip(page.view()), want) {
							t.Fatalf("%v drawer missing %q", size, want)
						}
					}
					key("up")
					key("enter")
					checkDraft(a.ID, claudeIsolatedConfigNote)
					m.draft.RecoveryChoice = "skip"
					key("tab")
					for _, hit := range m.newFormWorkbenchPage().Hits {
						if hit.ID == "new-profile:"+shared.ProfileID {
							click := tea.MouseClickMsg(tea.Mouse{X: hit.X, Y: hit.Y, Button: tea.MouseLeft})
							for i := 0; i < 2; i++ {
								next, cmd := m.Update(click)
								m = settleApp(next, cmd).(harborModel)
							}
							break
						}
					}
					checkDraft(shared.ProfileID, claudeSharedConfigNote)
					if m.draft.RecoveryChoice != "" || len(f.ProfileRecords[1].Clients) != 1 {
						t.Fatalf("%v drawer carried approval or provisioned the legacy Profile", size)
					}
					key("right")
				}
				m.formFocus = formName
				checkPage("summary", claudeIsolatedConfigNote, strings.Split(m.View().Content, "\n"))
				m.screen = "new-recovery"
				checkPage("setup", claudeIsolatedConfigNote, strings.Split(m.View().Content, "\n"))
				m.formActive, m.screen, m.action = false, "confirm", "query-resume"
				m.reviewed = view.session
				m.reviewed.Profile = m.draft.Profile
				m.activeProfile = &shared
				checkPage("recovery", claudeIsolatedRecoveryUncertainty, strings.Split(m.View().Content, "\n"))
				if body := m.confirmView(); !strings.Contains(body, claudeIsolatedRecoveryUncertainty) || strings.Contains(body, claudeRecoveryUncertainty) {
					t.Fatalf("%v recovery used the wrong Profile disclosure:\n%s", size, body)
				}
			}
		})
	}
}

func TestClaudeTUINewCancelDefersLegacyProfileProvisioning(t *testing.T) {
	f := newClaudeStage2HookFixture(t)
	p := claudeStage2CodexOnly(t, f)
	codex := bindingFor(p)
	if err := f.service.SelectProfile(codex); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_LAUNCH_CWD", f.project)
	before := claudeStage2Registry(t, f)
	base := filepath.Join(f.state, "profiles", p.ID)
	assertUnprovisioned := func() {
		t.Helper()
		if !bytes.Equal(before, claudeStage2Registry(t, f)) {
			t.Fatal("preview changed profiles.json")
		}
		for _, name := range []string{"claude", "claude-runtime"} {
			if _, err := os.Lstat(filepath.Join(base, name)); !os.IsNotExist(err) {
				t.Fatalf("preview touched %s: %v", name, err)
			}
		}
	}
	m := newHarborModel(f.service)
	m.width, m.height = 100, 30
	key := func(k string) {
		t.Helper()
		next, cmd := m.Update(uiKey(k))
		m = settleApp(next, cmd).(harborModel)
	}
	key("n")
	if m.screen != "new-form" || !isPendingClaudeBinding(m.draft.Profile) || m.draft.Profile.ProfileID != p.ID ||
		!sameProfileBinding(m.activeProfile, &codex) || m.claudeDraftConfigNote() != claudeIsolatedConfigNote {
		t.Fatalf("new form did not preview the isolated Claude Profile: %s, %+v, %s", m.screen, m.draft.Profile, m.notice)
	}
	assertUnprovisioned()
	key("esc")
	if m.screen != "sessions" {
		t.Fatalf("cancel left the form open: %s", m.screen)
	}
	assertUnprovisioned()
	activation := m
	activation.draft = sessionDraft{Profile: &codex, Connection: "local", RecoveryChoice: "skip"}
	activated, activate, _ := activateClient(activation, clientCapability{Target: claudeClient, Command: claudeClient, Available: true})
	activation = settleApp(activated, activate).(harborModel)
	if !isPendingClaudeBinding(activation.draft.Profile) || activation.draft.Profile.ProfileID != p.ID || activation.draft.RecoveryChoice != "" {
		t.Fatalf("switch to Claude should preview the legacy Profile and clear approval: %+v", activation.draft)
	}
	assertUnprovisioned()
	key("n")
	// Exercise the normal submit command through record creation without opening a pane.
	next, cmd := m.Update(uiKey("ctrl+s"))
	msg := cmd().(appPreparedDraft)
	if msg.result.err != nil {
		t.Fatal(msg.result.err)
	}
	next, open := next.Update(msg)
	created := next.(harborModel).reviewed
	profiles, err := f.service.Profiles()
	if err != nil || len(profiles) != 1 || len(profiles[0].Clients) != 2 || open == nil ||
		!sameProfileBinding(created.Profile, msg.draft.Profile) || created.CLI != claudeClient {
		t.Fatalf("submit did not provision and create the Claude session: %+v, %+v, %v", created, profiles, err)
	}
	bound := claudeBindingForTest(t, profiles[0])
	if !sameProfileBinding(created.Profile, &bound) {
		t.Fatalf("session did not use the provisioned binding: %+v, want %+v", created.Profile, bound)
	}
	if _, err := os.Stat(filepath.Join(base, "claude", "hooks", "herdr-agent-state.sh")); err != nil {
		t.Fatalf("missing prepared hook: %v", err)
	}
	assertEmptyPrivateClaudeRoot(t, filepath.Join(base, "claude-runtime"))
	if records, err := initialProfileSessions(); err != nil || len(records) != 1 || records[0].ID != created.ID {
		t.Fatalf("expected a stored session for %s: %+v, %v", created.ID, records, err)
	}
}

type claudeRecoveryFailureService struct {
	*fakeApplicationService
	failPrepare bool
	err         error
}

func (f claudeRecoveryFailureService) PrepareRecovery(d sessionDraft) error {
	if d.RecoveryChoice == "" {
		return errRecoveryChoice
	}
	if f.failPrepare {
		return f.err
	}
	return nil
}

func (f claudeRecoveryFailureService) Create(sessionDraft) (session, error) {
	return session{}, f.err
}

func TestClaudeTUIFailedRecoverySetupClearsChoice(t *testing.T) {
	for _, failPrepare := range []bool{true, false} {
		for _, choice := range []string{"y", "s"} {
			f, shared, view := claudeTUIFixture(t)
			failure := errors.New("fixture creation failed")
			m := newHarborModel(claudeRecoveryFailureService{f, failPrepare, failure})
			m.screen, m.formActive = "new-form", true
			m.draft = sessionDraft{Profile: &shared, Client: claudeClient, Connection: "local", Directory: view.WorkingDirectory}
			next, cmd := m.Update(uiKey("ctrl+s"))
			next = settleApp(next, cmd)
			if got := next.(harborModel).screen; got != "new-recovery" {
				t.Fatalf("expected setup choice, got %s", got)
			}
			next, cmd = next.Update(uiKey(choice))
			m = settleApp(next, cmd).(harborModel)
			if m.screen != "new-form" || m.notice != failure.Error() || m.draft.RecoveryChoice != "" {
				t.Fatalf("failPrepare=%v, %s retained approval after failure: %s, %q, %q", failPrepare, choice, m.screen, m.notice, m.draft.RecoveryChoice)
			}
			next, cmd = m.Update(uiKey("ctrl+s"))
			if m = settleApp(next, cmd).(harborModel); m.screen != "new-recovery" {
				t.Fatalf("retry did not ask for a fresh choice: %s, %q", m.screen, m.notice)
			}
		}
	}
}

func assertClaudeTUIFits(t *testing.T, size [2]int, name, view string) {
	t.Helper()
	rows := strings.Split(view, "\n")
	if len(rows) > size[1] {
		t.Fatalf("%s height exceeded %v", name, size)
	}
	for _, row := range rows {
		if ansi.StringWidth(row) > size[0] {
			t.Fatalf("%s width exceeded %v: %q", name, size, ansi.Strip(row))
		}
	}
}

func TestClaudeTUIAccountsRefreshAndRejectsStaleProfiles(t *testing.T) {
	f, shared, _ := claudeTUIFixture(t)
	a, err := f.CreateProfile(profileCreateRequest{Name: strings.Repeat("Profile A ", 12), Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.CreateProfile(profileCreateRequest{Name: "Profile B", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	codexA, codexB := bindingFor(a), bindingFor(b)
	claudeA, claudeB := claudeBindingForTest(t, a), claudeBindingForTest(t, b)
	f.ClaudeAccounts = map[profileBinding]claudeAccountStatus{
		shared:  {Checked: true, LoggedIn: true, AuthMethod: "api_key"},
		claudeA: {Checked: true, LoggedIn: true, AuthMethod: "claude.ai"},
		claudeB: {Checked: true},
	}
	m := newHarborModel(f)
	m.width, m.height, m.activeProfile = 100, 30, &codexA
	next, cmd := m.Update(uiKey("a"))
	m = settleApp(next, cmd).(harborModel)
	if m.claudeAccount != nil {
		t.Fatal("inspected Claude without loaded Profile records")
	}
	next, cmd = m.Update(appLoaded{profiles: f.ProfileRecords, generation: m.listGeneration})
	m = settleApp(next, cmd).(harborModel)
	if m.claudeAccount == nil || m.claudeAccount.Binding != claudeA {
		t.Fatal("Accounts did not load the active Codex Profile’s Claude binding")
	}
	for _, mode := range []string{"color", "no-color", "ascii"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "no-color" {
				t.Setenv("NO_COLOR", "1")
			}
			if mode == "ascii" {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			}
			for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {58, 21}, {46, 15}, {44, 15}, {43, 15}} {
				resized, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				view := ansi.Strip(resized.View().Content)
				assertClaudeTUIFits(t, size, "accounts", view)
				meta := " · signed in"
				method := "Signed in · claude.ai"
				switch {
				case size[0] == 58:
					meta = "Profile A Pro…" + meta
				case size[0] < 44:
					meta = "Profile A"
					if !strings.Contains(view, "Profile A") {
						t.Fatalf("%v omitted the displayed Claude Profile name:\n%s", size, view)
					}
				case size[0] == 44 && colorOff():
					meta += ")"
				}
				if mode == "ascii" {
					meta, method = chromeText(meta), chromeText(method)
				}
				if !strings.Contains(view, meta) || !strings.Contains(view, method) {
					t.Fatalf("%v expected signed in and %q:\n%s", size, meta, view)
				}
			}
		})
	}

	oldCmd := m.beginClaudeAccountInspect()
	oldResult := oldCmd().(appClaudeAccountStatus)
	next, cmd = m.Update(uiKey("p"))
	m = settleApp(next, cmd).(harborModel)
	m.profileCursor = 2
	next, cmd = m.Update(uiKey("enter"))
	m = next.(harborModel)
	next, cmd = m.Update(cmd())
	m = next.(harborModel)
	if m.screen != "accounts" || m.activeProfile == nil || *m.activeProfile != codexB {
		t.Fatal("selecting Profile B did not return to its Accounts page")
	}
	next, _ = m.Update(oldResult)
	m = next.(harborModel)
	if m.claudeAccount != nil {
		t.Fatal("applied a stale Profile A result while viewing B")
	}
	oldResult.generation = m.claudeAccountGeneration
	next, _ = m.Update(oldResult)
	if next.(harborModel).claudeAccount != nil {
		t.Fatal("applied another Profile’s result with the current generation")
	}
	m = settleApp(m, cmd).(harborModel)
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Profile: Profile B · signed out", "Not signed in", "Run /login or claude auth login"} {
		if !strings.Contains(view, want) {
			t.Fatalf("Accounts missing %q:\n%s", want, view)
		}
	}
	narrow := m
	narrow.width, narrow.height = 58, 21
	if view := ansi.Strip(narrow.View().Content); !strings.Contains(view, "Profile B · signed out") {
		t.Fatalf("narrow Accounts lost the second Profile:\n%s", view)
	}
	status := *narrow.claudeAccount
	status.Checked = false
	narrow.claudeAccount = &status
	if view := ansi.Strip(narrow.View().Content); !strings.Contains(view, "Profile B · unverified") {
		t.Fatalf("narrow Accounts lost the unverified status:\n%s", view)
	}
	stale := m.beginClaudeAccountInspect()()
	f.ClaudeAccounts[claudeB] = claudeAccountStatus{Checked: true, LoggedIn: true, AuthMethod: "oauth"}
	next, cmd = m.Update(uiKey("r"))
	m = settleApp(next, cmd).(harborModel)
	next, _ = m.Update(stale)
	if status := next.(harborModel).claudeAccount; status == nil || !status.LoggedIn || status.AuthMethod != "oauth" {
		t.Fatalf("refresh lost the new result: %+v", status)
	}
}

type pendingClaudeAGYFallbackService struct {
	*fakeApplicationService
	agyBinding profileBinding
	agyCalls   int
}

func (f *pendingClaudeAGYFallbackService) ProfileEnvironment(b profileBinding) (appEnvironment, error) {
	return appEnvironment{
		Profile: &b, Directory: "/fixture/project", CodexVersion: "unknown",
		AGYVersion: "1.0.0", ClaudeVersion: "2.1.332", LastClient: claudeClient,
		AGYOptions: agyOptions{Model: "saved-agy-model"},
	}, nil
}

func (f *pendingClaudeAGYFallbackService) EnsureAGYProfileBinding() (profileBinding, error) {
	f.agyCalls++
	return f.agyBinding, nil
}

func TestClaudeTUINewSessionKeepsPendingBindingAheadOfAGYFallback(t *testing.T) {
	p := profile{ID: "legacy", WorkspaceID: "fixture-ws", Name: "Legacy", Kind: profileIsolated,
		Clients: []profileClientHome{{ID: "codex-env", Client: "codex"}}}
	codex := bindingFor(p)
	agy := profileBinding{WorkspaceID: p.WorkspaceID, ProfileID: "agy", EnvironmentID: "agy-env", Client: agyClient}
	service := &pendingClaudeAGYFallbackService{
		fakeApplicationService: &fakeApplicationService{
			ProfileRecords: []profile{p}, SelectedProfile: &codex,
			Env: &appEnvironment{Profile: &codex},
		},
		agyBinding: agy,
	}
	m := newHarborModel(service)
	m.activeProfile = &codex
	m = settleApp(m, m.prepareNewSession()).(harborModel)
	if service.agyCalls != 0 {
		t.Fatalf("AGY fallback ran %d times despite a pending Claude binding", service.agyCalls)
	}
	if !isPendingClaudeBinding(m.draft.Profile) || m.draft.Profile.ProfileID != p.ID || m.draft.Client != claudeClient {
		t.Fatalf("new session lost its pending Claude binding: %+v", m.draft)
	}
	if m.draft.AGYOptions != nil {
		t.Fatalf("Claude draft retained saved AGY options: %+v", m.draft.AGYOptions)
	}
}

func TestClaudeTUIAccountsDoesNotProvisionLegacyProfile(t *testing.T) {
	f := newClaudeStageFixture(t)
	shared := f.createProfile(t)
	legacy := claudeStage2CodexOnly(t, f)
	m := newHarborModel(f.service)
	m.screen = "accounts"
	codex := bindingFor(legacy)
	m.activeProfile = &codex
	var err error
	m.profiles, err = f.service.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	before := string(claudeStage2Registry(t, f))
	m = settleApp(m, m.beginClaudeAccountInspect()).(harborModel)
	if m.claudeAccount == nil || m.claudeAccount.Binding != shared {
		t.Fatalf("Accounts did not fall back to the existing Claude binding: %+v", m.claudeAccount)
	}
	m.profiles = []profile{legacy}
	if cmd := m.beginClaudeAccountInspect(); cmd != nil || m.claudeAccount != nil {
		t.Fatal("Accounts attempted a read without a Claude binding")
	}
	for _, name := range []string{"claude", "claude-runtime"} {
		if _, err := os.Lstat(filepath.Join(f.state, "profiles", legacy.ID, name)); !os.IsNotExist(err) {
			t.Fatalf("Accounts changed the legacy Profile's %s directory: %v", name, err)
		}
	}
	if string(claudeStage2Registry(t, f)) != before {
		t.Fatal("Accounts changed the Profile registry")
	}
}

func claudeMagpieTUIFixture(t *testing.T) (*fakeApplicationService, profileBinding, sessionView) {
	t.Helper()
	f, binding, view := claudeTUIFixture(t)
	instance := magpieInstance{ID: "gateway-a", Name: "Fixture gateway", Kind: "external", Address: "http://127.0.0.1:1234"}
	f.KnownInstances = []magpieInstance{instance}
	f.Models = []catalogModel{
		{ID: "api/alpha", SupportedEfforts: []string{"high"}},
		{ID: "api/beta"},
		{ID: "gpt-official"},
		{ID: "antigravity/blocked"},
		{ID: "auto/coding", OwnedBy: "group"},
	}
	view.Version = 3
	view.Mode, view.InstanceID, view.MagpieModel, view.MagpieURL = "magpie", instance.ID, "api/alpha", instance.Address
	view.Runtime.Presence = "confirmed_exit"
	view.Conversation.Provenance = "herdr-pane-observation"
	view.Conversation.ObservedAt = time.Now()
	view.Conversation.Pane, view.Conversation.SocketIdentity, view.Conversation.RunToken = "pane-1", "1:2", "run-1"
	f.Sessions[0] = view
	return f, binding, view
}

func claudeTUIKey(m harborModel, key string) harborModel {
	next, cmd := m.Update(uiKey(key))
	return settleApp(next, cmd).(harborModel)
}

func requireClaudeTUIView(t *testing.T, m harborModel, wants ...string) {
	t.Helper()
	view := ansi.Strip(m.View().Content)
	for _, want := range wants {
		if !strings.Contains(view, want) {
			t.Fatalf("%s missing %q:\n%s", m.screen, want, view)
		}
	}
	for _, row := range strings.Split(view, "\n") {
		if ansi.StringWidth(row) > m.width {
			t.Fatalf("row exceeds width %d: %q", m.width, row)
		}
	}
}

func TestClaudeTUIMagpieCreation(t *testing.T) {
	for _, width := range []int{160, 100, 80, 60} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			f, binding, _ := claudeMagpieTUIFixture(t)
			f.Sessions = nil
			m := newHarborModel(f)
			m.width, m.height = width, 24
			m.screen, m.formActive, m.formPane, m.formFocus = "new-form", true, "left", formConnection
			m.environment = *f.Env
			m.profiles = f.ProfileRecords
			m.draft = sessionDraft{Client: claudeClient, Profile: &binding, Connection: "local", Directory: f.Env.Directory}
			requireClaudeTUIView(t, m, "[Native]", "Magpie", "Native Claude config", "Shared Claude config:")
			f.ClaudeCatalogErr = errors.New("Claude requires Magpie to report Antigravity isolation and disabled account discovery")
			m = claudeTUIKey(m, "right")
			requireClaudeTUIView(t, m, "[Magpie]", "Instance", "disabled account")
			if m.draft.Instance != "gateway-a" || m.draft.Model != "" || !m.formFieldVisible(formOptions) || len(m.models) != 0 {
				t.Fatalf("invalid blocked draft: %+v", m.draft)
			}
			f.ClaudeCatalogErr = nil
			m.formFocus = formModel
			m = claudeTUIKey(m, "enter")
			requireClaudeTUIView(t, m, "api/alpha", "api/beta", "Auxiliary", "Acknowledge")
			for _, forbidden := range []string{"gpt-official", "antigravity/blocked", "auto/coding", "Reasoning", "Responses", "Permission mode"} {
				if strings.Contains(ansi.Strip(m.View().Content), forbidden) {
					t.Fatalf("picker shows %q", forbidden)
				}
			}
			if f.Acknowledged["gateway-a"] {
				t.Fatal("opening the picker acknowledged auxiliary routing")
			}
			m = claudeTUIKey(m, "down")
			m = claudeTUIKey(m, "enter")
			if m.screen != "new-form" || m.draft.Model != "api/beta" || !f.Acknowledged["gateway-a"] || len(f.Sessions) != 0 {
				t.Fatalf("unexpected model application: %+v, calls %v", m.draft, f.Calls)
			}
			m.formFocus = formConnection
			m = claudeTUIKey(m, "left")
			requireClaudeTUIView(t, m, "[Native]", "Native Claude config")
			if m.draft.Connection != "local" || m.draft.Instance != "" || m.draft.Model != "" || m.formHasRightDrawer(formInstance) {
				t.Fatalf("Native draft retained Magpie state: %+v", m.draft)
			}
		})
	}
}

func TestClaudeTUIMagpieContextAndChangeModelShortcuts(t *testing.T) {
	f, _, _ := claudeMagpieTUIFixture(t)
	m := newHarborModel(f)
	m.width, m.height, m.sessions = 150, 42, f.Sessions
	requireClaudeTUIView(t, m, "o Context")
	m = claudeTUIKey(m, "o")
	if m.screen != "sessions" || !m.previewExpanded {
		t.Fatal("Sessions o did not expand Context")
	}
	m = claudeTUIKey(m, "o")
	if m.screen != "sessions" || m.previewExpanded {
		t.Fatal("Sessions o did not collapse Context")
	}
	m = claudeTUIKey(m, ".")
	requireClaudeTUIView(t, m, "O Change model")
	m = claudeTUIKey(m, "O")
	if m.screen != claudeModelScreen {
		t.Fatal("More menu O did not open Change model")
	}
}

func TestClaudeTUIMagpieRecoveryRecheck(t *testing.T) {
	for _, reason := range []string{"Magpie instance offline", "disabled account discovery required", "Model unavailable in the recorded gateway"} {
		t.Run(reason, func(t *testing.T) {
			f, _, view := claudeMagpieTUIFixture(t)
			f.ClaudeRecoveryErr = errors.New(reason)
			m := newHarborModel(f)
			m.width, m.height, m.sessions = 60, 24, f.Sessions
			m = claudeTUIKey(m, "enter")
			requireClaudeTUIView(t, m, "Recovery blocked", reason, "Recheck", "gateway-a", "api/alpha", "claude --resume")
			m = claudeTUIKey(m, "enter")
			if f.LastApproval != nil || m.recoveryBlocked == "" {
				t.Fatal("blocked recovery proceeded")
			}
			f.ClaudeRecoveryErr = nil
			m = claudeTUIKey(m, "r")
			requireClaudeTUIView(t, m, "Resume conversation", "gateway-a", "api/alpha", "/fixture/claude", "claude --resume")
			if m.recoveryBlocked != "" || !sameSession(m.reviewed, view.session) {
				t.Fatal("recheck did not preserve the recorded target")
			}
			m = claudeTUIKey(m, "esc")
			f.ClaudeCatalogErr = errors.New(reason)
			m = claudeTUIKey(m, "i")
			title, body, _, _ := m.secondaryContent()
			if title != "Session details" || !strings.Contains(body, reason) || !strings.Contains(body, exactClaudeRecoveryCommand(view.session)) {
				t.Fatalf("details missing recovery data: %s", body)
			}
			f.ClaudeCatalogErr = nil
			m = claudeTUIKey(m, "r")
			if strings.Contains(m.details(view), reason) {
				t.Fatal("Details kept a cleared gateway blocker")
			}
		})
	}
}

func TestClaudeTUIMagpieRecoveryRetryKeepsTarget(t *testing.T) {
	f, _, view := claudeMagpieTUIFixture(t)
	m := newHarborModel(f)
	m.width, m.height, m.sessions = 100, 24, f.Sessions
	m = claudeTUIKey(m, "enter")
	m.reviewOpenedAt = time.Time{}
	f.Err = errors.New("Magpie instance offline; start the recorded gateway and retry")
	m = claudeTUIKey(m, "enter")
	requireClaudeTUIView(t, m, "Retry recovery", "Magpie instance offline", "gateway-a", "api/alpha")
	if m.recoveryCursor != 0 || !sameSession(m.reviewed, view.session) {
		t.Fatal("failed handoff changed the reviewed target")
	}
	f.Err = nil
	m.reviewOpenedAt = time.Time{}
	_ = claudeTUIKey(m, "enter")
	if f.LastApproval == nil || f.LastApproval.Recovery == nil ||
		f.LastApproval.Recovery.Target != view.Conversation.Reference ||
		f.LastApproval.Session.InstanceID != view.InstanceID {
		t.Fatalf("retry changed recovery intent: %+v", f.LastApproval)
	}
}
