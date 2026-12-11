package main

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// The four layouts project one session catalog and one stable-ID marker set.
// Organization never writes a session record and is not approval to remove it.
const workbenchFolderUnfiled = "/unfiled"

type workbenchIndex struct {
	layout  *workbenchLayout
	rules   *[]workbenchSmartRule
	folders *workbenchFolders
	journal *[]workbenchIntent
}

type workbenchDialog struct {
	mode string
	at   int
}

type workbenchApproval struct {
	batch   *sessionBatchReview
	scope   workbenchSmartRule
	rule    workbenchSmartRule
	folder  map[string]string
	members []string
}

type workbenchPick struct{ key, label, summary string }

func workbenchFolderTitle(name string) string {
	if name == workbenchFolderUnfiled || name == "" {
		return "Unfiled"
	}
	return cleanUI(name)
}

func workbenchFolderMatches(filter, current string) bool {
	return filter == "" || (filter == workbenchFolderUnfiled && current == "") || filter == current
}

func (d *facetDesk) scope() workbenchSmartRule {
	return workbenchSmartRule{Query: d.query, Project: d.project, Tag: d.tag, Status: d.status, Folder: d.folder}
}

func (d *facetDesk) useRule(rule workbenchSmartRule) {
	d.query, d.project, d.tag, d.status, d.folder = rule.Query, rule.Project, rule.Tag, rule.Status, rule.Folder
	d.activeRule = rule.Name
	d.at, d.focusID = 0, ""
}

func (d *facetDesk) foldersFor(all []sessionView) []workbenchPick {
	cnt := map[string]int{}
	for _, row := range all {
		cnt[d.folders.ByID[row.ID]]++
	}
	p := []workbenchPick{{"", "All folders", fmt.Sprint(len(all))}, {workbenchFolderUnfiled, "Unfiled", fmt.Sprint(cnt[""])}}
	for _, name := range d.folders.Names {
		p = append(p, workbenchPick{name, name, fmt.Sprint(cnt[name])})
	}
	return p
}

func (d *facetDesk) journalEntries(all []sessionView) []workbenchPick {
	byID := make(map[string]sessionView, len(all))
	for _, row := range all {
		byID[row.ID] = row
	}
	visible := map[string]bool{}
	for _, row := range d.list(all) {
		visible[row.ID] = true
	}
	p := make([]workbenchPick, 0, len(d.journal))
	for _, entry := range d.journal {
		state, title := "Missing", cleanUI(entry.Title)
		if row, found := byID[entry.ID]; found {
			title = facetTitle(row)
			switch {
			case !facetTaggable(row):
				state = "Protected"
			case !visible[entry.ID]:
				state = "Hidden"
			case d.marks[entry.ID]:
				state = "Marked"
			default:
				state = "In view"
			}
		}
		p = append(p, workbenchPick{entry.ID, title, state})
	}
	return p
}

func (d *facetDesk) ruleEntries(all []sessionView) []workbenchPick {
	out := make([]workbenchPick, 0, len(d.rules))
	for _, r := range d.rules {
		n := 0
		for _, row := range all {
			if workbenchRuleMatches(r, row, d.tags[row.ID], d.folders.ByID[row.ID]) {
				n++
			}
		}
		summary := fmt.Sprintf("%d match", n)
		if r.Search != "" {
			summary = "/ " + cleanUI(r.Search)
		}
		out = append(out, workbenchPick{r.Name, cleanUI(r.Name), summary})
	}
	return out
}

func workbenchRuleMatches(rule workbenchSmartRule, row sessionView, tags []string, membership string) bool {
	if (rule.Status != "" && rule.Status != facetClass(row)) ||
		(rule.Project != "" && rule.Project != facetProjectKey(row)) ||
		(rule.Tag != "" && !facetHas(tags, rule.Tag)) ||
		!workbenchFolderMatches(rule.Folder, membership) {
		return false
	}
	if rule.Query == "" {
		return true
	}
	// Literal matching, the same for a one-off filter and a stored rule.
	hay := row.Name + " " + row.ID + " " + facetProject(row) + " " + strings.Join(tags, " ")
	return strings.Contains(strings.ToLower(hay), strings.ToLower(rule.Query))
}

