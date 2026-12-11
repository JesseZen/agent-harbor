//go:build routeguard_acceptance && linux

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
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

type acceptanceReadNotice struct {
	io.ReadCloser
	once sync.Once
	ch   chan struct{}
}

func (p *acceptanceReadNotice) Read(b []byte) (int, error) {
	n, e := p.ReadCloser.Read(b)
	if n > 0 {
		p.once.Do(func() { close(p.ch) })
	}
	return n, e
}

type acceptanceWire struct{ path, auth, pin, model, body, foreign string }

func waitAcceptance[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case x := <-c:
		return x
	case <-time.After(5 * time.Second):
		t.Fatal("timed out at deterministic barrier")
	}
	var z T
	return z
}

// The *real* proxy HTTP ingress, process TCP ownership check, SQLite session
// read, full-body buffering, route rewrite, cancellation and HTTP transport
// are used. To isolate transport ordering from CLI/Herdr hook tests, the
// selection itself is made at the documented mutex/DB publication seam.
func TestRouteGuardIndependentIngressFence(t *testing.T) {
	const a, b = "alpha/shared", "beta/shared"
	seen := make(chan acceptanceWire, 16)
	releaseOld := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseOld) }) }
	defer release()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		var body struct{ Model string }
		_ = json.Unmarshal(data, &body)
		seen <- acceptanceWire{r.URL.RequestURI(), r.Header.Get("Authorization"), r.Header.Get("X-Harbor-Strict-Route"), body.Model, string(data), r.Header.Get("X-Provider-Hint")}
		if strings.Contains(string(data), "old-frozen") {
			select {
			case <-releaseOld:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}]}`)
	}))
	defer up.Close()
	root := filepath.Join(t.TempDir(), "workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	pid := os.Getpid()
	s, _ := claudeReadyFixture()
	s.Version = 3
	s.ID = strings.Repeat("a", 32)
	s.Started = true
	s.CLI = claudeClient
	s.Mode = "magpie"
	s.MagpieModel = a
	s.MagpieURL = up.URL
	s.InstanceID = "gateway"
	s.InstanceSnapshot = &magpieInstance{ID: "gateway", Kind: "external", Address: up.URL, ConfigDir: "/synthetic-gateway"}
	s.ClaudeEnvironment = &claudeSessionEnvironment{MagpieURL: up.URL, MagpieModel: a, StrictRouteBinding: strings.Repeat("c", 64)}
	s.RunToken = "synthetic-run"
	s.RunnerPID = pid
	s.ProcessGroup = pid
	if err := withSessions(func([]session) ([]session, error) { return []session{s}, nil }); err != nil {
		t.Fatal(err)
	}
	set, err := readSessionSet(root)
	if err != nil {
		t.Fatal(err)
	}
	h := &claudeModelHook{root: root, set: set, run: s.RunToken, base: s, apiSecret: "proxy-only-fixture", gatewayKey: "gateway-only-fixture",
		active: a, routes: map[string]bool{a: true, b: true}, tokens: map[string]string{a: strings.Repeat("a", 64), b: strings.Repeat("b", 64)},
		slots: make(chan struct{}, 4), flights: make(map[uint64]context.CancelFunc), transport: claudeGuardTransport()}
	h.bindings = map[string]string{a: strings.Repeat("c", 64), b: strings.Repeat("d", 64)}
	h.pid.Store(int64(pid))
	defer h.transport.CloseIdleConnections()
	prefixSeen := make(chan struct{})
	in := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Partial") == "yes" {
			r.Body = &acceptanceReadNotice{ReadCloser: r.Body, ch: prefixSeen}
		}
		h.serveAPI(w, r)
	}))
	h.address = in.Listener.Addr().String()
	h.port = in.Listener.Addr().(*net.TCPAddr).Port
	in.Start()
	defer in.Close()
	tx := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer tx.CloseIdleConnections()
	client := &http.Client{Transport: tx, Timeout: 5 * time.Second}
	const path = "/v1/messages?beta=true"
	send := func(path string, body io.Reader, partial bool) (int, error) {
		req, err := http.NewRequest("POST", in.URL+path, body)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Api-Key", h.apiSecret)
		req.Header.Set("X-Provider-Hint", "ignored")
		if partial {
			req.Header.Set("X-Test-Partial", "yes")
		}
		rsp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		_, _ = io.Copy(io.Discard, rsp.Body)
		_ = rsp.Body.Close()
		return rsp.StatusCode, nil
	}
	complete := func(v string) io.Reader {
		return strings.NewReader(fmt.Sprintf(`{"model":"alpha/shared","stream":true,"messages":[{"role":"user","content":"%s"}]}`, v))
	}
	heldResult := make(chan int, 1)
	go func() { status, _ := send(path, complete("old-frozen"), false); heldResult <- status }()
	old := waitAcceptance(t, seen)
	if old.model != a || old.pin != h.tokens[a] || !strings.Contains(old.body, "old-frozen") {
		t.Fatal("old admission did not reach its pinned route")
	}
	rd, wr := io.Pipe()
	defer rd.Close()
	defer wr.Close()
	partialResult := make(chan int, 1)
	go func() { status, _ := send(path, rd, true); partialResult <- status }()
	if _, err := io.WriteString(wr, `{"model":"alpha/shared","stream":true,"messages":[{"role":"user","content":"`); err != nil {
		t.Fatal(err)
	}
	waitAcceptance(t, prefixSeen)
	// Only now switch, while one response and one body spanning the
	// acknowledgement remain active. There is no polling/timing assumption.
	h.mu.Lock()
	err = writeWorkspaceState(root, func(tx *sql.Tx) error {
		return editLiveSessionInTx(tx, set, s.ID, func(cur *session) error {
			cur.MagpieModel = b
			cur.ClaudeEnvironment.MagpieModel = b
			cur.ClaudeEnvironment.StrictRouteBinding = h.bindings[b]
			return nil
		})
	})
	if err == nil {
		h.active = b
		h.breakFlightsLocked()
	}
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	const newNonce = "post-ack-data"
	if _, err := io.WriteString(wr, newNonce+`"}]}`); err != nil {
		t.Fatal(err)
	}
	_ = wr.Close()
	if status := waitAcceptance(t, partialResult); status != http.StatusConflict {
		t.Fatalf("body crossing commit status=%d", status)
	}
	release()
	waitAcceptance(t, heldResult) // may be cancelled or may have completed with old frozen bytes
	status, err := send(path, complete(newNonce), false)
	if err != nil || status != 200 {
		t.Fatalf("fresh admission: status=%d err=%v", status, err)
	}
	fresh := waitAcceptance(t, seen)
	if fresh.model != b || fresh.pin != h.tokens[b] || fresh.path != claudeStrictMessages || !strings.Contains(fresh.body, newNonce) ||
		fresh.auth != "Bearer "+h.gatewayKey || fresh.foreign != "" {
		t.Fatal("fresh request did not reach selected strict transport exclusively")
	}
	if status, _ = send("/v1/messages/count_tokens", complete("count-body-marker"), false); status < 400 {
		t.Fatal("unsupported count endpoint was accepted")
	}
	h.mu.Lock()
	h.order.uncertain = true
	h.breakFlightsLocked()
	h.mu.Unlock()
	if status, _ = send(path, complete("uncertain-body-marker"), false); status < 400 {
		t.Fatal("unknown state admitted a new body")
	}
	select {
	case <-seen:
		t.Fatal("an extra content-bearing request reached fake gateway")
	default:
	}
}
