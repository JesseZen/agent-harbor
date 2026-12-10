package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// extensionsV2Service is the unified backend service interface for Extensions v2
// (Skills, Hooks, MCP, Plugins, Rules & Agents, and Config Editor) across Shared, Codex Profile,
// and Antigravity scopes.
type extensionsV2Service interface {
	// Scope & Summary
	ExtensionScopes(context.Context) ([]extensionScope, error)
	ExtensionStatusSummary(context.Context, extensionScope) (extensionStatusSummary, error)

	// Skills
	InspectSkillsV2(context.Context, extensionScope) (skillSnapshot, error)
	InspectCodexRPCSkillsV2(context.Context, extensionScope) ([]skillEntry, error)
	SearchSkillsCatalog(context.Context, extensionScope, string) ([]skillCatalogItem, error)
	ToggleSkillV2(context.Context, extensionScope, skillEntry, bool) error
	SyncBundledSkill(context.Context, extensionScope, string) (bundledSkillSyncResult, error)
	ShareSkillV2(context.Context, extensionScope, skillEntry) error
	InstallSkillV2(context.Context, extensionScope, string, skillInstallTarget) (skillInstallResult, error)
	UpdateSkillV2(context.Context, extensionScope, skillEntry) (skillInstallResult, error)
	RemoveSkillV2(context.Context, extensionScope, skillEntry) error

	// Hooks
	InspectHooksV2(context.Context, extensionScope) (hooksSnapshot, error)
	HookTemplatesV2(context.Context, extensionScope) ([]hookTemplate, error)
	RepairHookBridgeV2(context.Context, extensionScope, string) error
	UpdateHerdrNotificationsV2(context.Context, string, int, bool) error
	ToggleClientHookV2(context.Context, extensionScope, clientHookItem, bool) error
	DryRunClientHookV2(context.Context, extensionScope, clientHookItem) (clientHookDryRunResult, error)
	InstallHookTemplateV2(context.Context, extensionScope, hookTemplate, bool) error
	RemoveClientHookV2(context.Context, extensionScope, clientHookItem) error
	UpsertWorkspaceHookV2(context.Context, workspaceEventHook) error
	ToggleWorkspaceHookV2(context.Context, string, bool) error
	RemoveWorkspaceHookV2(context.Context, string) error
	TestWorkspaceHookV2(context.Context, workspaceEventHook) (workspaceHookRunResult, error)

	// MCP
	InspectMCPV2(context.Context, extensionScope) (mcpSnapshot, error)
	ToggleMCPV2(context.Context, extensionScope, mcpServerItem, bool) error
	AddMCPV2(context.Context, extensionScope, mcpAddRequest) error
	RemoveMCPV2(context.Context, extensionScope, mcpServerItem) error
	ProbeMCPV2(context.Context, extensionScope, mcpServerItem) (mcpProbeResult, error)
	PlanMCPCopyV2(context.Context, mcpServerItem, extensionScope) (mcpCopyPlan, error)
	ExecuteMCPCopyV2(context.Context, mcpCopyPlan, extensionScope) error

	// Plugins
	InspectPluginsV2(context.Context, extensionScope) (pluginsSnapshot, error)
	InspectPluginsCatalogV2(context.Context, extensionScope) (pluginCatalogResult, error)
	ListMarketplacesV2(context.Context, extensionScope) ([]pluginMarketplaceItem, string, error)
	TogglePluginV2(context.Context, extensionScope, pluginEntry, bool) (extensionCommandOutcome, error)
	RunPluginActionV2(context.Context, extensionScope, string, string) (extensionCommandOutcome, error)
	PlanPluginSyncV2(context.Context, profileBinding, profileBinding) (pluginSyncPlan, error)
	ExecutePluginSyncV2(context.Context, pluginSyncPlan) (pluginSyncResult, error)

	// Rules & Agents
	InspectRulesV2(context.Context, extensionScope) (rulesSnapshot, error)
	CreateRulesV2(context.Context, extensionScope, rulesCreateTarget, string) (string, error)

	// Editor helper
	ResolveExtensionConfigPathV2(context.Context, extensionScope, extensionCategory, string) (string, error)
	ExtensionEditorCommand(context.Context, string) (*exec.Cmd, error)
}

var _ extensionsV2Service = harborService{}

func normalizeExtensionScope(scope extensionScope) extensionScope {
	if scope.EnvKind == "" {
		scope.EnvKind = extEnvShared
	}
	scope.ProjectDir = scope.normalizedProjectDir()
	return scope
}

func resolveExtensionBaseEnv(env []string) (userHome, codexHome, agyConfigDir string) {
	userHome = strings.TrimSpace(environmentValue(env, "HOME"))
	if userHome == "" {
		userHome, _ = os.UserHomeDir()
	}
	codexHome = strings.TrimSpace(environmentValue(env, "CODEX_HOME"))
	if codexHome == "" && userHome != "" {
		codexHome = filepath.Join(filepath.Clean(userHome), ".codex")
	}
	agyConfigDir = strings.TrimSpace(environmentValue(env, "ANTIGRAVITY_CLI_CONFIG_DIR"))
	if agyConfigDir == "" && userHome != "" {
		agyConfigDir = agyConfigDirectory(userHome)
	}
	return userHome, codexHome, agyConfigDir
}

func resolveExtensionHerdrBinary(env []string) string {
	for _, value := range []string{environmentValue(env, "AGENT_HARBOR_HERDR_BIN"), os.Getenv("AGENT_HARBOR_HERDR_BIN")} {
		if candidate := strings.TrimSpace(value); candidate != "" && isExecutableFile(candidate) {
			return candidate
		}
	}
	if candidate := environmentValue(env, "HERDR_BIN_PATH"); candidate != "" {
		return candidate
	}
	if candidate := os.Getenv("HERDR_BIN_PATH"); candidate != "" {
		return candidate
	}
	if executable, err := resolvedExecutable(); err == nil {
		bundled := filepath.Join(filepath.Dir(executable), "herdr")
		if isExecutableFile(bundled) {
			return bundled
		}
	}
	if bin, ok := hookLookPathInEnv("herdr", env); ok {
		return bin
	}
	return ""
}

func resolveExtensionAGYBinary() string {
	if bin, err := nativeAGYPath(); err == nil {
		return bin
	}
	return ""
}

func validateIsolatedProfileAfterWrite(env profileClientEnvironment) error {
	if env.Kind != profileIsolated {
		return nil
	}
	return validateProfilePolicy(profileClientHome{
		Home:    env.Home,
		SQLite:  env.SQLite,
		Runtime: env.Runtime,
	})
}

func (h harborService) resolveNonCodexScopeEnv(scope extensionScope) (runEnv []string, userHome, codexHome, agyConfigDir string, err error) {
	if scope.EnvKind == extEnvAGY && scope.Binding != nil {
		resolved, rerr := h.ResolveProfileClient(profileClientRequest{Binding: *scope.Binding})
		if rerr != nil {
			return nil, "", "", "", rerr
		}
		userHome, _, agyConfigDir = resolveExtensionBaseEnv(resolved.Environment)
		return resolved.Environment, userHome, "", agyConfigDir, nil
	}
	userEnv, err := userEnvironment()
	if err != nil {
		return nil, "", "", "", err
	}
	userHome, codexHome, agyConfigDir = resolveExtensionBaseEnv(userEnv)
	if scope.EnvKind == extEnvAGY {
		codexHome = ""
	}
	return userEnv, userHome, codexHome, agyConfigDir, nil
}

func requireCodexScopeBinding(scope extensionScope) (profileBinding, error) {
	if scope.Binding == nil || scope.Binding.Client != "codex" {
		return profileBinding{}, errors.New("Codex scope requires a valid Codex Profile binding")
	}
	return *scope.Binding, nil
}

