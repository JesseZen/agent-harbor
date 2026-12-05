package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const agyOptionsScreen = "agy-options"

const (
	agyOptionModel = iota
	agyOptionEffort
	agyOptionMode
	agyOptionPermissions
	agyOptionSandbox
	agyOptionAutoCompact
	agyOptionAdditionalDirs
	agyOptionStatusLine
)

var agyOptionLabels = []string{"Model", "Effort", "Mode", "Permissions", "Sandbox", "Auto compact", "Additional dirs", "Status line"}

const customAGYOption = "Custom…"

type agyOptionEditor struct {
	value          agyOptions
	initial        agyOptions
	field          int
	mode           string
	cursor         int
	dirCursor      int
	directoryDraft []string
	modelsRequest  *agyModelsRequest
	models         *agyModelsLoaded
	returnScroll   int
	returnScreen   string
	session        *sessionView
	binding        *profileBinding
	project        string
}

func cloneAGYOptions(o agyOptions) agyOptions {
	cp := o
	if len(o.AdditionalDirs) > 0 {
		cp.AdditionalDirs = slices.Clone(o.AdditionalDirs)
	}
	return cp
}

func (editor agyOptionEditor) fieldModified(field int) bool {
	switch field {
	case agyOptionModel:
		return editor.value.Model != editor.initial.Model
	case agyOptionEffort:
		if _, embCur := agyModelEmbeddedEffort(editor.value.Model); embCur != "" {
			_, embInit := agyModelEmbeddedEffort(editor.initial.Model)
			return editor.value.Model != editor.initial.Model || embCur != embInit
		}
		return editor.value.Effort != editor.initial.Effort
	case agyOptionMode:
		return editor.value.Mode != editor.initial.Mode
	case agyOptionPermissions:
		return editor.value.SkipPermissions != editor.initial.SkipPermissions
	case agyOptionSandbox:
		return editor.value.Sandbox != editor.initial.Sandbox
	case agyOptionAutoCompact:
		return editor.value.AutoCompact != editor.initial.AutoCompact
	case agyOptionAdditionalDirs:
		return !slices.Equal(editor.value.AdditionalDirs, editor.initial.AdditionalDirs)
	case agyOptionStatusLine:
		return editor.value.StatusLine != editor.initial.StatusLine
	}
	return false
}

func (editor agyOptionEditor) fieldApplied(field int) bool {
	switch field {
	case agyOptionModel:
		return editor.value.Model != ""
	case agyOptionEffort:
		if _, embedded := agyModelEmbeddedEffort(editor.value.Model); embedded != "" {
			return true
		}
		return editor.value.Effort != ""
	case agyOptionMode:
		return editor.value.Mode != ""
	case agyOptionPermissions:
		return editor.value.SkipPermissions
	case agyOptionSandbox:
		return editor.value.Sandbox
	case agyOptionAutoCompact:
		return editor.value.AutoCompact != ""
	case agyOptionAdditionalDirs:
		return len(editor.value.AdditionalDirs) > 0
	case agyOptionStatusLine:
		return editor.value.StatusLine == "harbor"
	}
	return false
}

type agyModelsRequest struct {
	binding    profileBinding
	project    string
	refresh    bool
	background bool
}

type agyModelsLoaded struct {
	request *agyModelsRequest
	choices agyModelChoices
	err     error
}

type agyOptionService interface {
	RememberAGYOptions(profileBinding, agyOptions) error
	AGYModelChoices(profileBinding, string) (agyModelChoices, error)
	SaveSessionAGYOptions(sessionView, agyOptions) error
}

type agyOptionRefreshService interface {
	RefreshAGYModelChoices(profileBinding, string) (agyModelChoices, error)
}

