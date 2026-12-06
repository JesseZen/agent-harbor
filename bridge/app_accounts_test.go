package main

import (
	"context"
	"encoding/json"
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

func TestAppAccountRowCursorHoverAndLogin(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	t.Setenv("NO_COLOR", "")
	os.Unsetenv("NO_COLOR")
	old := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = old })

	m := newHarborModel(&fakeApplicationService{})
	m.screen, m.accountRow, m.uiFocus = "accounts", "first", accountRowPrefix+"first"
	m.accountProfile = &profileBinding{ProfileID: "test"}
	m.accountSnapshot = &profileAccountResult{
		ProfileName: "Default", State: "selected", Selected: "first",
		Accounts: []savedCodexAccount{
			{Key: "first", Email: "first@example.test", Plan: "plus"},
			{Key: "second", Email: "second@example.test", Plan: "plus"},
		},
	}
	page, _ := m.accountsPage()
	var target uiRect
	for _, hit := range page.Hits {
		if hit.ID == accountRowPrefix+"second" {
			target = hit
		}
	}
	if target.W == 0 {
		t.Fatal("second row has no mouse target")
	}
	verify := func(email, mark, fgRole, bgRole string) {
		t.Helper()
		page, _ := m.accountsPage()
		for _, row := range page.Lines {
			if !strings.Contains(row, email) {
				continue
			}
			style := fg(fgRole).Background(lipgloss.Color(harborPalette[bgRole]))
			want := paint(style, mark+email)
			prefix := strings.TrimSuffix(strings.TrimSuffix(want, "\x1b[0m"), "\x1b[m")
			if !strings.HasPrefix(row, prefix) {
				t.Fatalf("%s: got %q, expected prefix %q", email, row, prefix)
			}
			if strings.Contains(ansi.Strip(row), "✓") != (email == "first@example.test") {
				t.Fatalf("wrong current login in %q", row)
			}
			return
		}
		t.Fatalf("no row for %s", email)
	}
	verify("first@example.test", "> ", "clientCodex", "bg")
	n, _ := m.Update(tea.MouseMotionMsg{X: target.X, Y: target.Y})
	m = n.(harborModel)
	verify("first@example.test", "> ", "clientCodex", "bg")
	verify("second@example.test", "  ", "text", "selBg")
	n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = n.(harborModel)
	verify("first@example.test", "  ", "clientCodex", "bg")
	verify("second@example.test", "> ", "brand", "selBg")
	n, _ = m.Update(tea.MouseMotionMsg{X: 0, Y: 0})
	m = n.(harborModel)
	verify("second@example.test", "> ", "brand", "bg")
	first, ok := findPageHit(page, accountRowPrefix+"first")
	if !ok {
		t.Fatal("first row has no mouse target")
	}
	n, _ = m.Update(tea.MouseMotionMsg{X: first.X, Y: first.Y})
	m = n.(harborModel)
	verify("first@example.test", "  ", "clientCodex", "selBg")
}

func TestAppAccountClientLoginColors(t *testing.T) {
	for _, mode := range []struct {
		name           string
		noColor, ascii bool
	}{{"color", false, false}, {"no-color", true, false}, {"ascii", false, true}, {"plain-ascii", true, true}} {
		t.Run(mode.name, func(t *testing.T) {
			setTestColorProfile(t, mode.noColor, mode.ascii)
			m := newHarborModel(&fakeApplicationService{})
			defer m.cancelRefresh()
			m.accountSnapshot = &profileAccountResult{State: "signed-out"}
			m.agyAccount = &agyAccountSnapshot{Observed: true, Email: "agy@example.test", UpdatedAt: time.Now()}
			m.profiles = []profile{{
				ID: "test", Name: "Test", Clients: []profileClientHome{{Client: claudeClient}},
			}}
			binding := existingClaudeBinding(m.profiles, nil)
			m.claudeAccount = &claudeAccountStatus{Binding: binding, Checked: true, LoggedIn: true}
			m.rowHover = agyAccountRowID
			p := newUIPage(100, 30)
			m.appendCodexAccountTable(&p)
			m.appendAGYAccountSection(&p, true)
			m.appendClaudeAccountSection(&p)
			check := func(page uiPage, style lipgloss.Style, label, text string) {
				t.Helper()
				want := paint(style, text)
				for _, line := range page.Lines {
					if strings.Contains(ansi.Strip(line), label) {
						if !strings.Contains(line, want) || mode.noColor && line != ansi.Strip(line) {
							t.Fatalf("%s: expected %q in %q", label, want, line)
						}
						return
					}
				}
				t.Fatalf("missing account row %q", label)
			}
			mark := chromeText("✓")
			emailWidth, _, _, _ := accountTableColumns(p.Width)
			check(p, fg("clientCodex"), "Not signed in", "  "+accountTableCell("Not signed in", max(len("Not signed in")+1, emailWidth-2))+mark)
			agyStyle := fg("clientAGY").Background(lipgloss.Color(harborPalette["selBg"]))
			check(p, agyStyle, "agy@example.test", mark)
			check(p, agyStyle, "agy@example.test", "  "+accountTableCell("agy@example.test", emailWidth-3))
			check(p, fg("clientClaude"), "Signed in", mark+" Signed in")

			m.claudeAccount.LoggedIn = false
			p = newUIPage(100, 30)
			m.appendClaudeAccountSection(&p)
			check(p, fg("text"), "Not signed in", "Not signed in")
		})
	}
}

