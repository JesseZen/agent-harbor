package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func claudeBindingForTest(t *testing.T, p profile) profileBinding {
	t.Helper()
	b, err := bindingOf(p, claudeClient)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func assertEmptyPrivateClaudeRoot(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("expected a private directory at %q, got %v, %v", path, info, err)
	}
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != 0 {
		t.Fatalf("expected an empty directory at %q, got %v, %v", path, entries, err)
	}
}

func TestClaudeStage2CreatesEmptyDualClientProfile(t *testing.T) {
	f := newClaudeStageFixture(t)
	writeClaudeFixture(t, filepath.Join(f.root, "codex", "auth.json"), "ambient Codex test data")
	writeClaudeFixture(t, filepath.Join(f.config, "settings.json"), "ambient Claude test data")
	p := mustProfile(t, f.service, "Isolated")
	if len(p.Clients) != 2 {
		t.Fatalf("expected both client homes, got %+v", p.Clients)
	}
	cb, ab := bindingFor(p), claudeBindingForTest(t, p)
	if cb.EnvironmentID == ab.EnvironmentID || !validID(cb.EnvironmentID) || !validID(ab.EnvironmentID) {
		t.Fatalf("unexpected environment IDs %v and %v", cb, ab)
	}
	base := filepath.Join(f.state, "profiles", p.ID)
	c, a := f.resolve(t, cb), f.resolve(t, ab)
	if c.Home != filepath.Join(base, "codex") || c.SQLite != filepath.Join(base, "sqlite") ||
		c.Runtime != filepath.Join(base, "runtime") || a.Home != filepath.Join(base, "claude") ||
		a.Runtime != filepath.Join(base, "claude-runtime") || a.SQLite != "" {
		t.Fatal("isolated roots do not match the Profile layout")
	}
	for _, path := range []string{c.Home, c.SQLite, c.Runtime, a.Home, a.Runtime} {
		assertEmptyPrivateClaudeRoot(t, path)
		_, err := f.service.CreateProfile(profileCreateRequest{
			Name: "Aliased Claude", Client: claudeClient, Kind: profileExisting, ExistingHome: path,
		})
		if !errors.Is(err, ErrProfileAlias) {
			t.Fatalf("registered an overlapping home at %q: %v", path, err)
		}
	}
	for _, path := range []string{a.Home, a.Runtime} {
		_, err := f.service.CreateProfile(profileCreateRequest{
			Name: "Aliased SQLite", Kind: profileExisting, ExistingHome: filepath.Join(f.root, "codex"), ExistingSQLite: path,
		})
		if !errors.Is(err, ErrProfileAlias) {
			t.Fatalf("registered an overlapping SQLite root at %q: %v", path, err)
		}
	}
}

func claudeStage2Registry(t *testing.T, f claudeStageFixture) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.state, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func claudeStage2CodexOnly(t *testing.T, f claudeStageFixture) profile {
	t.Helper()
	p, err := f.service.CreateProfile(profileCreateRequest{Name: "Legacy isolated", Kind: profileIsolated, Client: "codex"})
	if err != nil || len(p.Clients) != 1 {
		t.Fatalf("create Stage 1 Profile: %+v, %v", p, err)
	}
	return p
}

