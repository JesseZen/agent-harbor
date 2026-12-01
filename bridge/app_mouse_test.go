package main

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"os"
	"strings"
	"testing"
)

func mouseAt(m harborModel, x, y int) harborModel {
	if f, ok := m.service.(*fakeApplicationService); ok && f.Sessions == nil {
		f.Sessions = append([]sessionView{}, m.sessions...)
	}
	n, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	for cmd != nil {
		n, cmd = n.Update(cmd())
	}
	return n.(harborModel)
}
func TestMouseCurrentRowActivatesAndConfirmationBlocksClickThrough(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.sessions = []sessionView{{session: session{ID: "a", Name: "中文 🚢", Mode: "local"}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}}
	for _, hit := range m.sessionsLayout().Hits {
		if hit.ID == "session:a" {
			m = mouseAt(m, hit.X, hit.Y)
			break
		}
	}
	if m.screen != "confirm" || m.reviewed.ID != "a" {
		t.Fatal("one click did not open the current row", m.screen)
	}
	for _, hit := range m.reviewLayout().Hits {
		if hit.ID == "review:enter" {
			next, cmd := m.Update(tea.MouseMsg{X: hit.X, Y: hit.Y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
			if next.(harborModel).screen != "confirm" || cmd != nil {
				t.Fatal("confirmation accepted click-through")
			}
			break
		}
	}
}
func TestMouseFormAndBounds(t *testing.T) {
	for _, size := range [][2]int{{60, 16}, {60, 20}, {100, 30}, {160, 45}} {
		m, f := formFixture()
		m.width, m.height = size[0], size[1]
		p, _ := m.newSessionPage()
		for _, r := range p.Hits {
			if r.ID == "new-field:Name" {
				m = mouseAt(m, r.X, r.Y)
				if m.screen != "new-form" || m.formFocus != formName || m.formNameEditing {
					t.Fatal("first click should focus Name")
				}
				m = mouseAt(m, r.X, r.Y)
				break
			}
		}
		if m.screen != "new-form" || !m.formNameEditing || len(f.Calls) != 0 {
			t.Fatalf("%v %s editing=%v %v", size, m.screen, m.formNameEditing, f.Calls)
		}
		m = appKey(m, "esc").(harborModel)
		if m.formNameEditing {
			t.Fatal("Esc did not leave inline Name edit")
		}
		m = mouseAt(m, 159, 6)
		if m.screen != "new-form" {
			t.Fatal("outside width activated")
		}
	}
	m := newHarborModel(&fakeApplicationService{})
	m.width = 160
	m.sessions = []sessionView{{session: session{ID: "a", Name: "one"}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}}
	m.preview.frame.lines = make([]string, 60)
	n, _ := m.Update(tea.MouseMsg{X: 80, Y: 8, Button: tea.MouseButtonWheelUp})
	if n.(harborModel).preview.offset != 1 || n.(harborModel).detailScroll != 0 || n.(harborModel).cursor != 0 {
		t.Fatal("preview wheel scope")
	}
	m.screen = "delete-history"
	m.reviewed = session{Name: "exact"}
	m = mouseAt(m, 2, 6)
	if m.screen != "delete-history" || m.input.Value() != "" {
		t.Fatal("typed deletion bypass")
	}
}
func TestMouseVisual(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(old)
	out := os.Getenv("HARBOR_MOUSE_VISUAL_OUT")
	if out == "" {
		t.Skip("opt in")
	}
	original, exists := os.LookupEnv("NO_COLOR")
	defer func() {
		if exists {
			os.Setenv("NO_COLOR", original)
		} else {
			os.Unsetenv("NO_COLOR")
		}
	}()
	for _, size := range [][2]int{{60, 20}, {100, 30}, {160, 45}} {
		form, _ := formFixture()
		form.width, form.height = size[0], size[1]
		form = mouseAt(form, 3, 9)
		form = appKey(form, "mouse draft").(harborModel)
		form = appKey(form, "enter").(harborModel)
		list := newHarborModel(&fakeApplicationService{})
		list.width, list.height = size[0], size[1]
		list.sessions = []sessionView{{session: session{ID: "a", Name: "Harbor API", CLI: "codex", Mode: "magpie", WorkingDirectory: "/projects/harbor", MagpieModel: "route-a"}, Runtime: runtimeObservation{Presence: "historical_exit", Activity: "unknown"}, Status: "Stopped"}, {session: session{ID: "b", Name: "中文 🚢 Review", CLI: "codex", Mode: "local", WorkingDirectory: "/projects/docs"}, Runtime: runtimeObservation{Presence: "historical_exit", Activity: "unknown"}, Status: "Stopped"}}
		list = mouseAt(list, 3, 9)
		for _, plain := range []bool{false, true} {
			os.Unsetenv("NO_COLOR")
			if plain {
				os.Setenv("NO_COLOR", "1")
			}
			for name, m := range map[string]harborModel{"form": form, "sessions": list} {
				os.WriteFile(fmt.Sprintf("%s/%s-%v-%d.ansi", out, name, plain, size[0]), []byte(strings.ReplaceAll(m.View(), "\n", "\r\n")), 0600)
			}
		}
	}
}

func TestMouseUnselectedThenCurrentRow(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.sessions = []sessionView{{session: session{ID: "first", Name: "First"}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}, {session: session{ID: "second", Name: "Second 🚢"}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}}
	lines := strings.Split(m.View(), "\n")
	y := -1
	for i, l := range lines {
		if strings.Contains(l, "Second 🚢") {
			y = i
			break
		}
	}
	if y < 0 {
		t.Fatal("missing rendered row")
	}
	m = mouseAt(m, 3, y)
	if m.cursor != 1 || m.screen != "sessions" {
		t.Fatal("single selection")
	}
	m = mouseAt(m, 3, y)
	if m.screen != "confirm" || m.reviewed.ID != "second" {
		t.Fatal("click on newly selected row")
	}
	m = appKey(m, "esc").(harborModel)
	m = mouseAt(m, 3, y)
	next, _ := m.Update(appLoaded{sessions: []sessionView{{session: session{ID: "third", Name: "Replacement"}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}}})
	if !next.(harborModel).selectionMissing {
		t.Fatal("async replacement armed a different row")
	}
}

func TestMouseShortPopupVisibleCells(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.width, m.height = 45, 12
	m.sessions = []sessionView{{session: session{ID: "a", Name: "Visible"}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}}
	rowY := -1
	for i, line := range strings.Split(m.View(), "\n") {
		if strings.Contains(line, "Visible") {
			rowY = i
			break
		}
	}
	if rowY < 0 {
		t.Fatal("visible row was clipped")
	}
	m = mouseAt(m, 0, m.height-1)
	if m.screen != "sessions" {
		t.Fatal("footer activated row")
	}
	m = mouseAt(m, 3, rowY)
	if m.screen != "confirm" {
		t.Fatal("visible name inert")
	}
}

func TestMousePickerRenderedGeometry(t *testing.T) {
	for _, screen := range []string{"magpie", "new-instance", "new-catalog", "new-directory"} {
		t.Run(screen, func(t *testing.T) {
			m, _ := formFixture()
			m.screen = screen
			m.width, m.height = 60, 20
			reports := []instanceReport{{magpieInstance: magpieInstance{ID: "one", Name: "First"}}, {magpieInstance: magpieInstance{ID: "two", Name: "Second", ConfigDir: strings.Repeat("/long/中文", 15)}}}
			m.reports, m.newInstances = reports, reports
			m.models = []catalogModel{{ID: "first"}, {ID: "second"}}
			m.picker.entries = []directoryEntry{{path: "/first", source: "fixture"}, {path: "/second", source: "fixture"}}
			lines := strings.Split(m.View(), "\n")
			y := -1
			for i, line := range lines {
				if strings.Contains(strings.ToLower(line), "second") {
					y = i
					break
				}
			}
			if y < 0 {
				t.Fatal(m.View())
			}
			m = mouseAt(m, 3, y)
			cursor := m.instanceCursor
			if screen == "new-catalog" {
				cursor = m.catalogCursor
			}
			if screen == "new-directory" {
				cursor = m.picker.cursor
			}
			if cursor != 1 {
				t.Fatalf("%s cursor=%d at rendered y%d", screen, cursor, y)
			}
		})
	}
}

func TestMouseEveryFormControl(t *testing.T) {
	for _, height := range []int{12, 24} {
		// Narrow (width=80): drill fields open sub-screens, Connection segments switch inline,
		// readonly Model explains in notice, Name edits inline.
		ids := []string{"new-field:Project", "new-field:Client", "new-field:Connection:seg:1", "new-field:Model", "new-field:Options", "new-field:Name", "new-create", "new-cancel"}
		wants := []string{"new-directory", "new-cli", "new-form", "new-form", codexOptionsScreen, "new-form", "busy", "sessions"}
		for i, id := range ids {
			m, _ := formFixture()
			m.width = 80
			m.height = height
			m.formFocus = 0
			p, _ := m.newSessionPage()
			x, y := -1, -1
			for _, r := range p.Hits {
				if r.ID == id {
					x, y = r.X, r.Y
					break
				}
			}
			if x < 0 {
				t.Fatalf("height%d missing control %s", height, id)
			}
			n := mouseAt(m, x, y)
			if id == "new-field:Client" || id == "new-field:Options" || id == "new-field:Name" {
				if n.screen != "new-form" || n.formNameEditing {
					t.Fatalf("%s first click did not only move focus: screen=%s", id, n.screen)
				}
				n = mouseAt(n, x, y)
			}
			if n.screen != wants[i] {
				t.Fatalf("%s height%d: got %s want %s", id, height, n.screen, wants[i])
			}
			if id == "new-field:Connection:seg:1" && n.draft.Connection != "magpie" {
				t.Fatalf("clicking Magpie segment did not switch Connection: %+v", n.draft)
			}
			if id == "new-field:Model" && !strings.Contains(n.notice, "Native") {
				t.Fatalf("clicking readonly Model did not explain Native config: %q", n.notice)
			}
			if id == "new-field:Name" && !n.formNameEditing {
				t.Fatalf("second click on Name did not start inline editing")
			}
		}
	}
}
func TestMouseDetailScrollSelectionParity(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.sessions = []sessionView{{session: session{ID: "a"}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}, {session: session{ID: "b"}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}}
	m.detailScroll = 4
	n := appKey(m, "down").(harborModel)
	if n.detailScroll != 0 {
		t.Fatal("keyboard retained old detail offset")
	}
	m.detailScroll = 3
	n = appKey(m, "/").(harborModel)
	n = appKey(n, "nonmatching").(harborModel)
	if n.detailScroll != 0 {
		t.Fatal("search retained old detail offset")
	}
}

func TestMouseScrolledSelectionStaysUnderPointer(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	m.height = 30
	for i := 0; i < 20; i++ {
		m.sessions = append(m.sessions, sessionView{session: session{ID: fmt.Sprint(i), Name: fmt.Sprintf("Row %02d", i)}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}})
	}
	m.expandedGroups = map[string]bool{"stopped": true}
	m.cursor = 11
	lines := strings.Split(m.View(), "\n")
	y := -1
	for i, line := range lines {
		if strings.Contains(line, "Row 08") {
			y = i
			break
		}
	}
	if y < 0 {
		t.Fatal("fixture")
	}
	m = mouseAt(m, 3, y)
	if !strings.Contains(strings.Split(m.View(), "\n")[y], "Row 08") {
		t.Fatal("clicked row shifted")
	}
	m = mouseAt(m, 3, y)
	if m.screen != "confirm" || m.reviewed.ID != "8" {
		t.Fatal("click on scrolled current row failed")
	}
}

func TestMouseDirectoryPreviewPreservesExplicitSelection(t *testing.T) {
	m, _ := formFixture()
	m.screen = "new-directory"
	m.picker.entries = []directoryEntry{{path: "/projects/harbor", source: "fixture"}}
	m.picker.previewPath = "/projects/harbor"
	p := m.directoryPage()
	x, y := -1, -1
	for _, r := range p.Hits {
		if strings.HasPrefix(r.ID, "dir-path:") {
			x, y = r.X, r.Y
			break
		}
	}
	if x < 0 {
		t.Fatal("directory row missing")
	}
	m = mouseAt(m, x, y)
	// Preview completion must preserve selection; only Use commits the edit.
	next, _ := m.Update(directoryPreviewResult{generation: m.picker.previewGeneration, path: m.picker.previewPath, text: "synthetic preview"})
	m = next.(harborModel)
	if m.picker.entries[m.picker.cursor].path != "/projects/harbor" {
		t.Fatal("preview changed selection")
	}
	p = m.directoryPage()
	for _, r := range p.Hits {
		if r.ID == "dir-use" {
			m = mouseAt(m, r.X, r.Y)
			break
		}
	}
	if m.screen != "new-form" {
		t.Fatalf("directory double click: %s", m.screen)
	}
}

func tallSessionsFixture(width, height, count int) harborModel {
	m := newHarborModel(&fakeApplicationService{})
	m.width, m.height = width, height
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("s%02d", i)
		m.sessions = append(m.sessions, sessionView{
			session: session{ID: id, Name: fmt.Sprintf("Row %02d", i), CLI: "codex", Mode: "local"},
			Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"},
		})
	}
	m.expandedGroups = map[string]bool{"stopped": true}
	return m
}

