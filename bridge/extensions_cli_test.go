package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func extTestRealTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}

func setupIsolatedExtTestEnv(t *testing.T) (userHome, stateRoot, agyDir, projectDir string) {
	t.Helper()
	base := extTestRealTempDir(t)
	userHome = filepath.Join(base, "home")
	stateRoot = filepath.Join(base, "state")
	agyDir = filepath.Join(userHome, ".gemini", "config")
	projectDir = filepath.Join(base, "project")
	for _, d := range []string{userHome, stateRoot, agyDir, projectDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	t.Setenv("HOME", userHome)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", agyDir)
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)
	t.Setenv("CODEX_HOME", "")
	_ = os.Unsetenv("CODEX_HOME")
	t.Setenv("CODEX_SQLITE_HOME", "")
	_ = os.Unsetenv("CODEX_SQLITE_HOME")
	t.Setenv("AGENT_HARBOR_HERDR_BIN", "")
	_ = os.Unsetenv("AGENT_HARBOR_HERDR_BIN")
	t.Setenv("HERDR_BIN_PATH", "")
	_ = os.Unsetenv("HERDR_BIN_PATH")
	return userHome, stateRoot, agyDir, projectDir
}

func writeTestSkillDir(t *testing.T, root, dirName, skillName, desc string) string {
	t.Helper()
	dir := filepath.Join(root, dirName)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	content := "---\nname: " + skillName + "\ndescription: " + desc + "\n---\n\n# " + skillName + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	return dir
}

func TestSkillCommandBackwardCompatAndSync(t *testing.T) {
	setupIsolatedExtTestEnv(t)

	// 1. No args -> prints embedded main SKILL.md verbatim.
	var stdout, stderr bytes.Buffer
	if err := runSkillCommandWithIO(nil, &stdout, &stderr); err != nil {
		t.Fatalf("ah skill failed: %v", err)
	}
	if stdout.String() != harborAgentSkill {
		t.Fatalf("ah skill output did not match embedded harborAgentSkill")
	}

	// 2. ah skill sync --dir <root> --json
	targetRoot := filepath.Join(extTestRealTempDir(t), "custom-skills")
	stdout.Reset()
	stderr.Reset()
	if err := runSkillCommandWithIO([]string{"sync", "--dir", targetRoot, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ah skill sync --dir --json failed: %v (stderr: %s)", err, stderr.String())
	}
	var res bundledSkillSyncResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("invalid JSON from ah skill sync: %v\noutput:\n%s", err, stdout.String())
	}
	wantDir := filepath.Join(targetRoot, bundledSkillName)
	if res.TargetDir != wantDir {
		t.Fatalf("TargetDir = %q, want %q", res.TargetDir, wantDir)
	}
	if res.Status != "installed" {
		t.Fatalf("Status = %q, want installed", res.Status)
	}
	if len(res.Files) < 2 {
		t.Fatalf("expected SKILL.md + references in synced files, got %v", res.Files)
	}
	if _, err := os.Stat(filepath.Join(wantDir, "SKILL.md")); err != nil {
		t.Fatalf("expected synced SKILL.md on disk: %v", err)
	}

	// 3. Re-sync reports up_to_date.
	stdout.Reset()
	if err := runSkillCommandWithIO([]string{"sync", "--dir", targetRoot, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("second ah skill sync failed: %v", err)
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatalf("invalid JSON on second sync: %v", err)
	}
	if res.Status != bundledSkillUpToDate {
		t.Fatalf("second sync Status = %q, want %q", res.Status, bundledSkillUpToDate)
	}
}

func TestExtensionsCLISharedStatusAndListsAndRedaction(t *testing.T) {
	userHome, stateRoot, agyDir, projectDir := setupIsolatedExtTestEnv(t)
	ctx := context.Background()
	svc := harborService{}

	// Seed a shared skill and a project skill.
	writeTestSkillDir(t, filepath.Join(userHome, ".agents", "skills"), "alpha-skill", "alpha-skill", "Alpha shared skill")
	writeTestSkillDir(t, filepath.Join(projectDir, ".agents", "skills"), "proj-skill", "proj-skill", "Project local skill")

	// Seed an AGY client hook and a workspace hook.
	agyHooks := `{
  "LintGuard": {
    "enabled": true,
    "PreToolUse": [
      {"matcher": "run_command", "hooks": [{"type": "command", "command": "true"}]}
    ]
  }
}`
	if err := os.WriteFile(filepath.Join(agyDir, "hooks.json"), []byte(agyHooks), 0600); err != nil {
		t.Fatalf("write hooks.json: %v", err)
	}
	if err := upsertWorkspaceHook(stateRoot, newDefaultWorkspaceEventHook("ws-notify", "Notify script", "echo done")); err != nil {
		t.Fatalf("upsertWorkspaceHook: %v", err)
	}

	// Seed an AGY MCP server with a secret inline env value and a Codex project MCP server with a secret.
	const agySecret = "sk-agy-super-secret-value-987654321"
	const codexSecret = "ghp_codex_super_secret_token_123456789"
	agyMCP := `{
  "mcpServers": {
    "github-agy": {
      "command": "/bin/sh",
      "args": ["-c", "echo hi"],
      "env": {
        "GITHUB_TOKEN": "` + agySecret + `"
      }
    }
  }
}`
	if err := os.WriteFile(filepath.Join(agyDir, "mcp_config.json"), []byte(agyMCP), 0600); err != nil {
		t.Fatalf("write mcp_config.json: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(projectDir, ".codex"), 0755); err != nil {
		t.Fatalf("mkdir .codex: %v", err)
	}
	codexProjTOML := `[mcp_servers.repo_tools]
command = "/bin/sh"
args = ["-c", "echo ok"]
enabled = true

[mcp_servers.repo_tools.env]
API_SECRET = "` + codexSecret + `"
`
	if err := os.WriteFile(filepath.Join(projectDir, ".codex", "config.toml"), []byte(codexProjTOML), 0600); err != nil {
		t.Fatalf("write project config.toml: %v", err)
	}

	// Seed a project-local plugin in .agents/plugins/demo-plug.
	plugDir := filepath.Join(projectDir, ".agents", "plugins", "demo-plug")
	if err := os.MkdirAll(filepath.Join(plugDir, "skills", "plug-skill"), 0755); err != nil {
		t.Fatalf("mkdir plugin skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(`{"name":"demo-plug","description":"Demo bundle","version":"1.0.0"}`), 0644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "skills", "plug-skill", "SKILL.md"), []byte("---\nname: plug-skill\n---\n"), 0644); err != nil {
		t.Fatalf("write plug SKILL.md: %v", err)
	}

	// 1. ah ext status --env shared --project <proj> --json
	var stdout, stderr bytes.Buffer
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"status", "--env", "shared", "--project", projectDir, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext status --json failed: %v (stderr: %s)", err, stderr.String())
	}
	var statusSummary extensionStatusSummary
	if err := json.Unmarshal(stdout.Bytes(), &statusSummary); err != nil {
		t.Fatalf("invalid status JSON: %v\n%s", err, stdout.String())
	}
	if statusSummary.Scope.EnvKind != extEnvShared {
		t.Fatalf("status scope EnvKind = %q, want shared", statusSummary.Scope.EnvKind)
	}
	if statusSummary.SkillCount != 3 { // built-in + alpha-skill + proj-skill
		t.Fatalf("SkillCount = %d, want 3", statusSummary.SkillCount)
	}
	if statusSummary.HookCount != 2 { // LintGuard + ws-notify
		t.Fatalf("HookCount = %d, want 2", statusSummary.HookCount)
	}
	if statusSummary.MCPCount != 2 { // github-agy + repo_tools
		t.Fatalf("MCPCount = %d, want 2", statusSummary.MCPCount)
	}
	if statusSummary.PluginCount != 1 { // demo-plug
		t.Fatalf("PluginCount = %d, want 1", statusSummary.PluginCount)
	}

	// Also check human-readable table for status.
	stdout.Reset()
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"status", "--env", "shared", "--project", projectDir}, &stdout, &stderr); err != nil {
		t.Fatalf("ext status text failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "Shared (~/.agents)") || !strings.Contains(stdout.String(), "System Bridges:") {
		t.Fatalf("unexpected ext status table:\n%s", stdout.String())
	}

	// 2. ah ext list skills --env shared --project <proj> --json
	stdout.Reset()
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "skills", "--env", "shared", "--project", projectDir, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list skills failed: %v", err)
	}
	var skillsSnap skillSnapshot
	if err := json.Unmarshal(stdout.Bytes(), &skillsSnap); err != nil {
		t.Fatalf("invalid skills JSON: %v", err)
	}
	if len(skillsSnap.Skills) != 3 {
		t.Fatalf("len(skills) = %d, want 3", len(skillsSnap.Skills))
	}

	// 3. ah ext list hooks --env shared --json (test flags before category too!)
	stdout.Reset()
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "--env", "shared", "--json", "hooks"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list hooks failed: %v", err)
	}
	var hooksSnap hooksSnapshot
	if err := json.Unmarshal(stdout.Bytes(), &hooksSnap); err != nil {
		t.Fatalf("invalid hooks JSON: %v", err)
	}
	if len(hooksSnap.ClientHooks) != 1 || len(hooksSnap.WorkspaceHooks) != 1 {
		t.Fatalf("got %d client hooks, %d workspace hooks; want 1, 1", len(hooksSnap.ClientHooks), len(hooksSnap.WorkspaceHooks))
	}

	// 4. ah ext list mcp --env shared --project <proj> --json -> MUST redact secrets!
	stdout.Reset()
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "mcp", "--env", "shared", "--project", projectDir, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list mcp --json failed: %v", err)
	}
	rawMCPJSON := stdout.String()
	if strings.Contains(rawMCPJSON, agySecret) || strings.Contains(rawMCPJSON, codexSecret) {
		t.Fatalf("MCP CLI JSON leaked plaintext secret!\n%s", rawMCPJSON)
	}
	var mcpSnap mcpSnapshot
	if err := json.Unmarshal(stdout.Bytes(), &mcpSnap); err != nil {
		t.Fatalf("invalid mcp JSON: %v", err)
	}
	if len(mcpSnap.Servers) != 2 {
		t.Fatalf("len(mcp servers) = %d, want 2", len(mcpSnap.Servers))
	}
	foundMasked := 0
	for _, srv := range mcpSnap.Servers {
		for _, ek := range srv.EnvKeys {
			if ek.Inline && ek.IsSet && ek.Masked == mcpSecretMask {
				foundMasked++
			}
		}
	}
	if foundMasked != 2 {
		t.Fatalf("expected 2 masked inline env keys, got %d (%+v)", foundMasked, mcpSnap.Servers)
	}

	// Also verify text table redacts secrets.
	stdout.Reset()
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "mcp", "--env", "shared", "--project", projectDir}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list mcp text failed: %v", err)
	}
	if strings.Contains(stdout.String(), agySecret) || strings.Contains(stdout.String(), codexSecret) {
		t.Fatalf("MCP CLI text table leaked plaintext secret!\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "GITHUB_TOKEN="+mcpSecretMask) {
		t.Fatalf("expected masked GITHUB_TOKEN in text table:\n%s", stdout.String())
	}

	// 5. ah ext list plugins --env shared --project <proj> --json
	stdout.Reset()
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "plugins", "--env", "shared", "--project", projectDir, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list plugins failed: %v", err)
	}
	var pluginsSnap pluginsSnapshot
	if err := json.Unmarshal(stdout.Bytes(), &pluginsSnap); err != nil {
		t.Fatalf("invalid plugins JSON: %v", err)
	}
	if len(pluginsSnap.Plugins) != 1 || pluginsSnap.Plugins[0].Name != "demo-plug" {
		t.Fatalf("unexpected plugins snapshot: %+v", pluginsSnap.Plugins)
	}
	if pluginsSnap.Plugins[0].Bundle == nil || len(pluginsSnap.Plugins[0].Bundle.Skills) != 1 {
		t.Fatalf("expected bundle skills breakdown on demo-plug, got %+v", pluginsSnap.Plugins[0].Bundle)
	}
}

