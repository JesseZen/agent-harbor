package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/sys/unix"
)

func slInt64(v int64) *int64       { return &v }
func slFloat64(v float64) *float64 { return &v }
func slInt(v int) *int             { return &v }
func slStr(v string) *string       { return &v }

func TestCodexStatusLineOptionValidationUIAndDetails(t *testing.T) {
	if err := (codexOptions{StatusLine: "harbor"}).validate("codex", false); err != nil {
		t.Fatalf("valid StatusLine rejected: %v", err)
	}
	if err := (codexOptions{StatusLine: ""}).validate("codex", false); err != nil {
		t.Fatalf("inherit StatusLine rejected: %v", err)
	}
	var optErr *codexOptionError
	if err := (codexOptions{StatusLine: "custom"}).validate("codex", false); !errors.As(err, &optErr) || optErr.field != "Status line" {
		t.Fatalf("invalid StatusLine did not map to Status line field: %v", err)
	}
	if err := (codexOptions{StatusLine: "harbor"}).validate("agy", false); err == nil {
		t.Fatal("non-codex client accepted StatusLine")
	}
	if (codexOptions{StatusLine: "harbor"}).empty() {
		t.Fatal("StatusLine=harbor treated as empty")
	}
	if (codexOptions{StatusLine: "harbor"}).hasLaunchOverrides() {
		t.Fatal("StatusLine alone should not require strict config-pipe launch override validation")
	}

	// Verify UI: Status line appears in session Codex Options (Advanced), NOT Profile defaults.
	model, fake := formFixture()
	fixture := &optionUIService{fakeApplicationService: fake}
	model.service = fixture
	binding := profileBinding{WorkspaceID: "ws", ProfileID: "prof", Client: "codex", EnvironmentID: "env"}
	model.environment.Profile = &binding
	model.draft.Profile = &binding
	model.width, model.height = 104, 33
	model.openCodexOptions(codexOptionEditor{returnScreen: "new-form", field: optionStatusLine})

	if view := cleanUI(model.View().Content); !strings.Contains(view, "Status line") || !strings.Contains(view, "Inherit") || !strings.Contains(view, "Harbor") {
		t.Fatalf("Status line field missing in Codex Options:\n%s", view)
	}

	// Quick-cycle Inherit -> Harbor and apply via Ctrl+S.
	var state tea.Model = model
	press := func(keys ...string) {
		for _, k := range keys {
			next, cmd := state.Update(uiKey(k))
			state = settleApp(next, cmd)
		}
	}
	press("right")
	if got := state.(harborModel).codexEditor.value.StatusLine; got != "harbor" {
		t.Fatalf("right arrow did not select harbor: %q", got)
	}
	for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {48, 12}} {
		state, _ = state.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		frame := cleanUI(state.View().Content)
		if !strings.Contains(frame, "Status line") || !strings.Contains(frame, "Harbor") {
			t.Fatalf("missing Status line at %dx%d:\n%s", size[0], size[1], frame)
		}
	}
	press("ctrl+s")
	applied := state.(harborModel)
	if applied.draft.CodexOptions == nil || applied.draft.CodexOptions.StatusLine != "harbor" {
		t.Fatalf("Ctrl+S did not save StatusLine to draft: %+v", applied.draft.CodexOptions)
	}
	if fixture.saved.StatusLine != "harbor" {
		t.Fatalf("Ctrl+S did not remember StatusLine per Profile: %+v", fixture.saved)
	}
	if summary := applied.draft.CodexOptions.summary(); !strings.Contains(summary, "Harbor status line") {
		t.Fatalf("unexpected Options summary: %q", summary)
	}

	// Profile defaults must NOT include session Status line.
	profEditor := codexOptionEditor{returnScreen: "profile-list"}
	if slices.Contains(profEditor.fields(), optionStatusLine) {
		t.Fatal("Status line must not appear in Profiles -> Codex defaults")
	}

	// Details shows Status line when Harbor is selected and hides it when Inherit.
	svHarbor := sessionView{session: session{ID: "s1", Name: "Demo", CLI: "codex", Mode: "local", WorkingDirectory: "/tmp", CodexOptions: &codexOptions{StatusLine: "harbor"}}}
	if det := cleanUI(applied.details(svHarbor)); !strings.Contains(det, "Status line") || !strings.Contains(det, "Harbor") {
		t.Fatalf("Details missing Status line Harbor:\n%s", det)
	}
	svInherit := sessionView{session: session{ID: "s2", Name: "Demo2", CLI: "codex", Mode: "local", WorkingDirectory: "/tmp", CodexOptions: &codexOptions{ServiceTier: "fast"}}}
	if det := cleanUI(applied.details(svInherit)); strings.Contains(det, "Status line") {
		t.Fatalf("Details should omit Status line when Inherit:\n%s", det)
	}
}

func stubStatusLineCapability(t *testing.T) {
	t.Helper()
	old := probeCodexStatusLineCapability
	probeCodexStatusLineCapability = func(context.Context, string, []string) (string, error) { return "codex-cli 0.174.0", nil }
	t.Cleanup(func() { probeCodexStatusLineCapability = old })
}

func TestCodexStatusLineLaunchInjectionAndErrors(t *testing.T) {
	origExe := resolveHarborStatusLineExecutable
	origProbe := probeCodexStatusLineCapability
	defer func() {
		resolveHarborStatusLineExecutable = origExe
		probeCodexStatusLineCapability = origProbe
	}()

	env := profileClientEnvironment{Home: "/isolated/codex-home", Environment: []string{"CODEX_HOME=/isolated/codex-home"}}
	profile := &profileBinding{WorkspaceID: "ws-1", ProfileID: "prof-1", Client: "codex", EnvironmentID: "env-1"}

	// Default and legacy records bypass the launch preflight and injection.
	for _, s := range []session{
		{ID: "s1", CLI: "codex", Mode: "local", Profile: profile},
		{ID: "s2", CLI: "codex", Mode: "local", Profile: profile, CodexOptions: &codexOptions{}},
	} {
		if harborStatusLineSelected(s) {
			t.Fatalf("Inherit unexpectedly selected Harbor for %+v", s)
		}
	}

	// Explicit Harbor injects feature, mcp_servers, and provider selection for local/server and selector for remote.
	sMagpie := session{
		ID:              "sess-123",
		CLI:             "codex",
		Mode:            "magpie",
		CodexConnection: "caller",
		MagpieURL:       "http://127.0.0.1:3425",
		Profile:         profile,
		CodexOptions:    &codexOptions{StatusLine: "harbor"},
	}
	if !harborStatusLineSelected(sMagpie) {
		t.Fatal("explicit Harbor selection was ignored")
	}
	resolveHarborStatusLineExecutable = func() (string, error) { return "/abs/path/agent-harbor", nil }
	probeCodexStatusLineCapability = func(context.Context, string, []string) (string, error) { return "codex-cli 0.174.0", nil }
	got, err := buildCodexStatusLineInjection(context.Background(), "/usr/bin/codex", env, sMagpie, "run-xyz", "/state")
	if err != nil {
		t.Fatal(err)
	}
	joinedLocal := strings.Join(got.local, " ")
	for _, want := range []string{
		"features.tui_extensions_statusline=true",
		"mcp_servers.agent_harbor_statusline.enabled=true",
		`mcp_servers.agent_harbor_statusline.command="/abs/path/agent-harbor"`,
		`"_codex-statusline"`,
		`"sess-123"`,
		`"run-xyz"`,
		`"http://127.0.0.1:3425"`,
		`tui.status_line_provider={server="agent_harbor_statusline",tool="statusline"}`,
	} {
		if !strings.Contains(joinedLocal, want) {
			t.Fatalf("local injection missing %q in %s", want, joinedLocal)
		}
	}
	if got.harborBin != "/abs/path/agent-harbor" {
		t.Fatalf("unexpected harborBin: %q", got.harborBin)
	}
	if !slices.Equal(got.local, got.server) {
		t.Fatalf("server and local args diverged:\nlocal=%q\nserver=%q", got.local, got.server)
	}
	joinedRemote := strings.Join(got.remote, " ")
	if !strings.Contains(joinedRemote, "features.tui_extensions_statusline=true") ||
		!strings.Contains(joinedRemote, `tui.status_line_provider={server="agent_harbor_statusline",tool="statusline"}`) ||
		strings.Contains(joinedRemote, "mcp_servers.") {
		t.Fatalf("unexpected remote args: %q", got.remote)
	}

	probeCodexStatusLineCapability = func(context.Context, string, []string) (string, error) { return "", errors.New("missing feature") }
	if _, err := buildCodexStatusLineInjection(context.Background(), "/usr/bin/old-codex", env, sMagpie, "run-xyz", "/state"); err == nil || !strings.Contains(err.Error(), "missing feature") {
		t.Fatalf("capability error = %v", err)
	}

	probeCodexStatusLineCapability = func(context.Context, string, []string) (string, error) { return "codex-cli 0.174.0", nil }
	resolveHarborStatusLineExecutable = func() (string, error) { return "", errors.New("missing binary") }
	if _, err := buildCodexStatusLineInjection(context.Background(), "/usr/bin/codex", env, sMagpie, "run-xyz", "/state"); err == nil || !strings.Contains(err.Error(), "missing binary") {
		t.Fatalf("callback error = %v", err)
	}
}

