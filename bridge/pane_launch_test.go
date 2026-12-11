package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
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
		for _, want := range []string{
			"name: agent-harbor",
			"ah new --pane",
			"ah resume --pane",
			"ah stop-session --yes",
			"ah cli status --json",
			"ah models --client agy",
			"--client agy",
			"--permission-mode",
			"--context-window",
			"herdr_bin",
			"agent prompt",
			"agent read",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s output missing %q:\n%s", arg, want, out)
			}
		}
		if strings.Contains(out, "aihub/gpt-6.2-sol") {
			t.Fatalf("%s output must not hardcode aihub/gpt-6.2-sol:\n%s", arg, out)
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
	integrations    []clientCapability
	panes           map[string]bool
	tabs            map[string]string
	program         codexProgramStatus
	revision        uint64
	foreground      map[string]int
	transientErrors int
	paneGetErrors   int
	paneLabels      map[string]string
	tabLabels       map[string]string
	paneRead        func()
	subscribe       func(net.Conn)
	rename          func(string, map[string]any) bool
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

func (s *fakeHerdrServer) setIntegrations(integrations []clientCapability) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.integrations = append([]clientCapability(nil), integrations...)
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
	case "agent.rename", "pane.rename", "tab.rename":
		if s.rename == nil {
			return
		}
		reply := map[string]any{"id": req.ID, "result": map[string]any{}}
		if !s.rename(req.Method, req.Params) {
			reply = map[string]any{"id": req.ID, "error": map[string]any{"code": "internal_busy"}}
		}
		_ = json.NewEncoder(conn).Encode(reply)
	case "tab.get":
		tabID, _ := req.Params["tab_id"].(string)
		_ = json.NewEncoder(conn).Encode(map[string]any{
			"id": req.ID, "result": map[string]any{"tab": map[string]any{"tab_id": tabID, "label": s.tabLabels[tabID]}},
		})
	case "events.subscribe":
		_ = json.NewEncoder(conn).Encode(map[string]any{"id": req.ID, "result": map[string]any{}})
		subscribe := s.subscribe
		s.mu.Unlock()
		if subscribe != nil {
			subscribe(conn)
		}
		_, _ = conn.Read(make([]byte, 1))
		s.mu.Lock()
	case "agent.list":
		agents := s.agents
		if agents == nil {
			agents = []herdrAgent{}
		}
		_ = json.NewEncoder(conn).Encode(map[string]any{
			"id":     req.ID,
			"result": map[string]any{"agents": agents},
		})
	case "integration.list":
		items := s.integrations
		if items == nil {
			items = []clientCapability{}
		}
		_ = json.NewEncoder(conn).Encode(map[string]any{
			"id":     req.ID,
			"result": map[string]any{"integrations": items},
		})
	case "pane.process_info":
		paneID, _ := req.Params["pane_id"].(string)
		if group := s.foreground[paneID]; group != 0 {
			_ = json.NewEncoder(conn).Encode(map[string]any{"id": req.ID, "result": map[string]any{
				"process_info": map[string]any{"pane_id": paneID, "foreground_process_group_id": group},
			}})
		}
	case "pane.get":
		if s.paneRead != nil {
			s.paneRead()
		}
		if s.paneGetErrors > 0 {
			s.paneGetErrors--
			_ = json.NewEncoder(conn).Encode(map[string]any{"id": req.ID, "error": map[string]any{"code": "internal_busy"}})
			return
		}
		paneID, _ := req.Params["pane_id"].(string)
		if s.panes[paneID] {
			pane := map[string]any{"pane_id": paneID, "terminal_id": "term-1", "tab_id": s.tabs[paneID]}
			if s.paneLabels != nil {
				pane["label"] = s.paneLabels[paneID]
			}
			if s.tabLabels != nil {
				pane["tab_custom_label"] = s.tabLabels[s.tabs[paneID]]
			}
			for _, agent := range s.agents {
				if agent.Pane == paneID && (agent.Reference != nil || s.foreground != nil) {
					if s.foreground != nil {
						pane["agent_status"], pane["workspace_id"] = agent.Activity, agent.Workspace
					}
					pane["agent"] = agent.Client
					if s.revision != 0 {
						pane["codex_program"], pane["revision"] = s.program, s.revision
					}
					pane["agent_session"] = agent.Reference
					break
				}
			}
			_ = json.NewEncoder(conn).Encode(map[string]any{
				"id":     req.ID,
				"result": map[string]any{"pane": pane},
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

	// The empty account pool selects API-only; fake the Codex App Server config pipe.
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

	// Full scriptable launch: omits --instance (single verified instance fallback), passes split/no-focus/yes/json.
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
	if got.PaneID != "w1:p9" || got.TabID != "w1:t1" {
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

func TestHarborPaneStartupConfirmationCancellation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	for _, state := range []string{"cancelled", "expired", "committed", "failed"} {
		t.Run(state, func(t *testing.T) {
			timeout := 5 * time.Second
			if state == "expired" {
				timeout = -time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			path, args, err := preparePaneLaunchResult(ctx, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			defer removePaneLaunchResult(path)
			for i := 1; i < len(args); i += 2 {
				key, value, _ := strings.Cut(args[i], "=")
				t.Setenv(key, value)
			}
			receipt, err := paneLaunchConfirmationFromEnv()
			if err != nil || receipt.path != path {
				t.Fatalf("receipt = %+v, %v", receipt, err)
			}
			if state == "failed" {
				t.Setenv("AGENT_HARBOR_BRIDGE_ACTION", "invalid")
				if err := herdrPane(); err == nil || err.Error() != "invalid pane action" {
					t.Fatalf("expected the child error: %v", err)
				}
				cancel()
				if _, err := openHerdrSessionPane(ctx, session{}, managedHerdrCLI{Binary: "/bin/false"}, path); err == nil || err.Error() != "invalid pane action" {
					t.Fatalf("canceled Herdr request lost committed failure: %v", err)
				}
				return
			}
			if state == "committed" {
				t.Setenv("HERDR_PANE_ID", "w1:p9")
				t.Setenv("HERDR_TAB_ID", "w1:t1")
				if err := receipt.report(nil); err != nil {
					t.Fatal(err)
				}
				cancel()
				if err := awaitPaneLaunch(ctx, path); err != nil {
					t.Fatalf("cancellation overrode the committed receipt: %v", err)
				}
				opened, err := openHerdrSessionPane(ctx, session{}, managedHerdrCLI{Binary: "/bin/false"}, path)
				if err != nil || opened.PaneID != "w1:p9" || opened.TabID != "w1:t1" {
					t.Fatalf("canceled Herdr request lost committed startup: %+v, %v", opened, err)
				}
				return
			}
			if state == "cancelled" {
				cancel()
			}
			if err := awaitPaneLaunch(ctx, path); !errors.Is(err, errPaneStartupExpired) {
				t.Fatalf("expected expiry, got %v", err)
			}
			if err := receipt.report(nil); !errors.Is(err, errPaneStartupExpired) {
				t.Fatalf("late child published a receipt: %v", err)
			}
			s := session{CLI: "codex", CodexOptions: &codexOptions{StatusLine: "harbor"}}
			if err := launchWithSelection(s, newConversation, "", nil, nil, ""); !errors.Is(err, errPaneStartupExpired) {
				t.Fatalf("cancelled child advanced to launch preflight: %v", err)
			}
			if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
				t.Fatalf("request directory reappeared: %v", err)
			}
		})
	}
}

func TestHarborPaneStartupConfirmationRollsBackStartedProcess(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path, _, err := preparePaneLaunchResult(ctx, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer removePaneLaunchResult(path)
	deadline, _ := ctx.Deadline()
	confirmation := paneLaunchConfirmation{path: path, deadline: deadline}
	previous := session{Version: 3, ID: "11111111111111111111111111111111", CLI: "codex"}
	plan := runPlan{Token: "new-run"}
	cmd := exec.Command("/bin/sleep", "30")
	restore, err := startSessionClient(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			restore()
		}
	})
	started := previous
	started.Started, started.RunToken, started.ProcessGroup = true, plan.Token, cmd.Process.Pid
	if err := withSessions(func([]session) ([]session, error) { return []session{started}, nil }); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := awaitPaneLaunch(ctx, path); !errors.Is(err, errPaneStartupExpired) {
		t.Fatalf("cancel after exec.Start: %v", err)
	}
	err = confirmStartedPane(confirmation, cmd, restore, func() error {
		return undoFailedStart(previous, plan, &started)
	})
	if !errors.Is(err, errPaneStartupExpired) || cmd.ProcessState == nil {
		t.Fatalf("unconfirmed process was not reaped: %v, %v", cmd.ProcessState, err)
	}
	got, err := getSession(previous.ID)
	if err != nil || !sameSession(got, previous) {
		t.Fatalf("unconfirmed run survived rollback: %+v, %v", got, err)
	}
}

func TestHarborPaneStartupConfirmationInterruptsReadyWait(t *testing.T) {
	root := visibilityTestRoot(t)
	t.Setenv("HERDR_SOCKET_PATH", "")
	s := session{Version: 3, ID: "0123456789abcdef0123456789abcdef", Name: "fixture", CLI: "codex",
		Mode: "local", WorkingDirectory: root, CodexOptions: &codexOptions{StatusLine: "harbor"}}
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	herdr := filepath.Join(root, "herdr-fixture")
	if err := os.WriteFile(herdr, []byte(`#!/bin/sh
if [ "$1 $2 $3" = 'plugin pane open' ]; then
  for arg; do
    case "$arg" in
      AGENT_HARBOR_BRIDGE_START_RESULT=*) printf '{}' > "${arg#*=}" || exit 1 ;;
    esac
  done
  printf '%s\n' '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p9","tab_id":"w1:t1"}}}}'
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "ready.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// Keep SIGINT within the test process even if the launch stops subscribing.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	done := make(chan struct{})
	var res paneLaunchResult
	var launchErr error
	go func() {
		defer close(done)
		res, launchErr = openManagedSessionPane(s, managedHerdrCLI{Binary: herdr, Socket: socket},
			paneLaunchOptions{Placement: "split", Wait: true, WaitTimeout: 4 * time.Second})
	}()
	defer func() { <-done }()
	conn, err := listener.AcceptUnix()
	if err != nil {
		<-done
		t.Fatalf("readiness wait did not start: %v (%v)", err, launchErr)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var req struct{ Method string }
	if err := json.NewDecoder(conn).Decode(&req); err != nil || req.Method != "events.subscribe" {
		t.Fatalf("expected readiness subscription, got %+v, %v", req, err)
	}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if !errors.Is(launchErr, context.Canceled) || res.PaneID != "w1:p9" || res.Ready {
			t.Fatalf("interrupt after receipt returned %+v, %v", res, launchErr)
		}
	case <-time.After(time.Second):
		t.Fatal("SIGINT did not cancel the readiness wait")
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
	srv.setAgents([]herdrAgent{{Pane: "w1:p5", Tab: "w1:t1", Client: agyClient, Activity: "blocked"}})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := waitForOpenedPaneReady(ctx, srv.socket, "0123456789abcdef0123456789abcdef", paneLaunchResult{PaneID: "w1:p5"}, agyClient, "", "")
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

	// Explicit pane_not_found must still report pane closure promptly.
	srv.setAgents(nil)
	srv.setPane("w1:p5", false)
	_, err = waitForOpenedPaneReady(ctx, srv.socket, "0123456789abcdef0123456789abcdef", paneLaunchResult{PaneID: "w1:p5"}, agyClient, "", "")
	if err == nil || !strings.Contains(err.Error(), "closed before") {
		t.Fatalf("expected closed pane error on pane_not_found, got: %v", err)
	}

	srv.setPane("w1:p5", true)
	startErrFile := filepath.Join(bridgeRoot, "start-err.json")
	if err := os.WriteFile(startErrFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := reportRecoveryLaunch(startErrFile, fmt.Errorf("Magpie catalog unavailable")); err != nil {
		t.Fatal(err)
	}
	srv.setAgents(nil)
	_, err = waitForOpenedPaneReady(ctx, srv.socket, "0123456789abcdef0123456789abcdef", paneLaunchResult{PaneID: "w1:p5"}, agyClient, startErrFile, "")
	if err == nil || !strings.Contains(err.Error(), "Magpie catalog unavailable") {
		t.Fatalf("expected immediate start error, got: %v", err)
	}
}

func TestResumePaneGuardsAndHappyPath(t *testing.T) {
	const conversation = "01912345-6789-7abc-8def-0123456789ab"
	b := newTestBridge(t)
	seedLegacySessionStore(t, filepath.Join(b.root, "bridge"))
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
        AGENT_HARBOR_BRIDGE_*=*) export "$arg" ;;
      esac
    fi
    prev="$arg"
  done
  if [ -n "$AGENT_HARBOR_BRIDGE_START_DEADLINE" ]; then
    HERDR_PANE_ID=w1:p12 HERDR_TAB_ID=w1:t1 HERDR_BIN_PATH="$0" \
      HERDR_PLUGIN_ID=agent-harbor.bridge HERDR_PLUGIN_ENTRYPOINT_ID=codex \
      "$HARBOR_FIXTURE_EXECUTABLE" -test.run='^TestBridgeProcess$' -- _pane > "$HARBOR_FIXTURE_PANE_LOG" 2>&1 || exit $?
    if [ ! -s "$AGENT_HARBOR_BRIDGE_RECOVERY_RESULT" ]; then
      cat "$HARBOR_FIXTURE_PANE_LOG" >&2
      exit 1
    fi
  else
    printf '{}' > "$AGENT_HARBOR_BRIDGE_RECOVERY_RESULT"
  fi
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

	// Happy path: split, no-focus, yes, json.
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
	if got.SessionID != stoppedOK.ID || got.ConversationID != conversation || got.PaneID != "w1:p12" || got.TabID != "w1:t1" || got.HerdrBin != wrapperPath {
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

	appSocket, appCalls := accountFixtureServer(t, "fixture", false)
	if err := writeNativeClientFixture(filepath.Join(b.root, "bin", "codex"), []byte(`#!/bin/sh
case "$1" in
  --version) echo 'codex-cli 0.174.0' ;;
  features) echo 'tui_extensions_statusline experimental false' ;;
  app-server)
    socket="${3#unix://}"
    ln -s "$HARBOR_FIXTURE_APP_SOCKET" "$socket" || exit 1
    while [ -S "$socket" ]; do sleep 0.05; done ;;
  *) printf '%s\n' "$@" > "$CAPTURE" ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	paneLog := filepath.Join(b.root, "pane.log")
	b.env = append(b.env, "BRIDGE_NATIVE_CLIENT=0", "HARBOR_FIXTURE_APP_SERVER=1", "HARBOR_FIXTURE_APP_SOCKET="+appSocket, "HARBOR_FIXTURE_EXECUTABLE="+os.Args[0], "HARBOR_FIXTURE_PANE_LOG="+paneLog)
	for _, action := range []string{"resume --pane", "edit --restart"} {
		t.Run(action, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("[features]\nhooks = true\n"), 0600); err != nil {
				t.Fatal(err)
			}
			seed := stoppedOK
			args := []string{"edit", "--restart", "--status-line", "harbor"}
			if action == "resume --pane" {
				seed.CodexOptions = &codexOptions{StatusLine: "harbor"}
				args = []string{"resume", "--pane"}
			}
			data, err := json.Marshal([]session{seed})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bridgeRoot, "sessions.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			out, err := b.command(append(args, "--placement", "split", "--yes", "--json", seed.ID)...)
			if err != nil {
				log, _ := os.ReadFile(paneLog)
				t.Fatalf("%s with the Harbor footer failed: %s %v\nchild pane:\n%s", action, out, err, log)
			}
			var got editSessionOutput
			if err := json.Unmarshal([]byte(out), &got); err != nil || got.PaneID != "w1:p12" || got.ConversationID != conversation || (action == "edit --restart" && !got.Restarted) {
				t.Fatalf("unexpected recovery result: %s, %v", out, err)
			}
			argv, err := os.ReadFile(filepath.Join(b.root, "capture"))
			if err != nil || !strings.HasSuffix(string(argv), "resume\n"+conversation+"\n") {
				t.Fatalf("child did not resume the exact conversation: %q, %v", argv, err)
			}
			select {
			case <-appCalls:
			case <-time.After(time.Second):
				t.Fatal("private App Server was not initialized")
			}
		})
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
	if _, _, _, err := prepareManagedPaneResume(s.ID, cli, &s, &reviewedSel, ""); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected changed Codex selection to be rejected, got: %v", err)
	}
}

