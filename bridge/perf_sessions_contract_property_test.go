package main

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// Semantic oracle independent of any cached entry array, prefix sum or binary
// search. Expand logical groups into terminal cells. Full size intentionally
// matters here: this is a correctness reference, not a benchmark.
func TestPerfContractVisibleCells(t *testing.T) {
	setTestColorProfile(t, true, true)
	r := rand.New(rand.NewSource(0x41484558))
	type cell struct {
		id       string
		top, end int
	}
	for n := 0; n < 160; n++ {
		m := newHarborModel(&fakeApplicationService{})
		m.width = []int{52, 72, 89, 91, 92, 118}[r.Intn(6)]
		m.height = 18 + r.Intn(19)
		m.flatSessions = n%2 == 0
		m.expandedGroups = map[string]bool{"active": n%3 == 0, "stopped": n%5 == 0}
		for i := 0; i < 1+r.Intn(2)+12; i++ {
			v := previewFixture(fmt.Sprintf("row-%02d", i))
			if i%3 == 0 {
				v.Running = false
				v.Runtime = runtimeObservation{}
				v.Status = "Stopped"
			}
			if n%2 != 0 && i%3 != 0 {
				v.ParentID = fmt.Sprintf("row-%02d", i-i%3)
			}
			m.sessions = append(m.sessions, v)
		}
		groups := m.sessionDisplayGroups()
		count := 0
		for _, group := range groups {
			count += len(group.Rows)
		}
		m.cursor = r.Intn(count)
		geo := m.sessionGeometry()
		var strip []cell
		index, selTop, selEnd, preferred := 0, 0, 0, 0
		for _, g := range groups {
			strip = append(strip, cell{})
			for j, row := range g.Rows {
				h := geo.row
				id := "session:" + row.View.ID
				if row.Kind == sessionRowToggle {
					id = "toggle:" + row.GroupID
					h = 1
				} else if row.Tree.Active && index != m.cursor {
					h = 1
				}
				top := len(strip)
				c := cell{id, top, top + h}
				for k := 0; k < h; k++ {
					strip = append(strip, c)
				}
				if index == m.cursor {
					selTop, selEnd, preferred = top, top+h, top
					if j == 0 && geo.body > h {
						preferred--
					}
				}
				index++
			}
		}
		maxScroll := max(0, len(strip)-geo.body)
		start := min(max(0, selEnd-geo.body), maxScroll)
		if preferred < start && selEnd-preferred <= geo.body {
			start = preferred
		}
		if geo.body >= 2 && start > 0 && strip[start].id != "" && strip[start].top < start && selEnd-strip[start].top <= geo.body {
			start = strip[start].top
		}
		if n%3 != 0 {
			m.pinList(r.Intn(len(strip) + 8))
			start = min(m.mouseListStart, maxScroll)
		}
		p := m.sessionsLayout()
		if p.ListStart != start || p.MaxScroll != maxScroll {
			t.Fatalf("case %d viewport chosen=%d..(+%d), want %d max=%d; selected [%d,%d)", n, p.ListStart, p.MaxScroll, start, maxScroll, selTop, selEnd)
		}
		for y := 0; y < geo.body; y++ {
			id := ""
			if k := start + y; k < len(strip) {
				c := strip[k]
				if c.top >= start && c.end <= start+geo.body {
					id = c.id
				}
			}
			got := p.target(geo.left/2, geo.top+y)
			if strings.HasPrefix(got, "session:") || strings.HasPrefix(got, "toggle:") {
			} else {
				got = ""
			}
			if id != got {
				t.Fatalf("case %d/body y=%d scroll=%d: hit=%q want=%q", n, y, start, got, id)
			}
		}
		m.cancelRefresh()
	}
}

func perfContractStep(m harborModel, msg tea.Msg) harborModel {
	next, _ := m.Update(msg)
	return next.(harborModel)
}
func perfContractID(m harborModel) string {
	if v, ok := m.selected(); ok {
		return v.ID
	}
	return ""
}

