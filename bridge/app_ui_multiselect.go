// Ported and adapted for Agent Harbor from Glyph's multi-select component:
//   Upstream: https://github.com/truffle-dev/glyph/tree/main/components/multi-select
//   Component commit: bdf0c6214d80235a1ae95658afcf9985e198cf93
//   Repo main commit: de5ca6549bfeee0a998d40dfc5e286d14bfa819b
//
// MIT License
//
// Copyright (c) 2026 Truffle
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// uiMultiSelectOption is one option in a uiMultiSelect list.
// Value is the stable key for the checked set; it falls back to Label when empty.
// Installed and ReadOnly options cannot be toggled or checked.
type uiMultiSelectOption struct {
	ID        string
	Label     string
	Hint      string
	Value     string
	Installed bool
	ReadOnly  bool
}

// resolved returns the stable identity used for the checked set: Value, or
// Label when Value is empty.
func (o uiMultiSelectOption) resolved() string {
	if o.Value != "" {
		return o.Value
	}
	return o.Label
}

func (o uiMultiSelectOption) selectable() bool {
	return !o.Installed && !o.ReadOnly
}

// uiMultiSelectConfirmMsg is emitted when the user commits with Enter.
// Selected lists checked options in original (unfiltered) order; Values mirrors
// each option's resolved value.
type uiMultiSelectConfirmMsg struct {
	Selected []uiMultiSelectOption
	Values   []string
}

// uiMultiSelectCancelMsg is emitted when the user presses Esc.
type uiMultiSelectCancelMsg struct{}

// uiMultiSelect is Harbor's shared multi-choice selection kernel adapted from
// Glyph's multi-select component. Selection is keyed by each option's stable
// resolved value so checks survive filtering or collapsing secondary sections.
//
// Minimal call example:
//
//	ms := newUIMultiSelect().WithOptions([]uiMultiSelectOption{
//		{ID: "cli:codex", Label: "Codex", Hint: "official / npmmirror / local", Value: "codex"},
//		{ID: "cli:claude", Label: "Claude Code", Hint: "official / npmmirror", Value: "claude"},
//	})
//	p.groupBand("AI CLIs", ms.CountSummary("optional"))
//	p.multiSelect(ms, true, m.rowHover)
type uiMultiSelect struct {
	options           []uiMultiSelectOption
	checked           map[string]bool
	cursor            int
	offset            int
	width             int
	height            int
	placeholder       string
	filterOn          bool
	filter            string
	AllowSelectAllKey bool
}

// newUIMultiSelect constructs a uiMultiSelect with safe defaults.
func newUIMultiSelect() uiMultiSelect {
	return uiMultiSelect{
		checked: map[string]bool{},
		height:  7,
	}
}

func cloneCheckedMap(src map[string]bool) map[string]bool {
	dst := make(map[string]bool, len(src))
	for k, v := range src {
		if v {
			dst[k] = true
		}
	}
	return dst
}

// WithOptions replaces the option set and clamps the cursor. Checked values
// that are no longer present or belong to Installed/ReadOnly items are dropped.
func (m uiMultiSelect) WithOptions(opts []uiMultiSelectOption) uiMultiSelect {
	m.options = append([]uiMultiSelectOption(nil), opts...)
	selectable := make(map[string]bool, len(opts))
	for _, o := range m.options {
		if o.selectable() {
			selectable[o.resolved()] = true
		}
	}
	next := make(map[string]bool, len(m.checked))
	for v, on := range m.checked {
		if on && selectable[v] {
			next[v] = true
		}
	}
	m.checked = next
	vis := m.visible()
	if len(vis) == 0 || m.cursor < 0 || m.cursor >= len(vis) {
		m.cursor = 0
	}
	m.offset = 0
	m.clampOffset()
	return m
}

// WithChecked pre-checks options whose resolved value appears in values.
// Installed and ReadOnly options are ignored when options are already set,
// and re-sanitized if WithOptions is called later.
func (m uiMultiSelect) WithChecked(values []string) uiMultiSelect {
	next := cloneCheckedMap(m.checked)
	for _, v := range values {
		if v == "" {
			continue
		}
		if len(m.options) > 0 {
			if opt, ok := m.OptionByValue(v); ok && !opt.selectable() {
				continue
			}
		}
		next[v] = true
	}
	if len(m.options) > 0 {
		for _, o := range m.options {
			if !o.selectable() {
				delete(next, o.resolved())
			}
		}
	}
	m.checked = next
	return m
}

