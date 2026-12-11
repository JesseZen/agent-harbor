package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func fBatchRows(n int) []sessionView {
	out := make([]sessionView, n)
	for i := range out {
		s := session{ID: fdSID(i + 1), Name: fmt.Sprintf("Fixture %d", i+1), WorkingDirectory: "/fixture"}
		out[i] = sessionView{session: s, Runtime: unknownRuntime(s)}
	}
	return out
}
func fBatchMarks(d *facetDesk) []string {
	var ids []string
	for id, v := range d.marks {
		if v {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
func TestFacetBatchRangeAndReorder(t *testing.T) {
	d := newFacetDesk()
	rs := fBatchRows(7)
	rs[2].IdentityWarning = "fixture unverified"
	d.toggleBatch(rs)
	d.markBatchOne(rs, 6)
	d.setBatchAnchor(rs, 0)
	d.markBatchRange(rs, 5)
	if got := strings.Join(fBatchMarks(d), " "); got != strings.Join([]string{fdSID(1), fdSID(2), fdSID(4), fdSID(5), fdSID(6), fdSID(7)}, " ") {
		t.Fatal(got)
	}
	d.markBatchRange(rs, 3)
	old := fBatchMarks(d)
	if !slices.Equal(old, []string{fdSID(1), fdSID(2), fdSID(4), fdSID(7)}) {
		t.Fatal(old)
	}
	rs[0], rs[3] = rs[3], rs[0]
	d.markBatchRange(rs, 5)
	if !slices.Equal(old, fBatchMarks(d)) || !strings.Contains(d.note, "Range reset") {
		t.Fatal(d.note, fBatchMarks(d))
	}
	d.markBatchRange(rs[:3], 1)
	if !slices.Equal(old, fBatchMarks(d)) {
		t.Fatal("hidden member added", d.note, fBatchMarks(d))
	}
}
func TestFacetBatchBoundedMembership(t *testing.T) {
	for bits := 0; bits < 64; bits++ {
		for start := 0; start < 6; start++ {
			for end := 0; end < 6; end++ {
				d := newFacetDesk()
				rs := fBatchRows(6)
				for i := range rs {
					if bits&(1<<i) != 0 && i != start {
						rs[i].IdentityWarning = "no"
					}
				}
				d.toggleBatch(rs)
				d.setBatchAnchor(rs, start)
				d.markBatchRange(rs, end)
				want := []string{}
				for i := min(start, end); i <= max(start, end); i++ {
					if i == start || bits&(1<<i) == 0 {
						want = append(want, rs[i].ID)
					}
				}
				if got := fBatchMarks(d); !slices.Equal(got, want) {
					t.Fatalf("case %d %d %d: %v != %v", bits, start, end, got, want)
				}
			}
		}
	}
}
func TestFacetBatchMouseFocusHoverAndLegacyEnter(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	defer m.cancelRefresh()
	d := newFacetDesk()
	m.facets, m.screen, m.width, m.height, m.sessions = d, "facet-desk", 120, 30, fBatchRows(6)
	d.focusID = m.sessions[0].ID
	if frame := ansi.Strip(m.facetView()); strings.Contains(frame, "[ ]") || strings.Contains(frame, "□") {
		t.Fatal(frame)
	}
	g := m.workbenchGeometry()
	ox := g.a + 4
	target := func(x, y int, mod tea.KeyMod) tea.MouseClickMsg {
		return tea.MouseClickMsg{Button: tea.MouseLeft, X: ox + x, Y: g.origin + y, Mod: mod}
	}
	n, cmd := m.Update(tea.MouseMotionMsg{X: ox + 8, Y: g.origin + 5})
	if cmd != nil || d.batch.hoverID != m.sessions[1].ID || d.focusID != m.sessions[0].ID || len(d.marks) != 0 {
		t.Fatal(cmd, d.batch, d.focusID, d.marks)
	}
	m = n.(harborModel)
	n, _ = m.Update(target(8, 5, 0))
	m = n.(harborModel)
	if d.focusID != m.sessions[1].ID || len(d.marks) != 0 {
		t.Fatal(d.focusID, d.marks)
	}
	n, cmd = m.Update(fdKey("enter"))
	if got := n.(harborModel); cmd == nil || got.reviewed.ID != m.sessions[1].ID || got.screen != "busy" || len(d.marks) != 0 {
		t.Fatal("native single-entry missing", got.screen, got.reviewed.ID)
	}
	d.batch.singleReturn = false
	n, _ = m.Update(fdKey("b"))
	m = n.(harborModel)
	press := target(3, 4, 0)
	n, _ = m.Update(press)
	m = n.(harborModel)
	if len(d.marks) != 0 {
		t.Fatal("press committed prematurely")
	}
	n, _ = m.Update(tea.MouseReleaseMsg(press))
	m = n.(harborModel)
	if !d.marks[m.sessions[1].ID] {
		t.Fatal(d.marks)
	}
	// The Super application branch is tested here, not claimed as a protocol capability.
	press = target(8, 5, tea.ModSuper)
	n, _ = m.Update(press)
	m = n.(harborModel)
	n, _ = m.Update(tea.MouseReleaseMsg(press))
	m = n.(harborModel)
	if len(d.marks) != 0 {
		t.Fatal(d.marks)
	}
	press = target(8, 5, tea.ModCtrl)
	n, _ = m.Update(press)
	m = n.(harborModel)
	n, _ = m.Update(tea.MouseReleaseMsg(press))
	m = n.(harborModel)
	if !d.marks[m.sessions[1].ID] {
		t.Fatal("explicitly forwarded Ctrl should toggle")
	}
	n, _ = m.Update(fdKey("esc"))
	if z := n.(harborModel); z.screen != "facet-desk" || d.batch.enabled || len(d.marks) != 0 {
		t.Fatal("Esc must only end batch first")
	}
}

func TestFacetBatchEvidenceSnapshot(t *testing.T) {
	mode := os.Getenv("FACET_BATCH_SNAPSHOT")
	if mode == "" {
		t.Skip("private CNB synthetic snapshot only")
	}
	root, err := bridgeHome()
	parent := filepath.Dir(root)
	if err != nil || !strings.HasPrefix(root, "/workspace/harbor-sessions-layouts.facet-batch.") || !strings.HasPrefix(filepath.Base(parent), "sandbox-") || filepath.Base(root) != "db" || filepath.Dir(mode) != parent {
		t.Fatal("non-fixture state denied")
	}
	if actual, err := filepath.EvalSymlinks(parent); err != nil || actual != parent {
		t.Fatal("non-canonical lab root")
	}
	if err := os.WriteFile(mode, fdDigest(t), 0600); err != nil {
		t.Fatal(err)
	}
}