func TestAccountDetailsAlignFieldsAndReadCardExpiry(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen, m.accountRow, m.width = "accounts-detail", "A", 42
	var account savedCodexAccount
	err := json.Unmarshal([]byte(`{
	    "account_key": "A", "email": "a@example.test", "alias": "work", "plan": "plus",
	    "account_name": "多字节工作区名称超出详情值栏宽度",
	    "usage": {"source": "api", "refresh": {"status": "ok"}, "reset_credits": 1,
	        "reset_credit": [{"title":"Fixture reset card", "status":"available", "expires_at":"2090-12-15T15:21:00Z"}]}
	}`), &account)
	if err != nil || !account.Usage.hasResetCard() {
		t.Fatalf("did not read redeemable card: %v", err)
	}
	m.accountSnapshot = &profileAccountResult{
		ProfileName: "Default", State: "selected", Selected: "A", Accounts: []savedCodexAccount{account},
	}
	fields := map[string]string{
		"Profile": "Default", "Email": "a@example.test", "Alias": "work", "Plan": "plus",
		"5h left": "N/A", "7d left": "N/A", "Reset cards": "1 available",
		"Expires": account.Usage.ResetCredits[0].expiration().Local().Format(weeklyResetFormat),
	}
	lines := m.accountContent().Lines
	for _, line := range lines {
		line = ansi.Strip(line)
		if ansi.StringWidth(line) > m.width-2 || strings.Contains(line, "Current login") || strings.Contains(line, "Fixture reset card") {
			t.Fatalf("unexpected detail line %q", line)
		}
		for label, value := range fields {
			if line == label+strings.Repeat(" ", 14-len(label))+value {
				delete(fields, label)
				break
			}
		}
	}
	if len(fields) != 0 {
		t.Fatalf("missing aligned fields %v in %q", fields, lines)
	}
	if !strings.Contains(ansi.Strip(strings.Join(lines, "\n")), "\n              栏宽度") {
		t.Fatalf("wrapped workspace name did not continue in the value column: %q", lines)
	}
}

func TestAccountsShowsProfileQuotaByAccountKey(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	binding := profileBinding{ProfileID: "A"}
	m.screen, m.accountProfile, m.accountGeneration = "accounts", &binding, 2
	m.accountSnapshot = &profileAccountResult{
		State: "selected", Selected: "A",
		Accounts: []savedCodexAccount{
			{Key: "A", Email: "team@example.test", Plan: "team", Active: true},
			{Key: "B", Email: "other@example.test", Plan: "plus"},
		},
	}
	used := 73.0
	usage := &savedAccountUsage{Source: "api", Primary: &savedUsageWindow{UsedPercent: &used, Minutes: 10080, ResetsAt: 2000000000}}
	usage.Refresh.Status = "ok"
	other := *usage
	other.Refresh.Status = "http_error"
	refresh := appAccountRead{generation: 1, request: codexAccountRequest{Profile: binding, Action: "usage"}}
	refresh.result.Accounts = []savedCodexAccount{{Key: "B", Usage: &other}, {Key: "A", Usage: usage}}
	next, _, _ := m.accountsPageInput(refresh)
	if next.(harborModel).accountSnapshot.Accounts[0].Usage != nil {
		t.Fatal("stale refresh supplied quota")
	}
	refresh.generation = 2
	refresh.request.Profile.ProfileID = "another-profile"
	next, _, _ = m.accountsPageInput(refresh)
	if next.(harborModel).accountSnapshot.Accounts[0].Usage != nil {
		t.Fatal("another Profile supplied quota")
	}
	refresh.request.Profile = binding
	next, _, _ = m.accountsPageInput(refresh)
	m = next.(harborModel)
	for _, width := range []int{160, 100, 80, 70, 69, 60, 42, 36} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m.width, m.height = width, 24
			page := ansi.Strip(m.View().Content)
			if strings.Count(page, "27%") != 1 || strings.Contains(page, "73%") ||
				!strings.Contains(page, "Email") || !strings.Contains(page, "Plan") ||
				!strings.Contains(page, "5h left") || !strings.Contains(page, "7d left") ||
				!strings.Contains(page, "Claude Code") || !strings.Contains(page, "Antigravity") ||
				!strings.Contains(page, "Native terminal") {
				t.Fatal(page)
			}
			for _, line := range strings.Split(page, "\n") {
				if !strings.Contains(line, "27%") {
					continue
				}
				if !strings.Contains(line, "team") || !strings.Contains(line, "N/A") ||
					strings.Contains(line, time.Unix(2000000000, 0).Local().Format("Jan 02 Mon 3:04 PM")) != (width >= 70) ||
					strings.ContainsAny(line, "▆#") != (width >= 88) {
					t.Fatal(line)
				}
			}
		})
	}
	m.width, m.height, m.uiFocus = 39, 16, accountRowPrefix+"A"
	narrow := ansi.Strip(m.View().Content)
	if !strings.Contains(narrow, "team@example.test ✓") || !strings.Contains(narrow, "27%") {
		t.Fatalf("focused account and quota must both fit the narrow popup:\n%s", narrow)
	}
}

