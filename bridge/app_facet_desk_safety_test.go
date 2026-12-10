package main

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestFacetDeskBasenameAndStaleLabel(t *testing.T) {
	fdIsolate(t)
	v := fdState(t)
	a, b := v[0], v[1]
	a.WorkingDirectory = "/work/one/api"
	b.WorkingDirectory = "/work/two/api"
	views := []sessionView{a, b}
	d := newFacetDesk()
	d.marks[a.ID], d.marks[b.ID] = true, true
	opts := d.opts(views)
	seen := map[string]bool{}
	for _, o := range opts {
		if o.kind == "project" {
			seen[o.display] = true
			d.apply(o)
			d.start("delete", "", d.list(views))
			fdExpect(t, 1, len(d.review))
			fdExpect(t, 1, d.reviewHidden)
			d.review = nil
			d.project = ""
		}
	}
	fdExpect(t, 2, len(seen))
	t.Log("two /api basenames are independent project lenses with distinct names")
	root, _ := bridgeHome()
	_, e := facetEditTags(root, v[:1], "signal", true)
	if e != nil {
		t.Fatal(e)
	}
	_, e = facetEditTags(root, v[:1], "signal", false)
	if e != nil {
		t.Fatal(e)
	}
	r := facetRun(harborService{}, v[:1], "delete", "", "signal")().(facetResult)
	fdExpect(t, 0, len(r.done))
	fdExpect(t, 1, len(r.failed))
	fdExpect(t, 12, len(fdState(t)))
	_, e = facetEditTags(root, v[:1], "signal", true)
	if e != nil {
		t.Fatal(e)
	}
	r = facetRun(harborService{}, v[:1], "delete", "", "signal")().(facetResult)
	fdExpect(t, 1, len(r.done))
	labels, e := facetReadTags(root)
	if e != nil {
		t.Fatal(e)
	}
	fdExpect(t, 0, len(labels[v[0].ID]))
	t.Log("retag during review blocks deletion; actual deletion cleans its label mapping")
}
func TestFacetDeskConcurrentTagsAndActiveMark(t *testing.T) {
	fdIsolate(t)
	v := fdState(t)
	root, _ := bridgeHome()
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := facetEditTags(root, v[:1], fmt.Sprintf("tag%d", i), true)
			errs <- e
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	tags, e := facetReadTags(root)
	if e != nil {
		t.Fatal(e)
	}
	fdExpect(t, 12, len(tags[v[0].ID]))
	d := newFacetDesk()
	d.marks[v[0].ID] = true
	d.marks[v[3].ID] = true
	d.start("delete", "", v)
	fdExpect(t, 0, len(d.review))
	fdExpect(t, true, strings.Contains(d.note, "protected"))
	d.start("tag", "crew", v)
	fdExpect(t, 2, len(d.review))
	r := facetRun(harborService{}, v[3:4], "tag", "crew")().(facetResult)
	if len(r.failed) > 0 {
		t.Fatal(r.failed)
	}
	fdExpect(t, true, facetHas(r.tags[v[3].ID], "crew"))
	t.Log("12 concurrent edits survived; live row may be labelled, never removed")
}
func TestFacetDeskFiniteScopeModel(t *testing.T) {
	base := fdSynthetic(0)
	var rows []sessionView
	for _, s := range base[:3] {
		rows = append(rows, sessionView{session: s, Runtime: unknownRuntime(s)})
	}
	count := 0
	// All possible 3-record marker × lens × eligibility masks. Independent
	// specification (bitwise set intersection) versus actual review construction.
	for marks := 0; marks < 8; marks++ {
		for visible := 0; visible < 8; visible++ {
			for safe := 0; safe < 8; safe++ {
				d := newFacetDesk()
				var v []sessionView
				for i, r := range rows {
					bit := 1 << i
					if marks&bit != 0 {
						d.marks[r.ID] = true
					}
					if safe&bit == 0 {
						r.IdentityWarning = "unverified"
					}
					if visible&bit != 0 {
						v = append(v, r)
					}
				}
				d.start("delete", "", v)
				got := 0
				for _, r := range d.review {
					for i, x := range rows {
						if r.ID == x.ID {
							got |= 1 << i
						}
					}
				}
				expected := marks & visible
				if expected&^safe != 0 {
					expected = 0
				}
				if got != expected {
					t.Fatal(marks, visible, safe, got)
				}
				count++
			}
		}
	}
	fdExpect(t, 512, count)
	t.Log("bounded, exhaustive: all 512 scopes equal M ∩ V only if all chosen are eligible; otherwise no review")
}