// ExtensionScopes returns all available extension environments: Shared (~/.agents),
// every registered Codex Profile, and Antigravity (when an AGY profile exists,
// `agy` is installed, or ~/.gemini/config exists).
func (h harborService) ExtensionScopes(_ context.Context) ([]extensionScope, error) {
	scopes := []extensionScope{
		{EnvKind: extEnvShared},
	}

	profiles, err := h.Profiles()
	if err != nil {
		return nil, err
	}

	var agyBinding *profileBinding
	for _, p := range profiles {
		if b, berr := bindingOf(p, "codex"); berr == nil {
			cp := b
			scopes = append(scopes, extensionScope{
				EnvKind: extEnvCodex,
				Binding: &cp,
			})
		}
		if b, berr := bindingOf(p, claudeClient); berr == nil {
			cp := b
			scopes = append(scopes, extensionScope{EnvKind: extEnvClaude, Binding: &cp})
		}
		if agyBinding == nil {
			if b, berr := bindingOf(p, agyClient); berr == nil {
				cp := b
				agyBinding = &cp
			}
		}
	}

	if agyBinding != nil {
		scopes = append(scopes, extensionScope{
			EnvKind: extEnvAGY,
			Binding: agyBinding,
		})
	} else {
		agyAvailable := resolveExtensionAGYBinary() != ""
		if !agyAvailable {
			if userEnv, uerr := userEnvironment(); uerr == nil {
				_, _, agyDir := resolveExtensionBaseEnv(userEnv)
				if agyDir != "" {
					if info, serr := os.Stat(agyDir); serr == nil && info.IsDir() {
						agyAvailable = true
					}
				}
			}
		}
		if agyAvailable {
			scopes = append(scopes, extensionScope{EnvKind: extEnvAGY})
		}
	}

	return scopes, nil
}

// ExtensionStatusSummary aggregates system bridge health and item counts across
// skills, hooks, MCP servers, plugins, rules and custom agents for the selected scope.
func (h harborService) ExtensionStatusSummary(ctx context.Context, scope extensionScope) (extensionStatusSummary, error) {
	scope = normalizeExtensionScope(scope)
	if scope.EnvKind == extEnvClaude {
		snap, err := h.InspectPluginsV2(ctx, scope)
		return extensionStatusSummary{Scope: scope, PluginCount: len(snap.Plugins), Warnings: []string{"Claude supports the Plugins category only."}}, err
	}
	if scope.EnvKind == extEnvCodex {
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return extensionStatusSummary{Scope: scope}, err
		}
		if _, err := h.ResolveProfileClient(profileClientRequest{Binding: binding}); err != nil {
			return extensionStatusSummary{Scope: scope}, err
		}
	}

	summary := extensionStatusSummary{Scope: scope}
	seenWarn := map[string]struct{}{}
	addWarnings := func(ws ...string) {
		for _, w := range ws {
			w = strings.TrimSpace(w)
			if w == "" {
				continue
			}
			if _, ok := seenWarn[w]; ok {
				continue
			}
			seenWarn[w] = struct{}{}
			summary.Warnings = append(summary.Warnings, w)
		}
	}

	skillsSnap, skillsErr := h.InspectSkillsV2(ctx, scope)
	if skillsErr != nil {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		addWarnings("skills: " + skillsErr.Error())
	} else {
		summary.SkillCount = len(skillsSnap.Skills)
		for _, s := range skillsSnap.Skills {
			if s.IsBuiltIn {
				summary.BuiltInSkill = s.BuiltInStatus
				break
			}
		}
		addWarnings(skillsSnap.Warnings...)
	}

	hooksSnap, hooksErr := h.InspectHooksV2(ctx, scope)
	if hooksErr != nil {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		addWarnings("hooks: " + hooksErr.Error())
	} else {
		summary.Bridges = hooksSnap.Bridges
		summary.HookCount = len(hooksSnap.ClientHooks) + len(hooksSnap.WorkspaceHooks)
		addWarnings(hooksSnap.Warnings...)
	}

	mcpSnap, mcpErr := h.InspectMCPV2(ctx, scope)
	if mcpErr != nil {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		addWarnings("mcp: " + mcpErr.Error())
	} else {
		summary.MCPCount = len(mcpSnap.Servers)
		addWarnings(mcpSnap.Warnings...)
	}

	pluginsSnap, pluginsErr := h.InspectPluginsV2(ctx, scope)
	if pluginsErr != nil {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		addWarnings("plugins: " + pluginsErr.Error())
	} else {
		summary.PluginCount = len(pluginsSnap.Plugins)
		addWarnings(pluginsSnap.Warnings...)
	}

	rules, err := h.inspectRules(ctx, scope, false)
	if err != nil {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		addWarnings("rules: " + err.Error())
	} else {
		for _, entry := range rules.Entries {
			if entry.Exists {
				summary.RulesCount++
			}
		}
		addWarnings(rules.Warnings...)
	}

	return summary, nil
}

// --- Skills ---

func (h harborService) InspectSkillsV2(ctx context.Context, scope extensionScope) (skillSnapshot, error) {
	scope = normalizeExtensionScope(scope)
	if scope.EnvKind == extEnvCodex {
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return skillSnapshot{Scope: scope}, err
		}
		var snap skillSnapshot
		err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileInspect, func(pScope profileClientScope) error {
			env := pScope.Environment
			userHome, _, agyConfigDir := resolveExtensionBaseEnv(env.Environment)
			mode, _ := resolveSkillsCLI(env.Environment)
			skills, warnings := scanSkillsForScope(scope, userHome, env.Home, agyConfigDir)
			snap = skillSnapshot{
				Scope:     scope,
				SkillsCLI: mode,
				Skills:    skills,
				Warnings:  warnings,
			}
			return nil
		})
		return snap, err
	}

	runEnv, userHome, codexHome, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
	if err != nil {
		return skillSnapshot{Scope: scope}, err
	}
	mode, _ := resolveSkillsCLI(runEnv)
	skills, warnings := scanSkillsForScope(scope, userHome, codexHome, agyConfigDir)
	return skillSnapshot{
		Scope:     scope,
		SkillsCLI: mode,
		Skills:    skills,
		Warnings:  warnings,
	}, nil
}

func (h harborService) InspectCodexRPCSkillsV2(ctx context.Context, scope extensionScope) ([]skillEntry, error) {
	scope = normalizeExtensionScope(scope)
	if scope.EnvKind != extEnvCodex {
		return nil, nil
	}
	binding, err := requireCodexScopeBinding(scope)
	if err != nil {
		return nil, err
	}
	var out []skillEntry
	err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileInspect, func(pScope profileClientScope) error {
		rpcItems, fetchErr := fetchCodexRPCSkillsForCWD(ctx, pScope.Environment, scope.ProjectDir)
		if fetchErr != nil {
			return fetchErr
		}
		out = make([]skillEntry, 0, len(rpcItems))
		for _, item := range rpcItems {
			dir := ""
			canonicalDir := ""
			if item.Path != "" {
				dir = filepath.Dir(item.Path)
				canonicalDir = canonicalSkillPath(dir)
			}
			vis := skillVisibility{
				CodexVisible: true,
				CodexEnabled: item.Enabled,
			}
			vis.Summary = formatSkillVisibilitySummary(vis, true)
			out = append(out, skillEntry{
				ID:           item.ID,
				Name:         item.Name,
				Description:  item.Description,
				Source:       item.Source,
				Scope:        item.Scope,
				Path:         item.Path,
				Dir:          dir,
				CanonicalDir: canonicalDir,
				Enabled:      item.Enabled,
				Toggleable:   item.Toggleable,
				Clients:      append([]string(nil), item.Clients...),
				Visibility:   vis,
				Removable:    false,
			})
		}
		return nil
	})
	return out, err
}

func (h harborService) SearchSkillsCatalog(ctx context.Context, scope extensionScope, query string) ([]skillCatalogItem, error) {
	scope = normalizeExtensionScope(scope)
	query = strings.TrimSpace(query)
	if len([]rune(query)) < 2 {
		return nil, errors.New("enter at least two characters to search Skills")
	}

	var runEnv []string
	var err error
	if scope.EnvKind == extEnvCodex {
		binding, berr := requireCodexScopeBinding(scope)
		if berr != nil {
			return nil, berr
		}
		resolved, rerr := h.ResolveProfileClient(profileClientRequest{Binding: binding})
		if rerr != nil {
			return nil, rerr
		}
		runEnv = resolved.Environment
	} else {
		runEnv, _, _, _, err = h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return nil, err
		}
	}

	base := environmentValue(runEnv, "AGENT_HARBOR_SKILLS_API_URL")
	if base == "" {
		base = environmentValue(runEnv, "SKILLS_API_URL")
	}
	if base == "" {
		base = "https://skills.sh"
	}
	endpoint, err := url.Parse(strings.TrimRight(base, "/") + "/api/search")
	if err != nil {
		return nil, errors.New("Skills search endpoint is invalid")
	}
	params := endpoint.Query()
	params.Set("q", query)
	params.Set("limit", "50")
	endpoint.RawQuery = params.Encode()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 8 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("Skills search is unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("Skills search returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, errors.New("Skills search response unavailable")
	}
	items, err := parseSkillsCatalogResponse(body)
	if err != nil {
		return nil, err
	}

	// Best-effort local installed marker.
	if snap, snapErr := h.InspectSkillsV2(ctx, scope); snapErr == nil {
		installedNames := make(map[string]bool, len(snap.Skills))
		for _, s := range snap.Skills {
			if s.IsBuiltIn && s.BuiltInStatus == bundledSkillNotInstalled {
				continue
			}
			installedNames[strings.ToLower(strings.TrimSpace(s.Name))] = true
			if s.Dir != "" {
				installedNames[strings.ToLower(filepath.Base(s.Dir))] = true
			}
		}
		for i := range items {
			if installedNames[strings.ToLower(items[i].Name)] ||
				(items[i].Skill != "" && installedNames[strings.ToLower(items[i].Skill)]) {
				items[i].Installed = true
			}
		}
	}
	return items, nil
}

