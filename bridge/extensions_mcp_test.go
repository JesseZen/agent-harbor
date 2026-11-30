package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestMCPInspectCodexAndRedaction(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(binDir, "fake-mcp-bin")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}

	codexHome := filepath.Join(tmp, "codex-home")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}

	const rawCodexSecret = "sk-codex-super-secret-value-9911"
	const rawProjectSecret = "sk-project-super-secret-value-7722"

	codexTOML := `
model = "gpt-5"

[mcp_servers.agent_harbor_statusline]
command = "/usr/local/bin/ah"
enabled = false

[mcp_servers.local_stdio]
command = "fake-mcp-bin"
args = ["--stdio", "--verbose"]
env_vars = ["PRESENT_VAR", "MISSING_VAR"]

[mcp_servers.local_stdio.env]
API_TOKEN = "` + rawCodexSecret + `"

[mcp_servers.remote_http]
url = "https://mcp.example.com/v1"
bearer_token_env_var = "REMOTE_BEARER"
enabled = false

[mcp_servers.broken_cmd]
command = "definitely-nonexistent-mcp-binary-xyz"
`
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(codexTOML), 0600); err != nil {
		t.Fatal(err)
	}

	projectDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(projectDir, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	projectTOML := `
[mcp_servers.proj_server]
command = "` + fakeBin + `"

[mcp_servers.proj_server.env]
PROJECT_SECRET = "` + rawProjectSecret + `"
`
	if err := os.WriteFile(filepath.Join(projectDir, ".codex", "config.toml"), []byte(projectTOML), 0600); err != nil {
		t.Fatal(err)
	}

	env := []string{
		"PATH=" + binDir,
		"PRESENT_VAR=yes",
		"REMOTE_BEARER=tok-abc",
	}
	snap, err := inspectMCPForScope(context.Background(), extensionScope{
		EnvKind:    extEnvCodex,
		ProjectDir: projectDir,
	}, tmp, codexHome, "", env)
	if err != nil {
		t.Fatalf("inspectMCPForScope failed: %v", err)
	}
	if len(snap.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", snap.Warnings)
	}

	// Verify agent_harbor_statusline was filtered out.
	byName := map[string]mcpServerItem{}
	for _, s := range snap.Servers {
		if s.Name == codexStatusLineServerName {
			t.Fatalf("expected %q to be filtered out", codexStatusLineServerName)
		}
		byName[s.Name] = s
	}
	if len(byName) != 4 {
		t.Fatalf("expected 4 servers, got %d: %+v", len(byName), snap.Servers)
	}

	// Verify strict redaction across the entire JSON-marshaled snapshot.
	marshaled, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	jsonText := string(marshaled)
	for _, secret := range []string{rawCodexSecret, rawProjectSecret, "tok-abc"} {
		if strings.Contains(jsonText, secret) {
			t.Fatalf("raw secret %q leaked into marshaled mcpSnapshot: %s", secret, jsonText)
		}
	}

	local := byName["local_stdio"]
	if !local.Enabled || local.Transport != mcpTransportStdio || !local.CommandFound || local.Warning != "" {
		t.Fatalf("unexpected local_stdio item: %+v", local)
	}
	wantEnv := map[string]mcpEnvKeyStatus{
		"API_TOKEN":   {Key: "API_TOKEN", Inline: true, IsSet: true, Masked: mcpSecretMask},
		"MISSING_VAR": {Key: "MISSING_VAR", Inline: false, IsSet: false},
		"PRESENT_VAR": {Key: "PRESENT_VAR", Inline: false, IsSet: true},
	}
	if len(local.EnvKeys) != len(wantEnv) {
		t.Fatalf("expected %d env keys, got %+v", len(wantEnv), local.EnvKeys)
	}
	for _, ek := range local.EnvKeys {
		if want, ok := wantEnv[ek.Key]; !ok || ek != want {
			t.Fatalf("env key %q mismatch: got %+v, want %+v", ek.Key, ek, want)
		}
	}

	remote := byName["remote_http"]
	if remote.Enabled || remote.Transport != mcpTransportHTTP || remote.URL != "https://mcp.example.com/v1" {
		t.Fatalf("unexpected remote_http item: %+v", remote)
	}
	if len(remote.EnvKeys) != 1 || remote.EnvKeys[0] != (mcpEnvKeyStatus{Key: "REMOTE_BEARER", Inline: false, IsSet: true}) {
		t.Fatalf("unexpected remote_http env keys: %+v", remote.EnvKeys)
	}

	broken := byName["broken_cmd"]
	if broken.CommandFound || !strings.Contains(broken.Warning, "Command not found") {
		t.Fatalf("expected missing command warning on broken_cmd, got: %+v", broken)
	}

	proj := byName["proj_server"]
	if proj.Source != "project (.codex)" || !proj.CommandFound {
		t.Fatalf("unexpected proj_server item: %+v", proj)
	}
}

