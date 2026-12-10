package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const modelRouteA = "alpha/claude-fixture-a"
const modelRouteB = "beta/claude-fixture-b"
const modelRouteC = "beta/claude-fixture-c"

func modelFixtureEvent(event, from, to string) claudeModelEvent {
	id := guardAction(1)
	if from != modelRouteA {
		id = guardAction(2)
	}
	return claudeModelEvent{Event: event, PromptID: id, UUID: claudeFixtureA, Directory: "/fixture", From: from, To: to, Requested: to, Source: "picker"}
}

func TestClaudeModelHookSelectionProperties(t *testing.T) {
	rows, allowed := claudeMenuRoutes([]catalogModel{{ID: modelRouteA}, {ID: modelRouteB}, {ID: "dup/name"}, {ID: "dup/name"}, {ID: "group/hidden"}, {ID: "auto/hidden"}, {ID: "proxy/hidden", OwnedBy: "group"}, {ID: "url/https://other.example"}, {ID: "break/\nline"}, {ID: "no-provider"},
		{ID: "foo/provider/nested-ok"}, {ID: "foo/looks-like-route", MagpieLabel: "Routing group"}})
	if len(rows) != 3 || !allowed[modelRouteA] || !allowed[modelRouteB] || !allowed["foo/provider/nested-ok"] {
		t.Fatal("ambiguous or forbidden routes reached the native picker")
	}
	for mask := 0; mask < 1<<9; mask++ {
		e := modelFixtureEvent(modelSwitchPost, modelRouteA, modelRouteB)
		if mask&1 != 0 {
			e.Event = "Notification"
		}
		if mask&2 != 0 {
			e.Source = []string{"auto", "sdk", "resume"}[mask%3]
		}
		if mask&4 != 0 {
			e.Requested = "opus"
		}
		if mask&8 != 0 {
			e.AgentID = []byte(`"worker"`)
		}
		if mask&16 != 0 {
			e.AgentType = []byte(`"Explore"`)
		}
		if mask&32 != 0 {
			e.UUID = "foreign"
		}
		if mask&64 != 0 {
			e.To = "unlisted/model"
		}
		if mask&128 != 0 {
			e.From = e.To
		}
		if mask&256 != 0 {
			e.From = "unlisted/source"
		}
		if got := e.explicit(allowed); got != (mask == 0) {
			t.Fatalf("invalid selection mask %x: %v", mask, got)
		}
	}
}

func TestClaudeModelHookRunGates(t *testing.T) {
	for mask := 0; mask < 1<<12; mask++ {
		s, p := claudeReadyFixture()
		s.Mode = "magpie"
		s.Started = true
		s.RunnerPID = os.Getpid()
		s.WorkingDirectory = "/fixture"
		s.InstanceID = "gateway"
		s.MagpieURL = "http://127.0.0.1:1"
		s.MagpieModel = modelRouteA
		s.HerdrSocket = "/fixture/herdr"
		s.InstanceSnapshot = &magpieInstance{ID: s.InstanceID, Kind: "external", Address: s.MagpieURL, ConfigDir: "/gateway"}
		s.ClaudeEnvironment = &claudeSessionEnvironment{ConfigDir: "/profile", ConfigIdentity: "cfg-i", ProjectIdentity: "proj-i", Executable: "/claude", Version: "2.1.341", MagpieURL: s.MagpieURL, MagpieModel: s.MagpieModel}
		s.Conversation.ObservedReference = p.Reference
		s.Conversation.LiveReference = p.Reference
		s.Conversation.Provenance = "herdr-pane-observation"
		s.Conversation.ObservedAt = time.Unix(1, 0)
		h := claudeModelHook{base: s, run: s.RunToken, evidence: *s.ClaudeEnvironment}
		e := modelFixtureEvent(modelSwitchPost, modelRouteA, modelRouteB)
		if mask&1 != 0 {
			s.RunToken = "new-run-token"
		}
		if mask&2 != 0 {
			s.ProcessGroup++
		}
		if mask&4 != 0 {
			s.StopRequested = true
		}
		if mask&8 != 0 {
			s.Archived = true
		}
		if mask&16 != 0 {
			c := *s.Profile
			c.ProfileID = "other"
			s.Profile = &c
		}
		if mask&32 != 0 {
			e.UUID = claudeFixtureB
		}
		if mask&64 != 0 {
			s.HerdrPane = "reused"
			p.Pane = s.HerdrPane
		}
		if mask&128 != 0 {
			s.WorkingDirectory = "/moved"
		}
		if mask&256 != 0 {
			c := *s.InstanceSnapshot
			c.ConfigDir = "/other"
			s.InstanceSnapshot = &c
		}
		if mask&512 != 0 {
			c := *s.ClaudeEnvironment
			c.ConfigIdentity = "replaced"
			s.ClaudeEnvironment = &c
		}
		if mask&1024 != 0 {
			s.Conversation.LiveReference = nil
		}
		if mask&2048 != 0 {
			s.MagpieModel = modelRouteC
		}
		if got := h.matches(s, p, e, 42); got != (mask == 0) {
			t.Fatalf("invalid run gate mask %x: %v", mask, got)
		}
	}
}

