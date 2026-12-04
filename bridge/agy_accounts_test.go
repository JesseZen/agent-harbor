package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type panicRoundTripper struct{}

func (panicRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("unexpected outbound HTTP request in M4 Tier-1 AGY Accounts: %s %s", req.Method, req.URL.String())
}

func TestAGYAccountSnapshotAggregationAndZeroNetwork(t *testing.T) {
	root := visibilityTestRoot(t)
	prevTransport := http.DefaultTransport
	http.DefaultTransport = panicRoundTripper{}
	t.Cleanup(func() { http.DefaultTransport = prevTransport })

	h := harborService{}

	// 1. No sessions / no snapshots -> empty passive state, zero network calls.
	emptySnap, err := h.InspectAGYAccount(context.Background())
	if err != nil {
		t.Fatalf("InspectAGYAccount on empty workspace failed: %v", err)
	}
	if emptySnap.Observed {
		t.Fatalf("expected Observed=false on empty workspace, got %+v", emptySnap)
	}

	// 2. Seed two managed AGY sessions and one Codex session.
	now := time.Now().UTC().Truncate(time.Second)
	sOld := session{
		Version:  3,
		ID:       strings.Repeat("a", 32),
		Name:     "AGY Old",
		CLI:      agyClient,
		Mode:     "local",
		RunToken: "run-old-1",
	}
	sNew := session{
		Version:  3,
		ID:       strings.Repeat("b", 32),
		Name:     "AGY New",
		CLI:      agyClient,
		Mode:     "local",
		RunToken: "run-new-2",
	}
	sCodex := session{
		Version:  3,
		ID:       strings.Repeat("c", 32),
		Name:     "Codex Session",
		CLI:      "codex",
		Mode:     "local",
		RunToken: "run-codex-1",
	}
	if err := withSessions(func([]session) ([]session, error) { return []session{sOld, sNew, sCodex}, nil }); err != nil {
		t.Fatal(err)
	}

	// Write older snapshot for sOld, newer snapshot for sNew (previous run), and an empty-account ping for sNew current run.
	fHigh := 0.84
	fMid := 0.45
	fLow := 0.12
	amt := 320.0
	resetSecs := int64(172800)

	if err := writeAGYStatusSnapshot(root, agyStatusSnapshot{
		SchemaVersion: agyStatusSnapshotSchemaVersion,
		WorkspaceID:   "local",
		SessionID:     sOld.ID,
		RunToken:      sOld.RunToken,
		UpdatedAt:     now.Add(-2 * time.Hour),
		Email:         "old@example.test",
		PlanTier:      "Free",
		Quota: map[string]agyQuotaBucket{
			"gemini-pro": {RemainingFraction: &fLow},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if err := writeAGYStatusSnapshot(root, agyStatusSnapshot{
		SchemaVersion: agyStatusSnapshotSchemaVersion,
		WorkspaceID:   "local",
		SessionID:     sNew.ID,
		RunToken:      "run-new-1",
		UpdatedAt:     now.Add(-2 * time.Minute),
		Email:         "fresh@example.test",
		PlanTier:      "Enterprise",
		ClientVersion: "1.5.18",
		Quota: map[string]agyQuotaBucket{
			"a-gemini-high":      {RemainingFraction: &fHigh, ResetInSeconds: &resetSecs},
			"b-claude-mid":       {RemainingFraction: &fMid, ResetTime: "2026-11-30T12:00:00Z"},
			"c-flash-low":        {RemainingFraction: &fLow},
			"d-enterprise-creds": {RemainingAmount: &amt, Unit: "credits"},
			"e-disabled":         {Disabled: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Newer snapshot with NO email/plan/quota must NOT clobber the observed account snapshot.
	if err := writeAGYStatusSnapshot(root, agyStatusSnapshot{
		SchemaVersion: agyStatusSnapshotSchemaVersion,
		WorkspaceID:   "local",
		SessionID:     sNew.ID,
		RunToken:      sNew.RunToken,
		UpdatedAt:     now.Add(-10 * time.Second),
		Model:         &agyStatusLineModel{ID: "gemini-3-pro"},
	}); err != nil {
		t.Fatal(err)
	}

	// Write a mismatched/tampered JSON file in sNew dir -> must be ignored safely.
	badPath := filepath.Join(root, "runtime", "agy-statusline", "local", sNew.ID, "tampered.json")
	if err := os.WriteFile(badPath, []byte(`{"schema_version":1,"workspace_id":"local","session_id":"wrong","run_token":"tampered","updated_at":"2099-01-01T00:00:00Z","email":"evil@example.test"}`), 0600); err != nil {
		t.Fatal(err)
	}

	snap, err := h.InspectAGYAccount(context.Background())
	if err != nil {
		t.Fatalf("InspectAGYAccount failed: %v", err)
	}
	if !snap.Observed {
		t.Fatalf("expected Observed=true, got %+v", snap)
	}
	if snap.Email != "fresh@example.test" || snap.PlanTier != "Enterprise" || snap.SessionName != "AGY New" || snap.ClientVersion != "1.5.18" {
		t.Fatalf("unexpected aggregated snapshot: %+v", snap)
	}
	if len(snap.Quota) != 5 {
		t.Fatalf("expected 5 quota buckets, got %+v", snap.Quota)
	}
	if snap.Quota["d-enterprise-creds"].RemainingAmount == nil || *snap.Quota["d-enterprise-creds"].RemainingAmount != 320 || snap.Quota["d-enterprise-creds"].Unit != "credits" {
		t.Fatalf("remaining_amount bucket corrupted: %+v", snap.Quota["d-enterprise-creds"])
	}
	if isAGYAccountStale(snap.UpdatedAt, now) {
		t.Fatalf("2m old snapshot should not be stale")
	}
	if !isAGYAccountStale(now.Add(-31*time.Minute), now) {
		t.Fatalf("31m old snapshot should be stale")
	}
}

func TestAGYAccountsUIRenderingEmptyPopulatedStaleAndBuckets(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	os.Unsetenv("NO_COLOR")
	old := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = old })

	// 1. Empty state across 4 popup sizes + NO_COLOR/ASCII.
	for _, size := range [][2]int{{105, 33}, {57, 21}, {41, 16}, {46, 15}} {
		m := newHarborModel(&fakeApplicationService{})
		m.screen, m.width, m.height = "accounts", size[0], size[1]
		m.reconcileAccountRow()
		if !m.agyAccountFocused() {
			t.Fatalf("AGY-only accounts should focus %s, got %q", agyAccountRowID, m.uiFocus)
		}
		rendered := ansi.Strip(m.View().Content)
		if !strings.Contains(rendered, "Antigravity") || strings.Contains(rendered, "Antigravity (Not supported)") {
			t.Fatalf("size %v missing Antigravity Tier-1 header:\n%s", size, rendered)
		}
		if !strings.Contains(rendered, "/usage") || !strings.Contains(rendered, "No login") {
			t.Fatalf("size %v missing empty-state guidance:\n%s", size, rendered)
		}
		if !strings.Contains(rendered, "Switch account") {
			t.Fatalf("size %v missing Switch account action:\n%s", size, rendered)
		}
		for _, line := range strings.Split(rendered, "\n") {
			if ansi.StringWidth(line) > size[0] {
				t.Fatalf("size %v line overflow (%d > %d): %q", size, ansi.StringWidth(line), size[0], line)
			}
		}
	}

	// 2. Populated snapshot with all 3 remaining_fraction color tiers + remaining_amount + reset + stale.
	fHigh, fMid, fLow, amt := 0.84, 0.45, 0.15, 320.0
	resetSecs := int64(172800)
	freshSnap := agyAccountSnapshot{
		Observed:      true,
		Email:         "demo@example.com",
		PlanTier:      "Enterprise",
		UpdatedAt:     time.Now().Add(-2 * time.Minute),
		SessionName:   "Demo AGY",
		ClientVersion: "1.5.18",
		Quota: map[string]agyQuotaBucket{
			"a-gemini-high":      {RemainingFraction: &fHigh, ResetInSeconds: &resetSecs},
			"b-claude-mid":       {RemainingFraction: &fMid},
			"c-flash-low":        {RemainingFraction: &fLow},
			"d-enterprise-creds": {RemainingAmount: &amt, Unit: "credits"},
			"e-disabled":         {Disabled: true},
		},
	}

	for _, size := range [][2]int{{105, 33}, {57, 21}, {41, 16}, {46, 15}} {
		m := newHarborModel(&fakeApplicationService{AGYAccount: &freshSnap})
		m.screen, m.width, m.height = "accounts", size[0], size[1]
		m.agyAccount = &freshSnap
		m.reconcileAccountRow()

		rawView := m.View().Content
		plain := ansi.Strip(rawView)
		fullContent := ansi.Strip(strings.Join(m.accountContent().Lines, "\n"))
		for _, want := range []string{"demo@example.com", "ent.", "84%", "45%", "15%", "320 credits", "disabled"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("size %v missing %q in populated Accounts:\n%s", size, want, plain)
			}
		}
		if size[0] >= 105 && !strings.Contains(plain, "resets in 1d 23h") {
			t.Fatalf("size %v missing reset in wide populated Accounts:\n%s", size, plain)
		}
		if !strings.Contains(fullContent, "OS Keychain · single login") && !strings.Contains(fullContent, "Keychain · single") {
			t.Fatalf("size %v missing OS Keychain single-login indicator in Accounts:\n%s", size, fullContent)
		}
		if strings.Contains(plain, "320%") {
			t.Fatalf("size %v coerced remaining_amount to percentage:\n%s", size, plain)
		}
		// Verify semantic colors for remaining_fraction tiers (green ok, yellow warn, red bad).
		if !strings.Contains(rawView, paint(fg("ok"), "84% ")) {
			t.Fatalf("size %v expected ok (green) color for 84%%", size)
		}
		if !strings.Contains(rawView, paint(fg("warn"), "45% ")) {
			t.Fatalf("size %v expected warn (yellow) color for 45%%", size)
		}
		if !strings.Contains(rawView, paint(fg("bad"), "15% ")) {
			t.Fatalf("size %v expected bad (red) color for 15%%", size)
		}
		// Check width safety.
		for _, line := range strings.Split(plain, "\n") {
			if ansi.StringWidth(line) > size[0] {
				t.Fatalf("size %v populated line overflow (%d > %d): %q", size, ansi.StringWidth(line), size[0], line)
			}
		}
	}

	// 3. Stale snapshot indication + detail view.
	staleSnap := freshSnap
	staleSnap.UpdatedAt = time.Now().Add(-3 * time.Hour)
	m := newHarborModel(&fakeApplicationService{AGYAccount: &staleSnap})
	m.screen, m.width, m.height = "accounts", 105, 33
	m.agyAccount = &staleSnap
	m.reconcileAccountRow()
	stalePlain := ansi.Strip(m.View().Content)
	if !strings.Contains(stalePlain, "OS Keychain · stale") {
		t.Fatalf("expected OS Keychain · stale indication in overview:\n%s", stalePlain)
	}

	// Open AGY detail via Enter.
	next, _ := m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.screen != "accounts-agy-detail" {
		t.Fatalf("expected accounts-agy-detail, got %q", m.screen)
	}
	detailPlain := ansi.Strip(m.View().Content)
	for _, want := range []string{
		"Antigravity account details",
		"demo@example.com",
		"Enterprise",
		"stale",
		"zero Google API requests",
		"320 credits",
		"84%",
		"Shared OS Keychain",
		"Tier-2 isolated file-backed profiles are disabled",
	} {
		if !strings.Contains(detailPlain, want) {
			t.Fatalf("detail view missing %q:\n%s", want, detailPlain)
		}
	}
	// Esc returns to accounts with focus kept on account-agy.
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "accounts" || !m.agyAccountFocused() {
		t.Fatalf("Esc from AGY detail lost focus: screen=%q focus=%q", m.screen, m.uiFocus)
	}

	// 4. NO_COLOR + ASCII mode.
	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	asciiView := m.View().Content
	if strings.Contains(asciiView, "\x1b[") {
		t.Fatalf("NO_COLOR view still contained ANSI escapes: %q", asciiView)
	}
	if !strings.Contains(asciiView, "84%") || !strings.Contains(asciiView, "320 credits") {
		t.Fatalf("ASCII view missing quota values:\n%s", asciiView)
	}
}

func TestAGYAccountsRealFourBucketLayoutAndEpochZero(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	os.Unsetenv("NO_COLOR")
	old := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = old })

	now := time.Now().UTC()
	snap := agyAccountSnapshot{
		Observed:      true,
		Email:         "ultra@example.com",
		PlanTier:      "Google AI Ultra",
		UpdatedAt:     now.Add(-1 * time.Minute),
		SessionName:   "Real AGY",
		ClientVersion: "1.5.18",
		Quota: map[string]agyQuotaBucket{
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
				ResetTime:         now.Add(4*time.Hour + 9*time.Minute).Format(time.RFC3339),
				ResetInSeconds:    i64ptr(14929),
			},
			"gemini-weekly": {
				RemainingFraction: f64ptr(0.92313814),
				ResetTime:         now.Add(6*24*time.Hour + 7*time.Hour + 15*time.Minute).Format(time.RFC3339),
				ResetInSeconds:    i64ptr(544205),
			},
		},
	}

	for _, size := range [][2]int{{105, 33}, {57, 21}, {41, 16}, {46, 15}} {
		m := newHarborModel(&fakeApplicationService{AGYAccount: &snap})
		m.screen, m.width, m.height = "accounts", size[0], size[1]
		m.agyAccount = &snap
		m.reconcileAccountRow()

		plain := ansi.Strip(m.View().Content)
		if strings.Contains(plain, "Jan 1") || strings.Contains(plain, "1970") {
			t.Fatalf("size %v leaked epoch-zero reset timestamp:\n%s", size, plain)
		}
		for _, want := range []string{"ultra@example", "ultra", "Gemini", "Claude & GPT", "96%", "92%", "100%", "5h left", "7d left"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("size %v missing %q:\n%s", size, want, plain)
			}
		}
		if size[0] >= 52 {
			if !strings.Contains(plain, "OS Keychain · single login") {
				t.Fatalf("size %v missing OS Keychain · single login:\n%s", size, plain)
			}
		} else if !strings.Contains(plain, "Keychain · single") {
			t.Fatalf("size %v missing Keychain · single:\n%s", size, plain)
		}
		for _, line := range strings.Split(plain, "\n") {
			if ansi.StringWidth(line) > size[0] {
				t.Fatalf("size %v line overflow (%d > %d): %q", size, ansi.StringWidth(line), size[0], line)
			}
		}

		// Open Details and verify all 4 buckets + Quota available + zero epoch-zero leak + no overflow.
		next, _ := m.Update(uiKey("enter"))
		dm := next.(harborModel)
		detailPlain := ansi.Strip(strings.Join(dm.accountContent().Lines, "\n"))
		if strings.Contains(detailPlain, "Jan 1") || strings.Contains(detailPlain, "1970") {
			t.Fatalf("size %v detail leaked epoch-zero reset timestamp:\n%s", size, detailPlain)
		}
		for _, want := range []string{"Google AI Ultra", "96%", "92%", "100%", "Quota available"} {
			if !strings.Contains(detailPlain, want) {
				t.Fatalf("size %v detail missing %q:\n%s", size, want, detailPlain)
			}
		}
		if size[0] >= 56 {
			for _, want := range []string{"Gemini (5h)", "Gemini (7d)", "Claude & GPT (5h)", "Claude & GPT (7d)"} {
				if !strings.Contains(detailPlain, want) {
					t.Fatalf("size %v detail missing %q:\n%s", size, want, detailPlain)
				}
			}
		} else {
			for _, want := range []string{"Gemini 5h", "Gemini 7d", "Claude/GPT 5h", "Claude/GPT 7d"} {
				if !strings.Contains(detailPlain, want) {
					t.Fatalf("size %v narrow detail missing %q:\n%s", size, want, detailPlain)
				}
			}
		}
		for _, line := range strings.Split(ansi.Strip(dm.View().Content), "\n") {
			if ansi.StringWidth(line) > size[0] {
				t.Fatalf("size %v detail line overflow (%d > %d): %q", size, ansi.StringWidth(line), size[0], line)
			}
		}
	}
}

