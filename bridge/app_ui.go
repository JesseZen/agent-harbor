package main

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// uiAction is the single source for a control's label, key, availability and
// help. IDs belong to the page; object IDs must remain stable across refresh.
type uiAction struct {
	ID, Label, Key, Disabled string
	Primary                  bool
	ShowDisabledReason       bool
}
type uiRect struct {
	X, Y, W, H int
	ID         string
}

func (r uiRect) contains(x, y int) bool { return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H }

type uiPage struct {
	Width, Height int
	uiPageState
	FieldColumn int
	PinnedTop   int // header rows pinned above scrollable body
	Lines       []string
	Actions     []uiAction
	Hint, Focus string
	Pressed     string
	Inactive    bool // marks an unfocused interactive pane in a Dual-Pane Workbench
	chromeReady bool
	tooSmall    bool
}

func uiCycle(current string, ids []string, reverse bool) string {
	if len(ids) == 0 {
		return ""
	}
	for i, id := range ids {
		if id == current {
			step := 1
			if reverse {
				step = len(ids) - 1
			}
			return ids[(i+step)%len(ids)]
		}
	}
	if reverse {
		return ids[len(ids)-1]
	}
	return ids[0]
}

func newUIPage(w, h int) uiPage      { return uiPage{Width: max(1, w), Height: max(1, h)} }
func (p *uiPage) title(title string) { p.line(paint(fg("brand"), "⚓ Harbor › "+cleanUI(title))) }
func (p *uiPage) line(s string) {
	p.Lines = append(p.Lines, ansi.Truncate(s, max(1, p.Width-2), "…"))
}
func (p *uiPage) hit(id string, x, y, w, h int) {
	if id != "" && w > 0 && h > 0 && y >= 0 && y+h <= p.Height {
		p.Hits = append(p.Hits, uiRect{x, y, w, h, id})
	}
}
func (p uiPageState) target(x, y int) string {
	for _, r := range p.Hits {
		if r.contains(x, y) {
			return r.ID
		}
	}
	return ""
}

// Scroll only document content; keep every footer action in the viewport.
func (p uiPage) withFooter(footer uiPage, height, scroll int) uiPage {
	return p.dockFooter(footer.shortcutBar(), height, scroll)
}
func (p uiPage) dockFooter(footer uiPage, height, scroll int) uiPage {
	if len(footer.Lines) >= height-1 {
		small := newUIPage(p.Width, height)
		small.tooSmall = true
		small.line("Terminal too small; enlarge this pane.")
		for len(small.Lines) < height-1 {
			small.line("")
		}
		small.line(paintKeys("Esc back · Ctrl+C cancel"))
		return small
	}
	available := max(1, height-len(footer.Lines))
	pinned := min(max(0, p.PinnedTop), min(len(p.Lines), max(0, available-1)))
	bodyLines := p.Lines[pinned:]
	bodyAvail := max(1, available-pinned)
	start := min(max(0, scroll), max(0, len(bodyLines)-bodyAvail))
	out := newUIPage(p.Width, height)
	out.PinnedTop = pinned
	out.MaxScroll = max(0, len(bodyLines)-bodyAvail)
	out.ListStart = p.ListStart
	out.wheel = p.wheel
	if start == 0 {
		out.pointerHover = p.pointerHover
	}
	out.document = uiDocumentHits{hits: p.Hits, top: pinned, end: available}
	out.Actions = append(append([]uiAction{}, p.Actions...), footer.Actions...)
	out.Lines = append(out.Lines, p.Lines[:pinned]...)
	out.Lines = append(out.Lines, bodyLines[start:min(len(bodyLines), start+bodyAvail)]...)
	for len(out.Lines) < available {
		out.line("")
	}
	for _, r := range p.Hits {
		if r.Y < pinned {
			if r.Y >= 0 && r.Y+r.H <= pinned {
				out.Hits = append(out.Hits, r)
			}
			continue
		}
		r.Y -= start
		if r.Y >= pinned && r.Y+r.H <= available {
			out.Hits = append(out.Hits, r)
		}
	}
	out.scrollRail(pinned, bodyAvail, len(bodyLines), start)
	offset := len(out.Lines)
	out.Lines = append(out.Lines, footer.Lines...)
	for _, binding := range footer.footer {
		binding.Y += offset
		if binding.Y+binding.H <= height {
			out.footer = append(out.footer, binding)
		}
	}
	for _, r := range footer.Hits {
		r.Y += offset
		if r.Y+r.H <= height {
			out.Hits = append(out.Hits, r)
		}
	}
	return out
}
func (p uiPage) view() string {
	lines := append([]string(nil), p.Lines...)
	for len(lines) < p.Height {
		lines = append(lines, "")
	}
	if len(lines) > p.Height {
		lines = lines[:p.Height]
	}
	for i, s := range lines {
		if !p.chromeReady {
			s = chromeText(s)
		}
		s = " " + s
		s += strings.Repeat(" ", max(0, p.Width-ansi.StringWidth(s)))
		if !colorOff() {
			// Nested controls reset SGR backgrounds. Restore the page surface after
			// those resets so trailing cells never expose the host terminal theme.
			bg := "\x1b[" + terminalColorSequence(harborPalette["bg"], true) + "m"
			foreground := "\x1b[" + terminalColorSequence(harborPalette["text"], false) + "m"
			base := bg + foreground
			s = base + strings.NewReplacer("\x1b[0m", "\x1b[0m"+base, "\x1b[m", "\x1b[m"+base, "\x1b[49m", bg, "\x1b[39m", foreground).Replace(s) + "\x1b[0m"
		}
		lines[i] = s
	}

	return strings.Join(lines, "\n")
}

