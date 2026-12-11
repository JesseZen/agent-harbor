package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Sessions keeps its native roster, cursor, search and action/recovery gates.
// This state only owns optional panels and the existing workbench organization.
type sessionsHomeFacetCache struct {
	first    *sessionView
	length   int
	revision uint64
	folder   string
	opts     []facetOpt
}

type sessionsHomeState struct {
	prefs        sessionsHomePreferences
	loaded       bool
	prefsReady   bool
	settings     *sessionsHomeEditor
	peek         string // temporary rail, right or preview; never saved
	tagBar       *homeTagBar
	revision     uint64
	loadingLabel string
	railCache    sessionsHomeFacetCache
	rowsShape    *sessionStructure
	rows         []sessionView
	peekFrom     int
}

type sessionsHomeEditor struct {
	draft  sessionsHomePreferences
	row    int
	saving bool
	err    string
}

type sessionsHomePrefsLoaded struct {
	prefs sessionsHomePreferences
	err   error
}
type sessionsHomePrefsSaved struct {
	prefs sessionsHomePreferences
	err   error
}

func (m *harborModel) enableSessionsHome() {
	m.home = &sessionsHomeState{prefs: defaultSessionsHomePreferences()}
	m.facets = newFacetDesk()
	m.facets.homeBound = true
	m.facets.loading = true
}

func (m harborModel) sessionsHome() bool { return m.home != nil && m.facets != nil }
func (m harborModel) onSessionsHome() bool {
	return m.sessionsHome() && m.screen == "sessions" && m.settings == nil
}

func (m *harborModel) beginSessionsHome() tea.Cmd {
	if !m.onSessionsHome() || m.home.loaded {
		return nil
	}
	m.home.loaded = true
	return tea.Batch(m.facets.loadCmd(), func() tea.Msg {
		root, err := bridgeHome()
		p := defaultSessionsHomePreferences()
		if err == nil {
			p, err = readSessionsHomePreferences(root)
		}
		return sessionsHomePrefsLoaded{p, err}
	})
}

func (m harborModel) homeBlocking() bool {
	if !m.onSessionsHome() {
		return false
	}
	d, h := m.facets, m.home
	return h.settings != nil || h.peek != "" || d.busy || d.review != nil || d.receiptOpen || d.editor != "" || d.dialog.mode != ""
}

func (m harborModel) homeOrgModal() bool {
	d := m.facets
	return d != nil && (d.busy || d.review != nil || d.receiptOpen || d.editor != "" || d.dialog.mode != "")
}

// Base archive selection and content search stay native. Lens/label/folder
// predicates are an additional intersection, never a second session list.
func (m harborModel) homeFilterRows(scoped []sessionView) []sessionView {
	if !m.sessionsHome() || m.facets.scope() == (workbenchSmartRule{}) {
		return scoped
	}
	d := m.facets
	out := make([]sessionView, 0, len(scoped))
	rule := d.scope()
	for _, row := range scoped {
		if workbenchRuleMatches(rule, row, d.tags[row.ID], d.folders.ByID[row.ID]) {
			out = append(out, row)
		}
	}
	return out
}

func (m harborModel) homeVisibleRecords() []sessionView {
	if !m.sessionsHome() {
		return nil
	}
	if shape := m.currentStructure(); shape != nil {
		if m.home.rowsShape != shape {
			records := make([]sessionView, 0, len(shape.rows))
			for _, row := range shape.rows {
				if row.source < 0 || row.detail > 0 && shape.extra[row.detail-1].search.Kind == sessionSearchAncestor {
					continue
				}
				records = append(records, m.sessions[row.source])
			}
			m.home.rowsShape, m.home.rows = shape, records
		}
		return m.home.rows
	}
	var records []sessionView
	for _, row := range m.visibleRows() {
		if row.Kind == sessionRowItem && row.Search.Kind != sessionSearchAncestor {
			records = append(records, row.View)
		}
	}
	return records
}

func (m harborModel) workbenchVisibleRecords() []sessionView {
	if m.onSessionsHome() {
		return m.homeVisibleRecords()
	}
	return m.facets.present(m.facets.list(m.sessions))
}