func (o agyOptions) displayField(field int) string {
	switch field {
	case agyOptionModel:
		if o.Model == "" {
			return "Inherited"
		}
		return cleanUI(o.Model)
	case agyOptionEffort:
		if o.Effort == "" {
			return "Inherited"
		}
		return o.Effort
	case agyOptionMode:
		return agyOptionModeLabel(o.Mode)
	case agyOptionPermissions:
		return agyOptionPermissionsLabel(o.SkipPermissions)
	case agyOptionSandbox:
		return agyOptionSandboxLabel(o.Sandbox)
	case agyOptionAutoCompact:
		if o.AutoCompact == "" {
			return "Inherited"
		}
		return cleanUI(o.AutoCompact)
	case agyOptionAdditionalDirs:
		if len(o.AdditionalDirs) == 1 {
			return cleanUI(o.AdditionalDirs[0])
		}
		if len(o.AdditionalDirs) > 1 {
			return fmt.Sprintf("%d extra directories", len(o.AdditionalDirs))
		}
	case agyOptionStatusLine:
		return codexStatusLineLabel(o.StatusLine)
	}
	return "Inherited"
}

func (editor agyOptionEditor) availableModels() []agyModelCandidate {
	if editor.models == nil {
		return nil
	}
	return editor.models.choices.Models
}

// modelEffortVariants inspects the currently selected model. When the model ID
// already embeds an effort suffix (e.g. "gemini-4-neon-high"), it returns the
// base prefix, embedded effort, and sibling effort variants from `agy models`.
func (editor agyOptionEditor) modelEffortVariants() (base, embedded string, variants map[string]string, order []string) {
	base, embedded = agyModelEmbeddedEffort(editor.value.Model)
	if embedded == "" {
		return "", "", nil, nil
	}
	variants = map[string]string{embedded: editor.value.Model}
	for _, candidate := range editor.availableModels() {
		candBase, candEffort := agyModelEmbeddedEffort(candidate.ID)
		if candEffort != "" && strings.EqualFold(candBase, base) {
			if _, exists := variants[candEffort]; !exists {
				variants[candEffort] = candidate.ID
			}
		}
	}
	for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
		if _, ok := variants[level]; ok {
			order = append(order, level)
		}
	}
	return base, embedded, variants, order
}

func (editor agyOptionEditor) displayField(field int) string {
	if field == agyOptionEffort {
		if _, embedded, _, order := editor.modelEffortVariants(); embedded != "" {
			if len(order) > 1 {
				return embedded + " (variant)"
			}
			return "Fixed (" + embedded + ")"
		}
	}
	if field == agyOptionModel && editor.value.Model != "" {
		for _, candidate := range editor.availableModels() {
			if candidate.ID == editor.value.Model && candidate.DisplayName != "" {
				return cleanUI(candidate.DisplayName)
			}
		}
	}
	return editor.value.displayField(field)
}

func (editor agyOptionEditor) title() string {
	switch editor.returnScreen {
	case "detail":
		return "Session details › Antigravity options"
	case "sessions":
		return "Sessions › Antigravity options"
	default:
		return "New session › Options"
	}
}

func (editor agyOptionEditor) isRunningSession() bool {
	return editor.session != nil && isSessionObservedRunning(*editor.session)
}

func (editor agyOptionEditor) fields() []int {
	if editor.returnScreen == "new-form" {
		return []int{agyOptionMode, agyOptionPermissions, agyOptionEffort, agyOptionSandbox, agyOptionAutoCompact, agyOptionAdditionalDirs, agyOptionStatusLine}
	}
	return []int{agyOptionModel, agyOptionEffort, agyOptionMode, agyOptionPermissions, agyOptionSandbox, agyOptionAutoCompact, agyOptionAdditionalDirs, agyOptionStatusLine}
}

func (editor agyOptionEditor) currentChoice() string {
	switch editor.field {
	case agyOptionModel:
		return editor.value.Model
	case agyOptionEffort:
		if _, embedded, _, _ := editor.modelEffortVariants(); embedded != "" {
			return embedded
		}
		return editor.value.Effort
	case agyOptionMode:
		return editor.value.Mode
	case agyOptionPermissions:
		if editor.value.SkipPermissions {
			return "skip"
		}
		return ""
	case agyOptionSandbox:
		if editor.value.Sandbox {
			return "on"
		}
		return ""
	case agyOptionAutoCompact:
		return editor.value.AutoCompact
	case agyOptionStatusLine:
		return editor.value.StatusLine
	}
	return ""
}

