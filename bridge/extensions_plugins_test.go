package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFakePluginCLI(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-cli")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatalf("write fake cli: %v", err)
	}
	return bin
}

func makeFixturePluginDir(t *testing.T, root, name, manifestRel, manifestJSON string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(manifestRel)), 0700); err != nil {
		t.Fatalf("mkdir manifest dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifestRel), []byte(manifestJSON), 0600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return dir
}

func TestInspectPluginBundle(t *testing.T) {
	root := t.TempDir()

	// 1. Codex-style plugin with .codex-plugin/plugin.json, skills, both hooks.json
	// and hooks/hooks.json, .mcp.json, and rules/.
	codexPlugin := makeFixturePluginDir(t, root, "codex-reviewer", filepath.Join(".codex-plugin", "plugin.json"), `{
		"name": "codex-reviewer",
		"version": "1.2.0",
		"description": "Code review bundle"
	}`)
	if err := os.MkdirAll(filepath.Join(codexPlugin, "skills", "diff-audit"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexPlugin, "skills", "diff-audit", "SKILL.md"), []byte("---\nname: diff-audit\ndescription: Audits diffs\n---\nBody\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(codexPlugin, "skills", "fallback-skill"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexPlugin, "skills", "fallback-skill", "SKILL.md"), []byte("# No frontmatter\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexPlugin, "hooks.json"), []byte(`{
		"hooks": {
			"PreToolUse": [{"matcher": "Bash"}],
			"Stop": [{"matcher": "*"}]
		}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(codexPlugin, "hooks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexPlugin, "hooks", "hooks.json"), []byte(`{
		"SessionStart": [{"type": "command", "command": "echo start"}]
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexPlugin, ".mcp.json"), []byte(`{
		"mcpServers": {
			"github": {"command": "npx", "args": ["-y", "mcp-github"]},
			"sqlite": {"command": "uvx", "args": ["mcp-sqlite"]}
		}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(codexPlugin, "rules", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexPlugin, "rules", "AGENTS.md"), []byte("# Rules\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexPlugin, "rules", "nested", "security.md"), []byte("# Sec\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexPlugin, "rules", ".hidden.md"), []byte("# Hidden\n"), 0600); err != nil {
		t.Fatal(err)
	}

	got := inspectPluginBundle(codexPlugin)
	if !reflect.DeepEqual(got.Skills, []string{"diff-audit", "fallback-skill"}) {
		t.Fatalf("Skills = %#v, want [diff-audit fallback-skill]", got.Skills)
	}
	if !reflect.DeepEqual(got.Hooks, []string{"PreToolUse", "SessionStart", "Stop"}) {
		t.Fatalf("Hooks = %#v, want [PreToolUse SessionStart Stop]", got.Hooks)
	}
	if !reflect.DeepEqual(got.MCPServers, []string{"github", "sqlite"}) {
		t.Fatalf("MCPServers = %#v, want [github sqlite]", got.MCPServers)
	}
	if !reflect.DeepEqual(got.Rules, []string{"AGENTS.md", "nested/security.md"}) {
		t.Fatalf("Rules = %#v, want [AGENTS.md nested/security.md]", got.Rules)
	}

	// 2. AGY-style plugin with .antigravity-plugin/plugin.json, named AGY hook group,
	// and mcp_config.json.
	agyPlugin := makeFixturePluginDir(t, root, "agy-guard", filepath.Join(".antigravity-plugin", "plugin.json"), `{
		"name": "agy-guard"
	}`)
	if err := os.WriteFile(filepath.Join(agyPlugin, "hooks.json"), []byte(`{
		"SecurityGuard": {
			"enabled": true,
			"PreInvocation": [{"type": "command", "command": "guard.sh"}],
			"PostToolUse": [{"type": "command", "command": "audit.sh"}]
		}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyPlugin, "mcp_config.json"), []byte(`{
		"mcpServers": {
			"docs": {"url": "http://127.0.0.1:8080/mcp"}
		}
	}`), 0600); err != nil {
		t.Fatal(err)
	}

	agyGot := inspectPluginBundle(agyPlugin)
	if !reflect.DeepEqual(agyGot.Hooks, []string{"PostToolUse", "PreInvocation"}) {
		t.Fatalf("AGY Hooks = %#v, want [PostToolUse PreInvocation]", agyGot.Hooks)
	}
	if !reflect.DeepEqual(agyGot.MCPServers, []string{"docs"}) {
		t.Fatalf("AGY MCPServers = %#v, want [docs]", agyGot.MCPServers)
	}

	// 3. Missing directory returns empty contents cleanly.
	empty := inspectPluginBundle(filepath.Join(root, "does-not-exist"))
	if !empty.isEmpty() {
		t.Fatalf("expected empty bundle for missing dir, got %#v", empty)
	}
}

func TestInspectAndToggleAGYPlugins(t *testing.T) {
	home := t.TempDir()
	agyConfigDir := filepath.Join(home, ".gemini", "config")
	projectDir := t.TempDir()

	// Global plugin 1: enabled by default, rich bundle.
	globalPlugins := filepath.Join(agyConfigDir, "plugins")
	p1Dir := makeFixturePluginDir(t, globalPlugins, "alpha-tools", "plugin.json", `{
		"name": "alpha-tools",
		"version": "0.4.0",
		"description": "Alpha plugin"
	}`)
	if err := os.MkdirAll(filepath.Join(p1Dir, "skills", "alpha-skill"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p1Dir, "skills", "alpha-skill", "SKILL.md"), []byte("---\nname: alpha-skill\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p1Dir, "rules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p1Dir, "rules", "AGENTS.md"), []byte("# Alpha rules\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Global plugin 2: disabled in plugin.json fallback, but no override yet.
	makeFixturePluginDir(t, globalPlugins, "beta-disabled", filepath.Join(".gemini-plugin", "plugin.json"), `{
		"name": "beta-disabled",
		"description": "Disabled via manifest",
		"disabled": true
	}`)

	// Project plugin 3: disabled in plugin.json, overridden to enabled in config.json.
	projPlugins := filepath.Join(projectDir, ".agents", "plugins")
	makeFixturePluginDir(t, projPlugins, "gamma-project", "plugin.json", `{
		"name": "gamma-project",
		"description": "Project scoped plugin",
		"disabled": true
	}`)

	// Seed config.json with an unrelated setting + override for gamma-project.
	initialCfg := `{"theme":"dark","plugins":{"gamma-project":{"enabled":true}}}`
	if err := os.WriteFile(filepath.Join(agyConfigDir, "config.json"), []byte(initialCfg), 0600); err != nil {
		t.Fatal(err)
	}

	env := []string{"HOME=" + home, "ANTIGRAVITY_CLI_CONFIG_DIR=" + agyConfigDir}

	// Local-only scan (agyBin == "").
	snap, err := inspectAGYPlugins(context.Background(), "", agyConfigDir, projectDir, env)
	if err != nil {
		t.Fatalf("inspectAGYPlugins local error: %v", err)
	}
	if len(snap.Plugins) != 3 {
		t.Fatalf("expected 3 AGY plugins, got %d: %#v", len(snap.Plugins), snap.Plugins)
	}
	byName := map[string]pluginEntry{}
	for _, p := range snap.Plugins {
		byName[p.Name] = p
		if !p.Toggleable || !p.Installed || p.Client != agyClient {
			t.Fatalf("unexpected flags on AGY plugin %q: %#v", p.Name, p)
		}
		if p.Bundle == nil {
			t.Fatalf("expected non-nil Bundle on AGY plugin %q", p.Name)
		}
	}
	if !byName["alpha-tools"].Enabled {
		t.Fatalf("alpha-tools should be enabled")
	}
	if !reflect.DeepEqual(byName["alpha-tools"].Bundle.Skills, []string{"alpha-skill"}) ||
		!reflect.DeepEqual(byName["alpha-tools"].Bundle.Rules, []string{"AGENTS.md"}) {
		t.Fatalf("alpha-tools bundle mismatch: %#v", byName["alpha-tools"].Bundle)
	}
	if byName["beta-disabled"].Enabled {
		t.Fatalf("beta-disabled should respect manifest disabled:true")
	}
	if !byName["gamma-project"].Enabled || byName["gamma-project"].Scope != "project" {
		t.Fatalf("gamma-project should respect config.json override and project scope: %#v", byName["gamma-project"])
	}

	// Toggle alpha-tools OFF via config.json atomic fallback (agyBin == "").
	outcome, err := toggleAGYPlugin(context.Background(), "", agyConfigDir, "alpha-tools", false, env)
	if err != nil || outcome.ExitCode != 0 {
		t.Fatalf("toggleAGYPlugin fallback failed: err=%v outcome=%#v", err, outcome)
	}
	// Verify unrelated config.json key preserved.
	rawCfg, err := os.ReadFile(filepath.Join(agyConfigDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsedCfg map[string]any
	if err := json.Unmarshal(rawCfg, &parsedCfg); err != nil {
		t.Fatalf("config.json invalid after toggle: %v", err)
	}
	if parsedCfg["theme"] != "dark" {
		t.Fatalf("unrelated key theme lost in config.json: %#v", parsedCfg)
	}

	// Re-inspect and confirm alpha-tools is now disabled.
	snap2, err := inspectAGYPlugins(context.Background(), "", agyConfigDir, projectDir, env)
	if err != nil {
		t.Fatalf("re-inspect error: %v", err)
	}
	for _, p := range snap2.Plugins {
		if p.Name == "alpha-tools" && p.Enabled {
			t.Fatalf("alpha-tools should be disabled after config.json toggle")
		}
	}

	// Failing fake agy CLI must NEVER hide local disk plugins.
	failingAGY := writeFakePluginCLI(t, `echo "agy daemon offline" >&2; exit 2`)
	snapFail, err := inspectAGYPlugins(context.Background(), failingAGY, agyConfigDir, projectDir, env)
	if err != nil {
		t.Fatalf("inspectAGYPlugins should not return fatal error on CLI failure: %v", err)
	}
	if len(snapFail.Plugins) != 3 {
		t.Fatalf("local disk plugins hidden on CLI failure: got %d", len(snapFail.Plugins))
	}
	if len(snapFail.Warnings) == 0 || !strings.Contains(snapFail.Warnings[0], "agy daemon offline") {
		t.Fatalf("expected CLI warning, got %#v", snapFail.Warnings)
	}

	// Working fake agy CLI enriches and runs enable/install/uninstall capturing stdout/stderr/exitCode.
	logFile := filepath.Join(t.TempDir(), "agy-calls.log")
	workingAGY := writeFakePluginCLI(t, `
echo "$*" >> "`+logFile+`"
if [ "$1" = "plugin" ] && [ "$2" = "list" ]; then
  echo '{"plugins":[{"id":"delta-cli","name":"delta-cli","description":"From CLI","enabled":true}]}'
  exit 0
fi
echo "ok:$*"
exit 0
`)
	snapCLI, err := inspectAGYPlugins(context.Background(), workingAGY, agyConfigDir, projectDir, env)
	if err != nil {
		t.Fatalf("inspectAGYPlugins with CLI failed: %v", err)
	}
	if len(snapCLI.Plugins) != 4 {
		t.Fatalf("expected 4 plugins after CLI enrichment, got %d", len(snapCLI.Plugins))
	}

	outEnable, err := toggleAGYPlugin(context.Background(), workingAGY, agyConfigDir, "alpha-tools", true, env)
	if err != nil || !strings.Contains(outEnable.Stdout, "ok:plugin enable alpha-tools") {
		t.Fatalf("toggleAGYPlugin CLI enable unexpected: err=%v out=%#v", err, outEnable)
	}
	outInst, err := installAGYPlugin(context.Background(), workingAGY, "reviewer@team", env)
	if err != nil || !strings.Contains(outInst.Stdout, "ok:plugin install reviewer@team") {
		t.Fatalf("installAGYPlugin unexpected: err=%v out=%#v", err, outInst)
	}
	outUninst, err := uninstallAGYPlugin(context.Background(), workingAGY, "alpha-tools", env)
	if err != nil || !strings.Contains(outUninst.Stdout, "ok:plugin uninstall alpha-tools") {
		t.Fatalf("uninstallAGYPlugin unexpected: err=%v out=%#v", err, outUninst)
	}
}

func TestCodexPluginsMultiMarketplacePolymorphicAndDuplicates(t *testing.T) {
	pluginDir := makeFixturePluginDir(t, t.TempDir(), "reviewer-a", filepath.Join(".codex-plugin", "plugin.json"), `{
		"name": "reviewer",
		"version": "2.0.0"
	}`)
	if err := os.MkdirAll(filepath.Join(pluginDir, "skills", "code-review"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "skills", "code-review", "SKILL.md"), []byte("---\nname: code-review\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}

	fakeCodex := writeFakePluginCLI(t, `
for arg in "$@"; do
  case "$arg" in
    --available) has_avail=1 ;;
    marketplace) is_mkt=1 ;;
  esac
done
if [ "$is_mkt" = "1" ]; then
  cat <<'JSON'
{
  "marketplaces": [
    {
      "name": "openai-bundled",
      "marketplaceSource": {"sourceType": "bundled", "source": "bundled"},
      "pluginCount": 5
    },
    {
      "name": "team-a",
      "marketplaceSource": {"sourceType": "git", "source": "https://example.test/team-a.git"},
      "pluginCount": 2
    },
    {
      "name": "team-b",
      "marketplaceSource": "/srv/plugins/team-b",
      "pluginCount": 1
    }
  ]
}
JSON
  exit 0
fi
if [ "$has_avail" = "1" ]; then
  cat <<JSON
{
  "installed": [
    {
      "pluginId": "reviewer@team-a",
      "name": "reviewer",
      "marketplaceName": "team-a",
      "description": "Team A code reviewer",
      "path": "`+pluginDir+`",
      "source": {"sourceType": "git", "source": "https://example.test/team-a.git"},
      "marketplaceSource": {"sourceType": "git", "source": "https://example.test/team-a.git"},
      "enabled": true
    }
  ],
  "available": [
    {
      "pluginId": "reviewer@team-a",
      "name": "reviewer",
      "marketplaceName": "team-a",
      "description": "Team A code reviewer",
      "source": {"sourceType": "git", "source": "https://example.test/team-a.git"},
      "marketplaceSource": {"sourceType": "git", "source": "https://example.test/team-a.git"}
    },
    {
      "pluginId": "reviewer@team-b",
      "name": "reviewer",
      "marketplaceName": "team-b",
      "description": "Team B code reviewer (string source)",
      "source": "/srv/plugins/team-b/reviewer",
      "marketplaceSource": "/srv/plugins/team-b"
    },
    {
      "id": "deploy@legacy",
      "name": "deploy",
      "marketplace": "legacy",
      "description": "Legacy type/url object source",
      "source": {"type": "git", "url": "https://example.test/legacy.git"}
    }
  ]
}
JSON
  exit 0
fi
cat <<JSON
{
  "installed": [
    {
      "pluginId": "reviewer@team-a",
      "name": "reviewer",
      "marketplaceName": "team-a",
      "description": "Team A code reviewer",
      "path": "`+pluginDir+`",
      "source": {"sourceType": "git", "source": "https://example.test/team-a.git"},
      "enabled": true
    }
  ]
}
JSON
`)

	env := profileClientEnvironment{
		Binding:     profileBinding{WorkspaceID: "ws1", ProfileID: "prof1", Client: "codex", EnvironmentID: "env1"},
		ProfileName: "Work",
		Kind:        profileIsolated,
		Home:        t.TempDir(),
		Environment: []string{"HOME=" + t.TempDir()},
		Arguments:   []string{"--no-daemon", "-c", `cli_auth_credentials_store="file"`},
	}

	// 1. Installed plugins + Bundle breakdown.
	snap, err := inspectCodexPluginsInstalled(context.Background(), fakeCodex, env)
	if err != nil {
		t.Fatalf("inspectCodexPluginsInstalled error: %v", err)
	}
	if len(snap.Plugins) != 1 {
		t.Fatalf("expected 1 installed plugin, got %d", len(snap.Plugins))
	}
	inst := snap.Plugins[0]
	if inst.ID != "reviewer@team-a" || inst.Name != "reviewer" || inst.Marketplace != "team-a" {
		t.Fatalf("unexpected installed identity: %#v", inst)
	}
	if inst.SourceType != "git" || inst.Source != "https://example.test/team-a.git" {
		t.Fatalf("unexpected polymorphic source: type=%q src=%q", inst.SourceType, inst.Source)
	}
	if inst.Toggleable {
		t.Fatalf("Codex plugins must not claim Toggleable=true")
	}
	if inst.Bundle == nil || !reflect.DeepEqual(inst.Bundle.Skills, []string{"code-review"}) {
		t.Fatalf("expected populated bundle skills=[code-review], got %#v", inst.Bundle)
	}

	// 2. Catalog with duplicate plugin names across two marketplaces + polymorphic sources.
	cat, err := inspectCodexPluginsCatalog(context.Background(), fakeCodex, env)
	if err != nil {
		t.Fatalf("inspectCodexPluginsCatalog error: %v", err)
	}
	if cat.State != pluginCatalogLoaded {
		t.Fatalf("expected pluginCatalogLoaded, got %q", cat.State)
	}
	if len(cat.Available) != 3 {
		t.Fatalf("expected 3 available plugins (preserving duplicate names across marketplaces), got %d: %#v", len(cat.Available), cat.Available)
	}
	byID := map[string]pluginEntry{}
	for _, item := range cat.Available {
		byID[item.ID] = item
	}
	revA, okA := byID["reviewer@team-a"]
	revB, okB := byID["reviewer@team-b"]
	depL, okL := byID["deploy@legacy"]
	if !okA || !okB || !okL {
		t.Fatalf("expected distinct pluginIds reviewer@team-a, reviewer@team-b, deploy@legacy; got %#v", byID)
	}
	if !revA.Installed || revB.Installed {
		t.Fatalf("expected reviewer@team-a installed=true and reviewer@team-b installed=false; got A=%v B=%v", revA.Installed, revB.Installed)
	}
	if revB.SourceType != "local" || revB.Source != "/srv/plugins/team-b/reviewer" {
		t.Fatalf("expected string source parsed as local on reviewer@team-b: %#v", revB)
	}
	if depL.SourceType != "git" || depL.Source != "https://example.test/legacy.git" {
		t.Fatalf("expected {type,url} source parsed on deploy@legacy: %#v", depL)
	}

	// 3. Marketplaces read-only (bundled) vs upgradeable (git) vs local.
	markets, notice, err := listCodexMarketplaces(context.Background(), fakeCodex, env)
	if err != nil || notice != "" {
		t.Fatalf("listCodexMarketplaces failed: err=%v notice=%q", err, notice)
	}
	if len(markets) != 3 {
		t.Fatalf("expected 3 marketplaces, got %d", len(markets))
	}
	mktByName := map[string]pluginMarketplaceItem{}
	for _, m := range markets {
		mktByName[m.Name] = m
	}
	if !mktByName["openai-bundled"].ReadOnly() || mktByName["openai-bundled"].Upgradeable() {
		t.Fatalf("bundled marketplace must be ReadOnly and not Upgradeable: %#v", mktByName["openai-bundled"])
	}
	if mktByName["team-a"].ReadOnly() || !mktByName["team-a"].Upgradeable() {
		t.Fatalf("git marketplace must be Upgradeable and not ReadOnly: %#v", mktByName["team-a"])
	}
	if mktByName["team-b"].ReadOnly() || mktByName["team-b"].Upgradeable() || mktByName["team-b"].SourceType != "local" {
		t.Fatalf("local marketplace must be local, not ReadOnly, not Upgradeable: %#v", mktByName["team-b"])
	}
}

func TestCodexPluginsCatalogPartial401EmptyAndErrorStates(t *testing.T) {
	env := profileClientEnvironment{
		Home:        t.TempDir(),
		Environment: []string{"HOME=" + t.TempDir()},
	}

	// 1. stderr 401 + valid stdout (local/Git marketplace) -> pluginCatalogPartial with parsed entries intact.
	partialBin := writeFakePluginCLI(t, `
echo "warning: remote marketplace returned HTTP 401 Unauthorized (please sign in)" >&2
cat <<'JSON'
{
  "installed": [],
  "available": [
    {
      "pluginId": "local-tool@harbor-fixture",
      "name": "local-tool",
      "marketplaceName": "harbor-fixture",
      "source": {"sourceType": "local", "source": "/tmp/harbor-fixture"}
    }
  ]
}
JSON
exit 0
`)
	partialRes, err := inspectCodexPluginsCatalog(context.Background(), partialBin, env)
	if err != nil {
		t.Fatalf("401 partial catalog must not return fatal error: %v", err)
	}
	if partialRes.State != pluginCatalogPartial {
		t.Fatalf("expected state=%q, got %q", pluginCatalogPartial, partialRes.State)
	}
	if partialRes.Notice != "Official remote catalog requires Codex sign-in; showing local/Git marketplaces" {
		t.Fatalf("unexpected partial notice: %q", partialRes.Notice)
	}
	if len(partialRes.Available) != 1 || partialRes.Available[0].ID != "local-tool@harbor-fixture" {
		t.Fatalf("parsed local items must stay intact on 401 partial: %#v", partialRes.Available)
	}

	// 2. Clean exit 0 and 0 items -> pluginCatalogEmpty.
	emptyBin := writeFakePluginCLI(t, `echo '{"installed":[],"available":[]}'`)
	emptyRes, err := inspectCodexPluginsCatalog(context.Background(), emptyBin, env)
	if err != nil {
		t.Fatalf("empty catalog unexpected error: %v", err)
	}
	if emptyRes.State != pluginCatalogEmpty {
		t.Fatalf("expected state=%q, got %q", pluginCatalogEmpty, emptyRes.State)
	}

	// 3. Invalid JSON -> pluginCatalogError (NEVER pluginCatalogEmpty!).
	invalidJSONBin := writeFakePluginCLI(t, `echo 'not-valid-json{'`)
	invalidRes, err := inspectCodexPluginsCatalog(context.Background(), invalidJSONBin, env)
	if err == nil {
		t.Fatalf("expected error on invalid JSON")
	}
	if invalidRes.State != pluginCatalogError {
		t.Fatalf("invalid JSON must return pluginCatalogError (never empty), got %q", invalidRes.State)
	}
	if invalidRes.Error == "" {
		t.Fatalf("expected non-empty Error diagnostic on invalid JSON")
	}

	// 4. Non-zero exit with empty stdout -> pluginCatalogError (NEVER pluginCatalogEmpty!).
	crashBin := writeFakePluginCLI(t, `echo "fatal: database locked" >&2; exit 1`)
	crashRes, err := inspectCodexPluginsCatalog(context.Background(), crashBin, env)
	if err == nil {
		t.Fatalf("expected error on CLI crash")
	}
	if crashRes.State != pluginCatalogError {
		t.Fatalf("CLI crash must return pluginCatalogError, got %q", crashRes.State)
	}
	if !strings.Contains(crashRes.Error, "database locked") {
		t.Fatalf("expected stderr diagnostic preserved, got %q", crashRes.Error)
	}
}

func TestCodexPluginActionsPolicyArguments(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "actions.log")
	fakeCodex := writeFakePluginCLI(t, `echo "$*" >> "`+logFile+`"; echo '{"ok":true}'`)
	env := profileClientEnvironment{
		Home:        t.TempDir(),
		Environment: []string{"HOME=" + t.TempDir()},
		Arguments: []string{
			"--no-daemon",
			"-c", `cli_auth_credentials_store="file"`,
			"-c", `mcp_oauth_credentials_store="file"`,
		},
	}

	cases := []struct {
		action string
		target string
		want   string
	}{
		{"add", "reviewer@harbor-fixture", `plugin add -c cli_auth_credentials_store="file" -c mcp_oauth_credentials_store="file" reviewer@harbor-fixture`},
		{"remove", "reviewer@harbor-fixture", `plugin remove -c cli_auth_credentials_store="file" -c mcp_oauth_credentials_store="file" reviewer@harbor-fixture`},
		{"marketplace-add", "https://example.test/team.git", `plugin marketplace add -c cli_auth_credentials_store="file" -c mcp_oauth_credentials_store="file" https://example.test/team.git`},
		{"marketplace-upgrade", "team", `plugin marketplace upgrade -c cli_auth_credentials_store="file" -c mcp_oauth_credentials_store="file" team`},
		{"marketplace-upgrade", "", `plugin marketplace upgrade -c cli_auth_credentials_store="file" -c mcp_oauth_credentials_store="file"`},
		{"marketplace-remove", "team", `plugin marketplace remove -c cli_auth_credentials_store="file" -c mcp_oauth_credentials_store="file" team`},
	}

	for _, tc := range cases {
		out, err := runCodexPluginAction(context.Background(), fakeCodex, env, tc.action, tc.target)
		if err != nil || out.ExitCode != 0 {
			t.Fatalf("action %q target %q failed: err=%v out=%#v", tc.action, tc.target, err, out)
		}
	}

	// Flag injection rejected.
	if _, err := runCodexPluginAction(context.Background(), fakeCodex, env, "add", "--evil"); err == nil {
		t.Fatalf("expected leading dash target to be rejected")
	}

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != len(cases) {
		t.Fatalf("recorded %d calls, want %d:\n%s", len(lines), len(cases), string(data))
	}
	for i, tc := range cases {
		if lines[i] != tc.want {
			t.Fatalf("call %d:\n got: %s\nwant: %s", i, lines[i], tc.want)
		}
		if strings.Contains(lines[i], "--no-daemon") {
			t.Fatalf("call %d leaked --no-daemon flag: %s", i, lines[i])
		}
	}
}

func TestCodexCrossProfilePluginSync(t *testing.T) {
	srcHome := t.TempDir()
	dstHome := t.TempDir()

	// Seed source Profile with sensitive auth.json & cache to verify ZERO credential/cache copy.
	if err := os.WriteFile(filepath.Join(srcHome, "auth.json"), []byte(`{"token":"SECRET_TOKEN_DO_NOT_COPY"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcHome, "plugins", "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcHome, "plugins", "cache", "blob"), []byte("cached"), 0600); err != nil {
		t.Fatal(err)
	}

	srcBinding := profileBinding{WorkspaceID: "ws", ProfileID: "src", Client: "codex", EnvironmentID: "env-src"}
	dstBinding := profileBinding{WorkspaceID: "ws", ProfileID: "dst", Client: "codex", EnvironmentID: "env-dst"}

	srcMarkets := []pluginMarketplaceItem{
		{Name: "openai-bundled", SourceType: "bundled", Source: "bundled", BuiltIn: true},
		{Name: "team-git", SourceType: "git", Source: "https://example.test/team.git"},
		{Name: "shared-local", SourceType: "local", Source: "/opt/local-market"},
	}
	dstMarkets := []pluginMarketplaceItem{
		{Name: "openai-bundled", SourceType: "bundled", Source: "bundled", BuiltIn: true},
		{Name: "shared-local", SourceType: "local", Source: "/opt/local-market"},
	}

	srcPlugins := []pluginEntry{
		{ID: "already@shared-local", Name: "already", Marketplace: "shared-local", Installed: true},
		{ID: "broken@team-git", Name: "broken", Marketplace: "team-git", Installed: true},
		{ID: "reviewer@team-git", Name: "reviewer", Marketplace: "team-git", Installed: true},
	}
	dstPlugins := []pluginEntry{
		{ID: "already@shared-local", Name: "already", Marketplace: "shared-local", Installed: true},
	}

	plan := buildCodexPluginSyncPlan(srcBinding, dstBinding, "Personal", "Work", srcPlugins, dstPlugins, srcMarkets, dstMarkets)
	if len(plan.SkippedBuiltIn) != 1 || plan.SkippedBuiltIn[0].Name != "openai-bundled" {
		t.Fatalf("expected bundled marketplace in SkippedBuiltIn, got %#v", plan.SkippedBuiltIn)
	}
	if len(plan.MarketplacesToAdd) != 1 || plan.MarketplacesToAdd[0].Source != "https://example.test/team.git" {
		t.Fatalf("expected only team-git in MarketplacesToAdd, got %#v", plan.MarketplacesToAdd)
	}
	if len(plan.AlreadyInstalled) != 1 || plan.AlreadyInstalled[0].ID != "already@shared-local" {
		t.Fatalf("expected already@shared-local in AlreadyInstalled, got %#v", plan.AlreadyInstalled)
	}
	if len(plan.PluginsToInstall) != 2 || plan.PluginsToInstall[0].ID != "broken@team-git" || plan.PluginsToInstall[1].ID != "reviewer@team-git" {
		t.Fatalf("unexpected PluginsToInstall: %#v", plan.PluginsToInstall)
	}

	// Fake codex logs every invocation + CODEX_HOME, fails on broken@team-git, succeeds on marketplace-add and reviewer@team-git.
	logFile := filepath.Join(t.TempDir(), "sync-calls.log")
	fakeCodex := writeFakePluginCLI(t, `
echo "CODEX_HOME=$CODEX_HOME ARGS=$*" >> "`+logFile+`"
for arg in "$@"; do
  if [ "$arg" = "broken@team-git" ]; then
    echo "plugin broken@team-git not compatible" >&2
    exit 1
  fi
done
exit 0
`)

	targetEnv := profileClientEnvironment{
		Binding:     dstBinding,
		ProfileName: "Work",
		Kind:        profileIsolated,
		Home:        dstHome,
		Environment: []string{"HOME=" + t.TempDir(), "CODEX_HOME=" + dstHome},
		Arguments:   []string{"--no-daemon", "-c", `cli_auth_credentials_store="file"`},
	}

	res := executeCodexPluginSync(context.Background(), fakeCodex, targetEnv, plan)
	if res.Succeeded != 2 || res.Failed != 1 || res.Skipped != 1 {
		t.Fatalf("unexpected sync counts: succeeded=%d failed=%d skipped=%d outcomes=%#v", res.Succeeded, res.Failed, res.Skipped, res.Outcomes)
	}

	// Verify exact invocation order: marketplace add MUST run strictly before plugin adds,
	// and failing broken@team-git must NOT abort reviewer@team-git.
	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
	wantCalls := []string{
		`CODEX_HOME=` + dstHome + ` ARGS=plugin marketplace add -c cli_auth_credentials_store="file" https://example.test/team.git`,
		`CODEX_HOME=` + dstHome + ` ARGS=plugin add -c cli_auth_credentials_store="file" broken@team-git`,
		`CODEX_HOME=` + dstHome + ` ARGS=plugin add -c cli_auth_credentials_store="file" reviewer@team-git`,
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("sync invocation order mismatch:\n got: %#v\nwant: %#v", calls, wantCalls)
	}

	// Verify zero credential/cache/symlink copy into dstHome.
	if _, err := os.Lstat(filepath.Join(dstHome, "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("auth.json must NEVER be copied to target profile home")
	}
	if _, err := os.Lstat(filepath.Join(dstHome, "plugins", "cache")); !os.IsNotExist(err) {
		t.Fatalf("plugins/cache must NEVER be copied to target profile home")
	}
	entries, err := os.ReadDir(dstHome)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			t.Fatalf("unexpected symlink created in target profile home: %s", entry.Name())
		}
	}
}

func TestCodex0172RealPluginJSONAndCacheFallback(t *testing.T) {
	root := t.TempDir()
	marketplaceDir := filepath.Join(root, "marketplace")
	pluginDir := makeFixturePluginDir(t, marketplaceDir, "harbor-reviewer", filepath.Join(".codex-plugin", "plugin.json"), `{
		"name": "harbor-reviewer",
		"version": "1.0.0",
		"description": "Real codex 0.172.0 local plugin"
	}`)
	if err := os.MkdirAll(filepath.Join(pluginDir, "skills", "diff-check"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "skills", "diff-check", "SKILL.md"), []byte("---\nname: diff-check\ndescription: Checks diffs\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Also seed $CODEX_HOME/plugins/cache/<marketplace>/<pluginName>/<version>
	// with two versions (0.9.0 and 0.10.0) to test versioned cache fallback,
	// plus a direct-manifest cached plugin.
	codexHome := filepath.Join(root, "codex-home")
	v09 := makeFixturePluginDir(t, filepath.Join(codexHome, "plugins", "cache", "team-git", "cached-tool"), "0.9.0", filepath.Join(".codex-plugin", "plugin.json"), `{"name":"cached-tool","version":"0.9.0"}`)
	if err := os.MkdirAll(filepath.Join(v09, "skills", "old-skill"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v09, "skills", "old-skill", "SKILL.md"), []byte("---\nname: old-skill\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v10 := makeFixturePluginDir(t, filepath.Join(codexHome, "plugins", "cache", "team-git", "cached-tool"), "0.10.0", filepath.Join(".codex-plugin", "plugin.json"), `{"name":"cached-tool","version":"0.10.0"}`)
	if err := os.MkdirAll(filepath.Join(v10, "skills", "latest-skill"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v10, "skills", "latest-skill", "SKILL.md"), []byte("---\nname: latest-skill\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	directCache := makeFixturePluginDir(t, filepath.Join(codexHome, "plugins", "cache", "team-git"), "direct-cached", "plugin.json", `{"name":"direct-cached","version":"1.0.0"}`)
	if err := os.MkdirAll(filepath.Join(directCache, "rules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directCache, "rules", "GUIDE.md"), []byte("# Guide\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Exact real codex 0.172.0 `codex plugin list --json` payload shape:
	// no top-level `path`, `"source": {"source": "local", "path": "..."}`,
	// `"marketplaceSource": {"sourceType": "local", "source": "..."}`.
	fakeCodex := writeFakePluginCLI(t, `cat <<'JSON'
{
  "installed": [
    {
      "pluginId": "harbor-reviewer@harbor-local",
      "name": "harbor-reviewer",
      "marketplaceName": "harbor-local",
      "description": "Real codex 0.172.0 local plugin",
      "source": { "source": "local", "path": "`+pluginDir+`" },
      "marketplaceSource": { "sourceType": "local", "source": "`+marketplaceDir+`" },
      "enabled": true
    },
    {
      "pluginId": "cached-tool@team-git",
      "name": "cached-tool",
      "marketplaceName": "team-git",
      "source": { "source": "git", "url": "https://example.test/team-git.git" },
      "marketplaceSource": { "sourceType": "git", "source": "https://example.test/team-git.git" },
      "enabled": true
    },
    {
      "pluginId": "direct-cached@team-git",
      "name": "direct-cached",
      "marketplaceName": "team-git",
      "source": { "source": "git", "url": "https://example.test/team-git.git" },
      "enabled": true
    }
  ]
}
JSON
`)

	env := profileClientEnvironment{
		Binding:     profileBinding{WorkspaceID: "ws1", ProfileID: "prof1", Client: "codex", EnvironmentID: "env1"},
		ProfileName: "Work",
		Kind:        profileIsolated,
		Home:        codexHome,
		Environment: []string{"HOME=" + root, "CODEX_HOME=" + codexHome},
	}

	snap, err := inspectCodexPluginsInstalled(context.Background(), fakeCodex, env)
	if err != nil {
		t.Fatalf("inspectCodexPluginsInstalled failed: %v", err)
	}
	if len(snap.Plugins) != 3 {
		t.Fatalf("expected 3 installed plugins, got %d: %#v", len(snap.Plugins), snap.Plugins)
	}

	byID := map[string]pluginEntry{}
	for _, p := range snap.Plugins {
		byID[p.ID] = p
	}

	// 1. Real codex 0.172.0 local plugin: SourceType=="local", Source==pluginDir, InstallPath==pluginDir, Bundle.Skills populated.
	localPlug := byID["harbor-reviewer@harbor-local"]
	if localPlug.SourceType != "local" {
		t.Fatalf("localPlug.SourceType = %q, want local", localPlug.SourceType)
	}
	if localPlug.Source != pluginDir {
		t.Fatalf("localPlug.Source = %q, want %q", localPlug.Source, pluginDir)
	}
	if localPlug.InstallPath != pluginDir {
		t.Fatalf("localPlug.InstallPath = %q, want %q", localPlug.InstallPath, pluginDir)
	}
	if localPlug.Bundle == nil || !reflect.DeepEqual(localPlug.Bundle.Skills, []string{"diff-check"}) {
		t.Fatalf("localPlug.Bundle.Skills = %#v, want [diff-check]", localPlug.Bundle)
	}

	// 2. Non-local plugin resolved from $CODEX_HOME/plugins/cache/<marketplace>/<name>/<latest-version>.
	cachedPlug := byID["cached-tool@team-git"]
	if cachedPlug.SourceType != "git" || cachedPlug.Source != "https://example.test/team-git.git" {
		t.Fatalf("cachedPlug source mismatch: type=%q src=%q", cachedPlug.SourceType, cachedPlug.Source)
	}
	if cachedPlug.InstallPath != v10 {
		t.Fatalf("cachedPlug.InstallPath = %q, want latest version %q", cachedPlug.InstallPath, v10)
	}
	if cachedPlug.Bundle == nil || !reflect.DeepEqual(cachedPlug.Bundle.Skills, []string{"latest-skill"}) {
		t.Fatalf("cachedPlug.Bundle.Skills = %#v, want [latest-skill]", cachedPlug.Bundle)
	}

	// 3. Direct-manifest cached plugin under $CODEX_HOME/plugins/cache/<marketplace>/<name>.
	directPlug := byID["direct-cached@team-git"]
	if directPlug.InstallPath != directCache {
		t.Fatalf("directPlug.InstallPath = %q, want %q", directPlug.InstallPath, directCache)
	}
	if directPlug.Bundle == nil || !reflect.DeepEqual(directPlug.Bundle.Rules, []string{"GUIDE.md"}) {
		t.Fatalf("directPlug.Bundle.Rules = %#v, want [GUIDE.md]", directPlug.Bundle)
	}

	// 4. Backward compatibility checks on parseCodexPolymorphicSource.
	cases := []struct {
		raw      string
		wantType string
		wantLoc  string
	}{
		{`{"source":"local","path":"/abs/p"}`, "local", "/abs/p"},
		{`{"source":"git","url":"https://example.test/r.git"}`, "git", "https://example.test/r.git"},
		{`{"source":"remote","url":"https://example.test/remote"}`, "remote", "https://example.test/remote"},
		{`{"sourceType":"local","source":"/abs/marketplace"}`, "local", "/abs/marketplace"},
		{`{"sourceType":"bundled","source":"bundled"}`, "bundled", "bundled"},
		{`"/abs/plain/path"`, "local", "/abs/plain/path"},
	}
	for _, tc := range cases {
		gotType, gotLoc := parseCodexPolymorphicSource(json.RawMessage(tc.raw))
		if gotType != tc.wantType || gotLoc != tc.wantLoc {
			t.Fatalf("parseCodexPolymorphicSource(%s) = (%q, %q), want (%q, %q)", tc.raw, gotType, gotLoc, tc.wantType, tc.wantLoc)
		}
	}
}

func TestInspectCodexPluginsFallsBackToCachedProfilePluginsOnCLIFailure(t *testing.T) {
	root := t.TempDir()
	codexHome := filepath.Join(root, "codex")
	plugDir := filepath.Join(codexHome, "plugins", "cache", "openai-curated-remote", "mattpocock-skills", "1.2.3")
	if err := os.MkdirAll(filepath.Join(plugDir, ".codex-plugin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(plugDir, "skills", "code-review"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, ".codex-plugin", "plugin.json"), []byte(`{"name":"mattpocock-skills","version":"1.2.3","description":"Curated skills"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "skills", "code-review", "SKILL.md"), []byte("---\nname: code-review\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fakeCodex := filepath.Join(root, "fake-codex")
	if err := os.WriteFile(fakeCodex, []byte("#!/bin/sh\necho 'timed out' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}

	env := profileClientEnvironment{Home: codexHome, Environment: []string{"CODEX_HOME=" + codexHome}}
	snap, err := inspectCodexPluginsInstalled(context.Background(), fakeCodex, env)
	if err != nil {
		t.Fatalf("expected cached plugin fallback instead of error: %v", err)
	}
	if len(snap.Plugins) != 1 || snap.Plugins[0].ID != "mattpocock-skills@openai-curated-remote" {
		t.Fatalf("unexpected fallback plugins: %+v", snap.Plugins)
	}
	if snap.Plugins[0].Bundle == nil || !reflect.DeepEqual(snap.Plugins[0].Bundle.Skills, []string{"code-review"}) {
		t.Fatalf("expected bundle skills [code-review], got %+v", snap.Plugins[0].Bundle)
	}
	if len(snap.Warnings) == 0 {
		t.Fatal("expected non-blocking fallback warning")
	}
}