// WithSize sets the max rendered width and visible row height.
func (m uiMultiSelect) WithSize(w, h int) uiMultiSelect {
	if w < 12 {
		w = 12
	}
	if h < 1 {
		h = 1
	}
	m.width, m.height = w, h
	m.clampOffset()
	return m
}

// WithPlaceholder sets the empty-filter placeholder text.
func (m uiMultiSelect) WithPlaceholder(p string) uiMultiSelect {
	m.placeholder = p
	return m
}

// WithFilter toggles the optional typeahead substring filter.
func (m uiMultiSelect) WithFilter(on bool) uiMultiSelect {
	m.filterOn = on
	if !on {
		m.filter = ""
	}
	vis := m.visible()
	if len(vis) == 0 || m.cursor >= len(vis) {
		m.cursor = 0
	}
	m.offset = 0
	m.clampOffset()
	return m
}

// WithAllowSelectAllKey opts into binding the 'a' key to ToggleAllVisible when
// filtering is off. Disabled by default so page shortcuts such as Harbor's
// 'a Advanced' never collide.
func (m uiMultiSelect) WithAllowSelectAllKey(allow bool) uiMultiSelect {
	m.AllowSelectAllKey = allow
	return m
}

// Cursor returns the index into the visible (filtered) option list.
func (m uiMultiSelect) Cursor() int { return m.cursor }

// Filter returns the current filter text.
func (m uiMultiSelect) Filter() string { return m.filter }

// OptionByValue finds the option whose resolved value matches value.
func (m uiMultiSelect) OptionByValue(value string) (uiMultiSelectOption, bool) {
	for _, o := range m.options {
		if o.resolved() == value {
			return o, true
		}
	}
	return uiMultiSelectOption{}, false
}

// IsChecked reports whether value is currently checked and selectable.
func (m uiMultiSelect) IsChecked(value string) bool {
	if value == "" || !m.checked[value] {
		return false
	}
	if len(m.options) > 0 {
		opt, ok := m.OptionByValue(value)
		if !ok || !opt.selectable() {
			return false
		}
	}
	return true
}

// Count returns how many selectable options are currently checked.
func (m uiMultiSelect) Count() int {
	n := 0
	for _, o := range m.options {
		if o.selectable() && m.checked[o.resolved()] {
			n++
		}
	}
	return n
}

// CountSummary formats the live selection count for Harbor groupBand headers,
// returning zeroLabel when nothing is checked or "<n> selected" otherwise.
func (m uiMultiSelect) CountSummary(zeroLabel string) string {
	if n := m.Count(); n > 0 {
		return fmt.Sprintf("%d selected", n)
	}
	return zeroLabel
}

// SelectedValues returns the resolved values of checked options in original order.
func (m uiMultiSelect) SelectedValues() []string {
	out := make([]string, 0, len(m.checked))
	for _, o := range m.options {
		if o.selectable() && m.checked[o.resolved()] {
			out = append(out, o.resolved())
		}
	}
	return out
}

// SelectedOptions returns checked options in original order.
func (m uiMultiSelect) SelectedOptions() []uiMultiSelectOption {
	out := make([]uiMultiSelectOption, 0, len(m.checked))
	for _, o := range m.options {
		if o.selectable() && m.checked[o.resolved()] {
			out = append(out, o)
		}
	}
	return out
}

// ToggleValue flips the checked state for the option with resolved value.
// Returns (m, false) without mutating when the option is missing, Installed, or ReadOnly.
func (m uiMultiSelect) ToggleValue(value string) (uiMultiSelect, bool) {
	opt, ok := m.OptionByValue(value)
	if !ok || !opt.selectable() {
		return m, false
	}
	next := cloneCheckedMap(m.checked)
	v := opt.resolved()
	if next[v] {
		delete(next, v)
	} else {
		next[v] = true
	}
	m.checked = next
	return m, true
}

