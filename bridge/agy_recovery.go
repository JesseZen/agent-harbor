package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func agyIntegrationReady(herdr, directory string, env []string) (bool, error) {
	current, err := recoveryIntegrationStatus(herdr, directory, env, agyIntegrationCommand)
	if err != nil || !current {
		return false, err
	}
	config := environmentValue(env, "ANTIGRAVITY_CLI_CONFIG_DIR")
	filename := filepath.Join(config, "hooks.json")
	info, err := os.Lstat(filename)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return false, errors.New("Antigravity hook configuration cannot be read safely")
	}
	file, err := os.Open(filename)
	if err != nil {
		return false, errors.New("Antigravity hook configuration cannot be read")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	var hooks struct {
		Herdr struct {
			PreInvocation []struct {
				Type, Command string
			}
		}
	}
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &hooks) != nil {
		return false, errors.New("Antigravity hook configuration is unreadable or invalid")
	}
	command := "bash " + shellQuote(filepath.Join(config, "hooks", "herdr-agent-state.sh")) + " session"
	for _, hook := range hooks.Herdr.PreInvocation {
		if hook.Type == "command" && hook.Command == command {
			return true, nil
		}
	}
	return false, nil
}

func agyHookEnvironment(s session, e profileClientEnvironment, herdr string, env []string) error {
	if s.Profile == nil || e.Binding != *s.Profile || e.Kind != profileExisting || herdr == "" ||
		environmentValue(env, "ANTIGRAVITY_CLI_CONFIG_DIR") != agyConfigDirectory(environmentValue(env, "HOME")) {
		return errors.New("cannot check Antigravity recovery hooks in the recorded Profile")
	}
	return nil
}

func prepareAGYTerminalDraft(d sessionDraft, recoverySetup string, in io.Reader, out io.Writer) (sessionDraft, error) {
	root, err := bridgeHome()
	if err != nil {
		return d, err
	}
	if os.Getenv("HERDR_BIN_PATH") == "" || !managedSocket(root, os.Getenv("HERDR_SOCKET_PATH")) {
		return d, errors.New("create an Antigravity session from the managed Herdr workspace")
	}
	switch recoverySetup {
	case "":
	case "prepare":
		d.RecoveryChoice = "yes"
	case "skip":
		d.RecoveryChoice = "skip"
	default:
		return d, errors.New("invalid --recovery-setup; choose prepare or skip")
	}
	service := harborService{}
	if d.Profile == nil {
		selected, err := service.ensureAGYProfile()
		if err != nil {
			return d, err
		}
		binding, err := bindingOf(selected, agyClient)
		if err != nil {
			return d, err
		}
		d.Profile = &binding
	}
	d, err = service.Draft(d)
	if err != nil {
		return d, err
	}
	if d.RecoveryChoice == "skip" {
		return d, nil
	}
	if err := service.prepareBoundRecovery(d, nil, io.Discard); !errors.Is(err, errRecoveryChoice) {
		return d, err
	}
	fmt.Fprintln(out, "Herdr's Antigravity hook changes the shared client configuration. Recovery requires Python 3.")
	fmt.Fprint(out, "Type yes to prepare recovery, skip to open without automatic recovery, or Enter to cancel: ")
	choice, _ := bufio.NewReader(in).ReadString('\n')
	d.RecoveryChoice = strings.TrimSpace(choice)
	if d.RecoveryChoice != "yes" && d.RecoveryChoice != "skip" {
		return d, errors.New("recovery setup cancelled; no session was created")
	}
	return d, service.prepareBoundRecovery(d, nil, io.Discard)
}

