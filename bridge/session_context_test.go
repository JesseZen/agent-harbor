package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func float64Ptr(v float64) *float64 { return &v }
func int64Ptr(v int64) *int64       { return &v }
func intPtr(v int) *int             { return &v }

func TestResolveAGYAutoCompactTokens(t *testing.T) {
	cases := []struct {
		raw    string
		window int64
		want   int64
		ok     bool
	}{
		{"80%", 1_000_000, 800_000, true},
		{"80%", 200_000, 160_000, true},
		{"80%", 0, 0, false},
		{"800K", 1_000_000, 800_000, true},
		{"800k", 0, 800_000, true},
		{"0.5M", 1_000_000, 500_000, true},
		{"700000", 1_000_000, 700_000, true},
		{"", 1_000_000, 0, false},
		{"150%", 1_000_000, 0, false},
		{"-10%", 1_000_000, 0, false},
		{"bogus", 1_000_000, 0, false},
	}
	for _, tc := range cases {
		got, ok := resolveAGYAutoCompactTokens(tc.raw, tc.window)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("resolveAGYAutoCompactTokens(%q, %d) = (%d, %v), want (%d, %v)", tc.raw, tc.window, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBuildSessionContextReportAGYAndCodex(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 30, 0, 0, time.UTC)

	t.Run("AGY 1M window with 80% auto-compact at 72% used", func(t *testing.T) {
		v := sessionView{
			session: session{
				ID:         "sess-agy-1m",
				Name:       "agy-main",
				CLI:        agyClient,
				RunToken:   "run-1",
				AGYOptions: &agyOptions{Model: "gemini-4-neon-high", AutoCompact: "80%"},
				Conversation: &conversationEvidence{
					Reference: herdrIdentity{Agent: agyClient, Kind: "id", Value: "conv-1"},
				},
			},
			Status: "running",
			AGYStatus: &agyStatusSnapshot{
				SchemaVersion:  agyStatusSnapshotSchemaVersion,
				WorkspaceID:    "local",
				SessionID:      "sess-agy-1m",
				RunToken:       "run-1",
				UpdatedAt:      now,
				ConversationID: "conv-1",
				Model:          &agyStatusLineModel{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon High"},
				Context: &agyContextSnapshot{
					UsedPercentage:      float64Ptr(72.0),
					RemainingPercentage: float64Ptr(28.0),
					ContextWindowSize:   1_000_000,
				},
				Cache: agyCacheSnapshot{
					Available:             true,
					HitRatePercent:        float64Ptr(85.2),
					OverallAvailable:      true,
					OverallHitRatePercent: float64Ptr(71.4),
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		if !rep.Available {
			t.Fatalf("expected available report, got %+v", rep)
		}
		if rep.EffectiveLimitSource != "auto_compact" || rep.EffectiveLimitTokens != 800_000 {
			t.Fatalf("unexpected effective limit: %+v", rep)
		}
		if rep.UsedTokens == nil || *rep.UsedTokens != 720_000 {
			t.Fatalf("expected used_tokens=720000, got %+v", rep.UsedTokens)
		}
		if rep.UsedOfLimitPercentage == nil || *rep.UsedOfLimitPercentage != 90.0 {
			t.Fatalf("expected used_of_limit_percentage=90.0, got %+v", rep.UsedOfLimitPercentage)
		}
		if rep.RemainingToLimitTokens == nil || *rep.RemainingToLimitTokens != 80_000 {
			t.Fatalf("expected remaining_to_limit_tokens=80000, got %+v", rep.RemainingToLimitTokens)
		}
		if rep.RemainingToLimitPct == nil || *rep.RemainingToLimitPct != 10.0 {
			t.Fatalf("expected remaining_to_limit_percentage=10.0, got %+v", rep.RemainingToLimitPct)
		}
		if rep.CacheHitRatePercent == nil || *rep.CacheHitRatePercent != 71.4 {
			t.Fatalf("expected session cache 71.4, got %+v", rep.CacheHitRatePercent)
		}
		if rep.TurnCacheHitPercent == nil || *rep.TurnCacheHitPercent != 85.2 {
			t.Fatalf("expected turn cache 85.2, got %+v", rep.TurnCacheHitPercent)
		}
	})

	t.Run("AGY 200K window with 80% auto-compact at 72% used", func(t *testing.T) {
		v := sessionView{
			session: session{
				ID:         "sess-agy-200k",
				CLI:        agyClient,
				RunToken:   "run-2",
				AGYOptions: &agyOptions{AutoCompact: "80%"},
			},
			AGYStatus: &agyStatusSnapshot{
				SchemaVersion: agyStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "sess-agy-200k",
				RunToken:      "run-2",
				UpdatedAt:     now,
				Context: &agyContextSnapshot{
					UsedPercentage:    float64Ptr(72.0),
					ContextWindowSize: 200_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		if !rep.Available || rep.EffectiveLimitTokens != 160_000 || *rep.UsedTokens != 144_000 || *rep.RemainingToLimitTokens != 16_000 || *rep.UsedOfLimitPercentage != 90.0 {
			t.Fatalf("unexpected 200k report: %+v", rep)
		}
	})

	t.Run("AGY without auto-compact falls back to context_window", func(t *testing.T) {
		v := sessionView{
			session: session{ID: "sess-agy-win", CLI: agyClient, RunToken: "run-3"},
			AGYStatus: &agyStatusSnapshot{
				SchemaVersion: agyStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "sess-agy-win",
				RunToken:      "run-3",
				Context: &agyContextSnapshot{
					UsedPercentage:    float64Ptr(90.0),
					ContextWindowSize: 1_000_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		if !rep.Available || rep.EffectiveLimitSource != "context_window" || rep.EffectiveLimitTokens != 1_000_000 || *rep.UsedOfLimitPercentage != 90.0 || *rep.RemainingToLimitTokens != 100_000 {
			t.Fatalf("unexpected fallback report: %+v", rep)
		}
	})

	t.Run("AGY auto-compact exceeding window caps to context_window_size", func(t *testing.T) {
		v := sessionView{
			session: session{
				ID:         "sess-agy-cap",
				CLI:        agyClient,
				RunToken:   "run-cap",
				AGYOptions: &agyOptions{AutoCompact: "1.5M"},
			},
			AGYStatus: &agyStatusSnapshot{
				SchemaVersion: agyStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "sess-agy-cap",
				RunToken:      "run-cap",
				Context: &agyContextSnapshot{
					UsedPercentage:    float64Ptr(50.0),
					ContextWindowSize: 1_000_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		if !rep.Available || rep.EffectiveLimitSource != "auto_compact" || rep.EffectiveLimitTokens != 1_000_000 || *rep.UsedOfLimitPercentage != 50.0 {
			t.Fatalf("expected capped effective limit 1M, got %+v", rep)
		}
	})

	t.Run("AGY conversation mismatch rejects stale snapshot", func(t *testing.T) {
		v := sessionView{
			session: session{
				ID:       "sess-agy-mismatch",
				CLI:      agyClient,
				RunToken: "run-m",
				Conversation: &conversationEvidence{
					Reference: herdrIdentity{Agent: agyClient, Kind: "id", Value: "conv-a"},
				},
			},
			AGYStatus: &agyStatusSnapshot{
				SchemaVersion:  agyStatusSnapshotSchemaVersion,
				WorkspaceID:    "local",
				SessionID:      "sess-agy-mismatch",
				RunToken:       "run-m",
				ConversationID: "conv-b",
				Context: &agyContextSnapshot{
					UsedPercentage:    float64Ptr(80.0),
					ContextWindowSize: 1_000_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		if rep.Available || rep.UnavailableReason == "" {
			t.Fatalf("expected unavailable report on conversation mismatch, got %+v", rep)
		}
	})

	t.Run("Codex with AutoCompactTokenLimit", func(t *testing.T) {
		v := sessionView{
			session: session{
				ID:           "sess-codex-1",
				Name:         "codex-review",
				CLI:          "codex",
				RunToken:     "run-c1",
				CodexOptions: &codexOptions{AutoCompactTokenLimit: int64Ptr(250_000)},
			},
			CodexStatus: &codexStatusSnapshot{
				SchemaVersion: codexStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "sess-codex-1",
				RunToken:      "run-c1",
				UpdatedAt:     now,
				ThreadID:      "0195f1a2-3b4c-7d8e-9f01-23456789abcd",
				Model:         &codexStatusModelSnapshot{ID: "gpt-6.2-sol", DisplayName: "gpt-6.2-sol", ReasoningLevel: "high"},
				Context: &codexStatusContextSnapshot{
					UsedPercentage:    intPtr(75),
					ContextWindowSize: 300_000,
				},
				Cache: codexStatusCacheSnapshot{
					OverallAvailable: true,
					OverallPercent:   82,
					TurnAvailable:    true,
					TurnPercent:      91,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		if !rep.Available || rep.EffectiveLimitSource != "auto_compact" || rep.EffectiveLimitTokens != 250_000 {
			t.Fatalf("unexpected codex report: %+v", rep)
		}
		// 75% of 300,000 = 225,000 -> 90.0% of 250,000, 25,000 remaining.
		if *rep.UsedTokens != 225_000 || *rep.UsedOfLimitPercentage != 90.0 || *rep.RemainingToLimitTokens != 25_000 {
			t.Fatalf("unexpected codex headroom: %+v", rep)
		}
		if rep.Model != "gpt-6.2-sol high" {
			t.Fatalf("unexpected codex model display: %q", rep.Model)
		}
	})

	t.Run("Neutral CLI reports unavailable", func(t *testing.T) {
		v := sessionView{session: session{ID: "sess-claude-1", CLI: "claude"}}
		rep := buildSessionContextReport(v, "")
		if rep.Available || !strings.Contains(rep.UnavailableReason, "codex and agy") {
			t.Fatalf("unexpected neutral CLI report: %+v", rep)
		}
	})
}

func TestRunContextCommandSelfAndPeer(t *testing.T) {
	prevService := appService
	t.Cleanup(func() { appService = prevService })

	selfID := "11111111111111111111111111111111"
	peerID := "22222222222222222222222222222222"
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", t.TempDir())
	t.Setenv("HERDR_PANE_ID", "")
	t.Setenv("HERDR_SOCKET_PATH", "")

	fake := &fakeApplicationService{
		Sessions: []sessionView{
			{
				session: session{
					ID:         selfID,
					Name:       "self-agy",
					CLI:        agyClient,
					RunToken:   "run-self",
					AGYOptions: &agyOptions{},
				},
				Status: "running",
				AGYStatus: &agyStatusSnapshot{
					SchemaVersion: agyStatusSnapshotSchemaVersion,
					WorkspaceID:   "local",
					SessionID:     selfID,
					RunToken:      "run-self",
					Context: &agyContextSnapshot{
						UsedPercentage:    float64Ptr(72.0),
						ContextWindowSize: 1_000_000,
					},
				},
			},
			{
				session: session{
					ID:         peerID,
					Name:       "peer-agy",
					CLI:        agyClient,
					RunToken:   "run-peer",
					AGYOptions: &agyOptions{},
				},
				Status: "running",
				AGYStatus: &agyStatusSnapshot{
					SchemaVersion: agyStatusSnapshotSchemaVersion,
					WorkspaceID:   "local",
					SessionID:     peerID,
					RunToken:      "run-peer",
					Context: &agyContextSnapshot{
						UsedPercentage:    float64Ptr(50.0),
						ContextWindowSize: 1_000_000,
					},
				},
			},
		},
	}
	appService = fake

	t.Setenv("AGENT_HARBOR_SESSION_ID", selfID)
	t.Setenv(agyAutoCompactEnv, "80%")

	// Self query (no positional ID) inherits AGY_CLI_AUTO_COMPACT_OVERRIDE when AGYOptions.AutoCompact is empty.
	var selfOut bytes.Buffer
	if err := runContextCommand([]string{"--json"}, &selfOut); err != nil {
		t.Fatalf("runContextCommand self failed: %v", err)
	}
	var selfRep sessionContextReport
	if err := json.Unmarshal(selfOut.Bytes(), &selfRep); err != nil {
		t.Fatalf("decode self report: %v", err)
	}
	if selfRep.SessionID != selfID || selfRep.EffectiveLimitSource != "auto_compact" || selfRep.EffectiveLimitTokens != 800_000 {
		t.Fatalf("unexpected self report: %+v", selfRep)
	}

	// Peer query (explicit different ID) must NOT inherit caller's AGY_CLI_AUTO_COMPACT_OVERRIDE.
	var peerOut bytes.Buffer
	if err := runContextCommand([]string{peerID, "--json"}, &peerOut); err != nil {
		t.Fatalf("runContextCommand peer failed: %v", err)
	}
	var peerRep sessionContextReport
	if err := json.Unmarshal(peerOut.Bytes(), &peerRep); err != nil {
		t.Fatalf("decode peer report: %v", err)
	}
	if peerRep.SessionID != peerID || peerRep.EffectiveLimitSource != "context_window" || peerRep.EffectiveLimitTokens != 1_000_000 {
		t.Fatalf("caller env leaked into peer report: %+v", peerRep)
	}

	// Human-readable output smoke check.
	var textOut bytes.Buffer
	if err := runContextCommand(nil, &textOut); err != nil {
		t.Fatalf("runContextCommand text failed: %v", err)
	}
	if !strings.Contains(textOut.String(), "72%") || !strings.Contains(textOut.String(), "800k") || !strings.Contains(textOut.String(), "80k remaining") {
		t.Fatalf("unexpected text output:\n%s", textOut.String())
	}

	// Missing env and no ID errors cleanly.
	t.Setenv("AGENT_HARBOR_SESSION_ID", "")
	t.Setenv("AGENT_HARBOR_BRIDGE_SESSION", "")
	t.Setenv("HERDR_PANE_ID", "")
	if err := runContextCommand(nil, &bytes.Buffer{}); err == nil {
		t.Fatal("expected error when no session ID is available")
	}
}

func TestRunContextNoticeLifecycleDedupeAndReset(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)

	sessID := "33333333333333333333333333333333"
	runToken := "run-notice-1"
	convID := "conv-notice-1"
	now := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)

	rec := session{
		ID:         sessID,
		Name:       "agy-work",
		CLI:        agyClient,
		RunToken:   runToken,
		AGYOptions: &agyOptions{AutoCompact: "80%"},
		Conversation: &conversationEvidence{
			Reference: herdrIdentity{Agent: agyClient, Kind: "id", Value: convID},
		},
	}
	rawSessions, err := json.Marshal([]session{rec})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "sessions.json"), rawSessions, 0600); err != nil {
		t.Fatal(err)
	}

	writeSnap := func(usedPct float64, snapConvID string) {
		t.Helper()
		snap := agyStatusSnapshot{
			SchemaVersion:  agyStatusSnapshotSchemaVersion,
			WorkspaceID:    "local",
			SessionID:      sessID,
			RunToken:       runToken,
			UpdatedAt:      now,
			ConversationID: snapConvID,
			Context: &agyContextSnapshot{
				UsedPercentage:    float64Ptr(usedPct),
				ContextWindowSize: 1_000_000,
			},
		}
		if err := writeAGYStatusSnapshot(stateRoot, snap); err != nil {
			t.Fatalf("writeAGYStatusSnapshot: %v", err)
		}
	}

	callHook := func(args []string, stdinJSON string) (string, error) {
		t.Helper()
		var out, errBuf bytes.Buffer
		err := runContextNotice(args, strings.NewReader(stdinJSON), &out, &errBuf, func() time.Time { return now })
		return out.String(), err
	}

	// 1. Outside Harbor session -> {}.
	t.Setenv("AGENT_HARBOR_SESSION_ID", "")
	t.Setenv("AGENT_HARBOR_BRIDGE_SESSION", "")
	t.Setenv("AH_SESSION_RUN_TOKEN", "")
	writeSnap(75.0, convID)
	out, err := callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected {} outside Harbor, got %q err=%v", out, err)
	}

	t.Setenv("AGENT_HARBOR_SESSION_ID", sessID)
	t.Setenv("AH_SESSION_RUN_TOKEN", runToken)

	// 2. Dry-run conversationId -> {} without writing notice state.
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"dry-run-00000000-0000-4000-8000-000000000001"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected {} on dry-run, got %q err=%v", out, err)
	}
	if _, err := readContextNoticeState(stateRoot, "local", sessID, runToken); !os.IsNotExist(err) {
		t.Fatalf("expected no state file written during dry-run, got err=%v", err)
	}

	// 3. Below 90% of compact limit (70% of 1M = 87.5% of 800k) -> {}.
	writeSnap(70.0, convID)
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected {} below 90%% of limit, got %q err=%v", out, err)
	}

	// 4. Conversation ID mismatch -> {}.
	writeSnap(72.0, "conv-other")
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected {} on conversation mismatch, got %q err=%v", out, err)
	}

	// 5. Crosses 90% of compact limit (72% of 1M = 720k / 800k = 90%) -> emits PreInvocation injectSteps.
	writeSnap(72.0, convID)
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil {
		t.Fatalf("hook call failed: %v", err)
	}
	okJSON, note := validateClientHookStdout(agyClient, "PreInvocation", out)
	if !okJSON || !strings.Contains(note, "injectSteps=1") {
		t.Fatalf("unexpected PreInvocation stdout contract: ok=%v note=%q out=%q", okJSON, note, out)
	}
	for _, want := range []string{"72%", "720k", "1M", "90%", "800k", "80k", "Informational only"} {
		if !strings.Contains(out, want) {
			t.Fatalf("notice missing %q in %q", want, out)
		}
	}

	// Verify state file permissions 0600.
	statePath, err := contextNoticeStatePath(stateRoot, "local", sessID, runToken)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(statePath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected state file mode 0600, got %v err=%v", info, err)
	}

	// 6. Subsequent call at 75% (93.8% of limit) -> deduplicated {}.
	writeSnap(75.0, convID)
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected deduplicated {}, got %q err=%v", out, err)
	}

	// 7. Small dip to 70% (87.5% of limit, within 10pp hysteresis of 90%) -> stays triggered, no re-notify at 73%.
	writeSnap(70.0, convID)
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected {} on small dip, got %q err=%v", out, err)
	}
	writeSnap(73.0, convID)
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected {} without compact reset, got %q err=%v", out, err)
	}

	// 8. Compaction drops usage to 24% (30% of limit, well below 80%) -> resets state, emits {}.
	writeSnap(24.0, convID)
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected {} after compaction drop, got %q err=%v", out, err)
	}
	st, err := readContextNoticeState(stateRoot, "local", sessID, runToken)
	if err != nil || len(st.TriggeredLevels) != 0 {
		t.Fatalf("expected triggered levels reset after compaction, got %+v err=%v", st, err)
	}

	// 9. Rising back to 73% (91.3% of limit) after compaction triggers notice again once.
	writeSnap(73.0, convID)
	out, err = callHook([]string{"--at", "90%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || !strings.Contains(out, "injectSteps") {
		t.Fatalf("expected re-notification after compaction reset, got %q err=%v", out, err)
	}

	// 10. Multi-threshold jump (85%,95%): jumping from 20% straight to 77% (96.3%) emits one notice and marks both triggered.
	writeSnap(20.0, convID)
	_, _ = callHook([]string{"--at", "85%,95%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	writeSnap(77.0, convID)
	out, err = callHook([]string{"--at", "85%,95%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || !strings.Contains(out, "injectSteps") {
		t.Fatalf("expected single notice on multi-threshold jump, got %q err=%v", out, err)
	}
	out, err = callHook([]string{"--at", "85%,95%", "--state-dir", stateRoot}, `{"conversationId":"`+convID+`"}`)
	if err != nil || strings.TrimSpace(out) != "{}" {
		t.Fatalf("expected dedupe after multi-threshold jump, got %q err=%v", out, err)
	}

	// 11. Invalid threshold returns error.
	if _, err := callHook([]string{"--at", "150%", "--state-dir", stateRoot}, `{}`); err == nil {
		t.Fatal("expected error for invalid --at threshold")
	}

	// 12. Cleanup removes session runtime notice directory.
	cleanupSessionContextNotices(rec)
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("expected cleanupSessionContextNotices to remove %s, err=%v", statePath, err)
	}
}

func TestCodexCompactCapPostTurnAndInheritedConfig(t *testing.T) {
	t.Run("auto-compact exceeding window caps to context_window_size without double-discounting", func(t *testing.T) {
		v := sessionView{
			session: session{
				ID:           "44444444444444444444444444444444",
				CLI:          "codex",
				RunToken:     "run-c-cap",
				CodexOptions: &codexOptions{AutoCompactTokenLimit: int64Ptr(280_000)},
			},
			CodexStatus: &codexStatusSnapshot{
				SchemaVersion: codexStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "44444444444444444444444444444444",
				RunToken:      "run-c-cap",
				Context: &codexStatusContextSnapshot{
					UsedTokens:        int64Ptr(252_000),
					UsedPercentage:    intPtr(84),
					ContextWindowSize: 300_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		// 280k <= 300k stays 280k; exact 252k -> 90.0% of 280k, 28k remaining, not estimated.
		if !rep.Available || rep.UsedTokensEstimated || rep.EffectiveLimitSource != "auto_compact" || rep.EffectiveLimitTokens != 280_000 || *rep.UsedTokens != 252_000 || *rep.UsedOfLimitPercentage != 90.0 || *rep.RemainingToLimitTokens != 28_000 {
			t.Fatalf("unexpected codex exact-token report: %+v", rep)
		}
	})

	t.Run("exact UsedTokens preserves sub-percent headroom", func(t *testing.T) {
		v := sessionView{
			session: session{
				ID:           "44444444444444444444444444444447",
				CLI:          "codex",
				RunToken:     "run-c-exact",
				CodexOptions: &codexOptions{AutoCompactTokenLimit: int64Ptr(900_000)},
			},
			CodexStatus: &codexStatusSnapshot{
				SchemaVersion: codexStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "44444444444444444444444444444447",
				RunToken:      "run-c-exact",
				Context: &codexStatusContextSnapshot{
					UsedTokens:        int64Ptr(899_600),
					UsedPercentage:    intPtr(90),
					ContextWindowSize: 1_000_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		if !rep.Available || rep.UsedTokensEstimated || *rep.UsedTokens != 899_600 || *rep.RemainingToLimitTokens != 400 {
			t.Fatalf("expected exact 400 token headroom, got %+v", rep)
		}
	})

	t.Run("explicit post-turn compact 0 disables inheritance from CODEX_HOME config.toml", func(t *testing.T) {
		codexHome := t.TempDir()
		if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model_post_turn_compact_threshold_percent = 70\n"), 0600); err != nil {
			t.Fatal(err)
		}
		v := sessionView{
			session: session{
				ID:           "44444444444444444444444444444448",
				CLI:          "codex",
				RunToken:     "run-c-pt0",
				CodexHome:    codexHome,
				CodexOptions: &codexOptions{PostTurnCompactPercent: int64Ptr(0)},
			},
			CodexStatus: &codexStatusSnapshot{
				SchemaVersion: codexStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "44444444444444444444444444444448",
				RunToken:      "run-c-pt0",
				Context: &codexStatusContextSnapshot{
					UsedPercentage:    intPtr(50),
					ContextWindowSize: 300_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		if !rep.Available || rep.EffectiveLimitSource != "context_window" || rep.EffectiveLimitTokens != 300_000 || rep.AutoCompactSetting != "" {
			t.Fatalf("explicit post-turn 0 must disable inherited 70%%, got %+v", rep)
		}
	})

	t.Run("post-turn compact tighter than auto-compact wins", func(t *testing.T) {
		v := sessionView{
			session: session{
				ID:       "44444444444444444444444444444445",
				CLI:      "codex",
				RunToken: "run-c-pt",
				CodexOptions: &codexOptions{
					AutoCompactTokenLimit:  int64Ptr(260_000),
					PostTurnCompactPercent: int64Ptr(70),
				},
			},
			CodexStatus: &codexStatusSnapshot{
				SchemaVersion: codexStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "44444444444444444444444444444445",
				RunToken:      "run-c-pt",
				Context: &codexStatusContextSnapshot{
					UsedPercentage:    intPtr(63),
					ContextWindowSize: 300_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		// 70% of 300k = 210k; 63% of 300k = 189k -> 90% of 210k.
		if !rep.Available || rep.EffectiveLimitSource != "post_turn_compact" || rep.EffectiveLimitTokens != 210_000 || *rep.UsedOfLimitPercentage != 90.0 {
			t.Fatalf("unexpected codex post-turn report: %+v", rep)
		}
	})

	t.Run("inherits model_auto_compact_token_limit from CODEX_HOME config.toml", func(t *testing.T) {
		codexHome := t.TempDir()
		if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model_auto_compact_token_limit = 200000\n"), 0600); err != nil {
			t.Fatal(err)
		}
		v := sessionView{
			session: session{
				ID:        "44444444444444444444444444444446",
				CLI:       "codex",
				RunToken:  "run-c-inh",
				CodexHome: codexHome,
			},
			CodexStatus: &codexStatusSnapshot{
				SchemaVersion: codexStatusSnapshotSchemaVersion,
				WorkspaceID:   "local",
				SessionID:     "44444444444444444444444444444446",
				RunToken:      "run-c-inh",
				Context: &codexStatusContextSnapshot{
					UsedPercentage:    intPtr(60),
					ContextWindowSize: 300_000,
				},
			},
		}
		rep := buildSessionContextReport(v, "")
		// 60% of 300k = 180k -> 90% of inherited 200k.
		if !rep.Available || rep.EffectiveLimitSource != "auto_compact" || rep.EffectiveLimitTokens != 200_000 || *rep.UsedOfLimitPercentage != 90.0 {
			t.Fatalf("unexpected inherited codex config report: %+v", rep)
		}
	})
}

func TestAGYStatusSnapshotCapturesInheritedAutoCompactForPeerQueries(t *testing.T) {
	t.Setenv(agyAutoCompactEnv, "80%")
	now := time.Date(2026, 12, 1, 1, 10, 0, 0, time.UTC)
	snap := buildAGYStatusSnapshot("local", "55555555555555555555555555555555", "run-agy-inh", agyStatusLineInput{
		ConversationID: "conv-agy-inh",
		ContextWindow: &agyStatusLineContext{
			UsedPercentage:    float64Ptr(72.0),
			ContextWindowSize: 1_000_000,
		},
	}, now)
	if snap.Context == nil || snap.Context.AutoCompactOverride != "80%" {
		t.Fatalf("expected snapshot to capture AutoCompactOverride=80%%, got %+v", snap.Context)
	}
	// Peer query with empty caller env still sees 800k limit from target snapshot.
	v := sessionView{
		session: session{
			ID:       "55555555555555555555555555555555",
			CLI:      agyClient,
			RunToken: "run-agy-inh",
		},
		AGYStatus: &snap,
	}
	rep := buildSessionContextReport(v, "")
	if !rep.Available || rep.EffectiveLimitSource != "auto_compact" || rep.EffectiveLimitTokens != 800_000 || *rep.UsedOfLimitPercentage != 90.0 {
		t.Fatalf("expected peer query to use snapshot auto_compact_override, got %+v", rep)
	}
}

func TestContextNoticeConcurrencyStaleInputAndLowThresholdReset(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)

	sessID := "66666666666666666666666666666666"
	runToken := "run-current"
	convID := "conv-strict-1"
	now := time.Date(2026, 12, 1, 1, 20, 0, 0, time.UTC)

	rec := session{
		ID:         sessID,
		CLI:        agyClient,
		RunToken:   runToken,
		AGYOptions: &agyOptions{AutoCompact: "80%"},
		Conversation: &conversationEvidence{
			Reference: herdrIdentity{Agent: agyClient, Kind: "id", Value: convID},
		},
	}
	rawSessions, _ := json.Marshal([]session{rec})
	if err := os.WriteFile(filepath.Join(stateRoot, "sessions.json"), rawSessions, 0600); err != nil {
		t.Fatal(err)
	}
	writeSnap := func(tok string, usedPct float64, snapConv string) {
		t.Helper()
		if err := writeAGYStatusSnapshot(stateRoot, agyStatusSnapshot{
			SchemaVersion:  agyStatusSnapshotSchemaVersion,
			WorkspaceID:    "local",
			SessionID:      sessID,
			RunToken:       tok,
			UpdatedAt:      now,
			ConversationID: snapConv,
			Context: &agyContextSnapshot{
				UsedPercentage:    float64Ptr(usedPct),
				ContextWindowSize: 1_000_000,
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("AGENT_HARBOR_SESSION_ID", sessID)

	// 1. Stale AH_SESSION_RUN_TOKEN after restart must NOT read old run snapshot.
	writeSnap("run-stale", 75.0, convID)
	writeSnap(runToken, 75.0, convID)
	t.Setenv("AH_SESSION_RUN_TOKEN", "run-stale")
	var out bytes.Buffer
	if err := runContextNotice([]string{"--at", "90%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected {} for stale run token, got %q err=%v", out.String(), err)
	}

	t.Setenv("AH_SESSION_RUN_TOKEN", runToken)

	// 2. Malformed JSON, empty stdin, empty conversationId, or empty snapshot conversationId all fail open to {}.
	for _, badIn := range []string{"", "{not-json", `{"hookEventName":"PreInvocation"}`} {
		out.Reset()
		if err := runContextNotice([]string{"--at", "90%", "--state-dir", stateRoot}, strings.NewReader(badIn), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || strings.TrimSpace(out.String()) != "{}" {
			t.Fatalf("expected {} for bad stdin %q, got %q err=%v", badIn, out.String(), err)
		}
	}
	writeSnap(runToken, 75.0, "")
	out.Reset()
	if err := runContextNotice([]string{"--at", "90%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected {} when snapshot has empty ConversationID, got %q err=%v", out.String(), err)
	}

	// 3. Concurrent invocations on the same run must emit exactly ONE notice.
	writeSnap(runToken, 75.0, convID)
	const workers = 6
	results := make(chan string, workers)
	for i := 0; i < workers; i++ {
		go func() {
			var b bytes.Buffer
			_ = runContextNotice([]string{"--at", "90%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &b, &bytes.Buffer{}, func() time.Time { return now })
			results <- strings.TrimSpace(b.String())
		}()
	}
	emitted := 0
	for i := 0; i < workers; i++ {
		r := <-results
		if strings.Contains(r, "injectSteps") {
			emitted++
		} else if r != "{}" {
			t.Fatalf("unexpected concurrent output: %q", r)
		}
	}
	if emitted != 1 {
		t.Fatalf("expected exactly 1 concurrent notice, got %d", emitted)
	}

	// 4. Low threshold (--at 5%): dropping to 0% must rearm and allow re-triggering.
	writeSnap(runToken, 0.0, convID)
	out.Reset()
	_ = runContextNotice([]string{"--at", "5%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now })
	// 5% of 800k = 40k = 4% of 1M.
	writeSnap(runToken, 4.0, convID)
	out.Reset()
	if err := runContextNotice([]string{"--at", "5%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || !strings.Contains(out.String(), "injectSteps") {
		t.Fatalf("expected first 5%% notice, got %q err=%v", out.String(), err)
	}
	writeSnap(runToken, 0.0, convID)
	out.Reset()
	_ = runContextNotice([]string{"--at", "5%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now })
	writeSnap(runToken, 4.0, convID)
	out.Reset()
	if err := runContextNotice([]string{"--at", "5%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || !strings.Contains(out.String(), "injectSteps") {
		t.Fatalf("expected 5%% threshold to rearm after dropping to 0%%, got %q err=%v", out.String(), err)
	}
}

func TestLoadSingleSessionViewForContextSkipsUnrelatedSessions(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)

	targetID := "77777777777777777777777777777777"
	otherID := "88888888888888888888888888888888"
	now := time.Date(2026, 12, 1, 1, 30, 0, 0, time.UTC)

	records := []session{
		{
			ID:         targetID,
			Name:       "fast-agy",
			CLI:        agyClient,
			RunToken:   "run-fast",
			Started:    true,
			AGYOptions: &agyOptions{AutoCompact: "80%"},
		},
		{
			ID:          otherID,
			Name:        "slow-magpie",
			CLI:         "codex",
			Mode:        "magpie",
			MagpieURL:   "http://192.0.2.1:9999", // unreachable RFC 5737 address
			MagpieModel: "gpt-6.2-sol",
			Started:     true,
		},
	}
	raw, _ := json.Marshal(records)
	if err := os.WriteFile(filepath.Join(stateRoot, "sessions.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeAGYStatusSnapshot(stateRoot, agyStatusSnapshot{
		SchemaVersion:  agyStatusSnapshotSchemaVersion,
		WorkspaceID:    "local",
		SessionID:      targetID,
		RunToken:       "run-fast",
		UpdatedAt:      now,
		ConversationID: "conv-fast",
		Context: &agyContextSnapshot{
			UsedPercentage:    float64Ptr(72.0),
			ContextWindowSize: 1_000_000,
		},
	}); err != nil {
		t.Fatal(err)
	}

	prevService := appService
	appService = harborService{}
	t.Cleanup(func() { appService = prevService })

	start := time.Now()
	var out bytes.Buffer
	if err := runContextCommand([]string{"--json", targetID}, &out); err != nil {
		t.Fatalf("runContextCommand direct lookup failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("direct context lookup took too long (%v); may have probed unrelated sessions", elapsed)
	}
	var rep sessionContextReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if !rep.Available || rep.SessionID != targetID || *rep.UsedOfLimitPercentage != 90.0 {
		t.Fatalf("unexpected direct lookup report: %+v", rep)
	}
}

func TestContextNoticeStatusLineRearmAndTinyThreshold(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)

	sessID := "99999999999999999999999999999999"
	runToken := "run-rearm-1"
	convID := "conv-rearm-1"
	now := time.Date(2026, 12, 1, 1, 40, 0, 0, time.UTC)

	rec := session{
		ID:         sessID,
		CLI:        agyClient,
		RunToken:   runToken,
		AGYOptions: &agyOptions{AutoCompact: "80%"},
	}
	raw, _ := json.Marshal([]session{rec})
	if err := os.WriteFile(filepath.Join(stateRoot, "sessions.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_SESSION_ID", sessID)
	t.Setenv("AH_SESSION_RUN_TOKEN", runToken)

	writeViaStatusLine := func(usedPct float64) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"conversation_id": convID,
			"context_window": map[string]any{
				"used_percentage":     usedPct,
				"context_window_size": 1_000_000,
			},
		})
		if err := runAGYStatusLine(t.Context(), []string{"--state-dir", stateRoot, "--workspace", "local", "--session", sessID, "--run", runToken, "--quiet"}, bytes.NewReader(payload), &bytes.Buffer{}, &bytes.Buffer{}, func() time.Time { return now }); err != nil {
			t.Fatalf("runAGYStatusLine(%.4f): %v", usedPct, err)
		}
	}

	// 1. Fire notice at 73% (91.25% of 800k).
	writeViaStatusLine(73.0)
	var out bytes.Buffer
	if err := runContextNotice([]string{"--at", "90%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || !strings.Contains(out.String(), "injectSteps") {
		t.Fatalf("expected initial notice, got %q err=%v", out.String(), err)
	}

	// 2. Compaction publishes a low snapshot (20%), then immediately gets overwritten by a high snapshot (74%)
	// BEFORE the next PreInvocation hook runs. The statusline writer must have already rearmed the notice!
	writeViaStatusLine(20.0)
	writeViaStatusLine(74.0)
	out.Reset()
	if err := runContextNotice([]string{"--at", "90%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || !strings.Contains(out.String(), "injectSteps") {
		t.Fatalf("expected rearmed notice after transient low statusline snapshot, got %q err=%v", out.String(), err)
	}

	// 3. Tiny positive threshold (--at 0.01%): must NOT fire at 0%, fires at 0.01%, rearms at 0%.
	writeViaStatusLine(0.0)
	out.Reset()
	if err := runContextNotice([]string{"--at", "0.01%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected {} at 0%% for --at 0.01%%, got %q err=%v", out.String(), err)
	}
	writeViaStatusLine(0.01)
	out.Reset()
	if err := runContextNotice([]string{"--at", "0.01%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || !strings.Contains(out.String(), "injectSteps") {
		t.Fatalf("expected notice at 0.01%% for --at 0.01%%, got %q err=%v", out.String(), err)
	}
	writeViaStatusLine(0.0)
	writeViaStatusLine(0.01)
	out.Reset()
	if err := runContextNotice([]string{"--at", "0.01%", "--state-dir", stateRoot}, strings.NewReader(`{"conversationId":"`+convID+`"}`), &out, &bytes.Buffer{}, func() time.Time { return now }); err != nil || !strings.Contains(out.String(), "injectSteps") {
		t.Fatalf("expected 0.01%% threshold to rearm after 0%%, got %q err=%v", out.String(), err)
	}
}
