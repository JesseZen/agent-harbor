package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestAGYTranscriptOverallCacheDeduplicationAndPreviewExpansion(t *testing.T) {
	home := t.TempDir()
	stateRoot := t.TempDir()
	convID := "conv-overall-777"
	brainDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", convID, ".system_generated", "logs")
	if err := os.MkdirAll(brainDir, 0700); err != nil {
		t.Fatal(err)
	}
	transcriptPath := filepath.Join(brainDir, "transcript.jsonl")
	// Step 3: 300 input + 2700 cache_read = 3000 evalIn, 2700 read (90% turn hit)
	// Step 4: rewind/resend at SAME step_index=3 without explicit ID (1000 input + 0 cache_read, out=60)
	//   AND two calls at step_index=5 distinguished by nested chatModel.usage.responseId (1000/0 + 1000/1000)
	// Total across session:
	//   step 1: 1500 in, 0 read
	//   step 2: 2500 in, 2300 read
	//   step 3#1: 3000 in, 2700 read
	//   step 3#2 (rewind): 1000 in, 0 read
	//   respA: 1000 in, 0 read
	//   respB: 0 uncached + 1000 read = 1000 in, 1000 read
	//   => sumRead = 6000, sumIn = 10000 => 60.0% overall!
	transcriptLines := []string{
		`{"step_index":1,"model":"Gemini 4 Neon","input_tokens":1000,"cache_creation_input_tokens":500,"cache_read_tokens":0,"output_tokens":40,"secret_prompt":"DO_NOT_LEAK_PROMPT"}`,
		`{"step_index":2,"model":"Gemini 4 Neon","input_tokens":200,"cache_read_tokens":1800,"output_tokens":10,"status":"RUNNING"}`,
		`{"step_index":2,"model":"Gemini 4 Neon","input_tokens":200,"cache_read_tokens":2300,"output_tokens":80,"status":"FINAL"}`,
		`{"step_index":3,"model":"Gemini 4 Neon","input_tokens":300,"cache_read_tokens":2700,"output_tokens":60,"status":"FINAL"}`,
		`{"step_index":3,"model":"Gemini 4 Neon","input_tokens":1000,"cache_read_tokens":0,"output_tokens":60,"status":"FINAL"}`,
		`{"step_index":5,"chatModel":{"modelDisplayName":"Gemini 4 Neon","usage":{"responseId":"resp-a","inputTokens":1000,"cacheReadTokens":0,"outputTokens":50}}}`,
		`{"step_index":5,"chatModel":{"modelDisplayName":"Gemini 4 Neon","usage":{"responseId":"resp-b","inputTokens":0,"cacheReadTokens":1000,"outputTokens":50}}}`,
	}
	if err := os.WriteFile(transcriptPath, []byte(strings.Join(transcriptLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	payload, _ := json.Marshal(map[string]any{
		"conversation_id":    convID,
		"conversation_title": "架构缓存验证",
		"transcript_path":    transcriptPath,
		"cwd":                "/Users/demo/dev/agent-harbor-workspace",
		"agent_state":        "idle",
		"cycle_mode":         "auto",
		"terminal_width":     160,
		"model":              map[string]any{"id": "gemini-4-neon-high", "display_name": "Gemini 4 Neon (High)", "effort": "high"},
		"context_window": map[string]any{
			"used_percentage":     24.0,
			"context_window_size": 1000000,
			"current_usage": map[string]any{
				"input_tokens":                300,
				"cache_creation_input_tokens": 0,
				"cache_read_input_tokens":     2700,
				"output_tokens":               60,
			},
		},
		"quota": map[string]any{
			"gemini-5h":     map[string]any{"remaining_fraction": 0.94},
			"gemini-weekly": map[string]any{"remaining_fraction": 0.82},
		},
	})

	var out bytes.Buffer
	if err := runAGYStatusLine(context.Background(), []string{
		"--state-dir", stateRoot,
		"--workspace", "ws-ov",
		"--session", "sess-ov",
		"--run", "run-ov",
	}, bytes.NewReader(payload), &out, &bytes.Buffer{}, func() time.Time { return time.Now().UTC() }); err != nil {
		t.Fatalf("runAGYStatusLine failed: %v", err)
	}

	// 1. Bottom bar displays Overall cache (60%), AGY-native layout (`? for shortcuts` left + `auto · Gemini 4 Neon · high` right).
	barPlain := ansi.Strip(out.String())
	for _, want := range []string{"? for shortcuts", "auto · Gemini 4 Neon · high", "架构缓存验证", "ctx 24%", "cache 60%", "gemini 5h 94% / 7d 82%"} {
		if !strings.Contains(barPlain, want) {
			t.Fatalf("AGY wide bar missing %q:\n%s", want, barPlain)
		}
	}
	if strings.Contains(barPlain, "cache 90%") {
		t.Fatalf("AGY bottom bar showed single-turn 90%% instead of overall 60%%: %s", barPlain)
	}

	// 2. Snapshot mode 0600, strict allowlist (neither transcript_path nor DO_NOT_LEAK_PROMPT stored!).
	snapPath, _ := agyStatusSnapshotPath(stateRoot, "ws-ov", "sess-ov", "run-ov")
	rawSnap, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"transcript_path", "transcript.jsonl", "DO_NOT_LEAK_PROMPT"} {
		if strings.Contains(string(rawSnap), forbidden) {
			t.Fatalf("snapshot leaked %q:\n%s", forbidden, rawSnap)
		}
	}
	snap, err := readAGYStatusSnapshot(stateRoot, "ws-ov", "sess-ov", "run-ov")
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Cache.OverallAvailable || int(math.Round(*snap.Cache.OverallHitRatePercent)) != 60 || !snap.Cache.Available || int(math.Round(*snap.Cache.HitRatePercent)) != 90 {
		t.Fatalf("unexpected dual cache in snapshot: %+v", snap.Cache)
	}

	// 3. Harbor Sessions preview: collapsed shows Overall (Cache 60%); expanded (`o Context`) shows BOTH `Cache 60% (turn 90%)`; Details shows both!
	m := newHarborModel(&fakeApplicationService{})
	collapsed := cleanUI(strings.Join(m.previewAGYStatus(snap, 75, false), "\n"))
	if !strings.Contains(collapsed, "Cache 60%") || strings.Contains(collapsed, "turn 90%") {
		t.Fatalf("collapsed AGY preview should show overall only:\n%s", collapsed)
	}
	expanded := cleanUI(strings.Join(m.previewAGYStatus(snap, 75, true), "\n"))
	if !strings.Contains(expanded, "Cache 60% (turn 90%)") {
		t.Fatalf("expanded AGY preview missing dual cache:\n%s", expanded)
	}
	details := cleanUI(m.details(sessionView{session: session{CLI: agyClient, Mode: "local", Name: "AGY Dual"}, AGYStatus: snap}))
	if !strings.Contains(details, "Session cache   60%") || !strings.Contains(details, "Turn cache      90%") {
		t.Fatalf("AGY Details missing aligned Session/Turn cache:\n%s", details)
	}

	// 4. Reject arbitrary path outside /brain/<convID>/
	if _, ok := scanAGYTranscriptCacheTotals("/etc/passwd", convID, nil); ok {
		t.Fatal("accepted non-transcript path")
	}
	otherBrain := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "other-conv", "transcript.jsonl")
	_ = os.MkdirAll(filepath.Dir(otherBrain), 0700)
	_ = os.WriteFile(otherBrain, []byte(transcriptLines[0]+"\n"), 0600)
	if _, ok := scanAGYTranscriptCacheTotals(otherBrain, convID, nil); ok {
		t.Fatal("accepted another conversation's transcript")
	}
}

func TestAGYStatusLineInheritDefaultVsHarborAndNarrowWrapping(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	stateRoot := t.TempDir()
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	prof := &profileBinding{WorkspaceID: "ws-agy", ProfileID: "p1", Client: agyClient, EnvironmentID: "e1"}

	// 1. Default Inherit (nil AGYOptions): passes --quiet and stack_with_default=true so AGY keeps built-in bar
	// while Harbor still records passive 0600 snapshots!
	sInherit := session{ID: "11111111111111111111111111111111", CLI: agyClient, WorkingDirectory: project, Profile: prof}
	inheritJSON, err := buildAGYStatusLineSettingsFor("/usr/local/bin/ah", stateRoot, sInherit, "run-inh", env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(inheritJSON, `"--quiet"`) && !strings.Contains(inheritJSON, `--quiet`) {
		t.Fatalf("Inherit settings missing --quiet: %s", inheritJSON)
	}
	if !strings.Contains(inheritJSON, `"stack_with_default":true`) {
		t.Fatalf("Inherit settings should set stack_with_default=true: %s", inheritJSON)
	}
	var quietOut bytes.Buffer
	sampleIn := `{"conversation_id":"c-quiet","conversation_title":"Quiet Title","agent_state":"idle","model":{"id":"gemini-4-neon-high","display_name":"Gemini 4 Neon (High)"},"context_window":{"used_percentage":15,"context_window_size":1000000}}`
	if err := runAGYStatusLine(context.Background(), []string{
		"--state-dir", stateRoot, "--workspace", "ws-agy", "--session", sInherit.ID, "--run", "run-inh", "--quiet",
	}, strings.NewReader(sampleIn), &quietOut, &bytes.Buffer{}, nil); err != nil {
		t.Fatal(err)
	}
	if quietOut.Len() != 0 {
		t.Fatalf("--quiet printed unexpected stdout: %q", quietOut.String())
	}
	if snap, err := readAGYStatusSnapshot(stateRoot, "ws-agy", sInherit.ID, "run-inh"); err != nil || snap.ConversationTitle != "Quiet Title" {
		t.Fatalf("--quiet did not record passive snapshot: %+v %v", snap, err)
	}

	// 2. Explicit Harbor in AGYOptions: stack_with_default=false, no --quiet.
	sHarbor := sInherit
	sHarbor.AGYOptions = &agyOptions{StatusLine: "harbor"}
	harborJSON, err := buildAGYStatusLineSettingsFor("/usr/local/bin/ah", stateRoot, sHarbor, "run-hb", env)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(harborJSON, "--quiet") || !strings.Contains(harborJSON, `"stack_with_default":false`) {
		t.Fatalf("Harbor settings wrong: %s", harborJSON)
	}

	// 3. Narrow 60-col multi-line wrapping preserves all fields without chopping off cache/quota.
	snap60 := agyStatusSnapshot{
		CycleMode:         "auto",
		WorkingDir:        "/Users/demo/dev/agent-harbor-workspace",
		ConversationTitle: "调研会话状态栏实现",
		Model:             &agyStatusLineModel{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Effort: "high"},
		Context:           &agyContextSnapshot{UsedPercentage: f64ptr(18), ContextWindowSize: 1000000},
		Cache:             agyCacheSnapshot{OverallAvailable: true, OverallHitRatePercent: f64ptr(74)},
		Quota: map[string]agyQuotaBucket{
			"gemini-5h":     {RemainingFraction: f64ptr(0.96)},
			"gemini-weekly": {RemainingFraction: f64ptr(0.88)},
		},
	}
	wrapped60 := renderAGYStatusLine(snap60, 60, false, false)
	plain60 := ansi.Strip(wrapped60)
	for _, want := range []string{"auto", "Gemini 4 Neon", "high", "agent-harbor-workspace", "调研会话状态栏实现", "ctx 18%", "cache 74%", "gemini 5h 96% / 7d 88%"} {
		if !strings.Contains(plain60, want) {
			t.Fatalf("60-col wrapped AGY status line lost %q:\n%s", want, plain60)
		}
	}
	for _, row := range strings.Split(wrapped60, "\n") {
		if w := ansi.StringWidth(row); w > 60 {
			t.Fatalf("60-col row overflowed (%d > 60): %q", w, ansi.Strip(row))
		}
	}

	// 4. AGY Options UI: Status line field toggles Inherit -> Harbor across sizes.
	model, _ := formFixture()
	model.draft.Client = agyClient
	model.width, model.height = 104, 33
	_ = model.openAGYOptions(agyOptionEditor{returnScreen: "new-form", field: agyOptionStatusLine})
	var state tea.Model = model
	next, cmd := state.Update(uiKey("right"))
	state = settleApp(next, cmd)
	if got := state.(harborModel).agyEditor.value.StatusLine; got != "harbor" {
		t.Fatalf("AGY Status line quick-choice failed: %q", got)
	}
	for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}} {
		state, _ = state.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if frame := cleanUI(state.View().Content); !strings.Contains(frame, "Status line") || !strings.Contains(frame, "Harbor") {
			t.Fatalf("AGY Options missing Status line at %dx%d:\n%s", size[0], size[1], frame)
		}
	}
}

