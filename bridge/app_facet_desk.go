package main

import (
	tea "charm.land/bubbletea/v2"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Facet desk is a separate Sessions view. Marks live only in memory. Human
// labels are per-record organization, never a source of record identity.
type facetDesk struct {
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
	verb     string
	done     []string
	failed   []string
	warnings []string
	tags     map[string][]string
}

func newFacetDesk() *facetDesk {
	return &facetDesk{pane: 1, marks: map[string]bool{}, tags: map[string][]string{}}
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
func facetTrusted(s sessionView) bool {
	if !validID(s.ID) || s.External || s.DiscoveryWarning != "" || s.IdentityWarning != "" || s.Recovery == "needs_review" || s.StopRequested || retiredCodexIdentity(s.session) || recoveryConflict(s.session) || agyStatusConversationMismatch(s) != "" || s.Reason == missingConversationRecovery {
		return false
	}
	if !s.Started && s.Conversation == nil && s.CodexSessionID == "" {
		return true
	}
	if s.Conversation == nil || (s.Started && s.Recovery != "ready") {
		return false
	}
	ref := s.Conversation.Reference
	return completeRecoveryReference(s.CLI, ref) && validClientReference(s.CLI, ref) && (s.CLI != "codex" || (ref.Kind == "id" && validCodexID(ref.Value))) && queryReferenceCheck(s.session) == nil
}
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
func facetSafe(s sessionView) bool     { t := facetClass(s); return t == "Stopped" || t == "Archived" }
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
	q := strings.ToLower(d.query)
	for _, s := range all {
		if d.status != "" && d.status != facetClass(s) || d.project != "" && d.project != facetProjectKey(s) || d.tag != "" && !facetHas(d.tags[s.ID], d.tag) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.Name+" "+s.ID+" "+facetProject(s)+" "+strings.Join(d.tags[s.ID], " ")), q) {
			continue
		}
		out = append(out, s)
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
		return d.status == "" && d.project == "" && d.tag == "" && d.query == ""
	case "status":
		return d.status == f.value
	case "project":
		return d.project == f.value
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
		d.status, d.project, d.tag, d.query = "", "", "", ""
	case "status":
		d.status = v
	case "project":
		d.project = v
	case "tag":
		d.tag = v
	}
	d.at = 0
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
	root, e := bridgeHome()
	if e != nil {
		return facetResult{verb: "load", failed: []string{e.Error()}}
	}
	v, e := facetReadTags(root)
	if e != nil {
		return facetResult{verb: "load", failed: []string{e.Error()}}
	}
	return facetResult{verb: "load", tags: v}
}
func (d *facetDesk) start(verb, label string, vis []sessionView) {
	d.note = ""
	picked := d.marked(vis)
	d.reviewHidden = len(d.marks) - len(picked)
	d.reviewBlocked = 0
	targets := []sessionView{}
	ids := map[string]bool{}
	for _, v := range picked {
		if ids[v.ID] {
			d.note = "Duplicate session ID; refresh the list before acting."
			return
		}
		ids[v.ID] = true
		if (verb == "delete" && !facetSafe(v)) || (verb != "delete" && !facetTaggable(v)) {
			d.reviewBlocked++
			continue
		}
		targets = append(targets, v)
	}
	if len(targets) == 0 {
		d.note = "No actionable visible marks. Hidden and protected rows stay untouched."
		return
	}
	d.review = append([]sessionView(nil), targets...)
	d.verb, d.label, d.reviewAt = verb, label, 0
}
func facetRun(svc applicationService, rows []sessionView, verb, label string, tagFilter ...string) tea.Cmd {
	return func() tea.Msg {
		r := facetResult{verb: verb}
		ids := map[string]bool{}
		for _, v := range rows {
			if !validID(v.ID) || ids[v.ID] {
				r.failed = []string{"duplicate or invalid reviewed ID; no changes"}
				return r
			}
			ids[v.ID] = true
		}
		if verb != "delete" && verb != "tag" && verb != "untag" {
			r.failed = []string{"unknown operation; no changes"}
			return r
		}
		for _, seen := range rows {
			cur, e := svc.Get(seen.ID)
			if e == nil && ((verb == "delete" && (!facetSafe(seen) || !facetSafe(cur))) || (verb != "delete" && (!facetTaggable(seen) || !facetTaggable(cur))) || !sameSession(seen.session, cur.session) || seen.Name != cur.Name || !sameRuntimeTargetForView(cur, seen.Runtime, cur.Runtime)) {
				e = errors.New("changed or protected; review again")
			}
			removed := false
			if e == nil {
				root, err := bridgeHome()
				e = err
				if e == nil {
					tags, err := facetMutateTags(root, func(tags map[string][]string) (bool, error) {
						if len(tagFilter) > 0 && tagFilter[0] != "" && !facetHas(tags[seen.ID], tagFilter[0]) {
							return false, errors.New("label membership changed; review again")
						}
						if verb == "delete" {
							o := seen.Runtime
							if err := svc.Remove(sessionApproval{Session: seen.session, Observation: &o, Confirmed: true}); err != nil {
								return false, err
							}
							removed = true
							_, old := tags[seen.ID]
							delete(tags, seen.ID)
							return old, nil
						}
						return facetSetTags(tags, []sessionView{cur}, label, verb == "tag")
					})
					e = err
					if tags != nil {
						r.tags = tags
					}
				}
			}
			if removed && e != nil {
				r.warnings = append(r.warnings, facetID(seen.ID)+" removed; label cleanup failed")
				e = nil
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
func (m harborModel) facetApplyResult(r facetResult) (tea.Model, tea.Cmd) {
	d := m.facets
	if d == nil {
		return m, nil
	}
	if r.tags != nil {
		d.tags = r.tags
	}
	if r.verb == "load" {
		if len(r.failed) > 0 {
			d.note = "Labels unavailable: " + r.failed[0]
		}
		return m, nil
	}
	d.busy = false
	d.review = nil
	d.verb = ""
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
	d.note = fmt.Sprintf("%s: %d completed · %d skipped", r.verb, len(r.done), len(r.failed))
	if len(r.failed) > 0 {
		d.note += " · " + strings.Join(r.failed, "; ")
	}
	if len(r.warnings) > 0 {
		d.note += " · " + strings.Join(r.warnings, "; ")
	}
	return m, nil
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
			d.review = nil
			d.verb = ""
			d.note = "Cancelled · nothing changed"
		case "up", "k":
			d.reviewAt = facetClamp(d.reviewAt-1, len(d.review))
		case "down", "j":
			d.reviewAt = facetClamp(d.reviewAt+1, len(d.review))
		case "y":
			d.busy = true
			return m, facetRun(m.service, append([]sessionView(nil), d.review...), d.verb, d.label, d.tag)
		}
		return m, nil
	}
	if d.editor != "" {
		switch key {
		case "esc":
			d.editor, d.draft = "", ""
		case "enter":
			mode := d.editor
			if mode == "find" {
				d.query = d.draft
				d.at = 0
			} else {
				v, e := facetTagValue(d.draft)
				if e != nil {
					d.note = e.Error()
					return m, nil
				}
				d.start(mode, v, d.list(m.sessions))
			}
			d.editor, d.draft = "", ""
		case "backspace":
			r := []rune(d.draft)
			if len(r) > 0 {
				d.draft = string(r[:len(r)-1])
			}
		default:
			if k.Text != "" && utf8.RuneCountInString(d.draft) < 80 {
				d.appendInput(k.Text)
			}
		}
		return m, nil
	}
	vis := d.list(m.sessions)
	opts := d.opts(m.sessions)
	basket := d.marked(m.sessions)
	d.at = facetClamp(d.at, len(vis))
	d.rail = facetClamp(d.rail, len(opts))
	d.tray = facetClamp(d.tray, len(basket))
	switch key {
	case "esc":
		m.screen = "sessions"
		return m, nil
	case "tab":
		d.pane = (d.pane + 1) % 3
	case "shift+tab":
		d.pane = (d.pane + 2) % 3
	case "1":
		d.pane = 0
	case "2":
		d.pane = 1
	case "3":
		d.pane = 2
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
	case "enter", "space", " ":
		if d.pane == 0 && len(opts) > 0 {
			d.apply(opts[d.rail])
			d.pane = 1
			d.note = ""
		} else if d.pane == 1 && len(vis) > 0 {
			s := vis[d.at]
			if !facetTaggable(s) {
				d.note = facetClass(s) + " · protected, not marked"
				break
			}
			if d.marks[s.ID] {
				delete(d.marks, s.ID)
			} else {
				d.marks[s.ID] = true
			}
			d.note = ""
		} else if d.pane == 2 && len(basket) > 0 {
			delete(d.marks, basket[d.tray].ID)
		}
	case "/":
		d.editor = "find"
		d.draft = d.query
		d.note = ""
	case "c":
		d.apply(opts[0])
		d.note = "Filters cleared · basket unchanged"
	case "r":
		if d.receipt != nil {
			d.receiptAt = 0
			d.receiptOpen = true
		} else {
			d.note = "No action receipt yet"
		}
	case "x":
		d.start("delete", "", vis)
	case "t", "T":
		if len(d.marked(vis)) == 0 {
			d.note = "Mark at least one visible row first"
			break
		}
		d.editor = "tag"
		if key == "T" {
			d.editor = "untag"
		}
		d.draft = ""
		d.note = ""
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