// Actions are rendered once, as shortcuts in the bottom bar.
func (p *uiPage) shortcut(a uiAction, focused bool) {
	p.Actions = append(p.Actions, a)
	if focused {
		p.Focus = a.ID
	}
}

func (p uiPage) shortcutBar() uiPage {
	bar := newUIPage(p.Width, p.Height)
	bar.Actions = p.Actions
	line := ""
	lastWholeHint := 0
	flush := func() {
		if line != "" {
			bar.line(line)
			line = ""
		}
	}
	appendHint := func(key, label, id, disabled string) {
		binding := key
		key = keyLabel(key)
		label = cleanUI(label)
		if disabled != "" {
			label += " (" + cleanUI(disabled) + ")"
		}
		role := "text"
		if disabled != "" {
			role = "muted"
		}
		text := paint(fg("muted"), label)
		if key != "" {
			if id != "" && id == p.Pressed && disabled == "" {
				if colorOff() {
					// Replace the existing spacer, so NO_COLOR never shifts a key
					// or reflows the footer, and no color escape is necessary.
					text = key + "*" + label
				} else {
					active := fg("ink").Background(lipgloss.Color(harborPalette["section"]))
					text = paint(active.Bold(true), key+" "+label)
				}
			} else {
				text = paint(fg(role).Bold(true), key) + " " + text
			}
		}
		if line != "" && ansi.StringWidth(line)+2+ansi.StringWidth(text) > p.Width-2 {
			flush()
		}
		if line != "" {
			line += "  "
		}
		parts := strings.Split(ansi.Wrap(text, max(1, p.Width-2), ""), "\n")
		for i, part := range parts {
			if i > 0 {
				flush()
			}
			x, y := 1+ansi.StringWidth(line), len(bar.Lines)
			line += part
			if y == 1 && ansi.StringWidth(line) <= p.Width-6 {
				lastWholeHint = ansi.StringWidth(line)
			}
			if id != "" && disabled == "" {
				bar.hit(id, x, y, ansi.StringWidth(part), 1)
				if len(parts) == 1 {
					bar.footer = append(bar.footer, uiFooterHit{uiRect{x, y, ansi.StringWidth(part), 1, id}, binding})
				}
			}
		}
	}
	for _, a := range p.Actions {
		if a.Key != "" {
			reason := a.Disabled
			if reason != "" && !a.ShowDisabledReason {
				reason = "unavailable"
			}
			appendHint(a.Key, a.Label, a.ID, reason)
		}
	}
	for _, hint := range strings.Split(p.Hint, " · ") {
		if hint == "" {
			continue
		}
		key, label := splitHint(hint)
		appendHint(key, label, "", "")
	}
	flush()
	if len(bar.Lines) > 2 {
		bar.Lines = bar.Lines[:2]
		width := max(1, bar.Width-2)
		marker := strings.Repeat(".", min(3, width))
		line := ""
		if lastWholeHint > 0 {
			line = ansi.Truncate(bar.Lines[1], lastWholeHint, "")
			marker = " " + marker
		}
		bar.Lines[1] = line + paint(fg("text"), marker)
		end := 1 + ansi.StringWidth(line)
		hits := bar.Hits[:0]
		for _, hit := range bar.Hits {
			if hit.Y == 0 || (hit.Y == 1 && hit.X+hit.W <= end) {
				hits = append(hits, hit)
			}
		}
		bar.Hits = hits
		bindings := bar.footer[:0]
		for _, binding := range bar.footer {
			if binding.Y == 0 || binding.Y == 1 && binding.X+binding.W <= end {
				bindings = append(bindings, binding)
			}
		}
		bar.footer = bindings
	}
	return bar
}

