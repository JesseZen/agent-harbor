package main

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func uiKey(key string) tea.KeyPressMsg {
	switch key {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEsc}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "ctrl+s":
		return tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	case "ctrl+r":
		return tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}
	case "ctrl+z":
		return tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "ctrl+g":
		return tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl}
	case "ctrl+u":
		return tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	case "ctrl+o":
		return tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl}
	case "delete":
		return tea.KeyPressMsg{Code: tea.KeyDelete}
	}
	return tea.KeyPressMsg{Text: key}
}
func navigationKey(key tea.KeyPressMsg) tea.KeyPressMsg {
	switch key.String() {
	case "h":
		return uiKey("left")
	case "j":
		return uiKey("down")
	case "k":
		return uiKey("up")
	case "l":
		return uiKey("right")
	}
	return key
}

func (m harborModel) archivedActionLabel() string {
	if n := m.archivedCount(); n > 0 {
		return fmt.Sprintf("Archived (%d)", n)
	}
	return "Archived"
}

func (m harborModel) collapseActionLabel() string {
	if m.width < 55 {
		return "Collapse"
	}
	return "Collapse group"
}

func (m harborModel) sessionActions(more bool) []uiAction {
	if m.archivedView {
		if !more {
			actions := []uiAction{{ID: "action:r", Label: "Refresh", Key: "r"}}
			if _, ok := m.selected(); ok {
				return append([]uiAction{
					{ID: "action:i", Label: "Details", Key: "enter"},
					{ID: "action:u", Label: "Unarchive", Key: "u", Primary: true},
					{ID: "action:x", Label: "Remove record", Key: "x"},
					{ID: "more", Label: "More…", Key: "."},
					{ID: "action:esc", Label: "Back", Key: "esc"},
				}, actions...)
			}
			return append(actions, uiAction{ID: "action:esc", Label: "Back", Key: "esc"})
		}
		actions := []uiAction{}
		if _, ok := m.selected(); ok {
			actions = append(actions,
				uiAction{ID: "action:i", Label: "Details", Key: "i"},
				uiAction{ID: "action:u", Label: "Unarchive", Key: "u", Primary: true},
				uiAction{ID: "action:x", Label: "Remove record", Key: "x"},
			)
		}
		return append(actions, uiAction{ID: "back", Label: "Back", Key: "esc"})
	}

	actions := []uiAction{{ID: "action:n", Label: "New session", Key: "n", Primary: true}, {ID: "action:r", Label: "Refresh", Key: "r"}}
	if row, ok := m.selectedRow(); ok && row.Kind == sessionRowToggle {
		if !more {
			toggle := []uiAction{{ID: "action:enter", Label: row.ToggleLabel(), Key: "enter", Primary: true}}
			if row.Expanded {
				toggle = append(toggle, uiAction{ID: "action:z", Label: m.collapseActionLabel(), Key: "z"})
			}
			return append(toggle, actions...)
		}
		moreActions := []uiAction{{ID: "action:enter", Label: row.ToggleLabel(), Key: "enter", Primary: true}}
		if n := m.archivedCount(); n > 0 {
			moreActions = append(moreActions, uiAction{ID: "action:g", Label: m.archivedActionLabel(), Key: "g"})
		}
		return append(moreActions, uiAction{ID: "back", Label: "Back", Key: "esc"})
	}
	s, ok := m.selected()
	if !ok {
		showCLIs := len(m.visibleRows()) == 0 && !m.selectionMissing
		if !more {
			if showCLIs {
				actions = append(actions, uiAction{ID: "action:c", Label: "CLI clients", Key: "c"})
			}
			if n := m.archivedCount(); n > 0 {
				actions = append(actions, uiAction{ID: "action:g", Label: m.archivedActionLabel(), Key: "g"})
			}
			return actions
		}
		moreActions := []uiAction{}
		if showCLIs {
			moreActions = append(moreActions, uiAction{ID: "action:c", Label: "CLI clients", Key: "c"})
		}
		moreActions = append(moreActions, uiAction{ID: "action:g", Label: m.archivedActionLabel(), Key: "g"})
		return append(moreActions, uiAction{ID: "back", Label: "Back", Key: "esc"})
	}
	label := "Check recovery"
	switch s.Runtime.Presence {
	case "observed":
		label = "Enter terminal"
	case "not_started":
		label = "Start session"
	case "historical_exit", "confirmed_exit":
		label = "Resume conversation"
	}
	if s.Runtime.Presence != "observed" && recoveryConflict(s.session) {
		if sessionHasRecoverableConflictChoice(s) {
			label = "Choose recovery target"
		} else {
			label = "Check recovery"
		}
	}
	if s.External {
		label = "Enter terminal"
	}
	if m.width < 50 {
		label = map[string]string{"Enter terminal": "Terminal", "Start session": "Start", "Resume conversation": "Resume", "Choose recovery target": "Choose target", "Check recovery": "Recovery"}[label]
	}
	reason := s.DiscoveryWarning
	main := []uiAction{{ID: "action:enter", Label: label, Key: "enter", Primary: true, Disabled: reason}, {ID: "action:i", Label: "Details", Key: "i"}, {ID: "more", Label: "More…", Key: "."}}
	changeModel := uiAction{ID: "action:O", Label: "Change model", Key: "O"}
	if !more {
		if claudeMagpieSession(s.session) && canOpenSessionOptions(s) {
			main = append(main, changeModel)
		}
		return append(main, actions...)
	}
	actions = []uiAction{{ID: "action:i", Label: "Details", Key: "i"}}
	if !s.External {
		pinLabel := "Pin"
		if s.Pinned {
			pinLabel = "Unpin"
		}
		actions = append(actions,
			uiAction{ID: "action:e", Label: "Rename", Key: "e"},
		)
		if canOpenSessionOptions(s) {
			if claudeMagpieSession(s.session) {
				actions = append(actions, changeModel)
			} else {
				actions = append(actions, uiAction{ID: "action:O", Label: "Options", Key: "O"})
			}
		}
		actions = append(actions,
			uiAction{ID: "action:x", Label: "Remove record", Key: "x"},
			uiAction{ID: "action:P", Label: pinLabel, Key: "P"},
			uiAction{ID: "action:A", Label: "Archive", Key: "A", Disabled: archiveBlockReason(s)},
		)
		if s.Running || s.Runtime.Presence == "observed" {
			actions = append(actions, uiAction{ID: "action:s", Label: "Stop process", Key: "s"})
		}
		if !s.Running && s.Runtime.Presence != "observed" {
			if _, err := savedReferenceForReview(s.session); err == nil {
				actions = append(actions, uiAction{ID: "action:v", Label: "Review saved", Key: "v"})
			}
			if s.HerdrPane != "" {
				actions = append(actions, uiAction{ID: "action:c", Label: "Inspect previous shell", Key: "c"})
			}
		}
	}
	actions = append(actions, uiAction{ID: "action:g", Label: m.archivedActionLabel(), Key: "g"})
	return append(actions, uiAction{ID: "back", Label: "Back", Key: "esc"})
}
func (m harborModel) sessionsTitle() string {
	if len(m.profiles) > 1 && m.activeProfile != nil {
		return "⚓ Harbor · " + m.profileShortLabel(m.activeProfile)
	}
	return "⚓ Harbor"
}
func (m harborModel) sessionsHeader() uiPage {
	p := newUIPage(m.width, m.height)
	if m.archivedView {
		p.title("Archived")
		p.shortcuts([]uiAction{{ID: "action:r", Label: "Refresh", Key: "r"}}, m.uiFocus)
		p.search(m.searchQuery(), "Search archived sessions or content", m.searchFocus == "sessions", m.input)
		return p
	}
	p.line(paint(fg("brand"), m.sessionsTitle()))
	p.tabs("sessions", m.uiHover, m.uiFocus)
	p.shortcuts([]uiAction{{ID: "action:n", Label: "New session", Key: "n", Primary: true}, {ID: "action:r", Label: "Refresh", Key: "r"}}, m.uiFocus)
	p.search(m.searchQuery(), "Search sessions, projects or content", m.searchFocus == "sessions", m.input)
	return p
}
func (m harborModel) sessionsFooter(p *uiPage) {
	if m.searchFocus == "sessions" {
		p.Actions = nil
		p.Hint = m.sessionsHint()
		return
	}
	if m.archivedView {
		if _, ok := m.selected(); ok {
			p.shortcuts([]uiAction{
				{ID: "action:i", Label: "Details", Key: "enter"},
				{ID: "action:u", Label: "Unarchive", Key: "u", Primary: true},
				{ID: "action:x", Label: "Remove record", Key: "x"},
				{ID: "more", Label: "More…", Key: "."},
				{ID: "action:esc", Label: "Back", Key: "esc"},
			}, m.uiFocus)
		} else {
			p.shortcut(uiAction{ID: "action:esc", Label: "Back", Key: "esc"}, m.uiFocus == "action:esc")
		}
		p.Hint = m.sessionsHint()
		return
	}
	if row, ok := m.selectedRow(); ok {
		if row.Kind == sessionRowToggle {
			p.shortcut(uiAction{ID: "action:enter", Label: row.ToggleLabel(), Key: "enter", Primary: true}, m.uiFocus == "action:enter")
			if row.Expanded {
				p.shortcut(uiAction{ID: "action:z", Label: m.collapseActionLabel(), Key: "z"}, m.uiFocus == "action:z")
			}
		} else {
			p.shortcuts(m.sessionActions(false)[:3], m.uiFocus)
			if !m.flatSessions && m.filter == "" && row.Tree.HasChildren {
				foldLabel := "Fold"
				if row.Tree.Collapsed {
					foldLabel = "Expand"
				}
				p.shortcut(uiAction{ID: "action:space", Label: foldLabel, Key: "space"}, m.uiFocus == "action:space")
			}
			if _, expanded := m.currentGroupExpanded(); expanded {
				p.shortcut(uiAction{ID: "action:z", Label: m.collapseActionLabel(), Key: "z"}, m.uiFocus == "action:z")
			}
			if m.width-2 >= sessionsSplitWidth {
				p.shortcut(uiAction{ID: "action:o", Label: "Context", Key: "o"}, m.uiFocus == "action:o")
				if m.hasSessionHierarchy() || m.flatSessions {
					viewLabel := "Flat"
					if m.flatSessions {
						viewLabel = "Tree"
					}
					p.shortcut(uiAction{ID: "action:t", Label: viewLabel, Key: "t"}, m.uiFocus == "action:t")
				}
				if !row.View.External {
					pinLabel := "Pin"
					if row.View.Pinned {
						pinLabel = "Unpin"
					}
					p.shortcut(uiAction{ID: "action:P", Label: pinLabel, Key: "P"}, m.uiFocus == "action:P")
					if archiveBlockReason(row.View) == "" {
						p.shortcut(uiAction{ID: "action:A", Label: "Archive", Key: "A"}, m.uiFocus == "action:A")
					}
				}
			}
		}
	}
	if m.archivedCount() > 0 {
		p.shortcut(uiAction{ID: "action:g", Label: m.archivedActionLabel(), Key: "g"}, m.uiFocus == "action:g")
	}
	p.Hint = m.sessionsHint()
}

