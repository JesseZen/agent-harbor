package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWorkspaceHooksStoreCRUDAndValidation(t *testing.T) {
	root := t.TempDir()

	// Missing file -> empty config and fast-path false.
	if hasEnabledWorkspaceHooks(root) {
		t.Fatalf("expected hasEnabledWorkspaceHooks=false when file does not exist")
	}
	cfg, err := readWorkspaceHooks(root)
	if err != nil {
		t.Fatalf("readWorkspaceHooks on missing file: %v", err)
	}
	if cfg.Version != workspaceHooksVersion || len(cfg.Hooks) != 0 {
		t.Fatalf("unexpected empty config: %+v", cfg)
	}

	// Validation error cases.
	invalidCases := []struct {
		name string
		hook workspaceEventHook
	}{
		{
			name: "empty id",
			hook: workspaceEventHook{ID: "", Name: "A", Events: []string{"idle"}, Command: "true"},
		},
		{
			name: "bad id chars",
			hook: workspaceEventHook{ID: "../escape", Name: "A", Events: []string{"idle"}, Command: "true"},
		},
		{
			name: "empty name",
			hook: workspaceEventHook{ID: "h1", Name: "   ", Events: []string{"idle"}, Command: "true"},
		},
		{
			name: "empty command",
			hook: workspaceEventHook{ID: "h1", Name: "A", Events: []string{"idle"}, Command: "  "},
		},
		{
			name: "empty events",
			hook: workspaceEventHook{ID: "h1", Name: "A", Events: nil, Command: "true"},
		},
		{
			name: "unsupported event",
			hook: workspaceEventHook{ID: "h1", Name: "A", Events: []string{"working"}, Command: "true"},
		},
		{
			name: "blank client entry",
			hook: workspaceEventHook{ID: "h1", Name: "A", Events: []string{"idle"}, Clients: []string{"codex", "  "}, Command: "true"},
		},
		{
			name: "negative min duration",
			hook: workspaceEventHook{ID: "h1", Name: "A", Events: []string{"idle"}, MinDurationSeconds: -1, Command: "true"},
		},
		{
			name: "negative timeout",
			hook: workspaceEventHook{ID: "h1", Name: "A", Events: []string{"idle"}, TimeoutSeconds: -5, Command: "true"},
		},
		{
			name: "timeout above max",
			hook: workspaceEventHook{ID: "h1", Name: "A", Events: []string{"idle"}, TimeoutSeconds: 31, Command: "true"},
		},
	}
	for _, tc := range invalidCases {
		if err := validateWorkspaceHook(tc.hook); err == nil {
			t.Errorf("validateWorkspaceHook(%s): expected error, got nil", tc.name)
		}
		if err := upsertWorkspaceHook(root, tc.hook); err == nil {
			t.Errorf("upsertWorkspaceHook(%s): expected error, got nil", tc.name)
		}
	}

	// Upsert valid hook (preserving min_duration_seconds=0 and only_unfocused=false).
	h1 := workspaceEventHook{
		ID:                 "notify-always",
		Name:               "Always notify",
		Enabled:            true,
		Events:             []string{"IDLE", "idle", "blocked"},
		MinDurationSeconds: 0,
		OnlyUnfocused:      false,
		Clients:            []string{"Codex", "codex"},
		Command:            "echo ok",
		TimeoutSeconds:     5,
	}
	if err := upsertWorkspaceHook(root, h1); err != nil {
		t.Fatalf("upsertWorkspaceHook(h1): %v", err)
	}

	info, err := os.Stat(workspaceHooksPath(root))
	if err != nil {
		t.Fatalf("stat workspace-hooks.json: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("expected mode 0600, got %04o", info.Mode().Perm())
	}
	if !hasEnabledWorkspaceHooks(root) {
		t.Fatalf("expected hasEnabledWorkspaceHooks=true after adding enabled hook")
	}

	// Read back and verify normalization & preservation of zero values.
	cfg, err = readWorkspaceHooks(root)
	if err != nil {
		t.Fatalf("readWorkspaceHooks: %v", err)
	}
	if len(cfg.Hooks) != 1 {
		t.Fatalf("expected 1 hook, got %d", len(cfg.Hooks))
	}
	got := cfg.Hooks[0]
	if got.ID != "notify-always" || got.MinDurationSeconds != 0 || got.OnlyUnfocused {
		t.Fatalf("unexpected hook fields: %+v", got)
	}
	if len(got.Events) != 2 || got.Events[0] != "idle" || got.Events[1] != "blocked" {
		t.Fatalf("expected normalized deduplicated events [idle blocked], got %v", got.Events)
	}
	if len(got.Clients) != 1 || got.Clients[0] != "codex" {
		t.Fatalf("expected normalized deduplicated clients [codex], got %v", got.Clients)
	}

	// Upsert same ID updates in place.
	h1Updated := got
	h1Updated.Name = "Updated always notify"
	h1Updated.MinDurationSeconds = 15
	h1Updated.OnlyUnfocused = true
	if err := upsertWorkspaceHook(root, h1Updated); err != nil {
		t.Fatalf("upsertWorkspaceHook(update): %v", err)
	}
	cfg, err = readWorkspaceHooks(root)
	if err != nil || len(cfg.Hooks) != 1 || cfg.Hooks[0].Name != "Updated always notify" || cfg.Hooks[0].MinDurationSeconds != 15 || !cfg.Hooks[0].OnlyUnfocused {
		t.Fatalf("expected in-place update, got cfg=%+v err=%v", cfg, err)
	}

	// Add second hook via default helper.
	h2 := newDefaultWorkspaceEventHook("webhook-2", "Second webhook", "~/.config/harbor/notify.sh")
	if err := upsertWorkspaceHook(root, h2); err != nil {
		t.Fatalf("upsertWorkspaceHook(h2): %v", err)
	}

	// Toggle both disabled -> hasEnabledWorkspaceHooks becomes false.
	if err := toggleWorkspaceHook(root, "notify-always", false); err != nil {
		t.Fatalf("toggleWorkspaceHook(h1, false): %v", err)
	}
	if !hasEnabledWorkspaceHooks(root) {
		t.Fatalf("expected hasEnabledWorkspaceHooks=true while h2 is still enabled")
	}
	if err := toggleWorkspaceHook(root, "webhook-2", false); err != nil {
		t.Fatalf("toggleWorkspaceHook(h2, false): %v", err)
	}
	if hasEnabledWorkspaceHooks(root) {
		t.Fatalf("expected hasEnabledWorkspaceHooks=false when all hooks disabled")
	}

	// Missing ID errors on toggle and remove.
	if err := toggleWorkspaceHook(root, "missing", true); err == nil {
		t.Fatalf("expected error toggling missing hook")
	}
	if err := removeWorkspaceHook(root, "missing"); err == nil {
		t.Fatalf("expected error removing missing hook")
	}

	// Remove first hook; second remains.
	if err := removeWorkspaceHook(root, "notify-always"); err != nil {
		t.Fatalf("removeWorkspaceHook(h1): %v", err)
	}
	cfg, err = readWorkspaceHooks(root)
	if err != nil || len(cfg.Hooks) != 1 || cfg.Hooks[0].ID != "webhook-2" {
		t.Fatalf("expected only webhook-2 to remain, got cfg=%+v err=%v", cfg, err)
	}

	// Corrupt JSON and duplicate IDs rejected by readWorkspaceHooks.
	if err := writePrivate(workspaceHooksPath(root), []byte("{invalid")); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	if _, err := readWorkspaceHooks(root); err == nil {
		t.Fatalf("expected error reading corrupt JSON")
	}
	dupJSON := `{"version":1,"hooks":[{"id":"dup","name":"A","enabled":true,"events":["idle"],"command":"true"},{"id":"dup","name":"B","enabled":true,"events":["idle"],"command":"true"}]}`
	if err := writePrivate(workspaceHooksPath(root), []byte(dupJSON)); err != nil {
		t.Fatalf("write duplicate ids file: %v", err)
	}
	if _, err := readWorkspaceHooks(root); err == nil {
		t.Fatalf("expected error reading duplicate hook IDs")
	}
}

func TestWorkspaceHookTrackerTransitions(t *testing.T) {
	var tr workspaceHookTracker
	base := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

	// Idle / done without prior working must not emit.
	if ev, _, ok := tr.Observe("idle", true, base); ok || ev != "" {
		t.Fatalf("unexpected event before working: ev=%q ok=%v", ev, ok)
	}
	if ev, _, ok := tr.Observe("done", false, base.Add(time.Second)); ok || ev != "" {
		t.Fatalf("unexpected done event before working: ev=%q ok=%v", ev, ok)
	}

	// Working starts clock; repeated working keeps original workingSince.
	if ev, _, ok := tr.Observe("working", true, base.Add(10*time.Second)); ok || ev != "" {
		t.Fatalf("unexpected event on entering working: ev=%q ok=%v", ev, ok)
	}
	if ev, _, ok := tr.Observe("working", true, base.Add(14*time.Second)); ok || ev != "" {
		t.Fatalf("unexpected event on staying working: ev=%q ok=%v", ev, ok)
	}

	// Working -> idle emits "idle" with duration since first working poll (6000ms).
	ev, durMs, ok := tr.Observe("idle", true, base.Add(16*time.Second))
	if !ok || ev != workspaceHookEventIdle || durMs != 6000 {
		t.Fatalf("expected idle 6000ms, got ev=%q dur=%d ok=%v", ev, durMs, ok)
	}

	// Repeated idle/done must not re-emit.
	if ev, _, ok := tr.Observe("idle", false, base.Add(20*time.Second)); ok || ev != "" {
		t.Fatalf("unexpected duplicate idle: ev=%q ok=%v", ev, ok)
	}
	if ev, _, ok := tr.Observe("done", false, base.Add(21*time.Second)); ok || ev != "" {
		t.Fatalf("unexpected idle on done without working: ev=%q ok=%v", ev, ok)
	}

	// Working -> done also emits "idle" with duration.
	tr.Observe("working", false, base.Add(30*time.Second))
	ev, durMs, ok = tr.Observe("done", false, base.Add(50*time.Second))
	if !ok || ev != workspaceHookEventIdle || durMs != 20000 {
		t.Fatalf("expected idle 20000ms on done, got ev=%q dur=%d ok=%v", ev, durMs, ok)
	}

	// Blocked emits immediately and deduplicates across repeated polls and transient unknown.
	ev, durMs, ok = tr.Observe("blocked", true, base.Add(60*time.Second))
	if !ok || ev != workspaceHookEventBlocked || durMs != 0 {
		t.Fatalf("expected immediate blocked, got ev=%q dur=%d ok=%v", ev, durMs, ok)
	}
	if ev, _, ok := tr.Observe("blocked", false, base.Add(62*time.Second)); ok || ev != "" {
		t.Fatalf("expected dedup on repeated blocked, got ev=%q ok=%v", ev, ok)
	}
	if ev, _, ok := tr.Observe("unknown", true, base.Add(63*time.Second)); ok || ev != "" {
		t.Fatalf("expected no event on unknown, got ev=%q ok=%v", ev, ok)
	}
	if ev, _, ok := tr.Observe("blocked", true, base.Add(64*time.Second)); ok || ev != "" {
		t.Fatalf("expected dedup to survive transient unknown, got ev=%q ok=%v", ev, ok)
	}

	// Returning to working resets blockedNotified so a later blocked emits again.
	tr.Observe("working", true, base.Add(70*time.Second))
	ev, durMs, ok = tr.Observe("blocked", true, base.Add(73*time.Second))
	if !ok || ev != workspaceHookEventBlocked || durMs != 3000 {
		t.Fatalf("expected second blocked with 3000ms working elapsed, got ev=%q dur=%d ok=%v", ev, durMs, ok)
	}
	// Continuing working then finishing preserves original workingSince (70s -> 90s = 20s).
	tr.Observe("working", true, base.Add(80*time.Second))
	ev, durMs, ok = tr.Observe("idle", true, base.Add(90*time.Second))
	if !ok || ev != workspaceHookEventIdle || durMs != 20000 {
		t.Fatalf("expected total working duration 20000ms, got ev=%q dur=%d ok=%v", ev, durMs, ok)
	}

	// Idle also clears blockedNotified so idle -> blocked -> idle -> blocked fires twice.
	ev, _, ok = tr.Observe("blocked", true, base.Add(100*time.Second))
	if !ok || ev != workspaceHookEventBlocked {
		t.Fatalf("expected blocked after idle, got ev=%q ok=%v", ev, ok)
	}
	if ev, _, ok := tr.Observe("idle", true, base.Add(101*time.Second)); ok || ev != "" {
		t.Fatalf("expected no idle event when not working, got ev=%q ok=%v", ev, ok)
	}
	ev, _, ok = tr.Observe("blocked", true, base.Add(102*time.Second))
	if !ok || ev != workspaceHookEventBlocked {
		t.Fatalf("expected new blocked period to fire after idle cleared previous one, got ev=%q ok=%v", ev, ok)
	}
}

func TestWorkspaceHookShouldFireMatrix(t *testing.T) {
	baseHook := func(onlyUnfocused bool, minDur int) workspaceEventHook {
		return workspaceEventHook{
			ID:                 "h1",
			Name:               "Hook",
			Enabled:            true,
			Events:             []string{"idle", "blocked", "exited"},
			MinDurationSeconds: minDur,
			OnlyUnfocused:      onlyUnfocused,
			Command:            "true",
		}
	}

	// Disabled hook never fires.
	disabled := baseHook(false, 0)
	disabled.Enabled = false
	if shouldFireWorkspaceHook(disabled, workspaceHookEvent{Event: "idle", DurationMs: 60000}, false) {
		t.Fatalf("disabled hook must not fire")
	}

	// Event filter mismatch.
	onlyExited := baseHook(false, 0)
	onlyExited.Events = []string{"exited"}
	if shouldFireWorkspaceHook(onlyExited, workspaceHookEvent{Event: "idle", DurationMs: 60000}, false) {
		t.Fatalf("hook without idle event must not fire for idle")
	}
	if !shouldFireWorkspaceHook(onlyExited, workspaceHookEvent{Event: "exited"}, true) {
		t.Fatalf("hook with exited event must fire for exited")
	}

	// Client filter checks.
	codexOnly := baseHook(false, 0)
	codexOnly.Clients = []string{"codex"}
	if !shouldFireWorkspaceHook(codexOnly, workspaceHookEvent{Event: "idle", Client: "Codex"}, true) {
		t.Fatalf("expected case-insensitive client match")
	}
	if shouldFireWorkspaceHook(codexOnly, workspaceHookEvent{Event: "idle", Client: "agy"}, false) {
		t.Fatalf("expected client mismatch not to fire")
	}
	if shouldFireWorkspaceHook(codexOnly, workspaceHookEvent{Event: "idle", Client: ""}, false) {
		t.Fatalf("expected empty event client not to match non-empty client filter")
	}

	// Idle OR-filter truth table across all 4 (OnlyUnfocused, MinDurationSeconds) modes.
	cases := []struct {
		name          string
		onlyUnfocused bool
		minDurSec     int
		focused       bool
		durationMs    int64
		want          bool
	}{
		// Default mode: OnlyUnfocused=true, MinDurationSeconds=15
		{"default short focused", true, 15, true, 5000, false},
		{"default just below min focused", true, 15, true, 14999, false},
		{"default exact min focused", true, 15, true, 15000, true},
		{"default long focused", true, 15, true, 25000, true},
		{"default short unfocused", true, 15, false, 5000, true},
		{"default long unfocused", true, 15, false, 25000, true},

		// Duration-only mode: OnlyUnfocused=false, MinDurationSeconds=15
		{"duration-only short focused", false, 15, true, 5000, false},
		{"duration-only short unfocused", false, 15, false, 5000, false},
		{"duration-only exact min focused", false, 15, true, 15000, true},
		{"duration-only long unfocused", false, 15, false, 20000, true},

		// Focus-only mode: OnlyUnfocused=true, MinDurationSeconds=0
		{"focus-only short focused", true, 0, true, 5000, false},
		{"focus-only long focused", true, 0, true, 60000, false},
		{"focus-only short unfocused", true, 0, false, 100, true},

		// Always-fire mode: OnlyUnfocused=false, MinDurationSeconds=0
		{"always short focused", false, 0, true, 0, true},
		{"always short unfocused", false, 0, false, 0, true},
	}
	for _, tc := range cases {
		h := baseHook(tc.onlyUnfocused, tc.minDurSec)
		got := shouldFireWorkspaceHook(h, workspaceHookEvent{Event: "idle", Client: "codex", DurationMs: tc.durationMs}, tc.focused)
		if got != tc.want {
			t.Errorf("%s: shouldFireWorkspaceHook=%v, want %v", tc.name, got, tc.want)
		}
	}

	// Blocked and exited ignore focus and duration filters even under strict idle settings.
	strict := baseHook(true, 60)
	if !shouldFireWorkspaceHook(strict, workspaceHookEvent{Event: "blocked", DurationMs: 0}, true) {
		t.Fatalf("blocked must fire immediately regardless of focus/duration")
	}
	exitCode := 0
	if !shouldFireWorkspaceHook(strict, workspaceHookEvent{Event: "exited", DurationMs: 0, ExitCode: &exitCode}, true) {
		t.Fatalf("exited must fire immediately regardless of focus/duration")
	}
}

func TestWorkspaceHookBuildEnvRedaction(t *testing.T) {
	baseEnv := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/fakehome",
		"USER_CUSTOM=keep-me",
		"AGENT_HARBOR_MAGPIE_KEY=magpie-secret",
		"OPENAI_API_KEY=sk-openai",
		"ANTHROPIC_API_KEY=sk-ant",
		"GEMINI_API_KEY=gm-secret",
		"CHATGPT_ACCESS_TOKEN=cgpt-tok",
		"CHATGPT_REFRESH_TOKEN=cgpt-ref",
		"AH_SESSION_RUN_TOKEN=internal-run-token",
		originalEnvKey + "=base64-internal-snapshot",
		"AH_EVENT=stale-event",
		"AH_EXIT_CODE=99",
	}

	ev := workspaceHookEvent{
		Event:       "idle",
		SessionID:   "sess-123",
		SessionName: "Auth Refactor",
		Client:      "codex",
		Project:     "/repo/app",
		PaneID:      "pane-1",
		TabID:       "tab-2",
		DurationMs:  18450,
		DryRun:      true,
	}

	env := buildWorkspaceHookEnv(baseEnv, ev)
	kv := make(map[string]string, len(env))
	counts := make(map[string]int, len(env))
	for _, pair := range env {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			t.Fatalf("invalid env pair %q", pair)
		}
		kv[k] = v
		counts[k]++
	}

	for _, secret := range []string{
		"AGENT_HARBOR_MAGPIE_KEY",
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
		"GEMINI_API_KEY",
		"CHATGPT_ACCESS_TOKEN",
		"CHATGPT_REFRESH_TOKEN",
		"AH_SESSION_RUN_TOKEN",
		originalEnvKey,
	} {
		if _, exists := kv[secret]; exists {
			t.Errorf("sensitive env var %s leaked into hook env", secret)
		}
	}

	if kv["USER_CUSTOM"] != "keep-me" || kv["HOME"] != "/tmp/fakehome" {
		t.Fatalf("expected non-sensitive user env preserved, got %v", kv)
	}
	if _, exists := kv["AH_EXIT_CODE"]; exists {
		t.Fatalf("AH_EXIT_CODE must be omitted when ExitCode is nil, got %q", kv["AH_EXIT_CODE"])
	}
	expected := map[string]string{
		"AH_EVENT":        "idle",
		"AH_SESSION_ID":   "sess-123",
		"AH_SESSION_NAME": "Auth Refactor",
		"AH_CLIENT":       "codex",
		"AH_PROJECT":      "/repo/app",
		"AH_PANE_ID":      "pane-1",
		"AH_TAB_ID":       "tab-2",
		"AH_DURATION_MS":  "18450",
		"AH_DRY_RUN":      "1",
	}
	for k, want := range expected {
		if kv[k] != want {
			t.Errorf("%s=%q, want %q", k, kv[k], want)
		}
		if counts[k] != 1 {
			t.Errorf("%s appeared %d times, want 1", k, counts[k])
		}
	}

	// With ExitCode set and DryRun=false.
	code := 0
	ev.Event = "exited"
	ev.ExitCode = &code
	ev.DryRun = false
	env2 := buildWorkspaceHookEnv(baseEnv, ev)
	if got := environmentValue(env2, "AH_EXIT_CODE"); got != "0" {
		t.Fatalf("expected AH_EXIT_CODE=0, got %q", got)
	}
	if got := environmentValue(env2, "AH_DRY_RUN"); got != "0" {
		t.Fatalf("expected AH_DRY_RUN=0, got %q", got)
	}
}

