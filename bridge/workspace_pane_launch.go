package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
)

const workspacePaneLaunchEnv = "AGENT_HARBOR_BRIDGE_LAUNCH_OPERATION"

var errLaunchSessionChanged = errors.New("the workspace or Session run changed while launching")

type workspacePaneLaunch struct {
	Action         launchKind        `json:"action"`
	Options        paneLaunchOptions `json:"options"`
	SocketIdentity string            `json:"socket_identity"`
	Override       string            `json:"override,omitempty"`
	Selection      *codexSelection   `json:"selection,omitempty"`
	Recovery       *recoveryApproval `json:"recovery,omitempty"`
	ClaudeKeyID    string            `json:"claude_key_id,omitempty"`
}

func (p workspacePaneLaunch) validate(s session) error {
	if opts, err := normalizePaneLaunchOptions(p.Options); err != nil || opts != p.Options || p.SocketIdentity == "" || s.Profile == nil || s.ProcessGroup != 0 {
		return errors.New("launch needs reviewed pane options, a Profile and a stopped Session")
	}
	switch p.Action {
	case newConversation:
		if s.Started || s.CodexSessionID != "" || s.Conversation != nil || len(s.Reassociations) > 0 || p.Recovery != nil {
			return errors.New("existing conversation intent. Review the saved Conversation and resume it")
		}
	case resumeConversation, launchKind("query"):
		if !s.Started {
			return errors.New("Session has not started")
		}
		if err := queryReferenceCheck(s); err != nil {
			return err
		}
		if p.Recovery != nil && (p.Recovery.Fingerprint == "" || p.Recovery.Target != s.Conversation.Reference) {
			return errRecoveryStale
		}
	default:
		return errors.New("unknown pane launch action")
	}
	if data, err := json.Marshal(p.Selection); err != nil || len(data) > 4096 {
		return errors.New("invalid reviewed Codex model selection")
	}
	if claudeMagpieSession(s) != (p.ClaudeKeyID != "") {
		return errors.New("Claude Magpie launch requires the caller's gateway key handoff")
	}
	return nil
}

func submitWorkspacePaneLaunch(s session, cli managedHerdrCLI, opts paneLaunchOptions, action launchKind, override string, selection *codexSelection, recovery *recoveryApproval) (paneLaunchResult, error) {
	opts, err := normalizePaneLaunchOptions(opts)
	if err != nil {
		return paneLaunchResult{}, err
	}
	if opts.Placement == "split" && opts.TargetPane == "" && os.Getenv("HERDR_SOCKET_PATH") == cli.Socket {
		opts.TargetPane = os.Getenv("HERDR_PANE_ID")
	}
	id, err := opaqueProfileID()
	if err != nil {
		return paneLaunchResult{}, err
	}
	launch := workspacePaneLaunch{
		Action: action, Options: opts, SocketIdentity: socketIdentity(cli.Socket), Override: override,
		Selection: selection, Recovery: recovery,
	}
	var stagedPath string
	if claudeMagpieSession(s) {
		launch.ClaudeKeyID, stagedPath, err = stageClaudeMagpieKey(s)
		if err != nil {
			return paneLaunchResult{}, err
		}
	}
	if err := launch.validate(s); err != nil {
		if stagedPath != "" {
			_ = os.Remove(stagedPath)
		}
		return paneLaunchResult{}, err
	}
	job, err := waitForWorkspaceSessionJob(workspaceStopRequest{
		ID: id, Session: s, HerdrSocket: cli.Socket, Kind: paneLaunchKind, Launch: &launch,
	}, 60*time.Second+opts.WaitTimeout)
	if stagedPath != "" && (job.Phase == stopFailed || job.Phase == stopCompleted) {
		_ = os.Remove(stagedPath)
	}
	if err != nil {
		return paneLaunchResult{}, err
	}
	if job.Pane == nil {
		return paneLaunchResult{}, errors.New("workspace service returned no launch result")
	}
	return *job.Pane, nil
}

