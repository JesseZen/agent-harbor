package main

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Client rows carry upstream target IDs rather than indices into a changing list.
const (
	claudeSharedConfigNote   = "Shared Claude config: login, model, and folder trust are managed in Claude."
	claudeIsolatedConfigNote = "Isolated Claude Profile: config, history, and login belong to this Profile."
	claudeClientProfileNote  = "Use Native sign-in or a verified Magpie API gateway with an isolated or existing Claude Profile."
)

func (m harborModel) claudeDraftConfigNote() string {
	if m.newSessionUsesMagpie() {
		return "Magpie uses API models and per-session Claude settings."
	}
	if p, ok := m.profileForBinding(m.draft.Profile); ok && p.Kind == profileIsolated {
		return claudeIsolatedConfigNote
	}
	return claudeSharedConfigNote
}

func (m harborModel) claudeDraftNoteLines(width int) []string {
	if m.selectedClient() != claudeClient {
		return nil
	}
	lines := strings.Split(ansi.Wrap(m.claudeDraftConfigNote(), max(1, width-2), ""), "\n")
	for i, line := range lines {
		lines[i] = paint(fg("muted"), line)
	}
	return lines
}

func (m harborModel) claudeClientAvailable(c clientCapability) bool {
	return c.nativeExecutableReady() || m.environment.ClaudeVersion != "" || m.selectedClient() == claudeClient
}

func (m harborModel) creationClients() []clientCapability {
	out := []clientCapability{{Target: "codex", Label: "Codex", Available: true}}
	seen := map[string]bool{"codex": true}
	for _, c := range m.environment.Clients {
		if c.Target != "" && !seen[c.Target] {
			out = append(out, c)
			seen[c.Target] = true
		}
	}
	if !seen[claudeClient] && (m.environment.ClaudeVersion != "" || m.selectedClient() == claudeClient) {
		out = append(out, clientCapability{Target: claudeClient, Label: claudeLabel, Command: claudeClient})
	}
	return out
}
func (m harborModel) visibleCreationClients() []clientCapability {
	rows := m.creationClients()
	out := []clientCapability{}
	query := strings.ToLower(m.input.Value())
	for _, c := range rows {
		if strings.Contains(strings.ToLower(c.Target+" "+c.clientKind()+" "+c.Label), query) {
			out = append(out, c)
		}
	}
	return out
}

type agyModelPickerRow struct {
	Key    string
	Value  string
	Title  string
	Note   string
	Family *agyModelFamily
}

func (m harborModel) agyModelVariantIndex(f agyModelFamily, current, query string) int {
	if len(f.Variants) == 0 {
		return 0
	}
	if m.agyModelVariants != nil {
		if idx, ok := m.agyModelVariants[f.Key]; ok && idx >= 0 && idx < len(f.Variants) {
			return idx
		}
	}
	if current != "" {
		for i, v := range f.Variants {
			if v.ID == current {
				return i
			}
		}
	}
	idx := f.DefaultVariant
	if idx < 0 || idx >= len(f.Variants) {
		idx = 0
	}
	if query != "" && !strings.Contains(strings.ToLower(f.Name), query) {
		cur := f.Variants[idx]
		if !strings.Contains(strings.ToLower(cur.ID+" "+cur.DisplayName+" "+cur.Label), query) {
			for i, v := range f.Variants {
				if strings.Contains(strings.ToLower(v.ID+" "+v.DisplayName+" "+v.Label), query) {
					return i
				}
			}
		}
	}
	return idx
}

func (m harborModel) visibleAGYModelRows() []agyModelPickerRow {
	query := strings.ToLower(strings.TrimSpace(m.input.Value()))
	current := ""
	if m.draft.AGYOptions != nil {
		current = m.draft.AGYOptions.Model
	}
	var out []agyModelPickerRow
	if query == "" || strings.Contains("inherited antigravity default", query) {
		out = append(out, agyModelPickerRow{Key: "inherited", Value: "", Title: "Inherited", Note: "Antigravity default"})
	}
	matchedCurrent := current == ""
	for _, candidate := range m.agyModels {
		if candidate.ID == current {
			matchedCurrent = true
			break
		}
	}
	for _, family := range groupAGYModels(m.agyModels) {
		fam := family
		if query != "" {
			matches := strings.Contains(strings.ToLower(fam.Name), query)
			if !matches {
				for _, v := range fam.Variants {
					if strings.Contains(strings.ToLower(v.ID+" "+v.DisplayName+" "+v.Label), query) {
						matches = true
						break
					}
				}
			}
			if !matches {
				continue
			}
		}
		idx := m.agyModelVariantIndex(fam, current, query)
		selected := fam.Variants[idx]
		note := cleanUI(selected.ID)
		if len(fam.Variants) > 1 {
			kind := fam.VariantKind
			if kind == "" {
				kind = "Variant"
			}
			note = kind + ": " + cleanUI(selected.Label)
		} else {
			note = ""
		}
		out = append(out, agyModelPickerRow{
			Key:    fam.Key,
			Value:  selected.ID,
			Title:  fam.Name,
			Note:   note,
			Family: &fam,
		})
	}
	customNote := "Enter model ID"
	if current != "" && !matchedCurrent {
		customNote = cleanUI(current)
	}
	out = append(out, agyModelPickerRow{Key: "custom", Value: customAGYOption, Title: customAGYOption, Note: customNote})
	return out
}

