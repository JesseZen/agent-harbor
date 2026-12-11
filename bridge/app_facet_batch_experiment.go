package main

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Workbench batch selection is a temporary UI mode, not an approval. Ordinary
// focus, pointer hover and the checked record IDs have independent owners.
type facetBatchUI struct {
	enabled, singleReturn bool
	anchor                string
	scope                 facetBatchScope
	order                 []string
	rangeAdded            map[string]bool
	hoverID               string
	hoverX, hoverY        int
	finderID              uint64
	finder                *facetFinderGesture
}
type facetBatchScope struct {
	layout                                    workbenchLayout
	project, status, tag, query, folder, rule string
}

func (d *facetDesk) isBatchLayout() bool {
	return d.homeBound || d.layout == workbenchLayoutFacet || d.layout == workbenchLayoutFacetPreview
}
func (d *facetDesk) batchScopeKey() facetBatchScope {
	return facetBatchScope{d.layout, d.project, d.status, d.tag, d.query, d.folder, d.activeRule}
}
func (d *facetDesk) setBatchAnchor(rows []sessionView, i int) {
	b := &d.batch
	b.anchor = ""
	b.order = nil
	b.rangeAdded = nil
	if i < 0 || i >= len(rows) || !facetTaggable(rows[i]) {
		return
	}
	b.anchor = rows[i].ID
	b.scope = d.batchScopeKey()
	b.order = make([]string, len(rows))
	for n, r := range rows {
		b.order[n] = r.ID
	}
}
func (d *facetDesk) toggleBatch(rows []sessionView) {
	d.discardFinder("")
	d.batch.enabled = !d.batch.enabled
	if d.batch.enabled {
		d.pane = 1
		d.setBatchAnchor(rows, d.anchored(rows))
		d.note = ""
	} else {
		clear(d.marks)
		d.setBatchAnchor(nil, -1)
		d.note = "Batch ended · temporary marks cleared"
	}
}
func (d *facetDesk) markBatchOne(rows []sessionView, i int) {
	if i < 0 || i >= len(rows) {
		return
	}
	id := rows[i].ID
	if !facetTaggable(rows[i]) && !d.marks[id] {
		d.note = "Protected · cannot mark this identity"
		return
	}
	d.setBatchAnchor(rows, i)
	if d.marks[id] {
		delete(d.marks, id)
	} else {
		d.marks[id] = true
	}
	d.note = ""
}
func (d *facetDesk) markBatchRange(rows []sessionView, target int) {
	b := &d.batch
	if target < 0 || target >= len(rows) {
		return
	}
	bValid := b.anchor != "" && b.scope == d.batchScopeKey() && len(b.order) == len(rows)
	if bValid {
		for i, row := range rows {
			if row.ID != b.order[i] {
				bValid = false
				break
			}
		}
	}
	if !bValid {
		// After a filter/reorder/vanished anchor, this gesture only focuses. A
		// repeated Shift gesture can start from the new, visible eligible row.
		d.setBatchAnchor(rows, target)
		d.note = "Range reset · choose a new start in this list"
		return
	}
	first := slices.Index(b.order, b.anchor)
	if first < 0 || !facetTaggable(rows[first]) {
		d.setBatchAnchor(rows, target)
		d.note = "Range reset · earlier start is now protected"
		return
	}
	for id := range b.rangeAdded {
		delete(d.marks, id)
	}
	b.rangeAdded = map[string]bool{}
	for i := min(first, target); i <= max(first, target); i++ {
		s := rows[i]
		if facetTaggable(s) && !d.marks[s.ID] {
			b.rangeAdded[s.ID] = true
			d.marks[s.ID] = true
		}
	}
	d.note = ""
}

type facetRowTarget struct {
	at       int
	checkbox bool
}

// Use the same display line packing as resultLines: it includes both the
// title and secondary line and any group headings. Gutter cells are inert.
func (m harborModel) facetRowTarget(rows []sessionView, x, y int) facetRowTarget {
	if m.onSessionsHome() {
		target := m.cachedHitTarget(x, y)
		switch {
		case strings.HasPrefix(target, "home-check:"):
			return facetRowTarget{homeFindRecord(rows, strings.TrimPrefix(target, "home-check:")), true}
		case strings.HasPrefix(target, "session:"):
			return facetRowTarget{at: homeFindRecord(rows, strings.TrimPrefix(target, "session:"))}
		}
		return facetRowTarget{at: -1}
	}
	d, g := m.facets, m.workbenchGeometry()
	origin, w := 1, g.w
	if g.compact {
		if d.pane != 1 {
			return facetRowTarget{at: -1}
		}
	} else {
		origin, w = g.a+4, g.b
	}
	if x < origin || x >= origin+w || y < g.origin+2 || y >= g.origin+g.body {
		return facetRowTarget{at: -1}
	}
	if d.isBatchLayout() {
		lo, hi := d.facetFinderWindow(2*d.anchored(rows), 2*len(rows), max(1, g.body-2))
		i := lo + y - g.origin - 2
		if i < lo || i >= hi {
			return facetRowTarget{at: -1}
		}
		return facetRowTarget{at: i / 2, checkbox: i%2 == 0 && x >= origin+2 && x < origin+5}
	}
	list, focus := d.listLines(rows)
	lo, hi := fdWindow(focus, len(list), max(1, g.body-2))
	idx := lo + y - g.origin - 2
	if idx < lo || idx >= hi || list[idx].row < 0 {
		return facetRowTarget{at: -1}
	}
	first := idx == 0 || list[idx-1].row != list[idx].row
	return facetRowTarget{at: list[idx].row, checkbox: first && x >= origin+2 && x < origin+5}
}
func (m harborModel) facetHover(msg tea.MouseMotionMsg) (tea.Model, tea.Cmd) {
	d := m.facets
	if !d.isBatchLayout() {
		return m, nil
	}
	b := &d.batch
	b.hoverID = ""
	if d.receiptOpen || d.review != nil || d.busy || d.editor != "" || d.previewOpen || d.dialog.mode != "" {
		return m, nil
	}
	rows := d.present(d.list(m.sessions))
	if d.batch.finder != nil {
		return m.facetFinderMotion(rows, msg)
	}
	hit := m.facetRowTarget(rows, msg.X, msg.Y)
	if hit.at >= 0 {
		b.hoverID, b.hoverX, b.hoverY = rows[hit.at].ID, msg.X, msg.Y
	}
	return m, nil
}
func (m harborModel) facetHoverID(rows []sessionView) string {
	b := m.facets.batch
	if b.hoverID == "" {
		return ""
	}
	hit := m.facetRowTarget(rows, b.hoverX, b.hoverY)
	if hit.at >= 0 && rows[hit.at].ID == b.hoverID {
		return b.hoverID
	}
	return ""
}

