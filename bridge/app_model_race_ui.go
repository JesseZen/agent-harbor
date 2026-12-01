package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func (m harborModel) modelRacePage() (uiPage, bool) {
	if m.screen != raceModelsScreen {
		return uiPage{}, false
	}
	return m.raceModelsPage(), true
}

func (m harborModel) raceModelsPage() uiPage {
	p := newUIPage(m.width, 10000)
	p.title("Models · " + m.race.instanceName)
	p.PinnedTop = 1

	rows := m.raceFilteredCatalog(m.race.modelsFilter)
	metaParts := []string{}
	if m.race.instanceID != "" {
		metaParts = append(metaParts, cleanUI(m.race.instanceID))
	}
	if m.race.instanceAddress != "" {
		metaParts = append(metaParts, cleanUI(m.race.instanceAddress))
	}
	if !m.race.catalogLoading && m.race.catalogErr == "" {
		metaParts = append(metaParts, fmt.Sprintf("%d models", len(m.race.catalog)))
	}
	sub := paint(fg("muted"), strings.Join(metaParts, " · "))
	if m.race.openingWeb {
		sub += paint(fg("brand").Bold(true), " · Opening Web")
	}
	p.line(ansi.Truncate(sub, max(1, m.width-2), "…"))

	if m.notice != "" {
		role := "warn"
		if ordinaryNotice(m.notice) {
			role = "ok"
		}
		for _, line := range strings.Split(ansi.Wrap(cleanUI(m.notice), max(1, m.width-2), ""), "\n") {
			p.line(paint(fg(role), line))
		}
	}

	p.search(m.race.modelsFilter, "Search models and groups", m.race.modelsSearching, m.input)

	footer := newUIPage(m.width, 10000)
	raceDisabled := ""
	if m.race.openingWeb {
		raceDisabled = "Opening Model Race in browser…"
	} else if len(m.race.catalog) == 0 && m.race.catalogErr != "" {
		raceDisabled = "Load gateway models before opening Model Race"
	}
	if m.race.modelsSearching {
		footer.Hint = "Type search · ↑↓ select · ↵ list · ⎋ clear"
	} else {
		footer.shortcut(uiAction{ID: "race-models:race", Label: "Race (Web)", Key: "enter", Primary: true, Disabled: raceDisabled}, false)
		footer.shortcut(uiAction{ID: "race-models:refresh", Label: "Refresh", Key: "r"}, false)
		footer.shortcut(uiAction{ID: "race-models:esc", Label: "Back", Key: "esc"}, false)
		footer.Hint = "↑↓/jk select · / search · ? help"
	}
	footerBar := footer.shortcutBar()

	bodyBudget := max(1, m.height-len(footerBar.Lines)-len(p.Lines))

	switch {
	case m.race.catalogLoading && len(m.race.catalog) == 0:
		p.emptyState("Loading models from " + cleanUI(m.race.instanceName) + "…")
	case m.race.catalogErr != "" && len(m.race.catalog) == 0:
		p.line(paint(fg("bad"), "Failed to load models: "+cleanUI(m.race.catalogErr)))
	case len(rows) == 0 && m.race.modelsFilter != "":
		p.emptyState("No matching models.")
	case len(rows) == 0:
		p.emptyState("No models returned by this Magpie gateway.")
	default:
		cursor := max(0, min(m.race.modelsCursor, len(rows)-1))
		focused := rows[cursor]

		infoLines := 0
		if bodyBudget >= 6 {
			infoLines = 2
			if bodyBudget >= 10 && strings.TrimSpace(focused.Description) != "" {
				infoLines = 3
			}
		}
		listCap := max(1, bodyBudget-infoLines)

		showGroups := false
		if strings.TrimSpace(m.race.modelsFilter) == "" && len(rows) > 0 {
			distinct := map[string]bool{}
			hasNamed := false
			for _, r := range rows {
				gk, _ := catalogModelGroup(r)
				distinct[gk] = true
				if gk != "other" {
					hasNamed = true
				}
			}
			showGroups = len(distinct) >= 2 || (hasNamed && len(rows) >= 3)
		}

		type displayItem struct {
			isGroup bool
			title   string
			count   int
			rowIdx  int
		}
		var items []displayItem
		cursorItemIdx := 0
		if showGroups {
			for i := 0; i < len(rows); {
				gk, gtitle := catalogModelGroup(rows[i])
				j := i + 1
				for j < len(rows) {
					nk, _ := catalogModelGroup(rows[j])
					if nk != gk {
						break
					}
					j++
				}
				items = append(items, displayItem{isGroup: true, title: gtitle, count: j - i})
				for k := i; k < j; k++ {
					if k == cursor {
						cursorItemIdx = len(items)
					}
					items = append(items, displayItem{rowIdx: k})
				}
				i = j
			}
		} else {
			items = make([]displayItem, len(rows))
			for i := range rows {
				items[i] = displayItem{rowIdx: i}
			}
			cursorItemIdx = cursor
		}

		start := m.listStart(cursorItemIdx, listCap)
		if start > 0 && start < len(items) && !items[start].isGroup && items[start-1].isGroup && cursorItemIdx-(start-1) < listCap {
			start--
		}
		p.ListStart = start

		maxIDW := 0
		for _, r := range rows {
			if w := ansi.StringWidth(r.ID); w > maxIDW {
				maxIDW = w
			}
		}
		maxCol := max(18, (m.width-2)*48/100)
		p.FieldColumn = max(18, min(maxIDW+6, maxCol))

		listTop := len(p.Lines)
		for i := start; i < min(len(items), start+listCap); i++ {
			it := items[i]
			if it.isGroup {
				p.groupBand(it.title, strconv.Itoa(it.count))
				continue
			}
			cm := rows[it.rowIdx]
			noteText := catalogModelRowNote(cm, showGroups)
			id := "race-model:" + cm.ID
			p.listRow(id, "", cm.ID, noteText, m.rowStyle(id, it.rowIdx == cursor && !m.race.modelsSearching, false))
			if m.race.modelsFilter != "" {
				p.Lines[len(p.Lines)-1] = highlightSearch(p.Lines[len(p.Lines)-1], m.race.modelsFilter)
			}
		}
		p.scrollRail(listTop, len(p.Lines)-listTop, len(items), start)

		if infoLines > 0 {
			div := "─"
			if asciiUI() {
				div = "-"
			}
			p.line(paint(fg("border"), strings.Repeat(div, max(1, m.width-2))))
			efforts := m.raceModelEfforts(focused.ID)
			effortText := "Efforts: none advertised"
			if len(efforts) > 0 {
				effortText = "Efforts: " + strings.Join(efforts, " · ")
				if focused.DefaultEffort != "" {
					effortText += " (default: " + cleanUI(focused.DefaultEffort) + ")"
				}
			}
			headParts := []string{cleanUI(focused.ID)}
			if focused.DisplayName != "" && !sameModelToken(focused.DisplayName, focused.ID) {
				headParts = append(headParts, cleanUI(focused.DisplayName))
			}
			headParts = append(headParts, effortText)
			p.line(paint(fg("value"), ansi.Truncate(strings.Join(headParts, " · "), max(1, m.width-2), "…")))
			if infoLines >= 3 {
				desc := cleanMagpieModelDescription(focused.Description, focused.MagpieLabel)
				if desc == "" {
					desc = cleanUI(focused.Description)
				}
				if desc != "" {
					p.line(paint(fg("muted"), ansi.Truncate(desc, max(1, m.width-2), "…")))
				}
			}
		}
	}

	return p.dockFooter(footerBar, m.height, 0)
}
