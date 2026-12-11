package main

import (
	"fmt"

	"github.com/charmbracelet/x/ansi"
)

const workbenchPreviewSplit = 112

func (m harborModel) workbenchDeletionLegible() bool { return m.width >= 42 && m.height >= 18 }

func (d *facetDesk) previewWanted() bool {
	if d.previewOverride != nil {
		return *d.previewOverride
	}
	return d.layout == workbenchLayoutFacetPreview
}

// D groups rows but does not shrink or widen the filtered ID set.
func (d *facetDesk) present(filtered []sessionView) []sessionView {
	if d.layout != workbenchLayoutInbox {
		return filtered
	}
	var lanes [4][]sessionView
	order := map[string]int{"Unverified": 0, "Active": 1, "Stopped": 2, "Archived": 3}
	for _, row := range filtered {
		at := order[facetClass(row)]
		lanes[at] = append(lanes[at], row)
	}
	out := make([]sessionView, 0, len(filtered))
	for _, lane := range lanes {
		out = append(out, lane...)
	}
	return out
}

func (d *facetDesk) anchored(rows []sessionView) int {
	if d.focusID != "" {
		for i, row := range rows {
			if row.ID == d.focusID {
				return i
			}
		}
	}
	return facetClamp(d.at, len(rows))
}

func (d *facetDesk) reanchor(rows []sessionView) {
	d.at = d.anchored(rows)
	if len(rows) > 0 {
		d.focusID = rows[d.at].ID
	}
}

type workbenchGeometry struct {
	w, h, body, origin, a, b, c int
	compact                     bool
}

func (m harborModel) workbenchGeometry() workbenchGeometry {
	if m.onSessionsHome() {
		g := m.sessionGeometry()
		return workbenchGeometry{w: m.width - 2, h: m.height, a: g.centerX() - 1, b: g.left, c: g.right, body: g.body + 2, origin: g.top - 2}
	}
	w, h := max(16, m.width)-2, max(8, m.height)
	g := workbenchGeometry{w: w, h: h, body: max(2, h-10), origin: 3, compact: w < 78}
	if g.compact {
		g.origin++
		g.body = max(2, g.body-1)
		return g
	}
	g.a = min(25, max(17, w/5))
	g.c = min(28, max(19, w/4))
	if m.facets.layout == workbenchLayoutLens {
		g.a = min(23, w/5)
		g.c = min(35, max(22, w/3))
	}
	if m.facets.layout == workbenchLayoutInbox {
		g.c = min(25, max(19, w/4))
	}
	if m.facets.layout == workbenchLayoutJournal || m.workbenchSidePreview() {
		g.c = min(53, max(28, w/3))
	}
	g.b = w - g.a - g.c - 6
	return g
}

func (m harborModel) workbenchSidePreview() bool {
	d := m.facets
	return d != nil && m.width >= workbenchPreviewSplit && d.previewWanted() && d.pane != 2
}
func (m harborModel) workbenchPreviewVisible() bool {
	d := m.facets
	return m.screen == "facet-desk" && m.settings == nil && !m.servicePending && !m.suspended && m.refreshContext != nil && m.refreshContext.Err() == nil && d != nil && !d.busy && d.review == nil && !d.receiptOpen && d.dialog.mode == "" && d.editor == "" && (d.previewOpen || m.workbenchSidePreview())
}
func (m harborModel) workbenchPreviewSession() (sessionView, bool) {
	d := m.facets
	if d == nil {
		return sessionView{}, false
	}
	rows := d.present(d.list(m.sessions))
	if len(rows) == 0 {
		return sessionView{}, false
	}
	row := rows[d.anchored(rows)]
	if d.focusID != "" && d.focusID != row.ID {
		return sessionView{}, false
	}
	// Never use the generic live preview external allowance here.
	if row.External || !facetTrusted(row) {
		return sessionView{}, false
	}
	return row, true
}

