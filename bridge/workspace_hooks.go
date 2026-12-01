package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	workspaceHooksFileName         = "workspace-hooks.json"
	workspaceHooksLockFileName     = "workspace-hooks.lock"
	workspaceHooksVersion          = 1
	workspaceHookDefaultMinDurSec  = 15
	workspaceHookDefaultTimeoutSec = 10
	workspaceHookMaxTimeoutSec     = 30
	workspaceHookOutputLimit       = 16 << 10
	workspaceHookMaxConcurrent     = 8
)

const (
	workspaceHookEventIdle    = "idle"
	workspaceHookEventBlocked = "blocked"
	workspaceHookEventExited  = "exited"
)

var workspaceHookDispatchSem = make(chan struct{}, workspaceHookMaxConcurrent)

type workspaceHooksConfig struct {
	Version int                  `json:"version"`
	Hooks   []workspaceEventHook `json:"hooks"`
}

type workspaceEventHook struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Enabled            bool     `json:"enabled"`
	Events             []string `json:"events"`
	MinDurationSeconds int      `json:"min_duration_seconds,omitempty"`
	OnlyUnfocused      bool     `json:"only_unfocused,omitempty"`
	Clients            []string `json:"clients,omitempty"`
	Command            string   `json:"command"`
	TimeoutSeconds     int      `json:"timeout_seconds,omitempty"`
}

