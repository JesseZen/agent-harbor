package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ikaleio/dubias/sdk/go"
)

func TestRaceWebServerAuthCSRFAndFreeMixingAPI(t *testing.T) {
	svgBody := `<svg xmlns="http://www.w3.org/2000/svg" width="200" height="200"><circle cx="100" cy="100" r="50"/></svg>`
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/magpie/route":
			raceFixtureRoute(w, r, "api/model", "api/model")
		case "/v1/responses":
			var body struct {
				Input string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Input == modelRacePelicanPrompt {
				raceTextResponse(w, svgBody)
				return
			}
			raceTextResponse(w, "ok:"+body.Input[:min(10, len(body.Input))])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gateway.Close)

	race := raceTestRunner(t, gateway.URL)
	inst, err := race.resolve(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	identity := modelRaceInstanceIdentity(inst)

	key := "test-secret-race-web-key"
	var srv *httptest.Server
	web := newRaceWebServer(race, key, "", 5*time.Minute)
	web.listInstances = func(context.Context) ([]raceWebInstance, error) {
		return []raceWebInstance{{
			ID: "test", Name: "Test Magpie", Kind: "managed",
			Address: gateway.URL, Health: instanceVerified, Identity: identity,
		}}, nil
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		web.hostAddr = srv.Listener.Addr().String()
		web.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	// 1. Unauthenticated request is rejected.
	res, err := client.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", res.StatusCode)
	}

	// 2. Host mismatch is rejected (DNS rebinding guard).
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/health", nil)
	req.Host = "evil.example.com"
	req.Header.Set("Authorization", "Bearer "+key)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched host, got %d", res.StatusCode)
	}

	// 3. /auth sets HttpOnly SameSite=Lax cookie and strips key from redirect URL.
	res, err = client.Get(srv.URL + "/auth?k=" + key + "&instance=test&model=api/model")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect from /auth, got %d", res.StatusCode)
	}
	loc := res.Header.Get("Location")
	if strings.Contains(loc, key) || !strings.Contains(loc, "instance=test") || !strings.Contains(loc, "model=api%2Fmodel") {
		t.Fatalf("unexpected auth redirect location: %q", loc)
	}
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == raceWebCookieName {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected HttpOnly SameSite=Lax cookie, got %+v", cookie)
	}

	// 4. Static index serves with strict CSP when authenticated by cookie.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/", nil)
	req.AddCookie(cookie)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), "Model Race") {
		t.Fatalf("unexpected index response: %d", res.StatusCode)
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/presets", nil)
	req.AddCookie(cookie)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var presets struct {
		LMFPD modelRaceFingerprintStatus
	}
	err = json.NewDecoder(res.Body).Decode(&presets)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || err != nil || presets.LMFPD != (modelRaceFingerprintStatus{State: "local", ModelCount: 1}) {
		t.Fatalf("unexpected offline presets: %d %+v, %v", res.StatusCode, presets, err)
	}

	// 5. Cookie-authenticated POST without X-Harbor-Race header is blocked (CSRF guard).
	startBody, _ := json.Marshal(map[string]any{
		"identity": identity,
		"slots": []map[string]any{
			{"model": "api/model", "mode": "pelican", "number": 1},
			{"model": "api/model", "mode": "custom", "prompt": "Hello custom", "number": 2},
			{"model": "api/model", "mode": "fingerprint", "number": 3},
		},
	})
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/instances/test/runs", bytes.NewReader(startBody))
	req.AddCookie(cookie)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without X-Harbor-Race header, got %d", res.StatusCode)
	}

	// 6. Start SSE stream before starting the run.
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.URL+"/api/instances/test/events", nil)
	sseReq.AddCookie(cookie)
	sseRes, err := client.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseRes.Body.Close()
	if sseRes.StatusCode != http.StatusOK || !strings.HasPrefix(sseRes.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE response: %d %q", sseRes.StatusCode, sseRes.Header.Get("Content-Type"))
	}

	// 7. Cookie-authenticated POST with X-Harbor-Race starts mixed run.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/instances/test/runs", bytes.NewReader(startBody))
	req.AddCookie(cookie)
	req.Header.Set("X-Harbor-Race", "1")
	req.Header.Set("Content-Type", "application/json")
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var startResp struct {
		RunID string `json:"run_id"`
	}
	_ = json.NewDecoder(res.Body).Decode(&startResp)
	res.Body.Close()
	if res.StatusCode != http.StatusCreated || startResp.RunID == "" {
		t.Fatalf("expected 201 run_id, got %d %+v", res.StatusCode, startResp)
	}

	// 8. Read SSE until completed mixed run arrives with inline svg_data_url.
	scanner := bufio.NewScanner(sseRes.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	var completedRun *raceWebRunDTO
	for scanner.Scan() {
		line := scanner.Text()
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var packet struct {
			Runs []raceWebRunDTO `json:"runs"`
		}
		if json.Unmarshal([]byte(data), &packet) != nil {
			continue
		}
		for i := range packet.Runs {
			if packet.Runs[i].ID == startResp.RunID && !packet.Runs[i].Active {
				r := packet.Runs[i]
				completedRun = &r
				break
			}
		}
		if completedRun != nil {
			break
		}
	}
	if completedRun == nil {
		t.Fatal("did not observe completed run via SSE")
	}
	if completedRun.Mode != modelRaceMixed || len(completedRun.Results) != 3 {
		t.Fatalf("unexpected completed run: %+v", completedRun)
	}
	if !strings.HasPrefix(completedRun.Results[0].SVGDataURL, "data:image/svg+xml;base64,") {
		t.Fatalf("expected inline svg_data_url on pelican slot, got %+v", completedRun.Results[0])
	}
	if completedRun.Results[1].Slot.Mode != modelRaceCustom || !strings.Contains(completedRun.Results[1].Output, "Hello") {
		t.Fatalf("unexpected custom slot result: %+v", completedRun.Results[1])
	}
	if result := completedRun.Results[2]; result.State != "completed" || result.ProbesDone != 3 ||
		result.Fingerprint != "Unknown · Not enough valid samples" || result.Reference != "lmfpd · 1 reference models · 0/3 valid samples" {
		t.Fatalf("unexpected fingerprint slot result: %+v", result)
	}
}

