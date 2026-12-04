package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type sessionsContentTestService struct {
	fakeApplicationService
	read func(context.Context, []sessionView, *sessionContentSnapshot) sessionContentSnapshot
}

func (s *sessionsContentTestService) ReadSessionContent(ctx context.Context, views []sessionView, previous *sessionContentSnapshot) sessionContentSnapshot {
	return s.read(ctx, views, previous)
}

type sessionsContentTestGrouper struct{}

func (sessionsContentTestGrouper) Mode() sessionGroupMode { return "project" }
func (sessionsContentTestGrouper) Group(views []sessionView) []sessionGroup {
	return []sessionGroup{{ID: "project", Title: "Project", Sessions: slices.Clone(views)}}
}

func TestSessionsContentSearch(t *testing.T) {
	oldProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = oldProfile })
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	t.Setenv("AGENT_HARBOR_REDUCED_MOTION", "1")
	t.Run("background refresh and selection", testSessionsContentBackground)
	t.Run("archived More target stops matching", testSessionsContentMissingTarget)
	t.Run("grouping and folds", testSessionsContentGrouping)
	t.Run("preview and notice", testSessionsContentPresentation)
	t.Run("snippet offsets and width", func(t *testing.T) {
		entry := sessionContentEntry{display: normalizeSessionDisplayText("very long prefix with readable context \t\x1b[31mＳｔｒａßｅ ＣＪＫ 中文\x1b[0m \n trailing context and more")}
		entry.Text = normalizeSessionSearchText(entry.display)
		for width := 8; width <= 32; width++ {
			text, positions := sessionContentSnippet(entry, "STRASSE 中文", width)
			if !strings.Contains(text, "Straße") || strings.ContainsAny(text, "\x1b\n\t") || ansi.StringWidth(text) > width {
				t.Fatalf("width %d: invalid snippet %q", width, text)
			}
			var matched strings.Builder
			for i, r := range []rune(text) {
				if positions[i] {
					matched.WriteRune(r)
				}
			}
			want := "Straße"
			for _, r := range "中文" {
				if strings.ContainsRune(text, r) {
					want += string(r)
				}
			}
			if matched.String() != want {
				t.Fatalf("width %d: %q highlighted %q, want %q", width, text, matched.String(), want)
			}
		}
		if got, _ := sessionContentSnippet(entry, "absent", 30); got != "" {
			t.Fatalf("snippet without a hit: %q", got)
		}
	})
}

func testSessionsContentMissingTarget(t *testing.T) {
	for _, refresh := range []string{"content", "list"} {
		t.Run(refresh, func(t *testing.T) {
			first := makeTreeSession("first", "Old", "historical_exit", "unknown", "", "", "")
			first.Archived = true
			second := first
			second.ID, second.Name = "second", "Other"
			svc := &fakeApplicationService{Sessions: []sessionView{first, second}}
			m := newHarborModel(svc)
			t.Cleanup(m.cancelRefresh)
			m.sessions = svc.Sessions
			m.archivedView, m.archivedFilter = true, "treasure"
			firstEntry := sessionContentEntry{Text: "treasure", display: "Treasure", binding: sessionContentBindingFor(first)}
			secondEntry := sessionContentEntry{Text: "treasure", display: "Treasure", binding: sessionContentBindingFor(second)}
			m.contentSnapshot = &sessionContentSnapshot{Entries: map[string]sessionContentEntry{first.ID: firstEntry, second.ID: secondEntry}}
			m.focusSessionRowID(first.ID)
			step := func(msg tea.Msg) {
				next, _ := m.Update(msg)
				m = next.(harborModel)
			}
			step(uiKey("."))
			if m.screen != "sessions-more" || m.searchSelectedID() != first.ID {
				t.Fatal("archived More did not open for the first content hit")
			}
			switch refresh {
			case "content":
				firstEntry.Text, firstEntry.display = "Changed", "Changed"
				step(appContentLoaded{snapshot: &sessionContentSnapshot{Entries: map[string]sessionContentEntry{first.ID: firstEntry, second.ID: secondEntry}}})
			case "list":
				first.CodexSessionID = contentTestConversation
				step(appLoaded{sessions: []sessionView{first, second}, generation: m.listGeneration})
			}
			if !m.selectionMissing || m.screen != "sessions" || m.uiFocus != "list" || !m.archivedView ||
				m.hasVisibleRowID(first.ID) || !m.hasVisibleRowID(second.ID) || !strings.Contains(m.notice, "select a target") {
				t.Fatalf("archived More did not drop its action target and return to the list: screen=%q missing=%v notice=%q", m.screen, m.selectionMissing, m.notice)
			}
			for _, key := range []string{"enter", "u", "x"} {
				step(uiKey(key))
				if _, ok := m.selected(); ok || m.screen != "sessions" || m.servicePending {
					t.Fatalf("%q acted on the other archived session", key)
				}
			}
			step(appContentLoaded{snapshot: m.contentSnapshot})
			if !m.selectionMissing {
				t.Fatal("another background refresh unblocked the action target")
			}
			step(uiKey("down"))
			if row, ok := m.selected(); !ok || row.ID != second.ID {
				t.Fatal("explicit cursor movement did not select the remaining hit")
			}
		})
	}
}