func TestAGYSwitchHerdrActivityBusyUnknownAndIdle(t *testing.T) {
	root := visibilityTestRoot(t)
	prevTransport := http.DefaultTransport
	http.DefaultTransport = panicRoundTripper{}
	t.Cleanup(func() { http.DefaultTransport = prevTransport })

	// Native agy stub on PATH so CheckAGYSwitchReadiness can resolve nativeAGYPath without touching host Keychain.
	bin := filepath.Join(root, "tools")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeClientFixture(filepath.Join(bin, agyClient), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	prevAdmin := setAGYAdminSettingsPaths(nil)
	t.Cleanup(func() { setAGYAdminSettingsPaths(prevAdmin) })

	// Real Unix socket Herdr mock for live activity observation.
	socket := filepath.Join(root, "herdr", "agy-accounts.sock")
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("HERDR_SOCKET_PATH", socket)

	agyBinding := profileBinding{WorkspaceID: "ws-agy", ProfileID: "prof-agy", EnvironmentID: "env-agy", Client: agyClient}
	s1 := session{
		Version: 3, ID: strings.Repeat("1", 32), Name: "AGY Pane One", CLI: agyClient, Mode: "local",
		Profile: &agyBinding, HerdrPane: "pane-1", HerdrTab: "tab-1",
		HerdrSocket: socket, HerdrSocketIdentity: socketIdentity(socket), RunToken: "agy-run-1",
	}
	s1.ProcessGroup = startSessionProcessGroupFixture(t, root, map[string]string{
		"AH_SESSION_RUN_TOKEN":   s1.RunToken,
		"AH_PROFILE_WORKSPACE":   agyBinding.WorkspaceID,
		"AH_PROFILE_ID":          agyBinding.ProfileID,
		"AH_PROFILE_ENVIRONMENT": agyBinding.EnvironmentID,
	})
	s2 := session{
		Version: 3, ID: strings.Repeat("2", 32), Name: "AGY Pane Two", CLI: agyClient, Mode: "local",
		Profile: &agyBinding, HerdrPane: "pane-2", HerdrTab: "tab-2",
		HerdrSocket: socket, HerdrSocketIdentity: socketIdentity(socket), RunToken: "agy-run-2",
	}
	s2.ProcessGroup = startSessionProcessGroupFixture(t, root, map[string]string{
		"AH_SESSION_RUN_TOKEN":   s2.RunToken,
		"AH_PROFILE_WORKSPACE":   agyBinding.WorkspaceID,
		"AH_PROFILE_ID":          agyBinding.ProfileID,
		"AH_PROFILE_ENVIRONMENT": agyBinding.EnvironmentID,
	})
	if err := withSessions(func([]session) ([]session, error) { return []session{s1, s2}, nil }); err != nil {
		t.Fatal(err)
	}

	var act1, act2 atomic.Value
	act1.Store("working")
	act2.Store("idle")
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			var request struct {
				Method string
				Params map[string]any
			}
			if json.NewDecoder(conn).Decode(&request) == nil {
				var result any
				switch request.Method {
				case "agent.list":
					result = map[string]any{"agents": []herdrAgent{
						{Pane: s1.HerdrPane, Tab: s1.HerdrTab, Terminal: "t1", Workspace: "w1", Client: agyClient, Activity: act1.Load().(string)},
						{Pane: s2.HerdrPane, Tab: s2.HerdrTab, Terminal: "t2", Workspace: "w1", Client: agyClient, Activity: act2.Load().(string)},
					}}
				case "pane.process_info":
					paneID, _ := request.Params["pane_id"].(string)
					pg := s1.ProcessGroup
					if paneID == s2.HerdrPane {
						pg = s2.ProcessGroup
					}
					result = map[string]any{"process_info": map[string]any{"pane_id": paneID, "foreground_process_group_id": pg}}
				}
				_ = json.NewEncoder(conn).Encode(map[string]any{"result": result})
			}
			_ = conn.Close()
		}
	}()

	h := harborService{}

	// Case 1: Pane 1 working, Pane 2 idle -> pending wait (*accountTurnPending).
	_, err = h.CheckAGYSwitchReadiness(context.Background())
	var pending *accountTurnPending
	if !errors.As(err, &pending) || pending.name != "AGY Pane One" {
		t.Fatalf("working pane should trigger accountTurnPending for AGY Pane One, got: %v", err)
	}

	// Case 2: Pane 1 working, Pane 2 unknown -> REFUSE immediately (unknown cannot be waited out).
	act2.Store("unknown")
	_, err = h.CheckAGYSwitchReadiness(context.Background())
	if err == nil || errors.As(err, &pending) || !strings.Contains(err.Error(), "AGY Pane Two") || !strings.Contains(err.Error(), "Antigravity account switch was not started") {
		t.Fatalf("unknown pane must refuse immediately, got: %v", err)
	}

	// Case 3: Both panes idle/done -> READY!
	act1.Store("idle")
	act2.Store("done")
	ready, err := h.CheckAGYSwitchReadiness(context.Background())
	if err != nil {
		t.Fatalf("all-idle panes should allow switch readiness, got: %v", err)
	}
	if len(ready.IdlePanes) != 2 {
		t.Fatalf("expected 2 verified idle panes, got %+v", ready.IdlePanes)
	}
	if ready.AGYProgram == "" || ready.LaunchBlockReason != "" {
		t.Fatalf("expected direct native launch ready, got program=%q block=%q", ready.AGYProgram, ready.LaunchBlockReason)
	}

	// Case 4: Disallowed Tier-2 or gateway env var blocks direct launch while preserving readiness refusal detail.
	t.Setenv("AGY_CLI_FORCE_FILE_TOKEN_STORAGE", "1")
	readyBlocked, err := h.CheckAGYSwitchReadiness(context.Background())
	if err != nil {
		t.Fatalf("CheckAGYSwitchReadiness with idle panes + blocked env should report LaunchBlockReason, got err: %v", err)
	}
	if readyBlocked.AGYProgram != "" || !strings.Contains(readyBlocked.LaunchBlockReason, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE") {
		t.Fatalf("expected LaunchBlockReason mentioning AGY_CLI_FORCE_FILE_TOKEN_STORAGE, got %+v", readyBlocked)
	}
}

