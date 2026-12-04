package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

func testSessionID(ch byte) string {
	return strings.Repeat(string(ch), 32)
}

func testManagedHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ah-sp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	root := filepath.Join(dir, "h")
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "herdr"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	return root
}

func TestStoppedPreviewSaveLoadAttributionAndSanitization(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	root := testManagedHome(t)
	oldProfile := lipgloss.Writer.Profile
	t.Cleanup(func() { lipgloss.Writer.Profile = oldProfile })
	lipgloss.Writer.Profile = colorprofile.TrueColor

	id := testSessionID('a')
	target := previewTarget{
		id:        id,
		socket:    filepath.Join(root, "herdr", "p.sock"),
		instance:  "1:42",
		workspace: "ws-1",
		tab:       "tab-1",
		pane:      "pane-1",
		terminal:  "term-1",
		client:    "codex",
		run:       "run-alpha",
		profile:   profileBinding{ProfileID: "prof-1", Client: "codex"},
	}
	capturedAt := time.Date(2026, 11, 26, 14, 32, 15, 0, time.UTC)

	// Capture must preserve safe SGR colors even when invoked from a NO_COLOR / non-TTY shell (e.g. `ah stop`).
	raw := "\x1b[38;2;110;225;201m  BUILD OK 中e\u0301👩‍💻\x1b[0m\r\n" +
		"\x1b]52;c;secret-clipboard\a\u009dhidden-osc\u009c\x1bPdcs-drop\x1b\\\u009fapc-drop\x1b\\\x1b[H\x1bc" +
		"\x1b[38;5;215m  NEXT STEP\x1b[0m\n   \n"
	t.Setenv("NO_COLOR", "1")
	storedFrame := parsePreviewForStorage(raw, false)
	if err := saveStoppedPreview(root, target, storedFrame, capturedAt); err != nil {
		t.Fatalf("saveStoppedPreview: %v", err)
	}

	// Verify private directory/file permissions and zero raw RPC or hostile payloads on disk.
	dirInfo, err := os.Lstat(filepath.Join(root, stoppedPreviewDirName))
	if err != nil || dirInfo.Mode().Perm() != 0700 {
		t.Fatalf("stopped preview dir perms: %v %v", dirInfo, err)
	}
	filePath := filepath.Join(root, stoppedPreviewDirName, id+".json")
	fileInfo, err := os.Lstat(filePath)
	if err != nil || fileInfo.Mode().Perm() != 0600 {
		t.Fatalf("stopped preview file perms: %v %v", fileInfo, err)
	}
	onDisk, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"secret-clipboard", "hidden-osc", "dcs-drop", "apc-drop", `"method"`, `"result"`} {
		if strings.Contains(string(onDisk), forbidden) {
			t.Fatalf("on-disk snapshot leaked forbidden content %q: %s", forbidden, string(onDisk))
		}
	}

	// Load under NO_COLOR=1 strips colors on render.
	stoppedTarget := stoppedPreviewTarget{
		id:             id,
		run:            "run-alpha",
		client:         "codex",
		socketIdentity: "1:42",
		tab:            "tab-1",
		pane:           "pane-1",
		profileID:      "prof-1",
		presence:       "historical_exit",
	}
	noColorSnap, ok, err := loadStoppedPreview(root, stoppedTarget)
	if err != nil || !ok {
		t.Fatalf("loadStoppedPreview(NO_COLOR): ok=%v err=%v", ok, err)
	}
	if strings.Contains(strings.Join(noColorSnap.lines, "\n"), "\x1b[") {
		t.Fatalf("expected NO_COLOR to strip ANSI: %+v", noColorSnap.lines)
	}
	if got := strings.Join(noColorSnap.lines, "\n"); got != "  BUILD OK 中e\u0301👩‍💻\n  NEXT STEP" {
		t.Fatalf("unexpected plain lines: %q", got)
	}

	// Load with color enabled restores TrueColor and 256-color SGR.
	if err := os.Unsetenv("NO_COLOR"); err != nil {
		t.Fatal(err)
	}
	colorSnap, ok, err := loadStoppedPreview(root, stoppedTarget)
	if err != nil || !ok {
		t.Fatalf("loadStoppedPreview(color): ok=%v err=%v", ok, err)
	}
	joined := strings.Join(colorSnap.lines, "\n")
	if !strings.Contains(joined, "38;2;110;225;201") || !strings.Contains(joined, "38;5;215") {
		t.Fatalf("expected preserved colors: %q", joined)
	}
	if !colorSnap.capturedAt.Equal(capturedAt.Truncate(time.Second)) {
		t.Fatalf("capturedAt mismatch: got %v want %v", colorSnap.capturedAt, capturedAt)
	}

	// Attribution mismatches must all be rejected.
	cases := map[string]func(*stoppedPreviewTarget){
		"new run token":    func(st *stoppedPreviewTarget) { st.run = "run-beta" },
		"different pane":   func(st *stoppedPreviewTarget) { st.pane = "pane-2" },
		"different tab":    func(st *stoppedPreviewTarget) { st.tab = "tab-2" },
		"different socket": func(st *stoppedPreviewTarget) { st.socketIdentity = "1:99" },
		"different client": func(st *stoppedPreviewTarget) { st.client = "claude" },
		"different prof":   func(st *stoppedPreviewTarget) { st.profileID = "prof-2" },
		"ended terminal":   func(st *stoppedPreviewTarget) { st.endedTerminal = "term-other" },
		"ended run":        func(st *stoppedPreviewTarget) { st.endedRun = "run-other" },
		"active process":   func(st *stoppedPreviewTarget) { st.processGroup = syscall.Getpgrp() },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			candidate := stoppedTarget
			mutate(&candidate)
			snap, matched, err := loadStoppedPreview(root, candidate)
			if err != nil || matched || len(snap.lines) != 0 {
				t.Fatalf("mismatch %q unexpectedly matched: snap=%+v ok=%v err=%v", name, snap, matched, err)
			}
		})
	}

	// Blank, oversize, and external targets must never save.
	if err := saveStoppedPreview(root, target, previewSnapshot{}, capturedAt); err == nil {
		t.Fatal("blank preview unexpectedly saved")
	}
	if err := saveStoppedPreview(root, target, previewSnapshot{lines: []string{strings.Repeat("x", stoppedPreviewMaxBytes+1)}}, capturedAt); err == nil {
		t.Fatal("oversize preview unexpectedly saved")
	}
	ext := target
	ext.external = true
	ext.id = testSessionID('e')
	if err := saveStoppedPreview(root, ext, storedFrame, capturedAt); err == nil {
		t.Fatal("external preview unexpectedly saved")
	}

	// Loose permissions must be rejected on read.
	if err := os.Chmod(filePath, 0644); err != nil {
		t.Fatal(err)
	}
	if _, matched, _ := loadStoppedPreview(root, stoppedTarget); matched {
		t.Fatal("loose-permission snapshot file was accepted")
	}
}

