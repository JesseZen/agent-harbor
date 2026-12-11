package main

import tea "charm.land/bubbletea/v2"

func runFacetDesk() error {
	m := newHarborModel(appService)
	m.facets = newFacetDesk()
	m.facets.loading = true
	m.screen = "facet-desk"
	m.releaseNoticeCheck = m.facets.loadCmd()
	defer m.cancelRefresh()
	p, close := newCoalescedTeaProgram(m)
	defer close()
	_, err := p.Run()
	return err
}
func fdKey(s string) tea.KeyPressMsg {
	switch s {
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	}
	r := []rune(s)
	if len(r) > 0 {
		return tea.KeyPressMsg{Code: r[0], Text: s}
	}
	return tea.KeyPressMsg{}
}
func (m harborModel) facetWheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	if m.facetFinderActive() {
		m.facets.discardFinder("Drag canceled · viewport changed")
		return m, nil
	}
	if m.facets.editor != "" || m.facets.busy {
		return m, nil
	}
	switch msg.Button {
	case tea.MouseWheelUp:
		return m.facetKey(fdKey("up"))
	case tea.MouseWheelDown:
		return m.facetKey(fdKey("down"))
	}
	return m, nil
}
func (m harborModel) openFacetDesk() (tea.Model, tea.Cmd) {
	if m.facets == nil {
		m.facets = newFacetDesk()
		if m.archivedView {
			m.facets.status = "Archived"
		}
	}
	m.screen = "facet-desk"
	m.facets.loading = true
	return m, m.facets.loadCmd()
}
func (m harborModel) facetClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	d := m.facets
	if d.batch.finder != nil {
		d.discardFinder("Drag canceled · new pointer press")
	}
	if msg.Button != tea.MouseLeft || d.receiptOpen || d.review != nil || d.busy || d.editor != "" || d.previewOpen {
		return m, nil
	}
	if d.dialog.mode != "" {
		var items []workbenchPick
		switch d.dialog.mode {
		case "rules":
			items = d.ruleEntries(m.sessions)
		case "folders":
			items = d.foldersFor(m.sessions)
		case "journal":
			items = d.journalEntries(m.sessions)
		}
		g := m.workbenchGeometry()
		lo, hi := fdWindow(d.dialog.at, len(items), max(1, g.h-3-9))
		at := lo + msg.Y - 6
		if at >= lo && at < hi {
			d.dialog.at = at
		}
		return m, nil
	}
	g := m.workbenchGeometry()
	x, y := msg.X-1, msg.Y
	pane := d.pane
	if g.compact {
		if y == 3 {
			switch {
			case x >= 0 && x < 12:
				d.pane = 0
			case x < 25:
				d.pane = 1
			case x < 36:
				d.pane = 2
			}
			return m, nil
		}
	} else {
		switch {
		case x < g.a:
			pane = 0
		case x >= g.w-g.c:
			pane = 2
		default:
			pane = 1
		}
	}
	if y < g.origin || y >= g.origin+g.body {
		return m, nil
	}
	prev := d.pane
	d.pane = pane
	line := y - g.origin
	switch pane {
	case 0:
		opts := d.opts(m.sessions)
		entries := []int{}
		group := ""
		cursor := 0
		for i, o := range opts {
			if o.kind != group {
				entries = append(entries, -1)
				group = o.kind
			}
			if i == d.rail {
				cursor = len(entries)
			}
			entries = append(entries, i)
		}
		lo, hi := fdWindow(cursor, len(entries), max(1, g.body-2))
		at := lo + line - 2
		if at >= lo && at < hi && entries[at] >= 0 {
			d.rail = entries[at]
			d.apply(opts[d.rail])
			d.pane = 1
		}
	case 1:
		vis := d.present(d.list(m.sessions))
		if d.isBatchLayout() {
			hit := m.facetRowTarget(vis, msg.X, msg.Y)
			if d.batch.enabled && hit.at >= 0 {
				d.newFinderGesture(vis, hit, g, msg)
				return m, nil
			}
			return m.facetBatchClick(vis, hit, msg.Mod)
		}
		rows, cur := d.listLines(vis)
		lo, hi := fdWindow(cur, len(rows), max(1, g.body-2))
		at := lo + line - 2
		if at >= lo && at < hi && rows[at].row >= 0 {
			d.at = rows[at].row
			d.focusID = vis[d.at].ID
			if !g.compact {
				x -= g.a + 3
			}
			if x >= 2 && x <= 4 && (at == 0 || rows[at-1].row != rows[at].row) {
				return m.facetKey(fdKey(" "))
			}
		}
	case 2:
		if d.isBatchLayout() && !d.batch.enabled {
			return m, nil
		}
		if !g.compact && prev != 2 && (d.layout == workbenchLayoutLens || d.layout == workbenchLayoutInbox || d.layout == workbenchLayoutJournal || d.previewWanted()) {
			return m, nil
		}
		b := d.marked(m.sessions)
		lo, hi := fdWindow(facetClamp(d.tray, len(b)), len(b), max(1, (g.body-7)/2))
		at := lo + (line-4)/2
		if line >= 4 && at < hi {
			d.tray = at
		}
	}
	return m, nil
}
