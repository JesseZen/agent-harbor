package main

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Shared searchable/grouped list state, navigation, and viewport rendering.
//
// Minimal call example:
//
//	var state uiListState
//	items := []uiListItem{
//		{ID: "item:a", Label: "Alpha", Value: "Primary", Row: uiRowStyle{cursor: state.Cursor == 0}},
//		{ID: "item:b", Label: "Beta", Value: "Secondary", Row: uiRowStyle{cursor: state.Cursor == 1}},
//	}
//	p := newUIPage(80, 24)
//	p.list(uiListSpec{
//		Items:     items,
//		Height:    10,
//		Cursor:    state.Cursor,
//		Query:     state.Query,
//		EmptyText: "No items.",
//	})
type uiListState struct {
	Cursor    int
	Query     string
	Searching bool
}

// Clamp keeps Cursor within [0, count-1], or 0 when count <= 0.
func (s *uiListState) Clamp(count int) {
	if count <= 0 {
		s.Cursor = 0
		return
	}
	s.Cursor = max(0, min(s.Cursor, count-1))
}

// Move shifts Cursor by delta within [0, count-1].
func (s *uiListState) Move(delta, count int) {
	if count <= 0 {
		s.Cursor = 0
		return
	}
	s.Clamp(count)
	s.Cursor = max(0, min(s.Cursor+delta, count-1))
}

// FocusSearch activates search mode and syncs the shared textinput.
func (s *uiListState) FocusSearch(input *textinput.Model) tea.Cmd {
	s.Searching = true
	if input == nil {
		return nil
	}
	input.SetValue(s.Query)
	input.CursorEnd()
	return input.Focus()
}

// BlurSearch leaves search mode and blurs the shared textinput.
func (s *uiListState) BlurSearch(input *textinput.Model) {
	s.Searching = false
	if input != nil {
		input.Blur()
	}
}

// HandleEsc applies Harbor's layered Esc contract for searchable lists:
//  1. Searching with non-empty text: clear input & query, reset cursor to 0, keep search focused.
//  2. Searching with empty text: blur search and remain on the screen.
//  3. Browsing with an active filter: clear filter, reset cursor to 0, remain on the screen.
//  4. Browsing with no filter: report exitScreen=true so the caller leaves the screen.
func (s *uiListState) HandleEsc(input *textinput.Model) (exitScreen bool) {
	if s.Searching {
		hasText := s.Query != ""
		if input != nil && input.Value() != "" {
			hasText = true
		}
		if hasText {
			if input != nil {
				input.SetValue("")
			}
			s.Query = ""
			s.Cursor = 0
			return false
		}
		s.BlurSearch(input)
		return false
	}
	if s.Query != "" {
		s.Query = ""
		if input != nil {
			input.SetValue("")
		}
		s.Cursor = 0
		return false
	}
	return true
}

// HandleWheel moves Cursor on mouse wheel up/down events.
func (s *uiListState) HandleWheel(msg tea.MouseMsg, count int) bool {
	switch msg.Button {
	case tea.MouseButtonWheelDown:
		s.Move(1, count)
		return true
	case tea.MouseButtonWheelUp:
		s.Move(-1, count)
		return true
	default:
		return false
	}
}

// ClickRow implements Harbor's two-step mouse row click contract.
// Clicking an unfocused row blurs search, pins listStart via pin so the row
// stays at the same Y coordinate, moves Cursor to index, and returns false.
// Clicking the already-focused row blurs search and returns true to activate.
func (s *uiListState) ClickRow(index, listStart int, input *textinput.Model, pin func(int)) (activate bool) {
	if index < 0 {
		return false
	}
	s.BlurSearch(input)
	if s.Cursor == index {
		return true
	}
	if pin != nil {
		pin(listStart)
	}
	s.Cursor = index
	return false
}

// HandleKey processes list navigation, search focus/entry, and layered Esc.
// When Searching is true, ↑/↓/PgUp/PgDn move the list cursor while the search
// input stays focused, Enter blurs search, and printable keys update input.
// When Searching is false, '/' focuses search (when input != nil), ↑/↓/k/j,
// PgUp/PgDn, and Home/End move the cursor, and Esc clears filter or requests exit.
func (s *uiListState) HandleKey(key tea.KeyMsg, count, pageStep int, input *textinput.Model) (cmd tea.Cmd, handled bool, exitScreen bool) {
	step := max(1, pageStep)
	k := key.String()

	if s.Searching {
		switch k {
		case "ctrl+c", "ctrl+g":
			return nil, false, false
		case "esc":
			return nil, true, s.HandleEsc(input)
		case "enter":
			s.BlurSearch(input)
			return nil, true, false
		case "up":
			s.Move(-1, count)
			return nil, true, false
		case "down":
			s.Move(1, count)
			return nil, true, false
		case "pgup":
			s.Move(-step, count)
			return nil, true, false
		case "pgdown":
			s.Move(step, count)
			return nil, true, false
		}
		if input != nil {
			before := input.Value()
			*input, cmd = input.Update(key)
			if input.Value() != before {
				s.Query = input.Value()
				s.Cursor = 0
			}
		}
		return cmd, true, false
	}

	switch k {
	case "esc":
		return nil, true, s.HandleEsc(input)
	case "/":
		if input != nil {
			return s.FocusSearch(input), true, false
		}
		return nil, false, false
	case "up", "k":
		s.Move(-1, count)
		return nil, true, false
	case "down", "j":
		s.Move(1, count)
		return nil, true, false
	case "pgup":
		s.Move(-step, count)
		return nil, true, false
	case "pgdown":
		s.Move(step, count)
		return nil, true, false
	case "home":
		s.Clamp(count)
		s.Cursor = 0
		return nil, true, false
	case "end":
		s.Clamp(count)
		if count > 0 {
			s.Cursor = count - 1
		}
		return nil, true, false
	default:
		return nil, false, false
	}
}

