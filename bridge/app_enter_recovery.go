package main

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const reviewKVColumn = 18

func (m harborModel) isEnterRecovery() bool {
	return m.action == "query-resume" && (len(m.recoveryCandidates) > 0 || m.recoveryBlocked != "")
}

func (m harborModel) choosingRecoveryTarget() bool {
	return m.isEnterRecovery() && len(m.recoveryCandidates) > 1 && m.recoveryBlocked == "" && !m.recoveryRetry
}

func (m harborModel) hasUnchosenRecoveryConflict() bool {
	if len(m.recoveryCandidates) > 1 {
		return m.recoveryCursor < 0 || m.recoveryCursor >= len(m.recoveryCandidates)
	}
	return m.recoveryBlocked != "" && recoveryConflict(m.reviewed) && m.recoveryCursor < 0
}

func (m harborModel) showRecoveryCommand() bool {
	return (m.action == "query-resume" || m.action == "resume") &&
		(m.recoveryBlocked == "" || claudeMagpieSession(m.reviewed)) &&
		!m.hasUnchosenRecoveryConflict()
}

func replaceAllCaseInsensitive(s, old, repl string) string {
	if old == "" {
		return s
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(old))
	if err != nil {
		return strings.ReplaceAll(s, old, repl)
	}
	return re.ReplaceAllLiteralString(s, repl)
}

func sanitizeRecoveryTitle(title string, ids ...string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		short := shortConversationID(id)
		if short != id {
			title = replaceAllCaseInsensitive(title, id, short)
		}
	}
	return title
}

func (m harborModel) selectedRecoveryTarget() session {
	if m.isEnterRecovery() && m.recoveryCursor >= 0 && m.recoveryCursor < len(m.recoveryCandidates) {
		return recoveryTarget(m.reviewed, m.recoveryCandidates[m.recoveryCursor].Reference)
	}
	return m.reviewed
}

func (m harborModel) inspectEnter(expected sessionView, recheck bool) (tea.Model, tea.Cmd) {
	m.reviewed = expected.session
	m.screen, m.notice = "busy", ""
	return m, func() tea.Msg {
		v, err := m.service.GetContext(m.refreshContext, expected.ID)
		msg := appSessionInspected{expected: expected, current: v, agyStatus: v.AGYStatus, err: err, recheck: recheck}
		if err != nil {
			return msg
		}
		if v.Runtime.Presence == "observed" {
			if (!v.External && !v.Runtime.Associated && !v.Runtime.RunVerified) || (!recheck && expected.Runtime.Presence == "observed" && !sameFocusTarget(expected, v)) {
				msg.err = errors.New("terminal target changed; recheck before entering")
			}
			return msg
		}
		if v.Mode == "local" && v.CLI == "codex" {
			msg.nativeConfig = m.sessionNativeSummary(v.session)
		}
		msg.pane, msg.blocked = inspectRecoveryEnd(v, m.service.PreviousPane)
		if !v.Started && v.Runtime.Presence != "not_started" && msg.blocked == nil {
			msg.blocked = errors.New("session startup state is unavailable; recheck the workspace")
		}
		if v.Started {
			var candidateErr error
			msg.candidates, candidateErr = recoveryCandidates(v.session)
			if msg.blocked == nil {
				msg.blocked = candidateErr
			}
			if v.Profile == nil && msg.blocked == nil {
				msg.blocked = errors.New("review the original Profile binding in Profiles before recovery")
			}
			var names map[string]string
			if len(msg.candidates) > 0 {
				var metadataErr error
				names, msg.fingerprint, metadataErr = m.service.RecoveryMetadata(v.session)
				if msg.blocked == nil {
					msg.blocked = metadataErr
				}
				if msg.blocked == nil && v.CLI == claudeClient {
					msg.claudeConnectionChanged, msg.blocked = m.service.ClaudeRecoveryConnectionChanged(v.session)
				}
			}
			candidateIDs := make([]string, 0, len(msg.candidates))
			for _, c := range msg.candidates {
				candidateIDs = append(candidateIDs, c.Reference.Value)
			}
			for index := range msg.candidates {
				candidate := &msg.candidates[index]
				candidate.Title = names[candidate.Reference.Value]
				if candidate.Title == "" && v.CLI == agyClient {
					candidate.Title = agyAnnotationTitle(v.session, candidate.Reference.Value)
					if candidate.Title == "" && v.AGYStatus != nil && strings.TrimSpace(v.AGYStatus.ConversationID) == candidate.Reference.Value {
						candidate.Title = strings.TrimSpace(v.AGYStatus.ConversationTitle)
					}
				}
				candidate.Title = sanitizeRecoveryTitle(candidate.Title, candidateIDs...)
				for _, evidence := range v.Candidates {
					if evidence.ID == candidate.Reference.Value && evidence.LastSeen.After(candidate.Seen) {
						candidate.Seen = evidence.LastSeen
					}
				}
				if c := v.Conversation; c != nil && (c.Status == "observed" || c.Status == "conflict") && c.Reference == candidate.Reference && c.ObservedAt.After(candidate.Seen) {
					candidate.Seen = c.ObservedAt
				}
				if candidate.Seen.IsZero() && v.CLI == agyClient && v.AGYStatus != nil && strings.TrimSpace(v.AGYStatus.ConversationID) == candidate.Reference.Value && v.AGYStatus.UpdatedAt.After(candidate.Seen) {
					candidate.Seen = v.AGYStatus.UpdatedAt
				}
				if v.Mode == "magpie" && v.CLI == "codex" && !joinedCodex(v.session) && msg.blocked == nil {
					selection, err := m.service.CodexSelection(m.refreshContext, recoveryTarget(v.session, candidate.Reference))
					candidate.SelectionErr = err
					if err == nil {
						candidate.Selection = &selection
					}
				}
			}
		}
		return msg
	}
}

