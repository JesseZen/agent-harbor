package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func raceTestRunner(t *testing.T, gateway string) *modelRace {
	t.Helper()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	race := newModelRace()
	t.Cleanup(race.Close)
	race.resolve = func(_ context.Context, id string) (magpieInstance, error) {
		return magpieInstance{ID: id, Address: gateway, ConfigDir: "/verified/test-config"}, nil
	}
	race.catalog = func(context.Context, string) ([]catalogModel, error) {
		return []catalogModel{
			{ID: "api/model", SupportedEfforts: []string{"high", "low"}},
			{ID: "group/mixed"},
			{ID: "api/drift"},
		}, nil
	}
	return race
}

func awaitRace(t *testing.T, race *modelRace, id string) modelRaceRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, run := range race.Current("test") {
			if run.ID == id && !run.CompletedAt.IsZero() {
				return run
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("Race did not finish")
	return modelRaceRun{}
}

func startRace(t *testing.T, race *modelRace, mode modelRaceMode, slots ...modelRaceSlot) string {
	t.Helper()
	instance, err := race.resolve(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	id, err := race.Start("test", modelRaceInstanceIdentity(instance), mode, slots)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func raceTextResponse(w http.ResponseWriter, answer string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":%q}\n\n", answer)
	fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n")
}

func raceFixtureRoute(w http.ResponseWriter, r *http.Request, asked, model string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"session": r.URL.Query().Get("session"),
		"route":   map[string]any{"asked": asked, "model": model, "done": true},
	})
}

