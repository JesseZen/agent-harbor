package main

import (
	"os"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func findPageHit(p uiPage, id string) (uiRect, bool) {
	for _, r := range p.Hits {
		if r.ID == id {
			return r, true
		}
	}
	return uiRect{}, false
}

func isQuitCmd(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	return reflect.TypeOf(cmd()) == reflect.TypeOf(tea.Quit())
}

func TestHeaderControlsRootVsSubpagesAndNewSessionExclusion(t *testing.T) {
	svc := &fakeApplicationService{
		Sessions: []sessionView{{
			session: session{ID: "s1", Name: "Alpha", CLI: "codex", Mode: "local", WorkingDirectory: "/tmp/proj"},
		}},
	}

	rootScreens := []string{"sessions", "extensions", "magpie", "remote-list", "accounts", "magpie-context-loading"}
	for _, scr := range rootScreens {
		m := newHarborModel(svc)
		m.width, m.height = 105, 33
		m.sessions = svc.Sessions
		m.screen = scr
		p := m.renderedPage()
		if _, hasBack := findPageHit(p, winBackID); hasBack {
			t.Fatalf("root screen %q unexpectedly rendered win:back", scr)
		}
		if _, hasClose := findPageHit(p, winCloseID); !hasClose {
			t.Fatalf("root screen %q missing win:close", scr)
		}
	}

	// Settings root vs Settings subpages.
	st := newSettingsModel()
	st.width, st.height = 105, 33
	sp := st.layout()
	if _, hasBack := findPageHit(sp, winBackID); hasBack {
		t.Fatal("settings overview unexpectedly rendered win:back")
	}
	if _, hasClose := findPageHit(sp, winCloseID); !hasClose {
		t.Fatal("settings overview missing win:close")
	}
	for name, mutate := range map[string]func(*settingsModel){
		"help":     func(s *settingsModel) { s.help = true },
		"details":  func(s *settingsModel) { s.details = true },
		"bindings": func(s *settingsModel) { s.bindingsOpen = true },
	} {
		sub := st
		mutate(&sub)
		subPage := sub.layout()
		if _, hasBack := findPageHit(subPage, winBackID); !hasBack {
			t.Fatalf("settings %s missing win:back", name)
		}
		if _, hasClose := findPageHit(subPage, winCloseID); !hasClose {
			t.Fatalf("settings %s missing win:close", name)
		}
	}

	// Busy non-cancellable screens show only close, while waiting screens also show back.
	for _, scr := range []string{"busy", "magpie-busy", "accounts-resetting", "accounts-busy"} {
		m := newHarborModel(svc)
		m.width, m.height = 80, 24
		m.screen = scr
		p := m.renderedPage()
		if _, hasBack := findPageHit(p, winBackID); hasBack {
			t.Fatalf("busy screen %q unexpectedly rendered win:back", scr)
		}
		if _, hasClose := findPageHit(p, winCloseID); !hasClose {
			t.Fatalf("busy screen %q missing win:close", scr)
		}
	}
	{
		m := newHarborModel(svc)
		m.servicePending = true
		p := m.renderedPage()
		if _, hasBack := findPageHit(p, winBackID); hasBack {
			t.Fatal("servicePending unexpectedly rendered win:back")
		}
		if _, hasClose := findPageHit(p, winCloseID); !hasClose {
			t.Fatal("servicePending missing win:close")
		}
	}
	{
		m := newHarborModel(svc)
		m.screen = "accounts-busy"
		m.agySwitchWaiting = true
		p := m.renderedPage()
		if _, hasBack := findPageHit(p, winBackID); !hasBack {
			t.Fatal("accounts-busy waiting missing win:back")
		}
	}

	// Subpages show both win:back and win:close.
	subScreens := []string{
		"sessions-more", "detail", "help", "rename", "filter", "error", "delete-history",
		"confirm", "confirm-evidence",
		"extensions-discover", "extensions-plugin-discover", "extensions-marketplaces", "extensions-detail", "extensions-add", "extensions-remove-confirm",
		"extensions-project", "extensions-herdr-notif", "extensions-hook-template", "extensions-workspace-hook-add", "extensions-mcp-add", "extensions-mcp-copy", "extensions-plugin-sync",
		"magpie-detail", "magpie-confirm", "magpie-bind", "magpie-context",
		"remote-detail", "remote-remove", "remote-add-target", "remote-add-check", "remote-add-progress",
		"accounts-detail", "accounts-agy-detail", "accounts-agy-switch", "accounts-signout-confirm", "accounts-reset-confirm", "accounts-result",
		"profile-list", "profile-default", "profile-new", "profile-rename",
		"cli-clients", "cli-detail", "cli-confirm", "cli-set-path", "cli-updating",
	}
	for _, scr := range subScreens {
		m := newHarborModel(svc)
		m.width, m.height = 105, 33
		m.sessions = svc.Sessions
		m.reviewed = svc.Sessions[0].session
		m.action = "remove"
		m.previous = "sessions"
		m.screen = scr
		p := m.renderedPage()
		if _, hasBack := findPageHit(p, winBackID); !hasBack {
			t.Fatalf("subpage %q missing win:back", scr)
		}
		if _, hasClose := findPageHit(p, winCloseID); !hasClose {
			t.Fatalf("subpage %q missing win:close", scr)
		}
	}

	// Archived sessions view and stopped-session Options show both controls.
	{
		m := newHarborModel(svc)
		m.archivedView = true
		p := m.renderedPage()
		if _, ok := findPageHit(p, winBackID); !ok {
			t.Fatal("archived view missing win:back")
		}
		if _, ok := findPageHit(p, winCloseID); !ok {
			t.Fatal("archived view missing win:close")
		}
	}
	{
		m := newHarborModel(svc)
		sel := svc.Sessions[0]
		m.openCodexOptions(codexOptionEditor{returnScreen: "detail", session: &sel})
		p := m.renderedPage()
		if _, ok := findPageHit(p, winBackID); !ok {
			t.Fatal("session codex-options missing win:back")
		}
		if _, ok := findPageHit(p, winCloseID); !ok {
			t.Fatal("session codex-options missing win:close")
		}
	}

	// New session workbench and subpages show both win:back and win:close.
	for _, scr := range []string{"new-form", "new-cli", "new-catalog", "new-directory", "new-recovery", "new-project-loading"} {
		m, _ := formFixture()
		m.screen = scr
		p := m.renderedPage()
		if _, hasBack := findPageHit(p, winBackID); !hasBack {
			t.Fatalf("new session screen %q missing win:back", scr)
		}
		if _, hasClose := findPageHit(p, winCloseID); !hasClose {
			t.Fatalf("new session screen %q missing win:close", scr)
		}
	}
	{
		m, _ := formFixture()
		m.openCodexOptions(codexOptionEditor{returnScreen: "new-form"})
		p := m.renderedPage()
		if _, hasBack := findPageHit(p, winBackID); !hasBack {
			t.Fatal("draft codex-options missing win:back")
		}
		if _, hasClose := findPageHit(p, winCloseID); !hasClose {
			t.Fatal("draft codex-options missing win:close")
		}
		m.previous = "new-form"
		m.screen = "help"
		p = m.renderedPage()
		if _, hasBack := findPageHit(p, winBackID); !hasBack {
			t.Fatal("new-form help missing win:back")
		}
		if _, hasClose := findPageHit(p, winCloseID); !hasClose {
			t.Fatal("new-form help missing win:close")
		}
	}
}

func TestHeaderControlsMouseBackAndCloseBehavior(t *testing.T) {
	svc := &fakeApplicationService{
		Sessions: []sessionView{{
			session: session{ID: "s1", Name: "Alpha", CLI: "codex", Mode: "local", WorkingDirectory: "/tmp/proj"},
		}},
	}

	click := func(m harborModel, id string) (harborModel, tea.Cmd) {
		t.Helper()
		var p uiPage
		if m.settings != nil && !m.servicePending {
			p = m.settings.layout()
		} else {
			p = m.renderedPage()
		}
		r, ok := findPageHit(p, id)
		if !ok {
			t.Fatalf("missing hit %q on screen %q (settings=%v)", id, m.screen, m.settings != nil)
		}
		next, cmd := m.Update(tea.MouseMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		return next.(harborModel), cmd
	}

	// 1. confirm-evidence -> confirm -> sessions via win:back without running destructive action.
	m := newHarborModel(svc)
	m.sessions = svc.Sessions
	m.reviewed = svc.Sessions[0].session
	m.action = "remove"
	m.screen = "confirm-evidence"
	m, _ = click(m, winBackID)
	if m.screen != "confirm" {
		t.Fatalf("expected confirm, got %q", m.screen)
	}
	m, _ = click(m, winBackID)
	if m.screen != "sessions" || len(svc.Calls) != 0 {
		t.Fatalf("expected clean return to sessions, got screen=%q calls=%v", m.screen, svc.Calls)
	}

	// 2. Archived view with active search focus and filter exits in a single win:back click.
	m = newHarborModel(svc)
	m.sessions = svc.Sessions
	m.archivedView = true
	m.archivedFilter = "needle"
	m.searchFocus = "sessions"
	m.input.SetValue("needle")
	m.input.Focus()
	m, _ = click(m, winBackID)
	if m.archivedView || m.searchFocus != "" || m.archivedFilter != "" {
		t.Fatalf("archived view did not exit in 1 click: archived=%v focus=%q filter=%q", m.archivedView, m.searchFocus, m.archivedFilter)
	}

	// 3. Extensions Discover with active search focus exits in 1 click.
	m = newHarborModel(svc)
	m.screen = "extensions-discover"
	m.ext.discoverSearching = true
	m.input.Focus()
	m, _ = click(m, winBackID)
	if m.screen != "extensions" || m.ext.discoverSearching {
		t.Fatalf("extensions-discover did not exit in 1 click: screen=%q searching=%v", m.screen, m.ext.discoverSearching)
	}
	// 3b. Extensions Plugin Discover with active search focus exits in 1 click.
	m = newHarborModel(svc)
	m.screen = "extensions-plugin-discover"
	m.ext.pluginCatalogSearching = true
	m.input.Focus()
	m, _ = click(m, winBackID)
	if m.screen != "extensions" || m.ext.pluginCatalogSearching {
		t.Fatalf("extensions-plugin-discover did not exit in 1 click: screen=%q searching=%v", m.screen, m.ext.pluginCatalogSearching)
	}

	// 4. Remote Step 2 with inline field editing active exits to Step 1 in 1 click.
	m = newHarborModel(svc)
	m.openRemoteAddWizard()
	m.screen = "remote-add-check"
	m.startRemoteFieldEdit(remoteFieldName)
	m, _ = click(m, winBackID)
	if m.screen != "remote-add-target" || m.remote.wizard.editingField != "" {
		t.Fatalf("remote-add-check did not exit in 1 click: screen=%q field=%q", m.screen, m.remote.wizard.editingField)
	}

	// 5. Clicking win:close from a text-input subpage (rename) quits the popup immediately.
	m = newHarborModel(svc)
	m.screen = "rename"
	m.input.SetValue("typing")
	m.input.Focus()
	m, cmd := click(m, winCloseID)
	if !isQuitCmd(cmd) || m.refreshContext.Err() == nil {
		t.Fatalf("expected popup quit and refresh cancel from rename, got cmd=%v ctxErr=%v", cmd, m.refreshContext.Err())
	}

	// 6. Clicking win:close while servicePending quits cleanly.
	m = newHarborModel(svc)
	m.servicePending = true
	m, cmd = click(m, winCloseID)
	if !isQuitCmd(cmd) {
		t.Fatal("expected quit from servicePending win:close")
	}

	// 7. Embedded Settings tab: win:close warns once on unsaved draft (even from a subpage), then quits whole popup.
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	m = newHarborModel(svc)
	st := m.openSettingsModel()
	st.bindingsOpen = true
	st.values.MobileWidthThreshold = 96 // unsaved edit
	m.settings = &st
	m, cmd = click(m, winCloseID)
	if cmd != nil || m.settings == nil || m.settings.bindingsOpen || !m.settings.unsavedWarn {
		t.Fatalf("expected 1st win:close to surface unsaved warning on overview: settings=%+v cmd=%v", m.settings, cmd)
	}
	if !strings.Contains(ansi.Strip(m.View()), "Unsaved changes") {
		t.Fatalf("missing Unsaved changes banner:\n%s", ansi.Strip(m.View()))
	}
	m, cmd = click(m, winCloseID)
	if !isQuitCmd(cmd) || m.settings != nil {
		t.Fatalf("expected 2nd win:close to quit entire popup, got cmd=%v settings=%v", cmd, m.settings)
	}

	// 8. Stopped-session Codex options warns once on unsaved edit, then quits on 2nd click.
	m = newHarborModel(svc)
	sel := svc.Sessions[0]
	m.openCodexOptions(codexOptionEditor{returnScreen: "detail", session: &sel})
	m.codexEditor.value.ReasoningEffort = "high"
	m, cmd = click(m, winCloseID)
	if cmd != nil || !strings.Contains(m.notice, "Unsaved changes") {
		t.Fatalf("expected unsaved options warning on 1st close, got notice=%q cmd=%v", m.notice, cmd)
	}
	m, cmd = click(m, winCloseID)
	if !isQuitCmd(cmd) {
		t.Fatal("expected quit on 2nd close of dirty codex-options")
	}
}

func TestHeaderControlsPinnedScrollRailSizesHoverAndASCII(t *testing.T) {
	svc := &fakeApplicationService{
		Sessions: []sessionView{{
			session: session{
				ID:               "s1",
				Name:             "Long session title for narrow responsive truncation check",
				CLI:              "codex",
				Mode:             "magpie",
				InstanceID:       "local",
				MagpieModel:      "aihub/gpt-6.2-sol",
				WorkingDirectory: "/Users/example/very/long/workspace/path/project",
			},
		}},
	}

	// Scrollable Details page keeps row 0 pinned and keeps scrollRail off row 0.
	m := newHarborModel(svc)
	m.width, m.height = 57, 16
	m.sessions = svc.Sessions
	m.screen = "detail"
	m.scroll = 4
	p := m.renderedPage()
	if p.MaxScroll == 0 {
		t.Fatal("expected scrollable detail fixture")
	}
	lines := strings.Split(ansi.Strip(p.view()), "\n")
	if !strings.Contains(lines[0], "Session details") || !strings.Contains(lines[0], "←") || !strings.Contains(lines[0], "✕") {
		t.Fatalf("row 0 scrolled away or lost controls: %q", lines[0])
	}
	if strings.HasSuffix(strings.TrimRight(lines[0], " "), "│") || strings.HasSuffix(strings.TrimRight(lines[0], " "), "█") {
		t.Fatalf("scrollRail overwrote row 0 close button: %q", lines[0])
	}
	closeHit, ok := findPageHit(p, winCloseID)
	if !ok || closeHit.W != 5 || closeHit.X+closeHit.W-1 != m.width-1 {
		t.Fatalf("scrolled detail win:close hit %v not 5-wide flush with right edge %d", closeHit, m.width-1)
	}
	backHit, ok := findPageHit(p, winBackID)
	if !ok || backHit.W != 5 || backHit.X+backHit.W != closeHit.X {
		t.Fatalf("scrolled detail win:back hit %v not 5-wide seamless next to close %v", backHit, closeHit)
	}
	if backHit.H != 2 {
		t.Fatalf("expected row-1 blank touch tolerance (H=2) on Back, got %v", backHit)
	}
	// On a scrollable page with a right-edge scroll rail at column Width-1,
	// Close keeps its full 5-col row-0 button and 4-col row-1 tolerance while
	// leaving the top scrollbar cell (Width-1, 1) untouched.
	if closeHit.H != 1 {
		t.Fatalf("expected row-0 H=1 for Close above scroll rail, got %v", closeHit)
	}
	if p.target(m.width-1, 1) != "" {
		t.Fatalf("top scrollbar cell (%d,1) must not trigger %q", m.width-1, p.target(m.width-1, 1))
	}
	if p.target(m.width-2, 1) != winCloseID {
		t.Fatalf("blank cell (%d,1) under Close should still hit win:close, got %q", m.width-2, p.target(m.width-2, 1))
	}
	// Clicking the top scrollbar cell on row 1 must not close the popup.
	_, railCmd := m.Update(tea.MouseMsg{X: m.width - 1, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if isQuitCmd(railCmd) {
		t.Fatal("clicking top scrollbar cell unexpectedly closed popup")
	}
	// Wheel events over row-0 buttons and row-1 tolerance zone must scroll the document instead of being swallowed.
	scrollBefore := m.scroll
	afterWheel0, _ := m.Update(tea.MouseMsg{X: closeHit.X + 1, Y: 0, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if afterWheel0.(harborModel).scroll <= scrollBefore {
		t.Fatalf("wheel down on row 0 button was swallowed: scroll %d -> %d", scrollBefore, afterWheel0.(harborModel).scroll)
	}
	afterWheel1, _ := m.Update(tea.MouseMsg{X: backHit.X + 1, Y: 1, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if afterWheel1.(harborModel).scroll <= scrollBefore {
		t.Fatalf("wheel down on row 1 extended hit was swallowed: scroll %d -> %d", scrollBefore, afterWheel1.(harborModel).scroll)
	}
	hasRail := false
	for _, line := range lines[1 : len(lines)-2] {
		if idx := strings.IndexAny(line, "│█"); idx >= 0 {
			hasRail = true
			if railCol := ansi.StringWidth(line[:idx]); railCol != closeHit.X+closeHit.W-1 {
				t.Fatalf("close right edge %d != scroll rail col %d:\nrow0: %q\nrowN: %q", closeHit.X+closeHit.W-1, railCol, lines[0], line)
			}
			break
		}
	}
	if !hasRail {
		t.Fatal("expected scroll rail on body rows >= 1")
	}

	// Row-1 blank touch tolerance must never steal clicks from tabs or occupied row-1 cells.
	t.Run("row1_touch_tolerance_and_guard", func(t *testing.T) {
		sm := newHarborModel(svc)
		sm.width, sm.height = 46, 15
		sm.sessions = svc.Sessions
		sp := sm.renderedPage()
		cHit, ok := findPageHit(sp, winCloseID)
		if !ok || cHit.H != 2 {
			t.Fatalf("expected 5x2 close hit on 46x15 Sessions with blank right tab area, got %v", cHit)
		}
		// Clicking row 1 directly beneath ✕ closes popup cleanly.
		_, cmd := sm.Update(tea.MouseMsg{X: cHit.X + 2, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if !isQuitCmd(cmd) {
			t.Fatal("clicking row-1 blank tolerance zone under ✕ did not close popup")
		}
		// Clicking an existing tab on row 1 still navigates instead of closing.
		navHit, ok := findPageHit(sp, "nav:settings")
		if !ok {
			t.Fatal("missing nav:settings hit")
		}
		if sp.target(navHit.X, 1) != "nav:settings" {
			t.Fatalf("expected nav:settings at (%d,1), got %q", navHit.X, sp.target(navHit.X, 1))
		}
		// When row 1 has text under the button, H stays 1.
		occupied := newUIPage(46, 15)
		occupied.line("⚓ Harbor › Details")
		occupied.line(strings.Repeat("x", 44))
		occupied = stampWindowControls(occupied, true, "")
		if bh, _ := findPageHit(occupied, winBackID); bh.H != 1 {
			t.Fatalf("expected H=1 when row 1 text occupies back columns, got %v", bh)
		}
		if ch, _ := findPageHit(occupied, winCloseID); ch.H != 1 {
			t.Fatalf("expected H=1 when row 1 text occupies close columns, got %v", ch)
		}
	})

	// TrueColor seamless high-contrast chips and hover colors.
	t.Run("truecolor_seamless_chips", func(t *testing.T) {
		if prev, ok := os.LookupEnv("NO_COLOR"); ok {
			_ = os.Unsetenv("NO_COLOR")
			t.Cleanup(func() { _ = os.Setenv("NO_COLOR", prev) })
		}
		t.Setenv("TERM", "xterm-256color")
		old := lipgloss.ColorProfile()
		lipgloss.SetColorProfile(termenv.TrueColor)
		t.Cleanup(func() { lipgloss.SetColorProfile(old) })

		hm := m
		row0 := strings.Split(hm.View(), "\n")[0]
		plain0 := ansi.Strip(row0)
		if !strings.HasSuffix(plain0, "  ←    ✕  ") {
			t.Fatalf("expected seamless 5+5 suffix \"  ←    ✕  \", got %q", plain0)
		}
		if w := ansi.StringWidth(plain0); w != hm.width {
			t.Fatalf("row0 width=%d != %d: %q", w, hm.width, plain0)
		}
		// Distinct idle backgrounds (#4B505F for Back, #6E383C for Close).
		backIdleSeq := termenv.RGBColor(harborPalette["border"]).Sequence(true)
		closeIdleSeq := termenv.RGBColor(harborPalette["closeBg"]).Sequence(true)
		if !strings.Contains(row0, backIdleSeq) || !strings.Contains(row0, closeIdleSeq) {
			t.Fatalf("expected high-contrast Back (%s) and Close (%s) backgrounds, got %q", backIdleSeq, closeIdleSeq, row0)
		}
		bHit, _ := findPageHit(hm.renderedPage(), winBackID)
		next, _ := hm.Update(tea.MouseMsg{X: bHit.X + 2, Y: 0, Action: tea.MouseActionMotion})
		hmBackHov := next.(harborModel)
		backHoverSeq := termenv.RGBColor(harborPalette["brand"]).Sequence(true)
		if r0 := strings.Split(hmBackHov.View(), "\n")[0]; !strings.Contains(r0, backHoverSeq) {
			t.Fatalf("expected brand hover bg (%s) on Back, got %q", backHoverSeq, r0)
		}
		cHit, _ := findPageHit(hm.renderedPage(), winCloseID)
		next, _ = hm.Update(tea.MouseMsg{X: cHit.X + 2, Y: 0, Action: tea.MouseActionMotion})
		hmCloseHov := next.(harborModel)
		closeHoverSeq := termenv.RGBColor(harborPalette["closeHoverBg"]).Sequence(true)
		if r0 := strings.Split(hmCloseHov.View(), "\n")[0]; !strings.Contains(r0, closeHoverSeq) {
			t.Fatalf("expected closeHoverBg (%s) on Close, got %q", closeHoverSeq, r0)
		}
	})

	// NO_COLOR idle brackets and hover indicators.
	t.Run("no_color_hover", func(t *testing.T) {
		t.Setenv("NO_COLOR", "1")
		hm := m
		row0Idle := strings.Split(hm.View(), "\n")[0]
		if !strings.Contains(row0Idle, "[ ← ][ ✕ ]") {
			t.Fatalf("expected monochrome seamless brackets [ ← ][ ✕ ], got %q", row0Idle)
		}
		backHit, _ := findPageHit(hm.renderedPage(), winBackID)
		next, _ := hm.Update(tea.MouseMsg{X: backHit.X + 1, Y: 0, Action: tea.MouseActionMotion})
		hm = next.(harborModel)
		row0 := strings.Split(hm.View(), "\n")[0]
		if !strings.Contains(row0, "[>←<]") {
			t.Fatalf("expected monochrome hover bracket [>←<], got %q", row0)
		}
		closeHit, _ := findPageHit(hm.renderedPage(), winCloseID)
		next, _ = hm.Update(tea.MouseMsg{X: closeHit.X + 1, Y: 0, Action: tea.MouseActionMotion})
		hm = next.(harborModel)
		row0 = strings.Split(hm.View(), "\n")[0]
		if !strings.Contains(row0, "[>✕<]") {
			t.Fatalf("expected monochrome hover marker [>✕<], got %q", row0)
		}
	})

	// Multi-size + ASCII zero-overflow and pure-ASCII check (including split Sessions).
	t.Run("sizes_and_ascii", func(t *testing.T) {
		t.Setenv("AGENT_HARBOR_ASCII", "1")
		t.Setenv("NO_COLOR", "1")
		ascii := m.renderedPage()
		if !strings.HasSuffix(ansi.Strip(ascii.Lines[1]), ":") || ascii.target(m.width-1, 1) != "" || ascii.target(m.width-2, 1) != winCloseID {
			t.Fatalf("ASCII track must retain the cell beside the close touch target:\n%s", ascii.view())
		}
		for _, size := range [][2]int{{160, 45}, {105, 33}, {57, 21}, {46, 15}, {41, 16}, {25, 3}} {
			for _, scr := range []string{"sessions", "detail", "confirm", "cli-clients"} {
				sm := newHarborModel(svc)
				sm.width, sm.height = size[0], size[1]
				sm.sessions = svc.Sessions
				sm.reviewed = svc.Sessions[0].session
				sm.action = "remove"
				sm.screen = scr
				out := sm.View()
				renderedLines := strings.Split(out, "\n")
				if len(renderedLines) != size[1] {
					t.Fatalf("size %v screen %s height=%d", size, scr, len(renderedLines))
				}
				for idx, line := range renderedLines {
					if w := ansi.StringWidth(line); w != size[0] {
						t.Fatalf("size %v screen %s row %d width=%d != %d: %q", size, scr, idx, w, size[0], line)
					}
					for i := 0; i < len(line); i++ {
						if line[i] > 127 {
							t.Fatalf("non-ASCII byte 0x%x on size %v screen %s row %d: %q", line[i], size, scr, idx, line)
						}
					}
				}
			}
		}
	})
}