func (m harborModel) finishEnterInspection(msg appSessionInspected) (tea.Model, tea.Cmd) {
	v := msg.current
	m.recoveryCandidates, m.recoveryCursor, m.recoveryBlocked, m.recoveryRetry = nil, -1, "", false
	m.previousPane = previousPane{}
	if !msg.recheck && msg.err == nil {
		if v.Runtime.Presence != "observed" && !sameSession(msg.expected.session, v.session) {
			msg.err = errors.New("record changed during inspection")
		}
		found := false
		for _, row := range m.sessions {
			if row.ID == msg.expected.ID {
				found = true
				if v.Runtime.Presence != "observed" && !sameSession(row.session, v.session) {
					msg.err = errors.New("record changed during inspection")
				}
			}
		}
		if !found {
			msg.err = errors.New("record disappeared during inspection")
		}
		if msg.err != nil && !msg.expected.Started {
			m.screen, m.notice = "sessions", msg.err.Error()
			return m, nil
		}
	}
	if msg.err == nil && v.Runtime.Presence == "observed" {
		return m, func() tea.Msg { return appOpened{m.service.FocusObserved(v)} }
	}
	m.action, m.screen, m.scroll = "query-resume", "confirm", 0
	m.nativeReview = msg.nativeConfig
	m.recoveryFingerprint = msg.fingerprint
	m.reviewedAGYStatus = msg.agyStatus
	m.reviewedClaudeConnectionChanged = msg.claudeConnectionChanged
	m.reviewedSelection, m.selectionReviewErr, m.selectionFallback = nil, nil, false
	if msg.err != nil {
		m.recoveryBlocked = msg.err.Error()
		return m, nil
	}
	m.reviewed, m.reviewedObservation = v.session, &v.Runtime
	m.previousPane = msg.pane
	m.recoveryCandidates = msg.candidates
	if msg.blocked != nil {
		m.recoveryBlocked = msg.blocked.Error()
	} else if !v.Started {
		m.action = "start"
	} else if len(msg.candidates) == 1 {
		m = m.chooseRecoveryCandidate(0)
	}
	return m, nil
}

