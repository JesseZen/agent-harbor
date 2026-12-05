package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func writeExecScript(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0700); err != nil {
		t.Fatalf("write script %s: %v", path, err)
	}
}

func findBridgeByID(t *testing.T, bridges []hookBridgeItem, id string) hookBridgeItem {
	t.Helper()
	for _, b := range bridges {
		if b.ID == id {
			return b
		}
	}
	t.Fatalf("bridge %q not found in %+v", id, bridges)
	return hookBridgeItem{}
}

func TestInspectHookSystemBridgesCodexStates(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "bridge-home")
	userHome := filepath.Join(tmp, "home")
	codexHome := filepath.Join(tmp, "profiles", "p1", "codex")
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(userHome, 0700); err != nil {
		t.Fatal(err)
	}

	fakeHerdr := filepath.Join(binDir, "herdr")
	writeExecScript(t, fakeHerdr, `#!/bin/sh
if [ "$1" = "integration" ] && [ "$2" = "status" ]; then
  if [ -f "$CODEX_HOME/.herdr-installed" ]; then
    echo "codex: current"
  else
    echo "codex: not installed"
  fi
  exit 0
fi
exit 0
`)
	fakeCodex := filepath.Join(binDir, "codex")
	writeExecScript(t, fakeCodex, `#!/bin/sh
if [ "$1" = "--version" ]; then echo 'codex-cli 0.174.0'; exit 0; fi
if [ "$1" = "features" ] && [ "$2" = "list" ]; then
  echo "tui_extensions_statusline  experimental  false"
  exit 0
fi
exit 0
`)

	env := []string{
		"HOME=" + userHome,
		"PATH=" + binDir + ":/usr/bin:/bin",
		"CODEX_HOME=" + codexHome,
	}
	scope := extensionScope{EnvKind: extEnvCodex}

	// 1. Not installed yet + missing isolated statusline stub + default notifications (off).
	bridges := inspectHookSystemBridges(context.Background(), scope, root, fakeHerdr, fakeCodex, codexHome, "", env, profileIsolated)
	idBridge := findBridgeByID(t, bridges, hookBridgeIDHerdrIdentityCodex)
	if idBridge.Status != "not_installed" || !idBridge.Fixable {
		t.Fatalf("expected codex identity not_installed+fixable, got %+v", idBridge)
	}
	slBridge := findBridgeByID(t, bridges, hookBridgeIDHarborStatusCodex)
	if slBridge.Status != "not_installed" || !slBridge.Fixable {
		t.Fatalf("expected codex statusline not_installed+fixable, got %+v", slBridge)
	}
	notifBridge := findBridgeByID(t, bridges, hookBridgeIDHerdrNotifications)
	if notifBridge.Status != "disabled" || !strings.Contains(notifBridge.Summary, "Toast: off") {
		t.Fatalf("expected default notifications disabled/off, got %+v", notifBridge)
	}

	// 2. Installed in Herdr, but features.hooks = false in config.toml.
	if err := os.WriteFile(filepath.Join(codexHome, ".herdr-installed"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("[features]\nhooks = false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bridges = inspectHookSystemBridges(context.Background(), scope, root, fakeHerdr, fakeCodex, codexHome, "", env, profileIsolated)
	idBridge = findBridgeByID(t, bridges, hookBridgeIDHerdrIdentityCodex)
	if idBridge.Status != "disabled" || !idBridge.Fixable {
		t.Fatalf("expected codex identity disabled+fixable, got %+v", idBridge)
	}

	// 3. Ready: features.hooks = true + isolated statusline stub + configured notifications.
	readyConfig := "[features]\nhooks = true\n\n[mcp_servers.agent_harbor_statusline]\ncommand = \"/usr/local/bin/ah\"\nenabled = false\n"
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(readyConfig), 0600); err != nil {
		t.Fatal(err)
	}
	prefs := defaultShortcuts()
	prefs.ToastDelivery = "system"
	prefs.ToastDelaySeconds = 5
	prefs.SoundEnabled = true
	prefsBytes, _ := json.Marshal(prefs)
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shortcuts.json"), prefsBytes, 0600); err != nil {
		t.Fatal(err)
	}

	bridges = inspectHookSystemBridges(context.Background(), scope, root, fakeHerdr, fakeCodex, codexHome, "", env, profileIsolated)
	idBridge = findBridgeByID(t, bridges, hookBridgeIDHerdrIdentityCodex)
	if idBridge.Status != "ready" || idBridge.Fixable {
		t.Fatalf("expected codex identity ready, got %+v", idBridge)
	}
	slBridge = findBridgeByID(t, bridges, hookBridgeIDHarborStatusCodex)
	if slBridge.Status != "ready" || slBridge.Fixable {
		t.Fatalf("expected codex statusline ready, got %+v", slBridge)
	}
	notifBridge = findBridgeByID(t, bridges, hookBridgeIDHerdrNotifications)
	if notifBridge.Status != "ready" || !strings.Contains(notifBridge.Summary, "Toast: system") || !strings.Contains(notifBridge.Summary, "Delay: 5s") || !strings.Contains(notifBridge.Summary, "Sound: on") {
		t.Fatalf("expected configured notifications ready summary, got %+v", notifBridge)
	}
}