func TestListHerdrIntegrationsRejectsForeignSocketAndDiscoversManaged(t *testing.T) {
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
	srv.setIntegrations([]clientCapability{{
		Target:      agyIntegrationTarget,
		Label:       agyLabel,
		Command:     agyClient,
		Available:   true,
		Integration: "current",
	}})

	// Foreign socket outside bridgeHome must be rejected even if it responds.
	foreignDir, err := os.MkdirTemp("/tmp", "ah-foreign-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(foreignDir)
	foreignSock := filepath.Join(foreignDir, "s")
	ln, err := net.Listen("unix", foreignSock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("HERDR_SOCKET_PATH", foreignSock)
	if _, err := listHerdrIntegrations(); err == nil {
		t.Fatal("listHerdrIntegrations accepted foreign HERDR_SOCKET_PATH")
	}
	if _, err := nativeClientProgram(agyClient); err == nil {
		t.Fatal("nativeClientProgram accepted foreign HERDR_SOCKET_PATH")
	}

	// Unset HERDR_SOCKET_PATH falls back to managed discovery socket under bridgeHome.
	t.Setenv("HERDR_SOCKET_PATH", "")
	items, err := listHerdrIntegrations()
	if err != nil || len(items) != 1 || items[0].clientKind() != agyClient {
		t.Fatalf("managed integration discovery failed: %+v, %v", items, err)
	}
	program, err := nativeClientProgram(agyClient)
	if err != nil || program != agyClient {
		t.Fatalf("nativeClientProgram(agy) = %q, %v", program, err)
	}
}

func TestWaitForOpenedPaneReadyHonorsLaunchPendingAndInteractiveReady(t *testing.T) {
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
	srv.setPane("w1:p8", true)
	srv.setAgents([]herdrAgent{{
		Pane:             "w1:p8",
		Tab:              "w1:t1",
		Client:           agyClient,
		Activity:         "idle",
		LaunchPending:    true,
		InteractiveReady: false,
	}})

	// Must not return ready while launch_pending is still true.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer shortCancel()
	if _, err := waitForOpenedPaneReady(shortCtx, srv.socket, "0123456789abcdef0123456789abcdef", paneLaunchResult{PaneID: "w1:p8"}, agyClient, "", ""); err == nil {
		t.Fatal("waitForOpenedPaneReady returned ready while launch_pending=true")
	}

	// Once launch_pending clears, preserve the observed interactive_ready value verbatim.
	srv.setAgents([]herdrAgent{{
		Pane:             "w1:p8",
		Tab:              "w1:t1",
		Client:           agyClient,
		Activity:         "idle",
		LaunchPending:    false,
		InteractiveReady: false,
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := waitForOpenedPaneReady(ctx, srv.socket, "0123456789abcdef0123456789abcdef", paneLaunchResult{PaneID: "w1:p8"}, agyClient, "", "")
	if err != nil {
		t.Fatalf("waitForOpenedPaneReady failed: %v", err)
	}
	if !res.Ready || res.AgentStatus != "idle" || res.InteractiveReady {
		t.Fatalf("unexpected ready result (must preserve interactive_ready=false): %+v", res)
	}
}

func TestNewCommandClientFlagValidationAndCodexExtendedOptions(t *testing.T) {
	b := newTestBridge(t)
	extraDir := filepath.Join(b.root, "extra-dir")
	if err := os.MkdirAll(extraDir, 0700); err != nil {
		t.Fatal(err)
	}

	// Client + connection flag rejections before any Herdr/side-effect requirement.
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"new", "--dir", b.project, "--connection", "local", "--model", "gpt-6.2-sol"}, "--model is only supported"},
		{[]string{"new", "--dir", b.project, "--connection", "local", "--instance", "managed"}, "--instance is only supported"},
		{[]string{"new", "--dir", b.project, "--connection", "local", "--responses-format", "responses-lite"}, "--responses-format is only supported"},
		{[]string{"new", "--dir", b.project, "--reasoning", "low", "--effort", "high"}, "conflicting --reasoning and --effort"},
		{[]string{"new", "--dir", b.project, "--permission-mode", "plan"}, "--permission-mode is only supported for --client agy"},
		{[]string{"new", "--dir", b.project, "--dangerously-skip-permissions"}, "--dangerously-skip-permissions is only supported for --client agy"},
		{[]string{"new", "--dir", b.project, "--skip-permissions"}, "--dangerously-skip-permissions is only supported for --client agy"},
		{[]string{"new", "--dir", b.project, "--client", "agy", "--connection", "magpie"}, "Native connection only"},
		{[]string{"new", "--dir", b.project, "--client", "agy", "--sandbox", "off"}, "only inherit or on"},
		{[]string{"new", "--dir", b.project, "--client", "agy", "--sandbox", "false"}, "only inherit or on"},
		{[]string{"new", "--dir", b.project, "--client", "agy", "--sandbox", "read-only"}, "choose inherit or on"},
		{[]string{"new", "--dir", b.project, "--client", "agy", "--approval", "never"}, "--approval is only supported for --client codex"},
		{[]string{"new", "--dir", b.project, "--client", "agy", "--service-tier", "fast"}, "--service-tier is only supported for --client codex"},
		{[]string{"new", "--dir", b.project, "--client", "agy", "--context-window", "300000"}, "--context-window is only supported for --client codex"},
		{[]string{"new", "--dir", b.project, "--client", "agy", "--post-turn-compact", "80"}, "--post-turn-compact is only supported for --client codex"},
		{[]string{"new", "--dir", b.project, "--client", "claude", "--model", "sonnet"}, "--model is not supported for --client claude"},
		{[]string{"new", "--dir", b.project, "--client", "claude", "--status-line", "harbor"}, "--status-line is not supported for --client claude"},
		{[]string{"new", "--dir", b.project, "--client", "claude", "--recovery-setup", "invalid"}, "invalid --recovery-setup; choose prepare or skip"},
		{[]string{"new", "--dir", b.project, "--client", "antigravity_cli"}, `canonical client kind "agy"`},
	}
	for _, tc := range cases {
		out, err := b.command(tc.args...)
		if err == nil || !strings.Contains(out, tc.want) {
			t.Fatalf("args %v: got (%s, %v), want error containing %q", tc.args, out, err, tc.want)
		}
	}
	if len(b.sessions()) != 0 {
		t.Fatalf("rejected flag invocations created sessions: %+v", b.sessions())
	}

	// Extended Codex options (including explicit --post-turn-compact=0, --context-window, --auto-compact, --add-dir, --status-line, --effort ultra).
	bridgeRoot := filepath.Join(b.root, "bridge")
	if err := os.MkdirAll(bridgeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureHome(bridgeRoot); err != nil {
		t.Fatal(err)
	}
	srv := startFakeHerdrServer(t, bridgeRoot)
	herdrBin := filepath.Join(b.root, "bin", "fake-herdr-codex-ext")
	script := `#!/bin/sh
case "$1 $2 $3" in
  "integration status ") printf 'codex: current\n'; exit 0 ;;
  "plugin pane open")
    for arg in "$@"; do
      case "$arg" in
        AGENT_HARBOR_BRIDGE_START_RESULT=*)
          if [ -n "$HARBOR_FIXTURE_START_RECEIPT" ]; then
            printf '%s\n' "$HARBOR_FIXTURE_START_RECEIPT" > "${arg#*=}"
          else
            echo '{}' > "${arg#*=}"
          fi ;;
      esac
    done
    printf '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p20","tab_id":"w1:t2"}}}}\n'; exit 0 ;;
esac
exit 0
`
	if err := os.WriteFile(herdrBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	srv.setPane("w1:p20", true)
	srv.setAgents([]herdrAgent{{Pane: "w1:p20", Tab: "w1:t2", Client: "codex", Activity: "idle", InteractiveReady: true}})

	writeNativeClientFixture(filepath.Join(b.root, "bin", "codex"), []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then echo 'codex-cli 0.174.0'; exit 0; fi
if [ "$1" = "features" ]; then echo 'tui_extensions_statusline experimental false'; exit 0; fi
if [ "$1" = "app-server" ]; then
  while IFS= read -r line; do
    case "$line" in
      *'"initialize"'*) printf '{"id":1,"result":{"codexHome":"%s"}}\n' "$CODEX_HOME" ;;
      *'"config/read"'*) printf '{"id":2,"result":{"config":{"model":"gpt-6.2-sol","sandbox_mode":"workspace-write","model_post_turn_compact_threshold_percent":95},"origins":{},"layers":[]}}\n' ;;
      *'"configRequirements/read"'*) printf '{"id":3,"result":{"requirements":{}}}\n' ;;
      *'"model/list"'*) printf '{"id":4,"result":{"data":[{"model":"gpt-6.2-sol","isDefault":true,"supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"ultra"}]}]}}\n' ;;
    esac
  done
  exit 0
fi
exit 0
`), 0700)
	b.env = append(b.env, "AGENT_HARBOR_HERDR_BIN="+herdrBin, "HARBOR_FIXTURE_APP_SERVER=1", "BRIDGE_NATIVE_CLIENT=0")
	out, err := b.command(
		"new", "--pane",
		"--dir", b.project,
		"--name", "codex-ext",
		"--connection", "local",
		"--effort", "ultra",
		"--sandbox", "workspace-write",
		"--approval", "never",
		"--service-tier", "fast",
		"--context-window", "300000",
		"--auto-compact", "272000",
		"--post-turn-compact", "0",
		"--add-dir", extraDir,
		"--status-line", "harbor",
		"--recovery-setup", "skip", "--json",
	)
	if err != nil {
		t.Fatalf("extended codex new --pane failed: %s %v", out, err)
	}
	var got newSessionOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if got.ReasoningEffort != "ultra" || got.ContextWindow == nil || *got.ContextWindow != 300000 ||
		got.AutoCompactTokenLimit == nil || *got.AutoCompactTokenLimit != 272000 ||
		got.PostTurnCompactPercent == nil || *got.PostTurnCompactPercent != 0 ||
		len(got.WritableDirs) != 1 || got.WritableDirs[0] != extraDir ||
		got.StatusLine != "harbor" {
		t.Fatalf("unexpected extended codex JSON output: %+v", got)
	}

	b.env = append(b.env, `HARBOR_FIXTURE_START_RECEIPT={"Error":"Harbor status line callback: unavailable"}`)
	out, err = b.command("new", "--pane", "--dir", b.project, "--name", "codex-start-error",
		"--status-line", "harbor", "--recovery-setup", "skip", "--json")
	if err == nil || !strings.Contains(out, "Harbor status line callback: unavailable") || strings.Contains(out, `"pane_id"`) {
		t.Fatalf("no-wait pane launch did not return its startup error: out=%q err=%v", out, err)
	}
	if paths, err := filepath.Glob(filepath.Join(bridgeRoot, "pane-start-result-*")); err != nil || len(paths) != 0 {
		t.Fatalf("stale startup receipts: %v, %v", paths, err)
	}

	// The fake Codex above handles stdio config, but cannot listen on a private socket.
	out, err = b.command("new", "--dir", b.project, "--name", "codex-broken-server",
		"--status-line", "harbor", "--recovery-setup", "skip")
	if err == nil || !strings.Contains(out, "Harbor status line could not start the selected private Codex App Server") {
		t.Fatalf("expected private server startup error: out=%q err=%v", out, err)
	}
	for _, session := range b.sessions() {
		if session.Name == "codex-broken-server" && (session.Started || session.RunToken != "" || session.CodexServerPID != 0) {
			t.Fatalf("failed private server left a running session: %+v", session)
		}
	}
}

func TestNewAndResumePaneAGYOutsideHerdrEnvOptionsRecoveryAndJSON(t *testing.T) {
	b := newTestBridge(t)
	seedLegacySessionStore(t, filepath.Join(b.root, "bridge"))
	bridgeRoot := filepath.Join(b.root, "bridge")
	if err := os.MkdirAll(bridgeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureHome(bridgeRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(b.root, ".gemini", "antigravity-cli"), 0700); err != nil {
		t.Fatal(err)
	}
	extraDir := filepath.Join(b.root, "agy-extra")
	if err := os.MkdirAll(extraDir, 0700); err != nil {
		t.Fatal(err)
	}

	srv := startFakeHerdrServer(t, bridgeRoot)
	srv.setIntegrations([]clientCapability{{
		Target:      agyIntegrationTarget,
		Label:       agyLabel,
		Command:     agyClient,
		Available:   true,
		Integration: "current",
	}})
	srv.setPane("w1:p30", true)

	argsLog := filepath.Join(b.root, "herdr-agy-calls.log")
	herdrBin := filepath.Join(b.root, "bin", "fake-herdr-agy")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
case "$1 $2 $3" in
  "integration status ")
    if [ -f %q ]; then
      printf 'antigravity-cli: current\n'
    else
      printf 'antigravity-cli: missing\n'
    fi
    exit 0
    ;;
  "integration install antigravity-cli")
    mkdir -p "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks"
    printf '#!/bin/sh\nexit 0\n' > "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks/herdr-agent-state.sh"
    chmod 0700 "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks/herdr-agent-state.sh"
    printf '{"herdr":{"PreInvocation":[{"type":"command","command":"bash '"'"'%%s'"'"' session"}]}}\n' "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks/herdr-agent-state.sh" > "$ANTIGRAVITY_CLI_CONFIG_DIR/hooks.json"
    touch %q
    exit 0
    ;;
  "plugin pane open")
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
    printf '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p30","tab_id":"w1:t3"}}}}\n'
    exit 0
    ;;
  "agent resume-command ")
    printf '{"version":1,"kind":"agy","argv":["agy","--conversation","conv-agy-1"]}\n'
    exit 0
    ;;
esac
exit 0
`, argsLog, filepath.Join(b.root, "hooks-installed"), filepath.Join(b.root, "hooks-installed"))
	if err := os.WriteFile(herdrBin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeClientFixture(filepath.Join(b.root, "bin", "agy"), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 1.5.19; fi\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	// Intentionally do NOT set HERDR_SOCKET_PATH or HERDR_PANE_ID: verify discovery outside managed Herdr.
	b.env = append(b.env, "AGENT_HARBOR_HERDR_BIN="+herdrBin)

	// Without hooks installed and without --recovery-setup, must fail cleanly with instruction.
	out, err := b.command("new", "--pane", "--dir", b.project, "--client", "agy", "--json")
	if err == nil || !strings.Contains(out, "--recovery-setup") {
		t.Fatalf("expected --recovery-setup prompt error for AGY without hooks, got: %s %v", out, err)
	}
	if len(b.sessions()) != 0 {
		t.Fatalf("failed AGY recovery precheck left orphan session: %+v", b.sessions())
	}

	srv.setAgents([]herdrAgent{{
		Pane:             "w1:p30",
		Tab:              "w1:t3",
		Client:           agyClient,
		Activity:         "idle",
		InteractiveReady: true,
	}})

	// Launch AGY with --recovery-setup skip and full AGY options.
	out, err = b.command(
		"new", "--pane",
		"--dir", b.project,
		"--client", "agy",
		"--name", "agy-review",
		"--model", "gemini-4-neon",
		"--effort", "high",
		"--permission-mode", "plan",
		"--sandbox", "on",
		"--auto-compact", "80%",
		"--add-dir", extraDir,
		"--status-line", "harbor",
		"--recovery-setup", "skip",
		"--placement", "tab",
		"--no-focus",
		"--wait",
		"--json",
	)
	if err != nil {
		t.Fatalf("agy new --pane failed: %s %v", out, err)
	}
	var got newSessionOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid AGY JSON %q: %v", out, err)
	}
	if got.CLI != agyClient || got.Connection != "local" || got.Model != "gemini-4-neon" ||
		got.ReasoningEffort != "high" || got.PermissionMode != "plan" || !got.AGYSandbox ||
		got.AutoCompact != "80%" || len(got.AdditionalDirs) != 1 || got.AdditionalDirs[0] != extraDir ||
		got.StatusLine != "harbor" || !got.Ready || !got.InteractiveReady {
		t.Fatalf("unexpected AGY new --pane JSON output: %+v", got)
	}
	var savedSession *session
	for _, rec := range b.sessions() {
		if rec.ID == got.SessionID {
			cp := rec
			savedSession = &cp
			break
		}
	}
	if savedSession == nil || !savedSession.RecoverySetupSkipped || savedSession.AGYOptions == nil || savedSession.AGYOptions.Model != "gemini-4-neon" {
		t.Fatalf("unexpected saved AGY session: %+v", savedSession)
	}
	callsBytes, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(callsBytes), "--entrypoint session") {
		t.Fatalf("AGY launch should use neutral session entrypoint:\n%s", string(callsBytes))
	}

	// The parent test process must resolve the same isolated agy binary as the CLI subprocess.
	t.Setenv("PATH", environmentValue(b.env, "PATH"))
	// Prepare a stopped AGY session and test resume --pane hook check (fail before prepare, succeed after).
	now := time.Now().UTC()
	envEvidence, err := agyEnvironmentEvidence(b.project, profileClientEnvironment{
		Home:        filepath.Join(b.root, ".gemini", "antigravity-cli"),
		Environment: b.env,
	})
	if err != nil {
		t.Fatal(err)
	}
	stoppedAGY := *savedSession
	stoppedAGY.Version = 3
	stoppedAGY.Started = true
	stoppedAGY.RecoverySetupSkipped = false
	stoppedAGY.Recovery = "ready"
	stoppedAGY.LastStartedAt = &now
	stoppedAGY.LastExitAt = &now
	stoppedAGY.AGYEnvironment = &envEvidence
	stoppedAGY.Conversation = &conversationEvidence{
		Reference:      herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "conv-agy-1"},
		Provenance:     "herdr-pane-observation",
		ObservedAt:     now,
		Pane:           "w1:p30",
		SocketIdentity: "sock-id",
		RunToken:       "run-agy-1",
		Status:         "observed",
	}
	rawStopped, err := json.Marshal([]session{stoppedAGY})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bridgeRoot, "sessions.json"), rawStopped, 0600); err != nil {
		t.Fatal(err)
	}

	// Resume must fail while AGY hooks are missing.
	if out, err := b.command("resume", "--pane", "--yes", "--json", stoppedAGY.ID); err == nil || !strings.Contains(out, "hooks") {
		t.Fatalf("expected AGY resume hook check failure, got: %s %v", out, err)
	}

	// Prepare hooks via --recovery-setup prepare on a second AGY launch, then resume the stopped AGY session.
	if _, pyErr := exec.LookPath("python3"); pyErr == nil {
		out, err = b.command("new", "--pane", "--dir", b.project, "--client", "agy", "--recovery-setup", "prepare", "--json")
		if err != nil {
			t.Fatalf("agy new --pane --recovery-setup prepare failed: %s %v", out, err)
		}
		out, err = b.command("resume", "--pane", "--yes", "--wait", "--json", stoppedAGY.ID)
		if err != nil {
			t.Fatalf("agy resume --pane after hooks prepared failed: %s %v", out, err)
		}
		var resumed newSessionOutput
		if err := json.Unmarshal([]byte(out), &resumed); err != nil {
			t.Fatalf("invalid AGY resume JSON %q: %v", out, err)
		}
		if resumed.SessionID != stoppedAGY.ID || resumed.ConversationID != "conv-agy-1" || resumed.Model != "gemini-4-neon" || resumed.PermissionMode != "plan" || !resumed.AGYSandbox {
			t.Fatalf("unexpected AGY resume JSON output: %+v", resumed)
		}
	}
}
