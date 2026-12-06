package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		for _, companion := range []string{"herdr", "magpie"} {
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
	stubStatusLineCapability(t)

	s := session{ID: "sess-1", CLI: "codex", Mode: "local", CodexOptions: &codexOptions{StatusLine: "harbor"}}
	profile := profileClientEnvironment{Kind: profileIsolated, Home: filepath.Join(root, "codex")}
	args, err := buildCodexStatusLineInjection(context.Background(), "/fixture/codex", profile, s, "run-1", state)
	if err != nil {
		t.Fatal(err)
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
				for _, dependency := range []string{"herdr", "magpie"} {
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
			// The shipped launcher differs from the current one by the codex-auth check.
			legacy := strings.Replace(entry.workspaceScript(), "for name in agent-harbor herdr magpie; do", "for name in agent-harbor herdr magpie codex-auth; do", 1)
			write(workspace, legacy, 0700)
			before, err := os.Lstat(workspace)
			if err != nil {
				t.Fatal(err)
			}
			selectRelease(filepath.Join(versions, "new"))
			if err := os.Remove(old); err != nil {
				t.Fatal(err)
			}
			if newEntry, err := packageEntryFor(next); err != nil || newEntry != entry || !newEntry.ownsVersion(old) {
				t.Fatal(newEntry, err)
			}
			files := workspacePopupFiles(filepath.Join(root, "workspace"))
			shortcuts := defaultShortcuts()
			write(files.config, configWithShortcuts(workspace, shortcuts), 0600)
			write(files.manifest, herdrManifest(workspace), 0600)
			if err := files.prepare(filepath.Join(root, "workspace"), nil, entry, next, shortcuts, true); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(workspace); err != nil || string(got) != entry.workspaceScript() || strings.Contains(string(got), "codex-auth") {
				t.Fatalf("upgraded launcher = %q, %v", got, err)
			}
			if info, err := os.Lstat(workspace); err != nil || info.Mode() != 0700 || os.SameFile(before, info) {
				t.Fatalf("launcher was not atomically replaced with a mode-0700 file: %v, %v", info, err)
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

func TestWorkspacePackageEntryRejectsUnownedOrUnsafeLaunchers(t *testing.T) {
	root := t.TempDir()
	entry := packageEntry{
		selector: filepath.Join(root, "install", "current", "agent-harbor"),
		versions: filepath.Join(root, "install", "releases"),
		suffix:   "agent-harbor",
		marker:   true,
	}
	otherVersions, otherSelector := entry, entry
	otherVersions.versions = filepath.Join(root, "other-install", "releases")
	otherSelector.selector = filepath.Join(root, "install", "other-current", "agent-harbor")
	legacy := entry.previousWorkspaceScript()
	for _, tc := range []struct {
		name, contents, reason string
		mode                   os.FileMode
	}{
		{"other-versions", otherVersions.previousWorkspaceScript(), "another installation or was modified", 0700},
		{"other-selector", otherSelector.previousWorkspaceScript(), "another installation or was modified", 0700},
		{"modified", legacy + "# local edit\n", "another installation or was modified", 0700},
		{"symlink", legacy, "is a symlink", os.ModeSymlink},
		{"legacy-permissions", legacy, "permissions", 0755},
		{"current-permissions", entry.workspaceScript(), "permissions", 0600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := workspacePackageEntry(t.TempDir())
			if tc.mode == os.ModeSymlink {
				target := path + ".target"
				writeExecScript(t, target, tc.contents)
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			} else {
				writeExecScript(t, path, tc.contents)
				if err := os.Chmod(path, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			err = entry.installWorkspaceEntry(path)
			var hinted recoveryHintError
			if !errors.As(err, &hinted) || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("expected a path-specific %q error, got %v", tc.reason, err)
			}
			if hint := hinted.RecoveryHint(); !strings.Contains(hint, path) || !strings.Contains(hint, "move the launcher aside and rerun ah") {
				t.Fatalf("missing recovery steps for %s: %q", path, hint)
			}
			if info, err := os.Lstat(path); err != nil || !os.SameFile(before, info) || info.Mode() != before.Mode() {
				t.Fatalf("rejected launcher was replaced or changed mode: %v, %v", info, err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != tc.contents {
				t.Fatalf("rejected launcher contents changed: %q, %v", got, err)
			}
		})
	}
}

func TestWorkspacePackageEntryRecoveryHint(t *testing.T) {
	err := workspaceEntryError{"/fixture/herdr/bin/agent-harbor", "is a symlink"}
	if got := errorRecoveryHint(fmt.Errorf("open workspace: %w", err)); got != err.RecoveryHint() {
		t.Fatalf("wrapped recovery hint = %q", got)
	}
	if got := errorRecoveryHint(errors.New("ordinary error")); got != "Check the session details and try again." {
		t.Fatalf("default recovery hint = %q", got)
	}
}

func TestSettingsSaveUpgradesWorkspacePackageEntry(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", state)
	pkg := newHomebrewUpgradeFixture(t, root, func(string) string { return "#!/bin/sh\nexit 0\n" })
	pkg.upgrade(t)
	t.Setenv("AGENT_HARBOR_DEV_IDENTITY_EXECUTABLE", pkg.newBin)
	writeExecScript(t, filepath.Join(filepath.Dir(pkg.newBin), "herdr"), `#!/bin/sh
case "$*" in
  --version) echo 'herdr 0.9.5';;
  *'session list --json') echo '{"sessions":[]}';;
  'config check') echo 'config: ok';;
  *) exit 1;;
esac
`)
	if err := ensureHome(state); err != nil {
		t.Fatal(err)
	}
	entry, err := packageEntryFor(pkg.newBin)
	if err != nil {
		t.Fatal(err)
	}
	launcher := workspacePackageEntry(state)
	old := defaultShortcuts()
	next := old
	next.Settings = "prefix+."
	config := workspacePopupFiles(state).config
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	prior := configWithShortcuts(launcher, old)
	if err := writePrivate(config, []byte(prior)); err != nil {
		t.Fatal(err)
	}
	writeExecScript(t, launcher, entry.previousWorkspaceScript()+"# local edit\n")
	err = saveShortcuts(next, old)
	var hinted recoveryHintError
	if !errors.As(err, &hinted) || !strings.Contains(err.Error(), launcher) {
		t.Fatalf("settings save did not report the launcher conflict: %v", err)
	}
	model, _ := newSettingsModel().update(settingsSaved{err})
	if !strings.Contains(model.notice, hinted.RecoveryHint()) {
		t.Fatalf("Settings notice omitted recovery instructions: %q", model.notice)
	}
	if got, err := os.ReadFile(config); err != nil || string(got) != prior {
		t.Fatalf("config changed after launcher rejection: %q, %v", got, err)
	}
	writeExecScript(t, launcher, entry.previousWorkspaceScript())
	if err := saveShortcuts(next, old); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(launcher); err != nil || string(got) != entry.workspaceScript() {
		t.Fatalf("settings save did not upgrade the launcher: %q, %v", got, err)
	}
	if got, err := readShortcuts(state); err != nil || got != next {
		t.Fatalf("settings were not saved: %+v, %v", got, err)
	}
}

func TestNewPaneNormalizesPackagedHerdrBinPath(t *testing.T) {
	executable, err := runningExecutable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"homebrew", "script"} {
		t.Run(method, func(t *testing.T) {
			b := newTestBridge(t)
			root, err := filepath.EvalSymlinks(b.root)
			if err != nil {
				t.Fatal(err)
			}
			install := filepath.Join(root, "install")
			versions, suffix := filepath.Join(install, "releases"), "herdr"
			if method == "homebrew" {
				versions = filepath.Join(install, "Cellar", "agent-harbor")
				suffix = filepath.Join("libexec", "herdr")
			}
			old := filepath.Join(versions, "old", suffix)
			current := filepath.Join(versions, "new", suffix)
			calls := filepath.Join(root, "herdr-calls")
			writeExecScript(t, old, "#!/bin/sh\nexit 99\n")
			writeExecScript(t, current, fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$1 $2 $3" >> %s
case "$1 $2 $3" in
  "integration status ") printf 'codex: current (v10)\n';;
  "plugin pane open") printf '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p9","tab_id":"w1:t1"}}}}\n';;
  "pane rename "*) ;;
  *) exit 99;;
esac
`, shellQuote(calls)))
			harbor := filepath.Join(filepath.Dir(current), "agent-harbor")
			if err := os.WriteFile(harbor, binary, 0700); err != nil {
				t.Fatal(err)
			}
			linkTarget := harbor
			if method == "script" {
				for path, marker := range map[string]string{
					filepath.Join(install, ".agent-harbor-distribution"):         "agent-harbor-distribution-v1\n",
					filepath.Join(filepath.Dir(harbor), ".agent-harbor-package"): "agent-harbor-package-v1\n",
				} {
					if err := os.WriteFile(path, []byte(marker), 0600); err != nil {
						t.Fatal(err)
					}
				}
				selector := filepath.Join(install, "current")
				if err := os.Symlink("releases/new", selector); err != nil {
					t.Fatal(err)
				}
				linkTarget = filepath.Join(selector, "agent-harbor")
			}
			alias := filepath.Join(root, "bin", "ah")
			if err := os.Symlink(linkTarget, alias); err != nil {
				t.Fatal(err)
			}
			if got := packagedHerdrReplacement(harbor, old); got != current {
				t.Fatalf("retained old Herdr = %q; want %q", got, current)
			}
			external := filepath.Join(root, "operator", "herdr")
			writeExecScript(t, external, "#!/bin/sh\nexit 99\n")
			if err := os.Remove(old); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(external, old); err != nil {
				t.Fatal(err)
			}
			if got := packagedHerdrReplacement(harbor, old); got != "" {
				t.Fatalf("old path pointing outside the package was rewritten to %q", got)
			}
			if err := os.RemoveAll(filepath.Join(versions, "old")); err != nil {
				t.Fatal(err)
			}
			versionsAlias := filepath.Join(root, "aliased-versions")
			if err := os.Symlink(versions, versionsAlias); err != nil {
				t.Fatal(err)
			}
			oldAlias := filepath.Join(versionsAlias, "old", suffix)
			t.Run("case-insensitive-root", func(t *testing.T) {
				alternateRoot := filepath.Join(filepath.Dir(versions), strings.ToUpper(filepath.Base(versions)))
				if _, err := os.Stat(alternateRoot); os.IsNotExist(err) {
					t.Skip("fixture volume is case-sensitive")
				} else if err != nil {
					t.Fatal(err)
				}
				if got := packagedHerdrReplacement(harbor, filepath.Join(alternateRoot, "old", suffix)); got != current {
					t.Fatalf("alternate casing of the versions root = %q; want %q", got, current)
				}
			})

			state := filepath.Join(b.root, "bridge")
			if err := ensureHome(state); err != nil {
				t.Fatal(err)
			}
			srv := startFakeHerdrServer(t, state)
			srv.setPane("w1:p9", true)
			if err := writeNativeClientFixture(filepath.Join(root, "bin", "codex"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
				t.Fatal(err)
			}
			b.env = append(b.env, "HERDR_SOCKET_PATH="+srv.socket, "HERDR_PANE_ID=w1:p1")
			launch := func(herdr string) (string, error) {
				cmd := exec.Command(alias, "-test.run=^TestBridgeProcess$", "--", "new", "--pane", "--dir", b.project,
					"--client", "codex", "--connection", "local", "--placement", "split", "--json")
				cmd.Env = append(append([]string(nil), b.env...), "HERDR_BIN_PATH="+herdr)
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			out, err := launch(oldAlias)
			var pane newSessionOutput
			if err != nil || json.Unmarshal([]byte(out), &pane) != nil || pane.PaneID != "w1:p9" {
				t.Fatalf("new --pane with removed release: %s, %v", out, err)
			}
			logged, err := os.ReadFile(calls)
			if err != nil || !strings.Contains(string(logged), "integration status \nplugin pane open\n") {
				t.Fatalf("current bundled Herdr did not inspect recovery and open the pane: %q, %v", logged, err)
			}

			custom := filepath.Join(root, "operator", "herdr")
			if err := os.Remove(custom); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(current, custom); err != nil {
				t.Fatal(err)
			}
			if got := packagedHerdrReplacement(harbor, custom); got != "" {
				t.Fatalf("custom Herdr path was rewritten to %q", got)
			}
			decoyCall := filepath.Join(root, "path-herdr-called")
			writeExecScript(t, filepath.Join(root, "bin", "herdr"), "#!/bin/sh\n: > "+shellQuote(decoyCall)+"\n")
			if err := os.Remove(custom); err != nil {
				t.Fatal(err)
			}
			out, err = launch(custom)
			if err == nil || !strings.Contains(out, "HERDR_BIN_PATH") || !strings.Contains(out, custom) || !strings.Contains(out, "no such file or directory") {
				t.Fatalf("missing custom HERDR_BIN_PATH: %s, %v", out, err)
			}
			if err := os.WriteFile(custom, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := validateHerdrBinPath(custom); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("non-executable custom Herdr: %v; want permission denied", err)
			}
			if _, err := os.Stat(decoyCall); !os.IsNotExist(err) {
				t.Fatalf("Herdr from PATH was invoked or could not be checked: %v", err)
			}
			if err := os.Remove(current); err != nil {
				t.Fatal(err)
			}
			if got := packagedHerdrReplacement(harbor, oldAlias); got != "" {
				t.Fatalf("missing bundled companion was selected: %q", got)
			}
			if err := os.Symlink(filepath.Join(root, "bin", "herdr"), current); err != nil {
				t.Fatal(err)
			}
			if got := packagedHerdrReplacement(harbor, oldAlias); got != "" {
				t.Fatalf("symlinked bundled companion was selected: %q", got)
			}
			for _, path := range []string{current, filepath.Join(versionsAlias, "new", suffix)} {
				out, err := launch(path)
				if err == nil || !strings.Contains(out, path) || !strings.Contains(out, "bundled Herdr must be a regular file") {
					t.Fatalf("symlinked current HERDR_BIN_PATH: %s, %v", out, err)
				}
			}
			if _, err := os.Stat(decoyCall); !os.IsNotExist(err) {
				t.Fatalf("symlink target was invoked or could not be checked: %v", err)
			}
		})
	}
}

func TestRecoveryIntegrationStatusPreservesExecutableError(t *testing.T) {
	dir := t.TempDir()
	herdr := filepath.Join(dir, "herdr")
	if current, err := recoveryIntegrationStatus(herdr, dir, nil, "codex"); current || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), herdr) {
		t.Fatalf("missing Herdr status = %v, %v", current, err)
	}
	writeExecScript(t, herdr, "#!/bin/sh\nprintf 'codex: current (v10)\\n'\n")
	if current, err := recoveryIntegrationStatus(herdr, dir, nil, "codex"); !current || err != nil {
		t.Fatalf("current Herdr status = %v, %v", current, err)
	}
}

func TestRecoveryIntegrationStatusRequiresAbsoluteHerdrPath(t *testing.T) {
	project := t.TempDir()
	called := filepath.Join(project, "herdr-called")
	writeExecScript(t, filepath.Join(project, "herdr"), "#!/bin/sh\n: > "+shellQuote(called)+"\nprintf 'codex: current\\n'\n")
	t.Setenv("PATH", project)
	for _, path := range []string{"./herdr", "herdr"} {
		current, err := recoveryIntegrationStatus(path, project, os.Environ(), "codex")
		if current || err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "must be an absolute executable path") {
			t.Fatalf("status with %q = %v, %v", path, current, err)
		}
	}
	if _, err := os.Stat(called); !os.IsNotExist(err) {
		t.Fatalf("Herdr from cmd.Dir or PATH was invoked or could not be checked: %v", err)
	}
}

func TestExtensionHerdrUsesExplicitPathWithoutFallback(t *testing.T) {
	dir := t.TempDir()
	herdr := filepath.Join(dir, "missing", "herdr")
	env := []string{"HERDR_BIN_PATH=" + herdr, "PATH=" + dir}
	writeExecScript(t, filepath.Join(dir, "herdr"), "#!/bin/sh\nprintf 'codex: current\\n'\n")
	t.Setenv("AGENT_HARBOR_HERDR_BIN", "")
	got := resolveExtensionHerdrBinary(env)
	if got != herdr {
		t.Fatalf("resolved explicit path to %q; want %q", got, herdr)
	}
	item := inspectCodexIdentityBridge(extensionScope{}, got, dir, env)
	if item.Status != "error" || !strings.Contains(item.Summary, herdr) || !strings.Contains(item.Summary, "no such file or directory") {
		t.Fatalf("Extensions hid the explicit path error: %+v", item)
	}
	if err := repairHookBridge(t.Context(), hookBridgeIDHerdrIdentityCodex, extensionScope{}, got, nil, "", env); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("repair with missing Herdr = %v; want missing executable error", err)
	}
}

func TestCommandsIgnoreUnusedHerdrBinPath(t *testing.T) {
	f := newRemoteCLIFixture(t)
	f.env = append(f.env, "HERDR_BIN_PATH="+filepath.Join(f.root, "missing", "herdr"))
	if out, err := f.command("--help"); err != nil || !strings.Contains(out, "First use:") {
		t.Fatalf("help with unused HERDR_BIN_PATH: %s, %v", out, err)
	}
	cmd := f.process(t.Context(), "_codex-statusline", "--state-dir", f.root, "--codex-home", filepath.Join(f.root, "codex"),
		"--session", "session-1", "--run-token", "run-1", "--mode", "local")
	cmd.Stdin = strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), `"serverInfo"`) {
		t.Fatalf("statusline with unused HERDR_BIN_PATH: %s, %v", out, err)
	}
	f.reply(framedRemoteCLIOutput("remote version\n", ""), "", 0)
	if code, out, stderr := f.run("--machine", f.machine.ID, "version"); code != 0 || out != "remote version\n" || stderr != "" {
		t.Fatalf("remote version with unused HERDR_BIN_PATH: %d %q %q", code, out, stderr)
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