func prepareWorkspacePaneLaunch(ctx context.Context, root string, job workspaceStopJob, effects *workspaceSessionEffects) error {
	intent := job.request.Launch
	ctx = context.WithValue(ctx, workspaceSessionRuntimeKey{}, workspaceSessionRuntime{path: job.request.HerdrSocket})
	cli, err := resolveManagedHerdrCLIContext(ctx)
	if err != nil {
		return err
	}
	if socketIdentity(cli.Socket) != intent.SocketIdentity {
		return errors.New("the reviewed Herdr workspace changed")
	}
	s := job.request.Session
	if err := waitForLaunchStateFrom(ctx, s); err != nil {
		return err
	}
	if intent.Recovery != nil {
		if err := checkRecoveryFingerprint(s, intent.Recovery.Fingerprint); err != nil {
			return err
		}
	}
	cli.gatewayKey, err = takeClaudeMagpieKey(s, intent.ClaudeKeyID)
	if err != nil {
		return err
	}
	return dispatchWorkspacePaneLaunch(ctx, root, job, s, cli, *intent, effects)
}

func workspaceLaunchRunToken(operation string) string {
	digest := sha256.Sum256([]byte("workspace-pane-run:" + operation))
	return hex.EncodeToString(digest[:24])
}

func (job workspaceStopJob) paneLaunchIdentity() string {
	if job.request.Launch != nil {
		return job.request.Launch.SocketIdentity
	}
	return job.saved.HerdrSocketIdentity
}

func (job workspaceStopJob) paneLaunchOptions() paneLaunchOptions {
	if job.request.Launch != nil {
		return job.request.Launch.Options
	}
	return job.request.Reconfigure.PaneOpts
}

func dispatchWorkspacePaneLaunch(ctx context.Context, root string, job workspaceStopJob, approved session, cli managedHerdrCLI, launchIntent workspacePaneLaunch, effects *workspaceSessionEffects) error {
	opts := launchIntent.Options
	if err := checkCodexPaneWait(ctx, approved, launchIntent.Action, opts); err != nil {
		return err
	}
	deadline := time.Now().Add(paneLaunchConfirmationTimeout + 5*time.Second)
	if opts.Wait {
		deadline = deadline.Add(opts.WaitTimeout)
	}
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		if set != job.set || ctx.Err() != nil {
			return errLaunchSessionChanged
		}
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			s, err := queryLiveSession(tx, set, job.SessionID)
			if err != nil {
				return err
			}
			if !sameSession(s, approved) {
				return errLaunchSessionChanged
			}
			return saveWorkspaceLaunchSession(tx, job, approved, paneOpening, deadline)
		})
	})
	if err != nil {
		return err
	}
	if !live {
		return errLaunchSessionChanged
	}
	job.Phase, job.deadline, job.saved = paneOpening, deadline, &approved
	launch, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	pane, err := openManagedSessionPaneFrom(launch, approved, cli, opts, launchIntent.Action, launchIntent.Override, launchIntent.Selection, launchIntent.Recovery, job.ID, func(opened paneLaunchResult) {
		// Persist the target before waking the independent label worker.
		if err := stageWorkspaceLaunchLabels(root, job, opened); err == nil {
			effects.signal()
		}
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		// Only the original runner can confirm an ambiguous open.
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			fresh, readErr := queryWorkspaceStop(tx, job.ID)
			if readErr != nil {
				return readErr
			}
			return transitionWorkspaceStop(tx, fresh, paneOpening, fresh.deadline, err.Error())
		})
	}
	fresh, err := readWorkspaceStop(root, job.ID)
	if err != nil {
		return err
	}
	if fresh.pane == nil || fresh.pane.PaneID != pane.PaneID || fresh.pane.TabID != pane.TabID ||
		pane.TerminalID != "" && fresh.pane.TerminalID != pane.TerminalID {
		return failWorkspaceStop(root, job, errLaunchSessionChanged)
	}
	fresh.pane.HerdrBin = pane.HerdrBin
	return reconcileWorkspacePaneLaunch(ctx, root, fresh, effects)
}