func TestCodexStatusLineNativeCapabilityOutput(t *testing.T) {
	for _, tc := range []struct{ name, version, features, failure string }{
		{"minimum", "codex-cli 0.174.0", "echo tui_extensions_statusline experimental false", ""},
		{"higher", "codex-cli 0.200.0", "echo tui_extensions_statusline stable true", ""},
		{"old", "codex-cli 0.172.0", "exit 8", "found 0.172.0"},
		{"prerelease", "codex-cli 0.174.0-rc.1", "exit 8", "found 0.174.0-rc.1"},
		{"unknown", "unknown", "exit 8", "could not determine the Codex CLI version"},
		{"missing", "codex-cli 0.174.0", "echo another_feature experimental false", "not advertised"},
		{"removed", "codex-cli 0.174.0", "echo tui_extensions_statusline removed false", "removed"},
		{"failure", "codex-cli 0.174.0", "exit 8", "exit status 8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binary := filepath.Join(t.TempDir(), "codex")
			script := "#!/bin/sh\ncase \"$*\" in\n--version) echo '" + tc.version + "' ;;\n'features list') " + tc.features + " ;;\n*) exit 9 ;;\nesac\n"
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			version, err := defaultCodexSupportsStatusLine(context.Background(), binary, nil)
			if tc.failure == "" {
				if err != nil || version != tc.version {
					t.Fatalf("capability = %q, %v", version, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.failure) {
				t.Fatalf("capability = %q, %v, want %s", version, err, tc.failure)
			}
		})
	}
}

const statusLineWireFixture = `{"account":{"rate_limits":[]},"app":{"cli_version":"0.174.0","display_mode":"standard"},"config":{"statusline_items":["thread-name","thread-title"]},"thread":{"id":"01912345-6789-7abc-8def-0123456789ab","name":"独立测试","agent":{"state":"ready"},"model":{"display_name":"Fixture","provider":"openai","id":"group/fast"},"workspace":{"cwd":""},"usage":{"context":{},"total":{"total_input_tokens":100,"cache_read_input_tokens":80,"cache_write_input_tokens":0,"other_input_tokens":20,"output_tokens":20}}},"future_field":true}`

func statusLineWireParams(state string) string {
	return `{"uri":"ui://agent-harbor-statusline/footer","_meta":{"com.openai/codex-statusline-state":` + state + `}}`
}

func TestCodexStatusLineRPCStrictRead(t *testing.T) {
	p := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "local", NoColor: true})
	p.snapCh = make(chan codexStatusSnapshot, 1)
	state := statusLineWireFixture
	params := statusLineWireParams(state)
	call := func(method, params string) map[string]json.RawMessage {
		t.Helper()
		var out bytes.Buffer
		message := `{"jsonrpc":"2.0","id":7,"method":"` + method + `","params":` + params + "}\n"
		if err := p.serve(strings.NewReader(message), &out); err != nil {
			t.Fatal(err)
		}
		var reply map[string]json.RawMessage
		if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	for _, tc := range []struct{ params, name string }{
		{params, "独立测试"},
		{strings.Replace(params, `["thread-name","thread-title"]`, "[]", 1), ""},
	} {
		reply := call("resources/read", tc.params)
		var result struct {
			Contents []struct{ URI, MIMEType, Text string }
		}
		if err := json.Unmarshal(reply["result"], &result); err != nil || len(result.Contents) != 1 {
			t.Fatalf("expected one resource: %v", reply)
		}
		resource := result.Contents[0]
		if resource.URI != codexStatusLineResourceURI || resource.MIMEType != "application/json" ||
			!strings.Contains(resource.Text, `"justify":"start"`) || strings.Contains(resource.Text, `"color"`) {
			t.Fatalf("unexpected resource: %+v", resource)
		}
		if tc.name != "" {
			if strings.Count(resource.Text, tc.name) != 1 || !strings.Contains(resource.Text, `"maxLines":1`) {
				t.Fatalf("unexpected title: %s", resource.Text)
			}
		} else if strings.Contains(resource.Text, `"maxLines"`) {
			t.Fatalf("empty configured items rendered a title: %s", resource.Text)
		}
	}
	baseline := p.output
	if baseline.lastTotal != 20 || len(p.snapCh) != 1 {
		t.Fatal("valid reads did not initialize the output baseline and the snapshot queue")
	}
	<-p.snapCh
	for _, bad := range []string{
		strings.Replace(params, "/footer", "/wrong", 1),
		strings.Replace(params, codexStatusLineMetaKey, "wrong", 1),
		strings.Replace(params, state, "null", 1),
		strings.Replace(params, `"0.174.0"`, `"0.172.0"`, 1),
		strings.Replace(params, `"0.174.0"`, `false`, 1),
		strings.Replace(params, `"model":{"display_name":"Fixture","provider":"openai","id":"group/fast"}`, `"model":null`, 1),
		strings.Replace(params, `"workspace":{"cwd":""},`, "", 1),
		strings.Replace(params, `"cwd":""`, `"cwd":null`, 1),
		strings.Replace(params, `"rate_limits":[]`, `"rate_limits":[null]`, 1),
		strings.Replace(params, `"rate_limits":[]`, `"rate_limits":[{"limit_id":"codex","primary_limit":null,"secondary_limit":null}]`, 1),
		strings.Replace(params, `"rate_limits":[]`, `"rate_limits":[{"limit_id":"codex","limit_name":null,"secondary_limit":null}]`, 1),
		strings.Replace(params, `"rate_limits":[]`, `"rate_limits":[{"limit_id":"codex","limit_name":null,"primary_limit":null}]`, 1),
		strings.Replace(params, `"rate_limits":[]`, `"rate_limits":[{"limit_id":"codex","limit_name":null,"primary_limit":{"used_percent":5,"resets_at":null},"secondary_limit":null}]`, 1),
		strings.Replace(params, `"rate_limits":[]`, `"rate_limits":[{"limit_id":"codex","limit_name":null,"primary_limit":null,"secondary_limit":{"used_percent":5,"window_minutes":null}}]`, 1),
		strings.Replace(params, `"context":{}`, `"context":{"used_tokens":null}`, 1),
		strings.Replace(params, `"statusline_items":["thread-name","thread-title"]`, `"statusline_items":[null]`, 1),
		strings.Replace(params, `"output_tokens":20`, `"output_tokens":[]`, 1),
		strings.Replace(params, `"statusline_items":["thread-name","thread-title"]`, `"unused":0`, 1),
		strings.Replace(params, "01912345-6789-7abc-8def-0123456789ab", "wrong", 1),
	} {
		reply := call("resources/read", strings.Replace(bad, `"output_tokens":20`, `"output_tokens":90`, 1))
		if reply["result"] != nil || !strings.Contains(string(reply["error"]), `"code":-32602`) || strings.Contains(string(reply["error"]), "独立测试") {
			t.Fatalf("bad read returned %s", reply)
		}
	}
	if p.output != baseline || len(p.snapCh) != 0 {
		t.Fatalf("invalid snapshots changed the output rate or queued telemetry: %+v", p.output)
	}
	optional := strings.Replace(state, `"name":"独立测试"`, `"name":null`, 1)
	optional = strings.Replace(optional, `,"total":{"total_input_tokens":100,"cache_read_input_tokens":80,"cache_write_input_tokens":0,"other_input_tokens":20,"output_tokens":20}`, "", 1)
	optional = strings.Replace(optional, `"rate_limits":[]`, `"rate_limits":[{"limit_id":"codex","limit_name":null,"primary_limit":{"used_percent":5,"window_minutes":null,"resets_at":null},"secondary_limit":null}]`, 1)
	if reply := call("resources/read", statusLineWireParams(optional)); reply["error"] != nil {
		t.Fatalf("legal missing telemetry or null title rejected: %s", reply)
	}
	reply := call("tools/call", `{"name":"statusline"}`)
	if !strings.Contains(string(reply["result"]), "Read "+codexStatusLineResourceURI) || strings.Contains(string(reply["result"]), "独立测试") {
		t.Fatalf("tool replayed footer: %s", reply)
	}
}

