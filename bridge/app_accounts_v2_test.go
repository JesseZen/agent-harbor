package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestAccountsV2ControlsAndResults(t *testing.T) {
	for _, size := range [][2]int{{160, 45}, {100, 30}, {60, 20}} {
		m := newHarborModel(&fakeApplicationService{})
		m.screen = "accounts"
		m.width = size[0]
		m.height = size[1]
		p, ok := m.accountsPage()
		if !ok || !strings.Contains(p.view(), "Select a Profile") {
			t.Fatal("missing evidence state")
		}
		binding := profileBinding{ProfileID: "A"}
		m.accountProfile = &binding
		m.cacheAccountSnapshot(walkthroughAccounts(binding))
		m.accountRow = "backup"
		m.reconcileAccountRow()
		p, _ = m.accountsPage()
		if !strings.Contains(p.view(), "Refresh all") {
			t.Fatalf("missing refresh scope at %v", size)
		}
		for _, a := range []string{"account:i", "account:s", "account:r", "account:?"} {
			found := false
			for _, r := range p.Hits {
				if r.ID == a {
					found = true
					if p.target(r.X, r.Y) != a {
						t.Fatal("wrong hit")
					}
				}
			}
			if !found {
				t.Fatalf("unreachable %s at %v", a, size)
			}
		}
		if size[0] == 60 {
			if !strings.HasSuffix(strings.TrimSpace(ansi.Strip(p.Lines[len(p.Lines)-1])), "...") {
				t.Fatal("missing overflow marker")
			}
			next, _ := m.Update(uiKey("?"))
			help := next.(harborModel)
			if help.screen != "help" || !strings.Contains(help.helpView(), "Log out locally") {
				t.Fatal("hidden action missing from help")
			}
		}
		m.screen = "accounts-busy"
		for _, key := range []string{"s", accountLoginKey, "q", "?", "esc"} {
			n, c, h := m.accountsPageInput(uiKey(key))
			if !h || c != nil || n.(harborModel).screen != "accounts-busy" {
				t.Fatalf("busy leaked %s", key)
			}
		}
		m.scroll = 900
		n, _, handled := m.accountsPageInput(appAccountDone{result: strings.Repeat("Synthetic session · Unknown: identity unconfirmed\n", 60), err: errors.New("Synthetic action failed")})
		m = n.(harborModel)
		if !handled || m.scroll != 0 || m.uiFocus != "account:back" || !strings.Contains(m.accountResult, "Synthetic action failed") {
			t.Fatal("completion discarded evidence")
		}
		n, _, _ = m.accountsPageInput(uiKey("pgdown"))
		m = n.(harborModel)
		p, _ = m.accountsPage()
		if !strings.Contains(p.view(), "Unknown") || strings.Contains(p.view(), "Use selected login") {
			t.Fatal("wrong result context")
		}
		found := false
		for _, r := range p.Hits {
			if r.ID == "account:back" {
				found = true
				n, _, _ = m.accountsPageInput(tea.MouseClickMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
				m = n.(harborModel)
				break
			}
		}
		if !found || m.screen != "accounts" || m.scroll != 0 {
			t.Fatal("back unreachable")
		}
	}
}
func TestAccountsV2HiddenAndStale(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "sessions"
	if !strings.Contains(m.View().Content, "Accounts") {
		t.Fatal("default account entry missing")
	}
	if _, ok := m.accountsPage(); ok {
		t.Fatal("account page visible")
	}
	n, _, handled := m.accountsPageInput(appAccountDone{result: "stale"})
	if !handled || n.(harborModel).screen != "sessions" {
		t.Fatal("stale result navigated")
	}
}

// The legacy seam remains source compatible but cannot mutate ambient login.
func TestAccountsRequireProfile(t *testing.T) {
	result, err := (harborService{}).CodexAccountAction("switch", nil, nil, nil)
	if err == nil || result != "" {
		t.Fatal("ambient account action accepted")
	}
}

func TestAccountsV2RemoveSavedLogin(t *testing.T) {
	binding := profileBinding{ProfileID: "A", Client: "codex"}
	active := savedCodexAccount{Key: "user::workspace-a", Email: "same@example.test", Workspace: "Workspace A", Active: true, Usage: walkthroughUsage(18, 32)}
	revoked := savedCodexAccount{Key: "user::workspace-b", Email: active.Email, Workspace: "Workspace B", Plan: "business",
		Usage: &savedAccountUsage{Refresh: savedUsageRefresh{Status: "http_error", HTTPStatus: 401, ErrorCode: "token_revoked"}}}
	other := savedCodexAccount{Key: "other::workspace-c", Email: "other@example.test", Usage: walkthroughUsage(25, 50)}
	snapshot := profileAccountResult{Profile: binding, ProfileName: "Owner Profile", State: "selected", Selected: active.Key, Accounts: []savedCodexAccount{active, revoked, other}}
	reread := snapshot
	reread.Accounts = []savedCodexAccount{active, other}
	reread.Accounts[0].Usage, reread.Accounts[1].Usage = nil, nil
	service := &fakeAccountsAppService{applicationService: &fakeApplicationService{}, removeRes: reread}
	m := newHarborModel(service)
	defer m.cancelRefresh()
	m.screen, m.accountProfile, m.width, m.height = "accounts", &binding, 64, 24
	m.cacheAccountSnapshot(snapshot)
	m.accountRow, m.uiFocus = revoked.Key, accountRowPrefix+revoked.Key
	press := func(key string) tea.Cmd {
		t.Helper()
		next, cmd := m.Update(uiKey(key))
		m = next.(harborModel)
		return cmd
	}
	click := func(id string) tea.Cmd {
		t.Helper()
		page := m.renderedPage()
		hit, ok := findPageHit(page, id)
		if !ok {
			t.Fatalf("missing %s in %q", id, m.View().Content)
		}
		next, cmd := m.Update(tea.MouseClickMsg{X: hit.X, Y: hit.Y, Button: tea.MouseLeft})
		m = next.(harborModel)
		return cmd
	}
	// The sign-out dialog follows the active workspace, even when B has focus.
	press("o")
	if view := m.View().Content; !strings.Contains(view, active.Workspace) || strings.Contains(view, revoked.Workspace) {
		t.Fatalf("sign-out reviewed the wrong workspace: %q", view)
	}
	press("esc")
	press("enter")
	if m.screen != "accounts-detail" {
		t.Fatal("could not open revoked login details")
	}
	for _, cancel := range []string{"enter", "esc"} {
		if cmd := press("x"); cmd != nil || m.screen != "accounts-remove-confirm" {
			t.Fatal("revoked login could not be reviewed")
		}
		for _, label := range []string{"Owner Profile", active.Email, revoked.Workspace, "business"} {
			if !strings.Contains(m.View().Content, label) {
				t.Fatalf("removal review missing %q", label)
			}
		}
		if cmd := press(cancel); cmd != nil || m.screen != "accounts-detail" {
			t.Fatal("cancel did not return to Details")
		}
	}
	click("account:remove")
	if cmd := click("account:cancel-review"); cmd != nil || m.screen != "accounts-detail" {
		t.Fatal("mouse cancel did not return to Details")
	}
	click("account:remove")
	m.accountRow = other.Key // Mutating focus cannot change the reviewed key.
	m.accountUsagePending = true
	oldGeneration := m.accountGeneration
	cmd := click("account:confirm-remove")
	if cmd == nil || m.screen != "accounts-busy" || m.accountGeneration == oldGeneration {
		t.Fatal("mouse confirm did not start scoped removal")
	}
	next, followup := m.Update(cmd())
	m = next.(harborModel)
	if followup != nil || m.screen != "accounts-result" || !strings.Contains(m.accountResult, "Saved login removed.") {
		t.Fatal("removal refreshed quota or lost its result")
	}
	if len(service.removeRequests) != 1 || service.removeRequests[0].Selected != revoked.Key || service.removeRequests[0].Profile != binding {
		t.Fatalf("removal did not bind the reviewed Profile and full key: %+v", service.removeRequests)
	}
	press("esc")
	for _, msg := range []tea.Msg{
		appAccountStatus{generation: oldGeneration, profile: binding, result: snapshot},
		appAccountRead{generation: oldGeneration, request: codexAccountRequest{Profile: binding, Action: "refresh-usage"}, result: snapshot},
	} {
		next, cmd := m.Update(msg)
		m = next.(harborModel)
		if cmd != nil || len(m.accountSnapshot.Accounts) != 2 || hasSavedAccount(m.accountSnapshot.Accounts, revoked.Key) ||
			m.accountSnapshot.Accounts[0].Usage != active.Usage || m.accountSnapshot.Accounts[1].Usage != other.Usage {
			t.Fatal("late read restored removed login or replaced surviving quota")
		}
	}
	m.accountRow, m.uiFocus = active.Key, accountRowPrefix+active.Key
	if cmd := press("x"); cmd != nil || !strings.Contains(m.accountResult, "Log out locally or switch") {
		t.Fatal("active row did not show the removal refusal")
	}
	press("esc")
	for _, focus := range []string{accountRowPrefix, agyAccountRowID} {
		m.uiFocus = focus
		if cmd := press("x"); cmd != nil || m.screen != "accounts" {
			t.Fatalf("remove available on %q", focus)
		}
	}
	m.accountRow, m.uiFocus = other.Key, accountRowPrefix+other.Key
	press("x")
	changed := profileBinding{ProfileID: "B", Client: "codex"}
	m.accountProfile = &changed
	if cmd := press("y"); cmd != nil || !strings.Contains(m.accountResult, "Profile changed") {
		t.Fatal("confirmation after changing Profiles was accepted")
	}
}

type accountsRetryService struct {
	*fakeApplicationService
	calls            int
	entered, release chan struct{}
	ready            []savedCodexAccount
	commitFirst      bool
}

func (s *accountsRetryService) ProfileCodexAccounts(ctx context.Context, req codexAccountRequest, _ io.Reader, _, _ io.Writer) (profileAccountResult, error) {
	s.calls++
	if s.calls == 1 {
		return profileAccountResult{}, &accountTurnPending{name: "Synthetic busy session"}
	}
	if s.commitFirst {
		if err := req.beginCommit(ctx); err != nil {
			return profileAccountResult{}, err
		}
	}
	close(s.entered)
	<-s.release
	if !s.commitFirst {
		if err := req.beginCommit(ctx); err != nil {
			return profileAccountResult{}, err
		}
	}
	return profileAccountResult{Profile: req.Profile, ProfileName: "Coding", State: "signed-out", Accounts: s.ready}, nil
}

func TestAccountsV2EscapeDuringAutomaticLogoutRecheck(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprint(committed), func(t *testing.T) {
			service := &accountsRetryService{fakeApplicationService: &fakeApplicationService{},
				entered: make(chan struct{}), release: make(chan struct{}), commitFirst: committed}
			m := newHarborModel(service)
			defer m.cancelRefresh()
			binding := profileBinding{ProfileID: "A", Client: "codex"}
			m.screen, m.accountProfile = "accounts", &binding
			snapshot := walkthroughAccounts(binding)
			m.cacheAccountSnapshot(snapshot)
			next, cmd := m.runAccountAction("signed-out", snapshot.Selected)
			m = next.(harborModel)
			next, timer := m.Update(cmd())
			m = next.(harborModel)
			if m.accountWaiting == nil || timer == nil {
				t.Fatal("busy result did not schedule a retry")
			}
			operation := m.accountWaiting
			next, cmd = m.Update(appAccountRetry{operation})
			m = next.(harborModel)
			if m.accountWaiting != operation || !m.accountRetryInFlight || cmd == nil {
				t.Fatal("automatic retry lost the cancellation handle")
			}
			next, duplicate := m.Update(appAccountRetry{operation})
			m = next.(harborModel)
			if duplicate != nil {
				t.Fatal("an in-flight retry scheduled a second worker")
			}
			done := make(chan tea.Msg, 1)
			go func() { done <- cmd() }()
			defer func() {
				select {
				case <-service.release:
				default:
					close(service.release)
				}
			}()
			select {
			case <-service.entered:
			case <-time.After(2 * time.Second):
				t.Fatal("retry did not enter the service")
			}
			next, _ = m.Update(uiKey("esc"))
			m = next.(harborModel)
			if committed && m.screen != "accounts-busy" || !committed &&
				(m.screen != "accounts" || m.accountGeneration == operation.generation) {
				t.Fatalf("Esc entered %s with committed=%v", m.screen, committed)
			}
			close(service.release)
			select {
			case event := <-done:
				next, _ = m.Update(event)
				m = next.(harborModel)
			case <-time.After(2 * time.Second):
				t.Fatal("retry did not finish")
			}
			if committed {
				if m.screen != "accounts-result" || !strings.Contains(m.accountResult, "Not signed in") {
					t.Fatalf("committed action lost its result: %s %s", m.screen, m.accountResult)
				}
			} else if m.screen != "accounts" || m.accountSnapshot.Selected != snapshot.Selected || m.accountResult != "" {
				t.Fatal("cancelled action changed the displayed login")
			}
		})
	}
}

func TestAccountsV2CapturesSelectedCodexSession(t *testing.T) {
	binding := profileBinding{ProfileID: "A", Client: "codex"}
	service := &fakeAccountsAppService{applicationService: &fakeApplicationService{}}
	model := newHarborModel(service)
	defer model.cancelRefresh()
	model.activeProfile = &binding
	model.sessions = []sessionView{{session: session{ID: "selected-session", CLI: "codex", Profile: &binding, WorkingDirectory: "/project"}}}
	next, _ := model.Update(uiKey("a"))
	model = next.(harborModel)
	if model.screen != "accounts" || model.accountSessionID != "selected-session" {
		t.Fatalf("Accounts did not capture the selected session: %s, %q", model.screen, model.accountSessionID)
	}
	model.inspectAccounts(binding, false)()
	if service.lastInspectReq.sessionID != model.accountSessionID {
		t.Fatal("Accounts inspection lost the session context")
	}
	_, cmd := model.runAccountAction("remove", "user::workspace")
	cmd()
	if len(service.removeRequests) != 1 || service.removeRequests[0].sessionID != model.accountSessionID {
		t.Fatal("Accounts removal lost the session context")
	}
}