func (m *harborModel) syncAGYModelPickerCursor() {
	rows := m.visibleAGYModelRows()
	if len(rows) == 0 {
		m.agyModelsCursor = 0
		return
	}
	current := ""
	if m.draft.AGYOptions != nil {
		current = m.draft.AGYOptions.Model
	}
	if current != "" {
		for i, row := range rows {
			if row.Family != nil {
				for vi, v := range row.Family.Variants {
					if v.ID == current {
						if m.agyModelVariants == nil {
							m.agyModelVariants = map[string]int{}
						}
						m.agyModelVariants[row.Family.Key] = vi
						m.agyModelsCursor = i
						return
					}
				}
			}
		}
		for i, row := range rows {
			if row.Value == customAGYOption {
				m.agyModelsCursor = i
				return
			}
		}
	}
	for i, row := range rows {
		if row.Value == "" {
			m.agyModelsCursor = i
			return
		}
	}
	m.agyModelsCursor = min(max(0, m.agyModelsCursor), len(rows)-1)
}

func (m *harborModel) cycleFocusedAGYModelVariant(delta int) bool {
	rows := m.visibleAGYModelRows()
	if m.agyModelsCursor < 0 || m.agyModelsCursor >= len(rows) {
		return false
	}
	row := rows[m.agyModelsCursor]
	if row.Family == nil || len(row.Family.Variants) <= 1 {
		return false
	}
	current := ""
	if m.draft.AGYOptions != nil {
		current = m.draft.AGYOptions.Model
	}
	idx := m.agyModelVariantIndex(*row.Family, current, strings.ToLower(strings.TrimSpace(m.input.Value())))
	next := (idx + len(row.Family.Variants) + delta) % len(row.Family.Variants)
	if m.agyModelVariants == nil {
		m.agyModelVariants = map[string]int{}
	}
	m.agyModelVariants[row.Family.Key] = next
	return true
}

func agyVariantEffortDescription(level string) string {
	switch level {
	case "low":
		return "Faster responses with lighter reasoning."
	case "medium":
		return "Balanced speed and reasoning depth."
	case "high":
		return "Deeper reasoning for complex problems — slower but stronger."
	case "xhigh", "max":
		return "Maximum reasoning depth — slowest, for hardest tasks."
	default:
		return ""
	}
}

func codexFallbackEffortDescription(level string) string {
	switch level {
	case "none":
		return "No extra reasoning for fastest responses."
	case "minimal":
		return "Minimal reasoning with lowest latency."
	case "low":
		return "Fast responses with lighter reasoning."
	case "medium":
		return "Balances speed and reasoning depth for everyday tasks."
	case "high":
		return "Greater reasoning depth for complex problems."
	case "xhigh":
		return "Extra high reasoning depth for complex problems."
	case "max":
		return "Maximum reasoning depth for the hardest problems."
	case "ultra":
		return "Maximum reasoning with automatic task delegation."
	default:
		return ""
	}
}

func selectorListIcon(selected bool) string {
	if selected {
		return "✓"
	}
	return " "
}

func buildAGYVariantInlineBar(id string, family agyModelFamily, selectedIdx, width int) uiInlineChoiceBar {
	if len(family.Variants) <= 1 {
		return uiInlineChoiceBar{}
	}
	if selectedIdx < 0 || selectedIdx >= len(family.Variants) {
		selectedIdx = 0
	}
	kind := family.VariantKind
	if kind == "" {
		kind = "Variant"
	}
	labels := make([]string, len(family.Variants))
	for i, v := range family.Variants {
		labels[i] = v.Label
	}
	selected := family.Variants[selectedIdx]
	detail := "--model " + cleanUI(selected.ID)
	if family.VariantKind == "Effort" {
		if desc := agyVariantEffortDescription(selected.Label); desc != "" {
			detail += " · " + desc
		}
	} else if selected.DisplayName != "" {
		detail += " · " + cleanUI(selected.DisplayName)
	}
	return uiInlineChoiceBar{
		ID:          id,
		Label:       kind,
		Choices:     labels,
		SelectedIdx: selectedIdx,
		Detail:      detail,
		Width:       width,
	}
}

func buildCodexReasoningInlineBar(id string, model catalogModel, efforts []string, selectedEffort, draftEffort string, unsupportedDraft bool, width int) uiInlineChoiceBar {
	if len(efforts) == 0 {
		return uiInlineChoiceBar{}
	}
	values := append([]string{""}, efforts...)
	labels := make([]string, len(values))
	selectedIdx := 0
	for i, v := range values {
		labels[i] = codexOptionChoiceLabel(v)
		if v == selectedEffort {
			selectedIdx = i
		}
	}
	var detail string
	if selectedEffort == "" {
		if unsupportedDraft && draftEffort != "" {
			detail = "Inherited · current " + cleanUI(draftEffort) + " is not supported by this model"
		} else if model.DefaultEffort != "" {
			detail = "Inherited · Uses Codex/Profile setting (model default: " + cleanUI(model.DefaultEffort) + ")"
		} else {
			detail = "Inherited · Uses Codex or Profile reasoning setting."
		}
	} else {
		detail = `-c model_reasoning_effort="` + cleanUI(selectedEffort) + `"`
		desc := ""
		if model.EffortDescriptions != nil {
			desc = cleanUI(model.EffortDescriptions[selectedEffort])
		}
		if desc == "" {
			desc = codexFallbackEffortDescription(selectedEffort)
		}
		if desc != "" {
			detail += " · " + desc
		}
	}
	return uiInlineChoiceBar{
		ID:          id,
		Label:       "Reasoning",
		Choices:     labels,
		SelectedIdx: selectedIdx,
		Detail:      detail,
		Width:       width,
	}
}

