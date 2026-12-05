package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// --- MCP Filtering & List Building ---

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

func (m harborModel) extBuildMCPEntries() ([]extListEntry, int, int) {
	var entries []extListEntry
	vTop, flatIdx := 0, 0
	addHeader := func(title, meta string) {
		entries = append(entries, extListEntry{isHeader: true, title: title, meta: meta, top: vTop})
		vTop++
	}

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
	return entries, flatIdx, vTop
}

func (m *harborModel) resetExtMCPChecks() {
	m.ext.mcpProbes = nil
	m.ext.mcpVerified = nil
	m.ext.mcpVerifyTarget = nil
	if m.screen == "extensions-mcp-verify" {
		m.screen = "extensions"
	}
}

func (m harborModel) extMCPRowData(s *mcpServerItem) (title, badge, badgeRole, sub string) {
	if s == nil {
		return "", "", "muted", ""
	}
	title = cleanUI(s.Name)
	isPreset := mcpPresetForItem(*s) != mcpPresetCustom
	if s.Enabled && m.ext.mcpVerified[s.ID] {
		badge, badgeRole = "Verified by you", "ok"
	} else if probe, ok := m.ext.mcpProbes[s.ID]; ok {
		if probe.Connected {
			badge, badgeRole = fmt.Sprintf("● %dms", probe.DurationMs), "ok"
			if isPreset {
				badge = "Connected"
			}
		} else {
			badge, badgeRole = "Probe err", "warn"
		}
	} else if s.Warning != "" || (s.Transport == mcpTransportStdio && s.Command != "" && !s.CommandFound) {
		badge, badgeRole = "Warn", "warn"
	} else if !s.Enabled {
		badge, badgeRole = "Disabled", "muted"
	} else if s.ReadOnly {
		badge, badgeRole = "Plugin", "muted"
	} else if isPreset {
		badge, badgeRole = "Configured", "ok"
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
	return title, badge, badgeRole, sub
}

// --- MCP Preview ---

func (m harborModel) renderExtMCPPreview(r *uiPage, s *mcpServerItem, wrapW int) {
	if s == nil {
		return
	}
	r.columnHeader(s.Name, false)
	transport := "Stdio"
	if s.Transport == mcpTransportHTTP {
		transport = "Streamable HTTP"
	}
	statusRole := "muted"
	status := "Disabled"
	if s.Enabled {
		statusRole = "ok"
		status = "Enabled"
		if mcpPresetForItem(*s) != mcpPresetCustom {
			status = "Configured"
		}
	}
	if s.ReadOnly {
		status += " (plugin read-only)"
	}
	extPreviewKV(r, wrapW, "Transport", transport, "value")
	extPreviewKV(r, wrapW, "Status", status, statusRole)
	if s.Command != "" {
		cmdStr := s.Command
		if len(s.Args) > 0 {
			cmdStr += " " + strings.Join(s.Args, " ")
		}
		extPreviewKV(r, wrapW, "Command", cmdStr, "value")
	}
	if s.URL != "" {
		extPreviewKV(r, wrapW, "URL", s.URL, "value")
	}
	if s.Source != "" {
		extPreviewKV(r, wrapW, "Source", s.Source, "value")
	}
	if s.ConfigPath != "" {
		extPreviewKV(r, wrapW, "Config", s.ConfigPath, "value")
	}
	if s.Warning != "" {
		r.line("")
		extPreviewWrapped(r, wrapW, "warn", "⚠ "+s.Warning)
	} else if s.Transport == mcpTransportStdio && s.Command != "" && !s.CommandFound {
		r.line("")
		extPreviewWrapped(r, wrapW, "warn", "⚠ Command not found on PATH: "+s.Command)
	}
	if len(s.EnvKeys) > 0 {
		r.line("")
		extPreviewSection(r, "Environment (redacted)", strconv.Itoa(len(s.EnvKeys)))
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
				extPreviewWrapped(r, wrapW, "muted", fmt.Sprintf("%s = %s (%s)", ek.Key, mask, state))
			} else {
				state := "unset"
				if ek.IsSet {
					state = "set"
				}
				extPreviewWrapped(r, wrapW, "muted", fmt.Sprintf("%s (env_vars: %s)", ek.Key, state))
			}
		}
	}
	if mcpPresetForItem(*s) != mcpPresetCustom {
		text := "Run the check in Codex"
		if m.ext.mcpVerified[s.ID] {
			text = "Verified by you"
		}
		extPreviewKV(r, wrapW, "Function check", text, "value")
	}
	probe := s.LastProbe
	if pRes, ok := m.ext.mcpProbes[s.ID]; ok {
		cp := pRes
		probe = &cp
	}
	if probe != nil {
		r.line("")
		extPreviewSection(r, "Last Probe", "")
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
			extPreviewWrapped(r, wrapW, "ok", toolSummary)
		} else {
			errText := probe.Error
			if errText == "" {
				errText = "Handshake failed"
			}
			extPreviewWrapped(r, wrapW, "warn", fmt.Sprintf("✗ Failed (%dms): %s", probe.DurationMs, errText))
		}
	} else {
		r.line("")
		extPreviewWrapped(r, wrapW, "muted", "Press t to run live initialize + tools/list probe, or y to copy to another Env.")
	}
}

