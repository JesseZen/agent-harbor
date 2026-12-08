package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
)

const workspaceReconfigureLaunchEnv = "AGENT_HARBOR_BRIDGE_RECONFIGURE_OPERATION"

func reviewWorkspaceReconfigureActivity(job workspaceStopJob, view sessionView) error {
	switch view.Runtime.Activity {
	case "idle", "done":
		return nil
	case "working":
		if job.request.Reconfigure.AllowWorking && job.request.Observation.Activity == "working" {
			return nil
		}
	default:
		if view.CLI != claudeClient && view.Runtime.Activity != "blocked" {
			return nil
		}
	}
	return errors.New("Session activity requires review before stopping for reconfiguration")
}

func (h workspaceAppService) ReconfigureRunningSession(req sessionReconfigureRequest) (sessionReconfigureResult, error) {
	opts, err := normalizePaneLaunchOptions(req.PaneOpts)
	if err != nil {
		return sessionReconfigureResult{}, err
	}
	s := req.Expected.session
	if opts.Placement == "split" && opts.TargetPane == "" && os.Getenv("HERDR_SOCKET_PATH") == s.HerdrSocket {
		opts.TargetPane = os.Getenv("HERDR_PANE_ID")
	}
	if err := h.preflightRunningReconfigure(req); err != nil {
		return sessionReconfigureResult{}, err
	}
	id, err := opaqueProfileID()
	if err != nil {
		return sessionReconfigureResult{}, err
	}
	job, err := waitForWorkspaceSessionJob(workspaceStopRequest{
		ID: id, Session: s, Observation: &req.Expected.Runtime, Kind: reconfigureKind, HerdrSocket: s.HerdrSocket,
		Reconfigure: &workspaceReconfigure{
			Options:  sessionOptionsEdit{Codex: req.Codex, AGY: req.AGY, ClaudeModel: strings.TrimSpace(req.ClaudeModel)},
			PaneOpts: opts, AllowWorking: req.AllowWorking,
		},
	}, 120*time.Second+opts.WaitTimeout)
	if err != nil {
		return sessionReconfigureResult{}, err
	}
	if job.Result == nil {
		return sessionReconfigureResult{}, errors.New("workspace service returned no reconfiguration result")
	}
	return *job.Result, nil
}

func advanceWorkspaceReconfigure(ctx context.Context, root string, job workspaceStopJob, effects *workspaceSessionEffects) error {
	ctx = context.WithValue(ctx, workspaceSessionRuntimeKey{}, workspaceSessionRuntime{path: job.request.HerdrSocket})
	var err error
	switch job.Phase {
	case reconfigureApplying:
		err = applyWorkspaceReconfigureOptions(ctx, root, job, effects)
		if errors.Is(err, errSessionLockBusy) && time.Now().Before(job.deadline) {
			waitWorkspaceStop(ctx, 100*time.Millisecond)
			return ctx.Err()
		}
		if err != nil {
			err = fmt.Errorf("Session stopped. Saving the requested options: %w", err)
		}
	case reconfigurePreparing:
		err = prepareWorkspaceReconfigureLaunch(ctx, root, job)
		if errors.Is(err, errSessionOptionsSavedPending) && time.Now().Before(job.deadline) {
			waitWorkspaceStop(ctx, 200*time.Millisecond)
			return ctx.Err()
		}
		if err != nil {
			err = fmt.Errorf("Session stopped and options saved. Preparing the new run: %w", err)
		}
	case reconfigureOpening:
		return reconcileWorkspaceReconfigureLaunch(ctx, root, job)
	}
	if err != nil && ctx.Err() == nil {
		return failWorkspaceStop(root, job, err)
	}
	return ctx.Err()
}

func applyWorkspaceReconfigureOptions(ctx context.Context, root string, job workspaceStopJob, effects *workspaceSessionEffects) error {
	current, err := readWorkspaceStopSession(root, job)
	if err != nil {
		return err
	}
	if !stopExitRecorded(current) {
		return errStopRunChanged
	}
	if err := checkReconfigureRun(job.request.Session, current); err != nil {
		return err
	}
	op := workspaceSessionOperation{ID: job.ID, SessionID: job.SessionID, Action: "options",
		Expected: &current, HerdrSocket: job.request.HerdrSocket, Options: &job.request.Reconfigure.Options}
	digest, err := op.fingerprint()
	if err != nil {
		return err
	}
	err = effects.editOptionsAndRecord(ctx, root, op, digest, func(tx *sql.Tx, set string) error {
		if set != job.set {
			return errStopRunChanged
		}
		saved, err := queryLiveSession(tx, set, job.SessionID)
		if err != nil {
			return err
		}
		return saveWorkspaceReconfigureSession(tx, job, saved, reconfigurePreparing, time.Now().Add(30*time.Second))
	})
	if errors.Is(err, errSessionOptionsSavedPending) {
		// The Session and preparing phase committed before Profile projection.
		return nil
	}
	return err
}

