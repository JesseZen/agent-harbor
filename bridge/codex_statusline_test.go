package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func slInt64(v int64) *int64       { return &v }
func slFloat64(v float64) *float64 { return &v }
func slInt(v int) *int             { return &v }
func slStr(v string) *string       { return &v }

func TestCodexStatusLineOptionValidationUIAndDetails(t *testing.T) {
	if err := (codexOptions{StatusLine: "harbor"}).validate("codex", false); err != nil {
		t.Fatalf("valid StatusLine rejected: %v", err)
	}
	if err := (codexOptions{StatusLine: ""}).validate("codex", false); err != nil {
		t.Fatalf("inherit StatusLine rejected: %v", err)
	}
	var optErr *codexOptionError
	if err := (codexOptions{StatusLine: "custom"}).validate("codex", false); !errors.As(err, &optErr) || optErr.field != "Status line" {
		t.Fatalf("invalid StatusLine did not map to Status line field: %v", err)
	}
	if err := (codexOptions{StatusLine: "harbor"}).validate("agy", false); err == nil {
		t.Fatal("non-codex client accepted StatusLine")
	}
	if (codexOptions{StatusLine: "harbor"}).empty() {
		t.Fatal("StatusLine=harbor treated as empty")
	}
	if (codexOptions{StatusLine: "harbor"}).hasLaunchOverrides() {
		t.Fatal("StatusLine alone should not require strict config-pipe launch override validation")
	}

	// Verify UI: Status line appears in session Codex Options (Advanced), NOT Profile defaults.
	model, fake := formFixture()
	fixture := &optionUIService{fakeApplicationService: fake}
	model.service = fixture
	binding := profileBinding{WorkspaceID: "ws", ProfileID: "prof", Client: "codex", EnvironmentID: "env"}
	model.environment.Profile = &binding
	model.draft.Profile = &binding
	model.width, model.height = 104, 33
	model.openCodexOptions(codexOptionEditor{returnScreen: "new-form", field: optionStatusLine})

	if view := cleanUI(model.View()); !strings.Contains(view, "Status line") || !strings.Contains(view, "Inherit") || !strings.Contains(view, "Harbor") {
		t.Fatalf("Status line field missing in Codex Options:\n%s", view)
	}

	// Quick-cycle Inherit -> Harbor and apply via Ctrl+S.
	var state tea.Model = model
	press := func(keys ...string) {
		for _, k := range keys {
			next, cmd := state.Update(uiKey(k))
			state = settleApp(next, cmd)
		}
	}
	press("right")
	if got := state.(harborModel).codexEditor.value.StatusLine; got != "harbor" {
		t.Fatalf("right arrow did not select harbor: %q", got)
	}
	for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {48, 12}} {
		state, _ = state.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		frame := cleanUI(state.View())
		if !strings.Contains(frame, "Status line") || !strings.Contains(frame, "Harbor") {
			t.Fatalf("missing Status line at %dx%d:\n%s", size[0], size[1], frame)
		}
	}
	press("ctrl+s")
	applied := state.(harborModel)
	if applied.draft.CodexOptions == nil || applied.draft.CodexOptions.StatusLine != "harbor" {
		t.Fatalf("Ctrl+S did not save StatusLine to draft: %+v", applied.draft.CodexOptions)
	}
	if fixture.saved.StatusLine != "harbor" {
		t.Fatalf("Ctrl+S did not remember StatusLine per Profile: %+v", fixture.saved)
	}
	if summary := applied.draft.CodexOptions.summary(); !strings.Contains(summary, "Harbor status line") {
		t.Fatalf("unexpected Options summary: %q", summary)
	}

	// Profile defaults must NOT include session Status line.
	profEditor := codexOptionEditor{returnScreen: "profile-list"}
	if slices.Contains(profEditor.fields(), optionStatusLine) {
		t.Fatal("Status line must not appear in Profiles -> Codex defaults")
	}

	// Details shows Status line when Harbor is selected and hides it when Inherit.
	svHarbor := sessionView{session: session{ID: "s1", Name: "Demo", CLI: "codex", Mode: "local", WorkingDirectory: "/tmp", CodexOptions: &codexOptions{StatusLine: "harbor"}}}
	if det := cleanUI(applied.details(svHarbor)); !strings.Contains(det, "Status line") || !strings.Contains(det, "Harbor") {
		t.Fatalf("Details missing Status line Harbor:\n%s", det)
	}
	svInherit := sessionView{session: session{ID: "s2", Name: "Demo2", CLI: "codex", Mode: "local", WorkingDirectory: "/tmp", CodexOptions: &codexOptions{ServiceTier: "fast"}}}
	if det := cleanUI(applied.details(svInherit)); strings.Contains(det, "Status line") {
		t.Fatalf("Details should omit Status line when Inherit:\n%s", det)
	}
}

