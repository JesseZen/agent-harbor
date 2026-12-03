package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func sessionsClick(t *testing.T, m harborModel, id string) harborModel {
	t.Helper()
	for _, r := range m.sessionsLayout().Hits {
		if r.ID == id {
			next, cmd := m.Update(tea.MouseMsg{X: r.X, Y: r.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			for cmd != nil {
				next, cmd = next.Update(cmd())
			}
			return next.(harborModel)
		}
	}
	t.Fatal("missing", id)
	return m
}
func TestSessionsUISelectAndExplicitAction(t *testing.T) {
	m := searchFixture()
	f := m.service.(*fakeApplicationService)
	f.Sessions = append([]sessionView(nil), m.sessions...)
	m = sessionsClick(t, m, "session:1")
	if m.searchSelectedID() != "1" || len(f.Calls) != 0 {
		t.Fatal("single click acted", f.Calls)
	}
	m = sessionsClick(t, m, "action:i")
	if m.screen != "detail" || m.searchSelectedID() != "1" {
		t.Fatal("details target changed")
	}
	m = appKey(m, "esc").(harborModel)
	m = sessionsClick(t, m, "more")
	m = sessionsClick(t, m, "action:e")
	if m.screen != "rename" || m.reviewed.ID != "1" {
		t.Fatal("rename target changed")
	}
}
func TestSessionsUIPracticalInnerSizes(t *testing.T) {
	for _, sz := range [][2]int{{44, 12}, {58, 21}, {104, 32}, {60, 20}, {100, 30}, {160, 45}} {
		m := searchFixture()
		m.width, m.height = sz[0], sz[1]
		p := m.sessionsLayout()
		for _, line := range strings.Split(p.view(), "\n") {
			if ansi.StringWidth(line) > m.width {
				t.Fatal(sz, "overflow")
			}
		}
		for _, id := range []string{"search", "action:n", "more", "action:i"} {
			found := false
			for _, r := range p.Hits {
				if r.ID == id {
					found = true
				}
			}
			if !found {
				t.Fatal(sz, "clipped", id)
			}
		}
	}
}
func TestSessionsUIRecoveryHeadingKeepsExactFrameWidth(t *testing.T) {
	m := searchFixture()
	m.width, m.height, m.screen = 105, 33, "detail"
	m.sessions[0].Status = "Not started"
	m.sessions[0].Runtime.Presence = "not_started"
	view := m.View()
	for _, line := range strings.Split(view, "\n") {
		if ansi.StringWidth(line) != m.width {
			t.Fatalf("detail row width %d, want %d: %q", ansi.StringWidth(line), m.width, line)
		}
	}
	if !strings.Contains(view, "RECOVERY") || strings.Contains(view, "🛟") || strings.Contains(view, "not_started") {
		t.Fatalf("details did not keep the plain Recovery heading and readable status:\n%s", view)
	}
}

func TestSessionsSearchButtonDoesNotTypeShortcut(t *testing.T) {
	m := searchFixture()
	f := m.service.(*fakeApplicationService)
	f.Sessions = append([]sessionView(nil), m.sessions...)
	m = keySearch(m, "/")
	m = keySearch(m, "Harbor")
	for _, hit := range m.sessionsLayout().Hits {
		if hit.ID == "action:i" {
			t.Fatal("global action shown while search owns input")
		}
	}
	m = keySearch(m, "enter")
	m = sessionsClick(t, m, "action:i")
	if m.screen != "detail" || m.filter != "Harbor" {
		t.Fatal(m.screen, m.filter)
	}
	m = appKey(m, "esc").(harborModel)
	m = sessionsClick(t, m, "nav:settings")
	if m.settings == nil {
		t.Fatal("settings navigation")
	}
}

func TestSessionsSearchShowsMovingCursor(t *testing.T) {
	oldProfile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(oldProfile) })
	t.Setenv("TERM", "xterm-256color")
	for _, width := range []int{60, 80, 160} {
		for _, mode := range []string{"color", "no-color", "ascii"} {
			t.Run(fmt.Sprintf("%d/%s", width, mode), func(t *testing.T) {
				t.Setenv("NO_COLOR", "")
				t.Setenv("AGENT_HARBOR_ASCII", "")
				switch mode {
				case "no-color":
					t.Setenv("NO_COLOR", "1")
				case "ascii":
					t.Setenv("AGENT_HARBOR_ASCII", "1")
				}
				m := searchFixture()
				m.width, m.height = width, 24
				m = keySearch(keySearch(m, "/"), "Harbor")

				cursorLine := func(m harborModel) string {
					for _, line := range m.sessionsLayout().Lines {
						line = strings.TrimSpace(ansi.Strip(line))
						if strings.HasPrefix(line, "> ") {
							return line
						}
					}
					return ""
				}
				before := cursorLine(m)
				m = keySearch(m, "down")
				after := cursorLine(m)
				if m.searchFocus != "sessions" || !m.input.Focused() || !strings.Contains(before, "Harbor API") || !strings.Contains(after, "Other project") {
					t.Fatalf("search focus=%q, cursor before=%q after=%q", m.searchFocus, before, after)
				}
			})
		}
	}
}

