package main

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"
)

// This is a differential test. The independent pre-change geometry algorithm
// is retained only in session_list_reference_test.go.
func TestCompactSessionIndexAndCursorProperties(t *testing.T) {
	const seed = 2026121017
	r := rand.New(rand.NewSource(seed))
	for sample := 0; sample < 160; sample++ {
		m := newHarborModel(&fakeApplicationService{})
		m.width = []int{43, 88, 90, 91, 92, 94, 144}[r.Intn(7)]
		m.height = []int{10, 15, 20, 21, 24, 44}[r.Intn(6)]
		m.archivedView = r.Intn(7) == 0
		m.flatSessions = r.Intn(3) == 0
		m.expandedGroups = map[string]bool{"active": r.Intn(2) == 0, "stopped": r.Intn(2) == 0}
		m.nodeCollapsed = make(map[string]bool)
		n := r.Intn(30)
		hierarchy := r.Intn(2) == 0
		for i := 0; i < n; i++ {
			s := sessionView{session: session{ID: fmt.Sprintf("s%02d", i), Name: []string{"项目🍋", "Name", "\x1b[31mName\x1b[0m", "duplicate name", "alpha\nname"}[r.Intn(5)], CLI: "codex", Mode: "local", WorkingDirectory: fmt.Sprintf("/fixtures/p%d", r.Intn(4)), Archived: r.Intn(8) == 0, Pinned: r.Intn(7) == 0}, Runtime: runtimeObservation{Presence: "not_started", Activity: "unknown"}}
			if r.Intn(3) == 0 {
				s.Runtime.Presence = "observed"
				s.Runtime.Activity = []string{"idle", "working", "done"}[r.Intn(3)]
			}
			s.External = r.Intn(11) == 0
			if hierarchy && i > 0 && r.Intn(3) == 0 {
				s.ParentID = fmt.Sprintf("s%02d", r.Intn(i))
				m.nodeCollapsed[s.ParentID] = r.Intn(2) == 0
			}
			m.sessions = append(m.sessions, s)
		}
		if n > 0 && r.Intn(2) == 0 {
			m.keepSelectedID = m.sessions[r.Intn(n)].ID
		}
		m.cursor = r.Intn(n+6) - 2
		m.selectionMissing = r.Intn(5) == 0
		m.filter = []string{"", "", "", "Name", "  ", "项目"}[r.Intn(6)]
		if r.Intn(2) == 0 {
			m.mouseListScreen = m.screen
			m.mouseListStart = r.Intn(3*n+4) - 1
		}
		g := m.sessionGeometry()
		es, total, scroll := m.sessionListPlan(g)
		ref, rt, rs := m.legacySessionListPlan(g)
		if !reflect.DeepEqual(es, ref) || total != rt || scroll != rs {
			t.Fatalf("seed %d case %d: plan differs entries=%d/%d total=%d/%d scroll=%d/%d", seed, sample, len(es), len(ref), total, rt, scroll, rs)
		}
		p := newSessionListIndex(m.sessionDisplayGroups(), m.cursor, g.row)
		for line := 0; line < p.total; line++ {
			k := p.slotAtLine(line)
			if k < 0 || k >= len(ref) || ref[k].top > line || ref[k].top+ref[k].height <= line {
				t.Fatalf("seed %d case %d: inverse at line=%d slot=%d", seed, sample, line, k)
			}
		}
		if !reflect.DeepEqual(m.groupSuffixes(m.sessionDisplayGroups()), m.sessionSuffixes(ref)) {
			t.Fatalf("seed %d case %d: disambiguation", seed, sample)
		}
		if r.Intn(2) == 0 {
			_ = m.View()
		}
		orig, opt := m, m
		delta := []int{-5, -2, -1, 1, 2, 7}[r.Intn(6)]
		orig.legacyMoveSessionCursorWithScroll(delta)
		opt.moveSessionCursorWithScroll(delta)
		if orig.cursor != opt.cursor || orig.keepSelectedID != opt.keepSelectedID || orig.mouseListScreen != opt.mouseListScreen || orig.mouseListStart != opt.mouseListStart || orig.detailScroll != opt.detailScroll || orig.selectionMissing != opt.selectionMissing || !reflect.DeepEqual(orig.route, opt.route) {
			t.Fatalf("seed %d case %d delta %d: ref=%d %q %q:%d, got=%d %q %q:%d", seed, sample, delta, orig.cursor, orig.keepSelectedID, orig.mouseListScreen, orig.mouseListStart, opt.cursor, opt.keepSelectedID, opt.mouseListScreen, opt.mouseListStart)
		}
		m.cancelRefresh()
	}
}

func TestParentlessSessionGroupsDifferentialProperty(t *testing.T) {
	const seed = 2026121018
	r := rand.New(rand.NewSource(seed))
	for sample := 0; sample < 200; sample++ {
		n := r.Intn(55)
		var vs []sessionView
		for i := 0; i < n; i++ {
			s := sessionView{session: session{ID: fmt.Sprintf("s%02d", r.Intn(n+1)), Name: "项目🍋", Pinned: r.Intn(8) == 0}, Runtime: runtimeObservation{Presence: []string{"observed", "historical_exit", "confirmed_exit", "not_started"}[r.Intn(4)], Activity: []string{"idle", "done", "working", "blocked"}[r.Intn(4)]}, External: r.Intn(9) == 0, Running: r.Intn(7) == 0}
			if r.Intn(7) == 0 {
				s.DiscoveryWarning = "synthetic"
			}
			vs = append(vs, s)
		}
		ex := map[string]bool{"active": r.Intn(2) == 0, "stopped": r.Intn(2) == 0}
		keep := fmt.Sprintf("s%02d", r.Intn(n+1))
		ref := buildSessionForestGroups(vs, nil, false, ex, nil, keep)
		got := buildSessionTreeDisplayGroups(vs, nil, false, ex, nil, keep)
		if !reflect.DeepEqual(ref, got) {
			t.Fatalf("seed %d case %d n %d groups ref=%d got=%d", seed, sample, n, len(ref), len(got))
		}
	}
}