func TestWorkspaceHookRunSyncExecutionAndTildeExpansion(t *testing.T) {
	// Include a space in HOME to verify safe shell quoting during leading ~/ expansion.
	homeDir := filepath.Join(t.TempDir(), "home dir")
	if err := os.MkdirAll(homeDir, 0700); err != nil {
		t.Fatalf("mkdir homeDir: %v", err)
	}
	outFile := filepath.Join(t.TempDir(), "captured.json")
	scriptPath := filepath.Join(homeDir, "notify.sh")
	script := `#!/bin/sh
cat > "$CAPTURE_FILE"
printf 'arg=%s event=%s sid=%s client=%s exit=%s dry=%s secret=%s:%s:%s\n' \
  "$1" "$AH_EVENT" "$AH_SESSION_ID" "$AH_CLIENT" "${AH_EXIT_CODE:-unset}" "$AH_DRY_RUN" \
  "${AGENT_HARBOR_MAGPIE_KEY:-redacted}" "${OPENAI_API_KEY:-redacted}" "${CHATGPT_TOKEN:-redacted}"
printf 'warn-line\n' >&2
`
	if err := os.WriteFile(scriptPath, []byte(script), 0700); err != nil {
		t.Fatalf("write script: %v", err)
	}

	exitCode := 42
	ev := workspaceHookEvent{
		Event:       "exited",
		SessionID:   "s-99",
		SessionName: "Build Job",
		Client:      "agy",
		Project:     "/tmp/proj",
		PaneID:      "p-7",
		TabID:       "t-3",
		DurationMs:  12345,
		ExitCode:    &exitCode,
		Timestamp:   "2026-11-30T06:00:00Z",
		DryRun:      true,
	}
	h := workspaceEventHook{
		ID:             "tilde-hook",
		Name:           "Tilde Hook",
		Enabled:        true,
		Events:         []string{"exited"},
		Command:        "~/notify.sh hello-arg",
		TimeoutSeconds: 5,
	}
	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + homeDir,
		"CAPTURE_FILE=" + outFile,
		"AGENT_HARBOR_MAGPIE_KEY=top-secret",
		"OPENAI_API_KEY=sk-secret",
		"CHATGPT_TOKEN=cgpt-secret",
	}

	res := runWorkspaceHookSync(context.Background(), h, ev, baseEnv)
	if res.ExitCode != 0 || res.Error != "" || res.TimedOut {
		t.Fatalf("unexpected run failure: %+v", res)
	}
	wantStdout := "arg=hello-arg event=exited sid=s-99 client=agy exit=42 dry=1 secret=redacted:redacted:redacted\n"
	if res.Stdout != wantStdout {
		t.Fatalf("stdout=%q, want %q", res.Stdout, wantStdout)
	}
	if res.Stderr != "warn-line\n" {
		t.Fatalf("stderr=%q, want %q", res.Stderr, "warn-line\n")
	}

	rawStdin, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read captured stdin: %v", err)
	}
	var gotEv workspaceHookEvent
	if err := json.Unmarshal(rawStdin, &gotEv); err != nil {
		t.Fatalf("unmarshal stdin JSON (%q): %v", string(rawStdin), err)
	}
	if gotEv.Event != "exited" || gotEv.SessionID != "s-99" || gotEv.SessionName != "Build Job" || gotEv.Client != "agy" || gotEv.Project != "/tmp/proj" || gotEv.PaneID != "p-7" || gotEv.TabID != "t-3" || gotEv.DurationMs != 12345 || gotEv.ExitCode == nil || *gotEv.ExitCode != 42 || !gotEv.DryRun || gotEv.Timestamp != "2026-11-30T06:00:00Z" {
		t.Fatalf("captured stdin event mismatch: %+v", gotEv)
	}

	// Non-zero exit code capture.
	failHook := workspaceEventHook{
		ID:             "fail-hook",
		Name:           "Fail Hook",
		Enabled:        true,
		Events:         []string{"idle"},
		Command:        "echo err-msg >&2; exit 7",
		TimeoutSeconds: 5,
	}
	failRes := runWorkspaceHookSync(context.Background(), failHook, ev, baseEnv)
	if failRes.ExitCode != 7 || failRes.TimedOut || failRes.Error == "" || !strings.Contains(failRes.Stderr, "err-msg") {
		t.Fatalf("expected exit 7 with stderr, got %+v", failRes)
	}

	// Output truncation at <= 16KB.
	bigHook := workspaceEventHook{
		ID:             "big-output",
		Name:           "Big Output",
		Enabled:        true,
		Events:         []string{"idle"},
		Command:        "dd if=/dev/zero bs=1024 count=40 2>/dev/null | tr '\\0' 'A'",
		TimeoutSeconds: 5,
	}
	bigRes := runWorkspaceHookSync(context.Background(), bigHook, ev, baseEnv)
	if bigRes.ExitCode != 0 {
		t.Fatalf("big output hook failed: %+v", bigRes)
	}
	if len(bigRes.Stdout) != workspaceHookOutputLimit {
		t.Fatalf("expected stdout truncated to %d bytes, got %d", workspaceHookOutputLimit, len(bigRes.Stdout))
	}
}

