package main

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
)

// A pointer gesture owns only view-local intent. A press never changes marks;
// edge ticks, motion and resize never acquire approval or call a service.
type facetFinderGesture struct {
	id, edgeEpoch              uint64
	start, current, low        int
	ids                        []string
	allowed                    []bool
	scope                      facetBatchScope
	geometry                   workbenchGeometry
	checkbox, crossed, dragged bool
	mod                        tea.KeyMod
	pointerX, pointerY, edge   int
	span                       map[string]bool
}

type facetFinderTick struct{ id, edgeEpoch uint64 }

const facetFinderEdgeInterval = 95 * time.Millisecond
const facetFinderModMask = tea.ModShift | tea.ModAlt | tea.ModCtrl | tea.ModSuper | tea.ModMeta | tea.ModHyper

func (m harborModel) facetFinderActive() bool {
	d := m.facets
	return d != nil && d.batch.finder != nil
}
func (d *facetDesk) discardFinder(note string) {
	if d.batch.finder == nil {
		return
	}
	d.batch.finder = nil
	if note != "" {
		d.note = note
	}
}
func (d *facetDesk) facetFinderWindow(focus, n, height int) (int, int) {
	if p := d.batch.finder; p != nil && p.dragged {
		lo := max(0, min(p.low, max(0, n-height)))
		return lo, min(n, lo+height)
	}
	return fdWindow(focus, n, height)
}
func (m harborModel) facetFinderProjectionCurrent(p *facetFinderGesture, rows []sessionView) bool {
	d := m.facets
	if p == nil || !d.isBatchLayout() || !d.batch.enabled || d.pane != 1 || m.workbenchGeometry() != p.geometry || p.scope != d.batchScopeKey() || len(p.ids) != len(rows) {
		return false
	}
	for i, row := range rows {
		if p.ids[i] != row.ID {
			return false
		}
	}
	return true
}
func (d *facetDesk) newFinderGesture(rows []sessionView, h facetRowTarget, g workbenchGeometry, msg tea.MouseClickMsg) {
	d.discardFinder("")
	if h.at < 0 || h.at >= len(rows) {
		return
	}
	ids := make([]string, len(rows))
	allowed := make([]bool, len(rows))
	seen := make(map[string]bool, len(rows))
	for i, row := range rows {
		if seen[row.ID] {
			d.note = "Repeat record ID · refresh before selecting"
			return
		}
		ids[i], allowed[i], seen[row.ID] = row.ID, facetTaggable(row), true
	}
	low, _ := fdWindow(2*d.anchored(rows), 2*len(rows), max(1, g.body-2))
	d.batch.finderID++
	d.batch.finder = &facetFinderGesture{id: d.batch.finderID, start: h.at, current: h.at, low: low, ids: ids, allowed: allowed,
		scope: d.batchScopeKey(), geometry: g, checkbox: h.checkbox, mod: msg.Mod & facetFinderModMask, pointerX: msg.X, pointerY: msg.Y}
	d.note = ""
}
func (m harborModel) facetFinderBounds() (x0, x1, y0, y1 int) {
	g := m.workbenchGeometry()
	if m.onSessionsHome() {
		return g.a + 1, g.a + 1 + g.b, g.origin + 2, g.origin + g.body
	}
	x0, x1 = 1, 1+g.w
	if !g.compact {
		x0 = g.a + 4
		x1 = x0 + g.b
	}
	return x0, x1, g.origin + 2, g.origin + g.body
}

// Finder extends only the span between stable IDs in this filtered order.
// It refuses the whole in-progress span if an included eligibility changed.
// The original marks live independently, so a reverse drag contracts only
// the provisional addition and can never erase previous individual choices.
func facetFinderSpan(rows []sessionView, p *facetFinderGesture, to int) (map[string]bool, bool) {
	if p.start < 0 || p.start >= len(rows) || to < 0 || to >= len(rows) || len(p.allowed) != len(rows) || !p.allowed[p.start] {
		return nil, false
	}
	as := make(map[string]bool, max(p.start, to)-min(p.start, to)+1)
	for i := min(p.start, to); i <= max(p.start, to); i++ {
		allowed := facetTaggable(rows[i])
		if allowed != p.allowed[i] {
			return nil, false
		}
		if allowed {
			as[rows[i].ID] = true
		}
	}
	return as, true
}
func (m harborModel) facetFinderEndPointer(rows []sessionView, p *facetFinderGesture, x, y int) int {
	x0, x1, y0, y1 := m.facetFinderBounds()
	if x < x0 || x >= x1 || y < y0-1 || y > y1 {
		return -1
	}
	clamped := max(y0, min(y1-1, y))
	if target := m.facetRowTarget(rows, x, clamped).at; target >= 0 || !m.onSessionsHome() {
		return target
	}
	// A group heading can sit at a viewport edge. It is not a selectable
	// record; take its nearest displayed neighbour only for drag preview.
	for delta := 1; delta < y1-y0; delta++ {
		for _, candidate := range []int{clamped - delta, clamped + delta} {
			if candidate >= y0 && candidate < y1 {
				if target := m.facetRowTarget(rows, x, candidate).at; target >= 0 {
					return target
				}
			}
		}
	}
	return -1
}
func facetFinderTimer(p *facetFinderGesture) tea.Cmd {
	id, e := p.id, p.edgeEpoch
	return tea.Tick(facetFinderEdgeInterval, func(time.Time) tea.Msg { return facetFinderTick{id, e} })
}
func (m harborModel) facetFinderEdge(p *facetFinderGesture, x, y int, rows []sessionView) tea.Cmd {
	x0, x1, y0, y1 := m.facetFinderBounds()
	dir := 0
	cap := max(1, p.geometry.body-2)
	if p.dragged && x >= x0 && x < x1 {
		up, down := p.low > 0, p.low < max(0, 2*len(rows)-cap)
		if m.onSessionsHome() {
			page := m.mousePageState()
			up, down = page.ListStart > 0, page.ListStart < page.MaxScroll
		}
		if (y == y0 || y == y0-1) && up {
			dir = -1
		}
		if (y == y1-1 || y == y1) && down {
			dir = 1
		}
	}
	if p.edge == dir {
		return nil
	}
	p.edge, p.edgeEpoch = dir, p.edgeEpoch+1
	if dir == 0 {
		return nil
	}
	return facetFinderTimer(p)
}

