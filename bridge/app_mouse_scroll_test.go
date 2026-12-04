package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type mouseScrollFixture struct {
	model tea.Model
	cache *uiHitCache
	x, y  int
}

func scrollFixture(t testing.TB, name string) mouseScrollFixture {
	t.Helper()
	switch name {
	case "Settings":
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		m := newSettingsModel()
		m.width, m.height, m.bindingsOpen = 46, 12, true
		m.values.Harbor = "prefix+a ctrl+g ctrl+h ctrl+n ctrl+t f1 f2 f3 f4 f5 f6 f7 f8 f9 f10 f11 f12"
		return mouseScrollFixture{m, m.hitCache, 4, 4}
	case "Sessions":
		m := tallSessionsFixture(120, 30, 100)
		t.Cleanup(m.cancelRefresh)
		m.sessions[0] = previewFixture(m.sessions[0].ID)
		m.focusSessionRowID(m.sessions[0].ID)
		m.service = &previewServiceFixture{}
		m.preview.target, _ = targetForPreview(m.sessions[0])
		for i := range 120 {
			m.preview.frame.lines = append(m.preview.frame.lines, fmt.Sprintf("\x1b[38;5;75mLine %03d\x1b[0m %s", i, strings.Repeat("ANSI terminal preview · ", 8)))
		}
		return mouseScrollFixture{m, m.hitCache, 5, m.sessionGeometry().top + 3}
	default:
		m := newHarborModel(&fakeApplicationService{})
		t.Cleanup(m.cancelRefresh)
		switch name {
		case "Skills":
			m.width, m.height, m.screen = 120, 26, "extensions"
			m.ext.initialized, m.ext.category = true, extCatSkills
			m.ext.scope.EnvKind = extEnvShared
			m.ext.skills = &skillSnapshot{}
			for i := range 1000 {
				name := fmt.Sprintf("skill-%04d", i)
				m.ext.skills.Skills = append(m.ext.skills.Skills, skillEntry{
					ID: name, Name: name, Scope: "shared", Enabled: true,
					Description: strings.Repeat("Description and usage. ", 12),
				})
			}
			return mouseScrollFixture{m, m.hitCache, 5, 11}
		case "CLI":
			m.width, m.height, m.screen = 100, 13, "cli-clients"
			m.cli.statuses = sampleCLIStatuses()
			m.cli.statuses[0].Warning = strings.Repeat("Compatibility notes for the installed CLI client. ", 12)
			return mouseScrollFixture{m, m.hitCache, 90, 5}
		}
		panic("unknown scroll fixture: " + name)
	}
}

func BenchmarkMouseScroll(b *testing.B) {
	for _, name := range []string{"Skills", "Sessions", "CLI", "Settings"} {
		b.Run(name, func(b *testing.B) {
			fixture := scrollFixture(b, name)
			model := fixture.model
			model.View()
			coalescer := newMouseCoalescer()
			defer coalescer.Close()
			now := time.Unix(1, 0)
			coalescer.now = func() time.Time { return now }
			wheel := tea.MouseWheelMsg{X: fixture.x, Y: fixture.y}
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				now = now.Add(mouseFrameInterval)
				wheel.Button = tea.MouseWheelDown
				if i%2 != 0 {
					wheel.Button = tea.MouseWheelUp
				}
				model, _ = model.Update(coalescer.Filter(model, wheel))
				model.View()
			}
		})
	}
}

func TestMouseSessionsPreviewCacheTracksRenderedFrame(t *testing.T) {
	fixture := scrollFixture(t, "Sessions")
	m := fixture.model.(harborModel)
	first := m.View().Content
	if !strings.Contains(first, "Line 119") {
		t.Fatal("fixture did not show the ANSI preview")
	}
	// Simulate a frame update without advancing the reader's generation.
	m.preview.frame.lines[119] = "\x1b[38;5;75mReplacement preview\x1b[0m"
	if next := m.View().Content; !strings.Contains(next, "Replacement preview") || strings.Contains(next, "Line 119") {
		t.Fatal("the cached right pane retained the previous frame")
	}
	m.preview.offset = 1
	if next := m.View().Content; strings.Contains(next, "Replacement preview") || !strings.Contains(next, "Line 118") {
		t.Fatal("the cached right pane ignored the changed offset")
	}
}

