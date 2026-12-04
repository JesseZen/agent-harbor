package main

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func catalogModelGroup(r catalogModel) (key, title string) {
	if r.ID == codexDefaultModel || strings.HasSuffix(r.DisplayName, " · Codex (cached)") {
		return "codex", "Codex"
	}
	if strings.Contains(strings.ToLower(r.MagpieLabel), "routing group") {
		return "groups", "Routing groups"
	}
	if owned := strings.TrimSpace(r.OwnedBy); owned != "" {
		return "provider:" + strings.ToLower(owned), owned
	}
	return "other", "Models"
}

func groupCatalogModels(models []catalogModel) []catalogModel {
	if len(models) <= 1 {
		return slices.Clone(models)
	}
	type bucket struct {
		key   string
		items []catalogModel
	}
	var codexItems, groupItems, otherItems []catalogModel
	var providerOrder []string
	providers := map[string][]catalogModel{}
	for _, m := range models {
		key, _ := catalogModelGroup(m)
		switch {
		case key == "codex":
			codexItems = append(codexItems, m)
		case key == "groups":
			groupItems = append(groupItems, m)
		case strings.HasPrefix(key, "provider:"):
			if _, ok := providers[key]; !ok {
				providerOrder = append(providerOrder, key)
			}
			providers[key] = append(providers[key], m)
		default:
			otherItems = append(otherItems, m)
		}
	}
	out := make([]catalogModel, 0, len(models))
	out = append(out, codexItems...)
	out = append(out, groupItems...)
	for _, key := range providerOrder {
		out = append(out, providers[key]...)
	}
	out = append(out, otherItems...)
	return out
}

func normalizeModelToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sameModelToken(a, b string) bool {
	na, nb := normalizeModelToken(a), normalizeModelToken(b)
	return na != "" && na == nb
}

func cleanMagpieModelDescription(desc, label string) string {
	d := strings.TrimSpace(desc)
	if d == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(d), " via magpie") {
		d = strings.TrimSpace(d[:len(d)-len(" via magpie")])
	}
	if label != "" && strings.HasPrefix(strings.ToLower(d), strings.ToLower(label)) {
		d = strings.TrimSpace(d[len(label):])
	}
	if strings.HasPrefix(d, "(") && strings.HasSuffix(d, ")") && len(d) > 2 {
		d = strings.TrimSpace(d[1 : len(d)-1])
	}
	return cleanUI(d)
}

func catalogModelRowNote(r catalogModel, grouped bool) string {
	if r.ID == codexDefaultModel {
		return "Choose a model in Codex"
	}
	groupKey, _ := catalogModelGroup(r)
	slugTail := r.ID
	if _, after, ok := strings.Cut(r.ID, "/"); ok && after != "" {
		slugTail = after
	}
	if groupKey == "codex" {
		if desc := cleanUI(r.Description); desc != "" {
			return desc
		}
		base := strings.TrimSpace(strings.TrimSuffix(r.DisplayName, " · Codex (cached)"))
		if base != "" && !sameModelToken(base, r.ID) && !sameModelToken(base, slugTail) {
			if !grouped {
				return cleanUI(base) + " · Codex"
			}
			return cleanUI(base)
		}
		if !grouped {
			return "Codex"
		}
		return ""
	}

	raw := strings.TrimSpace(r.MagpieLabel)
	if raw == "" {
		raw = strings.TrimSpace(r.DisplayName)
	}
	owned := strings.TrimSpace(r.OwnedBy)
	providerGrouped := grouped && strings.HasPrefix(groupKey, "provider:")

	var parts []string
	seen := map[string]bool{}
	addPart := func(p string) {
		p = cleanUI(strings.TrimSpace(p))
		if p == "" {
			return
		}
		low := strings.ToLower(p)
		if seen[low] {
			return
		}
		seen[low] = true
		parts = append(parts, p)
	}

	for _, seg := range strings.Split(raw, " · ") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if sameModelToken(seg, r.ID) || sameModelToken(seg, slugTail) {
			continue
		}
		if providerGrouped && owned != "" && strings.EqualFold(seg, owned) {
			continue
		}
		if grouped && groupKey == "groups" && strings.EqualFold(seg, "routing group") {
			continue
		}
		addPart(seg)
	}
	if owned != "" && !providerGrouped {
		addPart(owned)
	}
	if r.SupportsResponsesLite {
		addPart("Lite")
	}
	if extraDesc := cleanMagpieModelDescription(r.Description, raw); extraDesc != "" {
		if !sameModelToken(extraDesc, r.ID) && !sameModelToken(extraDesc, slugTail) && !(owned != "" && strings.EqualFold(extraDesc, owned)) {
			addPart(extraDesc)
		}
	}
	return strings.Join(parts, " · ")
}

