package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"
)

// The source CLI is authoritative: older or malformed output must not look
// like an empty inventory. IDs (not display names) determine capabilities.
func TestClaudePluginsDecodeStrict(t *testing.T) {
	for _, bad := range []string{`null`, `[{}]`, `[{"id":"a@b","scope":"user"}]`, `[{"id":"--all","scope":"user","enabled":true}]`} {
		var rows []claudeInstalledPlugin
		if json.Unmarshal([]byte(bad), &rows) != nil {
			t.Fatal("invalid test data")
		}
		if _, err := claudeInstalledPlugins(rows); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	for _, tc := range []struct {
		id, scope string
		can       bool
	}{{"helper@acme", "user", true}, {"helper@acme", "managed", false}, {"helper@acme", "project", false}, {"helper@builtin", "user", false}, {"helper@synced", "user", false}, {"helper@skills-dir", "user", false}} {
		enabled := false
		rows, err := claudeInstalledPlugins([]claudeInstalledPlugin{{ID: tc.id, Scope: tc.scope, Enabled: &enabled}})
		if err != nil || len(rows) != 1 || rows[0].Toggleable != tc.can || rows[0].Enabled || rows[0].ID != tc.id {
			t.Fatalf("%v: %+v %v", tc, rows, err)
		}
	}
}

func TestClaudePluginsReceiptProperty(t *testing.T) {
	// Same-looking names from separate marketplaces and wrong scopes are never
	// interchangeable. Mutate a receipt's identity, operation and outcome.
	property := func(n uint32, changes uint8) bool {
		const want = "beacon@fixture"
		action := []string{"install", "enable", "disable", "uninstall"}[n%4]
		command, outcome, id, scope, kept := action, "ok", want, "user", true
		if changes&1 != 0 {
			command = "other"
		}
		if changes&2 != 0 {
			outcome = "partial"
		}
		if changes&4 != 0 {
			id = "beacon@other"
		}
		if changes&8 != 0 {
			scope = "project"
		}
		if changes&16 != 0 {
			kept = false
		}
		raw, _ := json.Marshal(map[string]any{"command": command, "outcome": outcome, "pluginId": id, "scope": scope, "keptData": kept})
		expect := (changes&15) == 0 && (action != "uninstall" || kept)
		return claudePluginReceipt(string(raw), action, want) == expect
	}
	for n := uint32(0); n < 4; n++ {
		for m := uint8(0); m < 32; m++ {
			if !property(n, m) {
				t.Fatalf("receipt counterexample %d/%d", n, m)
			}
		}
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 256}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"", "ok", `{}`, `{"command":"marketplace-add","outcome":"ok"}`} {
		if claudePluginReceipt(raw, "marketplace-add", "/trusted/dir") {
			t.Fatalf("invalid marketplace receipt: %s", raw)
		}
	}
}