func TestCodexStatusLineOutputRate(t *testing.T) {
	var rate codexOutputRate
	now := time.Now()
	selection := statusLineSelection{thread: "first", model: "model"}
	usage := &codexSLTokenUsage{TotalInputTokens: 1100, CacheReadInputTokens: 700}
	observe := func(at time.Duration, state string, total, want int64) {
		t.Helper()
		usage.OutputTokens = &total
		if got := rate.observe(selection, state, usage, now.Add(at)); got != want {
			t.Fatalf("output rate = %d TPS at %s (%s, total %d), want %d TPS", got, at, state, total, want)
		}
	}
	const s = time.Second
	observe(0, "ready", 300, 0)
	usage.TotalInputTokens += 10000
	usage.CacheReadInputTokens += 9000
	observe(s, "starting", 300, 0)
	observe(2*s, "working", 300, 0)
	observe(3*s, "thinking", 320, 20)
	observe(4*s, "working", 320, 20) // Accumulate active time without refreshing TPS.
	observe(5*s, "working", 370, 23) // 70 / 3, rounded.
	observe(6*s, "waiting", 370, 23)
	observe(120*s, "waiting", 370, 23)
	observe(121*s, "thinking", 370, 23)
	observe(122*s, "working", 420, 30) // 120 / 4, with the wait excluded.
	observe(123*s, "ready", 440, 28)   // Include output reported at turn completion.
	observe(3600*s, "ready", 440, 28)  // Retain indefinitely across idle reads.
	observe(3601*s, "ready", 447, 7)   // A short turn entirely between polls.
	observe(3602*s, "ready", 453, 6)   // Each short turn gets its own denominator.
	observe(3603*s, "working", 453, 6)
	observe(3604*s, "thinking", 521, 68)
	observe(3605*s, "ready", 521, 68)
	observe(3605*s+time.Millisecond, "thinking", 531, 10) // Near-simultaneous samples.
	observe(3605*s+time.Millisecond, "working", 533, 12)  // Identical timestamps.
	observe(3607*s, "ready", 533, 12)

	observe(3608*s, "working", 522, 0) // Rollback clears the previous rate immediately.
	observe(3611*s, "thinking", 523, 1)
	selection.thread = "second"
	observe(3612*s, "ready", 800, 0)
	observe(3613*s, "ready", 820, 20)
	selection.model = "other"
	observe(3614*s, "ready", 830, 0)
	observe(3615*s, "ready", 831, 1)
	selection.switchedAt = now.Add(3616 * s)
	observe(3616*s, "ready", 832, 0)
	observe(3617*s, "ready", 833, 1)
	if got := rate.observe(selection, "ready", nil, now.Add(3618*s)); got != 0 {
		t.Fatalf("output rate without usage = %d TPS", got)
	}
	observe(3619*s, "ready", 900, 0)
	observe(3620*s, "ready", 910, 10)
	usage.OutputTokens = nil
	if got := rate.observe(selection, "ready", usage, now.Add(3621*s)); got != 0 {
		t.Fatalf("output rate without output_tokens = %d TPS", got)
	}
	observe(3622*s, "ready", 920, 0)
	observe(3623*s, "ready", 921, 1)
	observe(3624*s, "ready", -1, 0)
	observe(3625*s, "ready", 922, 0)
}

func TestCodexStatusLineReadDoesNotWaitForMagpieOrSnapshotWriter(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/magpie/route" {
			close(started)
			<-release
		}
		w.Write([]byte(`{}`))
	}))
	defer server.Close()
	defer close(release)
	p := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "magpie", MagpieURL: server.URL})
	// A full queue with a detached writer models a worker waiting on fsync.
	p.snapCh = make(chan codexStatusSnapshot, 1)
	p.snapCh <- codexStatusSnapshot{ThreadID: "previous"}
	for _, state := range []string{
		statusLineWireFixture,
		strings.Replace(statusLineWireFixture, `"output_tokens":20`, `"output_tokens":1220`, 1),
	} {
		params := json.RawMessage(statusLineWireParams(state))
		reply := make(chan any, 1)
		go func() {
			result, rpcErr := p.respond("resources/read", params)
			if rpcErr != nil {
				reply <- rpcErr
				return
			}
			reply <- result
		}()
		select {
		case result := <-reply:
			rendered := fmt.Sprint(result)
			if !strings.Contains(rendered, "Waiting for route") {
				t.Fatalf("unexpected read result: %v", result)
			}
			if state == statusLineWireFixture {
				if strings.Contains(rendered, " TPS") {
					t.Fatalf("first read displayed a rate: %s", rendered)
				}
			} else if !strings.Contains(rendered, `"children":["1.2k TPS"],"props":{"color":"status-usage"}`) {
				t.Fatalf("read did not display the new output rate in the usage color: %s", rendered)
			}
		case <-time.After(120 * time.Millisecond):
			t.Fatal("resources/read waited for the gateway or snapshot writer")
		}
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("Magpie request did not start")
		}
	}
	if got := <-p.snapCh; got.ThreadID != "01912345-6789-7abc-8def-0123456789ab" {
		t.Fatalf("latest snapshot did not replace the queued snapshot: %+v", got)
	}
}

func TestCodexStatusLineSnapshotDrainsOnEOF(t *testing.T) {
	p := newCodexStatusLineProvider(codexStatusLineConfig{
		Mode: "local", StateDir: t.TempDir(), SessionID: "fixture", RunToken: "run",
	})
	done := p.snapDone
	read := `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":` + statusLineWireParams(statusLineWireFixture) + "}\n"
	var out bytes.Buffer
	if err := p.serve(strings.NewReader(read), &out); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	default:
		t.Fatal("serve returned before the snapshot worker exited")
	}
	if snap, err := readCodexStatusSnapshot(p.cfg.StateDir, "", "fixture", "run"); err != nil || snap.ThreadID == "" {
		t.Fatalf("last snapshot lost on EOF: %+v, %v", snap, err)
	}
}

