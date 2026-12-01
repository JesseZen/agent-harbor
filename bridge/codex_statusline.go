package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	slColorContext  = "#c7b7ea"
	slColorCache    = "#a4cec8"
	slColorBilling  = "#c5ce9a"
	slColorHealthy  = "#abd3a4"
	slColorWarning  = "#e0bc7d"
	slColorCritical = "#eda5a2"
)

// codexStatusLineState matches Codex 0.172.0's statusline.d.ts snapshot payload.
type codexStatusLineState struct {
	Account codexSLAccount `json:"account"`
	App     codexSLApp     `json:"app"`
	Config  codexSLConfig  `json:"config"`
	Thread  codexSLThread  `json:"thread"`
}

type codexSLAccount struct {
	RateLimits []codexSLRateLimit `json:"rate_limits"`
	Workspace  *struct {
		Headline string `json:"headline"`
	} `json:"workspace,omitempty"`
}

type codexSLRateLimit struct {
	LimitID        string             `json:"limit_id"`
	LimitName      *string            `json:"limit_name"`
	PrimaryLimit   *codexSLRateWindow `json:"primary_limit"`
	SecondaryLimit *codexSLRateWindow `json:"secondary_limit"`
}

type codexSLRateWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes *int    `json:"window_minutes"`
	ResetsAt      *int64  `json:"resets_at"`
}

type codexSLApp struct {
	CLIVersion  string `json:"cli_version"`
	DisplayMode string `json:"display_mode"`
}

type codexSLConfig struct {
	StatuslineItems []string `json:"statusline_items"`
	Profile         string   `json:"profile,omitempty"`
}

type codexSLThread struct {
	ID          string              `json:"id"`
	Name        *string             `json:"name"`
	Agent       codexSLAgent        `json:"agent"`
	Model       codexSLModel        `json:"model"`
	Workspace   codexSLWorkspace    `json:"workspace"`
	Usage       codexSLUsage        `json:"usage"`
	Approval    *codexSLApproval    `json:"approval,omitempty"`
	Permissions *codexSLPermissions `json:"permissions,omitempty"`
}

type codexSLAgent struct {
	State string `json:"state"`
}

type codexSLModel struct {
	DisplayName            string `json:"display_name"`
	ID                     string `json:"id,omitempty"`
	Provider               string `json:"provider"`
	ReasoningLevel         string `json:"reasoning_level,omitempty"`
	ServiceTier            string `json:"service_tier,omitempty"`
	ServiceTierDisplayName string `json:"service_tier_display_name,omitempty"`
}

type codexSLWorkspace struct {
	CWD string `json:"cwd"`
}

type codexSLUsage struct {
	Context codexSLContext     `json:"context"`
	Total   *codexSLTokenUsage `json:"total,omitempty"`
}

type codexSLContext struct {
	ContextWindowSize *int64   `json:"context_window_size,omitempty"`
	UsedTokens        *int64   `json:"used_tokens,omitempty"`
	UsedPercentage    *float64 `json:"used_percentage,omitempty"`
}

type codexSLTokenUsage struct {
	TotalInputTokens      int64 `json:"total_input_tokens"`
	CacheReadInputTokens  int64 `json:"cache_read_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OtherInputTokens      int64 `json:"other_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
}

type codexSLApproval struct {
	Policy   string `json:"policy"`
	Reviewer string `json:"reviewer"`
}

type codexSLPermissions struct {
	DisplayName string `json:"display_name"`
}

type codexStatusLineConfig struct {
	StateDir    string
	SessionID   string
	RunToken    string
	Mode        string // "local" or "magpie"
	Connection  string // "", "caller", "api"
	WorkspaceID string
	ProfileID   string
	CodexHome   string
	MagpieURL   string
	HomeDir     string
	NoColor     bool
}

type codexThreadViewState struct {
	modelKey       string
	contextPending bool
	preSwitchWin   int64
	preSwitchUsed  int64
	preSwitchPct   float64
	hasPrePct      bool
}

// codexAccountSwitchGuard watches the bound Profile's auth.json fingerprint
// (never logging or exposing tokens) and prevents showing an old login's
// official quota after an account change until the running Codex App Server
// confirms the new login and matching quota.
type codexAccountSwitchGuard struct {
	mu               sync.Mutex
	codexHome        string
	sessionID        string
	runToken         string
	initialAuthHash  string
	currentAuthHash  string
	lastAuthSize     int64
	lastAuthMtimeNs  int64
	switchPending    bool
	confirmedAccount string
	confirmedQuota   *accountQuota
	checking         bool
	lastCheckAt      time.Time
	now              func() time.Time
	probeServer      func(ctx context.Context, sessionID, runToken string) (string, *accountQuota, bool)
}

func newCodexAccountSwitchGuard(codexHome, sessionID, runToken string) *codexAccountSwitchGuard {
	g := &codexAccountSwitchGuard{
		codexHome:   codexHome,
		sessionID:   sessionID,
		runToken:    runToken,
		now:         time.Now,
		probeServer: probeOwnedCodexServerAccountAndQuota,
	}
	if h := readCodexAuthFingerprint(codexHome); h != "" {
		g.initialAuthHash = h
		g.currentAuthHash = h
	}
	return g
}

