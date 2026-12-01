package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func (m harborModel) codexOptionsIsSplit() bool {
	editor := m.codexEditor
	if editor.mode == "confirm" || editor.mode == "restart-confirm" || editor.mode == "project" || m.width < 90 {
		return false
	}
	page := newUIPage(m.width, m.height)
	actions, hint := editor.controls(true)
	page.shortcuts(actions, "")
	page.Hint = hint
	capacity := max(1, page.Height-len(page.shortcutBar().Lines))
	return capacity >= 13
}

func (m harborModel) codexOptionsPage() (uiPage, bool) {
	if m.screen != codexOptionsScreen {
		return uiPage{}, false
	}
	editor := m.codexEditor
	page := newUIPage(m.width, m.height)
	page.title(editor.title())
	page.PinnedTop = 1
	split := m.codexOptionsIsSplit()
	actions, hint := editor.controls(split)
	page.shortcuts(actions, "")
	page.Hint = hint
	capacity := max(1, page.Height-len(page.shortcutBar().Lines))
	switch {
	case split:
		leftWidth := max(42, min(50, page.Width*43/100))
		left := newUIPage(leftWidth+2, capacity)
		right := newUIPage(page.Width-leftWidth-4, max(capacity, len(editor.directoryDraft)+len(editor.fieldChoices())+10))
		m.codexOptionOverview(&left, true)
		focused := m.codexOptionDetail(&right, editor.mode == "")
		page.codexOptionColumns(left, right, capacity-1, focused)
		return page.finish(0), true
	case editor.mode == "restart-confirm" && editor.session != nil:
		focused := renderOptionsRestartConfirm(&page, *editor.session, codexRestartChangeSummary(editor), m.notice)
		return page.finish(max(0, focused-capacity+1)), true
	case editor.mode == "":
		focused := m.codexOptionOverview(&page, false)
		editor.defaultNotes(&page)
		addCodexOptionNote(&page, editor.choiceDescription(editor.currentChoice()))
		if editor.field == optionModel {
			addCodexOptionNote(&page, editor.sessionModelsNotice())
		}
		if editor.field == optionCompact {
			addCodexOptionNote(&page, editor.compactNote())
		}
		if editor.field == optionReasoning {
			addCodexOptionNote(&page, editor.reasoningNotice())
		}
		if m.notice != "" {
			addCodexOptionNote(&page, m.notice)
			focused = len(page.Lines) - 1
		}
		return page.finish(max(0, focused-capacity+1)), true
	default:
		page.Height = max(page.Height, len(editor.directoryDraft)+len(editor.fieldChoices())+10)
		focused := m.codexOptionDetail(&page, false)
		page.Height = m.height
		return page.finish(max(0, focused-capacity+1)), true
	}
}

func (editor codexOptionEditor) controls(split bool) ([]uiAction, string) {
	switch editor.mode {
	case "number", "path", "project":
		return []uiAction{{ID: "option:enter", Label: "Accept field", Key: "enter"}, {ID: "option:esc", Label: "Cancel edit", Key: "esc"}}, ""
	case "choose":
		selectAction := uiAction{ID: "option:enter", Label: "Select", Key: "enter"}
		if editor.field == optionResponsesFormat && editor.choiceUnavailable(editor.fieldChoices()[editor.cursor]) {
			selectAction.Disabled = "Responses Lite unavailable"
		}
		hint := "↑↓/jk choose"
		if split {
			hint += " · ⇥ fields"
		}
		return []uiAction{selectAction, {ID: "option:esc", Label: "Cancel edit", Key: "esc"}}, hint
	case "dirs":
		actions := []uiAction{
			{ID: "option:enter", Label: "Done", Key: "enter", Primary: true},
			{ID: "option:n", Label: "Add directory", Key: "n"},
			{ID: "option:esc", Label: "Cancel edit", Key: "esc"},
		}
		hint := ""
		if len(editor.directoryDraft) > 0 {
			actions = append(actions, uiAction{ID: "option:d", Label: "Remove selected", Key: "d"})
			hint = "↑↓/jk choose"
		}
		if split {
			if hint != "" {
				hint += " · ⇥ fields"
			} else {
				hint = "⇥ fields"
			}
		}
		return actions, hint
	case "confirm":
		return []uiAction{{ID: "option:y", Label: "Save shared defaults", Key: "y"}, {ID: "option:esc", Label: "Cancel", Key: "esc"}}, ""
	case "restart-confirm":
		return []uiAction{{ID: "option:enter", Label: "Stop, apply & resume", Key: "enter", Primary: true}, {ID: "option:esc", Label: "Back", Key: "esc"}}, ""
	default:
		apply := "Apply"
		if editor.defaults != nil {
			apply = "Save"
		} else if editor.isRunningSession() {
			apply = "Apply & restart"
		}
		actions := []uiAction{
			{ID: "option:ctrl+s", Label: apply, Key: "ctrl+s", Primary: true},
			{ID: "option:enter", Label: "Edit", Key: "enter"},
			{ID: "option:esc", Label: "Cancel", Key: "esc"},
			{ID: "option:ctrl+r", Label: "Reset to inherited", Key: "ctrl+r"},
		}
		if editor.defaults != nil {
			actions = append(actions, uiAction{ID: "option:p", Label: "Project", Key: "p"}, uiAction{ID: "option:r", Label: "Reload saved", Key: "r"})
		}
		hint := "↑↓/jk fields"
		if len(editor.quickChoices()) > 1 {
			hint += " · ←→/hl change"
		}
		if split {
			hint += " · ⇥ pane"
		}
		return actions, hint
	}
}