// workspaceHookEvent is the sanitized metadata payload passed to workspace hooks
// via environment variables and stdin JSON. It never contains conversation
// transcripts, prompts, API keys, or OAuth tokens.
type workspaceHookEvent struct {
	Event       string `json:"event"`
	SessionID   string `json:"session_id"`
	SessionName string `json:"session_name"`
	Client      string `json:"client"`
	Project     string `json:"project"`
	PaneID      string `json:"pane_id"`
	TabID       string `json:"tab_id"`
	DurationMs  int64  `json:"duration_ms"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Timestamp   string `json:"timestamp"`
	DryRun      bool   `json:"dry_run"`
}

type workspaceHookRunResult struct {
	HookID     string        `json:"hook_id"`
	HookName   string        `json:"hook_name"`
	Event      string        `json:"event"`
	Command    string        `json:"command"`
	ExitCode   int           `json:"exit_code"`
	Duration   time.Duration `json:"duration"`
	DurationMs int64         `json:"duration_ms"`
	Stdout     string        `json:"stdout"`
	Stderr     string        `json:"stderr"`
	TimedOut   bool          `json:"timed_out,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// workspaceHookTracker detects meaningful state transitions for a single
// session run and prevents duplicate notifications within the same idle or
// blocked period.
type workspaceHookTracker struct {
	workingSince    time.Time
	wasWorking      bool
	blockedNotified bool
}

func newDefaultWorkspaceEventHook(id, name, command string) workspaceEventHook {
	return workspaceEventHook{
		ID:                 strings.TrimSpace(id),
		Name:               strings.TrimSpace(name),
		Enabled:            true,
		Events:             []string{workspaceHookEventIdle, workspaceHookEventBlocked},
		MinDurationSeconds: workspaceHookDefaultMinDurSec,
		OnlyUnfocused:      true,
		Command:            strings.TrimSpace(command),
		TimeoutSeconds:     workspaceHookDefaultTimeoutSec,
	}
}

func workspaceHooksPath(root string) string {
	return filepath.Join(root, workspaceHooksFileName)
}

func withWorkspaceHooksLock(root string, fn func() error) error {
	if strings.TrimSpace(root) == "" {
		return errors.New("bridge state directory is required")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(root, workspaceHooksLockFileName), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return fn()
}

func isAllowedWorkspaceHookEvent(ev string) bool {
	switch ev {
	case workspaceHookEventIdle, workspaceHookEventBlocked, workspaceHookEventExited:
		return true
	default:
		return false
	}
}

func validWorkspaceHookID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func normalizeWorkspaceHook(h workspaceEventHook) workspaceEventHook {
	h.ID = strings.TrimSpace(h.ID)
	h.Name = strings.TrimSpace(h.Name)
	h.Command = strings.TrimSpace(h.Command)
	if len(h.Events) > 0 {
		events := make([]string, 0, len(h.Events))
		for _, raw := range h.Events {
			ev := strings.ToLower(strings.TrimSpace(raw))
			if !slices.Contains(events, ev) {
				events = append(events, ev)
			}
		}
		h.Events = events
	}
	if len(h.Clients) > 0 {
		clients := make([]string, 0, len(h.Clients))
		for _, raw := range h.Clients {
			c := strings.ToLower(strings.TrimSpace(raw))
			if !slices.Contains(clients, c) {
				clients = append(clients, c)
			}
		}
		h.Clients = clients
	}
	return h
}

func validateWorkspaceHook(h workspaceEventHook) error {
	id := strings.TrimSpace(h.ID)
	if !validWorkspaceHookID(id) {
		return fmt.Errorf("invalid workspace hook id %q: use 1-128 characters from [a-zA-Z0-9._-]", h.ID)
	}
	if strings.TrimSpace(h.Name) == "" {
		return fmt.Errorf("workspace hook %q requires a name", id)
	}
	if strings.TrimSpace(h.Command) == "" {
		return fmt.Errorf("workspace hook %q requires a command", id)
	}
	if len(h.Events) == 0 {
		return fmt.Errorf("workspace hook %q requires at least one event", id)
	}
	for _, raw := range h.Events {
		ev := strings.ToLower(strings.TrimSpace(raw))
		if !isAllowedWorkspaceHookEvent(ev) {
			return fmt.Errorf("workspace hook %q has unsupported event %q", id, raw)
		}
	}
	for _, raw := range h.Clients {
		if strings.TrimSpace(raw) == "" {
			return fmt.Errorf("workspace hook %q has an empty client filter entry", id)
		}
	}
	if h.MinDurationSeconds < 0 {
		return fmt.Errorf("workspace hook %q min_duration_seconds must be >= 0", id)
	}
	if h.TimeoutSeconds < 0 || h.TimeoutSeconds > workspaceHookMaxTimeoutSec {
		return fmt.Errorf("workspace hook %q timeout_seconds must be between 0 (default %d) and %d", id, workspaceHookDefaultTimeoutSec, workspaceHookMaxTimeoutSec)
	}
	return nil
}

func readWorkspaceHooks(root string) (workspaceHooksConfig, error) {
	empty := workspaceHooksConfig{Version: workspaceHooksVersion, Hooks: []workspaceEventHook{}}
	if strings.TrimSpace(root) == "" {
		return empty, errors.New("bridge state directory is required")
	}
	data, err := os.ReadFile(workspaceHooksPath(root))
	if os.IsNotExist(err) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return empty, nil
	}
	var cfg workspaceHooksConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return empty, fmt.Errorf("invalid %s: %w", workspaceHooksFileName, err)
	}
	if cfg.Version == 0 {
		cfg.Version = workspaceHooksVersion
	}
	if cfg.Version != workspaceHooksVersion {
		return empty, fmt.Errorf("unsupported %s version %d", workspaceHooksFileName, cfg.Version)
	}
	if cfg.Hooks == nil {
		cfg.Hooks = []workspaceEventHook{}
	}
	seen := make(map[string]struct{}, len(cfg.Hooks))
	for i := range cfg.Hooks {
		if err := validateWorkspaceHook(cfg.Hooks[i]); err != nil {
			return empty, err
		}
		cfg.Hooks[i] = normalizeWorkspaceHook(cfg.Hooks[i])
		if _, dup := seen[cfg.Hooks[i].ID]; dup {
			return empty, fmt.Errorf("duplicate workspace hook id %q", cfg.Hooks[i].ID)
		}
		seen[cfg.Hooks[i].ID] = struct{}{}
	}
	return cfg, nil
}

