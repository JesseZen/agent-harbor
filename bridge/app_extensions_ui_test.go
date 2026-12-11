package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestExtensionsScopeBarStepperButtons(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	for _, mode := range []struct{ name, ascii, left, right string }{
		{"unicode", "0", "‹", "›"},
		{"ascii", "1", "<", ">"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Setenv("AGENT_HARBOR_ASCII", mode.ascii)
			m := newHarborModel(&fakeApplicationService{})
			m.width, m.height = 100, 30
			m.screen = "extensions"
			m.ext.initialized = true
			m.ext.category = extCatSkills
			m.ext.scope = extensionScope{EnvKind: extEnvShared, ProjectDir: "/projects/harbor"}
			m.ext.scopes = []extensionScope{
				{EnvKind: extEnvShared},
				{EnvKind: extEnvCodex, Binding: &profileBinding{Client: "codex", ProfileID: "coding"}},
				{EnvKind: extEnvAGY},
			}
			m.sessions = []sessionView{
				{session: session{ID: "1", WorkingDirectory: "/projects/harbor"}},
				{session: session{ID: "2", WorkingDirectory: "/projects/文档"}},
			}

			targetIDs := []string{"ext:env:prev", "ext:env:next", "ext:project:prev", "ext:project:next"}
			positions := make(map[string]uiRect)
			checkPositions := func() {
				t.Helper()
				page := m.renderedPage()
				for i, id := range targetIDs {
					hit, ok := findPageHit(page, id)
					if !ok {
						t.Fatalf("missing %s in %v", id, page.Hits)
					}
					glyph := mode.left
					column := hit.X - 1
					if i%2 == 1 {
						glyph = mode.right
						column += hit.W - 1
					}
					if got := ansi.Cut(ansi.Strip(page.Lines[hit.Y]), column, column+1); got != glyph {
						t.Fatalf("%s hit does not cover %q at column %d: %q", id, glyph, column, got)
					}
					if first, seen := positions[id]; seen && hit != first {
						t.Errorf("%s moved from %+v to %+v", id, first, hit)
					} else {
						positions[id] = hit
					}
				}
			}
			click := func(id string) {
				t.Helper()
				_ = m.View()
				hit := positions[id]
				x := hit.X
				if strings.HasSuffix(id, ":next") {
					x += hit.W - 1
				}
				next, _ := m.Update(tea.MouseClickMsg{X: x, Y: hit.Y, Button: tea.MouseLeft})
				m = next.(harborModel)
				checkPositions()
			}

			checkPositions()
			click("ext:env:next")
			if m.ext.scope.EnvKind != extEnvCodex {
				t.Fatalf("Env next did not select Codex: %+v", m.ext.scope)
			}
			click("ext:env:prev")
			if m.ext.scope.EnvKind != extEnvShared {
				t.Fatalf("Env prev did not return to Shared: %+v", m.ext.scope)
			}
			click("ext:env:prev")
			if m.ext.scope.EnvKind != extEnvAGY {
				t.Fatalf("Env prev did not wrap to Antigravity: %+v", m.ext.scope)
			}

			click("ext:project:next")
			if m.ext.scope.ProjectDir != "/projects/文档" {
				t.Fatalf("Project next did not select the next directory: %+v", m.ext.scope)
			}
			click("ext:project:next")
			if m.ext.scope.ProjectDir != "" {
				t.Fatalf("Project next did not wrap to Global: %+v", m.ext.scope)
			}
			click("ext:project:prev")
			click("ext:project:prev")
			if m.ext.scope.ProjectDir != "/projects/harbor" {
				t.Fatalf("Project prev did not return to harbor: %+v", m.ext.scope)
			}
			hit, ok := findPageHit(m.renderedPage(), "ext:project")
			if !ok {
				t.Fatal("missing project picker target")
			}
			_ = m.View()
			next, _ := m.Update(tea.MouseClickMsg{X: hit.X, Y: hit.Y, Button: tea.MouseLeft})
			if next.(harborModel).screen != "extensions-project" {
				t.Fatal("clicking the project label did not open the picker")
			}
		})
	}
}

func assertExtViewBoundsAndASCII(t *testing.T, view string, width, height int, ascii bool, label string) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) != height {
		t.Fatalf("%s: line count=%d != %d\n%s", label, len(lines), height, ansi.Strip(view))
	}
	for idx, line := range lines {
		if w := ansi.StringWidth(line); w > width {
			t.Fatalf("%s: row %d width=%d > %d: %q", label, idx, w, width, ansi.Strip(line))
		}
		if ascii {
			plain := ansi.Strip(line)
			for i := 0; i < len(plain); i++ {
				if plain[i] > 127 {
					t.Fatalf("%s: row %d non-ASCII byte 0x%x in %q", label, idx, plain[i], plain)
				}
			}
		}
	}
}

// assertExtNarrowScrollRailGap checks that on overflowing narrow (<90 col)
// screens, every scrollable body line that displays a right-edge scroll rail
// glyph leaves a 1-cell space breathing gap immediately before the rail.
func assertExtNarrowScrollRailGap(t *testing.T, plainView string, width int, label string) {
	t.Helper()
	if width >= 90 {
		return
	}
	lines := strings.Split(plainView, "\n")
	if len(lines) <= 4 {
		return
	}
	sawRail := false
	for i := 1; i < len(lines)-2; i++ {
		ln := lines[i]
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
		sawRail = true
		if runes[len(runes)-2] != ' ' {
			t.Fatalf("%s (width=%d row=%d): content touched scroll rail without 1-cell gap: %q", label, width, i, ln)
		}
	}
	if !sawRail {
		t.Fatalf("%s (width=%d): expected overflowing narrow view to render a scroll rail:\n%s", label, width, plainView)
	}
}

