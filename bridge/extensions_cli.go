package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
)

const extensionsCLIUsage = `Usage:
  ah ext status [--env shared|codex:<profile>|claude:<profile>|agy] [--project /abs/repo] [--json]
  ah ext list <skills|hooks|mcp|plugins|rules> [--env shared|codex:<profile>|claude:<profile>|agy] [--project /abs/repo] [--json]`

type extensionsProfileLister interface {
	Profiles() ([]profile, error)
}

func runExtensionsCommand(args []string) error {
	var extSvc extensionsV2Service = harborService{}
	var profSvc extensionsProfileLister = harborService{}
	if s, ok := appService.(extensionsV2Service); ok {
		extSvc = s
		profSvc = appService
	}
	return runExtensionsCommandWithIO(context.Background(), extSvc, profSvc, args, os.Stdout, os.Stderr)
}

func runExtensionsCommandWithIO(
	ctx context.Context,
	svc extensionsV2Service,
	profSvc extensionsProfileLister,
	args []string,
	stdout, stderr io.Writer,
) error {
	if len(args) == 0 {
		return errors.New(extensionsCLIUsage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		_, err := io.WriteString(stdout, extensionsCLIUsage+"\n")
		return err
	case "status":
		return runExtensionsStatusCommand(ctx, svc, profSvc, args[1:], stdout, stderr)
	case "list":
		return runExtensionsListCommand(ctx, svc, profSvc, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown ext subcommand %q\n%s", args[0], extensionsCLIUsage)
	}
}

func resolveExtensionScopeFlag(
	ctx context.Context,
	svc extensionsV2Service,
	profSvc extensionsProfileLister,
	envFlag, projectFlag string,
) (extensionScope, string, error) {
	scope := extensionScope{EnvKind: extEnvShared}
	profileName := ""

	rawEnv := strings.TrimSpace(envFlag)
	lowerEnv := strings.ToLower(rawEnv)

	switch {
	case rawEnv == "" || lowerEnv == "shared":
		scope.EnvKind = extEnvShared

	case lowerEnv == agyClient || lowerEnv == "antigravity":
		scope.EnvKind = extEnvAGY
		if svc != nil {
			if scopes, err := svc.ExtensionScopes(ctx); err == nil {
				for _, sc := range scopes {
					if sc.EnvKind == extEnvAGY && sc.Binding != nil {
						cp := *sc.Binding
						scope.Binding = &cp
						break
					}
				}
			}
		}

	case strings.HasPrefix(lowerEnv, "codex:") || strings.HasPrefix(lowerEnv, "claude:"):
		client, _, _ := strings.Cut(lowerEnv, ":")
		typ := "Codex"
		if client == claudeClient {
			typ = "Claude"
		}
		selector := strings.TrimSpace(rawEnv[len(client)+1:])
		if selector == "" {
			return extensionScope{}, "", fmt.Errorf("--env %s:<profile> requires a Profile ID or name", client)
		}
		if profSvc == nil {
			return extensionScope{}, "", errors.New("profile service is unavailable")
		}
		profiles, err := profSvc.Profiles()
		if err != nil {
			return extensionScope{}, "", err
		}
		var matched *profile
		var nameMatches []profile
		for i := range profiles {
			p := &profiles[i]
			if _, berr := bindingOf(*p, client); berr != nil {
				continue
			}
			if p.ID == selector {
				matched = p
				break
			}
			if strings.EqualFold(strings.TrimSpace(p.Name), selector) {
				nameMatches = append(nameMatches, *p)
			}
		}
		if matched == nil {
			switch len(nameMatches) {
			case 0:
				return extensionScope{}, "", fmt.Errorf("%s Profile %q not found; run `ah profiles list` to view available Profiles", typ, selector)
			case 1:
				matched = &nameMatches[0]
			default:
				ids := make([]string, 0, len(nameMatches))
				for _, m := range nameMatches {
					ids = append(ids, m.ID)
				}
				return extensionScope{}, "", fmt.Errorf("%s Profile name %q is ambiguous (matching IDs: %s); specify --env %s:<profile-id>", typ, selector, strings.Join(ids, ", "), client)
			}
		}
		b, err := bindingOf(*matched, client)
		if err != nil {
			return extensionScope{}, "", err
		}
		scope.EnvKind = extensionEnvKind(client)
		scope.Binding = &b
		profileName = matched.Name

	default:
		return extensionScope{}, "", fmt.Errorf("invalid --env %q (expected shared, codex:<profile>, claude:<profile>, or agy)", rawEnv)
	}

	if strings.TrimSpace(projectFlag) != "" {
		if scope.EnvKind == extEnvClaude {
			return extensionScope{}, "", errors.New("Claude Plugins supports the Profile’s user scope only; omit --project")
		}
		dir, err := checkDirectory(expandUserPath(projectFlag))
		if err != nil {
			return extensionScope{}, "", fmt.Errorf("invalid --project: %w", err)
		}
		scope.ProjectDir = dir
	}

	return scope, profileName, nil
}

func runExtensionsStatusCommand(
	ctx context.Context,
	svc extensionsV2Service,
	profSvc extensionsProfileLister,
	args []string,
	stdout, stderr io.Writer,
) error {
	flagArgs, pos := splitCLIFlags(args, map[string]bool{
		"--env": true, "-env": true,
		"--project": true, "-project": true,
	})
	fs := flag.NewFlagSet("ext status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	envFlag := fs.String("env", "shared", "extension environment: shared, codex:<profile>, claude:<profile>, or agy")
	projectFlag := fs.String("project", "", "project repository directory")
	asJSON := fs.Bool("json", false, "emit JSON output")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if len(pos) > 0 || fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments for ext status\n%s", extensionsCLIUsage)
	}

	scope, profileName, err := resolveExtensionScopeFlag(ctx, svc, profSvc, *envFlag, *projectFlag)
	if err != nil {
		return err
	}

	summary, err := svc.ExtensionStatusSummary(ctx, scope)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeExtensionsJSON(stdout, summary)
	}
	return writeExtensionsStatusTable(stdout, summary, profileName)
}

func runExtensionsListCommand(
	ctx context.Context,
	svc extensionsV2Service,
	profSvc extensionsProfileLister,
	args []string,
	stdout, stderr io.Writer,
) error {
	flagArgs, pos := splitCLIFlags(args, map[string]bool{
		"--env": true, "-env": true,
		"--project": true, "-project": true,
	})
	fs := flag.NewFlagSet("ext list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	envFlag := fs.String("env", "shared", "extension environment: shared, codex:<profile>, claude:<profile>, or agy")
	projectFlag := fs.String("project", "", "project repository directory")
	asJSON := fs.Bool("json", false, "emit JSON output")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	pos = append(pos, fs.Args()...)
	if len(pos) != 1 {
		return fmt.Errorf("expected category <skills|hooks|mcp|plugins|rules>\n%s", extensionsCLIUsage)
	}
	category := extensionCategory(strings.ToLower(strings.TrimSpace(pos[0])))
	switch category {
	case extCatSkills, extCatHooks, extCatMCP, extCatPlugins, extCatRules:
	default:
		return fmt.Errorf("unsupported ext list category %q (expected skills, hooks, mcp, plugins, or rules)", pos[0])
	}

	scope, profileName, err := resolveExtensionScopeFlag(ctx, svc, profSvc, *envFlag, *projectFlag)
	if err != nil {
		return err
	}

	if scope.EnvKind == extEnvClaude && category != extCatPlugins {
		return errors.New("Claude Profiles support only the plugins category")
	}
	switch category {
	case extCatSkills:
		snap, err := svc.InspectSkillsV2(ctx, scope)
		if err != nil {
			return err
		}
		if scope.EnvKind == extEnvCodex {
			if rpcSkills, rpcErr := svc.InspectCodexRPCSkillsV2(ctx, scope); rpcErr == nil && len(rpcSkills) > 0 {
				snap.Skills = mergeSkillEntriesV2(snap.Skills, rpcSkills)
			}
		}
		if *asJSON {
			return writeExtensionsJSON(stdout, snap)
		}
		return writeSkillsTable(stdout, snap, profileName)

	case extCatHooks:
		snap, err := svc.InspectHooksV2(ctx, scope)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeExtensionsJSON(stdout, snap)
		}
		return writeHooksTable(stdout, snap, profileName)

	case extCatMCP:
		snap, err := svc.InspectMCPV2(ctx, scope)
		if err != nil {
			return err
		}
		snap = sanitizeMCPSnapshotForCLI(snap)
		if *asJSON {
			return writeExtensionsJSON(stdout, snap)
		}
		return writeMCPTable(stdout, snap, profileName)

	case extCatPlugins:
		snap, err := svc.InspectPluginsV2(ctx, scope)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeExtensionsJSON(stdout, snap)
		}
		return writePluginsTable(stdout, snap, profileName)

	case extCatRules:
		snap, err := svc.InspectRulesV2(ctx, scope)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeExtensionsJSON(stdout, snap)
		}
		return writeRulesTable(stdout, snap, profileName)
	}
	return nil
}

