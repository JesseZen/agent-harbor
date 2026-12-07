package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func TestSessionHierarchyRoleValidationAndParentResolution(t *testing.T) {
	// Role normalization and validation.
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{"  audit ", "audit", true},
		{"@api", "api", true},
		{"sub-worker_1", "sub-worker_1", true},
		{"@", "", false},
		{"bad role", "", false},
		{"bad\trole", "", false},
		{"12345678901234567", "", false},
	} {
		got, err := normalizeSessionRole(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Fatalf("normalizeSessionRole(%q) = (%q, %v), want (%q, ok=%v)", tc.in, got, err, tc.want, tc.ok)
		}
	}

	fixture, err := os.MkdirTemp("/tmp", "ah-ht-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(fixture) })
	root, err := filepath.EvalSymlinks(fixture)
	if err != nil {
		t.Fatal(err)
	}
	bridgeDir := filepath.Join(root, "b")
	projectDir := filepath.Join(root, "p")
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", bridgeDir)
	t.Setenv("AGENT_HARBOR_SESSION_ID", "")
	t.Setenv("AGENT_HARBOR_BRIDGE_SESSION", "")
	t.Setenv("HERDR_PANE_ID", "")
	t.Setenv("HERDR_SOCKET_PATH", "")

	// 1. Standalone top-level root A.
	a, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Name: "支付模块重构", Connection: "local", Client: "codex",
		InheritParent: true,
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.ParentID != "" || a.RootID != "" || a.Role != "" {
		t.Fatalf("unexpected root metadata: %+v", a)
	}

	// 2. Child B auto-inherits A from AGENT_HARBOR_SESSION_ID and normalizes @audit role.
	t.Setenv("AGENT_HARBOR_SESSION_ID", a.ID)
	b, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Name: "安全审查", Connection: "local", Client: "codex",
		Role: "@audit", InheritParent: true,
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.ParentID != a.ID || b.RootID != a.ID || b.Role != "audit" {
		t.Fatalf("child B metadata mismatch: parent=%q root=%q role=%q", b.ParentID, b.RootID, b.Role)
	}

	// 3. Grandchild C auto-inherits B and keeps RootID == A.
	t.Setenv("AGENT_HARBOR_SESSION_ID", b.ID)
	c, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Name: "拉取日志", Connection: "local", Client: "codex",
		Role: "log", InheritParent: true,
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.ParentID != b.ID || c.RootID != a.ID || c.Role != "log" {
		t.Fatalf("grandchild C metadata mismatch: parent=%q root=%q role=%q", c.ParentID, c.RootID, c.Role)
	}

	// 4. --standalone ignores AGENT_HARBOR_SESSION_ID.
	solo, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Name: "独立会话", Connection: "local", Client: "codex",
		Standalone: true, InheritParent: true,
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if solo.ParentID != "" || solo.RootID != "" {
		t.Fatalf("standalone inherited parent: %+v", solo)
	}

	// 5. TUI popup creation (InheritParent: false) ignores AGENT_HARBOR_SESSION_ID.
	popup, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Name: "弹窗新建", Connection: "local", Client: "codex",
		InheritParent: false,
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if popup.ParentID != "" || popup.RootID != "" {
		t.Fatalf("popup creation inherited parent: %+v", popup)
	}

	// 6. --parent + --standalone rejected; unknown parent rejected.
	if _, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Connection: "local", Client: "codex",
		ParentID: a.ID, Standalone: true,
	}, "", nil); err == nil {
		t.Fatal("expected error combining --parent and --standalone")
	}
	if _, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Connection: "local", Client: "codex",
		ParentID: "deadbeefdeadbeefdeadbeefdeadbeef",
	}, "", nil); err == nil {
		t.Fatal("expected error for missing explicit parent")
	}

	// 7. Old pane fallback: only matches active managed run with matching socket identity, never stopped session.
	sockDir := filepath.Join(bridgeDir, "herdr", "run")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "herdr.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sockID := socketIdentity(sockPath)
	if sockID == "" {
		t.Fatal("expected valid socketIdentity for unix socket")
	}
	t.Setenv("AGENT_HARBOR_SESSION_ID", "")
	t.Setenv("AGENT_HARBOR_BRIDGE_SESSION", "")
	t.Setenv("HERDR_PANE_ID", "w1:p99")
	t.Setenv("HERDR_SOCKET_PATH", sockPath)

	// Mark A as launch-pending (holding session launch lock as in cross-pane resume) with ProcessGroup=0:
	// must NOT be inherited in old pane.
	now := time.Now().UTC()
	if err := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == a.ID {
				all[i].HerdrPane = "w1:p99"
				all[i].HerdrSocket = sockPath
				all[i].HerdrSocketIdentity = sockID
				all[i].RunToken = "run-old"
				all[i].ProcessGroup = 0
				all[i].Started = true
				all[i].LastStartedAt = &now
			}
		}
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	launchLock, err := lockSession(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	aRec, err := getSession(a.ID)
	if err != nil {
		launchLock.Close()
		t.Fatal(err)
	}
	if !sessionLaunchPending(aRec) {
		launchLock.Close()
		t.Fatal("expected sessionLaunchPending(a) to be true while launch lock is held")
	}
	fromStoppedPane, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Name: "停机或跨窗格恢复旧窗格新建", Connection: "local", Client: "codex",
		InheritParent: true,
	}, "", nil)
	launchLock.Close()
	if err != nil {
		t.Fatal(err)
	}
	if fromStoppedPane.ParentID != "" {
		t.Fatalf("stopped or cross-pane-resuming session in old pane must not be inherited: %+v", fromStoppedPane)
	}

	// Mark A as actively running in w1:p99: MUST be inherited.
	if err := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == a.ID {
				all[i].ProcessGroup = syscall.Getpgrp()
			}
		}
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	fromLivePane, err := createSessionIntent(sessionDraft{
		Directory: projectDir, Name: "活跃旧窗格兜底", Connection: "local", Client: "codex",
		InheritParent: true,
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fromLivePane.ParentID != a.ID || fromLivePane.RootID != a.ID {
		t.Fatalf("live pane fallback failed: parent=%q root=%q", fromLivePane.ParentID, fromLivePane.RootID)
	}

	// 8. Pin / Unpin / Rename preserve ParentID, RootID, Role in sessions.json.
	svc := harborService{}
	bView, err := svc.Get(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetPinned(bView, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetPinned(bView, false); err != nil {
		t.Fatal(err)
	}
	bReloaded, err := getSession(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bReloaded.ParentID != a.ID || bReloaded.RootID != a.ID || bReloaded.Role != "audit" {
		t.Fatalf("Pin/Unpin stripped hierarchy fields: %+v", bReloaded)
	}
}

func makeTreeSession(id, name, presence, activity, parentID, rootID, role string, opts ...func(*sessionView)) sessionView {
	v := makeOrganizeSession(id, name, presence, activity, opts...)
	v.ParentID = parentID
	v.RootID = rootID
	v.Role = role
	return v
}

func TestSessionHierarchyGroupingRollupFoldingAndSearch(t *testing.T) {
	// Active parent + active child + stopped child -> all stay in Active, active child before stopped child.
	rootA := makeTreeSession("a", "支付模块重构", "observed", "working", "", "", "")
	childStopped := makeTreeSession("b1", "生成接口文档", "historical_exit", "unknown", "a", "a", "docs")
	childBlocked := makeTreeSession("b2", "安全审查", "observed", "blocked", "a", "a", "audit")
	grandChild := makeTreeSession("c1", "拉取审计日志", "observed", "done", "b2", "a", "log")
	greatGrand := makeTreeSession("d1", "深层节点", "observed", "idle", "c1", "a", "")

	// Stopped parent + active child -> cluster stays in Active!
	stoppedRoot := makeTreeSession("p", "后台批处理", "historical_exit", "unknown", "", "", "")
	liveWorker := makeTreeSession("p1", "后台子任务", "observed", "working", "p", "p", "worker")

	// Fully stopped cluster -> goes to Stopped and is collapsed by default.
	oldRoot := makeTreeSession("old", "登录页改版", "historical_exit", "unknown", "", "", "")
	oldChild1 := makeTreeSession("old1", "样式调整", "historical_exit", "unknown", "old", "old", "css")
	oldChild2 := makeTreeSession("old2", "历史异常", "historical_exit", "unknown", "old", "old", "chk", func(v *sessionView) {
		v.Reason = "needs verification"
	})

	views := []sessionView{rootA, childStopped, childBlocked, grandChild, greatGrand, stoppedRoot, liveWorker, oldRoot, oldChild1, oldChild2}

	groups := buildSessionTreeDisplayGroups(views, nil, false, nil, nil, "")
	if len(groups) != 2 || groups[0].ID != "active" || groups[1].ID != "stopped" {
		t.Fatalf("unexpected groups: %+v", groups)
	}
	if groups[0].Meta != "7" || groups[1].Meta != "3" {
		t.Fatalf("expected Active=7 Stopped=3, got Active=%s Stopped=%s", groups[0].Meta, groups[1].Meta)
	}

	// Active root A is expanded by default, with childBlocked before childStopped.
	var activeIDs []string
	var d1Depth int
	for _, r := range groups[0].Rows {
		activeIDs = append(activeIDs, r.View.ID)
		if r.View.ID == "d1" {
			d1Depth = r.Tree.Depth
		}
	}
	wantActive := []string{"a", "b2", "c1", "d1", "b1", "p", "p1"}
	if strings.Join(activeIDs, ",") != strings.Join(wantActive, ",") {
		t.Fatalf("active order = %v, want %v", activeIDs, wantActive)
	}
	if d1Depth != 3 {
		t.Fatalf("expected depth=3 for great-grandchild, got %d", d1Depth)
	}

	// Stopped cluster is collapsed by default (only 1 visible row) with attention rollup.
	if len(groups[1].Rows) != 1 || groups[1].Rows[0].View.ID != "old" || !groups[1].Rows[0].Tree.Collapsed {
		t.Fatalf("stopped cluster should be collapsed by default: %+v", groups[1].Rows)
	}
	if r := groups[1].Rows[0].Tree.Rollup; r.Total != 2 || r.Attention != 1 {
		t.Fatalf("unexpected stopped rollup: %+v", r)
	}

	// Search matching a stopped child inside an Active cluster keeps it in Active and expands ancestors!
	filtered := buildSessionTreeDisplayGroups(views, rankSessionSearchByID(views, "docs", nil), false, nil, map[string]bool{"a": true}, "")
	if len(filtered) != 1 || filtered[0].ID != "active" {
		t.Fatalf("searching stopped child inside active cluster moved group: %+v", filtered)
	}
	if len(filtered[0].Rows) != 2 || filtered[0].Rows[0].View.ID != "a" || filtered[0].Rows[1].View.ID != "b1" {
		t.Fatalf("expected ancestor+match in Active: %+v", filtered[0].Rows)
	}

	// Pin on a child lifts the entire cluster to the top of Active without detaching the child.
	pinnedViews := append([]sessionView(nil), views...)
	pinnedViews[6].Pinned = true // liveWorker under stoppedRoot
	pinGroups := buildSessionTreeDisplayGroups(pinnedViews, nil, false, nil, nil, "")
	if pinGroups[0].Rows[0].View.ID != "p" || pinGroups[0].Rows[1].View.ID != "p1" {
		t.Fatalf("pinned child should lift whole cluster cleanly: got %s then %s", pinGroups[0].Rows[0].View.ID, pinGroups[0].Rows[1].View.ID)
	}

	// Cycle safety & orphan promotion.
	cyc1 := makeTreeSession("x1", "Cycle 1", "observed", "idle", "x2", "x2", "")
	cyc2 := makeTreeSession("x2", "Cycle 2", "observed", "idle", "x1", "x2", "")
	orphan := makeTreeSession("or1", "Orphan", "observed", "idle", "missing", "missing", "sub")
	safeGroups := buildSessionTreeDisplayGroups([]sessionView{cyc1, cyc2, orphan}, nil, false, nil, nil, "")
	if len(safeGroups) != 1 || safeGroups[0].Meta != "3" {
		t.Fatalf("cycle/orphan handling failed: %+v", safeGroups)
	}

	// Show N more cluster-level folding: mixed idle+stopped cluster counts as collapsible (per-member check)
	// and is never split across the toggle row.
	var many []sessionView
	for i := 0; i < 6; i++ {
		pid := string(rune('a'+i)) + "root"
		cid := string(rune('a'+i)) + "child"
		many = append(many,
			makeTreeSession(pid, "Root "+pid, "observed", "idle", "", "", ""),
			makeTreeSession(cid, "Child "+cid, "historical_exit", "unknown", pid, pid, ""),
		)
	}
	folded := buildSessionTreeDisplayGroups(many, nil, false, nil, nil, "")
	if len(folded) != 1 || !folded[0].HasToggle {
		t.Fatalf("expected 6 collapsible mixed clusters to produce Show N more toggle: %+v", folded)
	}
	lastRow := folded[0].Rows[len(folded[0].Rows)-1]
	if lastRow.Kind != sessionRowToggle || lastRow.Hidden != 2 {
		t.Fatalf("expected toggle hiding 2 sessions (6th cluster), got %+v", lastRow)
	}
}

func TestSessionHierarchyKeyboardMouseAndRendering(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	t.Setenv("AGENT_HARBOR_REDUCED_MOTION", "1")
	old := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	defer func() { lipgloss.Writer.Profile = old }()

	solo := makeTreeSession("s0", "线上报警排查", "observed", "idle", "", "", "", func(v *sessionView) { v.Pinned = true })
	rootA := makeTreeSession("a", "支付模块重构", "observed", "working", "", "", "")
	childAPI := makeTreeSession("b1", "重写下单接口", "observed", "working", "a", "a", "api")
	childAudit := makeTreeSession("b2", "安全审查", "observed", "blocked", "a", "a", "audit")
	grandLog := makeTreeSession("c1", "拉取审计日志", "observed", "done", "b2", "a", "log")
	childDocs := makeTreeSession("b3", "生成接口文档", "historical_exit", "unknown", "a", "a", "docs")
	oldRoot := makeTreeSession("old", "登录页改版", "historical_exit", "unknown", "", "", "")
	oldSub1 := makeTreeSession("old1", "子任务一", "historical_exit", "unknown", "old", "old", "")
	oldSub2 := makeTreeSession("old2", "子任务二", "historical_exit", "unknown", "old", "old", "")

	sessions := []sessionView{solo, rootA, childAPI, childAudit, grandLog, childDocs, oldRoot, oldSub1, oldSub2}
	svc := &fakeApplicationService{Sessions: append([]sessionView(nil), sessions...)}
	m := newHarborModel(svc)
	m.sessions = sessions
	m.width, m.height = 104, 32

	// 1. Wide render alignment: top-level solo status dot aligns vertically with top-level parent status dot!
	rawWide := m.sessionsLayout().view()
	plainWide := cleanUI(rawWide)
	var soloDotCol, parentDotCol int
	for _, rawLine := range strings.Split(rawWide, "\n") {
		line := cleanUI(rawLine)
		if strings.Contains(line, "线上报警排查") {
			soloDotCol = ansi.StringWidth(strings.Split(line, "●")[0])
		}
		if strings.Contains(line, "支付模块重构") {
			parentDotCol = ansi.StringWidth(strings.Split(line, "●")[0])
		}
	}
	if soloDotCol == 0 || soloDotCol != parentDotCol {
		t.Fatalf("top-level status dots misaligned: solo=%d parent=%d\n%s", soloDotCol, parentDotCol, plainWide)
	}
	if !strings.Contains(plainWide, "@api") || !strings.Contains(plainWide, "@audit") || !strings.Contains(plainWide, "+2") {
		t.Fatalf("missing expected tree elements in wide view:\n%s", plainWide)
	}

	// 2. Fold click on ALREADY-SELECTED parent toggles fold without triggering Enter!
	m.focusSessionRowID("a")
	m = sessionsClick(t, m, "fold:a")
	if m.screen != "sessions" || len(svc.Calls) != 0 {
		t.Fatalf("clicking fold arrow should not open session: screen=%s calls=%v", m.screen, svc.Calls)
	}
	foldedWide := cleanUI(m.sessionsLayout().view())
	if !strings.Contains(foldedWide, "◆1 +4") {
		t.Fatalf("expected collapsed blocked rollup '◆1 +4' on parent a:\n%s", foldedWide)
	}

	// Clicking title of ALREADY-SELECTED parent DOES trigger Enter!
	m = sessionsClick(t, m, "session:a")
	if m.screen == "sessions" && len(svc.Calls) == 0 {
		t.Fatalf("clicking title of selected parent should activate session")
	}

	// 3. Space / z / Z / t keyboard flows.
	m2 := newHarborModel(svc)
	m2.sessions = sessions
	m2.width, m2.height = 104, 32
	m2.focusSessionRowID("c1") // select grandchild under b2 under a
	m2 = sendSessionsKey(t, m2, "space")
	if sel, ok := m2.selected(); !ok || sel.ID != "b2" {
		t.Fatalf("Space on grandchild should collapse direct parent b2 and move focus to b2, got %+v", sel)
	}
	m2 = sendSessionsKey(t, m2, "space")
	// Expanding b2 again keeps focus on b2 and reveals c1.
	if len(m2.visible()) < 7 {
		t.Fatalf("Space on collapsed parent b2 should expand it")
	}
	// Z collapses all trees and moves cursor from descendant to top-level root.
	m2.focusSessionRowID("c1")
	m2 = sendSessionsKey(t, m2, "Z")
	if sel, ok := m2.selected(); !ok || sel.ID != "a" {
		t.Fatalf("Z collapsing all should move cursor to visible root a, got %+v", sel)
	}
	// Z again expands all trees.
	m2 = sendSessionsKey(t, m2, "Z")
	if len(m2.visible()) != len(sessions) {
		t.Fatalf("second Z should expand all trees, got %d visible of %d", len(m2.visible()), len(sessions))
	}
	// t toggles Flat and back to Tree while preserving selected descendant.
	m2.focusSessionRowID("c1")
	m2 = sendSessionsKey(t, m2, "t")
	if !m2.flatSessions || m2.searchSelectedID() != "c1" {
		t.Fatalf("t should toggle flat and keep c1 selected: flat=%v sel=%s", m2.flatSessions, m2.searchSelectedID())
	}
	m2 = sendSessionsKey(t, m2, "t")
	if m2.flatSessions || m2.searchSelectedID() != "c1" {
		t.Fatalf("second t should return to tree and keep c1 selected: flat=%v sel=%s", m2.flatSessions, m2.searchSelectedID())
	}

	// 4. Multi-size zero-overflow verification (wide, standard, narrow 60x24, inner 45x15).
	for _, sz := range [][2]int{{160, 45}, {104, 32}, {100, 30}, {80, 24}, {60, 24}, {45, 15}} {
		m2.width, m2.height = sz[0], sz[1]
		view := m2.sessionsLayout().view()
		for i, line := range strings.Split(view, "\n") {
			if w := ansi.StringWidth(line); w > sz[0] {
				t.Fatalf("size %v line %d overflow: width=%d > %d: %q", sz, i, w, sz[0], cleanUI(line))
			}
		}
	}

	// 5. NO_COLOR and ASCII degradation.
	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	m2.width, m2.height = 104, 32
	m2.nodeCollapsed = map[string]bool{"a": true}
	m2.focusSessionRowID("a")
	asciiView := cleanUI(m2.sessionsLayout().view())
	if !strings.Contains(asciiView, "!1 +4") || !strings.Contains(asciiView, "> ~") {
		t.Fatalf("unexpected ASCII collapsed view:\n%s", asciiView)
	}
	// Expanded ASCII tree connectors.
	m2.nodeCollapsed = map[string]bool{"a": false}
	asciiExpanded := cleanUI(m2.sessionsLayout().view())
	if !strings.Contains(asciiExpanded, "|-") || !strings.Contains(asciiExpanded, "`-") {
		t.Fatalf("missing ASCII tree connectors:\n%s", asciiExpanded)
	}

	// 6. Details view shows Role, Parent, Lineage, Subagents only for hierarchy sessions.
	detGrand := cleanUI(m2.details(grandLog))
	for _, want := range []string{"Role", "@log", "Parent", "安全审查", "Lineage", "支付模块重构 › 安全审查"} {
		if !strings.Contains(detGrand, want) {
			t.Fatalf("grandchild details missing %q:\n%s", want, detGrand)
		}
	}
	detRoot := cleanUI(m2.details(rootA))
	if !strings.Contains(detRoot, "Subagents") || !strings.Contains(detRoot, "3 direct") {
		t.Fatalf("root details missing Subagents summary:\n%s", detRoot)
	}
	detSolo := cleanUI(m2.details(solo))
	for _, unwanted := range []string{"Role", "Parent", "Lineage", "Subagents"} {
		if strings.Contains(detSolo, unwanted) {
			t.Fatalf("solo details should not contain %q:\n%s", unwanted, detSolo)
		}
	}

	// 7. Zero regression when no hierarchy exists: solo row status dot stays at original column (col 3 including 1-col margin).
	flatOnly := newHarborModel(svc)
	flatOnly.sessions = []sessionView{solo}
	flatOnly.width, flatOnly.height = 104, 32
	flatLine := ""
	for _, rawLine := range strings.Split(flatOnly.sessionsLayout().view(), "\n") {
		line := cleanUI(rawLine)
		if strings.HasPrefix(line, " > ") && strings.Contains(line, "线上报警排查") {
			flatLine = line
			break
		}
	}
	if !strings.HasPrefix(flatLine, " > . ") {
		t.Fatalf("expected original 0-extra-indent prefix when no hierarchy exists, got %q", flatLine)
	}
	_ = time.Second
}

func TestSessionHierarchyRefreshPreservesSelectedDescendant(t *testing.T) {
	oldRoot := makeTreeSession("old", "登录页改版", "historical_exit", "unknown", "", "", "")
	oldChild := makeTreeSession("old1", "样式调整", "historical_exit", "unknown", "old", "old", "css")
	sessions := []sessionView{oldRoot, oldChild}
	svc := &fakeApplicationService{Sessions: sessions}
	m := newHarborModel(svc)
	m.sessions = sessions
	m.width, m.height = 100, 30
	// Expand stopped root and select its child.
	m = sendSessionsKey(t, m, "space")
	m.focusSessionRowID("old1")
	if m.searchSelectedID() != "old1" {
		t.Fatalf("expected old1 selected, got %s", m.searchSelectedID())
	}
	// Simulate background refresh arriving (appLoaded) — must keep old1 selected and visible!
	next, _ := m.Update(appLoaded{sessions: sessions, generation: m.listGeneration})
	m = next.(harborModel)
	if m.searchSelectedID() != "old1" || m.selectionMissing {
		t.Fatalf("refresh lost selected descendant: sel=%s missing=%v", m.searchSelectedID(), m.selectionMissing)
	}
	// Simulate search -> match child -> Esc clears search -> child stays selected!
	m.nodeCollapsed = nil // reset to default collapsed
	m.filter = "样式"
	m.focusSessionRowID("old1")
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.filter != "" || m.searchSelectedID() != "old1" {
		t.Fatalf("clearing search lost selected descendant: filter=%q sel=%s", m.filter, m.searchSelectedID())
	}
}

func TestSessionHierarchyRound1ReviewRegressions(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	t.Setenv("AGENT_HARBOR_REDUCED_MOTION", "1")

	// 1. P1: selectionMissing stays armed across t, Z, and fold:<id> click until user explicitly selects a row.
	rootA := makeTreeSession("a", "支付模块重构", "observed", "working", "", "", "")
	childB := makeTreeSession("b", "安全审查", "observed", "idle", "a", "a", "audit")
	gone := makeTreeSession("gone", "已删除会话", "observed", "idle", "", "", "")
	svc := &fakeApplicationService{Sessions: []sessionView{rootA, childB}}
	m := newHarborModel(svc)
	m.sessions = []sessionView{rootA, childB, gone}
	m.width, m.height = 104, 32
	m.focusSessionRowID("gone")
	// Background refresh removes "gone" -> selectionMissing becomes true.
	next, _ := m.Update(appLoaded{sessions: []sessionView{rootA, childB}, generation: m.listGeneration})
	m = next.(harborModel)
	if !m.selectionMissing {
		t.Fatal("expected selectionMissing after selected session disappeared")
	}
	// Press t (flat), t (tree), Z (fold all), Z (expand all), and click fold:a — NONE may clear selectionMissing!
	for _, key := range []string{"t", "t", "Z", "Z"} {
		m = sendSessionsKey(t, m, key)
		if !m.selectionMissing {
			t.Fatalf("key %q unexpectedly cleared selectionMissing", key)
		}
	}
	m = sessionsClick(t, m, "fold:a")
	if !m.selectionMissing {
		t.Fatal("clicking fold:a unexpectedly cleared selectionMissing")
	}
	// Pressing Enter while selectionMissing is true must NOT act on a different session.
	m = sendSessionsKey(t, m, "enter")
	if m.screen != "sessions" || len(svc.Calls) != 0 {
		t.Fatalf("Enter acted while selectionMissing: screen=%s calls=%v", m.screen, svc.Calls)
	}

	// 2. P2: Stopped child with active grandchild sorts AFTER actively running sibling.
	stoppedMid := makeTreeSession("m1", "已停中间节点", "historical_exit", "unknown", "a", "a", "")
	activeGrand := makeTreeSession("g1", "活跃孙节点", "observed", "working", "m1", "a", "")
	activeSib := makeTreeSession("s1", "活跃兄弟节点", "observed", "working", "a", "a", "")
	ordGroups := buildSessionTreeDisplayGroups([]sessionView{rootA, stoppedMid, activeGrand, activeSib}, nil, false, nil, nil, "")
	var orderIDs []string
	for _, r := range ordGroups[0].Rows {
		orderIDs = append(orderIDs, r.View.ID)
	}
	if strings.Join(orderIDs, ",") != "a,s1,m1,g1" {
		t.Fatalf("stopped child with active grandchild jumped ahead of active sibling: %v", orderIDs)
	}

	// 3. P2: Search preserves Pin partitioning, ranks unpinned clusters by match quality, and picks best-ranked match within a cluster.
	weak := makeTreeSession("w1", "alpha beta gamma", "observed", "idle", "", "", "")
	exact := makeTreeSession("e1", "gamma", "observed", "idle", "", "", "")
	noTreeViews := []sessionView{weak, exact}
	noTree := buildSessionTreeDisplayGroups(noTreeViews, rankSessionSearchByID(noTreeViews, "gamma", nil), false, nil, nil, "")
	if len(noTree) != 1 || noTree[0].Rows[0].View.ID != "e1" {
		t.Fatalf("non-tree search did not preserve fuzzy rank: %+v", noTree)
	}
	pinnedWeakParent := makeTreeSession("pw", "alpha beta gamma", "observed", "idle", "", "", "", func(v *sessionView) { v.Pinned = true })
	pinnedWeakChild := makeTreeSession("pwc", "helper", "observed", "idle", "pw", "pw", "")
	unpinnedExactParent := makeTreeSession("ue", "gamma", "observed", "idle", "", "", "")
	pinSearchViews := []sessionView{unpinnedExactParent, pinnedWeakParent, pinnedWeakChild}
	pinSearch := buildSessionTreeDisplayGroups(pinSearchViews, rankSessionSearchByID(pinSearchViews, "gamma", nil), false, nil, nil, "")
	if len(pinSearch) != 1 || pinSearch[0].Rows[0].View.ID != "pw" {
		t.Fatalf("search broke Pin partitioning: %+v", pinSearch)
	}
	// Parent weakly matches "gamma" while child is an exact match "gamma" -> initial cursor must land on exact child!
	weakParent := makeTreeSession("wp", "alpha beta gamma", "observed", "idle", "", "", "")
	exactChild := makeTreeSession("ec", "gamma", "observed", "idle", "wp", "wp", "")
	mSearch := newHarborModel(svc)
	mSearch.sessions = []sessionView{weakParent, exactChild}
	mSearch.width, mSearch.height = 104, 32
	mSearch = keySearch(mSearch, "/")
	mSearch = keySearch(mSearch, "gamma")
	if got := mSearch.searchSelectedID(); got != "ec" {
		t.Fatalf("initial search cursor landed on %q instead of best-ranked child 'ec'", got)
	}
	if !ordinaryNotice("Sessions: flat view") || !ordinaryNotice("Sessions: tree view") {
		t.Fatal("expected Sessions: flat/tree view notices to expire as ordinary notices")
	}

	// 4. P2: Fold hit zone covers ONLY the ▾/▸ glyph (cols 2..3 on depth 0); clicking cursor col (X=1) activates session row, NOT fold!
	mHit := newHarborModel(svc)
	mHit.sessions = []sessionView{rootA, childB}
	mHit.width, mHit.height = 104, 32
	mHit.focusSessionRowID("a")
	layout := mHit.sessionsLayout()
	var foldRect uiRect
	for _, r := range layout.Hits {
		if r.ID == "fold:a" {
			foldRect = r
			break
		}
	}
	if foldRect.X != 3 || foldRect.W != 2 {
		t.Fatalf("fold:a hit rect = %+v, want X=3 W=2", foldRect)
	}
	// Clicking X=1 (cursor column) on already-selected parent row must target session:a, NOT fold:a.
	if target := layout.target(1, foldRect.Y); target != "session:a" {
		t.Fatalf("clicking cursor col hit %q, want session:a", target)
	}
	if target := layout.target(foldRect.X, foldRect.Y); target != "fold:a" {
		t.Fatalf("clicking fold glyph hit %q, want fold:a", target)
	}

	// 5. P3: Details shows Lineage when parent is archived (historical root differs from visible root).
	archivedParent := makeTreeSession("arch-a", "归档主任务", "historical_exit", "unknown", "", "", "", func(v *sessionView) { v.Archived = true })
	childOfArchived := makeTreeSession("arch-b", "接力子任务", "observed", "idle", "arch-a", "arch-a", "worker")
	mDet := newHarborModel(svc)
	mDet.sessions = []sessionView{archivedParent, childOfArchived}
	det := cleanUI(mDet.details(childOfArchived))
	if !strings.Contains(det, "Lineage") || !strings.Contains(det, "归档主任务 (archived)") {
		t.Fatalf("expected Lineage with archived ancestor in Details:\n%s", det)
	}
}

func TestNewPaneJSONAutoInheritsParentRoleAndRootEndToEnd(t *testing.T) {
	b := newTestBridge(t)
	bridgeRoot := filepath.Join(b.root, "bridge")
	if err := os.MkdirAll(bridgeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ensureHome(bridgeRoot); err != nil {
		t.Fatal(err)
	}
	srv := startFakeHerdrServer(t, bridgeRoot)
	herdrBin := filepath.Join(b.root, "fake-herdr")
	script := `#!/bin/sh
case "$1 $2 $3" in
  "integration status ")
    printf 'codex: current\n'
    exit 0
    ;;
  "plugin pane open")
    printf '{"result":{"plugin_pane":{"pane":{"pane_id":"w1:p9","tab_id":"w1:t2"}}}}\n'
    exit 0
    ;;
  "pane rename "*|"tab rename "*)
    exit 0
    ;;
esac
exit 0
`
	if err := os.WriteFile(herdrBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	srv.setPane("w1:p9", true)
	srv.setAgents([]herdrAgent{{
		Pane:             "w1:p9",
		Tab:              "w1:t2",
		Client:           "codex",
		Directory:        b.project,
		Activity:         "idle",
		InteractiveReady: true,
	}})
	writeNativeClientFixture(filepath.Join(b.root, "bin", "codex"), []byte("#!/bin/sh\nexit 0\n"), 0o700)
	b.env = append(b.env,
		"AGENT_HARBOR_HERDR_BIN="+herdrBin,
		"HERDR_SOCKET_PATH="+srv.socket,
		"HERDR_PANE_ID=w1:p1",
	)

	// 1. Create root session A via CLI (no parent).
	outA, err := b.command("new", "--pane", "--dir", b.project, "--connection", "local", "--name", "RootTask", "--recovery-setup", "skip", "--json")
	if err != nil {
		t.Fatalf("create root failed: %s %v", outA, err)
	}
	var resA newSessionOutput
	if err := json.Unmarshal([]byte(outA), &resA); err != nil {
		t.Fatalf("decode root json: %v\n%s", err, outA)
	}
	if resA.ParentSessionID != "" || resA.RootSessionID != "" {
		t.Fatalf("unexpected parent on root: %+v", resA)
	}

	// 2. Spawn child B with AGENT_HARBOR_SESSION_ID=A and --role @audit.
	bChild := b
	bChild.env = append(append([]string(nil), b.env...), "AGENT_HARBOR_SESSION_ID="+resA.SessionID)
	outB, err := bChild.command("new", "--pane", "--dir", b.project, "--connection", "local", "--name", "AuditSub", "--role", "@audit", "--recovery-setup", "skip", "--json")
	if err != nil {
		t.Fatalf("create child failed: %s %v", outB, err)
	}
	var resB newSessionOutput
	if err := json.Unmarshal([]byte(outB), &resB); err != nil {
		t.Fatalf("decode child json: %v\n%s", err, outB)
	}
	if resB.ParentSessionID != resA.SessionID || resB.RootSessionID != resA.SessionID || resB.Role != "audit" {
		t.Fatalf("child JSON mismatch: %+v", resB)
	}

	// 3. Spawn grandchild C with AGENT_HARBOR_SESSION_ID=B -> RootSessionID must stay A.
	bGrand := b
	bGrand.env = append(append([]string(nil), b.env...), "AGENT_HARBOR_SESSION_ID="+resB.SessionID)
	outC, err := bGrand.command("new", "--pane", "--dir", b.project, "--connection", "local", "--name", "LogSub", "--role", "log", "--recovery-setup", "skip", "--json")
	if err != nil {
		t.Fatalf("create grandchild failed: %s %v", outC, err)
	}
	var resC newSessionOutput
	if err := json.Unmarshal([]byte(outC), &resC); err != nil {
		t.Fatalf("decode grandchild json: %v\n%s", err, outC)
	}
	if resC.ParentSessionID != resB.SessionID || resC.RootSessionID != resA.SessionID || resC.Role != "log" {
		t.Fatalf("grandchild JSON mismatch: %+v", resC)
	}

	// 4. Verify `ah sessions --json` exposes parent_session_id, root_session_id, role.
	outList, err := b.command("sessions", "--json")
	if err != nil {
		t.Fatalf("sessions --json failed: %s %v", outList, err)
	}
	if !strings.Contains(outList, `"parent_session_id":"`+resB.SessionID+`"`) ||
		!strings.Contains(outList, `"root_session_id":"`+resA.SessionID+`"`) ||
		!strings.Contains(outList, `"role":"audit"`) {
		t.Fatalf("sessions --json missing hierarchy metadata:\n%s", outList)
	}
}
