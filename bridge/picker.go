package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func confirmRecoveryReview(s session, in *bufio.Reader, override string) (*codexSelection, error) {
	if err := checkSessionBase(s, resumeConversation, override, false, ""); err != nil {
		return nil, err
	}
	var selection *codexSelection
	if s.Mode == "magpie" && s.CLI == "codex" && !joinedCodex(s) {
		last, err := appService.CodexSelection(context.Background(), s)
		if err != nil {
			if !errors.Is(err, errCodexProfileMissing) {
				return nil, err
			}
			id, referenceErr := codexReference(s)
			if referenceErr != nil {
				return nil, referenceErr
			}
			fmt.Printf("Codex's session profile is unavailable: %v. Harbor originally recorded %q; later selections are unknown.\n", err, s.MagpieModel)
			answer, readErr := readChoice(in, "Type recorded to explicitly use Harbor's recorded model, or anything else to cancel: ")
			if readErr != nil || answer != "recorded" {
				return nil, errors.New("model selection review cancelled")
			}
			last = codexSelection{ThreadID: id, Model: s.MagpieModel, Fallback: true}
		}
		selection = &last
	}
	if err := checkSessionSelection(s, resumeConversation, override, selection, ""); err != nil {
		return nil, err
	}
	if s.Recovery != "ready" {
		return nil, errors.New("session identity and directory need verification before recovery")
	}
	if (s.CLI != "codex" && !candidateNeutral(s)) || (s.Mode != "local" && s.Mode != "magpie") {
		return nil, errors.New("this session's CLI or connection mode is unavailable")
	}
	if s.CLI != claudeClient {
		fmt.Println("External writers, login and conversation existence are not verified. Confirm this conversation is not open elsewhere.")
	}
	fmt.Printf("\nReview recovery\n\n  Session     %s\n  Directory   %q\n  CLI         %s\n  Reference   %v\n", s.ID, s.WorkingDirectory, s.CLI, s.Conversation.Reference)
	if s.CLI == agyClient {
		profileLabel := "Antigravity environment (shared existing environment)"
		if s.Profile != nil {
			if p, _, err := resolveProfileRecord(*s.Profile); err == nil && p.Name != "" {
				profileLabel = p.Name + " (shared existing environment)"
			}
		}
		fmt.Printf("  Profile     %s\n", profileLabel)
	}
	if s.CLI == claudeClient {
		e, err := sessionClientEnvironment(s)
		if err != nil {
			return nil, err
		}
		binary, err := resolveNeutralCLIBinary(claudeClient, claudeClient, e.Environment)
		if err != nil {
			return nil, err
		}
		current, err := claudeConnectionEvidence(binary, s.WorkingDirectory, e.Home, e.Environment)
		if err != nil {
			return nil, err
		}
		fmt.Printf("  Profile     %s\n  Config      %q\n  Command     claude --resume %s\n", profileLabel(s.Profile), e.Home, s.Conversation.Reference.Value)
		if claudeConnectionSummaryChanged(s.ClaudeEnvironment, current) {
			fmt.Println("Claude Code connection settings have changed since the previous run. Review the current login, provider, and endpoint before continuing.")
		}
	}
	if cmd := exactAGYRecoveryCommand(s); cmd != "" {
		fmt.Printf("  Command     %s\n", cmd)
	}
	if s.CLI == agyClient {
		observed := formatAGYObservedModelMode(loadSessionAGYStatus(s))
		if (s.AGYOptions != nil && !s.AGYOptions.empty()) || observed != "" {
			fmt.Printf("  Overrides   %s\n", agyOptionsValue(s.AGYOptions).summary())
		}
		if observed != "" {
			fmt.Printf("  Observed    %s\n", observed)
		}
	}
	if s.Mode == "magpie" {
		if joinedCodex(s) {
			fmt.Printf("  Connection  Magpie %s\n  Model       restored by Codex\n\n", s.MagpieURL)
		} else {
			model, effort := s.MagpieModel, "not recorded"
			if selection != nil {
				model, effort = selection.Model, orUnknown(selection.Effort)
			}
			fmt.Printf("  Connection  Magpie %s\n  Model       %q\n  Effort      %s\n\nCheck in Magpie that this ID still points to the intended connection. Group members may change.\n", s.MagpieURL, model, effort)
		}
		fmt.Println("Auxiliary requests may send parts of the conversation to other models or providers.")
	} else {
		fmt.Printf("  Connection  Native %s configuration and login\n\n", s.CLI)
		if s.CLI == agyClient {
			fmt.Println("Shared OS Keychain login and external writers: unverified. Confirm the active Google account in agy before continuing.")
		} else {
			fmt.Println("Check that the directory and conversation match. Native route or login may have changed; verify both. A provider name does not verify its destination.")
		}
		if s.CLI == "codex" {
			environment, err := sessionClientEnvironment(s)
			if err != nil {
				return nil, err
			}
			fmt.Println(nativeCodexConfigSummary(environment.Environment))
		}
	}
	answer, err := readChoice(in, "Type yes to resume: ")
	if err != nil {
		return nil, err
	}
	if answer != "yes" {
		return nil, errors.New("recovery cancelled")
	}
	return selection, nil
}