func writeWorkspaceHooks(root string, cfg workspaceHooksConfig) error {
	if strings.TrimSpace(root) == "" {
		return errors.New("bridge state directory is required")
	}
	if cfg.Version == 0 {
		cfg.Version = workspaceHooksVersion
	}
	if cfg.Version != workspaceHooksVersion {
		return fmt.Errorf("unsupported %s version %d", workspaceHooksFileName, cfg.Version)
	}
	normalized := workspaceHooksConfig{
		Version: cfg.Version,
		Hooks:   make([]workspaceEventHook, 0, len(cfg.Hooks)),
	}
	seen := make(map[string]struct{}, len(cfg.Hooks))
	for _, h := range cfg.Hooks {
		if err := validateWorkspaceHook(h); err != nil {
			return err
		}
		nh := normalizeWorkspaceHook(h)
		if _, dup := seen[nh.ID]; dup {
			return fmt.Errorf("duplicate workspace hook id %q", nh.ID)
		}
		seen[nh.ID] = struct{}{}
		normalized.Hooks = append(normalized.Hooks, nh)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writePrivate(workspaceHooksPath(root), data)
}

// hasEnabledWorkspaceHooks performs a fast zero-RPC local check so managed
// sessions incur no extra overhead when no workspace hooks are enabled.
func hasEnabledWorkspaceHooks(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	info, err := os.Stat(workspaceHooksPath(root))
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	cfg, err := readWorkspaceHooks(root)
	if err != nil {
		return false
	}
	for _, h := range cfg.Hooks {
		if h.Enabled {
			return true
		}
	}
	return false
}

func upsertWorkspaceHook(root string, h workspaceEventHook) error {
	if err := validateWorkspaceHook(h); err != nil {
		return err
	}
	nh := normalizeWorkspaceHook(h)
	return withWorkspaceHooksLock(root, func() error {
		cfg, err := readWorkspaceHooks(root)
		if err != nil {
			return err
		}
		replaced := false
		for i := range cfg.Hooks {
			if cfg.Hooks[i].ID == nh.ID {
				cfg.Hooks[i] = nh
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Hooks = append(cfg.Hooks, nh)
		}
		return writeWorkspaceHooks(root, cfg)
	})
}

func toggleWorkspaceHook(root string, id string, enabled bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("workspace hook id is required")
	}
	return withWorkspaceHooksLock(root, func() error {
		cfg, err := readWorkspaceHooks(root)
		if err != nil {
			return err
		}
		for i := range cfg.Hooks {
			if cfg.Hooks[i].ID == id {
				cfg.Hooks[i].Enabled = enabled
				return writeWorkspaceHooks(root, cfg)
			}
		}
		return fmt.Errorf("workspace hook %q not found", id)
	})
}

func removeWorkspaceHook(root string, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("workspace hook id is required")
	}
	return withWorkspaceHooksLock(root, func() error {
		cfg, err := readWorkspaceHooks(root)
		if err != nil {
			return err
		}
		idx := -1
		for i := range cfg.Hooks {
			if cfg.Hooks[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("workspace hook %q not found", id)
		}
		cfg.Hooks = append(cfg.Hooks[:idx], cfg.Hooks[idx+1:]...)
		return writeWorkspaceHooks(root, cfg)
	})
}

// Observe advances the tracker with a newly observed Herdr agent activity state.
// It returns an event name ("idle" or "blocked"), elapsed working duration in ms,
// and ok=true when a dispatchable state transition occurred.
func (t *workspaceHookTracker) Observe(status string, focused bool, now time.Time) (event string, durationMs int64, ok bool) {
	_ = focused
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "working":
		if !t.wasWorking {
			t.wasWorking = true
			t.workingSince = now
		}
		t.blockedNotified = false
		return "", 0, false
	case "blocked":
		if t.blockedNotified {
			return "", 0, false
		}
		t.blockedNotified = true
		var dur int64
		if t.wasWorking && !t.workingSince.IsZero() {
			dur = max(now.Sub(t.workingSince).Milliseconds(), 0)
		}
		return workspaceHookEventBlocked, dur, true
	case "idle", "done":
		t.blockedNotified = false
		if !t.wasWorking {
			return "", 0, false
		}
		var dur int64
		if !t.workingSince.IsZero() {
			dur = max(now.Sub(t.workingSince).Milliseconds(), 0)
		}
		t.wasWorking = false
		t.workingSince = time.Time{}
		return workspaceHookEventIdle, dur, true
	default:
		// Preserve state across transient "unknown" or empty polls.
		return "", 0, false
	}
}

