package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
)

const cliUsage = `usage:
  agent-harbor cli status [CLIENT] [--state /abs/state] [--check] [--json]
  agent-harbor cli probe [CLIENT] [--state /abs/state] [--json]
  agent-harbor cli check [CLIENT] [--state /abs/state] [--json]
  agent-harbor cli install CLIENT [--state /abs/state] [--mirror official|cn] [--os OS] [--arch ARCH] [--download-only] [--from-archive PATH --sha256 HEX] [--json]
  agent-harbor cli update CLIENT [--state /abs/state] [--managed] [--mirror official|cn] [--yes] [--json]
  agent-harbor cli set-path CLIENT PATH [--state /abs/state] [--json]
  agent-harbor cli clear-path CLIENT [--state /abs/state] [--json]

Supported clients: codex, agy, claude, pi, gemini, opencode (plus any Herdr-discovered or custom client)`

func applyCLIStateFlag(stateDir string) (func(), error) {
	if stateDir == "" {
		return func() {}, nil
	}
	if !validRemotePath(stateDir) {
		return nil, errors.New("--state must be an absolute path")
	}
	prev, had := os.LookupEnv("AGENT_HARBOR_BRIDGE_HOME")
	if err := os.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateDir); err != nil {
		return nil, err
	}
	return func() {
		if had {
			_ = os.Setenv("AGENT_HARBOR_BRIDGE_HOME", prev)
		} else {
			_ = os.Unsetenv("AGENT_HARBOR_BRIDGE_HOME")
		}
	}, nil
}

func cliCommand(args []string) error {
	if len(args) == 0 {
		return cliStatusCommand(nil, false)
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Println(cliUsage)
		return nil
	case "status":
		return cliStatusCommand(args[1:], false)
	case "probe":
		return cliStatusCommand(args[1:], false)
	case "check":
		return cliStatusCommand(args[1:], true)
	case "install":
		return cliInstallCommand(args[1:])
	case "update":
		return cliUpdateCommand(args[1:])
	case "set-path":
		return cliSetPathCommand(args[1:])
	case "clear-path":
		return cliClearPathCommand(args[1:])
	case "_run-job":
		return cliRunJobCommand(args[1:])
	default:
		return errors.New(cliUsage)
	}
}

func cliRunJobCommand(args []string) error {
	flagArgs, pos := splitCLIFlags(args, map[string]bool{"--state": true})
	f := flag.NewFlagSet("cli _run-job", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	stateDir := f.String("state", "", "Harbor workspace state directory")
	if err := f.Parse(flagArgs); err != nil || len(pos) != 2 {
		return errors.New("usage: cli _run-job CLIENT JOB_ID [--state /abs/state]")
	}
	clientID := normalizeCLIID(pos[0])
	jobID := strings.TrimSpace(pos[1])
	if !isValidCLIID(clientID) || !isValidCLIJobID(jobID) {
		return errors.New("invalid client or job identifier")
	}
	restoreState, err := applyCLIStateFlag(*stateDir)
	if err != nil {
		return err
	}
	defer restoreState()
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if err := runCLIUpdateJob(context.Background(), root, clientID, jobID, os.Stdout, true); err != nil {
		// If the job runner already recorded and printed a structured failure to the
		// background tab terminal, avoid printing generic session-recovery boilerplate.
		if job, ok := readCLIUpdateJob(root, clientID); ok && job.JobID == jobID && job.Status == cliJobStatusFailed {
			return nil
		}
		return err
	}
	return nil
}

// Separate flags and positional arguments so flags work before or after CLIENT.
func splitCLIFlags(args []string, valueFlags map[string]bool) ([]string, []string) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			flags = append(flags, arg)
			if !strings.Contains(arg, "=") && valueFlags[arg] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, arg)
	}
	return flags, pos
}

