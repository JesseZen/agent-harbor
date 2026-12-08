package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

func candidateRunPlan(s session, env []string) (runPlan, error) {
	token := make([]byte, 24)
	if _, err := rand.Read(token); err != nil {
		return runPlan{}, err
	}
	home := environmentValue(env, "CODEX_HOME")
	if home == "" {
		home = filepath.Join(environmentValue(env, "HOME"), ".codex")
	}
	home, err := filepath.Abs(home)
	if s.CLI != "codex" {
		home = ""
	}
	return runPlan{Profile: s.Profile, SessionID: s.ID, Token: hex.EncodeToString(token), Home: home}, err
}

func activeDuplicateConversation(all []session, self session, ref herdrIdentity) bool {
	for _, other := range all {
		if other.ID == self.ID || other.CLI != self.CLI {
			continue
		}
		if self.CLI != claudeClient && self.Profile != nil && other.Profile != nil && *self.Profile != *other.Profile {
			continue
		}
		if !processGroupActive(other.ProcessGroup) && !sessionLaunchPending(other) {
			continue
		}
		if self.CLI == claudeClient && other.Conversation != nil && other.Conversation.LiveReference != nil {
			if *other.Conversation.LiveReference == ref {
				return true
			}
			continue
		}
		if other.Conversation != nil && (other.Conversation.Reference == ref ||
			self.CLI == claudeClient && other.Conversation.Status == "conflict" &&
				other.Conversation.ObservedReference != nil && *other.Conversation.ObservedReference == ref) {
			return true
		}
		if self.CLI == "codex" && ref.Kind == "id" && other.CodexSessionID != "" && other.CodexSessionID == ref.Value {
			return true
		}
	}
	return false
}

// Installation and hook enablement are not identity evidence. Only a fresh
// pane report in this run can establish the Conversation reference. When
// resuming a previously verified Conversation, retain that verified reference
// if the client does not emit a new hook report and no conflict or transport
// failure occurs (Claude and Antigravity require a fresh startup report).
// Within a verified foreground run, a clean in-window switch
// to another valid Conversation automatically updates the recovery target while
// preserving transition history, unless another active session owns it.
type paneIdentityReader func(context.Context, string, string, string) (*herdrIdentity, error)

var readRunPaneIdentity paneIdentityReader = paneIdentity

func candidateIdentityCapture(id, token, client string, startup *conversationEvidence, skipIdentity bool) (func(), func() error) {
	return candidateIdentityCaptureWithReader(id, token, client, startup, skipIdentity, readRunPaneIdentity)
}

