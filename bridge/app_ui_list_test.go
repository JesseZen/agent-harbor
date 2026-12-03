package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func setTestColorProfile(t *testing.T, noColor, ascii bool) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	if noColor {
		t.Setenv("NO_COLOR", "1")
		lipgloss.SetColorProfile(termenv.Ascii)
	} else {
		t.Setenv("NO_COLOR", "")
		_ = os.Unsetenv("NO_COLOR")
		lipgloss.SetColorProfile(termenv.TrueColor)
	}
	if ascii {
		t.Setenv("AGENT_HARBOR_ASCII", "1")
	} else {
		t.Setenv("AGENT_HARBOR_ASCII", "")
		_ = os.Unsetenv("AGENT_HARBOR_ASCII")
	}
}

func assertListNarrowScrollRailGap(t *testing.T, plainView string, width int, label string) {
	t.Helper()
	if width >= 90 || width <= 16 {
		return
	}
	for row, ln := range strings.Split(plainView, "\n") {
		if ansi.StringWidth(ln) < width {
			continue
		}
		runes := []rune(ln)
		if len(runes) < 2 {
			continue
		}
		last := runes[len(runes)-1]
		if last != '█' && last != '│' && last != ':' && last != '|' {
			continue
		}
		if runes[len(runes)-2] != ' ' {
			t.Fatalf("%s width=%d row=%d touched scroll rail without 1-cell breathing gap: %q", label, width, row, ln)
		}
	}
}

func TestUIListMinimalExample(t *testing.T) {
	setTestColorProfile(t, true, false)

	var state uiListState
	items := []uiListItem{
		{ID: "item:a", Label: "Alpha", Value: "Primary", Row: uiRowStyle{cursor: state.Cursor == 0}},
		{ID: "item:b", Label: "Beta", Value: "Secondary", Row: uiRowStyle{cursor: state.Cursor == 1}},
	}
	p := newUIPage(80, 24)
	p.list(uiListSpec{
		Items:     items,
		Height:    10,
		Cursor:    state.Cursor,
		Query:     state.Query,
		EmptyText: "No items.",
	})

	if len(p.Lines) != 2 {
		t.Fatalf("expected 2 rendered lines, got %d", len(p.Lines))
	}
	// Verify clean alignment without wasted 4-space empty-icon gap: "> Alpha" directly.
	if !strings.HasPrefix(p.Lines[0], "> Alpha  ") {
		t.Fatalf("expected '> Alpha  ' without empty-icon gap, got %q", p.Lines[0])
	}
	if !strings.HasPrefix(p.Lines[1], "  Beta  ") {
		t.Fatalf("expected '  Beta  ' alignment, got %q", p.Lines[1])
	}
	if p.MaxScroll != 0 || p.ListStart != 0 {
		t.Fatalf("expected MaxScroll=0 ListStart=0, got max=%d start=%d", p.MaxScroll, p.ListStart)
	}
	hitA, okA := findPageHit(p, "item:a")
	hitB, okB := findPageHit(p, "item:b")
	if !okA || !okB || hitA.Y != 0 || hitB.Y != 1 || hitA.X != 1 || hitA.W != uiListLineWidth(80) {
		t.Fatalf("unexpected hit rects: a=%+v(%v) b=%+v(%v)", hitA, okA, hitB, okB)
	}
}

