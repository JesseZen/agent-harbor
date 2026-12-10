package main

import (
	"errors"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

func checkStructureAgainstMaterialized(t *testing.T, m harborModel, shape *sessionStructure, sample int) {
	t.Helper()
	reference := m
	reference.sessionFrameGroups = nil
	reference.sessionStructure = nil
	groups := reference.sessionDisplayGroups()
	for _, height := range []int{1, 2} {
		for cursor := -1; cursor <= len(shape.rows); cursor++ {
			reference.cursor = cursor
			want, _, _ := reference.legacySessionListPlan(sessionGeometry{row: height, body: 8})
			got := shape.plan(m.sessions, cursor, height)
			total := 0
			if len(want) > 0 {
				last := want[len(want)-1]
				total = last.top + last.height
			}
			if got.slots != len(want) || got.total != total {
				t.Fatalf("sample=%d cursor=%d rowheight=%d shape=%d/%d want=%d/%d", sample, cursor, height, got.slots, got.total, len(want), total)
			}
			for slot, entry := range want {
				if !reflect.DeepEqual(got.entry(slot), entry) {
					t.Fatalf("sample=%d keep=%q cursor=%d height=%d slot=%d differs", sample, m.keepSelectedID, cursor, height, slot)
				}
				for line := entry.top; line < entry.top+entry.height; line++ {
					if got.slotAtLine(line) != slot {
						t.Fatalf("sample=%d wrong inverse line=%d", sample, line)
					}
				}
			}
			if got.slotAtLine(total) != got.slots {
				t.Fatal("EOF must not index a row")
			}
		}
	}
	if !reflect.DeepEqual(shape.suffix, reference.groupSuffixes(groups)) {
		t.Fatalf("sample=%d suffix mismatch", sample)
	}
	for _, h := range shape.heads {
		if h.Rows != nil {
			t.Fatal("projection retained full display rows")
		}
	}
}

// Every transition compares to the original full materializer, not just new
// cache readers. Exercise both reusable default shapes and forced, hidden IDs.
func TestStructureGeometryAndKeepProperty(t *testing.T) {
	const seed = 2026121038
	r := rand.New(rand.NewSource(seed))
	var visibleReuse, forced, mixedTree bool
	for sample := 0; sample < 36; sample++ {
		m := tallSessionsFixture(78, 23, 7+r.Intn(8))
		m.flatSessions = sample%5 == 2
		m.archivedView = sample%9 == 1
		m.nodeCollapsed = map[string]bool{}
		m.expandedGroups = map[string]bool{"active": r.Intn(2) == 1, "stopped": r.Intn(2) == 1}
		for i := range m.sessions {
			v := &m.sessions[i]
			if sample%4 != 0 {
				v.Archived = r.Intn(7) == 0
				v.Pinned = r.Intn(4) == 0
				v.External = r.Intn(9) == 0
				if r.Intn(2) == 0 {
					v.Runtime = runtimeObservation{Presence: "observed", Activity: "working"}
				}
				if i > 0 && r.Intn(3) != 0 {
					v.ParentID = m.sessions[r.Intn(i)].ID
				}
				if r.Intn(3) == 0 {
					m.nodeCollapsed[v.ID] = r.Intn(2) == 0
				}
			}
			v.Name = []string{"项目🍋", "item", "identical", "item"}[i%4]
		}
		if sample%8 == 7 {
			m.filter = "item"
		}
		shape := m.prepareStructure()
		if shape == nil {
			t.Fatalf("sample=%d valid unique input unexpectedly bypassed", sample)
		}
		checkStructureAgainstMaterialized(t, m, shape, sample)
		for _, candidate := range []string{m.sessions[0].ID, m.sessions[len(m.sessions)-1].ID, "", "not-present"} {
			prior := m.currentStructure()
			m.keepSelectedID = candidate
			shape = m.prepareStructure()
			if shape == nil {
				t.Fatalf("sample=%d forced keep unexpectedly bypassed", sample)
			}
			visibleReuse = visibleReuse || candidate != "" && prior == shape
			forced = forced || shape.forced != "" && shape.forced == candidate
			mixedTree = mixedTree || shape.plan(m.sessions, 0, 2).raiseAfter != 0
			checkStructureAgainstMaterialized(t, m, shape, sample)
		}
		m.cancelRefresh()
	}
	if !visibleReuse || !forced || !mixedTree {
		t.Fatalf("coverage seed=%d visible=%v forced=%v mixed-tree=%v", seed, visibleReuse, forced, mixedTree)
	}
}

func TestStructureSnapshotForksAndInvalidation(t *testing.T) {
	m := tallSessionsFixture(98, 24, 15)
	defer m.cancelRefresh()
	base := m.prepareStructure()
	if base == nil {
		t.Fatal("no base shape")
	}
	work := slices.Clone(m.sessions)
	accept := func(ancestor harborModel, name string) harborModel {
		work[0].Name = name
		model, _ := ancestor.Update(appLoaded{generation: ancestor.listGeneration, sessions: work})
		return model.(harborModel)
	}
	left, right := accept(m, "left"), accept(m, "right")
	if m.sessions[0].Name != "Row 00" || left.sessions[0].Name != "left" || right.sessions[0].Name != "right" {
		t.Fatal("reader reuse or sibling observation mutated a published roster")
	}
	if left.currentStructure() == base || right.currentStructure() == base || left.currentStructure() == right.currentStructure() {
		t.Fatal("different equal-length observations shared a structural generation")
	}
	stale, _ := left.Update(appLoaded{generation: left.listGeneration + 1, sessions: right.sessions})
	late := stale.(harborModel)
	if late.sessions[0].Name != "left" || late.currentStructure() != left.currentStructure() {
		t.Fatal("late observation replaced or invalidated the accepted shape")
	}
	offline, _ := left.Update(appLoaded{generation: left.listGeneration, err: errors.New("fixture offline")})
	bad := offline.(harborModel)
	if bad.sessions[0].Runtime.Presence != "stale" || left.sessions[0].Runtime.Presence == "stale" || bad.currentStructure() == left.currentStructure() {
		t.Fatal("discovery-error write leaked to a published roster")
	}
	prior := right.currentStructure()
	right.detachStructureViews()
	right.sessions[0].Pinned = true
	if prior == nil || right.currentStructure() != nil || left.sessions[0].Pinned {
		t.Fatal("in-place mutation failed ownership boundary")
	}

	m = left
	m.uiFocus = "list"
	m.width = 45
	m.height = 12
	m.detailScroll = 4
	m.cursor = 7
	if m.currentStructure() != left.currentStructure() {
		t.Fatal("geometry/focus/selection are live inputs, not new snapshots")
	}
	m.filter = "row"
	if m.currentStructure() != nil {
		t.Fatal("query reused stale rows")
	}
	m.prepareStructure()
	m.contentSnapshot = &sessionContentSnapshot{}
	if m.currentStructure() != nil {
		t.Fatal("search content changed without invalidating structure")
	}
	m = left
	m.expandedGroups = map[string]bool{"stopped": false}
	if m.currentStructure() != nil {
		t.Fatal("fold changed without invalidating structure")
	}
	m = left
	m.grouper = statusGrouper{}
	if m.currentStructure() != nil || m.prepareStructure() != nil {
		t.Fatal("stateful custom grouper cannot share an index")
	}
	m = left
	m.detachStructureViews()
	m.sessions[1].ID = m.sessions[0].ID
	if m.prepareStructure() != nil {
		t.Fatal("ambiguous record IDs must use original full-fidelity path")
	}
	m = left
	m.detachStructureViews()
	m.sessions[1].ID = "toggle:stopped"
	if m.prepareStructure() != nil {
		t.Fatal("ambiguous hit namespace must use original full-fidelity path")
	}
}

// Start with allocated, populated fold maps: cloning only on a nil first
// write would not protect either of the previously published model values.
func TestStructureOldModelFoldsRemainImmutable(t *testing.T) {
	m := tallSessionsFixture(78, 24, 10)
	defer m.cancelRefresh()
	for i := range m.sessions {
		v := m.sessions[i]
		m.sessions[i] = makeOrganizeSession(v.ID, v.Name, "observed", "idle")
	}
	m.expandedGroups = map[string]bool{"active": true}
	base := m.prepareStructure()
	before, _, _ := m.legacySessionListPlan(sessionGeometry{row: 2, body: 8})
	for _, direct := range []bool{false, true} {
		fork := m
		if direct {
			fork.toggleSessionGroup("active")
		} else if !fork.collapseCurrentGroup() {
			t.Fatal("fixture must include expanded group toggle")
		}
		after, _, _ := m.legacySessionListPlan(sessionGeometry{row: 2, body: 8})
		if fork.expandedGroups["active"] || !m.expandedGroups["active"] || m.currentStructure() != base || !reflect.DeepEqual(before, after) {
			t.Fatal("group-fold fork changed previous model")
		}
	}
	m.detachStructureViews()
	m.sessions[1].ParentID = m.sessions[0].ID
	m.nodeCollapsed = map[string]bool{m.sessions[0].ID: false}
	base = m.prepareStructure()
	before, _, _ = m.legacySessionListPlan(sessionGeometry{row: 2, body: 8})
	for _, all := range []bool{false, true} {
		fork := m
		var ok bool
		if all {
			ok = fork.toggleAllNodeFolds()
		} else {
			ok = fork.toggleNodeFold(m.sessions[0].ID)
		}
		after, _, _ := m.legacySessionListPlan(sessionGeometry{row: 2, body: 8})
		if !ok || !fork.nodeCollapsed[m.sessions[0].ID] || m.nodeCollapsed[m.sessions[0].ID] || m.currentStructure() != base || !reflect.DeepEqual(before, after) {
			t.Fatal("node-fold fork changed previous model")
		}
	}
	m.detachStructureViews()
	m.sessions[0].ID = ""
	if m.prepareStructure() != nil {
		t.Fatal("empty source ID must not share selection sentinel")
	}
}
