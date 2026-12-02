package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type homebrewUpgradeFixture struct {
	oldBin, newBin, selector string
}

func newHomebrewUpgradeFixture(t *testing.T, root string, harborScript func(string) string) homebrewUpgradeFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(root, "test's Homebrew")
	versions := filepath.Join(prefix, "Cellar", "agent-harbor")
	selector := filepath.Join(prefix, "opt", "agent-harbor")
	for _, version := range []string{"old", "new"} {
		dir := filepath.Join(versions, version, "libexec")
		writeExecScript(t, filepath.Join(dir, "agent-harbor"), harborScript(version))
		for _, companion := range []string{"herdr", "magpie", "codex-auth"} {
			writeExecScript(t, filepath.Join(dir, companion), "#!/bin/sh\nexit 1\n")
		}
	}
	if err := os.MkdirAll(filepath.Dir(selector), 0700); err != nil {
		t.Fatal(err)
	}
	oldRelease := filepath.Join(versions, "old")
	if err := os.Symlink(oldRelease, selector); err != nil {
		t.Fatal(err)
	}
	return homebrewUpgradeFixture{
		oldBin:   filepath.Join(oldRelease, "libexec", "agent-harbor"),
		newBin:   filepath.Join(versions, "new", "libexec", "agent-harbor"),
		selector: selector,
	}
}

func (f homebrewUpgradeFixture) installLauncher(t *testing.T, state string) {
	t.Helper()
	entry, err := packageEntryFor(f.oldBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := entry.installWorkspaceEntry(workspacePackageEntry(state)); err != nil {
		t.Fatal(err)
	}
}

func (f homebrewUpgradeFixture) upgrade(t *testing.T) {
	t.Helper()
	nextSelector := f.selector + ".next"
	if err := os.Symlink(filepath.Dir(filepath.Dir(f.newBin)), nextSelector); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(nextSelector, f.selector); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(filepath.Dir(f.oldBin))); err != nil {
		t.Fatal(err)
	}
}

func TestCodexStatusLineAndAGYContextHookFollowPackageUpgrade(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "workspace")
	pkg := newHomebrewUpgradeFixture(t, root, func(version string) string {
		return "#!/bin/sh\nprintf '%s\\n' " + version + " \"$@\"\n"
	})
	pkg.installLauncher(t, state)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", state)
	t.Setenv("AGENT_HARBOR_DEV_IDENTITY_EXECUTABLE", pkg.oldBin)
	oldProbe := probeCodexStatusLineCapability
	probeCodexStatusLineCapability = func(context.Context, string, []string) bool { return true }
	t.Cleanup(func() { probeCodexStatusLineCapability = oldProbe })

	s := session{ID: "sess-1", CLI: "codex", Mode: "local", CodexOptions: &codexOptions{StatusLine: "harbor"}}
	profile := profileClientEnvironment{Kind: profileIsolated, Home: filepath.Join(root, "codex")}
	args, ok, note := buildCodexStatusLineInjection(context.Background(), "/fixture/codex", profile, s, "run-1")
	if !ok {
		t.Fatal(note)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(profile, args.harborBin); err != nil {
		t.Fatal(err)
	}
	mcpCommand := "mcp_servers.agent_harbor_statusline.command=" + strconv.Quote(workspacePackageEntry(state))
	if !strings.Contains(strings.Join(args.local, "\n"), mcpCommand) || !strings.Contains(strings.Join(args.server, "\n"), mcpCommand) {
		t.Fatalf("Codex injection does not use the workspace launcher: %+v", args)
	}
	config, err := os.ReadFile(filepath.Join(profile.Home, "config.toml"))
	if err != nil || !strings.Contains(string(config), "command = "+strconv.Quote(args.harborBin)) {
		t.Fatalf("Codex stub does not use the injected command: %q, %v", config, err)
	}

	hookBin, err := resolveHarborCallbackExecutable()
	if err != nil {
		t.Fatal(err)
	}
	var hook string
	for _, template := range hookTemplatesForClient(agyClient) {
		if template.ID == "harbor-context-notice" {
			hook = template.Command
		}
	}
	if hook == "" {
		t.Fatal("missing agy context notice template")
	}
	check := func(version string) {
		t.Helper()
		codex := exec.Command(args.harborBin, "_codex-statusline")
		codex.Env = []string{"PATH=/nonexistent"}
		if out, err := codex.CombinedOutput(); err != nil || string(out) != version+"\n_codex-statusline\n" {
			t.Fatalf("Codex status line dispatch = %q, %v", out, err)
		}
		agy := exec.Command("/bin/sh", "-c", hook)
		agy.Env = []string{"PATH=/usr/bin:/bin", "AGENT_HARBOR_BIN=" + hookBin, "AGENT_HARBOR_SESSION_ID=sess-1"}
		if out, err := agy.CombinedOutput(); err != nil || string(out) != version+"\n_context-notice\n--at\n90%\n" {
			t.Fatalf("agy context hook dispatch = %q, %v", out, err)
		}
	}
	check("old")
	pkg.upgrade(t)
	check("new")
}

