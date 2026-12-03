package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// --- Hooks Filtering & List Building ---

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

func (m harborModel) extBuildHookEntries() ([]extListEntry, int, int) {
	var entries []extListEntry
	vTop, flatIdx := 0, 0
	addHeader := func(title, meta string) {
		entries = append(entries, extListEntry{isHeader: true, title: title, meta: meta, top: vTop})
		vTop++
	}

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
	return entries, flatIdx, vTop
}

func (m harborModel) extHookRowData(e extListEntry) (title, badge, badgeRole, sub string) {
	switch e.kind {
	case "bridge":
		b := e.bridge
		if b == nil {
			return "", "", "muted", ""
		}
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
		if h == nil {
			return "", "", "muted", ""
		}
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
		if w == nil {
			return "", "", "muted", ""
		}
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
	}
	return title, badge, badgeRole, sub
}

// --- Hooks Previews ---

func (m harborModel) renderExtBridgePreview(r *uiPage, b *hookBridgeItem, wrapW int) {
	if b == nil {
		return
	}
	statusRole := "ok"
	if b.Status != "ready" {
		statusRole = "warn"
	}
	r.columnHeader(b.Name, false)
	extPreviewKV(r, wrapW, "Status", b.Status, statusRole)
	if b.ConfigPath != "" {
		extPreviewKV(r, wrapW, "Config", b.ConfigPath, "value")
	}
	r.line("")
	extPreviewWrapped(r, wrapW, statusRole, b.Summary)
	if len(b.Details) > 0 {
		r.line("")
		for _, d := range b.Details {
			extPreviewWrapped(r, wrapW, "muted", "• "+d)
		}
	}
	r.line("")
	if b.ID == hookBridgeIDHerdrNotifications {
		extPreviewWrapped(r, wrapW, "brand", "Press Space to cycle toast delivery, or Enter to configure delivery, delay & sound.")
	} else if b.Fixable {
		lbl := b.FixLabel
		if lbl == "" {
			lbl = "repair bridge"
		}
		extPreviewWrapped(r, wrapW, "brand", "Press f to "+cleanUI(lbl)+".")
	}
}

func (m harborModel) renderExtClientHookPreview(r *uiPage, h *clientHookItem, wrapW int) {
	if h == nil {
		return
	}
	r.columnHeader(h.Name, false)
	state := "Active"
	stateRole := "ok"
	if !h.Enabled {
		state = "Disabled"
		stateRole = "muted"
	}
	if h.ReadOnly {
		state += " (plugin read-only)"
	}
	extPreviewKV(r, wrapW, "Status", state, stateRole)
	extPreviewKV(r, wrapW, "Event", h.Event, "value")
	if h.Matcher != "" {
		extPreviewKV(r, wrapW, "Matcher", h.Matcher, "value")
	}
	extPreviewKV(r, wrapW, "Source", h.Source, "value")
	if h.ConfigPath != "" {
		extPreviewKV(r, wrapW, "Config", h.ConfigPath, "value")
	}
	if h.Command != "" {
		extPreviewKV(r, wrapW, "Command", h.Command, "value")
	}
	if h.Warning != "" {
		r.line("")
		extPreviewWrapped(r, wrapW, "warn", "⚠ "+h.Warning)
	}
	if dry, ok := m.ext.hookDryRuns[h.ID]; ok {
		r.line("")
		extPreviewSection(r, "Dry-Run Result", "")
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
			extPreviewWrapped(r, wrapW, "value", "Contract: "+dry.ContractNote)
		}
		if dry.Error != "" {
			extPreviewWrapped(r, wrapW, "warn", "Error: "+dry.Error)
		}
		if strings.TrimSpace(dry.Stdout) != "" {
			extPreviewWrapped(r, wrapW, "muted", "stdout: "+strings.TrimSpace(dry.Stdout))
		}
		if strings.TrimSpace(dry.Stderr) != "" {
			extPreviewWrapped(r, wrapW, "warn", "stderr: "+strings.TrimSpace(dry.Stderr))
		}
	} else {
		r.line("")
		extPreviewWrapped(r, wrapW, "muted", "Press t to dry-run with synthetic JSON stdin, or E to edit in $EDITOR.")
	}
}

