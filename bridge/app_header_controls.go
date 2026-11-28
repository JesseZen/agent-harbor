package main

import (
	"reflect"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	winBackID  = "win:back"
	winCloseID = "win:close"
)

func renderWindowControlButton(glyph string, hovered, flushRight bool) string {
	label := " " + glyph + " "
	if flushRight {
		label = " " + glyph
	}
	if colorOff() && hovered {
		if flushRight {
			label = ">" + glyph
		} else {
			label = "[" + glyph + "]"
		}
	}
	style := fg("muted")
	if hovered {
		style = fg("text").Bold(true).Background(lipgloss.Color(harborPalette["selBg"]))
	}
	return paint(style, label)
}

// stampWindowControls places top-right Back (subpages only) and Close targets on
// row 0 without adding a chrome line or nested border. Close aligns vertically
// with the right-edge scroll rail (column Width-1).
func stampWindowControls(p uiPage, showBack bool, hover string) uiPage {
	if p.tooSmall || len(p.Lines) == 0 || p.Height < 4 || p.Width < 14 {
		return p
	}
	rowW := max(1, p.Width-1)
	backGlyph, closeGlyph, ellipsis := "←", "✕", "…"
	if asciiUI() {
		backGlyph, closeGlyph, ellipsis = "<", "x", "."
	}
	if rowW < 15 {
		showBack = false
	}
	closeBtn := renderWindowControlButton(closeGlyph, hover == winCloseID, true)
	controls := closeBtn
	controlsW := 2
	if showBack {
		backBtn := renderWindowControlButton(backGlyph, hover == winBackID, false)
		controls = backBtn + " " + closeBtn
		controlsW = 6
	}

	leftBudget := max(1, rowW-controlsW-2)
	left := ansi.Truncate(p.Lines[0], leftBudget, ellipsis)
	pad := strings.Repeat(" ", max(1, rowW-controlsW-ansi.StringWidth(left)))
	p.Lines = append([]string(nil), p.Lines...)
	p.Lines[0] = left + pad + controls

	hits := make([]uiRect, 0, len(p.Hits)+2)
	for _, r := range p.Hits {
		if r.ID != winBackID && r.ID != winCloseID {
			hits = append(hits, r)
		}
	}
	if showBack {
		hits = append(hits, uiRect{X: 1 + rowW - controlsW, Y: 0, W: 3, H: 1, ID: winBackID})
	}
	hits = append(hits, uiRect{X: 1 + rowW - 2, Y: 0, W: 2, H: 1, ID: winCloseID})
	p.Hits = hits
	return p
}

// Skip New session screens while feat/new-session-workbench is refactored on its
// own worktree; removing this guard later enables all New session routes at once.
func (m harborModel) isNewSessionScreen() bool {
	if strings.HasPrefix(m.screen, "new-") {
		return true
	}
	if m.screen == codexOptionsScreen && m.codexEditor.session == nil && m.codexEditor.defaults == nil {
		return true
	}
	if m.screen == agyOptionsScreen && m.agyEditor.session == nil {
		return true
	}
	if m.screen == "help" {
		if strings.HasPrefix(m.previous, "new-") {
			return true
		}
		if m.previous == codexOptionsScreen && m.codexEditor.session == nil && m.codexEditor.defaults == nil {
			return true
		}
		if m.previous == agyOptionsScreen && m.agyEditor.session == nil {
			return true
		}
	}
	return false
}

func (m harborModel) windowControlsSpec() (enabled, showBack bool) {
	if m.isNewSessionScreen() {
		return false, false
	}
	if m.servicePending {
		return true, false
	}
	switch m.screen {
	case "sessions":
		return true, m.archivedView
	case "extensions", "magpie", "remote-list", "accounts", "magpie-context-loading":
		return true, false
	case "busy", "magpie-busy", "accounts-resetting":
		return true, false
	case "accounts-busy":
		return true, m.accountWaiting != nil || m.agySwitchWaiting
	default:
		return true, true
	}
}

func (m harborModel) withWindowControls(p uiPage) uiPage {
	enabled, showBack := m.windowControlsSpec()
	if !enabled {
		return p
	}
	hover := m.rowHover
	if hover == "" && (m.uiHover == winBackID || m.uiHover == winCloseID) {
		hover = m.uiHover
	}
	return stampWindowControls(p, showBack, hover)
}