func TestAccountQuotaResetFormat(t *testing.T) {
	at := time.Date(2026, time.November, 18, 12, 42, 0, 0, time.Local).Unix()
	short, weekly := 12.0, 68.0
	usage := savedAccountUsage{Source: "api"}
	usage.Refresh.Status = "ok"
	usage.Primary = &savedUsageWindow{UsedPercent: &short, Minutes: 300, ResetsAt: at}
	usage.Secondary = &savedUsageWindow{UsedPercent: &weekly, Minutes: 10080, ResetsAt: at}
	for _, tc := range []struct {
		minutes, width int
		want           string
	}{
		{300, 7, "88%"},
		{300, shortQuotaWidth, "88%  12:42 PM"},
		{10080, 7, "32%"},
		{10080, weeklyQuotaWidth, "32%  Nov 18 Wed 12:42 PM"},
	} {
		if got := strings.TrimSpace(ansi.Strip((harborModel{}).accountQuotaCellStyled(&usage, tc.minutes, tc.width, fg))); got != tc.want {
			t.Errorf("%d min at %d columns: got %q, want %q", tc.minutes, tc.width, got, tc.want)
		}
	}
}

func TestQuotaRemainingRole(t *testing.T) {
	for remaining, want := range map[int]string{0: "bad", 20: "bad", 21: "warn", 40: "warn", 41: "ok", 100: "ok"} {
		if got := quotaRemainingRole(remaining); got != want {
			t.Errorf("%d%% remaining = %s, want %s", remaining, got, want)
		}
	}
}

