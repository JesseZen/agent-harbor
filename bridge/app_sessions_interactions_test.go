package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func archivedInteractionsFixture(t *testing.T) (harborModel, string) {
	t.Helper()
	m := sessionsHomeFixture(t, 130, 32)
	m.sessions[0].Archived, m.sessions[1].Archived = true, true
	m.sessions[0].Name, m.sessions[1].Name = "Old draft", "Milestone"
	m.archivedView = true
	m.focusSessionRowID(m.sessions[1].ID)
	m.syncHomeFocus()
	return m, m.sessions[1].ID
}

func rowText(m harborModel, title string) string {
	for _, line := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		if strings.Contains(line, title) {
			return line
		}
	}
	return ""
}

func TestSessionsHomeCaretRetainedWithoutGivingReadOnlyPaneFocus(t *testing.T) {
	m, want := archivedInteractionsFixture(t)
	m = homeTestKey(m, "3")
	if m.facets.pane != 1 || !m.sessionCursorAt(m.cursor) || !strings.Contains(rowText(m, "Milestone"), "> ") {
		t.Fatalf("static context stole cursor: pane=%d: %s", m.facets.pane, rowText(m, "Milestone"))
	}
	m = homeTestKey(m, "1")
	line := rowText(m, "Milestone")
	if m.facets.pane != 0 || m.sessionCursorAt(m.cursor) || !strings.Contains(line, "› ") {
		t.Fatalf("active facet focus lost low-key selection marker: %s", line)
	}
	m = finderUpdate(m, tea.WindowSizeMsg{Width: 57, Height: 24})
	if m.facets.pane != 1 || !strings.Contains(rowText(m, "Milestone"), "> ") || m.facets.focusID != want {
		t.Fatalf("shrink left focus without its target: %d %s", m.facets.pane, rowText(m, "Milestone"))
	}
	m = homeTestKey(m, "=")
	m.home.settings.saving = true
	prefs := m.home.prefs
	prefs.Search = false
	m = finderUpdate(m, sessionsHomePrefsSaved{prefs: prefs})
	if !strings.Contains(rowText(m, "Milestone"), "> ") || m.facets.focusID != want {
		t.Fatalf("saving layout changed selection: %s", rowText(m, "Milestone"))
	}
	m.selectionMissing = true
	m.invalidateHitCache()
	if line := rowText(m, "Milestone"); strings.Contains(line, "> ") || strings.Contains(line, "› ") {
		t.Fatalf("a genuine missing target must not paint a guessed selection: %s", line)
	}
}

func TestSessionsHomeFooterPulseDispatchesOImmediatelyAndOnlyPaints(t *testing.T) {
	m := sessionsHomeFixture(t, 145, 40)
	m.renderedPage()
	before := m.previewExpanded
	next, expire := m.Update(fdKey("o"))
	x := next.(harborModel)
	if x.previewExpanded == before || expire == nil || x.pressedFooterAction() != "action:o" {
		t.Fatalf("o was not dispatched in the same Update, before visual expiry: preview=%t pressed=%q", x.previewExpanded, x.pressedFooterAction())
	}
	gen := x.footerPulse.generation
	x.renderedPage()
	next, _ = x.Update(fdKey("o"))
	x = next.(harborModel)
	if x.previewExpanded != before || x.footerPulse.generation <= gen {
		t.Fatal("repeat failed to dispatch immediately or replace old visual generation")
	}
	x = finderUpdate(x, uiFooterPulseEnded(gen))
	if x.pressedFooterAction() != "action:o" {
		t.Fatal("old visual timer cleared newer feedback")
	}
	x = finderUpdate(x, uiFooterPulseEnded(x.footerPulse.generation))
	if x.pressedFooterAction() != "" || x.previewExpanded != before {
		t.Fatal("visual expiry replayed an action")
	}
	page := x.renderedPage()
	for _, binding := range page.footer {
		if binding.ID != "action:o" {
			continue
		}
		x = finderUpdate(x, tea.MouseClickMsg{X: binding.X, Y: binding.Y, Button: tea.MouseLeft})
		if x.previewExpanded == before || x.pressedFooterAction() != "action:o" {
			t.Fatal("footer click and key diverge")
		}
		x.renderedPage()
		x = finderUpdate(x, fdKey("i"))
		if x.screen != "detail" || x.pressedFooterAction() != "" {
			t.Fatal("new page was held back or retained old pressed action")
		}
		return
	}
	t.Fatal("no visible o binding")
}

