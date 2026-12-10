package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func sessionBatchCase(i int) sessionView {
	return sessionView{
		session: session{Version: newestSessionRecordVersion, ID: fmt.Sprintf("%032x", i),
			Name: fmt.Sprintf("Synthetic record %d", i), CLI: "codex", Mode: "local",
			WorkingDirectory: "/fixture/Atlas", CreatedAt: time.Unix(1700000000+int64(i), 0).UTC()},
		Runtime: runtimeObservation{Presence: "not_started"},
	}
}

func sessionBatchTestIDs(rows []sessionView) []string {
	result := make([]string, 0, len(rows))
	for _, row := range rows {
		result = append(result, row.ID)
	}
	return result
}

func TestSessionBatchScopeOwnsReview(t *testing.T) {
	a, b, hidden, arrival := sessionBatchCase(1), sessionBatchCase(2), sessionBatchCase(3), sessionBatchCase(4)
	a.Runtime.Reference = &herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "synthetic"}
	visible := []sessionView{a, b}
	marked := map[string]bool{a.ID: true, b.ID: false, hidden.ID: true}
	review, err := newSessionBatchReview(visible, marked)
	if err != nil || review.HiddenCount() != 1 {
		t.Fatal("scope not captured", review.HiddenCount(), err)
	}
	receipt := review.Rows()
	receipt[0].Name, receipt[0].Runtime.Reference.Value = "changed by preview", "edited from preview"
	visible[0].Name, visible[0].Runtime.Reference.Value = "changed on refresh", "edited from poll"
	marked[b.ID], marked[arrival.ID] = true, true
	delete(marked, a.ID)
	if got := review.Rows(); len(got) != 1 || got[0].ID != a.ID ||
		got[0].Name != a.Name || got[0].Runtime.Reference.Value != "synthetic" || review.HiddenCount() != 1 {
		t.Fatalf("caller mutated authorization: %+v", got)
	}
	freshA := review.Rows()[0]
	svc := &fakeApplicationService{Sessions: []sessionView{freshA, b, hidden, arrival}}
	res := executeSessionBatchRemove(svc, review)
	if res.Err != nil || !reflect.DeepEqual(res.Removed, []string{a.ID}) ||
		!reflect.DeepEqual(sessionBatchTestIDs(svc.Sessions), []string{b.ID, hidden.ID, arrival.ID}) {
		t.Fatalf("hidden/new identities entered deletion: %+v remaining=%v", res, sessionBatchTestIDs(svc.Sessions))
	}
}

func TestSessionBatchProtectsWholeReviewedSet(t *testing.T) {
	a, b := sessionBatchCase(1), sessionBatchCase(2)
	b.AutoNameSync = true
	review, err := newSessionBatchReview([]sessionView{a, b}, map[string]bool{a.ID: true, b.ID: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*sessionView)
	}{
		{"new automatic title", func(v *sessionView) { v.Name = "different auto-title"; v.NameRevision++ }},
		{"stopping", func(v *sessionView) { v.StopRequested = true }},
		{"running", func(v *sessionView) { v.Running = true }},
		{"legacy recorded process group", func(v *sessionView) { v.ProcessGroup = 1 }},
		{"launch pending", func(v *sessionView) { v.Runtime.LaunchPending = true }},
		{"interactive ready", func(v *sessionView) { v.Runtime.InteractiveReady = true }},
		{"active presence", func(v *sessionView) { v.Runtime.Presence = "observed" }},
		{"unknown exit", func(v *sessionView) { v.Runtime.Presence = "not_observed" }},
		{"attention diagnostic", func(v *sessionView) { v.Reason = "identity ambiguous" }},
		{"external", func(v *sessionView) { v.External = true }},
		{"discovery failed", func(v *sessionView) { v.DiscoveryWarning = "lost observation" }},
		{"runtime activity changed", func(v *sessionView) { v.Runtime.Activity = "unknown" }},
		{"runtime source changed", func(v *sessionView) { v.Runtime.Source = "different" }},
		{"working directory changed", func(v *sessionView) { v.WorkingDirectory = "/fixture/Beacon" }},
		{"archive changed", func(v *sessionView) { v.Archived = true }},
		{"client history not verified", func(v *sessionView) { v.Started = true; v.Runtime.Presence = "historical_exit"; v.Recovery = "ready" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := b
			tc.change(&now)
			svc := &fakeApplicationService{Sessions: []sessionView{a, now}}
			res := executeSessionBatchRemove(svc, review)
			if res.Err == nil || res.FailedID != b.ID || len(res.Removed) != 0 || len(svc.Sessions) != 2 {
				t.Fatalf("a later protected row must abort all before the first effect: %+v", res)
			}
		})
	}
}