const (
	scrollHint = "↑↓/jk PgUp/PgDn scroll"
	tabHint    = "←→/hl tabs"
)

// Hints and actions share one layout and the same bright-key/dim-description pair.
func splitHint(hint string) (string, string) {
	words := strings.Fields(symbolHints(hint))
	at := 0
	for at < len(words) {
		word := words[at]
		if word != "/" && word != "or" && word != "⇥" && word != "⇧⇥" && word != "↵" && word != "⎋" && !strings.ContainsAny(word, "↑↓←→^") && !strings.HasPrefix(word, "Pg") && word != "Tab" && word != "Shift+Tab" && word != "Esc" && word != "Enter" {
			break
		}
		at++
	}
	if at == 0 {
		if len(words) > 0 && words[0] == "Type" {
			return "", strings.Join(words, " ")
		}
		key, label, _ := strings.Cut(strings.Join(words, " "), " ")
		return key, label
	}
	return strings.Join(words[:at], " "), strings.Join(words[at:], " ")
}

func (p uiPage) finish(scroll int) uiPage {
	footer := p.shortcutBar()
	p.Actions = nil
	return p.dockFooter(footer, p.Height, scroll)
}

func (p *uiPage) field(id, icon, label, value string, focused, editable bool) {
	mark := "  "
	if focused {
		mark = "› "
	}
	base := fg("text")
	if focused {
		base = base.Background(lipgloss.Color(harborPalette["selBg"]))
	}
	p.fieldLine(id, icon, label, value, mark, base, base.Foreground(lipgloss.Color(harborPalette["value"])), editable)
}

type uiRowStyle struct {
	cursor, selected, hovered, disabled, inactive bool
	surface                                       string
	retained                                      bool
}

func (r uiRowStyle) marker() string {
	if r.cursor && !r.inactive {
		return "> "
	}
	if r.retained && !r.inactive {
		if asciiUI() {
			return ": "
		}
		return "› "
	}
	return "  "
}

func (r uiRowStyle) style(role string) lipgloss.Style {
	if r.disabled {
		role = "muted"
	} else if r.inactive {
		switch role {
		case "text":
			if r.selected {
				role = "section"
			} else {
				role = "muted"
			}
		case "value", "label":
			role = "muted"
		}
	} else if role == "text" {
		switch {
		case r.selected:
			role = "section"
		case r.cursor:
			role = "brand"
		}
	}
	style := fg(role)
	if r.surface != "" {
		style = style.Background(lipgloss.Color(r.surface))
	} else if r.hovered {
		style = style.Background(lipgloss.Color(harborPalette["selBg"]))
	}
	return style
}

func (r uiRowStyle) line(text, role string, width int) string {
	text = ansi.Truncate(text, width, "…")
	return paint(r.style(role), text+strings.Repeat(" ", max(0, width-ansi.StringWidth(text))))
}

func (m harborModel) rowStyle(id string, cursor, selected bool) uiRowStyle {
	return uiRowStyle{cursor: cursor, selected: selected, hovered: id != "" && id == m.rowHover}
}

func (p *uiPage) listRow(id, icon, label, value string, row uiRowStyle) {
	if p.Inactive {
		row.inactive = true
	}
	p.fieldLine(id, icon, label, value, row.marker(), row.style("text"), row.style("value"), false)
}

type uiChoiceRow struct {
	ID    string
	Key   string
	Label string
	Meta  string
	Row   uiRowStyle
	Wrap  bool
}