// Exercise actual Update and View (including hit caching), not controller-only
// helpers. A matching array length is not an identity/target/content witness.
func TestPerfContractPublication(t *testing.T) {
	setTestColorProfile(t, true, true)
	rng := rand.New(rand.NewSource(0x41484944))
	for c := 0; c < 40; c++ {
		m := newHarborModel(&previewServiceFixture{})
		m.width = 115
		m.height = 32
		rows := []sessionView{previewFixture("A"), previewFixture("B"), previewFixture("C"), previewFixture("D")}
		m = perfContractStep(m, appLoaded{sessions: slices.Clone(rows), generation: m.listGeneration})
		m = perfContractStep(m, uiKey("down"))
		selected := perfContractID(m)
		if selected == "" {
			t.Fatal("fixture selected no session")
		}
		frame := m.View().Content
		oldTarget, epoch := m.preview.target, m.preview.generation
		same := slices.Clone(rows)
		m = perfContractStep(m, appLoaded{sessions: same, generation: m.listGeneration})
		if got := m.View().Content; got != frame || m.preview.target != oldTarget || m.preview.generation != epoch || perfContractID(m) != selected {
			t.Fatalf("case %d identical snapshot changed an observable", c)
		}
		w, h := 92+rng.Intn(30), 29+rng.Intn(5)
		m = perfContractStep(m, tea.WindowSizeMsg{Width: w, Height: h})
		if perfContractID(m) != selected {
			t.Fatalf("case %d resize retargeted", c)
		}
		g := m.sessionGeometry()
		_ = m.View()
		m = perfContractStep(m, tea.MouseWheelMsg{X: 5, Y: g.top + 1, Button: tea.MouseWheelDown})
		if perfContractID(m) != selected || m.preview.target.id != selected {
			t.Fatalf("case %d list wheel retargeted", c)
		}
		m = perfContractStep(m, uiKey("down"))
		nextID := perfContractID(m)
		if nextID == "" || nextID == selected || m.preview.target.id != nextID {
			t.Fatalf("case %d keyboard failed to retarget", c)
		}
		m = perfContractStep(m, uiKey("up"))
		if perfContractID(m) != selected || m.preview.generation == epoch {
			t.Fatalf("case %d ABA did not allocate a fresh preview", c)
		}
		m = perfContractStep(m, previewDone{generation: epoch, frame: previewSnapshot{lines: []string{"OBSOLETE-TERMINAL"}}})
		if strings.Contains(m.View().Content, "OBSOLETE-TERMINAL") || slices.Contains(m.preview.frame.lines, "OBSOLETE-TERMINAL") {
			t.Fatal("late preview escaped")
		}
		rng.Shuffle(len(rows), func(i, j int) { rows[i], rows[j] = rows[j], rows[i] })
		m = perfContractStep(m, appLoaded{sessions: slices.Clone(rows), generation: m.listGeneration})
		if perfContractID(m) != selected {
			t.Fatalf("case %d refresh reorder lost %q", c, selected)
		}
		for i := range rows {
			if rows[i].ID == selected {
				rows[i].Name = "Renamed"
				rows[i].RunToken = "replacement"
				rows[i].Runtime.Terminal = "terminal-replacement"
			}
		}
		m = perfContractStep(m, appLoaded{sessions: slices.Clone(rows), generation: m.listGeneration})
		if !strings.Contains(m.View().Content, "Renamed") || m.preview.target.terminal != "terminal-replacement" {
			t.Fatalf("case %d equal-length replacement did not invalidate", c)
		}
		m = perfContractStep(m, appLoaded{sessions: nil, err: errors.New("OBSOLETE-DISCOVERY"), generation: m.listGeneration + 1})
		if perfContractID(m) != selected || strings.Contains(m.View().Content, "OBSOLETE-DISCOVERY") {
			t.Fatal("wrong-generation discovery overwrote live state")
		}
		rows = slices.DeleteFunc(rows, func(v sessionView) bool { return v.ID == selected })
		m = perfContractStep(m, appLoaded{sessions: rows, generation: m.listGeneration})
		if perfContractID(m) != "" || !m.selectionMissing || m.preview.target.id != "" {
			t.Fatalf("case %d deletion silently retargeted", c)
		}
		m = perfContractStep(m, uiKey("down"))
		if perfContractID(m) == "" {
			t.Fatal("explicit navigation did not restore a selection")
		}
		m = perfContractStep(m, appLoaded{err: errors.New("DISCOVERY-OFFLINE"), generation: m.listGeneration})
		for _, v := range m.sessions {
			if v.Running || v.Runtime.Presence != "stale" {
				t.Fatal("error reused observed live snapshot")
			}
		}
		if !strings.Contains(m.View().Content, "DISCOVERY-OFFLINE") || m.preview.target.id != "" {
			t.Fatal("failure not visible or stale preview survived")
		}
		m.cancelRefresh()
	}
}