func (m harborModel) renderExtWorkspaceHookPreview(r *uiPage, w *workspaceHookEntry, wrapW int) {
	if w == nil {
		return
	}
	title := w.Name
	if title == "" {
		title = w.ID
	}
	r.columnHeader(title, false)
	stateRole := "muted"
	stateLabel := "Disabled"
	if w.Enabled {
		stateRole = "ok"
		stateLabel = "Enabled"
	}
	extPreviewKV(r, wrapW, "Status", stateLabel, stateRole)
	extPreviewKV(r, wrapW, "Events", strings.Join(w.Events, ", "), "value")
	extPreviewKV(r, wrapW, "Min dur", fmt.Sprintf("%ds", w.MinDurationSeconds), "value")
	extPreviewKV(r, wrapW, "Unfocused", map[bool]string{true: "Only unfocused pane", false: "Always"}[w.OnlyUnfocused], "value")
	extPreviewKV(r, wrapW, "Command", w.Command, "value")
	if res, ok := m.ext.wsHookTests[w.ID]; ok {
		r.line("")
		extPreviewSection(r, "Test Trigger Output", "")
		resRole := "ok"
		prefix := "●"
		if res.ExitCode != 0 || res.TimedOut || res.Error != "" {
			resRole = "warn"
			prefix = "✗"
		}
		r.line(paint(fg(resRole), fmt.Sprintf("%s Exit %d (%dms)", prefix, res.ExitCode, res.DurationMs)))
		if res.Error != "" {
			extPreviewWrapped(r, wrapW, "warn", "Error: "+res.Error)
		}
		if strings.TrimSpace(res.Stdout) != "" {
			extPreviewWrapped(r, wrapW, "muted", "stdout: "+strings.TrimSpace(res.Stdout))
		}
		if strings.TrimSpace(res.Stderr) != "" {
			extPreviewWrapped(r, wrapW, "warn", "stderr: "+strings.TrimSpace(res.Stderr))
		}
	} else {
		r.line("")
		extPreviewWrapped(r, wrapW, "muted", "Press t to fire a sanitized dry-run test event.")
	}
}

// --- Herdr Notifications Subscreen ---

func (m *harborModel) openHerdrNotifEditor(b hookBridgeItem) {
	del, delay, snd := parseHerdrNotifBridge(b)
	m.ext.notifDelivery = del
	m.ext.notifDelay = delay
	m.ext.notifSound = snd
	m.ext.notifCursor = 0
	m.ext.notice = ""
	m.ext.noticeWarn = false
	m.scroll = 0
	m.screen = "extensions-herdr-notif"
}

func (m harborModel) extensionsHerdrNotifPage() uiPage {
	p := newUIPage(m.width, max(m.height, 64))
	p.title("Extensions / Herdr Workspace Notifications")
	p.PinnedTop = 1
	extNarrowWrap(&p, "muted", "Updates shortcuts.json and hot-reloads Herdr [ui.toast] and [ui.sound] config.")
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
		Cursor: m.ext.notifCursor == 0, Hovered: m.extHoveredPrefix("ext:notif:0"),
		ActivePane: true, Stepper: true,
	})
	p.controlRow(uiControlRow{
		ID: "ext:notif:1", Label: "Toast delay", Value: fmt.Sprintf("%ds", m.ext.notifDelay),
		Segments: delays, SegmentIdx: delayIdx,
		Cursor: m.ext.notifCursor == 1, Hovered: m.extHoveredPrefix("ext:notif:1"),
		ActivePane: true, Stepper: true,
	})
	p.controlRow(uiControlRow{
		ID: "ext:notif:2", Label: "Sound", Value: soundSegs[soundIdx],
		Segments: soundSegs, SegmentIdx: soundIdx,
		Cursor: m.ext.notifCursor == 2, Hovered: m.extHoveredPrefix("ext:notif:2"),
		ActivePane: true, Stepper: true,
	})
	if m.ext.notice != "" {
		p.line("")
		extNarrowWrap(&p, "warn", m.ext.notice)
	}
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	footer.Hint = "↑↓/jk field · Space/←→ change · ↵ save"
	return p.withViewportFooter(footer, m.height, m.scroll)
}