func TestCodexStatusLineSnapshotDrainIsBounded(t *testing.T) {
	p := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "local"})
	p.snapCh = make(chan codexStatusSnapshot, 1)
	p.snapDone = make(chan struct{}) // Simulates a writer still blocked on disk.
	returned := make(chan error, 1)
	go func() { returned <- p.serve(strings.NewReader(""), &bytes.Buffer{}) }()
	select {
	case err := <-returned:
		if err != nil || p.snapCh != nil {
			t.Fatalf("serve did not close the queue: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("serve waited for a blocked snapshot writer")
	}
}

func TestCodexStatusLineAccountSwitch(t *testing.T) {
	t.Run("FIFO replacement", func(t *testing.T) { testStatusLineAccountSwitch(t, true) })
	t.Run("regular replacement", func(t *testing.T) { testStatusLineAccountSwitch(t, false) })
}

func TestCodexStatusLineAccountSwitchFirstRead(t *testing.T) {
	t.Run("switched", func(t *testing.T) { testStatusLineAccountChange(t, "wsB", "switched") })
	t.Run("failed before writing auth", func(t *testing.T) { testStatusLineAccountChange(t, "wsA", "") })
	t.Run("unconfirmed after writing auth", func(t *testing.T) { testStatusLineAccountChange(t, "wsB", "not confirmed") })
	t.Run("local logout", func(t *testing.T) { testStatusLineAccountChange(t, "", "not confirmed") })
}

func testStatusLineAccountChange(t *testing.T, accountAfter, outcome string) {
	t.Helper()
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	s := session{ID: "session", RunToken: "run", CLI: "codex", Mode: "local", CodexOptions: &codexOptions{StatusLine: "harbor"}, Profile: &profileBinding{WorkspaceID: "workspace"}}
	counter, err := openStatusLineAccountGeneration(root, s.Profile.WorkspaceID, s.ID, s.RunToken, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Munmap(counter)
	p := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "local", CodexHome: home})
	p.account.generation = counter
	writeAuth := func(account string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"tokens":{"account_id":"`+account+`"}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeAuth("wsA")
	params := statusLineWireParams(strings.Replace(statusLineWireFixture, `"rate_limits":[]`, `"rate_limits":[{"limit_id":"codex","limit_name":null,"primary_limit":{"used_percent":16,"window_minutes":300,"resets_at":null},"secondary_limit":null}]`, 1))
	read := func() string {
		t.Helper()
		result, rpcErr := p.respond("resources/read", json.RawMessage(params))
		if rpcErr != nil {
			t.Fatalf("resources/read: %+v", rpcErr)
		}
		text := result.(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
		var tree any
		if err := json.Unmarshal([]byte(text), &tree); err != nil {
			t.Fatal(err)
		}
		return flattenUiTree(tree)
	}
	check := func(want string) {
		t.Helper()
		if got := read(); !strings.Contains(got, want) {
			t.Fatalf("wanted %q in %q", want, got)
		}
	}
	p.account.refresh(0)
	// Hold an older read in flight so the next render must use only its cache
	// and the account generation published by the switch command.
	p.accountRead.done = make(chan struct{})
	check("Codex 5h 84%")
	mask, finish, err := prepareStatusLineAccountChange([]session{s})
	if err != nil {
		t.Fatal(err)
	}
	check("Codex 5h 84%")
	mask()
	check("Codex 5h —")
	switch accountAfter {
	case "":
		if err := os.Remove(filepath.Join(home, "auth.json")); err != nil {
			t.Fatal(err)
		}
	case "wsA":
	default:
		writeAuth(accountAfter)
	}
	var outcomes []accountSessionOutcome
	if outcome != "" {
		outcomes = append(outcomes, accountSessionOutcome{ID: s.ID, State: outcome})
	}
	finish(outcomes, accountAfter == "wsA")
	check("Codex 5h —") // First unprimed MCP read after the operation completes.
	if odd := counter.load()%2 != 0; odd != (outcome == "not confirmed") {
		t.Fatalf("unexpected account generation %d after outcome %q", counter.load(), outcome)
	}
	if accountAfter == "wsA" {
		p.account.probeServer = func(context.Context, string, string) (string, *accountQuota, bool) {
			quota := &accountQuota{AccountID: "wsA"}
			quota.RateLimits.Primary = &accountWindow{UsedPercent: 16, Minutes: 300}
			return "userA::wsA", quota, true
		}
		p.accountRead.done = nil
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(read(), "Codex 5h 84%") {
				return
			}
			time.Sleep(time.Millisecond)
		}
		check("Codex 5h 84%")
	}
}

func testStatusLineAccountSwitch(t *testing.T, fifo bool) {
	home := t.TempDir()
	path := filepath.Join(home, "auth.json")
	writeAccount := func(id string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(`{"tokens":{"account_id":"`+id+`"}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeAccount("wsA")
	p := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "local", CodexHome: home})
	var state codexStatusLineState
	if err := json.Unmarshal([]byte(statusLineWireFixture), &state); err != nil {
		t.Fatal(err)
	}
	state.Account.RateLimits = []codexSLRateLimit{{LimitID: "codex", PrimaryLimit: &codexSLRateWindow{
		UsedPercent: 16, WindowMinutes: slInt(300),
	}}}
	started, allowConfirm := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-allowConfirm:
		default:
			close(allowConfirm)
		}
	}()
	p.account.probeServer = func(ctx context.Context, _, _ string) (string, *accountQuota, bool) {
		close(started)
		select {
		case <-allowConfirm:
		case <-ctx.Done():
			return "", nil, false
		}
		quota := &accountQuota{AccountID: "wsB"}
		quota.RateLimits.Primary = &accountWindow{UsedPercent: 5, Minutes: 300}
		return "userB::wsB", quota, true
	}

	readFooter := func() string { return flattenUiTree(p.render(state)) }
	waitFooter := func(want string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if got := readFooter(); strings.Contains(got, want) {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("wanted %q, got %q", want, readFooter())
	}
	waitFooter("Codex 5h 84%")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if fifo {
		if err := syscall.Mkfifo(path, 0600); err != nil {
			t.Fatal(err)
		}
		waitFooter("Codex 5h —")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}

	writeAccount("wsB")
	select {
	case <-started:
		t.Fatal("probe ran without an auth refresh")
	default:
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		readFooter()
		select {
		case <-started:
			for range 3 {
				if line := readFooter(); !strings.Contains(line, "Codex 5h —") {
					t.Fatalf("unconfirmed account showed stale quota: %s", line)
				}
			}
			close(allowConfirm)
			waitFooter("Codex 5h 95%")
			if line := readFooter(); !strings.Contains(line, "Codex 5h 95%") {
				t.Fatalf("old inline quota displaced the verified account: %s", line)
			}
			return
		default:
			if time.Now().After(deadline) {
				t.Fatal("background auth refresh did not recover")
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestEnsureIsolatedCodexStatusLineMCPStub(t *testing.T) {
	// 1. Existing (user-owned) profiles are never touched.
	existingHome := t.TempDir()
	existingEnv := profileClientEnvironment{Kind: profileExisting, Home: existingHome}
	if err := ensureIsolatedCodexStatusLineMCPStub(existingEnv, "/abs/harbor-v1"); err != nil {
		t.Fatalf("existing profile returned unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(existingHome, "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("existing profile config.toml was created: err=%v", err)
	}

	// 2. Isolated profile with missing config.toml creates disabled stub and passes policy validation.
	isoRoot := t.TempDir()
	isoHome := filepath.Join(isoRoot, "codex")
	isoEnv := profileClientEnvironment{Kind: profileIsolated, Home: isoHome}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v1"); err != nil {
		t.Fatalf("create stub failed: %v", err)
	}
	cfgPath := filepath.Join(isoHome, "config.toml")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read created config.toml: %v", err)
	}
	wantStub := "[mcp_servers.agent_harbor_statusline]\ncommand = \"/abs/harbor-v1\"\nenabled = false\n"
	if string(data) != wantStub {
		t.Fatalf("created config.toml mismatch:\ngot:\n%s\nwant:\n%s", data, wantStub)
	}
	if err := validateProfilePolicy(profileClientHome{Home: isoHome, SQLite: filepath.Join(isoRoot, "sqlite")}); err != nil {
		t.Fatalf("validateProfilePolicy rejected stub config.toml: %v", err)
	}

	// 3. Idempotency: repeat call with same binary does not rewrite file.
	past := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(cfgPath, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v1"); err != nil {
		t.Fatalf("idempotent call failed: %v", err)
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("idempotent call rewrote config.toml: mtime=%v want=%v", info.ModTime(), past)
	}

	// 4. Existing unrelated sections are preserved on append and on binary upgrade.
	rich := "model = \"gpt-6.2-sol\"\n\n[features]\nhooks = true\n\n[mcp_servers.other]\ncommand = \"/bin/other\"\n"
	if err := os.WriteFile(cfgPath, []byte(rich), 0600); err != nil {
		t.Fatalf("write rich config.toml: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v1"); err != nil {
		t.Fatalf("append stub failed: %v", err)
	}
	gotAfterAppend, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(gotAfterAppend), rich) || !strings.Contains(string(gotAfterAppend), `command = "/abs/harbor-v1"`) || !strings.Contains(string(gotAfterAppend), "enabled = false") {
		t.Fatalf("unexpected appended config.toml:\n%s", gotAfterAppend)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v2"); err != nil {
		t.Fatalf("upgrade stub failed: %v", err)
	}
	gotAfterUpgrade, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(gotAfterUpgrade), rich) || !strings.Contains(string(gotAfterUpgrade), `command = "/abs/harbor-v2"`) || strings.Contains(string(gotAfterUpgrade), "/abs/harbor-v1") {
		t.Fatalf("unexpected upgraded config.toml:\n%s", gotAfterUpgrade)
	}

	// 5. User-customized agent_harbor_statusline section (enabled=true or extra keys) is left untouched.
	custom := "[mcp_servers.agent_harbor_statusline]\ncommand = \"/custom/bin\"\nenabled = false\ntool_timeout_sec = 5\n"
	if err := os.WriteFile(cfgPath, []byte(custom), 0600); err != nil {
		t.Fatalf("write custom config.toml: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v3"); err != nil {
		t.Fatalf("custom block call failed: %v", err)
	}
	gotCustom, _ := os.ReadFile(cfgPath)
	if string(gotCustom) != custom {
		t.Fatalf("custom agent_harbor_statusline block was modified:\n%s", gotCustom)
	}

	// 6. Corrupt TOML and symlink config.toml fail safely without writing.
	if err := os.WriteFile(cfgPath, []byte("[broken\n"), 0600); err != nil {
		t.Fatalf("write corrupt config.toml: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v3"); err == nil {
		t.Fatal("expected error for corrupt config.toml")
	}
	target := filepath.Join(isoRoot, "external.toml")
	if err := os.WriteFile(target, []byte("model = \"keep\"\n"), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	_ = os.Remove(cfgPath)
	if err := os.Symlink(target, cfgPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v3"); err == nil {
		t.Fatal("expected error for symlink config.toml")
	}
	targetData, _ := os.ReadFile(target)
	if string(targetData) != "model = \"keep\"\n" {
		t.Fatalf("symlink target was modified: %s", targetData)
	}
}

func TestCodexStatusLineQuotaThresholdsRoundingAndNoColor(t *testing.T) {
	// Thresholds are evaluated on raw remaining BEFORE display rounding.
	cases := []struct {
		used      float64
		wantPct   int
		wantColor string
	}{
		{0.0, 100, slColorHealthy},
		{30.0, 70, slColorHealthy},  // remaining = 70.0 -> green (>=70)
		{30.1, 70, slColorWarning},  // remaining = 69.9 -> amber (30-<70), displays 70%
		{70.0, 30, slColorWarning},  // remaining = 30.0 -> amber (>=30)
		{70.1, 30, slColorCritical}, // remaining = 29.9 -> red (<30), displays 30%
		{100.0, 0, slColorCritical}, // genuine 0% -> red, displays 0%
		{115.0, 0, slColorCritical}, // >100% used clamps to 0% -> red
	}
	for _, tc := range cases {
		rem := clampQuotaRemaining(100.0 - tc.used)
		if gotPct := roundQuotaPercent(rem); gotPct != tc.wantPct {
			t.Errorf("used=%.1f: got pct %d, want %d", tc.used, gotPct, tc.wantPct)
		}
		if gotColor := quotaLevelColor(rem); gotColor != tc.wantColor {
			t.Errorf("used=%.1f (rem=%.1f): got color %s, want %s", tc.used, rem, gotColor, tc.wantColor)
		}
	}

	// Render full official example matching final mockup + NO_COLOR variant.
	state := codexStatusLineState{
		Config: codexSLConfig{StatuslineItems: []string{"model-with-reasoning", "current-dir", "thread-title"}},
		Account: codexSLAccount{RateLimits: []codexSLRateLimit{{
			LimitID:        "codex",
			PrimaryLimit:   &codexSLRateWindow{UsedPercent: 16, WindowMinutes: slInt(300)},
			SecondaryLimit: &codexSLRateWindow{UsedPercent: 62, WindowMinutes: slInt(10080)},
		}}},
		Thread: codexSLThread{
			ID:   "01912345-6789-7abc-8def-0123456789ab",
			Name: slStr("Route review"),
			Model: codexSLModel{
				DisplayName:    "GPT-6.2-Sol",
				ID:             "gpt-6.2-sol",
				Provider:       "openai",
				ReasoningLevel: "high",
				ServiceTier:    "fast",
			},
			Workspace: codexSLWorkspace{CWD: "/Users/demo/dev/agent-harbor-workspace"},
			Usage: codexSLUsage{
				Context: codexSLContext{ContextWindowSize: slInt64(200000), UsedPercentage: slFloat64(42)},
				Total:   &codexSLTokenUsage{TotalInputTokens: 1000, CacheReadInputTokens: 890},
			},
		},
	}

	pColor := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "local", HomeDir: "/Users/demo"})

	treeColor := pColor.render(state)
	plainColor := flattenUiTree(treeColor)
	wantLine := "GPT-6.2-Sol high Fast ~/dev/agent-harbor-workspace Route review Ctx 42% Cache 89% Codex 5h 84% / 7d 38% left"
	if plainColor != wantLine {
		t.Fatalf("plain mismatch:\ngot:  %s\nwant: %s", plainColor, wantLine)
	}
	rawColor, _ := json.Marshal(treeColor)
	for _, wantToken := range []string{`"status-model"`, `"status-path"`, `"status-thread"`, slColorContext, slColorCache, slColorHealthy, slColorWarning} {
		if !strings.Contains(string(rawColor), wantToken) {
			t.Fatalf("colored tree missing %s: %s", wantToken, rawColor)
		}
	}

	// NO_COLOR strips all color props while preserving text & meaning.
	pMono := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "local", HomeDir: "/Users/demo", NoColor: true})
	treeMono := pMono.render(state)
	plainMono := flattenUiTree(treeMono)
	if plainMono != wantLine {
		t.Fatalf("NO_COLOR text changed: %s", plainMono)
	}
	if rawMono, _ := json.Marshal(treeMono); strings.Contains(string(rawMono), `"color"`) {
		t.Fatalf("NO_COLOR tree still contains color props: %s", rawMono)
	}

	// Fast deduplication when fast-mode is already in config.statusline_items, and omission of empty title.
	state.Config.StatuslineItems = []string{"model-with-reasoning", "fast-mode", "current-dir", "thread-title"}
	state.Thread.Name = slStr("")
	plainDedup := flattenUiTree(pColor.render(state))
	if strings.Count(plainDedup, "Fast") != 1 {
		t.Fatalf("Fast was duplicated: %s", plainDedup)
	}
	if strings.Contains(plainDedup, "· ·") {
		t.Fatalf("empty title left dangling separator: %s", plainDedup)
	}

	// Toggling /fast off removes Fast immediately; missing 7d shows — for 7d only.
	state.Thread.Model.ServiceTier = "normal"
	state.Account.RateLimits[0].SecondaryLimit = nil
	plainHalf := flattenUiTree(pColor.render(state))
	if strings.Contains(plainHalf, "Fast") {
		t.Fatalf("Fast remained after service_tier=normal: %s", plainHalf)
	}
	if !strings.Contains(plainHalf, "Codex 5h 84% / 7d — left") {
		t.Fatalf("missing 7d window format wrong: %s", plainHalf)
	}
}

func TestCodexTurnCacheTrackerAndRolloutReaderEdgeCases(t *testing.T) {
	// 1. Multi-call turn, second turn, 0% hit, zero input, counter regression, duplicate/out-of-order.
	tr := newCodexTurnCacheTracker()
	tr.SetBaseline("t1", "gpt-6.2-sol", codexTokenTotals{Input: 0, Cached: 0})
	// Turn 1: 3 calls (total grows 500/0 -> 1500/800 -> 2000/1500) => turn 1 is 1500/2000 = 75%
	tr.OnTokenUsage("t1", "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 500, Cached: 0})
	tr.OnTokenUsage("t1", "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 1500, Cached: 800})
	// Out-of-order smaller notification inside same turn must be ignored:
	tr.OnTokenUsage("t1", "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 600, Cached: 100})
	tr.OnTokenUsage("t1", "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 2000, Cached: 1500})
	if r := tr.Reading("t1", "gpt-6.2-sol"); r.Known {
		t.Fatalf("uncompleted turn published cache reading: %+v", r)
	}
	tr.OnTurnCompleted("t1", "turn-1", "gpt-6.2-sol", true)
	if r := tr.Reading("t1", "gpt-6.2-sol"); !r.Known || r.Percent != 75 {
		t.Fatalf("multi-call turn 1 wrong: %+v", r)
	}
	// Duplicate completion notification ignored:
	tr.OnTurnCompleted("t1", "turn-1", "gpt-6.2-sol", true)
	// Turn 2: genuine 0% cache hit (delta 1000 input, 0 cached)
	tr.OnTokenUsage("t1", "turn-2", "gpt-6.2-sol", codexTokenTotals{Input: 3000, Cached: 1500})
	tr.OnTurnCompleted("t1", "turn-2", "gpt-6.2-sol", true)
	if r := tr.Reading("t1", "gpt-6.2-sol"); !r.Known || r.Percent != 0 {
		t.Fatalf("genuine 0%% cache hit failed: %+v", r)
	}
	// Model change invalidates previous model's cache reading until new model completes a turn:
	tr.OnModelChanged("t1", "openrouter/glm-5")
	if r := tr.Reading("t1", "openrouter/glm-5"); r.Known {
		t.Fatalf("stale cache leaked across model switch: %+v", r)
	}
	// Counter regression resets baseline and produces unknown:
	tr.OnTokenUsage("t1", "turn-3", "openrouter/glm-5", codexTokenTotals{Input: 100, Cached: 50})
	tr.OnTurnCompleted("t1", "turn-3", "openrouter/glm-5", true)
	if r := tr.Reading("t1", "openrouter/glm-5"); r.Known {
		t.Fatalf("regressed counter produced bogus reading: %+v", r)
	}
	// Next turn after re-established baseline (100/50 -> 1100/650 = 600/1000 = 60%):
	tr.OnTokenUsage("t1", "turn-4", "openrouter/glm-5", codexTokenTotals{Input: 1100, Cached: 650})
	tr.OnTurnCompleted("t1", "turn-4", "openrouter/glm-5", true)
	if r := tr.Reading("t1", "openrouter/glm-5"); !r.Known || r.Percent != 60 {
		t.Fatalf("post-regression turn wrong: %+v", r)
	}

	// 2. Rollout JSONL reader: multi-call main turn, subagent ignored, failed turn ignored, model check, path boundary.
	codexHome := t.TempDir()
	threadID := "01912345-6789-7abc-8def-0123456789ab"
	rolloutDir := filepath.Join(codexHome, "sessions", "2026", "11", "28")
	if err := os.MkdirAll(rolloutDir, 0700); err != nil {
		t.Fatal(err)
	}
	rolloutPath := filepath.Join(rolloutDir, "rollout-2026-11-28T12-00-00-"+threadID+".jsonl")
	lines := []string{
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"u1","turn_attribution":{"turn_id":"u1","turn_trigger":"user","parent_turn_id":null}}}`,
		`{"type":"turn_context","payload":{"turn_id":"u1","model":"gpt-6.2-sol"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":200},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":200}}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"u1","error":null}}`,
		// Turn 2: 2 model calls (1000/200 -> 2000/1000 -> 3000/1800 => delta 2000 in, 1600 cached = 80%, NOT last call's 800/1000!)
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"u2","turn_attribution":{"turn_id":"u2","turn_trigger":"user","parent_turn_id":null}}}`,
		`{"type":"turn_context","payload":{"turn_id":"u2","model":"openrouter/glm-5"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":2000,"cached_input_tokens":1000},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":800}}}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":3000,"cached_input_tokens":1800},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":800}}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"u2","error":null}}`,
		// Subagent turn must NOT overwrite main turn's cache reading:
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"sub1","turn_attribution":{"turn_id":"sub1","turn_trigger":"subagent","parent_turn_id":"u2"}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"sub1","error":null}}`,
	}
	if err := os.WriteFile(rolloutPath, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reader := newCodexRolloutCacheReader(codexHome)
	if r := reader.Read(threadID, "openrouter/glm-5"); !r.Known || r.Percent != 80 {
		t.Fatalf("rollout multi-call read wrong: %+v", r)
	}
	// Asking for another model returns unknown (stale model guard):
	if r := reader.Read(threadID, "deepseek/deepseek-chat"); r.Known {
		t.Fatalf("rollout returned cache for different model: %+v", r)
	}
	// Different Profile CODEX_HOME cannot read another Profile's rollout:
	otherReader := newCodexRolloutCacheReader(t.TempDir())
	if r := otherReader.Read(threadID, "openrouter/glm-5"); r.Known {
		t.Fatalf("other profile read rollout across boundary: %+v", r)
	}
}