// uiListItem describes one selectable (or disabled) item in a shared uiPage list.
type uiListItem struct {
	ID         string
	Icon       string
	Label      string
	Value      string
	GroupKey   string
	GroupTitle string
	Row        uiRowStyle
}

// uiListSpec configures a grouped or flat viewport-windowed list on uiPage.
type uiListSpec struct {
	Items         []uiListItem
	Height        int
	Cursor        int
	ShowGroups    bool
	Query         string
	EmptyText     string
	FieldColumn   int
	ListStartFn   func(cursorVisualIdx, capacity int) int
	WindowStartFn func(cursorVisualIdx, capacity int) (start int, pinned bool)
}

func (m harborModel) listWindowStart(cursorVisualIdx, capacity int) (int, bool) {
	if m.mouseListScreen == m.screen && cursorVisualIdx >= m.mouseListStart && cursorVisualIdx < m.mouseListStart+capacity {
		return m.mouseListStart, true
	}
	return uiDefaultListStart(cursorVisualIdx, capacity), false
}

type uiListVisualRow struct {
	isGroup bool
	title   string
	count   int
	itemIdx int
}

// uiListLineWidth reserves a 1-cell right-edge breathing gap before scrollRail
// on narrow (< 90 and > 16) widths, matching Harbor's controlRow and secondary
// viewport width contract.
func uiListLineWidth(pageWidth int) int {
	lineW := max(1, pageWidth-2)
	if pageWidth < 90 && pageWidth > 16 {
		lineW = pageWidth - 3
	}
	return lineW
}

func uiDefaultListStart(cursorVisualIdx, capacity int) int {
	return max(0, cursorVisualIdx-max(1, capacity)+1)
}

func uiListDisplayRows(items []uiListItem, cursor int, showGroups bool) ([]uiListVisualRow, int) {
	if !showGroups {
		visual := make([]uiListVisualRow, len(items))
		for i := range items {
			visual[i] = uiListVisualRow{itemIdx: i}
		}
		return visual, cursor
	}

	visual := make([]uiListVisualRow, 0, len(items)+4)
	cursorVisualIdx := 0
	for i := 0; i < len(items); {
		gk := items[i].GroupKey
		gtitle := items[i].GroupTitle
		if gtitle == "" {
			gtitle = gk
		}
		if gtitle == "" {
			gtitle = "Items"
		}
		j := i + 1
		for j < len(items) && items[j].GroupKey == gk {
			j++
		}
		visual = append(visual, uiListVisualRow{isGroup: true, title: gtitle, count: j - i})
		for k := i; k < j; k++ {
			if k == cursor {
				cursorVisualIdx = len(visual)
			}
			visual = append(visual, uiListVisualRow{itemIdx: k})
		}
		i = j
	}
	return visual, cursorVisualIdx
}

func uiListAutoColumn(items []uiListItem, prefixW, lineW int) int {
	maxLabelW := 0
	hasValue := false
	for _, it := range items {
		if w := ansi.StringWidth(cleanUI(it.Label)); w > maxLabelW {
			maxLabelW = w
		}
		if strings.TrimSpace(it.Value) != "" {
			hasValue = true
		}
	}
	ideal := prefixW + maxLabelW + 2
	maxCol := max(20, lineW*50/100)
	if lineW < 72 && hasValue && lineW > prefixW+10 {
		// On narrow popups (e.g. 41..57 cols), keep primary IDs/labels readable
		// first and shorten secondary metadata before truncating the identifier.
		maxCol = min(lineW-8, max(24, lineW*68/100))
	}
	minCol := min(16, max(8, lineW*30/100))
	return max(minCol, min(ideal, maxCol))
}

