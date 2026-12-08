package main

import (
	tea "charm.land/bubbletea/v2"
	"errors"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func secondaryKey(m harborModel, key tea.KeyPressMsg) harborModel {
	next, _ := m.Update(key)
	return next.(harborModel)
}
func TestSecondaryActionsStayReachableAndScroll(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, size := range [][2]int{{60, 20}, {100, 30}, {160, 45}, {32, 10}} {
		m := newHarborModel(&fakeApplicationService{})
		m.width = size[0]
		m.height = size[1]
		m.screen = "error"
		m.notice = strings.Repeat("原因 🚢 /a/long/path/", 150) + "END"
		m.errorReturn = "sessions"
		p, _ := m.secondaryPage()
		found := false
		for _, hit := range p.Hits {
			if hit.ID == "secondary:esc" {
				found = true
				next, _ := m.Update(tea.MouseClickMsg(tea.Mouse{X: hit.X, Y: hit.Y, Button: tea.MouseLeft}))
				if next.(harborModel).screen != "sessions" {
					t.Fatal("back failed")
				}
			}
		}
		if !found {
			t.Fatal("back clipped", size)
		}
		for i := 0; i < 500; i++ {
			m = secondaryKey(m, uiKey("down"))
		}
		if !strings.Contains(m.View().Content, "END") {
			t.Fatal("end inaccessible", size)
		}
		for _, line := range strings.Split(m.View().Content, "\n") {
			if ansi.StringWidth(line) > size[0] {
				t.Fatal("width overflow")
			}
		}
	}
}
func TestSecondaryRenameOwnsTextAndLateResult(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.screen = "rename"
	m.input.Focus()
	m.reviewed = session{ID: "one", Name: "Before"}
	for _, c := range "q?!nxs/中文🚢" {
		m = secondaryKey(m, uiKey(string(c)))
	}
	if m.screen != "rename" || m.input.Value() != "q?!nxs/中文🚢" {
		t.Fatal("shortcut leaked", m.screen, m.input.Value())
	}
	next, cmd := m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.screen != "busy" || cmd == nil {
		t.Fatal("rename not busy")
	}
	_, duplicate := m.Update(uiKey("enter"))
	if duplicate != nil {
		t.Fatal("duplicate submitted")
	}
	response := secondaryRenameResult{m.generation, m.reviewed.ID, errors.New("fixture rename failure")}
	next, _ = m.Update(response)
	failed := next.(harborModel)
	if failed.screen != "rename" || failed.input.Value() != m.input.Value() || !strings.Contains(failed.View().Content, "fixture rename failure") {
		t.Fatal("failed edit lost")
	}
	response.err = errSessionLabelsPending
	next, refresh := m.Update(response)
	pending := next.(harborModel)
	if pending.screen != "sessions" || pending.notice != errSessionLabelsPending.Error() || refresh == nil {
		t.Fatal("saved rename did not return to Sessions and surface the pending labels")
	}
	m.screen = "sessions"
	next, _ = m.Update(response)
	if next.(harborModel).screen != "sessions" {
		t.Fatal("late result stole page")
	}
}
func TestSecondaryDependencyMouseRefresh(t *testing.T) {
	f := &fakeOnboardingService{report: onboardingReport{Ready: true}}
	m := onboardingModel{service: f, width: 60, height: 20}
	for _, hit := range m.secondaryPage().Hits {
		if hit.ID == "onboard:r" {
			next := appKeyMouseRefresh(m, hit.X, hit.Y)
			if !next.done {
				t.Fatal("refresh did not continue")
			}
			return
		}
	}
	t.Fatal("missing refresh action")
}
func appKeyMouseRefresh(m onboardingModel, x, y int) onboardingModel {
	next, cmd := m.Update(tea.MouseClickMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}))
	if cmd != nil {
		next, _ = next.Update(cmd())
	}
	return next.(onboardingModel)
}

