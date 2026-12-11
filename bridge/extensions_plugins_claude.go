package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// A binding, not the currently highlighted Profile or the process working
// directory, owns every read and write. Never borrow another client's scope.
type claudePluginCLI struct {
	binary, dir string
	env         []string
}

// Claude supports a process-wide cache override and optional seed roots. A
// "Profile" listing must not silently show or mutate an unrelated shared tree.
func claudePluginEnvironment(home string, env []string) ([]string, error) {
	root := filepath.Join(home, "plugins")
	if custom := environmentValue(env, "CLAUDE_CODE_PLUGIN_CACHE_DIR"); custom != "" && filepath.Clean(custom) != root {
		return nil, errors.New("Claude plugins use a custom cache outside this Profile; manage it in the native Claude CLI")
	}
	if environmentValue(env, "CLAUDE_CODE_PLUGIN_SEED_DIR") != "" {
		return nil, errors.New("Claude plugin seed directories are configured; manage this mixed inventory in the native Claude CLI")
	}
	// Refuse redirected registries/settings without opening them. Native can
	// touch these even on inspection; a read-only label is not a safe fallback.
	for _, rel := range []string{"settings.json", ".claude.json", "backups", "plugins", "plugins/cache", "plugins/marketplaces", "plugins/installed_plugins.json", "plugins/known_marketplaces.json"} {
		st, err := os.Lstat(filepath.Join(home, rel))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		dir := !strings.HasSuffix(rel, ".json")
		if (dir && !st.IsDir()) || (!dir && (!st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Nlink != 1)) {
			return nil, errors.New("Claude plugin state is redirected or not a regular file/directory; use the native CLI")
		}
	}
	return replaceEnvironment(env, map[string]*string{"CLAUDE_CODE_PLUGIN_CACHE_DIR": &root}), nil
}