func TestAccountEntryAndResult(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	next, _ := m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = next.(harborModel)
	if m.screen != "accounts" {
		t.Fatal(m.screen)
	}
	detail := m
	detail.screen = "accounts-detail"
	if !strings.Contains(detail.View().Content, "between replies") {
		t.Fatalf("account entry lacks switching guidance: %s", m.View().Content)
	}
	m.screen = "accounts-busy"
	next, _ = m.Update(appAccountDone{result: "Selected account confirmed in 2 running Harbor session(s)."})
	m = next.(harborModel)
	if m.screen != "accounts-result" || !strings.Contains(m.View().Content, "2 running Harbor") {
		t.Fatalf("account result is not visible: %s", m.View().Content)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if next.(harborModel).screen != "accounts" {
		t.Fatal("escape did not return to the account menu")
	}
}

func TestAccountsKeepQuotaThroughInspectAndUsage(t *testing.T) {
	f := &walkthroughService{fakeApplicationService: &fakeApplicationService{}}
	m := newHarborModel(f)
	binding := profileBinding{ProfileID: "A", EnvironmentID: "original"}
	m.activeProfile, m.accountProfile = &binding, &binding
	cached := walkthroughAccounts(binding)
	cached.Accounts[0].Usage = walkthroughUsage(32, 13)
	m.cacheAccountSnapshot(cached)
	next, inspect := m.Update(uiKey("a"))
	m = next.(harborModel)
	if inspect == nil {
		t.Fatal("entering Accounts did not start inspection")
	}
	for _, stage := range []string{"reentry", "after roster"} {
		if !strings.Contains(ansi.Strip(m.View().Content), "68%") {
			t.Fatalf("%s lost quota: %s", stage, m.View().Content)
		}
		if stage == "reentry" {
			result, usage := m.Update(m.inspectAccounts(binding, false)())
			if usage == nil {
				t.Fatal("missing background usage refresh")
			}
			m = result.(harborModel)
		}
	}
	result := walkthroughAccounts(binding)
	result.Accounts[0].Usage = walkthroughUsage(50, 24)
	next, _ = m.Update(appAccountRead{generation: m.accountGeneration,
		request: codexAccountRequest{Profile: binding, Action: "usage"}, result: result})
	m = next.(harborModel)
	if !strings.Contains(ansi.Strip(m.View().Content), "50%") {
		t.Fatal("completed refresh did not replace the old quota")
	}
	other := binding
	other.EnvironmentID = "replacement"
	m.accountProfile = &other
	m.beginAccountInspect()
	if m.accountSnapshot != nil {
		t.Fatal("usage leaked across environments")
	}
}

func TestAccountsKeeps401WhileRefreshingSavedQuota(t *testing.T) {
	m := newHarborModel(&walkthroughService{fakeApplicationService: &fakeApplicationService{}})
	binding := profileBinding{ProfileID: "A", EnvironmentID: "original"}
	m.activeProfile, m.accountProfile, m.screen = &binding, &binding, "accounts"
	prior := walkthroughAccounts(binding)
	prior.Accounts[0].Usage = walkthroughUsage(32, 13)
	prior.Accounts[1].Usage = &savedAccountUsage{Refresh: savedUsageRefresh{Status: "http_error", HTTPStatus: 401}}
	m.accountRow, m.uiFocus = prior.Selected, accountRowPrefix+prior.Selected
	m.cacheAccountSnapshot(prior)

	next, _ := m.Update(uiKey("r"))
	m = next.(harborModel)
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "HTTP 401") || !strings.Contains(screen, "68%") {
		t.Fatalf("pending refresh hid the last results: %s", screen)
	}
	roster := walkthroughAccounts(binding)
	roster.Accounts[1].Usage = walkthroughUsage(4, 9)
	roster.Accounts[1].Usage.Source = "cache"
	next, _ = m.Update(appAccountStatus{generation: m.accountGeneration, profile: binding, result: roster, renewLogin: true})
	m = next.(harborModel)
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "HTTP 401") || strings.Contains(screen, "96%") {
		t.Fatalf("roster cache replaced the previous 401: %s", screen)
	}
	m.screen, m.accountRow = "accounts-detail", roster.Accounts[1].Key
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "HTTP 401") || strings.Contains(screen, "96%") {
		t.Fatalf("details lost the previous 401 while refreshing: %s", screen)
	}

	fresh := walkthroughAccounts(binding)
	fresh.Accounts[0].Usage = walkthroughUsage(32, 13)
	fresh.Accounts[1].Usage = walkthroughUsage(20, 10)
	next, _ = m.Update(appAccountRead{generation: m.accountGeneration,
		request: codexAccountRequest{Profile: binding, Action: "refresh-usage"}, result: fresh})
	m = next.(harborModel)
	if screen := ansi.Strip(m.View().Content); strings.Contains(screen, "HTTP 401") || !strings.Contains(screen, "80%") {
		t.Fatalf("successful quota lookup did not replace the previous 401: %s", screen)
	}
}

func TestAccounts401LoginHelpActions(t *testing.T) {
	for _, tc := range []struct {
		name, key, state, code, action, label, screen string
	}{
		{"inactive", "backup", "selected", "", "s", "Use this login", "accounts-busy"},
		{"active token expired", "primary", "selected", "token_expired", "r", "Retry renewal", "accounts"},
		{"active locally expired", "primary", "expired", "", "r", "Retry renewal", "accounts"},
		{"inactive revoked", "backup", "selected", "token_revoked", "n", "Sign in again", "accounts-busy"},
		{"active rejected", "primary", "selected", "", "n", "Sign in again", "accounts-busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newHarborModel(&walkthroughService{fakeApplicationService: &fakeApplicationService{}})
			binding := profileBinding{ProfileID: "A", Client: "codex"}
			m.screen, m.activeProfile, m.accountProfile = "accounts", &binding, &binding
			m.accountRow, m.uiFocus = tc.key, accountRowPrefix+tc.key
			snapshot := walkthroughAccounts(binding)
			snapshot.State = tc.state
			for i := range snapshot.Accounts {
				if snapshot.Accounts[i].Key == tc.key {
					snapshot.Accounts[i].Usage = &savedAccountUsage{
						Refresh: savedUsageRefresh{Status: "http_error", HTTPStatus: 401, ErrorCode: tc.code},
					}
				}
			}
			m.cacheAccountSnapshot(snapshot)
			if !strings.Contains(ansi.Strip(m.View().Content), "Login help") {
				t.Fatal("401 row did not offer login help")
			}
			next, cmd := m.Update(uiKey("enter"))
			m = next.(harborModel)
			if cmd != nil || m.screen != "accounts-detail" || !strings.Contains(ansi.Strip(m.View().Content), tc.label) {
				t.Fatalf("opening details should offer %s without starting an operation: %s", tc.label, m.View().Content)
			}
			next, cmd = m.Update(uiKey(tc.action))
			m = next.(harborModel)
			if cmd == nil || m.screen != tc.screen || m.accountRow != tc.key {
				t.Fatalf("action %s did not run from details for %s: %s", tc.action, tc.key, m.View().Content)
			}
		})
	}
}

