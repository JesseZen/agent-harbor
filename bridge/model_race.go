package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Ikaleio/dubias/sdk/go"
)

type modelRaceMode string

const (
	modelRaceCandy           modelRaceMode = "candy"
	modelRacePelican         modelRaceMode = "pelican"
	modelRaceFingerprint     modelRaceMode = "fingerprint"
	modelRaceCustom          modelRaceMode = "custom"
	modelRaceMixed           modelRaceMode = "mixed"
	modelRaceMaxSlots                      = 8
	modelRaceMaxActiveRuns                 = 4
	modelRaceMaxCustomPrompt               = 32 << 10
	modelRaceMaxOutputTokens               = 131072
	modelRaceHistoryLimit                  = 5
	modelRaceHistoryAge                    = 24 * time.Hour
)

type modelRaceSlot struct {
	Model           string        `json:"Model"`
	Effort          string        `json:"Effort,omitempty"`
	Mode            modelRaceMode `json:"Mode,omitempty"`
	Prompt          string        `json:"Prompt,omitempty"`
	MaxOutputTokens int           `json:"MaxOutputTokens,omitempty"`
	Number          int           `json:"Number,omitempty"`
}

func (s modelRaceSlot) effectiveMode(runMode modelRaceMode) modelRaceMode {
	if s.Mode != "" {
		return s.Mode
	}
	return runMode
}

type modelRaceResult struct {
	Slot                                                  modelRaceSlot
	State, Output, Model, Problem, Fingerprint, Reference string
	ProbesDone, ProbesTotal                               int
	StartedAt                                             time.Time
	FirstText, Elapsed                                    time.Duration
	Fallback                                              bool
}

type modelRaceRun struct {
	ID, InstanceID         string
	Mode                   modelRaceMode
	StartedAt, CompletedAt time.Time
	Results                []modelRaceResult
	HistoryError           string `json:"-"`
	InstanceIdentity       string
	Challenges             []lmfpd.Challenge `json:",omitempty"`
}

type modelRace struct {
	mu           sync.Mutex
	runs         map[string][]modelRaceRun
	active       map[string]context.CancelFunc
	listeners    map[chan struct{}]struct{}
	closed       bool
	resolve      func(context.Context, string) (magpieInstance, error)
	catalog      func(context.Context, string) ([]catalogModel, error)
	client       *http.Client
	loadDetector func(context.Context, lmfpd.LoadOptions) (modelRaceDetector, error)
}

func newModelRace() *modelRace {
	return &modelRace{
		runs:      make(map[string][]modelRaceRun),
		active:    make(map[string]context.CancelFunc),
		listeners: make(map[chan struct{}]struct{}),
		resolve:   resolveModelRaceInstance,
		catalog:   modelRaceCatalog,
		client:    newModelRaceClient(),
		loadDetector: func(ctx context.Context, options lmfpd.LoadOptions) (modelRaceDetector, error) {
			return lmfpd.Load(ctx, options)
		},
	}
}

func (m *modelRace) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	if m.listeners == nil {
		m.listeners = make(map[chan struct{}]struct{})
	}
	m.listeners[ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.listeners, ch)
		m.mu.Unlock()
	}
}

func (m *modelRace) notifyLocked() {
	for ch := range m.listeners {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *modelRace) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.active)
}

func resolveModelRaceInstance(ctx context.Context, id string) (magpieInstance, error) {
	registry, err := loadMagpieRegistry()
	if err != nil {
		return magpieInstance{}, err
	}
	instance, ok := registry.find(id)
	if !ok {
		return magpieInstance{}, errors.New("Magpie instance not found")
	}
	probe := probeGatewayContext(ctx, instance.Address)
	health := instance.health(probe)
	if health.State != instanceVerified || instance.ConfigDir == "" {
		if health.Detail != "" {
			return magpieInstance{}, fmt.Errorf("cannot verify the selected Magpie instance: %s", health.Detail)
		}
		return magpieInstance{}, errors.New("cannot verify the selected Magpie instance; refresh Connections")
	}
	if instance.Kind == "managed" {
		if err := requireManagedAntigravityIsolationContext(ctx, instance.Address); err != nil {
			return magpieInstance{}, err
		}
	}
	return instance, nil
}

func modelRaceCatalog(ctx context.Context, address string) ([]catalogModel, error) {
	models, err := fetchCatalogContext(ctx, address, nil)
	if err != nil {
		return nil, err
	}
	enrichCatalogEffortsContext(ctx, address, models)
	return models, ctx.Err()
}