func TestMouseSessionsHoverUsesHitCacheWithoutShiftingState(t *testing.T) {
	m := tallSessionsFixture(120, 20, 20)
	t.Cleanup(m.cancelRefresh)
	_ = m.View()
	hits, ok := m.hitCache.lookup(m.screen, m.width, m.height)
	if !ok || len(hits) == 0 {
		t.Fatal("View did not populate hitCache for sessions screen")
	}
	var navHit, rowHit uiRect
	for _, h := range hits {
		if h.ID == "nav:extensions" && navHit.ID == "" {
			navHit = h
		}
		if h.ID == "session:s02" && rowHit.ID == "" {
			rowHit = h
		}
	}
	if navHit.ID == "" || rowHit.ID == "" {
		t.Fatalf("missing expected cached hits: nav=%+v row=%+v", navHit, rowHit)
	}
	_, _, scrollBefore := m.sessionListPlan(m.sessionGeometry())
	next, _ := m.Update(tea.MouseMsg{X: navHit.X, Y: navHit.Y, Action: tea.MouseActionMotion})
	m = next.(harborModel)
	if m.uiHover != "extensions" || m.rowHover != "nav:extensions" || m.cursor != 0 {
		t.Fatalf("nav motion hover mismatch: uiHover=%q rowHover=%q cursor=%d", m.uiHover, m.rowHover, m.cursor)
	}
	if _, _, scrollAfter := m.sessionListPlan(m.sessionGeometry()); scrollAfter != scrollBefore {
		t.Fatalf("motion shifted scroll: before=%d after=%d", scrollBefore, scrollAfter)
	}
	if _, valid := m.hitCache.lookup(m.screen, m.width, m.height); !valid {
		t.Fatal("MouseActionMotion unexpectedly invalidated hitCache")
	}
	next, _ = m.Update(tea.MouseMsg{X: rowHit.X, Y: rowHit.Y, Action: tea.MouseActionMotion})
	m = next.(harborModel)
	if m.rowHover != "session:s02" || m.cursor != 0 {
		t.Fatalf("row motion hover mismatch: rowHover=%q cursor=%d", m.rowHover, m.cursor)
	}

	// Prove MouseActionMotion resolves strictly from hitCache without re-rendering sessionsLayout.
	m.hitCache.store(m.screen, m.width, m.height, []uiRect{{ID: "nav:cached-sentinel", X: 5, Y: 5, W: 4, H: 1}})
	next, _ = m.Update(tea.MouseMsg{X: 6, Y: 5, Action: tea.MouseActionMotion})
	m = next.(harborModel)
	if m.uiHover != "cached-sentinel" || m.rowHover != "nav:cached-sentinel" {
		t.Fatalf("motion bypassed hitCache: uiHover=%q rowHover=%q", m.uiHover, m.rowHover)
	}
}

