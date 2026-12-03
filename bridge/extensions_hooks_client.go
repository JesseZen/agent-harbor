package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	hookBridgeIDHerdrIdentityCodex   = "herdr-identity-codex"
	hookBridgeIDHerdrIdentityAGY     = "herdr-identity-agy"
	hookBridgeIDHarborStatusCodex    = "harbor-statusline-codex"
	hookBridgeIDHarborStatusAGY      = "harbor-statusline-agy"
	hookBridgeIDHerdrNotifications   = "herdr-notifications"
	clientHookDryRunTimeout          = 5 * time.Second
	clientHookDryRunOutputLimit      = 16 << 10
	clientHookConfigMaxBytes         = 1 << 20
	clientHookDefaultTemplateTimeout = 10
)

type hookCommandHealth struct {
	ResolvedBinary string `json:"resolved_binary,omitempty"`
	ScriptOK       bool   `json:"script_ok"`
	HealthWarn     string `json:"health_warn,omitempty"`
}

type clientHookDryRunResult struct {
	HookName     string        `json:"hook_name"`
	Client       string        `json:"client"`
	Event        string        `json:"event"`
	Command      string        `json:"command"`
	ExitCode     int           `json:"exit_code"`
	Duration     time.Duration `json:"duration"`
	DurationMs   int64         `json:"duration_ms"`
	Stdout       string        `json:"stdout"`
	Stderr       string        `json:"stderr"`
	TimedOut     bool          `json:"timed_out,omitempty"`
	ValidJSON    bool          `json:"valid_json"`
	ContractNote string        `json:"contract_note,omitempty"`
	Error        string        `json:"error,omitempty"`
}

type hookTemplate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Client      string `json:"client"`
	Event       string `json:"event"`
	Matcher     string `json:"matcher,omitempty"`
	Description string `json:"description"`
	Command     string `json:"command"`
	Timeout     int    `json:"timeout,omitempty"`
}

// inspectHookSystemBridges builds Partition 1 bridge cards for the selected
// scope: Herdr identity hooks, Harbor statusline bridges, and Herdr workspace
// notifications.
func inspectHookSystemBridges(ctx context.Context, scope extensionScope, root, herdrBin, codexBin, codexHome, agyConfigDir string, env []string) []hookBridgeItem {
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv := env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	userHome := environmentValue(baseEnv, "HOME")
	if userHome == "" {
		userHome, _ = os.UserHomeDir()
	}
	if agyConfigDir == "" {
		if fromEnv := environmentValue(baseEnv, "ANTIGRAVITY_CLI_CONFIG_DIR"); fromEnv != "" {
			agyConfigDir = fromEnv
		} else if userHome != "" {
			agyConfigDir = agyConfigDirectory(userHome)
		}
	}
	if codexHome == "" {
		if fromEnv := environmentValue(baseEnv, "CODEX_HOME"); fromEnv != "" {
			codexHome = fromEnv
		} else if userHome != "" {
			codexHome = filepath.Join(userHome, ".codex")
		}
	}

	includeCodex := scope.EnvKind == extEnvCodex || scope.EnvKind == extEnvShared || scope.EnvKind == ""
	includeAGY := scope.EnvKind == extEnvAGY || scope.EnvKind == extEnvShared || scope.EnvKind == ""

	var bridges []hookBridgeItem
	if includeCodex {
		bridges = append(bridges,
			inspectCodexIdentityBridge(scope, herdrBin, codexHome, baseEnv),
			inspectCodexStatusLineBridge(ctx, codexBin, codexHome, userHome, baseEnv),
		)
	}
	if includeAGY {
		bridges = append(bridges,
			inspectAGYIdentityBridge(scope, herdrBin, agyConfigDir, baseEnv),
			inspectAGYStatusLineBridge(scope, agyConfigDir, userHome, baseEnv),
		)
	}
	bridges = append(bridges, inspectHerdrNotificationsBridge(root))
	return bridges
}

func inspectCodexIdentityBridge(scope extensionScope, herdrBin, codexHome string, baseEnv []string) hookBridgeItem {
	configPath := ""
	if codexHome != "" {
		configPath = filepath.Join(codexHome, "config.toml")
	}
	item := hookBridgeItem{
		ID:         hookBridgeIDHerdrIdentityCodex,
		Name:       "Herdr Identity Hook (Codex)",
		ConfigPath: configPath,
	}
	if strings.TrimSpace(herdrBin) == "" {
		item.Status = "missing_dep"
		item.Summary = "Herdr binary unavailable; cannot inspect Codex identity hooks"
		return item
	}
	runEnv := baseEnv
	if codexHome != "" {
		home := codexHome
		runEnv = replaceEnvironment(runEnv, map[string]*string{"CODEX_HOME": &home})
	}
	workDir := hookInspectionWorkDir(scope, codexHome)
	current, statusErr := codexIntegrationStatus(herdrBin, workDir, runEnv)
	enabled, hooksErr := (*bool)(nil), error(nil)
	if codexHome != "" {
		enabled, hooksErr = codexHooksEnabled(codexHome)
	}

	hooksState := "unset (disabled)"
	if enabled != nil {
		if *enabled {
			hooksState = "true"
		} else {
			hooksState = "false"
		}
	}
	item.Details = []string{
		"CODEX_HOME: " + codexHome,
		"features.hooks: " + hooksState,
		"First Codex launch still prompts inside Codex to confirm hook trust.",
	}

	switch {
	case statusErr != nil:
		item.Status = "error"
		item.Summary = statusErr.Error()
		item.Fixable = codexHome != ""
		if item.Fixable {
			item.FixLabel = "Reinstall Codex hooks"
		}
	case hooksErr != nil:
		item.Status = "error"
		item.Summary = hooksErr.Error()
	case !current:
		item.Status = "not_installed"
		item.Summary = "Herdr Codex identity hooks are not installed or outdated"
		item.Fixable = codexHome != ""
		item.FixLabel = "Install Codex hooks"
	case enabled == nil || !*enabled:
		item.Status = "disabled"
		item.Summary = "Herdr Codex hooks installed, but features.hooks is not enabled in config.toml"
		item.Fixable = codexHome != ""
		item.FixLabel = "Enable features.hooks"
	default:
		item.Status = "ready"
		item.Summary = "Herdr Codex identity hooks installed and features.hooks = true"
	}
	return item
}

func inspectCodexStatusLineBridge(ctx context.Context, codexBin, codexHome, userHome string, baseEnv []string) hookBridgeItem {
	configPath := ""
	if codexHome != "" {
		configPath = filepath.Join(codexHome, "config.toml")
	}
	item := hookBridgeItem{
		ID:         hookBridgeIDHarborStatusCodex,
		Name:       "Harbor StatusLine Bridge (Codex)",
		ConfigPath: configPath,
	}
	if strings.TrimSpace(codexBin) == "" {
		item.Status = "missing_dep"
		item.Summary = "Codex binary not found; cannot probe tui_extensions_statusline"
		return item
	}
	runEnv := baseEnv
	if codexHome != "" {
		home := codexHome
		runEnv = replaceEnvironment(runEnv, map[string]*string{"CODEX_HOME": &home})
	}
	supported := probeCodexStatusLineCapability(ctx, codexBin, runEnv)
	if !supported {
		item.Status = "missing_dep"
		item.Summary = "Codex binary does not advertise tui_extensions_statusline"
		item.Details = []string{
			"Codex binary: " + codexBin,
			"Sessions fall back to Codex's native status line.",
		}
		return item
	}

	present, hasTransport, stubCmd, stubErr := inspectCodexStatusLineStub(codexHome)
	existingDefaultHome := userHome != "" && codexHome != "" && filepath.Clean(codexHome) == filepath.Clean(filepath.Join(userHome, ".codex"))

	item.Details = []string{
		"Feature: " + codexStatusLineFeature + " (supported)",
		"CODEX_HOME: " + codexHome,
	}
	if stubErr != nil {
		item.Status = "error"
		item.Summary = "Could not inspect Codex config.toml: " + stubErr.Error()
		return item
	}
	if present && hasTransport {
		item.Status = "ready"
		item.Summary = "tui_extensions_statusline supported; agent_harbor_statusline MCP stub ready"
		if stubCmd != "" {
			item.Details = append(item.Details, "Stub command: "+stubCmd)
		}
		return item
	}
	if existingDefaultHome {
		item.Status = "ready"
		item.Summary = "tui_extensions_statusline supported (per-launch injection; existing config.toml untouched)"
		item.Details = append(item.Details, "Harbor never modifies an existing user-owned ~/.codex/config.toml.")
		return item
	}
	item.Status = "not_installed"
	item.Summary = "tui_extensions_statusline supported; isolated statusline MCP stub missing"
	item.Fixable = codexHome != ""
	item.FixLabel = "Repair statusline stub"
	item.Details = append(item.Details, "Isolated profiles keep a disabled agent_harbor_statusline stub in config.toml so Codex temporary threads do not fail transport validation.")
	return item
}

func inspectCodexStatusLineStub(codexHome string) (present bool, hasTransport bool, command string, err error) {
	if strings.TrimSpace(codexHome) == "" {
		return false, false, "", nil
	}
	configPath := filepath.Join(codexHome, "config.toml")
	info, statErr := os.Lstat(configPath)
	if os.IsNotExist(statErr) {
		return false, false, "", nil
	}
	if statErr != nil {
		return false, false, "", statErr
	}
	if !info.Mode().IsRegular() || info.Size() > clientHookConfigMaxBytes {
		return false, false, "", errors.New("config.toml is not a regular readable file")
	}
	var parsed struct {
		MCPServers map[string]struct {
			Command string `toml:"command"`
			URL     string `toml:"url"`
			Enabled *bool  `toml:"enabled"`
		} `toml:"mcp_servers"`
	}
	if _, decErr := toml.DecodeFile(configPath, &parsed); decErr != nil {
		return false, false, "", decErr
	}
	entry, ok := parsed.MCPServers[codexStatusLineServerName]
	if !ok {
		return false, false, "", nil
	}
	return true, strings.TrimSpace(entry.Command) != "" || strings.TrimSpace(entry.URL) != "", strings.TrimSpace(entry.Command), nil
}