func (m *modelRace) Catalog(instanceID string) ([]catalogModel, error) {
	ctx := context.Background()
	instance, err := m.resolve(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	return m.catalog(ctx, instance.Address)
}

func modelRaceInstanceIdentity(instance magpieInstance) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(instance.Address+"\x00"+instance.ConfigDir)))
}

func validModelRaceSlotMode(mode modelRaceMode) bool {
	switch mode {
	case modelRaceCandy, modelRacePelican, modelRaceFingerprint, modelRaceCustom:
		return true
	default:
		return false
	}
}

func (m *modelRace) Start(instanceID, identity string, mode modelRaceMode, slots []modelRaceSlot) (string, error) {
	if instanceID == "" || identity == "" {
		return "", errors.New("choose a verified Magpie instance")
	}
	results := make([]modelRaceResult, 0, len(slots))
	var summaryMode modelRaceMode
	for i, slot := range slots {
		slot.Model = strings.TrimSpace(slot.Model)
		if slot.Model == "" {
			continue
		}
		if slot.Number == 0 {
			slot.Number = i + 1
		}
		slotMode := slot.Mode
		if slotMode == "" {
			slotMode = mode
		}
		if !validModelRaceSlotMode(slotMode) {
			return "", errors.New("unknown Race mode")
		}
		slot.Mode = slotMode
		if slotMode == modelRaceCustom {
			slot.Prompt = strings.TrimSpace(slot.Prompt)
			if slot.Prompt == "" {
				return "", fmt.Errorf("slot #%d requires a custom prompt", slot.Number)
			}
			if len(slot.Prompt) > modelRaceMaxCustomPrompt {
				return "", fmt.Errorf("slot #%d custom prompt exceeds the %d KiB limit", slot.Number, modelRaceMaxCustomPrompt>>10)
			}
		} else {
			slot.Prompt = ""
		}
		if slot.MaxOutputTokens < 0 || slot.MaxOutputTokens > modelRaceMaxOutputTokens {
			return "", fmt.Errorf("slot #%d max_output_tokens must be between 0 and %d", slot.Number, modelRaceMaxOutputTokens)
		}
		if summaryMode == "" {
			summaryMode = slotMode
		} else if summaryMode != slotMode {
			summaryMode = modelRaceMixed
		}
		results = append(results, newModelRaceResult(slot, summaryMode))
	}
	if len(results) == 0 || len(results) > modelRaceMaxSlots {
		return "", fmt.Errorf("choose one to %d models", modelRaceMaxSlots)
	}
	run := modelRaceRun{
		ID: rand.Text(), InstanceID: instanceID, StartedAt: time.Now().UTC(),
		Mode: summaryMode, Results: results, InstanceIdentity: identity,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.canStartLocked(""); err != nil {
		return "", err
	}
	m.runs[instanceID] = append(m.runs[instanceID], run)
	m.launch(run, -1)
	return run.ID, nil
}

func newModelRaceResult(slot modelRaceSlot, runMode modelRaceMode) modelRaceResult {
	count := 1
	if slot.effectiveMode(runMode) == modelRaceFingerprint {
		count = 3
	}
	return modelRaceResult{Slot: slot, State: "queued", ProbesTotal: count}
}

func (m *modelRace) Retry(runID string, slot int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.canStartLocked(runID); err != nil {
		return err
	}
	for instanceID, runs := range m.runs {
		m.runs[instanceID] = trimModelRaceRuns(runs, time.Now())
		i := slices.IndexFunc(m.runs[instanceID], func(run modelRaceRun) bool { return run.ID == runID })
		if i < 0 {
			continue
		}
		run := &m.runs[instanceID][i]
		if slot < 0 || slot >= len(run.Results) || run.Results[slot].State != "failed" {
			return errors.New("choose a failed slot to retry")
		}
		if run.Results[slot].Slot.effectiveMode(run.Mode) == modelRaceFingerprint && len(run.Challenges) != 3 {
			return errors.New("no fingerprint challenges were loaded; start a new Race")
		}
		// Re-resolve the instance before retrying and check against the original.
		run.CompletedAt = time.Time{}
		run.HistoryError = ""
		run.Results[slot] = newModelRaceResult(run.Results[slot].Slot, run.Mode)
		m.launch(*run, slot)
		return nil
	}
	return errors.New("this Race has expired")
}

func (m *modelRace) canStartLocked(runID string) error {
	if m.closed {
		return errors.New("Race is closing")
	}
	if runID != "" {
		if _, running := m.active[runID]; running {
			return errors.New("this Race is already running")
		}
	}
	if len(m.active) >= modelRaceMaxActiveRuns {
		return fmt.Errorf("at most %d Races can run concurrently", modelRaceMaxActiveRuns)
	}
	return nil
}

// launch is called with m.mu held. The worker never depends on the active page.
func (m *modelRace) launch(run modelRaceRun, retry int) {
	ctx, cancel := context.WithCancel(context.Background())
	if m.active == nil {
		m.active = make(map[string]context.CancelFunc)
	}
	m.active[run.ID] = cancel
	m.notifyLocked()
	go func() {
		defer cancel()
		m.execute(ctx, run, retry)
		m.finish(run, retry)
	}()
}

func (m *modelRace) Cancel(runID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cancel, ok := m.active[runID]; ok && cancel != nil {
		cancel()
		m.notifyLocked()
	}
}

func (m *modelRace) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, cancel := range m.active {
		if cancel != nil {
			cancel()
		}
	}
	m.notifyLocked()
	m.client.CloseIdleConnections()
}

