package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const missingConversationRecovery = "Conversation identity was not captured. Automatic recovery is unavailable; explicitly associate the original conversation before retrying."

// These commands operate in the Session's resolved client environment, never
// the selected UI Profile or the runner's ambient CODEX_HOME. Installation is
// Herdr's responsibility; Codex retains responsibility for hook trust.
func recoveryIntegrationStatus(herdr, dir string, env []string, target string) (bool, error) {
	if err := validateHerdrBinPath(herdr); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, herdr, "integration", "status")
	cmd.Env, cmd.Dir = env, dir
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("could not inspect Herdr %s identity integration in this Profile using %q: %w", target, herdr, err)
	}
	prefix := strings.ToLower(target) + ": "
	if len(out) <= 65536 {
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.ToLower(strings.TrimSpace(line))
			if strings.HasPrefix(line, prefix) {
				return strings.HasPrefix(line, prefix+"current"), nil
			}
		}
	}
	return false, fmt.Errorf("could not inspect Herdr %s identity integration in this Profile", target)
}

func codexIntegrationStatus(herdr, dir string, env []string) (bool, error) {
	return recoveryIntegrationStatus(herdr, dir, env, "codex")
}

func codexHooksEnabled(home string) (*bool, error) {
	path := filepath.Join(home, "config.toml")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("Codex config is unreadable or unsafe to update; repair this Profile's config.toml")
	}
	var config struct {
		Features struct {
			Hooks *bool `toml:"hooks"`
		} `toml:"features"`
	}
	if _, err := toml.DecodeFile(path, &config); err != nil {
		return nil, errors.New("Codex config is invalid; repair this Profile's config.toml")
	}
	return config.Features.Hooks, nil
}

var errRecoveryChoice = errors.New("choose how to prepare conversation recovery")

func prepareCodexRecovery(s session, e profileClientEnvironment, herdr string, env []string, in io.Reader, out io.Writer) error {
	return prepareCodexRecoveryChoice(s, e, herdr, env, "", in, out)
}