func TestSharedFooterPulseDoesNotIncreaseWidthOrTargetsInPlainMode(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, width := range []int{26, 57, 120} {
		p := newUIPage(width, 24)
		p.shortcuts([]uiAction{{ID: "o", Key: "o", Label: "Context"}, {ID: "x", Key: "x", Label: "Unavailable", Disabled: "no target"}, {ID: "w", Key: "w", Label: "Journal"}, {ID: "rest", Key: "a", Label: "Long action example with controls"}}, "")
		a := p.shortcutBar()
		p.Pressed = "o"
		b := p.shortcutBar()
		if len(a.Lines) != len(b.Lines) || len(a.Hits) != len(b.Hits) || !strings.Contains(b.Lines[0], "o*Context") {
			t.Fatalf("width %d changed plain layout: %+v %+v", width, a.Lines, b.Lines)
		}
		for i := range a.Lines {
			if ansi.StringWidth(a.Lines[i]) != ansi.StringWidth(b.Lines[i]) {
				t.Fatal(width, a.Lines, b.Lines)
			}
		}
		for i := range a.Hits {
			if a.Hits[i] != b.Hits[i] {
				t.Fatal(width, a.Hits, b.Hits)
			}
		}
		if got := b.footerActivation(fdKey("x")); got != "" {
			t.Fatal("disabled hit", got)
		}
	}
}

func TestSessionsHomeTagsReuseSearchInstantlyWithoutConsumingItsQuery(t *testing.T) {
	m := sessionsHomeFixture(t, 120, 30)
	m.setSearchQuery("Release")
	m.home.prefs.Search = false
	m.facets.tags[m.sessions[0].ID] = []string{"round trip"}
	m = homeTestKey(m, "T")
	if m.screen != "sessions" || m.home.tagBar == nil || m.homeBlocking() || m.searchQuery() != "Release" {
		t.Fatal("Tags did not appear in the same Update, or rewrote query")
	}
	if out := ansi.Strip(m.View().Content); !strings.Contains(out, "Find a saved tag") || strings.Contains(out, "SESSION TAGS") {
		t.Fatal(out)
	}
	m = finderUpdate(m, tea.PasteMsg{Content: "xowpf"})
	if m.home.tagBar.field.Value() != "xowpf" || m.screen != "sessions" || m.facets.review != nil || m.previewExpanded {
		t.Fatal("typed commands leaked out of Tags")
	}
	m = homeTestKey(m, "esc")
	if m.home.tagBar != nil || m.searchQuery() != "Release" || strings.Contains(ansi.Strip(m.View().Content), "Find a saved tag") {
		t.Fatal("Escape didn't restore hidden ordinary search")
	}
	m = homeTestKey(m, "T")
	m = finderUpdate(m, tea.PasteMsg{Content: "round"})
	m = homeTestKey(m, "enter")
	if m.home.tagBar != nil || m.searchQuery() != "Release" || m.facets.tag != "round trip" || m.facets.review != nil {
		t.Fatal("filter should use a saved label and not write")
	}
}

func TestSessionsHomeTagReviewFreezesVerifiedVisibleIDs(t *testing.T) {
	m := sessionsHomeFixture(t, 120, 30)
	first, second := m.sessions[0].ID, m.sessions[1].ID
	m = homeTestKey(m, "b")
	m.facets.marks[first], m.facets.marks[second] = true, true
	m.homeApplyOpt(facetOpt{kind: "project", value: facetProjectKey(m.sessions[0])})
	m = homeTestKey(m, "t")
	m = finderUpdate(m, tea.PasteMsg{Content: "new tag"})
	m = homeTestKey(m, "enter")
	if len(m.facets.review) != 1 || m.facets.review[0].ID != first || m.facets.reviewHidden != 1 || m.home.tagBar != nil || m.facets.busy {
		t.Fatal("inline editor incorrectly widened or applied review", m.facets.reviewHidden)
	}
	m = homeTestKey(m, "esc")
	m = homeTestKey(m, "t")
	m = finderUpdate(m, tea.PasteMsg{Content: "new tag"})
	m.facets.marks[m.sessions[2].ID] = true // a new visible mark after opening
	m = homeTestKey(m, "enter")
	if m.facets.review != nil || m.home.tagBar == nil || !strings.Contains(m.home.tagBar.note, "changed") {
		t.Fatal("review accepted a later wider batch")
	}
}