func testSessionsContentBackground(t *testing.T) {
	h, _ := profileFixture(t)
	body, home := contentTestCodex(t, h, "Search")
	body.Name, body.Runtime.Presence, body.Runtime.Activity = "Worker", "observed", "idle"
	archived := body
	archived.ID, archived.Name, archived.CodexSessionID, archived.Archived = "archive", "Past", contentTestOther, true
	rebound := body
	rebound.ID, rebound.Name = "rebound", "Rebound"
	metadata := sessionView{session: session{ID: "meta", Name: "Needle"}, Runtime: runtimeObservation{Presence: "not_started"}}
	history := filepath.Join(home.Home, "history.jsonl")
	historyLine := func(id, value string) string { return fmt.Sprintf("{\"session_id\":%q,\"text\":%q}\n", id, value) }
	contentTestWrite(t, history, historyLine(body.CodexSessionID, "First Needle in Mixed Case")+historyLine(archived.CodexSessionID, "Archived Memory"))

	service := &sessionsContentTestService{}
	service.Sessions = []sessionView{body, metadata, archived, rebound}
	started := make(chan struct{})
	release := make(chan struct{})
	first := true
	var previous *sessionContentSnapshot
	service.read = func(ctx context.Context, views []sessionView, prior *sessionContentSnapshot) sessionContentSnapshot {
		previous = prior
		if first {
			first = false
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return h.ReadSessionContent(ctx, views, prior)
	}
	m := newHarborModel(service)
	t.Cleanup(m.cancelRefresh)
	// Keep timer messages under test control. The real list dispatch still runs.
	m.pollScheduled = true
	step := func(event tea.Msg) tea.Cmd {
		next, cmd := m.Update(event)
		m = next.(harborModel)
		return cmd
	}
	firstLoad := step(m.Init()())
	if firstLoad == nil || !m.contentLoading || m.contentSnapshot != nil ||
		!strings.Contains(m.View().Content, "Worker") || strings.Contains(m.View().Content, "Searching conversation content") {
		t.Fatal("expected usable first list and silent background dispatch")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- firstLoad() }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("background command did not start")
	}
	step(uiKey("/"))
	if cmd := step(uiKey("Archived Memory")); cmd == nil || !strings.Contains(m.View().Content, "Searching conversation content…") ||
		m.contentSpinner.started || m.contentSpinner.model.ID() == 0 {
		t.Fatal("zero hits did not schedule a delayed spinner")
	}
	id := m.contentSpinner.model.ID()
	step(uiSpinnerTick{ID: id})
	if !m.contentSpinner.started || !strings.Contains(m.View().Content, m.contentSpinner.label("Searching conversation content…")) {
		t.Fatal("spinner tick was not routed to the search empty state")
	}
	step(uiKey("esc"))
	step(uiKey("Needle"))
	if m.searchSelectedID() != metadata.ID || m.contentSpinner.model.ID() != 0 {
		t.Fatal("metadata hit should suppress the loading state")
	}
	step(uiKey("enter"))
	// A normal poll advances listGeneration while the first content read is blocked.
	tickBatch := step(appRefreshTick{})()
	poll := tickBatch.(tea.BatchMsg)[0]
	service.Sessions = slices.Clone(service.Sessions)
	service.Sessions[3].CodexSessionID = contentTestOther
	if cmd := step(poll()); cmd != nil || !m.contentQueued || m.listGeneration != 1 {
		t.Fatal("poll started a second content reader or failed to queue its update")
	}

	close(release)
	var result tea.Msg
	select {
	case result = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("background reader did not finish")
	}
	queued := step(result)
	if queued == nil || m.contentSnapshot == nil || m.searchSelectedID() != metadata.ID ||
		m.visibleRows()[0].View.ID != body.ID || m.contentSpinner.model.ID() != 0 {
		t.Fatal("late snapshot should add the Active hit without moving selection")
	}
	snapshot := m.contentSnapshot
	if snapshot.Entries[body.ID].display != "First Needle in Mixed Case" ||
		snapshot.Entries[archived.ID].display != "Archived Memory" ||
		snapshot.Entries[rebound.ID].display != "" {
		t.Fatal("warmup missed archived history, lost case, or accepted an outdated binding")
	}
	contentTestWrite(t, history, historyLine(body.CodexSessionID, "Updated Needle")+historyLine(archived.CodexSessionID, "Archived Memory"))
	step(queued())
	if previous != snapshot || m.contentSnapshot.Entries[body.ID].display != "Updated Needle" || m.contentSnapshot.Entries[rebound.ID].display != "Archived Memory" {
		t.Fatal("queued refresh did not reuse and update the previous snapshot")
	}
	refresh := step(uiKey("r"))
	content := step(refresh())
	if content == nil || m.listGeneration != 2 || !m.contentLoading {
		t.Fatal("manual refresh did not schedule content")
	}
	m.cancelRefresh()
	if got := content(); got != nil {
		t.Fatal("content result survived closing its refresh context")
	}
}