func formatCodexReasoningBar(model catalogModel, efforts []string, selectedEffort, draftEffort string, unsupportedDraft bool, width int) (string, string) {
	return renderInlineChoiceBar(buildCodexReasoningInlineBar("", model, efforts, selectedEffort, draftEffort, unsupportedDraft, width), width)
}

func (m harborModel) attachNewCatalogEffortHits(p uiPage) uiPage {
	if m.screen != "new-catalog" {
		return p
	}
	rows := m.filteredModels()
	if len(rows) == 0 {
		return p
	}
	cursor := min(max(0, m.catalogCursor), len(rows)-1)
	focusedModel := rows[cursor]
	efforts := m.catalogModelEfforts(focusedModel)
	if len(efforts) == 0 {
		return p
	}
	focusedEffort, focusedUnsupported := m.catalogSelectedEffort(focusedModel)
	draftEffort := codexOptionsValue(m.draft.CodexOptions).ReasoningEffort
	lineW := max(1, m.width-2)
	bar := buildCodexReasoningInlineBar("new-catalog-effort", focusedModel, efforts, focusedEffort, draftEffort, focusedUnsupported, lineW)
	barLine, _, hits := layoutInlineChoiceBar(bar, lineW)
	if barLine == "" || len(hits) == 0 {
		return p
	}
	targetPlain := ansi.Strip(barLine)
	for y, ln := range p.Lines {
		plain := ansi.Strip(ln)
		// Trim optional 1-cell right-edge scrollRail glyph when matching the bar line.
		trimmed := strings.TrimRight(plain, "│█|: ")
		if strings.HasPrefix(plain, targetPlain) || (trimmed != "" && strings.HasPrefix(targetPlain, trimmed)) {
			for _, h := range hits {
				p.hit(h.ID, h.X, y+h.Y, h.W, h.H)
			}
			break
		}
	}
	return p
}

