package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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

	skills  *skillSnapshot
	hooks   *hooksSnapshot
	mcp     *mcpSnapshot
	plugins *pluginsSnapshot

	hookDryRuns map[string]clientHookDryRunResult
	wsHookTests map[string]workspaceHookRunResult
	mcpProbes   map[string]mcpProbeResult

	// Project directory picker
	projectChoices []string
	projectCursor  int

	// Skills Discover
	discoverQuery      string
	discoverSearching  bool
	discoverLoading    bool
	discoverGeneration uint64
	discoverResults    []skillCatalogItem
	discoverCursor     int
	discoverScroll     int
	discoverErr        string
	discoverSubmitted  bool
	discoverTarget     skillInstallTarget

	// Generic Add subscreen (skill / plugin / marketplace)
	addKind   string
	addTarget skillInstallTarget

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
	hookTemplateToProject bool

	// Workspace hook add form
	wsHookName          string
	wsHookCommand       string
	wsHookEvents        string
	wsHookMinDur        int
	wsHookOnlyUnfocused bool
	wsHookCursor        int

	// MCP add form
	mcpAddName   string
	mcpAddTarget string
	mcpAddCursor int

	// MCP cross-env copy
	mcpCopySource       *mcpServerItem
	mcpCopyTargets      []extensionScope
	mcpCopyTargetCursor int
	mcpCopyTargetScope  *extensionScope
	mcpCopyPlan         *mcpCopyPlan
	mcpCopyLoading      bool
	mcpCopyErr          string
	mcpCopyGen          uint64

	// Plugins Discover
	pluginCatalog          *pluginCatalogResult
	pluginCatalogScopeKey  string
	pluginCatalogLoading   bool
	pluginCatalogGen       uint64
	pluginCatalogFilter    string
	pluginCatalogSearching bool
	pluginCatalogMarket    string
	pluginCatalogCursor    int
	pluginCatalogScroll    int

	// Marketplaces
	marketplaces            []pluginMarketplaceItem
	marketplacesScopeKey    string
	marketplacesNotice      string
	marketplacesLoading     bool
	marketplacesErr         string
	marketplacesGen         uint64
	marketplacesCursor      int
	pendingMarketplaceScope extensionScope

	// Cross-Profile Plugin Sync
	pluginSyncSources      []profile
	pluginSyncSourceCursor int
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
	case "extensions-add", "extensions-mcp-add":
		return true
	case "extensions-workspace-hook-add":
		return m.ext.wsHookCursor <= 2
	default:
		return false
	}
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
			if cp.Client == agyClient {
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

func (m harborModel) extCodexProfiles() []profile {
	var out []profile
	for _, p := range m.profiles {
		if _, err := bindingOf(p, "codex"); err == nil {
			out = append(out, p)
		}
	}
	return out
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

func availableSkillInstallTargets(scope extensionScope) []skillInstallTarget {
	scope = normalizeExtensionScope(scope)
	targets := []skillInstallTarget{skillInstallSharedGlobal}
	if scope.EnvKind == extEnvCodex || scope.EnvKind == extEnvAGY {
		targets = append(targets, skillInstallEnvOnly)
	}
	if scope.normalizedProjectDir() != "" {
		targets = append(targets, skillInstallProject)
	}
	return targets
}

func normalizeSkillInstallTarget(scope extensionScope, target skillInstallTarget) skillInstallTarget {
	for _, cand := range availableSkillInstallTargets(scope) {
		if cand == target {
			return cand
		}
	}
	return skillInstallSharedGlobal
}

func nextSkillInstallTarget(scope extensionScope, current skillInstallTarget) skillInstallTarget {
	targets := availableSkillInstallTargets(scope)
	cur := normalizeSkillInstallTarget(scope, current)
	for i, cand := range targets {
		if cand == cur {
			return targets[(i+1)%len(targets)]
		}
	}
	return skillInstallSharedGlobal
}

func (m harborModel) describeSkillInstallTarget(scope extensionScope, target skillInstallTarget) (shortLabel, pathHint, clientsHint string) {
	scope = normalizeExtensionScope(scope)
	target = normalizeSkillInstallTarget(scope, target)
	switch target {
	case skillInstallEnvOnly:
		switch scope.EnvKind {
		case extEnvCodex:
			profileName := ""
			if scope.Binding != nil {
				profileName = strings.TrimSpace(m.profileShortLabel(scope.Binding))
			}
			clients := "Codex only"
			if profileName != "" {
				clients = "Codex · " + profileName + " only"
			}
			return "This Profile", "$CODEX_HOME/skills", clients
		case extEnvAGY:
			return "AGY only", "~/.gemini/config/skills", "Antigravity only"
		}
	case skillInstallProject:
		repo := m.extScopeProjectLabel(scope.ProjectDir, true)
		path := ".agents/skills"
		if repo != "" {
			path = repo + "/.agents/skills"
		}
		return "Project", path, "This project · Codex + AGY"
	}
	return "Shared", "~/.agents/skills", "Codex + AGY"
}

func (m harborModel) skillInstallTargetFullLabel(scope extensionScope, target skillInstallTarget) string {
	scope = normalizeExtensionScope(scope)
	target = normalizeSkillInstallTarget(scope, target)
	switch target {
	case skillInstallEnvOnly:
		shortLabel, _, _ := m.describeSkillInstallTarget(scope, target)
		return shortLabel
	case skillInstallProject:
		return "Current Project"
	default:
		return "Shared Global"
	}
}

func (m harborModel) renderSkillInstallTargetLine(p *uiPage, hitID string, target skillInstallTarget, switchKey string) {
	scope := normalizeExtensionScope(m.ext.scope)
	target = normalizeSkillInstallTarget(scope, target)
	shortLabel, pathHint, clientsHint := m.describeSkillInstallTarget(scope, target)
	fullLabel := cleanUI(m.skillInstallTargetFullLabel(scope, target))
	shortLabel = cleanUI(shortLabel)
	pathHint = cleanUI(pathHint)
	clientsHint = cleanUI(clientsHint)
	canSwitch := len(availableSkillInstallTargets(scope)) > 1

	maxW := max(1, p.Width-2)
	prefixPlain := "Target: "
	detailPlain := pathHint + " · " + clientsHint
	if pathHint == "" {
		detailPlain = clientsHint
	} else if clientsHint == "" {
		detailPlain = pathHint
	}

	suffixPlain := ""
	if canSwitch && switchKey != "" {
		suffixPlain = fmt.Sprintf("  [%s to switch]", switchKey)
	}

	labelPlain := fullLabel
	shownDetail := detailPlain

	measure := func(lbl, det, suf string) int {
		w := ansi.StringWidth(prefixPlain) + ansi.StringWidth(lbl) + ansi.StringWidth(suf)
		if det != "" {
			w += 3 + ansi.StringWidth(det) // " (" + det + ")"
		}
		return w
	}

	if measure(labelPlain, shownDetail, suffixPlain) > maxW {
		labelPlain = shortLabel
		if measure(labelPlain, shownDetail, suffixPlain) > maxW && canSwitch && switchKey != "" {
			shortSuffix := fmt.Sprintf(" [%s]", switchKey)
			if measure(labelPlain, shownDetail, shortSuffix) <= maxW {
				suffixPlain = shortSuffix
			} else {
				suffixPlain = shortSuffix
				fixed := ansi.StringWidth(prefixPlain) + ansi.StringWidth(labelPlain) + ansi.StringWidth(suffixPlain)
				if shownDetail != "" && maxW-fixed >= 6 {
					shownDetail = ansi.Truncate(shownDetail, maxW-fixed-3, "…")
				} else {
					shownDetail = ""
				}
			}
		} else if measure(labelPlain, shownDetail, suffixPlain) > maxW {
			fixed := ansi.StringWidth(prefixPlain) + ansi.StringWidth(labelPlain) + ansi.StringWidth(suffixPlain)
			if shownDetail != "" && maxW-fixed >= 6 {
				shownDetail = ansi.Truncate(shownDetail, maxW-fixed-3, "…")
			} else {
				shownDetail = ""
			}
		}
	}

	labelStyle := fg("brand").Bold(true)
	if canSwitch && m.uiHover == hitID {
		labelStyle = labelStyle.Underline(true)
	}
	var line strings.Builder
	line.WriteString(paint(fg("muted"), prefixPlain))
	line.WriteString(paint(labelStyle, labelPlain))
	if shownDetail != "" {
		line.WriteString(paint(fg("muted"), " ("))
		line.WriteString(paint(fg("text"), shownDetail))
		line.WriteString(paint(fg("muted"), ")"))
	}
	if suffixPlain != "" {
		line.WriteString(paint(fg("muted"), suffixPlain))
	}

	y := len(p.Lines)
	p.line(line.String())
	if canSwitch && hitID != "" {
		plainW := measure(labelPlain, shownDetail, suffixPlain)
		p.hit(hitID, 1, y, min(maxW, plainW), 1)
	}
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
		m.ext.mcpProbes = nil
		m.ext.pluginCatalog = nil
		m.ext.pluginCatalogScopeKey = ""
		m.clearMarketplacesState()
		m.syncActiveSnapshotsFromCache()
	}
}

func (m *harborModel) clearMarketplacesState() {
	m.ext.marketplaces = nil
	m.ext.marketplacesScopeKey = ""
	m.ext.marketplacesNotice = ""
	m.ext.marketplacesErr = ""
	m.ext.marketplacesLoading = false
	m.ext.marketplacesCursor = 0
	m.ext.pendingMarketplaceScope = extensionScope{}
	if m.ext.removeKind == "marketplace" {
		m.ext.removeKind = ""
	}
	m.ext.removeMarketplace = nil
}

func (m harborModel) currentMarketplaces() []pluginMarketplaceItem {
	if len(m.ext.marketplaces) == 0 || m.ext.marketplacesScopeKey != m.ext.scope.scopeKey() {
		return nil
	}
	return m.ext.marketplaces
}

func (m harborModel) skillIsAGYOnlyInCodex(s skillEntry) bool {
	if m.ext.scope.EnvKind != extEnvCodex {
		return false
	}
	if !s.Visibility.CodexVisible && s.Visibility.AGYVisible {
		return true
	}
	return !s.Toggleable && strings.Contains(strings.ToLower(s.Scope), "agy")
}

func (m harborModel) skillIsCodexOnlyInAGY(s skillEntry) bool {
	if m.ext.scope.EnvKind != extEnvAGY {
		return false
	}
	if !s.Visibility.AGYVisible && s.Visibility.CodexVisible {
		return true
	}
	return !s.Toggleable && !s.Visibility.AGYVisible && strings.Contains(strings.ToLower(s.Scope), "codex")
}

func (m harborModel) skillIsOtherClientOnly(s skillEntry) bool {
	return m.skillIsAGYOnlyInCodex(s) || m.skillIsCodexOnlyInAGY(s)
}

func skillIsCodexSystem(s skillEntry) bool {
	sc := strings.ToLower(strings.TrimSpace(s.Scope))
	src := strings.ToLower(strings.TrimSpace(s.Source))
	return sc == "codex-system" || sc == "system" || src == "codex (system)"
}

func skillPluginGroupName(s skillEntry) string {
	sc := strings.ToLower(strings.TrimSpace(s.Scope))
	src := strings.TrimSpace(s.Source)
	srcLower := strings.ToLower(src)
	if strings.HasPrefix(srcLower, "plugin (") && strings.HasSuffix(src, ")") {
		name := strings.TrimSpace(src[len("plugin (") : len(src)-1])
		if name != "" {
			return name
		}
	}
	if strings.HasPrefix(srcLower, "plugin:") {
		name := strings.TrimSpace(src[len("plugin:"):])
		if name != "" {
			return name
		}
	}
	if sc == "codex-plugin" {
		return "plugin"
	}
	return ""
}

func (m *harborModel) openHerdrNotifEditor(b hookBridgeItem) {
	del, delay, snd := parseHerdrNotifBridge(b)
	m.ext.notifDelivery = del
	m.ext.notifDelay = delay
	m.ext.notifSound = snd
	m.ext.notifCursor = 0
	m.ext.notice = ""
	m.ext.noticeWarn = false
	m.screen = "extensions-herdr-notif"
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
}

func (m *harborModel) invalidateCurrentCategoryCache() {
	key := m.ext.scope.scopeKey()
	switch m.activeExtCategory() {
	case extCatSkills:
		delete(m.ext.skillsCache, key)
	case extCatHooks:
		delete(m.ext.hooksCache, key)
	case extCatMCP:
		delete(m.ext.mcpCache, key)
	case extCatPlugins:
		delete(m.ext.pluginsCache, key)
	}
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
	if cat == extCatRules {
		m.ext.loading = false
		m.ext.err = ""
		return nil
	}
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
	}
	return nil
}

func (m *harborModel) switchExtensionScope(next extensionScope) tea.Cmd {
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
	m.ext.mcpProbes = nil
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

// --- List Row Models & Filtering ---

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

	kind       string // "skill", "skill-fold", "bridge", "client-hook", "ws-hook", "mcp", "plugin"
	skill      *skillEntry
	bridge     *hookBridgeItem
	clientHook *clientHookItem
	wsHook     *workspaceHookEntry
	mcp        *mcpServerItem
	plugin     *pluginEntry
}

func (e extListEntry) height() int {
	if e.isHeader || e.isFold {
		return 1
	}
	return 2
}

func (m harborModel) filteredSkills() (builtIn []skillEntry, installed []skillEntry) {
	if m.ext.skills == nil {
		return nil, nil
	}
	items := m.ext.skills.Skills
	if strings.TrimSpace(m.ext.filter) != "" {
		texts := make([]string, len(items))
		for i, it := range items {
			texts[i] = it.Name + " " + it.Description + " " + it.Source + " " + it.Scope + " " + it.Visibility.Summary
		}
		hits := searchMatches(m.ext.filter, texts)
		filtered := make([]skillEntry, 0, len(hits))
		for _, h := range hits {
			filtered = append(filtered, items[h.Index])
		}
		items = filtered
	}
	for _, it := range items {
		if it.IsBuiltIn {
			builtIn = append(builtIn, it)
		} else {
			installed = append(installed, it)
		}
	}
	return builtIn, installed
}

func (m harborModel) filteredHooks() (bridges []hookBridgeItem, clientHooks []clientHookItem, wsHooks []workspaceHookEntry) {
	if m.ext.hooks == nil {
		return nil, nil, nil
	}
	q := strings.TrimSpace(m.ext.filter)
	if q == "" {
		return m.ext.hooks.Bridges, m.ext.hooks.ClientHooks, m.ext.hooks.WorkspaceHooks
	}
	if len(m.ext.hooks.Bridges) > 0 {
		texts := make([]string, len(m.ext.hooks.Bridges))
		for i, b := range m.ext.hooks.Bridges {
			texts[i] = b.Name + " " + b.Summary + " " + b.Status
		}
		for _, h := range searchMatches(q, texts) {
			bridges = append(bridges, m.ext.hooks.Bridges[h.Index])
		}
	}
	if len(m.ext.hooks.ClientHooks) > 0 {
		texts := make([]string, len(m.ext.hooks.ClientHooks))
		for i, c := range m.ext.hooks.ClientHooks {
			texts[i] = c.Name + " " + c.Event + " " + c.Matcher + " " + c.Command + " " + c.Source
		}
		for _, h := range searchMatches(q, texts) {
			clientHooks = append(clientHooks, m.ext.hooks.ClientHooks[h.Index])
		}
	}
	if len(m.ext.hooks.WorkspaceHooks) > 0 {
		texts := make([]string, len(m.ext.hooks.WorkspaceHooks))
		for i, w := range m.ext.hooks.WorkspaceHooks {
			texts[i] = w.Name + " " + w.ID + " " + w.Command + " " + strings.Join(w.Events, " ")
		}
		for _, h := range searchMatches(q, texts) {
			wsHooks = append(wsHooks, m.ext.hooks.WorkspaceHooks[h.Index])
		}
	}
	return bridges, clientHooks, wsHooks
}

func (m harborModel) filteredMCP() (primary []mcpServerItem, plugin []mcpServerItem) {
	if m.ext.mcp == nil {
		return nil, nil
	}
	items := m.ext.mcp.Servers
	if q := strings.TrimSpace(m.ext.filter); q != "" {
		texts := make([]string, len(items))
		for i, s := range items {
			texts[i] = s.Name + " " + s.Transport + " " + s.Command + " " + s.URL + " " + s.Source
		}
		hits := searchMatches(q, texts)
		filtered := make([]mcpServerItem, 0, len(hits))
		for _, h := range hits {
			filtered = append(filtered, items[h.Index])
		}
		items = filtered
	}
	for _, s := range items {
		if s.ReadOnly || strings.HasPrefix(strings.ToLower(s.Source), "plugin:") {
			plugin = append(plugin, s)
		} else {
			primary = append(primary, s)
		}
	}
	return primary, plugin
}

func (m harborModel) filteredPlugins() []pluginEntry {
	if m.ext.plugins == nil {
		return nil
	}
	items := m.ext.plugins.Plugins
	if q := strings.TrimSpace(m.ext.filter); q != "" {
		texts := make([]string, len(items))
		for i, p := range items {
			texts[i] = p.Name + " " + p.ID + " " + p.Description + " " + p.Marketplace + " " + p.Source
		}
		hits := searchMatches(q, texts)
		filtered := make([]pluginEntry, 0, len(hits))
		for _, h := range hits {
			filtered = append(filtered, items[h.Index])
		}
		return filtered
	}
	return items
}

