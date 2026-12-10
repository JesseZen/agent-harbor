package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

type extensionCategory string

const (
	extCatSkills  extensionCategory = "skills"
	extCatHooks   extensionCategory = "hooks"
	extCatMCP     extensionCategory = "mcp"
	extCatPlugins extensionCategory = "plugins"
	extCatRules   extensionCategory = "rules"
)

var allExtensionCategories = []extensionCategory{
	extCatSkills,
	extCatHooks,
	extCatMCP,
	extCatPlugins,
	extCatRules,
}

func (c extensionCategory) Number() int {
	switch c {
	case extCatSkills:
		return 1
	case extCatHooks:
		return 2
	case extCatMCP:
		return 3
	case extCatPlugins:
		return 4
	case extCatRules:
		return 5
	default:
		return 0
	}
}

func (c extensionCategory) Label() string {
	switch c {
	case extCatSkills:
		return "Skills"
	case extCatHooks:
		return "Hooks"
	case extCatMCP:
		return "MCP Servers"
	case extCatPlugins:
		return "Plugins"
	case extCatRules:
		return "Instructions & Agents"
	default:
		return string(c)
	}
}

func (c extensionCategory) ShortLabel() string {
	switch c {
	case extCatMCP:
		return "MCP"
	case extCatRules:
		return "Instructions"
	default:
		return c.Label()
	}
}

type extensionEnvKind string

const (
	extEnvShared extensionEnvKind = "shared"
	extEnvCodex  extensionEnvKind = "codex"
	extEnvAGY    extensionEnvKind = "agy"
	extEnvClaude extensionEnvKind = "claude"
)

type extensionScope struct {
	EnvKind    extensionEnvKind `json:"env_kind"`
	Binding    *profileBinding  `json:"binding,omitempty"`
	ProjectDir string           `json:"project_dir,omitempty"`
}