func (editor agyOptionEditor) quickChoicesFor(field int) []string {
	switch field {
	case agyOptionModel:
		if models := editor.availableModels(); len(models) > 0 {
			out := make([]string, 0, len(models)+1)
			out = append(out, "")
			for _, candidate := range models {
				out = append(out, candidate.ID)
			}
			return out
		}
	case agyOptionEffort:
		if _, embedded, _, order := editor.modelEffortVariants(); embedded != "" {
			return order
		}
		return agyEfforts
	case agyOptionMode:
		return agyModes
	case agyOptionPermissions:
		return []string{"", "skip"}
	case agyOptionSandbox:
		return []string{"", "on"}
	case agyOptionAutoCompact:
		return agyAutoCompactPresets
	case agyOptionStatusLine:
		return agyStatusLineModes
	}
	return nil
}

func (editor agyOptionEditor) quickChoices() []string {
	return editor.quickChoicesFor(editor.field)
}

func (editor agyOptionEditor) fieldChoices() []string {
	switch editor.field {
	case agyOptionModel:
		out := []string{""}
		for _, candidate := range editor.availableModels() {
			out = append(out, candidate.ID)
		}
		return append(out, customAGYOption)
	case agyOptionAutoCompact:
		return append(slices.Clone(agyAutoCompactPresets), customAGYOption)
	default:
		return editor.quickChoices()
	}
}

func (editor agyOptionEditor) selectedChoice(choices []string) string {
	choice := editor.currentChoice()
	if !slices.Contains(choices, choice) && slices.Contains(choices, customAGYOption) {
		return customAGYOption
	}
	return choice
}

func (editor *agyOptionEditor) setModel(model string) {
	editor.value.Model = model
	if _, embedded := agyModelEmbeddedEffort(model); embedded != "" {
		editor.value.Effort = ""
	}
}

func (editor *agyOptionEditor) selectChoice(value string) {
	switch editor.field {
	case agyOptionModel:
		editor.setModel(value)
	case agyOptionEffort:
		if _, embedded, variants, _ := editor.modelEffortVariants(); embedded != "" {
			if targetModel, ok := variants[value]; ok {
				editor.value.Model = targetModel
				editor.value.Effort = ""
			}
			return
		}
		editor.value.Effort = value
	case agyOptionMode:
		editor.value.Mode = value
	case agyOptionPermissions:
		editor.value.SkipPermissions = value == "skip"
	case agyOptionSandbox:
		editor.value.Sandbox = value == "on"
	case agyOptionAutoCompact:
		editor.value.AutoCompact = normalizeAGYAutoCompact(value)
	case agyOptionStatusLine:
		editor.value.StatusLine = value
	}
}

func (editor *agyOptionEditor) cycleChoice(direction int) {
	choices := editor.quickChoices()
	if len(choices) <= 1 {
		return
	}
	current := editor.currentChoice()
	index := slices.Index(choices, current)
	if index < 0 {
		index = 0
		if direction > 0 {
			index = len(choices) - 1
		}
	}
	editor.selectChoice(choices[(index+direction+len(choices))%len(choices)])
}

func (editor *agyOptionEditor) openChoices() {
	choices := editor.fieldChoices()
	editor.mode = "choose"
	editor.cursor = max(0, slices.Index(choices, editor.selectedChoice(choices)))
}

