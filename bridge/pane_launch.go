package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
)

type paneLaunchOptions struct {
	Placement   string
	Direction   string
	TargetPane  string
	NoFocus     bool
	Wait        bool
	WaitTimeout time.Duration
}

type paneLaunchResult struct {
	OperationID      string             `json:"operation_id,omitempty"`
	PaneID           string             `json:"pane_id"`
	TabID            string             `json:"tab_id"`
	TerminalID       string             `json:"terminal_id,omitempty"`
	HerdrBin         string             `json:"herdr_bin,omitempty"`
	Ready            bool               `json:"ready"`
	AgentStatus      string             `json:"agent_status,omitempty"`
	InteractiveReady bool               `json:"interactive_ready"`
	Warning          string             `json:"warning,omitempty"`
	Evidence         *paneReadyEvidence `json:"evidence,omitempty"`
	initialLabels    *paneManualLabels
}

type paneManualLabels struct {
	Label          string  `json:"label"`
	TabCustomLabel *string `json:"tab_custom_label"`
}

type managedHerdrCLI struct {
	Binary     string
	Env        []string
	Socket     string
	Wrapper    string
	gatewayKey string
}

func normalizePaneLaunchOptions(opts paneLaunchOptions) (paneLaunchOptions, error) {
	opts.Placement = strings.TrimSpace(opts.Placement)
	opts.Direction = strings.TrimSpace(opts.Direction)
	opts.TargetPane = strings.TrimSpace(opts.TargetPane)
	if opts.Placement == "" {
		if opts.Direction != "" || opts.TargetPane != "" {
			opts.Placement = "split"
		} else {
			opts.Placement = "tab"
		}
	}
	switch opts.Placement {
	case "tab":
		if opts.Direction != "" {
			return opts, errors.New("--direction is only supported with --placement split")
		}
		if opts.TargetPane != "" {
			return opts, errors.New("--target-pane is only supported with --placement split")
		}
	case "split":
		if opts.Direction == "" {
			opts.Direction = "right"
		}
		if opts.Direction != "right" && opts.Direction != "down" {
			return opts, errors.New("invalid --direction; choose right or down")
		}
		if strings.ContainsAny(opts.TargetPane, " \t\r\n\x00") {
			return opts, errors.New("invalid --target-pane")
		}
	default:
		return opts, errors.New("invalid --placement; choose tab or split")
	}
	if opts.WaitTimeout == 0 {
		opts.WaitTimeout = 30 * time.Second
	}
	if opts.WaitTimeout < time.Second || opts.WaitTimeout > 300*time.Second {
		return opts, errors.New("invalid --wait-timeout; choose between 1s and 300s")
	}
	return opts, nil
}

func resolveManagedHerdrCLI() (managedHerdrCLI, error) {
	return resolveManagedHerdrCLIContext(context.Background())
}

func resolveManagedHerdrCLIContext(ctx context.Context) (managedHerdrCLI, error) {
	root, err := bridgeHome()
	if err != nil {
		return managedHerdrCLI{}, err
	}
	socket, _, err := sessionDiscoverySocket(ctx)
	if err != nil {
		return managedHerdrCLI{}, err
	}
	if socket == "" || !managedSocket(root, socket) {
		return managedHerdrCLI{}, errors.New("managed Herdr workspace is not running; open Harbor first with 'ah'")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, _, err := herdrAgentSnapshotOnSocket(ctx, socket); err != nil {
		return managedHerdrCLI{}, errors.New("managed Herdr workspace is unreachable; open Harbor first with 'ah'")
	}

	var binary string
	var env []string
	if herdr := os.Getenv("HERDR_BIN_PATH"); herdr != "" && os.Getenv("HERDR_SOCKET_PATH") == socket {
		if err := validateHerdrBinPath(herdr); err != nil {
			return managedHerdrCLI{}, err
		}
		binary = herdr
		env = append([]string(nil), os.Environ()...)
	} else {
		managedEnv, _, err := managedEnvironment(root)
		if err != nil {
			return managedHerdrCLI{}, err
		}
		cmd := herdrCommand(managedEnv)
		resolved, err := exec.LookPath(cmd.Path)
		if err != nil {
			return managedHerdrCLI{}, fmt.Errorf("managed Herdr executable not found: %w", err)
		}
		binary = resolved
		env = replaceEnvironment(managedEnv, map[string]*string{"HERDR_SOCKET_PATH": &socket})
	}

	wrapper := filepath.Join(root, "herdr", "bin", "herdr")
	if info, err := os.Stat(wrapper); err != nil || info.IsDir() || info.Mode()&0100 == 0 {
		wrapper = ""
	}
	return managedHerdrCLI{Binary: binary, Env: env, Socket: socket, Wrapper: wrapper}, nil
}

func runManagedHerdr(cli managedHerdrCLI, args ...string) ([]byte, error) {
	return runManagedHerdrContext(context.Background(), cli, args...)
}

func runManagedHerdrContext(ctx context.Context, cli managedHerdrCLI, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, cli.Binary, args...)
	cmd.Env = cli.Env
	return cmd.Output()
}