// --- Hook Templates Subscreen ---

func (m harborModel) extensionsHookTemplatePage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Extensions / Add Hook from Template")
	if m.ext.scope.ProjectDir != "" {
		projLabel := "Project (" + m.extScopeProjectLabel(m.ext.scope.ProjectDir, true) + ")"
		selIdx := 0
		if m.ext.hookTemplateToProject {
			selIdx = 1
		}
		p.inlineChoiceBar(uiInlineChoiceBar{
			ID:          "ext:hook-tpl-destbar",
			Label:       "Target",
			Choices:     []string{"Global config", projLabel},
			SelectedIdx: selIdx,
		})
	} else {
		p.line(paint(fg("muted"), "Target: ") + paint(fg("text"), "Global config") +
			paint(fg("muted"), fmt.Sprintf(" · %d audited local templates", len(m.ext.hookTemplates))))
	}
	p.PinnedTop = len(p.Lines)

	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	footer.Hint = "↑↓/jk choose · ↵ install"
	footerBar := footer.shortcutBar()

	lineW := uiListLineWidth(p.Width)
	var detailLines []string
	if len(m.ext.hookTemplates) > 0 {
		sel := m.ext.hookTemplates[min(max(0, m.ext.hookTemplateCursor), len(m.ext.hookTemplates)-1)]
		div := "─"
		if asciiUI() {
			div = "-"
		}
		detailLines = append(detailLines, paint(fg("border"), strings.Repeat(div, lineW)))
		for _, r := range strings.Split(ansi.Wrap(cleanUI(sel.Description), lineW, ""), "\n") {
			detailLines = append(detailLines, paint(fg("value"), r))
		}
		ellipsis := "…"
		if asciiUI() {
			ellipsis = "."
		}
		detailLines = append(detailLines, paint(fg("muted"), ansi.Truncate("Cmd: "+cleanUI(sel.Command), lineW, ellipsis)))
	}
	if m.ext.notice != "" {
		for _, r := range strings.Split(ansi.Wrap(cleanUI(m.ext.notice), lineW, ""), "\n") {
			detailLines = append(detailLines, paint(fg("warn"), r))
		}
	}

	bodyBudget := max(1, m.height-len(footerBar.Lines)-len(p.Lines))
	maxDetail := max(0, bodyBudget-2)
	if len(detailLines) > maxDetail {
		detailLines = detailLines[:maxDetail]
	}
	listH := max(1, bodyBudget-len(detailLines))

	items := make([]uiListItem, len(m.ext.hookTemplates))
	for i, tpl := range m.ext.hookTemplates {
		id := fmt.Sprintf("ext-tpl:%d", i)
		meta := tpl.Event
		if tpl.Matcher != "" {
			meta += " (" + tpl.Matcher + ")"
		}
		items[i] = uiListItem{
			ID:    id,
			Label: cleanUI(tpl.Name),
			Value: cleanUI(meta),
			Row:   m.extRowStyle(id, i == m.ext.hookTemplateCursor, false),
		}
	}
	p.list(m.extPickerListSpec(items, m.ext.hookTemplateCursor, m.ext.hookTemplateVP, listH, "No hook templates available."))
	listMaxScroll := p.MaxScroll
	listStart := p.ListStart
	for _, dl := range detailLines {
		p.line(dl)
	}
	out := p.dockFooter(footerBar, m.height, 0)
	out.MaxScroll = max(out.MaxScroll, listMaxScroll)
	out.ListStart = listStart
	return out
}

// --- Workspace Event Hook Add Subscreen (D4 Option B: uiMultiSelect) ---

