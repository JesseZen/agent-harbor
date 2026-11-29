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
	writeClaudeFixture(t, filepath.Join(root, "claude"), "#!/bin/sh\nprintf '2.1.332 (Claude Code)\\n'\n")

	report, err := (harborService{}).Onboarding()
	if err != nil || !report.Ready || report.Claude != "2.1.332" || strings.HasPrefix(report.Codex, "codex-cli ") || agyVersionPattern.MatchString(report.Antigravity) {
		t.Fatalf("Claude-only onboarding failed: %+v, %v", report, err)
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
	writeClaudeFixture(t, filepath.Join(root, "claude"), "#!/bin/sh\nprintf '2.1.6\\n'\n")
	if got := claudeVersion(env); got != "2.1.6" {
		t.Fatalf("semver probe = %q", got)
	}
	custom := filepath.Join(root, "custom")
	writeClaudeFixture(t, custom, "#!/bin/sh\nprintf '2.1.9 (Claude Code)\\n'\n")
	if _, err := setCLICustomPath(context.Background(), "claude", custom); err != nil {
		t.Fatal(err)
	}
	if got := claudeVersion(env); got != "2.1.9" {
		t.Fatalf("custom probe = %q", got)
	}
	writeClaudeFixture(t, custom, "#!/bin/sh\nprintf '2.1.9 (some other tool)\\n'\n")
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
	if out, err := b.command("remote", "prepare", "--state", state, "--native"); err == nil || !strings.Contains(out, "Codex, Antigravity CLI, or Claude Code") {
		t.Fatalf("remote readiness without a client: %s, %v", out, err)
	}
	writeClaudeFixture(t, filepath.Join(bin, "claude"), "#!/bin/sh\necho '2.1.332 (Claude Code)'\n")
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
 'agents --json') echo "$CLAUDE_FIXTURE_AGENTS";;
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
	s := f.createSession(t)
	evidence := s.ClaudeEnvironment
	if evidence == nil || evidence.Executable != filepath.Join(f.bin, "claude") || evidence.Version != "2.1.332" ||
		evidence.ConfigDir != f.config || evidence.ConfigIdentity == "" || evidence.ProjectIdentity == "" ||
		evidence.AuthMethod != "oauth" || evidence.APIProvider != "firstParty" || evidence.BaseURL != "https://localhost:8080" ||
		!reflect.DeepEqual(evidence.ConnectionEnv, []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_DEFAULT_SONNET_MODEL"}) {
		t.Fatalf("unexpected Claude evidence: %+v", evidence)
	}
	raw, err := os.ReadFile(filepath.Join(f.state, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"synthetic-private-key", "synthetic-private-token", "synthetic-private-model", "private-fixture-token", "user:secret", "/secret/path", "token=secret", "#secret"} {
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

func TestClaudeNewCLIUsesDedicatedProfileAndRecoveryChoice(t *testing.T) {
	f := newClaudeStageFixture(t)
	p, err := f.service.CreateProfile(profileCreateRequest{Name: "Selected Codex", Kind: profileIsolated})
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
	for _, response := range []string{
		fmt.Sprintf(`[{"sessionId":%q,"state":"stopped"},{"sessionId":%q,"pid":414,"status":"busy"}]`, claudeFixtureA, claudeFixtureB),
		"stub output with no JSON",
	} {
		t.Setenv("CLAUDE_FIXTURE_AGENTS", response)
		check("")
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
}

func TestClaudeRecoveryFingerprintAndConnectionSummary(t *testing.T) {
	f := newClaudeStageFixture(t)
	t.Setenv("ANTHROPIC_API_KEY", "first-secret-marker")
	t.Setenv("ANTHROPIC_BASE_URL", "https://localhost/a?k=first")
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
		{"ANTHROPIC_MODEL", "different"},
		{"ANTHROPIC_DEFAULT_OPUS_MODEL", "different"},
	} {
		t.Run(change.key, func(t *testing.T) {
			t.Setenv(change.key, change.second)
			if err := checkRecoveryFingerprint(s, saved); !errors.Is(err, errRecoveryStale) || strings.Contains(err.Error(), change.second) && len(change.second) > 2 {
				t.Fatalf("connection change was accepted or exposed: %v", err)
			}
		})
	}
	for _, path := range []string{
		filepath.Join(f.config, "settings.json"), filepath.Join(f.config, "settings.local.json"), claudeHookPath(f.config),
		filepath.Join(f.project, ".claude", "settings.json"), filepath.Join(f.root, ".claude", "settings.local.json"),
	} {
		t.Run(filepath.Base(filepath.Dir(path))+"/"+filepath.Base(path), func(t *testing.T) {
			before, err := recoveryConnectionFingerprint(s)
			if err != nil {
				t.Fatal(err)
			}
			claudeFixtureMkdir(t, filepath.Dir(path))
			writeClaudeFixture(t, path, `{"synthetic":"config changed"}`)
			if err := checkRecoveryFingerprint(s, before); !errors.Is(err, errRecoveryStale) {
				t.Fatalf("config change was accepted: %v", err)
			}
		})
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://localhost/another/path")
	e := f.resolve(t, *s.Profile)
	current, err := claudeEnvironmentEvidence(s.WorkingDirectory, e)
	if err != nil || claudeConnectionSummaryChanged(s.ClaudeEnvironment, current) {
		t.Fatalf("path-only change should preserve safe summary: %v", err)
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://new.example/path")
	current, err = claudeEnvironmentEvidence(s.WorkingDirectory, f.resolve(t, *s.Profile))
	if err != nil || !claudeConnectionSummaryChanged(s.ClaudeEnvironment, current) {
		t.Fatalf("endpoint change did not change safe summary: %v", err)
	}
}

func TestClaudeCandidateIdentityStateMachine(t *testing.T) {
	for _, scenario := range []string{"new then switch", "resume wrong first", "resume then switch twice", "no report", "duplicate target"} {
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
			s.HerdrSocket, s.HerdrPane = socket, "w1:p1"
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
			if err := withSessions(func([]session) ([]session, error) {
				records := []session{s}
				if scenario == "duplicate target" {
					records = append(records, session{ID: strings.Repeat("e", 32), CLI: claudeClient, ProcessGroup: 1, Profile: s.Profile, Conversation: &conversationEvidence{Reference: claudeFixtureReference(claudeFixtureB)}})
				}
				return records, nil
			}); err != nil {
				t.Fatal(err)
			}

			activate, finish := candidateIdentityCapture(s.ID, s.RunToken, claudeClient, initial)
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
			wait := func(wantID, status string, count int) session {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					current, err := getSession(s.ID)
					if err != nil {
						t.Fatal(err)
					}
					if c := current.Conversation; c != nil && c.Reference.Value == wantID && c.Status == status && len(c.History) == count {
						return current
					}
					time.Sleep(20 * time.Millisecond)
				}
				current, _ := getSession(s.ID)
				t.Fatalf("wanted %s %s with %d transitions, got %+v", wantID, status, count, current.Conversation)
				return session{}
			}
			var latest string
			switch scenario {
			case "resume wrong first":
				report(claudeFixtureB)
				wrong := wait(claudeFixtureA, "conflict", 0)
				if wrong.Recovery != "needs_review" || wrong.Conversation.ObservedReference == nil || wrong.Conversation.ObservedReference.Value != claudeFixtureB {
					t.Fatalf("wrong startup report overwrote or lost evidence: %+v", wrong.Conversation)
				}
				report(claudeFixtureA)
			case "no report":
			default:
				report(claudeFixtureA)
				wait(claudeFixtureA, "observed", 0)
				report(claudeFixtureB)
				if scenario == "duplicate target" {
					duplicate := wait(claudeFixtureA, "conflict", 0)
					if !strings.Contains(duplicate.IdentityWarning, "already active") {
						t.Fatal(duplicate.IdentityWarning)
					}
					break
				}
				switched := wait(claudeFixtureB, "observed", 1)
				if move := switched.Conversation.History[0]; move.From.Value != claudeFixtureA || move.To.Value != claudeFixtureB || move.RunToken != s.RunToken || switched.Recovery != "ready" {
					t.Fatalf("incorrect first transition: %+v", move)
				}
				latest = claudeFixtureB
				if scenario == "resume then switch twice" {
					report(claudeFixtureC)
					switched = wait(claudeFixtureC, "observed", 2)
					if move := switched.Conversation.History[1]; move.From.Value != claudeFixtureB || move.To.Value != claudeFixtureC {
						t.Fatalf("incorrect second transition: %+v", move)
					}
					latest = claudeFixtureC
				}
			}
			if err := os.Remove(filepath.Join(f.root, "pane-report")); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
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
			switch scenario {
			case "no report":
				got, err := savedReferenceForReview(final)
				if err != nil || got != initial.Reference || final.Recovery != "needs_review" ||
					final.IdentityWarning != "Recovery was not confirmed by a fresh Claude SessionStart hook report; saved conversation retained for review." {
					t.Fatalf("quiet recovery lost the reviewable UUID: %+v, %v", final, err)
				}
			case "resume wrong first", "duplicate target":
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
