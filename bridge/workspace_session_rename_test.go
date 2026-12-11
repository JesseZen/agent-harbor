package main

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestWorkspaceSessionRenameReconcilesOnlyOriginalTarget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restart bool
		replace bool
	}{
		{name: "transient error"},
		{name: "restore pending labels on restart", restart: true},
		{name: "ignore replacement terminal", restart: true, replace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, root, project := backupRestoreFixture(t)
			if err := ensureHome(root); err != nil {
				t.Fatal(err)
			}
			herdr := startFakeHerdrServer(t, root)
			t.Setenv("HERDR_SOCKET_PATH", herdr.socket)
			change := make(chan string, 12)
			var refusePane atomic.Bool
			refusePane.Store(true)
			herdr.mu.Lock()
			herdr.rename = func(method string, params map[string]any) bool {
				change <- method
				return method != "pane.rename" || !refusePane.Load()
			}
			herdr.mu.Unlock()
			saved, agent := workspaceRenameFixture(t, project, herdr.socket)
			herdr.setAgents([]herdrAgent{agent})
			socket, stop := startWorkspaceTestAPIWithStop(t, root, harborService{})
			service := workspaceAppService{}
			view, err := service.GetContext(t.Context(), saved.ID)
			if err != nil || !view.Runtime.Associated {
				t.Fatalf("fixture is not attributed to its live Session: %+v, %v", view.Runtime, err)
			}
			// A live Session holds the launch lock for the lifetime of its client.
			lock, err := lockSession(saved.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			op := workspaceSessionOperation{ID: strings.Repeat("1", 32), SessionID: view.ID, Action: "rename",
				Expected: &view.session, HerdrSocket: herdr.socket,
				Rename: &workspaceRename{Name: "工作区同步", Observation: view.Runtime}}
			reply := postWorkspaceSessionOperation(t, socket, op)
			if !reply.LabelsPending || !strings.Contains(reply.Error, "Session name saved") {
				t.Fatalf("partial label update was not distinguishable from save failure: %+v", reply)
			}
			current, err := getSession(saved.ID)
			if err != nil || current.Name != op.Rename.Name || current.AutoNameSync || current.MetadataUpdatedAt == nil {
				t.Fatalf("name did not commit: %q / %v", current.Name, err)
			}
			if got := len(change); got != 2 {
				t.Fatalf("expected two label attempts before the response, got %d", got)
			}
			if first, second := <-change, <-change; first != "agent.rename" || second != "pane.rename" {
				t.Fatalf("unexpected label effects before interruption: %s, %s", first, second)
			}
			if tc.restart {
				stop()
			}
			refusePane.Store(false)
			if tc.replace {
				agent.Terminal = "replacement"
				herdr.setAgents([]herdrAgent{agent})
			}
			if tc.restart {
				socket = startWorkspaceRestoreTestAPI(t, root, harborService{})
			}
			for deadline := time.Now().Add(9 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				var pending int
				err := readWorkspaceState(root, func(tx *sql.Tx) error {
					return tx.QueryRow("SELECT count(*) FROM session_label_updates").Scan(&pending)
				})
				if err != nil {
					t.Fatal(err)
				}
				if pending == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("service did not reconcile the durable label update")
				}
			}
			var methods []string
			for len(change) != 0 {
				methods = append(methods, <-change)
			}
			if tc.replace {
				if len(methods) != 0 {
					t.Fatalf("replayed onto replacement terminal: %v", methods)
				}
			} else if want := []string{"agent.rename", "pane.rename", "tab.rename"}; !reflect.DeepEqual(methods, want) {
				t.Fatalf("expected all original label writes after restart: %v", methods)
			}
			reply = postWorkspaceSessionOperation(t, socket, op)
			if reply.Error != "" || len(change) != 0 {
				t.Fatalf("completed operation repeated label writes: %+v", reply)
			}
			again, err := getSession(current.ID)
			if err != nil || !sameSession(again, current) {
				t.Fatalf("replay changed the committed Session: %v", err)
			}
			op.Rename.Name = "different intent"
			if reply := postWorkspaceSessionOperation(t, socket, op); !strings.Contains(reply.Error, "different request") {
				t.Fatalf("rename allowed reuse with a different intent: %+v", reply)
			}
		})
	}
}

func TestWorkspaceSessionRenameRejectsStaleReviewsAndRollsBack(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	herdr := startFakeHerdrServer(t, root)
	t.Setenv("HERDR_SOCKET_PATH", herdr.socket)
	saved, agent := workspaceRenameFixture(t, project, herdr.socket)
	herdr.setAgents([]herdrAgent{agent})
	socket := startWorkspaceRestoreTestAPI(t, root, harborService{})
	service := workspaceAppService{}
	view, err := service.GetContext(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	agent.Terminal = "replacement"
	herdr.setAgents([]herdrAgent{agent})
	if err := service.RenameObserved(view, "wrong terminal"); err == nil || !strings.Contains(err.Error(), "runtime target changed") {
		t.Fatalf("rename accepted stale runtime review: %v", err)
	}
	agent.Terminal = view.Runtime.Terminal
	herdr.setAgents([]herdrAgent{agent})
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER fail_label_intent BEFORE INSERT ON session_label_updates
			BEGIN SELECT RAISE(ABORT, 'fixture label intent failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	op := workspaceSessionOperation{ID: strings.Repeat("2", 32), SessionID: view.ID, Action: "rename",
		Expected: &view.session, HerdrSocket: herdr.socket,
		Rename: &workspaceRename{Name: "failed save", Observation: view.Runtime}}
	reply := postWorkspaceSessionOperation(t, socket, op)
	if reply.LabelsPending || !strings.Contains(reply.Error, "fixture label intent failure") {
		t.Fatalf("failed label-intent commit was reported as saved: %+v", reply)
	}
	if current, err := getSession(saved.ID); err != nil || current.Name != saved.Name || !current.AutoNameSync {
		t.Fatalf("rename changed metadata without recording the intent: %q / %v", current.Name, err)
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("DROP TRIGGER fail_label_intent")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.Rename(saved.ID, "saved with labels pending"); !errors.Is(err, errSessionLabelsPending) {
		t.Fatalf("public rename lost partial-success classification: %v", err)
	}
}

func workspaceRenameFixture(t *testing.T, project, socket string) (session, herdrAgent) {
	t.Helper()
	reference := herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "fixture"}
	s := session{Version: 3, ID: strings.Repeat("a", 32), Name: "Before", CLI: "codex", Mode: "local",
		WorkingDirectory: project, Started: true, RunToken: "run", ProcessGroup: syscall.Getpgrp(),
		HerdrSocket: socket, HerdrSocketIdentity: socketIdentity(socket), HerdrPane: "w1:p1", HerdrTab: "w1:t1",
		AutoNameSync: true}
	s.Conversation = &conversationEvidence{Reference: reference, RunToken: s.RunToken, Pane: s.HerdrPane,
		SocketIdentity: s.HerdrSocketIdentity, Status: "observed"}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	return s, herdrAgent{Pane: s.HerdrPane, Tab: s.HerdrTab, Client: s.CLI, Workspace: "w1",
		Terminal: "original", Activity: "idle", Reference: &reference}
}
