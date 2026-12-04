package main

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const (
	sessionReconfiguredNotice = "Options saved and session resumed."
	claudeModelSavedNotice    = "Claude model saved."
	claudeModelScreen         = "claude-model"
	claudeRestartScreen       = "claude-restart"
)

type claudeModelEditor struct {
	session      sessionView
	returnScreen string
	model        string
}

func (m *harborModel) openSessionOptions(selected sessionView, returnScreen string) tea.Cmd {
	if !canOpenSessionOptions(selected) {
		return nil
	}
	copySelected := selected
	switch selected.CLI {
	case claudeClient:
		m.claudeEditor = claudeModelEditor{session: selected, returnScreen: returnScreen}
		m.screen, m.uiFocus, m.scroll = claudeModelScreen, "", 0
		m.catalogFilter, m.catalogCursor, m.models = "", 0, nil
		m.input.SetValue("")
		m.input.Blur()
		return m.loadClaudeSessionModels()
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
	if page.Height >= 16 {
		uiNarrowGroupBand(page, "Session", "")
	}
	uiReadOnlyKV(page, "Status", runtimeLabel(s.Runtime), 16)
	if id := sessionConversationID(s.session); id != "" {
		uiReadOnlyKV(page, "Conversation", cleanUI(id), 16)
	}
	if changeSummary != "" {
		label := "New options"
		if claudeMagpieSession(s.session) {
			label = "New model"
			uiReadOnlyKV(page, "Instance", cleanUI(s.InstanceID), 16)
		}
		uiReadOnlyKV(page, label, cleanUI(changeSummary), 16)
	}
	page.line("")
	impact := "This will stop the running session, save the updated options, and resume the same conversation."
	impactRole := "muted"
	if s.Runtime.Activity == "working" {
		warnPrefix := "⚠ "
		if asciiUI() {
			warnPrefix = "! "
		}
		impact = warnPrefix + "This session is currently working. Restarting will interrupt the current turn, save the updated options, and resume the same conversation."
		impactRole = "warn"
	}
	if claudeMagpieSession(s.session) {
		impact = strings.Replace(impact, "save the updated options", "save the new model", 1)
	}
	uiWrapRoleLines(page, impact, impactRole)
	uncertainty := "Current login and external writers remain unverified on recovery."
	if s.CLI == agyClient {
		uncertainty = "Shared OS Keychain login and external writers remain unverified on recovery."
	} else if claudeMagpieSession(s.session) {
		uncertainty = "External Claude writers remain unverified on recovery."
	}
	uiWrapRoleLines(page, uncertainty, "muted")
	if notice != "" {
		page.line("")
		uiWrapRoleLines(page, notice, "warn")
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

func (m *harborModel) loadClaudeSessionModels() tea.Cmd {
	editor := m.claudeEditor
	service, ok := m.service.(claudeSessionModelService)
	if !ok {
		m.notice = "Claude model editing is unavailable."
		return nil
	}
	m.notice = "Checking the recorded Magpie gateway…"
	m.models = nil
	m.catalogCursor = 0
	m.generation++
	generation := m.generation
	return func() tea.Msg {
		models, err := service.SessionMagpieCatalog(editor.session.session)
		return appCatalog{generation: generation, instance: editor.session.InstanceID, models: models, err: err}
	}
}

func (m *harborModel) closeClaudeSessionModel() {
	m.generation++
	m.screen, m.scroll, m.uiFocus, m.notice = m.claudeEditor.returnScreen, 0, "", ""
	m.claudeEditor = claudeModelEditor{}
	m.input.Blur()
	m.models, m.modelsInstance = nil, ""
}

func (m harborModel) claudeSessionModelPage() (uiPage, bool) {
	switch m.screen {
	case claudeModelScreen:
		return m.connectionSelectorPage()
	case claudeRestartScreen:
		page := newUIPage(m.width, 10000)
		page.Height = m.height
		page.title("Claude Code · Restart session")
		page.PinnedTop = 1
		renderOptionsRestartConfirm(&page, m.claudeEditor.session, m.claudeEditor.model, m.notice)
		footer := newUIPage(m.width, m.height)
		footer.shortcuts([]uiAction{
			{ID: "claude-restart:enter", Label: "Stop, apply & resume", Key: "enter", Primary: true},
			{ID: "claude-restart:esc", Label: "Back", Key: "esc"},
		}, "")
		baseBar := footer.shortcutBar()
		if len(baseBar.Lines) < m.height-1 {
			avail := max(1, m.height-len(baseBar.Lines))
			pinned := min(max(0, page.PinnedTop), min(len(page.Lines), max(0, avail-1)))
			if len(page.Lines)-pinned > max(1, avail-pinned) {
				footer.Hint = scrollHint
			}
		}
		return page.withViewportFooter(footer, m.height, m.scroll), true
	default:
		return uiPage{}, false
	}
}

func (m harborModel) claudeSessionModelInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch m.screen {
	case claudeModelScreen:
		return m.connectionSelectorInput(msg)
	case claudeRestartScreen:
		key := ""
		switch v := msg.(type) {
		case tea.KeyPressMsg:
			key = v.String()
		case tea.MouseMsg:
			event := toUIMouseEvent(v)
			if event.Kind == uiMouseWheel && event.Button == tea.MouseWheelDown {
				key = "down"
			} else if event.Kind == uiMouseWheel && event.Button == tea.MouseWheelUp {
				key = "up"
			} else if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
				p, _ := m.claudeSessionModelPage()
				key = strings.TrimPrefix(p.target(event.X, event.Y), "claude-restart:")
			}
		}
		switch key {
		case "esc":
			m.screen, m.scroll = claudeModelScreen, 0
		case "enter":
			return m.saveClaudeSessionModel(m.claudeEditor.model)
		case "up", "k":
			p, _ := m.claudeSessionModelPage()
			m.scroll = clampScroll(m.scroll, -1, p.MaxScroll)
		case "down", "j":
			p, _ := m.claudeSessionModelPage()
			m.scroll = clampScroll(m.scroll, 1, p.MaxScroll)
		case "pgup":
			p, _ := m.claudeSessionModelPage()
			m.scroll = clampScroll(m.scroll, -max(1, m.height/2), p.MaxScroll)
		case "pgdown":
			p, _ := m.claudeSessionModelPage()
			m.scroll = clampScroll(m.scroll, max(1, m.height/2), p.MaxScroll)
		case "ctrl+c", "ctrl+g":
			n, c := m.update(uiKey(key))
			return n, c, true
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m harborModel) selectClaudeSessionModel(model string) (tea.Model, tea.Cmd, bool) {
	editor := m.claudeEditor
	if editor.session.MagpieModel == model {
		m.notice = "This model is already saved."
		return m, nil, true
	}
	if isSessionObservedRunning(editor.session) {
		if reason := runningRestartBlockReason(editor.session); reason != "" {
			m.notice = reason
			return m, nil, true
		}
		m.claudeEditor.model = model
		m.screen, m.scroll, m.notice = claudeRestartScreen, 0, ""
		m.input.Blur()
		return m, nil, true
	}
	return m.saveClaudeSessionModel(model)
}

func (m harborModel) saveClaudeSessionModel(model string) (tea.Model, tea.Cmd, bool) {
	editor := m.claudeEditor
	restart := m.screen == claudeRestartScreen
	return m.serviceTask(func() error {
		if restart {
			service, ok := m.service.(sessionReconfigureService)
			if !ok {
				return fmt.Errorf("session reconfiguration is unavailable")
			}
			_, err := service.ReconfigureRunningSession(sessionReconfigureRequest{
				Expected: editor.session, ClaudeModel: model,
				AllowWorking: editor.session.Runtime.Activity == "working",
				PaneOpts:     paneLaunchOptions{Placement: "tab"},
			})
			return err
		}
		return m.service.(claudeSessionModelService).SaveSessionClaudeModel(editor.session, model)
	}, func(n *harborModel, err error) tea.Cmd {
		if err != nil {
			n.screen, n.notice = claudeModelScreen, err.Error()
			return nil
		}
		n.closeClaudeSessionModel()
		n.routeSessionID = ""
		n.notice = claudeModelSavedNotice
		if restart {
			n.notice = sessionReconfiguredNotice
		}
		return n.load()
	})
}

func (m harborModel) checkClaudeDetailsGateway(s sessionView) tea.Cmd {
	return func() tea.Msg {
		result := appClaudeGatewayChecked{session: s.session}
		if service, ok := m.service.(claudeSessionModelService); ok {
			models, err := service.SessionMagpieCatalog(s.session)
			if err == nil {
				err = requireClaudeMagpieModel(models, s.MagpieModel)
			}
			result.err = err
		}
		return result
	}
}