func TestSessionsHomeJournalUsesOnlyApplicableDockedBindings(t *testing.T) {
	m := sessionsHomeFixture(t, 57, 24)
	m = homeTestKey(m, "w")
	p := m.renderedPage()
	if len(p.footer) != 1 || p.footer[0].ID != "journal:esc" || p.footer[0].Y < m.height-2 {
		t.Fatalf("empty Journal bindings %+v", p.footer)
	}
	for _, body := range p.Lines[:m.height-2] {
		if strings.Contains(ansi.Strip(body), "Enter jump") || strings.Contains(ansi.Strip(body), "Esc Back") {
			t.Fatal("actions slipped into content")
		}
	}
	m.facets.batch.enabled = true
	m.facets.marks[m.sessions[0].ID] = true
	m.sessions = slices.Clone(m.sessions)
	m.sessions[0].IdentityWarning = "Identity no longer verified"
	m.invalidateHitCache()
	if contains := strings.Contains(ansi.Strip(m.renderedPage().view()), "Add visible marks"); contains {
		t.Fatal("temporary marks that became protected are not an applicable shortcut")
	}
	m.facets.batch.enabled = false
	m.sessions = slices.Clone(m.sessions)
	m.sessions[0].IdentityWarning = ""
	m.invalidateHitCache()
	m.facets.journal = []workbenchIntent{{ID: m.sessions[0].ID, Title: "Release notes"}}
	p = m.renderedPage()
	count := 0
	for _, f := range p.footer {
		if f.Y < m.height-2 {
			t.Fatalf("command above footer: %+v", f)
		}
		if f.ID == "journal:enter" || f.ID == "journal:d" {
			count++
		}
		if f.ID == "journal:space" || f.ID == "journal:a" {
			t.Fatalf("not available outside batch %+v", f)
		}
	}
	if count != 2 {
		t.Fatalf("missing journal actions: %+v", p.footer)
	}
	for _, f := range p.footer {
		if f.ID == "journal:esc" {
			m = finderUpdate(m, tea.MouseClickMsg{X: f.X, Y: f.Y, Button: tea.MouseLeft})
			if m.facets.dialog.mode != "" {
				t.Fatal("shared footer click didn't close journal")
			}
			return
		}
	}
	t.Fatal("Back must be clickable")
}

func TestSessionsHomeLayoutUsesIndependentStableArrowTargets(t *testing.T) {
	for _, w := range []int{57, 120} {
		m := sessionsHomeFixture(t, w, 24)
		m = homeTestKey(m, "=")
		page := m.renderedPage()
		matches := map[string]uiRect{}
		for _, r := range page.Hits {
			matches[r.ID] = r
		}
		first := matches["home-layout:0:next"]
		for i := 0; i < 5; i++ {
			left := matches[fmt.Sprintf("home-layout:%d:prev", i)]
			right := matches[fmt.Sprintf("home-layout:%d:next", i)]
			if left.W == 0 || right.W == 0 || left.X >= right.X || right.X != first.X {
				t.Fatalf("%d misaligned row %d: %+v %+v", w, i, left, right)
			}
		}
		left := matches["home-layout:0:prev"]
		m = finderUpdate(m, tea.MouseClickMsg{X: left.X, Y: left.Y, Button: tea.MouseLeft})
		if m.home.settings.draft.Left != homeHidden || m.home.prefs.Left != homeExpanded {
			t.Fatal("left click didn't move exactly one step in draft")
		}
		page = m.renderedPage()
		if v := page.target(first.X, first.Y); v != "home-layout:0:next" {
			t.Fatalf("right arrow shifted after wider value: %s", v)
		}
		m = homeTestKey(m, "right")
		if m.home.settings.draft.Left != homeExpanded {
			t.Fatal("keyboard/arrow differ")
		}
		for _, line := range page.Lines {
			if strings.Contains(ansi.Strip(line), "w Journal") || strings.Contains(ansi.Strip(line), "1 Left") {
				t.Fatal("global shortcut copy in layout page")
			}
		}
	}
}