func (m harborModel) extBuildEntries() ([]extListEntry, int, int) {
	var entries []extListEntry
	vTop, flatIdx := 0, 0
	addHeader := func(title, meta string) {
		entries = append(entries, extListEntry{isHeader: true, title: title, meta: meta, top: vTop})
		vTop++
	}

	switch m.activeExtCategory() {
	case extCatSkills:
		builtIn, installed := m.filteredSkills()
		filtering := strings.TrimSpace(m.ext.filter) != ""

		type pluginSkillGroup struct {
			name   string
			skills []skillEntry
		}
		var mySkills []skillEntry
		var systemSkills []skillEntry
		var otherSkills []skillEntry
		pluginByLower := map[string]int{}
		var pluginGroups []pluginSkillGroup
		totalPluginSkills := 0

		for _, it := range installed {
			switch {
			case skillPluginGroupName(it) != "":
				pName := skillPluginGroupName(it)
				key := strings.ToLower(pName)
				idx, ok := pluginByLower[key]
				if !ok {
					idx = len(pluginGroups)
					pluginByLower[key] = idx
					pluginGroups = append(pluginGroups, pluginSkillGroup{name: pName})
				}
				pluginGroups[idx].skills = append(pluginGroups[idx].skills, it)
				totalPluginSkills++
			case skillIsCodexSystem(it):
				systemSkills = append(systemSkills, it)
			case m.skillIsOtherClientOnly(it):
				otherSkills = append(otherSkills, it)
			default:
				mySkills = append(mySkills, it)
			}
		}
		sort.SliceStable(pluginGroups, func(i, j int) bool {
			return strings.ToLower(pluginGroups[i].name) < strings.ToLower(pluginGroups[j].name)
		})

		addSkillRows := func(skills []skillEntry, firstHasHeader bool, parentFoldKey string) {
			for i := range skills {
				it := skills[i]
				entries = append(entries, extListEntry{
					index:         flatIdx,
					first:         firstHasHeader && i == 0,
					top:           vTop,
					kind:          "skill",
					skill:         &it,
					parentFoldKey: parentFoldKey,
				})
				vTop += 2
				flatIdx++
			}
		}

		if len(builtIn) > 0 {
			addHeader("Built-in", strconv.Itoa(len(builtIn)))
			addSkillRows(builtIn, true, "")
		}

		if len(mySkills) > 0 {
			addHeader("My Skills", strconv.Itoa(len(mySkills)))
			addSkillRows(mySkills, true, "")
		}

		if filtering {
			for _, pg := range pluginGroups {
				if len(pg.skills) == 0 {
					continue
				}
				addHeader("Plugin: "+pg.name, strconv.Itoa(len(pg.skills)))
				addSkillRows(pg.skills, true, "")
			}
			if len(systemSkills) > 0 {
				addHeader("Codex System", strconv.Itoa(len(systemSkills)))
				addSkillRows(systemSkills, true, "")
			}
			if len(otherSkills) > 0 {
				addHeader("Other Client Only", strconv.Itoa(len(otherSkills)))
				addSkillRows(otherSkills, true, "")
			}
		} else {
			if len(pluginGroups) > 0 {
				addHeader("Plugin Skills", strconv.Itoa(totalPluginSkills))
				for i, pg := range pluginGroups {
					foldKey := "plugin:" + pg.name
					expanded := m.ext.expandedSkillGroups[foldKey]
					entries = append(entries, extListEntry{
						isFold:       true,
						foldKey:      foldKey,
						foldTitle:    pg.name,
						foldCount:    len(pg.skills),
						foldExpanded: expanded,
						foldKind:     "plugin",
						foldSkills:   pg.skills,
						index:        flatIdx,
						first:        i == 0,
						top:          vTop,
						kind:         "skill-fold",
					})
					vTop++
					flatIdx++
					if expanded {
						addSkillRows(pg.skills, false, foldKey)
					}
				}
			}
			if len(systemSkills) > 0 {
				addHeader("Codex System", strconv.Itoa(len(systemSkills)))
				foldKey := "codex-system"
				expanded := m.ext.expandedSkillGroups[foldKey]
				entries = append(entries, extListEntry{
					isFold:       true,
					foldKey:      foldKey,
					foldTitle:    "Codex built-in system",
					foldCount:    len(systemSkills),
					foldExpanded: expanded,
					foldKind:     "codex-system",
					foldSkills:   systemSkills,
					index:        flatIdx,
					first:        true,
					top:          vTop,
					kind:         "skill-fold",
				})
				vTop++
				flatIdx++
				if expanded {
					addSkillRows(systemSkills, false, foldKey)
				}
			}
			if len(otherSkills) > 0 {
				addHeader("Other Client Only", strconv.Itoa(len(otherSkills)))
				foldKey := "other:agy"
				foldTitle := "AGY only"
				if m.ext.scope.EnvKind == extEnvAGY {
					foldKey = "other:codex"
					foldTitle = "Codex only"
				}
				expanded := m.ext.expandedSkillGroups[foldKey]
				entries = append(entries, extListEntry{
					isFold:       true,
					foldKey:      foldKey,
					foldTitle:    foldTitle,
					foldCount:    len(otherSkills),
					foldExpanded: expanded,
					foldKind:     "other-client",
					foldSkills:   otherSkills,
					index:        flatIdx,
					first:        true,
					top:          vTop,
					kind:         "skill-fold",
				})
				vTop++
				flatIdx++
				if expanded {
					addSkillRows(otherSkills, false, foldKey)
				}
			}
		}

	case extCatHooks:
		bridges, clientHooks, wsHooks := m.filteredHooks()
		addHeader("Harbor & Herdr System Bridges", strconv.Itoa(len(bridges)))
		for i := range bridges {
			it := bridges[i]
			entries = append(entries, extListEntry{index: flatIdx, first: i == 0, top: vTop, kind: "bridge", bridge: &it})
			vTop += 2
			flatIdx++
		}
		addHeader("Client Lifecycle Hooks", strconv.Itoa(len(clientHooks)))
		for i := range clientHooks {
			it := clientHooks[i]
			entries = append(entries, extListEntry{index: flatIdx, first: i == 0, top: vTop, kind: "client-hook", clientHook: &it})
			vTop += 2
			flatIdx++
		}
		addHeader("Harbor Workspace Event Hooks", strconv.Itoa(len(wsHooks)))
		for i := range wsHooks {
			it := wsHooks[i]
			entries = append(entries, extListEntry{index: flatIdx, first: i == 0, top: vTop, kind: "ws-hook", wsHook: &it})
			vTop += 2
			flatIdx++
		}

	case extCatMCP:
		primary, plugin := m.filteredMCP()
		addHeader("MCP Servers", strconv.Itoa(len(primary)))
		for i := range primary {
			it := primary[i]
			entries = append(entries, extListEntry{index: flatIdx, first: i == 0, top: vTop, kind: "mcp", mcp: &it})
			vTop += 2
			flatIdx++
		}
		if len(plugin) > 0 {
			addHeader("Plugin MCP Servers", strconv.Itoa(len(plugin)))
			for i := range plugin {
				it := plugin[i]
				entries = append(entries, extListEntry{index: flatIdx, first: i == 0, top: vTop, kind: "mcp", mcp: &it})
				vTop += 2
				flatIdx++
			}
		}

	case extCatPlugins:
		plugins := m.filteredPlugins()
		addHeader("Installed Plugins", strconv.Itoa(len(plugins)))
		for i := range plugins {
			it := plugins[i]
			entries = append(entries, extListEntry{index: flatIdx, first: i == 0, top: vTop, kind: "plugin", plugin: &it})
			vTop += 2
			flatIdx++
		}
	}

	return entries, flatIdx, vTop
}

func (m harborModel) selectedExtEntry() (extListEntry, bool) {
	entries, count, _ := m.extBuildEntries()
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
	m.ext.listScroll = max(0, min(m.ext.listScroll, max(0, vTop-bodyH)))
}

func extSplitMetrics(width, bodyH int) (innerW, leftW, rightW int, split bool) {
	innerW = max(1, max(1, width)-2)
	split = width >= 90 && bodyH >= 8
	leftW = innerW
	if split {
		leftW = max(30, innerW*48/100)
		rightW = max(1, innerW-leftW-3) // 3 cols for " │ "
	}
	return innerW, leftW, rightW, split
}