func (s extensionScope) normalizedProjectDir() string {
	dir := strings.TrimSpace(s.ProjectDir)
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

func (s extensionScope) scopeKey() string {
	envKind := s.EnvKind
	if envKind == "" {
		envKind = extEnvShared
	}
	bindingKey := "-"
	if s.Binding != nil {
		bindingKey = strings.Join([]string{
			s.Binding.WorkspaceID,
			s.Binding.ProfileID,
			s.Binding.Client,
			s.Binding.EnvironmentID,
		}, ":")
	}
	return fmt.Sprintf("%s|%s|%s", envKind, bindingKey, s.normalizedProjectDir())
}

func (s extensionScope) Equal(other extensionScope) bool {
	return s.scopeKey() == other.scopeKey()
}

func (s extensionScope) EnvLabel(profileName string) string {
	switch s.EnvKind {
	case extEnvShared:
		return "Shared (~/.agents)"
	case extEnvAGY:
		return "Antigravity"
	case extEnvClaude:
		if strings.TrimSpace(profileName) != "" {
			return "Claude · " + strings.TrimSpace(profileName)
		}
		return "Claude"
	case extEnvCodex:
		if strings.TrimSpace(profileName) != "" {
			return "Codex · " + strings.TrimSpace(profileName)
		}
		return "Codex"
	default:
		return string(s.EnvKind)
	}
}

type extensionCommandOutcome struct {
	Stdout     string `json:"stdout,omitempty"`
	Stderr     string `json:"stderr,omitempty"`
	ExitCode   int    `json:"exit_code"`
	DurationMs int64  `json:"duration_ms"`
	Err        error  `json:"-"`
	ErrorText  string `json:"error,omitempty"`
}

type skillSourceMetadata struct {
	Name         string `json:"name,omitempty"`
	Source       string `json:"source"`
	SourceURL    string `json:"source_url,omitempty"`
	Subpath      string `json:"subpath,omitempty"`
	CommitOrHash string `json:"commit_or_hash,omitempty"`
	InstalledAt  string `json:"installed_at,omitempty"`
	Bundled      bool   `json:"bundled,omitempty"`
	FileCount    int    `json:"file_count,omitempty"`
}

type skillVisibility struct {
	CodexVisible  bool   `json:"codex_visible"`
	CodexEnabled  bool   `json:"codex_enabled,omitempty"`
	AGYVisible    bool   `json:"agy_visible"`
	ProjectScoped bool   `json:"project_scoped,omitempty"`
	Summary       string `json:"summary,omitempty"`
}

type skillEntry struct {
	ID            string               `json:"id"`
	Name          string               `json:"name"`
	Description   string               `json:"description,omitempty"`
	Source        string               `json:"source"`
	Scope         string               `json:"scope"`
	Path          string               `json:"path"`
	Dir           string               `json:"dir"`
	CanonicalDir  string               `json:"canonical_dir,omitempty"`
	Enabled       bool                 `json:"enabled"`
	Toggleable    bool                 `json:"toggleable"`
	ToggleHint    string               `json:"toggle_hint,omitempty"`
	Clients       []string             `json:"clients,omitempty"`
	Visibility    skillVisibility      `json:"visibility"`
	Shareable     bool                 `json:"shareable,omitempty"`
	IsBuiltIn     bool                 `json:"is_built_in,omitempty"`
	BuiltInStatus string               `json:"built_in_status,omitempty"`
	BuiltInFiles  []string             `json:"built_in_files,omitempty"`
	Metadata      *skillSourceMetadata `json:"metadata,omitempty"`
	Updatable     bool                 `json:"updatable,omitempty"`
	Removable     bool                 `json:"removable,omitempty"`
	Symlink       bool                 `json:"symlink,omitempty"`
}

type skillInstallTarget string

const (
	skillInstallSharedGlobal skillInstallTarget = "shared"  // ~/.agents/skills (Codex + AGY)
	skillInstallEnvOnly      skillInstallTarget = "env"     // $CODEX_HOME/skills (this Codex Profile only) or ~/.gemini/config/skills (AGY only)
	skillInstallProject      skillInstallTarget = "project" // <ProjectDir>/.agents/skills (this repo, Codex + AGY)
)

type skillInstallResult struct {
	Name      string              `json:"name"`
	Dir       string              `json:"dir"`
	SkillFile string              `json:"skill_file"`
	Action    string              `json:"action"`
	Metadata  skillSourceMetadata `json:"metadata"`
}

type skillSnapshot struct {
	Scope     extensionScope `json:"scope"`
	SkillsCLI string         `json:"skills_cli,omitempty"`
	Skills    []skillEntry   `json:"skills"`
	Warnings  []string       `json:"warnings,omitempty"`
}

type hookBridgeItem struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Status        string   `json:"status"`
	Summary       string   `json:"summary"`
	Details       []string `json:"details,omitempty"`
	Fixable       bool     `json:"fixable,omitempty"`
	FixLabel      string   `json:"fix_label,omitempty"`
	ConfigPath    string   `json:"config_path,omitempty"`
	ToastDelivery string   `json:"toast_delivery,omitempty"`
	ToastDelaySec int      `json:"toast_delay_seconds,omitempty"`
	SoundEnabled  *bool    `json:"sound_enabled,omitempty"`
}