func TestExtensionsCLIErrorHandlingAndHelp(t *testing.T) {
	setupIsolatedExtTestEnv(t)
	ctx := context.Background()
	svc := harborService{}

	var stdout, stderr bytes.Buffer
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"--help"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext --help failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "ah ext status") || !strings.Contains(stdout.String(), "ah ext list") {
		t.Fatalf("unexpected help output:\n%s", stdout.String())
	}

	errorCases := []struct {
		name string
		args []string
		want string
	}{
		{"no args", nil, "Usage:"},
		{"unknown subcommand", []string{"bogus"}, "unknown ext subcommand"},
		{"list missing category", []string{"list"}, "expected category"},
		{"list invalid category", []string{"list", "unknown"}, "unsupported ext list category"},
		{"invalid env", []string{"status", "--env", "unknown-env"}, "invalid --env"},
		{"bare codex env", []string{"status", "--env", "codex"}, "invalid --env"},
		{"empty codex profile", []string{"status", "--env", "codex:"}, "requires a Profile ID or name"},
		{"missing codex profile", []string{"status", "--env", "codex:does-not-exist"}, "not found"},
		{"invalid project dir", []string{"status", "--project", "/nonexistent-harbor-dir-xyz"}, "invalid --project"},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			stdout.Reset()
			stderr.Reset()
			err := runExtensionsCommandWithIO(ctx, svc, svc, tc.args, &stdout, &stderr)
			if err == nil {
				t.Fatalf("expected error for args %v, got nil", tc.args)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestHarborServiceExtensionsV2AcrossScopes(t *testing.T) {
	userHome, _, agyDir, projectDir := setupIsolatedExtTestEnv(t)
	ctx := context.Background()
	svc := harborService{}

	// Create an isolated Codex Profile.
	codexProf, err := svc.CreateProfile(profileCreateRequest{Name: "Work", Kind: profileIsolated})
	if err != nil {
		t.Fatalf("CreateProfile failed: %v", err)
	}
	codexBinding, err := bindingOf(codexProf, "codex")
	if err != nil {
		t.Fatalf("bindingOf codex failed: %v", err)
	}

	codexScope := extensionScope{EnvKind: extEnvCodex, Binding: &codexBinding, ProjectDir: projectDir}
	agyScope := extensionScope{EnvKind: extEnvAGY, ProjectDir: projectDir}
	sharedScope := extensionScope{EnvKind: extEnvShared, ProjectDir: projectDir}

	// 1. ExtensionScopes lists Shared + Codex Profile + AGY (since agyDir exists).
	scopes, err := svc.ExtensionScopes(ctx)
	if err != nil {
		t.Fatalf("ExtensionScopes failed: %v", err)
	}
	hasShared, hasCodex, hasAGY := false, false, false
	for _, sc := range scopes {
		switch sc.EnvKind {
		case extEnvShared:
			hasShared = true
		case extEnvCodex:
			if sc.Binding != nil && sc.Binding.ProfileID == codexProf.ID {
				hasCodex = true
			}
		case extEnvAGY:
			hasAGY = true
		}
	}
	if !hasShared || !hasCodex || !hasAGY {
		t.Fatalf("expected shared, codex, and agy scopes; got %+v", scopes)
	}

	// Verify CLI resolves --env codex:Work (by name) and --env codex:<id> (by ID).
	var stdout, stderr bytes.Buffer
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "skills", "--env", "codex:Work", "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list skills --env codex:Work failed: %v", err)
	}
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "skills", "--env", "codex:" + codexProf.ID, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list skills --env codex:<id> failed: %v", err)
	}

	// 2. Skills: InstallSkillV2 (local source), InspectSkillsV2 on Shared/Codex/AGY, ToggleSkillV2, ShareSkillV2, RemoveSkillV2.
	localSrc := writeTestSkillDir(t, extTestRealTempDir(t), "local-demo", "local-demo", "Local install test")
	installRes, err := svc.InstallSkillV2(ctx, sharedScope, localSrc, skillInstallSharedGlobal)
	if err != nil {
		t.Fatalf("InstallSkillV2 failed: %v", err)
	}
	if installRes.Name != "local-demo" {
		t.Fatalf("installRes.Name = %q, want local-demo", installRes.Name)
	}

	// InspectSkillsV2 works on AGY and Codex without error.
	agySkills, err := svc.InspectSkillsV2(ctx, agyScope)
	if err != nil {
		t.Fatalf("InspectSkillsV2(AGY) failed: %v", err)
	}
	codexSkills, err := svc.InspectSkillsV2(ctx, codexScope)
	if err != nil {
		t.Fatalf("InspectSkillsV2(Codex) failed: %v", err)
	}
	var demoEntry skillEntry
	for _, s := range codexSkills.Skills {
		if s.Name == "local-demo" {
			demoEntry = s
			break
		}
	}
	if demoEntry.Path == "" {
		t.Fatalf("local-demo not discovered in Codex scope: %+v", codexSkills.Skills)
	}

	// ToggleSkillV2 disables local-demo in Codex isolated Profile (with fallback TOML + validateProfilePolicy).
	if err := svc.ToggleSkillV2(ctx, codexScope, demoEntry, false); err != nil {
		t.Fatalf("ToggleSkillV2(Codex, false) failed: %v", err)
	}
	codexSkillsAfter, err := svc.InspectSkillsV2(ctx, codexScope)
	if err != nil {
		t.Fatalf("InspectSkillsV2(Codex) after toggle failed: %v", err)
	}
	for _, s := range codexSkillsAfter.Skills {
		if s.Name == "local-demo" && s.Enabled {
			t.Fatalf("expected local-demo to be disabled in Codex Profile after toggle")
		}
	}

	// ToggleSkillV2 on AGY auto-discovered shared skill returns honest error.
	if err := svc.ToggleSkillV2(ctx, agyScope, demoEntry, false); err == nil || !strings.Contains(err.Error(), "auto-discovers") {
		t.Fatalf("expected honest auto-discover error on AGY toggle, got %v", err)
	}

	// AGY symlink toggle works when ~/.gemini/config/skills/<name> symlinks into ~/.agents/skills.
	agyLink := filepath.Join(agyDir, "skills", "local-demo")
	if err := os.MkdirAll(filepath.Dir(agyLink), 0755); err != nil {
		t.Fatalf("mkdir agy skills: %v", err)
	}
	if err := os.Symlink(demoEntry.CanonicalDir, agyLink); err != nil {
		t.Fatalf("symlink agy skill: %v", err)
	}
	if err := svc.ToggleSkillV2(ctx, agyScope, demoEntry, false); err != nil {
		t.Fatalf("ToggleSkillV2(AGY symlink, false) failed: %v", err)
	}
	if _, err := os.Lstat(agyLink); !os.IsNotExist(err) {
		t.Fatalf("expected AGY symlink to be removed")
	}
	if err := svc.ToggleSkillV2(ctx, agyScope, demoEntry, true); err != nil {
		t.Fatalf("ToggleSkillV2(AGY symlink, true) failed: %v", err)
	}
	if _, err := os.Lstat(agyLink); err != nil {
		t.Fatalf("expected AGY symlink to be recreated: %v", err)
	}

	// ShareSkillV2 shares an AGY-only skill to ~/.agents/skills.
	agyOnlyDir := writeTestSkillDir(t, filepath.Join(agyDir, "skills"), "agy-only", "agy-only", "AGY only skill")
	if err := svc.ShareSkillV2(ctx, agyScope, skillEntry{Dir: agyOnlyDir, CanonicalDir: agyOnlyDir}); err != nil {
		t.Fatalf("ShareSkillV2 failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".agents", "skills", "agy-only")); err != nil {
		t.Fatalf("expected shared symlink in ~/.agents/skills/agy-only: %v", err)
	}

	// SearchSkillsCatalog works across Shared, Codex, and AGY scopes.
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"skills":[{"id":"acme/skills/local-demo","source":"acme/skills","skillId":"local-demo","name":"local-demo","installs":42}]}`))
	}))
	defer apiSrv.Close()
	t.Setenv("AGENT_HARBOR_SKILLS_API_URL", apiSrv.URL)

	for _, sc := range []extensionScope{sharedScope, codexScope, agyScope} {
		results, err := svc.SearchSkillsCatalog(ctx, sc, "demo")
		if err != nil {
			t.Fatalf("SearchSkillsCatalog(%s) failed: %v", sc.EnvKind, err)
		}
		if len(results) != 1 || !results[0].Installed {
			t.Fatalf("SearchSkillsCatalog(%s) = %+v, want 1 installed item", sc.EnvKind, results)
		}
	}

	// SyncBundledSkill into project.
	syncRes, err := svc.SyncBundledSkill(ctx, sharedScope, "project")
	if err != nil {
		t.Fatalf("SyncBundledSkill(project) failed: %v", err)
	}
	if syncRes.Status != "installed" {
		t.Fatalf("SyncBundledSkill status = %q, want installed", syncRes.Status)
	}

	// RemoveSkillV2 removes local-demo.
	if err := svc.RemoveSkillV2(ctx, agyScope, demoEntry); err != nil {
		t.Fatalf("RemoveSkillV2 failed: %v", err)
	}
	_ = agySkills

	// 3. Hooks: InstallHookTemplateV2, InspectHooksV2, ToggleClientHookV2, DryRunClientHookV2, RemoveClientHookV2, Workspace hooks CRUD + TestWorkspaceHookV2.
	agyTemplates := hookTemplatesForClient(agyClient)
	if err := svc.InstallHookTemplateV2(ctx, agyScope, agyTemplates[0], false); err != nil {
		t.Fatalf("InstallHookTemplateV2(AGY) failed: %v", err)
	}
	hooksSnap, err := svc.InspectHooksV2(ctx, agyScope)
	if err != nil {
		t.Fatalf("InspectHooksV2(AGY) failed: %v", err)
	}
	if len(hooksSnap.ClientHooks) != 1 {
		t.Fatalf("expected 1 AGY client hook, got %d", len(hooksSnap.ClientHooks))
	}
	hookItem := hooksSnap.ClientHooks[0]
	dryRes, err := svc.DryRunClientHookV2(ctx, agyScope, hookItem)
	if err != nil {
		t.Fatalf("DryRunClientHookV2 failed: %v", err)
	}
	if dryRes.ExitCode != 0 || !dryRes.ValidJSON {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	if err := svc.ToggleClientHookV2(ctx, agyScope, hookItem, false); err != nil {
		t.Fatalf("ToggleClientHookV2 failed: %v", err)
	}
	if err := svc.RemoveClientHookV2(ctx, agyScope, hookItem); err != nil {
		t.Fatalf("RemoveClientHookV2 failed: %v", err)
	}

	wsHook := newDefaultWorkspaceEventHook("test-ws", "Test WS Hook", "cat >/dev/null; echo hello-ws")
	if err := svc.UpsertWorkspaceHookV2(ctx, wsHook); err != nil {
		t.Fatalf("UpsertWorkspaceHookV2 failed: %v", err)
	}
	wsRun, err := svc.TestWorkspaceHookV2(ctx, wsHook)
	if err != nil {
		t.Fatalf("TestWorkspaceHookV2 failed: %v", err)
	}
	if wsRun.ExitCode != 0 || strings.TrimSpace(wsRun.Stdout) != "hello-ws" {
		t.Fatalf("unexpected workspace hook run result: %+v", wsRun)
	}
	if err := svc.ToggleWorkspaceHookV2(ctx, "test-ws", false); err != nil {
		t.Fatalf("ToggleWorkspaceHookV2 failed: %v", err)
	}
	if err := svc.RemoveWorkspaceHookV2(ctx, "test-ws"); err != nil {
		t.Fatalf("RemoveWorkspaceHookV2 failed: %v", err)
	}

	// 4. MCP: AddMCPV2, InspectMCPV2, ToggleMCPV2, ProbeMCPV2 (HTTP mock), PlanMCPCopyV2 + ExecuteMCPCopyV2 (secrets stripped!), RemoveMCPV2.
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","serverInfo":{"name":"mock-mcp","version":"1.0"}}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"search_docs"}]}}`))
		}
	}))
	defer mcpSrv.Close()

	if err := svc.AddMCPV2(ctx, agyScope, mcpAddRequest{
		Name:      "docs-http",
		Transport: mcpTransportHTTP,
		URL:       mcpSrv.URL,
		Env:       map[string]string{"DOCS_API_KEY": "secret-do-not-copy-123"},
	}); err != nil {
		t.Fatalf("AddMCPV2(AGY) failed: %v", err)
	}
	agyMCP, err := svc.InspectMCPV2(ctx, agyScope)
	if err != nil {
		t.Fatalf("InspectMCPV2(AGY) failed: %v", err)
	}
	if len(agyMCP.Servers) != 1 {
		t.Fatalf("expected 1 AGY MCP server, got %d", len(agyMCP.Servers))
	}
	probeRes, err := svc.ProbeMCPV2(ctx, agyScope, agyMCP.Servers[0])
	if err != nil {
		t.Fatalf("ProbeMCPV2 failed: %v", err)
	}
	if !probeRes.Connected || probeRes.ServerName != "mock-mcp" || probeRes.ToolCount != 1 {
		t.Fatalf("unexpected MCP probe result: %+v", probeRes)
	}

	// Copy AGY MCP -> Codex isolated Profile and verify inline secret was stripped into env_vars.
	copyPlan, err := svc.PlanMCPCopyV2(ctx, agyMCP.Servers[0], codexScope)
	if err != nil {
		t.Fatalf("PlanMCPCopyV2 failed: %v", err)
	}
	if !copyPlan.StrippedSecrets || len(copyPlan.RedactedKeys) != 1 || copyPlan.RedactedKeys[0] != "DOCS_API_KEY" {
		t.Fatalf("expected stripped secret DOCS_API_KEY in copy plan, got %+v", copyPlan)
	}
	if err := svc.ExecuteMCPCopyV2(ctx, copyPlan, codexScope); err != nil {
		t.Fatalf("ExecuteMCPCopyV2(Codex) failed: %v", err)
	}
	codexMCP, err := svc.InspectMCPV2(ctx, codexScope)
	if err != nil {
		t.Fatalf("InspectMCPV2(Codex) failed: %v", err)
	}
	if len(codexMCP.Servers) != 1 || codexMCP.Servers[0].Name != "docs-http" {
		t.Fatalf("expected copied docs-http in Codex MCP, got %+v", codexMCP.Servers)
	}
	if err := svc.ToggleMCPV2(ctx, codexScope, codexMCP.Servers[0], false); err != nil {
		t.Fatalf("ToggleMCPV2(Codex) failed: %v", err)
	}
	if err := svc.RemoveMCPV2(ctx, codexScope, codexMCP.Servers[0]); err != nil {
		t.Fatalf("RemoveMCPV2(Codex) failed: %v", err)
	}
	if err := svc.RemoveMCPV2(ctx, agyScope, agyMCP.Servers[0]); err != nil {
		t.Fatalf("RemoveMCPV2(AGY) failed: %v", err)
	}

	// 5. Plugins (AGY local disk + toggle without external agy binary).
	agyPlugDir := filepath.Join(agyDir, "plugins", "local-agy-plug")
	if err := os.MkdirAll(agyPlugDir, 0755); err != nil {
		t.Fatalf("mkdir agy plugin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(agyPlugDir, "plugin.json"), []byte(`{"name":"local-agy-plug","version":"0.2.0"}`), 0644); err != nil {
		t.Fatalf("write agy plugin.json: %v", err)
	}
	// Ensure PATH has no native `agy` so pure-Go config.json fallback is exercised deterministically.
	t.Setenv("PATH", "/usr/bin:/bin")
	agyPlugs, err := svc.InspectPluginsV2(ctx, agyScope)
	if err != nil {
		t.Fatalf("InspectPluginsV2(AGY) failed: %v", err)
	}
	if len(agyPlugs.Plugins) != 1 || !agyPlugs.Plugins[0].Enabled {
		t.Fatalf("expected 1 enabled AGY plugin, got %+v", agyPlugs.Plugins)
	}
	if _, err := svc.TogglePluginV2(ctx, agyScope, agyPlugs.Plugins[0], false); err != nil {
		t.Fatalf("TogglePluginV2(AGY, false) failed: %v", err)
	}
	agyPlugsAfter, err := svc.InspectPluginsV2(ctx, agyScope)
	if err != nil {
		t.Fatalf("InspectPluginsV2(AGY) after toggle failed: %v", err)
	}
	if len(agyPlugsAfter.Plugins) != 1 || agyPlugsAfter.Plugins[0].Enabled {
		t.Fatalf("expected AGY plugin disabled after toggle, got %+v", agyPlugsAfter.Plugins)
	}

	// 6. ExtensionEditorCommand safety validation.
	cfgFile := filepath.Join(agyDir, "hooks.json")
	if err := os.WriteFile(cfgFile, []byte("{}\n"), 0600); err != nil {
		t.Fatalf("write hooks.json: %v", err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "/bin/sh")
	cmd, err := svc.ExtensionEditorCommand(ctx, cfgFile)
	if err != nil {
		t.Fatalf("ExtensionEditorCommand valid file failed: %v", err)
	}
	if len(cmd.Args) < 2 || cmd.Args[len(cmd.Args)-1] != cfgFile {
		t.Fatalf("unexpected editor cmd args: %v", cmd.Args)
	}
	if _, err := svc.ExtensionEditorCommand(ctx, ""); err == nil {
		t.Fatalf("expected error for empty editor path")
	}
	if _, err := svc.ExtensionEditorCommand(ctx, "relative/hooks.json"); err == nil {
		t.Fatalf("expected error for relative editor path")
	}
	if _, err := svc.ExtensionEditorCommand(ctx, agyDir); err == nil {
		t.Fatalf("expected error for directory editor path")
	}
	symlinkFile := filepath.Join(agyDir, "link-hooks.json")
	if err := os.Symlink(cfgFile, symlinkFile); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := svc.ExtensionEditorCommand(ctx, symlinkFile); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink refusal error, got %v", err)
	}
}