func (m harborModel) extMainGeometry() (top, bodyH, innerW, leftW, rightW int, split bool) {
	// Title + tabs + scope bar + category bar + 3-line search box.
	top = 7
	if m.activeExtCategory() == extCatRules {
		top = 4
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
	innerW, leftW, rightW, split = extSplitMetrics(m.width, bodyH)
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
	m.ext.listScroll = max(0, min(m.ext.listScroll, maxScroll))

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
	m.ext.listScroll = max(0, min(m.ext.listScroll, maxScroll))
}

func (m *harborModel) toggleExtSkillFold(key string) {
	if key == "" {
		return
	}
	if m.ext.expandedSkillGroups == nil {
		m.ext.expandedSkillGroups = map[string]bool{}
	}
	m.ext.expandedSkillGroups[key] = !m.ext.expandedSkillGroups[key]
	m.ext.detailScroll = 0
	entries, count, vTop := m.extBuildEntries()
	for _, e := range entries {
		if e.isFold && e.foldKey == key {
			m.ext.cursor = e.index
			break
		}
	}
	if count == 0 {
		m.ext.cursor = 0
		m.ext.listScroll = 0
		return
	}
	m.ext.cursor = max(0, min(m.ext.cursor, count-1))
	_, bodyH, _, _, _, _ := m.extMainGeometry()
	m.ext.listScroll = max(0, min(m.ext.listScroll, max(0, vTop-bodyH)))
}

func (m *harborModel) collapseExtSkillFold(key string) {
	if key == "" {
		return
	}
	if m.ext.expandedSkillGroups != nil {
		delete(m.ext.expandedSkillGroups, key)
	}
	m.ext.detailScroll = 0
	entries, count, _ := m.extBuildEntries()
	for _, e := range entries {
		if e.isFold && e.foldKey == key {
			m.ext.cursor = e.index
			break
		}
	}
	if count == 0 {
		m.ext.cursor = 0
		m.ext.listScroll = 0
		return
	}
	m.ext.cursor = max(0, min(m.ext.cursor, count-1))
	_, bodyH, _, _, _, _ := m.extMainGeometry()
	m.ensureExtCursorVisible(bodyH)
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
	y := len(p.Lines)
	maxW := max(1, p.Width-2)
	wide := p.Width >= 90

	if wide {
		envVal := cleanUI(m.extScopeEnvLabel(m.ext.scope, false))
		projVal := cleanUI(m.extScopeProjectLabel(m.ext.scope.ProjectDir, false))
		envSegPlain := fmt.Sprintf("Env: ‹ %s ›", envVal)
		projSegPlain := fmt.Sprintf("Project: ‹ %s ›", projVal)
		hintPlain := "(e env · w dir)"

		envStyle := fg("text").Bold(true)
		if m.uiHover == "ext:env" {
			envStyle = envStyle.Underline(true)
		}
		projStyle := fg("value")
		if m.ext.scope.ProjectDir != "" {
			projStyle = fg("text")
		}
		if m.uiHover == "ext:project" {
			projStyle = projStyle.Underline(true)
		}

		envStr := paint(fg("muted"), "Env: ") + paint(fg("brand"), "‹ ") + paint(envStyle, envVal) + paint(fg("brand"), " ›")
		projStr := paint(fg("muted"), "Project: ") + paint(fg("section"), "‹ ") + paint(projStyle, projVal) + paint(fg("section"), " ›")
		leftStr := envStr + "   " + projStr
		leftW := ansi.StringWidth(envSegPlain) + 3 + ansi.StringWidth(projSegPlain)

		xEnv := 1
		wEnv := ansi.StringWidth(envSegPlain)
		xProj := xEnv + wEnv + 3
		wProj := ansi.StringWidth(projSegPlain)

		line := leftStr
		if leftW+2+ansi.StringWidth(hintPlain) <= maxW {
			pad := strings.Repeat(" ", maxW-leftW-ansi.StringWidth(hintPlain))
			line = leftStr + pad + paint(fg("muted"), hintPlain)
		}
		p.line(line)
		p.hit("ext:env", xEnv, y, min(wEnv, maxW), 1)
		if xProj < 1+maxW {
			p.hit("ext:project", xProj, y, min(wProj, max(0, 1+maxW-xProj)), 1)
		}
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

	// Build segments for wide vs narrow so narrow fits 60 cols without wrapping.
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
			if mode == 1 {
				label = c.ShortLabel()
			} else if mode == 2 {
				label = string([]rune(c.ShortLabel())[:1])
			}
			text := fmt.Sprintf("%d %s", c.Number(), label)
			if mode == 0 && c != extCatRules {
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
			} else if m.uiHover == "ext:cat:"+string(c) {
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
		mode = 2
		segs, gap = buildSegs(2)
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

	case "extensions-detail":
		out := []uiAction{}
		if entry, ok := m.selectedExtEntry(); ok {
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
			}
		}
		return append(out, uiAction{ID: "ext:back", Key: "esc", Label: "Back"})

	case "extensions-add":
		confirmLabel := "Install"
		switch m.ext.addKind {
		case "marketplace":
			confirmLabel = "Add source"
		case "agy-validate":
			confirmLabel = "Validate"
		case "agy-link":
			confirmLabel = "Link"
		}
		actions := []uiAction{
			{ID: "ext:add-confirm", Key: "enter", Label: confirmLabel, Primary: true},
		}
		if m.ext.addKind == "skill" && len(availableSkillInstallTargets(m.ext.scope)) > 1 {
			shortLabel, _, _ := m.describeSkillInstallTarget(m.ext.scope, m.ext.addTarget)
			actions = append(actions, uiAction{ID: "ext:add-dest", Key: "tab", Label: "Target: " + shortLabel})
		}
		return append(actions, uiAction{ID: "ext:back", Key: "esc", Label: "Cancel"})

	case "extensions-remove-confirm":
		return []uiAction{
			{ID: "ext:remove-confirm", Key: "y", Label: "Confirm remove"},
			{ID: "ext:back", Key: "esc", Label: "Cancel"},
		}
	}

	// Main "extensions" screen actions by category.
	cat := m.activeExtCategory()
	entry, hasSel := m.selectedExtEntry()
	switch cat {
	case extCatRules:
		return []uiAction{
			{ID: "ext:env", Key: "e", Label: "Env"},
			{ID: "ext:project", Key: "w", Label: "Dir"},
		}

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
		}
		actions = append(actions, uiAction{ID: "ext:add", Key: "a", Label: "Add"})
		if hasSel {
			actions = append(actions, uiAction{ID: "ext:mcp-copy", Key: "y", Label: "Copy Env"})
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
		if hasSel && entry.plugin.Installed {
			actions = append(actions, uiAction{ID: "ext:remove", Key: "x", Label: "Remove"})
		}
		actions = append(actions,
			uiAction{ID: "ext:env", Key: "e", Label: "Env"},
			uiAction{ID: "ext:project", Key: "w", Label: "Dir"},
			uiAction{ID: "ext:refresh", Key: "r", Label: "Refresh"},
		)
		return actions
	}
	return nil
}

// --- Page Rendering ---

func (m harborModel) extensionsPage() (uiPage, bool) {
	if m.screen != "extensions" && !strings.HasPrefix(m.screen, "extensions-") {
		return uiPage{}, false
	}
	if !m.ext.initialized {
		copy := m
		copy.ensureExtensionsScope()
		m = copy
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
	if cat == extCatRules {
		p.line("")
		p.emptyState("Rules (AGENTS.md / GEMINI.md) and custom agents management pending.")
		p.shortcuts(m.extensionsActions(), "")
		p.Hint = "Tab/1-5 category · " + tabHint + " · ? help"
		return p.finish(0), true
	}

	placeholder := "Filter installed skills"
	switch cat {
	case extCatHooks:
		placeholder = "Filter hooks"
	case extCatMCP:
		placeholder = "Filter MCP servers"
	case extCatPlugins:
		placeholder = "Filter installed plugins"
	}
	p.search(m.ext.filter, placeholder, m.ext.searching, m.input)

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
	top := len(p.Lines)
	// Reserve 1 line for notice/status strip below the body.
	bodyH := max(1, m.height-top-footerLines-1)

	innerW, leftW, rightW, split := extSplitMetrics(p.Width, bodyH)
	_ = innerW

	entries, flatCount, vTop := m.extBuildEntries()
	leftNeedsRail := vTop > bodyH
	leftPageW := leftW + 2
	if split && leftNeedsRail {
		leftPageW = leftW + 1
	}
	left := newUIPage(leftPageW, bodyH)
	scrollTop := max(0, min(m.ext.listScroll, max(0, vTop-bodyH)))

	hasSnap := m.currentCategoryHasSnapshot()
	if m.ext.loading && !hasSnap {
		left.emptyState(fmt.Sprintf("Loading %s…", cat.Label()))
	} else if m.ext.err != "" && !hasSnap {
		for _, r := range strings.Split(ansi.Wrap(cleanUI(m.ext.err), max(1, leftW), ""), "\n") {
			left.line(paint(fg("warn"), r))
		}
	} else {
		cursor := 0
		if flatCount > 0 {
			cursor = max(0, min(m.ext.cursor, flatCount-1))
		}

		railReserve := 0
		if leftNeedsRail {
			railReserve = 1
		}
		lineW := max(1, leftW-railReserve)
		bandPage := newUIPage(lineW+2, 4)

		for _, e := range entries {
			h := e.height()
			if e.top+h <= scrollTop || e.top >= scrollTop+bodyH {
				continue
			}
			if e.isHeader {
				if e.top >= scrollTop && len(left.Lines) < bodyH {
					bandPage.Lines = nil
					bandPage.groupBand(e.title, e.meta)
					if len(bandPage.Lines) > 0 {
						left.line(bandPage.Lines[0])
					}
				}
				continue
			}
			if e.isFold {
				if e.top >= scrollTop && len(left.Lines) < bodyH {
					id := "ext-fold:" + e.foldKey
					row := m.rowStyle(id, e.index == cursor && !m.ext.searching, false)
					y := len(left.Lines)
					left.line(m.renderExtFoldRow(e, row, lineW))
					left.hit(id, 1, y, lineW, 1)
				}
				continue
			}
			if bodyH >= 2 && (e.top < scrollTop || len(left.Lines)+2 > bodyH) {
				continue
			}
			id := fmt.Sprintf("ext-row:%d", e.index)
			row := m.rowStyle(id, e.index == cursor && !m.ext.searching, false)
			y := len(left.Lines)
			line1, line2 := m.renderExtListRow(e, row, lineW)
			rendered := 0
			if e.top >= scrollTop && len(left.Lines) < bodyH {
				left.line(line1)
				rendered++
			}
			if e.top+1 >= scrollTop && len(left.Lines) < bodyH {
				left.line(line2)
				rendered++
			}
			if rendered > 0 {
				left.hit(id, 1, y, lineW, rendered)
			}
		}
		if flatCount == 0 && len(left.Lines) < bodyH {
			left.emptyState(m.extEmptyMessage())
		}
		if split && leftNeedsRail {
			left.scrollRail(0, min(bodyH, len(left.Lines)), vTop, scrollTop)
		}
	}

	for _, r := range left.Hits {
		p.hit(r.ID, r.X, r.Y+top, r.W, r.H)
	}

	var right uiPage
	rightNeedsRail := false
	rightStart := 0
	if split {
		right = newUIPage(rightW+2, 10000)
		m.renderExtRightPreview(&right)
		if len(right.Lines) > bodyH {
			rightNeedsRail = true
			// Re-render reserving 1 col for outer right scroll rail so no text clips.
			if rightW > 4 {
				right = newUIPage(rightW+1, 10000)
				m.renderExtRightPreview(&right)
			}
		}
		rightStart = max(0, min(m.ext.detailScroll, max(0, len(right.Lines)-bodyH)))
	}

	divider := " " + paint(fg("border"), "│") + " "
	for i := 0; i < bodyH; i++ {
		l := ""
		if i < len(left.Lines) {
			l = left.Lines[i]
		}
		if split {
			if ansi.StringWidth(l) > leftW {
				l = ansi.Truncate(l, leftW, "…")
			}
			l += strings.Repeat(" ", max(0, leftW-ansi.StringWidth(l)))
			rLine := ""
			if i+rightStart < len(right.Lines) {
				rLine = right.Lines[i+rightStart]
				maxRW := rightW
				if rightNeedsRail {
					maxRW = max(1, rightW-1)
				}
				if ansi.StringWidth(rLine) > maxRW {
					rLine = ansi.Truncate(rLine, maxRW, "…")
				}
			}
			p.line(l + divider + rLine)
		} else {
			p.line(l)
		}
	}

	if !split && leftNeedsRail {
		p.scrollRail(top, min(bodyH, len(left.Lines)), vTop, scrollTop)
	} else if split && rightNeedsRail {
		p.scrollRail(top, bodyH, len(right.Lines), rightStart)
	}

	notice, noticeRole := m.extStatusStrip()
	p.line(paint(fg(noticeRole), ansi.Truncate(cleanUI(notice), max(1, p.Width-2), "…")))
	p.Actions = footer.Actions
	p.Hint = footer.Hint
	return p.finish(0), true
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
		return true
	}
	return false
}

func (m harborModel) extEmptyMessage() string {
	if strings.TrimSpace(m.ext.filter) != "" {
		return fmt.Sprintf("No matching %s.", m.activeExtCategory().Label())
	}
	switch m.activeExtCategory() {
	case extCatSkills:
		return "No installed Skills. Press d to discover or a to add."
	case extCatHooks:
		return "No hooks configured for this scope. Press a to add."
	case extCatMCP:
		return "No MCP servers configured. Press a to add."
	case extCatPlugins:
		if m.ext.scope.EnvKind == extEnvShared {
			return "No project plugins in .agents/plugins. Press e to switch to Codex or Antigravity."
		}
		return "No plugins installed. Press d to discover or a to add."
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
	}
	if len(warns) > 0 {
		return warns[0], "muted"
	}
	return "", "muted"
}

func (m harborModel) renderExtListRow(e extListEntry, row uiRowStyle, lineW int) (string, string) {
	var title, badge, badgeRole, sub string
	switch e.kind {
	case "skill":
		s := e.skill
		title = cleanUI(s.Name)
		if s.IsBuiltIn {
			switch s.BuiltInStatus {
			case bundledSkillNotInstalled:
				badge, badgeRole = "Not installed", "muted"
			case bundledSkillUpdateReady:
				badge, badgeRole = "Update ↑", "warn"
			default:
				if !s.Enabled {
					badge, badgeRole = "Disabled", "muted"
				} else {
					badge, badgeRole = "Up to date", "ok"
				}
			}
		} else {
			switch {
			case m.skillIsAGYOnlyInCodex(*s):
				badge, badgeRole = "AGY only", "muted"
			case !s.Enabled:
				badge, badgeRole = "Disabled", "muted"
			case s.Scope == "project":
				badge, badgeRole = "Project", "section"
			case s.Shareable && strings.Contains(strings.ToLower(s.Scope), "agy"):
				badge, badgeRole = "AGY only", "warn"
			case s.Shareable && strings.Contains(strings.ToLower(s.Scope), "codex"):
				badge, badgeRole = "Codex only", "warn"
			default:
				badge, badgeRole = "Enabled", "ok"
			}
		}
		sub = cleanUI(s.Description)
		if sub == "" {
			sub = cleanUI(s.Source)
		}

	case "bridge":
		b := e.bridge
		title = cleanUI(b.Name)
		switch strings.ToLower(b.Status) {
		case "ready":
			badge, badgeRole = "Ready", "ok"
		case "not_installed":
			badge, badgeRole = "Not installed", "warn"
		case "disabled":
			badge, badgeRole = "Disabled", "muted"
		case "missing_dep", "error":
			badge, badgeRole = "Needs fix", "warn"
		default:
			badge, badgeRole = cleanUI(b.Status), "muted"
		}
		sub = cleanUI(b.Summary)

	case "client-hook":
		h := e.clientHook
		title = cleanUI(h.Name)
		if h.Warning != "" {
			badge, badgeRole = "Warn", "warn"
		} else if !h.Enabled {
			badge, badgeRole = "Disabled", "muted"
		} else if h.ReadOnly {
			badge, badgeRole = "Plugin", "muted"
		} else {
			badge, badgeRole = "Active", "ok"
		}
		sub = cleanUI(h.Event)
		if h.Matcher != "" {
			sub += " (" + cleanUI(h.Matcher) + ")"
		}
		if h.Source != "" {
			sub += " · " + cleanUI(h.Source)
		}

	case "ws-hook":
		w := e.wsHook
		title = cleanUI(w.Name)
		if title == "" {
			title = cleanUI(w.ID)
		}
		if w.Enabled {
			badge, badgeRole = "Enabled", "ok"
		} else {
			badge, badgeRole = "Disabled", "muted"
		}
		sub = strings.Join(w.Events, ",")
		if w.Command != "" {
			if sub != "" {
				sub += " · "
			}
			sub += cleanUI(w.Command)
		}

	case "mcp":
		s := e.mcp
		title = cleanUI(s.Name)
		if probe, ok := m.ext.mcpProbes[s.ID]; ok {
			if probe.Connected {
				badge, badgeRole = fmt.Sprintf("● %dms", probe.DurationMs), "ok"
			} else {
				badge, badgeRole = "Probe err", "warn"
			}
		} else if s.Warning != "" || (s.Transport == mcpTransportStdio && s.Command != "" && !s.CommandFound) {
			badge, badgeRole = "Warn", "warn"
		} else if !s.Enabled {
			badge, badgeRole = "Disabled", "muted"
		} else if s.ReadOnly {
			badge, badgeRole = "Plugin", "muted"
		} else {
			badge, badgeRole = "Enabled", "ok"
		}
		transportLabel := "Stdio"
		if s.Transport == mcpTransportHTTP {
			transportLabel = "HTTP"
		}
		target := cleanUI(s.Command)
		if s.URL != "" {
			target = cleanUI(s.URL)
		}
		sub = transportLabel
		if target != "" {
			sub += " · " + target
		}

	case "plugin":
		pl := e.plugin
		title = cleanUI(pl.Name)
		if pl.Toggleable {
			if pl.Enabled {
				badge, badgeRole = "Enabled", "ok"
			} else {
				badge, badgeRole = "Disabled", "muted"
			}
		} else if pl.Installed {
			badge, badgeRole = "Installed", "ok"
		} else {
			badge, badgeRole = "Available", "muted"
		}
		sub = cleanUI(pl.Description)
		if sub == "" {
			parts := []string{}
			if pl.Marketplace != "" {
				parts = append(parts, cleanUI(pl.Marketplace))
			}
			if pl.Version != "" {
				parts = append(parts, "v"+cleanUI(pl.Version))
			}
			if pl.Source != "" {
				parts = append(parts, cleanUI(pl.Source))
			}
			sub = strings.Join(parts, " · ")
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

func (m harborModel) renderExtFoldRow(e extListEntry, row uiRowStyle, lineW int) string {
	glyph := "▸ "
	if e.foldExpanded {
		glyph = "▾ "
	}
	countLabel := fmt.Sprintf("%d skills", e.foldCount)
	if e.foldCount == 1 {
		countLabel = "1 skill"
	}
	countW := ansi.StringWidth(countLabel)
	if countW+2 >= lineW {
		return row.line(row.marker()+glyph+cleanUI(e.foldTitle), "text", lineW)
	}
	titleW := max(1, lineW-countW-1)
	left := row.line(row.marker()+glyph+cleanUI(e.foldTitle), "text", titleW)
	return left + paint(row.style("muted"), " "+countLabel)
}

// --- Right Preview Pane ---

func (m harborModel) renderExtRightPreview(r *uiPage) {
	entry, ok := m.selectedExtEntry()
	if !ok {
		r.emptyState(fmt.Sprintf("Select an item to inspect its details."))
		return
	}
	wrapW := max(1, r.Width-2)
	addWrapped := func(role, text string) {
		for _, line := range strings.Split(ansi.Wrap(cleanUI(text), wrapW, ""), "\n") {
			r.line(paint(fg(role), line))
		}
	}
	r.FieldColumn = min(16, max(12, wrapW/3))

	switch entry.kind {
	case "skill-fold":
		countLabel := fmt.Sprintf("%d skills", entry.foldCount)
		if entry.foldCount == 1 {
			countLabel = "1 skill"
		}
		r.line(paint(fg("text").Bold(true), cleanUI(entry.foldTitle)) + paint(fg("muted"), " · ") + paint(fg("value"), countLabel))
		groupLabel := "Plugin skills"
		switch entry.foldKind {
		case "codex-system":
			groupLabel = "Codex built-in system"
		case "other-client":
			groupLabel = "Other client only"
		}
		enabledCount, disabledCount := 0, 0
		for _, s := range entry.foldSkills {
			if s.Enabled {
				enabledCount++
			} else {
				disabledCount++
			}
		}
		r.field("", "", "Group", groupLabel, false, false)
		r.field("", "", "Skills", fmt.Sprintf("%d total", entry.foldCount), false, false)
		r.field("", "", "Status", fmt.Sprintf("%d enabled · %d disabled", enabledCount, disabledCount), false, false)
		if len(entry.foldSkills) > 0 {
			r.line("")
			r.line(paint(fg("section").Bold(true), "Included skills"))
			limit := min(len(entry.foldSkills), 8)
			for i := 0; i < limit; i++ {
				s := entry.foldSkills[i]
				label := "• " + cleanUI(s.Name)
				if !s.Enabled && entry.foldKind != "other-client" {
					label += " (disabled)"
				}
				addWrapped("value", label)
			}
			if len(entry.foldSkills) > limit {
				addWrapped("muted", fmt.Sprintf("… and %d more", len(entry.foldSkills)-limit))
			}
		}
		r.line("")
		addWrapped("brand", "Press ↵ to expand/collapse")
		if entry.foldKind == "other-client" {
			addWrapped("muted", "Expand to inspect and press s to share into ~/.agents/skills.")
		}

	case "skill":
		if entry.skill == nil {
			return
		}
		s := entry.skill
		statusStr := "Enabled"
		statusRole := "ok"
		if s.IsBuiltIn {
			switch s.BuiltInStatus {
			case bundledSkillNotInstalled:
				statusStr, statusRole = "Not installed", "muted"
			case bundledSkillUpdateReady:
				statusStr, statusRole = "Update available", "warn"
			default:
				if !s.Enabled {
					statusStr, statusRole = "Disabled in Profile", "muted"
				} else {
					statusStr, statusRole = "Up to date", "ok"
				}
			}
		} else if m.skillIsAGYOnlyInCodex(*s) {
			statusStr, statusRole = "AGY only", "muted"
		} else if !s.Enabled {
			statusStr, statusRole = "Disabled in this Profile", "muted"
		} else if m.ext.scope.EnvKind == extEnvAGY && !s.Toggleable {
			statusStr, statusRole = "Active (auto-discovered)", "ok"
		}
		r.line(paint(fg("text").Bold(true), cleanUI(s.Name)) + paint(fg("muted"), " · ") + paint(fg(statusRole), "● "+statusStr))
		r.field("", "", "Status", statusStr, false, false)
		loc := s.Dir
		if loc == "" {
			loc = s.Path
		}
		if loc != "" {
			r.field("", "", "Location", cleanUI(loc), false, false)
		}
		if s.IsBuiltIn && len(s.BuiltInFiles) > 0 {
			refCount := 0
			for _, f := range s.BuiltInFiles {
				if strings.HasPrefix(f, "references/") {
					refCount++
				}
			}
			structure := fmt.Sprintf("SKILL.md + %d references/*.md", refCount)
			if refCount == 0 {
				structure = strings.Join(s.BuiltInFiles, ", ")
			}
			r.field("", "", "Structure", structure, false, false)
		}
		if vis := skillVisibilityLine(s.Visibility); vis != "" {
			r.field("", "", "Visibility", vis, false, false)
		}
		if s.Source != "" {
			r.field("", "", "Source", cleanUI(s.Source), false, false)
		}
		if s.Metadata != nil && s.Metadata.SourceURL != "" {
			r.field("", "", "Origin", cleanUI(s.Metadata.SourceURL), false, false)
		}
		if s.Description != "" {
			r.line("")
			addWrapped("value", s.Description)
		}
		if s.ToggleHint != "" {
			r.line("")
			addWrapped("muted", s.ToggleHint)
		}
		r.line("")
		switch {
		case s.IsBuiltIn && s.BuiltInStatus != bundledSkillUpToDate:
			addWrapped("brand", "Press u to sync bundled skill + references.")
		case s.Shareable:
			addWrapped("brand", "Press s to share into ~/.agents/skills for Codex & AGY.")
		case s.Updatable:
			addWrapped("muted", "Press u to pull latest update from source.")
		}

	case "bridge":
		b := entry.bridge
		statusRole := "ok"
		if b.Status != "ready" {
			statusRole = "warn"
		}
		r.line(paint(fg("text").Bold(true), cleanUI(b.Name)))
		r.field("", "", "Status", cleanUI(b.Status), false, false)
		if b.ConfigPath != "" {
			r.field("", "", "Config", cleanUI(b.ConfigPath), false, false)
		}
		r.line("")
		addWrapped(statusRole, b.Summary)
		if len(b.Details) > 0 {
			r.line("")
			for _, d := range b.Details {
				addWrapped("muted", "• "+d)
			}
		}
		r.line("")
		if b.ID == hookBridgeIDHerdrNotifications {
			addWrapped("brand", "Press Space to cycle toast delivery, or Enter to configure delivery, delay & sound.")
		} else if b.Fixable {
			lbl := b.FixLabel
			if lbl == "" {
				lbl = "repair bridge"
			}
			addWrapped("brand", "Press f to "+cleanUI(lbl)+".")
		}

	case "client-hook":
		h := entry.clientHook
		r.line(paint(fg("text").Bold(true), cleanUI(h.Name)))
		state := "Active"
		if !h.Enabled {
			state = "Disabled"
		}
		if h.ReadOnly {
			state += " (plugin read-only)"
		}
		r.field("", "", "Status", state, false, false)
		r.field("", "", "Event", cleanUI(h.Event), false, false)
		if h.Matcher != "" {
			r.field("", "", "Matcher", cleanUI(h.Matcher), false, false)
		}
		r.field("", "", "Source", cleanUI(h.Source), false, false)
		if h.ConfigPath != "" {
			r.field("", "", "Config", cleanUI(h.ConfigPath), false, false)
		}
		if h.Command != "" {
			r.field("", "", "Command", cleanUI(h.Command), false, false)
		}
		if h.Warning != "" {
			r.line("")
			addWrapped("warn", "⚠ "+h.Warning)
		}
		if dry, ok := m.ext.hookDryRuns[h.ID]; ok {
			r.line("")
			r.line(paint(fg("section").Bold(true), "Dry-Run Result"))
			resRole := "ok"
			resLine := fmt.Sprintf("● Exit %d (%dms)", dry.ExitCode, dry.DurationMs)
			if dry.ExitCode != 0 || dry.TimedOut || dry.Error != "" {
				resRole = "warn"
				resLine = fmt.Sprintf("✗ Exit %d (%dms)", dry.ExitCode, dry.DurationMs)
			}
			if dry.TimedOut {
				resLine += " · timed out"
			}
			r.line(paint(fg(resRole), resLine))
			if dry.ContractNote != "" {
				addWrapped("value", "Contract: "+dry.ContractNote)
			}
			if dry.Error != "" {
				addWrapped("warn", "Error: "+dry.Error)
			}
			if strings.TrimSpace(dry.Stdout) != "" {
				addWrapped("muted", "stdout: "+strings.TrimSpace(dry.Stdout))
			}
			if strings.TrimSpace(dry.Stderr) != "" {
				addWrapped("warn", "stderr: "+strings.TrimSpace(dry.Stderr))
			}
		} else {
			r.line("")
			addWrapped("muted", "Press t to dry-run with synthetic JSON stdin, or E to edit in $EDITOR.")
		}

	case "ws-hook":
		w := entry.wsHook
		title := w.Name
		if title == "" {
			title = w.ID
		}
		r.line(paint(fg("text").Bold(true), cleanUI(title)))
		r.field("", "", "Status", map[bool]string{true: "Enabled", false: "Disabled"}[w.Enabled], false, false)
		r.field("", "", "Events", strings.Join(w.Events, ", "), false, false)
		r.field("", "", "Min dur", fmt.Sprintf("%ds", w.MinDurationSeconds), false, false)
		r.field("", "", "Unfocused", map[bool]string{true: "Only unfocused pane", false: "Always"}[w.OnlyUnfocused], false, false)
		r.field("", "", "Command", cleanUI(w.Command), false, false)
		if res, ok := m.ext.wsHookTests[w.ID]; ok {
			r.line("")
			r.line(paint(fg("section").Bold(true), "Test Trigger Output"))
			resRole := "ok"
			prefix := "●"
			if res.ExitCode != 0 || res.TimedOut || res.Error != "" {
				resRole = "warn"
				prefix = "✗"
			}
			r.line(paint(fg(resRole), fmt.Sprintf("%s Exit %d (%dms)", prefix, res.ExitCode, res.DurationMs)))
			if res.Error != "" {
				addWrapped("warn", "Error: "+res.Error)
			}
			if strings.TrimSpace(res.Stdout) != "" {
				addWrapped("muted", "stdout: "+strings.TrimSpace(res.Stdout))
			}
			if strings.TrimSpace(res.Stderr) != "" {
				addWrapped("warn", "stderr: "+strings.TrimSpace(res.Stderr))
			}
		} else {
			r.line("")
			addWrapped("muted", "Press t to fire a sanitized dry-run test event.")
		}

	case "mcp":
		s := entry.mcp
		r.line(paint(fg("text").Bold(true), cleanUI(s.Name)))
		transport := "Stdio"
		if s.Transport == mcpTransportHTTP {
			transport = "Streamable HTTP"
		}
		status := map[bool]string{true: "Enabled", false: "Disabled"}[s.Enabled]
		if s.ReadOnly {
			status += " (plugin read-only)"
		}
		r.field("", "", "Transport", transport, false, false)
		r.field("", "", "Status", status, false, false)
		if s.Command != "" {
			cmdStr := s.Command
			if len(s.Args) > 0 {
				cmdStr += " " + strings.Join(s.Args, " ")
			}
			r.field("", "", "Command", cleanUI(cmdStr), false, false)
		}
		if s.URL != "" {
			r.field("", "", "URL", cleanUI(s.URL), false, false)
		}
		if s.Source != "" {
			r.field("", "", "Source", cleanUI(s.Source), false, false)
		}
		if s.ConfigPath != "" {
			r.field("", "", "Config", cleanUI(s.ConfigPath), false, false)
		}
		if s.Warning != "" {
			r.line("")
			addWrapped("warn", "⚠ "+s.Warning)
		} else if s.Transport == mcpTransportStdio && s.Command != "" && !s.CommandFound {
			r.line("")
			addWrapped("warn", "⚠ Command not found on PATH: "+s.Command)
		}
		if len(s.EnvKeys) > 0 {
			r.line("")
			r.line(paint(fg("section").Bold(true), "Environment (redacted)"))
			for _, ek := range s.EnvKeys {
				if ek.Inline {
					mask := ek.Masked
					if mask == "" {
						mask = mcpSecretMask
					}
					state := "set"
					if !ek.IsSet {
						state = "empty"
					}
					addWrapped("muted", fmt.Sprintf("%s = %s (%s)", ek.Key, mask, state))
				} else {
					state := "unset"
					if ek.IsSet {
						state = "set"
					}
					addWrapped("muted", fmt.Sprintf("%s (env_vars: %s)", ek.Key, state))
				}
			}
		}
		probe := s.LastProbe
		if pRes, ok := m.ext.mcpProbes[s.ID]; ok {
			cp := pRes
			probe = &cp
		}
		if probe != nil {
			r.line("")
			r.line(paint(fg("section").Bold(true), "Last Probe"))
			if probe.Connected {
				toolSummary := fmt.Sprintf("● Connected (%dms) · %d tools", probe.DurationMs, probe.ToolCount)
				if len(probe.Tools) > 0 {
					shown := probe.Tools
					suffix := ""
					if len(shown) > 6 {
						shown = shown[:6]
						suffix = ", …"
					}
					toolSummary += ": " + strings.Join(shown, ", ") + suffix
				}
				addWrapped("ok", toolSummary)
			} else {
				errText := probe.Error
				if errText == "" {
					errText = "Handshake failed"
				}
				addWrapped("warn", fmt.Sprintf("✗ Failed (%dms): %s", probe.DurationMs, errText))
			}
		} else {
			r.line("")
			addWrapped("muted", "Press t to run live initialize + tools/list probe, or y to copy to another Env.")
		}

	case "plugin":
		pl := entry.plugin
		r.line(paint(fg("text").Bold(true), cleanUI(pl.Name)))
		status := "Installed"
		if pl.Toggleable {
			status = map[bool]string{true: "Enabled", false: "Disabled"}[pl.Enabled]
		}
		r.field("", "", "Status", status, false, false)
		if pl.Version != "" {
			r.field("", "", "Version", cleanUI(pl.Version), false, false)
		}
		if pl.Marketplace != "" {
			r.field("", "", "Marketplace", cleanUI(pl.Marketplace), false, false)
		}
		if pl.Source != "" {
			src := pl.Source
			if pl.SourceType != "" {
				src = pl.SourceType + " · " + src
			}
			r.field("", "", "Source", cleanUI(src), false, false)
		}
		if pl.InstallPath != "" {
			r.field("", "", "Path", cleanUI(pl.InstallPath), false, false)
		}
		if pl.Description != "" {
			r.line("")
			addWrapped("value", pl.Description)
		}
		if pl.Bundle != nil {
			r.line("")
			r.line(paint(fg("section").Bold(true), "Bundle Breakdown"))
			formatNames := func(label string, items []string) {
				if len(items) == 0 {
					r.field("", "", label, "0", false, false)
					return
				}
				r.field("", "", label, fmt.Sprintf("%d · %s", len(items), strings.Join(items, ", ")), false, false)
			}
			formatNames("Skills", pl.Bundle.Skills)
			formatNames("Hooks", pl.Bundle.Hooks)
			formatNames("MCP Servers", pl.Bundle.MCPServers)
			formatNames("Rules", pl.Bundle.Rules)
		}
		if !pl.Toggleable && strings.EqualFold(pl.Client, "codex") {
			r.line("")
			addWrapped("muted", "Codex plugins do not support enable/disable toggling; use a to add or x to remove.")
		}
	}
}

func skillVisibilityLine(vis skillVisibility) string {
	if strings.TrimSpace(vis.Summary) != "" {
		return cleanUI(vis.Summary)
	}
	parts := []string{}
	if vis.CodexVisible {
		if vis.CodexEnabled {
			parts = append(parts, "Codex (Enabled)")
		} else {
			parts = append(parts, "Codex")
		}
	}
	if vis.AGYVisible {
		parts = append(parts, "AGY")
	}
	if vis.ProjectScoped {
		parts = append(parts, "Project")
	}
	return strings.Join(parts, " · ")
}

// --- Subscreens ---

func (m harborModel) extensionsDetailPage() uiPage {
	if _, ok := m.selectedExtEntry(); !ok {
		return secondaryDocument(m.width, m.height, "Extension details", "No item selected.", m.extensionsActions(), "", 0)
	}
	r := newUIPage(m.width, 10000)
	m.renderExtRightPreview(&r)
	lines := make([]string, 0, len(r.Lines)+4)
	for _, l := range r.Lines {
		lines = append(lines, ansi.Strip(l))
	}
	lines = append(lines, "", kv("Environment", m.extScopeEnvLabel(m.ext.scope, false)))
	if m.ext.scope.ProjectDir != "" {
		lines = append(lines, kv("Project dir", m.ext.scope.ProjectDir))
	} else {
		lines = append(lines, kv("Project dir", "Global only"))
	}
	return secondaryDocument(m.width, m.height, "Extension details", strings.Join(lines, "\n"), m.extensionsActions(), "", m.scroll)
}

func (m harborModel) extensionsProjectPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Project Directory")
	p.PinnedTop = 1
	p.line(paint(fg("muted"), "Choose a project directory overlay, or Global only."))
	p.shortcuts(m.extensionsActions(), "")
	p.Hint = "↑↓/jk select"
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
		row := m.rowStyle(id, i == m.ext.projectCursor, selected)
		p.listRow(id, selectorMark(selected), cleanUI(label), cleanUI(meta), row)
	}
	return p.finish(m.scroll)
}

func (m harborModel) extensionsDiscoverPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Discover Skills")
	p.search(m.ext.discoverQuery, "Search skills.sh", m.ext.discoverSearching, m.input)
	m.renderSkillInstallTargetLine(&p, "ext:discover-dest", m.ext.discoverTarget, "g")
	p.PinnedTop = len(p.Lines)
	p.shortcuts(m.extensionsActions(), "")
	if !m.ext.discoverSearching && len(m.ext.discoverResults) > 0 {
		p.Hint = "↑↓/jk select"
	}
	if m.ext.busyText != "" {
		p.line(paint(fg("brand"), "⏳ "+cleanUI(m.ext.busyText)))
	} else if m.ext.notice != "" {
		role := "value"
		if m.ext.noticeWarn {
			role = "warn"
		}
		p.line(paint(fg(role), cleanUI(m.ext.notice)))
	}
	if m.ext.discoverLoading {
		p.emptyState("Searching Skills catalog…")
	} else if m.ext.discoverErr != "" {
		p.line(paint(fg("warn"), cleanUI(m.ext.discoverErr)))
	} else if len(m.ext.discoverResults) == 0 {
		if m.ext.discoverSubmitted {
			p.emptyState("No matching Skills.")
		} else {
			p.emptyState("Enter at least two characters to search.")
		}
	}
	for index, item := range m.ext.discoverResults {
		id := fmt.Sprintf("ext-discover:%d", index)
		row := m.rowStyle(id, index == m.ext.discoverCursor && !m.ext.discoverSearching, item.Installed)
		meta := cleanUI(item.Source)
		if item.Installed {
			meta = "Installed · " + meta
		} else if item.Installs > 0 {
			meta += fmt.Sprintf(" · %d installs", item.Installs)
		}
		p.listRow(id, "", cleanUI(item.Name), meta, row)
	}
	return p.finish(m.ext.discoverScroll)
}

func (m *harborModel) ensureExtDiscoverCursorVisible() {
	if len(m.ext.discoverResults) == 0 {
		m.ext.discoverScroll = 0
		return
	}
	p := m.extensionsDiscoverPage()
	if p.MaxScroll == 0 {
		m.ext.discoverScroll = 0
		return
	}
	// Title, 3-line search box, and 1-line install target indicator are pinned above the scrollable body.
	headerLines := 0
	if m.ext.busyText != "" || m.ext.notice != "" {
		headerLines++
	}
	totalBody := headerLines + len(m.ext.discoverResults)
	available := max(1, totalBody-p.MaxScroll)
	rowTop := headerLines + max(0, min(m.ext.discoverCursor, len(m.ext.discoverResults)-1))
	scroll := max(0, min(m.ext.discoverScroll, p.MaxScroll))
	if rowTop < scroll {
		scroll = rowTop
	} else if rowTop >= scroll+available {
		scroll = rowTop - available + 1
	}
	m.ext.discoverScroll = max(0, min(scroll, p.MaxScroll))
}

func (m harborModel) extensionsAddPage() uiPage {
	title := "Add Skill"
	placeholder := "owner/repo, owner/repo --skill name, Git URL, local path, or keyword"
	if m.ext.addKind == "" || m.ext.addKind == "skill" {
		p := newUIPage(m.width, m.height)
		p.title(title)
		p.PinnedTop = 1
		for _, line := range strings.Split(textEntry(m.input, m.width, placeholder), "\n") {
			p.line(line)
		}
		m.renderSkillInstallTargetLine(&p, "ext:add-dest", m.ext.addTarget, "Tab")
		if m.ext.notice != "" {
			p.line("")
			role := "value"
			if m.ext.noticeWarn {
				role = "warn"
			}
			for _, line := range strings.Split(ansi.Wrap(cleanUI(m.ext.notice), max(1, m.width-2), ""), "\n") {
				p.line(paint(fg(role), line))
			}
		}
		p.shortcuts(m.extensionsActions(), "")
		return p.finish(0)
	}
	note := "Environment: " + m.extScopeEnvLabel(m.ext.scope, false)
	switch m.ext.addKind {
	case "plugin":
		title = "Add Plugin"
		placeholder = "pluginId, local path, or Git URL"
	case "marketplace":
		title = "Add Marketplace Source"
		placeholder = "Git URL or local marketplace path"
	case "agy-validate":
		title = "Validate Antigravity Plugin / Marketplace"
		placeholder = "Directory, plugin.json, .zip, marketplace.json, or URL"
		note += " (runs agy plugin validate <target> --json)"
	case "agy-link":
		title = "Generate Antigravity Marketplace Link"
		placeholder = "<marketplace> <target>"
		note += " (runs agy plugin link <mp> <target>)"
	}
	body := note + "\n\n" + textEntry(m.input, m.width, placeholder)
	if m.ext.notice != "" {
		body += "\n\n" + m.ext.notice
	}
	return secondaryDocument(m.width, m.height, title, body, m.extensionsActions(), "", 0)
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
	return secondaryDocument(m.width, m.height, title, body, m.extensionsActions(), "", 0)
}

func (m harborModel) extensionsHerdrNotifPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Herdr Workspace Notifications")
	p.PinnedTop = 1
	p.line(paint(fg("muted"), "Updates shortcuts.json and hot-reloads Herdr [ui.toast] and [ui.sound] config."))
	p.line("")
	deliveries := []string{"off", "herdr", "terminal", "system"}
	delays := []string{"0s", "3s", "5s", "10s"}
	delayIdx := 0
	for i, d := range []int{0, 3, 5, 10} {
		if d == m.ext.notifDelay {
			delayIdx = i
		}
	}
	delIdx := max(0, slices.Index(deliveries, m.ext.notifDelivery))
	soundSegs := []string{"off", "on"}
	soundIdx := 0
	if m.ext.notifSound {
		soundIdx = 1
	}

	p.controlRow(uiControlRow{
		ID: "ext:notif:0", Label: "Toast delivery", Value: m.ext.notifDelivery,
		Segments: deliveries, SegmentIdx: delIdx,
		Cursor: m.ext.notifCursor == 0, ActivePane: true, Stepper: true,
	})
	p.controlRow(uiControlRow{
		ID: "ext:notif:1", Label: "Toast delay", Value: fmt.Sprintf("%ds", m.ext.notifDelay),
		Segments: delays, SegmentIdx: delayIdx,
		Cursor: m.ext.notifCursor == 1, ActivePane: true, Stepper: true,
	})
	p.controlRow(uiControlRow{
		ID: "ext:notif:2", Label: "Sound", Value: soundSegs[soundIdx],
		Segments: soundSegs, SegmentIdx: soundIdx,
		Cursor: m.ext.notifCursor == 2, ActivePane: true, Stepper: true,
	})
	if m.ext.notice != "" {
		p.line("")
		p.line(paint(fg("warn"), cleanUI(m.ext.notice)))
	}
	p.shortcuts(m.extensionsActions(), "")
	p.Hint = "↑↓/jk field · Space/←→ change · ↵ save"
	return p.finish(0)
}