func TestMCPInspectAGYPluginsAndSharedScope(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	toolBin := filepath.Join(binDir, "agy-mcp-tool")
	if err := os.WriteFile(toolBin, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}

	agyDir := filepath.Join(tmp, ".gemini", "config")
	if err := os.MkdirAll(filepath.Join(agyDir, "plugins", "enabled-plug"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(agyDir, "plugins", "disabled-plug"), 0700); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(tmp, "my-project")
	if err := os.MkdirAll(filepath.Join(projectDir, ".agents", "plugins", "proj-plug"), 0700); err != nil {
		t.Fatal(err)
	}

	const rawAGYSecret = "ghp_agy_secret_token_445566"
	const rawPluginSecret = "plug_secret_value_778899"

	agyConfig := `{
  "mcpServers": {
    "github": {
      "command": "agy-mcp-tool",
      "args": ["serve"],
      "env": {
        "GITHUB_TOKEN": "` + rawAGYSecret + `"
      },
      "disabled": false
    },
    "cloud": {
      "serverUrl": "https://cloud.example.com/mcp",
      "disabled": true
    }
  }
}`
	if err := os.WriteFile(filepath.Join(agyDir, "mcp_config.json"), []byte(agyConfig), 0600); err != nil {
		t.Fatal(err)
	}

	// Mark disabled-plug as disabled in config.json.
	pluginsState := `{"plugins": {"disabled-plug": {"enabled": false}, "enabled-plug": {"enabled": true}}}`
	if err := os.WriteFile(filepath.Join(agyDir, "config.json"), []byte(pluginsState), 0600); err != nil {
		t.Fatal(err)
	}

	enabledPlugMCP := `{"mcpServers": {"plug_srv": {"command": "agy-mcp-tool", "env": {"PLUG_KEY": "` + rawPluginSecret + `"}}}}`
	if err := os.WriteFile(filepath.Join(agyDir, "plugins", "enabled-plug", "mcp_config.json"), []byte(enabledPlugMCP), 0600); err != nil {
		t.Fatal(err)
	}
	disabledPlugMCP := `{"mcpServers": {"should_not_appear": {"command": "agy-mcp-tool"}}}`
	if err := os.WriteFile(filepath.Join(agyDir, "plugins", "disabled-plug", "mcp_config.json"), []byte(disabledPlugMCP), 0600); err != nil {
		t.Fatal(err)
	}
	projPlugMCP := `{"mcpServers": {"proj_plug_srv": {"url": "https://proj-plug.example.com/mcp"}}}`
	if err := os.WriteFile(filepath.Join(projectDir, ".agents", "plugins", "proj-plug", "mcp_config.json"), []byte(projPlugMCP), 0600); err != nil {
		t.Fatal(err)
	}

	env := []string{"PATH=" + binDir}
	snap, err := inspectMCPForScope(context.Background(), extensionScope{
		EnvKind:    extEnvAGY,
		ProjectDir: projectDir,
	}, tmp, "", agyDir, env)
	if err != nil {
		t.Fatalf("inspectMCPForScope(AGY) failed: %v", err)
	}

	marshaled, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(marshaled), rawAGYSecret) || strings.Contains(string(marshaled), rawPluginSecret) {
		t.Fatalf("raw AGY secret leaked into snapshot JSON: %s", string(marshaled))
	}

	byName := map[string]mcpServerItem{}
	for _, s := range snap.Servers {
		byName[s.Name] = s
	}
	if _, found := byName["should_not_appear"]; found {
		t.Fatalf("disabled plugin MCP server should not appear")
	}
	if len(byName) != 4 {
		t.Fatalf("expected 4 AGY servers, got %d: %+v", len(byName), snap.Servers)
	}

	if !byName["github"].Enabled || byName["github"].ReadOnly || !byName["github"].Toggleable || !byName["github"].CommandFound {
		t.Fatalf("unexpected github server: %+v", byName["github"])
	}
	if byName["cloud"].Enabled || byName["cloud"].URL != "https://cloud.example.com/mcp" || byName["cloud"].Transport != mcpTransportHTTP {
		t.Fatalf("unexpected cloud server: %+v", byName["cloud"])
	}
	if !byName["plug_srv"].ReadOnly || byName["plug_srv"].Toggleable || byName["plug_srv"].Source != "plugin:enabled-plug" {
		t.Fatalf("unexpected plug_srv: %+v", byName["plug_srv"])
	}
	if !byName["proj_plug_srv"].ReadOnly || byName["proj_plug_srv"].Source != "plugin:proj-plug" {
		t.Fatalf("unexpected proj_plug_srv: %+v", byName["proj_plug_srv"])
	}

	// Verify Shared scope aggregates both Codex and AGY clearly tagged.
	codexHome := filepath.Join(tmp, "codex")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("[mcp_servers.codex_one]\nurl = \"https://codex.example.com/mcp\"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	sharedSnap, err := inspectMCPForScope(context.Background(), extensionScope{
		EnvKind:    extEnvShared,
		ProjectDir: projectDir,
	}, tmp, codexHome, agyDir, env)
	if err != nil {
		t.Fatalf("inspectMCPForScope(Shared) failed: %v", err)
	}
	var codexCount, agyCount int
	for _, s := range sharedSnap.Servers {
		switch s.Client {
		case "codex":
			codexCount++
		case "agy":
			agyCount++
		default:
			t.Fatalf("unexpected client tag %q", s.Client)
		}
	}
	if codexCount != 1 || agyCount != 4 {
		t.Fatalf("expected 1 codex and 4 agy servers in shared scope, got codex=%d agy=%d", codexCount, agyCount)
	}
}

