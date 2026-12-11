package main

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func finderModel(t *testing.T, w, h, n int) harborModel {
	t.Helper()
	m := newHarborModel(&fakeApplicationService{})
	t.Cleanup(m.cancelRefresh)
	m.facets = newFacetDesk()
	m.screen, m.width, m.height, m.sessions = "facet-desk", w, h, fBatchRows(n)
	m.facets.toggleBatch(m.sessions)
	return m
}
func finderUpdate(m harborModel, msg tea.Msg) harborModel {
	n, _ := m.Update(msg)
	return n.(harborModel)
}
func finderPoint(m harborModel, index int, checkbox bool) (int, int) {
	x, _, y, _ := m.facetFinderBounds()
	g := m.workbenchGeometry()
	d := m.facets
	lo, _ := d.facetFinderWindow(2*d.anchored(m.sessions), 2*len(m.sessions), max(1, g.body-2))
	local := 8
	if checkbox {
		local = 3
	}
	return x + local, y + index*2 - lo
}
func finderPress(m harborModel, i int, box bool, mods tea.KeyMod) harborModel {
	x, y := finderPoint(m, i, box)
	return finderUpdate(m, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: mods})
}
func finderMove(m harborModel, i int) harborModel {
	x, y := finderPoint(m, i, false)
	return finderUpdate(m, tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
}
func finderRelease(m harborModel, i int, box bool) harborModel {
	x, y := finderPoint(m, i, box)
	return finderUpdate(m, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
}
func finderAssertMarks(t *testing.T, m harborModel, ids ...int) {
	t.Helper()
	var want []string
	for _, i := range ids {
		want = append(want, fdSID(i))
	}
	if !slices.Equal(fBatchMarks(m.facets), want) {
		t.Fatal(fBatchMarks(m.facets), want)
	}
}

func TestFacetFinderClickToggleAndElasticRange(t *testing.T) {
	m := finderModel(t, 120, 30, 9)
	m.sessions[2].IdentityWarning = "protected"
	m = finderPress(m, 0, false, 0)
	finderAssertMarks(t, m)
	m = finderRelease(m, 0, false)
	finderAssertMarks(t, m, 1)
	m = finderPress(m, 7, true, 0)
	m = finderRelease(m, 7, true)
	finderAssertMarks(t, m, 1, 8)
	m = finderPress(m, 1, false, 0)
	m = finderMove(m, 5)
	if p := m.facets.batch.finder; p == nil || !p.dragged || len(p.span) != 4 || p.span[fdSID(3)] {
		t.Fatal("unexpected provisional span", p)
	}
	finderAssertMarks(t, m, 1, 8)
	m = finderMove(m, 3)
	if span := m.facets.batch.finder.span; len(span) != 2 || span[fdSID(5)] {
		t.Fatal("failed to shrink", span)
	}
	m = finderRelease(m, 3, false)
	finderAssertMarks(t, m, 1, 2, 4, 8)
	m = finderPress(m, 1, false, 0)
	m = finderRelease(m, 1, false)
	finderAssertMarks(t, m, 2)
	if m.facets.batch.anchor != fdSID(2) {
		t.Fatal(m.facets.batch.anchor)
	}
	m = finderUpdate(m, tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift})
	m = finderUpdate(m, tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift})
	finderAssertMarks(t, m, 2, 4)
	m = finderUpdate(m, tea.KeyPressMsg{Code: tea.KeyUp, Mod: tea.ModShift})
	finderAssertMarks(t, m, 2)
}

