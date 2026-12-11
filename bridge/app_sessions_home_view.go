package main

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	homeRailMin  = 17
	homeRightMin = 22
	homePaneGap  = 3
)

func (g sessionGeometry) centerX() int {
	if g.rail == 0 {
		return 1
	}
	return g.rail + homePaneGap + 1
}

func homeSessionColumns(width, body int, p sessionsHomePreferences) sessionGeometry {
	g := sessionGeometry{body: body, left: width, row: 2}
	if width < 76 || body < 11 {
		return g
	}
	switch p.Left {
	case homeExpanded:
		g.rail = min(25, max(18, width/5))
		if p.LeftPanel != homePanelFacets {
			g.rail = min(43, max(homeRightMin, width/4))
		}
	case homeCollapsed:
		g.rail = 10
	}
	if p.Right == homeCollapsed {
		g.right = 10
	} else if p.Right == homeExpanded && width >= 94 {
		g.right = min(49, max(27, width/3))
	}
	gap := func(w int) int {
		if w > 0 {
			return homePaneGap
		}
		return 0
	}
	if width-g.rail-gap(g.rail)-g.right-gap(g.right) < 34 {
		g.right = 0
	}
	g.left = width - g.rail - gap(g.rail) - g.right - gap(g.right)
	g.split = g.right >= homeRightMin
	if g.left >= 54 && g.split {
		g.row = 1
	}
	return g
}

func (m harborModel) homeHeaderBar(p *uiPage) {
	d := m.facets
	type hot struct{ key, label, action string }
	search := "Search"
	if m.home.prefs.Search {
		search = ""
	}
	buttons := []hot{{"1", "Left", "home:rail"}, {"3", "Right", "home:right"}, {"=", "Layout", "home:layout"}, {"/", search, "home:search"}}
	var row strings.Builder
	start := 1
	for _, b := range buttons {
		if b.label == "" {
			continue
		}
		chip := b.key + " " + b.label
		n := ansi.StringWidth(chip)
		if start+n > p.Width-1 {
			break
		}
		role := "label"
		if m.uiHover == b.action || (d.pane == 0 && b.action == "home:rail") || (d.pane == 2 && b.action == "home:right") {
			role = "brand"
		}
		p.hit(b.action, start, len(p.Lines), n, 1)
		row.WriteString(fdStrong("brand", b.key) + " " + fdColor(role, b.label) + "   ")
		start += n + 3
	}
	p.line(strings.TrimRight(row.String(), " "))
	scope := m.homeScopeText()
	if d.batch.enabled {
		scope += " · Batch"
	}
	if scope != "Current sessions" && p.Width >= 36 {
		// The active filters remain visible if the controls themselves are hidden.
		available := max(1, p.Width-2-8)
		p.hit("home:clear", available+1, len(p.Lines), 7, 1)
		p.line(facetFit(fdColor("label", scope), available) + fdStrong("brand", "C Clear"))
	} else {
		p.line(fdColor("label", scope))
	}
}

func (m harborModel) homeRailOpts() []facetOpt {
	cache := &m.home.railCache
	first, total := firstStructureView(m.sessions), len(m.sessions)
	if cache.opts != nil && cache.first == first && cache.length == total && cache.revision == m.home.revision && cache.folder == m.facets.folder {
		return cache.opts
	}
	opts := m.facets.opts(m.sessions)
	if len(opts) > 0 {
		opts[0].display = "Current sessions"
		opts[0].count -= m.archivedCount()
	}
	*cache = sessionsHomeFacetCache{first, total, m.home.revision, m.facets.folder, opts}
	return opts
}

func (m harborModel) homeRailLines(w, body int, p *uiPage, x, y, side int) []string {
	if w == 0 {
		return nil
	}
	target := map[int]string{1: "home:rail", 3: "home:right"}[side]
	p.hit(target, x, y, w, 1)
	if w < homeRailMin {
		return []string{fdStrong("section", fmt.Sprintf("%d Filters", side)), fdRule(w)}
	}
	d := *m.facets
	d.pane = -1
	if m.facets.pane == side-1 || m.homeActiveComponent() == "facets" && m.home.peek != "" {
		d.pane = 0
	}
	lines, visible := d.facetRailPresentation(m.homeRailOpts(), w, body)
	lines[0] = fdPane(side-1, "Lenses", len(m.homeRailOpts()), d.pane == 0, w)
	for line, item := range visible {
		if item >= 0 && line < body {
			p.hit(fmt.Sprintf("home:facet:%d", item), x, y+line, w, 1)
		}
	}
	return lines
}

