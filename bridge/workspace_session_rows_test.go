package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupWorkspaceSessionCheckpoint(t *testing.T) {
	base, root, _ := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("1", 32)
	extra := json.RawMessage(`{"retained":true}`)
	saved := session{
		ID: id, Version: 3, Name: "follow up", CLI: "codex", Mode: "magpie",
		CodexSessionID: "a1d31338-0829-4fa5-a384-847e7b0dcb72",
		CreatedAt:      time.Unix(1760000000, 0).UTC(),
	}
	if err := writeRestoreSessions(filepath.Join(root, "sessions.json"), []session{saved},
		map[string]map[string]json.RawMessage{id: {"future_field": extra}}); err != nil {
		t.Fatal(err)
	}
	backupFixtureJSON(t, filepath.Join(root, "session_organization.json"), sessionOrgFile{
		Version: 1, Entries: map[string]sessionOrgState{id: {Pinned: true, Archived: true}},
	})
	backupFixtureJSON(t, filepath.Join(root, "session_responses.json"), sessionResponsesFormats{
		id: {Format: responsesFormat("json"), LiteModel: "fixture-model"},
	})
	state := filepath.Join(base, "payload", "state")
	stager := backupStager{ctx: context.Background(), root: root, stage: filepath.Dir(state)}
	rows, err := stager.stageSessions()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, sessionCheckpointPath)
	if err := writeSessionCheckpoint(context.Background(), path, rows); err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.Stat(path)
	if err != nil || onDisk.Mode().Perm() != 0600 {
		t.Fatalf("checkpoint mode: %v / %v", onDisk, err)
	}
	if _, err := readSessionCheckpoint(context.Background(), path, 0); err == nil {
		t.Fatal("checkpoint reader accepted an incorrect manifest count")
	}

	// A v1 SQLite checkpoint is authoritative even if a stale JSON artifact
	// or sidecar was included by the source.
	backupFixtureWrite(t, filepath.Join(state, "sessions.json"), "ignored stale JSON")
	backupFixtureWrite(t, filepath.Join(state, "session_organization.json"), "ignored stale sidecar")
	backupFixtureWrite(t, filepath.Join(state, "session_responses.json"), "ignored stale sidecar")
	next := filepath.Join(base, "next")
	if err := os.Mkdir(next, 0700); err != nil {
		t.Fatal(err)
	}
	if err := stageRestoreState(context.Background(), filepath.Dir(state), next,
		backupManifest{SessionStore: sessionCheckpointFormat, SessionsCount: 1}, false); err != nil {
		t.Fatal(err)
	}
	restored := backupFixtureMustRead(t, filepath.Join(next, "sessions.json"))
	var records []session
	if err := json.Unmarshal([]byte(restored), &records); err != nil || len(records) != 1 {
		t.Fatalf("invalid staged restore sessions: %v / %v", records, err)
	}
	got := records[0]
	if got.ID != id || got.CodexSessionID != saved.CodexSessionID || !got.Pinned || !got.Archived ||
		got.ResponsesFormat != "json" || got.ResponsesLiteModel != "fixture-model" ||
		!json.Valid(extractUnknownSessionFields([]byte(restored), records)[id]["future_field"]) {
		t.Fatalf("workspace checkpoint omitted saved session data: %+v", got)
	}
	freshTestAbsent(t, filepath.Join(next, "session_organization.json"), filepath.Join(next, "session_responses.json"))
}