func TestWorkspacePackageEntryFollowsVerifiedRelease(t *testing.T) {
	for _, method := range []string{"script", "homebrew"} {
		t.Run(method, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			install := filepath.Join(root, "test's install")
			versions, selector, suffix := filepath.Join(install, "releases"), filepath.Join(install, "current"), "agent-harbor"
			if method == "homebrew" {
				versions = filepath.Join(install, "Cellar", "agent-harbor")
				selector = filepath.Join(install, "opt", "agent-harbor")
				suffix = filepath.Join("libexec", suffix)
			}
			write := func(path, content string, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), mode); err != nil {
					t.Fatal(err)
				}
			}
			for _, version := range []string{"old", "new"} {
				executable := filepath.Join(versions, version, suffix)
				write(executable, "#!/bin/sh\nprintf '%s|%s|%s' "+version+" \"$HERDR_BIN_PATH\" \"$1\"\n", 0700)
				for _, dependency := range []string{"herdr", "magpie", "codex-auth"} {
					write(filepath.Join(filepath.Dir(executable), dependency), "fixture", 0700)
				}
				if method == "script" {
					write(filepath.Join(versions, version, ".agent-harbor-package"), "agent-harbor-package-v1\n", 0600)
				}
			}
			if method == "script" {
				write(filepath.Join(install, ".agent-harbor-distribution"), "agent-harbor-distribution-v1\n", 0600)
			}
			if err := os.MkdirAll(filepath.Dir(selector), 0700); err != nil {
				t.Fatal(err)
			}
			selectRelease := func(path string) {
				t.Helper()
				if err := os.Remove(selector); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if err := os.Symlink(path, selector); err != nil {
					t.Fatal(err)
				}
			}
			selectRelease(filepath.Join(versions, "old"))
			old := filepath.Join(versions, "old", suffix)
			next := filepath.Join(versions, "new", suffix)
			entry, err := packageEntryFor(old)
			if err != nil || entry.selector == "" {
				t.Fatal(entry, err)
			}
			workspace := workspacePackageEntry(filepath.Join(root, "workspace"))
			if err := entry.installWorkspaceEntry(workspace); err != nil {
				t.Fatal(err)
			}
			selectRelease(filepath.Join(versions, "new"))
			if err := os.Remove(old); err != nil {
				t.Fatal(err)
			}
			if newEntry, err := packageEntryFor(next); err != nil || newEntry != entry || !newEntry.ownsVersion(old) {
				t.Fatal(newEntry, err)
			}
			check := func(herdr, want string) {
				t.Helper()
				cmd := exec.Command(workspace, "_pane")
				cmd.Env = []string{"PATH=/nonexistent", "HERDR_BIN_PATH=" + herdr}
				out, err := cmd.CombinedOutput()
				if err != nil || string(out) != "new|"+want+"|_pane" {
					t.Fatalf("entry output %q: %v", out, err)
				}
			}
			check(filepath.Join(filepath.Dir(old), "herdr"), filepath.Join(filepath.Dir(next), "herdr"))
			check("/opt/operator/herdr", "/opt/operator/herdr")
			selectRelease(filepath.Join(root, "foreign"))
			if _, err := packageEntryFor(next); err == nil {
				t.Fatal("accepted foreign package selector")
			}
			if out, err := exec.Command(workspace, "_app").CombinedOutput(); err == nil || !strings.Contains(string(out), "selector is invalid") {
				t.Fatalf("launcher followed foreign selector: %q, %v", out, err)
			}
		})
	}
}

func TestGeneratedPopupConfigRequiresExactOwnership(t *testing.T) {
	shortcuts := shortcutPreferences{Harbor: "prefix+t", Settings: "ctrl+g", Magpie: "prefix+f"}
	bin := "/uninstalled/homebrew's keg/libexec/agent-harbor"
	config := configWithShortcuts(bin, shortcuts)
	if got := generatedConfigExecutable(config, shortcuts); got != bin {
		t.Fatalf("generated config resolves to %q", got)
	}
	if got := generatedConfigExecutable(legacyHerdrConfig(bin), defaultShortcuts()); got != bin {
		t.Fatalf("legacy config resolves to %q", got)
	}
	for _, changed := range []string{config + "\n# custom\n", strings.Replace(config, " _app", " _status", 1), strings.Replace(config, "prefix+t", "prefix+d", 1)} {
		if got := generatedConfigExecutable(changed, shortcuts); got != "" {
			t.Fatalf("accepted modified config with executable %q", got)
		}
	}
}
