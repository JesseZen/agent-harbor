package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func f64ptr(v float64) *float64 { return &v }
func i64ptr(v int64) *int64     { return &v }
func intptr(v int) *int         { return &v }
func boolptr(v bool) *bool      { return &v }

func TestAGYStatusLineOutputRate(t *testing.T) {
	root := t.TempDir()
	args := []string{"--state-dir", root, "--workspace", "local", "--session", "session", "--run", "run"}
	start := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	model := &agyStatusLineModel{ID: "gemini", DisplayName: "Gemini"}
	for _, step := range []struct {
		second       int
		state        string
		conversation string
		total        *int64
		wantTPS      int64
	}{
		{0, "idle", "a", i64ptr(0), 0},
		{2, "working", "a", i64ptr(0), 0},
		{4, "working", "a", i64ptr(40), 20},
		{5, "tool_use", "a", i64ptr(40), 20},
		{15, "working", "a", i64ptr(40), 20},
		{17, "idle", "a", i64ptr(100), 20},
		{19, "idle", "a", i64ptr(100), 20},
		{20, "working", "a", i64ptr(100), 20},
		{22, "idle", "a", i64ptr(130), 15},
		{23, "idle", "b", i64ptr(130), 0},
		{24, "working", "b", i64ptr(130), 0},
		{25, "working", "b", i64ptr(150), 20},
		{26, "working", "b", i64ptr(110), 0},
		{27, "working", "b", i64ptr(120), 10},
		{28, "working", "b", nil, 0},
		{29, "idle", "b", i64ptr(150), 0},
	} {
		body, err := json.Marshal(agyStatusLineInput{
			ConversationID: step.conversation, AgentState: step.state, Model: model,
			ContextWindow: &agyStatusLineContext{TotalOutputTokens: step.total}, TerminalWidth: 60,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		now := start.Add(time.Duration(step.second) * time.Second)
		if err := runAGYStatusLine(t.Context(), args, bytes.NewReader(body), &out, nil, func() time.Time { return now }); err != nil {
			t.Fatal(err)
		}
		footer := ansi.Strip(out.String())
		want := formatCompactTokenCount(step.wantTPS) + " TPS"
		if step.wantTPS == 0 && strings.Contains(footer, " TPS") ||
			step.wantTPS > 0 && !strings.Contains(footer, want) {
			t.Fatalf("at %ds: expected TPS %d, got %q", step.second, step.wantTPS, footer)
		}
	}
}

func TestAGYStatusLineCacheHitRateEdgeCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		input      agyStatusLineInput
		wantAvail  bool
		wantPct    float64
		wantReason string
	}{
		{
			name: "gemini valid hit rate",
			input: agyStatusLineInput{
				AgentState: "idle",
				Model:      &agyStatusLineModel{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 200, CacheReadInputTokens: 800, CacheCreationInputTokens: 0},
				},
			},
			wantAvail: true,
			wantPct:   80.0,
		},
		{
			name: "claude valid hit rate",
			input: agyStatusLineInput{
				AgentState: "idle",
				Model:      &agyStatusLineModel{ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 100, CacheReadInputTokens: 300, CacheCreationInputTokens: 0},
				},
			},
			wantAvail: true,
			wantPct:   75.0,
		},
		{
			name: "gpt-oss valid hit rate",
			input: agyStatusLineInput{
				AgentState: "idle",
				Model:      &agyStatusLineModel{ID: "gpt-oss-120b", DisplayName: "GPT-OSS 120B"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 50, CacheReadInputTokens: 50, CacheCreationInputTokens: 0},
				},
			},
			wantAvail: true,
			wantPct:   50.0,
		},
		{
			name: "cache creation active returns unavailable",
			input: agyStatusLineInput{
				AgentState: "idle",
				Model:      &agyStatusLineModel{ID: "claude-sonnet-4-5"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 100, CacheReadInputTokens: 900, CacheCreationInputTokens: 250},
				},
			},
			wantAvail:  false,
			wantReason: "cache_creation_active",
		},
		{
			name: "unsupported model family returns unavailable",
			input: agyStatusLineInput{
				AgentState: "idle",
				Model:      &agyStatusLineModel{ID: "gpt-4o", DisplayName: "GPT-4o"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 100, CacheReadInputTokens: 900, CacheCreationInputTokens: 0},
				},
			},
			wantAvail:  false,
			wantReason: "unsupported_model_family",
		},
		{
			name: "nil model returns unavailable",
			input: agyStatusLineInput{
				AgentState: "idle",
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 100, CacheReadInputTokens: 900, CacheCreationInputTokens: 0},
				},
			},
			wantAvail:  false,
			wantReason: "unsupported_model_family",
		},
		{
			name: "busy working zero cache read returns unavailable",
			input: agyStatusLineInput{
				AgentState: "working",
				Model:      &agyStatusLineModel{ID: "gemini-2.5-pro"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 400, CacheReadInputTokens: 0, CacheCreationInputTokens: 0},
				},
			},
			wantAvail:  false,
			wantReason: "busy_zero_read",
		},
		{
			name: "busy tool_use zero cache read returns unavailable",
			input: agyStatusLineInput{
				AgentState: "tool_use",
				Model:      &agyStatusLineModel{ID: "claude-opus-4-6"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 400, CacheReadInputTokens: 0, CacheCreationInputTokens: 0},
				},
			},
			wantAvail:  false,
			wantReason: "busy_zero_read",
		},
		{
			name: "busy state with positive cache read succeeds",
			input: agyStatusLineInput{
				AgentState: "working",
				Model:      &agyStatusLineModel{ID: "gemini-2.5-pro"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 250, CacheReadInputTokens: 750, CacheCreationInputTokens: 0},
				},
			},
			wantAvail: true,
			wantPct:   75.0,
		},
		{
			name: "zero denominator returns unavailable",
			input: agyStatusLineInput{
				AgentState: "idle",
				Model:      &agyStatusLineModel{ID: "gemini-2.5-pro"},
				ContextWindow: &agyStatusLineContext{
					CurrentUsage: &agyStatusLineCurrentUsage{InputTokens: 0, CacheReadInputTokens: 0, CacheCreationInputTokens: 0},
				},
			},
			wantAvail:  false,
			wantReason: "zero_denominator",
		},
		{
			name: "missing current usage returns unavailable",
			input: agyStatusLineInput{
				AgentState:    "idle",
				Model:         &agyStatusLineModel{ID: "gemini-2.5-pro"},
				ContextWindow: &agyStatusLineContext{UsedPercentage: f64ptr(40)},
			},
			wantAvail:  false,
			wantReason: "no_current_usage",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := computeAGYCacheMetrics(tc.input)
			if got.Available != tc.wantAvail {
				t.Fatalf("Available = %v, want %v (reason=%q)", got.Available, tc.wantAvail, got.UnavailableReason)
			}
			if tc.wantAvail {
				if got.HitRatePercent == nil || *got.HitRatePercent != tc.wantPct {
					t.Fatalf("HitRatePercent = %v, want %v", got.HitRatePercent, tc.wantPct)
				}
				if got.UnavailableReason != "" {
					t.Fatalf("unexpected UnavailableReason %q", got.UnavailableReason)
				}
			} else {
				if got.HitRatePercent != nil {
					t.Fatalf("expected nil HitRatePercent when unavailable, got %v", *got.HitRatePercent)
				}
				if got.UnavailableReason != tc.wantReason {
					t.Fatalf("UnavailableReason = %q, want %q", got.UnavailableReason, tc.wantReason)
				}
				if s := formatAGYCacheSummary(got, false); s != "--" {
					t.Fatalf("compact unavailable summary = %q, want \"--\"", s)
				}
			}
		})
	}
}

