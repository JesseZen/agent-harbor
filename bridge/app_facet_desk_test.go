package main

import (
	"bytes"
	tea "charm.land/bubbletea/v2"
	"encoding/json"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fdSID(n int) string { return fmt.Sprintf("%032x", n) }
func fdSynthetic(gid int) []session {
	names := []string{"Release notes", "Release notes", "整理超长中文会话标题：跨项目构建与回归检查", "Build watch", "Detached recorder", "Old draft", "Perf audit", "CI watch", "Bug triage", "Milestone", "Review queue", "Nightly build"}
	projects := []string{"Atlas", "Beacon", "Cinder", "Atlas", "Beacon", "Cinder", "Atlas", "Beacon", "Cinder", "Atlas", "Beacon", "Cinder"}
	out := make([]session, 12)
	projectRoot := "/lab"
	if root, err := bridgeHome(); err == nil && os.Getenv("AGENT_HARBOR_BRIDGE_HOME") != "" {
		projectRoot = filepath.Join(filepath.Dir(root), "fixture-projects")
	}
	for i := range out {
		at := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC).Add(time.Duration(-i) * time.Minute)
		s := session{Version: 2, ID: fdSID(i + 1), Name: names[i], CLI: "codex", CreatedAt: at, WorkingDirectory: filepath.Join(projectRoot, projects[i]), Mode: "local", LastExitAt: &at}
		switch i + 1 {
		case 4, 8, 12:
			s.Version = 3
			s.Started = true
			s.Mode = "local"
			s.Recovery = "ready"
			uuid := fmt.Sprintf("11111111-2222-4333-8444-%012x", i+1)
			s.CodexSessionID = uuid
			s.RunToken = fmt.Sprintf("active-%d", i)
			s.Conversation = &conversationEvidence{Reference: herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: uuid}, Status: "observed", Provenance: "herdr-pane-observation", ObservedAt: at, Pane: "fixture-pane", SocketIdentity: "fixture-socket", RunToken: s.RunToken}
			s.LastExitAt = nil
			s.ProcessGroup = gid
		case 5:
			s.Started = true
			s.LastExitAt = nil
			s.IdentityWarning = "synthetic unverified record"
			s.Recovery = "needs_review"
		case 6, 10:
			s.Archived = true
			s.ArchivedAt = &at
		}
		out[i] = s
	}
	return out
}
func fdSeed(records []session) error {
	root, _ := bridgeHome()
	for _, row := range records {
		if !strings.HasPrefix(row.WorkingDirectory, filepath.Join(filepath.Dir(root), "fixture-projects")+"/") {
			return fmt.Errorf("fixture directory is not isolated")
		}
		if e := os.MkdirAll(row.WorkingDirectory, 0700); e != nil {
			return e
		}
	}
	return withSessions(func(old []session) ([]session, error) {
		if len(old) != 0 {
			return nil, fmt.Errorf("refusing to replace %d existing sessions", len(old))
		}
		return records, nil
	})
}
func fdState(t *testing.T) []sessionView {
	t.Helper()
	x, e := (harborService{}).List()
	if e != nil {
		t.Fatal(e)
	}
	sort.Slice(x, func(i, j int) bool { return x[i].ID < x[j].ID })
	return x
}
func fdIDs(x []sessionView) string { return strings.Join(facetSortedIDs(x), ",") }
func fdIsolate(t *testing.T) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_STATE_HOME", filepath.Join(base, "xdg"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(base, "run"))
	t.Setenv("HERDR_SOCKET_PATH", "")
	t.Setenv("HERDR_ACTIVE_PANE_ID", "")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", filepath.Join(base, "store"))
	cmd := exec.Command("sleep", "120")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	if e := fdSeed(fdSynthetic(cmd.Process.Pid)); e != nil {
		t.Fatal(e)
	}
}
func fdExpect[T comparable](t *testing.T, want, got T) {
	t.Helper()
	if want != got {
		t.Fatalf("want %v got %v", want, got)
	}
}
func fdDigest(t *testing.T) []byte {
	records, e := listSavedSessions()
	if e != nil {
		t.Fatal(e)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	p, e := json.Marshal(records)
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func TestFacetDeskRealStore(t *testing.T) {
	fdIsolate(t)
	v := fdState(t)
	d := newFacetDesk()
	m := newHarborModel(harborService{})
	defer m.cancelRefresh()
	m.sessions = v
	m.facets = d
	m.screen = "facet-desk"
	before := fdDigest(t)
	for i, size := range []string{"Stopped", "Stopped", "Stopped", "Active", "Unverified", "Archived", "Stopped", "Active", "Stopped", "Archived", "Stopped", "Active"} {
		fdExpect(t, size, facetClass(v[i]))
	}
	fdExpect(t, "Release notes", v[0].Name)
	fdExpect(t, "Release notes", v[1].Name)
	d.marks[fdSID(1)], d.marks[fdSID(2)] = true, true
	d.status = "Stopped"
	d.project = facetProjectKey(v[0])
	d.start("delete", "", d.list(v))
	fdExpect(t, fdSID(1), fdIDs(d.review))
	n, _ := m.facetKey(fdKey("enter"))
	m = n.(harborModel)
	fdExpect(t, true, d.review == nil)
	fdExpect(t, true, bytes.Equal(before, fdDigest(t)))
	t.Log("CANCEL S01 visible/S02 hidden: two marks retained, 12 records byte-equivalent")
	d.start("tag", "signal", d.list(v))
	r := facetRun(m.service, d.review, "tag", "signal")().(facetResult)
	fdExpect(t, 1, len(r.done))
	m.facetApplyResult(r)
	labels := facetLoad().(facetResult)
	fdExpect(t, true, facetHas(labels.tags[fdSID(1)], "signal"))
	fdExpect(t, false, facetHas(labels.tags[fdSID(2)], "signal"))
	d.tags = labels.tags
	d.project = ""
	d.tag = "signal"
	fdExpect(t, fdSID(1), fdIDs(d.list(v)))
	t.Log("LABEL reopened from disk: #signal selects S01 and not S02")
	d.tag = ""
	d.start("delete", "", d.list(v))
	fdExpect(t, fdSID(1)+","+fdSID(2), fdIDs(d.review))
	r = facetRun(m.service, d.review, "delete", "")().(facetResult)
	if len(r.failed) > 0 {
		t.Fatal(r.failed)
	}
	fdExpect(t, 2, len(r.done))
	end := fdState(t)
	fdExpect(t, 10, len(end))
	for _, s := range end {
		if s.ID == fdSID(1) || s.ID == fdSID(2) {
			t.Fatal("reviewed row survived")
		}
	}
	t.Log("COMMIT reviewed S01,S02 only; all ten other records remain")
}
func TestFacetDeskStalePartialAndSafety(t *testing.T) {
	fdIsolate(t)
	v := fdState(t)
	if e := withSessions(func(a []session) ([]session, error) {
		for i := range a {
			if a[i].ID == fdSID(2) {
				a[i].Name = "Changed since review"
				a[i].NameRevision++
			}
		}
		return a, nil
	}); e != nil {
		t.Fatal(e)
	}
	r := facetRun(harborService{}, []sessionView{v[0], v[1]}, "delete", "")().(facetResult)
	if len(r.done) != 0 || len(r.failed) != 1 {
		t.Fatalf("done=%v failed=%v", r.done, r.failed)
	}
	fdExpect(t, 12, len(fdState(t)))
	r = facetRun(harborService{}, []sessionView{v[0], v[4], v[3]}, "delete", "")().(facetResult)
	fdExpect(t, 0, len(r.done))
	fdExpect(t, 12, len(fdState(t)))
	t.Logf("pre-existing stale, unverified and live targets all refused before first removal: %v", r.failed)
}
func TestFacetDeskProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(928541))
	views := make([]sessionView, 12)
	for i, s := range fdSynthetic(0) {
		views[i] = sessionView{session: s, Runtime: unknownRuntime(s)}
	}
	for i := 0; i < 2400; i++ {
		d := newFacetDesk()
		for _, v := range views {
			if rng.Intn(2) == 0 {
				d.marks[v.ID] = true
			}
		}
		d.project = []string{"", facetProjectKey(views[0]), facetProjectKey(views[1]), facetProjectKey(views[2])}[rng.Intn(4)]
		d.status = []string{"", "Active", "Stopped", "Archived", "Unverified"}[rng.Intn(5)]
		shown := d.list(views)
		d.start("delete", "", shown)
		for _, v := range d.review {
			if !d.marks[v.ID] || !strings.Contains(fdIDs(shown), v.ID) {
				t.Fatalf("widened scope: %#v", d)
			}
		}
		d.apply(d.opts(views)[0])
		fdExpect(t, 12, len(d.list(views)))
	}
	t.Log("2400 generated mark/filter projections: review never widens")
}
func TestFacetDeskWidthsAndNav2000(t *testing.T) {
	m := newHarborModel(harborService{})
	defer m.cancelRefresh()
	m.facets = newFacetDesk()
	m.screen = "facet-desk"
	for i := 0; i < 2000; i++ {
		s := session{ID: fdSID(i + 1), Name: fmt.Sprintf("Session %04d", i), WorkingDirectory: fmt.Sprintf("/suite/project-%d", i%7)}
		m.sessions = append(m.sessions, sessionView{session: s, Runtime: unknownRuntime(s)})
	}
	start := time.Now()
	for _, w := range []int{35, 57, 78, 98, 120} {
		m.width = w
		m.height = 24
		for _, p := range []int{0, 1, 2} {
			m.facets.pane = p
			for _, line := range strings.Split(m.facetView(), "\n") {
				if ansi.StringWidth(line) != w {
					t.Fatalf("w=%d actual=%d %q", w, ansi.StringWidth(line), line)
				}
			}
		}
	}
	m.width = 120
	m.height = 30
	for i := 0; i < 40; i++ {
		d := m.facets
		d.pane = 1
		n, _ := m.facetKey(fdKey("down"))
		m = n.(harborModel)
		_ = m.facetView()
	}
	t.Logf("2000-row generated workload: 15 resize/pane frames + 40 input+redraw in %s (synthetic; not latency claim)", time.Since(start))
}

