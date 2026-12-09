package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// The injected peer speaks the real Unix WS transport; it cannot use any remote
// endpoint. It intentionally emits believable NEW-account replies with an old
// RPC id and same-id notifications while the real response may report OLD.
type p3SwitchWire struct {
	selectedUser, selectedWorkspace string
	accounts                        []map[string]any
	staleFirst, notifFirst          bool
	seen                            chan []string
}

func p3PropFixtureRPC(t *testing.T) (string, chan *p3SwitchWire) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ah-prpc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "r")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	scripts := make(chan *p3SwitchWire, 1)
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var script *p3SwitchWire
		select {
		case script = <-scripts:
		case <-r.Context().Done():
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var seen []string
		defer func() { script.seen <- seen }()
		for {
			var q struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if wsjson.Read(ctx, conn, &q) != nil {
				return
			}
			if q.ID == nil {
				continue
			}
			seen = append(seen, q.Method)
			var result any = map[string]any{}
			switch q.Method {
			case "thread/start":
				result = map[string]any{"thread": map[string]any{"id": "temporary"}}
			case "accountSession/list":
				happy := map[string]any{"sessions": []map[string]any{{"userId": script.selectedUser, "selectedWorkspaceAccountId": script.selectedWorkspace, "isActive": true}}}
				if script.notifFirst {
					if wsjson.Write(ctx, conn, map[string]any{"id": *q.ID, "method": "account/updated", "result": happy}) != nil {
						return
					}
				}
				if script.staleFirst {
					if wsjson.Write(ctx, conn, map[string]any{"id": *q.ID - 1, "result": happy}) != nil {
						return
					}
				}
				result = map[string]any{"sessions": script.accounts}
			}
			if wsjson.Write(ctx, conn, map[string]any{"id": *q.ID, "result": result}) != nil {
				return
			}
		}
	})}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { _ = s.Close() })
	return socket, scripts
}

// Regression properties: stale selected-workspace UI, stale unrelated JSON-RPC
// replies, and the second per-window activity check before forcing a reload.
// One active identity at most mirrors the supported accountSession/list shape.
func TestP3RefreshReceiptProperties(t *testing.T) {
	socket, scripts := p3PropFixtureRPC(t)
	const seed int64 = 0x45504f4348
	rng := rand.New(rand.NewSource(seed))
	for i := 0; i < 96; i++ {
		user := fmt.Sprintf("u%d", rng.Intn(32))
		ws := fmt.Sprintf("w%d", rng.Intn(32))
		const variants = 4
		mode := (i / 2) % variants
		activeUser, activeWS := user, ws
		switch mode {
		case 1:
			activeWS += "-sibling"
		case 2:
			activeUser += "-sibling"
		case 3:
			activeUser += "-sibling"
			activeWS += "-sibling"
		}
		// Include both half-matching *inactive* records, even for a real match.
		accounts := []map[string]any{
			{"userId": user, "selectedWorkspaceAccountId": ws, "isActive": false},
			{"userId": activeUser, "selectedWorkspaceAccountId": activeWS, "isActive": true},
			{"userId": user + "-sibling", "selectedWorkspaceAccountId": ws, "isActive": false},
		}
		rng.Shuffle(len(accounts), func(a, b int) { accounts[a], accounts[b] = accounts[b], accounts[a] })
		script := &p3SwitchWire{user, ws, accounts, i&8 != 0, i&16 != 0, make(chan []string, 1)}
		scripts <- script
		busy := i%2 == 1
		checked := 0
		_, err := refreshCodexAccountWithCheck(context.Background(), socket, "/synthetic/project", user+"::"+ws, func() error {
			checked++
			if busy {
				return errors.New("synthetic pane became busy")
			}
			return nil
		})
		if checked != 1 || (err == nil) != (!busy && mode == 0) {
			t.Fatalf("seed=%d case=%d busy=%t mode=%d check=%d err=%v", seed, i, busy, mode, checked, err)
		}
		select {
		case methods := <-script.seen:
			var actual []string
			for _, m := range methods {
				if m == "app/list" || m == "accountSession/list" {
					actual = append(actual, m)
				}
			}
			var want []string
			if !busy {
				want = []string{"app/list", "accountSession/list"}
			}
			if !slices.Equal(actual, want) {
				t.Fatalf("seed=%d case=%d: observed reload/confirmation %q want %q", seed, i, actual, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("seed=%d case=%d: fixture did not finish", seed, i)
		}
	}
	t.Logf("seed=%d; 96 generated account/busy/old-reply traces over real local Unix RPC", seed)
}
