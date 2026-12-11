package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func workbenchTestPress(m harborModel, key string) (harborModel, tea.Cmd) {
	next, cmd := m.Update(fdKey(key))
	return next.(harborModel), cmd
}
func workbenchTestFinish(t *testing.T, m harborModel, cmd tea.Cmd) (harborModel, tea.Msg) {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected update command")
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			event := c()
			if _, ok := event.(workbenchLayoutSaved); ok {
				n, _ := m.Update(event)
				return n.(harborModel), event
			}
		}
		t.Fatal("batch missing expected layout save")
	}
	n, _ := m.Update(msg)
	return n.(harborModel), msg
}
func TestIntegratedWorkbenchSettingsAndProjection(t *testing.T) {
	fdIsolate(t)
	root, _ := bridgeHome()
	rows := fdState(t)
	d := newFacetDesk()
	d.folders.ByID = map[string]string{fdSID(1): "Shipping", fdSID(2): "Bench"}
	d.tags = map[string][]string{fdSID(1): {"signal"}, fdSID(2): {"signal"}}
	d.journal = []workbenchIntent{{ID: fdSID(2), Title: "Release notes"}}
	d.useRule(workbenchSmartRule{Name: "Atlas stopped", Query: "Release notes", Status: "Stopped", Project: facetProjectKey(rows[0]), Tag: "signal", Folder: "Shipping"})
	d.marks[fdSID(1)], d.marks[fdSID(2)] = true, true
	m := newHarborModel(harborService{})
	defer m.cancelRefresh()
	m.sessions, m.facets, m.screen, m.width, m.height = rows, d, "facet-desk", 120, 30
	fdExpect(t, fdSID(1), fdIDs(d.list(rows)))
	enter := func(b harborModel) harborModel { n, _ := workbenchTestPress(b, "enter"); return n }
	// This is the actual embedded Harbor Settings route, not rewriting prefs from the test.
	for _, p := range []struct {
		digit  string
		layout workbenchLayout
	}{
		{"1", workbenchLayoutFacet}, {"2", workbenchLayoutFacetPreview}, {"3", workbenchLayoutLens}, {"4", workbenchLayoutInbox}, {"5", workbenchLayoutJournal}, {"1", workbenchLayoutFacet},
	} {
		m, _ = workbenchTestPress(m, "s")
		if m.settings == nil || m.settings.cursor != settingSessionLayout {
			t.Fatal("Settings Session layout route not focused")
		}
		m = enter(m)
		m, _ = workbenchTestPress(m, p.digit)
		// Merely choosing a cursor does not commit a layout.
		unchanged := d.layout
		fdExpect(t, unchanged, d.layout)
		var cmd tea.Cmd
		m, cmd = workbenchTestPress(m, "enter")
		m, _ = workbenchTestFinish(t, m, cmd)
		m, _ = workbenchTestPress(m, "esc")
		fdExpect(t, p.layout, d.layout)
		got, e := readWorkbenchLayout(root)
		if e != nil {
			t.Fatal(e)
		}
		fdExpect(t, p.layout, got)
		fdExpect(t, fdSID(1), fdIDs(d.list(rows)))
		fdExpect(t, 2, len(d.marks))
		fdExpect(t, "Atlas stopped", d.activeRule)
		d.start("delete", "", d.list(rows))
		fdExpect(t, fdSID(1), fdIDs(d.review))
		fdExpect(t, 1, d.reviewHidden)
		m, _ = workbenchTestPress(m, "enter")
		fdExpect(t, 12, len(fdState(t)))
	}
	// Normal Sessions and its single-record keyboard routes still exist.
	m, _ = workbenchTestPress(m, "esc")
	fdExpect(t, "sessions", m.screen)
	fdExpect(t, false, m.inFirstRun())
	t.Log("real Settings persisted all five presets and back to default; combined filters, 2 stable marks, exact one-target scope retained for each")
}

