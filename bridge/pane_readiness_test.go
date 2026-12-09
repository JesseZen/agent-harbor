package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Exhaust every combination of identity, provenance and state at the receipt gate.
func TestCodexReadyGateExhaustive(t *testing.T) {
	n := 0
	for mask := 0; mask < 1<<7; mask++ {
		for _, status := range []string{"idle", "blocked", "working", "unknown"} {
			for _, provenance := range []string{"", "null", "native"} {
				pane := codexReadyFixture()
				pane.Program = json.RawMessage(provenance)
				if provenance == "native" {
					pane.Program, _ = json.Marshal(codexProgramStatus{Status: status, Group: 42})
				}
				if mask&1 != 0 {
					pane.Pane = "other"
				}
				if mask&2 != 0 {
					pane.Tab = "other"
				}
				if mask&4 != 0 {
					pane.Terminal = "replacement"
				}
				if mask&8 != 0 {
					pane.Client = claudeClient
				}
				if mask&16 != 0 {
					pane.Reference.Value = "other-thread"
				}
				if mask&32 != 0 {
					pane.Revision = 0
				}
				group := 42
				if mask&64 != 0 {
					group++
				}
				result, err := pane.readyStatus("codex", paneLaunchResult{PaneID: "p", TabID: "t", TerminalID: "terminal"}, group, "original")
				if result == "idle" && (err != nil || mask != 0 || status != "idle" || provenance != "native") {
					t.Fatalf("false ready: mask=%07b status=%s provenance=%q", mask, status, provenance)
				}
				if mask == 0 && provenance == "native" && status == "idle" && (err != nil || result != "idle") {
					t.Fatalf("matching native idle: %q %v", result, err)
				}
				n++
			}
		}
	}
	t.Logf("exhausted %d readiness combinations", n)
}

func codexReadyFixture() paneReadySnapshot {
	return paneReadySnapshot{
		herdrAgent: herdrAgent{Pane: "p", Tab: "t", Terminal: "terminal", Client: "codex", Activity: "idle",
			Reference: &herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "original"}},
		Revision: 1,
	}
}

func FuzzCodexReadyEvidence(f *testing.F) {
	f.Add([]byte(`{"status":"idle","group":42}`), uint64(1), 42, "original")
	f.Add([]byte("null"), uint64(9), 42, "original")
	f.Add([]byte(`{"status":"blocked","group":42}`), uint64(1), 42, "")
	f.Add([]byte(`{"status":"idle","group":42}`), uint64(1), 43, "other")
	f.Fuzz(func(t *testing.T, program []byte, revision uint64, group int, expected string) {
		pane := codexReadyFixture()
		pane.Program, pane.Revision = program, revision
		got, err := pane.readyStatus("codex", paneLaunchResult{PaneID: "p", TabID: "t", TerminalID: "terminal"}, group, expected)
		if got != "idle" {
			return
		}
		var decoded codexProgramStatus
		if err != nil || json.Unmarshal(program, &decoded) != nil || decoded.Status != "idle" ||
			group <= 1 || decoded.Group != group || revision == 0 || expected != "" && expected != "original" {
			t.Fatal("receipt accepted invalid program evidence")
		}
	})
}

func TestManagedCodexTerminalEnvironment(t *testing.T) {
	env := managedCodexTerminalEnvironment([]string{"VTE_VERSION=5204", "TMUX=host", "ZELLIJ_VERSION=0.43", "ZELLIJ_SESSION_NAME=host", "TERM_PROGRAM=herdr", "TERM=xterm-256color", "COLORTERM=truecolor", "HERDR_PANE_ID=p"})
	for _, key := range []string{"VTE_VERSION", "TMUX", "ZELLIJ_VERSION", "ZELLIJ_SESSION_NAME"} {
		if environmentValue(env, key) != "" {
			t.Fatalf("inherited %s reached Codex", key)
		}
	}
	if environmentValue(env, "TERM_PROGRAM") != "herdr" || environmentValue(env, "HERDR_PANE_ID") != "p" ||
		environmentValue(env, "TERM") != "xterm-256color" || environmentValue(env, "COLORTERM") != "truecolor" {
		t.Fatalf("managed PTY identity or ownership lost: %q", env)
	}
}

// The bit vectors independently change each part of the durable launch
// reservation and the asynchronous label target, including an ABA name edit.
func TestWorkspaceReadinessAndRenameModel(t *testing.T) {
	for bits := uint16(0); bits < 1<<13; bits++ {
		checkWorkspaceRunAndLabel(t, bits)
	}
	t.Log("exhausted 8192 run and label identity combinations")
}

func FuzzWorkspaceRunAndLabel(f *testing.F) {
	for _, bits := range []uint16{0, 1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1023, 1024, 2048, 4096, 8191} {
		f.Add(bits)
	}
	f.Fuzz(func(t *testing.T, bits uint16) { checkWorkspaceRunAndLabel(t, bits&8191) })
}