func TestModelRaceConcurrentSlotsAndSingleRetry(t *testing.T) {
	requests := make(chan string, 4)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var mu sync.Mutex
	lowAttempts := 0
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/magpie/route":
			raceFixtureRoute(w, r, "api/model", "api/model")
		case "/v1/responses":
			var input struct {
				Model, Input string
				Store        *bool
				Reasoning    struct{ Effort string }
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Model != "api/model" ||
				input.Input != modelRaceCandyPrompt || input.Store == nil || *input.Store ||
				r.Header.Get("X-Magpie-Session") == "" || r.Header.Get("Authorization") != "Bearer magpie-harbor-race" {
				t.Error("incorrect Race request")
				http.Error(w, "unexpected request", http.StatusBadRequest)
				return
			}
			requests <- input.Reasoning.Effort
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			if input.Reasoning.Effort == "low" {
				mu.Lock()
				lowAttempts++
				first := lowAttempts == 1
				mu.Unlock()
				if first {
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
			}
			raceTextResponse(w, "21")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)
	race := raceTestRunner(t, gateway.URL)
	id := startRace(t, race, modelRaceCandy,
		modelRaceSlot{Model: "api/model", Effort: "high"},
		modelRaceSlot{Model: "api/model", Effort: "low"})
	got := make([]string, 0, 2)
	for range 2 {
		select {
		case effort := <-requests:
			got = append(got, effort)
		case <-time.After(3 * time.Second):
			t.Fatal("slots failed to reach the gateway concurrently")
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"high", "low"}) {
		t.Fatalf("slot efforts = %v", got)
	}
	if err := race.Retry(id, 0); err == nil {
		t.Fatal("retry of an active Race was accepted")
	}
	releaseOnce.Do(func() { close(release) })
	run := awaitRace(t, race, id)
	high := run.Results[0]
	if high.Output != "21" || high.FirstText <= 0 || high.Model != "api/model" || run.Results[1].State != "failed" {
		t.Fatalf("unexpected results: %+v", run.Results)
	}
	if err := race.Retry(id, 1); err != nil {
		t.Fatal(err)
	}
	run = awaitRace(t, race, id)
	if run.Results[0] != high || run.Results[1].State != "completed" || run.Results[1].Output != "21" {
		t.Fatalf("retry changed the wrong result or failed: %+v", run.Results)
	}
	runs, err := newModelRace().Runs("test")
	if err != nil || len(runs) != 1 || runs[0].ID != id || runs[0].Results[1].State != "completed" {
		t.Fatalf("saved runs: %+v, %v", runs, err)
	}
}

func TestModelRaceFingerprintUsesLocalAnalysisAndRejectsMixedRoutes(t *testing.T) {
	var mu sync.Mutex
	type sampleRequest struct{ Model, Input string }
	models := make(map[string]sampleRequest)
	prompts := make(map[string][]string)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/magpie/route":
			id := r.URL.Query().Get("session")
			mu.Lock()
			request := models[id]
			mu.Unlock()
			member := request.Model
			if request.Model == "group/mixed" {
				member = "api/" + id
			}
			if request.Model == "api/drift" {
				served := map[string]string{"one": "model-a", "three": "model-b"}[request.Input]
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session": id,
					"route":   map[string]any{"asked": request.Model, "model": member, "done": true, "served": served},
				})
				return
			}
			raceFixtureRoute(w, r, request.Model, member)
		case "/v1/responses":
			var input sampleRequest
			_ = json.NewDecoder(r.Body).Decode(&input)
			mu.Lock()
			models[r.Header.Get("X-Magpie-Session")] = input
			prompts[input.Model] = append(prompts[input.Model], input.Input)
			mu.Unlock()
			raceTextResponse(w, "12, 24, 48")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)
	analyzed := make(chan struct{}, 2)
	modelTrace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("ModelTrace received a gateway credential")
		}
		switch r.URL.Path {
		case "/api/challenges":
			fmt.Fprint(w, `{"challenges":[{"prompt":"one","expected_count":310},{"prompt":"two","expected_count":320},{"prompt":"three","expected_count":330}]}`)
		case "/api/analyze":
			var input struct{ Outputs []modelRaceSample }
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.Outputs) != 3 ||
				input.Outputs[0] != (modelRaceSample{Text: "12, 24, 48", ExpectedCount: 310}) {
				t.Error("ModelTrace did not receive the expected samples")
			}
			analyzed <- struct{}{}
			fmt.Fprint(w, `{"decision":"accept","accepted_model":"candidate","accepted_model_name":"Candidate","used_outputs":3,"bank":{"model_count":22}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(modelTrace.Close)
	race := raceTestRunner(t, gateway.URL)
	race.traceURL = modelTrace.URL
	id := startRace(t, race, modelRaceFingerprint,
		modelRaceSlot{Model: "api/model"}, modelRaceSlot{Model: "group/mixed"}, modelRaceSlot{Model: "api/drift"})
	run := awaitRace(t, race, id)
	if len(analyzed) != 1 || run.Results[0].Fingerprint != "Likely Candidate" ||
		run.Results[1].Fingerprint != "Unknown · mixed routes" || run.Results[1].ProbesDone != 3 ||
		run.Results[2].Fingerprint != "Unknown · mixed routes" || run.Results[2].ProbesDone != 3 {
		t.Fatalf("unexpected fingerprint results: %+v", run.Results)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(prompts["api/model"], prompts["group/mixed"]) {
		t.Fatalf("slots did not receive identical challenges: %v", prompts)
	}
}

func TestModelRaceCancelAndHistoryLimits(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, "{}")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	t.Cleanup(gateway.Close)
	race := raceTestRunner(t, gateway.URL)
	id := startRace(t, race, modelRaceCandy, modelRaceSlot{Model: "api/model"})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("the slot never started")
	}
	race.Cancel(id)
	run := awaitRace(t, race, id)
	if run.Results[0].State != "cancelled" {
		t.Fatalf("unexpected cancelled slot: %+v", run.Results[0])
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not reach the API")
	}
	now := time.Now()
	var rows []modelRaceRun
	for i := range 8 {
		rows = append(rows, modelRaceRun{ID: fmt.Sprint(i), CompletedAt: now.Add(time.Duration(-i) * time.Hour)})
	}
	rows = append(rows, modelRaceRun{ID: "older", CompletedAt: now.Add(-25 * time.Hour)}, modelRaceRun{ID: "running"})
	rows = trimModelRaceRuns(rows, now)
	if len(rows) != 6 || rows[0].ID != "running" || rows[5].ID != "4" {
		t.Fatalf("history retention: %+v", rows)
	}
	if rows := trimModelRaceRuns(rows, now.Add(25*time.Hour)); len(rows) != 1 || rows[0].ID != "running" {
		t.Fatalf("expired history was retained: %+v", rows)
	}
}

func TestModelRaceStreamAndPreview(t *testing.T) {
	for name, stream := range map[string]string{
		"truncated":  "data: {\"type\":\"response.output_text.delta\",\"delta\":\"text\"}\n\n",
		"incomplete": "data: {\"type\":\"response.incomplete\"}\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			if err := readModelRaceStream(strings.NewReader(stream), func(string) {}); err == nil {
				t.Error("incomplete stream was accepted")
			}
		})
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg"><text>&lt;script&gt;</text></svg>`
	page, err := modelRaceSVGPage(svg)
	if err != nil || !strings.Contains(page, "data:image/svg+xml;base64,") || strings.Contains(page, svg) {
		t.Fatalf("SVG was not embedded in image mode: %q, %v", page, err)
	}
	if _, err := modelRaceSVGPage(`<!doctype svg SYSTEM "http://example.com"><svg xmlns="http://www.w3.org/2000/svg"/>`); err == nil {
		t.Error("accepted a document with an external declaration")
	}
	if _, err := modelRaceSVGPage(svg + svg); err == nil {
		t.Error("accepted multiple roots")
	}
}

