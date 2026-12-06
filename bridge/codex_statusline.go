package main

import (
	"bufio"
	"bytes"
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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	slColorContext  = "#c7b7ea"
	slColorCache    = "#a4cec8"
	slColorBilling  = "#c5ce9a"
	slColorHealthy  = "#abd3a4"
	slColorWarning  = "#e0bc7d"
	slColorCritical = "#eda5a2"
)

// codexStatusLineState matches the Codex 0.174.0 statusline.d.ts payload.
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
	TotalInputTokens      int64  `json:"total_input_tokens"`
	CacheReadInputTokens  int64  `json:"cache_read_input_tokens"`
	CacheWriteInputTokens int64  `json:"cache_write_input_tokens"`
	OtherInputTokens      int64  `json:"other_input_tokens"`
	OutputTokens          *int64 `json:"output_tokens,omitempty"`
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
	switchedAt     time.Time
	lastSeenAt     time.Time
	previousSeenAt time.Time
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
	view       atomic.Pointer[accountStatusLineView]
	generation statusLineAccountGeneration

	mu          sync.Mutex
	codexHome   string
	sessionID   string
	runToken    string
	authHash    string
	checking    bool
	lastCheckAt time.Time
	probeServer func(ctx context.Context, sessionID, runToken string) (string, *accountQuota, bool)
}

func (g *codexAccountSwitchGuard) refresh(generation uint64) {
	hash, accountID := readCodexAuthFingerprint(g.codexHome)
	g.mu.Lock()
	defer g.mu.Unlock()

	view := g.view.Load()
	if view == nil {
		g.authHash = hash
		view = &accountStatusLineView{generation: generation, ready: generation == 0}
		g.view.Store(view)
	}
	if view.generation != generation || (hash != g.authHash && (g.authHash != "" || !view.ready)) {
		view = &accountStatusLineView{generation: generation}
		g.view.Store(view)
		g.lastCheckAt = time.Time{}
	}
	g.authHash = hash
	if hash == "" || g.checking || g.probeServer == nil || (view.ready && view.quota == nil) {
		return
	}
	interval := 2 * time.Second
	if view.ready {
		interval = 30 * time.Second
	}
	if time.Since(g.lastCheckAt) < interval {
		return
	}
	g.checking = true
	g.lastCheckAt = time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		active, quota, ok := g.probeServer(ctx, g.sessionID, g.runToken)
		g.mu.Lock()
		defer g.mu.Unlock()
		g.checking = false
		if !ok || quota == nil || hash != g.authHash || g.view.Load() != view {
			return
		}
		if _, workspace, found := strings.Cut(active, "::"); found && workspace != "" &&
			(accountID == "" || accountID == workspace) && (quota.AccountID == "" || quota.AccountID == workspace) {
			g.view.Store(&accountStatusLineView{generation: generation, ready: true, quota: quota})
		}
	}()
}

func readCodexAuthFingerprint(codexHome string) (hash, accountID string) {
	path := filepath.Join(codexHome, "auth.json")
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return "", ""
	}
	// An auth file can be replaced between Lstat and open.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", ""
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return "", ""
	}
	const maxAuthBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxAuthBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxAuthBytes {
		return "", ""
	}
	var auth struct {
		Tokens struct {
			AccountID string `json:"account_id"`
		} `json:"tokens"`
	}
	_ = json.Unmarshal(data, &auth)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), auth.Tokens.AccountID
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
	account *codexAccountSwitchGuard

	threads      map[string]*codexThreadViewState
	rolloutRead  statusLineRead[codexCacheDualReading]
	billingRead  statusLineRead[magpieBillingView]
	accountRead  statusLineRead[struct{}]
	output       codexOutputRate
	lastSnapKey  string
	lastSnapTime time.Time
	snapCh       chan codexStatusSnapshot
	snapDone     chan struct{}
}

type accountStatusLineView struct {
	generation uint64
	ready      bool
	quota      *accountQuota
}

// The serial MCP loop owns the cache. Only the worker touches its in-flight result.
type statusLineRead[T any] struct {
	key        statusLineSelection
	value      T
	done       chan T
	pendingKey statusLineSelection
}