func TestMouseSessionsWheelScrollsViewportIndependently(t *testing.T) {
	for _, tc := range []struct {
		name      string
		width     int
		height    int
		wantStep  int
	}{
		{name: "wide-split", width: 120, height: 20, wantStep: 1},
		{name: "narrow-two-line", width: 60, height: 20, wantStep: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tallSessionsFixture(tc.width, tc.height, 20)
			t.Cleanup(m.cancelRefresh)
			g := m.sessionGeometry()
			_, totalLines, scroll0 := m.sessionListPlan(g)
			if totalLines <= g.body || scroll0 != 0 {
				t.Fatalf("fixture did not overflow: total=%d body=%d scroll=%d", totalLines, g.body, scroll0)
			}
			for step := 1; step <= 4; step++ {
				next, _ := m.Update(tea.MouseMsg{X: 2, Y: g.top, Button: tea.MouseButtonWheelDown})
				m = next.(harborModel)
				_, _, gotScroll := m.sessionListPlan(g)
				wantScroll := min(step*tc.wantStep, totalLines-g.body)
				if gotScroll != wantScroll || m.cursor != 0 {
					t.Fatalf("wheel down #%d: scroll=%d want=%d cursor=%d", step, gotScroll, wantScroll, m.cursor)
				}
			}
			for step := 3; step >= 0; step-- {
				next, _ := m.Update(tea.MouseMsg{X: 2, Y: g.top, Button: tea.MouseButtonWheelUp})
				m = next.(harborModel)
				_, _, gotScroll := m.sessionListPlan(g)
				wantScroll := min(step*tc.wantStep, totalLines-g.body)
				if gotScroll != wantScroll || m.cursor != 0 {
					t.Fatalf("wheel up to #%d: scroll=%d want=%d cursor=%d", step, gotScroll, wantScroll, m.cursor)
				}
			}
		})
	}
}