// --- MCP Subscreens ---

func (m harborModel) extensionsMCPAddPage() uiPage {
	p := newUIPage(m.width, max(m.height, 64))
	p.title("Extensions / Add MCP Server")
	p.PinnedTop = 1
	extNarrowWrap(&p, "muted", "Environment: "+m.extScopeEnvLabel(m.ext.scope, false))
	extNarrowWrap(&p, "muted", "Enter a Stdio command (e.g. npx -y @org/mcp) or Streamable HTTP URL (https://…).")
	p.line("")

	lineW := uiListLineWidth(p.Width)
	renderInline := func(id, label, placeholder string) {
		y := len(p.Lines)
		scratch := newUIPage(lineW+2, 1)
		scratch.inlineInputRow(id, label, m.input, placeholder, m.extHovered(id))
		if len(scratch.Lines) > 0 {
			p.line(scratch.Lines[0])
		}
		for _, h := range scratch.Hits {
			p.hit(h.ID, h.X, y+h.Y, h.W, h.H)
		}
	}

	if m.ext.mcpAddCursor == 0 {
		renderInline("ext:mcpa:0", "Name", "github")
		val := m.ext.mcpAddTarget
		if val == "" {
			val = "npx -y @modelcontextprotocol/server-github"
		}
		p.controlRow(uiControlRow{ID: "ext:mcpa:1", Label: "Command / URL", Value: val, Hovered: m.extHovered("ext:mcpa:1"), ActivePane: true})
	} else {
		val := m.ext.mcpAddName
		if val == "" {
			val = "github"
		}
		p.controlRow(uiControlRow{ID: "ext:mcpa:0", Label: "Name", Value: val, Hovered: m.extHovered("ext:mcpa:0"), ActivePane: true})
		renderInline("ext:mcpa:1", "Command / URL", "npx -y @modelcontextprotocol/server-github")
	}
	if m.ext.notice != "" {
		p.line("")
		extNarrowWrap(&p, "warn", m.ext.notice)
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	footer.Hint = "Tab/↑↓ switch field · ↵ save"
	return p.withViewportFooter(footer, m.height, m.scroll)
}

func (m harborModel) extensionsMCPCopyPage() uiPage {
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")

	srcName := "unknown"
	if m.ext.mcpCopySource != nil {
		srcName = m.ext.mcpCopySource.Name
	}
	if m.ext.mcpCopyLoading {
		p := newUIPage(m.width, m.height)
		p.title("Extensions / Copy MCP Server")
		p.PinnedTop = 1
		p.emptyState("Preparing MCP copy preview…")
		return p.withViewportFooter(footer, m.height, 0)
	}
	if plan := m.ext.mcpCopyPlan; plan != nil {
		p := newUIPage(m.width, max(m.height, 256))
		p.title("Extensions / Copy MCP Server")
		p.PinnedTop = 1
		if m.ext.mcpCopyErr != "" {
			extNarrowWrap(&p, "warn", m.ext.mcpCopyErr)
			p.line("")
		}
		targetLabel := plan.TargetClient
		if m.ext.mcpCopyTargetScope != nil {
			targetLabel = m.extScopeEnvLabel(*m.ext.mcpCopyTargetScope, false)
		}
		extNarrowWrap(&p, "text", fmt.Sprintf("Copy %s: %s → %s", cleanUI(plan.ServerName), cleanUI(plan.SourceClient), cleanUI(targetLabel)))
		p.line("")
		if plan.StrippedSecrets || len(plan.RedactedKeys) > 0 {
			extNarrowWrap(&p, "warn", "⚠ Inline secrets stripped — configure credentials separately in target env. OAuth login state is never copied.")
			if len(plan.RedactedKeys) > 0 {
				extNarrowWrap(&p, "muted", "Stripped keys: "+strings.Join(plan.RedactedKeys, ", "))
			}
			p.line("")
		} else {
			extNarrowWrap(&p, "muted", "Declarative transport copy only; OAuth login state is never copied.")
			p.line("")
		}
		for _, w := range plan.Warnings {
			extNarrowWrap(&p, "warn", "⚠ "+w)
		}
		if plan.Preview != "" {
			extNarrowBand(&p, "Target configuration preview", "")
			for _, rawLine := range strings.Split(strings.ReplaceAll(plan.Preview, "\r\n", "\n"), "\n") {
				extNarrowWrap(&p, "value", rawLine)
			}
		}
		return p.withViewportFooter(footer, m.height, m.scroll)
	}

	p := newUIPage(m.width, m.height)
	p.title("Extensions / Copy MCP Server")
	if m.ext.mcpCopyErr != "" {
		extNarrowWrap(&p, "warn", m.ext.mcpCopyErr)
	}
	extNarrowWrap(&p, "muted", fmt.Sprintf("Choose destination environment for MCP server %q:", cleanUI(srcName)))
	p.PinnedTop = len(p.Lines)

	footer.Hint = "↑↓/jk choose target · ↵ preview"
	footerBar := footer.shortcutBar()

	listH := max(1, m.height-len(footerBar.Lines)-len(p.Lines))
	items := make([]uiListItem, len(m.ext.mcpCopyTargets))
	for i, sc := range m.ext.mcpCopyTargets {
		id := fmt.Sprintf("ext-mcpcopy:%d", i)
		items[i] = uiListItem{
			ID:    id,
			Label: cleanUI(m.extScopeEnvLabel(sc, false)),
			Row:   m.extRowStyle(id, i == m.ext.mcpCopyTargetCursor, false),
		}
	}
	return m.renderExtPickerList(&p, footerBar, m.height, items, m.ext.mcpCopyTargetCursor, m.ext.mcpCopyTargetVP, listH, "No other Codex or Antigravity environment available.")
}

// --- MCP Input & Actions ---

func (m harborModel) extensionsMCPKeyInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	k, _ := textInputKey(msg)

	switch m.screen {
	case "extensions-mcp-presets", "extensions-mcp-preset-confirm":
		return m.extensionsMCPPresetKeyInput(k)
	case "extensions-mcp-verify":
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "enter":
			return m.extensionsActivate("ext:mcp-verified")
		case "down", "j":
			m.scroll = clampScroll(m.scroll, 1, m.extensionsMCPVerifyPage().MaxScroll)
		case "up", "k":
			m.scroll = clampScroll(m.scroll, -1, m.extensionsMCPVerifyPage().MaxScroll)
		}
		return m, nil, true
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
			m.input, cmd = m.input.Update(msg)
			commit()
			return m, cmd, true
		}

	case "extensions-mcp-copy":
		if m.ext.mcpCopyPlan != nil {
			switch k {
			case "esc", "q":
				return m.extensionsActivate("ext:back")
			case "y", "enter":
				return m.extensionsActivate("ext:mcp-copy-exec")
			case "down", "j":
				m.scroll = clampScroll(m.scroll, 1, m.extensionsMCPCopyPage().MaxScroll)
			case "up", "k":
				m.scroll = clampScroll(m.scroll, -1, m.extensionsMCPCopyPage().MaxScroll)
			case "pgdown":
				m.scroll = clampScroll(m.scroll, 8, m.extensionsMCPCopyPage().MaxScroll)
			case "pgup":
				m.scroll = clampScroll(m.scroll, -8, m.extensionsMCPCopyPage().MaxScroll)
			case "home":
				m.scroll = 0
			case "end":
				m.scroll = m.extensionsMCPCopyPage().MaxScroll
			}
			return m, nil, true
		}
		switch k {
		case "esc", "q":
			return m.extensionsActivate("ext:back")
		case "down", "j":
			m.ext.mcpCopyTargetCursor = min(max(0, len(m.ext.mcpCopyTargets)-1), m.ext.mcpCopyTargetCursor+1)
			m.ext.mcpCopyTargetVP.syncCursor(m.ext.mcpCopyTargetCursor, len(m.ext.mcpCopyTargets), m.extensionsMCPCopyPage().MaxScroll)
		case "up", "k":
			m.ext.mcpCopyTargetCursor = max(0, m.ext.mcpCopyTargetCursor-1)
			m.ext.mcpCopyTargetVP.syncCursor(m.ext.mcpCopyTargetCursor, len(m.ext.mcpCopyTargets), m.extensionsMCPCopyPage().MaxScroll)
		case "pgdown":
			m.ext.mcpCopyTargetCursor = min(max(0, len(m.ext.mcpCopyTargets)-1), m.ext.mcpCopyTargetCursor+max(1, m.height/2))
			m.ext.mcpCopyTargetVP.syncCursor(m.ext.mcpCopyTargetCursor, len(m.ext.mcpCopyTargets), m.extensionsMCPCopyPage().MaxScroll)
		case "pgup":
			m.ext.mcpCopyTargetCursor = max(0, m.ext.mcpCopyTargetCursor-max(1, m.height/2))
			m.ext.mcpCopyTargetVP.syncCursor(m.ext.mcpCopyTargetCursor, len(m.ext.mcpCopyTargets), m.extensionsMCPCopyPage().MaxScroll)
		case "home":
			m.ext.mcpCopyTargetCursor = 0
			m.ext.mcpCopyTargetVP.syncCursor(m.ext.mcpCopyTargetCursor, len(m.ext.mcpCopyTargets), m.extensionsMCPCopyPage().MaxScroll)
		case "end":
			m.ext.mcpCopyTargetCursor = max(0, len(m.ext.mcpCopyTargets)-1)
			m.ext.mcpCopyTargetVP.syncCursor(m.ext.mcpCopyTargetCursor, len(m.ext.mcpCopyTargets), m.extensionsMCPCopyPage().MaxScroll)
		case "enter":
			return m.extensionsActivate("ext:mcp-copy-plan")
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m harborModel) extensionsMCPMouseClick(target string) (tea.Model, tea.Cmd, bool) {
	if next, cmd, ok := m.extensionsMCPPresetMouseClick(target); ok {
		return next, cmd, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext-mcpcopy:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.mcpCopyTargets) {
			if m.ext.mcpCopyTargetCursor == idx {
				return m.extensionsActivate("ext:mcp-copy-plan")
			}
			curStart := m.extensionsMCPCopyPage().ListStart
			m.pinList(curStart)
			m.ext.mcpCopyTargetVP.pinFromListStart(curStart)
			m.ext.mcpCopyTargetCursor = idx
		}
		return m, nil, true
	}
	if idxStr, ok := strings.CutPrefix(target, "ext:mcpa:"); ok {
		if idx, err := strconv.Atoi(idxStr); err == nil && (idx == 0 || idx == 1) {
			if m.ext.mcpAddCursor == 0 {
				m.ext.mcpAddName = m.input.Value()
			} else {
				m.ext.mcpAddTarget = m.input.Value()
			}
			m.ext.mcpAddCursor = idx
			if idx == 0 {
				m.input.SetValue(m.ext.mcpAddName)
			} else {
				m.input.SetValue(m.ext.mcpAddTarget)
			}
			m.input.CursorEnd()
			return m, m.input.Focus(), true
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m harborModel) extensionsToggleMCP(svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64, server *mcpServerItem) (tea.Model, tea.Cmd, bool) {
	if server == nil {
		return m, nil, true
	}
	s := *server
	if s.ReadOnly {
		m.ext.notice = "Plugin MCP servers are read-only; toggle the parent plugin in 4 Plugins."
		m.ext.noticeWarn = false
		return m, nil, true
	}
	nextEnabled := !s.Enabled
	m.ext.busyText = fmt.Sprintf("Updating MCP %s…", s.Name)
	return m, func() tea.Msg {
		err := svc.ToggleMCPV2(context.Background(), scope, s, nextEnabled)
		return appExtMCPActionDone{generation: gen, scopeKey: scopeKey, action: "toggle", target: s.Name, serverID: s.ID, err: err}
	}, true
}

func (m harborModel) extensionsProbeMCP(svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64, server *mcpServerItem) (tea.Model, tea.Cmd, bool) {
	if server == nil {
		return m, nil, true
	}
	s := *server
	m.ext.busyText = fmt.Sprintf("Probing MCP %s…", s.Name)
	return m, func() tea.Msg {
		res, err := svc.ProbeMCPV2(context.Background(), scope, s)
		return appExtMCPProbeDone{generation: gen, scopeKey: scopeKey, serverID: s.ID, result: res, err: err}
	}, true
}

func (m harborModel) extensionsMCPActivate(id string, svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64) (tea.Model, tea.Cmd, bool) {
	if next, cmd, ok := m.extensionsMCPPresetActivate(id, svc, scope, scopeKey, gen); ok {
		return next, cmd, true
	}
	switch id {
	case "ext:mcp-add-save":
		if svc == nil {
			return m, nil, true
		}
		req, err := parseMCPAddInput(m.ext.mcpAddName, m.ext.mcpAddTarget)
		if err != nil {
			m.ext.notice = err.Error()
			return m, nil, true
		}
		m.ext.busyText = fmt.Sprintf("Adding MCP server %s…", req.Name)
		return m, func() tea.Msg {
			err := svc.AddMCPV2(context.Background(), scope, req)
			return appExtMCPActionDone{generation: gen, scopeKey: scopeKey, action: "add", target: req.Name, err: err}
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
		m.ext.mcpCopyTargetVP = extPickerViewport{}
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
	}
	return m, nil, false
}