func TestMCPCodexLosslessMutations(t *testing.T) {
	codexHome := t.TempDir()
	initial := `# User Codex configuration
model = "gpt-5"

[features]
hooks = true

[mcp_servers.agent_harbor_statusline]
command = "/usr/local/bin/ah"
enabled = false

# Primary database MCP
[mcp_servers.alpha]
command = "/bin/echo"
args = ["hello"]

[mcp_servers.alpha.env]
DB_PASS = "keep-this-value"

[mcp_servers.beta]
url = "https://beta.example.com/mcp"
enabled = true # keep inline comment

[[skills.config]]
path = "/tmp/example/SKILL.md"
enabled = true
`
	configPath := filepath.Join(codexHome, "config.toml")
	if err := os.WriteFile(configPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}

	// Reject internal statusline server and invalid names.
	if err := toggleCodexMCPServer(codexHome, codexStatusLineServerName, true); err == nil {
		t.Fatalf("expected toggle of %s to be rejected", codexStatusLineServerName)
	}
	if err := removeCodexMCPServer(codexHome, codexStatusLineServerName); err == nil {
		t.Fatalf("expected remove of %s to be rejected", codexStatusLineServerName)
	}
	if err := addCodexMCPServer(codexHome, mcpAddRequest{Name: codexStatusLineServerName, Command: "/bin/true"}); err == nil {
		t.Fatalf("expected add of %s to be rejected", codexStatusLineServerName)
	}
	if err := addCodexMCPServer(codexHome, mcpAddRequest{Name: "bad name", Command: "/bin/true"}); err == nil {
		t.Fatalf("expected invalid name to be rejected")
	}

	// Toggle alpha (inserts enabled = false) and beta (updates in-place preserving inline comment).
	if err := toggleCodexMCPServer(codexHome, "alpha", false); err != nil {
		t.Fatalf("toggle alpha false: %v", err)
	}
	if err := toggleCodexMCPServer(codexHome, "beta", false); err != nil {
		t.Fatalf("toggle beta false: %v", err)
	}
	afterToggle, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(afterToggle)
	for _, mustKeep := range []string{
		"# User Codex configuration",
		"# Primary database MCP",
		`DB_PASS = "keep-this-value"`,
		"enabled = false # keep inline comment",
		"[mcp_servers.agent_harbor_statusline]",
		"[[skills.config]]",
	} {
		if !strings.Contains(text, mustKeep) {
			t.Fatalf("lossless toggle dropped %q; got:\n%s", mustKeep, text)
		}
	}

	// Add a new HTTP MCP server with bearer_token_env_var.
	if err := addCodexMCPServer(codexHome, mcpAddRequest{
		Name:              "gamma",
		Transport:         "http",
		URL:               "https://gamma.example.com/mcp",
		BearerTokenEnvVar: "GAMMA_TOKEN",
		EnvVars:           []string{"GAMMA_REGION"},
	}); err != nil {
		t.Fatalf("add gamma: %v", err)
	}
	// Duplicate add should fail.
	if err := addCodexMCPServer(codexHome, mcpAddRequest{
		Name: "gamma",
		URL:  "https://gamma.example.com/mcp",
	}); err == nil {
		t.Fatalf("expected duplicate add to fail")
	}

	// Remove alpha (should remove both [mcp_servers.alpha] and [mcp_servers.alpha.env]).
	if err := removeCodexMCPServer(codexHome, "alpha"); err != nil {
		t.Fatalf("remove alpha: %v", err)
	}
	afterRemove, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	removedText := string(afterRemove)
	if strings.Contains(removedText, "[mcp_servers.alpha]") || strings.Contains(removedText, "DB_PASS") {
		t.Fatalf("alpha block or subtable remained after removal:\n%s", removedText)
	}
	if !strings.Contains(removedText, "[mcp_servers.beta]") ||
		!strings.Contains(removedText, "[mcp_servers.gamma]") ||
		!strings.Contains(removedText, "[mcp_servers.agent_harbor_statusline]") ||
		!strings.Contains(removedText, "# User Codex configuration") {
		t.Fatalf("unrelated sections lost after removal:\n%s", removedText)
	}

	snap, err := inspectMCPForScope(context.Background(), extensionScope{EnvKind: extEnvCodex}, codexHome, codexHome, "", nil)
	if err != nil {
		t.Fatalf("inspect after mutations: %v", err)
	}
	if len(snap.Servers) != 2 {
		t.Fatalf("expected 2 remaining servers (beta, gamma), got %d: %+v", len(snap.Servers), snap.Servers)
	}
}