func TestCodexStatusLineMCPFullMagpieTransitionsAndMultiKeyAttribution(t *testing.T) {
	var mu sync.Mutex
	routesByThread := map[string]*magpieStatusRoute{}
	quotas := []magpieQuotaCard{}
	ledger := []magpieUsageRequestRow{}
	gatewayDown := false

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		down := gatewayDown
		mu.Unlock()
		if down {
			http.Error(w, "gateway unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/magpie/route":
			sid := r.URL.Query().Get("session")
			mu.Lock()
			rt := routesByThread[sid]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"session": sid, "route": rt})
		case "/v1/magpie/quotas":
			mu.Lock()
			qCopy := append([]magpieQuotaCard(nil), quotas...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"data": qCopy})
		case "/v1/magpie/usage/requests":
			mu.Lock()
			lCopy := append([]magpieUsageRequestRow(nil), ledger...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"rows": lCopy})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()

	codexHome := t.TempDir()
	authPath := filepath.Join(codexHome, "auth.json")
	if err := os.WriteFile(authPath, []byte(`{"account":"acct-A"}`), 0600); err != nil {
		t.Fatal(err)
	}

	provider := newCodexStatusLineProvider(codexStatusLineConfig{
		SessionID:  "sess-join",
		RunToken:   "run-1",
		Mode:       "magpie",
		Connection: "caller",
		CodexHome:  codexHome,
		MagpieURL:  gw.URL,
		HomeDir:    "/Users/demo",
	})
	// Disable async server probe in unit test so we control account confirmation explicitly.
	provider.account.probeServer = nil

	// Helper to invoke MCP resources/read over stdio JSON-RPC.
	callMCP := func(req any) map[string]any {
		raw, _ := json.Marshal(req)
		var out bytes.Buffer
		if err := provider.serve(bytes.NewReader(append(raw, '\n')), &out); err != nil {
			t.Fatalf("serve error: %v", err)
		}
		var resp map[string]any
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("invalid jsonrpc reply: %v (%s)", err, out.String())
		}
		return resp
	}

	// Verify MCP handshake: initialize, tools/list, resources/list.
	initResp := callMCP(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	if initResp["error"] != nil {
		t.Fatalf("initialize error: %v", initResp)
	}
	toolsResp := callMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{}})
	toolsJSON, _ := json.Marshal(toolsResp)
	if !strings.Contains(string(toolsJSON), codexStatusLineResourceURI) {
		t.Fatalf("tools/list missing entrypoint URI: %s", toolsJSON)
	}

	readFooter := func(st codexStatusLineState) string {
		st.App = codexSLApp{CLIVersion: "0.174.0", DisplayMode: "standard"}
		warmStatusLine(t, provider, st)
		stRaw, _ := json.Marshal(st)
		resp := callMCP(map[string]any{
			"jsonrpc": "2.0",
			"id":      10,
			"method":  "resources/read",
			"params": map[string]any{
				"uri": codexStatusLineResourceURI,
				"_meta": map[string]json.RawMessage{
					codexStatusLineMetaKey: stRaw,
				},
			},
		})
		if resp["error"] != nil {
			t.Fatalf("resources/read returned error: %v", resp)
		}
		// Extract plain text by calling tools/call or parsing tree leaves.
		result := resp["result"].(map[string]any)
		contents := result["contents"].([]any)
		text := contents[0].(map[string]any)["text"].(string)
		var tree any
		if err := json.Unmarshal([]byte(text), &tree); err != nil {
			t.Fatalf("invalid UiTree JSON: %v", err)
		}
		return flattenUiTree(tree)
	}

	t1 := "01912345-6789-7abc-8def-0123456789ab"
	t2 := "01912345-6789-7abc-8def-0123456789cd"
	baseState := func(threadID, modelID, displayName string, ctxWin int64, ctxPct float64) codexStatusLineState {
		return codexStatusLineState{
			Config: codexSLConfig{StatuslineItems: []string{"model-with-reasoning", "current-dir", "thread-title"}},
			Account: codexSLAccount{RateLimits: []codexSLRateLimit{{
				LimitID:        "codex",
				PrimaryLimit:   &codexSLRateWindow{UsedPercent: 16, WindowMinutes: slInt(300)},
				SecondaryLimit: &codexSLRateWindow{UsedPercent: 62, WindowMinutes: slInt(10080)},
			}}},
			Thread: codexSLThread{
				ID:    threadID,
				Name:  slStr("Route review"),
				Agent: codexSLAgent{State: "ready"},
				Model: codexSLModel{
					DisplayName:    displayName,
					ID:             modelID,
					Provider:       "openai",
					ReasoningLevel: "high",
				},
				Workspace: codexSLWorkspace{CWD: "/Users/demo/dev/agent-harbor-workspace"},
				Usage: codexSLUsage{
					Context: codexSLContext{ContextWindowSize: slInt64(ctxWin), UsedPercentage: slFloat64(ctxPct)},
				},
			},
		}
	}

	// Step 1: Official model -> shows Codex 5h / 7d remaining.
	line := readFooter(baseState(t1, "gpt-6.2-sol", "GPT-6.2-Sol", 200000, 42))
	if !strings.Contains(line, "GPT-6.2-Sol high") || !strings.Contains(line, "Ctx 42%") || !strings.Contains(line, "Codex 5h 84% / 7d 38% left") {
		t.Fatalf("step 1 official wrong: %s", line)
	}

	// Step 2: Switch Official -> Third-party (openrouter/glm-5) BEFORE route arrives.
	// Model changes immediately; Ctx is — (window still stale 200000/42%); billing is Waiting for route.
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 200000, 42))
	if !strings.Contains(line, "GLM-5 high") || !strings.Contains(line, "Ctx —") || !strings.Contains(line, "Cache —") || !strings.Contains(line, "Waiting for route") {
		t.Fatalf("step 2 after /model wrong: %s", line)
	}

	// Step 3: Auxiliary route ("title") arrives -> MUST NOT confirm billing!
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 1, Time: time.Now(), Kind: "title", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200}
	quotas = []magpieQuotaCard{{Provider: "OpenRouter", Name: "default", Kind: "balance", Balance: "$4.20"}}
	mu.Unlock()
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 200000, 42))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("auxiliary route overwrote billing: %s", line)
	}

	// Step 4: Main route confirms openrouter/glm-5 + new context window arrives -> shows OpenRouter $4.20 balance!
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 2, Time: time.Now(), Kind: "main", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200}
	mu.Unlock()
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 128000, 21))
	if !strings.Contains(line, "Ctx 21%") || !strings.Contains(line, "OpenRouter $4.20 balance") {
		t.Fatalf("step 4 confirmed third-party wrong: %s", line)
	}

	// Step 5: Switch Third-party A -> Third-party B (deepseek/deepseek-chat) with ¥ currency and no balance first.
	line = readFooter(baseState(t1, "deepseek/deepseek-chat", "DeepSeek", 128000, 21))
	if !strings.Contains(line, "Waiting for route") || strings.Contains(line, "OpenRouter") {
		t.Fatalf("step 5 A->B leaked old provider: %s", line)
	}
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 3, Time: time.Now(), Kind: "", Asked: "deepseek/deepseek-chat", Model: "deepseek/deepseek-chat", Done: true, Status: 200}
	mu.Unlock()
	// No DeepSeek balance card yet -> DeepSeek balance —
	line = readFooter(baseState(t1, "deepseek/deepseek-chat", "DeepSeek", 128000, 25))
	if !strings.Contains(line, "deepseek balance —") {
		t.Fatalf("step 5 no balance card wrong: %s", line)
	}
	// Add DeepSeek ¥12.50 balance card -> refresh cache and verify currency preserved.
	mu.Lock()
	quotas = append(quotas, magpieQuotaCard{Provider: "DeepSeek", Name: "key-cn", Kind: "balance", Balance: "¥12.50"})
	mu.Unlock()
	provider.magpie.SetQuotas(quotas)
	line = readFooter(baseState(t1, "deepseek/deepseek-chat", "DeepSeek", 128000, 25))
	if !strings.Contains(line, "DeepSeek ¥12.50 balance") {
		t.Fatalf("step 5 currency wrong: %s", line)
	}

	// Step 6: Same-model round-trip back to A (openrouter/glm-5) -> MUST NOT reuse route ID 2!
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 2, Time: time.Now().Add(-time.Minute), Kind: "main", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200}
	mu.Unlock()
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 128000, 25))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("A->B->A reused stale route ID 2: %s", line)
	}

	// Step 7: Multi-key disambiguation on OpenRouter (2 distinct keys: key-a $4.20, key-b $99.00).
	mu.Lock()
	quotas = []magpieQuotaCard{
		{Provider: "OpenRouter", Name: "key-a", Kind: "balance", Balance: "$4.20"},
		{Provider: "OpenRouter", Name: "key-b", Kind: "balance", Balance: "$99.00"},
	}
	routesByThread[t1] = &magpieStatusRoute{ID: 4, Time: time.Now(), Kind: "main", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200}
	ledger = nil
	mu.Unlock()
	provider.magpie.SetQuotas(quotas)
	// Without ledger attribution -> MUST show unknown balance!
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 128000, 30))
	if !strings.Contains(line, "OpenRouter balance —") {
		t.Fatalf("multi-key guessed without ledger attribution: %s", line)
	}
	// With matching route_id + session in ledger -> shows exact wallet ($99.00)!
	mu.Lock()
	ledger = []magpieUsageRequestRow{{RouteID: 4, Session: t1, Provider: "OpenRouter", ProviderKeyName: "key-b", Status: 200}}
	mu.Unlock()
	provider.magpie.SetRequests(ledger)
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 128000, 30))
	if !strings.Contains(line, "OpenRouter $99.00 balance") {
		t.Fatalf("multi-key ledger attribution failed: %s", line)
	}

	// Step 8: Routing group fallback (group/fast -> member 1 openrouter fails, member 2 deepseek answers).
	line = readFooter(baseState(t1, "group/fast", "group/fast", 128000, 30))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("routing group before request should wait: %s", line)
	}
	mu.Lock()
	quotas = append(quotas, magpieQuotaCard{Provider: "DeepSeek", Name: "key-cn", Kind: "balance", Balance: "¥12.50"})
	routesByThread[t1] = &magpieStatusRoute{ID: 5, Time: time.Now(), Kind: "main", Asked: "group/fast", Group: "fast", Model: "deepseek/deepseek-chat", Done: true, Status: 200}
	mu.Unlock()
	provider.magpie.SetQuotas(quotas)
	line = readFooter(baseState(t1, "group/fast", "group/fast", 128000, 35))
	if !strings.Contains(line, "DeepSeek ¥12.50 balance") {
		t.Fatalf("routing group fallback member not reflected: %s", line)
	}

	// Step 9: Switch to another thread (t2) -> t1's route must NEVER leak to t2!
	line = readFooter(baseState(t2, "group/fast", "group/fast", 128000, 10))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("thread t1 route leaked into thread t2: %s", line)
	}

	// Step 10: Gateway restart (route ID resets from 5 to 1 with newer timestamp) accepted!
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 1, Time: time.Now().Add(2 * time.Second), Kind: "main", Asked: "group/fast", Group: "fast", Model: "deepseek/deepseek-chat", Done: true, Status: 200}
	mu.Unlock()
	line = readFooter(baseState(t1, "group/fast", "group/fast", 128000, 36))
	if !strings.Contains(line, "DeepSeek ¥12.50 balance") {
		t.Fatalf("gateway restart route ID reset was rejected: %s", line)
	}

	// Step 11: Gateway offline / 503 does not fail resources/read.
	mu.Lock()
	gatewayDown = true
	mu.Unlock()
	line = readFooter(baseState(t2, "openrouter/glm-5", "GLM-5", 128000, 12))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("gateway outage broke rendering: %s", line)
	}

	// Step 12: Returning to Official restores the per-account quota segment.
	line = readFooter(baseState(t1, "gpt-6.2-sol", "GPT-6.2-Sol", 200000, 40))
	if !strings.Contains(line, "Codex 5h 84% / 7d 38% left") {
		t.Fatalf("switch back to official failed: %s", line)
	}
}

