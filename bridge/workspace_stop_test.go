package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWorkspaceStopClientProcess(t *testing.T) {
	dir := os.Getenv("AH_TEST_STOP_CLIENT")
	if dir == "" {
		return
	}
	term := make(chan os.Signal, 2)
	signal.Notify(term, syscall.SIGTERM)
	defer signal.Stop(term)
	if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	<-term
	f, err := os.OpenFile(filepath.Join(dir, "signals"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("TERM\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceStopCommitsAndReportsFinalRun(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	s, _, exited := workspaceStopFixture(t, project)
	done := recordWorkspaceTestExit(t, s, exited, nil)
	startWorkspaceRestoreTestAPI(t, root, harborService{})
	if err := (workspaceAppService{}).Stop(sessionApproval{Session: s, Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	<-done
	var out bytes.Buffer
	if err := workspaceCommand([]string{"stop-status"}, &out); err != nil {
		t.Fatal(err)
	}
	var status workspaceStopStatus
	if err := json.Unmarshal(out.Bytes(), &status); err != nil || status.SessionID != s.ID || status.Phase != stopCompleted {
		t.Fatalf("stop-status did not return the original operation: %+v / %v", status, err)
	}
	if got, err := getSession(s.ID); err != nil || !stopExitRecorded(got) ||
		got.RunToken != s.RunToken || got.Conversation == nil || got.Conversation.Reference != s.Conversation.Reference {
		t.Fatalf("stop failed to retain the original resumable Session: %+v / %v", got, err)
	}
}

func TestWorkspaceStopRestartDoesNotRepeatInterruptedDispatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		exit bool
	}{
		{name: "an unconfirmed dispatch leaves the active process alone"},
		{name: "an observed exit completes the original request", exit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, root, project := backupRestoreFixture(t)
			s, child, exited := workspaceStopFixture(t, project)
			req := workspaceStopRequest{ID: strings.Repeat("3", 32), Session: s, Kind: stopKeepPaneKind}
			if _, err := enqueueWorkspaceStop(root, req); err != nil {
				t.Fatal(err)
			}
			job, err := readWorkspaceStop(root, req.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
				if err := editLiveSessionInTx(tx, job.set, s.ID, func(s *session) error {
					s.StopRequested = true
					return nil
				}); err != nil {
					return err
				}
				return transitionWorkspaceStop(tx, job, stopDispatching, time.Now().Add(400*time.Millisecond), "")
			}); err != nil {
				t.Fatal(err)
			}
			if tc.exit {
				done := recordWorkspaceTestExit(t, s, exited, nil)
				if err := child.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("fixture did not record the simulated exit")
				}
			}
			startWorkspaceRestoreTestAPI(t, root, harborService{})
			status := waitForWorkspaceStopTest(t, req.ID)
			if tc.exit && status.Phase != stopCompleted ||
				!tc.exit && (status.Phase != stopFailed || !strings.Contains(status.Error, "outcome is unknown")) {
				t.Fatalf("restart did not preserve dispatch uncertainty: %+v", status)
			}
			if !tc.exit {
				if !processGroupActive(s.ProcessGroup) {
					t.Fatal("replay sent an unconfirmed signal to the fixture process")
				}
				if got, err := getSession(s.ID); err != nil || got.StopRequested {
					t.Fatalf("failed stop retained a dispatch flag: %+v / %v", got, err)
				}
			}
			replayed, err := requestWorkspaceStop(t.Context(), req.ID, &req)
			if err != nil || replayed.Phase != status.Phase {
				t.Fatalf("repeated request did not return its receipt: %+v / %v", replayed, err)
			}
		})
	}
}

func TestWorkspaceStopAndRemoveRequiresOriginalRunAndRetainsReceipt(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	s, _, exited := workspaceStopFixture(t, project)
	herdr := startFakeHerdrServer(t, root)
	t.Setenv("HERDR_SOCKET_PATH", herdr.socket)
	s.HerdrSocket, s.HerdrSocketIdentity = herdr.socket, socketIdentity(herdr.socket)
	s.HerdrPane, s.HerdrTab = "w1:p1", "w1:t1"
	s.Conversation.Pane = s.HerdrPane
	s.Conversation.SocketIdentity = s.HerdrSocketIdentity
	agent := herdrAgent{Pane: s.HerdrPane, Tab: s.HerdrTab, Terminal: "terminal-1", Workspace: "w1",
		Client: s.CLI, Activity: "idle", Reference: &s.Conversation.Reference}
	herdr.setAgents([]herdrAgent{agent})
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	view, err := (harborService{}).Get(s.ID)
	if err != nil || !view.Runtime.Associated {
		t.Fatalf("terminal was not verified: %+v / %v", view.Runtime, err)
	}
	superseded := workspaceStopRequest{ID: strings.Repeat("4", 32), Kind: stopRemoveKind, Session: s,
		Observation: &view.Runtime, HerdrSocket: herdr.socket}
	if _, err := enqueueWorkspaceStop(root, superseded); err != nil {
		t.Fatal(err)
	}
	if _, err := enqueueWorkspaceStop(root, workspaceStopRequest{ID: strings.Repeat("5", 32), Kind: stopKeepPaneKind, Session: s}); err == nil {
		t.Fatal("a second stop could be queued for the same Session")
	}
	s.RunToken, s.Conversation.RunToken = "new-run", "new-run"
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	socket, stop := startWorkspaceTestAPIWithStop(t, root, harborService{})
	if replaced := waitForWorkspaceStopTest(t, superseded.ID); replaced.Phase != stopFailed || !processGroupActive(s.ProcessGroup) {
		t.Fatalf("the stale request affected its replacement: %+v", replaced)
	}
	// Restore the fixture's original run evidence before requesting its stop.
	s.RunToken, s.Conversation.RunToken = "stop-fixture", "stop-fixture"
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	view, err = (harborService{}).Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := workspaceStopRequest{ID: strings.Repeat("6", 32), Kind: stopRemoveKind, Session: s,
		Observation: &view.Runtime, HerdrSocket: herdr.socket}
	done := recordWorkspaceTestExit(t, s, exited, func() {
		herdr.setPane(s.HerdrPane, false)
		herdr.setAgents(nil)
	})
	// The caller can leave immediately after acceptance.
	var reply workspaceStopReply
	if err := callWorkspaceEndpoint(t.Context(), socket, workspaceSessionStopEndpoint, req.ID, req, &reply); err != nil || reply.Error != "" {
		t.Fatalf("could not submit the stop: %+v / %v", reply, err)
	}
	if status := waitForWorkspaceStopTest(t, req.ID); status.Phase != stopCompleted {
		t.Fatalf("stop and remove did not complete: %+v", status)
	}
	<-done
	if _, err := getSession(s.ID); !errors.Is(err, errSessionNotFound) {
		t.Fatalf("stop and remove did not delete the stopped Session: %v", err)
	}
	stop()
	startWorkspaceRestoreTestAPI(t, root, harborService{})
	replayed, err := requestWorkspaceStop(t.Context(), req.ID, &req)
	if err != nil || replayed.Phase != stopCompleted {
		t.Fatalf("removal did not retain its durable receipt: %+v / %v", replayed, err)
	}
}