func TestClaudeStage2UpgradeIsExplicitAndConcurrent(t *testing.T) {
	f := newClaudeStageFixture(t)
	p := claudeStage2CodexOnly(t, f)
	codex := bindingFor(p)
	borrowed := codex
	borrowed.Client = claudeClient
	base := filepath.Join(f.state, "profiles", p.ID)
	home, runtime := filepath.Join(base, "claude"), filepath.Join(base, "claude-runtime")
	before := claudeStage2Registry(t, f)
	if _, err := f.service.ResolveProfileClient(profileClientRequest{borrowed}); !errors.Is(err, ErrProfileIdentity) {
		t.Fatalf("resolved an unprovisioned binding: %v", err)
	}
	s := session{CLI: claudeClient, Profile: &borrowed}
	if _, _, err := f.service.RecoveryMetadata(s); !errors.Is(err, ErrProfileIdentity) {
		t.Fatalf("recovery admitted an unprovisioned binding: %v", err)
	}
	if _, err := f.service.InspectClaudeAccount(context.Background(), borrowed); !errors.Is(err, ErrProfileIdentity) {
		t.Fatalf("account inspection admitted an unprovisioned binding: %v", err)
	}
	for _, path := range []string{home, runtime} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("read-only operation changed %q: %v", path, err)
		}
	}
	if !bytes.Equal(before, claudeStage2Registry(t, f)) {
		t.Fatal("read-only operation changed the Profile registry")
	}

	if err := os.Chmod(base, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.EnsureProfileClaudeBinding(p.ID); !errors.Is(err, ErrProfileHome) {
		t.Fatalf("upgraded under an insecure parent: %v", err)
	}
	if err := os.Chmod(base, 0700); err != nil {
		t.Fatal(err)
	}
	claudeFixtureMkdir(t, runtime)
	writeClaudeFixture(t, filepath.Join(runtime, "foreign-file"), "unregistered data")
	if _, err := f.service.EnsureProfileClaudeBinding(p.ID); !errors.Is(err, ErrProfileHome) {
		t.Fatalf("adopted an unregistered runtime: %v", err)
	}
	if _, err := os.Lstat(home); !os.IsNotExist(err) || !bytes.Equal(before, claudeStage2Registry(t, f)) {
		t.Fatalf("failed upgrade left part of a Claude binding: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(runtime, "foreign-file")); err != nil || string(data) != "unregistered data" {
		t.Fatalf("failed upgrade changed unregistered data: %q, %v", data, err)
	}
	for _, path := range []string{filepath.Join(runtime, "foreign-file"), runtime} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}

	type outcome struct {
		b   profileBinding
		err error
	}
	const callers = 8
	results := make(chan outcome, callers)
	var calls sync.WaitGroup
	for range callers {
		calls.Go(func() {
			b, err := f.service.EnsureProfileClaudeBinding(p.ID)
			results <- outcome{b, err}
		})
	}
	calls.Wait()
	close(results)
	var binding profileBinding
	for r := range results {
		if r.err != nil || r.b.Client != claudeClient || r.b.ProfileID != p.ID || r.b.EnvironmentID == codex.EnvironmentID {
			t.Fatalf("upgrade returned %+v", r)
		}
		if binding != (profileBinding{}) && r.b != binding {
			t.Fatalf("concurrent upgrade returned different bindings: %+v and %+v", binding, r.b)
		}
		binding = r.b
	}
	profiles, err := f.service.Profiles()
	if err != nil || len(profiles) != 1 || len(profiles[0].Clients) != 2 || !reflect.DeepEqual(profiles[0].Clients[0], p.Clients[0]) ||
		claudeBindingForTest(t, profiles[0]) != binding {
		t.Fatalf("incorrect persisted upgrade: %+v, %v", profiles, err)
	}
	f.resolve(t, binding)
	assertEmptyPrivateClaudeRoot(t, home)
	assertEmptyPrivateClaudeRoot(t, runtime)
}

