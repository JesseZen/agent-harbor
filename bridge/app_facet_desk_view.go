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
	if d.project != "" {
		v = append(v, d.projectLabel(opts))
	}
	if d.status != "" {
		v = append(v, d.status)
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
			name := map[string]string{"all": "LIBRARY", "status": "STATUS", "project": "PROJECT", "tag": "YOUR LABELS"}[o.kind]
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
	return l
}
func (d *facetDesk) resultLines(vis []sessionView, w, h int) []string {
	l := []string{fdPane(1, "Sessions", len(vis), d.pane == 1, w), fdRule(w)}
	if len(vis) == 0 {
		return append(l, "", "  No matches.", "  c  Clear lenses")
	}
	col := w >= 52
	step := 2
	lo, hi := fdWindow(facetClamp(d.at, len(vis)), len(vis), max(1, (h-2)/step))
	for i := lo; i < hi; i++ {
		s := vis[i]
		can := facetTaggable(s)
		mark := fdMark(d.marks[s.ID])
		if !can {
			mark = fdColor("muted", " · ")
		}
		lead := fdCursor(d.pane == 1 && d.at == i) + mark + " "
		name := facetTitle(s)
		if d.pane == 1 && i == d.at {
			name = fdStrong("text", name)
		}
		status := fdCat(facetClass(s))
		if col {
			l = append(l, lead+facetFit(name, w-20)+" "+status)
		} else {
			l = append(l, lead+facetFit(name, w-6))
		}
		detail := facetProject(s) + "  " + facetID(s.ID)
		if !col {
			detail += "  " + ansi.Strip(status)
		}
		labels := []string{}
		for _, v := range d.tags[s.ID] {
			labels = append(labels, fdShownTag(v))
		}
		l = append(l, "      "+fdColor("label", detail)+" "+strings.Join(labels, " "))
	}
	return l
}
func (d *facetDesk) basketLines(all, vis []sessionView, w, h int) []string {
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
	name := map[string]string{"delete": "Remove session records", "tag": "Apply label", "untag": "Remove label"}[d.verb]
	if d.verb != "delete" {
		name += "  #" + d.label
	}
	l := []string{fdStrong("warn", "REVIEW  /  VISIBLE MARKS ONLY"), "", fdStrong("text", name), fmt.Sprintf("%d reviewed · %d hidden marks excluded", len(d.review), d.reviewHidden), fmt.Sprintf("%d protected excluded", d.reviewBlocked), ""}
	lo, hi := fdWindow(d.reviewAt, len(d.review), max(1, (h-10)/2))
	for i := lo; i < hi; i++ {
		s := d.review[i]
		l = append(l, fdCursor(i == d.reviewAt)+fdStrong("text", facetTitle(s))+"  "+fdColor("section", facetProject(s)), "  "+fdColor("label", s.ID))
	}
	l = append(l, "")
	if d.verb == "delete" {
		l = append(l, "Harbor records only. Client history stays.", fdColor("label", "Each ID checked again; changed rows are skipped."))
	}
	if d.busy {
		l = append(l, fdColor("warn", "Applying the reviewed IDs…"))
	} else {
		l = append(l, fdStrong("brand", "Enter / Esc  Cancel")+"     "+fdStrong("warn", "y  Confirm"))
	}
	return l
}
func (m harborModel) facetView() string {
	d := m.facets
	ww, hh := max(16, m.width), max(8, m.height)
	w := ww - 2
	all := m.sessions
	vis := d.list(all)
	opts := d.opts(all)
	inside := len(d.marked(vis))
	compact := w < 78
	body := max(2, hh-9)
	mid := fdStrong("text", "SESSION DESK") + "   " + fdColor("label", "/  Harbor")
	top := []string{mid, fdColor("label", "Lens  ") + fdStrong("section", d.path(opts)), fdRule(w)}
	if d.receiptOpen && d.receipt != nil {
		r := d.receipt
		top = append(top, fdStrong("section", "ACTION RECEIPT  /  "+strings.ToUpper(r.verb)), fmt.Sprintf("%d completed · %d skipped", len(r.done), len(r.failed)), "")
		items := []string{}
		for _, failure := range r.failed {
			id, msg, ok := strings.Cut(failure, " ")
			if ok {
				items = append(items, fdStrong("warn", "SKIPPED  ")+id)
				for _, line := range strings.Split(ansi.Wrap(cleanUI(msg), max(8, w-3), ""), "\n") {
					items = append(items, "   "+line)
				}
			} else {
				items = append(items, fdColor("warn", failure))
			}
		}
		for _, msg := range r.warnings {
			items = append(items, fdColor("warn", msg))
		}
		for _, id := range r.done {
			items = append(items, fdColor("brand", "DONE     ")+id)
		}
		n := max(1, hh-len(top)-2)
		at := min(d.receiptAt, max(0, len(items)-n))
		top = append(top, items[at:min(len(items), at+n)]...)
		top = append(top, "", fdColor("label", "↑/↓  Scroll     Enter / Esc  Return"))
	} else if d.review != nil {
		for _, v := range d.reviewLines(w, hh-5) {
			top = append(top, v)
		}
	} else {
		if compact {
			titles := []string{"1 Lenses", "2 Sessions", "3 Basket"}
			for j := range titles {
				if j == d.pane {
					titles[j] = fdStrong("brand", "▸"+titles[j])
				} else {
					titles[j] = fdColor("label", titles[j])
				}
			}
			top = append(top, strings.Join(titles, "   "))
			body--
		}
		cols := [][]string{}
		widths := []int{}
		if compact {
			switch d.pane {
			case 0:
				cols = append(cols, d.railLines(opts, w, body))
			case 1:
				cols = append(cols, d.resultLines(vis, w, body))
			case 2:
				cols = append(cols, d.basketLines(all, vis, w, body))
			}
			widths = []int{w}
		} else {
			a := min(24, max(17, w/5))
			c := min(28, max(19, w/4))
			b := w - a - c - 6
			cols = [][]string{d.railLines(opts, a, body), d.resultLines(vis, b, body), d.basketLines(all, vis, c, body)}
			widths = []int{a, b, c}
		}
		for row := 0; row < body; row++ {
			parts := []string{}
			for i, c := range cols {
				s := ""
				if row < len(c) {
					s = c[row]
				}
				parts = append(parts, facetFit(s, widths[i]))
			}
			top = append(top, strings.Join(parts, fdColor("border", " │ ")))
		}
		top = append(top, fdRule(w), fdStrong("brand", fmt.Sprintf("%d marked", len(d.marks)))+fdColor("label", fmt.Sprintf("  /  %d visible · %d hidden", inside, len(d.marks)-inside)))
		if d.editor != "" {
			n := map[string]string{"find": "Search", "tag": "Add label", "untag": "Remove label"}[d.editor]
			top = append(top, fdStrong("brand", n+" › ")+d.draft+"▏", fdColor("label", "Enter  Review / apply     Esc  Cancel"))
		} else {
			top = append(top, fdColor("text", "Space mark   / search   t/T label   x review"), fdColor("label", "1–3 panes   c clear   r receipt   Esc back"))
		}
		if d.note != "" {
			top = append(top, fdColor("warn", d.note))
		}
	}
	lines := []string{}
	for j := 0; j < hh; j++ {
		s := ""
		if j < len(top) {
			s = top[j]
		}
		lines = append(lines, " "+facetFit(s, w)+" ")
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
