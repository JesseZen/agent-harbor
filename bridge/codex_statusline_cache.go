package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type codexCacheReading struct {
	Known   bool
	Percent int
	RawPct  float64
	Model   string
	TurnID  string
}

type codexCacheDualReading struct {
	Overall  codexCacheReading
	LastTurn codexCacheReading
}

type codexTokenTotals struct {
	Input  int64
	Cached int64
}

// codexOutputRate is owned by the serial MCP reader.
type codexOutputRate struct {
	selection  statusLineSelection
	lastAt     time.Time
	lastTotal  int64
	active     bool
	turnDelta  int64
	turnActive time.Duration
	lastTPS    int64
}

func (r *codexOutputRate) observe(selection statusLineSelection, state string, usage *codexSLTokenUsage, now time.Time) int64 {
	if usage == nil || usage.OutputTokens == nil || *usage.OutputTokens < 0 {
		*r = codexOutputRate{}
		return 0
	}
	active := state == "working" || state == "thinking"
	total := *usage.OutputTokens
	if selection != r.selection || r.lastAt.IsZero() || total < r.lastTotal {
		*r = codexOutputRate{selection: selection, lastAt: now, lastTotal: total, active: active}
		return 0
	}
	const pollInterval = time.Second
	elapsed := max(0, now.Sub(r.lastAt))
	delta := total - r.lastTotal
	if r.active && active {
		r.turnActive += elapsed
	} else if delta > 0 && (r.active || active) {
		// Only new output provides evidence of activity across a state boundary.
		r.turnActive += min(elapsed, pollInterval)
	}
	if delta > 0 {
		r.turnDelta += delta
		// One poll is the minimum measurable duration, including a short turn
		// that starts and finishes between two ready samples.
		r.lastTPS = r.turnDelta
		if r.turnActive > pollInterval {
			r.lastTPS = max(1, int64(math.Round(float64(r.turnDelta)/r.turnActive.Seconds())))
		}
	}
	if !active && state != "waiting" {
		// Waiting for a background terminal pauses the current turn.
		r.turnDelta, r.turnActive = 0, 0
	}
	r.lastAt, r.lastTotal, r.active = now, total, active
	return r.lastTPS
}

// codexTurnCacheTracker tracks both overall cumulative cache hit rate and
// per-turn cache hit rate from App Server notifications.
type codexTurnCacheTracker struct {
	mu           sync.Mutex
	threadID     string
	modelID      string
	hasBaseline  bool
	baseline     codexTokenTotals
	latest       codexTokenTotals
	hasLatest    bool
	seenTurns    map[string]bool
	activeTurnID string
	turnStart    codexTokenTotals
	turnHasBase  bool
	turnSeenUse  bool
	turnModel    string
	turnMaxIn    int64
	turnMaxCache int64
	lastComplete codexCacheReading
}

func newCodexTurnCacheTracker() *codexTurnCacheTracker {
	return &codexTurnCacheTracker{seenTurns: map[string]bool{}}
}

func (t *codexTurnCacheTracker) Reset(threadID, modelID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resetLocked(threadID, modelID)
}

func (t *codexTurnCacheTracker) resetLocked(threadID, modelID string) {
	t.threadID = threadID
	t.modelID = modelID
	t.hasBaseline = false
	t.baseline = codexTokenTotals{}
	t.latest = codexTokenTotals{}
	t.hasLatest = false
	t.seenTurns = map[string]bool{}
	t.activeTurnID = ""
	t.turnStart = codexTokenTotals{}
	t.turnHasBase = false
	t.turnSeenUse = false
	t.turnModel = ""
	t.turnMaxIn = 0
	t.turnMaxCache = 0
	t.lastComplete = codexCacheReading{}
}

func (t *codexTurnCacheTracker) SetBaseline(threadID, modelID string, total codexTokenTotals) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if threadID != t.threadID {
		t.resetLocked(threadID, modelID)
	}
	if modelID != "" && t.modelID != "" && modelID != t.modelID {
		t.modelID = modelID
		t.lastComplete = codexCacheReading{}
	} else if modelID != "" {
		t.modelID = modelID
	}
	if total.Input >= 0 && total.Cached >= 0 && total.Cached <= total.Input {
		t.hasBaseline = true
		t.baseline = total
		t.latest = total
		t.hasLatest = total.Input > 0
	}
}

