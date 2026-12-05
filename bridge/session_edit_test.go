package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newMockMagpieEditServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/hello":
			_, _ = w.Write([]byte(`{"name":"magpie","codex_caller_only":true,"codex_profile_isolation":true,"antigravity_isolation":true}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"aihub/gpt-6.2-sol","owned_by":"aihub","use_responses_lite":true},{"id":"relay/alt-model","owned_by":"relay","use_responses_lite":false}]}`))
		case "/v1/codex/models":
			if r.URL.Query().Get("responses_format") == "lite" {
				_, _ = w.Write([]byte(`{"magpie_responses_format":"lite","models":[{"slug":"aihub/gpt-6.2-sol","owned_by":"aihub","use_responses_lite":true,"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]},{"slug":"relay/alt-model","owned_by":"relay","use_responses_lite":false,"supported_reasoning_levels":[{"effort":"medium"}]}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"models":[{"slug":"aihub/gpt-6.2-sol","owned_by":"aihub","use_responses_lite":true,"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]},{"slug":"relay/alt-model","owned_by":"relay","use_responses_lite":false,"supported_reasoning_levels":[{"effort":"medium"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func setupIsolatedEditEnv(t *testing.T) (string, string, profileBinding) {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	root := filepath.Join(tmp, "bridge")
	project := filepath.Join(tmp, "project")
	codexHome := filepath.Join(home, ".codex")
	for _, dir := range []string{home, project, codexHome} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "xdg-state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg-data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "xdg-cache"))
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", root)
	t.Setenv("CODEX_HOME", codexHome)
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	herdrSrv := startFakeHerdrServer(t, root)
	t.Setenv("HERDR_SOCKET_PATH", herdrSrv.socket)
	p, err := (harborService{}).EnsureProfiles()
	if err != nil {
		t.Fatalf("EnsureProfiles: %v", err)
	}
	binding, err := bindingOf(p, "codex")
	if err != nil {
		t.Fatalf("bindingOf codex: %v", err)
	}
	return root, project, binding
}

func registerTestMagpieInstance(t *testing.T, id, address string) {
	t.Helper()
	err := withMagpieRegistry(func(reg *magpieRegistry) error {
		reg.Default = id
		reg.Instances = []magpieInstance{{
			ID:      id,
			Name:    "Test Magpie",
			Kind:    "external",
			Address: address,
		}}
		return nil
	})
	if err != nil {
		t.Fatalf("withMagpieRegistry: %v", err)
	}
}

func TestSaveSessionCodexUpdateModelOptionsAndProfiles(t *testing.T) {
	server := newMockMagpieEditServer(t)
	defer server.Close()
	_, project, binding := setupIsolatedEditEnv(t)
	registerTestMagpieInstance(t, "mp-1", server.URL)

	ended := time.Now().UTC()
	const joinedID = "11111111111111111111111111111111"
	const apiID = "22222222222222222222222222222222"
	const nativeID = "33333333333333333333333333333333"
	const threadID = "01912345-6789-7abc-8def-0123456789ab"

	seed := []session{
		{
			Version:            3,
			ID:                 joinedID,
			Name:               "joined-codex",
			WorkingDirectory:   project,
			CLI:                "codex",
			Mode:               "magpie",
			CodexConnection:    "caller",
			InstanceID:         "mp-1",
			MagpieURL:          server.URL,
			MagpieModel:        "aihub/gpt-6.2-sol",
			ResponsesFormat:    responsesAutomatic,
			ResponsesLiteModel: "aihub/gpt-6.2-sol",
			Profile:            &binding,
			Started:            true,
			LastExitAt:         &ended,
			Recovery:           "ready",
			Conversation:       &conversationEvidence{Reference: herdrIdentity{Agent: "codex", Kind: "id", Value: threadID}, Provenance: "herdr-hook", Status: "observed"},
			CodexSessionID:     threadID,
		},
		{
			Version:          3,
			ID:               apiID,
			Name:             "api-codex",
			WorkingDirectory: project,
			CLI:              "codex",
			Mode:             "magpie",
			CodexConnection:  "api",
			InstanceID:       "mp-1",
			MagpieURL:        server.URL,
			MagpieModel:      "aihub/gpt-6.2-sol",
			Profile:          &binding,
			Started:          true,
			LastExitAt:       &ended,
			Recovery:         "ready",
			Conversation:     &conversationEvidence{Reference: herdrIdentity{Agent: "codex", Kind: "id", Value: threadID}, Provenance: "herdr-hook", Status: "observed"},
			CodexSessionID:   threadID,
		},
		{
			Version:          3,
			ID:               nativeID,
			Name:             "native-codex",
			WorkingDirectory: project,
			CLI:              "codex",
			Mode:             "local",
			Profile:          &binding,
			Started:          true,
			LastExitAt:       &ended,
			Recovery:         "ready",
			Conversation:     &conversationEvidence{Reference: herdrIdentity{Agent: "codex", Kind: "id", Value: threadID}, Provenance: "herdr-hook", Status: "observed"},
			CodexSessionID:   threadID,
		},
	}
	if err := withSessions(func([]session) ([]session, error) { return seed, nil }); err != nil {
		t.Fatal(err)
	}

	svc := harborService{}

	// 1. Joined Magpie Codex: switch model to relay/alt-model + update sandbox/reasoning/responses.
	joinedView := sessionView{session: seed[0], Runtime: runtimeObservation{Presence: "confirmed_exit"}}
	err := svc.SaveSessionCodexUpdate(joinedView, codexSessionUpdate{
		Options:         codexOptions{SandboxMode: "workspace-write", ApprovalPolicy: "never", ReasoningEffort: "medium"},
		Model:           "relay/alt-model",
		ModelSet:        true,
		ResponsesFormat: responsesAutomatic,
		ResponsesSet:    true,
	})
	if err != nil {
		t.Fatalf("SaveSessionCodexUpdate joined failed: %v", err)
	}
	reloaded, err := getSession(joinedID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.MagpieModel != "relay/alt-model" || !reloaded.MagpieModelOverride {
		t.Fatalf("expected updated model & override flag, got model=%q override=%v", reloaded.MagpieModel, reloaded.MagpieModelOverride)
	}
	if reloaded.ResponsesLiteModel != "" || reloaded.ResponsesFormat != responsesAutomatic {
		t.Fatalf("expected non-lite automatic format, got format=%q lite=%q", reloaded.ResponsesFormat, reloaded.ResponsesLiteModel)
	}
	if reloaded.CodexOptions == nil || reloaded.CodexOptions.SandboxMode != "workspace-write" || reloaded.CodexOptions.ReasoningEffort != "medium" {
		t.Fatalf("unexpected codex options: %+v", reloaded.CodexOptions)
	}
	resumeArgs := strings.Join(joinedCodexArgs(reloaded, resumeConversation), " ")
	if !strings.Contains(resumeArgs, `model="relay/alt-model"`) {
		t.Fatalf("joined resume args missing explicit model override: %s", resumeArgs)
	}

	// 2. Rejects Lite format on a model that does not advertise Lite.
	joinedView2 := sessionView{session: reloaded, Runtime: runtimeObservation{Presence: "confirmed_exit"}}
	if err := svc.SaveSessionCodexUpdate(joinedView2, codexSessionUpdate{
		ResponsesFormat: responsesLite,
		ResponsesSet:    true,
	}); err == nil {
		t.Fatal("expected error requesting responses-lite on non-lite model")
	}

	// 3. Rejects unsupported effort for the chosen Magpie model.
	if err := svc.SaveSessionCodexUpdate(joinedView2, codexSessionUpdate{
		Options:  codexOptions{ReasoningEffort: "xhigh"},
		Model:    "relay/alt-model",
		ModelSet: true,
	}); err == nil {
		t.Fatal("expected error for unsupported reasoning effort on relay/alt-model")
	}

	// 4. Rejects unknown model outside the session's Magpie instance catalog.
	if err := svc.SaveSessionCodexUpdate(joinedView2, codexSessionUpdate{
		Model:    "missing/model",
		ModelSet: true,
	}); err == nil {
		t.Fatal("expected error for unknown Magpie model")
	}

	// 5. Rejects blocked Antigravity model route.
	if err := svc.SaveSessionCodexUpdate(joinedView2, codexSessionUpdate{
		Model:    "antigravity/gemini-4",
		ModelSet: true,
	}); err == nil {
		t.Fatal("expected error for blocked antigravity route")
	}

	// 6. Rejects stale session snapshot.
	if err := svc.SaveSessionCodexUpdate(joinedView, codexSessionUpdate{
		Options: codexOptions{SandboxMode: "read-only"},
	}); err == nil {
		t.Fatal("expected stale snapshot error")
	}

	// 7. Resetting joined model to @codex-default clears MagpieModelOverride.
	if err := svc.SaveSessionCodexUpdate(joinedView2, codexSessionUpdate{
		Model:    codexDefaultModel,
		ModelSet: true,
	}); err != nil {
		t.Fatalf("reset to @codex-default failed: %v", err)
	}
	reloadedDefault, _ := getSession(joinedID)
	if reloadedDefault.MagpieModelOverride {
		t.Fatal("expected MagpieModelOverride=false for @codex-default")
	}
	if strings.Contains(strings.Join(joinedCodexArgs(reloadedDefault, resumeConversation), " "), "model=") {
		t.Fatal("@codex-default should not inject -c model= on resume")
	}

	// 8. API-only Magpie Codex: updates session-owned profile TOML preserving unrelated keys & marker.
	env, err := svc.ResolveProfileClient(profileClientRequest{Binding: binding})
	if err != nil {
		t.Fatal(err)
	}
	_, profPath, marker, err := magpieCodexProfilePath(apiID, env.Environment)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profPath, []byte(marker+"\nmodel = \"aihub/gpt-6.2-sol\"\ncustom_key = \"keep\"\n[extra]\na = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	apiView := sessionView{session: seed[1], Runtime: runtimeObservation{Presence: "confirmed_exit"}}
	if err := svc.SaveSessionCodexUpdate(apiView, codexSessionUpdate{
		Options:  codexOptions{ReasoningEffort: "medium"},
		Model:    "relay/alt-model",
		ModelSet: true,
	}); err != nil {
		t.Fatalf("API-only SaveSessionCodexUpdate failed: %v", err)
	}
	profData, err := os.ReadFile(profPath)
	if err != nil {
		t.Fatal(err)
	}
	profText := string(profData)
	for _, want := range []string{marker, `model = "relay/alt-model"`, `model_reasoning_effort = "medium"`, `custom_key = "keep"`, "[extra]"} {
		if !strings.Contains(profText, want) {
			t.Fatalf("profile missing %q:\n%s", want, profText)
		}
	}
	apiReloaded, _ := getSession(apiID)
	sel, err := readCodexSelection(context.Background(), apiReloaded)
	if err != nil || sel.Model != "relay/alt-model" || sel.Effort != "medium" {
		t.Fatalf("readCodexSelection after update = (%+v, %v), want relay/alt-model/medium", sel, err)
	}

	// 9. Native Codex refuses --model but allows sandbox/approval updates.
	nativeView := sessionView{session: seed[2], Runtime: runtimeObservation{Presence: "confirmed_exit"}}
	if err := svc.SaveSessionCodexUpdate(nativeView, codexSessionUpdate{
		Model:    "relay/alt-model",
		ModelSet: true,
	}); err == nil {
		t.Fatal("expected error changing model on Native Codex session")
	}
	if err := svc.SaveSessionCodexUpdate(nativeView, codexSessionUpdate{
		Options: codexOptions{SandboxMode: "read-only", ApprovalPolicy: "on-request"},
	}); err != nil {
		t.Fatalf("Native Codex options update failed: %v", err)
	}
}

func TestRunningRestartBlockReason(t *testing.T) {
	p := &profileBinding{ProfileID: "p1", Client: "codex"}
	validConv := &conversationEvidence{
		Reference:      herdrIdentity{Source: "herdr:codex", Agent: "codex", Kind: "id", Value: "01912345-6789-7abc-8def-0123456789ab"},
		Provenance:     "herdr-pane-observation",
		ObservedAt:     time.Now().UTC(),
		Pane:           "pane-1",
		SocketIdentity: "1:2",
		RunToken:       "tok-1",
		Status:         "observed",
	}
	base := sessionView{
		session: session{
			Version:        3,
			ID:             "11111111111111111111111111111111",
			CLI:            "codex",
			Profile:        p,
			Started:        true,
			Conversation:   validConv,
			CodexSessionID: "01912345-6789-7abc-8def-0123456789ab",
			Recovery:       "ready",
		},
		Running: true,
		Runtime: runtimeObservation{Presence: "observed", Activity: "idle"},
	}
	if reason := runningRestartBlockReason(base); reason != "" {
		t.Fatalf("expected valid idle session to be restartable, got %q", reason)
	}

	cases := []struct {
		name   string
		mutate func(*sessionView)
		want   string
	}{
		{"external", func(v *sessionView) { v.External = true }, "external"},
		{"archived", func(v *sessionView) { v.Archived = true }, "archived"},
		{"legacy_no_profile", func(v *sessionView) { v.Profile = nil }, "Profile"},
		{"unsupported_cli", func(v *sessionView) { v.CLI = "claude" }, "not supported"},
		{"blocked_activity", func(v *sessionView) { v.Runtime.Activity = "blocked" }, "interactive approval"},
		{"not_started", func(v *sessionView) { v.Started = false }, "finished starting"},
		{"missing_conversation", func(v *sessionView) { v.Conversation = nil }, "conversation identity"},
		{"conflict", func(v *sessionView) {
			v.Candidates = []candidateEvidence{{ID: "01912345-6789-7abc-8def-0123456789ab"}, {ID: "01912345-6789-7abc-8def-0123456789ac"}}
		}, "conflict"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base
			tc.mutate(&v)
			got := runningRestartBlockReason(v)
			if got == "" || !strings.Contains(strings.ToLower(got), strings.ToLower(tc.want)) {
				t.Fatalf("runningRestartBlockReason = %q, want substring %q", got, tc.want)
			}
		})
	}
}

func TestEditSessionCommandCLIStoppedCodexAndAGY(t *testing.T) {
	stubStatusLineCapability(t)
	server := newMockMagpieEditServer(t)
	defer server.Close()
	_, project, codexBinding := setupIsolatedEditEnv(t)
	registerTestMagpieInstance(t, "mp-1", server.URL)

	agyProf, err := (harborService{}).ensureAGYProfile()
	if err != nil {
		t.Fatalf("ensureAGYProfile: %v", err)
	}
	agyBinding, err := bindingOf(agyProf, agyClient)
	if err != nil {
		t.Fatalf("bindingOf agy: %v", err)
	}

	extraDir := filepath.Join(project, "extra")
	if err := os.MkdirAll(extraDir, 0700); err != nil {
		t.Fatal(err)
	}
	ended := time.Now().UTC()
	const codexID = "aaaa1111111111111111111111111111"
	const agyID = "bbbb2222222222222222222222222222"
	const threadID = "01912345-6789-7abc-8def-0123456789ab"
	seed := []session{
		{
			Version:          3,
			ID:               codexID,
			Name:             "cli-codex",
			WorkingDirectory: project,
			CLI:              "codex",
			Mode:             "magpie",
			CodexConnection:  "caller",
			InstanceID:       "mp-1",
			MagpieURL:        server.URL,
			MagpieModel:      "aihub/gpt-6.2-sol",
			Profile:          &codexBinding,
			Started:          true,
			LastExitAt:       &ended,
			Recovery:         "ready",
			Conversation:     &conversationEvidence{Reference: herdrIdentity{Agent: "codex", Kind: "id", Value: threadID}, Status: "observed"},
			CodexSessionID:   threadID,
		},
		{
			Version:          3,
			ID:               agyID,
			Name:             "cli-agy",
			WorkingDirectory: project,
			CLI:              agyClient,
			Mode:             "local",
			Profile:          &agyBinding,
			Started:          true,
			LastExitAt:       &ended,
			Recovery:         "ready",
			Conversation:     &conversationEvidence{Reference: herdrIdentity{Agent: agyClient, Kind: "id", Value: "conv-agy-1"}, Status: "observed"},
		},
	}
	if err := withSessions(func([]session) ([]session, error) { return seed, nil }); err != nil {
		t.Fatal(err)
	}

	// Capture stdout helper for CLI --json checks.
	runEdit := func(args ...string) (string, error) {
		oldStdout := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		runErr := editSessionCommand(args)
		_ = w.Close()
		os.Stdout = oldStdout
		var buf strings.Builder
		b := make([]byte, 4096)
		for {
			n, readErr := r.Read(b)
			if n > 0 {
				buf.Write(b[:n])
			}
			if readErr != nil {
				break
			}
		}
		_ = r.Close()
		return buf.String(), runErr
	}

	// Rejects empty edit.
	if _, err := runEdit(codexID); err == nil {
		t.Fatal("expected error with no edit flags")
	}
	// Rejects --wait without --restart.
	if _, err := runEdit("--sandbox", "read-only", "--wait", codexID); err == nil {
		t.Fatal("expected error for --wait without --restart")
	}
	// Rejects AGY-only flag on Codex.
	if _, err := runEdit("--permission-mode", "plan", codexID); err == nil {
		t.Fatal("expected error for --permission-mode on Codex")
	}

	// Edit stopped Codex Magpie session (model + sandbox + approval + reasoning + add-dir + status-line).
	out, err := runEdit(
		"--model", "relay/alt-model",
		"--sandbox", "workspace-write",
		"--approval", "never",
		"--reasoning", "medium",
		"--service-tier", "fast",
		"--context-window", "300000",
		"--auto-compact", "272000",
		"--post-turn-compact", "80",
		"--add-dir", extraDir,
		"--status-line", "harbor",
		"--json",
		codexID,
	)
	if err != nil {
		t.Fatalf("edit codex failed: %v", err)
	}
	var parsed editSessionOutput
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid JSON output %q: %v", out, err)
	}
	if parsed.Restarted || parsed.Model != "relay/alt-model" || parsed.SandboxMode != "workspace-write" || parsed.ApprovalPolicy != "never" || parsed.ReasoningEffort != "medium" || parsed.ServiceTier != "fast" || parsed.StatusLine != "harbor" {
		t.Fatalf("unexpected codex edit JSON: %+v", parsed)
	}
	if len(parsed.WritableDirs) != 1 || parsed.WritableDirs[0] != extraDir {
		t.Fatalf("unexpected writable dirs: %+v", parsed.WritableDirs)
	}

	// Clear individual overrides with inherit / --clear-add-dirs.
	out, err = runEdit("--sandbox", "inherit", "--clear-add-dirs", "--reasoning", "inherit", "--json", codexID)
	if err != nil {
		t.Fatalf("clear overrides failed: %v", err)
	}
	parsed = editSessionOutput{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.SandboxMode != "" || parsed.ReasoningEffort != "" || len(parsed.WritableDirs) != 0 {
		t.Fatalf("expected cleared fields, got %+v", parsed)
	}
	probeCodexStatusLineCapability = func(context.Context, string, []string) (string, error) {
		t.Fatal("saving Inherit probed Harbor status line capability")
		return "", nil
	}
	if _, err := runEdit("--status-line", "inherit", codexID); err != nil {
		t.Fatalf("could not restore Inherit: %v", err)
	}

	// Edit stopped AGY session.
	out, err = runEdit(
		"--model", "gemini-4-neon-high",
		"--permission-mode", "accept-edits",
		"--sandbox", "on",
		"--auto-compact", "80%",
		"--add-dir", extraDir,
		"--status-line", "harbor",
		"--json",
		agyID,
	)
	if err != nil {
		t.Fatalf("edit agy failed: %v", err)
	}
	parsed = editSessionOutput{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Model != "gemini-4-neon-high" || parsed.PermissionMode != "accept-edits" || !parsed.AGYSandbox || parsed.AutoCompact != "80%" || parsed.StatusLine != "harbor" {
		t.Fatalf("unexpected agy edit JSON: %+v", parsed)
	}

	// AGY --clear-model & --reset.
	out, err = runEdit("--reset", "--json", agyID)
	if err != nil {
		t.Fatalf("reset agy failed: %v", err)
	}
	parsed = editSessionOutput{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Model != "" || parsed.PermissionMode != "" || parsed.AGYSandbox || parsed.AutoCompact != "" {
		t.Fatalf("expected reset agy options, got %+v", parsed)
	}
}

func TestAgentSkillDocumentsEditAndSendKeys(t *testing.T) {
	allSkillText := harborAgentSkillAllText()
	for _, want := range []string{
		"agent send-keys",
		"pane send-text",
		"ah edit",
		"--restart --yes",
		"Do not drive interactive client menus",
	} {
		if !strings.Contains(allSkillText, want) {
			t.Fatalf("bundled agent-harbor skill missing %q", want)
		}
	}
}
