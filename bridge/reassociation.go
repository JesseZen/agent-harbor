package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

type reassociationDecision struct {
	Original  json.RawMessage       `json:"original_record,omitempty"`
	At        time.Time             `json:"at"`
	Reference herdrIdentity         `json:"reference"`
	Reason    string                `json:"reason"`
	Accepted  bool                  `json:"accepted"`
	Previous  *conversationEvidence `json:"previous,omitempty"`
}

type reassociateOutput struct {
	SessionID      string `json:"session_id"`
	Name           string `json:"name"`
	Mode           string `json:"mode"`
	ConversationID string `json:"conversation_id"`
	Recovery       string `json:"recovery"`
	Warning        string `json:"warning,omitempty"`
}

const manualReferenceWarning = "Manually reviewed compatibility reference; upstream identity remains unproven. Inspect 'ah show' and review conversation, login and connection before resuming."

const reassociateUsageText = `usage:
  reassociate (--keep-saved | --accept-observed) --reason TEXT [--yes] [--json] SESSION_ID
  reassociate SESSION_ID REFERENCE_JSON REVIEW_REASON`

// A saved reference can be presented for explicit review only when all of the
// recorded identity evidence agrees. Conflicts still need independent review.
func savedReferenceForReview(s session) (herdrIdentity, error) {
	if s.Conversation == nil {
		return herdrIdentity{}, errors.New("no complete saved reference; inspect the client and Herdr before reassociation")
	}
	c := s.Conversation
	switch c.Status {
	case "missing", "final_observation_unavailable", "association_lost", "observation_unavailable", "initial_unverified", "pending":
	case "observed":
		if !retiredCodexIdentity(s) {
			return herdrIdentity{}, errors.New("saved identity is already reviewed or has conflicting evidence; inspect session details")
		}
	case "invalid_report":
		if s.CLI != claudeClient {
			return herdrIdentity{}, errors.New("saved identity is already reviewed or has conflicting evidence; inspect session details")
		}
	default:
		return herdrIdentity{}, errors.New("saved identity is already reviewed or has conflicting evidence; inspect session details")
	}
	ref := c.Reference
	if !validClientReference(s.CLI, ref) {
		return herdrIdentity{}, errors.New("saved reference is incomplete; inspect the client and Herdr before reassociation")
	}
	if err := neutralReferenceCheck(s); err != nil {
		return herdrIdentity{}, err
	}
	if (c.ConflictingReference != nil && !sameConversationTarget(ref, *c.ConflictingReference)) ||
		(c.ObservedReference != nil && *c.ObservedReference != ref) ||
		len(s.CandidateIDs) > 0 || len(s.Candidates) > 0 ||
		(s.ReportedCodexID != "" && s.ReportedCodexID != s.CodexSessionID) {
		return herdrIdentity{}, errors.New("identity evidence conflicts; inspect session details before reassociation")
	}
	return ref, nil
}

func (harborService) Reassociate(a sessionApproval, ref herdrIdentity, reason string) (session, error) {
	return reassociateRecord(a, ref, reason)
}

func validReassociateShortcutReference(client string, ref herdrIdentity) bool {
	if !validClientReference(client, ref) {
		return false
	}
	if client == "codex" {
		return ref.Source == "herdr:codex" && ref.Agent == "codex" && ref.Kind == "id" && validCodexID(ref.Value)
	}
	return true
}

func validateReassociationIntent(a sessionApproval, ref herdrIdentity, reason string) error {
	if strings.TrimSpace(reason) == "" || strings.ContainsAny(reason, "\r\n\x00") {
		return errors.New("review reason required")
	}
	if !validClientReference(a.Session.CLI, ref) {
		return errors.New("complete upstream reference required; inspect Herdr identity or explicitly review a compatibility reference")
	}
	if (a.AcceptObservedConflict || a.KeepSavedShortcut) && !validReassociateShortcutReference(a.Session.CLI, ref) {
		return errors.New("selected conversation reference is invalid for this client; inspect session details")
	}
	if a.AcceptObservedConflict && a.KeepSavedShortcut {
		return errors.New("choose one reassociation action")
	}
	return nil
}

func reviewReassociation(ctx context.Context, a sessionApproval, ref herdrIdentity) error {
	// Always perform a fresh, unfiltered runtime check before committing so
	// live targets, failed Herdr discovery, and active duplicates cannot slip through.
	view, allViews, err := currentRuntimeContext(ctx, a.Session.ID)
	if err != nil {
		return err
	}
	if !sameSession(view.session, a.Session) {
		return errors.New("session changed; review its details again")
	}
	if view.External {
		return errors.New("unmanaged agent is read-only")
	}
	if view.DiscoveryWarning != "" {
		return errors.New(view.DiscoveryWarning)
	}
	if a.Observation != nil && !sameRuntimeTargetForView(view, *a.Observation, view.Runtime) {
		return errors.New("runtime target changed; refresh and confirm again")
	}
	if view.Runtime.Presence == "observed" || view.Runtime.LaunchPending {
		return errors.New("a live target is observed; stop it before reassociation")
	}
	if a.Confirmed {
		probeTarget := view.session
		probeTarget.Conversation = &conversationEvidence{Reference: ref}
		if err := recoveryOccupied(probeTarget, allViews); err != nil {
			return err
		}
	}
	return nil
}