func newWorkspaceHookEventsMultiSelect() uiMultiSelect {
	return newUIMultiSelect().
		WithOptions([]uiMultiSelectOption{
			{ID: "ext:wsh:ev:idle", Label: "idle", Hint: "Agent turn finished and waiting for input", Value: workspaceHookEventIdle},
			{ID: "ext:wsh:ev:blocked", Label: "blocked", Hint: "Agent waiting on approval or user prompt", Value: workspaceHookEventBlocked},
			{ID: "ext:wsh:ev:exited", Label: "exited", Hint: "Agent process exited", Value: workspaceHookEventExited},
		}).
		WithChecked([]string{workspaceHookEventIdle, workspaceHookEventBlocked, workspaceHookEventExited}).
		WithSize(0, 3)
}

func (m harborModel) wsHookEventsMultiSelect() uiMultiSelect {
	if len(m.ext.wsHookEventsMS.options) == 0 {
		return newWorkspaceHookEventsMultiSelect()
	}
	return m.ext.wsHookEventsMS
}

func (m *harborModel) ensureWSHookEventsMS() {
	if len(m.ext.wsHookEventsMS.options) == 0 {
		m.ext.wsHookEventsMS = newWorkspaceHookEventsMultiSelect()
	}
}

const workspaceHookEventsRequired = "Select at least one workspace event"

func (m harborModel) extensionsWorkspaceHookAddPage() uiPage {
	p := newUIPage(m.width, max(m.height, 256))
	p.title("Extensions / Add Workspace Event Hook")
	p.PinnedTop = 1
	p.FieldColumn = 18
	extNarrowWrap(&p, "muted", "All clients · sanitized event payload")
	noticeRow := -1
	if m.ext.notice != "" && m.ext.notice != workspaceHookEventsRequired {
		noticeRow = len(p.Lines)
		extNarrowWrap(&p, "warn", m.ext.notice)
	}

	lineW := uiListLineWidth(p.Width)
	focusRow := p.PinnedTop

	renderTextField := func(idx int, label, val, placeholder string) {
		y := len(p.Lines)
		if m.ext.wsHookCursor == idx {
			focusRow = y
			id := fmt.Sprintf("ext:wsh:%d", idx)
			scratch := newUIPage(lineW+2, 1)
			scratch.inlineInputRow(id, label, m.input, placeholder, m.extHovered(id))
			if len(scratch.Lines) > 0 {
				p.line(scratch.Lines[0])
			}
			for _, h := range scratch.Hits {
				p.hit(h.ID, h.X, y+h.Y, h.W, h.H)
			}
			return
		}
		disp := val
		if disp == "" {
			disp = placeholder
		}
		id := fmt.Sprintf("ext:wsh:%d", idx)
		p.controlRow(uiControlRow{
			ID: id, Label: label, Value: disp,
			Cursor: false, Hovered: m.extHovered(id), ActivePane: true,
		})
	}
	renderTextField(0, "Name", m.ext.wsHookName, "Webhook on finish")
	renderTextField(1, "Command", m.ext.wsHookCommand, "~/.config/harbor/notify.sh")

	ms := m.wsHookEventsMultiSelect().WithSize(lineW, 3)
	extNarrowBand(&p, "Events", ms.CountSummary("0 selected"))
	if m.ext.notice == workspaceHookEventsRequired {
		noticeRow = len(p.Lines)
		extNarrowWrap(&p, "warn", m.ext.notice)
	}
	eventsStartY := len(p.Lines)
	p.multiSelect(ms, m.ext.wsHookCursor == 2, m.extHoverTarget())
	if m.ext.wsHookCursor == 2 {
		focusRow = eventsStartY + ms.Cursor()
	}

	durSteps := []int{0, 5, 15, 30, 60}
	durSegs := []string{"0s", "5s", "15s", "30s", "60s"}
	durIdx := 2
	for i, d := range durSteps {
		if d == m.ext.wsHookMinDur {
			durIdx = i
		}
	}
	if m.ext.wsHookCursor == 3 {
		focusRow = len(p.Lines)
	}
	p.controlRow(uiControlRow{
		ID: "ext:wsh:3", Label: "Min duration", Value: fmt.Sprintf("%ds", m.ext.wsHookMinDur),
		Segments: durSegs, SegmentIdx: durIdx,
		Cursor: m.ext.wsHookCursor == 3, Hovered: m.extHoveredPrefix("ext:wsh:3"),
		ActivePane: true, Stepper: true,
	})
	unfIdx := 0
	if m.ext.wsHookOnlyUnfocused {
		unfIdx = 1
	}
	if m.ext.wsHookCursor == 4 {
		focusRow = len(p.Lines)
	}
	p.controlRow(uiControlRow{
		ID: "ext:wsh:4", Label: "Only unfocused", Value: map[bool]string{true: "Yes", false: "No"}[m.ext.wsHookOnlyUnfocused],
		Segments: []string{"No", "Yes"}, SegmentIdx: unfIdx,
		Cursor: m.ext.wsHookCursor == 4, Hovered: m.extHoveredPrefix("ext:wsh:4"),
		ActivePane: true, Stepper: true,
	})

	footer := newUIPage(m.width, m.height)
	footer.shortcuts(m.extensionsActions(), "")
	footer.Hint = "Tab/↑↓ field · Space toggle"
	footerBar := footer.shortcutBar()

	available := max(1, m.height-len(footerBar.Lines))
	bodyAvail := max(1, available-p.PinnedTop)
	totalBody := max(0, len(p.Lines)-p.PinnedTop)
	maxScroll := max(0, totalBody-bodyAvail)
	scroll := clampScroll(m.scroll, 0, maxScroll)
	focusBody := max(0, focusRow-p.PinnedTop)
	if focusBody < scroll {
		scroll = focusBody
	} else if focusBody >= scroll+bodyAvail {
		scroll = focusBody - bodyAvail + 1
	}
	if noticeRow >= 0 {
		noticeBody := max(0, noticeRow-p.PinnedTop)
		if noticeBody < scroll && focusBody < noticeBody+bodyAvail {
			scroll = noticeBody
		}
	}
	scroll = clampScroll(scroll, 0, maxScroll)
	return p.withViewportFooter(footer, m.height, scroll)
}