func (m harborModel) previewWorkbenchLines(w, h int, overlay bool) []string {
	d := m.facets
	id, ok := m.workbenchPreviewSession()
	lines := []string{fdStrong("brand", "READ-ONLY PREVIEW"), fdRule(w)}
	if !ok {
		return append(lines, "No verified focused session.", fdColor("label", "Focus a managed session to inspect it."))
	}
	lines = append(lines, fdStrong("text", facetTitle(id)), fdColor("label", facetProject(id)+" · "+facetID(id.ID)))
	if d.marks[id.ID] {
		lines = append(lines, fdColor("brand", "Marked independently of this preview"))
	} else {
		lines = append(lines, fdColor("label", "Focus only · not marked"))
	}
	lines = append(lines, "")
	n := max(1, h-len(lines)-2)
	if m.preview.target.id != id.ID && m.preview.stoppedTarget.id != id.ID {
		_, why := targetForPreview(id)
		if why == "" {
			why = "Preview is not available here"
		}
		lines = append(lines, fdColor("label", why))
	} else if len(m.preview.frame.lines) == 0 {
		why := m.preview.message
		if why == "" {
			if m.preview.stoppedLoaded {
				why = "No saved terminal screen for this session"
			} else {
				why = "Checking focused session…"
			}
		}
		lines = append(lines, fdColor("label", why))
	} else {
		if m.preview.stoppedTarget.id == id.ID {
			stamp := m.preview.frame.capturedAt.Local().Format("Jan 2 · 15:04")
			lines = append(lines, fdColor("section", "Saved terminal · "+stamp))
		} else {
			lines = append(lines, fdColor("section", "Live terminal · verified"))
		}
		l := m.preview.frame.lines
		start := max(0, len(l)-n)
		if overlay {
			start = max(0, start-min(start, m.preview.offset))
		}
		for _, line := range l[start:min(len(l), start+n)] {
			lines = append(lines, facetFit(line, w))
		}
	}
	return lines
}

func (d *facetDesk) workbenchFeaturePane(all, vis []sessionView, w, h int) []string {
	var title, subtitle, hint string
	var entries []workbenchPick
	switch d.layout {
	case workbenchLayoutLens:
		title, subtitle, hint = "SAVED LENSES", "Rules follow new sessions", "l  Open lens library"
		entries = d.ruleEntries(all)
	case workbenchLayoutInbox:
		title, subtitle, hint = "FOLDERS", "Manual grouping, one folder per session", "f  Open folder library"
		entries = d.foldersFor(all)[1:]
	case workbenchLayoutJournal:
		title, subtitle, hint = "WORK JOURNAL", "Saved intent, never approval", "w  Open work journal"
		entries = d.journalEntries(all)
	default:
		return d.basketLines(all, vis, w, h)
	}
	lines := []string{fdStrong("section", title), fdRule(w), fdColor("label", subtitle), ""}
	for _, e := range entries[:min(len(entries), max(0, h-8))] {
		right := e.summary
		lines = append(lines, facetFit("  "+e.label, max(1, w-ansi.StringWidth(right)-1))+" "+fdColor("label", right))
	}
	if len(entries) == 0 {
		lines = append(lines, fdColor("label", "Nothing saved yet."))
	}
	return append(lines, "", fdStrong("brand", hint), fdColor("label", "3  Show current marks"))
}

