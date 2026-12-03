package main

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"time"
)

func (m harborModel) connectionActions() []uiAction {
	a := []uiAction{{ID: "conn:b", Label: "Bind external", Key: "b"}, {ID: "conn:r", Label: "Refresh", Key: "r"}}
	rows := m.instanceRows()
	if len(rows) > 0 {
		r := rows[min(m.instanceCursor, len(rows)-1)]
		reason := ""
		if r.Health != instanceVerified {
			reason = managementFailure(r)
		}
		if r.ID == managedInstanceID && r.Kind == "managed" {
			a = append(a, uiAction{ID: "conn:v", Label: "Codex WebSocket", Key: "v", Primary: true})
		}
		a = append(a, uiAction{ID: "conn:enter", Label: "Manage selected providers", Key: "enter", Primary: true, Disabled: reason}, uiAction{ID: "conn:o", Label: "Models", Key: "o", Disabled: reason}, uiAction{ID: "conn:i", Label: "Details", Key: "i"})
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

	if m.notice != "" {
		for _, line := range strings.Split(ansi.Wrap(m.notice, max(1, m.width-2), ""), "\n") {
			p.line(documentLine(line))
		}
	}
	p.search(m.instanceFilter, "Search gateways", m.searchFocus == "magpie", m.input)
	if m.searchFocus == "magpie" {
		p.Hint = "Type search · ↵ list · Esc clear/back"
	}
	a := m.connectionActions()
	p.shortcuts(a[:2], m.uiFocus)
	p.line(paint(fg("section"), "Magpie instances"))
	rows := m.instanceRows()
	for i, r := range rows {
		id := "instance:" + r.ID
		p.listRow(id, "🐦", r.Name, r.Kind+" · "+r.Health, m.rowStyle(id, i == m.instanceCursor && m.searchFocus != "magpie" && !strings.HasPrefix(m.uiFocus, "nav:"), false))
	}
	if len(rows) == 0 {
		p.emptyState("No recorded instances.")
	}
	if len(rows) > 0 {
		r := rows[min(m.instanceCursor, len(rows)-1)]
		p.line(paint(fg("section"), "Selected instance · "+cleanUI(r.Name)))
		if r.ID == managedInstanceID && r.Kind == "managed" {
			p.field("conn:v", "", "Codex WebSocket", codexWebSocketSettingLabel(r), false, true)
		}
		p.field("", "🔌", "Address", r.Address, false, false)
		p.field("", "🧩", "Ownership", r.Kind, false, false)
		p.field("", "●", "Status", r.Health, false, false)
		if r.Detail != "" {
			p.line(r.Detail)
		}
		p.shortcuts(a[2:len(a)-4], m.uiFocus)

	}
	p.line(paint(fg("section"), "Harbor-managed gateway · "+managedInstanceID))

	p.shortcuts(a[len(a)-4:], m.uiFocus)
	p.Height = m.height
	if p.Hint == "" {
		p.Hint = "↑↓/jk select · " + tabHint + " · / search · PgUp/PgDn scroll"
	}
	if m.searchFocus == "magpie" {
		p.Actions = nil
	}
	return p.finish(m.scroll), true
}

func (m harborModel) connectionDocument() uiPage {
	p := newUIPage(m.width, 10000)
	p.line(paint(fg("brand"), "🐦 Harbor · Connections"))
	p.PinnedTop = 1
	if m.screen == "magpie-bind" {
		p.line("Bind an external running Magpie")
		p.search(m.input.Value(), "Gateway address", true, m.input)
		p.line(note("Harbor verifies identity and never starts or stops external gateways."))
	} else {
		for _, line := range strings.Split(m.magpieView(), "\n") {
			if strings.HasPrefix(line, keysMark) {
				continue
			}
			for _, wrapped := range strings.Split(ansi.Wrap(line, max(1, m.width-2), ""), "\n") {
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
	return p.withFooter(footer, m.height, m.scroll)
}
func (m harborModel) connectionActivate(id string) (tea.Model, tea.Cmd) {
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
		if m.screen == "magpie-confirm" && time.Since(m.reviewOpenedAt) < 200*time.Millisecond {
			return m, nil, true
		}
		if v.Button == tea.MouseButtonWheelDown {
			m.scroll++
			return m, nil, true
		}
		if v.Button == tea.MouseButtonWheelUp {
			m.scroll = max(0, m.scroll-1)
			return m, nil, true
		}
		p, _ := m.connectionPage()
		id := p.target(v.X, v.Y)
		if v.Action == tea.MouseActionMotion {
			m.uiHover = strings.TrimPrefix(id, "nav:")
			return m, nil, true
		}
		if v.Action == tea.MouseActionPress && v.Button == tea.MouseButtonLeft && id != "" {
			n, c := m.connectionActivate(id)
			return n, c, true
		}
		return m, nil, true
	case tea.KeyMsg:
		key := v.String()
		if m.screen == "magpie-busy" {
			return m, nil, true
		}
		if key == "ctrl+g" {
			m.notice = ""
			return m, nil, true
		}
		if m.screen != "magpie" && m.screen != "magpie-bind" && (key == "down" || key == "j" || key == "up" || key == "k") {
			if key == "down" || key == "j" {
				m.scroll++
			} else {
				m.scroll = max(0, m.scroll-1)
			}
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
			m.scroll += max(1, m.height/2)
			return m, nil, true
		}
		if key == "pgup" {
			m.scroll = max(0, m.scroll-max(1, m.height/2))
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