func candidateIdentityCaptureWithReader(id, token, client string, startup *conversationEvidence, skipIdentity bool, read paneIdentityReader) (func(), func() error) {
	pane, socket := os.Getenv("HERDR_PANE_ID"), os.Getenv("HERDR_SOCKET_PATH")
	socketID := socketIdentity(socket)
	warning := "Conversation identity not reported; inspect this Profile's client integration and hook trust."

	validContext := pane != "" && socketID != "" && os.Getenv("HERDR_PLUGIN_ID") == "agent-harbor.bridge" && (os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") == client || os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") == "session")
	if !validContext {
		warning = "Official identity observation unavailable: missing managed pane/socket context; reopen in managed Herdr and review recovery."
	}
	var initial *herdrIdentity
	var initialErr error
	if validContext && !skipIdentity {
		initial, initialErr = read(context.Background(), socket, pane, socketID)
	}
	// Initial nonempty identity may be stale or merely agent.start launch arguments.
	// Keep it visible but do not convert it into verified observation.
	baselineUnknown := initialErr != nil || initial != nil
	blocked := initial != nil || errors.Is(initialErr, errPaneAssociation)
	observedThisRun, conflictObservedThisRun, finishing := false, false, false
	baselineConfirmedThisRun := false
	var conflictRef *herdrIdentity
	var conflictWarning string
	var agyCapture agyIdentityCapture
	finalReadUnresolved := false
	var codexActivity codexActivityObserver
	var activityCandidate session
	update := func(ref *herdrIdentity, state string) (session, error) {
		var nameCandidate session
		err := withSessions(func(all []session) ([]session, error) {
			for i := range all {
				s := &all[i]
				if s.ID != id {
					continue
				}
				if s.RunToken != token {
					return nil, nil
				} // a newer run or explicit choice owns the record
				if !finishing && state != "pending" && (s.AutoNameSync || s.AutoNamePending) {
					defer func() { nameCandidate = *s }()
				}
				before, _ := json.Marshal(*s)
				commit := func() ([]session, error) {
					after, _ := json.Marshal(*s)
					if bytes.Equal(before, after) {
						return nil, nil
					}
					return all, nil
				}
				if s.Conversation != nil && s.Conversation.PrimarySelection != nil && s.Conversation.PrimarySelection.RunToken == token {
					if !observeAfterPrimarySelection(s, ref) {
						return nil, nil
					}
					return commit()
				}
				prevWarning := s.IdentityWarning
				s.IdentityWarning = warning
				currentSocket := socketIdentity(socket)
				recordChanged := s.ProcessGroup != 0 && (s.HerdrPane != pane || s.HerdrSocket != socket || s.CLI == claudeClient && s.HerdrSocketIdentity != socketID)
				if !validContext || currentSocket != socketID || recordChanged {
					state = "association_lost"
					// Missing transport invalidates observation until a fresh same-run
					// report. A different instance or association requires explicit review.
					finalReadUnresolved = true
					if !validContext || (currentSocket != "" || client == claudeClient) && currentSocket != socketID || recordChanged {
						blocked = true
					}
					ref = nil
				}
				if s.CLI == claudeClient && s.ProcessGroup > 0 && ref != nil {
					facts, err := readProcessFacts(s.ProcessGroup)
					if err == nil && !profileProcessMatches(*s, facts) {
						state = "association_lost"
						blocked = true
						finalReadUnresolved = true
						ref = nil
					}
				}
				if ref != nil && !validClientReference(s.CLI, *ref) {
					state = "invalid_report"
					ref = nil
				}
				var liveRef *herdrIdentity
				if s.CLI == claudeClient && !finishing && state != "pending" {
					liveRef = ref
				}
				if s.Conversation != nil {
					s.Conversation.LiveReference = liveRef
				}
				now := time.Now().UTC()
				agySnap := agyCapture.loadSnapshotIfNeeded(*s, ref, state, finishing)
				if agyCapture.reconcile(all, s, ref, agySnap, state, prevWarning, warning, pane, socketID, token, now, baselineUnknown, &blocked, &observedThisRun, &conflictObservedThisRun, &finalReadUnresolved, &conflictRef, &conflictWarning) {
					return commit()
				}
				if ref == nil {
					// Herdr clears agent_session when a client exits. A final
					// empty report does not erase a fresh same-run acceptance
					// or a conflict already recorded in this run; socket loss
					// and read failures still gate recovery.
					if finishing && observedThisRun && !blocked && !finalReadUnresolved && state == "missing" && s.Conversation != nil {
						if !agyApplyFinishingMismatch(s, agySnap) {
							s.Conversation.Status = "observed"
							s.Recovery = "ready"
							s.IdentityWarning = ""
						}
						return commit()
					}
					if conflictObservedThisRun && !finalReadUnresolved && state == "missing" && s.Conversation != nil {
						s.Conversation.Status = "conflict"
						if conflictRef != nil {
							recordConflictEvidence(s.Conversation, *conflictRef, now)
						}
						s.Recovery = "needs_review"
						if conflictWarning != "" {
							s.IdentityWarning = conflictWarning
						} else {
							s.IdentityWarning = prevWarning
						}
						return commit()
					}
					// Codex 0.169+ does not re-emit SessionStart when launched via
					// resume. Preserve a verified startup reference while the pane
					// stays quiet and healthy; transport loss or conflicts still gate.
					// Antigravity requires a fresh same-ID PreInvocation report to
					// confirm recovery and stays unconfirmed if no prompt ran.
					if s.CLI == "codex" && startup != nil && !blocked && !finalReadUnresolved && (state == "pending" || state == "missing") && s.Conversation != nil && s.Conversation.Reference == startup.Reference && s.ReportedCodexID == "" {
						s.Conversation.Status = startup.Status
						s.Recovery = "ready"
						s.IdentityWarning = ""
						return commit()
					}
					if finalReadUnresolved && state == "missing" {
						state = "final_observation_unavailable"
					}
					if s.CLI == agyClient && startup != nil && s.Conversation != nil {
						s.IdentityWarning = "Recovery was not confirmed by a fresh Antigravity PreInvocation hook report; saved conversation retained for review."
					} else if s.CLI == claudeClient && startup != nil && !observedThisRun && s.Conversation != nil {
						s.IdentityWarning = "Recovery was not confirmed by a fresh Claude SessionStart hook report; saved conversation retained for review."
					} else {
						s.IdentityWarning += " Observation: " + state + "; review recovery."
					}
					s.Recovery = "needs_review"
					if s.Conversation != nil {
						s.Conversation.Status = state
					}
					return commit()
				}
				expected := s.Conversation
				sameObservation := expected != nil && expected.Status == "observed" && expected.Reference == *ref && expected.RunToken == token && expected.Pane == pane && expected.SocketIdentity == socketID
				differs := (expected != nil && expected.Reference != *ref) || (s.CodexSessionID != "" && (ref.Kind != "id" || ref.Value != s.CodexSessionID))
				if conflictObservedThisRun && !differs {
					// Once a differing conversation was observed in this run, a later
					// same-ID report must not downgrade the conflict or erase the
					// conflicting ObservedReference before explicit user review.
					finalReadUnresolved = false
					s.Recovery = "needs_review"
					if s.Conversation != nil {
						s.Conversation.Status = "conflict"
						if conflictRef != nil {
							recordConflictEvidence(s.Conversation, *conflictRef, now)
						}
					}
					if conflictWarning != "" {
						s.IdentityWarning = conflictWarning
					} else {
						s.IdentityWarning = prevWarning
					}
					return commit()
				}
				if agyCapture.protectConflict(s, ref, agySnap, conflictObservedThisRun, differs, conflictRef, conflictWarning, prevWarning) {
					return commit()
				}
				duplicateActive := activeDuplicateConversation(all, *s, *ref)
				validFollowRef := s.CLI != "codex" || (ref.Kind == "id" && validCodexID(ref.Value))
				legacyConflict := (expected != nil && expected.Status == "conflict") || s.ReportedCodexID != ""
				canFollow := s.CLI != agyClient && differs && !baselineUnknown && !blocked && !legacyConflict && validFollowRef && !duplicateActive
				wrongClaudeStartup := s.CLI == claudeClient && startup != nil && !baselineConfirmedThisRun && *ref != startup.Reference
				if s.CLI == claudeClient {
					canFollow = canFollow && baselineConfirmedThisRun && !conflictObservedThisRun
				}
				status := "observed"
				if s.CLI == claudeClient && state != "pending" && (wrongClaudeStartup || duplicateActive) {
					status = "conflict"
					blocked = true
					conflictObservedThisRun = true
				} else if baselineUnknown {
					status = "initial_unverified"
				} else if differs && !canFollow {
					status = "conflict"
					blocked = true
					conflictObservedThisRun = true
				} else if blocked || (s.CLI == agyClient && duplicateActive) {
					status = "initial_unverified"
					blocked = true
				}
				if expected == nil {
					s.Version = 3
					s.Conversation = &conversationEvidence{Reference: *ref, LiveReference: liveRef, Provenance: "herdr-pane-observation", ObservedAt: now, Pane: pane, SocketIdentity: socketID, RunToken: token, Status: status}
				} else if canFollow {
					prev := expected.Reference
					if prev.Value == "" && s.CodexSessionID != "" {
						prev = herdrIdentity{Source: "herdr:codex", Agent: s.CLI, Kind: "id", Value: s.CodexSessionID}
					}
					s.Version = 3
					s.Conversation.History = appendConversationHistory(s.Conversation.History, conversationTransition{
						From:     prev,
						To:       *ref,
						At:       now,
						Source:   "herdr-hook",
						RunToken: token,
					})
					s.Conversation.Reference = *ref
					s.Conversation.Provenance = "herdr-pane-observation"
					s.Conversation.Status = "observed"
				} else {
					s.Conversation.Status = status
				}
				s.Conversation.ObservedReference = ref
				if status == "observed" {
					if s.CLI == claudeClient && !baselineUnknown && !blocked && (startup == nil || *ref == startup.Reference) {
						baselineConfirmedThisRun = true
					}
					observedThisRun = true
					finalReadUnresolved = false
					// Repeated reports of the same accepted run/context are not new
					// evidence. Preserve approvals until meaningful evidence changes.
					if !sameObservation {
						s.Conversation.ObservedAt = now
					}
					s.Conversation.RunToken = token
					s.Conversation.Pane = pane
					s.Conversation.SocketIdentity = socketID
					if s.CLI == "codex" && ref.Kind == "id" {
						s.CodexSessionID = ref.Value
						activityCandidate = *s
					}
					s.ConversationIDSource = "herdr-hook"
					if !finishing || !agyApplyFinishingMismatch(s, agySnap) {
						s.Recovery = "ready"
						s.IdentityWarning = ""
					}
					if canFollow {
						clearConflictEvidence(s.Conversation)
						s.ReportedCodexID = ""
						s.CandidateIDs = nil
						s.Candidates = nil
						if startup != nil {
							copy := *s.Conversation
							startup = &copy
						}
					}
				} else {
					s.Recovery = "needs_review"
					if duplicateActive {
						s.IdentityWarning = "Conversation is already active in another session; inspect details and review recovery."
					} else {
						s.IdentityWarning = "Pane identity is initial/unverified or changed; inspect the active conversation in the pane (or 'ah show " + s.ID + "'), then stop the session to pick a target in Harbor Sessions (Enter) or run 'ah reassociate'."
					}
					if status == "conflict" {
						finalReadUnresolved = false
						copied := *ref
						conflictRef = &copied
						conflictWarning = s.IdentityWarning
						recordConflictEvidence(s.Conversation, copied, now)
					}
					if s.CLI == "codex" && ref.Kind == "id" && ref.Value != s.CodexSessionID {
						s.ReportedCodexID = ref.Value
					}
				}
				return commit()
			}
			return nil, nil
		})
		return nameCandidate, err
	}
	var captureErr error
	var hookTracker workspaceHookTracker
	active := false
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	sample := func(ctx context.Context) {
		if skipIdentity {
			if socketIdentity(socket) == socketID {
				observeWorkspaceHooksSample(&hookTracker, id, token, client, socket, pane)
			}
			return
		}
		var ref *herdrIdentity
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			ref, err = read(ctx, socket, pane, socketID)
			if ctx.Err() != nil {
				return
			}
			if err == nil || errors.Is(err, errPaneAssociation) {
				break
			}
		}
		if err == nil && ref == nil && !blocked {
			baselineUnknown = false
		}
		if errors.Is(err, errPaneAssociation) {
			blocked = true
		}
		state := "missing"
		if err != nil {
			// An exhausted periodic read can race with client exit. Only a
			// fresh identity report can resolve it; an empty final read cannot.
			finalReadUnresolved = true
			state = "observation_unavailable"
		}
		activityCandidate = session{}
		nameCandidate, updateErr := update(ref, state)
		if updateErr != nil {
			captureErr = updateErr
		} else if activityCandidate.ID != "" {
			at := codexActivity.latest(activityCandidate, time.Now())
			if err := recordCodexUserActivity(activityCandidate, at); err != nil {
				captureErr = err
			}
		}
		if !finishing && err == nil {
			if updateErr == nil && nameCandidate.ID != "" {
				syncAutomaticSessionName(nameCandidate)
			}
			observeWorkspaceHooksSample(&hookTracker, id, token, client, socket, pane)
		}
	}
	activate := func() {
		active = true
		if !skipIdentity {
			_, captureErr = update(initial, "pending")
		}
		if !validContext {
			close(done)
			return
		}
		go func() {
			defer close(done)
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					sample(ctx)
				}
			}
		}()
	}
	return activate, func() error {
		if !active {
			cancel()
			return nil
		}
		if !validContext {
			cancel()
			return captureErr
		}
		cancel()
		<-done
		if skipIdentity {
			return nil
		}
		finishing = true
		// A bounded final window catches short sessions and slightly late hook reports.
		for attempt := 0; attempt < 3; attempt++ {
			sample(context.Background())
			if attempt < 2 {
				time.Sleep(150 * time.Millisecond)
			}
		}
		return captureErr
	}
}