func (m harborModel) codexOptionOverview(page *uiPage, split bool) int {
	editor := m.codexEditor
	if editor.defaults != nil {
		label := editor.defaults.Profile
		if editor.defaults.Kind == profileExisting {
			label += " · shared"
		}
		page.line("Profile: " + cleanUI(label))
		page.line("Project: " + cleanUI(editor.defaults.Project))
	}
	fields := editor.fields()
	for _, field := range fields {
		page.FieldColumn = max(page.FieldColumn, 4+ansi.StringWidth(codexOptionLabels[field]))
	}
	focused := 0
	leftActive := editor.mode == ""
	hasModel := slices.Contains(fields, optionModel)
	for _, field := range fields {
		switch field {
		case optionModel:
			page.groupBand("Execution", "")
		case optionSandbox:
			if !hasModel {
				page.groupBand("Execution", "")
			}
		case optionWindow:
			page.groupBand("Context", "")
		case optionPostTurn:
			page.groupBand("Advanced", "")
		}
		active := field == editor.field
		if active {
			focused = len(page.Lines)
		}
		value := editor.value.displayField(field)
		if field == optionModel {
			value = editor.displayModelValue()
		}
		if field == optionResponsesFormat {
			value = editor.responsesFormat.label()
		}
		if isContextOption(field) {
			numeric := editor
			numeric.field = field
			value = contextTokens(*numeric.number())
		}
		id := fmt.Sprintf("option-field:%d", field)
		hitID := id
		if !leftActive && !split {
			hitID = ""
		}
		stepper := len(editor.quickChoicesFor(field)) > 1
		hovered := m.rowHover == id || strings.HasPrefix(m.rowHover, id+":")
		page.controlRow(uiControlRow{
			ID:         hitID,
			Label:      codexOptionLabels[field],
			Value:      value,
			Cursor:     active,
			Selected:   active && !leftActive,
			Hovered:    hovered,
			Modified:   editor.fieldModified(field),
			Applied:    editor.fieldApplied(field),
			ActivePane: leftActive,
			Stepper:    stepper,
			Drill:      !stepper,
		})
	}
	return focused
}

func addCodexOptionNote(page *uiPage, text string) {
	if text == "" {
		return
	}
	for _, line := range strings.Split(ansi.Wrap(cleanUI(text), max(1, page.Width-3), ""), "\n") {
		page.line(paint(fg("muted"), line))
	}
}

func (editor codexOptionEditor) defaultNotes(page *uiPage) {
	if editor.defaults == nil {
		return
	}
	value := editor.defaults.Resolved.displayField(editor.field)
	key := codexNumberOverrides(editor.value)[editor.field-optionWindow].KeyPath
	origin := editor.defaults.Origins[key].Name
	source := origin.Type
	if origin.Project != "" {
		source = origin.Project
	} else if origin.File != "" {
		source = origin.File
	}
	if source != "" {
		value += " · " + source
	}
	addCodexOptionNote(page, "Effective now: "+value)
	addCodexOptionNote(page, "Saved defaults affect newly loaded conversations, not running ones.")
}