func saveWorkspaceLaunchSession(tx *sql.Tx, job workspaceStopJob, s session, phase string, deadline time.Time) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE session_stop_jobs SET saved_session = ? WHERE id = ?", raw, job.ID); err != nil {
		return err
	}
	return transitionWorkspaceStop(tx, job, phase, deadline, "")
}

func waitForWorkspacePaneReceipt(ctx context.Context, root string, job workspaceStopJob, events *workspaceJobEvents) (workspaceStopJob, error) {
	wait, cancel := context.WithDeadline(ctx, job.deadline)
	defer cancel()
	// The runner publishes independently of the HTTP delivery. Re-read the
	// durable acknowledgement if its wakeup was lost during a restart.
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		changed := events.subscribe()
		fresh, err := readWorkspaceStop(root, job.ID)
		if err != nil || fresh.pane != nil {
			return fresh, err
		}
		if wait.Err() != nil {
			if ctx.Err() != nil {
				return fresh, ctx.Err()
			}
			message := "The new run did not confirm startup. Review the Session before launching again."
			if fresh.Kind == reconfigureKind {
				message = "Session stopped and options saved. " + message
			}
			if fresh.Error != "" {
				message += " " + fresh.Error
			}
			return fresh, finishWorkspacePaneLaunchTimeout(root, fresh, message)
		}
		select {
		case <-changed:
		case <-ticker.C:
		case <-wait.Done():
		}
	}
}