func (m harborModel) modalWorkbenchLines(w, h int) []string {
	d := m.facets
	var title, sub, keys, empty string
	var items []workbenchPick
	switch d.dialog.mode {
	case "rules":
		title, sub = "SMART LENS LIBRARY", "Saved rules · matches update as sessions change"
		keys, empty = "Enter apply   n save current   e replace   d delete", "No saved lenses. Press n to name the current filter."
		items = d.ruleEntries(m.sessions)
	case "folders":
		title, sub = "SESSION FOLDERS", "One folder per record · dissolve never deletes records"
		keys, empty = "Enter filter   n create   m file marks   d dissolve", "No folders yet."
		items = d.foldersFor(m.sessions)
	case "journal":
		title, sub = "WORK JOURNAL", "Persistent intent only · staging requires an explicit key"
		keys, empty = "Enter jump   Space mark in view   a add   d remove", "Nothing saved. Use a to save visible marks for later."
		items = d.journalEntries(m.sessions)
	default:
		if d.isBatchLayout() {
			return []string{fdStrong("section", "FACET DESK · KEYBOARD & MOUSE"), "",
				"b          Batch mode; b/Esc leave without changes",
				"Enter      Open focused session outside batch",
				"Click      Select one row; its checkbox toggles one",
				"Drag       Preview an added range, then release",
				"Space      Toggle the focused row in batch",
				"Shift+↑↓   Select range; hidden rows never enter",
				"Shift-click if your terminal forwards Shift",
				"Modified click works only if the terminal forwards it",
				"x          Inspect exact visible marks before removal",
				"l / f / w  Lenses / folders / journal",
				"s Settings   / search   p preview   Esc Return"}
		}
		return []string{fdStrong("section", "SESSIONS WORKBENCH"), "", "1–3 / Tab    Focus lenses, sessions, basket", "Space        Mark by stable ID (cursor is not a mark)", "x            Review the visible marked records", "l / f / w    Smart lenses / folders / work journal", "s            Settings · choose a layout", "p            Toggle focused read-only preview", "P            Open focused read-only preview", "R            Reload organization data", "Esc          Return"}
	}
	lines := []string{fdStrong("section", title), fdColor("label", sub), fdRule(w)}
	if len(items) == 0 {
		lines = append(lines, "", fdColor("label", empty))
	}
	start, end := fdWindow(d.dialog.at, len(items), max(1, h-9))
	for i := start; i < end; i++ {
		item := items[i]
		name := cleanUI(item.label)
		if d.dialog.mode == "journal" {
			name = fmt.Sprintf("%02d  %s", i+1, name)
		}
		right := cleanUI(item.summary)
		lines = append(lines, fdCursor(i == d.dialog.at)+facetFit(name, w-ansi.StringWidth(right)-4)+"  "+fdColor("label", right))
	}
	lines = append(lines, "", fdColor("text", keys), fdColor("label", "↑/↓ Select   Esc Back"))
	if d.note != "" {
		lines = append(lines, fdColor("warn", cleanUI(d.note)))
	}
	return lines
}

type workbenchListLine struct {
	row   int
	group string
}

func (d *facetDesk) listLines(rows []sessionView) (lines []workbenchListLine, focus int) {
	prev := ""
	at := d.anchored(rows)
	for i, row := range rows {
		group := ""
		if d.layout == workbenchLayoutInbox {
			group = facetClass(row)
		}
		if d.layout == workbenchLayoutInbox && group != prev {
			lines = append(lines, workbenchListLine{row: -1, group: group})
		}
		if i == at {
			focus = len(lines)
		}
		lines = append(lines, workbenchListLine{row: i}, workbenchListLine{row: i})
		prev = group
	}
	return lines, focus
}

func (d *facetDesk) layoutName() string {
	return workbenchLayoutLabel(d.layout)
}

func workbenchReviewName(verb string) string {
	return map[string]string{"delete": "Remove session records", "tag": "Apply label", "untag": "Remove label", "file": "File reviewed sessions", "rule-create": "Save current filters as a lens", "rule-replace": "Replace this saved rule with current filters", "rule-drop": "Delete saved lens", "folder-create": "Create an empty folder", "folder-drop": "Dissolve folder", "journal-add": "Save visible marked IDs to journal", "journal-drop": "Remove saved intent"}[verb]
}

func workbenchReviewImpact(verb string) string {
	switch verb {
	case "delete":
		return "Harbor records only · client history stays"
	case "folder-drop":
		return "Affected IDs move to Unfiled · no records removed"
	case "journal-drop", "journal-add":
		return "Journal only · no permission to delete is saved"
	case "rule-create", "rule-replace", "rule-drop":
		return "Saved search rule only · no session records change"
	default:
		return "Organization only · no session records change"
	}
}
