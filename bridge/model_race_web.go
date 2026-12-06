package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed raceweb/index.html raceweb/app.css raceweb/app.js
var raceWebAssets embed.FS

const (
	raceWebCookieName      = "harbor_race_session"
	raceWebDefaultIdle     = 30 * time.Minute
	raceWebServiceName     = "agent-harbor-race"
	raceWebStartupDeadline = 5 * time.Second
	raceWebProtocolVersion = 2
)

type raceWebRecord struct {
	PID       int       `json:"pid"`
	Address   string    `json:"address"`
	StartedAt time.Time `json:"started_at"`
}

type raceWebOpenOptions struct {
	TargetID   string
	InstanceID string
	Model      string
	Port       int
	Idle       time.Duration
	NoOpen     bool
}

type raceWebOpenResult struct {
	Record               raceWebRecord
	Port                 int
	AuthURL              string
	Opened               bool
	BrowserSkippedReason string
}

type raceWebInstance struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Address  string `json:"address"`
	Health   string `json:"health"`
	Detail   string `json:"detail,omitempty"`
	Identity string `json:"identity,omitempty"`
}

type raceWebCatalogModel struct {
	ID                 string            `json:"id"`
	DisplayName        string            `json:"display_name,omitempty"`
	Description        string            `json:"description,omitempty"`
	Provider           string            `json:"provider,omitempty"`
	GroupKey           string            `json:"group_key"`
	GroupTitle         string            `json:"group_title"`
	SupportedEfforts   []string          `json:"supported_efforts,omitempty"`
	DefaultEffort      string            `json:"default_effort,omitempty"`
	EffortDescriptions map[string]string `json:"effort_descriptions,omitempty"`
}

type raceWebSlotDTO struct {
	Target          *modelRaceTargetRef `json:"target,omitempty"`
	TargetID        string              `json:"target_id,omitempty"`
	TargetIdentity  string              `json:"target_identity,omitempty"`
	Model           string              `json:"model"`
	Effort          string              `json:"effort,omitempty"`
	Mode            modelRaceMode       `json:"mode"`
	Prompt          string              `json:"prompt,omitempty"`
	MaxOutputTokens int                 `json:"max_output_tokens,omitempty"`
	Number          int                 `json:"number"`
}

type raceWebResultDTO struct {
	Slot        raceWebSlotDTO `json:"slot"`
	State       string         `json:"state"`
	Output      string         `json:"output,omitempty"`
	Model       string         `json:"model,omitempty"`
	Problem     string         `json:"problem,omitempty"`
	Fingerprint string         `json:"fingerprint,omitempty"`
	Reference   string         `json:"reference,omitempty"`
	ProbesDone  int            `json:"probes_done"`
	ProbesTotal int            `json:"probes_total"`
	StartedAt   string         `json:"started_at,omitempty"`
	FirstTextMS int64          `json:"first_text_ms,omitempty"`
	ElapsedMS   int64          `json:"elapsed_ms,omitempty"`
	Fallback    bool           `json:"fallback,omitempty"`
	SVGDataURL  string         `json:"svg_data_url,omitempty"`
	SVGError    string         `json:"svg_error,omitempty"`
	Warning     string         `json:"warning,omitempty"`
}

type raceWebRunDTO struct {
	ID               string             `json:"id"`
	InstanceID       string             `json:"instance_id"`
	Mode             modelRaceMode      `json:"mode"`
	StartedAt        string             `json:"started_at"`
	CompletedAt      string             `json:"completed_at,omitempty"`
	Active           bool               `json:"active"`
	HistoryError     string             `json:"history_error,omitempty"`
	InstanceIdentity string             `json:"instance_identity,omitempty"`
	Results          []raceWebResultDTO `json:"results"`
}

type raceWebPreset struct {
	ID          string        `json:"id"`
	Mode        modelRaceMode `json:"mode"`
	Label       string        `json:"label"`
	Description string        `json:"description"`
	Prompt      string        `json:"prompt,omitempty"`
	Requests    int           `json:"requests"`
}

type raceWebServer struct {
	race          *modelRace
	key           string
	hostAddr      string
	idleTimeout   time.Duration
	listInstances func(context.Context) ([]raceWebInstance, error)

	mu           sync.Mutex
	sseClients   int
	lastActivity time.Time
	shutdownCh   chan struct{}
	shutdownOnce sync.Once
}

