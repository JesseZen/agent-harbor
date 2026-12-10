package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"syscall"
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
	server.setPane("w1:p2", true)
	server.mu.Lock()
	server.tabs = map[string]string{"w1:p2": "w1:t2"}
	server.mu.Unlock()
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

func TestWorkspaceReadyReceiptRejectsStaleEvidence(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	server := startFakeHerdrServer(t, root)
	server.setPane("p", true)
	t.Setenv("HERDR_SOCKET_PATH", server.socket)
	group := syscall.Getpgrp()
	const thread = "01912345-6789-7abc-8def-0123456789ab"
	s := session{ID: strings.Repeat("a", 32), Version: 3, Name: "receipt fixture", CLI: "codex", WorkingDirectory: project,
		Started: true, Recovery: "ready", CodexSessionID: thread, Profile: &profileBinding{Client: "codex"},
		Conversation: &conversationEvidence{Status: "observed", Provenance: "herdr-pane-observation",
			ObservedAt: time.Now(), Pane: "previous", SocketIdentity: "previous", RunToken: "old",
			Reference: herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: thread}}}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	s, err := getSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := normalizePaneLaunchOptions(paneLaunchOptions{Wait: true, WaitTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	req := workspaceStopRequest{
		ID: strings.Repeat("b", 32), Kind: paneLaunchKind, Session: s, HerdrSocket: server.socket,
		Launch: &workspacePaneLaunch{Action: resumeConversation, Options: opts, SocketIdentity: socketIdentity(server.socket)},
	}
	if _, err := enqueueWorkspaceStop(root, req); err != nil {
		t.Fatal(err)
	}
	job, err := readWorkspaceStop(root, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	result := paneLaunchResult{PaneID: "p", TabID: "tab", TerminalID: "term-1", Ready: true, AgentStatus: "idle"}
	err = writeWorkspaceState(root, func(tx *sql.Tx) error {
		if err := saveWorkspaceLaunchSession(tx, job, s, paneOpening, time.Now().Add(time.Second)); err != nil {
			return err
		}
		if err := editLiveSessionInTx(tx, job.set, s.ID, func(run *session) error {
			run.RunToken = workspaceLaunchRunToken(job.ID)
			run.HerdrSocket, run.HerdrSocketIdentity = server.socket, req.Launch.SocketIdentity
			run.HerdrPane, run.HerdrTab, run.ProcessGroup = "p", "tab", group
			return nil
		}); err != nil {
			return err
		}
		return saveWorkspaceReconfigurePane(tx, job.ID, paneLaunchResult{PaneID: "p", TabID: "tab", TerminalID: "term-1"})
	})
	if err != nil {
		t.Fatal(err)
	}
	job, err = readWorkspaceStop(root, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	server.tabs = map[string]string{"p": "tab"}
	server.program = codexProgramStatus{Status: "idle", Group: group}
	server.revision = 3
	server.agents = []herdrAgent{{Pane: "p", Client: "codex", Reference: &s.Conversation.Reference}}
	server.mu.Unlock()

	for _, revision := range []uint64{1, 2, 4} {
		got, err := commitWorkspacePaneReadiness(t.Context(), root, job, result, paneReadySnapshot{Revision: revision}, thread)
		if got || err != nil {
			t.Fatalf("stale observation %d => %t, %v", revision, got, err)
		}
	}
	server.mu.Lock()
	server.program.Status = "blocked"
	server.mu.Unlock()
	got, err := commitWorkspacePaneReadiness(t.Context(), root, job, result, paneReadySnapshot{Revision: 3}, thread)
	if got || err != nil {
		t.Fatalf("stale idle snapshot survived a blocker arriving before commit: %t, %v", got, err)
	}
	server.mu.Lock()
	server.program.Status = "idle"
	server.mu.Unlock()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if committed, err := commitWorkspacePaneReadiness(cancelled, root, job, result, paneReadySnapshot{Revision: 3}, thread); committed || err == nil {
		t.Fatalf("cancelled waiter published readiness: %t, %v", committed, err)
	}
	got, err = commitWorkspacePaneReadiness(t.Context(), root, job, result, paneReadySnapshot{Revision: 3}, thread)
	if !got || err != nil {
		t.Fatalf("current observation => %t, %v", got, err)
	}
	receipt, err := readWorkspaceStop(root, job.ID)
	if err != nil || receipt.Pane == nil || receipt.Pane.Evidence == nil || receipt.Phase != stopCompleted {
		t.Fatalf("receipt not durable: %+v, %v", receipt, err)
	}
	if e := receipt.Pane.Evidence; e.Revision != 3 || e.RunToken != workspaceLaunchRunToken(job.ID) ||
		e.SocketIdentity != req.Launch.SocketIdentity || e.ConversationID != thread || e.Profile != *s.Profile {
		t.Fatalf("wrong receipt scope: %+v", e)
	}
	socket := startWorkspaceRestoreTestAPI(t, root, harborService{})
	var replay workspaceStopReply
	if err := callWorkspaceEndpoint(t.Context(), socket, workspaceSessionLaunchEndpoint+"/wait", job.ID, nil, &replay); err != nil {
		t.Fatal(err)
	}
	if replay.Job.Pane == nil || !reflect.DeepEqual(replay.Job.Pane, receipt.Pane) {
		t.Fatalf("restart/reconnect changed committed receipt: %+v", replay)
	}
}

func TestWorkspaceLaunchLabelsWakeAndDiscardOldNameRevision(t *testing.T) {
	for _, edited := range []bool{false, true} {
		t.Run(fmt.Sprintf("manual_edit=%t", edited), func(t *testing.T) {
			_, root, project := backupRestoreFixture(t)
			s := session{ID: strings.Repeat("a", 32), Version: 3, Name: "saved name", CLI: "codex", WorkingDirectory: project, Profile: &profileBinding{Client: "codex"}}
			if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
				t.Fatal(err)
			}
			server := startFakeHerdrServer(t, root)
			server.setPane("pane", true)
			calls := make(chan string, 4)
			server.mu.Lock()
			server.tabs = map[string]string{"pane": "tab"}
			server.tabLabels = map[string]string{"tab": ""}
			server.rename = func(method string, params map[string]any) bool { calls <- method; return true }
			server.mu.Unlock()
			set, err := readSessionSet(root)
			if err != nil {
				t.Fatal(err)
			}
			job := workspaceStopJob{
				workspaceStopStatus: workspaceStopStatus{ID: strings.Repeat("b", 32), SessionID: s.ID, Phase: paneOpening},
				set:                 set, saved: &s, request: workspaceStopRequest{HerdrSocket: server.socket,
					Launch: &workspacePaneLaunch{SocketIdentity: socketIdentity(server.socket), Options: paneLaunchOptions{Placement: "tab"}}},
			}
			emptyTab := ""
			pane := paneLaunchResult{PaneID: "pane", TabID: "tab", TerminalID: "term-1",
				initialLabels: &paneManualLabels{TabCustomLabel: &emptyTab}}
			effects := &workspaceSessionEffects{wake: make(chan struct{}, 1)}
			if err := stageWorkspaceLaunchLabels(root, job, pane); err != nil {
				t.Fatal(err)
			}
			if edited {
				for _, name := range []string{"later name", s.Name} {
					if err := renameSession(s.ID, name); err != nil {
						t.Fatal(err)
					}
				}
				if effects.reconcile(t.Context(), root) || len(calls) != 0 {
					t.Fatal("an ABA manual edit did not retire the earlier label operation")
				}
				return
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { effects.watch(ctx, root); close(done) }()
			defer func() { cancel(); <-done }()
			effects.signal()
			for _, want := range []string{"pane.rename", "tab.rename"} {
				select {
				case got := <-calls:
					if got != want {
						t.Fatalf("label request %q, want %q", got, want)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("worker wake did not apply %s", want)
				}
			}
			if err := stageWorkspaceLaunchLabels(root, job, pane); err != nil {
				t.Fatal(err)
			}
			if effects.reconcile(t.Context(), root) || len(calls) != 0 {
				t.Fatal("replayed launch re-enqueued the applied labels")
			}
		})
	}
}

func TestWorkspacePaneLaunchReconcilesLostReceiptNotification(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	s := session{ID: strings.Repeat("a", 32), Version: 3, Name: "launch", CLI: "codex",
		WorkingDirectory: project, Profile: &profileBinding{Client: "codex"}}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	s, err := getSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	server := startFakeHerdrServer(t, root)
	opts, err := normalizePaneLaunchOptions(paneLaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	req := workspaceStopRequest{ID: strings.Repeat("b", 32), Kind: paneLaunchKind, Session: s, HerdrSocket: server.socket,
		Launch: &workspacePaneLaunch{Action: newConversation, SocketIdentity: socketIdentity(server.socket),
			Options: opts}}
	if _, err := enqueueWorkspaceStop(root, req); err != nil {
		t.Fatal(err)
	}
	job, err := readWorkspaceStop(root, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		return saveWorkspaceLaunchSession(tx, job, s, paneOpening, time.Now().Add(2*time.Second))
	}); err != nil {
		t.Fatal(err)
	}
	job, err = readWorkspaceStop(root, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var events workspaceJobEvents
	wake := events.subscribe()
	pane := paneLaunchResult{PaneID: "pane", TabID: "tab", TerminalID: "terminal"}
	deadline := time.Now().Add(20 * time.Second).Truncate(time.Second)
	ack := make(chan error, 1)
	go func() {
		time.Sleep(75 * time.Millisecond)
		ack <- writeWorkspaceState(root, func(tx *sql.Tx) error {
			if err := saveWorkspaceReconfigurePane(tx, job.ID, pane); err != nil {
				return err
			}
			return transitionWorkspaceStop(tx, job, paneOpening, deadline, "")
		})
	}()
	confirmed, err := waitForWorkspacePaneReceipt(t.Context(), root, job, &events)
	if ackErr := <-ack; ackErr != nil {
		t.Fatal(ackErr)
	}
	if err != nil || confirmed.pane == nil || confirmed.pane.PaneID != pane.PaneID || !confirmed.deadline.Equal(deadline) {
		t.Fatalf("missed durable runner receipt or deadline: %+v, %v", confirmed, err)
	}
	select {
	case <-wake:
		t.Fatal("test relied on a notification")
	default:
	}
}

func TestWorkspaceLaunchLabelRetryRespectsExternalEdits(t *testing.T) {
	for _, edit := range []string{"", "pane", "tab"} {
		t.Run("edit="+edit, func(t *testing.T) {
			_, root, project := backupRestoreFixture(t)
			s := session{ID: strings.Repeat("a", 32), Version: 3, Name: "saved name", CLI: "codex", WorkingDirectory: project, Profile: &profileBinding{Client: "codex"}}
			if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
				t.Fatal(err)
			}
			server := startFakeHerdrServer(t, root)
			server.setPane("pane", true)
			failTab := true
			var calls []string
			server.mu.Lock()
			server.tabs = map[string]string{"pane": "tab"}
			server.paneLabels = map[string]string{"pane": "Codex"}
			server.tabLabels = map[string]string{"tab": ""}
			server.rename = func(method string, params map[string]any) bool {
				calls = append(calls, method)
				if method == "pane.rename" {
					server.paneLabels["pane"] = params["label"].(string)
					return true
				}
				if failTab {
					return false
				}
				server.tabLabels["tab"] = params["label"].(string)
				return true
			}
			server.mu.Unlock()
			set, err := readSessionSet(root)
			if err != nil {
				t.Fatal(err)
			}
			job := workspaceStopJob{
				workspaceStopStatus: workspaceStopStatus{ID: strings.Repeat("b", 32), SessionID: s.ID},
				set:                 set, saved: &s, request: workspaceStopRequest{HerdrSocket: server.socket,
					Launch: &workspacePaneLaunch{SocketIdentity: socketIdentity(server.socket), Options: paneLaunchOptions{Placement: "tab"}}},
			}
			emptyTab := ""
			pane := paneLaunchResult{PaneID: "pane", TabID: "tab", TerminalID: "term-1",
				initialLabels: &paneManualLabels{Label: "Codex", TabCustomLabel: &emptyTab}}
			if err := stageWorkspaceLaunchLabels(root, job, pane); err != nil {
				t.Fatal(err)
			}
			effects := &workspaceSessionEffects{}
			if !effects.reconcile(t.Context(), root) {
				t.Fatal("failed initial tab projection should remain pending")
			}
			server.mu.Lock()
			failTab = false
			switch edit {
			case "pane":
				server.paneLabels["pane"] = "user"
			case "tab":
				server.tabLabels["tab"] = "user"
			}
			server.mu.Unlock()
			if effects.reconcile(t.Context(), root) {
				t.Fatal("label retry remained pending")
			}
			server.mu.Lock()
			defer server.mu.Unlock()
			want := []string{"pane.rename", "tab.rename"}
			if edit == "" {
				want = append(want, "tab.rename")
			}
			if !reflect.DeepEqual(calls, want) {
				t.Fatalf("label writes %v, want %v", calls, want)
			}
		})
	}
}