func TestReconfigureRejectsConversationChangesDuringStop(t *testing.T) {
	for _, client := range []string{"codex", agyClient, claudeClient} {
		t.Run(client, func(t *testing.T) {
			before := session{Version: 3, CLI: client, RunToken: "reviewed", Mode: "local"}
			before.Conversation = &conversationEvidence{
				Reference:  herdrIdentity{Agent: client, Source: "herdr:" + client, Kind: "id", Value: "01912345-6789-7abc-8def-0123456789ab"},
				Provenance: "herdr-pane-observation", Status: "observed", ObservedAt: time.Now().UTC(),
				Pane: "w1:p1", SocketIdentity: "fixture", RunToken: before.RunToken,
			}
			after := before
			if err := checkReconfigureRun(before, after); err != nil {
				t.Fatalf("an unchanged conversation should be accepted: %v", err)
			}
			updated := *after.Conversation
			updated.Reference.Value = "01912345-aaaa-7abc-8def-0123456789ab"
			after.Conversation = &updated
			if err := checkReconfigureRun(before, after); err == nil || !strings.Contains(err.Error(), "Conversation changed") {
				t.Fatalf("a different conversation was allowed: %v", err)
			}
			after = before
			after.Mode, after.InstanceID = "magpie", "new-instance"
			if err := checkReconfigureRun(before, after); err == nil || !strings.Contains(err.Error(), "connection changed") {
				t.Fatalf("a different connection was allowed: %v", err)
			}
		})
	}
}

func workspaceStopFixture(t *testing.T, project string) (session, *exec.Cmd, <-chan struct{}) {
	t.Helper()
	dir := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^TestWorkspaceStopClientProcess$")
	cmd.Env = []string{"AH_TEST_STOP_CLIENT=" + dir, "AH_SESSION_RUN_TOKEN=stop-fixture"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		select {
		case <-exited:
		default:
			_ = cmd.Process.Kill()
			<-exited
		}
	})
	waitForProcessFacts(t, cmd.Process.Pid, map[string]string{"AH_SESSION_RUN_TOKEN": "stop-fixture"})
	for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture did not install its signal handler")
		}
	}
	now := time.Now().UTC()
	s := session{ID: strings.Repeat("a", 32), Version: 3, Name: "Fixture", WorkingDirectory: project,
		CLI: "codex", Mode: "local", Started: true, LastStartedAt: &now, ProcessGroup: cmd.Process.Pid, RunToken: "stop-fixture",
		Conversation: &conversationEvidence{Reference: herdrIdentity{Agent: "codex", Kind: "id", Value: "fixture"},
			Status: "observed", RunToken: "stop-fixture"}}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	return s, cmd, exited
}

func recordWorkspaceTestExit(t *testing.T, s session, exited <-chan struct{}, onExit func()) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-exited:
		case <-t.Context().Done():
			return
		}
		if onExit != nil {
			onExit()
		}
		if err := withSessions(func(all []session) ([]session, error) {
			for i := range all {
				if all[i].ID == s.ID && all[i].RunToken == s.RunToken {
					now := time.Now().UTC()
					all[i].LastExitAt, all[i].ProcessGroup, all[i].StopRequested = &now, 0, false
					return all, nil
				}
			}
			return nil, errors.New("fixture run changed without a stop")
		}); err != nil {
			t.Errorf("fixture runner could not record exit: %v", err)
		}
	}()
	t.Cleanup(func() { <-done })
	return done
}

func waitForWorkspaceStopTest(t *testing.T, id string) workspaceStopStatus {
	t.Helper()
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(15 * time.Millisecond) {
		status, err := requestWorkspaceStop(t.Context(), id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if status.Phase == stopCompleted || status.Phase == stopFailed {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("stop operation still in %s", status.Phase)
		}
	}
}