type sessionGeometry struct {
	body, top, left, right, row int
	split                       bool
}

func (g sessionGeometry) wheelRegion(mouse tea.MouseMsg, width int) mouseWheelRegion {
	event := toUIMouseEvent(mouse)
	if event.Kind != uiMouseWheel || event.Y < g.top || event.Y >= g.top+g.body || event.X < 1 || event.X > width-2 {
		return wheelOutside
	}
	if !g.split || event.X <= g.left {
		return wheelList
	}
	if event.X >= g.left+3 {
		return wheelDetail
	}
	return wheelOutside
}

const sessionsSplitWidth = 90

func sessionColumns(width, body int) sessionGeometry {
	g := sessionGeometry{body: body, left: width, row: 2}
	if width >= sessionsSplitWidth && body >= 12 {
		g.split = true
		g.row = 1
		g.left = max(32, (width-2)*35/100)
		g.right = width - g.left - 2
	}
	return g
}

func (m harborModel) sessionGeometry() sessionGeometry {
	return m.sessionsGeometryFor(m.sessionsHeader())
}

func (m harborModel) sessionsGeometryFor(header uiPage) sessionGeometry {
	m.sessionsFooter(&header)
	top := len(header.Lines)
	body := m.height - top - len(header.shortcutBar().Lines) - 1
	g := sessionColumns(max(1, m.width-2), max(1, body))
	g.top = top
	return g
}

type sessionListEntry struct {
	isHeader     bool
	isToggle     bool
	title, meta  string
	groupID      string
	expanded     bool
	hidden       int
	index        int
	view         sessionView
	tree         sessionTreeMeta
	match        sessionSearchMatchKind
	top          int
	height       int
	firstInGroup bool
}

