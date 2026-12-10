package main

import (
	"github.com/charmbracelet/x/ansi"
	"strings"
)

func (m harborModel) legacySessionListPlan(geometry sessionGeometry) ([]sessionListEntry, int, int) {
	bodyH, rowH := geometry.body, geometry.row
	groups := m.sessionDisplayGroups()
	if len(groups) == 0 {
		return nil, 0, 0
	}
	count := len(groups)
	for _, g := range groups {
		count += len(g.Rows)
	}
	entries := make([]sessionListEntry, 0, count)
	top, flatIdx := 0, 0
	for _, g := range groups {
		entries = append(entries, sessionListEntry{
			isHeader: true,
			title:    g.Title,
			meta:     g.Meta,
			groupID:  g.ID,
			top:      top,
			height:   1,
		})
		top++
		for i, r := range g.Rows {
			if r.Kind == sessionRowToggle {
				entries = append(entries, sessionListEntry{
					isToggle:     true,
					title:        r.GroupTitle,
					groupID:      r.GroupID,
					expanded:     r.Expanded,
					hidden:       r.Hidden,
					index:        flatIdx,
					top:          top,
					height:       1,
					firstInGroup: i == 0,
				})
				top++
				flatIdx++
				continue
			}
			height := rowH
			if r.Tree.Active && flatIdx != m.cursor {
				height = 1
			}
			entries = append(entries, sessionListEntry{
				height:       height,
				index:        flatIdx,
				groupID:      r.GroupID,
				view:         r.View,
				tree:         r.Tree,
				match:        r.Search.Kind,
				top:          top,
				firstInGroup: i == 0,
			})
			top += height
			flatIdx++
		}
	}
	totalLines := top
	maxScroll := max(0, totalLines-bodyH)
	if m.mouseListScreen == m.screen && m.mouseListStart >= 0 {
		return entries, totalLines, clampScroll(m.mouseListStart, 0, maxScroll)
	}
	_, itemBottom, preferredTop, ok := m.legacySessionEntryBounds(entries, bodyH)
	if !ok {
		return entries, totalLines, 0
	}
	scrollTop := 0
	if itemBottom > bodyH {
		scrollTop = itemBottom - bodyH
	}
	if scrollTop > preferredTop && preferredTop+bodyH >= itemBottom {
		scrollTop = preferredTop
	}
	scrollTop = clampScroll(scrollTop, 0, maxScroll)
	if rowH == 2 && bodyH >= rowH {
		for _, entry := range entries {
			if entry.height == 2 && entry.top+1 == scrollTop && itemBottom <= entry.top+bodyH {
				scrollTop = entry.top
				break
			}
		}
	}
	return entries, totalLines, scrollTop
}

func (m harborModel) legacySessionEntryBounds(entries []sessionListEntry, bodyH int) (itemTop, itemBottom, preferredTop int, ok bool) {
	flatCount := 0
	for _, e := range entries {
		if !e.isHeader {
			flatCount++
		}
	}
	if flatCount == 0 {
		return 0, 0, 0, false
	}
	cursor := clampScroll(m.cursor, 0, flatCount-1)
	for _, e := range entries {
		if !e.isHeader && e.index == cursor {
			h := e.height
			top := e.top
			bottom := e.top + h
			pref := top
			if e.firstInGroup && bodyH >= h+1 {
				pref = top - 1
			}
			return top, bottom, pref, true
		}
	}
	return 0, 0, 0, false
}

func (m harborModel) legacyCurrentSessionScroll(g sessionGeometry, entries []sessionListEntry, totalLines int) int {
	maxScroll := max(0, totalLines-g.body)
	if m.mouseListScreen == m.screen && m.mouseListStart >= 0 {
		return clampScroll(m.mouseListStart, 0, maxScroll)
	}
	if hits, ok := m.hitCache.lookup(m.screen, m.width, m.height); ok {
		for _, hit := range hits {
			if !strings.HasPrefix(hit.ID, "session:") && !strings.HasPrefix(hit.ID, "toggle:") {
				continue
			}
			for _, e := range entries {
				if e.isHeader {
					continue
				}
				id := "session:" + e.view.ID
				if e.isToggle {
					id = "toggle:" + e.groupID
				}
				if id == hit.ID {
					return clampScroll(e.top-(hit.Y-g.top), 0, maxScroll)
				}
			}
		}
	}
	if m.mouseListStart > 0 {
		return clampScroll(m.mouseListStart, 0, maxScroll)
	}
	_, _, scrollTop := m.legacySessionListPlan(g)
	return scrollTop
}