func TestUIListEmptyStateAndIconAlignment(t *testing.T) {
	setTestColorProfile(t, true, false)

	empty := newUIPage(80, 12)
	empty.list(uiListSpec{
		Items:     nil,
		Height:    6,
		EmptyText: "No matching items.",
	})
	if len(empty.Lines) != 1 || !strings.Contains(empty.Lines[0], "No matching items.") {
		t.Fatalf("expected single empty state line, got %+v", empty.Lines)
	}
	if empty.MaxScroll != 0 || empty.ListStart != 0 || len(empty.Hits) != 0 {
		t.Fatalf("expected empty list zero scroll & hits, got max=%d start=%d hits=%d", empty.MaxScroll, empty.ListStart, len(empty.Hits))
	}

	withIcon := newUIPage(80, 12)
	withIcon.list(uiListSpec{
		Items: []uiListItem{
			{ID: "i:1", Icon: "✓", Label: "Selected", Value: "Active", Row: uiRowStyle{cursor: true, selected: true}},
			{ID: "i:2", Icon: "", Label: "Other", Value: "Idle"},
		},
		Height: 6,
		Cursor: 0,
	})
	if !strings.HasPrefix(withIcon.Lines[0], "> ✓ Selected") {
		t.Fatalf("expected '> ✓ Selected', got %q", withIcon.Lines[0])
	}
	if !strings.HasPrefix(withIcon.Lines[1], "    Other") {
		t.Fatalf("expected aligned '    Other' under 'Selected', got %q", withIcon.Lines[1])
	}
}

func TestUIListGroupedWindowingPullInAndViewportClamping(t *testing.T) {
	setTestColorProfile(t, true, false)

	var items []uiListItem
	for g := 0; g < 3; g++ {
		gk := fmt.Sprintf("g%d", g)
		gt := fmt.Sprintf("Group %d", g)
		for i := 0; i < 4; i++ {
			items = append(items, uiListItem{
				ID:         fmt.Sprintf("item:%d:%d", g, i),
				Label:      fmt.Sprintf("model-%d-%d", g, i),
				Value:      fmt.Sprintf("desc %d-%d", g, i),
				GroupKey:   gk,
				GroupTitle: gt,
			})
		}
	}
	// Visual rows: 3 group headers + 12 items = 15 visual rows.
	// Group 0: hdr@0, items@1..4 (idx 0..3)
	// Group 1: hdr@5, items@6..9 (idx 4..7)
	// Group 2: hdr@10, items@11..14 (idx 8..11)

	// 1. Pull-in at group boundary: ListStartFn returns 6 (first item of Group 1),
	// cursor is item 5 (visual 7). 7 - (6 - 1) = 2 < capacity(5), so start decrements to 5!
	p := newUIPage(100, 20)
	p.list(uiListSpec{
		Items:      items,
		Height:     5,
		Cursor:     5,
		ShowGroups: true,
		ListStartFn: func(cursorVisualIdx, capacity int) int {
			return 6
		},
	})
	if p.ListStart != 5 {
		t.Fatalf("expected group-band pull-in start=5, got %d", p.ListStart)
	}
	if p.MaxScroll != 10 {
		t.Fatalf("expected MaxScroll=10 (15-5), got %d", p.MaxScroll)
	}
	if !strings.Contains(p.Lines[0], "Group 1 (4)") {
		t.Fatalf("expected Group 1 header pulled to top row, got %q", p.Lines[0])
	}
	// Group header row (Y=0) must NOT register a hit target; first item hit must be at Y=1.
	if got := p.target(2, 0); got != "" {
		t.Fatalf("expected group header row to have no hit target, got %q", got)
	}
	if got := p.target(2, 1); got != "item:1:0" {
		t.Fatalf("expected item:1:0 hit at Y=1, got %q", got)
	}

	// 2. Viewport clamping: oversized start from ListStartFn clamps cleanly to maxScroll (10).
	clamped := newUIPage(100, 20)
	clamped.list(uiListSpec{
		Items:      items,
		Height:     5,
		Cursor:     11,
		ShowGroups: true,
		ListStartFn: func(cursorVisualIdx, capacity int) int {
			return 999
		},
	})
	if clamped.ListStart != 10 {
		t.Fatalf("expected clamped ListStart=10, got %d", clamped.ListStart)
	}
	if len(clamped.Lines) != 5 {
		t.Fatalf("expected 5 visible lines, got %d", len(clamped.Lines))
	}
	if !strings.Contains(clamped.Lines[0], "Group 2 (4)") {
		t.Fatalf("expected Group 2 header at clamped top, got %q", clamped.Lines[0])
	}

	// 3. Flat mode: no group headers, 12 visual rows, height 5 -> maxScroll = 7.
	flat := newUIPage(100, 20)
	flat.list(uiListSpec{
		Items:      items,
		Height:     5,
		Cursor:     11,
		ShowGroups: false,
	})
	if flat.MaxScroll != 7 || flat.ListStart != 7 {
		t.Fatalf("flat window expected MaxScroll=7 ListStart=7, got max=%d start=%d", flat.MaxScroll, flat.ListStart)
	}
	if strings.Contains(strings.Join(flat.Lines, "\n"), "Group ") {
		t.Fatalf("flat list should not render group headers:\n%s", strings.Join(flat.Lines, "\n"))
	}

	// 4. Pinned window via WindowStartFn must NOT pull in hidden group header on click 1
	// (preventing a clicked row right below a hidden group band from shifting Y before click 2).
	pinnedPage := newUIPage(100, 20)
	pinnedPage.list(uiListSpec{
		Items:      items,
		Height:     5,
		Cursor:     5, // visual 7; without pin, start=6 would pull in Group 1 header at visual 5
		ShowGroups: true,
		WindowStartFn: func(cursorVisualIdx, capacity int) (int, bool) {
			return 6, true
		},
	})
	if pinnedPage.ListStart != 6 {
		t.Fatalf("expected pinned WindowStartFn to preserve ListStart=6 without group-band shift, got %d", pinnedPage.ListStart)
	}
	if got := pinnedPage.target(2, 1); got != "item:1:1" {
		t.Fatalf("expected item:1:1 stable at Y=1 under pinned window, got %q", got)
	}

	// 5. Narrow 41-col popup preserves 17-char model IDs (e.g. aihub/gpt-6.2-sol) by shortening metadata first.
	narrowModels := newUIPage(41, 14)
	narrowModels.list(uiListSpec{
		Items: []uiListItem{
			{ID: "m:1", Label: "aihub/gpt-6.2-sol", Value: "Balanced reasoning model", Row: uiRowStyle{cursor: true}},
			{ID: "m:2", Label: "aihub/gpt-6.1-codex", Value: "Fast coding specialist"},
		},
		Height: 4,
		Cursor: 0,
	})
	if !strings.Contains(narrowModels.Lines[0], "aihub/gpt-6.2-sol") || !strings.Contains(narrowModels.Lines[1], "aihub/gpt-6.1-codex") {
		t.Fatalf("expected full model IDs preserved at 41 cols:\n%s", strings.Join(narrowModels.Lines, "\n"))
	}
}