type statusLineSelection struct {
	thread, model string
	switchedAt    time.Time
}

func (r *statusLineRead[T]) poll(key statusLineSelection, read func() T) T {
	select {
	case r.value = <-r.done:
		r.key, r.done = r.pendingKey, nil
	default:
	}
	if r.done == nil {
		done := make(chan T, 1)
		r.done, r.pendingKey = done, key
		go func() { done <- read() }()
	}
	if r.key == key {
		return r.value
	}
	var empty T
	return empty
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
		account: &codexAccountSwitchGuard{
			codexHome: cfg.CodexHome, sessionID: cfg.SessionID, runToken: cfg.RunToken,
			probeServer: probeOwnedCodexServerAccountAndQuota,
		},
		threads: map[string]*codexThreadViewState{},
	}
	if cfg.StateDir != "" && cfg.SessionID != "" && cfg.RunToken != "" {
		p.snapCh = make(chan codexStatusSnapshot, 1)
		p.snapDone = make(chan struct{})
		go func(ch <-chan codexStatusSnapshot, done chan<- struct{}) {
			defer close(done)
			failed := false
			for snap := range ch {
				err := writeCodexStatusSnapshot(cfg.StateDir, snap)
				if err != nil && !failed {
					var pathErr *os.PathError
					var linkErr *os.LinkError
					switch {
					case errors.As(err, &pathErr):
						err = pathErr.Err
					case errors.As(err, &linkErr):
						err = linkErr.Err
					}
					fmt.Fprintln(os.Stderr, "Harbor status line snapshot write failed:", err)
				}
				failed = err != nil
			}
		}(p.snapCh, p.snapDone)
	}
	return p
}

func (p *codexStatusLineProvider) stopSnapshots() {
	if p.snapDone == nil {
		return
	}
	close(p.snapCh)
	p.snapCh = nil
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-p.snapDone:
	case <-timer.C:
		fmt.Fprintln(os.Stderr, "Harbor status line snapshot drain timed out")
	}
	p.snapDone = nil
}

func codexStatusLineCommand(args []string) error {
	fs := flag.NewFlagSet("_codex-statusline", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var cfg codexStatusLineConfig
	fs.StringVar(&cfg.StateDir, "state-dir", "", "Harbor state directory")
	fs.StringVar(&cfg.SessionID, "session", "", "Harbor session ID")
	fs.StringVar(&cfg.RunToken, "run-token", "", "Harbor run token")
	fs.StringVar(&cfg.Mode, "mode", "", "session connection mode")
	fs.StringVar(&cfg.Connection, "connection", "", "Codex connection form")
	fs.StringVar(&cfg.WorkspaceID, "workspace-id", "", "Profile workspace ID")
	fs.StringVar(&cfg.ProfileID, "profile-id", "", "Profile ID")
	fs.StringVar(&cfg.CodexHome, "codex-home", "", "bound Profile CODEX_HOME")
	fs.StringVar(&cfg.MagpieURL, "magpie-url", "", "bound Magpie gateway URL")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("Harbor status line callback arguments: %w", err)
	}
	if fs.NArg() != 0 {
		return errors.New("usage: _codex-statusline --session ID --run-token TOKEN --mode local|magpie --codex-home PATH --state-dir PATH [--connection caller|api] [--workspace-id ID] [--profile-id ID] [--magpie-url URL]")
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	_, noColorSet := os.LookupEnv("NO_COLOR")
	cfg.NoColor = noColorSet || strings.EqualFold(os.Getenv("TERM"), "dumb")

	provider := newCodexStatusLineProvider(cfg)
	if cfg.Mode == "local" || cfg.Connection == "caller" {
		counter, err := openStatusLineAccountGeneration(cfg.StateDir, cfg.WorkspaceID, cfg.SessionID, cfg.RunToken, true)
		if err != nil {
			provider.stopSnapshots()
			return fmt.Errorf("Harbor status line could not open the account counter: %w", err)
		}
		defer unix.Munmap(counter)
		provider.account.generation = counter
	}
	return provider.serve(os.Stdin, os.Stdout)
}

func (cfg codexStatusLineConfig) validate() error {
	if _, err := codexStatusSnapshotPath(cfg.StateDir, cfg.WorkspaceID, cfg.SessionID, cfg.RunToken); err != nil {
		return fmt.Errorf("Harbor status line requires valid --state-dir, --workspace-id, --session and --run-token: %w", err)
	}
	if !filepath.IsAbs(cfg.CodexHome) {
		return errors.New("Harbor status line requires an absolute --codex-home")
	}
	if cfg.Mode != "local" && cfg.Mode != "magpie" {
		return errors.New("Harbor status line requires --mode local or magpie")
	}
	if cfg.Connection != "" && (cfg.Mode != "magpie" || (cfg.Connection != "api" && cfg.Connection != "caller")) {
		return errors.New("Harbor status line --connection api or caller requires --mode magpie")
	}
	if cfg.Mode == "magpie" {
		if _, err := parseGatewayAddress(cfg.MagpieURL); err != nil {
			return fmt.Errorf("Harbor status line --magpie-url: %w", err)
		}
	}
	return nil
}

var harborStatusLineToolDef = map[string]any{
	"name":        codexStatusLineToolName,
	"title":       "Harbor status line",
	"description": "Displays the current Codex session model, directory, title, context, cache hit rate, active output TPS, and billing.",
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
	defer p.stopSnapshots()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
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
			res, rpcErr := p.respond(req.Method, req.Params)
			if rpcErr != nil {
				reply["error"] = rpcErr
			} else {
				reply["result"] = res
			}
		}
		if err := enc.Encode(reply); err != nil {
			return err
		}
	}
	return sc.Err()
}

type statusLineRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (p *codexStatusLineProvider) respond(method string, params json.RawMessage) (any, *statusLineRPCError) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}},
			"serverInfo":      map[string]any{"name": codexStatusLineServerName, "version": version},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": []any{harborStatusLineToolDef}}, nil
	case "tools/call":
		var call struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(params, &call) != nil || call.Name != codexStatusLineToolName {
			return nil, &statusLineRPCError{-32602, "expected Harbor statusline tool"}
		}
		return map[string]any{
			"content": []any{map[string]any{"type": "text", "text": "Read " + codexStatusLineResourceURI}},
		}, nil
	case "resources/list":
		return map[string]any{
			"resources": []any{
				map[string]any{
					"name":     "footer",
					"uri":      codexStatusLineResourceURI,
					"mimeType": "application/json",
				},
			},
		}, nil
	case "resources/templates/list":
		return map[string]any{"resourceTemplates": []any{}}, nil
	case "resources/read":
		var read struct {
			URI  string                     `json:"uri"`
			Meta map[string]json.RawMessage `json:"_meta"`
		}
		invalid := func(reason string) (any, *statusLineRPCError) {
			return nil, &statusLineRPCError{-32602, "invalid Harbor resources/read parameters: " + reason}
		}
		if json.Unmarshal(params, &read) != nil || read.URI != codexStatusLineResourceURI {
			return invalid("expected " + codexStatusLineResourceURI)
		}
		state, err := decodeCodexStatusLineState(read.Meta[codexStatusLineMetaKey])
		if err != nil {
			return invalid(err.Error())
		}
		if state.App.CLIVersion == "" {
			return invalid("missing app.cli_version")
		}
		if err := requireStatusLineVersion("rendering client", state.App.CLIVersion); err != nil {
			return invalid(err.Error())
		}
		if !validCodexID(state.Thread.ID) {
			return invalid("invalid thread.id")
		}
		encoded, err := json.Marshal(p.render(state))
		if err != nil {
			return nil, &statusLineRPCError{-32603, "could not encode Harbor status line"}
		}
		return map[string]any{
			"contents": []any{
				map[string]any{
					"uri":      codexStatusLineResourceURI,
					"mimeType": "application/json",
					"text":     string(encoded),
				},
			},
		}, nil
	}
	return nil, &statusLineRPCError{-32601, "Method not found"}
}