func (d *facetDesk) snapshotLayout(meta workbenchIndex) {
	if meta.layout != nil {
		d.layout = *meta.layout
	}
	if meta.rules != nil {
		d.rules = *meta.rules
	}
	if meta.folders != nil {
		d.folders = *meta.folders
	}
	if meta.journal != nil {
		d.journal = *meta.journal
	}
}

func (d *facetDesk) startFoldersMove(to string, vis []sessionView) {
	if d.isBatchLayout() && !d.batch.enabled {
		d.note = "Enter batch mode to file marked sessions"
		return
	}
	if to == workbenchFolderUnfiled {
		to = ""
	}
	d.start("file", to, vis)
	if d.review != nil {
		d.approval.folder = map[string]string{}
		for _, row := range d.review {
			d.approval.folder[row.ID] = d.folders.ByID[row.ID]
		}
	}
}

func (d *facetDesk) confirmOrganization(verb, label string, payload workbenchApproval) {
	// Empty [] rather than nil is an open review without session mutations.
	d.review, d.verb, d.label, d.reviewAt = []sessionView{}, verb, label, 0
	d.reviewHidden, d.reviewBlocked = 0, 0
	d.approval = payload
	d.note = ""
}

func (m harborModel) workbenchModalKeys(key string) (tea.Model, tea.Cmd) {
	d := m.facets
	switch key {
	case "esc", ".":
		d.dialog = workbenchDialog{}
		return m, nil
	}
	var choices []workbenchPick
	switch d.dialog.mode {
	case "rules":
		choices = d.ruleEntries(m.sessions)
	case "folders":
		choices = d.foldersFor(m.sessions)
	case "journal":
		choices = d.journalEntries(m.sessions)
	}
	d.dialog.at = facetClamp(d.dialog.at, len(choices))
	switch key {
	case "j", "down":
		d.dialog.at = facetClamp(d.dialog.at+1, len(choices))
		return m, nil
	case "k", "up":
		d.dialog.at = facetClamp(d.dialog.at-1, len(choices))
		return m, nil
	case "home":
		d.dialog.at = 0
		return m, nil
	case "end":
		d.dialog.at = max(0, len(choices)-1)
		return m, nil
	case "pgup":
		d.dialog.at = facetClamp(d.dialog.at-max(1, m.height-11), len(choices))
		return m, nil
	case "pgdown":
		d.dialog.at = facetClamp(d.dialog.at+max(1, m.height-11), len(choices))
		return m, nil
	}
	var chosen workbenchPick
	if len(choices) > 0 {
		chosen = choices[d.dialog.at]
	}
	switch d.dialog.mode {
	case "rules":
		switch key {
		case "n":
			d.editor, d.draft, d.note = "rule-create", "", ""
		case "e", "d":
			if len(choices) == 0 {
				break
			}
			rule := d.rules[d.dialog.at]
			verb := "rule-replace"
			if key == "d" {
				verb = "rule-drop"
			}
			d.confirmOrganization(verb, rule.Name, workbenchApproval{rule: rule, scope: m.workbenchSavedRuleScope()})
		case "enter":
			if len(choices) != 0 {
				rule := d.rules[d.dialog.at]
				if rule.Search != "" && !m.onSessionsHome() {
					d.note = "This lens uses Sessions content search. Open Sessions home to apply it."
					break
				}
				d.useRule(rule)
				if m.onSessionsHome() {
					m.archivedView = rule.Status == "Archived"
					m.setSearchQuery(rule.Search)
				}
				d.dialog, d.note, d.pane = workbenchDialog{}, "Saved lens applied · marks unchanged", 1
			}
		}
	case "folders":
		switch key {
		case "n":
			d.editor, d.draft, d.note = "folder-create", "", ""
		case "enter":
			if len(choices) > 0 {
				d.folder, d.note, d.activeRule = chosen.key, "Folder filter applied · marks unchanged", ""
				d.at, d.pane, d.focusID, d.dialog = 0, 1, "", workbenchDialog{}
			}
		case "m":
			if chosen.key != "" {
				d.startFoldersMove(chosen.key, m.workbenchVisibleRecords())
			} else {
				d.note = "Choose a named folder or Unfiled as the destination."
			}
		case "d":
			if chosen.key != "" && chosen.key != workbenchFolderUnfiled {
				ids := []string{}
				for id, f := range d.folders.ByID {
					if f == chosen.key {
						ids = append(ids, id)
					}
				}
				sort.Strings(ids)
				d.confirmOrganization("folder-drop", chosen.key, workbenchApproval{members: ids})
			}
		}
	case "journal":
		switch key {
		case "a":
			if d.isBatchLayout() && !d.batch.enabled {
				d.note = "Enter batch mode to save marked sessions"
				break
			}
			d.start("journal-add", "", m.workbenchVisibleRecords())
		case "d":
			if chosen.key != "" {
				d.confirmOrganization("journal-drop", chosen.label, workbenchApproval{members: []string{chosen.key}})
			}
		case "enter", "space", " ":
			index := -1
			for i, row := range m.workbenchVisibleRecords() {
				if row.ID == chosen.key && facetTaggable(row) {
					index = i
					if key != "enter" && (!d.isBatchLayout() || d.batch.enabled) {
						if d.marks[row.ID] {
							delete(d.marks, row.ID)
						} else {
							d.marks[row.ID] = true
						}
					}
					break
				}
			}
			if index >= 0 {
				d.at, d.focusID, d.pane, d.dialog = index, chosen.key, 1, workbenchDialog{}
				d.note = "Journal item in view · review is still required"
			} else {
				d.note = "This journal item is hidden, missing or protected. No marks changed."
			}
		}
	}
	return m, nil
}