func (m harborModel) extensionsHookTemplatePage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Add Hook from Template")
	p.PinnedTop = 1
	dest := "Global config"
	if m.ext.hookTemplateToProject && m.ext.scope.ProjectDir != "" {
		dest = "Project (" + m.extScopeProjectLabel(m.ext.scope.ProjectDir, true) + ")"
	}
	p.line(paint(fg("muted"), "Target: ") + paint(fg("text"), cleanUI(dest)) + paint(fg("muted"), " · 3 audited local templates"))
	p.line("")
	for i, tpl := range m.ext.hookTemplates {
		id := fmt.Sprintf("ext-tpl:%d", i)
		row := m.rowStyle(id, i == m.ext.hookTemplateCursor, false)
		meta := tpl.Event
		if tpl.Matcher != "" {
			meta += " (" + tpl.Matcher + ")"
		}
		p.listRow(id, "", cleanUI(tpl.Name), cleanUI(meta), row)
	}
	if len(m.ext.hookTemplates) > 0 {
		sel := m.ext.hookTemplates[min(max(0, m.ext.hookTemplateCursor), len(m.ext.hookTemplates)-1)]
		p.line("")
		for _, r := range strings.Split(ansi.Wrap(cleanUI(sel.Description), max(1, p.Width-2), ""), "\n") {
			p.line(paint(fg("value"), r))
		}
		p.line(paint(fg("muted"), ansi.Truncate("Cmd: "+cleanUI(sel.Command), max(1, p.Width-2), "…")))
	}
	if m.ext.notice != "" {
		p.line("")
		p.line(paint(fg("warn"), cleanUI(m.ext.notice)))
	}
	p.shortcuts(m.extensionsActions(), "")
	p.Hint = "↑↓/jk choose · ↵ install"
	return p.finish(0)
}

func (m harborModel) extensionsWorkspaceHookAddPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Add Workspace Event Hook")
	p.PinnedTop = 1
	p.line(paint(fg("muted"), "Runs across all clients on idle / blocked / exited (sanitized payload, no credentials)."))
	p.line("")

	renderTextField := func(idx int, label, val, placeholder string) {
		if m.ext.wsHookCursor == idx {
			p.inlineInputRow(fmt.Sprintf("ext:wsh:%d", idx), label, m.input, placeholder, false)
			return
		}
		disp := val
		if disp == "" {
			disp = placeholder
		}
		p.controlRow(uiControlRow{
			ID: fmt.Sprintf("ext:wsh:%d", idx), Label: label, Value: disp,
			Cursor: false, ActivePane: true,
		})
	}
	renderTextField(0, "Name", m.ext.wsHookName, "Webhook on finish")
	renderTextField(1, "Command", m.ext.wsHookCommand, "~/.config/harbor/notify.sh")
	renderTextField(2, "Events", m.ext.wsHookEvents, "idle,blocked,exited")

	durSteps := []int{0, 5, 15, 30, 60}
	durSegs := []string{"0s", "5s", "15s", "30s", "60s"}
	durIdx := 2
	for i, d := range durSteps {
		if d == m.ext.wsHookMinDur {
			durIdx = i
		}
	}
	p.controlRow(uiControlRow{
		ID: "ext:wsh:3", Label: "Min duration", Value: fmt.Sprintf("%ds", m.ext.wsHookMinDur),
		Segments: durSegs, SegmentIdx: durIdx,
		Cursor: m.ext.wsHookCursor == 3, ActivePane: true, Stepper: true,
	})
	unfIdx := 0
	if m.ext.wsHookOnlyUnfocused {
		unfIdx = 1
	}
	p.controlRow(uiControlRow{
		ID: "ext:wsh:4", Label: "Only unfocused", Value: map[bool]string{true: "Yes", false: "No"}[m.ext.wsHookOnlyUnfocused],
		Segments: []string{"No", "Yes"}, SegmentIdx: unfIdx,
		Cursor: m.ext.wsHookCursor == 4, ActivePane: true, Stepper: true,
	})
	if m.ext.notice != "" {
		p.line("")
		p.line(paint(fg("warn"), cleanUI(m.ext.notice)))
	}
	p.shortcuts(m.extensionsActions(), "")
	p.Hint = "Tab/↑↓ field · Space toggle · ^S save"
	return p.finish(0)
}

func (m harborModel) extensionsMCPAddPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Add MCP Server")
	p.PinnedTop = 1
	p.line(paint(fg("muted"), "Environment: ") + paint(fg("text"), m.extScopeEnvLabel(m.ext.scope, false)))
	p.line(paint(fg("muted"), "Enter a Stdio command (e.g. npx -y @org/mcp) or Streamable HTTP URL (https://…)."))
	p.line("")
	if m.ext.mcpAddCursor == 0 {
		p.inlineInputRow("ext:mcpa:0", "Name", m.input, "github", false)
		val := m.ext.mcpAddTarget
		if val == "" {
			val = "npx -y @modelcontextprotocol/server-github"
		}
		p.controlRow(uiControlRow{ID: "ext:mcpa:1", Label: "Command / URL", Value: val, ActivePane: true})
	} else {
		val := m.ext.mcpAddName
		if val == "" {
			val = "github"
		}
		p.controlRow(uiControlRow{ID: "ext:mcpa:0", Label: "Name", Value: val, ActivePane: true})
		p.inlineInputRow("ext:mcpa:1", "Command / URL", m.input, "npx -y @modelcontextprotocol/server-github", false)
	}
	if m.ext.notice != "" {
		p.line("")
		p.line(paint(fg("warn"), cleanUI(m.ext.notice)))
	}
	p.shortcuts(m.extensionsActions(), "")
	p.Hint = "Tab/↑↓ switch field · ↵ save"
	return p.finish(0)
}