type sessionBatchStub struct {
	*fakeApplicationService
	beforeRemove func(sessionApproval) error
	calls        []string
}

func (s *sessionBatchStub) Remove(a sessionApproval) error {
	s.calls = append(s.calls, a.Session.ID)
	if s.beforeRemove != nil {
		if err := s.beforeRemove(a); err != nil {
			return err
		}
	}
	if !a.Confirmed || a.Observation == nil {
		return errors.New("unsafe test call")
	}
	return s.fakeApplicationService.Remove(a)
}

func TestSessionBatchHonestPartialAndGate(t *testing.T) {
	a, b, c := sessionBatchCase(1), sessionBatchCase(2), sessionBatchCase(3)
	rows := []sessionView{a, b, c}
	review, err := newSessionBatchReview(rows, map[string]bool{a.ID: true, b.ID: true, c.ID: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("cleanup error, later lock contention", func(t *testing.T) {
		s := &sessionBatchStub{fakeApplicationService: &fakeApplicationService{Sessions: append([]sessionView(nil), rows...)},
			beforeRemove: func(a sessionApproval) error {
				if a.Session.ID == b.ID {
					return errSessionLockBusy
				}
				return nil
			}}
		var replay func() error
		res := executeSessionBatchRemove(s, review, func(v sessionView, remove func() error) (string, error) {
			replay = remove
			if err := remove(); err != nil {
				return "", err
			}
			if err := remove(); err == nil {
				t.Error("gate authorized a duplicate removal")
			}
			return "", errors.New("metadata cleanup failed after record removal")
		})
		wantCalls := []string{a.ID, b.ID}
		if res.FailedID != b.ID || !errors.Is(res.Err, errSessionLockBusy) || len(res.Warnings) != 1 ||
			!reflect.DeepEqual(res.Removed, []string{a.ID}) || !reflect.DeepEqual(s.calls, wantCalls) {
			t.Fatalf("misstated partial deletion: %+v calls=%v", res, s.calls)
		}
		if replay() == nil || !reflect.DeepEqual(s.calls, wantCalls) {
			t.Fatal("retained gate callback escaped its call")
		}
		if !reflect.DeepEqual(sessionBatchTestIDs(s.Sessions), []string{b.ID, c.ID}) {
			t.Fatal("mutated unattempted record")
		}
	})
	t.Run("scope changes right before effect", func(t *testing.T) {
		s := &sessionBatchStub{fakeApplicationService: &fakeApplicationService{Sessions: append([]sessionView(nil), rows...)}}
		res := executeSessionBatchRemove(s, review, func(v sessionView, remove func() error) (string, error) {
			s.Sessions[0].Runtime.LaunchPending = true
			return "", remove()
		})
		if res.Err == nil || len(res.Removed) != 0 || len(s.calls) != 0 {
			t.Fatalf("fresh proof was not inside gate: %+v", res)
		}
	})
	t.Run("gate must authorize", func(t *testing.T) {
		s := &sessionBatchStub{fakeApplicationService: &fakeApplicationService{Sessions: append([]sessionView(nil), rows...)}}
		var replay func() error
		res := executeSessionBatchRemove(s, review, func(_ sessionView, remove func() error) (string, error) {
			replay = remove
			return "", nil
		})
		if res.Err == nil || replay() == nil || len(res.Removed) != 0 || len(s.calls) != 0 {
			t.Fatalf("unauthorized effect: %+v", res)
		}
	})
}

func TestSessionBatchDuplicateRejectsBeforeEffect(t *testing.T) {
	a := sessionBatchCase(1)
	if _, err := newSessionBatchReview([]sessionView{a, a}, map[string]bool{a.ID: true}); err == nil {
		t.Fatal("ambiguous scope was allowed")
	}
	s := &sessionBatchStub{fakeApplicationService: &fakeApplicationService{Sessions: []sessionView{a}}}
	if res := executeSessionBatchRemove(s, sessionBatchReview{}); res.Err == nil || len(s.calls) != 0 {
		t.Fatalf("effect without a review: %+v", res)
	}
}

func TestSessionBatchBoundedScope(t *testing.T) {
	const n = 3
	var cases int
	for marks := 0; marks < 1<<n; marks++ {
		for shown := 0; shown < 1<<n; shown++ {
			for safe := 0; safe < 1<<n; safe++ {
				for changed := 0; changed < 1<<n; changed++ {
					cases++
					var all, visible []sessionView
					marked := map[string]bool{}
					for i := 0; i < n; i++ {
						r := sessionBatchCase(i + 1)
						if safe&(1<<i) == 0 {
							r.Runtime.Presence = "not_observed"
						}
						all = append(all, r)
						if shown&(1<<i) != 0 {
							visible = append(visible, r)
						}
						marked[r.ID] = marks&(1<<i) != 0
					}
					plan, err := newSessionBatchReview(visible, marked)
					scope := marks & shown
					if scope == 0 || scope&^safe != 0 {
						if err == nil {
							t.Fatalf("built invalid scope marks=%03b shown=%03b safe=%03b", marks, shown, safe)
						}
						continue
					}
					if err != nil {
						t.Fatal(err)
					}
					for i := 0; i < n; i++ {
						if changed&(1<<i) != 0 {
							all[i].Name += " changed"
						}
					}
					// The frozen scope never includes even a newly marked safe row.
					last := sessionBatchCase(n + 1)
					all = append(all, last)
					marked[last.ID] = true
					s := &sessionBatchStub{fakeApplicationService: &fakeApplicationService{Sessions: append([]sessionView(nil), all...)}}
					res := executeSessionBatchRemove(s, plan)
					var want []string
					if scope&changed == 0 {
						for i := 0; i < n; i++ {
							if scope&(1<<i) != 0 {
								want = append(want, all[i].ID)
							}
						}
					}
					if !reflect.DeepEqual(res.Removed, want) || !reflect.DeepEqual(s.calls, want) ||
						(res.Err != nil) != (scope&changed != 0) {
						t.Fatalf("marks=%03b shown=%03b safe=%03b changed=%03b: result=%+v calls=%v want=%v", marks, shown, safe, changed, res, s.calls, want)
					}
				}
			}
		}
	}
	t.Logf("%d exhaustive vis/mark/safety/version tuples over three records, plus late arrival", cases)
}

func TestSessionBatchNativeRetirementLeaseAndHistory(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"home", "project", "bin", "codex", "runtime", "config", "cache", "state", "data"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for k, dir := range map[string]string{"HOME": "home", "CODEX_HOME": "codex", "AGENT_HARBOR_BRIDGE_HOME": "bridge",
		"XDG_RUNTIME_DIR": "runtime", "XDG_CONFIG_HOME": "config", "XDG_CACHE_HOME": "cache", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data"} {
		t.Setenv(k, filepath.Join(root, dir))
	}
	writeExecScript(t, filepath.Join(root, "bin", "codex"), "#!/bin/sh\nprintf 'codex-cli 0.176.0\\n'\n")
	t.Setenv("PATH", filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	a, b := sessionBatchCase(1), sessionBatchCase(2)
	a.AutoNameSync = true
	a.WorkingDirectory = filepath.Join(root, "project")
	b.WorkingDirectory = a.WorkingDirectory
	retired := retiredFixtureRecord(t)
	retired.WorkingDirectory = a.WorkingDirectory
	ended := time.Unix(1800000000, 0).UTC()
	retired.LastExitAt = &ended
	if err := withSessions(func(old []session) ([]session, error) {
		if len(old) != 0 {
			return nil, errors.New("nonempty native fixture")
		}
		return []session{a.session, b.session, retired}, nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_SOCKET_PATH", startFakeHerdrServer(t, filepath.Join(root, "bridge")).socket)
	history := filepath.Join(root, "codex", "synthetic-keep.jsonl")
	content := []byte("synthetic official transcript marker\n")
	if err := os.WriteFile(history, content, 0600); err != nil {
		t.Fatal(err)
	}
	db := harborService{}
	get := func(id string) sessionView {
		t.Helper()
		v, e := db.Get(id)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	ra, rb, rr := get(a.ID), get(b.ID), get(retired.ID)
	if rr.Recovery != "ready" || rr.Runtime.Presence != "historical_exit" {
		t.Fatalf("counterexample precondition changed: %s/%s", rr.Recovery, rr.Runtime.Presence)
	}
	rr.Health, rr.Reason, rr.IdentityWarning = "", "", ""
	if _, e := newSessionBatchReview([]sessionView{rr}, map[string]bool{rr.ID: true}); e == nil {
		t.Fatal("retired stored-ready row is not safe")
	}
	// Pretend a previously safe snapshot named the same record. The live
	// observation, not a stored ready badge or stripped diagnostics, decides.
	earlier := rb
	earlier.ID, earlier.Name = rr.ID, rr.Name
	stalePlan, e := newSessionBatchReview([]sessionView{ra, earlier}, map[string]bool{ra.ID: true, earlier.ID: true})
	if e != nil {
		t.Fatal(e)
	}
	res := executeSessionBatchRemove(db, stalePlan)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "unverified") || len(res.Removed) != 0 || res.FailedID != rr.ID {
		t.Fatalf("fresh store allowed retired receipt: %+v", res)
	}
	_ = get(a.ID)
	_ = get(b.ID)
	_ = get(rr.ID)
	review, e := newSessionBatchReview([]sessionView{ra}, map[string]bool{ra.ID: true, rb.ID: true})
	if e != nil || review.HiddenCount() != 1 {
		t.Fatal("native hidden scope", e)
	}
	lease, e := lockSession(a.ID)
	if e != nil {
		t.Fatal(e)
	}
	res = executeSessionBatchRemove(db, review)
	lease.Close()
	if !errors.Is(res.Err, errSessionLockBusy) || len(res.Removed) != 0 {
		t.Fatalf("native lease not respected: %+v", res)
	}
	// AutoNameSync is ignored by the existing single-remove comparator:
	// make the exact SQLite mutation demonstrate the stronger batch guard.
	if err := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == a.ID {
				all[i].Name = "changed automatically"
				all[i].NameRevision++
			}
		}
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	now := get(a.ID)
	if !sameSession(ra.session, now.session) || sameSessionBatchRecord(ra.session, now.session) {
		t.Fatal("auto-name witness failed")
	}
	lease, e = lockSession(a.ID)
	if e != nil {
		t.Fatal(e)
	}
	e = removeSessionLockedVerifying(ra.session, sameSessionBatchRecord)
	lease.Close()
	if e == nil {
		t.Fatal("stale name accepted inside authoritative mutation")
	}
	review, e = newSessionBatchReview([]sessionView{now}, map[string]bool{a.ID: true, b.ID: true})
	if e != nil {
		t.Fatal(e)
	}
	res = executeSessionBatchRemove(db, review)
	if res.Err != nil || !reflect.DeepEqual(res.Removed, []string{a.ID}) {
		t.Fatalf("native removal failed: %+v", res)
	}
	if _, e := db.Get(a.ID); e == nil {
		t.Fatal("reviewed record still present")
	}
	_ = get(b.ID)
	_ = get(rr.ID)
	if data, e := os.ReadFile(history); e != nil || !reflect.DeepEqual(data, content) {
		t.Fatal("native client transcript changed", e)
	}
	t.Log("real SQLite: retired ready 3→3; held lease 3→3; stale auto-title 3→3; approved visible 3→2, hidden and transcript unchanged")
}