func TestFakeServiceExtensionsV2Capabilities(t *testing.T) {
	ctx := context.Background()
	codexBinding := profileBinding{WorkspaceID: "11111111111111111111111111111111", ProfileID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Client: "codex", EnvironmentID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}
	codexScope := extensionScope{EnvKind: extEnvCodex, Binding: &codexBinding}

	fake := &fakeApplicationService{
		ProfileRecords: []profile{
			{
				ID:          codexBinding.ProfileID,
				WorkspaceID: codexBinding.WorkspaceID,
				Name:        "Primary",
				Kind:        profileIsolated,
				Clients:     []profileClientHome{{ID: codexBinding.EnvironmentID, Client: "codex", Home: "/profiles/primary"}},
			},
		},
		ExtSkillsV2: map[string]skillSnapshot{
			"codex": {
				Skills: []skillEntry{
					{ID: "built-in:agent-harbor", Name: "agent-harbor", IsBuiltIn: true, BuiltInStatus: bundledSkillUpdateReady, Enabled: true},
					{ID: "s1", Name: "tdd", Enabled: true, Toggleable: true},
				},
			},
		},
		ExtPluginCatalog: map[string]pluginCatalogResult{
			"codex": {
				State:  pluginCatalogPartial,
				Notice: codexPartialCatalogAuthNotice,
				Available: []pluginEntry{
					{ID: "reviewer@local", Name: "reviewer", Client: "codex", Marketplace: "local"},
				},
			},
		},
		ExtMCPProbeResults: map[string]mcpProbeResult{
			"github": {Connected: true, DurationMs: 55, ServerName: "github-mcp", Tools: []string{"list_issues"}, ToolCount: 1},
		},
	}

	scopes, err := fake.ExtensionScopes(ctx)
	if err != nil || len(scopes) != 2 {
		t.Fatalf("fake ExtensionScopes = %+v, err=%v", scopes, err)
	}

	summary, err := fake.ExtensionStatusSummary(ctx, codexScope)
	if err != nil || summary.SkillCount != 2 || summary.BuiltInSkill != bundledSkillUpdateReady {
		t.Fatalf("fake ExtensionStatusSummary = %+v, err=%v", summary, err)
	}

	cat, err := fake.InspectPluginsCatalogV2(ctx, codexScope)
	if err != nil || cat.State != pluginCatalogPartial || cat.Notice != codexPartialCatalogAuthNotice || len(cat.Available) != 1 {
		t.Fatalf("fake InspectPluginsCatalogV2 = %+v, err=%v", cat, err)
	}

	probe, err := fake.ProbeMCPV2(ctx, codexScope, mcpServerItem{ID: "github", Name: "github"})
	if err != nil || !probe.Connected || probe.ToolCount != 1 {
		t.Fatalf("fake ProbeMCPV2 = %+v, err=%v", probe, err)
	}

	if err := fake.ToggleSkillV2(ctx, codexScope, skillEntry{ID: "s1"}, false); err != nil {
		t.Fatalf("fake ToggleSkillV2 failed: %v", err)
	}
	skills, err := fake.InspectSkillsV2(ctx, codexScope)
	if err != nil || skills.Skills[1].Enabled {
		t.Fatalf("expected fake skill s1 disabled after toggle, got %+v", skills.Skills)
	}
}