func shouldFireWorkspaceHook(h workspaceEventHook, ev workspaceHookEvent, focused bool) bool {
	if !h.Enabled {
		return false
	}
	evName := strings.ToLower(strings.TrimSpace(ev.Event))
	if !isAllowedWorkspaceHookEvent(evName) {
		return false
	}
	eventMatched := false
	for _, configured := range h.Events {
		if strings.ToLower(strings.TrimSpace(configured)) == evName {
			eventMatched = true
			break
		}
	}
	if !eventMatched {
		return false
	}
	if len(h.Clients) > 0 {
		client := strings.ToLower(strings.TrimSpace(ev.Client))
		if client == "" {
			return false
		}
		clientMatched := false
		for _, allowed := range h.Clients {
			if strings.ToLower(strings.TrimSpace(allowed)) == client {
				clientMatched = true
				break
			}
		}
		if !clientMatched {
			return false
		}
	}
	if evName != workspaceHookEventIdle {
		// "blocked" and "exited" fire immediately without duration or focus filters.
		return true
	}
	if !h.OnlyUnfocused && h.MinDurationSeconds <= 0 {
		return true
	}
	if h.OnlyUnfocused && !focused {
		return true
	}
	if h.MinDurationSeconds > 0 && ev.DurationMs >= int64(h.MinDurationSeconds)*1000 {
		return true
	}
	return false
}

func isSensitiveWorkspaceHookEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	switch upper {
	case "AGENT_HARBOR_MAGPIE_KEY",
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"CODEX_API_KEY",
		"OPENAI_ACCESS_TOKEN",
		"OPENAI_REFRESH_TOKEN",
		"ANTHROPIC_AUTH_TOKEN",
		"AH_SESSION_RUN_TOKEN",
		originalEnvKey:
		return true
	}
	if strings.HasPrefix(upper, "CHATGPT_") {
		return true
	}
	return false
}

func isWorkspaceHookManagedEnvKey(key string) bool {
	switch key {
	case "AH_EVENT",
		"AH_SESSION_ID",
		"AH_SESSION_NAME",
		"AH_CLIENT",
		"AH_PROJECT",
		"AH_PANE_ID",
		"AH_TAB_ID",
		"AH_DURATION_MS",
		"AH_EXIT_CODE",
		"AH_DRY_RUN":
		return true
	default:
		return false
	}
}

func buildWorkspaceHookEnv(baseEnv []string, ev workspaceHookEvent) []string {
	result := make([]string, 0, len(baseEnv)+10)
	for _, pair := range baseEnv {
		key, _, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		if isSensitiveWorkspaceHookEnvKey(key) || isWorkspaceHookManagedEnvKey(key) {
			continue
		}
		result = append(result, pair)
	}
	dryRun := "0"
	if ev.DryRun {
		dryRun = "1"
	}
	result = append(result,
		"AH_EVENT="+ev.Event,
		"AH_SESSION_ID="+ev.SessionID,
		"AH_SESSION_NAME="+ev.SessionName,
		"AH_CLIENT="+ev.Client,
		"AH_PROJECT="+ev.Project,
		"AH_PANE_ID="+ev.PaneID,
		"AH_TAB_ID="+ev.TabID,
		"AH_DURATION_MS="+strconv.FormatInt(ev.DurationMs, 10),
		"AH_DRY_RUN="+dryRun,
	)
	if ev.ExitCode != nil {
		result = append(result, "AH_EXIT_CODE="+strconv.Itoa(*ev.ExitCode))
	}
	return result
}

