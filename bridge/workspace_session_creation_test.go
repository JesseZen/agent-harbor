package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestWorkspaceSessionCreationReplaysOriginalResult(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	service := workspaceAppService{}
	profile := mustProfile(t, service.harborService, "Creation")
	binding := bindingFor(profile)
	socket, stop := startWorkspaceTestAPIWithStop(t, root, harborService{})
	draft := sessionDraft{Client: "codex", Connection: "local", Directory: project, Name: "Project",
		Profile: &binding, RecoveryChoice: "skip"}
	parent, err := service.Create(draft)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := getSession(parent.ID)
	if err != nil || !sameSession(parent, saved) || parent.CreatedAt.IsZero() ||
		parent.Started || !parent.RecoverySetupSkipped || parent.Profile == nil || *parent.Profile != binding || !validID(parent.ProjectID) {
		t.Fatalf("unexpected creation receipt: %+v, read error: %v", parent, err)
	}
	if _, err := os.Stat(filepath.Join(root, "sessions.json")); !os.IsNotExist(err) {
		t.Fatalf("creation must use SQLite: %v", err)
	}

	// A request can arrive twice while the first response is still in flight.
	draft.Name, draft.InheritParent, draft.Role = "Review", true, "@audit"
	draft.Directory = filepath.Join(project, "child")
	if err := os.Mkdir(draft.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	op := workspaceCreationFixture(t, service, strings.Repeat("8", 32), draft)
	op.Creation.Origin = sessionParentOrigin{SessionID: parent.ID}
	t.Setenv("AGENT_HARBOR_SESSION_ID", strings.Repeat("f", 32))
	var replies [8]workspaceSessionOperationReply
	var transportErrors [len(replies)]error
	var requests sync.WaitGroup
	for i := range replies {
		requests.Go(func() {
			transportErrors[i] = callWorkspaceEndpoint(t.Context(), socket, workspaceSessionOperationEndpoint, "", op, &replies[i])
		})
	}
	requests.Wait()
	for i, reply := range replies {
		if transportErrors[i] != nil || reply.ID != op.ID || reply.Error != "" || reply.Session == nil {
			t.Fatalf("creation response %d: %+v / %v", i, reply, transportErrors[i])
		}
	}
	child := *replies[0].Session
	if child.ParentID != parent.ID || child.RootID != parent.ID || child.Role != "audit" || child.Name != "Review" || child.ProjectID != parent.ProjectID {
		t.Fatalf("creation used the wrong lineage or draft: %+v", child)
	}
	for _, reply := range replies[1:] {
		if !sameSession(child, *reply.Session) {
			t.Fatal("concurrent request returned a different session")
		}
	}
	rows, live, err := readLiveSessionList(root, false)
	if err != nil || !live || len(rows) != 2 || rows[0].ID != parent.ID || rows[1].ID != child.ID {
		t.Fatalf("expected two persisted sessions in insertion order, found %d / %v", len(rows), err)
	}

	if err := renameSession(child.ID, "Changed"); err != nil {
		t.Fatal(err)
	}
	stop()
	socket = startWorkspaceRestoreTestAPI(t, root, harborService{})
	reply := postWorkspaceSessionOperation(t, socket, op)
	if reply.Session == nil || !sameSession(*reply.Session, child) {
		t.Fatalf("replay lost the original result: %+v", reply)
	}
	changed, err := getSession(child.ID)
	if err != nil || changed.Name != "Changed" {
		t.Fatalf("replay overwrote a later edit: %q / %v", changed.Name, err)
	}
	if err := removeSession(changed); err != nil {
		t.Fatal(err)
	}
	reply = postWorkspaceSessionOperation(t, socket, op)
	if reply.Session == nil || !sameSession(*reply.Session, child) {
		t.Fatalf("replay after removal lost the original result: %+v", reply)
	}
	if _, err := getSession(child.ID); !errors.Is(err, errSessionNotFound) {
		t.Fatalf("replay recreated the removed session: %v", err)
	}
	op.Creation.Draft.Name = "Different intent"
	if reply := postWorkspaceSessionOperation(t, socket, op); !strings.Contains(reply.Error, "different request") {
		t.Fatalf("operation ID accepted a different draft: %+v", reply)
	}
}

func TestWorkspaceSessionCreationCommitsWithReceipt(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	service := workspaceAppService{}
	profile := mustProfile(t, service.harborService, "Creation")
	binding := bindingFor(profile)
	socket := startWorkspaceRestoreTestAPI(t, root, harborService{})
	draft := sessionDraft{Client: "codex", Connection: "local", Directory: project, Profile: &binding,
		Standalone: true, InheritParent: true}
	op := workspaceCreationFixture(t, service, strings.Repeat("9", 32), draft)
	sqlite := func(query string) {
		t.Helper()
		if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			_, err := tx.Exec(query)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	sqlite(`CREATE TRIGGER fail_creation_receipt BEFORE INSERT ON session_operations
		BEGIN SELECT RAISE(ABORT, 'fixture creation receipt failure'); END`)
	reply := postWorkspaceSessionOperation(t, socket, op)
	if reply.Session != nil || !strings.Contains(reply.Error, "fixture creation receipt failure") {
		t.Fatalf("creation receipt failure was hidden: %+v", reply)
	}
	if rows, live, err := readLiveSessionList(root, false); err != nil || !live || len(rows) != 0 {
		t.Fatalf("creation survived a failed receipt: %d sessions / %v", len(rows), err)
	}
	set, err := readSessionSet(root)
	if err != nil {
		t.Fatal(err)
	}
	if projects, err := loadWorkspaceProjectBindings(root, set); err != nil || len(projects) != 0 {
		t.Fatalf("project binding survived a failed receipt: %v / %v", projects, err)
	}
	sqlite("DROP TRIGGER fail_creation_receipt")
	reply = postWorkspaceSessionOperation(t, socket, op)
	if reply.Error != "" || reply.Session == nil || reply.Session.ParentID != "" || !reply.Session.AutoNamePending {
		t.Fatalf("failed creation could not be retried: %+v", reply)
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	if projects, err := loadWorkspaceProjectBindings(root, set); err != nil || len(projects) != 1 || projects[project] != reply.Session.ProjectID {
		t.Fatalf("created session and project binding differ: %v / %v", projects, err)
	}
	if err := os.Rename(project, project+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	if replay := postWorkspaceSessionOperation(t, socket, op); replay.Session == nil || !sameSession(*reply.Session, *replay.Session) {
		t.Fatalf("project replacement blocked replay of a committed creation: %+v", replay)
	}
	op.ID = strings.Repeat("a", 32)
	if reply := postWorkspaceSessionOperation(t, socket, op); !strings.Contains(reply.Error, "working directory changed") {
		t.Fatalf("creation accepted a replaced project: %+v", reply)
	}
	if current, err := readSessionSet(root); err != nil || current != set {
		t.Fatalf("creation unexpectedly changed the selected set: %q / %v", current, err)
	}
}

func TestWorkspaceSessionCreationRetriesLostResponse(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	service := workspaceAppService{}
	binding := bindingFor(mustProfile(t, service.harborService, "Creation"))
	if err := writeWorkspaceState(root, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	path, err := workspaceServiceSocket(root)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerWorkspaceSessionOperations(mux, t.Context(), root)
	var attempts atomic.Int32
	discarded := make(chan workspaceSessionOperationReply, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) != 1 {
			mux.ServeHTTP(w, r)
			return
		}
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, r)
		var first workspaceSessionOperationReply
		if err := json.Unmarshal(recorder.Body.Bytes(), &first); err != nil {
			t.Errorf("decode the committed response: %v", err)
		}
		discarded <- first
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("interrupt response: %v", err)
			return
		}
		conn.Close()
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("workspace test server: %v", err)
		}
	})
	got, err := service.Create(sessionDraft{Client: "codex", Connection: "local", Directory: project, Profile: &binding})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case first := <-discarded:
		if first.Error != "" || first.Session == nil || !sameSession(*first.Session, got) {
			t.Fatalf("retry did not recover the committed response: %+v", first)
		}
	default:
		t.Fatal("first HTTP response was never discarded")
	}
	if rows, live, err := readLiveSessionList(root, false); err != nil || !live || len(rows) != 1 || attempts.Load() != 2 {
		t.Fatalf("expected one record and two requests, got %d records and %d requests / %v", len(rows), attempts.Load(), err)
	}
}

