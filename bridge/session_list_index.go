package main

import (
	"sort"
	"strings"
)

// sessionListIndex maps physical line offsets to existing semantic group rows.
// A slot is either a header or a selectable row. In a one-line layout the
// mapping is identity; a narrow layout needs just one int per slot, never a
// copied sessionView per off-screen row. A compact structural projection can
// share immutable prefix and band tables.
type sessionListIndex struct {
	groups       []sessionDisplayGroup
	bands        []int // slot of each group header
	lines        []int // narrow layout: line at each slot, plus an end sentinel
	slots, total int
	shape        *sessionStructure
	views        []sessionView
	raiseAfter   int // narrow tree: selected row grows by one after this boundary
}

func newSessionListIndex(groups []sessionDisplayGroup, cursor, rowHeight int) sessionListIndex {
	p := sessionListIndex{groups: groups, bands: make([]int, len(groups))}
	for i := range groups {
		p.bands[i] = p.slots
		p.slots += 1 + len(groups[i].Rows)
	}
	if rowHeight == 1 {
		p.total = p.slots
		return p
	}
	p.lines = make([]int, p.slots+1)
	for gi := range groups {
		slot := p.bands[gi]
		p.lines[slot+1] = p.lines[slot] + 1
		for j := range groups[gi].Rows {
			slot++
			row := &groups[gi].Rows[j]
			h := rowHeight
			if row.Kind == sessionRowToggle || row.Tree.Active && slot-gi-1 != cursor {
				h = 1
			}
			p.lines[slot+1] = p.lines[slot] + h
		}
	}
	p.total = p.lines[p.slots]
	return p
}

func (p sessionListIndex) line(slot int) int {
	if p.lines == nil {
		return slot
	}
	n := p.lines[slot]
	if p.raiseAfter > 0 && slot >= p.raiseAfter {
		n++
	}
	return n
}

func (p sessionListIndex) slotAtLine(line int) int {
	if line >= p.total {
		return p.slots
	}
	if p.lines == nil {
		return max(0, line)
	}
	return sort.Search(p.slots, func(i int) bool { return p.line(i+1) > line })
}

func (p sessionListIndex) rowCount() int { return p.slots - len(p.groups) }

func (p sessionListIndex) slotAtRow(row int) int {
	// Each preceding band contributes one header not counted in row.
	i := sort.Search(len(p.bands), func(i int) bool { return p.bands[i]-i > row })
	return row + i
}

func (p sessionListIndex) groupAtSlot(slot int) int {
	return sort.Search(len(p.bands), func(i int) bool { return p.bands[i] > slot }) - 1
}
func (p sessionListIndex) rowAt(index int) (sessionRow, bool) {
	if index < 0 || index >= p.rowCount() {
		return sessionRow{}, false
	}
	slot := p.slotAtRow(index)
	gi := p.groupAtSlot(slot)
	if p.shape != nil {
		return p.shape.row(p.views, index, gi), true
	}
	return p.groups[gi].Rows[slot-p.bands[gi]-1], true
}

func (p sessionListIndex) entry(slot int) sessionListEntry {
	gi := p.groupAtSlot(slot)
	group := &p.groups[gi]
	e := sessionListEntry{top: p.line(slot), height: p.line(slot+1) - p.line(slot), groupID: group.ID}
	j := slot - p.bands[gi] - 1
	if j < 0 {
		e.isHeader, e.title, e.meta = true, group.Title, group.Meta
		return e
	}
	var r sessionRow
	if p.shape != nil {
		r = p.shape.row(p.views, slot-gi-1, gi)
	} else {
		r = group.Rows[j]
	}
	e.index, e.firstInGroup, e.groupID = slot-gi-1, j == 0, r.GroupID
	if r.Kind == sessionRowToggle {
		e.isToggle, e.title, e.expanded, e.hidden = true, r.GroupTitle, r.Expanded, r.Hidden
	} else {
		e.view, e.tree, e.match = r.View, r.Tree, r.Search.Kind
	}
	return e
}

func (p sessionListIndex) bounds(cursor, body int) (top, bottom, preferred int, ok bool) {
	if p.rowCount() == 0 {
		return 0, 0, 0, false
	}
	slot := p.slotAtRow(clampScroll(cursor, 0, p.rowCount()-1))
	e := p.entry(slot)
	top, bottom, preferred = e.top, e.top+e.height, e.top
	if e.firstInGroup && body >= e.height+1 {
		preferred--
	}
	return top, bottom, preferred, true
}

func (p sessionListIndex) align(start, bottom, body, rowH int) int {
	if rowH == 2 && body >= rowH && start < p.total {
		slot := p.slotAtLine(start)
		top := p.line(slot)
		if start == top+1 && p.line(slot+1)-top == 2 && bottom <= top+body {
			return top
		}
	}
	return start
}

func (p sessionListIndex) scroll(m harborModel, g sessionGeometry) int {
	limit := max(0, p.total-g.body)
	if m.mouseListScreen == m.screen && m.mouseListStart >= 0 {
		return clampScroll(m.mouseListStart, 0, limit)
	}
	_, bottom, pref, ok := p.bounds(m.cursor, g.body)
	if !ok {
		return 0
	}
	start := max(0, bottom-g.body)
	if start > pref && pref+g.body >= bottom {
		start = pref
	}
	return p.align(clampScroll(start, 0, limit), bottom, g.body, g.row)
}

func (p sessionListIndex) currentScroll(m harborModel, g sessionGeometry) int {
	limit := max(0, p.total-g.body)
	if m.mouseListScreen == m.screen && m.mouseListStart >= 0 {
		return clampScroll(m.mouseListStart, 0, limit)
	}
	if hits, ok := m.hitCache.lookup(m.screen, m.width, m.height); ok {
		for _, hit := range hits {
			id, isSession := strings.CutPrefix(hit.ID, "session:")
			if !isSession {
				var toggle bool
				id, toggle = strings.CutPrefix(hit.ID, "toggle:")
				if !toggle {
					continue
				}
			}
			if p.shape != nil {
				key := id
				if !isSession {
					key = "toggle:" + id
				}
				if idx, found := p.shape.position[key]; found {
					return clampScroll(p.line(p.slotAtRow(idx))-(hit.Y-g.top), 0, limit)
				}
				continue
			}
			for gi := range p.groups {
				for j := range p.groups[gi].Rows {
					r := &p.groups[gi].Rows[j]
					if isSession && r.Kind != sessionRowToggle && r.View.ID == id || !isSession && r.Kind == sessionRowToggle && r.GroupID == id {
						return clampScroll(p.line(p.bands[gi]+1+j)-(hit.Y-g.top), 0, limit)
					}
				}
			}
		}
	}
	if m.mouseListStart > 0 {
		return clampScroll(m.mouseListStart, 0, limit)
	}
	return p.scroll(m, g)
}
