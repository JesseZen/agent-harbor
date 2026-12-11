package main

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type secondaryRenameResult struct {
	generation uint64
	target     string
	err        error
}

func (m harborModel) secondaryContent() (string, string, []uiAction, bool) {
	back := uiAction{ID: "secondary:esc", Label: "Back", Key: "esc"}
	switch m.screen {
	case "new-project-loading":
		return "Preparing new session", "Loading project, client and connection choices.\nThe new session has not been created.", []uiAction{{ID: "secondary:esc", Label: "Cancel", Key: "esc"}}, true
	case "detail":
		body := "Selected session is unavailable. Return and select a session."
		actions := []uiAction{back}
		if s, ok := m.selected(); ok {
			body = m.details(s)
			if m.notice == codexOptionsSaved || m.notice == agyOptionsSaved || m.notice == sessionReconfiguredNotice || m.notice == claudeModelSavedNotice || m.notice == claudeOptionsSaved {
				body = cleanUI(m.notice) + "\n\n" + body
			}
			if canOpenSessionOptions(s) {
				if s.CLI == "codex" {
					actions = append(actions, uiAction{ID: "secondary:o", Label: "Codex options", Key: "o"})
				} else if s.CLI == agyClient {
					actions = append(actions, uiAction{ID: "secondary:o", Label: "Antigravity options", Key: "o"})
				} else if claudeMagpieSession(s.session) {
					actions = append(actions, uiAction{ID: "secondary:o", Label: "Change model", Key: "o"})
					if canEditClaudeOptions(s) {
						actions = append(actions, uiAction{ID: "secondary:L", Label: "Launch options", Key: "L"})
					}
				} else if canEditClaudeOptions(s) {
					actions = append(actions, uiAction{ID: "secondary:o", Label: "Claude options", Key: "o"})
				}
			}
			if claudeMagpieSession(s.session) && m.routeSessionID == s.ID && m.route.Reason != "" {
				actions = append(actions, uiAction{ID: "secondary:r", Label: "Recheck", Key: "r"})
			}
		}
		return "Session details", body, actions, true
	case "help":
		return "Keyboard help", m.helpView(), []uiAction{back}, true
	case "delete-history":
		return "Client history", historyRemovalExplanation, []uiAction{back}, true
	case "rename", "filter":
		title := "Rename session"
		label := "Name"
		if m.screen == "filter" {
			title = "Filter sessions"
			label = "Search"
		}
		entryWidth := m.width
		if m.width < 90 && m.width > 16 {
			entryWidth = m.width - 1
		}
		return title, textEntry(m.input, entryWidth, label) + "\n" + m.notice, []uiAction{{ID: "secondary:enter", Label: "Apply", Key: "enter", Primary: true}, {ID: "secondary:esc", Label: "Cancel", Key: "esc"}}, true
	case "error":
		if m.action == stopAndRemoveAction {
			back.Label = "Back to Sessions"
			return reviewActionLabel(m.action), m.reviewed.Name + "\n\n⚠ " + m.notice + "\nThe Harbor record was kept.", []uiAction{back}, true
		}
		actions := []uiAction{back, {ID: "secondary:r", Label: "Refresh", Key: "r", Primary: true}}
		if m.errorReturn == "magpie" && m.noticeCanStart {
			actions = append(actions, uiAction{ID: "secondary:s", Label: "Start managed", Key: "s"})
		}
		return "Action needs attention", m.notice + "\n\nNext: return to the target to review or edit it, or refresh its current state before trying again.", actions, true
	case "busy":
		if m.action == stopAndRemoveAction {
			return reviewActionLabel(m.action), m.reviewed.Name + "\n\nStopping…\nWaiting for the process to exit.", nil, true
		}
		target := m.reviewed.Name
		if target == "" {
			target = m.draft.Name
		}
		if target == "" {
			target = "selected session"
		}
		action := reviewActionLabel(m.action)
		if action == "" {
			action = "Inspect or open"
		}
		if m.creating {
			action = "Create session"
		}
		return "Working", action + " · " + target + "\n\nWaiting for the service. Repeated actions are disabled.\nThis operation cannot be cancelled here.", []uiAction{{ID: "secondary:ctrl+c", Key: "ctrl+c", Label: "Close Harbor"}}, true
	}
	return "", "", nil, false
}