func (editor codexOptionEditor) compactNote() string {
	switch {
	case editor.value.compactExceedsWindow(editor.currentChoice()):
		return "Auto compact is above the requested window."
	case editor.value.recommendedCompact() != "":
		return fmt.Sprintf("%s is recommended for a %s window.", contextChoiceLabel(editor.value.recommendedCompact()), contextTokens(editor.value.ContextWindow))
	}
	return ""
}

func (editor codexOptionEditor) displayModelValue() string {
	if editor.model == "" {
		return "Inherited"
	}
	if editor.model == codexDefaultModel {
		return "Codex default"
	}
	return cleanUI(editor.model)
}

func (editor codexOptionEditor) sessionModelsNotice() string {
	if !editor.isMagpieSession() {
		return ""
	}
	if editor.modelsRequest != nil {
		return "Loading models from Magpie instance " + cleanUI(editor.session.InstanceID) + "…"
	}
	if editor.modelsLoaded != nil && editor.modelsLoaded.err != nil {
		return "Magpie catalog unavailable: " + editor.modelsLoaded.err.Error()
	}
	return "Same-instance Magpie model switch (" + cleanUI(editor.session.InstanceID) + ")."
}

func (editor codexOptionEditor) reasoningNotice() string {
	if editor.reasoning == nil {
		return "Loading model reasoning options…"
	}
	if editor.reasoning.err != nil {
		return editor.reasoning.err.Error() + "; Inherited is available."
	}
	if len(editor.reasoning.choices.Efforts) == 0 {
		return "No reasoning efforts advertised; Inherited is available."
	}
	return ""
}

func (m harborModel) codexOptionDetail(page *uiPage, preview bool) int {
	editor := m.codexEditor
	label := codexOptionLabels[editor.field]
	choice := editor.currentChoice()
	focused := len(page.Lines)
	if editor.mode == "confirm" {
		addCodexOptionNote(page, "This existing environment is shared. Saving changes Codex defaults for every client using:")
		addCodexOptionNote(page, editor.defaults.Path)
	} else {
		if editor.mode == "project" {
			label = "Project for effective defaults"
		}
		if preview {
			page.line(paint(fg("label").Bold(true), label))
		} else {
			headPrefix := "▸ "
			if asciiUI() {
				headPrefix = "> "
			}
			page.line(paint(fg("brand").Bold(true), headPrefix+label))
		}
		switch editor.mode {
		case "number", "path", "project":
			placeholder := "Percent (0–100) · empty = inherited"
			switch {
			case isContextOption(editor.field) && editor.mode == "number":
				placeholder = "Tokens, e.g. 272K · empty = inherited"
			case editor.mode == "path":
				placeholder = "/absolute/directory"
			case editor.mode == "project":
				placeholder = "/absolute/project"
			}
			focused = len(page.Lines) + 2
			for _, line := range strings.Split(textEntry(m.input, page.Width, placeholder), "\n") {
				page.line(documentLine(line))
			}
		default:
			if editor.field == optionDirectories {
				directories := editor.value.WritableDirs
				if !preview {
					directories = editor.directoryDraft
				}
				if len(directories) == 0 {
					page.emptyState("No additional directories")
				}
				for index, directory := range directories {
					id := ""
					if !preview {
						id = fmt.Sprintf("option-dir:%d", index)
					}
					active := !preview && index == editor.dirCursor
					if active {
						focused = len(page.Lines)
					}
					row := m.rowStyle(id, active, false)
					page.hit(id, 1, len(page.Lines), page.Width-2, 1)
					page.line(row.line(row.marker()+cleanUI(directory), "text", page.Width-2))
				}
			} else {
				if editor.field == optionReasoning && editor.reasoning != nil && editor.reasoning.choices.Model != "" {
					addCodexOptionNote(page, "Model: "+editor.reasoning.choices.Model)
				}
				choices := editor.fieldChoices()
				selected := editor.selectedChoice(choices)
				for index, candidate := range choices {
					id := fmt.Sprintf("option-choice:%d", index)
					active := !preview && index == editor.cursor
					if active {
						focused = len(page.Lines)
						if candidate != customCodexOption {
							choice = candidate
						}
					}
					label, note := editor.choiceDisplay(candidate, selected)
					applied := candidate == selected
					row := m.rowStyle(id, active, applied)
					row.disabled = editor.choiceUnavailable(candidate)
					page.listRow(id, selectorMark(applied), label, note, row)
				}
			}
		}
		if editor.mode != "project" {
			page.line("")
			addCodexOptionNote(page, editor.choiceDescription(choice))
			if editor.field == optionModel {
				addCodexOptionNote(page, editor.sessionModelsNotice())
			}
			if editor.field == optionResponsesFormat && choice != string(responsesLite) {
				addCodexOptionNote(page, editor.responsesLiteUnavailable)
			}
			if editor.field == optionReasoning {
				addCodexOptionNote(page, editor.reasoningNotice())
			}
			if preview {
				editor.defaultNotes(page)
			}
		}
	}
	if m.notice != "" {
		addCodexOptionNote(page, m.notice)
		if editor.mode != "choose" && editor.mode != "dirs" {
			focused = len(page.Lines) - 1
		}
	}
	return focused
}