func (m harborModel) sessionListPlan(geometry sessionGeometry) ([]sessionListEntry, int, int) {
	bodyH, rowH := geometry.body, geometry.row
	groups := m.sessionDisplayGroups()
	if len(groups) == 0 {
		return nil, 0, 0
	}
	count := len(groups)
	for _, g := range groups {
		count += len(g.Rows)
	}
	entries := make([]sessionListEntry, 0, count)
	top, flatIdx := 0, 0
	for _, g := range groups {
		entries = append(entries, sessionListEntry{
			isHeader: true,
			title:    g.Title,
			meta:     g.Meta,
			groupID:  g.ID,
			top:      top,
			height:   1,
		})
		top++
		for i, r := range g.Rows {
			if r.Kind == sessionRowToggle {
				entries = append(entries, sessionListEntry{
					isToggle:     true,
					title:        r.GroupTitle,
					groupID:      r.GroupID,
					expanded:     r.Expanded,
					hidden:       r.Hidden,
					index:        flatIdx,
					top:          top,
					height:       1,
					firstInGroup: i == 0,
				})
				top++
				flatIdx++
				continue
			}
			height := rowH
			if r.Tree.Active && flatIdx != m.cursor {
				height = 1
			}
			entries = append(entries, sessionListEntry{
				height:       height,
				index:        flatIdx,
				groupID:      r.GroupID,
				view:         r.View,
				tree:         r.Tree,
				match:        r.Search.Kind,
				top:          top,
				firstInGroup: i == 0,
			})
			top += height
			flatIdx++
		}
	}
	totalLines := top
	maxScroll := max(0, totalLines-bodyH)
	if m.mouseListScreen == m.screen && m.mouseListStart >= 0 {
		return entries, totalLines, clampScroll(m.mouseListStart, 0, maxScroll)
	}
	_, itemBottom, preferredTop, ok := m.sessionEntryBounds(entries, bodyH)
	if !ok {
		return entries, totalLines, 0
	}
	scrollTop := 0
	if itemBottom > bodyH {
		scrollTop = itemBottom - bodyH
	}
	if scrollTop > preferredTop && preferredTop+bodyH >= itemBottom {
		scrollTop = preferredTop
	}
	scrollTop = clampScroll(scrollTop, 0, maxScroll)
	if rowH == 2 && bodyH >= rowH {
		for _, entry := range entries {
			if entry.height == 2 && entry.top+1 == scrollTop && itemBottom <= entry.top+bodyH {
				scrollTop = entry.top
				break
			}
		}
	}
	return entries, totalLines, scrollTop
}

func (m harborModel) sessionEntryBounds(entries []sessionListEntry, bodyH int) (itemTop, itemBottom, preferredTop int, ok bool) {
	flatCount := 0
	for _, e := range entries {
		if !e.isHeader {
			flatCount++
		}
	}
	if flatCount == 0 {
		return 0, 0, 0, false
	}
	cursor := clampScroll(m.cursor, 0, flatCount-1)
	for _, e := range entries {
		if !e.isHeader && e.index == cursor {
			h := e.height
			top := e.top
			bottom := e.top + h
			pref := top
			if e.firstInGroup && bodyH >= h+1 {
				pref = top - 1
			}
			return top, bottom, pref, true
		}
	}
	return 0, 0, 0, false
}

func (m harborModel) currentSessionScroll(g sessionGeometry, entries []sessionListEntry, totalLines int) int {
	maxScroll := max(0, totalLines-g.body)
	if m.mouseListScreen == m.screen && m.mouseListStart >= 0 {
		return clampScroll(m.mouseListStart, 0, maxScroll)
	}
	if hits, ok := m.hitCache.lookup(m.screen, m.width, m.height); ok {
		for _, hit := range hits {
			if !strings.HasPrefix(hit.ID, "session:") && !strings.HasPrefix(hit.ID, "toggle:") {
				continue
			}
			for _, e := range entries {
				if e.isHeader {
					continue
				}
				id := "session:" + e.view.ID
				if e.isToggle {
					id = "toggle:" + e.groupID
				}
				if id == hit.ID {
					return clampScroll(e.top-(hit.Y-g.top), 0, maxScroll)
				}
			}
		}
	}
	if m.mouseListStart > 0 {
		return clampScroll(m.mouseListStart, 0, maxScroll)
	}
	_, _, scrollTop := m.sessionListPlan(g)
	return scrollTop
}

func (m *harborModel) moveSessionCursorWithScroll(delta int) {
	g := m.sessionGeometry()
	entries, totalLines, _ := m.sessionListPlan(g)
	currentScroll := m.currentSessionScroll(g, entries, totalLines)

	oldID := m.searchSelectedID()
	m.selectionMissing = false
	m.moveSessionCursor(delta)
	if m.searchSelectedID() != oldID {
		m.detailScroll = 0
	}

	g = m.sessionGeometry()
	entries, totalLines, _ = m.sessionListPlan(g)
	maxScroll := max(0, totalLines-g.body)
	itemTop, itemBottom, preferredTop, ok := m.sessionEntryBounds(entries, g.body)
	if !ok {
		m.mouseListStart = 0
		m.mouseListScreen = ""
		return
	}
	clampedCurrent := clampScroll(currentScroll, 0, maxScroll)
	nextScroll := clampedCurrent
	if preferredTop < nextScroll {
		nextScroll = preferredTop
	} else if itemBottom > nextScroll+g.body {
		if g.body < itemBottom-itemTop {
			nextScroll = itemTop
		} else {
			nextScroll = itemBottom - g.body
		}
	}
	nextScroll = clampScroll(nextScroll, 0, maxScroll)
	if nextScroll != clampedCurrent && g.row == 2 && g.body >= g.row {
		for _, entry := range entries {
			if entry.height == 2 && entry.top+1 == nextScroll && itemBottom <= entry.top+g.body {
				nextScroll = entry.top
				break
			}
		}
	}
	m.mouseListStart = nextScroll
	m.mouseListScreen = m.screen
}

func sessionProjectShort(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	base := filepath.Base(filepath.Clean(dir))
	if base == "." || base == string(osPathSep) {
		return cleanUI(dir)
	}
	return cleanUI(base)
}

const osPathSep = filepath.Separator

func renderTreePrefix(meta sessionTreeMeta, row uiRowStyle) (string, int) {
	marker := paint(row.style("text"), row.marker())
	if !meta.Active {
		return marker, 2
	}
	ascii := asciiUI()
	if meta.Depth == 0 {
		if !meta.HasChildren {
			return marker + paint(row.style("text"), "  "), 4
		}
		glyph := "▾ "
		if meta.Collapsed {
			glyph = "▸ "
		}
		if ascii {
			if meta.Collapsed {
				glyph = "> "
			} else {
				glyph = "v "
			}
		}
		role := "value"
		if row.cursor {
			role = "text"
		}
		return marker + paint(row.style(role), glyph), 4
	}
	branch := "├─ "
	if meta.IsLastChild {
		branch = "└─ "
	}
	if meta.HasChildren {
		if meta.Collapsed {
			if meta.IsLastChild {
				branch = "└▸ "
			} else {
				branch = "├▸ "
			}
		} else {
			if meta.IsLastChild {
				branch = "└▾ "
			} else {
				branch = "├▾ "
			}
		}
	}
	if ascii {
		if meta.HasChildren {
			if meta.Collapsed {
				if meta.IsLastChild {
					branch = "`> "
				} else {
					branch = "|> "
				}
			} else if meta.IsLastChild {
				branch = "`v "
			} else {
				branch = "|v "
			}
		} else if meta.IsLastChild {
			branch = "`- "
		} else {
			branch = "|- "
		}
	}
	if meta.Depth == 1 {
		return marker + paint(row.style("muted"), "  "+branch), 7
	}
	pipe := "   "
	if meta.Depth1HasMore {
		pipe = "│  "
		if ascii {
			pipe = "|  "
		}
	}
	if meta.Depth == 2 {
		return marker + paint(row.style("muted"), "  "+pipe+branch), 10
	}
	deep := " ↳ "
	if meta.HasChildren {
		if meta.Collapsed {
			deep = " ▸ "
		} else {
			deep = " ▾ "
		}
	}
	if ascii {
		if meta.HasChildren {
			if meta.Collapsed {
				deep = " > "
			} else {
				deep = " v "
			}
		} else {
			deep = " > "
		}
	}
	return marker + paint(row.style("muted"), "  "+pipe+deep), 10
}