func (m *harborModel) homeApplyOpt(opt facetOpt) {
	prev := m.homeSelectionID()
	m.facets.apply(opt)
	m.facets.focusID = prev
	if opt.kind == "all" {
		m.archivedView = false
		m.setSearchQuery("")
	}
	if opt.kind == "status" {
		m.archivedView = m.facets.status == "Archived"
	}
	m.homeRefocus()
}

func (m *harborModel) homeRefocus() {
	prev := m.homeSelectionID()
	m.sessionStructure = nil
	m.searchFocus = ""
	m.input.Blur()
	m.mouseListScreen, m.uiFocus = "", "list"
	m.home.peek, m.facets.pane = "", 1
	m.selectionMissing = false
	m.cursor = 0
	m.keepSelectedID = ""
	if prev != "" && m.hasVisibleRowID(prev) {
		m.focusSessionRowID(prev)
	}
	m.syncHomeFocus()
}

func (m harborModel) homeSelectionID() string {
	if m.facets == nil {
		return ""
	}
	return m.facets.focusID
}

func (m *harborModel) syncHomeFocus() {
	if !m.onSessionsHome() {
		return
	}
	if row, ok := m.selected(); ok {
		m.facets.focusID = row.ID
		return
	}
	m.facets.focusID = ""
}

func (m harborModel) homeLeftContent() string {
	return string(m.home.prefs.LeftPanel)
}

func (m harborModel) homeActiveComponent() string {
	switch m.home.peek {
	case "filters":
		return string(homePanelFacets)
	case "basket":
		return "basket"
	case "left":
		return m.homeLeftContent()
	case "right":
		return m.homeRightContent()
	case "preview":
		return "preview"
	}
	switch m.facets.pane {
	case 0:
		return m.homeLeftContent()
	case 2:
		return m.homeRightContent()
	}
	return ""
}

func (m harborModel) homeRightContent() string {
	if !m.onSessionsHome() {
		return ""
	}
	d := m.facets
	switch m.home.prefs.Panel {
	case homeRightContext, homeRightPreview, homeRightBasket, homePanelFacets, homePanelRules, homePanelFolders, homePanelJournal:
		return string(m.home.prefs.Panel)
	}
	if d.batch.enabled {
		return "basket"
	}
	switch d.layout {
	case workbenchLayoutFacetPreview:
		return "preview"
	case workbenchLayoutLens:
		return string(homePanelRules)
	case workbenchLayoutInbox:
		return "folders"
	case workbenchLayoutJournal:
		return "journal"
	default:
		return "context"
	}
}

func (m harborModel) homeScopeText() string {
	d := m.facets
	parts := make([]string, 0, 7)
	if m.archivedView {
		parts = append(parts, "Archived")
	} else if d.status != "" {
		parts = append(parts, d.status)
	}
	if d.project != "" {
		parts = append(parts, d.projectLabel(m.homeRailOpts()))
	}
	if d.folder != "" {
		parts = append(parts, "Folder: "+workbenchFolderTitle(d.folder))
	}
	if d.tag != "" {
		parts = append(parts, "#"+cleanUI(d.tag))
	}
	if d.activeRule != "" {
		parts = append(parts, "Lens: "+cleanUI(d.activeRule))
	} else if d.query != "" {
		parts = append(parts, "Lens text: "+cleanUI(d.query))
	}
	if !m.home.prefs.Search && m.searchFocus != "sessions" && m.searchQuery() != "" {
		parts = append(parts, "Search: "+cleanUI(m.searchQuery()))
	}
	if len(parts) == 0 {
		return "Current sessions"
	}
	return strings.Join(parts, " · ")
}

func (e *sessionsHomeEditor) values() [5]string {
	search := "on demand"
	if e.draft.Search {
		search = "pinned"
	}
	return [5]string{string(e.draft.Left), string(e.draft.Right), search, string(e.draft.LeftPanel), string(e.draft.Panel)}
}

func (e *sessionsHomeEditor) change(direction int) {
	choices := homeLayoutChoices()
	if e.row < 0 || e.row >= len(choices) {
		return
	}
	opts := choices[e.row]
	at := max(0, slices.Index(opts, e.values()[e.row]))
	next := opts[(at+direction+len(opts))%len(opts)]
	switch e.row {
	case 0:
		e.draft.Left = sessionsHomeVisibility(next)
	case 1:
		e.draft.Right = sessionsHomeVisibility(next)
	case 2:
		e.draft.Search = next == "pinned"
	case 3:
		e.draft.LeftPanel = sessionsHomeComponent(next)
	case 4:
		e.draft.Panel = sessionsHomeComponent(next)
	}
	e.err = ""
}

