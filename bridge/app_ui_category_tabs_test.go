package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestConnectionsSectionKeysRespectFocusAndIdempotence(t *testing.T) {
	m := newRemoteTestModel(&fakeRemoteAppService{fakeApplicationService: &fakeApplicationService{}})
	press := func(key tea.KeyPressMsg, screen string) tea.Cmd {
		t.Helper()
		next, cmd := m.Update(key)
		m = next.(harborModel)
		if m.screen != screen {
			t.Fatalf("after %s: %s; want %s", key.String(), m.screen, screen)
		}
		return cmd
	}
	tab := tea.KeyPressMsg{Code: tea.KeyTab}
	backTab := tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	press(uiKey("m"), "magpie")
	press(uiKey("/"), "magpie")
	for _, ch := range "1m2" {
		press(tea.KeyPressMsg{Code: ch, Text: string(ch)}, "magpie")
	}
	if m.instanceFilter != "1m2" {
		t.Fatalf("gateway filter = %q", m.instanceFilter)
	}
	press(tab, "magpie") // text input owns Tab; it must not navigate
	press(uiKey("enter"), "magpie")
	press(tab, "remote-list")
	gen := m.remote.listGen
	press(uiKey("2"), "remote-list")
	if m.remote.listGen != gen {
		t.Fatal("reselect reloaded remote data")
	}
	press(uiKey("m"), "remote-list")
	press(uiKey("/"), "remote-list")
	for _, ch := range "21m" {
		press(tea.KeyPressMsg{Code: ch, Text: string(ch)}, "remote-list")
	}
	if m.remote.filter != "21m" {
		t.Fatalf("remote filter = %q", m.remote.filter)
	}
	press(backTab, "remote-list")
	press(uiKey("enter"), "remote-list")
	press(backTab, "magpie")
	if m.instanceFilter != "1m2" || m.searchFocus != "" {
		t.Fatalf("lost gateway filter/focus: %q / %q", m.instanceFilter, m.searchFocus)
	}
	press(uiKey("2"), "remote-list")
	if m.remote.filter != "21m" || m.remote.searching {
		t.Fatal("lost remote filter/focus")
	}
	press(uiKey("1"), "magpie")
	press(uiKey("b"), "magpie-bind")
	prev := m.input.Value()
	press(tea.KeyPressMsg{Code: '2', Text: "2"}, "magpie-bind")
	if m.input.Value() != prev+"2" {
		t.Fatal("section key leaked out of bind input")
	}
}

// In Harbor even an empty NO_COLOR disables paint. Register cleanup with
// Setenv before unsetting it so an ambient value (including "") is restored.
func setNavigationTestColor(t *testing.T, enabled bool) {
	t.Helper()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	if enabled {
		if err := os.Unsetenv("NO_COLOR"); err != nil {
			t.Fatal(err)
		}
	}
	old := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = old })
	if colorOff() == enabled {
		t.Fatalf("terminal color setup: enabled=%t, colorOff=%t", enabled, colorOff())
	}
}

func TestCategoryTabsLabelGeometryHoverAndUnownedGutter(t *testing.T) {
	setNavigationTestColor(t, true)
	p := newUIPage(100, 8)
	p.connectionsSubBar("magpie", "conn-sub:remote")
	line := p.Lines[0]
	want := paint(fg("brand").Bold(true), "[1 Magpie gateways]") + "  " + paint(fg("text").Underline(true), "2 Remote machines")
	if line == ansi.Strip(line) || !strings.HasPrefix(line, want) {
		t.Fatalf("secondary label decoration or gutter mismatch: %q", line)
	}
	if len(p.Hits) != 2 {
		t.Fatalf("secondary hits = %v", p.Hits)
	}
	first, second := p.Hits[0], p.Hits[1]
	if first.W != ansi.StringWidth("[1 Magpie gateways]") || second.W != ansi.StringWidth("2 Remote machines") || second.X-first.X-first.W != 2 {
		t.Fatalf("category geometry: %+v", p.Hits)
	}
	for x := first.X + first.W; x < second.X; x++ {
		if p.target(x, 0) != "" {
			t.Fatal("gutter stole a click", x)
		}
	}
	if p.target(second.X, 0) != second.ID || p.target(second.X+second.W-1, 0) != second.ID || p.target(second.X+second.W, 0) != "" {
		t.Fatal("secondary hit off by one")
	}
	// Measure physical cells, not bytes or Unicode code points.
	p = newUIPage(40, 8)
	p.categoryTabs([]uiCategoryTab{{id: "one", label: "1 界", active: true}, {id: "two", label: "2 e\u0301"}}, "  ", "")
	if p.Hits[1].X != 1+ansi.StringWidth("[1 界]")+2 || p.Hits[1].W != 3 {
		t.Fatal(p.Hits)
	}
}