func agyOptionDescription(field int, choice string) string {
	switch field {
	case agyOptionModel:
		if choice == customAGYOption {
			return "Enter an Antigravity model ID to pass via --model, or leave empty to inherit."
		}
		if choice != "" {
			return "Passes --model " + cleanUI(choice) + " for this session without editing settings.json."
		}
		return "Model for this Antigravity session (--model). Inherited uses Antigravity settings."
	case agyOptionEffort:
		if choice != "" {
			return "Passes --effort " + choice + " for this session. Higher levels can take longer and use more tokens."
		}
		return "Reasoning effort for this session (--effort). Inherited uses Antigravity settings."
	case agyOptionMode:
		switch choice {
		case "accept-edits":
			return "Auto-accepts workspace file edits while still prompting for commands and other actions (--mode accept-edits)."
		case "auto":
			return "Approves file edits and safe commands; still asks on irreversible or out-of-sandbox actions (--mode auto)."
		case "plan":
			return "Read-only analysis and planning before making edits (--mode plan)."
		default:
			return "Agent execution mode (--mode). Inherited uses Antigravity's setting (default is Auto in agy 1.5.18+)."
		}
	case agyOptionPermissions:
		if choice == "skip" {
			return "Auto-approves tool permission requests without prompting (--dangerously-skip-permissions). High risk: system denylist and /plan review still apply."
		}
		return "Tool permission prompts. Inherited uses Antigravity's normal approval rules."
	case agyOptionSandbox:
		if choice == "on" {
			return "Forces terminal sandbox restrictions on for this session (--sandbox)."
		}
		return "Terminal sandbox override (--sandbox). Inherited uses Antigravity settings."
	case agyOptionAutoCompact:
		if choice == customAGYOption {
			return "Enter a token count (700000), K/M shorthand (800K, 0.5M), or percentage (1%–100%) for AGY_CLI_AUTO_COMPACT_OVERRIDE, or leave empty to inherit."
		}
		if choice != "" {
			return "Sets AGY_CLI_AUTO_COMPACT_OVERRIDE=" + cleanUI(choice) + " for this session only. Visible in /context and /model; never edits settings.json."
		}
		return "Auto-compaction threshold (AGY_CLI_AUTO_COMPACT_OVERRIDE). Inherited uses Antigravity's server default."
	case agyOptionStatusLine:
		if choice == "harbor" {
			return "Render Harbor's single-stream Antigravity-native status line with path, title, context, session cache, and quota."
		}
		return "Keep Antigravity's built-in status line (or your configured statusLine script) while passively recording telemetry."
	default:
		return "Extra workspace directories passed via repeatable --add-dir flags (session only, never remembered across projects)."
	}
}

func (m *harborModel) openAGYOptions(editor agyOptionEditor) tea.Cmd {
	editor.returnScroll = m.scroll
	fields := editor.fields()
	if !slices.Contains(fields, editor.field) && len(fields) > 0 {
		editor.field = fields[0]
	}
	if m.agyModelsLoaded && len(m.agyModels) > 0 {
		editor.models = &agyModelsLoaded{choices: agyModelChoices{Models: m.agyModels, Notice: m.agyModelsNotice}}
	}
	editor.initial = cloneAGYOptions(editor.value)
	m.agyEditor = editor
	m.screen, m.scroll, m.uiFocus, m.notice = agyOptionsScreen, 0, "", ""
	if editor.models != nil {
		return nil
	}
	return m.requestAGYModels(false)
}

func (m harborModel) agyEditorText() bool {
	return m.screen == agyOptionsScreen && (m.agyEditor.mode == "model" || m.agyEditor.mode == "compact" || m.agyEditor.mode == "path")
}

func (m *harborModel) agyOptionText(mode, text string) tea.Cmd {
	m.agyEditor.mode = mode
	m.input.SetValue(text)
	m.input.CursorEnd()
	return m.input.Focus()
}

func (m *harborModel) agyModelsTarget() (profileBinding, string, bool) {
	editor := m.agyEditor
	var binding profileBinding
	project := m.draft.Directory
	if editor.binding != nil {
		binding = *editor.binding
		if editor.project != "" {
			project = editor.project
		}
	} else if editor.session != nil && editor.session.Profile != nil {
		binding = *editor.session.Profile
		if editor.session.WorkingDirectory != "" {
			project = editor.session.WorkingDirectory
		}
	} else if m.draft.Profile != nil {
		binding = *m.draft.Profile
	}
	if binding.Client != agyClient {
		return profileBinding{}, "", false
	}
	return binding, project, true
}

func (m *harborModel) startAGYModelsRequest(forceRefresh, background bool) tea.Cmd {
	service, ok := m.service.(agyOptionService)
	if !ok {
		if !background {
			m.agyModelsLoaded = true
			m.agyModelsNotice = "Model list unavailable; Inherited or Custom model ID is available."
		}
		return nil
	}
	binding, project, ok := m.agyModelsTarget()
	if !ok {
		if !background {
			m.agyModelsLoaded = true
			m.agyModelsNotice = "Antigravity Profile unavailable; Inherited or Custom model ID is available."
		}
		return nil
	}
	request := &agyModelsRequest{binding: binding, project: project, refresh: forceRefresh, background: background}
	m.agyModelsReq = request
	m.agyModelsLoading = true
	if !background {
		m.agyModelsNotice = ""
	}
	if m.screen == agyOptionsScreen {
		m.agyEditor.modelsRequest = request
	}
	return func() tea.Msg {
		var choices agyModelChoices
		var err error
		if forceRefresh {
			if refresher, ok := service.(agyOptionRefreshService); ok {
				choices, err = refresher.RefreshAGYModelChoices(request.binding, request.project)
				return agyModelsLoaded{request: request, choices: choices, err: err}
			}
		}
		choices, err = service.AGYModelChoices(request.binding, request.project)
		return agyModelsLoaded{request: request, choices: choices, err: err}
	}
}