func TestInspectHookSystemBridgesAGYAndShared(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "bridge-home")
	userHome := filepath.Join(tmp, "home")
	agyConfig := agyConfigDirectory(userHome)
	binDir := filepath.Join(tmp, "bin")
	emptyPathDir := filepath.Join(tmp, "empty-bin")
	if err := os.MkdirAll(filepath.Join(agyConfig, "hooks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptyPathDir, 0700); err != nil {
		t.Fatal(err)
	}

	fakeHerdr := filepath.Join(binDir, "herdr")
	writeExecScript(t, fakeHerdr, `#!/bin/sh
if [ "$1" = "integration" ] && [ "$2" = "status" ]; then
  echo "antigravity-cli: current"
  echo "codex: current"
  exit 0
fi
exit 0
`)
	fakePython := filepath.Join(binDir, "python3")
	writeExecScript(t, fakePython, "#!/bin/sh\nexit 0\n")

	// 1. AGY missing hook script & hooks.json -> not_installed + fixable.
	envWithPy := []string{
		"HOME=" + userHome,
		"PATH=" + binDir + ":/usr/bin:/bin",
		"ANTIGRAVITY_CLI_CONFIG_DIR=" + agyConfig,
	}
	bridges := inspectHookSystemBridges(context.Background(), extensionScope{EnvKind: extEnvAGY}, root, fakeHerdr, "", "", agyConfig, envWithPy, profileExisting)
	agyID := findBridgeByID(t, bridges, hookBridgeIDHerdrIdentityAGY)
	if agyID.Status != "not_installed" || !agyID.Fixable {
		t.Fatalf("expected AGY identity not_installed+fixable, got %+v", agyID)
	}

	// 2. Missing python3 on PATH -> missing_dep (not auto-fixable).
	envNoPy := []string{
		"HOME=" + userHome,
		"PATH=" + emptyPathDir,
		"ANTIGRAVITY_CLI_CONFIG_DIR=" + agyConfig,
	}
	bridges = inspectHookSystemBridges(context.Background(), extensionScope{EnvKind: extEnvAGY}, root, fakeHerdr, "", "", agyConfig, envNoPy, profileExisting)
	agyID = findBridgeByID(t, bridges, hookBridgeIDHerdrIdentityAGY)
	if agyID.Status != "missing_dep" || agyID.Fixable {
		t.Fatalf("expected AGY missing_dep without python3, got %+v", agyID)
	}

	// 3. Ready AGY identity + chained user statusLine script check (missing vs valid).
	stateScript := filepath.Join(agyConfig, "hooks", "herdr-agent-state.sh")
	writeExecScript(t, stateScript, "#!/bin/sh\necho '{}'\n")
	hookJSON, _ := json.Marshal(map[string]any{
		"Herdr": map[string]any{
			"PreInvocation": []map[string]any{
				{"type": "command", "command": "bash " + shellQuote(stateScript) + " session"},
			},
		},
	})
	if err := os.WriteFile(filepath.Join(agyConfig, "hooks.json"), hookJSON, 0600); err != nil {
		t.Fatal(err)
	}

	// Missing chained statusLine script should surface as error.
	settingsPath := filepath.Join(agyConfig, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"statusLine":{"type":"command","command":"./missing-statusline.sh"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	bridges = inspectHookSystemBridges(context.Background(), extensionScope{EnvKind: extEnvAGY}, root, fakeHerdr, "", "", agyConfig, envWithPy, profileExisting)
	agyID = findBridgeByID(t, bridges, hookBridgeIDHerdrIdentityAGY)
	if agyID.Status != "ready" {
		t.Fatalf("expected AGY identity ready, got %+v", agyID)
	}
	agySL := findBridgeByID(t, bridges, hookBridgeIDHarborStatusAGY)
	if agySL.Status != "error" || !strings.Contains(agySL.Summary, "script not found") {
		t.Fatalf("expected AGY statusline error for missing chained script, got %+v", agySL)
	}

	// Valid chained statusLine script -> ready.
	writeExecScript(t, filepath.Join(agyConfig, "missing-statusline.sh"), "#!/bin/sh\necho ok\n")
	bridges = inspectHookSystemBridges(context.Background(), extensionScope{EnvKind: extEnvShared}, root, fakeHerdr, "", "", agyConfig, envWithPy, profileExisting)
	if len(bridges) != 5 {
		t.Fatalf("expected 5 bridges for shared scope (2 codex + 2 agy + 1 notifications), got %d", len(bridges))
	}
	agySL = findBridgeByID(t, bridges, hookBridgeIDHarborStatusAGY)
	if agySL.Status != "ready" || !strings.Contains(agySL.Summary, "chaining user") {
		t.Fatalf("expected AGY statusline ready with chained command, got %+v", agySL)
	}
}

func TestRepairHookBridgeCodexAndAGY(t *testing.T) {
	stubStatusLineCapability(t)
	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "home")
	codexHome := filepath.Join(tmp, "codex-isolated")
	agyConfig := agyConfigDirectory(userHome)
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}

	// Pre-populate config.toml with unrelated section + hooks = false to test lossless TOML update.
	origTOML := "model = \"gpt-5\"\n\n[features]\n# keep comment\nhooks = false\nother_flag = true\n\n[mcp_servers.keepme]\ncommand = \"echo\"\n"
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(origTOML), 0600); err != nil {
		t.Fatal(err)
	}

	fakeHerdr := filepath.Join(binDir, "herdr")
	writeExecScript(t, fakeHerdr, `#!/bin/sh
if [ "$1" = "integration" ] && [ "$2" = "install" ] && [ "$3" = "codex" ]; then
  touch "$CODEX_HOME/.codex-ok"
  exit 0
fi
if [ "$1" = "integration" ] && [ "$2" = "install" ] && [ "$3" = "antigravity-cli" ]; then
  mkdir -p "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks"
  printf '#!/bin/sh\necho "{}"\n' > "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks/herdr-agent-state.sh"
  chmod 0700 "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks/herdr-agent-state.sh"
  printf '{"Herdr":{"PreInvocation":[{"type":"command","command":"bash '"'"'%s'"'"' session"}]}}\n' "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks/herdr-agent-state.sh" > "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks.json"
  touch "$ANTIGRAVITY_CLI_CONFIG_DIR/.agy-ok"
  exit 0
fi
if [ "$1" = "integration" ] && [ "$2" = "status" ]; then
  if [ -n "$CODEX_HOME" ] && [ -f "$CODEX_HOME/.codex-ok" ]; then
    echo "codex: current"
  else
    echo "codex: not installed"
  fi
  if [ -n "$ANTIGRAVITY_CLI_CONFIG_DIR" ] && [ -f "$ANTIGRAVITY_CLI_CONFIG_DIR/.agy-ok" ]; then
    echo "antigravity-cli: current"
  else
    echo "antigravity-cli: not installed"
  fi
  exit 0
fi
exit 1
`)
	writeExecScript(t, filepath.Join(binDir, "python3"), "#!/bin/sh\nexit 0\n")

	env := []string{
		"HOME=" + userHome,
		"PATH=" + binDir + ":/usr/bin:/bin",
		"CODEX_HOME=" + codexHome,
		"ANTIGRAVITY_CLI_CONFIG_DIR=" + agyConfig,
	}
	codexEnv := &profileClientEnvironment{
		Kind:        profileIsolated,
		Home:        codexHome,
		Environment: env,
	}

	// Repair Codex identity hook: should install and flip features.hooks = true losslessly.
	if err := repairHookBridge(context.Background(), hookBridgeIDHerdrIdentityCodex, extensionScope{EnvKind: extEnvCodex}, fakeHerdr, codexEnv, "", env); err != nil {
		t.Fatalf("repair codex identity bridge: %v", err)
	}
	updatedTOML, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(updatedTOML)
	if !strings.Contains(text, "hooks = true") || !strings.Contains(text, "other_flag = true") || !strings.Contains(text, "[mcp_servers.keepme]") {
		t.Fatalf("unexpected updated config.toml:\n%s", text)
	}

	// Repair Codex isolated statusline stub.
	if err := repairHookBridge(context.Background(), hookBridgeIDHarborStatusCodex, extensionScope{EnvKind: extEnvCodex}, fakeHerdr, codexEnv, "", env); err != nil {
		t.Fatalf("repair codex statusline stub: %v", err)
	}
	present, hasTransport, _, err := inspectCodexStatusLineStub(codexHome)
	if err != nil || !present || !hasTransport {
		t.Fatalf("expected repaired statusline stub, got present=%v transport=%v err=%v", present, hasTransport, err)
	}

	// Repair AGY identity hook.
	if err := repairHookBridge(context.Background(), hookBridgeIDHerdrIdentityAGY, extensionScope{EnvKind: extEnvAGY}, fakeHerdr, nil, agyConfig, env); err != nil {
		t.Fatalf("repair AGY identity bridge: %v", err)
	}
	ready, err := agyIntegrationReady(fakeHerdr, agyConfig, env)
	if err != nil || !ready {
		t.Fatalf("expected AGY integration ready after repair, got ready=%v err=%v", ready, err)
	}
}