// --- Hooks Input & Actions ---

func (m *harborModel) toggleWorkspaceHookEvent(value string) {
	m.ext.wsHookEventsMS, _ = m.ext.wsHookEventsMS.ToggleValue(value)
	if m.ext.notice == workspaceHookEventsRequired {
		m.ext.notice = ""
		m.ext.noticeWarn = false
	}
}

func (m *harborModel) commitWSHookTextInput() {
	switch m.ext.wsHookCursor {
	case 0:
		m.ext.wsHookName = m.input.Value()
	case 1:
		m.ext.wsHookCommand = m.input.Value()
	}
}

func (m *harborModel) focusWSHookField(nextIdx int) tea.Cmd {
	m.commitWSHookTextInput()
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
	default:
		m.input.Blur()
		return nil
	}
}

func (m harborModel) extensionsHooksKeyInput(key tea.KeyMsg) (tea.Model, tea.Cmd, bool) {
	k := key.String()

	switch m.screen {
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
			m.ext.hookTemplateVP.syncCursor(m.ext.hookTemplateCursor, len(m.ext.hookTemplates), m.extensionsHookTemplatePage().MaxScroll)
		case "up", "k":
			m.ext.hookTemplateCursor = max(0, m.ext.hookTemplateCursor-1)
			m.ext.hookTemplateVP.syncCursor(m.ext.hookTemplateCursor, len(m.ext.hookTemplates), m.extensionsHookTemplatePage().MaxScroll)
		case "pgdown":
			m.ext.hookTemplateCursor = min(max(0, len(m.ext.hookTemplates)-1), m.ext.hookTemplateCursor+max(1, m.height/2))
			m.ext.hookTemplateVP.syncCursor(m.ext.hookTemplateCursor, len(m.ext.hookTemplates), m.extensionsHookTemplatePage().MaxScroll)
		case "pgup":
			m.ext.hookTemplateCursor = max(0, m.ext.hookTemplateCursor-max(1, m.height/2))
			m.ext.hookTemplateVP.syncCursor(m.ext.hookTemplateCursor, len(m.ext.hookTemplates), m.extensionsHookTemplatePage().MaxScroll)
		case "home":
			m.ext.hookTemplateCursor = 0
			m.ext.hookTemplateVP.syncCursor(m.ext.hookTemplateCursor, len(m.ext.hookTemplates), m.extensionsHookTemplatePage().MaxScroll)
		case "end":
			m.ext.hookTemplateCursor = max(0, len(m.ext.hookTemplates)-1)
			m.ext.hookTemplateVP.syncCursor(m.ext.hookTemplateCursor, len(m.ext.hookTemplates), m.extensionsHookTemplatePage().MaxScroll)
		case "t", "tab":
			return m.extensionsActivate("ext:hook-tpl-dest")
		case "w":
			return m.extensionsActivate("ext:ws-hook-open")
		case "enter":
			return m.extensionsActivate("ext:hook-tpl-install")
		}
		return m, nil, true

	case "extensions-workspace-hook-add":
		m.ensureWSHookEventsMS()
		switch k {
		case "esc":
			return m.extensionsActivate("ext:back")
		case "ctrl+s":
			m.commitWSHookTextInput()
			return m.extensionsActivate("ext:ws-hook-save")
		case "tab":
			next := (m.ext.wsHookCursor + 1) % 5
			if next == 2 {
				m.ext.wsHookEventsMS = m.ext.wsHookEventsMS.jumpCursor(0)
			}
			return m, m.focusWSHookField(next), true
		case "shift+tab":
			next := (m.ext.wsHookCursor + 4) % 5
			if next == 2 {
				m.ext.wsHookEventsMS = m.ext.wsHookEventsMS.jumpCursor(len(m.ext.wsHookEventsMS.options) - 1)
			}
			return m, m.focusWSHookField(next), true
		case "enter":
			m.commitWSHookTextInput()
			if m.ext.wsHookCursor < 2 && (strings.TrimSpace(m.ext.wsHookName) == "" || strings.TrimSpace(m.ext.wsHookCommand) == "") {
				return m, m.focusWSHookField(m.ext.wsHookCursor + 1), true
			}
			return m.extensionsActivate("ext:ws-hook-save")
		}

		// Field 2: Events uiMultiSelect
		if m.ext.wsHookCursor == 2 {
			switch k {
			case " ", "space":
				m.toggleWorkspaceHookEvent(m.ext.wsHookEventsMS.options[m.ext.wsHookEventsMS.Cursor()].resolved())
			case "down", "j":
				if m.ext.wsHookEventsMS.Cursor() < len(m.ext.wsHookEventsMS.options)-1 {
					m.ext.wsHookEventsMS, _ = m.ext.wsHookEventsMS.Update(tea.KeyMsg{Type: tea.KeyDown})
				} else {
					return m, m.focusWSHookField(3), true
				}
			case "up", "k":
				if m.ext.wsHookEventsMS.Cursor() > 0 {
					m.ext.wsHookEventsMS, _ = m.ext.wsHookEventsMS.Update(tea.KeyMsg{Type: tea.KeyUp})
				} else {
					return m, m.focusWSHookField(1), true
				}
			case "home", "end":
				m.ext.wsHookEventsMS, _ = m.ext.wsHookEventsMS.Update(key)
			}
			return m, nil, true
		}

		// Fields 3..4: Min duration & Only unfocused steppers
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
			case "down", "j":
				return m, m.focusWSHookField((m.ext.wsHookCursor + 1) % 5), true
			case "up", "k":
				if m.ext.wsHookCursor == 3 {
					m.ext.wsHookEventsMS = m.ext.wsHookEventsMS.jumpCursor(len(m.ext.wsHookEventsMS.options) - 1)
					return m, m.focusWSHookField(2), true
				}
				return m, m.focusWSHookField(3), true
			}
			return m, nil, true
		}

		// Fields 0..1: Text inputs (Name / Command)
		switch k {
		case "down":
			next := m.ext.wsHookCursor + 1
			if next == 2 {
				m.ext.wsHookEventsMS = m.ext.wsHookEventsMS.jumpCursor(0)
			}
			return m, m.focusWSHookField(next), true
		case "up":
			return m, m.focusWSHookField((m.ext.wsHookCursor + 4) % 5), true
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(key)
		m.commitWSHookTextInput()
		return m, cmd, true
	}
	return m, nil, false
}