func TestExtensionsCLIMCPRedactsURLAndCLIArgs(t *testing.T) {
	_, _, agyDir, _ := setupIsolatedExtTestEnv(t)
	ctx := context.Background()
	svc := harborService{}

	const rawUser = "cliuser"
	const rawPass = "cli-url-pass-555"
	const rawQueryTok = "cli-query-token-666"
	const rawFlagTok = "cli-flag-token-777"
	const rawShortKey = "cli-short-key-888"

	agyMCP := `{
  "mcpServers": {
    "cred-http": {
      "url": "https://` + rawUser + `:` + rawPass + `@mcp.example.com/v1?api_key=` + rawQueryTok + `&env=prod"
    },
    "cred-stdio": {
      "command": "/bin/sh",
      "args": ["serve", "--token=` + rawFlagTok + `", "-k", "` + rawShortKey + `", "--verbose"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(agyDir, "mcp_config.json"), []byte(agyMCP), 0600); err != nil {
		t.Fatalf("write mcp_config.json: %v", err)
	}

	// Verify JSON output redacts URL userinfo, secret query params, and secret CLI args.
	var stdout, stderr bytes.Buffer
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "mcp", "--env", "agy", "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list mcp --json failed: %v (stderr: %s)", err, stderr.String())
	}
	jsonOut := stdout.String()
	for _, secret := range []string{rawUser, rawPass, rawQueryTok, rawFlagTok, rawShortKey} {
		if strings.Contains(jsonOut, secret) {
			t.Fatalf("ext list mcp --json leaked secret %q:\n%s", secret, jsonOut)
		}
	}
	if !strings.Contains(jsonOut, "https://"+mcpSecretMask+"@mcp.example.com/v1?api_key="+mcpSecretMask) {
		t.Fatalf("expected redacted URL in JSON output:\n%s", jsonOut)
	}
	if !strings.Contains(jsonOut, "--token="+mcpSecretMask) {
		t.Fatalf("expected redacted --token arg in JSON output:\n%s", jsonOut)
	}

	// Verify text table output redacts URL secrets too.
	stdout.Reset()
	if err := runExtensionsCommandWithIO(ctx, svc, svc, []string{"list", "mcp", "--env", "agy"}, &stdout, &stderr); err != nil {
		t.Fatalf("ext list mcp text failed: %v", err)
	}
	textOut := stdout.String()
	for _, secret := range []string{rawUser, rawPass, rawQueryTok, rawFlagTok, rawShortKey} {
		if strings.Contains(textOut, secret) {
			t.Fatalf("ext list mcp text leaked secret %q:\n%s", secret, textOut)
		}
	}

	// Verify sanitizeMCPSnapshotForCLI redacts unredacted URL/Args directly (defense-in-depth).
	sanitized := sanitizeMCPSnapshotForCLI(mcpSnapshot{
		Servers: []mcpServerItem{
			{
				Name: "direct",
				URL:  "https://bob:secretpass@host.test/mcp?access_token=tok999",
				Args: []string{"--api-key=ak123", "--token", "tok456"},
			},
		},
	})
	if sanitized.Servers[0].URL != "https://"+mcpSecretMask+"@host.test/mcp?access_token="+mcpSecretMask {
		t.Fatalf("sanitizeMCPSnapshotForCLI did not redact URL: %q", sanitized.Servers[0].URL)
	}
	if len(sanitized.Servers[0].Args) != 3 ||
		sanitized.Servers[0].Args[0] != "--api-key="+mcpSecretMask ||
		sanitized.Servers[0].Args[2] != mcpSecretMask {
		t.Fatalf("sanitizeMCPSnapshotForCLI did not redact Args: %#v", sanitized.Servers[0].Args)
	}
}

func TestInstallSkillV2ExplicitTargets(t *testing.T) {
	userHome, _, agyDir, projectDir := setupIsolatedExtTestEnv(t)
	ctx := context.Background()
	svc := harborService{}

	codexProf, err := svc.CreateProfile(profileCreateRequest{Name: "Work", Kind: profileIsolated})
	if err != nil {
		t.Fatalf("CreateProfile failed: %v", err)
	}
	codexBinding, err := bindingOf(codexProf, "codex")
	if err != nil {
		t.Fatalf("bindingOf codex failed: %v", err)
	}
	resolvedCodex, err := svc.ResolveProfileClient(profileClientRequest{Binding: codexBinding})
	if err != nil {
		t.Fatalf("ResolveProfileClient failed: %v", err)
	}

	codexScope := extensionScope{EnvKind: extEnvCodex, Binding: &codexBinding, ProjectDir: projectDir}
	agyScope := extensionScope{EnvKind: extEnvAGY, ProjectDir: projectDir}
	sharedScope := extensionScope{EnvKind: extEnvShared, ProjectDir: projectDir}

	srcRoot := extTestRealTempDir(t)
	sharedSrc := writeTestSkillDir(t, srcRoot, "shared-skill", "shared-skill", "Shared global skill")
	codexSrc := writeTestSkillDir(t, srcRoot, "codex-only-skill", "codex-only-skill", "Isolated Codex profile skill")
	agySrc := writeTestSkillDir(t, srcRoot, "agy-only-skill", "agy-only-skill", "AGY only skill")
	projSrc := writeTestSkillDir(t, srcRoot, "proj-skill", "proj-skill", "Project skill")

	// 1. skillInstallSharedGlobal -> ~/.agents/skills/<name>
	res, err := svc.InstallSkillV2(ctx, codexScope, sharedSrc, skillInstallSharedGlobal)
	if err != nil {
		t.Fatalf("InstallSkillV2(shared) failed: %v", err)
	}
	wantShared := filepath.Join(userHome, ".agents", "skills", "shared-skill")
	if res.Dir != wantShared {
		t.Fatalf("shared install dir = %q, want %q", res.Dir, wantShared)
	}
	if _, err := os.Stat(filepath.Join(wantShared, "SKILL.md")); err != nil {
		t.Fatalf("expected SKILL.md at %s: %v", wantShared, err)
	}

	// 2. skillInstallEnvOnly on isolated Codex Profile -> $CODEX_HOME/skills/<name> ONLY
	res, err = svc.InstallSkillV2(ctx, codexScope, codexSrc, skillInstallEnvOnly)
	if err != nil {
		t.Fatalf("InstallSkillV2(codex env-only) failed: %v", err)
	}
	wantCodex := filepath.Join(resolvedCodex.Home, "skills", "codex-only-skill")
	if res.Dir != wantCodex {
		t.Fatalf("codex env-only install dir = %q, want %q", res.Dir, wantCodex)
	}
	if _, err := os.Stat(filepath.Join(wantCodex, "SKILL.md")); err != nil {
		t.Fatalf("expected SKILL.md at %s: %v", wantCodex, err)
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".agents", "skills", "codex-only-skill")); !os.IsNotExist(err) {
		t.Fatalf("codex env-only skill must NOT be installed in ~/.agents/skills")
	}
	if _, err := os.Lstat(filepath.Join(agyDir, "skills", "codex-only-skill")); !os.IsNotExist(err) {
		t.Fatalf("codex env-only skill must NOT be installed in ~/.gemini/config/skills")
	}

	// 3. skillInstallEnvOnly on AGY -> ~/.gemini/config/skills/<name> ONLY
	res, err = svc.InstallSkillV2(ctx, agyScope, agySrc, skillInstallEnvOnly)
	if err != nil {
		t.Fatalf("InstallSkillV2(agy env-only) failed: %v", err)
	}
	wantAGY := filepath.Join(agyDir, "skills", "agy-only-skill")
	if res.Dir != wantAGY {
		t.Fatalf("agy env-only install dir = %q, want %q", res.Dir, wantAGY)
	}
	if _, err := os.Stat(filepath.Join(wantAGY, "SKILL.md")); err != nil {
		t.Fatalf("expected SKILL.md at %s: %v", wantAGY, err)
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".agents", "skills", "agy-only-skill")); !os.IsNotExist(err) {
		t.Fatalf("agy env-only skill must NOT be installed in ~/.agents/skills")
	}
	if _, err := os.Lstat(filepath.Join(resolvedCodex.Home, "skills", "agy-only-skill")); !os.IsNotExist(err) {
		t.Fatalf("agy env-only skill must NOT be installed in Codex Profile skills")
	}

	// 4. skillInstallEnvOnly on Shared -> clear error
	if _, err := svc.InstallSkillV2(ctx, sharedScope, codexSrc, skillInstallEnvOnly); err == nil || !strings.Contains(err.Error(), "select a Codex Profile or Antigravity environment to install for a single client") {
		t.Fatalf("expected clear error for env-only on Shared scope, got %v", err)
	}

	// 5. skillInstallProject -> <project>/.agents/skills/<name>
	res, err = svc.InstallSkillV2(ctx, sharedScope, projSrc, skillInstallProject)
	if err != nil {
		t.Fatalf("InstallSkillV2(project) failed: %v", err)
	}
	wantProj := filepath.Join(projectDir, ".agents", "skills", "proj-skill")
	if res.Dir != wantProj {
		t.Fatalf("project install dir = %q, want %q", res.Dir, wantProj)
	}
	if _, err := os.Stat(filepath.Join(wantProj, "SKILL.md")); err != nil {
		t.Fatalf("expected SKILL.md at %s: %v", wantProj, err)
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".agents", "skills", "proj-skill")); !os.IsNotExist(err) {
		t.Fatalf("project skill must NOT be installed in ~/.agents/skills")
	}

	// 6. Empty target defaults to skillInstallSharedGlobal.
	defaultSrc := writeTestSkillDir(t, srcRoot, "default-skill", "default-skill", "Default shared skill")
	res, err = svc.InstallSkillV2(ctx, sharedScope, defaultSrc, "")
	if err != nil {
		t.Fatalf("InstallSkillV2(empty default) failed: %v", err)
	}
	wantDefault := filepath.Join(userHome, ".agents", "skills", "default-skill")
	if res.Dir != wantDefault {
		t.Fatalf("empty target install dir = %q, want %q", res.Dir, wantDefault)
	}
}

func TestExtensionsV2ServiceStage1Convergence(t *testing.T) {
	_, _, agyDir, projectDir := setupIsolatedExtTestEnv(t)
	ctx := context.Background()
	svc := harborService{}

	codexProf, err := svc.CreateProfile(profileCreateRequest{Name: "Stage1", Kind: profileIsolated})
	if err != nil {
		t.Fatalf("CreateProfile failed: %v", err)
	}
	codexBinding, err := bindingOf(codexProf, "codex")
	if err != nil {
		t.Fatalf("bindingOf codex failed: %v", err)
	}
	resolvedCodex, err := svc.ResolveProfileClient(profileClientRequest{Binding: codexBinding})
	if err != nil {
		t.Fatalf("ResolveProfileClient failed: %v", err)
	}

	codexScope := extensionScope{EnvKind: extEnvCodex, Binding: &codexBinding, ProjectDir: projectDir}
	agyScope := extensionScope{EnvKind: extEnvAGY, ProjectDir: projectDir}
	sharedProjScope := extensionScope{EnvKind: extEnvShared, ProjectDir: projectDir}
	sharedGlobalScope := extensionScope{EnvKind: extEnvShared}

	// 1. HookTemplatesV2 returns Codex vs AGY templates cleanly.
	codexTpls, err := svc.HookTemplatesV2(ctx, codexScope)
	if err != nil || len(codexTpls) == 0 || codexTpls[0].Client != "codex" {
		t.Fatalf("HookTemplatesV2(codex) unexpected: %+v err=%v", codexTpls, err)
	}
	agyTpls, err := svc.HookTemplatesV2(ctx, agyScope)
	if err != nil || len(agyTpls) == 0 || agyTpls[0].Client != agyClient {
		t.Fatalf("HookTemplatesV2(agy) unexpected: %+v err=%v", agyTpls, err)
	}

	// 2. ResolveExtensionConfigPathV2 resolves explicit and scope-default config paths.
	explicit, err := svc.ResolveExtensionConfigPathV2(ctx, codexScope, extCatHooks, "/custom/hooks.json")
	if err != nil || explicit != "/custom/hooks.json" {
		t.Fatalf("explicit config path failed: got %q err=%v", explicit, err)
	}
	root, err := bridgeHome()
	if err != nil {
		t.Fatalf("bridgeHome failed: %v", err)
	}
	hooksDefault, err := svc.ResolveExtensionConfigPathV2(ctx, codexScope, extCatHooks, "")
	if err != nil || hooksDefault != filepath.Join(root, workspaceHooksFileName) {
		t.Fatalf("hooks default config path = %q, want %q (err=%v)", hooksDefault, filepath.Join(root, workspaceHooksFileName), err)
	}
	codexMCPDefault, err := svc.ResolveExtensionConfigPathV2(ctx, codexScope, extCatMCP, "")
	if err != nil || codexMCPDefault != filepath.Join(resolvedCodex.Home, "config.toml") {
		t.Fatalf("codex MCP default path = %q, want %q (err=%v)", codexMCPDefault, filepath.Join(resolvedCodex.Home, "config.toml"), err)
	}
	agyMCPDefault, err := svc.ResolveExtensionConfigPathV2(ctx, agyScope, extCatMCP, "")
	if err != nil || agyMCPDefault != filepath.Join(agyDir, "mcp_config.json") {
		t.Fatalf("agy MCP default path = %q, want %q (err=%v)", agyMCPDefault, filepath.Join(agyDir, "mcp_config.json"), err)
	}
	sharedProjMCP, err := svc.ResolveExtensionConfigPathV2(ctx, sharedProjScope, extCatMCP, "")
	if err != nil || sharedProjMCP != filepath.Join(projectDir, ".codex", "config.toml") {
		t.Fatalf("shared+project MCP default path = %q, want %q (err=%v)", sharedProjMCP, filepath.Join(projectDir, ".codex", "config.toml"), err)
	}
	if _, err := svc.ResolveExtensionConfigPathV2(ctx, sharedGlobalScope, extCatMCP, ""); err == nil {
		t.Fatal("expected error resolving MCP default config path for Shared global-only scope")
	}

	// 3. InspectHooksV2 populates structured Herdr notification fields and workspace hook ConfigPath.
	prefs := defaultShortcuts()
	prefs.ToastDelivery = "system"
	prefs.ToastDelaySeconds = 5
	prefs.SoundEnabled = true
	prefsBytes, err := json.Marshal(prefs)
	if err != nil {
		t.Fatalf("marshal shortcuts failed: %v", err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatalf("mkdir root failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "shortcuts.json"), prefsBytes, 0600); err != nil {
		t.Fatalf("write shortcuts.json failed: %v", err)
	}
	wsHook, err := buildWorkspaceHookFromInput("Stage1 Notify", "/bin/echo ok", "idle, exited", 15, true)
	if err != nil {
		t.Fatalf("buildWorkspaceHookFromInput failed: %v", err)
	}
	if err := svc.UpsertWorkspaceHookV2(ctx, wsHook); err != nil {
		t.Fatalf("UpsertWorkspaceHookV2 failed: %v", err)
	}
	hooksSnap, err := svc.InspectHooksV2(ctx, sharedGlobalScope)
	if err != nil {
		t.Fatalf("InspectHooksV2 failed: %v", err)
	}
	var notifBridge *hookBridgeItem
	for i := range hooksSnap.Bridges {
		if hooksSnap.Bridges[i].ID == hookBridgeIDHerdrNotifications {
			notifBridge = &hooksSnap.Bridges[i]
			break
		}
	}
	if notifBridge == nil || notifBridge.ToastDelivery != "system" || notifBridge.ToastDelaySec != 5 || notifBridge.SoundEnabled == nil || !*notifBridge.SoundEnabled {
		t.Fatalf("expected structured Herdr notification fields on hookBridgeItem, got %+v", notifBridge)
	}
	del, delay, snd := parseHerdrNotifBridge(hookBridgeItem{
		ID:            hookBridgeIDHerdrNotifications,
		ToastDelivery: "terminal",
		ToastDelaySec: 10,
		SoundEnabled:  notifBridge.SoundEnabled,
		Summary:       "Toast: off · Delay: 0s · Sound: off", // structured fields take precedence over summary
	})
	if del != "terminal" || delay != 10 || !snd {
		t.Fatalf("structured parseHerdrNotifBridge mismatch: %q %d %v", del, delay, snd)
	}
	if len(hooksSnap.WorkspaceHooks) != 1 || hooksSnap.WorkspaceHooks[0].ConfigPath != filepath.Join(root, workspaceHooksFileName) {
		t.Fatalf("expected workspace hook ConfigPath populated, got %+v", hooksSnap.WorkspaceHooks)
	}

	// 4. parseMCPAddInput handles both HTTP URL and quoted Stdio commands cleanly.
	httpReq, err := parseMCPAddInput("remote-docs", "https://mcp.example.com/sse")
	if err != nil || httpReq.Transport != mcpTransportHTTP || httpReq.URL != "https://mcp.example.com/sse" {
		t.Fatalf("parseMCPAddInput(http) unexpected: %+v err=%v", httpReq, err)
	}
	stdioReq, err := parseMCPAddInput("local-gh", `npx -y "@modelcontextprotocol/server-github"`)
	if err != nil || stdioReq.Transport != mcpTransportStdio || stdioReq.Command != "npx" || len(stdioReq.Args) != 2 || stdioReq.Args[1] != "@modelcontextprotocol/server-github" {
		t.Fatalf("parseMCPAddInput(stdio) unexpected: %+v err=%v", stdioReq, err)
	}
}

func TestExtensionsMCPBrowserPresetWritesOnlySelectedProfile(t *testing.T) {
	userHome, _, _, project := setupIsolatedExtTestEnv(t)
	bin := filepath.Join(userHome, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "npx"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	svc := harborService{}
	ctx := context.Background()
	a, err := svc.CreateProfile(profileCreateRequest{Name: "Browser", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.CreateProfile(profileCreateRequest{Name: "Other", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	aBinding, _ := bindingOf(a, "codex")
	bBinding, _ := bindingOf(b, "codex")
	target := extensionScope{EnvKind: extEnvCodex, Binding: &aBinding, ProjectDir: project}
	other := extensionScope{EnvKind: extEnvCodex, Binding: &bBinding}
	req := mcpAddRequest{Name: "chrome-devtools", Preset: mcpPresetChrome}
	if err := svc.AddMCPV2(ctx, target, req); err != nil {
		t.Fatal(err)
	}
	snap, err := svc.InspectMCPV2(ctx, target)
	if err != nil || len(snap.Servers) != 1 {
		t.Fatalf("expected one browser server in target Profile, got %+v, %v", snap, err)
	}
	server := snap.Servers[0]
	if server.Name != "chrome-devtools" || !server.Enabled || !server.CommandFound ||
		!strings.Contains(strings.Join(server.Args, " "), "chrome-devtools-mcp@latest --headless --isolated") {
		t.Fatalf("unexpected browser preset: %+v", server)
	}
	before, err := os.ReadFile(server.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	req.AttachChrome = true
	if err := svc.AddMCPV2(ctx, target, req); !errors.Is(err, errMCPServerExists) {
		t.Fatalf("expected the existing registration to win, got %v", err)
	}
	after, err := os.ReadFile(server.ConfigPath)
	if err != nil || string(after) != string(before) {
		t.Fatal("adding a duplicate changed the existing configuration")
	}
	otherSnap, err := svc.InspectMCPV2(ctx, other)
	if err != nil || len(otherSnap.Servers) != 0 {
		t.Fatalf("browser preset escaped the selected Profile: %+v, %v", otherSnap, err)
	}
}

func TestExtensionsMCPOpenAIPresetRebindsComputerUse(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("OpenAI Computer Use preset is for macOS")
	}
	userHome, _, _, _ := setupIsolatedExtTestEnv(t)
	desktopHome := filepath.Join(userHome, ".codex")
	cache := filepath.Join(desktopHome, "plugins", "cache", "openai-bundled", "unified-computer-use", "26.1103.31037")
	helper := filepath.Join(desktopHome, "computer-use", "Codex Computer Use.app")
	nodeRuntime := filepath.Join(userHome, "Applications", "ChatGPT.app", "Contents", "Resources", "cua_node")
	for _, dir := range []string{filepath.Join(cache, ".codex-plugin"), helper, filepath.Join(nodeRuntime, "bin"), filepath.Join(nodeRuntime, "lib", "node_modules")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, exe := range []string{"node", "node_repl"} {
		if err := os.WriteFile(filepath.Join(nodeRuntime, "bin", exe), []byte("#!/bin/sh\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	plugin := filepath.Join(cache, ".codex-plugin", "plugin.json")
	if err := os.WriteFile(plugin, []byte(`{"name":"unified-computer-use","mcpServers":"./.mcp.json"}`), 0600); err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"cua_repl": map[string]any{
		"startup_timeout_sec": 120,
		"enabled_tools":       []string{"js", "js_reset", "turn_ended"},
		"omit_tools_from":     []string{"code_mode", "deferred"},
		"env_vars":            []string{"BROWSER_USE_ACCESS_PIPE_PATH"},
		"env": map[string]string{
			"CODEX_HOME":                   desktopHome,
			"NODE_REPL_NODE_PATH":          filepath.Join(nodeRuntime, "bin", "node"),
			"NODE_REPL_NODE_MODULE_DIRS":   filepath.Join(nodeRuntime, "lib", "node_modules"),
			"NODE_REPL_TRUSTED_CODE_PATHS": desktopHome,
			"UNRELATED_TOKEN":              "must-not-copy",
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, ".mcp.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	svc := harborService{}
	profile, err := svc.CreateProfile(profileCreateRequest{Name: "Isolated Computer", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	binding, _ := bindingOf(profile, "codex")
	scope := extensionScope{EnvKind: extEnvCodex, Binding: &binding}
	ctx := context.Background()
	if err := svc.AddMCPV2(ctx, scope, mcpAddRequest{Name: "cua_repl", Preset: mcpPresetComputer}); err != nil {
		t.Fatal(err)
	}
	snap, err := svc.InspectMCPV2(ctx, scope)
	if err != nil || len(snap.Servers) != 1 {
		t.Fatalf("expected a registered Computer Use server, got %+v, %v", snap, err)
	}
	item := snap.Servers[0]
	raw, err := os.ReadFile(item.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CODEX_HOME = " + strconv.Quote(filepath.Dir(item.ConfigPath)),
		"CUA_REPL_ENABLED_SURFACES = \"computer\"",
		"enabled_tools = [\"js\", \"js_reset\", \"turn_ended\"]",
		"startup_timeout_sec = 120",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("generated config is missing %q", want)
		}
	}
	for _, unwanted := range []string{"BROWSER_USE_ACCESS_PIPE_PATH", "must-not-copy", "CODEX_HOME = " + strconv.Quote(desktopHome)} {
		if strings.Contains(string(raw), unwanted) {
			t.Errorf("generated config copied %q", unwanted)
		}
	}
	if _, err := svc.PlanMCPCopyV2(ctx, item, scope); err == nil {
		t.Fatal("copying Computer Use should require installing it in the destination Profile")
	}
}