func (h harborService) ToggleSkillV2(ctx context.Context, scope extensionScope, item skillEntry, enabled bool) error {
	scope = normalizeExtensionScope(scope)
	switch scope.EnvKind {
	case extEnvCodex:
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return err
		}
		if strings.TrimSpace(item.Path) == "" {
			return errors.New("skill path is unavailable; cannot update Profile config")
		}
		return h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
			env := pScope.Environment
			toggledByRPC := false
			if codex, err := profileAccountCodex(env); err == nil {
				rpcErr := withCodexConfigPipe(ctx, codex, env, env.Home, nil, func(rpc *codexConfigPipe) error {
					var resp json.RawMessage
					return rpc.call("skills/config/write", map[string]any{
						"path":    item.Path,
						"enabled": enabled,
					}, &resp)
				})
				if rpcErr == nil {
					toggledByRPC = true
				}
			}
			if !toggledByRPC {
				if err := writeCodexSkillConfigFallback(env.Home, item.Path, enabled); err != nil {
					return err
				}
			}
			return validateIsolatedProfileAfterWrite(env)
		})

	case extEnvAGY:
		_, userHome, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return err
		}
		if agyConfigDir == "" || userHome == "" {
			return errors.New("Antigravity configuration directory is unavailable")
		}
		baseName := ""
		if strings.TrimSpace(item.CanonicalDir) != "" {
			baseName = filepath.Base(item.CanonicalDir)
		} else if strings.TrimSpace(item.Dir) != "" {
			baseName = filepath.Base(item.Dir)
		}
		if !isSafeSkillDirName(baseName) {
			return errors.New("skill directory name is unavailable")
		}
		agySkillsRoot := filepath.Join(agyConfigDir, "skills")
		agyLinkPath := filepath.Join(agySkillsRoot, baseName)
		sharedRoot := filepath.Join(filepath.Clean(userHome), ".agents", "skills")
		canonicalSharedRoot := canonicalSkillPath(sharedRoot)

		if !enabled {
			linfo, lerr := os.Lstat(agyLinkPath)
			if lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
				resolved, rerr := filepath.EvalSymlinks(agyLinkPath)
				if rerr == nil && canonicalSharedRoot != "" && isWithinDir(resolved, canonicalSharedRoot) {
					return os.Remove(agyLinkPath)
				}
			}
			return errors.New("Antigravity auto-discovers skills in ~/.agents/skills and has no per-skill toggle; press x to remove from the shared pool")
		}

		// Re-enable by recreating a symlink from ~/.gemini/config/skills/<name> -> ~/.agents/skills/<name> when applicable.
		targetDir := strings.TrimSpace(item.CanonicalDir)
		if targetDir == "" {
			targetDir = filepath.Join(sharedRoot, baseName)
		}
		canonicalTarget := canonicalSkillPath(targetDir)
		if canonicalSharedRoot == "" || !isWithinDir(canonicalTarget, canonicalSharedRoot) {
			return errors.New("Antigravity auto-discovers skills in ~/.gemini/config/skills; only shared symlinks can be toggled")
		}
		if info, serr := os.Stat(filepath.Join(canonicalTarget, "SKILL.md")); serr != nil || info.IsDir() {
			return errors.New("shared skill source is missing SKILL.md")
		}
		if err := os.MkdirAll(agySkillsRoot, 0755); err != nil {
			return err
		}
		if existing, lerr := os.Lstat(agyLinkPath); lerr == nil {
			if existing.Mode()&os.ModeSymlink != 0 {
				if resolved, rerr := filepath.EvalSymlinks(agyLinkPath); rerr == nil && resolved == canonicalTarget {
					return nil
				}
			}
			return fmt.Errorf("Antigravity skill path %s already exists", agyLinkPath)
		} else if !os.IsNotExist(lerr) {
			return lerr
		}
		return os.Symlink(canonicalTarget, agyLinkPath)

	default:
		return errors.New("switch to a Codex Profile to toggle per-profile skill availability")
	}
}

func (h harborService) SyncBundledSkill(ctx context.Context, scope extensionScope, target string) (bundledSkillSyncResult, error) {
	scope = normalizeExtensionScope(scope)
	mode := strings.ToLower(strings.TrimSpace(target))
	if mode == "" {
		mode = "global"
	}

	var userHome string
	if scope.EnvKind == extEnvCodex && scope.Binding != nil {
		resolved, err := h.ResolveProfileClient(profileClientRequest{Binding: *scope.Binding})
		if err != nil {
			return bundledSkillSyncResult{}, err
		}
		userHome, _, _ = resolveExtensionBaseEnv(resolved.Environment)
	} else {
		_, uh, _, _, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return bundledSkillSyncResult{}, err
		}
		userHome = uh
	}

	switch mode {
	case "global":
		if strings.TrimSpace(userHome) == "" {
			return bundledSkillSyncResult{}, errors.New("user home directory is unavailable")
		}
		return syncBundledAgentHarborSkill(filepath.Join(filepath.Clean(userHome), ".agents", "skills", bundledSkillName))
	case "project":
		projectDir := scope.normalizedProjectDir()
		if projectDir == "" {
			return bundledSkillSyncResult{}, errors.New("select a project directory to sync the bundled skill into the project")
		}
		return syncBundledAgentHarborSkill(filepath.Join(projectDir, ".agents", "skills", bundledSkillName))
	default:
		return bundledSkillSyncResult{}, fmt.Errorf("unsupported bundled skill sync target %q (expected global or project)", target)
	}
}

func (h harborService) ShareSkillV2(_ context.Context, scope extensionScope, item skillEntry) error {
	scope = normalizeExtensionScope(scope)
	var userHome string
	if scope.EnvKind == extEnvCodex && scope.Binding != nil {
		resolved, err := h.ResolveProfileClient(profileClientRequest{Binding: *scope.Binding})
		if err != nil {
			return err
		}
		userHome, _, _ = resolveExtensionBaseEnv(resolved.Environment)
	} else {
		_, uh, _, _, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return err
		}
		userHome = uh
	}
	skillDir := strings.TrimSpace(item.CanonicalDir)
	if skillDir == "" {
		skillDir = strings.TrimSpace(item.Dir)
	}
	return shareSkillToGlobalPool(skillDir, userHome)
}