func TestAccountsRefreshSpinnerStopsAndShowsTimeout(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	t.Setenv("NO_COLOR", "")
	os.Unsetenv("NO_COLOR")
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = oldProfile })
	m := newHarborModel(&walkthroughService{fakeApplicationService: &fakeApplicationService{}})
	binding := profileBinding{ProfileID: "A", Client: "codex", EnvironmentID: "original"}
	m.activeProfile, m.accountProfile, m.screen = &binding, &binding, "accounts"
	prior := walkthroughAccounts(binding)
	prior.Accounts[0].Usage = walkthroughUsage(32, 13)
	prior.Accounts[0].Usage.CheckedAt = time.Date(2026, 11, 25, 13, 26, 0, 0, time.Local)
	m.cacheAccountSnapshot(prior)

	next, _ := m.Update(uiKey("r"))
	m = next.(harborModel)
	id := m.accountSpinner.model.ID()
	if id == 0 || m.codexAccountBandMeta(m.width) != "Refreshing all quotas…" {
		t.Fatal("refresh did not show a text status before animation")
	}
	next, tick := m.Update(uiSpinnerTick{ID: id})
	m = next.(harborModel)
	if tick == nil || m.codexAccountBandMeta(m.width) == "Refreshing all quotas…" {
		t.Fatal("the shared spinner did not start ticking")
	}
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "68%") || !strings.Contains(screen, "Checking…") {
		t.Fatalf("expected prior quota and a checking row, got %s", screen)
	}

	next, _ = m.Update(appAccountRead{generation: m.accountGeneration,
		request: codexAccountRequest{Profile: binding, Action: "refresh-usage"}, err: context.DeadlineExceeded})
	m = next.(harborModel)
	next, tick = m.Update(uiSpinnerTick{ID: id})
	m = next.(harborModel)
	if tick != nil || m.accountSpinner.model.ID() != 0 || m.codexAccountBandMeta(m.width) != "Quota refresh timed out" {
		t.Fatal("a finished lookup kept spinning or failed to show its timeout")
	}
	m.screen, m.accountRow = "accounts-detail", prior.Selected
	if details := ansi.Strip(m.View().Content); !strings.Contains(details, "Last checked") || !strings.Contains(details, "Quota refresh timed out.") {
		t.Fatalf("details lost the last successful check or timeout: %s", details)
	}

	m.screen = "accounts"
	next, _ = m.Update(uiKey("r"))
	m = next.(harborModel)
	result := walkthroughAccounts(binding)
	result.Accounts[0].Usage = walkthroughUsage(20, 10)
	result.Accounts[1].Usage = &savedAccountUsage{Refresh: savedUsageRefresh{Status: "error", ErrorCode: "TimedOut"}}
	next, _ = m.Update(appAccountRead{generation: m.accountGeneration,
		request: codexAccountRequest{Profile: binding, Action: "refresh-usage"}, result: result})
	m = next.(harborModel)
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "Timed out") || !strings.Contains(screen, "80%") ||
		strings.Contains(screen, "Refreshing all quotas") {
		t.Fatalf("expected a timed-out account beside the successful quota: %s", screen)
	}
}

func TestAccountsUseRereadRosterAfterFailedAction(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	binding := profileBinding{ProfileID: "A"}
	m.screen, m.accountProfile = "accounts-busy", &binding
	m.cacheAccountSnapshot(walkthroughAccounts(binding))
	reread := walkthroughAccounts(binding)
	reread.State, reread.Selected = "unconfirmed", ""
	next, _ := m.Update(appAccountDone{profile: &binding, snapshot: &reread, err: errors.New("login could not be verified")})
	m = next.(harborModel)
	if m.currentAccount("primary") || m.accountSnapshot.State != "unconfirmed" || len(m.accountSnapshot.Accounts) != 2 {
		t.Fatal("failed verification retained the old current login or lost the reread roster")
	}
}

