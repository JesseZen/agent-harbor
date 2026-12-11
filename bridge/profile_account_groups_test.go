package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPooledSwitchUsesOneRefreshPerBucketAndPinsActualGrant(t *testing.T) {
	const future = 4102444800
	const selected = "user::account"
	binding := profileBinding{"work", "profile", "codex", "env"}
	for _, tc := range []struct {
		name, fault           string
		expires               int64
		wantCalls, wantStates string
	}{
		{"fresh", "", future, "ABC", "ssss"},
		{"leader rotates expired grant", "rotate", 1, "ABC", "ssss"},
		{"cached identity without renewed grant", "", 1, "A", "nnnn"},
		{"leader cannot redeem", "401", 1, "A", "nnnn"},
		{"same-account replacement of a fresh grant", "rotate", future, "A", "nnnn"},
		{"leader echoes identity with old refresh token", "old-refresh", 1, "A", "nnnn"},
		{"file replaced by identical bytes", "replace-inode", future, "A", "nnnn"},
		{"follower changes same-account generation", "follower-replace", future, "AB", "nnnn"},
		{"an unrelated failing bucket does not confirm or poison siblings", "follower-fails", future, "ABC", "snss"},
		{"new activity after account read", "busy-after-leader", future, "A", "nnnn"},
		{"busy at mutation guard", "busy-before-leader", future, "", "nnnn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "auth.json")
			credential := codexFixtureCredential("user", "account", "before", tc.expires)
			writeAccountFixture(t, path, credential)
			initial, err := readCodexAuthFile(path)
			if err != nil {
				t.Fatal(err)
			}
			a := session{ID: "1", Name: "A1", Profile: &binding, CodexHome: "/fixture/codex", CodexPoolGeneration: "A", CodexServerSocket: "/fixture/A.sock", CodexServerSocketID: "1:1", CodexServerPID: 123}
			b, a2, c := a, a, a
			b.ID, b.CodexPoolGeneration, b.CodexServerSocket, b.CodexServerSocketID, b.CodexServerPID = "2", "B", "/fixture/B.sock", "1:2", 124
			a2.ID, a2.Name = "3", "A2"
			c.ID, c.CodexPoolGeneration, c.CodexServerSocket, c.CodexServerSocketID, c.CodexServerPID = "4", "C", "/fixture/C.sock", "1:3", 125
			live := []session{a, b, a2, c}
			attempts, acts := map[string]int{}, ""
			gate := func(group []session) error {
				g := group[0].CodexPoolGeneration
				attempts[g]++
				if g == "A" && (tc.fault == "busy-after-leader" && attempts[g] == 3 || tc.fault == "busy-before-leader" && attempts[g] == 2) {
					return errors.New("busy")
				}
				return nil
			}
			refresh := func(leader session, before func() error) error {
				if err := before(); err != nil {
					return err
				}
				g := leader.CodexPoolGeneration
				acts += g
				if g == "A" && tc.fault == "401" || g == "B" && tc.fault == "follower-fails" {
					return errors.New("not verified")
				}
				if g == "A" && (tc.fault == "rotate" || tc.fault == "old-refresh" || tc.fault == "replace-inode") || g == "B" && tc.fault == "follower-replace" {
					data := codexFixtureCredential("user", "account", "after", future)
					if tc.fault == "replace-inode" {
						data = credential
					}
					if tc.fault == "old-refresh" {
						data = []byte(strings.Replace(string(data), `"refresh_token":"after"`, `"refresh_token":"before"`, 1))
					}
					// A real atomic replacement, including the same-bytes fault.
					writeAccountFixture(t, path+".next", data)
					if err := os.Rename(path+".next", path); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			}
			out, _ := switchCodexRefreshGroups(live, path, selected, initial, gate, refresh)
			states := ""
			for i, o := range out {
				if o.ID != live[i].ID || o.Detail == "" {
					t.Fatal("wrong output identity or missing reason", i)
				}
				switch o.State {
				case "switched":
					states += "s"
				case "not confirmed":
					states += "n"
				default:
					t.Fatal(o.State)
				}
			}
			if acts != tc.wantCalls || states != tc.wantStates {
				t.Fatalf("calls=%q want %q, outcomes=%q want %q (%+v)", acts, tc.wantCalls, states, tc.wantStates, out)
			}
		})
	}
}

func TestPooledSwitchSkipsUnusedQuotaRPC(t *testing.T) {
	socket, observed := accountFixtureServer(t, "account", false)
	if err := reloadCodexAccount(t.Context(), socket, "/fixture/cwd", "user::account", nil, nil); err != nil {
		t.Fatal(err)
	}
	methods := <-observed
	if !slices.Equal(methods, []string{"initialize", "thread/start", "app/list", "accountSession/list"}) {
		t.Fatalf("unexpected grouped RPC calls: %v", methods)
	}
}

func TestPooledSwitchDoesNotElectAnEndpointlessWindow(t *testing.T) {
	for _, oldFirst := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "auth.json")
		writeAccountFixture(t, path, codexFixtureCredential("user", "account", "fixture", 4102444800))
		auth, err := readCodexAuthFile(path)
		if err != nil {
			t.Fatal(err)
		}
		live := []session{{ID: "old"}, {ID: "pooled", CodexPoolGeneration: "pooled"}}
		if !oldFirst {
			slices.Reverse(live)
		}
		count := 0
		out, _ := switchCodexRefreshGroups(live, path, "user::account", auth, func(m []session) error {
			if m[0].ID == "old" {
				return checkCodexRefreshGroup(t.Context(), m)
			}
			return nil
		}, func(s session, guard func() error) error {
			if err := guard(); err != nil {
				return err
			}
			count++
			return nil
		})
		for _, o := range out {
			if (o.State == "switched") != (o.ID == "pooled") {
				t.Errorf("old first %t, unexpected %+v", oldFirst, o)
			}
		}
		if count != 1 {
			t.Errorf("old first %t, refresh calls %d, want one", oldFirst, count)
		}
	}
}

func TestPooledSwitchRequiresNativeIdleNotMissingLaunchPending(t *testing.T) {
	member := session{HerdrPane: "p", HerdrTab: "t", ProcessGroup: 31}
	// Real pane.get does not include launch_pending. agent_status may continue
	// showing idle across a foreground change or while native evidence is late.
	for _, tc := range []struct {
		name, program string
		valid         bool
	}{
		{"only general idle", "", false},
		{"old foreground", `,"codex_program":{"status":"idle","group":30}`, false},
		{"newly blocked", `,"codex_program":{"status":"blocked","group":31}`, false},
		{"newly working", `,"codex_program":{"status":"working","group":31}`, false},
		{"same foreground idle", `,"codex_program":{"status":"idle","group":31}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pane paneReadySnapshot
			if err := json.Unmarshal([]byte(`{"pane_id":"p","tab_id":"t","terminal_id":"term","workspace_id":"work","agent":"codex","agent_status":"idle","revision":10`+tc.program+`}`), &pane); err != nil {
				t.Fatal(err)
			}
			if err := checkCodexRefreshPane(pane, member); (err == nil) != tc.valid {
				t.Fatalf("admitted=%t want=%t (%v)", err == nil, tc.valid, err)
			}
		})
	}
}