// A warm frame and a freshly initialized model must agree on bytes and hits,
// not just a digest. Vary one data dimension at a time on independent copies.
func TestPerfContractColdFrameEquivalence(t *testing.T) {
	setTestColorProfile(t, true, true)
	fixtures := func() []sessionView {
		return []sessionView{previewFixture("Alpha"), previewFixture("Beta"), previewFixture("Gamma")}
	}
	setup := func(rows []sessionView) harborModel {
		m := newHarborModel(&fakeApplicationService{})
		m.width = 102
		m.height = 32
		return perfContractStep(m, appLoaded{sessions: rows, generation: m.listGeneration})
	}
	for _, mutation := range []string{"identical", "name", "activity", "warning", "project", "token", "parent", "pin", "subtitle", "profile"} {
		m := setup(fixtures())
		_ = m.View()
		v := fixtures()
		switch mutation {
		case "name":
			v[1].Name = "Distinct British spelling"
		case "activity":
			v[1].Runtime.Activity = "blocked"
			v[1].Status = "Blocked"
		case "warning":
			v[1].DiscoveryWarning = "Fixture warning"
		case "project":
			v[1].WorkingDirectory = "/fixture-other-dir"
		case "token":
			v[1].RunToken = "new-run"
		case "parent":
			v[1].ParentID = v[0].ID
		case "pin":
			v[0].Pinned = true
		case "subtitle":
			v[1].Reason = "reason changed"
		case "profile":
			v[1].Profile = &profileBinding{WorkspaceID: "local", ProfileID: "new", Client: "codex", EnvironmentID: "native"}
		}
		m = perfContractStep(m, appLoaded{sessions: v, generation: m.listGeneration})
		cold := setup(slices.Clone(v))
		// Cold initialization may pick a different first item; compare the
		// same explicit selected identity, not independent fallback choices.
		if id := perfContractID(m); id != "" {
			cold.focusSessionRowID(id)
		}
		a, b := m.View().Content, cold.View().Content
		if a != b || !reflect.DeepEqual(m.sessionsLayout().Hits, cold.sessionsLayout().Hits) || !reflect.DeepEqual(m.sessions, cold.sessions) {
			t.Fatalf("%s: warm frame/hits/roster differ from cold reference", mutation)
		}
		m.cancelRefresh()
		cold.cancelRefresh()
	}
}

