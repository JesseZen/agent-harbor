package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func sampleMultiSelectOptions() []uiMultiSelectOption {
	return []uiMultiSelectOption{
		{ID: "opt:main", Label: "src/main.go", Hint: "go", Value: "main"},
		{ID: "opt:util", Label: "src/util.go", Hint: "go", Value: "util"},
		{ID: "opt:readme", Label: "README.md", Hint: "docs", Value: "readme"},
		{ID: "opt:mod", Label: "go.mod", Hint: "mod", Value: "mod"},
		{ID: "opt:sum", Label: "go.sum", Hint: "mod", Value: "sum"},
	}
}

func sampleCLIMultiSelectOptions() []uiMultiSelectOption {
	return []uiMultiSelectOption{
		{ID: "cli:codex", Label: "Codex", Hint: "installed · 0.172.0", Value: "codex", Installed: true},
		{ID: "cli:claude", Label: "Claude Code", Hint: "official / npmmirror", Value: "claude"},
		{ID: "cli:agy", Label: "Antigravity", Hint: "install manually on server", Value: "agy", ReadOnly: true},
		{ID: "cli:gemini", Label: "Gemini CLI", Hint: "official / npmmirror", Value: "gemini"},
		{ID: "cli:pi", Label: "Pi", Hint: "official / npmmirror", Value: "pi"},
	}
}

func msKeySpace() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeySpace} }
func msKeyDown() tea.KeyMsg  { return tea.KeyMsg{Type: tea.KeyDown} }

func msVisAt(m uiMultiSelect) (uiMultiSelectOption, bool) {
	vis := m.visible()
	if len(vis) == 0 || m.cursor < 0 || m.cursor >= len(vis) {
		return uiMultiSelectOption{}, false
	}
	return vis[m.cursor], true
}

func TestMultiSelectNewDefaultsAreSafe(t *testing.T) {
	m := newUIMultiSelect()
	if m.Count() != 0 {
		t.Fatalf("fresh uiMultiSelect should have zero checked, got %d", m.Count())
	}
	if got := m.CountSummary("optional"); got != "optional" {
		t.Fatalf("CountSummary(0) = %q, want %q", got, "optional")
	}
	p := newUIPage(48, 10)
	p.multiSelect(m, true, "")
	if len(p.Lines) == 0 || !strings.Contains(ansi.Strip(p.Lines[0]), "(empty)") {
		t.Fatalf("empty multiSelect should render muted empty line, got %q", p.Lines)
	}

	m2 := newUIMultiSelect().WithSize(0, 0)
	if m2.height < 1 || m2.width < 12 {
		t.Fatalf("WithSize(0, 0) should clamp safely, got w=%d h=%d", m2.width, m2.height)
	}
	p2 := newUIPage(48, 10)
	p2.multiSelect(m2, true, "")
	if len(p2.Lines) == 0 {
		t.Fatal("clamped multiSelect should still render output")
	}
}

func TestMultiSelectSpaceTogglesRowUnderCursor(t *testing.T) {
	m := newUIMultiSelect().WithOptions(sampleMultiSelectOptions())
	m, _ = m.Update(msKeySpace())
	if m.Count() != 1 || m.CountSummary("optional") != "1 selected" {
		t.Fatalf("space should check first row, got count=%d summary=%q", m.Count(), m.CountSummary("optional"))
	}
	if !slices.Equal(m.SelectedValues(), []string{"main"}) {
		t.Fatalf("expected [main] checked, got %v", m.SelectedValues())
	}
	// Second space (via uiKey(" ") rune form as well) unchecks it.
	m, _ = m.Update(uiKey(" "))
	if m.Count() != 0 {
		t.Fatalf("second space should uncheck, got count=%d", m.Count())
	}
}