func (h harborService) InstallSkillV2(ctx context.Context, scope extensionScope, spec string, target skillInstallTarget) (skillInstallResult, error) {
	scope = normalizeExtensionScope(scope)
	if target == "" {
		target = skillInstallSharedGlobal
	}

	switch target {
	case skillInstallSharedGlobal:
		var userHome string
		if scope.EnvKind == extEnvCodex && scope.Binding != nil {
			resolved, err := h.ResolveProfileClient(profileClientRequest{Binding: *scope.Binding})
			if err != nil {
				return skillInstallResult{}, err
			}
			userHome, _, _ = resolveExtensionBaseEnv(resolved.Environment)
		} else {
			_, uh, _, _, err := h.resolveNonCodexScopeEnv(scope)
			if err != nil {
				return skillInstallResult{}, err
			}
			userHome = uh
		}
		if strings.TrimSpace(userHome) == "" {
			return skillInstallResult{}, errors.New("user home directory is unavailable")
		}
		targetRoot := filepath.Join(filepath.Clean(userHome), ".agents", "skills")
		return installSkillPureGo(ctx, spec, targetRoot)

	case skillInstallEnvOnly:
		switch scope.EnvKind {
		case extEnvCodex:
			binding, err := requireCodexScopeBinding(scope)
			if err != nil {
				return skillInstallResult{}, err
			}
			var res skillInstallResult
			err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
				if strings.TrimSpace(pScope.Environment.Home) == "" {
					return errors.New("Codex Profile home directory is unavailable")
				}
				targetRoot := filepath.Join(filepath.Clean(pScope.Environment.Home), "skills")
				installed, ierr := installSkillPureGo(ctx, spec, targetRoot)
				if ierr != nil {
					return ierr
				}
				if verr := validateIsolatedProfileAfterWrite(pScope.Environment); verr != nil {
					return verr
				}
				res = installed
				return nil
			})
			return res, err

		case extEnvAGY:
			_, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
			if err != nil {
				return skillInstallResult{}, err
			}
			if strings.TrimSpace(agyConfigDir) == "" {
				return skillInstallResult{}, errors.New("Antigravity configuration directory is unavailable")
			}
			targetRoot := filepath.Join(filepath.Clean(agyConfigDir), "skills")
			return installSkillPureGo(ctx, spec, targetRoot)

		default:
			return skillInstallResult{}, errors.New("select a Codex Profile or Antigravity environment to install for a single client")
		}

	case skillInstallProject:
		projectDir := scope.normalizedProjectDir()
		if projectDir == "" {
			return skillInstallResult{}, errors.New("select a project directory to install into the project")
		}
		targetRoot := filepath.Join(projectDir, ".agents", "skills")
		return installSkillPureGo(ctx, spec, targetRoot)

	default:
		return skillInstallResult{}, fmt.Errorf("unsupported skill install target %q", target)
	}
}

func (h harborService) UpdateSkillV2(ctx context.Context, scope extensionScope, item skillEntry) (skillInstallResult, error) {
	scope = normalizeExtensionScope(scope)
	if item.IsBuiltIn {
		targetDir := strings.TrimSpace(item.Dir)
		if targetDir == "" {
			res, err := h.SyncBundledSkill(ctx, scope, "global")
			if err != nil {
				return skillInstallResult{}, err
			}
			meta, _ := readSkillSourceMetadata(res.TargetDir)
			var outMeta skillSourceMetadata
			if meta != nil {
				outMeta = *meta
			}
			return skillInstallResult{
				Name:      bundledSkillName,
				Dir:       res.TargetDir,
				SkillFile: filepath.Join(res.TargetDir, "SKILL.md"),
				Action:    res.Status,
				Metadata:  outMeta,
			}, nil
		}
		syncRes, err := syncBundledAgentHarborSkill(targetDir)
		if err != nil {
			return skillInstallResult{}, err
		}
		meta, _ := readSkillSourceMetadata(syncRes.TargetDir)
		var outMeta skillSourceMetadata
		if meta != nil {
			outMeta = *meta
		}
		return skillInstallResult{
			Name:      bundledSkillName,
			Dir:       syncRes.TargetDir,
			SkillFile: filepath.Join(syncRes.TargetDir, "SKILL.md"),
			Action:    syncRes.Status,
			Metadata:  outMeta,
		}, nil
	}

	dir := strings.TrimSpace(item.CanonicalDir)
	if dir == "" {
		dir = strings.TrimSpace(item.Dir)
	}
	return updateSkillPureGo(ctx, dir)
}

func (h harborService) RemoveSkillV2(ctx context.Context, scope extensionScope, item skillEntry) error {
	scope = normalizeExtensionScope(scope)
	dir := strings.TrimSpace(item.Dir)
	if dir == "" {
		dir = strings.TrimSpace(item.CanonicalDir)
	}
	if err := removeSkillPureGo(dir); err != nil {
		return err
	}

	// Clean up any dangling symlink left behind in the current environment's skills root.
	base := filepath.Base(filepath.Clean(dir))
	if !isSafeSkillDirName(base) {
		return nil
	}
	cleanDanglingSymlink := func(skillsRoot string) {
		if strings.TrimSpace(skillsRoot) == "" {
			return
		}
		cand := filepath.Join(skillsRoot, base)
		if linfo, err := os.Lstat(cand); err == nil && linfo.Mode()&os.ModeSymlink != 0 {
			if _, serr := os.Stat(cand); os.IsNotExist(serr) {
				_ = os.Remove(cand)
			}
		}
	}

	if scope.EnvKind == extEnvCodex && scope.Binding != nil {
		_ = h.WithProfileClient(ctx, profileClientRequest{Binding: *scope.Binding}, profileConfig, func(pScope profileClientScope) error {
			cleanDanglingSymlink(filepath.Join(pScope.Environment.Home, "skills"))
			return validateIsolatedProfileAfterWrite(pScope.Environment)
		})
	} else if _, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope); err == nil && agyConfigDir != "" {
		cleanDanglingSymlink(filepath.Join(agyConfigDir, "skills"))
	}
	return nil
}

// --- Hooks ---

func workspaceHooksToEntries(hooks []workspaceEventHook, configPath string) []workspaceHookEntry {
	if len(hooks) == 0 {
		return nil
	}
	out := make([]workspaceHookEntry, 0, len(hooks))
	for _, hk := range hooks {
		out = append(out, workspaceHookEntry{
			ID:                 hk.ID,
			Name:               hk.Name,
			Enabled:            hk.Enabled,
			Events:             append([]string(nil), hk.Events...),
			MinDurationSeconds: hk.MinDurationSeconds,
			OnlyUnfocused:      hk.OnlyUnfocused,
			Clients:            append([]string(nil), hk.Clients...),
			Command:            hk.Command,
			ConfigPath:         configPath,
			TimeoutSeconds:     hk.TimeoutSeconds,
		})
	}
	return out
}

func defaultWorkspaceHookDraftValues() (events string, minDurSec int, onlyUnfocused bool) {
	return "idle,blocked,exited", workspaceHookDefaultMinDurSec, true
}

func buildWorkspaceHookFromInput(name, command, rawEvents string, minDurSec int, onlyUnfocused bool) (workspaceEventHook, error) {
	name = strings.TrimSpace(name)
	cmdStr := strings.TrimSpace(command)
	if name == "" || cmdStr == "" {
		return workspaceEventHook{}, errors.New("Name and command are required.")
	}
	var events []string
	for _, part := range strings.Split(rawEvents, ",") {
		if ev := strings.ToLower(strings.TrimSpace(part)); ev != "" {
			events = append(events, ev)
		}
	}
	if len(events) == 0 {
		events = []string{workspaceHookEventIdle, workspaceHookEventBlocked}
	}
	hookID := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	return workspaceEventHook{
		ID:                 hookID,
		Name:               name,
		Enabled:            true,
		Events:             events,
		MinDurationSeconds: minDurSec,
		OnlyUnfocused:      onlyUnfocused,
		Command:            cmdStr,
		TimeoutSeconds:     workspaceHookDefaultTimeoutSec,
	}, nil
}

func buildWorkspaceHookFromSelectedEvents(name, command string, events []string, minDurSec int, onlyUnfocused bool) (workspaceEventHook, error) {
	name = strings.TrimSpace(name)
	cmdStr := strings.TrimSpace(command)
	if name == "" || cmdStr == "" {
		return workspaceEventHook{}, errors.New("Name and command are required.")
	}
	seen := make(map[string]bool, len(events))
	normalized := make([]string, 0, len(events))
	for _, raw := range events {
		ev := strings.ToLower(strings.TrimSpace(raw))
		if ev == "" || seen[ev] {
			continue
		}
		seen[ev] = true
		normalized = append(normalized, ev)
	}
	if len(normalized) == 0 {
		return workspaceEventHook{}, errors.New("Select at least one workspace event (Space to toggle).")
	}
	hookID := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	return workspaceEventHook{
		ID:                 hookID,
		Name:               name,
		Enabled:            true,
		Events:             normalized,
		MinDurationSeconds: minDurSec,
		OnlyUnfocused:      onlyUnfocused,
		Command:            cmdStr,
		TimeoutSeconds:     workspaceHookDefaultTimeoutSec,
	}, nil
}