func testSessionsContentGrouping(t *testing.T) {
	root := makeTreeSession("root", "Parent", "historical_exit", "unknown", "", "", "")
	body := makeTreeSession("body", "Worker", "historical_exit", "unknown", "root", "root", "", func(v *sessionView) { v.Pinned = true })
	meta := makeTreeSession("meta", "Reviewer", "historical_exit", "unknown", "root", "root", "Needle")
	active := makeTreeSession("active", "Running", "observed", "idle", "", "", "Needle")
	arch := makeTreeSession("arch", "Old reviewer", "historical_exit", "unknown", "", "", "Needle", func(v *sessionView) { v.Archived = true })
	archBody := makeTreeSession("arch-body", "Old worker", "historical_exit", "unknown", "", "", "", func(v *sessionView) { v.Archived, v.Pinned = true, true })
	ext := makeTreeSession("ext", "External tool", "observed", "idle", "", "", "Needle", func(v *sessionView) { v.External = true })
	m := newHarborModel(&fakeApplicationService{})
	t.Cleanup(m.cancelRefresh)
	m.width, m.height = 140, 34
	m.sessions = []sessionView{root, body, meta, active, arch, archBody, ext}
	m.nodeCollapsed = map[string]bool{root.ID: true}
	m.contentSnapshot = &sessionContentSnapshot{Entries: map[string]sessionContentEntry{
		body.ID: {Text: "needle", display: "Needle"}, archBody.ID: {Text: "needle", display: "Needle"},
	}}
	step := func(key string) {
		next, _ := m.Update(uiKey(key))
		m = next.(harborModel)
	}

	if m.hasVisibleRowID(body.ID) {
		t.Fatal("child visible before searching")
	}
	step("/")
	step("Needle")
	groups := m.sessionDisplayGroups()
	if len(groups) != 3 || groups[0].ID != "active" || groups[1].ID != "stopped" || groups[2].ID != "external" {
		t.Fatal("search changed the standard groups")
	}
	tree := groups[1].Rows
	if len(tree) != 3 || tree[0].View.ID != root.ID || tree[0].Search.Kind != sessionSearchAncestor ||
		tree[0].Tree.Collapsed || tree[1].View.ID != meta.ID || tree[1].Search.Kind != sessionSearchMetadata ||
		tree[2].View.ID != body.ID || tree[2].Search.Kind != sessionSearchContent ||
		groups[2].Rows[0].Search.Kind != sessionSearchMetadata {
		t.Fatalf("unexpected tree hit order or kind: %+v", tree)
	}
	if frame := ansi.Strip(m.View().Content); strings.Count(frame, " · content") != 1 {
		t.Fatalf("content marker must belong only to the direct history hit:\n%s", frame)
	}
	m.focusSessionRowID(body.ID)
	step("esc")
	if !m.nodeCollapsed[root.ID] || m.hasVisibleRowID(body.ID) || m.searchSelectedID() != root.ID {
		t.Fatal("clearing search did not restore the parent fold")
	}
	step("Needle")
	m.flatSessions = true
	groups = m.sessionDisplayGroups()
	if len(groups) != 3 || groups[1].Rows[0].View.ID != meta.ID || groups[1].Rows[1].View.ID != body.ID || m.hasVisibleRowID(root.ID) {
		t.Fatal("flat search lost match ordering or retained ancestor context")
	}
	m.grouper = sessionsContentTestGrouper{}
	groups = m.sessionDisplayGroups()
	if len(groups) != 1 || groups[0].ID != "project" || len(groups[0].Rows) != 4 ||
		groups[0].Rows[len(groups[0].Rows)-1].View.ID != body.ID || !m.hasVisibleRowID(meta.ID) {
		t.Fatal("custom grouping lost Role metadata, body hits, or group order")
	}
	step("enter")
	step("g")
	if !m.archivedView || !strings.Contains(ansi.Strip(m.View().Content), "Search archived sessions or content") {
		t.Fatal("missing archived search placeholder")
	}
	step("/")
	step("Needle")
	groups = m.sessionDisplayGroups()
	if len(groups) != 1 || groups[0].ID != "archived" || len(groups[0].Rows) != 2 ||
		groups[0].Rows[0].View.ID != arch.ID || groups[0].Rows[1].View.ID != archBody.ID || m.searchSelectedID() != arch.ID {
		t.Fatal("archived search did not rank Role ahead of the pinned content hit")
	}
}

