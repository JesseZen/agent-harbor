package main

import (
	tea "charm.land/bubbletea/v2"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Facet desk is a separate Sessions view. Marks live only in memory. Human
// labels are per-record organization, never a source of record identity.
type facetDesk struct {
	batch                                                       facetBatchUI
	homeBound                                                   bool
	layout                                                      workbenchLayout
	previewOverride                                             *bool
	previewOpen                                                 bool
	focusID, folder, activeRule                                 string
	rules                                                       []workbenchSmartRule
	folders                                                     workbenchFolders
	journal                                                     []workbenchIntent
	approval                                                    workbenchApproval
	dialog                                                      workbenchDialog
	loading                                                     bool
	prefEpoch                                                   uint64
	pane, at, rail, tray, reviewAt, reviewHidden, reviewBlocked int
	status, project, tag, query, editor, draft, note            string
	marks                                                       map[string]bool
	tags                                                        map[string][]string
	review                                                      []sessionView
	verb, label                                                 string
	busy                                                        bool
	receipt                                                     *facetResult
	receiptOpen                                                 bool
	receiptAt                                                   int
}
type facetOpt struct {
	kind, value, display string
	count                int
}
type facetResult struct {
	indices   workbenchIndex
	notice    string
	total     int
	prefEpoch uint64
	verb      string
	done      []string
	failed    []string
	warnings  []string
	tags      map[string][]string
}

func newFacetDesk() *facetDesk {
	return &facetDesk{pane: 1, layout: workbenchLayoutFacet, marks: map[string]bool{}, tags: map[string][]string{}}
}
func facetProjectKey(s sessionView) string {
	if s.ProjectID != "" {
		return "id:" + s.ProjectID
	}
	return "dir:" + filepath.Clean(s.WorkingDirectory)
}
func facetProject(s sessionView) string {
	v := filepath.Base(filepath.Clean(s.WorkingDirectory))
	if v == "." || v == "/" || v == "" {
		return "No project"
	}
	return cleanUI(v)
}
func facetTrusted(s sessionView) bool { return sessionBatchIdentityBlock(s) == "" }
func facetClass(s sessionView) string {
	if !facetTrusted(s) {
		return "Unverified"
	}
	if s.Running || (s.ProcessGroup > 0 && processGroupActive(s.ProcessGroup)) || s.Runtime.Presence == "observed" || s.Runtime.LaunchPending || s.Runtime.InteractiveReady || sessionLaunchPending(s.session) {
		return "Active"
	}
	switch s.Runtime.Presence {
	case "not_started", "historical_exit", "confirmed_exit":
		if s.Archived {
			return "Archived"
		}
		return "Stopped"
	}
	return "Unverified"
}
func facetTaggable(s sessionView) bool { return facetTrusted(s) }
func facetSafe(s sessionView) bool     { return sessionBatchRemoveBlock(s) == "" }
func facetHas(a []string, k string) bool {
	for _, v := range a {
		if v == k {
			return true
		}
	}
	return false
}
func facetTitle(s sessionView) string {
	if s.Name != "" {
		return cleanUI(s.Name)
	}
	return "(untitled)"
}
func facetID(id string) string {
	if len(id) > 10 {
		return "…" + id[len(id)-8:]
	}
	return id
}
func (d *facetDesk) list(all []sessionView) []sessionView {
	out := make([]sessionView, 0, len(all))
	rule := d.scope()
	for _, row := range all {
		if workbenchRuleMatches(rule, row, d.tags[row.ID], d.folders.ByID[row.ID]) {
			out = append(out, row)
		}
	}
	return out
}
func (d *facetDesk) opts(all []sessionView) []facetOpt {
	f := []facetOpt{{"all", "All sessions", "All sessions", len(all)}}
	ps, ts, ss := map[string]int{}, map[string]int{}, map[string]int{}
	names := map[string]string{}
	for _, s := range all {
		key := facetProjectKey(s)
		ps[key]++
		names[key] = facetProject(s)
		ss[facetClass(s)]++
		for _, t := range d.tags[s.ID] {
			ts[t]++
		}
	}
	collisions := map[string]int{}
	for _, name := range names {
		collisions[name]++
	}
	for _, k := range []string{"Active", "Stopped", "Archived", "Unverified"} {
		f = append(f, facetOpt{"status", k, k, ss[k]})
	}
	for _, v := range []struct {
		k string
		m map[string]int
	}{{"project", ps}, {"tag", ts}} {
		ks := make([]string, 0, len(v.m))
		for k := range v.m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			display := k
			if v.k == "project" {
				display = names[k]
				if collisions[display] > 1 {
					display = strings.TrimPrefix(strings.TrimPrefix(k, "dir:"), "id:")
				}
			}
			f = append(f, facetOpt{v.k, k, display, v.m[k]})
		}
	}
	if len(d.folders.Names) > 0 || d.folder != "" {
		for i, folder := range d.foldersFor(all) {
			if i == 0 {
				continue
			}
			var count int
			fmt.Sscan(folder.summary, &count)
			f = append(f, facetOpt{"folder", folder.key, folder.label, count})
		}
	}
	return f
}
func (d *facetDesk) projectLabel(opts []facetOpt) string {
	for _, o := range opts {
		if o.kind == "project" && o.value == d.project {
			return o.display
		}
	}
	return d.project
}
func (d *facetDesk) optOn(f facetOpt) bool {
	switch f.kind {
	case "all":
		return d.status == "" && d.project == "" && d.tag == "" && d.query == "" && d.folder == ""
	case "status":
		return d.status == f.value
	case "project":
		return d.project == f.value
	case "folder":
		return d.folder == f.value
	default:
		return d.tag == f.value
	}
}
func (d *facetDesk) apply(f facetOpt) {
	active := d.optOn(f)
	v := f.value
	if active {
		v = ""
	}
	switch f.kind {
	case "all":
		d.status, d.project, d.tag, d.query, d.folder = "", "", "", "", ""
	case "status":
		d.status = v
	case "project":
		d.project = v
	case "tag":
		d.tag = v
	case "folder":
		d.folder = v
	}
	d.at, d.focusID, d.activeRule = 0, "", ""
}
func (d *facetDesk) marked(visible []sessionView) []sessionView {
	var r []sessionView
	for _, s := range visible {
		if d.marks[s.ID] {
			r = append(r, s)
		}
	}
	return r
}
func (d *facetDesk) appendInput(v string) {
	r := []rune(d.draft)
	for _, c := range v {
		if len(r) >= 80 {
			break
		}
		if !unicode.IsControl(c) {
			r = append(r, c)
		}
	}
	d.draft = string(r)
}
func facetTagValue(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || utf8.RuneCountInString(v) > 24 {
		return "", errors.New("Use 1–24 letters, numbers, spaces, - or _.")
	}
	for _, c := range v {
		if !(unicode.IsLetter(c) || unicode.IsNumber(c) || c == '-' || c == '_' || c == ' ') {
			return "", errors.New("Use letters, numbers, spaces, - or _.")
		}
	}
	return strings.ToLower(v), nil
}
func facetReadTags(root string) (map[string][]string, error) {
	m := map[string][]string{}
	b, e := os.ReadFile(filepath.Join(root, "session-labels-v1.json"))
	if os.IsNotExist(e) {
		return m, nil
	}
	if e != nil {
		return nil, e
	}
	e = json.Unmarshal(b, &m)
	if e != nil {
		return nil, e
	}
	if m == nil {
		return nil, errors.New("invalid label file")
	}
	for id, tags := range m {
		if !validID(id) {
			return nil, errors.New("invalid label record ID")
		}
		seen := map[string]bool{}
		for _, t := range tags {
			v, x := facetTagValue(t)
			if x != nil || v != t || seen[t] {
				return nil, errors.New("invalid or duplicate label")
			}
			seen[t] = true
		}
	}
	return m, nil
}