func (g *codexAccountSwitchGuard) Check() (pending bool, confirmedQuota *accountQuota) {
	if g == nil {
		return false, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.codexHome != "" {
		authPath := filepath.Join(g.codexHome, "auth.json")
		if info, err := os.Stat(authPath); err == nil {
			mtimeNs := info.ModTime().UnixNano()
			if info.Size() != g.lastAuthSize || mtimeNs != g.lastAuthMtimeNs || g.currentAuthHash == "" {
				g.lastAuthSize = info.Size()
				g.lastAuthMtimeNs = mtimeNs
				h := readCodexAuthFingerprint(g.codexHome)
				if g.initialAuthHash == "" && h != "" {
					g.initialAuthHash = h
					g.currentAuthHash = h
				} else if h != "" && h != g.currentAuthHash {
					g.currentAuthHash = h
					g.switchPending = true
					g.confirmedQuota = nil
					g.confirmedAccount = ""
				}
			}
		}
	}
	if g.switchPending && !g.checking && g.probeServer != nil && (g.lastCheckAt.IsZero() || g.now().Sub(g.lastCheckAt) >= 2*time.Second) {
		g.checking = true
		g.lastCheckAt = g.now()
		targetHash := g.currentAuthHash
		sid, tok := g.sessionID, g.runToken
		probe := g.probeServer
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			acctID, quota, ok := probe(ctx, sid, tok)
			g.mu.Lock()
			defer g.mu.Unlock()
			g.checking = false
			if g.currentAuthHash != targetHash {
				return
			}
			if ok && acctID != "" && quota != nil && (quota.AccountID == "" || strings.HasSuffix(acctID, "::"+quota.AccountID) || quota.AccountID == acctID) {
				g.switchPending = false
				g.confirmedAccount = acctID
				g.confirmedQuota = quota
			}
		}()
	}
	return g.switchPending, g.confirmedQuota
}

func (g *codexAccountSwitchGuard) NotifyExternalAccountChange() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.switchPending = true
	g.confirmedQuota = nil
	g.confirmedAccount = ""
}

func (g *codexAccountSwitchGuard) ConfirmAccount(accountID string, quota *accountQuota) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if accountID != "" && quota != nil && (quota.AccountID == "" || strings.HasSuffix(accountID, "::"+quota.AccountID) || quota.AccountID == accountID) {
		g.switchPending = false
		g.confirmedAccount = accountID
		g.confirmedQuota = quota
	}
}

func readCodexAuthFingerprint(codexHome string) string {
	if strings.TrimSpace(codexHome) == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(codexHome, "auth.json"))
	if err != nil || len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func probeOwnedCodexServerAccountAndQuota(ctx context.Context, sessionID, runToken string) (string, *accountQuota, bool) {
	if sessionID == "" || runToken == "" {
		return "", nil, false
	}
	s, err := getSession(sessionID)
	if err != nil || s.RunToken != runToken || !verifyCodexServer(s) {
		return "", nil, false
	}
	rpc, err := connectCodexRPC(ctx, s.CodexServerSocket)
	if err != nil {
		return "", nil, false
	}
	defer rpc.conn.CloseNow()

	var state struct {
		Sessions []struct {
			UserID      string `json:"userId"`
			WorkspaceID string `json:"selectedWorkspaceAccountId"`
			Active      bool   `json:"isActive"`
		} `json:"sessions"`
	}
	if err := rpc.call(ctx, "accountSession/list", map[string]bool{"refreshWorkspaceMetadata": false}, &state); err != nil {
		return "", nil, false
	}
	activeID := ""
	for _, acct := range state.Sessions {
		if acct.Active {
			activeID = acct.UserID + "::" + acct.WorkspaceID
			break
		}
	}
	if activeID == "" {
		return "", nil, false
	}
	var quota accountQuota
	if err := rpc.call(ctx, "account/rateLimits/read", map[string]bool{"excludeResetCreditDetails": true}, &quota); err != nil {
		return activeID, nil, false
	}
	return activeID, &quota, true
}

type codexStatusLineProvider struct {
	cfg     codexStatusLineConfig
	magpie  *codexMagpieTracker
	rollout *codexRolloutCacheReader
	cache   *codexTurnCacheTracker
	account *codexAccountSwitchGuard

	mu           sync.Mutex
	threads      map[string]*codexThreadViewState
	lastTxt      string
	lastSnapKey  string
	lastSnapTime time.Time
	snapCh       chan codexStatusSnapshot
}

func newCodexStatusLineProvider(cfg codexStatusLineConfig) *codexStatusLineProvider {
	if cfg.HomeDir == "" {
		cfg.HomeDir, _ = os.UserHomeDir()
	}
	var magpie *codexMagpieTracker
	if cfg.Mode == "magpie" && cfg.MagpieURL != "" {
		magpie = newCodexMagpieTracker(cfg.MagpieURL)
	}
	p := &codexStatusLineProvider{
		cfg:     cfg,
		magpie:  magpie,
		rollout: newCodexRolloutCacheReader(cfg.CodexHome),
		cache:   newCodexTurnCacheTracker(),
		account: newCodexAccountSwitchGuard(cfg.CodexHome, cfg.SessionID, cfg.RunToken),
		threads: map[string]*codexThreadViewState{},
	}
	if cfg.StateDir != "" && cfg.SessionID != "" && cfg.RunToken != "" {
		p.snapCh = make(chan codexStatusSnapshot, 1)
		go func(stateDir string, ch <-chan codexStatusSnapshot) {
			for snap := range ch {
				_ = writeCodexStatusSnapshot(stateDir, snap)
			}
		}(cfg.StateDir, p.snapCh)
	}
	return p
}