func testSessionsContentPresentation(t *testing.T) {
	oldColor := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = oldColor })
	if val, ok := os.LookupEnv("NO_COLOR"); ok {
		t.Setenv("NO_COLOR", val)
		os.Unsetenv("NO_COLOR")
	}
	open := previewFixture("window")
	open.Name = "Work"
	open.Started = false
	other := makeTreeSession("other", "Work", "not_started", "", "", "", "")
	other.WorkingDirectory = "/fixture/other"
	m := newHarborModel(&fakeApplicationService{})
	t.Cleanup(m.cancelRefresh)
	m.sessions = []sessionView{open, other}
	m.width, m.height = 100, 30
	m.contentSnapshot = &sessionContentSnapshot{Entries: map[string]sessionContentEntry{
		open.ID:  {Text: "first needle " + strings.Repeat("context intermixed ", 10) + "second", display: "First Needle " + strings.Repeat("Context Intermixed ", 10) + "Second"},
		other.ID: {Text: "another needle", display: "Another Needle"},
	}}
	if !strings.Contains(ansi.Strip(m.View().Content), "Search sessions, projects or content") {
		t.Fatal("missing main search placeholder")
	}
	m.filter = "needle"
	m.preview.target, _ = targetForPreview(open)
	m.preview.frame.lines = make([]string, 40)
	for i := range m.preview.frame.lines {
		m.preview.frame.lines[i] = fmt.Sprintf("terminal-row-%d", i)
	}
	g := m.sessionGeometry()
	row, _ := m.selectedRow()
	plainHeader := m.previewHeader(open, g.right)
	frame := m.previewPane(row, g)
	snippetIndex := len(plainHeader)
	highlight := "\x1b[1;38;2;" + brandRGB() + "m"
	palettePrefix := paint(fg("value"), "First ")
	palettePrefix = strings.TrimSuffix(palettePrefix, "\x1b[0m")
	palettePrefix = strings.TrimSuffix(palettePrefix, "\x1b[m")
	if len(frame) != g.body || !strings.HasPrefix(ansi.Strip(frame[snippetIndex]), "⌕ First Needle ") ||
		!strings.Contains(frame[snippetIndex], palettePrefix+highlight+"Needle") ||
		!strings.HasPrefix(ansi.Strip(frame[snippetIndex+1]), "───") ||
		!strings.Contains(frame[len(frame)-1], "terminal-row-39") {
		t.Fatalf("unexpected preview dimensions or styles: lines=%d/%d header=%q style=%v divider=%q last=%q", len(frame), g.body, ansi.Strip(frame[snippetIndex]), strings.Contains(frame[snippetIndex], palettePrefix+highlight+"Needle"), ansi.Strip(frame[snippetIndex+1]), ansi.Strip(frame[len(frame)-1]))
	}
	if limit := m.previewScrollLimit(row, g); limit != 40-(g.body-len(plainHeader)-2) {
		t.Fatalf("preview scrolling reserves the wrong number of rows: %d", limit)
	}
	wide := ansi.Strip(m.View().Content)
	if !strings.Contains(wide, "Work · project · content") || strings.Count(wide, "First Needle") != 1 {
		t.Fatalf("content marker or preview missing in wide layout:\n%s", wide)
	}
	entries, _, _ := m.sessionListPlan(g)
	badged := entries[1]
	badged.view.DiscoveryWarning = "offline"
	narrowLine := ansi.Strip(m.renderSessionPrimaryLine(badged, uiRowStyle{}, 24, false, " · project"))
	if strings.Contains(narrowLine, " · content") || !strings.Contains(narrowLine, "[Offline]") {
		t.Fatalf("content marker used the warning's space: %q", narrowLine)
	}
	// Arm the one-shot mouse cache to exercise the key even without Update invalidating it.
	m.hitCache.armMotionPreview()
	m.filter = "second"
	if view := ansi.Strip(m.View().Content); strings.Contains(view, "First Needle") || !strings.Contains(view, "Second") {
		t.Fatalf("query reused old preview lines:\n%s", view)
	}
	m.hitCache.armMotionPreview()
	m.contentSnapshot = &sessionContentSnapshot{Entries: map[string]sessionContentEntry{
		open.ID: {Text: "second revised", display: "Second Revised"},
	}}
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Second Revised") || strings.Contains(view, "Intermixed") {
		t.Fatalf("snapshot reused old preview lines:\n%s", view)
	}
	m.hitCache.armMotionPreview()
	m.filter = ""
	if strings.Contains(ansi.Strip(m.View().Content), "Second Revised") {
		t.Fatal("clearing query retained a cached snippet")
	}

	m.width, m.filter = 70, "second"
	g = m.sessionGeometry()
	notice := func() string {
		geometry := m.sessionGeometry()
		return m.sessionsLayout().Lines[geometry.top+geometry.body]
	}
	if line := notice(); !strings.Contains(ansi.Strip(line), "⌕ Second Revised") || !strings.Contains(line, highlight+"S") ||
		!strings.Contains(ansi.Strip(m.View().Content), "Work · content") {
		t.Fatal("narrow view should show the notice and a marker when the name fits")
	}
	entries, _, _ = m.sessionListPlan(g)
	if entries[1].height != 2 {
		t.Fatal("narrow list row changed height")
	}
	narrowHits := m.sessionsLayout().Hits
	m.contentSnapshot = &sessionContentSnapshot{Entries: map[string]sessionContentEntry{
		open.ID: m.contentSnapshot.Entries[open.ID], other.ID: {Text: "another second", display: "Another Second"},
	}}
	m.focusSessionRowID(other.ID)
	if line := ansi.Strip(notice()); strings.Contains(line, "Revised") || !strings.Contains(line, "Another Second") {
		t.Fatalf("narrow notice did not follow the cursor: %q", line)
	}
	m.focusSessionRowID(open.ID)
	m.contentSnapshot = &sessionContentSnapshot{Entries: map[string]sessionContentEntry{
		open.ID: m.contentSnapshot.Entries[open.ID],
	}}
	m.notice = "Action notice"
	if line := ansi.Strip(notice()); line != m.notice {
		t.Fatalf("notice was overwritten: %q", line)
	}
	m.notice, m.discoveryNotice = "", "Discovery notice"
	if line := ansi.Strip(notice()); line != m.discoveryNotice {
		t.Fatalf("discovery warning was overwritten: %q", line)
	}
	m.discoveryNotice, m.selectionMissing = "", true
	if line := ansi.Strip(notice()); !strings.Contains(line, "Selected target changed") {
		t.Fatalf("missing-selection warning was overwritten: %q", line)
	}
	m.selectionMissing, m.sessions[0].Reason = false, "Session attention"
	if line := ansi.Strip(notice()); line != "Session attention" {
		t.Fatalf("session attention was overwritten: %q", line)
	}
	m.sessions[0].Reason = ""
	if !slices.Equal(narrowHits, m.sessionsLayout().Hits) {
		t.Fatal("history notice changed list or footer hit regions")
	}

	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	row, _ = m.selectedRow()
	if line := m.sessionContentLine(row, 60); line != "/ Second Revised" {
		t.Fatalf("snippet emitted styling under NO_COLOR: %q", line)
	}
	lipgloss.Writer.Profile = colorprofile.Ascii
	m.invalidateHitCache()
	if view := m.View().Content; strings.Contains(view, "\x1b") || !strings.Contains(view, "/ Second Revised") || strings.Contains(view, "⌕") {
		t.Fatalf("narrow ASCII/no-color rendering:\n%s", view)
	}
	m.width = 90
	if m.sessionGeometry().split || !strings.Contains(ansi.Strip(notice()), "/ Second Revised") {
		t.Fatal("single-column fallback lost the snippet at the original boundary")
	}
	m.width = 92
	if view := m.View().Content; strings.Contains(view, "\x1b") || !strings.Contains(view, "/ Second Revised") ||
		!strings.Contains(view, "Work . content") || !strings.Contains(view, "---") {
		t.Fatalf("wide ASCII/no-color rendering at the split boundary:\n%s", view)
	}
}

