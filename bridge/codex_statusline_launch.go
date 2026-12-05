package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	codexStatusLineServerName  = "agent_harbor_statusline"
	codexStatusLineToolName    = "statusline"
	codexStatusLineResourceURI = "ui://agent-harbor-statusline/footer"
	codexStatusLineMetaKey     = "com.openai/codex-statusline-state"
	codexStatusLineFeature     = "tui_extensions_statusline"
)

type codexStatusLineArgs struct {
	local     []string
	remote    []string
	server    []string
	harborBin string
	version   string
}

var (
	resolveHarborStatusLineExecutable = defaultResolveHarborExecutable
	probeCodexStatusLineCapability    = defaultCodexSupportsStatusLine
)

func defaultResolveHarborExecutable() (string, error) {
	executable, err := resolveHarborCallbackExecutable()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(executable) {
		return "", errors.New("Harbor executable path is not absolute")
	}
	info, err := os.Stat(executable)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("Harbor callback is not executable: %s", executable)
	}
	return executable, nil
}

func requireStatusLineVersion(client, version string) error {
	base, _, _ := strings.Cut(version, "+")
	parsed := parseSemver(base)
	if !parsed.valid || parsed.String() != base {
		return fmt.Errorf("Harbor status line could not determine the %s version", client)
	}
	if compareSemver(parsed, parsedSemver{minor: 174, valid: true}) < 0 {
		return fmt.Errorf("Harbor status line requires %s 0.174.0 or later (found %s)", client, version)
	}
	return nil
}

func defaultCodexSupportsStatusLine(ctx context.Context, binary string, env []string) (string, error) {
	if binary == "" {
		var err error
		binary, err = resolveCodexBinary(env)
		if err != nil {
			return "", fmt.Errorf("Harbor status line could not resolve Codex CLI: %w", err)
		}
	}
	version := codexVersionForBinary(ctx, binary, env)
	if err := requireStatusLineVersion("Codex CLI", strings.TrimPrefix(version, "codex-cli ")); err != nil {
		return "", err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binary, "features", "list")
	cmd.Env = env
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		if probeCtx.Err() != nil {
			err = probeCtx.Err()
		}
		return "", fmt.Errorf("Harbor status line could not inspect Codex features: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == codexStatusLineFeature {
			for _, field := range fields[1:] {
				if strings.EqualFold(field, "removed") {
					return "", fmt.Errorf("Harbor status line requires Codex feature %q (removed)", codexStatusLineFeature)
				}
			}
			return version, nil
		}
	}
	return "", fmt.Errorf("Harbor status line requires Codex feature %q (not advertised)", codexStatusLineFeature)
}

func harborStatusLineSelected(s session) bool {
	return s.CLI == "codex" && s.CodexOptions != nil && s.CodexOptions.StatusLine == "harbor"
}

func checkCodexStatusLine(ctx context.Context, binary string, env []string) (codexStatusLineArgs, error) {
	version, err := probeCodexStatusLineCapability(ctx, binary, env)
	if err != nil {
		return codexStatusLineArgs{}, err
	}
	callback, err := resolveHarborStatusLineExecutable()
	if err != nil {
		return codexStatusLineArgs{}, fmt.Errorf("Harbor status line callback: %w", err)
	}
	return codexStatusLineArgs{harborBin: callback, version: version}, nil
}

// buildCodexStatusLineInjection produces per-launch -c arguments for Codex.
// Callers pair it with ensureIsolatedCodexStatusLineMCPStub for isolated
// Profiles so Codex temporary threads can disable the MCP server without
// tripping "invalid transport". Existing user config.toml files are untouched.
func buildCodexStatusLineInjection(ctx context.Context, codexBinary string, env profileClientEnvironment, s session, runToken, root string) (codexStatusLineArgs, error) {
	args, err := checkCodexStatusLine(ctx, codexBinary, env.Environment)
	if err != nil {
		return codexStatusLineArgs{}, err
	}
	cfg := codexStatusLineConfig{
		StateDir: root, SessionID: s.ID, RunToken: runToken, Mode: s.Mode,
		CodexHome: env.Home, Connection: s.CodexConnection, MagpieURL: s.MagpieURL,
	}
	if s.Profile != nil {
		cfg.WorkspaceID = s.Profile.WorkspaceID
	}
	if err := cfg.validate(); err != nil {
		return codexStatusLineArgs{}, err
	}
	providerArgs := []string{
		"_codex-statusline",
		"--session", s.ID,
		"--run-token", runToken,
		"--mode", s.Mode,
		"--codex-home", env.Home,
		"--state-dir", root,
	}
	if s.CodexConnection != "" {
		providerArgs = append(providerArgs, "--connection", s.CodexConnection)
	}
	if s.Profile != nil {
		providerArgs = append(providerArgs, "--workspace-id", s.Profile.WorkspaceID, "--profile-id", s.Profile.ProfileID)
	}
	if s.Mode == "magpie" {
		providerArgs = append(providerArgs, "--magpie-url", s.MagpieURL)
	}
	encodedArgs, _ := json.Marshal(providerArgs)
	envVars := []string{"NO_COLOR", "TERM", "HOME", "CODEX_HOME", "AGENT_HARBOR_BRIDGE_HOME", "XDG_STATE_HOME"}
	encodedEnvVars, _ := json.Marshal(envVars)

	providerSelect := `{server=` + strconv.Quote(codexStatusLineServerName) + `,tool=` + strconv.Quote(codexStatusLineToolName) + `}`
	full := []string{
		"-c", "features." + codexStatusLineFeature + "=true",
		"-c", "mcp_servers." + codexStatusLineServerName + ".enabled=true",
		"-c", "mcp_servers." + codexStatusLineServerName + ".command=" + strconv.Quote(args.harborBin),
		"-c", "mcp_servers." + codexStatusLineServerName + ".args=" + string(encodedArgs),
		"-c", "mcp_servers." + codexStatusLineServerName + ".env_vars=" + string(encodedEnvVars),
		"-c", "tui.status_line_provider=" + providerSelect,
	}
	remote := []string{
		"-c", "features." + codexStatusLineFeature + "=true",
		"-c", "tui.status_line_provider=" + providerSelect,
	}
	args.local, args.server, args.remote = full, full, remote
	return args, nil
}