// Enumerate all 8^5 traces (direction, phase, conversation epoch).
// Independent oracle: only adjacent matching Pre/Post for this epoch, from
// the current route, never the same completed edge twice. Ambiguity is sticky.
func TestClaudeModelHookBoundedOrder(t *testing.T) {
	const n = 1 << 15
	for trace := 0; trace < n; trace++ {
		o := claudeModelSwitchOrder{}
		saved := modelRouteA
		claimed := [2]bool{}
		pending := -1
		conflict := false
		code := trace
		for step := 0; step < 5; step++ {
			symbol := code % 8
			code /= 8
			dir := symbol & 1
			post := symbol&2 != 0
			epoch := symbol / 4
			from, to := modelRouteA, modelRouteB
			if dir == 1 {
				from, to = to, from
			}
			phase := modelSwitchPre
			if post {
				phase = modelSwitchPost
			}
			e := modelFixtureEvent(phase, from, to)
			write, ok := o.advance(e, saved, claudeModelEpoch{observed: int64(epoch + 1)})
			if ok && !post && !o.releasePre(e) {
				t.Fatal("failed to release accepted pre")
			}
			wantWrite := false
			if !conflict {
				if saved != from || claimed[dir] {
					conflict = true
				} else if !post && pending < 0 {
					pending = symbol
				} else if post && pending == (symbol&^2) {
					pending = -1
					claimed[dir] = true
					wantWrite = true
				} else {
					conflict = true
				}
			}
			if ok == conflict || wantWrite != write {
				t.Fatalf("trace=%05o step=%d: write=%v ok=%v", trace, step, write, ok)
			}
			if write {
				saved = to
			}
		}
	}
}

func TestClaudeModelHookInvalidInterveningEventDisarms(t *testing.T) {
	for _, kind := range []string{"later edge", "unknown route", "different cwd", "auto", "resume", "sdk"} {
		t.Run(kind, func(t *testing.T) {
			h := &claudeModelHook{base: session{WorkingDirectory: "/fixture"}, routes: map[string]bool{modelRouteA: true, modelRouteB: true, modelRouteC: true}}
			saved := modelRouteA
			deliver := func(e claudeModelEvent) bool {
				return h.ownedEvent(e, func() error {
					// Simulate a receipt that failed an earlier owner/review gate.
					if e.From != saved {
						return errUnverifiedModelSwitch
					}
					write, ok := h.order.advance(e, saved, claudeModelEpoch{observed: 1})
					if !ok {
						return errUnverifiedModelSwitch
					}
					if !write && e.Event == modelSwitchPre && !h.order.releasePre(e) {
						return errUnverifiedModelSwitch
					}
					if write {
						saved = e.To
					}
					return nil
				})
			}
			if !deliver(modelFixtureEvent(modelSwitchPre, modelRouteA, modelRouteB)) {
				t.Fatal("pre did not arm")
			}
			e := modelFixtureEvent(modelSwitchPre, modelRouteB, modelRouteC)
			switch kind {
			case "unknown route":
				e.To = "missing/nope"
			case "different cwd":
				e.Directory = "/different"
			case "auto", "resume", "sdk":
				e.Source = kind
			}
			deliver(e)
			if deliver(modelFixtureEvent(modelSwitchPost, modelRouteA, modelRouteB)) || saved != modelRouteA {
				t.Fatal("delayed selection overwrote saved state")
			}
		})
	}
}

func TestClaudeModelHookSocketChild(t *testing.T) {
	addr := os.Getenv("AH_MODEL_HOOK_TEST_SOCKET")
	if addr == "" {
		return
	}
	c, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.Copy(io.Discard, c)
}

