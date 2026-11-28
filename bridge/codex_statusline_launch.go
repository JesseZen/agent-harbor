package main

import (
	"context"
	"encoding/json"
	"errors"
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
}

var (
	resolveHarborStatusLineExecutable = defaultResolveHarborExecutable
	probeCodexStatusLineCapability    = defaultCodexSupportsStatusLine
)

func defaultResolveHarborExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return "", errors.New("Harbor executable path is unavailable")
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		resolved = exe
	}
	if !filepath.IsAbs(resolved) {
		return "", errors.New("Harbor executable path is not absolute")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", errors.New("Harbor executable is not runnable")
	}
	return resolved, nil
}

func defaultCodexSupportsStatusLine(ctx context.Context, binary string, env []string) bool {
	if strings.TrimSpace(binary) == "" {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binary, "features", "list")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == codexStatusLineFeature {
			for _, field := range fields[1:] {
				if strings.EqualFold(field, "removed") {
					return false
				}
			}
			return true
		}
	}
	return false
}

// buildCodexStatusLineInjection produces per-launch -c arguments for Codex.
// Callers pair it with ensureIsolatedCodexStatusLineMCPStub for isolated
// Profiles so Codex temporary threads can disable the MCP server without
// tripping "invalid transport". Existing user config.toml files are untouched.
// If capability checks or executable resolution fail, it returns ok=false so
// the session opens normally with native status line.
func buildCodexStatusLineInjection(ctx context.Context, codexBinary string, env profileClientEnvironment, s session, runToken string) (codexStatusLineArgs, bool, string) {
	if s.CLI != "codex" || s.CodexOptions == nil || s.CodexOptions.StatusLine != "harbor" {
		return codexStatusLineArgs{}, false, ""
	}
	harborBin, err := resolveHarborStatusLineExecutable()
	if err != nil {
		return codexStatusLineArgs{}, false, err.Error()
	}
	if !probeCodexStatusLineCapability(ctx, codexBinary, env.Environment) {
		return codexStatusLineArgs{}, false, "this Codex client does not advertise tui_extensions_statusline"
	}
	providerArgs := []string{
		"_codex-statusline",
		"--session", s.ID,
		"--run-token", runToken,
		"--mode", s.Mode,
		"--codex-home", env.Home,
	}
	if root, rootErr := bridgeHome(); rootErr == nil && root != "" {
		providerArgs = append(providerArgs, "--state-dir", root)
	}
	if s.CodexConnection != "" {
		providerArgs = append(providerArgs, "--connection", s.CodexConnection)
	}
	if s.Profile != nil {
		providerArgs = append(providerArgs, "--workspace-id", s.Profile.WorkspaceID, "--profile-id", s.Profile.ProfileID)
	}
	if s.Mode == "magpie" && s.MagpieURL != "" {
		providerArgs = append(providerArgs, "--magpie-url", s.MagpieURL)
	}
	encodedArgs, err := json.Marshal(providerArgs)
	if err != nil {
		return codexStatusLineArgs{}, false, "could not encode status line provider arguments"
	}
	envVars := []string{"NO_COLOR", "TERM", "HOME", "CODEX_HOME", "AGENT_HARBOR_BRIDGE_HOME", "XDG_STATE_HOME"}
	encodedEnvVars, _ := json.Marshal(envVars)

	providerSelect := `{server=` + strconv.Quote(codexStatusLineServerName) + `,tool=` + strconv.Quote(codexStatusLineToolName) + `}`
	full := []string{
		"-c", "features." + codexStatusLineFeature + "=true",
		"-c", "mcp_servers." + codexStatusLineServerName + ".enabled=true",
		"-c", "mcp_servers." + codexStatusLineServerName + ".command=" + strconv.Quote(harborBin),
		"-c", "mcp_servers." + codexStatusLineServerName + ".args=" + string(encodedArgs),
		"-c", "mcp_servers." + codexStatusLineServerName + ".env_vars=" + string(encodedEnvVars),
		"-c", "tui.status_line_provider=" + providerSelect,
	}
	remote := []string{
		"-c", "features." + codexStatusLineFeature + "=true",
		"-c", "tui.status_line_provider=" + providerSelect,
	}
	return codexStatusLineArgs{
		local:     append([]string(nil), full...),
		server:    append([]string(nil), full...),
		remote:    remote,
		harborBin: harborBin,
	}, true, ""
}

// ensureIsolatedCodexStatusLineMCPStub keeps a disabled transport stub for
// agent_harbor_statusline in Harbor-managed isolated Profile config.toml.
// Codex internal temporary threads (e.g. title generation) disable MCP servers
// by sending config.mcp_servers.<name>.enabled=false in the same CLI override
// layer, which overwrites -c-only server definitions and fails with
// "invalid transport" unless a transport exists in config.toml.
// Existing (user-owned) profiles are never modified.
func ensureIsolatedCodexStatusLineMCPStub(env profileClientEnvironment, harborBin string) error {
	if env.Kind != profileIsolated || strings.TrimSpace(env.Home) == "" || strings.TrimSpace(harborBin) == "" {
		return nil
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