func newRaceWebServer(race *modelRace, key, hostAddr string, idle time.Duration) *raceWebServer {
	if idle <= 0 {
		idle = raceWebDefaultIdle
	}
	return &raceWebServer{
		race:          race,
		key:           key,
		hostAddr:      hostAddr,
		idleTimeout:   idle,
		listInstances: defaultRaceWebInstances,
		lastActivity:  time.Now(),
		shutdownCh:    make(chan struct{}),
	}
}

func (s *raceWebServer) touch() {
	s.mu.Lock()
	s.lastActivity = time.Now()
	s.mu.Unlock()
}

func (s *raceWebServer) triggerShutdown() {
	s.shutdownOnce.Do(func() { close(s.shutdownCh) })
}

func (s *raceWebServer) isIdle(now time.Time) bool {
	s.mu.Lock()
	clients := s.sseClients
	last := s.lastActivity
	s.mu.Unlock()
	if clients > 0 || s.race.ActiveCount() > 0 {
		return false
	}
	return now.Sub(last) >= s.idleTimeout
}

func (s *raceWebServer) validKey(candidate string) bool {
	if candidate == "" || s.key == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.key)) == 1
}

func (s *raceWebServer) authorized(r *http.Request) (ok bool, viaBearer bool) {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		if s.validKey(strings.TrimPrefix(auth, "Bearer ")) {
			return true, true
		}
	}
	if cookie, err := r.Cookie(raceWebCookieName); err == nil && s.validKey(cookie.Value) {
		return true, false
	}
	return false, false
}

