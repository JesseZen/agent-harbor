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
)

const (
	codexStatusLineServerName  = "agent_harbor_statusline"
	codexStatusLineToolName    = "statusline"
	codexStatusLineResourceURI = "ui://agent-harbor-statusline/footer"
	codexStatusLineMetaKey     = "com.openai/codex-statusline-state"
	codexStatusLineFeature     = "tui_extensions_statusline"
)

type codexStatusLineArgs struct {
	local  []string
	remote []string
	server []string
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

// buildCodexStatusLineInjection produces per-launch -c arguments for Codex
// without touching config.toml. If capability checks or executable resolution
// fail, it returns ok=false so the session opens normally with native status line.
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
		local:  append([]string(nil), full...),
		server: append([]string(nil), full...),
		remote: remote,
	}, true, ""
}
