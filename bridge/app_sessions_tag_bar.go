package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/cursor"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type homeTagMode int

const (
	homeFilterTag homeTagMode = iota
	homeAddTag
	homeRemoveTag
)

var homeTagModes = [...]string{"Filter", "Add", "Remove"}

// A second input state, not a second visible search control. Switching modes
// reuses uiPage.search, while the ordinary query, input and focus stay intact.
type homeTagBar struct {
	field    textinput.Model
	mode     homeTagMode
	at       int
	fromPeek string
	fromPane int
	batch    bool
	rows     []sessionView
	note     string
}

func (m harborModel) homeTagTargets() []sessionView {
	visible := m.homeVisibleRecords()
	if m.facets.batch.enabled {
		out := []sessionView{}
		for _, row := range m.facets.marked(visible) {
			if facetTaggable(row) {
				out = append(out, row)
			}
		}
		return out
	}
	if row, ok := m.selected(); ok && facetTaggable(row) && homeFindRecord(visible, row.ID) >= 0 {
		return []sessionView{row}
	}
	return nil
}

func (m harborModel) openHomeTagBar(mode homeTagMode) (tea.Model, tea.Cmd, bool) {
	d, h := m.facets, m.home
	field := textinput.New()
	field.CharLimit = 24
	bar := &homeTagBar{field: field, mode: mode, fromPeek: h.peek, fromPane: d.pane, batch: d.batch.enabled, rows: m.homeTagTargets()}
	h.tagBar, h.peek = bar, ""
	return m, bar.field.Focus(), true
}

func (m *harborModel) closeHomeTagBar(restore bool) {
	if bar := m.home.tagBar; bar != nil {
		bar.field.Blur()
		m.home.tagBar = nil
		if restore {
			m.home.peek, m.facets.pane = bar.fromPeek, bar.fromPane
		} else {
			m.home.peek, m.facets.pane = "", 1
		}
	}
}

func (m harborModel) homeTagOptions() []string {
	bar, d := m.home.tagBar, m.facets
	filter := strings.ToLower(strings.TrimSpace(bar.field.Value()))
	set := map[string]bool{}
	add := func(labels []string) {
		for _, label := range labels {
			if strings.Contains(label, filter) {
				set[label] = true
			}
		}
	}
	if bar.mode == homeRemoveTag {
		for _, row := range bar.rows {
			add(d.tags[row.ID])
		}
	} else {
		for _, labels := range d.tags {
			add(labels)
		}
	}
	options := make([]string, 0, len(set))
	for label := range set {
		options = append(options, label)
	}
	slices.Sort(options)
	return options
}

func (m harborModel) homeTagApply() (tea.Model, tea.Cmd, bool) {
	bar, d := m.home.tagBar, m.facets
	if d.loading {
		bar.note = "Tags are loading. Your input is kept."
		return m, nil, true
	}
	options := m.homeTagOptions()
	var label string
	if bar.mode == homeAddTag && strings.TrimSpace(bar.field.Value()) != "" {
		label = bar.field.Value()
	} else if len(options) != 0 {
		label = options[facetClamp(bar.at, len(options))]
	}
	if label == "" {
		if bar.mode == homeAddTag {
			bar.note = "Type a tag to review."
		} else {
			bar.note = "No matching saved tag."
		}
		return m, nil, true
	}
	label, err := facetTagValue(label)
	if err != nil {
		bar.note = err.Error()
		return m, nil, true
	}
	if bar.mode == homeFilterTag {
		m.closeHomeTagBar(false)
		m.homeApplyOpt(facetOpt{kind: "tag", value: label})
		return m, nil, true
	}
	current := m.homeTagTargets()
	if len(current) == 0 || len(bar.rows) == 0 {
		bar.note = "Focus a verified session or mark visible records first."
		return m, nil, true
	}
	seen := map[string]sessionView{}
	for _, row := range bar.rows {
		seen[row.ID] = row
	}
	if bar.batch != d.batch.enabled || len(current) != len(bar.rows) || len(seen) != len(bar.rows) {
		bar.note = "Selection changed. Reopen Tags to review the new scope."
		return m, nil, true
	}
	for _, row := range current {
		old, exists := seen[row.ID]
		if !exists || !facetSameOrganization(old, row) {
			bar.note = "Selection changed. Reopen Tags to review the new scope."
			return m, nil, true
		}
		delete(seen, row.ID)
	}
	verb := "tag"
	if bar.mode == homeRemoveTag {
		verb = "untag"
	}
	if bar.batch {
		d.start(verb, label, m.homeVisibleRecords())
		if d.review == nil {
			bar.note = d.note
			return m, nil, true
		}
	} else {
		d.confirmOrganization(verb, label, workbenchApproval{scope: d.scope()})
		d.review = current
	}
	m.closeHomeTagBar(false)
	return m, nil, true
}