func TestFacetFinderAbortDoesNotCommitOrLoseEarlierSelection(t *testing.T) {
	for _, name := range []string{"esc", "filter", "sort", "resize", "blur", "wheel", "protected-transition", "outside", "no-button", "checkbox-cross"} {
		t.Run(name, func(t *testing.T) {
			m := finderModel(t, 57, 24, 16)
			m = finderPress(m, 0, false, 0)
			m = finderRelease(m, 0, false)
			m = finderPress(m, 1, name == "checkbox-cross", 0)
			m = finderMove(m, 4)
			switch name {
			case "esc":
				m = finderUpdate(m, fdKey("esc"))
			case "filter":
				m.facets.query = "fixture 1"
			case "sort":
				m.sessions[2], m.sessions[3] = m.sessions[3], m.sessions[2]
			case "resize":
				m = finderUpdate(m, tea.WindowSizeMsg{Width: 71, Height: 24})
			case "blur":
				m = finderUpdate(m, tea.BlurMsg{})
			case "wheel":
				m = finderUpdate(m, tea.MouseWheelMsg{Button: tea.MouseWheelDown})
			case "protected-transition":
				m.sessions[3].IdentityWarning = "became unverified"
			case "outside":
				m = finderUpdate(m, tea.MouseReleaseMsg{X: 0, Y: 1, Button: tea.MouseLeft})
			case "no-button":
				x, y := finderPoint(m, 2, false)
				m = finderUpdate(m, tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseNone})
			}
			m = finderRelease(m, 4, false)
			finderAssertMarks(t, m, 1)
			if m.facets.batch.finder != nil || !m.facets.batch.enabled {
				t.Fatal("gesture or mode outlived its cancellation")
			}
		})
	}
}
func TestFacetFinderEdgeScrollNeverMarksBeforeRelease(t *testing.T) {
	m := finderModel(t, 57, 24, 14)
	m = finderPress(m, 0, false, 0)
	x, _, _, last := m.facetFinderBounds()
	m = finderUpdate(m, tea.MouseMotionMsg{X: x + 10, Y: last - 1, Button: tea.MouseLeft})
	p := m.facets.batch.finder
	if p == nil || p.edge != 1 || p.current != 5 {
		t.Fatal(p)
	}
	for i := 0; i < 5; i++ {
		m = finderUpdate(m, facetFinderTick{p.id, p.edgeEpoch})
	}
	if p.low != 10 || p.current != 10 {
		t.Fatalf("offset=%d end=%d", p.low, p.current)
	}
	if h := m.facetRowTarget(m.sessions, x+10, last-1); h.at != 10 {
		t.Fatal(h)
	}
	finderAssertMarks(t, m)
	m = finderUpdate(m, tea.MouseReleaseMsg{X: x + 10, Y: last - 1, Button: tea.MouseLeft})
	finderAssertMarks(t, m, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11)
}
func TestFacetFinderGlyphUsesTextPresentationAndFixedHitWidth(t *testing.T) {
	if ansi.StringWidth("☑︎") != 1 || ansi.StringWidth("▢") != 1 {
		t.Fatal("pinned unicode width changed")
	}
	if got := facetFinderTextGlyph("🙂", "✓"); got != "✓" {
		t.Fatal(got)
	}
	for _, mark := range []bool{false, true} {
		if got := ansi.StringWidth(facetBatchGlyph(mark, false)); got != 3 {
			t.Fatal(got)
		}
	}
	t.Setenv("NO_COLOR", "1")
	if facetBatchGlyph(true, false) != "[x]" || facetBatchGlyph(false, false) != "[ ]" {
		t.Fatal("plain symbols not stable")
	}
}
func TestFacetFinderBoundedSpanDoesNotInjectDisabledIDs(t *testing.T) {
	for mask := 0; mask < 64; mask++ {
		for start := 0; start < 6; start++ {
			for end := 0; end < 6; end++ {
				rows := fBatchRows(6)
				p := facetFinderGesture{start: start, allowed: make([]bool, 6)}
				for i := range rows {
					p.allowed[i] = mask&(1<<i) == 0
					if !p.allowed[i] {
						rows[i].IdentityWarning = "no"
					}
				}
				span, ok := facetFinderSpan(rows, &p, end)
				if ok != p.allowed[start] {
					t.Fatal(mask, start, end)
				}
				if !ok {
					continue
				}
				for i, row := range rows {
					want := i >= min(start, end) && i <= max(start, end) && mask&(1<<i) == 0
					if span[row.ID] != want {
						t.Fatal("invalid member", mask, start, end, i)
					}
				}
				if source := rows[start].ID; !strings.HasSuffix(source, fdSID(start+1)) {
					t.Fatal(source)
				}
			}
		}
	}
}