func TestAccountsOffersNoLoginAlongsideSavedAccounts(t *testing.T) {
	for _, width := range []int{54, 74, 94, 154} {
		m := newHarborModel(&walkthroughService{fakeApplicationService: &fakeApplicationService{}})
		binding := profileBinding{ProfileID: "A"}
		m.screen, m.accountProfile, m.width = "accounts", &binding, width
		snapshot := walkthroughAccounts(binding)
		snapshot.Accounts[0].Usage = walkthroughUsage(18, 32)
		m.cacheAccountSnapshot(snapshot)
		m.reconcileAccountRow()
		noLoginRow := func(model harborModel) string {
			for _, line := range model.accountContent().Lines {
				if strings.Contains(line, "Not signed in") {
					return ansi.Strip(line)
				}
			}
			t.Fatalf("no login choice missing at width %d", width)
			return ""
		}
		if strings.Contains(noLoginRow(m), "✓") {
			t.Fatal("signed-in Profile marked signed out")
		}
		next, _ := m.Update(uiKey("up"))
		m = next.(harborModel)
		if !strings.HasPrefix(noLoginRow(m), "> Not signed in") {
			t.Fatal("no login choice cannot be focused")
		}
		next, cmd := m.Update(uiKey("enter"))
		m = next.(harborModel)
		if cmd != nil || m.screen != "accounts-signout-confirm" || !strings.Contains(m.View().Content, "Saved logins stay available") {
			t.Fatal("activating sign-out skipped its review")
		}
		next, cmd = m.Update(uiKey("esc"))
		m = next.(harborModel)
		if cmd != nil || m.screen != "accounts" || !m.currentAccount("primary") || !strings.HasPrefix(noLoginRow(m), "> Not signed in") {
			t.Fatal("cancelling sign-out changed the login or lost the cursor")
		}
		next, _ = m.Update(uiKey("s"))
		next, cmd = next.(harborModel).Update(uiKey("y"))
		m = next.(harborModel)
		if cmd == nil || m.screen != "accounts-busy" {
			t.Fatal("confirming sign-out did not start the operation")
		}
		signedOut := walkthroughAccounts(binding)
		signedOut.State, signedOut.Selected = "signed-out", ""
		next, _ = m.Update(appAccountDone{profile: &binding, snapshot: &signedOut})
		next, _ = next.(harborModel).Update(uiKey("esc"))
		m = next.(harborModel)
		if !strings.Contains(noLoginRow(m), " ✓") || !strings.Contains(ansi.Strip(m.View().Content), "82%") || len(m.accountSnapshot.Accounts) != 2 {
			t.Fatal("confirmed sign-out lost the current marker, saved logins, or quota")
		}
	}
}

func TestAccountsRetainsSignedOutLoginInRoster(t *testing.T) {
	m, _ := formFixture()
	binding := profileBinding{ProfileID: "signed-out"}
	m.accountProfile = &binding
	snapshot := walkthroughAccounts(binding)
	m.cacheAccountSnapshot(snapshot)
	m.accountRow = snapshot.Selected
	m.screen = "accounts-busy"
	operation := &accountExec{action: "signed-out", selected: snapshot.Selected}
	signedOut := snapshot
	signedOut.State, signedOut.Selected = "signed-out", ""
	next, _ := m.Update(appAccountDone{profile: &binding, snapshot: &signedOut, operation: operation})
	m = next.(harborModel)
	if m.accountSnapshot == nil || m.currentAccount(snapshot.Accounts[0].Key) {
		t.Fatal("signed-out login remains selected")
	}
	if len(m.accountSnapshot.Accounts) != 2 {
		t.Fatalf("confirmed sign-out removed a saved login: %+v", m.accountSnapshot.Accounts)
	}
}

func TestAccountClickMovesCursorBeforeOpening(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "accounts"
	binding := profileBinding{ProfileID: "A"}
	m.accountProfile = &binding
	snapshot := walkthroughAccounts(binding)
	m.cacheAccountSnapshot(snapshot)
	m.reconcileAccountRow()
	page, _ := m.accountsPage()
	for _, row := range page.Hits {
		if row.ID != accountRowPrefix+"backup" {
			continue
		}
		m = mouseAt(m, row.X, row.Y)
		if m.screen != "accounts" || m.accountRow != "backup" {
			t.Fatal("first click did more than move the cursor")
		}
		m = mouseAt(m, row.X+1, row.Y)
		if m.screen != "accounts-detail" || m.accountRow != "backup" {
			t.Fatal("second click did not open details")
		}
		return
	}
	t.Fatal("missing account row")
}