func TestExtensionsM5AlignedPreviewKVAndColumnsSplitNarrow(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	longPath := "/Users/demo/workspace/very-long-nested-directory-for-skill-wrapping/subpath/alpha/beta/SKILL.md"
	skills := make([]skillEntry, 0, 20)
	for i := 0; i < 20; i++ {
		skills = append(skills, skillEntry{
			ID:          fmt.Sprintf("/shared/skill-%02d", i),
			Name:        fmt.Sprintf("wrap-skill-%02d", i),
			Description: "Skill description for aligned preview KV verification",
			Scope:       "shared",
			Source:      "shared (~/.agents/skills)",
			Dir:         longPath,
			Path:        longPath,
			Enabled:     true,
			Toggleable:  true,
			Visibility:  skillVisibility{CodexVisible: true, CodexEnabled: true, AGYVisible: true, Summary: "Codex (Enabled) · AGY"},
		})
	}
	f.ExtSkillsV2 = map[string]skillSnapshot{"*": {Skills: skills}}

	m := newHarborModel(f)
	m.width, m.height = 110, 24
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatSkills
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	wideView := m.View().Content
	assertExtViewBoundsAndASCII(t, wideView, 110, 24, false, "wide-split")
	plainWide := ansi.Strip(wideView)
	if !strings.Contains(plainWide, "│") {
		t.Fatalf("expected split divider at 110x24:\n%s", plainWide)
	}
	// Aligned KV label should NOT have legacy 6-space icon padding ("      Status").
	if strings.Contains(plainWide, "│       Status") || strings.Contains(plainWide, "│      Location") {
		t.Fatalf("right preview still contains legacy field icon padding:\n%s", plainWide)
	}
	// Long location path must wrap cleanly onto continuation lines (both start and end visible).
	if !strings.Contains(plainWide, "/Users/demo/workspace/") || !strings.Contains(plainWide, "SKILL.md") {
		t.Fatalf("long path was truncated instead of wrapped cleanly in right preview:\n%s", plainWide)
	}

	// Scroll left list by 1 line (partially scrolling card 0) and confirm the bottom
	// line of partially visible 2-line card 0 remains clickable (H:1 per line).
	m.ext.listScroll = 2 // header (0) + card0 line1 (1) scrolled off; card0 line2 at visY=0
	page, ok := m.extensionsPage()
	if !ok {
		t.Fatal("extensionsPage returned false")
	}
	foundPartial := false
	for _, h := range page.Hits {
		if h.ID == "ext-row:0" && h.H == 1 {
			foundPartial = true
			break
		}
	}
	if !foundPartial {
		t.Fatalf("partially scrolled 2-line card ext-row:0 lost H:1 hit rect: hits=%+v", page.Hits)
	}

	// Narrow fallback (<90 cols) collapses to single column with 1-cell breathing gap before scrollRail.
	m.width, m.height = 80, 24
	m.ext.listScroll = 0
	narrowView := m.View().Content
	assertExtViewBoundsAndASCII(t, narrowView, 80, 24, false, "narrow-80x24")
	assertExtNarrowScrollRailGap(t, ansi.Strip(narrowView), 80, "extensions-main-80x24")

	m.width, m.height = 60, 24
	narrow60 := m.View().Content
	assertExtViewBoundsAndASCII(t, narrow60, 60, 24, false, "narrow-60x24")
	assertExtNarrowScrollRailGap(t, ansi.Strip(narrow60), 60, "extensions-main-60x24")
}

func TestExtensionsProjectWheelKeepsApplyTargetVisible(t *testing.T) {
	f, _, binding, _, _, _, _ := extTestFixture(t)
	m := newHarborModel(f)
	m.screen = "extensions-project"
	m.width, m.height = 60, 24
	m.ext.initialized = true
	m.ext.scope = normalizeExtensionScope(extensionScope{EnvKind: extEnvCodex, Binding: &binding})
	m.ext.projectChoices = []string{""}
	for i := 1; i <= 40; i++ {
		m.ext.projectChoices = append(m.ext.projectChoices, fmt.Sprintf("/fixtures/project-%02d", i))
	}
	m.ext.projectCursor = 8

	for range 9 {
		next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 4, Y: 7})
		m = next.(harborModel)
	}
	view := ansi.Strip(m.View().Content)
	marked := false
	for _, line := range strings.Split(view, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "> ") && strings.Contains(line, "project-17") {
			marked = true
		}
	}
	if m.ext.projectCursor != 17 || !marked {
		t.Fatalf("wheel left cursor at %d:\n%s", m.ext.projectCursor, view)
	}
	m = appKey(m, "enter").(harborModel)
	if m.screen != "extensions" || m.ext.scope.ProjectDir != "/fixtures/project-17" {
		t.Fatalf("Enter applied %q on %s", m.ext.scope.ProjectDir, m.screen)
	}
}