func TestCodexStatusLineMagpieFirstRouteBetweenReads(t *testing.T) {
	tracker := newCodexMagpieTracker("http://127.0.0.1:3425")
	oldRead := time.Now()
	newRead := oldRead.Add(time.Second)
	requestAt := oldRead.Add(200 * time.Millisecond)
	tracker.selectModel(statusLineSelection{thread: "thread", model: "a/model"}, time.Time{})
	tracker.IngestRoute("thread", magpieStatusRoute{ID: 5, Time: oldRead, Kind: "main", Asked: "a/model", Model: "a/model"})
	route := magpieStatusRoute{ID: 6, Time: requestAt, Kind: "main", Asked: "group/new", Model: "a/model"}
	tracker.IngestRoute("thread", route) // The old A poll sees the first B route.
	if view := tracker.Snapshot("thread", "a/model"); view.ConfirmedID != 5 {
		t.Fatalf("B was attributed to A: %+v", view)
	}
	tracker.selectModel(statusLineSelection{thread: "thread", model: "group/new", switchedAt: newRead}, oldRead)

	ambiguous := magpieStatusRoute{ID: 6, Time: requestAt, Kind: "main", Group: "new", Model: "b/model"}
	tracker.IngestRoute("thread", ambiguous)
	if view := tracker.Snapshot("thread", "group/new"); !view.Waiting {
		t.Fatalf("an ambiguous pre-observation route was attributed: %+v", view)
	}
	tracker.IngestRoute("thread", route)
	if view := tracker.Snapshot("thread", "group/new"); view.Waiting || view.ConfirmedID != 6 {
		t.Fatalf("the first explicitly matched new route was lost: %+v", view)
	}

	tracker.selectModel(statusLineSelection{thread: "thread", model: "a/model", switchedAt: newRead.Add(time.Second)}, newRead)
	tracker.IngestRoute("thread", magpieStatusRoute{ID: 8, Time: requestAt, Kind: "main", Asked: "a/model", Model: "a/model"})
	if view := tracker.Snapshot("thread", "a/model"); !view.Waiting {
		t.Fatalf("an old A route was attributed to the second A selection: %+v", view)
	}
}