// ensureIsolatedCodexStatusLineMCPStub keeps a disabled transport stub for
// agent_harbor_statusline in Harbor-managed isolated Profile config.toml.
// Codex internal temporary threads (e.g. title generation) disable MCP servers
// by sending config.mcp_servers.<name>.enabled=false in the same CLI override
// layer, which overwrites -c-only server definitions and fails with
// "invalid transport" unless a transport exists in config.toml.
// Existing (user-owned) profiles are never modified.
func ensureIsolatedCodexStatusLineMCPStub(env profileClientEnvironment, harborBin string) error {
	if env.Kind != profileIsolated {
		return nil
	}
	if !filepath.IsAbs(env.Home) || !filepath.IsAbs(harborBin) {
		return errors.New("isolated status line stub requires absolute Profile and callback paths")
	}
	configPath := filepath.Join(env.Home, "config.toml")
	info, err := os.Lstat(configPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var existing string
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return errors.New("isolated Profile config.toml is not a regular file")
		}
		data, readErr := os.ReadFile(configPath)
		if readErr != nil {
			return readErr
		}
		existing = string(data)
	}

	var parsed struct {
		MCPServers map[string]struct {
			Command string `toml:"command"`
			URL     string `toml:"url"`
			Enabled *bool  `toml:"enabled"`
		} `toml:"mcp_servers"`
	}
	if existing != "" {
		if _, decErr := toml.Decode(existing, &parsed); decErr != nil {
			return decErr
		}
	}

	stubLines := []string{
		"[mcp_servers." + codexStatusLineServerName + "]",
		"command = " + strconv.Quote(harborBin),
		"enabled = false",
	}

	entry, exists := parsed.MCPServers[codexStatusLineServerName]
	if exists {
		hasTransport := strings.TrimSpace(entry.Command) != "" || strings.TrimSpace(entry.URL) != ""
		if hasTransport {
			// Already valid: leave untouched unless it is a Harbor-managed disabled stub with a stale command path.
			if entry.Enabled == nil || *entry.Enabled || strings.TrimSpace(entry.URL) != "" || entry.Command == harborBin {
				return nil
			}
		}
		updated, replaced := replaceStandaloneStatusLineMCPBlock(existing, stubLines)
		if !replaced {
			if hasTransport {
				// Custom or inline definition already provides a valid transport; do not alter it.
				return nil
			}
			return errors.New("could not safely repair existing agent_harbor_statusline MCP block")
		}
		if _, decErr := toml.Decode(updated, new(map[string]any)); decErr != nil {
			return decErr
		}
		return writeStateFile(configPath, []byte(updated))
	}

	if err := os.MkdirAll(env.Home, 0700); err != nil {
		return err
	}
	var out []string
	if existing != "" {
		out = strings.Split(strings.TrimRight(existing, "\n"), "\n")
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		if len(out) > 0 {
			out = append(out, "")
		}
	}
	out = append(out, stubLines...)
	content := strings.Join(out, "\n") + "\n"
	if _, decErr := toml.Decode(content, new(map[string]any)); decErr != nil {
		return decErr
	}
	return writeStateFile(configPath, []byte(content))
}

func replaceStandaloneStatusLineMCPBlock(existing string, replacement []string) (string, bool) {
	lines := strings.Split(strings.TrimRight(existing, "\n"), "\n")
	wantHeader := "[mcp_servers." + codexStatusLineServerName + "]"
	start := -1
	end := -1
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if idx := strings.IndexByte(trimmed, '#'); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
		}
		if trimmed != wantHeader {
			continue
		}
		if start >= 0 {
			return "", false
		}
		start = i
		end = i + 1
		for end < len(lines) {
			next := strings.TrimSpace(lines[end])
			if strings.HasPrefix(next, "[") {
				break
			}
			end++
		}
	}
	if start < 0 {
		return "", false
	}
	// Only replace if the block contains exclusively command/enabled keys (no custom user fields).
	block := strings.Join(lines[start:end], "\n")
	var raw map[string]any
	if _, err := toml.Decode(block, &raw); err != nil {
		return "", false
	}
	servers, _ := raw["mcp_servers"].(map[string]any)
	tbl, _ := servers[codexStatusLineServerName].(map[string]any)
	for k := range tbl {
		if k != "command" && k != "enabled" {
			return "", false
		}
	}

	out := make([]string, 0, len(lines)+len(replacement))
	out = append(out, lines[:start]...)
	out = append(out, replacement...)
	if end < len(lines) {
		out = append(out, "")
		out = append(out, lines[end:]...)
	}
	return strings.Join(out, "\n") + "\n", true
}
