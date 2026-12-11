package main

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m harborModel) homeJournalEntries() ([]workbenchPick, map[string]bool) {
	entries := m.facets.journalEntries(m.sessions)
	visible := map[string]bool{}
	if len(entries) != 0 {
		for _, record := range m.homeVisibleRecords() {
			visible[record.ID] = facetTaggable(record)
		}
	}
	for i := range entries {
		if !visible[entries[i].key] && (entries[i].summary == "In view" || entries[i].summary == "Marked") {
			entries[i].summary = "Hidden"
		}
	}
	return entries, visible
}

func (m harborModel) homeJournalOpen() bool {
	d := m.facets
	return d.dialog.mode == "journal" && d.review == nil && d.editor == "" && !d.busy && !d.receiptOpen
}

func (m harborModel) homeJournalLayout(p uiPage) uiPage {
	d := m.facets
	items, visible := m.homeJournalEntries()
	at := facetClamp(d.dialog.at, len(items))
	w := max(1, p.Width-2)
	p.Pressed = m.pressedFooterAction()
	p.line(fdStrong("section", "WORK JOURNAL"))
	p.line(fdColor("label", "Saved intent only · every record action needs review"))
	p.line(fdRule(w))
	if len(items) > 0 {
		if visible[items[at].key] {
			p.shortcut(uiAction{ID: "journal:enter", Key: "enter", Label: "Jump"}, false)
			if d.batch.enabled {
				p.shortcut(uiAction{ID: "journal:space", Key: "space", Label: "Toggle mark"}, false)
			}
		}
		p.shortcut(uiAction{ID: "journal:d", Key: "d", Label: "Remove intent"}, false)
	}
	if d.batch.enabled && len(m.homeTagTargets()) != 0 {
		p.shortcut(uiAction{ID: "journal:a", Key: "a", Label: "Add visible marks"}, false)
	}
	p.shortcut(uiAction{ID: "journal:esc", Key: "esc", Label: "Back"}, false)
	if len(items) > 1 {
		p.Hint = "↑↓ Select"
	}
	footer := p.shortcutBar()
	if len(items) == 0 {
		p.line(fdColor("label", "No saved entries. Mark sessions to add them here."))
	} else {
		limit := max(1, p.Height-len(p.Lines)-len(footer.Lines)-1)
		start, end := fdWindow(at, len(items), limit)
		for i := start; i < end; i++ {
			entry := items[i]
			p.hit(fmt.Sprintf("journal-row:%d", i), 1, len(p.Lines), w, 1)
			right := fdColor("label", cleanUI(entry.summary))
			name := fmt.Sprintf("%02d  %s", i+1, cleanUI(entry.label))
			p.line(fdCursor(i == at) + facetFit(name, max(1, w-4-ansi.StringWidth(right))) + "  " + right)
		}
	}
	if d.note != "" {
		p.line(fdColor("warn", cleanUI(d.note)))
	}
	return p.dockFooter(footer, p.Height, 0)
}

func (m harborModel) homeJournalClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft {
		return m, nil
	}
	target := m.cachedHitTarget(msg.X, msg.Y)
	if k, ok := strings.CutPrefix(target, "journal:"); ok {
		switch k {
		case "enter", "space", "a", "d", "esc":
			return m.homeOrganizationKey(uiKey(k))
		}
	}
	if raw, ok := strings.CutPrefix(target, "journal-row:"); ok {
		if i, err := strconv.Atoi(raw); err == nil && i >= 0 && i < len(m.facets.journal) {
			m.facets.dialog.at = i
		}
	}
	return m, nil
}
