package main

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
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

func TestUIPageInactivePaneDimmingSharedControls(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	_ = os.Unsetenv("NO_COLOR")

	mutedFG := terminalColorSequence(harborPalette["muted"], false)
	textFG := terminalColorSequence(harborPalette["text"], false)
	sectionFG := terminalColorSequence(harborPalette["section"], false)
	brandFG := terminalColorSequence(harborPalette["brand"], false)

	renderPane := func(inactive bool) uiPage {
		p := newUIPage(56, 20)
		p.Inactive = inactive
		p.columnHeader("AI CLI clients", !inactive)
		p.groupBand("Supported", "2")
		p.listRow("row:codex", selectorMark(true), "Codex", "Native + Magpie", uiRowStyle{cursor: !inactive, selected: true})
		p.listRow("row:claude", selectorMark(false), "Claude Code", "Native + Magpie", uiRowStyle{cursor: false, selected: false})
		p.list(uiListSpec{
			Items: []uiListItem{
				{ID: "m:1", Icon: selectorListIcon(true), Label: "gpt-6.2-sol", Value: "fast", GroupKey: "g1", GroupTitle: "Models", Row: uiRowStyle{selected: true}},
				{ID: "m:2", Icon: selectorListIcon(false), Label: "claude-opus", Value: "deep", GroupKey: "g1", GroupTitle: "Models", Row: uiRowStyle{}},
			},
			Height:     4,
			ShowGroups: true,
		})
		p.inlineChoiceBar(uiInlineChoiceBar{
			ID:          "effort",
			Label:       "Effort",
			Choices:     []string{"low", "medium", "high"},
			SelectedIdx: 2,
		})
		return p
	}

	active := renderPane(false)
	inactive := renderPane(true)

	// Header: active uses brand + ▸, inactive uses muted without ▸.
	if !strings.Contains(active.Lines[0], brandFG) || !strings.Contains(ansi.Strip(active.Lines[0]), "▸ AI CLI clients") {
		t.Fatalf("active header missing brand/▸: %q", active.Lines[0])
	}
	if !strings.Contains(inactive.Lines[0], mutedFG) || strings.Contains(inactive.Lines[0], sectionFG) || strings.Contains(ansi.Strip(inactive.Lines[0]), "▸") {
		t.Fatalf("inactive header should dim to muted without ▸: %q", inactive.Lines[0])
	}

	// Group band: active uses bright text, inactive dims to muted.
	if !strings.Contains(active.Lines[1], textFG) {
		t.Fatalf("active groupBand missing text color: %q", active.Lines[1])
	}
	if !strings.Contains(inactive.Lines[1], mutedFG) || strings.Contains(inactive.Lines[1], textFG) {
		t.Fatalf("inactive groupBand should dim to muted: %q", inactive.Lines[1])
	}

	// Selected anchor row: preserves soft section anchor when inactive, drops > cursor.
	if !strings.Contains(inactive.Lines[2], sectionFG) || strings.Contains(ansi.Strip(inactive.Lines[2]), "> ") {
		t.Fatalf("inactive selected row should keep section anchor and drop cursor: %q", inactive.Lines[2])
	}

	// Unselected row: active uses bright text, inactive dims to muted.
	if !strings.Contains(active.Lines[3], textFG) {
		t.Fatalf("active unselected row missing text color: %q", active.Lines[3])
	}
	if !strings.Contains(inactive.Lines[3], mutedFG) || strings.Contains(inactive.Lines[3], textFG) {
		t.Fatalf("inactive unselected row should dim to muted: %q", inactive.Lines[3])
	}

	// uiListSpec grouped band + unselected item dim when inactive, while selected anchor stays section.
	if !strings.Contains(inactive.Lines[4], mutedFG) || strings.Contains(inactive.Lines[4], textFG) {
		t.Fatalf("inactive uiListSpec groupBand should dim to muted: %q", inactive.Lines[4])
	}
	if !strings.Contains(inactive.Lines[5], sectionFG) {
		t.Fatalf("inactive uiListSpec selected item should preserve section anchor: %q", inactive.Lines[5])
	}
	if !strings.Contains(inactive.Lines[6], mutedFG) || strings.Contains(inactive.Lines[6], textFG) {
		t.Fatalf("inactive uiListSpec unselected item should dim to muted: %q", inactive.Lines[6])
	}

	// inlineChoiceBar: active highlights brand, inactive dims arrows/label and keeps section anchor.
	if !strings.Contains(active.Lines[7], brandFG) {
		t.Fatalf("active inlineChoiceBar missing brand highlight: %q", active.Lines[7])
	}
	if strings.Contains(inactive.Lines[7], brandFG) || !strings.Contains(inactive.Lines[7], sectionFG) {
		t.Fatalf("inactive inlineChoiceBar should drop brand highlight and anchor selected choice in section: %q", inactive.Lines[7])
	}

	// Pure read-only preview (Inactive=false, active=false) keeps readable section header.
	preview := newUIPage(40, 4)
	preview.columnHeader("Launch summary", false)
	if !strings.Contains(preview.Lines[0], sectionFG) {
		t.Fatalf("read-only preview header should retain section styling: %q", preview.Lines[0])
	}
}