func (m harborModel) homeTagInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	bar := m.home.tagBar
	if _, delta, ok := wheelDelta(msg); ok {
		bar.at, bar.note = facetClamp(bar.at+delta, len(m.homeTagOptions())), ""
		return m, nil, true
	}
	switch v := msg.(type) {
	case tea.KeyPressMsg:
		switch v.String() {
		case "esc", "ctrl+c":
			m.closeHomeTagBar(true)
			return m, nil, true
		case "tab", "shift+tab":
			delta := homeTagMode(1)
			if v.String() == "shift+tab" {
				delta = 2
			}
			bar.mode, bar.at, bar.note = (bar.mode+delta)%3, 0, ""
			return m, nil, true
		case "up", "down":
			delta := 1
			if v.String() == "up" {
				delta = -1
			}
			bar.at, bar.note = facetClamp(bar.at+delta, len(m.homeTagOptions())), ""
			return m, nil, true
		case "enter":
			return m.homeTagApply()
		}
	case tea.MouseClickMsg:
		if v.Button != tea.MouseLeft {
			return m, nil, true
		}
		target := m.cachedHitTarget(v.X, v.Y)
		if target == winCloseID {
			m.closeHomeTagBar(true)
			next, cmd := m.closePopup()
			return next, cmd, true
		}
		if target == "home-tag:back" || target == winBackID {
			m.closeHomeTagBar(true)
		} else if target == "home-tag:mode" {
			bar.mode, bar.at, bar.note = (bar.mode+1)%3, 0, ""
		} else if target == "home-tag:apply" {
			return m.homeTagApply()
		} else if i, err := strconv.Atoi(strings.TrimPrefix(target, "home-tag:mode:")); err == nil && strings.HasPrefix(target, "home-tag:mode:") && i >= 0 && i < len(homeTagModes) {
			bar.mode, bar.at, bar.note = homeTagMode(i), 0, ""
		} else if i, err := strconv.Atoi(strings.TrimPrefix(target, "home-tag:pick:")); err == nil && strings.HasPrefix(target, "home-tag:pick:") {
			choices := m.homeTagOptions()
			if i >= 0 && i < len(choices) {
				if bar.mode == homeAddTag {
					bar.field.SetValue(choices[i])
					bar.field.CursorEnd()
				} else if bar.at == i {
					return m.homeTagApply()
				}
				bar.at, bar.note = i, ""
			}
		}
		return m, nil, true
	case tea.PasteMsg, cursor.BlinkMsg:
	default:
		_, mouse := msg.(tea.MouseMsg)
		return m, nil, mouse
	}
	previous := bar.field.Value()
	var cmd tea.Cmd
	bar.field, cmd = bar.field.Update(msg)
	if bar.field.Value() != previous {
		bar.at, bar.note = 0, ""
	}
	return m, cmd, true
}

func (m harborModel) renderHomeTagBar(p *uiPage) {
	bar := m.home.tagBar
	row := fdStrong("section", "Tags") + "   "
	x := 1 + ansi.StringWidth(row)
	for i, label := range homeTagModes {
		role := "label"
		text := " " + label + " "
		if homeTagMode(i) == bar.mode {
			role, text = "brand", "["+label+"]"
		}
		row += fdStrong(role, text) + " "
		p.hit(fmt.Sprintf("home-tag:mode:%d", i), x, len(p.Lines), ansi.StringWidth(text), 1)
		x += ansi.StringWidth(text) + 1
	}
	if bar.mode != homeFilterTag && len(bar.rows) == 1 {
		row += " · " + fdColor("label", facetTitle(bar.rows[0])+" · "+facetProject(bar.rows[0]))
	} else if bar.mode != homeFilterTag && len(bar.rows) > 1 {
		row += fdColor("label", fmt.Sprintf(" · %d visible marks", len(bar.rows)))
	}
	p.line(row)
	placeholder := [...]string{"Find a saved tag", "Type a tag to add", "Find a tag to remove"}[bar.mode]
	p.search(bar.field.Value(), placeholder, true, bar.field)
	options := m.homeTagOptions()
	switch {
	case bar.note != "":
		p.line(fdColor("warn", cleanUI(bar.note)))
	case m.facets.loading:
		p.line(fdColor("label", "Loading saved tags…"))
	case len(options) == 0 && bar.mode == homeAddTag:
		p.line(fdColor("label", "Enter reviews the typed tag."))
	case len(options) == 0:
		p.line(fdColor("label", "No matching saved tag."))
	default:
		at := facetClamp(bar.at, len(options))
		p.hit(fmt.Sprintf("home-tag:pick:%d", at), 1, len(p.Lines), max(1, p.Width-2), 1)
		p.line(fdCursor(true) + fdShownTag(options[at]) + fdColor("label", fmt.Sprintf("  %d of %d", at+1, len(options))))
	}
}

func (m harborModel) homeTagFooter(p *uiPage) {
	p.Actions = nil
	apply := "Filter"
	if m.home.tagBar.mode != homeFilterTag {
		apply = "Review"
	}
	p.shortcuts([]uiAction{{ID: "home-tag:apply", Key: "enter", Label: apply},
		{ID: "home-tag:mode", Key: "tab", Label: "Mode"}, {ID: "home-tag:back", Key: "esc", Label: "Back"}}, "")
	if len(m.homeTagOptions()) > 1 {
		p.Hint = "↑↓ Tags"
	} else {
		p.Hint = ""
	}
}