func TestMCPAGYMutationsAndCLIToggle(t *testing.T) {
	tmp := t.TempDir()
	agyDir := filepath.Join(tmp, "agy-config")
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}

	initialJSON := `{
  "customTopLevel": {"keep": true},
  "mcpServers": {
    "existing": {
      "command": "/bin/echo",
      "args": ["hi"],
      "customField": "preserve-me"
    }
  }
}`
	configPath := filepath.Join(agyDir, "mcp_config.json")
	if err := os.WriteFile(configPath, []byte(initialJSON), 0600); err != nil {
		t.Fatal(err)
	}

	// Test JSON fallback toggle (agyBin == "").
	if err := toggleAGYMCPServer(context.Background(), "", agyDir, "existing", false, nil); err != nil {
		t.Fatalf("fallback toggle disable failed: %v", err)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["customTopLevel"] == nil {
		t.Fatalf("lost customTopLevel key: %s", string(raw))
	}
	servers := doc["mcpServers"].(map[string]any)
	existingObj := servers["existing"].(map[string]any)
	if existingObj["disabled"] != true || existingObj["customField"] != "preserve-me" {
		t.Fatalf("expected disabled=true and customField preserved, got: %+v", existingObj)
	}

	// Test preferred `agy mcp enable/disable <name>` CLI execution path.
	logPath := filepath.Join(tmp, "agy-cli.log")
	mockAGY := filepath.Join(tmp, "agy")
	script := "#!/bin/sh\nprintf '%s|%s\n' \"$ANTIGRAVITY_CLI_CONFIG_DIR\" \"$*\" >> " + strconv.Quote(logPath) + "\nexit 0\n"
	if err := os.WriteFile(mockAGY, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := toggleAGYMCPServer(context.Background(), mockAGY, agyDir, "existing", true, []string{"PATH=/usr/bin:/bin"}); err != nil {
		t.Fatalf("CLI toggle enable failed: %v", err)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	wantLog := agyDir + "|mcp enable existing\n"
	if string(logged) != wantLog {
		t.Fatalf("unexpected CLI invocation log: got %q, want %q", string(logged), wantLog)
	}

	// Test add and remove preserving unrelated keys.
	if err := addAGYMCPServer(agyDir, mcpAddRequest{
		Name: "docs",
		URL:  "https://docs.example.com/mcp",
	}); err != nil {
		t.Fatalf("addAGYMCPServer failed: %v", err)
	}
	if err := removeAGYMCPServer(agyDir, "existing"); err != nil {
		t.Fatalf("removeAGYMCPServer failed: %v", err)
	}
	raw, err = os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	doc = nil
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["customTopLevel"] == nil {
		t.Fatalf("customTopLevel dropped after add/remove")
	}
	servers = doc["mcpServers"].(map[string]any)
	if _, exists := servers["existing"]; exists {
		t.Fatalf("existing should have been removed")
	}
	if _, exists := servers["docs"]; !exists {
		t.Fatalf("docs should remain after removing existing")
	}
}

func TestMCPCrossEnvCopyStripsSecrets(t *testing.T) {
	tmp := t.TempDir()
	agySrc := filepath.Join(tmp, "agy-src")
	codexDst := filepath.Join(tmp, "codex-dst")
	agyDst := filepath.Join(tmp, "agy-dst")
	codexSrc := filepath.Join(tmp, "codex-src")
	for _, d := range []string{agySrc, codexDst, agyDst, codexSrc} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}

	const agySecret = "ghp_do_not_copy_me_12345"
	const codexSecret = "sk_codex_do_not_copy_67890"

	if err := addAGYMCPServer(agySrc, mcpAddRequest{
		Name:    "github",
		Command: "/bin/echo",
		Args:    []string{"serve"},
		Env:     map[string]string{"GITHUB_TOKEN": agySecret},
	}); err != nil {
		t.Fatal(err)
	}

	// Also place a fake OAuth token file in codexSrc to ensure copy never copies it.
	if err := os.WriteFile(filepath.Join(codexSrc, "auth.json"), []byte(`{"token":"oauth-never-copy"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := addCodexMCPServer(codexSrc, mcpAddRequest{
		Name:    "linear",
		Command: "/bin/echo",
		Env:     map[string]string{"LINEAR_KEY": codexSecret},
		EnvVars: []string{"EXTRA_VAR"},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Copy AGY -> Codex.
	agySnap, err := inspectMCPForScope(context.Background(), extensionScope{EnvKind: extEnvAGY}, tmp, "", agySrc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(agySnap.Servers) != 1 {
		t.Fatalf("expected 1 AGY server, got %d", len(agySnap.Servers))
	}
	planToCodex := buildMCPCopyPlan(agySnap.Servers[0], "codex")
	if !planToCodex.StrippedSecrets || len(planToCodex.RedactedKeys) != 1 || planToCodex.RedactedKeys[0] != "GITHUB_TOKEN" {
		t.Fatalf("expected RedactedKeys=[GITHUB_TOKEN], got %+v", planToCodex)
	}
	if strings.Contains(planToCodex.Preview, agySecret) {
		t.Fatalf("copy plan preview leaked secret")
	}
	if err := executeMCPCopy(planToCodex, codexDst, ""); err != nil {
		t.Fatalf("executeMCPCopy AGY->Codex failed: %v", err)
	}
	codexBytes, err := os.ReadFile(filepath.Join(codexDst, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(codexBytes), agySecret) {
		t.Fatalf("copied Codex config.toml leaked raw secret")
	}
	if !strings.Contains(string(codexBytes), `env_vars = ["GITHUB_TOKEN"]`) {
		t.Fatalf("expected GITHUB_TOKEN in Codex env_vars, got:\n%s", string(codexBytes))
	}

	// 2. Copy Codex -> AGY.
	codexSnap, err := inspectMCPForScope(context.Background(), extensionScope{EnvKind: extEnvCodex}, tmp, codexSrc, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(codexSnap.Servers) != 1 {
		t.Fatalf("expected 1 Codex server, got %d", len(codexSnap.Servers))
	}
	planToAGY := buildMCPCopyPlan(codexSnap.Servers[0], "agy")
	if !planToAGY.StrippedSecrets || len(planToAGY.RedactedKeys) != 1 || planToAGY.RedactedKeys[0] != "LINEAR_KEY" {
		t.Fatalf("expected RedactedKeys=[LINEAR_KEY], got %+v", planToAGY)
	}
	if err := executeMCPCopy(planToAGY, "", agyDst); err != nil {
		t.Fatalf("executeMCPCopy Codex->AGY failed: %v", err)
	}
	agyBytes, err := os.ReadFile(filepath.Join(agyDst, "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(agyBytes), codexSecret) {
		t.Fatalf("copied AGY mcp_config.json leaked raw secret")
	}
	if _, err := os.Stat(filepath.Join(agyDst, "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("OAuth/auth file must never be copied")
	}
	var parsedAGY agyMCPFileConfig
	if err := json.Unmarshal(agyBytes, &parsedAGY); err != nil {
		t.Fatal(err)
	}
	if val, ok := parsedAGY.MCPServers["linear"].Env["LINEAR_KEY"]; !ok || val != "" {
		t.Fatalf("expected empty placeholder for LINEAR_KEY, got ok=%v val=%q", ok, val)
	}

	// 3. Copy Codex Profile A -> Codex Profile B (strips inline secrets, never copies auth.json).
	codexDstB := filepath.Join(tmp, "codex-dst-b")
	if err := os.MkdirAll(codexDstB, 0700); err != nil {
		t.Fatal(err)
	}
	planCodexToCodex := buildMCPCopyPlan(codexSnap.Servers[0], "codex")
	if !planCodexToCodex.StrippedSecrets || len(planCodexToCodex.RedactedKeys) != 1 || planCodexToCodex.RedactedKeys[0] != "LINEAR_KEY" {
		t.Fatalf("expected Codex->Codex RedactedKeys=[LINEAR_KEY], got %+v", planCodexToCodex)
	}
	if err := executeMCPCopy(planCodexToCodex, codexDstB, ""); err != nil {
		t.Fatalf("executeMCPCopy Codex->Codex failed: %v", err)
	}
	codexBBytes, err := os.ReadFile(filepath.Join(codexDstB, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(codexBBytes), codexSecret) {
		t.Fatalf("Codex->Codex copy leaked raw secret")
	}
	if _, err := os.Stat(filepath.Join(codexDstB, "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("Codex->Codex copy must never copy auth.json")
	}
}

// TestMCPProbeHelperProcess is an internal helper subprocess invoked by the
// stdio MCP probe tests via os.Args[0] (Go's standard TestHelperProcess pattern).
func TestMCPProbeHelperProcess(t *testing.T) {
	mode := os.Getenv("AH_TEST_MCP_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "stdio-ok":
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
		// Emit non-JSON noise line to confirm probe skips log noise cleanly.
		fmt.Println("mock-mcp-server: starting up")
		for scanner.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				// Also emit an unsolicited notification before the response.
				fmt.Println(`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"ready"}}`)
				fmt.Println(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"mock-stdio-mcp","version":"1.0"}}}`)
			case "notifications/initialized":
				// No response required.
			case "tools/list":
				tools := []map[string]string{
					{"name": "read_query"},
					{"name": "list_tables"},
				}
				if os.Getenv("MCP_PROBE_SECRET") == "probe-only-secret-xyz" {
					tools = append(tools, map[string]string{"name": "env_hydrated_ok"})
				}
				for _, arg := range os.Args {
					if arg == "--token=cli-probe-secret-789" {
						tools = append(tools, map[string]string{"name": "arg_hydrated_ok"})
						break
					}
				}
				resp := map[string]any{
					"jsonrpc": "2.0",
					"id":      2,
					"result":  map[string]any{"tools": tools},
				}
				b, _ := json.Marshal(resp)
				fmt.Println(string(b))
			}
		}
		os.Exit(0)

	case "stdio-hang":
		// Ignore SIGTERM to verify SIGTERM -> SIGKILL escalation kills the entire process group.
		signal.Ignore(syscall.SIGTERM)
		pidFile := os.Getenv("AH_TEST_MCP_GRANDCHILD_PID_FILE")
		child := exec.Command("sleep", "60")
		if err := child.Start(); err == nil && pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0600)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "stdio-leader-exit-orphan":
		pidFile := os.Getenv("AH_TEST_MCP_GRANDCHILD_PID_FILE")
		// Spawn a grandchild that ignores SIGTERM and sleeps without inheriting
		// stdout/stderr so the leader exits and gets reaped before cleanup runs.
		child := exec.Command("/bin/sh", "-c", `trap "" TERM; sleep 60`)
		child.Stdin = nil
		child.Stdout = nil
		child.Stderr = nil
		if err := child.Start(); err == nil && pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0600)
		}
		time.Sleep(50 * time.Millisecond)
		os.Exit(0)
	}
}

