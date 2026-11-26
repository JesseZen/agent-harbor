package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func (m harborModel) agyOptionsPage() (uiPage, bool) {
	if m.screen != agyOptionsScreen {
		return uiPage{}, false
	}
	editor := m.agyEditor
	page := newUIPage(m.width, m.height)
	page.title(editor.title())
	actions, hint := editor.controls()
	page.shortcuts(actions, "")
	page.Hint = hint
	capacity := max(1, page.Height-len(page.shortcutBar().Lines))
	split := page.Width >= 90 && capacity >= 13
	switch {
	case split:
		leftWidth := max(43, min(50, page.Width*42/100))
		left := newUIPage(leftWidth+2, capacity)
		right := newUIPage(page.Width-leftWidth-4, max(capacity, len(editor.directoryDraft)+len(editor.fieldChoices())+10))
		m.agyOptionOverview(&left, true)
		focused := m.agyOptionDetail(&right, editor.mode == "")
		page.codexOptionColumns(left, right, capacity-1, focused)
		return page.finish(0), true
	case editor.mode == "":
		focused := m.agyOptionOverview(&page, false)
		addCodexOptionNote(&page, editor.choiceDescription(editor.currentChoice()))
		if editor.field == agyOptionModel {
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

func (editor agyOptionEditor) controls() ([]uiAction, string) {
	switch editor.mode {
	case "model", "path":
		return []uiAction{{ID: "agy-option:enter", Label: "Accept field", Key: "enter"}, {ID: "agy-option:esc", Label: "Cancel edit", Key: "esc"}}, ""
	case "choose":
		return []uiAction{{ID: "agy-option:enter", Label: "Select", Key: "enter"}, {ID: "agy-option:esc", Label: "Cancel edit", Key: "esc"}}, "↑↓/jk choose"
	case "dirs":
		actions := []uiAction{
			{ID: "agy-option:enter", Label: "Done", Key: "enter", Primary: true},
			{ID: "agy-option:n", Label: "Add directory", Key: "n"},
			{ID: "agy-option:esc", Label: "Cancel edit", Key: "esc"},
		}
		if len(editor.directoryDraft) > 0 {
			actions = append(actions, uiAction{ID: "agy-option:d", Label: "Remove selected", Key: "d"})
			return actions, "↑↓/jk choose"
		}
		return actions, ""
	default:
		actions := []uiAction{
			{ID: "agy-option:ctrl+s", Label: "Apply", Key: "ctrl+s", Primary: true},
			{ID: "agy-option:enter", Label: "Edit", Key: "enter"},
			{ID: "agy-option:esc", Label: "Cancel", Key: "esc"},
			{ID: "agy-option:ctrl+r", Label: "Reset to inherited", Key: "ctrl+r"},
		}
		hint := "↑↓/jk fields"
		if len(editor.quickChoices()) > 1 {
			hint += " · ←→/hl change"
		}
		return actions, hint
	}
}

func (m harborModel) agyOptionOverview(page *uiPage, split bool) int {
	editor := m.agyEditor
	fields := editor.fields()
	for _, field := range fields {
		page.FieldColumn = max(page.FieldColumn, 8+ansi.StringWidth(agyOptionLabels[field]))
	}
	focused := 0
	for _, field := range fields {
		switch field {
		case agyOptionModel:
			page.groupBand("Execution", "")
		case agyOptionAdditionalDirs:
			page.groupBand("Workspace", "")
		}
		active := field == editor.field
		if active {
			focused = len(page.Lines)
		}
		value := editor.value.displayField(field)
		id := fmt.Sprintf("agy-option-field:%d", field)
		if editor.mode == "" {
			page.field(id, "", agyOptionLabels[field], value, active, active && !split)
		} else {
			page.listRow("", "", agyOptionLabels[field], value, uiRowStyle{selected: active})
		}
	}
	return focused
}

func (editor agyOptionEditor) modelsNotice() string {
	if editor.models == nil {
		return "Loading models from agy models…"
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
			return "Inherited", ""
		}
		if choice == customAGYOption {
			if choice == selected && editor.value.Model != "" {
				return choice, cleanUI(editor.value.Model)
			}
			return choice, "Enter model ID"
		}
		if editor.models != nil {
			for _, candidate := range editor.models.choices.Models {
				if candidate.ID == choice {
					return cleanUI(candidate.ID), cleanUI(candidate.DisplayName)
				}
			}
		}
		return cleanUI(choice), ""
	case agyOptionEffort:
		if choice == "" {
			return "Inherited", ""
		}
		return choice, ""
	case agyOptionMode:
		return agyOptionModeLabel(choice), ""
	case agyOptionSandbox:
		if choice == "on" {
			return "On", "--sandbox"
		}
		return "Inherited", ""
	}
	return choice, ""
}

func (editor agyOptionEditor) choiceDescription(choice string) string {
	return agyOptionDescription(editor.field, choice)
}

func (m harborModel) agyOptionDetail(page *uiPage, preview bool) int {
	editor := m.agyEditor
	label := agyOptionLabels[editor.field]
	choice := editor.currentChoice()
	focused := len(page.Lines)
	page.line(paint(fg("section").Bold(true), label))
	switch editor.mode {
	case "model", "path":
		placeholder := "Model ID, e.g. gemini-3-pro · empty = inherited"
		if editor.mode == "path" {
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
	if editor.field == agyOptionModel {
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