func makeOverflowSessionsFixture(n int) harborModel {
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "sessions"
	sessions := make([]sessionView, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("sess-%02d", i)
		sessions = append(sessions, sessionView{
			session: session{
				ID:               id,
				Name:             fmt.Sprintf("Overflow Session Number %02d With Long Title", i),
				CLI:              "codex",
				Mode:             "local",
				WorkingDirectory: "/fixtures/project",
				Started:          true,
			},
			Runtime: runtimeObservation{Presence: "observed", Activity: "idle"},
			Running: true,
		})
	}
	m.sessions = sessions
	return m
}

func TestSessionsScrollRailBreathingGapAndWheelClamp(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENT_HARBOR_ASCII", "0")

	// 1. Narrow (< 90 col) scrollRail 1-cell breathing gap between content/groupBand and right rail.
	narrow := makeOverflowSessionsFixture(20)
	narrow.width, narrow.height = 60, 18
	np := narrow.sessionsLayout()
	ng := narrow.sessionGeometry()
	railLines := 0
	for y := ng.top; y < ng.top+ng.body && y < len(np.Lines); y++ {
		plain := ansi.Strip(np.Lines[y])
		runes := []rune(plain)
		if len(runes) < 2 {
			continue
		}
		last := runes[len(runes)-1]
		if last == '█' || last == '│' {
			railLines++
			if runes[len(runes)-2] != ' ' {
				t.Fatalf("narrow row %d touched scrollRail without 1-cell breathing gap: %q", y, plain)
			}
		}
	}
	if railLines == 0 {
		t.Fatalf("expected narrow overflowing sessions to render scrollRail")
	}

	// 2. Split (>= 90 col) scrollRail 1-cell breathing gap on left pane.
	wide := makeOverflowSessionsFixture(25)
	wide.width, wide.height = 104, 20
	wp := wide.sessionsLayout()
	wg := wide.sessionGeometry()
	if !wg.split {
		t.Fatalf("expected split layout at 104x20, got %+v", wg)
	}
	splitRailLines := 0
	for y := wg.top; y < wg.top+wg.body && y < len(wp.Lines); y++ {
		plain := ansi.Strip(wp.Lines[y])
		leftSeg := ansi.Truncate(plain, wg.left, "")
		runes := []rune(leftSeg)
		if len(runes) < 2 {
			continue
		}
		last := runes[len(runes)-1]
		if last == '█' || last == '│' {
			splitRailLines++
			if runes[len(runes)-2] != ' ' {
				t.Fatalf("split row %d touched left scrollRail without 1-cell breathing gap: %q", y, leftSeg)
			}
		}
	}
	if splitRailLines == 0 {
		t.Fatalf("expected split overflowing sessions to render left scrollRail")
	}

	// 3. Wheel down past bottom and wheel up past top clamp cleanly with zero phantom offset.
	_, totalLines, _ := wide.sessionListPlan(wg)
	maxScroll := max(0, totalLines-wg.body)
	for i := 0; i < 60; i++ {
		next, _ := wide.Update(tea.MouseMsg{X: 5, Y: wg.top + 1, Button: tea.MouseButtonWheelDown})
		wide = next.(harborModel)
	}
	if wide.mouseListStart != maxScroll {
		t.Fatalf("wheel down past bottom accumulated phantom offset: got %d want %d", wide.mouseListStart, maxScroll)
	}
	for i := 0; i < 60; i++ {
		next, _ := wide.Update(tea.MouseMsg{X: 5, Y: wg.top + 1, Button: tea.MouseButtonWheelUp})
		wide = next.(harborModel)
	}
	if wide.mouseListStart != 0 {
		t.Fatalf("wheel up past top did not clamp to 0: got %d", wide.mouseListStart)
	}
}