// sanitizeMCPSnapshotForCLI enforces the zero-credential-leak output contract:
// inline environment values, credential-bearing URL userinfo/query params, and
// secret CLI args are always masked as mcpSecretMask (or empty if unset) and
// never emitted as plaintext in JSON or text output.
func sanitizeMCPSnapshotForCLI(snap mcpSnapshot) mcpSnapshot {
	if len(snap.Servers) == 0 {
		return snap
	}
	servers := make([]mcpServerItem, len(snap.Servers))
	copy(servers, snap.Servers)
	for i := range servers {
		if servers[i].URL != "" {
			servers[i].URL = redactMCPURL(servers[i].URL)
		}
		if len(servers[i].Args) > 0 {
			servers[i].Args = redactMCPArgs(servers[i].Args)
		}
		if len(servers[i].EnvKeys) == 0 {
			continue
		}
		keys := make([]mcpEnvKeyStatus, len(servers[i].EnvKeys))
		for j, ek := range servers[i].EnvKeys {
			masked := ""
			if ek.Inline && ek.IsSet {
				masked = mcpSecretMask
			}
			keys[j] = mcpEnvKeyStatus{
				Key:    ek.Key,
				Inline: ek.Inline,
				IsSet:  ek.IsSet,
				Masked: masked,
			}
		}
		servers[i].EnvKeys = keys
	}
	snap.Servers = servers
	return snap
}

func writeExtensionsJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func writeScopeHeader(w io.Writer, scope extensionScope, profileName string) {
	fmt.Fprintf(w, "Environment: %s\n", scope.EnvLabel(profileName))
	if scope.ProjectDir != "" {
		fmt.Fprintf(w, "Project:     %s\n", scope.ProjectDir)
	}
}

func writeExtensionsStatusTable(w io.Writer, summary extensionStatusSummary, profileName string) error {
	writeScopeHeader(w, summary.Scope, profileName)
	builtInNote := ""
	if summary.BuiltInSkill != "" {
		builtInNote = fmt.Sprintf(" (built-in: %s)", summary.BuiltInSkill)
	}
	fmt.Fprintf(w, "Counts:      Skills %d%s · Hooks %d · MCP Servers %d · Plugins %d · Instructions & Agents %d\n",
		summary.SkillCount, builtInNote, summary.HookCount, summary.MCPCount, summary.PluginCount, summary.RulesCount)

	if len(summary.Bridges) > 0 {
		fmt.Fprintln(w, "\nSystem Bridges:")
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "BRIDGE\tSTATUS\tSUMMARY")
		for _, b := range summary.Bridges {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", b.Name, b.Status, b.Summary)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if len(summary.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, warn := range summary.Warnings {
			fmt.Fprintf(w, "  - %s\n", warn)
		}
	}
	return nil
}