func TestClaudePluginsRefuseRedirectedStorage(t *testing.T) {
	home, sibling := t.TempDir(), t.TempDir()
	base := []string{"HOME=" + t.TempDir(), "CLAUDE_CONFIG_DIR=" + home}
	for _, extra := range []string{"CLAUDE_CODE_PLUGIN_CACHE_DIR=" + sibling, "CLAUDE_CODE_PLUGIN_SEED_DIR=" + sibling} {
		if _, err := claudePluginEnvironment(home, append(base, extra)); err == nil {
			t.Fatalf("accepted %s", extra)
		}
	}
	got, err := claudePluginEnvironment(home, base)
	if err != nil || environmentValue(got, "CLAUDE_CODE_PLUGIN_CACHE_DIR") != filepath.Join(home, "plugins") {
		t.Fatalf("unbound cache: %v %v", got, err)
	}
	for _, name := range []string{"settings.json", "plugins"} {
		link := filepath.Join(home, name)
		if err := os.Symlink(sibling, link); err != nil {
			t.Fatal(err)
		}
		if _, err := claudePluginEnvironment(home, base); err == nil {
			t.Fatalf("accepted redirected %s", name)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClaudePluginsRequireCorrectBindingAndCategory(t *testing.T) {
	ctx := context.Background()
	svc := harborService{}
	for _, sc := range []extensionScope{{EnvKind: extEnvClaude}, {EnvKind: extEnvClaude, Binding: &profileBinding{Client: "codex"}}, {EnvKind: extEnvClaude, Binding: &profileBinding{Client: claudeClient}, ProjectDir: "/sandbox/project"}} {
		if _, err := svc.InspectPluginsV2(ctx, sc); err == nil {
			t.Fatal("accepted unbound/foreign/project Claude scope")
		}
		if _, err := svc.RunPluginActionV2(ctx, sc, "install", "p@m"); err == nil {
			t.Fatal("accepted unsafe scope")
		}
	}
	entry := pluginEntry{ID: "p@m", Client: claudeClient, Scope: "user", Marketplace: "m"}
	if _, err := svc.TogglePluginV2(ctx, extensionScope{EnvKind: extEnvAGY}, entry, true); err == nil {
		t.Fatal("Claude entry used in AGY scope")
	}
	f, b, _ := claudeTUIFixture(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"list", "rules", "--env", "claude:" + b.ProfileID}, "plugins category"},
		{[]string{"list", "plugins", "--env", "claude:" + b.ProfileID, "--project", t.TempDir()}, "omit --project"},
		{[]string{"list", "plugins", "--env", "claude:missing"}, "not found"},
	} {
		var out strings.Builder
		err := runExtensionsCommandWithIO(ctx, f, f, tc.args, &out, &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%v: %v", tc.args, err)
		}
	}
}

func TestClaudePluginsTUIScopedNavigation(t *testing.T) {
	f, b, _ := claudeTUIFixture(t)
	m := newHarborModel(f)
	m.screen = "extensions"
	m.activeProfile = &b
	m.profiles = f.ProfileRecords
	m.ext.initialized = true
	m.ext.scope = extensionScope{EnvKind: extEnvShared}
	m.switchExtensionCategory(extCatPlugins)
	if m.ext.scope.EnvKind != extEnvClaude || m.ext.scope.Binding == nil || *m.ext.scope.Binding != b {
		t.Fatalf("wrong scope %+v", m.ext.scope)
	}
	m.switchExtensionCategory(extCatSkills)
	if m.ext.scope.EnvKind != extEnvShared || m.ext.scope.Binding != nil {
		t.Fatalf("Claude scope leaked to Skills: %+v", m.ext.scope)
	}
	for _, sc := range m.extAvailableScopes() {
		if sc.EnvKind == extEnvClaude {
			t.Fatal("Claude appeared outside Plugins")
		}
	}
	m.switchExtensionCategory(extCatPlugins)
	wrong := extensionScope{EnvKind: extEnvClaude, Binding: &profileBinding{Client: claudeClient, ProfileID: "other"}}
	m.ext.addKind = "plugin"
	m.ext.pendingPluginScopeKey = wrong.scopeKey()
	m.screen = "extensions-add"
	m.input.SetValue("p@m")
	n, cmd, _ := m.extensionsAddConfirm(f, m.ext.scope, m.ext.scope.scopeKey(), 0)
	if cmd != nil || !strings.Contains(n.(harborModel).ext.notice, "cancelled") {
		t.Fatal("stale plugin install crossed profiles")
	}
	m.ext.removeKind = "plugin"
	m.ext.removePlugin = &pluginEntry{ID: "p@m", Client: claudeClient}
	m.screen = "extensions-remove-confirm"
	n, cmd, _ = m.extensionsRemoveConfirm(f, m.ext.scope, m.ext.scope.scopeKey(), 0)
	if cmd != nil || !strings.Contains(n.(harborModel).ext.notice, "cancelled") {
		t.Fatal("stale plugin removal crossed profiles")
	}
}

func TestClaudePluginsMarketplaceConfirmCapturedScope(t *testing.T) {
	f, b, _ := claudeTUIFixture(t)
	m := newHarborModel(f)
	m.ext.scope = extensionScope{EnvKind: extEnvClaude, Binding: &b}
	m.ext.category, m.ext.initialized = extCatPlugins, true
	m.screen = "extensions-marketplaces"
	result, _, _ := m.extensionsActivate("ext:mkt-add")
	form := result.(harborModel)
	if form.screen != "extensions-add" || !form.ext.pendingMarketplaceScope.Equal(m.ext.scope) {
		t.Fatal("missing original binding")
	}
	form.input.SetValue(t.TempDir())
	ok, cmd, _ := form.extensionsAddConfirm(f, m.ext.scope, m.ext.scope.scopeKey(), 0)
	if cmd == nil || ok.(harborModel).screen != "extensions-marketplaces" {
		t.Fatal("normal registration unavailable")
	}
	other := b
	other.ProfileID = "other"
	foreign := extensionScope{EnvKind: extEnvClaude, Binding: &other}
	for _, reset := range []bool{false, true} {
		fresh := form
		if reset {
			fresh.clearMarketplacesState()
		}
		cancel, cmd, _ := fresh.extensionsAddConfirm(f, foreign, foreign.scopeKey(), 1)
		if cmd != nil || !strings.Contains(cancel.(harborModel).ext.notice, "cancelled") {
			t.Fatalf("stale registration accepted (cleared=%t)", reset)
		}
	}
}

func TestClaudePluginsNative(t *testing.T) {
	bin := os.Getenv("AH_TEST_OFFICIAL_CLAUDE_PLUGIN_BIN")
	if bin == "" {
		t.Skip("opt-in: official Claude binary and isolated offline fixture required")
	}
	f := newClaudeStageFixture(t)
	if err := os.Remove(filepath.Join(f.bin, "claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, filepath.Join(f.bin, "claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", f.bin+":/usr/local/bin:/usr/bin:/bin")
	t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	a := f.createProfile(t)
	siblingHome := filepath.Join(f.root, "independent sibling")
	claudeFixtureMkdir(t, siblingHome)
	bp, err := f.service.CreateProfile(profileCreateRequest{Name: "Sibling", Kind: profileExisting, Client: claudeClient, ExistingHome: siblingHome})
	if err != nil {
		t.Fatal(err)
	}
	b := claudeBindingForTest(t, bp)
	sa, sb := extensionScope{EnvKind: extEnvClaude, Binding: &a}, extensionScope{EnvKind: extEnvClaude, Binding: &b}
	ctx := context.Background()
	const id = "beacon@harbor-fixture"
	m := filepath.Join(f.root, "market")
	for file, data := range map[string]string{
		".claude-plugin/marketplace.json":           `{"name":"harbor-fixture","owner":{"name":"Harbor fixture"},"plugins":[{"name":"beacon","source":"./plugins/beacon","version":"1.0.0","description":"harmless skill"}]}`,
		"plugins/beacon/.claude-plugin/plugin.json": `{"name":"beacon","version":"1.0.0","description":"Harbor fixture"}`,
		"plugins/beacon/skills/hello/SKILL.md":      "---\ndescription: Harmless offline greeting\n---\nHello from the Harbor fixture.\n"} {
		path := filepath.Join(m, file)
		claudeFixtureMkdir(t, filepath.Dir(path))
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(sc extensionScope, want *bool) {
		t.Helper()
		snap, e := f.service.InspectPluginsV2(ctx, sc)
		if e != nil {
			t.Fatal(e)
		}
		var hit *pluginEntry
		for i := range snap.Plugins {
			if snap.Plugins[i].ID == id {
				hit = &snap.Plugins[i]
			}
		}
		if want == nil {
			if hit != nil {
				t.Fatal("unexpected plugin", *hit)
			}
			return
		}
		if hit == nil || hit.Enabled != *want || !hit.Toggleable {
			t.Fatalf("wanted enabled=%v for %s, got %+v", *want, id, hit)
		}
	}
	action := func(kind, target string) {
		t.Helper()
		o, e := f.service.RunPluginActionV2(ctx, sa, kind, target)
		if e != nil || o.ExitCode != 0 {
			t.Fatalf("%s: %v %+v", kind, e, o)
		}
	}
	check(sa, nil)
	check(sb, nil)
	action("marketplace-add", m)
	ms, _, err := f.service.ListMarketplacesV2(ctx, sa)
	if err != nil || len(ms) != 1 || ms[0].Name != "harbor-fixture" {
		t.Fatalf("markets: %+v %v", ms, err)
	}
	cat, err := f.service.InspectPluginsCatalogV2(ctx, sa)
	if err != nil || len(cat.Available) != 1 || cat.Available[0].ID != id {
		t.Fatalf("catalog: %+v %v", cat, err)
	}
	action("add", id)
	yes, no := true, false
	check(sa, &yes)
	check(sb, nil)
	p := pluginEntry{ID: id, Client: claudeClient, Scope: "user", Marketplace: "harbor-fixture"}
	for _, v := range []bool{false, true} {
		if _, err := f.service.TogglePluginV2(ctx, sa, p, v); err != nil {
			t.Fatal(err)
		}
		if v {
			check(sa, &yes)
		} else {
			check(sa, &no)
		}
		check(sb, nil)
	}
	var stdout, stderr strings.Builder
	err = runExtensionsCommandWithIO(ctx, f.service, f.service, []string{"list", "plugins", "--env", "claude:" + a.ProfileID, "--json"}, &stdout, &stderr)
	if err != nil || !strings.Contains(stdout.String(), id) || strings.Contains(stdout.String(), "installedAt") {
		t.Fatalf("public CLI: %s %v", stdout.String(), err)
	}
	action("remove", id)
	check(sa, nil)
	check(sb, nil)
}