func (m harborModel) newSessionPage() (uiPage, bool) {
	if !m.formActive {
		return uiPage{}, false
	}
	if p, ok := m.connectionSelectorPage(); ok {
		return m.attachNewCatalogEffortHits(p), true
	}
	p := newUIPage(m.width, m.height)
	switch m.screen {
	case "new-recovery":
		setup := "Recovery needs Herdr’s Codex identity hooks in this Profile. Prepare enables hooks; Codex will ask you to trust them."
		if m.selectedClient() == claudeClient {
			setup = claudeSetupDisclosure
			if p, ok := m.profileForBinding(m.draft.Profile); ok && p.Kind == profileIsolated {
				setup = "Prepare updates settings.json and hooks/herdr-agent-state.sh in this Profile. Recovery requires Python 3."
			}
			setup = m.claudeDraftConfigNote() + "\n\n" + setup + " Claude asks for folder trust inside its terminal."
		} else if m.selectedClient() == agyClient {
			setup = "Prepare installs Herdr's hook in shared Antigravity settings, also used outside Harbor. The hook needs Python 3."
		}
		return secondaryDocument(m.width, m.height, "Conversation recovery", "Profile: "+m.profileDisplayLabel(m.draft.Profile)+"\n\n"+setup+"\n\nSkip opens without automatic recovery. No conversation identity will be inferred.\n\nCancel returns to the form without creating a record or terminal.", []uiAction{{ID: "recovery:yes", Label: "Prepare and create", Key: "y"}, {ID: "recovery:skip", Label: "Skip and create", Key: "s"}, {ID: "recovery:esc", Label: "Cancel", Key: "esc"}, {ID: "recovery:?", Label: "Help", Key: "?"}}, m.uiFocus, m.scroll), true
	case "new-directory":
		return m.directoryPage(), true
	case "new-form":
		return m.newFormWorkbenchPage(), true
	case "new-cli":
		p.title("Choose client")
		query := m.input.Value()
		p.search(query, "Filter clients", m.uiFocus == "new-client-search", m.input)
		rows := m.visibleCreationClients()
		count := max(1, p.Height-12)
		cursor := min(max(0, m.clientCursor), max(0, len(rows)-1))
		listItems := make([]uiListItem, len(rows))
		for i, c := range rows {
			kind := c.clientKind()
			label := c.Label
			if label == "" {
				label = clientLabel(kind)
			}
			status := "Native start: unknown · hook only"
			if kind == "codex" {
				status = "Native + Magpie · " + orUnknown(m.environment.CodexVersion)
			} else if kind == claudeClient && m.claudeClientAvailable(c) {
				label = claudeLabel
				status = "Native + Magpie · " + orUnknown(m.environment.ClaudeVersion)
			} else if kind == agyClient && c.nativeExecutableReady() {
				status = "Native only · " + orUnknown(m.environment.AGYVersion)
			} else if c.nativeExecutableReady() {
				status = "Native executable · recovery unverified"
			}
			id := "new-client:" + c.Target
			selected := kind == m.selectedClient()
			listItems[i] = uiListItem{
				ID:    id,
				Icon:  selectorListIcon(selected),
				Label: label,
				Value: status,
				Row:   m.rowStyle(id, i == cursor && m.uiFocus != "new-client-search", selected),
			}
		}
		p.list(uiListSpec{
			Pointer:       m.mousePosition,
			Items:         listItems,
			Height:        count,
			Cursor:        cursor,
			Query:         query,
			EmptyText:     "No matching clients",
			WindowStartFn: m.listWindowStart,
		})
		p.Hint = "↑↓/jk select · / search"
		if m.uiFocus == "new-client-search" {
			p.Hint = "Type to search · ⎋ clear / leave search"
		}
		rows = m.visibleCreationClients()
		if len(rows) > 0 {
			c := rows[min(max(0, m.clientCursor), len(rows)-1)]
			if c.clientKind() == claudeClient && m.claudeClientAvailable(c) {
				for _, line := range strings.Split(ansi.Wrap(claudeClientProfileNote, max(1, p.Width-2), ""), "\n") {
					p.line(paint(fg("muted"), line))
				}
			} else if c.clientKind() == agyClient {
				p.line(paint(fg("muted"), "Native Google / Gemini Enterprise sign-in · shared OS Keychain"))
				p.line(paint(fg("muted"), "Magpie: disabled for Antigravity sessions"))
			} else if c.Target != "codex" {
				p.line(paint(fg("muted"), "Identity: unknown · Recovery: unknown"))
				p.line(paint(fg("muted"), "Magpie: unavailable · isolation unproven"))
			}
		}
		selectAction := uiAction{ID: "new-client-select", Label: "Select", Key: "enter", Primary: true}
		if len(rows) == 0 {
			selectAction.Disabled = "No matching clients; Esc clears search"
		}
		p.shortcuts([]uiAction{
			selectAction,
			{ID: "new-manage-cli", Label: "CLI clients", Key: "c"},
			{ID: "new-back", Label: "Cancel", Key: "esc"},
		}, m.uiFocus)
		if m.notice != "" {
			p.line(cleanUI(m.notice))
		}
	case "new-name":
		p.title("Session name")
		placeholder := "Project and connection (optional)"
		if m.selectedClient() == "codex" {
			placeholder = "First Codex title (optional)"
		} else if m.selectedClient() == agyClient {
			placeholder = "Automatic Antigravity title (optional)"
		}
		for _, line := range strings.Split(textEntry(m.input, m.width, placeholder), "\n") {
			p.line(documentLine(line))
		}
		p.shortcuts([]uiAction{{ID: "new-name-save", Label: "Apply", Key: "enter", Primary: true}, {ID: "new-back", Label: "Cancel", Key: "esc"}}, m.uiFocus)
	case "new-agy-model":
		p.title("New session › Model")
		query := m.input.Value()
		p.search(query, "Filter models", m.uiFocus == "new-agy-model-search", m.input)
		rows := m.visibleAGYModelRows()
		current := ""
		if m.draft.AGYOptions != nil {
			current = m.draft.AGYOptions.Model
		}
		matchedCurrent := current == ""
		for _, candidate := range m.agyModels {
			if candidate.ID == current {
				matchedCurrent = true
				break
			}
		}
		appliedValue := current
		if !matchedCurrent {
			appliedValue = customAGYOption
		}
		cursor := min(max(0, m.agyModelsCursor), max(0, len(rows)-1))
		var focusedFamily *agyModelFamily
		focusedVariantIdx := 0
		if len(rows) > 0 && rows[cursor].Family != nil && len(rows[cursor].Family.Variants) > 1 {
			focusedFamily = rows[cursor].Family
			focusedVariantIdx = m.agyModelVariantIndex(*focusedFamily, current, strings.ToLower(strings.TrimSpace(query)))
		}
		statusNote := ""
		if m.agyModelsLoading {
			if len(m.agyModels) > 0 {
				statusNote = "Refreshing models in background…"
			} else {
				statusNote = "Loading models from agy models… (first load may take ~20s)"
			}
		} else if m.agyModelsNotice != "" {
			statusNote = cleanUI(m.agyModelsNotice)
		}
		extra := 0
		showVariantDetail := p.Width >= 90 && p.Height >= 16
		if focusedFamily != nil {
			if showVariantDetail {
				extra += 3
			} else {
				extra += 1
			}
		}
		if statusNote != "" {
			extra++
		}
		if m.notice != "" {
			extra++
		}
		count := max(1, p.Height-(8+extra))
		listItems := make([]uiListItem, len(rows))
		for i, row := range rows {
			id := "new-agy-model:" + row.Key
			applied := row.Value == appliedValue
			if !applied && row.Family != nil && current != "" {
				for _, v := range row.Family.Variants {
					if v.ID == current {
						applied = true
						break
					}
				}
			}
			listItems[i] = uiListItem{
				ID:    id,
				Icon:  selectorListIcon(applied),
				Label: row.Title,
				Value: row.Note,
				Row:   m.rowStyle(id, i == cursor && m.uiFocus != "new-agy-model-search", applied),
			}
		}
		p.list(uiListSpec{
			Pointer:       m.mousePosition,
			Items:         listItems,
			Height:        count,
			Cursor:        cursor,
			Query:         query,
			EmptyText:     "No matching models.",
			WindowStartFn: m.listWindowStart,
		})
		if focusedFamily != nil {
			if showVariantDetail {
				p.line("")
			}
			bar := buildAGYVariantInlineBar("new-agy-variant", *focusedFamily, focusedVariantIdx, max(1, p.Width-2))
			bar.ShowDetail = uiBoolPtr(showVariantDetail)
			p.inlineChoiceBar(bar)
		}
		if statusNote != "" {
			p.line(paint(fg("muted"), ansi.Truncate(statusNote, max(1, p.Width-2), "…")))
		}
		if focusedFamily != nil {
			kind := strings.ToLower(focusedFamily.VariantKind)
			if kind == "" {
				kind = "variant"
			}
			p.Hint = "↑↓/jk select · ←→/hl " + kind + " · / search"
		} else {
			p.Hint = "↑↓/jk select · / search"
		}
		if m.uiFocus == "new-agy-model-search" {
			p.Hint = "Type to search · ⎋ clear / leave search"
		}
		p.shortcuts([]uiAction{
			{ID: "new-agy-model-select", Label: "Select", Key: "enter", Primary: true},
			{ID: "new-agy-model-refresh", Label: "Refresh", Key: "r"},
			{ID: "new-back", Label: "Cancel", Key: "esc"},
		}, m.uiFocus)
		if m.notice != "" {
			p.line(cleanUI(m.notice))
		}
	case "new-agy-model-custom":
		p.title("New session › Custom model ID")
		for _, line := range strings.Split(textEntry(m.input, m.width, "Model ID, e.g. gemini-4-neon-high · empty = inherited"), "\n") {
			p.line(documentLine(line))
		}
		p.shortcuts([]uiAction{{ID: "new-agy-model-custom-save", Label: "Apply", Key: "enter", Primary: true}, {ID: "new-back", Label: "Cancel", Key: "esc"}}, m.uiFocus)
		if m.notice != "" {
			p.line(cleanUI(m.notice))
		}
	case "new-connection":
		p.title("Connection")
		native := m.formSaved.Connection == "local"
		magpie := m.formSaved.Connection == "magpie"
		if m.selectedClient() == agyClient {
			p.listRow("new-native", selectorMark(native), "Native", "Official Google / Gemini Enterprise sign-in", m.rowStyle("new-native", true, native))
			p.line(paint(fg("muted"), "Magpie routing is disabled for Antigravity CLI sessions."))
			p.Hint = "Enter select Native · Esc back"
		} else {
			p.listRow("new-native", selectorMark(native), "Native", m.selectedClient()+" settings and login", m.rowStyle("new-native", m.connectionCursor == 0, native))
			p.listRow("new-magpie", selectorMark(magpie), "Magpie", "Choose instance and model", m.rowStyle("new-magpie", m.connectionCursor == 1, magpie))
			p.Hint = "↑↓/jk select"
		}
		p.shortcuts([]uiAction{{ID: "new-connection-select", Label: "Select", Key: "enter", Primary: true}, {ID: "new-back", Label: "Cancel", Key: "esc"}}, m.uiFocus)
		if m.notice != "" {
			p.line(cleanUI(m.notice))
		}
	default:
		return uiPage{}, false
	}
	p.PinnedTop = 1
	return p.finish(0), true
}
func (m harborModel) newSessionPageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if _, ok := msg.(appWorkbenchMagpieLoaded); ok {
		return m.newFormWorkbenchInput(msg)
	}
	if m.formActive && m.screen == "new-form" {
		return m.newFormWorkbenchInput(msg)
	}
	if m.formActive && m.screen == "new-recovery" {
		key := ""
		switch v := msg.(type) {
		case tea.KeyPressMsg:
			key = v.String()
		case tea.MouseMsg:
			event := toUIMouseEvent(v)
			if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
				p, _ := m.newSessionPage()
				key = strings.TrimPrefix(p.target(event.X, event.Y), "recovery:")
			}
		default:
			return m, nil, false
		}
		if key == "tab" || key == "shift+tab" {
			return m, nil, true
		}
		if key == "enter" {
			key = "esc"
		}
		if key == "up" || key == "down" {
			if key == "up" {
				m.scroll = max(0, m.scroll-1)
			} else {
				m.scroll++
			}
			return m, nil, true
		}
		if key == "?" {
			n, c := m.Update(uiKey("?"))
			return n, c, true
		}
		if key == "esc" {
			m.screen = "new-form"
			m.formFocus = 0
			m.uiFocus = ""
			m.draft.RecoveryChoice = ""
			return m, nil, true
		}
		if key == "y" || key == "yes" || key == "s" || key == "skip" {
			m.draft.RecoveryChoice = "yes"
			if key == "s" || key == "skip" {
				m.draft.RecoveryChoice = "skip"
			}
			m.screen = "new-form"
			m.formFocus = formCreate
			m.uiFocus = ""
			n, c := m.updateForm(uiKey("enter"))
			return n, c, true
		}
		if key == "pgdown" {
			m.scroll += max(1, m.height/2)
		}
		if key == "pgup" {
			m.scroll = max(0, m.scroll-max(1, m.height/2))
		}
		return m, nil, true
	}

	if m.formActive {
		if m.screen == "new-catalog" {
			if mouse, ok := msg.(tea.MouseMsg); ok {
				event := toUIMouseEvent(mouse)
				if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
					if p, ok := m.newSessionPage(); ok {
						target := p.target(event.X, event.Y)
						if strings.HasPrefix(target, "new-catalog-effort:") {
							rows := m.filteredModels()
							if len(rows) > 0 {
								m.uiFocus = ""
								m.input.Blur()
								m.catalogCursor = min(max(0, m.catalogCursor), len(rows)-1)
								action := strings.TrimPrefix(target, "new-catalog-effort:")
								switch {
								case action == "prev":
									m.cycleFocusedCatalogEffort(-1)
								case action == "next":
									m.cycleFocusedCatalogEffort(1)
								case strings.HasPrefix(action, "seg:"):
									if segIdx, err := strconv.Atoi(strings.TrimPrefix(action, "seg:")); err == nil {
										focusedModel := rows[m.catalogCursor]
										efforts := m.catalogModelEfforts(focusedModel)
										values := append([]string{""}, efforts...)
										if segIdx >= 0 && segIdx < len(values) {
											if m.catalogEfforts == nil {
												m.catalogEfforts = map[string]string{}
											}
											m.catalogEfforts[focusedModel.ID] = values[segIdx]
										}
									}
								}
							}
						}
						return m, nil, true
					}
				}
			}
		}
		if n, c, ok := m.connectionSelectorInput(msg); ok {
			return n, c, true
		}
	}
	if m.screen == "new-directory" {
		return m.directoryPageInput(msg)
	}
	p, ok := m.newSessionPage()
	if !ok {
		return m, nil, false
	}
	activate := func(id string) (tea.Model, tea.Cmd, bool) {
		switch {
		case strings.HasPrefix(id, "new-field:"):
			for i, label := range formLabels {
				if id == "new-field:"+label && m.formFocus != i {
					m.formFocus = i
					return m, nil, true
				}
			}
			next, cmd := m.updateForm(uiKey("enter"))
			n := next.(harborModel)
			if n.screen == "new-cli" {
				n.uiFocus = ""
				n.clientCursor = 0
				n.input.SetValue("")
			}
			return n, cmd, true
		case strings.HasPrefix(id, "new-client:"):
			for i, c := range m.visibleCreationClients() {
				if id == "new-client:"+c.Target {
					if m.clientCursor == i && m.uiFocus != "new-client-search" {
						return activateClient(m, c)
					}
					m.pinList(p.ListStart)
					m.clientCursor = i
					m.uiFocus = ""
					m.input.Blur()
					break
				}
			}
			return m, nil, true
		case id == "search":
			if m.screen == "new-agy-model" {
				m.uiFocus = "new-agy-model-search"
			} else {
				m.uiFocus = "new-client-search"
			}
			m.input.Focus()
			return m, nil, true
		case strings.HasPrefix(id, "new-agy-model:"):
			targetKey := strings.TrimPrefix(id, "new-agy-model:")
			for i, row := range m.visibleAGYModelRows() {
				if row.Key == targetKey {
					if m.agyModelsCursor == i && m.uiFocus != "new-agy-model-search" {
						if row.Value == customAGYOption {
							m.screen = "new-agy-model-custom"
							m.uiFocus = ""
							m.notice = ""
							cur := ""
							if m.draft.AGYOptions != nil {
								cur = m.draft.AGYOptions.Model
							}
							m.input.SetValue(cur)
							m.input.CursorEnd()
							return m, m.input.Focus(), true
						}
						next, cmd := m.applyDraftAGYModel(row.Value)
						return next, cmd, true
					}
					m.pinList(p.ListStart)
					m.agyModelsCursor = i
					m.uiFocus = ""
					m.input.Blur()
					break
				}
			}
			return m, nil, true
		case strings.HasPrefix(id, "new-agy-variant:"):
			rows := m.visibleAGYModelRows()
			if len(rows) > 0 {
				m.uiFocus = ""
				m.input.Blur()
				m.agyModelsCursor = min(max(0, m.agyModelsCursor), len(rows)-1)
				action := strings.TrimPrefix(id, "new-agy-variant:")
				switch {
				case action == "prev":
					m.cycleFocusedAGYModelVariant(-1)
				case action == "next":
					m.cycleFocusedAGYModelVariant(1)
				case strings.HasPrefix(action, "seg:"):
					if segIdx, err := strconv.Atoi(strings.TrimPrefix(action, "seg:")); err == nil {
						row := rows[m.agyModelsCursor]
						if row.Family != nil && segIdx >= 0 && segIdx < len(row.Family.Variants) {
							if m.agyModelVariants == nil {
								m.agyModelVariants = map[string]int{}
							}
							m.agyModelVariants[row.Family.Key] = segIdx
						}
					}
				}
			}
			return m, nil, true
		case id == "new-agy-model-select":
			rows := m.visibleAGYModelRows()
			if m.agyModelsCursor < 0 || m.agyModelsCursor >= len(rows) {
				return m, nil, true
			}
			row := rows[m.agyModelsCursor]
			if row.Value == customAGYOption {
				m.screen = "new-agy-model-custom"
				m.uiFocus = ""
				m.notice = ""
				cur := ""
				if m.draft.AGYOptions != nil {
					cur = m.draft.AGYOptions.Model
				}
				m.input.SetValue(cur)
				m.input.CursorEnd()
				return m, m.input.Focus(), true
			}
			next, cmd := m.applyDraftAGYModel(row.Value)
			return next, cmd, true
		case id == "new-agy-model-refresh":
			cmd := m.prefetchAGYModels(true)
			return m, cmd, true
		case id == "new-agy-model-custom-save":
			next, cmd := m.updateForm(uiKey("enter"))
			return next, cmd, true
		case id == "new-manage-cli":
			return m.openCLIFromNewForm()
		case id == "new-client-select":
			rows := m.visibleCreationClients()
			if m.clientCursor < 0 || m.clientCursor >= len(rows) {
				m.notice = ""
				return m, nil, true
			}
			return activateClient(m, rows[m.clientCursor])
		case id == "new-native" || id == "new-magpie":
			index := 0
			if id == "new-magpie" {
				index = 1
			}
			if m.connectionCursor != index {
				m.connectionCursor = index
				return m, nil, true
			}
		case id == "new-details":
			n, c := m.update(uiKey("!"))
			return n, c, true
		case id == "new-create":
			m.formFocus = formCreate
		case id == "new-cancel":
			m.formFocus = formCancel
		case id == "new-back":
			n, c := m.updateForm(uiKey("esc"))
			return n, c, true
		case id == "new-name-save" || id == "new-connection-select":
		default:
			return m, nil, true
		}
		n, c := m.updateForm(uiKey("enter"))
		return n, c, true
	}
	if mouse, ok := msg.(tea.MouseMsg); ok {
		event := toUIMouseEvent(mouse)
		if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
			return activate(p.target(event.X, event.Y))
		}
		return m, nil, true
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil, false
	}
	if m.screen == "new-form" && key.String() == "ctrl+s" {
		return activate("new-create")
	}
	if m.screen == "new-cli" {
		k := key.String()
		if m.uiFocus == "new-client-search" {
			if k == "esc" && m.input.Value() != "" {
				m.input.SetValue("")
				m.clientCursor = 0
				return m, nil, true
			}
			if k == "esc" || k == "enter" {
				m.uiFocus = ""
				m.clientCursor = 0
				return m, nil, true
			}
			var c tea.Cmd
			m.input, c = m.input.Update(key)
			m.clientCursor = 0
			return m, c, true
		}
		switch k {
		case "/":
			return activate("search")
		case "c":
			return activate("new-manage-cli")
		case "down", "j":
			m.clientCursor = min(max(0, len(m.visibleCreationClients())-1), m.clientCursor+1)
		case "up", "k":
			m.clientCursor = max(0, m.clientCursor-1)
		case "enter":
			return activate("new-client-select")
		case "esc":
			return activate("new-back")
		}
		return m, nil, true
	}
	if m.screen == "new-agy-model" {
		k := key.String()
		if m.uiFocus == "new-agy-model-search" {
			if k == "esc" && m.input.Value() != "" {
				m.input.SetValue("")
				m.agyModelsCursor = 0
				return m, nil, true
			}
			if k == "esc" || k == "enter" {
				m.uiFocus = ""
				m.agyModelsCursor = 0
				return m, nil, true
			}
			var c tea.Cmd
			m.input, c = m.input.Update(key)
			m.agyModelsCursor = 0
			return m, c, true
		}
		switch k {
		case "/":
			return activate("search")
		case "r":
			return activate("new-agy-model-refresh")
		case "left", "h":
			m.cycleFocusedAGYModelVariant(-1)
		case "right", "l":
			m.cycleFocusedAGYModelVariant(1)
		case "down", "j":
			m.agyModelsCursor = min(max(0, len(m.visibleAGYModelRows())-1), m.agyModelsCursor+1)
		case "up", "k":
			m.agyModelsCursor = max(0, m.agyModelsCursor-1)
		case "enter":
			return activate("new-agy-model-select")
		case "esc":
			return activate("new-back")
		}
		return m, nil, true
	}
	if (key.String() == "?" || key.String() == "!") && m.screen != "new-name" && m.screen != "new-agy-model-custom" {
		n, c := m.update(key)
		return n, c, true
	}
	n, c := m.updateForm(key)
	return n, c, true
}