func (t *codexTurnCacheTracker) OnModelChanged(threadID, modelID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if threadID != t.threadID {
		t.resetLocked(threadID, modelID)
		return
	}
	if modelID != t.modelID {
		t.modelID = modelID
		t.lastComplete = codexCacheReading{}
	}
}

func (t *codexTurnCacheTracker) OnTokenUsage(threadID, turnID, modelID string, total codexTokenTotals) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if threadID == "" || turnID == "" {
		return
	}
	if t.threadID != "" && threadID != t.threadID {
		t.resetLocked(threadID, modelID)
	} else if t.threadID == "" {
		t.threadID = threadID
	}
	if t.seenTurns[turnID] {
		return
	}
	if total.Input < 0 || total.Cached < 0 || total.Cached > total.Input {
		t.invalidateTurnLocked()
		return
	}
	if t.activeTurnID != turnID {
		if t.activeTurnID != "" && !t.seenTurns[t.activeTurnID] {
			t.baseline = t.latest
		}
		t.activeTurnID = turnID
		t.turnStart = t.baseline
		t.turnHasBase = t.hasBaseline
		t.turnSeenUse = false
		t.turnModel = modelID
		t.turnMaxIn = 0
		t.turnMaxCache = 0
		if !t.turnHasBase {
			t.hasBaseline = true
			t.baseline = total
			t.latest = total
			t.hasLatest = total.Input > 0
			return
		}
	}
	if modelID != "" {
		t.turnModel = modelID
	}
	if total.Input < t.turnStart.Input || total.Cached < t.turnStart.Cached {
		t.hasBaseline = true
		t.baseline = total
		t.latest = total
		t.hasLatest = total.Input > 0
		t.invalidateTurnLocked()
		return
	}
	if t.turnSeenUse && (total.Input < t.turnMaxIn || total.Cached < t.turnMaxCache) {
		return
	}
	t.turnSeenUse = true
	t.turnMaxIn = total.Input
	t.turnMaxCache = total.Cached
	t.latest = total
	t.hasLatest = total.Input > 0
}

func (t *codexTurnCacheTracker) OnTurnCompleted(threadID, turnID, modelID string, succeeded bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if threadID == "" || turnID == "" || (t.threadID != "" && threadID != t.threadID) {
		return
	}
	if t.seenTurns[turnID] {
		return
	}
	t.seenTurns[turnID] = true
	defer func() {
		if t.activeTurnID == turnID {
			t.baseline = t.latest
			t.hasBaseline = true
			t.activeTurnID = ""
			t.turnHasBase = false
			t.turnSeenUse = false
			t.turnModel = ""
			t.turnMaxIn = 0
			t.turnMaxCache = 0
		}
	}()
	if !succeeded || t.activeTurnID != turnID || !t.turnHasBase || !t.turnSeenUse {
		return
	}
	deltaIn := t.turnMaxIn - t.turnStart.Input
	deltaCached := t.turnMaxCache - t.turnStart.Cached
	reading, ok := computeCachePercent(deltaIn, deltaCached)
	if !ok {
		return
	}
	effectiveModel := modelID
	if effectiveModel == "" {
		effectiveModel = t.turnModel
	}
	if effectiveModel == "" {
		effectiveModel = t.modelID
	}
	reading.Model = effectiveModel
	reading.TurnID = turnID
	t.lastComplete = reading
}

func (t *codexTurnCacheTracker) invalidateTurnLocked() {
	t.turnHasBase = false
	t.turnSeenUse = false
	t.lastComplete = codexCacheReading{}
}

func (t *codexTurnCacheTracker) Reading(threadID, modelID string) codexCacheReading {
	t.mu.Lock()
	defer t.mu.Unlock()
	if threadID == "" || threadID != t.threadID || !t.lastComplete.Known {
		return codexCacheReading{}
	}
	if modelID != "" && t.lastComplete.Model != "" && !strings.EqualFold(t.lastComplete.Model, modelID) {
		return codexCacheReading{}
	}
	return t.lastComplete
}

func (t *codexTurnCacheTracker) OverallReading(threadID string) codexCacheReading {
	t.mu.Lock()
	defer t.mu.Unlock()
	if threadID == "" || threadID != t.threadID || !t.hasLatest {
		return codexCacheReading{}
	}
	r, ok := computeCachePercent(t.latest.Input, t.latest.Cached)
	if !ok {
		return codexCacheReading{}
	}
	return r
}