func TestUIListStateNavigationLayeredEscAndTwoStepClickPinList(t *testing.T) {
	var st uiListState
	input := textinput.New()

	// Navigation when not searching: down/j, up/k, pgdown/pgup, end/home, wheel.
	_, handled, exit := st.HandleKey(tea.KeyMsg{Type: tea.KeyDown}, 20, 5, &input)
	if !handled || exit || st.Cursor != 1 {
		t.Fatalf("down failed: handled=%v exit=%v cursor=%d", handled, exit, st.Cursor)
	}
	st.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")}, 20, 5, &input)
	if st.Cursor != 2 {
		t.Fatalf("j expected cursor 2, got %d", st.Cursor)
	}
	st.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")}, 20, 5, &input)
	if st.Cursor != 1 {
		t.Fatalf("k expected cursor 1, got %d", st.Cursor)
	}
	st.HandleKey(tea.KeyMsg{Type: tea.KeyPgDown}, 20, 5, &input)
	if st.Cursor != 6 {
		t.Fatalf("pgdown expected cursor 6, got %d", st.Cursor)
	}
	st.HandleKey(tea.KeyMsg{Type: tea.KeyPgUp}, 20, 5, &input)
	if st.Cursor != 1 {
		t.Fatalf("pgup expected cursor 1, got %d", st.Cursor)
	}
	st.HandleKey(tea.KeyMsg{Type: tea.KeyEnd}, 20, 5, &input)
	if st.Cursor != 19 {
		t.Fatalf("end expected cursor 19, got %d", st.Cursor)
	}
	st.HandleKey(tea.KeyMsg{Type: tea.KeyHome}, 20, 5, &input)
	if st.Cursor != 0 {
		t.Fatalf("home expected cursor 0, got %d", st.Cursor)
	}
	if !st.HandleWheel(tea.MouseMsg{Button: tea.MouseButtonWheelDown}, 20) || st.Cursor != 1 {
		t.Fatalf("wheel down expected cursor 1, got %d", st.Cursor)
	}
	if !st.HandleWheel(tea.MouseMsg{Button: tea.MouseButtonWheelUp}, 20) || st.Cursor != 0 {
		t.Fatalf("wheel up expected cursor 0, got %d", st.Cursor)
	}

	// '/' focuses search; typing updates query & resets cursor; ↑/↓ moves cursor while search stays focused!
	st.Cursor = 4
	st.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")}, 20, 5, &input)
	if !st.Searching {
		t.Fatal("expected '/' to focus search")
	}
	for _, r := range "gpt" {
		st.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}, 20, 5, &input)
	}
	if st.Query != "gpt" || st.Cursor != 0 || !st.Searching {
		t.Fatalf("expected query=gpt cursor=0 searching=true, got %+v", st)
	}
	st.HandleKey(tea.KeyMsg{Type: tea.KeyDown}, 20, 5, &input)
	st.HandleKey(tea.KeyMsg{Type: tea.KeyDown}, 20, 5, &input)
	if st.Cursor != 2 || !st.Searching {
		t.Fatalf("expected down while searching to move cursor=2 and keep focus, got %+v", st)
	}
	st.HandleKey(tea.KeyMsg{Type: tea.KeyUp}, 20, 5, &input)
	if st.Cursor != 1 || !st.Searching {
		t.Fatalf("expected up while searching to move cursor=1 and keep focus, got %+v", st)
	}

	// Layered Esc while searching:
	// 1) Non-empty query -> clears query & input, resets cursor=0, stays searching.
	_, handled, exit = st.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, 20, 5, &input)
	if !handled || exit || st.Query != "" || input.Value() != "" || st.Cursor != 0 || !st.Searching {
		t.Fatalf("Esc layer 1 failed: handled=%v exit=%v state=%+v input=%q", handled, exit, st, input.Value())
	}
	// 2) Empty query while searching -> blurs search, stays on screen.
	_, handled, exit = st.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, 20, 5, &input)
	if !handled || exit || st.Searching {
		t.Fatalf("Esc layer 2 failed: handled=%v exit=%v state=%+v", handled, exit, st)
	}
	// 3) Browsing with active filter (after Enter blurred search) -> clears filter, stays on screen.
	st.FocusSearch(&input)
	st.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")}, 20, 5, &input)
	st.HandleKey(tea.KeyMsg{Type: tea.KeyEnter}, 20, 5, &input)
	if st.Searching || st.Query != "x" {
		t.Fatalf("Enter should blur search while preserving query: %+v", st)
	}
	_, handled, exit = st.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, 20, 5, &input)
	if !handled || exit || st.Query != "" {
		t.Fatalf("Esc layer 3 failed: handled=%v exit=%v state=%+v", handled, exit, st)
	}
	// 4) Browsing with empty filter -> exitScreen=true.
	_, handled, exit = st.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, 20, 5, &input)
	if !handled || !exit {
		t.Fatalf("Esc layer 4 expected exitScreen=true: handled=%v exit=%v", handled, exit)
	}

	// Two-step mouse click with pinList anti-jump on a scrolled list.
	items := make([]uiListItem, 16)
	for i := range items {
		items[i] = uiListItem{ID: fmt.Sprintf("row:%d", i), Label: fmt.Sprintf("Item %02d", i)}
	}
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "test-list"
	st = uiListState{Cursor: 12} // scrolled window with height=6 -> start=7 (rows 7..12 visible)

	render := func() uiPage {
		p := newUIPage(80, 16)
		p.title("List")
		for i := range items {
			items[i].Row = uiRowStyle{cursor: i == st.Cursor}
		}
		p.list(uiListSpec{
			Items:       items,
			Height:      6,
			Cursor:      st.Cursor,
			ListStartFn: m.listStart,
		})
		return p
	}

	p1 := render()
	if p1.ListStart != 7 {
		t.Fatalf("expected initial scrolled ListStart=7, got %d", p1.ListStart)
	}
	// Target row:8 (near the top of the scrolled window, currently unfocused).
	hitBefore, ok := findPageHit(p1, "row:8")
	if !ok {
		t.Fatal("expected row:8 hit in scrolled window")
	}
	clickX, clickY := hitBefore.X+2, hitBefore.Y

	// Click 1: focuses row:8 and pins ListStart so the row does NOT jump!
	activate1 := st.ClickRow(8, p1.ListStart, &input, m.pinList)
	if activate1 || st.Cursor != 8 {
		t.Fatalf("first click on unfocused row should focus without activating: activate=%v cursor=%d", activate1, st.Cursor)
	}
	p2 := render()
	hitAfter, ok := findPageHit(p2, "row:8")
	if !ok || hitAfter.Y != clickY {
		t.Fatalf("pinList failed: row:8 jumped from Y=%d to Y=%d (ListStart %d -> %d)", clickY, hitAfter.Y, p1.ListStart, p2.ListStart)
	}
	if got := p2.target(clickX, clickY); got != "row:8" {
		t.Fatalf("expected identical (X=%d,Y=%d) to still hit row:8, got %q", clickX, clickY, got)
	}

	// Click 2 at identical (X, Y): activates row:8 immediately!
	activate2 := st.ClickRow(8, p2.ListStart, &input, m.pinList)
	if !activate2 {
		t.Fatal("second click on already-focused row should return activate=true")
	}
}

