package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func shortConversationID(id string) string {
	id = cleanUI(strings.TrimSpace(id))
	if id == "" {
		return "unknown"
	}
	clusters := make([]string, 0, len(id))
	for rest := id; rest != ""; {
		cluster, _ := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
		if cluster == "" {
			break
		}
		clusters = append(clusters, cluster)
		rest = rest[len(cluster):]
	}
	if len(clusters) > 13 {
		return strings.Join(clusters[:8], "") + "…" + strings.Join(clusters[len(clusters)-4:], "")
	}
	return id
}

func cleanUI(s string) string {
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s)
}
func (m harborModel) details(s sessionView) string {
	lines := []string{"🚢 " + cleanUI(s.Name), "Profile: " + m.profileDisplayLabel(s.Profile), statusDot(orUnknown(s.Status))}
	lines = append(lines, kv("Runtime association", map[bool]string{true: "associated", false: "unassociated"}[s.Runtime.Associated]))
	if s.Runtime.RunVerified && !s.Runtime.Associated {
		lines = append(lines, "Terminal run verified; Conversation identity unverified.")
	}
	if s.External {
		lines = append(lines, "Unmanaged")
	}
	if s.DiscoveryWarning != "" {
		lines = append(lines, s.DiscoveryWarning)
	}
	if s.External {
		return strings.Join(append(lines, "", "CLI: "+cleanUI(s.CLI), "Project: "+cleanUI(s.WorkingDirectory), "Connection intent: unknown", "Conversation intent: unknown", "Herdr pane: "+cleanUI(s.HerdrPane), "Enter focuses this agent. Manage it in its terminal; Harbor has no session record."), "\n")
	}
	if s.Reason != "" {
		lines = append(lines, "Needs attention: "+s.Reason)
	}
	if s.Pinned {
		lines = append(lines, kv("Pinned", "yes"))
	}
	if s.Archived {
		archivedValue := "yes"
		if s.ArchivedAt != nil {
			archivedValue = s.ArchivedAt.Local().Format("2006-01-02 15:04")
		}
		lines = append(lines, kv("Archived", archivedValue), note("Unarchive this session before starting or resuming."))
	}
	lines = append(lines, "", "📂 WORKSPACE", kv("Project", s.WorkingDirectory), kv("CLI", strings.TrimSpace(s.CLI+" "+s.CLIVersion)))
	if s.CLI == claudeClient && s.ClaudeOptions != nil {
		lines = append(lines, kv("Saved launch options", s.ClaudeOptions.summary()))
	}
	if evidence := s.ClaudeEnvironment; evidence != nil {
		lines = append(lines, "", "CLAUDE ENVIRONMENT", kv("Config dir", evidence.ConfigDir), kv("Executable", orUnknown(evidence.Executable)), kv("Version", orUnknown(evidence.Version)))
		for _, field := range [][2]string{{"Auth method", evidence.AuthMethod}, {"API provider", evidence.APIProvider}, {"Base URL", evidence.BaseURL}, {"Connection env", strings.Join(evidence.ConnectionEnv, ", ")}} {
			if field[1] != "" {
				lines = append(lines, kv(field[0], cleanUI(field[1])))
			}
		}
	}
	if hierLines := sessionHierarchyDetailsLines(m.sessions, s); len(hierLines) > 0 {
		lines = append(lines, hierLines...)
	}
	if s.CLI == "codex" && s.CodexOptions != nil {
		lines = append(lines, "", "SAVED CODEX OVERRIDES")
		for field, label := range codexOptionLabels {
			value := s.CodexOptions.displayField(field)
			if value == "Inherited" || value == "Inherit" {
				continue
			}
			if field == optionDirectories {
				for _, directory := range s.CodexOptions.WritableDirs {
					lines = append(lines, kv("Writable dir", cleanUI(directory)))
				}
			} else {
				lines = append(lines, kv(label, value))
			}
		}
		if s.CodexOptions.ContextWindow != nil {
			window := m.codexWindow
			if m.routeSessionID == s.ID && window.Tokens > 0 && window.RunToken == s.RunToken && s.Conversation != nil && window.ThreadID == s.Conversation.Reference.Value {
				lines = append(lines, kv("Last usable window", fmt.Sprintf("%d tokens reported by Codex", window.Tokens)))
			} else {
				lines = append(lines, kv("Usable window", "Not observed; see /status in Codex"))
			}
		}
	}
	if s.CLI == "codex" && s.CodexStatus != nil {
		lines = append(lines, codexStatusDetailsLines(s)...)
	}
	if s.CLI == agyClient {
		if s.AGYOptions != nil && !s.AGYOptions.empty() {
			lines = append(lines, "", "SAVED LAUNCH OVERRIDES")
			for _, field := range []int{agyOptionModel, agyOptionEffort, agyOptionMode, agyOptionPermissions, agyOptionSandbox, agyOptionAutoCompact, agyOptionAdditionalDirs, agyOptionStatusLine} {
				value := s.AGYOptions.displayField(field)
				if value == "Inherited" || value == "Inherit" {
					continue
				}
				if field == agyOptionAdditionalDirs {
					for _, directory := range s.AGYOptions.AdditionalDirs {
						lines = append(lines, kv("Additional dir", cleanUI(directory)))
					}
				} else {
					lines = append(lines, kv(agyOptionLabels[field], value))
				}
			}
			lines = append(lines, note("Applied via CLI flags and session env on next launch or resume; settings.json is not modified."))
		} else if s.AGYStatus != nil {
			lines = append(lines, "", "SAVED LAUNCH OVERRIDES", kv("Saved overrides", "Inherited"))
		}
	}
	if s.CLI == agyClient && s.AGYStatus != nil {
		lines = append(lines, agyStatusDetailsLines(s)...)
	}
	lines = append(lines, "", "🔌 CONNECTION", kv("Connection", s.Mode))
	if s.Mode == "magpie" {
		modelLabel := "Selected ID"
		if claudeMagpieSession(s.session) {
			modelLabel = "Model"
			if m.routeSessionID == s.ID && m.route.Reason != "" {
				lines = append(lines, "⚠ "+cleanUI(m.route.Reason))
			}
		} else if joinedCodex(s.session) {
			modelLabel = "Initial model"
		}
		lines = append(lines, kv(modelLabel, s.MagpieModel), kv("Instance", s.InstanceID), kv("Address", orUnknown(s.MagpieURL)))
		if s.ResponsesFormat != "" {
			lines = append(lines, kv("Responses format", s.responsesFormatLabel()))
		}
		if s.InstanceSnapshot != nil {
			lines = append(lines, kv("Recorded config", s.InstanceSnapshot.ConfigDir))
		} else {
			lines = append(lines, kv("Identity", "unknown"))
		}
		if m.routeSessionID == s.ID && m.route.Observed {
			lines = append(lines, "", "🧭 OBSERVED ROUTE")
			if m.route.Main != nil {
				lines = append(lines, routeDetails("Main request", m.route.Main))
			} else {
				lines = append(lines, kv("Main request", "not observed"))
			}
			for _, route := range m.route.Auxiliary {
				lines = append(lines, routeDetails("Auxiliary request", route))
			}
		} else if !claudeMagpieSession(s.session) {
			lines = append(lines, kv("Observed route", "not observed"))
			if m.routeSessionID == s.ID && m.route.Reason != "" {
				lines = append(lines, note(m.route.Reason))
			}
		}
		lines = append(lines, note("An ID does not verify an unchanged destination."), note("Auxiliary calls may use other providers."), note("Audit in Magpie: Usage / Requests"))
	}
	if s.Conversation != nil {
		lines = append(lines, "", "UPSTREAM CONVERSATION", kv("Client", s.Conversation.Reference.Agent), kv("Reference kind", s.Conversation.Reference.Kind), kv("Reference", s.Conversation.Reference.Value), kv("Identity evidence", s.Conversation.Status), kv("Provenance", s.Conversation.Provenance), note("Recovery query: development candidate; query success proves syntax only."))
		if len(s.Conversation.History) > 0 {
			lines = append(lines, kv("Prior transitions", fmt.Sprintf("%d recorded", len(s.Conversation.History))))
			for i := len(s.Conversation.History) - 1; i >= 0; i-- {
				tr := s.Conversation.History[i]
				from, to := shortConversationID(tr.From.Value), shortConversationID(tr.To.Value)
				lines = append(lines, note(fmt.Sprintf("%s  %s → %s (%s)", tr.At.Local().Format("Jan 2 15:04"), from, to, tr.Source)))
			}
		}
		if _, err := savedReferenceForReview(s.session); err == nil {
			lines = append(lines, note("v reviews the saved identity before recovery."))
		}
	}
	lines = append(lines, "", "💬 CONVERSATION", kv("Conversation", orUnknown(sessionConversationID(s.session))), kv("ID source", orUnknown(s.ConversationIDSource)), kv("Writer check", orUnknown(s.WriterLockCheck)))
	lines = append(lines, "", "RECOVERY", kv("Herdr agent", orUnknown(s.HerdrAgentName)), kv("Recovery", orUnknown(s.Recovery)))
	if claudeMagpieSession(s.session) {
		if cmd := exactClaudeRecoveryCommand(s.session); cmd != "" {
			lines = append(lines, kv("Command", cmd))
		}
	}
	if s.HerdrPane != "" && !s.Running {
		lines = append(lines, kv("Previous Herdr pane", s.HerdrPane), note("Enter checks whether the previous run ended before recovery."))
	}
	if sessionHasRecoverableConflictChoice(s) {
		lines = append(lines, note("Press Enter from Sessions to choose which conversation to resume."))
	}
	for _, c := range s.Candidates {
		lines = append(lines, kv("Candidate", c.ID), kv("  Project", orUnknown(c.Directory)))
		if !c.LastSeen.IsZero() {
			lines = append(lines, kv("  Last seen", c.LastSeen.UTC().Format("2006-01-02 15:04:05 UTC")))
		}
	}
	if len(s.Candidates) == 0 {
		for _, id := range s.CandidateIDs {
			lines = append(lines, kv("Candidate", id+" (directory evidence unavailable)"))
		}
	}
	if s.IdentityWarning != "" {
		lines = append(lines, "⚠ Identity: "+s.IdentityWarning)
	}
	if s.NotifyWarning != "" {
		lines = append(lines, "⚠ Notify warning: "+s.NotifyWarning)
	}
	return strings.Join(lines, "\n")
}
func (m harborModel) View() tea.View {
	if m.settings != nil && !m.servicePending {
		return m.settings.View()
	}
	if m.screen == "facet-desk" && m.facets != nil {
		view := mouseView(m.facetView())
		view.ReportFocus = m.facets.isBatchLayout() && m.facets.batch.enabled
		return view
	}
	out, ok := m.hitCache.takeView(m.screen, m.width, m.height, m.rowHover, m.uiHover)
	if !ok {
		page := m.renderedPageUncached()
		out = page.view()
		m.hitCache.publish(m.screen, m.width, m.height, page.uiPageState, uiFrame{view: out, rowHover: m.rowHover, uiHover: m.uiHover})
	}
	view := mouseView(out)
	view.ReportFocus = m.onSessionsHome() && m.facets.batch.enabled
	return view
}

