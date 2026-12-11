package main

import (
	"maps"
	"slices"
	"strings"
)

// One immutable roster projection, never rendered rows. heads contains no
// Rows; a selectable row is a source index and an optional metadata index.
// The owning model supplies its current immutable generation of records.
type sessionStructure struct {
	first              *sessionView
	count              int
	homeRevision       uint64
	homeScope          workbenchSmartRule
	search             *sessionSearchCache
	content            *sessionContentSnapshot
	query, forced      string
	flat, archived     bool
	expanded, folds    map[string]bool
	profiles           []structuralProfile
	heads              []sessionDisplayGroup
	bands, narrow      []int
	rows               []structuralRow
	extra              []structuralDetail
	position           map[string]int
	suffix             map[string]string
	working, hierarchy bool
	archivedCount      int
}
type structuralProfile struct{ workspace, id, name string }
type structuralRow struct{ source, detail int }
type structuralDetail struct {
	tree     sessionTreeMeta
	search   sessionSearchHit
	expanded bool
	hidden   int
}

func firstStructureView(views []sessionView) *sessionView {
	if len(views) == 0 {
		return nil
	}
	return &views[0]
}
func (m harborModel) structureQuery() string {
	if m.archivedView {
		return m.archivedFilter
	}
	return m.filter
}

// The baseline is built without keepID. Keeping an already visible row
// cannot promote a folded cluster or open a closed ancestor, by definition.
// A previously invisible keepID gets a separate, exact-ID projection.
func (s *sessionStructure) admits(id string) bool {
	if s.forced != "" {
		return s.forced == id
	}
	if id == "" {
		return true
	}
	_, ok := s.position[id]
	return ok
}
func (m harborModel) currentStructure() *sessionStructure {
	s := m.sessionStructure
	if s == nil || m.sessionFrameGroups != nil || m.grouper != nil ||
		s.first != firstStructureView(m.sessions) || s.count != len(m.sessions) || s.search != m.sessionSearchCache ||
		(m.sessionsHome() && (s.homeRevision != m.home.revision || s.homeScope != m.facets.scope())) ||
		s.query != m.structureQuery() || s.flat != m.flatSessions || s.archived != m.archivedView ||
		(strings.TrimSpace(s.query) != "" && s.content != m.contentSnapshot) || !s.admits(m.keepSelectedID) ||
		!maps.Equal(s.expanded, m.expandedGroups) || !maps.Equal(s.folds, m.nodeCollapsed) || len(s.profiles) != len(m.profiles) {
		return nil
	}
	for i := range m.profiles {
		p := &m.profiles[i]
		if s.profiles[i] != (structuralProfile{p.WorkspaceID, p.ID, p.Name}) {
			return nil
		}
	}
	return s
}