func TestScanClientHooksAGYAndCodexParsingAndProtection(t *testing.T) {
	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "home")
	agyConfig := agyConfigDirectory(userHome)
	codexHome := filepath.Join(tmp, "codex-home")
	projectDir := filepath.Join(tmp, "repo")
	binDir := filepath.Join(tmp, "bin")

	writeExecScript(t, filepath.Join(agyConfig, "scripts", "guard.sh"), "#!/bin/sh\necho '{\"decision\":\"allow\"}'\n")
	writeExecScript(t, filepath.Join(projectDir, ".agents", "scripts", "remind.sh"), "#!/bin/sh\necho '{}'\n")
	writeExecScript(t, filepath.Join(agyConfig, "plugins", "enabled-plug", "check.sh"), "#!/bin/sh\necho '{}'\n")
	writeExecScript(t, filepath.Join(codexHome, "scripts", "audit.sh"), "#!/bin/sh\necho '{}'\n")
	writeExecScript(t, filepath.Join(binDir, "my-lint"), "#!/bin/sh\necho '{}'\n")

	// AGY global hooks.json with Herdr (must be skipped!), flat + matcher-grouped + missing script warning.
	agyGlobalJSON := `{
  "Herdr": {
    "PreInvocation": [
      {"type": "command", "command": "bash '/tmp/herdr-agent-state.sh' session"}
    ]
  },
  "my-guard": {
    "enabled": true,
    "PreToolUse": [
      {
        "matcher": "run_command",
        "hooks": [
          {"type": "command", "command": "./scripts/guard.sh", "timeout": 7}
        ]
      }
    ],
    "SessionStart": [
      {"type": "command", "command": "./scripts/does-not-exist.sh"}
    ]
  }
}`
	if err := os.WriteFile(filepath.Join(agyConfig, "hooks.json"), []byte(agyGlobalJSON), 0600); err != nil {
		t.Fatal(err)
	}

	// AGY project hooks.json
	if err := os.MkdirAll(filepath.Join(projectDir, ".agents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".agents", "hooks.json"), []byte(`{
  "proj-hook": {
    "enabled": false,
    "Stop": [{"type": "command", "command": "./scripts/remind.sh"}]
  }
}`), 0600); err != nil {
		t.Fatal(err)
	}

	// AGY plugins: one enabled, one disabled via config.json, one disabled via plugin.json.
	enabledPlugDir := filepath.Join(agyConfig, "plugins", "enabled-plug")
	if err := os.WriteFile(filepath.Join(enabledPlugDir, "plugin.json"), []byte(`{"name":"TeamKit"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(enabledPlugDir, "hooks.json"), []byte(`{
  "plug-lint": {
    "PostToolUse": [{"matcher": "edit_file", "hooks": [{"type": "command", "command": "./check.sh"}]}]
  }
}`), 0600); err != nil {
		t.Fatal(err)
	}

	disabledByCfgDir := filepath.Join(agyConfig, "plugins", "off-by-config")
	if err := os.MkdirAll(disabledByCfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disabledByCfgDir, "hooks.json"), []byte(`{"should-not-appear":{"Stop":[{"command":"echo {}"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyConfig, "config.json"), []byte(`{"plugins":{"off-by-config":{"enabled":false}}}`), 0600); err != nil {
		t.Fatal(err)
	}

	disabledByManifestDir := filepath.Join(projectDir, ".agents", "plugins", "off-by-manifest")
	if err := os.MkdirAll(disabledByManifestDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disabledByManifestDir, "plugin.json"), []byte(`{"name":"OffManifest","disabled":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disabledByManifestDir, "hooks.json"), []byte(`{"should-not-appear-2":{"Stop":[{"command":"echo {}"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}

	// Codex hooks.json with Herdr system hook (must be skipped!) and custom hooks.
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	codexJSON := `{
  "hooks": {
    "SessionStart": [
      {
        "matcher": "startup|resume",
        "hooks": [
          {"type": "command", "command": "bash '/path/to/herdr-agent-state.sh' session"},
          {"type": "command", "command": "./scripts/audit.sh", "statusMessage": "codex-audit", "timeout": 12}
        ]
      }
    ]
  }
}`
	if err := os.WriteFile(filepath.Join(codexHome, "hooks.json"), []byte(codexJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projectDir, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".codex", "hooks.json"), []byte(`{
  "hooks": {
    "PostToolUse": [
      {"type": "command", "command": "my-lint --check", "name": "proj-lint"}
    ]
  }
}`), 0600); err != nil {
		t.Fatal(err)
	}

	env := []string{"HOME=" + userHome, "PATH=" + binDir + ":/usr/bin:/bin"}
	scope := extensionScope{EnvKind: extEnvShared, ProjectDir: projectDir}
	items, warnings := scanClientHooksForScope(scope, userHome, codexHome, agyConfig, env)
	if len(warnings) != 0 {
		t.Fatalf("unexpected scan warnings: %v", warnings)
	}

	byKey := map[string]clientHookItem{}
	for _, it := range items {
		if strings.EqualFold(it.Name, "Herdr") || strings.Contains(it.Command, "herdr-agent-state") {
			t.Fatalf("Herdr system hook should be skipped from client hooks list: %+v", it)
		}
		if strings.HasPrefix(it.Name, "should-not-appear") {
			t.Fatalf("disabled plugin hook should not appear: %+v", it)
		}
		byKey[it.Client+":"+it.Name+":"+it.Event] = it
	}

	guard, ok := byKey["agy:my-guard:PreToolUse"]
	if !ok || guard.Matcher != "run_command" || !guard.Enabled || !guard.Toggleable || guard.ReadOnly || guard.Warning != "" || guard.TimeoutSeconds != 7 {
		t.Fatalf("unexpected AGY my-guard PreToolUse: %+v", guard)
	}
	missing, ok := byKey["agy:my-guard:SessionStart"]
	if !ok || missing.Warning == "" || !strings.Contains(missing.Warning, "script not found") {
		t.Fatalf("expected missing script warning on my-guard SessionStart, got %+v", missing)
	}
	proj, ok := byKey["agy:proj-hook:Stop"]
	if !ok || proj.Enabled || proj.Source != "project" || proj.Warning != "" {
		t.Fatalf("unexpected AGY proj-hook Stop: %+v", proj)
	}
	plug, ok := byKey["agy:plug-lint:PostToolUse"]
	if !ok || plug.Source != "Plugin:TeamKit" || !plug.ReadOnly || plug.Toggleable || plug.Warning != "" {
		t.Fatalf("unexpected AGY plugin hook: %+v", plug)
	}
	codexAudit, ok := byKey["codex:codex-audit:SessionStart"]
	if !ok || codexAudit.Matcher != "startup|resume" || codexAudit.Warning != "" || codexAudit.TimeoutSeconds != 12 {
		t.Fatalf("unexpected Codex audit hook: %+v", codexAudit)
	}
	codexProj, ok := byKey["codex:proj-lint:PostToolUse"]
	if !ok || codexProj.Source != "project" || codexProj.Warning != "" || codexProj.ResolvedBinary == "" {
		t.Fatalf("unexpected Codex project hook: %+v", codexProj)
	}
}

func TestCheckHookCommandHealth(t *testing.T) {
	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "home")
	hooksDir := filepath.Join(tmp, "hooks-dir")
	binDir := filepath.Join(tmp, "bin")

	writeExecScript(t, filepath.Join(hooksDir, "scripts", "ok.sh"), "#!/bin/sh\necho '{}'\n")
	if err := os.WriteFile(filepath.Join(hooksDir, "scripts", "noexec.sh"), []byte("#!/bin/sh\necho '{}'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeExecScript(t, filepath.Join(userHome, "my-hook.sh"), "#!/bin/sh\necho '{}'\n")
	writeExecScript(t, filepath.Join(binDir, "custom-tool"), "#!/bin/sh\necho '{}'\n")

	env := []string{"HOME=" + userHome, "PATH=" + binDir + ":/usr/bin:/bin"}

	if ok, warn := checkHookCommandHealth("./scripts/ok.sh --flag", hooksDir, userHome, env); !ok || warn != "" {
		t.Fatalf("expected relative executable OK, got ok=%v warn=%q", ok, warn)
	}
	if ok, warn := checkHookCommandHealth("./scripts/noexec.sh", hooksDir, userHome, env); ok || !strings.Contains(warn, "not executable") {
		t.Fatalf("expected non-executable warning, got ok=%v warn=%q", ok, warn)
	}
	if ok, warn := checkHookCommandHealth("./scripts/missing.sh", hooksDir, userHome, env); ok || !strings.Contains(warn, "script not found") {
		t.Fatalf("expected missing script warning, got ok=%v warn=%q", ok, warn)
	}
	if ok, warn := checkHookCommandHealth("~/my-hook.sh", hooksDir, userHome, env); !ok || warn != "" {
		t.Fatalf("expected tilde script OK, got ok=%v warn=%q", ok, warn)
	}
	if ok, warn := checkHookCommandHealth("custom-tool arg1", hooksDir, userHome, env); !ok || warn != "" {
		t.Fatalf("expected PATH command OK, got ok=%v warn=%q", ok, warn)
	}
	if ok, warn := checkHookCommandHealth("definitely-missing-cmd-xyz", hooksDir, userHome, env); ok || !strings.Contains(warn, "not found on PATH") {
		t.Fatalf("expected missing PATH command warning, got ok=%v warn=%q", ok, warn)
	}
	// Interpreter invoking non-executable script file is valid if file exists, invalid if missing.
	if ok, warn := checkHookCommandHealth("sh ./scripts/noexec.sh", hooksDir, userHome, env); !ok || warn != "" {
		t.Fatalf("expected sh + existing non-exec script OK, got ok=%v warn=%q", ok, warn)
	}
	if ok, warn := checkHookCommandHealth("sh ./scripts/absent.sh", hooksDir, userHome, env); ok || !strings.Contains(warn, "script not found") {
		t.Fatalf("expected sh + missing script warning, got ok=%v warn=%q", ok, warn)
	}
}

func TestToggleAndRemoveAGYHooksLosslessAndHerdrProtected(t *testing.T) {
	tmp := t.TempDir()
	hooksPath := filepath.Join(tmp, "hooks.json")
	initial := `{
  "Herdr": {
    "PreInvocation": [
      {"type": "command", "command": "bash '/tmp/herdr-agent-state.sh' session"}
    ]
  },
  "my-hook": {
    "customMeta": {"owner": "team-a"},
    "SessionStart": [
      {"type": "command", "command": "echo '{}'"}
    ]
  },
  "other-hook": {
    "enabled": true,
    "Stop": [
      {"type": "command", "command": "echo '{}'"}
    ]
  }
}
`
	if err := os.WriteFile(hooksPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}

	// Refuse toggling or removing Herdr (case-insensitive).
	if err := toggleAGYHookEnabled(hooksPath, "Herdr", false); err == nil {
		t.Fatal("expected refusal toggling Herdr")
	}
	if err := toggleAGYHookEnabled(hooksPath, "herdr", false); err == nil {
		t.Fatal("expected refusal toggling herdr")
	}
	if err := removeClientHook(hooksPath, "Herdr"); err == nil {
		t.Fatal("expected refusal removing Herdr")
	}

	// Toggle my-hook off and verify customMeta + sibling hooks + Herdr remain untouched.
	if err := toggleAGYHookEnabled(hooksPath, "my-hook", false); err != nil {
		t.Fatalf("toggle off: %v", err)
	}
	raw, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal toggled hooks.json: %v", err)
	}
	if parsed["my-hook"]["enabled"] != false {
		t.Fatalf("expected my-hook enabled=false, got %v", parsed["my-hook"]["enabled"])
	}
	if parsed["my-hook"]["customMeta"] == nil {
		t.Fatalf("expected customMeta preserved losslessly, got %+v", parsed["my-hook"])
	}
	if parsed["Herdr"] == nil || parsed["other-hook"] == nil {
		t.Fatalf("expected Herdr and other-hook preserved, got keys %+v", parsed)
	}

	// Remove other-hook and verify Herdr + my-hook remain.
	if err := removeClientHook(hooksPath, "other-hook"); err != nil {
		t.Fatalf("remove other-hook: %v", err)
	}
	raw, _ = os.ReadFile(hooksPath)
	parsed = nil
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if _, exists := parsed["other-hook"]; exists {
		t.Fatal("other-hook should be removed")
	}
	if parsed["Herdr"] == nil || parsed["my-hook"] == nil {
		t.Fatal("Herdr and my-hook must remain after removing other-hook")
	}
}

func TestInstallHookTemplatesNoClobberAndDryRunPass(t *testing.T) {
	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "home")
	if err := os.MkdirAll(userHome, 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + userHome, "PATH=/usr/bin:/bin"}

	// AGY templates
	agyPath := filepath.Join(tmp, "agy-hooks.json")
	if err := os.WriteFile(agyPath, []byte(`{"Herdr":{"PreInvocation":[{"type":"command","command":"bash '/tmp/herdr-agent-state.sh' session"}]},"existing-user":{"Stop":[{"type":"command","command":"echo '{}'"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	agyTemplates := hookTemplatesForClient(agyClient)
	if len(agyTemplates) != 4 {
		t.Fatalf("expected 4 AGY templates, got %d", len(agyTemplates))
	}
	for _, tmpl := range agyTemplates {
		if err := installHookTemplate(agyPath, tmpl); err != nil {
			t.Fatalf("install AGY template %s: %v", tmpl.ID, err)
		}
		// Installing duplicate must fail without clobbering.
		if err := installHookTemplate(agyPath, tmpl); err == nil {
			t.Fatalf("expected duplicate install error for %s", tmpl.ID)
		}
	}

	raw, _ := os.ReadFile(agyPath)
	var agyDoc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &agyDoc); err != nil {
		t.Fatal(err)
	}
	if _, ok := agyDoc["Herdr"]; !ok {
		t.Fatal("Herdr entry was clobbered")
	}
	if _, ok := agyDoc["existing-user"]; !ok {
		t.Fatal("existing-user entry was clobbered")
	}

	// Verify every AGY template passes dryRunClientHook with ValidJSON == true.
	for _, tmpl := range agyTemplates {
		res := dryRunClientHook(context.Background(), clientHookItem{
			Name:       tmpl.Name,
			Client:     agyClient,
			Event:      tmpl.Event,
			Matcher:    tmpl.Matcher,
			Type:       "command",
			Command:    tmpl.Command,
			ConfigPath: agyPath,
		}, userHome, env)
		if res.ExitCode != 0 || !res.ValidJSON || res.TimedOut {
			t.Fatalf("AGY template %s dry-run failed: %+v", tmpl.ID, res)
		}
	}

	// Codex templates
	codexPath := filepath.Join(tmp, "codex-hooks.json")
	if err := os.WriteFile(codexPath, []byte(`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"bash '/tmp/herdr-agent-state.sh' session"}]}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	codexTemplates := hookTemplatesForClient("codex")
	if len(codexTemplates) != 3 {
		t.Fatalf("expected 3 Codex templates, got %d", len(codexTemplates))
	}
	for _, tmpl := range codexTemplates {
		if err := installHookTemplate(codexPath, tmpl); err != nil {
			t.Fatalf("install Codex template %s: %v", tmpl.ID, err)
		}
		res := dryRunClientHook(context.Background(), clientHookItem{
			Name:       tmpl.Name,
			Client:     "codex",
			Event:      tmpl.Event,
			Matcher:    tmpl.Matcher,
			Type:       "command",
			Command:    tmpl.Command,
			ConfigPath: codexPath,
		}, userHome, env)
		if res.ExitCode != 0 || !res.ValidJSON || res.TimedOut {
			t.Fatalf("Codex template %s dry-run failed: %+v", tmpl.ID, res)
		}
	}
	codexRaw, _ := os.ReadFile(codexPath)
	if !strings.Contains(string(codexRaw), "herdr-agent-state.sh") {
		t.Fatal("Codex Herdr hook was clobbered")
	}
}

func TestDryRunClientHookContractsAndTimeoutKillsProcessGroup(t *testing.T) {
	tmp := t.TempDir()
	hooksDir := filepath.Join(tmp, "hooks-root")
	hooksPath := filepath.Join(hooksDir, "hooks.json")
	if err := os.MkdirAll(hooksDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hooksPath, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + tmp, "PATH=/usr/bin:/bin"}

	// 1. Valid AGY PreToolUse contract: verify stdin camelCase JSON and working directory == hooksDir.
	capturedStdin := filepath.Join(tmp, "stdin.json")
	capturedPwd := filepath.Join(tmp, "pwd.txt")
	writeExecScript(t, filepath.Join(hooksDir, "check.sh"), `#!/bin/sh
cat > `+shellQuote(capturedStdin)+`
pwd > `+shellQuote(capturedPwd)+`
printf '{"decision":"ask","reason":"needs user review"}\n'
`)
	res := dryRunClientHook(context.Background(), clientHookItem{
		Name:       "guard",
		Client:     agyClient,
		Event:      "PreToolUse",
		Matcher:    "run_command",
		Type:       "command",
		Command:    "./check.sh",
		ConfigPath: hooksPath,
	}, tmp, env)
	if res.ExitCode != 0 || !res.ValidJSON || !strings.Contains(res.ContractNote, "decision=ask") {
		t.Fatalf("unexpected valid AGY dry-run result: %+v", res)
	}
	stdinBytes, err := os.ReadFile(capturedStdin)
	if err != nil {
		t.Fatal(err)
	}
	var stdinObj map[string]any
	if err := json.Unmarshal(stdinBytes, &stdinObj); err != nil {
		t.Fatalf("synthetic stdin not JSON: %v", err)
	}
	if stdinObj["hookEventName"] != "PreToolUse" || stdinObj["conversationId"] == "" || stdinObj["toolCall"] == nil {
		t.Fatalf("unexpected AGY synthetic stdin payload: %+v", stdinObj)
	}
	pwdBytes, _ := os.ReadFile(capturedPwd)
	wantDir, _ := filepath.EvalSymlinks(hooksDir)
	gotDir, _ := filepath.EvalSymlinks(strings.TrimSpace(string(pwdBytes)))
	if gotDir != wantDir {
		t.Fatalf("expected cmd.Dir %q, got %q", wantDir, gotDir)
	}

	// 2. Invalid JSON warning.
	badRes := dryRunClientHook(context.Background(), clientHookItem{
		Name:       "noisy",
		Client:     agyClient,
		Event:      "SessionStart",
		Type:       "command",
		Command:    `printf 'not-valid-json\n'`,
		ConfigPath: hooksPath,
	}, tmp, env)
	if badRes.ExitCode != 0 || badRes.ValidJSON || !strings.Contains(badRes.ContractNote, "not a valid JSON") {
		t.Fatalf("expected invalid JSON warning, got %+v", badRes)
	}

	// 3. Timeout kills entire child process group (including background sleep child).
	childPIDFile := filepath.Join(tmp, "child.pid")
	timeoutCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	toRes := dryRunClientHook(timeoutCtx, clientHookItem{
		Name:       "hang",
		Client:     agyClient,
		Event:      "PreToolUse",
		Type:       "command",
		Command:    `sleep 30 & echo $! > ` + shellQuote(childPIDFile) + `; wait`,
		ConfigPath: hooksPath,
	}, tmp, env)
	if !toRes.TimedOut || toRes.ExitCode != -1 {
		t.Fatalf("expected timed out dry-run result, got %+v", toRes)
	}
	pidRaw, err := os.ReadFile(childPIDFile)
	if err != nil {
		t.Fatalf("expected child PID file to be written before timeout: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(pidRaw)))
	if err != nil || childPID <= 1 {
		t.Fatalf("invalid child PID %q", string(pidRaw))
	}
	// Poll briefly for OS reap after SIGTERM/SIGKILL to the process group.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(childPID, 0); err != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := syscall.Kill(childPID, 0); err == nil {
		_ = syscall.Kill(childPID, syscall.SIGKILL)
		t.Fatalf("expected background child pid %d to be killed with process group on timeout", childPID)
	}
}

func TestObserveWorkspaceHooksFastPathZeroOverheadAndLiveDispatch(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "bridge-home")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)

	// Start a counting fake Herdr unix socket in a short path (<104 bytes on macOS).
	sockDir, err := os.MkdirTemp("/tmp", "ah-wh-*")
	if err != nil {
		t.Fatalf("mkdirtemp sock dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "h.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	var rpcCalls atomic.Int32
	var stateMu sync.Mutex
	curStatus := "working"
	curFocused := false

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			rpcCalls.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				stateMu.Lock()
				st := curStatus
				foc := curFocused
				stateMu.Unlock()
				var res any
				switch req.Method {
				case "pane.get":
					res = map[string]any{
						"pane": map[string]any{
							"pane_id":      "w1:p1",
							"tab_id":       "w1:t1",
							"agent_status": st,
							"focused":      foc,
						},
					}
				default:
					res = map[string]any{}
				}
				_ = json.NewEncoder(conn).Encode(map[string]any{"id": req.ID, "result": res})
			}(c)
		}
	}()

	var tracker workspaceHookTracker

	// 1. Fast path: workspace-hooks.json absent -> ZERO Herdr RPC calls.
	observeWorkspaceHooksSample(&tracker, "sess-1", "tok-1", "codex", sockPath, "w1:p1")
	if got := rpcCalls.Load(); got != 0 {
		t.Fatalf("expected 0 RPC calls when workspace-hooks.json is absent, got %d", got)
	}

	// 2. Fast path: workspace-hooks.json exists but all hooks are disabled -> ZERO Herdr RPC calls.
	if err := writeWorkspaceHooks(root, workspaceHooksConfig{
		Version: workspaceHooksVersion,
		Hooks: []workspaceEventHook{
			{
				ID:      "disabled-hook",
				Name:    "Disabled",
				Enabled: false,
				Events:  []string{workspaceHookEventIdle, workspaceHookEventBlocked},
				Command: "echo ok",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	observeWorkspaceHooksSample(&tracker, "sess-1", "tok-1", "codex", sockPath, "w1:p1")
	if got := rpcCalls.Load(); got != 0 {
		t.Fatalf("expected 0 RPC calls when no workspace hooks are enabled, got %d", got)
	}

	// 3. Enabled hook: working -> idle transition dispatches asynchronously.
	markerFile := filepath.Join(tmp, "dispatched.json")
	if err := writeWorkspaceHooks(root, workspaceHooksConfig{
		Version: workspaceHooksVersion,
		Hooks: []workspaceEventHook{
			{
				ID:                 "capture-idle",
				Name:               "Capture Idle",
				Enabled:            true,
				Events:             []string{workspaceHookEventIdle},
				MinDurationSeconds: 0,
				OnlyUnfocused:      true,
				Command:            "cat > " + shellQuote(markerFile),
				TimeoutSeconds:     5,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// First sample: working.
	observeWorkspaceHooksSample(&tracker, "sess-1", "tok-1", "codex", sockPath, "w1:p1")
	// Second sample: idle + unfocused -> should dispatch.
	stateMu.Lock()
	curStatus = "idle"
	curFocused = false
	stateMu.Unlock()
	observeWorkspaceHooksSample(&tracker, "sess-1", "tok-1", "codex", sockPath, "w1:p1")

	deadline := time.Now().Add(3 * time.Second)
	var dispatched workspaceHookEvent
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(markerFile)
		if readErr == nil && len(data) > 0 && json.Unmarshal(data, &dispatched) == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if dispatched.Event != workspaceHookEventIdle || dispatched.SessionID != "sess-1" || dispatched.Client != "codex" || dispatched.PaneID != "w1:p1" || dispatched.TabID != "w1:t1" {
		t.Fatalf("expected dispatched idle event, got %+v", dispatched)
	}
}

func TestRemoveCodexHookTargetsExactHandlerLosslessly(t *testing.T) {
	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "home")
	codexHome := filepath.Join(tmp, "codex-home")
	agyConfig := agyConfigDirectory(userHome)
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agyConfig, 0700); err != nil {
		t.Fatal(err)
	}

	writeExecScript(t, filepath.Join(codexHome, "guard-a.sh"), "#!/bin/sh\necho '{}'\n")
	writeExecScript(t, filepath.Join(codexHome, "guard-b.sh"), "#!/bin/sh\necho '{}'\n")
	writeExecScript(t, filepath.Join(codexHome, "post-a.sh"), "#!/bin/sh\necho '{}'\n")
	writeExecScript(t, filepath.Join(codexHome, "session-user.sh"), "#!/bin/sh\necho '{}'\n")

	codexHooksPath := filepath.Join(codexHome, "hooks.json")
	initial := `{
  "version": 1,
  "customTop": {"owner": "platform"},
  "hooks": {
    "SessionStart": [
      {
        "matcher": "startup|resume",
        "hooks": [
          {"type": "command", "command": "bash '/path/to/herdr-agent-state.sh' session"},
          {"type": "command", "command": "bash ./session-user.sh", "extraSession": "keep-session"}
        ]
      }
    ],
    "PreToolUse": [
      {
        "matcher": "Bash",
        "customGroupMeta": "preserve-group",
        "hooks": [
          {"type": "command", "command": "bash ./guard-a.sh", "extraA": 1},
          {"type": "command", "command": "bash ./guard-b.sh", "extraB": {"nested": true}}
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {"type": "command", "command": "bash ./post-a.sh", "extraPost": "keep-post"}
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(codexHooksPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}

	env := []string{"HOME=" + userHome, "PATH=/usr/bin:/bin"}
	items, warnings := scanClientHooksForScope(extensionScope{EnvKind: extEnvCodex}, userHome, codexHome, agyConfig, env)
	if len(warnings) != 0 {
		t.Fatalf("unexpected scan warnings: %v", warnings)
	}
	byID := make(map[string]clientHookItem, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}

	preA, ok := byID["codex-hook:PreToolUse:0:0"]
	if !ok || preA.Name != "bash" || preA.Command != "bash ./guard-a.sh" {
		t.Fatalf("expected PreToolUse:0:0 guard-a hook, got %+v (all=%+v)", preA, items)
	}
	preB, ok := byID["codex-hook:PreToolUse:0:1"]
	if !ok || preB.Name != "bash" || preB.Command != "bash ./guard-b.sh" {
		t.Fatalf("expected PreToolUse:0:1 guard-b hook, got %+v", preB)
	}
	postA, ok := byID["codex-hook:PostToolUse:0:0"]
	if !ok || postA.Name != "bash" || postA.Command != "bash ./post-a.sh" {
		t.Fatalf("expected PostToolUse:0:0 post-a hook, got %+v", postA)
	}
	sessUser, ok := byID["codex-hook:SessionStart:0:1"]
	if !ok || sessUser.Command != "bash ./session-user.sh" {
		t.Fatalf("expected SessionStart:0:1 user hook after skipped Herdr hook, got %+v", sessUser)
	}

	// Ambiguous plain display name "bash" must be refused rather than deleting multiple handlers.
	if err := removeClientHook(codexHooksPath, "bash"); err == nil {
		t.Fatal("expected ambiguity error when removing plain name 'bash' matching multiple handlers")
	}

	// Protected Herdr handler at SessionStart:0:0 must never be removable even by exact selector.
	if err := removeClientHookItem(clientHookItem{
		ID:         "codex-hook:SessionStart:0:0",
		Client:     "codex",
		Event:      "SessionStart",
		Command:    "bash '/path/to/herdr-agent-state.sh' session",
		ConfigPath: codexHooksPath,
	}); err == nil {
		t.Fatal("expected refusal removing protected Herdr Codex hook")
	}

	// Remove ONLY PreToolUse:0:0 (guard-a.sh).
	if err := removeClientHookItem(preA); err != nil {
		t.Fatalf("removeClientHookItem(preA): %v", err)
	}

	// Removing stale preA again must fail because PreToolUse:0:0 now holds guard-b.sh (command mismatch).
	if err := removeClientHookItem(preA); err == nil {
		t.Fatal("expected command mismatch error when removing stale Codex hook item")
	}

	// Verify file contents: only guard-a.sh is gone; guard-b.sh, post-a.sh, SessionStart, and all raw JSON fields remain.
	raw, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal updated Codex hooks.json: %v", err)
	}
	topCustom, _ := doc["customTop"].(map[string]any)
	if topCustom == nil || topCustom["owner"] != "platform" {
		t.Fatalf("expected top-level customTop preserved, got %+v", doc["customTop"])
	}
	hooksMap, _ := doc["hooks"].(map[string]any)
	preGroups, _ := hooksMap["PreToolUse"].([]any)
	if len(preGroups) != 1 {
		t.Fatalf("expected 1 PreToolUse group remaining, got %d", len(preGroups))
	}
	preGroup0, _ := preGroups[0].(map[string]any)
	if preGroup0["customGroupMeta"] != "preserve-group" || preGroup0["matcher"] != "Bash" {
		t.Fatalf("expected PreToolUse group metadata preserved losslessly, got %+v", preGroup0)
	}
	preHandlers, _ := preGroup0["hooks"].([]any)
	if len(preHandlers) != 1 {
		t.Fatalf("expected exactly 1 PreToolUse handler remaining, got %d: %+v", len(preHandlers), preHandlers)
	}
	survivingPre, _ := preHandlers[0].(map[string]any)
	if survivingPre["command"] != "bash ./guard-b.sh" {
		t.Fatalf("expected guard-b.sh to survive, got %+v", survivingPre)
	}
	extraB, _ := survivingPre["extraB"].(map[string]any)
	if extraB == nil || extraB["nested"] != true {
		t.Fatalf("expected surviving handler raw JSON field extraB preserved losslessly, got %+v", survivingPre)
	}
	if _, hasZeroTimeout := survivingPre["timeout"]; hasZeroTimeout {
		t.Fatalf("expected untouched handler not to gain synthetic zero-value fields, got %+v", survivingPre)
	}

	postGroups, _ := hooksMap["PostToolUse"].([]any)
	if len(postGroups) != 1 {
		t.Fatalf("expected PostToolUse group preserved, got %+v", hooksMap["PostToolUse"])
	}
	postGroup0, _ := postGroups[0].(map[string]any)
	postHandlers, _ := postGroup0["hooks"].([]any)
	if len(postHandlers) != 1 {
		t.Fatalf("expected PostToolUse handler preserved, got %+v", postHandlers)
	}
	survivingPost, _ := postHandlers[0].(map[string]any)
	if survivingPost["command"] != "bash ./post-a.sh" || survivingPost["extraPost"] != "keep-post" {
		t.Fatalf("expected PostToolUse handler and extraPost preserved, got %+v", survivingPost)
	}

	// Remove PostToolUse:0:0 via removeClientHook selector -> should prune now-empty group & PostToolUse event key.
	if err := removeClientHook(codexHooksPath, postA.ID); err != nil {
		t.Fatalf("removeClientHook(%s): %v", postA.ID, err)
	}
	raw, _ = os.ReadFile(codexHooksPath)
	doc = nil
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	hooksMap, _ = doc["hooks"].(map[string]any)
	if _, exists := hooksMap["PostToolUse"]; exists {
		t.Fatalf("expected empty PostToolUse event pruned, got %+v", hooksMap["PostToolUse"])
	}
	if !strings.Contains(string(raw), "herdr-agent-state.sh") || !strings.Contains(string(raw), "keep-session") {
		t.Fatalf("expected SessionStart Herdr and user hooks intact, got:\n%s", string(raw))
	}

	// Verify removeClientHookItem also delegates cleanly for AGY items.
	agyHooksPath := filepath.Join(agyConfig, "hooks.json")
	if err := os.WriteFile(agyHooksPath, []byte(`{"keep-me":{"Stop":[{"command":"echo '{}'"}]},"drop-me":{"Stop":[{"command":"echo '{}'"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeClientHookItem(clientHookItem{
		ID:         "agy:global:drop-me:Stop:0",
		Name:       "drop-me",
		Client:     agyClient,
		Event:      "Stop",
		ConfigPath: agyHooksPath,
	}); err != nil {
		t.Fatalf("removeClientHookItem(AGY): %v", err)
	}
	agyRaw, _ := os.ReadFile(agyHooksPath)
	if strings.Contains(string(agyRaw), "drop-me") || !strings.Contains(string(agyRaw), "keep-me") {
		t.Fatalf("unexpected AGY hooks.json after removeClientHookItem:\n%s", string(agyRaw))
	}
}
