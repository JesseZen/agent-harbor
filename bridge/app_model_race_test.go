package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type fakeModelRaceService struct {
	mu          sync.Mutex
	catalog     map[string][]catalogModel
	catalogErr  map[string]error
	openCalls   []fakeRaceOpenCall
	openResult  raceWebOpenResult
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
		openResult:  raceWebOpenResult{Opened: true, Record: raceWebRecord{PID: 4242, Address: "http://127.0.0.1:43123"}},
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

func (f *fakeModelRaceService) OpenWeb(instanceID, prefillModel string) (raceWebOpenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openCalls = append(f.openCalls, fakeRaceOpenCall{instanceID: instanceID, prefillModel: prefillModel})
	if f.openErr != nil {
		return raceWebOpenResult{}, f.openErr
	}
	return f.openResult, nil
}

func newRaceUITestModel(t *testing.T, race modelRaceService, width, height int) harborModel {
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
	m.raceSvc = race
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
		next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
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

func TestModelRaceModelsEntryWithUnavailableFingerprintData(t *testing.T) {
	race := raceTestRunner(t, "http://127.0.0.1:18389")
	t.Setenv("AGENT_HARBOR_LMFPD_DATA_DIR", t.TempDir())
	m := newRaceUITestModel(t, race, 104, 33)
	next, cmd := m.Update(uiKey("o"))
	m = drainRaceCmd(next.(harborModel), cmd)
	if m.screen != raceModelsScreen || m.race.catalogErr != "" || len(m.race.catalog) != 3 {
		t.Fatalf("expected Models catalog with an empty fingerprint data directory: %+v", m.race)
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

				rendered := m.View().Content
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

	narrow := newRaceUITestModel(t, fake, 39, 16)
	narrow.race.catalog = []catalogModel{
		{ID: "anthropic/claude-sonnet-4-6-thinking", OwnedBy: "anthropic", SupportedEfforts: []string{"minimal", "low", "medium", "high", "xhigh"}, DefaultEffort: "high"},
		{ID: "anthropic/claude-opus-4-6-thinking", OwnedBy: "anthropic"},
		{ID: "anthropic/claude-haiku-4-5", OwnedBy: "anthropic"},
	}
	plain := ansi.Strip(narrow.raceModelsPage().view())
	if !strings.Contains(plain, "claude-sonnet-4-6-thinking") || !strings.Contains(plain, "minimal/low/medium/high/xhigh") || strings.Contains(plain, "anthropic/claude") {
		t.Fatalf("narrow grouped model must retain the variant suffix:\n%s", plain)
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

func newLargeRaceCatalog() []catalogModel {
	providers := []string{"aihub", "anthropic", "openai", "routing-group"}
	models := make([]catalogModel, 0, 24)
	for pIdx, prov := range providers {
		for i := 0; i < 6; i++ {
			cm := catalogModel{
				ID:               fmt.Sprintf("%s/model-%02d-long-identifier", prov, pIdx*6+i),
				DisplayName:      fmt.Sprintf("%s Model %02d 中文", strings.ToUpper(prov), pIdx*6+i),
				Description:      fmt.Sprintf("Detailed catalog description for %s model %02d with reasoning support", prov, pIdx*6+i),
				OwnedBy:          prov,
				SupportedEfforts: []string{"low", "medium", "high"},
				DefaultEffort:    "medium",
			}
			if prov == "routing-group" {
				cm.MagpieLabel = "Routing group · " + cm.DisplayName
			}
			models = append(models, cm)
		}
	}
	return models
}

func TestModelRaceDirectMatchRankedAheadOfFuzzyDescription(t *testing.T) {
	fake := newFakeModelRaceService()
	fake.catalog["managed"] = []catalogModel{
		{
			ID:               "aihub/alpha-fast",
			DisplayName:      "Alpha Fast",
			Description:      "Optimized with nova backend routing for rapid replies",
			OwnedBy:          "aihub",
			SupportedEfforts: []string{"low", "high"},
		},
		{
			ID:               "aihub/beta-lite",
			DisplayName:      "Beta Nova Pro",
			Description:      "General purpose model",
			OwnedBy:          "aihub",
			SupportedEfforts: []string{"medium"},
		},
		{
			ID:               "aihub/nova-5-mini",
			DisplayName:      "Compact 5",
			Description:      "Compact coding model",
			OwnedBy:          "aihub",
			SupportedEfforts: []string{"low"},
		},
	}

	m := newRaceUITestModel(t, fake, 104, 33)
	next, cmd := m.openModelRaceModels(m.reports[0])
	m = drainRaceCmd(next.(harborModel), cmd)

	rows := m.raceFilteredCatalog("nova")
	if len(rows) != 3 {
		t.Fatalf("expected 3 matches for 'nova', got %d: %+v", len(rows), rows)
	}
	if rows[2].ID != "aihub/alpha-fast" {
		t.Fatalf("expected fuzzy description-only match to rank last behind direct ID/DisplayName matches, got order: %s, %s, %s", rows[0].ID, rows[1].ID, rows[2].ID)
	}
	for i := 0; i < 2; i++ {
		if !strings.Contains(strings.ToLower(rows[i].ID), "nova") && !strings.Contains(strings.ToLower(rows[i].DisplayName), "nova") {
			t.Fatalf("expected direct ID/DisplayName match at index %d, got %+v", i, rows[i])
		}
	}

	// Verify interactive search puts the top direct match at cursor 0.
	next, _ = m.Update(uiKey("/"))
	m = next.(harborModel)
	for _, r := range "nova" {
		next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = next.(harborModel)
	}
	if m.race.modelsCursor != 0 {
		t.Fatalf("expected cursor reset to 0 after typing query, got %d", m.race.modelsCursor)
	}
	next, _ = m.Update(uiKey("enter"))
	m = next.(harborModel)
	next, cmd = m.Update(uiKey("enter"))
	m = drainRaceCmd(next.(harborModel), cmd)
	if len(fake.openCalls) != 1 || fake.openCalls[0].prefillModel != rows[0].ID {
		t.Fatalf("expected OpenWeb for top direct match %q, got %+v", rows[0].ID, fake.openCalls)
	}
}

func TestModelRaceTwoStepMouseClickScrolledRowPinList(t *testing.T) {
	fake := newFakeModelRaceService()
	fake.catalog["managed"] = newLargeRaceCatalog()

	m := newRaceUITestModel(t, fake, 80, 24)
	next, cmd := m.openModelRaceModels(m.reports[0])
	m = drainRaceCmd(next.(harborModel), cmd)

	rows := m.raceFilteredCatalog("")
	// Scroll down into the catalog so the list window is scrolled (ListStart > 0)
	// and top of window is inside a group (not immediately under a group header).
	for i := 0; i < 16; i++ {
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		m = next.(harborModel)
	}

	p1, ok := m.modelRacePage()
	if !ok {
		t.Fatal("expected modelRacePage")
	}
	if p1.ListStart <= 0 {
		t.Fatalf("expected scrolled list with ListStart > 0, got %d", p1.ListStart)
	}

	focusedID := "race-model:" + rows[m.race.modelsCursor].ID
	var targetHit uiRect
	foundTarget := false
	for _, h := range p1.Hits {
		if strings.HasPrefix(h.ID, "race-model:") && h.ID != focusedID {
			targetHit = h
			foundTarget = true
			break
		}
	}
	if !foundTarget {
		t.Fatalf("expected an unfocused visible race-model hit in scrolled window: %+v", p1.Hits)
	}
	targetModelID := strings.TrimPrefix(targetHit.ID, "race-model:")
	clickX, clickY := targetHit.X+2, targetHit.Y

	// Click 1 on unfocused row: moves cursor, pins viewport so row Y stays identical, does NOT open Web.
	next, cmd = m.Update(tea.MouseClickMsg{X: clickX, Y: clickY, Button: tea.MouseLeft})
	m = drainRaceCmd(next.(harborModel), cmd)
	if len(fake.openCalls) != 0 {
		t.Fatalf("first click on unfocused row should not open Race Web, got %+v", fake.openCalls)
	}
	if rows[m.race.modelsCursor].ID != targetModelID {
		t.Fatalf("first click should focus %q, got %q", targetModelID, rows[m.race.modelsCursor].ID)
	}

	p2, _ := m.modelRacePage()
	hitAfter, ok := findPageHit(p2, targetHit.ID)
	if !ok || hitAfter.Y != clickY {
		t.Fatalf("pinList did not keep row Y stable on click 1: before Y=%d (ListStart=%d), after Y=%d (ListStart=%d)", clickY, p1.ListStart, hitAfter.Y, p2.ListStart)
	}
	if got := p2.target(clickX, clickY); got != targetHit.ID {
		t.Fatalf("identical (X=%d,Y=%d) after click 1 hit %q instead of %q", clickX, clickY, got, targetHit.ID)
	}

	// Click 2 at identical (X, Y): activates OpenWeb for that exact model.
	next, cmd = m.Update(tea.MouseClickMsg{X: clickX, Y: clickY, Button: tea.MouseLeft})
	m = drainRaceCmd(next.(harborModel), cmd)
	if len(fake.openCalls) != 1 || fake.openCalls[0].instanceID != "managed" || fake.openCalls[0].prefillModel != targetModelID {
		t.Fatalf("second click at identical (X,Y) expected OpenWeb(%q), got %+v", targetModelID, fake.openCalls)
	}
}

func TestModelRaceLargeCatalogNarrowScrollRailGapColorNoColorASCII(t *testing.T) {
	fake := newFakeModelRaceService()
	fake.catalog["managed"] = newLargeRaceCatalog()

	sizes := [][2]int{
		{160, 45},
		{104, 33},
		{80, 24},
		{57, 21},
		{46, 15},
		{41, 16},
		{36, 12},
	}
	forbiddenASCII := []string{"…", "─", "│", "█", "╭", "╮", "╰", "╯", "·", "⚓", "⌕", "⎋", "↵"}

	for _, mode := range []struct {
		name    string
		noColor bool
		ascii   bool
	}{
		{name: "color"},
		{name: "no_color", noColor: true},
		{name: "ascii", noColor: true, ascii: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			setTestColorProfile(t, mode.noColor, mode.ascii)
			for _, sz := range sizes {
				m := newRaceUITestModel(t, fake, sz[0], sz[1])
				next, cmd := m.openModelRaceModels(m.reports[0])
				m = drainRaceCmd(next.(harborModel), cmd)

				// Test both initial top-of-catalog and scrolled mid-catalog with hover.
				for _, cursorPos := range []int{0, 10} {
					m.race.modelsCursor = cursorPos
					rows := m.raceFilteredCatalog("")
					if cursorPos+1 < len(rows) {
						m.rowHover = "race-model:" + rows[cursorPos+1].ID
					}

					rendered := m.View().Content
					if mode.noColor && strings.Contains(rendered, "\x1b") {
						t.Fatalf("mode=%s %dx%d cursor=%d emitted ANSI escapes under NO_COLOR=1", mode.name, sz[0], sz[1], cursorPos)
					}
					lines := strings.Split(rendered, "\n")
					if len(lines) > sz[1] {
						t.Fatalf("mode=%s %dx%d cursor=%d height overflow: %d > %d", mode.name, sz[0], sz[1], cursorPos, len(lines), sz[1])
					}
					for i, line := range lines {
						if w := ansi.StringWidth(line); w > sz[0] {
							t.Fatalf("mode=%s %dx%d cursor=%d line %d width overflow: %d > %d (%q)", mode.name, sz[0], sz[1], cursorPos, i, w, sz[0], ansi.Strip(line))
						}
					}
					plain := ansi.Strip(rendered)
					if mode.ascii {
						for _, glyph := range forbiddenASCII {
							if strings.Contains(plain, glyph) {
								t.Fatalf("mode=%s %dx%d cursor=%d leaked Unicode chrome glyph %q:\n%s", mode.name, sz[0], sz[1], cursorPos, glyph, plain)
							}
						}
					}
					assertListNarrowScrollRailGap(t, plain, sz[0], fmt.Sprintf("race-models/%s/cursor=%d", mode.name, cursorPos))
				}
			}
		})
	}
}

func TestModelRaceHeadlessTUIAccessPersistsAndWraps(t *testing.T) {
	fake := newFakeModelRaceService()
	fake.openResult.Opened = false
	fake.openResult.Port = 43123
	fake.openResult.BrowserSkippedReason = "no graphical display"
	fake.openResult.AuthURL = "http://127.0.0.1:43123/auth?k=" + strings.Repeat("x", 45) + "&target=native%3Acodex%3Aexample"
	m := newRaceUITestModel(t, fake, 60, 24)
	reports := m.reports
	m.reports = nil
	next, cmd := m.Update(uiKey("R"))
	m = drainRaceCmd(next.(harborModel), cmd)
	if len(fake.openCalls) != 1 || fake.openCalls[0].instanceID != "" || m.race.webAccess == nil || m.notice != "" {
		t.Fatal("Connections without Magpie did not open Race Web and keep the access details")
	}

	check := func(page uiPage) {
		t.Helper()
		var lines []string
		for _, line := range page.Lines {
			lines = append(lines, ansi.Strip(line))
			if ansi.StringWidth(line) > m.width {
				t.Fatalf("access panel exceeds %d columns", m.width)
			}
		}
		frame := strings.Join(lines, "\n")
		for _, part := range []string{"127.0.0.1:43123", "no graphical display", "ssh -L 43123:127.0.0.1:43123", "/auth?k="} {
			if !strings.Contains(frame, part) {
				t.Fatalf("access panel is missing %q", part)
			}
		}
		if noSpaces := strings.Join(strings.Fields(frame), ""); !strings.Contains(noSpaces, fake.openResult.AuthURL) {
			t.Fatal("wrapped access link was truncated")
		}
	}
	p, _ := m.connectionPage()
	check(p)
	next, _ = m.Update(appNoticeExpired{id: m.noticeID})
	m = next.(harborModel)
	p, _ = m.connectionPage()
	check(p)

	m.reports = reports
	fake.catalogErr["managed"] = errors.New("catalog offline")
	next, cmd = m.Update(uiKey("o"))
	m = drainRaceCmd(next.(harborModel), cmd)
	if m.screen != raceModelsScreen || m.race.catalogErr == "" {
		t.Fatal("failed catalog setup did not reach Models")
	}
	check(m.raceModelsPage())
	next, cmd = m.Update(uiKey("enter"))
	m = drainRaceCmd(next.(harborModel), cmd)
	if len(fake.openCalls) != 2 || fake.openCalls[1].instanceID != "managed" || m.race.webAccess == nil {
		t.Fatal("Models did not open Race Web when catalog loading failed")
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.race.webAccess != nil || m.screen != raceModelsScreen {
		t.Fatal("Esc did not dismiss the link in place")
	}
}