func (m harborModel) renderedPage() uiPage {
	if m.servicePending {
		p := secondaryDocument(m.width, m.height, "Working", "Waiting for the service. Repeated actions are disabled.", []uiAction{{ID: "secondary:ctrl+c", Key: "ctrl+c", Label: "Close Harbor"}}, "", 0)
		return m.withWindowControls(p)
	}
	if p, ok := m.additionalPage(); ok {
		return m.withWindowControls(p)
	}
	if m.screen == "confirm" || m.screen == "confirm-evidence" {
		return m.withWindowControls(m.reviewLayout())
	}
	if m.screen == "sessions" || m.screen == "sessions-more" {
		return m.withWindowControls(m.sessionsLayout())
	}
	// Historical model states use the same semantic page shell as live routes.
	if strings.HasPrefix(m.screen, "new-") && !m.formActive {
		copy := m
		copy.formActive = true
		if p, ok := copy.newSessionPage(); ok {
			return copy.withWindowControls(p)
		}
	}
	body := m.notice
	if strings.HasPrefix(m.screen, "new-") {
		body = m.newView() + "\n\n" + m.notice
	}
	p := secondaryDocument(m.width, m.height, "Harbor", body, []uiAction{{ID: "secondary:esc", Label: "Back", Key: "esc"}}, m.uiFocus, m.scroll)
	return m.withWindowControls(p)
}

func (m harborModel) closePopup() (tea.Model, tea.Cmd) {
	if m.accountWaiting != nil {
		m.accountWaiting.login.close()
	}
	if m.cancelRefresh != nil {
		m.cancelRefresh()
	}
	m.cancelRemoteTasks()
	return m, tea.Quit
}

func (m harborModel) hasUnsavedOptionsOnClose() bool {
	switch m.screen {
	case codexOptionsScreen:
		ed := m.codexEditor
		if ed.mode == "dirs" && !slices.Equal(ed.directoryDraft, ed.value.WritableDirs) {
			return true
		}
		if ed.session != nil {
			return !reflect.DeepEqual(ed.value, codexOptionsValue(ed.session.CodexOptions)) || ed.responsesFormat != ed.session.ResponsesFormat
		}
		if ed.defaults != nil {
			return !reflect.DeepEqual(ed.value, ed.defaults.Saved)
		}
	case agyOptionsScreen:
		ed := m.agyEditor
		if ed.mode == "dirs" && !slices.Equal(ed.directoryDraft, ed.value.AdditionalDirs) {
			return true
		}
		if ed.session != nil {
			return !reflect.DeepEqual(ed.value, agyOptionsValue(ed.session.AGYOptions))
		}
	}
	return false
}

func (m harborModel) handleWindowControlMouse(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	mouse, ok := msg.(tea.MouseMsg)
	if !ok || m.settings != nil {
		return m, nil, false
	}
	page := m.renderedPage()
	target := page.target(mouse.X, mouse.Y)
	if target != winBackID && target != winCloseID {
		if mouse.Action == tea.MouseActionPress && mouse.Button == tea.MouseButtonLeft {
			m.closeWarned = false
		}
		return m, nil, false
	}
	if mouse.Action == tea.MouseActionMotion {
		m.uiHover = ""
		return m, nil, true
	}
	if mouse.Action != tea.MouseActionPress || mouse.Button != tea.MouseButtonLeft {
		return m, nil, true
	}
	if target == winCloseID {
		if m.hasUnsavedOptionsOnClose() && !m.closeWarned {
			m.closeWarned = true
			m.notice = "Unsaved changes — press ^S to apply, or click close again to discard."
			return m, nil, true
		}
		next, cmd := m.closePopup()
		return next, cmd, true
	}

	// winBackID: step back one screen even if a search or inline field is focused.
	m.closeWarned = false
	if m.screen == "sessions" && m.archivedView {
		m.searchFocus = ""
		m.input.Blur()
		m.archivedView = false
		m.archivedFilter = ""
		m.selectionMissing = false
		m.mouseListScreen = ""
		m.restoreSearchSelection(m.sessionsReturnID)
		m.notice = ""
		return m, nil, true
	}
	if m.screen == "extensions-discover" && m.ext.discoverSearching {
		m.ext.discoverSearching = false
		m.input.Blur()
	}
	if m.screen == "magpie-filter" {
		m.input.Blur()
		m.screen = "magpie"
		return m, nil, true
	}
	if m.screen == "remote-add-check" && m.remote.wizard.editingField != "" {
		m.remote.wizard.editingField = ""
		m.remote.wizard.editInput.Blur()
	}
	next, cmd := m.updateFrame(uiKey("esc"))
	return next, cmd, true
}