func (m harborModel) homeLayoutInput(key string) (tea.Model, tea.Cmd) {
	e := m.home.settings
	if e.saving {
		return m, nil
	}
	switch key {
	case "esc", "=":
		m.home.settings = nil
	case "down", "j", "tab":
		e.row = (e.row + 1) % 5
	case "up", "k", "shift+tab":
		e.row = (e.row + 4) % 5
	case "left", "h":
		e.change(-1)
	case "right", "l", "space", " ":
		e.change(1)
	case "ctrl+r":
		e.draft, e.err = defaultSessionsHomePreferences(), ""
	case "enter", "ctrl+s":
		draft := e.draft
		if draft == m.home.prefs && m.home.loadingLabel == "" {
			m.home.settings = nil
			return m, nil
		}
		e.saving, e.err = true, ""
		return m, func() tea.Msg {
			root, err := bridgeHome()
			if err == nil {
				err = writeSessionsHomePreferences(root, draft)
			}
			return sessionsHomePrefsSaved{draft, err}
		}
	}
	return m, nil
}

func (m harborModel) homeLayoutPage() uiPage {
	p := newUIPage(m.width, m.height)
	p.title("Sessions · Layout")
	p.line("")
	e := m.home.settings
	choices := homeLayoutChoices()
	values := e.values()
	slot := 0
	for i := range choices {
		slot = max(slot, stepperValueWidth(values[i], choices[i]))
	}
	for i, label := range []string{"Left pane", "Right pane", "Search bar", "Left content", "Right content"} {
		id := fmt.Sprintf("home-layout:%d", i)
		p.controlRow(uiControlRow{ID: id, Label: label, Value: values[i], Segments: choices[i], SingleValue: true,
			Stepper: true, StepperWidth: slot, Cursor: e.row == i, ActivePane: true, Hovered: m.uiHover == id, ReadOnly: e.saving})
	}
	if e.err != "" {
		p.line(fdColor("warn", cleanUI(e.err)))
	} else if e.saving {
		p.line("Saving this layout…")
	}
	if !e.saving {
		p.shortcuts([]uiAction{
			{ID: "home-layout-save", Key: "enter", Label: "Save", Primary: true},
			{ID: "home-layout-defaults", Key: "ctrl+r", Label: "Defaults"},
			{ID: "home-layout-back", Key: "esc", Label: "Cancel"},
		}, "")
		p.Hint = "↑↓ Row · ←→ Change"
	}
	return p.finish(0)
}

func homeLayoutChoices() [5][]string {
	vis := []string{string(homeExpanded), string(homeCollapsed), string(homeHidden)}
	content := []string{string(homePanelFacets), string(homeRightContext), string(homeRightPreview), string(homeRightBasket), string(homePanelRules), string(homePanelFolders), string(homePanelJournal)}
	right := append(append([]string{}, content...), string(homeRightPreset))
	return [5][]string{vis, vis, {"pinned", "on demand"}, content, right}
}

func (m harborModel) homeLayoutClick(target string) (tea.Model, tea.Cmd) {
	switch target {
	case "home-layout-save":
		return m.homeLayoutInput("enter")
	case "home-layout-defaults":
		return m.homeLayoutInput("ctrl+r")
	case "home-layout-back":
		return m.homeLayoutInput("esc")
	}
	part, ok := strings.CutPrefix(target, "home-layout:")
	if !ok {
		return m, nil
	}
	raw, arrow, _ := strings.Cut(part, ":")
	i, err := strconv.Atoi(raw)
	if err != nil || i < 0 || i >= len(homeLayoutChoices()) {
		return m, nil
	}
	e := m.home.settings
	same := e.row == i
	e.row = i
	switch arrow {
	case "prev":
		e.change(-1)
	case "next":
		e.change(1)
	case "":
		if same {
			e.change(1)
		}
	}
	return m, nil
}

func (m *harborModel) openHomePeek(kind string) {
	if m.home.peek == "" {
		m.home.peekFrom = m.facets.pane
	}
	m.home.peek = kind
}