func TestAGYStatusLineNoCacheCarryOverAcrossTurns(t *testing.T) {
	stateRoot := t.TempDir()
	ws, sid, run := "ws-1", "0123456789abcdef0123456789abcdef", "run-token-1"
	now := func() time.Time { return time.Date(2026, 11, 27, 6, 0, 0, 0, time.UTC) }

	// Turn 1: valid 80% cache hit rate (200 uncached + 800 cached = 1000 input).
	turn1 := `{"conversation_id":"conv-1","agent_state":"idle","model":{"id":"gemini-2.5-pro","display_name":"Gemini 2.5 Pro"},"context_window":{"total_input_tokens":1000,"total_output_tokens":50,"used_percentage":35,"context_window_size":200000,"current_usage":{"input_tokens":200,"cache_read_input_tokens":800,"cache_creation_input_tokens":0}}}`
	var out1 bytes.Buffer
	if err := runAGYStatusLine(context.Background(), []string{"--state-dir", stateRoot, "--workspace", ws, "--session", sid, "--run", run}, strings.NewReader(turn1), &out1, &bytes.Buffer{}, now); err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	plain1 := ansi.Strip(out1.String())
	if !strings.Contains(plain1, "cache 80%") {
		t.Fatalf("turn 1 output missing cache 80%%: %q", plain1)
	}

	// Turn 2: cache creation active (200 uncached + 100 write + 800 cached = 1100 input).
	// Single-turn cache MUST NOT carry over 80% (Available=false, reason=cache_creation_active),
	// while Overall session cache updates to (800+800)/(1000+1100) = 1600/2100 = 76%.
	turn2 := `{"conversation_id":"conv-1","agent_state":"idle","model":{"id":"gemini-2.5-pro","display_name":"Gemini 2.5 Pro"},"context_window":{"total_input_tokens":2100,"total_output_tokens":110,"used_percentage":42,"context_window_size":200000,"current_usage":{"input_tokens":200,"cache_read_input_tokens":800,"cache_creation_input_tokens":100}}}`
	var out2 bytes.Buffer
	if err := runAGYStatusLine(context.Background(), []string{"--state-dir", stateRoot, "--workspace", ws, "--session", sid, "--run", run}, strings.NewReader(turn2), &out2, &bytes.Buffer{}, now); err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}
	plain2 := ansi.Strip(out2.String())
	if !strings.Contains(plain2, "cache 76%") || strings.Contains(plain2, "cache 80%") {
		t.Fatalf("turn 2 did not compute overall 76%% or carried over stale 80%%: %q", plain2)
	}
	snap, err := readAGYStatusSnapshot(stateRoot, ws, sid, run)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if snap.Cache.Available || snap.Cache.HitRatePercent != nil || snap.Cache.UnavailableReason != "cache_creation_active" {
		t.Fatalf("snapshot did not clear previous single-turn cache rate: %+v", snap.Cache)
	}
	if !snap.Cache.OverallAvailable || snap.Cache.OverallHitRatePercent == nil || int(math.Round(*snap.Cache.OverallHitRatePercent)) != 76 {
		t.Fatalf("snapshot missing overall 76%% cache rate: %+v", snap.Cache)
	}
}

