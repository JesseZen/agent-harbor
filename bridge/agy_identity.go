package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const agyDefaultConflictWarning = "Pane identity is initial/unverified or changed; inspect the active conversation in the pane (or 'ah show'), then stop the session to pick a target in Harbor Sessions (Enter) or run 'ah reassociate'."

func agySnapshotSeenID(snap *agyStatusSnapshot, id string) bool {
	if snap == nil || id == "" {
		return false
	}
	if strings.TrimSpace(snap.ConversationID) == id {
		return true
	}
	return slices.Contains(snap.SeenConversationIDs, id)
}

// agyForegroundSuppressesDiff reports whether the live run's statusLine snapshot
// establishes that the foreground TUI is currently displaying savedConvID and has
// never displayed candidateConvID, meaning candidateConvID came from an in-process
// background subagent or workflow rather than a foreground TUI conversation switch.
func agyForegroundSuppressesDiff(snap *agyStatusSnapshot, sessionID, runToken, savedConvID, candidateConvID string) bool {
	if snap == nil || sessionID == "" || runToken == "" || savedConvID == "" || candidateConvID == "" || candidateConvID == savedConvID {
		return false
	}
	if snap.SessionID != sessionID || snap.RunToken != runToken {
		return false
	}
	if strings.TrimSpace(snap.ConversationID) != savedConvID {
		return false
	}
	return !agySnapshotSeenID(snap, candidateConvID)
}

func agySubagentReferenceSuppressed(s session, ref *herdrIdentity, snap *agyStatusSnapshot) bool {
	if s.CLI != agyClient || s.ID == "" || s.RunToken == "" || s.Conversation == nil {
		return false
	}
	if s.Conversation.Status == "conflict" || s.Conversation.Status == "invalid_report" || recoveryConflict(s) {
		return false
	}
	if ref == nil || !validClientReference(agyClient, s.Conversation.Reference) || !validClientReference(agyClient, *ref) {
		return false
	}
	if *ref == s.Conversation.Reference {
		return false
	}
	if snap == nil {
		snap = loadSessionAGYStatus(s)
	}
	return agyForegroundSuppressesDiff(snap, s.ID, s.RunToken, s.Conversation.Reference.Value, ref.Value)
}

func canonicalAGYRuntimeObservation(v sessionView, r runtimeObservation) runtimeObservation {
	if !v.External && r.Presence == "observed" && r.RunVerified && v.Conversation != nil &&
		v.Conversation.Status == "observed" && v.Conversation.RunToken == v.RunToken &&
		v.Conversation.SocketIdentity == r.Instance && v.Conversation.Pane == v.HerdrPane &&
		agySubagentReferenceSuppressed(v.session, r.Reference, v.AGYStatus) {
		ref := v.Conversation.Reference
		r.Associated = true
		r.RunVerified = false
		r.Reference = &ref
	}
	return r
}

type agyIdentityCapture struct {
	ignoredRefs  []herdrIdentity
	seenHookRefs []herdrIdentity
}

func appendBoundedIdentity(list []herdrIdentity, r herdrIdentity) []herdrIdentity {
	if slices.Contains(list, r) {
		return list
	}
	if len(list) < agyMaxSeenConversations {
		return append(list, r)
	}
	return append(list[:1], append(list[2:], r)...)
}

func setAGYInitialEvidence(s *session, ref, observed herdrIdentity, status, recovery, warn string, fromHook bool, now time.Time, pane, socketID, token string) {
	obsCopy := observed
	s.Version = 3
	s.Conversation = &conversationEvidence{
		Reference:         ref,
		ObservedReference: &obsCopy,
		Provenance:        "herdr-pane-observation",
		ObservedAt:        now,
		Pane:              pane,
		SocketIdentity:    socketID,
		RunToken:          token,
		Status:            status,
	}
	if status == "conflict" && !sameConversationTarget(ref, obsCopy) {
		recordConflictEvidence(s.Conversation, obsCopy, now)
	}
	if fromHook {
		s.ConversationIDSource = "herdr-hook"
	}
	s.Recovery = recovery
	s.IdentityWarning = warn
}

