package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestCodexRosterIdentityCoversVisibleCharacters(t *testing.T) {
	for _, tc := range []struct {
		account savedCodexAccount
		want    string
	}{
		{savedCodexAccount{Email: "longprivateaddress@example.test"}, "long@example.test"},
		{savedCodexAccount{Email: "abc@example.test"}, "abc@example.test"},
		{savedCodexAccount{Email: "a\u0301👩‍🔬界bcdef@例子.test"}, "a\u0301👩‍🔬界b@例子.test"},
		{savedCodexAccount{Alias: "API key"}, "API key"},
		{savedCodexAccount{Alias: "privatealias@example.test"}, "priv@example.test"},
	} {
		if got := codexRosterIdentity(tc.account); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestCodexRosterWorkspaceFits(t *testing.T) {
	id, ws := "demo@example.test", "研发工作室"
	for _, tc := range []struct {
		w    int
		want string
	}{
		{36, id + " · " + ws}, {25, id + " · 研发…"}, {19, id}, {17, id},
	} {
		if got := codexRosterLabel(id, ws, tc.w); got != tc.want || ansi.StringWidth(got) > tc.w {
			t.Errorf("width %d: got %q want %q", tc.w, got, tc.want)
		}
	}
	if got := codexRosterLabel(id, "", 70); got != id {
		t.Fatal(got)
	}
}

func TestCodexRosterUsesAccountKeyNotMaskedLabel(t *testing.T) {
	a := savedCodexAccount{Key: "id-a", Email: "abcdlongone@example.test", Workspace: "East Lab", Plan: "business"}
	b := savedCodexAccount{Key: "id-b", Email: "abcdlongtwo@example.test", Workspace: "East Lab", Plan: "business"}
	binding := profileBinding{ProfileID: "synthetic"}
	m := newHarborModel(&fakeApplicationService{})
	defer m.cancelRefresh()
	m.screen, m.width, m.height, m.accountProfile = "accounts", 156, 30, &binding
	m.accountSnapshot = &profileAccountResult{State: "selected", Selected: a.Key, Accounts: []savedCodexAccount{a, b}}
	p := m.accountContent()
	s := ansi.Strip(strings.Join(p.Lines, "\n"))
	if !strings.Contains(s, "Account ") || strings.Count(s, "abcd@example.test · East Lab") != 2 || strings.Contains(s, a.Email) || strings.Contains(s, b.Email) {
		t.Fatal(s)
	}
	for _, acct := range []savedCodexAccount{a, b} {
		hit, ok := findPageHit(p, accountRowPrefix+acct.Key)
		if !ok || p.target(hit.X, hit.Y) != accountRowPrefix+acct.Key {
			t.Fatal("bad hit", acct.Key)
		}
		m.screen, m.accountRow = "accounts-detail", acct.Key
		detail := ansi.Strip(strings.Join(m.accountContent().Lines, "\n"))
		if !strings.Contains(detail, acct.Email) || !strings.Contains(detail, acct.Workspace) {
			t.Fatal(detail)
		}
	}
}

func TestCodexRosterKeepsLongDomainAtNarrowWidths(t *testing.T) {
	account := savedCodexAccount{Key: "fixture", Email: "abcdnondisplay@" + strings.Repeat("research.", 12) + "example.test", Workspace: "Observatory"}
	m := newHarborModel(&fakeApplicationService{})
	defer m.cancelRefresh()
	m.accountSnapshot = &profileAccountResult{State: "selected", Selected: account.Key, Accounts: []savedCodexAccount{account}}
	m.uiFocus = accountRowPrefix + account.Key
	for w := 34; w <= 140; w++ {
		p := newUIPage(w, 22)
		m.appendCodexAccountTable(&p)
		r, ok := findPageHit(p, accountRowPrefix+account.Key)
		if !ok {
			t.Fatalf("width %d: no clickable account", w)
		}
		var text strings.Builder
		for _, s := range p.Lines[r.Y : r.Y+r.H] {
			plain := ansi.Strip(s)
			if ansi.StringWidth(plain) > w || strings.Contains(plain, "nondisplay") {
				t.Fatalf("width %d overflow/leak: %q", w, plain)
			}
			text.WriteString(strings.TrimSpace(plain))
		}
		if !strings.Contains(text.String(), codexRosterIdentity(account)) {
			t.Fatalf("width %d: split address lost: %q", w, text.String())
		}
	}
}

// Selection is the active login; keyboard focus is only a moving preview.
func TestCodexRosterExpandsOnlyCursor(t *testing.T) {
	binding := profileBinding{ProfileID: "synthetic"}
	m := newHarborModel(&fakeApplicationService{})
	defer m.cancelRefresh()
	m.screen, m.width, m.height, m.accountProfile = "accounts", 47, 25, &binding
	login, first, second := "selected", "focus-a", "focus-b"
	m.accountSnapshot = &profileAccountResult{State: "selected", Selected: login, Accounts: []savedCodexAccount{
		{Key: login, Email: "river.synthetic@example.test", Workspace: "Harbor Product Work", Plan: "plus", Active: true, Usage: walkthroughUsage(4, 12)},
		{Key: first, Email: "river.synthetic@example.test", Workspace: "Eastern Product Lab", Plan: "team", Usage: walkthroughUsage(7, 24)},
		{Key: second, Email: "river.synthetic@example.test", Workspace: "North Atlas Lab", Plan: "pro", Usage: walkthroughUsage(14, 37)},
	}}
	m.accountRow, m.uiFocus, m.rowHover = first, accountRowPrefix+first, accountRowPrefix+login

	check := func(w int, focused string) {
		t.Helper()
		m.width = w
		p := m.accountContent()
		marks := make(map[string]bool)
		for i, a := range m.accountSnapshot.Accounts {
			r, ok := findPageHit(p, accountRowPrefix+a.Key)
			if !ok {
				t.Fatalf("width %d, focus %q: missing hit target %s", w, focused, a.Key)
			}
			lines := p.Lines[r.Y : r.Y+r.H]
			plain := ansi.Strip(strings.Join(lines, "\n"))
			full := "rive@example.test · " + a.Workspace
			if strings.Contains(plain, a.Email) {
				t.Fatalf("width %d: complete email escaped details: %q", w, plain)
			}
			expanded := w < 100 && a.Key == focused
			if (r.H > 1) != expanded || strings.Contains(plain, full) != (expanded || w >= 100) {
				t.Fatalf("width %d, focus %q: %s has %d lines, want expanded=%t: %q", w, focused, a.Key, r.H, expanded, plain)
			}
			marks[a.Key] = strings.Contains(plain, chromeText("✓"))
			quota := []string{"96%", "93%", "86%"}[i]
			if last := ansi.Strip(lines[len(lines)-1]); !strings.Contains(last, a.Plan) || !strings.Contains(last, quota) {
				t.Fatalf("width %d: missing metrics for %s: %q", w, a.Key, plain)
			}
		}
		if m.accountSnapshot.Selected != login || !marks[login] || marks[first] || marks[second] {
			t.Fatalf("cursor changed selection: selected=%q marks=%v", m.accountSnapshot.Selected, marks)
		}
	}
	check(47, first)
	check(86, first)
	check(144, first)
	m.width = 47
	next, _ := m.Update(uiKey("down"))
	m = next.(harborModel)
	if m.uiFocus != accountRowPrefix+second || m.accountRow != second {
		t.Fatalf("did not move cursor: %q/%q", m.uiFocus, m.accountRow)
	}
	check(47, second)
	next, _ = m.Update(uiKey("down"))
	m = next.(harborModel)
	if m.uiFocus != agyAccountRowID {
		t.Fatalf("cursor did not leave Codex: %q", m.uiFocus)
	}
	check(47, "")
}