func (m harborModel) extensionsMCPCopyPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Copy MCP Server")
	p.PinnedTop = 1
	srcName := "unknown"
	if m.ext.mcpCopySource != nil {
		srcName = m.ext.mcpCopySource.Name
	}
	if m.ext.mcpCopyLoading {
		p.emptyState("Preparing MCP copy preview…")
		p.shortcuts(m.extensionsActions(), "")
		return p.finish(0)
	}
	if m.ext.mcpCopyErr != "" {
		p.line(paint(fg("warn"), cleanUI(m.ext.mcpCopyErr)))
		p.line("")
	}
	if plan := m.ext.mcpCopyPlan; plan != nil {
		targetLabel := plan.TargetClient
		if m.ext.mcpCopyTargetScope != nil {
			targetLabel = m.extScopeEnvLabel(*m.ext.mcpCopyTargetScope, false)
		}
		p.line(paint(fg("text").Bold(true), fmt.Sprintf("Copy %s: %s → %s", cleanUI(plan.ServerName), cleanUI(plan.SourceClient), cleanUI(targetLabel))))
		p.line("")
		if plan.StrippedSecrets || len(plan.RedactedKeys) > 0 {
			p.line(paint(fg("warn"), "⚠ Inline secrets stripped — configure credentials separately in target env. OAuth login state is never copied."))
			if len(plan.RedactedKeys) > 0 {
				p.line(paint(fg("muted"), "Stripped keys: "+strings.Join(plan.RedactedKeys, ", ")))
			}
			p.line("")
		} else {
			p.line(paint(fg("muted"), "Declarative transport copy only; OAuth login state is never copied."))
			p.line("")
		}
		for _, w := range plan.Warnings {
			p.line(paint(fg("warn"), "⚠ "+cleanUI(w)))
		}
		if plan.Preview != "" {
			p.line(paint(fg("section").Bold(true), "Target configuration preview"))
			for _, line := range strings.Split(ansi.Wrap(cleanUI(plan.Preview), max(1, p.Width-2), ""), "\n") {
				p.line(paint(fg("value"), line))
			}
		}
		p.shortcuts(m.extensionsActions(), "")
		return p.finish(m.scroll)
	}

	p.line(paint(fg("muted"), fmt.Sprintf("Choose destination environment for MCP server %q:", cleanUI(srcName))))
	p.line("")
	if len(m.ext.mcpCopyTargets) == 0 {
		p.emptyState("No other Codex or Antigravity environment available.")
	}
	for i, sc := range m.ext.mcpCopyTargets {
		id := fmt.Sprintf("ext-mcpcopy:%d", i)
		row := m.rowStyle(id, i == m.ext.mcpCopyTargetCursor, false)
		p.listRow(id, "", cleanUI(m.extScopeEnvLabel(sc, false)), "", row)
	}
	p.shortcuts(m.extensionsActions(), "")
	p.Hint = "↑↓/jk choose target · ↵ preview"
	return p.finish(m.scroll)
}

func (m harborModel) filteredPluginCatalog() []pluginEntry {
	if m.ext.pluginCatalog == nil {
		return nil
	}
	var out []pluginEntry
	for _, it := range m.ext.pluginCatalog.Available {
		if m.ext.pluginCatalogMarket != "" && !strings.EqualFold(it.Marketplace, m.ext.pluginCatalogMarket) {
			continue
		}
		out = append(out, it)
	}
	if q := strings.TrimSpace(m.ext.pluginCatalogFilter); q != "" {
		texts := make([]string, len(out))
		for i, it := range out {
			texts[i] = it.Name + " " + it.ID + " " + it.Description + " " + it.Marketplace
		}
		hits := searchMatches(q, texts)
		filtered := make([]pluginEntry, 0, len(hits))
		for _, h := range hits {
			filtered = append(filtered, out[h.Index])
		}
		return filtered
	}
	return out
}

func (m harborModel) pluginCatalogMarketplaces() []string {
	seen := map[string]bool{}
	var out []string
	if m.ext.pluginCatalog == nil {
		return nil
	}
	for _, mk := range m.ext.pluginCatalog.Marketplaces {
		n := strings.TrimSpace(mk.Name)
		if n != "" && !seen[strings.ToLower(n)] {
			seen[strings.ToLower(n)] = true
			out = append(out, n)
		}
	}
	for _, it := range m.ext.pluginCatalog.Available {
		n := strings.TrimSpace(it.Marketplace)
		if n != "" && !seen[strings.ToLower(n)] {
			seen[strings.ToLower(n)] = true
			out = append(out, n)
		}
	}
	return out
}

func (m harborModel) extensionsPluginDiscoverPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Discover Plugins")
	p.PinnedTop = 1
	mktLabel := "All marketplaces"
	if m.ext.pluginCatalogMarket != "" {
		mktLabel = m.ext.pluginCatalogMarket
	}
	p.line(paint(fg("muted"), "Env: ") + paint(fg("text"), m.extScopeEnvLabel(m.ext.scope, false)) +
		paint(fg("muted"), " · Marketplace: ") + paint(fg("brand"), cleanUI(mktLabel)))
	p.search(m.ext.pluginCatalogFilter, "Filter available plugins", m.ext.pluginCatalogSearching, m.input)
	p.shortcuts(m.extensionsActions(), "")

	start := len(p.Lines)
	if m.ext.busyText != "" {
		p.line(paint(fg("brand"), "⏳ "+cleanUI(m.ext.busyText)))
		start++
	} else if m.ext.notice != "" {
		role := "value"
		if m.ext.noticeWarn {
			role = "warn"
		}
		p.line(paint(fg(role), cleanUI(m.ext.notice)))
		start++
	}

	if m.ext.pluginCatalogLoading && m.ext.pluginCatalog == nil {
		p.emptyState("Loading plugin catalog…")
		return p.finish(0)
	}

	cat := m.ext.pluginCatalog
	if cat == nil {
		p.emptyState("Plugin catalog not loaded. Press r to refresh.")
		return p.finish(0)
	}

	switch cat.State {
	case pluginCatalogError:
		errMsg := cat.Error
		if errMsg == "" {
			errMsg = "Plugin catalog could not be loaded."
		}
		for _, r := range strings.Split(ansi.Wrap("⚠ "+cleanUI(errMsg)+" Press r to retry.", max(1, p.Width-2), ""), "\n") {
			p.line(paint(fg("warn"), r))
			start++
		}
		// Never silently render empty 0-item list on error without showing the error!
		if len(cat.Available) == 0 {
			return p.finish(0)
		}
	case pluginCatalogPartial:
		notice := cat.Notice
		if notice == "" {
			notice = "Official remote catalog unavailable; showing local/Git marketplaces."
		}
		for _, r := range strings.Split(ansi.Wrap("⚠ "+cleanUI(notice), max(1, p.Width-2), ""), "\n") {
			p.line(paint(fg("warn"), r))
			start++
		}
	case pluginCatalogEmpty:
		msg := cat.Notice
		if msg == "" {
			msg = "No installable plugins found in configured marketplaces."
		}
		p.emptyState(msg)
		return p.finish(0)
	}

	items := m.filteredPluginCatalog()
	if len(items) == 0 {
		p.emptyState("No matching plugins.")
		return p.finish(0)
	}
	if !m.ext.pluginCatalogSearching {
		p.Hint = "↑↓/jk select · a install · m marketplace"
	}
	cursor := max(0, min(m.ext.pluginCatalogCursor, len(items)-1))
	for i, it := range items {
		id := fmt.Sprintf("ext-pcat:%d", i)
		row := m.rowStyle(id, i == cursor && !m.ext.pluginCatalogSearching, it.Installed)
		meta := cleanUI(it.Marketplace)
		if it.Installed {
			if meta != "" {
				meta = "Installed · " + meta
			} else {
				meta = "Installed"
			}
		} else if it.Description != "" {
			if meta != "" {
				meta += " · " + cleanUI(it.Description)
			} else {
				meta = cleanUI(it.Description)
			}
		}
		p.listRow(id, "", cleanUI(it.ID), meta, row)
	}
	_ = start
	return p.finish(m.ext.pluginCatalogScroll)
}

func (m *harborModel) ensureExtPluginCatalogCursorVisible() {
	items := m.filteredPluginCatalog()
	if len(items) == 0 {
		m.ext.pluginCatalogScroll = 0
		return
	}
	p := m.extensionsPluginDiscoverPage()
	// 1 env/marketplace line + 3-line search box (+ optional status/banner lines).
	headerLines := 4
	if m.ext.busyText != "" || m.ext.notice != "" {
		headerLines++
	}
	if cat := m.ext.pluginCatalog; cat != nil {
		wrapW := max(1, m.width-2)
		switch cat.State {
		case pluginCatalogError:
			errMsg := cat.Error
			if errMsg == "" {
				errMsg = "Plugin catalog could not be loaded."
			}
			headerLines += len(strings.Split(ansi.Wrap("⚠ "+cleanUI(errMsg)+" Press r to retry.", wrapW, ""), "\n"))
		case pluginCatalogPartial:
			notice := cat.Notice
			if notice == "" {
				notice = "Official remote catalog unavailable; showing local/Git marketplaces."
			}
			headerLines += len(strings.Split(ansi.Wrap("⚠ "+cleanUI(notice), wrapW, ""), "\n"))
		}
	}
	available := max(1, m.height-len(p.shortcutBar().Lines)-p.PinnedTop)
	rowTop := headerLines + max(0, min(m.ext.pluginCatalogCursor, len(items)-1))
	scroll := max(0, min(m.ext.pluginCatalogScroll, p.MaxScroll))
	if rowTop < scroll {
		scroll = rowTop
	} else if rowTop >= scroll+available {
		scroll = rowTop - available + 1
	}
	m.ext.pluginCatalogScroll = max(0, min(scroll, p.MaxScroll))
}

func (m harborModel) extensionsMarketplacesPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Marketplaces")
	p.PinnedTop = 1
	p.line(paint(fg("muted"), "Env: ") + paint(fg("text"), m.extScopeEnvLabel(m.ext.scope, false)))
	p.shortcuts(m.extensionsActions(), "")

	if m.ext.busyText != "" {
		p.line(paint(fg("brand"), "⏳ "+cleanUI(m.ext.busyText)))
	} else if m.ext.notice != "" {
		role := "value"
		if m.ext.noticeWarn {
			role = "warn"
		}
		p.line(paint(fg(role), cleanUI(m.ext.notice)))
	}
	items := m.currentMarketplaces()
	if m.ext.marketplacesNotice != "" && (len(items) > 0 || m.ext.scope.EnvKind == extEnvCodex) {
		p.line(paint(fg("warn"), "⚠ "+cleanUI(m.ext.marketplacesNotice)))
	}
	if m.ext.marketplacesLoading && len(items) == 0 {
		p.emptyState("Loading marketplaces…")
		return p.finish(0)
	}
	if m.ext.marketplacesErr != "" {
		p.line(paint(fg("warn"), cleanUI(m.ext.marketplacesErr)))
		return p.finish(0)
	}
	if len(items) == 0 {
		switch m.ext.scope.EnvKind {
		case extEnvAGY:
			p.emptyState("Antigravity uses CLI plugin tools rather than Codex marketplaces. Press v to validate or L to generate a link.")
		case extEnvCodex:
			p.emptyState("No marketplaces configured. Press a to add a Git or local marketplace.")
		default:
			emptyMsg := m.ext.marketplacesNotice
			if emptyMsg == "" {
				emptyMsg = "Select a Codex Profile to manage marketplaces."
			}
			p.emptyState(emptyMsg)
		}
		return p.finish(0)
	}
	p.Hint = "↑↓/jk select"
	cursor := max(0, min(m.ext.marketplacesCursor, len(items)-1))
	for i, mk := range items {
		id := fmt.Sprintf("ext-mkt:%d", i)
		row := m.rowStyle(id, i == cursor, false)
		metaParts := []string{}
		if mk.ReadOnly() {
			metaParts = append(metaParts, "Bundled (read-only)")
		} else if mk.SourceType != "" {
			metaParts = append(metaParts, mk.SourceType)
		}
		if mk.Source != "" {
			metaParts = append(metaParts, cleanUI(mk.Source))
		}
		if mk.PluginCount > 0 {
			metaParts = append(metaParts, fmt.Sprintf("%d plugins", mk.PluginCount))
		}
		p.listRow(id, "", cleanUI(mk.Name), strings.Join(metaParts, " · "), row)
	}
	return p.finish(m.scroll)
}

func (m harborModel) extensionsPluginSyncPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Cross-Profile Plugin Sync")
	p.PinnedTop = 1

	if m.ext.pluginSyncLoading {
		p.emptyState("Running cross-Profile plugin sync…")
		p.shortcuts(m.extensionsActions(), "")
		return p.finish(0)
	}
	if m.ext.pluginSyncErr != "" {
		p.line(paint(fg("warn"), cleanUI(m.ext.pluginSyncErr)))
		p.line("")
	}
	if res := m.ext.pluginSyncResult; res != nil {
		p.line(paint(fg("text").Bold(true), fmt.Sprintf("Sync complete: %s → %s", cleanUI(res.Plan.SourceName), cleanUI(res.Plan.TargetName))))
		p.line(paint(fg("ok"), fmt.Sprintf("Succeeded: %d · Skipped: %d · Failed: %d", res.Succeeded, res.Skipped, res.Failed)))
		p.line("")
		for _, o := range res.Outcomes {
			role := "ok"
			if o.Status == "failed" {
				role = "warn"
			} else if o.Status == "skipped" {
				role = "muted"
			}
			line := fmt.Sprintf("[%s] %s %s", o.Status, o.Kind, cleanUI(o.Target))
			if o.Error != "" {
				line += " — " + cleanUI(o.Error)
			}
			p.line(paint(fg(role), line))
		}
		p.shortcuts(m.extensionsActions(), "")
		return p.finish(m.scroll)
	}
	if plan := m.ext.pluginSyncPlan; plan != nil {
		p.line(paint(fg("text").Bold(true), fmt.Sprintf("Sync %s → %s", cleanUI(plan.SourceName), cleanUI(plan.TargetName))))
		p.line(paint(fg("muted"), "Replays declarative plugin/marketplace sources only; never copies login tokens, history, or OAuth credentials."))
		p.line("")
		if len(plan.MarketplacesToAdd) == 0 && len(plan.PluginsToInstall) == 0 {
			p.emptyState("Target Profile already has all plugins from source Profile.")
		} else {
			if len(plan.MarketplacesToAdd) > 0 {
				p.line(paint(fg("section").Bold(true), fmt.Sprintf("Marketplaces to add (%d)", len(plan.MarketplacesToAdd))))
				for _, mk := range plan.MarketplacesToAdd {
					p.line("  + " + cleanUI(mk.Name) + " (" + cleanUI(mk.Source) + ")")
				}
				p.line("")
			}
			if len(plan.PluginsToInstall) > 0 {
				p.line(paint(fg("section").Bold(true), fmt.Sprintf("Plugins to install (%d)", len(plan.PluginsToInstall))))
				for _, pl := range plan.PluginsToInstall {
					p.line("  + " + cleanUI(pl.ID))
				}
				p.line("")
			}
		}
		if len(plan.AlreadyInstalled) > 0 {
			p.line(paint(fg("muted"), fmt.Sprintf("Already installed (skipped): %d", len(plan.AlreadyInstalled))))
		}
		if len(plan.SkippedBuiltIn) > 0 {
			p.line(paint(fg("muted"), fmt.Sprintf("Bundled marketplaces (skipped): %d", len(plan.SkippedBuiltIn))))
		}
		p.shortcuts(m.extensionsActions(), "")
		return p.finish(m.scroll)
	}

	targetName := m.extScopeEnvLabel(m.ext.scope, false)
	p.line(paint(fg("muted"), "Choose source Codex Profile to sync into "+targetName+":"))
	p.line("")
	if len(m.ext.pluginSyncSources) == 0 {
		p.emptyState("No other Codex Profile available to sync from.")
	}
	for i, prof := range m.ext.pluginSyncSources {
		id := fmt.Sprintf("ext-psync:%d", i)
		row := m.rowStyle(id, i == m.ext.pluginSyncSourceCursor, false)
		p.listRow(id, "", cleanUI(prof.Name), string(prof.Kind), row)
	}
	p.shortcuts(m.extensionsActions(), "")
	p.Hint = "↑↓/jk choose source · ↵ preview diff"
	return p.finish(m.scroll)
}

// --- Async Message Handling & Input Dispatch ---

func mergeSkillEntriesV2(local, rpc []skillEntry) []skillEntry {
	if len(rpc) == 0 {
		return local
	}
	merged := append([]skillEntry(nil), local...)
	byID := map[string]int{}
	byPath := map[string]int{}
	byName := map[string][]int{}
	indexEntry := func(idx int, s skillEntry) {
		if s.ID != "" {
			byID[s.ID] = idx
		}
		if s.Path != "" {
			byPath[s.Path] = idx
			if canon := canonicalSkillPath(s.Path); canon != "" {
				byPath[canon] = idx
			}
		}
		if s.CanonicalDir != "" {
			byPath[s.CanonicalDir] = idx
		}
		if s.Name != "" {
			key := strings.ToLower(strings.TrimSpace(s.Name))
			if !slices.Contains(byName[key], idx) {
				byName[key] = append(byName[key], idx)
			}
		}
	}
	for idx, s := range merged {
		indexEntry(idx, s)
	}
	hasClient := func(clients []string, want string) bool {
		for _, c := range clients {
			if strings.EqualFold(c, want) {
				return true
			}
		}
		return false
	}
	isPluginOrSystem := func(s skillEntry) bool {
		return skillPluginGroupName(s) != "" || skillIsCodexSystem(s)
	}
	mergeIntoExisting := func(idx int, r skillEntry) {
		existing := merged[idx]
		existing.Enabled = r.Enabled
		existing.Toggleable = existing.Toggleable || r.Toggleable
		existing.ToggleHint = ""
		existing.Visibility.CodexVisible = true
		existing.Visibility.CodexEnabled = r.Enabled
		existing.Visibility.Summary = formatSkillVisibilitySummary(existing.Visibility, true)
		if !hasClient(existing.Clients, "codex") {
			existing.Clients = append([]string{"codex"}, existing.Clients...)
		}
		if existing.Description == "" {
			existing.Description = r.Description
		}
		if existing.Name == "" {
			existing.Name = r.Name
		}
		if existing.Path == "" {
			existing.Path = r.Path
		}
		existing.Shareable = false
		merged[idx] = existing
		indexEntry(idx, existing)
		if r.ID != "" {
			byID[r.ID] = idx
		}
		if r.Path != "" {
			byPath[r.Path] = idx
			if canon := canonicalSkillPath(r.Path); canon != "" {
				byPath[canon] = idx
			}
		}
		if r.CanonicalDir != "" {
			byPath[r.CanonicalDir] = idx
		}
	}

	for _, r := range rpc {
		pathIdx := -1
		if r.ID != "" {
			if idx, ok := byID[r.ID]; ok {
				pathIdx = idx
			}
		}
		if pathIdx < 0 && r.Path != "" {
			if idx, ok := byPath[r.Path]; ok {
				pathIdx = idx
			} else if canon := canonicalSkillPath(r.Path); canon != "" {
				if idx, ok := byPath[canon]; ok {
					pathIdx = idx
				}
			}
		}
		if pathIdx < 0 && r.CanonicalDir != "" {
			if idx, ok := byPath[r.CanonicalDir]; ok {
				pathIdx = idx
			}
		}
		if pathIdx >= 0 {
			mergeIntoExisting(pathIdx, r)
			continue
		}

		// When an RPC skill does not match by exact ID/Path/CanonicalDir (e.g.
		// Codex bundled/symlink path vs cached plugin path), deduplicate against an
		// existing Codex-visible entry with the same lowercase Name and matching
		// Description, Scope, or plugin/system classification.
		if r.Name != "" {
			nameKey := strings.ToLower(strings.TrimSpace(r.Name))
			if candidates := byName[nameKey]; len(candidates) > 0 {
				matchedCodexIdx := -1
				matchedAGYIdx := -1
				rDesc := strings.TrimSpace(r.Description)
				rScope := strings.TrimSpace(r.Scope)
				for _, idx := range candidates {
					existing := merged[idx]
					codexVisible := existing.Visibility.CodexVisible || hasClient(existing.Clients, "codex")
					if codexVisible {
						eDesc := strings.TrimSpace(existing.Description)
						eScope := strings.TrimSpace(existing.Scope)
						sameDesc := rDesc != "" && eDesc != "" && strings.EqualFold(eDesc, rDesc)
						sameScope := rScope != "" && eScope != "" && strings.EqualFold(eScope, rScope)
						bothPluginOrSys := isPluginOrSystem(existing) && isPluginOrSystem(r)
						if sameDesc || sameScope || bothPluginOrSys {
							matchedCodexIdx = idx
							break
						}
					} else if matchedAGYIdx < 0 && !existing.IsBuiltIn && !existing.Visibility.CodexVisible && existing.Visibility.AGYVisible {
						matchedAGYIdx = idx
					}
				}
				if matchedCodexIdx >= 0 {
					mergeIntoExisting(matchedCodexIdx, r)
					continue
				}
				// If local disk scan only had an AGY-only copy with the same skill name
				// (e.g. ~/.gemini/config/skills/code-review) while Codex actually has its own
				// copy (e.g. from a Codex plugin or system skills), upgrade that row to Codex's
				// authoritative RPC entry while noting AGY also has it installed.
				if matchedAGYIdx >= 0 {
					existing := merged[matchedAGYIdx]
					upgraded := r
					upgraded.Visibility.CodexVisible = true
					upgraded.Visibility.CodexEnabled = r.Enabled
					upgraded.Visibility.AGYVisible = true
					upgraded.Visibility.Summary = formatSkillVisibilitySummary(upgraded.Visibility, true)
					upgraded.Clients = []string{"codex", "agy"}
					upgraded.Shareable = false
					upgraded.ToggleHint = ""
					if upgraded.Description == "" {
						upgraded.Description = existing.Description
					}
					merged[matchedAGYIdx] = upgraded
					indexEntry(matchedAGYIdx, upgraded)
					continue
				}
			}
		}

		merged = append(merged, r)
		indexEntry(len(merged)-1, r)
	}

	// Keep Built-in first and sort remaining skills alphabetically by name.
	builtIn := make([]skillEntry, 0, 1)
	rest := make([]skillEntry, 0, len(merged))
	for _, s := range merged {
		if s.IsBuiltIn {
			builtIn = append(builtIn, s)
		} else {
			rest = append(rest, s)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		li, lj := strings.ToLower(rest[i].Name), strings.ToLower(rest[j].Name)
		if li != lj {
			return li < lj
		}
		return rest[i].CanonicalDir < rest[j].CanonicalDir
	})
	return append(builtIn, rest...)
}