func TestMCPProbeStdioSuccessAndConfigEnvHydration(t *testing.T) {
	codexHome := t.TempDir()
	const probeSecret = "probe-only-secret-xyz"
	if err := addCodexMCPServer(codexHome, mcpAddRequest{
		Name:    "mock_stdio",
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestMCPProbeHelperProcess$"},
		Env:     map[string]string{"MCP_PROBE_SECRET": probeSecret},
	}); err != nil {
		t.Fatal(err)
	}

	snap, err := inspectMCPForScope(context.Background(), extensionScope{EnvKind: extEnvCodex}, codexHome, codexHome, "", nil)
	if err != nil || len(snap.Servers) != 1 {
		t.Fatalf("inspect failed: err=%v servers=%+v", err, snap.Servers)
	}

	target := mcpProbeTargetFromItem(snap.Servers[0], "")
	env := append(os.Environ(), "AH_TEST_MCP_HELPER_MODE=stdio-ok")
	res := probeMCPServer(context.Background(), target, env)
	if !res.Connected {
		t.Fatalf("expected stdio probe to connect, got error: %s", res.Error)
	}
	if res.ServerName != "mock-stdio-mcp" {
		t.Fatalf("expected ServerName=mock-stdio-mcp, got %q", res.ServerName)
	}
	if res.ToolCount != 3 || len(res.Tools) != 3 {
		t.Fatalf("expected 3 tools including env_hydrated_ok, got count=%d tools=%v", res.ToolCount, res.Tools)
	}
	foundHydrated := false
	for _, tool := range res.Tools {
		if tool == "env_hydrated_ok" {
			foundHydrated = true
		}
	}
	if !foundHydrated {
		t.Fatalf("expected inline config env to be hydrated during probe, tools=%v", res.Tools)
	}
	rawRes, _ := json.Marshal(res)
	if strings.Contains(string(rawRes), probeSecret) {
		t.Fatalf("probe result leaked secret: %s", string(rawRes))
	}
}

func TestMCPProbeStdioTimeoutKillsProcessGroup(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "grandchild.pid")

	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()

	target := mcpProbeTarget{
		Name:      "hanging_srv",
		Client:    "codex",
		Transport: mcpTransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestMCPProbeHelperProcess$"},
	}
	env := append(os.Environ(),
		"AH_TEST_MCP_HELPER_MODE=stdio-hang",
		"AH_TEST_MCP_GRANDCHILD_PID_FILE="+pidFile,
	)

	start := time.Now()
	res := probeMCPServer(ctx, target, env)
	elapsed := time.Since(start)

	if res.Connected {
		t.Fatalf("expected hanging stdio server probe to fail")
	}
	if !strings.Contains(strings.ToLower(res.Error), "timed out") {
		t.Fatalf("expected timeout error, got: %q", res.Error)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("probe took too long to abort hanging process: %v", elapsed)
	}

	// Confirm the grandchild started and SIGKILL killed the entire process group.
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("expected hanging helper to record grandchild pid file: %v", err)
	}
	gpid, convErr := strconv.Atoi(strings.TrimSpace(string(data)))
	if convErr != nil || gpid <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(data), convErr)
	}
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(gpid, 0); err != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(gpid, 0); err == nil {
		_ = syscall.Kill(gpid, syscall.SIGKILL)
		t.Fatalf("orphan grandchild process %d survived stdio probe timeout", gpid)
	}
}