func (m harborModel) switchDraftClaudeProfile(target *profile) (tea.Model, tea.Cmd, bool) {
	var binding profileBinding
	var profiles []profile
	return m.serviceTask(func() error {
		var err error
		if target != nil {
			binding, err = claudeDraftBinding(*target)
		} else {
			binding, profiles, err = newSessionClaudeProfile(m.service, m.draft.Profile, m.activeProfile)
		}
		if err == nil && binding.EnvironmentID != "" {
			_, err = m.service.ResolveProfileClient(profileClientRequest{Binding: binding})
		}
		return err
	}, func(n *harborModel, err error) tea.Cmd {
		if err != nil {
			n.notice = err.Error()
			return nil
		}
		if n.draft.Profile != nil && n.draft.Profile.Client == "codex" {
			n.formCodexProfile = n.draft.Profile
		}
		if profiles != nil {
			n.profiles = profiles
		}
		keepConnection := n.selectedClient() == claudeClient
		n.setDraftClient(claudeClient)
		n.setDraftProfile(&binding)
		if !keepConnection {
			n.draft.Connection = "local"
			n.draft.Instance, n.draft.Model = "", ""
		}
		n.draft.CodexConnection = ""
		n.draft.ResponsesFormat, n.draft.ResponsesLiteModel = "", ""
		n.screen, n.formPane, n.formDrawerMode, n.uiFocus, n.notice = "new-form", "left", "", "", ""
		n.ensureValidFormFocus()
		return n.prefetchWorkbenchMagpie()
	})
}