func (m *harborModel) prefetchAGYModels(forceRefresh bool) tea.Cmd {
	if !forceRefresh && (m.agyModelsLoading || (m.agyModelsLoaded && len(m.agyModels) > 0)) {
		return nil
	}
	return m.startAGYModelsRequest(forceRefresh, false)
}

func (m *harborModel) requestAGYModels(forceRefresh bool) tea.Cmd {
	editor := &m.agyEditor
	if !forceRefresh && (editor.modelsRequest != nil || editor.models != nil) {
		return nil
	}
	service, ok := m.service.(agyOptionService)
	if !ok {
		editor.models = &agyModelsLoaded{choices: agyModelChoices{Notice: "Model list unavailable; Inherited or Custom model ID is available."}}
		return nil
	}
	binding, project, ok := m.agyModelsTarget()
	if !ok {
		editor.models = &agyModelsLoaded{choices: agyModelChoices{Notice: "Antigravity Profile unavailable; Inherited or Custom model ID is available."}}
		return nil
	}
	request := &agyModelsRequest{binding: binding, project: project, refresh: forceRefresh}
	editor.modelsRequest = request
	m.agyModelsReq = request
	m.agyModelsLoading = true
	return func() tea.Msg {
		var choices agyModelChoices
		var err error
		if forceRefresh {
			if refresher, ok := service.(agyOptionRefreshService); ok {
				choices, err = refresher.RefreshAGYModelChoices(request.binding, request.project)
				return agyModelsLoaded{request: request, choices: choices, err: err}
			}
		}
		choices, err = service.AGYModelChoices(request.binding, request.project)
		return agyModelsLoaded{request: request, choices: choices, err: err}
	}
}

func (m harborModel) agyModelDisplayLabel(modelID string) string {
	if modelID == "" {
		return "Inherited · Antigravity default"
	}
	for _, candidate := range m.agyModels {
		if candidate.ID == modelID && candidate.DisplayName != "" {
			return cleanUI(candidate.DisplayName)
		}
	}
	return cleanUI(modelID)
}

func (m harborModel) applyDraftAGYModel(modelID string) (tea.Model, tea.Cmd) {
	opts := agyOptionsValue(m.draft.AGYOptions)
	opts.Model = modelID
	if _, embedded := agyModelEmbeddedEffort(modelID); embedded != "" {
		opts.Effort = ""
	}
	if err := opts.validate(agyClient, false); err != nil {
		m.notice = err.Error()
		return m, nil
	}
	m.draft.AGYOptions = opts.saved()
	m.environment.AGYOptions = agyOptionsValue(opts.remembered())
	m.draft.RecoveryChoice = ""
	m.screen = "new-form"
	m.formFocus = formModel
	m.uiFocus = ""
	m.notice = ""
	m.input.Blur()
	if service, ok := m.service.(agyOptionService); ok && m.draft.Profile != nil {
		binding := *m.draft.Profile
		remember := agyOptionsValue(opts.remembered())
		return m, func() tea.Msg {
			_ = service.RememberAGYOptions(binding, remember)
			return nil
		}
	}
	return m, nil
}

