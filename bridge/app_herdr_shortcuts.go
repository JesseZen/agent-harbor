package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m settingsModel) filteredHerdr() []int {
	var rows []int
	q := strings.ToLower(strings.TrimSpace(m.herdrQuery))
	for i, spec := range herdrKeySpecs {
		val := strings.Join(m.values.herdrBindings(i), " ")
		if val == "" {
			val = "unbound"
		}
		text := spec.Group + " " + spec.Label + " " + spec.Key + " " + spec.Description + " " + val
		if q == "" || strings.Contains(strings.ToLower(text), q) {
			rows = append(rows, i)
		}
	}
	return rows
}

func (m settingsModel) nextHerdrControl(delta int) int {
	rows := m.filteredHerdr()
	if len(rows) == 0 {
		return -1
	}
	at := slices.Index(rows, m.herdrCursor)
	if at == -1 {
		return rows[0]
	}
	return rows[(at+delta+len(rows))%len(rows)]
}

func (m settingsModel) updateHerdrSubpage(v tea.KeyPressMsg) (settingsModel, tea.Cmd) {
	key := v.String()
	if m.herdrSearching {
		switch key {
		case "esc":
			if m.herdrQuery != "" {
				m.herdrQuery = ""
			} else {
				m.herdrSearching = false
			}
		case "enter", "up", "down":
			m.herdrSearching = false
			rows := m.filteredHerdr()
			m.herdrCursor = -1
			if len(rows) > 0 {
				m.herdrCursor = rows[0]
			}
		case "backspace":
			if r := []rune(m.herdrQuery); len(r) > 0 {
				m.herdrQuery = string(r[:len(r)-1])
			}
		case "space":
			m.herdrQuery += " "
		default:
			m.herdrQuery += v.Text
		}
		m.scroll = 0
		return m, nil
	}
	switch key {
	case "?":
		m.help = true
		m.scroll = 0
	case "/":
		m.herdrSearching = true
		m.scroll = 0
	case "i":
		m.details = true
		m.scroll = 0
	case "esc", "q":
		m.herdrOpen = false
		m.herdrSearching = false
		m.scroll = m.overviewScroll
	case "down", "up":
		delta := 1
		if key == "up" {
			delta = -1
		}
		m.herdrCursor = m.nextHerdrControl(delta)
	case "pgdown":
		rows := m.filteredHerdr()
		if len(rows) > 0 {
			at := max(0, slices.Index(rows, m.herdrCursor))
			m.herdrCursor = rows[min(len(rows)-1, at+max(1, m.height-10))]
		}
	case "pgup":
		rows := m.filteredHerdr()
		if len(rows) > 0 {
			at := max(0, slices.Index(rows, m.herdrCursor))
			m.herdrCursor = rows[max(0, at-max(1, m.height-10))]
		}
	case "ctrl+r":
		draft := m.values
		draft.HerdrKeys = herdrKeyOverrides{}
		if err := validateShortcuts(draft); err != nil {
			m.notice = err.Error()
			return m, nil
		}
		m.values = draft
		m.unsavedWarn = false
		m.notice = "Herdr shortcuts restored to defaults in draft. Save (^S) to apply."
	case "ctrl+s":
		if err := validateShortcuts(m.values); err != nil {
			m.notice = err.Error()
			return m, nil
		}
		m.busy = true
		m.unsavedWarn = false
		p, expected := m.values, m.saved
		return m, func() tea.Msg { return settingsSaved{saveShortcuts(p, expected)} }
	case "enter":
		if slices.Contains(m.filteredHerdr(), m.herdrCursor) {
			m.bindingsOpen = true
			m.bindingCursor = 0
			m.herdrScroll, m.scroll = m.scroll, 0
			m.bindingNotice = ""
			m.unsavedWarn = false
		}
	}
	return m, nil
}

func (m settingsModel) herdrSubpageFooter() uiPage {
	f := newUIPage(m.width, m.height)
	if m.herdrSearching {
		f.Hint = "Type search · Enter shortcuts · Esc clear/back"
		return f
	}
	if m.busy {
		return f
	}
	if slices.Contains(m.filteredHerdr(), m.herdrCursor) {
		f.shortcut(uiAction{ID: "accept", Key: "Enter", Label: "Edit bindings"}, false)
	}
	f.shortcuts([]uiAction{
		{ID: "save", Key: "Ctrl+S", Label: "Save changes", Primary: true},
		{ID: "back", Key: "Esc", Label: "Back"},
		{ID: "restore", Key: "Ctrl+R", Label: "Restore defaults"},
		{ID: "details", Key: "i", Label: "Details"},
	}, "")
	f.Hint = "↑↓/jk select · / search · ? help"
	return f
}

