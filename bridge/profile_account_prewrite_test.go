package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/quick"
)

// Test at the Profile entry point with synthetic credentials, helper foreground
// processes and a Unix Herdr fixture. The endpoint is deliberately absent: it
// cannot refresh, but it must not prevent a verified idle window from saving.
func TestP3PooledProfileAccountCommitWindowEvidence(t *testing.T) {
	root := visibilityTestRoot(t)
	home := filepath.Join(root, "CODEX_HOME")
	socket := filepath.Join(root, "herdr", "commit.sock")
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("HERDR_SOCKET_PATH", socket)
	// No product binary or real backend is involved in the local logout case.
	if err := os.Symlink(mustExecutable(t), filepath.Join(root, "codex")); err != nil {
		t.Fatal(err)
	}
	binding := profileBinding{WorkspaceID: "w", ProfileID: "p", EnvironmentID: "e", Client: "codex"}
	invocations := filepath.Join(root, "codex-was-invoked")
	env := profileClientEnvironment{Home: home, Binding: binding, Environment: []string{"PATH=" + root, "HOME=" + root, "CODEX_HOME=" + home, "BRIDGE_NATIVE_CLIENT=1", "CAPTURE=" + invocations}}
	var members []session
	for _, label := range []string{"pooled", "private"} {
		s := session{ID: label, Name: label, CLI: "codex", Mode: "local", Profile: &binding, CodexHome: home, HerdrPane: label, HerdrTab: "t", HerdrSocket: socket, HerdrSocketIdentity: socketIdentity(socket), RunToken: label}
		if label == "pooled" {
			s.CodexPoolGeneration = "generation"
		}
		s.ProcessGroup = startSessionProcessGroupFixture(t, root, map[string]string{"AH_SESSION_RUN_TOKEN": s.RunToken, "CODEX_HOME": home, "AH_PROFILE_WORKSPACE": "w", "AH_PROFILE_ID": "p", "AH_PROFILE_ENVIRONMENT": "e"})
		members = append(members, s)
	}
	// The handler is replaced between sequential cases. agent.list starts idle;
	// only the critical-section observation introduces the later state.
	var handler atomic.Value
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var q struct {
				Method string
				Params struct {
					Pane string `json:"pane_id"`
				}
			}
			if json.NewDecoder(conn).Decode(&q) == nil {
				result := handler.Load().(func(string, string) any)(q.Method, q.Params.Pane)
				_ = json.NewEncoder(conn).Encode(map[string]any{"result": result})
			}
			conn.Close()
		}
	}()
	for _, tc := range []struct {
		name, native                                       string
		stale, pending, siblingBusy, logout, cancel, allow bool
	}{
		{name: "native working", native: "working"}, {name: "native blocked", native: "blocked"},
		{name: "native absent"}, {name: "stale group", native: "idle", stale: true},
		{name: "late launch_pending", native: "idle", pending: true}, {name: "private sibling starts", native: "idle", siblingBusy: true},
		{name: "logout blocked", native: "working", logout: true},
		{name: "cancellation during native check", native: "idle", cancel: true},
		{name: "idle without reachable endpoint allows storage only", native: "idle", allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var lists, criticalPaneReads atomic.Int32
			handler.Store(func(method, paneID string) any {
				if method == "agent.list" {
					list := lists.Add(1)
					var agents []herdrAgent
					for _, s := range members {
						a := herdrAgent{Pane: s.HerdrPane, Tab: s.HerdrTab, Terminal: "term", Workspace: "w", Client: "codex", Activity: "idle"}
						if list > 1 && s.Name == "private" && tc.siblingBusy {
							a.Activity = "working"
						}
						if list > 1 && s.Name == "pooled" && tc.pending {
							a.LaunchPending = true
						}
						agents = append(agents, a)
					}
					return map[string]any{"agents": agents}
				}
				s := members[0]
				if paneID == "private" {
					s = members[1]
				}
				if method == "pane.process_info" {
					return map[string]any{"process_info": map[string]any{"pane_id": s.HerdrPane, "foreground_process_group_id": s.ProcessGroup}}
				}
				if method != "pane.get" {
					return nil
				}
				// Both independently opened file descriptions must see the locks
				// held during the native prewrite observation.
				locked := true
				for _, name := range []string{"auth.lock", "auth.json.lock"} {
					f, openErr := os.OpenFile(filepath.Join(home, name), os.O_RDWR, 0)
					if openErr != nil {
						locked = false
						continue
					}
					if !errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK) {
						locked = false
					}
					f.Close()
				}
				if locked {
					criticalPaneReads.Add(1)
					if tc.cancel {
						cancel()
					}
				}
				p := map[string]any{"pane_id": s.HerdrPane, "tab_id": s.HerdrTab, "terminal_id": "term", "workspace_id": "w", "agent": "codex", "agent_status": "idle", "revision": 1}
				group := s.ProcessGroup
				if tc.stale {
					group++
				}
				if tc.native != "" {
					p["codex_program"] = codexProgramStatus{Status: tc.native, Group: group}
				}
				return map[string]any{"pane": p}
			})
			a, b := codexFixtureCredential("u", "a", "a", 4102444800), codexFixtureCredential("u", "b", "b", 4102444800)
			seedCodexAccountRegistry(t, home, "u::a", a, b)
			writeAccountFixture(t, filepath.Join(home, "auth.json"), a)
			type saved struct {
				path string
				data []byte
				info os.FileInfo
			}
			var before []saved
			for _, path := range []string{filepath.Join(home, "auth.json"), filepath.Join(home, "accounts", "registry.json"), codexSnapshotPath(home, "u::a"), codexSnapshotPath(home, "u::b")} {
				data, info, err := readCodexAccountFile(path, true)
				if err != nil || info == nil {
					t.Fatal(path, err)
				}
				before = append(before, saved{path, data, info})
			}
			var r profileAccountResult
			var commits int
			req := codexAccountRequest{Action: "switch", Selected: "u::b", commit: func() error { commits++; return nil }}
			scope := profileClientScope{Environment: env, Sessions: members}
			var err error
			if tc.logout {
				req.Action, req.Selected = "signed-out", "u::a"
				err = logOutProfileLocally(ctx, scope, req, &r, "")
			} else {
				err = switchProfileCodexLogin(ctx, scope, req, &r, "")
			}
			if tc.allow {
				if err != nil || commits != 1 || r.Selected != "u::b" || len(r.Sessions) != 2 {
					t.Fatalf("verified idle peers: commits=%d result=%+v err=%v", commits, r, err)
				}
				for _, w := range r.Sessions {
					if w.State == "switched" {
						t.Fatal("endpointless window claimed live refresh")
					}
				}
			} else {
				if err == nil || commits != 0 || len(r.Sessions) != 0 {
					t.Fatalf("invalid prewrite gate: commits=%d result=%+v err=%v", commits, r, err)
				}
				if tc.cancel && !errors.Is(err, context.Canceled) {
					t.Fatalf("lost cancellation: %v", err)
				}
				if !tc.cancel && !strings.Contains(err.Error(), "pooled") && !strings.Contains(err.Error(), "private") {
					t.Fatal("unidentified window", err)
				}
				var busy *accountTurnPending
				if wantBusy := tc.native == "working" || tc.native == "blocked" || tc.pending || tc.siblingBusy; errors.As(err, &busy) != wantBusy {
					t.Fatalf("pending=%t, want %t: %v", busy != nil, wantBusy, err)
				}
				for _, f := range before {
					data, info, err := readCodexAccountFile(f.path, true)
					if err != nil || info == nil || !os.SameFile(info, f.info) || !bytes.Equal(data, f.data) {
						t.Fatalf("%s changed before acceptance: %v", filepath.Base(f.path), err)
					}
				}
			}
			if _, statErr := os.Lstat(invocations); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("unexpected Codex invocation: %v", statErr)
			}
			if !tc.pending && !tc.siblingBusy && criticalPaneReads.Load() != 1 {
				t.Fatalf("native checks under both auth locks: %d", criticalPaneReads.Load())
			}
		})
	}
}

func TestP3PooledProfileNativeIdleProperty(t *testing.T) {
	property := func(index, flags uint8, rev uint16, group uint16) bool {
		member := session{HerdrPane: "p", HerdrTab: "t", ProcessGroup: 2 + int(group)}
		states := []string{"idle", "working", "blocked", "done", "", "unknown"}
		native := states[int(index)%len(states)]
		pane := paneReadySnapshot{herdrAgent: herdrAgent{Pane: "p", Tab: "t", Terminal: "term", Workspace: "w", Activity: states[int(index>>3)%len(states)], Client: "codex"}, Revision: 1 + uint64(rev)}
		g := member.ProcessGroup
		if flags&1 != 0 {
			g++
		}
		if flags&2 != 0 {
			pane.Revision = 0
		}
		if flags&4 != 0 {
			pane.LaunchPending = true
		}
		pane.Program, _ = json.Marshal(codexProgramStatus{Status: native, Group: g})
		want := flags&7 == 0 && native == "idle" && (pane.Activity == "idle" || pane.Activity == "done")
		return (checkCodexRefreshPane(pane, member) == nil) == want
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 1024, Rand: rand.New(rand.NewSource(20261210))}); err != nil {
		t.Fatal(err)
	}
}
