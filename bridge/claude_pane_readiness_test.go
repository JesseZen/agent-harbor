package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func claudeReadyFixture() (session, paneReadySnapshot) {
	r := herdrIdentity{Source: claudeIdentitySource, Agent: claudeClient, Kind: "id", Value: claudeFixtureA}
	s := session{ID: "harbor-session", CLI: claudeClient, Recovery: "ready", Profile: &profileBinding{
		Client: claudeClient, ProfileID: "profile", EnvironmentID: "environment", WorkspaceID: "workspace"},
		RunToken: "new-run", ProcessGroup: 42, HerdrPane: "pane", HerdrTab: "tab", HerdrSocketIdentity: "instance",
		Conversation: &conversationEvidence{Reference: r, Status: "observed", RunToken: "new-run", Pane: "pane", SocketIdentity: "instance"}}
	p := paneReadySnapshot{herdrAgent: herdrAgent{Reference: &r, Client: claudeClient, Pane: "pane", Tab: "tab", Terminal: "term-1", Workspace: "workspace", Activity: "idle"}, Revision: 1}
	return s, p
}

func checkClaudeResumeEvidence(t *testing.T, bits uint32) {
	t.Helper()
	s, p := claudeReadyFixture()
	target := claudeFixtureA
	if bits&1 != 0 {
		s.Conversation.RunToken = "old-run"
	}
	if bits&2 != 0 {
		s.Conversation.Pane = "old-pane"
	}
	if bits&4 != 0 {
		s.Conversation.SocketIdentity = "old-instance"
	}
	if bits&8 != 0 {
		s.Conversation.Status = "reviewed"
	}
	if bits&16 != 0 {
		s.Recovery = "needs_review"
	}
	if bits&32 != 0 {
		s.Profile = &profileBinding{Client: "codex"}
	}
	if bits&64 != 0 {
		s.StopRequested = true
	}
	if bits&128 != 0 {
		s.Archived = true
	}
	if bits&256 != 0 {
		p.Reference.Source = "herdr:codex"
	}
	if bits&512 != 0 {
		p.Reference.Agent = "codex"
	}
	if bits&1024 != 0 {
		p.Reference.Kind = "name"
	}
	if bits&2048 != 0 {
		p.Reference.Value = claudeFixtureB
	}
	if bits&4096 != 0 {
		p.Terminal = ""
	}
	if bits&8192 != 0 {
		p.Workspace = ""
	}
	if bits&16384 != 0 {
		p.Revision = 0
	}
	if bits&32768 != 0 {
		target = claudeFixtureB
	}
	if bits&65536 != 0 {
		p.Pane = "replaced"
	}
	if bits&131072 != 0 {
		p.Tab = "replaced"
	}
	if bits&262144 != 0 {
		s.ProcessGroup = 0
	}
	if bits&524288 != 0 {
		p.Client = "codex"
	}
	if bits&1048576 != 0 {
		s.CLI = "codex"
	}
	if bits&2097152 != 0 {
		p.Reference = nil
	}
	if bits&4194304 != 0 {
		s.Conversation = nil
	}
	if got := claudeResumeObserved(s, p, target); got != (bits&0x7fffff == 0) {
		t.Fatalf("mask=%#x: got witnessed=%t", bits, got)
	}
}

func TestClaudeResumeEvidenceFiniteDomain(t *testing.T) {
	// Exhaustively cross old-run identity/ownership bits, then exercise every
	// pair of mutations in the larger ID/metadata domain as well.
	for bits := uint32(0); bits < 1<<12; bits++ {
		checkClaudeResumeEvidence(t, bits)
	}
	for i := 0; i < 23; i++ {
		for j := i; j < 23; j++ {
			checkClaudeResumeEvidence(t, 1<<i|1<<j)
		}
	}
}

func FuzzClaudeResumeEvidence(f *testing.F) {
	for _, b := range []uint32{0, 1, 0x100, 0x1003, 0x7fffff, 0xffffffff} {
		f.Add(b)
	}
	f.Fuzz(checkClaudeResumeEvidence)
}