func expandWorkspaceHookCommand(command string, env []string) string {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" || (trimmed != "~" && !strings.HasPrefix(trimmed, "~/")) {
		return trimmed
	}
	home := environmentValue(env, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return trimmed
	}
	return shellQuote(home) + trimmed[1:]
}

func effectiveWorkspaceHookTimeout(timeoutSeconds int) time.Duration {
	if timeoutSeconds <= 0 {
		return time.Duration(workspaceHookDefaultTimeoutSec) * time.Second
	}
	if timeoutSeconds > workspaceHookMaxTimeoutSec {
		return time.Duration(workspaceHookMaxTimeoutSec) * time.Second
	}
	return time.Duration(timeoutSeconds) * time.Second
}

func killWorkspaceHookProcessGroup(pgid int) {
	if pgid <= 1 || pgid == syscall.Getpgrp() {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) && processGroupAlive(pgid) {
		time.Sleep(20 * time.Millisecond)
	}
	if processGroupAlive(pgid) {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}

func runWorkspaceHookSync(ctx context.Context, h workspaceEventHook, ev workspaceHookEvent, baseEnv []string) workspaceHookRunResult {
	res := workspaceHookRunResult{
		HookID:   h.ID,
		HookName: h.Name,
		Event:    ev.Event,
		Command:  strings.TrimSpace(h.Command),
		ExitCode: -1,
	}
	if res.Command == "" {
		res.Error = "workspace hook command is empty"
		return res
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		res.Error = fmt.Sprintf("marshal hook payload: %v", err)
		return res
	}
	payload = append(payload, '\n')

	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	env := buildWorkspaceHookEnv(baseEnv, ev)
	expanded := expandWorkspaceHookCommand(res.Command, env)

	timeout := effectiveWorkspaceHookTimeout(h.TimeoutSeconds)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", expanded)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(payload)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 1 {
			killWorkspaceHookProcessGroup(cmd.Process.Pid)
		}
		return nil
	}

	stdout := &limitedBuffer{limit: workspaceHookOutputLimit}
	stderr := &limitedBuffer{limit: workspaceHookOutputLimit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	start := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(start)
	res.Duration = elapsed
	res.DurationMs = elapsed.Milliseconds()
	res.Stdout = stdout.String()
	res.Stderr = stderr.String()

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		res.Error = fmt.Sprintf("workspace hook timed out after %s", timeout)
		return res
	}
	if errors.Is(runCtx.Err(), context.Canceled) {
		res.ExitCode = -1
		res.Error = "workspace hook canceled"
		return res
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		res.Error = runErr.Error()
		return res
	}
	res.ExitCode = 0
	return res
}