func prepareWorkspaceReconfigureLaunch(ctx context.Context, root string, job workspaceStopJob) error {
	current, err := readWorkspaceStopSession(root, job)
	if err != nil {
		return err
	}
	if job.saved == nil || !stopExitRecorded(current) {
		return errStopRunChanged
	}
	if current.CodexProfileSync != nil {
		if current.CodexProfileSync.OperationID != job.ID {
			return errors.New("a newer Profile edit replaced these options")
		}
		if err := retryCodexProfileSync(ctx, root, job.SessionID, job.ID); err != nil {
			return codexProfileSyncError(fmt.Sprintf("%s %v", errSessionOptionsSavedPending, err))
		}
		return nil
	}
	expected := *job.saved
	expected.CodexProfileSync = nil
	// A reviewed recovery can add exit evidence before a service restart.
	expected.Ended = current.Ended
	if !sameSession(current, expected) {
		return errors.New("the saved Session changed. Review the current options and recovery target")
	}
	cli, err := resolveManagedHerdrCLIContext(ctx)
	if err != nil {
		return err
	}
	if cli.Socket != current.HerdrSocket || socketIdentity(cli.Socket) != current.HerdrSocketIdentity {
		return errors.New("the reviewed Herdr workspace changed")
	}
	if err := (harborService{}).closeStoppedPane(current, job.request.Observation, true); err != nil {
		return err
	}
	approved, selection, recovery, err := prepareManagedPaneResumeContext(ctx, job.SessionID, cli, &current, nil, "")
	if err != nil {
		return err
	}
	if err := checkReconfigureRun(job.request.Session, approved); err != nil {
		return err
	}
	opts := job.request.Reconfigure.PaneOpts
	deadline := time.Now().Add(paneLaunchConfirmationTimeout + 5*time.Second)
	if opts.Wait {
		deadline = deadline.Add(opts.WaitTimeout)
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		if set != job.set || ctx.Err() != nil {
			return errStopRunChanged
		}
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			s, err := queryLiveSession(tx, set, job.SessionID)
			if err != nil {
				return err
			}
			if !sameSession(s, approved) {
				return errStopRunChanged
			}
			return saveWorkspaceReconfigureSession(tx, job, approved, reconfigureOpening, deadline)
		})
	})
	if err != nil {
		return err
	}
	if !live {
		return errStopRunChanged
	}
	job.Phase, job.deadline, job.saved = reconfigureOpening, deadline, &approved
	launch, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	pane, err := openManagedSessionPaneFrom(launch, approved, cli, opts, launchKind("query"), "", selection, recovery, job.ID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		// An IPC error can follow the pane creation. Leave the reservation
		// pending for the runner's acknowledgement and retain the error.
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			return transitionWorkspaceStop(tx, job, reconfigureOpening, deadline, err.Error())
		})
	}
	return finishWorkspaceReconfigure(root, job, pane)
}

func saveWorkspaceReconfigureSession(tx *sql.Tx, job workspaceStopJob, s session, phase string, deadline time.Time) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE session_stop_jobs SET saved_session = ? WHERE id = ?", raw, job.ID); err != nil {
		return err
	}
	return transitionWorkspaceStop(tx, job, phase, deadline, "")
}

func reconcileWorkspaceReconfigureLaunch(ctx context.Context, root string, job workspaceStopJob) error {
	if job.pane == nil {
		if time.Now().Before(job.deadline) {
			waitWorkspaceStop(ctx, 150*time.Millisecond)
			return ctx.Err()
		}
		err := "Session stopped and options saved. The new run did not confirm startup. Review the Session before launching again."
		if job.Error != "" {
			err += " " + job.Error
		}
		return finishWorkspaceReconfigureTimeout(root, job, err)
	}
	pane := *job.pane
	if job.request.Reconfigure.PaneOpts.Wait {
		if socketIdentity(job.request.HerdrSocket) != job.saved.HerdrSocketIdentity {
			return failWorkspaceStop(root, job, errors.New("options saved and launch confirmed. The reviewed Herdr workspace changed before readiness was observed"))
		}
		wait, cancel := context.WithDeadline(ctx, job.deadline)
		defer cancel()
		ready, err := waitForOpenedPaneReady(wait, job.request.HerdrSocket, job.SessionID, pane.PaneID, job.request.Session.CLI, "")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return failWorkspaceStop(root, job, fmt.Errorf("options saved and pane %s opened. Waiting for readiness: %w", pane.PaneID, err))
		}
		pane.Ready, pane.AgentStatus, pane.InteractiveReady, pane.Warning = ready.Ready, ready.AgentStatus, ready.InteractiveReady, ready.Warning
	}
	if job.Error != "" {
		pane.Warning = strings.TrimSpace(pane.Warning + " " + job.Error)
	}
	return finishWorkspaceReconfigure(root, job, pane)
}