func (h harborService) withClaudePlugins(ctx context.Context, scope extensionScope, op profileClientOperation, fn func(claudePluginCLI) error) error {
	if scope.Binding == nil || scope.Binding.Client != claudeClient {
		return errors.New("Claude Plugins requires a bound Claude Profile")
	}
	if scope.ProjectDir != "" {
		return errors.New("Claude Plugins supports the Profile's user scope, not a project overlay")
	}
	return h.WithProfileClient(ctx, profileClientRequest{Binding: *scope.Binding}, op, func(ps profileClientScope) error {
		env := ps.Environment
		if env.Home == "" || environmentValue(env.Environment, "CLAUDE_CONFIG_DIR") != env.Home {
			return ErrProfileIdentity
		}
		pluginEnv, err := claudePluginEnvironment(env.Home, env.Environment)
		if err != nil {
			return err
		}
		bin, err := resolveNeutralCLIBinary(claudeClient, claudeClient, env.Environment)
		if err != nil {
			return err
		}
		// Claude also consults cwd for local/project plugin decisions. Use an
		// empty directory and explicitly restrict settings sources to the user.
		dir, err := os.MkdirTemp("", "ah-claude-plugins-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir) // owned empty cwd; native Claude may leave transient files here
		return fn(claudePluginCLI{bin, dir, pluginEnv})
	})
}

func (c claudePluginCLI) run(ctx context.Context, args ...string) (extensionCommandOutcome, error) {
	cmd := append([]string{"--setting-sources", "user", "plugin"}, args...)
	return runExtensionCommand(ctx, c.binary, cmd, c.dir, c.env)
}

var claudePluginKey = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*@[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

type claudeInstalledPlugin struct {
	ID, Version, Scope, DisplayName, Summary string
	Enabled                                  *bool
}

type claudeAvailablePlugin struct{ PluginID, Name, MarketplaceName, Description, Version string }

func claudePluginMutable(p pluginEntry) bool {
	switch p.Marketplace {
	case "builtin", "synced", "skills-dir":
		return false
	}
	return p.Client == claudeClient && p.Scope == "user" && claudePluginKey.MatchString(p.ID)
}

func claudeInstalledPlugins(rows []claudeInstalledPlugin) ([]pluginEntry, error) {
	if rows == nil {
		return nil, errors.New("Claude plugin list did not return an installed array")
	}
	plugins := make([]pluginEntry, 0, len(rows))
	for _, r := range rows {
		if !claudePluginKey.MatchString(r.ID) || r.Scope == "" || r.Enabled == nil {
			return nil, errors.New("unsupported Claude plugin list record: missing qualified ID, scope, or enabled state")
		}
		name, market, _ := strings.Cut(r.ID, "@")
		p := pluginEntry{ID: r.ID, Client: claudeClient, Name: cleanUI(pluginFirstNonEmpty(r.DisplayName, name)), Description: cleanUI(r.Summary), Scope: cleanUI(r.Scope), Marketplace: market, Version: cleanUI(r.Version), Enabled: *r.Enabled, Installed: true}
		p.Toggleable = claudePluginMutable(p)
		plugins = append(plugins, p)
	}
	sortPluginEntries(plugins)
	return plugins, nil
}

func (c claudePluginCLI) plugins(ctx context.Context) ([]pluginEntry, error) {
	out, err := c.run(ctx, "list", "--json")
	if err != nil {
		return nil, fmt.Errorf("cannot list this Profile's Claude plugins; 'claude plugin list --json' must be supported: %w", err)
	}
	var rows []claudeInstalledPlugin
	if err = json.Unmarshal([]byte(out.Stdout), &rows); err != nil {
		return nil, errors.New("invalid JSON from claude plugin list --json")
	}
	return claudeInstalledPlugins(rows)
}

func (c claudePluginCLI) catalog(ctx context.Context) (pluginCatalogResult, error) {
	fail := func(err error) (pluginCatalogResult, error) {
		return pluginCatalogResult{State: pluginCatalogError, Error: err.Error()}, err
	}
	out, err := c.run(ctx, "list", "--available", "--json")
	if err != nil {
		return fail(fmt.Errorf("cannot discover Claude plugins; 'claude plugin list --available --json' must be supported: %w", err))
	}
	var data struct {
		Installed []claudeInstalledPlugin
		Available []claudeAvailablePlugin
	}
	if json.Unmarshal([]byte(out.Stdout), &data) != nil || data.Available == nil {
		return fail(errors.New("unsupported Claude plugin catalog JSON: missing available array"))
	}
	installed, err := claudeInstalledPlugins(data.Installed)
	if err != nil {
		return fail(err)
	}
	seen := map[string]bool{}
	for _, p := range installed {
		seen[p.ID] = true
	}
	res := pluginCatalogResult{State: pluginCatalogLoaded}
	for _, p := range data.Available {
		if !claudePluginKey.MatchString(p.PluginID) {
			return fail(errors.New("invalid Claude catalog plugin ID"))
		}
		name, market, _ := strings.Cut(p.PluginID, "@")
		if p.MarketplaceName != "" && p.MarketplaceName != market {
			return fail(errors.New("Claude catalog plugin ID and marketplace disagree"))
		}
		res.Available = append(res.Available, pluginEntry{ID: p.PluginID, Name: cleanUI(pluginFirstNonEmpty(p.Name, name)), Marketplace: market, Description: cleanUI(p.Description), Version: cleanUI(p.Version), Client: claudeClient, Scope: "user", Installed: seen[p.PluginID]})
	}
	sortPluginEntries(res.Available)
	if len(res.Available) == 0 {
		res.State = pluginCatalogEmpty
		res.Notice = "No plugins available from this Profile’s registered Claude marketplaces."
	}
	return res, nil
}

// Only the native receipt verifier sees the local source path. The public
// snapshot has no paths, URLs or arbitrary fields from a registry.
type claudeMarketplaceRow struct{ Name, Source, Path string }

func (c claudePluginCLI) marketplaceRows(ctx context.Context) ([]claudeMarketplaceRow, error) {
	out, err := c.run(ctx, "marketplace", "list", "--json")
	if err != nil {
		return nil, fmt.Errorf("cannot list Claude marketplaces; 'claude plugin marketplace list --json' must be supported: %w", err)
	}
	var rows []claudeMarketplaceRow
	if json.Unmarshal([]byte(out.Stdout), &rows) != nil || rows == nil {
		return nil, errors.New("unsupported Claude marketplace list JSON")
	}
	for _, m := range rows {
		if m.Name == "" {
			return nil, errors.New("invalid Claude marketplace record")
		}
	}
	return rows, nil
}

func (c claudePluginCLI) marketplaces(ctx context.Context) ([]pluginMarketplaceItem, error) {
	rows, err := c.marketplaceRows(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]pluginMarketplaceItem, 0, len(rows))
	for _, m := range rows {
		items = append(items, pluginMarketplaceItem{Name: cleanUI(m.Name), SourceType: cleanUI(m.Source)})
	}
	return items, nil
}

func claudePluginFailure(err error) (extensionCommandOutcome, error) {
	return extensionCommandOutcome{ExitCode: -1, ErrorText: err.Error(), Err: err}, err
}

// A zero exit alone is not a receipt. Never tell the user to replay an
// indeterminate write, or report success for the wrong plugin or scope.
func claudePluginReceipt(raw, action, target string) bool {
	var r struct {
		Command, Outcome, PluginID, Scope, Marketplace string
		KeptData                                       bool
	}
	if json.Unmarshal([]byte(raw), &r) != nil || r.Outcome != "ok" || r.Command != action {
		return false
	}
	if action == "marketplace-add" {
		return strings.TrimSpace(r.Marketplace) != ""
	}
	return r.PluginID == target && r.Scope == "user" && (action != "uninstall" || r.KeptData)
}

func (c claudePluginCLI) action(ctx context.Context, action, target string) (extensionCommandOutcome, error) {
	var args []string
	var marketDir string
	switch action {
	case "marketplace-add":
		// This UI only registers an explicitly supplied local directory. Network
		// sources and command-backed registries use Claude's native trust flow.
		path, err := validatePluginArg(target, "local marketplace directory")
		if err != nil {
			return claudePluginFailure(err)
		}
		if !filepath.IsAbs(path) {
			return claudePluginFailure(errors.New("enter an absolute path to a trusted local Claude marketplace directory"))
		}
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			return claudePluginFailure(errors.New("Claude marketplace source must be an existing directory"))
		}
		marketDir, err = filepath.EvalSymlinks(path)
		if err != nil {
			return claudePluginFailure(errors.New("cannot resolve the local marketplace directory"))
		}
		args = []string{"marketplace", "add", marketDir, "--scope", "user", "--json"}
	case "add", "install", "enable", "disable", "remove", "uninstall":
		if !claudePluginKey.MatchString(target) {
			return claudePluginFailure(errors.New("enter the full Claude plugin ID: name@marketplace"))
		}
		switch action {
		case "add", "install":
			cat, err := c.catalog(ctx)
			if err != nil {
				return claudePluginFailure(err)
			}
			ok := false
			for _, p := range cat.Available {
				if p.ID == target && !p.Installed && claudePluginMutable(p) {
					ok = true
					break
				}
			}
			if !ok {
				return claudePluginFailure(errors.New("Claude plugin is not available to install from a registered Profile marketplace; refresh Discover"))
			}
			args = []string{"install", target}
		default:
			ps, err := c.plugins(ctx)
			if err != nil {
				return claudePluginFailure(err)
			}
			ok := false
			for _, p := range ps {
				if p.ID == target && claudePluginMutable(p) {
					ok = true
					break
				}
			}
			if !ok {
				return claudePluginFailure(errors.New("only an installed user-scope plugin in this Claude Profile can be changed; managed and built-in plugins are read-only"))
			}
			if action == "remove" || action == "uninstall" {
				args = []string{"uninstall", target, "--keep-data"}
			} else {
				args = []string{action, target}
			}
		}
		args = append(args, "--scope", "user", "--json")
	default:
		return claudePluginFailure(errors.New("unsupported Claude plugin action"))
	}
	receipt := args[0]
	if action == "marketplace-add" {
		receipt = action
	}
	out, err := c.run(ctx, args...)
	confirmed := err == nil && claudePluginReceipt(out.Stdout, receipt, target)
	if confirmed && action == "marketplace-add" {
		var r struct{ Marketplace string }
		_ = json.Unmarshal([]byte(out.Stdout), &r)
		rows, readErr := c.marketplaceRows(ctx)
		confirmed = false
		for _, row := range rows {
			if readErr == nil && row.Name == r.Marketplace && row.Source == "directory" && filepath.Clean(row.Path) == marketDir {
				confirmed = true
				break
			}
		}
	}
	// Do not surface arbitrary CLI output, source URLs, command prompts, or plugin secrets.
	out.Stdout, out.Stderr = "", ""
	if err != nil {
		out.ErrorText = fmt.Sprintf("Claude plugin %s failed; use the native Claude CLI in this Profile to review any required trust or policy decision", action)
		out.Err = errors.New(out.ErrorText)
		return out, out.Err
	}
	if !confirmed {
		out.ErrorText = "Claude returned an unrecognized operation receipt; refresh this Profile to check the result before retrying"
		out.Err = errors.New(out.ErrorText)
		return out, out.Err
	}
	out.Stdout = "Claude plugin " + action + " completed for this Profile."
	return out, nil
}

func (h harborService) claudePluginAction(ctx context.Context, scope extensionScope, action, target string) (extensionCommandOutcome, error) {
	var outcome extensionCommandOutcome
	err := h.withClaudePlugins(ctx, scope, profileConfig, func(c claudePluginCLI) error {
		var err error
		outcome, err = c.action(ctx, action, target)
		return err
	})
	if err != nil && outcome.Err == nil {
		return claudePluginFailure(err)
	}
	return outcome, err
}