func TestMouseSessionsClickAfterWheelKeepsViewportStationary(t *testing.T) {
	m := tallSessionsFixture(120, 20, 20)
	t.Cleanup(m.cancelRefresh)
	g := m.sessionGeometry()
	for i := 0; i < 6; i++ {
		next, _ := m.Update(tea.MouseMsg{X: 2, Y: g.top, Button: tea.MouseButtonWheelDown})
		m = next.(harborModel)
	}
	_, _, scrollBefore := m.sessionListPlan(g)
	if scrollBefore != 6 || m.cursor != 0 {
		t.Fatalf("wheel setup failed: scroll=%d cursor=%d", scrollBefore, m.cursor)
	}
	linesBefore := strings.Split(m.View(), "\n")
	targetY := -1
	for i, line := range linesBefore {
		if strings.Contains(line, "Row 10") {
			targetY = i
			break
		}
	}
	if targetY < 0 {
		t.Fatalf("Row 10 not visible at scroll=%d:\n%s", scrollBefore, strings.Join(linesBefore, "\n"))
	}
	m = mouseAt(m, 3, targetY)
	_, _, scrollAfter := m.sessionListPlan(m.sessionGeometry())
	if sel, ok := m.selected(); !ok || sel.ID != "s10" {
		t.Fatalf("clicking visible Row 10 did not move cursor to s10: ok=%v sel=%q cursor=%d", ok, sel.ID, m.cursor)
	}
	if scrollAfter != scrollBefore {
		t.Fatalf("clicking visible Row 10 jumped viewport: before=%d after=%d", scrollBefore, scrollAfter)
	}
	linesAfter := strings.Split(m.View(), "\n")
	if !strings.Contains(linesAfter[targetY], "Row 10") {
		t.Fatalf("clicked row moved away from y=%d: got %q", targetY, linesAfter[targetY])
	}
}