func isPreboxedLine(s string) bool {
	plain := ansi.Strip(s)
	if len(plain) < 2 {
		return false
	}
	return (strings.HasPrefix(plain, "╭") && strings.HasSuffix(plain, "╮")) ||
		(strings.HasPrefix(plain, "╰") && strings.HasSuffix(plain, "╯")) ||
		(strings.HasPrefix(plain, "┌") && strings.HasSuffix(plain, "┐")) ||
		(strings.HasPrefix(plain, "├") && strings.HasSuffix(plain, "┤")) ||
		(strings.HasPrefix(plain, "└") && strings.HasSuffix(plain, "┘")) ||
		(strings.HasPrefix(plain, "│ ") && strings.HasSuffix(plain, " │"))
}

func splitBalancedANSILines(wrapped string) []string {
	parts := strings.Split(wrapped, "\n")
	if len(parts) <= 1 || !strings.Contains(wrapped, "\x1b[") {
		return parts
	}
	active := ""
	for i, part := range parts {
		prefix := active
		rest := part
		for len(rest) > 0 {
			idx := strings.Index(rest, "\x1b[")
			if idx < 0 {
				break
			}
			rest = rest[idx:]
			end := strings.IndexByte(rest, 'm')
			if end < 0 {
				break
			}
			seq := rest[:end+1]
			if seq == "\x1b[0m" || seq == "\x1b[m" {
				active = ""
			} else {
				active += seq
			}
			rest = rest[end+1:]
		}
		if prefix != "" {
			part = prefix + part
		}
		if active != "" {
			part += "\x1b[0m"
		}
		parts[i] = part
	}
	return parts
}

func secondaryBodyLineWidth(w int) int {
	lineW := max(1, w-2)
	if w < 90 && w > 16 {
		lineW = w - 3
	}
	return lineW
}

func secondaryViewportStep(w, h int, actions []uiAction, focus string) int {
	footer := newUIPage(w, h)
	footer.shortcuts(actions, focus)
	footer.Hint = scrollHint
	bar := footer.shortcutBar()
	if len(bar.Lines) >= h-1 {
		return 1
	}
	available := max(1, h-len(bar.Lines))
	return max(1, available-1)
}

func fitPreboxedLine(rawLine string, targetW int) string {
	curW := ansi.StringWidth(rawLine)
	if curW <= targetW || targetW < 4 {
		return rawLine
	}
	return ansi.Cut(rawLine, 0, targetW-2) + ansi.Cut(rawLine, curW-2, curW)
}