func checkWorkspaceRunAndLabel(t *testing.T, bits uint16) {
	t.Helper()
	saved := session{ID: "session", Name: "reviewed", Profile: &profileBinding{Client: "codex"}, NameRevision: 1}
	job := workspaceStopJob{
		workspaceStopStatus: workspaceStopStatus{ID: "op", SessionID: saved.ID},
		request:             workspaceStopRequest{HerdrSocket: "socket", Launch: &workspacePaneLaunch{SocketIdentity: "instance"}},
		saved:               &saved,
	}
	pane := paneLaunchResult{PaneID: "pane", TabID: "tab", TerminalID: "terminal"}
	run := saved
	run.RunToken = workspaceLaunchRunToken(job.ID)
	run.ProcessGroup = 42
	run.HerdrPane, run.HerdrTab, run.HerdrSocket, run.HerdrSocketIdentity = pane.PaneID, pane.TabID, "socket", "instance"
	target := workspaceLabelTarget{
		Name: saved.Name, Socket: run.HerdrSocket, Pane: run.HerdrPane, Tab: run.HerdrTab, RunToken: run.RunToken,
		Observation: runtimeObservation{Instance: run.HerdrSocketIdentity, Terminal: pane.TerminalID},
		Launch:      &workspaceLaunchLabels{NameRevision: 1},
	}
	if bits&1 != 0 {
		run.RunToken = "later"
	}
	if bits&2 != 0 {
		run.HerdrPane = "later"
	}
	if bits&4 != 0 {
		run.HerdrTab = "later"
	}
	if bits&8 != 0 {
		run.HerdrSocket = "later"
	}
	if bits&16 != 0 {
		run.HerdrSocketIdentity = "later"
	}
	if bits&32 != 0 {
		run.StopRequested = true
	}
	if bits&64 != 0 {
		run.Profile = &profileBinding{Client: "codex", EnvironmentID: "other"}
	}
	if bits&128 != 0 {
		run.Archived = true
	}
	if bits&256 != 0 {
		run.Name = "custom"
	}
	if bits&512 != 0 {
		run.NameRevision++
	}
	if got := job.matchesPaneRun(run, pane); got != (bits&255 == 0) {
		t.Fatalf("ready ownership differs from model: %013b => %t", bits, got)
	}
	if got := target.matchesLaunch(run); got != (bits&1023&^64 == 0) {
		t.Fatalf("rename ownership differs from model: %013b => %t", bits, got)
	}
	emptyTab := ""
	initial := paneManualLabels{Label: "Codex", TabCustomLabel: &emptyTab}
	target.Launch.Initial = &initial
	labels := initial
	if bits&1024 != 0 {
		labels.Label = "other pane label"
	}
	if bits&2048 != 0 {
		edited := "other tab label"
		labels.TabCustomLabel = &edited
	}
	if bits&4096 != 0 {
		if bits&1024 == 0 {
			labels.Label = target.Name
		}
		if bits&2048 == 0 {
			projected := herdrTabLabel(target.Name)
			labels.TabCustomLabel = &projected
		}
	}
	paneMatches, tabMatches := target.launchLabelsMatch(labels)
	if paneMatches != (bits&1024 == 0) || tabMatches != (bits&2048 == 0) {
		t.Fatalf("external label edit differs from model: %013b => %t/%t", bits, paneMatches, tabMatches)
	}
}

func TestCodexReadyGateRejectsUnsupportedResumeBeforeOpen(t *testing.T) {
	_, _, project := backupRestoreFixture(t)
	bin := filepath.Join(project, "fake-herdr")
	open := filepath.Join(project, "pane-open-called")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n: > "+open+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s := session{CLI: "codex", Mode: "magpie", WorkingDirectory: project,
		Conversation: &conversationEvidence{Reference: herdrIdentity{Value: "original"}}}
	opts := paneLaunchOptions{Wait: true}
	if _, err := openManagedSessionPaneFrom(t.Context(), s, managedHerdrCLI{Binary: bin}, opts,
		resumeConversation, "", nil, nil, "", nil); !errors.Is(err, errCodexWaitThreadProof) {
		t.Fatalf("independent provider wait returned %v", err)
	}
	if _, err := os.Stat(open); !os.IsNotExist(err) {
		t.Fatalf("called Herdr after rejecting the unsupported wait: %v", err)
	}
	if err := checkCodexPaneWait(t.Context(), s, newConversation, opts); err != nil {
		t.Fatalf("new conversation cannot use OSC readiness: %v", err)
	}
	if err := checkCodexPaneWait(t.Context(), s, resumeConversation, paneLaunchOptions{}); err != nil {
		t.Fatalf("non-waiting resume unavailable: %v", err)
	}
	if err := verifyLoadedCodexThread(t.Context(), s, "original"); !errors.Is(err, errCodexWaitThreadProof) {
		t.Fatalf("missing private socket returned %v", err)
	}
}