// A nil reader requests an in-app decision instead of handing the terminal to
// a line prompt. Nothing is installed until the explicit choice is received.
func prepareCodexRecoveryChoice(s session, e profileClientEnvironment, herdr string, env []string, choice string, in io.Reader, out io.Writer) error {
	if s.CLI != "codex" || s.Profile == nil || herdr == "" {
		return nil
	}
	if e.Binding != *s.Profile || e.Home == "" || environmentValue(env, "CODEX_HOME") != e.Home {
		return ErrProfileIdentity
	}
	if !s.Started && s.RecoverySetupSkipped {
		return nil
	}
	current, err := codexIntegrationStatus(herdr, s.WorkingDirectory, env)
	if err != nil {
		return err
	}
	enabled, err := codexHooksEnabled(e.Home)
	if err != nil {
		return err
	}
	if current && enabled != nil && *enabled {
		return nil
	}
	// New isolated homes get the official integration as part of startup.
	// Existing configuration and an explicit hooks=false require a choice.
	if e.Kind != profileIsolated || enabled != nil && !*enabled {
		if choice == "" && in == nil {
			return errRecoveryChoice
		}
		if choice == "" {
			fmt.Fprintln(out, "Conversation recovery needs Herdr's Codex identity hooks in this Profile. Codex will ask you to trust them.")
			fmt.Fprint(out, "Type yes to prepare recovery, skip to open without automatic recovery, or Enter to cancel: ")
			choice, _ = bufio.NewReader(in).ReadString('\n')
		}
		switch strings.TrimSpace(choice) {
		case "skip":
			fmt.Fprintln(out, "Opening without automatic recovery. No conversation identity will be inferred.")
			return nil
		case "yes":
		default:
			return errors.New("recovery setup cancelled; client was not started")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, herdr, "integration", "install", "codex")
	cmd.Env, cmd.Dir = env, s.WorkingDirectory
	// Upstream output may contain configuration paths; report only the outcome.
	if err := cmd.Run(); err != nil {
		return errors.New("Herdr could not prepare Codex identity hooks in this Profile; repair the integration before retrying")
	}
	current, err = codexIntegrationStatus(herdr, s.WorkingDirectory, env)
	enabled, configErr := codexHooksEnabled(e.Home)
	if err != nil || configErr != nil || !current || enabled == nil || !*enabled {
		return errors.New("Codex recovery integration is not ready in this Profile; client was not started")
	}
	fmt.Fprintln(out, "Recovery identity hooks prepared. Approve the hook in Codex when prompted.")
	return nil
}

func sessionAttention(s sessionView) string {
	if s.DiscoveryWarning != "" {
		return s.DiscoveryWarning
	}
	if s.External {
		return ""
	}
	if retiredCodexIdentity(s.session) {
		return retiredCodexIdentityWarning
	}
	if s.Runtime.RunVerified && s.Reason != "" {
		return s.Reason
	}
	if s.Conversation == nil && s.Started {
		if s.Running {
			return "Conversation identity pending; approve the client identity hook if prompted."
		}
		return missingConversationRecovery
	}
	if s.Reason != "" {
		return s.Reason
	}
	if s.Recovery != "ready" && s.IdentityWarning != "" {
		return "Conversation identity needs review; inspect session details."
	}
	if mismatch := agyStatusConversationMismatch(s); mismatch != "" {
		return mismatch
	}
	return ""
}

// sessionStatusBadge returns a compact status tag for the Sessions list row so
// long diagnostic sentences stay in the right preview pane and Details.
func sessionStatusBadge(s sessionView) (string, string) {
	if s.DiscoveryWarning != "" {
		return "Offline", "bad"
	}
	if s.External {
		return "", ""
	}
	if recoveryConflict(s.session) || (s.Conversation != nil && s.Conversation.Status == "conflict") || (s.Runtime.RunVerified && conversationAssociationWarningWithAGYStatus(s.session, s.Runtime.Reference, s.AGYStatus) != "") {
		return "Conflict", "warn"
	}
	if s.Conversation == nil && s.Started {
		if s.Running {
			return "Pending ID", "muted"
		}
		return "No ID", "warn"
	}
	if sessionAttention(s) != "" {
		return "Review", "warn"
	}
	return "", ""
}

func prepareNativeTerminalDraft(d sessionDraft, recoverySetup string, yes bool, in io.Reader, out io.Writer) (sessionDraft, error) {
	root, err := bridgeHome()
	if err != nil {
		return d, err
	}
	if os.Getenv("HERDR_BIN_PATH") == "" || !managedSocket(root, os.Getenv("HERDR_SOCKET_PATH")) {
		if d.Client == claudeClient {
			return d, errors.New("create a Claude Code session from the managed Herdr workspace or pass --pane")
		}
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
		binding, err := service.ensureNativeClientBinding(d.Client)
		if err != nil {
			return d, err
		}
		d.Profile = &binding
	}
	d, err = service.Draft(d)
	if err != nil {
		return d, err
	}
	if d.Client == claudeClient && d.Connection == "magpie" {
		if err := confirmClaudeMagpieAuxiliary(d.Instance, yes, false, in, out); err != nil {
			return d, err
		}
	}
	if d.RecoveryChoice == "skip" {
		return d, nil
	}
	if err := service.prepareBoundRecovery(d, nil, io.Discard); !errors.Is(err, errRecoveryChoice) {
		return d, err
	}
	if d.Client == claudeClient {
		fmt.Fprintln(out, claudeSetupDisclosure)
	} else {
		fmt.Fprintln(out, "Herdr's Antigravity hook changes the shared client configuration. Recovery requires Python 3.")
	}
	fmt.Fprint(out, "Type yes to prepare recovery, skip to open without automatic recovery, or Enter to cancel: ")
	choice, _ := bufio.NewReader(in).ReadString('\n')
	d.RecoveryChoice = strings.TrimSpace(choice)
	if d.RecoveryChoice != "yes" && d.RecoveryChoice != "skip" {
		return d, errors.New("recovery setup cancelled; no session was created")
	}
	return d, service.prepareBoundRecovery(d, nil, io.Discard)
}

// Prepare before publishing a record or opening a pane. Recheck the exact
// bound environment under its client lock; never use the selected Profile.
func (h harborService) PrepareRecovery(d sessionDraft) error {
	return h.prepareBoundRecovery(d, nil, io.Discard)
}

func (h harborService) prepareBoundRecovery(d sessionDraft, in io.Reader, out io.Writer) error {
	if (d.Client != "codex" && d.Client != agyClient && d.Client != claudeClient) || d.Profile == nil || os.Getenv("HERDR_BIN_PATH") == "" {
		return nil
	}
	if d.Client == claudeClient && isPendingClaudeBinding(d.Profile) {
		var err error
		d, err = h.provisionClaudeDraft(d)
		if err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	release, err := acquireProfileClient(ctx, *d.Profile)
	if err != nil {
		return err
	}
	defer release()
	e, err := h.ResolveProfileClient(profileClientRequest{Binding: *d.Profile})
	if err != nil {
		return err
	}
	s := session{CLI: d.Client, Mode: d.Connection, Profile: d.Profile, WorkingDirectory: d.Directory}
	if d.Client == claudeClient {
		return prepareClaudeRecovery(s, e, os.Getenv("HERDR_BIN_PATH"), e.Environment, d.RecoveryChoice, in, out)
	}
	if d.Client == agyClient {
		return prepareAGYRecovery(s, e, os.Getenv("HERDR_BIN_PATH"), e.Environment, d.RecoveryChoice, in, out)
	}
	return prepareCodexRecoveryChoice(s, e, os.Getenv("HERDR_BIN_PATH"), e.Environment, d.RecoveryChoice, in, out)
}