func TestMouseSessionsKeyboardAfterWheelBringsCursorIntoView(t *testing.T) {
	m := tallSessionsFixture(120, 20, 20)
	t.Cleanup(m.cancelRefresh)
	g := m.sessionGeometry()
	// Scroll far enough down that cursor=0 (Row 00) and Row 01 are off the top.
	for i := 0; i < 8; i++ {
		next, _ := m.Update(tea.MouseMsg{X: 2, Y: g.top, Button: tea.MouseButtonWheelDown})
		m = next.(harborModel)
	}
	_ = m.View()
	if _, _, sc := m.sessionListPlan(g); sc != 8 || m.cursor != 0 {
		t.Fatalf("unexpected pre-key state: scroll=%d cursor=%d", sc, m.cursor)
	}

	// Pressing down moves cursor to Row 01 and smoothly scrolls it back into view.
	m = appKey(m, "down").(harborModel)
	entries, _, scrollAfterDown := m.sessionListPlan(m.sessionGeometry())
	itemTop, itemBottom, _, ok := m.sessionEntryBounds(entries, g.row, g.body)
	if !ok || m.cursor != 1 {
		t.Fatalf("down did not move cursor to 1: cursor=%d ok=%v", m.cursor, ok)
	}
	if itemTop < scrollAfterDown || itemBottom > scrollAfterDown+g.body {
		t.Fatalf("down did not bring Row 01 into view: item=[%d,%d) viewport=[%d,%d)", itemTop, itemBottom, scrollAfterDown, scrollAfterDown+g.body)
	}

	// Pressing up moves back to Row 00 and reveals the group header at scroll=0.
	m = appKey(m, "up").(harborModel)
	if _, _, sc := m.sessionListPlan(m.sessionGeometry()); m.cursor != 0 || sc != 0 {
		t.Fatalf("up did not return to top: cursor=%d scroll=%d", m.cursor, sc)
	}

	// Wheel down, click a visible middle row, then navigate inside the viewport without jumping.
	for i := 0; i < 6; i++ {
		next, _ := m.Update(tea.MouseMsg{X: 2, Y: g.top, Button: tea.MouseButtonWheelDown})
		m = next.(harborModel)
	}
	lines := strings.Split(m.View(), "\n")
	row08Y := -1
	for i, line := range lines {
		if strings.Contains(line, "Row 08") {
			row08Y = i
			break
		}
	}
	if row08Y < 0 {
		t.Fatal("Row 08 not visible after wheel down")
	}
	m = mouseAt(m, 3, row08Y)
	_ = m.View()
	cursorAfterClick := m.cursor
	_, _, scrollPinned := m.sessionListPlan(m.sessionGeometry())
	m = appKey(m, "down").(harborModel)
	_, _, scrollNext := m.sessionListPlan(m.sessionGeometry())
	if sel, ok := m.selected(); !ok || sel.ID != "s09" || m.cursor != cursorAfterClick+1 || scrollNext != scrollPinned {
		t.Fatalf("down inside visible viewport jumped scroll: sel=%q cursor=%d before=%d after=%d", sel.ID, m.cursor, scrollPinned, scrollNext)
	}
}