func TestAGYStatusLineQuotaBucketsColorTiersNoColorAndASCII(t *testing.T) {
	snap := agyStatusSnapshot{
		SchemaVersion: agyStatusSnapshotSchemaVersion,
		Model:         &agyStatusLineModel{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro"},
		Context:       &agyContextSnapshot{UsedPercentage: f64ptr(42.4), ContextWindowSize: 200000},
		Cache:         agyCacheSnapshot{Available: true, HitRatePercent: f64ptr(85)},
		Quota: map[string]agyQuotaBucket{
			"a-high":   {RemainingFraction: f64ptr(0.70)},
			"b-mid":    {RemainingFraction: f64ptr(0.69)},
			"c-midlow": {RemainingFraction: f64ptr(0.30)},
			"d-low":    {RemainingFraction: f64ptr(0.29)},
			"e-amount": {RemainingAmount: f64ptr(450), Unit: "credits"},
			"f-raw":    {RemainingAmount: f64ptr(12.5)},
			"g-off":    {Disabled: true},
		},
	}

	colored := renderAGYStatusLine(snap, 0, false, false)
	coloredPlain := ansi.Strip(colored)
	for _, wantPlain := range []string{
		"Gemini 2.5 Pro",
		"ctx 42% (200k)",
		"cache 85%",
		"a-high 70%",
		"b-mid 69%",
		"c-midlow 30%",
		"d-low 29%",
		"e-amount 450 credits",
		"f-raw 12.5",
		"g-off disabled",
	} {
		if !strings.Contains(coloredPlain, wantPlain) {
			t.Fatalf("colored plain output missing %q in:\n%q", wantPlain, coloredPlain)
		}
	}
	for _, wantRGB := range []string{
		"\x1b[38;2;" + agyRGBHealthy + "m70%\x1b[0m",
		"\x1b[38;2;" + agyRGBModeAuto + "m69%\x1b[0m",
		"\x1b[38;2;" + agyRGBModeAuto + "m30%\x1b[0m",
		"\x1b[38;2;" + agyRGBCritical + "m29%\x1b[0m",
		"\x1b[38;2;" + agyRGBSep + "mdisabled\x1b[0m",
	} {
		if !strings.Contains(colored, wantRGB) {
			t.Fatalf("colored output missing RGB tier %q in:\n%q", wantRGB, colored)
		}
	}
	if strings.Contains(coloredPlain, "450%") || strings.Contains(coloredPlain, "12.5%") {
		t.Fatalf("remaining_amount was coerced to percentage: %q", coloredPlain)
	}

	// NO_COLOR: zero ANSI escape sequences.
	noColor := renderAGYStatusLine(snap, 0, true, false)
	if strings.Contains(noColor, "\x1b[") {
		t.Fatalf("NO_COLOR output still contains ANSI escapes: %q", noColor)
	}
	if !strings.Contains(noColor, "e-amount 450 credits") || !strings.Contains(noColor, "a-high 70%") {
		t.Fatalf("NO_COLOR output missing expected metrics: %q", noColor)
	}

	// AGENT_HARBOR_ASCII=1 at 60 cols: pure ASCII, wraps cleanly across lines without losing tail fields!
	asciiOut := renderAGYStatusLine(snap, 60, true, true)
	if strings.Contains(asciiOut, "\x1b[") || strings.Contains(asciiOut, "·") || strings.Contains(asciiOut, "…") {
		t.Fatalf("ASCII output contains non-ASCII or ANSI escapes: %q", asciiOut)
	}
	if !strings.Contains(asciiOut, " | ") || !strings.Contains(asciiOut, "g-off disabled") {
		t.Fatalf("ASCII wrapped output missing ASCII separator or tail bucket: %q", asciiOut)
	}
}

func TestAGYStatusSnapshotAtomic0600AllowlistAndCrossRunIsolation(t *testing.T) {
	stateRoot := t.TempDir()
	ws1, ws2 := "ws-alpha", "ws-beta"
	sid1, sid2 := "11111111111111111111111111111111", "22222222222222222222222222222222"
	run1, run2 := "run-aaa", "run-bbb"

	// Include forbidden fields (transcript, messages, prompts, tokens, cookies, API keys).
	payload := `{
		"session_id": "conv-alias-42",
		"conversation_title": "Ship M2 statusLine",
		"transcript_path": "/tmp/secret-transcript-file.jsonl",
		"messages": [{"role":"user","text":"TOP_SECRET_PROMPT_TEXT"}],
		"prompt": "SECRET_USER_PROMPT",
		"oauth_token": "ya29.SECRET_OAUTH_TOKEN",
		"access_token": "SECRET_ACCESS_TOKEN",
		"api_key": "AIzaSySECRET_API_KEY",
		"cookie": "SID=SECRET_COOKIE_VALUE",
		"version": "1.5.18",
		"product": "antigravity",
		"agent_state": "idle",
		"email": "dev@example.com",
		"plan_tier": "Pro",
		"model": {"id":"gemini-2.5-pro","display_name":"Gemini 2.5 Pro","effort":"high"},
		"context_window": {"used_percentage":55.5,"context_window_size":1000000,"current_usage":{"input_tokens":300,"cache_read_input_tokens":700,"cache_creation_input_tokens":0}},
		"quota": {"gemini-weekly":{"remaining_fraction":0.9378,"reset_time":"2026-07-06T07:50:32Z","reset_in_seconds":560580}}
	}`

	var stdout bytes.Buffer
	if err := runAGYStatusLine(context.Background(), []string{"--state-dir", stateRoot, "--workspace", ws1, "--session", sid1, "--run", run1}, strings.NewReader(payload), &stdout, &bytes.Buffer{}, func() time.Time {
		return time.Date(2026, 11, 27, 6, 15, 0, 0, time.UTC)
	}); err != nil {
		t.Fatalf("runAGYStatusLine failed: %v", err)
	}

	path, err := agyStatusSnapshotPath(stateRoot, ws1, sid1, run1)
	if err != nil {
		t.Fatalf("snapshot path: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat snapshot: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("snapshot file mode = %o, want 0600", info.Mode().Perm())
	}
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read raw snapshot: %v", err)
	}
	rawText := string(rawBytes)
	for _, forbidden := range []string{
		"transcript_path",
		"secret-transcript-file",
		"TOP_SECRET_PROMPT_TEXT",
		"SECRET_USER_PROMPT",
		"SECRET_OAUTH_TOKEN",
		"SECRET_ACCESS_TOKEN",
		"SECRET_API_KEY",
		"SECRET_COOKIE_VALUE",
		"messages",
		"oauth_token",
	} {
		if strings.Contains(rawText, forbidden) {
			t.Fatalf("snapshot leaked forbidden field/value %q:\n%s", forbidden, rawText)
		}
	}

	snap, err := readAGYStatusSnapshot(stateRoot, ws1, sid1, run1)
	if err != nil {
		t.Fatalf("readAGYStatusSnapshot failed: %v", err)
	}
	if snap.ConversationID != "conv-alias-42" || snap.ConversationTitle != "Ship M2 statusLine" || snap.Email != "dev@example.com" || snap.PlanTier != "Pro" {
		t.Fatalf("unexpected snapshot fields: %+v", snap)
	}
	// Cross-run, cross-session, and cross-workspace isolation.
	if _, err := readAGYStatusSnapshot(stateRoot, ws1, sid1, run2); err == nil {
		t.Fatal("expected cross-run read to fail")
	}
	if _, err := readAGYStatusSnapshot(stateRoot, ws1, sid2, run1); err == nil {
		t.Fatal("expected cross-session read to fail")
	}
	if _, err := readAGYStatusSnapshot(stateRoot, ws2, sid1, run1); err == nil {
		t.Fatal("expected cross-workspace read to fail")
	}
}

func TestAGYStatusLineUserChainingAndNonMutation(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	stateRoot := t.TempDir()

	// Write a pre-existing global settings.json with a custom statusLine command.
	userSettingsDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(userSettingsDir, 0700); err != nil {
		t.Fatal(err)
	}
	userSettingsPath := filepath.Join(userSettingsDir, "settings.json")
	captureFile := filepath.Join(t.TempDir(), "chained-stdin.json")
	userCmd := "cat > " + shellQuote(captureFile) + " && printf '\\033[36mUSER-LINE-1\\033[0m\\nUSER-LINE-2\\n'"
	origJSON, err := json.Marshal(map[string]any{
		"theme": "dark",
		"statusLine": map[string]any{
			"type":               "command",
			"command":            userCmd,
			"padding":            2,
			"stack_with_default": true,
			"enabled":            true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userSettingsPath, origJSON, 0600); err != nil {
		t.Fatal(err)
	}
	origHash := sha256.Sum256(origJSON)

	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	sess := session{
		ID:               "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		CLI:              agyClient,
		WorkingDirectory: project,
		Profile:          &profileBinding{WorkspaceID: "ws-chain", ProfileID: "p1", Client: agyClient, EnvironmentID: "e1"},
	}
	settingsJSON, err := buildAGYStatusLineSettingsFor("/usr/local/bin/ah", stateRoot, sess, "run-chain-1", env)
	if err != nil {
		t.Fatalf("buildAGYStatusLineSettingsFor failed: %v", err)
	}
	// Verify global settings.json was NEVER mutated.
	afterBytes, err := os.ReadFile(userSettingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(afterBytes) != origHash {
		t.Fatal("buildAGYStatusLineSettingsFor modified user settings.json")
	}

	var parsed struct {
		StatusLine struct {
			Type             string `json:"type"`
			Command          string `json:"command"`
			Enabled          bool   `json:"enabled"`
			Padding          int    `json:"padding"`
			StackWithDefault bool   `json:"stack_with_default"`
		} `json:"statusLine"`
	}
	if err := json.Unmarshal([]byte(settingsJSON), &parsed); err != nil {
		t.Fatalf("settings JSON invalid: %v (%s)", err, settingsJSON)
	}
	if parsed.StatusLine.Type != "command" || !parsed.StatusLine.Enabled || parsed.StatusLine.Padding != 2 || !parsed.StatusLine.StackWithDefault {
		t.Fatalf("did not preserve user statusLine options: %+v", parsed.StatusLine)
	}
	if !strings.Contains(parsed.StatusLine.Command, "--chain") {
		t.Fatalf("expected --chain in generated statusLine command: %q", parsed.StatusLine.Command)
	}

	// Execute _agy-statusline with --chain and verify snapshot recorded + exact stdin forwarded + exact stdout preserved.
	rawPayload := `{"conversation_id":"conv-chain-9","conversation_title":"Chain Title","custom_user_field":"KEEP-EXACT-BYTES","model":{"id":"claude-sonnet-4-5","display_name":"Claude Sonnet 4.5"},"context_window":{"used_percentage":25,"context_window_size":200000,"current_usage":{"input_tokens":100,"cache_read_input_tokens":900,"cache_creation_input_tokens":0}}}`
	var out bytes.Buffer
	if err := runAGYStatusLine(context.Background(), []string{
		"--state-dir", stateRoot,
		"--workspace", "ws-chain",
		"--session", sess.ID,
		"--run", "run-chain-1",
		"--chain", userCmd,
	}, strings.NewReader(rawPayload), &out, &bytes.Buffer{}, nil); err != nil {
		t.Fatalf("runAGYStatusLine with chain failed: %v", err)
	}
	if out.String() != "\x1b[36mUSER-LINE-1\x1b[0m\nUSER-LINE-2\n" {
		t.Fatalf("chained output not preserved verbatim: %q", out.String())
	}
	forwarded, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatalf("chained command did not receive stdin: %v", err)
	}
	if string(forwarded) != rawPayload {
		t.Fatalf("chained stdin altered:\ngot:  %q\nwant: %q", string(forwarded), rawPayload)
	}
	snap, err := readAGYStatusSnapshot(stateRoot, "ws-chain", sess.ID, "run-chain-1")
	if err != nil {
		t.Fatalf("snapshot not recorded before chaining: %v", err)
	}
	if snap.ConversationID != "conv-chain-9" || !snap.Cache.Available || *snap.Cache.HitRatePercent != 90.0 {
		t.Fatalf("unexpected chained snapshot: %+v", snap)
	}

	// Project .gemini/settings.json with enabled:false overrides global statusLine and disables chaining.
	projSettingsDir := filepath.Join(project, ".gemini")
	if err := os.MkdirAll(projSettingsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projSettingsDir, "settings.json"), []byte(`{"statusLine":{"command":"echo should-not-chain","enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	disabledSettings, err := buildAGYStatusLineSettingsFor("/usr/local/bin/ah", stateRoot, sess, "run-chain-2", env)
	if err != nil {
		t.Fatalf("buildAGYStatusLineSettingsFor (disabled user) failed: %v", err)
	}
	if strings.Contains(disabledSettings, "--chain") || strings.Contains(disabledSettings, "should-not-chain") {
		t.Fatalf("disabled user statusLine should not be chained: %s", disabledSettings)
	}
}

func TestAGYSessionsPreviewDetailsAndMismatchWarning(t *testing.T) {
	prevProfile := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = prevProfile })
	t.Setenv("AGENT_HARBOR_ASCII", "")
	// Ensure NO_COLOR is unset for color tier check.
	origNoColor, hadNoColor := os.LookupEnv("NO_COLOR")
	_ = os.Unsetenv("NO_COLOR")
	t.Cleanup(func() {
		if hadNoColor {
			_ = os.Setenv("NO_COLOR", origNoColor)
		}
	})

	now := time.Now().UTC().Add(-2 * time.Minute)
	snap := &agyStatusSnapshot{
		SchemaVersion:     agyStatusSnapshotSchemaVersion,
		WorkspaceID:       "ws-ui",
		SessionID:         "33333333333333333333333333333333",
		RunToken:          "run-ui-1",
		UpdatedAt:         now,
		ConversationID:    "conv-different-999",
		ConversationTitle: "Live AGY Session",
		Model:             &agyStatusLineModel{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro", Effort: "high"},
		Context:           &agyContextSnapshot{UsedPercentage: f64ptr(48.2), ContextWindowSize: 200000},
		Cache:             agyCacheSnapshot{Available: false, UnavailableReason: "cache_creation_active"},
		Quota: map[string]agyQuotaBucket{
			"gemini-weekly":      {RemainingFraction: f64ptr(0.82), ResetInSeconds: i64ptr(172800)},
			"enterprise-credits": {RemainingAmount: f64ptr(320), Unit: "credits"},
		},
		Email:      "user@example.com",
		PlanTier:   "Enterprise",
		AgentState: "idle",
	}
	savedRef := herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "conv-saved-111"}
	view := sessionView{
		session: session{
			Version:          3,
			ID:               snap.SessionID,
			Name:             "Live AGY Session",
			WorkingDirectory: "/tmp/demo-project",
			CLI:              agyClient,
			Mode:             "local",
			RunToken:         snap.RunToken,
			Recovery:         "ready",
			Started:          true,
			Conversation: &conversationEvidence{
				Reference:  savedRef,
				Provenance: "herdr-pane-observation",
				Status:     "observed",
				RunToken:   snap.RunToken,
			},
		},
		Running:   true,
		Status:    "Idle",
		Runtime:   runtimeObservation{Presence: "observed", Activity: "idle", Associated: true},
		AGYStatus: snap,
	}

	// Mismatch warning must surface as Review without overwriting saved reference.
	if mismatch := agyStatusConversationMismatch(view); !strings.Contains(mismatch, "differs from saved") {
		t.Fatalf("expected mismatch warning, got %q", mismatch)
	}
	if badge, role := sessionStatusBadge(view); badge != "Review" || role != "warn" {
		t.Fatalf("expected Review/warn badge on mismatch, got %q/%q", badge, role)
	}
	if view.Conversation.Reference.Value != "conv-saved-111" {
		t.Fatalf("saved conversation reference was overwritten: %+v", view.Conversation.Reference)
	}

	// Wide right-pane preview includes model, Context %, Cache --, both quota types, updated time, and mismatch warning.
	m := newHarborModel(&fakeApplicationService{Sessions: []sessionView{view}})
	m.sessions = []sessionView{view}
	m.width, m.height = 120, 35
	header := cleanUI(strings.Join(m.previewHeaderContext(view, 75, false), "\n"))
	for _, want := range []string{"Gemini 2.5 Pro", "Ctx 48%", "Cache --", "Gemini 7d 82%", "enterprise-credits 320 credits", "2m ago", "differs from saved"} {
		if !strings.Contains(header, want) {
			t.Fatalf("wide preview header missing %q:\n%s", want, header)
		}
	}
	if strings.Contains(header, "320%") {
		t.Fatalf("wide preview coerced remaining_amount to percentage:\n%s", header)
	}

	// Details view includes ANTIGRAVITY STATUS section with all telemetry + unavailable reason + mismatch warning.
	details := cleanUI(m.details(view))
	for _, want := range []string{
		"ANTIGRAVITY STATUS",
		"Gemini 2.5 Pro (gemini-2.5-pro) · effort high",
		"48.2% of 200k window",
		"-- (cache creation active)",
		"Quota Gemini 7d",
		"82%",
		"resets in 1d 23h",
		"Quota (enterprise-credits)",
		"320 credits",
		"user@example.com · Enterprise",
		"conv-different-999",
		"Status updated",
		"Status mismatch:",
	} {
		if !strings.Contains(details, want) {
			t.Fatalf("Details missing %q:\n%s", want, details)
		}
	}
	// Saved upstream reference must remain intact in Details too.
	if !strings.Contains(details, "conv-saved-111") {
		t.Fatalf("Details lost original saved reference:\n%s", details)
	}
}

func TestAGYStatusLineRealFourBucketsEpochZeroAndActiveModelGroup(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 27, 6, 41, 0, 0, time.UTC)
	quota := map[string]agyQuotaBucket{
		"3p-5h": {
			RemainingFraction: f64ptr(1),
			ResetTime:         "1970-01-01T00:00:00Z",
			ResetInSeconds:    i64ptr(0),
		},
		"3p-weekly": {
			RemainingFraction: f64ptr(1),
			ResetTime:         "1970-01-01T00:00:00Z",
			ResetInSeconds:    i64ptr(0),
		},
		"gemini-5h": {
			RemainingFraction: f64ptr(0.9562347),
			ResetTime:         "2026-11-27T10:50:17Z",
			ResetInSeconds:    i64ptr(14929),
		},
		"gemini-weekly": {
			RemainingFraction: f64ptr(0.92313814),
			ResetTime:         "2026-12-03T13:51:33Z",
			ResetInSeconds:    i64ptr(544205),
		},
	}

	// Zero-epoch reset_time ("1970-01-01T00:00:00Z") MUST NOT render as Jan 1 reset date.
	if got := formatAGYQuotaResetAt(quota["3p-5h"], now, now); got != "" {
		t.Fatalf("3p-5h epoch-zero reset formatted as %q, want empty", got)
	}
	if !agyQuotaIsFullAvailable(quota["3p-5h"], now, now) {
		t.Fatal("expected 3p-5h at 100% with epoch-zero reset_time to be Quota available")
	}
	if got := formatAGYQuotaResetAt(quota["gemini-5h"], now, now); got != "resets in 4h 9m" {
		t.Fatalf("gemini-5h reset = %q, want %q", got, "resets in 4h 9m")
	}
	if got := formatAGYQuotaResetAt(quota["gemini-weekly"], now, now); got != "resets in 6d 7h" {
		t.Fatalf("gemini-weekly reset = %q, want %q", got, "resets in 6d 7h")
	}

	// Dynamic countdown from reset_time advances accurately 1 hour later.
	if got := formatAGYQuotaResetAt(quota["gemini-5h"], now, now.Add(time.Hour)); got != "resets in 3h 9m" {
		t.Fatalf("gemini-5h reset 1h later = %q, want %q", got, "resets in 3h 9m")
	}

	// Active Gemini model -> statusLine focuses on Gemini 5h/7d (no 3P noise on single line).
	geminiSnap := agyStatusSnapshot{
		SchemaVersion: agyStatusSnapshotSchemaVersion,
		UpdatedAt:     now,
		Model:         &agyStatusLineModel{ID: "Gemini 4 Neon (High)", DisplayName: "Gemini 4 Neon (High)", Effort: "high"},
		Context:       &agyContextSnapshot{UsedPercentage: f64ptr(14.2), ContextWindowSize: 1000000},
		Cache:         agyCacheSnapshot{Available: true, HitRatePercent: f64ptr(80)},
		Quota:         quota,
	}
	geminiLine := renderAGYStatusLine(geminiSnap, 0, true, false)
	if !strings.Contains(geminiLine, "Gemini 4 Neon · high") || !strings.Contains(geminiLine, "gemini 5h 96% / 7d 92% left") {
		t.Fatalf("Gemini statusLine missing active group summary: %q", geminiLine)
	}
	if strings.Contains(geminiLine, "claude/gpt") || strings.Contains(geminiLine, "3p-") {
		t.Fatalf("Gemini statusLine should prioritize active model group only: %q", geminiLine)
	}

	// Active Claude model -> statusLine focuses on Claude/GPT 5h/7d.
	claudeSnap := geminiSnap
	claudeSnap.Model = &agyStatusLineModel{ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6"}
	claudeLine := renderAGYStatusLine(claudeSnap, 0, true, false)
	if !strings.Contains(claudeLine, "claude/gpt 5h 100% / 7d 100% left") {
		t.Fatalf("Claude statusLine missing active group summary: %q", claudeLine)
	}
	if strings.Contains(claudeLine, "gemini 5h") {
		t.Fatalf("Claude statusLine should prioritize Claude/GPT group only: %q", claudeLine)
	}

	// Sessions preview: collapsed shows active group; expanded (o) shows BOTH groups!
	m := newHarborModel(&fakeApplicationService{})
	view := sessionView{session: session{CLI: agyClient, Mode: "local", Name: "Real Quota"}, AGYStatus: &geminiSnap}
	collapsed := cleanUI(strings.Join(m.previewAGYStatus(&geminiSnap, 75, false), "\n"))
	if !strings.Contains(collapsed, "Gemini 5h 96% 7d 92%") || strings.Contains(collapsed, "Claude/GPT") {
		t.Fatalf("collapsed preview unexpected:\n%s", collapsed)
	}
	expanded := cleanUI(strings.Join(m.previewAGYStatus(&geminiSnap, 75, true), "\n"))
	if !strings.Contains(expanded, "Gemini 5h 96% 7d 92%") || !strings.Contains(expanded, "Claude/GPT 5h 100% 7d 100%") {
		t.Fatalf("expanded preview should show both groups:\n%s", expanded)
	}
	details := cleanUI(m.details(view))
	if strings.Contains(details, "Jan 1") {
		t.Fatalf("Details leaked epoch-zero Jan 1 reset time:\n%s", details)
	}
	for _, want := range []string{"Quota Gemini 5h", "Quota Gemini 7d", "Quota Claude & GPT 5h", "Quota Claude & GPT 7d", "Quota available"} {
		if !strings.Contains(details, want) {
			t.Fatalf("Details missing %q:\n%s", want, details)
		}
	}
}

func TestAGYAutoTitleSyncManualRenameLockAndMismatchGuard(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	stateRoot := filepath.Join(t.TempDir(), "state")
	project := t.TempDir()
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)

	// Fake Herdr unix socket handling pane.get, pane.process_info, tab.get, pane.rename, tab.rename.
	sockDir, err := os.MkdirTemp("/tmp", "ah-wf-agytitle-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "herdr.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var paneLabel, tabLabel string
	var renameCount int
	var fgPGID int
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if json.NewDecoder(c).Decode(&req) != nil {
					return
				}
				mu.Lock()
				var res any
				switch req.Method {
				case "pane.get":
					res = map[string]any{
						"pane": map[string]any{
							"pane_id":      "w1:p1",
							"tab_id":       "w1:t1",
							"label":        paneLabel,
							"agent":        agyClient,
							"terminal_id":  "term-1",
							"workspace_id": "ws-herdr",
						},
					}
				case "pane.process_info":
					res = map[string]any{
						"process_info": map[string]any{
							"pane_id":                     "w1:p1",
							"foreground_process_group_id": fgPGID,
						},
					}
				case "tab.get":
					res = map[string]any{"tab": map[string]any{"tab_id": "w1:t1", "label": tabLabel}}
				case "pane.rename":
					paneLabel, _ = req.Params["label"].(string)
					renameCount++
					res = map[string]any{"ok": true}
				case "tab.rename":
					tabLabel, _ = req.Params["label"].(string)
					renameCount++
					res = map[string]any{"ok": true}
				}
				mu.Unlock()
				_ = json.NewEncoder(c).Encode(map[string]any{"id": req.ID, "result": res})
			}(conn)
		}
	}()

	runToken := "run-agy-title-1"
	binding := profileBinding{
		WorkspaceID:   "ws-agy-1",
		ProfileID:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Client:        agyClient,
		EnvironmentID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}
	wrongPGID := startSessionProcessGroupFixture(t, t.TempDir(), map[string]string{
		"AH_SESSION_RUN_TOKEN":   "wrong-token",
		"AH_PROFILE_WORKSPACE":   binding.WorkspaceID,
		"AH_PROFILE_ID":          binding.ProfileID,
		"AH_PROFILE_ENVIRONMENT": binding.EnvironmentID,
	})
	goodPGID := startSessionProcessGroupFixture(t, t.TempDir(), map[string]string{
		"AH_SESSION_RUN_TOKEN":   runToken,
		"AH_PROFILE_WORKSPACE":   binding.WorkspaceID,
		"AH_PROFILE_ID":          binding.ProfileID,
		"AH_PROFILE_ENVIRONMENT": binding.EnvironmentID,
	})
	mu.Lock()
	fgPGID = wrongPGID
	mu.Unlock()

	sid := "44444444444444444444444444444444"
	sess := session{
		Version:             3,
		ID:                  sid,
		CLI:                 agyClient,
		Mode:                "local",
		WorkingDirectory:    project,
		Name:                "project · local",
		AutoNamePending:     true,
		AutoNameSync:        true,
		RunToken:            runToken,
		ProcessGroup:        wrongPGID,
		Profile:             &binding,
		HerdrPane:           "w1:p1",
		HerdrTab:            "w1:t1",
		HerdrSocket:         socket,
		HerdrSocketIdentity: socketIdentity(socket),
		Recovery:            "needs_id",
		Started:             true,
		CreatedAt:           time.Now().UTC(),
	}
	if err := withSessions(func(all []session) ([]session, error) { return append(all, sess), nil }); err != nil {
		t.Fatal(err)
	}

	writeSnap := func(convID, title string) {
		snap := agyStatusSnapshot{
			SchemaVersion:     agyStatusSnapshotSchemaVersion,
			WorkspaceID:       binding.WorkspaceID,
			SessionID:         sid,
			RunToken:          runToken,
			UpdatedAt:         time.Now().UTC(),
			ConversationID:    convID,
			ConversationTitle: title,
		}
		if err := writeAGYStatusSnapshot(stateRoot, snap); err != nil {
			t.Fatalf("write snapshot: %v", err)
		}
	}

	// 1. Unverified foreground run (mismatched process token) must NOT sync title.
	writeSnap("conv-title-1", "Should Not Apply")
	captureAutomaticSessionName(sid, runToken)
	got, err := getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	renames1 := renameCount
	mu.Unlock()
	if got.Name != "project · local" || renames1 != 0 {
		t.Fatalf("unverified run unexpectedly renamed session: %+v (renames=%d)", got, renames1)
	}

	// 2. Verified foreground run syncs conversation_title and NEVER sets Conversation/Recovery.
	mu.Lock()
	fgPGID = goodPGID
	mu.Unlock()
	if err := withSessions(func(all []session) ([]session, error) {
		all[0].ProcessGroup = goodPGID
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	writeSnap("conv-title-1", "First AGY Title")
	captureAutomaticSessionName(sid, runToken)
	got, err = getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	pLabel, tLabel := paneLabel, tabLabel
	mu.Unlock()
	if got.Name != "First AGY Title" || got.AutoNamePending || !got.AutoNameSync || pLabel != "First AGY Title" || tLabel != "First AGY Title" {
		t.Fatalf("verified AGY auto-title sync failed: %+v pane=%q tab=%q", got, pLabel, tLabel)
	}
	if got.Conversation != nil || got.Recovery != "needs_id" {
		t.Fatalf("auto-title unexpectedly supplied recovery identity: conv=%+v recovery=%q", got.Conversation, got.Recovery)
	}

	// 3. Subsequent title update follows while AutoNameSync is true.
	writeSnap("conv-title-1", "Updated AGY Title")
	captureAutomaticSessionName(sid, runToken)
	got, err = getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	pLabel, tLabel = paneLabel, tabLabel
	mu.Unlock()
	if got.Name != "Updated AGY Title" || pLabel != "Updated AGY Title" || tLabel != "Updated AGY Title" {
		t.Fatalf("subsequent AGY auto-title update failed: %+v", got)
	}

	// 4. Conversation ID mismatch against saved reference refuses auto-title sync.
	if err := withSessions(func(all []session) ([]session, error) {
		all[0].Conversation = &conversationEvidence{
			Reference: herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "conv-saved-exact"},
			Status:    "observed",
			RunToken:  runToken,
		}
		all[0].Recovery = "ready"
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	writeSnap("conv-other-mismatch", "Mismatch Title Ignored")
	captureAutomaticSessionName(sid, runToken)
	got, err = getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Updated AGY Title" || got.Conversation.Reference.Value != "conv-saved-exact" {
		t.Fatalf("mismatch allowed title sync or overwrote saved reference: %+v", got)
	}

	// 5. Manual rename locks AutoNameSync permanently.
	if err := renameSession(sid, "My Manual Name"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	paneLabel, tabLabel = "My Manual Name", "My Manual Name"
	mu.Unlock()
	writeSnap("conv-saved-exact", "Auto Title After Manual")
	captureAutomaticSessionName(sid, runToken)
	got, err = getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "My Manual Name" || got.AutoNameSync || got.AutoNamePending {
		t.Fatalf("manual rename lock was not respected: %+v", got)
	}
}

func TestAGYCreateAutoNameFlagsAndLaunchSettingsInjection(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	stateRoot := filepath.Join(base, "state")
	project := filepath.Join(base, "project")
	binDir := filepath.Join(base, "bin")
	for _, dir := range []string{home, stateRoot, project, binDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}

	// Copy the current test binary as a native Mach-O/ELF agy placeholder.
	selfBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	selfBytes, err := os.ReadFile(selfBin)
	if err != nil {
		t.Fatal(err)
	}
	agyPath := filepath.Join(binDir, agyClient)
	if err := os.WriteFile(agyPath, selfBytes, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensureHome(stateRoot); err != nil {
		t.Fatal(err)
	}
	sockDir := filepath.Join(stateRoot, "herdr", "config", "herdr", "sessions", herdrSession)
	if err := os.MkdirAll(sockDir, 0700); err != nil {
		t.Fatal(err)
	}
	fakeSock := filepath.Join(sockDir, "herdr.sock")
	if len(fakeSock) >= 100 {
		ctxPath, err := managedConfigContext(stateRoot)
		if err != nil {
			t.Fatal(err)
		}
		fakeSock = filepath.Join(ctxPath, "herdr", "sessions", herdrSession, "herdr.sock")
	}
	ln, err := net.Listen("unix", fakeSock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var req struct {
					ID     string `json:"id"`
					Method string `json:"method"`
				}
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				_ = json.NewEncoder(conn).Encode(map[string]any{
					"id": req.ID,
					"result": map[string]any{
						"integrations": []map[string]any{{
							"target":    agyIntegrationTarget,
							"label":     agyLabel,
							"command":   agyClient,
							"available": true,
						}},
					},
				})
			}(c)
		}
	}()

	t.Setenv("HOME", home)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)
	t.Setenv("HERDR_SOCKET_PATH", fakeSock)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	origAdmin := agyAdminSettingsPaths
	agyAdminSettingsPaths = nil
	t.Cleanup(func() { agyAdminSettingsPaths = origAdmin })

	svc := harborService{}
	autoSess, err := svc.Create(sessionDraft{Client: agyClient, Directory: project, Connection: "local"})
	if err != nil {
		t.Fatalf("Create AGY auto-name session failed: %v", err)
	}
	if !autoSess.AutoNamePending || !autoSess.AutoNameSync {
		t.Fatalf("AGY blank-name session did not enable AutoNameSync: pending=%v sync=%v", autoSess.AutoNamePending, autoSess.AutoNameSync)
	}

	namedSess, err := svc.Create(sessionDraft{Client: agyClient, Directory: project, Connection: "local", Name: "Explicit AGY"})
	if err != nil {
		t.Fatalf("Create AGY named session failed: %v", err)
	}
	if namedSess.AutoNamePending || namedSess.AutoNameSync {
		t.Fatalf("AGY explicit-name session should not enable AutoNameSync: pending=%v sync=%v", namedSess.AutoNamePending, namedSess.AutoNameSync)
	}

	// Verify session-scoped --settings JSON has valid schema keys and does not create ~/.gemini/antigravity-cli/settings.json.
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	settingsJSON, err := buildAGYStatusLineSettings(autoSess, "run-launch-1", env)
	if err != nil {
		t.Fatalf("buildAGYStatusLineSettings failed: %v", err)
	}
	globalSettings := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	if _, err := os.Stat(globalSettings); !os.IsNotExist(err) {
		t.Fatalf("buildAGYStatusLineSettings created global settings.json: %v", err)
	}
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(settingsJSON), &rawMap); err != nil {
		t.Fatalf("invalid settings JSON: %v", err)
	}
	sl, ok := rawMap["statusLine"].(map[string]any)
	if !ok {
		t.Fatalf("missing statusLine object: %v", rawMap)
	}
	for k := range sl {
		switch k {
		case "type", "command", "enabled", "padding", "stack_with_default":
		default:
			t.Fatalf("unexpected non-schema key %q in statusLine: %v", k, sl)
		}
	}
	cmdStr, _ := sl["command"].(string)
	for _, want := range []string{"_agy-statusline", "--state-dir", "--workspace", "--session", autoSess.ID, "--run", "run-launch-1"} {
		if !strings.Contains(cmdStr, want) {
			t.Fatalf("statusLine command missing %q: %q", want, cmdStr)
		}
	}
}

func TestAGYStatusLineCommandSurvivesScriptUpgrade(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pkg := newScriptUpgradeFixture(t, root, func(version string) string {
		return "#!/bin/sh\nIFS= read -r payload\nprintf '%s\\n' " + version + " \"$@\" \"$payload\"\n"
	})
	state := filepath.Join(root, "test's workspace")
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", state)
	t.Setenv("AGENT_HARBOR_DEV_IDENTITY_EXECUTABLE", pkg.oldBin)
	pkg.installLauncher(t, state)
	s := session{ID: "session-1", CLI: agyClient, AGYOptions: &agyOptions{StatusLine: "harbor"}}
	settings, err := buildAGYStatusLineSettings(s, "run-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		StatusLine agyUserStatusLineConfig `json:"statusLine"`
	}
	if err := json.Unmarshal([]byte(settings), &payload); err != nil {
		t.Fatal(err)
	}
	check := func(version string) {
		t.Helper()
		const snapshot = `{"agent_state":"idle"}`
		cmd := exec.Command("/bin/sh", "-c", payload.StatusLine.Command)
		cmd.Env = []string{"PATH=/nonexistent"}
		cmd.Stdin = strings.NewReader(snapshot + "\n")
		out, err := cmd.CombinedOutput()
		want := strings.Join([]string{version, "_agy-statusline", "--state-dir", state,
			"--workspace", "local", "--session", "session-1", "--run", "run-1", snapshot, ""}, "\n")
		if err != nil || string(out) != want {
			t.Fatalf("status line command output = %q, %v, want %q", out, err, want)
		}
	}
	check("old")
	pkg.upgrade(t)
	check("new")
}

func TestParseAGYAnnotationTitle(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "plain ascii title",
			raw:  "title: \"Agy Feature Introduction Say Hi\"\n",
			want: "Agy Feature Introduction Say Hi",
		},
		{
			name: "utf8 chinese with other fields",
			raw:  "pinned: true\ntitle: \"排查 AGY 自动命名\"\ntags: \"harbor\"\n",
			want: "排查 AGY 自动命名",
		},
		{
			name: "prototext octal escaped utf8 chinese",
			raw:  "title: \"\\346\\216\\222\\346\\237\\245 AGY \\350\\207\\252\\345\\212\\250\\345\\221\\275\\345\\220\\215\"\n",
			want: "排查 AGY 自动命名",
		},
		{
			name: "adjacent concatenated literals and escapes",
			raw:  "# title: \"commented out\"\ntitle: \"Fix \\\"quote\\\" \" 'and \\u4e2d\\u6587'\n",
			want: "Fix \"quote\" and 中文",
		},
		{
			name: "ignores nested title and enum named title",
			raw:  "status: title\nlast_user_view_time {\n  title: \"nested\"\n  seconds: 123\n}\ntitle: \"Top Level\"\n",
			want: "Top Level",
		},
		{
			name: "nested only returns empty",
			raw:  "meta < title: \"nested\" >\n",
			want: "",
		},
		{
			name: "truncated unclosed string returns empty",
			raw:  "title: \"unclosed",
			want: "",
		},
		{
			name: "invalid escape returns empty",
			raw:  "title: \"bad\\qescape\"\n",
			want: "",
		},
		{
			name: "unbalanced brace returns empty",
			raw:  "meta { seconds: 1\ntitle: \"oops\"\n",
			want: "",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := parseAGYAnnotationTitle([]byte(tc.raw))
			if got != tc.want {
				t.Fatalf("parseAGYAnnotationTitle(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestAGYAutoTitleAnnotationFallbackAndGuards(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	stateRoot := filepath.Join(base, "state")
	project := filepath.Join(base, "project")
	agyData := filepath.Join(home, ".gemini", "antigravity-cli")
	annDir := filepath.Join(agyData, "annotations")
	for _, dir := range []string{home, stateRoot, project, annDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)
	t.Setenv("XDG_STATE_HOME", filepath.Join(base, "xdg-state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "xdg-data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "xdg-cache"))
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	_ = os.Unsetenv("ANTIGRAVITY_CLI_CONFIG_DIR")
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)

	svc := harborService{}
	prof, err := svc.ensureAGYProfile()
	if err != nil {
		t.Fatalf("ensureAGYProfile: %v", err)
	}
	binding, err := bindingOf(prof, agyClient)
	if err != nil {
		t.Fatalf("bindingOf: %v", err)
	}
	historyID, err := profileDirectory(agyData, false)
	if err != nil {
		t.Fatalf("profileDirectory(agyData): %v", err)
	}
	projectID, err := observedDirectoryIdentity(project)
	if err != nil {
		t.Fatalf("observedDirectoryIdentity: %v", err)
	}

	sockDir, err := os.MkdirTemp("/tmp", "ah-wf-agyann-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "herdr.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	paneLabel, tabLabel := "project · local", "project · local"
	var paneRef *herdrIdentity
	var fgPGID int
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if json.NewDecoder(c).Decode(&req) != nil {
					return
				}
				mu.Lock()
				var res any
				switch req.Method {
				case "pane.get":
					res = map[string]any{
						"pane": map[string]any{
							"pane_id":       "w1:p1",
							"tab_id":        "w1:t1",
							"label":         paneLabel,
							"agent":         agyClient,
							"agent_session": paneRef,
							"terminal_id":   "term-1",
							"workspace_id":  "ws-herdr",
						},
					}
				case "pane.process_info":
					res = map[string]any{
						"process_info": map[string]any{
							"pane_id":                     "w1:p1",
							"foreground_process_group_id": fgPGID,
						},
					}
				case "tab.get":
					res = map[string]any{"tab": map[string]any{"tab_id": "w1:t1", "label": tabLabel}}
				case "pane.rename":
					paneLabel, _ = req.Params["label"].(string)
					res = map[string]any{"ok": true}
				case "tab.rename":
					tabLabel, _ = req.Params["label"].(string)
					res = map[string]any{"ok": true}
				}
				mu.Unlock()
				_ = json.NewEncoder(c).Encode(map[string]any{"id": req.ID, "result": res})
			}(conn)
		}
	}()

	runToken := "run-agy-ann-1"
	goodPGID := startSessionProcessGroupFixture(t, t.TempDir(), map[string]string{
		"AH_SESSION_RUN_TOKEN":   runToken,
		"AH_PROFILE_WORKSPACE":   binding.WorkspaceID,
		"AH_PROFILE_ID":          binding.ProfileID,
		"AH_PROFILE_ENVIRONMENT": binding.EnvironmentID,
	})
	mu.Lock()
	fgPGID = goodPGID
	mu.Unlock()

	sid := "55555555555555555555555555555555"
	convID := "49445007-993c-4cfa-b0fa-b0b4e3f5982e"
	sess := session{
		Version:             3,
		ID:                  sid,
		CLI:                 agyClient,
		Mode:                "local",
		WorkingDirectory:    project,
		Name:                "project · local",
		AutoNamePending:     true,
		AutoNameSync:        true,
		RunToken:            runToken,
		ProcessGroup:        goodPGID,
		Profile:             &binding,
		AGYEnvironment:      &agySessionEnvironment{ProjectIdentity: projectID, HistoryIdentity: historyID},
		HerdrPane:           "w1:p1",
		HerdrTab:            "w1:t1",
		HerdrSocket:         socket,
		HerdrSocketIdentity: socketIdentity(socket),
		Recovery:            "needs_id",
		Started:             true,
		CreatedAt:           time.Now().UTC(),
	}
	if err := withSessions(func(all []session) ([]session, error) { return append(all, sess), nil }); err != nil {
		t.Fatal(err)
	}

	writeSnap := func(cID, title string) {
		snap := agyStatusSnapshot{
			SchemaVersion:     agyStatusSnapshotSchemaVersion,
			WorkspaceID:       binding.WorkspaceID,
			SessionID:         sid,
			RunToken:          runToken,
			UpdatedAt:         time.Now().UTC(),
			ConversationID:    cID,
			ConversationTitle: title,
		}
		if err := writeAGYStatusSnapshot(stateRoot, snap); err != nil {
			t.Fatalf("write snapshot: %v", err)
		}
	}

	// 1. Symlinked annotation file is rejected.
	outsideFile := filepath.Join(base, "outside.pbtxt")
	if err := os.WriteFile(outsideFile, []byte("title: \"Symlink Escape\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	annPath := filepath.Join(annDir, convID+".pbtxt")
	if err := os.Symlink(outsideFile, annPath); err != nil {
		t.Fatal(err)
	}
	writeSnap(convID, "")
	captureAutomaticSessionName(sid, runToken)
	if got, _ := getSession(sid); got.Name != "project · local" {
		t.Fatalf("symlinked annotation file should be ignored, got %q", got.Name)
	}
	_ = os.Remove(annPath)

	// 2. Path traversal conversation_id is rejected.
	writeSnap("../outside", "")
	captureAutomaticSessionName(sid, runToken)
	if got, _ := getSession(sid); got.Name != "project · local" {
		t.Fatalf("traversal conversation_id should be ignored, got %q", got.Name)
	}

	// 3. Regular .pbtxt fallback applies when statusLine omits conversation_title (including octal UTF-8).
	if err := os.WriteFile(annPath, []byte("title: \"Agy Feature \\345\\221\\275\\345\\220\\215\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeSnap(convID, "")
	captureAutomaticSessionName(sid, runToken)
	got, err := getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	pLabel, tLabel := paneLabel, tabLabel
	mu.Unlock()
	if got.Name != "Agy Feature 命名" || got.AutoNamePending || !got.AutoNameSync || pLabel != "Agy Feature 命名" || tLabel != "Agy Feature 命名" {
		t.Fatalf("annotation fallback did not sync title: %+v pane=%q tab=%q", got, pLabel, tLabel)
	}
	if got.Conversation != nil || got.Recovery != "needs_id" {
		t.Fatalf("annotation fallback must never supply recovery identity: conv=%+v recovery=%q", got.Conversation, got.Recovery)
	}

	// 4. Official statusLine conversation_title takes precedence over .pbtxt.
	writeSnap(convID, "StatusLine Renamed Title")
	captureAutomaticSessionName(sid, runToken)
	got, err = getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "StatusLine Renamed Title" {
		t.Fatalf("statusLine conversation_title did not take precedence: %q", got.Name)
	}

	// 5. Observed Herdr conversation works via .pbtxt even when statusLine snapshot is missing.
	cleanupSessionAGYSnapshots(got)
	if err := os.WriteFile(annPath, []byte("title: \"Observed Without Snapshot\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ref := herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: convID}
	mu.Lock()
	paneRef = &ref
	mu.Unlock()
	if err := withSessions(func(all []session) ([]session, error) {
		all[0].Conversation = &conversationEvidence{
			Reference:      ref,
			Status:         "observed",
			RunToken:       runToken,
			Pane:           "w1:p1",
			SocketIdentity: socketIdentity(socket),
		}
		all[0].Recovery = "ready"
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	captureAutomaticSessionName(sid, runToken)
	got, err = getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Observed Without Snapshot" {
		t.Fatalf("observed conversation annotation fallback failed without snapshot: %q", got.Name)
	}

	// 6. Mismatched statusLine conversation_id blocks annotation fallback too.
	otherID := "11111111-2222-3333-4444-555555555555"
	if err := os.WriteFile(filepath.Join(annDir, otherID+".pbtxt"), []byte("title: \"Other Conv Title\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeSnap(otherID, "")
	captureAutomaticSessionName(sid, runToken)
	got, err = getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Observed Without Snapshot" {
		t.Fatalf("mismatched statusLine conversation_id leaked annotation title: %q", got.Name)
	}

	// 7. Mismatched HistoryIdentity blocks annotation reading.
	writeSnap(convID, "")
	if err := os.WriteFile(annPath, []byte("title: \"Wrong History Root\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := withSessions(func(all []session) ([]session, error) {
		all[0].AGYEnvironment.HistoryIdentity = "0:0"
		return all, nil
	}); err != nil {
		t.Fatal(err)
	}
	captureAutomaticSessionName(sid, runToken)
	got, err = getSession(sid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Observed Without Snapshot" {
		t.Fatalf("mismatched HistoryIdentity still read annotation file: %q", got.Name)
	}
}

func TestAGYStatusLineSeenConversationsLockAndSlidingCap(t *testing.T) {
	t.Parallel()
	stateRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const (
		ws  = "ws-seen"
		sid = "0123456789abcdef0123456789abcdef"
		run = "run-seen-lock"
	)

	// 1. Legacy snapshot without SeenConversationIDs backfills ConversationID on next update.
	legacy := agyStatusSnapshot{
		SchemaVersion:  agyStatusSnapshotSchemaVersion,
		WorkspaceID:    ws,
		SessionID:      sid,
		RunToken:       run,
		UpdatedAt:      time.Now().UTC(),
		ConversationID: "conv-legacy-0",
	}
	if err := writeAGYStatusSnapshot(stateRoot, legacy); err != nil {
		t.Fatal(err)
	}

	emit := func(convID string) {
		payload := fmt.Sprintf(`{"conversation_id":%q,"agent_state":"idle","version":"1.5.20"}`, convID)
		if err := runAGYStatusLine(context.Background(), []string{
			"--state-dir", stateRoot,
			"--workspace", ws,
			"--session", sid,
			"--run", run,
			"--quiet",
		}, strings.NewReader(payload), &bytes.Buffer{}, &bytes.Buffer{}, time.Now); err != nil {
			t.Fatalf("runAGYStatusLine(%s): %v", convID, err)
		}
	}

	// Switch to conv-b, then back to conv-legacy-0: both must remain in SeenConversationIDs.
	emit("conv-b")
	emit("conv-legacy-0")
	snap, err := readAGYStatusSnapshot(stateRoot, ws, sid, run)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"conv-legacy-0", "conv-b"}
	if snap.ConversationID != "conv-legacy-0" || !slices.Equal(snap.SeenConversationIDs, want) {
		t.Fatalf("A->B->A lost seen history: conv=%q seen=%v want=%v", snap.ConversationID, snap.SeenConversationIDs, want)
	}

	// 2. Concurrent statusLine updates serialize under the per-run lock without losing distinct IDs.
	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		id := fmt.Sprintf("conv-conc-%d", i)
		go func(cid string) {
			defer wg.Done()
			emit(cid)
		}(id)
	}
	wg.Wait()
	snap, err = readAGYStatusSnapshot(stateRoot, ws, sid, run)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < workers; i++ {
		cid := fmt.Sprintf("conv-conc-%d", i)
		if !slices.Contains(snap.SeenConversationIDs, cid) {
			t.Fatalf("concurrent statusLine lost %q from SeenConversationIDs: %v", cid, snap.SeenConversationIDs)
		}
	}

	// 3. Sliding cap preserves seen[0] (initial conversation) and keeps newest IDs.
	for i := 0; i < agyMaxSeenConversations+6; i++ {
		emit(fmt.Sprintf("conv-cap-%d", i))
	}
	snap, err = readAGYStatusSnapshot(stateRoot, ws, sid, run)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.SeenConversationIDs) != agyMaxSeenConversations {
		t.Fatalf("SeenConversationIDs len = %d, want %d", len(snap.SeenConversationIDs), agyMaxSeenConversations)
	}
	if snap.SeenConversationIDs[0] != "conv-legacy-0" {
		t.Fatalf("sliding cap evicted initial conversation: got %q, want conv-legacy-0", snap.SeenConversationIDs[0])
	}
	newest := fmt.Sprintf("conv-cap-%d", agyMaxSeenConversations+5)
	if snap.SeenConversationIDs[len(snap.SeenConversationIDs)-1] != newest {
		t.Fatalf("sliding cap missed newest conversation %q: %v", newest, snap.SeenConversationIDs)
	}
}

func TestAGYStatusLineOutOfOrderTimestampAndLockTimeoutNoClobber(t *testing.T) {
	stateRoot, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const (
		ws  = "ws-order"
		sid = "abcdef0123456789abcdef0123456789"
		run = "run-order-lock"
	)

	tNewer := time.Date(2026, 12, 1, 10, 0, 10, 0, time.UTC)
	tOlder := time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)

	// 1. Newer callback B writes first, then delayed older callback A acquires lock later:
	// ConversationID and UpdatedAt must stay at newer B, while A is still merged into SeenConversationIDs.
	if err := runAGYStatusLine(context.Background(), []string{
		"--state-dir", stateRoot, "--workspace", ws, "--session", sid, "--run", run, "--quiet",
	}, strings.NewReader(`{"conversation_id":"conv-newer-b","conversation_title":"Newer B","agent_state":"working","version":"1.5.20"}`), &bytes.Buffer{}, &bytes.Buffer{}, func() time.Time { return tNewer }); err != nil {
		t.Fatal(err)
	}
	if err := runAGYStatusLine(context.Background(), []string{
		"--state-dir", stateRoot, "--workspace", ws, "--session", sid, "--run", run, "--quiet",
	}, strings.NewReader(`{"conversation_id":"conv-older-a","conversation_title":"Older A","agent_state":"idle","version":"1.5.20"}`), &bytes.Buffer{}, &bytes.Buffer{}, func() time.Time { return tOlder }); err != nil {
		t.Fatal(err)
	}
	snap, err := readAGYStatusSnapshot(stateRoot, ws, sid, run)
	if err != nil {
		t.Fatal(err)
	}
	if snap.ConversationID != "conv-newer-b" || !snap.UpdatedAt.Equal(tNewer) || snap.ConversationTitle != "Newer B" || snap.AgentState != "working" {
		t.Fatalf("late older callback regressed snapshot: %+v", snap)
	}
	if !slices.Equal(snap.SeenConversationIDs, []string{"conv-newer-b", "conv-older-a"}) {
		t.Fatalf("late older callback did not merge SeenConversationIDs: %v", snap.SeenConversationIDs)
	}

	// 2. Lock timeout renders stdout without clobbering the locked on-disk snapshot.
	snapPath, err := agyStatusSnapshotPath(stateRoot, ws, sid, run)
	if err != nil {
		t.Fatal(err)
	}
	lockPath := strings.TrimSuffix(snapPath, ".json") + ".lock"
	lockHolder, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Flock(int(lockHolder.Fd()), syscall.LOCK_UN)
		_ = lockHolder.Close()
	}()
	if err := syscall.Flock(int(lockHolder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	origTimeout := agyStatusLockTimeout
	agyStatusLockTimeout = 25 * time.Millisecond
	defer func() { agyStatusLockTimeout = origTimeout }()

	var outBuf, errBuf bytes.Buffer
	tBlocked := time.Date(2026, 12, 1, 10, 0, 20, 0, time.UTC)
	if err := runAGYStatusLine(context.Background(), []string{
		"--state-dir", stateRoot, "--workspace", ws, "--session", sid, "--run", run,
	}, strings.NewReader(`{"conversation_id":"conv-clobber-z","model":{"display_name":"Gemini 4"},"agent_state":"idle","version":"1.5.20"}`), &outBuf, &errBuf, func() time.Time { return tBlocked }); err != nil {
		t.Fatalf("runAGYStatusLine on lock timeout returned error: %v", err)
	}
	if outBuf.Len() == 0 || !strings.Contains(errBuf.String(), "agy-statusline snapshot warning") {
		t.Fatalf("expected rendered stdout and lock warning, got stdout=%q stderr=%q", outBuf.String(), errBuf.String())
	}
	snapAfter, err := readAGYStatusSnapshot(stateRoot, ws, sid, run)
	if err != nil {
		t.Fatal(err)
	}
	if snapAfter.ConversationID != "conv-newer-b" || slices.Contains(snapAfter.SeenConversationIDs, "conv-clobber-z") {
		t.Fatalf("lock-timed-out writer clobbered on-disk snapshot: %+v", snapAfter)
	}
}