func writeSkillsTable(w io.Writer, snap skillSnapshot, profileName string) error {
	writeScopeHeader(w, snap.Scope, profileName)
	if len(snap.Skills) == 0 {
		fmt.Fprintln(w, "No skills found.")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSCOPE\tSTATE\tVISIBILITY\tLOCATION")
	for _, s := range snap.Skills {
		state := "disabled"
		if s.IsBuiltIn && s.BuiltInStatus != "" {
			state = s.BuiltInStatus
		} else if s.Enabled {
			state = "enabled"
		}
		loc := s.Dir
		if loc == "" {
			loc = s.Path
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Name, s.Scope, state, s.Visibility.Summary, loc)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	writeWarningsFooter(w, snap.Warnings)
	return nil
}

func writeHooksTable(w io.Writer, snap hooksSnapshot, profileName string) error {
	writeScopeHeader(w, snap.Scope, profileName)
	if len(snap.Bridges) > 0 {
		fmt.Fprintln(w, "\nSystem Bridges:")
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "BRIDGE\tSTATUS\tSUMMARY")
		for _, b := range snap.Bridges {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", b.Name, b.Status, b.Summary)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	fmt.Fprintln(w, "\nClient Lifecycle Hooks:")
	if len(snap.ClientHooks) == 0 {
		fmt.Fprintln(w, "  (none)")
	} else {
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tCLIENT\tEVENT\tSTATE\tSOURCE\tWARNING")
		for _, h := range snap.ClientHooks {
			state := "disabled"
			if h.Enabled {
				state = "enabled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", h.Name, h.Client, h.Event, state, h.Source, h.Warning)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	fmt.Fprintln(w, "\nWorkspace Event Hooks:")
	if len(snap.WorkspaceHooks) == 0 {
		fmt.Fprintln(w, "  (none)")
	} else {
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tSTATE\tEVENTS\tCOMMAND")
		for _, h := range snap.WorkspaceHooks {
			state := "disabled"
			if h.Enabled {
				state = "enabled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", h.ID, h.Name, state, strings.Join(h.Events, ","), h.Command)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	writeWarningsFooter(w, snap.Warnings)
	return nil
}

func formatMCPEnvKeysForTable(keys []mcpEnvKeyStatus) string {
	if len(keys) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(keys))
	for _, ek := range keys {
		switch {
		case ek.Inline && ek.IsSet:
			parts = append(parts, ek.Key+"="+mcpSecretMask)
		case ek.Inline:
			parts = append(parts, ek.Key+"=(empty)")
		case ek.IsSet:
			parts = append(parts, ek.Key+"(env:set)")
		default:
			parts = append(parts, ek.Key+"(env:unset)")
		}
	}
	return strings.Join(parts, ", ")
}

func writeMCPTable(w io.Writer, snap mcpSnapshot, profileName string) error {
	writeScopeHeader(w, snap.Scope, profileName)
	if len(snap.Servers) == 0 {
		fmt.Fprintln(w, "No MCP servers configured.")
		writeWarningsFooter(w, snap.Warnings)
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tCLIENT\tTRANSPORT\tSTATE\tTARGET\tENV\tWARNING")
	for _, s := range snap.Servers {
		state := "disabled"
		if s.Enabled {
			state = "enabled"
		}
		target := s.URL
		if target == "" {
			target = s.Command
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			s.Name, s.Client, s.Transport, state, target, formatMCPEnvKeysForTable(s.EnvKeys), s.Warning)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	writeWarningsFooter(w, snap.Warnings)
	return nil
}

func formatPluginBundleSummary(b *pluginBundleContents) string {
	if b == nil || b.isEmpty() {
		return "-"
	}
	var parts []string
	if n := len(b.Skills); n > 0 {
		parts = append(parts, fmt.Sprintf("%d skills", n))
	}
	if n := len(b.Hooks); n > 0 {
		parts = append(parts, fmt.Sprintf("%d hooks", n))
	}
	if n := len(b.MCPServers); n > 0 {
		parts = append(parts, fmt.Sprintf("%d mcp", n))
	}
	if n := len(b.Rules); n > 0 {
		parts = append(parts, fmt.Sprintf("%d rules", n))
	}
	return strings.Join(parts, ", ")
}

func writePluginsTable(w io.Writer, snap pluginsSnapshot, profileName string) error {
	writeScopeHeader(w, snap.Scope, profileName)
	if len(snap.Plugins) == 0 {
		fmt.Fprintln(w, "No plugins installed.")
		writeWarningsFooter(w, snap.Warnings)
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tCLIENT\tSTATE\tMARKETPLACE\tBUNDLE")
	for _, p := range snap.Plugins {
		state := "installed"
		if p.Toggleable || p.Client == claudeClient {
			if p.Enabled {
				state = "enabled"
			} else {
				state = "disabled"
			}
		}
		mkt := p.Marketplace
		if mkt == "" {
			mkt = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			p.ID, p.Name, p.Client, state, mkt, formatPluginBundleSummary(p.Bundle))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	writeWarningsFooter(w, snap.Warnings)
	return nil
}

func writeRulesTable(w io.Writer, snap rulesSnapshot, profileName string) error {
	writeScopeHeader(w, snap.Scope, profileName)
	if len(snap.Entries) == 0 {
		if snap.Scope.EnvKind == extEnvShared && snap.Scope.ProjectDir == "" {
			fmt.Fprintln(w, "Select a project with --project, or use --env for personal rules and custom agents.")
		} else {
			fmt.Fprintln(w, "No rules or custom agents found.")
		}
	} else {
		tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tKIND\tSOURCE\tSTATE\tPATH")
		for _, entry := range snap.Entries {
			state := entry.Priority
			if !entry.Exists {
				state = "Missing"
			} else if state == "" {
				state = "Present"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", cleanUI(entry.Name), entry.Kind, cleanUI(entry.Source), state, cleanUI(entry.Path))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	writeWarningsFooter(w, snap.Warnings)
	return nil
}

func writeWarningsFooter(w io.Writer, warnings []string) {
	if len(warnings) == 0 {
		return
	}
	fmt.Fprintln(w, "\nWarnings:")
	for _, warn := range warnings {
		fmt.Fprintf(w, "  - %s\n", warn)
	}
}
