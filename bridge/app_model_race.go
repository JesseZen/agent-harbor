package main

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const raceModelsScreen = "race-models"

// modelRaceService is the UI-owned seam over *modelRace so UI tests can inject fakes.
type modelRaceService interface {
	Catalog(instanceID string) ([]catalogModel, error)
	OpenWeb(instanceID, prefillModel string) (raceWebOpenResult, error)
}

func (*modelRace) OpenWeb(instanceID, prefillModel string) (raceWebOpenResult, error) {
	options := raceWebOpenOptions{Model: prefillModel}
	if instanceID != "" {
		options.TargetID = "magpie:" + instanceID
	}
	return openRaceWeb(options)
}

var _ modelRaceService = (*modelRace)(nil)

type modelRaceUIState struct {
	instanceID       string
	instanceIdentity string
	instanceName     string
	instanceAddress  string
	instanceKind     string

	catalog        []catalogModel
	catalogLoading bool
	catalogErr     string
	catalogGen     uint64

	modelsFilter    string
	modelsSearching bool
	modelsCursor    int

	openingWeb bool
	webGen     uint64
	webAccess  *raceWebOpenResult
}

func (r modelRaceUIState) modelsListState() uiListState {
	return uiListState{
		Cursor:    r.modelsCursor,
		Query:     r.modelsFilter,
		Searching: r.modelsSearching,
	}
}

func (r *modelRaceUIState) setModelsListState(st uiListState) {
	r.modelsCursor = st.Cursor
	r.modelsFilter = st.Query
	r.modelsSearching = st.Searching
}

type appRaceCatalogLoaded struct {
	gen        uint64
	instanceID string
	identity   string
	models     []catalogModel
	err        error
}

type appRaceWebOpened struct {
	gen    uint64
	result raceWebOpenResult
	err    error
}

func (m harborModel) modelRaceEditingText() bool {
	return m.screen == raceModelsScreen && m.race.modelsSearching
}

func (m harborModel) openModelRaceModels(r instanceReport) (tea.Model, tea.Cmd) {
	identity := modelRaceInstanceIdentity(r.magpieInstance)
	sameTarget := m.race.instanceID == r.ID && m.race.instanceIdentity == identity
	m.race.instanceID = r.ID
	m.race.instanceIdentity = identity
	m.race.instanceName = r.Name
	if m.race.instanceName == "" {
		m.race.instanceName = r.ID
	}
	m.race.instanceAddress = r.Address
	m.race.instanceKind = r.Kind
	if !sameTarget {
		m.race.catalog = nil
		m.race.catalogErr = ""
		m.race.modelsFilter = ""
		m.race.modelsCursor = 0
	}
	m.race.modelsSearching = false
	m.input.Blur()
	m.searchFocus = ""
	m.uiFocus = ""
	m.scroll = 0
	m.notice = ""
	m.screen = raceModelsScreen
	return m, m.beginRaceCatalogLoad()
}

func (m *harborModel) beginRaceCatalogLoad() tea.Cmd {
	if m.raceSvc == nil || m.race.instanceID == "" {
		return nil
	}
	m.race.catalogLoading = true
	m.race.catalogErr = ""
	m.race.catalogGen++
	gen := m.race.catalogGen
	id := m.race.instanceID
	identity := m.race.instanceIdentity
	svc := m.raceSvc
	return func() tea.Msg {
		models, err := svc.Catalog(id)
		return appRaceCatalogLoaded{gen: gen, instanceID: id, identity: identity, models: models, err: err}
	}
}

func (m harborModel) openModelRaceWeb(prefillModel string) (tea.Model, tea.Cmd) {
	if m.raceSvc == nil {
		m.notice = "Model Race Web is unavailable."
		return m, nil
	}
	if m.race.openingWeb {
		return m, nil
	}
	m.race.openingWeb = true
	m.race.webGen++
	gen := m.race.webGen
	id := ""
	if m.screen == raceModelsScreen {
		id = m.race.instanceID
	}
	svc := m.raceSvc
	m.notice = "Opening Model Race in browser…"
	return m, func() tea.Msg {
		result, err := svc.OpenWeb(id, prefillModel)
		return appRaceWebOpened{gen: gen, result: result, err: err}
	}
}

func (m harborModel) raceFilteredCatalog(query string) []catalogModel {
	if len(m.race.catalog) == 0 {
		return nil
	}
	if strings.TrimSpace(query) == "" {
		return groupCatalogModels(m.race.catalog)
	}
	texts := make([]string, len(m.race.catalog))
	for i, cm := range m.race.catalog {
		texts[i] = strings.Join([]string{
			cm.ID,
			cm.DisplayName,
			cm.MagpieLabel,
			cm.OwnedBy,
			cm.Description,
			strings.Join(cm.SupportedEfforts, " "),
		}, " ")
	}
	hits := searchMatches(query, texts)
	lowQ := strings.ToLower(strings.TrimSpace(query))
	direct := make([]catalogModel, 0, len(hits))
	fuzzyOnly := make([]catalogModel, 0, len(hits))
	for _, h := range hits {
		cm := m.race.catalog[h.Index]
		if strings.Contains(strings.ToLower(cm.ID), lowQ) || strings.Contains(strings.ToLower(cm.DisplayName), lowQ) {
			direct = append(direct, cm)
		} else {
			fuzzyOnly = append(fuzzyOnly, cm)
		}
	}
	return append(direct, fuzzyOnly...)
}

