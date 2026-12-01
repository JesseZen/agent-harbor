package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

type previousPane struct {
	Session              session
	SocketIdentity       string
	ShellPID             int
	PaneID, TabID, Label string
	TerminalID           string
}

func previousPaneCommand(s session, args ...string) ([]byte, error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	if !managedSocket(root, s.HerdrSocket) {
		return nil, errors.New("previous workspace is unavailable")
	}
	env, _, err := managedEnvironment(root)
	if err != nil {
		return nil, err
	}
	cmd := herdrCommand(env, append([]string{"--session", herdrSession}, args...)...)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	bounded := exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...)
	bounded.Env = env
	out, err := bounded.Output()
	if err != nil {
		return nil, errors.New("previous pane could not be inspected; nothing was closed")
	}
	return out, nil
}

// A restored pane is offered only when both stable pane/tab IDs and the saved
// session title match, the original CLI is gone, and the foreground is the
// shell itself. No terminal contents or process argv are exposed to the UI.
func (harborService) PreviousPane(s session) (previousPane, error) {
	return inspectPreviousPane(s, true)
}

func inspectPreviousPane(s session, checkPending bool) (previousPane, error) {
	result := previousPane{Session: s}
	current, err := getSession(s.ID)
	if err != nil {
		return result, err
	}
	if !sameSession(current, s) {
		return result, errors.New("session changed; refresh and review again")
	}
	if processGroupActive(s.ProcessGroup) || checkPending && sessionLaunchPending(s) {
		return result, errors.New("session is running or starting; stop it before inspecting a previous pane")
	}
	if s.HerdrPane == "" || s.HerdrTab == "" {
		return result, errors.New("no previous Herdr pane recorded")
	}
	identity := socketIdentity(s.HerdrSocket)
	if identity == "" {
		return result, errors.New("previous workspace is unavailable")
	}
	out, err := previousPaneCommand(s, "pane", "get", s.HerdrPane)
	if err != nil {
		return result, err
	}
	var info struct {
		Result struct {
			Pane struct {
				ID       string  `json:"pane_id"`
				Terminal string  `json:"terminal_id"`
				Tab      string  `json:"tab_id"`
				Agent    *string `json:"agent"`
			} `json:"pane"`
		}
	}
	if json.Unmarshal(out, &info) != nil || info.Result.Pane.ID != s.HerdrPane || info.Result.Pane.Tab != s.HerdrTab || info.Result.Pane.Terminal == "" {
		return result, errors.New("previous pane identity could not be verified")
	}
	result.PaneID, result.TabID, result.TerminalID, result.SocketIdentity = s.HerdrPane, s.HerdrTab, info.Result.Pane.Terminal, identity
	out, err = previousPaneCommand(s, "tab", "list")
	if err != nil {
		return result, err
	}
	var tabs struct {
		Result struct {
			Tabs []struct {
				ID    string `json:"tab_id"`
				Label string `json:"label"`
			} `json:"tabs"`
		}
	}
	if json.Unmarshal(out, &tabs) != nil {
		return result, errors.New("previous tab cannot be verified")
	}
	matched := false
	for _, t := range tabs.Result.Tabs {
		if t.ID == s.HerdrTab && (t.Label == s.Name || t.Label == herdrTabLabel(s.Name)) {
			result.Label = t.Label
			matched = true
		}
	}
	if !matched {
		return result, errors.New("previous tab identity or title changed; inspect it in Herdr")
	}
	if socketIdentity(s.HerdrSocket) != identity {
		return previousPane{Session: s}, errors.New("previous workspace changed during inspection")
	}
	if info.Result.Pane.Agent != nil {
		return result, errors.New("Herdr still reports a client in the previous pane")
	}
	out, err = previousPaneCommand(s, "pane", "process-info", "--pane", s.HerdrPane)
	if err != nil {
		return result, err
	}
	var process struct {
		Result struct {
			Process struct {
				Pane       string `json:"pane_id"`
				Shell      int    `json:"shell_pid"`
				Foreground []struct {
					PID  int    `json:"pid"`
					Name string `json:"name"`
				} `json:"foreground_processes"`
			} `json:"process_info"`
		}
	}
	if json.Unmarshal(out, &process) != nil {
		return result, errors.New("previous shell process cannot be verified")
	}
	state := process.Result.Process
	if state.Pane != s.HerdrPane || state.Shell < 2 || len(state.Foreground) != 1 || state.Foreground[0].PID != state.Shell {
		return result, errors.New("previous pane has other foreground work")
	}
	switch filepath.Base(strings.TrimPrefix(state.Foreground[0].Name, "-")) {
	case "sh", "bash", "zsh", "fish", "dash":
	default:
		return result, errors.New("previous pane is not a recognized idle shell")
	}
	if socketIdentity(s.HerdrSocket) != identity {
		return previousPane{Session: s}, errors.New("previous workspace changed during inspection")
	}
	result.ShellPID = state.Shell
	return result, nil
}