func codexStatusLineCommand(args []string) error {
	fs := flag.NewFlagSet("_codex-statusline", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var cfg codexStatusLineConfig
	fs.StringVar(&cfg.StateDir, "state-dir", "", "Harbor state directory")
	fs.StringVar(&cfg.SessionID, "session", "", "Harbor session ID")
	fs.StringVar(&cfg.RunToken, "run-token", "", "Harbor run token")
	fs.StringVar(&cfg.Mode, "mode", "local", "session connection mode")
	fs.StringVar(&cfg.Connection, "connection", "", "Codex connection form")
	fs.StringVar(&cfg.WorkspaceID, "workspace-id", "", "Profile workspace ID")
	fs.StringVar(&cfg.ProfileID, "profile-id", "", "Profile ID")
	fs.StringVar(&cfg.CodexHome, "codex-home", "", "bound Profile CODEX_HOME")
	fs.StringVar(&cfg.MagpieURL, "magpie-url", "", "bound Magpie gateway URL")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New("usage: _codex-statusline --session ID --run-token TOKEN --mode local|magpie [--connection caller|api] [--workspace-id ID] [--profile-id ID] [--codex-home PATH] [--magpie-url URL]")
	}
	if cfg.CodexHome == "" {
		cfg.CodexHome = os.Getenv("CODEX_HOME")
	}
	if cfg.StateDir == "" {
		if root, rootErr := bridgeHome(); rootErr == nil && root != "" {
			if ensureHome(root) == nil {
				cfg.StateDir = root
			}
		}
	}
	_, noColorSet := os.LookupEnv("NO_COLOR")
	cfg.NoColor = noColorSet || strings.EqualFold(os.Getenv("TERM"), "dumb")

	provider := newCodexStatusLineProvider(cfg)
	return provider.serve(os.Stdin, os.Stdout)
}

var harborStatusLineToolDef = map[string]any{
	"name":        codexStatusLineToolName,
	"title":       "Harbor status line",
	"description": "Displays the current Codex session model, directory, title, context usage, last-turn cache rate, and confirmed billing quota or balance.",
	"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": false},
	"_meta": map[string]any{
		"openai/ui": map[string]any{
			"entrypoints": []any{
				map[string]any{
					"type":        "statusline",
					"resourceUri": codexStatusLineResourceURI,
				},
			},
		},
	},
}

func (p *codexStatusLineProvider) serve(in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		line := sc.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": nil}
		if err := json.Unmarshal(line, &req); err != nil {
			reply["error"] = map[string]any{"code": -32700, "message": "Parse error"}
		} else if len(req.ID) == 0 || string(req.ID) == "null" {
			continue // JSON-RPC notification
		} else {
			reply["id"] = req.ID
			if res, ok := p.respond(req.Method, req.Params); ok {
				reply["result"] = res
			} else {
				reply["error"] = map[string]any{"code": -32601, "message": "Method not found"}
			}
		}
		if err := enc.Encode(reply); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (p *codexStatusLineProvider) respond(method string, params json.RawMessage) (any, bool) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
			"serverInfo":      map[string]any{"name": codexStatusLineServerName, "version": version},
		}, true
	case "ping":
		return map[string]any{}, true
	case "tools/list":
		return map[string]any{"tools": []any{harborStatusLineToolDef}}, true
	case "tools/call":
		var call struct {
			Meta map[string]json.RawMessage `json:"_meta"`
		}
		_ = json.Unmarshal(params, &call)
		state := parseStatusLineState(call.Meta)
		_, plain := p.render(context.Background(), state)
		if plain == "" {
			p.mu.Lock()
			plain = p.lastTxt
			p.mu.Unlock()
		}
		if plain == "" {
			plain = "Status line state unavailable."
		}
		return map[string]any{
			"content": []any{map[string]any{"type": "text", "text": plain}},
		}, true
	case "resources/list":
		return map[string]any{
			"resources": []any{
				map[string]any{
					"name":     "footer",
					"uri":      codexStatusLineResourceURI,
					"mimeType": "application/json",
				},
			},
		}, true
	case "resources/templates/list":
		return map[string]any{"resourceTemplates": []any{}}, true
	case "resources/read":
		var read struct {
			URI  string                     `json:"uri"`
			Meta map[string]json.RawMessage `json:"_meta"`
		}
		_ = json.Unmarshal(params, &read)
		state := parseStatusLineState(read.Meta)
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		tree, plain := p.render(ctx, state)
		cancel()
		p.mu.Lock()
		p.lastTxt = plain
		p.mu.Unlock()
		encoded, _ := json.Marshal(tree)
		return map[string]any{
			"contents": []any{
				map[string]any{
					"uri":      codexStatusLineResourceURI,
					"mimeType": "application/json",
					"text":     string(encoded),
				},
			},
		}, true
	}
	return nil, false
}