func (m *harborModel) restoreHomePeek() {
	from := m.home.peekFrom
	m.home.peek, m.facets.pane = "", 1
	g := m.sessionGeometry()
	if m.homePanelFocusAvailable(g, from) {
		m.facets.pane = from
	}
}

func (m harborModel) homeScopesChanged(before workbenchSmartRule, previousID string) harborModel {
	if before != m.facets.scope() {
		m.facets.focusID = previousID
		if before.Status != m.facets.status {
			m.archivedView = m.facets.status == "Archived"
		}
		m.homeRefocus()
	}
	return m
}

func (m harborModel) homeOrganizationKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	d := m.facets
	before, previousID, previousQuery := d.scope(), d.focusID, m.searchQuery()
	if k.String() == "y" && d.review != nil && !d.busy && len(d.review) > 0 {
		visible := m.homeVisibleRecords()
		for _, row := range d.review {
			if homeFindRecord(visible, row.ID) < 0 {
				d.closeReview()
				d.note = "Review canceled · a target left this Sessions view"
				return m, nil
			}
		}
	}
	n, cmd := m.facetKey(k)
	out := n.(harborModel)
	if d.scope() == before && d.focusID != previousID && d.focusID != "" {
		// Work Journal only jumps to a row in the same visible native projection.
		if out.hasVisibleRowID(d.focusID) {
			out.focusSessionRowID(d.focusID)
		}
		d.focusID = previousID
	}
	if before == d.scope() && previousQuery != out.searchQuery() {
		out.facets.focusID = previousID
		out.homeRefocus()
	}
	return out.homeScopesChanged(before, previousID), cmd
}

func (m harborModel) homeRailKey(key string) (tea.Model, tea.Cmd, bool) {
	d := m.facets
	opts := m.homeRailOpts()
	switch key {
	case "down", "j":
		d.rail = facetClamp(d.rail+1, len(opts))
	case "up", "k":
		d.rail = facetClamp(d.rail-1, len(opts))
	case "home":
		d.rail = 0
	case "end":
		d.rail = max(0, len(opts)-1)
	case "pgup":
		d.rail = facetClamp(d.rail-max(1, m.height-8), len(opts))
	case "pgdown":
		d.rail = facetClamp(d.rail+max(1, m.height-8), len(opts))
	case "enter", "space", " ":
		if len(opts) != 0 {
			m.homeApplyOpt(opts[facetClamp(d.rail, len(opts))])
		}
	case "esc", "1", "2":
		m.home.peek, d.pane = "", 1
	default:
		return m, nil, false
	}
	return m, nil, true
}

func (m harborModel) homeBeginSearch() (tea.Model, tea.Cmd) {
	m.home.peek, m.facets.pane = "", 1
	m.searchFocus = "sessions"
	m.input.CharLimit = sessionSearchCharLimit
	m.input.SetValue(m.searchQuery())
	m.input.CursorEnd()
	m.uiFocus = "search"
	return m, m.input.Focus()
}