func TestClaudeStage2DefaultInitializationAndSelection(t *testing.T) {
	for _, tc := range []struct {
		name                                             string
		claudeFirst, codexData, claudeData, legacyClaude bool
		codexAvailable                                   bool
	}{
		{name: "clean workspace"},
		{name: "clean Claude-only workspace", claudeFirst: true},
		{name: "existing Claude-only workspace", claudeFirst: true, claudeData: true},
		{name: "existing Claude through workspace initialization", claudeData: true},
		{name: "legacy Claude session", claudeFirst: true, legacyClaude: true},
		{name: "Claude first with existing Codex", claudeFirst: true, codexData: true},
		{name: "existing Codex and Claude", codexData: true, claudeData: true, codexAvailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClaudeStageFixtureWithoutData(t)
			if tc.codexAvailable {
				installClaudeTestCodex(t, f.bin)
			}
			if tc.codexData {
				writeClaudeFixture(t, filepath.Join(f.root, "codex", "config.toml"), "")
			}
			if tc.claudeData {
				claudeFixtureMkdir(t, f.config)
				writeClaudeFixture(t, filepath.Join(f.config, "existing-data"), "synthetic existing settings")
			}
			if tc.legacyClaude {
				old := session{ID: "0123456789abcdef0123456789abcdef", CLI: claudeClient, WorkingDirectory: f.project, Mode: "local"}
				if err := withSessions(func([]session) ([]session, error) { return []session{old}, nil }); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.claudeFirst {
				p, err := f.service.EnsureProfiles()
				if err != nil {
					t.Fatal(err)
				}
				if tc.codexData && (p.Name != "Existing environment" || p.Kind != profileExisting) {
					t.Fatalf("Codex data did not get an existing Profile: %+v", p)
				}
				if tc.codexData {
					mustProfile(t, f.service, "Unselected isolated")
				}
				if !tc.codexData && !tc.claudeData && (p.Name != "Default" || p.Kind != profileIsolated || len(p.Clients) != 2) {
					t.Fatalf("empty workspace did not get a dual-client Default: %+v", p)
				}
			}
			b, err := defaultNewCLIProfile(claudeClient)
			if err != nil {
				t.Fatal(err)
			}
			e := f.resolve(t, b)
			if tc.claudeData || tc.legacyClaude || tc.codexData {
				if e.Kind != profileExisting || e.ProfileName != "Claude environment" || e.Home != f.config {
					t.Fatalf("Claude data did not get its existing environment: %+v", e)
				}
			} else if e.Kind != profileIsolated || e.ProfileName != "Default" || e.Home == f.config {
				t.Fatalf("Claude did not get an isolated Default: %+v", e)
			} else {
				profiles, err := f.service.Profiles()
				if err != nil || len(profiles) != 1 || len(profiles[0].Clients) != 2 {
					t.Fatalf("expected one dual-client Default: %+v, %v", profiles, err)
				}
				if _, err := os.Lstat(f.config); !os.IsNotExist(err) {
					t.Fatalf("clean installation touched the ambient Claude directory: %v", err)
				}
			}
			if tc.codexData {
				codex, err := f.service.EnsureCodexProfileBinding()
				if err != nil {
					t.Fatal(err)
				}
				if e := f.resolve(t, codex); e.Kind != profileExisting || e.Home != filepath.Join(f.root, "codex") {
					t.Fatalf("Claude startup bypassed existing Codex data: %+v", e)
				}
			}

			p := claudeStage2CodexOnly(t, f)
			if err := f.service.SelectProfile(bindingFor(p)); err != nil {
				t.Fatal(err)
			}
			selected, err := defaultNewCLIProfile(claudeClient)
			if err != nil || selected.ProfileID != p.ID {
				t.Fatalf("Claude default bypassed the selected isolated Profile: %+v, %v", selected, err)
			}
			got, err := f.service.EnsureClaudeProfileBinding()
			if err != nil || got != selected {
				t.Fatalf("Claude UI binding disagreed with CLI: %+v, %v", got, err)
			}
		})
	}
}

