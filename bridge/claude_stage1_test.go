package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeClaudeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeOnlyOnboarding(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", filepath.Join(root, "bridge"))
	t.Setenv("PATH", root)
	t.Setenv("AGENT_HARBOR_HERDR_BIN", filepath.Join(root, "herdr"))
	writeClaudeFixture(t, filepath.Join(root, "herdr"), "#!/bin/sh\nprintf 'herdr 0.9.5\\n'\n")
	probe := filepath.Join(root, "claude-probed")
	t.Setenv("CLAUDE_PROBE_MARKER", probe)
	writeClaudeFixture(t, filepath.Join(root, "claude"), "#!/bin/sh\nprintf '%s' \"$*\" > \"$CLAUDE_PROBE_MARKER\"\necho '2.1.332 (Claude Code)'\n")

	report, err := (harborService{}).Onboarding()
	if err != nil || !report.Ready || report.Claude != "" {
		t.Fatalf("Claude-only onboarding failed: %+v, %v", report, err)
	}
	if err := ensureOnboarding(harborService{}); err != nil {
		t.Fatalf("Claude-only workspace entry blocked: %v", err)
	}
	if _, err := os.Stat(probe); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ready path probed Claude: %v", err)
	}

	writeClaudeFixture(t, filepath.Join(root, "herdr"), "#!/bin/sh\nprintf 'herdr 0.9.4\\n'\n")
	report, err = (harborService{}).Onboarding()
	if err != nil || report.Ready || report.Claude != "2.1.332" {
		t.Fatalf("fallback dependency report failed: %+v, %v", report, err)
	}
}

const (
	claudeFixtureA = "02412345-6789-7abc-8def-0123456789ab"
	claudeFixtureB = "02412345-6789-7abc-8def-0123456789bb"
	claudeFixtureC = "02412345-6789-7abc-8def-0123456789cc"
)

func claudeFixtureReference(id string) herdrIdentity {
	return herdrIdentity{Agent: "claude", Source: "herdr:claude", Kind: "id", Value: id}
}

func claudeFixtureMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeVersionHonorsClientManager(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", filepath.Join(root, "bridge"))
	env := []string{"PATH=" + root}
	fixture := filepath.Join(root, "claude")
	writeClaudeFixture(t, fixture, "#!/bin/sh\ncase \"$*\" in 'agents --json') echo '[]';; *) echo '2.1.6';; esac\n")
	warmFixtureExecutable(t, fixture, "--version")
	if got := claudeVersion(env); got != "2.1.6" {
		t.Fatalf("semver probe = %q", got)
	}
	custom := filepath.Join(root, "custom")
	writeClaudeFixture(t, custom, "#!/bin/sh\ncase \"$*\" in 'agents --json') echo '[]';; *) echo '2.1.9 (Claude Code)';; esac\n")
	warmFixtureExecutable(t, custom, "--version")
	if _, err := setCLICustomPath(context.Background(), "claude", custom); err != nil {
		t.Fatal(err)
	}
	if got := claudeVersion(env); got != "2.1.9" {
		t.Fatalf("custom probe = %q", got)
	}
	writeClaudeFixture(t, custom, "#!/bin/sh\ncase \"$*\" in 'agents --json') echo '[]';; *) echo '2.1.9 (some other tool)';; esac\n")
	warmFixtureExecutable(t, custom, "--version")
	if got := claudeVersion(env); got != "" {
		t.Fatalf("unrecognized output treated as Claude readiness: %q", got)
	}
	if got := clientLabel("claude"); got != "Claude Code" {
		t.Fatal(got)
	}
}

func TestClaudeOnlyRemotePreparation(t *testing.T) {
	b := newTestBridge(t)
	bin := filepath.Join(b.root, "bin")
	if err := os.Remove(filepath.Join(bin, "codex")); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(b.root, ".claude")
	herdr := filepath.Join(bin, "herdr")
	b.env = append(b.env, "BRIDGE_TEST_ONBOARDING=1", "PATH="+bin, "CLAUDE_CONFIG_DIR="+config, "AGENT_HARBOR_HERDR_BIN="+herdr)
	writeClaudeFixture(t, herdr, `#!/bin/sh
case "$*" in
 *--version*) echo 'herdr 0.9.5';;
 *'session list --json'*) if test -f "$HOME/server-started"; then echo '{"sessions":[{"name":"agent-harbor","running":true}]}'; else echo '{"sessions":[]}'; fi;;
 *' server') : > "$HOME/server-started";;
 *'plugin link'*) echo '{}';;
esac
`)
	state := filepath.Join(b.root, "bridge")
	if out, err := b.command("remote", "prepare", "--state", state, "--native"); err != nil {
		t.Fatalf("Herdr-only remote preparation: %s, %v", out, err)
	}
	writeClaudeFixture(t, filepath.Join(bin, "claude"), "#!/bin/sh\ncase \"$*\" in 'agents --json') echo '[]';; *) echo '2.1.332 (Claude Code)';; esac\n")
	if out, err := b.command("remote", "prepare", "--state", state, "--native"); err != nil {
		t.Fatalf("Claude-only remote preparation: %s, %v", out, err)
	}
	remote, err := readRemoteWorkspace(state)
	if err != nil || environmentValue(remote.Environment, "CLAUDE_CONFIG_DIR") != config {
		t.Fatalf("remote Claude path was not forwarded: %+v, %v", remote, err)
	}
}

type claudeStageFixture struct {
	root, state, bin, config, project, herdr string
	service                                  harborService
}

func newClaudeStageFixture(t *testing.T) claudeStageFixture {
	t.Helper()
	f := newClaudeStageFixtureWithoutData(t)
	claudeFixtureMkdir(t, f.config)
	writeClaudeFixture(t, filepath.Join(f.config, "existing-data"), "synthetic preexisting Claude data")
	return f
}

func newClaudeStageFixtureWithoutData(t *testing.T) claudeStageFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := claudeStageFixture{
		root: root, state: filepath.Join(root, "state"), bin: filepath.Join(root, "bin"),
		config: filepath.Join(root, "Claude's config"), project: filepath.Join(root, "project"),
		herdr: filepath.Join(root, "bin", "herdr"),
	}
	for _, dir := range []string{f.bin, f.project, filepath.Join(root, "codex"), filepath.Join(root, "sqlite")} {
		claudeFixtureMkdir(t, dir)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", f.state)
	t.Setenv("HOME", root)
	t.Setenv("PATH", f.bin)
	t.Setenv("CLAUDE_CONFIG_DIR", f.config)
	t.Setenv("CODEX_HOME", filepath.Join(root, "codex"))
	t.Setenv("CODEX_SQLITE_HOME", filepath.Join(root, "sqlite"))
	t.Setenv("HERDR_BIN_PATH", f.herdr)
	t.Setenv("AGENT_HARBOR_HERDR_BIN", f.herdr)
	t.Setenv(originalEnvKey, "")
	if err := os.Unsetenv(originalEnvKey); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_FIXTURE_AGENTS", "[]")
	writeClaudeFixture(t, filepath.Join(f.bin, "python3"), "#!/bin/sh\nexit 0\n")
	writeClaudeFixture(t, filepath.Join(f.bin, "claude"), `#!/bin/sh
case "$*" in
 --version) echo '2.1.332 (Claude Code)';;
 'auth status --json') printf '{"configDirectory":"%s","authMethod":"oauth","apiProvider":"firstParty","token":"private-fixture-token"}\n' "${CLAUDE_FIXTURE_AUTH_DIR:-$CLAUDE_CONFIG_DIR}";;
 'agents --json')
   printf '%s' "${CLAUDE_FIXTURE_AGENTS-[]}"
   printf '%s' "$CLAUDE_FIXTURE_AGENTS_STDERR" >&2
   if [ "$CLAUDE_FIXTURE_AGENTS_WAIT" = yes ]; then exec /bin/sleep 10; fi
   exit "${CLAUDE_FIXTURE_AGENTS_EXIT:-0}";;
 *) printf '%s\n%s\n%s\n' "$CLAUDE_CONFIG_DIR" "$AH_PROFILE_ENVIRONMENT" "$*" > "$HOME/launched";;
esac
`)
	writeClaudeFixture(t, f.herdr, `#!/bin/sh
case "$*" in
 'integration status')
   if [ -f "$CLAUDE_CONFIG_DIR/hooks/herdr-agent-state.sh" ]; then echo 'claude: current (v11)'; else echo 'claude: not installed'; fi;;
 'integration install claude')
   [ "$PWD" = "$HOME/project" ] || exit 3
   /bin/mkdir -p "$CLAUDE_CONFIG_DIR/hooks"
   echo 'synthetic hook' > "$CLAUDE_CONFIG_DIR/hooks/herdr-agent-state.sh"
   /bin/cp "$HOME/herdr-settings.json" "$CLAUDE_CONFIG_DIR/settings.json"
   echo installed >> "$HOME/install-log";;
 'agent resume-command') printf '{"version":1,"kind":"claude","argv":["claude","--resume","02412345-6789-7abc-8def-0123456789ab"]}\n';;
 'plugin pane open '*)
   for arg in "$@"; do
      case "$arg" in AGENT_HARBOR_BRIDGE_RECOVERY_RESULT=*) echo '{}' > "${arg#*=}";; esac
   done
   echo '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p2","tab_id":"w1:t2"}}}}';;
 'pane get '*) if [ -f "$HOME/pane-report" ]; then /bin/cat "$HOME/pane-report"; else echo '{"result":{"pane":{}}}'; fi;;
 *) echo '{}';;
esac
`)
	hook := "'" + strings.ReplaceAll(filepath.Join(f.config, "hooks", "herdr-agent-state.sh"), "'", "'\"'\"'") + "'"
	settings := fmt.Sprintf(`{"hooks":{"SessionStart":[{"matcher":"^(startup|resume|clear|compact|fork)$","hooks":[{"type":"command","command":%s}]}]}}`, jsonString("bash "+hook+" session"))
	writeClaudeFixture(t, filepath.Join(f.root, "herdr-settings.json"), settings)
	return f
}