func (d *facetDesk) closeReview() {
	d.review = nil
	d.approval = workbenchApproval{}
	d.verb = ""
}

func (m harborModel) organizationCommand(verb, label string, approved workbenchApproval, rows []sessionView) tea.Cmd {
	service := m.service
	return func() tea.Msg {
		r := facetResult{verb: verb}
		root, err := bridgeHome()
		if err != nil {
			r.failed = []string{err.Error()}
			return r
		}
		fail := func(err error) tea.Msg {
			r.failed = []string{err.Error()}
			return r
		}
		switch verb {
		case "rule-create", "rule-replace", "rule-drop":
			var next []workbenchSmartRule
			switch verb {
			case "rule-create":
				approved.scope.Name = label
				next, err = saveWorkbenchSmartRule(root, approved.scope)
			case "rule-replace":
				approved.scope.Name = label
				next, err = replaceWorkbenchSmartRule(root, approved.rule, approved.scope)
			case "rule-drop":
				next, err = deleteWorkbenchSmartRuleIfCurrent(root, approved.rule)
			}
			if err != nil {
				return fail(err)
			}
			r.indices.rules, r.notice = &next, map[string]string{"rule-create": "Lens saved · rules match new sessions", "rule-replace": "Saved lens updated", "rule-drop": "Saved lens deleted · sessions unchanged"}[verb]
		case "folder-create", "folder-drop", "file":
			var next workbenchFolders
			switch verb {
			case "folder-create":
				next, err = createWorkbenchFolder(root, label)
			case "folder-drop":
				next, err = dissolveWorkbenchFolder(root, label, approved.members)
			case "file":
				if err = workbenchFreshOrganization(service, rows, approved.scope, true); err == nil {
					next, err = assignWorkbenchFolder(root, rows, approved.folder, label)
				}
			}
			if err != nil {
				return fail(err)
			}
			r.done = facetSortedIDs(rows)
			r.indices.folders, r.notice = &next, map[string]string{"folder-create": "Folder created", "folder-drop": "Folder dissolved · sessions moved to Unfiled; no session records removed", "file": "Filed reviewed sessions · session records unchanged"}[verb]
		case "journal-add", "journal-drop":
			add := []workbenchIntent{}
			remove := []string{}
			if verb == "journal-add" {
				if err = workbenchFreshOrganization(service, rows, approved.scope, true); err != nil {
					return fail(err)
				}
				for _, row := range rows {
					add = append(add, workbenchIntent{ID: row.ID, Title: facetTitle(row)})
				}
			} else {
				remove = approved.members
			}
			next, err := editWorkbenchJournal(root, add, remove)
			if err != nil {
				return fail(err)
			}
			r.done = facetSortedIDs(rows)
			r.indices.journal, r.notice = &next, map[string]string{"journal-add": "Added reviewed IDs to Work Journal · no deletion permission saved", "journal-drop": "Removed intent only · session record unchanged"}[verb]
		default:
			return fail(errors.New("Unknown workbench action"))
		}
		return r
	}
}

