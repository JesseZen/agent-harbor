package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type poolPeerCtx struct{}
type codexPoolRelay struct {
	owner         codexPoolOwner
	member        codexPoolMember
	binary        string
	dir           *os.File
	target, probe *net.UnixListener
	server        *http.Server
	stop          context.CancelFunc
	ready         chan struct{}
	mu            sync.Mutex
	pid, active   int
	closed        bool
	relays        sync.WaitGroup
}
type poolRelayReceipt struct {
	Member               codexPoolMember
	Generation, SocketID string
	PID, Client          int
}

func poolUnixPeer(c net.Conn) int {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return 0
	}
	var pid int
	if raw.Control(func(fd uintptr) { pid = selectionPeerPID(int(fd)) }) != nil {
		return 0
	}
	return pid
}

func newCodexPoolRelay(o codexPoolOwner, binary string, m codexPoolMember) (*codexPoolRelay, error) {
	// Keep data inside the Profile-owned runtime even for long Sun paths.
	path, err := os.MkdirTemp(o.Directory, "member-")
	if err != nil {
		return nil, err
	}
	d, err := os.Open(path)
	if err != nil {
		os.RemoveAll(path)
		return nil, err
	}
	base := path
	if len(filepath.Join(base, "t")) >= 100 {
		base = "/proc/" + strconv.Itoa(os.Getpid()) + "/fd/" + strconv.Itoa(int(d.Fd()))
	}
	r := &codexPoolRelay{owner: o, member: m, binary: binary, dir: d, ready: make(chan struct{})}
	r.target, err = net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(base, "t"), Net: "unix"})
	if err != nil {
		d.Close()
		os.RemoveAll(path)
		return nil, err
	}
	r.probe, err = net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(base, "v"), Net: "unix"})
	if err != nil {
		r.target.Close()
		d.Close()
		os.RemoveAll(path)
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	r.server = &http.Server{Handler: http.HandlerFunc(r.serveTUI), ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 64 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, poolPeerCtx{}, poolUnixPeer(c))
		},
		ErrorLog: log.New(io.Discard, "", 0)}
	go func() { _ = r.server.Serve(r.target) }()
	go r.serveProbes()
	return r, nil
}
func (r *codexPoolRelay) bindPID(pid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pid == 0 && pid > 1 {
		r.pid = pid
		close(r.ready)
	}
}

func (r *codexPoolRelay) serveTUI(w http.ResponseWriter, req *http.Request) {
	// The official TUI can connect between cmd.Start and record publication.
	select {
	case <-r.ready:
	case <-req.Context().Done():
		return
	case <-time.After(5 * time.Second):
		http.Error(w, "runner not ready", 503)
		return
	}
	peer, _ := req.Context().Value(poolPeerCtx{}).(int)
	r.mu.Lock()
	if peer <= 1 || r.pid != peer || r.closed {
		r.mu.Unlock()
		http.Error(w, "not this client", 403)
		return
	}
	r.relays.Add(1)
	r.mu.Unlock()
	defer r.relays.Done()
	clientExe, ce := os.Stat("/proc/" + strconv.Itoa(peer) + "/exe")
	daemonExe, de := os.Stat("/proc/" + strconv.Itoa(r.owner.PID) + "/exe")
	if ce != nil || de != nil || !os.SameFile(clientExe, daemonExe) {
		http.Error(w, "Codex executable changed", 403)
		return
	}
	f, e := readProcessFacts(peer)
	if e != nil || f.Executable != r.binary || f.Variables["AGENT_HARBOR_SESSION_ID"] != r.member.Session || f.Variables["AH_SESSION_RUN_TOKEN"] != r.member.Run ||
		!r.owner.live() || req.Method != "GET" || !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "unverified Codex client", 403)
		return
	}
	active := false
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		path, e := codexRPCDialPath(r.owner.Socket)
		if e != nil {
			return nil, e
		}
		c, e := (&net.Dialer{}).DialContext(ctx, "unix", path)
		if e != nil {
			return nil, e
		}
		if poolUnixPeer(c) != r.owner.PID || !r.owner.live() {
			c.Close()
			return nil, errors.New("Codex daemon changed")
		}
		return c, nil
	}}
	defer transport.CloseIdleConnections()
	p := httputil.ReverseProxy{Transport: transport, ErrorLog: log.New(io.Discard, "", 0),
		Rewrite: func(q *httputil.ProxyRequest) {
			q.Out.URL.Scheme = "http"
			q.Out.URL.Host = "localhost"
			q.Out.Host = req.Host
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
				return errors.New("Codex did not accept the client")
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.closed {
				return errors.New("member closed")
			}
			r.active++
			active = true
			return nil
		}}
	p.ServeHTTP(w, req)
	if active {
		r.mu.Lock()
		r.active--
		r.mu.Unlock()
	}
}

// A probe is read-only. It cannot open a native connector, acquire a lease,
// claim a different run or see any Codex protocol data.
func (r *codexPoolRelay) serveProbes() {
	for {
		c, err := r.probe.AcceptUnix()
		if err != nil {
			return
		}
		r.mu.Lock()
		live := !r.closed && r.active > 0
		pid := r.pid
		r.mu.Unlock()
		reply := poolRelayReceipt{}
		if live {
			reply = poolRelayReceipt{r.member, r.owner.Generation, r.owner.SocketID, r.owner.PID, pid}
		}
		_ = c.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		_ = json.NewEncoder(c).Encode(reply)
		_ = c.Close()
	}
}
func (r *codexPoolRelay) close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.stop()
	r.server.Close()
	r.target.Close()
	r.probe.Close()
	r.relays.Wait()
	path := r.dir.Name()
	r.dir.Close()
	_ = os.RemoveAll(path)
}
func verifyCodexPoolRelay(s session) bool {
	if s.Profile == nil || s.RunnerPID <= 1 || s.ProcessGroup <= 1 || !poolGenerationOK(s.CodexPoolDirectory, s.CodexPoolGeneration) || s.CodexPoolProbe == "" {
		return false
	}
	c, e := net.DialTimeout("unix", s.CodexPoolProbe, 350*time.Millisecond)
	if e != nil {
		return false
	}
	defer c.Close()
	if poolUnixPeer(c) != s.RunnerPID {
		return false
	}
	_ = c.SetReadDeadline(time.Now().Add(350 * time.Millisecond))
	var v poolRelayReceipt
	if json.NewDecoder(io.LimitReader(c, 4096)).Decode(&v) != nil || v != (poolRelayReceipt{codexPoolMember{s.ID, s.RunToken}, s.CodexPoolGeneration, s.CodexServerSocketID, s.CodexServerPID, s.ProcessGroup}) {
		return false
	}
	f, e := readProcessFacts(s.ProcessGroup)
	return e == nil && f.Variables["AH_SESSION_RUN_TOKEN"] == s.RunToken && f.Variables["AGENT_HARBOR_SESSION_ID"] == s.ID && profileProcessMatches(s, f)
}