func parseHerdrNotifBridge(b hookBridgeItem) (delivery string, delay int, sound bool) {
	delivery = "off"
	delay = 0
	sound = false
	for _, line := range append([]string{b.Summary}, b.Details...) {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "toast delivery:") || strings.Contains(lower, "toast:") {
			for _, d := range []string{"system", "terminal", "herdr", "off"} {
				if strings.Contains(lower, "delivery: "+d) || strings.Contains(lower, "toast: "+d) {
					delivery = d
					break
				}
			}
		}
		if idx := strings.Index(lower, "delay:"); idx >= 0 {
			rest := strings.TrimSpace(lower[idx+len("delay:"):])
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				numStr := strings.TrimSuffix(strings.TrimSuffix(fields[0], "s"), ",")
				if v, err := strconv.Atoi(numStr); err == nil && v >= 0 {
					delay = v
				}
			}
		}
		if strings.Contains(lower, "sound: on") {
			sound = true
		} else if strings.Contains(lower, "sound: off") {
			sound = false
		}
	}
	return delivery, delay, sound
}

func nextToastDelivery(cur string) string {
	order := []string{"off", "herdr", "terminal", "system"}
	idx := slices.Index(order, cur)
	if idx < 0 {
		return "herdr"
	}
	return order[(idx+1)%len(order)]
}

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
		m.invalidateCategoryCacheForScope(msg.scopeKey, extCatMCP)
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
		m.invalidateCategoryCacheForScope(msg.scopeKey, extCatPlugins)
		return m, nil, true

	case appExtEditorDone:
		if msg.err != nil {
			m.ext.notice = fmt.Sprintf("Editor exited with error: %v", msg.err)
			m.ext.noticeWarn = true
		} else {
			m.ext.notice = fmt.Sprintf("Reloaded after editing %s.", filepath.Base(msg.path))
			m.ext.noticeWarn = false
		}
		m.invalidateCategoryCacheForScope(msg.scopeKey, msg.category)
		return m, tea.Batch(tea.EnableMouseAllMotion, m.beginCurrentCategoryLoad(true)), true
	}

	if m.screen != "extensions" && !strings.HasPrefix(m.screen, "extensions-") {
		return m, nil, false
	}
	if _, ok := msg.(tea.WindowSizeMsg); ok {
		return m, nil, false
	}

	if burst, ok := msg.(wheelBurstMsg); ok {
		return m.extensionsMouseInput(burst.mouse, burst.steps)
	}
	if mouse, ok := msg.(tea.MouseMsg); ok {
		return m.extensionsMouseInput(mouse, 0)
	}

	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil, false
	}
	return m.extensionsKeyInput(key)
}

func (m harborModel) extensionsMouseInput(mouse tea.MouseMsg, wheelSteps int) (tea.Model, tea.Cmd, bool) {
	if wheelSteps != 0 || mouse.Button == tea.MouseButtonWheelDown || mouse.Button == tea.MouseButtonWheelUp {
		delta := wheelSteps
		if delta == 0 {
			delta = 1
			if mouse.Button == tea.MouseButtonWheelUp {
				delta = -1
			}
		}
		switch m.screen {
		case "extensions":
			if m.activeExtCategory() == extCatRules {
				return m, nil, true
			}
			_, bodyH, _, leftW, rightW, split := m.extMainGeometry()
			if split && mouse.X > leftW+1 {
				right := newUIPage(rightW+2, 10000)
				m.renderExtRightPreview(&right)
				if len(right.Lines) > bodyH && rightW > 4 {
					right = newUIPage(rightW+1, 10000)
					m.renderExtRightPreview(&right)
				}
				maxDetail := max(0, len(right.Lines)-bodyH)
				m.ext.detailScroll = max(0, min(maxDetail, m.ext.detailScroll+delta*3))
			} else {
				_, _, vTop := m.extBuildEntries()
				maxScroll := max(0, vTop-bodyH)
				m.ext.listScroll = max(0, min(maxScroll, m.ext.listScroll+delta*3))
			}
		case "extensions-discover":
			p := m.extensionsDiscoverPage()
			m.ext.discoverScroll = max(0, min(p.MaxScroll, m.ext.discoverScroll+delta*3))
		case "extensions-plugin-discover":
			p := m.extensionsPluginDiscoverPage()
			m.ext.pluginCatalogScroll = max(0, min(p.MaxScroll, m.ext.pluginCatalogScroll+delta*3))
		default:
			m.scroll = max(0, m.scroll+delta)
		}
		return m, nil, true
	}

	target := m.cachedHitTarget(mouse.X, mouse.Y)
	if mouse.Action == tea.MouseActionMotion {
		m.uiHover = strings.TrimPrefix(target, "nav:")
		return m, nil, true
	}
	if mouse.Action != tea.MouseActionPress || mouse.Button != tea.MouseButtonLeft {
		return m, nil, true
	}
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
	if idxStr, ok := strings.CutPrefix(target, "ext-discover:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.discoverResults) {
			m.ext.discoverCursor = idx
			m.ext.discoverSearching = false
			m.input.Blur()
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-pcat:"); ok {
		var idx int
		items := m.filteredPluginCatalog()
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(items) {
			m.ext.pluginCatalogCursor = idx
			m.ext.pluginCatalogSearching = false
			m.input.Blur()
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-proj:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.projectChoices) {
			if m.ext.projectCursor == idx {
				return m.extensionsActivate("ext:project-apply")
			}
			m.ext.projectCursor = idx
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-mkt:"); ok {
		var idx int
		if items := m.currentMarketplaces(); len(items) > 0 {
			if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(items) {
				m.ext.marketplacesCursor = idx
			}
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-tpl:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.hookTemplates) {
			if m.ext.hookTemplateCursor == idx {
				return m.extensionsActivate("ext:hook-tpl-install")
			}
			m.ext.hookTemplateCursor = idx
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-mcpcopy:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.mcpCopyTargets) {
			if m.ext.mcpCopyTargetCursor == idx {
				return m.extensionsActivate("ext:mcp-copy-plan")
			}
			m.ext.mcpCopyTargetCursor = idx
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-psync:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.pluginSyncSources) {
			if m.ext.pluginSyncSourceCursor == idx {
				return m.extensionsActivate("ext:psync-plan")
			}
			m.ext.pluginSyncSourceCursor = idx
		}
		return m, nil, true
	}
	if strings.HasPrefix(target, "ext:") {
		return m.extensionsActivate(target)
	}
	return m, nil, true
}

func (m harborModel) extensionsKeyInput(key tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	k := key.String()

	// --- Subscreens with text input ---
	switch m.screen {
	case "extensions-add":
		switch k {
		case "esc":
			return m.extensionsActivate("ext:back")
		case "tab":
			if m.ext.addKind == "skill" && len(availableSkillInstallTargets(m.ext.scope)) > 1 {
				return m.extensionsActivate("ext:add-dest")
			}
			return m, nil, true
		case "enter":
			return m.extensionsActivate("ext:add-confirm")
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(key)
			return m, cmd, true
		}

	case "extensions-mcp-add":
		commit := func() {
			if m.ext.mcpAddCursor == 0 {
				m.ext.mcpAddName = m.input.Value()
			} else {
				m.ext.mcpAddTarget = m.input.Value()
			}
		}
		switch k {
		case "esc":
			return m.extensionsActivate("ext:back")
		case "tab", "shift+tab", "down", "up":
			commit()
			m.ext.mcpAddCursor = 1 - m.ext.mcpAddCursor
			if m.ext.mcpAddCursor == 0 {
				m.input.SetValue(m.ext.mcpAddName)
			} else {
				m.input.SetValue(m.ext.mcpAddTarget)
			}
			m.input.CursorEnd()
			return m, m.input.Focus(), true
		case "enter":
			commit()
			if m.ext.mcpAddCursor == 0 && strings.TrimSpace(m.ext.mcpAddTarget) == "" {
				m.ext.mcpAddCursor = 1
				m.input.SetValue(m.ext.mcpAddTarget)
				m.input.CursorEnd()
				return m, m.input.Focus(), true
			}
			return m.extensionsActivate("ext:mcp-add-save")
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(key)
			commit()
			return m, cmd, true
		}

	case "extensions-workspace-hook-add":
		commitWSHook := func() {
			switch m.ext.wsHookCursor {
			case 0:
				m.ext.wsHookName = m.input.Value()
			case 1:
				m.ext.wsHookCommand = m.input.Value()
			case 2:
				m.ext.wsHookEvents = m.input.Value()
			}
		}
		focusWSHook := func(nextIdx int) tea.Cmd {
			commitWSHook()
			m.ext.wsHookCursor = max(0, min(4, nextIdx))
			switch m.ext.wsHookCursor {
			case 0:
				m.input.SetValue(m.ext.wsHookName)
				m.input.CursorEnd()
				return m.input.Focus()
			case 1:
				m.input.SetValue(m.ext.wsHookCommand)
				m.input.CursorEnd()
				return m.input.Focus()
			case 2:
				m.input.SetValue(m.ext.wsHookEvents)
				m.input.CursorEnd()
				return m.input.Focus()
			default:
				m.input.Blur()
				return nil
			}
		}
		switch k {
		case "esc":
			return m.extensionsActivate("ext:back")
		case "ctrl+s":
			commitWSHook()
			return m.extensionsActivate("ext:ws-hook-save")
		case "tab", "down":
			return m, focusWSHook((m.ext.wsHookCursor + 1) % 5), true
		case "shift+tab", "up":
			return m, focusWSHook((m.ext.wsHookCursor + 4) % 5), true
		case "enter":
			commitWSHook()
			if m.ext.wsHookCursor < 2 && (strings.TrimSpace(m.ext.wsHookName) == "" || strings.TrimSpace(m.ext.wsHookCommand) == "") {
				return m, focusWSHook(m.ext.wsHookCursor + 1), true
			}
			return m.extensionsActivate("ext:ws-hook-save")
		}
		if m.ext.wsHookCursor >= 3 {
			switch k {
			case " ", "space", "right", "l":
				if m.ext.wsHookCursor == 3 {
					steps := []int{0, 5, 15, 30, 60}
					idx := max(0, slices.Index(steps, m.ext.wsHookMinDur))
					m.ext.wsHookMinDur = steps[(idx+1)%len(steps)]
				} else {
					m.ext.wsHookOnlyUnfocused = !m.ext.wsHookOnlyUnfocused
				}
			case "left", "h":
				if m.ext.wsHookCursor == 3 {
					steps := []int{0, 5, 15, 30, 60}
					idx := max(0, slices.Index(steps, m.ext.wsHookMinDur))
					m.ext.wsHookMinDur = steps[(idx+len(steps)-1)%len(steps)]
				} else {
					m.ext.wsHookOnlyUnfocused = !m.ext.wsHookOnlyUnfocused
				}
			case "j":
				return m, focusWSHook((m.ext.wsHookCursor + 1) % 5), true
			case "k":
				return m, focusWSHook((m.ext.wsHookCursor + 4) % 5), true
			}
			return m, nil, true
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(key)
		commitWSHook()
		return m, cmd, true

	case "extensions-discover":
		if m.ext.discoverSearching {
			switch k {
			case "esc":
				m.ext.discoverSearching = false
				m.input.Blur()
				return m, nil, true
			case "enter":
				return m.extensionsActivate("ext:discover-search")
			default:
				var cmd tea.Cmd
				m.input, cmd = m.input.Update(key)
				m.ext.discoverQuery = m.input.Value()
				return m, cmd, true
			}
		}
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "/":
			return m.extensionsActivate("ext:discover-focus")
		case "down", "j":
			m.ext.discoverCursor = min(max(0, len(m.ext.discoverResults)-1), m.ext.discoverCursor+1)
			m.ensureExtDiscoverCursorVisible()
		case "up", "k":
			m.ext.discoverCursor = max(0, m.ext.discoverCursor-1)
			m.ensureExtDiscoverCursorVisible()
		case "pgdown":
			m.ext.discoverCursor = min(max(0, len(m.ext.discoverResults)-1), m.ext.discoverCursor+max(1, m.height/2))
			m.ensureExtDiscoverCursorVisible()
		case "pgup":
			m.ext.discoverCursor = max(0, m.ext.discoverCursor-max(1, m.height/2))
			m.ensureExtDiscoverCursorVisible()
		case "home":
			m.ext.discoverCursor = 0
			m.ensureExtDiscoverCursorVisible()
		case "end":
			m.ext.discoverCursor = max(0, len(m.ext.discoverResults)-1)
			m.ensureExtDiscoverCursorVisible()
		case "a", "enter":
			return m.extensionsActivate("ext:discover-install")
		case "g":
			return m.extensionsActivate("ext:discover-dest")
		}
		return m, nil, true

	case "extensions-plugin-discover":
		if m.ext.pluginCatalogSearching {
			switch k {
			case "esc":
				if m.ext.pluginCatalogFilter != "" {
					m.ext.pluginCatalogFilter = ""
					m.input.SetValue("")
					m.ext.pluginCatalogCursor = 0
					m.ext.pluginCatalogScroll = 0
				} else {
					m.ext.pluginCatalogSearching = false
					m.input.Blur()
				}
				return m, nil, true
			case "enter":
				m.ext.pluginCatalogSearching = false
				m.input.Blur()
				return m, nil, true
			default:
				var cmd tea.Cmd
				m.input, cmd = m.input.Update(key)
				m.ext.pluginCatalogFilter = m.input.Value()
				m.ext.pluginCatalogCursor = 0
				m.ext.pluginCatalogScroll = 0
				return m, cmd, true
			}
		}
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "/":
			return m.extensionsActivate("ext:pcat-focus")
		case "down", "j":
			if items := m.filteredPluginCatalog(); len(items) > 0 {
				m.ext.pluginCatalogCursor = min(len(items)-1, m.ext.pluginCatalogCursor+1)
				m.ensureExtPluginCatalogCursorVisible()
			}
		case "up", "k":
			m.ext.pluginCatalogCursor = max(0, m.ext.pluginCatalogCursor-1)
			m.ensureExtPluginCatalogCursorVisible()
		case "pgdown":
			if items := m.filteredPluginCatalog(); len(items) > 0 {
				m.ext.pluginCatalogCursor = min(len(items)-1, m.ext.pluginCatalogCursor+max(1, m.height/2))
				m.ensureExtPluginCatalogCursorVisible()
			}
		case "pgup":
			m.ext.pluginCatalogCursor = max(0, m.ext.pluginCatalogCursor-max(1, m.height/2))
			m.ensureExtPluginCatalogCursorVisible()
		case "home":
			m.ext.pluginCatalogCursor = 0
			m.ensureExtPluginCatalogCursorVisible()
		case "end":
			if items := m.filteredPluginCatalog(); len(items) > 0 {
				m.ext.pluginCatalogCursor = len(items) - 1
				m.ensureExtPluginCatalogCursorVisible()
			}
		case "a", "enter":
			return m.extensionsActivate("ext:pcat-install")
		case "m":
			return m.extensionsActivate("ext:pcat-market")
		case "r":
			return m.extensionsActivate("ext:pcat-refresh")
		}
		return m, nil, true

	case "extensions-marketplaces":
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			items := m.currentMarketplaces()
			m.ext.marketplacesCursor = min(max(0, len(items)-1), m.ext.marketplacesCursor+1)
		case "up", "k":
			m.ext.marketplacesCursor = max(0, m.ext.marketplacesCursor-1)
		case "a":
			if m.ext.scope.EnvKind == extEnvCodex {
				return m.extensionsActivate("ext:mkt-add")
			}
		case "u":
			if m.ext.scope.EnvKind == extEnvCodex {
				return m.extensionsActivate("ext:mkt-upgrade")
			}
		case "x":
			if m.ext.scope.EnvKind == extEnvCodex {
				return m.extensionsActivate("ext:mkt-remove")
			}
		case "v":
			if m.ext.scope.EnvKind == extEnvAGY {
				return m.extensionsActivate("ext:mkt-validate")
			}
		case "L":
			if m.ext.scope.EnvKind == extEnvAGY {
				return m.extensionsActivate("ext:mkt-link")
			}
		case "r":
			return m.extensionsActivate("ext:mkt-refresh")
		}
		return m, nil, true

	case "extensions-project":
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.ext.projectCursor = min(max(0, len(m.ext.projectChoices)-1), m.ext.projectCursor+1)
		case "up", "k":
			m.ext.projectCursor = max(0, m.ext.projectCursor-1)
		case "enter":
			return m.extensionsActivate("ext:project-apply")
		}
		return m, nil, true

	case "extensions-herdr-notif":
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.ext.notifCursor = min(2, m.ext.notifCursor+1)
		case "up", "k":
			m.ext.notifCursor = max(0, m.ext.notifCursor-1)
		case " ", "space", "right", "l":
			return m.extensionsActivate("ext:notif-cycle")
		case "left", "h":
			return m.extensionsActivate("ext:notif-prev")
		case "enter", "ctrl+s":
			return m.extensionsActivate("ext:notif-save")
		}
		return m, nil, true

	case "extensions-hook-template":
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.ext.hookTemplateCursor = min(max(0, len(m.ext.hookTemplates)-1), m.ext.hookTemplateCursor+1)
		case "up", "k":
			m.ext.hookTemplateCursor = max(0, m.ext.hookTemplateCursor-1)
		case "t", "tab":
			return m.extensionsActivate("ext:hook-tpl-dest")
		case "w":
			return m.extensionsActivate("ext:ws-hook-open")
		case "enter":
			return m.extensionsActivate("ext:hook-tpl-install")
		}
		return m, nil, true

	case "extensions-mcp-copy":
		if m.ext.mcpCopyPlan != nil {
			switch k {
			case "esc", "q":
				return m.extensionsActivate("ext:back")
			case "y", "enter":
				return m.extensionsActivate("ext:mcp-copy-exec")
			case "down", "j":
				m.scroll++
			case "up", "k":
				m.scroll = max(0, m.scroll-1)
			}
			return m, nil, true
		}
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.ext.mcpCopyTargetCursor = min(max(0, len(m.ext.mcpCopyTargets)-1), m.ext.mcpCopyTargetCursor+1)
		case "up", "k":
			m.ext.mcpCopyTargetCursor = max(0, m.ext.mcpCopyTargetCursor-1)
		case "enter":
			return m.extensionsActivate("ext:mcp-copy-plan")
		}
		return m, nil, true

	case "extensions-plugin-sync":
		if m.ext.pluginSyncResult != nil {
			switch k {
			case "esc", "enter", "q":
				return m.extensionsActivate("ext:back")
			case "down", "j":
				m.scroll++
			case "up", "k":
				m.scroll = max(0, m.scroll-1)
			}
			return m, nil, true
		}
		if m.ext.pluginSyncPlan != nil {
			switch k {
			case "esc", "q":
				return m.extensionsActivate("ext:back")
			case "y", "enter":
				return m.extensionsActivate("ext:psync-exec")
			case "down", "j":
				m.scroll++
			case "up", "k":
				m.scroll = max(0, m.scroll-1)
			}
			return m, nil, true
		}
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.ext.pluginSyncSourceCursor = min(max(0, len(m.ext.pluginSyncSources)-1), m.ext.pluginSyncSourceCursor+1)
		case "up", "k":
			m.ext.pluginSyncSourceCursor = max(0, m.ext.pluginSyncSourceCursor-1)
		case "enter":
			return m.extensionsActivate("ext:psync-plan")
		}
		return m, nil, true

	case "extensions-detail":
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case " ", "space":
			return m.extensionsActivate("ext:toggle")
		case "s":
			return m.extensionsActivate("ext:share")
		case "u":
			return m.extensionsActivate("ext:update")
		case "f":
			return m.extensionsActivate("ext:fix")
		case "t":
			return m.extensionsActivate("ext:test")
		case "down", "j":
			m.scroll++
		case "up", "k":
			m.scroll = max(0, m.scroll-1)
		case "pgdown":
			m.scroll += 8
		case "pgup":
			m.scroll = max(0, m.scroll-8)
		}
		return m, nil, true

	case "extensions-remove-confirm":
		switch k {
		case "y":
			return m.extensionsActivate("ext:remove-confirm")
		case "esc", "enter", "q":
			return m.extensionsActivate("ext:back")
		}
		return m, nil, true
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
			m.input, cmd = m.input.Update(key)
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

	if m.activeExtCategory() == extCatRules {
		return m, nil, true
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
	case " ", "space":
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
		if m.activeExtCategory() == extCatHooks || m.activeExtCategory() == extCatMCP {
			return m.extensionsActivate("ext:editor")
		}
	}
	return m, nil, true
}

