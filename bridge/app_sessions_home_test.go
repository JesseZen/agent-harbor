package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func sessionsHomeFixture(t *testing.T, w, height int) harborModel {
	t.Helper()
	m := newHarborModel(appService)
	t.Cleanup(m.cancelRefresh)
	m.enableSessionsHome()
	m.home.loaded, m.home.prefsReady, m.facets.loading = true, true, false
	m.width, m.height = w, height
	m.sessions = fBatchRows(8)
	for i := range m.sessions {
		m.sessions[i].WorkingDirectory = "/fixture/Atlas"
		if i%2 == 1 {
			m.sessions[i].WorkingDirectory = "/fixture/Beacon"
		}
	}
	m.sessions[0].Name, m.sessions[1].Name = "Release notes", "Release notes"
	m.focusSessionRowID(m.sessions[0].ID)
	m.syncHomeFocus()
	return m
}

func homeTestKey(m harborModel, s string) harborModel {
	switch s {
	case "up", "down", "left", "right", "enter", "esc", "space", "ctrl+r":
		return finderUpdate(m, uiKey(s))
	}
	return finderUpdate(m, fdKey(s))
}

func TestSessionsHomeComposesComponentsWithoutChangingRoster(t *testing.T) {
	m := sessionsHomeFixture(t, 132, 32)
	s, _ := m.selected()
	want := s.ID
	before := ansi.Strip(m.View().Content)
	if !strings.Contains(before, "1 Lenses") || !strings.Contains(before, "3 Session context") || !strings.Contains(before, "Search sessions, projects or content") {
		t.Fatal(before)
	}
	m.home.prefs.Left, m.home.prefs.Right, m.home.prefs.Search = homeHidden, homeCollapsed, false
	m.home.prefs.Panel = homePanelJournal
	m.invalidateHitCache()
	after := ansi.Strip(m.View().Content)
	if strings.Contains(after, "Search sessions, projects or content") || strings.Contains(after, "1 Lenses") {
		t.Fatal(after)
	}
	for _, key := range []string{"1", "3", "p", "F", "B", "/", "l", "f", "w", "T"} {
		o := homeTestKey(m, key)
		if !o.onSessionsHome() {
			t.Fatalf("%s changed route to %s", key, o.screen)
		}
		if key == "T" && (o.home.tagBar == nil || o.homeBlocking()) {
			t.Fatal("Tags must open inline, not as a drawer")
		}
		if key != "/" && key != "T" && !o.homeBlocking() {
			t.Fatalf("%s was not available with components hidden", key)
		}
		o = homeTestKey(o, "esc")
		if s, ok := o.selected(); !ok || s.ID != want {
			t.Fatalf("%s retargeted %s to %+v", key, want, s)
		}
		m = o
	}
	m.home.prefs.Left, m.home.prefs.Right = homeExpanded, homeExpanded
	m.home.prefs.LeftPanel, m.home.prefs.Panel = homeRightPreview, homePanelFacets
	m.invalidateHitCache()
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "1 Read-only preview") || !strings.Contains(out, "3 Lenses") {
		t.Fatal(out)
	}
}

func TestSessionsHomePaneAndSearchDoNotDispatchRecordActions(t *testing.T) {
	m := sessionsHomeFixture(t, 120, 30)
	m = homeTestKey(m, "1")
	for _, key := range []string{"x", "s", "P", "A", "e", "i", "O", "d"} {
		m = homeTestKey(m, key)
		if m.screen != "sessions" || m.facets.review != nil || m.servicePending {
			t.Fatalf("side panel dispatched %s → %s", key, m.screen)
		}
	}
	m = homeTestKey(m, "esc")
	m = homeTestKey(m, "b")
	m = homeTestKey(m, "space")
	m = homeTestKey(m, "p")
	m = homeTestKey(m, "x")
	if m.home.peek != "preview" || m.facets.review != nil {
		t.Fatal("preview incorrectly staged batch review")
	}
	m = homeTestKey(m, "esc")
	m = homeTestKey(m, "b")
	m.home.prefs.Search = false
	m = homeTestKey(m, "/")
	m = homeTestKey(m, "x")
	if m.searchFocus != "sessions" || m.searchQuery() != "x" || m.facets.review != nil {
		t.Fatal("search keystroke ran a command", m.searchFocus, m.searchQuery())
	}
}