// Keep shortcuts below the scrollable document, including short windows.
func secondaryDocument(w, h int, title, body string, actions []uiAction, focus string, scroll int) uiPage {
	p := newUIPage(w, h)
	p.line(paint(fg("brand"), "⚓ Harbor › "+cleanUI(title)))
	p.PinnedTop = 1
	lineW := secondaryBodyLineWidth(w)
	ellipsis := "…"
	if asciiUI() {
		ellipsis = "."
	}
	var preboxedRows []int
	for _, rawLine := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if isPreboxedLine(rawLine) && ansi.StringWidth(rawLine) <= max(1, w-2) {
			preboxedRows = append(preboxedRows, len(p.Lines))
			p.line(documentLine(rawLine))
			continue
		}
		for _, line := range splitBalancedANSILines(ansi.Wrap(rawLine, lineW, "")) {
			if ansi.StringWidth(line) > lineW {
				line = ansi.Truncate(line, lineW, ellipsis)
			}
			p.line(documentLine(line))
		}
	}
	footer := newUIPage(w, h)
	footer.shortcuts(actions, focus)
	baseBar := footer.shortcutBar()
	if len(baseBar.Lines) < h-1 {
		available := max(1, h-len(baseBar.Lines))
		pinned := min(max(0, p.PinnedTop), min(len(p.Lines), max(0, available-1)))
		bodyAvail := max(1, available-pinned)
		if len(p.Lines)-pinned > bodyAvail {
			footer.Hint = scrollHint
			for _, rowIdx := range preboxedRows {
				if ansi.StringWidth(p.Lines[rowIdx]) > lineW {
					p.Lines[rowIdx] = fitPreboxedLine(p.Lines[rowIdx], lineW)
				}
			}
		}
	}
	return p.withViewportFooter(footer, h, scroll)
}
func (m harborModel) secondaryPage() (uiPage, bool) {
	title, body, actions, ok := m.secondaryContent()
	if !ok {
		return uiPage{}, false
	}
	return secondaryDocument(m.width, m.height, title, body, actions, m.uiFocus, m.scroll), true
}
func (m harborModel) secondaryPageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	// Rename owns its result envelope even if its page is no longer visible.
	if result, ok := msg.(secondaryRenameResult); ok {
		if m.screen != "busy" || m.action != "rename" || result.generation != m.generation || result.target != m.reviewed.ID {
			return m, nil, true
		}
		if result.err != nil && !errors.Is(result.err, errSessionLabelsPending) {
			m.screen = "rename"
			m.notice = result.err.Error()
			return m, nil, true
		}
		m.screen = "sessions"
		m.uiFocus = "list"
		if result.err == nil {
			m.notice = "Action completed"
		} else {
			m.notice = result.err.Error()
		}
		next, cmd := m.forceRefresh()
		return next, cmd, true
	}
	if _, delta, wheel := wheelDelta(msg); wheel {
		switch m.screen {
		case "new-project-loading", "detail", "help", "delete-history", "rename", "filter", "error", "busy":
			if m.screen != "busy" {
				m.scroll = clampScroll(m.scroll, delta, m.mousePageState().MaxScroll)
			}
			return m, nil, true
		}
		return m, nil, false
	}
	_, _, actions, ok := m.secondaryContent()
	if !ok {
		return m, nil, false
	}
	var key string
	switch v := msg.(type) {
	case tea.MouseMsg:
		event := toUIMouseEvent(v)
		if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
			id := m.cachedHitTarget(event.X, event.Y)
			m.uiFocus = id
			key = strings.TrimPrefix(id, "secondary:")
			if id == "" {
				return m, nil, true
			}
		} else {
			return m, nil, true
		}
	case tea.KeyPressMsg, tea.PasteMsg:
		key, _ = textInputKey(v)
		if m.screen == "rename" || m.screen == "filter" {
			if key != "enter" && key != "esc" && key != "ctrl+c" && key != "ctrl+g" && key != "tab" && key != "shift+tab" {
				m.uiFocus = ""
				var cmd tea.Cmd
				m.input, cmd = m.input.Update(v)
				return m, cmd, true
			}
		}
	default:
		return m, nil, false
	}
	if m.screen == "busy" {
		if key == "ctrl+c" {
			next, cmd := m.update(uiKey("ctrl+c"))
			return next, cmd, true
		}
		return m, nil, true
	}
	if key == "tab" || key == "shift+tab" {
		return m, nil, true
	}
	if key == "enter" && strings.HasPrefix(m.uiFocus, "secondary:") {
		key = strings.TrimPrefix(m.uiFocus, "secondary:")
	}
	if m.screen == "detail" && key == "r" {
		if selected, ok := m.selected(); ok && claudeMagpieSession(selected.session) {
			return m, m.checkClaudeDetailsGateway(selected), true
		}
	}
	if m.screen == "detail" && key == "L" {
		if s, ok := m.selected(); ok && canEditClaudeOptions(s) {
			m.openClaudeOptions(&s, "detail")
		}
		return m, nil, true
	}
	if m.screen == "detail" && key == "o" {
		if selected, ok := m.selected(); ok && canOpenSessionOptions(selected) {
			cmd := m.openSessionOptions(selected, "detail")
			return m, cmd, true
		}
		return m, nil, true
	}
	if key == "down" || key == "j" || key == "up" || key == "k" || key == "pgdown" || key == "pgup" {
		page, _ := m.secondaryPage()
		step := secondaryViewportStep(m.width, m.height, actions, m.uiFocus)
		delta := 1
		switch key {
		case "up", "k":
			delta = -1
		case "pgdown":
			delta = step
		case "pgup":
			delta = -step
		}
		m.scroll = clampScroll(m.scroll, delta, page.MaxScroll)
		return m, nil, true
	}
	if m.screen == "rename" && key == "enter" {
		name := m.input.Value()
		if strings.TrimSpace(name) == "" {
			m.notice = "Enter a non-empty session name."
			return m, nil, true
		}
		target := sessionView{session: m.reviewed}
		if m.reviewedObservation != nil {
			target.Runtime = *m.reviewedObservation
		}
		m.generation++
		generation := m.generation
		m.action = "rename"
		m.screen = "busy"
		return m, func() tea.Msg {
			return secondaryRenameResult{generation, target.ID, m.service.RenameObserved(target, name)}
		}, true
	}
	// Legacy service/navigation semantics remain authoritative.
	k := uiKey(key)
	next, cmd := m.update(k)
	n := next.(harborModel)
	if n.screen == "sessions" && m.screen != "sessions" {
		n.uiFocus = "list"
	}
	return n, cmd, true
}