func TestModelRaceCatalogReadsGatewayReasoningLevels(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/hello":
			fmt.Fprint(w, `{"name":"magpie","codex_caller_only":true}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"api/model","reasoning_levels":["low","low","high"]},{"id":"blocked/model","owned_by":"antigravity"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	models, err := modelRaceCatalog(context.Background(), gateway.URL)
	if err != nil || len(models) != 1 || models[0].ID != "api/model" || !slices.Equal(models[0].SupportedEfforts, []string{"low", "high"}) {
		t.Fatalf("Race catalog: %+v, %v", models, err)
	}
}

func TestModelRaceDoesNotProbeReboundGateway(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached a rebound instance")
		http.NotFound(w, r)
	}))
	t.Cleanup(gateway.Close)
	race := raceTestRunner(t, gateway.URL)
	catalogInstance, err := race.resolve(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	race.resolve = func(_ context.Context, id string) (magpieInstance, error) {
		return magpieInstance{ID: id, Address: gateway.URL, ConfigDir: "/rebound/test-config"}, nil
	}
	id, err := race.Start("test", modelRaceInstanceIdentity(catalogInstance), modelRaceCandy, []modelRaceSlot{{Model: "api/model"}})
	if err != nil {
		t.Fatal(err)
	}
	run := awaitRace(t, race, id)
	if res := run.Results[0]; res.State != "failed" || !strings.Contains(res.Problem, "changed") {
		t.Fatalf("rebound instance result: %+v", res)
	}
}

func TestModelRaceCancelsCatalogPreflight(t *testing.T) {
	started := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/hello" {
			t.Errorf("unexpected request: %s", r.URL.Path)
			return
		}
		close(started)
		<-r.Context().Done()
	}))
	t.Cleanup(gateway.Close)
	race := raceTestRunner(t, gateway.URL)
	race.catalog = modelRaceCatalog
	id := startRace(t, race, modelRaceCandy, modelRaceSlot{Model: "api/model"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("catalog was not requested")
	}
	start := time.Now()
	race.Cancel(id)
	run := awaitRace(t, race, id)
	if run.Results[0].State != "cancelled" || time.Since(start) >= 2*time.Second {
		t.Fatalf("preflight did not cancel promptly: %+v", run.Results)
	}
}

func TestModelRaceConcurrentRetriesMergeHistory(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			raceTextResponse(w, "21")
		case "/v1/magpie/route":
			raceFixtureRoute(w, r, "api/model", "api/model")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)
	a := raceTestRunner(t, gateway.URL)
	b := newModelRace()
	b.resolve, b.catalog = a.resolve, a.catalog
	t.Cleanup(b.Close)
	now := time.Now().UTC()
	old := modelRaceRun{
		ID: "retry-fixture", InstanceID: "test", Mode: modelRaceCandy,
		StartedAt: now.Add(-2 * time.Hour), CompletedAt: now.Add(-time.Hour),
		Results: []modelRaceResult{
			{Slot: modelRaceSlot{Model: "api/model", Effort: "low", Number: 2}, State: "failed"},
			{Slot: modelRaceSlot{Model: "api/model", Effort: "high", Number: 4}, State: "failed"},
		},
	}
	if _, err := modelRaceHistory("test", &old, -1); err != nil {
		t.Fatal(err)
	}
	runners := []*modelRace{a, b}
	for _, runner := range runners {
		if runs, err := runner.Runs("test"); err != nil || len(runs) != 1 {
			t.Fatalf("could not load retry fixture: %v, %v", runs, err)
		}
	}
	for i, runner := range runners {
		if err := runner.Retry(old.ID, i); err != nil {
			t.Fatal(err)
		}
		run := awaitRace(t, runner, old.ID)
		if !run.Results[i].StartedAt.After(old.StartedAt) || run.Results[i].State != "completed" {
			t.Fatalf("retry's timestamps or state are stale: %+v", run.Results)
		}
	}
	runs, err := a.Runs("test")
	if err != nil || len(runs) != 1 || runs[0].Results[0].State != "completed" || runs[0].Results[1].State != "completed" {
		t.Fatalf("other popup's retry was lost: %v, %v", runs, err)
	}
}

func TestModelRaceStaleRetryKeepsSavedSuccess(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	now := time.Now().UTC()
	complete := modelRaceRun{
		ID: "same", InstanceID: "test", Mode: modelRaceCandy, StartedAt: now, CompletedAt: now,
		Results: []modelRaceResult{{State: "completed", Output: "21"}},
	}
	if _, err := modelRaceHistory("test", &complete, -1); err != nil {
		t.Fatal(err)
	}
	stale := cloneModelRaceRun(complete)
	stale.Results[0] = modelRaceResult{State: "cancelled"}
	if _, err := modelRaceHistory("test", &stale, 0); err != nil {
		t.Fatal(err)
	}
	if stale.Results[0] != complete.Results[0] {
		t.Fatalf("stale retry replaced completed slot: %+v", stale.Results[0])
	}
}

func TestModelRaceRetryRequiresOriginalFingerprintChallenges(t *testing.T) {
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	now := time.Now().UTC()
	saved := modelRaceRun{
		ID: "no-challenges", InstanceID: "test", Mode: modelRaceFingerprint, StartedAt: now, CompletedAt: now,
		Results: []modelRaceResult{{State: "failed"}},
	}
	if _, err := modelRaceHistory("test", &saved, -1); err != nil {
		t.Fatal(err)
	}
	runner := newModelRace()
	defer runner.Close()
	if _, err := runner.Runs("test"); err != nil {
		t.Fatal(err)
	}
	if err := runner.Retry(saved.ID, 0); err == nil || !strings.Contains(err.Error(), "start a new Race") {
		t.Fatalf("retry without original challenges: %v", err)
	}
}

func TestModelRaceFreeMixingSlotsCustomPromptAndPartialModelTraceFailure(t *testing.T) {
	var mu sync.Mutex
	type reqSeen struct {
		Model           string
		Input           string
		Effort          string
		MaxOutputTokens int
	}
	var seen []reqSeen
	svgBody := `<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100"><circle cx="50" cy="50" r="40"/></svg>`
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/magpie/route":
			raceFixtureRoute(w, r, "api/model", "api/model")
		case "/v1/responses":
			var body struct {
				Model           string `json:"model"`
				Input           string `json:"input"`
				MaxOutputTokens int    `json:"max_output_tokens"`
				Reasoning       struct {
					Effort string `json:"effort"`
				} `json:"reasoning"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			seen = append(seen, reqSeen{
				Model:           body.Model,
				Input:           body.Input,
				Effort:          body.Reasoning.Effort,
				MaxOutputTokens: body.MaxOutputTokens,
			})
			mu.Unlock()
			if body.Input == modelRacePelicanPrompt {
				raceTextResponse(w, svgBody)
				return
			}
			raceTextResponse(w, "answer for "+body.Input[:min(12, len(body.Input))])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)

	race := raceTestRunner(t, gateway.URL)
	// Point ModelTrace at an unreachable loopback port to ensure only the Fingerprint slot fails.
	race.traceURL = "http://127.0.0.1:1"

	id := startRace(t, race, "",
		modelRaceSlot{Model: "api/model", Effort: "low", Mode: modelRaceCandy, Number: 1},
		modelRaceSlot{Model: "api/model", Effort: "high", Mode: modelRacePelican, MaxOutputTokens: 16384, Number: 2},
		modelRaceSlot{Model: "api/model", Mode: modelRaceCustom, Prompt: "Write hello world", MaxOutputTokens: 512, Number: 3},
		modelRaceSlot{Model: "api/model", Mode: modelRaceFingerprint, Number: 4},
	)
	run := awaitRace(t, race, id)
	if run.Mode != modelRaceMixed {
		t.Fatalf("expected mixed run mode, got %q", run.Mode)
	}
	if len(run.Results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(run.Results))
	}
	if run.Results[0].State != "completed" || run.Results[0].Slot.Mode != modelRaceCandy {
		t.Fatalf("candy slot failed: %+v", run.Results[0])
	}
	if run.Results[1].State != "completed" || run.Results[1].Output != svgBody {
		t.Fatalf("pelican slot failed: %+v", run.Results[1])
	}
	if run.Results[2].State != "completed" || !strings.Contains(run.Results[2].Output, "Write hello") {
		t.Fatalf("custom slot failed: %+v", run.Results[2])
	}
	if run.Results[3].State != "failed" || !strings.Contains(run.Results[3].Problem, "ModelTrace") {
		t.Fatalf("fingerprint slot should fail cleanly when ModelTrace is down: %+v", run.Results[3])
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 {
		t.Fatalf("expected 3 gateway requests (candy, pelican, custom), got %d", len(seen))
	}
	foundPelicanTok := false
	foundCustomTok := false
	for _, s := range seen {
		if s.Input == modelRacePelicanPrompt && s.MaxOutputTokens == 16384 && s.Effort == "high" {
			foundPelicanTok = true
		}
		if s.Input == "Write hello world" && s.MaxOutputTokens == 512 {
			foundCustomTok = true
		}
	}
	if !foundPelicanTok || !foundCustomTok {
		t.Fatalf("max_output_tokens or custom prompt not forwarded: %+v", seen)
	}
}

func TestModelRaceSurfacesIncompleteAndErrorReasons(t *testing.T) {
	cases := []struct {
		name   string
		stream string
		want   string
	}{
		{
			name:   "incomplete_max_output_tokens",
			stream: "data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n",
			want:   "max_output_tokens",
		},
		{
			name:   "failed_with_error",
			stream: "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"rate_limit\",\"message\":\"quota exceeded\"}}}\n\n",
			want:   "rate_limit: quota exceeded",
		},
		{
			name:   "error_event",
			stream: "data: {\"type\":\"error\",\"error\":{\"message\":\"upstream reset\"}}\n\n",
			want:   "upstream reset",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := readModelRaceStream(strings.NewReader(tc.stream), func(string) {})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestModelRaceObservedRouteFollowsMultipleUpdatesUntilDone(t *testing.T) {
	var mu sync.Mutex
	polls := make(map[string]int)
	afterSeen := make(map[string][]string)
	probeOrder := make(map[string]int)
	nextProbe := 0

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			id := r.Header.Get("X-Magpie-Session")
			mu.Lock()
			nextProbe++
			probeOrder[id] = nextProbe
			mu.Unlock()
			raceTextResponse(w, "10, 20, 30")
		case "/v1/magpie/route":
			id := r.URL.Query().Get("session")
			mu.Lock()
			polls[id]++
			count := polls[id]
			order := probeOrder[id]
			afterSeen[id] = append(afterSeen[id], r.URL.Query().Get("after"))
			mu.Unlock()

			switch order {
			case 1:
				// Probe 1: advances Seq across 3 polls (Done=false, Done=false, Done=true).
				done := count >= 3
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session": id,
					"seq":     count,
					"route": map[string]any{
						"asked":  "api/model",
						"model":  "api/model",
						"served": "upstream-sol",
						"done":   done,
					},
				})
			case 2:
				// Probe 2: returns same Seq=1 twice without blocking before flipping Done=true on poll 3.
				seq := 1
				done := false
				if count >= 3 {
					seq = 2
					done = true
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session": id,
					"seq":     seq,
					"route": map[string]any{
						"asked":  "api/model",
						"model":  "api/model",
						"served": "upstream-sol",
						"done":   done,
					},
				})
			default:
				// Probe 3: initially Route=nil (Seq=0), then Done=false (Seq=1), then Done=true (Seq=2).
				if count == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"session": id, "seq": 0})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"session": id,
					"seq":     count - 1,
					"route": map[string]any{
						"asked":  "api/model",
						"model":  "api/model",
						"served": "upstream-sol",
						"done":   count >= 3,
					},
				})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)

	analyzed := 0
	modelTrace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/challenges":
			fmt.Fprint(w, `{"challenges":[{"prompt":"p1","expected_count":310},{"prompt":"p2","expected_count":320},{"prompt":"p3","expected_count":330}]}`)
		case "/api/analyze":
			mu.Lock()
			analyzed++
			mu.Unlock()
			fmt.Fprint(w, `{"decision":"accept","accepted_model":"gpt-6.2-sol","accepted_model_name":"GPT 6.2 Sol","used_outputs":3,"bank":{"model_count":22}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(modelTrace.Close)

	race := raceTestRunner(t, gateway.URL)
	race.traceURL = modelTrace.URL
	id := startRace(t, race, modelRaceFingerprint, modelRaceSlot{Model: "api/model"})
	run := awaitRace(t, race, id)
	res := run.Results[0]
	if res.State != "completed" || res.Fingerprint != "Likely GPT 6.2 Sol" || res.ProbesDone != 3 {
		t.Fatalf("expected successful fingerprint across multi-step route updates, got %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if analyzed != 1 {
		t.Fatalf("expected 1 ModelTrace /api/analyze call, got %d", analyzed)
	}
	for sid, order := range probeOrder {
		if order == 1 && !slices.Equal(afterSeen[sid], []string{"", "1", "2"}) {
			t.Fatalf("probe 1 did not advance after cursor: %v", afterSeen[sid])
		}
		if order == 3 && !slices.Equal(afterSeen[sid], []string{"", "0", "1"}) {
			t.Fatalf("probe 3 did not advance after cursor from nil route: %v", afterSeen[sid])
		}
	}
}

func TestModelRaceFingerprintRejectsMissingOrMismatchedRoute(t *testing.T) {
	var mu sync.Mutex
	probeCount := 0
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			raceTextResponse(w, "10, 20, 30")
		case "/v1/magpie/route":
			mu.Lock()
			probeCount++
			n := probeCount
			mu.Unlock()
			if n == 2 {
				// Completed route for wrong asked model must abort immediately as unobserved.
				raceFixtureRoute(w, r, "other/model", "other/model")
				return
			}
			raceFixtureRoute(w, r, "api/model", "api/model")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)

	analyzed := 0
	modelTrace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/challenges":
			fmt.Fprint(w, `{"challenges":[{"prompt":"p1","expected_count":310},{"prompt":"p2","expected_count":320},{"prompt":"p3","expected_count":330}]}`)
		case "/api/analyze":
			analyzed++
			fmt.Fprint(w, `{"decision":"accept","accepted_model":"x","accepted_model_name":"X","used_outputs":3,"bank":{"model_count":22}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(modelTrace.Close)

	race := raceTestRunner(t, gateway.URL)
	race.traceURL = modelTrace.URL
	id := startRace(t, race, modelRaceFingerprint, modelRaceSlot{Model: "api/model"})
	run := awaitRace(t, race, id)
	res := run.Results[0]
	if res.State != "completed" || res.Fingerprint != "Unknown · route evidence unavailable" || analyzed != 0 {
		t.Fatalf("expected unobserved route to skip ModelTrace analysis, got res=%+v analyzed=%d", res, analyzed)
	}
}