func parseStatusLineState(meta map[string]json.RawMessage) codexStatusLineState {
	var state codexStatusLineState
	if raw, ok := meta[codexStatusLineMetaKey]; ok && len(raw) > 0 {
		_ = json.Unmarshal(raw, &state)
	}
	return state
}

type slSegment struct {
	node  any
	plain string
}

func (p *codexStatusLineProvider) render(ctx context.Context, state codexStatusLineState) (any, string) {
	threadID := strings.TrimSpace(state.Thread.ID)
	modelID := effectiveModelID(state.Thread.Model)
	modelKey := strings.ToLower(strings.TrimSpace(state.Thread.Model.Provider)) + "|" + strings.ToLower(modelID)

	// Track per-thread selection transitions for context/cache/billing attribution.
	ctxKnown, ctxPct := p.resolveContext(threadID, modelKey, state.Thread.Usage.Context)

	// Notify trackers of current thread/model.
	p.cache.OnModelChanged(threadID, modelID)
	if p.magpie != nil && p.usesMagpieBilling(state.Thread.Model) {
		p.magpie.OnSelection(threadID, modelID)
	}

	// Build native items in Codex's configured order.
	items := state.Config.StatuslineItems
	if len(items) == 0 {
		items = []string{"model-with-reasoning", "current-dir", "thread-title"}
	}

	fastActive := isCodexFastMode(state.Thread.Model)
	fastRendered := false
	modelInsertedIdx := -1
	var segments []slSegment

	for _, id := range items {
		switch id {
		case "model-with-reasoning":
			txt := formatModelWithReasoning(state.Thread.Model)
			if txt != "" {
				modelInsertedIdx = len(segments)
				segments = append(segments, slSegment{node: p.textNode(txt, "status-model"), plain: txt})
			}
		case "model":
			txt := formatModelName(state.Thread.Model)
			if txt != "" {
				modelInsertedIdx = len(segments)
				segments = append(segments, slSegment{node: p.textNode(txt, "status-model"), plain: txt})
			}
		case "reasoning":
			if lvl := strings.TrimSpace(state.Thread.Model.ReasoningLevel); lvl != "" {
				if modelInsertedIdx < 0 {
					modelInsertedIdx = len(segments)
				}
				segments = append(segments, slSegment{node: p.textNode(lvl, "status-model"), plain: lvl})
			}
		case "fast-mode":
			if fastActive && !fastRendered {
				fastRendered = true
				segments = append(segments, slSegment{node: p.textNode("Fast", "status-model"), plain: "Fast"})
			}
		case "current-dir":
			if dir := formatStatusLineDir(state.Thread.Workspace.CWD, p.cfg.HomeDir); dir != "" {
				segments = append(segments, slSegment{node: p.textNode(dir, "status-path"), plain: dir})
			}
		case "project-name":
			if base := filepath.Base(strings.TrimSpace(state.Thread.Workspace.CWD)); base != "" && base != "." && base != "/" {
				segments = append(segments, slSegment{node: p.textNode(base, "status-path"), plain: base})
			}
		case "thread-title", "thread-name":
			if state.Thread.Name != nil {
				if title := sanitizeSnapshotString(*state.Thread.Name, 80); title != "" {
					segments = append(segments, slSegment{node: p.textNode(title, "status-thread"), plain: title})
				}
			}
		case "run-state":
			if st := strings.TrimSpace(state.Thread.Agent.State); st != "" {
				segments = append(segments, slSegment{node: p.textNode(st, "status-state"), plain: st})
			}
		case "permissions":
			if state.Thread.Permissions != nil {
				if perm := strings.TrimSpace(state.Thread.Permissions.DisplayName); perm != "" {
					segments = append(segments, slSegment{node: p.textNode(perm, "status-mode"), plain: perm})
				}
			}
		case "approval-mode":
			if state.Thread.Approval != nil {
				if pol := strings.TrimSpace(state.Thread.Approval.Policy); pol != "" {
					segments = append(segments, slSegment{node: p.textNode(pol, "status-mode"), plain: pol})
				}
			}
		case "codex-version":
			if ver := strings.TrimSpace(state.App.CLIVersion); ver != "" {
				segments = append(segments, slSegment{node: p.textNode(ver, "status-metadata"), plain: ver})
			}
		case "thread-id":
			if threadID != "" {
				segments = append(segments, slSegment{node: p.textNode(threadID, "status-metadata"), plain: threadID})
			}
		case "profile":
			if prof := strings.TrimSpace(state.Config.Profile); prof != "" {
				segments = append(segments, slSegment{node: p.textNode(prof, "status-metadata"), plain: prof})
			}
		case "provider":
			if prov := strings.TrimSpace(state.Thread.Model.Provider); prov != "" {
				segments = append(segments, slSegment{node: p.textNode(prov, "status-metadata"), plain: prov})
			}
		case "workspace-headline":
			if state.Account.Workspace != nil {
				if head := strings.TrimSpace(state.Account.Workspace.Headline); head != "" {
					segments = append(segments, slSegment{node: p.textNode(head, "status-metadata"), plain: head})
				}
			}
		// Skip native context/limit items that Harbor renders in its telemetry block.
		case "context-used", "context-remaining", "context-window-size", "used-tokens", "five-hour-limit", "weekly-limit":
		}
	}

	// Ensure Fast appears once right after the model item when active.
	if fastActive && !fastRendered {
		fastSeg := slSegment{node: p.textNode("Fast", "status-model"), plain: "Fast"}
		if modelInsertedIdx >= 0 && modelInsertedIdx < len(segments) {
			insertAt := modelInsertedIdx + 1
			segments = append(segments, slSegment{})
			copy(segments[insertAt+1:], segments[insertAt:])
			segments[insertAt] = fastSeg
		} else {
			segments = append([]slSegment{fastSeg}, segments...)
		}
	}

	// Context segment: "Ctx 42%" or "Ctx —"
	if ctxKnown {
		txt := fmt.Sprintf("Ctx %d%%", ctxPct)
		segments = append(segments, slSegment{node: p.textNode(txt, slColorContext), plain: txt})
	} else {
		segments = append(segments, slSegment{node: p.textNode("Ctx —", "status-metadata"), plain: "Ctx —"})
	}

	// Cache segment: bottom bar shows Overall (session-cumulative) cache hit rate;
	// both Overall and Last-turn are saved into the local 0600 snapshot for Harbor UI.
	overallCache, turnCache := p.resolveDualCache(threadID, modelID, state.Thread.Usage.Total)
	barCache := overallCache
	if !barCache.Known {
		barCache = turnCache
	}
	if barCache.Known {
		txt := fmt.Sprintf("Cache %d%%", barCache.Percent)
		segments = append(segments, slSegment{node: p.textNode(txt, slColorCache), plain: txt})
	} else {
		segments = append(segments, slSegment{node: p.textNode("Cache —", "status-metadata"), plain: "Cache —"})
	}

	// Billing segment: Official 5h/7d OR Magpie Waiting/Provider balance
	billingSeg, billingSnap := p.renderBilling(ctx, threadID, state)
	if billingSeg.plain != "" {
		segments = append(segments, billingSeg)
	}

	p.maybeWriteSnapshot(state, threadID, fastActive, ctxKnown, ctxPct, overallCache, turnCache, billingSnap)

	if len(segments) == 0 {
		return nil, ""
	}

	var children []any
	var plains []string
	for i, seg := range segments {
		if i > 0 {
			children = append(children, p.textNode("·", "status-metadata"))
		}
		children = append(children, seg.node)
		plains = append(plains, seg.plain)
	}
	tree := map[string]any{
		"type":     "row",
		"props":    map[string]any{"gap": 1, "wrap": "wrap"},
		"children": children,
	}
	return tree, strings.Join(plains, " · ")
}