// choiceRow renders a reusable single-select radio option with an optional
// shortcut badge ([1], [2]) and muted metadata suffix. It preserves NO_COLOR
// and ASCII legibility and registers the option as a mouse hit target.
func (p *uiPage) choiceRow(r uiChoiceRow) {
	y := len(p.Lines)
	lineW := max(1, p.Width-2)
	if r.Wrap {
		lineW = uiNarrowSafeWidth(p.Width)
	}
	active := r.Row.cursor || r.Row.selected

	radio := "○ "
	if r.Row.disabled {
		radio = "× "
	} else if active {
		radio = "● "
	}
	if asciiUI() {
		switch {
		case r.Row.disabled:
			radio = "(x) "
		case active:
			radio = "(*) "
		default:
			radio = "( ) "
		}
	}
	prefixText := r.Row.marker() + radio
	keyText := ""
	if !r.Row.disabled {
		if k := cleanUI(strings.TrimSpace(r.Key)); k != "" {
			keyText = "[" + k + "] "
		}
	}
	labelText := cleanUI(r.Label)
	metaText := cleanUI(strings.TrimSpace(r.Meta))
	if r.Row.disabled {
		if metaText == "" {
			metaText = "unavailable"
		} else {
			metaText += " · unavailable"
		}
	}

	prefixStyle := r.Row.style("value")
	keyStyle := r.Row.style("section")
	labelStyle := r.Row.style("text")
	metaStyle := r.Row.style("muted")
	if active && !r.Row.disabled {
		prefixStyle = r.Row.style("text").Bold(true)
		keyStyle = r.Row.style("text").Bold(true)
		labelStyle = labelStyle.Bold(true)
		metaStyle = r.Row.style("value")
	}

	used := 0
	var b strings.Builder
	writeSeg := func(text string, st lipgloss.Style) {
		if used >= lineW || text == "" {
			return
		}
		fitted := ansi.Truncate(text, lineW-used, "…")
		w := ansi.StringWidth(fitted)
		if w == 0 {
			return
		}
		b.WriteString(paint(st, fitted))
		used += w
	}

	writeSeg(prefixText, prefixStyle)
	writeSeg(keyText, keyStyle)
	labelLines := []string{labelText}
	if r.Wrap {
		labelLines = strings.Split(ansi.Wrap(labelText, max(1, lineW-used), ""), "\n")
	}
	finishLine := func() {
		b.WriteString(paint(r.Row.style("muted"), strings.Repeat(" ", lineW-used)))
		p.line(b.String())
		b.Reset()
		used = 0
	}
	for i, line := range labelLines {
		if i > 0 {
			finishLine()
			writeSeg("  ", labelStyle)
		}
		writeSeg(line, labelStyle)
	}
	if r.Wrap && metaText != "" && used+3+ansi.StringWidth(metaText) > lineW {
		for _, line := range strings.Split(ansi.Wrap(metaText, max(1, lineW-2), ""), "\n") {
			finishLine()
			writeSeg("  "+line, metaStyle)
		}
	} else if metaText != "" && lineW-used >= 6 {
		writeSeg(" · "+metaText, metaStyle)
	}
	finishLine()
	if !r.Row.disabled {
		p.hit(r.ID, 1, y, lineW, len(p.Lines)-y)
	}
}

func (p uiPage) fieldColumn() int {
	return max(p.FieldColumn, min(24, max(20, p.Width/3)))
}

func (p *uiPage) fieldLine(id, icon, label, value, mark string, labelStyle, valueStyle lipgloss.Style, editable bool) {
	y := len(p.Lines)
	prefix := mark + icon + strings.Repeat(" ", max(1, 4-ansi.StringWidth(icon)))
	key := prefix + label
	key += strings.Repeat(" ", max(2, p.fieldColumn()-ansi.StringWidth(key)))
	suffix := ""
	if editable {
		suffix = " ›"
	}
	available := max(1, p.Width-2-ansi.StringWidth(key)-ansi.StringWidth(suffix))
	value = ansi.Truncate(value, available, "…")
	value += strings.Repeat(" ", max(0, available-ansi.StringWidth(value)))
	p.line(paint(labelStyle, key) + paint(valueStyle, value+suffix))
	p.hit(id, 1, y, p.Width-2, 1)
}

// renderStepperButtons supplies the shared arrows, including the space between
// each arrow and the value. Callers own the value layout and click actions.
func renderStepperButtons(focused bool, style lipgloss.Style) (left, right string) {
	left, right = "‹ ", " ›"
	if focused {
		left, right = "◀ ", " ▶"
	}
	if asciiUI() {
		left, right = "< ", " >"
	}
	return paint(style, left), paint(style, right)
}

func stepperValueWidth(value string, choices []string) int {
	width := ansi.StringWidth(cleanUI(value))
	for _, choice := range choices {
		width = max(width, ansi.StringWidth(cleanUI(choice)))
	}
	return width
}

