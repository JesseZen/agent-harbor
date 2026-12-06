package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

// Nil is legacy evidence, never the visible Profile. Once a registry exists,
// review must establish its original environment before another client starts.
func sessionClientEnvironment(s session) (profileClientEnvironment, error) {
	if s.CLI == claudeClient {
		if s.Profile == nil {
			return profileClientEnvironment{}, errClaudeProfileReview
		}
		profiles, err := (harborService{}).Profiles()
		if err != nil {
			return profileClientEnvironment{}, err
		}
		if _, legacy := legacyClaudeProfile(s, profiles); legacy {
			return profileClientEnvironment{}, errClaudeProfileReview
		}
	}
	if s.Profile != nil {
		if s.CLI != s.Profile.Client {
			return profileClientEnvironment{}, ErrProfileIdentity
		}
		return (harborService{}).ResolveProfileClient(profileClientRequest{Binding: *s.Profile})
	}
	profiles, err := (harborService{}).Profiles()
	if err != nil && !errors.Is(err, ErrProfileHome) {
		return profileClientEnvironment{}, err
	}
	if len(profiles) > 0 {
		return profileClientEnvironment{}, errors.New("legacy session has no proven Profile binding; explicitly review its original environment")
	}
	env, err := userEnvironment()
	return profileClientEnvironment{Environment: env, Executable: err == nil}, err
}

func profileProcessMatches(s session, facts processFacts) bool {
	if s.Profile == nil {
		return s.CLI != claudeClient
	}
	b := s.Profile
	if s.CLI == claudeClient {
		config := ""
		if s.ClaudeEnvironment != nil {
			config = s.ClaudeEnvironment.ConfigDir
		} else if e, err := sessionClientEnvironment(s); err == nil {
			config = e.Home
		}
		if config == "" || facts.Variables["CLAUDE_CONFIG_DIR"] != config {
			return false
		}
	}
	return facts.Variables["AH_PROFILE_WORKSPACE"] == b.WorkspaceID && facts.Variables["AH_PROFILE_ID"] == b.ProfileID && facts.Variables["AH_PROFILE_ENVIRONMENT"] == b.EnvironmentID && (s.CLI != "codex" || facts.Variables["CODEX_HOME"] == s.CodexHome)
}

func profileProcessEnvironment(env []string, b *profileBinding) []string {
	if b == nil {
		return env
	}
	return replaceEnvironment(env, map[string]*string{"AH_PROFILE_WORKSPACE": &b.WorkspaceID, "AH_PROFILE_ID": &b.ProfileID, "AH_PROFILE_ENVIRONMENT": &b.EnvironmentID})
}

const profileClientLockGate = "profile-locks.lock"

func acquireProfileClient(ctx context.Context, b profileBinding) (func(), error) {
	if !validID(b.ProfileID) || !validID(b.EnvironmentID) {
		return nil, ErrProfileIdentity
	}
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	gate, err := openRestoreLock(filepath.Join(root, profileClientLockGate), true)
	if err != nil {
		return nil, err
	}
	if err := waitProfileFlock(ctx, gate, syscall.LOCK_SH); err != nil {
		gate.Close()
		return nil, err
	}
	f, err := openRestoreLock(filepath.Join(root, "profile-client-"+b.ProfileID+"-"+b.EnvironmentID+fmt.Sprintf("-%x", sha256.Sum256([]byte(b.Client)))+".lock"), true)
	gate.Close()
	if err != nil {
		return nil, err
	}
	if err := waitProfileFlock(ctx, f, syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func waitProfileFlock(ctx context.Context, f *os.File, operation int) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := syscall.Flock(int(f.Fd()), operation|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func profilePolicyArguments(e profileClientEnvironment) []string {
	// --no-daemon is a TUI flag, not an App Server subcommand flag.
	result := []string{}
	for _, a := range e.Arguments {
		if a != "--no-daemon" {
			result = append(result, a)
		}
	}
	return result
}

func sameProfileBinding(a, b *profileBinding) bool { return reflect.DeepEqual(a, b) }

func profileLabel(b *profileBinding) string {
	if b == nil {
		return "Existing environment · review required"
	}
	p, _, err := resolveProfileRecord(*b)
	if err != nil {
		if b.Client == claudeClient {
			profiles, _ := (harborService{}).Profiles()
			if p, legacy := legacyClaudeProfile(session{CLI: claudeClient, Profile: b}, profiles); legacy {
				return p.Name + " · Claude environment review required"
			}
		}
		return "Unavailable Profile · " + b.ProfileID
	}
	if p.Kind == profileExisting {
		return p.Name + " · shared existing environment"
	}
	return p.Name
}

func validateProfileLaunch(s session) error {
	if s.CLI == agyIntegrationTarget || (s.Profile != nil && s.Profile.Client == agyIntegrationTarget) {
		return errors.New("use canonical client kind \"agy\" instead of \"antigravity_cli\"")
	}
	e, err := sessionClientEnvironment(s)
	if err != nil {
		return err
	}
	if !e.Executable {
		return ErrProfileNotReady
	}
	if s.CLI == agyClient {
		if err := checkAGYEnvironment(s, e); err != nil {
			return err
		}
	}
	if s.CLI == claudeClient {
		return checkClaudeDirectories(s, e)
	}
	if s.Profile != nil && s.Mode == "magpie" && e.Kind == profileIsolated {
		if err := requireProfileSafeGateway(s.MagpieURL); err != nil {
			return err
		}
	}
	return nil
}

// Per-session endpoint names stay private and short enough for Unix sockets.
func profileSocketParent(env []string) string { return environmentValue(env, "TMPDIR") }

func profileBindingText(b *profileBinding) string {
	if b == nil {
		return "unbound"
	}
	return b.WorkspaceID + ":" + b.ProfileID + ":" + b.EnvironmentID + ":" + strconv.Quote(b.Client)
}

// Account tools may invoke Codex login without CLI overrides. Refuse config
// that selects another credential backend or database root before yielding scope.
func validateProfilePolicy(home profileClientHome) error {
	path := filepath.Join(home.Home, "config.toml")
	data, _, err := readCodexAccountFile(path, false)
	if err != nil {
		return errors.Join(ErrProfileHome, err)
	}
	if data == nil {
		return nil
	}
	var config struct {
		Auth   any    `toml:"cli_auth_credentials_store"`
		MCP    string `toml:"mcp_oauth_credentials_store"`
		SQLite string `toml:"sqlite_home"`
		Log    string `toml:"log_dir"`
	}
	if _, err := toml.Decode(string(data), &config); err != nil {
		return fmt.Errorf("%s: invalid Codex TOML: %w", path, ErrProfileHome)
	}
	if err := checkCodexBackend(path, config.Auth); err != nil {
		return err
	}
	if config.MCP != "" && config.MCP != "file" {
		return fmt.Errorf("%s: isolated Profile requires a file MCP credential backend", path)
	}
	if config.SQLite != "" && config.SQLite != home.SQLite || config.Log != "" && config.Log != filepath.Join(home.Home, "log") {
		return errors.New("isolated Profile configuration redirects its database or logs; repair the Profile configuration")
	}
	return nil
}