func TestSessionsContentSearchMixedQueryCentersHistoryTerm(t *testing.T) {
	m := newHarborModel(&fakeApplicationService{})
	t.Cleanup(m.cancelRefresh)
	m.filter = "deploy 阻塞"
	view := sessionView{session: session{ID: "fixture", Name: "Deploy"}}
	display := normalizeSessionDisplayText("Deploy intro " + strings.Repeat("unrelated ", 10) + " 阻塞 after Deploy")
	entry := sessionContentEntry{Text: normalizeSessionSearchText(display), display: display}
	m.sessions = []sessionView{view}
	m.contentSnapshot = &sessionContentSnapshot{Entries: map[string]sessionContentEntry{view.ID: entry}}
	row, ok := m.selectedRow()
	if !ok || row.Search.Kind != sessionSearchContent {
		t.Fatal("mixed query did not produce a content hit")
	}
	line := ansi.Strip(m.sessionContentLine(row, 34))
	if !strings.Contains(line, "阻塞 after Deploy") || strings.Contains(line, "intro") || ansi.StringWidth(line) > 34 {
		t.Fatalf("mixed query did not anchor at the body-only term: %q", line)
	}
	text, positions := sessionContentSnippet(entry, m.filter, 32, "阻塞")
	var highlighted strings.Builder
	for index, r := range []rune(text) {
		if positions[index] {
			highlighted.WriteRune(r)
		}
	}
	if highlighted.String() != "阻塞Deploy" {
		t.Fatalf("expected both visible terms highlighted, got %q in %q", highlighted.String(), text)
	}
}
