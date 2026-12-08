package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

const attachedLaunchTimeout = 15 * time.Second
const attachedClientCommand = "_run-attached-client"

type workspaceAttachedLaunch struct {
	Action    launchKind `json:"action"`
	RunnerPID int        `json:"runner_pid"`
}

type workspaceAttachedRun struct {
	RunnerPID    int `json:"runner_pid"`
	ProcessGroup int `json:"process_group"`
}

func (req workspaceStopRequest) validateLaunch() error {
	if req.Reconfigure != nil || (req.Launch == nil) == (req.Attached == nil) {
		return errors.New("launch requires exactly one reviewed terminal")
	}
	if req.Attached == nil {
		if req.HerdrSocket == "" {
			return errors.New("pane launch requires the managed Herdr workspace")
		}
		return req.Launch.validate(req.Session)
	}
	s := req.Session
	if req.Attached.RunnerPID <= 1 || s.Profile == nil || req.HerdrSocket != "" {
		return errors.New("attached launch requires a caller and a stopped Session with a Profile")
	}
	switch req.Attached.Action {
	case newConversation:
		if s.Started || s.CodexSessionID != "" || s.Conversation != nil || len(s.Reassociations) > 0 {
			return errors.New("existing conversation intent. Review the saved Conversation and resume it")
		}
	case resumeConversation:
		return queryReferenceCheck(s)
	default:
		return errors.New("unknown attached launch action")
	}
	return nil
}

func reserveWorkspaceAttachedLaunch(s session, kind launchKind, operation string) error {
	req := workspaceStopRequest{ID: operation, Session: s, Kind: paneLaunchKind,
		Attached: &workspaceAttachedLaunch{Action: kind, RunnerPID: os.Getpid()}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	job, err := requestWorkspaceSessionJob(ctx, workspaceSessionLaunchEndpoint, operation, &req)
	if errors.Is(err, errWorkspaceDelivery) && ctx.Err() == nil {
		job, err = requestWorkspaceSessionJob(ctx, workspaceSessionLaunchEndpoint, operation, &req)
	}
	if err != nil {
		return fmt.Errorf("reserve attached launch %s: %w", operation, err)
	}
	if job.Phase != stopQueued {
		return fmt.Errorf("attached launch %s is already %s", operation, job.Phase)
	}
	return nil
}

func reconcileWorkspaceAttachedLaunch(ctx context.Context, root string, job workspaceStopJob) error {
	if time.Now().Before(job.deadline) {
		waitWorkspaceStop(ctx, 150*time.Millisecond)
		return ctx.Err()
	}
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		return transitionWorkspaceStop(tx, job, stopFailed, time.Time{}, "The attached terminal did not confirm startup. Review the Session and try again.")
	})
}

func finishFailedWorkspaceAttachedLaunch(operation string, cause error) error {
	root, err := bridgeHome()
	if err != nil {
		return errors.Join(cause, err)
	}
	err = writeWorkspaceState(root, func(tx *sql.Tx) error {
		job, err := queryWorkspaceStop(tx, operation)
		if err != nil || job.Phase != stopQueued {
			return err
		}
		return transitionWorkspaceStop(tx, job, stopFailed, time.Time{}, cause.Error())
	})
	return errors.Join(fmt.Errorf("attached launch %s: %w", operation, cause), err)
}

func commitWorkspaceAttachedLaunch(expected session, kind launchKind, plan runPlan, start func(*session) error) error {
	if !sameProfileBinding(expected.Profile, plan.Profile) {
		return ErrProfileIdentity
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			job, err := queryWorkspaceStop(tx, plan.Operation)
			if err != nil {
				return err
			}
			att := job.request.Attached
			if job.Phase != stopQueued || job.Kind != paneLaunchKind || job.set != set || att == nil ||
				att.RunnerPID != os.Getpid() || att.Action != kind || plan.SessionID != job.SessionID || plan.Token != workspaceLaunchRunToken(job.ID) ||
				!time.Now().Before(job.deadline) || !sameSession(job.request.Session, expected) {
				return errLaunchSessionChanged
			}
			var claimants []session
			if kind == resumeConversation {
				var legacy []herdrIdentity
				if expected.CodexSessionID != "" {
					legacy = []herdrIdentity{{Value: expected.CodexSessionID}}
				}
				claimants, err = liveConversationClaimants(tx, set, expected, &expected.Conversation.Reference, legacy)
				if err != nil {
					return err
				}
			}
			var started session
			if err := editLiveSessionInTx(tx, set, expected.ID, func(current *session) error {
				if err := applySessionRun(current, expected, kind, plan, claimants); err != nil {
					return err
				}
				if err := start(current); err != nil {
					return err
				}
				if current.RunnerPID != att.RunnerPID || current.ProcessGroup <= 1 {
					return errLaunchSessionChanged
				}
				started = *current
				return nil
			}); err != nil {
				return err
			}
			return saveWorkspaceLaunchSession(tx, job, started, stopCompleted, time.Time{})
		})
	})
	if err == nil && !live {
		return errLaunchSessionChanged
	}
	return err
}

// The child keeps the caller's terminal and process group. If the caller
// exits before publishing its run, closing the pipe prevents client exec.
func startAttachedSessionClient(cmd *exec.Cmd) (restore func(), gate *os.File, err error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer reader.Close()
	cmd.Args = append([]string{executable, attachedClientCommand, cmd.Path}, cmd.Args...)
	cmd.Path, cmd.ExtraFiles = executable, []*os.File{reader}
	restore, err = startSessionClient(cmd)
	if err != nil {
		writer.Close()
		return nil, nil, err
	}
	return restore, writer, nil
}

func runAttachedClient(args []string) error {
	if len(args) < 2 || !filepath.IsAbs(args[0]) || !validID(os.Getenv("AGENT_HARBOR_SESSION_ID")) {
		return errors.New("attached client requires a prepared workspace run")
	}
	gate := os.NewFile(3, "attached-run-gate")
	var permit [1]byte
	_, err := io.ReadFull(gate, permit[:])
	gate.Close()
	if err != nil || permit[0] != 1 {
		return errors.New("attached terminal closed before its run was committed")
	}
	return syscall.Exec(args[0], args[1:], os.Environ())
}
