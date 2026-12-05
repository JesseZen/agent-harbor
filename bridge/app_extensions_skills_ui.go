package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// --- Skill Install Targets & Scope Helpers ---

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

	maxW := uiListLineWidth(p.Width)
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
	if canSwitch && m.extHovered(hitID) {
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

// --- Skills Filtering, Grouping, & Folding ---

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

func (m harborModel) extBuildSkillEntries() ([]extListEntry, int, int) {
	var entries []extListEntry
	vTop, flatIdx := 0, 0
	addHeader := func(title, meta string) {
		entries = append(entries, extListEntry{isHeader: true, title: title, meta: meta, top: vTop})
		vTop++
	}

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
			entries = append(entries, extListEntry{
				index:         flatIdx,
				first:         firstHasHeader && i == 0,
				top:           vTop,
				kind:          "skill",
				skill:         &skills[i],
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

	return entries, flatIdx, vTop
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
	m.ext.listScroll = clampScroll(m.ext.listScroll, 0, max(0, vTop-bodyH))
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

func (m harborModel) extSkillRowData(s *skillEntry) (title, badge, badgeRole, sub string) {
	if s == nil {
		return "", "", "muted", ""
	}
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
	return title, badge, badgeRole, sub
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

// --- Skill Previews ---

func (m harborModel) renderExtSkillFoldPreview(r *uiPage, entry extListEntry, wrapW int) {
	countLabel := fmt.Sprintf("%d skills", entry.foldCount)
	if entry.foldCount == 1 {
		countLabel = "1 skill"
	}
	r.line(columnHeaderLine(entry.foldTitle, paint(fg("muted"), " · ")+paint(fg("value"), countLabel), false))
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
	extPreviewKV(r, wrapW, "Group", groupLabel, "value")
	extPreviewKV(r, wrapW, "Skills", fmt.Sprintf("%d total", entry.foldCount), "value")
	extPreviewKV(r, wrapW, "Status", fmt.Sprintf("%d enabled · %d disabled", enabledCount, disabledCount), "value")
	if len(entry.foldSkills) > 0 {
		r.line("")
		extPreviewSection(r, "Included skills", strconv.Itoa(len(entry.foldSkills)))
		limit := min(len(entry.foldSkills), 8)
		for i := 0; i < limit; i++ {
			s := entry.foldSkills[i]
			label := "• " + cleanUI(s.Name)
			if !s.Enabled && entry.foldKind != "other-client" {
				label += " (disabled)"
			}
			extPreviewWrapped(r, wrapW, "value", label)
		}
		if len(entry.foldSkills) > limit {
			extPreviewWrapped(r, wrapW, "muted", fmt.Sprintf("… and %d more", len(entry.foldSkills)-limit))
		}
	}
	r.line("")
	extPreviewWrapped(r, wrapW, "brand", "Press ↵ to expand/collapse")
	if entry.foldKind == "other-client" {
		extPreviewWrapped(r, wrapW, "muted", "Expand to inspect and press s to share into ~/.agents/skills.")
	}
}

func (m harborModel) renderExtSkillPreview(r *uiPage, s *skillEntry, wrapW int, split bool) {
	if s == nil {
		return
	}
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
	status := ""
	if !split || s.BuiltInStatus != bundledSkillNotInstalled {
		status = paint(fg(statusRole), " · "+statusStr)
	}
	r.line(columnHeaderLine(s.Name, status, false))
	loc := s.Dir
	if loc == "" {
		loc = s.Path
	}
	if loc != "" {
		extPreviewKV(r, wrapW, "Location", loc, "value")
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
		extPreviewKV(r, wrapW, "Structure", structure, "value")
	}
	if vis := skillVisibilityLine(s.Visibility); vis != "" && vis != statusStr {
		extPreviewKV(r, wrapW, "Visibility", vis, "value")
	}
	if s.Source != "" {
		extPreviewKV(r, wrapW, "Source", s.Source, "value")
	}
	if s.Metadata != nil && s.Metadata.SourceURL != "" {
		extPreviewKV(r, wrapW, "Origin", s.Metadata.SourceURL, "value")
	}
	if s.Description != "" {
		r.line("")
		extPreviewWrapped(r, wrapW, "value", s.Description)
	}
	if s.ToggleHint != "" {
		r.line("")
		extPreviewWrapped(r, wrapW, "muted", s.ToggleHint)
	}
	r.line("")
	switch {
	case s.IsBuiltIn && s.BuiltInStatus != bundledSkillUpToDate:
		extPreviewWrapped(r, wrapW, "brand", "Press u to sync bundled skill + references.")
	case s.Shareable:
		extPreviewWrapped(r, wrapW, "brand", "Press s to share into ~/.agents/skills for Codex & AGY.")
	case s.Updatable:
		extPreviewWrapped(r, wrapW, "muted", "Press u to pull latest update from source.")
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

// --- Skills Discover Subscreen ---

func (m harborModel) extensionsDiscoverPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Discover Skills")
	p.search(m.ext.discoverQuery, "Search skills.sh", m.ext.discoverSearching, m.input)
	m.renderSkillInstallTargetLine(&p, "ext:discover-dest", m.ext.discoverTarget, "g")
	p.PinnedTop = len(p.Lines)

	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	if !m.ext.discoverSearching && len(m.ext.discoverResults) > 0 {
		footer.Hint = "↑↓/jk select"
	}
	footerBar := footer.shortcutBar()

	if m.ext.busyText != "" {
		extNarrowWrap(&p, "brand", "⏳ "+m.ext.busyText)
	} else if m.ext.notice != "" {
		role := "value"
		if m.ext.noticeWarn {
			role = "warn"
		}
		extNarrowWrap(&p, role, m.ext.notice)
	}

	if m.ext.discoverLoading {
		p.emptyState("Searching Skills catalog…")
		return p.dockFooter(footerBar, m.height, 0)
	}
	if m.ext.discoverErr != "" {
		extNarrowWrap(&p, "warn", m.ext.discoverErr)
		return p.dockFooter(footerBar, m.height, 0)
	}
	if len(m.ext.discoverResults) == 0 {
		if m.ext.discoverSubmitted {
			p.emptyState("No matching Skills.")
		} else {
			p.emptyState("Enter at least two characters to search.")
		}
		return p.dockFooter(footerBar, m.height, 0)
	}

	listH := max(1, m.height-len(footerBar.Lines)-len(p.Lines))
	cursor := max(0, min(m.ext.discoverCursor, len(m.ext.discoverResults)-1))
	items := make([]uiListItem, len(m.ext.discoverResults))
	for index, item := range m.ext.discoverResults {
		id := fmt.Sprintf("ext-discover:%d", index)
		meta := cleanUI(item.Source)
		if item.Installed {
			meta = "Installed · " + meta
		} else if item.Installs > 0 {
			meta += fmt.Sprintf(" · %d installs", item.Installs)
		}
		items[index] = uiListItem{
			ID:    id,
			Label: cleanUI(item.Name),
			Value: meta,
			Row:   m.extRowStyle(id, index == cursor && !m.ext.discoverSearching, item.Installed),
		}
	}

	winCursor := cursor
	if m.ext.discoverFreeScroll {
		winCursor = max(0, min(m.ext.discoverScroll, len(items)-1))
	}
	p.list(uiListSpec{
		Pointer: m.mousePosition,
		Items:   items,
		Height:  listH,
		Cursor:  winCursor,
		WindowStartFn: func(_, _ int) (int, bool) {
			return m.ext.discoverScroll, true
		},
	})
	listMaxScroll := p.MaxScroll
	out := p.dockFooter(footerBar, m.height, 0)
	out.MaxScroll = max(out.MaxScroll, listMaxScroll)
	return out
}

func (m *harborModel) ensureExtDiscoverCursorVisible() {
	if len(m.ext.discoverResults) == 0 {
		m.ext.discoverScroll = 0
		m.ext.discoverFreeScroll = false
		return
	}
	m.ext.discoverFreeScroll = false
	p := m.extensionsDiscoverPage()
	if p.MaxScroll == 0 {
		m.ext.discoverScroll = 0
		return
	}
	capacity := max(1, len(m.ext.discoverResults)-p.MaxScroll)
	cursor := max(0, min(m.ext.discoverCursor, len(m.ext.discoverResults)-1))
	scroll := clampScroll(m.ext.discoverScroll, 0, p.MaxScroll)
	if cursor < scroll {
		scroll = cursor
	} else if cursor >= scroll+capacity {
		scroll = cursor - capacity + 1
	}
	m.ext.discoverScroll = clampScroll(scroll, 0, p.MaxScroll)
}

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
	m.ext.discoverFreeScroll = false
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

// --- Skills Input & Actions ---

func (m harborModel) extensionsDiscoverKeyInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	k, _ := textInputKey(msg)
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
			m.input, cmd = m.input.Update(msg)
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
}

func (m harborModel) extensionsSkillsMouseClick(target string) (tea.Model, tea.Cmd, bool) {
	if idxStr, ok := strings.CutPrefix(target, "ext-discover:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.discoverResults) {
			curStart := m.extensionsDiscoverPage().ListStart
			m.ext.discoverScroll = curStart
			m.ext.discoverFreeScroll = false
			m.ext.discoverCursor = idx
			m.ext.discoverSearching = false
			m.input.Blur()
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m harborModel) extensionsToggleSkill(svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64, skill *skillEntry) (tea.Model, tea.Cmd, bool) {
	if skill == nil {
		return m, nil, true
	}
	s := *skill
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
}

func (m harborModel) extensionsSkillsActivate(id string, svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64) (tea.Model, tea.Cmd, bool) {
	switch id {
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

	case "ext:add-dest":
		if len(availableSkillInstallTargets(m.ext.scope)) > 1 {
			m.ext.addTarget = nextSkillInstallTarget(m.ext.scope, m.ext.addTarget)
		}
		return m, nil, true
	}
	return m, nil, false
}