func TestSecondaryVisualEvidence(t *testing.T) {
	dir := os.Getenv("HARBOR_SECONDARY_ANSI_DIR")
	if dir == "" {
		t.Skip("explicit artifact directory only")
	}
	os.MkdirAll(dir, 0700)
	for _, size := range [][2]int{{60, 20}, {100, 30}, {160, 45}} {
		for _, screen := range []string{"detail", "help", "rename", "error", "busy", "delete-history"} {
			m := newHarborModel(&fakeApplicationService{})
			m.width = size[0]
			m.height = size[1]
			m.screen = screen
			m.notice = strings.Repeat("原因 中文 🚢 /project/long/path/ ", 35)
			m.reviewed = session{ID: "fixture", Name: "Docs 中文 🚢"}
			m.input.Focus()
			m.input.SetValue("Rename 中文 🚢")
			m.sessions = []sessionView{{session: m.reviewed}}
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("secondary-%s-%d.ansi", screen, size[0])), []byte(m.View().Content), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func assertSecondaryNarrowScrollRailGap(t *testing.T, plainView string, width int, contextLabel string) {
	t.Helper()
	if width >= 90 || width <= 16 {
		return
	}
	lines := strings.Split(plainView, "\n")
	if len(lines) <= 3 {
		return
	}
	// Row 0 is the pinned title; check scrollable body rows that carry a right-edge rail glyph.
	for row := 1; row < len(lines)-1; row++ {
		ln := lines[row]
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
			t.Fatalf("%s width=%d row=%d touched scroll rail without 1-cell breathing gap: %q", contextLabel, width, row, ln)
		}
	}
}

func TestSecondaryViewportClampPreventsPhantomScrollOffset(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	m := newHarborModel(&fakeApplicationService{})
	m.width = 60
	m.height = 16
	m.screen = "detail"
	var numbered strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&numbered, "Line-%02d: /workspace/path/segment-%02d\n", i, i)
	}
	m.sessions = []sessionView{{
		session: session{
			ID:               "sess-1",
			Name:             "Viewport Clamp Session",
			CLI:              "codex",
			Mode:             "local",
			WorkingDirectory: "/Users/fixture/very/long/project/directory/for/wrapping/check",
		},
		Reason: numbered.String(),
	}}

	p, ok := m.secondaryPage()
	if !ok || p.MaxScroll <= 0 {
		t.Fatalf("expected overflowing secondary detail page, got ok=%v maxScroll=%d", ok, p.MaxScroll)
	}
	maxScroll := p.MaxScroll

	// Scroll far past bottom via Down, PgDn, and MouseWheelDown; offset must clamp to maxScroll.
	for i := 0; i < maxScroll+40; i++ {
		m = secondaryKey(m, uiKey("down"))
	}
	for i := 0; i < 5; i++ {
		m = secondaryKey(m, uiKey("pgdown"))
		next, _ := m.Update(tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelDown}))
		m = next.(harborModel)
	}
	if m.scroll != maxScroll {
		t.Fatalf("expected m.scroll clamped to %d, got %d", maxScroll, m.scroll)
	}

	// Single upward step must immediately move off the bottom (zero phantom offset).
	m = secondaryKey(m, uiKey("up"))
	if m.scroll != maxScroll-1 {
		t.Fatalf("expected single KeyUp to step to %d, got %d", maxScroll-1, m.scroll)
	}

	// Simulate terminal enlarge where maxScroll shrinks below m.scroll, then press KeyUp once.
	m.scroll = maxScroll
	m.width = 160
	m.height = 35
	widePage, _ := m.secondaryPage()
	if widePage.MaxScroll >= maxScroll {
		t.Fatalf("expected smaller MaxScroll at 160x35 (%d < %d)", widePage.MaxScroll, maxScroll)
	}
	m = secondaryKey(m, uiKey("up"))
	wantAfterResizeUp := max(0, widePage.MaxScroll-1)
	if m.scroll != wantAfterResizeUp {
		t.Fatalf("after resize to 160x35, expected KeyUp to clamp-then-step to %d, got %d", wantAfterResizeUp, m.scroll)
	}

	// Onboarding model wheel and key scrolling must also clamp without phantom offset.
	om := onboardingModel{
		service: &fakeOnboardingService{},
		width:   46,
		height:  12,
		help:    true,
		notice:  strings.Repeat("Dependency guidance line for narrow viewport.\n", 12),
	}
	op := om.secondaryPage()
	if op.MaxScroll <= 0 {
		t.Fatalf("expected overflowing onboarding help page, got maxScroll=%d", op.MaxScroll)
	}
	for i := 0; i < op.MaxScroll+30; i++ {
		next, _ := om.Update(tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelDown}))
		om = next.(onboardingModel)
		next, _ = om.Update(uiKey("down"))
		om = next.(onboardingModel)
	}
	if om.scroll != op.MaxScroll {
		t.Fatalf("expected onboarding scroll clamped to %d, got %d", op.MaxScroll, om.scroll)
	}
	next, _ := om.Update(tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelUp}))
	om = next.(onboardingModel)
	if om.scroll != op.MaxScroll-1 {
		t.Fatalf("expected single wheel-up to step onboarding scroll to %d, got %d", op.MaxScroll-1, om.scroll)
	}
}

