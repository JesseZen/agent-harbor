package main

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceReconfigureCommitsOptionsAndPhaseTogether(t *testing.T) {
	root, job, original := workspaceReconfigureStoppedFixture(t)
	effects := &workspaceSessionEffects{wake: make(chan struct{}, 1)}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TRIGGER fail_reconfigure_phase BEFORE UPDATE OF phase ON session_stop_jobs
			WHEN NEW.phase = 'preparing_resume' BEGIN SELECT RAISE(ABORT, 'injected reconfigure phase failure'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := applyWorkspaceReconfigureOptions(t.Context(), root, job, effects); err == nil ||
		!strings.Contains(err.Error(), "injected reconfigure phase failure") {
		t.Fatalf("unexpected options result: %v", err)
	}
	unchanged, err := getSession(original.ID)
	if err != nil || !sameSession(original, unchanged) {
		t.Fatalf("options escaped the failed phase transaction: %+v / %v", unchanged, err)
	}
	if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
		_, err := tx.Exec("DROP TRIGGER fail_reconfigure_phase")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := applyWorkspaceReconfigureOptions(t.Context(), root, job, effects); err != nil {
		t.Fatal(err)
	}
	persisted, err := readWorkspaceStop(root, job.ID)
	if err != nil || persisted.Phase != reconfigurePreparing || persisted.saved == nil ||
		persisted.saved.MagpieModel != claudeStage3OtherModel {
		t.Fatalf("options and next phase were not committed: %+v / %v", persisted, err)
	}
}

func TestWorkspaceReconfigureAfterOpeningInterruption(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		name := "unconfirmed"
		if confirmed {
			name = "acknowledged"
		}
		t.Run(name, func(t *testing.T) {
			root, job, original := workspaceReconfigureStoppedFixture(t)
			deadline := time.Now().Add(time.Minute)
			if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
				return saveWorkspaceLaunchSession(tx, job, original, paneOpening, deadline)
			}); err != nil {
				t.Fatal(err)
			}
			job, err := readWorkspaceStop(root, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := authorizeWorkspaceSessionLaunch(original, "", resumeConversation); err == nil {
				t.Fatal("ordinary launch bypassed the active reconfiguration")
			}
			t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
			t.Setenv("HERDR_PANE_ID", "w1:p2")
			t.Setenv("HERDR_TAB_ID", "w1:t2")
			if err := authorizeWorkspaceSessionLaunch(original, job.ID, resumeConversation); err != nil {
				t.Fatal(err)
			}
			if confirmed {
				reserved := original
				reserved.RunToken = workspaceLaunchRunToken(job.ID)
				if err := changeSessionRecord(reserved.ID, func(session) (*session, error) { return &reserved, nil }); err != nil {
					t.Fatal(err)
				}
				start := func(current *session) error {
					current.ProcessGroup = 3
					current.HerdrPane, current.HerdrTab = "w1:p2", "w1:t2"
					return nil
				}
				if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
					_, err := tx.Exec(`CREATE TRIGGER fail_reconfigure_pane BEFORE UPDATE OF launched_pane ON session_stop_jobs
						BEGIN SELECT RAISE(ABORT, 'injected launch receipt failure'); END`)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if err := commitWorkspacePaneLaunch(original, job.ID, resumeConversation, start); err == nil ||
					!strings.Contains(err.Error(), "injected launch receipt failure") {
					t.Fatalf("launch receipt failure was lost: %v", err)
				}
				if current, err := getSession(original.ID); err != nil || !sameSession(current, reserved) {
					t.Fatalf("new run escaped the failed receipt transaction: %+v / %v", current, err)
				}
				if err := writeWorkspaceState(root, func(tx *sql.Tx) error {
					_, err := tx.Exec("DROP TRIGGER fail_reconfigure_pane")
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if err := commitWorkspacePaneLaunch(original, job.ID, resumeConversation, start); err != nil {
					t.Fatal(err)
				}
				// A stale observer cannot discard the runner's durable acknowledgement.
				if err := finishWorkspacePaneLaunchTimeout(root, job, "unknown"); err != nil {
					t.Fatal(err)
				}
			} else if err := setWorkspaceStopPhase(root, job, paneOpening, time.Now().Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			startWorkspaceRestoreTestAPI(t, root, harborService{})
			status := waitForWorkspaceStopTest(t, job.ID)
			if confirmed {
				if status.Phase != stopCompleted || status.Result == nil || status.Result.Pane.PaneID != "w1:p2" {
					t.Fatalf("service restart lost the confirmed launch: %+v", status)
				}
			} else {
				if status.Phase != stopFailed || !strings.Contains(status.Error, "did not confirm startup") {
					t.Fatalf("service restart did not report the uncertain launch: %+v", status)
				}
				if err := authorizeWorkspaceSessionLaunch(original, job.ID, resumeConversation); err == nil {
					t.Fatal("an interrupted pane request could still start a client")
				}
			}
		})
	}
}

func workspaceReconfigureStoppedFixture(t *testing.T) (string, workspaceStopJob, session) {
	t.Helper()
	f := newClaudeStageFixture(t)
	_, instance := newClaudeStage3Gateway(t, "")
	stopped := f.stage3ReadySession(t, instance)
	server := startFakeHerdrServer(t, f.state)
	server.setPane("w1:p2", true)
	server.mu.Lock()
	server.tabs = map[string]string{"w1:p2": "w1:t2"}
	server.mu.Unlock()
	t.Setenv("HERDR_SOCKET_PATH", server.socket)
	stopped.HerdrSocket, stopped.HerdrSocketIdentity = server.socket, socketIdentity(server.socket)
	stopped.HerdrPane, stopped.HerdrTab = "w1:p1", "w1:t1"
	reviewed := stopped
	reviewed.ProcessGroup, reviewed.LastExitAt = 3, nil
	if err := changeSessionRecord(stopped.ID, func(session) (*session, error) { return &reviewed, nil }); err != nil {
		t.Fatal(err)
	}
	opts, err := normalizePaneLaunchOptions(paneLaunchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	req := workspaceStopRequest{
		ID: strings.Repeat("b", 32), Kind: reconfigureKind, Session: reviewed, HerdrSocket: server.socket,
		Observation: &runtimeObservation{Terminal: "previous-terminal", Instance: stopped.HerdrSocketIdentity},
		Reconfigure: &workspaceReconfigure{Options: sessionOptionsEdit{ClaudeModel: claudeStage3OtherModel}, PaneOpts: opts},
	}
	if _, err := enqueueWorkspaceStop(f.state, req); err != nil {
		t.Fatal(err)
	}
	job, err := readWorkspaceStop(f.state, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := changeSessionRecord(stopped.ID, func(session) (*session, error) { return &stopped, nil }); err != nil {
		t.Fatal(err)
	}
	if err := setWorkspaceStopPhase(f.state, job, reconfigureApplying, time.Now().Add(25*time.Second)); err != nil {
		t.Fatal(err)
	}
	job, err = readWorkspaceStop(f.state, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return f.state, job, stopped
}