func TestCodexReadyGateRejectsLocalOnlyBeforeOpen(t *testing.T) {
	service, root := profileFixture(t)
	binding := bindingFor(mustProfile(t, service, "local-only"))
	binDir := t.TempDir()
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := `#!/bin/sh
while IFS= read -r request; do
  case "$request" in
    *'"method":"initialize"'*) printf '{"id":1,"result":{"codexHome":"%s"}}\n' "$CODEX_HOME";;
    *'"method":"config/read"'*) printf '%s\n' '{"id":2,"result":{"config":{"sandbox_mode":"read-only"},"origins":{"sandbox_mode":{"name":{"type":"project"}}}}}';;
  esac
done
`
	t.Setenv("HARBOR_FIXTURE_APP_SERVER", "1")
	if err := writeNativeClientFixture(filepath.Join(binDir, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s := session{CLI: "codex", Mode: "local", WorkingDirectory: root, Profile: &binding,
		CodexOptions: &codexOptions{SandboxMode: "workspace-write"},
		Conversation: &conversationEvidence{Reference: herdrIdentity{Value: "original"}}}
	_, err := openManagedSessionPaneFrom(t.Context(), s, managedHerdrCLI{Binary: filepath.Join(root, "must-not-open")},
		paneLaunchOptions{Wait: true}, resumeConversation, "", nil, nil, "", nil)
	if !errors.Is(err, errCodexWaitThreadProof) {
		t.Fatalf("permission conflict did not reject the wait before opening: %v", err)
	}
}

func TestCodexReadyGateResubscribesAndReadsPushedSnapshots(t *testing.T) {
	for _, loss := range []string{"eof", "events_lost", "pane_get", "socket_replaced"} {
		t.Run(loss, func(t *testing.T) {
			_, root, _ := backupRestoreFixture(t)
			srv := startFakeHerdrServer(t, root)
			srv.setPane("p", true)
			reads := make(chan struct{}, 16)
			var subscriptions atomic.Int32
			instance := socketIdentity(srv.socket)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			srv.mu.Lock()
			srv.tabs = map[string]string{"p": "t"}
			srv.program = codexProgramStatus{Status: "unknown", Group: 42}
			srv.revision = 1
			srv.agents = []herdrAgent{codexReadyFixture().herdrAgent}
			srv.paneRead = func() { reads <- struct{}{} }
			if loss == "pane_get" {
				srv.paneGetErrors = 1
			}
			awaitRead := func() bool {
				select {
				case <-reads:
					return true
				case <-ctx.Done():
					return false
				}
			}
			srv.subscribe = func(conn net.Conn) {
				enc := json.NewEncoder(conn)
				if subscriptions.Add(1) == 1 {
					if !awaitRead() {
						return
					}
					switch loss {
					case "eof":
						_ = conn.Close()
					case "events_lost":
						_ = enc.Encode(map[string]any{"error": map[string]string{"code": "events_lost"}})
					case "socket_replaced":
						// Keep the old listener alive to keep its inode allocated.
						if err := os.Remove(srv.socket); err != nil {
							t.Error(err)
							return
						}
						replacement, err := net.Listen("unix", srv.socket)
						if err != nil {
							t.Error(err)
							return
						}
						t.Cleanup(func() { _ = replacement.Close() })
						_ = conn.Close()
					}
					return
				}
				if !awaitRead() {
					return
				}
				event := map[string]any{"event": map[string]any{
					"type": "pane.agent_status_changed", "pane_id": "p", "agent_status": "idle",
				}}
				// Stale payload advertises idle while the authoritative snapshot is unknown.
				_ = enc.Encode(event)
				if !awaitRead() {
					return
				}
				srv.mu.Lock()
				srv.program.Status, srv.revision = "idle", 2
				srv.mu.Unlock()
				_ = enc.Encode(event)
			}
			srv.mu.Unlock()
			var committed bool
			err := observePaneReadiness(ctx, srv.socket, instance, "codex", "original",
				paneLaunchResult{PaneID: "p", TabID: "t", TerminalID: "term-1"},
				func() (session, error) { return session{ProcessGroup: 42}, nil },
				func(result paneLaunchResult, snapshot paneReadySnapshot) (bool, error) {
					if !result.Ready || snapshot.Revision != 2 {
						t.Fatalf("used stale event or snapshot: %+v, %+v", result, snapshot)
					}
					committed = true
					return true, nil
				})
			if loss == "socket_replaced" {
				if committed || !errors.Is(err, errLaunchSessionChanged) || subscriptions.Load() != 1 {
					t.Fatalf("followed a different Herdr instance: committed=%t subscriptions=%d err=%v", committed, subscriptions.Load(), err)
				}
			} else if !committed || err != nil || subscriptions.Load() != 2 {
				t.Fatalf("lost same-instance recovery: committed=%t subscriptions=%d err=%v", committed, subscriptions.Load(), err)
			}
		})
	}
}