func TestAGYSwitchUITransitionsWaitCancelRefusalAndGuidedHandoff(t *testing.T) {
	fHigh := 0.78
	snap := agyAccountSnapshot{
		Observed:  true,
		Email:     "switch@example.test",
		PlanTier:  "Pro",
		UpdatedAt: time.Now().Add(-1 * time.Minute),
		Quota:     map[string]agyQuotaBucket{"gemini": {RemainingFraction: &fHigh}},
	}

	// 1. Busy wait -> Cancel cleanly preserves snapshot & ignores stale retry.
	var busy atomic.Bool
	busy.Store(true)
	f := &fakeApplicationService{
		AGYAccount: &snap,
		AGYSwitchCheck: func(context.Context) (agySwitchReadiness, error) {
			if busy.Load() {
				return agySwitchReadiness{}, &accountTurnPending{name: "Busy AGY"}
			}
			return agySwitchReadiness{
				IdlePanes:  []accountSessionOutcome{{ID: "1", Name: "Busy AGY", State: "idle"}},
				AGYProgram: "/usr/local/bin/agy",
				Snapshot:   snap,
			}, nil
		},
	}
	m := newHarborModel(f)
	m.screen, m.width, m.height = "accounts", 105, 33
	m.agyAccount = &snap
	m.reconcileAccountRow()

	// Press 's' -> enters accounts-busy checking.
	next, cmd := m.Update(uiKey("s"))
	m = next.(harborModel)
	if m.screen != "accounts-busy" || !m.agySwitchPending || cmd == nil {
		t.Fatalf("s did not start AGY switch check: screen=%q pending=%v", m.screen, m.agySwitchPending)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "Checking managed Antigravity panes") {
		t.Fatalf("expected checking message:\n%s", ansi.Strip(m.View().Content))
	}

	// Deliver busy check result -> enters waiting/cancel view.
	next, retryCmd := m.Update(cmd())
	m = next.(harborModel)
	if m.screen != "accounts-busy" || !m.agySwitchWaiting || retryCmd == nil {
		t.Fatalf("busy check did not enter wait view: screen=%q waiting=%v", m.screen, m.agySwitchWaiting)
	}
	waitGen := m.agySwitchGeneration
	waitView := ansi.Strip(m.View().Content)
	if !strings.Contains(waitView, "Waiting to switch Antigravity account") ||
		!strings.Contains(waitView, "Waiting for Busy AGY to finish") ||
		!strings.Contains(waitView, "Cancel switch") {
		t.Fatalf("unexpected waiting view:\n%s", waitView)
	}

	// Press Esc -> cancels cleanly and preserves snapshot!
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "accounts" || m.agySwitchWaiting || m.agySwitchPending || !m.agyAccountFocused() {
		t.Fatalf("Esc did not cancel cleanly: screen=%q waiting=%v pending=%v focus=%q", m.screen, m.agySwitchWaiting, m.agySwitchPending, m.uiFocus)
	}
	if m.agyAccount == nil || m.agyAccount.Email != "switch@example.test" {
		t.Fatalf("cancel lost existing AGY snapshot: %+v", m.agyAccount)
	}
	// Stale retry message after cancel must be ignored.
	next, staleCmd := m.Update(appAGYSwitchRetry{generation: waitGen, launch: false})
	if staleCmd != nil || next.(harborModel).screen != "accounts" {
		t.Fatalf("stale retry after cancel was not ignored")
	}

	// 2. Busy -> transitions to idle on retry -> enters guided switch screen.
	next, cmd = m.Update(uiKey("s"))
	m = next.(harborModel)
	next, _ = m.Update(cmd()) // busy -> waiting
	m = next.(harborModel)
	busy.Store(false)
	next, recheckCmd := m.Update(appAGYSwitchRetry{generation: m.agySwitchGeneration, launch: false})
	m = next.(harborModel)
	if recheckCmd == nil {
		t.Fatal("retry did not trigger recheck")
	}
	next, _ = m.Update(recheckCmd())
	m = next.(harborModel)
	if m.screen != "accounts-agy-switch" {
		t.Fatalf("all-idle retry did not enter accounts-agy-switch, got %q", m.screen)
	}
	guideView := ansi.Strip(m.View().Content)
	for _, want := range []string{
		"Switch Antigravity account",
		"All idle (1 running)",
		"switch@example.test",
		"cannot intercept external /logout",
		"/logout",
		"browser OAuth",
		"Open official agy",
	} {
		if !strings.Contains(guideView, want) {
			t.Fatalf("guided switch screen missing %q:\n%s", want, guideView)
		}
	}

	// 3. Pressing Enter on guided screen re-checks idle panes and returns tea.Exec command when idle.
	next, launchCheckCmd := m.Update(uiKey("enter"))
	m = next.(harborModel)
	if m.screen != "accounts-busy" || !m.agySwitchLaunch || launchCheckCmd == nil {
		t.Fatalf("Enter on guided screen did not trigger launch recheck")
	}
	next, execCmd := m.Update(launchCheckCmd())
	m = next.(harborModel)
	if execCmd == nil || m.screen != "accounts-busy" {
		t.Fatalf("verified idle launch did not return exec command")
	}
	// Simulate official agy exiting -> honest completion result + passive refresh.
	next, refreshCmd := m.Update(appAGYSwitchExecDone{generation: m.agySwitchGeneration, err: nil})
	m = next.(harborModel)
	if m.screen != "accounts-result" || refreshCmd == nil {
		t.Fatalf("exec done did not show accounts-result: screen=%q", m.screen)
	}
	resultView := ansi.Strip(m.View().Content)
	if !strings.Contains(resultView, "Official Antigravity CLI session closed") ||
		!strings.Contains(resultView, "does not read OS Keychain") {
		t.Fatalf("unexpected completion result:\n%s", resultView)
	}
	next, _ = m.Update(uiKey("esc"))
	m = next.(harborModel)
	if m.screen != "accounts" || !m.agyAccountFocused() {
		t.Fatalf("Esc from AGY result did not return focus to account-agy: screen=%q focus=%q", m.screen, m.uiFocus)
	}

	// 4. Unknown activity -> immediate refusal with clear error.
	f.AGYSwitchCheck = func(context.Context) (agySwitchReadiness, error) {
		return agySwitchReadiness{}, errors.New("Unknown AGY: Herdr could not verify window activity; Antigravity account switch was not started")
	}
	next, cmd = m.Update(uiKey("s"))
	m = next.(harborModel)
	next, _ = m.Update(cmd())
	m = next.(harborModel)
	if m.screen != "accounts-result" || m.agySwitchWaiting {
		t.Fatalf("unknown activity did not refuse immediately: screen=%q waiting=%v", m.screen, m.agySwitchWaiting)
	}
	refusalView := ansi.Strip(m.View().Content)
	if !strings.Contains(refusalView, "Unknown AGY") || !strings.Contains(refusalView, "Antigravity account switch was not started") {
		t.Fatalf("refusal result missing reason:\n%s", refusalView)
	}
}

