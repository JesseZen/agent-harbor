package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNormalizePaneLaunchOptions(t *testing.T) {
	got, err := normalizePaneLaunchOptions(paneLaunchOptions{})
	if err != nil || got.Placement != "tab" || got.Direction != "" || got.WaitTimeout != 30*time.Second {
		t.Fatalf("default options = %+v, %v", got, err)
	}
	got, err = normalizePaneLaunchOptions(paneLaunchOptions{Direction: "down"})
	if err != nil || got.Placement != "split" || got.Direction != "down" {
		t.Fatalf("direction implies split = %+v, %v", got, err)
	}
	got, err = normalizePaneLaunchOptions(paneLaunchOptions{TargetPane: "w1:p2"})
	if err != nil || got.Placement != "split" || got.Direction != "right" || got.TargetPane != "w1:p2" {
		t.Fatalf("target-pane implies split = %+v, %v", got, err)
	}
	for _, bad := range []paneLaunchOptions{
		{Placement: "overlay"},
		{Placement: "tab", Direction: "right"},
		{Placement: "tab", TargetPane: "w1:p1"},
		{Placement: "split", Direction: "left"},
		{Placement: "split", TargetPane: "w1:p1 bad"},
		{WaitTimeout: 500 * time.Millisecond},
		{WaitTimeout: 301 * time.Second},
	} {
		if _, err := normalizePaneLaunchOptions(bad); err == nil {
			t.Fatalf("expected error for %+v", bad)
		}
	}
}

func TestSkillCommandOutputsFrontmatterAndWorkflow(t *testing.T) {
	b := newTestBridge(t)
	for _, arg := range []string{"--skill", "skill"} {
		out, err := b.command(arg)
		if err != nil {
			t.Fatalf("%s failed: %s %v", arg, out, err)
		}
		for _, want := range []string{"name: agent-harbor", "ah new --pane", "herdr_bin", "agent prompt", "agent read"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s output missing %q:\n%s", arg, want, out)
			}
		}
	}
}

func TestNewPaneJSONRequiresYesForMagpieAndFailsWithoutHerdr(t *testing.T) {
	b := newTestBridge(t)
	out, err := b.command("new", "--dir", b.project, "--json")
	if err == nil || !strings.Contains(out, "--pane") {
		t.Fatalf("expected --json without --pane error, got: %s %v", out, err)
	}
	out, err = b.command("new", "--pane", "--dir", b.project, "--json")
	if err == nil || !strings.Contains(out, "managed Herdr workspace") {
		t.Fatalf("expected missing managed Herdr error, got: %s %v", out, err)
	}
	if got := b.sessions(); len(got) != 0 {
		t.Fatalf("failed precheck left orphan session: %+v", got)
	}
}

type fakeHerdrServer struct {
	socket          string
	mu              sync.Mutex
	agents          []herdrAgent
	panes           map[string]bool
	transientErrors int
	ln              net.Listener
}

