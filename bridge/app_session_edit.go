package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const sessionReconfiguredNotice = "Options saved and session resumed."

func (m *harborModel) openSessionOptions(selected sessionView, returnScreen string) tea.Cmd {
	if !canOpenSessionOptions(selected) {
		return nil
	}
	copySelected := selected
	switch selected.CLI {
	case "codex":
		editor := codexOptionEditor{
			returnScreen: returnScreen,
			session:      &copySelected,
			value:        codexOptionsValue(selected.CodexOptions),
		}
		return m.openCodexSessionOptions(editor)
	case agyClient:
		editor := agyOptionEditor{
			returnScreen: returnScreen,
			session:      &copySelected,
			value:        agyOptionsValue(selected.AGYOptions),
			binding:      selected.Profile,
			project:      selected.WorkingDirectory,
		}
		return m.openAGYOptions(editor)
	}
	return nil
}

func renderOptionsRestartConfirm(page *uiPage, s sessionView, changeSummary, notice string) int {
	page.line(paint(fg("text").Bold(true), cleanUI(s.Name)))
	page.field("", "", "Status", runtimeLabel(s.Runtime), false, false)
	if id := sessionConversationID(s.session); id != "" {
		page.field("", "", "Conversation", cleanUI(id), false, false)
	}
	if changeSummary != "" {
		page.field("", "", "New options", cleanUI(changeSummary), false, false)
	}
	page.line("")
	impact := "This will stop the running session, save the updated options, and resume the same conversation."
	impactRole := "muted"
	if s.Runtime.Activity == "working" {
		impact = "⚠ This session is currently working. Restarting will interrupt the current turn, save the updated options, and resume the same conversation."
		impactRole = "warn"
	}
	for _, line := range strings.Split(ansi.Wrap(impact, max(1, page.Width-3), ""), "\n") {
		if line != "" {
			page.line(paint(fg(impactRole), line))
		}
	}
	uncertainty := "Current login and external writers remain unverified on recovery."
	if s.CLI == agyClient {
		uncertainty = "Shared OS Keychain login and external writers remain unverified on recovery."
	}
	for _, line := range strings.Split(ansi.Wrap(uncertainty, max(1, page.Width-3), ""), "\n") {
		if line != "" {
			page.line(paint(fg("muted"), line))
		}
	}
	if notice != "" {
		page.line("")
		for _, line := range strings.Split(ansi.Wrap(cleanUI(notice), max(1, page.Width-3), ""), "\n") {
			page.line(paint(fg("warn"), line))
		}
	}
	return len(page.Lines) - 1
}

func codexRestartChangeSummary(editor codexOptionEditor) string {
	var parts []string
	if editor.session != nil && editor.session.Mode == "magpie" && editor.model != "" {
		parts = append(parts, editor.model)
	}
	if summary := editor.value.summary(); summary != "" && (summary != "Inherited" || len(parts) == 0) {
		parts = append(parts, summary)
	}
	if editor.responsesFormat != "" && editor.session != nil && editor.session.Mode == "magpie" {
		parts = append(parts, editor.responsesFormat.label())
	}
	return strings.Join(parts, " · ")
}

func agyRestartChangeSummary(editor agyOptionEditor) string {
	return fmt.Sprintf("%s", editor.value.summary())
}