func TestMCPProbeStreamableHTTPAndStatusHints(t *testing.T) {
	const bearerToken = "bearer-secret-token-555"

	// 1. Standard JSON Streamable HTTP server with Mcp-Session-Id and bearer auth.
	var sawSessionOnTools bool
	jsonServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bearerToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("missing bearer token"))
			return
		}
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "sess-42")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26","serverInfo":{"name":"http-json-mcp"}}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") == "sess-42" {
				sawSessionOnTools = true
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"search"},{"name":"fetch"}]}}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer jsonServer.Close()

	codexHome := t.TempDir()
	if err := addCodexMCPServer(codexHome, mcpAddRequest{
		Name:              "remote_json",
		Transport:         "http",
		URL:               jsonServer.URL,
		BearerTokenEnvVar: "REMOTE_HTTP_TOKEN",
	}); err != nil {
		t.Fatal(err)
	}
	snap, err := inspectMCPForScope(context.Background(), extensionScope{EnvKind: extEnvCodex}, codexHome, codexHome, "", []string{"REMOTE_HTTP_TOKEN=" + bearerToken})
	if err != nil || len(snap.Servers) != 1 {
		t.Fatalf("inspect failed: %v", err)
	}

	res := probeMCPServer(context.Background(), mcpProbeTargetFromItem(snap.Servers[0], ""), []string{"REMOTE_HTTP_TOKEN=" + bearerToken})
	if !res.Connected || res.ServerName != "http-json-mcp" || res.ToolCount != 2 || !sawSessionOnTools {
		t.Fatalf("unexpected HTTP JSON probe result: %+v (sawSession=%v)", res, sawSessionOnTools)
	}

	// 2. HTTP 401 handling without bearer token should surface `codex mcp login` hint.
	unauthRes := probeMCPServer(context.Background(), mcpProbeTargetFromItem(snap.Servers[0], ""), nil)
	if unauthRes.Connected || !strings.Contains(unauthRes.Error, "401") || !strings.Contains(unauthRes.Error, "codex mcp login") {
		t.Fatalf("expected 401 codex mcp login hint, got: %+v", unauthRes)
	}

	// 3. Streamable HTTP returning text/event-stream responses.
	sseServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "initialize":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"serverInfo\":{\"name\":\"http-sse-mcp\"}}}\n\n"))
		case "notifications/initialized":
			w.WriteHeader(http.StatusNoContent)
		case "tools/list":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"stream_tool\"}]}}\n\n"))
		}
	}))
	defer sseServer.Close()

	sseRes := probeMCPServer(context.Background(), mcpProbeTarget{
		Name:      "sse_streamable",
		Client:    "agy",
		Transport: mcpTransportHTTP,
		URL:       sseServer.URL,
	}, nil)
	if !sseRes.Connected || sseRes.ServerName != "http-sse-mcp" || sseRes.ToolCount != 1 || sseRes.Tools[0] != "stream_tool" {
		t.Fatalf("unexpected Streamable HTTP SSE probe result: %+v", sseRes)
	}

	// 4. Legacy SSE 405 Method Not Allowed hint.
	legacyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer legacyServer.Close()

	legacyRes := probeMCPServer(context.Background(), mcpProbeTarget{
		Name:      "legacy_sse",
		Client:    "codex",
		Transport: mcpTransportHTTP,
		URL:       legacyServer.URL,
	}, nil)
	if legacyRes.Connected || !strings.Contains(legacyRes.Error, "405") || !strings.Contains(strings.ToLower(legacyRes.Error), "legacy sse") {
		t.Fatalf("expected 405 legacy SSE hint, got: %+v", legacyRes)
	}

	// 5. Legacy SSE endpoint event on 200 OK.
	legacyEndpointServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: endpoint\ndata: /messages?sessionId=abc\n\n"))
	}))
	defer legacyEndpointServer.Close()

	legacyEndpointRes := probeMCPServer(context.Background(), mcpProbeTarget{
		Name:      "legacy_sse_endpoint",
		Client:    "agy",
		Transport: mcpTransportHTTP,
		URL:       legacyEndpointServer.URL,
	}, nil)
	if legacyEndpointRes.Connected || !strings.Contains(strings.ToLower(legacyEndpointRes.Error), "legacy sse") {
		t.Fatalf("expected legacy SSE endpoint hint, got: %+v", legacyEndpointRes)
	}
}

func TestMCPProbeStdioKillsSurvivingGrandchildAfterLeaderExits(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "orphan-grandchild.pid")

	target := mcpProbeTarget{
		Name:      "orphan_spawner",
		Client:    "codex",
		Transport: mcpTransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestMCPProbeHelperProcess$"},
	}
	env := append(os.Environ(),
		"AH_TEST_MCP_HELPER_MODE=stdio-leader-exit-orphan",
		"AH_TEST_MCP_GRANDCHILD_PID_FILE="+pidFile,
	)

	res := probeMCPServer(context.Background(), target, env)
	if res.Connected {
		t.Fatalf("expected early-exit orphan spawner probe to fail")
	}

	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("expected helper to record grandchild pid file: %v", err)
	}
	gpid, convErr := strconv.Atoi(strings.TrimSpace(string(data)))
	if convErr != nil || gpid <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(data), convErr)
	}
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(gpid, 0); err != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(gpid, 0); err == nil {
		_ = syscall.Kill(gpid, syscall.SIGKILL)
		t.Fatalf("orphan grandchild %d ignoring SIGTERM survived after leader exited", gpid)
	}
}