func TestAccountsPaintsCodexAuthSnapshotsBeforeAPIRefresh(t *testing.T) {
	for _, tc := range []struct {
		name, source, status, want string
		warm                       bool
	}{
		{"cold registry cache", "cache", "not_requested", "68%", false},
		{"cold local snapshot", "local", "ok", "68%", false},
		{"cold with no snapshot", "none", "no_data", "Checking…", false},
		{"warm keeps displayed API quota", "local", "ok", "81%", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := profileBinding{ProfileID: "A", Client: "codex", EnvironmentID: "A-home"}
			f := &walkthroughService{fakeApplicationService: &fakeApplicationService{}}
			m := newHarborModel(f)
			m.activeProfile, m.accountProfile, m.width = &binding, &binding, 120
			status := walkthroughAccounts(binding)
			status.Accounts = status.Accounts[:1]
			if tc.warm {
				previous := status
				previous.Accounts = append([]savedCodexAccount(nil), status.Accounts...)
				previous.Accounts[0].Usage = walkthroughUsage(19, 21)
				m.cacheAccountSnapshot(previous)
			}
			status.Accounts[0].Usage = &savedAccountUsage{Source: tc.source}
			if tc.source != "none" {
				status.Accounts[0].Usage = walkthroughUsage(32, 13)
				status.Accounts[0].Usage.Source = tc.source
			}
			status.Accounts[0].Usage.Refresh.Status = tc.status
			next, _ := m.Update(uiKey("a"))
			m = next.(harborModel)
			next, usage := m.Update(appAccountStatus{generation: m.accountGeneration, profile: binding, result: status})
			m = next.(harborModel)
			if usage == nil || !m.accountUsagePending {
				t.Fatal("API refresh was not started")
			}
			for _, line := range strings.Split(ansi.Strip(m.View().Content), "\n") {
				if strings.Contains(line, "work@example.test") {
					if !strings.Contains(line, tc.want) || strings.Contains(line, "N/A") {
						t.Fatalf("pending quota: %q, want %q", line, tc.want)
					}
					return
				}
			}
			t.Fatal("missing saved account row")
		})
	}
}