func TestMultiSelectConfirmEmitsCheckedInOriginalOrder(t *testing.T) {
	m := newUIMultiSelect().WithOptions(sampleMultiSelectOptions())
	// Check row 3 (go.mod) then row 0 (main) — out of order on purpose.
	m, _ = m.Update(msKeyDown())
	m, _ = m.Update(msKeyDown())
	m, _ = m.Update(msKeyDown())
	m, _ = m.Update(msKeySpace()) // go.mod
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyHome})
	m, _ = m.Update(msKeySpace()) // main

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("Enter should emit a uiMultiSelectConfirmMsg")
	}
	msg, ok := cmd().(uiMultiSelectConfirmMsg)
	if !ok {
		t.Fatalf("expected uiMultiSelectConfirmMsg, got %T", cmd())
	}
	want := []string{"main", "mod"}
	if !slices.Equal(msg.Values, want) {
		t.Fatalf("order wrong: expected %v, got %v", want, msg.Values)
	}
	if len(msg.Selected) != 2 || msg.Selected[0].Label != "src/main.go" || msg.Selected[1].Label != "go.mod" {
		t.Fatalf("Selected should mirror Values in order, got %+v", msg.Selected)
	}

	// Empty selection is also allowed on Enter.
	empty := newUIMultiSelect().WithOptions(sampleMultiSelectOptions())
	_, emptyCmd := empty.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if emptyCmd == nil {
		t.Fatal("Enter should emit ConfirmMsg even when nothing is checked")
	}
	if emptyMsg := emptyCmd().(uiMultiSelectConfirmMsg); len(emptyMsg.Values) != 0 {
		t.Fatalf("empty selection should confirm with no values, got %v", emptyMsg.Values)
	}
}

func TestMultiSelectEscEmitsCancelMsg(t *testing.T) {
	m := newUIMultiSelect().WithOptions(sampleMultiSelectOptions())
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("Esc should produce a cmd")
	}
	if _, ok := cmd().(uiMultiSelectCancelMsg); !ok {
		t.Fatalf("Esc should emit uiMultiSelectCancelMsg, got %T", cmd())
	}
}

func TestMultiSelectWithOptionsAndWithCheckedSanitizeStaleAndNonSelectable(t *testing.T) {
	// WithChecked ignores Installed and ReadOnly when options are already set.
	m := newUIMultiSelect().
		WithOptions(sampleCLIMultiSelectOptions()).
		WithChecked([]string{"codex", "claude", "agy", "gemini"})
	if !slices.Equal(m.SelectedValues(), []string{"claude", "gemini"}) {
		t.Fatalf("WithChecked should ignore Installed/ReadOnly, got %v", m.SelectedValues())
	}
	if m.IsChecked("codex") || m.IsChecked("agy") {
		t.Fatalf("Installed/ReadOnly options must never report IsChecked=true")
	}

	// Pre-checked values before WithOptions are re-sanitized on WithOptions,
	// dropping stale values AND any Installed/ReadOnly entries.
	m2 := newUIMultiSelect().
		WithChecked([]string{"codex", "claude", "agy", "stale-item"}).
		WithOptions(sampleCLIMultiSelectOptions())
	if !slices.Equal(m2.SelectedValues(), []string{"claude"}) || m2.Count() != 1 {
		t.Fatalf("WithOptions should drop stale and Installed/ReadOnly checks, got %v", m2.SelectedValues())
	}

	// Replacing options drops stale checks and drops items that become Installed/ReadOnly.
	m3 := m2.WithOptions([]uiMultiSelectOption{
		{Label: "Claude Code", Value: "claude", Installed: true},
		{Label: "Pi", Value: "pi"},
	})
	if m3.Count() != 0 || len(m3.SelectedValues()) != 0 {
		t.Fatalf("WithOptions should drop checks on newly Installed items, got %v", m3.SelectedValues())
	}

	// ToggleValue / ToggleCursor return false without mutating on missing, Installed, or ReadOnly.
	m4 := newUIMultiSelect().WithOptions(sampleCLIMultiSelectOptions())
	for _, bad := range []string{"missing", "codex", "agy"} {
		next, ok := m4.ToggleValue(bad)
		if ok || next.Count() != 0 {
			t.Fatalf("ToggleValue(%q) should return false without mutating: ok=%v count=%d", bad, ok, next.Count())
		}
	}
	// Cursor at 0 is Installed (codex); ToggleCursor must return false.
	next, ok := m4.ToggleCursor()
	if ok || next.Count() != 0 {
		t.Fatalf("ToggleCursor on Installed row should return false, got ok=%v count=%d", ok, next.Count())
	}
	// Value falls back to Label when Value is empty.
	mFallback := newUIMultiSelect().WithOptions([]uiMultiSelectOption{{Label: "no-value-here"}})
	mFallback, _ = mFallback.Update(msKeySpace())
	if !slices.Equal(mFallback.SelectedValues(), []string{"no-value-here"}) {
		t.Fatalf("value should fall back to label, got %v", mFallback.SelectedValues())
	}
}