func finishWorkspaceReconfigureTimeout(root string, job workspaceStopJob, message string) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		fresh, err := queryWorkspaceStop(tx, job.ID)
		if err != nil || fresh.pane != nil {
			return err
		}
		return transitionWorkspaceStop(tx, job, stopFailed, time.Time{}, message)
	})
}

func finishWorkspaceReconfigure(root string, job workspaceStopJob, pane paneLaunchResult) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		fresh, err := queryWorkspaceStop(tx, job.ID)
		if err != nil {
			return err
		}
		if fresh.pane != nil && (fresh.pane.PaneID != pane.PaneID || fresh.pane.TabID != pane.TabID) {
			return errors.New("Herdr returned a different pane from the confirmed run")
		}
		if err := saveWorkspaceReconfigurePane(tx, job.ID, pane); err != nil {
			return err
		}
		return transitionWorkspaceStop(tx, job, stopCompleted, time.Time{}, "")
	})
}

func saveWorkspaceReconfigurePane(tx *sql.Tx, id string, pane paneLaunchResult) error {
	data, err := json.Marshal(pane)
	if err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE session_stop_jobs SET launched_pane = ? WHERE id = ?", data, id)
	return err
}

// Called under the Session-store lock, before the runner reserves the run.
func authorizeWorkspaceSessionLaunch(s session, operation string) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	set, err := readSessionSet(root)
	if os.IsNotExist(err) && operation == "" {
		return nil
	}
	if err != nil {
		return err
	}
	return readWorkspaceState(root, func(tx *sql.Tx) error {
		if operation == "" {
			var active string
			err := tx.QueryRow(`SELECT id FROM session_stop_jobs WHERE session_set = ? AND session_id = ?
				AND phase NOT IN ('completed', 'failed') AND json_extract(CAST(request AS TEXT), '$.kind') = 'reconfigure'`, set, s.ID).Scan(&active)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			return fmt.Errorf("this Session is being reconfigured. Check with ah workspace stop-status %s", active)
		}
		job, err := queryWorkspaceStop(tx, operation)
		if err != nil {
			return err
		}
		if !job.permitsReconfigureLaunch(set, s) {
			return errors.New("the reconfiguration reservation expired or belongs to another Session or terminal")
		}
		return nil
	})
}

func (job workspaceStopJob) permitsReconfigureLaunch(set string, expected session) bool {
	return job.Kind == reconfigureKind && job.Phase == reconfigureOpening && job.set == set &&
		job.saved != nil && sameSession(*job.saved, expected) && time.Now().Before(job.deadline) &&
		os.Getenv("HERDR_PLUGIN_ID") == "agent-harbor.bridge" &&
		os.Getenv("HERDR_SOCKET_PATH") == expected.HerdrSocket && socketIdentity(expected.HerdrSocket) == expected.HerdrSocketIdentity &&
		os.Getenv("HERDR_PANE_ID") != "" && os.Getenv("HERDR_TAB_ID") != ""
}

func commitWorkspaceReconfigureLaunch(expected session, operation string, start func(*session) error) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			job, err := queryWorkspaceStop(tx, operation)
			if err != nil {
				return err
			}
			if !job.permitsReconfigureLaunch(set, expected) || job.pane != nil {
				return errStopRunChanged
			}
			var pane paneLaunchResult
			if err := editLiveSessionInTx(tx, set, expected.ID, func(current *session) error {
				if current.RunToken != operation || current.ProcessGroup != 0 {
					return errStopRunChanged
				}
				if err := start(current); err != nil {
					return err
				}
				if current.ProcessGroup <= 1 || current.HerdrPane == "" || current.HerdrTab == "" ||
					current.HerdrSocket != expected.HerdrSocket || current.HerdrSocketIdentity != expected.HerdrSocketIdentity {
					return errStopRunChanged
				}
				pane = paneLaunchResult{PaneID: current.HerdrPane, TabID: current.HerdrTab}
				return nil
			}); err != nil {
				return err
			}
			return saveWorkspaceReconfigurePane(tx, job.ID, pane)
		})
	})
	if err == nil && !live {
		return errStopRunChanged
	}
	return err
}
