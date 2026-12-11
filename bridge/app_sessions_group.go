package main

import (
	"fmt"
	"sort"
	"strconv"
)

// sessionGroupMode identifies how the Sessions list partitions records into
// visual bands. Only status grouping is built in for now; additional modes
// (project, connection, profile, host, tag) plug into the same sessionGrouper
// interface without changing the list shell.
type sessionGroupMode string

const (
	groupByStatus      sessionGroupMode = "status"
	groupCollapseLimit                  = 5
)

type sessionGroup struct {
	ID       string
	Title    string
	Meta     string
	Sessions []sessionView
}

type sessionGrouper interface {
	Mode() sessionGroupMode
	Group(views []sessionView) []sessionGroup
}

type statusGrouper struct{}

func (statusGrouper) Mode() sessionGroupMode { return groupByStatus }

func pinFirst(views []sessionView) []sessionView {
	if len(views) < 2 {
		return views
	}
	out := make([]sessionView, 0, len(views))
	for _, v := range views {
		if !v.External && v.Pinned {
			out = append(out, v)
		}
	}
	if len(out) == 0 || len(out) == len(views) {
		return views
	}
	for _, v := range views {
		if v.External || !v.Pinned {
			out = append(out, v)
		}
	}
	return out
}

func (statusGrouper) Group(views []sessionView) []sessionGroup {
	var active, stopped, external []sessionView
	for _, v := range views {
		switch {
		case v.External:
			external = append(external, v)
		case v.Running || v.Runtime.Presence == "observed":
			active = append(active, v)
		default:
			stopped = append(stopped, v)
		}
	}
	groups := make([]sessionGroup, 0, 3)
	if len(active) > 0 {
		groups = append(groups, sessionGroup{
			ID:       "active",
			Title:    "Active",
			Meta:     strconv.Itoa(len(active)),
			Sessions: pinFirst(active),
		})
	}
	if len(stopped) > 0 {
		groups = append(groups, sessionGroup{
			ID:       "stopped",
			Title:    "Stopped",
			Meta:     strconv.Itoa(len(stopped)),
			Sessions: pinFirst(stopped),
		})
	}
	if len(external) > 0 {
		groups = append(groups, sessionGroup{
			ID:       "external",
			Title:    "External",
			Meta:     strconv.Itoa(len(external)),
			Sessions: external,
		})
	}
	return groups
}

type sessionRowKind int

const (
	sessionRowItem sessionRowKind = iota
	sessionRowToggle
)

type sessionRow struct {
	Kind       sessionRowKind
	GroupID    string
	GroupTitle string
	View       sessionView
	Tree       sessionTreeMeta
	Search     sessionSearchHit
	Expanded   bool
	Hidden     int
}

func buildSessionDisplayGroups(grouper sessionGrouper, scoped []sessionView, matches map[string]sessionSearchHit, archived bool, expanded map[string]bool, keepID string) []sessionDisplayGroup {
	if matches != nil {
		filtered := make([]sessionView, 0, len(matches))
		for _, view := range scoped {
			if _, ok := matches[view.ID]; ok {
				filtered = append(filtered, view)
			}
		}
		sort.SliceStable(filtered, func(i, j int) bool {
			return matches[filtered[i].ID].Rank < matches[filtered[j].ID].Rank
		})
		scoped = filtered
	}
	if len(scoped) == 0 {
		return nil
	}
	var groups []sessionGroup
	if archived {
		groups = []sessionGroup{{ID: "archived", Title: "Archived", Meta: strconv.Itoa(len(scoped)), Sessions: pinFirst(scoped)}}
	} else {
		groups = grouper.Group(scoped)
	}
	out := make([]sessionDisplayGroup, 0, len(groups))
	for _, g := range groups {
		group := foldSessionGroup(g, !archived && expanded[g.ID], matches != nil, keepID)
		if matches != nil {
			for i := range group.Rows {
				group.Rows[i].Search = matches[group.Rows[i].View.ID]
			}
			sort.SliceStable(group.Rows, func(i, j int) bool {
				a, b := group.Rows[i], group.Rows[j]
				return sessionSearchOrder(a.Search, b.Search, a.View.Pinned && !a.View.External, b.View.Pinned && !b.View.External)
			})
		}
		out = append(out, group)
	}
	return out
}

func sessionSearchOrder(a, b sessionSearchHit, pinnedA, pinnedB bool) bool {
	if a.Kind != b.Kind {
		return a.Kind == sessionSearchMetadata
	}
	if pinnedA != pinnedB {
		return pinnedA
	}
	return a.Rank < b.Rank
}

func (r sessionRow) RowID() string {
	if r.Kind == sessionRowToggle {
		return "toggle:" + r.GroupID
	}
	return r.View.ID
}