func TestWorkspaceHookRunSyncTimeoutKillsProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	// Spawn a background grandchild that ignores SIGTERM (to prove SIGKILL hits the entire process group)
	// and wait on it.
	cmd := `trap '' TERM; (trap '' TERM; sleep 60) & echo $! > "$PID_FILE"; wait`
	h := workspaceEventHook{
		ID:             "slow-hook",
		Name:           "Slow Hook",
		Enabled:        true,
		Events:         []string{"idle"},
		Command:        cmd,
		TimeoutSeconds: 1,
	}
	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"PID_FILE=" + pidFile,
	}

	start := time.Now()
	res := runWorkspaceHookSync(context.Background(), h, workspaceHookEvent{Event: "idle"}, baseEnv)
	elapsed := time.Since(start)

	if !res.TimedOut {
		t.Fatalf("expected TimedOut=true, got %+v", res)
	}
	if res.ExitCode == 0 || res.Error == "" {
		t.Fatalf("expected non-zero exit code and error on timeout, got %+v", res)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}

	pidBytes, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read grandchild pid file: %v", err)
	}
	grandchildPID, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil || grandchildPID <= 1 {
		t.Fatalf("invalid grandchild pid %q: %v", string(pidBytes), err)
	}

	// Give the kernel a short window to reap the killed grandchild.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(grandchildPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	// Clean up in case of failure so we never leave a stray sleep process.
	_ = syscall.Kill(grandchildPID, syscall.SIGKILL)
	t.Fatalf("grandchild process %d survived process-group timeout kill", grandchildPID)
}

