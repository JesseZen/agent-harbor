package main

import (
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

func hasLegacyFieldCursor(plain string) bool {
	for i, line := range strings.Split(plain, "\n") {
		if i == 0 {
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(line, " "), "› ") {
			return true
		}
	}
	return false
}

func assertScrollRailGapInView(t *testing.T, ctx string, width int, plain string) bool {
	t.Helper()
	lines := strings.Split(plain, "\n")
	sawRail := false
	for i := 1; i < len(lines)-2; i++ {
		ln := lines[i]
		if w := ansi.StringWidth(ln); w > width {
			t.Fatalf("%s row %d overflowed width %d > %d: %q", ctx, i, w, width, ln)
		}
		runes := []rune(ln)
		if len(runes) < 2 {
			continue
		}
		last := runes[len(runes)-1]
		if last == '█' || last == '│' || last == '#' || last == '|' {
			sawRail = true
			if width < 90 && width > 16 && runes[len(runes)-2] != ' ' {
				t.Fatalf("%s row %d touched narrow scroll rail without 1-cell gap: %q", ctx, i, ln)
			}
		}
	}
	return sawRail
}

func TestMagpieConnectionsManagedFooterAt41Columns(t *testing.T) {
	m := connectionFixture()
	m.width, m.height, m.instanceCursor = 41, 16, 0
	p, _ := m.connectionPage()
	y := m.height - 2
	line := ansi.Strip(strings.Split(p.view(), "\n")[y])
	for _, action := range []struct{ label, id string }{
		{"↵ Manage", "conn:enter"},
		{"v Codex WebSocket", "conn:v"},
	} {
		start := strings.Index(line, action.label)
		if start < 0 {
			t.Fatalf("missing %q in the first footer row: %q", action.label, line)
		}
		x := ansi.StringWidth(line[:start])
		if p.target(x, y) != action.id || p.target(x+ansi.StringWidth(action.label)-1, y) != action.id {
			t.Fatalf("%q has no matching clickable area at (%d, %d)", action.label, x, y)
		}
	}
}

func TestMagpieConnectionsSharedControlsNarrowRailNoColorAndASCII(t *testing.T) {
	prevProfile := lipgloss.Writer.Profile
	t.Cleanup(func() { lipgloss.Writer.Profile = prevProfile })

	makeOverflowModel := func(w, h int) harborModel {
		m := newHarborModel(&fakeApplicationService{})
		m.screen = "magpie"
		m.width, m.height = w, h
		m.reports = make([]instanceReport, 0, 10)
		for i := 0; i < 10; i++ {
			health := instanceVerified
			if i%3 == 1 {
				health = "offline"
			}
			m.reports = append(m.reports, instanceReport{
				magpieInstance: magpieInstance{
					ID:        fmt.Sprintf("gw-%02d", i),
					Kind:      "external",
					Name:      fmt.Sprintf("Gateway %02d", i),
					Address:   fmt.Sprintf("http://127.0.0.1:%d", 3500+i),
					ConfigDir: fmt.Sprintf("/fixture/magpie-%02d", i),
				},
				Health: health,
				Detail: "Identity verified against recorded gateway configuration.",
			})
		}
		m.instanceCursor = 2
		return m
	}

	modes := []struct {
		name    string
		noColor bool
		ascii   bool
	}{
		{name: "truecolor"},
		{name: "no_color", noColor: true},
		{name: "ascii", noColor: true, ascii: true},
	}
	sizes := [][2]int{{105, 33}, {100, 30}, {80, 24}, {60, 24}, {46, 15}, {41, 16}}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			if mode.noColor {
				t.Setenv("NO_COLOR", "1")
				lipgloss.Writer.Profile = colorprofile.ASCII
			} else {
				t.Setenv("NO_COLOR", "")
				_ = os.Unsetenv("NO_COLOR")
				lipgloss.Writer.Profile = colorprofile.TrueColor
			}
			if mode.ascii {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			} else {
				t.Setenv("AGENT_HARBOR_ASCII", "")
				_ = os.Unsetenv("AGENT_HARBOR_ASCII")
			}

			for _, sz := range sizes {
				for _, scr := range []string{"magpie", "magpie-confirm", "magpie-detail", "magpie-bind"} {
					m := makeOverflowModel(sz[0], sz[1])
					m.screen = scr
					m.action = "manage"
					m.instanceID = "gw-02"
					if scr == "magpie-bind" {
						m.input.SetValue("http://127.0.0.1:3425")
						m.input.Focus()
					}

					raw := m.View().Content
					if mode.noColor && strings.Contains(raw, "\x1b[") {
						t.Fatalf("%s %s %v emitted ANSI escapes under NO_COLOR", mode.name, scr, sz)
					}
					plain := ansi.Strip(raw)
					bodyPlain := strings.Join(strings.Split(plain, "\n")[min(3, len(strings.Split(plain, "\n"))):], "\n")
					if hasLegacyFieldCursor(plain) || strings.ContainsAny(bodyPlain, "🔌🧩🔎") {
						t.Fatalf("%s %s %v leaked legacy cursor or decorative field emoji:\n%s", mode.name, scr, sz, plain)
					}
					lines := strings.Split(plain, "\n")
					if len(lines) != sz[1] {
						t.Fatalf("%s %s %v line count %d != %d", mode.name, scr, sz, len(lines), sz[1])
					}
					sawRail := assertScrollRailGapInView(t, fmt.Sprintf("%s/%s/%v", mode.name, scr, sz), sz[0], plain)
					if scr == "magpie" && sz[1] <= 20 && !sawRail {
						t.Fatalf("%s %s %v expected active scroll rail when 10 gateways overflow:\n%s", mode.name, scr, sz, plain)
					}
					if scr == "magpie" && sz[1] >= 24 {
						if !strings.Contains(plain, "Magpie instances") {
							t.Fatalf("%s %s %v missing Magpie instances band:\n%s", mode.name, scr, sz, plain)
						}
					}
				}
			}
		})
	}

	t.Run("cursor_hover_and_scroll_clamping", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		_ = os.Unsetenv("NO_COLOR")
		lipgloss.Writer.Profile = colorprofile.TrueColor

		m := makeOverflowModel(80, 20)
		// Unhovered cursor uses brand (> ), never selBg (48;2;58;64;80).
		if strings.Contains(m.View().Content, "48;2;58;64;80") {
			t.Fatalf("keyboard cursor should not paint selBg without mouse hover")
		}
		m.rowHover = "instance:gw-01"
		if !strings.Contains(m.View().Content, "48;2;58;64;80") {
			t.Fatalf("hovered instance row missing selBg highlight")
		}

		// Verify PgDown/wheel on magpie-detail clamps at MaxScroll (no phantom offset).
		m.height = 12
		m.screen = "magpie-detail"
		m.scroll = 0
		for i := 0; i < 20; i++ {
			n, _, _ := m.connectionPageInput(tea.KeyPressMsg{Code: tea.KeyPgDown})
			m = n.(harborModel)
		}
		p, _ := m.connectionPage()
		if m.scroll != p.MaxScroll || p.MaxScroll == 0 {
			t.Fatalf("expected scroll clamped at MaxScroll=%d, got %d", p.MaxScroll, m.scroll)
		}
		n, _, _ := m.connectionPageInput(uiKey("k"))
		m = n.(harborModel)
		if m.scroll != p.MaxScroll-1 {
			t.Fatalf("single 'k' from bottom should step up immediately to %d, got %d", p.MaxScroll-1, m.scroll)
		}

		// Regression: confirming magpie-confirm clears conn:esc focus so subsequent Enter on magpie
		// opens Manage providers instead of triggering Esc back to Sessions.
		cm := newHarborModel(&fakeApplicationService{})
		cm.screen = "magpie"
		cm.reports = []instanceReport{{
			magpieInstance: magpieInstance{ID: "ext-1", Kind: "external", Name: "External", Address: "http://127.0.0.1:3555"},
			Health:         instanceVerified,
		}}
		next, _ := cm.Update(uiKey("s"))
		cm = next.(harborModel)
		if cm.screen != "magpie-confirm" || cm.uiFocus != "conn:esc" {
			t.Fatalf("expected magpie-confirm with conn:esc focus, got screen=%q focus=%q", cm.screen, cm.uiFocus)
		}
		cm.reviewOpenedAt = time.Time{}
		next, _ = cm.Update(uiKey("enter"))
		cm = next.(harborModel)
		if cm.uiFocus != "" {
			t.Fatalf("expected uiFocus cleared after magpie-confirm Enter, got %q", cm.uiFocus)
		}
		next, _ = cm.Update(appMagpieDone{})
		cm = next.(harborModel)
		next, _ = cm.Update(uiKey("enter"))
		cm = next.(harborModel)
		if cm.screen != "magpie-confirm" || cm.action != "manage" {
			t.Fatalf("expected Enter after completed gateway action to open manage confirmation, got screen=%q action=%q", cm.screen, cm.action)
		}
	})
}
