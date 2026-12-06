package main

import (
	"cmp"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type uiConfirmModal struct {
	Title, Body                         string
	ConfirmLabel, ConfirmKey, ConfirmID string
	CancelLabel, CancelKey, CancelID    string
	Focus                               int // 0 is Cancel, 1 is Confirm.
	HoveredID                           string
	Danger                              bool
}

func (m harborModel) confirmModal() (uiConfirmModal, bool) {
	var modal uiConfirmModal
	switch {
	case m.firstRun != nil && m.firstRun.exitConfirm != "":
		modal = m.firstRunConfirmModal()
	case m.screen == "new-form" && m.formDiscardConfirm:
		modal = m.newFormConfirmModal()
	default:
		return modal, false
	}
	modal.Focus, modal.HoveredID = m.confirmModalFocus, m.rowHover
	return modal, true
}

func overlayConfirmModal(base uiPage, modal uiConfirmModal) uiPage {
	// Geometry now belongs to the two buttons, including during pointer motion.
	base.uiPageState = uiPageState{}
	base.Actions, base.Focus, base.Hint = nil, "", ""
	lines := make([]string, base.Height)
	for y := 0; y < min(len(base.Lines), len(lines)); y++ {
		lines[y] = ansi.Strip(base.Lines[y])
		if !base.chromeReady {
			lines[y] = chromeText(lines[y])
		}
	}
	base.Lines, base.chromeReady = lines, true

	width := min(base.Width-1, min(max(32, base.Width-8), 54))
	left := max(0, (base.Width-width)/2-1) // uiPage.view adds the first cell.
	surface := lipgloss.Color(harborPalette["button"])
	dim := fg("muted").Background(lipgloss.Color(harborPalette["ink"]))
	shade := func(line string, width int) string {
		return paint(dim, line+strings.Repeat(" ", max(0, width-ansi.StringWidth(line))))
	}
	if width < 8 || base.Height < 7 {
		for i, line := range lines {
			lines[i] = shade(line, base.Width-1)
		}
		return base
	}

	contentW := width - 4
	borderRole := "brand"
	if modal.Danger {
		borderRole = "warn"
	}
	edge := fg(borderRole).Background(surface)
	fill := func(role, s string, bold bool) string {
		return paint(fg(role).Background(surface).Bold(bold), s)
	}
	var box []string
	add := func(text string) {
		box = append(box, paint(edge, chromeText("│ "))+text+
			fill("text", strings.Repeat(" ", contentW-ansi.StringWidth(text)), false)+paint(edge, chromeText(" │")))
	}
	horizontal := strings.Repeat("─", width-2)
	box = append(box, paint(edge, chromeText("╭"+horizontal+"╮")))
	add(fill("text", ansi.Truncate(chromeText(cleanUI(modal.Title)), contentW, uiColumnEllipsis()), true))

	labels := []string{chromeText(cleanUI(modal.CancelLabel)), chromeText(cleanUI(modal.ConfirmLabel))}
	ids := []string{modal.CancelID, modal.ConfirmID}
	sideBySide := ansi.StringWidth(labels[0])+ansi.StringWidth(labels[1])+15 <= contentW
	buttonRows := 2
	if sideBySide {
		buttonRows = 1
	}
	// Keep both buttons and the key hint available in short popups.
	if modal.Body != "" {
		bodyRows := min(3, base.Height-buttonRows-7)
		if bodyRows > 0 {
			add("")
			for _, line := range strings.Split(fitBlock(modal.Body, contentW, bodyRows), "\n") {
				add(fill("text", chromeText(line), false))
			}
		}
	}
	if len(box)+buttonRows+3 < base.Height {
		add("")
	}

	var hits []uiRect
	buttonLine := ""
	for i, label := range labels {
		if i == 1 && sideBySide {
			buttonLine += fill("text", "   ", false)
		}
		mark, role, bg := "  ", "text", surface
		accent := "brand"
		if i == 1 && modal.Danger {
			role, accent = "warn", "warn"
		}
		if modal.Focus == i {
			mark, role, bg = "> ", "ink", lipgloss.Color(harborPalette[accent])
		}
		hover := modal.HoveredID == ids[i] && ids[i] != ""
		if hover && modal.Focus != i {
			bg = lipgloss.Color(harborPalette["selBg"])
			role = accent
		}
		button := mark + "[ " + ansi.Truncate(label, max(0, contentW-6), uiColumnEllipsis()) + " ]"
		hits = append(hits, uiRect{X: left + 3 + ansi.StringWidth(buttonLine), Y: len(box), W: ansi.StringWidth(button), H: 1, ID: ids[i]})
		buttonLine += paint(fg(role).Background(bg).Bold(modal.Focus == i).Underline(hover), button)
		if !sideBySide || i == 1 {
			add(buttonLine)
			buttonLine = ""
		}
	}
	hint, shortHint := "←→/Tab choose · ↵ confirm · Esc cancel", "Tab · ↵ · Esc"
	if asciiUI() {
		hint, shortHint = "Left/Right/Tab · Enter confirm · Esc cancel", "Tab · Enter · Esc"
	}
	if ansi.StringWidth(hint) > contentW {
		hint = shortHint
	}
	add(fill("muted", ansi.Truncate(chromeText(hint), contentW, ""), false))
	box = append(box, paint(edge, chromeText("╰"+horizontal+"╯")))

	top := max(1, (base.Height-len(box))/2)
	for y, under := range lines {
		if y < top || y >= top+len(box) {
			lines[y] = shade(under, base.Width-1)
			continue
		}
		lines[y] = shade(ansi.Cut(under, 0, left), left) + box[y-top] +
			shade(ansi.Cut(under, left+width, base.Width-1), base.Width-1-left-width)
	}
	for _, hit := range hits {
		base.hit(hit.ID, hit.X, hit.Y+top, hit.W, hit.H)
	}
	return base
}

// confirmModalInput consumes user input while the centered confirmation owns focus.
func (m *harborModel) confirmModalInput(msg tea.Msg) (string, bool) {
	modal, open := m.confirmModal()
	if !open {
		return "", false
	}
	switch v := msg.(type) {
	case tea.KeyPressMsg:
		switch v.String() {
		case "left", "right", "h", "l", "tab", "shift+tab":
			m.confirmModalFocus = 1 - modal.Focus
		case "enter":
			if modal.Focus == 1 {
				return modal.ConfirmID, true
			}
			return modal.CancelID, true
		case cmp.Or(modal.ConfirmKey, "y"):
			return modal.ConfirmID, true
		case "esc", "n", cmp.Or(modal.CancelKey, "esc"):
			return modal.CancelID, true
		}
	case tea.MouseClickMsg:
		if v.Button == tea.MouseLeft {
			return m.cachedHitTarget(v.X, v.Y), true
		}
	case tea.MouseMsg, tea.PasteMsg:
	default:
		if isMouseWheelMsg(msg) {
			return "", true
		}
		return "", false
	}
	return "", true
}
