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
	"sort"
	"strings"
	"time"
)

const (
	maxPluginManifestBytes  = 1 << 20 // 1 MiB
	maxPluginCommandOutput  = 4 << 20 // 4 MiB per stream
	defaultPluginCmdTimeout = 20 * time.Second
)

type pluginCappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *pluginCappedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		b.limit = maxPluginCommandOutput
	}
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		if len(p) <= remain {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:remain])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *pluginCappedBuffer) String() string {
	return b.buf.String()
}

func runExtensionCommand(ctx context.Context, bin string, args []string, dir string, env []string) (extensionCommandOutcome, error) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		err := errors.New("command binary is unavailable")
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultPluginCmdTimeout)
		defer cancel()
	}

	start := time.Now()
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			cmd.Dir = dir
		}
	}
	if len(env) > 0 {
		cmd.Env = env
	}
	var stdoutBuf, stderrBuf pluginCappedBuffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	err := cmd.Run()
	outcome := extensionCommandOutcome{
		Stdout:     stdoutBuf.String(),
		Stderr:     stderrBuf.String(),
		DurationMs: time.Since(start).Milliseconds(),
		Err:        err,
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			outcome.ExitCode = exitErr.ExitCode()
		} else {
			outcome.ExitCode = -1
		}
		outcome.ErrorText = pluginCommandErrorSummary(outcome.Stderr, err)
	}
	return outcome, err
}

func pluginCommandErrorSummary(stderr string, err error) string {
	for _, line := range strings.Split(stderr, "\n") {
		cleaned := cleanUI(strings.TrimSpace(line))
		if cleaned != "" {
			if len(cleaned) > 220 {
				return cleaned[:220] + "…"
			}
			return cleaned
		}
	}
	if err != nil {
		msg := cleanUI(err.Error())
		if len(msg) > 220 {
			return msg[:220] + "…"
		}
		return msg
	}
	return "command failed"
}

func validatePluginArg(value, label string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%s is required", label)
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", fmt.Errorf("%s contains invalid control characters", label)
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("%s must not start with '-'", label)
	}
	return trimmed, nil
}

type pluginManifest struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Version         string          `json:"version"`
	Disabled        *bool           `json:"disabled"`
	Enabled         *bool           `json:"enabled"`
	Marketplace     string          `json:"marketplace"`
	MarketplaceName string          `json:"marketplaceName"`
	SourceType      string          `json:"sourceType"`
	Source          json.RawMessage `json:"source"`
	Skills          json.RawMessage `json:"skills"`
	Hooks           json.RawMessage `json:"hooks"`
	MCPServers      json.RawMessage `json:"mcpServers"`
	Rules           json.RawMessage `json:"rules"`
}

func readLimitedRegularFile(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() || info.Size() > limit {
		return nil, errors.New("file is unreadable or too large")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("file exceeds maximum allowed size")
	}
	return data, nil
}

var pluginManifestRelativePaths = []string{
	"plugin.json",
	filepath.Join(".codex-plugin", "plugin.json"),
	filepath.Join(".antigravity-plugin", "plugin.json"),
	filepath.Join(".gemini-plugin", "plugin.json"),
}

func readPluginManifest(pluginDir string) (pluginManifest, bool) {
	for _, rel := range pluginManifestRelativePaths {
		path := filepath.Join(pluginDir, rel)
		data, err := readLimitedRegularFile(path, maxPluginManifestBytes)
		if err != nil {
			continue
		}
		var manifest pluginManifest
		if json.Unmarshal(data, &manifest) == nil {
			return manifest, true
		}
	}
	return pluginManifest{}, false
}

func safePluginSubpath(pluginDir, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" || filepath.IsAbs(rel) {
		return "", false
	}
	base := filepath.Clean(pluginDir)
	joined := filepath.Clean(filepath.Join(base, rel))
	within, err := filepath.Rel(base, joined)
	if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(os.PathSeparator)) {
		return "", false
	}
	return joined, true
}

