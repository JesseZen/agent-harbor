package main

import (
	"charm.land/lipgloss/v2"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"sort"
	"strings"
)

func fdColor(role, v string) string {
	return paint(lipgloss.NewStyle().Foreground(lipgloss.Color(harborPalette[role])), v)
}
func fdStrong(role, v string) string {
	return paint(lipgloss.NewStyle().Foreground(lipgloss.Color(harborPalette[role])).Bold(true), v)
}
func fdRule(w int) string { return fdColor("border", strings.Repeat("─", max(w, 0))) }
func fdCursor(on bool) string {
	if on {
		return fdStrong("brand", "› ")
	}
	return "  "
}
func fdMark(v bool) string {
	if v {
		return fdColor("brand", "[×]")
	}
	return fdColor("muted", "[ ]")
}
func fdWindow(i, n, h int) (int, int) {
	start := min(max(0, i-h+1), max(0, n-h))
	return start, min(n, start+h)
}
func fdCat(s string) string {
	switch s {
	case "Active":
		return fdColor("ok", "● live")
	case "Unverified":
		return fdColor("warn", "? unverified")
	case "Archived":
		return fdColor("label", "▤ archived")
	}
	return fdColor("label", "○ stopped")
}
func fdShownTag(tag string) string { return fdColor("section", "#"+cleanUI(tag)) }
func (d *facetDesk) path(opts []facetOpt) string {
	v := []string{}
	if d.activeRule != "" {
		v = append(v, d.activeRule+" ·")
	}
	if d.project != "" {
		v = append(v, d.projectLabel(opts))
	}
	if d.status != "" {
		v = append(v, d.status)
	}
	if d.folder != "" {
		v = append(v, "Folder: "+workbenchFolderTitle(d.folder))
	}
	if d.tag != "" {
		v = append(v, "#"+d.tag)
	}
	if d.query != "" {
		v = append(v, "“"+d.query+"”")
	}
	if len(v) == 0 {
		return "All sessions"
	}
	return strings.Join(v, " ∩ ")
}
func fdPane(i int, name string, n int, active bool, w int) string {
	prefix := fmt.Sprintf("%d ", i+1)
	if active {
		prefix = "▸" + prefix
	}
	line := prefix + name
	right := fmt.Sprintf("%d", n)
	line = facetFit(line, max(1, w-len(right)-1)) + " " + right
	if active {
		return fdStrong("brand", line)
	}
	return fdStrong("text", line)
}
func (d *facetDesk) railLines(opts []facetOpt, w, h int) []string {
	lines, _ := d.facetRailPresentation(opts, w, h)
	return lines
}