// A locked read/merge/rename preserves changes from other open desks.
func facetMutateTags(root string, edit func(map[string][]string) (bool, error)) (map[string][]string, error) {
	if e := ensureHome(root); e != nil {
		return nil, e
	}
	var result map[string][]string
	err := withCLIFileLock(filepath.Join(root, "session-labels-v1.lock"), func() error {
		m, e := facetReadTags(root)
		if e != nil {
			return e
		}
		dirty, e := edit(m)
		if e != nil {
			return e
		}
		if dirty {
			b, e := json.MarshalIndent(m, "", "  ")
			if e != nil {
				return e
			}
			if e = writePrivate(filepath.Join(root, "session-labels-v1.json"), b); e != nil {
				return e
			}
		}
		result = m
		return nil
	})
	return result, err
}
func facetSetTags(m map[string][]string, rows []sessionView, tag string, add bool) (bool, error) {
	tag, e := facetTagValue(tag)
	if e != nil {
		return false, e
	}
	changed := false
	for _, s := range rows {
		if !validID(s.ID) {
			return false, errors.New("invalid target")
		}
		a := m[s.ID]
		if add {
			if !facetHas(a, tag) {
				a = append(a, tag)
				sort.Strings(a)
				changed = true
			}
		} else if facetHas(a, tag) {
			b := []string{}
			for _, v := range a {
				if v != tag {
					b = append(b, v)
				}
			}
			a = b
			changed = true
		}
		if len(a) == 0 {
			delete(m, s.ID)
		} else {
			m[s.ID] = a
		}
	}
	return changed, nil
}
func facetEditTags(root string, rows []sessionView, tag string, add bool) (map[string][]string, error) {
	return facetMutateTags(root, func(m map[string][]string) (bool, error) { return facetSetTags(m, rows, tag, add) })
}
func facetLoad() tea.Msg {
	r := facetResult{verb: "load"}
	root, err := bridgeHome()
	if err != nil {
		r.failed = []string{err.Error()}
		return r
	}
	addErr := func(area string, e error) {
		if e != nil {
			r.failed = append(r.failed, area+": "+e.Error())
		}
	}
	layout, e := readWorkbenchLayout(root)
	addErr("layout", e)
	r.indices.layout = &layout
	tags, e := facetReadTags(root)
	addErr("labels", e)
	if e == nil {
		r.tags = tags
	}
	folders, e := readWorkbenchFolders(root)
	addErr("folders", e)
	if e == nil {
		r.indices.folders = &folders
	}
	rules, e := readWorkbenchSmartRules(root)
	addErr("lenses", e)
	if e == nil {
		r.indices.rules = &rules
	}
	journal, e := readWorkbenchJournal(root)
	addErr("journal", e)
	if e == nil {
		r.indices.journal = &journal
	}
	return r
}
func (d *facetDesk) loadCmd() tea.Cmd {
	version := d.prefEpoch
	return func() tea.Msg {
		r := facetLoad().(facetResult)
		r.prefEpoch = version
		return r
	}
}
func (d *facetDesk) start(verb, label string, vis []sessionView) {
	d.note = ""
	d.approval = workbenchApproval{scope: d.scope()}
	d.review = nil
	d.reviewHidden, d.reviewBlocked = 0, 0
	if verb == "delete" {
		// The shared kernel owns both visible scope and safety. No invocation can
		// bypass proof by switching style, clearing a lens, or staging a journal.
		plan, err := newSessionBatchReview(vis, d.marks)
		if err != nil {
			d.note = err.Error()
			return
		}
		d.approval.batch = &plan
		d.review, d.reviewHidden = plan.Rows(), plan.HiddenCount()
	} else {
		picked := d.marked(vis)
		d.reviewHidden = len(d.marks) - len(picked)
		ids := map[string]bool{}
		targets := []sessionView{}
		for _, row := range picked {
			if ids[row.ID] {
				d.note = "Duplicate session ID; refresh before acting."
				return
			}
			ids[row.ID] = true
			if !facetTaggable(row) {
				d.reviewBlocked++
				continue
			}
			targets = append(targets, row)
		}
		if len(targets) == 0 {
			d.note = "No actionable visible marks. Hidden and protected rows stay untouched."
			return
		}
		d.review = targets
	}
	d.verb, d.label, d.reviewAt = verb, label, 0
}