func inspectAGYIdentityBridge(scope extensionScope, herdrBin, agyConfigDir string, baseEnv []string) hookBridgeItem {
	hooksPath := ""
	scriptPath := ""
	if agyConfigDir != "" {
		hooksPath = filepath.Join(agyConfigDir, "hooks.json")
		scriptPath = filepath.Join(agyConfigDir, "hooks", "herdr-agent-state.sh")
	}
	item := hookBridgeItem{
		ID:         hookBridgeIDHerdrIdentityAGY,
		Name:       "Herdr Identity Hook (Antigravity)",
		ConfigPath: hooksPath,
	}
	pythonPath, pythonOK := hookLookPathInEnv("python3", baseEnv)
	if strings.TrimSpace(herdrBin) == "" {
		item.Status = "missing_dep"
		item.Summary = "Herdr binary unavailable; cannot inspect Antigravity identity hooks"
		return item
	}
	runEnv := baseEnv
	if agyConfigDir != "" {
		cfg := agyConfigDir
		runEnv = replaceEnvironment(runEnv, map[string]*string{"ANTIGRAVITY_CLI_CONFIG_DIR": &cfg})
	}
	workDir := hookInspectionWorkDir(scope, agyConfigDir)
	ready, readyErr := agyIntegrationReady(herdrBin, workDir, runEnv)
	scriptOK := false
	if scriptPath != "" {
		if info, err := os.Stat(scriptPath); err == nil && info.Mode().IsRegular() {
			scriptOK = true
		}
	}

	pythonSummary := "missing on PATH"
	if pythonOK {
		pythonSummary = pythonPath
	}
	scriptSummary := "missing"
	if scriptOK {
		scriptSummary = scriptPath
	}
	item.Details = []string{
		"hooks.json: " + hooksPath,
		"Hook script: " + scriptSummary,
		"python3: " + pythonSummary,
	}

	switch {
	case readyErr != nil:
		item.Status = "error"
		item.Summary = readyErr.Error()
		item.Fixable = pythonOK && agyConfigDir != ""
		if item.Fixable {
			item.FixLabel = "Reinstall Antigravity hook"
		}
	case !pythonOK:
		item.Status = "missing_dep"
		item.Summary = "Python 3 not found on PATH (required by Herdr Antigravity recovery hook)"
		item.Details = append(item.Details, "Install python3 on PATH, then reinstall the Antigravity hook if needed.")
	case !ready || !scriptOK:
		item.Status = "not_installed"
		item.Summary = "Herdr Antigravity PreInvocation hook or script is missing or outdated"
		item.Fixable = agyConfigDir != ""
		item.FixLabel = "Install Antigravity hook"
	default:
		item.Status = "ready"
		item.Summary = "Herdr Antigravity PreInvocation hook and Python 3 are ready"
	}
	return item
}

func inspectAGYStatusLineBridge(scope extensionScope, agyConfigDir, userHome string, baseEnv []string) hookBridgeItem {
	item := hookBridgeItem{
		ID:   hookBridgeIDHarborStatusAGY,
		Name: "Harbor StatusLine Bridge (Antigravity)",
	}
	runEnv := baseEnv
	if userHome != "" && environmentValue(runEnv, "HOME") == "" {
		h := userHome
		runEnv = replaceEnvironment(runEnv, map[string]*string{"HOME": &h})
	}
	if agyConfigDir != "" {
		cfg := agyConfigDir
		runEnv = replaceEnvironment(runEnv, map[string]*string{"ANTIGRAVITY_CLI_CONFIG_DIR": &cfg})
	}
	project := scope.normalizedProjectDir()
	userCfg := discoverAGYUserStatusLine(project, runEnv)
	settingsPath := findAGYUserStatusLineSettingsPath(project, runEnv)
	if settingsPath != "" {
		item.ConfigPath = settingsPath
	} else if agyConfigDir != "" {
		item.ConfigPath = filepath.Join(agyConfigDir, "settings.json")
	}

	harborBin, binErr := resolveHarborStatusLineExecutable()
	if binErr != nil {
		item.Status = "error"
		item.Summary = "Harbor executable unavailable for _agy-statusline: " + binErr.Error()
		return item
	}

	item.Details = []string{
		"Harbor bridge: " + harborBin + " _agy-statusline",
	}
	chainCmd := strings.TrimSpace(userCfg.Command)
	userEnabled := userCfg.Enabled == nil || *userCfg.Enabled
	if userEnabled && chainCmd != "" && !strings.Contains(chainCmd, "_agy-statusline") {
		settingsDir := agyConfigDir
		if settingsPath != "" {
			settingsDir = filepath.Dir(settingsPath)
			item.Details = append(item.Details, "User settings: "+settingsPath)
		}
		item.Details = append(item.Details, "Chained user command: "+chainCmd)
		health := inspectHookCommandHealth(chainCmd, settingsDir, userHome, runEnv)
		if health.ResolvedBinary != "" {
			item.Details = append(item.Details, "Resolved command: "+health.ResolvedBinary)
		}
		if !health.ScriptOK {
			item.Status = "error"
			item.Summary = "Chained user statusLine command issue: " + health.HealthWarn
			item.Details = append(item.Details, "Warning: "+health.HealthWarn)
			return item
		}
		item.Status = "ready"
		item.Summary = "_agy-statusline bridge ready (chaining user statusLine command)"
		return item
	}
	if chainCmd != "" && !userEnabled {
		item.Details = append(item.Details, "User statusLine is configured but disabled in settings.json; Harbor runs passive telemetry.")
	} else {
		item.Details = append(item.Details, "No custom user statusLine command detected; Harbor uses passive telemetry with AGY default status line.")
	}
	item.Status = "ready"
	item.Summary = "_agy-statusline telemetry bridge ready"
	return item
}

func findAGYUserStatusLineSettingsPath(project string, env []string) string {
	const limit = 2 << 20
	for _, path := range agyStatusLineSettingsPaths(project, env) {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
		var doc map[string]json.RawMessage
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		rawSL, ok := doc["statusLine"]
		if !ok || len(bytes.TrimSpace(rawSL)) == 0 || string(bytes.TrimSpace(rawSL)) == "null" {
			continue
		}
		return path
	}
	return ""
}

func inspectHerdrNotificationsBridge(root string) hookBridgeItem {
	item := hookBridgeItem{
		ID:   hookBridgeIDHerdrNotifications,
		Name: "Herdr Workspace Notifications",
	}
	if root != "" {
		item.ConfigPath = filepath.Join(root, "shortcuts.json")
	}
	prefs := defaultShortcuts()
	if root != "" {
		var err error
		prefs, err = readShortcuts(root)
		if err != nil {
			item.Status = "error"
			item.Summary = err.Error()
			return item
		}
	}
	delivery := prefs.effectiveToastDelivery()
	soundLabel := "off"
	if prefs.SoundEnabled {
		soundLabel = "on"
	}
	if delivery == "off" && !prefs.SoundEnabled {
		item.Status = "disabled"
	} else {
		item.Status = "ready"
	}
	soundEnabled := prefs.SoundEnabled
	item.ToastDelivery = delivery
	item.ToastDelaySec = prefs.ToastDelaySeconds
	item.SoundEnabled = &soundEnabled
	item.Summary = fmt.Sprintf("Toast: %s · Delay: %ds · Sound: %s", delivery, prefs.ToastDelaySeconds, soundLabel)
	item.Details = []string{
		"Toast delivery: " + delivery + " (off / herdr / terminal / system)",
		fmt.Sprintf("Toast delay: %ds", prefs.ToastDelaySeconds),
		"Notification sound: " + soundLabel,
		"Action: cycle toast delivery/delay or toggle sound via updateHerdrNotificationPreferences (hot-reloads Herdr config).",
	}
	item.FixLabel = "Configure notifications"
	return item
}

func parseHerdrNotifBridge(b hookBridgeItem) (delivery string, delay int, sound bool) {
	if b.ToastDelivery != "" || b.SoundEnabled != nil {
		delivery = strings.ToLower(strings.TrimSpace(b.ToastDelivery))
		if delivery == "" {
			delivery = "off"
		}
		delay = max(0, b.ToastDelaySec)
		if b.SoundEnabled != nil {
			sound = *b.SoundEnabled
		}
		return delivery, delay, sound
	}
	delivery = "off"
	delay = 0
	sound = false
	for _, line := range append([]string{b.Summary}, b.Details...) {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "toast delivery:") || strings.Contains(lower, "toast:") {
			for _, d := range []string{"system", "terminal", "herdr", "off"} {
				if strings.Contains(lower, "delivery: "+d) || strings.Contains(lower, "toast: "+d) {
					delivery = d
					break
				}
			}
		}
		if idx := strings.Index(lower, "delay:"); idx >= 0 {
			rest := strings.TrimSpace(lower[idx+len("delay:"):])
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				numStr := strings.TrimSuffix(strings.TrimSuffix(fields[0], "s"), ",")
				if v, err := strconv.Atoi(numStr); err == nil && v >= 0 {
					delay = v
				}
			}
		}
		if strings.Contains(lower, "sound: on") {
			sound = true
		} else if strings.Contains(lower, "sound: off") {
			sound = false
		}
	}
	return delivery, delay, sound
}

func nextToastDelivery(cur string) string {
	order := []string{"off", "herdr", "terminal", "system"}
	idx := slices.Index(order, cur)
	if idx < 0 {
		return "herdr"
	}
	return order[(idx+1)%len(order)]
}

func hookInspectionWorkDir(scope extensionScope, fallback string) string {
	if dir := scope.normalizedProjectDir(); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	if fallback != "" {
		if info, err := os.Stat(fallback); err == nil && info.IsDir() {
			return fallback
		}
	}
	return "."
}

