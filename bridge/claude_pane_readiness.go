package main

import (
	"context"
	"errors"
	"time"
)

// Claude reports SessionStart independently of Herdr's visible activity. Neither
// a previous run of the same UUID nor a foreground process by itself proves
// which conversation the current run actually resumed.
func claudeResumeObserved(run session, pane paneReadySnapshot, target string) bool {
	c := run.Conversation
	return run.CLI == claudeClient && run.Profile != nil && run.Profile.Client == claudeClient &&
		!run.Archived && !run.StopRequested && run.ProcessGroup > 1 && run.RunToken != "" &&
		run.HerdrSocketIdentity != "" && run.HerdrPane != "" && run.HerdrTab != "" &&
		pane.Pane == run.HerdrPane && pane.Tab == run.HerdrTab && pane.Client == claudeClient &&
		pane.Terminal != "" && pane.Workspace != "" && pane.Revision > 0 &&
		pane.Reference != nil && validClientReference(claudeClient, *pane.Reference) && pane.Reference.Value == target &&
		c != nil && c.Reference == *pane.Reference && c.Status == "observed" && run.Recovery == "ready" &&
		c.RunToken == run.RunToken && c.SocketIdentity == run.HerdrSocketIdentity && c.Pane == run.HerdrPane
}

func claudeResumeStatus(ctx context.Context, socket, instance string, run session, receipt paneLaunchResult, pane paneReadySnapshot, target string) (string, error) {
	if pane.Pane != receipt.PaneID || receipt.TabID != "" && pane.Tab != receipt.TabID ||
		receipt.TerminalID != "" && pane.Terminal != receipt.TerminalID ||
		run.HerdrSocket != socket || run.HerdrSocketIdentity != instance {
		return "", errLaunchSessionChanged
	}
	if pane.Client != claudeClient || pane.Terminal == "" || pane.Workspace == "" {
		return "", nil
	}
	if pane.Reference != nil && (!validClientReference(claudeClient, *pane.Reference) || pane.Reference.Value != target) {
		return "", errors.New("Claude reported a different Conversation from the reviewed resume")
	}
	// Report a trust/input prompt as blocked, never as a positive receipt. This
	// works even before SessionStart fires. Ignore generic interactive_ready
	// while a turn is running, the pane is unknown, or the launch is pending.
	switch pane.Activity {
	case "blocked":
	case "idle", "done":
		if !claudeResumeObserved(run, pane, target) {
			return "", nil
		}
	default:
		return "", nil
	}
	// Herdr 0.9.5 exposes launch_pending on agent.list, not pane.get. Only
	// visit the roster after the cheap per-pane and run-scoped filters pass.
	observedInstance, agents, err := herdrAgentSnapshotOnSocket(ctx, socket)
	if err != nil {
		return "", err
	}
	if observedInstance != instance {
		return "", errLaunchSessionChanged
	}
	for _, a := range agents {
		if a.Pane != pane.Pane || a.Client != claudeClient || a.Terminal != pane.Terminal ||
			a.Tab != pane.Tab || a.Workspace != pane.Workspace || a.Activity != pane.Activity ||
			a.Activity != "blocked" && (a.LaunchPending || a.Reference == nil || *a.Reference != *pane.Reference) {
			continue
		}
		if run.ClaudeEnvironment != nil && verifiedForegroundRun(ctx, socket, instance, a, []sessionView{{session: run}}) == 0 {
			return a.Activity, nil
		}
	}
	return "", nil
}

func waitForClaudeIdentity(ctx context.Context) error {
	// Herdr does not promise an activity change when SessionStart arrives and
	// Harbor's independent identity capture can commit after the last event.
	// Only this explicit resume --wait has a timer, bounded by its deadline.
	if waitWorkspaceStop(ctx, 250*time.Millisecond) {
		return nil
	}
	return ctx.Err()
}