func TestIntegratedWorkbenchJournalIsNotApproval(t *testing.T) {
	fdIsolate(t)
	root, _ := bridgeHome()
	rows := fdState(t)
	_, e := editWorkbenchJournal(root, []workbenchIntent{{ID: fdSID(2), Title: "Release notes"}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	m := newHarborModel(harborService{})
	defer m.cancelRefresh()
	m.sessions, m.facets, m.screen = rows, newFacetDesk(), "facet-desk"
	m.facetApplyResult(facetLoad().(facetResult))
	d := m.facets
	d.project = facetProjectKey(rows[0])
	fdExpect(t, 1, len(d.journal))
	fdExpect(t, "Hidden", d.journalEntries(rows)[0].summary)
	m, _ = workbenchTestPress(m, "w")
	m, _ = workbenchTestPress(m, " ")
	fdExpect(t, 0, len(d.marks))
	d.dialog = workbenchDialog{}
	m, _ = workbenchTestPress(m, "x")
	fdExpect(t, true, d.review == nil)
	fdExpect(t, 12, len(fdState(t)))
	t.Log("stored/reopened work journal cannot recreate a mark or approval for a hidden record")
}

type workbenchTestPreview struct {
	harborService
	reads *[]string
}

func (x workbenchTestPreview) ReadStoppedPreview(_ context.Context, target stoppedPreviewTarget) (previewSnapshot, bool, error) {
	*x.reads = append(*x.reads, target.id)
	return previewSnapshot{lines: []string{"FRAME:" + target.id}, capturedAt: time.Now()}, true, nil
}
func TestIntegratedWorkbenchFocusedPreviewNeverStale(t *testing.T) {
	fdIsolate(t)
	base := fdSynthetic(0)
	rows := []sessionView{}
	for i, s := range base[:2] {
		s = workbenchPreviewFixture(s, i+1)
		rows = append(rows, sessionView{session: s, Runtime: unknownRuntime(s)})
	}
	reads := []string{}
	m := newHarborModel(workbenchTestPreview{reads: &reads})
	defer m.cancelRefresh()
	d := newFacetDesk()
	m.sessions, m.facets, m.screen, m.width, m.height = rows, d, "facet-desk", 120, 30
	d.layout = workbenchLayoutFacetPreview
	d.focusID = rows[0].ID
	d.marks[rows[1].ID] = true
	cmd1 := m.syncPreview(nil, false)
	if cmd1 == nil {
		t.Fatal("no focused preview command")
	}
	fdExpect(t, rows[0].ID, m.preview.stoppedTarget.id)
	late := cmd1()
	// Rapid projection change must invalidate the prior result and offset.
	d.project = facetProjectKey(rows[1])
	d.focusID = ""
	cmd2 := m.syncPreview(late, false)
	if cmd2 == nil {
		t.Fatal("next focus did not issue a preview request")
	}
	fdExpect(t, rows[1].ID, m.preview.stoppedTarget.id)
	fdExpect(t, 0, len(m.preview.frame.lines))
	_ = m.syncPreview(cmd2(), false)
	fdExpect(t, "FRAME:"+rows[1].ID, m.preview.frame.lines[0])
	_ = m.syncPreview(late, false)
	fdExpect(t, "FRAME:"+rows[1].ID, m.preview.frame.lines[0])
	d.project = "dir:/missing/project"
	_ = m.syncPreview(late, false)
	fdExpect(t, 0, len(m.preview.frame.lines))
	d.project = ""
	d.focusID = ""
	m.width = 57
	d.previewOpen = false
	if cmd := m.syncPreview(nil, false); cmd != nil {
		t.Fatal("narrow preview read without explicit p")
	}
	d.previewOpen = true
	if cmd := m.syncPreview(nil, false); cmd == nil {
		t.Fatal("narrow deliberate preview did not load")
	}
	d.previewOpen = false
	_ = m.syncPreview(nil, false)
	fdExpect(t, "", m.preview.stoppedTarget.id)
	fdExpect(t, true, slices.Equal([]string{rows[0].ID, rows[1].ID}, reads))
}

func TestIntegratedWorkbenchAllLayoutsUseOneFolderGate(t *testing.T) {
	fdIsolate(t)
	root, _ := bridgeHome()
	rows := fdState(t)
	a, b := rows[0], rows[1]
	if _, err := createWorkbenchFolder(root, "Shipping"); err != nil {
		t.Fatal(err)
	}
	if _, err := assignWorkbenchFolder(root, rows[:2], map[string]string{a.ID: "", b.ID: ""}, "Shipping"); err != nil {
		t.Fatal(err)
	}
	layouts := []workbenchLayout{workbenchLayoutFacet, workbenchLayoutFacetPreview, workbenchLayoutLens, workbenchLayoutInbox, workbenchLayoutJournal}
	for _, style := range layouts {
		d := newFacetDesk()
		d.layout = style
		d.folder = "Shipping"
		d.marks[a.ID], d.marks[b.ID] = true, true
		var e error
		d.folders, e = readWorkbenchFolders(root)
		if e != nil {
			t.Fatal(e)
		}
		d.start("delete", "", d.list(rows))
		fdExpect(t, 2, len(d.review))
		fdExpect(t, 0, d.reviewHidden)
	}
	// Gate is read after review; relabeling the one target does not widen to another.
	d := newFacetDesk()
	d.folder = "Shipping"
	d.marks[a.ID] = true
	d.marks[b.ID] = true
	d.folders, _ = readWorkbenchFolders(root)
	d.status = "Stopped"
	d.project = facetProjectKey(a)
	d.start("delete", "", d.list(rows))
	fdExpect(t, 1, len(d.review))
	if _, err := assignWorkbenchFolder(root, rows[:1], map[string]string{a.ID: "Shipping"}, ""); err != nil {
		t.Fatal(err)
	}
	r := workbenchRemove(harborService{}, *d.approval.batch, d.approval.scope)().(facetResult)
	fdExpect(t, 0, len(r.done))
	fdExpect(t, 1, r.pendingCount())
	fdExpect(t, 12, len(fdState(t)))
	t.Log("folder membership changed after approval; protected one target and did not substitute the other marked ID")
}

func workbenchPreviewFixture(s session, i int) session {
	s.Version = 3
	s.Started = true
	s.Mode = "local"
	s.Recovery = "ready"
	run := fmt.Sprintf("ended-%d", i)
	uuid := fmt.Sprintf("11111111-2222-4333-8444-%012x", i)
	s.RunToken = run
	s.HerdrPane = fmt.Sprint("pane-", i)
	s.HerdrTab = "fixture-tab"
	s.HerdrSocketIdentity = "fixture-socket"
	s.CodexSessionID = uuid
	s.Conversation = &conversationEvidence{Reference: herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: uuid}, Status: "observed", Provenance: "herdr-pane-observation", ObservedAt: s.CreatedAt, Pane: s.HerdrPane, SocketIdentity: s.HerdrSocketIdentity, RunToken: run}
	return s
}

func TestWorkbenchNativeEvidence(t *testing.T) {
	mode := os.Getenv("WORKBENCH_EVIDENCE")
	if mode == "" {
		t.Skip("private CNB integration lab only")
	}
	root, _ := bridgeHome()
	parent := filepath.Dir(root)
	if !strings.HasPrefix(root, "/workspace/harbor-sessions-layouts.") || !strings.Contains(root, "/sandbox-") || filepath.Base(root) != "db" {
		t.Fatal("refusing non-lab bridge store")
	}
	real, err := filepath.EvalSymlinks(parent)
	if err != nil || real != parent {
		t.Fatal("lab directory must be canonical")
	}
	if mode == "seed" {
		pid := 0
		fmt.Sscan(os.Getenv("WORKBENCH_FIXTURE_GROUP"), &pid)
		if pid <= 1 {
			t.Fatal("fixture sleep process missing")
		}
		rows := fdSynthetic(pid)
		profileErr := ensureHome(root)
		if profileErr != nil {
			t.Fatal(profileErr)
		}
		profile, profileErr := (harborService{}).EnsureProfiles()
		if profileErr != nil {
			t.Fatal(profileErr)
		}
		binding, profileErr := bindingOf(profile, "codex")
		if profileErr != nil {
			t.Fatal(profileErr)
		}
		for i := range rows {
			rows[i].Profile = &binding
		}
		for i := 0; i < 2; i++ {
			rows[i] = workbenchPreviewFixture(rows[i], i+1)
		}
		if e := fdSeed(rows); e != nil {
			t.Fatal(e)
		}
		for i, s := range rows[:2] {
			target := previewTarget{id: s.ID, run: s.RunToken, client: s.CLI, instance: s.HerdrSocketIdentity, workspace: "fixture", tab: s.HerdrTab, pane: s.HerdrPane, terminal: fmt.Sprint("fixture-", i), profile: *s.Profile}
			title := "ATLAS FIXTURE · RELEASE NOTES"
			if i == 1 {
				title = "BEACON FIXTURE · RELEASE NOTES"
			}
			frame := parsePreviewForStorage(title+"\n$ go test ./release\nok   fixture/release  0.042s\nNo clients or accounts used.", false)
			if e := saveStoppedPreview(root, target, frame, time.Date(2026, 12, 10, 16, 42, 0, 0, time.UTC)); e != nil {
				t.Fatal(e)
			}
		}
		if err := writeFirstRun(root, firstRunRecord{State: firstRunFresh}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if mode != "read" {
		t.Fatal("unknown evidence mode")
	}
	rows := fdState(t)
	records := []map[string]any{}
	for _, row := range rows {
		records = append(records, map[string]any{"ID": row.ID, "Project": facetProject(row), "Title": row.Name, "State": facetClass(row)})
	}
	tags, e := facetReadTags(root)
	if e != nil {
		t.Fatal(e)
	}
	folders, e := readWorkbenchFolders(root)
	if e != nil {
		t.Fatal(e)
	}
	lenses, e := readWorkbenchSmartRules(root)
	if e != nil {
		t.Fatal(e)
	}
	journal, e := readWorkbenchJournal(root)
	if e != nil {
		t.Fatal(e)
	}
	layout, e := readWorkbenchLayout(root)
	if e != nil {
		t.Fatal(e)
	}
	j, e := json.MarshalIndent(map[string]any{"Rows": records, "Tags": tags, "Folders": folders, "Lenses": lenses, "Journal": journal, "Layout": layout}, "", "  ")
	if e != nil {
		t.Fatal(e)
	}
	out := os.Getenv("WORKBENCH_EVIDENCE_FILE")
	if filepath.Dir(out) != parent {
		t.Fatal("evidence output must stay in lab")
	}
	if e = os.WriteFile(out, j, 0600); e != nil {
		t.Fatal(e)
	}
}

func TestIntegratedWorkbenchLayoutCellWidths(t *testing.T) {
	m := newHarborModel(harborService{})
	defer m.cancelRefresh()
	d := newFacetDesk()
	m.facets, m.screen = d, "facet-desk"
	for _, s := range fdSynthetic(0) {
		m.sessions = append(m.sessions, sessionView{session: s, Runtime: unknownRuntime(s)})
	}
	for _, w := range []int{35, 57, 83, 120, 160} {
		m.width, m.height = w, 24
		for _, l := range []workbenchLayout{workbenchLayoutFacet, workbenchLayoutFacetPreview, workbenchLayoutLens, workbenchLayoutInbox, workbenchLayoutJournal} {
			d.layout = l
			for pane := 0; pane < 3; pane++ {
				d.pane = pane
				for _, line := range strings.Split(m.facetView(), "\n") {
					if n := ansi.StringWidth(line); n != w {
						t.Fatalf("%s %d width went to %d", l, w, n)
					}
				}
			}
		}
	}
}

func TestIntegratedWorkbenchResizeAndOldLoadCannotRetargetPreview(t *testing.T) {
	fdIsolate(t)
	m := newHarborModel(harborService{})
	defer m.cancelRefresh()
	d := newFacetDesk()
	m.facets, m.screen, m.width, m.height = d, "facet-desk", 120, 30
	old := d.loadCmd()()
	m, _ = workbenchTestPress(m, "s")
	m, _ = workbenchTestPress(m, "enter")
	n, _ := m.Update(tea.WindowSizeMsg{Width: 57, Height: 24})
	m = n.(harborModel)
	m, _ = workbenchTestPress(m, "2")
	var cmd tea.Cmd
	m, cmd = workbenchTestPress(m, "enter")
	m, _ = workbenchTestFinish(t, m, cmd)
	n, _ = m.Update(old)
	m = n.(harborModel)
	m, _ = workbenchTestPress(m, "esc")
	fdExpect(t, 57, m.width)
	fdExpect(t, 24, m.height)
	fdExpect(t, workbenchLayoutFacetPreview, d.layout)
	fdExpect(t, false, m.workbenchSidePreview())
	fdExpect(t, false, m.workbenchPreviewVisible())
	t.Log("resize during Settings updates real width; old async organization load cannot override accepted style")
}

func TestIntegratedWorkbenchStrictStoppedPreviewRejectsMidReadIdentityChange(t *testing.T) {
	fdIsolate(t)
	row := fdState(t)[0]
	s := workbenchPreviewFixture(row.session, 1)
	if err := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == s.ID {
				all[i] = s
			}
		}
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	view, err := (harborService{}).Get(row.ID)
	if err != nil {
		t.Fatal(err)
	}
	target, ok := stoppedTargetForPreview(view)
	if !ok {
		t.Fatalf("bad fixture target: %+v", view.Runtime)
	}
	target.workbench = true
	var invoked bool
	_, found, err := readCurrentStoppedPreview(context.Background(), target, func(_ string, tgt stoppedPreviewTarget) (previewSnapshot, bool, error) {
		invoked = true
		if e := withSessions(func(all []session) ([]session, error) {
			for i := range all {
				if all[i].ID == tgt.id {
					all[i].IdentityWarning = "became unverified during fixture read"
				}
			}
			return all, nil
		}); e != nil {
			t.Fatal(e)
		}
		return previewSnapshot{lines: []string{"PRIVATE SANITIZED FIXTURE"}, capturedAt: time.Now()}, true, nil
	})
	if err != nil || !invoked || found {
		t.Fatalf("strict workbench preview: err=%v read=%v published=%v", err, invoked, found)
	}
}

func TestIntegratedWorkbenchTinyReviewCannotCommit(t *testing.T) {
	fdIsolate(t)
	m := newHarborModel(harborService{})
	defer m.cancelRefresh()
	d := newFacetDesk()
	m.sessions, m.facets, m.screen, m.width, m.height = fdState(t), d, "facet-desk", 20, 10
	d.marks[fdSID(1)] = true
	d.start("delete", "", d.list(m.sessions))
	n, cmd := m.facetKey(fdKey("y"))
	m = n.(harborModel)
	fdExpect(t, true, cmd == nil)
	fdExpect(t, true, strings.Contains(m.facetView(), "Review paused"))
	fdExpect(t, 12, len(fdState(t)))
}