func startFakeHerdrServer(t *testing.T, root string) *fakeHerdrServer {
	t.Helper()
	configDir := filepath.Join(root, "herdr", "config", "herdr", "sessions", herdrSession)
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(configDir, "herdr.sock")
	if len(socket) >= 100 {
		// Mirror Harbor's managedConfigContext alias if test path is long.
		ctxPath, err := managedConfigContext(root)
		if err != nil {
			t.Fatal(err)
		}
		socket = filepath.Join(ctxPath, "herdr", "sessions", herdrSession, "herdr.sock")
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &fakeHerdrServer{
		socket: socket,
		panes:  map[string]bool{"w1:p1": true},
		ln:     ln,
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handle(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return srv
}

func (s *fakeHerdrServer) setAgents(agents []herdrAgent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agents = append([]herdrAgent(nil), agents...)
}

func (s *fakeHerdrServer) setPane(id string, exists bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if exists {
		s.panes[id] = true
	} else {
		delete(s.panes, id)
	}
}

func (s *fakeHerdrServer) handle(conn net.Conn) {
	defer conn.Close()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return
	}
	var req struct {
		ID     string         `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if json.Unmarshal(line, &req) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transientErrors > 0 {
		s.transientErrors--
		_ = json.NewEncoder(conn).Encode(map[string]any{
			"id":    req.ID,
			"error": map[string]any{"code": "internal_busy"},
		})
		return
	}
	switch req.Method {
	case "agent.list":
		agents := s.agents
		if agents == nil {
			agents = []herdrAgent{}
		}
		_ = json.NewEncoder(conn).Encode(map[string]any{
			"id":     req.ID,
			"result": map[string]any{"agents": agents},
		})
	case "pane.get":
		paneID, _ := req.Params["pane_id"].(string)
		if s.panes[paneID] {
			_ = json.NewEncoder(conn).Encode(map[string]any{
				"id":     req.ID,
				"result": map[string]any{"pane": map[string]any{"pane_id": paneID, "terminal_id": "term-1"}},
			})
		} else {
			_ = json.NewEncoder(conn).Encode(map[string]any{
				"id":    req.ID,
				"error": map[string]any{"code": "pane_not_found"},
			})
		}
	}
}

func TestNewPaneLaunchPassesSplitNoFocusAndOutputsJSON(t *testing.T) {
	b := newTestBridge(t)
	bridgeRoot := filepath.Join(b.root, "bridge")
	if err := os.MkdirAll(bridgeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureHome(bridgeRoot); err != nil {
		t.Fatal(err)
	}
	srv := startFakeHerdrServer(t, bridgeRoot)

	// Fake herdr CLI records invocations and adds the new pane + idle agent on open.
	argsLog := filepath.Join(b.root, "herdr-calls.log")
	herdrBin := filepath.Join(b.root, "bin", "fake-herdr")
	wrapperDir := filepath.Join(bridgeRoot, "herdr", "bin")
	if err := os.MkdirAll(wrapperDir, 0700); err != nil {
		t.Fatal(err)
	}
	wrapperPath := filepath.Join(wrapperDir, "herdr")
	if err := os.WriteFile(wrapperPath, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
case "$1 $2 $3" in
  "integration status ")
    printf 'codex: current\n'
    exit 0
    ;;
  "integration install codex")
    exit 0
    ;;
  "plugin pane open")
    printf '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p9","tab_id":"w1:t1"}}}}\n'
    exit 0
    ;;
  "pane rename "*)
    exit 0
    ;;
  "tab rename "*)
    exit 0
    ;;
esac
exit 0
`, argsLog)
	if err := os.WriteFile(herdrBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	srv.setPane("w1:p9", true)

	// Fake codex-auth (signed-out API-only) and fake codex app-server config pipe.
	selector := filepath.Join(b.root, "account-selector")
	if err := os.WriteFile(selector, []byte("#!/bin/sh\nprintf '%s\\n' '{\"schema_version\":1,\"accounts\":[]}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	writeNativeClientFixture(filepath.Join(b.root, "bin", "codex"), []byte(`#!/bin/sh
if [ "$1" = "login" ]; then
  echo 'Not logged in'
  exit 1
fi
if [ "$1" = "app-server" ]; then
  while IFS= read -r line; do
    case "$line" in
      *'"initialize"'*)
        printf '{"id":1,"result":{"codexHome":"%s"}}\n' "$CODEX_HOME"
        ;;
      *'"config/read"'*)
        printf '{"id":2,"result":{"config":{"model_provider":"agent_harbor_magpie","sandbox_mode":"workspace-write"},"origins":{},"layers":[]}}\n'
        ;;
      *'"configRequirements/read"'*)
        printf '{"id":3,"result":{"requirements":{}}}\n'
        ;;
    esac
  done
  exit 0
fi
exit 0
`), 0700)

	// Fake verified Magpie gateway advertising aihub/gpt-6.2-sol with high reasoning and Responses Lite.
	helper := startFactsHelperProcess(t, tempRoot(t), map[string]string{"HOME": b.root, "XDG_CONFIG_HOME": filepath.Join(b.root, "config")})
	magpie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hello":
			fmt.Fprint(w, `{"name":"magpie","codex_caller_only":true,"codex_profile_isolation":true,"codex_responses_lite":true}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"aihub/gpt-6.2-sol","magpie_codex_responses_lite":true}]}`)
		case "/v1/codex/models":
			fmt.Fprint(w, `{"magpie_responses_format":"lite","models":[{"slug":"aihub/gpt-6.2-sol","use_responses_lite":true,"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]}]}`)
		default:
			magpieSelfReport(helper.pid(), "serve")(w, r)
		}
	}))
	defer magpie.Close()

	b.env = append(b.env,
		"AGENT_HARBOR_CODEX_AUTH_BIN="+selector,
		"AGENT_HARBOR_HERDR_BIN="+herdrBin,
		"HARBOR_FIXTURE_APP_SERVER=1",
		"HERDR_SOCKET_PATH="+srv.socket,
		"HERDR_PANE_ID=w1:p1",
	)
	if out, err := b.command("magpie", "bind", "--address", magpie.URL); err != nil {
		t.Fatal(out, err)
	}

	// Missing --yes with --json must fail without creating a session.
	out, err := b.command("new", "--pane", "--dir", b.project, "--connection", "magpie", "--model", "aihub/gpt-6.2-sol", "--json")
	if err == nil || !strings.Contains(out, "--yes") {
		t.Fatalf("expected --yes requirement, got: %s %v", out, err)
	}
	if len(b.sessions()) != 0 {
		t.Fatalf("session created before --yes confirmation")
	}

	srv.setAgents([]herdrAgent{{
		Pane:             "w1:p9",
		Tab:              "w1:t1",
		Client:           "codex",
		Activity:         "idle",
		InteractiveReady: true,
	}})

	// Full scriptable launch: omits --instance (single verified instance fallback), passes split/no-focus/wait/yes/json.
	out, err = b.command(
		"new", "--pane",
		"--dir", b.project,
		"--name", "codex-review",
		"--connection", "magpie",
		"--model", "aihub/gpt-6.2-sol",
		"--reasoning", "high",
		"--sandbox", "read-only",
		"--approval", "never",
		"--placement", "split",
		"--direction", "right",
		"--no-focus",
		"--wait",
		"--yes",
		"--json",
	)
	if err != nil {
		t.Fatalf("new --pane failed: %s %v", out, err)
	}
	var got newSessionOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON output %q: %v", out, err)
	}
	if got.PaneID != "w1:p9" || got.TabID != "w1:t1" || !got.Ready || got.AgentStatus != "idle" || !got.InteractiveReady {
		t.Fatalf("unexpected pane result: %+v", got)
	}
	if got.Model != "aihub/gpt-6.2-sol" || !got.ResponsesLite || got.ReasoningEffort != "high" || got.SandboxMode != "read-only" || got.ApprovalPolicy != "never" {
		t.Fatalf("unexpected session options in output: %+v", got)
	}
	if got.HerdrBin != wrapperPath {
		t.Fatalf("herdr_bin = %q, want %q", got.HerdrBin, wrapperPath)
	}

	logged, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(logged)
	for _, want := range []string{"plugin pane open", "--placement split", "--direction right", "--target-pane w1:p1", "--no-focus", "pane rename w1:p9 codex-review"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing %q in herdr calls:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "tab rename") {
		t.Fatalf("split placement should not rename existing tab:\n%s", calls)
	}
}

