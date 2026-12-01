package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseAGYBackgroundActivity(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{
			name: "truly idle agy pane",
			text: strings.Join([]string{
				"Here is the summary of your changes.",
				"────────────────────────────────────────────────────────────",
				"> ",
				"────────────────────────────────────────────────────────────",
				"-- INSERT -- ? for shortcuts   accept-edits · Gemini 4 Neon · high",
			}, "\n"),
			want: "",
		},
		{
			name: "stale Agent row above prompt box does not trigger",
			text: strings.Join([]string{
				"  ● Agent(DeepCoder)  Finished analysis · 12s",
				"Done! All checks passed.",
				"────────────────────────────────────────────────────────────",
				"> ",
				"────────────────────────────────────────────────────────────",
				"-- INSERT -- ? for shortcuts   accept-edits · Gemini 4 Neon · high",
			}, "\n"),
			want: "",
		},
		{
			name: "single running subagent row and footer count",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				"> ",
				"────────────────────────────────────────────────────────────",
				"  ● Agent(self: Command Runner)  Sleep command · 10s",
				"────────────────────────────────────────────────────────────",
				"-- INSERT -- ? for shortcuts   accept-edits · Gemini 3.8 Flash · high · 1 subagent(s)",
			}, "\n"),
			want: "⧗ 1 subagent",
		},
		{
			name: "two boost subagents below prompt",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				">",
				"────────────────────────────────────────────────────────────",
				"  ● Agent(DeepCoderWorkerL0)  Grep vx2 in pipeline_build_dataset.py · 12m23s",
				"  ● Agent(DeepCoder)  Generating · 12m31s",
				"────────────────────────────────────────────────────────────",
				"-- INSERT -- ? for shortcuts   accept-edits · 2 task(s)",
			}, "\n"),
			want: "⧗ 2 subagents",
		},
		{
			name: "mixed subagent and background process with aggregate footer does not double-count",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				">",
				"────────────────────────────────────────────────────────────",
				"  ● Agent(Reviewer)  Inspecting diff · 15s",
				"  ○ Bash(go test ./...) · 34s",
				"────────────────────────────────────────────────────────────",
				"? for shortcuts · 2 task(s)",
			}, "\n"),
			want: "⧗ 1 agent · 1 task",
		},
		{
			name: "explicit processes footer does not subtract subagents",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				">",
				"────────────────────────────────────────────────────────────",
				"  ● Agent(Reviewer)  Inspecting diff · 15s",
				"────────────────────────────────────────────────────────────",
				"? for shortcuts · 2 processes",
			}, "\n"),
			want: "⧗ 1 agent · 2 tasks",
		},
		{
			name: "harbor agy statusline footer with agents and tasks",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				">",
				"────────────────────────────────────────────────────────────",
				"auto · Gemini 4 Neon · high · repo main · 2 agents · 1 task · ctx 42%",
			}, "\n"),
			want: "⧗ 2 agents · 1 task",
		},
		{
			name: "background process row with yellow dot and elapsed timer",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				">",
				"────────────────────────────────────────────────────────────",
				"  ○ Bash(go test ./...) · 34s",
				"────────────────────────────────────────────────────────────",
				"? for shortcuts · 1 task(s)",
			}, "\n"),
			want: "⧗ 1 bg task",
		},
		{
			name: "schedule timer row below prompt",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				">",
				"────────────────────────────────────────────────────────────",
				"  ● Schedule(check-ci)  Waiting · 2m",
			}, "\n"),
			want: "⧗ 1 bg task",
		},
		{
			name: "waiting for background process static line",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				">",
				"Waiting for background process...",
			}, "\n"),
			want: "⧗ 1 bg task",
		},
		{
			name: "zero counts stay empty",
			text: strings.Join([]string{
				"────────────────────────────────────────────────────────────",
				">",
				"? for shortcuts · 0 subagent(s) · 0 task(s)",
			}, "\n"),
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseAGYBackgroundActivity(tc.text); got != tc.want {
				t.Fatalf("parseAGYBackgroundActivity() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEvalCodexSidebarWarnings(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	floatPtr := func(v float64) *float64 { return &v }

	t.Run("normal values produce no tokens", func(t *testing.T) {
		snap := &codexStatusSnapshot{
			Context: &codexStatusContextSnapshot{UsedPercentage: intPtr(60)},
			Billing: codexStatusBillingSnapshot{Kind: "official", Rem5h: floatPtr(72), Rem7d: floatPtr(55)},
		}
		got := evalCodexSidebarWarnings(snap)
		if len(got) != 0 {
			t.Fatalf("expected empty warnings, got %+v", got)
		}
	})

	t.Run("context warn and quota warn", func(t *testing.T) {
		snap := &codexStatusSnapshot{
			Context: &codexStatusContextSnapshot{UsedPercentage: intPtr(82)},
			Billing: codexStatusBillingSnapshot{Kind: "official", Rem5h: floatPtr(14), Rem7d: floatPtr(80)},
		}
		got := evalCodexSidebarWarnings(snap)
		if got["ctx_warn"] != "ctx 82%" || got["quota_warn"] != "5h 14%" || len(got) != 2 {
			t.Fatalf("unexpected warnings: %+v", got)
		}
	})

	t.Run("context crit and magpie quota crit", func(t *testing.T) {
		snap := &codexStatusSnapshot{
			Context: &codexStatusContextSnapshot{UsedPercentage: intPtr(93)},
			Billing: codexStatusBillingSnapshot{Kind: "magpie_quota", Rem5h: floatPtr(0), Rem7d: floatPtr(12)},
		}
		got := evalCodexSidebarWarnings(snap)
		if got["ctx_crit"] != "ctx 93%" || got["quota_crit"] != "5h 0% 7d 12%" || len(got) != 2 {
			t.Fatalf("unexpected warnings: %+v", got)
		}
	})

	t.Run("non-quota billing kinds ignore rem fields", func(t *testing.T) {
		snap := &codexStatusSnapshot{
			Billing: codexStatusBillingSnapshot{Kind: "magpie_balance", Rem5h: floatPtr(0)},
		}
		if got := evalCodexSidebarWarnings(snap); len(got) != 0 {
			t.Fatalf("expected no quota warning for magpie_balance, got %+v", got)
		}
	})
}

func TestSidebarObserverTickDiffRefreshAndClear(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	usedPct := 86
	rem5h := 4.0

	type reportCall struct {
		paneID string
		patch  map[string]any
		ttlMS  int64
		seq    uint64
	}
	var reports []reportCall

	agyStatus := "idle"
	agyText := ">\n  ● Agent(Reviewer)  Inspecting diff · 15s\n? for shortcuts · 1 subagent(s)"

	obs := &sidebarObserver{
		root:     root,
		socket:   "/tmp/herdr.sock",
		identity: "sock-1",
		now:      func() time.Time { return now },
		last:     map[string]sidebarTokenState{},
		listAgents: func(context.Context) ([]herdrAgent, error) {
			return []herdrAgent{
				{Pane: "w1:p1", Tab: "w1:t1", Client: agyClient, Activity: agyStatus},
				{Pane: "w1:p2", Tab: "w1:t2", Client: "codex", Activity: "working"},
			}, nil
		},
		readDetection: func(_ context.Context, paneID string) (string, error) {
			if paneID == "w1:p1" {
				return agyText, nil
			}
			return "", nil
		},
		reportMeta: func(_ context.Context, paneID string, patch map[string]any, ttlMS int64, seq uint64) error {
			reports = append(reports, reportCall{paneID: paneID, patch: patch, ttlMS: ttlMS, seq: seq})
			return nil
		},
		loadSessions: func() []session {
			return []session{
				{
					ID:                  "sess-codex",
					CLI:                 "codex",
					HerdrSocket:         "/tmp/herdr.sock",
					HerdrSocketIdentity: "sock-1",
					HerdrPane:           "w1:p2",
					HerdrTab:            "w1:t2",
					RunToken:            "run-1",
				},
			}
		},
		readCodexSnap: func(_, _, sid, run string) (*codexStatusSnapshot, error) {
			return &codexStatusSnapshot{
				SessionID: sid,
				RunToken:  run,
				Context:   &codexStatusContextSnapshot{UsedPercentage: &usedPct},
				Billing:   codexStatusBillingSnapshot{Kind: "official", Rem5h: &rem5h},
			}, nil
		},
	}

	// Tick 1: publishes AGY $bg and Codex $ctx_warn + $quota_crit.
	hasTargets, err := obs.tick(context.Background())
	if err != nil || !hasTargets {
		t.Fatalf("tick 1 failed: hasTargets=%v err=%v", hasTargets, err)
	}
	if len(reports) != 2 {
		t.Fatalf("expected 2 initial reports, got %d: %+v", len(reports), reports)
	}
	if reports[0].paneID != "w1:p1" || reports[0].patch["bg"] != "⧗ 1 subagent" || reports[0].ttlMS != 15000 {
		t.Fatalf("unexpected AGY report: %+v", reports[0])
	}
	if reports[1].paneID != "w1:p2" || reports[1].patch["ctx_warn"] != "ctx 86%" || reports[1].patch["quota_crit"] != "5h 4%" {
		t.Fatalf("unexpected Codex report: %+v", reports[1])
	}

	// Tick 2 (3s later, unchanged): skips redundant reports.
	now = now.Add(3 * time.Second)
	reports = nil
	if _, err := obs.tick(context.Background()); err != nil {
		t.Fatalf("tick 2 failed: %v", err)
	}
	if len(reports) != 0 {
		t.Fatalf("expected 0 reports before refresh interval, got %+v", reports)
	}

	// Tick 3 (8s after initial send, unchanged): refreshes TTL.
	now = now.Add(5 * time.Second)
	if _, err := obs.tick(context.Background()); err != nil {
		t.Fatalf("tick 3 failed: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("expected 2 TTL refresh reports, got %+v", reports)
	}

	// Tick 4: AGY resumes working -> immediately clears $bg with null patch.
	now = now.Add(2 * time.Second)
	agyStatus = "working"
	reports = nil
	if _, err := obs.tick(context.Background()); err != nil {
		t.Fatalf("tick 4 failed: %v", err)
	}
	if len(reports) != 1 || reports[0].paneID != "w1:p1" {
		t.Fatalf("expected 1 clear report for AGY, got %+v", reports)
	}
	if val, ok := reports[0].patch["bg"]; !ok || val != nil {
		t.Fatalf("expected explicit nil clear for bg, got %+v", reports[0].patch)
	}
}

func TestSidebarObserverSeqMonotonicAcrossRestart(t *testing.T) {
	t1 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(2 * time.Second)
	var seq1, seq2 uint64
	makeObs := func(ts time.Time, dst *uint64) *sidebarObserver {
		return &sidebarObserver{
			root:     t.TempDir(),
			socket:   "/tmp/herdr.sock",
			identity: "sock-1",
			now:      func() time.Time { return ts },
			last:     map[string]sidebarTokenState{},
			listAgents: func(context.Context) ([]herdrAgent, error) {
				return []herdrAgent{{Pane: "w1:p1", Client: agyClient, Activity: "idle"}}, nil
			},
			readDetection: func(context.Context, string) (string, error) {
				return ">\n  ● Agent(A) Running · 5s\n? for shortcuts · 1 subagent(s)", nil
			},
			reportMeta: func(_ context.Context, _ string, _ map[string]any, _ int64, seq uint64) error {
				*dst = seq
				return nil
			},
		}
	}
	if _, err := makeObs(t1, &seq1).tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := makeObs(t2, &seq2).tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seq1 == 0 || seq2 <= seq1 {
		t.Fatalf("expected restarted observer seq (%d) > prior seq (%d)", seq2, seq1)
	}
}

func TestSidebarObserverSingletonLock(t *testing.T) {
	root := t.TempDir()
	sock := filepath.Join(root, "herdr.sock")

	lock1, ok1, err := acquireSidebarObserverLock(root, sock, "id-1")
	if err != nil || !ok1 || lock1 == nil {
		t.Fatalf("first lock acquire failed: ok=%v err=%v", ok1, err)
	}

	if !sidebarObserverLockHeld(root, sock, "id-1") {
		t.Fatal("expected lock to report held")
	}
	lock2, ok2, err := acquireSidebarObserverLock(root, sock, "id-1")
	if err != nil || ok2 || lock2 != nil {
		t.Fatalf("second lock for same identity should not be acquired: ok=%v err=%v", ok2, err)
	}

	// Same socket path with a new server identity must acquire immediately.
	lockNew, okNew, err := acquireSidebarObserverLock(root, sock, "id-2")
	if err != nil || !okNew || lockNew == nil {
		t.Fatalf("lock for new socket identity failed: ok=%v err=%v", okNew, err)
	}
	defer lockNew.Close()

	// Releasing lock1 allows stale lock cleanup to remove it while keeping lockNew.
	_ = lock1.Close()
	cleanupStaleSidebarObserverLocks(root, lockNew.Name())
	if _, err := os.Stat(lock1.Name()); !os.IsNotExist(err) {
		t.Fatalf("expected stale lock %s to be removed, err=%v", lock1.Name(), err)
	}
	if _, err := os.Stat(lockNew.Name()); err != nil {
		t.Fatalf("expected active lock %s to remain, err=%v", lockNew.Name(), err)
	}
}

func TestSidebarObserverUnixSocketRoundTrip(t *testing.T) {
	tmpDir, err := os.MkdirTemp("/tmp", "ah-sobs-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })
	sock := filepath.Join(tmpDir, "herdr.sock")

	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var mu sync.Mutex
	var recorded map[string]any

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if json.Unmarshal(line, &req) != nil {
					return
				}
				var result any
				switch req.Method {
				case "agent.list":
					result = map[string]any{
						"agents": []map[string]any{
							{
								"pane_id":      "w1:p1",
								"tab_id":       "w1:t1",
								"workspace_id": "w1",
								"terminal_id":  "term-1",
								"agent":        "agy",
								"agent_status": "idle",
							},
						},
					}
				case "pane.read":
					result = map[string]any{
						"read": map[string]any{
							"text": ">\n  ● Agent(self: Tester)  Running tests · 8s\n? for shortcuts · 1 subagent(s)",
						},
					}
				case "pane.report_metadata":
					mu.Lock()
					recorded = req.Params
					mu.Unlock()
					result = map[string]any{"ok": true}
				}
				_ = json.NewEncoder(conn).Encode(map[string]any{"id": req.ID, "result": result})
			}(c)
		}
	}()

	obs := newSidebarObserver(tmpDir, sock, socketIdentity(sock))
	hasTargets, err := obs.tick(context.Background())
	if err != nil || !hasTargets {
		t.Fatalf("unix socket tick failed: hasTargets=%v err=%v", hasTargets, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if recorded == nil {
		t.Fatal("expected pane.report_metadata RPC")
	}
	if recorded["source"] != sidebarObserverSource || recorded["pane_id"] != "w1:p1" {
		t.Fatalf("unexpected report_metadata params: %+v", recorded)
	}
	tokens, _ := recorded["tokens"].(map[string]any)
	if tokens["bg"] != "⧗ 1 subagent" {
		t.Fatalf("expected bg token '⧗ 1 subagent', got %+v", tokens)
	}
}

func TestHerdrConfigAndManifestRecognitionBackwardCompatible(t *testing.T) {
	bin := "/tmp/agent-harbor"
	def := defaultShortcuts()

	prevSingle := previousSingleRowConfigWithShortcuts(bin, def)
	if strings.Contains(prevSingle, "$bg") {
		t.Fatal("previous single-row config must not contain $bg")
	}
	if !recognizedHerdrConfig(prevSingle, bin, def) {
		t.Fatal("recognizedHerdrConfig must accept previous single-row config")
	}
	if !recognizedHerdrManifest(legacyHerdrManifest(bin), bin) {
		t.Fatal("recognizedHerdrManifest must accept legacy manifest without [[startup]]")
	}
	if !recognizedHerdrManifest(herdrManifest(bin), bin) {
		t.Fatal("recognizedHerdrManifest must accept current manifest with [[startup]]")
	}
	if !strings.Contains(herdrManifest(bin), `command = ["/tmp/agent-harbor", "_sidebar-observer"]`) {
		t.Fatalf("current manifest missing _sidebar-observer startup:\n%s", herdrManifest(bin))
	}
}

func TestPopupUpgradeRecoversInterruptedPriorReleaseMigration(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "agent-harbor")
	files := workspacePopupFiles(root)
	if err := os.MkdirAll(filepath.Dir(files.config), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(files.manifest), 0700); err != nil {
		t.Fatal(err)
	}
	def := defaultShortcuts()

	// Simulate an interrupted migration from previousCompact -> previousSingleRow
	// with legacy manifest (before _sidebar-observer existed).
	oldCfg := previousCompactConfigWithShortcuts(bin, def)
	priorDestCfg := previousSingleRowConfigWithShortcuts(bin, def)
	oldManifest := legacyHerdrManifest(bin)
	backupData, err := json.Marshal(popupBackup{Config: oldCfg, Executable: bin})
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(files.config, []byte(priorDestCfg)); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(files.manifest, []byte(oldManifest)); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(files.pending, backupData); err != nil {
		t.Fatal(err)
	}

	// Provide a stub herdr binary that accepts `plugin link`.
	stubHerdr := filepath.Join(root, "herdr-stub")
	if err := os.WriteFile(stubHerdr, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_HERDR_BIN", stubHerdr)

	if err := files.prepare(root, os.Environ(), packageEntry{}, bin, def, false); err != nil {
		t.Fatalf("prepare failed to recover interrupted pre-upgrade journal: %v", err)
	}
	if _, err := os.Stat(files.pending); !os.IsNotExist(err) {
		t.Fatalf("expected pending journal to be cleared, err=%v", err)
	}
	gotCfg, err := os.ReadFile(files.config)
	if err != nil || string(gotCfg) != configWithShortcuts(bin, def) {
		t.Fatalf("config not upgraded after recovery: err=%v", err)
	}
	gotManifest, err := os.ReadFile(files.manifest)
	if err != nil || string(gotManifest) != herdrManifest(bin) {
		t.Fatalf("manifest not upgraded after recovery: err=%v", err)
	}
}

func TestSessionsUIRendersBackgroundAndCodexAlerts(t *testing.T) {
	used := 91
	rem5h := 12.0
	agyView := sessionView{
		session: session{ID: "s-agy", Name: "AGY Work", CLI: agyClient, Mode: "local", WorkingDirectory: "/tmp/proj"},
		Running: true,
		Status:  "Idle",
		Runtime: runtimeObservation{
			Presence:           "observed",
			Activity:           "idle",
			BackgroundActivity: "⧗ 2 subagents",
		},
	}
	codexView := sessionView{
		session: session{ID: "s-codex", Name: "Codex Work", CLI: "codex", Mode: "local", WorkingDirectory: "/tmp/proj"},
		Running: true,
		Status:  "Working",
		Runtime: runtimeObservation{
			Presence: "observed",
			Activity: "working",
		},
		CodexStatus: &codexStatusSnapshot{
			Context: &codexStatusContextSnapshot{UsedPercentage: &used},
			Billing: codexStatusBillingSnapshot{Kind: "official", Rem5h: &rem5h},
		},
	}

	t.Setenv("TERM", "xterm-256color")
	t.Setenv("AGENT_HARBOR_ASCII", "0")

	m := harborModel{width: 120, height: 30}
	agyLine := m.renderSessionPrimaryLine(sessionListEntry{view: agyView}, uiRowStyle{}, 56, true, "")
	if !strings.Contains(agyLine, "⧗ 2 subagents") {
		t.Fatalf("expected AGY background alert in primary line, got %q", agyLine)
	}
	header := strings.Join(m.previewHeader(agyView, 60), "\n")
	if !strings.Contains(header, "Background: 2 subagents") {
		t.Fatalf("expected Background line in preview header, got:\n%s", header)
	}

	codexLine := m.renderSessionPrimaryLine(sessionListEntry{view: codexView}, uiRowStyle{}, 56, true, "")
	if !strings.Contains(codexLine, "ctx 91%") || !strings.Contains(codexLine, "5h 12%") {
		t.Fatalf("expected Codex ctx and quota alerts in primary line, got %q", codexLine)
	}

	t.Setenv("AGENT_HARBOR_ASCII", "1")
	asciiLine := m.renderSessionPrimaryLine(sessionListEntry{view: agyView}, uiRowStyle{}, 56, true, "")
	if !strings.Contains(asciiLine, "~2 subagents") {
		t.Fatalf("expected ASCII AGY background alert, got %q", asciiLine)
	}
}