func rawJSONString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func pluginSortedUnique(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		cleaned := cleanUI(strings.TrimSpace(item))
		if cleaned == "" {
			continue
		}
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i]), strings.ToLower(out[j])
		if li != lj {
			return li < lj
		}
		return out[i] < out[j]
	})
	return out
}

// inspectPluginBundle inspects any local plugin directory in pure Go and lists
// the Skills, Hooks, MCP Servers, and Rules contributed by the bundle.
func inspectPluginBundle(pluginDir string) pluginBundleContents {
	pluginDir = strings.TrimSpace(pluginDir)
	if pluginDir == "" {
		return pluginBundleContents{}
	}
	info, err := os.Stat(pluginDir)
	if err != nil || !info.IsDir() {
		return pluginBundleContents{}
	}

	manifest, hasManifest := readPluginManifest(pluginDir)

	var skills []string
	skillRoots := []string{filepath.Join(pluginDir, "skills")}
	if hasManifest {
		if custom := rawJSONString(manifest.Skills); custom != "" {
			if p, ok := safePluginSubpath(pluginDir, custom); ok {
				skillRoots = append(skillRoots, p)
			}
		}
	}
	for _, root := range skillRoots {
		skills = append(skills, scanPluginBundleSkills(root)...)
	}

	var hooks []string
	hookFiles := []string{
		filepath.Join(pluginDir, "hooks.json"),
		filepath.Join(pluginDir, "hooks", "hooks.json"),
	}
	if hasManifest {
		if custom := rawJSONString(manifest.Hooks); custom != "" {
			if p, ok := safePluginSubpath(pluginDir, custom); ok {
				hookFiles = append(hookFiles, p)
			}
		} else if len(bytes.TrimSpace(manifest.Hooks)) > 0 && bytes.TrimSpace(manifest.Hooks)[0] == '{' {
			hooks = append(hooks, extractPluginHookEventNames(manifest.Hooks)...)
		}
	}
	for _, hf := range hookFiles {
		if data, err := readLimitedRegularFile(hf, maxPluginManifestBytes); err == nil {
			hooks = append(hooks, extractPluginHookEventNames(data)...)
		}
	}

	var mcpServers []string
	mcpFiles := []string{
		filepath.Join(pluginDir, "mcp_config.json"),
		filepath.Join(pluginDir, ".mcp.json"),
	}
	if hasManifest {
		if custom := rawJSONString(manifest.MCPServers); custom != "" {
			if p, ok := safePluginSubpath(pluginDir, custom); ok {
				mcpFiles = append(mcpFiles, p)
			}
		} else if len(bytes.TrimSpace(manifest.MCPServers)) > 0 && bytes.TrimSpace(manifest.MCPServers)[0] == '{' {
			mcpServers = append(mcpServers, extractPluginMCPServerNames(manifest.MCPServers)...)
		}
	}
	for _, mf := range mcpFiles {
		if data, err := readLimitedRegularFile(mf, maxPluginManifestBytes); err == nil {
			mcpServers = append(mcpServers, extractPluginMCPServerNames(data)...)
		}
	}

	var rules []string
	ruleRoots := []string{filepath.Join(pluginDir, "rules")}
	if hasManifest {
		if custom := rawJSONString(manifest.Rules); custom != "" {
			if p, ok := safePluginSubpath(pluginDir, custom); ok {
				ruleRoots = append(ruleRoots, p)
			}
		}
	}
	for _, rr := range ruleRoots {
		rules = append(rules, scanPluginBundleRules(rr)...)
	}

	return pluginBundleContents{
		Skills:     pluginSortedUnique(skills),
		Hooks:      pluginSortedUnique(hooks),
		MCPServers: pluginSortedUnique(mcpServers),
		Rules:      pluginSortedUnique(rules),
	}
}

