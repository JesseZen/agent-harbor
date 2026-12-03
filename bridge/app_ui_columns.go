package main

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Shared dual-column layout component for Harbor TUI screens (Codex/AGY
// Options, CLI clients, and future master-detail workbenches).
//
// It centralizes responsive split breakpoints, column width allocation,
// generous scratch pane heights (so uiPage.hit never drops rects below the
// visible viewport), full-height dividers (│ / |), active vs. inactive pane
// headers, Bubbles viewport-backed scrolling with a 1-cell breathing gap before
// scroll rails, mouse hit X/Y translation, and narrow single-column fallback.
//
// Minimal call example:
//
//	layout := resolveUIColumnLayout(page.Width, bodyH, uiColumnsSpec{})
//	if layout.Split {
//		left, right := layout.newPanes()
//		left.groupBand("Items", "2")
//		left.PinnedTop = 1
//		left.line("> Alpha")
//		left.line("  Beta")
//		right.columnHeader("Alpha", rightActive)
//		right.line("Details for Alpha")
//		res := page.columns(left, right, uiColumnsOptions{
//			Height:      bodyH,
//			LeftFocus:   1,
//			RightScroll: scroll,
//			RightPaneID: "pane:right",
//		})
//		_ = res.RightMaxScroll
//	} else {
//		narrow := layout.newSinglePane()
//		narrow.line("> Alpha")
//		narrow.line("  Beta")
//		page.singleColumn(narrow, uiSingleColumnOptions{Height: bodyH, Focus: 0})
//	}

const (
	uiColumnsDefaultMinWidth    = 90
	uiColumnsDefaultMinHeight   = 8
	uiColumnsDefaultLeftPercent = 42
	uiColumnsDefaultMinLeft     = 32
	uiColumnsDefaultMaxLeft     = 44
	uiColumnsDefaultMinRight    = 24
	uiColumnDividerWidth        = 3
	uiColumnScratchHeight       = 4096
)

// uiColumnsSpec configures when a page splits into two columns and how width
// is apportioned between the left list/field pane and the right detail/drawer pane.
type uiColumnsSpec struct {
	MinWidth    int // minimum page width for split mode (default 90)
	MinHeight   int // minimum body height for split mode (default 8)
	LeftPercent int // target left column share of page width (default 42)
	MinLeft     int // minimum left column cell width (default 32)
	MaxLeft     int // maximum left column cell width (default 44)
	MinRight    int // minimum right column cell width (default 24)
}

// uiColumnLayout holds the resolved split geometry for a single render pass.
type uiColumnLayout struct {
	Split      bool
	PageWidth  int
	Height     int
	LeftWidth  int // rendered cell width of the left pane content
	RightWidth int // rendered cell width of the right pane slot (including optional 1-cell scroll rail)
}

func resolveUIColumnLayout(pageWidth, height int, spec uiColumnsSpec) uiColumnLayout {
	minW := spec.MinWidth
	if minW <= 0 {
		minW = uiColumnsDefaultMinWidth
	}
	minH := spec.MinHeight
	if minH <= 0 {
		minH = uiColumnsDefaultMinHeight
	}
	leftPct := spec.LeftPercent
	if leftPct <= 0 {
		leftPct = uiColumnsDefaultLeftPercent
	}
	minLeft := spec.MinLeft
	if minLeft <= 0 {
		minLeft = uiColumnsDefaultMinLeft
	}
	maxLeft := spec.MaxLeft
	if maxLeft <= 0 {
		maxLeft = uiColumnsDefaultMaxLeft
	}
	if maxLeft < minLeft {
		maxLeft = minLeft
	}
	minRight := spec.MinRight
	if minRight <= 0 {
		minRight = uiColumnsDefaultMinRight
	}

	innerW := max(1, pageWidth-2)
	if pageWidth < minW || height < minH || innerW < minLeft+uiColumnDividerWidth+minRight {
		return uiColumnLayout{
			Split:     false,
			PageWidth: max(1, pageWidth),
			Height:    max(0, height),
		}
	}
	leftW := max(minLeft, min(maxLeft, pageWidth*leftPct/100))
	if innerW-leftW-uiColumnDividerWidth < minRight {
		leftW = max(minLeft, innerW-uiColumnDividerWidth-minRight)
	}
	rightW := max(1, innerW-leftW-uiColumnDividerWidth)
	return uiColumnLayout{
		Split:      true,
		PageWidth:  pageWidth,
		Height:     height,
		LeftWidth:  leftW,
		RightWidth: rightW,
	}
}

// newPanes creates scratch left and right uiPages sized for this layout with a
// generous scratch Height so uiPage.hit never silently drops mouse hit rects
// below the visible viewport prior to windowing.
func (l uiColumnLayout) newPanes() (uiPage, uiPage) {
	scratchH := max(l.Height, uiColumnScratchHeight)
	left := newUIPage(max(1, l.LeftWidth)+2, scratchH)
	// Size right scratch page so right.Width - 2 equals l.RightTextWidth(),
	// reserving the scroll rail cell and (when narrow) its 1-cell breathing gap
	// up front so listRow/fieldLine padding never gets truncated into an ellipsis.
	rightPageW := max(3, l.RightWidth+1)
	if uiColumnNeedsRailGap(l.PageWidth, l.RightWidth) {
		rightPageW = max(3, l.RightWidth)
	}
	right := newUIPage(rightPageW, scratchH)
	return left, right
}

// newSinglePane creates a scratch uiPage for narrow single-column fallback with
// generous scratch Height so hits below the viewport are preserved before slicing.
func (l uiColumnLayout) newSinglePane() uiPage {
	return newUIPage(max(1, l.PageWidth), max(l.Height, uiColumnScratchHeight))
}

// RightTextWidth returns the safe text width inside the right pane that leaves
// room for an optional scroll rail and its 1-cell breathing gap.
func (l uiColumnLayout) RightTextWidth() int {
	if l.RightWidth <= 2 {
		return max(1, l.RightWidth)
	}
	if uiColumnNeedsRailGap(l.PageWidth, l.RightWidth) {
		return max(1, l.RightWidth-2)
	}
	return max(1, l.RightWidth-1)
}

// ContainsRight reports whether terminal column x falls inside the right pane.
func (l uiColumnLayout) ContainsRight(x int) bool {
	return l.Split && x >= 1+l.LeftWidth+uiColumnDividerWidth
}

// uiNarrowSafeWidth returns the content width that preserves a 1-cell breathing
// gap before a right-edge scroll rail on narrow (< 90 col) pages.
func uiNarrowSafeWidth(pageWidth int) int {
	lineW := max(1, pageWidth-2)
	if pageWidth < 90 && pageWidth > 16 {
		return pageWidth - 3
	}
	return lineW
}

func uiColumnNeedsRailGap(pageWidth, slotWidth int) bool {
	return (pageWidth < 90 || slotWidth < 90) && slotWidth > 14
}

func uiColumnEllipsis() string {
	if asciiUI() {
		return "."
	}
	return "…"
}

func uiColumnDivider() string {
	if asciiUI() {
		return paint(fg("border"), " | ")
	}
	return paint(fg("border"), " │ ")
}

func uiColumnScrollGlyph(row, height, total, offset int) (string, string) {
	size := max(1, height*height/total)
	offset = max(0, min(offset, total-height))
	start := (offset*(height-size) + (total-height)/2) / (total - height)
	return uiScrollGlyph(row >= start && row < start+size)
}

func uiScrollGlyph(thumb bool) (string, string) {
	if thumb {
		if asciiUI() {
			return "|", "brand"
		}
		return "█", "brand"
	}
	if asciiUI() {
		return ":", "border"
	}
	return "│", "border"
}

// columnHeaderLine formats a dual-column pane header following Harbor's active
// vs. inactive pane contrast contract: active panes display "▸ Title" ("> Title"
// in ASCII mode) in bold brand color; inactive panes omit the arrow and dim in
// section styling. Optional suffix is appended verbatim (already styled).
func columnHeaderLine(title, suffix string, active bool) string {
	cleanTitle := cleanUI(title)
	var out string
	if active {
		prefix := "▸ "
		if asciiUI() {
			prefix = "> "
		}
		out = paint(fg("brand").Bold(true), prefix+cleanTitle)
	} else {
		out = paint(fg("section").Bold(true), cleanTitle)
	}
	if suffix != "" {
		out += suffix
	}
	return out
}

// columnHeader appends a pane header line using Harbor's active/inactive style.
func (p *uiPage) columnHeader(title string, active bool) {
	p.line(columnHeaderLine(title, "", active))
}

// uiColumnsOptions controls viewport slicing, scrolling, and pane hit targets
// when composing left and right scratch pages into a host uiPage.
type uiColumnsOptions struct {
	Height        int    // exact number of rows to emit
	LeftFocus     int    // focused line index in left pane (used when !UseLeftScroll)
	LeftScroll    int    // explicit scroll offset in left pane (used when UseLeftScroll)
	UseLeftScroll bool   // use Bubbles viewport scrolling on left pane instead of LeftFocus
	RightFocus    int    // focused line index in right pane (used when UseRightFocus)
	UseRightFocus bool   // track RightFocus (for interactive option lists) instead of RightScroll
	RightScroll   int    // Bubbles viewport offset in right pane (used when !UseRightFocus)
	LeftPaneID    string // optional fallback click target for left pane area
	RightPaneID   string // optional fallback click target for right pane area
}

// uiColumnsResult reports the clamped scroll offsets and scroll bounds from
// composing two columns.
type uiColumnsResult struct {
	LeftStart      int
	LeftMaxScroll  int
	RightStart     int
	RightMaxScroll int
}

type uiWindowedPane struct {
	lines     []string
	pinned    int
	bodyAvail int
	bodyTotal int
	start     int
	maxScroll int
}

func windowColumnPane(pane uiPage, height, viewportW int, useScroll bool, focus, scroll int) uiWindowedPane {
	if height <= 0 {
		return uiWindowedPane{}
	}
	pinned := min(max(0, pane.PinnedTop), min(len(pane.Lines), max(0, height-1)))
	bodyLines := pane.Lines[pinned:]
	bodyAvail := max(1, height-pinned)
	bodyTotal := len(bodyLines)

	var visibleBody []string
	var start, maxScroll int
	if useScroll {
		vw := max(1, viewportW)
		ellipsis := uiColumnEllipsis()
		clipped := make([]string, len(bodyLines))
		for i, ln := range bodyLines {
			clipped[i] = ansi.Truncate(ln, vw, ellipsis)
		}
		visibleBody, start, maxScroll = renderViewportLines(clipped, vw, bodyAvail, scroll)
	} else {
		maxScroll = max(0, bodyTotal-bodyAvail)
		focusBody := max(0, focus-pinned)
		start = max(0, min(focusBody-bodyAvail+1, maxScroll))
		visibleBody = bodyLines[start:min(bodyTotal, start+bodyAvail)]
	}

	out := make([]string, 0, pinned+len(visibleBody))
	out = append(out, pane.Lines[:pinned]...)
	out = append(out, visibleBody...)
	if len(out) > height {
		out = out[:height]
	}
	return uiWindowedPane{
		lines:     out,
		pinned:    pinned,
		bodyAvail: bodyAvail,
		bodyTotal: bodyTotal,
		start:     start,
		maxScroll: maxScroll,
	}
}

// columns composes left and right scratch uiPages side-by-side into page for
// exactly opts.Height rows with a full-height divider, right-pane scroll rail
// (with a 1-cell breathing gap when narrow), and translated mouse hits.
func (page *uiPage) columns(left, right uiPage, opts uiColumnsOptions) uiColumnsResult {
	height := opts.Height
	if height <= 0 {
		return uiColumnsResult{}
	}
	top := len(page.Lines)
	innerW := max(1, page.Width-2)
	leftW := min(max(1, left.Width-2), max(1, innerW-uiColumnDividerWidth-1))
	rightSlotW := max(1, innerW-leftW-uiColumnDividerWidth)

	leftWin := windowColumnPane(left, height, leftW, opts.UseLeftScroll, opts.LeftFocus, opts.LeftScroll)

	rightNeedsGap := uiColumnNeedsRailGap(page.Width, rightSlotW)
	rightRailTextW := max(1, rightSlotW-1)
	rightRailGap := ""
	if rightNeedsGap {
		rightRailTextW = max(1, rightSlotW-2)
		rightRailGap = " "
	}
	rightPinned := min(max(0, right.PinnedTop), min(len(right.Lines), max(0, height-1)))
	rightHasRail := len(right.Lines)-rightPinned > max(1, height-rightPinned)
	rightViewportW := rightSlotW
	if rightHasRail {
		rightViewportW = rightRailTextW
	}
	rightWin := windowColumnPane(right, height, rightViewportW, !opts.UseRightFocus, opts.RightFocus, opts.RightScroll)

	divider := uiColumnDivider()
	ellipsis := uiColumnEllipsis()

	for i := 0; i < height; i++ {
		leftLine := ""
		if i < len(leftWin.lines) {
			leftLine = ansi.Truncate(leftWin.lines[i], leftW, ellipsis)
		}
		leftPad := strings.Repeat(" ", max(0, leftW-ansi.StringWidth(leftLine)))

		rightLine := ""
		if i < len(rightWin.lines) {
			rightLine = rightWin.lines[i]
		}
		if rightHasRail && i >= rightWin.pinned {
			text := ansi.Truncate(rightLine, rightRailTextW, ellipsis)
			text += strings.Repeat(" ", max(0, rightRailTextW-ansi.StringWidth(text)))
			glyph, role := uiColumnScrollGlyph(i-rightWin.pinned, rightWin.bodyAvail, rightWin.bodyTotal, rightWin.start)
			rightLine = text + rightRailGap + paint(fg(role), glyph)
		} else {
			rightLine = ansi.Truncate(rightLine, rightSlotW, ellipsis)
		}

		page.line(leftLine + leftPad + divider + rightLine)
	}

	leftMaxX := 1 + leftW
	for _, hit := range left.Hits {
		w := min(hit.W, max(0, leftMaxX-hit.X))
		if w <= 0 {
			continue
		}
		if hit.Y < leftWin.pinned {
			if hit.Y >= 0 && hit.Y+hit.H <= leftWin.pinned {
				page.hit(hit.ID, hit.X, top+hit.Y, w, hit.H)
			}
			continue
		}
		visY := hit.Y - leftWin.start
		if visY >= leftWin.pinned && visY+hit.H <= height {
			page.hit(hit.ID, hit.X, top+visY, w, hit.H)
		}
	}

	rightXOffset := leftW + uiColumnDividerWidth
	rightHitSlotW := rightSlotW
	if rightHasRail {
		rightHitSlotW = rightRailTextW
	}
	rightMaxX := 1 + rightXOffset + rightHitSlotW
	for _, hit := range right.Hits {
		tx := hit.X + rightXOffset
		w := min(hit.W, max(0, rightMaxX-tx))
		if w <= 0 {
			continue
		}
		if hit.Y < rightWin.pinned {
			if hit.Y >= 0 && hit.Y+hit.H <= rightWin.pinned {
				page.hit(hit.ID, tx, top+hit.Y, w, hit.H)
			}
			continue
		}
		visY := hit.Y - rightWin.start
		if visY >= rightWin.pinned && visY+hit.H <= height {
			page.hit(hit.ID, tx, top+visY, w, hit.H)
		}
	}

	// Register pane-level fallback click targets after specific item hits so
	// item hits keep priority in uiPage.target(x, y).
	if opts.LeftPaneID != "" {
		page.hit(opts.LeftPaneID, 1, top, leftW, height)
	}
	if opts.RightPaneID != "" {
		page.hit(opts.RightPaneID, 1+rightXOffset, top, rightSlotW, height)
	}

	return uiColumnsResult{
		LeftStart:      leftWin.start,
		LeftMaxScroll:  leftWin.maxScroll,
		RightStart:     rightWin.start,
		RightMaxScroll: rightWin.maxScroll,
	}
}

// uiSingleColumnOptions controls narrow single-column windowing when a screen
// collapses below the dual-column breakpoint.
type uiSingleColumnOptions struct {
	Height    int
	Focus     int
	Scroll    int
	UseScroll bool
}

// uiSingleColumnResult reports the clamped scroll offset and scroll bound from
// single-column windowing.
type uiSingleColumnResult struct {
	Start     int
	MaxScroll int
}

// singleColumn renders a scratch uiPage into page for exactly opts.Height rows,
// preserving a 1-cell breathing gap before the right-edge scroll rail whenever
// narrow content overflows, and translating visible mouse hits cleanly.
func (page *uiPage) singleColumn(pane uiPage, opts uiSingleColumnOptions) uiSingleColumnResult {
	height := opts.Height
	if height <= 0 {
		return uiSingleColumnResult{}
	}
	top := len(page.Lines)
	slotW := max(1, page.Width-2)
	needsGap := uiColumnNeedsRailGap(page.Width, slotW)
	railTextW := slotW
	railGap := ""
	if needsGap {
		railTextW = max(1, slotW-1)
		railGap = " "
	}

	pinned := min(max(0, pane.PinnedTop), min(len(pane.Lines), max(0, height-1)))
	hasRail := len(pane.Lines)-pinned > max(1, height-pinned)
	viewportW := slotW
	if hasRail {
		viewportW = railTextW
	}
	win := windowColumnPane(pane, height, viewportW, opts.UseScroll, opts.Focus, opts.Scroll)
	ellipsis := uiColumnEllipsis()

	for i := 0; i < height; i++ {
		line := ""
		if i < len(win.lines) {
			line = win.lines[i]
		}
		if hasRail && i >= win.pinned {
			text := ansi.Truncate(line, railTextW, ellipsis)
			text += strings.Repeat(" ", max(0, railTextW-ansi.StringWidth(text)))
			glyph, role := uiColumnScrollGlyph(i-win.pinned, win.bodyAvail, win.bodyTotal, win.start)
			// Match uiPage.scrollRail geometry (slotW text + 1-cell rail = page.Width-1
			// before page.view prepends the 1-cell left margin).
			page.Lines = append(page.Lines, text+railGap+paint(fg(role), glyph))
		} else {
			page.line(ansi.Truncate(line, slotW, ellipsis))
		}
	}

	hitSlotW := slotW
	if hasRail {
		hitSlotW = railTextW
	}
	maxX := 1 + hitSlotW
	for _, hit := range pane.Hits {
		w := min(hit.W, max(0, maxX-hit.X))
		if w <= 0 {
			continue
		}
		if hit.Y < win.pinned {
			if hit.Y >= 0 && hit.Y+hit.H <= win.pinned {
				page.hit(hit.ID, hit.X, top+hit.Y, w, hit.H)
			}
			continue
		}
		visY := hit.Y - win.start
		if visY >= win.pinned && visY+hit.H <= height {
			page.hit(hit.ID, hit.X, top+visY, w, hit.H)
		}
	}

	return uiSingleColumnResult{
		Start:     win.start,
		MaxScroll: win.maxScroll,
	}
}