func TestMultiSelectFilterSurvivalAndKeyIsolation(t *testing.T) {
	m := newUIMultiSelect().WithOptions(sampleMultiSelectOptions()).WithFilter(true).WithPlaceholder("Filter files")
	// Typing 'a' feeds filter rather than toggling all.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if m.Count() != 0 || m.Filter() != "a" {
		t.Fatalf("with filter on, 'a' should type into filter, got count=%d filter=%q", m.Count(), m.Filter())
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if m.Filter() != "" {
		t.Fatalf("Backspace should remove rune from filter, got %q", m.Filter())
	}

	// Filter to "go.", walk to go.mod, check it, hide it via narrower filter, clear with Ctrl+U.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("go.")})
	for {
		o, ok := msVisAt(m)
		if !ok {
			t.Fatal("expected visible row while filtered")
		}
		if o.Value == "mod" {
			break
		}
		m, _ = m.Update(msKeyDown())
	}
	m, _ = m.Update(msKeySpace())
	if m.Count() != 1 {
		t.Fatalf("expected go.mod checked, got count %d", m.Count())
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sum")})
	if m.Count() != 1 {
		t.Fatalf("hiding checked row must not drop its check, got %d", m.Count())
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	if m.Filter() != "" || !slices.Equal(m.SelectedValues(), []string{"mod"}) {
		t.Fatalf("check should survive filter cycling, got filter=%q vals=%v", m.Filter(), m.SelectedValues())
	}
}

func TestMultiSelectTabAndAIgnoredByDefaultAndToggleAllVisible(t *testing.T) {
	// Default: neither Tab nor 'a' mutates selection so Harbor Tab focus and 'a Advanced' never collide.
	m := newUIMultiSelect().WithOptions(sampleCLIMultiSelectOptions())
	m, _ = m.Update(msKeyDown()) // cursor on claude (selectable)
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.Count() != 0 {
		t.Fatalf("Tab must be ignored by default, got count=%d", m.Count())
	}
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if m.Count() != 0 {
		t.Fatalf("'a' must be ignored when AllowSelectAllKey is false, got count=%d", m.Count())
	}

	// Explicit ToggleAllVisible checks all visible selectable rows, skipping Installed/ReadOnly.
	m = m.ToggleAllVisible()
	wantSelectable := []string{"claude", "gemini", "pi"}
	if !slices.Equal(m.SelectedValues(), wantSelectable) {
		t.Fatalf("ToggleAllVisible should check only selectable rows %v, got %v", wantSelectable, m.SelectedValues())
	}
	// Second ToggleAllVisible clears them all.
	m = m.ToggleAllVisible()
	if m.Count() != 0 {
		t.Fatalf("second ToggleAllVisible should clear all selectable rows, got %v", m.SelectedValues())
	}

	// Opt-in AllowSelectAllKey enables 'a' in Update (while Tab stays unbound).
	mOpt := newUIMultiSelect().WithOptions(sampleCLIMultiSelectOptions()).WithAllowSelectAllKey(true)
	mOpt, _ = mOpt.Update(tea.KeyMsg{Type: tea.KeyTab})
	if mOpt.Count() != 0 {
		t.Fatalf("Tab must remain ignored even when AllowSelectAllKey is true")
	}
	mOpt, _ = mOpt.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if !slices.Equal(mOpt.SelectedValues(), wantSelectable) {
		t.Fatalf("opt-in 'a' should toggle all selectable rows %v, got %v", wantSelectable, mOpt.SelectedValues())
	}

	// ToggleAllVisible only touches visible rows when filtered, keeping hidden checks intact.
	mFilt := newUIMultiSelect().WithOptions(sampleMultiSelectOptions()).WithChecked([]string{"main"}).WithFilter(true)
	mFilt, _ = mFilt.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("readme")})
	mFilt = mFilt.ToggleAllVisible()
	if !slices.Equal(mFilt.SelectedValues(), []string{"main", "readme"}) {
		t.Fatalf("ToggleAllVisible should add readme and keep hidden main, got %v", mFilt.SelectedValues())
	}

	// Non-key messages are ignored cleanly.
	mSame, cmd := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if mSame.Count() != m.Count() || mSame.Cursor() != m.Cursor() || cmd != nil {
		t.Fatalf("non-key msg should not mutate state or emit cmd")
	}
}

