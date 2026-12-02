package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const remoteUsage = `usage:
  agent-harbor remote add NAME --ssh HOST [--port PORT] [--binary /remote/install/agent-harbor] [--install none|auto|remote|local] [--state /remote/state] [--native]
  agent-harbor remote probe --ssh HOST [--port PORT] [--state /remote/state] [--json]
  agent-harbor remote list [--json]
  agent-harbor remote status [NAME_OR_ID] [--json]
  agent-harbor remote reconnect NAME_OR_ID
  agent-harbor remote remove PROFILE_ID
  agent-harbor remote prepare [--state /absolute/state] [--native]

Install the matching Harbor candidate on the server (or pass --install remote|local|auto).
Add prepares its owned workspace and saves a Herdr machine. Open agent-harbor and select
that machine in the sidebar. The Harbor popup, projects and clients run there.
Disconnecting or removing a machine leaves its remote tasks running.
--native explicitly selects the server's own client configuration for first use.`

func remoteCommand(args []string) error {
	if len(args) == 0 {
		fmt.Println(remoteUsage)
		return nil
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Println(remoteUsage)
		return nil
	case "probe":
		return probeRemoteCommand(args[1:])
	case "prepare":
		f := flag.NewFlagSet("remote prepare", flag.ContinueOnError)
		f.SetOutput(io.Discard)
		root := f.String("state", "", "remote state directory")
		native := f.Bool("native", false, "select remote native configuration")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New(remoteUsage)
		}
		if *root == "" {
			var err error
			*root, err = bridgeHome()
			if err != nil {
				return err
			}
		}
		w, err := prepareRemoteWorkspace(*root, *native)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(w)
	case "add":
		return addRemote(args[1:])
	case "list", "status", "remove", "enable", "disable", "reconnect":
		return remoteMachineCommand(args)
	default:
		return errors.New(remoteUsage)
	}
}

func remoteMachineCommand(args []string) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if err := ensureHome(root); err != nil {
		return err
	}
	env, _, err := managedEnvironment(root)
	if err != nil {
		return err
	}
	cmd := herdrCommand(env, append([]string{"machine"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func validRemotePath(path string) bool {
	return filepath.IsAbs(path) && !strings.ContainsAny(path, "\x00\r\n")
}

// Match Herdr's saved-machine non-interactive SSH policy (BatchMode=yes +
// StrictHostKeyChecking=yes) and disable ControlMaster multiplexing so a
// pre-existing master socket opened with relaxed checks cannot mask a host
// that Herdr will later reject on cold reconnect.
func remoteSSH(ctx context.Context, target string, args ...string) *exec.Cmd {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuote(arg)
	}
	return exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ConnectTimeout=10", "--", target, strings.Join(quoted, " "))
}

func probeRemoteCommand(args []string) error {
	f := flag.NewFlagSet("remote probe", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	target := f.String("ssh", "", "SSH target")
	port := f.String("port", "", "SSH port")
	state := f.String("state", "", "remote state directory")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *target == "" {
		return errors.New(remoteUsage)
	}
	res, err := probeRemoteHost(context.Background(), *target, *port, *state)
	if err != nil {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	fmt.Printf("Target    %s\n", res.Target)
	fmt.Printf("Platform  %s/%s\n", res.OS, res.Arch)
	if res.HarborPath != "" {
		fmt.Printf("Harbor    %s (%s)\n", res.HarborPath, orUnknown(res.HarborVersion))
	} else {
		fmt.Println("Harbor    not installed")
	}
	if res.CodexStatus != nil {
		fmt.Printf("Codex     %s (%s)\n", orUnknown(res.CodexStatus.Version), res.CodexStatus.Compatibility)
	} else if res.CodexPath != "" {
		fmt.Printf("Codex     %s (%s)\n", res.CodexPath, orUnknown(res.CodexVersion))
	} else {
		fmt.Println("Codex     not found")
	}
	return nil
}

func addRemote(args []string) error {
	if len(args) == 0 {
		return errors.New(remoteUsage)
	}
	name := args[0]
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") || strings.HasPrefix(name, "-") {
		return errors.New("invalid machine name")
	}
	f := flag.NewFlagSet("remote add", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	target := f.String("ssh", "", "SSH target")
	port := f.String("port", "", "SSH port")
	binary := f.String("binary", "", "installed remote Harbor executable")
	installMode := f.String("install", "", "install Harbor mode: none, auto, remote, local")
	state := f.String("state", "", "remote state directory")
	native := f.Bool("native", false, "select remote native configuration")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	mode := remoteInstallMode(strings.ToLower(strings.TrimSpace(*installMode)))
	if mode == "" {
		mode = remoteInstallNone
	}
	if f.NArg() != 0 || *target == "" || (*state != "" && !validRemotePath(*state)) {
		return errors.New(remoteUsage)
	}
	if mode == remoteInstallNone && !validRemotePath(*binary) {
		return errors.New(remoteUsage)
	}
	if mode != remoteInstallNone && mode != remoteInstallAuto && mode != remoteInstallRemote && mode != remoteInstallLocalUpload {
		return errors.New(remoteUsage)
	}
	if *binary != "" && !validRemotePath(*binary) {
		return errors.New(remoteUsage)
	}
	parsed, err := parseSSHTargetInput(*target, *port)
	if err != nil {
		return err
	}
	// Preserve existing direct fast-path when --binary is explicitly provided and --install is not requested.
	if mode == remoteInstallNone {
		root, err := bridgeHome()
		if err != nil {
			return err
		}
		if err := ensureHome(root); err != nil {
			return err
		}
		env, _, err := managedEnvironment(root)
		if err != nil {
			return err
		}
		if err := validateHerdrRemoteSupportAndUniqueName(context.Background(), env, name); err != nil {
			return err
		}
		w, err := runRemotePrepare(context.Background(), parsed.Target, *binary, *state, *native)
		if err != nil {
			return err
		}
		save := herdrCommand(env, "machine", "add", parsed.Target, "--label", name, "--remote-session", w.Session, "--remote-executable", w.Executable)
		save.Stdin, save.Stdout, save.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := save.Run(); err != nil {
			return fmt.Errorf("remote workspace prepared, but machine was not saved: %w", err)
		}
		fmt.Printf("Open agent-harbor and select %q in Herdr's machine sidebar. Tasks run on that server.\n", name)
		return nil
	}

	_, err = (harborService{}).RunRemoteSetup(context.Background(), remoteSetupRequest{
		Name:       name,
		Target:     parsed.Target,
		HarborMode: mode,
		Binary:     *binary,
		StateDir:   *state,
		Native:     *native,
	}, nil)
	if err != nil {
		return err
	}
	fmt.Printf("Open agent-harbor and select %q in Herdr's machine sidebar. Tasks run on that server.\n", name)
	return nil
}