func (m settingsModel) renderHerdrShortcutRow(index, width int) string {
	spec := herdrKeySpecs[index]
	id := "herdr:" + strconv.Itoa(index)
	cursor := m.herdrCursor == index && !m.herdrSearching
	hovered := m.hover == id
	modified := m.values.herdrKeyModified(m.saved, index)
	overridden := strings.TrimSpace(spec.Get(m.values.HerdrKeys)) != ""

	marker := "  "
	if cursor {
		marker = "> "
	}
	labelRole := "text"
	valueRole := "value"
	bindings := m.values.herdrBindings(index)
	val := strings.Join(bindings, " · ")
	if val == "" {
		val = "Unbound"
		valueRole = "muted"
	} else if overridden {
		valueRole = "section"
	}
	if cursor {
		labelRole = "brand"
	}
	if modified {
		labelRole = "warn"
		valueRole = "warn"
	}
	styleFor := func(role string) lipgloss.Style {
		st := fg(role)
		if hovered {
			st = st.Background(lipgloss.Color(harborPalette["selBg"]))
		}
		return st
	}
	label := marker + cleanUI(spec.Label)
	col := min(28, max(18, width/2))
	if col > width-8 {
		col = max(10, width/2)
	}
	labelText := ansi.Truncate(label, max(1, col-1), "…")
	pad := strings.Repeat(" ", max(1, col-ansi.StringWidth(labelText)))
	valAvail := max(1, width-ansi.StringWidth(labelText)-ansi.StringWidth(pad))
	valText := ansi.Truncate(val, valAvail, "…")
	trailing := strings.Repeat(" ", max(0, width-ansi.StringWidth(labelText)-ansi.StringWidth(pad)-ansi.StringWidth(valText)))
	return paint(styleFor(labelRole), labelText+pad) + paint(styleFor(valueRole), valText+trailing)
}

func (m settingsModel) herdrShortcutsLayout() uiPage {
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Settings · Herdr shortcuts"))
	p.search(m.herdrQuery, "Search Herdr shortcuts", m.herdrSearching)

	footer := m.herdrSubpageFooter()
	bar := footer.shortcutBar()

	var bottomLines []string
	if m.busy {
		bottomLines = append(bottomLines, paint(fg("value"), "Saving and reloading workspace…"))
	} else if m.notice != "" {
		bottomLines = append(bottomLines, paint(fg("value"), cleanUI(m.notice)))
	}
	if m.height >= 14 && m.herdrCursor >= 0 && m.herdrCursor < len(herdrKeySpecs) {
		spec := herdrKeySpecs[m.herdrCursor]
		def := spec.Default
		if def == "" {
			def = "Unbound"
		}
		desc := fmt.Sprintf("%s Default: %s", spec.Description, def)
		bottomLines = append(bottomLines, paint(fg("muted"), ansi.Truncate(cleanUI(desc), max(1, p.Width-2), "…")))
	}

	top := len(p.Lines)
	bodyH := max(1, m.height-top-len(bottomLines)-len(bar.Lines))
	listW := max(1, p.Width-2)

	type rowLine struct {
		text  string
		hitID string
		index int
	}
	filtered := m.filteredHerdr()
	var rows []rowLine
	lastGroup := ""
	for _, idx := range filtered {
		spec := herdrKeySpecs[idx]
		if spec.Group != lastGroup {
			lastGroup = spec.Group
			rows = append(rows, rowLine{
				text: "  " + paint(fg("text").Underline(true), cleanUI(spec.Group)),
			})
		}
		rows = append(rows, rowLine{
			index: idx,
			hitID: "herdr:" + strconv.Itoa(idx),
		})
	}
	if len(rows) == 0 {
		rows = append(rows, rowLine{text: paint(fg("muted"), "No matching Herdr shortcuts")})
	}

	scrollTop := max(0, min(m.scroll, max(0, len(rows)-bodyH)))

	for i := 0; i < bodyH; i++ {
		y := len(p.Lines)
		rIdx := scrollTop + i
		if rIdx < len(rows) {
			row := rows[rIdx]
			if row.hitID == "" {
				p.line(row.text)
			} else {
				hit := uiRect{ID: row.hitID, X: 1, Y: y, W: listW, H: 1}
				copy := m
				if m.pointer != nil {
					copy.hover = ""
					if hit.contains(m.pointer.X, m.pointer.Y) {
						copy.hover = hit.ID
					}
				}
				p.line(copy.renderHerdrShortcutRow(row.index, listW))
				p.hit(hit.ID, hit.X, hit.Y, hit.W, hit.H)
			}
		} else {
			p.line("")
		}
	}
	p.scrollRail(top, bodyH, len(rows), scrollTop)
	for _, bl := range bottomLines {
		p.line(bl)
	}
	p.Actions = footer.Actions
	p.Hint = footer.Hint
	out := p.finish(0)
	out.MaxScroll = max(0, len(rows)-bodyH)
	return out
}