func (m harborModel) agyOptionsInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	editor := &m.agyEditor
	if loaded, ok := msg.(agyModelsLoaded); ok {
		var followUp tea.Cmd
		if loaded.request == m.agyModelsReq {
			m.agyModelsLoading = false
			m.agyModelsLoaded = true
			if loaded.err != nil {
				if len(m.agyModels) == 0 || !loaded.request.background {
					m.agyModelsNotice = loaded.err.Error() + "; Inherited or Custom model ID is available."
				}
			} else if len(loaded.choices.Models) > 0 {
				m.agyModels = loaded.choices.Models
				m.agyModelsNotice = loaded.choices.Notice
			} else if len(m.agyModels) == 0 || !loaded.request.background {
				m.agyModelsNotice = loaded.choices.Notice
			}
			if m.screen == "new-agy-model" || m.screen == "new-form" {
				m.syncAGYModelPickerCursor()
			}
			// Stale-while-revalidate: cached list is already displayed; silently refresh in background.
			if loaded.err == nil && loaded.choices.Stale && loaded.request != nil && !loaded.request.refresh {
				followUp = m.startAGYModelsRequest(true, true)
			}
		}
		if loaded.request == editor.modelsRequest {
			editor.modelsRequest = nil
			if loaded.err == nil && len(loaded.choices.Models) > 0 {
				editor.models = &loaded
			} else if editor.models == nil || len(editor.models.choices.Models) == 0 {
				editor.models = &loaded
			} else if loaded.request == nil || !loaded.request.background {
				if loaded.err != nil {
					editor.models.choices.Notice = loaded.err.Error()
				} else if loaded.choices.Notice != "" {
					editor.models.choices.Notice = loaded.choices.Notice
				}
			}
			if (editor.field == agyOptionModel || editor.field == agyOptionEffort) && editor.mode == "choose" {
				editor.openChoices()
			}
			if followUp == nil && loaded.err == nil && loaded.choices.Stale && loaded.request != nil && !loaded.request.refresh {
				followUp = m.startAGYModelsRequest(true, true)
			}
		}
		return m, followUp, true
	}
	if m.screen != agyOptionsScreen {
		return m, nil, false
	}
	var key string
	switch event := msg.(type) {
	case tea.KeyPressMsg:
		key = event.String()
	case tea.PasteMsg:
	case tea.MouseMsg:
		mouse := toUIMouseEvent(event)
		if mouse.Kind == uiMouseWheel && (mouse.Button == tea.MouseWheelUp || mouse.Button == tea.MouseWheelDown) {
			key = "up"
			if mouse.Button == tea.MouseWheelDown {
				key = "down"
			}
		} else if mouse.Kind == uiMouseClick && mouse.Button == tea.MouseLeft {
			page, _ := m.agyOptionsPage()
			target := page.target(mouse.X, mouse.Y)
			kind, value, _ := strings.Cut(target, ":")
			fieldPart, subAction, hasSub := strings.Cut(value, ":")
			index, _ := strconv.Atoi(fieldPart)
			switch kind {
			case "agy-option-field":
				if hasSub && (subAction == "prev" || subAction == "next") {
					editor.field, editor.mode, editor.directoryDraft, m.notice = index, "", nil, ""
					if len(editor.quickChoices()) > 1 {
						dir := 1
						if subAction == "prev" {
							dir = -1
						}
						editor.cycleChoice(dir)
					}
					return m, nil, true
				}
				if editor.mode != "" {
					editor.mode, editor.directoryDraft = "", nil
				}
				if editor.field != index {
					editor.field, m.notice = index, ""
					return m, nil, true
				}
				key = "enter"
			case "agy-option-choice":
				choices := editor.fieldChoices()
				if index >= 0 && index < len(choices) {
					if editor.mode == "" {
						choice := choices[index]
						m.notice = ""
						if choice == customAGYOption {
							if editor.field == agyOptionAutoCompact {
								cmd := m.agyOptionText("compact", editor.value.AutoCompact)
								return m, cmd, true
							}
							cmd := m.agyOptionText("model", editor.value.Model)
							return m, cmd, true
						}
						editor.selectChoice(choice)
						return m, nil, true
					}
					if editor.cursor != index {
						editor.cursor = index
						return m, nil, true
					}
					key = "enter"
				}
			case "agy-option-dir":
				editor.dirCursor = index
			case "agy-option":
				key = value
			}
		}
	default:
		return m, nil, false
	}
	if key == "esc" {
		m.notice = ""
		if editor.mode == "" {
			m.screen, m.scroll = editor.returnScreen, editor.returnScroll
			m.agyEditor = agyOptionEditor{}
		} else {
			if editor.mode == "path" {
				editor.mode = "dirs"
			} else {
				editor.mode = ""
				editor.directoryDraft = nil
			}
			m.input.Blur()
		}
		return m, nil, true
	}
	if m.agyEditorText() && key != "enter" {
		if _, ok := textInputKey(msg); ok {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd, true
		}
		return m, nil, true
	}
	if key == "" {
		return m, nil, true
	}
	if key == "tab" || key == "shift+tab" {
		if editor.mode == "" && m.agyOptionsIsSplit() {
			m.notice = ""
			if editor.field == agyOptionAdditionalDirs {
				editor.mode, editor.dirCursor = "dirs", 0
				editor.directoryDraft = slices.Clone(editor.value.AdditionalDirs)
			} else {
				editor.openChoices()
			}
			return m, nil, true
		}
		if editor.mode == "choose" || editor.mode == "dirs" {
			editor.mode = ""
			editor.directoryDraft = nil
			m.notice = ""
			return m, nil, true
		}
		return m, nil, true
	}
	var delta int
	if key == "up" || key == "k" {
		delta = -1
	} else if key == "down" || key == "j" {
		delta = 1
	}
	switch editor.mode {
	case "restart-confirm":
		if key == "y" || key == "enter" {
			return m.applyAGYEditor()
		}
	case "choose":
		choices := editor.fieldChoices()
		if delta != 0 && len(choices) > 0 {
			editor.cursor = min(max(0, editor.cursor+delta), len(choices)-1)
		}
		if key == "r" && (editor.field == agyOptionModel || editor.field == agyOptionEffort) {
			cmd := m.requestAGYModels(true)
			return m, cmd, true
		}
		if key == "enter" && len(choices) > 0 {
			choice := choices[min(max(0, editor.cursor), len(choices)-1)]
			m.notice = ""
			if choice == customAGYOption {
				if editor.field == agyOptionAutoCompact {
					cmd := m.agyOptionText("compact", editor.value.AutoCompact)
					return m, cmd, true
				}
				cmd := m.agyOptionText("model", editor.value.Model)
				return m, cmd, true
			}
			editor.selectChoice(choice)
			editor.mode = ""
		}
	case "model":
		if key == "enter" {
			value := strings.TrimSpace(m.input.Value())
			candidate := agyOptions{Model: value}
			if err := candidate.validate(agyClient, false); err != nil {
				m.notice = err.Error()
				return m, nil, true
			}
			editor.setModel(value)
			editor.mode, m.notice = "", ""
			m.input.Blur()
		}
	case "compact":
		if key == "enter" {
			value := normalizeAGYAutoCompact(m.input.Value())
			candidate := agyOptions{AutoCompact: value}
			if err := candidate.validate(agyClient, false); err != nil {
				m.notice = err.Error()
				return m, nil, true
			}
			editor.value.AutoCompact = value
			editor.mode, m.notice = "", ""
			m.input.Blur()
		}
	case "dirs":
		if delta != 0 {
			editor.dirCursor = min(max(0, editor.dirCursor+delta), max(0, len(editor.directoryDraft)-1))
		}
		switch key {
		case "enter":
			editor.value.AdditionalDirs = editor.directoryDraft
			editor.directoryDraft, editor.mode = nil, ""
		case "n":
			cmd := m.agyOptionText("path", "")
			return m, cmd, true
		case "d":
			if len(editor.directoryDraft) > 0 {
				editor.directoryDraft = slices.Delete(slices.Clone(editor.directoryDraft), editor.dirCursor, editor.dirCursor+1)
				editor.dirCursor = min(editor.dirCursor, max(0, len(editor.directoryDraft)-1))
			}
		}
	case "path":
		if key == "enter" {
			normalized := normalizeAGYAdditionalDir(m.input.Value())
			directories := append(slices.Clone(editor.directoryDraft), normalized)
			if err := (agyOptions{AdditionalDirs: directories}).validate(agyClient, false); err != nil {
				m.notice = err.Error()
			} else {
				editor.directoryDraft, editor.dirCursor = directories, len(directories)-1
				editor.mode, m.notice = "dirs", ""
				m.input.Blur()
			}
		}
	default:
		if delta != 0 {
			fields := editor.fields()
			index := slices.Index(fields, editor.field)
			editor.field = fields[(index+len(fields)+delta)%len(fields)]
			m.notice = ""
			return m, nil, true
		}
		switch key {
		case "left", "h", "right", "l":
			if len(editor.quickChoices()) > 1 {
				direction := 1
				if key == "left" || key == "h" {
					direction = -1
				}
				editor.cycleChoice(direction)
				m.notice = ""
			}
			return m, nil, true
		case "r":
			if editor.field == agyOptionModel || editor.field == agyOptionEffort {
				cmd := m.requestAGYModels(true)
				return m, cmd, true
			}
		case "ctrl+r":
			if editor.returnScreen == "new-form" {
				// Preserve Model (edited on the main form) when resetting Options.
				editor.value = agyOptions{Model: editor.value.Model}
			} else {
				editor.value = agyOptions{}
			}
			m.notice = ""
		case "ctrl+s":
			return m.applyAGYEditor()
		case "enter":
			m.notice = ""
			if editor.field == agyOptionAdditionalDirs {
				editor.mode, editor.dirCursor = "dirs", 0
				editor.directoryDraft = slices.Clone(editor.value.AdditionalDirs)
			} else {
				editor.openChoices()
			}
		}
	}
	return m, nil, true
}

