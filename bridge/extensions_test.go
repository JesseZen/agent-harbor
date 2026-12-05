package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestScanLocalSkillsDeduplicatesSymlinkAndReadsProfileToggle(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	sharedDir := filepath.Join(home, ".agents", "skills", "code-review")
	profileA := filepath.Join(root, "profile-a")
	profileB := filepath.Join(root, "profile-b")
	for _, d := range []string{sharedDir, filepath.Join(profileA, "skills"), filepath.Join(profileB, "skills"), filepath.Join(profileA, "skills", "local-only")} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "SKILL.md"), []byte("---\nname: code-review\ndescription: Review branch changes\n---\nbody\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sharedDir, filepath.Join(profileA, "skills", "code-review")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profileA, "skills", "local-only", "SKILL.md"), []byte("---\nname: local-only\ndescription: Profile A only\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Disable shared skill in Profile A only; keep unrelated config comments intact.
	if err := os.WriteFile(filepath.Join(profileA, "config.toml"), []byte("# keep comment\nmodel = \"gpt-5\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	sharedFile := filepath.Join(sharedDir, "SKILL.md")
	if err := writeCodexSkillConfigFallback(profileA, sharedFile, false); err != nil {
		t.Fatal(err)
	}
	rawCfg, err := os.ReadFile(filepath.Join(profileA, "config.toml"))
	if err != nil || !strings.Contains(string(rawCfg), "# keep comment") || !strings.Contains(string(rawCfg), `model = "gpt-5"`) {
		t.Fatalf("fallback writer dropped unrelated config: %s %v", string(rawCfg), err)
	}

	itemsA, _ := scanLocalSkills(home, profileA)
	if len(itemsA) != 2 {
		t.Fatalf("expected 2 deduplicated skills in Profile A, got %+v", itemsA)
	}
	if itemsA[0].Name != "code-review" || itemsA[0].Enabled || itemsA[0].Scope != "global-shared" {
		t.Fatalf("shared skill should be disabled in Profile A: %+v", itemsA[0])
	}
	if itemsA[1].Name != "local-only" || !itemsA[1].Enabled || itemsA[1].Scope != "profile" {
		t.Fatalf("local skill unexpected: %+v", itemsA[1])
	}

	// Profile B still sees the shared skill as enabled!
	itemsB, _ := scanLocalSkills(home, profileB)
	if len(itemsB) != 1 || itemsB[0].Name != "code-review" || !itemsB[0].Enabled {
		t.Fatalf("disabling in Profile A leaked to Profile B: %+v", itemsB)
	}

	// Re-enabling updates existing [[skills.config]] block without duplicating it.
	if err := writeCodexSkillConfigFallback(profileA, sharedFile, true); err != nil {
		t.Fatal(err)
	}
	rawCfg, _ = os.ReadFile(filepath.Join(profileA, "config.toml"))
	if strings.Count(string(rawCfg), "[[skills.config]]") != 1 {
		t.Fatalf("duplicate [[skills.config]] entries written:\n%s", string(rawCfg))
	}
	itemsA, _ = scanLocalSkills(home, profileA)
	if !itemsA[0].Enabled {
		t.Fatalf("re-enabled skill still disabled: %+v", itemsA[0])
	}
}

func TestResolveSkillsCLIPriority(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	mkExec := func(path string) {
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGENT_HARBOR_SKILLS_BIN", "")
	if mode, _ := resolveSkillsCLI([]string{"PATH=" + binDir}); mode != "unavailable" {
		t.Fatalf("expected unavailable, got %q", mode)
	}
	npxPath := filepath.Join(binDir, "npx")
	mkExec(npxPath)
	if mode, got := resolveSkillsCLI([]string{"PATH=" + binDir}); mode != "npx" || got != npxPath {
		t.Fatalf("expected npx fallback, got %q %q", mode, got)
	}
	skillsPath := filepath.Join(binDir, "skills")
	mkExec(skillsPath)
	if mode, got := resolveSkillsCLI([]string{"PATH=" + binDir}); mode != "path" || got != skillsPath {
		t.Fatalf("expected PATH skills, got %q %q", mode, got)
	}
	override := filepath.Join(root, "custom-skills")
	mkExec(override)
	t.Setenv("AGENT_HARBOR_SKILLS_BIN", override)
	if mode, got := resolveSkillsCLI([]string{"PATH=" + binDir}); mode != "companion" || got != override {
		t.Fatalf("expected companion override, got %q %q", mode, got)
	}
}

func TestParseSkillsCatalogResponse(t *testing.T) {
	result, err := parseSkillsCatalogResponse([]byte(`{"skills":[{"id":"vercel-labs/agent-skills/react","source":"vercel-labs/agent-skills","skillId":"react","name":"React","installs":42}]}`))
	if err != nil || len(result) != 1 || result[0].Skill != "react" || result[0].Installs != 42 {
		t.Fatalf("unexpected catalog result: %+v %v", result, err)
	}
}

func TestSkillInputClassifiesKeywordsAndSources(t *testing.T) {
	for _, keyword := range []string{"tdd", "react", "code-review"} {
		if skillInputIsSource(keyword) {
			t.Fatalf("keyword classified as source: %q", keyword)
		}
	}
	for _, source := range []string{"owner/repo", "https://example.test/skills.git", "/tmp/skills", "git@example.test:owner/repo.git"} {
		if !skillInputIsSource(source) {
			t.Fatalf("source classified as keyword: %q", source)
		}
	}
	if got, err := buildSkillsCLIArgs("path", "add", "tdd"); err == nil {
		t.Fatalf("keyword reached skills add: %v", got)
	}
	if got, err := buildSkillsCLIArgs("npx", "add", "owner/repo"); err != nil || strings.Join(got, " ") != "--yes skills add owner/repo -g -a codex" {
		t.Fatalf("repository should run skills add: %v %v", got, err)
	}
}

func extTestFixture(t *testing.T) (*fakeApplicationService, profile, profileBinding, profile, profileBinding, profile, profileBinding) {
	t.Helper()
	t.Setenv("TERM", "xterm-256color")
	f := &fakeApplicationService{}
	p1, err := f.CreateProfile(profileCreateRequest{Name: "Default", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := bindingOf(p1, "codex")
	p2, err := f.CreateProfile(profileCreateRequest{Name: "Work", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := bindingOf(p2, "codex")
	pAGY := profile{
		ID:          "agy-profile-1",
		WorkspaceID: p1.WorkspaceID,
		Name:        "Antigravity",
		Kind:        profileExisting,
		Clients:     []profileClientHome{{ID: "agy-env-1", Client: agyClient, Home: "/home/test/.gemini/antigravity-cli"}},
	}
	f.ProfileRecords = append(f.ProfileRecords, pAGY)
	bAGY, _ := bindingOf(pAGY, agyClient)
	return f, p1, b1, p2, b2, pAGY, bAGY
}

func TestExtensionsV2CategoryScopeNavigationAndCaching(t *testing.T) {
	f, p1, b1, p2, _, pAGY, bAGY := extTestFixture(t)
	f.Sessions = []sessionView{{
		session: session{ID: "s1", Name: "Repo", CLI: "codex", Profile: &b1, WorkingDirectory: "/tmp/my-repo"},
	}}
	f.ExtSkillsV2 = map[string]skillSnapshot{
		"codex:" + b1.ProfileID: {
			Skills: []skillEntry{
				{ID: "built-in:agent-harbor", Name: "agent-harbor", IsBuiltIn: true, BuiltInStatus: bundledSkillUpdateReady, BuiltInFiles: []string{"SKILL.md", "references/codex-and-magpie.md", "references/antigravity-cli.md", "references/herdr-panes-and-messaging.md", "references/edit-resume-and-stop.md"}, Enabled: true, Toggleable: true, Updatable: true, Removable: true},
				{ID: "/s/review", Name: "code-review", Description: "Review branch", Scope: "shared", Path: "/s/review/SKILL.md", Dir: "/s/review", Enabled: true, Toggleable: true, Removable: true},
			},
		},
		"agy": {
			Skills: []skillEntry{
				{ID: "/agy/only", Name: "agy-helper", Description: "AGY only skill", Scope: "agy", Dir: "/agy/only", Enabled: true, Shareable: true, Removable: true},
			},
		},
		"shared": {
			Skills: []skillEntry{
				{ID: "/shared/one", Name: "shared-one", Description: "Shared skill", Scope: "shared", Dir: "/shared/one", Enabled: true, Removable: true},
			},
		},
	}
	f.ExtHooksV2 = map[string]hooksSnapshot{
		"*": {
			Bridges: []hookBridgeItem{{ID: hookBridgeIDHerdrIdentityCodex, Name: "Herdr Identity Hook", Status: "not_installed", Summary: "Missing", Fixable: true}},
		},
	}
	f.ExtMCPV2 = map[string]mcpSnapshot{
		"*": {
			Servers: []mcpServerItem{{ID: "mcp-1", Name: "github", Transport: mcpTransportStdio, Command: "npx", CommandFound: true, Enabled: true, Toggleable: true}},
		},
	}
	f.ExtPluginsV2 = map[string]pluginsSnapshot{
		"*": {
			Plugins: []pluginEntry{{ID: "reviewer@team", Name: "reviewer", Client: "codex", Installed: true, Enabled: true}},
		},
	}
	f.ExtRulesV2 = map[string]rulesSnapshot{
		"codex:" + b1.ProfileID: {Entries: []rulesEntry{{Name: "AGENTS.md", Kind: rulesKindRule, Source: "Personal", Path: "/profiles/work/AGENTS.md"}}},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.sessions = f.Sessions
	m.activeProfile = &b1

	// Enter Extensions via right tab navigation.
	n, cmd := m.Update(uiKey("right"))
	m = settleApp(n, cmd).(harborModel)
	if m.screen != "extensions" || m.ext.scope.EnvKind != extEnvCodex || m.ext.scope.ProjectDir != "/tmp/my-repo" {
		t.Fatalf("unexpected initial scope: screen=%q scope=%+v", m.screen, m.ext.scope)
	}
	// Lazy loading: only Skills inspected initially, not Hooks/MCP/Plugins.
	if countCall(f.Calls, "ext-skills-inspect") != 1 || countCall(f.Calls, "ext-hooks-inspect") != 0 || countCall(f.Calls, "ext-mcp-inspect") != 0 || countCall(f.Calls, "ext-plugins-inspect") != 0 {
		t.Fatalf("expected lazy load of Skills only, calls=%v", f.Calls)
	}

	// Switch categories via number keys 2, 3, 4, 5 and Tab/Shift+Tab.
	for _, step := range []struct {
		key  string
		cat  extensionCategory
		want string
	}{
		{"2", extCatHooks, "Herdr Identity Hook"},
		{"3", extCatMCP, "github"},
		{"4", extCatPlugins, "reviewer"},
		{"5", extCatRules, "AGENTS.md"},
		{"tab", extCatSkills, "code-review"},
		{"shift+tab", extCatRules, "AGENTS.md"},
	} {
		n, cmd = m.Update(uiKey(step.key))
		m = settleApp(n, cmd).(harborModel)
		if m.activeExtCategory() != step.cat {
			t.Fatalf("key %q -> category %q, want %q", step.key, m.activeExtCategory(), step.cat)
		}
		if !strings.Contains(cleanUI(m.View().Content), step.want) {
			t.Fatalf("category %q missing %q:\n%s", step.cat, step.want, cleanUI(m.View().Content))
		}
	}

	// Returning to Skills uses fresh 30s cache (no extra InspectSkillsV2 call).
	skillsBefore := countCall(f.Calls, "ext-skills-inspect")
	n, cmd = m.Update(uiKey("1"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-skills-inspect") != skillsBefore {
		t.Fatalf("cached Skills triggered extra inspection: %v", f.Calls)
	}

	// Mouse click on category bar switches category.
	p, _ := m.extensionsPage()
	var mcpHit uiRect
	foundHit := false
	for _, h := range p.Hits {
		if h.ID == "ext:cat:mcp" {
			mcpHit = h
			foundHit = true
			break
		}
	}
	if !foundHit {
		t.Fatalf("missing mouse hit ext:cat:mcp in %+v", p.Hits)
	}
	n, cmd = m.Update(tea.MouseClickMsg(tea.Mouse{X: mcpHit.X, Y: mcpHit.Y, Button: tea.MouseLeft}))
	m = settleApp(n, cmd).(harborModel)
	if m.activeExtCategory() != extCatMCP {
		t.Fatalf("mouse click did not switch to MCP: %q", m.activeExtCategory())
	}

	// `r` invalidates current cache and forces refresh.
	mcpBefore := countCall(f.Calls, "ext-mcp-inspect")
	n, cmd = m.Update(uiKey("r"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-mcp-inspect") != mcpBefore+1 {
		t.Fatalf("r did not force refresh MCP: %v", f.Calls)
	}

	// Switch Env via `e` (cycles through Codex Default -> Codex Work -> Antigravity -> Shared).
	n, cmd = m.Update(uiKey("1"))
	m = settleApp(n, cmd).(harborModel)
	seenEnvs := map[extensionEnvKind]bool{m.ext.scope.EnvKind: true}
	for i := 0; i < 4; i++ {
		n, cmd = m.Update(uiKey("e"))
		m = settleApp(n, cmd).(harborModel)
		seenEnvs[m.ext.scope.EnvKind] = true
	}
	if !seenEnvs[extEnvShared] || !seenEnvs[extEnvCodex] || !seenEnvs[extEnvAGY] {
		t.Fatalf("e did not cycle across Shared/Codex/AGY: %+v", seenEnvs)
	}

	// Toggle Project dir via `w` (single known dir toggles between repo and Global only).
	if m.ext.scope.ProjectDir == "" {
		t.Fatalf("expected project dir before toggle, got empty")
	}
	n, cmd = m.Update(uiKey("w"))
	m = settleApp(n, cmd).(harborModel)
	if m.ext.scope.ProjectDir != "" {
		t.Fatalf("w did not switch to Global only: %q", m.ext.scope.ProjectDir)
	}
	n, cmd = m.Update(uiKey("w"))
	m = settleApp(n, cmd).(harborModel)
	if m.ext.scope.ProjectDir != "/tmp/my-repo" {
		t.Fatalf("second w did not restore project dir: %q", m.ext.scope.ProjectDir)
	}

	// Sync profile to AGY switches scope cleanly without error.
	m.syncExtensionsScopeToProfile(bAGY)
	if m.ext.scope.EnvKind != extEnvAGY || m.ext.err != "" {
		t.Fatalf("syncExtensionsScopeToProfile(AGY) failed: scope=%+v err=%q", m.ext.scope, m.ext.err)
	}
}

func TestExtensionsV2StaleGenerationAndCrossScopeDropped(t *testing.T) {
	f, p1, b1, _, _, pAGY, _ := extTestFixture(t)
	f.ExtSkillsV2 = map[string]skillSnapshot{
		"codex:" + b1.ProfileID: {
			Skills: []skillEntry{{ID: "s-cur", Name: "current-skill", Enabled: true}},
		},
	}
	m := newHarborModel(f)
	m.width, m.height = 100, 30
	m.profiles = []profile{p1, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	cmd := m.beginExtensionsInspect()
	m = settleApp(m, cmd).(harborModel)

	curGen := m.ext.generation
	curKey := m.ext.scope.scopeKey()

	// Stale generation message must be ignored.
	n, _ := m.Update(appExtSkillsLoaded{
		generation: curGen - 1,
		scopeKey:   curKey,
		snapshot:   skillSnapshot{Skills: []skillEntry{{ID: "stale", Name: "stale-skill"}}},
	})
	m = n.(harborModel)
	if len(m.ext.skills.Skills) != 1 || m.ext.skills.Skills[0].Name != "current-skill" {
		t.Fatalf("stale generation overwrote snapshot: %+v", m.ext.skills)
	}

	// Cross-scope message must be ignored.
	n, _ = m.Update(appExtSkillsLoaded{
		generation: curGen,
		scopeKey:   "agy|-|-",
		snapshot:   skillSnapshot{Skills: []skillEntry{{ID: "other", Name: "cross-scope-skill"}}},
	})
	m = n.(harborModel)
	if len(m.ext.skills.Skills) != 1 || m.ext.skills.Skills[0].Name != "current-skill" {
		t.Fatalf("cross-scope message overwrote snapshot: %+v", m.ext.skills)
	}
}

func TestExtensionsV2InputFocusProtection(t *testing.T) {
	f, p1, b1, _, _, _, _ := extTestFixture(t)
	m := newHarborModel(f)
	m.width, m.height = 100, 30
	m.profiles = []profile{p1}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ensureExtensionsScope()

	// 1. Main search box protects hjkl and digits 1-5 from switching tabs or categories.
	n, _ := m.Update(uiKey("/"))
	m = n.(harborModel)
	if !m.ext.searching {
		t.Fatal("/ did not focus main search box")
	}
	for _, ch := range "hjkl12345" {
		n, _ = m.Update(uiKey(string(ch)))
		m = n.(harborModel)
	}
	if m.screen != "extensions" || m.activeExtCategory() != extCatSkills || m.ext.filter != "hjkl12345" {
		t.Fatalf("main search hijacked input: screen=%q cat=%q filter=%q", m.screen, m.activeExtCategory(), m.ext.filter)
	}

	// 2. Discover search owns hjkl and 1-5.
	m.screen = "extensions-discover"
	m.ext.discoverSearching = true
	m.input.SetValue("")
	m.input.Focus()
	for _, ch := range "hjkl12345" {
		n, _ = m.Update(uiKey(string(ch)))
		m = n.(harborModel)
	}
	if m.input.Value() != "hjkl12345" || m.screen != "extensions-discover" {
		t.Fatalf("Discover search lost chars: screen=%q value=%q", m.screen, m.input.Value())
	}

	// 3. Add Skill box owns hjkl and 1-5.
	m.screen = "extensions-add"
	m.ext.addKind = "skill"
	m.input.SetValue("")
	m.input.Focus()
	for _, ch := range "hjkl12345" {
		n, _ = m.Update(uiKey(string(ch)))
		m = n.(harborModel)
	}
	if m.input.Value() != "hjkl12345" || m.screen != "extensions-add" {
		t.Fatalf("Add input lost chars: screen=%q value=%q", m.screen, m.input.Value())
	}

	// 4. MCP Add box owns hjkl and 1-5.
	m.screen = "extensions-mcp-add"
	m.ext.mcpAddCursor = 0
	m.input.SetValue("")
	m.input.Focus()
	for _, ch := range "hjkl12345" {
		n, _ = m.Update(uiKey(string(ch)))
		m = n.(harborModel)
	}
	if m.ext.mcpAddName != "hjkl12345" || m.screen != "extensions-mcp-add" {
		t.Fatalf("MCP add lost chars: screen=%q name=%q", m.screen, m.ext.mcpAddName)
	}
}

func TestExtensionsV2SkillsBuiltInSyncShareToggleAndPureGoDiscover(t *testing.T) {
	f, p1, b1, _, _, _, _ := extTestFixture(t)
	f.ExtSkillsV2 = map[string]skillSnapshot{
		"codex:" + b1.ProfileID: {
			Skills: []skillEntry{
				{ID: "built-in:agent-harbor", Name: "agent-harbor", IsBuiltIn: true, BuiltInStatus: bundledSkillUpdateReady, BuiltInFiles: []string{"SKILL.md", "references/a.md"}, Enabled: true, Toggleable: true, Updatable: true, Removable: true},
				{ID: "/codex/solo", Name: "solo-skill", Scope: "codex", Dir: "/codex/solo", Path: "/codex/solo/SKILL.md", Enabled: true, Toggleable: true, Shareable: true, Removable: true},
			},
		},
	}
	f.ExtSkillSearchV2 = map[string][]skillCatalogItem{
		"*": {{ID: "owner/repo/react", Name: "React", Source: "owner/repo", Skill: "react", Installs: 99}},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1}
	m.activeProfile = &b1
	m.screen = "extensions"
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// Built-in sync via `u`.
	n, cmd := m.Update(uiKey("u"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-skill-sync:global") != 1 {
		t.Fatalf("u on built-in skill did not call SyncBundledSkill: %v", f.Calls)
	}

	// Select second skill -> Share via `s` and Toggle via `Space`.
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	n, cmd = m.Update(uiKey("s"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-skill-share:/codex/solo") != 1 {
		t.Fatalf("s did not call ShareSkillV2: %v", f.Calls)
	}
	n, cmd = m.Update(uiKey("space"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-skill-toggle:/codex/solo") != 1 {
		t.Fatalf("Space did not call ToggleSkillV2: %v", f.Calls)
	}

	// Discover Skills (`d`) -> search -> async pure-Go install (`a`) stays in Discover with zero ExecProcess!
	n, _ = m.Update(uiKey("d"))
	m = n.(harborModel)
	for _, ch := range "react" {
		n, _ = m.Update(uiKey(string(ch)))
		m = n.(harborModel)
	}
	n, cmd = m.Update(uiKey("enter"))
	m = settleApp(n, cmd).(harborModel)
	if len(m.ext.discoverResults) != 1 || m.ext.discoverResults[0].Name != "React" {
		t.Fatalf("Discover search failed: %+v", m.ext.discoverResults)
	}
	n, cmd = m.Update(uiKey("a"))
	m = settleApp(n, cmd).(harborModel)
	if m.screen != "extensions-discover" || !m.ext.discoverResults[0].Installed {
		t.Fatalf("pure-Go Discover install did not stay in Discover & mark installed: screen=%q results=%+v", m.screen, m.ext.discoverResults)
	}
	if countCall(f.Calls, "ext-skill-install:shared:owner/repo --skill react") != 1 || f.ExtLastSkillInstallTarget != skillInstallSharedGlobal || len(f.ExecCommands) != 0 {
		t.Fatalf("expected pure-Go InstallSkillV2 without ExecProcess: target=%q calls=%v exec=%v", f.ExtLastSkillInstallTarget, f.Calls, f.ExecCommands)
	}
}

func TestExtensionsV2HooksBridgesNotificationsDryRunAndWorkspaceTest(t *testing.T) {
	f, p1, b1, _, _, _, _ := extTestFixture(t)
	f.ExtHooksV2 = map[string]hooksSnapshot{
		"*": {
			Bridges: []hookBridgeItem{
				{ID: hookBridgeIDHerdrIdentityCodex, Name: "Herdr Identity Hook", Status: "not_installed", Summary: "Not installed", Fixable: true, FixLabel: "Install Codex hooks"},
				{ID: hookBridgeIDHerdrNotifications, Name: "Herdr Workspace Notifications", Status: "disabled", Summary: "Toast: off · Delay: 0s · Sound: off"},
			},
			ClientHooks: []clientHookItem{
				{ID: "ch-1", Name: "guard-rm", Client: agyClient, Event: "PreToolUse", Command: "/bin/true", Source: "agy", ConfigPath: "/tmp/hooks.json", Enabled: true, Toggleable: true},
			},
			WorkspaceHooks: []workspaceHookEntry{
				{ID: "ws-1", Name: "notify-webhook", Enabled: true, Events: []string{"idle", "blocked"}, MinDurationSeconds: 15, OnlyUnfocused: true, Command: "/bin/echo ok"},
			},
		},
	}
	f.ExtHookDryRunResults = map[string]clientHookDryRunResult{
		"ch-1": {HookName: "guard-rm", ExitCode: 0, DurationMs: 14, Stdout: `{"decision":"allow"}`, ValidJSON: true, ContractNote: "valid decision: allow"},
	}
	f.ExtWorkspaceHookRunResult = &workspaceHookRunResult{
		HookID: "ws-1", HookName: "notify-webhook", Event: "idle", ExitCode: 0, DurationMs: 9, Stdout: "webhook delivered",
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1}
	m.activeProfile = &b1
	m.screen = "extensions"
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
	n, cmd := m.Update(uiKey("2"))
	m = settleApp(n, cmd).(harborModel)

	// 1. Fix system bridge with `f`.
	n, cmd = m.Update(uiKey("f"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-hook-repair:"+hookBridgeIDHerdrIdentityCodex) != 1 {
		t.Fatalf("f did not call RepairHookBridgeV2: %v", f.Calls)
	}

	// 2. Move to Herdr Notifications -> Space cycles off -> herdr; Enter opens editor.
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	n, cmd = m.Update(uiKey("space"))
	m = settleApp(n, cmd).(harborModel)
	if f.ExtHerdrNotifDelivery != "herdr" {
		t.Fatalf("Space on Herdr Notifications did not cycle to herdr: %q", f.ExtHerdrNotifDelivery)
	}
	n, _ = m.Update(uiKey("enter"))
	m = n.(harborModel)
	if m.screen != "extensions-herdr-notif" {
		t.Fatalf("Enter on Herdr Notifications did not open editor: %q", m.screen)
	}
	n, _ = m.Update(uiKey("esc"))
	m = n.(harborModel)

	// 3. Move to Client Hook -> Dry-run with `t` shows contract & output in right preview.
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	n, cmd = m.Update(uiKey("t"))
	m = settleApp(n, cmd).(harborModel)
	view := cleanUI(m.View().Content)
	if !strings.Contains(view, "Dry-Run Result") || !strings.Contains(view, "valid decision: allow") {
		t.Fatalf("client hook dry-run preview missing:\n%s", view)
	}

	// 4. Move to Workspace Hook -> Test with `t` shows stdout in right preview.
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	n, cmd = m.Update(uiKey("t"))
	m = settleApp(n, cmd).(harborModel)
	view = cleanUI(m.View().Content)
	if !strings.Contains(view, "Test Trigger Output") || !strings.Contains(view, "webhook delivered") {
		t.Fatalf("workspace hook test preview missing:\n%s", view)
	}
}

func TestExtensionsV2MCPRedactedProbeAndCrossEnvCopy(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	f.ExtMCPV2 = map[string]mcpSnapshot{
		"*": {
			Servers: []mcpServerItem{
				{
					ID:           "mcp-gh",
					Name:         "github",
					Client:       "codex",
					Transport:    mcpTransportStdio,
					Command:      "npx",
					Args:         []string{"-y", "@modelcontextprotocol/server-github"},
					CommandFound: true,
					Enabled:      true,
					Toggleable:   true,
					EnvKeys: []mcpEnvKeyStatus{
						{Key: "GITHUB_TOKEN", Inline: true, IsSet: true, Masked: mcpSecretMask},
						{Key: "ORG_NAME", Inline: false, IsSet: false},
					},
				},
			},
		},
	}
	f.ExtMCPProbeResults = map[string]mcpProbeResult{
		"mcp-gh": {Connected: true, DurationMs: 88, Tools: []string{"create_issue", "list_prs"}, ToolCount: 2},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
	n, cmd := m.Update(uiKey("3"))
	m = settleApp(n, cmd).(harborModel)

	view := cleanUI(m.View().Content)
	if !strings.Contains(view, "GITHUB_TOKEN") || !strings.Contains(view, mcpSecretMask) || !strings.Contains(view, "ORG_NAME (env_vars: unset)") {
		t.Fatalf("MCP redacted env preview missing:\n%s", view)
	}
	if strings.Contains(view, "ghp_secret") {
		t.Fatalf("raw secret leaked into MCP view:\n%s", view)
	}

	// Probe via `t`.
	n, cmd = m.Update(uiKey("t"))
	m = settleApp(n, cmd).(harborModel)
	view = cleanUI(m.View().Content)
	if !strings.Contains(view, "Connected (88ms)") || !strings.Contains(view, "create_issue") {
		t.Fatalf("MCP probe result missing from preview:\n%s", view)
	}

	// Cross-env copy via `y` -> Enter preview -> `y` execute.
	n, _ = m.Update(uiKey("y"))
	m = n.(harborModel)
	if m.screen != "extensions-mcp-copy" || len(m.ext.mcpCopyTargets) == 0 {
		t.Fatalf("y did not open MCP copy target picker: screen=%q targets=%d", m.screen, len(m.ext.mcpCopyTargets))
	}
	n, cmd = m.Update(uiKey("enter"))
	m = settleApp(n, cmd).(harborModel)
	copyView := cleanUI(m.View().Content)
	if m.ext.mcpCopyPlan == nil || !strings.Contains(copyView, "Inline secrets stripped") {
		t.Fatalf("MCP copy plan preview missing secret stripping disclosure:\n%s", copyView)
	}
	n, cmd = m.Update(uiKey("y"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-mcp-copy-exec:github") != 1 || m.screen != "extensions" {
		t.Fatalf("MCP copy did not execute cleanly: screen=%q calls=%v", m.screen, f.Calls)
	}
}

func TestExtensionsV2PluginsBundleDiscoverPartialErrorMarketplacesAndSync(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	f.ExtPluginsV2 = map[string]pluginsSnapshot{
		"*": {
			Plugins: []pluginEntry{
				{
					ID: "reviewer@team", Name: "reviewer", Client: "codex", Marketplace: "team",
					Installed: true, Enabled: true, Toggleable: false,
					Bundle: &pluginBundleContents{
						Skills:     []string{"code-review"},
						Hooks:      []string{"PreToolUse"},
						MCPServers: []string{"lint-mcp"},
						Rules:      []string{"style.md"},
					},
				},
			},
		},
	}
	f.ExtPluginCatalog = map[string]pluginCatalogResult{
		"*": {
			State:        pluginCatalogPartial,
			Notice:       "Official remote catalog requires Codex sign-in; showing local/Git marketplaces.",
			Marketplaces: []pluginMarketplaceItem{{Name: "team", SourceType: "git", Source: "https://example.test/team.git"}},
			Available:    []pluginEntry{{ID: "helper@team", Name: "helper", Marketplace: "team", Description: "Team helper"}},
		},
	}
	f.ExtPluginMarketplaces = map[string][]pluginMarketplaceItem{
		"*": {
			{Name: "official", SourceType: "bundled", BuiltIn: true},
			{Name: "team", SourceType: "git", Source: "https://example.test/team.git", PluginCount: 2},
		},
	}
	f.ExtPluginSyncPlan = &pluginSyncPlan{
		SourceProfile:     b1,
		TargetProfile:     b1,
		SourceName:        "Work",
		TargetName:        "Default",
		MarketplacesToAdd: []pluginMarketplaceItem{{Name: "team", Source: "https://example.test/team.git"}},
		PluginsToInstall:  []pluginEntry{{ID: "helper@team", Name: "helper"}},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
	n, cmd := m.Update(uiKey("4"))
	m = settleApp(n, cmd).(harborModel)

	// 1. Bundle breakdown rendered in right preview.
	view := cleanUI(m.View().Content)
	for _, want := range []string{"Bundle Breakdown", "code-review", "PreToolUse", "lint-mcp", "style.md"} {
		if !strings.Contains(view, want) {
			t.Fatalf("plugin bundle breakdown missing %q:\n%s", want, view)
		}
	}

	// 2. Discover Partial (401 banner + still renders local/Git item) & async install.
	n, cmd = m.Update(uiKey("d"))
	m = settleApp(n, cmd).(harborModel)
	discView := cleanUI(m.View().Content)
	if !strings.Contains(discView, "requires Codex sign-in") || !strings.Contains(discView, "helper@team") {
		t.Fatalf("Discover partial state did not show banner + available plugin:\n%s", discView)
	}
	n, cmd = m.Update(uiKey("a"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-plugin-action:add:helper@team") != 1 || !m.ext.pluginCatalog.Available[0].Installed {
		t.Fatalf("Discover install did not run async or mark installed: calls=%v", f.Calls)
	}

	// 3. Discover Error state must show error + retry (never 0 empty!).
	f.ExtPluginCatalog["*"] = pluginCatalogResult{State: pluginCatalogError, Error: "codex plugin list crashed: exit 2"}
	n, cmd = m.Update(uiKey("r"))
	m = settleApp(n, cmd).(harborModel)
	errView := cleanUI(m.View().Content)
	if !strings.Contains(errView, "codex plugin list crashed") || !strings.Contains(errView, "Press r to retry") {
		t.Fatalf("Discover error rendered empty instead of error + retry:\n%s", errView)
	}
	n, _ = m.Update(uiKey("esc"))
	m = n.(harborModel)

	// 4. Marketplaces: bundled read-only, custom upgradeable.
	n, cmd = m.Update(uiKey("m"))
	m = settleApp(n, cmd).(harborModel)
	mktView := cleanUI(m.View().Content)
	if !strings.Contains(mktView, "Bundled (read-only)") || !strings.Contains(mktView, "team") {
		t.Fatalf("Marketplaces view missing items:\n%s", mktView)
	}
	n, _ = m.Update(uiKey("u")) // on bundled -> honest read-only notice
	m = n.(harborModel)
	if !strings.Contains(m.ext.notice, "read-only") {
		t.Fatalf("expected read-only notice on bundled marketplace upgrade, got %q", m.ext.notice)
	}
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	n, cmd = m.Update(uiKey("u")) // on custom git -> upgrade call
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-plugin-action:marketplace-upgrade:team") != 1 {
		t.Fatalf("custom marketplace upgrade missing: %v", f.Calls)
	}
	n, _ = m.Update(uiKey("esc"))
	m = n.(harborModel)

	// 5. Cross-Profile Sync flow (`y` -> Enter diff preview -> `y` execute -> outcomes).
	n, _ = m.Update(uiKey("y"))
	m = n.(harborModel)
	if m.screen != "extensions-plugin-sync" {
		t.Fatalf("y did not open plugin sync: %q", m.screen)
	}
	n, cmd = m.Update(uiKey("enter"))
	m = settleApp(n, cmd).(harborModel)
	planView := cleanUI(m.View().Content)
	if !strings.Contains(planView, "never copies login tokens") || !strings.Contains(planView, "helper@team") {
		t.Fatalf("plugin sync plan view missing disclosure or diff:\n%s", planView)
	}
	n, cmd = m.Update(uiKey("y"))
	m = settleApp(n, cmd).(harborModel)
	resView := cleanUI(m.View().Content)
	if countCall(f.Calls, "ext-plugin-sync-exec") != 1 || !strings.Contains(resView, "Sync complete") {
		t.Fatalf("plugin sync execution failed: calls=%v view:\n%s", f.Calls, resView)
	}
}

func TestExtensionsV2RenderSizesNoColorAndASCII(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	f.Sessions = []sessionView{{
		session: session{ID: "s1", Name: "Alpha", CLI: "codex", Profile: &b1, WorkingDirectory: "/Users/demo/dev/very-long-agent-harbor-workspace-name"},
	}}
	f.ExtSkillsV2 = map[string]skillSnapshot{
		"*": {
			Skills: []skillEntry{
				{ID: "built-in:agent-harbor", Name: "agent-harbor", Description: "Built-in Harbor CLI orchestration skill", IsBuiltIn: true, BuiltInStatus: bundledSkillUpdateReady, BuiltInFiles: []string{"SKILL.md", "references/a.md"}, Enabled: true, Toggleable: true, Updatable: true, Removable: true},
				{ID: "s2", Name: "tui-design", Description: "Terminal UI layout, keymaps & visual QA", Scope: "shared", Dir: "/home/test/.agents/skills/tui-design", Enabled: true, Toggleable: true, Removable: true},
			},
		},
	}
	f.ExtHooksV2 = map[string]hooksSnapshot{
		"*": {
			Bridges:        []hookBridgeItem{{ID: hookBridgeIDHerdrNotifications, Name: "Herdr Workspace Notifications", Status: "ready", Summary: "Toast: herdr · Delay: 3s · Sound: on"}},
			ClientHooks:    []clientHookItem{{ID: "h1", Name: "guard-rm", Event: "PreToolUse", Matcher: "Bash", Command: "guard.sh", Source: "codex", Enabled: true, Warning: "Script not found"}},
			WorkspaceHooks: []workspaceHookEntry{{ID: "w1", Name: "notify-slack", Enabled: true, Events: []string{"idle", "blocked"}, Command: "notify.sh"}},
		},
	}
	f.ExtMCPV2 = map[string]mcpSnapshot{
		"*": {
			Servers: []mcpServerItem{{ID: "m1", Name: "github", Transport: mcpTransportStdio, Command: "npx", Args: []string{"-y", "@org/mcp"}, CommandFound: true, Enabled: true, Toggleable: true, EnvKeys: []mcpEnvKeyStatus{{Key: "TOKEN", Inline: true, IsSet: true, Masked: mcpSecretMask}}}},
		},
	}
	f.ExtPluginsV2 = map[string]pluginsSnapshot{
		"*": {
			Plugins: []pluginEntry{{ID: "reviewer@team", Name: "reviewer", Marketplace: "team", Installed: true, Enabled: true, Bundle: &pluginBundleContents{Skills: []string{"review"}}}},
		},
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
			for _, sz := range sizes {
				for _, cat := range allExtensionCategories {
					m := newHarborModel(f)
					m.width, m.height = sz[0], sz[1]
					m.profiles = []profile{p1, p2, pAGY}
					m.sessions = f.Sessions
					m.activeProfile = &b1
					m.screen = "extensions"
					m.ext.category = cat
					m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
					out := m.View().Content
					lines := strings.Split(out, "\n")
					if len(lines) != sz[1] {
						t.Fatalf("mode=%s size=%v cat=%s: line count=%d != %d", mode.name, sz, cat, len(lines), sz[1])
					}
					for idx, line := range lines {
						if w := ansi.StringWidth(line); w > sz[0] {
							t.Fatalf("mode=%s size=%v cat=%s row %d width=%d > %d: %q", mode.name, sz, cat, idx, w, sz[0], ansi.Strip(line))
						}
						if mode.ascii {
							plain := ansi.Strip(line)
							for i := 0; i < len(plain); i++ {
								if plain[i] > 127 {
									t.Fatalf("mode=ascii size=%v cat=%s row %d non-ASCII 0x%x in %q", sz, cat, idx, plain[i], plain)
								}
							}
						}
					}
				}
			}
		})
	}
}

func TestSettingsProfilesReturnsToSettings(t *testing.T) {
	service := &fakeApplicationService{}
	m := newHarborModel(service)
	settings := m.openSettingsModel()
	m.settings = &settings
	m.settings.cursor = settingProfiles
	next, cmd := m.Update(uiKey("enter"))
	m = settleApp(next, cmd).(harborModel)
	if m.screen != "profile-list" || m.profileReturn != "settings" {
		t.Fatalf("Settings Profiles opened %q with return page %q", m.screen, m.profileReturn)
	}
	next, _ = m.Update(uiKey("esc"))
	if next.(harborModel).settings == nil {
		t.Fatal("Esc from Profiles did not return to Settings")
	}
}

func containsExecCommand(commands []string, want string) bool {
	for _, command := range commands {
		if command == want {
			return true
		}
	}
	return false
}

func countCall(calls []string, want string) int {
	count := 0
	for _, call := range calls {
		if call == want {
			count++
		}
	}
	return count
}

func TestSettingsTwoColumnOmpStyleUnsavedAndNarrowMode(t *testing.T) {
	old := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = old }()

	m := newSettingsModel()
	m.width, m.height = 100, 30
	m.profileSummary = "2 profiles · Work"
	p := m.layout()
	wideView := p.view()
	plainWide := cleanUI(wideView)
	// Wide mode shows left column divider, both sections, and bottom description.
	if !strings.Contains(plainWide, "│") || strings.Count(plainWide, "Workspace shortcuts") != 1 || strings.Count(plainWide, "Environment & Profiles") != 1 {
		t.Fatalf("wide settings must show each section once:\n%s", plainWide)
	}
	if !strings.Contains(plainWide, "Open the Agent Harbor popup") {
		t.Fatalf("missing bottom gray option description:\n%s", plainWide)
	}

	// Clicking left-column section "section:environment" jumps cursor to Profiles and focuses that section.
	clicked := false
	for _, hit := range p.Hits {
		if hit.ID == "section:environment" {
			next, _ := m.Update(tea.MouseClickMsg(tea.Mouse{X: hit.X, Y: hit.Y, Button: tea.MouseLeft}))
			m = next.(settingsModel)
			clicked = true
			break
		}
	}
	if !clicked || m.cursor != settingProfiles || m.activeSectionID() != "environment" {
		t.Fatalf("clicking left section did not jump to Environment & Profiles: clicked=%v cursor=%d sec=%q", clicked, m.cursor, m.activeSectionID())
	}
	if !strings.Contains(cleanUI(m.View().Content), "Manage isolated Profiles") {
		t.Fatalf("bottom description did not update for Profiles option:\n%s", cleanUI(m.View().Content))
	}

	// Narrow width hides the left sidebar column and vertical divider.
	m.width, m.height = 60, 24
	narrowView := m.View().Content
	for _, hit := range m.layout().Hits {
		if strings.HasPrefix(hit.ID, "section:") {
			t.Fatalf("narrow settings should hide left section column, found hit %+v", hit)
		}
	}
	for _, line := range strings.Split(narrowView, "\n") {
		if ansi.StringWidth(line) > m.width {
			t.Fatalf("narrow settings overflowed width %d: %q", m.width, line)
		}
	}

	// Modified-but-unsaved item renders in yellow (#DAB77E -> 218;183;126).
	m.width, m.height = 100, 30
	m.cursor = shortcutHarbor
	m.values.Harbor = "ctrl+g"
	rawDirty := m.View().Content
	foundYellow := false
	for _, line := range strings.Split(rawDirty, "\n") {
		if strings.Contains(cleanUI(line), "Harbor") && strings.Contains(cleanUI(line), "ctrl+g") {
			if strings.Contains(line, "218;183;126") {
				foundYellow = true
			}
		}
	}
	if !foundYellow {
		t.Fatalf("modified unsaved option did not render in yellow:\n%s", cleanUI(rawDirty))
	}

	// Attempting to leave with Esc shows red (#E3A09B -> 227;160;155) Unsaved changes warning above gray description; second Esc leaves.
	n, _ := m.Update(uiKey("esc"))
	m = n.(settingsModel)
	if m.closed || !m.unsavedWarn {
		t.Fatalf("first Esc with unsaved changes should warn instead of closing: closed=%v warn=%v", m.closed, m.unsavedWarn)
	}
	rawWarn := m.View().Content
	lines := strings.Split(rawWarn, "\n")
	redIdx, descIdx := -1, -1
	for i, line := range lines {
		plain := cleanUI(line)
		if strings.Contains(plain, "Unsaved changes") && strings.Contains(line, "227;160;155") {
			redIdx = i
		}
		if strings.Contains(plain, "Open the Agent Harbor popup") {
			descIdx = i
		}
	}
	if redIdx < 0 || descIdx < 0 || redIdx >= descIdx {
		t.Fatalf("expected red Unsaved changes line (%d) above gray description (%d):\n%s", redIdx, descIdx, cleanUI(rawWarn))
	}
	n, _ = m.Update(uiKey("esc"))
	m = n.(settingsModel)
	if !m.closed {
		t.Fatal("second Esc should discard draft and close Settings")
	}
}

func TestExtensionsV2MarketplacesScopeClearAndConfirmGuard(t *testing.T) {
	f, p1, b1, p2, b2, pAGY, _ := extTestFixture(t)
	scope1 := normalizeExtensionScope(extensionScope{EnvKind: extEnvCodex, Binding: &b1})
	scope2 := normalizeExtensionScope(extensionScope{EnvKind: extEnvCodex, Binding: &b2})

	f.ExtPluginMarketplaces = map[string][]pluginMarketplaceItem{
		scope1.scopeKey(): {
			{Name: "team-a", SourceType: "git", Source: "https://example.test/team-a.git"},
		},
		scope2.scopeKey(): {
			{Name: "team-b", SourceType: "git", Source: "https://example.test/team-b.git"},
		},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatPlugins
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// Load Marketplaces for Profile 1.
	n, cmd := m.Update(uiKey("m"))
	m = settleApp(n, cmd).(harborModel)
	if len(m.ext.marketplaces) != 1 || m.ext.marketplacesScopeKey != scope1.scopeKey() {
		t.Fatalf("expected Profile 1 marketplace with matching scopeKey, got len=%d key=%q", len(m.ext.marketplaces), m.ext.marketplacesScopeKey)
	}

	// Open remove confirmation on Profile 1's marketplace; pendingMarketplaceScope must bind to scope1.
	n, _ = m.Update(uiKey("x"))
	m = n.(harborModel)
	if m.screen != "extensions-remove-confirm" || m.ext.removeMarketplace == nil || !m.ext.pendingMarketplaceScope.Equal(scope1) {
		t.Fatalf("expected remove confirm bound to scope1, got screen=%q target=%v scope=%+v", m.screen, m.ext.removeMarketplace, m.ext.pendingMarketplaceScope)
	}

	// Switching Env/Profile must immediately clear marketplaces AND pending confirmation target.
	_ = m.switchExtensionScope(scope2)
	if len(m.ext.marketplaces) != 0 || m.ext.marketplacesScopeKey != "" || m.ext.removeMarketplace != nil || m.ext.pendingMarketplaceScope.EnvKind != "" {
		t.Fatalf("switchExtensionScope left stale marketplaces/confirm state: mkts=%v key=%q remove=%v pending=%+v",
			m.ext.marketplaces, m.ext.marketplacesScopeKey, m.ext.removeMarketplace, m.ext.pendingMarketplaceScope)
	}

	// Confirming after scope changed must NEVER execute marketplace-remove even if target were still populated.
	m = settleApp(m, m.switchExtensionScope(scope1)).(harborModel)
	m.screen = "extensions"
	n, cmd = m.Update(uiKey("m"))
	m = settleApp(n, cmd).(harborModel)
	n, _ = m.Update(uiKey("x"))
	m = n.(harborModel)
	m.ext.scope = scope2 // simulate visible scope changing before user hits y
	n, cmd = m.Update(uiKey("y"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-plugin-action:marketplace-remove:team-a") != 0 {
		t.Fatalf("marketplace-remove executed after visible scope changed: calls=%v", f.Calls)
	}
	if m.screen != "extensions-marketplaces" || !strings.Contains(m.ext.notice, "cancelled") {
		t.Fatalf("expected cancellation notice on scope change, got screen=%q notice=%q", m.screen, m.ext.notice)
	}

	// Refreshing Marketplaces immediately clears previous rows before async load settles.
	m = settleApp(m, m.switchExtensionScope(scope1)).(harborModel)
	m.screen = "extensions"
	n, cmd = m.Update(uiKey("m"))
	m = settleApp(n, cmd).(harborModel)
	n, refreshCmd := m.Update(uiKey("r"))
	m = n.(harborModel)
	if refreshCmd == nil {
		t.Fatal("expected async refresh command")
	}
	if len(m.ext.marketplaces) != 0 || m.ext.marketplacesScopeKey != "" {
		t.Fatalf("refresh did not immediately clear stale marketplace rows: mkts=%v key=%q", m.ext.marketplaces, m.ext.marketplacesScopeKey)
	}
	// Attempting upgrade/remove while loading must be a no-op.
	n, uCmd := m.Update(uiKey("u"))
	m = n.(harborModel)
	if uCmd != nil || countCall(f.Calls, "ext-plugin-action:marketplace-upgrade:team-a") != 0 {
		t.Fatalf("upgrade ran on cleared/loading marketplaces: calls=%v", f.Calls)
	}
	_ = settleApp(m, refreshCmd)
}

func TestExtensionsV2PluginDiscoverRetainsCatalogOnRefreshError(t *testing.T) {
	f, p1, b1, p2, b2, pAGY, _ := extTestFixture(t)
	scope1 := normalizeExtensionScope(extensionScope{EnvKind: extEnvCodex, Binding: &b1})
	scope2 := normalizeExtensionScope(extensionScope{EnvKind: extEnvCodex, Binding: &b2})

	f.ExtPluginCatalog = map[string]pluginCatalogResult{
		scope1.scopeKey(): {
			State:        pluginCatalogLoaded,
			Marketplaces: []pluginMarketplaceItem{{Name: "team", SourceType: "git", Source: "https://example.test/team.git"}},
			Available:    []pluginEntry{{ID: "helper@team", Name: "helper", Marketplace: "team", Description: "Team helper"}},
		},
		scope2.scopeKey(): {
			State: pluginCatalogError,
			Error: "profile 2 catalog unavailable",
		},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatPlugins
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// Initial load populates valid catalog for scope1.
	n, cmd := m.Update(uiKey("d"))
	m = settleApp(n, cmd).(harborModel)
	if m.ext.pluginCatalog == nil || len(m.ext.pluginCatalog.Available) != 1 || m.ext.pluginCatalogScopeKey != scope1.scopeKey() {
		t.Fatalf("initial catalog load failed: cat=%+v key=%q", m.ext.pluginCatalog, m.ext.pluginCatalogScopeKey)
	}

	// Refresh returns pluginCatalogError for the SAME scope -> must retain helper@team AND show error/retry banner.
	f.ExtPluginCatalog[scope1.scopeKey()] = pluginCatalogResult{
		State: pluginCatalogError,
		Error: "remote marketplace timed out",
	}
	n, cmd = m.Update(uiKey("r"))
	m = settleApp(n, cmd).(harborModel)
	if m.ext.pluginCatalog == nil || m.ext.pluginCatalog.State != pluginCatalogError || len(m.ext.pluginCatalog.Available) != 1 {
		t.Fatalf("failed refresh wiped valid catalog for same scope: %+v", m.ext.pluginCatalog)
	}
	view := cleanUI(m.View().Content)
	if !strings.Contains(view, "remote marketplace timed out") || !strings.Contains(view, "Press r to retry") || !strings.Contains(view, "helper@team") {
		t.Fatalf("Discover view missing error/retry banner or retained item:\n%s", view)
	}

	// Also verify raw msg.err != nil retains the valid catalog for the same scope.
	m.ext.pluginCatalogGen++
	n, _ = m.Update(appExtPluginCatalogLoaded{
		generation: m.ext.pluginCatalogGen,
		scopeKey:   scope1.scopeKey(),
		err:        errors.New("transport reset"),
	})
	m = n.(harborModel)
	if m.ext.pluginCatalog == nil || len(m.ext.pluginCatalog.Available) != 1 || !strings.Contains(cleanUI(m.View().Content), "transport reset") {
		t.Fatalf("msg.err refresh wiped catalog or dropped error: %+v", m.ext.pluginCatalog)
	}

	// Switching to a different scope MUST clear previous scope's catalog (never leak scope1 rows into scope2).
	m = settleApp(m, m.switchExtensionScope(scope2)).(harborModel)
	m.screen = "extensions-plugin-discover"
	m = settleApp(m, m.beginPluginCatalogLoad()).(harborModel)
	if m.ext.pluginCatalog == nil || len(m.ext.pluginCatalog.Available) != 0 {
		t.Fatalf("scope2 error leaked scope1 catalog rows: %+v", m.ext.pluginCatalog)
	}
}

func TestExtensionsV2EditorSafetyHerdrNotifAndReadOnlyPluginRows(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	f.ExtHooksV2 = map[string]hooksSnapshot{
		"*": {
			Bridges: []hookBridgeItem{
				{ID: hookBridgeIDHerdrNotifications, Name: "Herdr Workspace Notifications", Status: "ready", Summary: "Toast: herdr · Delay: 3s · Sound: on", ConfigPath: "/tmp/shortcuts.json"},
			},
			ClientHooks: []clientHookItem{
				{ID: "ph1", Name: "plugin-guard", Client: "codex", Event: "PreToolUse", Command: "guard.sh", Source: "plugin:sec", ConfigPath: "/tmp/plugin-hooks.json", Enabled: true, ReadOnly: true},
			},
		},
	}
	f.ExtMCPV2 = map[string]mcpSnapshot{
		"*": {
			Servers: []mcpServerItem{
				{ID: "pm1", Name: "plugin-mcp", Client: "codex", Transport: mcpTransportStdio, Command: "node", Source: "plugin:sec", ConfigPath: "/tmp/plugin-mcp.json", Enabled: true, ReadOnly: true},
			},
		},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatHooks
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// 1. Pressing E on Herdr Workspace Notifications MUST route to in-app editor (never raw $EDITOR).
	for _, a := range m.extensionsActions() {
		if a.ID == "ext:editor" {
			t.Fatal("Herdr Notifications row should not show $EDITOR in footer")
		}
	}
	n, cmd := m.Update(uiKey("E"))
	m = n.(harborModel)
	if m.screen != "extensions-herdr-notif" || cmd != nil {
		t.Fatalf("E on Herdr Notifications should open in-app editor with no exec cmd: screen=%q cmd=%v", m.screen, cmd != nil)
	}
	n, _ = m.Update(uiKey("esc"))
	m = n.(harborModel)

	// 2. Pressing E on read-only plugin-contributed Hook MUST be denied with notice.
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	for _, a := range m.extensionsActions() {
		if a.ID == "ext:editor" {
			t.Fatal("read-only plugin hook row should not show $EDITOR in footer")
		}
	}
	n, cmd = m.Update(uiKey("E"))
	m = n.(harborModel)
	if cmd != nil || !m.ext.noticeWarn || !strings.Contains(m.ext.notice, "read-only") || !strings.Contains(m.ext.notice, "4 Plugins") {
		t.Fatalf("E on read-only plugin hook was not denied cleanly: cmd=%v warn=%v notice=%q", cmd != nil, m.ext.noticeWarn, m.ext.notice)
	}

	// 3. Pressing E on read-only plugin-contributed MCP row MUST be denied with notice.
	n, cmd = m.Update(uiKey("3"))
	m = settleApp(n, cmd).(harborModel)
	for _, a := range m.extensionsActions() {
		if a.ID == "ext:editor" {
			t.Fatal("read-only plugin MCP row should not show $EDITOR in footer")
		}
	}
	n, cmd = m.Update(uiKey("E"))
	m = n.(harborModel)
	if cmd != nil || !m.ext.noticeWarn || !strings.Contains(m.ext.notice, "read-only") || !strings.Contains(m.ext.notice, "4 Plugins") {
		t.Fatalf("E on read-only plugin MCP was not denied cleanly: cmd=%v warn=%v notice=%q", cmd != nil, m.ext.noticeWarn, m.ext.notice)
	}
}

func TestExtensionsV2AGYMarketplacesActionsAndService(t *testing.T) {
	// Part 1: TUI actions on AGY Marketplaces page.
	f, p1, b1, p2, _, pAGY, bAGY := extTestFixture(t)
	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatPlugins
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
	m = settleApp(m, m.switchExtensionScope(extensionScope{EnvKind: extEnvAGY, Binding: &bAGY})).(harborModel)

	n, cmd := m.Update(uiKey("m"))
	m = settleApp(n, cmd).(harborModel)
	actions := m.extensionsActions()
	hasID := func(id string) bool {
		for _, a := range actions {
			if a.ID == id {
				return true
			}
		}
		return false
	}
	if !hasID("ext:mkt-validate") || !hasID("ext:mkt-link") || !hasID("ext:mkt-refresh") || !hasID("ext:back") {
		t.Fatalf("AGY marketplaces missing expected actions: %+v", actions)
	}
	if hasID("ext:mkt-add") || hasID("ext:mkt-upgrade") || hasID("ext:mkt-remove") {
		t.Fatalf("AGY marketplaces should not expose Codex-only actions: %+v", actions)
	}
	view := cleanUI(m.View().Content)
	if strings.Contains(view, "Add source") || strings.Contains(view, "Press a to add") {
		t.Fatalf("AGY marketplaces view still shows Codex-only Add guidance:\n%s", view)
	}

	// Pressing Codex-only keys must be ignored on AGY.
	for _, k := range []string{"a", "u", "x"} {
		n, _ = m.Update(uiKey(k))
		m = n.(harborModel)
		if m.screen != "extensions-marketplaces" {
			t.Fatalf("key %q unexpectedly left AGY marketplaces screen: %q", k, m.screen)
		}
	}

	// `v` -> Validate submits `validate`.
	n, _ = m.Update(uiKey("v"))
	m = n.(harborModel)
	if m.screen != "extensions-add" || m.ext.addKind != "agy-validate" {
		t.Fatalf("v did not open AGY validate prompt: screen=%q kind=%q", m.screen, m.ext.addKind)
	}
	m.input.SetValue("/tmp/my-plugin")
	n, cmd = m.Update(uiKey("enter"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-plugin-action:validate:/tmp/my-plugin") != 1 {
		t.Fatalf("expected AGY validate call, got calls=%v", f.Calls)
	}

	// `L` -> Link requires two args (`<mp> <target>`) and submits `link`.
	n, _ = m.Update(uiKey("L"))
	m = n.(harborModel)
	if m.screen != "extensions-add" || m.ext.addKind != "agy-link" {
		t.Fatalf("L did not open AGY link prompt: screen=%q kind=%q", m.screen, m.ext.addKind)
	}
	m.input.SetValue("only-mp")
	n, cmd = m.Update(uiKey("enter"))
	m = n.(harborModel)
	if cmd != nil || m.screen != "extensions-add" {
		t.Fatalf("single-arg link should stay on input prompt, got screen=%q cmd=%v", m.screen, cmd != nil)
	}
	m.input.SetValue("team /tmp/my-plugin")
	n, cmd = m.Update(uiKey("enter"))
	m = settleApp(n, cmd).(harborModel)
	if countCall(f.Calls, "ext-plugin-action:link:team /tmp/my-plugin") != 1 {
		t.Fatalf("expected AGY link call, got calls=%v", f.Calls)
	}

	// Part 2: harborService.RunPluginActionV2 invokes `agy plugin validate <target> --json` and `agy plugin link <mp> <target>`.
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	argvLog := filepath.Join(tmp, "argv.json")
	srcPath := filepath.Join(tmp, "fake_agy.go")
	fakeAGYSrc := `package main
import (
	"encoding/json"
	"fmt"
	"os"
)
func main() {
	data, _ := json.Marshal(os.Args[1:])
	_ = os.WriteFile(os.Getenv("FAKE_AGY_ARGV_LOG"), data, 0600)
	fmt.Println("{\"ok\":true}")
}
`
	if err := os.WriteFile(srcPath, []byte(fakeAGYSrc), 0600); err != nil {
		t.Fatal(err)
	}
	agyBin := filepath.Join(binDir, "agy")
	if out, err := exec.Command("go", "build", "-o", agyBin, srcPath).CombinedOutput(); err != nil {
		t.Fatalf("build fake native agy binary: %v\n%s", err, out)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", tmp)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", filepath.Join(tmp, ".gemini", "config"))
	t.Setenv("FAKE_AGY_ARGV_LOG", argvLog)

	svc := harborService{}
	agyScope := extensionScope{EnvKind: extEnvAGY}

	if _, err := svc.RunPluginActionV2(context.Background(), agyScope, "validate", "/tmp/my-plugin"); err != nil {
		t.Fatalf("RunPluginActionV2 validate failed: %v", err)
	}
	raw, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	var gotArgs []string
	if err := json.Unmarshal(raw, &gotArgs); err != nil {
		t.Fatal(err)
	}
	wantValidate := []string{"plugin", "validate", "/tmp/my-plugin", "--json"}
	if strings.Join(gotArgs, "|") != strings.Join(wantValidate, "|") {
		t.Fatalf("validate argv mismatch: got %v, want %v", gotArgs, wantValidate)
	}

	if _, err := svc.RunPluginActionV2(context.Background(), agyScope, "link", "team /tmp/my-plugin"); err != nil {
		t.Fatalf("RunPluginActionV2 link failed: %v", err)
	}
	raw, err = os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	gotArgs = nil
	if err := json.Unmarshal(raw, &gotArgs); err != nil {
		t.Fatal(err)
	}
	wantLink := []string{"plugin", "link", "team", "/tmp/my-plugin"}
	if strings.Join(gotArgs, "|") != strings.Join(wantLink, "|") {
		t.Fatalf("link argv mismatch: got %v, want %v", gotArgs, wantLink)
	}

	if _, err := svc.RunPluginActionV2(context.Background(), agyScope, "link", "missing-target"); err == nil {
		t.Fatal("expected error for AGY link with single argument")
	}
}

func TestExtensionsV2CodexEnvAGYOnlySkillBadge(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	f.ExtSkillsV2 = map[string]skillSnapshot{
		"*": {
			Skills: []skillEntry{
				{
					ID: "agy:only", Name: "agy-only-skill", Description: "Only installed in AGY",
					Scope: "agy-global", Enabled: false, Toggleable: false, Shareable: true,
					Visibility: skillVisibility{CodexVisible: false, AGYVisible: true, Summary: "AGY"},
				},
				{
					ID: "shared:off", Name: "codex-disabled-skill", Description: "Disabled in Codex",
					Scope: "shared", Enabled: false, Toggleable: true,
					Visibility: skillVisibility{CodexVisible: true, CodexEnabled: false, AGYVisible: true, Summary: "Codex (Disabled) · AGY"},
				},
			},
		},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatSkills
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// Default view shows codex-disabled-skill under My Skills and collapses AGY-only under Other Client Only.
	initialView := ansi.Strip(m.View().Content)
	if !strings.Contains(initialView, "codex-disabled-skill") || !strings.Contains(initialView, "▸ AGY only") {
		t.Fatalf("expected codex-disabled-skill and collapsed AGY only fold row:\n%s", initialView)
	}
	if strings.Contains(initialView, "agy-only-skill") {
		t.Fatalf("agy-only-skill should be folded by default until expanded:\n%s", initialView)
	}

	// Move to the AGY only fold row, expand it, and select agy-only-skill.
	n, _ := m.Update(uiKey("j"))
	m = n.(harborModel)
	n, _ = m.Update(uiKey("enter"))
	m = n.(harborModel)
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)

	rawView := ansi.Strip(m.View().Content)
	foundAGY := false
	foundCodexDisabled := false
	for _, line := range strings.Split(rawView, "\n") {
		if strings.Contains(line, "agy-only-skill") {
			foundAGY = true
			if !strings.Contains(line, "AGY only") {
				t.Fatalf("expected AGY only badge on agy-only-skill line, got: %q", line)
			}
			if strings.Contains(line, "Disabled") {
				t.Fatalf("agy-only-skill must not render Disabled under Codex env: %q", line)
			}
		}
		if strings.Contains(line, "codex-disabled-skill") {
			foundCodexDisabled = true
			if !strings.Contains(line, "Disabled") {
				t.Fatalf("expected Disabled badge on codex-disabled-skill line, got: %q", line)
			}
		}
	}
	if !foundAGY || !foundCodexDisabled {
		t.Fatalf("missing expected rows after expanding AGY only (agy=%v codex=%v):\n%s", foundAGY, foundCodexDisabled, rawView)
	}
	if strings.Contains(rawView, "Disabled in this Profile") {
		t.Fatalf("selected AGY-only skill preview should show AGY only, not Disabled in this Profile:\n%s", rawView)
	}
}

func TestExtensionsV2MarketplacesFooterNoDuplicateHints(t *testing.T) {
	t.Setenv("AGENT_HARBOR_ASCII", "")
	t.Setenv("TERM", "xterm-256color")
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	f.ExtPluginMarketplaces = map[string][]pluginMarketplaceItem{
		"*": {
			{Name: "team", SourceType: "git", Source: "https://example.test/team.git", PluginCount: 2},
		},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatPlugins
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	n, cmd := m.Update(uiKey("m"))
	m = settleApp(n, cmd).(harborModel)

	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	footer := strings.Join(lines[max(0, len(lines)-2):], "\n")
	for _, want := range []string{"a Add source", "u Upgrade", "x Remove", "r Refresh", "↑↓/jk select"} {
		if !strings.Contains(footer, want) {
			t.Fatalf("marketplaces footer missing %q:\n%s", want, footer)
		}
	}
	for _, dup := range []string{"a add", "u upgrade", "x remove"} {
		if strings.Contains(footer, dup) {
			t.Fatalf("marketplaces footer contains duplicate hint %q:\n%s", dup, footer)
		}
	}
}

func makeFoldedSkillsFixture() []skillEntry {
	skills := []skillEntry{
		{
			ID: "built-in:agent-harbor", Name: "agent-harbor", Description: "Built-in Harbor CLI orchestration skill",
			IsBuiltIn: true, BuiltInStatus: bundledSkillUpToDate, BuiltInFiles: []string{"SKILL.md", "references/a.md"},
			Scope: "built-in", Source: "built-in", Enabled: true, Toggleable: true, Removable: true,
			Visibility: skillVisibility{CodexVisible: true, CodexEnabled: true, AGYVisible: true, Summary: "Codex (Enabled) · AGY"},
		},
		{
			ID: "/shared/tui-design", Name: "tui-design", Description: "Terminal UI layout and visual QA",
			Scope: "shared", Source: "shared (~/.agents/skills)", Dir: "/shared/tui-design", Path: "/shared/tui-design/SKILL.md",
			Enabled: true, Toggleable: true, Removable: true,
			Visibility: skillVisibility{CodexVisible: true, CodexEnabled: true, AGYVisible: true, Summary: "Codex (Enabled) · AGY"},
		},
	}
	for i := 1; i <= 25; i++ {
		skills = append(skills, skillEntry{
			ID:   fmt.Sprintf("/codex/plugins/cache/mp/mattpocock-skills/1.0/skills/mp-skill-%02d/SKILL.md", i),
			Name: fmt.Sprintf("mp-skill-%02d", i), Description: fmt.Sprintf("Matt Pocock skill %02d", i),
			Scope: "codex-plugin", Source: "plugin (mattpocock-skills)",
			Path:    fmt.Sprintf("/codex/plugins/cache/mp/mattpocock-skills/1.0/skills/mp-skill-%02d/SKILL.md", i),
			Enabled: i%5 != 0, Toggleable: true,
			Visibility: skillVisibility{CodexVisible: true, CodexEnabled: i%5 != 0, Summary: "Codex"},
		})
	}
	for i := 1; i <= 20; i++ {
		skills = append(skills, skillEntry{
			ID:   fmt.Sprintf("/codex/plugins/cache/oai/openai-templates/1.0/skills/oai-tpl-%02d/SKILL.md", i),
			Name: fmt.Sprintf("oai-tpl-%02d", i), Description: fmt.Sprintf("OpenAI template skill %02d", i),
			Scope: "codex-plugin", Source: "plugin (openai-templates)",
			Path:    fmt.Sprintf("/codex/plugins/cache/oai/openai-templates/1.0/skills/oai-tpl-%02d/SKILL.md", i),
			Enabled: true, Toggleable: true,
			Visibility: skillVisibility{CodexVisible: true, CodexEnabled: true, Summary: "Codex (Enabled)"},
		})
	}
	for i := 1; i <= 3; i++ {
		skills = append(skills, skillEntry{
			ID:   fmt.Sprintf("/codex/skills/.system/sys-%02d/SKILL.md", i),
			Name: fmt.Sprintf("sys-helper-%02d", i), Description: "Codex built-in system skill",
			Scope: "codex-system", Source: "codex (system)",
			Path:    fmt.Sprintf("/codex/skills/.system/sys-%02d/SKILL.md", i),
			Enabled: true, Toggleable: true,
			Visibility: skillVisibility{CodexVisible: true, CodexEnabled: true, Summary: "Codex (Enabled)"},
		})
	}
	for i := 1; i <= 2; i++ {
		skills = append(skills, skillEntry{
			ID:   fmt.Sprintf("/agy/skills/agy-only-%02d/SKILL.md", i),
			Name: fmt.Sprintf("agy-only-%02d", i), Description: "Antigravity only skill",
			Scope: "agy-global", Source: "agy (~/.gemini/config/skills)",
			Path:    fmt.Sprintf("/agy/skills/agy-only-%02d/SKILL.md", i),
			Enabled: false, Toggleable: false, Shareable: true,
			Visibility: skillVisibility{CodexVisible: false, AGYVisible: true, Summary: "AGY"},
		})
	}
	return skills
}

func TestExtensionsV2SkillsGroupingDefaultFoldingExpandCollapseAndSearch(t *testing.T) {
	f, p1, b1, p2, _, pAGY, bAGY := extTestFixture(t)
	f.ExtSkillsV2 = map[string]skillSnapshot{
		"codex:" + b1.ProfileID: {Skills: makeFoldedSkillsFixture()},
		"agy": {
			Skills: []skillEntry{
				{
					ID: "/agy/my-agy", Name: "my-agy-skill", Description: "AGY user skill",
					Scope: "agy-global", Source: "agy (~/.gemini/config/skills)", Enabled: true,
					Visibility: skillVisibility{AGYVisible: true, Summary: "AGY"},
				},
				{
					ID: "/codex/codex-only", Name: "codex-only-skill", Description: "Codex profile skill",
					Scope: "codex-profile", Source: "profile ($CODEX_HOME/skills)", Enabled: false, Shareable: true,
					Visibility: skillVisibility{CodexVisible: true, CodexEnabled: true, AGYVisible: false, Summary: "Codex"},
				},
			},
		},
	}

	m := newHarborModel(f)
	m.width, m.height = 130, 36
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatSkills
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// 1. Default view: Built-in + My Skills expanded; 45 plugin skills + 3 system + 2 AGY-only collapsed into 4 compact 1-line fold rows.
	// Flat selectable count = 1 (agent-harbor) + 1 (tui-design) + 2 (plugin folds) + 1 (codex-system fold) + 1 (AGY only fold) = 6.
	_, flatCount, _ := m.extBuildEntries()
	if flatCount != 6 {
		t.Fatalf("expected 6 compact selectable rows by default, got %d", flatCount)
	}
	view := ansi.Strip(m.View().Content)
	for _, want := range []string{"Built-in", "agent-harbor", "My Skills", "tui-design", "Plugin Skills", "▸ mattpocock-skills", "25 skills", "▸ openai-templates", "20 skills", "Codex System", "▸ Codex built-in system", "3 skills", "Other Client Only", "▸ AGY only", "2 skills"} {
		if !strings.Contains(view, want) {
			t.Fatalf("default folded Skills view missing %q:\n%s", want, view)
		}
	}
	for _, hidden := range []string{"mp-skill-01", "oai-tpl-01", "sys-helper-01", "agy-only-01"} {
		if strings.Contains(view, hidden) {
			t.Fatalf("collapsed skill %q should not be visible by default:\n%s", hidden, view)
		}
	}

	// 2. Select mattpocock-skills fold row (cursor 2) -> right preview shows summary & prompt.
	n, _ := m.Update(uiKey("j"))
	m = n.(harborModel)
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	foldPreview := ansi.Strip(m.View().Content)
	for _, want := range []string{"mattpocock-skills", "25 total", "20 enabled · 5 disabled", "mp-skill-01", "Press ↵ to expand/collapse"} {
		if !strings.Contains(foldPreview, want) {
			t.Fatalf("fold row preview missing %q:\n%s", want, foldPreview)
		}
	}

	// 3. Press Enter to expand mattpocock-skills in place; Space collapses; Enter expands again.
	n, _ = m.Update(uiKey("enter"))
	m = n.(harborModel)
	if !m.ext.expandedSkillGroups["plugin:mattpocock-skills"] || m.screen != "extensions" {
		t.Fatalf("Enter on fold row did not expand in place: screen=%q expanded=%+v", m.screen, m.ext.expandedSkillGroups)
	}
	expandedView := ansi.Strip(m.View().Content)
	if !strings.Contains(expandedView, "▾ mattpocock-skills") || !strings.Contains(expandedView, "mp-skill-01") {
		t.Fatalf("expanded plugin group missing glyph or child skill:\n%s", expandedView)
	}
	// Clicking already-focused fold row toggles collapse in place.
	p, _ := m.extensionsPage()
	var foldHit uiRect
	for _, h := range p.Hits {
		if h.ID == "ext-fold:plugin:mattpocock-skills" {
			foldHit = h
			break
		}
	}
	if foldHit.ID == "" {
		t.Fatalf("missing hit rect ext-fold:plugin:mattpocock-skills in %+v", p.Hits)
	}
	n, _ = m.Update(tea.MouseClickMsg(tea.Mouse{X: foldHit.X, Y: foldHit.Y, Button: tea.MouseLeft}))
	m = n.(harborModel)
	if m.ext.expandedSkillGroups["plugin:mattpocock-skills"] {
		t.Fatal("clicking already-focused fold row did not collapse it")
	}
	// Expand again via Space, move down onto mp-skill-02, then press z -> collapses group and returns cursor to fold row!
	n, _ = m.Update(uiKey("space"))
	m = n.(harborModel)
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	sel, ok := m.selectedExtEntry()
	if !ok || sel.kind != "skill" || sel.skill == nil || sel.skill.Name != "mp-skill-02" || sel.parentFoldKey != "plugin:mattpocock-skills" {
		t.Fatalf("expected cursor on mp-skill-02 inside mattpocock-skills, got %+v", sel)
	}
	n, _ = m.Update(uiKey("z"))
	m = n.(harborModel)
	if m.ext.expandedSkillGroups["plugin:mattpocock-skills"] {
		t.Fatal("z from inside expanded plugin group did not collapse it")
	}
	sel, ok = m.selectedExtEntry()
	if !ok || !sel.isFold || sel.foldKey != "plugin:mattpocock-skills" {
		t.Fatalf("z did not return cursor to mattpocock-skills fold row: %+v", sel)
	}

	// 4. Search `/` penetrates ALL collapsed groups, showing matches expanded under group bands & hiding empty groups.
	n, _ = m.Update(uiKey("/"))
	m = n.(harborModel)
	for _, ch := range "oai-tpl-17" {
		n, _ = m.Update(uiKey(string(ch)))
		m = n.(harborModel)
	}
	n, _ = m.Update(uiKey("enter"))
	m = n.(harborModel)
	searchView := ansi.Strip(m.View().Content)
	if !strings.Contains(searchView, "Plugin: openai-templates") || !strings.Contains(searchView, "oai-tpl-17") {
		t.Fatalf("search did not penetrate collapsed plugin group:\n%s", searchView)
	}
	if strings.Contains(searchView, "mattpocock-skills") || strings.Contains(searchView, "Codex System") {
		t.Fatalf("search did not hide empty groups:\n%s", searchView)
	}

	// Clearing filter restores the clean collapsed state!
	n, _ = m.Update(uiKey("esc"))
	m = n.(harborModel)
	if m.ext.filter != "" {
		t.Fatalf("esc did not clear filter: %q", m.ext.filter)
	}
	restoredView := ansi.Strip(m.View().Content)
	if !strings.Contains(restoredView, "▸ openai-templates") || strings.Contains(restoredView, "oai-tpl-17") {
		t.Fatalf("clearing filter did not restore collapsed state:\n%s", restoredView)
	}

	// 5. Under Env: AGY, Codex-only skills fold under "▸ Codex only".
	m = settleApp(m, m.switchExtensionScope(extensionScope{EnvKind: extEnvAGY, Binding: &bAGY})).(harborModel)
	agyView := ansi.Strip(m.View().Content)
	if !strings.Contains(agyView, "my-agy-skill") || !strings.Contains(agyView, "▸ Codex only") || strings.Contains(agyView, "codex-only-skill") {
		t.Fatalf("AGY env did not fold Codex-only skill cleanly:\n%s", agyView)
	}
}

func TestMergeSkillEntriesV2DeduplicatesSameNameDifferentPath(t *testing.T) {
	local := []skillEntry{
		{
			ID:           "/codex/plugins/cache/openai/openai-templates/1.0/skills/visualize/SKILL.md",
			Name:         "visualize",
			Description:  "Render interactive diagrams and charts",
			Scope:        "codex-plugin",
			Source:       "plugin (openai-templates)",
			Path:         "/codex/plugins/cache/openai/openai-templates/1.0/skills/visualize/SKILL.md",
			Dir:          "/codex/plugins/cache/openai/openai-templates/1.0/skills/visualize",
			CanonicalDir: "/codex/plugins/cache/openai/openai-templates/1.0/skills/visualize",
			Enabled:      true,
			Toggleable:   true,
			Clients:      []string{"codex"},
			Visibility:   skillVisibility{CodexVisible: true, CodexEnabled: true, Summary: "Codex (Enabled)"},
		},
		{
			ID:           "/codex/skills/.system/plan/SKILL.md",
			Name:         "plan",
			Description:  "Create structured plans",
			Scope:        "codex-system",
			Source:       "codex (system)",
			Path:         "/codex/skills/.system/plan/SKILL.md",
			CanonicalDir: "/codex/skills/.system/plan",
			Enabled:      true,
			Toggleable:   true,
			Clients:      []string{"codex"},
			Visibility:   skillVisibility{CodexVisible: true, CodexEnabled: true, Summary: "Codex (Enabled)"},
		},
	}

	rpc := []skillEntry{
		{
			// Same name + same description, different bundled/symlink path -> must merge onto existing!
			ID:           "/opt/codex-bundled/skills/visualize/SKILL.md",
			Name:         "Visualize",
			Description:  "Render interactive diagrams and charts",
			Scope:        "codex-system",
			Source:       "codex (system)",
			Path:         "/opt/codex-bundled/skills/visualize/SKILL.md",
			CanonicalDir: "/opt/codex-bundled/skills/visualize",
			Enabled:      false,
			Toggleable:   true,
			Clients:      []string{"codex"},
			Visibility:   skillVisibility{CodexVisible: true, CodexEnabled: false},
		},
		{
			// Same name + same scope (even with different description), different path -> must merge!
			ID:           "/opt/codex-bundled/skills/plan/SKILL.md",
			Name:         "plan",
			Description:  "",
			Scope:        "codex-system",
			Source:       "codex (system)",
			Path:         "/opt/codex-bundled/skills/plan/SKILL.md",
			CanonicalDir: "/opt/codex-bundled/skills/plan",
			Enabled:      false,
			Toggleable:   true,
			Clients:      []string{"codex"},
			Visibility:   skillVisibility{CodexVisible: true, CodexEnabled: false},
		},
	}

	got := mergeSkillEntriesV2(local, rpc)
	if len(got) != 2 {
		t.Fatalf("expected 2 deduplicated skills, got %d: %+v", len(got), got)
	}
	byName := map[string]skillEntry{}
	for _, s := range got {
		byName[strings.ToLower(s.Name)] = s
	}
	vis, ok := byName["visualize"]
	if !ok {
		t.Fatalf("missing visualize after merge: %+v", got)
	}
	if vis.Enabled {
		t.Fatalf("visualize did not adopt RPC disabled state: %+v", vis)
	}
	if vis.Scope != "codex-plugin" || vis.Source != "plugin (openai-templates)" {
		t.Fatalf("visualize lost local plugin scope/source on merge: scope=%q source=%q", vis.Scope, vis.Source)
	}
	if pl, ok := byName["plan"]; !ok || pl.Enabled {
		t.Fatalf("plan did not merge RPC disabled state: %+v", pl)
	}
}

func TestExtensionsV2IndependentViewportScrollZeroJumpClickAndHoverCache(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	longDesc := strings.Repeat("Detailed documentation line for right preview scroll testing. ", 25)
	var skills []skillEntry
	for i := 0; i < 25; i++ {
		skills = append(skills, skillEntry{
			ID:          fmt.Sprintf("/shared/skill-%02d", i),
			Name:        fmt.Sprintf("my-skill-%02d", i),
			Description: longDesc,
			Scope:       "shared",
			Source:      "shared (~/.agents/skills)",
			Dir:         fmt.Sprintf("/shared/skill-%02d", i),
			Path:        fmt.Sprintf("/shared/skill-%02d/SKILL.md", i),
			Enabled:     true,
			Toggleable:  true,
			Visibility:  skillVisibility{CodexVisible: true, CodexEnabled: true, AGYVisible: true, Summary: "Codex (Enabled) · AGY"},
		})
	}
	// Add a plugin fold row at the bottom as well.
	skills = append(skills, skillEntry{
		ID:   "/codex/plugins/cache/x/demo-plug/1.0/skills/p1/SKILL.md",
		Name: "plug-one", Description: "Plugin skill", Scope: "codex-plugin", Source: "plugin (demo-plug)",
		Enabled: true, Toggleable: true, Visibility: skillVisibility{CodexVisible: true, CodexEnabled: true},
	})
	f.ExtSkillsV2 = map[string]skillSnapshot{"*": {Skills: skills}}

	m := newHarborModel(f)
	m.width, m.height = 120, 26
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatSkills
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// Populate hitCache via View() and verify hover resolves cleanly via cachedHitTarget.
	_ = m.View()
	if hits, ok := m.hitCache.lookup("extensions", m.width, m.height); !ok || len(hits) == 0 {
		t.Fatalf("View() did not populate hitCache for extensions")
	}
	var firstRowHit uiRect
	for _, h := range m.cachedMouseRegions() {
		if h.ID == "ext-row:1" {
			firstRowHit = h
			break
		}
	}
	if firstRowHit.ID == "" {
		t.Fatal("expected ext-row:1 in cached hit regions")
	}
	n, _ := m.Update(tea.MouseMotionMsg(tea.Mouse{X: firstRowHit.X, Y: firstRowHit.Y}))
	m = n.(harborModel)
	if m.uiHover != "ext-row:1" {
		t.Fatalf("zero-lag hover failed: got %q, want %q", m.uiHover, "ext-row:1")
	}

	// 1. Mouse wheel down over left pane scrolls m.ext.listScroll WITHOUT changing m.ext.cursor!
	if m.ext.cursor != 0 || m.ext.listScroll != 0 {
		t.Fatalf("expected initial cursor=0 listScroll=0, got %d %d", m.ext.cursor, m.ext.listScroll)
	}
	for i := 0; i < 4; i++ {
		n, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{X: 10, Y: 12, Button: tea.MouseWheelDown}))
		m = n.(harborModel)
	}
	if m.ext.cursor != 0 {
		t.Fatalf("wheel down over left pane mutated cursor to %d, want 0", m.ext.cursor)
	}
	if m.ext.listScroll != 12 {
		t.Fatalf("wheel down x4 expected listScroll=12, got %d", m.ext.listScroll)
	}

	// Wheel up once scrolls back by 3 without touching cursor.
	n, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{X: 10, Y: 12, Button: tea.MouseWheelUp}))
	m = n.(harborModel)
	if m.ext.cursor != 0 || m.ext.listScroll != 9 {
		t.Fatalf("wheel up expected cursor=0 listScroll=9, got cursor=%d listScroll=%d", m.ext.cursor, m.ext.listScroll)
	}

	// 2. Render scrolled view, click a visible unfocused row -> moves cursor while keeping listScroll COMPLETELY UNCHANGED!
	_ = m.View()
	var visibleHit uiRect
	var clickedIdx int
	for _, h := range m.cachedMouseRegions() {
		if idxStr, ok := strings.CutPrefix(h.ID, "ext-row:"); ok {
			var idx int
			if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx > 0 {
				visibleHit = h
				clickedIdx = idx
				break
			}
		}
	}
	if visibleHit.ID == "" {
		t.Fatal("no visible scrolled ext-row hit found")
	}
	scrollBeforeClick := m.ext.listScroll
	n, _ = m.Update(tea.MouseClickMsg(tea.Mouse{X: visibleHit.X, Y: visibleHit.Y, Button: tea.MouseLeft}))
	m = n.(harborModel)
	if m.ext.cursor != clickedIdx {
		t.Fatalf("click did not focus row %d: got cursor=%d", clickedIdx, m.ext.cursor)
	}
	if m.ext.listScroll != scrollBeforeClick {
		t.Fatalf("click jumped viewport! listScroll changed %d -> %d", scrollBeforeClick, m.ext.listScroll)
	}

	// 3. Mouse wheel over right preview pane scrolls m.ext.detailScroll without moving listScroll or cursor!
	_, _, _, leftW, _, split := m.extMainGeometry()
	if !split {
		t.Fatal("expected split layout at 120x26")
	}
	rightX := leftW + 6
	n, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{X: rightX, Y: 12, Button: tea.MouseWheelDown}))
	m = n.(harborModel)
	if m.ext.detailScroll <= 0 {
		t.Fatalf("wheel down over right pane did not scroll detailScroll: %d", m.ext.detailScroll)
	}
	if m.ext.listScroll != scrollBeforeClick || m.ext.cursor != clickedIdx {
		t.Fatalf("right pane wheel mutated left list state: scroll=%d cursor=%d", m.ext.listScroll, m.ext.cursor)
	}

	// 4. Wheel far away from cursor, then keyboard down brings cursor smoothly back into view!
	for i := 0; i < 10; i++ {
		n, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{X: 10, Y: 12, Button: tea.MouseWheelDown}))
		m = n.(harborModel)
	}
	if m.ext.listScroll <= scrollBeforeClick {
		t.Fatalf("expected further downward wheel scroll, got %d", m.ext.listScroll)
	}
	n, _ = m.Update(uiKey("down"))
	m = n.(harborModel)
	if m.ext.cursor != clickedIdx+1 {
		t.Fatalf("down key did not advance cursor: got %d, want %d", m.ext.cursor, clickedIdx+1)
	}
	_, bodyH, _, _, _, _ := m.extMainGeometry()
	entries, _, _ := m.extBuildEntries()
	for _, e := range entries {
		if !e.isHeader && e.index == m.ext.cursor {
			if e.top < m.ext.listScroll || e.top+e.height() > m.ext.listScroll+bodyH {
				t.Fatalf("keyboard down left cursor out of view: entry=[%d,%d) viewport=[%d,%d)", e.top, e.top+e.height(), m.ext.listScroll, m.ext.listScroll+bodyH)
			}
			break
		}
	}

	// 5. Independent wheel scroll on extensions-discover does not mutate discoverCursor.
	m.screen = "extensions-discover"
	m.ext.discoverSearching = false
	m.ext.discoverResults = make([]skillCatalogItem, 30)
	for i := range m.ext.discoverResults {
		m.ext.discoverResults[i] = skillCatalogItem{ID: fmt.Sprintf("org/repo/s%02d", i), Name: fmt.Sprintf("Skill %02d", i), Source: "org/repo"}
	}
	m.ext.discoverCursor = 0
	m.ext.discoverScroll = 0
	n, _ = m.Update(tea.MouseWheelMsg(tea.Mouse{X: 10, Y: 10, Button: tea.MouseWheelDown}))
	m = n.(harborModel)
	if m.ext.discoverCursor != 0 || m.ext.discoverScroll == 0 {
		t.Fatalf("discover wheel should scroll viewport independently: cursor=%d scroll=%d", m.ext.discoverCursor, m.ext.discoverScroll)
	}
}

func TestExtensionsV2SkillsFoldedExpandedRenderSizesNoColorAndASCII(t *testing.T) {
	f, p1, b1, p2, _, pAGY, _ := extTestFixture(t)
	f.ExtSkillsV2 = map[string]skillSnapshot{"*": {Skills: makeFoldedSkillsFixture()}}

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
	states := []struct {
		name     string
		expanded map[string]bool
		cursor   int
	}{
		{"folded-default", nil, 2}, // focused on mattpocock-skills fold row
		{"expanded-plugin-and-other", map[string]bool{"plugin:mattpocock-skills": true, "other:agy": true}, 3},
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
			for _, st := range states {
				for _, sz := range sizes {
					m := newHarborModel(f)
					m.width, m.height = sz[0], sz[1]
					m.profiles = []profile{p1, p2, pAGY}
					m.activeProfile = &b1
					m.screen = "extensions"
					m.ext.category = extCatSkills
					m = settleApp(m, m.beginExtensionsInspect()).(harborModel)
					if st.expanded != nil {
						m.ext.expandedSkillGroups = map[string]bool{}
						for k, v := range st.expanded {
							m.ext.expandedSkillGroups[k] = v
						}
					}
					m.ext.cursor = st.cursor
					out := m.View().Content
					lines := strings.Split(out, "\n")
					if len(lines) != sz[1] {
						t.Fatalf("mode=%s state=%s size=%v: line count=%d != %d", mode.name, st.name, sz, len(lines), sz[1])
					}
					for idx, line := range lines {
						if w := ansi.StringWidth(line); w > sz[0] {
							t.Fatalf("mode=%s state=%s size=%v row %d width=%d > %d: %q", mode.name, st.name, sz, idx, w, sz[0], ansi.Strip(line))
						}
						if mode.ascii {
							plain := ansi.Strip(line)
							for i := 0; i < len(plain); i++ {
								if plain[i] > 127 {
									t.Fatalf("mode=ascii state=%s size=%v row %d non-ASCII 0x%x in %q", st.name, sz, idx, plain[i], plain)
								}
							}
						}
					}
				}
			}
		})
	}
}

func TestExtensionsV2SkillInstallTargetSelectorAndOverflow(t *testing.T) {
	f, p1, b1, p2, _, pAGY, bAGY := extTestFixture(t)
	f.ExtSkillSearchV2 = map[string][]skillCatalogItem{
		"*": {
			{ID: "owner/repo/alpha", Name: "Alpha", Source: "owner/repo", Skill: "alpha", Installs: 42},
			{ID: "owner/repo/beta", Name: "Beta", Source: "owner/repo", Skill: "beta", Installs: 12},
		},
	}

	const projDir = "/tmp/my-repo"
	codexScope := extensionScope{EnvKind: extEnvCodex, Binding: &b1, ProjectDir: projDir}
	agyScope := extensionScope{EnvKind: extEnvAGY, Binding: &bAGY, ProjectDir: projDir}
	sharedProjScope := extensionScope{EnvKind: extEnvShared, ProjectDir: projDir}
	sharedGlobalScope := extensionScope{EnvKind: extEnvShared}

	newModel := func(scope extensionScope) harborModel {
		m := newHarborModel(f)
		m.width, m.height = 120, 32
		m.profiles = []profile{p1, p2, pAGY}
		m.activeProfile = &b1
		m.screen = "extensions"
		m.ext.initialized = true
		m.ext.scope = normalizeExtensionScope(scope)
		m.ext.category = extCatSkills
		return m
	}

	// 1. Codex + Project: Discover cycles Shared -> This Profile -> Project -> Shared via `g` and installs with exact target.
	m := newModel(codexScope)
	m.screen = "extensions-discover"
	m.ext.discoverSearching = false
	m.ext.discoverResults = append([]skillCatalogItem(nil), f.ExtSkillSearchV2["*"]...)

	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Shared Global") || !strings.Contains(view, "~/.agents/skills") || !strings.Contains(view, "Codex + AGY") || !strings.Contains(view, "Target: Shared") {
		t.Fatalf("Codex Discover default Shared view missing expected hints:\n%s", view)
	}
	n, _ := m.Update(uiKey("g"))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallEnvOnly {
		t.Fatalf("Codex Discover after 1st g: target=%q, want %q", m.ext.discoverTarget, skillInstallEnvOnly)
	}
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "This Profile") || !strings.Contains(view, "$CODEX_HOME/skills") || !strings.Contains(view, "Codex · "+p1.Name+" only") || !strings.Contains(view, "Target: This Profile") {
		t.Fatalf("Codex Discover This Profile view missing expected hints:\n%s", view)
	}
	// Install Alpha into This Profile (`skillInstallEnvOnly`).
	n, cmd := m.Update(uiKey("a"))
	m = settleApp(n, cmd).(harborModel)
	if f.ExtLastSkillInstallTarget != skillInstallEnvOnly || countCall(f.Calls, "ext-skill-install:env:owner/repo --skill alpha") != 1 {
		t.Fatalf("Codex Discover install did not pass env target: target=%q calls=%v", f.ExtLastSkillInstallTarget, f.Calls)
	}

	// Cycle to Project (`g`) and install Beta into Project (`skillInstallProject`).
	n, _ = m.Update(uiKey("g"))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallProject {
		t.Fatalf("Codex Discover after 2nd g: target=%q, want %q", m.ext.discoverTarget, skillInstallProject)
	}
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Current Project") || !strings.Contains(view, "my-repo/.agents/skills") || !strings.Contains(view, "This project · Codex + AGY") || !strings.Contains(view, "Target: Project") {
		t.Fatalf("Codex Discover Project view missing expected hints:\n%s", view)
	}
	n, _ = m.Update(uiKey("j"))
	m = n.(harborModel)
	n, cmd = m.Update(uiKey("a"))
	m = settleApp(n, cmd).(harborModel)
	if f.ExtLastSkillInstallTarget != skillInstallProject || countCall(f.Calls, "ext-skill-install:project:owner/repo --skill beta") != 1 {
		t.Fatalf("Codex Discover install did not pass project target: target=%q calls=%v", f.ExtLastSkillInstallTarget, f.Calls)
	}

	// 3rd `g` wraps back to Shared.
	n, _ = m.Update(uiKey("g"))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallSharedGlobal {
		t.Fatalf("Codex Discover 3rd g should wrap to shared, got %q", m.ext.discoverTarget)
	}

	// Clicking the target indicator line (`ext:discover-dest`) also cycles the target!
	page := m.extensionsDiscoverPage()
	var destRect *uiRect
	for i := range page.Hits {
		if page.Hits[i].ID == "ext:discover-dest" && page.Hits[i].Y < page.PinnedTop {
			destRect = &page.Hits[i]
			break
		}
	}
	if destRect == nil {
		t.Fatalf("expected pinned ext:discover-dest hit rect in Discover page, hits=%+v", page.Hits)
	}
	m.View() // populate hit cache
	n, _ = m.Update(tea.MouseClickMsg(tea.Mouse{X: destRect.X + 2, Y: destRect.Y, Button: tea.MouseLeft}))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallEnvOnly {
		t.Fatalf("clicking ext:discover-dest did not cycle target: got %q", m.ext.discoverTarget)
	}

	// 2. AGY + Project: Discover cycles Shared -> AGY only -> Project -> Shared.
	m = newModel(agyScope)
	m.screen = "extensions-discover"
	m.ext.discoverSearching = false
	m.ext.discoverResults = append([]skillCatalogItem(nil), f.ExtSkillSearchV2["*"]...)
	n, _ = m.Update(uiKey("g"))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallEnvOnly {
		t.Fatalf("AGY Discover 1st g: got %q, want env", m.ext.discoverTarget)
	}
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "AGY only") || !strings.Contains(view, "~/.gemini/config/skills") || !strings.Contains(view, "Antigravity only") || !strings.Contains(view, "Target: AGY only") {
		t.Fatalf("AGY Discover env-only view missing expected hints:\n%s", view)
	}
	n, _ = m.Update(uiKey("g"))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallProject {
		t.Fatalf("AGY Discover 2nd g: got %q, want project", m.ext.discoverTarget)
	}
	n, _ = m.Update(uiKey("g"))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallSharedGlobal {
		t.Fatalf("AGY Discover 3rd g: got %q, want shared", m.ext.discoverTarget)
	}

	// 3. Shared + Project: 2 targets (Shared -> Project -> Shared).
	m = newModel(sharedProjScope)
	m.screen = "extensions-discover"
	m.ext.discoverSearching = false
	n, _ = m.Update(uiKey("g"))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallProject {
		t.Fatalf("Shared+Project Discover 1st g: got %q, want project", m.ext.discoverTarget)
	}
	n, _ = m.Update(uiKey("g"))
	m = n.(harborModel)
	if m.ext.discoverTarget != skillInstallSharedGlobal {
		t.Fatalf("Shared+Project Discover 2nd g: got %q, want shared", m.ext.discoverTarget)
	}

	// 4. Shared global-only: 1 target (Shared only), no switch hint, `g` is a no-op.
	m = newModel(sharedGlobalScope)
	m.screen = "extensions-discover"
	m.ext.discoverSearching = false
	m.ext.discoverTarget = skillInstallEnvOnly // stale target must auto-normalize
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Shared Global") || strings.Contains(view, "to switch") || strings.Contains(view, "g Target: Shared") {
		t.Fatalf("Shared global-only Discover should show Shared Global without switch action:\n%s", view)
	}
	n, _ = m.Update(uiKey("g"))
	m = n.(harborModel)
	if normalizeSkillInstallTarget(m.ext.scope, m.ext.discoverTarget) != skillInstallSharedGlobal {
		t.Fatalf("Shared global-only Discover g should stay shared, got %q", m.ext.discoverTarget)
	}

	// 5. Add Skill (`extensions-add`): `Tab` cycles targets and submits exact target to InstallSkillV2.
	m = newModel(agyScope)
	n, _ = m.Update(uiKey("a"))
	m = n.(harborModel)
	if m.screen != "extensions-add" || m.ext.addKind != "skill" || m.ext.addTarget != skillInstallSharedGlobal {
		t.Fatalf("opening Add Skill failed: screen=%q kind=%q target=%q", m.screen, m.ext.addKind, m.ext.addTarget)
	}
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "Shared Global") || !strings.Contains(view, "[Tab to switch]") || !strings.Contains(view, "Target: Shared") {
		t.Fatalf("Add Skill default view missing expected hints:\n%s", view)
	}
	n, _ = m.Update(uiKey("tab"))
	m = n.(harborModel)
	if m.ext.addTarget != skillInstallEnvOnly {
		t.Fatalf("Add Skill after Tab on AGY: got %q, want env", m.ext.addTarget)
	}
	view = ansi.Strip(m.View().Content)
	if !strings.Contains(view, "AGY only") || !strings.Contains(view, "~/.gemini/config/skills") || !strings.Contains(view, "Antigravity only") || !strings.Contains(view, "Target: AGY only") {
		t.Fatalf("Add Skill AGY env-only view missing expected hints:\n%s", view)
	}
	// Click ext:add-dest line to cycle to Project, then click again to cycle back to Shared, then Tab back to env-only.
	addPage := m.extensionsAddPage()
	var addDestRect *uiRect
	for i := range addPage.Hits {
		if addPage.Hits[i].ID == "ext:add-dest" && addPage.Hits[i].Y < m.height-2 {
			addDestRect = &addPage.Hits[i]
			break
		}
	}
	if addDestRect == nil {
		t.Fatalf("expected ext:add-dest hit rect in Add Skill page, hits=%+v", addPage.Hits)
	}
	m.View()
	n, _ = m.Update(tea.MouseClickMsg(tea.Mouse{X: addDestRect.X + 2, Y: addDestRect.Y, Button: tea.MouseLeft}))
	m = n.(harborModel)
	if m.ext.addTarget != skillInstallProject {
		t.Fatalf("clicking ext:add-dest did not advance to project, got %q", m.ext.addTarget)
	}
	// Type an owner/repo spec and press Enter -> installs to project!
	m.input.SetValue("acme/skills-pack")
	n, cmd = m.Update(uiKey("enter"))
	m = settleApp(n, cmd).(harborModel)
	if f.ExtLastSkillInstallTarget != skillInstallProject || countCall(f.Calls, "ext-skill-install:project:acme/skills-pack") != 1 {
		t.Fatalf("Add Skill submit did not pass project target: target=%q calls=%v", f.ExtLastSkillInstallTarget, f.Calls)
	}

	// 6. Scroll math in extensions-discover keeps PinnedTop target indicator visible & cursor in view.
	m = newModel(codexScope)
	m.width, m.height = 80, 24
	m.screen = "extensions-discover"
	m.ext.discoverSearching = false
	m.ext.discoverTarget = skillInstallEnvOnly
	m.ext.discoverResults = make([]skillCatalogItem, 30)
	for i := range m.ext.discoverResults {
		m.ext.discoverResults[i] = skillCatalogItem{ID: fmt.Sprintf("org/repo/s%02d", i), Name: fmt.Sprintf("Skill %02d", i), Source: "org/repo"}
	}
	for i := 0; i < 25; i++ {
		n, _ = m.Update(uiKey("down"))
		m = n.(harborModel)
	}
	scrolledView := ansi.Strip(m.View().Content)
	if !strings.Contains(scrolledView, "This Profile") || !strings.Contains(scrolledView, "Skill 25") {
		t.Fatalf("scrolled Discover view lost pinned target or selected row:\n%s", scrolledView)
	}

	// 7. Zero-overflow and ASCII-clean rendering across 60x24, 80x24, 100x30, 160x45 for Discover & Add across all targets.
	sizes := [][2]int{{60, 24}, {80, 24}, {100, 30}, {160, 45}}
	scopes := []extensionScope{codexScope, agyScope, sharedProjScope, sharedGlobalScope}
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
			for _, sc := range scopes {
				for _, tgt := range availableSkillInstallTargets(sc) {
					for _, sz := range sizes {
						for _, screen := range []string{"extensions-discover", "extensions-add"} {
							mm := newModel(sc)
							mm.width, mm.height = sz[0], sz[1]
							mm.screen = screen
							if screen == "extensions-discover" {
								mm.ext.discoverSearching = false
								mm.ext.discoverTarget = tgt
								mm.ext.discoverResults = append([]skillCatalogItem(nil), f.ExtSkillSearchV2["*"]...)
							} else {
								mm.ext.addKind = "skill"
								mm.ext.addTarget = tgt
								mm.input.Focus()
							}
							out := mm.View().Content
							lines := strings.Split(out, "\n")
							if len(lines) != sz[1] {
								t.Fatalf("mode=%s screen=%s env=%s target=%s size=%v: lines=%d != %d", mode.name, screen, sc.EnvKind, tgt, sz, len(lines), sz[1])
							}
							for idx, line := range lines {
								if w := ansi.StringWidth(line); w > sz[0] {
									t.Fatalf("mode=%s screen=%s env=%s target=%s size=%v row %d width=%d > %d: %q", mode.name, screen, sc.EnvKind, tgt, sz, idx, w, sz[0], ansi.Strip(line))
								}
								if mode.ascii {
									plain := ansi.Strip(line)
									for i := 0; i < len(plain); i++ {
										if plain[i] > 127 {
											t.Fatalf("mode=ascii screen=%s env=%s target=%s size=%v row %d non-ASCII 0x%x in %q", screen, sc.EnvKind, tgt, sz, idx, plain[i], plain)
										}
									}
								}
							}
						}
					}
				}
			}
		})
	}
}

func TestExtensionsV2Stage1ServiceBoundaryEditorAndTemplates(t *testing.T) {
	f, p1, b1, p2, _, pAGY, bAGY := extTestFixture(t)
	f.ExtHooksV2 = map[string]hooksSnapshot{
		"*": {
			WorkspaceHooks: []workspaceHookEntry{
				{ID: "ws-1", Name: "notify", Enabled: true, Events: []string{"idle"}, Command: "/bin/true"},
			},
		},
	}

	m := newHarborModel(f)
	m.width, m.height = 120, 32
	m.profiles = []profile{p1, p2, pAGY}
	m.activeProfile = &b1
	m.screen = "extensions"
	m.ext.category = extCatHooks
	m = settleApp(m, m.beginExtensionsInspect()).(harborModel)

	// 1. Pressing `E` on a workspace hook resolves default hooks config via extensionsV2Service (never host bridgeHome).
	n, cmd := m.Update(uiKey("E"))
	m = n.(harborModel)
	if cmd == nil || countCall(f.Calls, "ext-resolve-config:hooks") != 1 {
		t.Fatalf("expected E on workspace hook to resolve config via service, calls=%v cmd=%v", f.Calls, cmd != nil)
	}
	if len(f.ExtEditorCommands) != 1 || f.ExtEditorCommands[0] != "/tmp/harbor-fake/"+workspaceHooksFileName {
		t.Fatalf("expected fake editor path without host bridgeHome leak, got %v", f.ExtEditorCommands)
	}

	// 2. Pressing `a` on Hooks when no ws-hook is focused (empty hooks list) fetches templates via HookTemplatesV2.
	f.ExtHooksV2["*"] = hooksSnapshot{}
	m = settleApp(m, m.beginCurrentCategoryLoad(true)).(harborModel)
	n, _ = m.Update(uiKey("a"))
	m = n.(harborModel)
	if m.screen != "extensions-hook-template" || countCall(f.Calls, "ext-hook-templates:codex") != 1 || len(m.ext.hookTemplates) == 0 {
		t.Fatalf("expected HookTemplatesV2(codex) via service, screen=%q calls=%v tpls=%d", m.screen, f.Calls, len(m.ext.hookTemplates))
	}
	n, _ = m.Update(uiKey("esc"))
	m = n.(harborModel)

	// 3. Pressing `E` on an empty MCP list under AGY resolves AGY mcp_config.json via ResolveExtensionConfigPathV2.
	m = settleApp(m, m.switchExtensionScope(extensionScope{EnvKind: extEnvAGY, Binding: &bAGY})).(harborModel)
	n, cmd = m.Update(uiKey("3"))
	m = settleApp(n, cmd).(harborModel)
	n, cmd = m.Update(uiKey("E"))
	m = n.(harborModel)
	if cmd == nil || countCall(f.Calls, "ext-resolve-config:mcp") != 1 {
		t.Fatalf("expected E on empty AGY MCP list to resolve mcp_config.json via service, calls=%v", f.Calls)
	}
	if got := f.ExtEditorCommands[len(f.ExtEditorCommands)-1]; got != "/home/test/.gemini/config/mcp_config.json" {
		t.Fatalf("unexpected AGY MCP editor path: %q", got)
	}
}
