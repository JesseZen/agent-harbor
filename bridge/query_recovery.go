package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

type conversationTransition struct {
	From     herdrIdentity `json:"from"`
	To       herdrIdentity `json:"to"`
	At       time.Time     `json:"at"`
	Source   string        `json:"source"`
	RunToken string        `json:"run_token,omitempty"`
}

const maxConversationHistory = 32

func appendConversationHistory(history []conversationTransition, entry conversationTransition) []conversationTransition {
	history = append(append([]conversationTransition(nil), history...), entry)
	if len(history) > maxConversationHistory {
		history = history[len(history)-maxConversationHistory:]
	}
	return history
}

type conversationEvidence struct {
	// Preserve old records without interpreting their experimental receipt.
	RetiredPrimarySelection json.RawMessage          `json:"primary_selection,omitempty"`
	ObservedReference       *herdrIdentity           `json:"observed_reference,omitempty"`
	ConflictingReference    *herdrIdentity           `json:"conflicting_reference,omitempty"`
	LiveReference           *herdrIdentity           `json:"live_reference,omitempty"`
	Reference               herdrIdentity            `json:"reference"`
	Provenance              string                   `json:"provenance"`
	ObservedAt              time.Time                `json:"observed_at"`
	ConflictAt              *time.Time               `json:"conflict_at,omitempty"`
	Pane                    string                   `json:"pane"`
	SocketIdentity          string                   `json:"socket_identity"`
	RunToken                string                   `json:"run_token"`
	Status                  string                   `json:"status"`
	History                 []conversationTransition `json:"history,omitempty"`
}

func recordConflictEvidence(e *conversationEvidence, ref herdrIdentity, now time.Time) {
	if e == nil {
		return
	}
	copied := ref
	e.Status = "conflict"
	e.ObservedReference = &copied
	changed := e.ConflictingReference == nil || !sameConversationTarget(*e.ConflictingReference, copied)
	e.ConflictingReference = &copied
	if e.ConflictAt == nil || changed {
		t := now.UTC()
		e.ConflictAt = &t
	}
}

func clearConflictEvidence(e *conversationEvidence) {
	if e == nil {
		return
	}
	e.ConflictingReference = nil
	e.ConflictAt = nil
}

func sessionConflictingReference(s session) *herdrIdentity {
	if c := s.Conversation; c != nil {
		if c.ConflictingReference != nil && !sameConversationTarget(c.Reference, *c.ConflictingReference) {
			copied := *c.ConflictingReference
			return &copied
		}
		if c.ObservedReference != nil && !sameConversationTarget(c.Reference, *c.ObservedReference) {
			copied := *c.ObservedReference
			return &copied
		}
	}
	if s.CLI == "codex" && validCodexID(s.ReportedCodexID) && s.ReportedCodexID != s.CodexSessionID {
		return &herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: s.ReportedCodexID}
	}
	return nil
}

type resumeCommandPlan struct {
	Version int      `json:"version"`
	Kind    string   `json:"kind"`
	Argv    []string `json:"argv"`
}

func neutralReferenceCheck(s session) error {
	e := s.Conversation
	if e == nil {
		return nil
	}
	if s.CLI == claudeClient && !validClientReference(claudeClient, e.Reference) {
		return errors.New("Claude recovery requires a valid herdr:claude conversation UUID")
	}
	if s.Version != 3 {
		return errors.New("neutral conversation record version unsupported; review record")
	}
	if e.Reference.Agent != s.CLI || (s.CodexSessionID != "" && (e.Reference.Kind != "id" || e.Reference.Value != s.CodexSessionID)) {
		return errors.New("conflicting legacy and neutral conversation references; explicitly review identity")
	}
	return nil
}

const retiredCodexIdentityWarning = "Conversation identity unverified: the saved reference came from a retired experiment. Verify the target in Codex before recovery."