// stepperValue draws a centered value and registers the three targets at their
// rendered cell positions. The caller reserves width for the widest choice.
func (p *uiPage) stepperValue(id string, x, y, width int, value, left, right string, style lipgloss.Style) string {
	value = ansi.Truncate(cleanUI(value), width, "…")
	padding := max(0, width-ansi.StringWidth(value))
	leftW, rightW := ansi.StringWidth(left), ansi.StringWidth(right)
	if id != "" {
		p.hit(id+":prev", x, y, leftW, 1)
		p.hit(id, x+leftW, y, width, 1)
		p.hit(id+":next", x+leftW+width, y, rightW, 1)
	}
	centered := strings.Repeat(" ", padding/2) + value + strings.Repeat(" ", padding-padding/2)
	return left + paint(style, centered) + right
}

type uiControlRow struct {
	ID           string
	Label        string
	Value        string
	Segments     []string
	SegmentIdx   int
	SingleValue  bool
	Cursor       bool
	Selected     bool
	Hovered      bool
	ReadOnly     bool
	Modified     bool
	Applied      bool
	ActivePane   bool
	Stepper      bool
	StepperWidth int // optional shared slot width for aligned single-value rows
	Drill        bool
}

func (p uiPage) controlColumn() int {
	if p.FieldColumn > 0 {
		return p.FieldColumn
	}
	return min(18, max(13, p.Width*36/100))
}

func (p *uiPage) controlRow(r uiControlRow) {
	y := len(p.Lines)
	lineW := max(1, p.Width-2)
	if p.Width < 90 && p.Width > 16 {
		lineW = p.Width - 3
	}
	activePane := r.ActivePane && !p.Inactive
	focused := r.Cursor && activePane
	mark := "  "
	if focused {
		mark = "> "
	}
	labelRole := "text"
	switch {
	case r.ReadOnly:
		labelRole = "muted"
	case !activePane:
		if r.Selected {
			labelRole = "section"
		} else {
			labelRole = "muted"
		}
	case r.Modified:
		labelRole = "warn"
	case focused:
		labelRole = "brand"
	}
	valRole := "value"
	switch {
	case r.ReadOnly:
		valRole = "muted"
	case !activePane:
		if r.Selected {
			valRole = "section"
		} else {
			valRole = "muted"
		}
	case r.Modified:
		valRole = "warn"
	case focused || r.Applied:
		valRole = "text"
	}
	styleFor := func(role string, bold bool) lipgloss.Style {
		st := fg(role)
		if bold {
			st = st.Bold(true)
		}
		if r.Hovered && !r.ReadOnly {
			st = st.Background(lipgloss.Color(harborPalette["selBg"]))
		}
		return st
	}

	col := min(max(8, lineW-8), p.controlColumn())
	labelText := ansi.Truncate(mark+cleanUI(r.Label), max(1, col-1), "…")
	pad := strings.Repeat(" ", max(1, col-ansi.StringWidth(labelText)))
	keyStr := labelText + pad
	keyW := ansi.StringWidth(keyStr)
	avail := max(1, lineW-keyW)

	leftPart := paint(styleFor(labelRole, focused), keyStr)

	stepper := r.Stepper && !r.ReadOnly && avail >= 6
	var lArrow, rArrow string
	var lw, rw int
	if stepper {
		arrowRole := "border"
		if focused {
			arrowRole = "brand"
		}
		lArrow, rArrow = renderStepperButtons(focused, styleFor(arrowRole, focused))
		lw, rw = ansi.StringWidth(lArrow), ansi.StringWidth(rArrow)
	}

	// Segmented stepper (e.g. ◀ [Codex] · Antigravity ▶) when choices fit cleanly.
	if stepper && !r.SingleValue && len(r.Segments) >= 2 && avail >= 12 {
		sep := " · "
		if asciiUI() {
			sep = " / "
		}
		plainParts := make([]string, len(r.Segments))
		totalSegW := lw + rw
		for i, seg := range r.Segments {
			s := cleanUI(seg)
			if i == r.SegmentIdx {
				s = "[" + s + "]"
			}
			plainParts[i] = s
			totalSegW += ansi.StringWidth(s)
			if i > 0 {
				totalSegW += ansi.StringWidth(sep)
			}
		}
		if totalSegW <= avail {
			var b strings.Builder
			x := 1 + keyW
			if r.ID != "" {
				p.hit(r.ID, 1, y, keyW, 1)
				p.hit(r.ID+":prev", x, y, lw, 1)
			}
			b.WriteString(lArrow)
			x += lw
			for i, part := range plainParts {
				if i > 0 {
					b.WriteString(paint(styleFor("muted", false), sep))
					x += ansi.StringWidth(sep)
				}
				segRole := "muted"
				segBold := false
				if i == r.SegmentIdx {
					segRole = valRole
					if focused {
						segRole = "brand"
					}
					segBold = true
				}
				pw := ansi.StringWidth(part)
				if r.ID != "" {
					p.hit(fmt.Sprintf("%s:seg:%d", r.ID, i), x, y, pw, 1)
				}
				b.WriteString(paint(styleFor(segRole, segBold), part))
				x += pw
			}
			if r.ID != "" {
				p.hit(r.ID+":next", x, y, rw, 1)
			}
			b.WriteString(rArrow)
			x += rw
			trail := max(0, lineW-(x-1))
			if trail > 0 {
				if r.ID != "" {
					p.hit(r.ID, x, y, trail, 1)
				}
				b.WriteString(paint(styleFor("muted", false), strings.Repeat(" ", trail)))
			}
			p.line(leftPart + b.String())
			return
		}
	}

	if stepper {
		slotW := min(max(1, avail-lw-rw), max(r.StepperWidth, stepperValueWidth(r.Value, r.Segments)))
		x := 1 + keyW
		trail := max(0, avail-lw-slotW-rw)
		p.hit(r.ID, 1, y, keyW, 1)
		rightPart := p.stepperValue(r.ID, x, y, slotW, r.Value, lArrow, rArrow, styleFor(valRole, focused))
		p.hit(r.ID, x+lw+slotW+rw, y, trail, 1)
		p.line(leftPart + rightPart + paint(styleFor("muted", false), strings.Repeat(" ", trail)))
		return
	}

	suffix := ""
	suffixRole := "muted"
	if r.Drill && !r.ReadOnly {
		suffix = " ›"
		if asciiUI() {
			suffix = " >"
		}
		if focused {
			suffixRole = "brand"
		}
	}
	valAvail := max(1, avail-ansi.StringWidth(suffix))
	val := ansi.Truncate(cleanUI(r.Value), valAvail, "…")
	padRight := strings.Repeat(" ", max(0, valAvail-ansi.StringWidth(val)))
	rightPart := paint(styleFor(valRole, false), val+padRight)
	if suffix != "" {
		rightPart += paint(styleFor(suffixRole, focused), suffix)
	}
	p.line(leftPart + rightPart)
	if r.ID != "" {
		p.hit(r.ID, 1, y, lineW, 1)
	}
}