func TestSessionsFoldClickASCIIAndHeaderControls(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "sessions"
	m.width, m.height = 104, 24
	m.sessions = []sessionView{
		{
			session: session{ID: "parent-1", Name: "Parent Task", CLI: "codex", Mode: "local", WorkingDirectory: "/fixtures/app", Started: true},
			Runtime: runtimeObservation{Presence: "observed", Activity: "idle"},
			Running: true,
		},
		{
			session: session{ID: "child-1", Name: "Child Worker", CLI: "codex", Mode: "local", WorkingDirectory: "/fixtures/app", ParentID: "parent-1", RootID: "parent-1", Role: "api", Started: true},
			Runtime: runtimeObservation{Presence: "observed", Activity: "working"},
			Running: true,
		},
	}

	// Prime hitCache via View() and click fold:parent-1 -> toggles fold without opening session!
	_ = m.View()
	p := m.sessionsLayout()
	var foldHit uiRect
	for _, h := range p.Hits {
		if h.ID == "fold:parent-1" {
			foldHit = h
			break
		}
	}
	if foldHit.W == 0 {
		t.Fatalf("missing fold:parent-1 hit rect in %+v", p.Hits)
	}
	next, _ := m.Update(tea.MouseMsg{X: foldHit.X, Y: foldHit.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = next.(harborModel)
	if m.screen != "sessions" || !m.nodeCollapsed["parent-1"] {
		t.Fatalf("fold click did not collapse parent-1 cleanly: screen=%q collapsed=%v", m.screen, m.nodeCollapsed)
	}
	if len(m.service.(*fakeApplicationService).Calls) != 0 {
		t.Fatalf("fold click unexpectedly invoked service calls: %+v", m.service.(*fakeApplicationService).Calls)
	}

	// NO_COLOR=1 + AGENT_HARBOR_ASCII=1 renders pure ASCII with zero ANSI escapes and zero overflow.
	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	asciiFrame := m.View()
	if strings.Contains(asciiFrame, "\x1b[") {
		t.Fatalf("NO_COLOR+ASCII frame contained ANSI escapes: %q", asciiFrame)
	}
	for _, ln := range strings.Split(asciiFrame, "\n") {
		if ansi.StringWidth(ln) > m.width {
			t.Fatalf("ASCII line overflow (%d > %d): %q", ansi.StringWidth(ln), m.width, ln)
		}
		for _, r := range ln {
			if r > 127 {
				t.Fatalf("ASCII frame contained non-ASCII rune %q in %q", r, ln)
			}
		}
	}
	_ = os.Unsetenv("AGENT_HARBOR_ASCII")

	// Header controls: sessions has win:close, sessions-more has win:back + win:close.
	rootPage := m.renderedPage()
	hasClose := false
	for _, h := range rootPage.Hits {
		if h.ID == winCloseID {
			hasClose = true
		}
	}
	if !hasClose {
		t.Fatalf("sessions root page missing %s header control", winCloseID)
	}
	m.screen = "sessions-more"
	morePage := m.renderedPage()
	hasBack, hasMoreClose := false, false
	var backHit uiRect
	for _, h := range morePage.Hits {
		if h.ID == winBackID {
			hasBack = true
			backHit = h
		}
		if h.ID == winCloseID {
			hasMoreClose = true
		}
	}
	if !hasBack || !hasMoreClose {
		t.Fatalf("sessions-more missing header controls: back=%v close=%v", hasBack, hasMoreClose)
	}
	next, _ = m.Update(tea.MouseMsg{X: backHit.X, Y: backHit.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if next.(harborModel).screen != "sessions" {
		t.Fatalf("clicking win:back on sessions-more did not return to sessions: got %q", next.(harborModel).screen)
	}
}