func (m harborModel) extensionsHooksMouseClick(target string) (tea.Model, tea.Cmd, bool) {
	if idxStr, ok := strings.CutPrefix(target, "ext-tpl:"); ok {
		var idx int
		if _, err := fmt.Sscanf(idxStr, "%d", &idx); err == nil && idx >= 0 && idx < len(m.ext.hookTemplates) {
			if m.ext.hookTemplateCursor == idx {
				return m.extensionsActivate("ext:hook-tpl-install")
			}
			curStart := m.extensionsHookTemplatePage().ListStart
			m.pinList(curStart)
			m.ext.hookTemplateVP.pinFromListStart(curStart)
			m.ext.hookTemplateCursor = idx
		}
		return m, nil, true
	}
	if strings.HasPrefix(target, "ext:hook-tpl-destbar:") {
		if m.ext.scope.ProjectDir != "" {
			switch target {
			case "ext:hook-tpl-destbar:prev", "ext:hook-tpl-destbar:next":
				m.ext.hookTemplateToProject = !m.ext.hookTemplateToProject
			case "ext:hook-tpl-destbar:seg:0":
				m.ext.hookTemplateToProject = false
			case "ext:hook-tpl-destbar:seg:1":
				m.ext.hookTemplateToProject = true
			}
		}
		return m, nil, true
	}
	if strings.HasPrefix(target, "ext:notif:") {
		rest := strings.TrimPrefix(target, "ext:notif:")
		parts := strings.Split(rest, ":")
		if len(parts) > 0 {
			if idx, err := strconv.Atoi(parts[0]); err == nil && idx >= 0 && idx <= 2 {
				wasFocused := m.ext.notifCursor == idx
				m.ext.notifCursor = idx
				if len(parts) == 1 {
					if wasFocused {
						return m.extensionsActivate("ext:notif-cycle")
					}
					return m, nil, true
				}
				switch parts[1] {
				case "prev":
					return m.extensionsActivate("ext:notif-prev")
				case "next":
					return m.extensionsActivate("ext:notif-cycle")
				case "seg":
					if len(parts) >= 3 {
						if segIdx, err := strconv.Atoi(parts[2]); err == nil {
							switch idx {
							case 0:
								deliveries := []string{"off", "herdr", "terminal", "system"}
								if segIdx >= 0 && segIdx < len(deliveries) {
									m.ext.notifDelivery = deliveries[segIdx]
								}
							case 1:
								steps := []int{0, 3, 5, 10}
								if segIdx >= 0 && segIdx < len(steps) {
									m.ext.notifDelay = steps[segIdx]
								}
							case 2:
								m.ext.notifSound = segIdx == 1
							}
						}
					}
					return m, nil, true
				}
			}
		}
		return m, nil, true
	}
	if evVal, ok := strings.CutPrefix(target, "ext:wsh:ev:"); ok {
		m.ensureWSHookEventsMS()
		m.commitWSHookTextInput()
		m.input.Blur()
		m.ext.wsHookCursor = 2
		for i, opt := range m.ext.wsHookEventsMS.options {
			if opt.resolved() == evVal {
				m.ext.wsHookEventsMS = m.ext.wsHookEventsMS.jumpCursor(i)
				break
			}
		}
		m.toggleWorkspaceHookEvent(evVal)
		return m, nil, true
	}
	if strings.HasPrefix(target, "ext:wsh:") {
		rest := strings.TrimPrefix(target, "ext:wsh:")
		parts := strings.Split(rest, ":")
		if len(parts) > 0 {
			if idx, err := strconv.Atoi(parts[0]); err == nil && idx >= 0 && idx <= 4 {
				wasFocused := m.ext.wsHookCursor == idx
				cmd := m.focusWSHookField(idx)
				if idx == 3 {
					steps := []int{0, 5, 15, 30, 60}
					curIdx := max(0, slices.Index(steps, m.ext.wsHookMinDur))
					if (len(parts) == 1 && wasFocused) || (len(parts) > 1 && parts[1] == "next") {
						m.ext.wsHookMinDur = steps[(curIdx+1)%len(steps)]
					} else if len(parts) > 1 && parts[1] == "prev" {
						m.ext.wsHookMinDur = steps[(curIdx+len(steps)-1)%len(steps)]
					} else if len(parts) >= 3 && parts[1] == "seg" {
						if segIdx, err := strconv.Atoi(parts[2]); err == nil && segIdx >= 0 && segIdx < len(steps) {
							m.ext.wsHookMinDur = steps[segIdx]
						}
					}
				} else if idx == 4 {
					if (len(parts) == 1 && wasFocused) || (len(parts) > 1 && (parts[1] == "next" || parts[1] == "prev")) {
						m.ext.wsHookOnlyUnfocused = !m.ext.wsHookOnlyUnfocused
					} else if len(parts) >= 3 && parts[1] == "seg" {
						if segIdx, err := strconv.Atoi(parts[2]); err == nil {
							m.ext.wsHookOnlyUnfocused = segIdx == 1
						}
					}
				}
				return m, cmd, true
			}
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m harborModel) extensionsToggleHook(svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64, entry extListEntry) (tea.Model, tea.Cmd, bool) {
	switch entry.kind {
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
	}
	return m, nil, true
}

func (m harborModel) extensionsTestHook(svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64, entry extListEntry) (tea.Model, tea.Cmd, bool) {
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
	}
	return m, nil, true
}

func (m harborModel) extensionsHooksActivate(id string, svc extensionsV2Service, scope extensionScope, scopeKey string, gen uint64) (tea.Model, tea.Cmd, bool) {
	switch id {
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
		_, minDur, onlyUnfocused := defaultWorkspaceHookDraftValues()
		m.ext.wsHookName = ""
		m.ext.wsHookCommand = ""
		m.ext.wsHookEventsMS = newWorkspaceHookEventsMultiSelect()
		m.ext.wsHookMinDur = minDur
		m.ext.wsHookOnlyUnfocused = onlyUnfocused
		m.ext.wsHookCursor = 0
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.scroll = 0
		m.input.SetValue("")
		m.screen = "extensions-workspace-hook-add"
		return m, m.input.Focus(), true

	case "ext:ws-hook-save":
		if svc == nil {
			return m, nil, true
		}
		m.commitWSHookTextInput()
		m.ensureWSHookEventsMS()
		events := m.ext.wsHookEventsMS.SelectedValues()
		if len(events) == 0 {
			m.ext.notice = workspaceHookEventsRequired
			m.ext.noticeWarn = true
			m.scroll = 0
			var focusCmd tea.Cmd
			if m.ext.wsHookCursor != 2 {
				focusCmd = m.focusWSHookField(2)
			}
			return m, focusCmd, true
		}
		hk, err := buildWorkspaceHookFromSelectedEvents(
			m.ext.wsHookName,
			m.ext.wsHookCommand,
			events,
			m.ext.wsHookMinDur,
			m.ext.wsHookOnlyUnfocused,
		)
		if err != nil {
			m.ext.notice = err.Error()
			m.ext.noticeWarn = true
			m.scroll = 0
			var focusCmd tea.Cmd
			if strings.TrimSpace(m.ext.wsHookName) == "" {
				focusCmd = m.focusWSHookField(0)
			} else if strings.TrimSpace(m.ext.wsHookCommand) == "" {
				focusCmd = m.focusWSHookField(1)
			}
			return m, focusCmd, true
		}
		m.ext.notice = ""
		m.ext.noticeWarn = false
		m.ext.busyText = fmt.Sprintf("Saving workspace hook %s…", hk.Name)
		return m, func() tea.Msg {
			err := svc.UpsertWorkspaceHookV2(context.Background(), hk)
			return appExtHookActionDone{generation: gen, scopeKey: scopeKey, action: "ws-upsert", target: hk.Name, err: err}
		}, true
	}
	return m, nil, false
}
