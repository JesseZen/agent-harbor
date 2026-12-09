package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// TestMain dispatches ONLY the test binary acting as the native child. No
// external Codex executable, network interface, credential or model is used.
func p3PropDaemon(endpoint string) int {
	path, ok := strings.CutPrefix(endpoint, "unix://")
	if !ok {
		return 2
	}
	l, e := net.Listen("unix", path)
	if e != nil {
		return 2
	}
	defer l.Close()
	var mounted sync.Map
	e = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			var q struct {
				ID     json.RawMessage
				Method string
				Params struct {
					ThreadID string `json:"threadId"`
				}
			}
			if wsjson.Read(r.Context(), c, &q) != nil {
				return
			}
			if len(q.ID) > 0 {
				result := map[string]any{"pid": os.Getpid()}
				if q.Method == "thread/resume" && q.Params.ThreadID != "" {
					mounted.Store(q.Params.ThreadID, true)
				}
				if _, ok := mounted.Load(q.Params.ThreadID); ok && (q.Method == "thread/read" || q.Method == "thread/resume") {
					result = map[string]any{"thread": map[string]any{"id": q.Params.ThreadID, "status": map[string]any{"type": "idle"}}}
				}
				if wsjson.Write(r.Context(), c, map[string]any{"id": q.ID, "result": result}) != nil {
					return
				}
			}
		}
	}))
	if e != nil {
		return 1
	}
	return 0
}

func p3PropThread(id string) string {
	h := sha256.Sum256([]byte(id))
	return fmt.Sprintf("11111111-1111-4111-8111-%x", h[:6])
}

// Synthetic TUI runs in a separate process. The kernel peer PID, executable,
// run markers, upgraded socket, keeper/child and inode evidence remain real.
func TestP3PropClient(t *testing.T) {
	path := os.Getenv("HARBOR_TEST_P3_ENDPOINT")
	if path == "" {
		t.Skip("subprocess helper")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	c, _, e := websocket.Dial(ctx, "ws://localhost/rpc", &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}})
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseNow()
	var reply struct{ Result struct{ PID int } }
	if e = wsjson.Write(ctx, c, map[string]any{"id": 1, "method": "fixture/pid"}); e != nil {
		t.Fatal(e)
	}
	if e = wsjson.Read(ctx, c, &reply); e != nil {
		t.Fatal(e)
	}
	thread := p3PropThread(os.Getenv("AGENT_HARBOR_SESSION_ID"))
	if e = wsjson.Write(ctx, c, map[string]any{"id": 2, "method": "thread/resume", "params": map[string]string{"threadId": thread}}); e != nil {
		t.Fatal(e)
	}
	var mounted struct {
		Result struct{ Thread struct{ ID string } }
	}
	if e = wsjson.Read(ctx, c, &mounted); e != nil || mounted.Result.Thread.ID != thread {
		t.Fatalf("fixture pane did not mount its own thread: %v", e)
	}
	fmt.Println("P3-READY", reply.Result.PID)
	_, _ = io.Copy(io.Discard, os.Stdin)
}

type p3PropMember struct {
	lease *ownedCodexServer
	row   session
	stop  func()
}