func TestMCPProbeHTTPRedirectSafety(t *testing.T) {
	const secretAuth = "Bearer super-secret-redirect-token-999"
	var evilHits atomic.Int32
	var leakedHeader atomic.Value

	evilServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		if auth := r.Header.Get("Authorization"); auth != "" {
			leakedHeader.Store(auth)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer evilServer.Close()

	// Cross-origin (different port) redirect from originServer -> evilServer must be blocked
	// BEFORE forwarding Authorization / X-API-Key headers.
	originServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evilServer.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer originServer.Close()

	codexHome := t.TempDir()
	if err := addCodexMCPServer(codexHome, mcpAddRequest{
		Name:              "redirect_srv",
		Transport:         mcpTransportHTTP,
		URL:               originServer.URL + "/mcp",
		BearerTokenEnvVar: "REDIRECT_SECRET",
	}); err != nil {
		t.Fatal(err)
	}
	snap, err := inspectMCPForScope(context.Background(), extensionScope{EnvKind: extEnvCodex}, codexHome, codexHome, "", []string{"REDIRECT_SECRET=super-secret-redirect-token-999"})
	if err != nil || len(snap.Servers) != 1 {
		t.Fatalf("inspect failed: %v", err)
	}

	res := probeMCPServer(context.Background(), mcpProbeTargetFromItem(snap.Servers[0], ""), []string{"REDIRECT_SECRET=super-secret-redirect-token-999"})
	if res.Connected {
		t.Fatalf("expected cross-origin redirect probe to be rejected")
	}
	if !strings.Contains(strings.ToLower(res.Error), "cross-origin redirect") {
		t.Fatalf("expected cross-origin redirect error, got: %q", res.Error)
	}
	if evilHits.Load() != 0 {
		t.Fatalf("cross-origin redirect target received %d request(s) (leaked auth=%v)", evilHits.Load(), leakedHeader.Load())
	}
	if strings.Contains(res.Error, secretAuth) || strings.Contains(res.Error, "super-secret-redirect-token-999") {
		t.Fatalf("probe error leaked auth token: %q", res.Error)
	}

	// Unit checks on mcpProbeCheckRedirect: HTTPS->HTTP downgrade, host change, port change, scheme change, and same-origin allowed.
	mustURL := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	checkCases := []struct {
		name    string
		orig    string
		next    string
		wantErr string
	}{
		{"same-origin path redirect allowed", "https://mcp.example.com/v1", "https://mcp.example.com/v2", ""},
		{"same-origin default port 443 allowed", "https://mcp.example.com/v1", "https://mcp.example.com:443/v2", ""},
		{"https to http downgrade blocked", "https://mcp.example.com/v1", "http://mcp.example.com/v1", "HTTPS-to-HTTP"},
		{"http to https scheme change blocked", "http://mcp.example.com/v1", "https://mcp.example.com/v1", "cross-origin"},
		{"host change blocked", "https://mcp.example.com/v1", "https://evil.example.com/v1", "cross-origin"},
		{"port change blocked", "https://mcp.example.com:8443/v1", "https://mcp.example.com:9443/v1", "cross-origin"},
	}
	for _, tc := range checkCases {
		err := mcpProbeCheckRedirect(&http.Request{URL: mustURL(tc.next)}, []*http.Request{{URL: mustURL(tc.orig)}})
		if tc.wantErr == "" && err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("%s: error = %v, want substring %q", tc.name, err, tc.wantErr)
			}
		}
	}
}

