package main

import (
	"strconv"
	"strings"
)

type workbenchLayoutChoice struct {
	Layout             workbenchLayout
	Label, Description string
	Default            bool
}

func workbenchLayoutChoices() []workbenchLayoutChoice {
	return []workbenchLayoutChoice{
		{workbenchLayoutFacet, "Facet Desk", "Browse with project, state and tag filters.", true},
		{workbenchLayoutFacetPreview, "Facet Desk + Preview", "Same filters, detail beside the list when room allows.", false},
		{workbenchLayoutLens, "Smart Lens", "Reopen saved filters that update with your sessions.", false},
		{workbenchLayoutInbox, "Inbox", "Organize sessions into folders and review attention signals.", false},
		{workbenchLayoutJournal, "Work Journal", "Park a list of records to review later.", false},
	}
}
func workbenchLayoutLabel(layout workbenchLayout) string {
	for _, choice := range workbenchLayoutChoices() {
		if choice.Layout == layout || !layout.valid() && choice.Default {
			return choice.Label
		}
	}
	return ""
}

// The picker reports a choice; it never applies it or touches a journal,
// selection, service, or settings file. Cursor and live layout are distinct.
type workbenchLayoutPicker struct {
	current workbenchLayout
	cursor  int
	hover   string
}

func newWorkbenchLayoutPicker(current workbenchLayout) workbenchLayoutPicker {
	if !current.valid() {
		current = workbenchLayoutFacet
	}
	p := workbenchLayoutPicker{current: current}
	for i, choice := range workbenchLayoutChoices() {
		if choice.Layout == current {
			p.cursor = i
			break
		}
	}
	return p
}
func (p *workbenchLayoutPicker) key(key string) (chosen workbenchLayout, accepted, closed bool) {
	choices := workbenchLayoutChoices()
	switch key {
	case "up", "k", "shift+tab":
		p.cursor = (p.cursor + len(choices) - 1) % len(choices)
	case "down", "j", "tab":
		p.cursor = (p.cursor + 1) % len(choices)
	case "home":
		p.cursor = 0
	case "end":
		p.cursor = len(choices) - 1
	case "enter":
		return choices[p.cursor].Layout, true, true
	case "esc", "ctrl+c", "q":
		return p.current, false, true
	default:
		if len(key) == 1 && key[0] >= '1' && int(key[0]-'1') < len(choices) {
			p.cursor = int(key[0] - '1')
		}
	}
	return p.current, false, false
}
func (p *workbenchLayoutPicker) click(id string) (chosen workbenchLayout, accepted, closed bool) {
	switch id {
	case "layout-confirm":
		return p.key("enter")
	case "layout-cancel":
		return p.key("esc")
	}
	for i, choice := range workbenchLayoutChoices() {
		if id == "layout:"+string(choice.Layout) {
			if p.cursor == i {
				return p.key("enter")
			}
			p.cursor = i
			break
		}
	}
	return p.current, false, false
}
func (p workbenchLayoutPicker) page(w, h int) uiPage {
	page := newUIPage(w, h)
	page.title("Settings › Sessions layout")
	page.line(paint(fg("label"), "Changes only how Sessions opens."))
	page.line("")
	page.PinnedTop = len(page.Lines)
	cursorY := len(page.Lines)
	for i, c := range workbenchLayoutChoices() {
		id := "layout:" + string(c.Layout)
		label := c.Label
		current := c.Layout == p.current
		switch {
		case current && c.Default:
			label += " (current, default)"
		case current:
			label += " (current)"
		case c.Default:
			label += " (default)"
		}
		if i == p.cursor {
			cursorY = len(page.Lines)
		}
		page.choiceRow(uiChoiceRow{ID: id, Key: strconv.Itoa(i + 1), Label: label, Meta: c.Description, Wrap: true,
			Row: uiRowStyle{cursor: i == p.cursor, selected: current, hovered: p.hover == id}})
	}
	page.line("")
	page.line(paint(fg("label"), "Marks, folders, saved filters and journal stay as they are."))
	footer := newUIPage(w, h)
	footer.shortcuts([]uiAction{{ID: "layout-confirm", Key: "enter", Label: "Use layout", Primary: true}, {ID: "layout-cancel", Key: "esc", Label: "Back"}}, "")
	footer.Hint = "↑↓/jk  select · 1–5 preview"
	bar := footer.shortcutBar()
	avail := max(1, h-page.PinnedTop-len(bar.Lines))
	scroll := max(0, cursorY-page.PinnedTop-avail+2)
	return page.dockFooter(bar, h, scroll)
}

// Avoid spreading literal select IDs on the integrating Settings page.
func workbenchLayoutTarget(id string) bool {
	return id == "layout-confirm" || id == "layout-cancel" || strings.HasPrefix(id, "layout:")
}