func p3PropMount(t *testing.T, binary string, env []string, member codexPoolMember, lease *ownedCodexServer, profile *profileBinding, home string) p3PropMember {
	t.Helper()
	cmd := exec.Command(binary, "-test.run=^TestP3PropClient$")
	cmd.Env = append(append([]string(nil), env...), "HARBOR_TEST_P3_ENDPOINT="+lease.poolTarget, "AH_SESSION_RUN_TOKEN="+member.Run, "AGENT_HARBOR_SESSION_ID="+member.Session)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	cmd.Stderr = os.Stderr
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	lease.bindPoolClient(cmd.Process.Pid)
	var once sync.Once
	stop := func() { once.Do(func() { _ = in.Close(); _ = cmd.Wait() }) }
	t.Cleanup(stop)
	line := make(chan string, 1)
	go func() {
		s := bufio.NewScanner(out)
		if s.Scan() {
			line <- s.Text()
		} else {
			line <- ""
		}
	}()
	select {
	case s := <-line:
		if s != "P3-READY "+strconv.Itoa(lease.pid) {
			t.Fatalf("synthetic TUI did not reach its verified daemon: %q", s)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("synthetic TUI did not connect")
	}
	row := session{CLI: "codex", ID: member.Session, RunToken: member.Run, RunnerPID: os.Getpid(), ProcessGroup: cmd.Process.Pid, Profile: profile, CodexHome: home,
		CodexPoolGeneration: lease.poolGeneration, CodexPoolDirectory: lease.poolDirectory, CodexPoolProbe: lease.poolProbe, CodexServerPID: lease.pid, CodexServerSocket: lease.socket, CodexServerSocketID: lease.socketID}
	return p3PropMember{lease, row, stop}
}

func TestP3PoolLeaseInterleavings(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SO_PEERCRED and Linux keeper ownership")
	}
	const seed int64 = 0x4c45415345
	rng := rand.New(rand.NewSource(seed))
	// Short, private native socket paths even when go's -test.tmpdir is long.
	root, e := os.MkdirTemp("/tmp", "ah-p3-prop-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	bin, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	bin, e = filepath.EvalSymlinks(bin)
	if e != nil {
		t.Fatal(e)
	}
	profile := &profileBinding{Client: "codex", WorkspaceID: "workspace", ProfileID: "profile", EnvironmentID: "env"}
	env := profileProcessEnvironment([]string{"HOME=" + root, "CODEX_HOME=" + root, "TMPDIR=" + root, "HARBOR_TEST_P3_NATIVE=1", "GOMAXPROCS=2", "GORACE=atexit_sleep_ms=0"}, profile)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	key := func(i int) string { return strings.Repeat(strconv.Itoa(1+i%2), 64) }
	acquire := func(i int, m codexPoolMember) (*ownedCodexServer, error) {
		return acquireCodexPool(ctx, root, key(i), bin, root, nil, env, m)
	}
	const size = 6
	type got struct {
		i   int
		l   *ownedCodexServer
		err error
	}
	replies := make(chan got, size)
	start := make(chan struct{})
	ids := make([]codexPoolMember, size)
	members := make([]p3PropMember, size)
	for _, i := range rng.Perm(size) {
		ids[i] = codexPoolMember{fmt.Sprintf("session-%d", i), fmt.Sprintf("run-%d", i)}
		go func(i int, m codexPoolMember) { <-start; l, err := acquire(i, m); replies <- got{i, l, err} }(i, ids[i])
	}
	close(start)
	var first error
	for range size {
		g := <-replies
		if g.err != nil {
			if first == nil {
				first = g.err
			}
			continue
		}
		members[g.i].lease = g.l
		t.Cleanup(g.l.Close)
	}
	if first != nil {
		t.Fatalf("race to acquire: %v", first)
	}
	for i := range members {
		if (members[i].lease.pid == members[0].lease.pid) != (i%2 == 0) || (members[i].lease.poolGeneration == members[0].lease.poolGeneration) != (i%2 == 0) {
			t.Fatalf("seed=%d: wrong owner partition at %d", seed, i)
		}
		a := members[i].lease
		members[i] = p3PropMount(t, bin, env, ids[i], a, profile, root)
	}
	// A separate runner process acquires the same key, then exits without
	// releasing its claim in Go. The gate/lease must be kernel backed.
	external := exec.CommandContext(ctx, bin, "-test.run=^TestP3ExternalRunnerHelper$")
	external.Env = append(append([]string(nil), env...), "HARBOR_TEST_P3_RUNNER_ROOT="+root, "HARBOR_TEST_P3_RUNNER_KEY="+key(0))
	output, exitErr := external.CombinedOutput()
	var exited *exec.ExitError
	if !errors.As(exitErr, &exited) || exited.ExitCode() != 68 || strings.TrimSpace(string(output)) != "P3-OTHER "+members[0].lease.poolGeneration+" "+strconv.Itoa(members[0].lease.pid) {
		t.Fatalf("separate abruptly exiting runner did not share verified owner: %q, %v", output, exitErr)
	}
	// Make a real lock deadline compete with healthy existing leases.
	lock, err := openRestoreLock(filepath.Join(root, "codex-pools-v1", key(0), "gate"), false)
	if err != nil {
		t.Fatal(err)
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		t.Fatal(err)
	}
	deadline, abort := context.WithTimeout(ctx, 35*time.Millisecond)
	extra, err := acquireCodexPool(deadline, root, key(0), bin, root, nil, env, codexPoolMember{"late", "deadline"})
	abort()
	_ = lock.Close()
	if extra != nil {
		extra.Close()
		t.Fatal("expired acquisition reserved a member")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked acquire did not propagate deadline: %v", err)
	}
	if d, err := acquire(0, ids[0]); err == nil {
		d.Close()
		t.Fatal("duplicate same-run lease replaced its witness")
	}
	rows := func(parity int, except int) []session {
		var r []session
		for i, m := range members {
			if i%2 == parity && i != except {
				r = append(r, m.row)
			}
		}
		return r
	}
	for k := 0; k < 2; k++ {
		all := rows(k, -1)
		if !verifyCodexPoolMembers(all) || verifyCodexPoolMembers(all[1:]) {
			t.Fatalf("full membership or omitted live sibling misclassified, lane=%d", k)
		}
		// A real successful server read coexists with *no* evidence which
		// window mounted this UUID. The B1 production gate must disagree.
		sibling := p3PropThread(all[1].ID)
		rpc, err := connectCodexRPC(ctx, all[0].CodexServerSocket)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Thread struct {
				ID     string
				Status struct{ Type string }
			}
		}
		err = rpc.call(ctx, "thread/read", map[string]any{"threadId": sibling}, &body)
		_ = rpc.conn.CloseNow()
		if err != nil || body.Thread.ID != sibling || body.Thread.Status.Type != "idle" {
			t.Fatal("sibling thread was not visible in fixture")
		}
		if e := verifyLoadedCodexThread(ctx, all[0], sibling); e == nil {
			t.Fatal("shared server's idle thread/read falsely proved this pane mounted its sibling UUID")
		}
		impostor := all[0]
		impostor.CodexPoolProbe = all[1].CodexPoolProbe
		if verifyCodexServer(impostor) {
			t.Fatal("accepted another pane's live socket witness")
		}
	}
	departed := 2 * rng.Intn(3)
	members[departed].stop()
	members[departed].lease.Close()
	if verifyCodexServer(members[departed].row) || !verifyCodexPoolMembers(rows(0, departed)) || !verifyCodexPoolMembers(rows(1, -1)) {
		t.Fatal("detaching one member invalidated a sibling or left a stale live receipt")
	}
	// Independently kill only the synthetic native daemon just proven to belong
	// to lane 0; replace it BEFORE releasing old leases, then deliver old closes.
	victim := (departed + 2) % size
	old := members[victim].row
	if !verifyCodexServer(old) {
		t.Fatal("refusing fault injection without a live test-owned witness")
	}
	if err := syscall.Kill(old.CodexServerPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(4 * time.Second)
	for codexSocketIdentity(old.CodexServerSocket) != "" && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	if verifyCodexServer(old) || !verifyCodexPoolMembers(rows(1, -1)) {
		t.Fatal("fault was not confined to one daemon generation")
	}
	successor := codexPoolMember{"successor", "new-run"}
	next, e := acquire(0, successor)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(next.Close)
	if next.poolGeneration == old.CodexPoolGeneration {
		t.Fatal("replacement reused gen")
	}
	active := p3PropMount(t, bin, env, successor, next, profile, root)
	for _, i := range rng.Perm(size) {
		if i%2 == 0 {
			members[i].stop()
			members[i].lease.Close()
		}
	}
	if !verifyCodexPoolMembers([]session{active.row}) || !verifyCodexPoolMembers(rows(1, -1)) {
		t.Fatal("stale releases affected a fresh generation or independent lane")
	}
	active.stop()
	next.Close()
	until = time.Now().Add(5 * time.Second)
	for codexSocketIdentity(next.socket) != "" && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	if codexSocketIdentity(next.socket) != "" {
		t.Fatal("final lease release failed to retire its daemon")
	}
	t.Logf("seed=%d; %d parallel leases, 2 keys, kernel-peer receipts, sibling probe, detach, daemon fault, ABA replacement, idle reap", seed, size)
}

func TestP3ReviewedAndStatusLineRemainPrivate(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("pool platform")
	}
	t.Setenv(codexPoolOptIn, "1")
	dir, err := os.MkdirTemp("/tmp", "ah-p3-b1-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	profile := &profileBinding{Client: "codex", WorkspaceID: "w", ProfileID: "p", EnvironmentID: "e"}
	e := profileClientEnvironment{Kind: profileIsolated, Home: dir, Runtime: dir}
	ids := map[int]bool{}
	// Keep all servers alive while comparing; a status callback or a lazy
	// reviewed mount may not be shared, even for identical effective options.
	for i := 0; i < 6; i++ {
		s := session{CLI: "codex", Mode: "local", Profile: profile, WorkingDirectory: dir, ID: fmt.Sprintf("window-%d", i)}
		proof := i%3 != 0
		if i%3 != 1 {
			s.CodexOptions = &codexOptions{StatusLine: "harbor"}
		}
		env := profileProcessEnvironment([]string{"HOME=" + dir, "TMPDIR=" + dir, "CODEX_HOME=" + dir, "HARBOR_TEST_P3_NATIVE=1", "GOMAXPROCS=2", "GORACE=atexit_sleep_ms=0"}, profile)
		srv, err := codexServerForRun(s, e, bin, nil, env, fmt.Sprintf("run-%d", i), proof)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(srv.Close)
		if srv.poolGeneration != "" || srv.member != nil || srv.pid <= 1 || ids[srv.pid] {
			t.Fatalf("window %d received a shared/duplicate owner", i)
		}
		ids[srv.pid] = true
	}
	t.Log("six simultaneous reviewed/statusline windows remained private with pooling enabled")
}

// Exercised only as a distinct OS runner. Exit immediately to model a runner
// crash without invoking Go defers; the parent's test checks surviving peers.
func TestP3ExternalRunnerHelper(t *testing.T) {
	root := os.Getenv("HARBOR_TEST_P3_RUNNER_ROOT")
	if root == "" {
		t.Skip("subprocess helper")
	}
	b, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	b, e = filepath.EvalSymlinks(b)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lease, e := acquireCodexPool(ctx, root, os.Getenv("HARBOR_TEST_P3_RUNNER_KEY"), b, root, nil, os.Environ(), codexPoolMember{"external", "abandoned"})
	if e != nil {
		t.Fatal(e)
	}
	fmt.Println("P3-OTHER", lease.poolGeneration, lease.pid)
	os.Exit(68)
}