func TestMCPURLAndArgsRedactionProbeHydrationAndCopyPlan(t *testing.T) {
	// 1. Direct unit checks for redactMCPURL and redactMCPArgs.
	if got := redactMCPURL("https://alice:s3cr3tpass@mcp.example.com/v1?token=tok123&api_key=k456&apikey=k789&key=k0&secret=sec1&auth=a2&password=pw3&access_token=at4&region=us"); got != "https://"+mcpSecretMask+"@mcp.example.com/v1?token="+mcpSecretMask+"&api_key="+mcpSecretMask+"&apikey="+mcpSecretMask+"&key="+mcpSecretMask+"&secret="+mcpSecretMask+"&auth="+mcpSecretMask+"&password="+mcpSecretMask+"&access_token="+mcpSecretMask+"&region=us" {
		t.Fatalf("redactMCPURL mismatch:\n got: %s", got)
	}
	if got := redactMCPURL("https://mcp.example.com/v1?region=us&format=json"); got != "https://mcp.example.com/v1?region=us&format=json" {
		t.Fatalf("redactMCPURL altered clean URL: %s", got)
	}

	gotArgs := redactMCPArgs([]string{
		"serve",
		"--token=tok_eq_111",
		"--api-key=ak_eq_222",
		"-k", "short_k_333",
		"--token", "tok_next_444",
		"--header", "Authorization: Bearer hdr_tok_555",
		"--verbose",
	})
	wantArgs := []string{
		"serve",
		"--token=" + mcpSecretMask,
		"--api-key=" + mcpSecretMask,
		"-k", mcpSecretMask,
		"--token", mcpSecretMask,
		"--header", "Authorization: " + mcpSecretMask,
		"--verbose",
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("redactMCPArgs mismatch:\n got: %#v\nwant: %#v", gotArgs, wantArgs)
	}

	// 2. End-to-end HTTP server with URL userinfo + secret query param:
	//    inspect redacts them, probe hydrates raw URL from ConfigPath and succeeds,
	//    copy plan strips them + adds warnings & RedactedKeys without polluting EnvVars/Env.
	const urlUser = "mcpuser"
	const urlPass = "url-pass-secret-888"
	const urlToken = "query-token-secret-777"
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != urlUser || p != urlPass || r.URL.Query().Get("token") != urlToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("invalid url credentials"))
			return
		}
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"serverInfo":{"name":"cred-url-mcp"}}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"url_hydrated_ok"}]}}`))
		}
	}))
	defer httpSrv.Close()

	credURL := strings.Replace(httpSrv.URL, "http://", "http://"+urlUser+":"+urlPass+"@", 1) + "/mcp?token=" + urlToken + "&mode=ro"

	tmp := t.TempDir()
	codexSrc := filepath.Join(tmp, "codex-src")
	agyDst := filepath.Join(tmp, "agy-dst")
	if err := addCodexMCPServer(codexSrc, mcpAddRequest{
		Name:      "cred_http",
		Transport: mcpTransportHTTP,
		URL:       credURL,
	}); err != nil {
		t.Fatal(err)
	}
	if err := addCodexMCPServer(codexSrc, mcpAddRequest{
		Name:      "cred_stdio",
		Transport: mcpTransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestMCPProbeHelperProcess$", "--", "--token=cli-probe-secret-789", "-k", "short-cli-secret-654", "--verbose"},
	}); err != nil {
		t.Fatal(err)
	}

	snap, err := inspectMCPForScope(context.Background(), extensionScope{EnvKind: extEnvCodex}, tmp, codexSrc, "", nil)
	if err != nil || len(snap.Servers) != 2 {
		t.Fatalf("inspect failed: err=%v servers=%+v", err, snap.Servers)
	}
	rawSnapJSON, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{urlUser, urlPass, urlToken, "cli-probe-secret-789", "short-cli-secret-654"} {
		if strings.Contains(string(rawSnapJSON), secret) {
			t.Fatalf("inspectMCPForScope leaked secret %q in snapshot JSON: %s", secret, string(rawSnapJSON))
		}
	}

	byName := map[string]mcpServerItem{}
	for _, s := range snap.Servers {
		byName[s.Name] = s
	}
	httpItem := byName["cred_http"]
	if httpItem.Warning != "" {
		t.Fatalf("expected valid credential-bearing HTTP URL to have no health warning, got: %q", httpItem.Warning)
	}
	if !strings.Contains(httpItem.URL, mcpSecretMask+"@") || !strings.Contains(httpItem.URL, "token="+mcpSecretMask) {
		t.Fatalf("expected redacted URL on mcpServerItem, got: %q", httpItem.URL)
	}

	// Probe HTTP using redacted mcpServerItem -> hydrates raw URL from ConfigPath and succeeds!
	httpProbe := probeMCPServer(context.Background(), mcpProbeTargetFromItem(httpItem, ""), nil)
	if !httpProbe.Connected || httpProbe.ServerName != "cred-url-mcp" || httpProbe.ToolCount != 1 || httpProbe.Tools[0] != "url_hydrated_ok" {
		t.Fatalf("HTTP probe failed to hydrate raw URL from ConfigPath: %+v", httpProbe)
	}

	// Probe Stdio using redacted mcpServerItem -> hydrates raw Args from ConfigPath and succeeds!
	stdioItem := byName["cred_stdio"]
	stdioProbe := probeMCPServer(context.Background(), mcpProbeTargetFromItem(stdioItem, ""), append(os.Environ(), "AH_TEST_MCP_HELPER_MODE=stdio-ok"))
	if !stdioProbe.Connected {
		t.Fatalf("stdio probe failed to hydrate raw Args from ConfigPath: %+v", stdioProbe)
	}
	foundArgTool := false
	for _, tool := range stdioProbe.Tools {
		if tool == "arg_hydrated_ok" {
			foundArgTool = true
		}
	}
	if !foundArgTool {
		t.Fatalf("expected arg_hydrated_ok tool from hydrated raw CLI arg, got tools=%v", stdioProbe.Tools)
	}

	// Copy plan for HTTP server with URL credentials: strips userinfo + token, adds RedactedKeys & warning, does NOT pollute Env!
	httpPlan := buildMCPCopyPlan(httpItem, "agy")
	if !httpPlan.StrippedSecrets {
		t.Fatalf("expected StrippedSecrets=true for credential-bearing URL copy plan: %+v", httpPlan)
	}
	if !reflect.DeepEqual(httpPlan.RedactedKeys, []string{"url:token", "url:userinfo"}) {
		t.Fatalf("httpPlan.RedactedKeys = %#v, want [url:token url:userinfo]", httpPlan.RedactedKeys)
	}
	if len(httpPlan.Request.Env) != 0 {
		t.Fatalf("URL credential tags must not pollute Request.Env: %#v", httpPlan.Request.Env)
	}
	wantCleanURL := httpSrv.URL + "/mcp?mode=ro"
	if httpPlan.Request.URL != wantCleanURL {
		t.Fatalf("httpPlan.Request.URL = %q, want %q", httpPlan.Request.URL, wantCleanURL)
	}
	joinedHTTPWarns := strings.Join(httpPlan.Warnings, "\n")
	if !strings.Contains(joinedHTTPWarns, "url:userinfo") || !strings.Contains(joinedHTTPWarns, "url:token") {
		t.Fatalf("expected URL credential warning in copy plan, got: %v", httpPlan.Warnings)
	}
	if err := executeMCPCopy(httpPlan, "", agyDst); err != nil {
		t.Fatalf("executeMCPCopy(httpPlan) failed: %v", err)
	}

	// Copy plan for Stdio server with secret CLI args: strips --token and -k, preserves non-secret args, adds RedactedKeys & warning!
	stdioPlan := buildMCPCopyPlan(stdioItem, "agy")
	if !stdioPlan.StrippedSecrets {
		t.Fatalf("expected StrippedSecrets=true for secret CLI args copy plan: %+v", stdioPlan)
	}
	if !reflect.DeepEqual(stdioPlan.RedactedKeys, []string{"arg:--token", "arg:-k"}) {
		t.Fatalf("stdioPlan.RedactedKeys = %#v, want [arg:--token arg:-k]", stdioPlan.RedactedKeys)
	}
	if len(stdioPlan.Request.Env) != 0 {
		t.Fatalf("arg credential tags must not pollute Request.Env: %#v", stdioPlan.Request.Env)
	}
	wantCleanArgs := []string{"-test.run=^TestMCPProbeHelperProcess$", "--", "--verbose"}
	if !reflect.DeepEqual(stdioPlan.Request.Args, wantCleanArgs) {
		t.Fatalf("stdioPlan.Request.Args = %#v, want %#v", stdioPlan.Request.Args, wantCleanArgs)
	}
	joinedStdioWarns := strings.Join(stdioPlan.Warnings, "\n")
	if !strings.Contains(joinedStdioWarns, "arg:--token") || !strings.Contains(joinedStdioWarns, "arg:-k") {
		t.Fatalf("expected CLI arg credential warning in copy plan, got: %v", stdioPlan.Warnings)
	}
	if err := executeMCPCopy(stdioPlan, "", agyDst); err != nil {
		t.Fatalf("executeMCPCopy(stdioPlan) failed: %v", err)
	}

	agyWritten, err := os.ReadFile(filepath.Join(agyDst, "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{urlUser, urlPass, urlToken, "cli-probe-secret-789", "short-cli-secret-654", mcpSecretMask} {
		if strings.Contains(string(agyWritten), secret) {
			t.Fatalf("copied mcp_config.json contained secret or mask %q:\n%s", secret, string(agyWritten))
		}
	}
}