func installClaudeTestCodex(t *testing.T, bin string) {
	t.Helper()
	if err := writeNativeClientFixture(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho 'codex-cli 0.172.0'\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeStage2WorkspaceDefaultWithAmbientClaudeData(t *testing.T) {
	for _, tc := range []struct {
		name, otherClient, wantClient, wantName string
		wantKind                                profileKind
		codexData, wantClaudeProfile            bool
	}{
		{name: "Claude only", wantClient: claudeClient, wantName: "Claude environment", wantKind: profileExisting, wantClaudeProfile: true},
		{name: "Codex installed", otherClient: "codex", wantClient: "codex", wantName: "Default", wantKind: profileIsolated, wantClaudeProfile: true},
		{name: "Codex installed with data", otherClient: "codex", wantClient: "codex", wantName: "Existing environment", wantKind: profileExisting, codexData: true, wantClaudeProfile: true},
		{name: "Antigravity installed", otherClient: agyClient, wantClient: "codex", wantName: "Default", wantKind: profileIsolated},
		{name: "Claude unavailable", otherClient: "none", wantClient: "codex", wantName: "Default", wantKind: profileIsolated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClaudeStageFixtureWithoutData(t)
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			ambient := filepath.Join(f.root, ".claude")
			claudeFixtureMkdir(t, ambient)
			writeClaudeFixture(t, filepath.Join(ambient, "existing-data"), "synthetic Claude settings")
			switch tc.otherClient {
			case "codex":
				installClaudeTestCodex(t, f.bin)
			case agyClient:
				if err := writeNativeClientFixture(filepath.Join(f.bin, agyClient), []byte("#!/bin/sh\necho 1.0.0\n"), 0700); err != nil {
					t.Fatal(err)
				}
			case "none":
				if err := os.Remove(filepath.Join(f.bin, claudeClient)); err != nil {
					t.Fatal(err)
				}
			}
			for _, client := range []string{claudeClient, "codex", agyClient} {
				path := filepath.Join(f.bin, client)
				if _, err := os.Stat(path); err == nil {
					warmFixtureExecutable(t, path, "--version")
				}
			}
			if tc.codexData {
				writeClaudeFixture(t, filepath.Join(f.root, "codex", "config.toml"), "")
			}
			p, err := f.service.EnsureProfiles()
			if err != nil || p.Kind != tc.wantKind || p.Name != tc.wantName {
				t.Fatalf("initialized %+v, %v, want %s (%s)", p, err, tc.wantName, tc.wantKind)
			}
			env, err := f.service.Environment()
			if err != nil || env.Profile == nil || env.Profile.ProfileID != p.ID || env.Profile.Client != tc.wantClient {
				t.Fatalf("selected %+v, %v, want %s binding for %s", env.Profile, err, tc.wantClient, p.Name)
			}
			if tc.wantClient == claudeClient && env.LocalHome != ambient {
				t.Fatal("Claude Profile did not bind the ambient configuration")
			}
			profiles, err := f.service.Profiles()
			if err != nil {
				t.Fatal(err)
			}
			foundClaude := false
			for _, registered := range profiles {
				if registered.Name == "Claude environment" && registered.Kind == profileExisting &&
					len(registered.Clients) == 1 && registered.Clients[0].Client == claudeClient {
					foundClaude = true
				}
			}
			if foundClaude != tc.wantClaudeProfile {
				t.Fatalf("Claude environment registration = %t, want %t: %+v", foundClaude, tc.wantClaudeProfile, profiles)
			}
		})
	}
}

func TestClaudeStage2IsolatedEnvironmentStripsAmbientAuth(t *testing.T) {
	f := newClaudeStageFixture(t)
	drop := []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_FUTURE_SELECTOR",
		"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_API_KEY_HELPER_TTL_MS", "CLAUDE_CODE_USE_BEDROCK",
		"CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY", "CLAUDE_CODE_USE_ANTHROPIC_AWS",
		"CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_MANTLE", "CLAUDE_CODE_USE_FUTURE_PROVIDER", "AGENT_HARBOR_MAGPIE_KEY",
	}
	for _, key := range drop {
		t.Setenv(key, "ambient-test-value")
	}
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(f.root, "ssh.sock"))
	t.Setenv("GIT_AUTHOR_NAME", "Fixture")
	t.Setenv("TMPDIR", filepath.Join(f.root, "ambient-tmp"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(f.root, "ambient-runtime"))
	p := mustProfile(t, f.service, "Isolated")
	e := f.resolve(t, claudeBindingForTest(t, p))
	for _, pair := range e.Environment {
		key, _, _ := strings.Cut(pair, "=")
		for _, removed := range drop {
			if key == removed {
				t.Fatalf("isolated subprocess inherited %s", key)
			}
		}
	}
	for key, want := range map[string]string{
		"HOME": f.root, "PATH": f.bin, "GIT_AUTHOR_NAME": "Fixture", "SSH_AUTH_SOCK": filepath.Join(f.root, "ssh.sock"),
		"CLAUDE_CONFIG_DIR": e.Home, "TMPDIR": e.Runtime, "XDG_RUNTIME_DIR": e.Runtime,
	} {
		if got := environmentValue(e.Environment, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	existing, err := f.service.CreateProfile(profileCreateRequest{
		Name: "Existing", Client: claudeClient, Kind: profileExisting, ExistingHome: f.config,
	})
	if err != nil {
		t.Fatal(err)
	}
	shared := f.resolve(t, claudeBindingForTest(t, existing))
	if environmentValue(shared.Environment, "ANTHROPIC_API_KEY") != "ambient-test-value" ||
		environmentValue(shared.Environment, "CLAUDE_CODE_USE_FUTURE_PROVIDER") != "ambient-test-value" ||
		environmentValue(shared.Environment, "CLAUDE_CONFIG_DIR") != f.config {
		t.Fatal("the existing Profile lost its ambient configuration")
	}
}

func TestClaudeStage2RejectsUnsafeOrReplacedRoots(t *testing.T) {
	for _, dir := range []string{"claude", "claude-runtime"} {
		t.Run(dir, func(t *testing.T) {
			f := newClaudeStageFixtureWithoutData(t)
			p := mustProfile(t, f.service, "Isolated")
			b := claudeBindingForTest(t, p)
			e := f.resolve(t, b)
			s, err := f.service.Create(sessionDraft{Client: claudeClient, Profile: &b, Connection: "local", Directory: f.project})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.state, "profiles", p.ID, dir)
			check := func(want error) {
				t.Helper()
				if _, err := f.service.ResolveProfileClient(profileClientRequest{b}); !errors.Is(err, want) {
					t.Fatalf("resolution accepted changed directory %s: %v", path, err)
				}
				if _, _, err := f.service.RecoveryMetadata(s); !errors.Is(err, want) {
					t.Fatalf("recovery accepted changed directory %s: %v", path, err)
				}
			}
			if err := os.Chmod(path, 0750); err != nil {
				t.Fatal(err)
			}
			check(ErrProfileHome)
			if err := claudeHookEnvironment(s, e, f.herdr, e.Environment); !errors.Is(err, ErrProfileHome) {
				t.Fatalf("hook preparation accepted non-private root: %v", err)
			}
			if _, err := claudeEvidenceForBinary(s, e, filepath.Join(f.bin, "claude"), e.Environment); !errors.Is(err, ErrProfileHome) {
				t.Fatalf("launch evidence accepted non-private root: %v", err)
			}
			if err := os.Rename(path, path+"-old"); err != nil {
				t.Fatal(err)
			}
			check(ErrProfileHome)
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatalf("a read path recreated %s: %v", path, err)
			}
			claudeFixtureMkdir(t, path)
			check(ErrProfileIdentity)
		})
	}
}