// --- Action Handlers ---

func (m *harborModel) beginSkillsSearch() tea.Cmd {
	svc := m.extensionsV2()
	if svc == nil {
		m.ext.discoverErr = "Skills search is unavailable."
		return nil
	}
	query := strings.TrimSpace(m.ext.discoverQuery)
	m.ext.discoverLoading = true
	m.ext.discoverSubmitted = true
	m.ext.discoverResults = nil
	m.ext.discoverCursor = 0
	m.ext.discoverScroll = 0
	m.ext.discoverErr = ""
	m.ext.discoverGeneration++
	gen := m.ext.discoverGeneration
	scope := m.ext.scope
	scopeKey := scope.scopeKey()
	return func() tea.Msg {
		results, err := svc.SearchSkillsCatalog(context.Background(), scope, query)
		return appExtSkillSearchLoaded{generation: gen, scopeKey: scopeKey, results: results, err: err}
	}
}

func (m *harborModel) beginPluginCatalogLoad() tea.Cmd {
	scope := m.ext.scope
	scopeKey := scope.scopeKey()
	if m.ext.pluginCatalogScopeKey != scopeKey {
		m.ext.pluginCatalog = nil
		m.ext.pluginCatalogScopeKey = ""
		m.ext.pluginCatalogCursor = 0
		m.ext.pluginCatalogScroll = 0
	}
	svc := m.extensionsV2()
	if svc == nil {
		res := pluginCatalogResult{State: pluginCatalogError, Error: "Extensions service is unavailable."}
		if m.ext.pluginCatalog != nil && m.ext.pluginCatalogScopeKey == scopeKey && len(m.ext.pluginCatalog.Available) > 0 {
			res.Available = append([]pluginEntry(nil), m.ext.pluginCatalog.Available...)
			res.Marketplaces = append([]pluginMarketplaceItem(nil), m.ext.pluginCatalog.Marketplaces...)
		}
		m.ext.pluginCatalog = &res
		m.ext.pluginCatalogScopeKey = scopeKey
		return nil
	}
	m.ext.pluginCatalogLoading = true
	m.ext.pluginCatalogGen++
	gen := m.ext.pluginCatalogGen
	return func() tea.Msg {
		res, err := svc.InspectPluginsCatalogV2(context.Background(), scope)
		return appExtPluginCatalogLoaded{generation: gen, scopeKey: scopeKey, result: res, err: err}
	}
}

