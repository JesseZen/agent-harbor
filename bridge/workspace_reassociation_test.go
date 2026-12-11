package main

import (
	"database/sql"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzWorkspaceReassociationDecision(f *testing.F) {
	f.Add("reviewed original conversation", true)
	f.Add("rejected conflicting report", false)
	f.Add("invalid\nreason", true)
	f.Fuzz(func(t *testing.T, reason string, accepted bool) {
		if !utf8.ValidString(reason) {
			return
		}
		ref := herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "11111111-1111-4111-8111-111111111111"}
		original := session{ID: strings.Repeat("a", 32), Version: 2, CLI: "codex", Mode: "local", RunToken: "old",
			CodexSessionID: ref.Value, Recovery: "needs_review"}
		op := workspaceSessionOperation{
			ID: strings.Repeat("b", 32), SessionID: original.ID, Expected: &original, Action: "reassociate",
			Reassociation: &workspaceReassociation{Reference: ref, Reason: reason, Confirmed: accepted},
		}
		fingerprint, err := op.fingerprint()
		if strings.TrimSpace(reason) == "" || strings.ContainsAny(reason, "\r\n\x00") {
			if err == nil {
				t.Fatal("accepted an invalid review reason")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		updated := original
		approval := op.Reassociation.approval(original)
		if err := applyReassociation(&updated, approval, ref, reason, nil); err != nil {
			t.Fatal(err)
		}
		if updated.RunToken != "" || updated.Mode != original.Mode || updated.CodexSessionID != original.CodexSessionID ||
			len(updated.Reassociations) != 1 || updated.Reassociations[0].Reason != reason ||
			updated.Reassociations[0].Accepted != accepted ||
			(updated.Conversation != nil) != accepted || (updated.Recovery == "ready") != accepted {
			t.Fatal("reassociation changed ownership, connection, or the reviewed decision")
		}
		if err := applyReassociation(&updated, approval, ref, reason, nil); err == nil {
			t.Fatal("the current Session accepted the original stale review again")
		}
		op.Reassociation.Confirmed = !accepted
		if edited, err := op.fingerprint(); err != nil || edited == fingerprint {
			t.Fatalf("approval and rejection reused one request fingerprint: %v", err)
		}
	})
}

func TestWorkspaceReassociationReceiptSurvivesRestartAndRemoval(t *testing.T) {
	for _, confirmed := range []bool{true, false} {
		name := "accepted"
		if !confirmed {
			name = "rejected"
		}
		t.Run(name, func(t *testing.T) {
			root, op := workspaceReassociationFixture(t, confirmed)
			socket, stop := startWorkspaceTestAPIWithStop(t, root, harborService{})
			first := postWorkspaceSessionOperation(t, socket, op)
			if first.Error != "" || first.Session == nil {
				t.Fatalf("reassociation failed: %+v", first)
			}
			saved := *first.Session
			if len(saved.Reassociations) != 1 || saved.Reassociations[0].Accepted != confirmed ||
				saved.RunToken != "" || saved.MetadataUpdatedAt == nil {
				t.Fatalf("decision did not capture original run and review: %+v", saved)
			}
			if confirmed && (saved.Conversation == nil || saved.Conversation.Reference != op.Reassociation.Reference ||
				saved.Conversation.Provenance != "reviewed-compatibility" || saved.Recovery != "ready") {
				t.Fatalf("approved reference did not retain review provenance: %+v", saved.Conversation)
			}
			if !confirmed && (saved.Conversation != nil || saved.Recovery != "needs_review") {
				t.Fatalf("rejection unexpectedly approved a reference: %+v", saved)
			}
			stop()
			if err := changeSessionRecord(op.SessionID, func(session) (*session, error) { return nil, nil }); err != nil {
				t.Fatal(err)
			}
			socket = startWorkspaceRestoreTestAPI(t, root, harborService{})
			replay := postWorkspaceSessionOperation(t, socket, op)
			if replay.Error != "" || replay.Session == nil || !sameSession(saved, *replay.Session) {
				t.Fatalf("replay did not return the saved decision: %+v", replay)
			}
			op.Reassociation.Confirmed = !confirmed
			if diff := postWorkspaceSessionOperation(t, socket, op); !strings.Contains(diff.Error, "different request") {
				t.Fatalf("a changed decision reused an existing receipt: %+v", diff)
			}
		})
	}
}

func TestWorkspaceReassociationRollsBackWithReceipt(t *testing.T) {
	root, op := workspaceReassociationFixture(t, true)
	socket := startWorkspaceRestoreTestAPI(t, root, harborService{})
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER fail_review_receipt BEFORE INSERT ON session_operations
			BEGIN SELECT RAISE(ABORT, 'injected review receipt failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if failed := postWorkspaceSessionOperation(t, socket, op); !strings.Contains(failed.Error, "injected review receipt failure") {
		t.Fatalf("expected receipt failure, got %+v", failed)
	}
	if current, err := getSession(op.SessionID); err != nil || !sameSession(current, *op.Expected) {
		t.Fatalf("a reassociation escaped the failed receipt transaction: %+v / %v", current, err)
	}
}

func workspaceReassociationFixture(t *testing.T, confirmed bool) (string, workspaceSessionOperation) {
	t.Helper()
	_, root, project := backupRestoreFixture(t)
	ref := herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "11111111-1111-4111-8111-111111111111"}
	s := session{ID: strings.Repeat("a", 32), Version: 2, Name: "Reviewed Session", CLI: "codex", Mode: "local",
		WorkingDirectory: project, Started: true, RunToken: "old-owner", CodexSessionID: ref.Value, Recovery: "needs_review"}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	server := startFakeHerdrServer(t, root)
	t.Setenv("HERDR_SOCKET_PATH", server.socket)
	view, err := (harborService{}).Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	return root, workspaceSessionOperation{
		ID: strings.Repeat("b", 32), SessionID: s.ID, Expected: &view.session, Action: "reassociate", HerdrSocket: server.socket,
		Reassociation: &workspaceReassociation{Reference: ref, Reason: "Reviewed original connection", Confirmed: confirmed,
			KeepSavedShortcut: true, Observation: &view.Runtime},
	}
}
