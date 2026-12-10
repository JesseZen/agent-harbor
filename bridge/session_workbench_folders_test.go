package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func wbFoldersFixture(t *testing.T, n int) (string, []sessionView) {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(home, "records")
	for key, part := range map[string]string{"HOME": "home", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache", "AGENT_HARBOR_BRIDGE_HOME": "records", "CODEX_HOME": "codex", "CLAUDE_CONFIG_DIR": "claude"} {
		t.Setenv(key, filepath.Join(home, part))
	}
	t.Setenv("HERDR_SOCKET_PATH", "")
	var saved []session
	var rows []sessionView
	for i := 1; i <= n; i++ {
		now := time.Date(2026, 12, 10, 12, 0, i, 0, time.UTC)
		x := session{ID: fmt.Sprintf("%032x", i), Version: 3, Name: "Synthetic " + fmt.Sprint(i), CLI: "codex", Mode: "local", WorkingDirectory: filepath.Join(home, "Atlas"), CreatedAt: now}
		saved = append(saved, x)
		rows = append(rows, sessionView{session: x, Runtime: runtimeObservation{Presence: "not_started"}})
	}
	if n > 0 {
		if e := withSessions(func(old []session) ([]session, error) {
			if len(old) != 0 {
				return nil, fmt.Errorf("fixture not empty")
			}
			return saved, nil
		}); e != nil {
			t.Fatal(e)
		}
	}
	return root, rows
}
func wbRecordLedger(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	rows, ok := readAllSessionRecordsReadOnly(root)
	if !ok {
		t.Fatal("missing SQLite fixture")
	}
	o := map[string][32]byte{}
	for _, r := range rows {
		b, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		o[r.ID] = sha256.Sum256(b)
	}
	return o
}
func mustWB(t *testing.T, f workbenchFolders, e error) workbenchFolders {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func wbReload(t *testing.T, root string) workbenchFolders {
	t.Helper()
	f, e := readWorkbenchFolders(root)
	return mustWB(t, f, e)
}
func TestWorkbenchFoldersLifecycle(t *testing.T) {
	root, rows := wbFoldersFixture(t, 4)
	before := wbRecordLedger(t, root)
	if f := wbReload(t, root); f.Revision != 0 || len(f.Names) != 0 || len(f.ByID) != 0 {
		t.Fatal(f)
	}
	ix := filepath.Join(root, workbenchFolderFile)
	if _, err := os.Stat(ix); !os.IsNotExist(err) {
		t.Fatal("read created a file", err)
	}
	f, e := createWorkbenchFolder(root, "   Cafe\u0301  ")
	mustWB(t, f, e)
	if !slices.Equal(f.Names, []string{"Café"}) || f.Revision != 1 {
		t.Fatal(f)
	}
	for _, bad := range []string{"CAFE\u0301", "Unfiled", "  All folders", "/unfiled", "a/b", "a\u202e", "a\n", "a\x00", "\u200b", strings.Repeat("中", 41)} {
		if _, err := createWorkbenchFolder(root, bad); err == nil {
			t.Fatal("accepted bad or conflicting name", fmt.Sprintf("%q", bad))
		}
	}
	f, e = createWorkbenchFolder(root, "发布")
	mustWB(t, f, e)
	if f.Revision != 2 {
		t.Fatal(f)
	}
	f, e = assignWorkbenchFolder(root, rows[:2], nil, "Café")
	mustWB(t, f, e)
	if f.Revision != 3 || f.ByID[rows[0].ID] != "Café" || f.ByID[rows[1].ID] != "Café" || f.ByID[rows[2].ID] != "" {
		t.Fatal(f)
	}
	info, e := os.Stat(ix)
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("index not private", info, e)
	}
	re := wbReload(t, root)
	if !reflect.DeepEqual(f, re) {
		t.Fatal("fresh read changed index", f, re)
	}
	f, e = assignWorkbenchFolder(root, rows[:2], f.ByID, "Café")
	mustWB(t, f, e)
	if f.Revision != 3 {
		t.Fatal("idempotent assignment wrote a new revision")
	}
	f, e = assignWorkbenchFolder(root, rows[1:2], f.ByID, "发布")
	mustWB(t, f, e)
	ids := workbenchFolderMembers(f, "Café")
	if !slices.Equal(ids, []string{rows[0].ID}) || f.Revision != 4 {
		t.Fatal(f, ids)
	}
	f, e = dissolveWorkbenchFolder(root, "Café", ids)
	mustWB(t, f, e)
	if f.Revision != 5 || f.ByID[rows[0].ID] != "" || f.ByID[rows[1].ID] != "发布" {
		t.Fatal(f)
	}
	f = wbReload(t, root)
	if _, err := restoreWorkbenchFolder(root, "Café", []string{rows[2].ID}, f.Revision); err == nil {
		t.Fatal("forged undo membership applied")
	}
	f, e = restoreWorkbenchFolder(root, "Café", ids, f.Revision)
	mustWB(t, f, e)
	if f.Revision != 6 || f.ByID[rows[0].ID] != "Café" || f.ByID[rows[1].ID] != "发布" {
		t.Fatal(f)
	}
	if _, err := restoreWorkbenchFolder(root, "Café", ids, 5); err == nil {
		t.Fatal("replayed dissolve receipt")
	}
	f, e = assignWorkbenchFolder(root, rows[:1], f.ByID, "")
	mustWB(t, f, e)
	if _, named := f.ByID[rows[0].ID]; named || f.Revision != 7 {
		t.Fatal("unfile should remove membership", f)
	}
	if after := wbRecordLedger(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("folder changed client/session records")
	}
	t.Log("two Unicode folders; atomic assign/move/reopen/dissolve/undo/unfile; all 4 real SQLite record hashes unchanged")
}
func TestWorkbenchFoldersStaleScopeAndCleanup(t *testing.T) {
	root, rows := wbFoldersFixture(t, 5)
	a, b := rows[0].ID, rows[1].ID
	f, e := createWorkbenchFolder(root, "Shipping")
	mustWB(t, f, e)
	f, e = assignWorkbenchFolder(root, rows[:2], nil, "Shipping")
	mustWB(t, f, e)
	reviewed := workbenchFolderMembers(f, "Shipping")
	f, e = assignWorkbenchFolder(root, rows[1:2], f.ByID, "")
	mustWB(t, f, e)
	if f.ByID[b] != "" {
		t.Fatal(f)
	}
	snapshot, err := os.ReadFile(filepath.Join(root, workbenchFolderFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dissolveWorkbenchFolder(root, "Shipping", reviewed); err == nil {
		t.Fatal("stale dissolve accepted")
	}
	if _, err := assignWorkbenchFolder(root, rows[1:3], map[string]string{b: "Shipping"}, "Shipping"); err == nil {
		t.Fatal("stale assign did not abort whole batch")
	}
	if _, err := assignWorkbenchFolder(root, []sessionView{rows[2], rows[2]}, nil, "Shipping"); err == nil {
		t.Fatal("duplicate reviewed ID accepted")
	}
	missing := rows[3]
	missing.ID = fmt.Sprintf("%032x", 99)
	if _, err := assignWorkbenchFolder(root, []sessionView{rows[2], missing}, nil, "Shipping"); err == nil {
		t.Fatal("missing saved record accepted")
	}
	external := rows[2]
	external.External = true
	if _, err := assignWorkbenchFolder(root, []sessionView{external}, nil, "Shipping"); err == nil {
		t.Fatal("external observation filed")
	}
	got, err := os.ReadFile(filepath.Join(root, workbenchFolderFile))
	if err != nil || !slices.Equal(got, snapshot) {
		t.Fatal("rejected operations changed sidecar", err)
	}
	f, e = dissolveWorkbenchFolder(root, "Shipping", []string{a})
	mustWB(t, f, e)
	rev := f.Revision
	f, e = createWorkbenchFolder(root, "Elsewhere")
	mustWB(t, f, e)
	if _, err := restoreWorkbenchFolder(root, "Shipping", []string{a}, rev); err == nil {
		t.Fatal("outdated undo overwrote newer index")
	}
	// Simulate a stale ID disappearing without the new folder coordination lock
	// (the preexisting single-record operation). Undo must not recreate it.
	f, e = createWorkbenchFolder(root, "Shipping")
	mustWB(t, f, e)
	f, e = assignWorkbenchFolder(root, rows[:1], f.ByID, "Shipping")
	mustWB(t, f, e)
	f, e = dissolveWorkbenchFolder(root, "Shipping", []string{a})
	mustWB(t, f, e)
	if err := removeSession(rows[0].session); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreWorkbenchFolder(root, "Shipping", []string{a}, f.Revision); err == nil {
		t.Fatal("undo resurrected deleted record")
	}
	t.Log("stale scope/duplicates/unknown/external abort atomically, no overwrite on stale undo or resurrection")
}
func TestWorkbenchFolderIndexCanonicalLock(t *testing.T) {
	root, rows := wbFoldersFixture(t, 16)
	f, e := createWorkbenchFolder(root, "Queue")
	mustWB(t, f, e)
	var wg sync.WaitGroup
	errors := make(chan error, len(rows))
	for _, row := range rows {
		wg.Go(func() { _, e := assignWorkbenchFolder(root, []sessionView{row}, nil, "Queue"); errors <- e })
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	f = wbReload(t, root)
	if len(f.ByID) != len(rows) || f.Revision != 1+uint64(len(rows)) {
		t.Fatal("parallel edits lost", f)
	}
	// Same check canonical bulk removal performs while holding the folder lock.
	// The callback does not call a client. Actual SQLite deletion remains in the common controller.
	id := rows[2].ID
	f, e = withWorkbenchFolderIndex(root, func(ix *workbenchFolders) (bool, error) {
		if ix.ByID[id] != "Queue" {
			return false, fmt.Errorf("moved since reviewed")
		}
		delete(ix.ByID, id)
		return true, nil
	})
	mustWB(t, f, e)
	if f.ByID[id] != "" || len(f.ByID) != len(rows)-1 || len(wbRecordLedger(t, root)) != len(rows) {
		t.Fatal("cleanup mutated an original session")
	}
	t.Logf("%d racing assignments, all committed with shared lock; simulated success cleanup touched only folder metadata", len(rows))
}
func TestWorkbenchFolderIndexRejectsDamagedState(t *testing.T) {
	root, _ := wbFoldersFixture(t, 2)
	path := filepath.Join(root, workbenchFolderFile)
	bads := []string{
		`{"version":9,"names":[],"by_id":{},"revision":1}`,
		`{"version":1,"names":["X","x"],"by_id":{},"revision":1}`,
		`{"version":1,"names":[],"by_id":{"00000000000000000000000000000001":"missing"},"revision":1}`,
		`{"version":1,"names":["X"],"by_id":{},"revision":1,"future_field":true}`,
		`{"version":1,"names":[],"by_id":null,"revision":1}`,
		`{"version":1,"names":[],"by_id":{},"revision":1,"last_dissolved":{"name":"X","ids":[],"revision":2}}`,
	}
	for _, raw := range bads {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, e := readWorkbenchFolders(root); e == nil {
			t.Fatalf("read unhealthy metadata %s", raw)
		}
		if _, e := createWorkbenchFolder(root, "New"); e == nil {
			t.Fatalf("write accepted unhealthy metadata %s", raw)
		}
		now, e := os.ReadFile(path)
		if e != nil || string(now) != raw {
			t.Fatal("failed operation rewrote old bytes", e)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "not-the-index")
	const secret = "synthetic other file"
	if err := os.WriteFile(target, []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, e := createWorkbenchFolder(root, "New"); e == nil {
		t.Fatal("followed index symlink")
	}
	now, e := os.ReadFile(target)
	if e != nil || string(now) != secret {
		t.Fatal("followed or overwrote a different file", e)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(root, workbenchFolderLock)
	if err := os.Remove(lock); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(target, lock); err != nil {
		t.Fatal(err)
	}
	if _, e := createWorkbenchFolder(root, "New"); e == nil {
		t.Fatal("followed lock symlink")
	}
	now, e = os.ReadFile(target)
	if e != nil || string(now) != secret {
		t.Fatal("followed or overwrote different lock file", e)
	}
	t.Log("unknown version/schema, duplicates, orphan memberships, bad receipts and symlink all failed closed")
}
func TestWorkbenchFolderIndexProperties(t *testing.T) {
	root, rows := wbFoldersFixture(t, 4)
	before := wbRecordLedger(t, root)
	names := []string{"A", "B", "C"}
	model := map[string]string{}
	has := map[string]bool{}
	rnd := rand.New(rand.NewSource(12112026))
	for round := 0; round < 320; round++ {
		n := names[rnd.Intn(len(names))]
		i := rnd.Intn(len(rows))
		id := rows[i].ID
		switch rnd.Intn(5) {
		case 0:
			_, err := createWorkbenchFolder(root, n)
			if (err == nil) == has[n] {
				t.Fatal("new folder/model disagreed", round, n, err)
			}
			has[n] = true
		case 1:
			_, err := assignWorkbenchFolder(root, rows[i:i+1], map[string]string{id: model[id]}, n)
			if (err == nil) != has[n] {
				t.Fatal("assignment/model disagreed", round, n, err)
			}
			if err == nil {
				model[id] = n
			}
		case 2:
			_, err := assignWorkbenchFolder(root, rows[i:i+1], map[string]string{id: model[id]}, "")
			if err != nil {
				t.Fatal(err)
			}
			delete(model, id)
		case 3, 4:
			ids := []string{}
			for k, v := range model {
				if n == v {
					ids = append(ids, k)
				}
			}
			out, err := dissolveWorkbenchFolder(root, n, ids)
			if (err == nil) != has[n] {
				t.Fatal("dissolve/model disagreed", round, n, err)
			}
			if err == nil {
				if rnd.Intn(3) == 0 {
					_, err = restoreWorkbenchFolder(root, n, ids, out.Revision)
					if err != nil {
						t.Fatal(err)
					}
				} else {
					for _, k := range ids {
						delete(model, k)
					}
					delete(has, n)
				}
			}
		}
		out := wbReload(t, root)
		if !reflect.DeepEqual(out.ByID, model) || len(out.Names) != len(has) {
			t.Fatal("projection diverged", round, out, model, has)
		}
		for _, k := range out.Names {
			if !has[k] {
				t.Fatal("unexpected folder", round, k)
			}
		}
	}
	if !reflect.DeepEqual(before, wbRecordLedger(t, root)) {
		t.Fatal("random folder operations rewrote records")
	}
	t.Log("320 fixed-seed create/assign/unfile/dissolve/undo transitions against independent single-membership model")
}