func TestWorkspaceHookDispatchAsync(t *testing.T) {
	root := t.TempDir()
	outDir := t.TempDir()
	firedFile := filepath.Join(outDir, "fired.json")
	skippedFile := filepath.Join(outDir, "skipped.txt")

	// Matching hook sleeps briefly to verify dispatchWorkspaceHooksAsync does not block caller.
	matching := workspaceEventHook{
		ID:                 "match-hook",
		Name:               "Matching Hook",
		Enabled:            true,
		Events:             []string{"idle", "exited"},
		MinDurationSeconds: 15,
		OnlyUnfocused:      true,
		Clients:            []string{"codex"},
		Command:            `sleep 0.15; cat > "$FIRED_FILE"`,
		TimeoutSeconds:     5,
	}
	// Non-matching client hook must not run.
	otherClient := workspaceEventHook{
		ID:                 "other-client",
		Name:               "AGY Only",
		Enabled:            true,
		Events:             []string{"idle", "exited"},
		MinDurationSeconds: 0,
		OnlyUnfocused:      false,
		Clients:            []string{"agy"},
		Command:            `echo should-not-run > "$SKIPPED_FILE"`,
		TimeoutSeconds:     5,
	}
	if err := upsertWorkspaceHook(root, matching); err != nil {
		t.Fatalf("upsert matching: %v", err)
	}
	if err := upsertWorkspaceHook(root, otherClient); err != nil {
		t.Fatalf("upsert otherClient: %v", err)
	}

	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"FIRED_FILE=" + firedFile,
		"SKIPPED_FILE=" + skippedFile,
	}

	// Short focused idle must NOT fire matching hook.
	dispatchWorkspaceHooksAsync(root, workspaceHookEvent{
		Event:      "idle",
		SessionID:  "s-short",
		Client:     "codex",
		DurationMs: 3000,
	}, true, baseEnv)
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(firedFile); !os.IsNotExist(err) {
		t.Fatalf("short focused idle should not have fired hook")
	}

	// Unfocused idle SHOULD fire asynchronously without blocking caller.
	start := time.Now()
	dispatchWorkspaceHooksAsync(root, workspaceHookEvent{
		Event:       "idle",
		SessionID:   "s-unfocused",
		SessionName: "Feature Work",
		Client:      "codex",
		DurationMs:  4000,
	}, false, baseEnv)
	if elapsed := time.Since(start); elapsed >= 120*time.Millisecond {
		t.Fatalf("dispatchWorkspaceHooksAsync blocked caller for %s", elapsed)
	}

	// Wait for background hook to write firedFile.
	deadline := time.Now().Add(3 * time.Second)
	var data []byte
	var readErr error
	for time.Now().Before(deadline) {
		data, readErr = os.ReadFile(firedFile)
		if readErr == nil && len(data) > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if readErr != nil || len(data) == 0 {
		t.Fatalf("expected async hook to write %s, err=%v", firedFile, readErr)
	}
	var got workspaceHookEvent
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal async hook payload (%q): %v", string(data), err)
	}
	if got.Event != "idle" || got.SessionID != "s-unfocused" || got.Client != "codex" || got.DurationMs != 4000 || got.Timestamp == "" {
		t.Fatalf("unexpected async payload: %+v", got)
	}
	if _, err := os.Stat(skippedFile); !os.IsNotExist(err) {
		t.Fatalf("non-matching client hook should not have run")
	}
}