// The typed decode checks value types. Check presence separately because
// encoding/json treats JSON null as a no-op for Go scalars and structs.
func decodeCodexStatusLineState(raw json.RawMessage) (codexStatusLineState, error) {
	var state codexStatusLineState
	if err := json.Unmarshal(raw, &state); err != nil {
		var field *json.UnmarshalTypeError
		if errors.As(err, &field) && field.Field != "" {
			return state, fmt.Errorf("invalid type for %s", field.Field)
		}
		return state, errors.New("missing or invalid " + codexStatusLineMetaKey)
	}

	var shapeErr error
	fields := func(raw json.RawMessage, path, required, optional string) map[string]json.RawMessage {
		if shapeErr != nil {
			return nil
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil || obj == nil {
			shapeErr = fmt.Errorf("%s must be an object", path)
			return nil
		}
		for _, name := range strings.Fields(required) {
			if v := obj[name]; len(v) == 0 || bytes.Equal(v, []byte("null")) {
				shapeErr = fmt.Errorf("missing or null %s.%s", path, name)
				return nil
			}
		}
		for _, name := range strings.Fields(optional) {
			if bytes.Equal(obj[name], []byte("null")) {
				shapeErr = fmt.Errorf("null %s.%s", path, name)
				return nil
			}
		}
		return obj
	}
	requireNullable := func(obj map[string]json.RawMessage, path, names string) {
		for _, name := range strings.Fields(names) {
			if shapeErr == nil && obj[name] == nil {
				shapeErr = fmt.Errorf("missing %s.%s", path, name)
			}
		}
	}
	root := fields(raw, "state", "account app config thread", "")
	account := fields(root["account"], "account", "rate_limits", "workspace")
	fields(root["app"], "app", "cli_version display_mode", "")
	config := fields(root["config"], "config", "statusline_items", "profile")
	thread := fields(root["thread"], "thread", "id agent model workspace usage", "approval permissions")
	fields(thread["agent"], "thread.agent", "state", "")
	fields(thread["model"], "thread.model", "display_name provider", "id reasoning_level service_tier service_tier_display_name")
	fields(thread["workspace"], "thread.workspace", "cwd", "")
	usage := fields(thread["usage"], "thread.usage", "context", "total")
	fields(usage["context"], "thread.usage.context", "", "context_window_size used_tokens used_percentage")
	if usage["total"] != nil {
		fields(usage["total"], "thread.usage.total", "total_input_tokens cache_read_input_tokens cache_write_input_tokens other_input_tokens output_tokens", "")
	}
	if thread["approval"] != nil {
		fields(thread["approval"], "thread.approval", "policy reviewer", "")
	}
	if thread["permissions"] != nil {
		fields(thread["permissions"], "thread.permissions", "display_name", "")
	}
	if account["workspace"] != nil {
		fields(account["workspace"], "account.workspace", "headline", "")
	}
	if shapeErr != nil {
		return state, shapeErr
	}
	if thread["name"] == nil {
		return state, errors.New("missing thread.name")
	}
	var items []*string
	if err := json.Unmarshal(config["statusline_items"], &items); err != nil || slices.Contains(items, nil) {
		return state, errors.New("config.statusline_items must contain only strings")
	}
	var limits []json.RawMessage
	if err := json.Unmarshal(account["rate_limits"], &limits); err != nil {
		return state, errors.New("account.rate_limits must be an array")
	}
	for _, limit := range limits {
		const rowPath = "account.rate_limits[]"
		row := fields(limit, rowPath, "limit_id", "")
		requireNullable(row, rowPath, "limit_name primary_limit secondary_limit")
		for _, name := range []string{"primary_limit", "secondary_limit"} {
			if raw := row[name]; len(raw) != 0 && !bytes.Equal(raw, []byte("null")) {
				path := rowPath + "." + name
				window := fields(raw, path, "used_percent", "")
				requireNullable(window, path, "window_minutes resets_at")
			}
		}
	}
	return state, shapeErr
}

func (p *codexStatusLineProvider) render(state codexStatusLineState) any {
	threadID := strings.TrimSpace(state.Thread.ID)
	modelID := effectiveModelID(state.Thread.Model)
	modelKey := strings.ToLower(strings.TrimSpace(state.Thread.Model.Provider)) + "|" + strings.ToLower(modelID)

	// Track per-thread selection transitions for context/cache/billing attribution.
	ctxKnown, ctxPct := p.resolveContext(threadID, modelKey, state.Thread.Usage.Context)
	selection := statusLineSelection{threadID, modelID, p.threads[threadID].switchedAt}

	// Build native items in Codex's configured order.
	items := state.Config.StatuslineItems

	fastActive := isCodexFastMode(state.Thread.Model)
	fastRendered := false
	modelInsertedIdx := -1
	var segments []any
	seen := map[string]bool{}

	for _, id := range items {
		if id == "thread-name" {
			id = "thread-title"
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		switch id {
		case "model-with-reasoning":
			txt := formatModelWithReasoning(state.Thread.Model)
			if txt != "" {
				modelInsertedIdx = len(segments)
				segments = append(segments, p.textNode(txt, "status-model"))
			}
		case "model":
			txt := formatModelName(state.Thread.Model)
			if txt != "" {
				modelInsertedIdx = len(segments)
				segments = append(segments, p.textNode(txt, "status-model"))
			}
		case "reasoning":
			if lvl := strings.TrimSpace(state.Thread.Model.ReasoningLevel); lvl != "" {
				if modelInsertedIdx < 0 {
					modelInsertedIdx = len(segments)
				}
				segments = append(segments, p.textNode(lvl, "status-model"))
			}
		case "fast-mode":
			if fastActive && !fastRendered {
				fastRendered = true
				segments = append(segments, p.textNode("Fast", "status-model"))
			}
		case "current-dir":
			if dir := formatStatusLineDir(state.Thread.Workspace.CWD, p.cfg.HomeDir); dir != "" {
				segments = append(segments, p.textNode(dir, "status-path"))
			}
		case "project-name":
			if base := filepath.Base(strings.TrimSpace(state.Thread.Workspace.CWD)); base != "" && base != "." && base != "/" {
				segments = append(segments, p.textNode(base, "status-path"))
			}
		case "thread-title":
			if state.Thread.Name != nil {
				if title := sanitizeSnapshotString(*state.Thread.Name, 80); title != "" {
					node := p.textNode(title, "status-thread")
					node["props"].(map[string]any)["maxLines"] = 1
					segments = append(segments, node)
				}
			}
		case "run-state":
			if st := strings.TrimSpace(state.Thread.Agent.State); st != "" {
				segments = append(segments, p.textNode(st, "status-state"))
			}
		case "permissions":
			if state.Thread.Permissions != nil {
				if perm := strings.TrimSpace(state.Thread.Permissions.DisplayName); perm != "" {
					segments = append(segments, p.textNode(perm, "status-mode"))
				}
			}
		case "approval-mode":
			if state.Thread.Approval != nil {
				if pol := strings.TrimSpace(state.Thread.Approval.Policy); pol != "" {
					segments = append(segments, p.textNode(pol, "status-mode"))
				}
			}
		case "codex-version":
			if ver := strings.TrimSpace(state.App.CLIVersion); ver != "" {
				segments = append(segments, p.textNode(ver, "status-metadata"))
			}
		case "thread-id":
			if threadID != "" {
				segments = append(segments, p.textNode(threadID, "status-metadata"))
			}
		case "profile":
			if prof := strings.TrimSpace(state.Config.Profile); prof != "" {
				segments = append(segments, p.textNode(prof, "status-metadata"))
			}
		case "provider":
			if prov := strings.TrimSpace(state.Thread.Model.Provider); prov != "" {
				segments = append(segments, p.textNode(prov, "status-metadata"))
			}
		case "workspace-headline":
			if state.Account.Workspace != nil {
				if head := strings.TrimSpace(state.Account.Workspace.Headline); head != "" {
					segments = append(segments, p.textNode(head, "status-metadata"))
				}
			}
		// Skip native context/limit items that Harbor renders in its telemetry block.
		case "context-used", "context-remaining", "context-window-size", "used-tokens", "five-hour-limit", "weekly-limit":
		}
	}

	// Ensure Fast appears once right after the model item when active.
	if fastActive && !fastRendered && modelInsertedIdx >= 0 {
		fastSeg := p.textNode("Fast", "status-model")
		insertAt := modelInsertedIdx + 1
		segments = append(segments, nil)
		copy(segments[insertAt+1:], segments[insertAt:])
		segments[insertAt] = fastSeg
	}

	// Context segment: "Ctx 42%" or "Ctx —"
	if ctxKnown {
		txt := fmt.Sprintf("Ctx %d%%", ctxPct)
		segments = append(segments, p.textNode(txt, slColorContext))
	} else {
		segments = append(segments, p.textNode("Ctx —", "status-metadata"))
	}

	// Cache segment: bottom bar shows Overall (session-cumulative) cache hit rate;
	// both Overall and Last-turn are saved into the local 0600 snapshot for Harbor UI.
	overallCache, turnCache := p.resolveDualCache(selection, state.Thread.Usage.Total)
	barCache := overallCache
	if !barCache.Known {
		barCache = turnCache
	}
	if barCache.Known {
		txt := fmt.Sprintf("Cache %d%%", barCache.Percent)
		segments = append(segments, p.textNode(txt, slColorCache))
	} else {
		segments = append(segments, p.textNode("Cache —", "status-metadata"))
	}

	if tps := p.output.observe(selection, state.Thread.Agent.State, state.Thread.Usage.Total, time.Now()); tps > 0 {
		segments = append(segments, p.textNode(formatCompactTokenCount(tps)+" TPS", "status-usage"))
	}
	billingSeg, billingSnap := p.renderBilling(selection, state)
	segments = append(segments, billingSeg)

	p.maybeWriteSnapshot(state, threadID, fastActive, ctxKnown, ctxPct, overallCache, turnCache, billingSnap)

	return map[string]any{
		"type":     "row",
		"props":    map[string]any{"gap": 1, "wrap": "wrap", "justify": "start"},
		"children": segments,
	}
}

func (p *codexStatusLineProvider) resolveContext(threadID, modelKey string, ctxUsage codexSLContext) (bool, int) {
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

	now := time.Now()
	st, exists := p.threads[threadID]
	if !exists {
		st = &codexThreadViewState{modelKey: modelKey}
		p.threads[threadID] = st
	} else if st.modelKey != modelKey {
		// Model switched on this thread: require fresh confirmation of window/usage.
		st.modelKey = modelKey
		st.previousSeenAt, st.switchedAt = st.lastSeenAt, now
		st.contextPending = true
		st.preSwitchWin = win
		st.preSwitchUsed = used
		st.preSwitchPct = pctRaw
		st.hasPrePct = hasPct
	}

	st.lastSeenAt = now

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

func (p *codexStatusLineProvider) resolveDualCache(selection statusLineSelection, total *codexSLTokenUsage) (overall, lastTurn codexCacheReading) {
	if total != nil {
		overall, _ = computeCachePercent(total.TotalInputTokens, total.CacheReadInputTokens)
	}
	if p.cfg.CodexHome != "" {
		dual := p.rolloutRead.poll(selection, func() codexCacheDualReading {
			return p.rollout.ReadDual(selection.thread, selection.model)
		})
		if !overall.Known {
			overall = dual.Overall
		}
		lastTurn = dual.LastTurn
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
	if p.snapCh == nil {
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

	now := time.Now()
	if key == p.lastSnapKey && now.Sub(p.lastSnapTime) < 3*time.Second {
		return
	}
	p.lastSnapKey, p.lastSnapTime = key, now
	select {
	case p.snapCh <- snap:
	default:
		// Replace a queued snapshot while the worker writes the previous one.
		select {
		case <-p.snapCh:
		default:
		}
		select {
		case p.snapCh <- snap:
		default:
		}
	}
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

func (p *codexStatusLineProvider) renderBilling(selection statusLineSelection, state codexStatusLineState) (any, codexStatusBillingSnapshot) {
	account := &accountStatusLineView{ready: true}
	var generation uint64
	if p.cfg.CodexHome != "" && (p.cfg.Mode == "local" || p.cfg.Connection == "caller") {
		account = p.account.view.Load()
		generation = p.account.generation.load()
		if generation%2 == 0 {
			p.accountRead.poll(statusLineSelection{}, func() struct{} {
				p.account.refresh(generation)
				return struct{}{}
			})
		}
	}
	if p.usesMagpieBilling(state.Thread.Model) {
		return p.renderMagpieBilling(selection)
	}
	var q5, q7 *float64
	if account != nil && account.ready && account.generation == generation {
		if account.quota != nil {
			q5, q7 = extractAccountQuotaWindows(*account.quota)
		} else {
			q5, q7 = extractCodexRateLimits(state.Account.RateLimits)
		}
	}
	return p.quotaSegment("", q5, q7), codexStatusBillingSnapshot{Kind: "official", Rem5h: q5, Rem7d: q7}
}

func statusLineGroup(parts ...any) any {
	return map[string]any{"type": "row", "props": map[string]any{"gap": 1, "wrap": "nowrap"}, "children": parts}
}

func (p *codexStatusLineProvider) renderMagpieBilling(selection statusLineSelection) (any, codexStatusBillingSnapshot) {
	previousSeenAt := p.threads[selection.thread].previousSeenAt
	view := p.billingRead.poll(selection, func() magpieBillingView {
		p.magpie.selectModel(selection, previousSeenAt)
		p.magpie.refresh(selection.thread, selection.model)
		return p.magpie.Snapshot(selection.thread, selection.model)
	})
	if view.ProviderLabel == "" {
		return p.textNode("Waiting for route", "status-metadata"), codexStatusBillingSnapshot{Kind: "waiting"}
	}
	provClean := sanitizeSnapshotString(view.ProviderLabel, 80)
	if view.BalanceText != "" {
		balClean := sanitizeSnapshotString(view.BalanceText, 64)
		return statusLineGroup(p.textNode(provClean, "status-thread"), p.textNode(balClean+" balance", slColorBilling)), codexStatusBillingSnapshot{Kind: "magpie_balance", ProviderLabel: provClean, BalanceText: balClean}
	}
	if view.Quota5h != nil || view.Quota7d != nil {
		return p.quotaSegment(provClean, view.Quota5h, view.Quota7d),
			codexStatusBillingSnapshot{Kind: "magpie_quota", ProviderLabel: provClean, Rem5h: view.Quota5h, Rem7d: view.Quota7d, QuotaUpdatedAt: view.QuotaUpdatedAt}
	}
	return statusLineGroup(p.textNode(provClean, "status-thread"), p.textNode("balance —", "status-metadata")), codexStatusBillingSnapshot{Kind: "magpie_unknown", ProviderLabel: provClean}
}

func (p *codexStatusLineProvider) quotaSegment(provider string, rem5h, rem7d *float64) any {
	window := func(rem *float64) any {
		if rem == nil {
			return p.textNode("—", "status-metadata")
		}
		return p.textNode(fmt.Sprintf("%d%%", roundQuotaPercent(*rem)), quotaLevelColor(*rem))
	}
	label := p.textNode("Codex 5h", slColorBilling)
	if provider != "" {
		label = p.textNode(provider+" 5h", "status-thread")
	}
	return statusLineGroup(label, window(rem5h), p.textNode("/ 7d", slColorBilling), window(rem7d), p.textNode("left", slColorBilling))
}

func (p *codexStatusLineProvider) textNode(text, color string) map[string]any {
	node := map[string]any{
		"type":     "text",
		"children": []any{sanitizeSnapshotString(text, 160)},
	}
	props := map[string]any{}
	if !p.cfg.NoColor && color != "" {
		props["color"] = color
	}
	node["props"] = props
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
