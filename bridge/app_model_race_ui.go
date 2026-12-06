package main

import (
	"fmt"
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

	m.raceWebAccessPanel(&p)
	p.search(m.race.modelsFilter, "Search models and groups", m.race.modelsSearching, m.input)

	footer := newUIPage(m.width, 10000)
	raceDisabled := ""
	if m.race.openingWeb {
		raceDisabled = "Opening Model Race in browser…"
	}
	if m.race.modelsSearching {
		footer.Hint = "Type search · ↑↓ select · ↵ list · ⎋ clear"
	} else {
		footer.shortcut(uiAction{ID: "race-models:race", Label: "Race (Web)", Key: "enter", Primary: true, Disabled: raceDisabled}, false)
		footer.shortcut(uiAction{ID: "race-models:refresh", Label: "Refresh", Key: "r"}, false)
		if m.race.webAccess != nil {
			footer.shortcut(uiAction{ID: "race-access:dismiss", Label: "Dismiss link", Key: "esc"}, false)
		} else {
			footer.shortcut(uiAction{ID: "race-models:esc", Label: "Back", Key: "esc"}, false)
		}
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
		p.list(uiListSpec{Items: nil, EmptyText: "No matching models."})
	case len(rows) == 0:
		p.list(uiListSpec{Items: nil, EmptyText: "No models returned by this Magpie gateway."})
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

		listItems := make([]uiListItem, len(rows))
		for i, cm := range rows {
			gk, gtitle := catalogModelGroup(cm)
			label := cm.ID
			if provider, model, ok := strings.Cut(label, "/"); showGroups && ok && gk == "provider:"+strings.ToLower(provider) {
				label = model
			}
			note := ""
			if p.Width >= 60 {
				note = catalogModelRowNote(cm, showGroups)
			}
			id := "race-model:" + cm.ID
			listItems[i] = uiListItem{
				ID:         id,
				Label:      label,
				Value:      note,
				GroupKey:   gk,
				GroupTitle: gtitle,
				Row:        m.rowStyle(id, i == cursor && !m.race.modelsSearching, false),
			}
		}

		p.list(uiListSpec{
			Pointer:       m.mousePosition,
			Items:         listItems,
			Height:        listCap,
			Cursor:        cursor,
			ShowGroups:    showGroups,
			Query:         m.race.modelsFilter,
			WindowStartFn: m.listWindowStart,
		})

		if infoLines > 0 {
			lineW := uiListLineWidth(m.width)
			div := "─"
			ellipsis := "…"
			if asciiUI() {
				div = "-"
				ellipsis = "."
			}
			p.line(paint(fg("border"), strings.Repeat(div, lineW)))
			efforts := m.raceModelEfforts(focused.ID)
			effortText := "Efforts: none advertised"
			if len(efforts) > 0 {
				effortText = "Efforts: " + strings.Join(efforts, " · ")
				if ansi.StringWidth(effortText) > lineW {
					effortText = "Effort " + strings.Join(efforts, "/")
				}
				if focused.DefaultEffort != "" {
					defaultNote := " (default: " + cleanUI(focused.DefaultEffort) + ")"
					if ansi.StringWidth(effortText+defaultNote) <= lineW {
						effortText += defaultNote
					}
				}
			}
			p.line(paint(fg("value"), ansi.Truncate(effortText, lineW, ellipsis)))
			if infoLines >= 3 {
				desc := cleanMagpieModelDescription(focused.Description, focused.MagpieLabel)
				if desc == "" {
					desc = cleanUI(focused.Description)
				}
				if desc != "" {
					p.line(paint(fg("muted"), ansi.Truncate(desc, lineW, ellipsis)))
				}
			}
		}
	}

	return p.dockFooter(footerBar, m.height, m.scroll)
}

func (m harborModel) raceWebAccessPanel(p *uiPage) {
	result := m.race.webAccess
	if result == nil {
		return
	}
	uiNarrowGroupBand(p, "Race Web access", "Esc dismiss")
	rows := []string{fmt.Sprintf("Race Web listening on 127.0.0.1:%d", result.Port)}
	if result.BrowserSkippedReason != "" {
		rows = append(rows, result.BrowserSkippedReason)
	}
	rows = append(rows, raceWebTunnel(result.Port), "Open locally: "+result.AuthURL)
	for _, row := range rows {
		width := uiNarrowSafeWidth(p.Width)
		wrapped := ansi.Hardwrap(ansi.Wrap(cleanUI(row), width, ""), width, false)
		for _, line := range strings.Split(wrapped, "\n") {
			p.line(paint(fg("value"), line))
		}
	}
}