func prepareAGYRecovery(s session, e profileClientEnvironment, herdr string, env []string, choice string, in io.Reader, out io.Writer) error {
	if err := agyHookEnvironment(s, e, herdr, env); err != nil {
		return err
	}
	if !s.Started && s.RecoverySetupSkipped || choice == "skip" {
		return nil
	}
	current, err := agyIntegrationReady(herdr, s.WorkingDirectory, env)
	_, pythonErr := exec.LookPath("python3")
	if current && pythonErr == nil {
		return nil
	}
	if choice == "" && in == nil {
		return errRecoveryChoice
	}
	if choice == "" {
		fmt.Fprintln(out, "Herdr's Antigravity hook changes the shared client configuration. Recovery requires Python 3.")
		fmt.Fprint(out, "Type yes to prepare recovery, skip to open without automatic recovery, or Enter to cancel: ")
		choice, _ = bufio.NewReader(in).ReadString('\n')
	}
	switch strings.TrimSpace(choice) {
	case "skip":
		return nil
	case "yes":
	default:
		return errors.New("recovery setup cancelled; client was not started")
	}
	if pythonErr != nil {
		return errors.New("Antigravity recovery requires Python 3 on PATH; install it or choose Skip")
	}
	if err != nil {
		return err
	}
	config := environmentValue(env, "ANTIGRAVITY_CLI_CONFIG_DIR")
	for _, file := range []string{filepath.Join(config, "hooks.json"), filepath.Join(config, "hooks", "herdr-agent-state.sh")} {
		if info, err := os.Lstat(file); !os.IsNotExist(err) && (err != nil || !info.Mode().IsRegular()) {
			return errors.New("Antigravity hook path is not a regular file; repair the shared configuration")
		}
	}
	if _, err := os.Lstat(filepath.Join(config, "hooks")); !os.IsNotExist(err) {
		if _, err := profileDirectory(filepath.Join(config, "hooks"), false); err != nil {
			return errors.New("Antigravity hook directory changed; repair the shared configuration")
		}
	}
	if err := os.MkdirAll(config, 0700); err != nil {
		return errors.New("could not initialize the Antigravity hook directory")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, herdr, "integration", "install", agyIntegrationCommand)
	cmd.Dir, cmd.Env = s.WorkingDirectory, env
	if err := cmd.Run(); err != nil {
		return errors.New("Herdr could not prepare Antigravity hooks in this environment")
	}
	if current, err := agyIntegrationReady(herdr, s.WorkingDirectory, env); err != nil || !current {
		return errors.New("Herdr's Antigravity PreInvocation hook could not be verified")
	}
	return nil
}

func exactAGYRecoveryCommand(s session) string {
	if s.CLI != agyClient || s.Conversation == nil || !validClientReference(agyClient, s.Conversation.Reference) {
		return ""
	}
	return agyClient + " --conversation " + s.Conversation.Reference.Value
}

func checkAGYRecoveryIntegration(s session, e profileClientEnvironment, herdr string, env []string) error {
	if err := agyHookEnvironment(s, e, herdr, env); err != nil {
		return err
	}
	if _, err := exec.LookPath("python3"); err != nil {
		return errors.New("Antigravity recovery requires Python 3 on PATH")
	}
	current, err := agyIntegrationReady(herdr, s.WorkingDirectory, env)
	if err != nil {
		return err
	}
	if !current {
		return errors.New("prepare Herdr's Antigravity recovery hooks in the recorded environment, then recheck")
	}
	return nil
}

func hashAGYRecoveryConfig(digests hash.Hash, project string, environment profileClientEnvironment) error {
	config := environmentValue(environment.Environment, "ANTIGRAVITY_CLI_CONFIG_DIR")
	paths := getAGYAdminSettingsPaths()
	paths = append(paths,
		filepath.Join(config, "settings.json"),
		filepath.Join(config, "hooks.json"),
		filepath.Join(config, "hooks", "herdr-agent-state.sh"),
		filepath.Join(environment.Home, "settings.json"),
	)
	for dir := filepath.Clean(project); filepath.IsAbs(dir); dir = filepath.Dir(dir) {
		paths = append(paths, filepath.Join(dir, ".gemini", "settings.json"), filepath.Join(dir, ".gemini", "hooks.json"))
		if dir == filepath.Dir(dir) {
			break
		}
	}
	for _, path := range paths {
		if err := hashRecoveryFile(digests, path); err != nil {
			return errors.New("Antigravity configuration could not be checked; repair the recorded environment")
		}
	}
	var envPairs []string
	for _, pair := range environment.Environment {
		key, _, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(key, "AGY_LLM_GATEWAY_") || key == "GOOGLE_GEMINI_BASE_URL" || key == "GEMINI_API_KEY" {
			envPairs = append(envPairs, pair)
		}
	}
	sort.Strings(envPairs)
	return json.NewEncoder(digests).Encode(envPairs)
}