func mouseScrollHoverBG(t *testing.T) string {
	t.Helper()
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	if err := os.Unsetenv("NO_COLOR"); err != nil {
		t.Fatal(err)
	}
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = oldProfile })
	return terminalColorSequence(harborPalette["selBg"], true)
}

func TestMouseScrollFrameBuildsAndHover(t *testing.T) {
	hoverBG := mouseScrollHoverBG(t)
	for _, name := range []string{"Skills", "Sessions", "CLI", "Settings"} {
		t.Run(name, func(t *testing.T) {
			fixture := scrollFixture(t, name)
			model, cache := fixture.model, fixture.cache
			model.View()
			wheel := tea.MouseWheelMsg{X: fixture.x, Y: fixture.y, Button: tea.MouseWheelDown}
			before := cache.page.target(wheel.X, wheel.Y)
			builds := cache.builds
			c := newMouseCoalescer()
			defer c.Close()
			now := time.Unix(1, 0)
			c.now = func() time.Time { return now }

			msg := c.Filter(model, wheel)
			for range 2 {
				if c.Filter(model, wheel) != nil {
					t.Fatal("wheel escaped the pending batch")
				}
			}
			if cache.builds != builds {
				t.Fatalf("Filter built %d pages", cache.builds-builds)
			}
			model, _ = model.Update(msg)
			view := model.View().Content
			if got := cache.builds - builds; got != 1 {
				t.Fatalf("wheel Update + View built %d pages", got)
			}
			after := cache.page.target(wheel.X, wheel.Y)
			if name != "CLI" {
				if after == "" || after == before || !strings.Contains(strings.Split(view, "\n")[wheel.Y], hoverBG) {
					t.Fatalf("first wheel frame hover at %d,%d = %q, previously %q", wheel.X, wheel.Y, after, before)
				}
			}

			builds = cache.builds
			model, _ = model.Update(tea.MouseMotionMsg{X: wheel.X + 1, Y: wheel.Y})
			model.View()
			if cache.builds != builds {
				t.Fatalf("motion within %q built %d pages", after, cache.builds-builds)
			}

			// The pending wheel and the click run in one Update, before the next View.
			if name == "CLI" {
				return
			}
			click := tea.MouseClickMsg{X: wheel.X, Y: wheel.Y, Button: tea.MouseLeft}
			model, _ = model.Update(c.Filter(model, click))
			model.View()
			var selected string
			switch m := model.(type) {
			case harborModel:
				if name == "Skills" {
					selected = "ext-row:" + strconv.Itoa(m.ext.cursor)
				} else {
					selected = "session:" + m.searchSelectedID()
				}
			case settingsModel:
				selected = "binding:" + strconv.Itoa(m.bindingCursor)
			}
			if got := cache.page.target(click.X, click.Y); got != selected || got == after {
				t.Fatalf("combined wheel and click selected %q, visible %q, previous %q", selected, got, after)
			}
		})
	}
}

func TestMouseScrollRemoteListRepaintsIDHover(t *testing.T) {
	hoverBG := mouseScrollHoverBG(t)
	m := newHarborModel(&fakeApplicationService{})
	t.Cleanup(m.cancelRefresh)
	m.width, m.height, m.screen = 60, 18, "remote-list"
	for i := range 30 {
		id := fmt.Sprintf("machine-%02d", i)
		m.remote.machines = append(m.remote.machines, remoteMachine{ID: id, Label: id, Target: id, Enabled: true})
	}
	m.remote.cursor = 15
	m.View()
	var hit uiRect
	for _, r := range m.hitCache.page.Hits {
		if strings.HasPrefix(r.ID, "remote-row:") {
			hit = r
			break
		}
	}
	if hit.ID == "" {
		t.Fatal("fixture has no machine rows")
	}
	wheel := tea.MouseWheelMsg{X: hit.X, Y: hit.Y, Button: tea.MouseWheelDown}
	next, _ := m.Update(wheel)
	m = next.(harborModel)
	target := m.cachedHitTarget(hit.X, hit.Y)
	if target == "" || target == hit.ID || m.rowHover != target || m.hitCache.frame.ready {
		t.Fatalf("wheel hover=%q target=%q old target=%q cached=%t", m.rowHover, target, hit.ID, m.hitCache.frame.ready)
	}
	view := m.View().Content
	if row := strings.Split(view, "\n")[hit.Y]; !strings.Contains(row, hoverBG) {
		t.Fatalf("first View did not highlight %s: %q", target, row)
	}
	next, _ = m.Update(tea.MouseMotionMsg{X: hit.X + 1, Y: hit.Y})
	if got := next.View().Content; got != view {
		t.Fatal("motion within the new hit changed the rendered frame")
	}
}