func (m *modelRace) execute(ctx context.Context, run modelRaceRun, retry int) {
	instance, err := m.resolve(ctx, run.InstanceID)
	if err != nil {
		m.failQueued(ctx, run, retry, err)
		return
	}
	identity := modelRaceInstanceIdentity(instance)
	if run.InstanceIdentity != "" && run.InstanceIdentity != identity {
		m.failQueued(ctx, run, retry, errors.New("Magpie instance changed since this Race"))
		return
	}
	if ctx.Err() != nil {
		m.failQueued(ctx, run, retry, ctx.Err())
		return
	}
	m.change(run, func(current *modelRaceRun) { current.InstanceIdentity = identity })
	models, err := m.catalog(ctx, instance.Address)
	if err != nil {
		m.failQueued(ctx, run, retry, err)
		return
	}
	if ctx.Err() != nil {
		m.failQueued(ctx, run, retry, ctx.Err())
		return
	}

	if retry < 0 && slices.ContainsFunc(run.Results, func(result modelRaceResult) bool {
		return result.Slot.effectiveMode(run.Mode) == modelRaceFingerprint
	}) {
		run.Challenges, _ = lmfpd.GenerateChallenges(3)
		m.change(run, func(current *modelRaceRun) { current.Challenges = run.Challenges })
	}
	loadReference := sync.OnceValues(func() (modelRaceReference, error) { return m.loadFingerprintReference(ctx) })

	var workers sync.WaitGroup
	for i, result := range run.Results {
		if retry >= 0 && retry != i {
			continue
		}
		index := slices.IndexFunc(models, func(model catalogModel) bool { return model.ID == result.Slot.Model })
		if index < 0 {
			m.setFailure(ctx, run, i, errors.New("model is no longer in this Magpie catalog"))
			continue
		}
		if result.Slot.Effort != "" && !slices.Contains(models[index].SupportedEfforts, result.Slot.Effort) {
			m.setFailure(ctx, run, i, errors.New("model does not advertise the selected reasoning effort"))
			continue
		}
		workers.Go(func() {
			var reference modelRaceReference
			if result.Slot.effectiveMode(run.Mode) == modelRaceFingerprint {
				var err error
				reference, err = loadReference()
				if err != nil || ctx.Err() != nil {
					m.setFailure(ctx, run, i, err)
					return
				}
			}
			m.executeSlot(ctx, run, i, instance.Address, result.Slot, reference)
		})
	}
	workers.Wait()
}

func (m *modelRace) failQueued(ctx context.Context, run modelRaceRun, retry int, err error) {
	for i := range run.Results {
		if retry < 0 || i == retry {
			m.setFailure(ctx, run, i, err)
		}
	}
}

func (m *modelRace) setFailure(ctx context.Context, run modelRaceRun, i int, err error) {
	m.change(run, func(current *modelRaceRun) {
		finishRaceResult(ctx, &current.Results[i], err)
	})
}

func finishRaceResult(ctx context.Context, result *modelRaceResult, err error) {
	switch {
	case ctx.Err() != nil:
		result.State, result.Problem = "cancelled", ""
	case err != nil:
		result.State, result.Problem = "failed", err.Error()
	default:
		result.State = "completed"
	}
}