func (editor codexOptionEditor) choiceDisplay(choice, selected string) (string, string) {
	if editor.field == optionModel {
		if choice == codexDefaultModel {
			return "Codex default", "Choose model in Codex"
		}
		for _, candidate := range editor.availableSessionModels() {
			if candidate.ID == choice {
				note := cleanUI(candidate.Description)
				if candidate.SupportsResponsesLite {
					if note != "" {
						note = "Lite · " + note
					} else {
						note = "Lite"
					}
				}
				return cleanUI(choice), note
			}
		}
		return cleanUI(choice), ""
	}
	if editor.field == optionResponsesFormat {
		label := responsesFormat(choice).label()
		if editor.choiceUnavailable(choice) {
			return label, "Unavailable"
		}
		return label, ""
	}
	if editor.field == optionStatusLine {
		return codexStatusLineLabel(choice), ""
	}
	label := codexOptionChoiceLabel(choice)
	if isContextOption(editor.field) {
		label = contextChoiceLabel(choice)
	}
	if editor.field == optionPostTurn && choice == "0" {
		label = "Off (0%)"
	}
	if editor.field == optionCompact {
		switch {
		case editor.value.compactExceedsWindow(choice):
			return label, "Above requested window"
		case choice != "" && choice == editor.value.recommendedCompact():
			return label, "Recommended for " + contextTokens(editor.value.ContextWindow)
		}
	}
	if choice == customCodexOption && choice == selected {
		return label, editor.value.displayField(editor.field)
	}
	return label, ""
}

func (editor codexOptionEditor) choiceDescription(choice string) string {
	if editor.field != optionResponsesFormat {
		return codexOptionDescription(editor.field, choice)
	}
	switch responsesFormat(choice) {
	case responsesStandard:
		return "Use regular Responses for this session."
	case responsesLite:
		if editor.responsesLiteUnavailable != "" {
			return editor.responsesLiteUnavailable
		}
		return "Use Responses Lite for this session."
	default:
		if editor.automaticResponses != "" {
			return "Automatic will use " + editor.automaticResponses.label() + "."
		}
		return "Automatic uses Lite when the selected route advertises it."
	}
}

func (page *uiPage) codexOptionColumns(left, right uiPage, height, focused int) {
	top := len(page.Lines)
	leftWidth := left.Width - 2
	divider := paint(fg("border"), " │ ")
	start := max(0, focused-height+1)
	total := len(right.Lines)
	right.Lines = right.Lines[start:min(start+height, total)]
	right.scrollRail(0, len(right.Lines), total, start)
	rows := max(height, max(len(left.Lines), len(right.Lines)))
	for index := 0; index < rows; index++ {
		leftLine, rightLine := "", ""
		if index < len(left.Lines) {
			leftLine = left.Lines[index]
		}
		if index < len(right.Lines) {
			rightLine = right.Lines[index]
		}
		page.line(leftLine + strings.Repeat(" ", max(0, leftWidth-ansi.StringWidth(leftLine))) + divider + rightLine)
	}
	for _, hit := range left.Hits {
		page.hit(hit.ID, hit.X, top+hit.Y, hit.W, hit.H)
	}
	for _, hit := range right.Hits {
		if hit.Y >= start && hit.Y < start+height {
			page.hit(hit.ID, hit.X+leftWidth+3, top+hit.Y-start, hit.W, hit.H)
		}
	}
}