func TestMouseSessionsMotionSkipsRedundantViewAndPreviewWork(t *testing.T) {
	m := newHarborModel(&previewServiceFixture{})
	t.Cleanup(m.cancelRefresh)
	m.width, m.height = 140, 26
	m.sessions = make([]sessionView, 4)
	for i := range m.sessions {
		sv := previewFixture(fmt.Sprintf("s%02d", i))
		sv.Name = fmt.Sprintf("Session %02d", i)
		m.sessions[i] = sv
	}
	m.preview.target, _ = targetForPreview(m.sessions[0])
	m.preview.frame.lines = []string{"LIVE-PREVIEW-LINE"}

	firstView := m.View()
	if !strings.Contains(firstView, "LIVE-PREVIEW-LINE") {
		t.Fatalf("initial view missing live preview:\n%s", firstView)
	}
	hit0, ok0 := findPageHit(m.renderedPage(), "session:s00")
	hit1, ok1 := findPageHit(m.renderedPage(), "session:s01")
	if !ok0 || !ok1 {
		t.Fatalf("missing session hits: ok0=%v ok1=%v", ok0, ok1)
	}

	// Move vertically onto s01 -> arms motion preview reuse (right preview stays intact without recompute).
	n, cmd := m.Update(tea.MouseMsg{X: hit1.X + 1, Y: hit1.Y, Action: tea.MouseActionMotion})
	if cmd != nil {
		t.Fatalf("expected nil cmd on MouseActionMotion (no syncPreview/syncMotion/syncBranch), got %v", cmd)
	}
	m = n.(harborModel)
	if m.rowHover != "session:s01" {
		t.Fatalf("expected rowHover session:s01, got %q", m.rowHover)
	}
	// Inject a sentinel into cached preview right lines to prove View() consumes cached right pane on hover row switch.
	m.hitCache.mu.Lock()
	m.hitCache.previewRight = []string{"CACHED-RIGHT-SENTINEL"}
	m.hitCache.mu.Unlock()
	hoverView := m.View()
	if !strings.Contains(hoverView, "CACHED-RIGHT-SENTINEL") {
		t.Fatalf("expected vertical hover View() to reuse cached right preview pane:\n%s", hoverView)
	}

	// Move horizontally within the same row s01 -> arms no-op motion view cache.
	m.hitCache.mu.Lock()
	m.hitCache.view = "NOOP-MOTION-VIEW-SENTINEL"
	m.hitCache.mu.Unlock()
	n, cmd = m.Update(tea.MouseMsg{X: hit1.X + 4, Y: hit1.Y, Action: tea.MouseActionMotion})
	if cmd != nil {
		t.Fatalf("expected nil cmd on horizontal MouseActionMotion, got %v", cmd)
	}
	m = n.(harborModel)
	if got := m.View(); got != "NOOP-MOTION-VIEW-SENTINEL" {
		t.Fatalf("expected horizontal no-op MouseActionMotion to reuse cached View(), got %q", got[:min(len(got), 80)])
	}

	// Moving back to s00 invalidates view cache and renders fresh.
	n, _ = m.Update(tea.MouseMsg{X: hit0.X + 1, Y: hit0.Y, Action: tea.MouseActionMotion})
	m = n.(harborModel)
	if got := m.View(); got == "NOOP-MOTION-VIEW-SENTINEL" || m.rowHover != "session:s00" {
		t.Fatalf("expected hover transition to s00 to render fresh: rowHover=%q", m.rowHover)
	}
}
