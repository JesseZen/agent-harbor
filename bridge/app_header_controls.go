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

func renderWindowControlButton(glyph string, isClose, hovered bool, width int) string {
	var label string
	if colorOff() {
		if width >= 5 {
			if hovered {
				label = "[>" + glyph + "<]"
			} else {
				label = "[ " + glyph + " ]"
			}
		} else {
			if hovered {
				label = ">" + glyph + "<"
			} else {
				label = "[" + glyph + "]"
			}
		}
		return label
	}
	if width >= 5 {
		label = "  " + glyph + "  "
	} else {
		label = " " + glyph + " "
	}
	var fgRole, bgRole string
	if isClose {
		fgRole = "text"
		bgRole = "closeBg"
		if hovered {
			bgRole = "closeHoverBg"
		}
	} else {
		fgRole = "text"
		bgRole = "border"
		if hovered {
			fgRole = "ink"
			bgRole = "brand"
		}
	}
	style := lipgloss.NewStyle().
		Foreground(lipgloss.Color(harborPalette[fgRole])).
		Background(lipgloss.Color(harborPalette[bgRole])).
		Bold(true)
	return paint(style, label)
}

// windowControlRow1Width returns how many columns on row 1 directly beneath a
// row-0 button are blank and safe for mobile touch tolerance. When row 1 has a
// right-edge scroll rail at column Width-1, that rail column is never included
// so clicking the top of the scrollbar cannot accidentally trigger Close.
func windowControlRow1Width(p uiPage, btnX, btnW int) int {
	if p.Height < 5 || len(p.Lines) < 2 {
		return 0
	}
	plain := ansi.Strip(p.Lines[1])
	rowW := max(1, p.Width-1)
	hasRightRail := false
	if ansi.StringWidth(plain) == rowW {
		trimmed := strings.TrimRight(plain, "│█|#")
		if ansi.StringWidth(plain)-ansi.StringWidth(trimmed) == 1 {
			hasRightRail = true
			plain = trimmed
		}
	}
	effW := btnW
	if hasRightRail && btnX+effW-1 == p.Width-1 {
		effW--
	}
	if effW <= 0 {
		return 0
	}
	for _, r := range p.Hits {
		if r.ID == winBackID || r.ID == winCloseID {
			continue
		}
		if r.Y <= 1 && 1 < r.Y+r.H && r.X < btnX+effW && btnX < r.X+r.W {
			return 0
		}
	}
	plain = strings.TrimRight(plain, " ")
	if 1+ansi.StringWidth(plain) > btnX {
		return 0
	}
	return effW
}

func appendWindowControlHits(hits []uiRect, p uiPage, btnX, btnW int, id string) []uiRect {
	row1W := windowControlRow1Width(p, btnX, btnW)
	if row1W == btnW {
		return append(hits, uiRect{X: btnX, Y: 0, W: btnW, H: 2, ID: id})
	}
	hits = append(hits, uiRect{X: btnX, Y: 0, W: btnW, H: 1, ID: id})
	if row1W > 0 {
		hits = append(hits, uiRect{X: btnX, Y: 1, W: row1W, H: 1, ID: id})
	}
	return hits
}

// stampWindowControls places seamless, high-contrast top-right Back (subpages
// only) and Close targets on row 0, flush with column Width-1, without adding a
// chrome line or nested border. When row 1 directly underneath a button is
// unoccupied by interactive hits, text, or a scroll rail, the hit target
// extends to row 1 for easier mobile touch input while remaining visually
// unchanged.
func stampWindowControls(p uiPage, showBack bool, hover string) uiPage {
	if p.tooSmall || len(p.Lines) == 0 || p.Height < 4 || p.Width < 14 {
		return p
	}
	rowW := max(1, p.Width-1)
	backGlyph, closeGlyph, ellipsis := "←", "✕", "…"
	if asciiUI() {
		backGlyph, closeGlyph, ellipsis = "<", "x", "."
	}
	btnW := 5
	if rowW < 20 {
		btnW = 3
	}
	if rowW < 15 {
		showBack = false
	}
	closeBtn := renderWindowControlButton(closeGlyph, true, hover == winCloseID, btnW)
	controls := closeBtn
	controlsW := btnW
	if showBack {
		backBtn := renderWindowControlButton(backGlyph, false, hover == winBackID, btnW)
		controls = backBtn + closeBtn
		controlsW = btnW * 2
	}

	leftBudget := max(1, rowW-controlsW-2)
	left := ansi.Truncate(p.Lines[0], leftBudget, ellipsis)
	pad := strings.Repeat(" ", max(1, rowW-controlsW-ansi.StringWidth(left)))
	p.Lines = append([]string(nil), p.Lines...)
	p.Lines[0] = left + pad + controls

	hits := make([]uiRect, 0, len(p.Hits)+4)
	for _, r := range p.Hits {
		if r.ID != winBackID && r.ID != winCloseID {
			hits = append(hits, r)
		}
	}
	if showBack {
		hits = appendWindowControlHits(hits, p, 1+rowW-controlsW, btnW, winBackID)
	}
	hits = appendWindowControlHits(hits, p, 1+rowW-btnW, btnW, winCloseID)
	p.Hits = hits
	return p
}

