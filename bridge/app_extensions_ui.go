package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const extCacheTTL = 30 * time.Second

// extAsyncMsg marks all async messages owned by the Extensions v2 UI so
// app_feedback.go can route them reliably even when the user changes tabs.
type extAsyncMsg interface {
	isExtAsyncMsg()
}

type appExtScopesLoaded struct {
	generation uint64
	scopes     []extensionScope
	err        error
}

func (appExtScopesLoaded) isExtAsyncMsg() {}

type appExtSkillsLoaded struct {
	generation uint64
	scopeKey   string
	snapshot   skillSnapshot
	err        error
}

func (appExtSkillsLoaded) isExtAsyncMsg() {}

type appExtCodexRPCSkillsLoaded struct {
	generation uint64
	scopeKey   string
	skills     []skillEntry
	err        error
}

func (appExtCodexRPCSkillsLoaded) isExtAsyncMsg() {}

type appExtHooksLoaded struct {
	generation uint64
	scopeKey   string
	snapshot   hooksSnapshot
	err        error
}

func (appExtHooksLoaded) isExtAsyncMsg() {}

type appExtMCPLoaded struct {
	generation uint64
	scopeKey   string
	snapshot   mcpSnapshot
	err        error
}

func (appExtMCPLoaded) isExtAsyncMsg() {}

type appExtPluginsLoaded struct {
	generation uint64
	scopeKey   string
	snapshot   pluginsSnapshot
	err        error
}

func (appExtPluginsLoaded) isExtAsyncMsg() {}

type appExtRulesLoaded struct {
	generation uint64
	scopeKey   string
	snapshot   rulesSnapshot
	err        error
}

func (appExtRulesLoaded) isExtAsyncMsg() {}

type appExtSkillSearchLoaded struct {
	generation uint64
	scopeKey   string
	results    []skillCatalogItem
	err        error
}

func (appExtSkillSearchLoaded) isExtAsyncMsg() {}

type appExtSkillActionDone struct {
	generation   uint64
	scopeKey     string
	action       string
	target       string
	catalogIndex int
	result       *skillInstallResult
	syncResult   *bundledSkillSyncResult
	err          error
}

func (appExtSkillActionDone) isExtAsyncMsg() {}

type appExtHookActionDone struct {
	generation uint64
	scopeKey   string
	action     string
	target     string
	err        error
}

func (appExtHookActionDone) isExtAsyncMsg() {}

type appExtHookDryRunDone struct {
	generation uint64
	scopeKey   string
	hookID     string
	result     clientHookDryRunResult
	err        error
}

func (appExtHookDryRunDone) isExtAsyncMsg() {}

type appExtWorkspaceHookTestDone struct {
	generation uint64
	scopeKey   string
	hookID     string
	result     workspaceHookRunResult
	err        error
}

func (appExtWorkspaceHookTestDone) isExtAsyncMsg() {}

type appExtMCPActionDone struct {
	generation uint64
	scopeKey   string
	action     string
	target     string
	serverID   string
	err        error
}

func (appExtMCPActionDone) isExtAsyncMsg() {}

type appExtMCPProbeDone struct {
	generation uint64
	scopeKey   string
	serverID   string
	result     mcpProbeResult
	err        error
}

func (appExtMCPProbeDone) isExtAsyncMsg() {}

type appExtMCPCopyPlanLoaded struct {
	generation  uint64
	scopeKey    string
	targetScope extensionScope
	plan        mcpCopyPlan
	err         error
}

func (appExtMCPCopyPlanLoaded) isExtAsyncMsg() {}

type appExtPluginCatalogLoaded struct {
	generation uint64
	scopeKey   string
	result     pluginCatalogResult
	err        error
}

func (appExtPluginCatalogLoaded) isExtAsyncMsg() {}

type appExtMarketplacesLoaded struct {
	generation uint64
	scopeKey   string
	items      []pluginMarketplaceItem
	notice     string
	err        error
}

func (appExtMarketplacesLoaded) isExtAsyncMsg() {}

type appExtPluginActionDone struct {
	generation   uint64
	scopeKey     string
	action       string
	target       string
	catalogIndex int
	outcome      extensionCommandOutcome
	err          error
}

func (appExtPluginActionDone) isExtAsyncMsg() {}

type appExtPluginSyncPlanLoaded struct {
	generation uint64
	scopeKey   string
	plan       pluginSyncPlan
	err        error
}

func (appExtPluginSyncPlanLoaded) isExtAsyncMsg() {}

type appExtPluginSyncDone struct {
	generation uint64
	scopeKey   string
	result     pluginSyncResult
	err        error
}

func (appExtPluginSyncDone) isExtAsyncMsg() {}

type appExtEditorDone struct {
	scopeKey string
	category extensionCategory
	path     string
	err      error
}

func (appExtEditorDone) isExtAsyncMsg() {}

type extSkillsCacheEntry struct {
	snapshot skillSnapshot
	updated  time.Time
}

type extHooksCacheEntry struct {
	snapshot hooksSnapshot
	updated  time.Time
}

type extMCPCacheEntry struct {
	snapshot mcpSnapshot
	updated  time.Time
}

type extPluginsCacheEntry struct {
	snapshot pluginsSnapshot
	updated  time.Time
}

type extRulesCacheEntry struct {
	snapshot rulesSnapshot
	updated  time.Time
}

type extensionState struct {
	initialized bool
	scope       extensionScope
	scopes      []extensionScope
	scopesGen   uint64
	category    extensionCategory
	generation  uint64
	loading     bool
	busyText    string
	err         string
	notice      string
	noticeWarn  bool

	filter              string
	searching           bool
	cursor              int
	listScroll          int
	detailScroll        int
	expandedSkillGroups map[string]bool

	skillsCache  map[string]extSkillsCacheEntry
	hooksCache   map[string]extHooksCacheEntry
	mcpCache     map[string]extMCPCacheEntry
	pluginsCache map[string]extPluginsCacheEntry
	rulesCache   map[string]extRulesCacheEntry

	skills  *skillSnapshot
	hooks   *hooksSnapshot
	mcp     *mcpSnapshot
	plugins *pluginsSnapshot
	rules   *rulesSnapshot

	hookDryRuns map[string]clientHookDryRunResult
	wsHookTests map[string]workspaceHookRunResult
	mcpProbes   map[string]mcpProbeResult

	// Project directory picker
	projectChoices []string
	projectCursor  int
	projectVP      extPickerViewport

	// Skills Discover
	discoverQuery      string
	discoverSearching  bool
	discoverLoading    bool
	discoverGeneration uint64
	discoverResults    []skillCatalogItem
	discoverCursor     int
	discoverScroll     int
	discoverFreeScroll bool
	discoverErr        string
	discoverSubmitted  bool
	discoverTarget     skillInstallTarget

	// Generic Add subscreen
	addKind           string
	addTarget         skillInstallTarget
	rulesTargets      []rulesCreateTarget
	rulesTargetCursor int

	// Unified Remove confirmation subscreen
	removeKind          string
	removeSkill         *skillEntry
	removeClientHook    *clientHookItem
	removeWorkspaceHook *workspaceHookEntry
	removeMCP           *mcpServerItem
	removePlugin        *pluginEntry
	removeMarketplace   *pluginMarketplaceItem

	// Herdr Notifications editor
	notifDelivery string
	notifDelay    int
	notifSound    bool
	notifCursor   int

	// Hook template chooser
	hookTemplates         []hookTemplate
	hookTemplateCursor    int
	hookTemplateVP        extPickerViewport
	hookTemplateToProject bool

	// Workspace hook add form
	wsHookName          string
	wsHookCommand       string
	wsHookEventsMS      uiMultiSelect
	wsHookMinDur        int
	wsHookOnlyUnfocused bool
	wsHookCursor        int

	// MCP add form
	mcpAddName      string
	mcpAddTarget    string
	mcpAddCursor    int
	mcpPresetCursor int
	mcpPresetScope  extensionScope
	mcpAttachChrome bool
	mcpAddedID      string
	mcpVerifyTarget *mcpServerItem
	mcpVerified     map[string]bool

	// MCP cross-env copy
	mcpCopySource       *mcpServerItem
	mcpCopyTargets      []extensionScope
	mcpCopyTargetCursor int
	mcpCopyTargetVP     extPickerViewport
	mcpCopyTargetScope  *extensionScope
	mcpCopyPlan         *mcpCopyPlan
	mcpCopyLoading      bool
	mcpCopyErr          string
	mcpCopyGen          uint64

	// Plugins Discover
	pluginCatalog           *pluginCatalogResult
	pluginCatalogScopeKey   string
	pluginCatalogLoading    bool
	pluginCatalogGen        uint64
	pluginCatalogFilter     string
	pluginCatalogSearching  bool
	pluginCatalogMarket     string
	pluginCatalogCursor     int
	pluginCatalogScroll     int
	pluginCatalogFreeScroll bool

	// Marketplaces
	marketplaces            []pluginMarketplaceItem
	marketplacesScopeKey    string
	marketplacesNotice      string
	marketplacesLoading     bool
	marketplacesErr         string
	marketplacesGen         uint64
	marketplacesCursor      int
	marketplacesVP          extPickerViewport
	pendingMarketplaceScope extensionScope
	pendingPluginScopeKey   string

	// Cross-Profile Plugin Sync
	pluginSyncSources      []profile
	pluginSyncSourceCursor int
	pluginSyncSourceVP     extPickerViewport
	pluginSyncPlan         *pluginSyncPlan
	pluginSyncResult       *pluginSyncResult
	pluginSyncLoading      bool
	pluginSyncErr          string
	pluginSyncGen          uint64
}

func (m harborModel) extensionsV2() extensionsV2Service {
	if svc, ok := m.service.(extensionsV2Service); ok {
		return svc
	}
	return nil
}

func (m harborModel) activeExtCategory() extensionCategory {
	if m.ext.category == "" {
		return extCatSkills
	}
	return m.ext.category
}

func (m harborModel) extensionsEditingText() bool {
	switch m.screen {
	case "extensions":
		return m.ext.searching
	case "extensions-discover":
		return m.ext.discoverSearching
	case "extensions-plugin-discover":
		return m.ext.pluginCatalogSearching
	case "extensions-add":
		return m.ext.addKind != "rules" || m.ext.rulesTargets[m.ext.rulesTargetCursor].suffix != ""
	case "extensions-mcp-add":
		return true
	case "extensions-workspace-hook-add":
		return m.ext.wsHookCursor <= 1
	default:
		return false
	}
}

func (m harborModel) extHovered(id string) bool {
	if id == "" {
		return false
	}
	return m.rowHover == id || m.uiHover == id
}

func (m harborModel) extHoveredPrefix(id string) bool {
	if id == "" {
		return false
	}
	if m.rowHover == id || strings.HasPrefix(m.rowHover, id+":") {
		return true
	}
	return m.uiHover == id || strings.HasPrefix(m.uiHover, id+":")
}

func (m harborModel) extHoverTarget() string {
	if m.rowHover != "" {
		return m.rowHover
	}
	return m.uiHover
}

func (m harborModel) extRowStyle(id string, cursor, selected bool) uiRowStyle {
	return uiRowStyle{cursor: cursor, selected: selected, hovered: m.extHovered(id)}
}

func extNarrowBand(p *uiPage, title, meta string) {
	w := uiListLineWidth(p.Width) + 2
	scratch := newUIPage(w, 1)
	scratch.groupBand(title, meta)
	if len(scratch.Lines) > 0 {
		p.line(scratch.Lines[0])
	}
}

func extWrapLines(s string, width int) []string {
	if width <= 0 {
		width = 1
	}
	var out []string
	for _, line := range strings.Split(ansi.Wrap(s, width, ""), "\n") {
		for ansi.StringWidth(line) > width {
			chunk := ansi.Truncate(line, width, "")
			if chunk == "" {
				line = ansi.Truncate(line, width, "")
				break
			}
			out = append(out, chunk)
			line = strings.TrimPrefix(line, chunk)
		}
		out = append(out, line)
	}
	return out
}

func extNarrowWrap(p *uiPage, role, text string) {
	wrapW := uiListLineWidth(p.Width)
	txt := cleanUI(text)
	if asciiUI() {
		txt = chromeText(txt)
	}
	for _, ln := range extWrapLines(txt, wrapW) {
		p.line(paint(fg(role), ln))
	}
}

func extPreviewWrapped(r *uiPage, wrapW int, role, text string) {
	if wrapW <= 0 {
		wrapW = max(1, r.Width-2)
	}
	txt := cleanUI(text)
	if asciiUI() {
		txt = chromeText(txt)
	}
	for _, line := range extWrapLines(txt, wrapW) {
		r.line(paint(fg(role), line))
	}
}

// extPreviewKV renders an aligned, wrapped key-value pair without legacy icon
// padding. Long values (paths, commands, lists) wrap cleanly onto indented
// continuation lines within wrapW.
func extPreviewKV(r *uiPage, wrapW int, label, value, valRole string) {
	if wrapW <= 0 {
		wrapW = max(1, r.Width-2)
	}
	if valRole == "" {
		valRole = "value"
	}
	lbl := cleanUI(label)
	val := cleanUI(value)
	if asciiUI() {
		lbl = chromeText(lbl)
		val = chromeText(val)
	}
	col := 13
	if wrapW < 30 {
		col = max(8, wrapW*38/100)
	}
	if wrapW-col < 8 {
		for _, ln := range extWrapLines(lbl+": "+val, wrapW) {
			r.line(paint(fg(valRole), ln))
		}
		return
	}
	ellipsis := "…"
	if asciiUI() {
		ellipsis = "."
	}
	fittedLbl := ansi.Truncate(lbl, max(1, col-1), ellipsis)
	lblPad := strings.Repeat(" ", max(1, col-ansi.StringWidth(fittedLbl)))
	valW := max(1, wrapW-col)
	indent := strings.Repeat(" ", col)
	for i, part := range extWrapLines(val, valW) {
		if i == 0 {
			r.line(paint(fg("muted"), fittedLbl+lblPad) + paint(fg(valRole), part))
		} else {
			r.line(indent + paint(fg(valRole), part))
		}
	}
}

func extPreviewSection(r *uiPage, title, meta string) {
	r.groupBand(title, meta)
}

func (m harborModel) extKnownProjectDirs() []string {
	seen := map[string]bool{}
	var dirs []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		if seen[clean] {
			return
		}
		seen[clean] = true
		dirs = append(dirs, clean)
	}
	if s, ok := m.selected(); ok && !s.Archived {
		add(s.WorkingDirectory)
	}
	add(m.ext.scope.ProjectDir)
	for _, s := range m.sessions {
		if !s.Archived {
			add(s.WorkingDirectory)
		}
	}
	for _, s := range m.sessions {
		if s.Archived {
			add(s.WorkingDirectory)
		}
	}
	return dirs
}

func (m harborModel) extAvailableScopes() []extensionScope {
	var scopes []extensionScope
	seen := map[string]bool{}
	add := func(sc extensionScope) {
		if sc.EnvKind == extEnvClaude && m.activeExtCategory() != extCatPlugins {
			return
		}
		sc.ProjectDir = ""
		sc = normalizeExtensionScope(sc)
		k := sc.scopeKey()
		if seen[k] {
			return
		}
		seen[k] = true
		scopes = append(scopes, sc)
	}
	if len(m.ext.scopes) > 0 {
		for _, sc := range m.ext.scopes {
			add(sc)
		}
	} else {
		add(extensionScope{EnvKind: extEnvShared})
		addedAGY := false
		for _, p := range m.profiles {
			if b, err := bindingOf(p, "codex"); err == nil {
				cp := b
				add(extensionScope{EnvKind: extEnvCodex, Binding: &cp})
			}
			if b, err := bindingOf(p, claudeClient); err == nil {
				cp := b
				add(extensionScope{EnvKind: extEnvClaude, Binding: &cp})
			}
			if !addedAGY {
				if b, err := bindingOf(p, agyClient); err == nil {
					cp := b
					add(extensionScope{EnvKind: extEnvAGY, Binding: &cp})
					addedAGY = true
				}
			}
		}
		if m.activeProfile != nil {
			cp := *m.activeProfile
			if cp.Client == claudeClient {
				add(extensionScope{EnvKind: extEnvClaude, Binding: &cp})
			} else if cp.Client == agyClient {
				add(extensionScope{EnvKind: extEnvAGY, Binding: &cp})
			} else if cp.Client == "codex" {
				add(extensionScope{EnvKind: extEnvCodex, Binding: &cp})
			}
		}
	}
	if m.ext.initialized {
		cur := m.ext.scope
		cur.ProjectDir = ""
		add(cur)
	}
	if len(scopes) == 0 {
		scopes = []extensionScope{{EnvKind: extEnvShared}}
	}
	return scopes
}

func (m harborModel) extScopeEnvLabel(sc extensionScope, compact bool) string {
	switch sc.EnvKind {
	case extEnvShared, "":
		if compact {
			return "Shared"
		}
		return "Shared (~/.agents)"
	case extEnvAGY:
		if compact {
			return "AGY"
		}
		return "Antigravity"
	case extEnvClaude:
		name := ""
		if sc.Binding != nil {
			name = m.profileShortLabel(sc.Binding)
		}
		if compact && name != "" {
			return "Claude·" + name
		}
		return sc.EnvLabel(name)
	case extEnvCodex:
		name := ""
		if sc.Binding != nil {
			name = m.profileShortLabel(sc.Binding)
		}
		if compact {
			if name != "" {
				return "Codex·" + name
			}
			return "Codex"
		}
		if name != "" {
			return "Codex · " + name
		}
		return "Codex"
	default:
		return string(sc.EnvKind)
	}
}

func (m harborModel) extScopeProjectLabel(projectDir string, compact bool) string {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" {
		if compact {
			return "Global"
		}
		return "Global only"
	}
	base := filepath.Base(filepath.Clean(projectDir))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return cleanUI(projectDir)
	}
	return cleanUI(base)
}

func (m *harborModel) deriveInitialExtensionScope() extensionScope {
	scope := extensionScope{EnvKind: extEnvShared}
	// 1. Derive from focused non-archived session when available.
	if s, ok := m.selected(); ok && !s.Archived {
		scope.ProjectDir = strings.TrimSpace(s.WorkingDirectory)
		switch s.CLI {
		case agyClient:
			scope.EnvKind = extEnvAGY
			if s.Profile != nil && s.Profile.Client == agyClient {
				cp := *s.Profile
				scope.Binding = &cp
			} else if m.activeProfile != nil && m.activeProfile.Client == agyClient {
				cp := *m.activeProfile
				scope.Binding = &cp
			} else {
				for _, p := range m.profiles {
					if b, err := bindingOf(p, agyClient); err == nil {
						cp := b
						scope.Binding = &cp
						break
					}
				}
			}
			return normalizeExtensionScope(scope)
		case "codex":
			if s.Profile != nil && s.Profile.Client == "codex" {
				cp := *s.Profile
				scope.EnvKind = extEnvCodex
				scope.Binding = &cp
				return normalizeExtensionScope(scope)
			}
			if m.activeProfile != nil && m.activeProfile.Client == "codex" {
				cp := *m.activeProfile
				scope.EnvKind = extEnvCodex
				scope.Binding = &cp
				return normalizeExtensionScope(scope)
			}
			for _, p := range m.profiles {
				if b, err := bindingOf(p, "codex"); err == nil {
					cp := b
					scope.EnvKind = extEnvCodex
					scope.Binding = &cp
					return normalizeExtensionScope(scope)
				}
			}
			return normalizeExtensionScope(scope)
		}
	}

	// 2. Fall back to activeProfile (supporting both Codex and AGY).
	if m.activeProfile != nil {
		cp := *m.activeProfile
		switch cp.Client {
		case agyClient:
			scope.EnvKind = extEnvAGY
			scope.Binding = &cp
		case "codex":
			scope.EnvKind = extEnvCodex
			scope.Binding = &cp
		}
	}

	// 3. Pick most recent active session working directory if any.
	for _, s := range m.sessions {
		if !s.Archived && strings.TrimSpace(s.WorkingDirectory) != "" {
			scope.ProjectDir = s.WorkingDirectory
			break
		}
	}
	return normalizeExtensionScope(scope)
}