func (p *uiPage) inlineInputRow(id, label string, input textinput.Model, placeholder string, hovered bool) {
	y := len(p.Lines)
	lineW := max(1, p.Width-2)
	col := min(max(8, lineW-10), p.controlColumn())
	labelText := ansi.Truncate("> "+cleanUI(label), max(1, col-1), "…")
	pad := strings.Repeat(" ", max(1, col-ansi.StringWidth(labelText)))
	keyStr := labelText + pad
	keyW := ansi.StringWidth(keyStr)
	avail := max(4, lineW-keyW)

	innerW := max(1, avail-2)
	input.Prompt = ""
	input.SetWidth(max(1, innerW-1))
	input.Placeholder = placeholder
	styles := input.Styles()
	styles.Focused.Placeholder = fg("muted")
	styles.Blurred.Placeholder = fg("muted")
	styles.Focused.Text = fg("text")
	styles.Blurred.Text = fg("text")
	input.SetStyles(styles)
	input.Focus()
	rendered := ansi.Truncate(textInputView(input), innerW, "")
	rendered += strings.Repeat(" ", max(0, innerW-ansi.StringWidth(rendered)))

	labelSt := fg("brand").Bold(true)
	if hovered {
		labelSt = labelSt.Background(lipgloss.Color(harborPalette["selBg"]))
	}
	bracketSt := fg("section").Bold(true)
	p.line(paint(labelSt, keyStr) + paint(bracketSt, "[") + rendered + paint(bracketSt, "]"))
	if id != "" {
		p.hit(id, 1, y, lineW, 1)
	}
}

// Search and edit fields share the native Bubbles cursor and placeholder renderer.
func (p *uiPage) search(value, placeholder string, focused bool, inputs ...textinput.Model) {
	field := textinput.New()
	field.SetValue(value)
	field.CursorEnd()
	if len(inputs) > 0 && inputs[0].Value() == value {
		field = inputs[0]
	}
	y := len(p.Lines)
	for _, line := range strings.Split(boxedInput(field, p.Width, placeholder, "⌕ ", focused), "\n") {
		p.line(line)
	}
	p.hit("search", 1, y, max(1, p.Width-2), 3)
}

