package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const agyOptionsScreen = "agy-options"

const (
	agyOptionModel = iota
	agyOptionEffort
	agyOptionMode
	agyOptionSandbox
	agyOptionAdditionalDirs
)

var agyOptionLabels = []string{"Model", "Effort", "Mode", "Sandbox", "Additional dirs"}

const customAGYOption = "Custom…"

type agyOptionEditor struct {
	value          agyOptions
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

type agyModelsRequest struct {
	binding profileBinding
	project string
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
	case agyOptionSandbox:
		return agyOptionSandboxLabel(o.Sandbox)
	case agyOptionAdditionalDirs:
		if len(o.AdditionalDirs) == 1 {
			return cleanUI(o.AdditionalDirs[0])
		}
		if len(o.AdditionalDirs) > 1 {
			return fmt.Sprintf("%d extra directories", len(o.AdditionalDirs))
		}
	}
	return "Inherited"
}

func (editor agyOptionEditor) title() string {
	switch editor.returnScreen {
	case "detail":
		return "Session details › Antigravity options"
	default:
		return "New session › Options"
	}
}

func (editor agyOptionEditor) fields() []int {
	return []int{agyOptionModel, agyOptionEffort, agyOptionMode, agyOptionSandbox, agyOptionAdditionalDirs}
}

func (editor agyOptionEditor) currentChoice() string {
	switch editor.field {
	case agyOptionModel:
		return editor.value.Model
	case agyOptionEffort:
		return editor.value.Effort
	case agyOptionMode:
		return editor.value.Mode
	case agyOptionSandbox:
		if editor.value.Sandbox {
			return "on"
		}
		return ""
	}
	return ""
}

func (editor agyOptionEditor) quickChoices() []string {
	switch editor.field {
	case agyOptionModel:
		if editor.models != nil && len(editor.models.choices.Models) > 0 {
			out := make([]string, 0, len(editor.models.choices.Models)+1)
			out = append(out, "")
			for _, candidate := range editor.models.choices.Models {
				out = append(out, candidate.ID)
			}
			return out
		}
	case agyOptionEffort:
		return agyEfforts
	case agyOptionMode:
		return agyModes
	case agyOptionSandbox:
		return []string{"", "on"}
	}
	return nil
}