func (b pluginBundleContents) isEmpty() bool {
	return len(b.Skills) == 0 && len(b.Hooks) == 0 && len(b.MCPServers) == 0 && len(b.Rules) == 0
}

func scanPluginBundleSkills(skillsRoot string) []string {
	entries, err := os.ReadDir(skillsRoot)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		skillFile := filepath.Join(skillsRoot, name, "SKILL.md")
		info, err := os.Stat(skillFile)
		if err != nil || info.IsDir() {
			continue
		}
		parsedName, _ := parseSkillFrontmatter(skillFile)
		if parsedName == "" {
			parsedName = name
		}
		names = append(names, parsedName)
	}
	return names
}

var pluginHookMetadataKeys = map[string]bool{
	"version":     true,
	"description": true,
	"$schema":     true,
	"enabled":     true,
	"disabled":    true,
	"name":        true,
	"id":          true,
}

func extractPluginHookEventNames(data []byte) []string {
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil {
		return nil
	}
	var events []string
	var walk func(obj map[string]json.RawMessage, depth int)
	walk = func(obj map[string]json.RawMessage, depth int) {
		if depth > 3 {
			return
		}
		for k, raw := range obj {
			key := strings.TrimSpace(k)
			if key == "" || pluginHookMetadataKeys[strings.ToLower(key)] {
				continue
			}
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) == 0 {
				continue
			}
			switch trimmed[0] {
			case '[':
				events = append(events, key)
			case '{':
				var nested map[string]json.RawMessage
				if json.Unmarshal(trimmed, &nested) != nil {
					continue
				}
				if strings.EqualFold(key, "hooks") {
					walk(nested, depth+1)
					continue
				}
				// AGY named hook groups wrap event arrays (e.g. {"MyGuard": {"enabled": true, "PreInvocation": [...]}}).
				foundNestedEvent := false
				for nk, nraw := range nested {
					if pluginHookMetadataKeys[strings.ToLower(strings.TrimSpace(nk))] {
						continue
					}
					nt := bytes.TrimSpace(nraw)
					if len(nt) > 0 && nt[0] == '[' {
						events = append(events, nk)
						foundNestedEvent = true
					}
				}
				if !foundNestedEvent {
					events = append(events, key)
				}
			}
		}
	}
	walk(top, 0)
	return events
}