var mainTabs = []uiAction{
	{ID: "sessions", Label: "🚢 Sessions"},
	{ID: "extensions", Label: "🧩 Extensions"},
	{ID: "magpie", Label: "🐦 Connections"},
	{ID: "accounts", Label: "👤 Accounts"},
	{ID: "settings", Label: "⚙ Settings"},
}

func adjacentTab(current, key string) string {
	offset := 0
	switch key {
	case "left":
		offset = -1
	case "right":
		offset = 1
	default:
		return ""
	}
	for i, tab := range mainTabs {
		if tab.ID == current && i+offset >= 0 && i+offset < len(mainTabs) {
			return mainTabs[i+offset].ID
		}
	}
	return ""
}

// Primary destinations are padded targets, separated by a real, inert gutter.
func (p *uiPage) tabs(current, hover, focus string) {
	available := max(1, p.Width-2)
	full := 0
	for _, tab := range mainTabs {
		full += ansi.StringWidth(tab.Label) + 2
	}
	gutter := "  "
	if full+2*(len(mainTabs)-1) > available {
		gutter = " "
	}
	compact := full+len(mainTabs)-1 > available
	x, y := 1, len(p.Lines)
	var line strings.Builder
	for _, tab := range mainTabs {
		label := tab.Label
		focused := focus == tab.ID || focus == "nav:"+tab.ID
		if compact && current != tab.ID && !focused {
			label, _, _ = strings.Cut(label, " ")
		}
		width := ansi.StringWidth(label) + 2
		if x > 1 {
			if x-1+len(gutter)+width > available {
				p.line(line.String())
				line.Reset()
				x, y = 1, len(p.Lines)
			} else {
				line.WriteString(gutter)
				x += len(gutter)
			}
		}
		left, right := " ", " "
		style := fg("key")
		if current == tab.ID {
			style = fg("ink").Background(lipgloss.Color(harborPalette["section"]))
			if colorOff() {
				left, right = "[", "]"
			}
		}
		if focused {
			left, right = "›", "‹"
		}
		if hover == tab.ID && current != tab.ID {
			line.WriteString(paint(style, left) + paint(style.Underline(true), label) + paint(style, right))
		} else {
			line.WriteString(paint(style, left+label+right))
		}
		p.hit("nav:"+tab.ID, x, y, min(width, available), 1)
		x += width
	}
	p.line(line.String())
}

func actionHints(actions []uiAction) string {
	out := []string{}
	for _, a := range actions {
		if a.Key != "" {
			s := a.Key + " " + a.Label
			if a.Disabled != "" {
				s += " (" + a.Disabled + ")"
			}
			out = append(out, s)
		}
	}
	return strings.Join(out, "  ")
}

// Register a group without adding a second visual control row.
func (p *uiPage) shortcuts(actions []uiAction, focused string) {
	for _, a := range actions {
		p.shortcut(a, focused == a.ID)
	}
}

// textEntry keeps optional guidance inside the field, where Bubbles replaces it
// with the user's value as soon as typing begins.
func textEntry(input textinput.Model, width int, placeholder string) string {
	return boxedInput(input, width, placeholder, "", input.Focused())
}

func textInputView(input textinput.Model) string {
	if colorOff() {
		styles := input.Styles()
		styles.Focused = textinput.StyleState{}
		styles.Blurred = textinput.StyleState{}
		styles.Cursor.Color = nil
		styles.Cursor.Blink = false
		input.SetStyles(styles)
		view := input.View()
		start := strings.Index(view, "\x1b[7m")
		if start >= 0 {
			end := strings.Index(view[start:], "\x1b[m")
			if end >= 0 {
				end += start
				cursorText := ""
				value := input.Value()
				if input.Position() < len([]rune(value)) || value == "" && input.Placeholder != "" {
					cursorText = view[start+len("\x1b[7m") : end]
				}
				return view[:start] + "|" + cursorText + view[end+len("\x1b[m"):]
			}
		}
		return strings.ReplaceAll(view, "\x1b[m", "")
	}
	return input.View()
}