func TestWorkspaceSessionCreationKeepsClaudeCallerEvidence(t *testing.T) {
	f := newClaudeStageFixture(t)
	binding := f.createProfile(t)
	socket := startWorkspaceRestoreTestAPI(t, f.state, harborService{})
	t.Setenv("ANTHROPIC_API_KEY", "synthetic-caller-key")
	service := workspaceAppService{}
	draft := sessionDraft{Client: claudeClient, Connection: "local", Directory: f.project, Profile: &binding}
	op := workspaceCreationFixture(t, service, strings.Repeat("a", 32), draft)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("PATH", filepath.Join(f.root, "absent-bin"))
	reply := postWorkspaceSessionOperation(t, socket, op)
	saved := reply.Session
	if reply.Error != "" || saved == nil || saved.ClaudeEnvironment == nil ||
		saved.ClaudeEnvironment.Executable != filepath.Join(f.bin, "claude") ||
		saved.ClaudeEnvironment.SettingsDigest != op.Creation.Claude.SettingsDigest ||
		saved.ClaudeEnvironment.ConfigDir != f.config {
		t.Fatalf("creation lost the caller's Claude evidence: %+v", reply)
	}
}

func TestWorkspaceSessionCreationKeepsAGYOptions(t *testing.T) {
	base, root, project := backupRestoreFixture(t)
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	program := filepath.Join(base, "agy")
	if err := writeNativeClientFixture(program, []byte("#!/bin/sh\necho 1.5.19\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", base)
	service := workspaceAppService{}
	binding, err := service.EnsureAGYProfileBinding()
	if err != nil {
		t.Fatal(err)
	}
	herdr := startFakeHerdrServer(t, root)
	herdr.setIntegrations([]clientCapability{{Target: agyIntegrationTarget, Command: agyClient, Available: true, Integration: "current"}})
	t.Setenv("HERDR_SOCKET_PATH", herdr.socket)
	startWorkspaceRestoreTestAPI(t, root, harborService{})
	got, err := service.Create(sessionDraft{
		Client: agyClient, Connection: "local", Directory: project, Profile: &binding,
		AGYOptions: &agyOptions{Model: "gemini-3-pro", Mode: "accept-edits"},
	})
	if err != nil || got.AGYEnvironment == nil || got.AGYEnvironment.Executable != program ||
		got.AGYOptions == nil || got.AGYOptions.Model != "gemini-3-pro" || got.AGYOptions.Mode != "accept-edits" {
		t.Fatalf("creation lost Antigravity evidence or options: %+v / %v", got, err)
	}
	view, err := service.GetContext(t.Context(), got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.SaveSessionAGYOptions(view, agyOptions{Model: "gemini-3-pro", Mode: "plan"}); err != nil {
		t.Fatal(err)
	}
	updated, err := getSession(got.ID)
	if err != nil || updated.AGYOptions == nil || updated.AGYOptions.Mode != "plan" ||
		updated.AGYEnvironment == nil || *updated.AGYEnvironment != *got.AGYEnvironment ||
		!sameProfileBinding(updated.Profile, got.Profile) {
		t.Fatalf("AGY edit did not preserve the prepared environment: %+v / %v", updated, err)
	}
}

func workspaceCreationFixture(t *testing.T, service workspaceAppService, id string, draft sessionDraft) workspaceSessionOperation {
	t.Helper()
	creation, err := service.prepareSessionCreation(draft)
	if err != nil {
		t.Fatal(err)
	}
	creation.ProjectIdentity, err = observedDirectoryIdentity(creation.Draft.Directory)
	if err != nil {
		t.Fatal(err)
	}
	return workspaceSessionOperation{ID: id, Action: "create", Creation: &creation}
}

func postWorkspaceSessionOperation(t *testing.T, socket string, op workspaceSessionOperation) workspaceSessionOperationReply {
	t.Helper()
	var reply workspaceSessionOperationReply
	if err := callWorkspaceEndpoint(t.Context(), socket, workspaceSessionOperationEndpoint, "", op, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.ID != op.ID {
		t.Fatalf("different operation in response: %+v", reply)
	}
	return reply
}