func TestCodexStatusSnapshotFeedsSessionsPreviewDetailsAndOverallCache(t *testing.T) {
	stateRoot := filepath.Join(t.TempDir(), "bridge-state")
	codexHome := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)
	if err := ensureHome(stateRoot); err != nil {
		t.Fatal(err)
	}

	threadID := "01912345-6789-7abc-8def-0123456789ab"
	// Rollout has 2 turns: turn 1 (1000 in, 500 cached = 50%), turn 2 (1000 in, 900 cached = 90%)
	// => Overall cumulative = 1400/2000 = 70%; Last turn = 90%!
	rolloutDir := filepath.Join(codexHome, "sessions", "2026", "11", "28")
	if err := os.MkdirAll(rolloutDir, 0700); err != nil {
		t.Fatal(err)
	}
	rolloutLines := []string{
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1","turn_attribution":{"turn_id":"t1","turn_trigger":"user"}}}`,
		`{"type":"turn_context","payload":{"turn_id":"t1","model":"gpt-6.2-sol"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":200000,"total_token_usage":{"input_tokens":1000,"cached_input_tokens":500,"total_tokens":1050},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":500,"total_tokens":1050}}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","error":null}}`,
		`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t2","turn_attribution":{"turn_id":"t2","turn_trigger":"user"}}}`,
		`{"type":"turn_context","payload":{"turn_id":"t2","model":"gpt-6.2-sol"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":200000,"total_token_usage":{"input_tokens":2000,"cached_input_tokens":1400,"total_tokens":2100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":900,"total_tokens":1050}}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t2","error":null}}`,
	}
	if err := os.WriteFile(filepath.Join(rolloutDir, "rollout-2026-11-28T12-00-00-"+threadID+".jsonl"), []byte(strings.Join(rolloutLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	provider := newCodexStatusLineProvider(codexStatusLineConfig{
		StateDir:    stateRoot,
		WorkspaceID: "ws-cx",
		SessionID:   "sess-cx-1",
		RunToken:    "run-cx-1",
		Mode:        "local",
		CodexHome:   codexHome,
		HomeDir:     "/Users/demo",
	})
	t.Cleanup(provider.stopSnapshots)
	st := codexStatusLineState{
		Config: codexSLConfig{StatuslineItems: []string{"model-with-reasoning", "current-dir", "thread-title"}},
		Account: codexSLAccount{RateLimits: []codexSLRateLimit{{
			LimitID:        "codex",
			PrimaryLimit:   &codexSLRateWindow{UsedPercent: 16, WindowMinutes: slInt(300)},
			SecondaryLimit: &codexSLRateWindow{UsedPercent: 62, WindowMinutes: slInt(10080)},
		}}},
		Thread: codexSLThread{
			ID:        threadID,
			Name:      slStr("Codex Preview Sync"),
			Model:     codexSLModel{DisplayName: "GPT-6.2-Sol", ID: "gpt-6.2-sol", Provider: "openai", ReasoningLevel: "high", ServiceTier: "fast"},
			Workspace: codexSLWorkspace{CWD: "/Users/demo/dev/agent-harbor-workspace"},
			Usage: codexSLUsage{
				Context: codexSLContext{ContextWindowSize: slInt64(200000), UsedPercentage: slFloat64(42)},
				Total:   &codexSLTokenUsage{TotalInputTokens: 2000, CacheReadInputTokens: 1400},
			},
		},
	}

	warmStatusLine(t, provider, st)
	plainBar := flattenUiTree(provider.render(st))
	// Bottom bar displays Overall cache (70%), not just last turn (90%)!
	if !strings.Contains(plainBar, "Cache 70%") {
		t.Fatalf("Codex bottom bar should show overall 70%% cache: %s", plainBar)
	}

	// Wait briefly for async non-blocking snapshot writer goroutine.
	var snap *codexStatusSnapshot
	var err error
	for range 40 {
		snap, err = readCodexStatusSnapshot(stateRoot, "ws-cx", "sess-cx-1", "run-cx-1")
		if err == nil && snap.Cache.TurnAvailable {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("readCodexStatusSnapshot failed: %v", err)
	}
	// Verify raw first-prompt / thread.name is NEVER persisted in codexStatusSnapshot!
	rawCodexSnap, _ := os.ReadFile(filepath.Join(stateRoot, "runtime", "codex-statusline", "ws-cx", "sess-cx-1", "run-cx-1.json"))
	if strings.Contains(string(rawCodexSnap), "Codex Preview Sync") || strings.Contains(string(rawCodexSnap), "thread_title") {
		t.Fatalf("codexStatusSnapshot persisted unverified thread.name: %s", rawCodexSnap)
	}
	if !snap.Cache.OverallAvailable || snap.Cache.OverallPercent != 70 || !snap.Cache.TurnAvailable || snap.Cache.TurnPercent != 90 {
		t.Fatalf("unexpected Codex snapshot cache: %+v", snap.Cache)
	}

	m := newHarborModel(&fakeApplicationService{})
	sv := sessionView{
		session: session{
			Version:          3,
			ID:               "sess-cx-1",
			Name:             "Codex Demo",
			CLI:              "codex",
			Mode:             "magpie",
			InstanceID:       "local-magpie",
			MagpieModel:      "group/fast",
			RunToken:         "run-cx-1",
			WorkingDirectory: "/Users/demo/dev/agent-harbor-workspace",
			Profile:          &profileBinding{WorkspaceID: "ws-cx", ProfileID: "p1", Client: "codex", EnvironmentID: "e1"},
		},
		CodexStatus: snap,
	}

	// Collapsed right-column preview: shows observed model + Fast, Ctx 42%, Overall Cache 70%, and Codex 5h 84% 7d 38%!
	headerCollapsed := cleanUI(strings.Join(m.previewHeaderContext(sv, 72, false), "\n"))
	for _, want := range []string{"GPT-6.2-Sol high · Fast", "Ctx 42%", "Cache 70%", "Codex 5h 84% 7d 38%"} {
		if !strings.Contains(headerCollapsed, want) {
			t.Fatalf("collapsed Codex preview missing %q:\n%s", want, headerCollapsed)
		}
	}
	if strings.Contains(headerCollapsed, "turn 90%") {
		t.Fatalf("collapsed Codex preview should not show per-turn breakdown:\n%s", headerCollapsed)
	}

	// Expanded (`o Context`) right-column preview: keeps configured `local-magpie/group/fast` AND observed model + dual cache!
	headerExpanded := cleanUI(strings.Join(m.previewHeaderContext(sv, 72, true), "\n"))
	for _, want := range []string{"local-magpie/group/fast", "GPT-6.2-Sol high · Fast", "Ctx 42% (200k)", "Cache 70% (turn 90%)", "Codex 5h 84% 7d 38%"} {
		if !strings.Contains(headerExpanded, want) {
			t.Fatalf("expanded Codex preview missing %q:\n%s", want, headerExpanded)
		}
	}

	// Details (`i`): shows CODEX STATUS with aligned Session cache (70%) and Turn cache (90%).
	details := cleanUI(m.details(sv))
	for _, want := range []string{"CODEX STATUS", "GPT-6.2-Sol high · Fast", "Session cache   70%", "Turn cache      90%", "Codex 5h        84% left", "Codex 7d        38% left"} {
		if !strings.Contains(details, want) {
			t.Fatalf("Codex Details missing %q:\n%s", want, details)
		}
	}

	// Cross-thread guard: if session's confirmed conversation is different (e.g. /resume conflict), hide snapshot!
	conflictSess := sv.session
	conflictSess.Conversation = &conversationEvidence{
		Status:    "observed",
		RunToken:  "run-cx-1",
		Reference: herdrIdentity{Agent: "codex", Kind: "id", Value: "01999999-9999-7999-8999-999999999999"},
	}
	if leaked := loadSessionCodexStatus(conflictSess); leaked != nil {
		t.Fatalf("cross-thread snapshot leaked onto mismatched session: %+v", leaked)
	}

	// Cleanup removes runtime snapshot directory; passive Inherit fallback works on BOTH same-run and resumed observed sessions!
	cleanupSessionCodexSnapshots(sv.session)
	if _, err := readCodexStatusSnapshot(stateRoot, "ws-cx", "sess-cx-1", "run-cx-1"); err == nil {
		t.Fatal("cleanupSessionCodexSnapshots did not remove snapshot")
	}
	resumedInheritSess := sv.session
	resumedInheritSess.CodexHome = codexHome
	resumedInheritSess.Conversation = &conversationEvidence{
		Status:    "observed",
		RunToken:  "prior-run-token",
		Reference: herdrIdentity{Agent: "codex", Kind: "id", Value: threadID},
	}
	passiveSnap := loadSessionCodexStatus(resumedInheritSess)
	if passiveSnap == nil || !passiveSnap.Cache.OverallAvailable || passiveSnap.Cache.OverallPercent != 70 || !passiveSnap.Cache.TurnAvailable || passiveSnap.Cache.TurnPercent != 90 {
		t.Fatalf("passive Inherit Codex rollout status fallback failed on resumed session: %+v", passiveSnap)
	}

	// CLI validation guard: `new --client agy --sandbox read-only` must still be rejected as Codex-only!
	if err := newSessionCommand("new", []string{"--dir", codexHome, "--client", "agy", "--sandbox", "read-only"}); err == nil {
		t.Fatal("new --client agy --sandbox read-only silently dropped Codex flag instead of rejecting it")
	}
}
