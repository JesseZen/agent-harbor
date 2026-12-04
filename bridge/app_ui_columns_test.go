package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestUIColumnsMinimalExample(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	_ = os.Unsetenv("NO_COLOR")

	page := newUIPage(100, 14)
	page.title("Minimal Columns")
	bodyH := 10
	layout := resolveUIColumnLayout(page.Width, bodyH, uiColumnsSpec{})
	if !layout.Split {
		t.Fatalf("expected 100x14 to split, got %+v", layout)
	}
	left, right := layout.newPanes()
	left.groupBand("Items", "2")
	left.PinnedTop = 1
	left.line("> Alpha")
	left.hit("item:alpha", 1, 1, left.Width-2, 1)
	left.line("  Beta")
	left.hit("item:beta", 1, 2, left.Width-2, 1)

	right.columnHeader("Alpha", true)
	right.line("Details for Alpha")

	res := page.columns(left, right, uiColumnsOptions{
		Height:      bodyH,
		LeftFocus:   1,
		RightScroll: 0,
		RightPaneID: "pane:right",
	})
	if res.RightMaxScroll != 0 {
		t.Fatalf("expected RightMaxScroll=0 for short right pane, got %d", res.RightMaxScroll)
	}
	out := page.finish(0)
	plain := cleanUI(out.view())
	if !strings.Contains(plain, "│") || !strings.Contains(plain, "▸ Alpha") || !strings.Contains(plain, "Details for Alpha") {
		t.Fatalf("minimal columns render missing expected content:\n%s", plain)
	}
	if got := out.target(2, 2); got != "item:alpha" {
		t.Fatalf("expected left hit item:alpha at (2,2), got %q", got)
	}
	rightX := 1 + layout.LeftWidth + uiColumnDividerWidth + 2
	if got := out.target(rightX, 2); got != "pane:right" {
		t.Fatalf("expected right pane fallback hit at (%d,2), got %q", rightX, got)
	}
}

func TestUIColumnsBreakpointsProportionsAndNarrowFallback(t *testing.T) {
	// Default breakpoint: >= 90 width and >= 8 height.
	wide160 := resolveUIColumnLayout(160, 30, uiColumnsSpec{})
	if !wide160.Split || wide160.LeftWidth != 44 || wide160.RightWidth != 160-2-44-3 {
		t.Fatalf("unexpected 160 layout: %+v", wide160)
	}
	wide100 := resolveUIColumnLayout(100, 20, uiColumnsSpec{})
	if !wide100.Split || wide100.LeftWidth != 42 || wide100.RightWidth != 100-2-42-3 {
		t.Fatalf("unexpected 100 layout: %+v", wide100)
	}
	wide90 := resolveUIColumnLayout(90, 8, uiColumnsSpec{})
	if !wide90.Split || wide90.LeftWidth < 32 || wide90.RightWidth < 24 {
		t.Fatalf("unexpected 90x8 layout: %+v", wide90)
	}

	// Narrow widths (< 90, 80x24, 60x24) and short heights must fall back to single-column.
	for _, tc := range [][2]int{{89, 24}, {80, 24}, {60, 24}, {100, 7}} {
		got := resolveUIColumnLayout(tc[0], tc[1], uiColumnsSpec{})
		if got.Split {
			t.Fatalf("expected %dx%d to fall back to single-column, got %+v", tc[0], tc[1], got)
		}
	}

	// Options proportions: MinHeight 12 (capacity >= 13), LeftPercent 43, MinLeft 42, MaxLeft 50.
	optSpec := uiColumnsSpec{MinWidth: 90, MinHeight: 12, LeftPercent: 43, MinLeft: 42, MaxLeft: 50, MinRight: 24}
	if resolveUIColumnLayout(100, 11, optSpec).Split {
		t.Fatal("Options spec should not split when bodyH < 12")
	}
	opt100 := resolveUIColumnLayout(100, 12, optSpec)
	if !opt100.Split || opt100.LeftWidth != 43 {
		t.Fatalf("Options 100 expected LeftWidth=43, got %+v", opt100)
	}
	opt160 := resolveUIColumnLayout(160, 20, optSpec)
	if !opt160.Split || opt160.LeftWidth != 50 {
		t.Fatalf("Options 160 expected LeftWidth=50, got %+v", opt160)
	}

	// Single-column fallback with overflow at 60x24 preserves 1-cell breathing gap before scrollRail.
	for _, w := range []int{80, 60} {
		page := newUIPage(w, 12)
		page.title("Narrow List")
		layout := resolveUIColumnLayout(w, 8, uiColumnsSpec{})
		narrow := layout.newSinglePane()
		for i := 0; i < 20; i++ {
			narrow.hit(fmt.Sprintf("row:%d", i), 1, i, narrow.Width-2, 1)
			narrow.line(fmt.Sprintf("Row %02d %s 80%%", i, strings.Repeat("x", w)))
		}
		res := page.singleColumn(narrow, uiSingleColumnOptions{Height: 8, Focus: 12})
		if res.MaxScroll != 12 {
			t.Fatalf("width %d: expected MaxScroll=12, got %d", w, res.MaxScroll)
		}
		out := page.finish(0)
		raw := out.view()
		plain := cleanUI(raw)
		for idx, rawLine := range strings.Split(raw, "\n") {
			if cw := ansi.StringWidth(rawLine); cw > w {
				t.Fatalf("width %d line %d overflowed (%d > %d): %q", w, idx, cw, w, rawLine)
			}
			line := ansi.Strip(rawLine)
			if strings.Contains(line, "…█") || strings.Contains(line, "…│") || strings.Contains(line, "80%█") {
				t.Fatalf("width %d line %d collided text/ellipsis with scrollRail: %q", w, idx, line)
			}
		}
		if !strings.Contains(plain, "█") {
			t.Fatalf("width %d narrow fallback missing scrollRail thumb:\n%s", w, plain)
		}
		// Row 12 is scrolled into view at the bottom of the 8-row body (title is row 0, body rows 1..8).
		if got := out.target(2, 8); got != "row:12" {
			t.Fatalf("width %d: expected row:12 hit at (2,8), got %q", w, got)
		}
	}
}