func newClaudeStage2HookFixture(t *testing.T) claudeStageFixture {
	t.Helper()
	f := newClaudeStageFixtureWithoutData(t)
	writeClaudeFixture(t, f.herdr, `#!/bin/sh
case "$*" in
 'integration status')
   if [ -f "$CLAUDE_CONFIG_DIR/hooks/herdr-agent-state.sh" ]; then
     echo 'claude: current (v11)'
   else
     echo 'claude: not installed'
   fi;;
 'integration install claude')
   [ "$PWD" = "$HOME/project" ] || exit 3
   /bin/mkdir -p "$CLAUDE_CONFIG_DIR/hooks" || exit 3
   echo 'synthetic hook' > "$CLAUDE_CONFIG_DIR/hooks/herdr-agent-state.sh"
   printf '{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"bash \047%s\047 session"}]}]}}\n' "$CLAUDE_CONFIG_DIR/hooks/herdr-agent-state.sh" > "$CLAUDE_CONFIG_DIR/settings.json"
   printf '%s\n' "$CLAUDE_CONFIG_DIR" >> "$HOME/install-log";;
 'agent resume-command') printf '{"version":1,"kind":"claude","argv":["claude","--resume","02412345-6789-7abc-8def-0123456789ab"]}\n';;
 'plugin pane open '*) echo '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p2","tab_id":"w1:t2"}}}}';;
 *) echo '{}';;
esac
`)
	return f
}