func (m harborModel) homeSurfaceInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if !m.onSessionsHome() || m.servicePending {
		return m, nil, false
	}
	d, h := m.facets, m.home
	if h.tagBar != nil {
		return m.homeTagInput(msg)
	}
	key, isKey := msg.(tea.KeyPressMsg)
	if h.settings != nil {
		if isKey && key.String() == "ctrl+c" && !h.settings.saving {
			h.settings = nil
			return m, nil, true
		}
		if isKey {
			n, cmd := m.homeLayoutInput(key.String())
			return n, cmd, true
		}
		if click, ok := msg.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft && !h.settings.saving {
			target := m.cachedHitTarget(click.X, click.Y)
			n, cmd := m.homeLayoutClick(target)
			return n, cmd, true
		}
		if motion, ok := msg.(tea.MouseMotionMsg); ok {
			target := m.cachedHitTarget(motion.X, motion.Y)
			if field, found := strings.CutPrefix(target, "home-layout:"); found {
				row, _, _ := strings.Cut(field, ":")
				m.uiHover = "home-layout:" + row
			} else {
				m.uiHover = ""
			}
			return m, nil, true
		}
		_, mouse := msg.(tea.MouseMsg)
		return m, nil, mouse
	}
	if m.homeOrgModal() {
		if isKey {
			switch key.String() {
			case "ctrl+c":
				if !d.busy {
					if d.editor != "" {
						d.editor, d.draft = "", ""
					} else if d.review != nil {
						d.closeReview()
					} else {
						d.dialog, d.receiptOpen = workbenchDialog{}, false
					}
				}
				return m, nil, true

			}
			n, cmd := m.homeOrganizationKey(key)
			return n, cmd, true
		}
		if paste, ok := msg.(tea.PasteMsg); ok {
			if d.editor != "" {
				d.appendInput(paste.Content)
			}
			return m, nil, true
		}
		if click, ok := msg.(tea.MouseClickMsg); ok {
			if m.homeJournalOpen() {
				n, cmd := m.homeJournalClick(click)
				return n, cmd, true
			}
			n, cmd := m.facetClick(click)
			return n, cmd, true
		}
		if wheel, ok := msg.(tea.MouseWheelMsg); ok {
			n, cmd := m.facetWheel(wheel)
			return n, cmd, true
		}
		_, mouse := msg.(tea.MouseMsg)
		return m, nil, mouse
	}
	// Native live search owns printable input and its focus before shortcuts.
	if m.searchFocus == "sessions" {
		if click, ok := msg.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft {
			target := m.cachedHitTarget(click.X, click.Y)
			if strings.HasPrefix(target, "home:") {
				m.searchFocus = ""
				m.input.Blur()
				m.uiFocus = "list"
				return m.homeClick(target)
			}
		}
		return m, nil, false
	}
	if isKey {
		if m.facetFinderActive() {
			d.discardFinder("Drag canceled · selection unchanged")
			switch key.String() {
			case "esc", "x", "t", "T", "enter", " ", "space":
				return m, nil, true
			}
		}
		return m.homeKey(key)
	}
	if raw, delta, isWheel := wheelDelta(msg); isWheel {
		if m.facetFinderActive() {
			d.discardFinder("Drag canceled · viewport changed")
			return m, nil, true
		}
		component := m.homeActiveComponent()
		if h.peek == "" {
			g := m.sessionGeometry()
			x, y := raw.Mouse().X, raw.Mouse().Y
			switch {
			case y < g.top || y >= g.top+g.body:
				component = ""
			case g.rail >= homeRailMin && x >= 1 && x <= g.rail:
				component = m.homeLeftContent()
			case g.right >= homeRightMin && x >= g.centerX()+g.left+homePaneGap:
				component = m.homeRightContent()
			default:
				component = ""
			}
		}
		switch component {
		case "facets":
			d.rail = facetClamp(d.rail+delta, len(m.homeRailOpts()))
			return m, nil, true
		case "basket":
			d.tray = facetClamp(d.tray+delta, len(d.marks))
			return m, nil, true
		case "preview":
			m.preview.offset = clampScroll(m.preview.offset, -delta, max(0, len(m.preview.frame.lines)-1))
			return m, nil, true
		}
		if h.peek != "" {
			return m, nil, true
		}
	}
	switch v := msg.(type) {
	case tea.MouseClickMsg:
		if v.Button != tea.MouseLeft {
			return m, nil, h.peek != ""
		}
		if m.facetFinderActive() {
			d.discardFinder("Drag canceled · new pointer press")
		}
		page := m.mousePageState()
		target := page.target(v.X, v.Y)
		if h.peek != "" {
			return m.homePeekClick(v)
		}
		if strings.HasPrefix(target, "home:") {
			return m.homeClick(target)
		}
		if d.batch.enabled && (strings.HasPrefix(target, "session:") || strings.HasPrefix(target, "home-check:") || strings.HasPrefix(target, "fold:")) {
			rows := m.homeVisibleRecords()
			if hit := m.facetRowTarget(rows, v.X, v.Y); hit.at >= 0 {
				d.pane = 1
				d.newFinderGesture(rows, hit, m.workbenchGeometry(), v)
			} else {
				// A search-only ancestor can still be focused and inspected.
				id := target[strings.IndexByte(target, ':')+1:]
				if m.hasVisibleRowID(id) {
					m.focusSessionRowID(id)
				}
				d.note = "Search context only · not a batch target"
			}
			return m, nil, true
		}
		if d.pane != 1 && (strings.HasPrefix(target, "session:") || strings.HasPrefix(target, "fold:") || strings.HasPrefix(target, "toggle:")) {
			d.pane = 1
			if strings.HasPrefix(target, "session:") {
				m.focusSessionRowID(strings.TrimPrefix(target, "session:"))
				m.uiFocus = "list"
				return m, nil, true
			}
		}
	case tea.MouseMotionMsg:
		if m.facetFinderActive() {
			n, cmd := m.facetFinderMotion(m.homeVisibleRecords(), v)
			return n, cmd, true
		}
		if h.peek != "" {
			return m, nil, true
		}
	case tea.MouseReleaseMsg:
		if m.facetFinderActive() {
			n, cmd := m.facetFinderRelease(v)
			return n, cmd, true
		}
		return m, nil, h.peek != ""
	case facetFinderTick:
		if m.facetFinderActive() {
			n, cmd := m.facetFinderScroll(v)
			return n, cmd, true
		}
		return m, nil, true

	case tea.BlurMsg:
		d.discardFinder("Drag canceled · terminal focus lost")
		m.updateRowHover(m.screen, msg)
		return m, nil, true
	case tea.WindowSizeMsg:
		if m.facetFinderActive() && (v.Width != m.width || v.Height != m.height) {
			d.discardFinder("Drag canceled · window resized")
		}
	}
	return m, nil, false
}