func boxedInput(input textinput.Model, width int, placeholder, prompt string, focused bool) string {
	fieldWidth := max(4, width-2)
	contentWidth := max(1, fieldWidth-4)
	input.Prompt = prompt
	input.SetWidth(max(1, contentWidth-ansi.StringWidth(prompt)-1))
	input.Placeholder = placeholder
	styles := input.Styles()
	styles.Focused.Placeholder = fg("muted")
	styles.Blurred.Placeholder = fg("muted")
	styles.Focused.Text = fg("text")
	styles.Blurred.Text = fg("text")
	styles.Focused.Prompt = fg("muted")
	styles.Blurred.Prompt = fg("muted")
	input.SetStyles(styles)
	if focused {
		input.Focus()
	} else {
		input.Blur()
	}
	value := ansi.Truncate(textInputView(input), contentWidth, "")
	value += strings.Repeat(" ", max(0, contentWidth-ansi.StringWidth(value)))
	role := "muted"
	if focused {
		role = "section"
	}
	border := func(s string) string { return paint(fg(role), s) }
	return border("╭"+strings.Repeat("─", fieldWidth-2)+"╮") + "\n" + border("│ ") + value + border(" │") + "\n" + border("╰"+strings.Repeat("─", fieldWidth-2)+"╯")
}

func keyLabel(key string) string {
	if strings.HasPrefix(strings.ToLower(key), "ctrl+") {
		return "^" + strings.ToUpper(key[5:])
	}

	if asciiUI() {
		return key
	}
	switch strings.ToLower(key) {
	case "esc", "escape":
		return "⎋"
	case "enter", "return":
		return "↵"
	case "tab":
		return "⇥"
	case "shift+tab":
		return "⇧⇥"
	}
	return key
}
func symbolHints(s string) string {
	if asciiUI() {
		return s
	}
	words := strings.Fields(controlKeyNotation(s))
	for i, word := range words {
		words[i] = keyLabel(word)
	}
	return strings.Join(words, " ")
}

// A proportional one-cell rail, following omp ScrollView's muted track/accent thumb.
// Only content taller than its viewport gets a rail; the footer never scrolls.
func (p *uiPage) scrollRail(top, height, total, offset int) {
	if height <= 0 || total <= height {
		return
	}
	size := max(1, height*height/total)
	offset = max(0, min(offset, total-height))
	start := (offset*(height-size) + (total-height)/2) / (total - height)
	for y := 0; y < height && top+y < len(p.Lines); y++ {
		line := ansi.Truncate(p.Lines[top+y], max(1, p.Width-2), "…")
		line += strings.Repeat(" ", max(0, p.Width-2-ansi.StringWidth(line)))
		glyph, role := uiScrollGlyph(y >= start && y < start+size)
		if p.Inactive && role == "brand" {
			role = "muted"
		}
		p.Lines[top+y] = line + paint(fg(role), glyph)
	}
}
func (p *uiPage) emptyState(text string) { p.line(paint(fg("muted"), cleanUI(text))) }

// groupBand renders a full-width low-contrast section band (matching Accounts
// client headers) to visually separate groups of items without extra borders.
func (p *uiPage) groupBand(title, meta string) {
	width := max(1, p.Width-2)
	titleText := cleanUI(title)
	metaText := cleanUI(meta)
	if colorOff() {
		label := titleText
		if metaText != "" {
			label += " (" + metaText + ")"
		}
		prefix, fill := "── ", "─"
		if asciiUI() {
			prefix, fill = "-- ", "-"
		}
		text := prefix + label + " "
		rem := max(0, width-ansi.StringWidth(text))
		p.line(text + strings.Repeat(fill, rem))
		return
	}
	left := " " + titleText
	right := ansi.Truncate(metaText, max(0, width-ansi.StringWidth(left)-3), "…")
	padding := max(0, width-ansi.StringWidth(left)-ansi.StringWidth(right)-1)
	band := lipgloss.Color(harborPalette["button"])
	titleStyle := fg("text").Background(band).Bold(true)
	metaStyle := fg("value").Background(band)
	if p.Inactive {
		titleStyle = fg("muted").Background(band)
		metaStyle = fg("muted").Background(band)
	}
	p.line(paint(titleStyle, left) +
		paint(metaStyle, strings.Repeat(" ", padding)+right+" "))
}

// Footer hints remain clickable, but are not keyboard focus targets.
func (p uiPage) focusHits() []uiRect {
	actions := map[string]bool{}
	for _, a := range p.Actions {
		actions[a.ID] = true
	}
	hits := []uiRect{}
	for _, hit := range p.Hits {
		if !actions[hit.ID] && !strings.HasPrefix(hit.ID, "win:") {
			hits = append(hits, hit)
		}
	}
	return hits
}