func TestClaudeStage2HookPreparation(t *testing.T) {
	for _, state := range []string{"automatic", "disabled", "missing python", "existing", "skipped"} {
		t.Run(state, func(t *testing.T) {
			f := newClaudeStage2HookFixture(t)
			var b profileBinding
			if state == "existing" {
				claudeFixtureMkdir(t, f.config)
				writeClaudeFixture(t, filepath.Join(f.config, "existing-data"), "fixture data")
				b = f.createProfile(t)
			} else {
				b = claudeBindingForTest(t, mustProfile(t, f.service, "Isolated"))
			}
			e := f.resolve(t, b)
			s := session{CLI: claudeClient, Profile: &b, WorkingDirectory: f.project}
			var prerequisite string
			switch state {
			case "disabled":
				writeClaudeFixture(t, filepath.Join(e.Home, "settings.json"), `{"disableAllHooks":true}`)
				prerequisite = "hooks are disabled"
			case "missing python":
				if err := os.Remove(filepath.Join(f.bin, "python3")); err != nil {
					t.Fatal(err)
				}
				prerequisite = "Python 3"
			case "skipped":
				s.RecoverySetupSkipped = true
			}
			prepare := func(s session, choice string, in io.Reader) error {
				return prepareClaudeRecovery(s, e, f.herdr, e.Environment, choice, in, io.Discard)
			}
			if state == "automatic" {
				for range 2 {
					if err := prepare(s, "", nil); err != nil {
						t.Fatalf("isolated preparation did not complete automatically: %v", err)
					}
				}
				if ready, err := claudeIntegrationReady(f.herdr, f.project, e.Environment); err != nil || !ready {
					t.Fatalf("installed hook is not ready: %v", err)
				}
				if installed, err := os.ReadFile(filepath.Join(f.root, "install-log")); err != nil || string(installed) != e.Home+"\n" {
					t.Fatalf("hook was installed in the wrong directory or more than once: %q, %v", installed, err)
				}
				return
			}
			if state == "skipped" {
				if err := prepare(s, "", nil); err != nil {
					t.Fatal(err)
				}
				s.RecoverySetupSkipped = false
			} else {
				if err := prepare(s, "", nil); !errors.Is(err, errRecoveryChoice) {
					t.Fatalf("expected an explicit recovery choice: %v", err)
				}
				if err := prepare(s, "", strings.NewReader("")); err == nil || !strings.Contains(err.Error(), "cancelled") {
					t.Fatalf("cancel did not abort: %v", err)
				}
				if prerequisite != "" {
					if err := prepare(s, "yes", nil); err == nil || !strings.Contains(err.Error(), prerequisite) {
						t.Fatalf("Prepare ignored the prerequisite: %v", err)
					}
				}
			}
			if err := prepare(s, "skip", nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(claudeHookPath(e.Home)); !os.IsNotExist(err) {
				t.Fatalf("hook installed without preparation: %v", err)
			}
		})
	}
}

func TestClaudeStage2CLIExplicitProvisioningAndAutomaticHook(t *testing.T) {
	f := newClaudeStage2HookFixture(t)
	a, b := claudeStage2CodexOnly(t, f), claudeStage2CodexOnly(t, f)
	cli := f.cli(t)
	if out, err := cli.command("profiles", "select", b.ID); err != nil {
		t.Fatalf("CLI select: %s, %v", out, err)
	}
	profiles, err := f.service.Profiles()
	if err != nil || len(profiles) != 2 || len(profiles[0].Clients) != 1 || len(profiles[1].Clients) != 2 {
		t.Fatalf("select failed to upgrade only the target Profile: %+v, %v", profiles, err)
	}
	out, err := cli.command("new", "--dir", f.project, "--client", claudeClient, "--profile", a.ID, "--pane", "--json")
	if err != nil {
		t.Fatalf("CLI session did not provision and prepare automatically: %s, %v", out, err)
	}
	var opened newSessionOutput
	if err := json.Unmarshal([]byte(out), &opened); err != nil || opened.ProfileID != a.ID || opened.CLI != claudeClient {
		t.Fatalf("CLI did not use the requested Profile: %s, %v", out, err)
	}
	if selected, err := defaultNewCLIProfile(claudeClient); err != nil || selected.ProfileID != b.ID {
		t.Fatalf("explicit launch changed the selected Profile: %+v, %v", selected, err)
	}
	home := filepath.Join(f.state, "profiles", a.ID, "claude")
	if installed, err := os.ReadFile(filepath.Join(f.root, "install-log")); err != nil || string(installed) != home+"\n" {
		t.Fatalf("CLI prepared the wrong hook: %q, %v", installed, err)
	}
}

func TestClaudeStage2RecoversOriginalIsolationWhileAnotherProfileIsSelected(t *testing.T) {
	f := newClaudeStage2HookFixture(t)
	a := claudeBindingForTest(t, mustProfile(t, f.service, "Profile A"))
	b := claudeBindingForTest(t, mustProfile(t, f.service, "Profile B"))
	ae, be := f.resolve(t, a), f.resolve(t, b)
	if err := f.service.SelectProfile(a); err != nil {
		t.Fatal(err)
	}
	s := f.readySession(t)
	if *s.Profile != a {
		t.Fatalf("session used the wrong starting Profile: %+v", s.Profile)
	}
	f.config = ae.Home
	transcript := f.transcript(t, f.project)
	draftB := sessionDraft{Client: claudeClient, Profile: &b, Connection: "local", Directory: f.project}
	if err := f.service.PrepareRecovery(draftB); err != nil {
		t.Fatal(err)
	}
	sessionB, err := f.service.Create(draftB)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.SelectProfile(b); err != nil {
		t.Fatal(err)
	}
	if sessions, err := f.service.ProfileSessions(profileClientRequest{b}); err != nil || len(sessions) != 1 || sessions[0].ID != sessionB.ID {
		t.Fatalf("Profile B session scope: %+v, %v", sessions, err)
	}

	settingsB := filepath.Join(be.Home, "settings.json")
	writeClaudeFixture(t, settingsB, `{"disableAllHooks":true}`)
	transcriptB := filepath.Join(be.Home, "projects", "encoded-project", claudeFixtureA+".jsonl")
	claudeFixtureMkdir(t, filepath.Dir(transcriptB))
	writeClaudeFixture(t, transcriptB, "{\"cwd\":"+jsonString(f.project)+"}\n")
	if err := os.Rename(transcript, transcript+".away"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.service.RecoveryMetadata(s); err == nil || !strings.Contains(err.Error(), "transcript") {
		t.Fatalf("recovery accepted the transcript in Profile B instead of A: %v", err)
	}
	if err := os.Rename(transcript+".away", transcript); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.service.ClaudeRecoveryConnectionChanged(s); err != nil || changed {
		t.Fatalf("Profile B settings affected Profile A's recorded connection: %v, %v", changed, err)
	}
	_, fingerprint, err := f.service.RecoveryMetadata(s)
	if err != nil || fingerprint == "" {
		t.Fatalf("recovery did not use Profile A's hook and transcript: %q, %v", fingerprint, err)
	}
	cli := f.cli(t)
	resultFile, err := os.CreateTemp(f.state, "recovery-result-")
	if err != nil {
		t.Fatal(err)
	}
	if err := resultFile.Close(); err != nil {
		t.Fatal(err)
	}
	launchResult := resultFile.Name()
	cli.env = append(cli.env,
		"AGENT_HARBOR_BRIDGE_SESSION="+s.ID, "AGENT_HARBOR_BRIDGE_ACTION=query",
		"AGENT_HARBOR_BRIDGE_EXPECTED="+sessionStamp(s), "AGENT_HARBOR_BRIDGE_RECOVERY_RESULT="+launchResult,
		"AGENT_HARBOR_BRIDGE_RECOVERY_FINGERPRINT="+fingerprint,
	)
	if out, err := cli.command("_pane"); err != nil {
		t.Fatalf("recover Profile A: %s, %v", out, err)
	}
	if err := awaitRecoveryLaunch(launchResult); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(f.root, "launched")); err != nil ||
		string(got) != ae.Home+"\n"+a.EnvironmentID+"\n--resume "+claudeFixtureA+"\n" {
		t.Fatalf("recovery launched with the wrong binding or conversation: %q, %v", got, err)
	}
	if got, err := os.ReadFile(settingsB); err != nil || string(got) != `{"disableAllHooks":true}` {
		t.Fatalf("recovery rewrote Profile B settings: %q, %v", got, err)
	}
}

func TestClaudeStage2InspectAccountIsReadOnlyAndSanitized(t *testing.T) {
	f := newClaudeStageFixtureWithoutData(t)
	a := claudeBindingForTest(t, mustProfile(t, f.service, "Profile A"))
	b := claudeBindingForTest(t, mustProfile(t, f.service, "Profile B"))
	ae, be := f.resolve(t, a), f.resolve(t, b)
	if err := f.service.SelectProfile(b); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(f.bin, "claude")
	writeClaudeFixture(t, binary, `#!/bin/sh
[ "$*" = 'auth status --json' ] || exit 4
[ "$PWD" = "$CLAUDE_CONFIG_DIR" ] || exit 4
[ -z "$ANTHROPIC_API_KEY" ] || exit 4
if [ "$CLAUDE_TEST_HANG" = yes ]; then exec /bin/sleep 10; fi
printf '{"configDirectory":"%s","loggedIn":%s,"authMethod":"%s","apiProvider":"%s","email":"secret@example.test","token":"private-fixture-token"}\n' "${CLAUDE_TEST_AUTH_DIR-$CLAUDE_CONFIG_DIR}" "$CLAUDE_TEST_LOGGED_IN" "$CLAUDE_TEST_AUTH_METHOD" "$CLAUDE_TEST_API_PROVIDER"
echo 'secret diagnostic marker' >&2
[ "$CLAUDE_TEST_LOGGED_IN" = true ]
`)
	t.Setenv("ANTHROPIC_API_KEY", "ambient-secret-marker")
	t.Setenv("CLAUDE_TEST_LOGGED_IN", "true")
	t.Setenv("CLAUDE_TEST_AUTH_METHOD", "claude.ai")
	t.Setenv("CLAUDE_TEST_API_PROVIDER", "firstParty")
	before := claudeStage2Registry(t, f)
	got, err := f.service.InspectClaudeAccount(context.Background(), a)
	want := claudeAccountStatus{Binding: a, ProfileName: "Profile A", Kind: profileIsolated, ConfigDir: ae.Home,
		LoggedIn: true, AuthMethod: "claude.ai", APIProvider: "firstParty", Checked: true}
	if err != nil || got != want {
		t.Fatalf("incorrect account status: %+v, %v", got, err)
	}
	t.Setenv("CLAUDE_TEST_LOGGED_IN", "false")
	t.Setenv("CLAUDE_TEST_AUTH_METHOD", "none")
	got, err = f.service.InspectClaudeAccount(context.Background(), b)
	if err != nil || !got.Checked || got.LoggedIn || got.AuthMethod != "none" || got.ConfigDir != be.Home {
		t.Fatalf("signed-out exit did not return a checked result: %+v, %v", got, err)
	}
	t.Setenv("CLAUDE_TEST_AUTH_DIR", be.Home)
	if got, err := f.service.InspectClaudeAccount(context.Background(), a); !errors.Is(err, errClaudeAuthDirectory) || got.Checked || got.AuthMethod != "" {
		t.Fatalf("mismatched configuration directory admitted: %+v, %v", got, err)
	}
	t.Setenv("CLAUDE_TEST_AUTH_DIR", "")
	t.Setenv("CLAUDE_TEST_LOGGED_IN", "true")
	t.Setenv("CLAUDE_TEST_AUTH_METHOD", "claude.ai")
	got, err = f.service.InspectClaudeAccount(context.Background(), a)
	if err != nil || got.Checked || got.LoggedIn || got.AuthMethod != "" || got.Notice != "Claude auth status did not report configDirectory; open a Claude session to verify login." {
		t.Fatalf("missing configuration directory reported a verified login: %+v, %v", got, err)
	}
	connection, err := claudeConnectionEvidence(binary, ae.Home, ae.Home, f.resolve(t, a).Environment)
	if err != nil || connection.AuthMethod != "claude.ai" {
		t.Fatalf("launch evidence rejected a missing configuration directory: %+v, %v", connection, err)
	}
	t.Setenv("CLAUDE_TEST_AUTH_DIR", ae.Home)
	t.Setenv("CLAUDE_TEST_AUTH_METHOD", "private-fixture-token")
	t.Setenv("CLAUDE_TEST_API_PROVIDER", "secret@example.test")
	got, err = f.service.InspectClaudeAccount(context.Background(), a)
	if err != nil || !got.Checked || got.AuthMethod != "other" || got.APIProvider != "other" {
		t.Fatalf("unexpected account fields were returned: %+v, %v", got, err)
	}
	content, err := json.Marshal(got)
	if err != nil || bytes.Contains(content, []byte("secret")) || bytes.Contains(content, []byte("private-fixture")) {
		t.Fatalf("raw account fields escaped sanitization: %s, %v", content, err)
	}
	t.Setenv("CLAUDE_TEST_LOGGED_IN", "malformed")
	if got, err := f.service.InspectClaudeAccount(context.Background(), a); err != nil || got.Checked || got.Notice == "" {
		t.Fatalf("malformed auth reply treated as signed out: %+v, %v", got, err)
	}
	t.Setenv("CLAUDE_TEST_HANG", "yes")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if got, err := f.service.InspectClaudeAccount(ctx, a); !errors.Is(err, context.DeadlineExceeded) || got.Checked {
		t.Fatalf("probe ignored caller deadline: %+v, %v", got, err)
	}
	for _, path := range []string{ae.Home, be.Home, ae.Runtime, be.Runtime} {
		assertEmptyPrivateClaudeRoot(t, path)
	}
	if !bytes.Equal(before, claudeStage2Registry(t, f)) {
		t.Fatal("account inspection modified the Profile registry")
	}
}