func (m harborModel) homeKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd, bool) {
	key := k.String()
	d, h := m.facets, m.home
	if h.peek != "" || d.pane != 1 {
		switch key {
		case "x", "s", "e", "P", "A", "u", "d", "O", "L", "v", "i", "c", "t", "z", "Z":
			return m, nil, true
		}
	}
	if m.homeActiveComponent() == string(homePanelFacets) {
		if n, cmd, ok := m.homeRailKey(key); ok {
			return n, cmd, true
		}
	}
	if m.homeActiveComponent() == "basket" {
		if n, cmd, ok := m.homeBasketKey(key); ok {
			return n, cmd, true
		}
	}
	if h.peek != "" {
		switch key {
		case "esc", "ctrl+c":
			m.restoreHomePeek()
			return m, nil, true
		case "2":
			h.peek, d.pane = "", 1
			return m, nil, true
		case "enter":
			if m.homeActiveComponent() != "" {
				return m.homeOpenComponent(m.homeActiveComponent())
			}
			return m, nil, true
		case "up", "k":
			m.preview.offset = max(0, m.preview.offset-1)
			return m, nil, true
		case "down", "j":
			m.preview.offset++
			return m, nil, true
		}
	}
	switch key {
	case "q":
		if h.peek != "" || d.pane != 1 {
			h.peek, d.pane = "", 1
			return m, nil, true
		}
		if d.batch.enabled {
			m.homeToggleBatch()
			return m, nil, true
		}
		if !m.archivedView {
			n, cmd := m.closePopup()
			return n, cmd, true
		}
	case "esc":
		if d.pane != 1 {
			h.peek, d.pane = "", 1
			return m, nil, true
		}
		if d.batch.enabled {
			m.homeToggleBatch()
			return m, nil, true
		}
		if m.archivedView && d.status == "Archived" {
			d.status, d.activeRule = "", ""
		}
	case "=":
		if !h.prefsReady {
			d.note = "Layout preferences are loading"
			return m, nil, true
		}
		h.peek, d.pane = "", 1
		h.settings = &sessionsHomeEditor{draft: h.prefs}
		return m, nil, true
	case "/":
		n, cmd := m.homeBeginSearch()
		return n, cmd, true
	case "b":
		m.homeToggleBatch()
		return m, nil, true
	case "1", "2", "3":
		return m.homeFocus(byte(key[0]))
	case "tab", "shift+tab":
		g := m.sessionGeometry()
		panes := []byte{'2'}
		if m.homePanelFocusAvailable(g, 0) {
			panes = append([]byte{'1'}, panes...)
		}
		if m.homePanelFocusAvailable(g, 2) {
			panes = append(panes, '3')
		}
		from, delta := byte('1'+d.pane), 1
		if key == "shift+tab" {
			delta = len(panes) - 1
		}
		for i, pane := range panes {
			if pane == from {
				selection := panes[(i+delta)%len(panes)]
				h.peek, d.pane = "", int(selection-'1')
				return m, nil, true
			}
		}
		h.peek, d.pane = "", 1
		return m, nil, true
	case "p":
		if h.peek == "preview" {
			m.restoreHomePeek()
		} else {
			m.openHomePeek("preview")
			m.preview.offset = 0
		}
		return m, nil, true
	case "ctrl+p":
		if !m.archivedView {
			h.peek, d.pane, m.screen = "", 1, "profile-list"
			return m, m.loadProfiles(), true
		}
	case "F", "B":
		peek := map[string]string{"F": "filters", "B": "basket"}[key]
		if h.peek == peek {
			m.restoreHomePeek()
		} else {
			m.openHomePeek(peek)
		}
		return m, nil, true
	case "l", "f", "w":
		if !d.loading {
			h.peek = ""
			d.dialog, d.note = workbenchDialog{mode: map[string]string{"l": "rules", "f": "folders", "w": "journal"}[key]}, ""
		}
		return m, nil, true
	case "R":
		if !d.loading {
			d.loading = true
			return m, d.loadCmd(), true
		}
		return m, nil, true
	case "ctrl+r":
		if d.receipt != nil {
			d.receiptAt, d.receiptOpen = 0, true
		} else {
			d.note = "No batch receipt yet"
		}
		return m, nil, true
	case "C":
		m.homeApplyOpt(facetOpt{kind: "all"})
		d.activeRule = ""
		return m, nil, true
	case "g":
		if !m.archivedView && d.status != "Archived" {
			d.status, d.activeRule = "", ""
		}
	case "T":
		mode := homeFilterTag
		if d.batch.enabled {
			mode = homeRemoveTag
		}
		return m.openHomeTagBar(mode)
	case "t":
		if d.batch.enabled {
			return m.openHomeTagBar(homeAddTag)
		}
	case "x":
		if d.batch.enabled {
			if !d.loading {
				d.start("delete", "", m.homeVisibleRecords())
			}
			return m, nil, true
		}
	case "j", "down", "k", "up", "home", "end", "pgdown", "pgup":
		if d.batch.enabled && d.pane == 1 && h.peek == "" {
			delta := map[string]int{"j": 1, "down": 1, "k": -1, "up": -1, "home": -len(m.sessions) - 1, "end": len(m.sessions) + 1, "pgdown": max(1, m.height-8), "pgup": -max(1, m.height-8)}[key]
			m.moveSessionCursorWithScroll(delta)
			m.syncHomeFocus()
			rows := m.homeVisibleRecords()
			d.setBatchAnchor(rows, homeFindRecord(rows, d.focusID))
			return m, nil, true
		}
	case "space", " ", "shift+up", "shift+down", "enter":
		if d.batch.enabled && d.pane == 1 {
			rows := m.homeVisibleRecords()
			at := homeFindRecord(rows, d.focusID)
			switch key {
			case "enter":
				return m, nil, true
			case "space", " ":
				d.markBatchOne(rows, at)
			default:
				if at >= 0 {
					delta := 1
					if key == "shift+up" {
						delta = -1
					}
					to := facetClamp(at+delta, len(rows))
					d.markBatchRange(rows, to)
					m.focusSessionRowID(rows[to].ID)
					m.mouseListScreen = ""
				}
			}
			return m, nil, true
		}
	}
	if h.peek != "" {
		// "Global" commands above may switch overlays; underlying row actions
		// are intentionally not triggered while a drawer owns focus.
		return m, nil, true
	}
	if d.pane != 1 {
		switch key {
		case "enter":
			return m.homeOpenComponent(m.homeActiveComponent())
		case "up", "k":
			m.preview.offset = max(0, m.preview.offset-1)
		case "down", "j":
			m.preview.offset++
		default:
			return m, nil, false
		}
		return m, nil, true
	}
	return m, nil, false
}

