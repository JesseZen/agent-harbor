package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	mcpSecretMask       = "••••••"
	mcpTransportStdio   = "stdio"
	mcpTransportHTTP    = "http"
	mcpMaxConfigBytes   = 2 << 20 // 2 MiB
	mcpAGYToggleTimeout = 8 * time.Second
)

var (
	errMCPServerExists   = errors.New("MCP server already exists")
	mcpServerNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	mcpTOMLBareKeyRegex  = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

type mcpAddRequest struct {
	Preset             mcpPreset         `json:"-"`
	AttachChrome       bool              `json:"-"`
	StartupTimeoutSec  uint64            `json:"-"`
	EnabledTools       []string          `json:"-"`
	OmitToolsFrom      []string          `json:"-"`
	JSOutputTokenLimit uint64            `json:"-"`
	Name               string            `json:"name"`
	Transport          string            `json:"transport,omitempty"`
	Command            string            `json:"command,omitempty"`
	Args               []string          `json:"args,omitempty"`
	URL                string            `json:"url,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	EnvVars            []string          `json:"env_vars,omitempty"`
	BearerTokenEnvVar  string            `json:"bearer_token_env_var,omitempty"`
	Enabled            *bool             `json:"enabled,omitempty"`
}

type mcpCopyPlan struct {
	SourceClient    string        `json:"source_client"`
	TargetClient    string        `json:"target_client"`
	ServerName      string        `json:"server_name"`
	Transport       string        `json:"transport"`
	Request         mcpAddRequest `json:"request"`
	RedactedKeys    []string      `json:"redacted_keys,omitempty"`
	EnvVarKeys      []string      `json:"env_var_keys,omitempty"`
	Preview         string        `json:"preview"`
	Warnings        []string      `json:"warnings,omitempty"`
	StrippedSecrets bool          `json:"stripped_secrets,omitempty"`
}

type codexMCPServerConfig struct {
	Command           string            `toml:"command"`
	Args              []string          `toml:"args"`
	Env               map[string]string `toml:"env"`
	EnvVars           []string          `toml:"env_vars"`
	URL               string            `toml:"url"`
	Enabled           *bool             `toml:"enabled"`
	BearerTokenEnvVar string            `toml:"bearer_token_env_var"`
	HTTPHeaders       map[string]string `toml:"http_headers"`
	EnvHTTPHeaders    map[string]string `toml:"env_http_headers"`
}

type codexMCPFileConfig struct {
	MCPServers map[string]codexMCPServerConfig `toml:"mcp_servers"`
}

type agyMCPServerConfig struct {
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	URL       string            `json:"url"`
	ServerURL string            `json:"serverUrl"`
	Headers   map[string]string `json:"headers"`
	Disabled  *bool             `json:"disabled"`
	Enabled   *bool             `json:"enabled"`
}

type agyMCPFileConfig struct {
	MCPServers map[string]agyMCPServerConfig `json:"mcpServers"`
}

// inspectMCPForScope discovers MCP servers for the requested extension scope
// across Codex config.toml, Antigravity mcp_config.json, and enabled AGY plugins.
// Inline environment values are strictly redacted and never populated into the
// returned snapshot.
func inspectMCPForScope(ctx context.Context, scope extensionScope, userHome, codexHome, agyConfigDir string, env []string) (mcpSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return mcpSnapshot{Scope: scope}, err
	}

	userHome = strings.TrimSpace(userHome)
	codexHome = strings.TrimSpace(codexHome)
	agyConfigDir = strings.TrimSpace(agyConfigDir)
	projectDir := scope.normalizedProjectDir()

	envKind := scope.EnvKind
	if envKind == "" {
		envKind = extEnvShared
	}

	snap := mcpSnapshot{Scope: scope}

	inspectCodex := func() {
		if codexHome != "" {
			items, warns := mcpInspectCodexFile(
				filepath.Join(filepath.Clean(codexHome), "config.toml"),
				"codex",
				"global",
				userHome,
				env,
			)
			snap.Servers = append(snap.Servers, items...)
			snap.Warnings = append(snap.Warnings, warns...)
		}
		if projectDir != "" {
			items, warns := mcpInspectCodexFile(
				filepath.Join(projectDir, ".codex", "config.toml"),
				"project (.codex)",
				"project",
				userHome,
				env,
			)
			snap.Servers = append(snap.Servers, items...)
			snap.Warnings = append(snap.Warnings, warns...)
		}
	}

	inspectAGY := func(resolvedAGYDir string) {
		if resolvedAGYDir != "" {
			items, warns := mcpInspectAGYFile(
				filepath.Join(resolvedAGYDir, "mcp_config.json"),
				"agy",
				"global",
				false,
				userHome,
				env,
			)
			snap.Servers = append(snap.Servers, items...)
			snap.Warnings = append(snap.Warnings, warns...)
		}

		disabledPlugins := mcpReadAGYDisabledPlugins(resolvedAGYDir)
		if resolvedAGYDir != "" {
			items, warns := mcpInspectAGYPluginDir(
				filepath.Join(resolvedAGYDir, "plugins"),
				disabledPlugins,
				userHome,
				env,
			)
			snap.Servers = append(snap.Servers, items...)
			snap.Warnings = append(snap.Warnings, warns...)
		}
		if projectDir != "" {
			items, warns := mcpInspectAGYPluginDir(
				filepath.Join(projectDir, ".agents", "plugins"),
				disabledPlugins,
				userHome,
				env,
			)
			snap.Servers = append(snap.Servers, items...)
			snap.Warnings = append(snap.Warnings, warns...)
		}
	}

	switch envKind {
	case extEnvCodex:
		inspectCodex()
	case extEnvAGY:
		inspectAGY(defaultAGYConfigDir(userHome, agyConfigDir))
	case extEnvShared:
		inspectCodex()
		if agyConfigDir != "" {
			inspectAGY(filepath.Clean(agyConfigDir))
		}
	default:
		return snap, fmt.Errorf("unsupported MCP extension scope %q", envKind)
	}

	sort.Slice(snap.Servers, func(i, j int) bool {
		a, b := snap.Servers[i], snap.Servers[j]
		if a.Client != b.Client {
			return a.Client < b.Client
		}
		if a.ReadOnly != b.ReadOnly {
			return !a.ReadOnly
		}
		la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if la != lb {
			return la < lb
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.ID < b.ID
	})

	return snap, nil
}

func mcpInspectCodexFile(configPath, source, idPrefix, userHome string, env []string) ([]mcpServerItem, []string) {
	raw, exists, err := mcpReadRegularFile(configPath)
	if !exists {
		return nil, nil
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("Codex MCP config %s: %v", configPath, err)}
	}
	var parsed codexMCPFileConfig
	if _, err := toml.Decode(string(raw), &parsed); err != nil {
		return nil, []string{fmt.Sprintf("Codex MCP config %s could not be parsed: %v", configPath, err)}
	}
	if len(parsed.MCPServers) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(parsed.MCPServers))
	for name := range parsed.MCPServers {
		if name == codexStatusLineServerName {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	items := make([]mcpServerItem, 0, len(names))
	for _, name := range names {
		cfg := parsed.MCPServers[name]
		enabled := true
		if cfg.Enabled != nil {
			enabled = *cfg.Enabled
		}
		cmd := strings.TrimSpace(cfg.Command)
		serverURL := strings.TrimSpace(cfg.URL)
		transport := mcpDetectTransport(cmd, serverURL)
		envKeys := mcpBuildRedactedEnvKeys(cfg.Env, cfg.EnvVars, cfg.BearerTokenEnvVar, env)

		item := mcpServerItem{
			ID:         fmt.Sprintf("codex:%s:%s", idPrefix, name),
			Name:       name,
			Client:     "codex",
			Transport:  transport,
			Command:    cmd,
			Args:       redactMCPArgs(cfg.Args),
			URL:        redactMCPURL(serverURL),
			EnvKeys:    envKeys,
			Source:     source,
			ConfigPath: configPath,
			Enabled:    enabled,
			Toggleable: true,
			ReadOnly:   false,
		}
		mcpCheckItemHealth(&item, serverURL, userHome, env)
		items = append(items, item)
	}
	return items, nil
}

func mcpInspectAGYFile(configPath, source, idPrefix string, readOnly bool, userHome string, env []string) ([]mcpServerItem, []string) {
	raw, exists, err := mcpReadRegularFile(configPath)
	if !exists {
		return nil, nil
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("Antigravity MCP config %s: %v", configPath, err)}
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var parsed agyMCPFileConfig
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, []string{fmt.Sprintf("Antigravity MCP config %s could not be parsed: %v", configPath, err)}
	}
	if len(parsed.MCPServers) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(parsed.MCPServers))
	for name := range parsed.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)

	items := make([]mcpServerItem, 0, len(names))
	for _, name := range names {
		cfg := parsed.MCPServers[name]
		enabled := true
		if cfg.Disabled != nil {
			enabled = !*cfg.Disabled
		} else if cfg.Enabled != nil {
			enabled = *cfg.Enabled
		}
		cmd := strings.TrimSpace(cfg.Command)
		serverURL := strings.TrimSpace(cfg.URL)
		if serverURL == "" {
			serverURL = strings.TrimSpace(cfg.ServerURL)
		}
		transport := mcpDetectTransport(cmd, serverURL)
		envKeys := mcpBuildRedactedEnvKeys(cfg.Env, nil, "", env)

		item := mcpServerItem{
			ID:         fmt.Sprintf("agy:%s:%s", idPrefix, name),
			Name:       name,
			Client:     "agy",
			Transport:  transport,
			Command:    cmd,
			Args:       redactMCPArgs(cfg.Args),
			URL:        redactMCPURL(serverURL),
			EnvKeys:    envKeys,
			Source:     source,
			ConfigPath: configPath,
			Enabled:    enabled,
			Toggleable: !readOnly,
			ReadOnly:   readOnly,
		}
		mcpCheckItemHealth(&item, serverURL, userHome, env)
		items = append(items, item)
	}
	return items, nil
}

func mcpReadAGYDisabledPlugins(agyConfigDir string) map[string]bool {
	disabled := map[string]bool{}
	if strings.TrimSpace(agyConfigDir) == "" {
		return disabled
	}
	configPath := filepath.Join(agyConfigDir, "config.json")
	raw, exists, err := mcpReadRegularFile(configPath)
	if !exists || err != nil {
		return disabled
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return disabled
	}
	pluginsRaw, ok := doc["plugins"].(map[string]any)
	if !ok {
		return disabled
	}
	for name, val := range pluginsRaw {
		switch typed := val.(type) {
		case bool:
			if !typed {
				disabled[name] = true
			}
		case map[string]any:
			if en, ok := typed["enabled"].(bool); ok && !en {
				disabled[name] = true
			}
			if dis, ok := typed["disabled"].(bool); ok && dis {
				disabled[name] = true
			}
		}
	}
	return disabled
}

func mcpInspectAGYPluginDir(pluginsRoot string, disabledPlugins map[string]bool, userHome string, env []string) ([]mcpServerItem, []string) {
	entries, err := os.ReadDir(pluginsRoot)
	if err != nil {
		return nil, nil
	}
	var items []mcpServerItem
	var warnings []string
	for _, entry := range entries {
		pluginName := entry.Name()
		if strings.HasPrefix(pluginName, ".") {
			continue
		}
		if disabledPlugins[pluginName] {
			continue
		}
		pluginDir := filepath.Join(pluginsRoot, pluginName)
		info, err := os.Stat(pluginDir)
		if err != nil || !info.IsDir() {
			continue
		}
		mcpPath := filepath.Join(pluginDir, "mcp_config.json")
		subItems, subWarns := mcpInspectAGYFile(
			mcpPath,
			"plugin:"+pluginName,
			"plugin:"+pluginName,
			true,
			userHome,
			env,
		)
		items = append(items, subItems...)
		warnings = append(warnings, subWarns...)
	}
	return items, warnings
}

func mcpDetectTransport(command, serverURL string) string {
	if command != "" && serverURL == "" {
		return mcpTransportStdio
	}
	if serverURL != "" && command == "" {
		return mcpTransportHTTP
	}
	if command != "" {
		return mcpTransportStdio
	}
	if serverURL != "" {
		return mcpTransportHTTP
	}
	return ""
}

func mcpBuildRedactedEnvKeys(inline map[string]string, envVars []string, bearerTokenEnvVar string, env []string) []mcpEnvKeyStatus {
	byKey := map[string]mcpEnvKeyStatus{}

	for k, v := range inline {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		isSet := v != ""
		masked := ""
		if isSet {
			masked = mcpSecretMask
		}
		byKey[key] = mcpEnvKeyStatus{
			Key:    key,
			Inline: true,
			IsSet:  isSet,
			Masked: masked,
		}
	}

	addEnvRef := func(rawKey string) {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			return
		}
		if _, exists := byKey[key]; exists {
			return
		}
		byKey[key] = mcpEnvKeyStatus{
			Key:    key,
			Inline: false,
			IsSet:  environmentValue(env, key) != "",
		}
	}

	for _, k := range envVars {
		addEnvRef(k)
	}
	addEnvRef(bearerTokenEnvVar)

	if len(byKey) == 0 {
		return nil
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]mcpEnvKeyStatus, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out
}

func mcpCheckItemHealth(item *mcpServerItem, rawURL, userHome string, env []string) {
	switch item.Transport {
	case mcpTransportStdio:
		_, found := mcpResolveCommand(item.Command, userHome, env)
		item.CommandFound = found
		if !found {
			item.Warning = fmt.Sprintf("Command not found: %s", item.Command)
		}
	case mcpTransportHTTP:
		item.CommandFound = false
		if err := mcpValidateHTTPURL(rawURL); err != nil {
			item.Warning = err.Error()
		}
	default:
		item.CommandFound = false
		item.Warning = "Missing transport (command or url)"
	}
}

func isMCPSecretKeyName(raw string) bool {
	norm := strings.ToLower(strings.TrimSpace(raw))
	norm = strings.ReplaceAll(norm, "-", "_")
	if norm == "" {
		return false
	}
	switch norm {
	case "token", "api_key", "apikey", "key", "secret", "auth", "password", "passwd", "pwd",
		"access_token", "auth_token", "refresh_token", "bearer", "bearer_token",
		"client_secret", "private_key", "session_token", "id_token",
		"credential", "credentials", "x_api_key":
		return true
	}
	for _, suffix := range []string{"_token", "_key", "_secret", "_password", "_passwd", "_auth", "_apikey"} {
		if strings.HasSuffix(norm, suffix) {
			return true
		}
	}
	return false
}

func isMCPSecretHeaderName(raw string) bool {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "authorization", "proxy-authorization", "x-api-key", "api-key", "x-auth-token", "cookie":
		return true
	default:
		return isMCPSecretKeyName(norm)
	}
}

func isMCPSecretCLIFlag(flagName string) bool {
	f := strings.TrimSpace(flagName)
	if f == "-k" {
		return true
	}
	if strings.HasPrefix(f, "--") {
		return isMCPSecretKeyName(strings.TrimPrefix(f, "--"))
	}
	if strings.HasPrefix(f, "-") && len(f) > 2 {
		return isMCPSecretKeyName(strings.TrimPrefix(f, "-"))
	}
	return false
}

func isValidURLScheme(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isAlpha {
				return false
			}
			continue
		}
		if !isAlpha && !isDigit && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func mcpSplitURLParts(raw string) (scheme, authority, pathPart, query string, hasQuery bool, fragment string, ok bool) {
	idx := strings.Index(raw, "://")
	if idx < 1 {
		return "", "", "", "", false, "", false
	}
	scheme = raw[:idx]
	if !isValidURLScheme(scheme) {
		return "", "", "", "", false, "", false
	}
	after := raw[idx+3:]
	if hash := strings.IndexByte(after, '#'); hash >= 0 {
		fragment = after[hash:]
		after = after[:hash]
	}
	if q := strings.IndexByte(after, '?'); q >= 0 {
		query = after[q+1:]
		hasQuery = true
		after = after[:q]
	}
	if slash := strings.IndexByte(after, '/'); slash >= 0 {
		authority = after[:slash]
		pathPart = after[slash:]
	} else {
		authority = after
	}
	return scheme, authority, pathPart, query, hasQuery, fragment, true
}

// redactMCPURL masks URL userinfo (https://user:pass@host -> https://••••••@host)
// and obvious secret query parameters (token, api_key, apikey, key, secret,
// auth, password, access_token, etc.) for safe display and serialization.
func redactMCPURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	scheme, authority, pathPart, query, hasQuery, fragment, ok := mcpSplitURLParts(trimmed)
	if !ok {
		return raw
	}
	changed := false
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = mcpSecretMask + authority[at:]
		changed = true
	}
	if hasQuery && query != "" {
		parts := strings.Split(query, "&")
		for i, part := range parts {
			eq := strings.IndexByte(part, '=')
			if eq < 0 {
				continue
			}
			rawKey := part[:eq]
			rawVal := part[eq+1:]
			key, err := url.QueryUnescape(rawKey)
			if err != nil {
				key = rawKey
			}
			if isMCPSecretKeyName(key) && rawVal != "" {
				parts[i] = rawKey + "=" + mcpSecretMask
				changed = true
			}
		}
		if changed {
			query = strings.Join(parts, "&")
		}
	}
	if !changed {
		return raw
	}
	var b strings.Builder
	b.WriteString(scheme)
	b.WriteString("://")
	b.WriteString(authority)
	b.WriteString(pathPart)
	if hasQuery {
		b.WriteByte('?')
		b.WriteString(query)
	}
	b.WriteString(fragment)
	return b.String()
}

// stripMCPSecretsFromURL removes credential-bearing userinfo and secret query
// parameters from a URL (whether raw or previously redacted), returning a clean
// URL safe to copy into another environment and the list of stripped key tags.
func stripMCPSecretsFromURL(raw string) (string, []string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw, nil
	}
	scheme, authority, pathPart, query, hasQuery, fragment, ok := mcpSplitURLParts(trimmed)
	if !ok {
		return raw, nil
	}
	seen := map[string]bool{}
	var redacted []string
	addKey := func(k string) {
		if !seen[k] {
			seen[k] = true
			redacted = append(redacted, k)
		}
	}

	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
		addKey("url:userinfo")
	}
	if hasQuery && query != "" {
		parts := strings.Split(query, "&")
		kept := make([]string, 0, len(parts))
		for _, part := range parts {
			eq := strings.IndexByte(part, '=')
			if eq >= 0 {
				rawKey := part[:eq]
				rawVal := part[eq+1:]
				key, err := url.QueryUnescape(rawKey)
				if err != nil {
					key = rawKey
				}
				if isMCPSecretKeyName(key) && rawVal != "" {
					addKey("url:" + strings.ToLower(strings.TrimSpace(key)))
					continue
				}
			}
			kept = append(kept, part)
		}
		query = strings.Join(kept, "&")
		if query == "" {
			hasQuery = false
		}
	}
	if len(redacted) == 0 {
		return raw, nil
	}
	sort.Strings(redacted)
	var b strings.Builder
	b.WriteString(scheme)
	b.WriteString("://")
	b.WriteString(authority)
	b.WriteString(pathPart)
	if hasQuery {
		b.WriteByte('?')
		b.WriteString(query)
	}
	b.WriteString(fragment)
	return b.String(), redacted
}

func mcpExtractURLSecrets(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	_, authority, _, query, hasQuery, _, ok := mcpSplitURLParts(trimmed)
	if !ok {
		return nil
	}
	var vals []string
	addVal := func(v string) {
		if len(v) >= 4 && v != mcpSecretMask {
			vals = append(vals, v)
		}
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		userinfo := authority[:at]
		addVal(userinfo)
		if _, pass, hasPass := strings.Cut(userinfo, ":"); hasPass {
			addVal(pass)
			if unesc, err := url.PathUnescape(pass); err == nil {
				addVal(unesc)
			}
		}
	}
	if hasQuery && query != "" {
		for _, part := range strings.Split(query, "&") {
			eq := strings.IndexByte(part, '=')
			if eq < 0 {
				continue
			}
			rawKey := part[:eq]
			rawVal := part[eq+1:]
			key, err := url.QueryUnescape(rawKey)
			if err != nil {
				key = rawKey
			}
			if isMCPSecretKeyName(key) && rawVal != "" {
				addVal(rawVal)
				if unesc, err := url.QueryUnescape(rawVal); err == nil {
					addVal(unesc)
				}
			}
		}
	}
	return vals
}

func redactMCPHeaderArgValue(val string) (redacted string, headerName string, isSecret bool) {
	colon := strings.IndexByte(val, ':')
	if colon <= 0 {
		return val, "", false
	}
	name := strings.TrimSpace(val[:colon])
	body := strings.TrimSpace(val[colon+1:])
	if body == "" || !isMCPSecretHeaderName(name) {
		return val, "", false
	}
	return name + ": " + mcpSecretMask, name, true
}

func mcpLooksLikeHTTPURL(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// redactMCPArgs masks obvious secret values in CLI flags (--token=...,
// --api-key=..., -k/--token <next>, secret --header/-H values, KEY=VAL secret
// pairs, and credential-bearing URL arguments).
func redactMCPArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if mcpLooksLikeHTTPURL(arg) {
			out = append(out, redactMCPURL(arg))
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				flagName := arg[:eq]
				val := arg[eq+1:]
				if isMCPSecretCLIFlag(flagName) && val != "" {
					out = append(out, flagName+"="+mcpSecretMask)
					continue
				}
				if (flagName == "--header" || flagName == "-H") && val != "" {
					if red, _, ok := redactMCPHeaderArgValue(val); ok {
						out = append(out, flagName+"="+red)
						continue
					}
				}
				if mcpLooksLikeHTTPURL(val) {
					out = append(out, flagName+"="+redactMCPURL(val))
					continue
				}
				out = append(out, arg)
				continue
			}
			if isMCPSecretCLIFlag(arg) && i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-") {
				out = append(out, arg, mcpSecretMask)
				i++
				continue
			}
			if (arg == "--header" || arg == "-H") && i+1 < len(args) {
				if red, _, ok := redactMCPHeaderArgValue(args[i+1]); ok {
					out = append(out, arg, red)
					i++
					continue
				}
			}
			out = append(out, arg)
			continue
		}
		if eq := strings.IndexByte(arg, '='); eq > 0 {
			lhs := arg[:eq]
			rhs := arg[eq+1:]
			if isMCPSecretKeyName(lhs) && rhs != "" {
				out = append(out, lhs+"="+mcpSecretMask)
				continue
			}
		}
		out = append(out, arg)
	}
	return out
}

// stripMCPSecretsFromArgs strips secret CLI flag/value pairs and URL
// credentials embedded in CLI arguments, returning the sanitized arg list and
// the sorted list of redacted key tags.
func stripMCPSecretsFromArgs(args []string) ([]string, []string) {
	if len(args) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	var redacted []string
	addKey := func(k string) {
		if !seen[k] {
			seen[k] = true
			redacted = append(redacted, k)
		}
	}
	clean := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if mcpLooksLikeHTTPURL(arg) {
			u, uKeys := stripMCPSecretsFromURL(arg)
			for _, k := range uKeys {
				addKey(k)
			}
			clean = append(clean, u)
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				flagName := arg[:eq]
				val := arg[eq+1:]
				if isMCPSecretCLIFlag(flagName) && val != "" {
					addKey("arg:" + flagName)
					continue
				}
				if (flagName == "--header" || flagName == "-H") && val != "" {
					if _, hdrName, ok := redactMCPHeaderArgValue(val); ok {
						addKey("arg:header:" + strings.ToLower(hdrName))
						continue
					}
				}
				if mcpLooksLikeHTTPURL(val) {
					u, uKeys := stripMCPSecretsFromURL(val)
					for _, k := range uKeys {
						addKey(k)
					}
					clean = append(clean, flagName+"="+u)
					continue
				}
				clean = append(clean, arg)
				continue
			}
			if isMCPSecretCLIFlag(arg) && i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-") {
				addKey("arg:" + arg)
				i++
				continue
			}
			if (arg == "--header" || arg == "-H") && i+1 < len(args) {
				if _, hdrName, ok := redactMCPHeaderArgValue(args[i+1]); ok {
					addKey("arg:header:" + strings.ToLower(hdrName))
					i++
					continue
				}
			}
			clean = append(clean, arg)
			continue
		}
		if eq := strings.IndexByte(arg, '='); eq > 0 {
			lhs := arg[:eq]
			rhs := arg[eq+1:]
			if isMCPSecretKeyName(lhs) && rhs != "" {
				addKey("arg:" + lhs)
				continue
			}
		}
		clean = append(clean, arg)
	}
	if len(redacted) == 0 {
		return append([]string(nil), args...), nil
	}
	sort.Strings(redacted)
	if len(clean) == 0 {
		clean = nil
	}
	return clean, redacted
}

func mcpExtractArgSecrets(args []string) []string {
	var vals []string
	addVal := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) >= 4 && v != mcpSecretMask {
			vals = append(vals, v)
		}
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if mcpLooksLikeHTTPURL(arg) {
			vals = append(vals, mcpExtractURLSecrets(arg)...)
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				flagName := arg[:eq]
				val := arg[eq+1:]
				if isMCPSecretCLIFlag(flagName) && val != "" {
					addVal(val)
					continue
				}
				if (flagName == "--header" || flagName == "-H") && val != "" {
					if _, _, ok := redactMCPHeaderArgValue(val); ok {
						if _, body, hasColon := strings.Cut(val, ":"); hasColon {
							body = strings.TrimSpace(body)
							addVal(body)
							if strings.HasPrefix(strings.ToLower(body), "bearer ") {
								addVal(strings.TrimSpace(body[len("bearer "):]))
							}
						}
					}
					continue
				}
				if mcpLooksLikeHTTPURL(val) {
					vals = append(vals, mcpExtractURLSecrets(val)...)
				}
				continue
			}
			if isMCPSecretCLIFlag(arg) && i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-") {
				addVal(args[i+1])
				i++
				continue
			}
			if (arg == "--header" || arg == "-H") && i+1 < len(args) {
				if _, _, ok := redactMCPHeaderArgValue(args[i+1]); ok {
					if _, body, hasColon := strings.Cut(args[i+1], ":"); hasColon {
						body = strings.TrimSpace(body)
						addVal(body)
						if strings.HasPrefix(strings.ToLower(body), "bearer ") {
							addVal(strings.TrimSpace(body[len("bearer "):]))
						}
					}
					i++
				}
			}
			continue
		}
		if eq := strings.IndexByte(arg, '='); eq > 0 {
			lhs := arg[:eq]
			rhs := arg[eq+1:]
			if isMCPSecretKeyName(lhs) && rhs != "" {
				addVal(rhs)
			}
		}
	}
	return vals
}

func mcpResolveCommand(command, userHome string, env []string) (string, bool) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return "", false
	}
	home := strings.TrimSpace(userHome)
	if home == "" {
		home = strings.TrimSpace(environmentValue(env, "HOME"))
	}
	if strings.HasPrefix(cmd, "~/") && home != "" {
		cmd = filepath.Join(home, cmd[2:])
	}
	if filepath.IsAbs(cmd) || strings.ContainsRune(cmd, os.PathSeparator) || strings.Contains(cmd, "/") {
		if isExecutableFile(cmd) {
			return cmd, true
		}
		return "", false
	}
	pathVal, hasPath := mcpEnvLookup(env, "PATH")
	if !hasPath {
		pathVal = os.Getenv("PATH")
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, cmd)
		if isExecutableFile(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func mcpEnvLookup(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

func mcpReadRegularFile(path string) ([]byte, bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if !info.Mode().IsRegular() {
		return nil, true, errors.New("not a regular file")
	}
	if info.Size() > mcpMaxConfigBytes {
		return nil, true, errors.New("file exceeds 2 MiB size limit")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, mcpMaxConfigBytes+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > mcpMaxConfigBytes {
		return nil, true, errors.New("file exceeds 2 MiB size limit")
	}
	return data, true, nil
}

func validateMCPServerName(name string) error {
	if name == "" {
		return errors.New("MCP server name is required")
	}
	if name != strings.TrimSpace(name) {
		return errors.New("MCP server name must not have leading or trailing whitespace")
	}
	if name == codexStatusLineServerName {
		return fmt.Errorf("MCP server %q is managed internally by Agent Harbor", codexStatusLineServerName)
	}
	if !mcpServerNamePattern.MatchString(name) {
		return fmt.Errorf("invalid MCP server name %q (use letters, digits, '-', '_', '.')", name)
	}
	return nil
}

func mcpNormalizeAddRequest(req mcpAddRequest) (mcpAddRequest, error) {
	if err := validateMCPServerName(req.Name); err != nil {
		return mcpAddRequest{}, err
	}
	out := mcpAddRequest{
		Name:               req.Name,
		Transport:          strings.ToLower(strings.TrimSpace(req.Transport)),
		Command:            strings.TrimSpace(req.Command),
		Args:               append([]string(nil), req.Args...),
		URL:                strings.TrimSpace(req.URL),
		BearerTokenEnvVar:  strings.TrimSpace(req.BearerTokenEnvVar),
		Enabled:            req.Enabled,
		StartupTimeoutSec:  req.StartupTimeoutSec,
		EnabledTools:       req.EnabledTools,
		OmitToolsFrom:      req.OmitToolsFrom,
		JSOutputTokenLimit: req.JSOutputTokenLimit,
	}
	if len(req.Env) > 0 {
		out.Env = make(map[string]string, len(req.Env))
		for k, v := range req.Env {
			key := strings.TrimSpace(k)
			if key == "" {
				continue
			}
			out.Env[key] = v
		}
	}
	if len(req.EnvVars) > 0 {
		seen := map[string]bool{}
		for _, k := range req.EnvVars {
			key := strings.TrimSpace(k)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out.EnvVars = append(out.EnvVars, key)
		}
	}

	switch out.Transport {
	case "", "stdio":
		if out.Transport == "" && out.URL != "" && out.Command == "" {
			out.Transport = mcpTransportHTTP
		} else {
			out.Transport = mcpTransportStdio
		}
	case "http", "streamable-http", "streamable_http":
		out.Transport = mcpTransportHTTP
	default:
		return mcpAddRequest{}, fmt.Errorf("unsupported MCP transport %q", req.Transport)
	}

	switch out.Transport {
	case mcpTransportStdio:
		if out.Command == "" {
			return mcpAddRequest{}, errors.New("stdio MCP server requires a command")
		}
		out.URL = ""
	case mcpTransportHTTP:
		if err := mcpValidateHTTPURL(out.URL); err != nil {
			return mcpAddRequest{}, err
		}
		out.Command = ""
		out.Args = nil
	}
	return out, nil
}

func mcpValidateHTTPURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("HTTP MCP server requires a url")
	}
	u, err := url.Parse(raw)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) && uerr.Err != nil {
			return fmt.Errorf("invalid MCP server URL: %v", uerr.Err)
		}
		return errors.New("invalid MCP server URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return errors.New("MCP server URL must use http:// or https:// with a host")
	}
	return nil
}

// toggleCodexMCPServer losslessly updates or inserts `enabled = true/false`
// inside [mcp_servers.<name>] in $CODEX_HOME/config.toml, validates the
// resulting TOML, and writes atomically.
func toggleCodexMCPServer(codexHome, name string, enabled bool) error {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" {
		return errors.New("Codex home directory is required")
	}
	if err := validateMCPServerName(name); err != nil {
		return err
	}
	configPath := filepath.Join(codexHome, "config.toml")
	raw, exists, err := mcpReadRegularFile(configPath)
	if !exists {
		return fmt.Errorf("Codex config.toml not found at %s", configPath)
	}
	if err != nil {
		return err
	}
	existing := string(raw)

	var parsed codexMCPFileConfig
	if _, err := toml.Decode(existing, &parsed); err != nil {
		return fmt.Errorf("Codex config.toml could not be parsed: %w", err)
	}
	if _, ok := parsed.MCPServers[name]; !ok {
		return fmt.Errorf("MCP server %q not found in %s", name, configPath)
	}

	lines := mcpSplitLines(existing)
	start, end := mcpFindTOMLTableBlock(lines, []string{"mcp_servers", name})
	if start < 0 {
		return fmt.Errorf("MCP server %q is not defined as a standalone [mcp_servers.%s] block; edit config.toml directly", name, mcpFormatTOMLKey(name))
	}

	enabledLine := "enabled = " + strconv.FormatBool(enabled)
	replaced := false
	for i := start + 1; i < end; i++ {
		if key, indent, comment, ok := mcpParseTOMLKeyLine(lines[i]); ok && key == "enabled" {
			lines[i] = indent + enabledLine + comment
			replaced = true
			break
		}
	}
	if !replaced {
		insertAt := end
		for insertAt > start+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		updatedLines := make([]string, 0, len(lines)+1)
		updatedLines = append(updatedLines, lines[:insertAt]...)
		updatedLines = append(updatedLines, enabledLine)
		updatedLines = append(updatedLines, lines[insertAt:]...)
		lines = updatedLines
	}

	updated := strings.Join(lines, "\n") + "\n"
	if _, err := toml.Decode(updated, new(map[string]any)); err != nil {
		return fmt.Errorf("updated Codex config.toml failed TOML validation: %w", err)
	}
	var verify codexMCPFileConfig
	if _, err := toml.Decode(updated, &verify); err != nil {
		return fmt.Errorf("updated Codex config.toml failed verification: %w", err)
	}
	if entry, ok := verify.MCPServers[name]; !ok || entry.Enabled == nil || *entry.Enabled != enabled {
		return fmt.Errorf("failed to verify updated enabled state for MCP server %q", name)
	}
	return writeStateFile(configPath, []byte(updated))
}

// addCodexMCPServer losslessly appends a new [mcp_servers.<name>] block to
// $CODEX_HOME/config.toml after validating the request and resulting TOML.
func addCodexMCPServer(codexHome string, req mcpAddRequest) error {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" {
		return errors.New("Codex home directory is required")
	}
	norm, err := mcpNormalizeAddRequest(req)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		return err
	}
	configPath := filepath.Join(codexHome, "config.toml")
	raw, exists, err := mcpReadRegularFile(configPath)
	if err != nil {
		return err
	}
	existing := ""
	if exists {
		existing = string(raw)
		var parsed codexMCPFileConfig
		if _, err := toml.Decode(existing, &parsed); err != nil {
			return fmt.Errorf("Codex config.toml could not be parsed: %w", err)
		}
		if _, dup := parsed.MCPServers[norm.Name]; dup {
			return fmt.Errorf("%w in Codex config: %s", errMCPServerExists, norm.Name)
		}
	}

	block := mcpRenderCodexTOMLBlock(norm)
	var out []string
	if strings.TrimSpace(existing) != "" {
		out = mcpSplitLines(existing)
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		if len(out) > 0 {
			out = append(out, "")
		}
	}
	out = append(out, block...)
	updated := strings.Join(out, "\n") + "\n"

	if _, err := toml.Decode(updated, new(map[string]any)); err != nil {
		return fmt.Errorf("generated Codex config.toml failed TOML validation: %w", err)
	}
	return writeStateFile(configPath, []byte(updated))
}

// removeCodexMCPServer losslessly removes [mcp_servers.<name>] and any of its
// nested subtables (such as [mcp_servers.<name>.env]) from $CODEX_HOME/config.toml.
func removeCodexMCPServer(codexHome, name string) error {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" {
		return errors.New("Codex home directory is required")
	}
	if err := validateMCPServerName(name); err != nil {
		return err
	}
	configPath := filepath.Join(codexHome, "config.toml")
	raw, exists, err := mcpReadRegularFile(configPath)
	if !exists {
		return fmt.Errorf("Codex config.toml not found at %s", configPath)
	}
	if err != nil {
		return err
	}
	existing := string(raw)

	var parsed codexMCPFileConfig
	if _, err := toml.Decode(existing, &parsed); err != nil {
		return fmt.Errorf("Codex config.toml could not be parsed: %w", err)
	}
	if _, ok := parsed.MCPServers[name]; !ok {
		return fmt.Errorf("MCP server %q not found in %s", name, configPath)
	}

	lines := mcpSplitLines(existing)
	var out []string
	removedAny := false
	for i := 0; i < len(lines); {
		if segs, _, ok := mcpParseTOMLTableHeader(lines[i]); ok && len(segs) >= 2 && segs[0] == "mcp_servers" && segs[1] == name {
			removedAny = true
			i++
			for i < len(lines) {
				if _, _, nextHeader := mcpParseTOMLTableHeader(lines[i]); nextHeader {
					break
				}
				i++
			}
			continue
		}
		out = append(out, lines[i])
		i++
	}
	if !removedAny {
		return fmt.Errorf("MCP server %q is not defined as a removable [mcp_servers.%s] table; edit config.toml directly", name, mcpFormatTOMLKey(name))
	}

	out = mcpTidyBlankLines(out)
	updated := ""
	if len(out) > 0 {
		updated = strings.Join(out, "\n") + "\n"
	}

	var verify codexMCPFileConfig
	if _, err := toml.Decode(updated, &verify); err != nil {
		return fmt.Errorf("updated Codex config.toml failed TOML validation: %w", err)
	}
	if _, stillExists := verify.MCPServers[name]; stillExists {
		return fmt.Errorf("MCP server %q is still present after removal; edit config.toml directly", name)
	}
	return writeStateFile(configPath, []byte(updated))
}

// toggleAGYMCPServer prefers `agy mcp enable/disable <name>` with an 8-second
// timeout when agyBin is provided, or safely updates `disabled` in
// mcp_config.json preserving all unrelated keys when the CLI is absent.
func toggleAGYMCPServer(ctx context.Context, agyBin, agyConfigDir, name string, enabled bool, env []string) error {
	if err := validateMCPServerName(name); err != nil {
		return err
	}
	agyBin = strings.TrimSpace(agyBin)
	agyConfigDir = strings.TrimSpace(agyConfigDir)

	if agyBin != "" {
		action := "disable"
		if enabled {
			action = "enable"
		}
		cmdCtx, cancel := context.WithTimeout(ctx, mcpAGYToggleTimeout)
		defer cancel()
		cmd := exec.CommandContext(cmdCtx, agyBin, "mcp", action, name)
		cmdEnv := append([]string(nil), env...)
		if len(cmdEnv) == 0 {
			cmdEnv = os.Environ()
		}
		if agyConfigDir != "" {
			cmdEnv = mcpSetEnvVar(cmdEnv, "ANTIGRAVITY_CLI_CONFIG_DIR", agyConfigDir)
		}
		cmd.Env = cmdEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return fmt.Errorf("agy mcp %s %s failed: %s", action, name, cleanUI(msg))
			}
			return fmt.Errorf("agy mcp %s %s failed: %w", action, name, err)
		}
		return nil
	}

	if agyConfigDir == "" {
		return errors.New("Antigravity config directory is required")
	}
	configPath := filepath.Join(agyConfigDir, "mcp_config.json")
	root, servers, err := mcpReadAGYConfigMap(configPath, false)
	if err != nil {
		return err
	}
	entryRaw, exists := servers[name]
	if !exists {
		return fmt.Errorf("MCP server %q not found in %s", name, configPath)
	}
	entryObj, ok := entryRaw.(map[string]any)
	if !ok {
		return fmt.Errorf("MCP server %q in %s is not a JSON object", name, configPath)
	}
	entryObj["disabled"] = !enabled
	delete(entryObj, "enabled")
	servers[name] = entryObj
	root["mcpServers"] = servers
	return mcpWriteAGYConfigMap(configPath, root)
}

// addAGYMCPServer losslessly inserts a new MCP server into
// <agyConfigDir>/mcp_config.json while preserving all unrelated top-level and
// server keys.
func addAGYMCPServer(agyConfigDir string, req mcpAddRequest) error {
	agyConfigDir = strings.TrimSpace(agyConfigDir)
	if agyConfigDir == "" {
		return errors.New("Antigravity config directory is required")
	}
	norm, err := mcpNormalizeAddRequest(req)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(agyConfigDir, 0700); err != nil {
		return err
	}
	configPath := filepath.Join(agyConfigDir, "mcp_config.json")
	root, servers, err := mcpReadAGYConfigMap(configPath, true)
	if err != nil {
		return err
	}
	if _, exists := servers[norm.Name]; exists {
		return fmt.Errorf("MCP server %q already exists in Antigravity config", norm.Name)
	}

	entry := mcpBuildAGYServerObject(norm)
	servers[norm.Name] = entry
	root["mcpServers"] = servers
	return mcpWriteAGYConfigMap(configPath, root)
}

// removeAGYMCPServer losslessly removes an MCP server from
// <agyConfigDir>/mcp_config.json while preserving all unrelated keys.
func removeAGYMCPServer(agyConfigDir, name string) error {
	agyConfigDir = strings.TrimSpace(agyConfigDir)
	if agyConfigDir == "" {
		return errors.New("Antigravity config directory is required")
	}
	if err := validateMCPServerName(name); err != nil {
		return err
	}
	configPath := filepath.Join(agyConfigDir, "mcp_config.json")
	root, servers, err := mcpReadAGYConfigMap(configPath, false)
	if err != nil {
		return err
	}
	if _, exists := servers[name]; !exists {
		return fmt.Errorf("MCP server %q not found in %s", name, configPath)
	}
	delete(servers, name)
	root["mcpServers"] = servers
	return mcpWriteAGYConfigMap(configPath, root)
}

// buildMCPCopyPlan builds a one-way explicit copy plan from a discovered MCP
// server item to a target client ("codex" or "agy"). Inline secret values,
// credential-bearing URL userinfo/query params, and secret CLI args are
// stripped by design: Codex targets receive env_vars references and AGY targets
// receive empty placeholders, with RedactedKeys flagged in the plan preview.
// OAuth token stores are never copied.
func buildMCPCopyPlan(item mcpServerItem, targetClient string) mcpCopyPlan {
	target := strings.ToLower(strings.TrimSpace(targetClient))
	enabled := item.Enabled
	cleanURL, urlRedacted := stripMCPSecretsFromURL(item.URL)
	cleanArgs, argRedacted := stripMCPSecretsFromArgs(item.Args)

	req := mcpAddRequest{
		Name:      item.Name,
		Transport: item.Transport,
		Command:   item.Command,
		Args:      cleanArgs,
		URL:       cleanURL,
		Enabled:   &enabled,
	}

	plan := mcpCopyPlan{
		SourceClient: item.Client,
		TargetClient: target,
		ServerName:   item.Name,
		Transport:    item.Transport,
		Request:      req,
	}

	var envRedactedKeys []string
	var envVarKeys []string
	for _, ek := range item.EnvKeys {
		if ek.Key == "" {
			continue
		}
		if ek.Inline {
			envRedactedKeys = append(envRedactedKeys, ek.Key)
		} else {
			envVarKeys = append(envVarKeys, ek.Key)
		}
	}
	sort.Strings(envRedactedKeys)
	sort.Strings(envVarKeys)

	seenRedacted := map[string]bool{}
	var allRedacted []string
	appendRedacted := func(keys []string) {
		for _, k := range keys {
			if k == "" || seenRedacted[k] {
				continue
			}
			seenRedacted[k] = true
			allRedacted = append(allRedacted, k)
		}
	}
	appendRedacted(envRedactedKeys)
	appendRedacted(urlRedacted)
	appendRedacted(argRedacted)
	sort.Strings(allRedacted)

	plan.RedactedKeys = allRedacted
	plan.EnvVarKeys = envVarKeys
	plan.StrippedSecrets = len(allRedacted) > 0

	allEnvKeys := make([]string, 0, len(envRedactedKeys)+len(envVarKeys))
	allEnvKeys = append(allEnvKeys, envRedactedKeys...)
	allEnvKeys = append(allEnvKeys, envVarKeys...)
	sort.Strings(allEnvKeys)

	switch target {
	case "codex":
		if len(allEnvKeys) > 0 {
			plan.Request.EnvVars = allEnvKeys
		}
		plan.Request.Env = nil
		if len(envRedactedKeys) > 0 {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf(
				"Inline secret values stripped for %s and converted to Codex env_vars references; set them in your environment or edit config.toml.",
				strings.Join(envRedactedKeys, ", "),
			))
		}
		plan.Preview = strings.Join(mcpRenderCodexTOMLBlock(plan.Request), "\n")
	case "agy":
		if len(allEnvKeys) > 0 {
			plan.Request.Env = make(map[string]string, len(allEnvKeys))
			for _, k := range allEnvKeys {
				plan.Request.Env[k] = ""
			}
		}
		plan.Request.EnvVars = nil
		if len(envRedactedKeys) > 0 {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf(
				"Inline secret values stripped for %s and replaced with empty placeholders; populate them manually in mcp_config.json.",
				strings.Join(envRedactedKeys, ", "),
			))
		} else if len(envVarKeys) > 0 {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf(
				"Environment variable references (%s) converted to empty placeholders in mcp_config.json; populate values if required.",
				strings.Join(envVarKeys, ", "),
			))
		}
		previewObj := map[string]any{
			"mcpServers": map[string]any{
				plan.ServerName: mcpBuildAGYServerObject(plan.Request),
			},
		}
		if encoded, err := json.MarshalIndent(previewObj, "", "  "); err == nil {
			plan.Preview = string(encoded)
		}
	default:
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("Unsupported target client %q", targetClient))
	}

	if len(urlRedacted) > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf(
			"Credential-bearing URL components stripped (%s); configure those credentials separately in the destination.",
			strings.Join(urlRedacted, ", "),
		))
	}
	if len(argRedacted) > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf(
			"Secret CLI arguments stripped (%s); configure those credentials separately in the destination.",
			strings.Join(argRedacted, ", "),
		))
	}

	if item.Transport == mcpTransportHTTP {
		plan.Warnings = append(plan.Warnings, "OAuth tokens and login state are never copied; authenticate separately in the target environment if required.")
	}
	return plan
}

// executeMCPCopy executes a previously built one-way copy plan into either a
// Codex Profile home or an Antigravity config directory without ever copying
// OAuth token stores or raw secrets.
func executeMCPCopy(plan mcpCopyPlan, dstCodexHome, dstAGYConfigDir string) error {
	req := plan.Request
	if strings.TrimSpace(req.Name) == "" {
		req.Name = plan.ServerName
	}
	if err := validateMCPServerName(req.Name); err != nil {
		return err
	}
	req.URL, _ = stripMCPSecretsFromURL(req.URL)
	req.Args, _ = stripMCPSecretsFromArgs(req.Args)

	switch strings.ToLower(strings.TrimSpace(plan.TargetClient)) {
	case "codex":
		// Ensure inline secrets cannot accidentally slip through a copy plan.
		if len(req.Env) > 0 {
			for k := range req.Env {
				req.EnvVars = append(req.EnvVars, k)
			}
			req.Env = nil
		}
		return addCodexMCPServer(dstCodexHome, req)
	case "agy":
		if len(req.Env) > 0 {
			sanitized := make(map[string]string, len(req.Env))
			for k := range req.Env {
				sanitized[k] = ""
			}
			req.Env = sanitized
		}
		return addAGYMCPServer(dstAGYConfigDir, req)
	default:
		return fmt.Errorf("unsupported MCP copy target client %q", plan.TargetClient)
	}
}

func mcpRenderCodexTOMLBlock(req mcpAddRequest) []string {
	key := mcpFormatTOMLKey(req.Name)
	lines := []string{
		"[mcp_servers." + key + "]",
	}
	if req.Transport == mcpTransportHTTP || (req.Transport == "" && req.URL != "" && req.Command == "") {
		lines = append(lines, "url = "+strconv.Quote(req.URL))
		if req.BearerTokenEnvVar != "" {
			lines = append(lines, "bearer_token_env_var = "+strconv.Quote(req.BearerTokenEnvVar))
		}
	} else {
		lines = append(lines, "command = "+strconv.Quote(req.Command))
		if len(req.Args) > 0 {
			lines = append(lines, "args = "+mcpFormatTOMLStringArray(req.Args))
		}
	}
	if len(req.EnvVars) > 0 {
		sortedVars := append([]string(nil), req.EnvVars...)
		sort.Strings(sortedVars)
		lines = append(lines, "env_vars = "+mcpFormatTOMLStringArray(sortedVars))
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	lines = append(lines, "enabled = "+strconv.FormatBool(enabled))
	if req.StartupTimeoutSec > 0 {
		lines = append(lines, "startup_timeout_sec = "+strconv.FormatUint(req.StartupTimeoutSec, 10))
	}
	if len(req.EnabledTools) > 0 {
		lines = append(lines, "enabled_tools = "+mcpFormatTOMLStringArray(req.EnabledTools))
	}
	if len(req.OmitToolsFrom) > 0 {
		lines = append(lines, "omit_tools_from = "+mcpFormatTOMLStringArray(req.OmitToolsFrom))
	}
	if req.JSOutputTokenLimit > 0 {
		lines = append(lines, "", "[mcp_servers."+key+".tools.js]", "output_token_limit = "+strconv.FormatUint(req.JSOutputTokenLimit, 10))
	}

	if len(req.Env) > 0 {
		envKeys := make([]string, 0, len(req.Env))
		for k := range req.Env {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		lines = append(lines, "", "[mcp_servers."+key+".env]")
		for _, k := range envKeys {
			lines = append(lines, mcpFormatTOMLKey(k)+" = "+strconv.Quote(req.Env[k]))
		}
	}
	return lines
}

func mcpBuildAGYServerObject(req mcpAddRequest) map[string]any {
	entry := map[string]any{}
	if req.Transport == mcpTransportHTTP || (req.Transport == "" && req.URL != "" && req.Command == "") {
		entry["url"] = req.URL
	} else {
		entry["command"] = req.Command
		if len(req.Args) > 0 {
			entry["args"] = append([]string(nil), req.Args...)
		}
	}
	if len(req.Env) > 0 {
		envCopy := make(map[string]string, len(req.Env))
		for k, v := range req.Env {
			envCopy[k] = v
		}
		entry["env"] = envCopy
	}
	if req.Enabled != nil && !*req.Enabled {
		entry["disabled"] = true
	}
	return entry
}

func mcpReadAGYConfigMap(configPath string, createIfMissing bool) (map[string]any, map[string]any, error) {
	raw, exists, err := mcpReadRegularFile(configPath)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		if !createIfMissing {
			return nil, nil, fmt.Errorf("Antigravity mcp_config.json not found at %s", configPath)
		}
		servers := map[string]any{}
		return map[string]any{"mcpServers": servers}, servers, nil
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, nil, fmt.Errorf("Antigravity mcp_config.json could not be parsed: %w", err)
	}
	if root == nil {
		root = map[string]any{}
	}
	serversRaw, hasServers := root["mcpServers"]
	if !hasServers || serversRaw == nil {
		servers := map[string]any{}
		root["mcpServers"] = servers
		return root, servers, nil
	}
	servers, ok := serversRaw.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("Antigravity mcp_config.json field mcpServers must be an object")
	}
	return root, servers, nil
}

func mcpWriteAGYConfigMap(configPath string, root map[string]any) error {
	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return writeStateFile(configPath, encoded)
}

func mcpFormatTOMLKey(key string) string {
	if mcpTOMLBareKeyRegex.MatchString(key) {
		return key
	}
	return strconv.Quote(key)
}

func mcpFormatTOMLStringArray(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func mcpSplitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	trimmed := strings.TrimRight(s, "\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func mcpTidyBlankLines(lines []string) []string {
	var out []string
	prevBlank := false
	for _, line := range lines {
		blank := strings.TrimSpace(line) == ""
		if blank {
			if len(out) == 0 || prevBlank {
				continue
			}
			prevBlank = true
			out = append(out, "")
			continue
		}
		prevBlank = false
		out = append(out, line)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return out
}

func mcpFindTOMLTableBlock(lines []string, target []string) (start, end int) {
	start = -1
	end = -1
	for i := 0; i < len(lines); i++ {
		segs, isArray, ok := mcpParseTOMLTableHeader(lines[i])
		if !ok || isArray || !mcpStringSlicesEqual(segs, target) {
			continue
		}
		start = i
		end = i + 1
		for end < len(lines) {
			if _, _, nextHeader := mcpParseTOMLTableHeader(lines[end]); nextHeader {
				break
			}
			end++
		}
		return start, end
	}
	return -1, -1
}

// mcpParseTOMLTableHeader parses a TOML table header line such as
// `[mcp_servers.github]`, `[mcp_servers."my.srv"] # comment`, or `[[skills.config]]`.
func mcpParseTOMLTableHeader(line string) (segments []string, isArray bool, ok bool) {
	trimmed := strings.TrimSpace(mcpStripTOMLComment(line))
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		return nil, false, false
	}
	inner := trimmed
	if strings.HasPrefix(inner, "[[") && strings.HasSuffix(inner, "]]") {
		isArray = true
		inner = strings.TrimSpace(inner[2 : len(inner)-2])
	} else {
		inner = strings.TrimSpace(inner[1 : len(inner)-1])
	}
	if inner == "" {
		return nil, false, false
	}
	segs, err := mcpSplitTOMLDottedKey(inner)
	if err != nil || len(segs) == 0 {
		return nil, false, false
	}
	return segs, isArray, true
}

func mcpSplitTOMLDottedKey(s string) ([]string, error) {
	var segs []string
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		switch s[i] {
		case '"':
			end := i + 1
			for end < len(s) {
				if s[end] == '\\' && end+1 < len(s) {
					end += 2
					continue
				}
				if s[end] == '"' {
					break
				}
				end++
			}
			if end >= len(s) {
				return nil, errors.New("unterminated double-quoted TOML key")
			}
			unquoted, err := strconv.Unquote(s[i : end+1])
			if err != nil {
				return nil, err
			}
			segs = append(segs, unquoted)
			i = end + 1
		case '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return nil, errors.New("unterminated single-quoted TOML key")
			}
			segs = append(segs, s[i+1:i+1+end])
			i = i + 1 + end + 1
		default:
			start := i
			for i < len(s) && s[i] != '.' && s[i] != ' ' && s[i] != '\t' {
				i++
			}
			seg := s[start:i]
			if seg == "" {
				return nil, errors.New("empty TOML key segment")
			}
			segs = append(segs, seg)
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) {
			if s[i] != '.' {
				return nil, errors.New("unexpected character in TOML table header")
			}
			i++
			if i >= len(s) {
				return nil, errors.New("trailing dot in TOML table header")
			}
		}
	}
	return segs, nil
}

