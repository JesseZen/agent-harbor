package main

import (
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// uiReadOnlyKV renders a clean aligned read-only key-value row without legacy
// p.field cursor/background chrome or decorative icons, reserving a 1-cell
// breathing gap before any right-edge scroll rail on narrow (< 90 col) pages.
func uiReadOnlyKV(p *uiPage, label, value string, col int) {
	uiReadOnlyKVRole(p, label, value, col, "value")
}

func uiReadOnlyKVRole(p *uiPage, label, value string, col int, role string) {
	lineW := uiNarrowSafeWidth(p.Width)
	ellipsis := uiColumnEllipsis()
	key := cleanUI(label)
	if col <= 0 {
		col = p.controlColumn()
	}
	targetCol := min(col, max(8, lineW*52/100))
	gap := 2
	if lineW < 28 {
		gap = 1
	}
	maxKey := max(1, targetCol-gap)
	key = ansi.Truncate(key, maxKey, ellipsis)
	pad := strings.Repeat(" ", max(gap, targetCol-ansi.StringWidth(key)))
	prefix := key + pad
	avail := max(1, lineW-ansi.StringWidth(prefix))
	val := ansi.Truncate(cleanUI(value), avail, ellipsis)
	p.line(paint(fg("muted"), prefix) + paint(fg(role), val))
}

// uiNarrowGroupBand renders a groupBand sized to uiNarrowSafeWidth so narrow
// (< 90 col) scrollable pages keep a 1-cell breathing gap before scrollRail.
func uiNarrowGroupBand(p *uiPage, title, meta string) {
	lineW := uiNarrowSafeWidth(p.Width)
	scratch := newUIPage(lineW+2, 1)
	scratch.groupBand(title, meta)
	if len(scratch.Lines) > 0 {
		p.line(scratch.Lines[0])
	}
}

// uiNarrowSearch renders a search/input box sized to uiNarrowSafeWidth so its
// right border never touches a scrollRail on narrow (< 90 col) pages.
func uiNarrowSearch(p *uiPage, value, placeholder string, focused bool, inputs ...textinput.Model) {
	lineW := uiNarrowSafeWidth(p.Width)
	scratch := newUIPage(lineW+4, 4)
	scratch.Width = lineW + 2
	scratch.search(value, placeholder, focused, inputs...)
	y := len(p.Lines)
	for _, line := range scratch.Lines {
		p.line(line)
	}
	p.hit("search", 1, y, lineW, 3)
}

// uiWrapRoleLines wraps text within uiNarrowSafeWidth and paints each line with
// the requested semantic role, preserving ASCII fallback and scrollRail gap.
func uiWrapRoleLines(p *uiPage, text, role string) {
	cleaned := cleanUI(text)
	if strings.TrimSpace(cleaned) == "" {
		return
	}
	lineW := uiNarrowSafeWidth(p.Width)
	ellipsis := uiColumnEllipsis()
	for _, line := range strings.Split(ansi.Wrap(cleaned, lineW, ""), "\n") {
		if line == "" {
			continue
		}
		if ansi.StringWidth(line) > lineW {
			line = ansi.Truncate(line, lineW, ellipsis)
		}
		p.line(paint(fg(role), line))
	}
}

func magpieStatusGlyph(health string) string {
	switch strings.ToLower(strings.TrimSpace(health)) {
	case instanceVerified, "online", "ready":
		if asciiUI() {
			return "*"
		}
		return "●"
	case "offline", "unreachable", "failed", "error", "mismatch":
		return "!"
	default:
		if asciiUI() {
			return "o"
		}
		return "○"
	}
}

func (m harborModel) connectionActions() []uiAction {
	raceAction := uiAction{ID: "conn:R", Label: "Race (Web)", Key: "R"}
	if m.race.openingWeb {
		raceAction.Disabled = "Opening Model Race in browser…"
	}
	a := []uiAction{raceAction, {ID: "conn:b", Label: "Bind external", Key: "b"}, {ID: "conn:r", Label: "Refresh", Key: "r"}}
	rows := m.instanceRows()
	if len(rows) > 0 {
		r := rows[min(m.instanceCursor, len(rows)-1)]
		reason := ""
		if r.Health != instanceVerified {
			reason = managementFailure(r)
		}
		manage := uiAction{ID: "conn:enter", Label: "Manage selected providers", Key: "enter", Primary: true, Disabled: reason}
		if r.ID == managedInstanceID && r.Kind == "managed" {
			if m.width < 50 {
				manage.Label = "Manage"
			}
			a = append([]uiAction{manage, {ID: "conn:v", Label: "Codex WebSocket", Key: "v", Primary: true}}, a...)
		} else {
			a = append(a, manage)
		}
		a = append(a, uiAction{ID: "conn:o", Label: "Models", Key: "o", Disabled: reason}, uiAction{ID: "conn:i", Label: "Details", Key: "i"})
	}
	if m.race.webAccess != nil {
		a = append(a, uiAction{ID: "race-access:dismiss", Label: "Dismiss link", Key: "esc"})
	}
	return append(a, uiAction{ID: "conn:s", Label: "Start Harbor-managed", Key: "s"}, uiAction{ID: "conn:x", Label: "Stop Harbor-managed", Key: "x"}, uiAction{ID: "conn:w", Label: "Harbor-managed web", Key: "w"}, uiAction{ID: "conn:m", Label: "Remote machines", Key: "m"})
}

func (m harborModel) connectionPage() (uiPage, bool) {
	if !strings.HasPrefix(m.screen, "magpie") {
		return uiPage{}, false
	}
	if m.screen != "magpie" {
		return m.connectionDocument(), true
	}
	p := newUIPage(m.width, 10000)
	p.line(paint(fg("brand"), "🐦 Harbor · Connections"))
	p.PinnedTop = 1
	p.tabs("magpie", m.uiHover, m.uiFocus)
	p.connectionsSubBar("magpie", m.uiHover)
	m.raceWebAccessPanel(&p)

	if m.notice != "" {
		lineW := uiNarrowSafeWidth(m.width)
		ellipsis := uiColumnEllipsis()
		for _, line := range strings.Split(ansi.Wrap(cleanUI(m.notice), lineW, ""), "\n") {
			if ansi.StringWidth(line) > lineW {
				line = ansi.Truncate(line, lineW, ellipsis)
			}
			p.line(documentLine(line))
		}
	}
	uiNarrowSearch(&p, m.instanceFilter, "Search gateways", m.searchFocus == "magpie", m.input)

	rows := m.instanceRows()
	uiNarrowGroupBand(&p, "Magpie instances", strconv.Itoa(len(rows)))
	if len(rows) == 0 {
		p.emptyState("No recorded instances.")
	} else {
		lineW := uiListLineWidth(p.Width)
		items := make([]uiListItem, len(rows))
		for i, r := range rows {
			id := "instance:" + r.ID
			val := orUnknown(r.Health)
			if r.Kind != "" {
				val = r.Kind + " · " + val
			}
			isCur := i == m.instanceCursor && m.searchFocus != "magpie" && !strings.HasPrefix(m.uiFocus, "nav:")
			label := r.Name
			if r.Kind == "external" && r.Name == instanceName(r.Kind, r.Address) {
				label = r.Address
			}
			items[i] = uiListItem{
				ID:    id,
				Icon:  magpieStatusGlyph(r.Health),
				Label: label,
				Value: val,
				Row:   m.rowStyle(id, isCur, false),
			}
		}
		col := uiListAutoColumn(items, 4, lineW)
		for _, it := range items {
			y := len(p.Lines)
			p.line(renderUIListRow(it, 1, col, lineW, m.instanceFilter))
			p.hit(it.ID, 1, y, lineW, 1)
		}

		sel := rows[min(m.instanceCursor, len(rows)-1)]
		showAddress := sel.Kind != "external" || sel.Name != instanceName(sel.Kind, sel.Address)
		managed := sel.ID == managedInstanceID && sel.Kind == "managed"
		if managed || showAddress || sel.Detail != "" {
			uiNarrowGroupBand(&p, "Selected instance", "")
		}
		if managed {
			p.FieldColumn = 19
			p.controlRow(uiControlRow{
				ID: "conn:v", Label: "Codex WebSocket", Value: codexWebSocketSettingLabel(sel),
				ActivePane: true, Hovered: m.uiHover == "conn:v",
			})
			p.FieldColumn = 0
		}
		if showAddress {
			uiReadOnlyKV(&p, "Address", orUnknown(sel.Address), 14)
		}
		if sel.Detail != "" {
			uiWrapRoleLines(&p, sel.Detail, "muted")
		}
	}

	footer := newUIPage(m.width, m.height)
	if m.searchFocus == "magpie" {
		footer.Hint = "Type search · ↵ list · Esc clear/back"
	} else {
		footer.shortcuts(m.connectionActions(), m.uiFocus)
		footer.Hint = "↑↓/jk select · " + tabHint + " · / search · PgUp/PgDn scroll"
	}
	return p.withViewportFooter(footer, m.height, m.scroll), true
}

func (m harborModel) connectionDocument() uiPage {
	p := newUIPage(m.width, 10000)
	p.line(paint(fg("brand"), "🐦 Harbor · Connections"))
	p.PinnedTop = 1
	lineW := uiNarrowSafeWidth(m.width)
	ellipsis := uiColumnEllipsis()
	if m.screen == "magpie-bind" {
		p.line("Bind an external running Magpie")
		uiNarrowSearch(&p, m.input.Value(), "Gateway address", true, m.input)
		uiWrapRoleLines(&p, note("Harbor verifies identity and never starts or stops external gateways."), "muted")
	} else {
		for _, line := range strings.Split(m.magpieView(), "\n") {
			if strings.HasPrefix(line, keysMark) {
				continue
			}
			for _, wrapped := range strings.Split(ansi.Wrap(line, lineW, ""), "\n") {
				if ansi.StringWidth(wrapped) > lineW {
					wrapped = ansi.Truncate(wrapped, lineW, ellipsis)
				}
				p.line(documentLine(wrapped))
			}
		}
	}
	footer := newUIPage(m.width, 10000)
	actions := []uiAction{}
	if m.screen != "magpie-busy" {
		actions = append(actions, uiAction{ID: "conn:esc", Label: "Cancel / Back", Key: "esc"})
		if m.screen == "magpie-confirm" || m.screen == "magpie-bind" || m.screen == "magpie-context" {
			actions = append(actions, uiAction{ID: "conn:enter", Label: "Confirm", Key: "enter", Primary: true})
		}
	}
	footer.shortcuts(actions, m.uiFocus)
	footer.Hint = scrollHint
	return p.withViewportFooter(footer, m.height, m.scroll)
}
func (m harborModel) connectionActivate(id string) (tea.Model, tea.Cmd) {
	if id == "race-access:dismiss" {
		m.dismissRaceWebAccess()
		return m, nil
	}
	if strings.HasPrefix(id, "nav:") {
		return m.activateSessions(id)
	}
	if id == "conn-sub:magpie" {
		return m, nil
	}
	if id == "conn-sub:remote" || id == "conn:m" {
		cmd := m.openRemoteMachines()
		return m, cmd
	}
	if strings.HasPrefix(id, "instance:") {
		for i, r := range m.instanceRows() {
			if r.ID == strings.TrimPrefix(id, "instance:") {
				if m.instanceCursor == i && m.searchFocus != "magpie" {
					return m.connectionActivate("conn:enter")
				}
				m.instanceCursor = i
				m.searchFocus = ""
				m.input.Blur()
				break
			}
		}
		return m, nil
	}
	if id == "search" && m.screen == "magpie-bind" {
		m.input.Focus()
		return m, nil
	}
	if id == "search" {
		m.searchFocus = "magpie"
		m.input.SetValue(m.instanceFilter)
		m.input.Focus()
		return m, nil
	}
	key := strings.TrimPrefix(id, "conn:")
	if key == "i" {
		m.screen = "magpie-detail"
		m.scroll = 0
		return m, nil
	}
	if m.screen == "magpie" {
		for _, a := range m.connectionActions() {
			if a.ID == id && a.Disabled != "" {
				m.notice = a.Disabled
				return m, nil
			}
		}
	}
	if key == "R" && m.screen == "magpie" {
		return m.openModelRaceWeb("")
	}
	if key == "v" && m.screen == "magpie" {
		rows := m.instanceRows()
		if len(rows) == 0 {
			return m, nil
		}
		r := rows[min(m.instanceCursor, len(rows)-1)]
		if r.ID != managedInstanceID || r.Kind != "managed" {
			return m, nil
		}
		action := "codex-websocket-on"
		if r.CodexCallerWebSocket {
			action = "codex-websocket-off"
		}
		m.screen = "magpie-busy"
		return m, func() tea.Msg { return appMagpieDone{m.service.Magpie(action, r.ID)} }
	}
	if key == "o" {
		rows := m.instanceRows()
		if len(rows) == 0 {
			m.notice = "No instance selected. Bind a running gateway or start a managed one."
			return m, nil
		}
		return m.openModelRaceModels(rows[min(m.instanceCursor, len(rows)-1)])
	}
	if key == "b" {
		m.uiFocus = ""
	}
	return m.updateMagpie(uiKey(key))
}
func (m harborModel) connectionPageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if !strings.HasPrefix(m.screen, "magpie") {
		return m, nil, false
	}
	switch v := msg.(type) {
	case tea.MouseMsg:
		mouse := toUIMouseEvent(v)
		if m.screen == "magpie-confirm" && time.Since(m.reviewOpenedAt) < 200*time.Millisecond {
			return m, nil, true
		}
		if _, delta, wheel := wheelDelta(v); wheel {
			m.scroll = clampScroll(m.scroll, delta, m.mousePageState().MaxScroll)
			return m, nil, true
		}
		if mouse.Kind == uiMouseClick && mouse.Button == tea.MouseLeft {
			id := m.cachedHitTarget(mouse.X, mouse.Y)
			if id != "" {
				n, c := m.connectionActivate(id)
				return n, c, true
			}
		}
		return m, nil, true
	case tea.KeyPressMsg, tea.PasteMsg:
		key, _ := textInputKey(v)
		if m.screen == "magpie-busy" {
			return m, nil, true
		}
		if key == "ctrl+g" {
			m.notice = ""
			return m, nil, true
		}
		if m.screen != "magpie" && m.screen != "magpie-bind" && (key == "down" || key == "j" || key == "up" || key == "k") {
			p, _ := m.connectionPage()
			delta := -1
			if key == "down" || key == "j" {
				delta = 1
			}
			m.scroll = clampScroll(m.scroll, delta, p.MaxScroll)
			return m, nil, true
		}
		if m.screen == "magpie-confirm" && key == "enter" && time.Since(m.reviewOpenedAt) < 200*time.Millisecond {
			return m, nil, true
		}
		if m.screen == "magpie-busy" {
			return m, nil, true
		}
		if m.screen == "magpie" && m.searchFocus == "magpie" {
			if key == "enter" {
				m.searchFocus = ""
				m.input.Blur()
				return m, nil, true
			}
			n, c, handled := m.updateSearch(msg)
			if handled {
				return n, c, true
			}
			return m, nil, true
		}
		// Text fields own ordinary characters, including global help/quit keys.
		if m.screen == "magpie-filter" {
			if key == "esc" || key == "enter" {
				m.screen = "magpie"
				return m, nil, true
			}
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(v)
			return m, cmd, true
		}
		if (m.screen == "magpie-bind" || m.screen == "magpie-filter") && key != "enter" && key != "esc" {
			m.uiFocus = "search"
			n, c := m.updateMagpie(v)
			return n, c, true
		}
		if key == "?" || key == "q" {
			n, c := m.update(msg)
			return n, c, true
		}
		if key == "pgdown" {
			p, _ := m.connectionPage()
			m.scroll = clampScroll(m.scroll, max(1, m.height/2), p.MaxScroll)
			return m, nil, true
		}
		if key == "pgup" {
			p, _ := m.connectionPage()
			m.scroll = clampScroll(m.scroll, -max(1, m.height/2), p.MaxScroll)
			return m, nil, true
		}
		if key == "enter" && m.screen == "magpie-bind" && m.uiFocus == "search" {
			m.uiFocus = ""
		}
		if key == "enter" && m.uiFocus != "" && m.screen != "magpie-confirm" {
			n, c := m.connectionActivate(m.uiFocus)
			return n, c, true
		}
		if key == "/" && m.screen == "magpie" {
			n, c := m.connectionActivate("search")
			return n, c, true
		}
		if m.screen == "magpie" && (key == "up" || key == "down" || key == "j" || key == "k") {
			m.uiFocus = ""
			n, c := m.updateMagpie(v)
			n = n.(harborModel).connectionRevealSelected()
			return n, c, true
		}
		if m.screen == "magpie" {
			for _, a := range m.connectionActions() {
				if a.Key == key {
					n, c := m.connectionActivate(a.ID)
					return n, c, true
				}
			}
		}
		n, c := m.updateMagpie(v)
		return n, c, true
	}
	return m, nil, false
}