func (m harborModel) magpieModelKind() string {
	if m.selectedClient() == claudeClient {
		return "API model"
	}
	return "model or group"
}

func (m harborModel) magpieFilterLabel() string {
	if m.selectedClient() == claudeClient || m.screen == claudeModelScreen {
		return "Filter API models"
	}
	return "Filter models and groups"
}

func (m harborModel) magpieModelEmptyState() string {
	if m.selectedClient() == claudeClient || m.screen == claudeModelScreen {
		if len(m.models) == 0 {
			return "No API models available in this gateway"
		}
		return "No matching API models"
	}
	return "No matching models or groups"
}

func (m harborModel) magpiePickerHint() string {
	if m.selectedClient() == claudeClient {
		return "↑↓/jk select · / search · ⇥ fields"
	}
	return "↑↓/jk select · ←→/hl reasoning · / search · ⇥ fields"
}

func (m harborModel) catalogModelEfforts(model catalogModel) []string {
	if m.selectedClient() == claudeClient || m.screen == claudeModelScreen {
		return nil
	}
	var efforts []string
	for _, effort := range model.SupportedEfforts {
		efforts = appendCodexEffort(efforts, effort)
	}
	return efforts
}

func (m harborModel) catalogSelectedEffort(model catalogModel) (effort string, unsupportedDraft bool) {
	efforts := m.catalogModelEfforts(model)
	if len(efforts) == 0 {
		return "", false
	}
	if m.catalogEfforts != nil {
		if chosen, ok := m.catalogEfforts[model.ID]; ok {
			if chosen == "" || slices.Contains(efforts, chosen) {
				return chosen, false
			}
		}
	}
	draftEffort := codexOptionsValue(m.draft.CodexOptions).ReasoningEffort
	if draftEffort != "" {
		if slices.Contains(efforts, draftEffort) {
			return draftEffort, false
		}
		return "", true
	}
	return "", false
}

func (m *harborModel) cycleFocusedCatalogEffort(delta int) bool {
	rows := m.filteredModels()
	if m.catalogCursor < 0 || m.catalogCursor >= len(rows) {
		return false
	}
	row := rows[m.catalogCursor]
	efforts := m.catalogModelEfforts(row)
	if len(efforts) == 0 {
		return false
	}
	choices := append([]string{""}, efforts...)
	current, _ := m.catalogSelectedEffort(row)
	idx := slices.Index(choices, current)
	if idx < 0 {
		idx = 0
	}
	next := choices[(idx+len(choices)+delta)%len(choices)]
	if m.catalogEfforts == nil {
		m.catalogEfforts = map[string]string{}
	}
	m.catalogEfforts[row.ID] = next
	return true
}

func (m harborModel) draftInstanceExternal() bool {
	if m.draft.Instance == managedInstanceID {
		return false
	}
	for _, r := range m.newInstances {
		if r.ID == m.draft.Instance {
			return r.Kind != "managed"
		}
	}
	for _, r := range m.reports {
		if r.ID == m.draft.Instance {
			return r.Kind != "managed"
		}
	}
	return m.draft.Instance != ""
}