func TestMouseScrollCLINarrowHoverAndClickAtLastCell(t *testing.T) {
	hoverBG := mouseScrollHoverBG(t)
	m := newHarborModel(&fakeApplicationService{})
	t.Cleanup(m.cancelRefresh)
	m.width, m.height, m.screen = 60, 14, "cli-clients"
	for i := range 30 {
		id := fmt.Sprintf("client-%02d", i)
		m.cli.statuses = append(m.cli.statuses, cliStatus{ID: id, Name: id, Installed: true})
	}
	m.cli.cursor = 15
	m.View()
	wheel := tea.MouseWheelMsg{X: 57, Y: 2, Button: tea.MouseWheelDown}
	before := m.cachedHitTarget(wheel.X, wheel.Y)
	builds := m.hitCache.builds
	next, _ := m.Update(wheel)
	m = next.(harborModel)
	view := m.View().Content
	after := m.cachedHitTarget(wheel.X, wheel.Y)
	if before == "" || after == "" || after == before || !strings.Contains(strings.Split(view, "\n")[wheel.Y], hoverBG) {
		t.Fatalf("last-cell hover at (%d,%d): before=%q after=%q", wheel.X, wheel.Y, before, after)
	}
	if got := m.hitCache.builds - builds; got != 1 {
		t.Fatalf("wheel Update + View built %d pages", got)
	}

	next, _ = m.Update(wheel)
	m = next.(harborModel)
	target := m.cachedHitTarget(wheel.X, wheel.Y)
	if target == "" || target == after {
		t.Fatalf("second wheel did not move the list: target=%q", target)
	}
	next, _ = m.Update(tea.MouseClickMsg{X: wheel.X, Y: wheel.Y, Button: tea.MouseLeft})
	m = next.(harborModel)
	if got := m.cliVisibleEntries()[m.cli.cursor].hitID(); got != target {
		t.Fatalf("click before View selected %q, want %q", got, target)
	}
}

func TestMouseScrollPluginsDiscoverErrorDocument(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	t.Cleanup(m.cancelRefresh)
	m.width, m.height, m.screen = 60, 16, "extensions-plugin-discover"
	m.ext.initialized = true
	m.ext.pluginCatalog = &pluginCatalogResult{
		State: pluginCatalogError,
		Error: strings.Repeat("Plugin marketplace synchronization failed. ", 45),
	}
	m.View()
	if maxScroll := m.mousePageState().MaxScroll; maxScroll < 6 {
		t.Fatalf("fixture maximum scroll = %d", maxScroll)
	}
	wheel := tea.MouseWheelMsg{X: 5, Y: 8, Button: tea.MouseWheelDown}
	for _, want := range []int{3, 6, 3} {
		if want < m.ext.pluginCatalogScroll {
			wheel.Button = tea.MouseWheelUp
		}
		next, _ := m.Update(wheel)
		m = next.(harborModel)
		if got := m.ext.pluginCatalogScroll; got != want {
			t.Fatalf("scroll after %v = %d, want %d", wheel.Button, got, want)
		}
	}
}

func TestMouseScrollExtensionsNarrowRailPreservesShortRows(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	t.Setenv("NO_COLOR", "1")
	fixture := scrollFixture(t, "Skills")
	m := fixture.model.(harborModel)
	m.width, m.height = 60, 20
	for i := range m.ext.skills.Skills {
		m.ext.skills.Skills[i].Description = "Short description"
	}
	m.View()
	next, _ := m.Update(tea.MouseWheelMsg{X: 5, Y: fixture.y, Button: tea.MouseWheelDown})
	m = next.(harborModel)
	if m.ext.listScroll == 0 {
		t.Fatal("fixture did not scroll")
	}
	cards := 0
	for _, line := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		if !strings.Contains(line, "skill-") && !strings.Contains(line, "Short description") {
			continue
		}
		cards++
		cells := []rune(line)
		if len(cells) != 60 || cells[58] != ' ' || (cells[59] != '│' && cells[59] != '█') || strings.Contains(line, "…") {
			t.Fatalf("want short row and rail at x=59 with gap, got %q", line)
		}
	}
	if cards == 0 {
		t.Fatal("fixture has no visible skill cards")
	}
}