func (p *codexStatusLineProvider) resolveContext(threadID, modelKey string, ctxUsage codexSLContext) (bool, int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	win := int64(0)
	if ctxUsage.ContextWindowSize != nil {
		win = *ctxUsage.ContextWindowSize
	}
	used := int64(0)
	hasUsed := ctxUsage.UsedTokens != nil
	if hasUsed {
		used = *ctxUsage.UsedTokens
	}
	hasPct := ctxUsage.UsedPercentage != nil
	pctRaw := 0.0
	if hasPct {
		pctRaw = *ctxUsage.UsedPercentage
	}

	st, exists := p.threads[threadID]
	if !exists {
		st = &codexThreadViewState{modelKey: modelKey}
		p.threads[threadID] = st
	} else if st.modelKey != modelKey {
		// Model switched on this thread: require fresh confirmation of window/usage.
		st.modelKey = modelKey
		st.contextPending = true
		st.preSwitchWin = win
		st.preSwitchUsed = used
		st.preSwitchPct = pctRaw
		st.hasPrePct = hasPct
	}

	if win <= 0 {
		return false, 0
	}
	if !hasPct && !hasUsed {
		return false, 0
	}
	if st.contextPending {
		// Wait until Codex reports a changed window or changed usage for the new model.
		changed := win != st.preSwitchWin || (hasUsed && used != st.preSwitchUsed) || (hasPct && (!st.hasPrePct || pctRaw != st.preSwitchPct))
		if !changed {
			return false, 0
		}
		st.contextPending = false
	}
	if hasPct {
		pct := int(math.Round(pctRaw))
		if pct < 0 {
			pct = 0
		}
		return true, pct
	}
	if hasUsed && used >= 0 {
		pct := int(math.Round(float64(used) * 100.0 / float64(win)))
		if pct < 0 {
			pct = 0
		}
		return true, pct
	}
	return false, 0
}

func (p *codexStatusLineProvider) resolveDualCache(threadID, modelID string, total *codexSLTokenUsage) (overall, lastTurn codexCacheReading) {
	if total != nil && total.TotalInputTokens > 0 && total.CacheReadInputTokens >= 0 && total.CacheReadInputTokens <= total.TotalInputTokens {
		if ov, ok := computeCachePercent(total.TotalInputTokens, total.CacheReadInputTokens); ok {
			overall = ov
		}
	}
	if !overall.Known {
		overall = p.cache.OverallReading(threadID)
	}
	lastTurn = p.cache.Reading(threadID, modelID)

	if p.rollout != nil && (!overall.Known || !lastTurn.Known) {
		dual := p.rollout.ReadDual(threadID, modelID)
		if !overall.Known && dual.Overall.Known {
			overall = dual.Overall
		}
		if !lastTurn.Known && dual.LastTurn.Known {
			lastTurn = dual.LastTurn
		}
	}
	return overall, lastTurn
}