func TestAccountsDualClientKeyboardAndMouseNavigationWithCodex(t *testing.T) {
	fHigh := 0.90
	agySnap := agyAccountSnapshot{
		Observed:  true,
		Email:     "agy-user@example.test",
		PlanTier:  "Enterprise",
		UpdatedAt: time.Now().Add(-1 * time.Minute),
		Quota:     map[string]agyQuotaBucket{"gemini": {RemainingFraction: &fHigh}},
	}
	f := &walkthroughService{fakeApplicationService: &fakeApplicationService{AGYAccount: &agySnap}}
	m := newHarborModel(f)
	binding := profileBinding{ProfileID: "A", Client: "codex", EnvironmentID: "env-a"}
	m.screen, m.accountProfile, m.width, m.height = "accounts", &binding, 105, 33
	m.cacheAccountSnapshot(walkthroughAccounts(binding))
	m.agyAccount = &agySnap
	m.reconcileAccountRow()

	// Starts on Codex current account ("primary"), NOT Antigravity.
	if m.uiFocus != accountRowPrefix+"primary" {
		t.Fatalf("expected Codex primary focused, got %q", m.uiFocus)
	}
	// Down -> Codex backup -> Down -> Antigravity row!
	next, _ := m.Update(uiKey("down"))
	m = next.(harborModel)
	if m.uiFocus != accountRowPrefix+"backup" {
		t.Fatalf("expected backup focused, got %q", m.uiFocus)
	}
	next, _ = m.Update(uiKey("down"))
	m = next.(harborModel)
	if !m.agyAccountFocused() {
		t.Fatalf("expected Antigravity focused after moving past Codex rows, got %q", m.uiFocus)
	}
	// Up returns cleanly to Codex backup row!
	next, _ = m.Update(uiKey("up"))
	m = next.(harborModel)
	if m.uiFocus != accountRowPrefix+"backup" {
		t.Fatalf("expected Up to return to Codex backup, got %q", m.uiFocus)
	}

	// Mouse click 1 on Antigravity moves cursor; click 2 opens Antigravity details.
	page, _ := m.accountsPage()
	var agyRect uiRect
	for _, hit := range page.Hits {
		if hit.ID == agyAccountRowID {
			agyRect = hit
			break
		}
	}
	if agyRect.W == 0 {
		t.Fatal("Antigravity row has no mouse hit target")
	}
	m = mouseAt(m, agyRect.X, agyRect.Y)
	if m.screen != "accounts" || !m.agyAccountFocused() {
		t.Fatalf("first click should only focus Antigravity: screen=%q focus=%q", m.screen, m.uiFocus)
	}
	m = mouseAt(m, agyRect.X+1, agyRect.Y)
	if m.screen != "accounts-agy-detail" {
		t.Fatalf("second click should open Antigravity details, got %q", m.screen)
	}
}

