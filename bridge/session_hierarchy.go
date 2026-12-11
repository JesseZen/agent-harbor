package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type sessionRollup struct {
	Total     int
	Blocked   int
	Attention int
	Working   int
}

type sessionTreeMeta struct {
	Active          bool
	Depth           int
	HasChildren     bool
	Collapsed       bool
	IsLastChild     bool
	Depth1HasMore   bool
	Rollup          sessionRollup
	VisibleParentID string
}

type sessionTreeNode struct {
	View          sessionView
	VisibleParent *sessionTreeNode
	Children      []*sessionTreeNode
	bestSearch    sessionSearchHit
}

func normalizeSessionRole(role string) (string, error) {
	role = strings.TrimSpace(role)
	if role == "" {
		return "", nil
	}
	role = strings.TrimPrefix(role, "@")
	if role == "" || !utf8.ValidString(role) || utf8.RuneCountInString(role) > 16 || strings.IndexFunc(role, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0 {
		return "", errors.New("session role must contain 1–16 non-whitespace characters without control characters")
	}
	return role, nil
}

func effectiveRootID(p session) string {
	if validID(p.RootID) {
		return p.RootID
	}
	return p.ID
}

type sessionParentOrigin struct {
	SessionID      string `json:"session_id,omitempty"`
	Pane           string `json:"pane,omitempty"`
	Socket         string `json:"socket,omitempty"`
	SocketIdentity string `json:"socket_identity,omitempty"`
}

func currentSessionParentOrigin(d sessionDraft) sessionParentOrigin {
	if d.Standalone || !d.InheritParent || strings.TrimSpace(d.ParentID) != "" {
		return sessionParentOrigin{}
	}
	id := strings.TrimSpace(os.Getenv("AGENT_HARBOR_SESSION_ID"))
	if id == "" {
		id = strings.TrimSpace(os.Getenv("AGENT_HARBOR_BRIDGE_SESSION"))
	}
	if validID(id) {
		return sessionParentOrigin{SessionID: id}
	}
	pane := strings.TrimSpace(os.Getenv("HERDR_PANE_ID"))
	socket := strings.TrimSpace(os.Getenv("HERDR_SOCKET_PATH"))
	root, err := bridgeHome()
	if err != nil || pane == "" || socket == "" || !managedSocket(root, socket) {
		return sessionParentOrigin{}
	}
	if identity := socketIdentity(socket); identity != "" {
		return sessionParentOrigin{Pane: pane, Socket: socket, SocketIdentity: identity}
	}
	return sessionParentOrigin{}
}

func resolveSessionParentLocked(root string, all []session, d sessionDraft, origin sessionParentOrigin) (string, string, error) {
	explicit := strings.TrimSpace(d.ParentID)
	if d.Standalone && explicit != "" {
		return "", "", errors.New("--parent and --standalone cannot be used together")
	}
	if explicit != "" {
		if !validID(explicit) {
			return "", "", errors.New("invalid parent session ID")
		}
		for _, s := range all {
			if s.ID == explicit {
				if s.Archived {
					return "", "", errors.New("parent session is archived")
				}
				return s.ID, effectiveRootID(s), nil
			}
		}
		return "", "", errors.New("parent session not found")
	}
	if d.Standalone || !d.InheritParent {
		return "", "", nil
	}
	if validID(origin.SessionID) {
		for _, s := range all {
			if s.ID == origin.SessionID {
				if s.Archived {
					return "", "", nil
				}
				return s.ID, effectiveRootID(s), nil
			}
		}
		return "", "", nil
	}
	// A pane can be reused. Require the same managed socket and an active run.
	if origin.Pane == "" || origin.SocketIdentity == "" || !managedSocket(root, origin.Socket) ||
		socketIdentity(origin.Socket) != origin.SocketIdentity {
		return "", "", nil
	}
	var matches []session
	for _, s := range all {
		if s.Archived || s.HerdrPane != origin.Pane || s.HerdrSocket != origin.Socket || s.HerdrSocketIdentity != origin.SocketIdentity || s.RunToken == "" {
			continue
		}
		// Require an active process group bound to this pane (do not accept
		// sessionLaunchPending, whose HerdrPane may still reference a previous
		// pane during cross-pane resume).
		if processGroupActive(s.ProcessGroup) {
			matches = append(matches, s)
		}
	}
	if len(matches) == 1 {
		return matches[0].ID, effectiveRootID(matches[0]), nil
	}
	return "", "", nil
}

func isActiveSessionView(v sessionView) bool {
	return v.Running || v.Runtime.Presence == "observed"
}

func sessionSearchText(s sessionView) string {
	return s.Name + " " + s.Role + " " + s.WorkingDirectory + " " + s.MagpieModel
}

func sessionMemberCollapsible(s sessionView) bool {
	if isActiveSessionView(s) {
		return sessionRowCollapsible("active", s)
	}
	return sessionRowCollapsible("stopped", s)
}

func treeHasActive(n *sessionTreeNode) bool {
	if isActiveSessionView(n.View) {
		return true
	}
	for _, c := range n.Children {
		if treeHasActive(c) {
			return true
		}
	}
	return false
}

func treeHasPinned(n *sessionTreeNode) bool {
	if !n.View.External && n.View.Pinned {
		return true
	}
	for _, c := range n.Children {
		if treeHasPinned(c) {
			return true
		}
	}
	return false
}

func treeCollapsible(n *sessionTreeNode) bool {
	if !sessionMemberCollapsible(n.View) {
		return false
	}
	for _, c := range n.Children {
		if !treeCollapsible(c) {
			return false
		}
	}
	return true
}

func treeSessionCount(n *sessionTreeNode) int {
	total := 1
	for _, c := range n.Children {
		total += treeSessionCount(c)
	}
	return total
}

func treeContainsID(n *sessionTreeNode, id string) bool {
	if id == "" {
		return false
	}
	if n.View.ID == id {
		return true
	}
	for _, c := range n.Children {
		if treeContainsID(c, id) {
			return true
		}
	}
	return false
}

func collectAncestorsOfID(n *sessionTreeNode, targetID string, out map[string]bool) bool {
	if targetID == "" {
		return false
	}
	if n.View.ID == targetID {
		return true
	}
	for _, c := range n.Children {
		if collectAncestorsOfID(c, targetID, out) {
			out[n.View.ID] = true
			return true
		}
	}
	return false
}

func sortActiveTreeChildren(n *sessionTreeNode) {
	if len(n.Children) == 0 {
		return
	}
	for _, c := range n.Children {
		sortActiveTreeChildren(c)
	}
	sort.SliceStable(n.Children, func(i, j int) bool {
		return isActiveSessionView(n.Children[i].View) && !isActiveSessionView(n.Children[j].View)
	})
}

func pinFirstTrees(roots []*sessionTreeNode) []*sessionTreeNode {
	if len(roots) < 2 {
		return roots
	}
	out := make([]*sessionTreeNode, 0, len(roots))
	for _, r := range roots {
		if treeHasPinned(r) {
			out = append(out, r)
		}
	}
	if len(out) == 0 || len(out) == len(roots) {
		return roots
	}
	for _, r := range roots {
		if !treeHasPinned(r) {
			out = append(out, r)
		}
	}
	return out
}

func pruneTreeByMatches(n *sessionTreeNode, matches map[string]sessionSearchHit, forceExpand map[string]bool) *sessionTreeNode {
	best, direct := matches[n.View.ID]
	keptChildren := make([]*sessionTreeNode, 0, len(n.Children))
	for _, c := range n.Children {
		if kept := pruneTreeByMatches(c, matches, forceExpand); kept != nil {
			keptChildren = append(keptChildren, kept)
			if best.Kind == "" || sessionSearchOrder(kept.bestSearch, best, false, false) {
				best = kept.bestSearch
			}
		}
	}
	if !direct && len(keptChildren) == 0 {
		return nil
	}
	if len(keptChildren) > 0 {
		forceExpand[n.View.ID] = true
	}
	sort.SliceStable(keptChildren, func(i, j int) bool {
		a, b := keptChildren[i], keptChildren[j]
		return sessionSearchOrder(a.bestSearch, b.bestSearch, a.View.Pinned, b.View.Pinned)
	})
	cloned := &sessionTreeNode{View: n.View, Children: keptChildren, bestSearch: best}
	for _, c := range cloned.Children {
		c.VisibleParent = cloned
	}
	return cloned
}

func computeDescendantRollup(n *sessionTreeNode) sessionRollup {
	var r sessionRollup
	var walk func(node *sessionTreeNode)
	walk = func(node *sessionTreeNode) {
		for _, c := range node.Children {
			r.Total++
			word := sessionWord(c.View)
			if word == "Blocked" {
				r.Blocked++
			}
			if sessionNeedsAttention(c.View) {
				r.Attention++
			}
			if word == "Working" {
				r.Working++
			}
			walk(c)
		}
	}
	walk(n)
	return r
}

func buildManagedForest(managed []sessionView) []*sessionTreeNode {
	nodes := make(map[string]*sessionTreeNode, len(managed))
	order := make([]*sessionTreeNode, len(managed))
	for i, v := range managed {
		n := &sessionTreeNode{View: v}
		nodes[v.ID] = n
		order[i] = n
	}
	wouldCycle := func(childID, parentID string) bool {
		seen := map[string]bool{childID: true}
		cur := parentID
		for cur != "" {
			if seen[cur] {
				return true
			}
			seen[cur] = true
			p, ok := nodes[cur]
			if !ok {
				break
			}
			cur = p.View.ParentID
		}
		return false
	}
	roots := make([]*sessionTreeNode, 0, len(managed))
	for _, n := range order {
		if pid := n.View.ParentID; pid != "" {
			if p, ok := nodes[pid]; ok && !wouldCycle(n.View.ID, pid) {
				p.Children = append(p.Children, n)
				n.VisibleParent = p
				continue
			}
		}
		roots = append(roots, n)
	}
	return roots
}

func buildSessionTreeDisplayGroups(scoped []sessionView, matches map[string]sessionSearchHit, flatMode bool, expandedGroups map[string]bool, nodeCollapsed map[string]bool, keepSelectedID string) []sessionDisplayGroup {
	if !flatMode && matches == nil && !slices.ContainsFunc(scoped, func(s sessionView) bool { return !s.External && s.ParentID != "" }) {
		return parentlessSessionGroups(scoped, expandedGroups, keepSelectedID)
	}
	return buildSessionForestGroups(scoped, matches, flatMode, expandedGroups, nodeCollapsed, keepSelectedID)
}

func buildSessionForestGroups(scoped []sessionView, matches map[string]sessionSearchHit, flatMode bool, expandedGroups map[string]bool, nodeCollapsed map[string]bool, keepSelectedID string) []sessionDisplayGroup {
	if matches != nil && len(matches) == 0 {
		return nil
	}
	if flatMode || (matches != nil && !slices.ContainsFunc(scoped, func(s sessionView) bool {
		return !s.External && s.ParentID != ""
	})) {
		return buildSessionDisplayGroups(statusGrouper{}, scoped, matches, false, expandedGroups, keepSelectedID)
	}

	var managed, external []sessionView
	for _, s := range scoped {
		if s.External {
			external = append(external, s)
		} else {
			managed = append(managed, s)
		}
	}

	// Build forest and assign Active/Stopped clusters BEFORE search filtering so
	// matching a stopped child inside an active cluster keeps it in Active.
	allRoots := buildManagedForest(managed)
	hasForestHierarchy := false
	for _, r := range allRoots {
		if len(r.Children) > 0 {
			hasForestHierarchy = true
			break
		}
	}
	if matches != nil && !hasForestHierarchy {
		return buildSessionDisplayGroups(statusGrouper{}, scoped, matches, false, expandedGroups, keepSelectedID)
	}

	var activeRoots, stoppedRoots []*sessionTreeNode
	for _, r := range allRoots {
		if treeHasActive(r) {
			sortActiveTreeChildren(r)
			activeRoots = append(activeRoots, r)
		} else {
			stoppedRoots = append(stoppedRoots, r)
		}
	}
	activeRoots = pinFirstTrees(activeRoots)
	stoppedRoots = pinFirstTrees(stoppedRoots)

	forceExpand := map[string]bool{}
	filtering := matches != nil
	if filtering {
		filterRoots := func(in []*sessionTreeNode) []*sessionTreeNode {
			origPinned := make(map[string]bool, len(in))
			out := make([]*sessionTreeNode, 0, len(in))
			for _, r := range in {
				origPinned[r.View.ID] = treeHasPinned(r)
				if kept := pruneTreeByMatches(r, matches, forceExpand); kept != nil {
					out = append(out, kept)
				}
			}
			sort.SliceStable(out, func(i, j int) bool {
				a, b := out[i], out[j]
				return sessionSearchOrder(a.bestSearch, b.bestSearch, origPinned[a.View.ID], origPinned[b.View.ID])
			})
			return out
		}
		activeRoots = filterRoots(activeRoots)
		stoppedRoots = filterRoots(stoppedRoots)

		keptExt := make([]sessionView, 0, len(external))
		for _, view := range external {
			if _, ok := matches[view.ID]; ok {
				keptExt = append(keptExt, view)
			}
		}
		sort.SliceStable(keptExt, func(i, j int) bool {
			return sessionSearchOrder(matches[keptExt[i].ID], matches[keptExt[j].ID], false, false)
		})
		external = keptExt
	}

	// Keep ancestors of the selected descendant expanded across refresh and tree switches.
	if keepSelectedID != "" {
		for _, r := range activeRoots {
			if collectAncestorsOfID(r, keepSelectedID, forceExpand) {
				break
			}
		}
		for _, r := range stoppedRoots {
			if collectAncestorsOfID(r, keepSelectedID, forceExpand) {
				break
			}
		}
	}

	treeActive := false
	for _, r := range activeRoots {
		if len(r.Children) > 0 {
			treeActive = true
			break
		}
	}
	if !treeActive {
		for _, r := range stoppedRoots {
			if len(r.Children) > 0 {
				treeActive = true
				break
			}
		}
	}

	appendNodeRows := func(rows *[]sessionRow, groupID, groupTitle string, root *sessionTreeNode) {
		var walk func(n *sessionTreeNode, depth int, isLast bool, depth1HasMore bool, visibleParentID string)
		walk = func(n *sessionTreeNode, depth int, isLast bool, depth1HasMore bool, visibleParentID string) {
			hasChildren := len(n.Children) > 0
			var rollup sessionRollup
			if hasChildren {
				rollup = computeDescendantRollup(n)
			}
			collapsed := false
			if hasChildren && !forceExpand[n.View.ID] {
				if explicit, ok := nodeCollapsed[n.View.ID]; ok {
					collapsed = explicit
				} else {
					collapsed = groupID == "stopped"
				}
			}
			search := matches[n.View.ID]
			if filtering && search.Kind == "" {
				search.Kind = sessionSearchAncestor
			}
			*rows = append(*rows, sessionRow{
				Kind:       sessionRowItem,
				GroupID:    groupID,
				GroupTitle: groupTitle,
				View:       n.View,
				Search:     search,
				Tree: sessionTreeMeta{
					Active:          treeActive,
					Depth:           depth,
					HasChildren:     hasChildren,
					Collapsed:       collapsed,
					IsLastChild:     isLast,
					Depth1HasMore:   depth1HasMore,
					Rollup:          rollup,
					VisibleParentID: visibleParentID,
				},
			})
			if hasChildren && !collapsed {
				for i, c := range n.Children {
					childLast := i == len(n.Children)-1
					nextD1More := depth1HasMore
					if depth == 1 {
						nextD1More = !isLast
					}
					walk(c, depth+1, childLast, nextD1More, n.View.ID)
				}
			}
		}
		walk(root, 0, true, false, "")
	}

	buildClusterGroup := func(id, title string, roots []*sessionTreeNode) sessionDisplayGroup {
		totalSessions := 0
		for _, r := range roots {
			totalSessions += treeSessionCount(r)
		}
		expanded := expandedGroups[id]
		if filtering {
			rows := make([]sessionRow, 0, totalSessions)
			for _, r := range roots {
				appendNodeRows(&rows, id, title, r)
			}
			return sessionDisplayGroup{
				ID:    id,
				Title: title,
				Meta:  strconv.Itoa(totalSessions),
				Rows:  rows,
			}
		}

		collapsibleClusters := 0
		head := make([]*sessionTreeNode, 0, len(roots))
		tail := make([]*sessionTreeNode, 0)
		for _, r := range roots {
			if !treeCollapsible(r) {
				head = append(head, r)
				continue
			}
			if collapsibleClusters < groupCollapseLimit {
				collapsibleClusters++
				head = append(head, r)
				continue
			}
			if !expanded && treeContainsID(r, keepSelectedID) {
				head = append(head, r)
				continue
			}
			tail = append(tail, r)
		}

		rows := make([]sessionRow, 0, totalSessions+1)
		for _, r := range head {
			appendNodeRows(&rows, id, title, r)
		}
		hasToggle := len(tail) > 0
		if hasToggle {
			hiddenSessions := 0
			for _, r := range tail {
				hiddenSessions += treeSessionCount(r)
			}
			rows = append(rows, sessionRow{
				Kind:       sessionRowToggle,
				GroupID:    id,
				GroupTitle: title,
				Expanded:   expanded,
				Hidden:     hiddenSessions,
			})
			if expanded {
				for _, r := range tail {
					appendNodeRows(&rows, id, title, r)
				}
			}
		}
		return sessionDisplayGroup{
			ID:        id,
			Title:     title,
			Meta:      strconv.Itoa(totalSessions),
			Expanded:  hasToggle && expanded,
			HasToggle: hasToggle,
			Rows:      rows,
		}
	}

	out := make([]sessionDisplayGroup, 0, 3)
	if len(activeRoots) > 0 {
		out = append(out, buildClusterGroup("active", "Active", activeRoots))
	}
	if len(stoppedRoots) > 0 {
		out = append(out, buildClusterGroup("stopped", "Stopped", stoppedRoots))
	}
	if len(external) > 0 {
		extRows := make([]sessionRow, len(external))
		for i, s := range external {
			extRows[i] = sessionRow{
				Kind:       sessionRowItem,
				GroupID:    "external",
				GroupTitle: "External",
				View:       s,
				Search:     matches[s.ID],
				Tree:       sessionTreeMeta{Active: treeActive},
			}
		}
		out = append(out, sessionDisplayGroup{
			ID:    "external",
			Title: "External",
			Meta:  strconv.Itoa(len(external)),
			Rows:  extRows,
		})
	}
	return out
}

func shortSessionID(id string) string {
	id = cleanUI(strings.TrimSpace(id))
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func sessionHierarchyDetailsLines(all []sessionView, target sessionView) []string {
	if target.External {
		return nil
	}
	byID := make(map[string]sessionView, len(all))
	var children []sessionView
	for _, s := range all {
		if s.External {
			continue
		}
		byID[s.ID] = s
		if s.ParentID == target.ID {
			children = append(children, s)
		}
	}
	if target.Role == "" && target.ParentID == "" && len(children) == 0 {
		return nil
	}
	var lines []string
	if target.Role != "" {
		lines = append(lines, kv("Role", "@"+cleanUI(target.Role)))
	}
	if target.ParentID != "" {
		if p, ok := byID[target.ParentID]; ok {
			label := cleanUI(p.Name) + " (" + shortSessionID(p.ID) + ")"
			if p.Archived {
				label += " · archived"
			}
			lines = append(lines, kv("Parent", label))
		} else {
			lines = append(lines, kv("Parent", "removed ("+shortSessionID(target.ParentID)+")"))
		}
		// Walk ancestors to display full lineage when depth >= 2 or historical root differs from visible root.
		var ancestors []string
		seen := map[string]bool{target.ID: true}
		cur := target.ParentID
		visibleRootID := target.ID
		chainBroken := false
		for cur != "" && !seen[cur] {
			seen[cur] = true
			if p, ok := byID[cur]; ok {
				if !p.Archived && !chainBroken {
					visibleRootID = p.ID
				} else {
					chainBroken = true
				}
				part := cleanUI(p.Name)
				if p.Archived {
					part += " (archived)"
				}
				ancestors = append(ancestors, part)
				cur = p.ParentID
			} else {
				chainBroken = true
				ancestors = append(ancestors, "removed ("+shortSessionID(cur)+")")
				if target.RootID != "" && !seen[target.RootID] {
					if r, ok := byID[target.RootID]; ok {
						part := cleanUI(r.Name)
						if r.Archived {
							part += " (archived)"
						}
						ancestors = append(ancestors, part)
					} else {
						ancestors = append(ancestors, "removed ("+shortSessionID(target.RootID)+")")
					}
				}
				break
			}
		}
		if len(ancestors) >= 2 || (target.RootID != "" && target.RootID != visibleRootID) {
			for i, j := 0, len(ancestors)-1; i < j; i, j = i+1, j-1 {
				ancestors[i], ancestors[j] = ancestors[j], ancestors[i]
			}
			lines = append(lines, kv("Lineage", strings.Join(ancestors, " › ")))
		}
	}
	if len(children) > 0 {
		working, blocked := 0, 0
		for _, c := range children {
			switch sessionWord(c) {
			case "Blocked":
				blocked++
			case "Working":
				working++
			}
		}
		summary := fmt.Sprintf("%d direct", len(children))
		var parts []string
		if blocked > 0 {
			parts = append(parts, fmt.Sprintf("%d blocked", blocked))
		}
		if working > 0 {
			parts = append(parts, fmt.Sprintf("%d working", working))
		}
		if len(parts) > 0 {
			summary += " (" + strings.Join(parts, ", ") + ")"
		}
		lines = append(lines, kv("Subagents", summary))
	}
	return lines
}