func TestWaitForOpenedPaneReadyBlockedAndStartError(t *testing.T) {
	root := tempRoot(t)
	bridgeRoot := filepath.Join(root, "bridge")
	if err := os.MkdirAll(bridgeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureHome(bridgeRoot); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", bridgeRoot)
	srv := startFakeHerdrServer(t, bridgeRoot)
	srv.setPane("w1:p5", true)
	srv.setAgents([]herdrAgent{{Pane: "w1:p5", Tab: "w1:t1", Client: "codex", Activity: "blocked"}})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := waitForOpenedPaneReady(ctx, srv.socket, "0123456789abcdef0123456789abcdef", "w1:p5", "codex", "")
	if err != nil {
		t.Fatalf("blocked should return structured warning, got err: %v", err)
	}
	if res.Ready || res.AgentStatus != "blocked" || res.Warning == "" {
		t.Fatalf("unexpected blocked result: %+v", res)
	}
	rawBlocked, err := json.Marshal(newSessionOutput{
		SessionID:        "0123456789abcdef0123456789abcdef",
		Name:             "blocked-review",
		Directory:        root,
		CLI:              "codex",
		Connection:       "local",
		PaneID:           res.PaneID,
		TabID:            "w1:t1",
		Ready:            res.Ready,
		AgentStatus:      res.AgentStatus,
		InteractiveReady: res.InteractiveReady,
		Warning:          res.Warning,
	})
	if err != nil {
		t.Fatal(err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(rawBlocked, &rawMap); err != nil {
		t.Fatal(err)
	}
	if readyVal, ok := rawMap["ready"]; !ok || readyVal != false {
		t.Fatalf("blocked JSON must explicitly include ready=false, got: %s", string(rawBlocked))
	}
	if irVal, ok := rawMap["interactive_ready"]; !ok || irVal != false {
		t.Fatalf("blocked JSON must explicitly include interactive_ready=false, got: %s", string(rawBlocked))
	}

	// Transient RPC failure on agent.list and pane.get must retry rather than report pane closure.
	srv.mu.Lock()
	srv.transientErrors = 2
	srv.mu.Unlock()
	srv.setAgents([]herdrAgent{{Pane: "w1:p5", Tab: "w1:t1", Client: "codex", Activity: "idle", InteractiveReady: true}})
	res, err = waitForOpenedPaneReady(ctx, srv.socket, "0123456789abcdef0123456789abcdef", "w1:p5", "codex", "")
	if err != nil || !res.Ready || res.AgentStatus != "idle" {
		t.Fatalf("expected retry across transient RPC errors to succeed, got: %+v, %v", res, err)
	}

	// Explicit pane_not_found must still report pane closure promptly.
	srv.setAgents(nil)
	srv.setPane("w1:p5", false)
	_, err = waitForOpenedPaneReady(ctx, srv.socket, "0123456789abcdef0123456789abcdef", "w1:p5", "codex", "")
	if err == nil || !strings.Contains(err.Error(), "closed before") {
		t.Fatalf("expected closed pane error on pane_not_found, got: %v", err)
	}

	srv.setPane("w1:p5", true)
	startErrFile := filepath.Join(bridgeRoot, "start-err.json")
	if err := reportPaneStartError(startErrFile, fmt.Errorf("Magpie catalog unavailable")); err != nil {
		t.Fatal(err)
	}
	srv.setAgents(nil)
	_, err = waitForOpenedPaneReady(ctx, srv.socket, "0123456789abcdef0123456789abcdef", "w1:p5", "codex", startErrFile)
	if err == nil || !strings.Contains(err.Error(), "Magpie catalog unavailable") {
		t.Fatalf("expected immediate start error, got: %v", err)
	}
}