func TestExtensionsM5SubscreenListScrollingAndClampScroll(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	scope1 := normalizeExtensionScope(extensionScope{EnvKind: extEnvCodex, Binding: &b1})

	// 1. Marketplaces >30 items scrolling + narrow rail gap.
	mkts := make([]pluginMarketplaceItem, 35)
	for i := range mkts {
		mkts[i] = pluginMarketplaceItem{
			Name:       fmt.Sprintf("market-%02d", i),
			SourceType: "git",
			Source:     fmt.Sprintf("https://example.test/market-%02d.git", i),
		}
	}
	m := newHarborModel(f)
	m.width, m.height = 80, 22
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.ext.initialized = true
	m.ext.scope = scope1
	m.ext.category = extCatPlugins
	m.screen = "extensions-marketplaces"
	m.ext.marketplaces = mkts
	m.ext.marketplacesScopeKey = scope1.scopeKey()

	for i := 0; i < 30; i++ {
		n, _ := m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	mktView := m.View().Content
	assertExtViewBoundsAndASCII(t, mktView, 80, 22, false, "marketplaces-scroll")
	if !strings.Contains(ansi.Strip(mktView), "market-30") {
		t.Fatalf("marketplaces list did not scroll to cursor item market-30:\n%s", ansi.Strip(mktView))
	}
	assertExtNarrowScrollRailGap(t, ansi.Strip(mktView), 80, "marketplaces-80x22")

	// 2. Project picker >30 items scrolling + narrow rail gap.
	dirs := make([]string, 0, 36)
	dirs = append(dirs, "")
	for i := 1; i <= 35; i++ {
		dirs = append(dirs, fmt.Sprintf("/Users/demo/repos/project-%02d", i))
	}
	m.screen = "extensions-project"
	m.ext.projectChoices = dirs
	m.ext.projectCursor = 0
	for i := 0; i < 32; i++ {
		n, _ := m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	projView := m.View().Content
	assertExtViewBoundsAndASCII(t, projView, 80, 22, false, "project-scroll")
	if !strings.Contains(ansi.Strip(projView), "project-32") {
		t.Fatalf("project list did not scroll to project-32:\n%s", ansi.Strip(projView))
	}
	assertExtNarrowScrollRailGap(t, ansi.Strip(projView), 80, "project-80x22")

	// 3. Hook template picker >30 items scrolling + inlineChoiceBar Global/Project toggle.
	tpls := make([]hookTemplate, 32)
	for i := range tpls {
		tpls[i] = hookTemplate{
			ID:          fmt.Sprintf("tpl-%02d", i),
			Name:        fmt.Sprintf("Template %02d", i),
			Event:       "PreToolUse",
			Matcher:     "Bash",
			Description: "Audited local hook template description",
			Command:     "/bin/true",
		}
	}
	m.ext.scope.ProjectDir = "/tmp/my-repo"
	m.screen = "extensions-hook-template"
	m.ext.hookTemplates = tpls
	m.ext.hookTemplateCursor = 0
	for i := 0; i < 28; i++ {
		n, _ := m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	tplView := m.View().Content
	assertExtViewBoundsAndASCII(t, tplView, 80, 22, false, "hook-template-scroll")
	if !strings.Contains(ansi.Strip(tplView), "Template 28") {
		t.Fatalf("hook template list did not scroll to Template 28:\n%s", ansi.Strip(tplView))
	}
	assertExtNarrowScrollRailGap(t, ansi.Strip(tplView), 80, "hook-template-80x22")

	// 4. MCP Copy step 1 (>30 targets) + step 2 plan preview clampScroll (no phantom offset).
	targets := make([]extensionScope, 35)
	for i := range targets {
		pid := fmt.Sprintf("p-%02d", i)
		m.profiles = append(m.profiles, profile{
			ID:   pid,
			Name: fmt.Sprintf("Profile %02d", i),
			Kind: profileIsolated,
			Clients: []profileClientHome{
				{ID: "env-" + pid, Client: "codex", Home: "/tmp/" + pid},
			},
		})
		b := profileBinding{ProfileID: pid, Client: "codex", EnvironmentID: "env-" + pid}
		targets[i] = extensionScope{EnvKind: extEnvCodex, Binding: &b}
	}
	m.screen = "extensions-mcp-copy"
	m.ext.mcpCopySource = &mcpServerItem{Name: "github"}
	m.ext.mcpCopyTargets = targets
	m.ext.mcpCopyTargetCursor = 0
	m.ext.mcpCopyPlan = nil
	for i := 0; i < 31; i++ {
		n, _ := m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	copyListView := m.View().Content
	assertExtViewBoundsAndASCII(t, copyListView, 80, 22, false, "mcp-copy-list")
	if !strings.Contains(ansi.Strip(copyListView), "Profile 31") {
		t.Fatalf("MCP copy target list did not scroll to Profile 31:\n%s", ansi.Strip(copyListView))
	}
	assertExtNarrowScrollRailGap(t, ansi.Strip(copyListView), 80, "mcp-copy-list-80x22")

	var previewLines []string
	for i := 0; i < 40; i++ {
		previewLines = append(previewLines, fmt.Sprintf("line-%02d = \"value-%02d\"", i, i))
	}
	m.ext.mcpCopyPlan = &mcpCopyPlan{
		ServerName:      "github",
		SourceClient:    "codex",
		TargetClient:    "antigravity",
		StrippedSecrets: true,
		RedactedKeys:    []string{"GITHUB_TOKEN"},
		Preview:         strings.Join(previewLines, "\n"),
	}
	m.scroll = 0
	maxCopyScroll := m.extensionsMCPCopyPage().MaxScroll
	if maxCopyScroll <= 0 {
		t.Fatalf("expected overflowing MCP copy plan preview, MaxScroll=%d", maxCopyScroll)
	}
	for i := 0; i < maxCopyScroll+25; i++ {
		n, _ := m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	if m.scroll != maxCopyScroll {
		t.Fatalf("MCP copy preview accumulated phantom scroll offset: got %d, want %d", m.scroll, maxCopyScroll)
	}
	n, _ := m.Update(uiKey("up"))
	m = n.(harborModel)
	if m.scroll != maxCopyScroll-1 {
		t.Fatalf("up from clamped bottom did not immediately decrement scroll: got %d, want %d", m.scroll, maxCopyScroll-1)
	}
	assertExtNarrowScrollRailGap(t, ansi.Strip(m.View().Content), 80, "mcp-copy-plan-80x22")

	// 5. Plugin Sync step 1 (>30 profiles) + step 2 diff preview clampScroll.
	sources := make([]profile, 35)
	for i := range sources {
		sources[i] = profile{ID: fmt.Sprintf("sp-%02d", i), Name: fmt.Sprintf("SyncProf %02d", i), Kind: profileIsolated}
	}
	m.screen = "extensions-plugin-sync"
	m.ext.pluginSyncSources = sources
	m.ext.pluginSyncSourceCursor = 0
	m.ext.pluginSyncPlan = nil
	m.ext.pluginSyncResult = nil
	for i := 0; i < 30; i++ {
		n, _ := m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	syncListView := m.View().Content
	assertExtViewBoundsAndASCII(t, syncListView, 80, 22, false, "plugin-sync-list")
	if !strings.Contains(ansi.Strip(syncListView), "SyncProf 30") {
		t.Fatalf("plugin sync source list did not scroll to SyncProf 30:\n%s", ansi.Strip(syncListView))
	}
	assertExtNarrowScrollRailGap(t, ansi.Strip(syncListView), 80, "plugin-sync-list-80x22")

	toInstall := make([]pluginEntry, 35)
	for i := range toInstall {
		toInstall[i] = pluginEntry{ID: fmt.Sprintf("plug-%02d@team", i), Name: fmt.Sprintf("plug-%02d", i)}
	}
	m.ext.pluginSyncPlan = &pluginSyncPlan{
		SourceName:       "Work",
		TargetName:       "Default",
		PluginsToInstall: toInstall,
	}
	m.scroll = 0
	maxSyncScroll := m.extensionsPluginSyncPage().MaxScroll
	for i := 0; i < maxSyncScroll+20; i++ {
		n, _ := m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	if m.scroll != maxSyncScroll {
		t.Fatalf("plugin sync plan accumulated phantom scroll: got %d, want %d", m.scroll, maxSyncScroll)
	}
	assertExtNarrowScrollRailGap(t, ansi.Strip(m.View().Content), 80, "plugin-sync-plan-80x22")

	// 6. Plugin Discover >30 items + uiInlineChoiceBar marketplace filter.
	avail := make([]pluginEntry, 35)
	for i := range avail {
		mkt := "team"
		if i%2 == 1 {
			mkt = "community"
		}
		avail[i] = pluginEntry{ID: fmt.Sprintf("cat-plug-%02d@%s", i, mkt), Name: fmt.Sprintf("cat-plug-%02d", i), Marketplace: mkt, Description: "Plugin description"}
	}
	m.screen = "extensions-plugin-discover"
	m.ext.pluginCatalog = &pluginCatalogResult{
		State: pluginCatalogLoaded,
		Marketplaces: []pluginMarketplaceItem{
			{Name: "team"},
			{Name: "community"},
		},
		Available: avail,
	}
	m.ext.pluginCatalogScopeKey = scope1.scopeKey()
	m.ext.pluginCatalogMarket = ""
	m.ext.pluginCatalogCursor = 0
	m.ext.pluginCatalogScroll = 0
	for i := 0; i < 30; i++ {
		n, _ := m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	pcatView := m.View().Content
	assertExtViewBoundsAndASCII(t, pcatView, 80, 22, false, "plugin-discover-scroll")
	if !strings.Contains(ansi.Strip(pcatView), "cat-plug-30@team") {
		t.Fatalf("plugin discover did not scroll to cat-plug-30@team:\n%s", ansi.Strip(pcatView))
	}
	assertExtNarrowScrollRailGap(t, ansi.Strip(pcatView), 80, "plugin-discover-80x22")

	// Click marketplace segment in uiInlineChoiceBar to filter to "community".
	pcatPage := m.extensionsPluginDiscoverPage()
	var segHit uiRect
	for _, h := range pcatPage.Hits {
		if h.ID == "ext:pcat-mktbar:seg:2" {
			segHit = h
			break
		}
	}
	if segHit.ID == "" {
		t.Fatalf("expected uiInlineChoiceBar segment hit ext:pcat-mktbar:seg:2, hits=%+v", pcatPage.Hits)
	}
	m.View()
	n, _ = m.Update(tea.MouseClickMsg{X: segHit.X, Y: segHit.Y, Button: tea.MouseLeft})
	m = n.(harborModel)
	if m.ext.pluginCatalogMarket != "community" {
		t.Fatalf("clicking marketplace segment did not select community: got %q", m.ext.pluginCatalogMarket)
	}
}

func TestExtensionsM5WorkspaceHookMultiSelectInteractionValidationAndRender(t *testing.T) {
	// Unit test for buildWorkspaceHookFromSelectedEvents helper.
	if _, err := buildWorkspaceHookFromSelectedEvents("Notify", "/bin/echo ok", nil, 15, true); err == nil {
		t.Fatal("expected error for empty selected events")
	}
	if hk, err := buildWorkspaceHookFromSelectedEvents("Notify Me", "/bin/echo ok", []string{"blocked", "exited", "blocked"}, 30, false); err != nil {
		t.Fatalf("buildWorkspaceHookFromSelectedEvents failed: %v", err)
	} else if hk.ID != "notify-me" || !slices.Equal(hk.Events, []string{"blocked", "exited"}) || hk.MinDurationSeconds != 30 || hk.OnlyUnfocused {
		t.Fatalf("unexpected workspace hook built: %+v", hk)
	}

	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	m := newHarborModel(f)
	m.width, m.height = 100, 30
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatHooks
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// Open Add Workspace Event Hook via `A`.
	n, _ := m.Update(uiKey("A"))
	m = n.(harborModel)
	if m.screen != "extensions-workspace-hook-add" || m.ext.wsHookCursor != 0 {
		t.Fatalf("A did not open workspace hook add form: screen=%q cursor=%d", m.screen, m.ext.wsHookCursor)
	}
	if !m.extensionsEditingText() {
		t.Fatal("expected extensionsEditingText()=true on Name field (0)")
	}
	if got := m.ext.wsHookEventsMS.SelectedValues(); !slices.Equal(got, []string{"idle", "blocked", "exited"}) {
		t.Fatalf("expected all 3 events pre-checked, got %v", got)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "3 selected") {
		t.Fatalf("expected '3 selected' in Events groupBand:\n%s", ansi.Strip(m.View().Content))
	}

	// Type Name ("Slack Alert"), Tab -> Command ("/usr/local/bin/notify.sh"), Tab -> Events (2).
	for _, ch := range "Slack Alert" {
		n, _ = m.Update(uiKey(string(ch)))
		m = n.(harborModel)
	}
	n, _ = m.Update(uiKey("tab"))
	m = n.(harborModel)
	if m.ext.wsHookCursor != 1 || !m.extensionsEditingText() {
		t.Fatalf("Tab to Command failed: cursor=%d editing=%v", m.ext.wsHookCursor, m.extensionsEditingText())
	}
	for _, ch := range "/usr/local/bin/notify.sh" {
		n, _ = m.Update(uiKey(string(ch)))
		m = n.(harborModel)
	}
	n, _ = m.Update(uiKey("tab"))
	m = n.(harborModel)
	if m.ext.wsHookCursor != 2 || m.extensionsEditingText() {
		t.Fatalf("Tab to Events multi-select should blur text input: cursor=%d editing=%v", m.ext.wsHookCursor, m.extensionsEditingText())
	}

	// Uncheck all 3 events with Space / Down / Space / Down / Space -> verify "0 selected" and validation block on Ctrl+S.
	n, _ = m.Update(uiKey("space")) // uncheck idle (0)
	m = n.(harborModel)
	n, _ = m.Update(uiKey("down")) // move to blocked (1)
	m = n.(harborModel)
	n, _ = m.Update(uiKey("space")) // uncheck blocked (1)
	m = n.(harborModel)
	n, _ = m.Update(uiKey("down")) // move to exited (2)
	m = n.(harborModel)
	n, _ = m.Update(uiKey("space")) // uncheck exited (2)
	m = n.(harborModel)

	if len(m.ext.wsHookEventsMS.SelectedValues()) != 0 {
		t.Fatalf("expected 0 events selected after toggling all off, got %v", m.ext.wsHookEventsMS.SelectedValues())
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "0 selected") {
		t.Fatalf("expected '0 selected' summary when 0 events checked:\n%s", ansi.Strip(m.View().Content))
	}

	// Attempting Ctrl+S with 0 events must show warning notice, stay on screen, and NOT call UpsertWorkspaceHookV2.
	n, cmd := m.Update(uiKey("ctrl+s"))
	m = n.(harborModel)
	if cmd != nil || m.screen != "extensions-workspace-hook-add" || !m.ext.noticeWarn || m.ext.notice != workspaceHookEventsRequired {
		t.Fatalf("0-event save did not reject cleanly: screen=%q cmd=%v warn=%v notice=%q", m.screen, cmd != nil, m.ext.noticeWarn, m.ext.notice)
	}

	// Pressing Down at bottom of multi-select (index 2) advances to Min duration (3); Up returns to Events (2).
	n, _ = m.Update(uiKey("down"))
	m = n.(harborModel)
	if m.ext.wsHookCursor != 3 {
		t.Fatalf("Down at bottom of Events did not advance to Min duration (3): got %d", m.ext.wsHookCursor)
	}
	n, _ = m.Update(uiKey("up"))
	m = n.(harborModel)
	if m.ext.wsHookCursor != 2 || m.ext.wsHookEventsMS.Cursor() != 2 {
		t.Fatalf("Up from Min duration did not re-enter bottom of Events: cursor=%d msCursor=%d", m.ext.wsHookCursor, m.ext.wsHookEventsMS.Cursor())
	}
	// Up to blocked (1), Up to idle (0), Up again -> Command (1).
	n, _ = m.Update(uiKey("up"))
	m = n.(harborModel)
	n, _ = m.Update(uiKey("up"))
	m = n.(harborModel)
	if m.ext.wsHookCursor != 2 || m.ext.wsHookEventsMS.Cursor() != 0 {
		t.Fatalf("expected cursor at idle (0), got field=%d ms=%d", m.ext.wsHookCursor, m.ext.wsHookEventsMS.Cursor())
	}
	n, _ = m.Update(uiKey("up"))
	m = n.(harborModel)
	if m.ext.wsHookCursor != 1 || !m.extensionsEditingText() {
		t.Fatalf("Up from top of Events did not focus Command (1): field=%d editing=%v", m.ext.wsHookCursor, m.extensionsEditingText())
	}

	// Mouse click on "ext:wsh:ev:blocked" and "ext:wsh:ev:exited" blurs text input, focuses field 2, and checks both!
	_ = m.View()
	clickEvent := func(hitID string) {
		t.Helper()
		var rect uiRect
		for _, h := range m.cachedMouseRegions() {
			if h.ID == hitID {
				rect = h
				break
			}
		}
		if rect.ID == "" {
			t.Fatalf("missing hit rect %q in %+v", hitID, m.cachedMouseRegions())
		}
		n, _ := m.Update(tea.MouseClickMsg{X: rect.X + 1, Y: rect.Y, Button: tea.MouseLeft})
		m = n.(harborModel)
		_ = m.View()
	}
	clickEvent("ext:wsh:ev:blocked")
	clickEvent("ext:wsh:ev:exited")
	if m.ext.notice != "" || strings.Contains(ansi.Strip(m.View().Content), workspaceHookEventsRequired) {
		t.Fatalf("event clicks left stale validation: %s", m.View().Content)
	}
	if m.ext.wsHookCursor != 2 || m.extensionsEditingText() {
		t.Fatalf("clicking event did not focus Events field & blur input: field=%d editing=%v", m.ext.wsHookCursor, m.extensionsEditingText())
	}
	if got := m.ext.wsHookEventsMS.SelectedValues(); !slices.Equal(got, []string{"blocked", "exited"}) {
		t.Fatalf("mouse click subset mismatch: got %v, want [blocked exited]", got)
	}

	// Render matrix across 160x45, 100x30, 80x24, 60x24, and short overflowing 60x12 across color, NO_COLOR, and ASCII.
	sizes := [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {60, 12}}
	modes := []struct {
		name  string
		ascii bool
		noCol bool
	}{
		{"color", false, false},
		{"no_color", false, true},
		{"ascii", true, true},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			if mode.noCol {
				t.Setenv("NO_COLOR", "1")
			}
			if mode.ascii {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			} else {
				t.Setenv("AGENT_HARBOR_ASCII", "")
				t.Setenv("TERM", "xterm-256color")
			}
			for _, sz := range sizes {
				mm := m
				mm.width, mm.height = sz[0], sz[1]
				out := mm.View().Content
				assertExtViewBoundsAndASCII(t, out, sz[0], sz[1], mode.ascii, fmt.Sprintf("wsh-%s-%dx%d", mode.name, sz[0], sz[1]))
				if sz[0] == 60 && sz[1] == 12 {
					plain := ansi.Strip(out)
					if !strings.Contains(plain, "exited") || !strings.Contains(plain, "Only unfocused") {
						t.Fatalf("wsh-short-60x12 must show both the focused event and the last field:\n%s", plain)
					}
				}
			}
		})
	}

	// Save with Ctrl+S -> calls UpsertWorkspaceHookV2 with ["blocked", "exited"] and returns to extensions.
	n, cmd = m.Update(uiKey("ctrl+s"))
	m = settleApp(n, cmd).(harborModel)
	if m.screen != "extensions" {
		t.Fatalf("Ctrl+S save did not return to extensions: screen=%q notice=%q", m.screen, m.ext.notice)
	}
	if countCall(f.Calls, "ext-ws-hook-upsert:slack-alert") != 1 {
		t.Fatalf("expected UpsertWorkspaceHookV2 call for slack-alert, got calls=%v", f.Calls)
	}
}

func TestExtensionsM5UnifiedAddSubscreenShellAllModes(t *testing.T) {
	f, p1, b1, p2, _, pAGY, bAGY := extTestFixture(t)
	codexScope := normalizeExtensionScope(extensionScope{EnvKind: extEnvCodex, Binding: &b1, ProjectDir: "/tmp/my-repo"})
	agyScope := normalizeExtensionScope(extensionScope{EnvKind: extEnvAGY, Binding: &bAGY, ProjectDir: "/tmp/my-repo"})

	kinds := []struct {
		kind      string
		scope     extensionScope
		wantTitle string
		wantSkill bool
	}{
		{"skill", codexScope, "Add Skill", true},
		{"plugin", codexScope, "Add Plugin", false},
		{"marketplace", codexScope, "Add Marketplace Source", false},
		{"agy-validate", agyScope, "Validate Antigravity Plugin / Marketplace", false},
		{"agy-link", agyScope, "Generate Antigravity Marketplace Link", false},
	}
	sizes := [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}}
	modes := []struct {
		name  string
		ascii bool
		noCol bool
	}{
		{"color", false, false},
		{"no_color", false, true},
		{"ascii", true, true},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			if mode.noCol {
				t.Setenv("NO_COLOR", "1")
			}
			if mode.ascii {
				t.Setenv("AGENT_HARBOR_ASCII", "1")
			} else {
				t.Setenv("AGENT_HARBOR_ASCII", "")
				t.Setenv("TERM", "xterm-256color")
			}
			for _, tc := range kinds {
				for _, sz := range sizes {
					m := newHarborModel(f)
					m.width, m.height = sz[0], sz[1]
					m.profiles = []profile{p1, p2, pAGY}
					m.activeProfile = &b1
					m.ext.initialized = true
					m.ext.scope = tc.scope
					m.screen = "extensions-add"
					m.ext.addKind = tc.kind
					m.ext.addTarget = skillInstallSharedGlobal
					m.ext.notice = "Sample notice for unified add subscreen shell."
					m.input.SetValue("")
					m.input.Focus()

					page := m.extensionsAddPage()
					if page.PinnedTop != 1 {
						t.Fatalf("kind=%s size=%v: expected PinnedTop=1, got %d", tc.kind, sz, page.PinnedTop)
					}
					out := m.View().Content
					assertExtViewBoundsAndASCII(t, out, sz[0], sz[1], mode.ascii, fmt.Sprintf("add-%s-%s-%dx%d", tc.kind, mode.name, sz[0], sz[1]))
					plain := ansi.Strip(out)
					if !strings.Contains(plain, "Environment:") {
						t.Fatalf("kind=%s size=%v missing Environment context header:\n%s", tc.kind, sz, plain)
					}
					if tc.wantSkill && !strings.Contains(plain, "Target:") {
						t.Fatalf("skill add missing Target bar:\n%s", plain)
					}
					if !tc.wantSkill && strings.Contains(plain, "Target: Shared") {
						t.Fatalf("non-skill add %q unexpectedly rendered skill target bar:\n%s", tc.kind, plain)
					}
				}
			}
		})
	}

	// Verify narrow overflowing extensions-add (long notice at 60x14) keeps 1-cell breathing gap before scrollRail.
	t.Setenv("NO_COLOR", "")
	t.Setenv("AGENT_HARBOR_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	m := newHarborModel(f)
	m.width, m.height = 60, 14
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.ext.initialized = true
	m.ext.scope = codexScope
	m.screen = "extensions-add"
	m.ext.addKind = "marketplace"
	m.ext.notice = strings.Repeat("Long validation detail explaining marketplace error. ", 10)
	m.ext.noticeWarn = true
	m.input.Focus()
	out := m.View().Content
	assertExtViewBoundsAndASCII(t, out, 60, 14, false, "add-overflow-60x14")
	assertExtNarrowScrollRailGap(t, ansi.Strip(out), 60, "add-overflow-60x14")
}

func TestExtensionsM5ReviewRegressions(t *testing.T) {
	f, p1, b1, p2, _, _, _ := extTestFixture(t)
	codexScope := normalizeExtensionScope(extensionScope{EnvKind: extEnvCodex, Binding: &b1})

	// 1. P1 regression: wheel scroll on Marketplaces / pickers must NOT mutate cursor or action target.
	mkts := make([]pluginMarketplaceItem, 12)
	for i := range mkts {
		mkts[i] = pluginMarketplaceItem{
			Name:       fmt.Sprintf("source-%02d", i+1),
			SourceType: "git",
			Source:     fmt.Sprintf("https://example.com/mkt-%02d.git", i+1),
		}
	}

	m := newHarborModel(f)
	m.width, m.height = 80, 12
	m.profiles = []profile{p1, p2}
	m.activeProfile = &b1
	m.ext.initialized = true
	m.ext.scope = codexScope
	m.ext.category = extCatPlugins
	m.screen = "extensions-marketplaces"
	m.ext.marketplaces = mkts
	m.ext.marketplacesScopeKey = codexScope.scopeKey()
	m.ext.marketplacesCursor = 0

	wheelDown := tea.MouseWheelMsg{X: 10, Y: 5, Button: tea.MouseWheelDown}
	n, cmd := m.Update(wheelDown)
	m = settleApp(n, cmd).(harborModel)
	if m.ext.marketplacesCursor != 0 || m.ext.marketplacesVP.scroll <= 0 {
		t.Fatalf("wheel down mutated marketplacesCursor=%d or failed to advance scroll=%d", m.ext.marketplacesCursor, m.ext.marketplacesVP.scroll)
	}
	f.Calls = nil
	n, cmd = m.Update(uiKey("u"))
	m = settleApp(n, cmd).(harborModel)
	if !slices.Contains(f.Calls, "ext-plugin-action:marketplace-upgrade:source-01") {
		t.Fatalf("expected upgrade to target selected source-01 after wheel, got calls: %v", f.Calls)
	}

	// 2. P1 regression: Workspace Hook 0-event validation warning stays visible at inner 46x15 (outer 60x24).
	m.width, m.height = 46, 15
	m.ext.category = extCatHooks
	m.screen = "extensions"
	n, cmd = m.Update(uiKey("A"))
	m = settleApp(n, cmd).(harborModel)
	m.input.SetValue("narrow-hook")
	n, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = settleApp(n, cmd).(harborModel)
	m.input.SetValue("/bin/true")
	n, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = settleApp(n, cmd).(harborModel)
	for range 3 {
		n, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		m = settleApp(n, cmd).(harborModel)
		n, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		m = settleApp(n, cmd).(harborModel)
	}
	n, cmd = m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m = settleApp(n, cmd).(harborModel)
	plain46x15 := ansi.Strip(m.View().Content)
	if !strings.Contains(plain46x15, workspaceHookEventsRequired) || !strings.Contains(plain46x15, "Only unfocused") {
		t.Fatalf("validation and Only unfocused must fit the 46x15 popup:\n%s", plain46x15)
	}
	n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = n.(harborModel)
	if m.ext.notice != "" || !strings.Contains(ansi.Strip(m.View().Content), "1 selected") {
		t.Fatalf("event toggle left stale validation: %s", m.View().Content)
	}

	// 3. P2 regression: first click on unfocused stepper row label focuses without mutating value; second click cycles.
	m.width, m.height = 100, 30
	m.ext.wsHookCursor = 0
	m.ext.wsHookMinDur = 15
	page, _ := m.extensionsPage()
	var durRowHit uiRect
	for _, h := range page.Hits {
		if h.ID == "ext:wsh:3" {
			durRowHit = h
			break
		}
	}
	if durRowHit.ID == "" {
		t.Fatal("missing ext:wsh:3 hit rect")
	}
	clickDurLabel := tea.MouseClickMsg{X: durRowHit.X + 1, Y: durRowHit.Y, Button: tea.MouseLeft}
	n, cmd = m.Update(clickDurLabel)
	m = settleApp(n, cmd).(harborModel)
	if m.ext.wsHookCursor != 3 || m.ext.wsHookMinDur != 15 {
		t.Fatalf("first click on unfocused stepper label should only focus (cursor=%d minDur=%d)", m.ext.wsHookCursor, m.ext.wsHookMinDur)
	}
	n, cmd = m.Update(clickDurLabel)
	m = settleApp(n, cmd).(harborModel)
	if m.ext.wsHookMinDur != 30 {
		t.Fatalf("second click on focused stepper label should advance minDur to 30, got %d", m.ext.wsHookMinDur)
	}

	// 4. P2 regression: overflowing Marketplace notice & Plugin Catalog error scroll cleanly.
	m.width, m.height = 50, 10
	m.ext.scope = extensionScope{EnvKind: extEnvAGY}
	m.screen = "extensions-marketplaces"
	m.ext.marketplaces = nil
	m.ext.notice = strings.Repeat("AGY link output line detail. ", 18) + "TAIL_MARKER_MKT"
	m.scroll = 0
	for range 12 {
		n, cmd = m.Update(uiKey("j"))
		m = settleApp(n, cmd).(harborModel)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "TAIL_MARKER_MKT") {
		t.Fatalf("overflowing AGY Marketplaces notice could not scroll to TAIL_MARKER_MKT:\n%s", ansi.Strip(m.View().Content))
	}

	m.screen = "extensions-plugin-discover"
	m.ext.notice = ""
	m.ext.pluginCatalogScroll = 0
	m.ext.pluginCatalog = &pluginCatalogResult{
		State: pluginCatalogError,
		Error: strings.Repeat("Detailed plugin catalog CLI failure diagnostic. ", 16) + "TAIL_MARKER_PCAT",
	}
	for range 24 {
		n, cmd = m.Update(uiKey("j"))
		m = settleApp(n, cmd).(harborModel)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "TAIL_MARKER_PCAT") {
		t.Fatalf("overflowing Plugin Catalog error could not scroll to TAIL_MARKER_PCAT:\n%s", ansi.Strip(m.View().Content))
	}

	// 5. P2 regression: AGENT_HARBOR_ASCII=1 sanitizes non-ASCII user text in rendered view while preserving draft value.
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	t.Setenv("NO_COLOR", "1")
	m.width, m.height = 80, 24
	m.screen = "extensions-workspace-hook-add"
	m.ext.wsHookCursor = 0
	m.ext.wsHookName = "café-日本語"
	m.input.SetValue("café-日本語")
	m.input.Focus()
	asciiOut := m.View().Content
	assertExtViewBoundsAndASCII(t, asciiOut, 80, 24, true, "ws-hook-unicode-draft-ascii")
	if m.ext.wsHookName != "café-日本語" || m.input.Value() != "café-日本語" {
		t.Fatalf("ASCII display sanitizer mutated underlying draft value: %q / %q", m.ext.wsHookName, m.input.Value())
	}
}

func TestExtensionsMCPPresetAddEntry(t *testing.T) {
	f, p1, b1, _, _, _, _ := extTestFixture(t)
	m := newHarborModel(f)
	m.width, m.height = 110, 24
	m.profiles = []profile{p1}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatMCP
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
	press := func(key string) {
		next, cmd := m.Update(uiKey(key))
		m = settleApp(next, cmd).(harborModel)
	}

	main := ansi.Strip(m.View().Content)
	for _, name := range []string{"1 Skills", "2 Hooks", "3 MCP Servers", "4 Plugins", "5 Instructions & Agents"} {
		if !strings.Contains(main, name) {
			t.Errorf("category bar is missing %q:\n%s", name, main)
		}
	}
	press("a")
	for _, width := range []int{110, 80, 60, 41} {
		m.width = width
		view := m.View().Content
		assertExtViewBoundsAndASCII(t, view, width, 24, false, "MCP preset chooser")
		for _, name := range []string{"Browser", "Computer Use", "Custom MCP"} {
			if !strings.Contains(ansi.Strip(view), name) {
				t.Errorf("width %d missing %q:\n%s", width, name, ansi.Strip(view))
			}
		}
	}
	press("enter")
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Isolated Chrome") || !strings.Contains(got, p1.Name) {
		t.Fatalf("expected browser setup and target Profile:\n%s", got)
	}
	press("esc")
	press("esc")
	if countCall(f.Calls, "ext-mcp-add:") != 0 {
		t.Fatalf("opening and canceling the preset wrote configuration: %v", f.Calls)
	}
	press("a")
	press("down")
	press("down")
	press("enter")
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Name") || !strings.Contains(got, "Streamable HTTP URL") {
		t.Fatalf("Custom MCP did not open the existing manual form:\n%s", got)
	}
}

func TestExtensionsMCPPresetInstallationSelectsServer(t *testing.T) {
	f, p1, b1, _, _, _, _ := extTestFixture(t)
	existingID := "codex:global:alpha"
	f.ExtMCPProbeResults = map[string]mcpProbeResult{"chrome-devtools": {Connected: true, ToolCount: 1}}
	f.ExtMCPV2 = map[string]mcpSnapshot{"codex:" + b1.ProfileID: {
		Servers: []mcpServerItem{{ID: existingID, Name: "alpha", Client: "codex", Enabled: true}},
	}}
	m := newHarborModel(f)
	m.width, m.height = 110, 24
	m.profiles = []profile{p1}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatMCP
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
	for _, key := range []string{"a", "enter", "space", "enter"} {
		n, cmd := m.Update(uiKey(key))
		m = settleApp(n, cmd).(harborModel)
	}
	entry, ok := m.selectedExtEntry()
	if !ok || entry.mcp == nil || entry.mcp.Name != "chrome-devtools" || m.screen != "extensions" {
		t.Fatalf("saved server not selected:\n%s", ansi.Strip(m.View().Content))
	}

	// A concurrent or earlier configuration is located, even when the popup's
	// snapshot did not know about it when the Add flow started.
	f.ExtActionErr = map[string]error{"ext-mcp-add:chrome-devtools": errMCPServerExists}
	for _, key := range []string{"home", "a", "enter", "enter"} {
		n, cmd := m.Update(uiKey(key))
		m = settleApp(n, cmd).(harborModel)
	}
	entry, ok = m.selectedExtEntry()
	if !ok || entry.mcp == nil || entry.mcp.Name != "chrome-devtools" || !strings.Contains(ansi.Strip(m.View().Content), "already configured") {
		t.Fatalf("existing server not selected after duplicate add:\n%s", ansi.Strip(m.View().Content))
	}
}

func TestExtensionsMCPPresetVerificationBelongsToTheSelectedProfile(t *testing.T) {
	f, p1, b1, p2, b2, _, _ := extTestFixture(t)
	req := chromeDevToolsMCP(false)
	f.ExtMCPV2 = map[string]mcpSnapshot{"*": {Servers: []mcpServerItem{
		{ID: "codex:global:chrome-devtools", Name: req.Name, Command: req.Command, Args: req.Args, Client: "codex", Enabled: true, CommandFound: true},
	}}}
	m := newHarborModel(f)
	m.width, m.height = 110, 24
	m.profiles = []profile{p1, p2}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatMCP
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
	press := func(key string) {
		n, cmd := m.Update(uiKey(key))
		m = settleApp(n, cmd).(harborModel)
	}
	press("v")
	press("enter")
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Verified by you") {
		t.Fatalf("Profile A verification was not shown:\n%s", got)
	}
	next := extensionScope{EnvKind: extEnvCodex, Binding: &b2}
	cmd := m.switchExtensionScope(next)
	m = settleApp(m, cmd).(harborModel)
	if got := ansi.Strip(m.View().Content); strings.Contains(got, "Verified by you") || !strings.Contains(got, "Configured") {
		t.Fatalf("Profile A verification carried into Profile B:\n%s", got)
	}
	press("v")
	press("enter")
	scopeKey := m.ext.scope.scopeKey()
	n, cmd := m.Update(appExtEditorDone{scopeKey: scopeKey, category: extCatMCP, path: "config.toml"})
	m = settleApp(n, cmd).(harborModel)
	if got := ansi.Strip(m.View().Content); strings.Contains(got, "Verified by you") {
		t.Fatalf("Editing config kept an old verification:\n%s", got)
	}
}