func computeCachePercent(deltaIn, deltaCached int64) (codexCacheReading, bool) {
	if deltaIn <= 0 || deltaCached < 0 || deltaCached > deltaIn {
		return codexCacheReading{}, false
	}
	raw := (float64(deltaCached) * 100.0) / float64(deltaIn)
	pct := int(math.Round(raw))
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return codexCacheReading{Known: true, Percent: pct, RawPct: raw}, true
}

type codexRolloutPassiveObservation struct {
	Model             string
	ContextWindowSize int64
	UsedTokens        int64
	OverallCache      codexCacheReading
	LastTurnCache     codexCacheReading
	UpdatedAt         time.Time
}

// codexRolloutCacheReader reads overall and per-turn cache evidence strictly inside
// the bound Profile's CODEX_HOME/{sessions,archived_sessions} for the displayed thread ID.
type codexRolloutCacheReader struct {
	mu           sync.Mutex
	codexHome    string
	cachedThread string
	cachedPath   string
	cachedSize   int64
	cachedMtime  time.Time
	cachedModel  string
	cachedDual   codexCacheDualReading
	lastScanAt   time.Time
	now          func() time.Time
}

func newCodexRolloutCacheReader(codexHome string) *codexRolloutCacheReader {
	return &codexRolloutCacheReader{codexHome: codexHome, now: time.Now}
}

func (r *codexRolloutCacheReader) Read(threadID, expectedModel string) codexCacheReading {
	return r.ReadDual(threadID, expectedModel).LastTurn
}

func (r *codexRolloutCacheReader) ReadDual(threadID, expectedModel string) codexCacheDualReading {
	if r == nil || strings.TrimSpace(r.codexHome) == "" || !validCodexID(threadID) {
		return codexCacheDualReading{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	path := r.cachedPath
	if r.cachedThread != threadID || path == "" {
		r.cachedThread = threadID
		r.cachedPath = ""
		r.cachedSize = -1
		r.cachedMtime = time.Time{}
		r.cachedDual = codexCacheDualReading{}
		path = r.locateRolloutLocked(threadID)
		r.cachedPath = path
	} else {
		if _, err := os.Stat(path); err != nil {
			path = r.locateRolloutLocked(threadID)
			r.cachedPath = path
		}
	}
	if path == "" {
		return codexCacheDualReading{}
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return codexCacheDualReading{}
	}
	if info.Size() == r.cachedSize && info.ModTime().Equal(r.cachedMtime) && r.cachedModel == expectedModel {
		return r.cachedDual
	}
	obs := readRolloutDualAndContext(r.codexHome, path, threadID, expectedModel)
	dual := codexCacheDualReading{Overall: obs.OverallCache, LastTurn: obs.LastTurnCache}
	r.cachedSize = info.Size()
	r.cachedMtime = info.ModTime()
	r.cachedModel = expectedModel
	r.cachedDual = dual
	return dual
}

func (r *codexRolloutCacheReader) locateRolloutLocked(threadID string) string {
	now := r.now()
	if !r.lastScanAt.IsZero() && now.Sub(r.lastScanAt) < 500*time.Millisecond && r.cachedPath == "" {
		return ""
	}
	r.lastScanAt = now
	return locateCodexRolloutPath(r.codexHome, threadID)
}

func locateCodexRolloutPath(codexHome, threadID string) string {
	if strings.TrimSpace(codexHome) == "" || !validCodexID(threadID) {
		return ""
	}
	resolvedHome, err := filepath.EvalSymlinks(codexHome)
	if err != nil {
		return ""
	}
	suffix := "-" + threadID + ".jsonl"
	// Fast path: check today's and yesterday's date folders before walking the full history tree.
	now := time.Now()
	for _, day := range []time.Time{now, now.UTC(), now.Add(-24 * time.Hour)} {
		dayDir := filepath.Join(resolvedHome, "sessions", day.Format("2006"), day.Format("01"), day.Format("02"))
		if entries, readErr := os.ReadDir(dayDir); readErr == nil {
			var best string
			var bestTime time.Time
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), suffix) {
					if info, sErr := e.Info(); sErr == nil && info.Mode().IsRegular() {
						if best == "" || info.ModTime().After(bestTime) {
							best = filepath.Join(dayDir, e.Name())
							bestTime = info.ModTime()
						}
					}
				}
			}
			if best != "" {
				return best
			}
		}
	}
	var bestPath string
	var bestMtime time.Time
	for _, sub := range []string{"sessions", "archived_sessions"} {
		root := filepath.Join(resolvedHome, sub)
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(d.Name(), suffix) {
				if info, statErr := d.Info(); statErr == nil && info.Mode().IsRegular() {
					if bestPath == "" || info.ModTime().After(bestMtime) {
						bestPath = p
						bestMtime = info.ModTime()
					}
				}
			}
			return nil
		})
		if bestPath != "" {
			break
		}
	}
	return bestPath
}

