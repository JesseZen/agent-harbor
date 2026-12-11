package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	claudeStage3FirstModel = "vendor/claude-first"
	claudeStage3OtherModel = "relay/claude-second"
	claudeStage3NativeEnv  = `"env":{"ANTHROPIC_API_KEY":"native-synthetic-key","ANTHROPIC_CUSTOM_HEADERS":"X-Native-Canary: CANARY_HEADER_DO_NOT_LEAK","ANTHROPIC_MODEL":"claude-native-override-canary"}`
)

func TestClaudeStage3MagpieIsolationAndEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, hello, want string
		managed           bool
	}{
		{"missing declaration", `{"name":"magpie","antigravity_isolation":true}`, "MAGPIE_NO_ACCOUNTS=1", true},
		{"managed antigravity on", `{"name":"magpie","no_account_discovery":true}`, "ah magpie stop && ah magpie start", true},
		{"accounts on", `{"name":"magpie","antigravity_isolation":true,"no_account_discovery":false}`, "MAGPIE_NO_ACCOUNTS=1 and MAGPIE_ANTIGRAVITY_ISOLATION=1", false},
		{"antigravity on", `{"name":"magpie","no_account_discovery":true}`, "MAGPIE_ANTIGRAVITY_ISOLATION=1", false},
		{"identity missing", `{"name":"other","antigravity_isolation":true,"no_account_discovery":true}`, "account discovery", false},
		{"isolated", `{"name":"magpie","antigravity_isolation":true,"no_account_discovery":true}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/":
					fmt.Fprint(w, `{"name":"magpie","no_account_discovery":true}`)
				case "/api/hello":
					fmt.Fprint(w, tc.hello)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			err := requireClaudeMagpieIsolation(context.Background(), srv.URL, tc.managed)
			if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) {
				t.Fatalf("isolation = %v, want %q", err, tc.want)
			}
			if !probeGateway(srv.URL).NoAccountDiscovery {
				t.Fatal("root probe lost no_account_discovery")
			}
		})
	}

	caller := []string{"MAGPIE_NO_ACCOUNTS", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_MANTLE", "ANTHROPIC_AUTH_TOKEN"}
	for _, key := range caller {
		t.Setenv(key, "synthetic-ambient")
	}
	for _, key := range caller {
		if got := environmentValue(magpieBaseEnvironment(), key); got != "" {
			t.Errorf("Magpie base inherited %s", key)
		}
	}
	layout := managedLayoutFor(filepath.Join(t.TempDir(), "magpie"))
	for _, env := range [][]string{
		managedProcessEnvironment(layout, "http://127.0.0.1:3425", "synthetic-web-key", time.Now()),
		managedChildEnvironment(layout),
	} {
		if _, ok := environmentValues(env)["MAGPIE_NO_ACCOUNTS"]; ok {
			t.Fatal("base managed environment changed account discovery")
		}
	}
	probe := gatewayProbe{Address: "http://127.0.0.1:3425", variables: selectProcessVariables([]string{"MAGPIE_NO_ACCOUNTS=1"})}
	overrides, unset := instanceManagementEnvironment(probe)
	env := mergedManagementEnvironment(&managementDecision{Environment: overrides, Unset: unset})
	if environmentValue(env, "MAGPIE_NO_ACCOUNTS") != "1" {
		t.Fatal("management did not keep the gateway's account-discovery mode")
	}
}

func TestClaudeStage3ManagedMagpieKeepsAccountMode(t *testing.T) {
	for _, tc := range []struct {
		name       string
		callerOnly bool
		wantEnv    string
		wantHint   string
	}{
		{"caller-only", true, "1:1\n", "ah magpie stop && ah magpie start"},
		{"legacy pool", false, "unset:unset\n", "legacy account pooling (no_account_discovery: false)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := tempRoot(t)
			state := filepath.Join(root, "state")
			t.Setenv("AGENT_HARBOR_BRIDGE_HOME", state)
			t.Setenv("HOME", root)
			if err := ensureHome(state); err != nil {
				t.Fatal(err)
			}
			t.Setenv("MAGPIE_NO_ACCOUNTS", "ambient")
			bundled := filepath.Join(root, "bundled-magpie")
			capture := filepath.Join(root, "serve-env")
			t.Setenv("SERVE_ENV_CAPTURE", capture)
			writeClaudeFixture(t, bundled, `#!/bin/sh
if [ "$1" = serve ]; then
    printf '%s:%s\n' "${MAGPIE_CODEX_CALLER_ONLY-unset}" "${MAGPIE_NO_ACCOUNTS-unset}" > "$SERVE_ENV_CAPTURE"
fi
`)
			t.Setenv("AGENT_HARBOR_MAGPIE_BIN", bundled)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, `{"name":"magpie","antigravity_isolation":true,"no_account_discovery":false}`)
			}))
			defer srv.Close()
			layout := managedLayoutFor(filepath.Join(state, "magpie"))
			if err := writeManagedRecord(layout, managedRecord{Address: srv.URL, CodexCallerOnly: tc.callerOnly}); err != nil {
				t.Fatal(err)
			}
			port := freeConsecutivePair(t)
			if err := startManagedMagpie(managedStartOptions{Port: port, WebPort: port + 1}); err == nil || !strings.Contains(err.Error(), "during startup") {
				t.Fatalf("fixture did not exit during startup: %v", err)
			}
			if data, err := os.ReadFile(capture); err != nil || string(data) != tc.wantEnv {
				t.Fatalf("managed serve environment = %q, want %q: %v", data, tc.wantEnv, err)
			}
			err := requireClaudeMagpieIsolation(context.Background(), srv.URL, true)
			if err == nil || !strings.Contains(err.Error(), tc.wantHint) {
				t.Fatalf("managed isolation hint = %v, want %q", err, tc.wantHint)
			}
			if !tc.callerOnly && (!strings.Contains(err.Error(), "MAGPIE_NO_ACCOUNTS=1") || strings.Contains(err.Error(), "ah magpie stop")) {
				t.Fatalf("legacy pool hint does not identify a compatible gateway: %v", err)
			}
		})
	}
}

type claudeStage3Gateway struct {
	t       *testing.T
	server  *httptest.Server
	handler http.Handler
	address string
	pid     atomic.Int64
	root    atomic.Uint64
	nameOK  atomic.Bool
	isolate atomic.Bool
	first   atomic.Bool
}

func newClaudeStage3Gateway(t *testing.T, callerKey string) (*claudeStage3Gateway, magpieInstance) {
	t.Helper()
	t.Setenv(claudeMagpieKeyEnv, callerKey)
	key := strings.TrimSpace(callerKey)
	if key == "" {
		key = "magpie-local"
	}
	root := tempRoot(t)
	config := filepath.Join(root, "xdg")
	child := startFactsHelper(t, root, map[string]string{"HOME": root, "XDG_CONFIG_HOME": config})
	g := &claudeStage3Gateway{t: t}
	g.pid.Store(int64(child.pid()))
	g.nameOK.Store(true)
	g.isolate.Store(true)
	g.first.Store(true)
	g.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/api/hello":
			if r.URL.Path == "/" {
				g.root.Add(1)
			}
			name := "magpie"
			if !g.nameOK.Load() {
				name = "other"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": name, "version": "test", "pid": g.pid.Load(), "serves": "serve",
				"antigravity_isolation": true, "no_account_discovery": g.isolate.Load(), "codex_caller_only": true,
			})
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer "+key {
				http.Error(w, "gateway key required", http.StatusUnauthorized)
				return
			}
			models := []catalogModel{
				{ID: claudeStage3OtherModel},
				{ID: "native-only"},
				{ID: "antigravity/model"},
				{ID: "agy-cli/model"},
				{ID: "antigravity-plugin/model"},
				{ID: "Auto/model"},
				{ID: "GROUP/group-model"},
				{ID: "with/owner", OwnedBy: "Group"},
				{ID: "with/label", MagpieLabel: "Featured ROUTING GROUP"},
				{ID: "missing/"},
				{ID: "/provider-missing"},
			}
			if g.first.Load() {
				models = append(models, catalogModel{ID: claudeStage3FirstModel, DisplayName: "Fixed API"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": models})
		default:
			http.NotFound(w, r)
		}
	})
	g.server = httptest.NewServer(g.handler)
	g.address = g.server.URL
	t.Cleanup(func() { g.server.Close() })
	instance := magpieInstance{ID: "stage3", Address: g.address, Kind: "external", ConfigDir: filepath.Join(config, "magpie"), Name: "Stage 3 gateway"}
	if err := withMagpieRegistry(func(r *magpieRegistry) error {
		r.Default, r.Instances = instance.ID, []magpieInstance{instance}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return g, instance
}

func (g *claudeStage3Gateway) restart() {
	g.t.Helper()
	g.server.Close()
	ln, err := net.Listen("tcp", gatewayAddressOf(g.address))
	if err != nil {
		g.t.Fatal(err)
	}
	g.server = httptest.NewUnstartedServer(g.handler)
	if err := g.server.Listener.Close(); err != nil {
		ln.Close()
		g.t.Fatal(err)
	}
	g.server.Listener = ln
	g.server.Start()
}

func TestClaudeStage3ModelsCLI(t *testing.T) {
	f := newClaudeStageFixture(t)
	g, instance := newClaudeStage3Gateway(t, "synthetic-gateway-key")
	profile := f.createProfile(t)
	b := f.cli(t)
	const expected = `[{"id":"relay/claude-second"},{"id":"vendor/claude-first","display_name":"Fixed API"}]`
	for _, args := range [][]string{
		{"--url", g.address},
		{"--instance", instance.ID},
		{"--instance", instance.ID, "--profile", profile.ProfileID},
		{"--url", g.address, "--profile", profile.ProfileID},
		{},
	} {
		out, err := b.command(append([]string{"models", "--client", "claude", "--json"}, args...)...)
		if err != nil || strings.TrimSpace(out) != expected {
			t.Fatalf("models %v: %s, %v", args, out, err)
		}
	}
	if out, err := b.command("models", "--client", "claude", "--url", g.address, "--instance", instance.ID); err == nil || !strings.Contains(out, "cannot be combined") {
		t.Fatalf("conflicting gateway flags: %s, %v", out, err)
	}
	rootCalls := g.root.Load()
	g.isolate.Store(false)
	for _, target := range [][]string{{"--url", g.address}, {"--instance", instance.ID}} {
		out, err := b.command(append([]string{"models", "--client", "claude", "--json"}, target...)...)
		if err == nil || !strings.Contains(out, "MAGPIE_NO_ACCOUNTS=1") {
			t.Fatalf("unisolated catalog exposed: %s, %v", out, err)
		}
	}
	if g.root.Load() != rootCalls {
		t.Fatal("probing the instance triggered root catalog discovery before verification")
	}
	if got := filterClaudeMagpieModels([]catalogModel{{ID: "vendor/valid"}, {ID: "vendor/with/slash"}, {ID: "a/b", OwnedBy: "GROUP"}}); len(got) != 2 {
		t.Fatalf("direct filter: %+v", got)
	}
}

func (f claudeStageFixture) stage3ReadySession(t *testing.T, instance magpieInstance) session {
	t.Helper()
	s, err := f.service.Create(sessionDraft{Client: claudeClient, Connection: "magpie", Directory: f.project, Instance: instance.ID, Model: claudeStage3FirstModel})
	if err != nil {
		t.Fatal(err)
	}
	e := f.resolve(t, *s.Profile)
	if err := prepareClaudeRecovery(s, e, f.herdr, e.Environment, "yes", nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	f.transcript(t, f.project)
	now := time.Now().UTC()
	s.Started, s.Version, s.Recovery = true, 3, "ready"
	s.LastStartedAt, s.LastExitAt, s.RunToken = &now, &now, "prior"
	s.Conversation = &conversationEvidence{
		Reference: claudeFixtureReference(claudeFixtureA), Status: "observed", Provenance: "herdr-pane-observation",
		ObservedAt: now, SocketIdentity: "prior", Pane: "prior-pane", RunToken: s.RunToken,
	}
	if err := changeSessionRecord(s.ID, func(session) (*session, error) { return &s, nil }); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestClaudeStage3NewSettingsAndCleanup(t *testing.T) {
	for _, kind := range []profileKind{profileExisting, profileIsolated} {
		t.Run(string(kind), func(t *testing.T) {
			f := newClaudeStageFixture(t)
			g, instance := newClaudeStage3Gateway(t, "")
			binding := f.createProfile(t)
			if kind == profileIsolated {
				binding = claudeBindingForTest(t, mustProfile(t, f.service, "Claude API"))
			}
			e := f.resolve(t, binding)
			claudeFixtureMkdir(t, filepath.Dir(claudeHookPath(e.Home)))
			writeClaudeFixture(t, claudeHookPath(e.Home), "synthetic session hook")
			shared := filepath.Join(e.Home, "settings.json")
			hook := fmt.Sprintf(`{"model":"native",%s,"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":%s}]}]}}`,
				claudeStage3NativeEnv, jsonString("bash "+shellQuote(claudeHookPath(e.Home))+" session"))
			writeClaudeFixture(t, shared, hook)
			for _, key := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS", "ANTHROPIC_MODEL", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_OTHER"} {
				t.Setenv(key, "synthetic-ambient")
			}
			f.installStage3ClaudeCapture(t)
			b := f.cli(t)
			base := []string{"new", "--dir", f.project, "--client", "claude", "--profile", binding.ProfileID}
			for _, tc := range []struct {
				flags []string
				want  string
			}{
				{[]string{"--connection", "magpie"}, "--model PROVIDER/MODEL"},
				{[]string{"--connection", "local", "--model", claudeStage3FirstModel}, "--model"},
				{[]string{"--connection", "magpie", "--model", claudeStage3FirstModel, "--responses-format", "responses"}, "--responses-format"},
				{[]string{"--connection", "magpie", "--model", claudeStage3FirstModel, "--sandbox", "read-only"}, "--sandbox"},
				{[]string{"--connection", "magpie", "--model", "auto/group", "--yes"}, "unavailable"},
				{[]string{"--connection", "magpie", "--model", claudeStage3FirstModel, "--pane", "--json"}, "pass --yes"},
			} {
				out, err := b.command(append(append([]string{}, base...), tc.flags...)...)
				if err == nil || !strings.Contains(out, tc.want) {
					t.Fatalf("new %v: %s, %v", tc.flags, out, err)
				}
			}
			if sessions := b.sessions(); len(sessions) != 0 {
				t.Fatal("rejected creation published a session")
			}
			flags := append(base, "--connection", "magpie", "--instance", instance.ID, "--model", claudeStage3FirstModel, "--recovery-setup", "prepare")
			if out, err := b.command(append(flags, "--yes")...); err != nil {
				t.Fatalf("new: %s, %v", out, err)
			}
			records := b.sessions()
			if len(records) != 1 {
				t.Fatalf("records = %d", len(records))
			}
			s := records[0]
			if !s.Started || s.LastExitCode == nil || *s.LastExitCode != 0 || s.Mode != "magpie" || s.MagpieURL != g.address ||
				s.MagpieModel != claudeStage3FirstModel || s.InstanceID != instance.ID || s.InstanceSnapshot == nil ||
				!sameProfileBinding(s.Profile, &binding) || s.ClaudeEnvironment.AuthMethod != "magpie" ||
				s.ClaudeEnvironment.MagpieURL != g.address || s.ClaudeEnvironment.MagpieModel != s.MagpieModel {
				t.Fatalf("wrong Claude launch record: %+v", s)
			}
			firstPath := assertClaudeStage3Settings(t, f, s, e, "magpie-local", "")
			if data, err := os.ReadFile(shared); err != nil || string(data) != hook {
				t.Fatalf("launch modified the bound settings: %v", err)
			}
			if _, err := os.Stat(filepath.Join(f.root, "unexpected-native-auth")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Magpie launch read Native auth status: %v", err)
			}
			if err := (harborService{}).AcknowledgeAuxiliary(instance.ID); err != nil {
				t.Fatal(err)
			}
			if out, err := b.command(append(flags, "--pane", "--json")...); err != nil {
				t.Fatalf("acknowledged new --pane: %s, %v", out, err)
			} else {
				var opened newSessionOutput
				if json.Unmarshal([]byte(out), &opened) != nil || opened.InstanceID != instance.ID || opened.Model != s.MagpieModel {
					t.Fatalf("new pane response: %s", out)
				}
			}
			t.Setenv("AGENT_HARBOR_MAGPIE_KEY", "")
			plan, err := candidateRunPlan(s, nil)
			if err != nil {
				t.Fatal(err)
			}
			path, err := writeClaudeMagpieSettings(s, e, plan.Token, "", nil)
			if err != nil || path == firstPath {
				t.Fatalf("second run settings: %q, %v", path, err)
			}
			defer os.Remove(path)
			if data, err := os.ReadFile(path); err != nil || !bytes.Contains(data, []byte(`"ANTHROPIC_AUTH_TOKEN":"magpie-local"`)) {
				t.Fatalf("fallback token missing: %v", err)
			}
		})
	}
}

func (f claudeStageFixture) installStage3ClaudeCapture(t *testing.T) {
	t.Helper()
	writeClaudeFixture(t, filepath.Join(f.bin, "claude"), `#!/bin/sh