func (m harborModel) applyAGYEditor() (tea.Model, tea.Cmd, bool) {
	editor := m.agyEditor
	if err := editor.value.validate(agyClient, false); err != nil {
		m.agyEditorError(err)
		return m, nil, true
	}
	if editor.isRunningSession() {
		if reason := runningRestartBlockReason(*editor.session); reason != "" {
			m.notice = reason
			return m, nil, true
		}
		if editor.mode != "restart-confirm" {
			m.agyEditor.mode = "restart-confirm"
			m.notice = ""
			return m, nil, true
		}
		reconfig, ok := m.service.(sessionReconfigureService)
		if !ok {
			m.agyEditor.mode = ""
			m.notice = "Session reconfiguration is unavailable in this environment."
			return m, nil, true
		}
		opts := editor.value
		req := sessionReconfigureRequest{
			Expected:     *editor.session,
			AGY:          &opts,
			AllowWorking: true,
			PaneOpts:     paneLaunchOptions{Placement: "tab"},
		}
		return m.serviceTask(func() error {
			_, err := reconfig.ReconfigureRunningSession(req)
			return err
		}, func(next *harborModel, err error) tea.Cmd {
			next.agyEditor.mode = ""
			if err != nil {
				next.agyEditorError(err)
				return nil
			}
			next.notice = sessionReconfiguredNotice
			next.screen, next.scroll = editor.returnScreen, 0
			next.agyEditor = agyOptionEditor{}
			return next.load()
		})
	}
	service, ok := m.service.(agyOptionService)
	if !ok {
		m.notice = "Antigravity options are unavailable in this environment."
		return m, nil, true
	}
	return m.serviceTask(func() error {
		if editor.session != nil {
			return service.SaveSessionAGYOptions(*editor.session, editor.value)
		}
		if m.draft.Profile == nil {
			return ErrProfileNotReady
		}
		return service.RememberAGYOptions(*m.draft.Profile, agyOptionsValue(editor.value.remembered()))
	}, func(next *harborModel, err error) tea.Cmd {
		next.agyEditor.mode = ""
		if err != nil {
			next.agyEditorError(err)
			return nil
		}
		next.notice = ""
		next.screen, next.scroll = editor.returnScreen, editor.returnScroll
		next.agyEditor = agyOptionEditor{}
		if editor.session != nil {
			next.scroll = 0
			next.notice = agyOptionsSaved
			return next.load()
		}
		next.draft.AGYOptions = editor.value.saved()
		next.environment.AGYOptions = agyOptionsValue(editor.value.remembered())
		next.draft.RecoveryChoice = ""
		return nil
	})
}

func (m *harborModel) agyEditorError(err error) {
	m.notice = err.Error()
	var option *agyOptionError
	if errors.As(err, &option) {
		field := slices.Index(agyOptionLabels, option.field)
		if slices.Contains(m.agyEditor.fields(), field) {
			m.agyEditor.field = field
		}
	}
}