func TestSessionsHomeOneProjectionProtectsDuplicateAndHiddenSelection(t *testing.T) {
	m := sessionsHomeFixture(t, 120, 30)
	first, second := m.sessions[0].ID, m.sessions[1].ID
	m = homeTestKey(m, "b")
	m.facets.marks[first], m.facets.marks[second] = true, true
	m.homeApplyOpt(facetOpt{kind: "project", value: facetProjectKey(m.sessions[0]), display: "Atlas"})
	m = homeTestKey(m, "x")
	if got := m.facets.review; len(got) != 1 || got[0].ID != first || m.facets.reviewHidden != 1 {
		t.Fatalf("review %v; hidden=%d", got, m.facets.reviewHidden)
	}
	m.setSearchQuery("nomatchquery123")
	m = homeTestKey(m, "y")
	if m.facets.review != nil || m.facets.busy || !strings.Contains(m.facets.note, "left this Sessions view") || !m.facets.marks[second] {
		t.Fatal("stale review not refused", m.facets.note)
	}
	m.setSearchQuery("")
	m = homeTestKey(m, "b")
	m.focusSessionRowID(first)
	m = homeTestKey(m, "x")
	if m.screen != "confirm" || m.reviewed.ID != first || m.action != "remove" {
		t.Fatalf("native single remove retargeted: screen=%s id=%s action=%s", m.screen, m.reviewed.ID, m.action)
	}
}

func TestSessionsHomeSearchBackedLensAndArchivePreserveScope(t *testing.T) {
	m := sessionsHomeFixture(t, 120, 30)
	m.setSearchQuery("Release")
	scope := m.workbenchSavedRuleScope()
	if scope.Search != "Release" {
		t.Fatal(scope)
	}
	m.setSearchQuery("")
	m.facets.rules = []workbenchSmartRule{{Name: "Release", Search: "Release"}}
	m = homeTestKey(m, "l")
	m = homeTestKey(m, "enter")
	if m.searchQuery() != "Release" || m.facets.activeRule != "Release" {
		t.Fatal(m.searchQuery(), m.facets.activeRule)
	}
	m.homeApplyOpt(facetOpt{kind: "status", value: "Archived"})
	if !m.archivedView {
		t.Fatal("archive facet did not enter archive scope")
	}
	m = homeTestKey(m, "esc")
	if m.archivedView || m.facets.status == "Archived" {
		t.Fatal("archive filter trapped the native roster")
	}
}

func TestSessionsHomeLayoutBoundedGeometry(t *testing.T) {
	for w := 18; w <= 160; w++ {
		for h := 8; h < 39; h++ {
			for _, l := range []sessionsHomeVisibility{homeExpanded, homeCollapsed, homeHidden} {
				for _, r := range []sessionsHomeVisibility{homeExpanded, homeCollapsed, homeHidden} {
					p := defaultSessionsHomePreferences()
					p.Left, p.Right = l, r
					for _, leftContent := range []sessionsHomeComponent{homePanelFacets, homeRightPreview} {
						p.LeftPanel = leftContent
						g := homeSessionColumns(w, h, p)
						sum := g.left + g.rail + g.right
						if g.rail != 0 {
							sum += homePaneGap
						}
						if g.right != 0 {
							sum += homePaneGap
						}
						if sum != w || g.left < min(w, 34) || l == homeHidden && g.rail != 0 || r == homeHidden && g.right != 0 || w < 76 && (g.rail != 0 || g.right != 0) {
							t.Fatalf("%d×%d (%s/%s) %+v sum=%d", w, h, l, r, g, sum)
						}
					}
				}
			}
		}
	}
}

