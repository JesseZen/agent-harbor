package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

const codexProgramThreadEnv = "AH_CODEX_PROGRAM_THREAD"
const codexPaneWaitProofEnv = "AH_CODEX_WAIT_THREAD"

var errCodexWaitThreadProof = errors.New("Codex resume --wait requires immediate proof of the reviewed thread from an owned App Server; use a compatible Codex launch configuration or omit --wait")

func codexUsesOwnedServer(s session) bool {
	return s.CLI == "codex" && (s.Mode == "local" || joinedCodex(s))
}

func checkCodexPaneWait(ctx context.Context, s session, action launchKind, opts paneLaunchOptions) error {
	if !opts.Wait || codexResumeThread(s, action) == "" {
		return nil
	}
	if !codexUsesOwnedServer(s) {
		return fmt.Errorf("%w (independent provider)", errCodexWaitThreadProof)
	}
	if s.CodexOptions == nil || !s.CodexOptions.hasPermissionOverrides() {
		return nil
	}
	env, err := sessionClientEnvironment(s)
	if err != nil {
		return err
	}
	binary, release, err := resolveAndLockCodexBinary(env.Environment)
	if err != nil {
		return err
	}
	defer release()
	var args []string
	if joinedCodex(s) {
		args = joinedCodexArgs(s, resumeConversation)
	}
	return withCodexConfigPipe(ctx, binary, env, s.WorkingDirectory, args, func(rpc *codexConfigPipe) error {
		read, err := rpc.config(s.WorkingDirectory)
		if err != nil {
			return fmt.Errorf("inspect the Codex resume --wait configuration: %w", err)
		}
		if codexPermissionsNeedLocal(read, s.ID, *s.CodexOptions) {
			return fmt.Errorf("%w (effective permissions require in-process Codex)", errCodexWaitThreadProof)
		}
		return nil
	})
}

var errCodexReadinessUnsupported = errors.New("Codex readiness requires a Herdr build with native OSC 7501 status support; upgrade the Harbor Herdr companion and reopen the workspace")

type paneReadyEvidence struct {
	RunToken       string         `json:"run_token"`
	SocketIdentity string         `json:"socket_identity"`
	Revision       uint64         `json:"revision"`
	Profile        profileBinding `json:"profile"`
	ConversationID string         `json:"conversation_id,omitempty"`
}

type codexProgramStatus struct {
	Status string `json:"status"`
	Group  int    `json:"group"`
}

type paneReadySnapshot struct {
	herdrAgent
	paneManualLabels
	Program        json.RawMessage `json:"codex_program"`
	Revision       uint64          `json:"revision"`
	verifiedServer string
}

func readPaneReadySnapshot(ctx context.Context, socket, pane string) (paneReadySnapshot, error) {
	var response struct{ Pane paneReadySnapshot }
	err := agentRPCContext(ctx, socket, "pane.get", map[string]any{"pane_id": pane}, &response)
	return response.Pane, err
}

func (p paneReadySnapshot) readyStatus(client string, receipt paneLaunchResult, group int, thread string) (string, error) {
	if p.Pane != receipt.PaneID || receipt.TabID != "" && p.Tab != receipt.TabID ||
		receipt.TerminalID != "" && p.Terminal != receipt.TerminalID {
		return "", errLaunchSessionChanged
	}
	if client != "codex" {
		if p.Client == client && p.Activity == "blocked" {
			return "blocked", nil
		}
		if p.Client == client && !p.LaunchPending && (p.InteractiveReady || p.Activity == "idle" || p.Activity == "done") {
			if p.Activity == "" {
				return "idle", nil
			}
			return p.Activity, nil
		}
		return "", nil
	}
	if len(p.Program) == 0 {
		return "", errCodexReadinessUnsupported
	}
	var program codexProgramStatus
	if err := json.Unmarshal(p.Program, &program); err != nil {
		return "", fmt.Errorf("invalid Herdr Codex readiness evidence: %w", err)
	}
	if p.Client != "codex" || p.Terminal == "" || p.Revision == 0 || group <= 1 || program.Group != group {
		return "", nil
	}
	if program.Status == "blocked" {
		return "blocked", nil
	}
	if program.Status != "idle" {
		return "", nil
	}
	if thread != "" && p.Reference != nil {
		if *p.Reference != (herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: thread}) {
			return "", errors.New("Codex reported a different Conversation from the reviewed resume")
		}
	}
	return "idle", nil
}