func TestStoppedPreviewRemainsVisibleAfterArchive(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	root := testManagedHome(t)
	view := stoppedSessionFixture(testSessionID('a'), "Archived fixture", "run-a")
	view.Version, view.WorkingDirectory, view.Archived = 3, root, true
	if err := withSessions(func([]session) ([]session, error) { return []session{view.session}, nil }); err != nil {
		t.Fatal(err)
	}
	const marker = "ARCHIVED-LAST-SCREEN"
	source := previewTarget{id: view.ID, instance: view.HerdrSocketIdentity, tab: view.HerdrTab,
		pane: view.HerdrPane, terminal: "term-a", client: view.CLI, run: view.RunToken}
	if err := saveStoppedPreview(root, source, previewSnapshot{lines: []string{marker}}, *view.LastExitAt); err != nil {
		t.Fatal(err)
	}
	target, ok := stoppedTargetForPreview(view)
	if !ok {
		t.Fatal("archived session could not look up its stopped preview")
	}
	frame, ok, err := (harborService{}).ReadStoppedPreview(context.Background(), target)
	if err != nil || !ok {
		t.Fatalf("archived preview: ok=%v err=%v", ok, err)
	}
	model := harborModel{hitCache: newUIHitCache(), preview: previewState{stoppedTarget: target, frame: frame}}
	geometry := sessionColumns(102, 20)
	lines, _ := model.previewPane(sessionRow{View: view}, geometry)
	if rendered := strings.Join(lines, "\n"); !strings.Contains(rendered, marker) || !strings.Contains(rendered, "Last screen") {
		t.Fatalf("archived preview did not render: %q", rendered)
	}
}

