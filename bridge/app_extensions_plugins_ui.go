package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// --- Plugins Helpers, Filtering & List Building ---

func (m harborModel) extCodexProfiles() []profile {
	var out []profile
	for _, p := range m.profiles {
		if _, err := bindingOf(p, "codex"); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func (m *harborModel) clearMarketplacesState() {
	m.ext.marketplaces = nil
	m.ext.marketplacesScopeKey = ""
	m.ext.marketplacesNotice = ""
	m.ext.marketplacesErr = ""
	m.ext.marketplacesLoading = false
	m.ext.marketplacesCursor = 0
	m.ext.marketplacesVP = extPickerViewport{}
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

func (m harborModel) extBuildPluginEntries() ([]extListEntry, int, int) {
	var entries []extListEntry
	vTop, flatIdx := 0, 0
	plugins := m.filteredPlugins()
	entries = append(entries, extListEntry{isHeader: true, title: "Installed Plugins", meta: strconv.Itoa(len(plugins)), top: vTop})
	vTop++
	for i := range plugins {
		it := plugins[i]
		entries = append(entries, extListEntry{index: flatIdx, first: i == 0, top: vTop, kind: "plugin", plugin: &it})
		vTop += 2
		flatIdx++
	}
	return entries, flatIdx, vTop
}

func (m harborModel) extPluginRowData(pl *pluginEntry) (title, badge, badgeRole, sub string) {
	if pl == nil {
		return "", "", "muted", ""
	}
	title = cleanUI(pl.Name)
	if pl.Toggleable || pl.Client == claudeClient {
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
	return title, badge, badgeRole, sub
}

// --- Plugin Preview ---

func (m harborModel) renderExtPluginPreview(r *uiPage, pl *pluginEntry, wrapW int) {
	if pl == nil {
		return
	}
	r.columnHeader(pl.Name, false)
	status := "Installed"
	statusRole := "ok"
	if pl.Toggleable || pl.Client == claudeClient {
		if pl.Enabled {
			status, statusRole = "Enabled", "ok"
		} else {
			status, statusRole = "Disabled", "muted"
		}
	}
	extPreviewKV(r, wrapW, "Status", status, statusRole)
	if pl.Version != "" {
		extPreviewKV(r, wrapW, "Version", pl.Version, "value")
	}
	if pl.Marketplace != "" {
		extPreviewKV(r, wrapW, "Marketplace", pl.Marketplace, "value")
	}
	if pl.Source != "" {
		src := pl.Source
		if pl.SourceType != "" {
			src = pl.SourceType + " · " + src
		}
		extPreviewKV(r, wrapW, "Source", src, "value")
	}
	if pl.InstallPath != "" {
		extPreviewKV(r, wrapW, "Path", pl.InstallPath, "value")
	}
	if pl.Description != "" {
		r.line("")
		extPreviewWrapped(r, wrapW, "value", pl.Description)
	}
	if pl.Bundle != nil {
		r.line("")
		extPreviewSection(r, "Bundle Breakdown", "")
		formatNames := func(label string, items []string) {
			if len(items) == 0 {
				extPreviewKV(r, wrapW, label, "0", "muted")
				return
			}
			extPreviewKV(r, wrapW, label, fmt.Sprintf("%d · %s", len(items), strings.Join(items, ", ")), "value")
		}
		formatNames("Skills", pl.Bundle.Skills)
		formatNames("Hooks", pl.Bundle.Hooks)
		formatNames("MCP Servers", pl.Bundle.MCPServers)
		formatNames("Rules", pl.Bundle.Rules)
	}
	if pl.Client == claudeClient {
		extPreviewKV(r, wrapW, "ID", pl.ID, "value")
		extPreviewKV(r, wrapW, "Scope", pl.Scope, "value")
		if !pl.Toggleable {
			extPreviewWrapped(r, wrapW, "muted", "Read-only in Harbor.")
		}
	}
	if !pl.Toggleable && strings.EqualFold(pl.Client, "codex") {
		r.line("")
		extPreviewWrapped(r, wrapW, "muted", "Codex plugins do not support enable/disable toggling; use a to add or x to remove.")
	}
}

// --- Plugins Discover Subscreen ---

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
	mkts := m.pluginCatalogMarketplaces()
	if len(mkts) >= 1 {
		p.line(paint(fg("muted"), "Env: ") + paint(fg("text"), m.extScopeEnvLabel(m.ext.scope, false)))
		choices := append([]string{"All marketplaces"}, mkts...)
		selIdx := 0
		if m.ext.pluginCatalogMarket != "" {
			for i, mk := range mkts {
				if strings.EqualFold(mk, m.ext.pluginCatalogMarket) {
					selIdx = i + 1
					break
				}
			}
		}
		p.inlineChoiceBar(uiInlineChoiceBar{
			ID:          "ext:pcat-mktbar",
			Label:       "Marketplace",
			Choices:     choices,
			SelectedIdx: selIdx,
		})
	} else {
		p.line(paint(fg("muted"), "Env: ") + paint(fg("text"), m.extScopeEnvLabel(m.ext.scope, false)) +
			paint(fg("muted"), " · Marketplace: ") + paint(fg("brand"), "All marketplaces"))
	}
	p.search(m.ext.pluginCatalogFilter, "Filter available plugins", m.ext.pluginCatalogSearching, m.input)
	p.PinnedTop = len(p.Lines)

	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")

	if m.ext.busyText != "" {
		extNarrowWrap(&p, "brand", "⏳ "+m.ext.busyText)
	} else if m.ext.notice != "" {
		role := "value"
		if m.ext.noticeWarn {
			role = "warn"
		}
		extNarrowWrap(&p, role, m.ext.notice)
	}

	if m.ext.pluginCatalogLoading && m.ext.pluginCatalog == nil {
		p.emptyState("Loading plugin catalog…")
		return p.withViewportFooter(footer, m.height, 0)
	}

	cat := m.ext.pluginCatalog
	if cat == nil {
		p.emptyState("Plugin catalog not loaded. Press r to refresh.")
		return p.withViewportFooter(footer, m.height, 0)
	}

	scrollDocument := func() uiPage {
		out := p.withViewportFooter(footer, m.height, m.ext.pluginCatalogScroll)
		out.ListStart = clampScroll(m.ext.pluginCatalogScroll, 0, out.MaxScroll)
		return out
	}
	switch cat.State {
	case pluginCatalogError:
		errMsg := cat.Error
		if errMsg == "" {
			errMsg = "Plugin catalog could not be loaded."
		}
		extNarrowWrap(&p, "warn", "⚠ "+errMsg+" Press r to retry.")
		if len(cat.Available) == 0 {
			return scrollDocument()
		}
	case pluginCatalogPartial:
		notice := cat.Notice
		if notice == "" {
			notice = "Official remote catalog unavailable; showing local/Git marketplaces."
		}
		extNarrowWrap(&p, "warn", "⚠ "+notice)
	case pluginCatalogEmpty:
		msg := cat.Notice
		if msg == "" {
			msg = "No installable plugins found in configured marketplaces."
		}
		p.emptyState(msg)
		return scrollDocument()
	}

	items := m.filteredPluginCatalog()
	if len(items) == 0 {
		p.emptyState("No matching plugins.")
		return scrollDocument()
	}
	if !m.ext.pluginCatalogSearching {
		footer.Hint = "↑↓/jk select · a install · m marketplace"
	}
	footerBar := footer.shortcutBar()

	listH := max(1, m.height-len(footerBar.Lines)-len(p.Lines))
	cursor := max(0, min(m.ext.pluginCatalogCursor, len(items)-1))
	listItems := make([]uiListItem, len(items))
	for i, it := range items {
		id := fmt.Sprintf("ext-pcat:%d", i)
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
		listItems[i] = uiListItem{
			ID:    id,
			Label: cleanUI(it.ID),
			Value: meta,
			Row:   m.extRowStyle(id, i == cursor && !m.ext.pluginCatalogSearching, it.Installed),
		}
	}

	winCursor := cursor
	if m.ext.pluginCatalogFreeScroll {
		winCursor = max(0, min(m.ext.pluginCatalogScroll, len(listItems)-1))
	}
	p.list(uiListSpec{
		Pointer: m.mousePosition,
		Items:   listItems,
		Height:  listH,
		Cursor:  winCursor,
		Query:   m.ext.pluginCatalogFilter,
		WindowStartFn: func(_, _ int) (int, bool) {
			return m.ext.pluginCatalogScroll, true
		},
	})
	listMaxScroll := p.MaxScroll
	out := p.dockFooter(footerBar, m.height, 0)
	out.MaxScroll = max(out.MaxScroll, listMaxScroll)
	return out
}

func (m *harborModel) ensureExtPluginCatalogCursorVisible() {
	items := m.filteredPluginCatalog()
	if len(items) == 0 {
		m.ext.pluginCatalogScroll = 0
		m.ext.pluginCatalogFreeScroll = false
		return
	}
	m.ext.pluginCatalogFreeScroll = false
	p := m.extensionsPluginDiscoverPage()
	if p.MaxScroll == 0 {
		m.ext.pluginCatalogScroll = 0
		return
	}
	capacity := max(1, len(items)-p.MaxScroll)
	cursor := max(0, min(m.ext.pluginCatalogCursor, len(items)-1))
	scroll := clampScroll(m.ext.pluginCatalogScroll, 0, p.MaxScroll)
	if cursor < scroll {
		scroll = cursor
	} else if cursor >= scroll+capacity {
		scroll = cursor - capacity + 1
	}
	m.ext.pluginCatalogScroll = clampScroll(scroll, 0, p.MaxScroll)
}

func (m *harborModel) beginPluginCatalogLoad() tea.Cmd {
	scope := m.ext.scope
	scopeKey := scope.scopeKey()
	if m.ext.pluginCatalogScopeKey != scopeKey {
		m.ext.pluginCatalog = nil
		m.ext.pluginCatalogScopeKey = ""
		m.ext.pluginCatalogCursor = 0
		m.ext.pluginCatalogScroll = 0
		m.ext.pluginCatalogFreeScroll = false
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

// --- Marketplaces Subscreen ---

func (m harborModel) extensionsMarketplacesPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Marketplaces")
	p.line(paint(fg("muted"), "Env: ") + paint(fg("text"), m.extScopeEnvLabel(m.ext.scope, false)))
	p.PinnedTop = len(p.Lines)

	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")

	if m.ext.busyText != "" {
		extNarrowWrap(&p, "brand", "⏳ "+m.ext.busyText)
	} else if m.ext.notice != "" {
		role := "value"
		if m.ext.noticeWarn {
			role = "warn"
		}
		extNarrowWrap(&p, role, m.ext.notice)
	}
	items := m.currentMarketplaces()
	if m.ext.marketplacesNotice != "" && (len(items) > 0 || m.ext.scope.EnvKind == extEnvCodex) {
		extNarrowWrap(&p, "warn", "⚠ "+m.ext.marketplacesNotice)
	}
	if m.ext.marketplacesLoading && len(items) == 0 {
		p.emptyState("Loading marketplaces…")
		return p.withViewportFooter(footer, m.height, m.scroll)
	}
	if m.ext.marketplacesErr != "" {
		extNarrowWrap(&p, "warn", m.ext.marketplacesErr)
		return p.withViewportFooter(footer, m.height, m.scroll)
	}
	if len(items) == 0 {
		switch m.ext.scope.EnvKind {
		case extEnvAGY:
			p.emptyState("Antigravity uses CLI plugin tools rather than Codex marketplaces. Press v to validate or L to generate a link.")
		case extEnvClaude:
			p.emptyState("No Claude marketplaces configured. Press a to add a trusted local source.")
		case extEnvCodex:
			p.emptyState("No marketplaces configured. Press a to add a Git or local marketplace.")
		default:
			emptyMsg := m.ext.marketplacesNotice
			if emptyMsg == "" {
				emptyMsg = "Select a Codex or Claude Profile to manage marketplaces."
			}
			p.emptyState(emptyMsg)
		}
		return p.withViewportFooter(footer, m.height, m.scroll)
	}

	footer.Hint = "↑↓/jk select"
	footerBar := footer.shortcutBar()

	listH := max(1, m.height-len(footerBar.Lines)-len(p.Lines))
	cursor := max(0, min(m.ext.marketplacesCursor, len(items)-1))
	listItems := make([]uiListItem, len(items))
	for i, mk := range items {
		id := fmt.Sprintf("ext-mkt:%d", i)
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
		listItems[i] = uiListItem{
			ID:    id,
			Label: cleanUI(mk.Name),
			Value: strings.Join(metaParts, " · "),
			Row:   m.extRowStyle(id, i == cursor, false),
		}
	}
	return m.renderExtPickerList(&p, footerBar, m.height, listItems, cursor, m.ext.marketplacesVP, listH, "")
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

// --- Cross-Profile Plugin Sync Subscreen ---

func (m harborModel) extensionsPluginSyncPage() uiPage {
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")

	if m.ext.pluginSyncLoading {
		p := newUIPage(m.width, m.height)
		p.title("Extensions / Cross-Profile Plugin Sync")
		p.PinnedTop = 1
		p.emptyState("Running cross-Profile plugin sync…")
		return p.withViewportFooter(footer, m.height, 0)
	}
	if res := m.ext.pluginSyncResult; res != nil {
		p := newUIPage(m.width, max(m.height, 256))
		p.title("Extensions / Cross-Profile Plugin Sync")
		p.PinnedTop = 1
		if m.ext.pluginSyncErr != "" {
			extNarrowWrap(&p, "warn", m.ext.pluginSyncErr)
			p.line("")
		}
		extNarrowWrap(&p, "text", fmt.Sprintf("Sync complete: %s → %s", cleanUI(res.Plan.SourceName), cleanUI(res.Plan.TargetName)))
		extNarrowWrap(&p, "ok", fmt.Sprintf("Succeeded: %d · Skipped: %d · Failed: %d", res.Succeeded, res.Skipped, res.Failed))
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
			extNarrowWrap(&p, role, line)
		}
		return p.withViewportFooter(footer, m.height, m.scroll)
	}
	if plan := m.ext.pluginSyncPlan; plan != nil {
		p := newUIPage(m.width, max(m.height, 256))
		p.title("Extensions / Cross-Profile Plugin Sync")
		p.PinnedTop = 1
		if m.ext.pluginSyncErr != "" {
			extNarrowWrap(&p, "warn", m.ext.pluginSyncErr)
			p.line("")
		}
		extNarrowWrap(&p, "text", fmt.Sprintf("Sync %s → %s", cleanUI(plan.SourceName), cleanUI(plan.TargetName)))
		extNarrowWrap(&p, "muted", "Replays declarative plugin/marketplace sources only; never copies login tokens, history, or OAuth credentials.")
		p.line("")
		if len(plan.MarketplacesToAdd) == 0 && len(plan.PluginsToInstall) == 0 {
			p.emptyState("Target Profile already has all plugins from source Profile.")
		} else {
			if len(plan.MarketplacesToAdd) > 0 {
				extNarrowBand(&p, "Marketplaces to add", strconv.Itoa(len(plan.MarketplacesToAdd)))
				for _, mk := range plan.MarketplacesToAdd {
					extNarrowWrap(&p, "text", "  + "+cleanUI(mk.Name)+" ("+cleanUI(mk.Source)+")")
				}
				p.line("")
			}
			if len(plan.PluginsToInstall) > 0 {
				extNarrowBand(&p, "Plugins to install", strconv.Itoa(len(plan.PluginsToInstall)))
				for _, pl := range plan.PluginsToInstall {
					extNarrowWrap(&p, "text", "  + "+cleanUI(pl.ID))
				}
				p.line("")
			}
		}
		if len(plan.AlreadyInstalled) > 0 {
			extNarrowWrap(&p, "muted", fmt.Sprintf("Already installed (skipped): %d", len(plan.AlreadyInstalled)))
		}
		if len(plan.SkippedBuiltIn) > 0 {
			extNarrowWrap(&p, "muted", fmt.Sprintf("Bundled marketplaces (skipped): %d", len(plan.SkippedBuiltIn)))
		}
		return p.withViewportFooter(footer, m.height, m.scroll)
	}

	p := newUIPage(m.width, m.height)
	p.title("Extensions / Cross-Profile Plugin Sync")
	if m.ext.pluginSyncErr != "" {
		extNarrowWrap(&p, "warn", m.ext.pluginSyncErr)
	}
	targetName := m.extScopeEnvLabel(m.ext.scope, false)
	extNarrowWrap(&p, "muted", "Choose source Codex Profile to sync into "+targetName+":")
	p.PinnedTop = len(p.Lines)

	footer.Hint = "↑↓/jk choose source · ↵ preview diff"
	footerBar := footer.shortcutBar()

	listH := max(1, m.height-len(footerBar.Lines)-len(p.Lines))
	items := make([]uiListItem, len(m.ext.pluginSyncSources))
	for i, prof := range m.ext.pluginSyncSources {
		id := fmt.Sprintf("ext-psync:%d", i)
		items[i] = uiListItem{
			ID:    id,
			Label: cleanUI(prof.Name),
			Value: string(prof.Kind),
			Row:   m.extRowStyle(id, i == m.ext.pluginSyncSourceCursor, false),
		}
	}
	return m.renderExtPickerList(&p, footerBar, m.height, items, m.ext.pluginSyncSourceCursor, m.ext.pluginSyncSourceVP, listH, "No other Codex Profile available to sync from.")
}

// --- Plugins Input & Actions ---

func (m harborModel) extensionsPluginsKeyInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	k, _ := textInputKey(msg)

	switch m.screen {
	case "extensions-plugin-discover":
		if m.ext.pluginCatalogSearching {
			switch k {
			case "esc":
				if m.ext.pluginCatalogFilter != "" {
					m.ext.pluginCatalogFilter = ""
					m.input.SetValue("")
					m.ext.pluginCatalogCursor = 0
					m.ext.pluginCatalogScroll = 0
					m.ext.pluginCatalogFreeScroll = false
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
				m.input, cmd = m.input.Update(msg)
				m.ext.pluginCatalogFilter = m.input.Value()
				m.ext.pluginCatalogCursor = 0
				m.ext.pluginCatalogScroll = 0
				m.ext.pluginCatalogFreeScroll = false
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
			} else {
				m.ext.pluginCatalogScroll = clampScroll(m.ext.pluginCatalogScroll, 1, m.extensionsPluginDiscoverPage().MaxScroll)
			}
		case "up", "k":
			if items := m.filteredPluginCatalog(); len(items) > 0 {
				m.ext.pluginCatalogCursor = max(0, m.ext.pluginCatalogCursor-1)
				m.ensureExtPluginCatalogCursorVisible()
			} else {
				m.ext.pluginCatalogScroll = clampScroll(m.ext.pluginCatalogScroll, -1, m.extensionsPluginDiscoverPage().MaxScroll)
			}
		case "pgdown":
			if items := m.filteredPluginCatalog(); len(items) > 0 {
				m.ext.pluginCatalogCursor = min(len(items)-1, m.ext.pluginCatalogCursor+max(1, m.height/2))
				m.ensureExtPluginCatalogCursorVisible()
			} else {
				m.ext.pluginCatalogScroll = clampScroll(m.ext.pluginCatalogScroll, 8, m.extensionsPluginDiscoverPage().MaxScroll)
			}
		case "pgup":
			if items := m.filteredPluginCatalog(); len(items) > 0 {
				m.ext.pluginCatalogCursor = max(0, m.ext.pluginCatalogCursor-max(1, m.height/2))
				m.ensureExtPluginCatalogCursorVisible()
			} else {
				m.ext.pluginCatalogScroll = clampScroll(m.ext.pluginCatalogScroll, -8, m.extensionsPluginDiscoverPage().MaxScroll)
			}
		case "home":
			if items := m.filteredPluginCatalog(); len(items) > 0 {
				m.ext.pluginCatalogCursor = 0
				m.ensureExtPluginCatalogCursorVisible()
			} else {
				m.ext.pluginCatalogScroll = 0
			}
		case "end":
			if items := m.filteredPluginCatalog(); len(items) > 0 {
				m.ext.pluginCatalogCursor = len(items) - 1
				m.ensureExtPluginCatalogCursorVisible()
			} else {
				m.ext.pluginCatalogScroll = m.extensionsPluginDiscoverPage().MaxScroll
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
			if items := m.currentMarketplaces(); len(items) > 0 {
				m.ext.marketplacesCursor = min(len(items)-1, m.ext.marketplacesCursor+1)
				m.ext.marketplacesVP.syncCursor(m.ext.marketplacesCursor, len(items), m.extensionsMarketplacesPage().MaxScroll)
			} else {
				m.scroll = clampScroll(m.scroll, 1, m.extensionsMarketplacesPage().MaxScroll)
			}
		case "up", "k":
			if items := m.currentMarketplaces(); len(items) > 0 {
				m.ext.marketplacesCursor = max(0, m.ext.marketplacesCursor-1)
				m.ext.marketplacesVP.syncCursor(m.ext.marketplacesCursor, len(items), m.extensionsMarketplacesPage().MaxScroll)
			} else {
				m.scroll = clampScroll(m.scroll, -1, m.extensionsMarketplacesPage().MaxScroll)
			}
		case "pgdown":
			if items := m.currentMarketplaces(); len(items) > 0 {
				m.ext.marketplacesCursor = min(len(items)-1, m.ext.marketplacesCursor+max(1, m.height/2))
				m.ext.marketplacesVP.syncCursor(m.ext.marketplacesCursor, len(items), m.extensionsMarketplacesPage().MaxScroll)
			} else {
				m.scroll = clampScroll(m.scroll, 8, m.extensionsMarketplacesPage().MaxScroll)
			}
		case "pgup":
			if items := m.currentMarketplaces(); len(items) > 0 {
				m.ext.marketplacesCursor = max(0, m.ext.marketplacesCursor-max(1, m.height/2))
				m.ext.marketplacesVP.syncCursor(m.ext.marketplacesCursor, len(items), m.extensionsMarketplacesPage().MaxScroll)
			} else {
				m.scroll = clampScroll(m.scroll, -8, m.extensionsMarketplacesPage().MaxScroll)
			}
		case "home":
			if items := m.currentMarketplaces(); len(items) > 0 {
				m.ext.marketplacesCursor = 0
				m.ext.marketplacesVP.syncCursor(m.ext.marketplacesCursor, len(items), m.extensionsMarketplacesPage().MaxScroll)
			} else {
				m.scroll = 0
			}
		case "end":
			if items := m.currentMarketplaces(); len(items) > 0 {
				m.ext.marketplacesCursor = len(items) - 1
				m.ext.marketplacesVP.syncCursor(m.ext.marketplacesCursor, len(items), m.extensionsMarketplacesPage().MaxScroll)
			} else {
				m.scroll = m.extensionsMarketplacesPage().MaxScroll
			}
		case "a":
			if m.ext.scope.EnvKind == extEnvCodex || m.ext.scope.EnvKind == extEnvClaude {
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

	case "extensions-plugin-sync":
		if m.ext.pluginSyncResult != nil {
			switch k {
			case "esc", "enter", "q":
				return m.extensionsActivate("ext:back")
			case "down", "j":
				m.scroll = clampScroll(m.scroll, 1, m.extensionsPluginSyncPage().MaxScroll)
			case "up", "k":
				m.scroll = clampScroll(m.scroll, -1, m.extensionsPluginSyncPage().MaxScroll)
			case "pgdown":
				m.scroll = clampScroll(m.scroll, 8, m.extensionsPluginSyncPage().MaxScroll)
			case "pgup":
				m.scroll = clampScroll(m.scroll, -8, m.extensionsPluginSyncPage().MaxScroll)
			case "home":
				m.scroll = 0
			case "end":
				m.scroll = m.extensionsPluginSyncPage().MaxScroll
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
				m.scroll = clampScroll(m.scroll, 1, m.extensionsPluginSyncPage().MaxScroll)
			case "up", "k":
				m.scroll = clampScroll(m.scroll, -1, m.extensionsPluginSyncPage().MaxScroll)
			case "pgdown":
				m.scroll = clampScroll(m.scroll, 8, m.extensionsPluginSyncPage().MaxScroll)
			case "pgup":
				m.scroll = clampScroll(m.scroll, -8, m.extensionsPluginSyncPage().MaxScroll)
			case "home":
				m.scroll = 0
			case "end":
				m.scroll = m.extensionsPluginSyncPage().MaxScroll
			}
			return m, nil, true
		}
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.ext.pluginSyncSourceCursor = min(max(0, len(m.ext.pluginSyncSources)-1), m.ext.pluginSyncSourceCursor+1)
			m.ext.pluginSyncSourceVP.syncCursor(m.ext.pluginSyncSourceCursor, len(m.ext.pluginSyncSources), m.extensionsPluginSyncPage().MaxScroll)
		case "up", "k":
			m.ext.pluginSyncSourceCursor = max(0, m.ext.pluginSyncSourceCursor-1)
			m.ext.pluginSyncSourceVP.syncCursor(m.ext.pluginSyncSourceCursor, len(m.ext.pluginSyncSources), m.extensionsPluginSyncPage().MaxScroll)
		case "pgdown":
			m.ext.pluginSyncSourceCursor = min(max(0, len(m.ext.pluginSyncSources)-1), m.ext.pluginSyncSourceCursor+max(1, m.height/2))
			m.ext.pluginSyncSourceVP.syncCursor(m.ext.pluginSyncSourceCursor, len(m.ext.pluginSyncSources), m.extensionsPluginSyncPage().MaxScroll)
		case "pgup":
			m.ext.pluginSyncSourceCursor = max(0, m.ext.pluginSyncSourceCursor-max(1, m.height/2))
			m.ext.pluginSyncSourceVP.syncCursor(m.ext.pluginSyncSourceCursor, len(m.ext.pluginSyncSources), m.extensionsPluginSyncPage().MaxScroll)
		case "home":
			m.ext.pluginSyncSourceCursor = 0
			m.ext.pluginSyncSourceVP.syncCursor(m.ext.pluginSyncSourceCursor, len(m.ext.pluginSyncSources), m.extensionsPluginSyncPage().MaxScroll)
		case "end":
			m.ext.pluginSyncSourceCursor = max(0, len(m.ext.pluginSyncSources)-1)
			m.ext.pluginSyncSourceVP.syncCursor(m.ext.pluginSyncSourceCursor, len(m.ext.pluginSyncSources), m.extensionsPluginSyncPage().MaxScroll)
		case "enter":
			return m.extensionsActivate("ext:psync-plan")
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m harborModel) extensionsPluginsMouseClick(target string) (tea.Model, tea.Cmd, bool) {
	if idxStr, ok := strings.CutPrefix(target, "ext-pcat:"); ok {
		var idx int
		items := m.filteredPluginCatalog()
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(items) {
			curStart := m.extensionsPluginDiscoverPage().ListStart
			m.ext.pluginCatalogScroll = curStart
			m.ext.pluginCatalogFreeScroll = false
			m.ext.pluginCatalogCursor = idx
			m.ext.pluginCatalogSearching = false
			m.input.Blur()
		}
		return m, nil, true
	}
	if strings.HasPrefix(target, "ext:pcat-mktbar:") {
		mkts := append([]string{""}, m.pluginCatalogMarketplaces()...)
		if len(mkts) > 1 {
			idx := max(0, slices.Index(mkts, m.ext.pluginCatalogMarket))
			switch {
			case target == "ext:pcat-mktbar:prev":
				m.ext.pluginCatalogMarket = mkts[(idx+len(mkts)-1)%len(mkts)]
			case target == "ext:pcat-mktbar:next":
				m.ext.pluginCatalogMarket = mkts[(idx+1)%len(mkts)]
			case strings.HasPrefix(target, "ext:pcat-mktbar:seg:"):
				if segIdx, err := strconv.Atoi(strings.TrimPrefix(target, "ext:pcat-mktbar:seg:")); err == nil && segIdx >= 0 && segIdx < len(mkts) {
					m.ext.pluginCatalogMarket = mkts[segIdx]
				}
			}
			m.ext.pluginCatalogCursor = 0
			m.ext.pluginCatalogScroll = 0
			m.ext.pluginCatalogFreeScroll = false
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-mkt:"); ok {
		var idx int
		if items := m.currentMarketplaces(); len(items) > 0 {
			if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(items) {
				curStart := m.extensionsMarketplacesPage().ListStart
				m.pinList(curStart)
				m.ext.marketplacesVP.pinFromListStart(curStart)
				m.ext.marketplacesCursor = idx
			}
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-psync:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.pluginSyncSources) {
			if m.ext.pluginSyncSourceCursor == idx {
				return m.extensionsActivate("ext:psync-plan")
			}
			curStart := m.extensionsPluginSyncPage().ListStart
			m.pinList(curStart)
			m.ext.pluginSyncSourceVP.pinFromListStart(curStart)
			m.ext.pluginSyncSourceCursor = idx
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m harborModel) extensionsTogglePlugin(svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64, plugin *pluginEntry) (tea.Model, tea.Cmd, bool) {
	if plugin == nil {
		return m, nil, true
	}
	pl := *plugin
	if !pl.Toggleable {
		if pl.Client == claudeClient {
			m.ext.notice = "This Claude plugin is read-only."
			return m, nil, true
		}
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

func (m harborModel) extensionsPluginsActivate(id string, svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64) (tea.Model, tea.Cmd, bool) {
	switch id {
	case "ext:plugin-discover":
		m.screen = "extensions-plugin-discover"
		m.ext.pluginCatalogFilter = ""
		m.ext.pluginCatalogMarket = ""
		m.ext.pluginCatalogSearching = false
		m.ext.pluginCatalogCursor = 0
		m.ext.pluginCatalogScroll = 0
		m.ext.pluginCatalogFreeScroll = false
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
		m.ext.pluginCatalogFreeScroll = false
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
		if scope.EnvKind == extEnvClaude {
			// A plugin can bring hooks, commands and servers. Let the person
			// see the target and trust notice before a native install.
			m.ext.addKind = "plugin"
			m.ext.pendingPluginScopeKey = scopeKey
			m.input.SetValue(item.ID)
			m.input.CursorEnd()
			m.ext.notice, m.ext.noticeWarn = "", false
			m.screen = "extensions-add"
			return m, m.input.Focus(), true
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
		if scope.EnvKind != extEnvCodex && scope.EnvKind != extEnvClaude {
			m.ext.notice = "Select a Codex or Claude Profile to add a marketplace."
			m.ext.noticeWarn = true
			return m, nil, true
		}
		m.ext.addKind = "marketplace"
		m.ext.pendingMarketplaceScope = normalizeExtensionScope(scope)
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.scroll = 0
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
		m.scroll = 0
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
		m.scroll = 0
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
		m.scroll = 0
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
		m.ext.pluginSyncSourceVP = extPickerViewport{}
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
	return m, nil, false
}