func (h harborService) InspectHooksV2(ctx context.Context, scope extensionScope) (hooksSnapshot, error) {
	scope = normalizeExtensionScope(scope)
	root, rootErr := bridgeHome()

	var bridges []hookBridgeItem
	var clientHooks []clientHookItem
	var warnings []string

	if scope.EnvKind == extEnvCodex {
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return hooksSnapshot{Scope: scope}, err
		}
		err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileInspect, func(pScope profileClientScope) error {
			env := pScope.Environment
			userHome, _, agyConfigDir := resolveExtensionBaseEnv(env.Environment)
			herdrBin := resolveExtensionHerdrBinary(env.Environment)
			codexBin, _ := profileAccountCodex(env)
			bridges = inspectHookSystemBridges(ctx, scope, root, herdrBin, codexBin, env.Home, agyConfigDir, env.Environment, env.Kind)
			var cWarns []string
			clientHooks, cWarns = scanClientHooksForScope(scope, userHome, env.Home, agyConfigDir, env.Environment)
			warnings = append(warnings, cWarns...)
			return nil
		})
		if err != nil {
			return hooksSnapshot{Scope: scope}, err
		}
	} else {
		runEnv, userHome, codexHome, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return hooksSnapshot{Scope: scope}, err
		}
		herdrBin := resolveExtensionHerdrBinary(runEnv)
		codexBin := ""
		if scope.EnvKind != extEnvAGY {
			codexBin, _ = resolveCodexBinary(runEnv)
		}
		bridges = inspectHookSystemBridges(ctx, scope, root, herdrBin, codexBin, codexHome, agyConfigDir, runEnv, profileExisting)
		var cWarns []string
		clientHooks, cWarns = scanClientHooksForScope(scope, userHome, codexHome, agyConfigDir, runEnv)
		warnings = append(warnings, cWarns...)
	}

	var workspaceEntries []workspaceHookEntry
	if rootErr != nil {
		warnings = append(warnings, "workspace hooks unavailable: "+rootErr.Error())
	} else {
		wsCfg, wsErr := readWorkspaceHooks(root)
		if wsErr != nil {
			warnings = append(warnings, wsErr.Error())
		} else {
			workspaceEntries = workspaceHooksToEntries(wsCfg.Hooks, filepath.Join(root, workspaceHooksFileName))
		}
	}

	return hooksSnapshot{
		Scope:          scope,
		Bridges:        bridges,
		ClientHooks:    clientHooks,
		WorkspaceHooks: workspaceEntries,
		Warnings:       warnings,
	}, nil
}

func (h harborService) HookTemplatesV2(_ context.Context, scope extensionScope) ([]hookTemplate, error) {
	scope = normalizeExtensionScope(scope)
	client := agyClient
	if scope.EnvKind == extEnvCodex {
		client = "codex"
	}
	return append([]hookTemplate(nil), hookTemplatesForClient(client)...), nil
}

func (h harborService) RepairHookBridgeV2(ctx context.Context, scope extensionScope, bridgeID string) error {
	scope = normalizeExtensionScope(scope)
	switch bridgeID {
	case hookBridgeIDHerdrIdentityCodex, hookBridgeIDHarborStatusCodex:
		if scope.EnvKind != extEnvCodex {
			return errors.New("select a Codex Profile to repair Codex system bridges")
		}
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return err
		}
		return h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
			env := pScope.Environment
			herdrBin := resolveExtensionHerdrBinary(env.Environment)
			if err := repairHookBridge(ctx, bridgeID, scope, herdrBin, &env, "", env.Environment); err != nil {
				return err
			}
			return validateIsolatedProfileAfterWrite(env)
		})

	case hookBridgeIDHerdrIdentityAGY:
		runEnv, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return err
		}
		herdrBin := resolveExtensionHerdrBinary(runEnv)
		return repairHookBridge(ctx, bridgeID, scope, herdrBin, nil, agyConfigDir, runEnv)

	default:
		return repairHookBridge(ctx, bridgeID, scope, "", nil, "", nil)
	}
}

func (h harborService) UpdateHerdrNotificationsV2(_ context.Context, delivery string, delaySeconds int, soundEnabled bool) error {
	return updateHerdrNotificationPreferences("", delivery, delaySeconds, soundEnabled)
}

func (h harborService) ToggleClientHookV2(_ context.Context, _ extensionScope, item clientHookItem, enabled bool) error {
	if item.ReadOnly {
		return errors.New("plugin-provided hooks are read-only; toggle the parent plugin in Plugins instead")
	}
	if !strings.EqualFold(item.Client, agyClient) {
		return errors.New("only Antigravity hooks.json entries support per-hook toggle; edit hooks.json directly for Codex")
	}
	return toggleAGYHookEnabled(item.ConfigPath, item.Name, enabled)
}

func (h harborService) DryRunClientHookV2(ctx context.Context, scope extensionScope, item clientHookItem) (clientHookDryRunResult, error) {
	scope = normalizeExtensionScope(scope)
	if scope.EnvKind == extEnvCodex && scope.Binding != nil {
		var res clientHookDryRunResult
		err := h.WithProfileClient(ctx, profileClientRequest{Binding: *scope.Binding}, profileInspect, func(pScope profileClientScope) error {
			userHome, _, _ := resolveExtensionBaseEnv(pScope.Environment.Environment)
			res = dryRunClientHook(ctx, item, userHome, pScope.Environment.Environment)
			return nil
		})
		return res, err
	}
	runEnv, userHome, _, _, err := h.resolveNonCodexScopeEnv(scope)
	if err != nil {
		return clientHookDryRunResult{}, err
	}
	return dryRunClientHook(ctx, item, userHome, runEnv), nil
}

func (h harborService) InstallHookTemplateV2(ctx context.Context, scope extensionScope, tmpl hookTemplate, toProject bool) error {
	scope = normalizeExtensionScope(scope)
	targetClient := strings.ToLower(strings.TrimSpace(tmpl.Client))
	if targetClient == "" {
		switch scope.EnvKind {
		case extEnvCodex:
			targetClient = "codex"
		case extEnvAGY:
			targetClient = agyClient
		default:
			return errors.New("select a Codex Profile or Antigravity environment to install a hook template")
		}
	}
	tmpl.Client = targetClient

	if toProject {
		projectDir := scope.normalizedProjectDir()
		if projectDir == "" {
			return errors.New("select a project directory to install a project-scoped hook")
		}
		if targetClient == "codex" {
			return installHookTemplate(filepath.Join(projectDir, ".codex", "hooks.json"), tmpl)
		}
		return installHookTemplate(filepath.Join(projectDir, ".agents", "hooks.json"), tmpl)
	}

	if targetClient == "codex" {
		if scope.EnvKind != extEnvCodex {
			return errors.New("select a Codex Profile to install a global Codex hook template")
		}
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return err
		}
		return h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
			if err := installHookTemplate(filepath.Join(pScope.Environment.Home, "hooks.json"), tmpl); err != nil {
				return err
			}
			return validateIsolatedProfileAfterWrite(pScope.Environment)
		})
	}

	_, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
	if err != nil {
		return err
	}
	if agyConfigDir == "" {
		return errors.New("Antigravity configuration directory is unavailable")
	}
	return installHookTemplate(filepath.Join(agyConfigDir, "hooks.json"), tmpl)
}

func (h harborService) RemoveClientHookV2(ctx context.Context, scope extensionScope, item clientHookItem) error {
	scope = normalizeExtensionScope(scope)
	if item.ReadOnly {
		return errors.New("plugin-provided hooks are read-only; uninstall the parent plugin instead")
	}
	if scope.EnvKind == extEnvCodex && scope.Binding != nil && strings.EqualFold(item.Client, "codex") {
		return h.WithProfileClient(ctx, profileClientRequest{Binding: *scope.Binding}, profileConfig, func(pScope profileClientScope) error {
			if err := removeClientHookItem(item); err != nil {
				return err
			}
			return validateIsolatedProfileAfterWrite(pScope.Environment)
		})
	}
	return removeClientHookItem(item)
}

func (h harborService) UpsertWorkspaceHookV2(_ context.Context, hook workspaceEventHook) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	return upsertWorkspaceHook(root, hook)
}

func (h harborService) ToggleWorkspaceHookV2(_ context.Context, id string, enabled bool) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	return toggleWorkspaceHook(root, id, enabled)
}

func (h harborService) RemoveWorkspaceHookV2(_ context.Context, id string) error {
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	return removeWorkspaceHook(root, id)
}