// ToggleCursor flips the checked state of the visible option under the cursor.
// Returns (m, false) without mutating when empty, Installed, or ReadOnly.
func (m uiMultiSelect) ToggleCursor() (uiMultiSelect, bool) {
	vis := m.visible()
	if len(vis) == 0 || m.cursor < 0 || m.cursor >= len(vis) {
		return m, false
	}
	return m.ToggleValue(vis[m.cursor].resolved())
}

// ToggleAllVisible checks every visible selectable row, or unchecks them all
// when every visible selectable row is already checked. Hidden (filtered-out),
// Installed, and ReadOnly rows are untouched.
func (m uiMultiSelect) ToggleAllVisible() uiMultiSelect {
	vis := m.visible()
	selectableCount := 0
	allChecked := true
	for _, o := range vis {
		if !o.selectable() {
			continue
		}
		selectableCount++
		if !m.checked[o.resolved()] {
			allChecked = false
		}
	}
	if selectableCount == 0 {
		return m
	}
	next := cloneCheckedMap(m.checked)
	for _, o := range vis {
		if !o.selectable() {
			continue
		}
		v := o.resolved()
		if allChecked {
			delete(next, v)
		} else {
			next[v] = true
		}
	}
	m.checked = next
	return m
}

// Init implements tea.Model.
func (m uiMultiSelect) Init() tea.Cmd { return nil }

// Update handles keyboard navigation, toggling, optional filtering, confirm,
// and cancel. Tab is intentionally unbound so Harbor focus traversal never
// collides; 'a' is bound to ToggleAllVisible only when AllowSelectAllKey is true.
func (m uiMultiSelect) Update(msg tea.Msg) (uiMultiSelect, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch key.Type {
	case tea.KeyEsc:
		return m, func() tea.Msg { return uiMultiSelectCancelMsg{} }
	case tea.KeyEnter:
		return m.commit()
	case tea.KeySpace:
		m, _ = m.ToggleCursor()
		return m, nil
	case tea.KeyUp:
		return m.moveCursor(-1), nil
	case tea.KeyDown:
		return m.moveCursor(+1), nil
	case tea.KeyPgUp:
		return m.moveCursor(-max(1, m.height)), nil
	case tea.KeyPgDown:
		return m.moveCursor(+max(1, m.height)), nil
	case tea.KeyHome:
		return m.jumpCursor(0), nil
	case tea.KeyEnd:
		return m.jumpCursor(len(m.visible()) - 1), nil
	case tea.KeyBackspace:
		if m.filterOn && len(m.filter) > 0 {
			r := []rune(m.filter)
			m.filter = string(r[:len(r)-1])
			m.cursor, m.offset = 0, 0
		}
		return m, nil
	case tea.KeyCtrlU:
		if m.filterOn {
			m.filter, m.cursor, m.offset = "", 0, 0
		}
		return m, nil
	case tea.KeyRunes:
		if m.filterOn {
			m.filter += string(key.Runes)
			m.cursor, m.offset = 0, 0
			return m, nil
		}
		switch string(key.Runes) {
		case " ":
			m, _ = m.ToggleCursor()
			return m, nil
		case "k":
			return m.moveCursor(-1), nil
		case "j":
			return m.moveCursor(+1), nil
		case "g":
			return m.jumpCursor(0), nil
		case "G":
			return m.jumpCursor(len(m.visible()) - 1), nil
		case "a":
			if m.AllowSelectAllKey {
				return m.ToggleAllVisible(), nil
			}
		}
	}
	return m, nil
}

func (m uiMultiSelect) commit() (uiMultiSelect, tea.Cmd) {
	sel := m.SelectedOptions()
	vals := m.SelectedValues()
	return m, func() tea.Msg {
		return uiMultiSelectConfirmMsg{Selected: sel, Values: vals}
	}
}

func (m uiMultiSelect) moveCursor(delta int) uiMultiSelect {
	vis := m.visible()
	if len(vis) == 0 {
		m.cursor = 0
		m.offset = 0
		return m
	}
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= len(vis) {
		m.cursor = len(vis) - 1
	}
	m.clampOffset()
	return m
}