func jsonString(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func (f claudeStageFixture) createProfile(t *testing.T) profileBinding {
	t.Helper()
	p, err := f.service.ensureClaudeProfile()
	if err != nil {
		t.Fatal(err)
	}
	b, err := bindingOf(p, claudeClient)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f claudeStageFixture) createSession(t *testing.T) session {
	t.Helper()
	s, err := f.service.Create(sessionDraft{Client: claudeClient, Connection: "local", Directory: f.project})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f claudeStageFixture) resolve(t *testing.T, b profileBinding) profileClientEnvironment {
	t.Helper()
	e, err := f.service.ResolveProfileClient(profileClientRequest{b})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestClaudeProfileDefaultsToSelectedBinding(t *testing.T) {
	f := newClaudeStageFixture(t)
	first := f.createProfile(t)
	otherHome := filepath.Join(f.root, "second-claude")
	claudeFixtureMkdir(t, otherHome)
	other, err := f.service.CreateProfile(profileCreateRequest{Name: "Other Claude", Kind: profileExisting, Client: claudeClient, ExistingHome: otherHome})
	if err != nil {
		t.Fatal(err)
	}
	second, err := bindingOf(other, claudeClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.SelectProfile(second); err != nil {
		t.Fatal(err)
	}
	got, err := f.service.EnsureClaudeProfileBinding()
	if err != nil || got != second {
		t.Fatalf("selected Claude binding = %+v, %v, want %+v (first: %+v)", got, err, second, first)
	}
}

func TestClaudeProfileDedicatedBindingAndDirectoryIdentity(t *testing.T) {
	f := newClaudeStageFixture(t)
	codex, err := f.service.CreateProfile(profileCreateRequest{Name: "Existing environment", Kind: profileExisting, ExistingHome: filepath.Join(f.root, "codex"), ExistingSQLite: filepath.Join(f.root, "sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindingOf(codex, claudeClient); !errors.Is(err, ErrProfileUnsupported) {
		t.Fatalf("Claude borrowed Codex root: %v", err)
	}
	borrowed, _ := bindingOf(codex, "codex")
	borrowed.Client = claudeClient
	if _, err := f.service.ResolveProfileClient(profileClientRequest{borrowed}); !errors.Is(err, ErrProfileIdentity) {
		t.Fatalf("borrowed binding executable: %v", err)
	}

	const callers = 6
	ids := make(chan profileBinding, callers)
	errs := make(chan error, callers)
	var calls sync.WaitGroup
	for range callers {
		calls.Go(func() {
			p, err := f.service.ensureClaudeProfile()
			if err != nil {
				errs <- err
				return
			}
			b, err := primaryProfileBinding(p)
			ids <- b
			errs <- err
		})
	}
	calls.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	b := <-ids
	for got := range ids {
		if got != b {
			t.Fatalf("concurrent initialization created multiple bindings: %v and %v", b, got)
		}
	}
	if b.Client != claudeClient || b.EnvironmentID == borrowed.EnvironmentID {
		t.Fatal(b)
	}
	info, err := os.Stat(f.config)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("default config permissions: %v, %v", info, err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(f.root, "ambient"))
	t.Setenv("HOME", filepath.Join(f.root, "new-home"))
	e := f.resolve(t, b)
	if !e.Executable || e.Kind != profileExisting || e.Home != f.config || environmentValue(e.Environment, "CLAUDE_CONFIG_DIR") != f.config || environmentValue(e.Environment, "HOME") != f.root {
		t.Fatalf("original paths did not resolve: %+v", e.Binding)
	}
	if _, err := f.service.CreateProfile(profileCreateRequest{Name: "overlapping", Kind: profileExisting, Client: claudeClient, ExistingHome: codex.Clients[0].Home}); !errors.Is(err, ErrProfileAlias) {
		t.Fatalf("Codex alias accepted: %v", err)
	}
	if _, err := f.service.CreateProfile(profileCreateRequest{Name: "isolated", Kind: profileIsolated, Client: claudeClient}); !errors.Is(err, ErrProfileUnsupported) {
		t.Fatalf("isolated Claude Profile accepted: %v", err)
	}
	if _, err := f.service.CreateProfile(profileCreateRequest{Name: "missing", Kind: profileExisting, Client: claudeClient, ExistingHome: filepath.Join(f.root, "missing")}); !errors.Is(err, ErrProfileHome) {
		t.Fatalf("explicit registration created a configuration root: %v", err)
	}
	original := filepath.Join(f.root, "saved-config")
	if err := os.Rename(f.config, original); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ResolveProfileClient(profileClientRequest{b}); !errors.Is(err, ErrProfileHome) {
		t.Fatalf("missing config accepted: %v", err)
	}
	if p, err := f.service.ensureClaudeProfile(); err != nil || p.ID != b.ProfileID {
		t.Fatalf("initialization selected another binding: %v, %v", p.ID, err)
	}
	if _, err := os.Lstat(f.config); !os.IsNotExist(err) {
		t.Fatalf("missing config recreated: %v", err)
	}
	if err := os.Symlink(original, f.config); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ResolveProfileClient(profileClientRequest{b}); !errors.Is(err, ErrProfileHome) {
		t.Fatalf("symlinked config accepted: %v", err)
	}
	if err := os.Remove(f.config); err != nil {
		t.Fatal(err)
	}
	claudeFixtureMkdir(t, f.config)
	if _, err := f.service.ResolveProfileClient(profileClientRequest{b}); !errors.Is(err, ErrProfileIdentity) {
		t.Fatalf("replaced config accepted: %v", err)
	}
}

func TestClaudeDefaultConfigWithoutOverride(t *testing.T) {
	f := newClaudeStageFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	claudeFixtureMkdir(t, filepath.Join(f.root, ".claude"))
	writeClaudeFixture(t, filepath.Join(f.root, ".claude", "existing-data"), "synthetic preexisting Claude data")
	b := f.createProfile(t)
	if e := f.resolve(t, b); e.Home != filepath.Join(f.root, ".claude") {
		t.Fatal(e.Home)
	}
}

func TestClaudeEnvironmentEvidenceAndProcessMatch(t *testing.T) {
	f := newClaudeStageFixture(t)
	t.Setenv("ANTHROPIC_API_KEY", "synthetic-private-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "synthetic-private-token")
	t.Setenv("ANTHROPIC_DEFAULT_SONNET_MODEL", "synthetic-private-model")
	t.Setenv("ANTHROPIC_BASE_URL", "https://user:secret@localhost:8080/secret/path?token=secret#secret")
	t.Setenv("HTTP_PROXY", "http://user:proxy-secret-marker@localhost:8081")
	t.Setenv("https_proxy", "http://user:proxy-secret-marker@localhost:8082")
	t.Setenv("All_Proxy", "http://user:proxy-secret-marker@localhost:8083")
	t.Setenv("no_proxy", "proxy-secret-marker.example")
	s := f.createSession(t)
	evidence := s.ClaudeEnvironment
	wantConnectionEnv := []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "All_Proxy", "HTTP_PROXY", "https_proxy", "no_proxy"}
	if evidence == nil || evidence.Executable != filepath.Join(f.bin, "claude") || evidence.Version != "2.1.332" ||
		evidence.ConfigDir != f.config || evidence.ConfigIdentity == "" || evidence.ProjectIdentity == "" ||
		evidence.AuthMethod != "oauth" || evidence.APIProvider != "firstParty" || evidence.BaseURL != "https://localhost:8080" ||
		!reflect.DeepEqual(evidence.ConnectionEnv, wantConnectionEnv) {
		t.Fatalf("unexpected Claude evidence: %+v", evidence)
	}
	raw, err := os.ReadFile(workspaceStatePath(f.state))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"synthetic-private-key", "synthetic-private-token", "synthetic-private-model", "private-fixture-token", "user:secret", "/secret/path", "token=secret", "#secret", "proxy-secret-marker"} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Fatal("session store retained a connection or probe fixture value")
		}
	}
	facts := processFacts{Variables: map[string]string{
		"AH_PROFILE_WORKSPACE": s.Profile.WorkspaceID, "AH_PROFILE_ID": s.Profile.ProfileID,
		"AH_PROFILE_ENVIRONMENT": s.Profile.EnvironmentID, "CLAUDE_CONFIG_DIR": f.config,
	}}
	if !profileProcessMatches(s, facts) {
		t.Fatal("correct Claude process did not match")
	}
	withoutEvidence := s
	withoutEvidence.ClaudeEnvironment = nil
	if !profileProcessMatches(withoutEvidence, facts) {
		t.Fatal("process check did not resolve the bound directory")
	}
	facts.Variables["CLAUDE_CONFIG_DIR"] = filepath.Join(f.root, ".claude")
	if profileProcessMatches(s, facts) {
		t.Fatal("wrong Claude configuration matched")
	}
	facts.Variables["CLAUDE_CONFIG_DIR"] = f.config
	facts.Variables["AH_PROFILE_ENVIRONMENT"] = "elsewhere"
	if profileProcessMatches(s, facts) {
		t.Fatal("wrong EnvironmentID matched")
	}
	t.Setenv("CLAUDE_FIXTURE_AUTH_DIR", filepath.Join(f.root, "wrong-auth-root"))
	e := f.resolve(t, *s.Profile)
	if err := checkClaudeEnvironment(s, e); err == nil || !strings.Contains(err.Error(), "different configuration directory") {
		t.Fatalf("auth path mismatch accepted: %v", err)
	}
	if _, err := f.service.Create(sessionDraft{Client: claudeClient, Connection: "local", Directory: f.project}); err == nil {
		t.Fatal("created a session despite differing auth config directory")
	}
	t.Setenv("CLAUDE_FIXTURE_AUTH_DIR", f.config)
	if err := os.Rename(f.project, f.project+"-old"); err != nil {
		t.Fatal(err)
	}
	claudeFixtureMkdir(t, f.project)
	if err := validateProfileLaunch(s); err == nil || !strings.Contains(err.Error(), "project directory changed") {
		t.Fatalf("replaced project allowed to run: %v", err)
	}
}

func (f claudeStageFixture) cli(t *testing.T) testBridge {
	t.Helper()
	// Provision the same owned socket the Harbor CLI expects. All process
	// commands issued by this fixture target the fake Herdr executable.
	if err := ensureHome(f.state); err != nil {
		t.Fatal(err)
	}
	server := startFakeHerdrServer(t, f.state)
	server.setIntegrations([]clientCapability{
		{Target: "pi", Command: "pi", Available: true},
		{Target: "opencode", Command: "opencode", Available: true},
	})
	env := replaceEnvironment(os.Environ(), map[string]*string{
		"BRIDGE_TEST_PROCESS": new("1"), "HERDR_PLUGIN_ID": new("agent-harbor.bridge"),
		"HERDR_PLUGIN_ENTRYPOINT_ID": new("session"), "HERDR_PANE_ID": new("w1:p1"),
		"HERDR_TAB_ID": new("w1:t1"), "HERDR_SOCKET_PATH": &server.socket,
	})
	return testBridge{t: t, root: f.root, project: f.project, env: env}
}

func TestClaudeLegacyListingAndExplicitClaim(t *testing.T) {
	f := newClaudeStageFixture(t)
	codex, err := f.service.CreateProfile(profileCreateRequest{Name: "Existing environment", Kind: profileExisting, ExistingHome: filepath.Join(f.root, "codex"), ExistingSQLite: filepath.Join(f.root, "sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	borrowed, _ := bindingOf(codex, "codex")
	borrowed.Client = claudeClient
	target := f.createProfile(t)
	otherHome := filepath.Join(f.root, "different-claude")
	claudeFixtureMkdir(t, otherHome)
	other, err := f.service.CreateProfile(profileCreateRequest{Name: "Other Claude", Kind: profileExisting, Client: claudeClient, ExistingHome: otherHome})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	original := conversationEvidence{Reference: claudeFixtureReference(claudeFixtureA), Status: "observed", Provenance: "herdr-pane-observation", ObservedAt: now, Pane: "stopped", RunToken: "prior", SocketIdentity: "prior"}
	unbound := session{ID: strings.Repeat("a", 32), Version: 3, CLI: claudeClient, Name: "Unbound", Mode: "local", WorkingDirectory: f.project, Started: true, LastExitAt: &now, Recovery: "ready", Conversation: &original}
	compat := unbound
	compat.ID, compat.Name, compat.Profile = strings.Repeat("b", 32), "Borrowed", &borrowed
	draft := unbound
	draft.ID, draft.Started, draft.Conversation, draft.LastExitAt = strings.Repeat("c", 32), false, nil, nil
	if err := withSessions(func([]session) ([]session, error) { return []session{unbound, compat, draft}, nil }); err != nil {
		t.Fatal(err)
	}
	b := f.cli(t)
	for _, s := range []session{unbound, compat, draft} {
		v, err := f.service.Get(s.ID)
		if err != nil || v.Reason != errClaudeProfileReview.Error() || !reflect.DeepEqual(v.Conversation, s.Conversation) {
			t.Fatalf("legacy inspection changed record: %+v, %v", v, err)
		}
		if out, err := b.command("show", s.ID); err != nil || !strings.Contains(out, "configuration directory") {
			t.Fatalf("show lost review reason: %s, %v", out, err)
		}
		if err := validateProfileLaunch(s); !errors.Is(err, errClaudeProfileReview) {
			t.Fatalf("legacy record launch was not blocked: %v", err)
		}
	}
	if out, err := b.command("sessions"); err != nil || !strings.Contains(out, "Claude environment review required") {
		t.Fatalf("sessions did not display the borrowed Profile review state: %s, %v", out, err)
	}
	if out, err := b.command("resume", "--pane", "--yes", compat.ID); err == nil || !strings.Contains(out, "original configuration directory") {
		t.Fatalf("legacy pane recovery did not explain the blocker: %s, %v", out, err)
	}
	if out, err := b.command("profiles", "review", compat.ID, other.ID, "--confirm"); err == nil || !strings.Contains(out, "differs from the original") {
		t.Fatalf("claimed mismatched config: %s, %v", out, err)
	}
	withEvidence := draft
	withEvidence.ClaudeEnvironment = &claudeSessionEnvironment{ConfigDir: f.config}
	if err := changeSessionRecord(draft.ID, func(session) (*session, error) { return &withEvidence, nil }); err != nil {
		t.Fatal(err)
	}
	otherBind, _ := bindingOf(other, claudeClient)
	if err := f.service.ReviewSessionProfile(sessionApproval{Session: withEvidence, Confirmed: true}, otherBind); err == nil || !strings.Contains(err.Error(), "saved session environment") {
		t.Fatalf("claim ignored saved Claude evidence: %v", err)
	}
	f.transcript(t, f.project)
	if out, err := b.command("profiles", "review", unbound.ID, other.ID, "--confirm"); err == nil || !strings.Contains(out, "transcript") {
		t.Fatalf("claimed unbound conversation in a config without its transcript: %s, %v", out, err)
	}
	if err := changeSessionRecord(draft.ID, func(session) (*session, error) { return &draft, nil }); err != nil {
		t.Fatal(err)
	}
	if out, err := b.command("profiles", "review", draft.ID, other.ID, "--confirm"); err != nil {
		t.Fatalf("unstarted claim still needs only human review: %s, %v", out, err)
	}
	for _, s := range []session{unbound, compat} {
		if out, err := b.command("profiles", "review", s.ID, target.ProfileID, "--confirm"); err != nil {
			t.Fatalf("explicit claim failed: %s, %v", out, err)
		}
		got, err := getSession(s.ID)
		if err != nil || got.Profile == nil || *got.Profile != target || got.ClaudeEnvironment == nil || got.Mode != s.Mode || !reflect.DeepEqual(s.Conversation, got.Conversation) {
			t.Fatalf("claim changed intent or failed to bind original environment: %+v, %v", got, err)
		}
		if err := f.service.ReviewSessionProfile(sessionApproval{Session: got, Confirmed: true}, otherBind); err == nil {
			t.Fatal("dedicated Claude Profile was rebound")
		}
	}
}

func TestClaudeProfileCLISelectsAndRenames(t *testing.T) {
	f := newClaudeStageFixture(t)
	claudeFixtureMkdir(t, f.config)
	b := f.cli(t)
	args := []string{"profiles", "existing", "--client", "claude", "--home", f.config, "Original"}
	output, err := b.command(args...)
	if err != nil {
		t.Fatal(output, err)
	}
	var p profile
	if err := json.Unmarshal([]byte(output), &p); err != nil || len(p.Clients) != 1 || p.Clients[0].Client != claudeClient || p.Clients[0].SQLite != "" {
		t.Fatalf("Claude Profile descriptor: %s, %v", output, err)
	}
	for _, args := range [][]string{{"select", p.ID}, {"rename", p.ID, "Renamed"}} {
		if out, err := b.command(append([]string{"profiles"}, args...)...); err != nil {
			t.Fatal(out, err)
		}
	}
	selected, err := f.service.EnsureProfiles()
	if err != nil || selected.ID != p.ID || selected.Name != "Renamed" {
		t.Fatalf("CLI Profile selection/rename failed: %+v, %v", selected, err)
	}
	primary, _ := primaryProfileBinding(selected)
	if _, err := f.service.InspectExtensionsLocal(context.Background(), primary); !errors.Is(err, errExtensionsCodexOnly) {
		t.Fatalf("Claude reached Codex extensions: %v", err)
	}
	if _, err := f.service.ProfileCodexAccounts(context.Background(), codexAccountRequest{Profile: primary, Action: "inspect"}, nil, nil, nil); !errors.Is(err, ErrProfileUnsupported) {
		t.Fatalf("Claude reached Codex accounts: %v", err)
	}
}

func TestClaudeHookPrepareSkipCancelAndPrerequisites(t *testing.T) {
	f := newClaudeStageFixture(t)
	b := f.createProfile(t)
	e := f.resolve(t, b)
	s := session{CLI: claudeClient, Profile: &b, WorkingDirectory: f.project}
	prepare := func(choice string, reader io.Reader) error {
		return prepareClaudeRecovery(s, e, f.herdr, e.Environment, choice, reader, io.Discard)
	}
	if err := prepare("", nil); !errors.Is(err, errRecoveryChoice) {
		t.Fatalf("missing explicit choice: %v", err)
	}
	if err := prepare("", strings.NewReader("\n")); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("blank input did not cancel: %v", err)
	}
	for _, choice := range []string{"skip", " skip\n"} {
		var err error
		if strings.Contains(choice, "\n") {
			err = prepare("", strings.NewReader(choice))
		} else {
			err = prepare(choice, nil)
		}
		if err != nil {
			t.Fatalf("Skip failed: %v", err)
		}
	}
	settings := filepath.Join(f.config, "settings.json")
	if _, err := os.Stat(settings); !os.IsNotExist(err) {
		t.Fatalf("cancel/skip modified settings: %v", err)
	}
	noPython := e
	emptyPath := t.TempDir()
	noPython.Environment = replaceEnvironment(e.Environment, map[string]*string{"PATH": &emptyPath})
	if err := prepareClaudeRecovery(s, noPython, f.herdr, noPython.Environment, "yes", nil, io.Discard); err == nil || !strings.Contains(err.Error(), "Python 3") {
		t.Fatalf("missing Python on resolved PATH accepted: %v", err)
	}
	for _, path := range []string{
		settings, filepath.Join(f.config, "settings.local.json"),
		filepath.Join(f.project, ".claude", "settings.json"), filepath.Join(f.root, ".claude", "settings.local.json"),
	} {
		claudeFixtureMkdir(t, filepath.Dir(path))
		const disabled = `{"disableAllHooks":true}`
		writeClaudeFixture(t, path, disabled)
		if err := prepare("yes", nil); err == nil || !strings.Contains(err.Error(), "re-enable hooks") || !strings.Contains(err.Error(), "Skip") {
			t.Fatalf("disabled hooks accepted for %s: %v", path, err)
		}
		if err := prepare("skip", nil); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(path)
		if string(got) != disabled {
			t.Fatalf("disableAllHooks rewritten: %s", got)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	claudeFixtureMkdir(t, filepath.Dir(claudeHookPath(f.config)))
	if err := os.Symlink(f.herdr, claudeHookPath(f.config)); err != nil {
		t.Fatal(err)
	}
	if err := prepare("yes", nil); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("unsafe hook path accepted: %v", err)
	}
	if err := os.Remove(claudeHookPath(f.config)); err != nil {
		t.Fatal(err)
	}
	if err := prepare("yes", nil); err != nil {
		t.Fatal(err)
	}
	if ready, err := claudeIntegrationReady(f.herdr, f.project, e.Environment); err != nil || !ready {
		t.Fatalf("prepared SessionStart not verified: %v, %v", ready, err)
	}
	if err := prepare("", nil); err != nil {
		t.Fatalf("prepared environment still asks for a choice: %v", err)
	}
	install, _ := os.ReadFile(filepath.Join(f.root, "install-log"))
	if string(install) != "installed\n" {
		t.Fatalf("unexpected number of installs: %q", install)
	}
	writeClaudeFixture(t, settings, strings.Repeat(" ", (1<<20)+1))
	if ready, err := claudeIntegrationReady(f.herdr, f.project, e.Environment); err == nil || ready {
		t.Fatalf("oversized settings treated as ready: %v, %v", ready, err)
	}
	writeClaudeFixture(t, settings, `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"echo unrelated session"}]}]}}`)
	if ready, err := claudeIntegrationReady(f.herdr, f.project, e.Environment); err != nil || ready {
		t.Fatalf("unrelated hook treated as ready: %v, %v", ready, err)
	}
}

func TestClaudeSessionStartMatcherCoversRecoveryAndSwitches(t *testing.T) {
	f := newClaudeStageFixture(t)
	s := f.readySession(t)
	e := f.resolve(t, *s.Profile)
	fixture, err := os.ReadFile(filepath.Join(f.root, "herdr-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		matcher string
		ready   bool
	}{
		{"startup", false},
		{"start|res|cle", false},
		{"[", false},
		{"startup|resume|clear", true},
		{"startup, resume | clear, non-session", true},
		{"startup | resume | clear", true},
		{"startup, resume | clear-reset", false},
		{"", true},
		{"*", true},
		{"clear, startup , resume, compact", true},
		{"startup,resume", false},
		{"startup,resume,cleared", false},
		{"startup,resume,clear,compact*", false},
		{"startup,resume,clear,.*", false},
		{"^(startup|resume|clear|compact,fork)$", true},
	} {
		t.Run(tc.matcher, func(t *testing.T) {
			settings := strings.Replace(string(fixture), jsonString("^(startup|resume|clear|compact|fork)$"), jsonString(tc.matcher), 1)
			writeClaudeFixture(t, filepath.Join(f.config, "settings.json"), settings)
			ready, err := claudeIntegrationReady(f.herdr, f.project, e.Environment)
			if err != nil || ready != tc.ready {
				t.Errorf("hook ready = %t, %v, want %t", ready, err, tc.ready)
			}
			if !tc.ready {
				if err := checkClaudeRecoveryIntegration(s, e, f.herdr, e.Environment); err == nil {
					t.Error("recovery accepted a narrowed or invalid matcher")
				}
				if err := prepareClaudeRecovery(s, e, f.herdr, e.Environment, "yes", nil, io.Discard); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(f.config, "settings.json"))
				if err != nil || !bytes.Equal(got, fixture) {
					t.Fatalf("Prepare did not repair matcher: %s, %v", got, err)
				}
			}
		})
	}
}

func TestClaudeNewCLIUsesDedicatedProfileAndRecoveryChoice(t *testing.T) {
	f := newClaudeStageFixture(t)
	p, err := f.service.CreateProfile(profileCreateRequest{
		Name: "Selected Codex", Kind: profileExisting,
		ExistingHome: filepath.Join(f.root, "codex"), ExistingSQLite: filepath.Join(f.root, "sqlite"),
	})
	if err != nil {
		t.Fatal(err)
	}
	codex, err := primaryProfileBinding(p)
	if err != nil || f.service.SelectProfile(codex) != nil {
		t.Fatal("select Codex", err)
	}
	b := f.cli(t)
	base := []string{"new", "--dir", f.project, "--client", "claude"}
	command := func(extra ...string) (string, error) {
		t.Helper()
		return b.command(append(append([]string{}, base...), extra...)...)
	}
	if out, err := command("--pane", "--json"); err == nil || !strings.Contains(out, "--recovery-setup prepare") {
		t.Fatalf("non-interactive choice not required: %s, %v", out, err)
	}
	cancel := exec.Command(os.Args[0], append([]string{"-test.run=^TestBridgeProcess$", "--"}, base...)...)
	cancel.Env, cancel.Stdin = b.env, strings.NewReader("\n")
	if output, err := cancel.CombinedOutput(); err == nil || !bytes.Contains(output, []byte("cancelled")) {
		t.Fatalf("terminal Cancel: %s, %v", output, err)
	}
	if records, err := f.service.List(); err != nil || len(records) != 0 {
		t.Fatalf("Cancel/undecided setup left records: %v, %v", records, err)
	}
	for _, choice := range []string{"skip", "prepare"} {
		if out, err := command("--recovery-setup", choice); err != nil {
			t.Fatalf("terminal %s failed: %s, %v", choice, out, err)
		}
		if out, err := command("--pane", "--json", "--recovery-setup", choice); err != nil {
			t.Fatalf("pane %s failed: %s, %v", choice, out, err)
		} else {
			var opened newSessionOutput
			if err := json.Unmarshal([]byte(out), &opened); err != nil || opened.CLI != claudeClient || opened.PaneID != "w1:p2" || opened.ProfileID == codex.ProfileID {
				t.Fatalf("wrong pane intent: %s, %v", out, err)
			}
		}
	}
	current := f.createProfile(t)
	views, err := f.service.List()
	if err != nil || len(views) != 4 {
		t.Fatalf("CLI created wrong number of records: %v, %v", len(views), err)
	}
	skipped, started := 0, 0
	for _, view := range views {
		if view.Profile == nil || *view.Profile != current || view.Conversation != nil || view.ClaudeEnvironment == nil {
			t.Fatalf("incorrect launch intent: %+v", view)
		}
		if view.RecoverySetupSkipped {
			skipped++
		}
		if view.Started {
			started++
			if view.CLIVersion != "2.1.332" {
				t.Fatalf("missing launch version: %+v", view)
			}
		}
	}
	if skipped != 2 || started != 2 {
		t.Fatalf("terminal and pane choices were not retained: %d skipped, %d started", skipped, started)
	}
	capture, err := os.ReadFile(filepath.Join(f.root, "launched"))
	if err != nil || string(capture) != f.config+"\n"+current.EnvironmentID+"\n\n" {
		t.Fatalf("wrong terminal executable/environment: %q, %v", capture, err)
	}
}

func TestClaudeNewPanePromptsOnlyOnInteractiveTerminal(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 is needed to open a test PTY")
	}
	f := newClaudeStageFixture(t)
	b := f.cli(t)
	args := []string{"new", "--pane", "--dir", f.project, "--client", claudeClient}
	if out, err := b.command(args...); err == nil || !strings.Contains(out, "--recovery-setup prepare") || strings.Contains(out, "Type yes") {
		t.Fatalf("non-TTY launch should require an explicit flag: %s, %v", out, err)
	}
	for _, tc := range []struct {
		name, reply, want string
		json, fail        bool
	}{
		{name: "JSON", json: true, fail: true, want: "--recovery-setup prepare"},
		{name: "cancel", reply: "\n", fail: true, want: "cancelled"},
		{name: "skip", reply: "skip\n", want: "Type yes"},
		{name: "prepare", reply: "yes\n", want: "Type yes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cliArgs := append([]string{os.Args[0], "-test.run=^TestBridgeProcess$", "--"}, args...)
			if tc.json {
				cliArgs = append(cliArgs, "--json")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, python, append([]string{"-I", "-B", "-c", bridgePTYFixture + `
import fcntl, glob
reply = sys.argv[1].encode()
tail = b""
def read_prompt(fd, data):
    global reply, tail
    window = tail + data
    if reply and b"or Enter to cancel:" in window:
        locks = glob.glob(os.path.join(os.environ["AGENT_HARBOR_BRIDGE_HOME"], "profile-client-*.lock"))
        assert locks
        for lock in locks:
            with open(lock, "r+") as f:
                fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
        os.write(fd, reply)
        reply = b""
    tail = window[-64:]

sys.exit(run_pty(sys.argv[2:], read_prompt))
`, tc.reply}, cliArgs...)...)
			cmd.Env = b.env
			output, err := cmd.CombinedOutput()
			if ctx.Err() != nil || (err != nil) != tc.fail || !bytes.Contains(output, []byte(tc.want)) || tc.json && bytes.Contains(output, []byte("Type yes")) {
				t.Fatalf("TTY recovery choice: %s, %v", output, err)
			}
		})
	}
	views, err := f.service.List()
	if err != nil || len(views) != 2 || views[0].RecoverySetupSkipped == views[1].RecoverySetupSkipped {
		t.Fatalf("expected one skipped record and one prepared record: %+v, %v", views, err)
	}
	if install, err := os.ReadFile(filepath.Join(f.root, "install-log")); err != nil || string(install) != "installed\n" {
		t.Fatalf("expected only yes to prepare the hook: %q, %v", install, err)
	}
}

func TestClaudeSelectionAllowsNeutralCLILaunch(t *testing.T) {
	for _, tc := range []struct {
		client         string
		pane, existing bool
	}{
		{client: "pi", pane: true, existing: true},
		{client: "opencode", pane: true},
		{client: "pi", existing: true},
	} {
		t.Run(fmt.Sprintf("%s/pane=%t/existing=%t", tc.client, tc.pane, tc.existing), func(t *testing.T) {
			f := newClaudeStageFixture(t)
			claude := f.createProfile(t)
			if err := f.service.SelectProfile(claude); err != nil {
				t.Fatal(err)
			}
			home, sqlite := filepath.Join(f.root, "codex"), filepath.Join(f.root, "sqlite")
			writeClaudeFixture(t, filepath.Join(home, "config.toml"), "")
			if tc.existing {
				if _, err := f.service.CreateProfile(profileCreateRequest{Name: "Existing environment", Kind: profileExisting, ExistingHome: home, ExistingSQLite: sqlite}); err != nil {
					t.Fatal(err)
				}
			}
			native, err := os.ReadFile("/usr/bin/true")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.bin, tc.client), native, 0700); err != nil {
				t.Fatal(err)
			}
			b := f.cli(t)
			args := []string{"new", "--client", tc.client, "--dir", f.project}
			if tc.pane {
				args = append(args, "--pane", "--json")
			}
			if out, err := b.command(args...); err != nil {
				t.Fatalf("neutral launch: %s, %v", out, err)
			}
			views, err := f.service.List()
			if err != nil || len(views) != 1 || views[0].Profile == nil || views[0].Profile.Client != tc.client || views[0].Profile.EnvironmentID == claude.EnvironmentID {
				t.Fatalf("neutral launch binding: %+v, %v", views, err)
			}
			if e := f.resolve(t, *views[0].Profile); e.Kind != profileExisting || e.Home != home {
				t.Fatalf("unexpected neutral environment: %+v", e)
			}
		})
	}
}

func TestClaudeExactRecoveryReferenceAndPlan(t *testing.T) {
	ref := claudeFixtureReference(claudeFixtureA)
	s := session{CLI: claudeClient, Version: 3, Conversation: &conversationEvidence{Reference: ref}}
	valid := resumeCommandPlan{Version: 1, Kind: claudeClient, Argv: []string{"claude", "--resume", ref.Value}}
	if !validClientReference(claudeClient, ref) || checkEnterRecoveryPlan(s, &valid) != nil {
		t.Fatal("exact Claude recovery was rejected")
	}
	for _, invalid := range []herdrIdentity{
		{"herdr:codex", "claude", "id", ref.Value},
		{"herdr:claude", "codex", "id", ref.Value},
		{"herdr:claude", "claude", "path", ref.Value},
		claudeFixtureReference(strings.ReplaceAll(ref.Value, "-", "")),
		claudeFixtureReference(ref.Value + " "),
		claudeFixtureReference("02412345-6789-7abc-8def-0123456789zg"),
	} {
		if validClientReference(claudeClient, invalid) {
			t.Fatalf("invalid Claude reference accepted: %+v", invalid)
		}
	}
	for _, args := range [][]string{
		{"claude", "--continue"}, {"claude", "--resume", claudeFixtureB},
		{"codex", "--resume", ref.Value}, {"claude", "--resume", ref.Value, "--model", "other"},
	} {
		bad := valid
		bad.Argv = args
		if err := launchWithPlan(s, resumeConversation, "", &bad); err == nil || !strings.Contains(err.Error(), "exact command") {
			t.Fatalf("launch accepted mismatched query: %v, %v", args, err)
		}
	}
}

func (f claudeStageFixture) readySession(t *testing.T) session {
	t.Helper()
	s := f.createSession(t)
	e := f.resolve(t, *s.Profile)
	if err := prepareClaudeRecovery(s, e, f.herdr, e.Environment, "yes", nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	evidence, err := claudeEnvironmentEvidence(s, e)
	if err != nil {
		t.Fatal(err)
	}
	s.ClaudeEnvironment = &evidence
	now := time.Now().UTC()
	s.Started, s.Version, s.Recovery = true, 3, "ready"
	s.LastStartedAt, s.LastExitAt, s.RunToken = &now, &now, "prior"
	s.Conversation = &conversationEvidence{
		Reference: claudeFixtureReference(claudeFixtureA), Status: "observed", Provenance: "herdr-pane-observation",
		ObservedAt: now, SocketIdentity: "prior-socket", Pane: "prior-pane", RunToken: s.RunToken,
	}
	if err := changeSessionRecord(s.ID, func(session) (*session, error) { return &s, nil }); err != nil {
		t.Fatal(err)
	}
	return s
}

func (f claudeStageFixture) transcript(t *testing.T, cwd string) string {
	t.Helper()
	path := filepath.Join(f.config, "projects", "encoded-project", claudeFixtureA+".jsonl")
	claudeFixtureMkdir(t, filepath.Dir(path))
	writeClaudeFixture(t, path, "{\"type\":\"file-history-snapshot\"}\n"+fmt.Sprintf(`{"cwd":%s,"message":"synthetic transcript content"}`, jsonString(cwd))+"\n")
	return path
}

func TestClaudeRecoveryPrechecksTranscriptAndActiveWriter(t *testing.T) {
	f := newClaudeStageFixture(t)
	s := f.readySession(t)
	check := func(want string) {
		t.Helper()
		_, _, err := f.service.RecoveryMetadata(s)
		if want == "" {
			if err != nil {
				t.Fatalf("unexpected recovery blocker: %v", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "synthetic transcript content") {
			t.Fatalf("recovery = %v, want %q", err, want)
		}
		current, err := getSession(s.ID)
		if err != nil || !sameSession(s, current) {
			t.Fatal("preflight changed the original recovery target", err)
		}
	}
	check("transcript " + claudeFixtureA + ".jsonl is missing")
	f.transcript(t, filepath.Join(f.root, "other-project"))
	check("working directory differs")
	f.transcript(t, f.project)
	check("")
	for _, entry := range []string{
		fmt.Sprintf(`[{"sessionId":%q,"pid":413,"state":"done","status":"idle"}]`, claudeFixtureA),
		fmt.Sprintf(`[{"session_id":%q,"pid":413,"active":true}]`, claudeFixtureA),
	} {
		t.Setenv("CLAUDE_FIXTURE_AGENTS", entry)
		check("PID 413")
	}
	t.Setenv("CLAUDE_FIXTURE_AGENTS", fmt.Sprintf(`[{"sessionId":%q,"state":"working"}]`, claudeFixtureA))
	check("active in another Claude Code process")
	t.Setenv("CLAUDE_FIXTURE_AGENTS", fmt.Sprintf(`[{"sessionId":%q,"state":"stopped"},{"sessionId":%q,"pid":414,"status":"busy"}]`, claudeFixtureA, claudeFixtureB))
	check("")
	for _, tc := range []struct{ name, stdout, stderr, exit, wait, want string }{
		{name: "Claude exit 1 with no sessions", stdout: "[]", exit: "1"},
		{name: "active JSON despite exit 1", stdout: fmt.Sprintf(`[{"sessionId":%q,"pid":413}]`, claudeFixtureA), exit: "1", want: "PID 413"},
		{name: "successful silent stub", stdout: " \n", want: "could not verify active Claude sessions"},
		{name: "successful unknown option", stderr: "error: unrecognized option '--json'", want: "could not verify active Claude sessions"},
		{name: "older CLI", stderr: "error: unknown command 'agents'", exit: "1"},
		{name: "older option", stderr: "error: unrecognized option '--json'", exit: "1"},
		{name: "older CLI reports on stdout", stdout: "error: unknown command 'agents'", exit: "1"},
		{name: "failed", stderr: "synthetic-probe-details", exit: "1", want: "could not verify active Claude sessions"},
		{name: "malformed JSON", stdout: "stub output with no JSON", want: "could not verify active Claude sessions"},
		{name: "not an array", stdout: "null", want: "could not verify active Claude sessions"},
		{name: "timed out despite output", stdout: "[]", stderr: "unknown command", wait: "yes", want: "could not verify active Claude sessions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLAUDE_FIXTURE_AGENTS", tc.stdout)
			t.Setenv("CLAUDE_FIXTURE_AGENTS_STDERR", tc.stderr)
			t.Setenv("CLAUDE_FIXTURE_AGENTS_EXIT", tc.exit)
			t.Setenv("CLAUDE_FIXTURE_AGENTS_WAIT", tc.wait)
			err := checkClaudeActiveWriter(f.project, claudeFixtureA, f.resolve(t, *s.Profile).Environment, true)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("unexpected blocker: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "synthetic-probe-details")):
				t.Fatalf("probe result = %v, want %q without raw stderr", err, tc.want)
			}
		})
	}
	b := f.cli(t)
	t.Setenv("CLAUDE_FIXTURE_AGENTS", fmt.Sprintf(`[{"sessionId":%q,"pid":413,"status":"busy"}]`, claudeFixtureA))
	agents := os.Getenv("CLAUDE_FIXTURE_AGENTS")
	b.env = append(b.env, "CLAUDE_FIXTURE_AGENTS="+agents)
	if out, err := b.command("resume", "--pane", "--json", "--yes", s.ID); err == nil || !strings.Contains(out, "PID 413") {
		t.Fatalf("CLI did not block active writer: %s, %v", out, err)
	}
	b.env = append(b.env, "CLAUDE_FIXTURE_AGENTS=[]")
	if out, err := b.command("resume", "--pane", "--json", "--yes", s.ID); err != nil {
		t.Fatalf("verified CLI resume request rejected: %s, %v", out, err)
	}
	if err := os.Rename(f.config, f.config+"-away"); err != nil {
		t.Fatal(err)
	}
	check("profile home missing")
	if _, err := os.Lstat(f.config); !os.IsNotExist(err) {
		t.Fatal("recovery recreated a missing config")
	}
}

func TestClaudeLaunchExecutesExactResumeWithoutChangingSavedTarget(t *testing.T) {
	f := newClaudeStageFixture(t)
	s := f.readySession(t)
	f.transcript(t, f.project)
	b := f.cli(t)
	settings := filepath.Join(f.project, ".claude", "settings.local.json")
	claudeFixtureMkdir(t, filepath.Dir(settings))
	writeClaudeFixture(t, settings, `{"env":{"ANTHROPIC_BASE_URL":"https://example.test/path","ANTHROPIC_API_KEY":"synthetic-private-marker"}}`)
	if out, err := b.command("resume", "--pane", "--json", "--yes", s.ID); err == nil || !strings.Contains(out, "Claude connection settings changed") {
		t.Errorf("unreviewed settings change did not block CLI resume: %s, %v", out, err)
	}
	fingerprint, err := recoveryConnectionFingerprint(s)
	if err != nil {
		t.Fatal(err)
	}
	path, err := os.CreateTemp(f.state, "recovery-result-")
	if err != nil {
		t.Fatal(err)
	}
	path.Close()
	b.env = append(b.env,
		"AGENT_HARBOR_BRIDGE_SESSION="+s.ID, "AGENT_HARBOR_BRIDGE_ACTION=query",
		"AGENT_HARBOR_BRIDGE_EXPECTED="+sessionStamp(s), "AGENT_HARBOR_BRIDGE_RECOVERY_RESULT="+path.Name(),
		"AGENT_HARBOR_BRIDGE_RECOVERY_FINGERPRINT="+fingerprint,
	)
	if out, err := b.command("_pane"); err != nil {
		t.Fatal(out, err)
	}
	if err := awaitRecoveryLaunch(path.Name()); err != nil {
		t.Fatal(err)
	}
	capture, err := os.ReadFile(filepath.Join(f.root, "launched"))
	if err != nil || string(capture) != f.config+"\n"+s.Profile.EnvironmentID+"\n--resume "+claudeFixtureA+"\n" {
		t.Fatalf("wrong Claude recovery invocation: %q, %v", capture, err)
	}
	current, err := getSession(s.ID)
	if err != nil || current.Conversation.Reference != s.Conversation.Reference || current.Recovery != "needs_review" ||
		!strings.Contains(current.IdentityWarning, "fresh Claude SessionStart hook report") {
		t.Fatalf("no-report resume did not preserve the target for review: %+v, %v", current, err)
	}
	if ref, err := savedReferenceForReview(current); err != nil || ref != s.Conversation.Reference {
		t.Fatalf("saved UUID could not be explicitly reviewed: %+v, %v", ref, err)
	}
	if changed, err := f.service.ClaudeRecoveryConnectionChanged(current); err != nil || changed {
		t.Fatalf("confirmed settings did not become the baseline: %t, %v", changed, err)
	}
	if !claudeConnectionSummaryChanged(s.ClaudeEnvironment, *current.ClaudeEnvironment) {
		t.Error("updated baseline does not reflect the reviewed settings change")
	}
	evidence, err := json.Marshal(current.ClaudeEnvironment)
	if err != nil || bytes.Contains(evidence, []byte("synthetic-private-marker")) || bytes.Contains(evidence, []byte("example.test")) {
		t.Fatalf("settings contents persisted in the session environment: %s, %v", evidence, err)
	}
}

func TestClaudeRecoveryFingerprintAndConnectionSummary(t *testing.T) {
	f := newClaudeStageFixture(t)
	t.Setenv("ANTHROPIC_API_KEY", "first-secret-marker")
	t.Setenv("ANTHROPIC_BASE_URL", "https://localhost/a?k=first")
	t.Setenv("https_proxy", "http://user:first-proxy-secret@localhost:8080")
	s := f.readySession(t)
	saved, err := recoveryConnectionFingerprint(s)
	if err != nil || len(saved) != 64 {
		t.Fatalf("fingerprint = %q, %v", saved, err)
	}
	for _, change := range []struct{ key, second string }{
		{"ANTHROPIC_API_KEY", "other-secret-marker"},
		{"ANTHROPIC_BASE_URL", "https://localhost/a?k=second"},
		{"ANTHROPIC_AUTH_TOKEN", "other-token"},
		{"CLAUDE_CODE_USE_BEDROCK", "1"},
		{"CLAUDE_CODE_USE_VERTEX", "1"},
		{"CLAUDE_CODE_USE_FOUNDRY", "1"},
		{"CLAUDE_CODE_USE_ANTHROPIC_AWS", "1"},
		{"CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "1"},
		{"CLAUDE_CODE_USE_MANTLE", "1"},
		{"ANTHROPIC_CUSTOM_HEADERS", "private-route-marker"},
		{"ANTHROPIC_MODEL", "different"},
		{"ANTHROPIC_DEFAULT_OPUS_MODEL", "different"},
		{"HTTP_PROXY", "http://user:other-proxy-secret@localhost:8081"},
		{"https_proxy", "http://user:other-proxy-secret@localhost:8080"},
		{"All_Proxy", "http://user:other-proxy-secret@localhost:8082"},
		{"no_proxy", "other-proxy-secret.example"},
	} {
		t.Run(change.key, func(t *testing.T) {
			t.Setenv(change.key, change.second)
			if err := checkRecoveryFingerprint(s, saved); !errors.Is(err, errRecoveryStale) || strings.Contains(err.Error(), change.second) && len(change.second) > 2 {
				t.Fatalf("connection change was accepted or exposed: %v", err)
			}
			if changed, err := f.service.ClaudeRecoveryConnectionChanged(s); err != nil || !changed {
				t.Fatalf("saved connection change was missed: %t, %v", changed, err)
			}
		})
	}
	for _, path := range []string{
		filepath.Join(f.config, "settings.json"), filepath.Join(f.config, "settings.local.json"), claudeHookPath(f.config),
		filepath.Join(f.project, ".claude", "settings.json"), filepath.Join(f.root, ".claude", "settings.local.json"),
	} {
		t.Run(filepath.Base(filepath.Dir(path))+"/"+filepath.Base(path), func(t *testing.T) {
			data, readErr := os.ReadFile(path)
			if readErr != nil && !os.IsNotExist(readErr) {
				t.Fatal(readErr)
			}
			t.Cleanup(func() {
				if os.IsNotExist(readErr) {
					if err := os.Remove(path); err != nil {
						t.Error(err)
					}
				} else {
					writeClaudeFixture(t, path, string(data))
				}
			})
			before, err := recoveryConnectionFingerprint(s)
			if err != nil {
				t.Fatal(err)
			}
			claudeFixtureMkdir(t, filepath.Dir(path))
			writeClaudeFixture(t, path, `{"synthetic":"config changed"}`)
			if err := checkRecoveryFingerprint(s, before); !errors.Is(err, errRecoveryStale) {
				t.Fatalf("config change was accepted: %v", err)
			}
			wantChanged := path != claudeHookPath(f.config)
			if changed, err := f.service.ClaudeRecoveryConnectionChanged(s); err != nil || changed != wantChanged {
				t.Fatalf("saved connection summary change = %t, %v, want %t", changed, err, wantChanged)
			}
		})
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://localhost/another/path")
	e := f.resolve(t, *s.Profile)
	current, err := claudeEnvironmentEvidence(s, e)
	if err != nil || !claudeConnectionSummaryChanged(s.ClaudeEnvironment, current) || current.BaseURL != s.ClaudeEnvironment.BaseURL {
		t.Fatalf("path-only change should change the digest and preserve the displayed host: %v", err)
	}
	legacy := current
	legacy.SettingsDigest = ""
	if !claudeConnectionSummaryChanged(&legacy, current) {
		t.Fatal("baseline without a settings digest did not require review")
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://new.example/path")
	current, err = claudeEnvironmentEvidence(s, f.resolve(t, *s.Profile))
	if err != nil || !claudeConnectionSummaryChanged(s.ClaudeEnvironment, current) {
		t.Fatalf("endpoint change did not change safe summary: %v", err)
	}
}

func TestClaudeRecoverySkipStillObservesWorkspaceHooks(t *testing.T) {
	f := newClaudeStageFixture(t)
	s := f.createSession(t)
	server := startFakeHerdrServer(t, f.state)
	server.setAgents([]herdrAgent{{Pane: "w1:p1", Tab: "w1:t1", Activity: "blocked"}})
	t.Setenv("HERDR_SOCKET_PATH", server.socket)
	t.Setenv("HERDR_PANE_ID", "w1:p1")
	t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
	t.Setenv("HERDR_PLUGIN_ENTRYPOINT_ID", "session")
	writeClaudeFixture(t, filepath.Join(f.root, "pane-report"), fmt.Sprintf(
		`{"result":{"pane":{"pane_id":"w1:p1","agent_session":{"agent":"claude","source":"herdr:claude","kind":"id","value":%q}}}}`, claudeFixtureA))
	if err := upsertWorkspaceHook(f.state, workspaceEventHook{
		ID: "claude-blocked", Name: "Claude blocked", Enabled: true,
		Events: []string{workspaceHookEventBlocked}, Clients: []string{claudeClient},
		Command: `/bin/cat > "$HOME/hook-event.json"`, TimeoutSeconds: 5,
	}); err != nil {
		t.Fatal(err)
	}
	activate, finish := candidateIdentityCapture(s.ID, s.RunToken, claudeClient, nil, true)
	activate()
	t.Cleanup(func() {
		if err := finish(); err != nil {
			t.Error(err)
		}
	})

	path := filepath.Join(f.root, "hook-event.json")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		var event workspaceHookEvent
		if err == nil && json.Unmarshal(data, &event) == nil {
			if event.SessionID != s.ID || event.Client != claudeClient || event.Event != workspaceHookEventBlocked {
				t.Fatalf("unexpected workspace hook event: %+v", event)
			}
			current, err := getSession(s.ID)
			if err != nil || current.Conversation != nil || current.IdentityWarning != s.IdentityWarning {
				t.Fatalf("skipping identity changed the session: %+v, %v", current, err)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("Claude workspace hook did not fire")
}

func TestClaudeCandidateIdentityStateMachine(t *testing.T) {
	for _, scenario := range []string{"new then switch", "resume wrong first", "resume then switch twice", "no report", "duplicate target", "duplicate observed target", "wrong foreground config"} {
		t.Run(scenario, func(t *testing.T) {
			f := newClaudeStageFixture(t)
			b := f.cli(t)
			socket := environmentValue(b.env, "HERDR_SOCKET_PATH")
			t.Setenv("HERDR_SOCKET_PATH", socket)
			t.Setenv("HERDR_PANE_ID", "w1:p1")
			t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
			t.Setenv("HERDR_PLUGIN_ENTRYPOINT_ID", "session")

			s := f.createSession(t)
			s.RunToken, s.Started = "current-run", true
			s.HerdrSocket, s.HerdrPane, s.HerdrSocketIdentity = socket, "w1:p1", socketIdentity(socket)
			// A different ID with the same saved binding is occupied in this scenario.
			var initial *conversationEvidence
			if scenario != "new then switch" {
				s.Version, s.Recovery = 3, "ready"
				initial = &conversationEvidence{
					Reference: claudeFixtureReference(claudeFixtureA), Status: "observed", Provenance: "herdr-pane-observation",
					ObservedAt: time.Now().UTC(), SocketIdentity: "old-socket", Pane: "old-pane", RunToken: "prior",
				}
				s.Conversation = initial
			}
			if scenario == "wrong foreground config" {
				if _, err := readProcessFacts(os.Getpid()); errors.Is(err, errProcessUnsupported) {
					t.Skip(err)
				}
				child := startFactsHelper(t, f.root, map[string]string{
					"CLAUDE_CONFIG_DIR":      filepath.Join(f.root, "different-config"),
					"AH_PROFILE_WORKSPACE":   s.Profile.WorkspaceID,
					"AH_PROFILE_ID":          s.Profile.ProfileID,
					"AH_PROFILE_ENVIRONMENT": s.Profile.EnvironmentID,
				})
				s.ProcessGroup = child.pid()
			}
			if err := withSessions(func([]session) ([]session, error) {
				records := []session{s}
				if scenario == "duplicate target" {
					records = append(records, session{ID: strings.Repeat("e", 32), CLI: claudeClient, ProcessGroup: 1, Profile: s.Profile, Conversation: &conversationEvidence{Reference: claudeFixtureReference(claudeFixtureB)}})
				}
				if scenario == "duplicate observed target" {
					reported := claudeFixtureReference(claudeFixtureB)
					records = append(records, session{ID: strings.Repeat("e", 32), CLI: claudeClient, ProcessGroup: 1, Profile: s.Profile, Conversation: &conversationEvidence{Reference: claudeFixtureReference(claudeFixtureC), ObservedReference: &reported, Status: "conflict"}})
				}
				return records, nil
			}); err != nil {
				t.Fatal(err)
			}

			warmFixtureExecutable(t, f.herdr, "pane", "get", s.HerdrPane)
			activate, finish := candidateIdentityCaptureWithReader(s.ID, s.RunToken, claudeClient, initial, false, fixturePaneIdentity)
			activate()
			defer func() {
				if finish != nil {
					_ = finish()
				}
			}()
			report := func(id string) {
				t.Helper()
				data, err := json.Marshal(map[string]any{"result": map[string]any{"pane": map[string]any{"pane_id": s.HerdrPane, "agent_session": claudeFixtureReference(id)}}})
				if err != nil {
					t.Fatal(err)
				}
				if err := writeStateFile(filepath.Join(f.root, "pane-report"), data); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(wantID, liveID, status string, count int) session {
				t.Helper()
				var live *herdrIdentity
				if liveID != "" {
					live = new(claudeFixtureReference(liveID))
				}
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					current, err := getSession(s.ID)
					if err != nil {
						t.Fatal(err)
					}
					if c := current.Conversation; c != nil && c.Reference.Value == wantID && c.Status == status && len(c.History) == count && reflect.DeepEqual(c.LiveReference, live) {
						return current
					}
					time.Sleep(20 * time.Millisecond)
				}
				current, _ := getSession(s.ID)
				t.Fatalf("wanted %s %s with %d transitions and live ID %q, got %+v", wantID, status, count, liveID, current.Conversation)
				return session{}
			}
			var latest string
			switch scenario {
			case "resume wrong first":
				report(claudeFixtureB)
				wrong := wait(claudeFixtureA, claudeFixtureB, "conflict", 0)
				if wrong.Recovery != "needs_review" || wrong.Conversation.ObservedReference == nil || wrong.Conversation.ObservedReference.Value != claudeFixtureB {
					t.Fatalf("wrong startup report overwrote or lost evidence: %+v", wrong.Conversation)
				}
				other := session{ID: strings.Repeat("e", 32), CLI: claudeClient, Profile: s.Profile}
				wrong.ProcessGroup = 1
				if !activeDuplicateConversation([]session{wrong}, other, claudeFixtureReference(claudeFixtureB)) || activeDuplicateConversation([]session{wrong}, other, claudeFixtureReference(claudeFixtureA)) {
					t.Fatal("wrong startup report should only occupy the live UUID")
				}
				report(claudeFixtureA)
				returned := wait(claudeFixtureA, claudeFixtureA, "conflict", 0)
				returned.ProcessGroup = 1
				if !activeDuplicateConversation([]session{returned}, other, claudeFixtureReference(claudeFixtureA)) || activeDuplicateConversation([]session{returned}, other, claudeFixtureReference(claudeFixtureB)) {
					t.Fatal("return to the saved UUID should free the conflicting UUID")
				}
			case "no report":
			case "wrong foreground config":
				report(claudeFixtureB)
				lost := wait(claudeFixtureA, "", "association_lost", 0)
				if lost.Recovery != "needs_review" || lost.Conversation.ObservedReference != nil {
					t.Fatalf("foreign report was retained as evidence: %+v", lost)
				}
				return
			default:
				report(claudeFixtureA)
				wait(claudeFixtureA, claudeFixtureA, "observed", 0)
				report(claudeFixtureB)
				if scenario == "duplicate target" || scenario == "duplicate observed target" {
					duplicate := wait(claudeFixtureA, claudeFixtureB, "conflict", 0)
					if !strings.Contains(duplicate.IdentityWarning, "already active") {
						t.Fatal(duplicate.IdentityWarning)
					}
					break
				}
				switched := wait(claudeFixtureB, claudeFixtureB, "observed", 1)
				if move := switched.Conversation.History[0]; move.From.Value != claudeFixtureA || move.To.Value != claudeFixtureB || move.RunToken != s.RunToken || switched.Recovery != "ready" {
					t.Fatalf("incorrect first transition: %+v", move)
				}
				latest = claudeFixtureB
				if scenario == "resume then switch twice" {
					report(claudeFixtureC)
					switched = wait(claudeFixtureC, claudeFixtureC, "observed", 2)
					if move := switched.Conversation.History[1]; move.From.Value != claudeFixtureB || move.To.Value != claudeFixtureC {
						t.Fatalf("incorrect second transition: %+v", move)
					}
					latest = claudeFixtureC
				}
			}
			if scenario != "resume wrong first" {
				if err := os.Remove(filepath.Join(f.root, "pane-report")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
			if scenario == "duplicate target" {
				wait(claudeFixtureA, "", "conflict", 0)
			}
			err := finish()
			finish = nil
			if err != nil {
				t.Fatal(err)
			}
			final, err := getSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if final.Conversation == nil || final.Conversation.LiveReference != nil {
				t.Fatalf("exit left unexpected conversation evidence: %+v", final.Conversation)
			}
			switch scenario {
			case "no report":
				got, err := savedReferenceForReview(final)
				if err != nil || got != initial.Reference || final.Recovery != "needs_review" ||
					final.IdentityWarning != "Recovery was not confirmed by a fresh Claude SessionStart hook report; saved conversation retained for review." {
					t.Fatalf("quiet recovery lost the reviewable UUID: %+v, %v", final, err)
				}
			case "resume wrong first", "duplicate target", "duplicate observed target":
				options, err := recoveryCandidates(final)
				if err != nil || len(options) != 2 || options[0].Reference.Value != claudeFixtureA || options[1].Reference.Value != claudeFixtureB || final.Recovery != "needs_review" {
					t.Fatalf("lost conflicting evidence on exit: %+v, %v", options, err)
				}
			default:
				if final.Conversation.Reference.Value != latest || final.Recovery != "ready" || final.IdentityWarning != "" {
					t.Fatalf("exit lost the latest confirmed target: %+v", final.Conversation)
				}
			}
		})
	}
}

func TestClaudeBeginRunClearsLiveReference(t *testing.T) {
	f := newClaudeStageFixture(t)
	s := f.readySession(t)
	s.Conversation.LiveReference = new(claudeFixtureReference(claudeFixtureB))
	if err := changeSessionRecord(s.ID, func(session) (*session, error) { return &s, nil }); err != nil {
		t.Fatal(err)
	}
	plan := runPlan{Profile: s.Profile, SessionID: s.ID, Token: "new-run"}
	if err := beginRun(s, resumeConversation, plan); err != nil {
		t.Fatal(err)
	}
	started, err := getSession(s.ID)
	if err != nil || started.Conversation.LiveReference != nil || started.Conversation.Reference != s.Conversation.Reference {
		t.Fatalf("new run carried forward the previous live reference: %+v, %v", started.Conversation, err)
	}
	if err := undoFailedStart(s, plan, nil); err != nil {
		t.Fatal(err)
	}
	restored, err := getSession(s.ID)
	if err != nil || !sameSession(s, restored) {
		t.Fatalf("failed start did not restore the previous record: %+v, %v", restored.Conversation, err)
	}
}