// The caller holds the Session launch lock.
func applyReassociation(s *session, a sessionApproval, ref herdrIdentity, reason string, claimants []session) error {
	if !sameSession(*s, a.Session) {
		return errors.New("session changed; review its details again")
	}
	// We already hold the session launch lock here, so probing
	// sessionLaunchPending would mistake our own lock for a run.
	if processGroupActive(s.ProcessGroup) {
		return errors.New("stop the session before reassociation")
	}
	if err := neutralReferenceCheck(*s); err != nil {
		return err
	}
	if a.AcceptObservedConflict {
		candidates, candErr := recoveryCandidates(*s)
		if candErr != nil || len(candidates) != 2 {
			return errors.New("no valid observed conflict candidate to accept; inspect session details")
		}
		if !sameConversationTarget(candidates[1].Reference, ref) || !validReassociateShortcutReference(s.CLI, candidates[1].Reference) {
			return errors.New("observed conflict reference does not match a valid recorded conflict candidate")
		}
	} else {
		if a.KeepSavedShortcut && recoveryConflict(*s) {
			candidates, candErr := recoveryCandidates(*s)
			if candErr != nil || len(candidates) < 1 {
				return fmt.Errorf("saved conflict candidate cannot be validated: %w", candErr)
			}
			if !sameConversationTarget(candidates[0].Reference, ref) || !validReassociateShortcutReference(s.CLI, candidates[0].Reference) {
				return errors.New("saved reference does not match a valid recorded conflict candidate")
			}
		}
		if s.CodexSessionID != "" && (ref.Kind != "id" || ref.Value != s.CodexSessionID) {
			return errors.New("conflicting legacy reference; preserve the original and review the supplied reference")
		}
		if s.Conversation != nil && s.Conversation.Reference != ref {
			return errors.New("conflicting neutral reference; review original evidence")
		}
	}
	if a.Confirmed && activeDuplicateConversation(claimants, *s, ref) {
		return errors.New("conversation is already active in another session; stop it before reassociation")
	}
	original, err := reviewBaseline(*s)
	if err != nil {
		return err
	}
	s.Reassociations = append(s.Reassociations, reassociationDecision{Original: original, At: time.Now().UTC(), Reference: ref, Reason: reason, Accepted: a.Confirmed, Previous: s.Conversation})
	s.RunToken = ""
	s.Recovery = "needs_review"
	s.IdentityWarning = "Reassociation rejected; inspect Herdr identity and use reassociate to review the original conversation and connection."
	if a.Confirmed {
		retired := retiredCodexIdentity(*s)
		s.Version = 3
		evidence := &conversationEvidence{Reference: ref, Provenance: "reviewed-compatibility", Status: "reviewed"}
		if (s.CLI == claudeClient || retired) && s.Conversation != nil {
			evidence.History = s.Conversation.History
		}
		clearConflictEvidence(evidence)
		s.Conversation = evidence
		if s.CLI == "codex" {
			s.CodexSessionID = ref.Value
			if retired {
				s.ConversationIDSource = "manual"
			}
		}
		s.Recovery = "ready"
		s.ReportedCodexID = ""
		s.CandidateIDs = nil
		s.Candidates = nil
		s.IdentityWarning = manualReferenceWarning
	}
	return nil
}

func reassociateRecord(a sessionApproval, ref herdrIdentity, reason string) (session, error) {
	if err := validateReassociationIntent(a, ref, reason); err != nil {
		return session{}, err
	}
	if err := reviewReassociation(context.Background(), a, ref); err != nil {
		return session{}, err
	}
	if !validID(a.Session.ID) {
		return session{}, errors.New("invalid bridge session ID")
	}
	lock, err := lockSession(a.Session.ID)
	if err != nil {
		return session{}, err
	}
	defer lock.Close()
	var reviewed session
	err = withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID != a.Session.ID {
				continue
			}
			if err := applyReassociation(&all[i], a, ref, reason, all); err != nil {
				return nil, err
			}
			reviewed = all[i]
			return all, nil
		}
		return nil, errSessionNotFound
	})
	return reviewed, err
}

func resolveReassociateShortcutRef(s session, keepSaved, acceptObserved bool) (herdrIdentity, error) {
	if acceptObserved {
		candidates, err := recoveryCandidates(s)
		if err != nil {
			return herdrIdentity{}, err
		}
		if len(candidates) != 2 {
			return herdrIdentity{}, errors.New("session has no conflicting observed conversation to accept")
		}
		ref := candidates[1].Reference
		if !validReassociateShortcutReference(s.CLI, ref) {
			return herdrIdentity{}, errors.New("observed conflict reference is incomplete or invalid for this client")
		}
		return ref, nil
	}
	if keepSaved {
		if recoveryConflict(s) {
			candidates, err := recoveryCandidates(s)
			if err != nil {
				return herdrIdentity{}, err
			}
			if len(candidates) < 1 || !validReassociateShortcutReference(s.CLI, candidates[0].Reference) {
				return herdrIdentity{}, errors.New("saved conflict reference is incomplete or invalid for this client")
			}
			return candidates[0].Reference, nil
		}
		if s.Conversation != nil && validReassociateShortcutReference(s.CLI, s.Conversation.Reference) {
			return s.Conversation.Reference, nil
		}
		if s.CLI == "codex" && validCodexID(s.CodexSessionID) {
			return herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: s.CodexSessionID}, nil
		}
		return herdrIdentity{}, errors.New("no complete saved reference available to keep")
	}
	return herdrIdentity{}, errors.New("reassociate mode required")
}