// repairHookBridge performs a targeted, safe repair for a Partition 1 system
// bridge (Codex Herdr identity hooks + features.hooks, AGY Herdr identity hook,
// or Codex isolated statusline MCP stub).
func repairHookBridge(ctx context.Context, bridgeID string, scope extensionScope, herdrBin string, codexEnv *profileClientEnvironment, agyConfigDir string, env []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv := env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}

	switch bridgeID {
	case hookBridgeIDHerdrIdentityCodex:
		if strings.TrimSpace(herdrBin) == "" {
			return errors.New("Herdr binary is required to repair Codex identity hooks")
		}
		if codexEnv == nil || strings.TrimSpace(codexEnv.Home) == "" {
			return errors.New("Codex profile environment is required to repair Codex identity hooks")
		}
		runEnv := codexEnv.Environment
		if len(runEnv) == 0 {
			runEnv = baseEnv
		}
		home := codexEnv.Home
		runEnv = replaceEnvironment(runEnv, map[string]*string{"CODEX_HOME": &home})
		if err := os.MkdirAll(home, 0700); err != nil {
			return err
		}
		workDir := hookInspectionWorkDir(scope, home)
		runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(runCtx, herdrBin, "integration", "install", "codex")
		cmd.Env = runEnv
		cmd.Dir = workDir
		if err := cmd.Run(); err != nil {
			return errors.New("Herdr could not install Codex identity hooks in this Profile")
		}
		enabled, err := codexHooksEnabled(home)
		if err != nil {
			return err
		}
		if enabled == nil || !*enabled {
			if err := enableCodexHooksInConfig(home); err != nil {
				return fmt.Errorf("enable features.hooks in config.toml: %w", err)
			}
		}
		current, statusErr := codexIntegrationStatus(herdrBin, workDir, runEnv)
		enabled, cfgErr := codexHooksEnabled(home)
		if statusErr != nil || cfgErr != nil || !current || enabled == nil || !*enabled {
			return errors.New("Codex identity hook repair could not be verified")
		}
		return nil

	case hookBridgeIDHerdrIdentityAGY:
		if strings.TrimSpace(herdrBin) == "" {
			return errors.New("Herdr binary is required to repair Antigravity identity hooks")
		}
		runEnv := baseEnv
		if agyConfigDir == "" {
			if fromEnv := environmentValue(runEnv, "ANTIGRAVITY_CLI_CONFIG_DIR"); fromEnv != "" {
				agyConfigDir = fromEnv
			} else if home := environmentValue(runEnv, "HOME"); home != "" {
				agyConfigDir = agyConfigDirectory(home)
			}
		}
		if strings.TrimSpace(agyConfigDir) == "" {
			return errors.New("Antigravity config directory is required")
		}
		if _, ok := hookLookPathInEnv("python3", runEnv); !ok {
			return errors.New("Antigravity recovery requires Python 3 on PATH; install Python 3 first")
		}
		cfg := agyConfigDir
		runEnv = replaceEnvironment(runEnv, map[string]*string{"ANTIGRAVITY_CLI_CONFIG_DIR": &cfg})
		for _, file := range []string{filepath.Join(cfg, "hooks.json"), filepath.Join(cfg, "hooks", "herdr-agent-state.sh")} {
			if info, err := os.Lstat(file); !os.IsNotExist(err) && (err != nil || !info.Mode().IsRegular()) {
				return errors.New("Antigravity hook path is not a regular file; repair the shared configuration")
			}
		}
		if err := os.MkdirAll(cfg, 0700); err != nil {
			return errors.New("could not initialize Antigravity config directory")
		}
		workDir := hookInspectionWorkDir(scope, cfg)
		runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(runCtx, herdrBin, "integration", "install", agyIntegrationCommand)
		cmd.Env = runEnv
		cmd.Dir = workDir
		if err := cmd.Run(); err != nil {
			return errors.New("Herdr could not install Antigravity identity hooks")
		}
		if ready, err := agyIntegrationReady(herdrBin, workDir, runEnv); err != nil || !ready {
			return errors.New("Antigravity PreInvocation hook could not be verified after installation")
		}
		return nil

	case hookBridgeIDHarborStatusCodex:
		if codexEnv == nil || strings.TrimSpace(codexEnv.Home) == "" {
			return errors.New("Codex profile environment is required to repair the statusline stub")
		}
		if codexEnv.Kind != profileIsolated {
			return errors.New("statusline MCP stub is only managed for isolated Codex profiles; existing user config.toml is untouched")
		}
		harborBin, err := resolveHarborStatusLineExecutable()
		if err != nil {
			return err
		}
		return ensureIsolatedCodexStatusLineMCPStub(*codexEnv, harborBin)

	default:
		return fmt.Errorf("bridge %q cannot be repaired automatically", bridgeID)
	}
}

// enableCodexHooksInConfig losslessly updates or adds features.hooks = true in
// $CODEX_HOME/config.toml while preserving unrelated keys, sections, and comments.
func enableCodexHooksInConfig(codexHome string) error {
	if strings.TrimSpace(codexHome) == "" {
		return errors.New("Codex home is required")
	}
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		return err
	}
	configPath := filepath.Join(codexHome, "config.toml")
	var existing string
	info, err := os.Lstat(configPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > clientHookConfigMaxBytes {
			return errors.New("Codex config.toml is not a regular readable file")
		}
		data, readErr := os.ReadFile(configPath)
		if readErr != nil {
			return readErr
		}
		existing = string(data)
		if _, decErr := toml.Decode(existing, new(map[string]any)); decErr != nil {
			return errors.New("Codex config.toml is invalid TOML")
		}
	}

	updated := setTOMLFeaturesHooksTrue(existing)
	var verify struct {
		Features struct {
			Hooks *bool `toml:"hooks"`
		} `toml:"features"`
	}
	if _, decErr := toml.Decode(updated, &verify); decErr != nil || verify.Features.Hooks == nil || !*verify.Features.Hooks {
		return errors.New("could not safely set features.hooks = true in config.toml")
	}
	return writeStateFile(configPath, []byte(updated))
}

func setTOMLFeaturesHooksTrue(existing string) string {
	if strings.TrimSpace(existing) == "" {
		return "[features]\nhooks = true\n"
	}
	lines := strings.Split(strings.TrimRight(existing, "\n"), "\n")

	// 1. Look for an existing [features] table.
	featuresStart := -1
	featuresEnd := len(lines)
	for i, line := range lines {
		header := stripTOMLComment(strings.TrimSpace(line))
		if header == "[features]" {
			featuresStart = i
			featuresEnd = len(lines)
			for j := i + 1; j < len(lines); j++ {
				if strings.HasPrefix(strings.TrimSpace(lines[j]), "[") {
					featuresEnd = j
					break
				}
			}
			break
		}
	}
	if featuresStart >= 0 {
		for i := featuresStart + 1; i < featuresEnd; i++ {
			trimmed := stripTOMLComment(strings.TrimSpace(lines[i]))
			if key, _, ok := strings.Cut(trimmed, "="); ok && strings.TrimSpace(key) == "hooks" {
				lines[i] = "hooks = true"
				return strings.Join(lines, "\n") + "\n"
			}
		}
		out := make([]string, 0, len(lines)+1)
		out = append(out, lines[:featuresStart+1]...)
		out = append(out, "hooks = true")
		out = append(out, lines[featuresStart+1:]...)
		return strings.Join(out, "\n") + "\n"
	}

	// 2. Check for top-level dotted features.hooks before the first section.
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			break
		}
		clean := stripTOMLComment(trimmed)
		if key, _, ok := strings.Cut(clean, "="); ok && strings.TrimSpace(key) == "features.hooks" {
			lines[i] = "features.hooks = true"
			return strings.Join(lines, "\n") + "\n"
		}
	}

	// 3. Append a new [features] section.
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, "[features]", "hooks = true")
	return strings.Join(lines, "\n") + "\n"
}

func stripTOMLComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inDouble {
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == '#' && !inSingle && !inDouble {
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

// scanClientHooksForScope scans native hooks.json files for AGY and/or Codex
// according to scope, skipping protected Herdr recovery hooks and running
// static command executability checks on each command handler.
func scanClientHooksForScope(scope extensionScope, userHome, codexHome, agyConfigDir string, env []string) ([]clientHookItem, []string) {
	baseEnv := env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	if userHome == "" {
		userHome = environmentValue(baseEnv, "HOME")
	}
	if agyConfigDir == "" {
		if fromEnv := environmentValue(baseEnv, "ANTIGRAVITY_CLI_CONFIG_DIR"); fromEnv != "" {
			agyConfigDir = fromEnv
		} else if userHome != "" {
			agyConfigDir = agyConfigDirectory(userHome)
		}
	}
	if codexHome == "" {
		if fromEnv := environmentValue(baseEnv, "CODEX_HOME"); fromEnv != "" {
			codexHome = fromEnv
		} else if userHome != "" {
			codexHome = filepath.Join(userHome, ".codex")
		}
	}

	includeAGY := scope.EnvKind == extEnvAGY || scope.EnvKind == extEnvShared || scope.EnvKind == ""
	includeCodex := scope.EnvKind == extEnvCodex || scope.EnvKind == extEnvShared || scope.EnvKind == ""
	projectDir := scope.normalizedProjectDir()

	var items []clientHookItem
	var warnings []string

	if includeAGY {
		seenPaths := map[string]struct{}{}
		scanAGYFile := func(path, source string, readOnly bool) {
			if strings.TrimSpace(path) == "" {
				return
			}
			canon := canonicalHookPath(path)
			if _, dup := seenPaths[canon]; dup {
				return
			}
			if _, err := os.Stat(path); os.IsNotExist(err) {
				return
			}
			seenPaths[canon] = struct{}{}
			parsed, warn := parseAGYHooksFile(path, source, readOnly, userHome, baseEnv)
			items = append(items, parsed...)
			if warn != "" {
				warnings = append(warnings, warn)
			}
		}

		if agyConfigDir != "" {
			scanAGYFile(filepath.Join(agyConfigDir, "hooks.json"), "global", false)
		}
		if projectDir != "" {
			scanAGYFile(filepath.Join(projectDir, ".agents", "hooks.json"), "project", false)
			scanAGYFile(filepath.Join(projectDir, ".gemini", "hooks.json"), "project", false)
		}

		pluginEnabledOverrides := readAGYPluginEnablement(agyConfigDir)
		pluginRoots := []string{}
		if agyConfigDir != "" {
			pluginRoots = append(pluginRoots, filepath.Join(agyConfigDir, "plugins"))
		}
		if projectDir != "" {
			pluginRoots = append(pluginRoots, filepath.Join(projectDir, ".agents", "plugins"))
		}
		for _, pluginsRoot := range pluginRoots {
			entries, err := os.ReadDir(pluginsRoot)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				dirName := entry.Name()
				if strings.HasPrefix(dirName, ".") {
					continue
				}
				pluginDir := filepath.Join(pluginsRoot, dirName)
				info, statErr := os.Stat(pluginDir)
				if statErr != nil || !info.IsDir() {
					continue
				}
				displayName, enabled := isAGYPluginEnabled(pluginDir, dirName, pluginEnabledOverrides)
				if !enabled {
					continue
				}
				scanAGYFile(filepath.Join(pluginDir, "hooks.json"), "Plugin:"+displayName, true)
			}
		}
	}

	if includeCodex {
		seenPaths := map[string]struct{}{}
		scanCodexFile := func(path, source string) {
			if strings.TrimSpace(path) == "" {
				return
			}
			canon := canonicalHookPath(path)
			if _, dup := seenPaths[canon]; dup {
				return
			}
			if _, err := os.Stat(path); os.IsNotExist(err) {
				return
			}
			seenPaths[canon] = struct{}{}
			parsed, warn := parseCodexHooksFile(path, source, userHome, baseEnv)
			items = append(items, parsed...)
			if warn != "" {
				warnings = append(warnings, warn)
			}
		}

		if codexHome != "" {
			source := "profile"
			if userHome != "" && filepath.Clean(codexHome) == filepath.Clean(filepath.Join(userHome, ".codex")) {
				source = "global"
			}
			scanCodexFile(filepath.Join(codexHome, "hooks.json"), source)
		}
		if projectDir != "" {
			scanCodexFile(filepath.Join(projectDir, ".codex", "hooks.json"), "project")
		}
	}

	return items, warnings
}

func canonicalHookPath(path string) string {
	cleaned := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	return cleaned
}

func readAGYPluginEnablement(agyConfigDir string) map[string]bool {
	result := map[string]bool{}
	if strings.TrimSpace(agyConfigDir) == "" {
		return result
	}
	path := filepath.Join(agyConfigDir, "config.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > clientHookConfigMaxBytes {
		return result
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return result
	}
	var cfg struct {
		Plugins map[string]struct {
			Enabled *bool `json:"enabled"`
		} `json:"plugins"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return result
	}
	for name, entry := range cfg.Plugins {
		if entry.Enabled != nil {
			result[name] = *entry.Enabled
		}
	}
	return result
}

func isAGYPluginEnabled(pluginDir, dirName string, overrides map[string]bool) (displayName string, enabled bool) {
	displayName = dirName
	manifestDisabled := false
	manifestPath := filepath.Join(pluginDir, "plugin.json")
	if info, err := os.Lstat(manifestPath); err == nil && info.Mode().IsRegular() && info.Size() <= clientHookConfigMaxBytes {
		if data, err := os.ReadFile(manifestPath); err == nil {
			var manifest struct {
				Name     string `json:"name"`
				Disabled bool   `json:"disabled"`
			}
			if json.Unmarshal(data, &manifest) == nil {
				if strings.TrimSpace(manifest.Name) != "" {
					displayName = strings.TrimSpace(manifest.Name)
				}
				manifestDisabled = manifest.Disabled
			}
		}
	}
	if override, ok := overrides[dirName]; ok {
		return displayName, override
	}
	if override, ok := overrides[displayName]; ok {
		return displayName, override
	}
	return displayName, !manifestDisabled
}

type rawHookHandler struct {
	Type          string `json:"type"`
	Command       string `json:"command"`
	Timeout       int    `json:"timeout"`
	Name          string `json:"name"`
	StatusMessage string `json:"statusMessage"`
	Description   string `json:"description"`
}

type rawHookMatcherGroup struct {
	Matcher string           `json:"matcher"`
	Hooks   []rawHookHandler `json:"hooks"`
}

func parseAGYHooksFile(path, source string, readOnly bool, userHome string, env []string) ([]clientHookItem, string) {
	data, err := readHookConfigFile(path)
	if err != nil {
		return nil, fmt.Sprintf("AGY %s (%s): %v", source, path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, ""
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Sprintf("AGY hooks.json parse error (%s): %v", path, err)
	}

	names := make([]string, 0, len(top))
	for name := range top {
		names = append(names, name)
	}
	sort.Strings(names)

	hooksDir := filepath.Dir(path)
	var items []clientHookItem
	for _, hookName := range names {
		// Protect Herdr system recovery hooks (surfaced in Partition 1).
		if strings.EqualFold(strings.TrimSpace(hookName), "Herdr") {
			continue
		}
		var hookObj map[string]json.RawMessage
		if err := json.Unmarshal(top[hookName], &hookObj); err != nil {
			continue
		}
		enabled := true
		if rawEnabled, ok := hookObj["enabled"]; ok {
			var b bool
			if json.Unmarshal(rawEnabled, &b) == nil {
				enabled = b
			}
		}
		eventNames := make([]string, 0, len(hookObj))
		for k := range hookObj {
			if k == "enabled" || k == "description" {
				continue
			}
			eventNames = append(eventNames, k)
		}
		sort.Strings(eventNames)

		for _, event := range eventNames {
			entries := parseEventEntries(hookObj[event])
			for idx, entry := range entries {
				hookType := strings.TrimSpace(entry.handler.Type)
				if hookType == "" {
					hookType = "command"
				}
				cmd := strings.TrimSpace(entry.handler.Command)
				var resolvedBinary, warn string
				if hookType == "command" {
					health := inspectHookCommandHealth(cmd, hooksDir, userHome, env)
					resolvedBinary = health.ResolvedBinary
					if !health.ScriptOK {
						warn = health.HealthWarn
					}
				}
				items = append(items, clientHookItem{
					ID:             fmt.Sprintf("agy:%s:%s:%s:%d", source, hookName, event, idx),
					Name:           hookName,
					Client:         agyClient,
					Event:          event,
					Matcher:        entry.matcher,
					Type:           hookType,
					Command:        cmd,
					ResolvedBinary: resolvedBinary,
					Source:         source,
					ConfigPath:     path,
					Enabled:        enabled,
					Toggleable:     !readOnly,
					ReadOnly:       readOnly,
					Warning:        warn,
					TimeoutSeconds: entry.handler.Timeout,
				})
			}
		}
	}
	return items, ""
}

func parseCodexHooksFile(path, source, userHome string, env []string) ([]clientHookItem, string) {
	data, err := readHookConfigFile(path)
	if err != nil {
		return nil, fmt.Sprintf("Codex %s (%s): %v", source, path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, ""
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Sprintf("Codex hooks.json parse error (%s): %v", path, err)
	}

	eventsMap := top
	if rawHooks, ok := top["hooks"]; ok {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(rawHooks, &nested); err == nil {
			eventsMap = nested
		}
	}

	eventNames := make([]string, 0, len(eventsMap))
	for ev := range eventsMap {
		if ev == "version" || ev == "description" {
			continue
		}
		eventNames = append(eventNames, ev)
	}
	sort.Strings(eventNames)

	hooksDir := filepath.Dir(path)
	var items []clientHookItem
	for _, event := range eventNames {
		entries := parseEventEntries(eventsMap[event])
		for idx, entry := range entries {
			cmd := strings.TrimSpace(entry.handler.Command)
			name := codexHookEntryName(entry.handler, event, idx)
			// Skip Herdr recovery hooks so users cannot accidentally delete them.
			if isHerdrSystemHookCommand(name, cmd) {
				continue
			}
			hookType := strings.TrimSpace(entry.handler.Type)
			if hookType == "" {
				hookType = "command"
			}
			var resolvedBinary, warn string
			if hookType == "command" {
				health := inspectHookCommandHealth(cmd, hooksDir, userHome, env)
				resolvedBinary = health.ResolvedBinary
				if !health.ScriptOK {
					warn = health.HealthWarn
				}
			}
			items = append(items, clientHookItem{
				ID:             formatCodexHookID(event, entry.groupIndex, entry.handlerIndex),
				Name:           name,
				Client:         "codex",
				Event:          event,
				Matcher:        entry.matcher,
				Type:           hookType,
				Command:        cmd,
				ResolvedBinary: resolvedBinary,
				Source:         source,
				ConfigPath:     path,
				Enabled:        true,
				Toggleable:     false,
				ReadOnly:       false,
				Warning:        warn,
				TimeoutSeconds: entry.handler.Timeout,
			})
		}
	}
	return items, ""
}

const codexHookIDPrefix = "codex-hook:"

type codexHookSelector struct {
	Event        string
	GroupIndex   int
	HandlerIndex int
}

func formatCodexHookID(event string, groupIndex, handlerIndex int) string {
	return fmt.Sprintf("%s%s:%d:%d", codexHookIDPrefix, event, groupIndex, handlerIndex)
}

func parseCodexHookID(id string) (codexHookSelector, bool) {
	if !strings.HasPrefix(id, codexHookIDPrefix) {
		return codexHookSelector{}, false
	}
	rest := strings.TrimPrefix(id, codexHookIDPrefix)
	lastColon := strings.LastIndexByte(rest, ':')
	if lastColon <= 0 || lastColon == len(rest)-1 {
		return codexHookSelector{}, false
	}
	hIdx, err := strconv.Atoi(rest[lastColon+1:])
	if err != nil || hIdx < 0 {
		return codexHookSelector{}, false
	}
	beforeHandler := rest[:lastColon]
	prevColon := strings.LastIndexByte(beforeHandler, ':')
	if prevColon <= 0 || prevColon == len(beforeHandler)-1 {
		return codexHookSelector{}, false
	}
	gIdx, err := strconv.Atoi(beforeHandler[prevColon+1:])
	if err != nil || gIdx < 0 {
		return codexHookSelector{}, false
	}
	event := beforeHandler[:prevColon]
	if strings.TrimSpace(event) == "" {
		return codexHookSelector{}, false
	}
	return codexHookSelector{
		Event:        event,
		GroupIndex:   gIdx,
		HandlerIndex: hIdx,
	}, true
}

type parsedHookEntry struct {
	matcher      string
	handler      rawHookHandler
	groupIndex   int
	handlerIndex int
	isGrouped    bool
}

func parseEventEntries(raw json.RawMessage) []parsedHookEntry {
	var elems []json.RawMessage
	if err := json.Unmarshal(raw, &elems); err != nil {
		return nil
	}
	var out []parsedHookEntry
	for gIdx, elem := range elems {
		var probe map[string]json.RawMessage
		if json.Unmarshal(elem, &probe) != nil {
			continue
		}
		if _, hasHooks := probe["hooks"]; hasHooks {
			var group rawHookMatcherGroup
			if json.Unmarshal(elem, &group) == nil {
				for hIdx, h := range group.Hooks {
					out = append(out, parsedHookEntry{
						matcher:      strings.TrimSpace(group.Matcher),
						handler:      h,
						groupIndex:   gIdx,
						handlerIndex: hIdx,
						isGrouped:    true,
					})
				}
			}
			continue
		}
		var handler rawHookHandler
		if json.Unmarshal(elem, &handler) == nil {
			if strings.TrimSpace(handler.Command) != "" || strings.TrimSpace(handler.Type) != "" {
				out = append(out, parsedHookEntry{
					handler:      handler,
					groupIndex:   gIdx,
					handlerIndex: 0,
					isGrouped:    false,
				})
			}
		}
	}
	return out
}

func codexHookEntryName(h rawHookHandler, event string, idx int) string {
	for _, candidate := range []string{h.Name, h.StatusMessage, h.Description} {
		if s := strings.TrimSpace(candidate); s != "" {
			return s
		}
	}
	tokens := splitShellWords(strings.TrimSpace(h.Command))
	for _, tok := range tokens {
		if strings.Contains(tok, "=") && !strings.HasPrefix(tok, "/") && !strings.HasPrefix(tok, ".") {
			continue
		}
		base := filepath.Base(tok)
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	return fmt.Sprintf("%s-%d", event, idx+1)
}

func isHerdrSystemHookCommand(name, command string) bool {
	if strings.EqualFold(strings.TrimSpace(name), "herdr") {
		return true
	}
	lower := strings.ToLower(command)
	if strings.Contains(lower, "herdr-agent-state") ||
		strings.Contains(lower, "herdr_agent_state") ||
		strings.Contains(lower, "herdr-hook") ||
		strings.Contains(lower, "herdr_hook") {
		return true
	}
	if strings.Contains(lower, "herdr") && (strings.Contains(lower, "integration") || strings.Contains(lower, "agent-state")) {
		return true
	}
	return false
}

func readHookConfigFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if info.Size() > clientHookConfigMaxBytes {
		return nil, errors.New("file exceeds 1 MiB limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, clientHookConfigMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > clientHookConfigMaxBytes {
		return nil, errors.New("file exceeds 1 MiB limit")
	}
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), nil
}

// checkHookCommandHealth validates that a command hook's target script or
// executable exists and is runnable. Relative paths resolve against
// hooksJSONDir, ~/ paths against userHome, and bare names against PATH in env.
func checkHookCommandHealth(command, hooksJSONDir, userHome string, env []string) (bool, string) {
	h := inspectHookCommandHealth(command, hooksJSONDir, userHome, env)
	return h.ScriptOK, h.HealthWarn
}

func inspectHookCommandHealth(command, hooksJSONDir, userHome string, env []string) hookCommandHealth {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return hookCommandHealth{ScriptOK: false, HealthWarn: "hook command is empty"}
	}
	tokens := splitShellWords(trimmed)
	idx := 0
	for idx < len(tokens) && isShellEnvAssignment(tokens[idx]) {
		idx++
	}
	if idx >= len(tokens) {
		return hookCommandHealth{ScriptOK: false, HealthWarn: "hook command has no executable"}
	}
	first := tokens[idx]
	if userHome == "" {
		userHome = environmentValue(env, "HOME")
	}
	if userHome == "" {
		userHome, _ = os.UserHomeDir()
	}

	// Path-based executable (./script.sh, ../script.sh, ~/script.sh, /abs/script.sh, dir/script.sh).
	if isExplicitPathToken(first) {
		resolved := resolveHookPathToken(first, hooksJSONDir, userHome)
		info, err := os.Stat(resolved)
		if os.IsNotExist(err) {
			return hookCommandHealth{ResolvedBinary: resolved, ScriptOK: false, HealthWarn: fmt.Sprintf("script not found: %s", resolved)}
		}
		if err != nil {
			return hookCommandHealth{ResolvedBinary: resolved, ScriptOK: false, HealthWarn: fmt.Sprintf("cannot access script %s: %v", resolved, err)}
		}
		if info.IsDir() {
			return hookCommandHealth{ResolvedBinary: resolved, ScriptOK: false, HealthWarn: fmt.Sprintf("script path is a directory: %s", resolved)}
		}
		if info.Mode()&0111 == 0 {
			return hookCommandHealth{ResolvedBinary: resolved, ScriptOK: false, HealthWarn: fmt.Sprintf("script is not executable: %s", resolved)}
		}
		return hookCommandHealth{ResolvedBinary: resolved, ScriptOK: true}
	}

	// Bare command name: look up on PATH or accept POSIX shell builtins.
	resolvedBin, found := hookLookPathInEnv(first, env)
	if !found {
		if isPOSIXShellBuiltin(first) {
			return hookCommandHealth{ResolvedBinary: first, ScriptOK: true}
		}
		return hookCommandHealth{ScriptOK: false, HealthWarn: fmt.Sprintf("command %q not found on PATH", first)}
	}

	// If invoking an interpreter with a script path argument (e.g. "bash ./guard.sh" or "python3 ~/hook.py"),
	// verify the referenced script file exists.
	if isScriptInterpreter(first) {
		if scriptArg := findInterpreterScriptArg(tokens[idx+1:]); scriptArg != "" {
			resolvedScript := resolveHookPathToken(scriptArg, hooksJSONDir, userHome)
			info, err := os.Stat(resolvedScript)
			if os.IsNotExist(err) {
				return hookCommandHealth{ResolvedBinary: resolvedBin, ScriptOK: false, HealthWarn: fmt.Sprintf("script not found: %s", resolvedScript)}
			}
			if err != nil {
				return hookCommandHealth{ResolvedBinary: resolvedBin, ScriptOK: false, HealthWarn: fmt.Sprintf("cannot access script %s: %v", resolvedScript, err)}
			}
			if info.IsDir() {
				return hookCommandHealth{ResolvedBinary: resolvedBin, ScriptOK: false, HealthWarn: fmt.Sprintf("script path is a directory: %s", resolvedScript)}
			}
		}
	}

	return hookCommandHealth{ResolvedBinary: resolvedBin, ScriptOK: true}
}

func isShellEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 && !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func isExplicitPathToken(tok string) bool {
	return strings.HasPrefix(tok, "/") ||
		strings.HasPrefix(tok, "./") ||
		strings.HasPrefix(tok, "../") ||
		tok == "~" ||
		strings.HasPrefix(tok, "~/") ||
		strings.Contains(tok, "/")
}

func resolveHookPathToken(tok, hooksJSONDir, userHome string) string {
	if tok == "~" && userHome != "" {
		return filepath.Clean(userHome)
	}
	if strings.HasPrefix(tok, "~/") && userHome != "" {
		return filepath.Join(userHome, tok[2:])
	}
	if filepath.IsAbs(tok) {
		return filepath.Clean(tok)
	}
	if hooksJSONDir != "" {
		return filepath.Join(hooksJSONDir, tok)
	}
	return filepath.Clean(tok)
}

func isPOSIXShellBuiltin(name string) bool {
	switch name {
	case ":", "true", "false", "echo", "printf", "test", "[", "exit":
		return true
	default:
		return false
	}
}

func isScriptInterpreter(name string) bool {
	base := filepath.Base(name)
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh", "python", "python3", "node", "ruby", "perl", "bun", "deno":
		return true
	default:
		return false
	}
}

func findInterpreterScriptArg(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-c" || arg == "-e" || arg == "-m" || arg == "--eval" || arg == "--command" {
			return ""
		}
		if arg == "--" {
			if i+1 < len(args) {
				next := args[i+1]
				if looksLikeScriptPath(next) {
					return next
				}
			}
			return ""
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if looksLikeScriptPath(arg) {
			return arg
		}
		return ""
	}
	return ""
}

func looksLikeScriptPath(arg string) bool {
	if isExplicitPathToken(arg) {
		return true
	}
	lower := strings.ToLower(arg)
	for _, ext := range []string{".sh", ".bash", ".zsh", ".py", ".js", ".mjs", ".cjs", ".ts", ".rb", ".pl"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func hookLookPathInEnv(binary string, env []string) (string, bool) {
	if strings.TrimSpace(binary) == "" {
		return "", false
	}
	if filepath.IsAbs(binary) || strings.Contains(binary, "/") {
		if isExecutableFile(binary) {
			return binary, true
		}
		return "", false
	}
	pathEnv := ""
	if env != nil {
		pathEnv = environmentValue(env, "PATH")
	} else {
		pathEnv = os.Getenv("PATH")
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, binary)
		if isExecutableFile(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func splitShellWords(s string) []string {
	var words []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false
	escaped := false

	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			inToken = true
			escaped = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < len(s) {
				escaped = true
			} else if c == '"' {
				inDouble = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
			inToken = true
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				words = append(words, cur.String())
				cur.Reset()
				inToken = false
			}
		case ';', '|', '&':
			if inToken {
				words = append(words, cur.String())
				cur.Reset()
				inToken = false
			}
			return words
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if inToken {
		words = append(words, cur.String())
	}
	return words
}

// toggleAGYHookEnabled losslessly updates the top-level "enabled" boolean on a
// named AGY hook in hooks.json while preserving all other hooks and fields.
func toggleAGYHookEnabled(hooksJSONPath, hookName string, enabled bool) error {
	hooksJSONPath = strings.TrimSpace(hooksJSONPath)
	hookName = strings.TrimSpace(hookName)
	if hooksJSONPath == "" || hookName == "" {
		return errors.New("hooks.json path and hook name are required")
	}
	if strings.EqualFold(hookName, "Herdr") {
		return errors.New("Herdr system recovery hook cannot be toggled here; manage it in System Bridges")
	}
	data, err := readHookConfigFile(hooksJSONPath)
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("invalid hooks.json: %w", err)
	}
	rawHook, ok := top[hookName]
	if !ok {
		return fmt.Errorf("hook %q not found in %s", hookName, hooksJSONPath)
	}
	var hookObj map[string]json.RawMessage
	if err := json.Unmarshal(rawHook, &hookObj); err != nil {
		return fmt.Errorf("hook %q is not a JSON object: %w", hookName, err)
	}
	hookObj["enabled"] = json.RawMessage(strconv.FormatBool(enabled))
	encodedHook, err := json.Marshal(hookObj)
	if err != nil {
		return err
	}
	top[hookName] = json.RawMessage(encodedHook)
	return writeFormattedHooksJSON(hooksJSONPath, top)
}

// removeClientHookItem removes the exact hook item identified by item.
// For Codex items it parses the deterministic codex-hook:<event>:<group>:<handler>
// coordinate from item.ID and validates event/command/Herdr-protection before
// removing only that single handler losslessly.
func removeClientHookItem(item clientHookItem) error {
	if strings.EqualFold(strings.TrimSpace(item.Client), "codex") {
		sel, ok := parseCodexHookID(strings.TrimSpace(item.ID))
		if !ok {
			return fmt.Errorf("invalid Codex hook selector %q", item.ID)
		}
		if ev := strings.TrimSpace(item.Event); ev != "" && sel.Event != ev {
			return fmt.Errorf("Codex hook selector event %q does not match item event %q", sel.Event, ev)
		}
		return removeCodexHookBySelector(item.ConfigPath, sel, strings.TrimSpace(item.Command))
	}
	return removeClientHook(item.ConfigPath, item.Name)
}

// removeClientHook safely removes a named AGY hook entry or a Codex hook
// identified by a codex-hook:<event>:<groupIndex>:<handlerIndex> selector (or a
// unique plain Codex hook name) while refusing to delete protected Herdr system hooks.
func removeClientHook(hooksJSONPath, hookName string) error {
	hooksJSONPath = strings.TrimSpace(hooksJSONPath)
	hookName = strings.TrimSpace(hookName)
	if hooksJSONPath == "" || hookName == "" {
		return errors.New("hooks.json path and hook name are required")
	}
	if strings.EqualFold(hookName, "Herdr") {
		return errors.New("Herdr system recovery hook cannot be removed here")
	}
	if sel, ok := parseCodexHookID(hookName); ok {
		return removeCodexHookBySelector(hooksJSONPath, sel, "")
	}

	data, err := readHookConfigFile(hooksJSONPath)
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("invalid hooks.json: %w", err)
	}
	if hookName != "hooks" {
		if _, ok := top[hookName]; ok {
			delete(top, hookName)
			return writeFormattedHooksJSON(hooksJSONPath, top)
		}
	}

	// Codex fallback by display name: only remove when the name uniquely resolves
	// to a single non-Herdr handler, avoiding accidental multi-handler deletion.
	eventsMap := top
	if rawHooks, hasHooks := top["hooks"]; hasHooks {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(rawHooks, &nested); err == nil {
			eventsMap = nested
		}
	}
	var matches []codexHookSelector
	for event, rawArr := range eventsMap {
		if event == "version" || event == "description" {
			continue
		}
		entries := parseEventEntries(rawArr)
		for idx, entry := range entries {
			entryName := codexHookEntryName(entry.handler, event, idx)
			if entryName != hookName {
				continue
			}
			if isHerdrSystemHookCommand(entryName, entry.handler.Command) {
				return errors.New("Herdr system recovery hook cannot be removed here")
			}
			matches = append(matches, codexHookSelector{
				Event:        event,
				GroupIndex:   entry.groupIndex,
				HandlerIndex: entry.handlerIndex,
			})
		}
	}
	if len(matches) == 0 {
		return fmt.Errorf("hook %q not found in %s", hookName, hooksJSONPath)
	}
	if len(matches) > 1 {
		return fmt.Errorf("Codex hook name %q matches %d handlers in %s; remove by exact hook selector", hookName, len(matches), hooksJSONPath)
	}
	return removeCodexHookBySelector(hooksJSONPath, matches[0], "")
}

func removeCodexHookBySelector(hooksJSONPath string, sel codexHookSelector, expectedCommand string) error {
	hooksJSONPath = strings.TrimSpace(hooksJSONPath)
	if hooksJSONPath == "" {
		return errors.New("hooks.json path is required")
	}
	data, err := readHookConfigFile(hooksJSONPath)
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("invalid hooks.json: %w", err)
	}

	nestedHooks := false
	eventsMap := top
	if rawHooks, hasHooks := top["hooks"]; hasHooks {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(rawHooks, &nested); err == nil {
			eventsMap = nested
			nestedHooks = true
		}
	}

	rawArr, ok := eventsMap[sel.Event]
	if !ok {
		return fmt.Errorf("Codex hook event %q not found in %s", sel.Event, hooksJSONPath)
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(rawArr, &elems); err != nil {
		return fmt.Errorf("invalid Codex hooks array for event %q in %s: %w", sel.Event, hooksJSONPath, err)
	}
	if sel.GroupIndex < 0 || sel.GroupIndex >= len(elems) {
		return fmt.Errorf("Codex hook %s not found in %s", formatCodexHookID(sel.Event, sel.GroupIndex, sel.HandlerIndex), hooksJSONPath)
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(elems[sel.GroupIndex], &probe); err != nil {
		return fmt.Errorf("invalid Codex hook entry at %s:%d in %s: %w", sel.Event, sel.GroupIndex, hooksJSONPath, err)
	}

	if rawSubHooks, hasSubHooks := probe["hooks"]; hasSubHooks {
		var rawHandlers []json.RawMessage
		if err := json.Unmarshal(rawSubHooks, &rawHandlers); err != nil {
			return fmt.Errorf("invalid Codex matcher group hooks at %s:%d in %s: %w", sel.Event, sel.GroupIndex, hooksJSONPath, err)
		}
		if sel.HandlerIndex < 0 || sel.HandlerIndex >= len(rawHandlers) {
			return fmt.Errorf("Codex hook %s not found in %s", formatCodexHookID(sel.Event, sel.GroupIndex, sel.HandlerIndex), hooksJSONPath)
		}
		var target rawHookHandler
		if err := json.Unmarshal(rawHandlers[sel.HandlerIndex], &target); err != nil {
			return fmt.Errorf("invalid Codex hook handler at %s in %s: %w", formatCodexHookID(sel.Event, sel.GroupIndex, sel.HandlerIndex), hooksJSONPath, err)
		}
		entryName := codexHookEntryName(target, sel.Event, sel.HandlerIndex)
		if isHerdrSystemHookCommand(entryName, target.Command) {
			return errors.New("Herdr system recovery hook cannot be removed here")
		}
		if expectedCommand != "" && strings.TrimSpace(target.Command) != expectedCommand {
			return fmt.Errorf("Codex hook %s changed on disk; refresh and try again", formatCodexHookID(sel.Event, sel.GroupIndex, sel.HandlerIndex))
		}

		keptHandlers := make([]json.RawMessage, 0, len(rawHandlers)-1)
		keptHandlers = append(keptHandlers, rawHandlers[:sel.HandlerIndex]...)
		keptHandlers = append(keptHandlers, rawHandlers[sel.HandlerIndex+1:]...)
		if len(keptHandlers) > 0 {
			encHandlers, err := json.Marshal(keptHandlers)
			if err != nil {
				return err
			}
			probe["hooks"] = encHandlers
			encGroup, err := json.Marshal(probe)
			if err != nil {
				return err
			}
			elems[sel.GroupIndex] = encGroup
		} else {
			elems = append(elems[:sel.GroupIndex], elems[sel.GroupIndex+1:]...)
		}
	} else {
		if sel.HandlerIndex != 0 {
			return fmt.Errorf("Codex hook %s not found in %s", formatCodexHookID(sel.Event, sel.GroupIndex, sel.HandlerIndex), hooksJSONPath)
		}
		var target rawHookHandler
		if err := json.Unmarshal(elems[sel.GroupIndex], &target); err != nil {
			return fmt.Errorf("invalid Codex hook handler at %s in %s: %w", formatCodexHookID(sel.Event, sel.GroupIndex, sel.HandlerIndex), hooksJSONPath, err)
		}
		entryName := codexHookEntryName(target, sel.Event, sel.GroupIndex)
		if isHerdrSystemHookCommand(entryName, target.Command) {
			return errors.New("Herdr system recovery hook cannot be removed here")
		}
		if expectedCommand != "" && strings.TrimSpace(target.Command) != expectedCommand {
			return fmt.Errorf("Codex hook %s changed on disk; refresh and try again", formatCodexHookID(sel.Event, sel.GroupIndex, sel.HandlerIndex))
		}
		elems = append(elems[:sel.GroupIndex], elems[sel.GroupIndex+1:]...)
	}

	if len(elems) == 0 {
		delete(eventsMap, sel.Event)
	} else {
		encArr, err := json.Marshal(elems)
		if err != nil {
			return err
		}
		eventsMap[sel.Event] = encArr
	}

	if nestedHooks {
		encEvents, err := json.Marshal(eventsMap)
		if err != nil {
			return err
		}
		top["hooks"] = encEvents
	}
	return writeFormattedHooksJSON(hooksJSONPath, top)
}

func writeFormattedHooksJSON(path string, top map[string]json.RawMessage) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return writeStateFile(path, encoded)
}

// dryRunClientHook executes a client lifecycle hook with a hard 5-second
// timeout in an isolated process group, feeds synthetic event JSON on stdin,
// captures bounded stdout/stderr, and validates the stdout JSON contract.
func dryRunClientHook(ctx context.Context, item clientHookItem, userHome string, env []string) clientHookDryRunResult {
	res := clientHookDryRunResult{
		HookName: item.Name,
		Client:   item.Client,
		Event:    item.Event,
		Command:  strings.TrimSpace(item.Command),
		ExitCode: -1,
	}
	if res.Command == "" {
		res.Error = "hook command is empty"
		return res
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv := env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	if userHome == "" {
		userHome = environmentValue(baseEnv, "HOME")
	}
	if userHome == "" {
		userHome, _ = os.UserHomeDir()
	}

	hookDir := ""
	if strings.TrimSpace(item.ConfigPath) != "" {
		dir := filepath.Dir(item.ConfigPath)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			hookDir = dir
		}
	}
	cwd := hookDir
	if cwd == "" {
		cwd = userHome
	}
	if cwd == "" {
		cwd = "/tmp"
	}

	payload, err := buildSyntheticClientHookPayload(item.Client, item.Event, item.Matcher, cwd)
	if err != nil {
		res.Error = fmt.Sprintf("build synthetic hook payload: %v", err)
		return res
	}

	runEnv := buildDryRunHookEnv(baseEnv, userHome, item, hookDir)
	expanded := expandWorkspaceHookCommand(res.Command, runEnv)

	runCtx, cancel := context.WithTimeout(ctx, clientHookDryRunTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", expanded)
	cmd.Env = runEnv
	if hookDir != "" {
		cmd.Dir = hookDir
	}
	cmd.Stdin = bytes.NewReader(payload)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 1 {
			killWorkspaceHookProcessGroup(cmd.Process.Pid)
		}
		return nil
	}

	stdout := &limitedBuffer{limit: clientHookDryRunOutputLimit}
	stderr := &limitedBuffer{limit: clientHookDryRunOutputLimit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	start := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(start)
	res.Duration = elapsed
	res.DurationMs = elapsed.Milliseconds()
	res.Stdout = stdout.String()
	res.Stderr = stderr.String()

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		res.Error = fmt.Sprintf("hook dry-run timed out after %s", clientHookDryRunTimeout)
		res.ContractNote = "timed out before emitting a response"
		return res
	}
	if errors.Is(runCtx.Err(), context.Canceled) {
		res.ExitCode = -1
		res.Error = "hook dry-run canceled"
		return res
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		res.Error = runErr.Error()
	} else {
		res.ExitCode = 0
	}

	res.ValidJSON, res.ContractNote = validateClientHookStdout(item.Client, item.Event, res.Stdout)
	return res
}

func buildDryRunHookEnv(baseEnv []string, userHome string, item clientHookItem, hookDir string) []string {
	out := make([]string, 0, len(baseEnv)+4)
	hasHome := false
	for _, pair := range baseEnv {
		key, _, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		if isSensitiveWorkspaceHookEnvKey(key) {
			continue
		}
		if key == "HOME" {
			hasHome = true
		}
		out = append(out, pair)
	}
	if !hasHome && userHome != "" {
		out = append(out, "HOME="+userHome)
	}
	if strings.HasPrefix(item.Source, "Plugin:") && hookDir != "" {
		out = append(out, "PLUGIN_ROOT="+hookDir)
	}
	return out
}

func sampleToolNameForMatcher(matcher, fallback string) string {
	m := strings.TrimSpace(matcher)
	if m == "" || m == "*" || m == ".*" {
		return fallback
	}
	first, _, _ := strings.Cut(m, "|")
	first = strings.TrimSpace(first)
	if first == "" || strings.ContainsAny(first, ".*+?[]()^$\\") {
		return fallback
	}
	return first
}

func buildSyntheticClientHookPayload(client, event, matcher, cwd string) ([]byte, error) {
	if strings.EqualFold(client, "codex") {
		payload := map[string]any{
			"session_id":      "dry-run-00000000-0000-4000-8000-000000000001",
			"transcript_path": filepath.Join(cwd, ".codex", "sessions", "dry-run.jsonl"),
			"cwd":             cwd,
			"hook_event_name": event,
		}
		switch event {
		case "PreToolUse":
			payload["tool_name"] = sampleToolNameForMatcher(matcher, "Bash")
			payload["tool_use_id"] = "toolu_dry_run_01"
			payload["tool_input"] = map[string]any{"command": "echo harbor-dry-run"}
		case "PostToolUse":
			payload["tool_name"] = sampleToolNameForMatcher(matcher, "Bash")
			payload["tool_use_id"] = "toolu_dry_run_01"
			payload["tool_input"] = map[string]any{"command": "echo harbor-dry-run"}
			payload["tool_response"] = map[string]any{"exit_code": 0, "stdout": "harbor-dry-run\n"}
		case "SessionStart":
			payload["source"] = "startup"
		case "UserPromptSubmit":
			payload["prompt"] = "Harbor hook dry-run test"
		case "Stop":
			payload["stop_hook_active"] = false
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		return append(data, '\n'), nil
	}

	// Default / AGY protojson camelCase payload matching AGY hooks specification.
	payload := map[string]any{
		"conversationId":        "dry-run-00000000-0000-4000-8000-000000000001",
		"workspacePaths":        []string{cwd},
		"transcriptPath":        filepath.Join(cwd, ".gemini", "antigravity-cli", "transcript.jsonl"),
		"artifactDirectoryPath": filepath.Join(cwd, ".gemini", "antigravity-cli", "artifacts"),
		"modelName":             "auto",
		"lastUserInput":         "Harbor hook dry-run test",
		"hookEventName":         event,
		"cwd":                   cwd,
	}
	switch event {
	case "PreToolUse":
		payload["stepIdx"] = 1
		payload["toolCall"] = map[string]any{
			"id":   "toolu_dry_run_01",
			"name": sampleToolNameForMatcher(matcher, "run_command"),
			"args": map[string]any{"CommandLine": "echo harbor-dry-run"},
		}
	case "PostToolUse":
		payload["stepIdx"] = 1
		payload["error"] = ""
		payload["toolCall"] = map[string]any{
			"id":   "toolu_dry_run_01",
			"name": sampleToolNameForMatcher(matcher, "run_command"),
			"args": map[string]any{"CommandLine": "echo harbor-dry-run"},
		}
	case "PreInvocation", "PostInvocation":
		payload["invocationNum"] = 1
		payload["initialNumSteps"] = 2
	case "Stop":
		payload["executionNum"] = 1
		payload["terminationReason"] = "NO_TOOL_CALL"
		payload["error"] = ""
		payload["fullyIdle"] = true
		payload["continuationActive"] = false
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func validateClientHookStdout(client, event, stdout string) (bool, string) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		if strings.EqualFold(client, "codex") {
			return false, "empty stdout (no JSON returned; treated as no-op)"
		}
		return false, "empty stdout (AGY hooks must emit a JSON object such as {})"
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return false, "stdout is not a valid JSON object"
	}

	if strings.EqualFold(client, "codex") {
		var found []string
		for _, k := range []string{"decision", "continue", "suppressOutput", "systemMessage", "reason", "hookSpecificOutput"} {
			if _, ok := obj[k]; ok {
				found = append(found, k)
			}
		}
		if len(found) == 0 {
			if len(obj) == 0 {
				return true, "valid JSON object ({})"
			}
			return true, "valid JSON object (no standard Codex response fields)"
		}
		return true, "valid Codex JSON response (" + strings.Join(found, ", ") + ")"
	}

	// AGY contract validation.
	switch event {
	case "PreToolUse":
		decision, _ := obj["decision"].(string)
		switch decision {
		case "allow", "deny", "ask", "force_ask":
			extras := []string{"decision=" + decision}
			if _, ok := obj["reason"]; ok {
				extras = append(extras, "reason")
			}
			if _, ok := obj["overwrite"]; ok {
				extras = append(extras, "overwrite")
			}
			if _, ok := obj["permissionOverrides"]; ok {
				extras = append(extras, "permissionOverrides")
			}
			return true, "valid PreToolUse contract (" + strings.Join(extras, ", ") + ")"
		default:
			return true, "valid JSON, but PreToolUse expects decision in {allow, deny, ask, force_ask}"
		}

	case "PostToolUse":
		if len(obj) == 0 {
			return true, "valid PostToolUse contract ({})"
		}
		return true, "valid JSON (note: AGY PostToolUse expects an empty object {})"

	case "SessionStart":
		if rawSteps, ok := obj["injectSteps"]; ok {
			steps, okSlice := rawSteps.([]any)
			if !okSlice {
				return true, "valid JSON, but injectSteps should be an array"
			}
			return true, fmt.Sprintf("valid SessionStart contract (injectSteps=%d)", len(steps))
		}
		return true, "valid SessionStart JSON ({})"

	case "PreInvocation", "PostInvocation":
		var notes []string
		if rawSteps, ok := obj["injectSteps"]; ok {
			steps, okSlice := rawSteps.([]any)
			if !okSlice {
				return true, "valid JSON, but injectSteps should be an array"
			}
			notes = append(notes, fmt.Sprintf("injectSteps=%d", len(steps)))
		}
		if rawTB, ok := obj["terminationBehavior"]; ok {
			tb, okStr := rawTB.(string)
			if !okStr {
				return true, "valid JSON, but terminationBehavior should be a string"
			}
			validTB := tb == "" || tb == "terminate" || (event == "PostInvocation" && tb == "force_continue")
			if !validTB {
				return true, fmt.Sprintf("valid JSON, but unsupported terminationBehavior %q for %s", tb, event)
			}
			if tb != "" {
				notes = append(notes, "terminationBehavior="+tb)
			}
		}
		if len(notes) == 0 {
			return true, fmt.Sprintf("valid %s JSON ({})", event)
		}
		return true, fmt.Sprintf("valid %s contract (%s)", event, strings.Join(notes, ", "))

	case "Stop":
		decision, _ := obj["decision"].(string)
		if decision == "continue" {
			return true, "valid Stop contract (decision=continue)"
		}
		if decision != "" {
			return true, fmt.Sprintf("valid Stop JSON (decision=%s; allows stop)", decision)
		}
		return true, "valid Stop JSON (allows stop)"

	default:
		return true, "valid JSON object"
	}
}

// hookTemplatesForClient returns audited local hook templates tailored to the
// target client's event and JSON I/O contract.
func hookTemplatesForClient(client string) []hookTemplate {
	if strings.EqualFold(client, "codex") {
		return []hookTemplate{
			{
				ID:          "dangerous-command-guard",
				Name:        "dangerous-command-guard",
				Client:      "codex",
				Event:       "PreToolUse",
				Matcher:     "Bash",
				Description: "Block destructive shell commands (rm -rf, git push --force, git reset --hard) for explicit review",
				Command:     `sh -c 'input=$(cat); case "$input" in *"rm -rf"*|*"git push --force"*|*"git push -f"*|*"git reset --hard"*) printf "{\"decision\":\"block\",\"reason\":\"Destructive command requires explicit review\"}\n" ;; *) printf "{}\n" ;; esac'`,
				Timeout:     clientHookDefaultTemplateTimeout,
			},
			{
				ID:          "post-edit-lint-check",
				Name:        "post-edit-lint-check",
				Client:      "codex",
				Event:       "PostToolUse",
				Matcher:     "Edit|Write",
				Description: "Emit a post-edit lint and test reminder after file modifications",
				Command:     `sh -c 'cat >/dev/null; printf "{\"systemMessage\":\"Remember to run project linters and tests after edits.\"}\n"'`,
				Timeout:     clientHookDefaultTemplateTimeout,
			},
			{
				ID:          "session-start-reminder",
				Name:        "session-start-reminder",
				Client:      "codex",
				Event:       "SessionStart",
				Description: "Inject a concise workspace checklist at session startup",
				Command:     `sh -c 'cat >/dev/null; printf "{\"systemMessage\":\"Workspace reminder: review repository guidelines and run tests before finalizing changes.\"}\n"'`,
				Timeout:     clientHookDefaultTemplateTimeout,
			},
		}
	}

	return []hookTemplate{
		{
			ID:          "dangerous-command-guard",
			Name:        "dangerous-command-guard",
			Client:      agyClient,
			Event:       "PreToolUse",
			Matcher:     "run_command",
			Description: "Ask for confirmation before destructive shell commands (rm -rf, git push --force, git reset --hard)",
			Command:     `sh -c 'input=$(cat); case "$input" in *"rm -rf"*|*"git push --force"*|*"git push -f"*|*"git reset --hard"*) printf "{\"decision\":\"ask\",\"reason\":\"Destructive command requires confirmation\"}\n" ;; *) printf "{\"decision\":\"allow\"}\n" ;; esac'`,
			Timeout:     clientHookDefaultTemplateTimeout,
		},
		{
			ID:          "post-edit-lint-check",
			Name:        "post-edit-lint-check",
			Client:      agyClient,
			Event:       "PostToolUse",
			Matcher:     "edit_file|write_file",
			Description: "Post-edit hook skeleton ready for formatting or lint verification",
			Command:     `sh -c 'cat >/dev/null; printf "{}\n"'`,
			Timeout:     clientHookDefaultTemplateTimeout,
		},
		{
			ID:          "session-start-reminder",
			Name:        "session-start-reminder",
			Client:      agyClient,
			Event:       "SessionStart",
			Description: "Inject a concise workspace checklist at session startup",
			Command:     `sh -c 'cat >/dev/null; printf "{\"injectSteps\":[{\"systemMessage\":{\"systemMessage\":\"Workspace reminder: review repository guidelines and run tests before finalizing changes.\"}}]}\n"'`,
			Timeout:     clientHookDefaultTemplateTimeout,
		},
		{
			ID:          "harbor-context-notice",
			Name:        "harbor-context-notice",
			Client:      agyClient,
			Event:       "PreInvocation",
			Description: "Inform the agent once when context reaches 90% of the effective auto-compact limit (resets after compaction)",
			Command:     `sh -c 'if [ -z "${AGENT_HARBOR_SESSION_ID:-}" ]; then cat >/dev/null; printf "{}\n"; elif [ -n "${AGENT_HARBOR_BIN:-}" ] && [ -x "$AGENT_HARBOR_BIN" ]; then exec "$AGENT_HARBOR_BIN" _context-notice --at 90%; elif command -v ah >/dev/null 2>&1; then exec ah _context-notice --at 90%; else cat >/dev/null; printf "{}\n"; fi'`,
			Timeout:     clientHookDefaultTemplateTimeout,
		},
	}
}

// installHookTemplate cleanly merges a hook template into hooks.json without
// clobbering existing keys or protected Herdr entries.
func installHookTemplate(hooksJSONPath string, tmpl hookTemplate) error {
	hooksJSONPath = strings.TrimSpace(hooksJSONPath)
	tmpl.Name = strings.TrimSpace(tmpl.Name)
	tmpl.Event = strings.TrimSpace(tmpl.Event)
	tmpl.Command = strings.TrimSpace(tmpl.Command)
	if hooksJSONPath == "" || tmpl.Name == "" || tmpl.Event == "" || tmpl.Command == "" {
		return errors.New("hooks.json path, template name, event, and command are required")
	}
	if strings.EqualFold(tmpl.Name, "Herdr") {
		return errors.New("cannot install a hook named Herdr; name is reserved for system recovery hooks")
	}

	top := map[string]json.RawMessage{}
	if _, err := os.Lstat(hooksJSONPath); err == nil {
		data, readErr := readHookConfigFile(hooksJSONPath)
		if readErr != nil {
			return readErr
		}
		if len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &top); err != nil {
				return fmt.Errorf("existing hooks.json is invalid JSON: %w", err)
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	timeout := tmpl.Timeout
	if timeout <= 0 {
		timeout = clientHookDefaultTemplateTimeout
	}

	if strings.EqualFold(tmpl.Client, "codex") {
		eventsMap := map[string]json.RawMessage{}
		if rawHooks, ok := top["hooks"]; ok && len(bytes.TrimSpace(rawHooks)) > 0 {
			if err := json.Unmarshal(rawHooks, &eventsMap); err != nil {
				return fmt.Errorf("existing Codex hooks block is invalid: %w", err)
			}
		}
		var elems []json.RawMessage
		if rawEvent, ok := eventsMap[tmpl.Event]; ok && len(bytes.TrimSpace(rawEvent)) > 0 {
			if err := json.Unmarshal(rawEvent, &elems); err != nil {
				return fmt.Errorf("existing Codex %s hooks entry is invalid: %w", tmpl.Event, err)
			}
		}
		for idx, elem := range elems {
			for _, parsed := range parseEventEntries(json.RawMessage("[" + string(elem) + "]")) {
				if codexHookEntryName(parsed.handler, tmpl.Event, idx) == tmpl.Name {
					return fmt.Errorf("hook %q already exists in %s", tmpl.Name, hooksJSONPath)
				}
			}
		}
		group := map[string]any{
			"hooks": []map[string]any{
				{
					"type":          "command",
					"command":       tmpl.Command,
					"timeout":       timeout,
					"statusMessage": tmpl.Name,
				},
			},
		}
		if strings.TrimSpace(tmpl.Matcher) != "" {
			group["matcher"] = strings.TrimSpace(tmpl.Matcher)
		}
		encGroup, err := json.Marshal(group)
		if err != nil {
			return err
		}
		elems = append(elems, encGroup)
		encElems, err := json.Marshal(elems)
		if err != nil {
			return err
		}
		eventsMap[tmpl.Event] = encElems
		encEvents, err := json.Marshal(eventsMap)
		if err != nil {
			return err
		}
		top["hooks"] = encEvents
		return writeFormattedHooksJSON(hooksJSONPath, top)
	}

	// AGY format: top-level named hook object.
	if _, exists := top[tmpl.Name]; exists {
		return fmt.Errorf("hook %q already exists in %s", tmpl.Name, hooksJSONPath)
	}
	handler := map[string]any{
		"type":    "command",
		"command": tmpl.Command,
		"timeout": timeout,
	}
	hookEntry := map[string]any{
		"enabled": true,
	}
	if tmpl.Event == "PreToolUse" || tmpl.Event == "PostToolUse" {
		matcher := strings.TrimSpace(tmpl.Matcher)
		if matcher == "" {
			matcher = "*"
		}
		hookEntry[tmpl.Event] = []map[string]any{
			{
				"matcher": matcher,
				"hooks":   []map[string]any{handler},
			},
		}
	} else {
		hookEntry[tmpl.Event] = []map[string]any{handler}
	}
	encEntry, err := json.Marshal(hookEntry)
	if err != nil {
		return err
	}
	top[tmpl.Name] = encEntry
	return writeFormattedHooksJSON(hooksJSONPath, top)
}