func (m *harborModel) ensureExtensionsScope() {
	if m.ext.category == "" {
		m.ext.category = extCatSkills
	}
	if !m.ext.initialized {
		m.ext.scope = m.deriveInitialExtensionScope()
		m.ext.initialized = true
	} else {
		m.ext.scope = normalizeExtensionScope(m.ext.scope)
	}
}

func (m *harborModel) syncExtensionsScopeToProfile(b profileBinding) {
	projectDir := m.ext.scope.ProjectDir
	if !m.ext.initialized {
		derived := m.deriveInitialExtensionScope()
		projectDir = derived.ProjectDir
	}
	next := extensionScope{EnvKind: extEnvShared, ProjectDir: projectDir}
	switch b.Client {
	case claudeClient:
		if m.activeExtCategory() == extCatPlugins {
			next = extensionScope{EnvKind: extEnvClaude, Binding: &b}
		}
	case agyClient:
		next.EnvKind = extEnvAGY
		next.Binding = &b
	case "codex":
		next.EnvKind = extEnvCodex
		next.Binding = &b
	}
	next = normalizeExtensionScope(next)
	m.ext.initialized = true
	if m.ext.category == "" {
		m.ext.category = extCatSkills
	}
	if !m.ext.scope.Equal(next) {
		m.ext.scope = next
		m.ext.discoverTarget = normalizeSkillInstallTarget(next, m.ext.discoverTarget)
		m.ext.addTarget = normalizeSkillInstallTarget(next, m.ext.addTarget)
		m.ext.generation++
		m.ext.discoverGeneration++
		m.ext.pluginCatalogGen++
		m.ext.marketplacesGen++
		m.ext.loading = false
		m.ext.busyText = ""
		m.ext.err = ""
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.ext.cursor = 0
		m.ext.listScroll = 0
		m.ext.detailScroll = 0
		m.ext.expandedSkillGroups = nil
		m.ext.hookDryRuns = nil
		m.ext.wsHookTests = nil
		m.resetExtMCPChecks()
		m.ext.mcpAddedID = ""
		m.ext.pluginCatalog = nil
		m.ext.pluginCatalogScopeKey = ""
		m.clearMarketplacesState()
		m.syncActiveSnapshotsFromCache()
	}
}

func (m *harborModel) syncActiveSnapshotsFromCache() {
	key := m.ext.scope.scopeKey()
	if c, ok := m.ext.skillsCache[key]; ok {
		s := c.snapshot
		m.ext.skills = &s
	} else {
		m.ext.skills = nil
	}
	if c, ok := m.ext.hooksCache[key]; ok {
		s := c.snapshot
		m.ext.hooks = &s
	} else {
		m.ext.hooks = nil
	}
	if c, ok := m.ext.mcpCache[key]; ok {
		s := c.snapshot
		m.ext.mcp = &s
	} else {
		m.ext.mcp = nil
	}
	if c, ok := m.ext.pluginsCache[key]; ok {
		s := c.snapshot
		m.ext.plugins = &s
	} else {
		m.ext.plugins = nil
	}
	if c, ok := m.ext.rulesCache[key]; ok {
		s := c.snapshot
		m.ext.rules = &s
	} else {
		m.ext.rules = nil
	}
}

func (m *harborModel) invalidateCurrentCategoryCache() {
	m.invalidateCategoryCacheForScope(m.ext.scope.scopeKey(), m.activeExtCategory())
	m.ext.loading = false
}

func (m *harborModel) invalidateCategoryCacheForScope(scopeKey string, cat extensionCategory) {
	switch cat {
	case extCatSkills:
		delete(m.ext.skillsCache, scopeKey)
	case extCatHooks:
		delete(m.ext.hooksCache, scopeKey)
	case extCatMCP:
		delete(m.ext.mcpCache, scopeKey)
	case extCatPlugins:
		delete(m.ext.pluginsCache, scopeKey)
	case extCatRules:
		delete(m.ext.rulesCache, scopeKey)
	}
}

func (m *harborModel) beginExtensionsScopesLoad() tea.Cmd {
	svc := m.extensionsV2()
	if svc == nil || len(m.ext.scopes) > 0 {
		return nil
	}
	m.ext.scopesGen++
	gen := m.ext.scopesGen
	return func() tea.Msg {
		scopes, err := svc.ExtensionScopes(context.Background())
		return appExtScopesLoaded{generation: gen, scopes: scopes, err: err}
	}
}

func (m *harborModel) beginExtensionsInspect() tea.Cmd {
	m.ensureExtensionsScope()
	scopesCmd := m.beginExtensionsScopesLoad()
	catCmd := m.beginCurrentCategoryLoad(false)
	if scopesCmd != nil && catCmd != nil {
		return tea.Batch(scopesCmd, catCmd)
	}
	if catCmd != nil {
		return catCmd
	}
	return scopesCmd
}

func (m *harborModel) beginCurrentCategoryLoad(force bool) tea.Cmd {
	m.ensureExtensionsScope()
	cat := m.activeExtCategory()
	scope := m.ext.scope
	scopeKey := scope.scopeKey()

	if !force {
		switch cat {
		case extCatSkills:
			if c, ok := m.ext.skillsCache[scopeKey]; ok {
				s := c.snapshot
				m.ext.skills = &s
				m.ext.err = ""
				m.clampExtCursor()
				if time.Since(c.updated) < extCacheTTL {
					m.ext.loading = false
					return nil
				}
			}
		case extCatHooks:
			if c, ok := m.ext.hooksCache[scopeKey]; ok {
				s := c.snapshot
				m.ext.hooks = &s
				m.ext.err = ""
				m.clampExtCursor()
				if time.Since(c.updated) < extCacheTTL {
					m.ext.loading = false
					return nil
				}
			}
		case extCatMCP:
			if c, ok := m.ext.mcpCache[scopeKey]; ok {
				s := c.snapshot
				m.ext.mcp = &s
				m.ext.err = ""
				m.clampExtCursor()
				if time.Since(c.updated) < extCacheTTL {
					m.ext.loading = false
					return nil
				}
			}
		case extCatPlugins:
			if c, ok := m.ext.pluginsCache[scopeKey]; ok {
				s := c.snapshot
				m.ext.plugins = &s
				m.ext.err = ""
				m.clampExtCursor()
				if time.Since(c.updated) < extCacheTTL {
					m.ext.loading = false
					return nil
				}
			}
		case extCatRules:
			if c, ok := m.ext.rulesCache[scopeKey]; ok {
				s := c.snapshot
				m.ext.rules = &s
				m.ext.err = ""
				m.clampExtCursor()
				if time.Since(c.updated) < extCacheTTL {
					m.ext.loading = false
					return nil
				}
			}
		}
	}

	svc := m.extensionsV2()
	if svc == nil {
		m.ext.err = "Extensions service is unavailable."
		m.ext.loading = false
		return nil
	}

	m.ext.loading = true
	m.ext.err = ""
	m.ext.generation++
	gen := m.ext.generation

	switch cat {
	case extCatSkills:
		return func() tea.Msg {
			snap, err := svc.InspectSkillsV2(context.Background(), scope)
			return appExtSkillsLoaded{generation: gen, scopeKey: scopeKey, snapshot: snap, err: err}
		}
	case extCatHooks:
		return func() tea.Msg {
			snap, err := svc.InspectHooksV2(context.Background(), scope)
			return appExtHooksLoaded{generation: gen, scopeKey: scopeKey, snapshot: snap, err: err}
		}
	case extCatMCP:
		return func() tea.Msg {
			snap, err := svc.InspectMCPV2(context.Background(), scope)
			return appExtMCPLoaded{generation: gen, scopeKey: scopeKey, snapshot: snap, err: err}
		}
	case extCatPlugins:
		return func() tea.Msg {
			snap, err := svc.InspectPluginsV2(context.Background(), scope)
			return appExtPluginsLoaded{generation: gen, scopeKey: scopeKey, snapshot: snap, err: err}
		}
	case extCatRules:
		return func() tea.Msg {
			snap, err := svc.InspectRulesV2(context.Background(), scope)
			return appExtRulesLoaded{generation: gen, scopeKey: scopeKey, snapshot: snap, err: err}
		}
	}
	return nil
}

func (m *harborModel) switchExtensionScope(next extensionScope) tea.Cmd {
	if next.EnvKind == extEnvClaude {
		next.ProjectDir = ""
		m.ext.category = extCatPlugins
	}
	next = normalizeExtensionScope(next)
	if m.ext.initialized && m.ext.scope.Equal(next) {
		return nil
	}
	m.ext.initialized = true
	m.ext.scope = next
	m.ext.discoverTarget = normalizeSkillInstallTarget(next, m.ext.discoverTarget)
	m.ext.addTarget = normalizeSkillInstallTarget(next, m.ext.addTarget)
	m.ext.generation++
	m.ext.discoverGeneration++
	m.ext.pluginCatalogGen++
	m.ext.marketplacesGen++
	m.ext.loading = false
	m.ext.busyText = ""
	m.ext.err = ""
	m.ext.notice = ""
	m.ext.noticeWarn = false
	m.ext.cursor = 0
	m.ext.listScroll = 0
	m.ext.detailScroll = 0
	m.ext.expandedSkillGroups = nil
	m.ext.hookDryRuns = nil
	m.ext.wsHookTests = nil
	m.resetExtMCPChecks()
	m.ext.mcpAddedID = ""
	m.ext.pluginCatalog = nil
	m.ext.pluginCatalogScopeKey = ""
	m.clearMarketplacesState()
	m.syncActiveSnapshotsFromCache()
	return m.beginCurrentCategoryLoad(false)
}

func (m *harborModel) switchExtensionCategory(cat extensionCategory) tea.Cmd {
	if cat == "" {
		cat = extCatSkills
	}
	if m.activeExtCategory() == cat {
		return nil
	}
	m.ext.category = cat
	// Other extension categories retain their original Shared/Codex/AGY
	// environments. Never send a Claude binding to a legacy adapter.
	if m.ext.scope.EnvKind == extEnvClaude && cat != extCatPlugins {
		m.ext.scope = extensionScope{EnvKind: extEnvShared}
	} else if m.ext.scope.EnvKind == extEnvShared && cat == extCatPlugins {
		b := m.activeProfile
		if b == nil {
			if session, ok := m.selected(); ok && !session.Archived && session.CLI == claudeClient {
				b = session.Profile
			}
		}
		if b != nil && b.Client == claudeClient {
			cp := *b
			m.ext.scope = extensionScope{EnvKind: extEnvClaude, Binding: &cp}
		}
	}
	m.ext.filter = ""
	m.ext.searching = false
	m.input.Blur()
	m.ext.cursor = 0
	m.ext.listScroll = 0
	m.ext.detailScroll = 0
	m.ext.loading = false
	m.ext.err = ""
	m.ext.notice = ""
	m.ext.noticeWarn = false
	m.ext.generation++
	m.syncActiveSnapshotsFromCache()
	return m.beginCurrentCategoryLoad(false)
}

// --- List Row Models & Main Geometry ---

type extListEntry struct {
	isHeader bool
	isFold   bool
	title    string
	meta     string
	index    int
	first    bool
	top      int

	foldKey       string
	foldTitle     string
	foldCount     int
	foldExpanded  bool
	foldKind      string // "plugin", "codex-system", "other-client"
	foldSkills    []skillEntry
	parentFoldKey string

	kind       string
	skill      *skillEntry
	bridge     *hookBridgeItem
	clientHook *clientHookItem
	wsHook     *workspaceHookEntry
	mcp        *mcpServerItem
	plugin     *pluginEntry
	rule       *rulesEntry
}

func (e extListEntry) height() int {
	if e.isHeader || e.isFold {
		return 1
	}
	return 2
}

func (m harborModel) extBuildEntries() ([]extListEntry, int, int) {
	switch m.activeExtCategory() {
	case extCatSkills:
		return m.extBuildSkillEntries()
	case extCatHooks:
		return m.extBuildHookEntries()
	case extCatMCP:
		return m.extBuildMCPEntries()
	case extCatPlugins:
		return m.extBuildPluginEntries()
	case extCatRules:
		if m.ext.rules == nil {
			return nil, 0, 0
		}
		items := m.ext.rules.Entries
		entries := make([]extListEntry, 0, len(items))
		if q := strings.TrimSpace(m.ext.filter); q != "" {
			texts := make([]string, len(items))
			for i, entry := range items {
				texts[i] = entry.Name + " " + entry.Kind + " " + entry.Source + " " + entry.Path
			}
			for _, hit := range searchMatches(q, texts) {
				entries = append(entries, extListEntry{index: len(entries), top: len(entries) * 2, kind: "rule", rule: &items[hit.Index]})
			}
		} else {
			for i := range items {
				entries = append(entries, extListEntry{index: i, top: i * 2, kind: "rule", rule: &items[i]})
			}
		}
		return entries, len(entries), len(entries) * 2
	default:
		return nil, 0, 0
	}
}

func (m harborModel) selectedExtEntry() (extListEntry, bool) {
	entries, count, _ := m.extBuildEntries()
	return m.extEntryAtCursor(entries, count)
}

func (m harborModel) extEntryAtCursor(entries []extListEntry, count int) (extListEntry, bool) {
	if count == 0 {
		return extListEntry{}, false
	}
	idx := max(0, min(m.ext.cursor, count-1))
	for _, e := range entries {
		if !e.isHeader && e.index == idx {
			return e, true
		}
	}
	return extListEntry{}, false
}

func (m *harborModel) clampExtCursor() {
	_, count, vTop := m.extBuildEntries()
	if count == 0 {
		m.ext.cursor = 0
		m.ext.listScroll = 0
		return
	}
	m.ext.cursor = max(0, min(m.ext.cursor, count-1))
	_, bodyH, _, _, _, _ := m.extMainGeometry()
	m.ext.listScroll = clampScroll(m.ext.listScroll, 0, max(0, vTop-bodyH))
}

func extColumnsSpec() uiColumnsSpec {
	return uiColumnsSpec{
		MinWidth:    90,
		MinHeight:   8,
		LeftPercent: 45,
		MinLeft:     32,
		MaxLeft:     60,
		MinRight:    26,
	}
}

func (m harborModel) extMainShowsSearch() bool {
	return m.width >= 90 || m.ext.searching
}

func (m harborModel) extMainGeometry() (top, bodyH, innerW, leftW, rightW int, split bool) {
	top = 4
	if m.extMainShowsSearch() {
		top += 3
	}
	footer := newUIPage(m.width, m.height)
	if !m.ext.searching {
		footer.shortcuts(m.extensionsActions(), "")
	}
	if m.ext.searching {
		footer.Hint = "Type filter · ↵ list · ⎋ clear/back"
	} else {
		footer.Hint = "↑↓/jk select · Tab/1-5 category · " + tabHint + " · / filter · ? help"
	}
	footerLines := len(footer.shortcutBar().Lines)
	bodyH = max(1, m.height-top-footerLines-1)
	innerW = max(1, max(1, m.width)-2)
	layout := resolveUIColumnLayout(m.width, bodyH, extColumnsSpec())
	split = layout.Split
	if split {
		leftW = layout.LeftWidth
		rightW = layout.RightWidth
	} else {
		leftW = innerW
	}
	return top, bodyH, innerW, leftW, rightW, split
}

func (m *harborModel) ensureExtCursorVisible(bodyH int) {
	entries, count, vTop := m.extBuildEntries()
	if count == 0 || bodyH <= 0 {
		m.ext.listScroll = 0
		return
	}
	cursor := max(0, min(m.ext.cursor, count-1))
	m.ext.cursor = cursor
	maxScroll := max(0, vTop-bodyH)
	m.ext.listScroll = clampScroll(m.ext.listScroll, 0, maxScroll)

	var itemTop, itemBottom, preferredTop int
	found := false
	for _, e := range entries {
		if !e.isHeader && e.index == cursor {
			h := e.height()
			itemTop = e.top
			itemBottom = e.top + h
			preferredTop = itemTop
			if e.first && bodyH >= h+1 {
				preferredTop = max(0, itemTop-1)
			}
			found = true
			break
		}
	}
	if !found {
		return
	}
	if itemTop >= m.ext.listScroll && itemBottom <= m.ext.listScroll+bodyH {
		return
	}
	if itemTop < m.ext.listScroll {
		m.ext.listScroll = preferredTop
	} else if itemBottom > m.ext.listScroll+bodyH {
		m.ext.listScroll = itemBottom - bodyH
		if m.ext.listScroll > preferredTop && preferredTop+bodyH >= itemBottom {
			m.ext.listScroll = preferredTop
		}
	}
	m.ext.listScroll = clampScroll(m.ext.listScroll, 0, maxScroll)
}

func (m harborModel) extCategoryCount(cat extensionCategory) (int, bool) {
	key := m.ext.scope.scopeKey()
	switch cat {
	case extCatSkills:
		if c, ok := m.ext.skillsCache[key]; ok {
			return len(c.snapshot.Skills), true
		}
		if m.ext.skills != nil && m.ext.skills.Scope.scopeKey() == key {
			return len(m.ext.skills.Skills), true
		}
	case extCatHooks:
		if c, ok := m.ext.hooksCache[key]; ok {
			return len(c.snapshot.Bridges) + len(c.snapshot.ClientHooks) + len(c.snapshot.WorkspaceHooks), true
		}
		if m.ext.hooks != nil && m.ext.hooks.Scope.scopeKey() == key {
			return len(m.ext.hooks.Bridges) + len(m.ext.hooks.ClientHooks) + len(m.ext.hooks.WorkspaceHooks), true
		}
	case extCatMCP:
		if c, ok := m.ext.mcpCache[key]; ok {
			return len(c.snapshot.Servers), true
		}
		if m.ext.mcp != nil && m.ext.mcp.Scope.scopeKey() == key {
			return len(m.ext.mcp.Servers), true
		}
	case extCatPlugins:
		if c, ok := m.ext.pluginsCache[key]; ok {
			return len(c.snapshot.Plugins), true
		}
		if m.ext.plugins != nil && m.ext.plugins.Scope.scopeKey() == key {
			return len(m.ext.plugins.Plugins), true
		}
	case extCatRules:
		if c, ok := m.ext.rulesCache[key]; ok {
			return len(c.snapshot.Entries), true
		}
	}
	return 0, false
}