func mouseView(out string) tea.View {
	view := tea.NewView(out)
	view.AltScreen = true
	view.MouseMode = tea.MouseModeAllMotion
	return view
}

func fitBlock(s string, width, height int) string {
	out := []string{}
	for _, line := range strings.Split(s, "\n") {
		line = cleanUI(line)
		trim := strings.TrimLeft(line, " ")
		if hang := len(line) - len(trim) + 2; (strings.HasPrefix(trim, "• ") || strings.HasPrefix(trim, "⚠ ")) && width > hang+10 {
			// Hanging indent keeps wrapped notes aligned under their text.
			parts := strings.Split(ansi.Wrap(line, width, ""), "\n")
			if len(parts) > 1 {
				rest := strings.Split(ansi.Wrap(strings.Join(parts[1:], " "), width-hang, ""), "\n")
				for i := range rest {
					rest[i] = strings.Repeat(" ", hang) + rest[i]
				}
				parts = append(parts[:1], rest...)
			}
			out = append(out, parts...)
			continue
		}
		out = append(out, strings.Split(ansi.Wrap(line, max(1, width), ""), "\n")...)
	}
	if len(out) > height {
		out = out[:height]
		if height > 0 {
			out[height-1] = ansi.Truncate(out[height-1], max(1, width-1), "") + "…"
		}
	}
	return strings.Join(out, "\n")
}

