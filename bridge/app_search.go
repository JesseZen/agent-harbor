package main

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"
)

const sessionSearchCharLimit = 256

type sessionSearchCacheEntry struct {
	query    string
	snapshot *sessionContentSnapshot
	matches  map[string]sessionSearchHit
}

type sessionSearchCache struct {
	first      *sessionView
	count      int
	archived   bool
	candidates sessionSearchCandidates
	// Update compares the old and new selections. Keep both queries warm.
	recent [2]sessionSearchCacheEntry
}

func (m harborModel) sessionSearchMatches(scoped []sessionView, query string) map[string]sessionSearchHit {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	var entries map[string]sessionContentEntry
	if m.contentSnapshot != nil {
		entries = m.contentSnapshot.Entries
	}
	c := m.sessionSearchCache
	if c == nil {
		return rankSessionSearchByID(scoped, query, entries)
	}
	var first *sessionView
	if len(m.sessions) != 0 {
		first = &m.sessions[0]
	}
	if c.first != first || c.count != len(m.sessions) || c.archived != m.archivedView {
		*c = sessionSearchCache{
			first: first, count: len(m.sessions), archived: m.archivedView,
			candidates: prepareSessionSearch(scoped),
		}
	}
	for i, hit := range c.recent {
		if hit.query == query && hit.snapshot == m.contentSnapshot {
			c.recent[0], c.recent[i] = hit, c.recent[0]
			return hit.matches
		}
	}
	matches := c.candidates.byID(query, entries)
	c.recent[1] = c.recent[0]
	c.recent[0] = sessionSearchCacheEntry{query, m.contentSnapshot, matches}
	return matches
}

// searchMatches shares sanitized candidates and rune offsets with future pickers.
// Ranking and syntax are sahilm/fuzzy's, not fzf's.
func searchMatches(q string, items []string) []fuzzy.Match {
	clean := make([]string, len(items))
	for i, s := range items {
		clean[i] = cleanUI(s)
	}
	if q != "" {
		hits := fuzzy.Find(cleanUI(q), clean)
		// v0.1.1 returns UTF-8 byte offsets; expose rune positions to renderers.
		for i := range hits {
			offsets := map[int]int{}
			n := 0
			for b := range hits[i].Str {
				offsets[b] = n
				n++
			}
			for j, b := range hits[i].MatchedIndexes {
				hits[i].MatchedIndexes[j] = offsets[b]
			}
		}
		return hits
	}
	out := make([]fuzzy.Match, len(clean))
	for i, s := range clean {
		out[i] = fuzzy.Match{Str: s, Index: i}
	}
	return out
}
func (m harborModel) searchList() bool {
	switch m.screen {
	case "sessions", "magpie", "new-instance", "new-catalog":
		return true
	}
	return false
}
func (m harborModel) searchQuery() string {
	switch m.screen {
	case "magpie", "new-instance":
		return m.instanceFilter
	case "new-catalog":
		return m.catalogFilter
	}
	if m.archivedView {
		return m.archivedFilter
	}
	return m.filter
}
func (m *harborModel) setSearchQuery(s string) {
	switch m.screen {
	case "magpie", "new-instance":
		m.instanceFilter = s
	case "new-catalog":
		m.catalogFilter = s
	default:
		if m.archivedView {
			m.archivedFilter = s
		} else {
			m.filter = s
		}
	}
}
func (m harborModel) searchIDs() ([]string, int) {
	ids := []string{}
	switch m.screen {
	case "magpie", "new-instance":
		for _, r := range m.instanceRows() {
			ids = append(ids, r.ID)
		}
		return ids, m.instanceCursor
	case "new-catalog":
		for _, r := range m.filteredModels() {
			ids = append(ids, r.ID)
		}
		return ids, m.catalogCursor
	default:
		for _, r := range m.visibleRows() {
			ids = append(ids, r.RowID())
		}
		return ids, m.cursor
	}
}
func (m harborModel) searchSelectedID() string {
	if m.screen != "magpie" && m.screen != "new-instance" && m.screen != "new-catalog" {
		if s := m.currentStructure(); s != nil {
			if row, ok := s.plan(m.sessions, m.cursor, 1).rowAt(m.cursor); ok {
				return row.RowID()
			}
			return ""
		}
	}
	ids, c := m.searchIDs()
	if c >= 0 && c < len(ids) {
		return ids[c]
	}
	return ""
}
func (m *harborModel) restoreSearchSelection(id string) {
	if m.screen != "magpie" && m.screen != "new-instance" && m.screen != "new-catalog" {
		if id != "" && !strings.HasPrefix(id, "toggle:") {
			m.keepSelectedID = id
		} else {
			m.keepSelectedID = ""
		}
		if s := m.currentStructure(); s != nil {
			m.cursor = s.focus(id, m.cursor)
			return
		}
	}
	ids, c := m.searchIDs()
	c = min(c, max(0, len(ids)-1))
	for i, s := range ids {
		if s == id {
			c = i
			break
		}
	}
	switch m.screen {
	case "magpie", "new-instance":
		m.instanceCursor = c
	case "new-catalog":
		m.catalogCursor = c
	default:
		m.cursor = c
	}
}