func (m *harborModel) legacyMoveSessionCursorWithScroll(delta int) {
	g := m.sessionGeometry()
	entries, totalLines, _ := m.legacySessionListPlan(g)
	currentScroll := m.legacyCurrentSessionScroll(g, entries, totalLines)

	oldID := m.searchSelectedID()
	m.selectionMissing = false
	m.moveSessionCursor(delta)
	if m.searchSelectedID() != oldID {
		m.detailScroll = 0
	}

	g = m.sessionGeometry()
	entries, totalLines, _ = m.legacySessionListPlan(g)
	maxScroll := max(0, totalLines-g.body)
	itemTop, itemBottom, preferredTop, ok := m.legacySessionEntryBounds(entries, g.body)
	if !ok {
		m.mouseListStart = 0
		m.mouseListScreen = ""
		return
	}
	clampedCurrent := clampScroll(currentScroll, 0, maxScroll)
	nextScroll := clampedCurrent
	if preferredTop < nextScroll {
		nextScroll = preferredTop
	} else if itemBottom > nextScroll+g.body {
		if g.body < itemBottom-itemTop {
			nextScroll = itemTop
		} else {
			nextScroll = itemBottom - g.body
		}
	}
	nextScroll = clampScroll(nextScroll, 0, maxScroll)
	if nextScroll != clampedCurrent && g.row == 2 && g.body >= g.row {
		for _, entry := range entries {
			if entry.height == 2 && entry.top+1 == nextScroll && itemBottom <= entry.top+g.body {
				nextScroll = entry.top
				break
			}
		}
	}
	m.mouseListStart = nextScroll
	m.mouseListScreen = m.screen
}

// The full materialization is kept for pre-existing diagnostic tests. The
// actual application only materializes visible entries.
func (m harborModel) sessionListPlan(g sessionGeometry) ([]sessionListEntry, int, int) {
	i := newSessionListIndex(m.sessionDisplayGroups(), m.cursor, g.row)
	var es []sessionListEntry
	for j := 0; j < i.slots; j++ {
		es = append(es, i.entry(j))
	}
	return es, i.total, i.scroll(m, g)
}

func (m harborModel) sessionEntryBounds(es []sessionListEntry, body int) (int, int, int, bool) {
	return m.legacySessionEntryBounds(es, body)
}

func (m harborModel) sessionSuffixes(entries []sessionListEntry) map[string]string {
	groups := make(map[string][]sessionView)
	for _, entry := range entries {
		if !entry.isHeader && !entry.isToggle {
			name := cleanUI(entry.view.Name)
			groups[name] = append(groups[name], entry.view)
		}
	}
	result := make(map[string]string)
	for _, group := range groups {
		if len(group) < 2 {
			continue
		}
		counts := map[string]int{}
		for _, view := range group {
			counts[sessionProjectShort(view.WorkingDirectory)]++
			counts["profile:"+m.profileShortLabel(view.Profile)]++
		}
		for _, view := range group {
			project := sessionProjectShort(view.WorkingDirectory)
			profile := m.profileShortLabel(view.Profile)
			choice := ""
			if counts[project] == 1 {
				choice = project
			}
			if !view.External && counts["profile:"+profile] == 1 && (choice == "" || ansi.StringWidth(profile) < ansi.StringWidth(choice)) {
				choice = profile
			}
			if choice == "" {
				for length := 1; length <= len(view.ID); length++ {
					token := view.ID[len(view.ID)-length:]
					matches := 0
					for _, other := range group {
						if strings.HasSuffix(other.ID, token) {
							matches++
						}
					}
					if matches == 1 {
						choice = token
						break
					}
				}
			}
			result[view.ID] = " · " + cleanUI(choice)
		}
	}
	return result
}