func retiredCodexIdentity(s session) bool {
	if s.CLI != "codex" {
		return false
	}
	if s.ConversationIDSource == "herdr:codex-primary-selection-v1" {
		return true
	}
	c := s.Conversation
	// A genuine later hook can supersede the receipt. A reviewed reference
	// uses the separate compatibility gate below, which requires approval.
	return c != nil && len(c.RetiredPrimarySelection) != 0 && string(c.RetiredPrimarySelection) != "null" &&
		s.ConversationIDSource != "herdr-hook" && c.Provenance != "reviewed-compatibility"
}

func queryReferenceCheck(s session) error {
	if retiredCodexIdentity(s) {
		return errors.New(retiredCodexIdentityWarning)
	}
	if err := neutralReferenceCheck(s); err != nil {
		return err
	}
	e := s.Conversation
	if e != nil && e.Provenance == "reviewed-compatibility" && (e.Status == "reviewed" || e.Status == "observed") {
		for _, d := range s.Reassociations {
			if d.Accepted && d.Reference == e.Reference {
				return nil
			}
		}
		return errors.New("compatibility reference has no matching approval; use reassociate")
	}
	if e == nil || e.Provenance != "herdr-pane-observation" || e.ObservedAt.IsZero() || e.Pane == "" || e.SocketIdentity == "" || e.RunToken == "" {
		return errors.New("query recovery requires an upstream-observed reference; legacy records require explicit review and reassociate before query recovery")
	}
	if e.Status != "observed" {
		return errors.New("conversation observation needs review")
	}
	return nil
}
func queryResume(s session) (*resumeCommandPlan, error) {
	if err := queryReferenceCheck(s); err != nil {
		return nil, err
	}
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	env, _, err := managedEnvironment(root)
	if err != nil {
		return nil, err
	}
	if claudeMagpieSession(s) {
		env = replaceEnvironment(env, map[string]*string{claudeMagpieKeyEnv: nil, claudeMagpieHandoffEnv: nil})
	}
	command := herdrCommand(env, "agent", "resume-command")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command.Path, command.Args[1:]...)
	cmd.Env = env
	request, _ := json.Marshal(s.Conversation.Reference)
	cmd.Stdin = strings.NewReader(string(request))
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New("Herdr query unavailable or reference unsupported; install the matching development candidate and review the complete reference; no fallback was launched")
	}
	var plan resumeCommandPlan
	if len(out) > 65536 || json.Unmarshal(out, &plan) != nil || plan.Version != 1 || plan.Kind != s.CLI || len(plan.Argv) < 2 {
		return nil, errors.New("incompatible Herdr query response; nothing launched")
	}
	for _, arg := range plan.Argv {
		if arg == "" || strings.ContainsAny(arg, "\x00\r\n") {
			return nil, errors.New("invalid Herdr query arguments; nothing launched")
		}
	}
	if plan.Argv[0] != s.CLI {
		return nil, errors.New("missing query program")
	}
	return &plan, nil
}
func launchQuery(a sessionApproval, workspace bool) error {
	if err := queryReferenceCheck(a.Session); err != nil {
		return err
	}
	if !a.QueryUncertaintyAccepted {
		return errors.New("query proves syntax only; explicitly accept conversation, login and external writer uncertainty")
	}
	if os.Getenv("HERDR_PLUGIN_ID") != "agent-harbor.bridge" || (os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "codex" && os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "session") || os.Getenv("HERDR_PANE_ID") == "" || os.Getenv("HERDR_SOCKET_PATH") == "" {
		return errors.New("query recovery requires a managed Herdr session pane")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if !managedSocket(root, os.Getenv("HERDR_SOCKET_PATH")) {
		return errors.New("query recovery requires the managed workspace socket")
	}
	if a.Session.Mode == "magpie" && a.Session.CLI == "codex" {
		if err := verifyCodexSelection(context.Background(), a.Session, a.MagpieSelection); err != nil {
			return err
		}
	}
	if err := checkSessionSelection(a.Session, resumeConversation, a.OverrideReason, a.MagpieSelection, a.claudeGatewayKey); err != nil {
		return err
	}
	plan, err := queryResume(a.Session)
	if err != nil {
		return err
	}
	return launchSession(a.Session, resumeConversation, a.OverrideReason, plan, a.MagpieSelection, a.claudeGatewayKey, workspace)
}