func TestPrimaryTabSpacingAllWidths(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		setNavigationTestColor(t, enabled)
		for w := 30; w <= 140; w++ {
			for _, cur := range mainTabs {
				p := newUIPage(w, 12)
				p.tabs(cur.ID, "accounts", "")
				if len(p.Hits) != 5 {
					t.Fatalf("w=%d hits=%v", w, p.Hits)
				}
				for i, h := range p.Hits {
					if h.ID != "nav:"+mainTabs[i].ID || h.X+h.W > w || h.W < 2 || p.target(h.X, h.Y) != h.ID || p.target(h.X+h.W-1, h.Y) != h.ID {
						t.Fatalf("w=%d %+v", w, h)
					}
					if i > 0 && p.Hits[i-1].Y == h.Y {
						edge := p.Hits[i-1].X + p.Hits[i-1].W
						g := h.X - edge
						if g < 1 || g > 2 || p.target(edge, h.Y) != "" {
							t.Fatalf("w=%d gutter=%d", w, g)
						}
						if w >= 90 && g != 2 {
							t.Fatal("wide gutter", w, g)
						}
					}
				}
				for _, s := range p.Lines {
					if painted := s != ansi.Strip(s); painted != enabled {
						t.Fatalf("w=%d painted=%t, expected %t", w, painted, enabled)
					}
					if ansi.StringWidth(s) > w-2 {
						t.Fatal(fmt.Sprintf("w=%d overlong %q", w, s))
					}
				}
			}
		}
	}
}

func TestConnectionsMouseTabOwnership(t *testing.T) {
	m := newRemoteTestModel(&fakeRemoteAppService{fakeApplicationService: &fakeApplicationService{}})
	target := func(id string) uiRect {
		t.Helper()
		for _, hit := range m.renderedPage().Hits {
			if hit.ID == id {
				return hit
			}
		}
		t.Fatal("missing visible tab", id)
		return uiRect{}
	}
	mouse := func(x, y int, click bool) {
		point := tea.Mouse{X: x, Y: y}
		var event tea.Msg = tea.MouseMotionMsg(point)
		if click {
			point.Button = tea.MouseLeft
			event = tea.MouseClickMsg(point)
		}
		next, cmd := m.Update(event)
		m = drainCmd(next.(harborModel), cmd)
	}
	b := target("conn-sub:remote")
	mouse(b.X, b.Y, false)
	if m.uiHover != b.ID || m.screen != "magpie" {
		t.Fatalf("hover unexpectedly switched %s / %s", m.uiHover, m.screen)
	}
	mouse(b.X-1, b.Y, false)
	mouse(b.X-1, b.Y, true)
	if m.uiHover != "" || m.screen != "magpie" {
		t.Fatalf("gutter claimed %s / %s", m.uiHover, m.screen)
	}
	mouse(b.X+b.W-1, b.Y, true)
	if m.screen != "remote-list" {
		t.Fatal("clicking final label cell failed", m.screen)
	}
	a := target("conn-sub:magpie")
	mouse(a.X, a.Y, true)
	if m.screen != "magpie" {
		t.Fatal("first label cell failed", m.screen)
	}
}
