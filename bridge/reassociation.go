package main

import (
	"encoding/json"
	"errors"
	"fmt"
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

// A saved reference can be presented for explicit review only when all of the
// recorded identity evidence agrees. Conflicts still need independent review.
func savedReferenceForReview(s session) (herdrIdentity, error) {
	if s.Conversation == nil {
		return herdrIdentity{}, errors.New("no complete saved reference; inspect the client and Herdr before reassociation")
	}
	c := s.Conversation
	switch c.Status {
	case "missing", "final_observation_unavailable", "association_lost", "observation_unavailable", "initial_unverified", "pending":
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
	if c.ObservedReference != nil && *c.ObservedReference != ref || len(s.CandidateIDs) > 0 || len(s.Candidates) > 0 || s.ReportedCodexID != "" && s.ReportedCodexID != s.CodexSessionID {
		return herdrIdentity{}, errors.New("identity evidence conflicts; inspect session details before reassociation")
	}
	return ref, nil
}

func (harborService) Reassociate(a sessionApproval, ref herdrIdentity, reason string) error {
	_, err := reassociateRecord(a, ref, reason)
	return err
}

// Return exactly the record written under the launch lock. Recovery can carry
// this approval forward without accepting a concurrently edited record.
func reassociateRecord(a sessionApproval, ref herdrIdentity, reason string) (session, error) {
	var reviewed session
	if strings.TrimSpace(reason) == "" || strings.ContainsAny(reason, "\r\n\x00") {
		return session{}, errors.New("review reason required")
	}
	if !validClientReference(a.Session.CLI, ref) {
		return session{}, errors.New("complete upstream reference required; inspect Herdr identity or explicitly review a compatibility reference")
	}
	if a.Observation != nil {
		if err := validateApprovalRuntime(a); err != nil {
			return session{}, err
		}
		if a.Observation.Presence == "observed" {
			return session{}, errors.New("a live target is observed; stop it before reassociation")
		}
	}
	err := changeSessionRecord(a.Session.ID, func(s session) (*session, error) {
		if !sameSession(s, a.Session) {
			return nil, errors.New("session changed; review its details again")
		}
		// changeSessionRecord already holds the same lock used by launch, so
		// probing sessionLaunchPending here would mistake our own lock for a run.
		if processGroupActive(s.ProcessGroup) {
			return nil, errors.New("stop the session before reassociation")
		}
		if err := neutralReferenceCheck(s); err != nil {
			return nil, err
		}
		if s.CodexSessionID != "" && (ref.Kind != "id" || ref.Value != s.CodexSessionID) {
			return nil, errors.New("conflicting legacy reference; preserve the original and review the supplied reference")
		}
		if s.Conversation != nil && s.Conversation.Reference != ref {
			return nil, errors.New("conflicting neutral reference; review original evidence")
		}
		original, err := reviewBaseline(s)
		if err != nil {
			return nil, err
		}
		s.Reassociations = append(s.Reassociations, reassociationDecision{Original: original, At: time.Now().UTC(), Reference: ref, Reason: reason, Accepted: a.Confirmed, Previous: s.Conversation})
		s.RunToken = ""
		s.Recovery = "needs_review"
		s.IdentityWarning = "Reassociation rejected; inspect Herdr identity and use reassociate to review the original conversation and connection."
		if a.Confirmed {
			s.Version = 3
			evidence := &conversationEvidence{Reference: ref, Provenance: "reviewed-compatibility", Status: "reviewed"}
			if s.CLI == claudeClient && s.Conversation != nil {
				evidence.History = s.Conversation.History
			}
			s.Conversation = evidence
			s.Recovery = "ready"
			s.ReportedCodexID = ""
			s.CandidateIDs = nil
			s.Candidates = nil
			s.IdentityWarning = "Manually reviewed compatibility reference; upstream identity remains unproven. Use resume --development-query and review conversation, login and connection uncertainty."
		}
		// Match the persisted representation, including the indented raw JSON
		// audit snapshot. Otherwise DeepEqual mistakes serialization for an edit.
		encoded, err := json.MarshalIndent([]session{s}, "", "  ")
		if err != nil {
			return nil, err
		}
		var persisted []session
		if err := json.Unmarshal(encoded, &persisted); err != nil {
			return nil, err
		}
		reviewed = persisted[0]
		return &reviewed, nil
	})
	return reviewed, err
}
func reassociateCommand(args []string) error {
	if len(args) != 3 {
		return errors.New("usage: reassociate SESSION_ID REFERENCE_JSON REVIEW_REASON; supply the full reference explicitly")
	}
	var ref herdrIdentity
	if json.Unmarshal([]byte(args[1]), &ref) != nil {
		return errors.New("invalid reference JSON")
	}
	view, err := appService.Get(args[0])
	if err != nil {
		return err
	}
	fmt.Printf("Review %q: original conversation and connection are preserved. Manual compatibility approval is not official hook evidence. Type yes to accept or reject to retain needs review: ", view.Name)
	var answer string
	if _, err := fmt.Scanln(&answer); err != nil || answer != "yes" && answer != "reject" {
		return errors.New("reassociation cancelled")
	}
	return appService.Reassociate(sessionApproval{Session: view.session, Confirmed: answer == "yes"}, ref, args[2])
}

// Existing serialized snapshots remain untouched. New snapshots retain the
// complete reviewed record without recursively embedding the audit history.
func reviewBaseline(s session) (json.RawMessage, error) {
	s.Reassociations = nil
	return json.Marshal(s)
}