func (p *codexStatusLineProvider) maybeWriteSnapshot(
	state codexStatusLineState,
	threadID string,
	fast bool,
	ctxKnown bool,
	ctxPct int,
	overallCache, turnCache codexCacheReading,
	billing codexStatusBillingSnapshot,
) {
	if p.cfg.StateDir == "" || p.cfg.SessionID == "" || p.cfg.RunToken == "" {
		return
	}
	ws := strings.TrimSpace(p.cfg.WorkspaceID)
	if ws == "" {
		ws = "local"
	}
	// Do not persist state.Thread.Name: Codex 0.172.0 temporarily fills thread.name
	// with a prefix of the user's raw first prompt before title generation completes.
	snap := codexStatusSnapshot{
		SchemaVersion: codexStatusSnapshotSchemaVersion,
		WorkspaceID:   ws,
		SessionID:     p.cfg.SessionID,
		RunToken:      p.cfg.RunToken,
		UpdatedAt:     time.Now().UTC(),
		ThreadID:      sanitizeSnapshotToken(threadID, 256),
		AgentState:    sanitizeSnapshotToken(state.Thread.Agent.State, 40),
		Model: &codexStatusModelSnapshot{
			ID:             sanitizeSnapshotString(state.Thread.Model.ID, 160),
			DisplayName:    sanitizeSnapshotString(state.Thread.Model.DisplayName, 160),
			Provider:       sanitizeSnapshotToken(state.Thread.Model.Provider, 80),
			ReasoningLevel: sanitizeSnapshotToken(state.Thread.Model.ReasoningLevel, 32),
			ServiceTier:    sanitizeSnapshotToken(state.Thread.Model.ServiceTier, 32),
			Fast:           fast,
		},
		Cache: codexStatusCacheSnapshot{
			OverallAvailable: overallCache.Known,
			OverallPercent:   overallCache.Percent,
			TurnAvailable:    turnCache.Known,
			TurnPercent:      turnCache.Percent,
		},
		Billing: billing,
	}
	if ctxKnown || (state.Thread.Usage.Context.ContextWindowSize != nil && *state.Thread.Usage.Context.ContextWindowSize > 0) {
		ctxSnap := &codexStatusContextSnapshot{}
		if ctxKnown {
			v := ctxPct
			ctxSnap.UsedPercentage = &v
		}
		if state.Thread.Usage.Context.UsedTokens != nil && *state.Thread.Usage.Context.UsedTokens >= 0 {
			u := *state.Thread.Usage.Context.UsedTokens
			ctxSnap.UsedTokens = &u
		}
		if state.Thread.Usage.Context.ContextWindowSize != nil && *state.Thread.Usage.Context.ContextWindowSize > 0 {
			ctxSnap.ContextWindowSize = *state.Thread.Usage.Context.ContextWindowSize
		}
		snap.Context = ctxSnap
	}

	keyBytes, _ := json.Marshal(struct {
		ThreadID string
		State    string
		Model    *codexStatusModelSnapshot
		Ctx      *codexStatusContextSnapshot
		Cache    codexStatusCacheSnapshot
		Billing  codexStatusBillingSnapshot
	}{snap.ThreadID, snap.AgentState, snap.Model, snap.Context, snap.Cache, snap.Billing})
	key := string(keyBytes)

	p.mu.Lock()
	now := time.Now()
	unchanged := key == p.lastSnapKey && !p.lastSnapTime.IsZero() && now.Sub(p.lastSnapTime) < 3*time.Second
	if !unchanged {
		p.lastSnapKey = key
		p.lastSnapTime = now
	}
	p.mu.Unlock()
	if unchanged {
		return
	}
	if p.snapCh != nil {
		select {
		case p.snapCh <- snap:
		default:
			// Replace queued snapshot with newest state so resources/read never blocks on disk fsync.
			select {
			case <-p.snapCh:
			default:
			}
			select {
			case p.snapCh <- snap:
			default:
			}
		}
		return
	}
	_ = writeCodexStatusSnapshot(p.cfg.StateDir, snap)
}

func (p *codexStatusLineProvider) usesMagpieBilling(model codexSLModel) bool {
	if p.cfg.Mode != "magpie" {
		return false
	}
	if p.cfg.Connection == "caller" {
		// Caller-only joined session: bare model IDs (no '/') go to official Codex login;
		// provider/model and group/... route through Magpie providers.
		id := effectiveModelID(model)
		return strings.Contains(id, "/")
	}
	// Independent API-only or legacy Magpie session always routes through Magpie.
	return true
}

func (p *codexStatusLineProvider) renderBilling(ctx context.Context, threadID string, state codexStatusLineState) (slSegment, codexStatusBillingSnapshot) {
	if p.usesMagpieBilling(state.Thread.Model) {
		return p.renderMagpieBilling(ctx, threadID, effectiveModelID(state.Thread.Model))
	}
	return p.renderOfficialBilling(state)
}

