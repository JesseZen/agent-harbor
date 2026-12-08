package main

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestWorkspacePaneLaunchReconcilesOriginalRunnerAfterRestart(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	s := session{ID: strings.Repeat("a", 32), Version: 2, Name: "launch fixture", CLI: "codex",
		Mode: "local", WorkingDirectory: project, Profile: &profileBinding{Client: "codex"}}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	s, err := getSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	server := startFakeHerdrServer(t, root)
	t.Setenv("HERDR_SOCKET_PATH", server.socket)
	opts, err := normalizePaneLaunchOptions(paneLaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	intent := workspacePaneLaunch{Action: newConversation, Options: opts, SocketIdentity: socketIdentity(server.socket)}
	req := workspaceStopRequest{ID: strings.Repeat("b", 32), Kind: paneLaunchKind, Session: s, HerdrSocket: server.socket, Launch: &intent}
	if _, err := enqueueWorkspaceStop(root, req); err != nil {
		t.Fatal(err)
	}
	conflict := req
	conflict.ID = strings.Repeat("c", 32)
	if _, err := enqueueWorkspaceStop(root, conflict); err == nil {
		t.Fatal("a second launch reserved the same Session")
	}
	job, err := readWorkspaceStop(root, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		return saveWorkspaceLaunchSession(tx, job, s, paneOpening, time.Now().Add(time.Minute))
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
	t.Setenv("HERDR_PANE_ID", "w1:p2")
	t.Setenv("HERDR_TAB_ID", "w1:t2")
	if err := authorizeWorkspaceSessionLaunch(s, req.ID, resumeConversation); err == nil {
		t.Fatal("a start reservation authorized a resume")
	}
	token := workspaceLaunchRunToken(req.ID)
	if decoded, err := hex.DecodeString(token); err != nil || len(decoded) != 24 || token == workspaceLaunchRunToken(conflict.ID) {
		t.Fatalf("invalid or reused runner token: %q", token)
	}
	if err := beginRun(s, newConversation, runPlan{Token: token, Operation: req.ID, SessionID: s.ID, Profile: s.Profile}); err != nil {
		t.Fatal(err)
	}
	if err := commitWorkspacePaneLaunch(s, req.ID, newConversation, func(current *session) error {
		current.ProcessGroup, current.HerdrPane, current.HerdrTab = 3, "w1:p2", "w1:t2"
		current.HerdrSocket, current.HerdrSocketIdentity = server.socket, intent.SocketIdentity
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	startWorkspaceRestoreTestAPI(t, root, harborService{})
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var output bytes.Buffer
		if err := workspaceCommand([]string{"launch-status", req.ID}, &output); err != nil {
			t.Fatal(err)
		}
		var receipt workspaceStopStatus
		if err := json.Unmarshal(output.Bytes(), &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.Phase == stopCompleted {
			if receipt.Pane == nil || receipt.Pane.PaneID != "w1:p2" || receipt.SessionID != s.ID {
				t.Fatalf("incorrect launch receipt: %+v", receipt)
			}
			break
		}
		if receipt.Phase == stopFailed || time.Now().After(end) {
			t.Fatalf("launch did not reconcile: %+v", receipt)
		}
	}
	again, err := requestWorkspaceSessionJob(t.Context(), workspaceSessionLaunchEndpoint, req.ID, &req)
	if err != nil || again.Pane == nil || again.Pane.PaneID != "w1:p2" {
		t.Fatalf("launch replay did not return the committed pane: %+v / %v", again, err)
	}
	if _, err := requestWorkspaceStop(t.Context(), "", nil); err == nil {
		t.Fatal("launch receipt appeared as the latest stop")
	}
}