// Codex runs SessionStart lazily, so a fresh private server can have the
// reviewed thread loaded before the Herdr identity hook reports it.
func verifyLoadedCodexThread(ctx context.Context, run session, thread string) error {
	// A shared server can report an idle UUID mounted by a sibling. A
	// reviewed --wait uses a private server; never treat pool visibility as a mount.
	if run.CodexPoolGeneration != "" || run.CodexServerSocket == "" {
		return errCodexWaitThreadProof
	}
	if !verifyCodexServer(run) {
		return errors.New("the managed Codex App Server no longer belongs to the reviewed run")
	}
	rpc, err := connectCodexRPC(ctx, run.CodexServerSocket)
	if err != nil {
		return err
	}
	defer rpc.conn.CloseNow()
	var reply struct {
		Thread struct {
			ID     string
			Status struct{ Type string }
		}
	}
	if err := rpc.call(ctx, "thread/read", map[string]any{"threadId": thread, "includeTurns": false}, &reply); err != nil {
		return err
	}
	if reply.Thread.ID != thread || reply.Thread.Status.Type != "idle" || !verifyCodexServer(run) {
		return errors.New("the managed Codex App Server did not confirm the reviewed Conversation is loaded and idle")
	}
	return nil
}

func codexResumeThread(s session, action launchKind) string {
	if s.CLI == "codex" && action != newConversation && s.Conversation != nil {
		return s.Conversation.Reference.Value
	}
	return ""
}

func paneResumeTarget(s session, action launchKind) string {
	if s.CLI == claudeClient && action != newConversation && s.Conversation != nil {
		return s.Conversation.Reference.Value
	}
	return codexResumeThread(s, action)
}

var errPaneReadinessResubscribe = errors.New("Herdr readiness subscription needs a fresh snapshot")

func subscribePaneReadiness(ctx context.Context, socket, pane string) (func() error, func(), error) {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, errors.Join(errPaneReadinessResubscribe, err)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	closeSubscription := func() { stop(); conn.Close() }
	if err := json.NewEncoder(conn).Encode(map[string]any{
		"id": "harbor-pane-readiness", "method": "events.subscribe",
		"params": map[string]any{"subscriptions": []map[string]any{
			{"type": "pane.agent_status_changed", "pane_id": pane},
			{"type": "pane.closed"}, {"type": "pane.exited"},
		}},
	}); err != nil {
		closeSubscription()
		return nil, nil, errors.Join(errPaneReadinessResubscribe, err)
	}
	reader := bufio.NewScanner(conn)
	next := func() error {
		if !reader.Scan() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.Join(errPaneReadinessResubscribe, reader.Err())
		}
		var frame struct {
			Error *struct {
				Code    string
				Message string
			}
		}
		if err := json.Unmarshal(reader.Bytes(), &frame); err != nil {
			return err
		}
		if frame.Error != nil {
			switch frame.Error.Code {
			case "events_lost", "server_unavailable", "internal_busy":
				return errPaneReadinessResubscribe
			}
			return fmt.Errorf("Herdr readiness subscription failed (%s): %s", frame.Error.Code, frame.Error.Message)
		}
		return nil
	}
	if err := next(); err != nil {
		closeSubscription()
		return nil, nil, err
	}
	return next, closeSubscription, nil
}

