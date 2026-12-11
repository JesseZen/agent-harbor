package main

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func mustReadWorkbenchSmart(t testing.TB, root string) []workbenchSmartRule {
	t.Helper()
	rs, err := readWorkbenchSmartRules(root)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}
func mustSaveWorkbenchSmart(t testing.TB, root string, r workbenchSmartRule) []workbenchSmartRule {
	t.Helper()
	rs, err := saveWorkbenchSmartRule(root, r)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}
func workbenchSmartFixture() workbenchSmartRule {
	return workbenchSmartRule{Name: "Atlas 复盘", Query: "release", Status: "Stopped", Project: "id:atlas", Tag: "release team", Folder: "Cold storage"}
}

// The subprocess is not a second agent, just a new Go test process that reads
// the same disposable sidecar from disk. It does not share the parent's state.
func TestWorkbenchSmartReopenChild(t *testing.T) {
	root := os.Getenv("HARBOR_WORKBENCH_SMART_CHILD_ROOT")
	if root == "" {
		t.Skip("child of TestWorkbenchSmartRealReopen")
	}
	rs := mustReadWorkbenchSmart(t, root)
	if len(rs) != 1 || rs[0] != workbenchSmartFixture() {
		t.Fatalf("disk-only reopen: %#v", rs)
	}
}
func TestWorkbenchSmartRealReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge")
	if rs := mustReadWorkbenchSmart(t, path); len(rs) != 0 {
		t.Fatal(rs)
	}
	if _, e := os.Stat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("read unexpectedly created root: %v", e)
	}
	r := workbenchSmartFixture()
	mustSaveWorkbenchSmart(t, path, r)
	f := filepath.Join(path, workbenchSmartRulesFile)
	if info, e := os.Stat(f); e != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("not private: %v %v", info, e)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWorkbenchSmartReopenChild$", "-test.v")
	cmd.Env = append(os.Environ(), "HARBOR_WORKBENCH_SMART_CHILD_ROOT="+path)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("fresh process reopen: %v\n%s", e, out)
	}

	// Evaluate only the named literal rule's B facet layer; B's integration owns
	// the D membership predicate. The same basename in a different project is
	// not a match; new/changed rows flow through the existing B matching path.
	saved := mustReadWorkbenchSmart(t, path)[0]
	d := newFacetDesk()
	d.query, d.status, d.project, d.tag = saved.Query, saved.Status, saved.Project, saved.Tag
	fixture := func(i int, project, presence string) sessionView {
		return sessionView{session: session{ID: fmt.Sprintf("%032x", i), Name: "release", WorkingDirectory: "/tmp/" + project + "/Atlas", ProjectID: project}, Runtime: runtimeObservation{Presence: presence}}
	}
	a, b, c := fixture(1, "atlas", "not_started"), fixture(2, "beacon", "not_started"), fixture(3, "atlas", "observed")
	d.tags[a.ID] = []string{"release team"}
	d.tags[b.ID] = []string{"release team"}
	d.tags[c.ID] = []string{"release team"}
	rows := []sessionView{a, b, c}
	if matches := d.list(rows); len(matches) != 1 || matches[0].ID != a.ID {
		t.Fatalf("only Atlas stopped records match: %v", matches)
	}
	rows[2].Runtime.Presence = "not_started"
	if matches := d.list(rows); len(matches) != 2 || matches[1].ID != c.ID {
		t.Fatal("saved scope did not pick up later match")
	}
	rows[0].ProjectID = "moved"
	if matches := d.list(rows); len(matches) != 1 || matches[0].ID != c.ID {
		t.Fatal("saved scope retained unrelated nonmember")
	}
	d.project = "id:missing"
	if matches := d.list(rows); len(matches) != 0 {
		t.Fatal("missing stable key broadened rule")
	}
	t.Log("fresh process disk restore; unchanged query over changed rows gave 1→2→1, same-name other project never matched; missing key=0")
}
func TestWorkbenchSmartConcurrentCAS(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	const creators = 12
	errs := make(chan error, creators)
	var wg sync.WaitGroup
	for i := range creators {
		wg.Go(func() {
			_, e := saveWorkbenchSmartRule(root, workbenchSmartRule{Name: fmt.Sprintf("Rule %02d", i)})
			errs <- e
		})
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	rs := mustReadWorkbenchSmart(t, root)
	if len(rs) != creators {
		t.Fatal("concurrent create lost rules")
	}
	expected := rs[0]
	var updates [2]error
	for i := range updates {
		wg.Go(func() {
			candidate := expected
			candidate.Query = fmt.Sprint(i)
			_, updates[i] = replaceWorkbenchSmartRule(root, expected, candidate)
		})
	}
	wg.Wait()
	if !(updates[0] == nil && errors.Is(updates[1], errWorkbenchSmartRuleChanged) || updates[1] == nil && errors.Is(updates[0], errWorkbenchSmartRuleChanged)) {
		t.Fatalf("CAS: %v", updates)
	}
	if _, e := deleteWorkbenchSmartRuleIfCurrent(root, expected); !errors.Is(e, errWorkbenchSmartRuleChanged) {
		t.Fatalf("stale delete: %v", e)
	}
	rs = mustReadWorkbenchSmart(t, root)
	if len(rs) != creators || rs[0].Query == "" {
		t.Fatal("CAS did not preserve winner")
	}
	if _, e := saveWorkbenchSmartRule(root, workbenchSmartRule{Name: strings.ToUpper(expected.Name)}); !errors.Is(e, errWorkbenchSmartRuleExists) {
		t.Fatalf("case alias: %v", e)
	}
	r := rs[0]
	collision := r
	collision.Name = rs[1].Name
	if _, e := replaceWorkbenchSmartRule(root, r, collision); !errors.Is(e, errWorkbenchSmartRuleExists) {
		t.Fatalf("rename collision: %v", e)
	}
	if out, e := deleteWorkbenchSmartRule(root, strings.ToUpper(r.Name)); e != nil || len(out) != creators-1 {
		t.Fatalf("named delete: %v %v", len(out), e)
	}
	t.Log("12 same-store writers retained; same entry had 1 CAS winner, stale edit/delete and alias collision rejected")
}
func TestWorkbenchSmartCorruptionUntouched(t *testing.T) {
	files := []string{
		`{"version":2,"rules":[]}`, `{"version":1,"rules":[{"name":"X","status":"Not a status"}]}`,
		`{"version":1,"rules":[{"name":"x"},{"name":"X"}]}`, `{"version":1,"rules":[{"name":"X","folder":" /unfiled"}]}`,
		`{"version":1,"rules":[]}{"version":1,"rules":[]}`, `{"version":1,"rules":[],"future":true}`,
	}
	for i, bytes := range files {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "bridge")
			if e := ensureHome(root); e != nil {
				t.Fatal(e)
			}
			file := filepath.Join(root, workbenchSmartRulesFile)
			if e := os.WriteFile(file, []byte(bytes), 0600); e != nil {
				t.Fatal(e)
			}
			if rs, e := readWorkbenchSmartRules(root); e == nil || len(rs) != 0 {
				t.Fatalf("corruption looked valid: %v %v", rs, e)
			}
			if _, e := saveWorkbenchSmartRule(root, workbenchSmartRule{Name: "new"}); e == nil {
				t.Fatal("mutated corrupt store")
			}
			if after, e := os.ReadFile(file); e != nil || string(after) != bytes {
				t.Fatal("overwrote unreadable store")
			}
		})
	}
}
func TestWorkbenchSmartNoSymlinkOrBroadening(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bridge")
	if e := ensureHome(root); e != nil {
		t.Fatal(e)
	}
	sidecar := filepath.Join(root, workbenchSmartRulesFile)
	other := filepath.Join(t.TempDir(), "unrelated")
	if e := os.WriteFile(other, []byte(`{"version":1,"rules":[]}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(other, sidecar); e != nil {
		t.Fatal(e)
	}
	if _, e := readWorkbenchSmartRules(root); e == nil {
		t.Fatal("followed sidecar symlink")
	}
	if _, e := saveWorkbenchSmartRule(root, workbenchSmartRule{Name: "must not write"}); e == nil {
		t.Fatal("wrote via sidecar symlink")
	}
	if s, e := os.ReadFile(other); e != nil || string(s) != `{"version":1,"rules":[]}` {
		t.Fatal("touched unrelated file")
	}
	if e := os.Symlink(other, filepath.Join(root, workbenchSmartRulesFile+".lock")); !errors.Is(e, os.ErrExist) && e != nil {
		t.Fatal(e)
	}
	lockRoot := filepath.Join(t.TempDir(), "parent", "bridge")
	if e := ensureHome(lockRoot); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(other, filepath.Join(lockRoot, workbenchSmartRulesFile+".lock")); e != nil {
		t.Fatal(e)
	}
	if _, e := saveWorkbenchSmartRule(lockRoot, workbenchSmartRule{Name: "must not lock"}); e == nil {
		t.Fatal("followed sidecar lock symlink")
	}
	for _, r := range []workbenchSmartRule{{Name: "bad\n"}, {Name: "bad\u202e"}, {Name: "relative", Project: "dir:foo"}, {Name: "unclean", Project: "dir:/a/../b"}, {Name: "bad", Status: "Released"}, {Name: "bad", Folder: "/All"}, {Name: "bad", Query: "\n"}, {Name: "bad", Query: strings.Repeat("鲸", 81)}} {
		if _, e := normalizeWorkbenchSmartRule(r); e == nil {
			t.Fatalf("accepted invalid rule %q", r)
		}
	}
}
func TestWorkbenchSmartPropertyExactRoundTrips(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bridge")
	rand := rand.New(rand.NewSource(11801))
	for n := 0; n < 96; n++ {
		q := strings.Repeat("鲸", rand.Intn(81))
		old := workbenchSmartRule{Name: "smart", Query: q, Status: []string{"", "Active", "Stopped", "Archived", "Unverified"}[rand.Intn(5)],
			Project: []string{"", "dir:/work/One/common", "dir:/work/Two/common", "id:p-A", "id:p-a"}[rand.Intn(5)],
			Tag:     []string{"", "perf", "火山-42"}[rand.Intn(3)], Folder: []string{"", "/unfiled", "火山", "Same", "same"}[rand.Intn(5)]}
		if rs := mustSaveWorkbenchSmart(t, root, old); !slices.Equal(rs, []workbenchSmartRule{old}) {
			t.Fatalf("write changed exact scope: %v / %v", rs, old)
		}
		if rs := mustReadWorkbenchSmart(t, root); !slices.Equal(rs, []workbenchSmartRule{old}) {
			t.Fatalf("read changed exact scope: %v / %v", rs, old)
		}
		if rs, e := deleteWorkbenchSmartRuleIfCurrent(root, old); e != nil || len(rs) != 0 {
			t.Fatalf("conditional delete: %v %v", rs, e)
		}
	}
	t.Log("96 deterministic generated round trips preserve exact project and folder, including same basenames, case differences and Unfiled")
}
