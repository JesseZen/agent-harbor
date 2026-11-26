package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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
	PaneID           string `json:"pane_id"`
	TabID            string `json:"tab_id"`
	HerdrBin         string `json:"herdr_bin,omitempty"`
	Ready            bool   `json:"ready"`
	AgentStatus      string `json:"agent_status,omitempty"`
	InteractiveReady bool   `json:"interactive_ready"`
	Warning          string `json:"warning,omitempty"`
}

type managedHerdrCLI struct {
	Binary  string
	Env     []string
	Socket  string
	Wrapper string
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
	root, err := bridgeHome()
	if err != nil {
		return managedHerdrCLI{}, err
	}
	socket, err := agentDiscoverySocket()
	if err != nil {
		return managedHerdrCLI{}, err
	}
	if socket == "" || !managedSocket(root, socket) {
		return managedHerdrCLI{}, errors.New("managed Herdr workspace is not running; open Harbor first with 'ah'")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, _, err := herdrAgentSnapshotOnSocket(ctx, socket); err != nil {
		return managedHerdrCLI{}, errors.New("managed Herdr workspace is unreachable; open Harbor first with 'ah'")
	}

	var binary string
	var env []string
	if herdr := os.Getenv("HERDR_BIN_PATH"); herdr != "" && os.Getenv("HERDR_SOCKET_PATH") == socket {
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
	cmd := exec.Command(cli.Binary, args...)
	cmd.Env = cli.Env
	return cmd.Output()
}

func prepareCLIRecovery(d *sessionDraft, herdrBin, recoverySetup string) error {
	if d.Client != "codex" || d.Profile == nil {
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
	defer release()
	env, err := appService.ResolveProfileClient(profileClientRequest{Binding: *d.Profile})
	if err != nil {
		return err
	}
	s := session{CLI: d.Client, Profile: d.Profile, WorkingDirectory: d.Directory}
	err = prepareCodexRecoveryChoice(s, env, herdrBin, env.Environment, d.RecoveryChoice, nil, io.Discard)
	if errors.Is(err, errRecoveryChoice) {
		return errors.New("this Profile requires explicit recovery hook setup; pass --recovery-setup prepare or --recovery-setup skip")
	}
	return err
}

func resolveDefaultMagpieInstance(b *profileBinding) (string, error) {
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

func reportPaneStartError(path string, startErr error) error {
	if path == "" || startErr == nil {
		return nil
	}
	data, err := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: startErr.Error()})
	if err != nil {
		return err
	}
	return writePrivate(path, data)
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
	if err := waitForLaunchState(s); err != nil {
		return paneLaunchResult{}, err
	}
	if err := checkSessionBase(s, newConversation, "", false); err != nil {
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
		"--env", "AGENT_HARBOR_BRIDGE_ACTION=" + string(newConversation),
		"--env", "AGENT_HARBOR_BRIDGE_EXPECTED=" + sessionStamp(s),
		"--env", "AGENT_HARBOR_BRIDGE_OVERRIDE=",
	}
	startResultPath := ""
	if opts.Wait {
		root, err := bridgeHome()
		if err != nil {
			return paneLaunchResult{}, err
		}
		file, err := os.CreateTemp(root, "pane-start-result-")
		if err != nil {
			return paneLaunchResult{}, err
		}
		startResultPath = file.Name()
		defer os.Remove(startResultPath)
		if err := file.Close(); err != nil {
			return paneLaunchResult{}, err
		}
		args = append(args, "--env", "AGENT_HARBOR_BRIDGE_START_RESULT="+startResultPath)
	}
	if opts.Placement == "split" {
		args = append(args, "--direction", opts.Direction)
		target := opts.TargetPane
		if target == "" && os.Getenv("HERDR_PANE_ID") != "" && os.Getenv("HERDR_SOCKET_PATH") == cli.Socket {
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
	out, err := runManagedHerdr(cli, args...)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return paneLaunchResult{}, fmt.Errorf("could not open the Herdr session pane: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return paneLaunchResult{}, fmt.Errorf("could not open the Herdr session pane: %w", err)
	}
	var opened struct {
		Result struct {
			PluginPane struct {
				Pane struct {
					PaneID string `json:"pane_id"`
					TabID  string `json:"tab_id"`
				} `json:"pane"`
			} `json:"plugin_pane"`
		} `json:"result"`
	}
	if json.Unmarshal(out, &opened) != nil || opened.Result.PluginPane.Pane.PaneID == "" || opened.Result.PluginPane.Pane.TabID == "" {
		return paneLaunchResult{}, errors.New("Herdr did not return the new session pane")
	}
	paneID := opened.Result.PluginPane.Pane.PaneID
	tabID := opened.Result.PluginPane.Pane.TabID
	if opts.Placement == "tab" {
		if _, err := runManagedHerdr(cli, "tab", "rename", tabID, s.Name); err != nil {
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
	ctx, cancel := context.WithTimeout(context.Background(), opts.WaitTimeout)
	defer cancel()
	readyRes, err := waitForOpenedPaneReady(ctx, cli.Socket, s.ID, paneID, s.CLI, startResultPath)
	if err != nil {
		return res, err
	}
	res.Ready = readyRes.Ready
	res.AgentStatus = readyRes.AgentStatus
	res.InteractiveReady = readyRes.InteractiveReady
	res.Warning = readyRes.Warning
	return res, nil
}

func waitForOpenedPaneReady(ctx context.Context, socket, sessionID, paneID, client, startResultPath string) (paneLaunchResult, error) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		if msg := readPaneStartError(startResultPath); msg != "" {
			return paneLaunchResult{}, fmt.Errorf("session %s failed to start in pane %s: %s", sessionID, paneID, msg)
		}
		if _, agents, err := herdrAgentSnapshotOnSocket(ctx, socket); err == nil {
			for _, a := range agents {
				if a.Pane != paneID || a.Client != client {
					continue
				}
				switch a.Activity {
				case "blocked":
					return paneLaunchResult{
						PaneID:           paneID,
						Ready:            false,
						AgentStatus:      "blocked",
						InteractiveReady: a.InteractiveReady,
						Warning:          "agent is blocked waiting for interactive approval in the pane; inspect with herdr agent read before prompting",
					}, nil
				case "idle", "done":
					return paneLaunchResult{
						PaneID:           paneID,
						Ready:            true,
						AgentStatus:      a.Activity,
						InteractiveReady: true,
					}, nil
				default:
					if a.InteractiveReady && !a.LaunchPending {
						status := a.Activity
						if status == "" {
							status = "idle"
						}
						return paneLaunchResult{
							PaneID:           paneID,
							Ready:            true,
							AgentStatus:      status,
							InteractiveReady: true,
						}, nil
					}
				}
			}
		}
		var paneInfo struct {
			Pane struct {
				ID string `json:"pane_id"`
			} `json:"pane"`
		}
		if err := agentRPCContext(ctx, socket, "pane.get", map[string]any{"pane_id": paneID}, &paneInfo); errors.Is(err, errPaneNotFound) {
			return paneLaunchResult{}, fmt.Errorf("session pane %s closed before %s became ready (session %s)", paneID, client, sessionID)
		}
		if cur, err := getSession(sessionID); err == nil && cur.Started && cur.LastExitAt != nil && cur.ProcessGroup == 0 {
			return paneLaunchResult{}, fmt.Errorf("session %s exited before %s became ready (pane %s)", sessionID, client, paneID)
		}
		select {
		case <-ctx.Done():
			return paneLaunchResult{}, fmt.Errorf("timed out waiting for %s to become ready in pane %s (session %s); inspect with 'herdr pane read %s'", client, paneID, sessionID, paneID)
		case <-ticker.C:
		}
	}
}
