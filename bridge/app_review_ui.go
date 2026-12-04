package main

import (
	"errors"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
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
	lineW := uiNarrowSafeWidth(m.width)
	lines := []string{}
	for _, line := range strings.Split(m.confirmView()+"\n\n"+m.notice, "\n") {
		lines = append(lines, strings.Split(ansi.Wrap(cleanUI(line), lineW, ""), "\n")...)
	}
	if m.recoveryBlocked != "" && m.recoveryBlocked != m.notice {
		lines = append(lines, strings.Split(ansi.Wrap(cleanUI(m.recoveryBlocked), lineW, ""), "\n")...)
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

func (m harborModel) buildReviewBody(title string) uiPage {
	p := newUIPage(m.width, m.height)
	p.line(paint(fg("brand"), "⚓ Harbor › "+title))
	p.PinnedTop = 1
	lineW := uiNarrowSafeWidth(p.Width)
	ellipsis := uiColumnEllipsis()
	if !m.isEnterRecovery() {
		p.line(paint(fg("text"), ansi.Truncate(cleanUI(m.reviewed.Name), lineW, ellipsis)))
	}
	if m.isEnterRecovery() {
		m.recoveryBody(&p)
		if m.notice != "" && m.notice != m.recoveryBlocked {
			uiWrapRoleLines(&p, m.notice, "warn")
		}
		if p.Height >= 16 {
			uiNarrowGroupBand(&p, "Session", "")
		}
		if !m.choosingRecoveryTarget() {
			p.line(paint(fg("text"), ansi.Truncate(cleanUI(m.reviewed.Name), lineW, ellipsis)))
		}
		uiReadOnlyKV(&p, "Profile", m.profileDisplayLabel(m.reviewed.Profile), reviewKVColumn)
	} else if p.Height >= 16 {
		uiNarrowGroupBand(&p, "Session", "")
	}
	if m.action == stopAndRemoveAction && m.reviewedObservation != nil {
		uiReadOnlyKV(&p, "Status", runtimeLabel(*m.reviewedObservation), reviewKVColumn)
	}
	project := cleanUI(m.reviewed.WorkingDirectory)
	projectWidth := lineW - min(reviewKVColumn, max(8, lineW*52/100))
	if width := ansi.StringWidth(project); width > projectWidth {
		tail := ansi.TruncateLeft(project, width-projectWidth+ansi.StringWidth(ellipsis), "")
		if _, rest, ok := strings.Cut(tail, "/"); ok {
			tail = "/" + rest
		}
		project = ellipsis + tail
	}
	uiReadOnlyKV(&p, "Project", project, reviewKVColumn)
	claudeMagpie := claudeMagpieSession(m.reviewed)
	client := m.reviewed.CLI
	if claudeMagpie {
		client += " · Magpie"
	}
	uiReadOnlyKV(&p, "Client", client, reviewKVColumn)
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
		uiReadOnlyKV(&p, "Instance", m.reviewed.InstanceID, reviewKVColumn)
	} else {
		uiReadOnlyKV(&p, "Connection", connection, reviewKVColumn)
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
		uiReadOnlyKV(&p, "Model", model, reviewKVColumn)
	}
	if m.reviewed.ResponsesFormat != "" {
		uiReadOnlyKV(&p, "Responses format", m.reviewed.responsesFormatLabel(), reviewKVColumn)
	}
	conversation := m.reviewed.CodexSessionID
	if m.reviewed.Conversation != nil {
		conversation = m.reviewed.Conversation.Reference.Value
	}
	if m.action != "start" && m.action != stopAndRemoveAction && !m.isEnterRecovery() {
		uiReadOnlyKV(&p, "Conversation", orUnknown(conversation), reviewKVColumn)
	}
	isResume := m.action == "query-resume" || m.action == "resume"
	if m.showRecoveryCommand() {
		target := m.selectedRecoveryTarget()
		if cmd := firstNonEmpty(exactClaudeRecoveryCommand(target), exactAGYRecoveryCommand(target)); cmd != "" {
			if claudeMagpieSession(target) {
				uiWrapRoleLines(&p, cmd, "muted")
			} else {
				uiReadOnlyKV(&p, "Command", cmd, reviewKVColumn)
			}
		}
		if target.ClaudeEnvironment != nil {
			config := cleanUI(target.ClaudeEnvironment.ConfigDir)
			if claudeMagpie {
				targetCol := min(reviewKVColumn, max(8, lineW*52/100))
				config = middleTruncatePath(config, max(1, lineW-targetCol))
			}
			uiReadOnlyKV(&p, "Config dir", config, reviewKVColumn)
		}
	}
	if m.reviewed.CLI == agyClient && (m.action == "query-resume" || m.action == "resume" || m.action == "start") {
		hasOverrides := m.reviewed.AGYOptions != nil && !m.reviewed.AGYOptions.empty()
		observed := formatAGYObservedModelMode(m.reviewedAGYStatus)
		if hasOverrides || observed != "" {
			uiReadOnlyKV(&p, "Saved overrides", agyOptionsValue(m.reviewed.AGYOptions).summary(), reviewKVColumn)
		}
		if observed != "" {
			uiReadOnlyKV(&p, "Last observed", observed, reviewKVColumn)
		}
	}
	impact := map[string]string{"start": "", "stop": "The conversation stays resumable.", "review-reference": "Save this review only. This does not resume the conversation.", "query-resume": "", "resume": "", "close-previous": "Close only the inspected idle shell; keep conversation and record."}[m.action]
	impactRole := "text"
	if m.action == stopAndRemoveAction {
		impact = m.stopAndRemoveImpact()
		if m.reviewedObservation != nil && m.reviewedObservation.Activity == "working" {
			impactRole = "warn"
		}
	}
	uiWrapRoleLines(&p, impact, impactRole)
	if m.action == "query-resume" || isResume && m.reviewed.CLI == claudeClient {
		uncertainty := "Current login and other writers: unverified."
		if m.reviewed.CLI == claudeClient {
			uncertainty = m.claudeRecoveryNote()
			if m.reviewedClaudeConnectionChanged {
				uiWrapRoleLines(&p, claudeConnectionChangedNotice, "warn")
			}
		} else if m.reviewed.CLI == agyClient {
			uncertainty = "Shared OS Keychain login and external writers: unverified. Confirm the active Google account in agy before continuing."
		}
		uiWrapRoleLines(&p, uncertainty, "text")
		if !m.isEnterRecovery() && m.reviewed.Conversation != nil && m.reviewed.Conversation.Status != "observed" {
			uiReadOnlyKV(&p, "Saved identity", m.reviewed.Conversation.Status, reviewKVColumn)
		}
	}
	if (m.action == "query-resume" || m.action == "resume") && m.reviewed.Mode == "magpie" && !claudeMagpieSession(m.reviewed) {
		uiWrapRoleLines(&p, "Routing group destinations can change.", "text")
	}
	if m.action == "review-reference" && m.reviewed.Conversation != nil {
		uiWrapRoleLines(&p, "Saved evidence: "+m.reviewed.Conversation.Status+" · choose explicitly", "warn")
	}
	if m.selectionReviewErr != nil && m.reviewedSelection == nil {
		p.line(paint(fg("warn"), ansi.Truncate("Model unavailable: "+cleanUI(m.selectionReviewErr.Error()), lineW, ellipsis)))
	}
	if m.notice != "" && !m.isEnterRecovery() {
		uiWrapRoleLines(&p, m.notice, "warn")
	}
	return p
}

func (m harborModel) reviewLayout() uiPage {
	if m.screen == "confirm-evidence" {
		return secondaryDocument(m.width, m.height, reviewActionLabel(m.action)+" · Details", strings.Join(m.reviewEvidence(), "\n"), []uiAction{{ID: "review-back", Label: "Back to decision", Key: "esc"}}, "review-back", m.scroll)
	}
	title := reviewActionLabel(m.action)
	if m.isEnterRecovery() && m.recoveryBlocked != "" {
		title = "Recovery blocked"
	} else if m.choosingRecoveryTarget() {
		title = "Choose recovery target"
	}
	p := m.buildReviewBody(title)
	actions := m.reviewActions()
	footer := newUIPage(m.width, m.height)
	footer.shortcuts(actions, m.uiFocus)
	if m.choosingRecoveryTarget() {
		footer.Hint = "↑↓/jk select"
	}
	if m.action == "remove" {
		bar := footer.shortcutBar()
		impact := newUIPage(m.width, m.height)
		uiWrapRoleLines(&impact, sessionRemoveImpact(m.reviewed.CLI), "text")
		for i := range bar.Hits {
			bar.Hits[i].Y += len(impact.Lines)
		}
		bar.Lines = append(impact.Lines, bar.Lines...)
		return p.dockFooter(bar, m.height, m.scroll)
	}
	layout := p.withViewportFooter(footer, m.height, m.scroll)
	if layout.MaxScroll > 0 {
		footer.Hint = scrollHint
		if m.choosingRecoveryTarget() {
			footer.Hint = "↑↓/jk select · PgUp/PgDn scroll"
		}
		return p.withViewportFooter(footer, m.height, m.scroll)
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
		m.reviewOpenedAt = time.Now()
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
		event := toUIMouseEvent(mouse)
		if event.Kind == uiMouseWheel && (event.Button == tea.MouseWheelDown || event.Button == tea.MouseWheelUp) {
			delta := 1
			if event.Button == tea.MouseWheelUp {
				delta = -1
			}
			m.scroll = clampScroll(m.scroll, delta, m.reviewLayout().MaxScroll)
			return m, nil, true
		}
		if event.Kind != uiMouseClick || event.Button != tea.MouseLeft {
			return m, nil, true
		}
		if time.Since(m.reviewOpenedAt) < 200*time.Millisecond {
			return m, nil, true
		}
		next, cmd := m.activateReview(m.reviewLayout().target(event.X, event.Y))
		return next, cmd, true
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil, false
	}
	k := key.String()
	if m.screen == "confirm" && m.choosingRecoveryTarget() {
		switch k {
		case "1", "up", "k":
			m = m.chooseRecoveryCandidate(0)
			if m.scroll > 1 {
				m.scroll = 0
			} else {
				m.scroll = clampScroll(m.scroll, 0, m.reviewLayout().MaxScroll)
			}
			return m, nil, true
		case "2", "down", "j":
			m = m.chooseRecoveryCandidate(1)
			if m.scroll > 1 {
				m.scroll = 0
			} else {
				m.scroll = clampScroll(m.scroll, 0, m.reviewLayout().MaxScroll)
			}
			return m, nil, true
		}
	}
	if m.screen == "confirm" && (k == "tab" || k == "shift+tab") {
		return m, nil, true
	}
	if m.screen == "confirm" && (k == "up" || k == "down" || k == "j" || k == "k") {
		delta := 1
		if k == "up" || k == "k" {
			delta = -1
		}
		m.scroll = clampScroll(m.scroll, delta, m.reviewLayout().MaxScroll)
		return m, nil, true
	}
	if m.screen == "confirm" && (k == "pgup" || k == "pgdown") {
		delta := max(1, m.height/2)
		if k == "pgup" {
			delta = -delta
		}
		m.scroll = clampScroll(m.scroll, delta, m.reviewLayout().MaxScroll)
		return m, nil, true
	}
	if m.screen == "confirm-evidence" {
		switch k {
		case "esc", "enter", "i":
			m.screen = "confirm"
			m.uiFocus = "evidence"
			m.scroll = 0
			m.reviewOpenedAt = time.Now()
		case "down", "j":
			m.scroll = clampScroll(m.scroll, 1, m.reviewLayout().MaxScroll)
		case "pgdown":
			m.scroll = clampScroll(m.scroll, max(1, m.height/2), m.reviewLayout().MaxScroll)
		case "pgup":
			m.scroll = clampScroll(m.scroll, -max(1, m.height/2), m.reviewLayout().MaxScroll)
		case "up", "k":
			m.scroll = clampScroll(m.scroll, -1, m.reviewLayout().MaxScroll)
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