func (m *harborModel) beginMarketplacesLoad() tea.Cmd {
	m.clearMarketplacesState()
	svc := m.extensionsV2()
	if svc == nil {
		m.ext.marketplacesErr = "Extensions service is unavailable."
		return nil
	}
	m.ext.marketplacesLoading = true
	m.ext.marketplacesGen++
	gen := m.ext.marketplacesGen
	scope := m.ext.scope
	scopeKey := scope.scopeKey()
	return func() tea.Msg {
		items, notice, err := svc.ListMarketplacesV2(context.Background(), scope)
		return appExtMarketplacesLoaded{generation: gen, scopeKey: scopeKey, items: items, notice: notice, err: err}
	}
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

	case "ext:env":
		scopes := m.extAvailableScopes()
		curNoProj := scope
		curNoProj.ProjectDir = ""
		curKey := normalizeExtensionScope(curNoProj).scopeKey()
		idx := 0
		for i, sc := range scopes {
			if sc.scopeKey() == curKey {
				idx = (i + 1) % len(scopes)
				break
			}
		}
		next := scopes[idx]
		next.ProjectDir = scope.ProjectDir
		return m, m.switchExtensionScope(next), true

	case "ext:project":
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

	case "ext:collapse":
		entry, ok := m.selectedExtEntry()
		if !ok {
			return m, nil, true
		}
		if entry.parentFoldKey != "" {
			m.collapseExtSkillFold(entry.parentFoldKey)
		} else if entry.isFold && entry.foldExpanded {
			m.collapseExtSkillFold(entry.foldKey)
		}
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
			if entry.skill == nil {
				return m, nil, true
			}
			s := *entry.skill
			if !s.Toggleable {
				if s.ToggleHint != "" {
					m.ext.notice = s.ToggleHint
				} else if scope.EnvKind == extEnvAGY {
					m.ext.notice = "AGY auto-discovers skills in ~/.agents/skills; press x to remove from shared pool."
				} else {
					m.ext.notice = "Switch to a Codex Profile (e) to toggle per-profile skill availability."
				}
				m.ext.noticeWarn = false
				return m, nil, true
			}
			nextEnabled := !s.Enabled
			m.ext.busyText = fmt.Sprintf("Updating %s…", s.Name)
			return m, func() tea.Msg {
				err := svc.ToggleSkillV2(context.Background(), scope, s, nextEnabled)
				return appExtSkillActionDone{generation: gen, scopeKey: scopeKey, action: "toggle", target: s.Name, err: err}
			}, true

		case "bridge":
			if entry.bridge.ID == hookBridgeIDHerdrNotifications {
				del, delay, snd := parseHerdrNotifBridge(*entry.bridge)
				nextDel := nextToastDelivery(del)
				m.ext.busyText = "Updating Herdr notifications…"
				return m, func() tea.Msg {
					err := svc.UpdateHerdrNotificationsV2(context.Background(), nextDel, delay, snd)
					return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "notif", target: nextDel, err: err}
				}, true
			}
			m.ext.notice = "Press f to repair system bridges."
			return m, nil, true

		case "client-hook":
			h := *entry.clientHook
			if h.ReadOnly {
				m.ext.notice = "Plugin-provided hooks are read-only; toggle the parent plugin in 4 Plugins."
				m.ext.noticeWarn = false
				return m, nil, true
			}
			if !h.Toggleable {
				m.ext.notice = "Per-hook toggle is supported for Antigravity hooks.json; press E to edit Codex hooks.json."
				m.ext.noticeWarn = false
				return m, nil, true
			}
			nextEnabled := !h.Enabled
			m.ext.busyText = fmt.Sprintf("Updating hook %s…", h.Name)
			return m, func() tea.Msg {
				err := svc.ToggleClientHookV2(context.Background(), scope, h, nextEnabled)
				return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "toggle", target: h.Name, err: err}
			}, true

		case "ws-hook":
			w := *entry.wsHook
			nextEnabled := !w.Enabled
			m.ext.busyText = fmt.Sprintf("Updating workspace hook %s…", w.Name)
			return m, func() tea.Msg {
				err := svc.ToggleWorkspaceHookV2(context.Background(), w.ID, nextEnabled)
				return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "toggle", target: w.Name, err: err}
			}, true

		case "mcp":
			s := *entry.mcp
			if s.ReadOnly {
				m.ext.notice = "Plugin MCP servers are read-only; toggle the parent plugin in 4 Plugins."
				m.ext.noticeWarn = false
				return m, nil, true
			}
			nextEnabled := !s.Enabled
			m.ext.busyText = fmt.Sprintf("Updating MCP %s…", s.Name)
			return m, func() tea.Msg {
				err := svc.ToggleMCPV2(context.Background(), scope, s, nextEnabled)
				return appExtMCPActionDone{generation: gen, scopeKey: scopeKey, action: "toggle", target: s.Name, err: err}
			}, true

		case "plugin":
			pl := *entry.plugin
			if !pl.Toggleable {
				m.ext.notice = "Codex plugins do not support enable/disable toggling; use a to add or x to remove."
				m.ext.noticeWarn = false
				return m, nil, true
			}
			nextEnabled := !pl.Enabled
			m.ext.busyText = fmt.Sprintf("Updating plugin %s…", pl.Name)
			return m, func() tea.Msg {
				outcome, err := svc.TogglePluginV2(context.Background(), scope, pl, nextEnabled)
				return appExtPluginActionDone{generation: gen, scopeKey: scopeKey, action: "toggle", target: pl.Name, outcome: outcome, err: err}
			}, true
		}
		return m, nil, true

	case "ext:share":
		entry, ok := m.selectedExtEntry()
		if !ok || entry.kind != "skill" || svc == nil {
			return m, nil, true
		}
		s := *entry.skill
		if !s.Shareable {
			m.ext.notice = "This skill is already in the shared ~/.agents/skills pool or not shareable."
			m.ext.noticeWarn = false
			return m, nil, true
		}
		m.ext.busyText = fmt.Sprintf("Sharing %s…", s.Name)
		return m, func() tea.Msg {
			err := svc.ShareSkillV2(context.Background(), scope, s)
			return appExtSkillActionDone{generation: gen, scopeKey: scopeKey, action: "share", target: s.Name, err: err}
		}, true

	case "ext:update":
		entry, ok := m.selectedExtEntry()
		if !ok || entry.kind != "skill" || svc == nil {
			return m, nil, true
		}
		s := *entry.skill
		if s.IsBuiltIn {
			m.ext.busyText = "Syncing built-in agent-harbor skill…"
			return m, func() tea.Msg {
				res, err := svc.SyncBundledSkill(context.Background(), scope, "global")
				return appExtSkillActionDone{generation: gen, scopeKey: scopeKey, action: "sync", target: s.Name, syncResult: &res, err: err}
			}, true
		}
		m.ext.busyText = fmt.Sprintf("Updating %s…", s.Name)
		return m, func() tea.Msg {
			res, err := svc.UpdateSkillV2(context.Background(), scope, s)
			return appExtSkillActionDone{generation: gen, scopeKey: scopeKey, action: "update", target: s.Name, result: &res, err: err}
		}, true

	case "ext:discover":
		m.screen = "extensions-discover"
		m.ext.discoverTarget = normalizeSkillInstallTarget(m.ext.scope, m.ext.discoverTarget)
		m.ext.notice = ""
		m.ext.noticeWarn = false
		return m.extensionsActivate("ext:discover-focus")

	case "ext:discover-focus":
		m.ext.discoverSearching = true
		m.input.SetValue(m.ext.discoverQuery)
		m.input.CursorEnd()
		return m, m.input.Focus(), true

	case "ext:discover-search":
		m.ext.discoverSearching = false
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.input.Blur()
		return m, m.beginSkillsSearch(), true

	case "ext:discover-dest":
		if len(availableSkillInstallTargets(m.ext.scope)) > 1 {
			m.ext.discoverTarget = nextSkillInstallTarget(m.ext.scope, m.ext.discoverTarget)
		}
		return m, nil, true

	case "ext:discover-install":
		if m.ext.discoverSearching || m.ext.discoverCursor >= len(m.ext.discoverResults) || svc == nil {
			return m, nil, true
		}
		item := m.ext.discoverResults[m.ext.discoverCursor]
		if item.Installed {
			return m, nil, true
		}
		spec := strings.TrimSpace(item.Source)
		if strings.TrimSpace(item.Skill) != "" {
			spec += " --skill " + strings.TrimSpace(item.Skill)
		}
		target := normalizeSkillInstallTarget(scope, m.ext.discoverTarget)
		idx := m.ext.discoverCursor
		m.ext.busyText = fmt.Sprintf("Installing %s…", item.Name)
		m.ext.notice = ""
		return m, func() tea.Msg {
			res, err := svc.InstallSkillV2(context.Background(), scope, spec, target)
			return appExtSkillActionDone{generation: gen, scopeKey: scopeKey, action: "install", target: item.Name, catalogIndex: idx, result: &res, err: err}
		}, true

	case "ext:add":
		m.ext.notice = ""
		m.ext.noticeWarn = false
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
			client := agyClient
			if scope.EnvKind == extEnvCodex {
				client = "codex"
			}
			m.ext.hookTemplates = hookTemplatesForClient(client)
			m.ext.hookTemplateCursor = 0
			m.ext.hookTemplateToProject = false
			m.screen = "extensions-hook-template"
			return m, nil, true
		case extCatMCP:
			m.ext.mcpAddName = ""
			m.ext.mcpAddTarget = ""
			m.ext.mcpAddCursor = 0
			m.input.SetValue("")
			m.screen = "extensions-mcp-add"
			return m, m.input.Focus(), true
		case extCatPlugins:
			m.ext.addKind = "plugin"
			m.input.SetValue("")
			m.screen = "extensions-add"
			return m, m.input.Focus(), true
		}
		return m, nil, true

	case "ext:add-dest":
		if len(availableSkillInstallTargets(m.ext.scope)) > 1 {
			m.ext.addTarget = nextSkillInstallTarget(m.ext.scope, m.ext.addTarget)
		}
		return m, nil, true

	case "ext:add-confirm":
		value := strings.TrimSpace(m.input.Value())
		if svc == nil {
			m.ext.notice = "Extensions service is unavailable."
			return m, nil, true
		}
		switch m.ext.addKind {
		case "skill":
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
			if value == "" {
				m.ext.notice = "Enter a plugin ID, local path, or Git URL."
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
			if scope.EnvKind != extEnvCodex {
				m.screen = "extensions-marketplaces"
				m.input.Blur()
				m.ext.pendingMarketplaceScope = extensionScope{}
				m.ext.notice = "Adding marketplace sources is only supported in a Codex Profile."
				m.ext.noticeWarn = true
				return m, nil, true
			}
			if m.ext.pendingMarketplaceScope.EnvKind != "" && !normalizeExtensionScope(m.ext.pendingMarketplaceScope).Equal(scope) {
				m.screen = "extensions-marketplaces"
				m.input.Blur()
				m.ext.pendingMarketplaceScope = extensionScope{}
				m.ext.notice = "Scope changed before adding marketplace; cancelled."
				m.ext.noticeWarn = true
				return m, nil, true
			}
			if value == "" {
				m.ext.notice = "Enter a Git URL or local marketplace path."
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

	case "ext:remove":
		entry, ok := m.selectedExtEntry()
		if !ok {
			return m, nil, true
		}
		m.ext.addKind = ""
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
			cp := *entry.plugin
			m.ext.removeKind = "plugin"
			m.ext.removePlugin = &cp
			m.screen = "extensions-remove-confirm"
		}
		return m, nil, true

	case "ext:remove-confirm":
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
				return appExtMCPActionDone{generation: gen, scopeKey: scopeKey, action: "remove", target: target.Name, err: err}
			}, true

		case "plugin":
			if m.ext.removePlugin == nil {
				m.screen = "extensions"
				return m, nil, true
			}
			target := *m.ext.removePlugin
			m.ext.removePlugin = nil
			m.screen = "extensions"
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

	case "ext:fix":
		entry, ok := m.selectedExtEntry()
		if !ok || entry.kind != "bridge" || svc == nil {
			return m, nil, true
		}
		b := *entry.bridge
		if !b.Fixable {
			m.ext.notice = "This bridge does not require repair."
			return m, nil, true
		}
		m.ext.busyText = fmt.Sprintf("Repairing %s…", b.Name)
		return m, func() tea.Msg {
			err := svc.RepairHookBridgeV2(context.Background(), scope, b.ID)
			return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "repair", target: b.Name, err: err}
		}, true

	case "ext:test":
		entry, ok := m.selectedExtEntry()
		if !ok || svc == nil {
			return m, nil, true
		}
		switch entry.kind {
		case "client-hook":
			h := *entry.clientHook
			m.ext.busyText = fmt.Sprintf("Dry-running %s…", h.Name)
			return m, func() tea.Msg {
				res, err := svc.DryRunClientHookV2(context.Background(), scope, h)
				return appExtHookDryRunDone{generation: gen, scopeKey: scopeKey, hookID: h.ID, result: res, err: err}
			}, true

		case "ws-hook":
			w := *entry.wsHook
			hk := workspaceEventHook{
				ID:                 w.ID,
				Name:               w.Name,
				Enabled:            w.Enabled,
				Events:             append([]string(nil), w.Events...),
				MinDurationSeconds: w.MinDurationSeconds,
				OnlyUnfocused:      w.OnlyUnfocused,
				Clients:            append([]string(nil), w.Clients...),
				Command:            w.Command,
				TimeoutSeconds:     w.TimeoutSeconds,
			}
			m.ext.busyText = fmt.Sprintf("Testing %s…", w.Name)
			return m, func() tea.Msg {
				res, err := svc.TestWorkspaceHookV2(context.Background(), hk)
				return appExtWorkspaceHookTestDone{generation: gen, scopeKey: scopeKey, hookID: w.ID, result: res, err: err}
			}, true

		case "mcp":
			s := *entry.mcp
			m.ext.busyText = fmt.Sprintf("Probing MCP %s…", s.Name)
			return m, func() tea.Msg {
				res, err := svc.ProbeMCPV2(context.Background(), scope, s)
				return appExtMCPProbeDone{generation: gen, scopeKey: scopeKey, serverID: s.ID, result: res, err: err}
			}, true
		}
		return m, nil, true

	case "ext:editor":
		path := ""
		if entry, ok := m.selectedExtEntry(); ok {
			switch entry.kind {
			case "bridge":
				if entry.bridge.ID == hookBridgeIDHerdrNotifications {
					m.openHerdrNotifEditor(*entry.bridge)
					return m, nil, true
				}
				path = entry.bridge.ConfigPath
			case "client-hook":
				if entry.clientHook.ReadOnly {
					m.ext.notice = "Plugin-managed entries are read-only; manage the parent plugin in 4 Plugins."
					m.ext.noticeWarn = true
					return m, nil, true
				}
				path = entry.clientHook.ConfigPath
			case "mcp":
				if entry.mcp.ReadOnly {
					m.ext.notice = "Plugin-managed entries are read-only; manage the parent plugin in 4 Plugins."
					m.ext.noticeWarn = true
					return m, nil, true
				}
				path = entry.mcp.ConfigPath
			}
		}
		if svc == nil {
			return m, nil, true
		}
		if path == "" && m.activeExtCategory() == extCatHooks {
			if root, err := bridgeHome(); err == nil {
				path = filepath.Join(root, workspaceHooksFileName)
			}
		}
		if strings.TrimSpace(path) == "" {
			m.ext.notice = "No editable configuration file path for the selected item."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		cmd, err := svc.ExtensionEditorCommand(context.Background(), path)
		if err != nil {
			m.ext.notice = err.Error()
			m.ext.noticeWarn = true
			return m, nil, true
		}
		cat := m.activeExtCategory()
		return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
			return appExtEditorDone{scopeKey: scopeKey, category: cat, path: path, err: err}
		}), true

	case "ext:notif-cycle", "ext:notif-prev":
		rev := id == "ext:notif-prev"
		switch m.ext.notifCursor {
		case 0:
			order := []string{"off", "herdr", "terminal", "system"}
			idx := max(0, slices.Index(order, m.ext.notifDelivery))
			if rev {
				idx = (idx + len(order) - 1) % len(order)
			} else {
				idx = (idx + 1) % len(order)
			}
			m.ext.notifDelivery = order[idx]
		case 1:
			steps := []int{0, 3, 5, 10}
			idx := max(0, slices.Index(steps, m.ext.notifDelay))
			if rev {
				idx = (idx + len(steps) - 1) % len(steps)
			} else {
				idx = (idx + 1) % len(steps)
			}
			m.ext.notifDelay = steps[idx]
		case 2:
			m.ext.notifSound = !m.ext.notifSound
		}
		return m, nil, true

	case "ext:notif-save":
		if svc == nil {
			return m, nil, true
		}
		del, delay, snd := m.ext.notifDelivery, m.ext.notifDelay, m.ext.notifSound
		m.ext.busyText = "Saving Herdr notifications…"
		return m, func() tea.Msg {
			err := svc.UpdateHerdrNotificationsV2(context.Background(), del, delay, snd)
			return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "notif", target: del, err: err}
		}, true

	case "ext:hook-tpl-dest":
		if m.ext.scope.ProjectDir != "" {
			m.ext.hookTemplateToProject = !m.ext.hookTemplateToProject
		}
		return m, nil, true

	case "ext:hook-tpl-install":
		if svc == nil || len(m.ext.hookTemplates) == 0 {
			return m, nil, true
		}
		tpl := m.ext.hookTemplates[min(max(0, m.ext.hookTemplateCursor), len(m.ext.hookTemplates)-1)]
		toProj := m.ext.hookTemplateToProject && scope.ProjectDir != ""
		m.ext.busyText = fmt.Sprintf("Installing template %s…", tpl.Name)
		return m, func() tea.Msg {
			err := svc.InstallHookTemplateV2(context.Background(), scope, tpl, toProj)
			return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "install-template", target: tpl.Name, err: err}
		}, true

	case "ext:ws-hook-open":
		m.ext.wsHookName = ""
		m.ext.wsHookCommand = ""
		m.ext.wsHookEvents = "idle,blocked,exited"
		m.ext.wsHookMinDur = workspaceHookDefaultMinDurSec
		m.ext.wsHookOnlyUnfocused = true
		m.ext.wsHookCursor = 0
		m.ext.notice = ""
		m.input.SetValue("")
		m.screen = "extensions-workspace-hook-add"
		return m, m.input.Focus(), true

	case "ext:ws-hook-save":
		if svc == nil {
			return m, nil, true
		}
		name := strings.TrimSpace(m.ext.wsHookName)
		cmdStr := strings.TrimSpace(m.ext.wsHookCommand)
		if name == "" || cmdStr == "" {
			m.ext.notice = "Name and command are required."
			return m, nil, true
		}
		var events []string
		for _, part := range strings.Split(m.ext.wsHookEvents, ",") {
			if ev := strings.ToLower(strings.TrimSpace(part)); ev != "" {
				events = append(events, ev)
			}
		}
		if len(events) == 0 {
			events = []string{workspaceHookEventIdle, workspaceHookEventBlocked}
		}
		hookID := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
		hk := workspaceEventHook{
			ID:                 hookID,
			Name:               name,
			Enabled:            true,
			Events:             events,
			MinDurationSeconds: m.ext.wsHookMinDur,
			OnlyUnfocused:      m.ext.wsHookOnlyUnfocused,
			Command:            cmdStr,
			TimeoutSeconds:     workspaceHookDefaultTimeoutSec,
		}
		m.ext.busyText = fmt.Sprintf("Saving workspace hook %s…", name)
		return m, func() tea.Msg {
			err := svc.UpsertWorkspaceHookV2(context.Background(), hk)
			return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "ws-upsert", target: name, err: err}
		}, true

	case "ext:mcp-add-save":
		if svc == nil {
			return m, nil, true
		}
		name := strings.TrimSpace(m.ext.mcpAddName)
		target := strings.TrimSpace(m.ext.mcpAddTarget)
		if name == "" || target == "" {
			m.ext.notice = "Server name and command or URL are required."
			return m, nil, true
		}
		enabled := true
		req := mcpAddRequest{Name: name, Enabled: &enabled}
		lower := strings.ToLower(target)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			req.Transport = mcpTransportHTTP
			req.URL = target
		} else {
			words := splitShellWords(target)
			if len(words) == 0 {
				m.ext.notice = "Enter a valid command or URL."
				return m, nil, true
			}
			req.Transport = mcpTransportStdio
			req.Command = words[0]
			if len(words) > 1 {
				req.Args = words[1:]
			}
		}
		m.ext.busyText = fmt.Sprintf("Adding MCP server %s…", name)
		return m, func() tea.Msg {
			err := svc.AddMCPV2(context.Background(), scope, req)
			return appExtMCPActionDone{generation: gen, scopeKey: scopeKey, action: "add", target: name, err: err}
		}, true

	case "ext:mcp-copy":
		entry, ok := m.selectedExtEntry()
		if !ok || entry.kind != "mcp" {
			return m, nil, true
		}
		cp := *entry.mcp
		curNoProj := scope
		curNoProj.ProjectDir = ""
		curKey := normalizeExtensionScope(curNoProj).scopeKey()
		var targets []extensionScope
		for _, sc := range m.extAvailableScopes() {
			if sc.EnvKind == extEnvShared {
				continue
			}
			if sc.scopeKey() == curKey {
				continue
			}
			targets = append(targets, sc)
		}
		m.ext.mcpCopySource = &cp
		m.ext.mcpCopyTargets = targets
		m.ext.mcpCopyTargetCursor = 0
		m.ext.mcpCopyPlan = nil
		m.ext.mcpCopyTargetScope = nil
		m.ext.mcpCopyLoading = false
		m.ext.mcpCopyErr = ""
		m.screen = "extensions-mcp-copy"
		m.scroll = 0
		return m, nil, true

	case "ext:mcp-copy-plan":
		if svc == nil || m.ext.mcpCopySource == nil || len(m.ext.mcpCopyTargets) == 0 {
			return m, nil, true
		}
		targetScope := m.ext.mcpCopyTargets[min(max(0, m.ext.mcpCopyTargetCursor), len(m.ext.mcpCopyTargets)-1)]
		item := *m.ext.mcpCopySource
		m.ext.mcpCopyLoading = true
		m.ext.mcpCopyErr = ""
		m.ext.mcpCopyGen++
		cgen := m.ext.mcpCopyGen
		return m, func() tea.Msg {
			plan, err := svc.PlanMCPCopyV2(context.Background(), item, targetScope)
			return appExtMCPCopyPlanLoaded{generation: cgen, scopeKey: scopeKey, targetScope: targetScope, plan: plan, err: err}
		}, true

	case "ext:mcp-copy-exec":
		if svc == nil || m.ext.mcpCopyPlan == nil || m.ext.mcpCopyTargetScope == nil {
			return m, nil, true
		}
		plan := *m.ext.mcpCopyPlan
		targetScope := *m.ext.mcpCopyTargetScope
		m.ext.busyText = fmt.Sprintf("Copying MCP %s…", plan.ServerName)
		return m, func() tea.Msg {
			err := svc.ExecuteMCPCopyV2(context.Background(), plan, targetScope)
			return appExtMCPActionDone{generation: gen, scopeKey: scopeKey, action: "copy", target: plan.ServerName, err: err}
		}, true

	case "ext:plugin-discover":
		m.screen = "extensions-plugin-discover"
		m.ext.pluginCatalogFilter = ""
		m.ext.pluginCatalogMarket = ""
		m.ext.pluginCatalogSearching = false
		m.ext.pluginCatalogCursor = 0
		m.ext.pluginCatalogScroll = 0
		m.ext.notice = ""
		m.ext.noticeWarn = false
		return m, m.beginPluginCatalogLoad(), true

	case "ext:pcat-focus":
		m.ext.pluginCatalogSearching = true
		m.input.SetValue(m.ext.pluginCatalogFilter)
		m.input.CursorEnd()
		return m, m.input.Focus(), true

	case "ext:pcat-blur":
		m.ext.pluginCatalogSearching = false
		m.input.Blur()
		return m, nil, true

	case "ext:pcat-market":
		mkts := append([]string{""}, m.pluginCatalogMarketplaces()...)
		idx := max(0, slices.Index(mkts, m.ext.pluginCatalogMarket))
		m.ext.pluginCatalogMarket = mkts[(idx+1)%len(mkts)]
		m.ext.pluginCatalogCursor = 0
		m.ext.pluginCatalogScroll = 0
		return m, nil, true

	case "ext:pcat-refresh":
		return m, m.beginPluginCatalogLoad(), true

	case "ext:pcat-install":
		if svc == nil {
			return m, nil, true
		}
		items := m.filteredPluginCatalog()
		if len(items) == 0 {
			return m, nil, true
		}
		idx := min(max(0, m.ext.pluginCatalogCursor), len(items)-1)
		item := items[idx]
		if item.Installed {
			return m, nil, true
		}
		m.ext.busyText = fmt.Sprintf("Installing plugin %s…", item.ID)
		m.ext.notice = ""
		return m, func() tea.Msg {
			outcome, err := svc.RunPluginActionV2(context.Background(), scope, "add", item.ID)
			return appExtPluginActionDone{generation: gen, scopeKey: scopeKey, action: "add", target: item.ID, catalogIndex: idx, outcome: outcome, err: err}
		}, true

	case "ext:marketplaces":
		m.screen = "extensions-marketplaces"
		m.ext.marketplacesCursor = 0
		m.ext.notice = ""
		m.ext.noticeWarn = false
		return m, m.beginMarketplacesLoad(), true

	case "ext:mkt-refresh":
		return m, m.beginMarketplacesLoad(), true

	case "ext:mkt-add":
		if scope.EnvKind != extEnvCodex {
			m.ext.notice = "Adding marketplace sources is only supported in a Codex Profile."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		m.ext.addKind = "marketplace"
		m.ext.pendingMarketplaceScope = normalizeExtensionScope(scope)
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.input.SetValue("")
		m.screen = "extensions-add"
		return m, m.input.Focus(), true

	case "ext:mkt-validate":
		if scope.EnvKind != extEnvAGY {
			m.ext.notice = "Plugin validation is only supported in Antigravity."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		m.ext.addKind = "agy-validate"
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.input.SetValue("")
		m.screen = "extensions-add"
		return m, m.input.Focus(), true

	case "ext:mkt-link":
		if scope.EnvKind != extEnvAGY {
			m.ext.notice = "Marketplace link generation is only supported in Antigravity."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		m.ext.addKind = "agy-link"
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.input.SetValue("")
		m.screen = "extensions-add"
		return m, m.input.Focus(), true

	case "ext:mkt-upgrade":
		if scope.EnvKind != extEnvCodex {
			m.ext.notice = "Upgrading marketplaces is only supported in a Codex Profile."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		items := m.currentMarketplaces()
		if svc == nil || m.ext.marketplacesLoading || len(items) == 0 {
			if m.ext.marketplacesScopeKey != "" && m.ext.marketplacesScopeKey != scopeKey {
				m.ext.notice = "Marketplaces list is out of date for the current scope; refresh first."
				m.ext.noticeWarn = true
			}
			return m, nil, true
		}
		sel := items[min(max(0, m.ext.marketplacesCursor), len(items)-1)]
		if sel.ReadOnly() {
			m.ext.notice = "Bundled marketplace is read-only and managed by Codex."
			return m, nil, true
		}
		capturedScope := normalizeExtensionScope(scope)
		capturedScopeKey := capturedScope.scopeKey()
		m.ext.pendingMarketplaceScope = capturedScope
		if !m.ext.pendingMarketplaceScope.Equal(m.ext.scope) {
			m.ext.pendingMarketplaceScope = extensionScope{}
			m.ext.notice = "Scope changed before upgrading marketplace; cancelled."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		m.ext.pendingMarketplaceScope = extensionScope{}
		m.ext.busyText = fmt.Sprintf("Upgrading marketplace %s…", sel.Name)
		return m, func() tea.Msg {
			outcome, err := svc.RunPluginActionV2(context.Background(), capturedScope, "marketplace-upgrade", sel.Name)
			return appExtPluginActionDone{generation: gen, scopeKey: capturedScopeKey, action: "marketplace-upgrade", target: sel.Name, catalogIndex: -1, outcome: outcome, err: err}
		}, true

	case "ext:mkt-remove":
		if scope.EnvKind != extEnvCodex {
			m.ext.notice = "Removing marketplaces is only supported in a Codex Profile."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		items := m.currentMarketplaces()
		if m.ext.marketplacesLoading || len(items) == 0 {
			if m.ext.marketplacesScopeKey != "" && m.ext.marketplacesScopeKey != scopeKey {
				m.ext.notice = "Marketplaces list is out of date for the current scope; refresh first."
				m.ext.noticeWarn = true
			}
			return m, nil, true
		}
		sel := items[min(max(0, m.ext.marketplacesCursor), len(items)-1)]
		if sel.ReadOnly() {
			m.ext.notice = "Bundled marketplace is read-only and cannot be removed."
			return m, nil, true
		}
		cp := sel
		m.ext.addKind = "marketplace"
		m.ext.removeKind = "marketplace"
		m.ext.removeMarketplace = &cp
		m.ext.pendingMarketplaceScope = normalizeExtensionScope(scope)
		m.screen = "extensions-remove-confirm"
		return m, nil, true

	case "ext:plugin-sync":
		if scope.EnvKind != extEnvCodex || scope.Binding == nil {
			m.ext.notice = "Switch to a Codex Profile to sync plugins across Profiles."
			return m, nil, true
		}
		var sources []profile
		for _, p := range m.extCodexProfiles() {
			if p.ID != scope.Binding.ProfileID {
				sources = append(sources, p)
			}
		}
		m.ext.pluginSyncSources = sources
		m.ext.pluginSyncSourceCursor = 0
		m.ext.pluginSyncPlan = nil
		m.ext.pluginSyncResult = nil
		m.ext.pluginSyncLoading = false
		m.ext.pluginSyncErr = ""
		m.screen = "extensions-plugin-sync"
		m.scroll = 0
		return m, nil, true

	case "ext:psync-plan":
		if svc == nil || scope.Binding == nil || len(m.ext.pluginSyncSources) == 0 {
			return m, nil, true
		}
		srcProf := m.ext.pluginSyncSources[min(max(0, m.ext.pluginSyncSourceCursor), len(m.ext.pluginSyncSources)-1)]
		srcBind, err := bindingOf(srcProf, "codex")
		if err != nil {
			m.ext.pluginSyncErr = err.Error()
			return m, nil, true
		}
		dstBind := *scope.Binding
		m.ext.pluginSyncLoading = true
		m.ext.pluginSyncErr = ""
		m.ext.pluginSyncGen++
		sgen := m.ext.pluginSyncGen
		return m, func() tea.Msg {
			plan, err := svc.PlanPluginSyncV2(context.Background(), srcBind, dstBind)
			return appExtPluginSyncPlanLoaded{generation: sgen, scopeKey: scopeKey, plan: plan, err: err}
		}, true

	case "ext:psync-exec":
		if svc == nil || m.ext.pluginSyncPlan == nil {
			return m, nil, true
		}
		plan := *m.ext.pluginSyncPlan
		if len(plan.MarketplacesToAdd) == 0 && len(plan.PluginsToInstall) == 0 {
			m.screen = "extensions"
			return m, nil, true
		}
		m.ext.pluginSyncLoading = true
		m.ext.pluginSyncErr = ""
		m.ext.pluginSyncGen++
		sgen := m.ext.pluginSyncGen
		return m, func() tea.Msg {
			res, err := svc.ExecutePluginSyncV2(context.Background(), plan)
			return appExtPluginSyncDone{generation: sgen, scopeKey: scopeKey, result: res, err: err}
		}, true
	}

	return m, nil, true
}
