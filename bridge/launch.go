package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func launch(s session, kind launchKind) error { return launchReviewed(s, kind, "") }

func launchReviewed(s session, kind launchKind, overrideReason string) error {
	return launchWithPlan(s, kind, overrideReason, nil)
}
func launchWithPlan(s session, kind launchKind, overrideReason string, query *resumeCommandPlan) error {
	return launchWithSelection(s, kind, overrideReason, query, nil, "")
}
func launchWithSelection(s session, kind launchKind, overrideReason string, query *resumeCommandPlan, selection *codexSelection, gatewayKey string) error {
	return launchSession(s, kind, overrideReason, query, selection, gatewayKey, false)
}
func launchSession(s session, kind launchKind, overrideReason string, query *resumeCommandPlan, selection *codexSelection, gatewayKey string, workspace bool) error {
	resultPath := recoveryHandshakePath()
	operation := os.Getenv(workspacePaneLaunchEnv)
	if operation != "" && !validID(operation) {
		return errors.New("invalid workspace launch reservation")
	}
	var confirmation paneLaunchConfirmation
	if operation != "" || harborStatusLineSelected(s) {
		var err error
		confirmation, err = paneLaunchConfirmationFromEnv()
		if err != nil {
			return err
		}
		if err := confirmation.check(); err != nil {
			return err
		}
	}
	var releaseProfile func()
	if s.Profile != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		releaseProfile, err = acquireProfileClient(ctx, *s.Profile)
		if err != nil {
			return err
		}
		defer func() {
			if releaseProfile != nil {
				releaseProfile()
			}
		}()
	}
	if kind == resumeConversation && query == nil {
		return errors.New("replacement recovery requires explicit upstream query; use resume --development-query")
	}
	if (resultPath != "" || s.CLI == agyClient || s.CLI == claudeClient) && query != nil {
		if err := checkEnterRecoveryPlan(s, query); err != nil {
			return err
		}
	}
	if kind == resumeConversation && s.Mode == "magpie" && s.CLI == "codex" && !joinedCodex(s) {
		if err := verifyCodexSelection(context.Background(), s, selection); err != nil {
			return err
		}
	}
	if err := checkSessionSelection(s, kind, overrideReason, selection, gatewayKey); err != nil {
		return err
	}
	if s.Profile == nil {
		return errors.New("legacy session requires explicit review of its original Profile environment before launch")
	}
	neutral := candidateNeutral(s)
	claudeMagpie := claudeMagpieSession(s)
	if s.Mode != "local" && (s.Mode != "magpie" || neutral && !claudeMagpie) {
		return errors.New("this session's CLI or connection mode is unavailable")
	}
	lock, err := lockSession(s.ID)
	if err != nil {
		return err
	}
	defer lock.Close()
	program := "codex"
	if neutral {
		if os.Getenv("HERDR_PLUGIN_ID") != "agent-harbor.bridge" || os.Getenv("HERDR_PLUGIN_ENTRYPOINT_ID") != "session" || os.Getenv("HERDR_PANE_ID") == "" {
			return errors.New("native client launch requires a managed Herdr session pane")
		}
		root, e := bridgeHome()
		if e != nil {
			return e
		}
		if !managedSocket(root, os.Getenv("HERDR_SOCKET_PATH")) {
			return errors.New("native client launch requires the managed workspace socket")
		}
		if s.CLI == claudeClient {
			program = claudeClient
		} else {
			var err error
			program, err = nativeClientProgram(s.CLI)
			if err != nil {
				return err
			}
		}
	}
	environment, err := sessionClientEnvironment(s)
	if err != nil {
		return err
	}
	args := []string{}
	if joinedCodex(s) {
		args = append(args, joinedCodexArgs(s, kind)...)
	} else if !neutral && s.Mode == "magpie" && s.CodexConnection == "api" {
		args = append(args, apiOnlyCodexArgs(s, kind)...)
	} else if s.Mode == "magpie" && !neutral {
		model := s.MagpieModel
		if kind == resumeConversation && selection != nil {
			model = selection.Model
		}
		base := strings.TrimRight(s.MagpieURL, "/")
		base = strings.TrimSuffix(base, "/v1") + "/v1"
		for _, setting := range []string{
			"model_provider=" + strconv.Quote("agent_harbor_magpie"),
			"model=" + strconv.Quote(model),
			"model_providers.agent_harbor_magpie.name=" + strconv.Quote("Magpie"),
			"model_providers.agent_harbor_magpie.base_url=" + strconv.Quote(base),
			"model_providers.agent_harbor_magpie.wire_api=" + strconv.Quote("responses"),
			"model_providers.agent_harbor_magpie.env_key=" + strconv.Quote("AGENT_HARBOR_MAGPIE_KEY"),
			"model_providers.agent_harbor_magpie.supports_websockets=false",
		} {
			args = append(args, "-c", setting)
		}
		if kind == resumeConversation && selection != nil && selection.Effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+strconv.Quote(selection.Effort))
		}
	}
	serverSettings := append([]string(nil), args...)
	if query != nil {
		args = append(args, query.Argv[1:]...)
	} else if kind == resumeConversation && neutral {
		return errors.New("native recovery requires explicit upstream query; use resume --development-query")
	}
	var binary string
	var releaseCLIUse func()
	if !neutral {
		native, releaseLock, resolveErr := resolveAndLockCodexBinary(environment.Environment)
		if resolveErr != nil {
			return resolveErr
		}
		binary = native
		releaseCLIUse = releaseLock
	} else {
		resolved, releaseLock, resolveErr := resolveAndLockNeutralCLIBinary(s.CLI, program, environment.Environment)
		if resolveErr != nil {
			return resolveErr
		}
		binary = resolved
		releaseCLIUse = releaseLock
	}
	defer releaseCLIUse()
	cmd := exec.Command(binary, args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = s.WorkingDirectory, os.Stdin, os.Stdout, os.Stderr
	cmd.Env = environment.Environment
	if s.CLI == "codex" && os.Getenv("HERDR_PANE_ID") != "" && os.Getenv("HERDR_PLUGIN_ID") == "agent-harbor.bridge" {
		cmd.Env = managedCodexTerminalEnvironment(cmd.Env)
	}
	if claudeMagpie {
		cmd.Env = claudeMagpieEnvironment(cmd.Env)
	}
	cmd.Env = profileProcessEnvironment(cmd.Env, s.Profile)
	if confirmation.path != "" {
		cmd.Env = replaceEnvironment(cmd.Env, map[string]*string{
			paneLaunchDeadlineEnv: nil, "AGENT_HARBOR_BRIDGE_START_RESULT": nil, "AGENT_HARBOR_BRIDGE_RECOVERY_RESULT": nil,
		})
	}
	if s.Profile != nil {
		policy := profilePolicyArguments(environment)
		cmd.Args = append(append([]string{cmd.Path}, policy...), cmd.Args[1:]...)
	}
	ownsAccountServer := codexUsesOwnedServer(s)
	remoteArgs := cmd.Args
	useRemoteProfile := false
	if s.CodexOptions != nil {
		options, err := codexOptionLaunchPlans(context.Background(), binary, environment, s, kind, serverSettings, *s.CodexOptions)
		if err != nil {
			return err
		}
		if options.localOnly {
			ownsAccountServer = false
		}
		useRemoteProfile = ownsAccountServer && options.remoteProfile
		queryLength := 0
		if query != nil {
			queryLength = len(query.Argv) - 1
		}
		at := len(cmd.Args) - queryLength
		remoteArgs = append(append(append([]string(nil), cmd.Args[:at]...), options.remote...), cmd.Args[at:]...)
		cmd.Args = append(append(append([]string(nil), cmd.Args[:at]...), options.local...), cmd.Args[at:]...)
		serverSettings = append(serverSettings, options.server...)
	}
	needsThreadProof := os.Getenv(codexPaneWaitProofEnv) == "1" && s.CLI == "codex"
	if needsThreadProof && !ownsAccountServer {
		return errCodexWaitThreadProof
	}
	if s.Profile != nil {
		serverSettings = append(serverSettings, profilePolicyArguments(environment)...)
	}
	cmd.Env = replaceEnvironment(cmd.Env, map[string]*string{"PWD": &s.WorkingDirectory})
	if os.Getenv("HERDR_PLUGIN_ID") == "agent-harbor.bridge" {
		root, err := bridgeHome()
		if err != nil {
			return err
		}
		wrapper := filepath.Join(root, "herdr", "bin", "herdr")
		path := filepath.Dir(wrapper) + string(os.PathListSeparator) + environmentValue(cmd.Env, "PATH")
		cmd.Env = replaceEnvironment(cmd.Env, map[string]*string{"HERDR_BIN": &wrapper, "PATH": &path})
	}
	if s.CLI == "codex" && s.Mode == "magpie" && !joinedCodex(s) {
		key := magpieCodexKey
		cmd.Env = replaceEnvironment(cmd.Env, map[string]*string{"AGENT_HARBOR_MAGPIE_KEY": &key})
		_, _, _, err := magpieCodexProfilePath(s.ID, cmd.Env)
		if err != nil {
			return err
		}
		settings := []string{"--profile", "agent-harbor-" + s.ID}
		root, err := bridgeHome()
		if err != nil {
			return err
		}
		model := s.MagpieModel
		effort := ""
		if kind == resumeConversation && selection != nil {
			model = selection.Model
			effort = selection.Effort
		}
		if s.CodexOptions != nil && s.CodexOptions.ReasoningEffort != "" {
			effort = s.CodexOptions.ReasoningEffort
		}
		catalog, catalogErr := magpieCodexCatalog(s.MagpieURL, root, model, effort, s.ResponsesLiteModel)
		if catalogErr == nil {
			defer os.Remove(catalog)
			settings = append(settings, "-c", "model_catalog_json="+strconv.Quote(catalog))
		} else {
			if errors.Is(catalogErr, errMagpieCodexModelHidden) || errors.Is(catalogErr, errMagpieCodexEffortHidden) {
				return catalogErr
			}
			return fmt.Errorf("Magpie catalog unavailable for the confirmed model: %w", catalogErr)
		}
		cmd.Args = append(append([]string{cmd.Path}, settings...), cmd.Args[1:]...)
	} else if joinedCodex(s) && s.ResponsesLiteModel != "" {
		if err := requireMagpieResponsesLite(s.MagpieURL, s.ResponsesLiteModel); err != nil {
			return err
		}
	}
	if !neutral {
		// Explicit per-launch configuration keeps native startup updates disabled.
		cmd.Args = append([]string{cmd.Path, "--no-daemon", "-c", "check_for_update_on_startup=false"}, cmd.Args[1:]...)
	}
	plan, err := candidateRunPlan(s, cmd.Env)
	if err != nil {
		return err
	}
	attached := workspace && operation == "" && confirmation.path == "" && resultPath == ""
	if attached {
		operation, err = opaqueProfileID()
		if err != nil {
			return err
		}
	}
	if operation != "" {
		plan.Token, plan.Operation = workspaceLaunchRunToken(operation), operation
	}
	sessionIDEnv := s.ID
	runTokenEnv := plan.Token
	envUpdates := map[string]*string{
		"AGENT_HARBOR_SESSION_ID": &sessionIDEnv,
		"AH_SESSION_RUN_TOKEN":    &runTokenEnv,
		workspacePaneLaunchEnv:    nil,
	}
	if ahBin, binErr := resolveHarborCallbackExecutable(); binErr == nil && ahBin != "" {
		envUpdates["AGENT_HARBOR_BIN"] = &ahBin
	}
	cmd.Env = replaceEnvironment(cmd.Env, envUpdates)
	var slArgs codexStatusLineArgs
	if harborStatusLineSelected(s) {
		root, err := bridgeHome()
		if err != nil {
			return err
		}
		slArgs, err = buildCodexStatusLineInjection(context.Background(), binary, environment, s, plan.Token, root)
		if err != nil {
			return err
		}
		queryLength := 0
		if query != nil {
			queryLength = len(query.Argv) - 1
		}
		atLocal := len(cmd.Args) - queryLength
		cmd.Args = append(append(append([]string(nil), cmd.Args[:atLocal]...), slArgs.local...), cmd.Args[atLocal:]...)
		atRemote := len(remoteArgs) - queryLength
		remoteArgs = append(append(append([]string(nil), remoteArgs[:atRemote]...), slArgs.remote...), remoteArgs[atRemote:]...)
		serverSettings = append(serverSettings, slArgs.server...)
	}
	if s.CLI == agyClient {
		settingsArg, err := buildAGYStatusLineSettings(s, plan.Token, cmd.Env)
		if err != nil {
			return err
		}
		agyArgs := []string{"--settings", settingsArg}
		if s.AGYOptions != nil {
			if err := s.AGYOptions.validate(s.CLI, true); err != nil {
				return err
			}
			agyArgs = append(agyArgs, s.AGYOptions.arguments()...)
			if envUpdates := s.AGYOptions.envUpdates(); len(envUpdates) > 0 {
				cmd.Env = replaceEnvironment(cmd.Env, envUpdates)
			}
		}
		cmd.Args = append(append([]string{cmd.Path}, agyArgs...), cmd.Args[1:]...)
	}
	stopPrimarySelection, err := observePrimarySelection(s, plan, kind, cmd)
	if err != nil {
		return err
	}
	defer stopPrimarySelection()
	if kind == resumeConversation && s.Mode == "magpie" && s.CLI == "codex" && !joinedCodex(s) {
		if err := verifyCodexSelection(context.Background(), s, selection); err != nil {
			return err
		}
	}
	if err := checkSessionSelection(s, kind, overrideReason, selection, gatewayKey); err != nil {
		return err
	}
	if err := waitForLaunchState(s); err != nil {
		return err
	}
	if s.CLI == "codex" && s.Mode == "magpie" && !joinedCodex(s) {
		model := s.MagpieModel
		if kind == resumeConversation && selection != nil {
			model = selection.Model
		}
		if _, err := magpieCodexProfile(s.ID, model, cmd.Env); err != nil {
			return err
		}
	} else if useRemoteProfile {
		profileName, err := codexPermissionProfile(s.ID, *s.CodexOptions, cmd.Env)
		if err != nil {
			return err
		}
		remoteArgs = append([]string{remoteArgs[0], "--profile", profileName}, remoteArgs[1:]...)
	} else if ownsAccountServer {
		_ = clearCodexPermissionProfile(s.ID, cmd.Env)
	}
	var claudeEvidence *claudeSessionEnvironment
	if s.CLI == claudeClient {
		options, err := claudeOptionsValue(s.ClaudeOptions).launchArgs(binary, s.WorkingDirectory, cmd.Env)
		if err != nil {
			return err
		}
		if len(options) > 0 {
			cmd.Args = append(append([]string{cmd.Path}, options...), cmd.Args[1:]...)
		}
		evidence, err := claudeEvidenceForBinary(s, environment, binary, cmd.Env)
		if err != nil {
			return err
		}
		if err := checkClaudeDirectories(s, environment); err != nil {
			return err
		}
		claudeEvidence = &evidence
		if kind == resumeConversation {
			if err := checkClaudeRecoveryTarget(s, environment, os.Getenv("HERDR_BIN_PATH"), cmd.Env); err != nil {
				return err
			}
		} else if !s.RecoverySetupSkipped {
			if err := checkClaudeRecoveryIntegration(s, environment, os.Getenv("HERDR_BIN_PATH"), cmd.Env); err != nil {
				return err
			}
		}
	}
	if os.Getenv("HERDR_PLUGIN_ID") == "agent-harbor.bridge" && resultPath == "" && s.CLI != claudeClient {
		if s.CLI == agyClient {
			if err := prepareAGYRecovery(s, environment, os.Getenv("HERDR_BIN_PATH"), cmd.Env, "", os.Stdin, os.Stdout); err != nil {
				return err
			}
		} else if err := prepareCodexRecovery(s, environment, os.Getenv("HERDR_BIN_PATH"), cmd.Env, os.Stdin, os.Stdout); err != nil {
			return err
		}
	}
	if resultPath != "" {
		if confirmation.path != "" {
			if err := confirmation.check(); err != nil {
				return err
			}
		} else if _, err := os.Stat(resultPath); err != nil {
			return errRecoveryStale
		}
		if s.CLI != claudeClient {
			if err := checkEnterRecoveryIntegration(s, environment, cmd.Env); err != nil {
				return fmt.Errorf("%w: %v", errRecoveryStale, err)
			}
		}
		if err := checkRecoveryFingerprint(s, os.Getenv("AGENT_HARBOR_BRIDGE_RECOVERY_FINGERPRINT")); err != nil {
			return err
		}
		if recoveryEndMatches(s, s.Ended) && s.Ended.Source == idleRecoverySource && s.Ended.ShellPID > 0 {
			pane, err := inspectPreviousPane(s, false)
			if err != nil || pane.ShellPID != s.Ended.ShellPID || pane.TerminalID != s.Ended.Terminal || pane.SocketIdentity != s.Ended.SocketIdentity {
				return fmt.Errorf("%w: previous shell changed", errRecoveryStale)
			}
		}
		if err := validateLaunchState(s); err != nil {
			if errors.Is(err, errConversationObserved) {
				return err
			}
			return fmt.Errorf("%w: %v", errRecoveryStale, err)
		}
	}
	// Recovery fingerprints cover config.toml. Check the reviewed config before
	// writing Harbor's own disabled MCP stub on the first launch or an upgrade.
	if slArgs.harborBin != "" {
		if err := ensureIsolatedCodexStatusLineMCPStub(environment, slArgs.harborBin); err != nil {
			return fmt.Errorf("Harbor status line could not prepare the isolated Profile MCP stub: %w", err)
		}
	}
	var modelHook *claudeModelHook
	if claudeMagpie {
		var modelUI *claudeModelHookSettings
		if wantsStrictClaude(s, os.Getenv(claudeModelHookOptIn)) {
			modelHook, modelUI, err = startClaudeModelHook(s, environment, *claudeEvidence, plan.Token, gatewayKey)
			if err != nil {
				return err
			}
			defer modelHook.close()
			claudeEvidence.StrictRouteBinding = modelHook.bindings[s.MagpieModel]
			fmt.Fprintln(os.Stderr, "Experimental Harbor session routing: open /model and press s on a provider/model. Wait for Harbor to confirm the route. Enter or /model NAME can also change Claude’s shared Profile default.")
			cmd.Env = replaceEnvironment(cmd.Env, map[string]*string{"ANTHROPIC_BASE_URL": &modelUI.apiURL, "ANTHROPIC_AUTH_TOKEN": &modelUI.apiSecret})
		}
		settingsPath, err := writeClaudeMagpieSettings(s, environment, plan.Token, gatewayKey, modelUI)
		if err != nil {
			return err
		}
		defer os.Remove(settingsPath)
		cmd.Args = append([]string{cmd.Path, "--settings", settingsPath, "--model", s.MagpieModel}, cmd.Args[1:]...)
	}
	var accountServer *ownedCodexServer
	if ownsAccountServer {
		accountServer, err = codexServerForRun(s, environment, binary, serverSettings, cmd.Env, plan.Token, needsThreadProof)
		if errors.Is(err, errCodexPool) {
			return err
		}
		if err != nil {
			if needsThreadProof {
				return fmt.Errorf("%w: %v", errCodexWaitThreadProof, err)
			}
			if harborStatusLineSelected(s) {
				return fmt.Errorf("Harbor status line could not start the selected private Codex App Server: %w", err)
			}
			fmt.Fprintln(os.Stderr, "Opening Codex without live account changes:", err)
		} else {
			defer accountServer.Close()
			stopSignalWatch := watchCodexServerSignals(accountServer)
			defer stopSignalWatch()
			target := accountServer.socket
			if accountServer.member != nil {
				target = accountServer.poolTarget
			}
			cmd.Args = append([]string{cmd.Path, "--remote", "unix://" + target, "-c", "check_for_update_on_startup=false"}, remoteArgs[1:]...)
		}
	}
	if err := confirmation.check(); err != nil {
		return err
	}
	if attached {
		if err := reserveWorkspaceAttachedLaunch(s, kind, plan.Operation); err != nil {
			return err
		}
	} else if err := beginRun(s, kind, plan); err != nil {
		return err
	}
	version := slArgs.version
	if !neutral && version == "" {
		version = codexVersionForBinary(context.Background(), binary, cmd.Env)
	} else if s.CLI == agyClient {
		version = agyVersion(cmd.Env)
	} else if claudeEvidence != nil {
		version = claudeEvidence.Version
	}
	var startupIdentity *conversationEvidence
	if kind == resumeConversation && s.Recovery == "ready" && s.ReportedCodexID == "" && !recoveryConflict(s) && s.Conversation != nil && (s.Conversation.Status == "observed" || s.Conversation.Status == "reviewed") && s.Conversation.Reference.Agent == s.CLI {
		copy := *s.Conversation
		startupIdentity = &copy
	}
	skipIdentity := s.CLI == claudeClient && kind == newConversation && s.RecoverySetupSkipped
	activateCapture, finishCapture := candidateIdentityCapture(s.ID, plan.Token, s.CLI, startupIdentity, skipIdentity)
	defer func() {
		if finishCapture != nil {
			_ = finishCapture()
		}
	}()
	var restore func()
	var gate *os.File
	if err = confirmation.check(); err == nil {
		if plan.Operation != "" && !attached {
			err = authorizeWorkspaceSessionLaunch(s, plan.Operation, kind)
		}
		if err == nil && attached {
			restore, gate, err = startAttachedSessionClient(cmd)
		} else if err == nil {
			restore, err = startSessionClient(cmd)
		}
	}
	if err != nil {
		if attached {
			return finishFailedWorkspaceAttachedLaunch(plan.Operation, err)
		}
		if rollbackErr := undoFailedStart(s, plan, nil); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("could not restore session state: %w", rollbackErr))
		}
		return fmt.Errorf("client could not start; retry this session: %w", err)
	}
	if accountServer != nil {
		accountServer.bindPoolClient(cmd.Process.Pid)
	}
	var started session
	updateStarted := func(current *session) error {
		if current.RunToken != plan.Token {
			return errors.New("session changed during launch")
		}
		now := time.Now().UTC()
		current.ProcessGroup, current.RunnerPID = cmd.Process.Pid, os.Getpid()
		current.LastStartedAt, current.CLIVersion = &now, version
		if claudeEvidence != nil {
			current.ClaudeEnvironment = claudeEvidence
		}
		current.HerdrPane, current.HerdrTab = os.Getenv("HERDR_PANE_ID"), os.Getenv("HERDR_TAB_ID")
		current.HerdrSocket = os.Getenv("HERDR_SOCKET_PATH")
		current.HerdrSocketIdentity = socketIdentity(current.HerdrSocket)
		current.CodexServerPID, current.CodexServerSocket, current.CodexServerSocketID = 0, "", ""
		current.CodexPoolGeneration, current.CodexPoolDirectory, current.CodexPoolProbe = "", "", ""
		if accountServer != nil {
			current.CodexPoolGeneration, current.CodexPoolDirectory, current.CodexPoolProbe = accountServer.poolGeneration, accountServer.poolDirectory, accountServer.poolProbe
			current.CodexServerPID = accountServer.pid
			current.CodexServerSocket = accountServer.socket
			current.CodexServerSocketID = accountServer.socketID
		}
		if kind == resumeConversation && s.Mode == "magpie" && selection != nil {
			current.MagpieModel = selection.Model
		}
		if overrideReason != "" {
			current.Overrides = append(current.Overrides, sessionOverride{At: now, Reason: overrideReason})
		}
		started = *current
		return nil
	}
	if attached {
		err = commitWorkspaceAttachedLaunch(s, kind, plan, updateStarted)
	} else if plan.Operation != "" {
		err = commitWorkspacePaneLaunch(s, plan.Operation, kind, updateStarted)
	} else {
		var root string
		root, err = bridgeHome()
		if err == nil {
			err = editSessionRecord(root, s.ID, updateStarted)
		}
	}
	if err != nil {
		if gate != nil {
			gate.Close()
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		restore()
		if attached {
			return finishFailedWorkspaceAttachedLaunch(plan.Operation, err)
		}
		return errors.Join(err, undoFailedStart(s, plan, nil))
	}
	if modelHook != nil {
		modelHook.pid.Store(int64(cmd.Process.Pid))
	}
	var releaseErr error
	if attached {
		_, releaseErr = gate.Write([]byte{1})
		gate.Close()
	} else if plan.Operation != "" {
		_ = confirmation.report(nil)
	} else if confirmation.path != "" {
		if err := confirmStartedPane(confirmation, cmd, restore, func() error {
			return undoFailedStart(s, plan, &started)
		}); err != nil {
			return err
		}
	}
	// Reports need the recorded run and Profile, including the accepted settings.
	activateCapture()
	if releaseProfile != nil {
		releaseProfile()
		releaseProfile = nil
	}
	if err := deleteStoppedPreview(s.ID); err != nil {
		fmt.Fprintf(os.Stderr, "Harbor could not clear the previous stopped preview: %v\n", err)
	}
	if confirmation.path == "" && resultPath != "" {
		_ = reportRecoveryLaunch(resultPath, nil)
	}
	if current, e := getSession(s.ID); e == nil && current.HerdrPane != "" {
		if e := reportSessionConnection(current); e != nil {
			fmt.Fprintln(os.Stderr, "Harbor could not update the sidebar connection label; inspect session details.")
		}
	}
	err = errors.Join(releaseErr, cmd.Wait())
	if modelHook != nil {
		modelHook.pid.Store(0)
	}
	restore()
	{
		if captureErr := finishCapture(); captureErr != nil {
			fmt.Fprintln(os.Stderr, "Official identity observation could not be saved; inspect session details before recovery.")
		}
		finishCapture = nil
	}
	exitCode := cmd.ProcessState.ExitCode()
	requestedStop := false
	var exitSessionName, exitPaneID, exitTabID string
	var exitDurationMs int64
	recordErr := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == s.ID && all[i].RunToken == plan.Token {
				now := time.Now().UTC()
				all[i].LastExitAt = &now
				requestedStop = all[i].StopRequested
				all[i].StopRequested = false
				all[i].LastExitCode = &exitCode
				all[i].ProcessGroup = 0
				all[i].CodexServerPID, all[i].CodexServerSocket, all[i].CodexServerSocketID = 0, "", ""
				all[i].CodexPoolGeneration, all[i].CodexPoolDirectory, all[i].CodexPoolProbe = "", "", ""
				exitSessionName = all[i].Name
				exitPaneID = all[i].HerdrPane
				exitTabID = all[i].HerdrTab
				if all[i].LastStartedAt != nil {
					exitDurationMs = max(now.Sub(*all[i].LastStartedAt).Milliseconds(), 0)
				}

				return all, nil
			}
		}
		return nil, errors.New("session missing after exit")
	})
	if root, rootErr := bridgeHome(); rootErr == nil && hasEnabledWorkspaceHooks(root) {
		code := exitCode
		if exitSessionName == "" {
			exitSessionName = s.Name
		}
		if exitPaneID == "" {
			exitPaneID = os.Getenv("HERDR_PANE_ID")
		}
		if exitTabID == "" {
			exitTabID = os.Getenv("HERDR_TAB_ID")
		}
		dispatchWorkspaceHooksDetached(root, workspaceHookEvent{
			Event:       workspaceHookEventExited,
			SessionID:   s.ID,
			SessionName: exitSessionName,
			Client:      s.CLI,
			Project:     s.WorkingDirectory,
			PaneID:      exitPaneID,
			TabID:       exitTabID,
			DurationMs:  exitDurationMs,
			ExitCode:    &code,
			Timestamp:   time.Now().UTC().Format(time.RFC3339),
		}, false, os.Environ())
	}
	if recordErr != nil {
		return recordErr
	}
	status, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if requestedStop && (err == nil || status.Signal() == syscall.SIGTERM || exitCode == 128+int(syscall.SIGTERM)) {
		if os.Getenv("AGENT_HARBOR_BRIDGE_SESSION") == s.ID {
			return errManagedStop
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("client exited: %w", err)
	}
	return nil
}

func confirmStartedPane(confirmation paneLaunchConfirmation, cmd *exec.Cmd, restore func(), rollback func() error) error {
	err := confirmation.report(nil)
	if err == nil {
		return nil
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Wait()
	restore()
	err = fmt.Errorf("could not confirm Harbor pane startup: %w", err)
	if rollbackErr := rollback(); rollbackErr != nil {
		return errors.Join(err, fmt.Errorf("could not restore session state: %w", rollbackErr))
	}
	return err
}