func workbenchFreshOrganization(svc applicationService, rows []sessionView, scope workbenchSmartRule, checkScope bool) error {
	var tags map[string][]string
	var folders workbenchFolders
	if checkScope {
		root, err := bridgeHome()
		if err != nil {
			return err
		}
		tags, err = facetReadTags(root)
		if err != nil {
			return err
		}
		folders, err = readWorkbenchFolders(root)
		if err != nil {
			return err
		}
	}
	for _, seen := range rows {
		current, err := svc.Get(seen.ID)
		if err != nil {
			return fmt.Errorf("%s · %w", facetID(seen.ID), err)
		}
		if !facetSameOrganization(seen, current) {
			return fmt.Errorf("%s · record changed or protected; review again", facetID(seen.ID))
		}
		if checkScope && !workbenchRuleMatches(scope, current, tags[current.ID], folders.ByID[current.ID]) {
			return fmt.Errorf("%s · no longer matches the reviewed filters", facetID(seen.ID))
		}
	}
	return nil
}

func facetSameOrganization(seen, current sessionView) bool {
	return seen.ID == current.ID && seen.Name == current.Name && facetTaggable(current) && facetTaggable(seen) &&
		sameSession(seen.session, current.session) && sameRuntimeTargetForView(current, seen.Runtime, current.Runtime)
}

// The only destructive entry delegates all approvals to the shared batch kernel.
// Folder→tag→native record is the lock order; never acquire in reverse.
func workbenchRemove(svc applicationService, plan sessionBatchReview, scope workbenchSmartRule) tea.Cmd {
	return func() tea.Msg {
		r := facetResult{verb: "delete"}
		root, err := bridgeHome()
		if err != nil {
			r.failed = []string{err.Error()}
			return r
		}
		gate := func(row sessionView, remove func() error) (string, error) {
			removed := false
			next, e := withWorkbenchFolderIndex(root, func(index *workbenchFolders) (bool, error) {
				if !workbenchFolderMatches(scope.Folder, index.ByID[row.ID]) {
					return false, errors.New("folder membership changed; review again")
				}
				tags, err := facetMutateTags(root, func(labels map[string][]string) (bool, error) {
					if !workbenchRuleMatches(scope, row, labels[row.ID], index.ByID[row.ID]) {
						return false, errors.New("filter membership changed; review again")
					}
					if err := remove(); err != nil {
						return false, err
					}
					removed = true
					_, tagged := labels[row.ID]
					delete(labels, row.ID)
					return tagged, nil
				})
				if tags != nil {
					r.tags = tags
				}
				if err != nil && !removed {
					return false, err
				}
				if err != nil {
					r.warnings = append(r.warnings, facetID(row.ID)+" removed · label cleanup failed")
				}
				_, filed := index.ByID[row.ID]
				delete(index.ByID, row.ID)
				return filed, nil
			})
			if e == nil {
				r.indices.folders = &next
			}
			if removed && e != nil {
				return facetID(row.ID) + " removed · folder cleanup failed", nil
			}
			return "", e
		}
		b := executeSessionBatchRemove(svc, plan, gate)
		r.done = b.Removed
		r.warnings = append(r.warnings, b.Warnings...)
		if b.Err != nil {
			r.failed = append(r.failed, strings.TrimSpace(b.FailedID+" "+b.Err.Error()))
		}
		// Work Journal intentionally retains missing entries. They are intent
		// history rather than taxonomy and cannot be staged after removal.
		r.total = len(plan.Rows())
		return r
	}
}

func (m harborModel) workbenchSavedRuleScope() workbenchSmartRule {
	scope := m.facets.scope()
	if m.onSessionsHome() {
		scope.Search = m.searchQuery()
		if m.archivedView {
			scope.Status = "Archived"
		}
	}
	return scope
}