func (s *raceWebServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.hostAddr != "" && r.Host != s.hostAddr {
		http.Error(w, "invalid host", http.StatusForbidden)
		return
	}
	s.touch()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	if r.URL.Path == "/auth" {
		s.handleAuth(w, r)
		return
	}
	ok, viaBearer := s.authorized(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeRaceWebJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "Unauthorized. Open Model Race from Harbor (`ah race` or Connections › Models).\n")
		return
	}
	if (r.Method == http.MethodPost || r.Method == http.MethodDelete || r.Method == http.MethodPut) && !viaBearer {
		if r.Header.Get("X-Harbor-Race") != "1" {
			writeRaceWebJSON(w, http.StatusForbidden, map[string]string{"error": "missing X-Harbor-Race header"})
			return
		}
	}

	switch {
	case r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/index.html"):
		s.serveStatic(w, r, "raceweb/index.html", "text/html; charset=utf-8", true)
	case r.Method == http.MethodGet && r.URL.Path == "/app.css":
		s.serveStatic(w, r, "raceweb/app.css", "text/css; charset=utf-8", false)
	case r.Method == http.MethodGet && r.URL.Path == "/app.js":
		s.serveStatic(w, r, "raceweb/app.js", "application/javascript; charset=utf-8", false)
	case r.Method == http.MethodGet && r.URL.Path == "/api/health":
		s.handleHealth(w)
	case r.Method == http.MethodGet && r.URL.Path == "/api/presets":
		s.handlePresets(w)
	case r.Method == http.MethodGet && r.URL.Path == "/api/instances":
		s.handleInstances(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/targets":
		s.handleTargets(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/targets/"):
		id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/targets/"), "/catalog")
		if !ok || id == "" {
			http.NotFound(w, r)
			return
		}
		s.handleTargetCatalog(w, r, id)
	case r.Method == http.MethodGet && r.URL.Path == "/api/runs":
		s.handleRuns(w, "")
	case r.Method == http.MethodPost && r.URL.Path == "/api/runs":
		s.handleStartRun(w, r, "")
	case r.Method == http.MethodGet && r.URL.Path == "/api/events":
		s.handleEvents(w, r, "")
	case r.Method == http.MethodPost && r.URL.Path == "/api/shutdown":
		writeRaceWebJSON(w, http.StatusOK, map[string]bool{"ok": true})
		go s.triggerShutdown()
	case strings.HasPrefix(r.URL.Path, "/api/instances/"):
		s.handleInstanceRoute(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/runs/"):
		s.handleRunRoute(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *raceWebServer) handleAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.validKey(r.URL.Query().Get("k")) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "Invalid Race Web token. Reopen from Harbor.\n")
		return
	}
	// SameSite=Lax allows the cookie on the cross-site file:// -> /auth -> 303
	// top-level GET redirect while still blocking cross-site POST/fetch/SSE/frames.
	http.SetCookie(w, &http.Cookie{
		Name:     raceWebCookieName,
		Value:    s.key,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Referrer-Policy", "no-referrer")
	next := url.Values{}
	for _, name := range []string{"target", "instance", "model"} {
		if value := strings.TrimSpace(r.URL.Query().Get(name)); value != "" {
			next.Set(name, value)
		}
	}
	target := "/"
	if encoded := next.Encode(); encoded != "" {
		target += "?" + encoded
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *raceWebServer) serveStatic(w http.ResponseWriter, r *http.Request, name, contentType string, csp bool) {
	data, err := raceWebAssets.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if csp {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *raceWebServer) handleHealth(w http.ResponseWriter) {
	s.mu.Lock()
	clients := s.sseClients
	s.mu.Unlock()
	writeRaceWebJSON(w, http.StatusOK, map[string]any{
		"service":          raceWebServiceName,
		"protocol_version": raceWebProtocolVersion,
		"pid":              os.Getpid(),
		"active_runs":      s.race.ActiveCount(),
		"sse_clients":      clients,
	})
}

func (s *raceWebServer) handlePresets(w http.ResponseWriter) {
	status := modelRaceFingerprintStatus{State: "unavailable"}
	if options, err := modelRaceFingerprintOptions(); err == nil {
		status = raceFingerprintStatus(options)
	}
	presets := []raceWebPreset{
		{
			ID:          "candy",
			Mode:        modelRaceCandy,
			Label:       "Candy",
			Description: "Pigeonhole / adaptive drawing logic puzzle (Chinese)",
			Prompt:      modelRaceCandyPrompt,
			Requests:    1,
		},
		{
			ID:          "pelican",
			Mode:        modelRacePelican,
			Label:       "Pelican SVG",
			Description: "Standalone SVG of a pelican riding a bicycle with inline preview",
			Prompt:      modelRacePelicanPrompt,
			Requests:    1,
		},
		{
			ID:          "fingerprint",
			Mode:        modelRaceFingerprint,
			Label:       "Fingerprint",
			Description: "3 lmfpd probes for model attribution",
			Requests:    3,
		},
		{
			ID:          "custom-code",
			Mode:        modelRaceCustom,
			Label:       "Bug Hunt (Custom)",
			Description: "Concurrency & edge-case debugging prompt",
			Prompt:      "Find the subtle concurrency bug in a Go map cache that uses RWMutex double-checked locking, explain the exact interleaving that fails, and write the minimal safe fix.",
			Requests:    1,
		},
		{
			ID:          "custom-svg-clock",
			Mode:        modelRaceCustom,
			Label:       "Analog Clock SVG (Custom)",
			Description: "Standalone SVG test for spatial & geometry accuracy",
			Prompt:      "Generate a complete standalone SVG (xmlns=\"http://www.w3.org/2000/svg\", 400x400) of an analog wall clock showing 10:10 with numbered hour marks 1-12, minute ticks, and distinct hour/minute/second hands. Output only SVG markup with no prose.",
			Requests:    1,
		},
	}
	writeRaceWebJSON(w, http.StatusOK, map[string]any{
		"presets":   presets,
		"max_slots": modelRaceMaxSlots,
		"lmfpd":     status,
	})
}

func (s *raceWebServer) handleInstances(w http.ResponseWriter, r *http.Request) {
	items, err := s.listInstances(r.Context())
	if err != nil {
		writeRaceWebJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeRaceWebJSON(w, http.StatusOK, map[string]any{"instances": items})
}

func (s *raceWebServer) handleTargets(w http.ResponseWriter, r *http.Request) {
	targets := make([]modelRaceTargetRef, 0)
	resp := make(map[string]any)
	native, nativeErr := s.race.nativeTargets(r.Context(), "")
	for _, target := range native {
		targets = append(targets, target.ref)
	}
	if nativeErr != nil {
		resp["native_error"] = "Could not read Native Profiles"
	}
	instances, magpieErr := s.listInstances(r.Context())
	for _, instance := range instances {
		if instance.Identity != "" {
			targets = append(targets, raceMagpieRef(instance.ID, instance.Name, instance.Identity))
		}
	}
	if magpieErr != nil {
		resp["magpie_error"] = "Could not read Magpie instances"
	}
	resp["targets"] = targets
	writeRaceWebJSON(w, http.StatusOK, resp)
}

func (s *raceWebServer) handleTargetCatalog(w http.ResponseWriter, r *http.Request, id string) {
	if instanceID, ok := strings.CutPrefix(id, "magpie:"); ok {
		s.handleCatalog(w, r, instanceID)
		return
	}
	target, err := s.race.resolveNativeTarget(r.Context(), id)
	if err != nil {
		writeRaceWebJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	models, err := target.catalog(r.Context())
	if err != nil {
		writeRaceWebJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRaceWebJSON(w, http.StatusOK, map[string]any{
		"target": target.ref, "identity": target.ref.Identity, "models": encodeRaceWebCatalog(models),
	})
}

func (s *raceWebServer) handleInstanceRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/instances/")
	rawID, tail, ok := strings.Cut(rest, "/")
	if !ok || rawID == "" {
		http.NotFound(w, r)
		return
	}
	instanceID, err := url.PathUnescape(rawID)
	if err != nil || instanceID == "" {
		writeRaceWebJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid instance ID"})
		return
	}
	switch {
	case r.Method == http.MethodGet && tail == "catalog":
		s.handleCatalog(w, r, instanceID)
	case r.Method == http.MethodGet && tail == "runs":
		s.handleRuns(w, instanceID)
	case r.Method == http.MethodPost && tail == "runs":
		s.handleStartRun(w, r, instanceID)
	case r.Method == http.MethodGet && tail == "events":
		s.handleEvents(w, r, instanceID)
	default:
		http.NotFound(w, r)
	}
}

func (s *raceWebServer) handleCatalog(w http.ResponseWriter, r *http.Request, instanceID string) {
	instance, err := s.race.resolve(r.Context(), instanceID)
	if err != nil {
		writeRaceWebJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	models, err := s.race.catalog(r.Context(), instance.Address)
	if err != nil {
		writeRaceWebJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRaceWebJSON(w, http.StatusOK, map[string]any{
		"instance_id": instance.ID,
		"name":        instance.Name,
		"address":     instance.Address,
		"identity":    modelRaceInstanceIdentity(instance),
		"target":      raceMagpieRef(instance.ID, instance.Name, modelRaceInstanceIdentity(instance)),
		"models":      encodeRaceWebCatalog(models),
	})
}

func encodeRaceWebCatalog(models []catalogModel) []raceWebCatalogModel {
	out := make([]raceWebCatalogModel, 0, len(models))
	for _, cm := range models {
		gk, gt := catalogModelGroup(cm)
		out = append(out, raceWebCatalogModel{
			ID:                 cm.ID,
			DisplayName:        cm.DisplayName,
			Description:        cm.Description,
			Provider:           cm.OwnedBy,
			GroupKey:           gk,
			GroupTitle:         gt,
			SupportedEfforts:   cm.SupportedEfforts,
			DefaultEffort:      cm.DefaultEffort,
			EffortDescriptions: cm.EffortDescriptions,
		})
	}
	return out
}

func (s *raceWebServer) handleRuns(w http.ResponseWriter, instanceID string) {
	runs, err := s.race.Runs(instanceID)
	resp := map[string]any{"runs": encodeRaceWebRuns(runs)}
	if err != nil {
		resp["history_error"] = err.Error()
	}
	writeRaceWebJSON(w, http.StatusOK, resp)
}

func (s *raceWebServer) handleStartRun(w http.ResponseWriter, r *http.Request, instanceID string) {
	var body struct {
		Identity      string             `json:"identity"`
		DefaultTarget modelRaceTargetRef `json:"default_target"`
		Mode          modelRaceMode      `json:"mode"`
		Slots         []raceWebSlotDTO   `json:"slots"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&body); err != nil {
		writeRaceWebJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request JSON"})
		return
	}
	slots := make([]modelRaceSlot, 0, len(body.Slots))
	for _, sl := range body.Slots {
		slot := modelRaceSlot{
			Model:           sl.Model,
			Effort:          sl.Effort,
			Mode:            sl.Mode,
			Prompt:          sl.Prompt,
			MaxOutputTokens: sl.MaxOutputTokens,
			Number:          sl.Number,
		}
		if instanceID == "" && (sl.TargetID != "" || sl.TargetIdentity != "") {
			slot.Target = &modelRaceTargetRef{ID: sl.TargetID, Identity: sl.TargetIdentity}
		}
		slots = append(slots, slot)
	}
	var runID string
	var err error
	if instanceID == "" {
		runID, err = s.race.StartTargets(body.DefaultTarget, body.Mode, slots)
	} else {
		runID, err = s.race.Start(instanceID, body.Identity, body.Mode, slots)
	}
	if err != nil {
		writeRaceWebJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRaceWebJSON(w, http.StatusCreated, map[string]string{"run_id": runID})
}

func (s *raceWebServer) handleEvents(w http.ResponseWriter, r *http.Request, instanceID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	s.mu.Lock()
	s.sseClients++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.sseClients--
		s.lastActivity = time.Now()
		s.mu.Unlock()
	}()

	updates, unsub := s.race.Subscribe()
	defer unsub()

	sendSnapshot := func(loadHistory bool) bool {
		var runs []modelRaceRun
		var histErr string
		if loadHistory {
			var err error
			runs, err = s.race.Runs(instanceID)
			if err != nil {
				histErr = err.Error()
			}
		} else {
			runs = s.race.Current(instanceID)
		}
		payload := map[string]any{"runs": encodeRaceWebRuns(runs)}
		if histErr != "" {
			payload["history_error"] = histErr
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: runs\ndata: %s\n\n", data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if !sendSnapshot(true) {
		return
	}
	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.shutdownCh:
			return
		case <-updates:
			s.touch()
			if !sendSnapshot(false) {
				return
			}
		case <-keepalive.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *raceWebServer) handleRunRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/runs/")
	parts := strings.Split(rest, "/")
	if len(parts) == 2 && parts[1] == "cancel" {
		runID, err := url.PathUnescape(parts[0])
		if err != nil || runID == "" {
			writeRaceWebJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run ID"})
			return
		}
		s.race.Cancel(runID)
		writeRaceWebJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if len(parts) == 4 && parts[1] == "slots" && parts[3] == "retry" {
		runID, err := url.PathUnescape(parts[0])
		idx, idxErr := strconv.Atoi(parts[2])
		if err != nil || runID == "" || idxErr != nil || idx < 0 {
			writeRaceWebJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run or slot index"})
			return
		}
		if err := s.race.Retry(runID, idx); err != nil {
			writeRaceWebJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeRaceWebJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	http.NotFound(w, r)
}

func encodeRaceWebRuns(runs []modelRaceRun) []raceWebRunDTO {
	out := make([]raceWebRunDTO, 0, len(runs))
	for _, run := range runs {
		dto := raceWebRunDTO{
			ID:               run.ID,
			InstanceID:       run.InstanceID,
			Mode:             run.Mode,
			StartedAt:        run.StartedAt.UTC().Format(time.RFC3339),
			Active:           run.CompletedAt.IsZero(),
			HistoryError:     run.HistoryError,
			InstanceIdentity: run.InstanceIdentity,
			Results:          make([]raceWebResultDTO, 0, len(run.Results)),
		}
		if !run.CompletedAt.IsZero() {
			dto.CompletedAt = run.CompletedAt.UTC().Format(time.RFC3339)
		}
		for i, res := range run.Results {
			num := res.Slot.Number
			if num == 0 {
				num = i + 1
			}
			slotMode := res.Slot.effectiveMode(run.Mode)
			target := run.slotTarget(res.Slot)
			rdto := raceWebResultDTO{
				Slot: raceWebSlotDTO{
					Target:          &target,
					Model:           res.Slot.Model,
					Effort:          res.Slot.Effort,
					Mode:            slotMode,
					Prompt:          res.Slot.Prompt,
					MaxOutputTokens: res.Slot.MaxOutputTokens,
					Number:          num,
				},
				State:       res.State,
				Output:      res.Output,
				Model:       res.Model,
				Problem:     res.Problem,
				Fingerprint: res.Fingerprint,
				Reference:   res.Reference,
				ProbesDone:  res.ProbesDone,
				ProbesTotal: res.ProbesTotal,
				FirstTextMS: res.FirstText.Milliseconds(),
				ElapsedMS:   res.Elapsed.Milliseconds(),
				Fallback:    res.Fallback,
				Warning:     res.Warning,
			}
			if !res.StartedAt.IsZero() {
				rdto.StartedAt = res.StartedAt.UTC().Format(time.RFC3339Nano)
			}
			if res.State == "completed" && strings.TrimSpace(res.Output) != "" {
				if dataURL, ok := modelRaceSVGDataURL(res.Output); ok {
					rdto.SVGDataURL = dataURL
				} else if slotMode == modelRacePelican {
					if _, err := extractModelRaceSVG(res.Output); err != nil {
						rdto.SVGError = err.Error()
					}
				}
			}
			dto.Results = append(dto.Results, rdto)
		}
		out = append(out, dto)
	}
	return out
}

func defaultRaceWebInstances(ctx context.Context) ([]raceWebInstance, error) {
	registry, err := readRaceMagpieRegistry()
	if err != nil {
		return nil, err
	}
	out := make([]raceWebInstance, 0, len(registry.Instances))
	for _, inst := range registry.Instances {
		probe := probeGatewayContext(ctx, inst.Address)
		health := inst.health(probe)
		name := inst.Name
		if name == "" {
			name = inst.ID
		}
		item := raceWebInstance{
			ID:      inst.ID,
			Name:    name,
			Kind:    inst.Kind,
			Address: inst.Address,
			Health:  health.State,
			Detail:  health.Detail,
		}
		if health.State == instanceVerified && inst.ConfigDir != "" {
			if inst.Kind == "managed" {
				if isoErr := requireManagedAntigravityIsolationContext(ctx, inst.Address); isoErr != nil {
					item.Health = "isolation-error"
					item.Detail = isoErr.Error()
				} else {
					item.Identity = modelRaceInstanceIdentity(inst)
				}
			} else {
				item.Identity = modelRaceInstanceIdentity(inst)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func writeRaceWebJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// --- Daemon state, spawning, browser launch, and CLI ---

func raceWebStateDir() (string, error) {
	root, err := bridgeHome()
	if err != nil {
		return "", err
	}
	if err := ensureHome(root); err != nil {
		return "", err
	}
	dir := filepath.Join(root, "model-race")
	if err := ensureHome(dir); err != nil {
		return "", err
	}
	return dir, nil
}

func readRaceWebRecord(dir string) (*raceWebRecord, error) {
	data, err := os.ReadFile(filepath.Join(dir, "web.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec raceWebRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func readRaceWebKey(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "web.key"))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func generateRaceWebKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func probeRaceWeb(ctx context.Context, rec *raceWebRecord, key string) bool {
	_, ok := raceWebProtocol(ctx, rec, key)
	return ok
}

func raceWebProtocol(ctx context.Context, rec *raceWebRecord, key string) (int, bool) {
	if rec == nil || rec.PID <= 1 || rec.Address == "" || key == "" || !processAlive(rec.PID) {
		return 0, false
	}
	base, err := parseCatalogGatewayAddress(rec.Address)
	if err != nil {
		return 0, false
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/api/health", nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	client := newModelRaceClient()
	res, err := client.Do(req)
	if err != nil {
		return 0, false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, false
	}
	var health struct {
		Service string `json:"service"`
		PID     int    `json:"pid"`
		Version int    `json:"protocol_version"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&health) != nil {
		return 0, false
	}
	return health.Version, health.Service == raceWebServiceName && health.PID == rec.PID
}

func raceWebRedirectFile(dir, target string) (string, error) {
	path := filepath.Join(dir, "open.html")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return "", err
	}
	page := fmt.Sprintf("<!doctype html><meta http-equiv=\"refresh\" content=\"0; url=%s\">\n", html.EscapeString(target))
	if _, err := file.WriteString(page); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return "", err
	}
	return (&url.URL{Scheme: "file", Path: path}).String(), nil
}

func ensureRaceWebDaemon(port int, idle time.Duration) (raceWebRecord, string, error) {
	dir, err := raceWebStateDir()
	if err != nil {
		return raceWebRecord{}, "", err
	}
	var result raceWebRecord
	var key string
	lockCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = withCLIFileLockCtx(lockCtx, filepath.Join(dir, "web.lock"), func() error {
		rec, _ := readRaceWebRecord(dir)
		existingKey, _ := readRaceWebKey(dir)
		if version, ok := raceWebProtocol(lockCtx, rec, existingKey); ok {
			if version != raceWebProtocolVersion {
				return errors.New("Race Web protocol changed; run ah race stop, then reopen Race Web")
			}
			if port != 0 && port != raceWebPort(*rec) {
				return fmt.Errorf("Race Web is already listening on port %d; run ah race stop to change the port", raceWebPort(*rec))
			}
			result, key = *rec, existingKey
			return nil
		}

		// Clean stale files before starting a fresh daemon.
		_ = os.Remove(filepath.Join(dir, "web.json"))
		freshKey, err := generateRaceWebKey()
		if err != nil {
			return err
		}
		if err := writeStateFile(filepath.Join(dir, "web.key"), []byte(freshKey+"\n")); err != nil {
			return err
		}

		executable, err := os.Executable()
		if err != nil {
			return err
		}
		args := []string{"_race-web"}
		if port > 0 {
			args = append(args, "--port", strconv.Itoa(port))
		}
		if idle > 0 {
			args = append(args, "--idle", idle.String())
		}
		cmd := exec.Command(executable, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		logFile, err := os.OpenFile(filepath.Join(dir, "web.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err == nil {
			cmd.Stdout = logFile
			cmd.Stderr = logFile
			defer logFile.Close()
		}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("could not start Race Web server: %w", err)
		}
		spawnedPID := cmd.Process.Pid
		_ = cmd.Process.Release()

		deadline := time.Now().Add(raceWebStartupDeadline)
		for time.Now().Before(deadline) {
			cur, _ := readRaceWebRecord(dir)
			if cur != nil && cur.PID == spawnedPID && probeRaceWeb(lockCtx, cur, freshKey) {
				result = *cur
				key = freshKey
				return nil
			}
			if !processAlive(spawnedPID) {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		return errors.New("Race Web server did not become ready in time")
	})
	return result, key, err
}

func raceWebPort(rec raceWebRecord) int {
	rawPort := strings.TrimPrefix(rec.Address, "http://127.0.0.1:")
	port, _ := strconv.Atoi(rawPort)
	return port
}

func raceWebTunnel(port int) string {
	return fmt.Sprintf("SSH tunnel: ssh -L %d:127.0.0.1:%d <host>", port, port)
}

func openRaceWeb(opts raceWebOpenOptions) (raceWebOpenResult, error) {
	if opts.InstanceID != "" && opts.TargetID != "" {
		return raceWebOpenResult{}, errors.New("--target and --instance are mutually exclusive")
	}
	rec, key, err := ensureRaceWebDaemon(opts.Port, opts.Idle)
	if err != nil {
		return raceWebOpenResult{}, err
	}
	result := raceWebOpenResult{Record: rec, Port: raceWebPort(rec)}
	q := url.Values{}
	if opts.TargetID != "" {
		q.Set("target", opts.TargetID)
	} else if opts.InstanceID != "" {
		q.Set("instance", opts.InstanceID)
	}
	if opts.Model != "" {
		q.Set("model", opts.Model)
	}
	result.AuthURL = rec.Address + "/auth?k=" + url.QueryEscape(key)
	if query := q.Encode(); query != "" {
		result.AuthURL += "&" + query
	}
	if opts.NoOpen {
		return result, nil
	}

	result.BrowserSkippedReason = openRaceWebBrowser(result.AuthURL, runtime.GOOS, os.Getenv)
	result.Opened = result.BrowserSkippedReason == ""
	return result, nil
}

func openRaceWebBrowser(authURL, platform string, getenv func(string) string) string {
	if platform == "linux" && getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
		return "no graphical display"
	}
	opener, err := browserOpener()
	if err == nil {
		opener, err = exec.LookPath(opener)
	}
	if err != nil {
		return "no browser opener available"
	}
	dir, err := raceWebStateDir()
	if err != nil {
		return "could not prepare the browser link"
	}
	redirectURL, err := raceWebRedirectFile(dir, authURL)
	if err != nil {
		return "could not prepare the browser link"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, opener, redirectURL).Run(); err != nil {
		return "browser opener failed"
	}
	return ""
}

func raceWebAccessText(result raceWebOpenResult) string {
	listening := fmt.Sprintf("Harbor Race Web listening at %s (port %d, PID %d)", result.Record.Address, result.Port, result.Record.PID)
	if result.BrowserSkippedReason != "" {
		listening += " — " + result.BrowserSkippedReason
	}
	return listening + "\n" + raceWebTunnel(result.Port) + "\nOpen locally: " + result.AuthURL
}

func stopRaceWebDaemon() (bool, error) {
	dir, err := raceWebStateDir()
	if err != nil {
		return false, err
	}
	stopped := false
	lockCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	err = withCLIFileLockCtx(lockCtx, filepath.Join(dir, "web.lock"), func() error {
		rec, _ := readRaceWebRecord(dir)
		key, _ := readRaceWebKey(dir)
		if !probeRaceWeb(lockCtx, rec, key) {
			if rec != nil {
				_ = os.Remove(filepath.Join(dir, "web.json"))
			}
			return nil
		}
		base, err := parseCatalogGatewayAddress(rec.Address)
		if err == nil {
			reqCtx, reqCancel := context.WithTimeout(lockCtx, 2*time.Second)
			req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/api/shutdown", nil)
			if reqErr == nil {
				req.Header.Set("Authorization", "Bearer "+key)
				res, doErr := newModelRaceClient().Do(req)
				if doErr == nil {
					res.Body.Close()
				}
			}
			reqCancel()
		}
		// A shutting-down daemon waits for Native process groups and AGY cleanup.
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			if !processAlive(rec.PID) {
				stopped = true
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		if !stopped && processAlive(rec.PID) {
			_ = syscall.Kill(rec.PID, syscall.SIGTERM)
			time.Sleep(150 * time.Millisecond)
			stopped = !processAlive(rec.PID)
		}
		if cur, _ := readRaceWebRecord(dir); cur != nil && cur.PID == rec.PID {
			_ = os.Remove(filepath.Join(dir, "web.json"))
		}
		return nil
	})
	return stopped, err
}

func runRaceWebDaemon(args []string) error {
	fs := flag.NewFlagSet("_race-web", flag.ContinueOnError)
	port := fs.Int("port", 0, "loopback port")
	idle := fs.Duration("idle", raceWebDefaultIdle, "idle shutdown duration")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir, err := raceWebStateDir()
	if err != nil {
		return err
	}
	key, err := readRaceWebKey(dir)
	if err != nil || key == "" {
		key, err = generateRaceWebKey()
		if err != nil {
			return err
		}
		if err := writeStateFile(filepath.Join(dir, "web.key"), []byte(key+"\n")); err != nil {
			return err
		}
	}

	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}
	defer listener.Close()

	race := newModelRace()
	defer race.Close()
	handler := newRaceWebServer(race, key, listener.Addr().String(), *idle)

	rec := raceWebRecord{
		PID:       os.Getpid(),
		Address:   "http://" + listener.Addr().String(),
		StartedAt: time.Now().UTC(),
	}
	recBytes, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := writeStateFile(filepath.Join(dir, "web.json"), recBytes); err != nil {
		return err
	}
	defer func() {
		if cur, _ := readRaceWebRecord(dir); cur != nil && cur.PID == os.Getpid() {
			_ = os.Remove(filepath.Join(dir, "web.json"))
		}
	}()

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	checkInterval := time.Minute
	if *idle < checkInterval {
		checkInterval = max(200*time.Millisecond, *idle/4)
	}
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()

	for {
		select {
		case err := <-serveErr:
			return err
		case <-sigCh:
			handler.triggerShutdown()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
			return nil
		case <-handler.shutdownCh:
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = srv.Shutdown(ctx)
			return nil
		case now := <-ticker.C:
			if handler.isIdle(now) {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = srv.Shutdown(ctx)
				return nil
			}
		}
	}
}

func raceCommand(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "stop":
			if len(args) != 1 {
				return errors.New("usage: race stop")
			}
			stopped, err := stopRaceWebDaemon()
			if err != nil {
				return err
			}
			if stopped {
				fmt.Println("Stopped Harbor Race Web.")
			} else {
				fmt.Println("Harbor Race Web is not running.")
			}
			return nil
		case "status":
			if len(args) != 1 {
				return errors.New("usage: race status")
			}
			dir, err := raceWebStateDir()
			if err != nil {
				return err
			}
			rec, _ := readRaceWebRecord(dir)
			key, _ := readRaceWebKey(dir)
			if version, ok := raceWebProtocol(context.Background(), rec, key); ok {
				port := raceWebPort(*rec)
				fmt.Printf("Harbor Race Web running at %s (port %d, PID %d)\n", rec.Address, port, rec.PID)
				fmt.Println(raceWebTunnel(port))
				if version == raceWebProtocolVersion {
					fmt.Println("Run ah race --no-open to get the local login URL.")
				} else {
					fmt.Println("Race Web protocol changed. Run ah race stop, then reopen Race Web.")
				}
			} else {
				fmt.Println("Harbor Race Web is not running.")
			}
			return nil
		}
	}
	fs := flag.NewFlagSet("race", flag.ContinueOnError)
	instanceID := fs.String("instance", "", "Magpie instance ID")
	targetID := fs.String("target", "", "Model Race target ID")
	model := fs.String("model", "", "initial model ID")
	port := fs.Int("port", 0, "loopback port")
	noOpen := fs.Bool("no-open", false, "start Race Web without opening a browser")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: race [status|stop] [--target ID | --instance ID] [--model ID] [--port N] [--no-open]")
	}
	result, err := openRaceWeb(raceWebOpenOptions{
		TargetID:   strings.TrimSpace(*targetID),
		InstanceID: strings.TrimSpace(*instanceID),
		Model:      strings.TrimSpace(*model),
		Port:       *port,
		NoOpen:     *noOpen,
	})
	if err != nil {
		return err
	}
	if result.Opened {
		fmt.Printf("Opened Harbor Race Web at %s\n", result.Record.Address)
	} else {
		fmt.Println(raceWebAccessText(result))
	}
	return nil
}