func TestAccountsProgressBarsNoColorASCIIRailGapAndScrollClamp(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")

	// 1. accountQuotaMeter NO_COLOR=1 uses '▆'+'─' and AGENT_HARBOR_ASCII=1 uses '#'+'-'.
	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	meterNoColor := accountQuotaMeter(50, 8, "ok", fg)
	if strings.Contains(meterNoColor, "\x1b[") || !strings.Contains(meterNoColor, "▆") || !strings.Contains(meterNoColor, "─") {
		t.Fatalf("NO_COLOR meter must distinguish fill/track with ▆ and ─: %q", meterNoColor)
	}
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	meterASCII := accountQuotaMeter(50, 8, "ok", fg)
	if strings.Contains(meterASCII, "\x1b[") || !strings.Contains(meterASCII, "#") || !strings.Contains(meterASCII, "-") {
		t.Fatalf("ASCII meter must use # and -: %q", meterASCII)
	}
	_ = os.Unsetenv("AGENT_HARBOR_ASCII")

	// 2. Codex detail view renders uiProgressBar for 5h/7d windows when height > 0 && valueWidth >= 36.
	m := newHarborModel(&fakeApplicationService{})
	binding := profileBinding{ProfileID: "A"}
	m.screen, m.accountProfile, m.accountRow = "accounts-detail", &binding, "primary"
	m.width, m.height = 100, 26
	snap := walkthroughAccounts(binding)
	snap.Accounts[0].Usage = walkthroughUsage(25, 65)
	m.cacheAccountSnapshot(snap)

	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	detailNoColor := m.View().Content
	if !strings.Contains(detailNoColor, "▆") || !strings.Contains(detailNoColor, "─") || !strings.Contains(detailNoColor, "75%") || !strings.Contains(detailNoColor, "35%") {
		t.Fatalf("Codex detail missing NO_COLOR progress bar (▆/─ + pct):\n%s", detailNoColor)
	}

	t.Setenv("AGENT_HARBOR_ASCII", "1")
	detailASCII := m.View().Content
	if strings.Contains(detailASCII, "\x1b[") || !strings.Contains(detailASCII, "#") || !strings.Contains(detailASCII, "-") || !strings.Contains(detailASCII, "75%") {
		t.Fatalf("Codex detail missing ASCII progress bar (#/- + pct):\n%s", detailASCII)
	}
	_ = os.Unsetenv("AGENT_HARBOR_ASCII")

	// 3. AGY detail view renders uiProgressBar when quotaValWidth >= 38.
	frac := 0.60
	m.screen = "accounts-agy-detail"
	m.agyAccount = &agyAccountSnapshot{
		Observed:  true,
		Email:     "agy@example.test",
		PlanTier:  "Pro",
		UpdatedAt: time.Now().Add(-1 * time.Minute),
		Quota: map[string]agyQuotaBucket{
			"gemini-5h": {RemainingFraction: &frac},
		},
	}
	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	agyDetailNoColor := m.View().Content
	if !strings.Contains(agyDetailNoColor, "▆") || !strings.Contains(agyDetailNoColor, "─") || !strings.Contains(agyDetailNoColor, "60%") {
		t.Fatalf("AGY detail missing NO_COLOR progress bar (▆/─ + 60%%):\n%s", agyDetailNoColor)
	}
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	agyDetailASCII := m.View().Content
	if !strings.Contains(agyDetailASCII, "#") || !strings.Contains(agyDetailASCII, "-") || !strings.Contains(agyDetailASCII, "60%") {
		t.Fatalf("AGY detail missing ASCII progress bar (#/- + 60%%):\n%s", agyDetailASCII)
	}
	_ = os.Unsetenv("AGENT_HARBOR_ASCII")

	// 4. < 90 col scrollRail 1-cell breathing gap & clampScroll past bottom.
	m.screen = "accounts-result"
	m.width, m.height = 57, 14
	m.accountResult = strings.Repeat("Long line of synthetic account verification output that wraps neatly.\n", 15)
	page, ok := m.accountsPage()
	if !ok || page.MaxScroll <= 0 {
		t.Fatalf("expected overflowing accounts-result at 57x14, ok=%v maxScroll=%d", ok, page.MaxScroll)
	}
	for y := page.PinnedTop; y < len(page.Lines)-2; y++ {
		plain := ansi.Strip(page.Lines[y])
		runes := []rune(plain)
		if len(runes) >= 2 && (runes[len(runes)-1] == '█' || runes[len(runes)-1] == '│') {
			if runes[len(runes)-2] != ' ' {
				t.Fatalf("narrow accounts row %d touched scrollRail without 1-cell gap: %q", y, plain)
			}
		}
	}
	// Repeatedly scrolling past the bottom must clamp at page.MaxScroll (no phantom offset).
	for i := 0; i < 40; i++ {
		next, _, _ := m.accountsPageInput(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
		m = next.(harborModel)
	}
	if m.scroll != page.MaxScroll {
		t.Fatalf("wheel down past bottom accumulated phantom scroll: got %d want %d", m.scroll, page.MaxScroll)
	}
	for i := 0; i < 40; i++ {
		next, _, _ := m.accountsPageInput(uiKey("pgdown"))
		m = next.(harborModel)
	}
	if m.scroll != page.MaxScroll {
		t.Fatalf("pgdown past bottom accumulated phantom scroll: got %d want %d", m.scroll, page.MaxScroll)
	}
	next, _, _ := m.accountsPageInput(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(harborModel)
	if m.scroll != page.MaxScroll-1 {
		t.Fatalf("single wheel up from clamped bottom should move immediately to %d, got %d", page.MaxScroll-1, m.scroll)
	}

	// 5. 80-col overflowing Codex roster with full weekly reset timestamp keeps a 1-cell breathing gap before scrollRail.
	m.screen = "accounts"
	m.scroll = 0
	m.width, m.height = 80, 14
	var many []savedCodexAccount
	for i := 0; i < 8; i++ {
		many = append(many, savedCodexAccount{
			Key:   fmt.Sprintf("acct-%d", i),
			Email: fmt.Sprintf("user%d@example.test", i),
			Plan:  "plus",
			Usage: walkthroughUsage(25, 59.5),
		})
	}
	m.accountSnapshot = &profileAccountResult{
		ProfileName: "Default",
		State:       "selected",
		Selected:    "acct-0",
		Accounts:    many,
	}
	m.accountRow = "acct-0"
	m.uiFocus = accountRowPrefix + "acct-0"
	roster80, ok := m.accountsPage()
	if !ok || roster80.MaxScroll <= 0 {
		t.Fatalf("expected overflowing 80x14 accounts roster, ok=%v maxScroll=%d", ok, roster80.MaxScroll)
	}
	for y := roster80.PinnedTop; y < len(roster80.Lines)-2; y++ {
		plain := ansi.Strip(roster80.Lines[y])
		runes := []rune(plain)
		if len(runes) >= 2 && (runes[len(runes)-1] == '█' || runes[len(runes)-1] == '│') {
			if runes[len(runes)-2] != ' ' {
				t.Fatalf("80-col accounts roster row %d touched scrollRail without 1-cell gap: %q", y, plain)
			}
		}
	}

	// 6. Fractional used_percent (59.5% used -> 40.5% remaining -> 41%) rounds identically in overview and detail.
	overviewPlain := ansi.Strip(roster80.view())
	if !strings.Contains(overviewPlain, "41%") {
		t.Fatalf("expected overview table to round 59.5%% used to 41%% remaining:\n%s", overviewPlain)
	}
	m.screen = "accounts-detail"
	m.width, m.height = 100, 30
	detailPlain := ansi.Strip(m.View().Content)
	if !strings.Contains(detailPlain, "41%") || strings.Contains(detailPlain, "40%") {
		t.Fatalf("expected detail progress bar to match overview 41%% remaining (not 40%%):\n%s", detailPlain)
	}
}
