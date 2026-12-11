package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceAttachedLaunchFromCLI(t *testing.T) {
	b := newTestBridge(t)
	root := environmentValue(b.env, "AGENT_HARBOR_BRIDGE_HOME")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	b.env = append(b.env, "BRIDGE_TEST_WORKSPACE_API=1")
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	startWorkspaceRestoreTestAPI(t, root, harborService{})
	if out, err := b.command("new", "--dir", b.project, "--recovery-setup", "skip", "--yes"); err != nil {
		t.Fatalf("attached new: %s / %v", out, err)
	}
	if captured, err := os.ReadFile(filepath.Join(b.root, "capture")); err != nil || !strings.HasPrefix(string(captured), b.project+"\n") {
		t.Fatalf("client did not execute in the caller's project: %q / %v", captured, err)
	}
	rows := b.sessions()
	out, err := b.command("workspace", "launch-status")
	var job workspaceStopStatus
	if err != nil || json.Unmarshal([]byte(out), &job) != nil || job.Attached == nil || job.Phase != stopCompleted ||
		len(rows) != 1 || job.SessionID != rows[0].ID || rows[0].RunToken != workspaceLaunchRunToken(job.ID) || rows[0].LastExitCode == nil {
		t.Fatalf("CLI did not retain the original attached startup and exit: %s / %v", out, err)
	}
}

func TestWorkspaceAttachedLaunchCommitsRunAndReplaysReceipt(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	s := session{ID: strings.Repeat("a", 32), Version: 2, Name: "attached fixture", CLI: "codex",
		Mode: "local", WorkingDirectory: project, Profile: &profileBinding{Client: "codex"}}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	s, err := getSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, stop := startWorkspaceTestAPIWithStop(t, root, harborService{})
	op := strings.Repeat("a", 32)
	if err := reserveWorkspaceAttachedLaunch(s, newConversation, op); err != nil {
		t.Fatal(err)
	}
	if err := reserveWorkspaceAttachedLaunch(s, newConversation, strings.Repeat("b", 32)); err == nil {
		t.Fatal("a second attached terminal reserved the same Session")
	}
	plan := runPlan{Profile: s.Profile, SessionID: s.ID, Operation: op, Token: workspaceLaunchRunToken(op)}
	start := func(s *session) error {
		s.ProcessGroup, s.RunnerPID = os.Getpid()+1, os.Getpid()
		return nil
	}
	sqlite := func(query string) {
		t.Helper()
		if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
			_, err := tx.Exec(query)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	sqlite(`CREATE TRIGGER reject_attached_receipt BEFORE UPDATE ON session_stop_jobs WHEN NEW.phase = 'completed'
		BEGIN SELECT RAISE(ABORT, 'fixture receipt failure'); END`)
	if err := commitWorkspaceAttachedLaunch(s, newConversation, plan, start); err == nil || !strings.Contains(err.Error(), "fixture receipt failure") {
		t.Fatalf("receipt transaction did not expose its failure: %v", err)
	}
	if got, err := getSession(s.ID); err != nil || !sameSession(s, got) {
		t.Fatalf("uncommitted receipt changed the Session: %+v / %v", got, err)
	}
	sqlite("DROP TRIGGER reject_attached_receipt")
	if err := commitWorkspaceAttachedLaunch(s, newConversation, plan, start); err != nil {
		t.Fatal(err)
	}
	if got, err := getSession(s.ID); err != nil || !got.Started || got.RunToken != plan.Token || got.RunnerPID != os.Getpid() {
		t.Fatalf("run receipt did not publish the Session run: %+v / %v", got, err)
	}
	if err := commitWorkspaceAttachedLaunch(s, newConversation, plan, start); !errors.Is(err, errLaunchSessionChanged) {
		t.Fatalf("completed operation authorized another launch: %v", err)
	}
	stop()
	startWorkspaceRestoreTestAPI(t, root, harborService{})
	job, err := requestWorkspaceSessionJob(t.Context(), workspaceSessionLaunchEndpoint, op, nil)
	if err != nil || job.Phase != stopCompleted || job.Attached == nil ||
		job.Attached.RunnerPID != os.Getpid() || job.Attached.ProcessGroup != os.Getpid()+1 || job.Pane != nil {
		t.Fatalf("wrong attached launch receipt after service restart: %+v / %v", job, err)
	}
}

func TestWorkspaceAttachedLaunchTimeoutLeavesOriginalSession(t *testing.T) {
	_, root, project := backupRestoreFixture(t)
	s := session{ID: strings.Repeat("a", 32), Version: 2, CLI: "codex", WorkingDirectory: project,
		Profile: &profileBinding{Client: "codex"}}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	s, err := getSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := workspaceStopRequest{ID: strings.Repeat("b", 32), Session: s, Kind: paneLaunchKind,
		Attached: &workspaceAttachedLaunch{Action: newConversation, RunnerPID: os.Getpid()}}
	if _, err := enqueueWorkspaceStop(root, req); err != nil {
		t.Fatal(err)
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE session_stop_jobs SET deadline_ms = ? WHERE id = ?", time.Now().Add(-time.Second).UnixMilli(), req.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := processWorkspaceStop(t.Context(), root, req.ID, nil); err != nil {
		t.Fatal(err)
	}
	if job, err := readWorkspaceStop(root, req.ID); err != nil || job.Phase != stopFailed || job.Attached != nil {
		t.Fatalf("expired launch returned a startup receipt: %+v / %v", job, err)
	}
	if got, err := getSession(s.ID); err != nil || !sameSession(s, got) {
		t.Fatalf("expired launch changed the Session: %+v / %v", got, err)
	}
}

func TestWorkspaceAttachedLaunchGateRequiresCommit(t *testing.T) {
	for _, allow := range []bool{false, true} {
		var output bytes.Buffer
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "printf ready")
		cmd.Env = append(os.Environ(), "AGENT_HARBOR_SESSION_ID="+strings.Repeat("b", 32))
		cmd.Stdout = &output
		restore, gate, err := startAttachedSessionClient(cmd)
		if err != nil {
			t.Fatal(err)
		}
		if allow {
			_, err = gate.Write([]byte{1})
		}
		gate.Close()
		waitErr := cmd.Wait()
		restore()
		if err != nil || (waitErr == nil) != allow || (output.String() == "ready") != allow {
			t.Fatalf("gate allow %v: output %q, error %v / %v", allow, &output, err, waitErr)
		}
	}
}