func (m harborModel) helpView() string { return renderHelp(m.width, m.contextHelp()) }

func (m harborModel) confirmView() string {
	model := m.reviewed.MagpieModel
	if (m.action == "resume" || m.action == "query-resume") && joinedCodex(m.reviewed) {
		model = "selection restored by Codex"
	}
	if (m.action == "resume" || m.action == "query-resume") && m.reviewedSelection != nil {
		model = m.reviewedSelection.Model
	}
	lines := []string{}
	if m.isEnterRecovery() {
		for _, candidate := range m.recoveryCandidates {
			lines = append(lines, recoveryCandidateLabel(candidate), recoveryCandidateMeta(candidate))
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
	}
	lines = append(lines, "🚢 "+m.reviewed.Name, "", kv("Project", m.reviewed.WorkingDirectory), kv("Client", orUnknown(m.reviewed.CLI)), kv("Connection", strings.TrimSpace(m.reviewed.Mode+" "+model)))
	if m.showRecoveryCommand() {
		target := m.selectedRecoveryTarget()
		if cmd := firstNonEmpty(exactClaudeRecoveryCommand(target), exactAGYRecoveryCommand(target)); cmd != "" {
			lines = append(lines, kv("Command", cmd))
		}
		if target.ClaudeEnvironment != nil {
			lines = append(lines, kv("Config dir", target.ClaudeEnvironment.ConfigDir))
		}
	}
	if m.reviewed.CLI == agyClient && (m.action == "resume" || m.action == "query-resume" || m.action == "start") {
		if m.reviewed.AGYOptions != nil && !m.reviewed.AGYOptions.empty() {
			lines = append(lines, kv("Saved overrides", agyOptionsValue(m.reviewed.AGYOptions).summary()))
			for _, dir := range m.reviewed.AGYOptions.AdditionalDirs {
				lines = append(lines, kv("Additional dir", cleanUI(dir)))
			}
		} else if m.reviewedAGYStatus != nil {
			lines = append(lines, kv("Saved overrides", "Inherited"))
		}
		if observed := formatAGYObservedModelMode(m.reviewedAGYStatus); observed != "" {
			lines = append(lines, kv("Last observed", observed))
		}
	}
	if m.reviewed.Mode == "local" && (m.action == "resume" || m.action == "query-resume" || m.action == "review-reference") {
		if m.reviewed.CLI == claudeClient {
			if m.reviewedClaudeConnectionChanged {
				lines = append(lines, "⚠ "+claudeConnectionChangedNotice)
			}
			lines = append(lines, note(m.claudeRecoveryNote()))
		} else {
			lines = append(lines, note("Native route or login may have changed; verify both."), note("A provider name does not verify its destination."))
		}
	}
	if m.action == "review-reference" && m.reviewed.Conversation != nil {
		c := m.reviewed.Conversation
		lines = append(lines, kv("Saved source", c.Reference.Source), kv("Saved agent", c.Reference.Agent), kv("Saved kind", c.Reference.Kind), kv("Saved reference", c.Reference.Value), kv("Observation", c.Status))
		if m.reviewed.Mode == "magpie" {
			lines = append(lines, kv("Instance", m.reviewed.InstanceID+" "+m.reviewed.MagpieURL))
			if m.reviewed.InstanceSnapshot != nil {
				lines = append(lines, kv("Recorded config", m.reviewed.InstanceSnapshot.ConfigDir))
			}
		} else if m.nativeReview != "" {
			lines = append(lines, note(m.nativeReview))
		}
		lines = append(lines, "", note("The saved identity is not currently verified. Review the original conversation and connection."), note("Choose Use saved conversation, then Save reviewed reference. This does not resume the conversation."))
		if m.referenceAccepted {
			lines = append(lines, "Saved identity uncertainty explicitly accepted.")
		}
		return strings.Join(lines, "\n")
	}
	if (m.action == "resume" || m.action == "query-resume") && m.reviewed.Mode == "local" && m.reviewed.CLI == "codex" && m.nativeReview != "" {
		lines = append(lines, note(m.nativeReview))
	}
	if m.reviewed.Conversation != nil {
		reference := m.reviewed.Conversation.Reference
		lines = append(lines, kv("Reference kind", orUnknown(reference.Kind)), kv("Conversation", orUnknown(reference.Value)))
	} else {
		lines = append(lines, kv("Conversation", orUnknown(m.reviewed.CodexSessionID)))
	}
	if m.isEnterRecovery() {
		for _, candidate := range m.recoveryCandidates {
			ref := candidate.Reference
			lines = append(lines, "", recoveryCandidateLabel(candidate), kv("Kind", ref.Kind), kv("Reference", ref.Value))
			if candidate.Title != "" {
				lines = append(lines, kv("Title", candidate.Title))
			}
		}
		if m.previousPane.PaneID != "" {
			lines = append(lines, kv("Previous pane", m.previousPane.PaneID), kv("Terminal", m.previousPane.TerminalID))
		}
		if c := m.reviewed.Conversation; c != nil {
			lines = append(lines, kv("Evidence", c.Status+" · "+c.Provenance))
			if c.ObservedReference != nil {
				lines = append(lines, kv("Reported source", c.ObservedReference.Source), kv("Reported reference", c.ObservedReference.Value))
			}
		}
		for _, ref := range m.reviewed.CandidateIDs {
			lines = append(lines, kv("Legacy candidate", ref))
		}
		if m.reviewed.ReportedCodexID != "" {
			lines = append(lines, kv("Legacy reported ID", m.reviewed.ReportedCodexID))
		}
	}
	lines = append(lines, "")
	switch m.action {
	case "close-previous":
		lines = append(lines, "🧹 Close previous idle shell", kv("Pane", m.previousPane.PaneID), note("The original CLI is no longer running."), note("This closes only the inspected shell pane."), note("Conversation history and the Harbor record are kept."))
	case "stop":
		lines = append(lines, "⚡ Stop this process", note("The conversation stays resumable."))
	case stopAndRemoveAction:
		if m.reviewedObservation != nil {
			lines = append(lines, kv("Status", runtimeLabel(*m.reviewedObservation)))
		}
		lines = append(lines, note(m.stopAndRemoveImpact()))
	case "remove":
		lines = append(lines, sessionRemoveImpact(m.reviewed.CLI))
	case "query-resume":
		if m.reviewed.CLI != claudeClient {
			lines = append(lines, "Development query candidate", note("Query proves syntax only. Conversation existence, login and external writers cannot be verified."), note("Resume confirms this saved conversation and connection in one step."))
		}
		fallthrough
	case "resume":
		lines = append(lines, "🚀 Resume this conversation", note("Confirm the intended account and no other writer."))
		if claudeMagpieSession(m.reviewed) {
			lines = append(lines, kv("Instance", m.reviewed.InstanceID+" "+m.reviewed.MagpieURL), note(m.claudeRecoveryNote()))
		} else if m.reviewed.Mode == "magpie" {
			lines = append(lines, kv("Instance", m.reviewed.InstanceID+" "+m.reviewed.MagpieURL), note("Groups may change members; an ID is not proof."), note("Review in Magpie before confirming."))
			if joinedCodex(m.reviewed) {
				lines = append(lines, note("Codex restores the conversation's last model and reasoning setting."))
			}
			if m.reviewedSelection != nil {
				effort := m.reviewedSelection.Effort
				if effort == "" {
					effort = "not recorded; Codex settings may apply"
				}
				lines = append(lines, kv("Session default", m.reviewedSelection.Model), kv("Reasoning", effort))
				if m.selectionFallback {
					lines = append(lines, note("Using Harbor's original model by explicit choice; later Codex changes are unknown."))
				}
			} else if m.selectionReviewErr != nil {
				lines = append(lines, note("Session profile unavailable: "+m.selectionReviewErr.Error()))
				if errors.Is(m.selectionReviewErr, errCodexProfileMissing) {
					lines = append(lines, note("Recorded model may differ. Press b to explicitly choose it, or Esc to cancel."))
				} else {
					lines = append(lines, note("Resolve the profile or identity problem before recovery."))
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

// Clamp the stored offset as well as the rendered page, so one Up always
// moves immediately after repeated Down presses at the end of a document.
func (m harborModel) scrollLimit() int {
	body := ""
	switch m.screen {
	case "error":
		body = "⚠ Something needs your attention\n\n" + m.notice
	case "detail":
		if s, ok := m.selected(); ok {
			body = m.details(s)
		}
	case "help":
		body = m.helpView()
	case "magpie-confirm", "magpie-detail":
		body = m.magpieView()
	case "confirm":
		body = m.confirmView()
	case "new-review", "new-notice", "new-instance-detail":
		body = m.newView()
	}
	return max(0, len(strings.Split(fitBlock(body, max(20, min(140, m.width-4)), 10000), "\n"))-max(1, m.height-7))
}

func routeDetails(label string, value any) string {
	r, ok := value.(routeRecord)
	if !ok {
		return label + "  " + fmt.Sprint(value)
	}
	lines := []string{label, "  Provider/model  " + orUnknown(r.Model)}
	if r.Kind != "" {
		lines = append(lines, "  Kind  "+r.Kind)
	}
	if r.Asked != "" {
		lines = append(lines, "  Requested  "+r.Asked)
	}
	if r.Group != "" {
		lines = append(lines, "  Group  "+r.Group)
	}
	if r.Served != "" {
		lines = append(lines, "  Served model  "+r.Served)
	}
	for _, attempt := range r.Tries {
		lines = append(lines, fmt.Sprintf("  Attempt  %s · HTTP %d", attempt.Model, attempt.Status))
	}
	lines = append(lines, "  Request time  unavailable from route endpoint")
	return strings.Join(lines, "\n")
}

func (m harborModel) deleteDetails() string  { return historyRemovalExplanation }
func (m harborModel) deleteScrollLimit() int { return 0 }

func kvStyled(label, styledValue string) string {
	return paint(fg("text"), label+strings.Repeat(" ", max(2, 16-ansi.StringWidth(label)))) + styledValue
}

func agyStatusDetailsLines(s sessionView) []string {
	snap := s.AGYStatus
	if snap == nil {
		return nil
	}
	lines := []string{"", "ANTIGRAVITY STATUS"}
	if snap.Model != nil {
		modelVal := formatAGYModelDisplay(snap.Model)
		if snap.Model.ID != "" && snap.Model.DisplayName != "" && snap.Model.ID != snap.Model.DisplayName {
			modelVal += " (" + cleanUI(snap.Model.ID) + ")"
		}
		if snap.Model.Effort != "" {
			modelVal += " · effort " + cleanUI(snap.Model.Effort)
		}
		lines = append(lines, kv("Observed model", modelVal))
	}
	if mode := strings.TrimSpace(cleanUI(snap.CycleMode)); mode != "" {
		lines = append(lines, kv("Observed mode", mode))
	}
	if snap.Context != nil && snap.Context.UsedPercentage != nil {
		ctxVal := fmt.Sprintf("%.1f%%", *snap.Context.UsedPercentage)
		if snap.Context.ContextWindowSize > 0 {
			ctxVal += fmt.Sprintf(" of %s window", formatCompactTokenCount(snap.Context.ContextWindowSize))
		}
		lines = append(lines, kv("Context", ctxVal))
	} else {
		lines = append(lines, kv("Context", "--"))
	}
	lines = append(lines,
		kv("Session cache", formatAGYOverallCacheSummary(snap.Cache)),
		kv("Turn cache", formatAGYCacheSummary(snap.Cache, true)),
		kv("Cache hit", formatAGYOverallOrTurnCacheSummary(snap.Cache, true)),
	)
	now := time.Now()
	for _, key := range sortedAGYQuotaKeys(snap.Quota) {
		b := snap.Quota[key]
		label := "Quota (" + agyQuotaBucketLabel(key, b) + ")"
		if b.Label == "" {
			if groupID, window, ok := agyCanonicalQuotaKey(key); ok {
				name, _ := agyQuotaGroupMeta(groupID)
				label = "Quota " + name + " " + window
			}
		}
		reset := formatAGYQuotaResetAt(b, snap.UpdatedAt, now)
		resetSuffix := ""
		if reset != "" {
			resetSuffix = paint(fg("muted"), " · "+reset)
		} else if agyQuotaIsFullAvailable(b, snap.UpdatedAt, now) {
			resetSuffix = paint(fg("muted"), " · Quota available")
		}
		switch {
		case b.Disabled:
			lines = append(lines, kvStyled(label, paint(fg("muted"), "disabled")+resetSuffix))
		case b.RemainingFraction != nil:
			pctText := fmt.Sprintf("%d%%", agyQuotaFractionPercent(*b.RemainingFraction))
			role := agyQuotaFractionRole(*b.RemainingFraction)
			lines = append(lines, kvStyled(label, paint(fg(role), pctText)+resetSuffix))
		case b.RemainingAmount != nil:
			lines = append(lines, kvStyled(label, paint(fg("value"), formatAGYQuotaAmount(*b.RemainingAmount, b.Unit))+resetSuffix))
		}
	}
	if snap.Email != "" {
		acct := cleanUI(snap.Email)
		if snap.PlanTier != "" {
			acct += " · " + cleanUI(snap.PlanTier)
		}
		lines = append(lines, kv("Account", acct))
	}
	if snap.AgentState != "" {
		lines = append(lines, kv("Agent state", cleanUI(snap.AgentState)))
	}
	if snap.ConversationTitle != "" {
		lines = append(lines, kv("Reported title", cleanUI(snap.ConversationTitle)))
	}
	if snap.ConversationID != "" {
		lines = append(lines, kv("Reported ID", cleanUI(snap.ConversationID)))
	}
	if !snap.UpdatedAt.IsZero() {
		lines = append(lines, kv("Status updated", snap.UpdatedAt.Local().Format("2006-01-02 15:04:05")))
	}
	if mismatch := agyStatusConversationMismatch(s); mismatch != "" {
		lines = append(lines, "⚠ Status mismatch: "+mismatch)
	}
	return lines
}

func codexStatusDetailsLines(s sessionView) []string {
	snap := s.CodexStatus
	if snap == nil {
		return nil
	}
	lines := []string{"", "CODEX STATUS"}
	if snap.Model != nil {
		if m := formatCodexStatusModelDisplay(snap.Model); m != "" {
			lines = append(lines, kv("Observed model", m))
		}
		if tier := strings.TrimSpace(cleanUI(snap.Model.ServiceTier)); tier != "" {
			lines = append(lines, kv("Service tier", tier))
		}
	}
	if snap.Context != nil && snap.Context.UsedPercentage != nil {
		ctxVal := fmt.Sprintf("%d%%", *snap.Context.UsedPercentage)
		if snap.Context.ContextWindowSize > 0 {
			ctxVal += fmt.Sprintf(" of %s window", formatCompactTokenCount(snap.Context.ContextWindowSize))
		}
		lines = append(lines, kv("Context", ctxVal))
	} else {
		lines = append(lines, kv("Context", "--"))
	}
	if snap.Cache.OverallAvailable {
		lines = append(lines, kv("Session cache", fmt.Sprintf("%d%%", snap.Cache.OverallPercent)))
	} else {
		lines = append(lines, kv("Session cache", "--"))
	}
	if snap.Cache.TurnAvailable {
		lines = append(lines, kv("Turn cache", fmt.Sprintf("%d%%", snap.Cache.TurnPercent)))
	} else {
		lines = append(lines, kv("Turn cache", "--"))
	}
	switch snap.Billing.Kind {
	case "official":
		if snap.Billing.Rem5h != nil {
			pct := fmt.Sprintf("%d%% left", roundQuotaPercent(*snap.Billing.Rem5h))
			lines = append(lines, kvStyled("Codex 5h", paint(fg(codexQuotaRemainingRole(*snap.Billing.Rem5h)), pct)))
		}
		if snap.Billing.Rem7d != nil {
			pct := fmt.Sprintf("%d%% left", roundQuotaPercent(*snap.Billing.Rem7d))
			lines = append(lines, kvStyled("Codex 7d", paint(fg(codexQuotaRemainingRole(*snap.Billing.Rem7d)), pct)))
		}
	case "magpie_balance":
		if snap.Billing.ProviderLabel != "" && snap.Billing.BalanceText != "" {
			lines = append(lines, kv("Billing", cleanUI(snap.Billing.ProviderLabel+" "+snap.Billing.BalanceText+" balance")))
		}
	case "magpie_quota":
		if snap.Billing.ProviderLabel != "" {
			if snap.Billing.Rem5h != nil {
				pct := fmt.Sprintf("%d%% left", roundQuotaPercent(*snap.Billing.Rem5h))
				lines = append(lines, kvStyled(cleanUI(snap.Billing.ProviderLabel)+" 5h", paint(fg(codexQuotaRemainingRole(*snap.Billing.Rem5h)), pct)))
			}
			if snap.Billing.Rem7d != nil {
				pct := fmt.Sprintf("%d%% left", roundQuotaPercent(*snap.Billing.Rem7d))
				lines = append(lines, kvStyled(cleanUI(snap.Billing.ProviderLabel)+" 7d", paint(fg(codexQuotaRemainingRole(*snap.Billing.Rem7d)), pct)))
			}
		}
	case "magpie_unknown":
		if snap.Billing.ProviderLabel != "" {
			lines = append(lines, kv("Billing", cleanUI(snap.Billing.ProviderLabel)+" balance unavailable"))
		}
	case "waiting":
		lines = append(lines, kv("Billing", "Waiting for route"))
	}
	if snap.ThreadID != "" {
		lines = append(lines, kv("Thread ID", cleanUI(snap.ThreadID)))
	}
	if !snap.UpdatedAt.IsZero() {
		lines = append(lines, kv("Status updated", snap.UpdatedAt.Local().Format("2006-01-02 15:04:05")))
	}
	return lines
}