func (editor agyOptionEditor) fieldChoices() []string {
	switch editor.field {
	case agyOptionModel:
		out := []string{""}
		if editor.models != nil {
			for _, candidate := range editor.models.choices.Models {
				out = append(out, candidate.ID)
			}
		}
		return append(out, customAGYOption)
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

func (editor *agyOptionEditor) selectChoice(value string) {
	switch editor.field {
	case agyOptionModel:
		editor.value.Model = value
	case agyOptionEffort:
		editor.value.Effort = value
	case agyOptionMode:
		editor.value.Mode = value
	case agyOptionSandbox:
		editor.value.Sandbox = value == "on"
	}
}

func (editor *agyOptionEditor) cycleChoice(direction int) {
	choices := editor.quickChoices()
	if len(choices) == 0 {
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
			return "Auto-accept file edits while still prompting for other actions (--mode accept-edits)."
		case "auto":
			return "Agent execution mode with automatic approvals (--mode auto)."
		case "plan":
			return "Planning mode for read-only analysis and plans before edits (--mode plan)."
		default:
			return "Agent execution mode for this session (--mode). Inherited uses Antigravity settings."
		}
	case agyOptionSandbox:
		if choice == "on" {
			return "Runs Antigravity in a sandbox with terminal restrictions enabled (--sandbox)."
		}
		return "Terminal sandbox override (--sandbox). Inherited uses Antigravity settings."
	default:
		return "Extra workspace directories passed via repeatable --add-dir flags. Use absolute paths."
	}
}

func (m *harborModel) openAGYOptions(editor agyOptionEditor) tea.Cmd {
	editor.returnScroll = m.scroll
	m.agyEditor = editor
	m.screen, m.scroll, m.uiFocus, m.notice = agyOptionsScreen, 0, "", ""
	return m.requestAGYModels()
}

func (m harborModel) agyEditorText() bool {
	return m.screen == agyOptionsScreen && (m.agyEditor.mode == "model" || m.agyEditor.mode == "path")
}

func (m *harborModel) agyOptionText(mode, text string) tea.Cmd {
	m.agyEditor.mode = mode
	m.input.SetValue(text)
	m.input.CursorEnd()
	return m.input.Focus()
}

func (m *harborModel) requestAGYModels() tea.Cmd {
	editor := &m.agyEditor
	if editor.modelsRequest != nil || editor.models != nil {
		return nil
	}
	service, ok := m.service.(agyOptionService)
	if !ok {
		editor.models = &agyModelsLoaded{choices: agyModelChoices{Notice: "Model list unavailable; Inherited or Custom model ID is available."}}
		return nil
	}
	var binding profileBinding
	if editor.binding != nil {
		binding = *editor.binding
	} else if editor.session != nil && editor.session.Profile != nil {
		binding = *editor.session.Profile
	} else if m.draft.Profile != nil {
		binding = *m.draft.Profile
	}
	if binding.Client != agyClient {
		editor.models = &agyModelsLoaded{choices: agyModelChoices{Notice: "Antigravity Profile unavailable; Inherited or Custom model ID is available."}}
		return nil
	}
	request := &agyModelsRequest{binding: binding, project: editor.project}
	editor.modelsRequest = request
	return func() tea.Msg {
		choices, err := service.AGYModelChoices(request.binding, request.project)
		return agyModelsLoaded{request: request, choices: choices, err: err}
	}
}

func (m harborModel) agyOptionsInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	editor := &m.agyEditor
	if loaded, ok := msg.(agyModelsLoaded); ok {
		if loaded.request == editor.modelsRequest {
			editor.models = &loaded
			if editor.field == agyOptionModel && editor.mode == "choose" {
				editor.openChoices()
			}
		}
		return m, nil, true
	}
	if m.screen != agyOptionsScreen {
		return m, nil, false
	}
	var key string
	switch event := msg.(type) {
	case tea.KeyMsg:
		key = event.String()
	case tea.MouseMsg:
		if event.Button == tea.MouseButtonWheelUp || event.Button == tea.MouseButtonWheelDown {
			key = "up"
			if event.Button == tea.MouseButtonWheelDown {
				key = "down"
			}
		} else if event.Action == tea.MouseActionPress && event.Button == tea.MouseButtonLeft {
			page, _ := m.agyOptionsPage()
			target := page.target(event.X, event.Y)
			kind, value, _ := strings.Cut(target, ":")
			index, _ := strconv.Atoi(value)
			switch kind {
			case "agy-option-field":
				if editor.field != index {
					editor.field, m.notice = index, ""
					return m, nil, true
				}
				key = "enter"
			case "agy-option-choice":
				if editor.mode == "" {
					editor.openChoices()
					editor.cursor, m.notice = index, ""
					return m, nil, true
				}
				if editor.cursor != index {
					editor.cursor = index
					return m, nil, true
				}
				key = "enter"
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
		if event, ok := msg.(tea.KeyMsg); ok {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(event)
			return m, cmd, true
		}
		return m, nil, true
	}
	if key == "" {
		return m, nil, true
	}
	var delta int
	if key == "up" || key == "k" {
		delta = -1
	} else if key == "down" || key == "j" {
		delta = 1
	}
	switch editor.mode {
	case "choose":
		choices := editor.fieldChoices()
		if delta != 0 && len(choices) > 0 {
			editor.cursor = min(max(0, editor.cursor+delta), len(choices)-1)
		}
		if key == "enter" && len(choices) > 0 {
			choice := choices[min(max(0, editor.cursor), len(choices)-1)]
			m.notice = ""
			if choice == customAGYOption {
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
			editor.value.Model = value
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
		case "ctrl+r":
			editor.value, m.notice = agyOptions{}, ""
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
		return service.RememberAGYOptions(*m.draft.Profile, editor.value)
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
		next.environment.AGYOptions = agyOptionsValue(editor.value.saved())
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
