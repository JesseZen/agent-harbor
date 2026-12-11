package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func (m harborModel) agyOptionsIsSplit() bool {
	if m.agyEditor.mode == "restart-confirm" {
		return false
	}
	page := newUIPage(m.width, m.height)
	actions, hint := m.agyEditor.controls(true)
	page.shortcuts(actions, "")
	page.Hint = hint
	capacity := max(1, page.Height-len(page.shortcutBar().Lines))
	return resolveUIColumnLayout(m.width, capacity-1, optionsColumnsSpec()).Split
}

func (m harborModel) agyOptionsPage() (uiPage, bool) {
	if m.screen != agyOptionsScreen {
		return uiPage{}, false
	}
	editor := m.agyEditor
	page := newUIPage(m.width, m.height)
	page.title(editor.title())
	page.PinnedTop = 1
	split := m.agyOptionsIsSplit()
	actions, hint := editor.controls(split)
	page.shortcuts(actions, "")
	page.Hint = hint
	capacity := max(1, page.Height-len(page.shortcutBar().Lines))
	switch {
	case split:
		bodyH := max(1, capacity-1)
		layout := resolveUIColumnLayout(page.Width, bodyH, optionsColumnsSpec())
		left, right := layout.newPanes()
		left.Inactive = editor.mode != ""
		right.Inactive = editor.mode == ""
		leftFocused := m.agyOptionOverview(&left, true)
		rightFocused := m.agyOptionDetail(&right, editor.mode == "")
		page.columns(left, right, uiColumnsOptions{
			Height:        bodyH,
			LeftFocus:     leftFocused,
			RightFocus:    rightFocused,
			UseRightFocus: true,
		})
		return page.finish(0), true
	case editor.mode == "restart-confirm" && editor.session != nil:
		focused := renderOptionsRestartConfirm(&page, *editor.session, agyRestartChangeSummary(editor), m.notice)
		return page.finish(max(0, focused-capacity+1)), true
	case editor.mode == "":
		focused := m.agyOptionOverview(&page, false)
		addCodexOptionNote(&page, editor.choiceDescription(editor.currentChoice()))
		if editor.field == agyOptionModel || editor.field == agyOptionEffort {
			addCodexOptionNote(&page, editor.modelsNotice())
		}
		if m.notice != "" {
			addCodexOptionNote(&page, m.notice)
			focused = len(page.Lines) - 1
		}
		return page.finish(max(0, focused-capacity+1)), true
	default:
		page.Height = max(page.Height, len(editor.directoryDraft)+len(editor.fieldChoices())+10)
		focused := m.agyOptionDetail(&page, false)
		page.Height = m.height
		return page.finish(max(0, focused-capacity+1)), true
	}
}