func extractPluginMCPServerNames(data []byte) []string {
	var top map[string]json.RawMessage
	if json.Unmarshal(data, &top) != nil {
		return nil
	}
	for _, wrapper := range []string{"mcpServers", "mcp_servers"} {
		if raw, ok := top[wrapper]; ok {
			var servers map[string]json.RawMessage
			if json.Unmarshal(raw, &servers) == nil {
				names := make([]string, 0, len(servers))
				for name := range servers {
					names = append(names, name)
				}
				return names
			}
		}
	}
	// Fallback: direct map of server definitions (e.g. inline manifest mcpServers object).
	var names []string
	for k, raw := range top {
		if strings.HasPrefix(k, "$") || strings.EqualFold(k, "version") {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		if _, hasCmd := obj["command"]; hasCmd {
			names = append(names, k)
			continue
		}
		if _, hasURL := obj["url"]; hasURL {
			names = append(names, k)
			continue
		}
		if _, hasHTTPURL := obj["httpUrl"]; hasHTTPURL {
			names = append(names, k)
			continue
		}
		if _, hasServerURL := obj["serverUrl"]; hasServerURL {
			names = append(names, k)
		}
	}
	return names
}

func scanPluginBundleRules(rulesRoot string) []string {
	info, err := os.Stat(rulesRoot)
	if err != nil || !info.IsDir() {
		return nil
	}
	var rules []string
	var walk func(dir, prefix string, depth int)
	walk = func(dir, prefix string, depth int) {
		if depth > 4 {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			full := filepath.Join(dir, name)
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			st, err := os.Stat(full)
			if err != nil {
				continue
			}
			if st.IsDir() {
				walk(full, rel, depth+1)
			} else {
				rules = append(rules, rel)
			}
		}
	}
	walk(rulesRoot, "", 0)
	return rules
}

func resolveAGYPluginConfigDir(agyConfigDir string, env []string) string {
	if trimmed := strings.TrimSpace(agyConfigDir); trimmed != "" {
		return filepath.Clean(trimmed)
	}
	if fromEnv := strings.TrimSpace(environmentValue(env, "ANTIGRAVITY_CLI_CONFIG_DIR")); fromEnv != "" {
		return filepath.Clean(fromEnv)
	}
	if home := strings.TrimSpace(environmentValue(env, "HOME")); home != "" {
		return filepath.Join(filepath.Clean(home), ".gemini", "config")
	}
	return ""
}

func readAGYPluginConfigOverrides(agyConfigDir string) (map[string]bool, error) {
	overrides := map[string]bool{}
	if agyConfigDir == "" {
		return overrides, nil
	}
	path := filepath.Join(agyConfigDir, "config.json")
	data, err := readLimitedRegularFile(path, maxPluginManifestBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return overrides, nil
		}
		return overrides, errors.New("Antigravity config.json could not be read")
	}
	var cfg struct {
		Plugins map[string]struct {
			Enabled  *bool `json:"enabled"`
			Disabled *bool `json:"disabled"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return overrides, errors.New("Antigravity config.json could not be parsed")
	}
	for name, entry := range cfg.Plugins {
		key := strings.TrimSpace(name)
		if key == "" {
			continue
		}
		if entry.Enabled != nil {
			overrides[key] = *entry.Enabled
		} else if entry.Disabled != nil {
			overrides[key] = !*entry.Disabled
		}
	}
	return overrides, nil
}

func lookupAGYOverride(overrides map[string]bool, keys ...string) (bool, bool) {
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if val, ok := overrides[k]; ok {
			return val, true
		}
	}
	return false, false
}

// inspectAGYPlugins discovers installed Antigravity plugins from local disk
// (~/.gemini/config/plugins/* and <projectDir>/.agents/plugins/*), applies
// config.json enabled overrides and manifest disabled fallbacks, attaches
// pure-Go bundle breakdowns, and optionally enriches with `agy plugin list --json`
// without ever hiding local disk plugins on CLI error.
func inspectAGYPlugins(ctx context.Context, agyBin, agyConfigDir, projectDir string, env []string) (pluginsSnapshot, error) {
	resolvedConfigDir := resolveAGYPluginConfigDir(agyConfigDir, env)
	cleanProjectDir := strings.TrimSpace(projectDir)
	if cleanProjectDir != "" {
		cleanProjectDir = filepath.Clean(cleanProjectDir)
	}

	snap := pluginsSnapshot{
		Scope: extensionScope{
			EnvKind:    extEnvAGY,
			ProjectDir: cleanProjectDir,
		},
	}

	overrides, cfgErr := readAGYPluginConfigOverrides(resolvedConfigDir)
	if cfgErr != nil {
		snap.Warnings = append(snap.Warnings, cfgErr.Error())
	}

	byKey := map[string]pluginEntry{}
	hasExplicitOverride := map[string]bool{}
	seenCanonical := map[string]string{}

	scanRoot := func(root, scopeName string) {
		if root == "" {
			return
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, entry := range entries {
			dirName := entry.Name()
			if strings.HasPrefix(dirName, ".") {
				continue
			}
			fullDir := filepath.Join(root, dirName)
			info, err := os.Stat(fullDir)
			if err != nil || !info.IsDir() {
				continue
			}
			canonical := canonicalSkillPath(fullDir)
			if _, dup := seenCanonical[canonical]; dup {
				continue
			}

			manifest, hasManifest := readPluginManifest(fullDir)
			bundle := inspectPluginBundle(fullDir)
			if !hasManifest && bundle.isEmpty() {
				continue
			}

			name := cleanUI(strings.TrimSpace(manifest.Name))
			if name == "" {
				name = cleanUI(dirName)
			}
			id := strings.TrimSpace(manifest.ID)
			if id == "" {
				id = name
			}
			if id == "" {
				id = dirName
			}

			enabled := true
			if hasManifest {
				if manifest.Disabled != nil && *manifest.Disabled {
					enabled = false
				} else if manifest.Enabled != nil {
					enabled = *manifest.Enabled
				}
			}
			overridden := false
			if ov, ok := lookupAGYOverride(overrides, id, name, dirName); ok {
				enabled = ov
				overridden = true
			}

			srcType, src := parseCodexPolymorphicSource(manifest.Source)
			if srcType == "" {
				srcType = strings.ToLower(strings.TrimSpace(manifest.SourceType))
			}
			if srcType == "" {
				srcType = "local"
			}
			if src == "" {
				src = fullDir
			}
			marketplace := cleanUI(pluginFirstNonEmpty(manifest.MarketplaceName, manifest.Marketplace))

			key := strings.ToLower(id)
			if _, exists := byKey[key]; exists {
				key = strings.ToLower(id) + "|" + scopeName + "|" + canonical
			}
			byKey[key] = pluginEntry{
				ID:          id,
				Name:        name,
				Description: cleanUI(manifest.Description),
				Version:     cleanUI(manifest.Version),
				Client:      agyClient,
				Marketplace: marketplace,
				SourceType:  srcType,
				Source:      cleanUI(src),
				InstallPath: fullDir,
				Scope:       scopeName,
				Installed:   true,
				Enabled:     enabled,
				Toggleable:  true,
				Bundle:      &bundle,
			}
			hasExplicitOverride[key] = overridden
			seenCanonical[canonical] = key
		}
	}

	if resolvedConfigDir != "" {
		scanRoot(filepath.Join(resolvedConfigDir, "plugins"), "global")
	}
	if cleanProjectDir != "" {
		scanRoot(filepath.Join(cleanProjectDir, ".agents", "plugins"), "project")
	}

	if strings.TrimSpace(agyBin) != "" {
		outcome, err := runExtensionCommand(ctx, agyBin, []string{"plugin", "list", "--json"}, cleanProjectDir, env)
		cliItems, parseErr := parseAGYPluginListJSON([]byte(outcome.Stdout))
		if err != nil || parseErr != nil {
			reason := outcome.ErrorText
			if reason == "" && parseErr != nil {
				reason = parseErr.Error()
			}
			snap.Warnings = append(snap.Warnings, "agy plugin list unavailable ("+reason+"); showing local plugins")
		} else {
			for _, cliItem := range cliItems {
				matchedKey := ""
				if cliItem.InstallPath != "" {
					if k, ok := seenCanonical[canonicalSkillPath(cliItem.InstallPath)]; ok {
						matchedKey = k
					}
				}
				if matchedKey == "" {
					for k, existing := range byKey {
						if strings.EqualFold(existing.ID, cliItem.ID) || strings.EqualFold(existing.Name, cliItem.Name) {
							matchedKey = k
							break
						}
					}
				}
				if matchedKey != "" {
					existing := byKey[matchedKey]
					if existing.Description == "" {
						existing.Description = cliItem.Description
					}
					if existing.Version == "" {
						existing.Version = cliItem.Version
					}
					if existing.Marketplace == "" {
						existing.Marketplace = cliItem.Marketplace
					}
					if existing.Source == "" {
						existing.Source = cliItem.Source
					}
					if existing.SourceType == "" {
						existing.SourceType = cliItem.SourceType
					}
					if !hasExplicitOverride[matchedKey] && cliItem.hasExplicitEnabled {
						existing.Enabled = cliItem.Enabled
					}
					byKey[matchedKey] = existing
					continue
				}

				entry := cliItem.pluginEntry
				entry.Client = agyClient
				entry.Installed = true
				entry.Toggleable = true
				if ov, ok := lookupAGYOverride(overrides, entry.ID, entry.Name); ok {
					entry.Enabled = ov
				}
				if entry.InstallPath != "" {
					if st, err := os.Stat(entry.InstallPath); err == nil && st.IsDir() {
						b := inspectPluginBundle(entry.InstallPath)
						entry.Bundle = &b
					}
				}
				key := strings.ToLower(entry.ID)
				if _, exists := byKey[key]; exists {
					key = key + "|cli|" + strings.ToLower(entry.InstallPath)
				}
				byKey[key] = entry
			}
		}
	}

	snap.Plugins = make([]pluginEntry, 0, len(byKey))
	for _, entry := range byKey {
		snap.Plugins = append(snap.Plugins, entry)
	}
	sortPluginEntries(snap.Plugins)
	return snap, nil
}

type parsedAGYCLIPlugin struct {
	pluginEntry
	hasExplicitEnabled bool
}

func parseAGYPluginListJSON(data []byte) ([]parsedAGYCLIPlugin, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("empty JSON output")
	}
	type rawAGYPlugin struct {
		ID              string          `json:"id"`
		PluginID        string          `json:"pluginId"`
		Name            string          `json:"name"`
		Description     string          `json:"description"`
		Version         string          `json:"version"`
		Marketplace     string          `json:"marketplace"`
		MarketplaceName string          `json:"marketplaceName"`
		SourceType      string          `json:"sourceType"`
		Source          json.RawMessage `json:"source"`
		Path            string          `json:"path"`
		InstallPath     string          `json:"installPath"`
		InstallPathSnk  string          `json:"install_path"`
		Dir             string          `json:"dir"`
		Scope           string          `json:"scope"`
		Enabled         *bool           `json:"enabled"`
		Disabled        *bool           `json:"disabled"`
	}

	var rawItems []rawAGYPlugin
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return nil, errors.New("invalid JSON output")
		}
	case '{':
		var wrapped struct {
			Plugins   []rawAGYPlugin `json:"plugins"`
			Installed []rawAGYPlugin `json:"installed"`
		}
		if err := json.Unmarshal(trimmed, &wrapped); err != nil {
			return nil, errors.New("invalid JSON output")
		}
		rawItems = append(rawItems, wrapped.Plugins...)
		rawItems = append(rawItems, wrapped.Installed...)
	default:
		return nil, errors.New("invalid JSON output")
	}

	out := make([]parsedAGYCLIPlugin, 0, len(rawItems))
	for _, item := range rawItems {
		id := strings.TrimSpace(pluginFirstNonEmpty(item.PluginID, item.ID, item.Name))
		name := cleanUI(pluginFirstNonEmpty(item.Name, id))
		if id == "" || name == "" {
			continue
		}
		enabled := true
		explicit := false
		if item.Enabled != nil {
			enabled = *item.Enabled
			explicit = true
		} else if item.Disabled != nil {
			enabled = !*item.Disabled
			explicit = true
		}
		srcType, src := parseCodexPolymorphicSource(item.Source)
		if srcType == "" {
			srcType = strings.ToLower(strings.TrimSpace(item.SourceType))
		}
		installPath := strings.TrimSpace(pluginFirstNonEmpty(item.Path, item.InstallPath, item.InstallPathSnk, item.Dir))
		out = append(out, parsedAGYCLIPlugin{
			pluginEntry: pluginEntry{
				ID:          id,
				Name:        name,
				Description: cleanUI(item.Description),
				Version:     cleanUI(item.Version),
				Client:      agyClient,
				Marketplace: cleanUI(pluginFirstNonEmpty(item.MarketplaceName, item.Marketplace)),
				SourceType:  srcType,
				Source:      cleanUI(src),
				InstallPath: installPath,
				Scope:       cleanUI(item.Scope),
				Installed:   true,
				Enabled:     enabled,
				Toggleable:  true,
			},
			hasExplicitEnabled: explicit,
		})
	}
	return out, nil
}

// toggleAGYPlugin enables or disables an Antigravity plugin via `agy plugin
// enable/disable <name>` when agyBin is provided, or updates
// `<agyConfigDir>/config.json` `plugins.<name>.enabled` atomically when
// agyBin is empty (isolated mode / tests).
func toggleAGYPlugin(ctx context.Context, agyBin, agyConfigDir, name string, enabled bool, env []string) (extensionCommandOutcome, error) {
	cleanName, err := validatePluginArg(name, "plugin name")
	if err != nil {
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
	if strings.TrimSpace(agyBin) != "" {
		sub := "disable"
		if enabled {
			sub = "enable"
		}
		return runExtensionCommand(ctx, agyBin, []string{"plugin", sub, cleanName}, "", env)
	}

	start := time.Now()
	resolvedDir := resolveAGYPluginConfigDir(agyConfigDir, env)
	if resolvedDir == "" {
		err := errors.New("Antigravity configuration directory is unavailable")
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
	if err := writeAGYPluginConfigToggle(resolvedDir, cleanName, enabled); err != nil {
		return extensionCommandOutcome{
			ExitCode:   -1,
			DurationMs: time.Since(start).Milliseconds(),
			Err:        err,
			ErrorText:  cleanUI(err.Error()),
		}, err
	}
	return extensionCommandOutcome{
		ExitCode:   0,
		DurationMs: time.Since(start).Milliseconds(),
	}, nil
}

func writeAGYPluginConfigToggle(agyConfigDir, name string, enabled bool) error {
	if err := os.MkdirAll(agyConfigDir, 0700); err != nil {
		return err
	}
	configPath := filepath.Join(agyConfigDir, "config.json")
	root := map[string]any{}
	if data, err := readLimitedRegularFile(configPath, maxPluginManifestBytes); err == nil {
		if len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &root); err != nil {
				return errors.New("Antigravity config.json contains invalid JSON")
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	pluginsMap, ok := root["plugins"].(map[string]any)
	if !ok || pluginsMap == nil {
		pluginsMap = map[string]any{}
	}
	entryMap, ok := pluginsMap[name].(map[string]any)
	if !ok || entryMap == nil {
		entryMap = map[string]any{}
	}
	entryMap["enabled"] = enabled
	delete(entryMap, "disabled")
	pluginsMap[name] = entryMap
	root["plugins"] = pluginsMap

	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(configPath, append(encoded, '\n'))
}

// installAGYPlugin installs an Antigravity plugin asynchronously via
// `agy plugin install <target>`.
func installAGYPlugin(ctx context.Context, agyBin, target string, env []string) (extensionCommandOutcome, error) {
	cleanTarget, err := validatePluginArg(target, "plugin target")
	if err != nil {
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
	return runExtensionCommand(ctx, agyBin, []string{"plugin", "install", cleanTarget}, "", env)
}

// uninstallAGYPlugin uninstalls an Antigravity plugin asynchronously via
// `agy plugin uninstall <name>`.
func uninstallAGYPlugin(ctx context.Context, agyBin, name string, env []string) (extensionCommandOutcome, error) {
	cleanName, err := validatePluginArg(name, "plugin name")
	if err != nil {
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
	return runExtensionCommand(ctx, agyBin, []string{"plugin", "uninstall", cleanName}, "", env)
}

func pluginFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func sortPluginEntries(entries []pluginEntry) {
	sort.Slice(entries, func(i, j int) bool {
		li, lj := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		if entries[i].Marketplace != entries[j].Marketplace {
			return strings.ToLower(entries[i].Marketplace) < strings.ToLower(entries[j].Marketplace)
		}
		return entries[i].ID < entries[j].ID
	})
}