// dispatchWorkspaceHooksAsync fires all matching enabled workspace hooks in
// bounded background goroutines without blocking the caller.
func dispatchWorkspaceHooksAsync(root string, ev workspaceHookEvent, focused bool, baseEnv []string) {
	if !hasEnabledWorkspaceHooks(root) {
		return
	}
	cfg, err := readWorkspaceHooks(root)
	if err != nil || len(cfg.Hooks) == 0 {
		return
	}
	var matched []workspaceEventHook
	for _, h := range cfg.Hooks {
		if shouldFireWorkspaceHook(h, ev, focused) {
			matched = append(matched, h)
		}
	}
	if len(matched) == 0 {
		return
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if ev.ExitCode != nil {
		code := *ev.ExitCode
		ev.ExitCode = &code
	}
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	envCopy := append([]string(nil), baseEnv...)

	for _, h := range matched {
		hook := h
		select {
		case workspaceHookDispatchSem <- struct{}{}:
			go func() {
				defer func() { <-workspaceHookDispatchSem }()
				_ = runWorkspaceHookSync(context.Background(), hook, ev, envCopy)
			}()
		default:
			// Drop when concurrency cap is reached rather than blocking caller.
		}
	}
}

const workspaceHookDetachedWatchdogScript = `
payload="$1"
timeout="$2"
target="$3"
exec 3<"$payload" || { rm -f "$payload" 2>/dev/null || /bin/rm -f "$payload" 2>/dev/null; exit 1; }
rm -f "$payload" 2>/dev/null || /bin/rm -f "$payload" 2>/dev/null
/bin/sh -c "$target" <&3 3<&- &
child=$!
exec 3<&-
(
  sleep "$timeout" &
  spid=$!
  trap 'kill "$spid" 2>/dev/null; exit 0' TERM INT
  wait "$spid" 2>/dev/null || exit 0
  trap '' TERM INT
  kill -TERM -$$ 2>/dev/null
  sleep 0.2 2>/dev/null || sleep 1
  kill -KILL -$$ 2>/dev/null
) &
watcher=$!
wait "$child" 2>/dev/null
status=$?
kill -TERM "$watcher" 2>/dev/null
wait "$watcher" 2>/dev/null
exit "$status"
`

func startDetachedWorkspaceHook(h workspaceEventHook, ev workspaceHookEvent, payload []byte, env []string) error {
	cmdStr := strings.TrimSpace(h.Command)
	if cmdStr == "" {
		return errors.New("workspace hook command is empty")
	}
	payloadFile, err := os.CreateTemp("", "ah-hook-payload-*.json")
	if err != nil {
		return err
	}
	payloadPath := payloadFile.Name()
	if _, err := payloadFile.Write(payload); err != nil {
		_ = payloadFile.Close()
		_ = os.Remove(payloadPath)
		return err
	}
	if err := payloadFile.Close(); err != nil {
		_ = os.Remove(payloadPath)
		return err
	}

	expanded := expandWorkspaceHookCommand(cmdStr, env)
	timeoutSec := max(int(effectiveWorkspaceHookTimeout(h.TimeoutSeconds)/time.Second), 1)

	cmd := exec.Command("/bin/sh", "-c", workspaceHookDetachedWatchdogScript, "_", payloadPath, strconv.Itoa(timeoutSec), expanded)
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = os.Remove(payloadPath)
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// dispatchWorkspaceHooksDetached starts each matching enabled workspace hook in
// its own detached process group synchronously via cmd.Start before returning.
// Use this on process shutdown paths (such as "exited") so hooks survive parent
// exit without blocking session teardown and still enforce their timeout.
func dispatchWorkspaceHooksDetached(root string, ev workspaceHookEvent, focused bool, baseEnv []string) {
	if !hasEnabledWorkspaceHooks(root) {
		return
	}
	cfg, err := readWorkspaceHooks(root)
	if err != nil || len(cfg.Hooks) == 0 {
		return
	}
	var matched []workspaceEventHook
	for _, h := range cfg.Hooks {
		if shouldFireWorkspaceHook(h, ev, focused) {
			matched = append(matched, h)
		}
	}
	if len(matched) == 0 {
		return
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	if ev.ExitCode != nil {
		code := *ev.ExitCode
		ev.ExitCode = &code
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	payload = append(payload, '\n')

	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	env := buildWorkspaceHookEnv(baseEnv, ev)

	limit := min(len(matched), workspaceHookMaxConcurrent)
	for i := 0; i < limit; i++ {
		_ = startDetachedWorkspaceHook(matched[i], ev, payload, env)
	}
}