func TestCodexStatusLineLaunchInjectionAndFallback(t *testing.T) {
	origExe := resolveHarborStatusLineExecutable
	origProbe := probeCodexStatusLineCapability
	defer func() {
		resolveHarborStatusLineExecutable = origExe
		probeCodexStatusLineCapability = origProbe
	}()

	resolveHarborStatusLineExecutable = func() (string, error) { return "/abs/path/agent-harbor", nil }
	probeCodexStatusLineCapability = func(context.Context, string, []string) bool { return true }

	env := profileClientEnvironment{Home: "/isolated/codex-home", Environment: []string{"CODEX_HOME=/isolated/codex-home"}}
	profile := &profileBinding{WorkspaceID: "ws-1", ProfileID: "prof-1", Client: "codex", EnvironmentID: "env-1"}

	// 1. Default / Inherit / legacy nil CodexOptions injects nothing.
	for _, s := range []session{
		{ID: "s1", CLI: "codex", Mode: "local", Profile: profile},
		{ID: "s2", CLI: "codex", Mode: "local", Profile: profile, CodexOptions: &codexOptions{}},
	} {
		if _, ok, _ := buildCodexStatusLineInjection(context.Background(), "/usr/bin/codex", env, s, "tok-1"); ok {
			t.Fatalf("Inherit unexpectedly injected status line for %+v", s)
		}
	}

	// 2. Explicit Harbor injects feature, mcp_servers, and provider selection for local/server and selector for remote.
	sMagpie := session{
		ID:              "sess-123",
		CLI:             "codex",
		Mode:            "magpie",
		CodexConnection: "caller",
		MagpieURL:       "http://127.0.0.1:3425",
		Profile:         profile,
		CodexOptions:    &codexOptions{StatusLine: "harbor"},
	}
	got, ok, note := buildCodexStatusLineInjection(context.Background(), "/usr/bin/codex", env, sMagpie, "run-xyz")
	if !ok || note != "" {
		t.Fatalf("expected injection success: ok=%v note=%q", ok, note)
	}
	joinedLocal := strings.Join(got.local, " ")
	for _, want := range []string{
		"features.tui_extensions_statusline=true",
		"mcp_servers.agent_harbor_statusline.enabled=true",
		`mcp_servers.agent_harbor_statusline.command="/abs/path/agent-harbor"`,
		`"_codex-statusline"`,
		`"sess-123"`,
		`"run-xyz"`,
		`"http://127.0.0.1:3425"`,
		`tui.status_line_provider={server="agent_harbor_statusline",tool="statusline"}`,
	} {
		if !strings.Contains(joinedLocal, want) {
			t.Fatalf("local injection missing %q in %s", want, joinedLocal)
		}
	}
	if got.harborBin != "/abs/path/agent-harbor" {
		t.Fatalf("unexpected harborBin: %q", got.harborBin)
	}
	if !slices.Equal(got.local, got.server) {
		t.Fatalf("server and local args diverged:\nlocal=%q\nserver=%q", got.local, got.server)
	}
	joinedRemote := strings.Join(got.remote, " ")
	if !strings.Contains(joinedRemote, "features.tui_extensions_statusline=true") ||
		!strings.Contains(joinedRemote, `tui.status_line_provider={server="agent_harbor_statusline",tool="statusline"}`) ||
		strings.Contains(joinedRemote, "mcp_servers.") {
		t.Fatalf("unexpected remote args: %q", got.remote)
	}

	// 3. Older Codex / capability check failure falls back gracefully without erroring launch.
	probeCodexStatusLineCapability = func(context.Context, string, []string) bool { return false }
	if _, ok, note := buildCodexStatusLineInjection(context.Background(), "/usr/bin/old-codex", env, sMagpie, "run-xyz"); ok || note == "" {
		t.Fatalf("expected graceful fallback when capability unsupported: ok=%v note=%q", ok, note)
	}

	// 4. Unresolvable Harbor executable falls back gracefully.
	probeCodexStatusLineCapability = func(context.Context, string, []string) bool { return true }
	resolveHarborStatusLineExecutable = func() (string, error) { return "", errors.New("missing binary") }
	if _, ok, note := buildCodexStatusLineInjection(context.Background(), "/usr/bin/codex", env, sMagpie, "run-xyz"); ok || note == "" {
		t.Fatalf("expected graceful fallback when executable unavailable: ok=%v note=%q", ok, note)
	}
}