func reassociateCommand(args []string) error {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			fmt.Println(reassociateUsageText)
			return nil
		}
	}
	if len(args) == 0 {
		return errors.New(reassociateUsageText)
	}
	hasFlag := false
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			hasFlag = true
			break
		}
	}
	var (
		sessionID      string
		mode           string
		ref            herdrIdentity
		reason         string
		keepSaved      bool
		acceptObserved bool
		yes            bool
		jsonOutput     bool
	)
	if !hasFlag {
		if len(args) != 3 {
			return errors.New(reassociateUsageText)
		}
		sessionID = args[0]
		if json.Unmarshal([]byte(args[1]), &ref) != nil {
			return errors.New("invalid reference JSON")
		}
		reason = args[2]
		mode = "explicit"
	} else {
		var positional []string
		for i := 0; i < len(args); i++ {
			arg := args[i]
			switch {
			case arg == "--keep-saved":
				keepSaved = true
			case arg == "--accept-observed":
				acceptObserved = true
			case arg == "--yes":
				yes = true
			case arg == "--json":
				jsonOutput = true
			case arg == "--reason":
				if i+1 >= len(args) {
					return errors.New("--reason requires a value")
				}
				i++
				reason = args[i]
			case strings.HasPrefix(arg, "--reason="):
				reason = strings.TrimPrefix(arg, "--reason=")
			case strings.HasPrefix(arg, "-"):
				return fmt.Errorf("unknown flag %q\n%s", arg, reassociateUsageText)
			default:
				positional = append(positional, arg)
			}
		}
		if keepSaved && acceptObserved {
			return errors.New("--keep-saved and --accept-observed cannot be used together")
		}
		if !keepSaved && !acceptObserved {
			return errors.New("specify --keep-saved or --accept-observed (or supply SESSION_ID REFERENCE_JSON REVIEW_REASON)")
		}
		if len(positional) != 1 {
			return errors.New(reassociateUsageText)
		}
		if strings.TrimSpace(reason) == "" {
			return errors.New("--reason is required")
		}
		if jsonOutput && !yes {
			return errors.New("non-interactive JSON reassociation requires explicit confirmation; pass --yes")
		}
		sessionID = positional[0]
		if keepSaved {
			mode = "keep_saved"
		} else {
			mode = "accept_observed"
		}
	}
	allViews, err := appService.List()
	if err != nil {
		return err
	}
	var view sessionView
	found := false
	for _, v := range allViews {
		if v.ID == sessionID {
			view = v
			found = true
			break
		}
	}
	if !found {
		return errors.New("session no longer available; refresh")
	}
	if view.DiscoveryWarning != "" {
		return errors.New(view.DiscoveryWarning)
	}
	if mode != "explicit" {
		ref, err = resolveReassociateShortcutRef(view.session, keepSaved, acceptObserved)
		if err != nil {
			return err
		}
	}
	confirmed := yes
	if !yes {
		if mode == "accept_observed" {
			fmt.Printf("Review %q: switch saved target to observed conversation %s. Original record is archived in reassociation history. Type yes to accept or reject to retain needs review: ", view.Name, ref.Value)
		} else {
			fmt.Printf("Review %q: original conversation (%s) and connection are preserved. Manual compatibility approval is not official hook evidence. Type yes to accept or reject to retain needs review: ", view.Name, ref.Value)
		}
		var answer string
		if _, err := fmt.Scanln(&answer); err != nil || answer != "yes" && answer != "reject" {
			return errors.New("reassociation cancelled")
		}
		confirmed = answer == "yes"
	}
	obs := view.Runtime
	approval := sessionApproval{
		Session:                view.session,
		Observation:            &obs,
		KeepSavedShortcut:      keepSaved,
		AcceptObservedConflict: acceptObserved,
		Confirmed:              confirmed,
	}
	updated, err := appService.Reassociate(approval, ref, reason)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(os.Stdout).Encode(reassociateOutput{
			SessionID:      updated.ID,
			Name:           updated.Name,
			Mode:           mode,
			ConversationID: ref.Value,
			Recovery:       updated.Recovery,
			Warning:        updated.IdentityWarning,
		})
	}
	return nil
}

// Existing serialized snapshots remain untouched. New snapshots retain the
// complete reviewed record without recursively embedding the audit history.
func reviewBaseline(s session) (json.RawMessage, error) {
	s.Reassociations = nil
	return json.Marshal(s)
}