func reconcileWorkspacePaneLaunch(ctx context.Context, root string, job workspaceStopJob, effects *workspaceSessionEffects) error {
	if job.pane == nil {
		confirmed, err := waitForWorkspacePaneReceipt(ctx, root, job, &effects.jobs)
		if err != nil || confirmed.pane == nil {
			return err
		}
		job = confirmed
	}
	pane := *job.pane
	if pane.HerdrBin == "" && job.saved.CLI != "codex" {
		// Rejoin legacy label projections using the runner's durable receipt.
		// Codex projections require the initial labels captured by pane.open.
		if err := stageWorkspaceLaunchLabels(root, job, pane); err == nil {
			effects.signal()
		}
	}
	pane.Warning = strings.TrimSpace(pane.Warning + " " + job.Error)
	if !job.paneLaunchOptions().Wait {
		return finishWorkspacePaneLaunch(root, job, pane)
	}
	wait, cancel := context.WithDeadline(ctx, job.deadline)
	defer cancel()
	action := resumeConversation
	if job.request.Launch != nil {
		action = job.request.Launch.Action
	}
	thread := paneResumeTarget(*job.saved, action)
	socket, instance := job.request.HerdrSocket, job.paneLaunchIdentity()
	err := observePaneReadiness(wait, socket, instance, job.saved.CLI, thread, pane, func() (session, error) {
		s, err := labelUpdateSession(root, job.set, job.SessionID)
		if err == nil && (!job.matchesPaneRun(s, pane) || !processGroupActive(s.ProcessGroup)) {
			err = errLaunchSessionChanged
		}
		return s, err
	}, func(result paneLaunchResult, observed paneReadySnapshot) (bool, error) {
		return commitWorkspacePaneReadiness(wait, root, job, result, observed, thread)
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if job.saved.CLI == "codex" && errors.Is(wait.Err(), context.DeadlineExceeded) {
			err = errors.New("timed out without trusted Codex OSC 7501 readiness evidence for the reviewed run")
		}
		if job.saved.CLI == claudeClient && thread != "" && errors.Is(wait.Err(), context.DeadlineExceeded) {
			err = errors.New("timed out waiting for Claude to confirm the reviewed conversation in this run")
		}
		return failWorkspaceStop(root, job, fmt.Errorf("Pane %s opened. Waiting for readiness: %w", pane.PaneID, err))
	}
	return nil
}

func (job workspaceStopJob) matchesPaneRun(s session, pane paneLaunchResult) bool {
	return s.ID == job.SessionID && s.CLI == job.saved.CLI && s.ProcessGroup > 1 && !s.StopRequested && !s.Archived &&
		s.RunToken == workspaceLaunchRunToken(job.ID) && sameProfileBinding(job.saved.Profile, s.Profile) &&
		s.HerdrPane == pane.PaneID && s.HerdrTab == pane.TabID &&
		s.HerdrSocket == job.request.HerdrSocket && s.HerdrSocketIdentity == job.paneLaunchIdentity()
}

func commitWorkspacePaneReadiness(ctx context.Context, root string, job workspaceStopJob, result paneLaunchResult, observed paneReadySnapshot, thread string) (bool, error) {
	committed := false
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		if set != job.set {
			return errLaunchSessionChanged
		}
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			fresh, err := queryWorkspaceStop(tx, job.ID)
			if err != nil {
				return err
			}
			s, err := queryLiveSession(tx, set, job.SessionID)
			if err != nil {
				return err
			}
			if fresh.Phase != paneOpening || fresh.pane == nil || !job.matchesPaneRun(s, *fresh.pane) ||
				fresh.pane.PaneID != result.PaneID || fresh.pane.TabID != result.TabID ||
				fresh.pane.TerminalID != result.TerminalID || socketIdentity(s.HerdrSocket) != job.paneLaunchIdentity() ||
				!processGroupActive(s.ProcessGroup) {
				return errLaunchSessionChanged
			}
			reviewedClaude := s.CLI == claudeClient && thread != ""
			if s.CLI == "codex" || reviewedClaude {
				if result.TerminalID == "" || thread != "" && paneResumeTarget(s, resumeConversation) != thread {
					return errLaunchSessionChanged
				}
				checked, err := readPaneReadySnapshot(ctx, s.HerdrSocket, result.PaneID)
				if err != nil {
					return err
				}
				var status string
				if reviewedClaude {
					status, err = claudeResumeStatus(ctx, s.HerdrSocket, s.HerdrSocketIdentity, s, *fresh.pane, checked, thread)
				} else {
					status, err = checked.readyStatus(s.CLI, *fresh.pane, s.ProcessGroup, thread)
				}
				if err != nil {
					return err
				}
				if checked.Revision != observed.Revision || status == "" || status != result.AgentStatus || result.Ready != (status != "blocked") {
					return nil
				}
				if s.CLI == "codex" && result.Ready && thread != "" && checked.Reference == nil &&
					(observed.verifiedServer == "" || observed.verifiedServer != s.CodexServerSocketID || !verifyCodexServer(s)) {
					return errLaunchSessionChanged
				}
				if socketIdentity(s.HerdrSocket) != job.paneLaunchIdentity() || !processGroupActive(s.ProcessGroup) {
					return errLaunchSessionChanged
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			committed = true
			result.OperationID = job.ID
			if (s.CLI == "codex" || reviewedClaude) && result.Ready {
				result.Evidence = &paneReadyEvidence{
					RunToken: s.RunToken, SocketIdentity: s.HerdrSocketIdentity,
					Revision: observed.Revision, Profile: *s.Profile, ConversationID: thread,
				}
			}
			if err := saveWorkspaceReconfigurePane(tx, job.ID, result); err != nil {
				return err
			}
			return transitionWorkspaceStop(tx, fresh, stopCompleted, time.Time{}, "")
		})
	})
	if err == nil && !live {
		err = errLaunchSessionChanged
	}
	return committed && err == nil, err
}

func finishWorkspacePaneLaunchTimeout(root string, job workspaceStopJob, message string) error {
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		fresh, err := queryWorkspaceStop(tx, job.ID)
		if err != nil || fresh.pane != nil {
			return err
		}
		return transitionWorkspaceStop(tx, job, stopFailed, time.Time{}, message)
	})
}