case "$*" in
 --version) echo '2.1.332 (Claude Code)'; exit 0;;
 'auth status --json') echo called > "$HOME/unexpected-native-auth"; exit 1;;
 'agents --json') echo '[]'; exit 0;;
esac
[ "$1" = --settings ] && [ -f "$2" ] || exit 21
[ "$3" = --model ] && { [ "$#" = 4 ] || { [ "$#" = 6 ] && [ "$5" = --resume ]; }; } || exit 22
[ -z "${ANTHROPIC_BASE_URL+x}${ANTHROPIC_API_KEY+x}${ANTHROPIC_AUTH_TOKEN+x}${ANTHROPIC_CUSTOM_HEADERS+x}${ANTHROPIC_MODEL+x}${CLAUDE_CODE_OAUTH_TOKEN+x}${CLAUDE_CODE_USE_BEDROCK+x}${CLAUDE_CODE_USE_OTHER+x}${AGENT_HARBOR_MAGPIE_KEY+x}${AGENT_HARBOR_BRIDGE_CLAUDE_KEY_ID+x}" ] || exit 23
printf '%s\n%s\n%s\n%s\n' "$2" "$CLAUDE_CONFIG_DIR" "$4" "$6" > "$HOME/settings-capture"
mode() {
  if [ "$(/usr/bin/uname)" = Darwin ]; then /usr/bin/stat -f %Lp "$1"; else /usr/bin/stat -c %a "$1"; fi
}
[ "$(mode "$2")" = 600 ] || exit 24
[ "$(mode "${2%/*}")" = 700 ] || exit 25
/bin/cp "$2" "$HOME/settings-copy"
`)
}

func assertClaudeStage3Settings(t *testing.T, f claudeStageFixture, s session, e profileClientEnvironment, token, uuid string) string {
	t.Helper()
	capture, err := os.ReadFile(filepath.Join(f.root, "settings-capture"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(capture), "\n")
	root := filepath.Join(f.state, "claude-magpie-sessions")
	if e.Kind == profileIsolated {
		root = e.Runtime
	}
	if len(lines) != 5 || lines[0] != filepath.Join(root, s.ID, "settings-"+s.RunToken+".json") ||
		lines[1] != e.Home || lines[2] != s.MagpieModel || lines[3] != uuid {
		t.Fatalf("Claude settings argv capture: %q", capture)
	}
	if _, err := os.Stat(lines[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("per-run settings remained after exit: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(f.root, "settings-copy"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Model string
		Env   map[string]string
	}
	if err := json.Unmarshal(data, &settings); err != nil || settings.Model != s.MagpieModel {
		t.Fatalf("per-run settings model: %q, %v", settings.Model, err)
	}
	want := map[string]string{
		"ANTHROPIC_BASE_URL": s.MagpieURL, "ANTHROPIC_AUTH_TOKEN": token,
		"ANTHROPIC_API_KEY": "", "ANTHROPIC_CUSTOM_HEADERS": "", "CLAUDE_CODE_OAUTH_TOKEN": "",
		"ANTHROPIC_MODEL":              s.MagpieModel,
		"ANTHROPIC_DEFAULT_OPUS_MODEL": s.MagpieModel, "ANTHROPIC_DEFAULT_SONNET_MODEL": s.MagpieModel,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL": s.MagpieModel, "ANTHROPIC_SMALL_FAST_MODEL": s.MagpieModel,
		"CLAUDE_CODE_SUBAGENT_MODEL": s.MagpieModel, "CLAUDE_CODE_USE_BEDROCK": "", "CLAUDE_CODE_USE_VERTEX": "",
		"CLAUDE_CODE_USE_FOUNDRY": "", "CLAUDE_CODE_USE_ANTHROPIC_AWS": "", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD": "",
		"CLAUDE_CODE_USE_MANTLE": "",
	}
	if !reflect.DeepEqual(settings.Env, want) {
		t.Fatal("per-run settings did not pin all configured routes and credentials")
	}
	return lines[0]
}

func TestClaudeStage3RecoveryChecksAndRetry(t *testing.T) {
	f := newClaudeStageFixture(t)
	g, instance := newClaudeStage3Gateway(t, "")
	s := f.stage3ReadySession(t, instance)
	b := f.cli(t)
	t.Setenv("HERDR_SOCKET_PATH", environmentValue(b.env, "HERDR_SOCKET_PATH"))
	_, fingerprint, err := f.service.RecoveryMetadata(s)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.service.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	approval := sessionApproval{
		Session: v.session, Observation: &v.Runtime,
		Recovery: &recoveryApproval{Target: s.Conversation.Reference, Fingerprint: fingerprint},
	}
	for _, mutate := range []func(*session){
		func(s *session) { s.Mode = "local" },
		func(s *session) { s.InstanceID += "-other" },
		func(s *session) { s.MagpieURL = "http://127.0.0.1:3" },
		func(s *session) { s.MagpieModel = claudeStage3OtherModel },
		func(s *session) { copy := *s.InstanceSnapshot; copy.ConfigDir += "-other"; s.InstanceSnapshot = &copy },
	} {
		changed := s
		mutate(&changed)
		after, err := recoveryConnectionFingerprint(changed)
		if err != nil || after == fingerprint {
			t.Fatalf("changed connection did not change fingerprint: %v", err)
		}
	}
	blocked := func(want string) {
		t.Helper()
		_, _, err := f.service.RecoveryMetadata(s)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("review: %v, want %q", err, want)
		}
		if _, err := f.service.approveEnterRecovery(approval); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("approval: %v, want %q", err, want)
		}
		out, err := b.command("resume", "--pane", "--json", "--yes", s.ID)
		if err == nil || !strings.Contains(out, want) {
			t.Fatalf("resume: %s %v, want %q", out, err, want)
		}
		current, err := getSession(s.ID)
		if err != nil || !sameSession(s, current) {
			t.Fatalf("blocked recovery mutated the record: %v", err)
		}
	}

	g.server.Close()
	blocked("Magpie instance offline")
	g.restart()
	g.isolate.Store(false)
	blocked("MAGPIE_NO_ACCOUNTS=1")
	g.isolate.Store(true)
	g.nameOK.Store(false)
	blocked("Magpie instance not-magpie")
	g.nameOK.Store(true)
	originalPID := g.pid.Load()
	other := startFactsHelper(t, tempRoot(t), map[string]string{"HOME": f.root, "XDG_CONFIG_HOME": filepath.Join(f.root, "different")})
	g.pid.Store(int64(other.pid()))
	blocked("Magpie instance changed")
	g.pid.Store(originalPID)
	g.first.Store(false)
	blocked("Claude Magpie model")
	g.first.Store(true)
	t.Setenv("CLAUDE_FIXTURE_AGENTS", fmt.Sprintf(`[{"sessionId":%q,"pid":413}]`, claudeFixtureA))
	b.env = append(b.env, "CLAUDE_FIXTURE_AGENTS="+os.Getenv("CLAUDE_FIXTURE_AGENTS"))
	blocked("PID 413")
	t.Setenv("CLAUDE_FIXTURE_AGENTS", "")
	t.Setenv("CLAUDE_FIXTURE_AGENTS_STDERR", "unknown command 'agents'")
	t.Setenv("CLAUDE_FIXTURE_AGENTS_EXIT", "1")
	b.env = append(b.env, "CLAUDE_FIXTURE_AGENTS=", "CLAUDE_FIXTURE_AGENTS_STDERR=unknown command 'agents'", "CLAUDE_FIXTURE_AGENTS_EXIT=1")
	blocked("could not verify active Claude sessions")
	t.Setenv("CLAUDE_FIXTURE_AGENTS", "[]")
	t.Setenv("CLAUDE_FIXTURE_AGENTS_STDERR", "")
	t.Setenv("CLAUDE_FIXTURE_AGENTS_EXIT", "0")
	b.env = append(b.env, "CLAUDE_FIXTURE_AGENTS=[]", "CLAUDE_FIXTURE_AGENTS_STDERR=", "CLAUDE_FIXTURE_AGENTS_EXIT=0")

	// Concurrent native sessions may change their own model and API settings.
	settings := filepath.Join(f.config, "settings.json")
	original, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	nativeChange := bytes.Replace(original, []byte(`{"hooks"`), []byte(`{"model":"native changed",`+claudeStage3NativeEnv+`,"hooks"`), 1)
	writeClaudeFixture(t, settings, string(nativeChange))
	if _, current, err := f.service.RecoveryMetadata(s); err != nil || current != fingerprint {
		t.Fatalf("native settings interfered with Magpie recovery: %q %v", current, err)
	}
	if out, err := b.command("resume", "--pane", "--json", "--yes", s.ID); err != nil {
		t.Fatalf("retry did not reopen the recorded session: %s, %v", out, err)
	}
	f.installStage3ClaudeCapture(t)
	b.env = append(b.env,
		"AGENT_HARBOR_BRIDGE_SESSION="+s.ID, "AGENT_HARBOR_BRIDGE_ACTION=query",
		"AGENT_HARBOR_BRIDGE_EXPECTED="+sessionStamp(s),
	)
	if out, err := b.command("_pane"); err != nil {
		t.Fatalf("exact resume launch: %s %v", out, err)
	}
	resumed, err := getSession(s.ID)
	if err != nil || resumed.Conversation.Reference != s.Conversation.Reference || resumed.InstanceID != s.InstanceID || resumed.MagpieModel != s.MagpieModel {
		t.Fatalf("resumed session changed identity: %+v %v", resumed, err)
	}
	assertClaudeStage3Settings(t, f, resumed, f.resolve(t, *s.Profile), "magpie-local", claudeFixtureA)
	if after, err := os.ReadFile(settings); err != nil || !bytes.Equal(after, nativeChange) {
		t.Fatalf("recovery modified the shared settings: %v", err)
	}
}

func (f claudeStageFixture) captureStage3PaneRequest(t *testing.T) {
	t.Helper()
	if err := os.Rename(f.herdr, f.herdr+"-original"); err != nil {
		t.Fatal(err)
	}
	writeClaudeFixture(t, f.herdr, `#!/bin/sh
case "$*" in
 'agent resume-command')
   [ -z "${AGENT_HARBOR_MAGPIE_KEY+x}${AGENT_HARBOR_BRIDGE_CLAUDE_KEY_ID+x}" ] || exit 31;;
 'plugin pane open '*)
   [ -z "${AGENT_HARBOR_MAGPIE_KEY+x}${AGENT_HARBOR_BRIDGE_CLAUDE_KEY_ID+x}" ] || exit 31
   for arg in "$@"; do
       case "$arg" in
           *caller-key-B*|*secret-B*) exit 32;;
           AGENT_HARBOR_BRIDGE_*=*) printf '%s\n' "$arg";;
       esac
   done > "$HOME/pane-env.tmp"
   /bin/mv "$HOME/pane-env.tmp" "$HOME/pane-env"
   if [ -f "$HOME/reject-pane" ]; then exit 33; fi
   if [ -f "$HOME/block-pane" ]; then exec /bin/sleep 30; fi
   echo '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p2","tab_id":"w1:t2"}}}}'
   exit 0;;
esac
exec "$0-original" "$@"
`)
}

func TestClaudeStage3PaneGatewayKeyHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, callerKey, wantToken, wantError string
		resume, reject, isolated              bool
	}{
		{name: "new with named key", callerKey: " secret-B ", wantToken: "secret-B"},
		{name: "isolated profile with named key", isolated: true, callerKey: "secret-B", wantToken: "secret-B"},
		{name: "new without key", wantToken: "magpie-local"},
		{name: "new without runner", callerKey: "secret-B", wantToken: "secret-B", wantError: "timed out waiting for the Herdr pane to consume"},
		{name: "external resume with named key", resume: true, callerKey: "caller-key-B", wantToken: "caller-key-B"},
		{name: "external resume without key", resume: true, wantToken: "magpie-local"},
		{name: "external resume rejected by Herdr", resume: true, reject: true, callerKey: "caller-key-B", wantToken: "caller-key-B", wantError: "could not open the Herdr session pane"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClaudeStageFixture(t)
			_, instance := newClaudeStage3Gateway(t, tc.callerKey)
			f.installStage3ClaudeCapture(t)
			caller := f.cli(t)
			// Make the CLI's exit observable without the race runtime's exit delay.
			caller.env = append(caller.env, "GORACE=atexit_sleep_ms=0")
			pane := caller
			caller.env = replaceEnvironment(caller.env, map[string]*string{
				"HERDR_BIN_PATH": nil, "HERDR_SOCKET_PATH": nil, "HERDR_PLUGIN_ID": nil,
				"HERDR_PLUGIN_ENTRYPOINT_ID": nil, "HERDR_PANE_ID": nil, "HERDR_TAB_ID": nil,
			})
			runtimeRoot := filepath.Join(f.state, "claude-magpie-sessions")
			var prior session
			var uuid string
			args := []string{"new", "--pane", "--yes", "--json", "--dir", f.project, "--client", "claude",
				"--connection", "magpie", "--instance", instance.ID, "--model", claudeStage3FirstModel, "--recovery-setup", "skip"}
			if tc.resume {
				prior = f.stage3ReadySession(t, instance)
				uuid = claudeFixtureA
				args = []string{"resume", "--pane", "--yes", "--json", prior.ID}
			}
			f.captureStage3PaneRequest(t)
			if tc.reject {
				writeClaudeFixture(t, filepath.Join(f.root, "reject-pane"), "")
			}
			siblingID := strings.Repeat("b", 32)
			expiredKey := "gateway-key-" + strings.Repeat("a", 48)
			const fixtureData = "old fixture file"
			var untouched []string
			if tc.isolated {
				f.createProfile(t)
				binding := claudeBindingForTest(t, mustProfile(t, f.service, "Claude API"))
				runtimeRoot = f.resolve(t, binding).Runtime
				args = append(args, "--profile", binding.ProfileID)
				untouched = []string{
					filepath.Join(runtimeRoot, "tool-cache", "gateway-key-backup"),
					filepath.Join(runtimeRoot, "tool-cache", expiredKey),
					filepath.Join(runtimeRoot, siblingID, "gateway-key-not-48-hex"),
				}
			}
			if tc.isolated || tc.resume && tc.wantError == "" && tc.callerKey != "" {
				expired := []string{filepath.Join(runtimeRoot, siblingID, expiredKey)}
				if tc.resume {
					expired = append(expired, filepath.Join(runtimeRoot, prior.ID, expiredKey))
				}
				old := time.Now().Add(-3 * time.Minute)
				for _, path := range append(expired, untouched...) {
					claudeFixtureMkdir(t, filepath.Dir(path))
					if err := os.WriteFile(path, []byte(fixtureData), 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(path, old, old); err != nil {
						t.Fatal(err)
					}
				}
			}
			stagedKeys := func() []string {
				paths, err := filepath.Glob(filepath.Join(runtimeRoot, "*", "gateway-key-*"))
				if err != nil {
					t.Error(err)
				}
				return slices.DeleteFunc(paths, func(path string) bool { return slices.Contains(untouched, path) })
			}
			var out string
			var launchErr error
			var remaining []string
			done := make(chan struct{})
			go func() {
				defer close(done)
				out, launchErr = caller.command(args...)
				remaining = stagedKeys()
			}()
			t.Cleanup(func() { <-done })

			if !tc.reject {
				env := waitForStage3PaneRequest(t, f.root, done)
				pane.env = append(pane.env, env...)
				pane.env = append(pane.env, claudeMagpieKeyEnv+"=stale-key-A")
				id := environmentValue(env, claudeMagpieHandoffEnv)
				sessionID := environmentValue(env, "AGENT_HARBOR_BRIDGE_SESSION")
				paths := stagedKeys()
				if tc.callerKey == "" {
					if id != "magpie-local" || len(paths) != 0 {
						t.Fatalf("keyless handoff ID = %q, staged paths = %v", id, paths)
					}
				} else {
					keyPath := filepath.Join(runtimeRoot, sessionID, id)
					if len(paths) != 1 || paths[0] != keyPath {
						t.Fatalf("expected only the current handoff file, got %v", paths)
					}
					if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0600 {
						t.Fatalf("gateway key file must be private: %v %v", info, err)
					}
					if data, err := os.ReadFile(keyPath); err != nil || string(data) != tc.wantToken {
						t.Fatalf("wrong staged gateway key: %v", err)
					}
					select {
					case <-done:
						t.Fatalf("caller returned before the runner consumed the key: %s %v", out, launchErr)
					case <-time.After(100 * time.Millisecond):
					}
				}
				if tc.wantError == "" {
					if out, err := pane.command("_pane"); err != nil {
						t.Fatalf("pane runner: %s %v", out, err)
					}
					launched, err := getSession(sessionID)
					if err != nil || launched.LastExitCode == nil || *launched.LastExitCode != 0 || launched.RunToken == prior.RunToken {
						t.Fatalf("pane runner did not launch Claude: %+v %v", launched, err)
					}
					assertClaudeStage3Settings(t, f, launched, f.resolve(t, *launched.Profile), tc.wantToken, uuid)
					if tc.callerKey != "" {
						if data, err := os.ReadFile(workspaceStatePath(f.state)); err != nil || bytes.Contains(data, []byte(tc.wantToken)) {
							t.Fatalf("session store did not keep the gateway key private: %v", err)
						}
					}
				}
			}
			<-done
			if tc.wantError == "" && launchErr != nil || tc.wantError != "" && (launchErr == nil || !strings.Contains(out, tc.wantError)) {
				t.Fatalf("caller output = %q, error = %v, want %q", out, launchErr, tc.wantError)
			}
			if len(remaining) != 0 {
				t.Fatalf("caller returned with staged keys on disk: %v", remaining)
			}
			for _, path := range untouched {
				if data, err := os.ReadFile(path); err != nil || string(data) != fixtureData {
					t.Fatalf("client temp file %q did not survive pruning: %v", path, err)
				}
			}
		})
	}
}

func TestClaudeStage3PaneGatewayKeySignalCleanup(t *testing.T) {
	f := newClaudeStageFixture(t)
	const key = "secret-sigint"
	_, instance := newClaudeStage3Gateway(t, key)
	caller := f.cli(t)
	f.captureStage3PaneRequest(t)
	writeClaudeFixture(t, filepath.Join(f.root, "block-pane"), "")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBridgeProcess$", "--",
		"new", "--pane", "--yes", "--json", "--dir", f.project, "--client", "claude",
		"--connection", "magpie", "--instance", instance.ID, "--model", claudeStage3FirstModel, "--recovery-setup", "skip")
	cmd.Env = append(caller.env, "GORACE=atexit_sleep_ms=0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var launchErr error
	go func() {
		launchErr = cmd.Wait()
		close(done)
	}()
	defer func() {
		// Also reap the command's output if a failed cleanup leaves fake Herdr running.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
	}()

	keyPattern := filepath.Join(f.state, "claude-magpie-sessions", "*", "gateway-key-*")
	waitForStage3PaneRequest(t, f.root, done)
	paths, err := filepath.Glob(keyPattern)
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected one staged key, got %v: %v", paths, err)
	}
	if info, err := os.Stat(paths[0]); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("gateway key file must be private: %v %v", info, err)
	}
	if data, err := os.ReadFile(paths[0]); err != nil || string(data) != key {
		t.Fatalf("wrong staged gateway key: %v", err)
	}
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	<-done
	if paths, err := filepath.Glob(keyPattern); err != nil || len(paths) != 0 {
		t.Fatalf("interrupted caller left staged keys on disk: %v %v", paths, err)
	}
	var exitErr *exec.ExitError
	if !errors.As(launchErr, &exitErr) || exitErr.ExitCode() <= 0 || !strings.Contains(out.String(), context.Canceled.Error()) {
		t.Fatalf("expected cancellation and a non-zero exit, got %q: %v", out.String(), launchErr)
	}
}

func waitForStage3PaneRequest(t *testing.T, root string, callerDone <-chan struct{}) []string {
	t.Helper()
	path := filepath.Join(root, "pane-env")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if data, err := os.ReadFile(path); err == nil {
			return strings.Split(strings.TrimSpace(string(data)), "\n")
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case <-callerDone:
			if data, err := os.ReadFile(path); err == nil {
				return strings.Split(strings.TrimSpace(string(data)), "\n")
			}
			t.Fatal("caller returned without requesting a pane")
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("caller did not request a pane")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClaudeStage3EditSameInstance(t *testing.T) {
	f := newClaudeStageFixture(t)
	_, instance := newClaudeStage3Gateway(t, "")
	s := f.stage3ReadySession(t, instance)
	native := f.createSession(t)
	b := f.cli(t)
	for _, args := range [][]string{
		{"--model", "", s.ID},
		{"--model", "inherit", s.ID},
		{"--clear-model", s.ID},
		{"--model", "unknown/model", s.ID},
		{"--model", "Auto/model", s.ID},
		{"--model", claudeStage3OtherModel, "--responses-format", "automatic", s.ID},
		{"--model", claudeStage3OtherModel, "--permission-mode", "auto", s.ID},
		{"--model", claudeStage3OtherModel, native.ID},
	} {
		if out, err := b.command(append([]string{"edit"}, args...)...); err == nil {
			t.Fatalf("invalid edit %v succeeded: %s", args, out)
		}
	}
	checkEdit := func(model string, restart bool) {
		t.Helper()
		flags := []string{"edit", "--model", model, "--json"}
		if restart {
			flags = append(flags, "--restart", "--yes")
		}
		out, err := b.command(append(flags, s.ID)...)
		var output editSessionOutput
		if err != nil || json.Unmarshal([]byte(out), &output) != nil || output.Restarted != restart || output.Model != model || output.ConversationID != claudeFixtureA {
			t.Fatalf("edit %v: %s %v", flags, out, err)
		}
		updated, err := getSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		assertClaudeStage3Edited(t, s, updated, model)
	}
	checkEdit(claudeStage3OtherModel, false)
	checkEdit(claudeStage3FirstModel, true)
}

func assertClaudeStage3Edited(t *testing.T, original, updated session, model string) {
	t.Helper()
	if updated.MagpieModel != model || !updated.MagpieModelOverride || updated.Mode != "magpie" ||
		updated.InstanceID != original.InstanceID || updated.MagpieURL != original.MagpieURL ||
		!reflect.DeepEqual(updated.InstanceSnapshot, original.InstanceSnapshot) ||
		!sameProfileBinding(updated.Profile, original.Profile) || updated.Conversation == nil ||
		updated.Conversation.Reference != original.Conversation.Reference || updated.ClaudeEnvironment.MagpieModel != model {
		t.Fatalf("edit did not preserve conversation and routing intent: %+v", updated)
	}
}

func TestClaudeStage3EditRestartRunning(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("Go toolchain required to exercise the workspace CLI")
	}
	binary := filepath.Join(tempRoot(t), "ah")
	if out, err := exec.Command(goBin, "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build CLI fixture: %s %v", out, err)
	}
	f := newClaudeStageFixture(t)
	_, instance := newClaudeStage3Gateway(t, "")
	s := f.stage3ReadySession(t, instance)
	server := startFakeHerdrServer(t, f.state)
	t.Setenv("HERDR_SOCKET_PATH", server.socket)
	e := f.resolve(t, *s.Profile)
	client := exec.Command(os.Args[0], "-test.run=^TestFactsHelperProcess$")
	client.Env = profileProcessEnvironment(e.Environment, s.Profile)
	client.Env = append(client.Env, "AH_SESSION_RUN_TOKEN="+s.RunToken, "AH_FACTS_HELPER=1", "AH_FACTS_STOP="+filepath.Join(f.root, "stop-client"))
	client.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Process.Kill() })
	waitForProcessFacts(t, client.Process.Pid, map[string]string{"AH_SESSION_RUN_TOKEN": s.RunToken, "CLAUDE_CONFIG_DIR": e.Home})
	s.ProcessGroup = client.Process.Pid
	s.LastExitAt = nil
	s.HerdrSocket, s.HerdrSocketIdentity = server.socket, socketIdentity(server.socket)
	s.HerdrPane, s.HerdrTab = "w1:p1", "w1:t1"
	s.Conversation.SocketIdentity, s.Conversation.Pane = s.HerdrSocketIdentity, s.HerdrPane
	if err := changeSessionRecord(s.ID, func(session) (*session, error) { return &s, nil }); err != nil {
		t.Fatal(err)
	}
	agent := herdrAgent{
		Pane: s.HerdrPane, Tab: s.HerdrTab, Terminal: "term-1", Workspace: "w1",
		Client: claudeClient, Activity: "idle", Reference: &s.Conversation.Reference,
	}
	server.setAgents([]herdrAgent{agent})
	waited := make(chan error, 1)
	go func() {
		_ = client.Wait()
		server.setAgents(nil)
		server.setPane(s.HerdrPane, false)
		waited <- changeSessionRecord(s.ID, func(current session) (*session, error) {
			now := time.Now().UTC()
			current.ProcessGroup, current.LastExitAt, current.StopRequested = 0, &now, false
			current.Ended = &endedEvidence{
				Source: idleRecoverySource, At: now, StartedAt: current.LastStartedAt, RunToken: current.RunToken,
				SocketIdentity: current.HerdrSocketIdentity, Pane: current.HerdrPane,
			}
			return &current, nil
		})
	}()
	t.Cleanup(func() {
		_ = client.Process.Kill()
		select {
		case err := <-waited:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("fixture client did not exit")
		}
	})
	agent.Activity = "working"
	server.setAgents([]herdrAgent{agent})
	working, err := f.service.Get(s.ID)
	if err != nil || working.Runtime.Activity != "working" {
		t.Fatalf("fixture did not report Working: %v", err)
	}
	req := sessionReconfigureRequest{Expected: working, ClaudeModel: claudeStage3OtherModel}
	if err := f.service.preflightRunningReconfigure(req); err == nil || !strings.Contains(err.Error(), "currently working") {
		t.Fatalf("unconfirmed Working session passed preflight: %v", err)
	}
	req.AllowWorking = true
	req.Expected.Runtime.Activity = "idle"
	if err := f.service.preflightRunningReconfigure(req); err == nil {
		t.Fatal("idle confirmation authorized interrupting a newly Working session")
	}
	req.Expected = working
	if err := f.service.preflightRunningReconfigure(req); err != nil {
		t.Fatalf("explicit Working confirmation did not pass preflight: %v", err)
	}
	agent.Activity = "idle"
	server.setAgents([]herdrAgent{agent})
	_, stop := startWorkspaceTestAPIWithStop(t, f.state, f.service)
	cmd := exec.Command(binary, "edit", "--model", claudeStage3OtherModel, "--restart", "--yes", "--json", s.ID)
	out, err := cmd.CombinedOutput()
	var output editSessionOutput
	if err != nil || json.Unmarshal(out, &output) != nil || !output.Restarted || output.Model != claudeStage3OtherModel ||
		output.ConversationID != claudeFixtureA || output.PaneID != "w1:p2" {
		t.Fatalf("running edit: %s %v", out, err)
	}
	updated, err := getSession(s.ID)
	if err != nil || updated.ProcessGroup != 0 {
		t.Fatalf("old process did not exit: %v", err)
	}
	assertClaudeStage3Edited(t, s, updated, claudeStage3OtherModel)
	job, err := readWorkspaceStop(f.state, "")
	if err != nil || job.Kind != reconfigureKind || job.Phase != stopCompleted || job.Result == nil ||
		job.Result.Pane.PaneID != output.PaneID || job.Result.Session.MagpieModel != claudeStage3OtherModel {
		t.Fatalf("edit did not commit the operation result: %+v / %v", job.workspaceStopStatus, err)
	}
	stop()
	startWorkspaceRestoreTestAPI(t, f.state, f.service)
	replayed, err := requestWorkspaceStop(t.Context(), job.ID, &job.request)
	if err != nil || !reflect.DeepEqual(replayed, job.workspaceStopStatus) {
		t.Fatalf("workspace restart changed the original result: %+v / %v", replayed, err)
	}
	different := *job.request.Reconfigure
	different.Options.ClaudeModel = claudeStage3FirstModel
	job.request.Reconfigure = &different
	if _, err := requestWorkspaceStop(t.Context(), job.ID, &job.request); err == nil ||
		!strings.Contains(err.Error(), "different request") {
		t.Fatalf("changed options reused the same operation: %v", err)
	}
}