func TestUIColumnsFullHeightDividerHeaderStylesASCIIAndNoColor(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")

	// 1. Color mode: full-height divider (exact height rows), active vs inactive headers.
	t.Setenv("AGENT_HARBOR_ASCII", "")
	_ = os.Unsetenv("NO_COLOR")

	activeHead := columnHeaderLine("Details", "", true)
	inactiveHead := columnHeaderLine("Details", "", false)
	if !strings.Contains(cleanUI(activeHead), "▸ Details") {
		t.Fatalf("active header missing ▸ prefix: %q", cleanUI(activeHead))
	}
	if strings.Contains(cleanUI(inactiveHead), "▸") || !strings.Contains(cleanUI(inactiveHead), "Details") {
		t.Fatalf("inactive header should omit ▸ prefix: %q", cleanUI(inactiveHead))
	}
	if activeHead == inactiveHead {
		t.Fatal("active and inactive headers must differ in color styling")
	}

	page := newUIPage(100, 14)
	page.title("Full Height")
	layout := resolveUIColumnLayout(100, 10, uiColumnsSpec{})
	left, right := layout.newPanes()
	// Overflow left (25 lines) and underflow right (2 lines) -> must emit exact 10 body rows with 10 dividers!
	for i := 0; i < 25; i++ {
		left.line(fmt.Sprintf("Left %02d", i))
	}
	right.columnHeader("Right", true)
	right.line("Only two lines")

	page.columns(left, right, uiColumnsOptions{Height: 10, LeftFocus: 0})
	if got := len(page.Lines) - 1; got != 10 {
		t.Fatalf("expected exact 10 body rows, got %d", got)
	}
	for i := 1; i <= 10; i++ {
		if !strings.Contains(cleanUI(page.Lines[i]), " │ ") {
			t.Fatalf("row %d missing full-height divider │: %q", i, cleanUI(page.Lines[i]))
		}
	}

	// 2. ASCII mode: emits " | " divider, "> " active header, "|"/":" rail.
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	asciiPage := newUIPage(100, 12)
	asciiPage.title("ASCII")
	l2, r2 := layout.newPanes()
	l2.line("> Item 1")
	r2.columnHeader("Pane", true)
	r2.PinnedTop = 1
	for i := 0; i < 20; i++ {
		r2.line(fmt.Sprintf("Detail line %02d %s", i, strings.Repeat("z", 60)))
	}
	asciiPage.columns(l2, r2, uiColumnsOptions{Height: 8, RightScroll: 3})
	asciiOut := asciiPage.finish(0).view()
	asciiPlain := ansi.Strip(asciiOut)
	if strings.Contains(asciiPlain, "│") || strings.Contains(asciiPlain, "▸") || strings.Contains(asciiPlain, "█") {
		t.Fatalf("ASCII mode leaked unicode chrome:\n%s", asciiPlain)
	}
	if !strings.Contains(asciiPlain, " | ") || !strings.Contains(asciiPlain, "> Pane") || !strings.Contains(asciiPlain, ". | ") || !strings.Contains(asciiPlain, ". : ") {
		t.Fatalf("ASCII mode missing divider, > Pane, or |/: rail:\n%s", asciiPlain)
	}

	// 3. NO_COLOR=1 mode: zero ANSI escape sequences.
	t.Setenv("AGENT_HARBOR_ASCII", "")
	t.Setenv("NO_COLOR", "1")
	ncPage := newUIPage(100, 12)
	ncPage.title("No Color")
	l3, r3 := layout.newPanes()
	l3.groupBand("Group", "1")
	l3.line("> Item 1")
	r3.columnHeader("Pane", false)
	for i := 0; i < 15; i++ {
		r3.line(fmt.Sprintf("Line %d", i))
	}
	ncPage.columns(l3, r3, uiColumnsOptions{Height: 8, RightScroll: 2})
	ncOut := ncPage.finish(0).view()
	if strings.Contains(ncOut, "\x1b[") {
		t.Fatalf("NO_COLOR=1 unexpectedly emitted ANSI escapes:\n%q", ncOut)
	}
}