func (m onboardingModel) secondaryActions() []uiAction {
	if m.busy {
		return nil
	}
	if m.help {
		return []uiAction{{ID: "onboard:esc", Label: "Back", Key: "esc"}}
	}
	return []uiAction{
		{ID: "onboard:r", Label: "Refresh", Key: "r", Primary: true},
		{ID: "onboard:esc", Label: "Cancel", Key: "esc"},
		{ID: "onboard:?", Label: "Help", Key: "?"},
	}
}
func (m onboardingModel) secondaryPage() uiPage {
	w, h := m.width, m.height
	if w == 0 {
		w = 80
	}
	if h == 0 {
		h = 24
	}
	title := "Dependency checks"
	body := "Herdr: " + m.report.Herdr + "\nMagpie: " + m.report.Magpie
	if m.report.Codex != "" {
		body += "\nCodex: " + m.report.Codex
	}
	if m.report.Antigravity != "" {
		body += "\nAntigravity: " + m.report.Antigravity
	}
	if m.report.Claude != "" {
		body += "\nClaude Code: " + m.report.Claude
	}
	body += "\n\nHerdr 0.9.5 is required to open the workspace. AI CLIs are managed inside Harbor under CLI clients."
	if m.help {
		title = "Keyboard help"
		rows := []helpRow{
			{"r", "Refresh checks and open the workspace when Herdr is ready"},
			{"Esc / q", "Exit"},
			{"^D / ^U", "Scroll"},
		}
		body = renderHelp(w, []helpSection{{"Dependencies", rows}})
	}
	if m.busy {
		body += "\n\nChecking dependencies…"
	}
	if m.notice != "" {
		body += "\n⚠ " + m.notice
	}
	return secondaryDocument(w, h, title, body, m.secondaryActions(), m.focus, m.scroll)
}

func (m onboardingModel) secondaryInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	key := ""
	switch v := msg.(type) {
	case tea.MouseMsg:
		event := toUIMouseEvent(v)
		if m.busy {
			return m, nil, true
		}
		if event.Kind == uiMouseWheel && event.Button == tea.MouseWheelDown {
			p := m.secondaryPage()
			m.scroll = clampScroll(m.scroll, 1, p.MaxScroll)
			return m, nil, true
		}
		if event.Kind == uiMouseWheel && event.Button == tea.MouseWheelUp {
			p := m.secondaryPage()
			m.scroll = clampScroll(m.scroll, -1, p.MaxScroll)
			return m, nil, true
		}
		if event.Kind != uiMouseClick || event.Button != tea.MouseLeft {
			return m, nil, true
		}
		id := m.secondaryPage().target(event.X, event.Y)
		if !strings.HasPrefix(id, "onboard:") {
			return m, nil, true
		}
		key = strings.TrimPrefix(id, "onboard:")
	case tea.KeyPressMsg:
		if !m.busy {
			switch v.String() {
			case "down", "j", "up", "k", "pgdown", "pgup", "ctrl+d", "ctrl+u":
				p := m.secondaryPage()
				step := secondaryViewportStep(p.Width, p.Height, m.secondaryActions(), m.focus)
				delta := 1
				switch v.String() {
				case "up", "k":
					delta = -1
				case "pgdown", "ctrl+d":
					delta = step
				case "pgup", "ctrl+u":
					delta = -step
				}
				m.scroll = clampScroll(m.scroll, delta, p.MaxScroll)
				return m, nil, true
			}
		} else if v.String() == "down" || v.String() == "up" || v.String() == "j" || v.String() == "k" {
			return m, nil, true
		}
		if v.String() == "tab" || v.String() == "shift+tab" {
			m.focus = ""
			return m, nil, true
		}
	default:
		return m, nil, false
	}
	if key == "" {
		return m, nil, false
	}
	// Clear focus while dispatching the equivalent key to avoid redispatch loops.
	focus := m.focus
	m.focus = ""
	k := uiKey(key)
	next, cmd := m.Update(k)
	n := next.(onboardingModel)
	n.focus = focus
	return n, cmd, true
}