// treeFoldHitSpan returns the 0-based cell offset and width of the visible fold
// glyph (▾/▸) inside a parent row so fold clicks only target the glyph itself.
func treeFoldHitSpan(meta sessionTreeMeta) (int, int) {
	switch {
	case meta.Depth == 0:
		return 2, 2
	case meta.Depth == 1:
		return 5, 2
	default:
		return 8, 2
	}
}

func renderCollapsedRollup(rollup sessionRollup, row uiRowStyle) string {
	if rollup.Total <= 0 {
		return ""
	}
	ascii := asciiUI()
	total := fmt.Sprintf("+%d", rollup.Total)
	var urgent string
	switch {
	case rollup.Blocked > 0:
		g := "◆"
		if ascii {
			g = "!"
		}
		urgent = paint(row.style("bad"), fmt.Sprintf("%s%d", g, rollup.Blocked))
	case rollup.Attention > 0:
		g := "⚠"
		if ascii {
			g = "!"
		}
		urgent = paint(row.style("warn"), fmt.Sprintf("%s%d", g, rollup.Attention))
	case rollup.Working > 0:
		g := "◐"
		if ascii {
			g = "~"
		}
		st := row.style("warn")
		if !colorOff() {
			st = st.Foreground(workingOrange(0))
		}
		urgent = paint(st, fmt.Sprintf("%s%d", g, rollup.Working))
	}
	if urgent != "" {
		return paint(row.style("text"), " ") + urgent + paint(row.style("muted"), " "+total)
	}
	return paint(row.style("muted"), " "+total)
}