func TestStoppedPreviewCleanupOnDelete(t *testing.T) {
	root := testManagedHome(t)
	idA, idB := testSessionID('1'), testSessionID('2')
	now := time.Now().UTC()
	recA := session{Version: 3, ID: idA, Name: "A", WorkingDirectory: root, CLI: "codex", Mode: "local", Recovery: "ready", Started: true, CreatedAt: now, RunToken: "run-a", HerdrPane: "p1", HerdrTab: "t1", HerdrSocketIdentity: "1:1"}
	recB := session{Version: 3, ID: idB, Name: "B", WorkingDirectory: root, CLI: "codex", Mode: "local", Recovery: "ready", Started: true, CreatedAt: now, RunToken: "run-b", HerdrPane: "p2", HerdrTab: "t2", HerdrSocketIdentity: "1:1"}
	if err := withSessions(func([]session) ([]session, error) { return []session{recA, recB}, nil }); err != nil {
		t.Fatal(err)
	}
	for _, s := range []session{recA, recB} {
		target := previewTarget{id: s.ID, instance: "1:1", workspace: "ws", tab: s.HerdrTab, pane: s.HerdrPane, terminal: "term-" + s.Name, client: s.CLI, run: s.RunToken}
		if err := saveStoppedPreview(root, target, previewSnapshot{lines: []string{"SCREEN-" + s.Name}}, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeSession(recA); err != nil {
		t.Fatalf("removeSession: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, stoppedPreviewDirName, idA+".json")); !os.IsNotExist(err) {
		t.Fatalf("deleted session snapshot still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, stoppedPreviewDirName, idB+".json")); err != nil {
		t.Fatalf("unrelated session snapshot was removed: %v", err)
	}

	// Cleanup failure must fail closed rather than deleting the record and leaving an orphaned snapshot.
	snapDir := filepath.Join(root, stoppedPreviewDirName)
	if err := os.Chmod(snapDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(snapDir, 0700) })
	if err := removeSession(recB); err == nil {
		t.Fatal("expected removeSession to surface stopped-preview cleanup failure")
	}
	if _, err := getSession(idB); err != nil {
		t.Fatalf("session record was dropped despite cleanup error: %v", err)
	}
	if err := os.Chmod(snapDir, 0700); err != nil {
		t.Fatal(err)
	}
	// If sessions.json fails to write after staging, rollback must restore the snapshot intact.
	snapPathB := filepath.Join(snapDir, idB+".json")
	origBytesB, err := os.ReadFile(snapPathB)
	if err != nil {
		t.Fatal(err)
	}
	sessionsPath := filepath.Join(root, "sessions.json")
	savedSessionsBytes, err := os.ReadFile(sessionsPath)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := withSessions(func(all []session) ([]session, error) {
		if err := os.Remove(sessionsPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(sessionsPath, 0700); err != nil {
			t.Fatal(err)
		}
		return []session{}, nil
	})
	if writeErr == nil {
		t.Fatal("expected writeStateFile to fail when sessions.json is replaced by a directory")
	}
	// Restore sessions.json for subsequent checks and verify snapshot B was rolled back untouched.
	if err := os.Remove(sessionsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionsPath, savedSessionsBytes, 0600); err != nil {
		t.Fatal(err)
	}
	restoredBytesB, err := os.ReadFile(snapPathB)
	if err != nil || string(restoredBytesB) != string(origBytesB) {
		t.Fatalf("rollback did not preserve snapshot B: err=%v got=%q want=%q", err, restoredBytesB, origBytesB)
	}

	if err := removeSession(recB); err != nil {
		t.Fatalf("retry removeSession after restoring permissions: %v", err)
	}
	if _, err := os.Stat(snapPathB); !os.IsNotExist(err) {
		t.Fatalf("retried removal did not clean snapshot: %v", err)
	}
}

func TestStoppedPreviewReconcilesCrashedStagedFiles(t *testing.T) {
	root := testManagedHome(t)
	idKeep := testSessionID('3')
	idFresh := testSessionID('4')
	idGone := testSessionID('5')
	now := time.Now().UTC().Truncate(time.Second)

	recKeep := session{Version: 3, ID: idKeep, Name: "Keep", WorkingDirectory: root, CLI: "codex", Mode: "local", Recovery: "ready", Started: true, CreatedAt: now, RunToken: "run-keep", HerdrPane: "p3", HerdrTab: "t3", HerdrSocketIdentity: "1:1"}
	recFresh := session{Version: 3, ID: idFresh, Name: "Fresh", WorkingDirectory: root, CLI: "codex", Mode: "local", Recovery: "ready", Started: true, CreatedAt: now, RunToken: "run-fresh", HerdrPane: "p4", HerdrTab: "t4", HerdrSocketIdentity: "1:1"}
	if err := withSessions(func([]session) ([]session, error) { return []session{recKeep, recFresh}, nil }); err != nil {
		t.Fatal(err)
	}

	dir, err := stoppedPreviewDir(root, true)
	if err != nil {
		t.Fatal(err)
	}
	// 1. Crash before sessions.json write: idKeep is still in sessions.json, only staged file exists -> restore.
	stagedKeep := filepath.Join(dir, ".removing-"+idKeep+"-0123456789abcdef.json")
	if err := writeOwnedFile(stagedKeep, []byte(`{"restored":true}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// 2. Crash before sessions.json write, later snapshot already written -> keep fresh file, remove stale staged file.
	origFresh := filepath.Join(dir, idFresh+".json")
	stagedFresh := filepath.Join(dir, ".removing-"+idFresh+"-0123456789abcdef.json")
	if err := writeOwnedFile(origFresh, []byte(`{"fresh":true}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeOwnedFile(stagedFresh, []byte(`{"stale":true}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// 3. Crash after sessions.json write: idGone is absent from sessions.json -> finish deleting staged file.
	stagedGone := filepath.Join(dir, ".removing-"+idGone+"-0123456789abcdef.json")
	if err := writeOwnedFile(stagedGone, []byte(`{"orphan":true}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// 4. Post-rename dir.Sync rollback or external orphan: plain <id>.json for missing session -> remove.
	idOrphan := testSessionID('6')
	plainOrphan := filepath.Join(dir, idOrphan+".json")
	if err := writeOwnedFile(plainOrphan, []byte(`{"plain_orphan":true}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Any subsequent withSessions read reconciles all four cases.
	if _, err := getSession(idKeep); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, idKeep+".json")); err != nil || !strings.Contains(string(data), "restored") {
		t.Fatalf("staged snapshot for live record was not restored: err=%v data=%q", err, data)
	}
	if data, err := os.ReadFile(origFresh); err != nil || !strings.Contains(string(data), "fresh") {
		t.Fatalf("fresh snapshot was clobbered: err=%v data=%q", err, data)
	}
	for _, shouldBeGone := range []string{stagedKeep, stagedFresh, stagedGone, filepath.Join(dir, idGone+".json"), plainOrphan} {
		if _, err := os.Stat(shouldBeGone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be cleaned up, err=%v", shouldBeGone, err)
		}
	}
}

func TestStoppedPreviewBatchCaptureTotalTimeoutAndVerification(t *testing.T) {
	root := testManagedHome(t)
	oldBatch, oldRead := stoppedPreviewBatchTimeout, stoppedPreviewReadTimeout
	t.Cleanup(func() {
		stoppedPreviewBatchTimeout = oldBatch
		stoppedPreviewReadTimeout = oldRead
	})
	stoppedPreviewBatchTimeout = 450 * time.Millisecond
	stoppedPreviewReadTimeout = 350 * time.Millisecond

	socketPath := filepath.Join(root, "herdr", "p.sock")
	server, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	sockID := socketIdentity(socketPath)

	// Start real short-lived sleep processes in their own process groups so processGroupActive passes.
	startSleeper := func(token string) int {
		cmd := exec.Command("/bin/sleep", "30")
		cmd.Env = append(os.Environ(), "AH_SESSION_RUN_TOKEN="+token)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		})
		return cmd.Process.Pid
	}

	idFast := testSessionID('a')
	idSlow := testSessionID('b')
	idBlank := testSessionID('c')
	idMutated := testSessionID('d')
	now := time.Now().UTC()

	makeSession := func(id, name, pane, token string, pgid int) session {
		ref := herdrIdentity{Agent: "codex", Kind: "id", Value: "conv-" + name}
		return session{
			Version:             3,
			ID:                  id,
			Name:                name,
			WorkingDirectory:    root,
			CLI:                 "codex",
			Mode:                "local",
			Recovery:            "ready",
			Started:             true,
			CreatedAt:           now,
			RunToken:            token,
			ProcessGroup:        pgid,
			HerdrSocket:         socketPath,
			HerdrSocketIdentity: sockID,
			HerdrTab:            "tab-" + name,
			HerdrPane:           pane,
			Conversation: &conversationEvidence{
				Reference:      ref,
				Status:         "observed",
				RunToken:       token,
				SocketIdentity: sockID,
				Pane:           pane,
			},
		}
	}

	pgFast := startSleeper("run-fast")
	pgSlow := startSleeper("run-slow")
	pgBlank := startSleeper("run-blank")
	pgMutated := startSleeper("run-mutated")
	sessions := []session{
		makeSession(idFast, "fast", "pane-fast", "run-fast", pgFast),
		makeSession(idSlow, "slow", "pane-slow", "run-slow", pgSlow),
		makeSession(idBlank, "blank", "pane-blank", "run-blank", pgBlank),
		makeSession(idMutated, "mutated", "pane-mutated", "run-mutated", pgMutated),
	}
	if err := withSessions(func([]session) ([]session, error) { return sessions, nil }); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	agentListCalls := 0
	go func() {
		for {
			conn, err := server.Accept()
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
				if json.NewDecoder(bufio.NewReader(c)).Decode(&req) != nil {
					return
				}
				switch req.Method {
				case "agent.list":
					mu.Lock()
					agentListCalls++
					callNum := agentListCalls
					mu.Unlock()
					mutatedTerm := "term-mutated"
					if callNum >= 2 {
						mutatedTerm = "term-mutated-reused"
					}
					agents := []map[string]any{
						{"workspace_id": "ws", "tab_id": "tab-fast", "pane_id": "pane-fast", "terminal_id": "term-fast", "agent": "codex", "agent_status": "idle", "agent_session": map[string]any{"agent": "codex", "kind": "id", "value": "conv-fast"}},
						{"workspace_id": "ws", "tab_id": "tab-slow", "pane_id": "pane-slow", "terminal_id": "term-slow", "agent": "codex", "agent_status": "working", "agent_session": map[string]any{"agent": "codex", "kind": "id", "value": "conv-slow"}},
						{"workspace_id": "ws", "tab_id": "tab-blank", "pane_id": "pane-blank", "terminal_id": "term-blank", "agent": "codex", "agent_status": "idle", "agent_session": map[string]any{"agent": "codex", "kind": "id", "value": "conv-blank"}},
						{"workspace_id": "ws", "tab_id": "tab-mutated", "pane_id": "pane-mutated", "terminal_id": mutatedTerm, "agent": "codex", "agent_status": "idle", "agent_session": map[string]any{"agent": "codex", "kind": "id", "value": "conv-mutated"}},
						{"workspace_id": "ws", "tab_id": "tab-ext", "pane_id": "pane-ext", "terminal_id": "term-ext", "agent": "codex", "agent_status": "idle", "name": "External"},
					}
					_ = json.NewEncoder(c).Encode(map[string]any{"id": req.ID, "result": map[string]any{"agents": agents}})
				case "pane.read":
					pane, _ := req.Params["pane_id"].(string)
					if pane == "pane-slow" {
						time.Sleep(2 * time.Second)
						return
					}
					text := "\x1b[38;2;10;200;150mFAST-COLORED\x1b[0m"
					tab := "tab-fast"
					switch pane {
					case "pane-blank":
						text = "   \n  \n"
						tab = "tab-blank"
					case "pane-mutated":
						text = "MUTATED-SHOULD-DISCARD"
						tab = "tab-mutated"
					}
					_ = json.NewEncoder(c).Encode(map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"read": map[string]any{
								"workspace_id": "ws",
								"tab_id":       tab,
								"pane_id":      pane,
								"source":       "visible",
								"format":       "ansi",
								"text":         text,
								"truncated":    false,
							},
						},
					})
				}
			}(conn)
		}
	}()

	start := time.Now()
	captureStoppedPreviewsOnSocket(context.Background(), root, socketPath)
	elapsed := time.Since(start)
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("batch capture exceeded total timeout budget: %v", elapsed)
	}

	// Fast session must be saved.
	entries, err := os.ReadDir(filepath.Join(root, stoppedPreviewDirName))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != idFast+".json" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected only fast session saved, got %v", names)
	}
}

func TestStoppedPreviewSingleStopCapturesBeforeKillAndNeverBlocksStop(t *testing.T) {
	for _, scenario := range []string{"success", "read_error", "unauthorized", "changed_during_capture"} {
		t.Run(scenario, func(t *testing.T) {
			root := testManagedHome(t)
			oldRead := stoppedPreviewReadTimeout
			t.Cleanup(func() { stoppedPreviewReadTimeout = oldRead })
			stoppedPreviewReadTimeout = 300 * time.Millisecond

			socketPath := filepath.Join(root, "herdr", "p.sock")
			server, err := net.Listen("unix", socketPath)
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			t.Setenv("HERDR_SOCKET_PATH", socketPath)
			sockID := socketIdentity(socketPath)

			token := "run-stop-" + scenario
			procToken := token
			if scenario == "unauthorized" {
				procToken = "different-token"
			}
			pythonBin, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 required for non-SIP process env test")
			}
			cmd := exec.Command(pythonBin, "-u", "-c", "import sys, time; print('ready', flush=True); time.sleep(30)")
			cmd.Env = append(os.Environ(), "AH_SESSION_RUN_TOKEN="+procToken)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			pgid := cmd.Process.Pid
			if _, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
				t.Fatalf("helper did not become ready: %v", err)
			}
			go func() { _ = cmd.Wait() }()
			t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })

			id := testSessionID('9')
			now := time.Now().UTC().Truncate(time.Second)
			rec := session{
				Version:             3,
				ID:                  id,
				Name:                "Stop target",
				WorkingDirectory:    root,
				CLI:                 "codex",
				Mode:                "local",
				Recovery:            "ready",
				Started:             true,
				CreatedAt:           now,
				RunToken:            token,
				ProcessGroup:        pgid,
				HerdrSocket:         socketPath,
				HerdrSocketIdentity: sockID,
				HerdrTab:            "tab-1",
				HerdrPane:           "pane-1",
				Conversation: &conversationEvidence{
					Reference:      herdrIdentity{Agent: "codex", Kind: "id", Value: "conv-stop"},
					Status:         "observed",
					RunToken:       token,
					SocketIdentity: sockID,
					Pane:           "pane-1",
				},
			}
			if err := withSessions(func([]session) ([]session, error) { return []session{rec}, nil }); err != nil {
				t.Fatal(err)
			}
			rec, err = getSession(id)
			if err != nil {
				t.Fatal(err)
			}

			var mu sync.Mutex
			aliveDuringRead := false
			paneReadCount := 0
			go func() {
				for {
					conn, err := server.Accept()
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
						if json.NewDecoder(bufio.NewReader(c)).Decode(&req) != nil {
							return
						}
						switch req.Method {
						case "agent.list":
							_ = json.NewEncoder(c).Encode(map[string]any{
								"id": req.ID,
								"result": map[string]any{
									"agents": []map[string]any{{
										"workspace_id":  "ws",
										"tab_id":        "tab-1",
										"pane_id":       "pane-1",
										"terminal_id":   "term-1",
										"agent":         "codex",
										"agent_status":  "idle",
										"agent_session": map[string]any{"agent": "codex", "kind": "id", "value": "conv-stop"},
									}},
								},
							})
						case "pane.read":
							mu.Lock()
							paneReadCount++
							aliveDuringRead = processGroupActive(pgid)
							mu.Unlock()
							if scenario == "changed_during_capture" {
								_ = withSessions(func(all []session) ([]session, error) {
									for i := range all {
										if all[i].ID == id {
											all[i].RunToken = "replaced-run-token"
										}
									}
									return all, nil
								})
								_ = json.NewEncoder(c).Encode(map[string]any{"id": req.ID, "error": map[string]any{"code": "pane_not_found"}})
								return
							}
							if scenario == "read_error" {
								_ = json.NewEncoder(c).Encode(map[string]any{"id": req.ID, "error": map[string]any{"code": "pane_not_found"}})
								return
							}
							_ = json.NewEncoder(c).Encode(map[string]any{
								"id": req.ID,
								"result": map[string]any{
									"read": map[string]any{
										"workspace_id": "ws",
										"tab_id":       "tab-1",
										"pane_id":      "pane-1",
										"source":       "visible",
										"format":       "ansi",
										"text":         "\x1b[32mBEFORE-SIGTERM\x1b[0m",
										"truncated":    false,
									},
								},
							})
						}
					}(conn)
				}
			}()

			// Simulate runner clearing ProcessGroup once the child exits after SIGTERM.
			doneWatch := make(chan struct{})
			defer close(doneWatch)
			go func() {
				for {
					select {
					case <-doneWatch:
						return
					default:
					}
					if !processGroupActive(pgid) {
						_ = withSessions(func(all []session) ([]session, error) {
							for i := range all {
								if all[i].ID == id {
									exit := time.Now().UTC().Truncate(time.Second)
									all[i].ProcessGroup = 0
									all[i].LastExitAt = &exit
								}
							}
							return all, nil
						})
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}()

			err = (harborService{}).Stop(sessionApproval{Session: rec, Confirmed: true})
			snapPath := filepath.Join(root, stoppedPreviewDirName, id+".json")
			if scenario == "unauthorized" {
				if err == nil || !processGroupActive(pgid) {
					t.Fatalf("unauthorized Stop should fail and leave process alive: err=%v alive=%v", err, processGroupActive(pgid))
				}
				mu.Lock()
				reads := paneReadCount
				mu.Unlock()
				if reads != 0 {
					t.Fatalf("unauthorized Stop issued %d pane.read calls", reads)
				}
				if _, statErr := os.Stat(snapPath); !os.IsNotExist(statErr) {
					t.Fatalf("unauthorized Stop wrote snapshot: %v", statErr)
				}
				return
			}
			if scenario == "changed_during_capture" {
				if err == nil || !processGroupActive(pgid) {
					t.Fatalf("Stop must re-verify ownership after capture and refuse to signal changed session: err=%v alive=%v", err, processGroupActive(pgid))
				}
				return
			}
			if processGroupActive(pgid) {
				t.Fatalf("process group still alive after Stop (err=%v)", err)
			}
			mu.Lock()
			wasAlive := aliveDuringRead
			mu.Unlock()
			if !wasAlive {
				t.Fatal("expected pane.read to run while client process was still alive")
			}
			if scenario == "success" {
				if _, statErr := os.Stat(snapPath); statErr != nil {
					t.Fatalf("expected stopped snapshot saved on Stop: %v", statErr)
				}
			} else {
				if _, statErr := os.Stat(snapPath); !os.IsNotExist(statErr) {
					t.Fatalf("expected no snapshot on read_error: %v", statErr)
				}
			}
		})
	}
}

type stoppedPreviewServiceFixture struct {
	previewServiceFixture
	stopped      map[stoppedPreviewTarget]previewSnapshot
	stoppedReads []stoppedPreviewTarget
}

func (s *stoppedPreviewServiceFixture) ReadStoppedPreview(_ context.Context, target stoppedPreviewTarget) (previewSnapshot, bool, error) {
	s.stoppedReads = append(s.stoppedReads, target)
	snap, ok := s.stopped[target]
	return snap, ok, nil
}

func stoppedSessionFixture(id, name, run string) sessionView {
	exit := time.Date(2026, 11, 26, 14, 32, 0, 0, time.UTC)
	return sessionView{
		session: session{
			ID:                  id,
			Name:                name,
			CLI:                 "codex",
			Mode:                "local",
			Started:             true,
			RunToken:            run,
			LastExitAt:          &exit,
			HerdrSocket:         "socket",
			HerdrSocketIdentity: "1:1",
			HerdrTab:            "tab-1",
			HerdrPane:           "pane-" + name,
			WorkingDirectory:    "/fixtures/project",
		},
		Runtime: runtimeObservation{Presence: "historical_exit", Activity: "unknown", ObservedAt: exit},
		Status:  "Stopped",
	}
}

func TestStoppedPreviewUIDisplayDividerFastSwitchAndNarrow(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	fixedNow := time.Date(2026, 11, 26, 15, 0, 0, 0, time.Local)
	oldClock := previewClock
	t.Cleanup(func() { previewClock = oldClock })
	previewClock = func() time.Time { return fixedNow }

	idA, idB, idC := testSessionID('a'), testSessionID('b'), testSessionID('c')
	sessA := stoppedSessionFixture(idA, "Alpha", "run-a")
	sessB := stoppedSessionFixture(idB, "Beta", "run-b")
	sessC := stoppedSessionFixture(idC, "NoSnap", "run-c")

	stA, ok := stoppedTargetForPreview(sessA)
	if !ok {
		t.Fatal("sessA not eligible")
	}
	stB, _ := stoppedTargetForPreview(sessB)

	sameDay := time.Date(2026, 11, 26, 14, 32, 0, 0, time.Local)
	prevDay := time.Date(2026, 11, 25, 9, 5, 0, 0, time.Local)
	prevYear := time.Date(2025, 12, 31, 23, 45, 0, 0, time.Local)

	if got := formatStoppedPreviewTime(sameDay, fixedNow); got != "14:32" {
		t.Fatalf("same-day format: %q", got)
	}
	if got := formatStoppedPreviewTime(prevDay, fixedNow); got != "Nov 25 09:05" {
		t.Fatalf("cross-day format: %q", got)
	}
	if got := formatStoppedPreviewTime(prevYear, fixedNow); got != "2025-12-31 23:45" {
		t.Fatalf("cross-year format: %q", got)
	}

	longLines := make([]string, 40)
	for i := range longLines {
		longLines[i] = "ALPHA-LINE"
	}
	longLines[len(longLines)-1] = "ALPHA-BOTTOM"

	service := &stoppedPreviewServiceFixture{
		stopped: map[stoppedPreviewTarget]previewSnapshot{
			stA: {lines: longLines, capturedAt: sameDay},
			stB: {lines: []string{"BETA-LAST-SCREEN"}, capturedAt: prevDay, truncated: true},
		},
	}
	model := newHarborModel(service)
	t.Cleanup(model.cancelRefresh)
	model.sessions = []sessionView{sessA, sessB, sessC}

	step := func(event tea.Msg) tea.Cmd {
		next, cmd := model.Update(event)
		model = next.(harborModel)
		return cmd
	}
	runCmds := func(cmd tea.Cmd) []tea.Msg {
		if cmd == nil {
			return nil
		}
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			var out []tea.Msg
			for _, c := range batch {
				if c != nil {
					if m := c(); m != nil {
						out = append(out, m)
					}
				}
			}
			return out
		}
		if msg == nil {
			return nil
		}
		return []tea.Msg{msg}
	}

	// Open in wide split view -> loads A's stopped preview once with zero polling timer.
	cmd := step(tea.WindowSizeMsg{Width: 102, Height: 30})
	var msgA tea.Msg
	for _, m := range runCmds(cmd) {
		if _, ok := m.(stoppedPreviewDone); ok {
			msgA = m
		}
	}
	if msgA == nil {
		t.Fatal("expected stoppedPreviewDone cmd for Alpha")
	}
	followUp := step(msgA)
	if len(runCmds(followUp)) != 0 {
		t.Fatal("stopped preview scheduled background polling")
	}
	view := model.View().Content
	if !strings.Contains(view, "ALPHA-BOTTOM") || !strings.Contains(view, "Last screen · 14:32") {
		t.Fatalf("expected Alpha stopped preview and divider label:\n%s", view)
	}

	// Mouse wheel up on right pane scrolls the stopped snapshot and shows ↑ N above.
	g := model.sessionGeometry()
	step(tea.MouseWheelMsg{X: g.left + 4, Y: g.top + 1, Button: tea.MouseWheelUp})
	if model.preview.offset != 1 || !strings.Contains(model.View().Content, "Last screen · 14:32 · ↑ ") {
		t.Fatalf("scroll on stopped preview failed:\n%s", model.View().Content)
	}

	// Move to Beta -> immediately clears Alpha; cross-day timestamp + truncated shown.
	cmdB := step(uiKey("down"))
	if strings.Contains(model.View().Content, "ALPHA-BOTTOM") || model.preview.offset != 0 {
		t.Fatal("switching to Beta retained Alpha's screen or offset")
	}
	var msgB tea.Msg
	for _, m := range runCmds(cmdB) {
		if _, ok := m.(stoppedPreviewDone); ok {
			msgB = m
		}
	}

	// Fast switch Beta -> Alpha before Beta's result arrives; late Beta result must be dropped!
	cmdA2 := step(uiKey("up"))
	step(msgB)
	if strings.Contains(model.View().Content, "BETA-LAST-SCREEN") {
		t.Fatal("late Beta stopped preview leaked into Alpha")
	}
	for _, m := range runCmds(cmdA2) {
		if _, ok := m.(stoppedPreviewDone); ok {
			step(m)
		}
	}
	if !strings.Contains(model.View().Content, "ALPHA-BOTTOM") {
		t.Fatal("Alpha did not render after fast switch back")
	}

	// Switch to Beta and apply its fresh load to check cross-day label + truncated.
	cmdB2 := step(uiKey("down"))
	for _, m := range runCmds(cmdB2) {
		if _, ok := m.(stoppedPreviewDone); ok {
			step(m)
		}
	}
	if v := model.View().Content; !strings.Contains(v, "BETA-LAST-SCREEN") || !strings.Contains(v, "Last screen · Nov 25 09:05 · truncated") {
		t.Fatalf("expected Beta cross-day truncated label:\n%s", v)
	}

	// Switch to NoSnap -> falls back cleanly to existing "Terminal stopped".
	cmdC := step(uiKey("down"))
	for _, m := range runCmds(cmdC) {
		if _, ok := m.(stoppedPreviewDone); ok {
			step(m)
		}
	}
	if v := model.View().Content; !strings.Contains(v, "Terminal stopped") || strings.Contains(v, "Last screen") {
		t.Fatalf("expected Terminal stopped placeholder:\n%s", v)
	}

	// New run (run token changed without a new capture) must not reuse old screen.
	step(uiKey("up")) // Beta
	step(uiKey("up")) // Alpha
	model.sessions[0].RunToken = "run-a-new"
	cmdNewRun := step(nil)
	for _, m := range runCmds(cmdNewRun) {
		if _, ok := m.(stoppedPreviewDone); ok {
			step(m)
		}
	}
	if v := model.View().Content; strings.Contains(v, "ALPHA-BOTTOM") || !strings.Contains(v, "Terminal stopped") {
		t.Fatalf("new run reused previous run's screen:\n%s", v)
	}

	// Narrow screen must not issue any stopped-preview or live-preview reads.
	model.sessions[0].RunToken = "run-a"
	readsBefore := len(service.stoppedReads)
	liveBefore := len(service.reads)
	step(tea.WindowSizeMsg{Width: 88, Height: 30})
	step(uiKey("down"))
	step(uiKey("up"))
	if len(service.stoppedReads) != readsBefore || len(service.reads) != liveBefore {
		t.Fatalf("narrow layout issued preview reads: stopped=%d->%d live=%d->%d", readsBefore, len(service.stoppedReads), liveBefore, len(service.reads))
	}

	// ASCII mode keeps divider clean and width-bounded.
	t.Setenv("AGENT_HARBOR_ASCII", "1")
	cmdASCII := step(tea.WindowSizeMsg{Width: 92, Height: 30})
	for _, m := range runCmds(cmdASCII) {
		if _, ok := m.(stoppedPreviewDone); ok {
			step(m)
		}
	}
	asciiView := model.View().Content
	if !strings.Contains(asciiView, "Last screen . 14:32") {
		t.Fatalf("expected ASCII divider label:\n%s", asciiView)
	}
	for _, line := range strings.Split(asciiView, "\n") {
		if ansi.StringWidth(line) > 92 {
			t.Fatalf("line exceeded width 92: %q", line)
		}
	}
}
