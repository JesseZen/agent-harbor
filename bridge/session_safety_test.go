package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAutomaticNameChangeDoesNotInvalidateSession(t *testing.T) {
	before := session{ID: "0123456789abcdef0123456789abcdef", Name: "project · local", AutoNamePending: true, AutoNameSync: true}
	after := before
	after.Name = "New Codex title"
	after.AutoNamePending = false
	if !sameSession(before, after) {
		t.Fatal("automatic title update invalidated the session")
	}
	if sessionStamp(before) != sessionStamp(after) {
		t.Fatal("automatic title update changed the pane launch stamp")
	}
}

func TestManualRenameAndRecoveryChangesStillInvalidateSession(t *testing.T) {
	before := session{ID: "0123456789abcdef0123456789abcdef", Name: "Existing name"}
	manualRename := before
	manualRename.Name = "User's name"
	if sameSession(before, manualRename) || sessionStamp(before) == sessionStamp(manualRename) {
		t.Fatal("manual rename did not invalidate the reviewed session")
	}
	automatic := before
	automatic.AutoNameSync = true
	changedRecovery := automatic
	changedRecovery.CodexSessionID = "01912345-6789-7abc-8def-0123456789ab"
	if sameSession(automatic, changedRecovery) || sessionStamp(automatic) == sessionStamp(changedRecovery) {
		t.Fatal("recovery identity change did not invalidate the reviewed session")
	}
}

func FuzzSessionApprovalSurvivesAuditFormatting(f *testing.F) {
	f.Add("original decision", false)
	f.Add("quotes, tabs\t, newlines\n, and <brackets>", true)
	f.Fuzz(func(t *testing.T, value string, tabs bool) {
		if len(value) > 4096 {
			t.Skip()
		}
		raw, err := json.Marshal(map[string]string{"connection": value})
		if err != nil {
			t.Fatal(err)
		}
		indent := "  "
		if tabs {
			indent = "\t"
		}
		var formatted bytes.Buffer
		if err := json.Indent(&formatted, raw, "", indent); err != nil {
			t.Fatal(err)
		}
		s := session{ID: "0123456789abcdef0123456789abcdef", Reassociations: []reassociationDecision{{Original: raw}}}
		a := session{ID: s.ID, Reassociations: []reassociationDecision{{Original: formatted.Bytes()}}}
		if !sameSession(s, a) {
			t.Fatal("formatting the audit record invalidated the approval")
		}
		changed, err := json.Marshal(map[string]string{"connection": value + "!"})
		if err != nil {
			t.Fatal(err)
		}
		a.Reassociations[0].Original = changed
		if sameSession(s, a) {
			t.Fatal("changing the saved connection did not invalidate the approval")
		}
	})
}

func TestResponsesFormatSurvivesOldPaneRewriteBeforeLaunch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		format     responsesFormat
		inlineOnly bool
	}{
		{name: "automatic", format: responsesAutomatic},
		{name: "responses", format: responsesStandard},
		{name: "responses-lite", format: responsesLite},
		{name: "existing record with inline format", format: responsesLite, inlineOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "bridge")
			t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
			seedLegacySessionStore(t, root)
			const model = "aihub/gpt-6.2-sol"
			draft := sessionDraft{Directory: t.TempDir(), Client: "codex", Connection: "magpie", Model: model, ResponsesFormat: tc.format}
			if err := draft.resolveResponsesFormat(true); err != nil {
				t.Fatal(err)
			}
			gateway := magpieInstance{ID: managedInstanceID, Kind: "managed", Address: "http://localhost:3437"}
			record, err := createSessionIntent(draft, gateway.Address, &gateway)
			if err != nil {
				t.Fatal(err)
			}
			if tc.inlineOnly {
				if err := os.Remove(filepath.Join(root, "session_responses.json")); err != nil {
					t.Fatal(err)
				}
			}
			reviewed, err := getSession(record.ID)
			if err != nil {
				t.Fatal(err)
			}
			// An older running pane writes every record using its original schema.
			legacy := reviewed
			legacy.ResponsesFormat, legacy.ResponsesLiteModel = "", ""
			data, err := json.Marshal([]session{legacy})
			if err != nil {
				t.Fatal(err)
			}
			if err := writeStateFile(filepath.Join(root, "sessions.json"), data); err != nil {
				t.Fatal(err)
			}
			if err := beginRun(reviewed, newConversation, runPlan{SessionID: record.ID, Token: "new-run"}); err != nil {
				t.Fatalf("begin launch after legacy rewrite: %v", err)
			}
			started, err := getSession(record.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !started.Started || started.ResponsesFormat != tc.format || started.ResponsesLiteModel != draft.ResponsesLiteModel {
				t.Fatalf("launch lost saved format: started=%v format=%q Lite route=%q", started.Started, started.ResponsesFormat, started.ResponsesLiteModel)
			}
		})
	}
}