func TestMultiSelectRenderHarborContractNoColorASCIIAndNarrowRail(t *testing.T) {
	prevProfile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prevProfile) })

	// 1. Minimal call example + TrueColor selBg hover contract + no RoundedBorder popover box.
	t.Run("truecolor-hover-vs-cursor-and-minimal-example", func(t *testing.T) {
		t.Setenv("NO_COLOR", "")
		_ = os.Unsetenv("NO_COLOR")
		t.Setenv("AGENT_HARBOR_ASCII", "")
		_ = os.Unsetenv("AGENT_HARBOR_ASCII")
		lipgloss.SetColorProfile(termenv.TrueColor)

		ms := newUIMultiSelect().WithOptions(sampleCLIMultiSelectOptions()).WithChecked([]string{"claude"})
		p := newUIPage(72, 12)
		p.groupBand("AI CLIs", ms.CountSummary("optional"))
		p.multiSelect(ms, true, "")

		// Cursor at row 0 (Codex Installed, not hovered) must NOT emit selBg.
		selBgSeq := termenv.RGBColor(harborPalette["selBg"]).Sequence(true)
		if strings.Contains(p.Lines[1], selBgSeq) {
			t.Fatalf("keyboard cursor without hover must not apply selBg tint: %q", p.Lines[1])
		}
		plain := ansi.Strip(strings.Join(p.Lines, "\n"))
		for _, boxGlyph := range []string{"╭", "╮", "╰", "╯"} {
			if strings.Contains(plain, boxGlyph) {
				t.Fatalf("multiSelect must not render outer RoundedBorder %q:\n%s", boxGlyph, plain)
			}
		}
		for _, want := range []string{"AI CLIs", "1 selected", "> ✓   Codex", "  [✓] Claude Code", "  ·   Antigravity", "  [ ] Gemini CLI"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("missing %q in rendered multiSelect:\n%s", want, plain)
			}
		}

		// Hovering row 1 (Claude Code) applies selBg ONLY to the hovered row.
		pHover := newUIPage(72, 12)
		pHover.multiSelect(ms, true, "cli:claude")
		if strings.Contains(pHover.Lines[0], selBgSeq) {
			t.Fatalf("non-hovered cursor row must not get selBg: %q", pHover.Lines[0])
		}
		if !strings.Contains(pHover.Lines[1], selBgSeq) {
			t.Fatalf("hovered row should apply selBg background tint: %q", pHover.Lines[1])
		}
	})

	// 2. NO_COLOR=1 emits zero ANSI escapes; AGENT_HARBOR_ASCII=1 leaks zero Unicode chrome.
	t.Run("no-color-and-ascii", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("AGENT_HARBOR_ASCII", "")
		_ = os.Unsetenv("AGENT_HARBOR_ASCII")
		lipgloss.SetColorProfile(termenv.Ascii)

		ms := newUIMultiSelect().WithOptions(sampleCLIMultiSelectOptions()).WithChecked([]string{"claude"})
		p := newUIPage(68, 10)
		p.groupBand("AI CLIs", ms.CountSummary("optional"))
		p.multiSelect(ms, true, "cli:claude")
		out := p.view()
		if strings.Contains(out, "\x1b[") {
			t.Fatalf("NO_COLOR=1 emitted ANSI escapes:\n%q", out)
		}
		if !strings.Contains(out, "[✓] Claude Code") || !strings.Contains(out, "> ✓   Codex") {
			t.Fatalf("NO_COLOR=1 missing expected status/checkbox columns:\n%s", out)
		}

		t.Setenv("AGENT_HARBOR_ASCII", "1")
		pASCII := newUIPage(68, 10)
		pASCII.groupBand("AI CLIs", ms.CountSummary("optional"))
		pASCII.multiSelect(ms, true, "")
		outASCII := pASCII.view()
		if strings.Contains(outASCII, "\x1b[") {
			t.Fatalf("ASCII+NO_COLOR emitted ANSI escapes:\n%q", outASCII)
		}
		for _, uni := range []string{"✓", "·", "…", "›", "╭", "╰", "─"} {
			if strings.Contains(outASCII, uni) {
				t.Fatalf("AGENT_HARBOR_ASCII=1 leaked Unicode glyph %q:\n%s", uni, outASCII)
			}
		}
		for _, want := range []string{"> +   Codex", "  [x] Claude Code", "  .   Antigravity", "  [ ] Gemini CLI"} {
			if !strings.Contains(outASCII, want) {
				t.Fatalf("ASCII mode missing %q:\n%s", want, outASCII)
			}
		}
	})

	// 3. Narrow truncation, ANSI control sanitization, mouse hitboxes, and <90 col scroll-rail gap.
	t.Run("narrow-truncation-hits-and-rail-gap", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		t.Setenv("AGENT_HARBOR_ASCII", "")
		_ = os.Unsetenv("AGENT_HARBOR_ASCII")
		lipgloss.SetColorProfile(termenv.Ascii)

		dirty := []uiMultiSelectOption{
			{ID: "cli:codex", Label: "Codex\x1b]0;pwn\x07", Hint: "installed · 0.172.0\x1b[2J", Value: "codex", Installed: true},
			{ID: "cli:claude", Label: "Claude Code Extended Name", Hint: "official / npmmirror / local upload", Value: "claude"},
			{ID: "cli:agy", Label: "Antigravity", Hint: "install manually on server", Value: "agy", ReadOnly: true},
		}
		for _, width := range []int{160, 100, 80, 56, 42, 30, 18, 12, 6} {
			p := newUIPage(width, 10)
			ms := newUIMultiSelect().WithOptions(dirty).WithChecked([]string{"claude"})
			p.multiSelect(ms, true, "")
			joined := strings.Join(p.Lines, "\n")
			if strings.Contains(joined, "\x1b]0;") || strings.Contains(joined, "\x1b[2J") {
				t.Fatalf("width=%d leaked control sequence: %q", width, joined)
			}
			maxAllowed := multiSelectLineWidth(width, 0)
			for i, ln := range p.Lines {
				if w := ansi.StringWidth(ln); w > maxAllowed {
					t.Fatalf("width=%d row %d exceeded maxAllowed %d: got %d (%q)", width, i, maxAllowed, w, ansi.Strip(ln))
				}
			}
		}

		// Mouse hitboxes exist for selectable, Installed, AND ReadOnly rows.
		pHits := newUIPage(72, 10)
		msHits := newUIMultiSelect().WithOptions(sampleCLIMultiSelectOptions())
		pHits.multiSelect(msHits, true, "")
		wantIDs := []string{"cli:codex", "cli:claude", "cli:agy", "cli:gemini", "cli:pi"}
		if len(pHits.Hits) != len(wantIDs) {
			t.Fatalf("got hits=%+v, want %d hits", pHits.Hits, len(wantIDs))
		}
		for i, want := range wantIDs {
			h := pHits.Hits[i]
			if h.ID != want || h.Y != i || h.H != 1 || pHits.target(h.X, h.Y) != want {
				t.Fatalf("hit[%d] mismatch: got %+v, want ID=%q Y=%d", i, h, want, i)
			}
		}

		// Narrow (<90 col) page with active scroll rail keeps a 1-cell space gap before █/│.
		pRail := newUIPage(46, 10)
		pRail.title("Multi-select rail test")
		pRail.PinnedTop = 1
		var many []uiMultiSelectOption
		for i := 0; i < 12; i++ {
			many = append(many, uiMultiSelectOption{
				ID:    "opt:" + string(rune('a'+i)),
				Label: "Claude Code Enterprise Edition",
				Hint:  "official / npmmirror / local upload over ssh",
				Value: string(rune('a' + i)),
			})
		}
		msRail := newUIMultiSelect().WithOptions(many).WithSize(46, 12).WithChecked([]string{"a", "c"})
		pRail.multiSelect(msRail, true, "")
		footer := newUIPage(46, 10)
		footer.shortcuts([]uiAction{{ID: "esc", Label: "Back", Key: "esc"}}, "")
		docked := pRail.withViewportFooter(footer, 10, 0)
		plain := ansi.Strip(docked.view())
		for idx, ln := range strings.Split(plain, "\n") {
			if idx == 0 || idx >= 8 {
				continue
			}
			runes := []rune(ln)
			last := runes[len(runes)-1]
			if (last == '█' || last == '│') && runes[len(runes)-2] != ' ' {
				t.Fatalf("narrow multi-select row %d touched scroll rail without 1-cell gap: %q", idx, ln)
			}
		}
	})
}
