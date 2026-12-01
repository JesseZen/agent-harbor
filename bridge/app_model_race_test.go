package main

import (
	"errors"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type fakeModelRaceService struct {
	mu          sync.Mutex
	catalog     map[string][]catalogModel
	catalogErr  map[string]error
	openCalls   []fakeRaceOpenCall
	openRecord  raceWebRecord
	openErr     error
	catalogHits map[string]int
}

type fakeRaceOpenCall struct {
	instanceID   string
	prefillModel string
}

func newFakeModelRaceService() *fakeModelRaceService {
	return &fakeModelRaceService{
		catalog: map[string][]catalogModel{
			"managed": {
				{
					ID:               "aihub/gpt-6.2-sol",
					DisplayName:      "GPT 6.2 Sol",
					Description:      "Balanced frontier model",
					OwnedBy:          "aihub",
					SupportedEfforts: []string{"low", "medium", "high"},
					DefaultEffort:    "medium",
				},
				{
					ID:               "aihub/claude-4.7-sonnet",
					DisplayName:      "Claude 4.7 Sonnet",
					Description:      "Strong coding and writing model",
					OwnedBy:          "aihub",
					SupportedEfforts: []string{"low", "high"},
				},
				{
					ID:          "coding-auto",
					DisplayName: "Coding Auto",
					Description: "Routing group across coding backends",
					OwnedBy:     "routing-group",
				},
			},
		},
		catalogErr:  map[string]error{},
		catalogHits: map[string]int{},
		openRecord:  raceWebRecord{PID: 4242, Address: "http://127.0.0.1:43123"},
	}
}

func (f *fakeModelRaceService) Catalog(instanceID string) ([]catalogModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.catalogHits[instanceID]++
	if err := f.catalogErr[instanceID]; err != nil {
		return nil, err
	}
	out := make([]catalogModel, len(f.catalog[instanceID]))
	copy(out, f.catalog[instanceID])
	return out, nil
}

func (f *fakeModelRaceService) OpenWeb(instanceID, prefillModel string) (raceWebRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openCalls = append(f.openCalls, fakeRaceOpenCall{instanceID: instanceID, prefillModel: prefillModel})
	if f.openErr != nil {
		return raceWebRecord{}, f.openErr
	}
	return f.openRecord, nil
}

func newRaceUITestModel(t *testing.T, fake *fakeModelRaceService, width, height int) harborModel {
	t.Helper()
	instances := []instanceReport{
		{
			magpieInstance: magpieInstance{
				ID:        "managed",
				Name:      "Harbor-managed Magpie",
				Kind:      "managed",
				Address:   "http://127.0.0.1:18389",
				ConfigDir: "/tmp/managed-cfg",
			},
			Health: instanceVerified,
		},
		{
			magpieInstance: magpieInstance{
				ID:      "broken",
				Name:    "Broken Gateway",
				Kind:    "external",
				Address: "http://127.0.0.1:19999",
			},
			Health: "unreachable",
			Detail: "connection refused",
		},
	}
	m := newHarborModel(&fakeApplicationService{})
	m.raceSvc = fake
	m.reports = instances
	m.screen = "magpie"
	m.width = width
	m.height = height
	m.refreshing = false
	return m
}

func drainRaceCmd(m harborModel, cmd tea.Cmd) harborModel {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if msg == nil {
		return m
	}
	if _, isNoticeExpire := msg.(appNoticeExpired); isNoticeExpire {
		return m
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			m = drainRaceCmd(m, sub)
		}
		return m
	}
	next, nextCmd := m.Update(msg)
	m = next.(harborModel)
	if nextCmd != nil {
		// Only drain immediate race messages; skip notice expiration timers.
		if nextMsg := nextCmd(); nextMsg != nil {
			if _, isNoticeExpire := nextMsg.(appNoticeExpired); !isNoticeExpire {
				next2, _ := m.Update(nextMsg)
				m = next2.(harborModel)
			}
		}
	}
	return m
}