func (h harborService) TestWorkspaceHookV2(ctx context.Context, hook workspaceEventHook) (workspaceHookRunResult, error) {
	runEnv, err := userEnvironment()
	if err != nil {
		return workspaceHookRunResult{}, err
	}
	evName := workspaceHookEventIdle
	if len(hook.Events) > 0 && strings.TrimSpace(hook.Events[0]) != "" {
		evName = strings.ToLower(strings.TrimSpace(hook.Events[0]))
	}
	client := "codex"
	if len(hook.Clients) > 0 && strings.TrimSpace(hook.Clients[0]) != "" {
		client = strings.ToLower(strings.TrimSpace(hook.Clients[0]))
	}
	project, _ := os.Getwd()
	if project == "" {
		project = "/tmp"
	}
	ev := workspaceHookEvent{
		Event:       evName,
		SessionID:   "dry-run-00000000-0000-4000-8000-000000000001",
		SessionName: "Harbor dry-run test",
		Client:      client,
		Project:     project,
		PaneID:      "pane-dry-run",
		TabID:       "tab-dry-run",
		DurationMs:  20000,
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
		DryRun:      true,
	}
	if evName == workspaceHookEventExited {
		exitCode := 0
		ev.ExitCode = &exitCode
	}
	return runWorkspaceHookSync(ctx, hook, ev, runEnv), nil
}

// --- MCP ---

func (h harborService) InspectMCPV2(ctx context.Context, scope extensionScope) (mcpSnapshot, error) {
	scope = normalizeExtensionScope(scope)
	if scope.EnvKind == extEnvCodex {
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return mcpSnapshot{Scope: scope}, err
		}
		var snap mcpSnapshot
		err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileInspect, func(pScope profileClientScope) error {
			env := pScope.Environment
			userHome, _, _ := resolveExtensionBaseEnv(env.Environment)
			var ierr error
			snap, ierr = inspectMCPForScope(ctx, scope, userHome, env.Home, "", env.Environment)
			return ierr
		})
		return snap, err
	}

	runEnv, userHome, codexHome, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
	if err != nil {
		return mcpSnapshot{Scope: scope}, err
	}
	return inspectMCPForScope(ctx, scope, userHome, codexHome, agyConfigDir, runEnv)
}

func (h harborService) ToggleMCPV2(ctx context.Context, scope extensionScope, item mcpServerItem, enabled bool) error {
	scope = normalizeExtensionScope(scope)
	if item.ReadOnly {
		return errors.New("plugin-provided MCP servers are read-only; toggle the parent plugin in Plugins instead")
	}

	if strings.EqualFold(item.Client, "codex") || scope.EnvKind == extEnvCodex {
		if item.Source == "project (.codex)" && strings.TrimSpace(item.ConfigPath) != "" {
			return toggleCodexMCPServer(filepath.Dir(item.ConfigPath), item.Name, enabled)
		}
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return errors.New("select a Codex Profile to toggle this Codex MCP server")
		}
		return h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
			if err := toggleCodexMCPServer(pScope.Environment.Home, item.Name, enabled); err != nil {
				return err
			}
			return validateIsolatedProfileAfterWrite(pScope.Environment)
		})
	}

	if strings.EqualFold(item.Client, agyClient) || scope.EnvKind == extEnvAGY {
		runEnv, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return err
		}
		if agyConfigDir == "" && strings.TrimSpace(item.ConfigPath) != "" {
			agyConfigDir = filepath.Dir(item.ConfigPath)
		}
		return toggleAGYMCPServer(ctx, resolveExtensionAGYBinary(), agyConfigDir, item.Name, enabled, runEnv)
	}

	return errors.New("select a Codex Profile or Antigravity environment to toggle MCP servers")
}

func (h harborService) AddMCPV2(ctx context.Context, scope extensionScope, req mcpAddRequest) error {
	scope = normalizeExtensionScope(scope)
	if req.Preset != mcpPresetCustom && scope.EnvKind != extEnvCodex {
		return errors.New("select a Codex Profile to add this MCP preset")
	}
	switch scope.EnvKind {
	case extEnvCodex:
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return err
		}
		return h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
			if req.Preset != mcpPresetCustom {
				req, err = resolveCodexMCPPreset(req, pScope.Environment)
				if err != nil {
					return err
				}
			}
			if err := addCodexMCPServer(pScope.Environment.Home, req); err != nil {
				return err
			}
			return validateIsolatedProfileAfterWrite(pScope.Environment)
		})
	case extEnvAGY:
		_, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return err
		}
		return addAGYMCPServer(agyConfigDir, req)
	default:
		return errors.New("select a Codex Profile or Antigravity environment to add an MCP server")
	}
}

func (h harborService) RemoveMCPV2(ctx context.Context, scope extensionScope, item mcpServerItem) error {
	scope = normalizeExtensionScope(scope)
	if item.ReadOnly {
		return errors.New("plugin-provided MCP servers are read-only; uninstall the parent plugin instead")
	}

	if strings.EqualFold(item.Client, "codex") || scope.EnvKind == extEnvCodex {
		if item.Source == "project (.codex)" && strings.TrimSpace(item.ConfigPath) != "" {
			return removeCodexMCPServer(filepath.Dir(item.ConfigPath), item.Name)
		}
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return errors.New("select a Codex Profile to remove this Codex MCP server")
		}
		return h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
			if err := removeCodexMCPServer(pScope.Environment.Home, item.Name); err != nil {
				return err
			}
			return validateIsolatedProfileAfterWrite(pScope.Environment)
		})
	}

	if strings.EqualFold(item.Client, agyClient) || scope.EnvKind == extEnvAGY {
		_, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return err
		}
		if agyConfigDir == "" && strings.TrimSpace(item.ConfigPath) != "" {
			agyConfigDir = filepath.Dir(item.ConfigPath)
		}
		return removeAGYMCPServer(agyConfigDir, item.Name)
	}

	return errors.New("select a Codex Profile or Antigravity environment to remove MCP servers")
}

func (h harborService) ProbeMCPV2(ctx context.Context, scope extensionScope, item mcpServerItem) (mcpProbeResult, error) {
	scope = normalizeExtensionScope(scope)
	target := mcpProbeTargetFromItem(item, scope.normalizedProjectDir())
	if scope.EnvKind == extEnvCodex && scope.Binding != nil {
		var res mcpProbeResult
		err := h.WithProfileClient(ctx, profileClientRequest{Binding: *scope.Binding}, profileInspect, func(pScope profileClientScope) error {
			res = probeMCPServer(ctx, target, pScope.Environment.Environment)
			return nil
		})
		return res, err
	}
	runEnv, _, _, _, err := h.resolveNonCodexScopeEnv(scope)
	if err != nil {
		return mcpProbeResult{}, err
	}
	return probeMCPServer(ctx, target, runEnv), nil
}

func (h harborService) PlanMCPCopyV2(_ context.Context, item mcpServerItem, targetScope extensionScope) (mcpCopyPlan, error) {
	targetScope = normalizeExtensionScope(targetScope)
	if isOpenAIComputerUseMCP(item) {
		return mcpCopyPlan{}, errors.New("Add the OpenAI Computer Use preset in the destination Profile to set its paths.")
	}
	switch targetScope.EnvKind {
	case extEnvCodex:
		if _, err := requireCodexScopeBinding(targetScope); err != nil {
			return mcpCopyPlan{}, err
		}
		return buildMCPCopyPlan(item, "codex"), nil
	case extEnvAGY:
		return buildMCPCopyPlan(item, agyClient), nil
	default:
		return mcpCopyPlan{}, errors.New("select a Codex Profile or Antigravity target environment to copy this MCP server")
	}
}

func (h harborService) ExecuteMCPCopyV2(ctx context.Context, plan mcpCopyPlan, targetScope extensionScope) error {
	targetScope = normalizeExtensionScope(targetScope)
	switch targetScope.EnvKind {
	case extEnvCodex:
		binding, err := requireCodexScopeBinding(targetScope)
		if err != nil {
			return err
		}
		plan.TargetClient = "codex"
		return h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
			if err := executeMCPCopy(plan, pScope.Environment.Home, ""); err != nil {
				return err
			}
			return validateIsolatedProfileAfterWrite(pScope.Environment)
		})
	case extEnvAGY:
		_, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(targetScope)
		if err != nil {
			return err
		}
		plan.TargetClient = agyClient
		return executeMCPCopy(plan, "", agyConfigDir)
	default:
		return errors.New("select a Codex Profile or Antigravity target environment to copy this MCP server")
	}
}

// --- Plugins ---