// Events only invalidate the local observation. The snapshot and the caller's
// commit recheck are the evidence, including after service or socket reconnect.
func observePaneReadiness(ctx context.Context, socket, instance, client, thread string, receipt paneLaunchResult, current func() (session, error), finish func(paneLaunchResult, paneReadySnapshot) (bool, error)) error {
	for {
		if identity := socketIdentity(socket); identity != "" && identity != instance {
			return errLaunchSessionChanged
		}
		err := observePaneReadinessSubscription(ctx, socket, instance, client, thread, receipt, current, finish)
		if !errors.Is(err, errPaneReadinessResubscribe) && !errors.Is(err, errHerdrRPCUnavailable) {
			return err
		}
		if !waitWorkspaceStop(ctx, 25*time.Millisecond) {
			return ctx.Err()
		}
	}
}

func observePaneReadinessSubscription(ctx context.Context, socket, instance, client, thread string, receipt paneLaunchResult, current func() (session, error), finish func(paneLaunchResult, paneReadySnapshot) (bool, error)) error {
	reviewedClaude := client == claudeClient && thread != ""
	next := func() error { return waitForClaudeIdentity(ctx) }
	if !reviewedClaude {
		event, closeSubscription, err := subscribePaneReadiness(ctx, socket, receipt.PaneID)
		if err != nil {
			return err
		}
		defer closeSubscription()
		next = event
	}
	for {
		if identity := socketIdentity(socket); identity != instance {
			if identity == "" {
				return errPaneReadinessResubscribe
			}
			return errLaunchSessionChanged
		}
		run, err := current()
		if err != nil {
			return err
		}
		pane, err := readPaneReadySnapshot(ctx, socket, receipt.PaneID)
		if errors.Is(err, errPaneNotFound) {
			return fmt.Errorf("pane %s closed before %s became ready: %w", receipt.PaneID, client, err)
		}
		if err != nil {
			return err
		}
		if client != "codex" && !reviewedClaude {
			// InteractiveReady and LaunchPending are agent.list fields in Herdr 0.9.5.
			_, agents, err := herdrAgentSnapshotOnSocket(ctx, socket)
			if err != nil {
				return err
			}
			pane.Client = ""
			for _, agent := range agents {
				if agent.Pane == pane.Pane && agent.Client == client {
					pane.LaunchPending, pane.InteractiveReady = agent.LaunchPending, agent.InteractiveReady
					pane.Activity, pane.Client = agent.Activity, agent.Client
					break
				}
			}
		}
		var status string
		if reviewedClaude {
			status, err = claudeResumeStatus(ctx, socket, instance, run, receipt, pane, thread)
		} else {
			status, err = pane.readyStatus(client, receipt, run.ProcessGroup, thread)
		}
		if err != nil {
			return err
		}
		if status == "idle" && client == "codex" && thread != "" && pane.Reference == nil {
			if err := verifyLoadedCodexThread(ctx, run, thread); err != nil {
				return err
			}
			pane.verifiedServer = run.CodexServerSocketID
		}
		if status != "" {
			result := receipt
			result.AgentStatus, result.Ready = status, status != "blocked"
			result.InteractiveReady = pane.InteractiveReady || (client == "codex" || reviewedClaude) && result.Ready
			if !result.Ready {
				result.Warning = "agent is blocked waiting for an interactive response in the pane"
			}
			committed, err := finish(result, pane)
			if err != nil || committed {
				return err
			}
			continue
		}
		if err := next(); err != nil {
			return err
		}
	}
}

// Codex detects VTE and terminal families from inherited variables even when Herdr
// has set TERM_PROGRAM for its own PTY.
func managedCodexTerminalEnvironment(env []string) []string {
	return replaceEnvironment(env, map[string]*string{
		"VTE_VERSION": nil, "GNOME_TERMINAL_SCREEN": nil, "GNOME_TERMINAL_SERVICE": nil,
		"KONSOLE_VERSION": nil, "WT_SESSION": nil, "ITERM_SESSION_ID": nil, "LC_TERMINAL": nil,
		"LC_TERMINAL_VERSION": nil, "KITTY_WINDOW_ID": nil, "WEZTERM_PANE": nil,
		"TMUX": nil, "TMUX_PANE": nil, "STY": nil, "ZELLIJ": nil, "ZELLIJ_PANE_ID": nil, "ZELLIJ_VERSION": nil, "ZELLIJ_SESSION_NAME": nil,
	})
}