func TestAccountsDualClientColumnAlignmentWithCodex(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")
	os.Unsetenv("NO_COLOR")
	old := lipgloss.Writer.Profile
	lipgloss.Writer.Profile = colorprofile.TrueColor
	t.Cleanup(func() { lipgloss.Writer.Profile = old })

	now := time.Now().UTC()
	agySnap := agyAccountSnapshot{
		Observed:      true,
		Email:         "demo@example.com",
		PlanTier:      "Google AI Ultra",
		UpdatedAt:     now.Add(-1 * time.Minute),
		SessionName:   "Demo AGY",
		ClientVersion: "1.5.18",
		Quota: map[string]agyQuotaBucket{
			"3p-5h":         {RemainingFraction: f64ptr(1), ResetTime: "1970-01-01T00:00:00Z", ResetInSeconds: i64ptr(0)},
			"3p-weekly":     {RemainingFraction: f64ptr(1), ResetTime: "1970-01-01T00:00:00Z", ResetInSeconds: i64ptr(0)},
			"gemini-5h":     {RemainingFraction: f64ptr(0.9562347), ResetTime: now.Add(4*time.Hour + 9*time.Minute).Format(time.RFC3339), ResetInSeconds: i64ptr(14929)},
			"gemini-weekly": {RemainingFraction: f64ptr(0.92313814), ResetTime: now.Add(6*24*time.Hour + 7*time.Hour).Format(time.RFC3339), ResetInSeconds: i64ptr(544205)},
		},
	}

	binding := profileBinding{ProfileID: "coding", Client: "codex", EnvironmentID: "env-coding"}
	codexSnap := walkthroughAccounts(binding)
	codexSnap.ProfileName = "coding"
	resetCount := 1
	for i := range codexSnap.Accounts {
		used5h, used7d := 24.0, 57.0
		if i > 0 {
			used5h, used7d = 0.0, 70.0
		}
		u := &savedAccountUsage{
			Source:     "api",
			ResetCount: &resetCount,
			Primary:    &savedUsageWindow{Minutes: 300, UsedPercent: &used5h, ResetsAt: now.Add(3*time.Hour + 40*time.Minute).Unix()},
			Secondary:  &savedUsageWindow{Minutes: 10080, UsedPercent: &used7d, ResetsAt: now.Add(4*24*time.Hour + 5*time.Hour).Unix()},
		}
		u.Refresh.Status = "ok"
		codexSnap.Accounts[i].Usage = u
	}

	dumpDir := os.Getenv("HARBOR_DUMP_DUAL_ACCOUNTS_ANSI")
	for _, spec := range []struct {
		outer int
		w, h  int
	}{{160, 105, 33}, {100, 57, 21}, {80, 41, 16}, {60, 46, 15}} {
		f := &walkthroughService{fakeApplicationService: &fakeApplicationService{AGYAccount: &agySnap}}
		m := newHarborModel(f)
		m.screen, m.accountProfile, m.width, m.height = "accounts", &binding, spec.w, spec.h
		m.cacheAccountSnapshot(codexSnap)
		m.agyAccount = &agySnap
		m.reconcileAccountRow()

		raw := m.View().Content
		plain := ansi.Strip(raw)
		if dumpDir != "" {
			_ = os.WriteFile(filepath.Join(dumpDir, fmt.Sprintf("dual-accounts-%d.ansi", spec.outer)), []byte(raw), 0600)
		}

		// Header should appear once (under Codex), NOT duplicated under Antigravity.
		if strings.Count(plain, "5h left") != 1 || strings.Count(plain, "7d left") != 1 {
			t.Fatalf("width %d expected single shared column header:\n%s", spec.w, plain)
		}
		if spec.w >= 60 {
			for _, want := range []string{"Profile: coding · saved logins", "Native terminal", "OS Keychain · single login"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("width %d missing %q:\n%s", spec.w, want, plain)
				}
			}
		}
		// Verify exact vertical column alignment between Codex row and Antigravity rows.
		lines := strings.Split(plain, "\n")
		var headerLine, codexRow, agyEmailRow, geminiRow string
		for _, l := range lines {
			switch {
			case strings.Contains(l, "5h left") && strings.Contains(l, "7d left"):
				headerLine = l
			case strings.Contains(l, "work@e"):
				codexRow = l
			case strings.Contains(l, "demo@example.com"):
				agyEmailRow = l
			case strings.Contains(l, "Gemini"):
				geminiRow = l
			}
		}
		if headerLine == "" || codexRow == "" || agyEmailRow == "" || geminiRow == "" {
			t.Fatalf("width %d missing expected rows:\n%s", spec.w, plain)
		}
		colOf := func(line, sub string) int {
			idx := strings.Index(line, sub)
			if idx < 0 {
				return -1
			}
			return ansi.StringWidth(line[:idx])
		}
		if spec.w >= 55 {
			if cPlan, aPlan := colOf(codexRow, "Pro"), colOf(agyEmailRow, "ultra"); cPlan != aPlan || cPlan < 0 {
				t.Fatalf("width %d Plan column misaligned: codex=%d agy=%d\ncodex: %q\nagy:   %q", spec.w, cPlan, aPlan, codexRow, agyEmailRow)
			}
		}
		// Verify Gemini 5h/7d meter or percentage starts at exact same column as header "5h left" / "7d left".
		h5, h7 := colOf(headerLine, "5h left"), colOf(headerLine, "7d left")
		g5Target, g7Target := "96%", "92%"
		if spec.w >= 88 {
			// Meter starts at h5/h7.
			g5Target = "▆"
			if g5 := colOf(geminiRow, g5Target); g5 != h5 {
				t.Fatalf("width %d Gemini 5h meter misaligned: got %d want %d\nheader: %q\ngemini: %q", spec.w, g5, h5, headerLine, geminiRow)
			}
			// Second meter (7d) starts at h7.
			rest := geminiRow[strings.Index(geminiRow, "96%")+len("96%"):]
			g7 := ansi.StringWidth(geminiRow[:strings.Index(geminiRow, "96%")+len("96%")]) + colOf(rest, "▆")
			if g7 != h7 {
				t.Fatalf("width %d Gemini 7d meter misaligned: got %d want %d\nheader: %q\ngemini: %q", spec.w, g7, h7, headerLine, geminiRow)
			}
		} else {
			if g5, g7 := colOf(geminiRow, g5Target), colOf(geminiRow, g7Target); g5 != h5 || g7 != h7 {
				t.Fatalf("width %d Gemini 5h/7d misaligned: got (%d,%d) want (%d,%d)\nheader: %q\ngemini: %q", spec.w, g5, g7, h5, h7, headerLine, geminiRow)
			}
		}
	}
}
