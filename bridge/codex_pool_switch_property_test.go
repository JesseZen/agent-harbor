package main

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Model a Profile switch, not a guessed credential-cache lookup: the real file
// parser and production gating/group orchestration are used; only Herdr and
// daemon calls are replaced. Each injected failure touches a named phase.
func TestP3SwitchBarrierProperty(t *testing.T) {
	const seed int64 = 0x535749544348
	rng := rand.New(rand.NewSource(seed))
	path := filepath.Join(t.TempDir(), "auth.json")
	epoch := time.Now().Unix()
	profile := profileBinding{Client: "codex", WorkspaceID: "workspace", ProfileID: "profile", EnvironmentID: "env"}
	const selected = "user::chosen"
	for i := 0; i < 96; i++ {
		lanes := 2 + rng.Intn(4)
		// Ensure every lane is nonempty but shuffle first arrival/member order.
		var live []session
		for lane := 0; lane < lanes; lane++ {
			for j, n := 0, 1+rng.Intn(6); j < n; j++ {
				ordinal := len(live)
				live = append(live, session{CLI: "codex", ID: fmt.Sprintf("s-%d", ordinal), Name: fmt.Sprintf("pane-%d", ordinal), RunToken: fmt.Sprintf("r-%d", ordinal), CodexHome: "/fixture/home", Profile: &profile, CodexServerPID: 9000 + lane, CodexServerSocket: fmt.Sprintf("/fixture/b%d/rpc", lane), CodexServerSocketID: fmt.Sprintf("1:%d", 100+lane), CodexPoolGeneration: fmt.Sprintf("g%d", lane), CodexPoolDirectory: fmt.Sprintf("/fixture/b%d", lane), CodexPoolProbe: fmt.Sprintf("/fixture/p%d", ordinal)})
			}
		}
		rng.Shuffle(len(live), func(a, b int) { live[a], live[b] = live[b], live[a] })
		leader := live[0].CodexServerPID
		// Alternate selecting the first vs another lane; a leader fails closed
		// before any followers can touch the same single-use grant.
		target := leader
		if i&1 == 1 {
			for _, member := range live {
				if member.CodexServerPID != leader {
					target = member.CodexServerPID
					break
				}
			}
		}
		mode := (i / 2) % 6
		fresh := epoch + 3600
		if mode == 4 {
			fresh = epoch - 120
		}
		writeAccountFixture(t, path, codexFixtureCredential("user", "chosen", fmt.Sprintf("synthetic-%d", i), fresh))
		initial, err := readCodexAuthFile(path)
		if err != nil {
			t.Fatal(err)
		}
		entered := false
		didReload := map[int]int{}
		guardCalls := map[int]int{}
		check := func(group []session) error {
			if len(group) == 0 {
				return errors.New("empty check group")
			}
			pid := group[0].CodexServerPID
			if pid == target && (mode == 1 && !entered || mode == 2 && entered || mode == 3 && didReload[pid] > 0) {
				return errors.New("synthetic membership changed")
			}
			return nil
		}
		refresh := func(s session, guard func() error) error {
			entered = true
			defer func() { entered = false }()
			guardCalls[s.CodexServerPID]++
			if err := guard(); err != nil {
				return err
			}
			didReload[s.CodexServerPID]++
			if s.CodexServerPID == target && mode == 5 {
				return errors.New("synthetic identity not confirmed")
			}
			return nil
		}
		out, _ := switchCodexRefreshGroups(live, path, selected, initial, check, refresh)
		if len(out) != len(live) {
			t.Fatalf("seed=%d case=%d: lost outcomes %d/%d", seed, i, len(out), len(live))
		}
		for j, o := range out {
			pid := live[j].CodexServerPID
			if o.ID != live[j].ID {
				t.Fatalf("seed=%d case=%d: receipt moved to another window at %d", seed, i, j)
			}
			switched := o.State == "switched"
			// A green trace must actually reload once per *bucket*, not silently
			// declare success without touching the daemon. Failures may be
			// conservative; never accept stale proof or reuse a spent grant.
			if mode == 0 && (!switched || didReload[pid] != 1) {
				t.Fatalf("seed=%d case=%d: healthy pane %s state=%q reloads=%v detail=%q", seed, i, o.ID, o.State, didReload, o.Detail)
			}
			if switched && (didReload[pid] != 1 || mode == 4 || mode != 0 && pid == target) {
				t.Fatalf("seed=%d case=%d: unproven success pane=%s mode=%d pid=%d target=%d reloads=%v", seed, i, o.ID, mode, pid, target, didReload)
			}
		}
		if mode == 1 || mode == 2 {
			if didReload[target] != 0 {
				t.Fatalf("seed=%d case=%d: mutated invalid membership lane; %+v", seed, i, didReload)
			}
		}
		if mode == 4 || mode != 0 && target == leader {
			for pid, n := range didReload {
				if pid != leader && n != 0 {
					t.Fatalf("seed=%d case=%d: follower escaped failed leader gate: %v", seed, i, didReload)
				}
			}
		}
		for pid, n := range didReload {
			if n > 1 || guardCalls[pid] < n {
				t.Fatalf("seed=%d case=%d: duplicate or unguarded bucket refresh: %v", seed, i, didReload)
			}
		}
	}
	t.Logf("seed=%d; 96 shuffled live sets, six failure phases, one conditional reload per eligible bucket", seed)
}

// A → B → identical A can defeat a selected-account/byte-only recheck. Use
// atomic replacements in the isolated fixture; holding the original inode
// open makes an actual different file generation unambiguous on every run.
func TestP3StaleFileABAProperty(t *testing.T) {
	const seed int64 = 0x414241
	rng := rand.New(rand.NewSource(seed))
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	for i := 0; i < 32; i++ {
		stamp := time.Now().Add(time.Hour).Unix()
		a := codexFixtureCredential("u", "A", fmt.Sprintf("synthetic-%d", i), stamp)
		b := codexFixtureCredential("u", "B", "synthetic-B", stamp)
		writeAccountFixture(t, path, a)
		before, e := readCodexAuthFile(path)
		if e != nil {
			t.Fatal(e)
		}
		old, e := os.Open(path)
		if e != nil {
			t.Fatal(e)
		}
		rows := make([]session, 2+rng.Intn(5))
		for j := range rows {
			rows[j].ID = fmt.Sprintf("private-%d", j)
			rows[j].Name = rows[j].ID
		}
		culprit := 1 + rng.Intn(len(rows)-1)
		calls := 0
		outcomes, _ := switchCodexRefreshGroups(rows, path, "u::A", before, func([]session) error { return nil }, func(s session, guard func() error) error {
			if err := guard(); err != nil {
				return err
			}
			if calls == culprit {
				for _, blob := range [][]byte{b, a} {
					name := filepath.Join(dir, "next")
					writeAccountFixture(t, name, blob)
					if err := os.Rename(name, path); err != nil {
						t.Fatal(err)
					}
				}
			}
			calls++
			return nil
		})
		_ = old.Close()
		if calls != culprit+1 || len(outcomes) != len(rows) {
			t.Fatalf("seed=%d case=%d stale credential generation passed to follower (%d/%d calls)", seed, i, calls, culprit+1)
		}
		for _, o := range outcomes {
			if o.State == "switched" {
				t.Fatalf("seed=%d case=%d retained stale receipt for %s", seed, i, o.ID)
			}
		}
	}
	t.Logf("seed=%d; 32 same-bytes/selected-account ABA replacements, old receipts invalidated", seed)
}