func TestCodexStatusLineSharedBalanceMultiKeyWalletDeduplication(t *testing.T) {
	quotas := []magpieQuotaCard{
		{Provider: "OpenRouter", Name: "key-1", Kind: "balance", Balance: "$12.00"},
		{Provider: "OpenRouter", Name: "key-2", Kind: "balance", Balance: "$12.00", SharedBalance: "key-1"},
	}
	view := resolveMagpieBillingView("openrouter", 7, "thread-1", quotas, nil)
	if view.BalanceText != "$12.00" {
		t.Fatalf("shared-balance keys should resolve to single wallet: %+v", view)
	}
}

func TestCodexStatusLineStoppedSessionEditAndParallelPanesIsolation(t *testing.T) {
	stubStatusLineCapability(t)
	service, root := profileFixture(t)
	herdrSrv := startFakeHerdrServer(t, root)
	t.Setenv("HERDR_SOCKET_PATH", herdrSrv.socket)
	profileA, profileB := mustProfile(t, service, "A"), mustProfile(t, service, "B")
	bindingA, bindingB := bindingFor(profileA), bindingFor(profileB)
	project := t.TempDir()

	// Create a stopped Codex session with default Inherit, then edit it to Harbor via SaveSessionCodexOptions.
	rec, err := createSessionIntent(sessionDraft{Client: "codex", Profile: &bindingA, Connection: "local", Directory: project}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	view, err := service.Get(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.CodexOptions != nil {
		t.Fatalf("new session should default to Inherit (nil): %+v", view.CodexOptions)
	}
	if err := service.SaveSessionCodexOptions(view, codexOptions{StatusLine: "harbor"}); err != nil {
		t.Fatalf("SaveSessionCodexOptions failed: %v", err)
	}
	updated, err := getSession(rec.ID)
	if err != nil || updated.CodexOptions == nil || updated.CodexOptions.StatusLine != "harbor" {
		t.Fatalf("stopped session did not persist StatusLine=harbor: %+v %v", updated.CodexOptions, err)
	}
	// Editing Profile A session does not affect Profile B defaults.
	envB, err := service.ProfileEnvironment(bindingB)
	if err != nil || !envB.CodexOptions.empty() {
		t.Fatalf("Profile B inherited Profile A options: %+v %v", envB.CodexOptions, err)
	}

	// Two parallel panes sharing the same Profile and Magpie gateway keep thread routes isolated.
	var mu sync.Mutex
	routes := map[string]*magpieStatusRoute{
		"01912345-6789-7abc-8def-0123456789aa": {ID: 10, Time: time.Now(), Kind: "main", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200},
		"01912345-6789-7abc-8def-0123456789bb": {ID: 11, Time: time.Now(), Kind: "main", Asked: "deepseek/deepseek-chat", Model: "deepseek/deepseek-chat", Done: true, Status: 200},
	}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/magpie/route":
			sid := r.URL.Query().Get("session")
			mu.Lock()
			rt := routes[sid]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"session": sid, "route": rt})
		case "/v1/magpie/quotas":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []magpieQuotaCard{
				{Provider: "OpenRouter", Name: "k1", Kind: "balance", Balance: "$4.20"},
				{Provider: "DeepSeek", Name: "k2", Kind: "balance", Balance: "¥12.50"},
			}})
		}
	}))
	defer gw.Close()

	pane1 := newCodexStatusLineProvider(codexStatusLineConfig{SessionID: "p1", RunToken: "r1", Mode: "magpie", Connection: "api", MagpieURL: gw.URL})
	pane2 := newCodexStatusLineProvider(codexStatusLineConfig{SessionID: "p2", RunToken: "r2", Mode: "magpie", Connection: "api", MagpieURL: gw.URL})
	st1 := codexStatusLineState{
		Thread: codexSLThread{
			ID: "01912345-6789-7abc-8def-0123456789aa", Name: slStr("Pane A"),
			Model: codexSLModel{DisplayName: "GLM-5", ID: "openrouter/glm-5", Provider: "agent_harbor_magpie"},
		},
	}
	st2 := codexStatusLineState{
		Thread: codexSLThread{
			ID: "01912345-6789-7abc-8def-0123456789bb", Name: slStr("Pane B"),
			Model: codexSLModel{DisplayName: "DeepSeek", ID: "deepseek/deepseek-chat", Provider: "agent_harbor_magpie"},
		},
	}
	warmStatusLine(t, pane1, st1)
	warmStatusLine(t, pane2, st2)
	line1 := flattenUiTree(pane1.render(st1))
	line2 := flattenUiTree(pane2.render(st2))
	if !strings.Contains(line1, "OpenRouter $4.20 balance") || strings.Contains(line1, "DeepSeek") {
		t.Fatalf("pane 1 billing wrong: %s", line1)
	}
	if !strings.Contains(line2, "DeepSeek ¥12.50 balance") || strings.Contains(line2, "OpenRouter") {
		t.Fatalf("pane 2 billing wrong: %s", line2)
	}
	// Stale out-of-order response (ID 3 < ID 10 with older timestamp) must not overwrite pane 1.
	pane1.magpie.IngestRoute(st1.Thread.ID, magpieStatusRoute{
		ID: 3, Time: time.Now().Add(-time.Minute), Kind: "main", Asked: "openrouter/glm-5", Model: "deepseek/deepseek-chat",
	})
	line1After := flattenUiTree(pane1.render(st1))
	if !strings.Contains(line1After, "OpenRouter $4.20 balance") {
		t.Fatalf("stale older route overwrote pane 1: %s", line1After)
	}
}