func TestSecondaryNarrowScrollRailGapNoColorAndASCII(t *testing.T) {
	sizes := [][2]int{
		{160, 45},
		{105, 33},
		{100, 30},
		{80, 24},
		{60, 24},
		{57, 21},
		{46, 15},
		{41, 16},
		{32, 10},
	}
	screens := []string{"detail", "help", "error", "delete-history", "rename", "profile-new"}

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
			if mode.noColor {
				t.Setenv("NO_COLOR", "1")
			} else {
				t.Setenv("NO_COLOR", "")
				os.Unsetenv("NO_COLOR")
			}
			if mode.ascii {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			} else {
				t.Setenv("AGENT_HARBOR_ASCII", "")
				os.Unsetenv("AGENT_HARBOR_ASCII")
			}

			for _, sz := range sizes {
				for _, scr := range screens {
					m := newHarborModel(&fakeApplicationService{})
					m.width = sz[0]
					m.height = sz[1]
					m.screen = scr
					m.previous = "sessions"
					m.errorReturn = "sessions"
					m.notice = strings.Repeat("原因_中文_🚢_/very_long_unbroken_path_segment_without_spaces_or_hyphens/file.json ", 18)
					m.reviewed = session{ID: "s1", Name: "Session 中文 🚢"}
					m.input.Focus()
					m.input.SetValue("Rename_target_with_long_name")
					m.sessions = []sessionView{{
						session: session{
							ID:               "s1",
							Name:             "Session 中文 🚢",
							CLI:              "codex",
							Mode:             "magpie",
							InstanceID:       "managed",
							MagpieModel:      "aihub/gpt-6.2-sol",
							MagpieURL:        "http://127.0.0.1:18389",
							WorkingDirectory: "/Users/fixture/very_long_unbroken_workspace_directory_segment_for_narrow_popup/subproject",
						},
						Reason: m.notice,
					}}

					for _, scrollPos := range []int{0, 3, 999} {
						m.scroll = scrollPos
						view := m.View().Content
						lines := strings.Split(view, "\n")
						if len(lines) > sz[1] {
							t.Fatalf("mode=%s screen=%s %dx%d scroll=%d height overflow: %d > %d", mode.name, scr, sz[0], sz[1], scrollPos, len(lines), sz[1])
						}
						for row, ln := range lines {
							if w := ansi.StringWidth(ln); w > sz[0] {
								t.Fatalf("mode=%s screen=%s %dx%d row=%d width overflow: %d > %d (%q)", mode.name, scr, sz[0], sz[1], row, w, sz[0], ansi.Strip(ln))
							}
						}
						if mode.noColor && strings.Contains(view, "\x1b[") {
							t.Fatalf("mode=%s screen=%s %dx%d emitted ANSI under NO_COLOR=1", mode.name, scr, sz[0], sz[1])
						}
						plain := ansi.Strip(view)
						if mode.ascii {
							for _, glyph := range []string{"⚓", "›", "│", "█", "…", "╭", "╮", "╰", "╯", "┌", "┐", "└", "┘", "─", "⎋", "↵"} {
								if strings.Contains(plain, glyph) {
									t.Fatalf("mode=%s screen=%s %dx%d leaked non-ASCII chrome glyph %q:\n%s", mode.name, scr, sz[0], sz[1], glyph, plain)
								}
							}
						}
						assertSecondaryNarrowScrollRailGap(t, plain, sz[0], fmt.Sprintf("mode=%s screen=%s scroll=%d", mode.name, scr, scrollPos))
					}
				}
			}
		})
	}
}