func TestUIListStylesHoverSelectedDisabledHighlightAndCJK(t *testing.T) {
	setTestColorProfile(t, false, false)

	p := newUIPage(60, 16)
	items := []uiListItem{
		{ID: "r:cursor", Label: "cursor-model", Value: "Primary", Row: uiRowStyle{cursor: true}},
		{ID: "r:selected", Label: "selected-model", Value: "Applied", Row: uiRowStyle{cursor: true, selected: true}},
		{ID: "r:hovered", Label: "hovered-model", Value: "Hover target", Row: uiRowStyle{hovered: true}},
		{ID: "r:disabled", Label: "disabled-model", Value: "Unavailable", Row: uiRowStyle{disabled: true}},
		{ID: "r:cjk", Label: "中文模型🚢超长名称测试截断验证", Value: "描述信息🚀含宽字符和表情符号边界测试"},
	}
	p.list(uiListSpec{
		Items:  items,
		Height: 8,
		Cursor: 0,
		Query:  "model",
	})

	// Check ANSI semantic palette roles in TrueColor:
	// brand (#80D8CF -> 128;216;207), section (#BEB7F2 -> 190;183;242),
	// selBg (#3A4050 -> 48;2;58;64;80), muted (#777D8C -> 119;125;140).
	if !strings.Contains(p.Lines[0], "128;216;207") {
		t.Fatalf("cursor row missing brand foreground: %q", p.Lines[0])
	}
	if !strings.Contains(p.Lines[1], "190;183;242") {
		t.Fatalf("selected row missing section foreground: %q", p.Lines[1])
	}
	if !strings.Contains(p.Lines[2], "48;2;58;64;80") {
		t.Fatalf("hovered row missing selBg background: %q", p.Lines[2])
	}
	if !strings.Contains(p.Lines[3], "119;125;140") {
		t.Fatalf("disabled row missing muted foreground: %q", p.Lines[3])
	}
	// Disabled row must NOT register a hit target.
	if _, hasDisabledHit := findPageHit(p, "r:disabled"); hasDisabledHit {
		t.Fatal("disabled row must not register a mouse hit target")
	}
	// HighlightSearch applies bold brand to matched chars on non-selected rows, NOT on selected rows.
	if !strings.Contains(p.Lines[2], "\x1b[1;") {
		t.Fatalf("expected highlightSearch bold brand on matching non-selected row: %q", p.Lines[2])
	}
	if strings.Contains(p.Lines[1], "\x1b[1;") {
		t.Fatalf("selected row should preserve section style without highlightSearch override: %q", p.Lines[1])
	}
	// CJK / emoji row must not overflow lineW or page width.
	lineW := uiListLineWidth(60)
	if w := ansi.StringWidth(p.Lines[4]); w > 58 {
		t.Fatalf("CJK/emoji row overflowed content width: %d > 58 (%q)", w, ansi.Strip(p.Lines[4]))
	}
	_ = lineW
	for i, ln := range strings.Split(p.view(), "\n") {
		if w := ansi.StringWidth(ln); w > 60 {
			t.Fatalf("rendered page line %d overflowed width 60: %d (%q)", i, w, ansi.Strip(ln))
		}
	}
}