func TestFacetDeskStockRetiredAndReceipt(t *testing.T) {
	fdIsolate(t)
	s := retiredFixtureRecord(t)
	at := fdSynthetic(0)[0].CreatedAt
	s.LastExitAt = &at
	s.ProcessGroup = 0
	s.ID = fdSID(13)
	s.WorkingDirectory = "/lab/Beacon"
	if e := withSessions(func(a []session) ([]session, error) { return append(a, s), nil }); e != nil {
		t.Fatal(e)
	}
	v, e := (harborService{}).Get(s.ID)
	if e != nil {
		t.Fatal(e)
	}
	fdExpect(t, "ready", v.Recovery)
	fdExpect(t, false, facetSafe(v))
	fdExpect(t, false, facetTaggable(v))
	r := facetRun(harborService{}, []sessionView{v}, "delete", "")().(facetResult)
	fdExpect(t, 0, len(r.done))
	fdExpect(t, 1, len(r.failed))
	fdExpect(t, 13, len(fdState(t)))
	m := newHarborModel(harborService{})
	defer m.cancelRefresh()
	m.facets = newFacetDesk()
	m.screen = "facet-desk"
	m.width = 57
	m.height = 24
	next, _ := m.facetApplyResult(r)
	m = next.(harborModel)
	fdExpect(t, true, m.facets.receiptOpen)
	fdExpect(t, true, strings.Contains(m.facetView(), "ACTION RECEIPT"))
	fdExpect(t, true, strings.Contains(m.facetView(), v.ID))
	t.Log("stock retired fixture kept with Recovery=ready; exact failed ID available at 57 columns")
}

func TestFacetDeskOfficialIdentityRechecked(t *testing.T) {
	fdIsolate(t)
	fixture := fdSynthetic(0)[3]
	at := fixture.CreatedAt
	fixture.ProcessGroup = 0
	fixture.ID = fdSID(13)
	fixture.LastExitAt = &at
	bads := []session{fixture, fixture, fixture}
	q := *fixture.Conversation
	q.Status = "conflict"
	bads[0].Conversation = &q
	q2 := *fixture.Conversation
	q2.Pane = ""
	bads[1].Conversation = &q2
	q3 := *fixture.Conversation
	q3.Reference.Value = "not-a-uuid"
	bads[2].Conversation = &q3
	bads[2].CodexSessionID = q3.Reference.Value
	for i := range bads {
		bads[i].ID = fdSID(13 + i)
	}
	if e := withSessions(func(a []session) ([]session, error) { return append(a, bads...), nil }); e != nil {
		t.Fatal(e)
	}
	rows := []sessionView{}
	for _, s := range bads {
		v, e := (harborService{}).Get(s.ID)
		if e != nil {
			t.Fatal(e)
		}
		rows = append(rows, v)
		fdExpect(t, "ready", v.Recovery)
		fdExpect(t, false, facetSafe(v))
	}
	r := facetRun(harborService{}, rows, "delete", "")().(facetResult)
	fdExpect(t, 1, len(r.failed))
	fdExpect(t, 0, len(r.done))
	fdExpect(t, 15, len(fdState(t)))
	t.Log("three stored-ready counterexamples: conflict, missing observation, malformed ID; 15/15 retained")
}