func (h harborService) ViewPreviousPane(review previousPane) error {
	current, _ := h.PreviousPane(review.Session)
	if current.PaneID == "" || current.PaneID != review.PaneID || current.TabID != review.TabID || current.TerminalID != review.TerminalID || current.SocketIdentity != review.SocketIdentity {
		return errors.New("previous pane changed; recheck before viewing")
	}
	return focusPaneAfterPopup(review.Session.HerdrSocket, review.SocketIdentity, review.PaneID, review.TerminalID)
}
func (h harborService) ClosePreviousPane(review previousPane) error {
	current, err := h.PreviousPane(review.Session)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, review) {
		return errors.New("previous pane changed; review it again")
	}
	// Closing the pane that hosts this popup can terminate the caller. Persist
	// the already reviewed idle-shell evidence before requesting that close.
	// It establishes the previous run ended even if closing the shell fails.
	var saved session
	err = withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID != review.Session.ID {
				continue
			}
			s := &all[i]
			if !sameSession(*s, review.Session) {
				return nil, errors.New("record changed; inspect the shell again before closing")
			}
			var ref *herdrIdentity
			if s.Conversation != nil {
				copy := s.Conversation.Reference
				ref = &copy
			}
			s.Ended = &endedEvidence{Source: "herdr.reviewed_idle_shell", At: time.Now().UTC(), StartedAt: s.LastStartedAt, Reference: ref, RunToken: s.RunToken, SocketIdentity: review.SocketIdentity, Pane: review.PaneID}
			saved = *s
			return all, nil
		}
		return nil, errors.New("record disappeared; shell was not closed")
	})
	if err != nil {
		return err
	}
	// Persisting can take time. Inspect again so work that started while the
	// evidence was being saved is not knowingly closed with the old shell.
	current, err = h.PreviousPane(saved)
	if err != nil {
		return fmt.Errorf("previous run confirmed ended, but the shell could not be rechecked before closing: %w", err)
	}
	expected := review
	expected.Session = saved
	if !reflect.DeepEqual(current, expected) {
		return errors.New("previous run confirmed ended, but the shell changed before closing; inspect it again")
	}
	// The generic session targeting helper is safe after explicitly approving the
	// currently inspected socket, rather than the socket from the original run.
	target := review.Session
	target.HerdrSocketIdentity = review.SocketIdentity
	if err := sessionHerdr(target, "pane", "close", review.PaneID); err != nil {
		return fmt.Errorf("previous run confirmed ended, but the idle shell could not be closed: %w", err)
	}
	return nil
}

var (
	stopPaneTeardownTimeout = 250 * time.Millisecond
	stopPaneTeardownPoll    = 50 * time.Millisecond
)