func (m harborModel) raceCatalogModel(id string) (catalogModel, bool) {
	for _, cm := range m.race.catalog {
		if cm.ID == id {
			return cm, true
		}
	}
	return catalogModel{}, false
}

func (m harborModel) raceModelEfforts(id string) []string {
	cm, ok := m.raceCatalogModel(id)
	if !ok {
		return nil
	}
	var efforts []string
	for _, e := range cm.SupportedEfforts {
		efforts = appendCodexEffort(efforts, e)
	}
	return efforts
}

func (m harborModel) modelRacePageInput(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch v := msg.(type) {
	case appRaceCatalogLoaded:
		if v.gen != m.race.catalogGen || v.instanceID != m.race.instanceID || v.identity != m.race.instanceIdentity {
			return m, nil, true
		}
		m.race.catalogLoading = false
		if v.err != nil {
			m.race.catalogErr = v.err.Error()
		} else {
			m.race.catalogErr = ""
			m.race.catalog = slices.Clone(v.models)
			rows := m.raceFilteredCatalog(m.race.modelsFilter)
			st := m.race.modelsListState()
			st.Clamp(len(rows))
			m.race.setModelsListState(st)
		}
		return m, nil, true

	case appRaceWebOpened:
		if v.gen != m.race.webGen {
			return m, nil, true
		}
		m.race.openingWeb = false
		if v.err != nil {
			m.notice = v.err.Error()
		} else if v.result.Opened {
			m.race.webAccess = nil
			m.notice = "Opened Model Race in browser (" + v.result.Record.Address + ")."
		} else {
			m.race.webAccess = &v.result
			m.notice = ""
			if m.screen == "magpie" || m.screen == raceModelsScreen {
				m.scroll = 0
			}
		}
		return m, nil, true
	}

	if m.screen != raceModelsScreen {
		return m, nil, false
	}

	rows := m.raceFilteredCatalog(m.race.modelsFilter)
	switch v := msg.(type) {
	case tea.MouseMsg:
		event := toUIMouseEvent(v)
		st := m.race.modelsListState()
		if event.Kind == uiMouseWheel && m.race.webAccess != nil {
			p := m.raceModelsPage()
			if p.MaxScroll > 0 {
				_, delta, _ := wheelDelta(v)
				m.scroll = clampScroll(m.scroll, delta, p.MaxScroll)
				return m, nil, true
			}
		}
		if event.Kind == uiMouseWheel && st.HandleWheel(v.Mouse(), len(rows)) {
			m.race.setModelsListState(st)
			return m, nil, true
		}
		if event.Kind == uiMouseClick && event.Button == tea.MouseLeft {
			p, _ := m.modelRacePage()
			id := p.target(event.X, event.Y)
			switch {
			case id == "search":
				cmd := st.FocusSearch(&m.input)
				m.race.setModelsListState(st)
				return m, cmd, true
			case id == "race-models:race":
				prefill := ""
				if len(rows) > 0 {
					st.Clamp(len(rows))
					prefill = rows[st.Cursor].ID
				}
				next, cmd := m.openModelRaceWeb(prefill)
				return next, cmd, true
			case id == "race-models:refresh":
				return m, m.beginRaceCatalogLoad(), true
			case id == "race-access:dismiss":
				m.dismissRaceWebAccess()
				return m, nil, true
			case id == "race-models:esc":
				st.BlurSearch(&m.input)
				m.race.setModelsListState(st)
				m.screen = "magpie"
				m.scroll = 0
				return m, nil, true
			case strings.HasPrefix(id, "race-model:"):
				targetID := strings.TrimPrefix(id, "race-model:")
				for i, cm := range rows {
					if cm.ID == targetID {
						activate := st.ClickRow(i, p.ListStart, &m.input, m.pinList)
						m.race.setModelsListState(st)
						if activate {
							next, cmd := m.openModelRaceWeb(cm.ID)
							return next, cmd, true
						}
						break
					}
				}
			}
		}
		return m, nil, true

	case tea.KeyPressMsg, tea.PasteMsg:
		key, _ := textInputKey(v)
		if m.race.webAccess != nil && !m.race.modelsSearching {
			switch key {
			case "esc":
				if m.race.modelsFilter == "" {
					m.dismissRaceWebAccess()
					return m, nil, true
				}
			case "pgup", "pgdown":
				delta := max(1, m.height/2)
				if key == "pgup" {
					delta = -delta
				}
				m.scroll = clampScroll(m.scroll, delta, m.raceModelsPage().MaxScroll)
				return m, nil, true
			}
		}
		st := m.race.modelsListState()
		cmd, handled, exitScreen := st.HandleKey(v, len(rows), max(1, m.height/3), &m.input)
		m.race.setModelsListState(st)
		if handled {
			if exitScreen {
				m.screen = "magpie"
				m.scroll = 0
			}
			return m, cmd, true
		}
		switch key {
		case "q":
			next, cmd := m.closePopup()
			return next, cmd, true
		case "r":
			return m, m.beginRaceCatalogLoad(), true
		case "enter":
			prefill := ""
			if len(rows) > 0 {
				st.Clamp(len(rows))
				prefill = rows[st.Cursor].ID
			}
			next, cmd := m.openModelRaceWeb(prefill)
			return next, cmd, true
		}
		return m, nil, true
	}
	return m, nil, false
}

func (m *harborModel) dismissRaceWebAccess() {
	m.race.webAccess = nil
	m.scroll = 0
}