func TestEnsureIsolatedCodexStatusLineMCPStub(t *testing.T) {
	// 1. Existing (user-owned) profiles are never touched.
	existingHome := t.TempDir()
	existingEnv := profileClientEnvironment{Kind: profileExisting, Home: existingHome}
	if err := ensureIsolatedCodexStatusLineMCPStub(existingEnv, "/abs/harbor-v1"); err != nil {
		t.Fatalf("existing profile returned unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(existingHome, "config.toml")); !os.IsNotExist(err) {
		t.Fatalf("existing profile config.toml was created: err=%v", err)
	}

	// 2. Isolated profile with missing config.toml creates disabled stub and passes policy validation.
	isoRoot := t.TempDir()
	isoHome := filepath.Join(isoRoot, "codex")
	isoEnv := profileClientEnvironment{Kind: profileIsolated, Home: isoHome}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v1"); err != nil {
		t.Fatalf("create stub failed: %v", err)
	}
	cfgPath := filepath.Join(isoHome, "config.toml")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read created config.toml: %v", err)
	}
	wantStub := "[mcp_servers.agent_harbor_statusline]\ncommand = \"/abs/harbor-v1\"\nenabled = false\n"
	if string(data) != wantStub {
		t.Fatalf("created config.toml mismatch:\ngot:\n%s\nwant:\n%s", data, wantStub)
	}
	if err := validateProfilePolicy(profileClientHome{Home: isoHome, SQLite: filepath.Join(isoRoot, "sqlite")}); err != nil {
		t.Fatalf("validateProfilePolicy rejected stub config.toml: %v", err)
	}

	// 3. Idempotency: repeat call with same binary does not rewrite file.
	past := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(cfgPath, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v1"); err != nil {
		t.Fatalf("idempotent call failed: %v", err)
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("idempotent call rewrote config.toml: mtime=%v want=%v", info.ModTime(), past)
	}

	// 4. Existing unrelated sections are preserved on append and on binary upgrade.
	rich := "model = \"gpt-6.2-sol\"\n\n[features]\nhooks = true\n\n[mcp_servers.other]\ncommand = \"/bin/other\"\n"
	if err := os.WriteFile(cfgPath, []byte(rich), 0600); err != nil {
		t.Fatalf("write rich config.toml: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v1"); err != nil {
		t.Fatalf("append stub failed: %v", err)
	}
	gotAfterAppend, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(gotAfterAppend), rich) || !strings.Contains(string(gotAfterAppend), `command = "/abs/harbor-v1"`) || !strings.Contains(string(gotAfterAppend), "enabled = false") {
		t.Fatalf("unexpected appended config.toml:\n%s", gotAfterAppend)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v2"); err != nil {
		t.Fatalf("upgrade stub failed: %v", err)
	}
	gotAfterUpgrade, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(gotAfterUpgrade), rich) || !strings.Contains(string(gotAfterUpgrade), `command = "/abs/harbor-v2"`) || strings.Contains(string(gotAfterUpgrade), "/abs/harbor-v1") {
		t.Fatalf("unexpected upgraded config.toml:\n%s", gotAfterUpgrade)
	}

	// 5. User-customized agent_harbor_statusline section (enabled=true or extra keys) is left untouched.
	custom := "[mcp_servers.agent_harbor_statusline]\ncommand = \"/custom/bin\"\nenabled = false\ntool_timeout_sec = 5\n"
	if err := os.WriteFile(cfgPath, []byte(custom), 0600); err != nil {
		t.Fatalf("write custom config.toml: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v3"); err != nil {
		t.Fatalf("custom block call failed: %v", err)
	}
	gotCustom, _ := os.ReadFile(cfgPath)
	if string(gotCustom) != custom {
		t.Fatalf("custom agent_harbor_statusline block was modified:\n%s", gotCustom)
	}

	// 6. Corrupt TOML and symlink config.toml fail safely without writing.
	if err := os.WriteFile(cfgPath, []byte("[broken\n"), 0600); err != nil {
		t.Fatalf("write corrupt config.toml: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v3"); err == nil {
		t.Fatal("expected error for corrupt config.toml")
	}
	target := filepath.Join(isoRoot, "external.toml")
	if err := os.WriteFile(target, []byte("model = \"keep\"\n"), 0600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	_ = os.Remove(cfgPath)
	if err := os.Symlink(target, cfgPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := ensureIsolatedCodexStatusLineMCPStub(isoEnv, "/abs/harbor-v3"); err == nil {
		t.Fatal("expected error for symlink config.toml")
	}
	targetData, _ := os.ReadFile(target)
	if string(targetData) != "model = \"keep\"\n" {
		t.Fatalf("symlink target was modified: %s", targetData)
	}
}

func TestCodexStatusLineQuotaThresholdsRoundingAndNoColor(t *testing.T) {
	// Thresholds are evaluated on raw remaining BEFORE display rounding.
	cases := []struct {
		used      float64
		wantPct   int
		wantColor string
	}{
		{0.0, 100, slColorHealthy},
		{30.0, 70, slColorHealthy},   // remaining = 70.0 -> green (>=70)
		{30.1, 70, slColorWarning},   // remaining = 69.9 -> amber (30-<70), displays 70%
		{70.0, 30, slColorWarning},   // remaining = 30.0 -> amber (>=30)
		{70.1, 30, slColorCritical},  // remaining = 29.9 -> red (<30), displays 30%
		{100.0, 0, slColorCritical},  // genuine 0% -> red, displays 0%
		{115.0, 0, slColorCritical},  // >100% used clamps to 0% -> red
	}
	for _, tc := range cases {
		rem := clampQuotaRemaining(100.0 - tc.used)
		if gotPct := roundQuotaPercent(rem); gotPct != tc.wantPct {
			t.Errorf("used=%.1f: got pct %d, want %d", tc.used, gotPct, tc.wantPct)
		}
		if gotColor := quotaLevelColor(rem); gotColor != tc.wantColor {
			t.Errorf("used=%.1f (rem=%.1f): got color %s, want %s", tc.used, rem, gotColor, tc.wantColor)
		}
	}

	// Render full official example matching final mockup + NO_COLOR variant.
	state := codexStatusLineState{
		Config: codexSLConfig{StatuslineItems: []string{"model-with-reasoning", "current-dir", "thread-title"}},
		Account: codexSLAccount{RateLimits: []codexSLRateLimit{{
			LimitID:        "codex",
			PrimaryLimit:   &codexSLRateWindow{UsedPercent: 16, WindowMinutes: slInt(300)},
			SecondaryLimit: &codexSLRateWindow{UsedPercent: 62, WindowMinutes: slInt(10080)},
		}}},
		Thread: codexSLThread{
			ID:   "01912345-6789-7abc-8def-0123456789ab",
			Name: slStr("Route review"),
			Model: codexSLModel{
				DisplayName:    "GPT-6.2-Sol",
				ID:             "gpt-6.2-sol",
				Provider:       "openai",
				ReasoningLevel: "high",
				ServiceTier:    "fast",
			},
			Workspace: codexSLWorkspace{CWD: "/Users/demo/dev/agent-harbor-workspace"},
			Usage: codexSLUsage{
				Context: codexSLContext{ContextWindowSize: slInt64(200000), UsedPercentage: slFloat64(42)},
			},
		},
	}

	pColor := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "local", HomeDir: "/Users/demo"})
	pColor.cache.SetBaseline(state.Thread.ID, "gpt-6.2-sol", codexTokenTotals{Input: 0, Cached: 0})
	pColor.cache.OnTokenUsage(state.Thread.ID, "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 1000, Cached: 890})
	pColor.cache.OnTurnCompleted(state.Thread.ID, "turn-1", "gpt-6.2-sol", true)

	treeColor, plainColor := pColor.render(context.Background(), state)
	wantLine := "GPT-6.2-Sol high · Fast · ~/dev/agent-harbor-workspace · Route review · Ctx 42% · Cache 89% · Codex 5h 84% / 7d 38% left"
	if plainColor != wantLine {
		t.Fatalf("plain mismatch:\ngot:  %s\nwant: %s", plainColor, wantLine)
	}
	rawColor, _ := json.Marshal(treeColor)
	for _, wantToken := range []string{`"status-model"`, `"status-path"`, `"status-thread"`, slColorContext, slColorCache, slColorHealthy, slColorWarning} {
		if !strings.Contains(string(rawColor), wantToken) {
			t.Fatalf("colored tree missing %s: %s", wantToken, rawColor)
		}
	}

	// NO_COLOR strips all color props while preserving text & meaning.
	pMono := newCodexStatusLineProvider(codexStatusLineConfig{Mode: "local", HomeDir: "/Users/demo", NoColor: true})
	pMono.cache.SetBaseline(state.Thread.ID, "gpt-6.2-sol", codexTokenTotals{Input: 0, Cached: 0})
	pMono.cache.OnTokenUsage(state.Thread.ID, "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 1000, Cached: 890})
	pMono.cache.OnTurnCompleted(state.Thread.ID, "turn-1", "gpt-6.2-sol", true)
	treeMono, plainMono := pMono.render(context.Background(), state)
	if plainMono != wantLine {
		t.Fatalf("NO_COLOR text changed: %s", plainMono)
	}
	if rawMono, _ := json.Marshal(treeMono); strings.Contains(string(rawMono), `"color"`) {
		t.Fatalf("NO_COLOR tree still contains color props: %s", rawMono)
	}

	// Fast deduplication when fast-mode is already in config.statusline_items, and omission of empty title.
	state.Config.StatuslineItems = []string{"model-with-reasoning", "fast-mode", "current-dir", "thread-title"}
	state.Thread.Name = slStr("")
	_, plainDedup := pColor.render(context.Background(), state)
	if strings.Count(plainDedup, "Fast") != 1 {
		t.Fatalf("Fast was duplicated: %s", plainDedup)
	}
	if strings.Contains(plainDedup, "· ·") {
		t.Fatalf("empty title left dangling separator: %s", plainDedup)
	}

	// Toggling /fast off removes Fast immediately; missing 7d shows — for 7d only.
	state.Thread.Model.ServiceTier = "normal"
	state.Account.RateLimits[0].SecondaryLimit = nil
	_, plainHalf := pColor.render(context.Background(), state)
	if strings.Contains(plainHalf, "Fast") {
		t.Fatalf("Fast remained after service_tier=normal: %s", plainHalf)
	}
	if !strings.Contains(plainHalf, "Codex 5h 84% / 7d — left") {
		t.Fatalf("missing 7d window format wrong: %s", plainHalf)
	}
}

func TestCodexTurnCacheTrackerAndRolloutReaderEdgeCases(t *testing.T) {
	// 1. Multi-call turn, second turn, 0% hit, zero input, counter regression, duplicate/out-of-order.
	tr := newCodexTurnCacheTracker()
	tr.SetBaseline("t1", "gpt-6.2-sol", codexTokenTotals{Input: 0, Cached: 0})
	// Turn 1: 3 calls (total grows 500/0 -> 1500/800 -> 2000/1500) => turn 1 is 1500/2000 = 75%
	tr.OnTokenUsage("t1", "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 500, Cached: 0})
	tr.OnTokenUsage("t1", "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 1500, Cached: 800})
	// Out-of-order smaller notification inside same turn must be ignored:
	tr.OnTokenUsage("t1", "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 600, Cached: 100})
	tr.OnTokenUsage("t1", "turn-1", "gpt-6.2-sol", codexTokenTotals{Input: 2000, Cached: 1500})
	if r := tr.Reading("t1", "gpt-6.2-sol"); r.Known {
		t.Fatalf("uncompleted turn published cache reading: %+v", r)
	}
	tr.OnTurnCompleted("t1", "turn-1", "gpt-6.2-sol", true)
	if r := tr.Reading("t1", "gpt-6.2-sol"); !r.Known || r.Percent != 75 {
		t.Fatalf("multi-call turn 1 wrong: %+v", r)
	}
	// Duplicate completion notification ignored:
	tr.OnTurnCompleted("t1", "turn-1", "gpt-6.2-sol", true)
	// Turn 2: genuine 0% cache hit (delta 1000 input, 0 cached)
	tr.OnTokenUsage("t1", "turn-2", "gpt-6.2-sol", codexTokenTotals{Input: 3000, Cached: 1500})
	tr.OnTurnCompleted("t1", "turn-2", "gpt-6.2-sol", true)
	if r := tr.Reading("t1", "gpt-6.2-sol"); !r.Known || r.Percent != 0 {
		t.Fatalf("genuine 0%% cache hit failed: %+v", r)
	}
	// Model change invalidates previous model's cache reading until new model completes a turn:
	tr.OnModelChanged("t1", "openrouter/glm-5")
	if r := tr.Reading("t1", "openrouter/glm-5"); r.Known {
		t.Fatalf("stale cache leaked across model switch: %+v", r)
	}
	// Counter regression resets baseline and produces unknown:
	tr.OnTokenUsage("t1", "turn-3", "openrouter/glm-5", codexTokenTotals{Input: 100, Cached: 50})
	tr.OnTurnCompleted("t1", "turn-3", "openrouter/glm-5", true)
	if r := tr.Reading("t1", "openrouter/glm-5"); r.Known {
		t.Fatalf("regressed counter produced bogus reading: %+v", r)
	}
	// Next turn after re-established baseline (100/50 -> 1100/650 = 600/1000 = 60%):
	tr.OnTokenUsage("t1", "turn-4", "openrouter/glm-5", codexTokenTotals{Input: 1100, Cached: 650})
	tr.OnTurnCompleted("t1", "turn-4", "openrouter/glm-5", true)
	if r := tr.Reading("t1", "openrouter/glm-5"); !r.Known || r.Percent != 60 {
		t.Fatalf("post-regression turn wrong: %+v", r)
	}

	// 2. Rollout JSONL reader: multi-call main turn, subagent ignored, failed turn ignored, model check, path boundary.
	codexHome := t.TempDir()
	threadID := "01912345-6789-7abc-8def-0123456789ab"
	rolloutDir := filepath.Join(codexHome, "sessions", "2026", "11", "28")
	if err := os.MkdirAll(rolloutDir, 0700); err != nil {
		t.Fatal(err)
	}
	rolloutPath := filepath.Join(rolloutDir, "rollout-2026-11-28T12-00-00-"+threadID+".jsonl")
	lines := []string{
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"u1","turn_attribution":{"turn_id":"u1","turn_trigger":"user","parent_turn_id":null}}}`,
		`{"type":"turn_context","payload":{"turn_id":"u1","model":"gpt-6.2-sol"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":200},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":200}}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"u1","error":null}}`,
		// Turn 2: 2 model calls (1000/200 -> 2000/1000 -> 3000/1800 => delta 2000 in, 1600 cached = 80%, NOT last call's 800/1000!)
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"u2","turn_attribution":{"turn_id":"u2","turn_trigger":"user","parent_turn_id":null}}}`,
		`{"type":"turn_context","payload":{"turn_id":"u2","model":"openrouter/glm-5"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":2000,"cached_input_tokens":1000},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":800}}}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":3000,"cached_input_tokens":1800},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":800}}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"u2","error":null}}`,
		// Subagent turn must NOT overwrite main turn's cache reading:
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"sub1","turn_attribution":{"turn_id":"sub1","turn_trigger":"subagent","parent_turn_id":"u2"}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"sub1","error":null}}`,
	}
	if err := os.WriteFile(rolloutPath, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reader := newCodexRolloutCacheReader(codexHome)
	if r := reader.Read(threadID, "openrouter/glm-5"); !r.Known || r.Percent != 80 {
		t.Fatalf("rollout multi-call read wrong: %+v", r)
	}
	// Asking for another model returns unknown (stale model guard):
	if r := reader.Read(threadID, "deepseek/deepseek-chat"); r.Known {
		t.Fatalf("rollout returned cache for different model: %+v", r)
	}
	// Different Profile CODEX_HOME cannot read another Profile's rollout:
	otherReader := newCodexRolloutCacheReader(t.TempDir())
	if r := otherReader.Read(threadID, "openrouter/glm-5"); r.Known {
		t.Fatalf("other profile read rollout across boundary: %+v", r)
	}
}

func TestCodexStatusLineMCPFullMagpieTransitionsAndMultiKeyAttribution(t *testing.T) {
	var mu sync.Mutex
	routesByThread := map[string]*magpieStatusRoute{}
	quotas := []magpieQuotaCard{}
	ledger := []magpieUsageRequestRow{}
	gatewayDown := false

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		down := gatewayDown
		mu.Unlock()
		if down {
			http.Error(w, "gateway unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/magpie/route":
			sid := r.URL.Query().Get("session")
			mu.Lock()
			rt := routesByThread[sid]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"session": sid, "route": rt})
		case "/v1/magpie/quotas":
			mu.Lock()
			qCopy := append([]magpieQuotaCard(nil), quotas...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"data": qCopy})
		case "/v1/magpie/usage/requests":
			mu.Lock()
			lCopy := append([]magpieUsageRequestRow(nil), ledger...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"rows": lCopy})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()

	codexHome := t.TempDir()
	authPath := filepath.Join(codexHome, "auth.json")
	if err := os.WriteFile(authPath, []byte(`{"account":"acct-A"}`), 0600); err != nil {
		t.Fatal(err)
	}

	provider := newCodexStatusLineProvider(codexStatusLineConfig{
		SessionID:  "sess-join",
		RunToken:   "run-1",
		Mode:       "magpie",
		Connection: "caller",
		CodexHome:  codexHome,
		MagpieURL:  gw.URL,
		HomeDir:    "/Users/demo",
	})
	// Disable async server probe in unit test so we control account confirmation explicitly.
	provider.account.probeServer = nil

	// Helper to invoke MCP resources/read over stdio JSON-RPC.
	callMCP := func(req any) map[string]any {
		raw, _ := json.Marshal(req)
		var out bytes.Buffer
		if err := provider.serve(bytes.NewReader(append(raw, '\n')), &out); err != nil {
			t.Fatalf("serve error: %v", err)
		}
		var resp map[string]any
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("invalid jsonrpc reply: %v (%s)", err, out.String())
		}
		return resp
	}

	// Verify MCP handshake: initialize, tools/list, resources/list.
	initResp := callMCP(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	if initResp["error"] != nil {
		t.Fatalf("initialize error: %v", initResp)
	}
	toolsResp := callMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{}})
	toolsJSON, _ := json.Marshal(toolsResp)
	if !strings.Contains(string(toolsJSON), codexStatusLineResourceURI) {
		t.Fatalf("tools/list missing entrypoint URI: %s", toolsJSON)
	}

	readFooter := func(st codexStatusLineState) string {
		stRaw, _ := json.Marshal(st)
		resp := callMCP(map[string]any{
			"jsonrpc": "2.0",
			"id":      10,
			"method":  "resources/read",
			"params": map[string]any{
				"uri": codexStatusLineResourceURI,
				"_meta": map[string]json.RawMessage{
					codexStatusLineMetaKey: stRaw,
				},
			},
		})
		if resp["error"] != nil {
			t.Fatalf("resources/read returned error: %v", resp)
		}
		// Extract plain text by calling tools/call or parsing tree leaves.
		result := resp["result"].(map[string]any)
		contents := result["contents"].([]any)
		text := contents[0].(map[string]any)["text"].(string)
		var tree any
		if err := json.Unmarshal([]byte(text), &tree); err != nil {
			t.Fatalf("invalid UiTree JSON: %v", err)
		}
		return flattenUiTree(tree)
	}

	t1 := "01912345-6789-7abc-8def-0123456789ab"
	t2 := "01912345-6789-7abc-8def-0123456789cd"
	baseState := func(threadID, modelID, displayName string, ctxWin int64, ctxPct float64) codexStatusLineState {
		return codexStatusLineState{
			Config: codexSLConfig{StatuslineItems: []string{"model-with-reasoning", "current-dir", "thread-title"}},
			Account: codexSLAccount{RateLimits: []codexSLRateLimit{{
				LimitID:        "codex",
				PrimaryLimit:   &codexSLRateWindow{UsedPercent: 16, WindowMinutes: slInt(300)},
				SecondaryLimit: &codexSLRateWindow{UsedPercent: 62, WindowMinutes: slInt(10080)},
			}}},
			Thread: codexSLThread{
				ID:   threadID,
				Name: slStr("Route review"),
				Model: codexSLModel{
					DisplayName:    displayName,
					ID:             modelID,
					Provider:       "openai",
					ReasoningLevel: "high",
				},
				Workspace: codexSLWorkspace{CWD: "/Users/demo/dev/agent-harbor-workspace"},
				Usage: codexSLUsage{
					Context: codexSLContext{ContextWindowSize: slInt64(ctxWin), UsedPercentage: slFloat64(ctxPct)},
				},
			},
		}
	}

	// Step 1: Official model -> shows Codex 5h / 7d remaining.
	line := readFooter(baseState(t1, "gpt-6.2-sol", "GPT-6.2-Sol", 200000, 42))
	if !strings.Contains(line, "GPT-6.2-Sol high") || !strings.Contains(line, "Ctx 42%") || !strings.Contains(line, "Codex 5h 84% / 7d 38% left") {
		t.Fatalf("step 1 official wrong: %s", line)
	}

	// Step 2: Switch Official -> Third-party (openrouter/glm-5) BEFORE route arrives.
	// Model changes immediately; Ctx is — (window still stale 200000/42%); billing is Waiting for route.
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 200000, 42))
	if !strings.Contains(line, "GLM-5 high") || !strings.Contains(line, "Ctx —") || !strings.Contains(line, "Cache —") || !strings.Contains(line, "Waiting for route") {
		t.Fatalf("step 2 after /model wrong: %s", line)
	}

	// Step 3: Auxiliary route ("title") arrives -> MUST NOT confirm billing!
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 1, Time: time.Now(), Kind: "title", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200}
	quotas = []magpieQuotaCard{{Provider: "OpenRouter", Name: "default", Kind: "balance", Balance: "$4.20"}}
	mu.Unlock()
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 200000, 42))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("auxiliary route overwrote billing: %s", line)
	}

	// Step 4: Main route confirms openrouter/glm-5 + new context window arrives -> shows OpenRouter $4.20 balance!
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 2, Time: time.Now(), Kind: "main", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200}
	mu.Unlock()
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 128000, 21))
	if !strings.Contains(line, "Ctx 21%") || !strings.Contains(line, "OpenRouter $4.20 balance") {
		t.Fatalf("step 4 confirmed third-party wrong: %s", line)
	}

	// Step 5: Switch Third-party A -> Third-party B (deepseek/deepseek-chat) with ¥ currency and no balance first.
	line = readFooter(baseState(t1, "deepseek/deepseek-chat", "DeepSeek", 128000, 21))
	if !strings.Contains(line, "Waiting for route") || strings.Contains(line, "OpenRouter") {
		t.Fatalf("step 5 A->B leaked old provider: %s", line)
	}
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 3, Time: time.Now(), Kind: "", Asked: "deepseek/deepseek-chat", Model: "deepseek/deepseek-chat", Done: true, Status: 200}
	mu.Unlock()
	// No DeepSeek balance card yet -> DeepSeek balance —
	line = readFooter(baseState(t1, "deepseek/deepseek-chat", "DeepSeek", 128000, 25))
	if !strings.Contains(line, "deepseek balance —") {
		t.Fatalf("step 5 no balance card wrong: %s", line)
	}
	// Add DeepSeek ¥12.50 balance card -> refresh cache and verify currency preserved.
	mu.Lock()
	quotas = append(quotas, magpieQuotaCard{Provider: "DeepSeek", Name: "key-cn", Kind: "balance", Balance: "¥12.50"})
	mu.Unlock()
	provider.magpie.SetQuotas(quotas)
	line = readFooter(baseState(t1, "deepseek/deepseek-chat", "DeepSeek", 128000, 25))
	if !strings.Contains(line, "DeepSeek ¥12.50 balance") {
		t.Fatalf("step 5 currency wrong: %s", line)
	}

	// Step 6: Same-model round-trip back to A (openrouter/glm-5) -> MUST NOT reuse route ID 2!
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 2, Time: time.Now().Add(-time.Minute), Kind: "main", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200}
	mu.Unlock()
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 128000, 25))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("A->B->A reused stale route ID 2: %s", line)
	}

	// Step 7: Multi-key disambiguation on OpenRouter (2 distinct keys: key-a $4.20, key-b $99.00).
	mu.Lock()
	quotas = []magpieQuotaCard{
		{Provider: "OpenRouter", Name: "key-a", Kind: "balance", Balance: "$4.20"},
		{Provider: "OpenRouter", Name: "key-b", Kind: "balance", Balance: "$99.00"},
	}
	routesByThread[t1] = &magpieStatusRoute{ID: 4, Time: time.Now(), Kind: "main", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200}
	ledger = nil
	mu.Unlock()
	provider.magpie.SetQuotas(quotas)
	// Without ledger attribution -> MUST show unknown balance!
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 128000, 30))
	if !strings.Contains(line, "OpenRouter balance —") {
		t.Fatalf("multi-key guessed without ledger attribution: %s", line)
	}
	// With matching route_id + session in ledger -> shows exact wallet ($99.00)!
	mu.Lock()
	ledger = []magpieUsageRequestRow{{RouteID: 4, Session: t1, Provider: "OpenRouter", ProviderKeyName: "key-b", Status: 200}}
	mu.Unlock()
	provider.magpie.SetRequests(ledger)
	line = readFooter(baseState(t1, "openrouter/glm-5", "GLM-5", 128000, 30))
	if !strings.Contains(line, "OpenRouter $99.00 balance") {
		t.Fatalf("multi-key ledger attribution failed: %s", line)
	}

	// Step 8: Routing group fallback (group/fast -> member 1 openrouter fails, member 2 deepseek answers).
	line = readFooter(baseState(t1, "group/fast", "group/fast", 128000, 30))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("routing group before request should wait: %s", line)
	}
	mu.Lock()
	quotas = append(quotas, magpieQuotaCard{Provider: "DeepSeek", Name: "key-cn", Kind: "balance", Balance: "¥12.50"})
	routesByThread[t1] = &magpieStatusRoute{ID: 5, Time: time.Now(), Kind: "main", Asked: "group/fast", Group: "fast", Model: "deepseek/deepseek-chat", Done: true, Status: 200}
	mu.Unlock()
	provider.magpie.SetQuotas(quotas)
	line = readFooter(baseState(t1, "group/fast", "group/fast", 128000, 35))
	if !strings.Contains(line, "DeepSeek ¥12.50 balance") {
		t.Fatalf("routing group fallback member not reflected: %s", line)
	}

	// Step 9: Switch to another thread (t2) -> t1's route must NEVER leak to t2!
	line = readFooter(baseState(t2, "group/fast", "group/fast", 128000, 10))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("thread t1 route leaked into thread t2: %s", line)
	}

	// Step 10: Gateway restart (route ID resets from 5 to 1 with newer timestamp) accepted!
	mu.Lock()
	routesByThread[t1] = &magpieStatusRoute{ID: 1, Time: time.Now().Add(2 * time.Second), Kind: "main", Asked: "group/fast", Group: "fast", Model: "deepseek/deepseek-chat", Done: true, Status: 200}
	mu.Unlock()
	line = readFooter(baseState(t1, "group/fast", "group/fast", 128000, 36))
	if !strings.Contains(line, "DeepSeek ¥12.50 balance") {
		t.Fatalf("gateway restart route ID reset was rejected: %s", line)
	}

	// Step 11: Gateway offline / 503 does not fail resources/read.
	mu.Lock()
	gatewayDown = true
	mu.Unlock()
	line = readFooter(baseState(t2, "openrouter/glm-5", "GLM-5", 128000, 12))
	if !strings.Contains(line, "Waiting for route") {
		t.Fatalf("gateway outage broke rendering: %s", line)
	}

	// Step 12: Switch back to Official -> shows Codex 5h / 7d immediately; then account change masks quota until confirmed!
	line = readFooter(baseState(t1, "gpt-6.2-sol", "GPT-6.2-Sol", 200000, 40))
	if !strings.Contains(line, "Codex 5h 84% / 7d 38% left") {
		t.Fatalf("switch back to official failed: %s", line)
	}
	if err := os.WriteFile(authPath, []byte(`{"account":"acct-B"}`), 0600); err != nil {
		t.Fatal(err)
	}
	line = readFooter(baseState(t1, "gpt-6.2-sol", "GPT-6.2-Sol", 200000, 40))
	if !strings.Contains(line, "Codex 5h — / 7d — left") {
		t.Fatalf("unconfirmed account switch leaked old account quota: %s", line)
	}
	// Once App Server confirms acct-B and matching quota, new quota displays!
	provider.account.ConfirmAccount("userB::wsB", &accountQuota{
		AccountID: "wsB",
		RateLimits: struct {
			Primary   *accountWindow `json:"primary"`
			Secondary *accountWindow `json:"secondary"`
		}{
			Primary:   &accountWindow{UsedPercent: 5, Minutes: 300},
			Secondary: &accountWindow{UsedPercent: 10, Minutes: 10080},
		},
	})
	// Snapshot without inline rate_limits falls back to confirmed App Server quota:
	stNoInline := baseState(t1, "gpt-6.2-sol", "GPT-6.2-Sol", 200000, 40)
	stNoInline.Account.RateLimits = nil
	line = readFooter(stNoInline)
	if !strings.Contains(line, "Codex 5h 95% / 7d 90% left") {
		t.Fatalf("confirmed new account quota not shown: %s", line)
	}
}

func TestCodexStatusLineSharedBalanceMultiKeyWalletDeduplication(t *testing.T) {
	quotas := []magpieQuotaCard{
		{Provider: "OpenRouter", Name: "key-1", Kind: "balance", Balance: "$12.00"},
		{Provider: "OpenRouter", Name: "key-2", Kind: "balance", Balance: "$12.00", SharedBalance: "key-1"},
	}
	view := resolveMagpieBillingView("openrouter", 7, "thread-1", quotas, nil)
	if view.BalanceText != "$12.00" {
		t.Fatalf("shared-balance keys should resolve to single wallet: %+v", view)
	}
}

func TestCodexStatusLineStoppedSessionEditAndParallelPanesIsolation(t *testing.T) {
	service, root := profileFixture(t)
	herdrSrv := startFakeHerdrServer(t, root)
	t.Setenv("HERDR_SOCKET_PATH", herdrSrv.socket)
	profileA, profileB := mustProfile(t, service, "A"), mustProfile(t, service, "B")
	bindingA, bindingB := bindingFor(profileA), bindingFor(profileB)
	project := t.TempDir()

	// Create a stopped Codex session with default Inherit, then edit it to Harbor via SaveSessionCodexOptions.
	rec, err := createSessionIntent(sessionDraft{Client: "codex", Profile: &bindingA, Connection: "local", Directory: project}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	view, err := service.Get(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.CodexOptions != nil {
		t.Fatalf("new session should default to Inherit (nil): %+v", view.CodexOptions)
	}
	if err := service.SaveSessionCodexOptions(view, codexOptions{StatusLine: "harbor"}); err != nil {
		t.Fatalf("SaveSessionCodexOptions failed: %v", err)
	}
	updated, err := getSession(rec.ID)
	if err != nil || updated.CodexOptions == nil || updated.CodexOptions.StatusLine != "harbor" {
		t.Fatalf("stopped session did not persist StatusLine=harbor: %+v %v", updated.CodexOptions, err)
	}
	// Editing Profile A session does not affect Profile B defaults.
	envB, err := service.ProfileEnvironment(bindingB)
	if err != nil || !envB.CodexOptions.empty() {
		t.Fatalf("Profile B inherited Profile A options: %+v %v", envB.CodexOptions, err)
	}

	// Two parallel panes sharing the same Profile and Magpie gateway keep thread routes isolated.
	var mu sync.Mutex
	routes := map[string]*magpieStatusRoute{
		"01912345-6789-7abc-8def-0123456789aa": {ID: 10, Time: time.Now(), Kind: "main", Asked: "openrouter/glm-5", Model: "openrouter/glm-5", Done: true, Status: 200},
		"01912345-6789-7abc-8def-0123456789bb": {ID: 11, Time: time.Now(), Kind: "main", Asked: "deepseek/deepseek-chat", Model: "deepseek/deepseek-chat", Done: true, Status: 200},
	}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/magpie/route":
			sid := r.URL.Query().Get("session")
			mu.Lock()
			rt := routes[sid]
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"session": sid, "route": rt})
		case "/v1/magpie/quotas":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []magpieQuotaCard{
				{Provider: "OpenRouter", Name: "k1", Kind: "balance", Balance: "$4.20"},
				{Provider: "DeepSeek", Name: "k2", Kind: "balance", Balance: "¥12.50"},
			}})
		}
	}))
	defer gw.Close()

	pane1 := newCodexStatusLineProvider(codexStatusLineConfig{SessionID: "p1", RunToken: "r1", Mode: "magpie", Connection: "api", MagpieURL: gw.URL})
	pane2 := newCodexStatusLineProvider(codexStatusLineConfig{SessionID: "p2", RunToken: "r2", Mode: "magpie", Connection: "api", MagpieURL: gw.URL})
	st1 := codexStatusLineState{
		Thread: codexSLThread{
			ID: "01912345-6789-7abc-8def-0123456789aa", Name: slStr("Pane A"),
			Model: codexSLModel{DisplayName: "GLM-5", ID: "openrouter/glm-5", Provider: "agent_harbor_magpie"},
		},
	}
	st2 := codexStatusLineState{
		Thread: codexSLThread{
			ID: "01912345-6789-7abc-8def-0123456789bb", Name: slStr("Pane B"),
			Model: codexSLModel{DisplayName: "DeepSeek", ID: "deepseek/deepseek-chat", Provider: "agent_harbor_magpie"},
		},
	}
	_, line1 := pane1.render(context.Background(), st1)
	_, line2 := pane2.render(context.Background(), st2)
	if !strings.Contains(line1, "OpenRouter $4.20 balance") || strings.Contains(line1, "DeepSeek") {
		t.Fatalf("pane 1 billing wrong: %s", line1)
	}
	if !strings.Contains(line2, "DeepSeek ¥12.50 balance") || strings.Contains(line2, "OpenRouter") {
		t.Fatalf("pane 2 billing wrong: %s", line2)
	}
	// Stale out-of-order response (ID 3 < ID 10 with older timestamp) must not overwrite pane 1.
	pane1.magpie.IngestRoute(st1.Thread.ID, magpieStatusRoute{
		ID: 3, Time: time.Now().Add(-time.Minute), Kind: "main", Asked: "openrouter/glm-5", Model: "deepseek/deepseek-chat",
	})
	_, line1After := pane1.render(context.Background(), st1)
	if !strings.Contains(line1After, "OpenRouter $4.20 balance") {
		t.Fatalf("stale older route overwrote pane 1: %s", line1After)
	}
}

func flattenUiTree(node any) string {
	switch v := node.(type) {
	case string:
		return v
	case map[string]any:
		typ, _ := v["type"].(string)
		children, _ := v["children"].([]any)
		var parts []string
		for _, c := range children {
			if s := flattenUiTree(c); s != "" {
				parts = append(parts, s)
			}
		}
		if typ == "row" {
			gap := 0
			if props, ok := v["props"].(map[string]any); ok {
				if g, ok := props["gap"].(float64); ok {
					gap = int(g)
				}
			}
			return strings.Join(parts, strings.Repeat(" ", gap))
		}
		return strings.Join(parts, "")
	}
	return ""
}