func (m *harborModel) prepareStructure() *sessionStructure {
	if s := m.currentStructure(); s != nil {
		return s
	}
	if m.grouper != nil || m.sessionFrameGroups != nil || len(m.sessions) == 0 {
		return nil
	}
	sources := make(map[string]int, len(m.sessions))
	for i := range m.sessions {
		id := m.sessions[i].ID
		// A duplicated source ID cannot identify which underlying record to
		// borrow; use the canonical uncompressed path instead.
		if _, dup := sources[id]; dup || id == "" || strings.HasPrefix(id, "toggle:") {
			m.sessionStructure = nil
			return nil
		}
		sources[id] = i
	}
	unkept := *m
	unkept.keepSelectedID, unkept.sessionStructure = "", nil
	groups := unkept.sessionDisplayGroups()
	forced := ""
	if id := m.keepSelectedID; id != "" {
		visible := false
		for i := range groups {
			for j := range groups[i].Rows {
				r := &groups[i].Rows[j]
				if r.Kind == sessionRowItem && r.View.ID == id {
					visible = true
					break
				}
			}
			if visible {
				break
			}
		}
		if !visible {
			groups, forced = m.sessionDisplayGroups(), id
		}
	}
	s := &sessionStructure{
		first: firstStructureView(m.sessions), count: len(m.sessions), search: m.sessionSearchCache,
		query: m.structureQuery(), flat: m.flatSessions, archived: m.archivedView, forced: forced,
		expanded: maps.Clone(m.expandedGroups), folds: maps.Clone(m.nodeCollapsed),
		heads: make([]sessionDisplayGroup, len(groups)), bands: make([]int, len(groups)),
		hierarchy: unkept.hasSessionHierarchy(), archivedCount: unkept.archivedCount(),
	}
	if m.sessionsHome() {
		s.homeRevision, s.homeScope = m.home.revision, m.facets.scope()
	}
	if strings.TrimSpace(s.query) != "" {
		s.content = m.contentSnapshot
	}
	for i := range m.profiles {
		p := &m.profiles[i]
		s.profiles = append(s.profiles, structuralProfile{p.WorkspaceID, p.ID, p.Name})
	}
	n := 0
	for i := range groups {
		n += len(groups[i].Rows)
	}
	s.position = make(map[string]int, n)
	s.rows = make([]structuralRow, 0, n)
	s.narrow = make([]int, 1, n+len(groups)+1)
	for gi := range groups {
		g := &groups[gi]
		h := *g
		h.Rows = nil
		s.heads[gi] = h
		s.bands[gi] = len(s.narrow) - 1
		s.narrow = append(s.narrow, s.narrow[len(s.narrow)-1]+1)
		for j := range g.Rows {
			r := &g.Rows[j]
			ref := structuralRow{source: -1}
			if r.Kind == sessionRowItem {
				index, ok := sources[r.View.ID]
				if !ok {
					m.sessionStructure = nil
					return nil
				}
				ref.source = index
				if !s.working && sessionWord(r.View) == "Working" {
					s.working = true
				}
			}
			d := structuralDetail{r.Tree, r.Search, r.Expanded, r.Hidden}
			switch d {
			case structuralDetail{}:
			case structuralDetail{tree: sessionTreeMeta{IsLastChild: true}}:
				ref.detail = -1
			default:
				s.extra = append(s.extra, d)
				ref.detail = len(s.extra)
			}
			s.position[r.RowID()] = len(s.rows)
			s.rows = append(s.rows, ref)
			height := 2
			if r.Kind == sessionRowToggle || r.Tree.Active {
				height = 1
			}
			s.narrow = append(s.narrow, s.narrow[len(s.narrow)-1]+height)
		}
	}
	s.suffix = m.groupSuffixes(groups)
	m.sessionStructure = s
	return s
}

func (s *sessionStructure) row(views []sessionView, index, gi int) sessionRow {
	ref := s.rows[index]
	h := &s.heads[gi]
	r := sessionRow{GroupID: h.ID, GroupTitle: h.Title}
	if ref.source < 0 {
		r.Kind = sessionRowToggle
	} else {
		r.View = views[ref.source]
	}
	if ref.detail < 0 {
		r.Tree.IsLastChild = true
	} else if ref.detail > 0 {
		d := &s.extra[ref.detail-1]
		r.Tree, r.Search, r.Expanded, r.Hidden = d.tree, d.search, d.expanded, d.hidden
	}
	return r
}
func (s *sessionStructure) plan(views []sessionView, cursor, height int) sessionListIndex {
	p := sessionListIndex{groups: s.heads, bands: s.bands, slots: len(s.rows) + len(s.heads), shape: s, views: views}
	p.total = p.slots
	if height == 1 {
		return p
	}
	p.lines = s.narrow
	p.total = p.lines[p.slots]
	if cursor >= 0 && cursor < len(s.rows) {
		r := s.rows[cursor]
		if r.source >= 0 && r.detail > 0 && s.extra[r.detail-1].tree.Active {
			p.raiseAfter = p.slotAtRow(cursor) + 1
			p.total++
		}
	}
	return p
}
func (s *sessionStructure) focus(id string, fallback int) int {
	if i, ok := s.position[id]; ok {
		return i
	}
	return clampScroll(fallback, 0, max(0, len(s.rows)-1))
}

// Freeze the incoming slice too: a reader may reuse its buffer for the next
// equal-length observation. Nested receipts are immutable service values.
func (m *harborModel) ownStructureViews(views []sessionView) {
	m.sessions = slices.Clone(views)
	m.sessionSearchCache = &sessionSearchCache{}
	m.sessionStructure = nil
}

// Local callbacks detach before writing, protecting previous model values and
// concurrent content readers that still own the older generation.
func (m *harborModel) detachStructureViews() { m.ownStructureViews(m.sessions) }

// Custom groupers and ambiguous data retain B's one-frame path.
func (m *harborModel) bindSessionFrame() []sessionDisplayGroup {
	if m.prepareStructure() != nil {
		return nil
	}
	groups := m.sessionDisplayGroups()
	m.sessionFrameGroups = &groups
	return groups
}
func (m harborModel) frameIndex(groups []sessionDisplayGroup, height int) sessionListIndex {
	if s := m.currentStructure(); s != nil {
		return s.plan(m.sessions, m.cursor, height)
	}
	return newSessionListIndex(groups, m.cursor, height)
}