func (m *modelRace) change(run modelRaceRun, update func(*modelRaceRun)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.runs[run.InstanceID] {
		current := &m.runs[run.InstanceID][i]
		if current.ID == run.ID {
			update(current)
			m.notifyLocked()
			return
		}
	}
}

func (m *modelRace) finish(run modelRaceRun, retry int) {
	var completed modelRaceRun
	m.change(run, func(current *modelRaceRun) {
		completed = cloneModelRaceRun(*current)
		completed.CompletedAt = time.Now().UTC()
	})
	if _, err := modelRaceHistory(run.InstanceID, &completed, retry); err != nil {
		completed.HistoryError = "Could not save Race history: " + err.Error()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.runs[run.InstanceID] {
		if m.runs[run.InstanceID][i].ID == run.ID {
			m.runs[run.InstanceID][i] = completed
			break
		}
	}
	m.runs[run.InstanceID] = trimModelRaceRuns(m.runs[run.InstanceID], time.Now())
	delete(m.active, run.ID)
	m.notifyLocked()
}

func (m *modelRace) Runs(instanceID string) ([]modelRaceRun, error) {
	history, err := modelRaceHistory(instanceID, nil, -1)
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, run := range history {
		position := slices.IndexFunc(m.runs[instanceID], func(current modelRaceRun) bool { return current.ID == run.ID })
		if position < 0 {
			m.runs[instanceID] = append(m.runs[instanceID], run)
		} else if current := &m.runs[instanceID][position]; !current.CompletedAt.IsZero() && run.CompletedAt.After(current.CompletedAt) {
			*current = run
		}
	}
	return m.current(instanceID), err
}

func (m *modelRace) Current(instanceID string) []modelRaceRun {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current(instanceID)
}

func (m *modelRace) current(instanceID string) []modelRaceRun {
	m.runs[instanceID] = trimModelRaceRuns(m.runs[instanceID], time.Now())
	out := make([]modelRaceRun, 0, len(m.runs[instanceID]))
	for _, run := range m.runs[instanceID] {
		out = append(out, cloneModelRaceRun(run))
	}
	return out
}

func cloneModelRaceRun(run modelRaceRun) modelRaceRun {
	run.Results = slices.Clone(run.Results)
	run.Challenges = slices.Clone(run.Challenges)
	return run
}

func trimModelRaceRuns(runs []modelRaceRun, now time.Time) []modelRaceRun {
	slices.SortStableFunc(runs, func(a, b modelRaceRun) int {
		if a.CompletedAt.IsZero() != b.CompletedAt.IsZero() {
			if a.CompletedAt.IsZero() {
				return -1
			}
			return 1
		}
		if a.CompletedAt.IsZero() {
			return b.StartedAt.Compare(a.StartedAt)
		}
		return b.CompletedAt.Compare(a.CompletedAt)
	})
	completed := 0
	return slices.DeleteFunc(runs, func(run modelRaceRun) bool {
		if run.CompletedAt.IsZero() {
			return false
		}
		if !run.CompletedAt.Add(modelRaceHistoryAge).After(now) {
			return true
		}
		completed++
		return completed > modelRaceHistoryLimit
	})
}

func modelRaceHistory(instanceID string, completed *modelRaceRun, retry int) ([]modelRaceRun, error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "model-race")
	if err := ensureHome(dir); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%x", sha256.Sum256([]byte(instanceID)))
	path := filepath.Join(dir, name+".json")
	var history []modelRaceRun
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err = withCLIFileLockCtx(ctx, filepath.Join(dir, name+".lock"), func() error {
		data, err := os.ReadFile(path)
		if err == nil {
			if err := json.Unmarshal(data, &history); err != nil {
				return errors.New("invalid Race history")
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		count := len(history)
		if completed != nil {
			existing := slices.IndexFunc(history, func(run modelRaceRun) bool { return run.ID == completed.ID })
			if existing < 0 {
				history = append(history, *completed)
			} else {
				previous := &history[existing]
				if retry >= 0 && len(previous.Results) == len(completed.Results) {
					// Preserve results saved by another process retrying this Race.
					if previous.Results[retry].State != "completed" {
						previous.Results[retry] = completed.Results[retry]
						previous.CompletedAt = time.Now().UTC()
					}
					*completed = *previous
				} else {
					*previous = *completed
				}
			}
		}
		history = trimModelRaceRuns(history, time.Now())
		if completed == nil && count == len(history) {
			return nil
		}
		data, err = json.Marshal(history)
		if err != nil {
			return err
		}
		return writeStateFile(path, data)
	})
	return history, err
}