func renderUIListRow(it uiListItem, iconSlotW, col, lineW int, query string) string {
	ellipsis := "…"
	if asciiUI() {
		ellipsis = "."
	}

	mark := it.Row.marker()
	icon := cleanUI(it.Icon)
	prefix := mark
	if iconSlotW > 0 {
		if icon != "" {
			prefix += icon + strings.Repeat(" ", max(1, iconSlotW+1-ansi.StringWidth(icon)))
		} else {
			prefix += strings.Repeat(" ", iconSlotW+1)
		}
	}

	label := cleanUI(it.Label)
	value := cleanUI(it.Value)
	labelStyle := it.Row.style("text")
	valueStyle := it.Row.style("value")

	prefixW := ansi.StringWidth(prefix)
	var rendered string
	if value == "" || lineW <= prefixW+5 {
		full := ansi.Truncate(prefix+label, lineW, ellipsis)
		full += strings.Repeat(" ", max(0, lineW-ansi.StringWidth(full)))
		rendered = paint(labelStyle, full)
	} else {
		effectiveCol := min(col, max(prefixW+3, lineW-4))
		gap := 2
		if effectiveCol-prefixW <= 3 {
			gap = 1
		}
		labelBudget := max(1, effectiveCol-prefixW-gap)
		fittedLabel := ansi.Truncate(label, labelBudget, ellipsis)
		leftPlain := prefix + fittedLabel
		leftPad := strings.Repeat(" ", max(gap, effectiveCol-ansi.StringWidth(leftPlain)))
		leftText := leftPlain + leftPad
		if ansi.StringWidth(leftText) > lineW {
			leftText = ansi.Truncate(leftText, lineW, ellipsis)
		}
		valBudget := max(0, lineW-ansi.StringWidth(leftText))
		fittedVal := ansi.Truncate(value, valBudget, ellipsis)
		rightText := fittedVal + strings.Repeat(" ", max(0, valBudget-ansi.StringWidth(fittedVal)))
		rendered = paint(labelStyle, leftText) + paint(valueStyle, rightText)
	}

	if query != "" && !it.Row.selected && !it.Row.disabled {
		rendered = highlightSearch(rendered, query)
	}
	return rendered
}

// list renders a searchable, optionally grouped list using Bubbles viewport
// windowing, smart group-band pull-in, narrow right-edge scrollRail breathing
// gap, and exact per-row mouse hit registration.
func (p *uiPage) list(spec uiListSpec) {
	if len(spec.Items) == 0 {
		p.ListStart = 0
		p.MaxScroll = 0
		if text := strings.TrimSpace(spec.EmptyText); text != "" {
			p.emptyState(text)
		}
		return
	}

	capacity := max(1, spec.Height)
	cursor := max(0, min(spec.Cursor, len(spec.Items)-1))
	visual, cursorVisualIdx := uiListDisplayRows(spec.Items, cursor, spec.ShowGroups)

	maxStart := max(0, len(visual)-capacity)
	var rawStart int
	var pinned bool
	switch {
	case spec.WindowStartFn != nil:
		rawStart, pinned = spec.WindowStartFn(cursorVisualIdx, capacity)
	case spec.ListStartFn != nil:
		rawStart = spec.ListStartFn(cursorVisualIdx, capacity)
	default:
		rawStart = uiDefaultListStart(cursorVisualIdx, capacity)
	}
	start := max(0, min(rawStart, maxStart))
	if cursorVisualIdx < start {
		start = cursorVisualIdx
		pinned = false
	} else if cursorVisualIdx >= start+capacity {
		start = max(0, min(cursorVisualIdx-capacity+1, maxStart))
		pinned = false
	}
	if !pinned && start > 0 && start < len(visual) && !visual[start].isGroup && visual[start-1].isGroup && cursorVisualIdx-(start-1) < capacity {
		start--
	}

	lineW := uiListLineWidth(p.Width)
	overflows := len(visual) > capacity
	bandW := p.Width
	if overflows && p.Width < 90 && p.Width > 16 {
		bandW = lineW + 2
	}

	iconSlotW := 0
	for _, it := range spec.Items {
		if w := ansi.StringWidth(cleanUI(it.Icon)); w > iconSlotW {
			iconSlotW = w
		}
	}
	prefixW := 2
	if iconSlotW > 0 {
		prefixW += iconSlotW + 1
	}
	col := spec.FieldColumn
	if col <= 0 {
		col = uiListAutoColumn(spec.Items, prefixW, lineW)
	}

	renderedLines := make([]string, len(visual))
	for i, row := range visual {
		if row.isGroup {
			scratch := newUIPage(bandW, 1)
			scratch.groupBand(row.title, strconv.Itoa(row.count))
			if len(scratch.Lines) > 0 {
				renderedLines[i] = scratch.Lines[0]
			}
			continue
		}
		renderedLines[i] = renderUIListRow(spec.Items[row.itemIdx], iconSlotW, col, lineW, spec.Query)
	}

	visibleHeight := min(capacity, len(visual))
	contentW := max(1, p.Width-2)
	visible, actualStart, maxScroll := renderViewportLines(renderedLines, contentW, visibleHeight, start)
	p.ListStart = actualStart
	p.MaxScroll = maxScroll

	listTop := len(p.Lines)
	for i, line := range visible {
		rowY := len(p.Lines)
		p.line(line)
		visIdx := actualStart + i
		if visIdx >= 0 && visIdx < len(visual) && !visual[visIdx].isGroup {
			it := spec.Items[visual[visIdx].itemIdx]
			if !it.Row.disabled && it.ID != "" {
				p.hit(it.ID, 1, rowY, lineW, 1)
			}
		}
	}

	if overflows {
		p.scrollRail(listTop, len(visible), len(visual), actualStart)
	}
}