// Manual CNB PTY evidence instrumentation. Only explicitly named disposable lab stores are accepted.
func TestFacetDeskEvidenceHelper(t *testing.T) {
	mode := os.Getenv("FACET_EVIDENCE")
	if mode == "" {
		t.Skip("manual isolated lab only")
	}
	root, _ := bridgeHome()
	if !strings.HasPrefix(root, "/workspace/harbor-sessions-facet-b.") || !strings.Contains(root, "/sandbox-") || filepath.Base(root) != "db" {
		t.Fatal("refusing non-lab store")
	}
	switch mode {
	case "seed":
		gid, _ := strconv.Atoi(os.Getenv("FACET_EVIDENCE_GID"))
		if gid <= 0 {
			t.Fatal("need synthetic process group")
		}
		if e := fdSeed(fdSynthetic(gid)); e != nil {
			t.Fatal(e)
		}
	case "state":
		rows := fdState(t)
		type item struct {
			ID, Project, Title, State string
			Tags                      []string
		}
		labels, e := facetReadTags(root)
		if e != nil {
			t.Fatal(e)
		}
		report := []item{}
		for _, s := range rows {
			report = append(report, item{s.ID, facetProject(s), s.Name, facetClass(s), labels[s.ID]})
		}
		data, _ := json.MarshalIndent(report, "", "  ")
		dest := os.Getenv("FACET_EVIDENCE_FILE")
		if !strings.HasPrefix(dest, filepath.Dir(root)+"/") {
			t.Fatal("evidence files must stay in sandbox")
		}
		if e := os.WriteFile(dest, data, 0600); e != nil {
			t.Fatal(e)
		}
	default:
		t.Fatal("unknown evidence mode")
	}
}

var _ tea.Model = harborModel{}