// The saved form is the applied value; list cursors only express consideration.
func selectorMark(selected bool) string {
	if selected {
		return "✓"
	}
	return ""
}
func (m harborModel) connectionSelectorPage() (uiPage, bool) {
	p := newUIPage(m.width, 10000)
	wrap := func(text string) {
		for _, line := range strings.Split(ansi.Wrap(text, max(1, m.width-2), ""), "\n") {
			p.line(documentLine(line))
		}
	}
	footer := newUIPage(m.width, 10000)
	switch m.screen {
	case "new-instance-loading", "new-catalog-loading":
		p.title("Loading connection…")
	case "new-instance":
		if m.selectedClient() == claudeClient {
			p.title("Choose instance")
		} else {
			p.title("Magpie · Choose instance")
		}
		p.search(m.instanceFilter, "Filter instances", m.uiFocus == "selector-search", m.input)
		rows := m.instanceRows()
		if len(rows) == 0 && m.notice == "" {
			message := "No Magpie instances"
			if m.instanceFilter != "" {
				message = "No matching instances"
			}
			p.emptyState(message)
		}
		listTop := len(p.Lines)
		count := max(1, m.height-12)
		start := m.listStart(m.instanceCursor, count)
		p.ListStart = start
		for i := start; i < min(len(rows), start+count); i++ {
			r := rows[i]
			id := "selector-instance:" + r.ID
			selected := m.formSaved.Connection == "magpie" && m.formSaved.Instance == r.ID
			p.listRow(id, selectorMark(selected), r.Name, r.ID+" · "+r.Health, m.rowStyle(id, i == m.instanceCursor && m.uiFocus != "selector-search", selected))
			if !selected {
				p.Lines[len(p.Lines)-1] = highlightSearch(p.Lines[len(p.Lines)-1], m.instanceFilter)
			}
		}
		p.scrollRail(listTop, len(p.Lines)-listTop, len(rows), start)
		if len(rows) > 0 && (m.selectedClient() != claudeClient || m.notice == "") {
			r := rows[min(max(0, m.instanceCursor), len(rows)-1)]
			p.line(cleanUI(r.Address))
			wrap("Configuration: " + cleanUI(orUnknown(r.ConfigDir)))
			if r.Detail != "" {
				wrap(cleanUI(r.Detail))
			}
			for _, warning := range r.Warnings {
				wrap(cleanUI(warning))
			}
		}
		action := uiAction{ID: "selector-select", Label: "Select instance", Key: "enter", Primary: true}
		if len(rows) == 0 {
			action.Disabled = "No selectable instance"
		}
		footer.shortcut(action, m.uiFocus == "selector-select")
	case "new-catalog", claudeModelScreen:
		editing := m.screen == claudeModelScreen
		claude := editing || m.selectedClient() == claudeClient
		if editing {
			p.title("Change model")
		} else if claude {
			p.title("API model")
		} else {
			p.title("Magpie · Model or routing group")
		}
		instance := m.catalogInstanceLabel()
		if editing {
			instance = m.claudeEditor.session.InstanceID + " · " + m.claudeEditor.session.MagpieModel
		}
		p.line(paint(fg("muted"), ansi.Truncate(cleanUI(instance), max(1, m.width-2), "…")))
		p.search(m.catalogFilter, m.magpieFilterLabel(), m.uiFocus == "selector-search", m.input)
		rows := m.filteredModels()
		cursor := min(max(0, m.catalogCursor), max(0, len(rows)-1))
		var focusedEfforts []string
		var focusedEffort string
		var focusedUnsupported bool
		var focusedModel catalogModel
		if len(rows) > 0 {
			focusedModel = rows[cursor]
			focusedEfforts = m.catalogModelEfforts(focusedModel)
			if len(focusedEfforts) > 0 {
				focusedEffort, focusedUnsupported = m.catalogSelectedEffort(focusedModel)
			}
		}

		// Determine whether to show group bands (only when unfiltered and multiple/named groups exist).
		showGroups := false
		if strings.TrimSpace(m.catalogFilter) == "" && len(rows) > 0 {
			distinct := map[string]bool{}
			hasNamed := false
			for _, r := range rows {
				gk, _ := catalogModelGroup(r)
				distinct[gk] = true
				if gk != "other" {
					hasNamed = true
				}
			}
			showGroups = len(distinct) >= 2 || (hasNamed && len(rows) >= 3)
		}

		type displayItem struct {
			isGroup bool
			title   string
			count   int
			rowIdx  int
		}
		var items []displayItem
		cursorItemIdx := 0
		if showGroups {
			for i := 0; i < len(rows); {
				gk, gtitle := catalogModelGroup(rows[i])
				j := i + 1
				for j < len(rows) {
					nk, _ := catalogModelGroup(rows[j])
					if nk != gk {
						break
					}
					j++
				}
				items = append(items, displayItem{isGroup: true, title: gtitle, count: j - i})
				for k := i; k < j; k++ {
					if k == cursor {
						cursorItemIdx = len(items)
					}
					items = append(items, displayItem{rowIdx: k})
				}
				i = j
			}
		} else {
			items = make([]displayItem, len(rows))
			for i := range rows {
				items[i] = displayItem{rowIdx: i}
			}
			cursorItemIdx = cursor
		}

		extra := 0
		if m.height >= 16 {
			extra++ // subtle divider above bottom section
		}
		if len(focusedEfforts) > 0 {
			if m.height >= 24 {
				extra += 3 // bar + detail + spacer before disclosure
			} else if m.height >= 20 {
				extra += 2 // bar + detail
			} else {
				extra += 1 // compact bar only
			}
		}
		listTop := len(p.Lines)
		count := max(1, m.height-(14+extra))
		if claude {
			// A Claude list only reserves space for the disclosure and shortcuts.
			count = max(1, m.height-listTop-5-extra)
		}
		start := m.listStart(cursorItemIdx, count)
		if start > 0 && start < len(items) && !items[start].isGroup && items[start-1].isGroup && cursorItemIdx-(start-1) < count {
			start--
		}
		p.ListStart = start

		// Dynamic left column width aligned cleanly across models without wasting space.
		maxIDWidth := 0
		scanRows := rows
		if len(scanRows) > 200 {
			end := min(len(items), start+count)
			for i := start; i < end; i++ {
				if !items[i].isGroup {
					if w := ansi.StringWidth(rows[items[i].rowIdx].ID); w > maxIDWidth {
						maxIDWidth = w
					}
				}
			}
		} else {
			for _, r := range scanRows {
				if w := ansi.StringWidth(r.ID); w > maxIDWidth {
					maxIDWidth = w
				}
			}
		}
		maxCol := max(20, (m.width-2)*45/100)
		p.FieldColumn = max(20, min(maxIDWidth+8, maxCol))

		for i := start; i < min(len(items), start+count); i++ {
			it := items[i]
			if it.isGroup {
				p.groupBand(it.title, strconv.Itoa(it.count))
				continue
			}
			r := rows[it.rowIdx]
			label := catalogModelRowNote(r, showGroups)
			id := "selector-model:" + r.ID
			selected := m.formSaved.Connection == "magpie" && m.formSaved.Instance == m.draft.Instance && m.formSaved.Model == r.ID
			if editing {
				selected = r.ID == m.claudeEditor.session.MagpieModel
			}
			p.listRow(id, selectorMark(selected), r.ID, label, m.rowStyle(id, it.rowIdx == cursor, selected))
			if !selected && m.catalogFilter != "" {
				p.Lines[len(p.Lines)-1] = highlightSearch(p.Lines[len(p.Lines)-1], m.catalogFilter)
			}
		}
		p.scrollRail(listTop, len(p.Lines)-listTop, len(items), start)
		if len(rows) == 0 && m.notice == "" {
			p.emptyState(m.magpieModelEmptyState())
		}
		if m.height >= 16 {
			div := "─"
			if asciiUI() {
				div = "-"
			}
			p.line(paint(fg("border"), strings.Repeat(div, max(1, m.width-2))))
		}
		if len(focusedEfforts) > 0 {
			draftEffort := codexOptionsValue(m.draft.CodexOptions).ReasoningEffort
			bar, detail := formatCodexReasoningBar(focusedModel, focusedEfforts, focusedEffort, draftEffort, focusedUnsupported, max(1, m.width-2))
			p.line(bar)
			if m.height >= 20 && detail != "" {
				p.line(detail)
			}
			if m.height >= 24 {
				p.line("")
			}
		}
		wrapMuted := func(text string) {
			for _, line := range strings.Split(ansi.Wrap(text, max(1, m.width-2), ""), "\n") {
				p.line(paint(fg("muted"), line))
			}
		}
		if !editing {
			wrapMuted("Auxiliary requests may send conversation parts to other providers.")
		}
		if !editing && m.selectedClient() != claudeClient {
			wrapMuted("Groups may switch members; an ID does not prove the destination.")
			if m.draftInstanceExternal() {
				wrapMuted("External Magpie: direct Antigravity models are blocked, but external routing group members cannot be verified; use Harbor-managed Magpie for gateway-enforced isolation.")
			}
		}
		action := uiAction{ID: "selector-apply", Label: "Acknowledge & apply", Key: "enter", Primary: true}
		if len(rows) == 0 {
			action.Disabled = "No matching models"
		}
		if editing {
			action.Label = "Save model"
			if isSessionObservedRunning(m.claudeEditor.session) {
				action.Label = "Apply & restart"
			}
			footer.shortcut(action, false)
			footer.shortcut(uiAction{ID: "selector-recheck", Label: "Recheck", Key: "ctrl+r"}, false)
		} else {
			footer.shortcut(action, m.uiFocus == "selector-apply")
			footer.shortcut(uiAction{ID: "selector-instances", Label: "Change instance", Key: "ctrl+o"}, m.uiFocus == "selector-instances")
		}
	case "new-notice":
		p.line("Magpie · " + m.draft.Instance)
		wrap("Auxiliary requests may send conversation parts to other providers.")
		if m.selectedClient() != claudeClient {
			wrap("Groups may switch members; an ID does not prove the destination.")
			if m.draftInstanceExternal() {
				wrap("External Magpie: direct Antigravity models are blocked, but external routing group members cannot be verified; use Harbor-managed Magpie for gateway-enforced isolation.")
			}
		}
		footer.shortcut(uiAction{ID: "selector-ack", Label: "Acknowledge & apply", Key: "enter", Primary: true}, m.uiFocus == "selector-ack")
	default:
		return p, false
	}
	footer.shortcut(uiAction{ID: "selector-cancel", Label: "Cancel", Key: "esc"}, m.uiFocus == "selector-cancel")
	if m.notice != "" {
		wrap(cleanUI(m.notice))
	}
	hasCatalogEfforts := false
	if m.screen == "new-catalog" {
		rows := m.filteredModels()
		if len(rows) > 0 {
			c := min(max(0, m.catalogCursor), len(rows)-1)
			hasCatalogEfforts = len(m.catalogModelEfforts(rows[c])) > 0
		}
	}
	hint := "↑↓/jk select · / search · PgUp/PgDn scroll"
	if hasCatalogEfforts {
		hint = "↑↓/jk select · ←→/hl reasoning · / search"
	}
	if m.screen == "new-notice" || strings.HasSuffix(m.screen, "-loading") {
		hint = ""
	}
	if m.uiFocus == "selector-search" {
		hint = "Type search · ↵ list · Esc clear/back"
		if m.screen == "new-catalog" {
			hint = "Type to filter · ↑↓ select · Esc clear/back"
			if hasCatalogEfforts {
				hint = "Type to filter · ↑↓ select · ←→ reasoning · Esc clear/back"
			}
		}
	}
	footer.Hint = hint
	p.PinnedTop = 1
	return p.withFooter(footer, m.height, m.scroll), true
}
func (m harborModel) connectionSelectorInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch m.screen {
	case "new-instance-loading", "new-catalog-loading", "new-instance", "new-catalog", claudeModelScreen, "new-notice":
	default:
		return m, nil, false
	}
	if _, delta, wheel := wheelDelta(msg); wheel {
		m.scroll = clampScroll(m.scroll, delta, m.mousePageState().MaxScroll)
		return m, nil, true
	}
	editing := m.screen == claudeModelScreen
	moveCatalog := func(key tea.KeyPressMsg) (tea.Model, tea.Cmd, bool) {
		if editing {
			switch key.String() {
			case "up", "k":
				m.catalogCursor = max(0, m.catalogCursor-1)
			case "down", "j":
				m.catalogCursor = min(max(0, len(m.filteredModels())-1), m.catalogCursor+1)
			}
			return m, nil, true
		}
		n, c := m.updateForm(key)
		return n, c, true
	}
	act := func(id string) (tea.Model, tea.Cmd, bool) {
		switch {
		case id == "selector-cancel":
			if editing {
				m.closeClaudeSessionModel()
				return m, nil, true
			}
			n, c := m.updateForm(uiKey("esc"))
			return n, c, true
		case id == "search":
			m.uiFocus = "selector-search"
			m.input.SetValue(m.catalogFilter)
			if m.screen == "new-instance" {
				m.input.SetValue(m.instanceFilter)
			}
			m.input.CursorEnd()
			cmd := m.input.Focus()
			return m, cmd, true
		case id == "selector-recheck" && editing:
			return m, m.loadClaudeSessionModels(), true
		case id == "selector-instances" && !editing:
			cmd := m.formInstances(true)
			return m, cmd, true
		case id == "selector-apply":
			rows := m.filteredModels()
			if m.catalogCursor < 0 || m.catalogCursor >= len(rows) {
				return m, nil, true
			}
			// Explicit consent and selection are one action; Create alone launches.
			row := rows[m.catalogCursor]
			if editing {
				return m.selectClaudeSessionModel(row.ID)
			}
			model, instance := row.ID, m.draft.Instance
			nextOpts := codexOptionsValue(m.draft.CodexOptions)
			updateEffort := len(m.catalogModelEfforts(row)) > 0
			effortChanged := false
			if updateEffort {
				chosenEffort, _ := m.catalogSelectedEffort(row)
				if chosenEffort != nextOpts.ReasoningEffort {
					nextOpts.ReasoningEffort = chosenEffort
					effortChanged = true
				}
			}
			var rememberErr error
			var binding *profileBinding
			if m.draft.Profile != nil {
				copy := *m.draft.Profile
				if copy.EnvironmentID != "" {
					binding = &copy
				}
			}
			return m.serviceTask(func() error {
				ack, err := m.service.AuxiliaryAcknowledged(instance)
				if err == nil && !ack {
					err = m.service.AcknowledgeAuxiliary(instance)
				}
				if err == nil && binding != nil {
					rememberErr = m.service.RememberMagpieSelection(*binding, instance, model)
					if rememberErr == nil && effortChanged {
						if optService, ok := m.service.(codexOptionService); ok {
							rememberErr = optService.RememberCodexOptions(*binding, nextOpts)
						}
					}
				}
				return err
			}, func(n *harborModel, err error) tea.Cmd {
				if err != nil {
					n.notice = err.Error()
					return nil
				}
				n.setDraftModel(model)
				if updateEffort {
					n.draft.CodexOptions = nextOpts.saved()
					n.environment.CodexOptions = nextOpts
				}
				n.catalogEfforts = nil
				n.rememberConnection()
				n.screen = "new-form"
				n.uiFocus = ""
				n.input.Blur()
				n.notice = ""
				if rememberErr != nil {
					n.notice = "Model applied but its selection could not be remembered: " + rememberErr.Error()
				}
				return nil
			})
		case id == "selector-select" || id == "selector-ack":
			n, c := m.updateForm(uiKey("enter"))
			return n, c, true
		}
		return m, nil, true
	}
	if mouse, ok := msg.(tea.MouseMsg); ok {
		event := toUIMouseEvent(mouse)
		if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
			p := m.mousePageState()
			id := p.target(event.X, event.Y)
			switch {
			case strings.HasPrefix(id, "selector-instance:"):
				for i, r := range m.instanceRows() {
					if id == "selector-instance:"+r.ID {
						if m.instanceCursor == i && m.uiFocus != "selector-search" {
							return act("selector-select")
						}
						m.pinList(p.ListStart)
						m.instanceCursor = i
						break
					}
				}
			case strings.HasPrefix(id, "selector-model:"):
				for i, r := range m.filteredModels() {
					if id == "selector-model:"+r.ID {
						if m.catalogCursor == i {
							return act("selector-apply")
						}
						m.pinList(p.ListStart)
						m.catalogCursor = i
						break
					}
				}
			default:
				return act(id)
			}
			m.uiFocus = ""
			m.input.Blur()
		}
		return m, nil, true
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil, false
	}
	k := key.String()
	switch k {
	case "pgup":
		m.scroll = max(0, m.scroll-max(1, m.height/2))
		return m, nil, true
	case "pgdown":
		m.scroll += max(1, m.height/2)
		return m, nil, true
	}
	if m.screen == "new-catalog" || editing {
		switch k {
		case "ctrl+r":
			if editing {
				return act("selector-recheck")
			}
		case "ctrl+o":
			return act("selector-instances")
		case "enter":
			return act("selector-apply")
		case "up", "down":
			return moveCatalog(key)
		case "left":
			if m.cycleFocusedCatalogEffort(-1) {
				return m, nil, true
			}
		case "right":
			if m.cycleFocusedCatalogEffort(1) {
				return m, nil, true
			}
		}
	}
	if m.uiFocus == "selector-search" {
		if k == "esc" && m.input.Value() != "" {
			m.input.SetValue("")
			if m.screen == "new-instance" {
				m.instanceFilter = ""
				m.instanceCursor = 0
			} else {
				m.catalogFilter = ""
				m.catalogCursor = 0
				m.scroll = 0
			}
			return m, nil, true
		}
		if k == "esc" && (m.screen == "new-catalog" || editing) {
			return act("selector-cancel")
		}
		if k == "esc" || k == "enter" {
			m.uiFocus = ""
			m.input.Blur()
			return m, nil, true
		}
		before := m.input.Value()
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(key)
		if m.input.Value() == before {
			return m, cmd, true
		}
		if m.screen == "new-instance" {
			m.instanceFilter = m.input.Value()
			m.instanceCursor = 0
		} else {
			m.catalogFilter = m.input.Value()
			m.catalogCursor = 0
			m.scroll = 0
		}
		return m, cmd, true
	}
	switch k {
	case "?", "ctrl+c", "ctrl+g":
		n, c := m.update(key)
		return n, c, true
	case "esc":
		return act("selector-cancel")
	case "/":
		return act("search")
	case "i":
		if m.screen == "new-catalog" {
			return act("selector-instances")
		}
	case "enter":
		if m.screen == "new-notice" {
			return act("selector-ack")
		}
		return act("selector-select")
	case "h":
		if m.screen == "new-catalog" {
			m.cycleFocusedCatalogEffort(-1)
		}
	case "l":
		if m.screen == "new-catalog" {
			m.cycleFocusedCatalogEffort(1)
		}
	case "up", "k", "down", "j":
		m.uiFocus = ""
		return moveCatalog(key)
	}
	return m, nil, true
}