func (editor agyOptionEditor) controls(split bool) ([]uiAction, string) {
	switch editor.mode {
	case "model", "compact", "path":
		return []uiAction{{ID: "agy-option:enter", Label: "Accept field", Key: "enter"}, {ID: "agy-option:esc", Label: "Cancel edit", Key: "esc"}}, ""
	case "choose":
		actions := []uiAction{{ID: "agy-option:enter", Label: "Select", Key: "enter"}}
		if editor.field == agyOptionModel || editor.field == agyOptionEffort {
			actions = append(actions, uiAction{ID: "agy-option:r", Label: "Refresh models", Key: "r"})
		}
		actions = append(actions, uiAction{ID: "agy-option:esc", Label: "Cancel edit", Key: "esc"})
		hint := "↑↓/jk choose"
		if split {
			hint += " · ⇥ fields"
		}
		return actions, hint
	case "dirs":
		actions := []uiAction{
			{ID: "agy-option:enter", Label: "Done", Key: "enter", Primary: true},
			{ID: "agy-option:n", Label: "Add directory", Key: "n"},
			{ID: "agy-option:esc", Label: "Cancel edit", Key: "esc"},
		}
		hint := ""
		if len(editor.directoryDraft) > 0 {
			actions = append(actions, uiAction{ID: "agy-option:d", Label: "Remove selected", Key: "d"})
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
	case "restart-confirm":
		return []uiAction{{ID: "agy-option:enter", Label: "Stop, apply & resume", Key: "enter", Primary: true}, {ID: "agy-option:esc", Label: "Back", Key: "esc"}}, ""
	default:
		apply := "Apply"
		if editor.isRunningSession() {
			apply = "Apply & restart"
		}
		actions := []uiAction{
			{ID: "agy-option:ctrl+s", Label: apply, Key: "ctrl+s", Primary: true},
			{ID: "agy-option:enter", Label: "Edit", Key: "enter"},
			{ID: "agy-option:esc", Label: "Cancel", Key: "esc"},
			{ID: "agy-option:ctrl+r", Label: "Reset to inherited", Key: "ctrl+r"},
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

func (m harborModel) agyOptionOverview(page *uiPage, split bool) int {
	editor := m.agyEditor
	fields := editor.fields()
	for _, field := range fields {
		page.FieldColumn = max(page.FieldColumn, 4+ansi.StringWidth(agyOptionLabels[field]))
	}
	focused := 0
	leftActive := editor.mode == ""
	for idx, field := range fields {
		if idx == 0 {
			page.groupBand("Execution", "")
		} else if field == agyOptionAutoCompact {
			page.groupBand("Context", "")
		} else if field == agyOptionAdditionalDirs {
			page.groupBand("Workspace", "")
		}
		active := field == editor.field
		if active {
			focused = len(page.Lines)
		}
		value := editor.displayField(field)
		id := fmt.Sprintf("agy-option-field:%d", field)
		hitID := id
		if !leftActive && !split {
			hitID = ""
		}
		stepper := len(editor.quickChoicesFor(field)) > 1
		fixedEffort := false
		if field == agyOptionEffort {
			if _, embedded, _, order := editor.modelEffortVariants(); embedded != "" && len(order) <= 1 {
				fixedEffort = true
			}
		}
		hovered := m.rowHover == id || strings.HasPrefix(m.rowHover, id+":")
		page.controlRow(uiControlRow{
			ID:         hitID,
			Label:      agyOptionLabels[field],
			Value:      value,
			Cursor:     active,
			Selected:   active && !leftActive,
			Hovered:    hovered,
			Modified:   editor.fieldModified(field),
			Applied:    editor.fieldApplied(field),
			ActivePane: leftActive,
			Stepper:    stepper,
			Drill:      !stepper && !fixedEffort,
		})
	}
	return focused
}

func (editor agyOptionEditor) modelsNotice() string {
	if editor.models == nil {
		if editor.modelsRequest != nil {
			return "Loading models from agy models… (first load may take ~20s)"
		}
		return ""
	}
	if editor.modelsRequest != nil {
		return "Refreshing models in background…"
	}
	if editor.models.err != nil {
		return editor.models.err.Error() + "; Inherited or Custom model ID is available."
	}
	return editor.models.choices.Notice
}

func (editor agyOptionEditor) choiceDisplay(choice, selected string) (string, string) {
	switch editor.field {
	case agyOptionModel:
		if choice == "" {
			return "Inherited", "Antigravity default"
		}
		if choice == customAGYOption {
			if choice == selected && editor.value.Model != "" {
				return choice, cleanUI(editor.value.Model)
			}
			return choice, "Enter model ID"
		}
		for _, candidate := range editor.availableModels() {
			if candidate.ID == choice {
				if candidate.DisplayName != "" {
					return cleanUI(candidate.DisplayName), cleanUI(candidate.ID)
				}
				return cleanUI(candidate.ID), ""
			}
		}
		return cleanUI(choice), ""
	case agyOptionEffort:
		if _, embedded, variants, order := editor.modelEffortVariants(); embedded != "" {
			if target, ok := variants[choice]; ok {
				if len(order) > 1 {
					return choice, cleanUI(target)
				}
				return choice, "fixed by " + cleanUI(target)
			}
		}
		if choice == "" {
			return "Inherited", ""
		}
		return choice, ""
	case agyOptionMode:
		return agyOptionModeLabel(choice), ""
	case agyOptionPermissions:
		if choice == "skip" {
			return "Skip approvals", "--dangerously-skip-permissions"
		}
		return "Inherited", "Default prompts"
	case agyOptionSandbox:
		if choice == "on" {
			return "On", "--sandbox"
		}
		return "Inherited", ""
	case agyOptionAutoCompact:
		switch choice {
		case "":
			return "Inherited", "Server default"
		case "60%":
			return "60%", "Earlier compact"
		case "75%":
			return "75%", "Balanced"
		case "80%":
			return "80%", "Standard high watermark"
		case "90%":
			return "90%", "Near window limit"
		case customAGYOption:
			if choice == selected && editor.value.AutoCompact != "" {
				return choice, cleanUI(editor.value.AutoCompact)
			}
			return choice, "Token count, K/M, or %"
		default:
			return cleanUI(choice), ""
		}
	case agyOptionStatusLine:
		if choice == "harbor" {
			return "Harbor", "AGY-native single stream"
		}
		return "Inherit", "Built-in or user script"
	}
	return choice, ""
}

func (editor agyOptionEditor) choiceDescription(choice string) string {
	if editor.field == agyOptionEffort {
		if _, embedded, variants, order := editor.modelEffortVariants(); embedded != "" {
			if len(order) > 1 {
				if target, ok := variants[choice]; ok {
					return "Switches selected model variant to --model " + cleanUI(target) + " without emitting a conflicting --effort flag."
				}
			}
			return "Effort is fixed by model " + cleanUI(editor.value.Model) + "; change Model to switch variants."
		}
	}
	return agyOptionDescription(editor.field, choice)
}

func (m harborModel) agyOptionDetail(page *uiPage, preview bool) int {
	editor := m.agyEditor
	label := agyOptionLabels[editor.field]
	choice := editor.currentChoice()
	focused := len(page.Lines)
	page.columnHeader(label, !preview)
	switch editor.mode {
	case "model", "compact", "path":
		placeholder := "Model ID, e.g. gemini-4-neon-high · empty = inherited"
		switch editor.mode {
		case "compact":
			placeholder = "e.g. 800000, 800K, 0.5M, 80% · empty = inherited"
		case "path":
			placeholder = "/absolute/directory"
		}
		focused = len(page.Lines) + 2
		for _, line := range strings.Split(textEntry(m.input, page.Width, placeholder), "\n") {
			page.line(documentLine(line))
		}
	default:
		if editor.field == agyOptionAdditionalDirs {
			directories := editor.value.AdditionalDirs
			if !preview {
				directories = editor.directoryDraft
			}
			if len(directories) == 0 {
				page.emptyState("No additional directories")
			}
			for index, directory := range directories {
				id := ""
				if !preview {
					id = fmt.Sprintf("agy-option-dir:%d", index)
				}
				active := !preview && index == editor.dirCursor
				if active {
					focused = len(page.Lines)
				}
				row := m.rowStyle(id, active, false)
				row.inactive = page.Inactive
				page.hit(id, 1, len(page.Lines), page.Width-2, 1)
				page.line(row.line(row.marker()+cleanUI(directory), "text", page.Width-2))
			}
		} else {
			choices := editor.fieldChoices()
			selected := editor.selectedChoice(choices)
			for index, candidate := range choices {
				id := fmt.Sprintf("agy-option-choice:%d", index)
				active := !preview && index == editor.cursor
				if active {
					focused = len(page.Lines)
					choice = candidate
				}
				title, note := editor.choiceDisplay(candidate, selected)
				applied := candidate == selected
				row := m.rowStyle(id, active, applied)
				page.listRow(id, selectorMark(applied), title, note, row)
			}
		}
	}
	page.line("")
	addCodexOptionNote(page, editor.choiceDescription(choice))
	if editor.field == agyOptionModel || editor.field == agyOptionEffort {
		addCodexOptionNote(page, editor.modelsNotice())
	}
	if m.notice != "" {
		addCodexOptionNote(page, m.notice)
		if editor.mode != "choose" && editor.mode != "dirs" {
			focused = len(page.Lines) - 1
		}
	}
	return focused
}