func homeFindRecord(rows []sessionView, id string) int {
	for i := range rows {
		if rows[i].ID == id {
			return i
		}
	}
	return -1
}

func (m *harborModel) homeToggleBatch() {
	d := m.facets
	rows := m.homeVisibleRecords()
	d.at, d.pane, m.home.peek = max(0, homeFindRecord(rows, d.focusID)), 1, ""
	d.toggleBatch(rows)
	if d.batch.enabled && d.focusID == "" {
		d.setBatchAnchor(nil, -1)
	}
	m.uiFocus = "list"
}

func (m harborModel) homeFocus(which byte) (tea.Model, tea.Cmd, bool) {
	d, h := m.facets, m.home
	g := m.sessionGeometry()
	switch which {
	case '1':
		d.pane, h.peek = 0, ""
		if g.rail < homeRailMin {
			h.peek = "left"
		} else if !m.homePanelFocusAvailable(g, 0) {
			d.pane = 1
		}
	case '2':
		d.pane, h.peek = 1, ""
		m.mouseListScreen = ""
	case '3':
		d.pane, h.peek = 2, ""
		if g.right < homeRightMin {
			h.peek = "right"
		} else if !m.homePanelFocusAvailable(g, 2) {
			d.pane = 1
		}
	}
	m.uiFocus = "list"
	return m, nil, true
}