func scanSharedProjectPlugins(projectDir string) []pluginEntry {
	if strings.TrimSpace(projectDir) == "" {
		return nil
	}
	pluginsRoot := filepath.Join(filepath.Clean(projectDir), ".agents", "plugins")
	entries, err := os.ReadDir(pluginsRoot)
	if err != nil {
		return nil
	}
	var out []pluginEntry
	for _, entry := range entries {
		dirName := entry.Name()
		if strings.HasPrefix(dirName, ".") {
			continue
		}
		fullDir := filepath.Join(pluginsRoot, dirName)
		info, err := os.Stat(fullDir)
		if err != nil || !info.IsDir() {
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
		enabled := true
		if hasManifest {
			if manifest.Disabled != nil && *manifest.Disabled {
				enabled = false
			} else if manifest.Enabled != nil {
				enabled = *manifest.Enabled
			}
		}
		out = append(out, pluginEntry{
			ID:          id,
			Name:        name,
			Description: cleanUI(manifest.Description),
			Version:     cleanUI(manifest.Version),
			Client:      "shared",
			Marketplace: cleanUI(pluginFirstNonEmpty(manifest.MarketplaceName, manifest.Marketplace)),
			SourceType:  "local",
			Source:      fullDir,
			InstallPath: fullDir,
			Scope:       "project",
			Installed:   true,
			Enabled:     enabled,
			Toggleable:  false,
			Bundle:      &bundle,
		})
	}
	sortPluginEntries(out)
	return out
}

func (h harborService) InspectPluginsV2(ctx context.Context, scope extensionScope) (pluginsSnapshot, error) {
	scope = normalizeExtensionScope(scope)
	switch scope.EnvKind {
	case extEnvClaude:
		snap := pluginsSnapshot{Scope: scope}
		err := h.withClaudePlugins(ctx, scope, profileInspect, func(c claudePluginCLI) error { var e error; snap.Plugins, e = c.plugins(ctx); return e })
		return snap, err
	case extEnvCodex:
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return pluginsSnapshot{Scope: scope}, err
		}
		var snap pluginsSnapshot
		err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileInspect, func(pScope profileClientScope) error {
			codexBin, cerr := profileAccountCodex(pScope.Environment)
			if cerr != nil {
				return cerr
			}
			var ierr error
			snap, ierr = inspectCodexPluginsInstalled(ctx, codexBin, pScope.Environment)
			snap.Scope = scope
			return ierr
		})
		return snap, err

	case extEnvAGY:
		runEnv, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return pluginsSnapshot{Scope: scope}, err
		}
		snap, err := inspectAGYPlugins(ctx, resolveExtensionAGYBinary(), agyConfigDir, scope.normalizedProjectDir(), runEnv)
		snap.Scope = scope
		return snap, err

	default: // extEnvShared
		return pluginsSnapshot{
			Scope:   scope,
			Plugins: scanSharedProjectPlugins(scope.normalizedProjectDir()),
		}, nil
	}
}

func (h harborService) InspectPluginsCatalogV2(ctx context.Context, scope extensionScope) (pluginCatalogResult, error) {
	scope = normalizeExtensionScope(scope)
	switch scope.EnvKind {
	case extEnvClaude:
		var res pluginCatalogResult
		err := h.withClaudePlugins(ctx, scope, profileInspect, func(c claudePluginCLI) error { var e error; res, e = c.catalog(ctx); return e })
		if err != nil {
			return pluginCatalogResult{State: pluginCatalogError, Error: err.Error()}, err
		}
		return res, nil
	case extEnvCodex:
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return pluginCatalogResult{State: pluginCatalogError, Error: err.Error()}, err
		}
		var res pluginCatalogResult
		err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileInspect, func(pScope profileClientScope) error {
			codexBin, cerr := profileAccountCodex(pScope.Environment)
			if cerr != nil {
				res = pluginCatalogResult{State: pluginCatalogError, Error: cerr.Error()}
				return cerr
			}
			var ierr error
			res, ierr = inspectCodexPluginsCatalog(ctx, codexBin, pScope.Environment)
			return ierr
		})
		return res, err

	case extEnvAGY:
		return pluginCatalogResult{
			State:  pluginCatalogEmpty,
			Notice: "Antigravity plugins are installed directly by name, local path, or Git URL (press a to add).",
		}, nil

	default:
		return pluginCatalogResult{
			State:  pluginCatalogEmpty,
			Notice: "Select a Codex or Claude Profile to browse plugin marketplaces.",
		}, nil
	}
}

func (h harborService) ListMarketplacesV2(ctx context.Context, scope extensionScope) ([]pluginMarketplaceItem, string, error) {
	scope = normalizeExtensionScope(scope)
	if scope.EnvKind == extEnvClaude {
		var items []pluginMarketplaceItem
		err := h.withClaudePlugins(ctx, scope, profileInspect, func(c claudePluginCLI) error { var e error; items, e = c.marketplaces(ctx); return e })
		return items, "", err
	}
	if scope.EnvKind == extEnvAGY {
		return nil, "Antigravity uses CLI plugin tools (validate / link) rather than a Codex marketplace registry.", nil
	}
	if scope.EnvKind != extEnvCodex {
		return nil, "Plugin marketplaces are managed per Codex or Claude Profile.", nil
	}
	binding, err := requireCodexScopeBinding(scope)
	if err != nil {
		return nil, "", err
	}
	var items []pluginMarketplaceItem
	var notice string
	err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileInspect, func(pScope profileClientScope) error {
		codexBin, cerr := profileAccountCodex(pScope.Environment)
		if cerr != nil {
			return cerr
		}
		var lerr error
		items, notice, lerr = listCodexMarketplaces(ctx, codexBin, pScope.Environment)
		return lerr
	})
	return items, notice, err
}

func (h harborService) TogglePluginV2(ctx context.Context, scope extensionScope, entry pluginEntry, enabled bool) (extensionCommandOutcome, error) {
	scope = normalizeExtensionScope(scope)
	if scope.EnvKind == extEnvClaude || entry.Client == claudeClient {
		if scope.EnvKind != extEnvClaude || !claudePluginMutable(entry) {
			return claudePluginFailure(errors.New("select a user-installed plugin in its Claude Profile"))
		}
		action := "disable"
		if enabled {
			action = "enable"
		}
		return h.claudePluginAction(ctx, scope, action, entry.ID)
	}
	if scope.EnvKind == extEnvAGY || strings.EqualFold(entry.Client, agyClient) {
		runEnv, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = strings.TrimSpace(entry.ID)
		}
		return toggleAGYPlugin(ctx, resolveExtensionAGYBinary(), agyConfigDir, name, enabled, runEnv)
	}
	err := errors.New("Codex plugins do not support enable/disable toggling; use add (a) or remove (x)")
	if scope.EnvKind == extEnvShared {
		err = errors.New("select Antigravity to toggle plugins")
	}
	return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
}

func (h harborService) RunPluginActionV2(ctx context.Context, scope extensionScope, action, target string) (extensionCommandOutcome, error) {
	scope = normalizeExtensionScope(scope)
	switch scope.EnvKind {
	case extEnvClaude:
		return h.claudePluginAction(ctx, scope, action, target)
	case extEnvCodex:
		binding, err := requireCodexScopeBinding(scope)
		if err != nil {
			return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
		}
		var outcome extensionCommandOutcome
		err = h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, profileConfig, func(pScope profileClientScope) error {
			codexBin, cerr := profileAccountCodex(pScope.Environment)
			if cerr != nil {
				outcome = extensionCommandOutcome{ExitCode: -1, Err: cerr, ErrorText: cerr.Error()}
				return cerr
			}
			var aerr error
			outcome, aerr = runCodexPluginAction(ctx, codexBin, pScope.Environment, action, target)
			policyErr := validateIsolatedProfileAfterWrite(pScope.Environment)
			if aerr != nil {
				return aerr
			}
			return policyErr
		})
		return outcome, err

	case extEnvAGY:
		runEnv, _, _, _, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
		}
		agyBin := resolveExtensionAGYBinary()
		switch strings.TrimSpace(action) {
		case "add", "install":
			return installAGYPlugin(ctx, agyBin, target, runEnv)
		case "remove", "uninstall":
			return uninstallAGYPlugin(ctx, agyBin, target, runEnv)
		case "link":
			mp, linkTarget, verr := parseAGYPluginLinkTarget(target)
			if verr != nil {
				return extensionCommandOutcome{ExitCode: -1, Err: verr, ErrorText: verr.Error()}, verr
			}
			return runExtensionCommand(ctx, agyBin, []string{"plugin", "link", mp, linkTarget}, "", runEnv)
		case "validate":
			cleanTarget, verr := validatePluginArg(target, "plugin or marketplace path")
			if verr != nil {
				return extensionCommandOutcome{ExitCode: -1, Err: verr, ErrorText: verr.Error()}, verr
			}
			return runExtensionCommand(ctx, agyBin, []string{"plugin", "validate", cleanTarget, "--json"}, "", runEnv)
		default:
			err := fmt.Errorf("unsupported Antigravity plugin action %q", action)
			return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
		}

	default:
		err := errors.New("select a Codex Profile or Antigravity environment to run plugin actions")
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
}