func activateClient(m harborModel, c clientCapability) (tea.Model, tea.Cmd, bool) {
	kind := c.clientKind()
	if kind != "codex" && !c.nativeExecutableReady() && !(kind == claudeClient && m.claudeClientAvailable(c)) {
		m.notice = "Hook integration only; upstream native startup is unverified."
		return m, nil, true
	}
	if kind == claudeClient {
		return m.switchDraftClaudeProfile(nil)
	}
	if kind == agyClient {
		var prevNonAGY *profileBinding
		if m.draft.Profile != nil && m.draft.Profile.Client == "codex" {
			copyBinding := *m.draft.Profile
			prevNonAGY = &copyBinding
		}
		var binding profileBinding
		var refreshedProfiles []profile
		var agyEnv appEnvironment
		var hasAGYEnv bool
		return m.serviceTask(func() error {
			if ensurer, ok := m.service.(interface {
				EnsureAGYProfileBinding() (profileBinding, error)
			}); ok {
				var err error
				binding, err = ensurer.EnsureAGYProfileBinding()
				if err == nil {
					refreshedProfiles, _ = m.service.Profiles()
					if env, envErr := m.service.ProfileEnvironment(binding); envErr == nil {
						agyEnv = env
						hasAGYEnv = true
					}
				}
				return err
			}
			if m.draft.Profile != nil {
				binding = *m.draft.Profile
				binding.Client = agyClient
				return nil
			}
			return ErrProfileUnsupported
		}, func(n *harborModel, err error) tea.Cmd {
			if err != nil {
				n.notice = err.Error()
				return nil
			}
			if prevNonAGY != nil {
				n.formCodexProfile = prevNonAGY
			}
			if len(refreshedProfiles) > 0 {
				n.profiles = refreshedProfiles
			}
			if hasAGYEnv {
				n.environment.AGYOptions = agyEnv.AGYOptions
				if agyEnv.AGYVersion != "" {
					n.environment.AGYVersion = agyEnv.AGYVersion
				}
			}
			n.setDraftProfile(&binding)
			n.draft.Connection = "local"
			n.draft.Instance, n.draft.Model = "", ""
			n.draft.ResponsesFormat, n.draft.ResponsesLiteModel = "", ""
			n.setDraftClient(agyClient)
			n.draft.AGYOptions = n.environment.AGYOptions.saved()
			n.screen = "new-form"
			n.formPane = "left"
			n.formDrawerMode = ""
			n.ensureValidFormFocus()
			n.uiFocus = ""
			n.notice = ""
			return n.prefetchAGYModels(false)
		})
	}
	if kind != "codex" && m.draft.Connection == "magpie" {
		m.notice = "Choose Native before selecting this client; Magpie isolation is unverified."
		return m, nil, true
	}
	if m.draft.Profile != nil {
		binding := *m.draft.Profile
		fromDedicatedNative := binding.Client == agyClient || binding.Client == claudeClient
		needCodexProfile := false
		if kind == "codex" && fromDedicatedNative {
			switch {
			case m.formCodexProfile != nil && m.formCodexProfile.Client == "codex":
				binding = *m.formCodexProfile
			case m.activeProfile != nil && m.activeProfile.Client == "codex":
				binding = *m.activeProfile
			default:
				foundCodex := false
				for _, p := range m.profiles {
					if codexBinding, err := bindingOf(p, "codex"); err == nil {
						binding = codexBinding
						foundCodex = true
						break
					}
				}
				if !foundCodex {
					needCodexProfile = true
				}
			}
		} else if fromDedicatedNative {
			var neutralBinding profileBinding
			for _, p := range m.profiles {
				if p.Kind != profileExisting {
					continue
				}
				candidate, err := bindingOf(p, kind)
				if err != nil {
					continue
				}
				if neutralBinding.ProfileID == "" {
					neutralBinding = candidate
				}
				if m.formCodexProfile != nil {
					if codex, err := bindingOf(p, "codex"); err == nil && codex == *m.formCodexProfile {
						neutralBinding = candidate
						break
					}
				}
				if binding.Client == claudeClient && m.activeProfile != nil && p.ID == m.activeProfile.ProfileID {
					neutralBinding = candidate
				}
			}
			if neutralBinding.ProfileID == "" {
				m.notice = "Register or select a compatible Existing environment for " + clientLabel(kind) + "."
				return m, nil, true
			}
			binding = neutralBinding
		}
		var environment profileClientEnvironment
		var profileEnv appEnvironment
		var hasProfileEnv bool
		var refreshedProfiles []profile
		return m.serviceTask(func() error {
			var err error
			if needCodexProfile {
				ensurer, ok := m.service.(interface {
					EnsureCodexProfileBinding() (profileBinding, error)
				})
				if !ok {
					return ErrProfileUnsupported
				}
				binding, err = ensurer.EnsureCodexProfileBinding()
				if err != nil {
					return err
				}
				if list, listErr := m.service.Profiles(); listErr == nil {
					refreshedProfiles = list
				}
			}
			if kind == "codex" && (binding.Client == agyClient || binding.Client == claudeClient) {
				return ErrProfileUnsupported
			}
			environment, err = m.service.ResolveProfileClient(profileClientRequest{Binding: binding})
			if err != nil {
				return err
			}
			if kind == "codex" && fromDedicatedNative {
				if env, envErr := m.service.ProfileEnvironment(binding); envErr == nil {
					profileEnv = env
					hasProfileEnv = true
				}
			}
			return nil
		}, func(n *harborModel, err error) tea.Cmd {
			if err != nil {
				n.notice = err.Error()
				return nil
			}
			if environment.Kind == profileIsolated && kind != "codex" {
				n.notice = "This client requires an explicitly selected existing environment; isolated support is available for Codex."
				return nil
			}
			if len(refreshedProfiles) > 0 {
				n.profiles = refreshedProfiles
			}
			binding.Client = kind
			if hasProfileEnv {
				n.environment = profileEnv
			}
			if kind == "codex" {
				savedBinding := binding
				n.formCodexProfile = &savedBinding
			}
			n.setDraftProfile(&binding)
			n.setDraftClient(kind)
			if kind == "codex" && fromDedicatedNative {
				n.draft.CodexOptions = n.environment.CodexOptions.saved()
				if n.draft.Connection != "magpie" {
					n.draft.Instance, n.draft.Model = n.environment.LastMagpieInstance, n.environment.LastMagpieModel
				}
			}
			n.screen = "new-form"
			n.formPane = "left"
			n.formDrawerMode = ""
			n.ensureValidFormFocus()
			n.uiFocus = ""
			n.notice = ""
			if n.newSessionUsesMagpie() && len(n.models) == 0 {
				return n.prefetchWorkbenchMagpie()
			}
			return nil
		})
	}
	m.setDraftClient(kind)
	m.screen = "new-form"
	m.formFocus = 0
	m.uiFocus = ""
	m.notice = ""
	return m, nil, true
}