func TestRaceWebFingerprintPresetsCacheStatus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", home)
	t.Setenv("AGENT_HARBOR_LMFPD_DATA_DIR", "")
	web := &raceWebServer{}
	check := func(want modelRaceFingerprintStatus) {
		t.Helper()
		response := httptest.NewRecorder()
		web.handlePresets(response)
		var presets struct {
			LMFPD   modelRaceFingerprintStatus
			Presets []raceWebPreset
		}
		if err := json.Unmarshal(response.Body.Bytes(), &presets); err != nil || response.Code != http.StatusOK || presets.LMFPD != want {
			t.Fatalf("want lmfpd status %+v, got %s, %v", want, response.Body, err)
		}
		for _, preset := range presets.Presets {
			if preset.Mode == modelRaceFingerprint && preset.Requests == 3 {
				return
			}
		}
		t.Fatal("missing three-probe Fingerprint preset")
	}
	check(modelRaceFingerprintStatus{State: "download_required"})

	cacheDir := filepath.Join(home, "lmfpd")
	if err := ensureHome(cacheDir); err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"built_at":"test","models":[{"id":"fixture-model","response_count":1}],"files":{"shared_detector.bin":{"sha256":"fixture"}}}`)
	detector, err := os.ReadFile("testdata/lmfpd/shared_detector.bin")
	if err != nil {
		t.Fatal(err)
	}
	cache := binary.LittleEndian.AppendUint32(nil, uint32(len(manifest)))
	cache = append(cache, manifest...)
	cachePath := filepath.Join(cacheDir, "data.bin")
	for _, invalid := range [][]byte{
		append(binary.LittleEndian.AppendUint32(nil, 0), manifest...),
		append(binary.LittleEndian.AppendUint32(nil, ^uint32(0)), manifest...),
		cache,
	} {
		if err := os.WriteFile(cachePath, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		check(modelRaceFingerprintStatus{State: "download_required"})
	}
	if err := os.WriteFile(cachePath, append(cache, detector...), 0600); err != nil {
		t.Fatal(err)
	}
	check(modelRaceFingerprintStatus{State: "cached", ModelCount: 1})
	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("lmfpd contacted its data source with a fresh cache")
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(offline.Close)
	race := newModelRace()
	t.Cleanup(race.Close)
	race.loadDetector = func(ctx context.Context, options lmfpd.LoadOptions) (modelRaceDetector, error) {
		options.Sources = []string{offline.URL + "/"}
		return lmfpd.Load(ctx, options)
	}
	if reference, err := race.loadFingerprintReference(t.Context()); err != nil || reference.modelCount != 1 {
		t.Fatalf("could not reuse lmfpd cache: %+v, %v", reference, err)
	}
	t.Setenv("AGENT_HARBOR_LMFPD_DATA_DIR", filepath.Join(home, "missing"))
	check(modelRaceFingerprintStatus{State: "unavailable"})
	localDir := t.TempDir()
	t.Setenv("AGENT_HARBOR_LMFPD_DATA_DIR", localDir)
	localDetector := filepath.Join(localDir, "shared_detector.bin")
	if err := os.WriteFile(filepath.Join(localDir, "unified_bank.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localDetector, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(modelRaceFingerprintStatus{State: "unavailable"})
	if err := os.Remove(localDetector); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(localDetector, 0700); err != nil {
		t.Fatal(err)
	}
	check(modelRaceFingerprintStatus{State: "unavailable"})
}

func TestRaceWebRedirectFilePermissionsAndIdleDetection(t *testing.T) {
	dir := t.TempDir()
	fileURL, err := raceWebRedirectFile(dir, "http://127.0.0.1:9999/auth?k=secret")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(fileURL, "file://") {
		t.Fatalf("expected file URL, got %q", fileURL)
	}
	info, err := os.Stat(filepath.Join(dir, "open.html"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 redirect file, got %o", info.Mode().Perm())
	}

	race := newModelRace()
	defer race.Close()
	srv := newRaceWebServer(race, "k", "127.0.0.1:1234", 500*time.Millisecond)
	now := time.Now()
	if srv.isIdle(now) {
		t.Fatal("server should not be idle immediately after creation")
	}
	if !srv.isIdle(now.Add(600 * time.Millisecond)) {
		t.Fatal("server should be idle after timeout with no SSE clients or active runs")
	}
	srv.mu.Lock()
	srv.sseClients = 1
	srv.mu.Unlock()
	if srv.isIdle(now.Add(10 * time.Minute)) {
		t.Fatal("server must not go idle while SSE clients are connected")
	}
	_ = fmt.Sprintf("checked %s", fileURL)
}

func TestRaceWebCLIDaemonLifecycle(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "agent-harbor")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Env = append(os.Environ(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %s: %v", out, err)
	}

	home := filepath.Join(tmp, "bridge")
	runCLI := func(args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), "AGENT_HARBOR_BRIDGE_HOME="+home)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() { _, _ = runCLI("race", "stop") })

	out, err := runCLI("race", "status")
	if err != nil || !strings.Contains(out, "not running") {
		t.Fatalf("initial status: %q, %v", out, err)
	}

	out1, err := runCLI("race", "--no-open")
	if err != nil || !strings.Contains(out1, "Harbor Race Web listening at http://127.0.0.1:") {
		t.Fatalf("first race --no-open: %q, %v", out1, err)
	}

	// Second call reuses the exact same running daemon (same address and PID).
	out2, err := runCLI("race", "--no-open")
	if err != nil || strings.TrimSpace(out2) != strings.TrimSpace(out1) {
		t.Fatalf("expected daemon reuse:\nfirst:  %q\nsecond: %q\nerr: %v", out1, out2, err)
	}

	out, err = runCLI("race", "status")
	if err != nil || !strings.Contains(out, "running at http://127.0.0.1:") {
		t.Fatalf("running status: %q, %v", out, err)
	}

	out, err = runCLI("race", "stop")
	if err != nil || !strings.Contains(out, "Stopped Harbor Race Web") {
		t.Fatalf("race stop: %q, %v", out, err)
	}

	out, err = runCLI("race", "status")
	if err != nil || !strings.Contains(out, "not running") {
		t.Fatalf("post-stop status: %q, %v", out, err)
	}

	// Verify _race-web --idle exits automatically once idle timeout elapses.
	idleCmd := exec.Command(bin, "_race-web", "--idle", "400ms")
	idleCmd.Env = append(os.Environ(), "AGENT_HARBOR_BRIDGE_HOME="+home)
	if err := idleCmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- idleCmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("_race-web idle exit error: %v", err)
		}
	case <-time.After(5 * time.Second):
		_ = idleCmd.Process.Kill()
		t.Fatal("_race-web did not auto-exit after idle timeout")
	}
}