// --- Header, Scope Bar, Category Bar ---

func (m harborModel) extensionsTitle() string {
	if len(m.profiles) > 1 && m.ext.scope.Binding != nil {
		return "⚓ Harbor · " + m.profileShortLabel(m.ext.scope.Binding)
	}
	return "⚓ Harbor"
}

func (m harborModel) renderExtScopeBar(p *uiPage) {
	if m.ext.scope.EnvKind == extEnvClaude {
		// A Claude user binding has no project overlay or project hit target.
		value := cleanUI(m.extScopeEnvLabel(m.ext.scope, p.Width < 90))
		value = ansi.Truncate(value, max(8, p.Width-28), "…")
		env := "Env: ‹ " + value + " ›"
		p.hit("ext:env", 1, len(p.Lines), ansi.StringWidth(env), 1)
		p.line(paint(fg("brand").Bold(true), env) + paint(fg("muted"), "   Scope: User"))
		return
	}
	y := len(p.Lines)
	maxW := max(1, p.Width-2)
	wide := p.Width >= 90

	if wide {
		envValue := m.extScopeEnvLabel(m.ext.scope, false)
		projectValue := m.extScopeProjectLabel(m.ext.scope.ProjectDir, false)
		scopes := m.extAvailableScopes()
		envChoices := make([]string, 0, len(scopes))
		for _, scope := range scopes {
			envChoices = append(envChoices, m.extScopeEnvLabel(scope, false))
		}
		dirs := m.extKnownProjectDirs()
		projectChoices := []string{m.extScopeProjectLabel("", false)}
		for _, dir := range dirs {
			projectChoices = append(projectChoices, m.extScopeProjectLabel(dir, false))
		}

		envLabel, projectLabel, gap := "Env: ", "Project: ", "   "
		envLeft, envRight := renderStepperButtons(false, fg("brand"))
		projectLeft, projectRight := renderStepperButtons(false, fg("section"))
		chromeW := ansi.StringWidth(envLabel + projectLabel + gap + envLeft + envRight + projectLeft + projectRight)
		valueBudget := maxW - chromeW
		projectW := stepperValueWidth(projectValue, projectChoices)
		envW := min(stepperValueWidth(envValue, envChoices), valueBudget-min(projectW, valueBudget/2))
		projectW = min(projectW, valueBudget-envW)

		render := func(id, label, value, left, right string, x, width int, enabled bool, style lipgloss.Style) string {
			if m.extHoveredPrefix(id) {
				style = style.Underline(true)
			}
			labelW := ansi.StringWidth(label)
			p.hit(id, x, y, labelW, 1)
			stepperID := id
			if !enabled {
				stepperID = ""
				left = strings.Repeat(" ", ansi.StringWidth(left))
				right = strings.Repeat(" ", ansi.StringWidth(right))
				p.hit(id, x+labelW, y, ansi.StringWidth(left+right)+width, 1)
			}
			return paint(fg("muted"), label) + p.stepperValue(stepperID, x+labelW, y, width, value, left, right, style)
		}

		env := render("ext:env", envLabel, envValue, envLeft, envRight, 1, envW, len(scopes) > 1, fg("text").Bold(true))
		projectStyle := fg("value")
		if m.ext.scope.ProjectDir != "" {
			projectStyle = fg("text")
		}
		xProject := 1 + ansi.StringWidth(env+gap)
		project := render("ext:project", projectLabel, projectValue, projectLeft, projectRight, xProject, projectW, len(dirs) > 0, projectStyle)
		line := env + gap + project
		hint := "(e env · w dir)"
		if remaining := maxW - ansi.StringWidth(line+hint); remaining >= 2 {
			line += strings.Repeat(" ", remaining) + paint(fg("muted"), hint)
		}
		p.line(line)
		return
	}

	// Narrow (< 90 cols): compact 1-line "Env: Codex·Default · Dir: repo"
	envVal := cleanUI(m.extScopeEnvLabel(m.ext.scope, true))
	projVal := cleanUI(m.extScopeProjectLabel(m.ext.scope.ProjectDir, true))
	envBudget := max(8, maxW/2-5)
	envVal = ansi.Truncate(envVal, envBudget, "…")
	envPlain := "Env: " + envVal
	sepPlain := " · "
	dirPrefix := "Dir: "
	dirBudget := max(4, maxW-ansi.StringWidth(envPlain)-ansi.StringWidth(sepPlain)-ansi.StringWidth(dirPrefix))
	projVal = ansi.Truncate(projVal, dirBudget, "…")
	dirPlain := dirPrefix + projVal

	line := paint(fg("muted"), "Env: ") + paint(fg("brand").Bold(true), envVal) +
		paint(fg("muted"), sepPlain+dirPrefix) + paint(fg("value"), projVal)
	p.line(line)
	wEnv := ansi.StringWidth(envPlain)
	p.hit("ext:env", 1, y, min(wEnv, maxW), 1)
	xDir := 1 + wEnv + ansi.StringWidth(sepPlain)
	if xDir < 1+maxW {
		p.hit("ext:project", xDir, y, min(ansi.StringWidth(dirPlain), max(0, 1+maxW-xDir)), 1)
	}
}

func (m harborModel) renderExtCategoryBar(p *uiPage) {
	y := len(p.Lines)
	maxW := max(1, p.Width-2)
	wide := p.Width >= 90
	active := m.activeExtCategory()

	type catSeg struct {
		cat   extensionCategory
		text  string
		style lipgloss.Style
	}
	buildSegs := func(mode int) ([]catSeg, string) {
		gap := "  "
		if mode > 0 {
			gap = " "
		}
		segs := make([]catSeg, 0, len(allExtensionCategories))
		for _, c := range allExtensionCategories {
			label := c.Label()
			if mode > 0 {
				label = c.ShortLabel()
			}
			text := fmt.Sprintf("%d %s", c.Number(), label)
			switch mode {
			case 2:
				text = label
			case 3:
				text = fmt.Sprintf("%d %c", c.Number(), label[0])
			}
			if mode == 0 {
				if cnt, ok := m.extCategoryCount(c); ok {
					text = fmt.Sprintf("%d %s %d", c.Number(), label, cnt)
				}
			}
			if c == active {
				text = "[" + text + "]"
			}
			st := fg("muted")
			if c == active {
				st = fg("brand").Bold(true)
			} else if m.extHovered("ext:cat:" + string(c)) {
				st = fg("text").Underline(true)
			}
			segs = append(segs, catSeg{cat: c, text: text, style: st})
		}
		return segs, gap
	}

	mode := 1
	if wide {
		mode = 0
	}
	segs, gap := buildSegs(mode)
	totalW := func(ss []catSeg, g string) int {
		w := 0
		for i, s := range ss {
			if i > 0 {
				w += ansi.StringWidth(g)
			}
			w += ansi.StringWidth(s.text)
		}
		return w
	}
	if totalW(segs, gap) > maxW && mode == 0 {
		mode = 1
		segs, gap = buildSegs(1)
	}
	if totalW(segs, gap) > maxW {
		segs, gap = buildSegs(2)
	}
	if totalW(segs, gap) > maxW {
		segs, gap = buildSegs(3)
	}

	var b strings.Builder
	x := 1
	for i, s := range segs {
		if i > 0 {
			b.WriteString(gap)
			x += ansi.StringWidth(gap)
		}
		w := ansi.StringWidth(s.text)
		b.WriteString(paint(s.style, s.text))
		if x < 1+maxW {
			p.hit("ext:cat:"+string(s.cat), x, y, min(w, max(0, 1+maxW-x)), 1)
		}
		x += w
	}
	if wide {
		hint := "(Tab / 1-5)"
		used := totalW(segs, gap)
		if used+2+ansi.StringWidth(hint) <= maxW {
			b.WriteString(strings.Repeat(" ", maxW-used-ansi.StringWidth(hint)))
			b.WriteString(paint(fg("muted"), hint))
		}
	}
	p.line(b.String())
}

// --- Actions & Shortcuts ---

func (m harborModel) extensionsActions() []uiAction {
	switch m.screen {
	case "extensions", "extensions-detail":
		entry, ok := m.selectedExtEntry()
		if m.screen == "extensions-detail" {
			return extDetailActions(entry, ok)
		}
		return m.extMainActions(entry, ok)
	}
	return m.extSubpageActions()
}

func (m harborModel) extSubpageActions() []uiAction {
	switch m.screen {
	case "extensions-project":
		return []uiAction{
			{ID: "ext:project-apply", Key: "enter", Label: "Apply", Primary: true},
			{ID: "ext:back", Key: "esc", Label: "Cancel"},
		}
	case "extensions-discover":
		if m.ext.discoverSearching {
			return []uiAction{
				{ID: "ext:discover-search", Key: "enter", Label: "Search", Primary: true},
				{ID: "ext:back", Key: "esc", Label: "Leave search"},
			}
		}
		actions := []uiAction{{ID: "ext:discover-focus", Key: "/", Label: "Search"}}
		if m.ext.discoverCursor < len(m.ext.discoverResults) && !m.ext.discoverResults[m.ext.discoverCursor].Installed {
			actions = append(actions, uiAction{ID: "ext:discover-install", Key: "a", Label: "Install", Primary: true})
		}
		if len(availableSkillInstallTargets(m.ext.scope)) > 1 {
			shortLabel, _, _ := m.describeSkillInstallTarget(m.ext.scope, m.ext.discoverTarget)
			actions = append(actions, uiAction{ID: "ext:discover-dest", Key: "g", Label: "Target: " + shortLabel})
		}
		return append(actions, uiAction{ID: "ext:back", Key: "esc", Label: "Back"})

	case "extensions-plugin-discover":
		if m.ext.pluginCatalogSearching {
			return []uiAction{
				{ID: "ext:pcat-blur", Key: "enter", Label: "List", Primary: true},
				{ID: "ext:back", Key: "esc", Label: "Clear/Leave"},
			}
		}
		actions := []uiAction{{ID: "ext:pcat-focus", Key: "/", Label: "Filter"}}
		if items := m.filteredPluginCatalog(); len(items) > 0 {
			sel := items[min(max(0, m.ext.pluginCatalogCursor), len(items)-1)]
			if !sel.Installed {
				actions = append(actions, uiAction{ID: "ext:pcat-install", Key: "a", Label: "Install", Primary: true})
			}
		}
		actions = append(actions,
			uiAction{ID: "ext:pcat-market", Key: "m", Label: "Marketplace"},
			uiAction{ID: "ext:pcat-refresh", Key: "r", Label: "Refresh"},
			uiAction{ID: "ext:back", Key: "esc", Label: "Back"},
		)
		return actions

	case "extensions-marketplaces":
		switch m.ext.scope.EnvKind {
		case extEnvClaude:
			return []uiAction{{ID: "ext:mkt-add", Key: "a", Label: "Add local source", Primary: true}, {ID: "ext:mkt-refresh", Key: "r", Label: "Refresh"}, {ID: "ext:back", Key: "esc", Label: "Back"}}
		case extEnvAGY:
			return []uiAction{
				{ID: "ext:mkt-validate", Key: "v", Label: "Validate", Primary: true},
				{ID: "ext:mkt-link", Key: "L", Label: "Link"},
				{ID: "ext:mkt-refresh", Key: "r", Label: "Refresh"},
				{ID: "ext:back", Key: "esc", Label: "Back"},
			}
		case extEnvCodex:
			actions := []uiAction{{ID: "ext:mkt-add", Key: "a", Label: "Add source", Primary: true}}
			if items := m.currentMarketplaces(); len(items) > 0 {
				sel := items[min(max(0, m.ext.marketplacesCursor), len(items)-1)]
				if !sel.ReadOnly() {
					actions = append(actions,
						uiAction{ID: "ext:mkt-upgrade", Key: "u", Label: "Upgrade"},
						uiAction{ID: "ext:mkt-remove", Key: "x", Label: "Remove"},
					)
				}
			}
			actions = append(actions,
				uiAction{ID: "ext:mkt-refresh", Key: "r", Label: "Refresh"},
				uiAction{ID: "ext:back", Key: "esc", Label: "Back"},
			)
			return actions
		default:
			return []uiAction{
				{ID: "ext:mkt-refresh", Key: "r", Label: "Refresh"},
				{ID: "ext:back", Key: "esc", Label: "Back"},
			}
		}

	case "extensions-herdr-notif":
		return []uiAction{
			{ID: "ext:notif-cycle", Key: "space", Label: "Cycle"},
			{ID: "ext:notif-save", Key: "enter", Label: "Save", Primary: true},
			{ID: "ext:back", Key: "esc", Label: "Cancel"},
		}

	case "extensions-hook-template":
		actions := []uiAction{
			{ID: "ext:hook-tpl-install", Key: "enter", Label: "Install template", Primary: true},
		}
		if m.ext.scope.ProjectDir != "" {
			destLabel := "Dest: Global"
			if m.ext.hookTemplateToProject {
				destLabel = "Dest: Project"
			}
			actions = append(actions, uiAction{ID: "ext:hook-tpl-dest", Key: "t", Label: destLabel})
		}
		actions = append(actions,
			uiAction{ID: "ext:ws-hook-open", Key: "w", Label: "Workspace hook"},
			uiAction{ID: "ext:back", Key: "esc", Label: "Cancel"},
		)
		return actions

	case "extensions-workspace-hook-add":
		return []uiAction{
			{ID: "ext:ws-hook-save", Key: "ctrl+s", Label: "Save hook", Primary: true},
			{ID: "ext:back", Key: "esc", Label: "Cancel"},
		}

	case "extensions-mcp-verify":
		return []uiAction{
			{ID: "ext:mcp-verified", Key: "enter", Label: "Mark verified", Primary: true},
			{ID: "ext:back", Key: "esc", Label: "Back"},
		}
	case "extensions-mcp-presets":
		return []uiAction{{ID: "ext:mcp-preset-open", Key: "enter", Label: "Continue", Primary: true}, {ID: "ext:back", Key: "esc", Label: "Back"}}
	case "extensions-mcp-preset-confirm":
		return m.extensionsMCPPresetActions()
	case "extensions-mcp-add":
		return []uiAction{
			{ID: "ext:mcp-add-save", Key: "enter", Label: "Save", Primary: true},
			{ID: "ext:back", Key: "esc", Label: "Cancel"},
		}

	case "extensions-mcp-copy":
		if m.ext.mcpCopyPlan != nil {
			return []uiAction{
				{ID: "ext:mcp-copy-exec", Key: "y", Label: "Confirm copy", Primary: true},
				{ID: "ext:back", Key: "esc", Label: "Cancel"},
			}
		}
		return []uiAction{
			{ID: "ext:mcp-copy-plan", Key: "enter", Label: "Preview copy", Primary: true},
			{ID: "ext:back", Key: "esc", Label: "Cancel"},
		}

	case "extensions-plugin-sync":
		if m.ext.pluginSyncResult != nil {
			return []uiAction{
				{ID: "ext:back", Key: "enter", Label: "Done", Primary: true},
			}
		}
		if m.ext.pluginSyncPlan != nil {
			actions := []uiAction{}
			if len(m.ext.pluginSyncPlan.MarketplacesToAdd) > 0 || len(m.ext.pluginSyncPlan.PluginsToInstall) > 0 {
				actions = append(actions, uiAction{ID: "ext:psync-exec", Key: "y", Label: "Sync now", Primary: true})
			}
			return append(actions, uiAction{ID: "ext:back", Key: "esc", Label: "Cancel"})
		}
		return []uiAction{
			{ID: "ext:psync-plan", Key: "enter", Label: "Preview diff", Primary: true},
			{ID: "ext:back", Key: "esc", Label: "Cancel"},
		}

	case "extensions-add":
		confirmLabel := "Install"
		switch m.ext.addKind {
		case "marketplace":
			confirmLabel = "Add source"
		case "agy-validate":
			confirmLabel = "Validate"
		case "agy-link":
			confirmLabel = "Link"
		case "rules":
			confirmLabel = "Create"
		}
		actions := []uiAction{
			{ID: "ext:add-confirm", Key: "enter", Label: confirmLabel, Primary: true},
		}
		if (m.ext.addKind == "" || m.ext.addKind == "skill") && len(availableSkillInstallTargets(m.ext.scope)) > 1 {
			shortLabel, _, _ := m.describeSkillInstallTarget(m.ext.scope, m.ext.addTarget)
			actions = append(actions, uiAction{ID: "ext:add-dest", Key: "tab", Label: "Target: " + shortLabel})
		}
		if m.ext.addKind == "rules" && len(m.ext.rulesTargets) > 1 {
			actions = append(actions, uiAction{ID: "ext:rules-target", Key: "tab", Label: "Change target"})
		}
		return append(actions, uiAction{ID: "ext:back", Key: "esc", Label: "Cancel"})

	case "extensions-remove-confirm":
		return []uiAction{
			{ID: "ext:remove-confirm", Key: "y", Label: "Confirm remove"},
			{ID: "ext:back", Key: "esc", Label: "Cancel"},
		}
	}

	return nil
}