func TestUIColumnsRightViewportScrollRailGapAndDeepHits(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = oldProfile }()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	_ = os.Unsetenv("NO_COLOR")

	// Width 100 -> rightSlotW = 53 (< 90), so 1-cell breathing gap before scrollRail MUST apply.
	const height = 10
	layout := resolveUIColumnLayout(100, height, uiColumnsSpec{})
	if !layout.Split || layout.RightWidth >= 90 {
		t.Fatalf("expected split with rightSlotW < 90, got %+v", layout)
	}

	buildPage := func(rightScroll int, leftFocus int) (uiPage, uiColumnsResult) {
		page := newUIPage(100, 14)
		page.title("Viewport & Deep Hits")
		left, right := layout.newPanes()
		left.groupBand("Clients", "40")
		left.PinnedTop = 1
		for i := 0; i < 40; i++ {
			y := len(left.Lines)
			left.hit(fmt.Sprintf("left:%d", i), 1, y, left.Width-2, 1)
			left.line(fmt.Sprintf("Client %02d", i))
		}
		right.columnHeader("Deep Details", true)
		right.PinnedTop = 1
		for i := 0; i < 40; i++ {
			y := len(right.Lines)
			right.hit(fmt.Sprintf("right:%d", i), 1, y, right.Width-2, 1)
			// Long line ending in 80% so truncation/rail collision would trigger if gap were missing.
			right.line(fmt.Sprintf("Detail %02d %s 80%%", i, strings.Repeat("a", layout.RightWidth)))
		}
		res := page.columns(left, right, uiColumnsOptions{
			Height:      height,
			LeftFocus:   leftFocus,
			RightScroll: rightScroll,
			RightPaneID: "pane:right",
		})
		return page.finish(0), res
	}

	// Scroll right pane down past row 30 (deep hits beyond capacity!).
	_, probeRes := buildPage(0, 1)
	wantMax := 40 - (height - 1) // 40 body rows, 9 visible body rows -> 31
	if probeRes.RightMaxScroll != wantMax {
		t.Fatalf("expected RightMaxScroll=%d, got %d", wantMax, probeRes.RightMaxScroll)
	}

	// Clamp scroll beyond bottom must not accumulate phantom offset.
	clamped := clampScroll(probeRes.RightMaxScroll, 10, probeRes.RightMaxScroll)
	if clamped != probeRes.RightMaxScroll {
		t.Fatalf("clampScroll exceeded max: got %d want %d", clamped, probeRes.RightMaxScroll)
	}

	// Scroll to row 31 on left (focus index 32 including pinned band) and row 30 on right.
	out, res := buildPage(30, 32)
	if res.RightStart != 30 {
		t.Fatalf("expected RightStart=30, got %d", res.RightStart)
	}
	raw := out.view()
	plain := cleanUI(raw)
	if !strings.Contains(plain, "Detail 35") || !strings.Contains(plain, "Client 31") {
		t.Fatalf("scrolled content missing expected deep rows:\n%s", plain)
	}
	for idx, rawLine := range strings.Split(raw, "\n") {
		if w := ansi.StringWidth(rawLine); w > 100 {
			t.Fatalf("line %d overflowed width 100 (%d): %q", idx, w, rawLine)
		}
		line := ansi.Strip(rawLine)
		if strings.Contains(line, "…█") || strings.Contains(line, "…│") || strings.Contains(line, "80%█") || strings.Contains(line, "80%│") {
			t.Fatalf("line %d touched scrollRail without 1-cell breathing gap: %q", idx, line)
		}
	}

	// Verify mouse hit translation cell-for-cell:
	// Row 0 = title, Row 1 = pinned header, Row 2 = first scrolled body item (right:30).
	rightX := 1 + layout.LeftWidth + uiColumnDividerWidth + 2
	if got := out.target(rightX, 2); got != "right:30" {
		t.Fatalf("expected translated right:30 hit at (%d,2), got %q", rightX, got)
	}
	if got := out.target(rightX, 7); got != "right:35" {
		t.Fatalf("expected translated right:35 hit at (%d,7), got %q", rightX, got)
	}
	// Left pane focused item 31 (line index 32) sits at the bottom of the 9-row body (row 10 = 1 title + 1 pinned + 8).
	if got := out.target(2, 10); got != "left:31" {
		t.Fatalf("expected translated left:31 hit at (2,10), got %q", got)
	}
	// Neither the 1-cell breathing gap nor the scrollRail cell should register as an item hit.
	railX := 1 + layout.LeftWidth + uiColumnDividerWidth + layout.RightWidth - 1
	gapX := railX - 1
	if got := out.target(gapX, 2); got == "right:30" {
		t.Fatalf("breathing gap cell (%d,2) should not match item hit right:30", gapX)
	}
	if got := out.target(railX, 2); got == "right:30" {
		t.Fatalf("scrollRail cell (%d,2) should not match item hit right:30", railX)
	}
}