func TestSessionsHomePreferencesRoundTripAndSafeDefaults(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bridge")
	defaults := defaultSessionsHomePreferences()
	if got, err := readSessionsHomePreferences(root); got != defaults || err != nil {
		t.Fatalf("empty: %+v %v", got, err)
	}
	override := defaults
	override.Left, override.Right, override.Search = homeCollapsed, homeHidden, false
	override.LeftPanel, override.Panel = homeRightPreview, homePanelFolders
	if err := writeSessionsHomePreferences(root, override); err != nil {
		t.Fatal(err)
	}
	if got, err := readSessionsHomePreferences(root); got != override || err != nil {
		t.Fatalf("reopen: %+v %v", got, err)
	}
	path := filepath.Join(root, sessionsHomeFile)
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := readSessionsHomePreferences(root); got != defaults || err == nil {
		t.Fatalf("corrupt: %+v %v", got, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "{}" {
		t.Fatalf("load rewrote corrupt bytes: %q", b)
	}
}

func TestSessionsHomeHiddenPreviewDoesNotStartBeforePreferenceAndReadFocus(t *testing.T) {
	m := sessionsHomeFixture(t, 120, 30)
	m.facets.layout = workbenchLayoutFacetPreview
	m.home.prefsReady = false
	m.preview = previewState{target: previewTarget{id: "stale"}}
	m.syncPreview(nil, true)
	if m.preview.target.id != "" || m.preview.stoppedTarget.id != "" {
		t.Fatal("preview survived unready preferences")
	}
	m.home.prefsReady = true
	m.home.prefs.Right = homeHidden
	n := homeTestKey(m, "p")
	if n.home.peek != "preview" || n.preview.generation < m.preview.generation {
		t.Fatal("preview peek is missing or generation regressed")
	}
	n = finderUpdate(n, tea.WindowSizeMsg{Width: 57, Height: 24})
	if n.home.peek != "preview" || n.home.prefs.Right != homeHidden {
		t.Fatal("resize retargeted or changed prefs")
	}
}

func TestSessionsHomeFinderHitsUseRenderedRecordIDWhenColumnsChange(t *testing.T) {
	m := sessionsHomeFixture(t, 132, 33)
	m.homeToggleBatch()
	for _, w := range []int{132, 94, 57} {
		m.width = w
		for _, left := range []sessionsHomeVisibility{homeExpanded, homeCollapsed, homeHidden} {
			for _, right := range []sessionsHomeVisibility{homeExpanded, homeCollapsed, homeHidden} {
				m.home.prefs.Left, m.home.prefs.Right = left, right
				m.invalidateHitCache()
				page := m.renderedPage()
				rows := m.homeVisibleRecords()
				found := 0
				for _, hit := range page.Hits {
					const prefix = "home-check:"
					if !strings.HasPrefix(hit.ID, prefix) {
						continue
					}
					target := m.facetRowTarget(rows, hit.X+1, hit.Y)
					id := strings.TrimPrefix(hit.ID, prefix)
					if target.at < 0 || !target.checkbox || rows[target.at].ID != id {
						t.Fatalf("%d (%s,%s) checkbox %+v → %+v", w, left, right, hit, target)
					}
					found++
				}
				if found < 2 {
					t.Fatalf("%d (%s,%s) only %d visible checkboxes", w, left, right, found)
				}
			}
		}
	}
}

func TestSessionsHomeSearchOnlyAncestorsAreNotBatchTargets(t *testing.T) {
	m := sessionsHomeFixture(t, 120, 30)
	parent, child := m.sessions[0], m.sessions[1]
	groups := []sessionDisplayGroup{{ID: "fixture", Rows: []sessionRow{
		{Kind: sessionRowItem, View: parent, Search: sessionSearchHit{Kind: sessionSearchAncestor}},
		{Kind: sessionRowItem, View: child, Search: sessionSearchHit{Kind: sessionSearchContent}},
	}}}
	m.sessionFrameGroups = &groups
	got := m.homeVisibleRecords()
	if len(got) != 1 || got[0].ID != child.ID {
		t.Fatal("context-only ancestor entered native batch projection")
	}
}
