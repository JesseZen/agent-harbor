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
	"os/exec"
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
		for _, want := range []string{"name: agent-harbor", "ah new --pane", "ah resume --pane", "ah stop-session --yes", "herdr_bin", "agent prompt", "agent read"} {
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

func TestResumePaneGuardsAndHappyPath(t *testing.T) {
	const conversation = "01912345-6789-7abc-8def-0123456789ab"
	b := newTestBridge(t)
	bridgeRoot := filepath.Join(b.root, "bridge")
	if err := os.MkdirAll(bridgeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureHome(bridgeRoot); err != nil {
		t.Fatal(err)
	}
	srv := startFakeHerdrServer(t, bridgeRoot)

	// Create an isolated profile and enable hooks in its Codex home.
	out, err := b.command("profiles", "new", "ResumeTest")
	if err != nil {
		t.Fatal(out, err)
	}
	var prof profile
	if err := json.Unmarshal([]byte(out), &prof); err != nil {
		t.Fatal(err)
	}
	codexHome := prof.Clients[0].Home
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("[features]\nhooks = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binding, err := bindingOf(prof, "codex")
	if err != nil {
		t.Fatal(err)
	}

	argsLog := filepath.Join(b.root, "herdr-resume-calls.log")
	herdrBin := filepath.Join(b.root, "bin", "fake-herdr")
	wrapperDir := filepath.Join(bridgeRoot, "herdr", "bin")
	if err := os.MkdirAll(wrapperDir, 0700); err != nil {
		t.Fatal(err)
	}
	wrapperPath := filepath.Join(wrapperDir, "herdr")
	if err := os.WriteFile(wrapperPath, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	// Fake herdr handles integration status, agent resume-command, and plugin pane open
	// (acknowledging AGENT_HARBOR_BRIDGE_RECOVERY_RESULT just like launch.go does).
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
if [ "$1" = "integration" ] && [ "$2" = "status" ]; then
  printf 'codex: current\n'
  exit 0
fi
if [ "$1" = "agent" ] && [ "$2" = "resume-command" ]; then
  printf '{"version":1,"kind":"codex","argv":["codex","resume","%s"]}\n'
  exit 0
fi
if [ "$1" = "plugin" ] && [ "$2" = "pane" ] && [ "$3" = "open" ]; then
  prev=""
  for arg in "$@"; do
    if [ "$prev" = "--env" ]; then
      case "$arg" in
        AGENT_HARBOR_BRIDGE_RECOVERY_RESULT=*)
          rpath="${arg#AGENT_HARBOR_BRIDGE_RECOVERY_RESULT=}"
          printf '{}' > "$rpath"
          ;;
      esac
    fi
    prev="$arg"
  done
  printf '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p12","tab_id":"w1:t1"}}}}\n'
  exit 0
fi
exit 0
`, argsLog, conversation)
	if err := os.WriteFile(herdrBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	b.env = append(b.env,
		"AGENT_HARBOR_HERDR_BIN="+herdrBin,
		"HERDR_SOCKET_PATH="+srv.socket,
		"HERDR_PANE_ID=w1:p1",
	)

	now := time.Now().UTC()
	stoppedOK := session{
		Version:              3,
		ID:                   "11111111111111111111111111111111",
		Name:                 "review-session",
		WorkingDirectory:     b.project,
		CLI:                  "codex",
		Mode:                 "local",
		Profile:              &binding,
		Started:              true,
		Recovery:             "ready",
		CodexSessionID:       conversation,
		ConversationIDSource: "captured",
		CodexHome:            codexHome,
		LastStartedAt:        &now,
		LastExitAt:           &now,
		Conversation: &conversationEvidence{
			Reference:      herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: conversation},
			Provenance:     "herdr-pane-observation",
			ObservedAt:     now,
			Pane:           "w1:p2",
			SocketIdentity: "sock-id",
			RunToken:       "run-1",
			Status:         "observed",
		},
	}
	conflicted := stoppedOK
	conflicted.ID = "22222222222222222222222222222222"
	conflicted.ReportedCodexID = "01912345-6789-7abc-8def-999999999999"

	archived := stoppedOK
	archived.ID = "33333333333333333333333333333333"
	archived.Archived = true

	missingID := stoppedOK
	missingID.ID = "44444444444444444444444444444444"
	missingID.CodexSessionID = ""
	missingID.Conversation = nil
	missingID.Recovery = "needs_id"

	data, err := json.Marshal([]session{stoppedOK, conflicted, archived, missingID})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bridgeRoot, "sessions.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := setSessionOrgState(bridgeRoot, archived.ID, sessionOrgState{Archived: true}); err != nil {
		t.Fatal(err)
	}

	// Flag and safety gate rejections.
	if out, err := b.command("resume", "--json", stoppedOK.ID); err == nil || !strings.Contains(out, "--pane") {
		t.Fatalf("expected --json without --pane rejection, got: %s %v", out, err)
	}
	if out, err := b.command("resume", "--pane", "--json", stoppedOK.ID); err == nil || !strings.Contains(out, "--yes") || !strings.Contains(out, "syntax only") {
		t.Fatalf("expected --yes and query uncertainty disclosure, got: %s %v", out, err)
	}
	if out, err := b.command("resume", "--pane", "--override-instance", "why", "--yes", stoppedOK.ID); err == nil || !strings.Contains(out, "--override-instance") {
		t.Fatalf("expected --override-instance rejection, got: %s %v", out, err)
	}
	if out, err := b.command("resume", "--pane", "--yes", "--json", conflicted.ID); err == nil || !strings.Contains(out, "conflict") {
		t.Fatalf("expected conflict rejection, got: %s %v", out, err)
	}
	if out, err := b.command("resume", "--pane", "--yes", "--json", archived.ID); err == nil || !strings.Contains(out, "archived") {
		t.Fatalf("expected archived rejection, got: %s %v", out, err)
	}
	if out, err := b.command("resume", "--pane", "--yes", "--json", missingID.ID); err == nil || !strings.Contains(out, "Conversation identity") {
		t.Fatalf("expected missing ID rejection, got: %s %v", out, err)
	}

	// Happy path: split, no-focus, wait, yes, json.
	srv.setPane("w1:p12", true)
	srv.setAgents([]herdrAgent{{
		Pane:             "w1:p12",
		Tab:              "w1:t1",
		Client:           "codex",
		Activity:         "idle",
		InteractiveReady: true,
	}})
	out, err = b.command(
		"resume", "--pane",
		"--placement", "split",
		"--direction", "right",
		"--no-focus",
		"--wait",
		"--yes",
		"--json",
		stoppedOK.ID,
	)
	if err != nil {
		t.Fatalf("resume --pane failed: %s %v", out, err)
	}
	var got newSessionOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid resume JSON %q: %v", out, err)
	}
	if got.SessionID != stoppedOK.ID || got.ConversationID != conversation || got.PaneID != "w1:p12" || got.TabID != "w1:t1" || got.HerdrBin != wrapperPath || !got.Ready || got.AgentStatus != "idle" || !got.InteractiveReady {
		t.Fatalf("unexpected resume JSON output: %+v", got)
	}
	logged, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(logged)
	for _, want := range []string{
		"plugin pane open",
		"AGENT_HARBOR_BRIDGE_ACTION=query",
		"AGENT_HARBOR_BRIDGE_RECOVERY_FINGERPRINT=",
		"--placement split",
		"--direction right",
		"--target-pane w1:p1",
		"--no-focus",
		"pane rename w1:p12 review-session",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing %q in herdr resume calls:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "tab rename") {
		t.Fatalf("split resume should not rename existing tab:\n%s", calls)
	}
}

func TestStopSessionYesAndJSONFlags(t *testing.T) {
	b := newTestBridge(t)
	if out, err := b.command("stop-session", "--json", "0123456789abcdef0123456789abcdef"); err == nil || !strings.Contains(out, "--yes") {
		t.Fatalf("expected --yes requirement for stop-session --json, got: %s %v", out, err)
	}
	// Verify stop-session --yes --json parses flags and stops an active group cleanly.
	native, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.root, "bin", "codex"), native, 0700); err != nil {
		t.Fatal(err)
	}
	b.env = append(b.env, "BRIDGE_STUB_HOLD=1")
	cmd := exec.Command(os.Args[0], "-test.run=^TestBridgeProcess$", "--", "new", "--dir", b.project)
	cmd.Env = b.env
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		input.Close()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(5 * time.Second)
	var id string
	for time.Now().Before(deadline) {
		records := b.sessions()
		if len(records) == 1 && records[0].ProcessGroup > 1 {
			id = records[0].ID
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if id == "" {
		t.Fatal("stub codex session never started")
	}
	out, err := b.command("stop-session", "--yes", "--json", id)
	if err != nil {
		t.Fatalf("stop-session --yes --json failed: %s %v", out, err)
	}
	var got stopSessionOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid stop JSON %q: %v", out, err)
	}
	if got.SessionID != id || !got.Stopped {
		t.Fatalf("unexpected stop output: %+v", got)
	}
}

func TestPrepareManagedPaneResumeRejectsChangedReviewedSelection(t *testing.T) {
	const conversation = "01912345-6789-7abc-8def-0123456789ab"
	root := tempRoot(t)
	bridgeRoot := filepath.Join(root, "bridge")
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(bridgeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureHome(bridgeRoot); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", bridgeRoot)
	srv := startFakeHerdrServer(t, bridgeRoot)

	prof, err := (harborService{}).CreateProfile(profileCreateRequest{Name: "SelectionRace", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	codexHome := prof.Clients[0].Home
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("[features]\nhooks = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binding, err := bindingOf(prof, "codex")
	if err != nil {
		t.Fatal(err)
	}

	herdrBin := filepath.Join(root, "fake-herdr")
	if err := os.WriteFile(herdrBin, []byte("#!/bin/sh\nif [ \"$1\" = \"integration\" ]; then printf 'codex: current\\n'; exit 0; fi\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	s := session{
		Version:              3,
		ID:                   "55555555555555555555555555555555",
		Name:                 "api-magpie-session",
		WorkingDirectory:     project,
		CLI:                  "codex",
		Mode:                 "magpie",
		CodexConnection:      "api",
		InstanceID:           "managed",
		MagpieURL:            "http://127.0.0.1:3437",
		MagpieModel:          "aihub/gpt-6.2-sol",
		Profile:              &binding,
		Started:              true,
		Recovery:             "ready",
		CodexSessionID:       conversation,
		ConversationIDSource: "captured",
		CodexHome:            codexHome,
		LastStartedAt:        &now,
		LastExitAt:           &now,
		Conversation: &conversationEvidence{
			Reference:      herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: conversation},
			Provenance:     "herdr-pane-observation",
			ObservedAt:     now,
			Pane:           "w1:p2",
			SocketIdentity: "sock-id",
			RunToken:       "run-1",
			Status:         "observed",
		},
	}
	data, err := json.Marshal([]session{s})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bridgeRoot, "sessions.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	// Write initial Codex session profile reviewed by the user, then mutate it before prepareManagedPaneResume.
	profilePath := filepath.Join(codexHome, "agent-harbor-"+s.ID+".config.toml")
	if err := os.WriteFile(profilePath, []byte("# Agent Harbor session "+s.ID+"\nmodel = \"aihub/gpt-6.2-sol\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reviewedSel, err := readCodexSelection(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilePath, []byte("# Agent Harbor session "+s.ID+"\nmodel = \"other/model\"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HERDR_SOCKET_PATH", srv.socket)
	cli := managedHerdrCLI{Binary: herdrBin, Socket: srv.socket}
	if _, _, _, err := prepareManagedPaneResume(s.ID, cli, &s, &reviewedSel); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected changed Codex selection to be rejected, got: %v", err)
	}
}