func extDetailActions(entry extListEntry, ok bool) []uiAction {
	out := []uiAction{}
	if ok {
		switch entry.kind {
		case "skill":
			if entry.skill != nil {
				if entry.skill.Toggleable {
					out = append(out, uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"})
				}
				if entry.skill.Shareable {
					out = append(out, uiAction{ID: "ext:share", Key: "s", Label: "Share"})
				}
				if entry.skill.IsBuiltIn || entry.skill.Updatable {
					out = append(out, uiAction{ID: "ext:update", Key: "u", Label: "Update"})
				}
			}
		case "bridge":
			if entry.bridge.ID == hookBridgeIDHerdrNotifications {
				out = append(out, uiAction{ID: "ext:toggle", Key: "space", Label: "Cycle toast"})
			} else if entry.bridge.Fixable {
				out = append(out, uiAction{ID: "ext:fix", Key: "f", Label: "Fix"})
			}
		case "client-hook":
			if entry.clientHook.Toggleable && !entry.clientHook.ReadOnly {
				out = append(out, uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"})
			}
			out = append(out, uiAction{ID: "ext:test", Key: "t", Label: "Dry-run"})
		case "ws-hook":
			out = append(out,
				uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"},
				uiAction{ID: "ext:test", Key: "t", Label: "Test"},
			)
		case "mcp":
			if entry.mcp.Toggleable && !entry.mcp.ReadOnly {
				out = append(out, uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"})
			}
			out = append(out, uiAction{ID: "ext:test", Key: "t", Label: "Probe"})
		case "plugin":
			if entry.plugin.Toggleable {
				out = append(out, uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"})
			}
		case "rule":
			out = append(out, uiAction{ID: "ext:editor", Key: "E", Label: "$EDITOR"})
		}
	}
	return append(out, uiAction{ID: "ext:back", Key: "esc", Label: "Back"})

}

func (m harborModel) extMainActions(entry extListEntry, hasSel bool) []uiAction {
	cat := m.activeExtCategory()
	switch cat {
	case extCatRules:
		var actions []uiAction
		if hasSel {
			actions = append(actions,
				uiAction{ID: "ext:detail", Key: "enter", Label: "Details", Primary: true},
				uiAction{ID: "ext:editor", Key: "E", Label: "$EDITOR"},
			)
		}
		if m.ext.rules != nil && len(m.ext.rules.Targets) > 0 {
			actions = append(actions, uiAction{ID: "ext:add", Key: "a", Label: "Create"})
		}
		return append(actions,
			uiAction{ID: "ext:env", Key: "e", Label: "Env"},
			uiAction{ID: "ext:project", Key: "w", Label: "Dir"},
			uiAction{ID: "ext:refresh", Key: "r", Label: "Refresh"},
		)

	case extCatSkills:
		actions := []uiAction{}
		if hasSel && entry.isFold {
			lbl := "Expand"
			if entry.foldExpanded {
				lbl = "Collapse"
			}
			actions = append(actions, uiAction{ID: "ext:detail", Key: "enter", Label: lbl, Primary: true})
		} else if hasSel && entry.skill != nil {
			actions = append(actions, uiAction{ID: "ext:detail", Key: "enter", Label: "Details", Primary: true})
			if entry.skill.Toggleable {
				actions = append(actions, uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"})
			}
			if entry.skill.Shareable {
				actions = append(actions, uiAction{ID: "ext:share", Key: "s", Label: "Share"})
			}
			if entry.parentFoldKey != "" {
				actions = append(actions, uiAction{ID: "ext:collapse", Key: "z", Label: "Collapse"})
			}
		}
		actions = append(actions,
			uiAction{ID: "ext:discover", Key: "d", Label: "Discover"},
			uiAction{ID: "ext:add", Key: "a", Label: "Add"},
		)
		if hasSel && entry.skill != nil && (entry.skill.IsBuiltIn || entry.skill.Updatable) {
			lbl := "Update"
			if entry.skill.IsBuiltIn {
				lbl = "Sync"
			}
			actions = append(actions, uiAction{ID: "ext:update", Key: "u", Label: lbl})
		}
		if hasSel && entry.skill != nil && entry.skill.Removable {
			actions = append(actions, uiAction{ID: "ext:remove", Key: "x", Label: "Remove"})
		}
		actions = append(actions,
			uiAction{ID: "ext:env", Key: "e", Label: "Env"},
			uiAction{ID: "ext:project", Key: "w", Label: "Dir"},
			uiAction{ID: "ext:refresh", Key: "r", Label: "Refresh"},
		)
		return actions

	case extCatHooks:
		actions := []uiAction{}
		if hasSel {
			switch entry.kind {
			case "bridge":
				if entry.bridge.ID == hookBridgeIDHerdrNotifications {
					actions = append(actions,
						uiAction{ID: "ext:detail", Key: "enter", Label: "Configure", Primary: true},
						uiAction{ID: "ext:toggle", Key: "space", Label: "Cycle toast"},
					)
				} else {
					actions = append(actions, uiAction{ID: "ext:detail", Key: "enter", Label: "Details", Primary: true})
					if entry.bridge.Fixable {
						actions = append(actions, uiAction{ID: "ext:fix", Key: "f", Label: "Fix"})
					}
				}
			case "client-hook":
				actions = append(actions, uiAction{ID: "ext:detail", Key: "enter", Label: "Details", Primary: true})
				if entry.clientHook.Toggleable && !entry.clientHook.ReadOnly {
					actions = append(actions, uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"})
				}
				actions = append(actions, uiAction{ID: "ext:test", Key: "t", Label: "Dry-run"})
			case "ws-hook":
				actions = append(actions,
					uiAction{ID: "ext:detail", Key: "enter", Label: "Details", Primary: true},
					uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"},
					uiAction{ID: "ext:test", Key: "t", Label: "Test"},
				)
			}
		}
		actions = append(actions,
			uiAction{ID: "ext:add", Key: "a", Label: "Add"},
			uiAction{ID: "ext:ws-hook-open", Key: "A", Label: "WS hook"},
		)
		if hasSel && ((entry.kind == "client-hook" && !entry.clientHook.ReadOnly) || entry.kind == "ws-hook") {
			actions = append(actions, uiAction{ID: "ext:remove", Key: "x", Label: "Remove"})
		}
		hideEditor := hasSel && ((entry.kind == "bridge" && entry.bridge.ID == hookBridgeIDHerdrNotifications) || (entry.kind == "client-hook" && entry.clientHook.ReadOnly))
		if !hideEditor {
			actions = append(actions, uiAction{ID: "ext:editor", Key: "E", Label: "$EDITOR"})
		}
		actions = append(actions,
			uiAction{ID: "ext:env", Key: "e", Label: "Env"},
			uiAction{ID: "ext:project", Key: "w", Label: "Dir"},
			uiAction{ID: "ext:refresh", Key: "r", Label: "Refresh"},
		)
		return actions

	case extCatMCP:
		actions := []uiAction{}
		if hasSel {
			actions = append(actions, uiAction{ID: "ext:detail", Key: "enter", Label: "Details", Primary: true})
			if entry.mcp.Toggleable && !entry.mcp.ReadOnly {
				actions = append(actions, uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"})
			}
			actions = append(actions, uiAction{ID: "ext:test", Key: "t", Label: "Probe"})
			if entry.mcp.Enabled && mcpPresetForItem(*entry.mcp) != mcpPresetCustom {
				actions = append(actions, uiAction{ID: "ext:mcp-verify", Key: "v", Label: "Verify"})
			}
		}
		actions = append(actions, uiAction{ID: "ext:add", Key: "a", Label: "Add"})
		if hasSel {
			if !isOpenAIComputerUseMCP(*entry.mcp) {
				actions = append(actions, uiAction{ID: "ext:mcp-copy", Key: "y", Label: "Copy Env"})
			}
			if !entry.mcp.ReadOnly {
				actions = append(actions, uiAction{ID: "ext:remove", Key: "x", Label: "Remove"})
			}
		}
		if !hasSel || !entry.mcp.ReadOnly {
			actions = append(actions, uiAction{ID: "ext:editor", Key: "E", Label: "$EDITOR"})
		}
		actions = append(actions,
			uiAction{ID: "ext:env", Key: "e", Label: "Env"},
			uiAction{ID: "ext:project", Key: "w", Label: "Dir"},
			uiAction{ID: "ext:refresh", Key: "r", Label: "Refresh"},
		)
		return actions

	case extCatPlugins:
		actions := []uiAction{}
		if hasSel {
			actions = append(actions, uiAction{ID: "ext:detail", Key: "enter", Label: "Details", Primary: true})
			if entry.plugin.Toggleable {
				actions = append(actions, uiAction{ID: "ext:toggle", Key: "space", Label: "Toggle"})
			}
		}
		actions = append(actions,
			uiAction{ID: "ext:plugin-discover", Key: "d", Label: "Discover"},
			uiAction{ID: "ext:marketplaces", Key: "m", Label: "Marketplaces"},
			uiAction{ID: "ext:add", Key: "a", Label: "Add"},
		)
		if m.ext.scope.EnvKind == extEnvCodex && len(m.extCodexProfiles()) > 1 {
			actions = append(actions, uiAction{ID: "ext:plugin-sync", Key: "y", Label: "Sync Profile"})
		}
		if hasSel && entry.plugin.Installed && (entry.plugin.Client != claudeClient || entry.plugin.Toggleable) {
			actions = append(actions, uiAction{ID: "ext:remove", Key: "x", Label: "Remove"})
		}
		actions = append(actions,
			uiAction{ID: "ext:env", Key: "e", Label: "Env"},
			uiAction{ID: "ext:refresh", Key: "r", Label: "Refresh"},
		)
		if m.ext.scope.EnvKind != extEnvClaude {
			actions = append(actions, uiAction{ID: "ext:project", Key: "w", Label: "Dir"})
		}
		return actions
	}
	return nil
}

// --- Page Rendering ---

type extPickerViewport struct {
	scroll     int
	freeScroll bool
}

func (vp *extPickerViewport) syncCursor(cursor, total, maxScroll int) {
	vp.freeScroll = false
	if total <= 0 || maxScroll <= 0 {
		vp.scroll = 0
		return
	}
	capacity := max(1, total-maxScroll)
	cursor = max(0, min(cursor, total-1))
	scroll := clampScroll(vp.scroll, 0, maxScroll)
	if cursor < scroll {
		scroll = cursor
	} else if cursor >= scroll+capacity {
		scroll = cursor - capacity + 1
	}
	vp.scroll = clampScroll(scroll, 0, maxScroll)
}

func (vp *extPickerViewport) pinFromListStart(start int) {
	vp.scroll = max(0, start)
	vp.freeScroll = false
}

func (vp *extPickerViewport) wheelFromPage(p uiPageState, delta int) {
	if next := clampScroll(p.ListStart, delta, p.MaxScroll); next != p.ListStart {
		vp.scroll, vp.freeScroll = next, true
	}
}

func (m harborModel) extPickerListSpec(items []uiListItem, cursor int, vp extPickerViewport, height int, emptyText string) uiListSpec {
	winCursor := cursor
	windowFn := m.listWindowStart
	if len(items) > 0 {
		s := vp.scroll
		if vp.freeScroll {
			winCursor = max(0, min(s, len(items)-1))
			windowFn = func(_, _ int) (int, bool) { return s, true }
		} else if s > 0 {
			windowFn = func(_, _ int) (int, bool) { return s, true }
		}
	}
	return uiListSpec{
		Items:         items,
		Height:        height,
		Cursor:        winCursor,
		EmptyText:     emptyText,
		WindowStartFn: windowFn,
		Pointer:       m.mousePosition,
	}
}

func (m harborModel) renderExtPickerList(p *uiPage, footerBar uiPage, height int, items []uiListItem, cursor int, vp extPickerViewport, listH int, emptyText string) uiPage {
	p.list(m.extPickerListSpec(items, cursor, vp, listH, emptyText))
	listMaxScroll := p.MaxScroll
	out := p.dockFooter(footerBar, height, 0)
	out.MaxScroll = max(out.MaxScroll, listMaxScroll)
	out.ListStart = p.ListStart
	return out
}

func sanitizeExtLineASCII(s string) string {
	s = chromeText(s)
	hasNonASCII := false
	for i := 0; i < len(s); i++ {
		if s[i] > 127 {
			hasNonASCII = true
			break
		}
	}
	if !hasNonASCII {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r <= 127 {
			b.WriteRune(r)
			continue
		}
		w := ansi.StringWidth(string(r))
		for range max(0, w) {
			b.WriteByte('?')
		}
	}
	return b.String()
}

func sanitizeExtPageASCII(p uiPage) uiPage {
	if !asciiUI() {
		return p
	}
	for i, ln := range p.Lines {
		p.Lines[i] = sanitizeExtLineASCII(ln)
	}
	p.Hint = sanitizeExtLineASCII(p.Hint)
	return p
}

func (m harborModel) extensionsPage() (uiPage, bool) {
	p, ok := m.extensionsPageRaw()
	if !ok {
		return uiPage{}, false
	}
	return sanitizeExtPageASCII(p), true
}

func (m harborModel) extensionsPageRaw() (uiPage, bool) {
	if m.screen != "extensions" && !strings.HasPrefix(m.screen, "extensions-") {
		return uiPage{}, false
	}
	if !m.ext.initialized {
		cp := m
		cp.ensureExtensionsScope()
		m = cp
	}
	switch m.screen {
	case "extensions-project":
		return m.extensionsProjectPage(), true
	case "extensions-discover":
		return m.extensionsDiscoverPage(), true
	case "extensions-plugin-discover":
		return m.extensionsPluginDiscoverPage(), true
	case "extensions-marketplaces":
		return m.extensionsMarketplacesPage(), true
	case "extensions-detail":
		return m.extensionsDetailPage(), true
	case "extensions-add":
		return m.extensionsAddPage(), true
	case "extensions-remove-confirm":
		return m.extensionsRemoveConfirmPage(), true
	case "extensions-herdr-notif":
		return m.extensionsHerdrNotifPage(), true
	case "extensions-hook-template":
		return m.extensionsHookTemplatePage(), true
	case "extensions-workspace-hook-add":
		return m.extensionsWorkspaceHookAddPage(), true
	case "extensions-mcp-verify":
		return m.extensionsMCPVerifyPage(), true
	case "extensions-mcp-presets":
		return m.extensionsMCPPresetPage(), true
	case "extensions-mcp-preset-confirm":
		return m.extensionsMCPPresetConfirmPage(), true
	case "extensions-mcp-add":
		return m.extensionsMCPAddPage(), true
	case "extensions-mcp-copy":
		return m.extensionsMCPCopyPage(), true
	case "extensions-plugin-sync":
		return m.extensionsPluginSyncPage(), true
	}

	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), m.extensionsTitle()))
	p.tabs("extensions", m.uiHover, m.uiFocus)
	m.renderExtScopeBar(&p)
	m.renderExtCategoryBar(&p)

	cat := m.activeExtCategory()
	placeholder := "Filter installed skills"
	switch cat {
	case extCatHooks:
		placeholder = "Filter hooks"
	case extCatMCP:
		placeholder = "Filter MCP servers"
	case extCatPlugins:
		placeholder = "Filter installed plugins"
	case extCatRules:
		placeholder = "Filter rules and agents"
	}
	if m.extMainShowsSearch() {
		p.search(m.ext.filter, placeholder, m.ext.searching, m.input)
	}

	entries, flatCount, vTop := m.extBuildEntries()
	entry, hasSelection := m.extEntryAtCursor(entries, flatCount)
	footer := newUIPage(m.width, m.height)
	if !m.ext.searching {
		footer.shortcuts(m.extMainActions(entry, hasSelection), "")
	}
	if m.ext.searching {
		footer.Hint = "Type filter · ↵ list · ⎋ clear/back"
	} else {
		footer.Hint = "↑↓/jk select · Tab/1-5 category · " + tabHint + " · / filter · ? help"
	}
	footerBar := footer.shortcutBar()
	top := len(p.Lines)
	// Reserve 1 line for notice/status strip below the body.
	bodyH := max(1, m.height-top-len(footerBar.Lines)-1)

	layout := resolveUIColumnLayout(p.Width, bodyH, extColumnsSpec())
	hasSnap := m.currentCategoryHasSnapshot()

	listMax := max(0, vTop-bodyH)
	listStart := clampScroll(m.ext.listScroll, 0, listMax)
	if layout.Split && flatCount > 0 {
		left, right := layout.newPanes()
		lineW := layout.LeftWidth
		if listMax > 0 {
			lineW = max(1, layout.LeftWidth-3)
		}
		m.renderExtMainList(&left, entries, flatCount, lineW, hasSnap, cat, top, listStart, bodyH)
		if listMax > 0 {
			ellipsis := uiColumnEllipsis()
			for i, line := range left.Lines {
				row := ansi.Truncate(line, lineW, ellipsis)
				row += strings.Repeat(" ", max(0, lineW-ansi.StringWidth(row)))
				glyph, role := uiColumnScrollGlyph(i, bodyH, vTop, listStart)
				left.Lines[i] = row + " " + paint(fg(role), glyph) + " "
			}
		}
		m.renderExtRightPreview(&right, true, entry)
		res := p.columns(left, right, uiColumnsOptions{Height: bodyH, RightScroll: m.ext.detailScroll})
		p.wheel.rightX = 1 + layout.LeftWidth + uiColumnDividerWidth
		p.wheel.detailMax = res.RightMaxScroll
		p.pointerHover = uiRect{X: 1, Y: top, W: lineW, H: bodyH}
	} else {
		narrow := layout.newSinglePane()
		lineW := uiSingleColumnTextWidth(p.Width, listMax > 0)
		m.renderExtMainList(&narrow, entries, flatCount, lineW, hasSnap, cat, top, listStart, bodyH)
		res := p.singleColumn(narrow, uiSingleColumnOptions{Height: bodyH, UseScroll: true, Scroll: m.ext.listScroll})
		if listMax > 0 {
			p.scrollRail(top, bodyH, vTop, listStart)
		} else {
			listStart, listMax = res.Start, res.MaxScroll
		}
		p.pointerHover = uiRect{X: 1, Y: top, W: lineW, H: bodyH}
	}

	notice, noticeRole := m.extStatusStrip()
	p.line(paint(fg(noticeRole), ansi.Truncate(cleanUI(notice), max(1, p.Width-2), "…")))
	out := p.dockFooter(footerBar, m.height, 0)
	out.ListStart, out.MaxScroll = listStart, listMax
	return out, true
}

func (m harborModel) renderExtMainList(pane *uiPage, entries []extListEntry, flatCount, lineW int, hasSnap bool, cat extensionCategory, top, start, height int) {
	if m.ext.loading && !hasSnap {
		pane.emptyState(fmt.Sprintf("Loading %s…", cat.Label()))
		return
	}
	if m.ext.err != "" && !hasSnap {
		for _, r := range strings.Split(ansi.Wrap(cleanUI(m.ext.err), max(1, lineW), ""), "\n") {
			pane.line(paint(fg("warn"), r))
		}
		return
	}
	cursor := 0
	if flatCount > 0 {
		cursor = max(0, min(m.ext.cursor, flatCount-1))
	}
	bandPage := newUIPage(lineW+2, 4)
	for _, e := range entries {
		y := e.top - start
		if y >= height {
			break
		}
		rows := e.height()
		if y+rows <= 0 {
			continue
		}
		if e.isHeader {
			bandPage.Lines = nil
			bandPage.groupBand(e.title, e.meta)
			pane.line(bandPage.Lines[0])
			continue
		}
		id := "ext-fold:" + e.foldKey
		if !e.isFold {
			id = fmt.Sprintf("ext-row:%d", e.index)
		}
		hit := uiRect{ID: id, X: 1, Y: top + max(0, y), W: lineW, H: min(height, y+rows) - max(0, y)}
		row := m.extRowStyle(id, e.index == cursor && !m.ext.searching, false)
		if pos := m.mousePosition; pos != nil {
			row.hovered = hit.contains(pos.X, pos.Y)
		}
		if e.isFold {
			pane.line(m.renderExtFoldRow(e, row, lineW))
		} else {
			line1, line2 := m.renderExtListRow(e, row, lineW)
			if y >= 0 {
				pane.line(line1)
			}
			if y+1 < height {
				pane.line(line2)
			}
		}
		pane.hit(id, hit.X, hit.Y-top, hit.W, hit.H)
	}

	if flatCount == 0 {
		if cat == extCatRules {
			extPreviewWrapped(pane, lineW, "muted", m.extEmptyMessage())
			return
		}
		pane.emptyState(m.extEmptyMessage())
	}
}

func (m harborModel) currentCategoryHasSnapshot() bool {
	switch m.activeExtCategory() {
	case extCatSkills:
		return m.ext.skills != nil
	case extCatHooks:
		return m.ext.hooks != nil
	case extCatMCP:
		return m.ext.mcp != nil
	case extCatPlugins:
		return m.ext.plugins != nil
	case extCatRules:
		return m.ext.rules != nil
	}
	return false
}

func (m harborModel) extEmptyMessage() string {
	if m.activeExtCategory() == extCatRules && m.ext.scope.EnvKind == extEnvShared && m.ext.scope.ProjectDir == "" {
		return "Press w to choose a project, or e to switch environments for personal rules and custom agents."
	}
	if strings.TrimSpace(m.ext.filter) != "" {
		return fmt.Sprintf("No matching %s.", m.activeExtCategory().Label())
	}
	switch m.activeExtCategory() {
	case extCatSkills:
		return "No installed Skills. Press d to discover or a to add."
	case extCatHooks:
		return "No hooks configured for this scope. Press a to add."
	case extCatMCP:
		if m.ext.scope.EnvKind == extEnvCodex {
			return "Add Browser, Computer Use, or a custom MCP server."
		}
		return "No MCP servers configured. Press a to add."
	case extCatPlugins:
		if m.ext.scope.EnvKind == extEnvShared {
			return "No project plugins in .agents/plugins. Press e to switch to a client Profile."
		}
		return "No plugins installed. Press d to discover or a to add."
	case extCatRules:
		return "No rules or custom agents found."
	}
	return "Nothing found."
}

func (m harborModel) extStatusStrip() (string, string) {
	if m.ext.busyText != "" {
		return "⏳ " + m.ext.busyText, "brand"
	}
	if m.ext.notice != "" {
		if m.ext.noticeWarn {
			return m.ext.notice, "warn"
		}
		return m.ext.notice, "value"
	}
	if m.ext.err != "" {
		return m.ext.err, "warn"
	}
	var warns []string
	switch m.activeExtCategory() {
	case extCatSkills:
		if m.ext.skills != nil {
			warns = m.ext.skills.Warnings
		}
	case extCatHooks:
		if m.ext.hooks != nil {
			warns = m.ext.hooks.Warnings
		}
	case extCatMCP:
		if m.ext.mcp != nil {
			warns = m.ext.mcp.Warnings
		}
	case extCatPlugins:
		if m.ext.plugins != nil {
			warns = m.ext.plugins.Warnings
		}
	case extCatRules:
		if m.ext.rules != nil {
			warns = m.ext.rules.Warnings
		}
	}
	if len(warns) > 0 {
		return warns[0], "muted"
	}
	if m.width < 90 && !m.ext.searching && m.ext.filter != "" {
		return "Filter: " + m.ext.filter, "value"
	}
	return "", "muted"
}

func (m harborModel) renderExtListRow(e extListEntry, row uiRowStyle, lineW int) (string, string) {
	var title, badge, badgeRole, sub string
	switch e.kind {
	case "skill":
		title, badge, badgeRole, sub = m.extSkillRowData(e.skill)
	case "bridge", "client-hook", "ws-hook":
		title, badge, badgeRole, sub = m.extHookRowData(e)
	case "mcp":
		title, badge, badgeRole, sub = m.extMCPRowData(e.mcp)
	case "plugin":
		title, badge, badgeRole, sub = m.extPluginRowData(e.plugin)
	case "rule":
		title, badge, badgeRole, sub = cleanUI(e.rule.Name), e.rule.Kind, "muted", cleanUI(e.rule.Source)
		if !e.rule.Exists {
			badge, badgeRole = "Missing", "warn"
		} else if e.rule.Priority != "" {
			badge = e.rule.Priority
		}
		if e.rule.Kind == rulesKindAgent {
			sub += " · " + cleanUI(filepath.Base(e.rule.Path))
		}
	}

	badgeW := ansi.StringWidth(badge)
	nameW := max(1, lineW-badgeW-1)
	if badge == "" {
		nameW = lineW
	}
	line1 := row.line(row.marker()+title, "text", nameW)
	if badge != "" {
		line1 += paint(row.style("value"), " ") + paint(row.style(badgeRole), badge)
	}
	line2 := row.line("  "+sub, "muted", lineW)
	return line1, line2
}

// --- Right Preview Pane Dispatcher ---

func (m harborModel) renderExtRightPreview(r *uiPage, split bool, entry extListEntry) {
	wrapW := max(1, r.Width-2)
	switch entry.kind {
	case "skill-fold":
		m.renderExtSkillFoldPreview(r, entry, wrapW)
	case "skill":
		m.renderExtSkillPreview(r, entry.skill, wrapW, split)
	case "bridge":
		m.renderExtBridgePreview(r, entry.bridge, wrapW)
	case "client-hook":
		m.renderExtClientHookPreview(r, entry.clientHook, wrapW)
	case "ws-hook":
		m.renderExtWorkspaceHookPreview(r, entry.wsHook, wrapW)
	case "mcp":
		m.renderExtMCPPreview(r, entry.mcp, wrapW)
	case "plugin":
		m.renderExtPluginPreview(r, entry.plugin, wrapW)
	case "rule":
		r.columnHeader(entry.rule.Name, false)
		extPreviewKV(r, wrapW, "Source", entry.rule.Source, "value")
		extPreviewKV(r, wrapW, "Path", entry.rule.Path, "value")
		if entry.rule.Priority != "" {
			extPreviewKV(r, wrapW, "Priority", entry.rule.Priority, "value")
		}
		r.line("")
		switch {
		case !entry.rule.Exists:
			r.emptyState("File does not exist yet.")
		case entry.rule.Preview == "":
			r.emptyState("File is empty.")
		default:
			for _, line := range strings.Split(strings.TrimSuffix(entry.rule.Preview, "\n"), "\n") {
				extPreviewWrapped(r, wrapW, "text", line)
			}
		}
	}
}

// --- Shared Subscreens ---

func (m harborModel) extensionsDetailPage() uiPage {
	entry, ok := m.selectedExtEntry()
	if !ok {
		return secondaryDocument(m.width, m.height, "Extension details", "No item selected.", extDetailActions(entry, ok), "", 0)
	}
	r := newUIPage(uiListLineWidth(m.width)+2, 4096)
	m.renderExtRightPreview(&r, false, entry)
	lines := make([]string, 0, len(r.Lines)+4)
	if m.activeExtCategory() == extCatRules {
		if notice, _ := m.extStatusStrip(); notice != "" {
			lines = append(lines, cleanUI(notice), "")
		}
	}
	for _, l := range r.Lines {
		lines = append(lines, ansi.Strip(l))
	}
	lines = append(lines, "", kv("Environment", m.extScopeEnvLabel(m.ext.scope, false)))
	if m.ext.scope.ProjectDir != "" {
		lines = append(lines, kv("Project dir", m.ext.scope.ProjectDir))
	} else {
		lines = append(lines, kv("Project dir", "Global only"))
	}
	return secondaryDocument(m.width, m.height, "Extension details", strings.Join(lines, "\n"), extDetailActions(entry, ok), "", m.scroll)
}

func (m harborModel) extensionsProjectPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Project Directory")
	extNarrowWrap(&p, "muted", "Choose a project directory overlay, or Global only.")
	p.PinnedTop = len(p.Lines)

	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	footer.Hint = "↑↓/jk select"
	footerBar := footer.shortcutBar()

	listH := max(1, m.height-len(footerBar.Lines)-len(p.Lines))
	items := make([]uiListItem, len(m.ext.projectChoices))
	for i, dir := range m.ext.projectChoices {
		id := fmt.Sprintf("ext-proj:%d", i)
		selected := filepath.Clean(dir) == filepath.Clean(m.ext.scope.ProjectDir)
		if dir == "" {
			selected = m.ext.scope.ProjectDir == ""
		}
		label := "Global only (no project overlay)"
		meta := ""
		if dir != "" {
			label = filepath.Base(dir)
			meta = dir
		}
		items[i] = uiListItem{
			ID:    id,
			Icon:  selectorMark(selected),
			Label: cleanUI(label),
			Value: cleanUI(meta),
			Row:   m.extRowStyle(id, i == m.ext.projectCursor, selected),
		}
	}
	return m.renderExtPickerList(&p, footerBar, m.height, items, m.ext.projectCursor, m.ext.projectVP, listH, "No project directories available.")
}

func (m harborModel) extensionsAddPage() uiPage {
	title := "Add Skill"
	placeholder := "owner/repo, owner/repo --skill name, Git URL, local path, or keyword"
	envNote := "Environment: " + m.extScopeEnvLabel(m.ext.scope, false)
	isSkill := m.ext.addKind == "" || m.ext.addKind == "skill"
	showInput := true
	var targetPath string
	switch m.ext.addKind {
	case "plugin":
		title = "Add Plugin"
		placeholder = "pluginId, local path, or Git URL"
		if m.ext.scope.EnvKind == extEnvClaude {
			placeholder = "trusted-plugin@marketplace"
			envNote += " · User scope. Plugins may run code on future Claude launches."
		}
	case "marketplace":
		title = "Add Marketplace Source"
		placeholder = "Git URL or local marketplace path"
		if m.ext.scope.EnvKind == extEnvClaude {
			placeholder = "Absolute path to a trusted local marketplace"
			envNote += " · User scope"
		}
	case "agy-validate":
		title = "Validate Antigravity Plugin / Marketplace"
		placeholder = "Directory, plugin.json, .zip, marketplace.json, or URL"
		envNote += " (runs agy plugin validate <target> --json)"
	case "agy-link":
		title = "Generate Antigravity Marketplace Link"
		placeholder = "<marketplace> <target>"
		envNote += " (runs agy plugin link <mp> <target>)"
	case "rules":
		target := m.ext.rulesTargets[m.ext.rulesTargetCursor]
		title = "Create " + target.label()
		placeholder = "Agent name"
		showInput = target.suffix != ""
		name := strings.TrimSpace(m.input.Value())
		if file, err := target.file(name); err == nil {
			targetPath = filepath.Join(target.location.root, file)
		} else if name == "" {
			targetPath = filepath.Join(target.location.root, target.location.dir, "<name>"+target.suffix)
		}
	}

	p := newUIPage(m.width, max(m.height, 64))
	p.title(title)
	p.PinnedTop = 1
	extNarrowWrap(&p, "muted", envNote)
	entryW := m.width
	if m.width < 90 && m.width > 16 {
		entryW = m.width - 1
	}
	if showInput {
		for _, line := range strings.Split(textEntry(m.input, entryW, placeholder), "\n") {
			p.line(line)
		}
	}
	if isSkill {
		m.renderSkillInstallTargetLine(&p, "ext:add-dest", m.ext.addTarget, "Tab")
	}
	if m.ext.addKind == "rules" && targetPath != "" {
		extNarrowWrap(&p, "value", "Path "+targetPath)
	}
	if m.ext.notice != "" {
		p.line("")
		role := "value"
		if m.ext.noticeWarn {
			role = "warn"
		}
		extNarrowWrap(&p, role, m.ext.notice)
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	return p.withViewportFooter(footer, m.height, m.scroll)
}

func (m harborModel) extensionsRemoveConfirmPage() uiPage {
	title := "Confirm removal"
	body := "Confirm removal?"
	switch m.ext.removeKind {
	case "skill":
		title = "Remove Skill"
		if t := m.ext.removeSkill; t != nil {
			scopeNote := "This removes the skill directory from disk."
			if t.Scope == "shared" || strings.Contains(t.Dir, ".agents/skills") {
				scopeNote = "Removing a shared skill affects ~/.agents/skills across clients. Press Space on the list in a Codex Profile if you only want to disable it for one Profile."
			} else if t.Scope == "project" {
				scopeNote = "This removes the project-scoped skill from the repository's .agents/skills directory."
			}
			body = fmt.Sprintf("Remove %s?\n\nPath: %s\n\n%s", cleanUI(t.Name), cleanUI(orUnknown(t.Dir)), scopeNote)
		}
	case "client-hook":
		title = "Remove Client Hook"
		if t := m.ext.removeClientHook; t != nil {
			body = fmt.Sprintf("Remove hook %s (%s)?\n\nConfig: %s\n\nHerdr system identity hooks remain protected.", cleanUI(t.Name), cleanUI(t.Event), cleanUI(t.ConfigPath))
		}
	case "ws-hook":
		title = "Remove Workspace Hook"
		if t := m.ext.removeWorkspaceHook; t != nil {
			body = fmt.Sprintf("Remove workspace event hook %s?\n\nCommand: %s\n\nStored in Harbor workspace-hooks.json.", cleanUI(t.Name), cleanUI(t.Command))
		}
	case "mcp":
		title = "Remove MCP Server"
		if t := m.ext.removeMCP; t != nil {
			body = fmt.Sprintf("Remove MCP server %s?\n\nConfig: %s", cleanUI(t.Name), cleanUI(t.ConfigPath))
		}
	case "plugin":
		title = "Uninstall Plugin"
		if t := m.ext.removePlugin; t != nil {
			body = fmt.Sprintf("Uninstall plugin %s from %s?\n\nID: %s", cleanUI(t.Name), m.extScopeEnvLabel(m.ext.scope, false), cleanUI(t.ID))
		}
	case "marketplace":
		title = "Remove Marketplace"
		if t := m.ext.removeMarketplace; t != nil {
			targetScope := m.ext.scope
			if m.ext.pendingMarketplaceScope.EnvKind != "" {
				targetScope = m.ext.pendingMarketplaceScope
			}
			body = fmt.Sprintf("Remove marketplace %s from %s?\n\nSource: %s", cleanUI(t.Name), m.extScopeEnvLabel(targetScope, false), cleanUI(t.Source))
		}
	}
	return secondaryDocument(m.width, m.height, title, body, m.extensionsActions(), "", m.scroll)
}

// --- Async Message Handling & Input Dispatch ---

func (m harborModel) extensionsPageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case appExtScopesLoaded:
		if msg.generation != m.ext.scopesGen {
			return m, nil, true
		}
		if msg.err == nil && len(msg.scopes) > 0 {
			m.ext.scopes = msg.scopes
		}
		return m, nil, true

	case appExtSkillsLoaded:
		if msg.generation != m.ext.generation || msg.scopeKey != m.ext.scope.scopeKey() || m.activeExtCategory() != extCatSkills {
			return m, nil, true
		}
		m.ext.loading = false
		if msg.err != nil {
			m.ext.err = msg.err.Error()
			return m, nil, true
		}
		snap := msg.snapshot
		snap.Scope = m.ext.scope
		m.ext.skills = &snap
		if m.ext.skillsCache == nil {
			m.ext.skillsCache = map[string]extSkillsCacheEntry{}
		}
		m.ext.skillsCache[msg.scopeKey] = extSkillsCacheEntry{snapshot: snap, updated: time.Now()}
		m.clampExtCursor()
		if m.ext.scope.EnvKind == extEnvCodex {
			if svc := m.extensionsV2(); svc != nil {
				gen, sk, scope := msg.generation, msg.scopeKey, m.ext.scope
				return m, func() tea.Msg {
					rpc, err := svc.InspectCodexRPCSkillsV2(context.Background(), scope)
					return appExtCodexRPCSkillsLoaded{generation: gen, scopeKey: sk, skills: rpc, err: err}
				}, true
			}
		}
		return m, nil, true

	case appExtCodexRPCSkillsLoaded:
		if msg.generation != m.ext.generation || msg.scopeKey != m.ext.scope.scopeKey() || m.activeExtCategory() != extCatSkills || m.ext.skills == nil {
			return m, nil, true
		}
		snap := *m.ext.skills
		if msg.err == nil && len(msg.skills) > 0 {
			snap.Skills = mergeSkillEntriesV2(snap.Skills, msg.skills)
			m.ext.skills = &snap
			if m.ext.skillsCache == nil {
				m.ext.skillsCache = map[string]extSkillsCacheEntry{}
			}
			m.ext.skillsCache[msg.scopeKey] = extSkillsCacheEntry{snapshot: snap, updated: time.Now()}
			m.clampExtCursor()
		}
		return m, nil, true

	case appExtHooksLoaded:
		if msg.generation != m.ext.generation || msg.scopeKey != m.ext.scope.scopeKey() || m.activeExtCategory() != extCatHooks {
			return m, nil, true
		}
		m.ext.loading = false
		if msg.err != nil {
			m.ext.err = msg.err.Error()
			return m, nil, true
		}
		snap := msg.snapshot
		snap.Scope = m.ext.scope
		m.ext.hooks = &snap
		if m.ext.hooksCache == nil {
			m.ext.hooksCache = map[string]extHooksCacheEntry{}
		}
		m.ext.hooksCache[msg.scopeKey] = extHooksCacheEntry{snapshot: snap, updated: time.Now()}
		m.clampExtCursor()
		return m, nil, true

	case appExtMCPLoaded:
		if msg.generation != m.ext.generation || msg.scopeKey != m.ext.scope.scopeKey() || m.activeExtCategory() != extCatMCP {
			return m, nil, true
		}
		m.ext.loading = false
		if msg.err != nil {
			m.ext.err = msg.err.Error()
			return m, nil, true
		}
		snap := msg.snapshot
		snap.Scope = m.ext.scope
		m.ext.mcp = &snap
		if m.ext.mcpCache == nil {
			m.ext.mcpCache = map[string]extMCPCacheEntry{}
		}
		m.ext.mcpCache[msg.scopeKey] = extMCPCacheEntry{snapshot: snap, updated: time.Now()}
		if m.ext.mcpAddedID != "" {
			entries, _, _ := m.extBuildMCPEntries()
			for _, entry := range entries {
				if entry.mcp != nil && entry.mcp.ID == m.ext.mcpAddedID {
					m.ext.cursor = entry.index
					m.ext.detailScroll = 0
					break
				}
			}
			m.ext.mcpAddedID = ""
		}
		m.clampExtCursor()
		return m, nil, true

	case appExtPluginsLoaded:
		if msg.generation != m.ext.generation || msg.scopeKey != m.ext.scope.scopeKey() || m.activeExtCategory() != extCatPlugins {
			return m, nil, true
		}
		m.ext.loading = false
		if msg.err != nil {
			m.ext.err = msg.err.Error()
			return m, nil, true
		}
		snap := msg.snapshot
		snap.Scope = m.ext.scope
		m.ext.plugins = &snap
		if m.ext.pluginsCache == nil {
			m.ext.pluginsCache = map[string]extPluginsCacheEntry{}
		}
		m.ext.pluginsCache[msg.scopeKey] = extPluginsCacheEntry{snapshot: snap, updated: time.Now()}
		m.clampExtCursor()
		return m, nil, true

	case appExtRulesLoaded:
		if msg.generation != m.ext.generation || msg.scopeKey != m.ext.scope.scopeKey() || m.activeExtCategory() != extCatRules {
			return m, nil, true
		}
		m.ext.loading = false
		if msg.err != nil {
			if !m.ext.noticeWarn {
				m.ext.notice = ""
			}
			m.ext.err = msg.err.Error()
			return m, nil, true
		}
		selected, hasSelection := m.selectedExtEntry()
		snap := msg.snapshot
		snap.Scope = m.ext.scope
		m.ext.rules = &snap
		if m.ext.rulesCache == nil {
			m.ext.rulesCache = map[string]extRulesCacheEntry{}
		}
		m.ext.rulesCache[msg.scopeKey] = extRulesCacheEntry{snapshot: snap, updated: time.Now()}
		if hasSelection {
			path := selected.rule.Path
			entries, _, _ := m.extBuildEntries()
			index := slices.IndexFunc(entries, func(entry extListEntry) bool { return entry.rule.Path == path })
			if index < 0 && m.screen == "extensions-detail" {
				index = slices.IndexFunc(snap.Entries, func(entry rulesEntry) bool { return entry.Path == path })
				if index < 0 {
					m.screen = "extensions"
					m.scroll = 0
				} else {
					m.ext.filter = ""
				}
			}
			if index >= 0 && index != m.ext.cursor {
				m.ext.cursor = index
				_, bodyH, _, _, _, _ := m.extMainGeometry()
				m.ensureExtCursorVisible(bodyH)
			}
		}
		m.clampExtCursor()
		return m, nil, true

	case appExtSkillSearchLoaded:
		if msg.generation != m.ext.discoverGeneration || msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.discoverLoading = false
		if msg.err != nil {
			m.ext.discoverErr = msg.err.Error()
		} else {
			m.ext.discoverResults = msg.results
			m.ext.discoverCursor = 0
			m.ext.discoverScroll = 0
			m.ext.discoverFreeScroll = false
		}
		return m, nil, true

	case appExtSkillActionDone:
		if msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.busyText = ""
		if msg.err != nil {
			m.ext.notice = msg.err.Error()
			m.ext.noticeWarn = true
			return m, nil, true
		}
		m.ext.noticeWarn = false
		switch msg.action {
		case "toggle":
			m.ext.notice = fmt.Sprintf("Updated skill %s.", msg.target)
		case "share":
			m.ext.notice = fmt.Sprintf("Shared %s into ~/.agents/skills.", msg.target)
		case "sync":
			if msg.syncResult != nil {
				m.ext.notice = fmt.Sprintf("Synced built-in agent-harbor (%s · %d files).", msg.syncResult.Status, len(msg.syncResult.Files))
			} else {
				m.ext.notice = "Synced built-in agent-harbor skill."
			}
		case "install":
			if msg.result != nil {
				m.ext.notice = fmt.Sprintf("Installed %s (%s).", msg.result.Name, msg.result.Action)
			} else {
				m.ext.notice = fmt.Sprintf("Installed %s.", msg.target)
			}
			if msg.catalogIndex >= 0 && msg.catalogIndex < len(m.ext.discoverResults) {
				m.ext.discoverResults = append([]skillCatalogItem(nil), m.ext.discoverResults...)
				m.ext.discoverResults[msg.catalogIndex].Installed = true
			}
		case "update":
			m.ext.notice = fmt.Sprintf("Updated %s.", msg.target)
		case "remove":
			m.ext.notice = fmt.Sprintf("Removed %s.", msg.target)
		default:
			m.ext.notice = "Skill action completed."
		}
		m.invalidateCategoryCacheForScope(msg.scopeKey, extCatSkills)
		if m.activeExtCategory() == extCatSkills {
			return m, m.beginCurrentCategoryLoad(true), true
		}
		return m, nil, true

	case appExtHookActionDone:
		if msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.busyText = ""
		if msg.err != nil {
			m.ext.notice = msg.err.Error()
			m.ext.noticeWarn = true
			return m, nil, true
		}
		m.ext.noticeWarn = false
		switch msg.action {
		case "repair":
			m.ext.notice = fmt.Sprintf("Repaired bridge %s.", msg.target)
		case "notif":
			m.ext.notice = "Updated Herdr workspace notification preferences."
			if m.screen == "extensions-herdr-notif" {
				m.screen = "extensions"
			}
		case "toggle":
			m.ext.notice = fmt.Sprintf("Updated hook %s.", msg.target)
		case "install-template":
			m.ext.notice = fmt.Sprintf("Installed hook template %s.", msg.target)
			if m.screen == "extensions-hook-template" {
				m.screen = "extensions"
			}
		case "ws-upsert":
			m.ext.notice = fmt.Sprintf("Saved workspace hook %s.", msg.target)
			if m.screen == "extensions-workspace-hook-add" {
				m.screen = "extensions"
				m.input.Blur()
			}
		case "remove":
			m.ext.notice = fmt.Sprintf("Removed hook %s.", msg.target)
		default:
			m.ext.notice = "Hook action completed."
		}
		m.invalidateCategoryCacheForScope(msg.scopeKey, extCatHooks)
		if m.activeExtCategory() == extCatHooks {
			return m, m.beginCurrentCategoryLoad(true), true
		}
		return m, nil, true

	case appExtHookDryRunDone:
		if msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.busyText = ""
		if msg.err != nil {
			m.ext.notice = msg.err.Error()
			m.ext.noticeWarn = true
			return m, nil, true
		}
		if m.ext.hookDryRuns == nil {
			m.ext.hookDryRuns = map[string]clientHookDryRunResult{}
		}
		m.ext.hookDryRuns[msg.hookID] = msg.result
		m.ext.noticeWarn = msg.result.ExitCode != 0 || msg.result.TimedOut || msg.result.Error != ""
		m.ext.notice = fmt.Sprintf("Dry-run %s: exit %d (%dms).", msg.result.HookName, msg.result.ExitCode, msg.result.DurationMs)
		return m, nil, true

	case appExtWorkspaceHookTestDone:
		if msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.busyText = ""
		if msg.err != nil {
			m.ext.notice = msg.err.Error()
			m.ext.noticeWarn = true
			return m, nil, true
		}
		if m.ext.wsHookTests == nil {
			m.ext.wsHookTests = map[string]workspaceHookRunResult{}
		}
		m.ext.wsHookTests[msg.hookID] = msg.result
		m.ext.noticeWarn = msg.result.ExitCode != 0 || msg.result.TimedOut || msg.result.Error != ""
		m.ext.notice = fmt.Sprintf("Workspace hook test: exit %d (%dms).", msg.result.ExitCode, msg.result.DurationMs)
		return m, nil, true

	case appExtMCPActionDone:
		presetExists := msg.action == "preset" && errors.Is(msg.err, errMCPServerExists)
		if msg.err == nil || presetExists {
			m.invalidateCategoryCacheForScope(msg.scopeKey, extCatMCP)
		}
		if msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.busyText = ""
		if msg.err != nil && !presetExists {
			m.ext.notice = msg.err.Error()
			m.ext.noticeWarn = true
			return m, nil, true
		}
		delete(m.ext.mcpVerified, msg.serverID)
		delete(m.ext.mcpProbes, msg.serverID)
		m.ext.noticeWarn = false
		switch msg.action {
		case "preset":
			m.ext.notice = fmt.Sprintf("Added MCP server %s. Check /mcp in Codex. If missing, restart this Harbor session.", msg.target)
			if presetExists {
				m.ext.notice = fmt.Sprintf("MCP server %s is already configured.", msg.target)
			}
			m.ext.mcpAddedID = "codex:global:" + msg.target
			m.ext.filter = ""
			m.ext.searching = false
			if m.screen == "extensions-mcp-preset-confirm" {
				m.screen = "extensions"
			}
		case "add":
			m.ext.notice = fmt.Sprintf("Added MCP server %s.", msg.target)
			if m.screen == "extensions-mcp-add" {
				m.screen = "extensions"
				m.input.Blur()
			}
		case "copy":
			m.ext.notice = fmt.Sprintf("Copied MCP server %s (configure secrets separately).", msg.target)
			if m.screen == "extensions-mcp-copy" {
				m.screen = "extensions"
				m.ext.mcpCopyPlan = nil
				m.ext.mcpCopySource = nil
			}
		case "remove":
			m.ext.notice = fmt.Sprintf("Removed MCP server %s.", msg.target)
		default:
			m.ext.notice = fmt.Sprintf("Updated MCP server %s.", msg.target)
		}
		if m.activeExtCategory() == extCatMCP {
			return m, m.beginCurrentCategoryLoad(true), true
		}
		return m, nil, true

	case appExtMCPProbeDone:
		if msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.busyText = ""
		if msg.err != nil {
			m.ext.notice = msg.err.Error()
			m.ext.noticeWarn = true
			return m, nil, true
		}
		if m.ext.mcpProbes == nil {
			m.ext.mcpProbes = map[string]mcpProbeResult{}
		}
		m.ext.mcpProbes[msg.serverID] = msg.result
		if !msg.result.Connected {
			delete(m.ext.mcpVerified, msg.serverID)
		}
		if msg.result.Connected {
			m.ext.noticeWarn = false
			m.ext.notice = fmt.Sprintf("Probe connected (%dms · %d tools).", msg.result.DurationMs, msg.result.ToolCount)
		} else {
			m.ext.noticeWarn = true
			m.ext.notice = fmt.Sprintf("Probe failed: %s", msg.result.Error)
		}
		return m, nil, true

	case appExtMCPCopyPlanLoaded:
		if msg.generation != m.ext.mcpCopyGen || msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.mcpCopyLoading = false
		if msg.err != nil {
			m.ext.mcpCopyErr = msg.err.Error()
			return m, nil, true
		}
		cpPlan := msg.plan
		cpScope := msg.targetScope
		m.ext.mcpCopyPlan = &cpPlan
		m.ext.mcpCopyTargetScope = &cpScope
		m.ext.mcpCopyErr = ""
		m.scroll = 0
		return m, nil, true

	case appExtPluginCatalogLoaded:
		if msg.generation != m.ext.pluginCatalogGen || msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.pluginCatalogLoading = false
		res := msg.result
		isErr := msg.err != nil || res.State == pluginCatalogError
		if isErr {
			res.State = pluginCatalogError
			if strings.TrimSpace(res.Error) == "" && msg.err != nil {
				res.Error = msg.err.Error()
			}
			if len(res.Available) == 0 &&
				m.ext.pluginCatalog != nil &&
				m.ext.pluginCatalogScopeKey == msg.scopeKey &&
				len(m.ext.pluginCatalog.Available) > 0 {
				res.Available = append([]pluginEntry(nil), m.ext.pluginCatalog.Available...)
				if len(res.Marketplaces) == 0 {
					res.Marketplaces = append([]pluginMarketplaceItem(nil), m.ext.pluginCatalog.Marketplaces...)
				}
				m.ext.pluginCatalog = &res
				m.ext.pluginCatalogScopeKey = msg.scopeKey
				items := m.filteredPluginCatalog()
				if len(items) == 0 {
					m.ext.pluginCatalogCursor = 0
				} else {
					m.ext.pluginCatalogCursor = max(0, min(m.ext.pluginCatalogCursor, len(items)-1))
				}
				return m, nil, true
			}
		}
		m.ext.pluginCatalog = &res
		m.ext.pluginCatalogScopeKey = msg.scopeKey
		m.ext.pluginCatalogCursor = 0
		m.ext.pluginCatalogScroll = 0
		m.ext.pluginCatalogFreeScroll = false
		return m, nil, true

	case appExtMarketplacesLoaded:
		if msg.generation != m.ext.marketplacesGen || msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.marketplacesLoading = false
		if msg.err != nil {
			m.ext.marketplaces = nil
			m.ext.marketplacesScopeKey = ""
			m.ext.marketplacesErr = msg.err.Error()
			return m, nil, true
		}
		m.ext.marketplaces = msg.items
		m.ext.marketplacesScopeKey = msg.scopeKey
		m.ext.marketplacesNotice = msg.notice
		m.ext.marketplacesErr = ""
		m.ext.marketplacesCursor = max(0, min(m.ext.marketplacesCursor, max(0, len(m.ext.marketplaces)-1)))
		return m, nil, true

	case appExtPluginActionDone:
		if msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.busyText = ""
		if msg.err != nil {
			errMsg := msg.outcome.ErrorText
			if errMsg == "" {
				errMsg = msg.err.Error()
			}
			m.ext.notice = errMsg
			m.ext.noticeWarn = true
			return m, nil, true
		}
		m.ext.noticeWarn = false
		switch msg.action {
		case "validate":
			m.ext.notice = fmt.Sprintf("Validated %s successfully.", msg.target)
		case "link":
			if out := cleanUI(strings.TrimSpace(msg.outcome.Stdout)); out != "" {
				m.ext.notice = fmt.Sprintf("Marketplace link: %s", out)
			} else {
				m.ext.notice = fmt.Sprintf("Generated marketplace link for %s.", msg.target)
			}
		default:
			m.ext.notice = fmt.Sprintf("Plugin %s %s completed.", msg.action, msg.target)
		}
		if msg.action == "add" && m.ext.pluginCatalog != nil {
			updated := *m.ext.pluginCatalog
			updated.Available = append([]pluginEntry(nil), updated.Available...)
			for i := range updated.Available {
				if updated.Available[i].ID == msg.target {
					updated.Available[i].Installed = true
				}
			}
			m.ext.pluginCatalog = &updated
		}
		m.invalidateCategoryCacheForScope(msg.scopeKey, extCatPlugins)
		if strings.HasPrefix(msg.action, "marketplace-") && m.screen == "extensions-marketplaces" {
			return m, m.beginMarketplacesLoad(), true
		}
		if m.activeExtCategory() == extCatPlugins {
			return m, m.beginCurrentCategoryLoad(true), true
		}
		return m, nil, true

	case appExtPluginSyncPlanLoaded:
		if msg.generation != m.ext.pluginSyncGen || msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.pluginSyncLoading = false
		if msg.err != nil {
			m.ext.pluginSyncErr = msg.err.Error()
			return m, nil, true
		}
		cp := msg.plan
		m.ext.pluginSyncPlan = &cp
		m.ext.pluginSyncErr = ""
		m.scroll = 0
		return m, nil, true

	case appExtPluginSyncDone:
		if msg.generation != m.ext.pluginSyncGen || msg.scopeKey != m.ext.scope.scopeKey() {
			return m, nil, true
		}
		m.ext.pluginSyncLoading = false
		if msg.err != nil {
			m.ext.pluginSyncErr = msg.err.Error()
			return m, nil, true
		}
		cp := msg.result
		m.ext.pluginSyncResult = &cp
		m.ext.pluginSyncErr = ""
		m.scroll = 0
		m.invalidateCategoryCacheForScope(msg.scopeKey, extCatPlugins)
		return m, nil, true

	case appExtEditorDone:
		m.invalidateCategoryCacheForScope(msg.scopeKey, msg.category)
		if msg.scopeKey != m.ext.scope.scopeKey() || msg.category != m.activeExtCategory() {
			return m, nil, true
		}
		if msg.category == extCatMCP {
			m.resetExtMCPChecks()
		}
		if msg.err != nil {
			m.ext.notice = fmt.Sprintf("Editor exited with error: %v", msg.err)
			m.ext.noticeWarn = true
		} else {
			m.ext.notice = fmt.Sprintf("Reloaded after editing %s.", filepath.Base(msg.path))
			m.ext.noticeWarn = false
		}
		return m, m.beginCurrentCategoryLoad(true), true
	}

	if m.screen != "extensions" && !strings.HasPrefix(m.screen, "extensions-") {
		return m, nil, false
	}
	if _, ok := msg.(tea.WindowSizeMsg); ok {
		return m, nil, false
	}

	if mouse, steps, wheel := wheelDelta(msg); wheel {
		return m.extensionsMouseInput(toUIMouseEvent(mouse), steps)
	}
	if mouse, ok := msg.(tea.MouseMsg); ok {
		return m.extensionsMouseInput(toUIMouseEvent(mouse), 0)
	}

	if _, ok := textInputKey(msg); !ok {
		return m, nil, false
	}
	return m.extensionsKeyInput(msg)
}

func (m harborModel) extensionsMouseInput(mouse uiMouseEvent, delta int) (tea.Model, tea.Cmd, bool) {
	if delta != 0 {
		page := m.mousePageState()
		switch m.screen {
		case "extensions":
			if page.wheel.region(mouse.X, mouse.Y) == wheelDetail {
				m.ext.detailScroll = clampScroll(m.ext.detailScroll, delta*3, page.wheel.detailMax)
			} else {
				m.ext.listScroll = clampScroll(page.ListStart, delta*3, page.MaxScroll)
			}
		case "extensions-discover":
			if next := clampScroll(page.ListStart, delta*3, page.MaxScroll); next != page.ListStart {
				m.ext.discoverScroll, m.ext.discoverFreeScroll = next, true
			}
		case "extensions-plugin-discover":
			if next := clampScroll(page.ListStart, delta*3, page.MaxScroll); next != page.ListStart {
				m.ext.pluginCatalogScroll, m.ext.pluginCatalogFreeScroll = next, true
			}
		case "extensions-project":
			count := len(m.ext.projectChoices)
			list := uiListState{Cursor: m.ext.projectCursor}
			list.Move(delta, count)
			m.ext.projectCursor = list.Cursor
			m.ext.projectVP.syncCursor(list.Cursor, count, page.MaxScroll)
		case "extensions-marketplaces":
			if items := m.currentMarketplaces(); len(items) > 0 {
				m.ext.marketplacesVP.wheelFromPage(page, delta)
			} else {
				m.scroll = clampScroll(m.scroll, delta, page.MaxScroll)
			}
		case "extensions-hook-template":
			if len(m.ext.hookTemplates) > 0 {
				m.ext.hookTemplateVP.wheelFromPage(page, delta)
			}
		case "extensions-mcp-copy":
			if m.ext.mcpCopyPlan != nil {
				m.scroll = clampScroll(m.scroll, delta, page.MaxScroll)
			} else if len(m.ext.mcpCopyTargets) > 0 {
				m.ext.mcpCopyTargetVP.wheelFromPage(page, delta)
			}
		case "extensions-plugin-sync":
			if m.ext.pluginSyncResult != nil || m.ext.pluginSyncPlan != nil {
				m.scroll = clampScroll(m.scroll, delta, page.MaxScroll)
			} else if len(m.ext.pluginSyncSources) > 0 {
				m.ext.pluginSyncSourceVP.wheelFromPage(page, delta)
			}
		default:
			m.scroll = clampScroll(m.scroll, delta, page.MaxScroll)
		}
		return m, nil, true
	}

	if mouse.Kind != uiMouseClick || mouse.Button != tea.MouseLeft {
		return m, nil, true
	}
	target := m.cachedHitTarget(mouse.X, mouse.Y)
	if strings.HasPrefix(target, "nav:") {
		m.ext.searching = false
		m.input.Blur()
		next, cmd := m.activateSessions(target)
		return next, cmd, true
	}
	if target == "search" {
		switch m.screen {
		case "extensions":
			m.ext.searching = true
			m.input.SetValue(m.ext.filter)
			m.input.CursorEnd()
			return m, m.input.Focus(), true
		case "extensions-discover":
			return m.extensionsActivate("ext:discover-focus")
		case "extensions-plugin-discover":
			return m.extensionsActivate("ext:pcat-focus")
		}
	}
	if catStr, ok := strings.CutPrefix(target, "ext:cat:"); ok {
		cmd := m.switchExtensionCategory(extensionCategory(catStr))
		return m, cmd, true
	}
	if foldKey, ok := strings.CutPrefix(target, "ext-fold:"); ok {
		entries, _, _ := m.extBuildEntries()
		for _, e := range entries {
			if e.isFold && e.foldKey == foldKey {
				if m.ext.cursor == e.index && !m.ext.searching {
					m.toggleExtSkillFold(foldKey)
				} else {
					m.ext.cursor = e.index
					m.ext.searching = false
					m.input.Blur()
					m.ext.detailScroll = 0
				}
				break
			}
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-row:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil {
			if m.ext.cursor == idx && !m.ext.searching {
				return m.extensionsActivate("ext:detail")
			}
			m.ext.cursor = idx
			m.ext.searching = false
			m.input.Blur()
			m.ext.detailScroll = 0
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-proj:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.projectChoices) {
			if m.ext.projectCursor == idx {
				return m.extensionsActivate("ext:project-apply")
			}
			curStart := m.extensionsProjectPage().ListStart
			m.pinList(curStart)
			m.ext.projectVP.pinFromListStart(curStart)
			m.ext.projectCursor = idx
		}
		return m, nil, true
	}
	if next, cmd, handled := m.extensionsSkillsMouseClick(target); handled {
		return next, cmd, true
	}
	if next, cmd, handled := m.extensionsHooksMouseClick(target); handled {
		return next, cmd, true
	}
	if next, cmd, handled := m.extensionsMCPMouseClick(target); handled {
		return next, cmd, true
	}
	if next, cmd, handled := m.extensionsPluginsMouseClick(target); handled {
		return next, cmd, true
	}
	if strings.HasPrefix(target, "ext:") {
		return m.extensionsActivate(target)
	}
	return m, nil, true
}

func (m harborModel) extensionsKeyInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	k, _ := textInputKey(msg)

	switch m.screen {
	case "extensions-add":
		switch k {
		case "esc":
			return m.extensionsActivate("ext:back")
		case "tab":
			if m.ext.addKind == "rules" && len(m.ext.rulesTargets) > 1 {
				return m.extensionsActivate("ext:rules-target")
			}
			if (m.ext.addKind == "" || m.ext.addKind == "skill") && len(availableSkillInstallTargets(m.ext.scope)) > 1 {
				return m.extensionsActivate("ext:add-dest")
			}
			return m, nil, true
		case "enter":
			return m.extensionsActivate("ext:add-confirm")
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd, true
		}

	case "extensions-project":
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.ext.projectCursor = min(max(0, len(m.ext.projectChoices)-1), m.ext.projectCursor+1)
			m.ext.projectVP.syncCursor(m.ext.projectCursor, len(m.ext.projectChoices), m.extensionsProjectPage().MaxScroll)
		case "up", "k":
			m.ext.projectCursor = max(0, m.ext.projectCursor-1)
			m.ext.projectVP.syncCursor(m.ext.projectCursor, len(m.ext.projectChoices), m.extensionsProjectPage().MaxScroll)
		case "pgdown":
			m.ext.projectCursor = min(max(0, len(m.ext.projectChoices)-1), m.ext.projectCursor+max(1, m.height/2))
			m.ext.projectVP.syncCursor(m.ext.projectCursor, len(m.ext.projectChoices), m.extensionsProjectPage().MaxScroll)
		case "pgup":
			m.ext.projectCursor = max(0, m.ext.projectCursor-max(1, m.height/2))
			m.ext.projectVP.syncCursor(m.ext.projectCursor, len(m.ext.projectChoices), m.extensionsProjectPage().MaxScroll)
		case "home":
			m.ext.projectCursor = 0
			m.ext.projectVP.syncCursor(m.ext.projectCursor, len(m.ext.projectChoices), m.extensionsProjectPage().MaxScroll)
		case "end":
			m.ext.projectCursor = max(0, len(m.ext.projectChoices)-1)
			m.ext.projectVP.syncCursor(m.ext.projectCursor, len(m.ext.projectChoices), m.extensionsProjectPage().MaxScroll)
		case "enter":
			return m.extensionsActivate("ext:project-apply")
		}
		return m, nil, true

	case "extensions-detail":
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "space":
			return m.extensionsActivate("ext:toggle")
		case "s":
			return m.extensionsActivate("ext:share")
		case "u":
			return m.extensionsActivate("ext:update")
		case "f":
			return m.extensionsActivate("ext:fix")
		case "t":
			return m.extensionsActivate("ext:test")
		case "E":
			if m.activeExtCategory() == extCatRules {
				return m.extensionsActivate("ext:editor")
			}
		case "down", "j":
			m.scroll = clampScroll(m.scroll, 1, m.extensionsDetailPage().MaxScroll)
		case "up", "k":
			m.scroll = clampScroll(m.scroll, -1, m.extensionsDetailPage().MaxScroll)
		case "pgdown":
			m.scroll = clampScroll(m.scroll, 8, m.extensionsDetailPage().MaxScroll)
		case "pgup":
			m.scroll = clampScroll(m.scroll, -8, m.extensionsDetailPage().MaxScroll)
		case "home":
			m.scroll = 0
		case "end":
			m.scroll = m.extensionsDetailPage().MaxScroll
		}
		return m, nil, true

	case "extensions-remove-confirm":
		switch k {
		case "y":
			return m.extensionsActivate("ext:remove-confirm")
		case "esc", "enter", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.scroll = clampScroll(m.scroll, 1, m.extensionsRemoveConfirmPage().MaxScroll)
		case "up", "k":
			m.scroll = clampScroll(m.scroll, -1, m.extensionsRemoveConfirmPage().MaxScroll)
		}
		return m, nil, true

	case "extensions-discover":
		return m.extensionsDiscoverKeyInput(msg)
	case "extensions-herdr-notif", "extensions-hook-template", "extensions-workspace-hook-add":
		return m.extensionsHooksKeyInput(msg)
	case "extensions-mcp-add", "extensions-mcp-copy", "extensions-mcp-presets", "extensions-mcp-preset-confirm", "extensions-mcp-verify":
		return m.extensionsMCPKeyInput(msg)
	case "extensions-plugin-discover", "extensions-marketplaces", "extensions-plugin-sync":
		return m.extensionsPluginsKeyInput(msg)
	}

	// --- Main "extensions" screen ---
	if m.ext.searching {
		switch k {
		case "esc":
			if m.ext.filter != "" {
				m.ext.filter = ""
				m.input.SetValue("")
				m.ext.cursor = 0
				m.ext.listScroll = 0
				m.ext.detailScroll = 0
			} else {
				m.ext.searching = false
				m.input.Blur()
			}
			return m, nil, true
		case "enter":
			m.ext.searching = false
			m.input.Blur()
			return m, nil, true
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			m.ext.filter = m.input.Value()
			m.ext.cursor = 0
			m.ext.listScroll = 0
			m.ext.detailScroll = 0
			return m, cmd, true
		}
	}

	switch k {
	case "?":
		return m, nil, false
	case "esc":
		if m.ext.filter != "" {
			m.ext.filter = ""
			m.ext.cursor = 0
			m.ext.listScroll = 0
			m.ext.detailScroll = 0
			return m, nil, true
		}
		m.screen = "sessions"
		return m, nil, true
	case "q":
		if m.cancelRefresh != nil {
			m.cancelRefresh()
		}
		return m, tea.Quit, true
	case "p":
		return m.extensionsActivate("ext:profile")
	case "e":
		return m.extensionsActivate("ext:env")
	case "w":
		return m.extensionsActivate("ext:project")
	case "tab":
		idx := max(0, slices.Index(allExtensionCategories, m.activeExtCategory()))
		next := allExtensionCategories[(idx+1)%len(allExtensionCategories)]
		return m, m.switchExtensionCategory(next), true
	case "shift+tab":
		idx := max(0, slices.Index(allExtensionCategories, m.activeExtCategory()))
		next := allExtensionCategories[(idx+len(allExtensionCategories)-1)%len(allExtensionCategories)]
		return m, m.switchExtensionCategory(next), true
	case "1":
		return m, m.switchExtensionCategory(extCatSkills), true
	case "2":
		return m, m.switchExtensionCategory(extCatHooks), true
	case "3":
		return m, m.switchExtensionCategory(extCatMCP), true
	case "4":
		return m, m.switchExtensionCategory(extCatPlugins), true
	case "5":
		return m, m.switchExtensionCategory(extCatRules), true
	}

	switch k {
	case "/":
		m.ext.searching = true
		m.input.SetValue(m.ext.filter)
		m.input.CursorEnd()
		return m, m.input.Focus(), true
	case "down", "j":
		if _, count, _ := m.extBuildEntries(); count > 0 {
			m.ext.cursor = min(count-1, m.ext.cursor+1)
			m.ext.detailScroll = 0
			_, bodyH, _, _, _, _ := m.extMainGeometry()
			m.ensureExtCursorVisible(bodyH)
		}
	case "up", "k":
		m.ext.cursor = max(0, m.ext.cursor-1)
		m.ext.detailScroll = 0
		_, bodyH, _, _, _, _ := m.extMainGeometry()
		m.ensureExtCursorVisible(bodyH)
	case "pgdown":
		if _, count, _ := m.extBuildEntries(); count > 0 {
			_, bodyH, _, _, _, _ := m.extMainGeometry()
			step := max(1, bodyH/2)
			m.ext.cursor = min(count-1, m.ext.cursor+step)
			m.ext.detailScroll = 0
			m.ensureExtCursorVisible(bodyH)
		}
	case "pgup":
		if _, count, _ := m.extBuildEntries(); count > 0 {
			_, bodyH, _, _, _, _ := m.extMainGeometry()
			step := max(1, bodyH/2)
			m.ext.cursor = max(0, m.ext.cursor-step)
			m.ext.detailScroll = 0
			m.ensureExtCursorVisible(bodyH)
		}
	case "home":
		if _, count, _ := m.extBuildEntries(); count > 0 {
			_, bodyH, _, _, _, _ := m.extMainGeometry()
			m.ext.cursor = 0
			m.ext.detailScroll = 0
			m.ensureExtCursorVisible(bodyH)
		}
	case "end":
		if _, count, _ := m.extBuildEntries(); count > 0 {
			_, bodyH, _, _, _, _ := m.extMainGeometry()
			m.ext.cursor = count - 1
			m.ext.detailScroll = 0
			m.ensureExtCursorVisible(bodyH)
		}
	case "z":
		if m.activeExtCategory() == extCatSkills {
			return m.extensionsActivate("ext:collapse")
		}
	case "enter", "i":
		return m.extensionsActivate("ext:detail")
	case "space":
		return m.extensionsActivate("ext:toggle")
	case "r":
		return m.extensionsActivate("ext:refresh")
	case "s":
		if m.activeExtCategory() == extCatSkills {
			return m.extensionsActivate("ext:share")
		}
	case "d":
		switch m.activeExtCategory() {
		case extCatSkills:
			return m.extensionsActivate("ext:discover")
		case extCatPlugins:
			return m.extensionsActivate("ext:plugin-discover")
		}
	case "m":
		if m.activeExtCategory() == extCatPlugins {
			return m.extensionsActivate("ext:marketplaces")
		}
	case "a":
		return m.extensionsActivate("ext:add")
	case "A":
		if m.activeExtCategory() == extCatHooks {
			return m.extensionsActivate("ext:ws-hook-open")
		}
	case "u":
		if m.activeExtCategory() == extCatSkills {
			return m.extensionsActivate("ext:update")
		}
	case "f":
		if m.activeExtCategory() == extCatHooks {
			return m.extensionsActivate("ext:fix")
		}
	case "v":
		if m.activeExtCategory() == extCatMCP {
			return m.extensionsActivate("ext:mcp-verify")
		}

	case "t":
		if m.activeExtCategory() == extCatHooks || m.activeExtCategory() == extCatMCP {
			return m.extensionsActivate("ext:test")
		}
	case "y":
		switch m.activeExtCategory() {
		case extCatMCP:
			return m.extensionsActivate("ext:mcp-copy")
		case extCatPlugins:
			return m.extensionsActivate("ext:plugin-sync")
		}
	case "x":
		return m.extensionsActivate("ext:remove")
	case "E":
		if m.activeExtCategory() == extCatHooks || m.activeExtCategory() == extCatMCP || m.activeExtCategory() == extCatRules {
			return m.extensionsActivate("ext:editor")
		}
	}
	return m, nil, true
}

