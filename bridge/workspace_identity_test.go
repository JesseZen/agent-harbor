package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceIdentityClaimantsMatchFullScan(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	ref := herdrIdentity{Source: "fixture", Kind: "id", Value: "matching"}
	different := herdrIdentity{Source: "fixture", Kind: "id", Value: "different"}
	for _, client := range []string{"codex", claudeClient, agyClient} {
		t.Run(client, func(t *testing.T) {
			ref.Agent, different.Agent = client, client
			self := session{ID: fmt.Sprintf("%032x", 1), Version: 3, CLI: client}
			others := []session{
				{CLI: client, ProcessGroup: 1, Conversation: &conversationEvidence{Reference: ref}},
				{CLI: client, ProcessGroup: 1, Conversation: &conversationEvidence{Reference: different, LiveReference: &ref}},
				{CLI: client, ProcessGroup: 1, Conversation: &conversationEvidence{Reference: different, ObservedReference: &ref, Status: "conflict"}},
				{CLI: client, ProcessGroup: 1, CodexSessionID: ref.Value},
				{CLI: client, ProcessGroup: 1, Conversation: &conversationEvidence{Reference: ref, LiveReference: &different}},
				{CLI: client, Conversation: &conversationEvidence{Reference: ref}},
				{CLI: "other", ProcessGroup: 1, Conversation: &conversationEvidence{Reference: ref}},
				{CLI: client, ProcessGroup: 1, Conversation: &conversationEvidence{Reference: different}},
			}
			for i := range others {
				others[i].ID = fmt.Sprintf("%032x", i+2)
				others[i].Version = 3
			}
			for i, other := range others {
				if err := withSessions(func([]session) ([]session, error) { return []session{self, other}, nil }); err != nil {
					t.Fatal(err)
				}
				set, err := readSessionSet(root)
				if err != nil {
					t.Fatal(err)
				}
				err = readWorkspaceState(root, func(tx *sql.Tx) error {
					for _, deferred := range []bool{false, true} {
						current, prior := &ref, []herdrIdentity(nil)
						if deferred {
							current, prior = nil, []herdrIdentity{ref}
						}
						got, err := liveConversationClaimants(tx, set, self, current, prior)
						if err != nil {
							return err
						}
						if activeDuplicateConversation(got, self, ref) != activeDuplicateConversation([]session{other}, self, ref) {
							return fmt.Errorf("claimant case %d diverged from full scan (deferred=%v)", i, deferred)
						}
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestWorkspaceIdentityClaimPlanUsesReferenceIndexes(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	record := session{ID: strings.Repeat("a", 32), Version: 3, CLI: "codex"}
	if err := withSessions(func([]session) ([]session, error) { return []session{record}, nil }); err != nil {
		t.Fatal(err)
	}
	set, err := readSessionSet(root)
	if err != nil {
		t.Fatal(err)
	}
	err = readWorkspaceState(root, func(tx *sql.Tx) error {
		rows, err := tx.Query("EXPLAIN QUERY PLAN "+liveConversationClaimQuery, set, record.CLI, `["fixture"]`, record.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		plan := []string{}
		for rows.Next() {
			var node, parent, unused int
			var detail string
			if err := rows.Scan(&node, &parent, &unused, &detail); err != nil {
				return err
			}
			plan = append(plan, detail)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		joined := strings.Join(plan, "\n")
		for _, index := range []string{
			"live_sessions_conversation", "live_sessions_foreground_conversation",
			"live_sessions_observed_conversation", "live_sessions_codex_conversation",
		} {
			want := "USING INDEX " + index + " (session_set=? AND <expr>=? AND <expr>=?)"
			if !strings.Contains(joined, want) {
				return fmt.Errorf("reference lookup did not use %s to seek by all three keys:\n%s", index, joined)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