func readRolloutLastTurnCache(codexHome, path, threadID, expectedModel string) codexCacheReading {
	return readRolloutDualAndContext(codexHome, path, threadID, expectedModel).LastTurnCache
}

func readRolloutDualAndContext(codexHome, path, threadID, expectedModel string) codexRolloutPassiveObservation {
	if !filepath.IsAbs(path) || !strings.HasSuffix(filepath.Base(path), "-"+threadID+".jsonl") {
		return codexRolloutPassiveObservation{}
	}
	resolvedHome, err := filepath.EvalSymlinks(codexHome)
	if err != nil {
		return codexRolloutPassiveObservation{}
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return codexRolloutPassiveObservation{}
	}
	rel, err := filepath.Rel(resolvedHome, resolvedPath)
	if err != nil || !(strings.HasPrefix(rel, "sessions"+string(filepath.Separator)) || strings.HasPrefix(rel, "archived_sessions"+string(filepath.Separator))) {
		return codexRolloutPassiveObservation{}
	}
	info, err := os.Stat(resolvedPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return codexRolloutPassiveObservation{}
	}
	file, err := os.Open(resolvedPath)
	if err != nil {
		return codexRolloutPassiveObservation{}
	}
	defer file.Close()

	const maxTail = 512 << 10
	truncated := info.Size() > maxTail
	length := min(info.Size(), maxTail)
	buf := make([]byte, length)
	n, _ := file.ReadAt(buf, info.Size()-length)
	obs := parseRolloutDualAndContext(buf[:n], truncated, expectedModel)
	obs.UpdatedAt = info.ModTime().UTC()
	return obs
}

func parseRolloutTurnCache(data []byte, truncated bool, expectedModel string) codexCacheReading {
	return parseRolloutDualAndContext(data, truncated, expectedModel).LastTurnCache
}

