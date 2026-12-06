package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestControlRowSingleValueStepperKeepsArrowPositions(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	modes := []string{"Keep existing", "Sibling folders", "Overwrite"}
	centered := []string{"◀  Keep existing  ▶", "◀ Sibling folders ▶", "◀    Overwrite    ▶"}
	var prevX, nextX int
	for i, mode := range modes {
		p := newUIPage(60, 10)
		p.controlRow(uiControlRow{
			ID: "mode", Label: "Mode", Value: mode, Segments: modes, SegmentIdx: i,
			Cursor: true, ActivePane: true, Stepper: true,
		})
		prev, hasPrev := findPageHit(p, "mode:prev")
		next, hasNext := findPageHit(p, "mode:next")
		if !hasPrev || !hasNext {
			t.Fatalf("%q is missing arrow hits: %+v", mode, p.Hits)
		}
		if i == 0 {
			prevX, nextX = prev.X, next.X
		}
		if prev.X != prevX || next.X != nextX {
			t.Errorf("%q arrow X coordinates = (%d, %d), want (%d, %d)", mode, prev.X, next.X, prevX, nextX)
		}
		slotX, slotW := prev.X+prev.W, len("Sibling folders")
		if next.X != slotX+slotW || p.target(slotX+slotW-1, next.Y) != "mode" {
			t.Errorf("%q does not retain a %d-cell value hit before the next arrow: %+v", mode, slotW, p.Hits)
		}
		line := ansi.Strip(p.Lines[0])
		if got := ansi.Cut(line, prev.X-1, next.X+next.W-1); got != centered[i] {
			t.Errorf("%q stepper = %q, want %q", mode, got, centered[i])
		}
	}
}

func TestSettingsSearchOwnsInputAndPreservesDraft(t *testing.T) {
	m := newSettingsModel()
	m.values.Harbor = "prefix+t"
	step := func(k tea.KeyPressMsg) { n, _ := m.Update(k); m = n.(settingsModel) }
	step(uiKey("/"))
	step(uiKey("Magpie"))
	if m.closed || !m.searching || len(m.filtered()) != 1 || m.filtered()[0] != 2 {
		t.Fatal(m)
	}
	step(uiKey("esc"))
	if m.query != "" || !m.searching || m.values.Harbor != "prefix+t" {
		t.Fatal("search lost draft")
	}
	step(uiKey("esc"))
	if m.searching || m.closed {
		t.Fatal("Esc did not leave only search")
	}
}

func TestSettingsSearchBracketedPaste(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, paste, want string
		herdr                     bool
	}{
		{name: "overview", prefix: "Mag", paste: "\x1b[31mpie\x1b[0m", want: "Magpie"},
		{name: "herdr shortcuts", prefix: "next", paste: "\tagent", want: "next agent", herdr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newSettingsModel()
			m.herdrOpen = tc.herdr
			step := func(msg tea.Msg) {
				next, _ := m.Update(msg)
				m = next.(settingsModel)
			}
			step(uiKey("/"))
			step(uiKey(tc.prefix))
			m.scroll = 1
			// Check the reset before Update clamps scroll for the filtered list.
			m, _ = m.update(tea.PasteMsg{Content: tc.paste})
			query, focused := m.query, m.searching
			if tc.herdr {
				query, focused = m.herdrQuery, m.herdrSearching
			}
			if query != tc.want || !focused || m.scroll != 0 {
				t.Fatalf("query=%q, searching=%v, scroll=%d", query, focused, m.scroll)
			}
		})
	}
}

func TestSettingsLayoutControlsRemainReachable(t *testing.T) {
	for _, sz := range [][2]int{{45, 12}, {48, 14}, {60, 20}, {100, 30}, {160, 45}} {
		m := newSettingsModel()
		m.width, m.height = sz[0], sz[1]
		p := m.layout()
		if len(strings.Split(p.view(), "\n")) != m.height {
			t.Fatal(sz)
		}
		for _, line := range strings.Split(p.view(), "\n") {
			if ansi.StringWidth(line) > m.width {
				t.Fatal("overflow", sz, line)
			}
		}
		for _, id := range []string{"control:0", "control:1", "control:2", "control:3", "control:4", "save", "back", "search"} {
			found := false
			for _, r := range p.Hits {
				if r.ID == id {
					found = true
					if r.Y+r.H > m.height {
						t.Fatal("clipped", sz, id)
					}
				}
			}
			if !found {
				t.Fatal("missing", sz, id)
			}
		}
	}
}

func TestSettingsNavigationProtectsUnsavedValues(t *testing.T) {
	m := newSettingsModel()
	m.values.Harbor = "prefix+t"
	next, cmd := m.navigate("sessions")
	m = next.(settingsModel)
	if cmd != nil || m.closed || m.nav != "" || !strings.Contains(m.notice, "Save") {
		t.Fatal("discarded unsaved settings")
	}
	m.saved = m.values
	next, cmd = m.navigate("sessions")
	m = next.(settingsModel)
	if cmd == nil || !m.closed || m.nav != "sessions" {
		t.Fatal("cannot navigate after save")
	}
}