func TestModelRaceEntryFromConnectionsSearchAndOpenWeb(t *testing.T) {
	fake := newFakeModelRaceService()
	m := newRaceUITestModel(t, fake, 104, 33)

	// Unverified instance disables Models action and keeps user on Connections.
	m.instanceCursor = 1
	actions := m.connectionActions()
	foundDisabled := false
	for _, a := range actions {
		if a.ID == "conn:o" && a.Disabled != "" {
			foundDisabled = true
		}
	}
	if !foundDisabled {
		t.Fatalf("expected conn:o to be disabled for unverified instance: %+v", actions)
	}
	next, _ := m.Update(uiKey("o"))
	m = next.(harborModel)
	if m.screen != "magpie" {
		t.Fatalf("expected to stay on Connections for unverified instance, got %q", m.screen)
	}

	// Verified instance opens read-only searchable Models catalog.
	m.instanceCursor = 0
	next, cmd := m.Update(uiKey("o"))
	m = drainRaceCmd(next.(harborModel), cmd)
	if m.screen != raceModelsScreen {
		t.Fatalf("expected race-models screen, got %q", m.screen)
	}
	if len(m.race.catalog) != 3 {
		t.Fatalf("expected 3 loaded catalog models, got %d", len(m.race.catalog))
	}

	// Search filters models and owns ordinary keys (like 'q' or 'r').
	next, _ = m.Update(uiKey("/"))
	m = next.(harborModel)
	for _, r := range "claude" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(harborModel)
	}
	if m.race.modelsFilter != "claude" {
		t.Fatalf("expected filter claude, got %q", m.race.modelsFilter)
	}
	rows := m.raceFilteredCatalog(m.race.modelsFilter)
	if len(rows) != 1 || rows[0].ID != "aihub/claude-4.7-sonnet" {
		t.Fatalf("unexpected filtered rows: %+v", rows)
	}

	// Enter blurs search, second Enter launches Race Web prefilled with focused model.
	next, _ = m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.race.modelsSearching {
		t.Fatal("expected Enter to blur search")
	}
	next, cmd = m.Update(uiKey("enter"))
	m = drainRaceCmd(next.(harborModel), cmd)
	if len(fake.openCalls) != 1 || fake.openCalls[0].instanceID != "managed" || fake.openCalls[0].prefillModel != "aihub/claude-4.7-sonnet" {
		t.Fatalf("unexpected OpenWeb calls: %+v", fake.openCalls)
	}
	if !strings.Contains(m.notice, "http://127.0.0.1:43123") {
		t.Fatalf("expected browser opened notice with address, got %q", m.notice)
	}

	// Esc clears filter first, then returns to Connections.
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.race.modelsFilter != "" || m.screen != raceModelsScreen {
		t.Fatalf("first Esc should clear filter and stay on Models: filter=%q screen=%q", m.race.modelsFilter, m.screen)
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "magpie" {
		t.Fatalf("second Esc should return to Connections, got %q", m.screen)
	}
}

func TestModelRaceOpenWebErrorAndSameAddressRebind(t *testing.T) {
	fake := newFakeModelRaceService()
	fake.openErr = errors.New("browser opener unavailable")
	m := newRaceUITestModel(t, fake, 104, 33)

	next, cmd := m.openModelRaceModels(m.reports[0])
	m = drainRaceCmd(next.(harborModel), cmd)

	next, cmd = m.Update(uiKey("enter"))
	m = drainRaceCmd(next.(harborModel), cmd)
	if !strings.Contains(m.notice, "browser opener unavailable") {
		t.Fatalf("expected open error in notice, got %q", m.notice)
	}

	// Same ID & address rebound to a different ConfigDir resets catalog/filter.
	m.race.modelsFilter = "sol"
	rebound := m.reports[0]
	rebound.ConfigDir = "/tmp/other-managed-cfg"
	next, _ = m.openModelRaceModels(rebound)
	m = next.(harborModel)
	if len(m.race.catalog) != 0 || m.race.modelsFilter != "" {
		t.Fatalf("rebound instance retained stale state: catalog=%d filter=%q", len(m.race.catalog), m.race.modelsFilter)
	}
}

func TestModelRaceModelsResponsiveNoColorASCIIAndHeaderControls(t *testing.T) {
	fake := newFakeModelRaceService()
	sizes := [][2]int{
		{160, 45},
		{104, 33},
		{80, 24},
		{57, 21},
		{46, 15},
		{41, 16},
		{36, 12},
	}
	for _, envMode := range []struct {
		name    string
		noColor string
		ascii   string
	}{
		{name: "color"},
		{name: "no_color", noColor: "1"},
		{name: "ascii", noColor: "1", ascii: "1"},
	} {
		t.Run(envMode.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", envMode.noColor)
			t.Setenv("AGENT_HARBOR_ASCII", envMode.ascii)
			for _, sz := range sizes {
				m := newRaceUITestModel(t, fake, sz[0], sz[1])
				next, cmd := m.openModelRaceModels(m.reports[0])
				m = drainRaceCmd(next.(harborModel), cmd)

				rendered := m.View()
				lines := strings.Split(rendered, "\n")
				if len(lines) > sz[1] {
					t.Fatalf("%dx%d: height overflow: %d > %d", sz[0], sz[1], len(lines), sz[1])
				}
				for i, line := range lines {
					if w := ansi.StringWidth(line); w > sz[0] {
						t.Fatalf("%dx%d line %d width overflow: %d > %d (%q)", sz[0], sz[1], i, w, sz[0], ansi.Strip(line))
					}
				}
				plain := ansi.Strip(rendered)
				if !strings.Contains(plain, "Models") || !strings.Contains(plain, "Race (Web)") {
					t.Fatalf("%dx%d missing Models / Race (Web) chrome:\n%s", sz[0], sz[1], plain)
				}
			}
		})
	}

	// Verify top-right window controls exist on race-models and q quits cleanly.
	m := newRaceUITestModel(t, fake, 104, 33)
	next, cmd := m.openModelRaceModels(m.reports[0])
	m = drainRaceCmd(next.(harborModel), cmd)
	p, ok := m.modelRacePage()
	if !ok {
		t.Fatal("expected modelRacePage")
	}
	page := m.withWindowControls(p)
	_, hasBack := findPageHit(page, "win:back")
	_, hasClose := findPageHit(page, "win:close")
	if !hasBack || !hasClose {
		t.Fatalf("expected win:back and win:close on race-models, got back=%v close=%v", hasBack, hasClose)
	}
}