func TestWorkspaceHookDispatchDetachedExecutesAndRedacts(t *testing.T) {
	root := t.TempDir()
	outDir := t.TempDir()
	stdinFile := filepath.Join(outDir, "detached-stdin.json")
	envFile := filepath.Join(outDir, "detached-env.txt")

	h := workspaceEventHook{
		ID:             "detached-exit",
		Name:           "Detached Exit",
		Enabled:        true,
		Events:         []string{workspaceHookEventExited},
		Command:        `sleep 0.15; cat > "$STDIN_FILE"; printf 'event=%s exit=%s sid=%s secret=%s:%s\n' "$AH_EVENT" "${AH_EXIT_CODE:-unset}" "$AH_SESSION_ID" "${OPENAI_API_KEY:-redacted}" "${AGENT_HARBOR_MAGPIE_KEY:-redacted}" > "$ENV_FILE"`,
		TimeoutSeconds: 5,
	}
	if err := upsertWorkspaceHook(root, h); err != nil {
		t.Fatalf("upsert detached hook: %v", err)
	}

	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"STDIN_FILE=" + stdinFile,
		"ENV_FILE=" + envFile,
		"OPENAI_API_KEY=sk-secret",
		"AGENT_HARBOR_MAGPIE_KEY=magpie-secret",
	}

	code := 17
	start := time.Now()
	dispatchWorkspaceHooksDetached(root, workspaceHookEvent{
		Event:       workspaceHookEventExited,
		SessionID:   "s-detached",
		SessionName: "Exit Test",
		Client:      "codex",
		Project:     "/tmp/proj",
		PaneID:      "p-1",
		TabID:       "t-1",
		DurationMs:  9876,
		ExitCode:    &code,
	}, false, baseEnv)
	if elapsed := time.Since(start); elapsed >= 120*time.Millisecond {
		t.Fatalf("dispatchWorkspaceHooksDetached blocked caller for %s", elapsed)
	}

	deadline := time.Now().Add(3 * time.Second)
	var envBytes, stdinBytes []byte
	var err error
	for time.Now().Before(deadline) {
		envBytes, err = os.ReadFile(envFile)
		if err == nil && len(envBytes) > 0 {
			stdinBytes, err = os.ReadFile(stdinFile)
			if err == nil && len(stdinBytes) > 0 {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(envBytes) == 0 || len(stdinBytes) == 0 {
		t.Fatalf("expected detached hook to write stdin and env markers, stdin=%q env=%q err=%v", string(stdinBytes), string(envBytes), err)
	}

	wantEnv := "event=exited exit=17 sid=s-detached secret=redacted:redacted\n"
	if string(envBytes) != wantEnv {
		t.Fatalf("detached env output=%q, want %q", string(envBytes), wantEnv)
	}
	var gotEv workspaceHookEvent
	if err := json.Unmarshal(stdinBytes, &gotEv); err != nil {
		t.Fatalf("unmarshal detached stdin JSON (%q): %v", string(stdinBytes), err)
	}
	if gotEv.Event != workspaceHookEventExited || gotEv.SessionID != "s-detached" || gotEv.Client != "codex" || gotEv.DurationMs != 9876 || gotEv.ExitCode == nil || *gotEv.ExitCode != 17 || gotEv.Timestamp == "" {
		t.Fatalf("unexpected detached stdin payload: %+v", gotEv)
	}
}

func TestWorkspaceHookDispatchDetachedTimeoutKillsProcessGroup(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "detached-grandchild.pid")

	h := workspaceEventHook{
		ID:             "detached-timeout",
		Name:           "Detached Timeout",
		Enabled:        true,
		Events:         []string{workspaceHookEventExited},
		Command:        `trap '' TERM; (trap '' TERM; sleep 60) & echo $! > "$PID_FILE"; wait`,
		TimeoutSeconds: 1,
	}
	if err := upsertWorkspaceHook(root, h); err != nil {
		t.Fatalf("upsert detached timeout hook: %v", err)
	}

	baseEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"PID_FILE=" + pidFile,
	}

	code := 0
	start := time.Now()
	dispatchWorkspaceHooksDetached(root, workspaceHookEvent{
		Event:     workspaceHookEventExited,
		SessionID: "s-timeout",
		Client:    "codex",
		ExitCode:  &code,
	}, false, baseEnv)
	if elapsed := time.Since(start); elapsed >= 250*time.Millisecond {
		t.Fatalf("dispatchWorkspaceHooksDetached blocked caller for %s", elapsed)
	}

	// Wait for grandchild PID to be written.
	var grandchildPID int
	pidDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(pidDeadline) {
		if raw, err := os.ReadFile(pidFile); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 1 {
				grandchildPID = pid
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if grandchildPID <= 1 {
		t.Fatalf("detached hook did not write grandchild PID to %s", pidFile)
	}

	// Verify detached watchdog kills the SIGTERM-ignoring grandchild after 1s timeout.
	killDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(killDeadline) {
		if errors.Is(syscall.Kill(grandchildPID, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	_ = syscall.Kill(grandchildPID, syscall.SIGKILL)
	t.Fatalf("detached grandchild process %d survived timeout watchdog kill", grandchildPID)
}
