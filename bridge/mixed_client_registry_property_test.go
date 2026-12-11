package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A real registry and real 0600 capture in a brand-new home, never JSON for
// the roster. No client binary is executed by this storage property.
func mixedStoppedSQLiteFixture(t *testing.T, client string) (string, sessionView, stoppedPreviewTarget) {
	t.Helper()
	root := testManagedHome(t)
	v := stoppedSessionFixture(testSessionID('a'), "primary", "stable")
	v.Version, v.WorkingDirectory, v.CLI = 3, root, client
	v.CreatedAt = time.Unix(700, 0)
	v.Profile = &profileBinding{WorkspaceID: testSessionID('d'), ProfileID: testSessionID('e'), Client: client, EnvironmentID: testSessionID('f')}
	v.Ended = &endedEvidence{RunToken: v.RunToken, Terminal: "terminal-1", SocketIdentity: v.HerdrSocketIdentity, Pane: v.HerdrPane}
	v.Conversation = &conversationEvidence{Reference: herdrIdentity{Source: "herdr:" + client, Agent: client, Kind: "id", Value: mixedUUID1}, Status: "observed", RunToken: v.RunToken}
	if client == "codex" {
		v.CodexSessionID = mixedUUID1
	}
	other := v.session
	other.ID = testSessionID('b')
	other.Name = "untouched-other-client"
	other.RunToken = "other-run"
	other.CLI = claudeClient
	if client == claudeClient {
		other.CLI = "codex"
	}
	if err := withSessions(func([]session) ([]session, error) { return []session{v.session, other}, nil }); err != nil {
		t.Fatal(err)
	}
	if legacy, err := hasLegacySessionStore(root); err != nil || legacy {
		t.Fatalf("legacy store present: %v %v", legacy, err)
	}
	if _, err := readSessionSet(root); err != nil {
		t.Fatalf("no active SQLite set: %v", err)
	}
	if s, live, err := lookupLiveSession(root, v.ID); !live || err != nil || s.CLI != client {
		t.Fatalf("SQLite readback: live=%v row=%s err=%v", live, s.CLI, err)
	}
	target, ok := stoppedTargetForPreview(v)
	if !ok {
		t.Fatal("test target not eligible")
	}
	source := previewTarget{id: v.ID, client: client, run: v.RunToken, instance: v.HerdrSocketIdentity, tab: v.HerdrTab, pane: v.HerdrPane, terminal: v.Ended.Terminal, profile: *v.Profile}
	if err := saveStoppedPreview(root, source, previewSnapshot{lines: []string{"DURABLE-" + client}}, *v.LastExitAt); err != nil {
		t.Fatal(err)
	}
	return root, v, target
}
func updateMixedPrimary(t *testing.T, id string, mutate func(*session) bool) {
	t.Helper()
	if err := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == id {
				if !mutate(&all[i]) {
					all = append(all[:i], all[i+1:]...)
				}
				return all, nil
			}
		}
		return nil, errSessionNotFound
	}); err != nil {
		t.Fatal(err)
	}
}

// This black-box negative control also compiles against the unpatched ABC/E:
// unchanged run token is not permission to render a historical other client's
// screen once the authoritative record changed.
func TestMixedClientsStoppedCurrentOwnerBlackBox(t *testing.T) {
	for _, client := range []string{"codex", claudeClient} {
		t.Run(client, func(t *testing.T) {
			root, v, target := mixedStoppedSQLiteFixture(t, client)
			actual, ok, err := (harborService{}).ReadStoppedPreview(context.Background(), target)
			if !ok || err != nil || strings.Join(actual.lines, "") != "DURABLE-"+client {
				t.Fatalf("stable owner rejected: ok=%t err=%v", ok, err)
			}
			updateMixedPrimary(t, v.ID, func(s *session) bool {
				s.CLI = "codex"
				if client == "codex" {
					s.CLI = claudeClient
				}
				return true
			})
			got, ok, err := (harborService{}).ReadStoppedPreview(context.Background(), target)
			if ok || err != nil || len(got.lines) != 0 {
				t.Errorf("old client screen published after SQLite owner switch; returned-body=%t", len(got.lines) > 0)
			}
			other, live, err := lookupLiveSession(root, testSessionID('b'))
			if !live || err != nil || other.RunToken != "other-run" {
				t.Fatal("sibling record changed")
			}
		})
	}
}