func finishWorkspacePaneLaunch(root string, job workspaceStopJob, pane paneLaunchResult) error {
	pane.OperationID = job.ID
	return writeWorkspaceState(root, func(tx *sql.Tx) error {
		fresh, err := queryWorkspaceStop(tx, job.ID)
		if err != nil {
			return err
		}
		if job.Kind == paneLaunchKind && fresh.pane == nil {
			return errors.New("the runner has not committed its launch receipt")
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
func authorizeWorkspaceSessionLaunch(s session, operation string, kind launchKind) error {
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
				AND phase NOT IN ('completed', 'failed') AND json_extract(CAST(request AS TEXT), '$.kind') IN ('reconfigure', 'launch')`, set, s.ID).Scan(&active)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			return fmt.Errorf("Session already has an active launch or reconfiguration operation %s", active)
		}
		job, err := queryWorkspaceStop(tx, operation)
		if err != nil {
			return err
		}
		if !job.permitsPaneLaunch(set, s, kind) {
			return errors.New("the launch reservation expired or belongs to another Session or terminal")
		}
		return nil
	})
}

func (job workspaceStopJob) permitsPaneLaunch(set string, expected session, kind launchKind) bool {
	if job.Phase != paneOpening || job.set != set || job.saved == nil ||
		!sameSession(*job.saved, expected) || !time.Now().Before(job.deadline) {
		return false
	}
	if job.Kind != paneLaunchKind && job.Kind != reconfigureKind {
		return false
	}
	action := resumeConversation
	if job.request.Launch != nil && job.request.Launch.Action == newConversation {
		action = newConversation
	}
	return kind == action && os.Getenv("HERDR_PLUGIN_ID") == "agent-harbor.bridge" &&
		os.Getenv("HERDR_SOCKET_PATH") == job.request.HerdrSocket &&
		socketIdentity(job.request.HerdrSocket) == job.paneLaunchIdentity() &&
		os.Getenv("HERDR_PANE_ID") != "" && os.Getenv("HERDR_TAB_ID") != ""
}

func commitWorkspacePaneLaunch(expected session, operation string, kind launchKind, start func(*session) error) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	socket, paneID, tabID := os.Getenv("HERDR_SOCKET_PATH"), os.Getenv("HERDR_PANE_ID"), os.Getenv("HERDR_TAB_ID")
	snapshot, err := readPaneReadySnapshot(ctx, socket, paneID)
	if err != nil || snapshot.Terminal == "" || snapshot.Pane != paneID || snapshot.Tab != tabID {
		return errors.Join(errLaunchSessionChanged, err)
	}
	terminal := snapshot.Terminal
	live, err := withLiveSessionSet(root, syscall.LOCK_EX, func(set string) error {
		return writeWorkspaceState(root, func(tx *sql.Tx) error {
			job, err := queryWorkspaceStop(tx, operation)
			if err != nil {
				return err
			}
			if !job.permitsPaneLaunch(set, expected, kind) || job.pane != nil {
				return errLaunchSessionChanged
			}
			var pane paneLaunchResult
			if err := editLiveSessionInTx(tx, set, expected.ID, func(current *session) error {
				if current.RunToken != workspaceLaunchRunToken(operation) || current.ProcessGroup != 0 {
					return errLaunchSessionChanged
				}
				if err := start(current); err != nil {
					return err
				}
				if current.ProcessGroup <= 1 || current.HerdrPane == "" || current.HerdrTab == "" ||
					current.HerdrSocket != job.request.HerdrSocket || current.HerdrSocketIdentity != job.paneLaunchIdentity() {
					return errLaunchSessionChanged
				}
				pane = paneLaunchResult{PaneID: current.HerdrPane, TabID: current.HerdrTab, TerminalID: terminal}
				return nil
			}); err != nil {
				return err
			}
			if err := saveWorkspaceReconfigurePane(tx, job.ID, pane); err != nil {
				return err
			}
			if opts := job.paneLaunchOptions(); opts.Wait {
				if err := transitionWorkspaceStop(tx, job, paneOpening, time.Now().Add(opts.WaitTimeout), job.Error); err != nil {
					return err
				}
			}
			return nil
		})
	})
	if err == nil && !live {
		return errLaunchSessionChanged
	}
	if err == nil {
		notifyWorkspacePaneReceipt(root)
	}
	return err
}

func notifyWorkspacePaneReceipt(root string) {
	socket, err := workspaceServiceSocket(root)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	_ = callWorkspaceEndpoint(ctx, socket, workspaceSessionLaunchEndpoint+"/changed", "", struct{}{}, new(workspaceStopReply))
}