func (r sessionRow) HitID() string {
	if r.Kind == sessionRowToggle {
		return "toggle:" + r.GroupID
	}
	return "session:" + r.View.ID
}

func (r sessionRow) ToggleLabel() string {
	if r.Expanded {
		return "Show less"
	}
	return fmt.Sprintf("Show %d more", r.Hidden)
}

type sessionDisplayGroup struct {
	ID        string
	Title     string
	Meta      string
	Expanded  bool
	HasToggle bool
	Rows      []sessionRow
}

func sessionNeedsAttention(s sessionView) bool {
	if s.DiscoveryWarning != "" || sessionAttention(s) != "" || recoveryConflict(s.session) {
		return true
	}
	badge, _ := sessionStatusBadge(s)
	return badge != ""
}

func sessionRowCollapsible(groupID string, s sessionView) bool {
	if s.External || s.Pinned || sessionNeedsAttention(s) {
		return false
	}
	switch groupID {
	case "active":
		return s.Runtime.Presence == "observed" &&
			!s.Runtime.LaunchPending &&
			(s.Runtime.Activity == "idle" || s.Runtime.Activity == "done")
	case "stopped":
		return !s.Running &&
			(s.Runtime.Presence == "historical_exit" ||
				s.Runtime.Presence == "confirmed_exit" ||
				s.Runtime.Presence == "not_started")
	default:
		return false
	}
}

func foldSessionGroup(g sessionGroup, expanded, filtering bool, keepID string) sessionDisplayGroup {
	return foldSessionRefs(g.ID, g.Title, g.Meta, len(g.Sessions), func(i int) *sessionView { return &g.Sessions[i] }, expanded, filtering, keepID, false)
}

// Folding reorders records only by reference: non-collapsible/pinned rows and
// the first five collapsible rows form the head; the tail follows a toggle.
func foldSessionRefs(id, title, meta string, n int, at func(int) *sessionView, expanded, filtering bool, keepID string, forestRoot bool) sessionDisplayGroup {
	g := sessionDisplayGroup{ID: id, Title: title, Meta: meta}
	fold := !filtering && (id == "active" || id == "stopped")
	capacity := n
	if fold {
		if expanded {
			capacity++
		} else {
			capacity = min(capacity, groupCollapseLimit+1)
		}
	}
	g.Rows = make([]sessionRow, 0, capacity)
	item := func(v *sessionView) {
		g.Rows = append(g.Rows, sessionRow{Kind: sessionRowItem, GroupID: id, GroupTitle: title, View: *v, Tree: sessionTreeMeta{IsLastChild: forestRoot}})
	}
	nColl, hidden := 0, 0
	var tail []int
	for i := 0; i < n; i++ {
		v := at(i)
		if fold && sessionRowCollapsible(id, *v) {
			nColl++
			if nColl > groupCollapseLimit && (expanded || keepID == "" || v.ID != keepID) {
				hidden++
				if expanded {
					tail = append(tail, i)
				}
				continue
			}
		}
		item(v)
	}
	if hidden > 0 {
		g.HasToggle, g.Expanded = true, expanded
		g.Rows = append(g.Rows, sessionRow{Kind: sessionRowToggle, GroupID: id, GroupTitle: title, Expanded: expanded, Hidden: hidden})
		for _, i := range tail {
			item(at(i))
		}
	}
	return g
}

// A forest with no parent links is three stable status partitions, not a graph.
// Keep only indices while partitioning; each visible record is copied once to
// its semantic row. Preserve the legacy root metadata even in non-tree mode.
func parentlessSessionGroups(scoped []sessionView, expanded map[string]bool, keepID string) []sessionDisplayGroup {
	var bands [3]struct{ pins, normal []int }
	for i := range scoped {
		v := &scoped[i]
		band := 1
		if v.External {
			band = 2
		} else if isActiveSessionView(*v) {
			band = 0
		}
		if !v.External && v.Pinned {
			bands[band].pins = append(bands[band].pins, i)
		} else {
			bands[band].normal = append(bands[band].normal, i)
		}
	}
	out := make([]sessionDisplayGroup, 0, len(bands))
	for i, b := range bands {
		order := b.normal
		if len(b.pins) > 0 {
			order = append(b.pins, b.normal...)
		}
		if len(order) == 0 {
			continue
		}
		id := [...]string{"active", "stopped", "external"}[i]
		title := [...]string{"Active", "Stopped", "External"}[i]
		out = append(out, foldSessionRefs(id, title, strconv.Itoa(len(order)), len(order), func(j int) *sessionView { return &scoped[order[j]] }, expanded[id], false, keepID, i != 2))
	}
	return out
}