func codexWebSocketSettingLabel(r instanceReport) string {
	value := "Off"
	if r.CodexCallerWebSocket {
		value = "On"
	}
	if r.Health == instanceVerified {
		switch running := r.Probe.CodexCallerWebSocket; {
		case running == nil && r.CodexCallerWebSocket:
			return value + " · old build"
		case running != nil && *running != r.CodexCallerWebSocket:
			return value + " next start"
		}
	}
	return value
}

// Keep keyboard selection visible without making scrolling change the target.
func (m harborModel) connectionRevealSelected() harborModel {
	rows := m.instanceRows()
	if len(rows) == 0 {
		return m
	}
	h, s := m.height, m.scroll
	m.height = 10000
	m.scroll = 0
	p, _ := m.connectionPage()
	m.height = h
	m.scroll = s
	id := "instance:" + rows[min(m.instanceCursor, len(rows)-1)].ID
	for _, r := range p.focusHits() {
		if r.ID == id {
			if r.Y-p.PinnedTop < m.scroll {
				m.scroll = max(0, r.Y-p.PinnedTop)
			}
			if r.Y >= m.scroll+max(1, m.height-m.connectionFooterHeight()) {
				m.scroll = r.Y - max(1, m.height-m.connectionFooterHeight()) + 1
			}
		}
	}
	return m
}

func (m harborModel) connectionFooterHeight() int {
	p := newUIPage(m.width, m.height)
	p.shortcuts(m.connectionActions(), m.uiFocus)
	p.Hint = "↑↓/jk select · " + tabHint + " · / search · PgUp/PgDn scroll"
	return len(p.shortcutBar().Lines)
}