type clientHookItem struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Client         string `json:"client"`
	Event          string `json:"event"`
	Matcher        string `json:"matcher,omitempty"`
	Type           string `json:"type"`
	Command        string `json:"command,omitempty"`
	ResolvedBinary string `json:"resolved_binary,omitempty"`
	Source         string `json:"source"`
	ConfigPath     string `json:"config_path"`
	Enabled        bool   `json:"enabled"`
	Toggleable     bool   `json:"toggleable"`
	ReadOnly       bool   `json:"read_only,omitempty"`
	Warning        string `json:"warning,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

type workspaceHookEntry struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Enabled            bool     `json:"enabled"`
	Events             []string `json:"events"`
	MinDurationSeconds int      `json:"min_duration_seconds"`
	OnlyUnfocused      bool     `json:"only_unfocused"`
	Clients            []string `json:"clients,omitempty"`
	Command            string   `json:"command"`
	ConfigPath         string   `json:"config_path,omitempty"`
	TimeoutSeconds     int      `json:"timeout_seconds"`
}

type hooksSnapshot struct {
	Scope          extensionScope       `json:"scope"`
	Bridges        []hookBridgeItem     `json:"bridges,omitempty"`
	ClientHooks    []clientHookItem     `json:"client_hooks,omitempty"`
	WorkspaceHooks []workspaceHookEntry `json:"workspace_hooks,omitempty"`
	Warnings       []string             `json:"warnings,omitempty"`
}

type mcpEnvKeyStatus struct {
	Key    string `json:"key"`
	Inline bool   `json:"inline,omitempty"`
	IsSet  bool   `json:"is_set"`
	Masked string `json:"masked,omitempty"`
}

type mcpProbeResult struct {
	Connected  bool     `json:"connected"`
	DurationMs int64    `json:"duration_ms"`
	ServerName string   `json:"server_name,omitempty"`
	Tools      []string `json:"tools,omitempty"`
	ToolCount  int      `json:"tool_count"`
	Error      string   `json:"error,omitempty"`
	CheckedAt  string   `json:"checked_at,omitempty"`
}

type mcpServerItem struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Client       string            `json:"client"`
	Transport    string            `json:"transport"`
	Command      string            `json:"command,omitempty"`
	Args         []string          `json:"args,omitempty"`
	URL          string            `json:"url,omitempty"`
	EnvKeys      []mcpEnvKeyStatus `json:"env_keys,omitempty"`
	Source       string            `json:"source"`
	ConfigPath   string            `json:"config_path"`
	Enabled      bool              `json:"enabled"`
	Toggleable   bool              `json:"toggleable"`
	ReadOnly     bool              `json:"read_only,omitempty"`
	CommandFound bool              `json:"command_found"`
	Warning      string            `json:"warning,omitempty"`
	LastProbe    *mcpProbeResult   `json:"last_probe,omitempty"`
}

type mcpSnapshot struct {
	Scope    extensionScope  `json:"scope"`
	Servers  []mcpServerItem `json:"servers,omitempty"`
	Warnings []string        `json:"warnings,omitempty"`
}

type pluginCatalogState string

const (
	pluginCatalogLoaded  pluginCatalogState = "loaded"
	pluginCatalogPartial pluginCatalogState = "partial"
	pluginCatalogEmpty   pluginCatalogState = "empty"
	pluginCatalogError   pluginCatalogState = "error"
)

type pluginBundleContents struct {
	Skills     []string `json:"skills,omitempty"`
	Hooks      []string `json:"hooks,omitempty"`
	MCPServers []string `json:"mcp_servers,omitempty"`
	Rules      []string `json:"rules,omitempty"`
}

type pluginEntry struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Description string                `json:"description,omitempty"`
	Version     string                `json:"version,omitempty"`
	Client      string                `json:"client"`
	Marketplace string                `json:"marketplace,omitempty"`
	SourceType  string                `json:"source_type,omitempty"`
	Source      string                `json:"source,omitempty"`
	InstallPath string                `json:"install_path,omitempty"`
	Scope       string                `json:"scope,omitempty"`
	Installed   bool                  `json:"installed"`
	Enabled     bool                  `json:"enabled"`
	Toggleable  bool                  `json:"toggleable"`
	Bundle      *pluginBundleContents `json:"bundle,omitempty"`
	Warning     string                `json:"warning,omitempty"`
}

type pluginMarketplaceItem struct {
	Name        string `json:"name"`
	SourceType  string `json:"source_type,omitempty"`
	Source      string `json:"source,omitempty"`
	BuiltIn     bool   `json:"built_in,omitempty"`
	PluginCount int    `json:"plugin_count,omitempty"`
}

type pluginCatalogResult struct {
	State        pluginCatalogState      `json:"state"`
	Notice       string                  `json:"notice,omitempty"`
	Error        string                  `json:"error,omitempty"`
	Marketplaces []pluginMarketplaceItem `json:"marketplaces,omitempty"`
	Available    []pluginEntry           `json:"available,omitempty"`
}

type pluginsSnapshot struct {
	Scope        extensionScope          `json:"scope"`
	Plugins      []pluginEntry           `json:"plugins,omitempty"`
	Marketplaces []pluginMarketplaceItem `json:"marketplaces,omitempty"`
	Warnings     []string                `json:"warnings,omitempty"`
}

type extensionStatusSummary struct {
	Scope        extensionScope   `json:"scope"`
	Bridges      []hookBridgeItem `json:"bridges,omitempty"`
	SkillCount   int              `json:"skill_count"`
	HookCount    int              `json:"hook_count"`
	MCPCount     int              `json:"mcp_count"`
	PluginCount  int              `json:"plugin_count"`
	RulesCount   int              `json:"rules_count"`
	BuiltInSkill string           `json:"built_in_skill,omitempty"`
	Warnings     []string         `json:"warnings,omitempty"`
}