func (m uiMultiSelect) jumpCursor(idx int) uiMultiSelect {
	vis := m.visible()
	if len(vis) == 0 {
		m.cursor = 0
		m.offset = 0
		return m
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(vis) {
		idx = len(vis) - 1
	}
	m.cursor = idx
	m.clampOffset()
	return m
}

func (m uiMultiSelect) visible() []uiMultiSelectOption {
	if !m.filterOn || m.filter == "" {
		return m.options
	}
	q := strings.ToLower(m.filter)
	out := make([]uiMultiSelectOption, 0, len(m.options))
	for _, o := range m.options {
		if strings.Contains(strings.ToLower(o.Label+" "+o.Hint), q) {
			out = append(out, o)
		}
	}
	return out
}

func (m *uiMultiSelect) clampOffset() {
	if m.height < 1 {
		m.height = 1
	}
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+m.height {
		m.offset = m.cursor - m.height + 1
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

// uiMultiSelectRow configures a single Harbor-styled multi-select row.
type uiMultiSelectRow struct {
	ID           string // optional mouse hit target ID
	Label        string // primary option text
	Hint         string // secondary status or metadata text
	Checked      bool   // checked state (ignored visually when Installed or ReadOnly)
	Installed    bool   // renders installed check mark (✓ / +)
	ReadOnly     bool   // renders non-selectable dot (· / .)
	Cursor       bool   // keyboard cursor marker (> ) in brand foreground
	Hovered      bool   // mouse hover state; applies selBg background tint only when true
	InactivePane bool   // dims cursor when another pane holds keyboard focus
	RowWidth     int    // optional explicit max row width; 0 fits page content width
}

func multiSelectPageWidth(pageWidth, maxCap int) int {
	lineW := max(1, pageWidth-2)
	if pageWidth < 90 && pageWidth > 16 {
		lineW = pageWidth - 3
	}
	if maxCap > 0 && maxCap < lineW {
		lineW = maxCap
	}
	return lineW
}

func multiSelectLineWidth(pageWidth, explicitWidth int) int {
	if explicitWidth > 0 {
		return min(explicitWidth, max(1, pageWidth-2))
	}
	return multiSelectPageWidth(pageWidth, 0)
}

// multiSelectRow appends a single Harbor-styled checkbox/status row to p and
// registers a mouse hit target across lineW when r.ID is non-empty.
func (p *uiPage) multiSelectRow(r uiMultiSelectRow) {
	y := len(p.Lines)
	lineW := multiSelectLineWidth(p.Width, r.RowWidth)
	ellipsis := "…"
	if asciiUI() {
		ellipsis = "."
	}

	focused := r.Cursor && !r.InactivePane
	prefix := "  "
	prefixRole := "muted"
	if focused {
		prefix = "> "
		prefixRole = "brand"
	}

	box, boxRole := "[ ] ", "muted"
	switch {
	case r.Installed:
		if asciiUI() {
			box = "+   "
		} else {
			box = "✓   "
		}
		boxRole = "ok"
	case r.ReadOnly:
		if asciiUI() {
			box = ".   "
		} else {
			box = "·   "
		}
		boxRole = "muted"
	case r.Checked:
		if asciiUI() {
			box = "[x] "
		} else {
			box = "[✓] "
		}
		boxRole = "brand"
	}

	selectableChecked := r.Checked && !r.Installed && !r.ReadOnly
	labelRole := "text"
	switch {
	case selectableChecked:
		labelRole = "section"
	case focused:
		labelRole = "brand"
	case r.ReadOnly && !r.Installed:
		labelRole = "muted"
	}

	hintRole := "muted"
	switch {
	case r.Installed:
		hintRole = "ok"
	case selectableChecked:
		hintRole = "value"
	}

	styleFor := func(role string, bold bool) lipgloss.Style {
		st := fg(role)
		if bold {
			st = st.Bold(true)
		}
		if r.Hovered {
			st = st.Background(lipgloss.Color(harborPalette["selBg"]))
		}
		return st
	}

	rawLabel := cleanUI(r.Label)
	rawHint := cleanUI(strings.TrimSpace(r.Hint))
	if asciiUI() {
		rawLabel = chromeText(rawLabel)
		rawHint = chromeText(rawHint)
	}

	leadW := ansi.StringWidth(prefix) + ansi.StringWidth(box)
	if lineW <= leadW {
		fitted := ansi.Truncate(prefix+box+rawLabel, lineW, ellipsis)
		p.line(paint(styleFor(labelRole, focused), fitted))
		if r.ID != "" {
			p.hit(r.ID, 1, y, lineW, 1)
		}
		return
	}

	rem := lineW - leadW
	var b strings.Builder
	b.WriteString(paint(styleFor(prefixRole, focused), prefix))
	b.WriteString(paint(styleFor(boxRole, false), box))

	usedW := leadW
	if rawHint == "" || rem < 8 {
		label := ansi.Truncate(rawLabel, rem, ellipsis)
		b.WriteString(paint(styleFor(labelRole, focused), label))
		usedW += ansi.StringWidth(label)
	} else {
		col := p.FieldColumn
		if col <= 0 {
			col = p.controlColumn()
		}
		gapMin := 2
		if rem < 16 {
			gapMin = 1
		}
		targetLabel := max(11, col-leadW+2)
		maxLabel := max(4, rem-gapMin-4)
		if targetLabel > maxLabel {
			targetLabel = maxLabel
		}
		label := ansi.Truncate(rawLabel, targetLabel, ellipsis)
		labelW := ansi.StringWidth(label)
		padW := max(gapMin, targetLabel-labelW+gapMin)
		if labelW+padW >= rem {
			padW = max(1, rem-labelW-1)
		}
		hintAvail := max(1, rem-labelW-padW)
		hint := ansi.Truncate(rawHint, hintAvail, ellipsis)
		b.WriteString(paint(styleFor(labelRole, focused), label+strings.Repeat(" ", padW)))
		b.WriteString(paint(styleFor(hintRole, false), hint))
		usedW += labelW + padW + ansi.StringWidth(hint)
	}

	if r.Hovered && usedW < lineW {
		b.WriteString(paint(styleFor("muted", false), strings.Repeat(" ", lineW-usedW)))
	}
	p.line(b.String())
	if r.ID != "" {
		p.hit(r.ID, 1, y, lineW, 1)
	}
}

// multiSelect renders a uiMultiSelect list (plus optional inline filter line)
// directly into p without outer popover borders or duplicate count headers.
func (p *uiPage) multiSelect(ms uiMultiSelect, focused bool, hoverID string) {
	lineW := multiSelectPageWidth(p.Width, ms.width)
	ellipsis := "…"
	if asciiUI() {
		ellipsis = "."
	}

	if ms.filterOn {
		prompt := "> "
		promptRole := "muted"
		if focused {
			promptRole = "brand"
		}
		avail := max(1, lineW-ansi.StringWidth(prompt))
		bodyText := cleanUI(ms.filter)
		bodyRole := "text"
		if bodyText == "" {
			bodyText = cleanUI(ms.placeholder)
			bodyRole = "muted"
		}
		if asciiUI() {
			bodyText = chromeText(bodyText)
		}
		bodyText = ansi.Truncate(bodyText, avail, ellipsis)
		p.line(paint(fg(promptRole).Bold(focused), prompt) + paint(fg(bodyRole), bodyText))
	}

	vis := ms.visible()
	if len(vis) == 0 {
		empty := "(empty)"
		if ms.filterOn {
			empty = "(no matches)"
		}
		p.line(paint(fg("muted"), ansi.Truncate(empty, lineW, ellipsis)))
		return
	}

	h := ms.height
	if h < 1 {
		h = len(vis)
	}
	start := max(0, min(ms.offset, len(vis)-1))
	end := min(len(vis), start+h)
	for i := start; i < end; i++ {
		o := vis[i]
		p.multiSelectRow(uiMultiSelectRow{
			ID:           o.ID,
			Label:        o.Label,
			Hint:         o.Hint,
			Checked:      ms.IsChecked(o.resolved()),
			Installed:    o.Installed,
			ReadOnly:     o.ReadOnly,
			Cursor:       i == ms.cursor,
			Hovered:      o.ID != "" && hoverID == o.ID,
			InactivePane: !focused,
			RowWidth:     lineW,
		})
	}
}