func cliStatusCommand(args []string, forceCheck bool) error {
	flagArgs, pos := splitCLIFlags(args, map[string]bool{"--state": true})
	f := flag.NewFlagSet("cli status", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	stateDir := f.String("state", "", "Harbor workspace state directory")
	check := f.Bool("check", forceCheck, "check upstream for newer versions")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(flagArgs); err != nil {
		return errors.New(cliUsage)
	}
	if len(pos) > 1 {
		return errors.New(cliUsage)
	}
	restoreState, err := applyCLIStateFlag(*stateDir)
	if err != nil {
		return err
	}
	defer restoreState()
	clientID := ""
	if len(pos) == 1 {
		clientID = pos[0]
	}

	ctx := context.Background()
	var results []cliStatus
	if *check {
		var err error
		results, err = checkCLIUpdates(ctx, clientID, os.Environ(), *check)
		if err != nil {
			return err
		}
	} else if clientID != "" {
		st, err := probeCLIClient(ctx, clientID, os.Environ())
		if err != nil {
			return err
		}
		results = []cliStatus{st}
	} else {
		results = probeAllCLIClients(ctx, os.Environ())
	}

	if *jsonOut {
		if clientID != "" && len(results) == 1 {
			return json.NewEncoder(os.Stdout).Encode(results[0])
		}
		return json.NewEncoder(os.Stdout).Encode(results)
	}
	for _, st := range results {
		printCLIStatus(st)
	}
	return nil
}

func cliInstallCommand(args []string) error {
	flagArgs, pos := splitCLIFlags(args, map[string]bool{"--state": true, "--mirror": true, "--os": true, "--arch": true, "--from-archive": true, "--sha256": true})
	f := flag.NewFlagSet("cli install", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	stateDir := f.String("state", "", "Harbor workspace state directory")
	mirror := f.String("mirror", cliInstallSourceOfficial, "install source: official or cn")
	targetOS := f.String("os", runtime.GOOS, "target OS")
	targetArch := f.String("arch", runtime.GOARCH, "target arch")
	downloadOnly := f.Bool("download-only", false, "download and verify package without installing")
	fromArchive := f.String("from-archive", "", "install verified local/uploaded archive")
	expectedSHA := f.String("sha256", "", "expected SHA-256 hex digest for --from-archive")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(flagArgs); err != nil || len(pos) != 1 {
		return errors.New(cliUsage)
	}
	installSource, err := normalizeCLIInstallSource(*mirror)
	if err != nil {
		return err
	}
	restoreState, err := applyCLIStateFlag(*stateDir)
	if err != nil {
		return err
	}
	defer restoreState()
	clientID := pos[0]
	ctx := context.Background()

	if *fromArchive != "" {
		if *downloadOnly {
			return errors.New("--from-archive cannot be combined with --download-only")
		}
		if *expectedSHA == "" {
			return errors.New("--from-archive requires --sha256 HEX")
		}
		st, err := installManagedCLIFromArchive(ctx, clientID, *fromArchive, *expectedSHA)
		if err != nil {
			return err
		}
		if *jsonOut {
			return json.NewEncoder(os.Stdout).Encode(st)
		}
		printCLIStatus(st)
		return nil
	}

	if *downloadOnly || *targetOS != runtime.GOOS || *targetArch != runtime.GOARCH {
		artifact, err := cliDownloadPackage(ctx, clientID, *targetOS, *targetArch)
		if err != nil {
			return err
		}
		if *jsonOut {
			return json.NewEncoder(os.Stdout).Encode(artifact)
		}
		fmt.Printf("Downloaded %s %s (%s/%s)\n  Path    %s\n  SHA256  %s\n", artifact.ClientID, artifact.Version, artifact.OS, artifact.Arch, artifact.ArchivePath, artifact.SHA256)
		return nil
	}

	st, err := installCLIWithSource(ctx, clientID, installSource, nil)
	if err != nil {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(os.Stdout).Encode(st)
	}
	printCLIStatus(st)
	return nil
}

func cliUpdateCommand(args []string) error {
	flagArgs, pos := splitCLIFlags(args, map[string]bool{"--state": true, "--mirror": true})
	f := flag.NewFlagSet("cli update", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	stateDir := f.String("state", "", "Harbor workspace state directory")
	managed := f.Bool("managed", false, "install/update Harbor-managed copy instead of system package")
	mirror := f.String("mirror", cliInstallSourceOfficial, "install source: official or cn")
	yes := f.Bool("yes", false, "confirm update non-interactively")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(flagArgs); err != nil || len(pos) != 1 {
		return errors.New(cliUsage)
	}
	installSource, err := normalizeCLIInstallSource(*mirror)
	if err != nil {
		return err
	}
	restoreState, err := applyCLIStateFlag(*stateDir)
	if err != nil {
		return err
	}
	defer restoreState()
	clientID := pos[0]
	ctx := context.Background()
	st, err := probeCLIClient(ctx, clientID, os.Environ())
	if err != nil {
		return err
	}
	plan, err := buildCLIUpdatePlanWithSource(st, *managed, installSource)
	if err != nil {
		return err
	}
	if !*yes {
		return fmt.Errorf("update requires explicit confirmation (--yes): %s", plan.DisplayCommand)
	}
	updated, msg, err := executeReviewedCLIUpdate(ctx, plan)
	if err != nil {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(os.Stdout).Encode(updated)
	}
	fmt.Println(msg)
	printCLIStatus(updated)
	return nil
}

func cliSetPathCommand(args []string) error {
	flagArgs, pos := splitCLIFlags(args, map[string]bool{"--state": true})
	f := flag.NewFlagSet("cli set-path", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	stateDir := f.String("state", "", "Harbor workspace state directory")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(flagArgs); err != nil || len(pos) != 2 {
		return errors.New(cliUsage)
	}
	restoreState, err := applyCLIStateFlag(*stateDir)
	if err != nil {
		return err
	}
	defer restoreState()
	st, err := setCLICustomPath(context.Background(), pos[0], pos[1])
	if err != nil {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(os.Stdout).Encode(st)
	}
	printCLIStatus(st)
	return nil
}

func cliClearPathCommand(args []string) error {
	flagArgs, pos := splitCLIFlags(args, map[string]bool{"--state": true})
	f := flag.NewFlagSet("cli clear-path", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	stateDir := f.String("state", "", "Harbor workspace state directory")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(flagArgs); err != nil || len(pos) != 1 {
		return errors.New(cliUsage)
	}
	restoreState, err := applyCLIStateFlag(*stateDir)
	if err != nil {
		return err
	}
	defer restoreState()
	st, err := clearCLICustomPath(context.Background(), pos[0])
	if err != nil {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(os.Stdout).Encode(st)
	}
	printCLIStatus(st)
	return nil
}

func printCLIStatus(st cliStatus) {
	status := string(st.Compatibility)
	if st.UpdateAvailable && st.LatestVersion != "" {
		status += fmt.Sprintf(" (update available: %s)", st.LatestVersion)
	}
	fmt.Printf("%s (%s) — %s\n", st.Name, st.ID, status)
	if st.Version != "" {
		fmt.Printf("  Version       %s\n", st.Version)
	}
	if st.Source != "" && st.Source != cliSourceNone {
		detail := string(st.Source)
		if st.SourceDetail != "" {
			detail = st.SourceDetail
		}
		fmt.Printf("  Source        %s\n", detail)
	}
	if st.Path != "" {
		fmt.Printf("  Path          %s\n", st.Path)
	}
	if st.ResolvedPath != "" && st.ResolvedPath != st.Path {
		fmt.Printf("  Resolved      %s\n", st.ResolvedPath)
	}
	if st.Capabilities != nil {
		fmt.Printf("  Capabilities  app-server=%v remote=%v no-daemon=%v\n", st.Capabilities.AppServer, st.Capabilities.RemoteSocket, st.Capabilities.NoDaemon)
	}
	if st.UpdateCommand != "" {
		fmt.Printf("  Update cmd    %s\n", st.UpdateCommand)
	}
	if st.Warning != "" {
		fmt.Printf("  Warning       %s\n", st.Warning)
	}
	if st.Error != "" {
		fmt.Printf("  Error         %s\n", st.Error)
	}
	fmt.Println()
}