func TestUIColumnsNoSpuriousEllipsisOnShortOrBlankViewportLines(t *testing.T) {
	for _, overflow := range []bool{false, true} {
		page := newUIPage(100, 18)
		bodyH := 12
		layout := resolveUIColumnLayout(page.Width, bodyH, optionsColumnsSpec())
		if !layout.Split {
			t.Fatal("expected split layout at 100x18")
		}
		left, right := layout.newPanes()
		left.line("> Codex")
		right.columnHeader("Sandbox", false)
		right.PinnedTop = 1
		right.line("")
		right.listRow("choice:0", "●", "Inherited", "", uiRowStyle{selected: true})
		if overflow {
			for i := 1; i <= 16; i++ {
				right.listRow(fmt.Sprintf("choice:%d", i), " ", fmt.Sprintf("Choice %d", i), "", uiRowStyle{})
			}
		}
		page.columns(left, right, uiColumnsOptions{
			Height:        bodyH,
			UseRightFocus: false,
			RightScroll:   0,
		})
		plain := ansi.Strip(page.finish(0).view())
		if strings.Contains(plain, "…") {
			t.Fatalf("overflow=%v unexpectedly rendered spurious ellipsis on short/blank rows:\n%s", overflow, plain)
		}
	}
}

func TestUIColumnsViewportExpandsEmbeddedLineEndings(t *testing.T) {
	lines := []string{"A\r\nB", "C"}
	visible, start, maxScroll := renderViewportLines(lines, 3, 1, 1)
	if start != 1 || maxScroll != 2 || len(visible) != 1 || visible[0] != "B  " {
		t.Fatalf("viewport = %q, start=%d max=%d", visible, start, maxScroll)
	}

	pane := newUIPage(60, 8)
	pane.Lines = lines
	single := newUIPage(60, 8)
	result := single.singleColumn(pane, uiSingleColumnOptions{Height: 2, Scroll: 1, UseScroll: true})
	if result.Start != 1 || result.MaxScroll != 1 || len(single.Lines) != 2 ||
		!strings.HasPrefix(ansi.Strip(single.Lines[0]), "B ") || !strings.HasPrefix(ansi.Strip(single.Lines[1]), "C ") {
		t.Fatalf("single column = %q, result=%+v", single.Lines, result)
	}

	split := newUIPage(100, 8)
	left := newUIPage(35, 8)
	columns := split.columns(left, pane, uiColumnsOptions{Height: 2, RightScroll: 1})
	if columns.RightStart != 1 || columns.RightMaxScroll != 1 ||
		!strings.Contains(ansi.Strip(split.Lines[0]), "B ") || !strings.Contains(ansi.Strip(split.Lines[1]), "C ") {
		t.Fatalf("right column = %q, result=%+v", split.Lines, columns)
	}
}