// Exercise the two independent asynchronous sources in both orders. The latest
// list can invalidate an older content result even when IDs and slice length
// didn't change. Opening a new query explicitly selects the best match;
// preserving a numeric cursor across typed queries is NOT the product contract.
func TestPerfContractFilterAndContentRebinding(t *testing.T) {
	setTestColorProfile(t, true, true)
	for _, late := range []bool{false, true} {
		m := newHarborModel(&fakeApplicationService{})
		m.width, m.height = 110, 28
		rows := []sessionView{previewFixture("A"), previewFixture("B"), previewFixture("C")}
		rows[1].Name = "Uniquefiltertarget"
		m = perfContractStep(m, appLoaded{sessions: slices.Clone(rows), generation: m.listGeneration})
		m = perfContractStep(m, uiKey("/"))
		m = perfContractStep(m, tea.PasteMsg{Content: "uniquefiltertarget"})
		if m.filter != "uniquefiltertarget" || perfContractID(m) != "B" {
			t.Fatal("query did not select the only match")
		}
		slices.Reverse(rows)
		m = perfContractStep(m, appLoaded{sessions: slices.Clone(rows), generation: m.listGeneration})
		if perfContractID(m) != "B" {
			t.Fatal("query refresh changed selection")
		}
		m = perfContractStep(m, tea.WindowSizeMsg{Width: 70, Height: 20})
		if perfContractID(m) != "B" {
			t.Fatal("query resize changed selection")
		}
		m = perfContractStep(m, uiKey("esc"))
		m = perfContractStep(m, uiKey("esc"))
		if m.filter != "" || perfContractID(m) != "B" {
			t.Fatal("clear query failed to preserve surviving selection")
		}
		snap := &sessionContentSnapshot{Entries: map[string]sessionContentEntry{}}
		for _, v := range rows {
			snap.Entries[v.ID] = sessionContentEntry{binding: sessionContentBindingFor(v)}
		}
		if !late {
			m = perfContractStep(m, appContentLoaded{snapshot: snap})
		}
		rows[0].External = true // content must not survive when a record changes ownership
		m = perfContractStep(m, appLoaded{sessions: slices.Clone(rows), generation: m.listGeneration})
		if late {
			m = perfContractStep(m, appContentLoaded{snapshot: snap})
		}
		if m.contentSnapshot == nil || len(m.contentSnapshot.Entries) != 2 {
			t.Fatalf("late=%v: obsolete bindings retained or healthy ones erased", late)
		}
		if _, ok := m.contentSnapshot.Entries[rows[0].ID]; ok {
			t.Fatal("stale content attached to an external row")
		}
		m.cancelRefresh()
	}
}

func TestPerfContractIdleClockPredicate(t *testing.T) {
	setTestColorProfile(t, false, false)
	t.Setenv("AGENT_HARBOR_REDUCED_MOTION", "0")
	for _, presence := range []string{"observed", "not_observed", "stale", ""} {
		for _, activity := range []string{"working", "idle", "blocked", "done", ""} {
			for bits := 0; bits < 8; bits++ {
				isPending, hasWarning, fallbackWorking := bits&1 != 0, bits&2 != 0, bits&4 != 0
				m := newHarborModel(&fakeApplicationService{})
				m.width, m.height = 110, 30
				m.sessions = []sessionView{previewFixture("one")}
				m.syncMotion(true)
				if m.motion.cancel == nil {
					t.Fatal("fixture expected a running clock")
				}
				prior := m.motion.ctx
				v := previewFixture("one")
				v.Runtime.Presence, v.Runtime.Activity, v.Runtime.LaunchPending = presence, activity, isPending
				if hasWarning {
					v.DiscoveryWarning = "fixture offline"
				}
				if fallbackWorking {
					v.Status = "Working"
				} else {
					v.Status = "Idle"
				}
				m = perfContractStep(m, appLoaded{sessions: []sessionView{v}, generation: m.listGeneration})
				want := presence == "observed" && activity == "working" && !isPending || presence == "" && !hasWarning && fallbackWorking
				if (m.motion.cancel != nil) != want || (!want && prior.Err() == nil) {
					t.Fatalf("presence=%q activity=%q flags=%d clock=%t want=%t", presence, activity, bits, m.motion.cancel != nil, want)
				}
				m.cancelRefresh()
			}
		}
	}
}