// observeWorkspaceHooksSample observes pane activity transitions and dispatches
// enabled Harbor workspace hooks ("idle" / "blocked") asynchronously. It exits
// immediately on a fast os.Stat check when no workspace hooks are enabled, and
// isolates all errors so identity capture and recovery state are never affected.
func observeWorkspaceHooksSample(tracker *workspaceHookTracker, id, token, client, socket, pane string) {
	if tracker == nil || socket == "" || pane == "" {
		return
	}
	root, err := bridgeHome()
	if err != nil || !hasEnabledWorkspaceHooks(root) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var status string
	var focused bool
	var tabID string

	var paneResp struct {
		Pane struct {
			ID          string `json:"pane_id"`
			Tab         string `json:"tab_id"`
			AgentStatus string `json:"agent_status"`
			Focused     bool   `json:"focused"`
			Active      bool   `json:"active"`
		} `json:"pane"`
	}
	if err := agentRPCContext(ctx, socket, "pane.get", map[string]any{"pane_id": pane}, &paneResp); err == nil && paneResp.Pane.ID == pane {
		status = paneResp.Pane.AgentStatus
		focused = paneResp.Pane.Focused || paneResp.Pane.Active
		tabID = paneResp.Pane.Tab
	}
	if status == "" {
		if _, agents, err := herdrAgentSnapshotOnSocket(ctx, socket); err == nil {
			for _, a := range agents {
				if a.Pane == pane {
					status = a.Activity
					if tabID == "" {
						tabID = a.Tab
					}
					break
				}
			}
		}
	}
	if status == "" {
		return
	}
	event, durationMs, ok := tracker.Observe(status, focused, time.Now())
	if !ok {
		return
	}
	sessionName := ""
	project := ""
	if s, err := getSession(id); err == nil && (token == "" || s.RunToken == token) {
		sessionName = s.Name
		project = s.WorkingDirectory
		if tabID == "" {
			tabID = s.HerdrTab
		}
		if client == "" {
			client = s.CLI
		}
	}
	if tabID == "" {
		tabID = os.Getenv("HERDR_TAB_ID")
	}
	dispatchWorkspaceHooksAsync(root, workspaceHookEvent{
		Event:       event,
		SessionID:   id,
		SessionName: sessionName,
		Client:      client,
		Project:     project,
		PaneID:      pane,
		TabID:       tabID,
		DurationMs:  durationMs,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
	}, focused, os.Environ())
}
