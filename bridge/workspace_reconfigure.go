package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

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
	if wantsStrictClaude(s, "") {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req.ReviewedClaudeBinding, err = reviewManagedStrictChange(ctx, s, req.ClaudeModel, req.ReviewedClaudeBinding)
		if err != nil {
			return sessionReconfigureResult{}, err
		}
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
			Options:  sessionOptionsEdit{Codex: req.Codex, AGY: req.AGY, ClaudeModel: strings.TrimSpace(req.ClaudeModel), ReviewedClaudeBinding: req.ReviewedClaudeBinding},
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
		err = prepareWorkspaceReconfigureLaunch(ctx, root, job, effects)
		if errors.Is(err, errSessionOptionsSavedPending) && time.Now().Before(job.deadline) {
			waitWorkspaceStop(ctx, 200*time.Millisecond)
			return ctx.Err()
		}
		if err != nil {
			err = fmt.Errorf("Session stopped and options saved. Preparing the new run: %w", err)
		}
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
	if err := checkReconfigureEditBase(job.request.Session, current); err != nil {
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
		return saveWorkspaceLaunchSession(tx, job, saved, reconfigurePreparing, time.Now().Add(30*time.Second))
	})
	if errors.Is(err, errSessionOptionsSavedPending) {
		// The Session and preparing phase committed before Profile projection.
		return nil
	}
	return err
}

func prepareWorkspaceReconfigureLaunch(ctx context.Context, root string, job workspaceStopJob, effects *workspaceSessionEffects) error {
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
	return dispatchWorkspacePaneLaunch(ctx, root, job, approved, cli, workspacePaneLaunch{
		Action: launchKind("query"), Options: job.request.Reconfigure.PaneOpts,
		Selection: selection, Recovery: recovery,
	}, effects)
}
