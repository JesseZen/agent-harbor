package main

import (
	"errors"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type appReviewedResult struct {
	generation uint64
	target     string
	result     tea.Msg
}

const stopAndRemoveAction = "stop-and-remove"

func (m harborModel) showingStopAndRemoveError() bool {
	return m.action == stopAndRemoveAction && (m.screen == "error" || m.screen == "help" && m.previous == "error")
}

func (m harborModel) stopAndRemoveImpact() string {
	if m.reviewedObservation != nil && m.reviewedObservation.Activity == "working" {
		return "This will interrupt the current task, close its pane, and remove the Harbor record. Saved conversation history is kept."
	}
	return "This stops the process, closes its pane, and removes the Harbor record. Saved conversation history is kept."
}

func (m harborModel) reviewActions() []uiAction {
	out := []uiAction{}
	if m.isEnterRecovery() && m.recoveryBlocked != "" {
		out = append(out, uiAction{ID: "review:r", Key: "r", Label: "Recheck", Primary: true})
		if m.previousPane.PaneID != "" {
			out = append(out, uiAction{ID: "review:o", Key: "o", Label: "View old terminal"})
		}
		return append(out, uiAction{ID: "evidence", Key: "i", Label: "Details"}, uiAction{ID: "review:esc", Key: "esc", Label: "Cancel"})
	}
	if m.action == "review-reference" && !m.referenceAccepted {
		out = append(out, uiAction{ID: "review:a", Key: "a", Label: "Use saved conversation"})
	}
	if (m.action == "query-resume" || m.action == "resume") && errors.Is(m.selectionReviewErr, errCodexProfileMissing) && m.reviewedSelection == nil {
		out = append(out, uiAction{ID: "review:b", Key: "b", Label: "Use recorded model"})
	}
	label := map[string]string{"start": "Start session", "stop": "Stop process", "remove": "Remove record", "resume": "Resume conversation", "query-resume": "Resume conversation", "review-reference": "Save reviewed reference", "close-previous": "Close inspected shell"}[m.action]
	if m.action == stopAndRemoveAction {
		label = reviewActionLabel(m.action)
	}
	disabled := ""
	if m.action == "review-reference" && !m.referenceAccepted {
		disabled = "Choose the saved conversation first"
	}
	if (m.action == "query-resume" || m.action == "resume") && m.reviewed.Mode == "magpie" && m.reviewed.CLI == "codex" && !joinedCodex(m.reviewed) && m.reviewedSelection == nil {
		disabled = "Resolve the session model before recovery"
	}
	if !m.isEnterRecovery() && (m.action == "query-resume" || m.action == "resume") && m.reviewed.Conversation == nil {
		disabled = missingConversationRecovery
	}
	if m.isEnterRecovery() && m.recoveryCursor < 0 {
		if m.choosingRecoveryTarget() {
			disabled = "Pick 1 or 2 first"
		} else {
			disabled = "Choose a recovery target"
		}
	}
	if m.recoveryRetry && m.isEnterRecovery() {
		label = "Retry recovery"
	}
	enterAction := uiAction{ID: "review:enter", Key: "enter", Label: label, Primary: true, Disabled: disabled}
	if len(out) > 0 && disabled != "" {
		if m.width < 46 && enterAction.Label == "Resume conversation" {
			enterAction.Label = "Resume"
		}
		return append(out, uiAction{ID: "evidence", Key: "i", Label: "Details"}, uiAction{ID: "review:esc", Key: "esc", Label: "Cancel"}, enterAction)
	}
	return append(out, enterAction, uiAction{ID: "evidence", Key: "i", Label: "Details"}, uiAction{ID: "review:esc", Key: "esc", Label: "Cancel"})
}
func (m harborModel) reviewEvidence() []string {
	lines := []string{}
	for _, line := range strings.Split(m.confirmView()+"\n\n"+m.notice, "\n") {
		lines = append(lines, strings.Split(ansi.Wrap(cleanUI(line), max(1, m.width-2), ""), "\n")...)
	}
	if m.recoveryBlocked != "" && m.recoveryBlocked != m.notice {
		lines = append(lines, strings.Split(ansi.Wrap(cleanUI(m.recoveryBlocked), max(1, m.width-2), ""), "\n")...)
	}
	return lines
}

const claudeRecoveryUncertainty = "Shared Claude config/login and external writers: unverified. Confirm account and settings in Claude before continuing."
const claudeIsolatedRecoveryUncertainty = "Isolated Claude Profile: login and external writers in this Profile are not verified."

func (m harborModel) claudeRecoveryNote() string {
	if claudeMagpieSession(m.reviewed) {
		return "External Claude writers remain unverified. Recovery uses per-session Magpie settings."
	}
	if p, ok := m.profileForBinding(m.reviewed.Profile); ok && p.Kind == profileIsolated {
		return claudeIsolatedRecoveryUncertainty
	}
	return claudeRecoveryUncertainty
}

const claudeConnectionChangedNotice = "Claude connection settings changed since the previous run."

func sessionRemoveImpact(client string) string {
	switch client {
	case claudeClient:
		return "Claude history is kept. Remove only the Harbor record."
	case agyClient:
		return "Antigravity history is kept. Remove only the Harbor record."
	default:
		return "Codex history is kept. Remove only the Harbor record."
	}
}

func (m harborModel) reviewLayout() uiPage {
	p := newUIPage(m.width, m.height)
	title := reviewActionLabel(m.action)
	if m.isEnterRecovery() && m.recoveryBlocked != "" {
		title = "Recovery blocked"
	} else if m.choosingRecoveryTarget() {
		title = "Choose recovery target"
	}
	p.line(paint(fg("brand"), "⚓ Harbor › "+title))
	p.PinnedTop = 1
	if m.screen == "confirm-evidence" {
		return secondaryDocument(m.width, m.height, reviewActionLabel(m.action)+" · Details", strings.Join(m.reviewEvidence(), "\n"), []uiAction{{ID: "review-back", Label: "Back to decision", Key: "esc"}}, "review-back", m.scroll)
	}
	if !m.isEnterRecovery() || len(m.recoveryCandidates) < 2 {
		p.line(paint(fg("text"), cleanUI(m.reviewed.Name)))
	}
	if m.action == stopAndRemoveAction && m.reviewedObservation != nil {
		p.field("", "", "Status", runtimeLabel(*m.reviewedObservation), false, false)
	}
	if m.isEnterRecovery() {
		if m.notice != "" && m.notice != m.recoveryBlocked {
			for _, line := range strings.Split(ansi.Wrap(cleanUI(m.notice), max(1, m.width-2), ""), "\n") {
				p.line(paint(fg("warn"), line))
			}
		}
		m.recoveryBody(&p)
		if m.choosingRecoveryTarget() && p.Height >= 16 {
			p.groupBand("Session", "")
		}
		p.field("", "", "Profile", cleanUI(m.profileDisplayLabel(m.reviewed.Profile)), false, false)
	}
	p.field("", "📂", "Project", cleanUI(m.reviewed.WorkingDirectory), false, false)
	claudeMagpie := claudeMagpieSession(m.reviewed)
	client := m.reviewed.CLI
	if claudeMagpie {
		client += " · Magpie"
	}
	p.field("", "🤖", "Client", cleanUI(client), false, false)
	connection := m.reviewed.Mode
	if connection == "local" {
		connection = "Native · client settings and login"
	} else {
		connection = "Magpie · " + m.reviewed.InstanceID
		if m.action != "resume" && m.action != "query-resume" {
			connection += " / " + m.reviewed.MagpieModel
		}
	}
	if claudeMagpie {
		p.field("", "🔌", "Instance", cleanUI(m.reviewed.InstanceID), false, false)
	} else {
		p.field("", "🔌", "Connection", cleanUI(connection), false, false)
	}
	if claudeMagpie || m.reviewed.Mode == "magpie" && (m.action == "resume" || m.action == "query-resume") {
		model := "Unavailable · inspect Details"
		if claudeMagpieSession(m.reviewed) {
			model = m.reviewed.MagpieModel
		} else if joinedCodex(m.reviewed) {
			if m.reviewed.MagpieModelOverride && m.reviewed.MagpieModel != "" && m.reviewed.MagpieModel != codexDefaultModel {
				model = m.reviewed.MagpieModel
			} else {
				model = "Codex saved selection"
			}
		} else if m.reviewedSelection != nil {
			model = m.reviewedSelection.Model
			if m.reviewedSelection.Effort != "" {
				model += " · " + m.reviewedSelection.Effort
			}
		}
		p.field("", "🧠", "Model", cleanUI(model), false, false)
	}
	if m.reviewed.ResponsesFormat != "" {
		p.field("", "", "Responses format", m.reviewed.responsesFormatLabel(), false, false)
	}
	conversation := m.reviewed.CodexSessionID
	if m.reviewed.Conversation != nil {
		conversation = m.reviewed.Conversation.Reference.Value
	}
	if m.action != "start" && m.action != stopAndRemoveAction && !m.isEnterRecovery() {
		p.field("", "💬", "Conversation", orUnknown(conversation), false, false)
	}
	isResume := m.action == "query-resume" || m.action == "resume"
	if m.showRecoveryCommand() {
		target := m.selectedRecoveryTarget()
		if cmd := firstNonEmpty(exactClaudeRecoveryCommand(target), exactAGYRecoveryCommand(target)); cmd != "" {
			if claudeMagpieSession(target) {
				addCodexOptionNote(&p, cleanUI(cmd))
			} else {
				p.field("", "", "Command", cleanUI(cmd), false, false)
			}
		}
		if target.ClaudeEnvironment != nil {
			config := cleanUI(target.ClaudeEnvironment.ConfigDir)
			if claudeMagpie {
				config = middleTruncatePath(config, max(1, p.Width-2-p.fieldColumn()))
			}
			p.field("", "", "Config dir", config, false, false)
		}
	}
	if m.reviewed.CLI == agyClient && (m.action == "query-resume" || m.action == "resume" || m.action == "start") {
		hasOverrides := m.reviewed.AGYOptions != nil && !m.reviewed.AGYOptions.empty()
		observed := formatAGYObservedModelMode(m.reviewedAGYStatus)
		if hasOverrides || observed != "" {
			p.field("", "", "Saved overrides", cleanUI(agyOptionsValue(m.reviewed.AGYOptions).summary()), false, false)
		}
		if observed != "" {
			p.field("", "", "Last observed", cleanUI(observed), false, false)
		}
	}
	removeImpact := sessionRemoveImpact(m.reviewed.CLI)
	impact := map[string]string{"start": "", "stop": "The conversation stays resumable.", "remove": removeImpact, "review-reference": "Save this review only. This does not resume the conversation.", "query-resume": "", "resume": "", "close-previous": "Close only the inspected idle shell; keep conversation and record."}[m.action]
	impactRole := "muted"
	if m.action == stopAndRemoveAction {
		impact = m.stopAndRemoveImpact()
		if m.reviewedObservation != nil && m.reviewedObservation.Activity == "working" {
			impactRole = "warn"
		}
	}
	for _, line := range strings.Split(ansi.Wrap(impact, max(1, m.width-2), ""), "\n") {
		if line != "" {
			p.line(paint(fg(impactRole), line))
		}
	}
	if m.action == "query-resume" || isResume && m.reviewed.CLI == claudeClient {
		uncertainty := "Current login and other writers: unverified."
		if m.reviewed.CLI == claudeClient {
			uncertainty = m.claudeRecoveryNote()
			if m.reviewedClaudeConnectionChanged {
				for _, line := range strings.Split(ansi.Wrap(claudeConnectionChangedNotice, max(1, m.width-2), ""), "\n") {
					p.line(paint(fg("warn"), line))
				}
			}
		} else if m.reviewed.CLI == agyClient {
			uncertainty = "Shared OS Keychain login and external writers: unverified. Confirm the active Google account in agy before continuing."
		}
		for _, line := range strings.Split(ansi.Wrap(uncertainty, max(1, m.width-2), ""), "\n") {
			p.line(paint(fg("muted"), line))
		}
		if !m.isEnterRecovery() && m.reviewed.Conversation != nil && m.reviewed.Conversation.Status != "observed" {
			p.field("", "", "Saved identity", m.reviewed.Conversation.Status, false, false)
		}
	}
	if (m.action == "query-resume" || m.action == "resume") && m.reviewed.Mode == "magpie" && !claudeMagpieSession(m.reviewed) {
		for _, line := range strings.Split(ansi.Wrap("Routing group destinations can change.", max(1, m.width-2), ""), "\n") {
			p.line(paint(fg("muted"), line))
		}
	}
	if m.action == "review-reference" && m.reviewed.Conversation != nil {
		p.line(paint(fg("warn"), "Saved evidence: "+m.reviewed.Conversation.Status+" · choose explicitly"))
	}
	if m.selectionReviewErr != nil && m.reviewedSelection == nil {
		p.line(paint(fg("warn"), ansi.Truncate("Model unavailable: "+cleanUI(m.selectionReviewErr.Error()), max(1, m.width-2), "…")))
	}
	if m.notice != "" && !m.isEnterRecovery() {
		p.line(paint(fg("warn"), ansi.Truncate(cleanUI(m.notice), max(1, m.width-2), "…")))
	}

	actions := m.reviewActions()
	p.shortcuts(actions, m.uiFocus)
	p.Hint = ""
	if m.choosingRecoveryTarget() {
		p.Hint = "↑↓/jk select"
	}
	layout := p.finish(m.scroll)
	if layout.MaxScroll > 0 {
		p.Hint = scrollHint
		if m.choosingRecoveryTarget() {
			p.Hint = "↑↓/jk select · PgUp/PgDn scroll"
		}
		return p.finish(m.scroll)
	}
	return layout
}
func (m harborModel) activateReview(id string) (tea.Model, tea.Cmd) {
	m.uiFocus = ""
	if id == "evidence" {
		m.screen = "confirm-evidence"
		m.scroll = 0
		return m, nil
	}
	if id == "review-back" {
		m.screen = "confirm"
		m.uiFocus = "evidence"
		m.scroll = 0
		return m, nil
	}
	if strings.HasPrefix(id, "review:") {
		return m.Update(uiKey(strings.TrimPrefix(id, "review:")))
	}
	if index, ok := strings.CutPrefix(id, "recovery-candidate:"); ok {
		value, err := strconv.Atoi(index)
		if err == nil && m.choosingRecoveryTarget() {
			if value == m.recoveryCursor {
				return m.Update(uiKey("enter"))
			}
			return m.chooseRecoveryCandidate(value), nil
		}
	}
	return m, nil
}
func (m harborModel) updateReviewUI(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if m.screen != "confirm" && m.screen != "confirm-evidence" {
		return m, nil, false
	}
	if mouse, ok := msg.(tea.MouseMsg); ok {
		if mouse.Button == tea.MouseButtonWheelDown || mouse.Button == tea.MouseButtonWheelUp {
			delta := 1
			if mouse.Button == tea.MouseButtonWheelUp {
				delta = -1
			}
			m.scroll = max(0, min(m.reviewLayout().MaxScroll, m.scroll+delta))
			return m, nil, true
		}
		if mouse.Action != tea.MouseActionPress || mouse.Button != tea.MouseButtonLeft {
			return m, nil, true
		}
		if time.Since(m.reviewOpenedAt) < 200*time.Millisecond {
			return m, nil, true
		}
		next, cmd := m.activateReview(m.reviewLayout().target(mouse.X, mouse.Y))
		return next, cmd, true
	}
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil, false
	}
	k := key.String()
	if m.screen == "confirm" && m.choosingRecoveryTarget() {
		switch k {
		case "1", "up", "k":
			m.scroll = 0
			return m.chooseRecoveryCandidate(0), nil, true
		case "2", "down", "j":
			m.scroll = 0
			return m.chooseRecoveryCandidate(1), nil, true
		}
	}
	if m.screen == "confirm" && (k == "tab" || k == "shift+tab") {
		return m, nil, true
	}
	if m.screen == "confirm" && (k == "up" || k == "down" || k == "j" || k == "k") {
		if k == "up" || k == "k" {
			m.scroll = max(0, m.scroll-1)
		} else {
			m.scroll = min(m.reviewLayout().MaxScroll, m.scroll+1)
		}
		return m, nil, true
	}
	if m.screen == "confirm" && (k == "pgup" || k == "pgdown") {
		delta := max(1, m.height/2)
		if k == "pgup" {
			delta = -delta
		}
		m.scroll = max(0, min(m.reviewLayout().MaxScroll, m.scroll+delta))
		return m, nil, true
	}
	if m.screen == "confirm-evidence" {
		switch k {
		case "esc", "enter", "i":
			m.screen = "confirm"
			m.uiFocus = "evidence"
			m.scroll = 0
		case "down", "j":
			m.scroll = min(m.reviewLayout().MaxScroll, m.scroll+1)
		case "pgdown":
			m.scroll = min(m.reviewLayout().MaxScroll, m.scroll+max(1, m.height/2))
		case "pgup":
			m.scroll = max(0, m.scroll-max(1, m.height/2))
		case "up", "k":
			m.scroll = max(0, m.scroll-1)
		}
		return m, nil, true
	}
	if k == "i" {
		next, cmd := m.activateReview("evidence")
		return next, cmd, true
	}
	if k == "a" || k == "b" {
		m.uiFocus = "review:enter"
		next, cmd := m.update(msg)
		return next, cmd, true
	}
	if k == "enter" && time.Since(m.reviewOpenedAt) < 200*time.Millisecond {
		return m, nil, true
	}
	if k == "enter" {
		m.uiFocus = ""
		n, c := m.update(msg)
		return n, c, true
	}
	return m, nil, false
}

func reviewActionLabel(action string) string {
	if action == stopAndRemoveAction {
		return "Stop and remove"
	}
	label := map[string]string{"start": "Start session", "stop": "Stop process", "remove": "Remove record", "resume": "Resume conversation", "query-resume": "Resume conversation", "review-reference": "Review saved conversation", "close-previous": "Close inspected shell", "rename": "Rename session"}[action]
	if label == "" {
		return "Review session"
	}
	return label
}