func (m harborModel) homeClick(target string) (tea.Model, tea.Cmd, bool) {
	switch target {
	case "home:rail":
		return m.homeFocus('1')
	case "home:right":
		return m.homeFocus('3')
	case "home:right-open":
		m.home.peek, m.facets.pane = "right", 2
		return m, nil, true
	case "home:left-action":
		return m.homeOpenComponent(m.homeLeftContent())
	case "home:right-action":
		return m.homeOpenComponent(m.homeRightContent())
	case "home:layout":
		return m.homeKey(fdKey("="))
	case "home:search":
		return m.homeKey(fdKey("/"))
	case "home:clear":
		return m.homeKey(fdKey("C"))
	case "home:batch":
		return m.homeKey(fdKey("b"))
	}
	var i int
	if _, err := fmt.Sscanf(target, "home:facet:%d", &i); err == nil {
		opts := m.homeRailOpts()
		if i >= 0 && i < len(opts) {
			m.facets.rail = i
			m.homeApplyOpt(opts[i])
		}
	}
	return m, nil, true
}

func (m harborModel) homeOpenComponent(component string) (tea.Model, tea.Cmd, bool) {
	switch component {
	case string(homePanelRules):
		return m.homeKey(fdKey("l"))
	case "folders":
		return m.homeKey(fdKey("f"))
	case "journal":
		return m.homeKey(fdKey("w"))
	case "context":
		return m.homeKey(fdKey("p"))
	case "facets":
		m.home.peek = "filters"
	case "basket":
		m.home.peek = "basket"
	}
	return m, nil, true
}

func (m harborModel) homeBasketKey(key string) (tea.Model, tea.Cmd, bool) {
	d := m.facets
	marks := d.marked(m.sessions)
	switch key {
	case "up", "k":
		d.tray = facetClamp(d.tray-1, len(marks))
	case "down", "j":
		d.tray = facetClamp(d.tray+1, len(marks))
	case "space", " ", "delete", "enter":
		if len(marks) > 0 {
			id := marks[facetClamp(d.tray, len(marks))].ID
			if key != "enter" {
				delete(d.marks, id)
			} else if homeFindRecord(m.homeVisibleRecords(), id) >= 0 {
				m.focusSessionRowID(id)
				d.pane, m.home.peek = 1, ""
			} else {
				d.note = "This mark is hidden · change the filter to jump to it"
			}
		}
	default:
		return m, nil, false
	}
	return m, nil, true
}

func (m harborModel) sessionsBatchActionLabel() string {
	if m.sessionsHome() {
		return "Batch"
	}
	return "Facet desk"
}

func (m harborModel) homePanelFocusAvailable(g sessionGeometry, pane int) bool {
	switch pane {
	case 0:
		return g.rail >= homeRailMin && m.homeLeftContent() != "context"
	case 2:
		return g.right >= homeRightMin && m.homeRightContent() != "context"
	default:
		return true
	}
}

func (m harborModel) homeContextGeometry(g sessionGeometry) sessionGeometry {
	if !m.onSessionsHome() {
		return g
	}
	isContext := func(kind string) bool { return kind == "context" || kind == "preview" }
	g.body = max(1, g.body-2)
	if g.right >= homeRightMin && isContext(m.homeRightContent()) {
		return g
	}
	if g.rail >= homeRightMin && isContext(m.homeLeftContent()) {
		g.right, g.split = g.rail, true
		return g
	}
	g.split = false
	return g
}
