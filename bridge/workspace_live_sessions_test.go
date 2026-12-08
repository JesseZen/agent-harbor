package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func seedLegacySessionStore(t *testing.T, root string) {
	t.Helper()
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	if err := writeRestoreSessions(filepath.Join(root, "sessions.json"), []session{}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceLiveSessionsShareWorkspaceDatabase(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	created := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	used := created.Add(2 * time.Hour)
	first := session{ID: strings.Repeat("a", 32), CreatedAt: created, Version: 3,
		LastStartedAt: &created, LastActivityAt: &used, Conversation: &conversationEvidence{Status: "initial"}, HerdrPane: "w1:p1"}
	second := session{ID: strings.Repeat("b", 32), CreatedAt: created.Add(time.Hour), Version: 3, HerdrPane: first.HerdrPane}
	if err := withSessions(func([]session) ([]session, error) { return []session{second, first}, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(workspaceStatePath(root)); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"sessions.json", "session_organization.json", "session_responses.json"} {
		if _, err := os.Lstat(filepath.Join(root, rel)); !os.IsNotExist(err) {
			t.Fatalf("new workspace unexpectedly wrote %s: %v", rel, err)
		}
	}
	if list, err := listSavedSessions(); err != nil || len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("indexed activity ordering: %+v / %v", list, err)
	}
	if scoped, live, err := readLiveSessionPaneScope(root, first.ID); err != nil || !live || len(scoped) != 2 ||
		scoped[0].ID != first.ID || scoped[1].ID != second.ID {
		t.Fatalf("indexed pane lookup lost a competing Session claim: %+v / %v", scoped, err)
	}
	wantErr := errors.New("reject mutation")
	if err := withSessions(func(s []session) ([]session, error) {
		s[1].Conversation.Status = "invalid"
		return s, wantErr
	}); !errors.Is(err, wantErr) {
		t.Fatal(err)
	}
	if got, err := getSession(first.ID); err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("rejected mutation changed SQLite state: %+v / %v", got, err)
	}
	if err := withSessions(func(s []session) ([]session, error) {
		s[1].Conversation.Status = "verified"
		s[0], s[1] = s[1], s[0]
		return s[:1], nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, ok := readSessionRecordReadOnly(root, first.ID); !ok || got.Conversation.Status != "verified" ||
		!got.CreatedAt.Equal(created) || got.LastStartedAt == nil || !got.LastStartedAt.Equal(created) {
		t.Fatalf("indexed Session reader missed committed state: %+v", got)
	}
	if err := (harborService{}).SetPinned(sessionView{session: first}, true); err != nil {
		t.Fatal(err)
	}
	if found := readSessionsReadOnly(root); len(found) != 1 || !found[0].Pinned {
		t.Fatalf("SQLite Pin and removal are not visible to the sidebar: %+v", found)
	}
	if _, err := os.Lstat(filepath.Join(root, "session_organization.json")); !os.IsNotExist(err) {
		t.Fatalf("SQLite Pin wrote an organization sidecar: %v", err)
	}
}

func TestWorkspaceLiveSessionEditChangesOnlyTheTargetRow(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	target := session{ID: strings.Repeat("a", 32), Version: 3, AutoNameSync: true}
	other := session{ID: strings.Repeat("b", 32), Version: 3}
	if err := withSessions(func([]session) ([]session, error) { return []session{target, other}, nil }); err != nil {
		t.Fatal(err)
	}
	set, err := readSessionSet(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE live_sessions SET record = json_set(record, '$.future_field', 42) WHERE session_set = ? AND id = ?", set, target.ID); err != nil {
			return err
		}
		// Editing another Session should not need to decode this row.
		_, err := tx.Exec("UPDATE live_sessions SET record = json_set(record, '$.version', 99) WHERE session_set = ? AND id = ?", set, other.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := renameSessionReviewed(target, "Reviewed name"); err != nil {
		t.Fatal(err)
	}
	if err := (harborService{}).SetPinned(sessionView{session: target}, true); err != nil {
		t.Fatal(err)
	}
	if err := renameSessionReviewed(target, "Stale edit"); err == nil {
		t.Fatal("a reviewed rename accepted an outdated Session")
	}
	if err := readWorkspaceState(root, func(tx *sql.Tx) error {
		raw, err := queryLiveSessionRecord(tx, set, target.ID)
		if err != nil {
			return err
		}
		s, err := decodeLiveSession(target.ID, raw)
		if err != nil {
			return err
		}
		if s.Name != "Reviewed name" || s.AutoNameSync || !s.Pinned || !strings.Contains(raw, `"future_field":42`) {
			t.Fatalf("edit lost known or forward-compatible fields: %s", raw)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceLiveSessionMetadataClock(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	created := time.Unix(1750000000, 0).UTC()
	activeAt := created.Add(time.Hour)
	saved := session{
		ID: strings.Repeat("a", 32), Version: 3, Name: "original",
		CreatedAt: created, LastActivityAt: &activeAt,
	}
	if err := withSessions(func([]session) ([]session, error) { return []session{saved}, nil }); err != nil {
		t.Fatal(err)
	}
	if err := renameSession(saved.ID, "renamed"); err != nil {
		t.Fatal(err)
	}
	renamed, err := getSession(saved.ID)
	if err != nil || renamed.MetadataUpdatedAt == nil || !renamed.CreatedAt.Equal(created) ||
		renamed.LastActivityAt == nil || !renamed.LastActivityAt.Equal(activeAt) {
		t.Fatalf("manual edit mixed independent clocks: %+v / %v", renamed, err)
	}
	if err := renameSession(saved.ID, "renamed"); err != nil {
		t.Fatal(err)
	}
	noOp, err := getSession(saved.ID)
	if err != nil || noOp.MetadataUpdatedAt == nil || !noOp.MetadataUpdatedAt.Equal(*renamed.MetadataUpdatedAt) {
		t.Fatalf("repeating the same edit advanced metadata time: %+v / %v", noOp, err)
	}
	if err := (harborService{}).SetPinned(sessionView{session: noOp}, true); err != nil {
		t.Fatal(err)
	}
	pinned, err := getSession(saved.ID)
	if err != nil || !pinned.Pinned || pinned.MetadataUpdatedAt == nil ||
		pinned.MetadataUpdatedAt.Before(*renamed.MetadataUpdatedAt) || pinned.LastActivityAt == nil ||
		!pinned.LastActivityAt.Equal(activeAt) {
		t.Fatalf("pin did not preserve conversation activity independently: %+v / %v", pinned, err)
	}
}

func TestWorkspaceLiveSessionEditWaitsForBackupWriter(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	target := session{ID: strings.Repeat("a", 32), Version: 3}
	if err := withSessions(func([]session) ([]session, error) { return []session{target}, nil }); err != nil {
		t.Fatal(err)
	}

	held, release := make(chan struct{}), make(chan struct{})
	backupDone := make(chan error, 1)
	go func() {
		backupDone <- writeWorkspaceState(root, func(tx *sql.Tx) error {
			id := strings.Repeat("b", 32)
			request, err := json.Marshal(workspaceBackupRequest{OperationID: id})
			if err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT INTO backup_jobs (id, phase, repository, request) VALUES (?, 'queued', ?, ?)",
				id, "fixture", request); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	select {
	case <-held:
	case err := <-backupDone:
		t.Fatalf("backup writer did not reach its insert: %v", err)
	}
	started := make(chan struct{})
	editDone := make(chan error, 1)
	go func() {
		editDone <- editSessionRecord(root, target.ID, func(s *session) error {
			close(started)
			s.Pinned = true
			return nil
		})
	}()
	select {
	case <-started:
		t.Error("Session mutation read before it acquired the workspace write transaction")
	case <-time.After(60 * time.Millisecond):
	}
	close(release)
	if err := errors.Join(<-backupDone, <-editDone); err != nil {
		t.Fatal(err)
	}
	if s, err := getSession(target.ID); err != nil || !s.Pinned {
		t.Fatalf("Session edit was lost: %+v / %v", s, err)
	}
}

func TestWorkspaceSessionSchemaUpgradePreservesOperationHistory(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyWorkspaceStateFile(root, true); err != nil {
		t.Fatal(err)
	}
	db, err := openWorkspaceState(root)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("b", 32)
	_, err = db.Exec(workspaceStateSchema + workspaceBackupJobSchema +
		`INSERT INTO first_run VALUES (1, 'fresh', 0, '');`)
	if err == nil {
		_, err = db.Exec("INSERT INTO backup_jobs (id, phase, repository, request) VALUES (?, 'queued', ?, ?)",
			id, "s3:isolated-fixture", []byte(`{"operation_id":"`+id+`"}`))
	}
	closeErr := db.Close()
	if err := errors.Join(err, closeErr); err != nil {
		t.Fatal(err)
	}
	if err := withSessions(func([]session) ([]session, error) {
		return []session{{ID: strings.Repeat("a", 32), Version: 3}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := readWorkspaceState(root, func(tx *sql.Tx) error {
		version, err := workspaceStateVersion(tx)
		if err != nil || version != workspaceStateSchemaVersion {
			t.Fatalf("workspace database did not migrate: %d / %v", version, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if record, err := readFirstRun(root); err != nil || record.State != firstRunFresh || record.ReceiptSeen {
		t.Fatalf("migration changed the first-run state: %+v / %v", record, err)
	}
	if job, err := readWorkspaceBackupJob(root, id); err != nil || job.Phase != "queued" || job.OperationID != id {
		t.Fatalf("migration changed an existing backup operation: %+v / %v", job, err)
	}
}

func TestWorkspaceV3ReadsBeforeRestoreBindingMigration(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyWorkspaceStateFile(root, true); err != nil {
		t.Fatal(err)
	}
	db, err := openWorkspaceState(root)
	if err != nil {
		t.Fatal(err)
	}
	const id = "11111111111111111111111111111111"
	configure := func() error {
		if _, err := db.Exec(workspaceStateSchema + workspaceBackupJobSchema + workspaceLiveSessionSchema); err != nil {
			return err
		}
		for _, query := range []string{
			"INSERT INTO session_sets (id) VALUES (?1)",
			"INSERT INTO live_sessions (session_set, id, position, record) VALUES (?1, ?1, 0, json_object('id', ?1, 'version', 3))",
			"INSERT INTO first_run VALUES (1, 'restored', 0, ?1)",
		} {
			if _, err := db.Exec(query, id); err != nil {
				return err
			}
		}
		_, err := db.Exec(`INSERT INTO restore_jobs (id, phase, request, result)
			VALUES (?1, 'committed', CAST(json_object('snapshot_id', ?2) AS BLOB), CAST(json_object('snapshot_id', ?2) AS BLOB))`, id, restoreFixtureSnapshot)
		return err
	}
	if err := errors.Join(configure(), db.Close()); err != nil {
		t.Fatal(err)
	}
	if err := writeStateFile(filepath.Join(root, sessionSetPath), []byte(id+"\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := getSession(id); err != nil || got.ID != id {
		t.Fatalf("read v3 Session: %+v / %v", got, err)
	}
	if got, err := (harborService{}).FirstRunStatus(); err != nil || got.JobID != id || !got.ReceiptUnseen {
		t.Fatalf("read v3 restore receipt: %+v / %v", got, err)
	}
	if err := readWorkspaceState(root, func(tx *sql.Tx) error {
		version, err := workspaceStateVersion(tx)
		if err != nil || version != 3 {
			t.Fatalf("read migrated the workspace: %d / %v", version, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceLiveSessionRestoreSelectorPreservesPreviousRecords(t *testing.T) {
	base := backupTestDir(t)
	root := filepath.Join(base, "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	projectID := strings.Repeat("b", 32)
	beforeProject := filepath.Join(base, "before-project")
	afterProject := filepath.Join(base, "after-project")
	records := workspaceSessionRows{
		records:  []session{{ID: id, Version: 3, Name: "before"}},
		extras:   map[string]map[string]json.RawMessage{id: {"future_field": json.RawMessage(`"keep"`)}},
		projects: workspaceProjectBindings{beforeProject: projectID},
	}
	if err := records.install(root, root); err != nil {
		t.Fatal(err)
	}
	next, prev := filepath.Join(root, "next"), filepath.Join(root, "prev")
	for _, dir := range []string{next, prev} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	records.records[0].Name = "after"
	records.projects = workspaceProjectBindings{afterProject: projectID}
	if err := records.install(root, next); err != nil {
		t.Fatal(err)
	}
	if got, err := getSession(id); err != nil || got.Name != "before" {
		t.Fatalf("staged rows became visible early: %+v / %v", got, err)
	}
	if _, err := swapRestorePaths(root, next, prev, []restoreReplaceJournalEntry{{Path: sessionSetPath, HadOld: true}}, os.Rename); err != nil {
		t.Fatal(err)
	}
	if err := renameSession(id, "renamed"); err != nil {
		t.Fatal(err)
	}
	if got, err := getSession(id); err != nil || got.Name != "renamed" {
		t.Fatalf("committed selector or row update was lost: %+v / %v", got, err)
	}
	if prior, err := readRestoreSessionRecords(root, prev); err != nil || len(prior) != 1 || prior[0].Name != "before" {
		t.Fatalf("mutation changed previous session set: %+v / %v", prior, err)
	}
	set, err := readSessionSet(root)
	if err != nil {
		t.Fatal(err)
	}
	exported, err := exportLiveSessions(root, set)
	if err != nil || string(exported.extras[id]["future_field"]) != `"keep"` {
		t.Fatalf("mutation lost a forward-compatible Session field: %+v / %v", exported, err)
	}
	if exported.projects[afterProject] != projectID || exported.projects[beforeProject] != "" {
		t.Fatalf("switch did not select the restored project bindings: %v", exported.projects)
	}
	archiveSet, err := readSessionSet(prev)
	if err != nil {
		t.Fatal(err)
	}
	if err := rebindArchivedProfiles(root, prev, profileRegistry{}, &restoreResult{}); err != nil {
		t.Fatal(err)
	}
	cloneSet, err := readSessionSet(prev)
	if err != nil || cloneSet == archiveSet {
		t.Fatalf("replacement rollback did not clone the archived set: %s / %v", cloneSet, err)
	}
	bindings, err := loadWorkspaceProjectBindings(root, cloneSet)
	if err != nil || len(bindings) != 1 || bindings[beforeProject] != projectID {
		t.Fatalf("replacement rollback lost the archived project binding: %v / %v", bindings, err)
	}
}