func (p *codexStatusLineProvider) renderOfficialBilling(state codexStatusLineState) (slSegment, codexStatusBillingSnapshot) {
	pendingSwitch, confirmedQuota := p.account.Check()
	if pendingSwitch {
		return p.buildOfficialQuotaSegment(nil, nil), codexStatusBillingSnapshot{Kind: "official"}
	}
	q5, q7 := extractCodexRateLimits(state.Account.RateLimits)
	if q5 == nil && q7 == nil && confirmedQuota != nil {
		q5, q7 = extractAccountQuotaWindows(*confirmedQuota)
	}
	return p.buildOfficialQuotaSegment(q5, q7), codexStatusBillingSnapshot{Kind: "official", Rem5h: q5, Rem7d: q7}
}

func (p *codexStatusLineProvider) buildOfficialQuotaSegment(rem5h, rem7d *float64) slSegment {
	parts := []any{p.textNode("Codex 5h", slColorBilling)}
	plainParts := []string{"Codex 5h"}

	if rem5h != nil {
		txt := fmt.Sprintf("%d%%", roundQuotaPercent(*rem5h))
		parts = append(parts, p.textNode(txt, quotaLevelColor(*rem5h)))
		plainParts = append(plainParts, txt)
	} else {
		parts = append(parts, p.textNode("—", "status-metadata"))
		plainParts = append(plainParts, "—")
	}

	parts = append(parts, p.textNode("/ 7d", slColorBilling))
	plainParts = append(plainParts, "/ 7d")

	if rem7d != nil {
		txt := fmt.Sprintf("%d%%", roundQuotaPercent(*rem7d))
		parts = append(parts, p.textNode(txt, quotaLevelColor(*rem7d)))
		plainParts = append(plainParts, txt)
	} else {
		parts = append(parts, p.textNode("—", "status-metadata"))
		plainParts = append(plainParts, "—")
	}

	parts = append(parts, p.textNode("left", slColorBilling))
	plainParts = append(plainParts, "left")

	return slSegment{
		node: map[string]any{
			"type":     "row",
			"props":    map[string]any{"gap": 1, "wrap": "nowrap"},
			"children": parts,
		},
		plain: strings.Join(plainParts, " "),
	}
}

func (p *codexStatusLineProvider) renderMagpieBilling(ctx context.Context, threadID, modelID string) (slSegment, codexStatusBillingSnapshot) {
	if p.magpie == nil {
		return slSegment{node: p.textNode("Waiting for route", "status-metadata"), plain: "Waiting for route"}, codexStatusBillingSnapshot{Kind: "waiting"}
	}
	view := p.magpie.Poll(ctx, threadID, modelID)
	if view.Waiting || view.ProviderLabel == "" {
		return slSegment{node: p.textNode("Waiting for route", "status-metadata"), plain: "Waiting for route"}, codexStatusBillingSnapshot{Kind: "waiting"}
	}
	provClean := sanitizeSnapshotString(view.ProviderLabel, 80)
	if view.BalanceText != "" {
		balClean := sanitizeSnapshotString(view.BalanceText, 64)
		plain := view.ProviderLabel + " " + view.BalanceText + " balance"
		return slSegment{
			node: map[string]any{
				"type":  "row",
				"props": map[string]any{"gap": 1, "wrap": "nowrap"},
				"children": []any{
					p.textNode(view.ProviderLabel, "status-thread"),
					p.textNode(view.BalanceText+" balance", slColorBilling),
				},
			},
			plain: plain,
		}, codexStatusBillingSnapshot{Kind: "magpie_balance", ProviderLabel: provClean, BalanceText: balClean}
	}
	if view.Quota5h != nil || view.Quota7d != nil {
		return p.buildProviderQuotaSegment(view.ProviderLabel, view.Quota5h, view.Quota7d),
			codexStatusBillingSnapshot{Kind: "magpie_quota", ProviderLabel: provClean, Rem5h: view.Quota5h, Rem7d: view.Quota7d, QuotaUpdatedAt: view.QuotaUpdatedAt}
	}
	plain := view.ProviderLabel + " balance —"
	return slSegment{
		node: map[string]any{
			"type":  "row",
			"props": map[string]any{"gap": 1, "wrap": "nowrap"},
			"children": []any{
				p.textNode(view.ProviderLabel, "status-thread"),
				p.textNode("balance —", "status-metadata"),
			},
		},
		plain: plain,
	}, codexStatusBillingSnapshot{Kind: "magpie_unknown", ProviderLabel: provClean}
}