func (m harborModel) facetFinderMotion(rows []sessionView, msg tea.MouseMotionMsg) (tea.Model, tea.Cmd) {
	d := m.facets
	p := d.batch.finder
	if msg.Button != tea.MouseLeft {
		d.discardFinder("Drag canceled · button release not received")
		return m, nil
	}
	if !m.facetFinderProjectionCurrent(p, rows) {
		d.discardFinder("Drag canceled · view changed")
		return m, nil
	}
	p.pointerX, p.pointerY = msg.X, msg.Y
	to := m.facetFinderEndPointer(rows, p, msg.X, msg.Y)
	if to < 0 || to != p.start {
		p.crossed = true
	}
	if p.checkbox || p.mod != 0 || !p.allowed[p.start] {
		return m, nil
	}
	if to >= 0 && (p.dragged || to != p.start) {
		p.dragged = true
		if !m.facetFinderProjectSpan(rows, p, to) {
			return m, nil
		}
	}
	return m, m.facetFinderEdge(p, msg.X, msg.Y, rows)
}
func (m harborModel) facetFinderProjectSpan(rows []sessionView, p *facetFinderGesture, to int) bool {
	span, ok := facetFinderSpan(rows, p, to)
	if !ok {
		m.facets.discardFinder("Drag canceled · eligibility changed; review again")
		return false
	}
	p.current, p.span = to, span
	return true
}
func (m harborModel) facetFinderScroll(t facetFinderTick) (tea.Model, tea.Cmd) {
	d := m.facets
	p := d.batch.finder
	if p == nil || p.id != t.id || p.edgeEpoch != t.edgeEpoch || p.edge == 0 || !p.dragged {
		return m, nil
	}
	rows := m.workbenchVisibleRecords()
	if !m.facetFinderProjectionCurrent(p, rows) {
		d.discardFinder("Drag canceled · view changed")
		return m, nil
	}
	cap := max(1, p.geometry.body-2)
	old := p.low
	if m.onSessionsHome() {
		page := m.mousePageState()
		old = page.ListStart
		p.low = clampScroll(old, 2*p.edge, page.MaxScroll)
		m.pinList(p.low)
		m.invalidateHitCache()
	} else {
		p.low = max(0, min(max(0, len(rows)*2-cap), p.low+2*p.edge))
	}
	to := m.facetFinderEndPointer(rows, p, p.pointerX, p.pointerY)
	if to < 0 || !m.facetFinderProjectSpan(rows, p, to) {
		d.discardFinder("Drag canceled · pointer left the list")
		return m, nil
	}
	if p.low == old {
		p.edge, p.edgeEpoch = 0, p.edgeEpoch+1
		return m, nil
	}
	return m, facetFinderTimer(p)
}
func (m harborModel) facetFinderRelease(msg tea.MouseReleaseMsg) (tea.Model, tea.Cmd) {
	d := m.facets
	p := d.batch.finder
	if p == nil || msg.Button != tea.MouseLeft {
		return m, nil
	}
	rows := m.workbenchVisibleRecords()
	if !m.facetFinderProjectionCurrent(p, rows) {
		d.discardFinder("Drag canceled · view changed")
		return m, nil
	}
	dst := m.facetRowTarget(rows, msg.X, msg.Y)
	if dst.at < 0 {
		d.discardFinder("Drag canceled · release was outside the list")
		return m, nil
	}
	if !p.checkbox && p.mod == 0 && (p.dragged || dst.at != p.start) && p.allowed[p.start] {
		// The final release is the source of truth for the last cell. A terminal
		// can coalesce the last motion, including a very fast cross-row release.
		span, ok := facetFinderSpan(rows, p, dst.at)
		if !ok {
			d.discardFinder("Drag canceled · eligibility changed; review again")
			return m, nil
		}
		for id := range span {
			d.marks[id] = true
		}
		d.pane, d.at, d.focusID = 1, dst.at, rows[dst.at].ID
		if m.onSessionsHome() {
			m.focusSessionRowID(d.focusID)
			m.uiFocus = "list"
		}
		d.setBatchAnchor(rows, p.start)
		d.discardFinder("")
		d.note = ""
		return m, nil
	}
	if p.crossed || dst.at != p.start || dst.checkbox != p.checkbox {
		d.discardFinder("Selection unchanged")
		return m, nil
	}
	d.discardFinder("")
	return m.facetBatchClick(rows, dst, p.mod)
}
func (d *facetDesk) facetFinderPreviewStats() string {
	p := d.batch.finder
	if p == nil || !p.dragged {
		return ""
	}
	added := 0
	for id := range p.span {
		if !d.marks[id] {
			added++
		}
	}
	return fmt.Sprintf("Drag preview · +%d marks · release to apply", added)
}