func requestHerdrSessionPane(ctx context.Context, s session, cli managedHerdrCLI, args ...string) (_ []byte, err error) {
	var stagedPath string
	if claudeMagpieSession(s) {
		sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		ctx = sigCtx

		var id string
		id, stagedPath, err = stageClaudeMagpieKeyFor(s, cli.gatewayKey)
		if err != nil {
			return nil, err
		}
		if stagedPath != "" {
			defer func() {
				if err != nil {
					if removeErr := os.Remove(stagedPath); removeErr != nil && !os.IsNotExist(removeErr) {
						err = errors.Join(err, fmt.Errorf("could not remove the staged Claude Magpie gateway key: %w", removeErr))
					}
				}
			}()
		}
		cli.Env = replaceEnvironment(cli.Env, map[string]*string{claudeMagpieKeyEnv: nil, claudeMagpieHandoffEnv: nil})
		args = append(args, "--env", claudeMagpieHandoffEnv+"="+id)
	}
	out, err := runManagedHerdrContext(ctx, cli, args...)
	if cancelErr := ctx.Err(); cancelErr != nil {
		return nil, cancelErr
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return nil, fmt.Errorf("could not open the Herdr session pane: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("could not open the Herdr session pane: %w", err)
	}
	if err := awaitClaudeMagpieKeyConsumed(ctx, stagedPath, claudeMagpieHandoffWait); err != nil {
		return nil, err
	}
	return out, nil
}

func openHerdrSessionPane(ctx context.Context, s session, cli managedHerdrCLI, resultPath string, args ...string) (paneLaunchResult, error) {
	out, err := requestHerdrSessionPane(ctx, s, cli, args...)
	if err != nil {
		if _, confirmed := ctx.Deadline(); confirmed && resultPath != "" {
			// Atomically cancel an empty request or honor a receipt that already won.
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			receipt, receiptErr := awaitPaneLaunchReceipt(cancelled, resultPath)
			if receiptErr == nil {
				return paneLaunchResult{PaneID: receipt.PaneID, TabID: receipt.TabID}, receipt.err()
			}
			return paneLaunchResult{}, errors.Join(err, receiptErr)
		}
		return paneLaunchResult{}, err
	}
	var opened struct {
		Result struct {
			PluginPane struct {
				Pane struct {
					paneLaunchResult
					paneManualLabels
				} `json:"pane"`
			} `json:"plugin_pane"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &opened) != nil || opened.Result.PluginPane.Pane.TabID == "" {
		return paneLaunchResult{}, errors.New("Herdr did not return the new session pane")
	}
	pane := opened.Result.PluginPane.Pane
	if pane.TabCustomLabel != nil {
		pane.paneLaunchResult.initialLabels = &pane.paneManualLabels
	}
	return pane.paneLaunchResult, nil
}

func prepareCLIRecovery(d *sessionDraft, herdrBin, recoverySetup string, jsonOutput bool) error {
	if (d.Client != "codex" && d.Client != agyClient && d.Client != claudeClient) || d.Profile == nil {
		if recoverySetup != "" {
			return errors.New("--recovery-setup is only supported for codex, agy and claude")
		}
		return nil
	}
	switch recoverySetup {
	case "":
	case "prepare":
		d.RecoveryChoice = "yes"
	case "skip":
		d.RecoveryChoice = "skip"
		return nil
	default:
		return errors.New("invalid --recovery-setup; choose prepare or skip")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	release, err := acquireProfileClient(ctx, *d.Profile)
	if err != nil {
		return err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	env, err := appService.ResolveProfileClient(profileClientRequest{Binding: *d.Profile})
	if err != nil {
		return err
	}
	s := session{CLI: d.Client, Mode: d.Connection, Profile: d.Profile, WorkingDirectory: d.Directory}
	switch d.Client {
	case "codex":
		err = prepareCodexRecoveryChoice(s, env, herdrBin, env.Environment, d.RecoveryChoice, nil, io.Discard)
		if errors.Is(err, errRecoveryChoice) {
			return errors.New("this Profile requires explicit recovery hook setup; pass --recovery-setup prepare or --recovery-setup skip")
		}
		return err
	case agyClient:
		err = prepareAGYRecovery(s, env, herdrBin, env.Environment, d.RecoveryChoice, nil, io.Discard)
		if errors.Is(err, errRecoveryChoice) {
			return errors.New("Antigravity CLI requires explicit recovery hook setup; pass --recovery-setup prepare or --recovery-setup skip")
		}
		return err
	}
	err = prepareClaudeRecovery(s, env, herdrBin, env.Environment, d.RecoveryChoice, nil, io.Discard)
	if !errors.Is(err, errRecoveryChoice) {
		return err
	}
	if jsonOutput || !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return fmt.Errorf("Claude Code requires explicit recovery hook setup; pass --recovery-setup prepare or --recovery-setup skip: %w", err)
	}
	release()
	release = nil
	fmt.Fprintln(os.Stderr, claudeSetupDisclosure)
	fmt.Fprint(os.Stderr, "Type yes to prepare recovery, skip to open without automatic recovery, or Enter to cancel: ")
	reply, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.TrimSpace(reply) {
	case "skip":
		d.RecoveryChoice = "skip"
		return nil
	case "yes":
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		release, err = acquireProfileClient(ctx, *d.Profile)
		if err != nil {
			return err
		}
		env, err = appService.ResolveProfileClient(profileClientRequest{Binding: *d.Profile})
		if err != nil {
			return err
		}
		d.RecoveryChoice = "yes"
		return prepareClaudeRecovery(s, env, herdrBin, env.Environment, d.RecoveryChoice, nil, os.Stderr)
	default:
		return errors.New("recovery setup cancelled; no session was created")
	}
}

func resolveDefaultMagpieInstance(b *profileBinding, client string) (string, error) {
	if b != nil {
		p, _, err := resolveProfileRecord(*b)
		if err != nil {
			return "", err
		}
		if p.DefaultInstanceID != "" {
			return p.DefaultInstanceID, nil
		}
	}
	registry, err := loadMagpieRegistry()
	if err != nil {
		return "", err
	}
	if registry.Default != "" {
		return registry.Default, nil
	}
	if len(registry.Instances) == 1 {
		if client == claudeClient {
			return registry.Instances[0].ID, nil
		}
		probe := probeGateway(registry.Instances[0].Address)
		if probe.State == gatewayVerified {
			return registry.Instances[0].ID, nil
		}
		return "", fmt.Errorf("Magpie instance %q is %s; start or verify it first", registry.Instances[0].ID, probe.State)
	}
	if len(registry.Instances) == 0 {
		return "", errors.New("no Magpie instance is recorded; start one with 'ah magpie start' or bind one with 'ah magpie bind'")
	}
	return "", errors.New("multiple Magpie instances exist with no default selected; run 'ah magpie status --json' and pass --instance ID")
}

func preparePaneLaunchResult(ctx context.Context, recovery *recoveryApproval, needStart bool) (string, []string, error) {
	if recovery == nil && !needStart {
		return "", nil, nil
	}
	prefix, variable := "pane-start-result-", "AGENT_HARBOR_BRIDGE_START_RESULT="
	if recovery != nil {
		prefix, variable = "recovery-result-", "AGENT_HARBOR_BRIDGE_RECOVERY_RESULT="
	}
	root, err := bridgeHome()
	if err != nil {
		return "", nil, err
	}
	var path string
	var args []string
	if deadline, ok := ctx.Deadline(); ok {
		dir, err := os.MkdirTemp(root, prefix)
		if err != nil {
			return "", nil, err
		}
		path = filepath.Join(dir, "result.json")
		args = append(args, "--env", paneLaunchDeadlineEnv+"="+deadline.Format(time.RFC3339Nano))
	} else {
		file, err := os.CreateTemp(root, prefix)
		if err != nil {
			return "", nil, err
		}
		path = file.Name()
		if err := file.Close(); err != nil {
			os.Remove(path)
			return "", nil, err
		}
	}
	args = append(args, "--env", variable+path)
	if recovery != nil {
		args = append(args, "--env", "AGENT_HARBOR_BRIDGE_RECOVERY_FINGERPRINT="+recovery.Fingerprint)
	}
	return path, args, nil
}

func paneStartupContext(s session, timeout time.Duration) (context.Context, context.Context, func()) {
	return paneStartupContextFrom(context.Background(), s, timeout)
}

func paneStartupContextFrom(ctx context.Context, s session, timeout time.Duration) (context.Context, context.Context, func()) {
	if !harborStatusLineSelected(s) {
		return ctx, ctx, func() {}
	}
	signalCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	startCtx, cancel := context.WithTimeout(signalCtx, timeout)
	return signalCtx, startCtx, func() {
		cancel()
		stop()
	}
}

func removePaneLaunchResult(path string) {
	if filepath.Base(path) != "result.json" {
		_ = os.Remove(path)
		return
	}
	dir := filepath.Dir(path)
	closed := dir + ".closed"
	if os.Rename(dir, closed) == nil {
		_ = os.Remove(filepath.Join(closed, "result.json"))
		_ = os.Remove(closed)
	}
}

func readPaneStartError(path string) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return ""
	}
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return ""
	}
	return strings.TrimSpace(payload.Error)
}

func openManagedSessionPane(s session, cli managedHerdrCLI, opts paneLaunchOptions) (paneLaunchResult, error) {
	return openManagedSessionPaneWithAction(s, cli, opts, newConversation, "", nil, nil)
}

func openManagedSessionPaneWithAction(s session, cli managedHerdrCLI, opts paneLaunchOptions, action launchKind, override string, selection *codexSelection, recovery *recoveryApproval) (paneLaunchResult, error) {
	if _, workspace := appService.(workspaceAppService); workspace {
		return submitWorkspacePaneLaunch(s, cli, opts, action, override, selection, recovery)
	}
	return openManagedSessionPaneFrom(context.Background(), s, cli, opts, action, override, selection, recovery, "", nil)
}

func openManagedSessionPaneFrom(ctx context.Context, s session, cli managedHerdrCLI, opts paneLaunchOptions, action launchKind, override string, selection *codexSelection, recovery *recoveryApproval, operation string, afterOpen func(paneLaunchResult)) (paneLaunchResult, error) {
	if operation == "" {
		if err := checkCodexPaneWait(ctx, s, action, opts); err != nil {
			return paneLaunchResult{}, err
		}
	}
	if err := waitForLaunchStateFrom(ctx, s); err != nil {
		return paneLaunchResult{}, err
	}
	checkKind := action
	if action == launchKind("query") {
		checkKind = resumeConversation
	}
	if err := checkSessionSelection(s, checkKind, override, selection, cli.gatewayKey); err != nil {
		return paneLaunchResult{}, err
	}
	entrypoint := "codex"
	if candidateNeutral(s) {
		entrypoint = "session"
	}
	args := []string{
		"plugin", "pane", "open",
		"--plugin", "agent-harbor.bridge",
		"--entrypoint", entrypoint,
		"--placement", opts.Placement,
		"--cwd", s.WorkingDirectory,
		"--env", "AGENT_HARBOR_BRIDGE_SESSION=" + s.ID,
		"--env", "AGENT_HARBOR_BRIDGE_ACTION=" + string(action),
		"--env", "AGENT_HARBOR_BRIDGE_EXPECTED=" + sessionStamp(s),
		"--env", "AGENT_HARBOR_BRIDGE_OVERRIDE=" + override,
	}
	if s.CLI == "codex" {
		thread := codexResumeThread(s, action)
		args = append(args, "--env", codexProgramThreadEnv+"="+thread)
		if opts.Wait && thread != "" {
			args = append(args, "--env", codexPaneWaitProofEnv+"=1")
		}
	}
	if operation != "" {
		args = append(args, "--env", workspacePaneLaunchEnv+"="+operation)
	}
	if selection != nil {
		data, err := json.Marshal(selection)
		if err != nil || len(data) > 4096 {
			return paneLaunchResult{}, errors.New("invalid reviewed Codex model selection")
		}
		args = append(args, "--env", "AGENT_HARBOR_BRIDGE_SELECTION="+base64.RawURLEncoding.EncodeToString(data))
	}
	timeout := paneLaunchConfirmationTimeout
	if opts.Wait && opts.WaitTimeout > 0 {
		timeout = min(timeout, opts.WaitTimeout)
	}
	signalCtx, startCtx, cancelStart := paneStartupContextFrom(ctx, s, timeout)
	if operation != "" && !harborStatusLineSelected(s) {
		startCtx, cancelStart = context.WithTimeout(signalCtx, timeout)
	}
	defer cancelStart()
	resultPath, resultArgs, err := preparePaneLaunchResult(startCtx, recovery, operation != "" || opts.Wait || harborStatusLineSelected(s))
	if err != nil {
		return paneLaunchResult{}, err
	}
	if resultPath != "" {
		defer removePaneLaunchResult(resultPath)
	}
	args = append(args, resultArgs...)
	var createdWSID, placeholderTabID string
	if opts.Placement == "tab" {
		if wsID, tabID, hasWS := resolveOrCreateSessionWorkspace(cli.Socket, s.WorkingDirectory); hasWS && wsID != "" {
			args = append(args, "--workspace", wsID)
			if tabID != "" {
				createdWSID = wsID
				placeholderTabID = tabID
			}
		}
	}
	if opts.Placement == "split" {
		args = append(args, "--direction", opts.Direction)
		target := opts.TargetPane
		if target == "" && operation == "" && os.Getenv("HERDR_PANE_ID") != "" && os.Getenv("HERDR_SOCKET_PATH") == cli.Socket {
			target = os.Getenv("HERDR_PANE_ID")
		}
		if target != "" {
			args = append(args, "--target-pane", target)
		}
	}
	if opts.NoFocus {
		args = append(args, "--no-focus")
	} else {
		args = append(args, "--focus")
	}
	opened, err := openHerdrSessionPane(startCtx, s, cli, resultPath, args...)
	if err != nil {
		closeCreatedWorkspaceOnFailure(cli.Socket, createdWSID, placeholderTabID)
		return paneLaunchResult{}, err
	}
	if opened.PaneID == "" || opened.TabID == "" {
		return paneLaunchResult{}, errors.New("Herdr did not return the new session pane")
	}
	paneID, tabID := opened.PaneID, opened.TabID
	opened.HerdrBin = cli.Wrapper
	if afterOpen != nil {
		afterOpen(opened)
	}
	if opts.Placement == "tab" {
		closeWorkspacePlaceholderTab(cli.Socket, placeholderTabID, tabID)
	}
	if operation != "" || recovery != nil || harborStatusLineSelected(s) {
		if err := awaitPaneLaunch(startCtx, resultPath); err != nil {
			return paneLaunchResult{}, err
		}
	}
	if operation != "" {
		return opened, nil
	}
	if opts.Placement == "tab" {
		if _, err := runManagedHerdr(cli, "tab", "rename", tabID, herdrTabLabel(s.Name)); err != nil {
			return paneLaunchResult{}, errors.New("session opened, but its tab name could not be set")
		}
	}
	if _, err := runManagedHerdr(cli, "pane", "rename", paneID, s.Name); err != nil {
		return paneLaunchResult{}, errors.New("session opened, but its pane name could not be set")
	}
	res := paneLaunchResult{
		PaneID:   paneID,
		TabID:    tabID,
		HerdrBin: cli.Wrapper,
	}
	if !opts.Wait {
		return res, nil
	}
	ctx, cancel := context.WithTimeout(signalCtx, opts.WaitTimeout)
	defer cancel()
	readyRes, err := waitForOpenedPaneReady(ctx, cli.Socket, s.ID, opened, s.CLI, resultPath, paneResumeTarget(s, action))
	if err != nil {
		return res, err
	}
	res.Ready = readyRes.Ready
	res.AgentStatus = readyRes.AgentStatus
	res.InteractiveReady = readyRes.InteractiveReady
	res.Warning = readyRes.Warning
	res.Evidence = readyRes.Evidence
	return res, nil
}

func prepareManagedPaneResume(sessionID string, cli managedHerdrCLI, reviewedSession *session, reviewedSelection *codexSelection, reviewedFingerprint string) (session, *codexSelection, *recoveryApproval, error) {
	return prepareManagedPaneResumeContext(context.Background(), sessionID, cli, reviewedSession, reviewedSelection, reviewedFingerprint)
}

func prepareManagedPaneResumeContext(ctx context.Context, sessionID string, cli managedHerdrCLI, reviewedSession *session, reviewedSelection *codexSelection, reviewedFingerprint string) (session, *codexSelection, *recoveryApproval, error) {
	deadline := time.Now().Add(launchStateRetryWindow)
	var view sessionView
	var err error
	for {
		if _, fixedSocket := ctx.Value(workspaceSessionRuntimeKey{}).(workspaceSessionRuntime); fixedSocket {
			view, err = workspaceSessionActionView(ctx, sessionID)
		} else {
			view, err = appService.GetContext(ctx, sessionID)
		}
		if err != nil {
			return session{}, nil, nil, err
		}
		if view.Runtime.Presence == "observed" && !processGroupActive(view.ProcessGroup) && view.LastExitAt != nil && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		break
	}
	if view.External {
		return session{}, nil, nil, errors.New("external sessions cannot be resumed by Harbor")
	}
	if reviewedSession != nil && !sameSession(view.session, *reviewedSession) {
		return session{}, nil, nil, errRecoveryStale
	}
	if view.Archived {
		return session{}, nil, nil, errors.New("session is archived; unarchive it before starting or resuming")
	}
	if !view.Started {
		return session{}, nil, nil, errors.New("session has not been started yet; start it before resuming")
	}
	if view.Running || view.Runtime.Presence == "observed" || processGroupActive(view.ProcessGroup) || sessionLaunchPending(view.session) {
		if view.HerdrPane != "" {
			return session{}, nil, nil, fmt.Errorf("session is still running or closing in pane %s; focus it or stop it before resuming", view.HerdrPane)
		}
		return session{}, nil, nil, errors.New("a previous session process is still running or closing")
	}
	s := view.session
	if s.CLI == claudeClient {
		if err := validateProfileLaunch(s); err != nil {
			return session{}, nil, nil, err
		}
	}
	if s.Profile == nil {
		return session{}, nil, nil, errors.New("legacy session requires explicit review of its original Profile binding before recovery")
	}
	if recoveryConflict(s) {
		return session{}, nil, nil, errors.New("session has a conversation conflict; review and select the intended conversation interactively in Harbor")
	}
	candidates, err := recoveryCandidates(s)
	if err != nil {
		return session{}, nil, nil, err
	}
	if len(candidates) != 1 {
		return session{}, nil, nil, errors.New("session requires interactive recovery target selection in Harbor")
	}
	if err := queryReferenceCheck(s); err != nil {
		return session{}, nil, nil, err
	}
	pane, err := inspectRecoveryEnd(view, appService.PreviousPane)
	if err != nil {
		return session{}, nil, nil, err
	}
	if s.CLI == "codex" || s.CLI == agyClient || s.CLI == claudeClient {
		environment, err := sessionClientEnvironment(s)
		if err != nil {
			return session{}, nil, nil, err
		}
		if s.CLI == agyClient {
			if err := checkAGYEnvironment(s, environment); err != nil {
				return session{}, nil, nil, err
			}
		}
		if s.CLI == claudeClient {
			if err := checkClaudeRecovery(s, environment, cli.Binary, environment.Environment); err != nil {
				return session{}, nil, nil, err
			}
		} else if err := checkEnterRecoveryIntegrationWithHerdr(s, environment, environment.Environment, cli.Binary); err != nil {
			return session{}, nil, nil, err
		}
	}
	fingerprint, err := recoveryConnectionFingerprint(s)
	if err != nil {
		return session{}, nil, nil, err
	}
	if reviewedFingerprint != "" && fingerprint != reviewedFingerprint {
		return session{}, nil, nil, errRecoveryStale
	}
	if s.CLI == claudeClient && reviewedFingerprint == "" {
		changed, err := (harborService{}).ClaudeRecoveryConnectionChanged(s)
		if err != nil {
			return session{}, nil, nil, err
		}
		if changed {
			return session{}, nil, nil, errors.New("Claude connection settings changed; resume interactively to review the current connection")
		}
	}
	selection := reviewedSelection
	if selection == nil && s.Mode == "magpie" && s.CLI == "codex" && !joinedCodex(s) {
		last, err := appService.CodexSelection(context.Background(), s)
		if err != nil {
			return session{}, nil, nil, fmt.Errorf("cannot verify saved Codex model selection for non-interactive recovery: %w", err)
		}
		selection = &last
	}
	if err := verifyCodexSelection(context.Background(), s, selection); err != nil {
		return session{}, nil, nil, err
	}
	if err := checkSessionSelection(s, resumeConversation, "", selection, ""); err != nil {
		return session{}, nil, nil, err
	}
	plan, err := queryResume(s)
	if err != nil {
		return session{}, nil, nil, err
	}
	if err := checkEnterRecoveryPlan(s, plan); err != nil {
		return session{}, nil, nil, err
	}
	recovery := &recoveryApproval{
		Target:      candidates[0].Reference,
		Shell:       pane,
		Fingerprint: fingerprint,
	}
	approved, err := (harborService{}).approveEnterRecoveryContext(ctx, sessionApproval{
		Session:                  s,
		MagpieSelection:          selection,
		Observation:              &view.Runtime,
		Recovery:                 recovery,
		Confirmed:                true,
		DevelopmentQuery:         true,
		QueryUncertaintyAccepted: true,
	})
	if err != nil {
		return session{}, nil, nil, err
	}
	return approved, selection, recovery, nil
}

func waitForOpenedPaneReady(ctx context.Context, socket, sessionID string, opened paneLaunchResult, client, startResultPath, thread string) (paneLaunchResult, error) {
	var result paneLaunchResult
	paneID := opened.PaneID
	if message := readPaneStartError(startResultPath); message != "" {
		return result, errors.New(message)
	}
	instance := socketIdentity(socket)
	reviewedClaude := client == claudeClient && thread != ""
	var firstToken string
	current := func() (session, error) {
		if message := readPaneStartError(startResultPath); message != "" {
			return session{}, errors.New(message)
		}
		run, err := getSession(sessionID)
		if client != "codex" && !reviewedClaude {
			return run, nil
		}
		if reviewedClaude && err == nil {
			if firstToken == "" {
				firstToken = run.RunToken
			}
			if firstToken == "" || run.RunToken != firstToken {
				err = errLaunchSessionChanged
			}
		}
		if err == nil && (run.HerdrPane != paneID || run.HerdrSocketIdentity != instance || run.ProcessGroup <= 1 || !processGroupActive(run.ProcessGroup)) {
			err = errLaunchSessionChanged
		}
		return run, err
	}
	err := observePaneReadiness(ctx, socket, instance, client, thread, opened, current, func(pane paneLaunchResult, observed paneReadySnapshot) (bool, error) {
		if reviewedClaude {
			run, err := current()
			if err != nil {
				return false, err
			}
			checked, err := readPaneReadySnapshot(ctx, socket, paneID)
			if err != nil {
				return false, err
			}
			status, err := claudeResumeStatus(ctx, socket, instance, run, pane, checked, thread)
			if err != nil || status != pane.AgentStatus || checked.Revision != observed.Revision {
				return false, err
			}
			if pane.Ready {
				pane.Evidence = &paneReadyEvidence{RunToken: run.RunToken, SocketIdentity: instance, Revision: checked.Revision, Profile: *run.Profile, ConversationID: thread}
			}
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		result = pane
		return true, nil
	})
	if err != nil {
		if client == "codex" && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = errors.New("timed out without trusted Codex OSC 7501 readiness evidence")
		}
		if reviewedClaude && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = errors.New("timed out waiting for Claude to confirm the reviewed conversation in this run")
		}
		return result, fmt.Errorf("waiting for %s in pane %s (session %s): %w", client, paneID, sessionID, err)
	}
	return result, nil
}
