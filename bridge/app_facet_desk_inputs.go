package main

import tea "charm.land/bubbletea/v2"

func runFacetDesk() error {
	m := newHarborModel(appService)
	m.facets = newFacetDesk()
	m.screen = "facet-desk"
	m.releaseNoticeCheck = facetLoad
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
func (m harborModel) facetClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	d := m.facets
	if msg.Button != tea.MouseLeft || d.receiptOpen || d.review != nil || d.busy || d.editor != "" {
		return m, nil
	}
	w := m.width - 2
	x, y := msg.X-1, msg.Y
	compact := w < 78
	origin := 3
	h := max(2, m.height-9)
	pane := d.pane
	if compact {
		origin++
		h--
		if y == 3 {
			if x < 10 {
				d.pane = 0
			} else if x < 23 {
				d.pane = 1
			} else if x < 37 {
				d.pane = 2
			}
			return m, nil
		}
	} else {
		a := min(24, max(17, w/5))
		c := min(28, max(19, w/4))
		if x < a {
			pane = 0
		} else if x >= w-c {
			pane = 2
		} else {
			pane = 1
		}
	}
	if y < origin || y >= origin+h {
		return m, nil
	}
	d.pane = pane
	line := y - origin
	switch pane {
	case 0:
		opts := d.opts(m.sessions)
		entries := []int{}
		g := ""
		cur := 0
		for i, o := range opts {
			if o.kind != g {
				entries = append(entries, -1)
				g = o.kind
			}
			if i == d.rail {
				cur = len(entries)
			}
			entries = append(entries, i)
		}
		lo, hi := fdWindow(cur, len(entries), max(1, h-2))
		pos := lo + line - 2
		if pos >= lo && pos < hi && entries[pos] >= 0 {
			d.rail = entries[pos]
			d.apply(opts[d.rail])
			d.pane = 1
		}
	case 1:
		vis := d.list(m.sessions)
		lo, hi := fdWindow(facetClamp(d.at, len(vis)), len(vis), max(1, (h-2)/2))
		if line >= 2 {
			i := lo + (line-2)/2
			if i < hi {
				d.at = i
				if !compact {
					x -= min(24, max(17, w/5)) + 3
				}
				if x >= 2 && x <= 4 && (line-2)%2 == 0 {
					return m.facetKey(fdKey(" "))
				}
			}
		}
	case 2:
		bs := d.marked(m.sessions)
		lo, hi := fdWindow(facetClamp(d.tray, len(bs)), len(bs), max(1, (h-7)/2))
		if line >= 4 {
			i := lo + (line-4)/2
			if i < hi {
				d.tray = i
			}
		}
	}
	return m, nil
}