func TestClaudeModelHookSocketOwnerNotServerOrAncestor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the experimental attribution contract is Linux-only")
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_ = l.SetDeadline(time.Now().Add(5 * time.Second))
	child := exec.Command(os.Args[0], "-test.run=^TestClaudeModelHookSocketChild$")
	child.Env = append(os.Environ(), "AH_MODEL_HOOK_TEST_SOCKET="+l.Addr().String())
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	remote, port := c.RemoteAddr().String(), l.Addr().(*net.TCPAddr).Port
	if !claudeHookSocketOwned(child.Process.Pid, remote, port) || claudeHookSocketOwned(os.Getpid(), remote, port) ||
		claudeHookSocketOwned(child.Process.Pid, fmt.Sprintf("192.0.2.1:%d", port), port) {
		t.Fatal("reversed or unrelated TCP ownership was accepted, or exact owner was missed")
	}
}

// Gate a real database writer and cancel the model-switch request before the
// lock can be acquired. Reopen by ID to ensure no choice appeared afterwards.
func TestClaudeModelHookCancelledWriterDoesNotPublish(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	target := session{ID: strings.Repeat("b", 32), Version: 3, MagpieModel: modelRouteA}
	if err := withSessions(func([]session) ([]session, error) { return []session{target}, nil }); err != nil {
		t.Fatal(err)
	}
	set, err := readSessionSet(root)
	if err != nil {
		t.Fatal(err)
	}
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- writeWorkspaceState(root, func(tx *sql.Tx) error { close(held); <-release; return nil })
	}()
	<-held
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	trying, finished := make(chan struct{}), make(chan error, 1)
	go func() {
		close(trying)
		finished <- writeWorkspaceStateContext(ctx, root, func(tx *sql.Tx) error {
			return editLiveSessionInTx(tx, set, target.ID, func(s *session) error { s.MagpieModel = modelRouteB; return nil })
		})
	}()
	<-trying
	cancel()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if e := <-finished; e == nil {
		t.Fatal("cancelled observer acquired publication authority")
	}
	got, err := getLiveSession(root, set, target.ID)
	if err != nil || got.MagpieModel != modelRouteA {
		t.Fatalf("cancelled request changed saved route: %v", err)
	}
}

func TestClaudeModelHookCancelledTransactionRollsBack(t *testing.T) {
	root := filepath.Join(backupTestDir(t), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	target := session{ID: strings.Repeat("a", 32), Version: 3, MagpieModel: modelRouteA}
	if err := withSessions(func([]session) ([]session, error) { return []session{target}, nil }); err != nil {
		t.Fatal(err)
	}
	set, err := readSessionSet(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err = writeWorkspaceStateContext(ctx, root, func(tx *sql.Tx) error {
		e := editLiveSessionInTx(tx, set, target.ID, func(s *session) error { s.MagpieModel = modelRouteB; return nil })
		if e != nil {
			return e
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("unexpected cancelled transaction result %v", err)
	}
	got, err := getLiveSession(root, set, target.ID)
	if err != nil || got.MagpieModel != modelRouteA {
		t.Fatalf("cancellation leaked uncommitted state: %v", err)
	}
}

// Deliver two complete, genuine pairs out of order, not just a late Post
// from a pair which was already pending. Catalog, property ownership,
// immutable run and current user UUID all agree; only From differs.
func TestClaudeModelHookCompletePairsReorderedWithoutPending(t *testing.T) {
	h := &claudeModelHook{base: session{WorkingDirectory: "/fixture"}, routes: map[string]bool{modelRouteA: true, modelRouteB: true, modelRouteC: true}}
	saved := modelRouteA
	for _, e := range []claudeModelEvent{modelFixtureEvent(modelSwitchPre, modelRouteB, modelRouteC),
		modelFixtureEvent(modelSwitchPost, modelRouteB, modelRouteC), modelFixtureEvent(modelSwitchPre, modelRouteA, modelRouteB),
		modelFixtureEvent(modelSwitchPost, modelRouteA, modelRouteB)} {
		if h.ownedEvent(e, func() error {
			write, ok := h.order.advance(e, saved, claudeModelEpoch{observed: 1})
			if write {
				saved = e.To
			}
			if !ok {
				return errUnverifiedModelSwitch
			}
			return nil
		}) {
			t.Fatal("reordered pair was accepted")
		}
	}
	if saved != modelRouteA || !h.order.uncertain {
		t.Fatal("an older complete pair rewound the saved model")
	}
}
