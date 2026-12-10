package main

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// Compare the negative motion hint against the original precise viewport
// predicate. Its converse is deliberately not required: a hidden worker
// must still take the full check and must not start animation.
func TestPerfIdleMotionAdmissionProperty(t *testing.T) {
	mouseScrollHoverBG(t)
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	t.Setenv("AGENT_HARBOR_REDUCED_MOTION", "0")
	const seed = 2026121003
	r := rand.New(rand.NewSource(seed))
	activeSeen, inactiveSeen, negativeSeen := false, false, false
	for n := 0; n < 192; n++ {
		m := newHarborModel(&fakeApplicationService{})
		m.width, m.height = 64+r.Intn(66), 16+r.Intn(26)
		m.flatSessions, m.archivedView = r.Intn(2) == 1, n%7 == 0
		if n%6 == 2 {
			m.filter = "needle"
		}
		ids := 2 + r.Intn(14)
		for i := 0; i < ids; i++ {
			id := fmt.Sprintf("row-%d", i)
			v := sessionView{session: session{ID: id, Name: id, CLI: "codex", Archived: i%5 == 1}}
			if i%3 == 0 {
				v.Name += " needle"
			}
			if i%4 == 1 {
				v.ParentID, v.RootID = "row-0", "row-0"
			}
			switch r.Intn(7) {
			case 0:
				v.Runtime = runtimeObservation{Presence: "observed", Activity: "working"}
				v.Running = true
			case 1:
				v.Status = "Working" // provider fallback with no presence field
			case 2:
				v.Runtime = runtimeObservation{Presence: "observed", Activity: "idle", LaunchPending: true}
			case 3:
				v.Runtime = runtimeObservation{Presence: "observed", Activity: "blocked"}
			case 4:
				v.Runtime.Presence = "historical_exit"
			case 5:
				v.DiscoveryWarning, v.Status = "offline", "Working"
			default:
				v.Runtime.Presence = "not_started"
			}
			m.sessions = append(m.sessions, v)
		}
		m.cursor = r.Intn(ids)
		m.mouseListScreen, m.mouseListStart = "sessions", r.Intn(ids+3)
		// Exercise both grouping routes used by syncSessionEffects.
		if n%2 == 0 {
			g := m.sessionDisplayGroups()
			m.sessionFrameGroups = &g
		}
		if n == 0 {
			m.grouper = statusGrouper{}
			m.sessionFrameGroups = nil
		}
		g := m.sessionGeometry()
		entries, _, start := m.sessionListPlan(g)
		want := false
		for _, e := range entries {
			if !e.isHeader && !e.isToggle && e.top >= start && e.top+g.row <= start+g.body && sessionWord(e.view) == "Working" {
				want = true
			}
		}
		maybe := m.mayHaveWorkingSession()
		if want && !maybe {
			t.Fatalf("seed %d trace %d: false-negative motion hint", seed, n)
		}
		negativeSeen = negativeSeen || !maybe
		// Drive cancellation as well as first admission.
		ctx, cancel := context.WithCancel(m.refreshContext)
		if n%3 == 0 {
			m.motion = sessionMotion{ctx: ctx, cancel: cancel, generation: 5}
		}
		m.syncMotion(true)
		if got := m.motion.cancel != nil; got != want {
			t.Fatalf("seed %d trace %d: motion armed=%v want=%v", seed, n, got, want)
		}
		if !want && n%3 == 0 && (ctx.Err() == nil || m.motion.generation != 6) {
			t.Fatalf("seed %d trace %d: stale clock survived", seed, n)
		}
		activeSeen = activeSeen || want
		inactiveSeen = inactiveSeen || !want
		cancel()
		m.cancelRefresh()
	}
	if !activeSeen || !inactiveSeen || !negativeSeen {
		t.Fatal("unexercised motion equivalence class")
	}
}