func parseRolloutDualAndContext(data []byte, truncated bool, expectedModel string) codexRolloutPassiveObservation {
	lines := bytes.Split(data, []byte{'\n'})
	startIdx := 0
	if truncated && len(lines) > 0 {
		startIdx = 1
	}

	type rawUsage struct {
		Input  int64 `json:"input_tokens"`
		Cached int64 `json:"cached_input_tokens"`
		Total  int64 `json:"total_tokens"`
	}
	type rolloutLine struct {
		Type    string `json:"type"`
		Payload struct {
			Type            string `json:"type"`
			TurnID          string `json:"turn_id"`
			RootTurnID      string `json:"root_turn_id"`
			Model           string `json:"model"`
			TurnAttribution *struct {
				TurnID       string `json:"turn_id"`
				TurnTrigger  string `json:"turn_trigger"`
				ParentTurnID string `json:"parent_turn_id"`
				RootTurnID   string `json:"root_turn_id"`
			} `json:"turn_attribution"`
			Error json.RawMessage `json:"error"`
			Info  *struct {
				Window int64     `json:"model_context_window"`
				Total  *rawUsage `json:"total_token_usage"`
				Last   *rawUsage `json:"last_token_usage"`
			} `json:"info"`
		} `json:"payload"`
	}

	var (
		hasPriorTotal   bool
		priorTotal      codexTokenTotals
		inMainTurn      bool
		activeTurnID    string
		activeTurnModel string
		turnHasBase     bool
		turnBase        codexTokenTotals
		turnSeenToken   bool
		turnLatestTotal codexTokenTotals
		turnCallCount   int
		turnLastCall    codexTokenTotals
		lastCompleted   codexCacheReading
		lastCompletedOK bool
		lastTurnModel   string
		latestWindow    int64
		latestUsed      int64
		latestOverall   codexCacheReading
	)
	if !truncated {
		hasPriorTotal = true
	}

	for i := startIdx; i < len(lines); i++ {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		if !bytes.Contains(line, []byte(`"token_count"`)) &&
			!bytes.Contains(line, []byte(`"task_started"`)) &&
			!bytes.Contains(line, []byte(`"task_complete"`)) &&
			!bytes.Contains(line, []byte(`"turn_context"`)) {
			continue
		}
		var rec rolloutLine
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		switch rec.Type {
		case "turn_context":
			if rec.Payload.Model != "" {
				if inMainTurn && (rec.Payload.TurnID == "" || rec.Payload.TurnID == activeTurnID) {
					activeTurnModel = rec.Payload.Model
				}
				lastTurnModel = rec.Payload.Model
			}
		case "event_msg":
			switch rec.Payload.Type {
			case "task_started":
				isMain := true
				turnID := rec.Payload.TurnID
				if attr := rec.Payload.TurnAttribution; attr != nil {
					if attr.ParentTurnID != "" {
						isMain = false
					}
					if attr.TurnTrigger != "" && attr.TurnTrigger != "user" {
						isMain = false
					}
					if turnID == "" {
						turnID = attr.TurnID
					}
				}
				if !isMain {
					continue
				}
				inMainTurn = true
				activeTurnID = turnID
				activeTurnModel = ""
				turnHasBase = hasPriorTotal
				turnBase = priorTotal
				turnSeenToken = false
				turnLatestTotal = codexTokenTotals{}
				turnCallCount = 0
				turnLastCall = codexTokenTotals{}

			case "token_count":
				if rec.Payload.Info == nil {
					continue
				}
				if rec.Payload.Info.Window > 0 {
					latestWindow = rec.Payload.Info.Window
				}
				if rec.Payload.Info.Last != nil && rec.Payload.Info.Last.Total > 0 {
					latestUsed = rec.Payload.Info.Last.Total
				}
				if rec.Payload.Info.Total == nil {
					continue
				}
				tot := codexTokenTotals{
					Input:  rec.Payload.Info.Total.Input,
					Cached: rec.Payload.Info.Total.Cached,
				}
				if tot.Input < 0 || tot.Cached < 0 || tot.Cached > tot.Input {
					continue
				}
				if ov, ok := computeCachePercent(tot.Input, tot.Cached); ok {
					latestOverall = ov
				}
				if inMainTurn {
					if turnSeenToken && (tot.Input < turnLatestTotal.Input || tot.Cached < turnLatestTotal.Cached) {
						turnHasBase = false
					} else {
						turnSeenToken = true
						turnLatestTotal = tot
						turnCallCount++
						if rec.Payload.Info.Last != nil {
							turnLastCall = codexTokenTotals{
								Input:  rec.Payload.Info.Last.Input,
								Cached: rec.Payload.Info.Last.Cached,
							}
						}
					}
				}
				hasPriorTotal = true
				priorTotal = tot

			case "task_complete":
				if !inMainTurn {
					continue
				}
				if activeTurnID != "" && rec.Payload.TurnID != "" && rec.Payload.TurnID != activeTurnID {
					continue
				}
				hasErr := len(rec.Payload.Error) > 0 && string(bytes.TrimSpace(rec.Payload.Error)) != "null"
				turnModel := activeTurnModel
				if turnModel == "" {
					turnModel = lastTurnModel
				}
				if !hasErr && turnSeenToken {
					var deltaIn, deltaCached int64
					valid := false
					if turnHasBase && turnLatestTotal.Input >= turnBase.Input && turnLatestTotal.Cached >= turnBase.Cached {
						deltaIn = turnLatestTotal.Input - turnBase.Input
						deltaCached = turnLatestTotal.Cached - turnBase.Cached
						valid = true
					} else if turnCallCount == 1 && turnLastCall.Input > 0 && turnLastCall.Cached >= 0 && turnLastCall.Cached <= turnLastCall.Input {
						deltaIn = turnLastCall.Input
						deltaCached = turnLastCall.Cached
						valid = true
					}
					if valid {
						if r, ok := computeCachePercent(deltaIn, deltaCached); ok {
							r.Model = turnModel
							r.TurnID = activeTurnID
							lastCompleted = r
							lastCompletedOK = true
						} else {
							lastCompleted = codexCacheReading{}
							lastCompletedOK = false
						}
					} else {
						lastCompleted = codexCacheReading{}
						lastCompletedOK = false
					}
				}
				inMainTurn = false
				activeTurnID = ""
				activeTurnModel = ""
			}
		}
	}

	var outTurn codexCacheReading
	if lastCompletedOK {
		if expectedModel == "" || lastCompleted.Model == "" || strings.EqualFold(lastCompleted.Model, expectedModel) {
			outTurn = lastCompleted
		}
	}
	return codexRolloutPassiveObservation{
		Model:             lastTurnModel,
		ContextWindowSize: latestWindow,
		UsedTokens:        latestUsed,
		OverallCache:      latestOverall,
		LastTurnCache:     outTurn,
	}
}