func (h harborService) closeStoppedPane(s session, observation *runtimeObservation, keepRecord bool) error {
	root, err := bridgeHome()
	if err != nil || !managedSocket(root, s.HerdrSocket) || s.HerdrSocketIdentity == "" || socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity {
		return errors.New("workspace changed while stopping; inspect the previous pane")
	}
	inspectCtx := func(ctx context.Context) (string, error) {
		var result struct {
			Pane struct {
				Terminal string `json:"terminal_id"`
			} `json:"pane"`
		}
		err := agentRPCContext(ctx, s.HerdrSocket, "pane.get", map[string]any{"pane_id": s.HerdrPane}, &result)
		if socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity {
			return "", errors.New("workspace changed during pane inspection")
		}
		return result.Pane.Terminal, err
	}
	expectedTerminal := ""
	if observation != nil {
		expectedTerminal = observation.Terminal
	}
	if !keepRecord {
		terminal, err := inspectCtx(context.Background())
		if errors.Is(err, errPaneNotFound) {
			return nil
		}
		if err != nil || terminal == "" || observation == nil || terminal != observation.Terminal {
			return errors.New("stopped pane identity changed; inspect it before removing the record")
		}
		expectedTerminal = terminal
	} else if expectedTerminal == "" {
		terminal, err := inspectCtx(context.Background())
		if errors.Is(err, errPaneNotFound) {
			return nil
		}
		if err == nil {
			expectedTerminal = terminal
		}
	}
	review, err := h.PreviousPane(s)
	// Even when PreviousPane fails (e.g. foreground check), reject immediately if it
	// already observed a different socket or replacement terminal ID.
	if (review.SocketIdentity != "" && review.SocketIdentity != s.HerdrSocketIdentity) ||
		(expectedTerminal != "" && review.TerminalID != "" && review.TerminalID != expectedTerminal) ||
		(!keepRecord && review.TerminalID != "" && review.TerminalID != observation.Terminal) {
		return errors.New("previous pane changed while stopping")
	}
	var (
		deadlineCtx context.Context
		cancel      context.CancelFunc
	)
	ensureDeadline := func() context.Context {
		if deadlineCtx == nil {
			deadlineCtx, cancel = context.WithTimeout(context.Background(), stopPaneTeardownTimeout)
		}
		return deadlineCtx
	}
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	switch {
	case err != nil:
		if expectedTerminal != "" {
			terminal, checkErr := inspectCtx(ensureDeadline())
			if errors.Is(checkErr, errPaneNotFound) && socketIdentity(s.HerdrSocket) == s.HerdrSocketIdentity {
				return nil
			}
			if checkErr == nil && terminal != "" && terminal != expectedTerminal {
				return errors.New("previous pane changed while stopping")
			}
		}
		err = closeFinishedRunner(s)
	case keepRecord:
		if expectedTerminal == "" {
			expectedTerminal = review.TerminalID
		}
		err = h.ClosePreviousPane(review)
	default:
		err = sessionHerdr(s, "pane", "close", s.HerdrPane)
	}
	if err != nil {
		// Herdr can auto-close a single-command tab right as the client exits.
		// Poll read-only pane.get under one shared deadline, accepting pane_not_found
		// only on the original socket and failing immediately if the terminal changed.
		ctx := ensureDeadline()
		for {
			terminal, checkErr := inspectCtx(ctx)
			if errors.Is(checkErr, errPaneNotFound) && socketIdentity(s.HerdrSocket) == s.HerdrSocketIdentity {
				return nil
			}
			if socketIdentity(s.HerdrSocket) != s.HerdrSocketIdentity {
				return errors.New("workspace changed while stopping; inspect the previous pane")
			}
			if checkErr == nil && expectedTerminal != "" && terminal != "" && terminal != expectedTerminal {
				break
			}
			if ctx.Err() != nil {
				break
			}
			timer := time.NewTimer(stopPaneTeardownPoll)
			select {
			case <-ctx.Done():
				timer.Stop()
				return fmt.Errorf("client stopped; inspect the previous pane: %w", err)
			case <-timer.C:
			}
		}
		return fmt.Errorf("client stopped; inspect the previous pane: %w", err)
	}
	return nil
}

// A native client can leave Harbor's own error prompt in the pane after its
// exit was recorded. Close only that exact runner, established from the public
// foreground PID plus its executable and managed session context.
func closeFinishedRunner(s session) error {
	if s.RunnerPID < 2 || s.ProcessGroup != 0 || s.LastExitAt == nil {
		return errors.New("finished runner evidence unavailable")
	}
	out, err := previousPaneCommand(s, "pane", "process-info", "--pane", s.HerdrPane)
	if err != nil {
		return err
	}
	var response struct {
		Result struct {
			Process struct {
				Pane       string `json:"pane_id"`
				Foreground []struct {
					PID int `json:"pid"`
				} `json:"foreground_processes"`
			} `json:"process_info"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &response) != nil || response.Result.Process.Pane != s.HerdrPane || len(response.Result.Process.Foreground) != 1 || response.Result.Process.Foreground[0].PID != s.RunnerPID {
		return errors.New("pane has other foreground work")
	}
	facts, err := readProcessFacts(s.RunnerPID)
	if err != nil {
		return err
	}
	executable, err := resolvedExecutable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	if facts.Executable != executable || facts.Variables["AGENT_HARBOR_BRIDGE_SESSION"] != s.ID || facts.Variables["HERDR_PANE_ID"] != s.HerdrPane || facts.Variables["HERDR_SOCKET_PATH"] != s.HerdrSocket {
		return errors.New("foreground runner ownership is unproven")
	}
	current, err := getSession(s.ID)
	if err != nil {
		return err
	}
	if !sameSession(current, s) {
		return errors.New("record changed before runner close")
	}
	return sessionHerdr(s, "pane", "close", s.HerdrPane)
}