func (m *harborModel) selectBestSessionSearch() {
	m.cursor, m.keepSelectedID = 0, ""
	var best sessionSearchHit
	for i, row := range m.visibleRows() {
		switch row.Search.Kind {
		case sessionSearchMetadata, sessionSearchContent:
			if best.Kind == "" || sessionSearchOrder(row.Search, best, false, false) {
				m.cursor, best = i, row.Search
			}
		}
	}
}

func (m *harborModel) clearSearchQuery(id string) {
	rootID := id
	if m.screen == "sessions" && !m.archivedView && !m.flatSessions && m.grouper == nil && id != "" {
		rows := m.visibleRows()
		if m.cursor >= 0 && m.cursor < len(rows) && rows[m.cursor].Search.Kind != sessionSearchMetadata {
			rootID = visibleRowRootID(rows, id)
		}
	}
	m.setSearchQuery("")
	m.keepSelectedID = ""
	if rootID != id && !m.hasVisibleRowID(id) {
		id = rootID
	}
	m.restoreSearchSelection(id)
}

func (m harborModel) updateSearch(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	k, ok := textInputKey(msg)
	if !ok || !m.searchList() {
		return m, nil, false
	}
	if k == "/" && m.searchFocus != m.screen {
		m.searchFocus = m.screen
		m.input.SetValue(m.searchQuery())
		m.input.CursorEnd()
		m.input.Focus()
		return m, nil, true
	}
	if k == "esc" && (m.searchFocus == m.screen || m.searchQuery() != "") {
		id := m.searchSelectedID()
		if m.searchQuery() != "" {
			m.clearSearchQuery(id)
			m.input.SetValue("")
			return m, nil, true
		}
		m.searchFocus = ""
		m.input.Blur()
		m.restoreSearchSelection(id)
		return m, nil, true
	}
	if m.searchFocus != m.screen {
		return m, nil, false
	}
	switch k {
	case "enter":
		m.searchFocus = ""
		m.input.Blur()
		return m, nil, true
	case "ctrl+c", "ctrl+g", "up", "down":
		return m, nil, false
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Mod.Contains(tea.ModAlt) && key.Text == "[" {
		return m, nil, true
	}
	before := m.searchQuery()
	var cmd tea.Cmd
	limit := m.input.CharLimit
	if m.screen == "sessions" {
		m.input.CharLimit = sessionSearchCharLimit
	}
	m.input, cmd = m.input.Update(msg)
	m.input.CharLimit = limit
	if m.input.Value() != before {
		if m.screen == "sessions" && strings.TrimSpace(m.input.Value()) == "" {
			m.clearSearchQuery(m.searchSelectedID())
			m.setSearchQuery(m.input.Value())
			return m, cmd, true
		}
		m.setSearchQuery(m.input.Value())
		// New queries start at the best-ranked result, like fzf change:top.
		// Refresh and return paths separately preserve the selected stable ID.
		switch m.screen {
		case "magpie", "new-instance":
			m.instanceCursor = 0
		case "new-catalog":
			m.catalogCursor = 0
		default:
			m.selectBestSessionSearch()
		}
	}
	return m, cmd, true
}
func (m harborModel) searchLine(n, total int) string {
	focus, q := "List", m.searchQuery()
	if m.searchFocus == m.screen {
		focus = "Search"
		runes := []rune(m.input.Value())
		pos := min(m.input.Position(), len(runes))
		q = string(runes[:pos]) + "▏" + string(runes[pos:])
	}
	if q == "" {
		q = "/ to search"
	}
	prefix, suffix := focus+": ", fmt.Sprintf(" · %d/%d", n, total)
	budget := max(1, min(140, m.width-4)-ansi.StringWidth(prefix+suffix))
	if ansi.StringWidth(q) > budget {
		start := 0
		if pos := strings.Index(q, "▏"); pos >= 0 {
			start = max(0, ansi.StringWidth(q[:pos])-budget+2)
		}
		q = ansi.Truncate(ansi.Cut(q, start, ansi.StringWidth(q)), budget, "…")
	}
	return prefix + q + suffix
}
func (m harborModel) searchHints() string {
	if m.searchFocus == m.screen {
		return "↑↓/jk move  enter list  esc clear"
	}
	return "↑↓/jk move  enter act  / search  ? help  q close"
}
func (m harborModel) listFooter(s string) string {
	if m.searchList() {
		return m.searchHints()
	}
	return s
}

// Highlight after fitting: offsets never include ANSI; restore the row's SGR.
func highlightSearch(line, q string) string {
	if q == "" || colorOff() {
		return line
	}
	hits := searchMatches(q, []string{ansi.Strip(line)})
	if len(hits) == 0 {
		return line
	}
	positions := map[int]bool{}
	for _, i := range hits[0].MatchedIndexes {
		positions[i] = true
	}
	return highlightPositions(line, positions)
}
func highlightPositions(line string, positions map[int]bool) string {
	if colorOff() || len(positions) == 0 {
		return line
	}
	var out strings.Builder
	index, active := 0, ""
	brand := "\x1b[1;" + terminalColorSequence(harborPalette["brand"], false) + "m"
	highlighted := false
	stopHighlight := func() {
		if highlighted {
			out.WriteString("\x1b[0m" + active)
			highlighted = false
		}
	}
	for len(line) > 0 {
		if strings.HasPrefix(line, "\x1b[") {
			end := strings.IndexByte(line, 'm')
			if end >= 0 {
				seq := line[:end+1]
				if seq == "\x1b[0m" || seq == "\x1b[m" {
					active = ""
					highlighted = false
				} else {
					stopHighlight()
					active += seq
				}
				out.WriteString(seq)
				line = line[end+1:]
				continue
			}
		}
		cluster, _ := ansi.FirstGraphemeCluster(line, ansi.GraphemeWidth)
		matched := false
		for range cluster {
			matched = matched || positions[index]
			index++
		}
		if matched && !highlighted {
			out.WriteString(brand)
			highlighted = true
		} else if !matched {
			stopHighlight()
		}
		out.WriteString(cluster)
		line = line[len(cluster):]
	}
	stopHighlight()
	return out.String()
}
func brandRGB() string {
	var r, g, b int
	fmt.Sscanf(harborPalette["brand"], "#%02x%02x%02x", &r, &g, &b)
	return fmt.Sprintf("%d;%d;%d", r, g, b)
}

// Map the original candidate's matched rune spans into fitted field prefixes.
// Hidden suffixes never receive a shifted highlight; metadata can match across
// name/path/model without asking the matcher to reinterpret a rendered line.
func candidatePositions(line, q string, fields []string) map[int]bool {
	positions := map[int]bool{}
	hits := searchMatches(q, []string{strings.Join(fields, " ")})
	if len(hits) == 0 {
		return positions
	}
	wanted := map[int]bool{}
	for _, i := range hits[0].MatchedIndexes {
		wanted[i] = true
	}
	plain := []rune(ansi.Strip(line))
	offset := 0
	for _, field := range fields {
		rs := []rune(cleanUI(field))
		if len(rs) == 0 {
			offset++
			continue
		}
		for start := 0; start < len(plain); start++ {
			if plain[start] != rs[0] {
				continue
			}
			n := 0
			for n < len(rs) && start+n < len(plain) && plain[start+n] == rs[n] {
				n++
			}
			if n == len(rs) || (n > 0 && start+n < len(plain) && plain[start+n] == '…') {
				for j := 0; j < n; j++ {
					if wanted[offset+j] {
						positions[start+j] = true
					}
				}
				break
			}
		}
		offset += len(rs) + 1
	}
	return positions
}
