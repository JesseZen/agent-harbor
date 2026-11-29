package main

import (
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const raceModelsScreen = "race-models"

// modelRaceService is the UI-owned seam over *modelRace so UI tests can inject fakes.
type modelRaceService interface {
	Catalog(instanceID string) ([]catalogModel, error)
	OpenWeb(instanceID, prefillModel string) (raceWebRecord, error)
}

func (*modelRace) OpenWeb(instanceID, prefillModel string) (raceWebRecord, error) {
	return openRaceWeb(raceWebOpenOptions{
		InstanceID: instanceID,
		Model:      prefillModel,
	})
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
}

type appRaceCatalogLoaded struct {
	gen        uint64
	instanceID string
	identity   string
	models     []catalogModel
	err        error
}

type appRaceWebOpened struct {
	gen        uint64
	instanceID string
	identity   string
	record     raceWebRecord
	err        error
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
		m.race.openingWeb = false
		m.race.webGen++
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
	if m.raceSvc == nil || m.race.instanceID == "" {
		m.notice = "Model Race Web is unavailable."
		return m, nil
	}
	if m.race.openingWeb {
		return m, nil
	}
	m.race.openingWeb = true
	m.race.webGen++
	gen := m.race.webGen
	id := m.race.instanceID
	identity := m.race.instanceIdentity
	svc := m.raceSvc
	m.notice = "Opening Model Race in browser…"
	return m, func() tea.Msg {
		rec, err := svc.OpenWeb(id, prefillModel)
		return appRaceWebOpened{gen: gen, instanceID: id, identity: identity, record: rec, err: err}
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
			if len(rows) == 0 {
				m.race.modelsCursor = 0
			} else {
				m.race.modelsCursor = max(0, min(m.race.modelsCursor, len(rows)-1))
			}
		}
		return m, nil, true

	case appRaceWebOpened:
		if v.gen != m.race.webGen || v.instanceID != m.race.instanceID || v.identity != m.race.instanceIdentity {
			return m, nil, true
		}
		m.race.openingWeb = false
		if v.err != nil {
			m.notice = v.err.Error()
		} else if v.record.Address != "" {
			m.notice = "Opened Model Race in browser (" + v.record.Address + ")."
		} else {
			m.notice = "Opened Model Race in browser."
		}
		return m, nil, true
	}

	if m.screen != raceModelsScreen {
		return m, nil, false
	}

	rows := m.raceFilteredCatalog(m.race.modelsFilter)
	switch v := msg.(type) {
	case tea.MouseMsg:
		if v.Button == tea.MouseButtonWheelDown {
			m.race.modelsCursor = min(max(0, len(rows)-1), m.race.modelsCursor+1)
			return m, nil, true
		}
		if v.Button == tea.MouseButtonWheelUp {
			m.race.modelsCursor = max(0, m.race.modelsCursor-1)
			return m, nil, true
		}
		if v.Action == tea.MouseActionPress && v.Button == tea.MouseButtonLeft {
			p, _ := m.modelRacePage()
			id := p.target(v.X, v.Y)
			switch {
			case id == "search":
				m.race.modelsSearching = true
				m.input.SetValue(m.race.modelsFilter)
				m.input.CursorEnd()
				return m, m.input.Focus(), true
			case id == "race-models:race":
				prefill := ""
				if len(rows) > 0 {
					prefill = rows[max(0, min(m.race.modelsCursor, len(rows)-1))].ID
				}
				next, cmd := m.openModelRaceWeb(prefill)
				return next, cmd, true
			case id == "race-models:refresh":
				return m, m.beginRaceCatalogLoad(), true
			case id == "race-models:esc":
				m.race.modelsSearching = false
				m.input.Blur()
				m.screen = "magpie"
				m.scroll = 0
				return m, nil, true
			case strings.HasPrefix(id, "race-model:"):
				targetID := strings.TrimPrefix(id, "race-model:")
				for i, cm := range rows {
					if cm.ID == targetID {
						m.race.modelsSearching = false
						m.input.Blur()
						if m.race.modelsCursor == i {
							next, cmd := m.openModelRaceWeb(cm.ID)
							return next, cmd, true
						}
						m.pinList(p.ListStart)
						m.race.modelsCursor = i
						break
					}
				}
			}
		}
		return m, nil, true

	case tea.KeyMsg:
		k := v.String()
		if m.race.modelsSearching {
			switch k {
			case "esc":
				if m.input.Value() != "" {
					m.input.SetValue("")
					m.race.modelsFilter = ""
					m.race.modelsCursor = 0
					return m, nil, true
				}
				m.race.modelsSearching = false
				m.input.Blur()
				return m, nil, true
			case "enter":
				m.race.modelsSearching = false
				m.input.Blur()
				return m, nil, true
			case "up":
				m.race.modelsCursor = max(0, m.race.modelsCursor-1)
				return m, nil, true
			case "down":
				m.race.modelsCursor = min(max(0, len(rows)-1), m.race.modelsCursor+1)
				return m, nil, true
			}
			before := m.input.Value()
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(v)
			if m.input.Value() != before {
				m.race.modelsFilter = m.input.Value()
				m.race.modelsCursor = 0
			}
			return m, cmd, true
		}

		switch k {
		case "esc":
			if m.race.modelsFilter != "" {
				m.race.modelsFilter = ""
				m.race.modelsCursor = 0
				return m, nil, true
			}
			m.screen = "magpie"
			m.scroll = 0
			return m, nil, true
		case "q":
			next, cmd := m.closePopup()
			return next, cmd, true
		case "/":
			m.race.modelsSearching = true
			m.input.SetValue(m.race.modelsFilter)
			m.input.CursorEnd()
			return m, m.input.Focus(), true
		case "r":
			return m, m.beginRaceCatalogLoad(), true
		case "up", "k":
			m.race.modelsCursor = max(0, m.race.modelsCursor-1)
			return m, nil, true
		case "down", "j":
			m.race.modelsCursor = min(max(0, len(rows)-1), m.race.modelsCursor+1)
			return m, nil, true
		case "pgup":
			m.race.modelsCursor = max(0, m.race.modelsCursor-max(1, m.height/3))
			return m, nil, true
		case "pgdown":
			m.race.modelsCursor = min(max(0, len(rows)-1), m.race.modelsCursor+max(1, m.height/3))
			return m, nil, true
		case "enter":
			prefill := ""
			if len(rows) > 0 {
				prefill = rows[max(0, min(m.race.modelsCursor, len(rows)-1))].ID
			}
			next, cmd := m.openModelRaceWeb(prefill)
			return next, cmd, true
		}
		return m, nil, true
	}
	return m, nil, false
}