func parseAGYPluginLinkTarget(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("link requires '<marketplace> <target>'")
	}
	idx := strings.IndexAny(trimmed, " \t")
	if idx <= 0 {
		return "", "", errors.New("link requires '<marketplace> <target>'")
	}
	mp, err := validatePluginArg(trimmed[:idx], "marketplace name")
	if err != nil {
		return "", "", err
	}
	linkTarget, err := validatePluginArg(trimmed[idx+1:], "marketplace target")
	if err != nil {
		return "", "", err
	}
	return mp, linkTarget, nil
}

func (h harborService) PlanPluginSyncV2(ctx context.Context, src, dst profileBinding) (pluginSyncPlan, error) {
	if src.Client != "codex" || dst.Client != "codex" {
		return pluginSyncPlan{}, errors.New("cross-Profile plugin sync is only supported between Codex Profiles")
	}
	if src == dst {
		return pluginSyncPlan{}, errors.New("source and target Profiles must be different")
	}

	var srcName string
	var srcSnap pluginsSnapshot
	var srcMarkets []pluginMarketplaceItem
	if err := h.WithProfileClient(ctx, profileClientRequest{Binding: src}, profileInspect, func(pScope profileClientScope) error {
		srcName = pScope.Environment.ProfileName
		codexBin, cerr := profileAccountCodex(pScope.Environment)
		if cerr != nil {
			return cerr
		}
		var err error
		srcSnap, err = inspectCodexPluginsInstalled(ctx, codexBin, pScope.Environment)
		if err != nil {
			return err
		}
		markets, _, merr := listCodexMarketplaces(ctx, codexBin, pScope.Environment)
		if merr == nil {
			srcMarkets = markets
		} else {
			srcMarkets = srcSnap.Marketplaces
		}
		return nil
	}); err != nil {
		return pluginSyncPlan{}, err
	}

	var dstName string
	var dstSnap pluginsSnapshot
	var dstMarkets []pluginMarketplaceItem
	if err := h.WithProfileClient(ctx, profileClientRequest{Binding: dst}, profileInspect, func(pScope profileClientScope) error {
		dstName = pScope.Environment.ProfileName
		codexBin, cerr := profileAccountCodex(pScope.Environment)
		if cerr != nil {
			return cerr
		}
		var err error
		dstSnap, err = inspectCodexPluginsInstalled(ctx, codexBin, pScope.Environment)
		if err != nil {
			return err
		}
		markets, _, merr := listCodexMarketplaces(ctx, codexBin, pScope.Environment)
		if merr == nil {
			dstMarkets = markets
		} else {
			dstMarkets = dstSnap.Marketplaces
		}
		return nil
	}); err != nil {
		return pluginSyncPlan{}, err
	}

	return buildCodexPluginSyncPlan(src, dst, srcName, dstName, srcSnap.Plugins, dstSnap.Plugins, srcMarkets, dstMarkets), nil
}

func (h harborService) ExecutePluginSyncV2(ctx context.Context, plan pluginSyncPlan) (pluginSyncResult, error) {
	if plan.TargetProfile.Client != "codex" {
		return pluginSyncResult{Plan: plan}, errors.New("plugin sync target must be a Codex Profile")
	}
	var res pluginSyncResult
	err := h.WithProfileClient(ctx, profileClientRequest{Binding: plan.TargetProfile}, profileConfig, func(pScope profileClientScope) error {
		codexBin, cerr := profileAccountCodex(pScope.Environment)
		if cerr != nil {
			return cerr
		}
		res = executeCodexPluginSync(ctx, codexBin, pScope.Environment, plan)
		return validateIsolatedProfileAfterWrite(pScope.Environment)
	})
	return res, err
}

// --- Editor Helper ---

// ResolveExtensionConfigPathV2 returns the editable configuration file path for
// the selected item or falls back to the scope's primary Hooks / MCP config file.
func (h harborService) ResolveExtensionConfigPathV2(ctx context.Context, scope extensionScope, category extensionCategory, itemConfigPath string) (string, error) {
	if category == extCatRules {
		return h.prepareRulesEditorPath(ctx, scope, itemConfigPath)
	}
	if trimmed := strings.TrimSpace(itemConfigPath); trimmed != "" {
		return trimmed, nil
	}
	scope = normalizeExtensionScope(scope)
	switch category {
	case extCatHooks:
		root, err := bridgeHome()
		if err != nil {
			return "", err
		}
		return filepath.Join(root, workspaceHooksFileName), nil

	case extCatMCP:
		switch scope.EnvKind {
		case extEnvCodex:
			binding, err := requireCodexScopeBinding(scope)
			if err != nil {
				return "", err
			}
			resolved, err := h.ResolveProfileClient(profileClientRequest{Binding: binding})
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(resolved.Home) == "" {
				return "", errors.New("Codex Profile home directory is unavailable")
			}
			return filepath.Join(filepath.Clean(resolved.Home), "config.toml"), nil

		case extEnvAGY:
			_, _, _, agyConfigDir, err := h.resolveNonCodexScopeEnv(scope)
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(agyConfigDir) == "" {
				return "", errors.New("Antigravity configuration directory is unavailable")
			}
			return filepath.Join(filepath.Clean(agyConfigDir), "mcp_config.json"), nil

		default:
			if proj := scope.normalizedProjectDir(); proj != "" {
				return filepath.Join(proj, ".codex", "config.toml"), nil
			}
			return "", errors.New("select a Codex Profile or Antigravity environment to edit MCP configuration")
		}

	default:
		return "", errors.New("No editable configuration file path for the selected item.")
	}
}

// ExtensionEditorCommand builds a safe $VISUAL / $EDITOR / vi exec.Cmd for
// editing a configuration file (such as hooks.json, mcp_config.json,
// config.toml, or workspace-hooks.json), rejecting empty paths, relative paths,
// symlinks, directories, and non-regular files.
func (h harborService) ExtensionEditorCommand(ctx context.Context, configPath string) (*exec.Cmd, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rawPath := strings.TrimSpace(configPath)
	if rawPath == "" {
		return nil, errors.New("configuration file path is required")
	}
	if strings.ContainsAny(rawPath, "\r\n\x00") {
		return nil, errors.New("configuration file path contains invalid characters")
	}
	expanded := expandUserPath(rawPath)
	if !filepath.IsAbs(expanded) {
		return nil, errors.New("configuration file path must be absolute")
	}
	cleanPath := filepath.Clean(expanded)
	if cleanPath == string(filepath.Separator) || filepath.Base(cleanPath) == "." || filepath.Base(cleanPath) == ".." {
		return nil, errors.New("unsafe configuration file path")
	}

	info, err := os.Lstat(cleanPath)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("refusing to edit symlinked configuration file")
		}
		if info.IsDir() {
			return nil, errors.New("configuration path is a directory, not a file")
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("configuration path is not a regular file")
		}
	} else if os.IsNotExist(err) {
		parentInfo, perr := os.Stat(filepath.Dir(cleanPath))
		if perr != nil || !parentInfo.IsDir() {
			return nil, errors.New("parent directory for configuration file does not exist")
		}
	} else {
		return nil, err
	}

	env, envErr := userEnvironment()
	if envErr != nil {
		env = os.Environ()
	}
	editorSpec := strings.TrimSpace(environmentValue(env, "VISUAL"))
	if editorSpec == "" {
		editorSpec = strings.TrimSpace(environmentValue(env, "EDITOR"))
	}
	if editorSpec == "" {
		editorSpec = "vi"
	}
	words := splitShellWords(editorSpec)
	if len(words) == 0 {
		words = []string{"vi"}
	}
	bin, ok := hookLookPathInEnv(words[0], env)
	if !ok {
		return nil, fmt.Errorf("editor %q not found on PATH; set $VISUAL or $EDITOR", words[0])
	}

	args := make([]string, 0, len(words))
	args = append(args, words[1:]...)
	args = append(args, cleanPath)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Dir = filepath.Dir(cleanPath)
	return cmd, nil
}