func (m *settingsModel) revealHerdrSelection() {
	if !m.herdrOpen || m.bindingsOpen {
		return
	}
	filtered := m.filteredHerdr()
	if len(filtered) > 0 && !slices.Contains(filtered, m.herdrCursor) {
		m.herdrCursor = filtered[0]
	} else if len(filtered) == 0 {
		m.herdrCursor = -1
		m.scroll = 0
		return
	}
	footer := m.herdrSubpageFooter()
	bar := footer.shortcutBar()
	bottomCount := 0
	if m.busy || m.notice != "" {
		bottomCount++
	}
	if m.height >= 14 && m.herdrCursor >= 0 && m.herdrCursor < len(herdrKeySpecs) {
		bottomCount++
	}
	// Title (1) + search box (3) = 4 top lines.
	bodyH := max(1, m.height-4-bottomCount-len(bar.Lines))
	rowIdx := 0
	targetRow := -1
	hasHeaderAbove := false
	lastGroup := ""
	for _, idx := range filtered {
		spec := herdrKeySpecs[idx]
		headerAdded := false
		if spec.Group != lastGroup {
			lastGroup = spec.Group
			rowIdx++
			headerAdded = true
		}
		if idx == m.herdrCursor {
			targetRow = rowIdx
			hasHeaderAbove = headerAdded
			break
		}
		rowIdx++
	}
	if targetRow < 0 {
		return
	}
	if targetRow < m.scroll {
		m.scroll = targetRow
		if hasHeaderAbove && targetRow > 0 {
			m.scroll = targetRow - 1
		}
	} else if targetRow >= m.scroll+bodyH {
		m.scroll = targetRow - bodyH + 1
	}
}

func (m settingsModel) activeBindingTitle() string {
	if m.herdrOpen && m.herdrCursor >= 0 && m.herdrCursor < len(herdrKeySpecs) {
		return herdrKeySpecs[m.herdrCursor].Label
	}
	if m.cursor >= 0 && m.cursor < shortcutCount {
		return settingsLabels[m.cursor]
	}
	return "Shortcut"
}

func (m settingsModel) activeBindings() []string {
	if m.herdrOpen {
		return m.values.herdrBindings(m.herdrCursor)
	}
	return m.values.bindings(m.cursor)
}

func (m settingsModel) activeBindingOptional() bool {
	return m.herdrOpen || m.cursor == shortcutNew
}

func (m settingsModel) setActiveBindings(draft *shortcutPreferences, keys []string) {
	if m.herdrOpen {
		draft.setHerdrBindings(m.herdrCursor, keys)
		return
	}
	draft.setBindings(m.cursor, keys)
}

func (m settingsModel) validateActiveBindingKey(key string) error {
	if m.herdrOpen {
		if m.herdrCursor < 0 || m.herdrCursor >= len(herdrKeySpecs) {
			return fmt.Errorf("invalid Herdr shortcut selection")
		}
		return validateHerdrKeyBinding(herdrKeySpecs[m.herdrCursor], key)
	}
	return validateShortcutKey(m.cursor, key)
}

func (m settingsModel) checkBindingCollision(key string) string {
	for action := range shortcutCount {
		if !m.herdrOpen && action == m.cursor {
			continue
		}
		if slices.Contains(m.values.bindings(action), key) {
			return fmt.Sprintf("%s already uses %s", settingsLabels[action], key)
		}
	}
	for i, spec := range herdrKeySpecs {
		if m.herdrOpen && i == m.herdrCursor {
			continue
		}
		if slices.Contains(m.values.herdrBindings(i), key) {
			return fmt.Sprintf("%s already uses %s", spec.Label, key)
		}
	}
	return ""
}