func (m harborModel) windowControlsSpec() (enabled, showBack bool) {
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
	p := m.renderedPageUncached()
	if m.hitCache != nil {
		m.hitCache.store(m.screen, m.width, m.height, p.Hits)
	}
	return p
}

func (m harborModel) renderedPageUncached() uiPage {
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
			return !reflect.DeepEqual(ed.value, ed.initial) || ed.model != ed.initialModel || ed.responsesFormat != ed.initialResponses
		}
		if ed.defaults != nil {
			return !reflect.DeepEqual(ed.value, ed.defaults.Saved)
		}
		return !reflect.DeepEqual(ed.value, ed.initial) || ed.responsesFormat != ed.initialResponses
	case agyOptionsScreen:
		ed := m.agyEditor
		if ed.mode == "dirs" && !slices.Equal(ed.directoryDraft, ed.value.AdditionalDirs) {
			return true
		}
		if ed.session != nil {
			return !reflect.DeepEqual(ed.value, agyOptionsValue(ed.session.AGYOptions))
		}
		return !reflect.DeepEqual(ed.value, ed.initial)
	}
	return false
}

func (m harborModel) handleWindowControlMouse(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	mouse, ok := msg.(tea.MouseMsg)
	if !ok || m.settings != nil {
		return m, nil, false
	}
	if mouse.Y > 1 {
		if mouse.Action == tea.MouseActionPress && mouse.Button == tea.MouseButtonLeft {
			m.closeWarned = false
		}
		return m, nil, false
	}
	target := m.cachedHitTarget(mouse.X, mouse.Y)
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
	if mouse.Button == tea.MouseButtonWheelUp || mouse.Button == tea.MouseButtonWheelDown ||
		mouse.Button == tea.MouseButtonWheelLeft || mouse.Button == tea.MouseButtonWheelRight {
		return m, nil, false
	}
	if mouse.Action != tea.MouseActionPress || mouse.Button != tea.MouseButtonLeft {
		return m, nil, true
	}
	if m.screen == "new-form" && m.formDiscardConfirm {
		return m.newFormWorkbenchInput(uiKey("esc"))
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
	if m.screen == "extensions-plugin-discover" && m.ext.pluginCatalogSearching {
		m.ext.pluginCatalogSearching = false
		m.input.Blur()
	}
	if m.screen == "extensions-add" || m.screen == "extensions-mcp-add" || m.screen == "extensions-workspace-hook-add" {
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
	if m.screen == "new-form" && m.formActive {
		if m.formNameEditing {
			m.draft.Name = m.formNameSaved
			m.formNameEditing = false
			m.input.Blur()
		}
		if m.formPane == "right" {
			m.formPane = "left"
			m.formDrawerMode = ""
			m.catalogEfforts = nil
			m.input.Blur()
			m.picker.query.Blur()
			m.picker.list = true
			return m, nil, true
		}
	}
	if m.screen == "new-directory" && !m.picker.details {
		m.picker.list = true
		m.picker.query.Blur()
	}
	if m.screen == "new-catalog" || m.screen == "new-instance" || m.screen == "new-agy-model" || m.screen == "new-cli" {
		m.uiFocus = ""
		m.input.SetValue("")
		m.input.Blur()
	}
	if m.screen == raceModelsScreen && m.race.modelsSearching {
		m.race.modelsSearching = false
		m.input.Blur()
	}
	next, cmd := m.updateFrame(uiKey("esc"))
	return next, cmd, true
}