func TestUIListResponsiveNarrowScrollRailNoColorAndASCII(t *testing.T) {
	widths := []int{160, 104, 80, 60, 57, 46, 41, 36}
	var items []uiListItem
	for g := 0; g < 3; g++ {
		for i := 0; i < 8; i++ {
			items = append(items, uiListItem{
				ID:         fmt.Sprintf("m:%d:%d", g, i),
				Label:      fmt.Sprintf("provider-%d/very-long-model-identifier-%02d-中文", g, i),
				Value:      fmt.Sprintf("Long description text for truncation and scroll rail check #%02d", i),
				GroupKey:   fmt.Sprintf("provider-%d", g),
				GroupTitle: fmt.Sprintf("Provider-%d", g),
				Row:        uiRowStyle{cursor: g == 0 && i == 2, hovered: g == 0 && i == 3},
			})
		}
	}

	forbiddenASCII := []string{"…", "─", "│", "█", "✓", "·", "╭", "╮", "╰", "╯", "⚓"}

	for _, mode := range []struct {
		name    string
		noColor bool
		ascii   bool
	}{
		{name: "color"},
		{name: "no_color", noColor: true},
		{name: "ascii", noColor: true, ascii: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			setTestColorProfile(t, mode.noColor, mode.ascii)
			for _, w := range widths {
				p := newUIPage(w, 12)
				p.title("Catalog")
				p.list(uiListSpec{
					Items:      items,
					Height:     9,
					Cursor:     2,
					ShowGroups: true,
					Query:      "model",
				})
				rendered := p.view()
				if mode.noColor && strings.Contains(rendered, "\x1b") {
					t.Fatalf("mode=%s width=%d emitted ANSI escapes under NO_COLOR=1", mode.name, w)
				}
				plain := ansi.Strip(rendered)
				if mode.ascii {
					for _, glyph := range forbiddenASCII {
						if strings.Contains(plain, glyph) {
							t.Fatalf("mode=%s width=%d leaked Unicode chrome glyph %q:\n%s", mode.name, w, glyph, plain)
						}
					}
				}
				for i, ln := range strings.Split(rendered, "\n") {
					if lw := ansi.StringWidth(ln); lw > w {
						t.Fatalf("mode=%s width=%d line=%d overflow %d > %d (%q)", mode.name, w, i, lw, w, ansi.Strip(ln))
					}
				}
				assertListNarrowScrollRailGap(t, plain, w, fmt.Sprintf("uiList/%s", mode.name))
			}
		})
	}
}