func (m harborModel) facetBatchClick(rows []sessionView, h facetRowTarget, mod tea.KeyMod) (tea.Model, tea.Cmd) {
	d := m.facets
	if h.at < 0 {
		return m, nil
	}
	d.pane, d.at, d.focusID = 1, h.at, rows[h.at].ID
	if m.onSessionsHome() {
		m.focusSessionRowID(d.focusID)
		m.uiFocus = "list"
	}
	if !d.batch.enabled {
		return m, nil
	}
	switch mod & facetFinderModMask {
	case tea.ModShift:
		d.markBatchRange(rows, h.at)
	case tea.ModSuper, tea.ModAlt, tea.ModCtrl:
		d.markBatchOne(rows, h.at)
	case 0:
		if h.checkbox {
			d.markBatchOne(rows, h.at)
		} else if facetTaggable(rows[h.at]) {
			// Finder's plain click selects the one record. A checkbox is never this
			// action, and an ineligible body click only moves focus.
			clear(d.marks)
			d.marks[rows[h.at].ID] = true
			d.setBatchAnchor(rows, h.at)
			d.note = ""
		} else {
			d.note = "Protected · selection unchanged"
		}
	}
	return m, nil
}
func (m harborModel) inspectFacetRow(s sessionView) (tea.Model, tea.Cmd) {
	d := m.facets
	d.batch.singleReturn = true
	d.batch.hoverID = ""
	if s.Archived {
		m.archivedView = true
		m.archivedFilter = ""
		m.focusSessionRowID(s.ID)
		m.screen, m.scroll = "detail", 0
		return m, nil
	}
	return m.inspectEnter(s, false)
}

// Shared palette for semantic foregrounds. The experiment uses a neutral
// pointer surface and a separate softly tinted selection surface. Monochrome
// rendering still distinguishes cursor and exact selection with glyphs.
const facetHoverGray = "#3A3B42"
const facetMarkedTint = "#383348"

func facetBatchGlyph(marked, disabled bool) string {
	mono := asciiUI() || colorOff()
	if marked {
		if mono {
			return "[x]"
		}
		role := "section"
		if disabled {
			role = "warn"
		}
		return fdStrong(role, " ■ ")
	}
	if disabled {
		return fdColor("label", " - ")
	}
	if mono {
		return "[ ]"
	}
	return fdColor("label", " □ ")
}
func facetBatchNotice(note string) []string {
	if id, why, ok := strings.Cut(note, ": "); ok && validID(id) {
		return []string{fdColor("warn", cleanUI(why)), fdColor("label", "Record "+facetID(id)+" · Unmark to review others")}
	}
	return []string{fdColor("warn", cleanUI(note))}
}
func facetBatchSurface(s string, w int, marked, hover bool) string {
	if colorOff() || !marked && !hover {
		return s
	}
	bg := facetMarkedTint
	if hover && !marked {
		bg = facetHoverGray
	}
	base := "\x1b[" + terminalColorSequence(bg, true) + "m"
	repaired := strings.NewReplacer("\x1b[0m", "\x1b[0m"+base, "\x1b[m", "\x1b[m"+base, "\x1b[49m", base)
	return base + repaired.Replace(facetFit(s, w)) + "\x1b[0m"
}
func facetBatchSecondary(text string, inSurface bool) string {
	if !inSurface || colorOff() {
		return fdColor("label", text)
	}
	// Equivalent to a high-contrast label token on either experimental fill.
	return "\x1b[" + terminalColorSequence("#ADB0BF", false) + "m" + text + "\x1b[39m"
}
func facetBatchCursor(active bool) string {
	if active && (asciiUI() || colorOff()) {
		return "> "
	}
	return fdCursor(active)
}
func facetBatchName(name string, marked, focused bool) string {
	if marked {
		return fdStrong("section", name)
	}
	if focused {
		return fdStrong("text", name)
	}
	return name
}
func batchMarkStatus(n, inside int, w int) string {
	if n == 0 {
		return fdStrong("section", "BATCH MODE") + fdColor("label", "  No marks")
	}
	s := fdStrong("section", "BATCH MODE") + fdColor("text", "  "+fmt.Sprintf("%d marked · %d visible · %d hidden", n, inside, max(0, n-inside)))
	return ansi.Truncate(s, w, "…")
}