// Metadata edits validate approved snapshots; they never call Remove.
func workbenchTag(svc applicationService, rows []sessionView, verb, label string, scope workbenchSmartRule) tea.Cmd {
	return func() tea.Msg {
		r := facetResult{verb: verb, total: len(rows)}
		root, err := bridgeHome()
		if err != nil {
			r.failed = []string{err.Error()}
			return r
		}
		for _, seen := range rows {
			cur, e := svc.Get(seen.ID)
			if e == nil && !facetSameOrganization(seen, cur) {
				e = errors.New("changed or protected; review again")
			}
			if e == nil {
				folders, newErr := readWorkbenchFolders(root)
				e = newErr
				if e == nil {
					tags, newErr := facetMutateTags(root, func(labels map[string][]string) (bool, error) {
						if !workbenchRuleMatches(scope, cur, labels[cur.ID], folders.ByID[cur.ID]) {
							return false, errors.New("filter membership changed; review again")
						}
						return facetSetTags(labels, []sessionView{cur}, label, verb == "tag")
					})
					e = newErr
					if tags != nil {
						r.tags = tags
					}
				}
			}
			if e != nil {
				r.failed = append(r.failed, seen.ID+" "+e.Error())
			} else {
				r.done = append(r.done, seen.ID)
			}
		}
		return r
	}
}