func (m harborModel) extensionsActivate(id string) (tea.Model, tea.Cmd, bool) {
	m.ensureExtensionsScope()
	svc := m.extensionsV2()
	scope := m.ext.scope
	scopeKey := scope.scopeKey()
	gen := m.ext.generation

	switch id {
	case "ext:profile":
		m.profileReturn, m.profileReturnScroll = "extensions", m.scroll
		m.screen = "profile-list"
		m.scroll = 0
		return m, m.loadProfiles(), true

	case "ext:env", "ext:env:prev", "ext:env:next":
		scopes := m.extAvailableScopes()
		if len(scopes) < 2 {
			return m, nil, true
		}
		delta := 1
		if id == "ext:env:prev" {
			delta = -1
		}
		curNoProj := scope
		curNoProj.ProjectDir = ""
		curKey := normalizeExtensionScope(curNoProj).scopeKey()
		idx := 0
		for i, sc := range scopes {
			if sc.scopeKey() == curKey {
				idx = (i + len(scopes) + delta) % len(scopes)
				break
			}
		}
		next := scopes[idx]
		next.ProjectDir = scope.ProjectDir
		return m, m.switchExtensionScope(next), true

	case "ext:project:prev", "ext:project:next":
		dirs := m.extKnownProjectDirs()
		if len(dirs) == 0 {
			return m, nil, true
		}
		// Keep the cycle order independent of the directory currently selected.
		slices.Sort(dirs)
		choices := append([]string{""}, dirs...)
		idx := max(0, slices.Index(choices, scope.ProjectDir))
		delta := 1
		if id == "ext:project:prev" {
			delta = -1
		}
		scope.ProjectDir = choices[(idx+len(choices)+delta)%len(choices)]
		return m, m.switchExtensionScope(scope), true

	case "ext:project":
		if scope.EnvKind == extEnvClaude {
			m.ext.notice = "Claude plugins are managed at Profile (user) scope."
			return m, nil, true
		}
		known := m.extKnownProjectDirs()
		if len(known) == 0 {
			m.ext.notice = "No session project directories known; using Global only."
			m.ext.noticeWarn = false
			return m, nil, true
		}
		if len(known) == 1 {
			next := scope
			if scope.ProjectDir == "" {
				next.ProjectDir = known[0]
			} else {
				next.ProjectDir = ""
			}
			return m, m.switchExtensionScope(next), true
		}
		choices := append([]string{""}, known...)
		m.ext.projectChoices = choices
		m.ext.projectCursor = 0
		m.ext.projectVP = extPickerViewport{}
		for i, dir := range choices {
			if dir != "" && filepath.Clean(dir) == filepath.Clean(scope.ProjectDir) {
				m.ext.projectCursor = i
				break
			}
		}
		m.screen = "extensions-project"
		m.scroll = 0
		return m, nil, true

	case "ext:project-apply":
		if m.ext.projectCursor >= 0 && m.ext.projectCursor < len(m.ext.projectChoices) {
			next := scope
			next.ProjectDir = m.ext.projectChoices[m.ext.projectCursor]
			m.screen = "extensions"
			return m, m.switchExtensionScope(next), true
		}
		m.screen = "extensions"
		return m, nil, true

	case "ext:back":
		m.ext.removeKind = ""
		m.ext.removeSkill = nil
		m.ext.removeClientHook = nil
		m.ext.removeWorkspaceHook = nil
		m.ext.removeMCP = nil
		m.ext.removePlugin = nil
		m.ext.removeMarketplace = nil
		m.ext.pendingMarketplaceScope = extensionScope{}
		m.input.Blur()
		m.scroll = 0
		switch m.screen {
		case "extensions-mcp-preset-confirm":
			if m.ext.busyText == "" {
				m.screen = "extensions-mcp-presets"
				m.ext.notice = ""
			}
		case "extensions-mcp-add":
			m.screen = "extensions"
			if m.ext.scope.EnvKind == extEnvCodex {
				m.screen = "extensions-mcp-presets"
			}
		case "extensions-discover":
			if m.ext.discoverSearching {
				m.ext.discoverSearching = false
				return m, nil, true
			}
			m.screen = "extensions"
		case "extensions-plugin-discover":
			if m.ext.pluginCatalogSearching {
				m.ext.pluginCatalogSearching = false
				return m, nil, true
			}
			m.screen = "extensions"
		case "extensions-add":
			if m.ext.addKind == "marketplace" || m.ext.addKind == "agy-validate" || m.ext.addKind == "agy-link" {
				m.screen = "extensions-marketplaces"
			} else {
				m.screen = "extensions"
			}
		case "extensions-mcp-copy":
			if m.ext.mcpCopyPlan != nil {
				m.ext.mcpCopyPlan = nil
				m.ext.mcpCopyTargetScope = nil
				m.ext.mcpCopyErr = ""
				return m, nil, true
			}
			m.ext.mcpCopySource = nil
			m.screen = "extensions"
		case "extensions-plugin-sync":
			if m.ext.pluginSyncResult != nil {
				m.ext.pluginSyncResult = nil
				m.ext.pluginSyncPlan = nil
				m.screen = "extensions"
				return m, m.beginCurrentCategoryLoad(true), true
			}
			if m.ext.pluginSyncPlan != nil {
				m.ext.pluginSyncPlan = nil
				m.ext.pluginSyncErr = ""
				return m, nil, true
			}
			m.screen = "extensions"
		case "extensions-remove-confirm":
			if m.ext.addKind == "marketplace" {
				m.screen = "extensions-marketplaces"
			} else {
				m.screen = "extensions"
			}
		default:
			m.screen = "extensions"
		}
		return m, nil, true

	case "ext:refresh":
		if m.activeExtCategory() == extCatMCP {
			m.resetExtMCPChecks()
		}
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.ext.err = ""
		m.invalidateCurrentCategoryCache()
		return m, m.beginCurrentCategoryLoad(true), true

	case "ext:detail":
		entry, ok := m.selectedExtEntry()
		if !ok {
			return m, nil, true
		}
		if entry.isFold {
			m.toggleExtSkillFold(entry.foldKey)
			return m, nil, true
		}
		if entry.kind == "bridge" && entry.bridge.ID == hookBridgeIDHerdrNotifications {
			m.openHerdrNotifEditor(*entry.bridge)
			return m, nil, true
		}
		m.screen = "extensions-detail"
		m.scroll = 0
		return m, nil, true

	case "ext:toggle":
		entry, ok := m.selectedExtEntry()
		if !ok {
			return m, nil, true
		}
		if entry.isFold {
			m.toggleExtSkillFold(entry.foldKey)
			return m, nil, true
		}
		if svc == nil {
			return m, nil, true
		}
		switch entry.kind {
		case "skill":
			return m.extensionsToggleSkill(svc, scope, scopeKey, gen, entry.skill)
		case "bridge", "client-hook", "ws-hook":
			return m.extensionsToggleHook(svc, scope, scopeKey, gen, entry)
		case "mcp":
			return m.extensionsToggleMCP(svc, scope, scopeKey, gen, entry.mcp)
		case "plugin":
			return m.extensionsTogglePlugin(svc, scope, scopeKey, gen, entry.plugin)
		}
		return m, nil, true

	case "ext:add":
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.scroll = 0
		switch m.activeExtCategory() {
		case extCatSkills:
			m.ext.addKind = "skill"
			m.ext.addTarget = skillInstallSharedGlobal
			m.input.SetValue("")
			m.screen = "extensions-add"
			return m, m.input.Focus(), true
		case extCatHooks:
			if entry, ok := m.selectedExtEntry(); ok && entry.kind == "ws-hook" {
				return m.extensionsActivate("ext:ws-hook-open")
			}
			if svc == nil {
				m.ext.notice = "Extensions service is unavailable."
				m.ext.noticeWarn = true
				return m, nil, true
			}
			tpls, err := svc.HookTemplatesV2(context.Background(), scope)
			if err != nil {
				m.ext.notice = err.Error()
				m.ext.noticeWarn = true
				return m, nil, true
			}
			m.ext.hookTemplates = tpls
			m.ext.hookTemplateCursor = 0
			m.ext.hookTemplateVP = extPickerViewport{}
			m.ext.hookTemplateToProject = false
			m.screen = "extensions-hook-template"
			return m, nil, true
		case extCatMCP:
			if scope.EnvKind != extEnvCodex {
				return m.openExtensionsMCPManualForm()
			}
			m.ext.mcpPresetScope = scope
			m.ext.mcpPresetCursor = 0
			m.ext.mcpAttachChrome = false
			m.screen = "extensions-mcp-presets"
			return m, nil, true
		case extCatPlugins:
			m.ext.addKind = "plugin"
			m.ext.pendingPluginScopeKey = scopeKey
			m.input.SetValue("")
			m.screen = "extensions-add"
			return m, m.input.Focus(), true
		case extCatRules:
			if m.ext.rules == nil || len(m.ext.rules.Targets) == 0 {
				return m, nil, true
			}
			m.ext.addKind = "rules"
			m.ext.rulesTargets = m.ext.rules.Targets
			m.ext.rulesTargetCursor = 0
			if entry, ok := m.selectedExtEntry(); ok {
				for i, target := range m.ext.rulesTargets {
					if target.location == entry.rule.location {
						m.ext.rulesTargetCursor = i
						break
					}
				}
			}
			m.input.SetValue("")
			m.screen = "extensions-add"
			if m.extensionsEditingText() {
				return m, m.input.Focus(), true
			}
			m.input.Blur()
			return m, nil, true
		}
		return m, nil, true

	case "ext:add-confirm":
		return m.extensionsAddConfirm(svc, scope, scopeKey, gen)

	case "ext:rules-target":
		m.ext.rulesTargetCursor = (m.ext.rulesTargetCursor + 1) % len(m.ext.rulesTargets)
		m.ext.notice = ""
		m.scroll = 0
		if m.extensionsEditingText() {
			return m, m.input.Focus(), true
		}
		m.input.Blur()
		return m, nil, true

	case "ext:remove":
		entry, ok := m.selectedExtEntry()
		if !ok {
			return m, nil, true
		}
		m.ext.addKind = ""
		m.scroll = 0
		switch entry.kind {
		case "skill":
			if !entry.skill.Removable {
				m.ext.notice = "This skill cannot be removed here."
				return m, nil, true
			}
			cp := *entry.skill
			m.ext.removeKind = "skill"
			m.ext.removeSkill = &cp
			m.screen = "extensions-remove-confirm"
		case "client-hook":
			if entry.clientHook.ReadOnly {
				m.ext.notice = "Plugin hooks are read-only; uninstall the parent plugin in 4 Plugins."
				return m, nil, true
			}
			if strings.EqualFold(entry.clientHook.Name, "Herdr") {
				m.ext.notice = "Herdr identity hooks are protected and cannot be removed here."
				return m, nil, true
			}
			cp := *entry.clientHook
			m.ext.removeKind = "client-hook"
			m.ext.removeClientHook = &cp
			m.screen = "extensions-remove-confirm"
		case "ws-hook":
			cp := *entry.wsHook
			m.ext.removeKind = "ws-hook"
			m.ext.removeWorkspaceHook = &cp
			m.screen = "extensions-remove-confirm"
		case "mcp":
			if entry.mcp.ReadOnly {
				m.ext.notice = "Plugin MCP servers are read-only; uninstall the parent plugin in 4 Plugins."
				return m, nil, true
			}
			cp := *entry.mcp
			m.ext.removeKind = "mcp"
			m.ext.removeMCP = &cp
			m.screen = "extensions-remove-confirm"
		case "plugin":
			if entry.plugin.Client == claudeClient && !entry.plugin.Toggleable {
				m.ext.notice = "This Claude plugin is read-only."
				return m, nil, true
			}
			cp := *entry.plugin
			m.ext.removeKind = "plugin"
			m.ext.pendingPluginScopeKey = scopeKey
			m.ext.removePlugin = &cp
			m.screen = "extensions-remove-confirm"
		}
		return m, nil, true

	case "ext:remove-confirm":
		return m.extensionsRemoveConfirm(svc, scope, scopeKey, gen)

	case "ext:test":
		entry, ok := m.selectedExtEntry()
		if !ok || svc == nil {
			return m, nil, true
		}
		switch entry.kind {
		case "client-hook", "ws-hook":
			return m.extensionsTestHook(svc, scope, scopeKey, gen, entry)
		case "mcp":
			return m.extensionsProbeMCP(svc, scope, scopeKey, gen, entry.mcp)
		}
		return m, nil, true

	case "ext:editor":
		itemPath := ""
		if entry, ok := m.selectedExtEntry(); ok {
			switch entry.kind {
			case "bridge":
				if entry.bridge.ID == hookBridgeIDHerdrNotifications {
					m.openHerdrNotifEditor(*entry.bridge)
					return m, nil, true
				}
				itemPath = entry.bridge.ConfigPath
			case "client-hook":
				if entry.clientHook.ReadOnly {
					m.ext.notice = "Plugin-managed entries are read-only; manage the parent plugin in 4 Plugins."
					m.ext.noticeWarn = true
					return m, nil, true
				}
				itemPath = entry.clientHook.ConfigPath
			case "ws-hook":
				itemPath = entry.wsHook.ConfigPath
			case "mcp":
				if entry.mcp.ReadOnly {
					m.ext.notice = "Plugin-managed entries are read-only; manage the parent plugin in 4 Plugins."
					m.ext.noticeWarn = true
					return m, nil, true
				}
				itemPath = entry.mcp.ConfigPath
			case "rule":
				itemPath = entry.rule.Path
			}
		}
		if svc == nil {
			return m, nil, true
		}
		cat := m.activeExtCategory()
		if cat == extCatRules && itemPath == "" {
			return m, nil, true
		}
		var path string
		var editor *exec.Cmd
		prepare := func() error {
			var err error
			path, err = svc.ResolveExtensionConfigPathV2(m.refreshContext, scope, cat, itemPath)
			if err != nil {
				return err
			}
			if strings.TrimSpace(path) == "" {
				return fmt.Errorf("no editable configuration file path for the selected item")
			}
			editor, err = svc.ExtensionEditorCommand(context.Background(), path)
			return err
		}
		launch := func(n *harborModel, err error) tea.Cmd {
			if err != nil {
				n.ext.notice = err.Error()
				n.ext.noticeWarn = true
				return nil
			}
			return execTerminalProcess(editor, func(err error) tea.Msg {
				return appExtEditorDone{scopeKey: scopeKey, category: cat, path: path, err: err}
			})
		}
		if cat == extCatRules {
			return m.serviceTask(prepare, launch)
		}
		cmd := launch(&m, prepare())
		return m, cmd, true
	}

	if next, cmd, handled := m.extensionsSkillsActivate(id, svc, scope, scopeKey, gen); handled {
		return next, cmd, true
	}
	if next, cmd, handled := m.extensionsHooksActivate(id, svc, scope, scopeKey, gen); handled {
		return next, cmd, true
	}
	if next, cmd, handled := m.extensionsMCPActivate(id, svc, scope, scopeKey, gen); handled {
		return next, cmd, true
	}
	if next, cmd, handled := m.extensionsPluginsActivate(id, svc, scope, scopeKey, gen); handled {
		return next, cmd, true
	}
	return m, nil, true
}