func mcpStripTOMLComment(line string) string {
	inDouble := false
	inSingle := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inDouble {
			if c == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return line[:i]
		}
	}
	return line
}

func mcpParseTOMLKeyLine(line string) (key, indent, trailingComment string, ok bool) {
	trimmedLeft := strings.TrimLeft(line, " \t")
	indent = line[:len(line)-len(trimmedLeft)]
	if trimmedLeft == "" || strings.HasPrefix(trimmedLeft, "#") || strings.HasPrefix(trimmedLeft, "[") {
		return "", "", "", false
	}
	stripped := mcpStripTOMLComment(trimmedLeft)
	if len(stripped) < len(trimmedLeft) {
		commentPart := trimmedLeft[len(stripped):]
		trimmedBeforeComment := strings.TrimRight(stripped, " \t")
		spacing := stripped[len(trimmedBeforeComment):]
		trailingComment = spacing + commentPart
		stripped = trimmedBeforeComment
	}
	lhs, _, found := strings.Cut(stripped, "=")
	if !found {
		return "", "", "", false
	}
	lhs = strings.TrimSpace(lhs)
	if lhs == "" {
		return "", "", "", false
	}
	if strings.HasPrefix(lhs, `"`) && strings.HasSuffix(lhs, `"`) {
		if unq, err := strconv.Unquote(lhs); err == nil {
			lhs = unq
		}
	} else if strings.HasPrefix(lhs, `'`) && strings.HasSuffix(lhs, `'`) && len(lhs) >= 2 {
		lhs = lhs[1 : len(lhs)-1]
	}
	return lhs, indent, trailingComment, true
}

func mcpStringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func mcpSetEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

// parseMCPAddInput parses a user-entered MCP server name and target (either a
// Streamable HTTP URL or a shell-quoted Stdio command) into an mcpAddRequest.
func parseMCPAddInput(name, rawTarget string) (mcpAddRequest, error) {
	name = strings.TrimSpace(name)
	target := strings.TrimSpace(rawTarget)
	if name == "" || target == "" {
		return mcpAddRequest{}, errors.New("Server name and command or URL are required.")
	}
	enabled := true
	req := mcpAddRequest{Name: name, Enabled: &enabled}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		req.Transport = mcpTransportHTTP
		req.URL = target
		return req, nil
	}
	words := splitShellWords(target)
	if len(words) == 0 {
		return mcpAddRequest{}, errors.New("Enter a valid command or URL.")
	}
	req.Transport = mcpTransportStdio
	req.Command = words[0]
	if len(words) > 1 {
		req.Args = words[1:]
	}
	return req, nil
}