// Direct callers, including native tests, still go through the same plan.
func facetRun(svc applicationService, rows []sessionView, verb, label string, tagFilter ...string) tea.Cmd {
	scope := workbenchSmartRule{}
	if len(tagFilter) > 0 {
		scope.Tag = tagFilter[0]
	}
	if verb != "delete" {
		return workbenchTag(svc, rows, verb, label, scope)
	}
	marked := map[string]bool{}
	for _, row := range rows {
		marked[row.ID] = true
	}
	plan, err := newSessionBatchReview(rows, marked)
	if err != nil {
		return func() tea.Msg { return facetResult{verb: verb, total: len(rows), failed: []string{err.Error()}} }
	}
	return workbenchRemove(svc, plan, scope)
}
func (m harborModel) facetApplyResult(r facetResult) (tea.Model, tea.Cmd) {
	d := m.facets
	if d == nil {
		return m, nil
	}
	if r.verb == "load" && r.prefEpoch != d.prefEpoch {
		r.indices.layout = nil
	}
	d.snapshotLayout(r.indices)
	if r.tags != nil {
		d.tags = r.tags
	}
	if r.verb == "load" {
		d.loading = false
		if len(r.failed) > 0 {
			d.note = "Some organization data unavailable · " + strings.Join(r.failed, "; ")
		}
		return m, nil
	}
	d.busy = false
	if r.verb == "folder-drop" && len(r.failed) == 0 && !slices.Contains(d.folders.Names, d.folder) && d.folder != "" && d.folder != workbenchFolderUnfiled {
		// Do not silently widen an open lens; a dissolved folder remains
		// selected at zero results until the user clears it.
		d.activeRule = ""
	}
	d.closeReview()
	d.receipt = &r
	d.receiptAt = 0
	d.receiptOpen = len(r.failed)+len(r.warnings) > 0
	if r.verb == "delete" {
		remove := map[string]bool{}
		for _, id := range r.done {
			delete(d.marks, id)
			remove[id] = true
		}
		keep := make([]sessionView, 0, len(m.sessions))
		for _, s := range m.sessions {
			if !remove[s.ID] {
				keep = append(keep, s)
			}
		}
		m.sessions = keep
	}
	d.note = fmt.Sprintf("%s: %d completed · %d untouched", r.verb, len(r.done), r.pendingCount())
	if r.notice != "" {
		d.note = r.notice
	}
	if len(r.failed) > 0 {
		d.note += " · " + strings.Join(r.failed, "; ")
	}
	if len(r.warnings) > 0 {
		d.note += " · " + strings.Join(r.warnings, "; ")
	}
	if r.verb == "delete" && len(r.done) > 0 {
		return m.forceRefresh()
	}
	return m, nil
}
func (r facetResult) pendingCount() int {
	if r.total > 0 {
		return max(0, r.total-len(r.done))
	}
	return len(r.failed)
}
func facetClamp(i, n int) int { return max(0, min(i, n-1)) }
func (m harborModel) facetKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	d := m.facets
	key := k.String()
	if d.busy {
		return m, nil
	}
	if d.receiptOpen {
		switch key {
		case "esc", "enter", "r":
			d.receiptOpen = false
		case "up", "k":
			d.receiptAt = max(0, d.receiptAt-1)
		case "down", "j":
			d.receiptAt++
		}
		return m, nil
	}
	if d.review != nil {
		switch key {
		case "esc", "n", "enter":
			d.closeReview()
			d.note = "Cancelled · nothing changed"
		case "up", "k":
			d.reviewAt = facetClamp(d.reviewAt-1, max(len(d.review), len(d.approval.members)))
		case "down", "j":
			d.reviewAt = facetClamp(d.reviewAt+1, max(len(d.review), len(d.approval.members)))
		case "y":
			if d.verb == "delete" && !m.workbenchDeletionLegible() {
				return m, nil
			}
			d.busy = true
			rows := append([]sessionView(nil), d.review...)
			switch d.verb {
			case "delete":
				if d.approval.batch == nil {
					d.busy = false
					return m, nil
				}
				return m, workbenchRemove(m.service, *d.approval.batch, d.approval.scope)
			case "tag", "untag":
				return m, workbenchTag(m.service, rows, d.verb, d.label, d.approval.scope)
			default:
				return m, m.organizationCommand(d.verb, d.label, d.approval, rows)
			}
		}
		return m, nil
	}
	if d.editor != "" {
		switch key {
		case "esc":
			d.editor, d.draft = "", ""
		case "enter":
			mode := d.editor
			switch mode {
			case "find":
				d.query, d.activeRule, d.focusID, d.at = d.draft, "", "", 0
			case "rule-create", "folder-create":
				v := strings.TrimSpace(d.draft)
				if v == "" {
					d.note = "Enter a name first."
					return m, nil
				}
				d.confirmOrganization(mode, v, workbenchApproval{scope: m.workbenchSavedRuleScope()})
			default:
				v, e := facetTagValue(d.draft)
				if e != nil {
					d.note = e.Error()
					return m, nil
				}
				d.start(mode, v, m.workbenchVisibleRecords())
			}
			d.editor, d.draft = "", ""
		case "backspace":
			r := []rune(d.draft)
			if len(r) > 0 {
				d.draft = string(r[:len(r)-1])
			}
		default:
			if k.Text != "" {
				d.appendInput(k.Text)
			}
		}
		return m, nil
	}
	if d.dialog.mode != "" {
		return m.workbenchModalKeys(key)
	}
	if d.previewOpen {
		switch key {
		case "esc", "p", "P":
			d.previewOpen = false
		case "j", "down":
			m.preview.offset++
		case "k", "up":
			m.preview.offset = max(0, m.preview.offset-1)
		}
		return m, nil
	}
	visible := d.list(m.sessions)
	vis := d.present(visible)
	opts, basket := d.opts(m.sessions), d.marked(m.sessions)
	batchLayout := d.isBatchLayout()
	if batchLayout && !d.batch.enabled {
		basket = nil
	}
	d.reanchor(vis)
	d.rail, d.tray = facetClamp(d.rail, len(opts)), facetClamp(d.tray, len(basket))
	switch key {
	case "b":
		if batchLayout {
			d.toggleBatch(vis)
		}
	case "esc":
		if batchLayout && d.batch.enabled {
			d.toggleBatch(vis)
			return m, nil
		}
		d.batch.hoverID = ""
		m.screen = "sessions"
	case "s":
		settings := m.openSettingsModel()
		settings.cursor = settingSessionLayout
		m.settings = &settings
	case "tab":
		d.pane = (d.pane + 1) % 3
	case "shift+tab":
		d.pane = (d.pane + 2) % 3
	case "1", "2", "3":
		d.pane = int(key[0] - '1')
	case "shift+up", "shift+down":
		if batchLayout && d.batch.enabled && d.pane == 1 && len(vis) > 0 {
			delta := 1
			if key == "shift+up" {
				delta = -1
			}
			to := facetClamp(d.at+delta, len(vis))
			d.at, d.focusID = to, vis[to].ID
			d.markBatchRange(vis, to)
		}
	case "j", "down", "k", "up", "home", "end", "pgdown", "pgup":
		idx, n := &d.at, len(vis)
		if d.pane == 0 {
			idx, n = &d.rail, len(opts)
		}
		if d.pane == 2 {
			idx, n = &d.tray, len(basket)
		}
		i := *idx
		switch key {
		case "j", "down":
			i++
		case "k", "up":
			i--
		case "home":
			i = 0
		case "end":
			i = n - 1
		case "pgdown":
			i += max(1, m.height-12)
		case "pgup":
			i -= max(1, m.height-12)
		}
		*idx = facetClamp(i, n)
		if d.pane == 1 && n > 0 {
			d.focusID = vis[d.at].ID
			if batchLayout && d.batch.enabled {
				d.setBatchAnchor(vis, d.at)
			}
		}
	case "enter", "space", " ":
		switch {
		case d.pane == 0 && len(opts) > 0:
			d.apply(opts[d.rail])
			d.pane = 1
			d.note = ""
		case d.pane == 1 && len(vis) > 0:
			s := vis[d.at]
			if batchLayout {
				if !d.batch.enabled {
					if key == "enter" && !d.loading {
						return m.inspectFacetRow(s)
					}
					return m, nil
				}
				if key == "enter" {
					return m, nil
				}
				d.markBatchOne(vis, d.at)
				return m, nil
			}
			if d.marks[s.ID] {
				delete(d.marks, s.ID)
				d.note = ""
				break
			}
			if !facetTaggable(s) {
				d.note = "Protected · cannot mark this identity"
				break
			}
			d.marks[s.ID] = true
			d.note = ""
		case d.pane == 2 && len(basket) > 0:
			delete(d.marks, basket[d.tray].ID)
		}
	case "/":
		d.editor, d.draft, d.note = "find", d.query, ""
	case "c":
		d.apply(opts[0])
		if batchLayout && !d.batch.enabled {
			d.note = "Filters cleared"
		} else {
			d.note = "Filters cleared · marks unchanged"
		}
	case "r":
		if d.receipt != nil {
			d.receiptAt = 0
			d.receiptOpen = true
		} else {
			d.note = "No action receipt yet"
		}
	case "R":
		if !d.loading {
			d.loading = true
			return m, d.loadCmd()
		}
	case "x":
		if batchLayout && !d.batch.enabled {
			d.note = "Press b to enter batch mode first"
			break
		}
		if !d.loading {
			d.start("delete", "", visible)
		}
	case "t", "T":
		if batchLayout && !d.batch.enabled {
			d.note = "Press b to enter batch mode first"
			break
		}
		if d.loading {
			break
		}
		if len(d.marked(visible)) == 0 {
			d.note = "Mark at least one visible row first"
			break
		}
		d.editor, d.draft, d.note = "tag", "", ""
		if key == "T" {
			d.editor = "untag"
		}
	case "l", "f", "w":
		mode := map[string]string{"l": "rules", "f": "folders", "w": "journal"}[key]
		if !d.loading {
			d.dialog = workbenchDialog{mode: mode}
			d.note = ""
		}
	case "p":
		if m.width < workbenchPreviewSplit {
			d.previewOpen = !d.previewOpen
		} else {
			v := !d.previewWanted()
			d.previewOverride = &v
		}
	case "P":
		d.previewOpen = true
	case "?", ".":
		d.dialog = workbenchDialog{mode: "help"}
	}
	return m, nil
}
func facetFit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}
