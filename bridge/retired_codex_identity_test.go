package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	retiredFixtureID = "a119234567897abc8def0123456789ab"
	retiredFromID    = "01912345-6789-7abc-8def-0123456789aa"
	retiredSavedID   = "01912345-6789-7abc-8def-0123456789bb"
	retiredOtherID   = "01912345-6789-7abc-8def-0123456789cc"
)

func retiredFixtureRef(id string) herdrIdentity {
	return herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: id}
}

func retiredFixtureRecord(t *testing.T) session {
	t.Helper()
	// The writer recorded ordinary-looking pane provenance and "ready" but
	// both came from the experimental receipt, not an official hook.
	var s session
	if err := json.Unmarshal([]byte(`{
"version":3,"id":"`+retiredFixtureID+`","name":"Synthetic older session","cli":"codex","mode":"local","started":true,
"recovery":"ready","codex_session_id":"`+retiredSavedID+`","conversation_id_source":"herdr:codex-primary-selection-v1","run_token":"run",
"conversation":{
"primary_selection":{"source":"herdr:codex-primary-selection-v1","previous_id":"`+retiredFromID+`","selected_id":"`+retiredSavedID+`","run_token":"run","forward_field":{"must_survive":[1,2,3]}},
"reference":{"source":"herdr:codex","agent":"codex","kind":"id","value":"`+retiredSavedID+`"},
"observed_reference":{"source":"herdr:codex","agent":"codex","kind":"id","value":"`+retiredSavedID+`"},
"provenance":"herdr-pane-observation","status":"observed","pane":"p1","socket_identity":"fixture-inode","run_token":"run",
"observed_at":"2026-11-20T00:00:00Z",
"history":[{"from":{"source":"herdr:codex","agent":"codex","kind":"id","value":"`+retiredFromID+`"},"to":{"source":"herdr:codex","agent":"codex","kind":"id","value":"`+retiredSavedID+`"},"source":"primary-selection","run_token":"run","at":"2026-11-20T00:00:00Z"}]
}}`), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func storeRetiredFixture(t *testing.T, path string, records ...session) []byte {
	t.Helper()
	raw, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func sameRetiredReceipt(a, b json.RawMessage) bool {
	var first, second bytes.Buffer
	return json.Compact(&first, a) == nil && json.Compact(&second, b) == nil && bytes.Equal(first.Bytes(), second.Bytes())
}

func TestRetiredCodexIdentityStoredRecordAndCLI(t *testing.T) {
	b := newTestBridge(t)
	if out, err := b.command("sessions"); err != nil {
		t.Fatal(out, err)
	}
	dir := filepath.Join(b.root, "bridge")
	path := filepath.Join(dir, "sessions.json")
	s := retiredFixtureRecord(t)
	s.WorkingDirectory = b.project
	raw := storeRetiredFixture(t, path, s)
	want := s.Conversation.Reference
	if err := queryReferenceCheck(s); err == nil || !strings.Contains(err.Error(), "unverified") {
		t.Fatal("legacy receipt was treated as official", err)
	}
	if got, err := savedReferenceForReview(s); err != nil || got != want {
		t.Fatalf("explicit review lost the saved target: %+v %v", got, err)
	}
	out, err := b.command("show", "--json", s.ID)
	if err != nil {
		t.Fatal(out, err)
	}
	var view sessionView
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatal(err, out)
	}
	if view.Recovery != "needs_review" || view.Conversation.Status != "initial_unverified" ||
		!strings.Contains(view.Reason, "unverified") || view.Conversation.Reference != want ||
		!sameRetiredReceipt(view.Conversation.RetiredPrimarySelection, s.Conversation.RetiredPrimarySelection) {
		t.Fatalf("CLI misrepresented the old evidence: %s", out)
	}
	if out, err := b.command("resume", "--yes", s.ID); err == nil {
		t.Fatal("automatic recovery accepted a retired receipt", out)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("reading or refusing recovery changed the old record: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b.root, "capture")); !os.IsNotExist(err) {
		t.Fatal("unverified recovery invoked the client", err)
	}

	// Older user data stays lossless through an unrelated normal write, on
	// both the legacy JSON store and the current SQLite row encoder.
	for _, sqlite := range []bool{false, true} {
		root := dir
		if sqlite {
			root = filepath.Join(t.TempDir(), "bridge")
			if err := ensureHome(root); err != nil {
				t.Fatal(err)
			}
			if err := (workspaceSessionRows{records: []session{s}}).install(root, root); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
		if err := editSessionRecord(root, s.ID, func(rec *session) error { rec.Name = "Renamed"; return nil }); err != nil {
			t.Fatal(err)
		}
		if err := withSessions(func(records []session) ([]session, error) {
			rec := records[0]
			if rec.Name != "Renamed" || rec.Conversation.Reference != want ||
				!sameRetiredReceipt(rec.Conversation.RetiredPrimarySelection, s.Conversation.RetiredPrimarySelection) || queryReferenceCheck(rec) == nil {
				t.Fatalf("unrelated write lost or promoted evidence: %v", rec)
			}
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRetiredCodexIdentityManualReviewRemainsDistinct(t *testing.T) {
	s := retiredFixtureRecord(t)
	raw := s.Conversation.RetiredPrimarySelection
	ref := s.Conversation.Reference
	draft := recoveryTarget(s, ref)
	if draft.Conversation.Status != "reviewed" || draft.ConversationIDSource != "manual" ||
		len(draft.Conversation.History) != 1 || draft.IdentityWarning != manualReferenceWarning || queryReferenceCheck(draft) == nil {
		t.Fatal("popup draft presented manual selection as verified or removed history")
	}
	if err := applyReassociation(&s, sessionApproval{Session: s, Confirmed: true, KeepSavedShortcut: true}, ref, "I checked the official client", nil); err != nil {
		t.Fatal(err)
	}
	if err := queryReferenceCheck(s); err != nil {
		t.Fatal("explicit compatibility review is unavailable", err)
	}
	if s.Conversation.Reference != ref || s.Conversation.Status != "reviewed" ||
		s.Conversation.Provenance != "reviewed-compatibility" || s.ConversationIDSource != "manual" ||
		!strings.Contains(s.IdentityWarning, "upstream identity remains unproven") ||
		len(s.Conversation.History) != 1 || len(s.Reassociations) != 1 ||
		!sameRetiredReceipt(s.Reassociations[0].Previous.RetiredPrimarySelection, raw) {
		t.Fatal("manual review masqueraded as a hook or destroyed history")
	}
	s.Reassociations = nil
	if queryReferenceCheck(s) == nil {
		t.Fatal("manually selected target did not require recorded approval")
	}
}

func TestRetiredCodexIdentityRequiresFreshMatchingHook(t *testing.T) {
	for _, tc := range []struct {
		name            string
		initial         *herdrIdentity
		subsequent      []herdrIdentity
		duplicateActive bool
		wantID          string
		verified        bool
	}{
		{name: "quiet", wantID: retiredSavedID},
		{name: "already present", initial: refForRetiredFixture(retiredSavedID), subsequent: []herdrIdentity{retiredFixtureRef(retiredSavedID)}, wantID: retiredSavedID},
		{name: "old target", subsequent: []herdrIdentity{retiredFixtureRef(retiredFromID)}, wantID: retiredSavedID},
		{name: "different target", subsequent: []herdrIdentity{retiredFixtureRef(retiredOtherID)}, wantID: retiredSavedID},
		{name: "wrong source", subsequent: []herdrIdentity{{Source: "private:codex", Agent: "codex", Kind: "id", Value: retiredSavedID}}, wantID: retiredSavedID},
		{name: "duplicate owner", duplicateActive: true, subsequent: []herdrIdentity{retiredFixtureRef(retiredSavedID)}, wantID: retiredSavedID},
		{name: "matching hook", subsequent: []herdrIdentity{retiredFixtureRef(retiredSavedID)}, wantID: retiredSavedID, verified: true},
		{name: "official follow after matching hook", subsequent: []herdrIdentity{retiredFixtureRef(retiredSavedID), retiredFixtureRef(retiredOtherID)}, wantID: retiredOtherID, verified: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := os.MkdirTemp("", "ar")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			if err := ensureHome(root); err != nil {
				t.Fatal(err)
			}
			socket := filepath.Join(root, "p")
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
			t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
			t.Setenv("HERDR_PLUGIN_ENTRYPOINT_ID", "codex")
			t.Setenv("HERDR_PANE_ID", "p1")
			t.Setenv("HERDR_SOCKET_PATH", socket)
			s := retiredFixtureRecord(t)
			s.HerdrSocket, s.HerdrPane, s.HerdrSocketIdentity = socket, "p1", socketIdentity(socket)
			s.Conversation.SocketIdentity = s.HerdrSocketIdentity
			oldTime := s.Conversation.ObservedAt
			records := []session{s}
			if tc.duplicateActive {
				other := session{ID: strings.Repeat("b", 32), CLI: "codex", CodexSessionID: retiredSavedID, ProcessGroup: 1}
				records = append(records, other)
			}
			path := filepath.Join(root, "sessions.json")
			storeRetiredFixture(t, path, records...)
			calls := 0
			// Only the native reader's result is substituted. The real observer
			// persists updates and enforces baseline, ownership and quiet exit.
			read := func(context.Context, string, string, string) (*herdrIdentity, error) {
				defer func() { calls++ }()
				if calls == 0 {
					return tc.initial, nil
				}
				if len(tc.subsequent) == 0 {
					return nil, nil
				}
				return &tc.subsequent[min(calls-1, len(tc.subsequent)-1)], nil
			}
			start, finish := candidateIdentityCaptureWithReader(s.ID, s.RunToken, "codex", s.Conversation, false, read)
			start()
			if err := finish(); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var updated []session
			if err := json.Unmarshal(raw, &updated); err != nil {
				t.Fatal(err)
			}
			got := updated[0]
			if got.CodexSessionID != tc.wantID || (queryReferenceCheck(got) == nil) != tc.verified ||
				len(got.Conversation.History) < 1 ||
				!sameRetiredReceipt(got.Conversation.RetiredPrimarySelection, s.Conversation.RetiredPrimarySelection) {
				t.Fatalf("incorrectly trusted/overwrote evidence: %s %s", got.CodexSessionID, got.Conversation.Status)
			}
			if tc.verified && (!got.Conversation.ObservedAt.After(oldTime) || got.ConversationIDSource != "herdr-hook" || got.Recovery != "ready") {
				t.Fatal("fresh upstream proof not recorded", got.Conversation)
			}
		})
	}
}

func refForRetiredFixture(id string) *herdrIdentity {
	ref := retiredFixtureRef(id)
	return &ref
}

func TestRetiredCodexIdentityCannotClaimLivePane(t *testing.T) {
	s := retiredFixtureRecord(t)
	s.ProcessGroup, s.HerdrSocket, s.HerdrSocketIdentity, s.HerdrPane, s.HerdrTab = 1, "owned", "fixture-inode", "p1", "t1"
	agent := herdrAgent{Client: "codex", Pane: s.HerdrPane, Tab: s.HerdrTab, Terminal: "term", Workspace: "workspace", Reference: &s.Conversation.Reference}
	observe := func(s session) sessionView {
		return mergeHerdrAgentsWithSnapshot(t.Context(), []sessionView{{session: s}}, s.HerdrSocket, s.HerdrSocketIdentity, []herdrAgent{agent})[0]
	}
	if got := observe(s); got.Runtime.Associated || !strings.Contains(sessionAttention(got), "unverified") {
		t.Fatal("retired evidence claimed a live pane", got)
	}
	s.ConversationIDSource = "herdr-hook"
	if got := observe(s); !got.Runtime.Associated {
		t.Fatal("stock identity association regressed", got)
	}
	// A record with the receipt but no discriminator must fail closed.
	s.ConversationIDSource = ""
	if err := queryReferenceCheck(s); err == nil {
		t.Fatal("missing ID source turned the historic receipt into proof")
	}
	// A pre-retirement source without the saved body must also fail closed.
	s.ConversationIDSource, s.Conversation.RetiredPrimarySelection = "herdr:codex-primary-selection-v1", nil
	if err := queryReferenceCheck(s); err == nil {
		t.Fatal("missing receipt turned the historic source tag into proof")
	}
}