func readChoice(in *bufio.Reader, prompt string) (string, error) {
	line, err := readLine(in, prompt)
	return strings.TrimSpace(line), err
}

func readLine(in *bufio.Reader, prompt string) (string, error) {
	fmt.Print(prompt)
	line, err := in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}

func style(code, text string) string {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return text
	}
	return "\033[" + code + "m" + text + "\033[0m"
}

func sessionStamp(s session) string {
	data, _ := json.Marshal(sessionComparisonValue(s))
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func openSessionPane(s session, action launchKind) error {
	return openPaneOptions(s, action, "", nil, nil)
}
func openQueryPane(s session, override string, selection *codexSelection) error {
	return openPaneOptions(s, launchKind("query"), override, selection, nil)
}
func openPaneOptions(s session, action launchKind, override string, selection *codexSelection, recovery *recoveryApproval) error {
	if _, workspace := appService.(workspaceAppService); workspace {
		cli, err := resolveManagedHerdrCLI()
		if err != nil {
			return err
		}
		deferFocus := os.Getenv("HERDR_SOCKET_PATH") == cli.Socket && os.Getenv("HERDR_BIN_PATH") != ""
		pane, err := openManagedSessionPaneWithAction(s, cli, paneLaunchOptions{NoFocus: deferFocus}, action, override, selection, recovery)
		if err != nil || !deferFocus {
			return err
		}
		return schedulePopupTabFocus(pane.TabID)
	}
	if err := waitForLaunchState(s); err != nil {
		return err
	}
	herdr := os.Getenv("HERDR_BIN_PATH")
	if herdr == "" || os.Getenv("HERDR_SOCKET_PATH") == "" {
		return errors.New("open the session picker from managed Herdr")
	}
	if err := validateHerdrBinPath(herdr); err != nil {
		return err
	}
	entrypoint := "codex"
	if candidateNeutral(s) {
		entrypoint = "session"
	}
	args := []string{"plugin", "pane", "open", "--plugin", "agent-harbor.bridge", "--entrypoint", entrypoint, "--placement", "tab", "--cwd", s.WorkingDirectory, "--env", "AGENT_HARBOR_BRIDGE_SESSION=" + s.ID, "--env", "AGENT_HARBOR_BRIDGE_ACTION=" + string(action), "--env", "AGENT_HARBOR_BRIDGE_EXPECTED=" + sessionStamp(s), "--env", "AGENT_HARBOR_BRIDGE_OVERRIDE=" + override}
	wsID, placeholderTabID, hasWS := resolveOrCreateSessionWorkspace(os.Getenv("HERDR_SOCKET_PATH"), s.WorkingDirectory)
	if hasWS && wsID != "" {
		args = append(args, "--workspace", wsID)
	}
	if selection != nil {
		data, err := json.Marshal(selection)
		if err != nil || len(data) > 4096 {
			return errors.New("invalid reviewed Codex model selection")
		}
		args = append(args, "--env", "AGENT_HARBOR_BRIDGE_SELECTION="+base64.RawURLEncoding.EncodeToString(data))
	}
	_, startCtx, cancelStart := paneStartupContext(s, paneLaunchConfirmationTimeout)
	defer cancelStart()
	resultPath, resultArgs, err := preparePaneLaunchResult(startCtx, recovery, harborStatusLineSelected(s))
	if err != nil {
		return err
	}
	if resultPath != "" {
		defer removePaneLaunchResult(resultPath)
	}
	args = append(args, resultArgs...)
	if resultPath == "" {
		args = append(args, "--focus")
	}
	opened, err := openHerdrSessionPane(startCtx, s, managedHerdrCLI{Binary: herdr, Env: os.Environ()}, resultPath, args...)
	if err != nil {
		closeCreatedWorkspaceOnFailure(os.Getenv("HERDR_SOCKET_PATH"), wsID, placeholderTabID)
		return err
	}
	if opened.TabID == "" {
		return errors.New("Herdr did not return the new session tab")
	}
	closeWorkspacePlaceholderTab(os.Getenv("HERDR_SOCKET_PATH"), placeholderTabID, opened.TabID)
	if resultPath != "" {
		if err := awaitPaneLaunch(startCtx, resultPath); err != nil {
			return err
		}
	}
	// The returned tab belongs to this just-opened plugin pane.
	if err := exec.Command(herdr, "tab", "rename", opened.TabID, herdrTabLabel(s.Name)).Run(); err != nil {
		return errors.New("session opened, but its tab name could not be set")
	}
	if opened.PaneID != "" {
		if err := exec.Command(herdr, "pane", "rename", opened.PaneID, s.Name).Run(); err != nil {
			return errors.New("session opened, but its pane name could not be set")
		}
	}
	return schedulePopupTabFocus(opened.TabID)
}

func schedulePopupTabFocus(tabID string) error {
	bin, err := resolvedExecutable()
	if err != nil {
		return err
	}
	helper := exec.Command(bin, "_focus", strconv.Itoa(os.Getpid()), tabID)
	helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := helper.Start(); err != nil {
		return fmt.Errorf("session opened but could not focus its tab: %w", err)
	}
	return helper.Process.Release()
}

// Herdr restores the old client focus when a popup closes, so focus the new tab
// only after the picker process has exited.
func focusAfterPopup(args []string) error {
	if len(args) == 5 {
		return waitForPopupExit(args[0], func() error {
			return focusVerifiedPane(args[1], args[2], args[3], args[4])
		})
	}
	if len(args) != 2 {
		return errors.New("invalid focus request")
	}
	return waitForPopupExit(args[0], func() error {
		herdr := os.Getenv("HERDR_BIN_PATH")
		if herdr == "" || os.Getenv("HERDR_SOCKET_PATH") == "" {
			return errors.New("managed Herdr context is missing")
		}
		if err := validateHerdrBinPath(herdr); err != nil {
			return err
		}
		return exec.Command(herdr, "tab", "focus", args[1]).Run()
	})
}

func waitForPopupExit(parent string, focus func() error) error {
	pid, err := strconv.Atoi(parent)
	if err != nil || pid <= 1 {
		return errors.New("invalid picker process")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return focus()
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("picker did not close")
}

func focusPaneAfterPopup(socket, identity, pane, terminal string) error {
	bin, err := resolvedExecutable()
	if err != nil {
		return err
	}
	helper := exec.Command(bin, "_focus", strconv.Itoa(os.Getpid()), socket, identity, pane, terminal)
	helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := helper.Start(); err != nil {
		return err
	}
	return helper.Process.Release()
}

func focusVerifiedPane(socket, identity, pane, terminal string) error {
	root, err := bridgeHome()
	if err != nil || !managedSocket(root, socket) || socketIdentity(socket) != identity {
		return errors.New("workspace changed before focus")
	}
	var result struct {
		Pane struct {
			ID       string `json:"pane_id"`
			Terminal string `json:"terminal_id"`
		} `json:"pane"`
	}
	params := map[string]any{"pane_id": pane}
	if err := agentRPC(socket, "pane.get", params, &result); err != nil || result.Pane.ID != pane || terminal == "" || result.Pane.Terminal != terminal || socketIdentity(socket) != identity {
		return errors.New("pane changed before focus")
	}
	return agentRPC(socket, "pane.focus", params, &map[string]any{})
}

var errManagedStop = errors.New("session stopped by Harbor")

func herdrPane() (err error) {
	recoveryPath := recoveryHandshakePath()
	startPath := launchHandshakePath("AGENT_HARBOR_BRIDGE_START_RESULT", "pane-start-result-")
	if confirmation, confirmationErr := paneLaunchConfirmationFromEnv(); confirmationErr != nil {
		return confirmationErr
	} else if confirmation.path != "" {
		defer func() {
			if err != nil && confirmation.report(err) == nil && recoveryPath != "" {
				err = nil
			}
		}()
	} else if recoveryPath != "" {
		defer func() {
			if err != nil && reportRecoveryLaunch(recoveryPath, err) == nil {
				err = nil
			}
		}()
	} else if startPath != "" {
		defer func() {
			if err != nil {
				_ = reportRecoveryLaunch(startPath, err)
			}
		}()
	}
	id, action := os.Getenv("AGENT_HARBOR_BRIDGE_SESSION"), os.Getenv("AGENT_HARBOR_BRIDGE_ACTION")
	if action != "new" && action != "resume" && action != "query" {
		return errors.New("invalid pane action")
	}
	s, err := getSession(id)
	if err != nil {
		return err
	}
	// Release the staged credential before session validation or preflight.
	gatewayKey, err := takeClaudeMagpieKey(s, os.Getenv(claudeMagpieHandoffEnv))
	if err != nil {
		return err
	}
	if os.Getenv("AGENT_HARBOR_BRIDGE_EXPECTED") != sessionStamp(s) {
		if recoveryHandshakePath() != "" {
			return errRecoveryStale
		}
		return errors.New("session changed; open the menu and review it again")
	}
	fmt.Printf("Agent Harbor session %s\n\n", s.ID)
	var selection *codexSelection
	if encoded := os.Getenv("AGENT_HARBOR_BRIDGE_SELECTION"); encoded != "" {
		data, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil || len(data) > 4096 {
			return errors.New("invalid reviewed Codex model selection")
		}
		var value codexSelection
		if json.Unmarshal(data, &value) != nil {
			return errors.New("invalid reviewed Codex model selection")
		}
		selection = &value
	}
	approval := sessionApproval{Session: s, MagpieSelection: selection, Confirmed: true, claudeGatewayKey: gatewayKey}
	if action == "query" {
		approval.DevelopmentQuery = true
		approval.QueryUncertaintyAccepted = true
		approval.OverrideReason = os.Getenv("AGENT_HARBOR_BRIDGE_OVERRIDE")
		err = appService.Resume(approval)
	} else if action == "resume" {
		err = appService.Resume(approval)
	} else {
		err = appService.Start(approval)
	}
	if errors.Is(err, errManagedStop) {
		return nil
	}
	if err == nil && action == "new" {
		current, readErr := getSession(s.ID)
		if readErr != nil {
			return readErr
		}
		if current.CLI == "codex" && current.CodexSessionID == "" {
			_, _ = readChoice(bufio.NewReader(os.Stdin), "Press Enter after reading the recovery instructions: ")
		}
	}
	return err
}

func interactiveResult(err error) error {
	if err == nil {
		return nil
	}
	fmt.Fprintf(os.Stderr, "\n\033[1;31mError\033[0m\n  %v\n\nRecovery\n  %s\n\n", err, errorRecoveryHint(err))
	_, _ = readChoice(bufio.NewReader(os.Stdin), "Press Enter to close: ")
	return nil
}