func (d *facetDesk) facetRailPresentation(opts []facetOpt, w, h int) ([]string, []int) {
	index := []int{-1, -1}
	l := []string{fdPane(0, "Lenses", len(opts), d.pane == 0, w), fdRule(w)}
	type ent struct {
		heading string
		id      int
	}
	entries := []ent{}
	cur := 0
	group := ""
	for i, o := range opts {
		if group != o.kind {
			name := map[string]string{"all": "LIBRARY", "status": "STATUS", "project": "PROJECT", "tag": "YOUR LABELS", "folder": "FOLDERS"}[o.kind]
			entries = append(entries, ent{heading: name, id: -1})
			group = o.kind
		}
		if i == d.rail {
			cur = len(entries)
		}
		entries = append(entries, ent{id: i})
	}
	lo, hi := fdWindow(cur, len(entries), max(1, h-2))
	for _, e := range entries[lo:hi] {
		index = append(index, e.id)
		if e.id < 0 {
			l = append(l, fdColor("muted", e.heading))
			continue
		}
		o := opts[e.id]
		bullet := "  "
		if d.optOn(o) {
			bullet = fdColor("brand", "◆ ")
		}
		name := o.display
		if o.kind == "tag" {
			name = "#" + name
		}
		right := fmt.Sprint(o.count)
		l = append(l, fdCursor(d.pane == 0 && e.id == d.rail)+bullet+facetFit(name, max(0, w-5-len(right)))+" "+fdColor("label", right))
	}
	return l, index
}
func (d *facetDesk) resultLines(vis []sessionView, w, h int, hoverID string) []string {
	title := "Sessions"
	if d.layout == workbenchLayoutInbox {
		title = "Status lanes"
	}
	l := []string{fdPane(1, title, len(vis), d.pane == 1, w), fdRule(w)}
	if len(vis) == 0 {
		return append(l, "", "  No matches.", "  c Clear lenses")
	}
	col := w >= 51
	experimental := d.isBatchLayout()
	batch := experimental && d.batch.enabled
	rows, focus := d.listLines(vis)
	lo, hi := d.facetFinderWindow(focus, len(rows), max(1, h-2))
	for i := lo; i < hi; i++ {
		t := rows[i]
		if t.row < 0 {
			l = append(l, fdStrong("section", "  "+strings.ToUpper(t.group)))
			continue
		}
		row := vis[t.row]
		focused := d.pane == 1 && i == focus
		first := i == 0 || rows[i-1].row != t.row
		status := fdCat(facetClass(row))
		if !experimental {
			if !first {
				detail := facetProject(row) + " · " + facetID(row.ID)
				if !col {
					detail += " · " + ansi.Strip(status)
				}
				var labels []string
				for _, tag := range d.tags[row.ID] {
					labels = append(labels, fdShownTag(tag))
				}
				l = append(l, "      "+fdColor("label", detail)+" "+strings.Join(labels, " "))
				continue
			}
			mark := fdMark(d.marks[row.ID])
			if !facetTaggable(row) {
				mark = fdColor("muted", " · ")
			}
			name := facetTitle(row)
			if focused {
				name = fdStrong("text", name)
			}
			lead := fdCursor(focused) + mark + " "
			if col {
				l = append(l, lead+facetFit(name, w-20)+" "+status)
			} else {
				l = append(l, lead+facetFit(name, w-6))
			}
			continue
		}
		marked := batch && d.marks[row.ID]
		if batch && d.batch.finder != nil && d.batch.finder.dragged && d.batch.finder.span[row.ID] {
			marked = true
		}
		hover := hoverID == row.ID
		if !first {
			detail := facetProject(row) + " · " + facetID(row.ID)
			if !col {
				detail += " · " + ansi.Strip(status)
			}
			var labels []string
			for _, tag := range d.tags[row.ID] {
				labels = append(labels, fdShownTag(tag))
			}
			indent := 2
			if batch {
				indent = 6
			}
			l = append(l, facetBatchSurface(strings.Repeat(" ", indent)+facetBatchSecondary(detail, marked || hover)+" "+strings.Join(labels, " "), w, marked, hover))
			continue
		}
		lead := facetBatchCursor(focused)
		if batch {
			lead += facetBatchGlyph(marked, !facetTaggable(row)) + " "
		}
		name := facetBatchName(facetTitle(row), marked, focused)
		available := w - ansi.StringWidth(lead)
		line := lead + facetFit(name, available)
		if col {
			line = lead + facetFit(name, available-14) + " " + status
		}
		l = append(l, facetBatchSurface(line, w, marked, hover))
	}
	return l
}
func (d *facetDesk) basketLines(all, vis []sessionView, w, h int) []string {
	if d.isBatchLayout() && !d.batch.enabled {
		return []string{fdPane(2, "Basket", 0, d.pane == 2, w), fdRule(w), fdColor("label", "Selection is off."), "", fdStrong("brand", "b") + fdColor("label", "  Enter batch mode")}
	}
	picked := d.marked(all)
	visible := d.marked(vis)
	vset := map[string]bool{}
	for _, s := range visible {
		vset[s.ID] = true
	}
	l := []string{fdPane(2, "Basket", len(d.marks), d.pane == 2, w), fdRule(w), fdStrong("text", fmt.Sprintf("%d in view", len(visible))) + fdColor("muted", fmt.Sprintf(" · %d hidden", len(d.marks)-len(visible))), ""}
	if len(picked) == 0 {
		return append(l, fdColor("label", "No marks yet."), fdColor("label", "Space marks a safe row."))
	}
	lo, hi := fdWindow(facetClamp(d.tray, len(picked)), len(picked), max(1, (h-7)/2))
	for i := lo; i < hi; i++ {
		s := picked[i]
		state := "in view"
		if !vset[s.ID] {
			state = "hidden"
		}
		l = append(l, fdCursor(d.pane == 2 && d.tray == i)+fdColor("section", facetProject(s))+"  "+fdColor("label", state), "  "+facetTitle(s))
	}
	return append(l, "", fdColor("muted", "Hidden marks never act."))
}
func (d *facetDesk) reviewLines(w, h int) []string {
	name := workbenchReviewName(d.verb)
	if name == "" {
		name = d.verb
	}
	if d.label != "" {
		name += "  /  " + d.label
	}
	warning := "REVIEW ORGANIZATION"
	if d.verb == "delete" {
		warning = "REVIEW REMOVAL  /  VISIBLE MARKS ONLY"
	}
	l := []string{fdStrong("warn", warning), "", fdStrong("text", cleanUI(name)), fdColor("label", workbenchReviewImpact(d.verb))}
	if len(d.review) > 0 {
		l = append(l, fmt.Sprintf("%d reviewed · %d hidden marks excluded", len(d.review), d.reviewHidden))
	} else if len(d.approval.members) > 0 {
		l = append(l, fmt.Sprintf("%d exact ID(s) affected", len(d.approval.members)))
	}
	if d.reviewBlocked > 0 {
		l = append(l, fmt.Sprintf("%d protected excluded", d.reviewBlocked))
	}
	l = append(l, "")
	room := max(1, h-len(l)-3)
	if len(d.review) > 0 {
		lo, hi := fdWindow(d.reviewAt, len(d.review), max(1, room/2))
		for i := lo; i < hi; i++ {
			row := d.review[i]
			l = append(l, fdCursor(i == d.reviewAt)+fdStrong("text", facetTitle(row))+"  "+fdColor("section", facetProject(row)), "  "+fdColor("label", row.ID))
		}
	} else if len(d.approval.members) > 0 {
		lo, hi := fdWindow(d.reviewAt, len(d.approval.members), room)
		for i := lo; i < hi; i++ {
			l = append(l, fdCursor(i == d.reviewAt)+fdColor("label", d.approval.members[i]))
		}
	}
	l = append(l, "")
	if d.busy {
		l = append(l, fdColor("warn", "Applying only reviewed scope…"))
	} else {
		l = append(l, fdStrong("brand", "Enter / Esc Cancel")+"   "+fdStrong("warn", "y Confirm"))
	}
	return l
}
func (m harborModel) facetView() string {
	d := m.facets
	g := m.workbenchGeometry()
	w, hh := g.w, g.h
	all := m.sessions
	visible := d.list(all)
	vis := d.present(visible)
	hoverID := m.facetHoverID(vis)
	opts := d.opts(all)
	inside := len(d.marked(visible))
	top := []string{
		fdStrong("text", "SESSION DESK") + "   " + fdColor("section", "/ "+d.layoutName()),
		fdColor("label", "Lens  ") + fdStrong("section", d.path(opts)),
		fdRule(w),
	}
	switch {
	case d.receiptOpen && d.receipt != nil:
		r := d.receipt
		top = append(top, fdStrong("section", "ACTION RECEIPT  /  "+strings.ToUpper(r.verb)), fmt.Sprintf("%d completed · %d untouched", len(r.done), r.pendingCount()), "")
		items := []string{}
		for _, failure := range r.failed {
			id, msg, ok := strings.Cut(failure, " ")
			if ok && validID(id) {
				items = append(items, fdStrong("warn", "BLOCKED  ")+id)
				for _, line := range strings.Split(ansi.Wrap(cleanUI(msg), max(8, w-3), ""), "\n") {
					items = append(items, "   "+line)
				}
			} else {
				for _, line := range strings.Split(ansi.Wrap(cleanUI(failure), max(8, w-2), ""), "\n") {
					items = append(items, fdColor("warn", line))
				}
			}
		}
		for _, msg := range r.warnings {
			items = append(items, fdColor("warn", cleanUI(msg)))
		}
		for _, id := range r.done {
			items = append(items, fdColor("brand", "DONE     ")+id)
		}
		n := max(1, hh-len(top)-2)
		at := min(d.receiptAt, max(0, len(items)-n))
		top = append(top, items[at:min(len(items), at+n)]...)
		top = append(top, "", fdColor("label", "↑/↓ Scroll   Enter / Esc Return"))
	case d.review != nil:
		if d.verb == "delete" && !m.workbenchDeletionLegible() {
			top = append(top, fdStrong("warn", "Review paused"), "Resize to 42 × 18.", "Esc cancels. No records changed.")
		} else {
			top = append(top, d.reviewLines(w, hh-len(top))...)
		}
	case d.previewOpen:
		top = append(top, m.previewWorkbenchLines(w, max(1, hh-6), true)...)
		for len(top) < hh-2 {
			top = append(top, "")
		}
		top = append(top, fdColor("label", "↑/↓ Scroll   Esc Return · preview cannot edit sessions"))
	case d.dialog.mode != "" && d.editor == "":
		top = append(top, m.modalWorkbenchLines(w, hh-len(top))...)
	default:
		var cols [][]string
		var widths []int
		if g.compact {
			titles := []string{"1 Lenses", "2 Sessions", "3 Basket"}
			for i := range titles {
				if i == d.pane {
					titles[i] = fdStrong("brand", "▸"+titles[i])
				} else {
					titles[i] = fdColor("label", " "+titles[i])
				}
			}
			top = append(top, strings.Join(titles, "   "))
			switch d.pane {
			case 0:
				cols = [][]string{d.railLines(opts, w, g.body)}
			case 1:
				cols = [][]string{d.resultLines(vis, w, g.body, hoverID)}
			case 2:
				cols = [][]string{d.basketLines(all, visible, w, g.body)}
			}
			widths = []int{w}
		} else {
			right := d.basketLines(all, visible, g.c, g.body)
			if d.pane != 2 {
				if m.workbenchSidePreview() {
					right = m.previewWorkbenchLines(g.c, g.body, false)
				} else {
					right = d.workbenchFeaturePane(all, visible, g.c, g.body)
				}
			}
			cols = [][]string{d.railLines(opts, g.a, g.body), d.resultLines(vis, g.b, g.body, hoverID), right}
			widths = []int{g.a, g.b, g.c}
		}
		for y := 0; y < g.body; y++ {
			sl := make([]string, len(cols))
			for i, c := range cols {
				ss := ""
				if y < len(c) {
					ss = c[y]
				}
				sl[i] = facetFit(ss, widths[i])
			}
			top = append(top, strings.Join(sl, fdColor("border", " │ ")))
		}
		top = append(top, fdRule(w))
		if d.isBatchLayout() {
			if d.batch.enabled {
				if preview := d.facetFinderPreviewStats(); preview != "" {
					top = append(top, fdStrong("section", preview))
				} else {
					top = append(top, batchMarkStatus(len(d.marks), inside, w))
				}
			} else {
				top = append(top, fdStrong("brand", "b")+" "+fdColor("label", "Batch selection"))
			}
		} else {
			top = append(top, fdStrong("brand", fmt.Sprintf("%d marked", len(d.marks)))+fdColor("label", fmt.Sprintf("  /  %d visible · %d hidden", inside, max(0, len(d.marks)-inside))))
		}
		if d.editor != "" {
			n := map[string]string{"find": "Search", "tag": "Add label", "untag": "Remove label", "rule-create": "Name saved lens", "folder-create": "Name new folder"}[d.editor]
			top = append(top, fdStrong("brand", n+" › ")+cleanUI(d.draft)+"▏", fdColor("label", "Enter Apply / review   Esc Cancel"))
		} else if d.isBatchLayout() {
			if d.batch.enabled {
				top = append(top, fdColor("text", "Space toggle   Shift+↑↓ range   x review"),
					fdColor("label", "Drag to add a range   b/Esc exit batch"),
					fdColor("label", "/ search   t/T tags   1–3 panes   ? help"))
			} else {
				top = append(top, fdColor("text", "Enter open   / search   p preview"),
					fdColor("label", "l lenses   f folders   w journal"),
					fdColor("label", "s Settings   1–3 panes   c clear   ? help"))
			}
		} else {
			top = append(top, fdColor("text", "Space mark   x review   / search   t/T tags"),
				fdColor("label", "l lenses   f folders   w journal   p preview"),
				fdColor("label", "s Settings   1–3 panes   c clear   ? help"))
		}
		if d.loading {
			top = append(top, fdColor("label", "Loading organization data…"))
		} else if d.note != "" {
			if d.isBatchLayout() && d.batch.enabled {
				top = append(top, facetBatchNotice(d.note)...)
			} else {
				top = append(top, fdColor("warn", cleanUI(d.note)))
			}
		}
	}
	lines := make([]string, hh)
	for i := range lines {
		ss := ""
		if i < len(top) {
			ss = top[i]
		}
		lines[i] = " " + facetFit(ss, w) + " "
	}
	return strings.Join(lines, "\n")
}

// Sorted audit output uses complete stable IDs, not painted or shortened IDs.
func facetSortedIDs(rows []sessionView) []string {
	ids := []string{}
	for _, s := range rows {
		ids = append(ids, s.ID)
	}
	sort.Strings(ids)
	return ids
}
