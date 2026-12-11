package main

import (
	tea "charm.land/bubbletea/v2"
	"strings"
)

// The integration owner owns page ordering, navigation and shared dispatch.
func (m harborModel) additionalPage() (uiPage, bool) {
	if m.inFirstRun() {
		return m.firstRunPage(), true
	}
	for _, render := range []func() (uiPage, bool){m.codexOptionsPage, m.agyOptionsPage, m.claudeOptionsPage, m.claudeSessionModelPage, m.cliPage, m.profilePage, m.extensionsPage, m.newSessionPage, m.remotePage, m.modelRacePage, m.connectionPage, m.accountsPage, m.secondaryPage} {
		if p, ok := render(); ok {
			return p, true
		}
	}
	return uiPage{}, false
}
func (m harborModel) additionalPageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if click, ok := msg.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft &&
		m.screen != "sessions" && m.screen != "sessions-more" {
		if target := m.cachedHitTarget(click.X, click.Y); strings.HasPrefix(target, "nav:") {
			next, cmd := m.activateSessions(target)
			return next, cmd, true
		}
	}
	for _, update := range []func(tea.Msg) (tea.Model, tea.Cmd, bool){m.codexOptionsInput, m.agyOptionsInput, m.claudeOptionsInput, m.claudeSessionModelInput, m.cliPageInput, m.profilePageInput, m.extensionsPageInput, m.newSessionPageInput, m.remotePageInput, m.modelRacePageInput, m.connectionPageInput, m.accountsPageInput, m.secondaryPageInput} {
		if next, cmd, ok := update(msg); ok {
			return next, cmd, true
		}
	}
	return m, nil, false
}
