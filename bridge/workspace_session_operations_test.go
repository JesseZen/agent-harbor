package main

import (
	"database/sql"
	"strings"
	"testing"
)

func TestWorkspaceSessionOrganizationReplaysCommittedIntent(t *testing.T) {
	_, root, home := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	herdr := startFakeHerdrServer(t, root)
	t.Setenv("HERDR_SOCKET_PATH", herdr.socket)
	saved := session{Version: 3, ID: strings.Repeat("a", 32), CLI: "codex", Name: "fixture", WorkingDirectory: home}
	if err := withSessions(func([]session) ([]session, error) { return []session{saved}, nil }); err != nil {
		t.Fatal(err)
	}
	socket, stop := startWorkspaceTestAPIWithStop(t, root, harborService{})
	service := workspaceAppService{}
	ctx := t.Context()
	post := func(op workspaceSessionOperation) string {
		t.Helper()
		var reply workspaceSessionOperationReply
		if err := callWorkspaceEndpoint(ctx, socket, workspaceSessionOperationEndpoint, "", op, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.ID != op.ID {
			t.Fatalf("different operation in response: %+v", reply)
		}
		return reply.Error
	}
	read := func() sessionView {
		t.Helper()
		got, err := service.GetContext(ctx, saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if err := service.SetPinned(read(), true); err != nil {
		t.Fatal(err)
	}
	before := read()
	if !before.Pinned || before.MetadataUpdatedAt == nil {
		t.Fatal("pin did not save metadata")
	}
	op := workspaceSessionOperation{ID: strings.Repeat("1", 32), SessionID: saved.ID,
		Action: "archive", Expected: &before.session, HerdrSocket: herdr.socket}
	if msg := post(op); msg != "" {
		t.Fatal(msg)
	}
	archived := read()
	if !archived.Archived || !archived.Pinned || archived.ArchivedAt == nil {
		t.Fatal("archive lost expected organization state")
	}
	if err := service.Unarchive(archived); err != nil {
		t.Fatal(err)
	}
	after := read()
	if after.Archived || after.ArchivedAt != nil || !after.Pinned {
		t.Fatal("unarchive did not preserve pin")
	}
	stop()
	socket = startWorkspaceRestoreTestAPI(t, root, harborService{})
	if msg := post(op); msg != "" || !sameSession(read().session, after.session) {
		t.Fatalf("old retry overwrote a newer action: %s", msg)
	}
	op.Action = "unarchive"
	if msg := post(op); !strings.Contains(msg, "different request") {
		t.Fatalf("operation ID was reusable with a different action: %s", msg)
	}
	op.ID, op.Action = strings.Repeat("2", 32), "archive"
	if msg := post(op); !strings.Contains(msg, "session changed") {
		t.Fatalf("fresh operation accepted stale archive approval: %s", msg)
	}
	// A failed transaction rolls the metadata change back with the receipt.
	op = workspaceSessionOperation{ID: strings.Repeat("3", 32), SessionID: saved.ID, Action: "unpin"}
	sqlite := func(query string) {
		t.Helper()
		if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			_, err := tx.Exec(query)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	sqlite(`CREATE TRIGGER fail_receipt BEFORE INSERT ON session_operations
		BEGIN SELECT RAISE(ABORT, 'fixture receipt failure'); END`)
	if msg := post(op); !strings.Contains(msg, "fixture receipt failure") || !sameSession(read().session, after.session) {
		t.Fatalf("partial update after receipt failure: %s", msg)
	}
	sqlite("DROP TRIGGER fail_receipt")
	if msg := post(op); msg != "" || read().Pinned {
		t.Fatalf("failed commit could not be retried: %s", msg)
	}
}