func (m harborModel) extensionsAddConfirm(svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64) (tea.Model, tea.Cmd, bool) {
	value := strings.TrimSpace(m.input.Value())
	if svc == nil {
		m.ext.notice = "Extensions service is unavailable."
		return m, nil, true
	}
	switch m.ext.addKind {
	case "rules":
		target := m.ext.rulesTargets[m.ext.rulesTargetCursor]
		if _, err := target.file(value); err != nil {
			m.ext.notice = err.Error()
			m.ext.noticeWarn = true
			return m, nil, true
		}
		var path string
		return m.serviceTask(func() error {
			var err error
			path, err = svc.CreateRulesV2(m.refreshContext, scope, target, value)
			return err
		}, func(n *harborModel, err error) tea.Cmd {
			if err != nil {
				n.ext.notice = err.Error()
				n.ext.noticeWarn = true
				return nil
			}
			n.screen = "extensions"
			n.input.Blur()
			name := filepath.Base(path)
			if target.suffix == "/agent.md" {
				name = value
			}
			n.ext.notice = "Created " + name + "."
			n.ext.noticeWarn = false
			n.invalidateCategoryCacheForScope(scopeKey, extCatRules)
			return n.beginCurrentCategoryLoad(true)
		})

	case "", "skill":
		if !skillInputIsSource(value) {
			m.ext.discoverQuery = value
			m.ext.discoverTarget = normalizeSkillInstallTarget(scope, m.ext.addTarget)
			if value == "" {
				return m.extensionsActivate("ext:discover")
			}
			m.screen = "extensions-discover"
			return m.extensionsActivate("ext:discover-search")
		}
		target := normalizeSkillInstallTarget(scope, m.ext.addTarget)
		m.screen = "extensions"
		m.input.Blur()
		m.ext.busyText = fmt.Sprintf("Installing %s…", value)
		return m, func() tea.Msg {
			res, err := svc.InstallSkillV2(context.Background(), scope, value, target)
			return appExtSkillActionDone{generation: gen, scopeKey: scopeKey, action: "install", target: value, catalogIndex: -1, result: &res, err: err}
		}, true

	case "plugin":
		if (scope.EnvKind == extEnvClaude || m.ext.pendingPluginScopeKey != "") && m.ext.pendingPluginScopeKey != scopeKey {
			m.screen = "extensions"
			m.input.Blur()
			m.ext.notice = "Profile changed; plugin installation cancelled."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		if value == "" {
			m.ext.notice = "Enter a plugin ID, local path, or Git URL."
			if scope.EnvKind == extEnvClaude {
				m.ext.notice = "Enter a trusted plugin ID: name@marketplace."
			}
			return m, nil, true
		}
		m.screen = "extensions"
		m.input.Blur()
		m.ext.busyText = fmt.Sprintf("Installing plugin %s…", value)
		return m, func() tea.Msg {
			outcome, err := svc.RunPluginActionV2(context.Background(), scope, "add", value)
			return appExtPluginActionDone{generation: gen, scopeKey: scopeKey, action: "add", target: value, catalogIndex: -1, outcome: outcome, err: err}
		}, true

	case "marketplace":
		if scope.EnvKind != extEnvCodex && scope.EnvKind != extEnvClaude {
			m.screen = "extensions-marketplaces"
			m.input.Blur()
			m.ext.pendingMarketplaceScope = extensionScope{}
			m.ext.notice = "Select a Codex or Claude Profile to add a marketplace."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		if m.ext.pendingMarketplaceScope.EnvKind == "" || !normalizeExtensionScope(m.ext.pendingMarketplaceScope).Equal(scope) {
			m.screen = "extensions-marketplaces"
			m.input.Blur()
			m.ext.pendingMarketplaceScope = extensionScope{}
			m.ext.notice = "Scope changed before adding marketplace; cancelled."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		if value == "" {
			m.ext.notice = "Enter a Git URL or local marketplace path."
			if scope.EnvKind == extEnvClaude {
				m.ext.notice = "Enter an absolute path to a trusted local marketplace."
			}
			return m, nil, true
		}
		capturedScope := normalizeExtensionScope(scope)
		capturedScopeKey := capturedScope.scopeKey()
		m.ext.pendingMarketplaceScope = extensionScope{}
		m.screen = "extensions-marketplaces"
		m.input.Blur()
		m.ext.busyText = fmt.Sprintf("Adding marketplace %s…", value)
		return m, func() tea.Msg {
			outcome, err := svc.RunPluginActionV2(context.Background(), capturedScope, "marketplace-add", value)
			return appExtPluginActionDone{generation: gen, scopeKey: capturedScopeKey, action: "marketplace-add", target: value, catalogIndex: -1, outcome: outcome, err: err}
		}, true

	case "agy-validate":
		if scope.EnvKind != extEnvAGY {
			m.screen = "extensions-marketplaces"
			m.input.Blur()
			m.ext.notice = "Switch to Antigravity to validate a plugin or marketplace."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		if value == "" {
			m.ext.notice = "Enter a plugin directory, plugin.json, .zip, marketplace.json, or URL."
			return m, nil, true
		}
		m.screen = "extensions-marketplaces"
		m.input.Blur()
		m.ext.busyText = fmt.Sprintf("Validating %s…", value)
		return m, func() tea.Msg {
			outcome, err := svc.RunPluginActionV2(context.Background(), scope, "validate", value)
			return appExtPluginActionDone{generation: gen, scopeKey: scopeKey, action: "validate", target: value, catalogIndex: -1, outcome: outcome, err: err}
		}, true

	case "agy-link":
		if scope.EnvKind != extEnvAGY {
			m.screen = "extensions-marketplaces"
			m.input.Blur()
			m.ext.notice = "Switch to Antigravity to generate a marketplace link."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		if _, _, err := parseAGYPluginLinkTarget(value); err != nil {
			m.ext.notice = "Enter '<marketplace> <target>' (e.g. team /path/to/plugin)."
			return m, nil, true
		}
		m.screen = "extensions-marketplaces"
		m.input.Blur()
		m.ext.busyText = fmt.Sprintf("Generating link for %s…", value)
		return m, func() tea.Msg {
			outcome, err := svc.RunPluginActionV2(context.Background(), scope, "link", value)
			return appExtPluginActionDone{generation: gen, scopeKey: scopeKey, action: "link", target: value, catalogIndex: -1, outcome: outcome, err: err}
		}, true
	}
	return m, nil, true
}

func (m harborModel) extensionsRemoveConfirm(svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64) (tea.Model, tea.Cmd, bool) {
	if svc == nil {
		m.screen = "extensions"
		return m, nil, true
	}
	kind := m.ext.removeKind
	m.ext.removeKind = ""
	switch kind {
	case "skill":
		if m.ext.removeSkill == nil {
			m.screen = "extensions"
			return m, nil, true
		}
		target := *m.ext.removeSkill
		m.ext.removeSkill = nil
		m.screen = "extensions"
		m.ext.busyText = fmt.Sprintf("Removing %s…", target.Name)
		return m, func() tea.Msg {
			err := svc.RemoveSkillV2(context.Background(), scope, target)
			return appExtSkillActionDone{generation: gen, scopeKey: scopeKey, action: "remove", target: target.Name, err: err}
		}, true

	case "client-hook":
		if m.ext.removeClientHook == nil {
			m.screen = "extensions"
			return m, nil, true
		}
		target := *m.ext.removeClientHook
		m.ext.removeClientHook = nil
		m.screen = "extensions"
		m.ext.busyText = fmt.Sprintf("Removing hook %s…", target.Name)
		return m, func() tea.Msg {
			err := svc.RemoveClientHookV2(context.Background(), scope, target)
			return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "remove", target: target.Name, err: err}
		}, true

	case "ws-hook":
		if m.ext.removeWorkspaceHook == nil {
			m.screen = "extensions"
			return m, nil, true
		}
		target := *m.ext.removeWorkspaceHook
		m.ext.removeWorkspaceHook = nil
		m.screen = "extensions"
		m.ext.busyText = fmt.Sprintf("Removing workspace hook %s…", target.Name)
		return m, func() tea.Msg {
			err := svc.RemoveWorkspaceHookV2(context.Background(), target.ID)
			return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "remove", target: target.Name, err: err}
		}, true

	case "mcp":
		if m.ext.removeMCP == nil {
			m.screen = "extensions"
			return m, nil, true
		}
		target := *m.ext.removeMCP
		m.ext.removeMCP = nil
		m.screen = "extensions"
		m.ext.busyText = fmt.Sprintf("Removing MCP %s…", target.Name)
		return m, func() tea.Msg {
			err := svc.RemoveMCPV2(context.Background(), scope, target)
			return appExtMCPActionDone{generation: gen, scopeKey: scopeKey, action: "remove", target: target.Name, serverID: target.ID, err: err}
		}, true

	case "plugin":
		if m.ext.removePlugin == nil {
			m.screen = "extensions"
			return m, nil, true
		}
		target := *m.ext.removePlugin
		m.ext.removePlugin = nil
		m.screen = "extensions"
		if (target.Client == claudeClient || scope.EnvKind == extEnvClaude || m.ext.pendingPluginScopeKey != "") && m.ext.pendingPluginScopeKey != scopeKey {
			m.ext.notice = "Profile changed; plugin removal cancelled."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		arg := target.ID
		if strings.EqualFold(target.Client, agyClient) && target.Name != "" {
			arg = target.Name
		}
		m.ext.busyText = fmt.Sprintf("Uninstalling %s…", target.Name)
		return m, func() tea.Msg {
			outcome, err := svc.RunPluginActionV2(context.Background(), scope, "remove", arg)
			return appExtPluginActionDone{generation: gen, scopeKey: scopeKey, action: "remove", target: target.Name, catalogIndex: -1, outcome: outcome, err: err}
		}, true

	case "marketplace":
		if m.ext.removeMarketplace == nil {
			m.ext.pendingMarketplaceScope = extensionScope{}
			m.screen = "extensions-marketplaces"
			return m, nil, true
		}
		pendingScope := normalizeExtensionScope(m.ext.pendingMarketplaceScope)
		target := *m.ext.removeMarketplace
		m.ext.removeMarketplace = nil
		m.ext.pendingMarketplaceScope = extensionScope{}
		m.screen = "extensions-marketplaces"
		if pendingScope.EnvKind != extEnvCodex || !pendingScope.Equal(scope) {
			m.ext.notice = "Scope changed before confirming marketplace removal; cancelled."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		pendingScopeKey := pendingScope.scopeKey()
		m.ext.busyText = fmt.Sprintf("Removing marketplace %s…", target.Name)
		return m, func() tea.Msg {
			outcome, err := svc.RunPluginActionV2(context.Background(), pendingScope, "marketplace-remove", target.Name)
			return appExtPluginActionDone{generation: gen, scopeKey: pendingScopeKey, action: "marketplace-remove", target: target.Name, catalogIndex: -1, outcome: outcome, err: err}
		}, true
	}
	m.screen = "extensions"
	return m, nil, true
}