func (p *codexStatusLineProvider) buildProviderQuotaSegment(providerLabel string, rem5h, rem7d *float64) slSegment {
	parts := []any{
		p.textNode(providerLabel, "status-thread"),
		p.textNode("5h", slColorBilling),
	}
	plainParts := []string{providerLabel, "5h"}
	if rem5h != nil {
		txt := fmt.Sprintf("%d%%", roundQuotaPercent(*rem5h))
		parts = append(parts, p.textNode(txt, quotaLevelColor(*rem5h)))
		plainParts = append(plainParts, txt)
	} else {
		parts = append(parts, p.textNode("—", "status-metadata"))
		plainParts = append(plainParts, "—")
	}
	parts = append(parts, p.textNode("/ 7d", slColorBilling))
	plainParts = append(plainParts, "/ 7d")
	if rem7d != nil {
		txt := fmt.Sprintf("%d%%", roundQuotaPercent(*rem7d))
		parts = append(parts, p.textNode(txt, quotaLevelColor(*rem7d)))
		plainParts = append(plainParts, txt)
	} else {
		parts = append(parts, p.textNode("—", "status-metadata"))
		plainParts = append(plainParts, "—")
	}
	parts = append(parts, p.textNode("left", slColorBilling))
	plainParts = append(plainParts, "left")
	return slSegment{
		node: map[string]any{
			"type":     "row",
			"props":    map[string]any{"gap": 1, "wrap": "nowrap"},
			"children": parts,
		},
		plain: strings.Join(plainParts, " "),
	}
}

func (p *codexStatusLineProvider) textNode(text, color string) map[string]any {
	node := map[string]any{
		"type":     "text",
		"children": []any{text},
	}
	if !p.cfg.NoColor && color != "" {
		node["props"] = map[string]any{"color": color}
	}
	return node
}

func effectiveModelID(m codexSLModel) string {
	if id := strings.TrimSpace(m.ID); id != "" {
		return id
	}
	return strings.TrimSpace(m.DisplayName)
}

func formatModelName(m codexSLModel) string {
	if name := strings.TrimSpace(m.DisplayName); name != "" {
		return name
	}
	return strings.TrimSpace(m.ID)
}

func formatModelWithReasoning(m codexSLModel) string {
	name := formatModelName(m)
	if name == "" {
		return ""
	}
	if lvl := strings.TrimSpace(m.ReasoningLevel); lvl != "" {
		return name + " " + lvl
	}
	return name
}

func isCodexFastMode(m codexSLModel) bool {
	if strings.EqualFold(strings.TrimSpace(m.ServiceTier), "fast") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(m.ServiceTierDisplayName), "fast")
}

func formatStatusLineDir(cwd, homeDir string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	cleaned := filepath.Clean(cwd)
	display := cleaned
	if homeDir != "" {
		cleanHome := filepath.Clean(homeDir)
		if cleaned == cleanHome {
			display = "~"
		} else if strings.HasPrefix(cleaned, cleanHome+string(filepath.Separator)) {
			display = "~" + cleaned[len(cleanHome):]
		}
	}
	if len([]rune(display)) <= 42 {
		return display
	}
	base := filepath.Base(cleaned)
	if base != "" && base != "." && base != "/" {
		return base
	}
	return display
}

func clampQuotaRemaining(raw float64) float64 {
	if math.IsNaN(raw) || math.IsInf(raw, 0) {
		return 0
	}
	if raw < 0 {
		return 0
	}
	if raw > 100 {
		return 100
	}
	return raw
}

func roundQuotaPercent(raw float64) int {
	v := int(math.Round(clampQuotaRemaining(raw)))
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// Thresholds are evaluated on the valid raw remaining percentage BEFORE rounding:
// >=70% green, 30%–<70% amber, <30% red.
func quotaLevelColor(rawRemaining float64) string {
	rem := clampQuotaRemaining(rawRemaining)
	switch {
	case rem >= 70.0:
		return slColorHealthy
	case rem >= 30.0:
		return slColorWarning
	default:
		return slColorCritical
	}
}

func extractCodexRateLimits(limits []codexSLRateLimit) (rem5h, rem7d *float64) {
	if len(limits) == 0 {
		return nil, nil
	}
	// Prefer the primary Codex/default limit snapshot when multiple are present.
	selected := limits[0]
	for _, item := range limits {
		id := strings.ToLower(strings.TrimSpace(item.LimitID))
		if id == "codex" || id == "default" || id == "primary" {
			selected = item
			break
		}
	}
	assign := func(w *codexSLRateWindow, isPrimary bool) {
		if w == nil {
			return
		}
		rem := clampQuotaRemaining(100.0 - w.UsedPercent)
		if w.WindowMinutes != nil {
			switch *w.WindowMinutes {
			case 300:
				v := rem
				rem5h = &v
				return
			case 10080:
				v := rem
				rem7d = &v
				return
			}
		}
		if isPrimary && rem5h == nil {
			v := rem
			rem5h = &v
		} else if !isPrimary && rem7d == nil {
			v := rem
			rem7d = &v
		}
	}
	assign(selected.PrimaryLimit, true)
	assign(selected.SecondaryLimit, false)
	return rem5h, rem7d
}

func extractAccountQuotaWindows(q accountQuota) (rem5h, rem7d *float64) {
	assign := func(w *accountWindow, isPrimary bool) {
		if w == nil {
			return
		}
		rem := clampQuotaRemaining(100.0 - w.UsedPercent)
		switch w.Minutes {
		case 300:
			v := rem
			rem5h = &v
			return
		case 10080:
			v := rem
			rem7d = &v
			return
		}
		if isPrimary && rem5h == nil {
			v := rem
			rem5h = &v
		} else if !isPrimary && rem7d == nil {
			v := rem
			rem7d = &v
		}
	}
	assign(q.RateLimits.Primary, true)
	assign(q.RateLimits.Secondary, false)
	return rem5h, rem7d
}