func TestClaudeReviewedResumeReadinessCurrentProcess(t *testing.T) {
	root := tempRoot(t)
	srv := startFakeHerdrServer(t, root)
	run, snap := claudeReadyFixture()
	run.HerdrSocket, run.HerdrSocketIdentity = srv.socket, socketIdentity(srv.socket)
	run.Conversation.SocketIdentity = run.HerdrSocketIdentity
	run.ClaudeEnvironment = &claudeSessionEnvironment{ConfigDir: filepath.Join(root, "synthetic-claude")}
	p := exec.Command(os.Args[0], "-test.run=^TestFactsHelperProcess$")
	p.Env = profileProcessEnvironment([]string{"AH_FACTS_HELPER=1", "AH_FACTS_STOP=" + filepath.Join(root, "stop"),
		"CLAUDE_CONFIG_DIR=" + run.ClaudeEnvironment.ConfigDir, "AH_SESSION_RUN_TOKEN=" + run.RunToken}, run.Profile)
	p.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Process.Kill(); _ = p.Wait() })
	run.ProcessGroup = p.Process.Pid
	waitForProcessFacts(t, run.ProcessGroup, map[string]string{"AH_SESSION_RUN_TOKEN": run.RunToken})
	srv.mu.Lock()
	srv.foreground = map[string]int{snap.Pane: run.ProcessGroup}
	srv.panes[snap.Pane] = true
	srv.tabs = map[string]string{snap.Pane: snap.Tab}
	srv.revision = snap.Revision
	srv.agents = []herdrAgent{snap.herdrAgent}
	srv.mu.Unlock()
	receipt := paneLaunchResult{PaneID: snap.Pane, TabID: snap.Tab, TerminalID: snap.Terminal}
	check := func(want string) {
		t.Helper()
		got, err := claudeResumeStatus(t.Context(), srv.socket, run.HerdrSocketIdentity, run, receipt, snap, claudeFixtureA)
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
	check("idle")
	srv.mu.Lock()
	srv.agents[0].LaunchPending = true
	srv.mu.Unlock()
	check("")
	srv.mu.Lock()
	srv.agents[0].LaunchPending = false
	srv.foreground[snap.Pane] = 1
	srv.mu.Unlock()
	check("")
	srv.mu.Lock()
	srv.foreground[snap.Pane] = run.ProcessGroup
	srv.mu.Unlock()
	run.Conversation.RunToken = "old-run"
	check("")
	run.Conversation.RunToken = run.RunToken
	run.RunToken = "wrong-process-token"
	run.Conversation.RunToken = run.RunToken
	check("")
	run.RunToken = "new-run"
	run.Conversation.RunToken = run.RunToken
	run.Profile.ProfileID = "wrong-profile"
	check("")
	run.Profile.ProfileID = "profile"
	snap.Activity = "working"
	snap.InteractiveReady = true
	check("")
	snap.Activity = "idle"

	// No activity event follows an asynchronously committed SessionStart.
	// Generic idle on the first snapshot must neither resolve nor hang forever.
	calls := 0
	wait, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	err := observePaneReadiness(wait, srv.socket, run.HerdrSocketIdentity, claudeClient, claudeFixtureA, receipt, func() (session, error) {
		calls++
		if calls == 1 {
			run.Conversation.RunToken = "old-run"
		} else {
			run.Conversation.RunToken = run.RunToken
		}
		return run, nil
	}, func(result paneLaunchResult, observed paneReadySnapshot) (bool, error) {
		if calls < 2 || !result.Ready || result.AgentStatus != "idle" || observed.Revision != snap.Revision {
			t.Fatalf("unverified result: %+v (%d checks)", result, calls)
		}
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	notReported := snap
	notReported.Activity, notReported.Reference = "blocked", nil
	srv.setAgents([]herdrAgent{notReported.herdrAgent})
	got, err := claudeResumeStatus(t.Context(), srv.socket, run.HerdrSocketIdentity, run, receipt, notReported, claudeFixtureA)
	if err != nil || got != "blocked" {
		t.Fatalf("interactive trust is not readiness: got %q, %v", got, err)
	}
}

func TestClaudePaneResumeTargetDoesNotOverrideOtherClients(t *testing.T) {
	s, _ := claudeReadyFixture()
	for _, action := range []launchKind{resumeConversation, "query"} {
		if v := paneResumeTarget(s, action); v != claudeFixtureA {
			t.Fatalf("%s: %q", action, v)
		}
	}
	if v := paneResumeTarget(s, newConversation); v != "" {
		t.Fatalf("new Claude must not acquire saved ID: %q", v)
	}
	s.CLI = agyClient
	if v := paneResumeTarget(s, resumeConversation); v != "" {
		t.Fatalf("other client got Claude target %q", v)
	}
}

func TestClaudePendingReceiptCannotChangeProvider(t *testing.T) {
	s, _ := claudeReadyFixture()
	op := workspaceStopJob{workspaceStopStatus: workspaceStopStatus{ID: "op", SessionID: s.ID}, request: workspaceStopRequest{HerdrSocket: "socket", Launch: &workspacePaneLaunch{SocketIdentity: s.HerdrSocketIdentity}}, saved: &s}
	run := s
	run.RunToken, run.HerdrSocket = workspaceLaunchRunToken(op.ID), op.request.HerdrSocket
	pane := paneLaunchResult{PaneID: run.HerdrPane, TabID: run.HerdrTab}
	if !op.matchesPaneRun(run, pane) {
		t.Fatal("valid reservation rejected")
	}
	for _, next := range []string{"codex", agyClient, "", "future"} {
		run.CLI = next
		if op.matchesPaneRun(run, pane) {
			t.Fatalf("changed CLI %q bypassed reviewed Claude proof", next)
		}
	}
}

// Metadata-only records are valid for some Claude lifecycles, including a fork.
// Their optional cwd is not an assertion about history: only an empty file or
// a non-record is rejected here. Current-run identity is proven separately.
func TestClaudeRecoveryNeedsATranscriptRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), claudeFixtureA+".jsonl")
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{"", false}, {"null\n", false}, {"[]\n", false}, {"not JSON\n", false},
		{"{}\n", true}, {"{\"type\":\"file-history-snapshot\"}\n", true},
		{"{\"cwd\":\"/original\"}\n", true}, {"{\"cwd\":\"/moved\"}\n", true},
		{"{\"cwd\":\"/unreviewed\"}\n", false},
	} {
		if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
		err := checkClaudeTranscriptHeader(path, "/moved", []string{"/original"})
		if (err == nil) != tc.ok {
			t.Fatalf("body %q accepted=%t, want %t", tc.body, err == nil, tc.ok)
		}
	}
}