func sessionObserverAlerts(s sessionView, row uiRowStyle) string {
	if s.Runtime.Presence != "observed" {
		return ""
	}
	parts := make([]string, 0, 2)
	if (s.Runtime.Activity == "idle" || s.Runtime.Activity == "done") && s.Runtime.BackgroundActivity != "" {
		bg := cleanUI(s.Runtime.BackgroundActivity)
		if asciiUI() {
			bg = strings.TrimSpace(strings.TrimPrefix(bg, "⧗"))
			bg = "~" + bg
		}
		parts = append(parts, paint(row.style("warn"), bg))
	}
	if !s.External && s.CLI == "codex" && s.CodexStatus != nil {
		warnings := evalCodexSidebarWarnings(s.CodexStatus)
		if v := warnings["ctx_crit"]; v != "" {
			parts = append(parts, paint(row.style("bad"), v))
		} else if v := warnings["ctx_warn"]; v != "" {
			parts = append(parts, paint(row.style("warn"), v))
		}
		if v := warnings["quota_crit"]; v != "" {
			parts = append(parts, paint(row.style("bad"), v))
		} else if v := warnings["quota_warn"]; v != "" {
			parts = append(parts, paint(row.style("warn"), v))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return paint(row.style("text"), " ") + strings.Join(parts, paint(row.style("muted"), " · "))
}

func (m harborModel) renderSessionPrimaryLine(entry sessionListEntry, row uiRowStyle, width int, wide bool, suffix string) string {
	s := entry.view
	meta := entry.tree
	icon, word := m.sessionIndicator(s, row, !wide)
	badge, role := sessionStatusBadge(s)
	diag := ""
	if badge != "" && (wide && (badge != "Pending ID" || s.CLI == claudeClient) || !wide && badge != sessionWord(s)) {
		diag = paint(row.style(role), " ["+badge+"]")
	}
	rollup := ""
	if meta.Active && meta.HasChildren && meta.Collapsed && meta.Rollup.Total > 0 {
		rollup = renderCollapsedRollup(meta.Rollup, row)
	}
	alerts := sessionObserverAlerts(s, row)
	buildRight := func(withRollup, withAlerts bool) string {
		r := ""
		if withRollup && rollup != "" {
			r = rollup
		}
		if withAlerts && alerts != "" {
			r += alerts
		}
		if !wide && word != "" {
			r += paint(row.style("text"), " ") + word
		}
		return r + diag
	}
	prefix, prefixW := renderTreePrefix(meta, row)
	pinPrefix := ""
	if !s.External && s.Pinned {
		pinPrefix = "📌 "
	}
	pinW := ansi.StringWidth(pinPrefix)
	right := buildRight(true, true)
	space := width - prefixW - 2 - ansi.StringWidth(right)
	if alerts != "" && space-pinW < 8 {
		right = buildRight(true, false)
		space = width - prefixW - 2 - ansi.StringWidth(right)
	}
	if rollup != "" && space-pinW < 6 {
		right = buildRight(false, false)
		space = width - prefixW - 2 - ansi.StringWidth(right)
	}
	space = max(1, space)
	if pinW >= space {
		pinPrefix = ""
		pinW = 0
	}
	rolePrefix := ""
	if meta.Active && s.Role != "" {
		candidate := "@" + cleanUI(s.Role) + " "
		if space-pinW-ansi.StringWidth(candidate) >= 8 {
			rolePrefix = candidate
		}
	}
	roleW := ansi.StringWidth(rolePrefix)
	nameSpace := max(1, space-pinW-roleW)
	suffix = ansi.Truncate(suffix, max(0, nameSpace-2), "…")
	name := cleanUI(s.Name)
	label := ""
	const contentLabel = " · content"
	if entry.match == sessionSearchContent && ansi.StringWidth(name+suffix+contentLabel) <= nameSpace {
		label = contentLabel
		nameSpace -= ansi.StringWidth(label)
	}
	name = ansi.Truncate(name, max(1, nameSpace-ansi.StringWidth(suffix)), "…") + suffix
	lead := prefix + icon + paint(row.style("text"), " ")
	if pinPrefix != "" {
		lead += paint(row.style("text"), pinPrefix)
	}
	query := ""
	if entry.match == sessionSearchMetadata {
		query = m.searchQuery()
	}
	if rolePrefix != "" {
		roleStyle := row.style("section")
		if row.cursor {
			roleStyle = row.style("text")
		}
		lead += highlightSearch(paint(roleStyle, rolePrefix), query)
	}
	nameStyle := row.style("text")
	if meta.Active && meta.HasChildren {
		nameStyle = nameStyle.Bold(true)
	}
	nameText := ansi.Truncate(name, nameSpace, "…")
	padding := strings.Repeat(" ", max(0, nameSpace-ansi.StringWidth(nameText)))
	if label == "" {
		return lead + highlightSearch(paint(nameStyle, nameText+padding), query) + right
	}
	return lead + paint(nameStyle, nameText) + paint(row.style("muted"), label) + paint(nameStyle, padding) + right
}

func (m harborModel) renderSessionToggleLine(entry sessionListEntry, row uiRowStyle, width int) string {
	glyph := "▸"
	label := fmt.Sprintf("Show %d more", entry.hidden)
	if entry.expanded {
		glyph = "▾"
		label = "Show less"
	}
	role := "value"
	if row.cursor {
		role = "text"
	}
	lead := paint(row.style(role), row.marker()+glyph+" ")
	return lead + row.line(label, role, max(1, width-4))
}

func (m harborModel) renderTogglePreview(row sessionRow, width int) []string {
	title := cleanUI(row.GroupTitle) + " · "
	detail := "Press Enter to expand this group."
	if row.Expanded {
		title += "expanded"
		detail = "Press Enter or z to collapse this group."
	} else {
		title += fmt.Sprintf("%d hidden", row.Hidden)
	}
	return []string{
		paint(fg("text").Bold(true), ansi.Truncate(title, width, "…")),
		paint(fg("muted"), ansi.Truncate(detail, width, "…")),
	}
}

func (m harborModel) renderSessionSecondaryLine(s sessionView, row uiRowStyle, width int) string {
	return m.renderSessionSecondaryLineIndented(s, row, width, 4)
}

func (m harborModel) renderSessionSecondaryLineForEntry(entry sessionListEntry, row uiRowStyle, width int) string {
	indent := 4
	if entry.tree.Active {
		switch {
		case entry.tree.Depth == 0:
			indent = 6
		case entry.tree.Depth == 1:
			indent = 7
		default:
			indent = 8
		}
		indent = min(indent, max(1, width-8))
	}
	return m.renderSessionSecondaryLineIndented(entry.view, row, width, indent)
}

func (m harborModel) renderSessionSecondaryLineIndented(s sessionView, row uiRowStyle, width, indent int) string {
	type segment struct{ text, role string }
	parts := make([]segment, 0, 4)
	if proj := sessionProjectShort(s.WorkingDirectory); proj != "" {
		parts = append(parts, segment{proj, "value"})
	}
	if cli := cleanUI(s.CLI); cli != "" {
		parts = append(parts, segment{cli, clientRole(s.CLI)})
	}
	if !s.External {
		conn := "Native"
		if s.Mode == "magpie" {
			conn = "Magpie"
		}
		if claudeMagpieSession(s.session) {
			conn += " · " + cleanUI(s.InstanceID)
		}
		parts = append(parts, segment{conn, "muted"})
		if !claudeMagpieSession(s.session) && (len(m.profiles) > 1 || s.Profile == nil) {
			parts = append(parts, segment{cleanUI(m.profileShortLabel(s.Profile)), "muted"})
		}
		if s.Mode == "magpie" && s.MagpieModel != "" {
			parts = append(parts, segment{cleanUI(s.MagpieModel), "muted"})
		}
	}
	if claudeMagpieSession(s.session) && !s.External {
		required := indent
		for _, part := range parts {
			required += ansi.StringWidth(part.text) + 2
		}
		if required-2 > width {
			parts = []segment{
				{cleanUI(s.CLI), clientRole(s.CLI)},
				{cleanUI(s.InstanceID), "muted"},
				{cleanUI(s.MagpieModel), "muted"},
			}
		}
	}
	var b strings.Builder
	used := indent
	b.WriteString(paint(row.style("value"), strings.Repeat(" ", indent)))
	for i, part := range parts {
		if used >= width {
			break
		}
		if i > 0 {
			if used+2 >= width {
				break
			}
			b.WriteString(paint(row.style("value"), "  "))
			used += 2
		}
		avail := width - used
		if i == 0 && part.role == "value" {
			reserve := ansi.StringWidth(cleanUI(s.CLI)) + 2
			if !s.External {
				reserve += 8
			}
			if !s.External && s.Profile == nil {
				reserve += min(12, ansi.StringWidth(m.profileShortLabel(nil))) + 2
			}
			avail = max(1, avail-reserve)
		}
		text := ansi.Truncate(part.text, avail, "…")
		w := ansi.StringWidth(text)
		if w == 0 {
			continue
		}
		b.WriteString(paint(row.style(part.role), text))
		used += w
	}
	if used < width {
		b.WriteString(paint(row.style("value"), strings.Repeat(" ", width-used)))
	}
	return b.String()
}

func (m harborModel) sessionsLayout() uiPage {
	if m.screen == "sessions-more" {
		p := newUIPage(m.width, m.height)
		if m.archivedView {
			p.title("Archived")
		} else {
			p.line(paint(fg("brand"), m.sessionsTitle()))
			p.tabs("sessions", m.uiHover, m.uiFocus)
		}
		if s, ok := m.selected(); ok {
			p.line("Actions for " + cleanUI(s.Name))
		} else if row, ok := m.selectedRow(); ok && row.Kind == sessionRowToggle {
			p.line("Actions for " + cleanUI(row.GroupTitle))
		}
		for _, a := range m.sessionActions(true) {
			p.shortcut(a, m.uiFocus == a.ID)
		}
		p.Hint = "↑↓/jk actions · ? help"
		return p.finish(0)
	}
	p := m.sessionsHeader()
	g := m.sessionsGeometryFor(p)
	top, bodyH, leftW, split := g.top, g.body, g.left, g.split
	left := newUIPage(leftW+2, bodyH)
	entries, totalLines, scrollTop := m.sessionListPlan(g)
	suffixes := m.sessionSuffixes(entries)
	if len(entries) == 0 {
		switch {
		case m.contentSearchPending():
			left.emptyState(m.contentSpinner.label("Searching conversation content…"))
		case m.archivedView && m.archivedFilter != "":
			left.emptyState("No matching archived sessions")
		case m.archivedView:
			left.emptyState("No archived sessions")
		case m.filter == "" && m.archivedCount() > 0:
			left.emptyState("No active or stopped sessions")
		default:
			left.emptyState("No matching sessions")
		}
	}
	railReserve := 0
	if totalLines > bodyH {
		if split {
			railReserve = 1
			if uiColumnNeedsRailGap(p.Width, leftW) {
				railReserve = 2
			}
		} else {
			railReserve = max(1, leftW-uiNarrowSafeWidth(p.Width))
		}
	}
	bandPage := newUIPage(max(3, leftW+2-railReserve), 10)
	for _, entry := range entries {
		h := entry.height
		if entry.top+h <= scrollTop || entry.top >= scrollTop+bodyH {
			continue
		}
		for len(left.Lines) < entry.top-scrollTop {
			left.line("")
		}
		if entry.isHeader {
			if entry.top >= scrollTop && len(left.Lines) < bodyH {
				bandPage.Lines = nil
				bandPage.groupBand(entry.title, entry.meta)
				left.line(bandPage.Lines[0])
			}
			continue
		}
		if entry.isToggle {
			if entry.top >= scrollTop && len(left.Lines) < bodyH {
				id := "toggle:" + entry.groupID
				y := len(left.Lines)
				lineW := max(1, leftW-railReserve)
				firstHit := len(left.Hits)
				left.hit(id, 1, y, lineW, 1)
				row := m.sessionViewportRowStyle(left.Hits[firstHit:], top, id, "", entry.index)
				left.line(m.renderSessionToggleLine(entry, row, lineW))
			}
			continue
		}
		// Never render a half-clipped session row when at least 2 rows fit.
		if bodyH >= h && (entry.top < scrollTop || entry.top+h > scrollTop+bodyH) {
			continue
		}
		s := entry.view
		id := "session:" + s.ID
		foldID := "fold:" + s.ID
		y := len(left.Lines)
		lineW := max(1, leftW-railReserve)
		primary := entry.top >= scrollTop && y < bodyH
		rendered := 0
		if primary {
			rendered++
		}
		secondary := h == 2 && entry.top+1 >= scrollTop && y+rendered < bodyH
		if secondary {
			rendered++
		}
		firstHit := len(left.Hits)
		if rendered > 0 {
			if primary && entry.tree.Active && entry.tree.HasChildren {
				foldOffset, foldW := treeFoldHitSpan(entry.tree)
				if foldOffset < lineW {
					if foldOffset > 0 {
						left.hit(id, 1, y, foldOffset, 1)
					}
					hitW := min(foldW, lineW-foldOffset)
					left.hit(foldID, 1+foldOffset, y, hitW, 1)
					after := foldOffset + hitW
					if after < lineW {
						left.hit(id, 1+after, y, lineW-after, 1)
					}
				} else {
					left.hit(id, 1, y, lineW, 1)
				}
				if rendered > 1 {
					left.hit(id, 1, y+1, lineW, rendered-1)
				}
			} else {
				left.hit(id, 1, y, lineW, rendered)
			}
		}
		row := m.sessionViewportRowStyle(left.Hits[firstHit:], top, id, foldID, entry.index)
		if primary {
			left.line(m.renderSessionPrimaryLine(entry, row, lineW, split, suffixes[s.ID]))
		}
		if secondary {
			left.line(m.renderSessionSecondaryLineForEntry(entry, row, lineW))
		}
	}
	for len(left.Lines) < bodyH {
		left.line("")
	}
	if split {
		left.Width--
		left.scrollRail(0, bodyH, totalLines, scrollTop)
	}
	for _, r := range left.Hits {
		p.hit(r.ID, r.X, r.Y+top, r.W, r.H)
	}
	var right []string
	if split {
		if row, ok := m.selectedRow(); ok {
			previewKey := sessionsPreviewKey{id: row.RowID(), query: m.searchQuery(), snapshot: m.contentSnapshot, kind: row.Search.Kind}
			if cachedRight, hit := m.hitCache.consumeSessionsPreview(previewKey, g.right, bodyH); hit {
				right = cachedRight
			} else {
				if row.Kind == sessionRowToggle {
					right = m.renderTogglePreview(row, g.right)
				} else {
					right = m.previewPane(row, g)
				}
				m.hitCache.storeSessionsPreview(previewKey, g.right, bodyH, right)
			}
		}
	}
	for i := 0; i < bodyH; i++ {
		l := ""
		if i < len(left.Lines) {
			l = left.Lines[i]
		}
		if split {
			l = chromeText(l)
			l += strings.Repeat(" ", max(0, leftW-ansi.StringWidth(l)))
			if i < len(right) {
				l += "  " + right[i]
			}
		}
		p.line(l)
	}
	if !split && totalLines > bodyH {
		p.scrollRail(top, bodyH, totalLines, scrollTop)
	}
	m.sessionsFooter(&p)
	notice, noticeRole := m.notice, "value"
	if notice == "" {
		notice = m.discoveryNotice
		if notice != "" {
			noticeRole = "warn"
		}
	}
	if notice == "" && m.selectionMissing {
		notice = "Selected target changed. Select a session."
		noticeRole = "warn"
	}
	var snippet string
	if notice == "" && !split {
		if row, ok := m.selectedRow(); ok && row.Kind == sessionRowItem {
			s := row.View
			if notice = sessionAttention(s); notice != "" {
				switch notice {
				case "Conversation identity pending; approve the client identity hook if prompted.":
					notice = "ID pending. Approve hook if prompted."
				case missingConversationRecovery:
					notice = "No ID. Reassociate conversation."
				case "Conversation identity needs review; inspect session details.":
					notice = "ID unverified. Press i for details."
				case "Conversation identity conflicts with the saved record.":
					if sessionHasRecoverableConflictChoice(s) {
						notice = "Conflicting IDs. Enter to choose."
					}
				}
				noticeRole = "text"
			} else {
				snippet = m.sessionContentNotice(row, max(1, p.Width-2))
			}
		}
	}
	if snippet != "" {
		p.line(snippet)
	} else {
		p.line(paint(fg(noticeRole), ansi.Truncate(cleanUI(notice), max(1, p.Width-2), "…")))
	}
	page := p.finish(0)
	if split {
		for index := range page.Lines {
			if index < top || index >= top+bodyH {
				page.Lines[index] = chromeText(page.Lines[index])
			}
		}
		page.chromeReady = true
	}
	return page
}
func (m harborModel) sessionViewportRowStyle(hits []uiRect, top int, id, foldID string, index int) uiRowStyle {
	row := m.rowStyle(id, m.sessionCursorAt(index), false)
	if m.mousePosition == nil {
		row.hovered = row.hovered || foldID != "" && m.rowHover == foldID
		return row
	}
	row.hovered = false
	for _, hit := range hits {
		if hit.contains(m.mousePosition.X, m.mousePosition.Y-top) {
			row.hovered = true
			break
		}
	}
	return row
}

func (m harborModel) activateSessions(id string) (tea.Model, tea.Cmd) {
	m.uiFocus = ""
	if id != "search" {
		m.searchFocus = ""
		m.input.Blur()
	}
	if strings.HasPrefix(id, "nav:") {
		nav := strings.TrimPrefix(id, "nav:")
		m.archivedView = false
		m.profileReturn = ""
		m.scroll = 0
		if nav == "settings" {
			settings := m.openSettingsModel()
			m.settings = &settings
			return m, nil
		}
		if nav == "sessions" {
			m.screen = "sessions"
			return m, nil
		}
		if nav == "extensions" {
			m.screen = "extensions"
			m.scroll = 0
			return m, m.beginExtensionsInspect()
		}
		m.screen = "sessions"
		switch nav {
		case "profiles":
			return m.updatePage(uiKey("p"))
		case "settings":
			return m.updatePage(uiKey(","))
		case "magpie":
			return m.updatePage(uiKey("m"))
		case "accounts":
			return m.updatePage(uiKey("a"))
		}
	}
	if id == "more" {
		m.screen = "sessions-more"
		m.uiFocus = m.sessionActions(true)[0].ID
		return m, nil
	}
	if id == "back" {
		m.screen = "sessions"
		return m, nil
	}
	if id == "search" {
		m.searchFocus = "sessions"
		m.input.SetValue(m.searchQuery())
		m.input.CursorEnd()
		m.input.Focus()
		return m, nil
	}
	if strings.HasPrefix(id, "action:") {
		key := strings.TrimPrefix(id, "action:")
		m.screen = "sessions"
		return m.updatePage(uiKey(key))
	}
	return m, nil
}
func (m harborModel) updateSessionsUI(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	if m.screen != "sessions" && m.screen != "sessions-more" {
		return m, nil, false
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		k := key.String()
		if m.screen == "sessions-more" && (k == "down" || k == "j" || k == "up" || k == "k") {
			ids := []string{}
			for _, a := range m.sessionActions(true) {
				ids = append(ids, a.ID)
			}
			m.uiFocus = uiCycle(m.uiFocus, ids, k == "up" || k == "k")
			return m, nil, true
		}
		if k == "enter" && m.searchFocus == "sessions" {
			m.searchFocus = ""
			m.input.Blur()
			m.uiFocus = "list"
			return m, nil, true
		}
		if k == "enter" && m.uiFocus != "" && m.uiFocus != "list" {
			next, cmd := m.activateSessions(m.uiFocus)
			return next, cmd, true
		}
		if m.screen == "sessions-more" {
			if k == "?" {
				n, c := m.update(msg)
				return n, c, true
			}
			if k == "esc" {
				m.screen = "sessions"
				return m, nil, true
			}
			for _, a := range m.sessionActions(true) {
				if a.Key == k {
					if a.Disabled != "" {
						m.screen = "sessions"
						m.notice = a.Disabled
						return m, nil, true
					}
					next, cmd := m.activateSessions(a.ID)
					return next, cmd, true
				}
			}
			return m, nil, true
		}
		if k == "up" || k == "down" || (m.searchFocus != "sessions" && (k == "k" || k == "j")) {
			delta := 1
			if k == "up" || k == "k" {
				delta = -1
			}
			m.moveSessionCursorWithScroll(delta)
			return m, nil, true
		}
		if m.searchFocus != "sessions" {
			switch k {
			case "space":
				if !m.archivedView {
					if row, ok := m.selectedRow(); ok {
						if row.Kind == sessionRowToggle {
							m.toggleSessionGroup(row.GroupID)
							return m, nil, true
						}
						if row.Tree.HasChildren {
							m.toggleNodeFold(row.View.ID)
							return m, nil, true
						}
						if row.Tree.VisibleParentID != "" {
							m.collapseCurrentSubtree()
							return m, nil, true
						}
					}
				}
				return m, nil, true
			case "z":
				if !m.archivedView {
					if m.collapseCurrentGroup() {
						return m, nil, true
					}
					if m.collapseCurrentSubtree() {
						return m, nil, true
					}
				}
				return m, nil, true
			case "Z":
				if !m.archivedView {
					m.toggleAllNodeFolds()
				}
				return m, nil, true
			case "t":
				if !m.archivedView {
					m.toggleFlatSessions()
				}
				return m, nil, true
			case "g":
				if !m.archivedView {
					m.sessionsReturnID = m.searchSelectedID()
					m.archivedView = true
					m.archivedFilter = ""
					m.cursor = 0
					m.keepSelectedID = ""
					m.selectionMissing = false
					m.mouseListScreen = ""
					m.notice = ""
					return m, nil, true
				}
				return m, nil, true
			case "P":
				if m.archivedView {
					return m, nil, true
				}
				s, ok := m.selected()
				if !ok {
					return m, nil, true
				}
				if s.External {
					m.notice = "External sessions cannot be pinned."
					return m, nil, true
				}
				nextPinned := !s.Pinned
				var updated *sessionView
				return m.serviceTask(func() error {
					if err := m.service.SetPinned(s, nextPinned); err != nil {
						return err
					}
					if v, err := m.service.GetContext(m.refreshContext, s.ID); err == nil {
						updated = &v
					}
					return nil
				}, func(n *harborModel, err error) tea.Cmd {
					if err != nil {
						n.notice = err.Error()
						return nil
					}
					for i := range n.sessions {
						if n.sessions[i].ID == s.ID {
							n.sessionSearchCache = &sessionSearchCache{}
							if updated != nil {
								n.sessions[i] = *updated
							} else {
								n.sessions[i].Pinned = nextPinned
							}
							break
						}
					}
					n.selectionMissing = false
					n.focusSessionRowID(s.ID)
					if nextPinned {
						n.notice = "Pinned " + cleanUI(s.Name)
					} else {
						n.notice = "Unpinned " + cleanUI(s.Name)
					}
					next, cmd := n.forceRefresh()
					*n = next.(harborModel)
					return cmd
				})
			case "A":
				if m.archivedView {
					return m, nil, true
				}
				s, ok := m.selected()
				if !ok {
					return m, nil, true
				}
				if reason := archiveBlockReason(s); reason != "" {
					m.notice = reason
					return m, nil, true
				}
				nextID := m.neighborRowIDAfterRemoval(s.ID)
				var updated *sessionView
				return m.serviceTask(func() error {
					if err := m.service.Archive(s); err != nil {
						return err
					}
					if v, err := m.service.GetContext(m.refreshContext, s.ID); err == nil {
						updated = &v
					}
					return nil
				}, func(n *harborModel, err error) tea.Cmd {
					if err != nil {
						n.notice = err.Error()
						next, cmd := n.forceRefresh()
						*n = next.(harborModel)
						return cmd
					}
					for i := range n.sessions {
						if n.sessions[i].ID == s.ID {
							n.sessionSearchCache = &sessionSearchCache{}
							if updated != nil {
								n.sessions[i] = *updated
							} else {
								n.sessions[i].Archived = true
							}
							break
						}
					}
					n.selectionMissing = false
					n.focusSessionRowID(nextID)
					n.notice = "Archived " + cleanUI(s.Name)
					next, cmd := n.forceRefresh()
					*n = next.(harborModel)
					return cmd
				})
			case "u":
				if !m.archivedView {
					return m, nil, true
				}
				s, ok := m.selected()
				if !ok {
					return m, nil, true
				}
				nextID := m.neighborRowIDAfterRemoval(s.ID)
				var updated *sessionView
				return m.serviceTask(func() error {
					if err := m.service.Unarchive(s); err != nil {
						return err
					}
					if v, err := m.service.GetContext(m.refreshContext, s.ID); err == nil {
						updated = &v
					}
					return nil
				}, func(n *harborModel, err error) tea.Cmd {
					if err != nil {
						n.notice = err.Error()
						next, cmd := n.forceRefresh()
						*n = next.(harborModel)
						return cmd
					}
					for i := range n.sessions {
						if n.sessions[i].ID == s.ID {
							n.sessionSearchCache = &sessionSearchCache{}
							if updated != nil {
								n.sessions[i] = *updated
							} else {
								n.sessions[i].Archived = false
								n.sessions[i].ArchivedAt = nil
							}
							break
						}
					}
					n.selectionMissing = false
					n.focusSessionRowID(nextID)
					n.notice = "Unarchived " + cleanUI(s.Name)
					next, cmd := n.forceRefresh()
					*n = next.(harborModel)
					return cmd
				})
			case "o":
				if row, ok := m.selectedRow(); ok && row.Kind == sessionRowItem {
					geometry := m.sessionGeometry()
					if m.previewExpanded {
						m.previewExpanded = false
						return m, nil, true
					}
					if geometry.split && m.previewContextFits(row, geometry) {
						m.previewExpanded = !m.previewExpanded
						return m, nil, true
					}
					next, cmd := m.activateSessions("action:i")
					return next, cmd, true
				}
				return m, nil, true
			case ".":
				next, cmd := m.activateSessions("more")
				return next, cmd, true
			}
		}
		return m, nil, false
	}
	if mouse, delta, wheel := wheelDelta(msg); wheel {
		if m.screen != "sessions" {
			return m, nil, true
		}
		g := m.sessionGeometry()
		switch g.wheelRegion(mouse, m.width) {
		case wheelDetail:
			if row, ok := m.selectedRow(); ok && row.Kind == sessionRowItem {
				m.preview.offset = clampScroll(m.preview.offset, -delta, m.previewScrollLimit(row, g))
			}
		case wheelList:
			_, totalLines, currentScroll := m.sessionListPlan(g)
			next := clampScroll(currentScroll, delta*max(1, g.row), max(0, totalLines-g.body))
			if next != currentScroll {
				m.pinList(next)
			}
		}
		return m, nil, true
	}
	mouse, ok := msg.(tea.MouseMsg)
	if !ok {
		return m, nil, false
	}
	event := toUIMouseEvent(mouse)
	if event.Kind == uiMouseMotion {
		target := m.cachedHitTarget(event.X, event.Y)
		m.uiHover = strings.TrimPrefix(target, "nav:")
		return m, nil, true
	}
	if event.Kind != uiMouseClick || event.Button != tea.MouseLeft {
		return m, nil, true
	}
	target := m.cachedHitTarget(event.X, event.Y)
	if strings.HasPrefix(target, "fold:") {
		m.toggleNodeFold(strings.TrimPrefix(target, "fold:"))
		m.searchFocus = ""
		m.input.Blur()
		m.uiFocus = "list"
		m.detailScroll = 0
		return m, nil, true
	}
	if strings.HasPrefix(target, "session:") || strings.HasPrefix(target, "toggle:") {
		for i, r := range m.visibleRows() {
			if r.HitID() == target {
				if m.searchFocus != "sessions" && m.sessionCursorAt(i) {
					next, cmd := m.activateSessions("action:enter")
					return next, cmd, true
				}
				_, _, m.mouseListStart = m.sessionListPlan(m.sessionGeometry())
				m.mouseListScreen = m.screen
				m.focusSessionRowID(r.RowID())
				m.selectionMissing = false
				m.searchFocus = ""
				m.input.Blur()
				m.uiFocus = "list"
				m.detailScroll = 0
				break
			}
		}
		return m, nil, true
	}
	next, cmd := m.activateSessions(target)
	return next, cmd, true
}

func (m harborModel) sessionCursorAt(index int) bool {
	return index == m.cursor && !m.selectionMissing && (m.searchFocus == "sessions" || m.uiFocus == "" || m.uiFocus == "list")
}

func (m harborModel) sessionsHelp() string {
	lines := []string{"🚢 Sessions", "", "↑↓/jk select · ←→/hl tabs · / search", ""}
	seen := map[string]bool{}
	actions := append(m.sessionActions(false), m.sessionActions(true)...)
	if !m.archivedView {
		actions = append(actions,
			uiAction{ID: "pin", Key: "P", Label: "Pin / Unpin"},
			uiAction{ID: "archive", Key: "A", Label: "Archive"},
			uiAction{ID: "archived", Key: "g", Label: "Archived view"},
			uiAction{ID: "fold", Key: "space", Label: "Fold / Expand subagents"},
			uiAction{ID: "fold-all", Key: "Z", Label: "Fold / Expand all trees"},
			uiAction{ID: "tree-flat", Key: "t", Label: "Toggle Tree / Flat view"},
			uiAction{ID: "collapse", Key: "z", Label: "Collapse group or subtree"},
			uiAction{ID: "settings", Key: ",", Label: "Settings"},
			uiAction{ID: "connections", Key: "m", Label: "Connections"},
			uiAction{ID: "accounts", Key: "a", Label: "Accounts"},
		)
	}
	for _, a := range actions {
		if seen[a.ID] {
			continue
		}
		seen[a.ID] = true
		label := a.Label
		if a.Disabled != "" {
			label += " · " + a.Disabled
		}
		lines = append(lines, kv(a.Key, label))
	}
	return strings.Join(append(lines, "", "o toggles full project and connection context; opens Details if space is tight.", "Colored dots: orange Working, red Blocked, green Done, gray Idle. ? Unknown.", "Without color: ◐ Working (~) · ◆ Blocked (!) · ● Done (+) · ○ Idle (.)", "Collapsed parent badge: ◆N blocked (!N) · ⚠N attention (!N) · ◐N working (~N) · +N folded subagents.", "Scroll the preview to inspect this captured screen. Scroll down to follow.", "NO_COLOR and ASCII use static states. AGENT_HARBOR_REDUCED_MOTION=1 keeps colors static.", "Click a fold arrow to expand or collapse. Click a row to select; click again to open.", "External sessions remain client-managed; unknown connections stay unknown.", "Ctrl+Z suspends on supported terminals; resume refreshes runtime state."), "\n")
}

func (m harborModel) sessionsHint() string {
	if m.searchFocus == "sessions" {
		return "Type search · ↵ list · Esc clear/back"
	}
	if m.archivedView {
		return "↑↓/jk select · / search · ? help"
	}
	return "↑↓/jk select · " + tabHint + " · / search · ? help"
}