func TestPerfIdleContentCacheIsExact(t *testing.T) {
	base := func() *sessionContentSnapshot {
		e := sessionContentEntry{Key: "binding-key", Text: "case folded", display: "Case Folded", Sources: 3,
			binding: sessionContentBinding{cli: "codex", codexID: "threadA"}}
		e.parts[sessionContentFallback] = sessionContentPart{body: "visible body"}
		return &sessionContentSnapshot{Entries: map[string]sessionContentEntry{"view": e},
			Stamps: map[string]fileStamp{"private-fixture": {Exists: true, Dev: 2, Ino: 3, Size: 4, MtimeNS: 5}}}
	}
	// All 2^9 projections. Identical visible text does not license reusing
	// obsolete file identity, binding, retry state or timestamps.
	for mask := 0; mask < 512; mask++ {
		prior, fresh := base(), base()
		e := fresh.Entries["view"]
		if mask&1 != 0 {
			e.Text = "changed"
		}
		if mask&2 != 0 {
			e.display = "CHANGED"
		}
		if mask&4 != 0 {
			e.Key = "other-key"
		}
		if mask&8 != 0 {
			e.binding.codexID = "threadB"
		}
		if mask&16 != 0 {
			e.parts[sessionContentFallback].retry = true
		}
		if mask&32 != 0 {
			stamp := fresh.Stamps["private-fixture"]
			stamp.Ino++
			fresh.Stamps["private-fixture"] = stamp
		}
		if mask&64 != 0 {
			delete(fresh.Stamps, "private-fixture")
		}
		if mask&128 != 0 {
			e.Sources = 7
		}
		fresh.Entries["view"] = e
		if mask&256 != 0 {
			delete(fresh.Entries, "view")
		}
		if got := fresh.reuseEqual(prior); (got == prior) != (mask == 0) {
			t.Fatalf("mask %#x: reused wrong snapshot", mask)
		}
	}
	var absent *sessionContentSnapshot
	if absent.reuseEqual(base()) != nil || base().reuseEqual(nil) == nil {
		t.Fatal("absence of content must stay distinct from an accepted snapshot")
	}
}

// Control-plane events have no authority to rearrange an unfiltered
// selection. Do not silence file watching, restart a running request, or
// accept obsolete generations just to optimize this path.
func TestPerfIdleRefreshTrace(t *testing.T) {
	m := tallSessionsFixture(110, 28, 16)
	defer m.cancelRefresh()
	m.refreshing = false
	m.focusSessionRowID("s10")
	m.detailScroll = 4
	wantID := m.searchSelectedID()
	next, cmd := m.Update(appRefreshTick{})
	m = next.(harborModel)
	if cmd == nil || !m.refreshing || !m.pollScheduled || m.listGeneration != 1 || m.searchSelectedID() != wantID || m.detailScroll != 4 {
		t.Fatal("poll failed to preserve selection/schedule live observation")
	}
	fresh := slices.Clone(m.sessions)
	fresh[10].Name = "rename observed"
	fresh[10].RunToken = "new-generation"
	fresh[10].Runtime.SnapshotAt = time.Unix(30, 0)
	next, _ = m.Update(appLoaded{generation: 0, sessions: fresh})
	m = next.(harborModel)
	if m.sessions[10].RunToken == "new-generation" {
		t.Fatal("late row installed")
	}
	next, _ = m.Update(appLoaded{generation: 1, sessions: fresh})
	m = next.(harborModel)
	if m.sessions[10].RunToken != "new-generation" || m.sessions[10].Name != "rename observed" || m.searchSelectedID() != wantID {
		t.Fatal("fresh authoritative row discarded")
	}
	m.contentLoading = true
	next, _ = m.Update(appContentLoaded{snapshot: &sessionContentSnapshot{}})
	m = next.(harborModel)
	if m.contentSnapshot == nil || m.contentLoading || m.searchSelectedID() != wantID || m.sessionFrameGroups != nil {
		t.Fatal("unfiltered content completion changed rows or leaked frame grouping")
	}
}

// Reproducible policy-neutral diagnostic; the external CNB harness remains
// the acceptance gate. No model requests, external account or live service.
func BenchmarkPerfIdleControlEvents(b *testing.B) {
	for _, load := range []bool{false, true} {
		b.Run(fmt.Sprintf("accepted-content-%v", load), func(b *testing.B) {
			m := tallSessionsFixture(144, 44, 2000)
			defer m.cancelRefresh()
			var event tea.Msg = appRefreshTick{}
			if load {
				event = appContentLoaded{snapshot: &sessionContentSnapshot{}}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				next, _ := m.Update(event)
				m = next.(harborModel)
				_ = m.View()
			}
		})
	}
}