func (m harborModel) homePanelLines(component string, side, w, body int, p *uiPage, x, y int) ([]string, int) {
	if w == 0 {
		return nil, 0
	}
	if component == "facets" {
		return m.homeRailLines(w, body, p, x, y, side), 0
	}
	target := map[int]string{1: "home:rail", 3: "home:right"}[side]
	p.hit(target, x, y, w, 1)
	heading := map[string]string{
		"preview": "Read-only preview", "basket": "Selection basket", string(homePanelRules): "Saved lenses",
		"folders": "Folders", "journal": "Work journal", "context": "Session context",
	}[component]
	if w < homeRightMin {
		compact := map[string]string{"preview": "Preview", "basket": "Basket", string(homePanelRules): "Lenses", "folders": "Folders", "journal": "Journal", "context": "Context"}[component]
		return []string{fdStrong("section", fmt.Sprintf("%d %s", side, compact)), fdRule(w)}, 0
	}
	role := "text"
	if m.facets.pane == side-1 {
		role = "brand"
	}
	area := sessionGeometry{right: w, body: max(4, body-2)}
	var lines []string
	maxScroll := 0
	open := "p Preview"
	switch component {
	case "preview":
		if row, ok := m.selectedRow(); ok && row.Kind == sessionRowItem {
			lines, maxScroll = m.previewPane(row, area)
		}
	case "basket":
		d := *m.facets
		if m.home.peek == "basket" || m.facets.pane == side-1 {
			d.pane = 2
		}
		lines = d.basketLines(m.sessions, m.homeVisibleRecords(), w, area.body)
		if len(lines) >= 2 {
			lines = lines[2:]
		}
		open = "B Open basket"
	case string(homePanelRules), "folders", "journal":
		d := *m.facets
		d.layout = map[string]workbenchLayout{string(homePanelRules): workbenchLayoutLens, "folders": workbenchLayoutInbox, "journal": workbenchLayoutJournal}[component]
		lines = d.workbenchFeaturePane(m.sessions, nil, w, area.body)
		if len(lines) >= 2 {
			lines = lines[2:]
		}
		open = map[string]string{string(homePanelRules): "l Open library", "folders": "f Open folders", "journal": "w Open journal"}[component]
	default:
		if row, found := m.selectedRow(); found {
			if row.Kind == sessionRowToggle {
				lines = m.renderTogglePreview(row, w)
			} else {
				lines = m.previewPaneHeader(row, area)
			}
		}
	}
	if side == 1 {
		p.hit("home:left-action", x, y+1, w, 1)
	} else {
		p.hit("home:right-action", x, y+1, w, 1)
	}
	if len(lines) == 0 {
		lines = []string{fdColor("label", "Focus a session to inspect it.")}
	}
	return append([]string{fdStrong(role, fmt.Sprintf("%d %s", side, heading)), fdColor("label", open)}, lines...), maxScroll
}

func (m harborModel) homeRightLines(g sessionGeometry, p *uiPage) ([]string, int) {
	return m.homePanelLines(m.homeRightContent(), 3, g.right, g.body, p, g.centerX()+g.left+homePaneGap, g.top)
}

func (m harborModel) homeOverlayLayout() uiPage {
	if m.home.settings != nil {
		return m.homeLayoutPage()
	}
	d := m.facets
	p := newUIPage(m.width, m.height)
	w, h := m.width-2, m.height
	p.title("Sessions · " + d.layoutName())
	p.line(fdColor("label", m.homeScopeText()))
	p.line(fdRule(w))
	if m.homeOrgModal() {
		switch {
		case d.receiptOpen:
			// Receipt rendering is shared verbatim with the existing review path.
			for _, line := range strings.Split(m.facetView(), "\n") {
				p.line(line)
			}
			return p.finish(0)
		case d.review != nil:
			if d.verb == "delete" && !m.workbenchDeletionLegible() {
				p.line(fdStrong("warn", "Review paused · resize to 42 × 18"))
				p.Hint = "Esc Cancel · nothing changed"
				return p.finish(0)
			}
			for _, line := range d.reviewLines(w, h-3) {
				p.line(line)
			}
			return p.finish(0)
		case d.editor != "":
			label := map[string]string{"tag": "Add label", "untag": "Remove label", "rule-create": "Name saved lens", "folder-create": "Name new folder"}[d.editor]
			p.line(fdStrong("section", label))
			p.line("  " + cleanUI(d.draft) + "▏")
			if d.note != "" {
				p.line(fdColor("warn", cleanUI(d.note)))
			}
			p.Hint = "Enter Review · Esc Cancel"
			return p.finish(0)
		case d.dialog.mode == "tags":
			p.line(fdStrong("section", "SESSION TAGS"))
			if s, ok := m.selected(); ok {
				p.line(fdStrong("text", facetTitle(s)) + fdColor("label", " · "+facetProject(s)+" · "+facetID(s.ID)))
				for _, tag := range d.tags[s.ID] {
					p.line("  " + fdShownTag(tag))
				}
				if len(d.tags[s.ID]) == 0 {
					p.line(fdColor("label", "No tags on this session."))
				}
			}
			p.Hint = "a Add label · d Remove label · Esc Return"
			return p.finish(0)
		default:
			for _, line := range m.modalWorkbenchLines(w, h-3) {
				p.line(line)
			}
			return p.finish(0)
		}
	}
	component := m.homeActiveComponent()
	if m.home.peek == "preview" {
		p.line(fdStrong("section", "READ-ONLY PREVIEW"))
		if row, ok := m.selectedRow(); ok && row.Kind == sessionRowItem {
			lines, _ := m.previewPane(row, sessionGeometry{right: w, body: max(4, h-6), split: true})
			for _, line := range lines {
				p.line(line)
			}
		} else {
			p.line("Focus a session to open its preview.")
		}
		p.Hint = "↑↓ Scroll · Esc Back to Sessions"
	} else {
		side := 3
		if m.home.peek == "left" || m.home.peek == "filters" {
			side = 1
		}
		lines, _ := m.homePanelLines(component, side, w, max(4, h-5), &p, 1, len(p.Lines))
		for _, line := range lines {
			p.line(line)
		}
		switch component {
		case "facets":
			p.Hint = "↑↓ Focus · Enter Apply · Esc Back to Sessions"
		case "basket":
			p.Hint = "↑↓ Focus · Space Unmark · Enter Jump · Esc Back"
		default:
			p.Hint = "↑↓ Scroll · Enter Open · Esc Back to Sessions"
		}
	}
	return p.finish(0)
}

func (m harborModel) homePeekClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd, bool) {
	target := m.homeOverlayLayout().uiPageState.target(msg.X, msg.Y)
	if strings.HasPrefix(target, "home:facet:") || target == "home:right-action" || target == "home:left-action" {
		return m.homeClick(target)
	}
	return m, nil, true
}