func agyApplyFinishingMismatch(s *session, snap *agyStatusSnapshot) bool {
	if s.CLI != agyClient || s.Conversation == nil || snap == nil {
		return false
	}
	fgID := strings.TrimSpace(snap.ConversationID)
	if fgID == "" || fgID == s.Conversation.Reference.Value {
		return false
	}
	s.Conversation.Status = "pending"
	s.Recovery = "needs_review"
	s.IdentityWarning = fmt.Sprintf("statusLine conversation %s differs from saved %s; review recovery before continuing.", shortConversationID(fgID), shortConversationID(s.Conversation.Reference.Value))
	return true
}

func (c *agyIdentityCapture) loadSnapshotIfNeeded(s session, ref *herdrIdentity, state string, finishing bool) *agyStatusSnapshot {
	if s.CLI != agyClient || state == "association_lost" || state == "invalid_report" {
		return nil
	}
	if s.Conversation == nil || len(c.ignoredRefs) > 0 || len(c.seenHookRefs) > 0 || finishing || (ref != nil && *ref != s.Conversation.Reference) {
		return loadSessionAGYStatus(s)
	}
	return nil
}

// reconcile handles AGY foreground statusLine alignment, in-process subagent/workflow
// suppression, and delayed conflict promotion. Returns handled=true when s is finalized
// for this sample and candidateIdentityCapture should commit immediately.
func (c *agyIdentityCapture) reconcile(
	all []session, s *session, ref *herdrIdentity, snap *agyStatusSnapshot,
	state, prevWarning, baseWarning, pane, socketID, token string,
	now time.Time, baselineUnknown bool,
	blocked, observedThisRun, conflictObservedThisRun, finalReadUnresolved *bool,
	conflictRef **herdrIdentity, conflictWarning *string,
) bool {
	if s.CLI != agyClient || state == "association_lost" || state == "invalid_report" {
		return false
	}

	// 1. Promote a previously suppressed ID once statusLine confirms it appeared in foreground.
	if s.Conversation != nil && !*conflictObservedThisRun && snap != nil && len(c.ignoredRefs) > 0 {
		for idx := len(c.ignoredRefs) - 1; idx >= 0; idx-- {
			if agySnapshotSeenID(snap, c.ignoredRefs[idx].Value) {
				copied := c.ignoredRefs[idx]
				*blocked = true
				*conflictObservedThisRun = true
				*finalReadUnresolved = false
				*conflictRef = &copied
				*conflictWarning = agyDefaultConflictWarning
				recordConflictEvidence(s.Conversation, copied, now)
				s.Recovery = "needs_review"
				s.IdentityWarning = agyDefaultConflictWarning
				if ref == nil || *ref == s.Conversation.Reference || *ref == copied || !agySnapshotSeenID(snap, ref.Value) {
					return true
				}
				break
			}
		}
	}

	if *conflictObservedThisRun {
		return false
	}

	// 2. Initial bind (s.Conversation == nil): require foreground statusLine confirmation and never fabricate non-Herdr references.
	if s.Conversation == nil {
		if baselineUnknown || *blocked {
			if ref != nil && (snap == nil || !agySnapshotSeenID(snap, ref.Value)) {
				s.Recovery = "needs_review"
				s.IdentityWarning = agyDefaultConflictWarning
				return true
			}
			return false
		}
		if ref != nil {
			c.seenHookRefs = appendBoundedIdentity(c.seenHookRefs, *ref)
		}
		fgID := ""
		if snap != nil {
			fgID = strings.TrimSpace(snap.ConversationID)
		}
		if fgID == "" {
			if len(c.seenHookRefs) > 0 {
				s.Recovery = "needs_review"
				s.IdentityWarning = "Waiting for foreground Antigravity statusLine confirmation; review recovery if the session exited immediately."
				return true
			}
			return false
		}
		var matched []herdrIdentity
		for _, seen := range c.seenHookRefs {
			if agySnapshotSeenID(snap, seen.Value) {
				matched = append(matched, seen)
			} else {
				c.ignoredRefs = appendBoundedIdentity(c.ignoredRefs, seen)
			}
		}
		switch {
		case len(matched) == 0:
			if ref != nil {
				s.IdentityWarning = prevWarning
				return true
			}
			return false
		case len(matched) >= 2:
			first, last := matched[0], matched[len(matched)-1]
			*blocked, *conflictObservedThisRun, *finalReadUnresolved = true, true, false
			*conflictRef, *conflictWarning = &last, agyDefaultConflictWarning
			setAGYInitialEvidence(s, first, last, "conflict", "needs_review", agyDefaultConflictWarning, false, now, pane, socketID, token)
			return true
		default:
			only := matched[0]
			if ref != nil && *ref == only {
				*finalReadUnresolved = false
			}
			switch {
			case activeDuplicateConversation(all, *s, only):
				*blocked = true
				setAGYInitialEvidence(s, only, only, "initial_unverified", "needs_review", "Conversation is already active in another session; inspect details and review recovery.", false, now, pane, socketID, token)
			case fgID != only.Value:
				*observedThisRun = true
				warn := fmt.Sprintf("statusLine conversation %s differs from saved %s; review recovery before continuing.", shortConversationID(fgID), shortConversationID(only.Value))
				setAGYInitialEvidence(s, only, only, "pending", "needs_review", warn, true, now, pane, socketID, token)
			case len(snap.SeenConversationIDs) > 1:
				*observedThisRun = true
				setAGYInitialEvidence(s, only, only, "pending", "needs_review", "Multiple foreground conversations were opened before initial identity capture; review recovery.", true, now, pane, socketID, token)
			case *finalReadUnresolved:
				setAGYInitialEvidence(s, only, only, "final_observation_unavailable", "needs_review", baseWarning+" Observation: final_observation_unavailable; review recovery.", true, now, pane, socketID, token)
			default:
				*observedThisRun = true
				setAGYInitialEvidence(s, only, only, "observed", "ready", "", true, now, pane, socketID, token)
			}
			return true
		}
	}

	// 3. Bound session (s.Conversation != nil): suppress background subagent/workflow reports when foreground stays on saved A.
	if ref == nil || baselineUnknown || *blocked || s.Conversation.Reference == *ref || s.Conversation.Status == "conflict" {
		return false
	}
	if agyForegroundSuppressesDiff(snap, s.ID, token, s.Conversation.Reference.Value, ref.Value) {
		c.ignoredRefs = appendBoundedIdentity(c.ignoredRefs, *ref)
		s.IdentityWarning = prevWarning
		return true
	}
	if snap != nil && snap.SessionID == s.ID && snap.RunToken == token &&
		strings.TrimSpace(snap.ConversationID) != "" && strings.TrimSpace(snap.ConversationID) != s.Conversation.Reference.Value &&
		!agySnapshotSeenID(snap, ref.Value) {
		fgID := strings.TrimSpace(snap.ConversationID)
		c.ignoredRefs = appendBoundedIdentity(c.ignoredRefs, *ref)
		s.Conversation.Status = "pending"
		s.Recovery = "needs_review"
		s.IdentityWarning = fmt.Sprintf("statusLine conversation %s differs from saved %s; review recovery before continuing.", shortConversationID(fgID), shortConversationID(s.Conversation.Reference.Value))
		return true
	}
	return false
}

// protectConflict prevents an unconfirmed background subagent report from clobbering
// an already-recorded foreground conflict target.
func (c *agyIdentityCapture) protectConflict(s *session, ref *herdrIdentity, snap *agyStatusSnapshot, conflictObservedThisRun, differs bool, conflictRef *herdrIdentity, conflictWarning, prevWarning string) bool {
	if s.CLI != agyClient || !conflictObservedThisRun || !differs || conflictRef == nil || (snap != nil && agySnapshotSeenID(snap, ref.Value)) {
		return false
	}
	s.Recovery = "needs_review"
	if s.Conversation != nil {
		recordConflictEvidence(s.Conversation, *conflictRef, time.Now().UTC())
	}
	if conflictWarning != "" {
		s.IdentityWarning = conflictWarning
	} else {
		s.IdentityWarning = prevWarning
	}
	return true
}