func (m harborModel) chooseRecoveryCandidate(index int) harborModel {
	if index < 0 || index >= len(m.recoveryCandidates) || index == m.recoveryCursor || m.recoveryBlocked != "" || m.recoveryRetry {
		return m
	}
	m.recoveryCursor = index
	m.reviewedSelection = m.recoveryCandidates[index].Selection
	m.selectionReviewErr = m.recoveryCandidates[index].SelectionErr
	m.selectionFallback = false
	return m
}

func recoveryCandidateMeta(candidate recoveryCandidate, knownIDs ...string) string {
	parts := make([]string, 0, 3)
	if id := strings.TrimSpace(candidate.Reference.Value); id != "" {
		parts = append(parts, shortConversationID(id))
	}
	if !candidate.Seen.IsZero() {
		parts = append(parts, candidate.Seen.Local().Format("Jan 2 15:04"))
	}
	ids := append([]string{candidate.Reference.Value}, knownIDs...)
	if title := sanitizeRecoveryTitle(candidate.Title, ids...); title != "" {
		parts = append(parts, title)
	}
	return cleanUI(strings.Join(parts, " · "))
}

func recoveryCandidateText(candidate recoveryCandidate, knownIDs ...string) string {
	label := cleanUI(candidate.Label)
	if meta := recoveryCandidateMeta(candidate, knownIDs...); meta != "" {
		return label + " · " + meta
	}
	return label
}

func (m harborModel) recoveryBody(p *uiPage) {
	if m.recoveryBlocked != "" {
		uiWrapRoleLines(p, m.recoveryBlocked, "warn")
		return
	}
	lineW := uiNarrowSafeWidth(p.Width)
	ellipsis := uiColumnEllipsis()
	if m.choosingRecoveryTarget() {
		if m.recoveryCursor < 0 {
			prompt := "⚠ Choose target (1/2, ↑↓ or click):"
			if p.Width >= 58 {
				prompt = "⚠ Multiple conversations — pick 1 or 2 (↑↓ or click):"
			}
			p.line(paint(fg("warn"), ansi.Truncate(prompt, lineW, ellipsis)))
		} else {
			p.line(paint(fg("section"), ansi.Truncate("Target selected (1/2 or ↑↓ to switch):", lineW, ellipsis)))
		}
		knownIDs := make([]string, 0, len(m.recoveryCandidates))
		for _, c := range m.recoveryCandidates {
			knownIDs = append(knownIDs, c.Reference.Value)
		}
		for index, candidate := range m.recoveryCandidates {
			id := "recovery-candidate:" + strconv.Itoa(index)
			row := m.rowStyle(id, index == m.recoveryCursor, false)
			spec := uiChoiceRow{
				ID:    id,
				Key:   strconv.Itoa(index + 1),
				Label: candidate.Label,
				Meta:  recoveryCandidateMeta(candidate, knownIDs...),
				Row:   row,
			}
			if p.Width < 90 && p.Width > 16 {
				scratch := newUIPage(lineW+2, 2)
				scratch.choiceRow(spec)
				y := len(p.Lines)
				if len(scratch.Lines) > 0 {
					p.line(scratch.Lines[0])
				}
				if !row.disabled {
					p.hit(id, 1, y, lineW, 1)
				}
			} else {
				p.choiceRow(spec)
			}
		}
	} else if m.recoveryCursor >= 0 && m.recoveryCursor < len(m.recoveryCandidates) {
		uiReadOnlyKV(p, "Conversation", recoveryCandidateText(m.recoveryCandidates[m.recoveryCursor]), reviewKVColumn)
	}
	if m.previousPane.ShellPID > 0 {
		uiWrapRoleLines(p, "The old shell stays open.", "text")
	}
}
