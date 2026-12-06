package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ikaleio/dubias/sdk/go"
)

func raceTestRunner(t *testing.T, gateway string) *modelRace {
	t.Helper()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", filepath.Join(t.TempDir(), "bridge"))
	t.Setenv("AGENT_HARBOR_LMFPD_DATA_DIR", "testdata/lmfpd")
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

type raceDetectorFunc func([]lmfpd.Output, bool) (*lmfpd.Analysis, error)

func (f raceDetectorFunc) Analyze(samples []lmfpd.Output, strict bool) (*lmfpd.Analysis, error) {
	return f(samples, strict)
}

func raceScoredAnalysis() *lmfpd.Analysis {
	return &lmfpd.Analysis{
		Decision: "scored", Prediction: "candidate", PredictionName: "Candidate Model",
		Probability: new(0.975), ProbabilityStatus: "reference_calibrated",
		UsedOutputs: 3, Results: []lmfpd.AnalysisResult{{Model: "candidate"}, {Model: "other"}},
	}
}

func awaitRace(t *testing.T, race *modelRace, id string) modelRaceRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, run := range race.Current("") {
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
	delta, _ := json.Marshal(answer)
	fmt.Fprintf(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":%s}\n\n", delta)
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
	if !reflect.DeepEqual(run.Results[0], high) || run.Results[1].State != "completed" || run.Results[1].Output != "21" {
		t.Fatalf("retry changed the wrong result or failed: %+v", run.Results)
	}
	runs, err := newModelRace().Runs("test")
	if err != nil || len(runs) != 1 || runs[0].ID != id || runs[0].Results[1].State != "completed" {
		t.Fatalf("saved runs: %+v, %v", runs, err)
	}
}

func TestModelRaceFingerprintUsesLocalAnalysisAndRejectsMixedRoutes(t *testing.T) {
	var mu sync.Mutex
	type sampleRequest struct {
		Model, Input string
		Number       int `json:"-"`
	}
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
				served := map[int]string{1: "model-a", 3: "model-b"}[request.Number]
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
			input.Number = len(prompts[input.Model]) + 1
			models[r.Header.Get("X-Magpie-Session")] = input
			prompts[input.Model] = append(prompts[input.Model], input.Input)
			mu.Unlock()
			raceTextResponse(w, "12, 24, 48")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)
	var loaded atomic.Int32
	analyzed := make(chan []lmfpd.Output, 3)
	race := raceTestRunner(t, gateway.URL)
	race.loadDetector = func(context.Context, lmfpd.LoadOptions) (modelRaceDetector, error) {
		loaded.Add(1)
		return raceDetectorFunc(func(samples []lmfpd.Output, strict bool) (*lmfpd.Analysis, error) {
			if strict {
				t.Error("partial lmfpd scoring should be enabled")
			}
			analyzed <- samples
			return raceScoredAnalysis(), nil
		}), nil
	}
	id := startRace(t, race, modelRaceFingerprint,
		modelRaceSlot{Model: "api/model"}, modelRaceSlot{Model: "group/mixed"}, modelRaceSlot{Model: "api/drift"})
	run := awaitRace(t, race, id)
	if loaded.Load() != 1 || len(analyzed) != 1 ||
		run.Results[0].Fingerprint != "Candidate · Candidate Model · 97.5% reference confidence" ||
		run.Results[0].Reference != "lmfpd · 2 reference models · 3/3 valid samples" ||
		run.Results[1].Fingerprint != "Unknown · mixed routes" || run.Results[1].ProbesDone != 3 ||
		run.Results[2].Fingerprint != "Unknown · mixed routes" || run.Results[2].ProbesDone != 3 {
		t.Fatalf("unexpected fingerprint results: %+v", run.Results)
	}
	samples := <-analyzed
	if len(samples) != 3 || len(run.Challenges) != 3 {
		t.Fatalf("expected three samples and challenges: %+v, %+v", samples, run.Challenges)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, challenge := range run.Challenges {
		if challenge.ID == "" || challenge.ExpectedCount < 292 || challenge.ExpectedCount > 332 ||
			samples[i] != (lmfpd.Output{Text: "12, 24, 48", ExpectedCount: challenge.ExpectedCount}) {
			t.Fatalf("unexpected lmfpd challenge and sample: %+v, %+v", challenge, samples[i])
		}
	}
	wantPrompts := []string{run.Challenges[0].Prompt, run.Challenges[1].Prompt, run.Challenges[2].Prompt}
	for model, got := range prompts {
		if !slices.Equal(wantPrompts, got) {
			t.Fatalf("%s did not receive the shared challenges: %v", model, got)
		}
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

func TestModelRaceFreeMixingSlotsCustomPromptAndFingerprintLoadFailure(t *testing.T) {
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
	t.Setenv("AGENT_HARBOR_LMFPD_DATA_DIR", "")
	release := make(chan struct{})
	race.loadDetector = func(ctx context.Context, options lmfpd.LoadOptions) (modelRaceDetector, error) {
		wantCache := filepath.Join(os.Getenv("AGENT_HARBOR_BRIDGE_HOME"), "lmfpd", "data.bin")
		permissions, err := os.Stat(filepath.Dir(wantCache))
		if options.Cache != wantCache || len(options.Sources) != 0 || err != nil || permissions.Mode().Perm() != 0700 {
			t.Errorf("expected private cache with SDK default sources: %+v, %v, %v", options, permissions, err)
		}
		select {
		case <-release:
			return nil, errors.New("fixture: network unavailable")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	id := startRace(t, race, "",
		modelRaceSlot{Model: "api/model", Effort: "low", Mode: modelRaceCandy, Number: 1},
		modelRaceSlot{Model: "api/model", Effort: "high", Mode: modelRacePelican, MaxOutputTokens: 16384, Number: 2},
		modelRaceSlot{Model: "api/model", Mode: modelRaceCustom, Prompt: "Write hello world", MaxOutputTokens: 512, Number: 3},
		modelRaceSlot{Model: "api/model", Mode: modelRaceFingerprint, Number: 4},
	)
	deadline := time.Now().Add(3 * time.Second)
	for {
		results := race.Current("test")[0].Results
		if results[0].State == "completed" && results[1].State == "completed" && results[2].State == "completed" {
			if results[3].State != "queued" {
				t.Fatalf("fingerprint should still be waiting for reference data: %+v", results[3])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("other slots waited for the fingerprint reference load: %+v", results)
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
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
	if run.Results[3].State != "failed" ||
		!strings.Contains(run.Results[3].Problem, "lmfpd reference data unavailable") ||
		!strings.Contains(run.Results[3].Problem, "network unavailable") {
		t.Fatalf("unexpected fingerprint load failure: %+v", run.Results[3])
	}
	if err := race.Retry(id, 3); err != nil {
		t.Fatal(err)
	}
	retried := awaitRace(t, race, id)
	if !slices.Equal(retried.Challenges, run.Challenges) || retried.Results[3].State != "failed" {
		t.Fatalf("retry should keep the original challenges: %+v", retried)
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

	race := raceTestRunner(t, gateway.URL)
	id := startRace(t, race, modelRaceFingerprint, modelRaceSlot{Model: "api/model"})
	run := awaitRace(t, race, id)
	res := run.Results[0]
	if res.State != "completed" || res.Fingerprint != "Unknown · Not enough valid samples" || res.ProbesDone != 3 ||
		res.Reference != "lmfpd · 1 reference models · 0/3 valid samples" {
		t.Fatalf("expected local SDK analysis after multi-step route updates, got %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	for sid, order := range probeOrder {
		if order == 1 && !slices.Equal(afterSeen[sid], []string{"", "1", "2"}) {
			t.Fatalf("probe 1 did not advance after cursor: %v", afterSeen[sid])
		}
		if order == 3 && !slices.Equal(afterSeen[sid], []string{"", "0", "1"}) {
			t.Fatalf("probe 3 did not advance after cursor from nil route: %v", afterSeen[sid])
		}
	}
}

func TestModelRaceFingerprintAnalyzesMissingOrMismatchedRoute(t *testing.T) {
	// 332 values cover every SDK challenge length and pass its sequence-shape gate.
	answer := strings.Repeat("1, 355\n", 166)
	for _, scenario := range []string{"missing", "mismatched"} {
		t.Run(scenario, func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/responses":
					raceTextResponse(w, answer)
				case "/v1/magpie/route":
					if scenario == "missing" {
						http.NotFound(w, r)
					} else {
						raceFixtureRoute(w, r, "other/model", "other/model")
					}
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(gateway.Close)
			race := raceTestRunner(t, gateway.URL)
			id := startRace(t, race, modelRaceFingerprint, modelRaceSlot{Model: "api/model"})
			res := awaitRace(t, race, id).Results[0]
			if res.State != "completed" || res.Fingerprint != "Candidate · fixture-model · confidence unavailable" ||
				res.ProbesDone != 3 || res.Model != "" || res.Reference != "lmfpd · 1 reference models · 3/3 valid samples · route unverified" {
				t.Fatalf("expected fingerprint with unverified route, got %+v", res)
			}
		})
	}
}

func TestModelRaceFingerprintAnalysisPresentation(t *testing.T) {
	for _, tc := range []struct {
		analysis    lmfpd.Analysis
		fingerprint string
		reference   string
	}{
		{
			analysis:    lmfpd.Analysis{Decision: "scored", Prediction: "model-id", UsedOutputs: 3},
			fingerprint: "Candidate · model-id · confidence unavailable",
			reference:   "lmfpd · 2 reference models · 3/3 valid samples",
		},
		{
			analysis:    lmfpd.Analysis{Decision: "partial", PredictionName: "Candidate Model", UsedOutputs: 1},
			fingerprint: "Unknown · insufficient valid samples",
			reference:   "lmfpd · 2 reference models · 1/3 valid samples · partial candidate Candidate Model",
		},
		{
			analysis:    lmfpd.Analysis{Decision: "not_model", UsedOutputs: 3, Evidence: lmfpd.Evidence{Label: "Not like a language model reply"}},
			fingerprint: "Unknown · Not like a language model reply",
			reference:   "lmfpd · 2 reference models · 3/3 valid samples",
		},
	} {
		t.Run(tc.analysis.Decision, func(t *testing.T) {
			bank := modelRaceReference{modelCount: 2, detector: raceDetectorFunc(func([]lmfpd.Output, bool) (*lmfpd.Analysis, error) {
				return &tc.analysis, nil
			})}
			fingerprint, reference, err := bank.analyze(make([]lmfpd.Output, 3))
			if err != nil || fingerprint != tc.fingerprint || reference != tc.reference {
				t.Fatalf("unexpected attribution %q, %q, %v", fingerprint, reference, err)
			}
		})
	}
}