func finishStatusLineRead[T any](t *testing.T, read *statusLineRead[T]) {
	t.Helper()
	if read.done == nil {
		return
	}
	select {
	case read.value = <-read.done:
		read.key, read.done = read.pendingKey, nil
	case <-time.After(2 * time.Second):
		t.Fatal("background status line read timed out")
	}
}

func warmStatusLine(t *testing.T, provider *codexStatusLineProvider, state codexStatusLineState) {
	t.Helper()
	finish := func() {
		finishStatusLineRead(t, &provider.rolloutRead)
		finishStatusLineRead(t, &provider.accountRead)
		finishStatusLineRead(t, &provider.billingRead)
	}
	finish()
	provider.render(state)
	finish()
}

func flattenUiTree(node any) string {
	switch v := node.(type) {
	case string:
		return v
	case map[string]any:
		typ, _ := v["type"].(string)
		children, _ := v["children"].([]any)
		var parts []string
		for _, c := range children {
			if s := flattenUiTree(c); s != "" {
				parts = append(parts, s)
			}
		}
		if typ == "row" {
			gap := 0
			if props, ok := v["props"].(map[string]any); ok {
				if g, ok := props["gap"].(float64); ok {
					gap = int(g)
				} else if g, ok := props["gap"].(int); ok {
					gap = g
				}
			}
			return strings.Join(parts, strings.Repeat(" ", gap))
		}
		return strings.Join(parts, "")
	}
	return ""
}

func TestCodexStatusLineAccountReselectExpiredLeavesGeneration(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	s := session{ID: "session", RunToken: "retry", CLI: "codex", Mode: "local",
		CodexOptions: &codexOptions{StatusLine: "harbor"}, Profile: &profileBinding{WorkspaceID: "workspace"}}
	counter, err := openStatusLineAccountGeneration(root, s.Profile.WorkspaceID, s.ID, s.RunToken, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Munmap(counter)
	c := codexFixtureCredential("user", "a", "fixture", 1)
	writeAccountFixture(t, filepath.Join(home, "auth.json"), c)
	seedCodexAccountRegistry(t, home, "user::a", c, codexFixtureCredential("user", "b", "fixture", 4102444800))
	for _, tc := range []struct {
		key      string
		replaced bool
	}{{"user::a", false}, {"user::b", true}} {
		mask, finish, err := prepareStatusLineAccountChange([]session{s})
		if err != nil {
			t.Fatal(err)
		}
		env := profileClientEnvironment{Home: home}
		before, err := readCodexAuthFile(filepath.Join(home, "auth.json"))
		if err != nil {
			t.Fatal(err)
		}
		unchanged, err := commitCodexAccountSwitch(t.Context(), env, codexAccountRequest{Action: "switch"}, tc.key, mask, "")
		// Model an unconfirmed running window after the switch or a rejected renewal.
		finish([]accountSessionOutcome{{ID: s.ID, State: "not confirmed"}}, unchanged)
		if err != nil || (counter.load()%2 != 0) != tc.replaced || (before.verify(filepath.Join(home, "auth.json")) != nil) != tc.replaced {
			t.Fatalf("switch to %s: generation %d, replaced=%v, err=%v", tc.key, counter.load(), tc.replaced, err)
		}
	}
}
