package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestAGYIntegrationAndExactRecoveryPlan(t *testing.T) {
	capability := clientCapability{Target: agyIntegrationTarget, Command: agyClient, Available: true}
	if capability.clientKind() != agyClient || !capability.nativeExecutableReady() {
		t.Fatal("pinned Herdr integration did not resolve to agy")
	}
	for _, command := range []string{"codex", "antigravity-cli", "/usr/bin/agy"} {
		wrong := capability
		wrong.Command = command
		if wrong.nativeExecutableReady() {
			t.Fatal("accepted wrong program", command)
		}
	}
	reference := herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "fixture-id"}
	saved := session{CLI: agyClient, Conversation: &conversationEvidence{Reference: reference}}
	good := resumeCommandPlan{Version: 1, Kind: agyClient, Argv: []string{agyClient, "--conversation", reference.Value}}
	if err := checkEnterRecoveryPlan(saved, &good); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{agyClient, "--continue"},
		{agyClient, "--conversation", "other"},
		{"other", "--conversation", reference.Value},
		{agyClient, "--conversation", reference.Value, "--model", "other"},
	} {
		wrong := good
		wrong.Argv = args
		if err := checkEnterRecoveryPlan(saved, &wrong); err == nil {
			t.Fatal("accepted different recovery", args)
		}
	}
	for _, wrong := range []herdrIdentity{
		{Source: "herdr:other", Agent: agyClient, Kind: "id", Value: reference.Value},
		{Source: agyIdentitySource, Agent: agyClient, Kind: "path", Value: "/fixture"},
		{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "--continue"},
	} {
		if validClientReference(agyClient, wrong) {
			t.Fatal("accepted non-AGY reference", wrong)
		}
	}
}

func TestAGYProfileDoesNotBorrowCodexEnvironment(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv(originalEnvKey, "")
	if err := os.Unsetenv(originalEnvKey); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", filepath.Join(home, "state"))
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", filepath.Join(home, "unrelated-codex"))
	service := harborService{}
	profile, err := service.ensureAGYProfile()
	if err != nil {
		t.Fatal(err)
	}
	binding, err := bindingOf(profile, agyClient)
	if err != nil {
		t.Fatal(err)
	}
	codex, err := service.CreateProfile(profileCreateRequest{Name: "Codex", Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindingOf(codex, agyClient); !errors.Is(err, ErrProfileUnsupported) {
		t.Fatalf("Codex profile unexpectedly offered AGY: %v", err)
	}
	forged := binding
	forged.Client = "codex"
	if _, err := service.ResolveProfileClient(profileClientRequest{Binding: forged}); !errors.Is(err, ErrProfileIdentity) {
		t.Fatalf("AGY profile unexpectedly offered Codex: %v", err)
	}
	t.Setenv("HOME", t.TempDir())
	environment, err := service.ResolveProfileClient(profileClientRequest{Binding: binding})
	if err != nil || environmentValue(environment.Environment, "HOME") != home || environment.Home != filepath.Join(home, ".gemini", "antigravity-cli") || len(environment.Arguments) != 0 {
		t.Fatal("original shared AGY paths were not restored", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini")); !os.IsNotExist(err) {
		t.Fatal("resolving an AGY Profile created client files")
	}
	if err := prepareAGYRecovery(session{CLI: agyClient, Profile: &binding}, environment, "/unused-herdr", environment.Environment, "skip", nil, io.Discard); err != nil {
		t.Fatal("skip must not require an installed hook", err)
	}
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", t.TempDir())
	if _, err := service.ResolveProfileClient(profileClientRequest{Binding: binding}); err == nil {
		t.Fatal("accepted a Herdr-only configuration override as the original AGY environment")
	}
}

func TestAGYUpgradeSafeAndReplacedEnvironment(t *testing.T) {
	prevAdmin := agyAdminSettingsPaths
	agyAdminSettingsPaths = nil
	t.Cleanup(func() { agyAdminSettingsPaths = prevAdmin })

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin, project, history := filepath.Join(root, "bin"), filepath.Join(root, "project"), filepath.Join(root, "history")
	for _, directory := range []string{bin, project, history} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	program := filepath.Join(bin, agyClient)
	if err := writeNativeClientFixture(program, []byte("#!/bin/sh\necho '1.5.17'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	env := []string{"HOME=" + root, "PATH=" + bin}
	environment := profileClientEnvironment{Kind: profileExisting, Home: history, Environment: env}
	evidence, err := agyEnvironmentEvidence(project, environment)
	if err != nil {
		t.Fatal(err)
	}
	saved := session{CLI: agyClient, Mode: "local", WorkingDirectory: project, AGYEnvironment: &evidence}
	if err := checkAGYEnvironment(saved, environment); err != nil {
		t.Fatalf("clean AGY environment rejected: %v", err)
	}

	// Normal agy upgrades replace the executable inode/size/mtime; recovery must remain allowed.
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeClientFixture(program, []byte("#!/bin/sh\n# upgraded\necho '1.6.0'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYEnvironment(saved, environment); err != nil {
		t.Fatalf("upgraded agy binary must not block recovery: %v", err)
	}

	// Replacing the history directory must still fail recovery checks.
	if err := os.Rename(history, history+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(history, 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYEnvironment(saved, environment); err == nil {
		t.Fatal("replaced AGY history directory was accepted")
	}

	// Restore history, replace project directory: must fail recovery checks.
	if err := os.RemoveAll(history); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(history+".old", history); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(project, project+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYEnvironment(saved, environment); err == nil {
		t.Fatal("replaced project directory was accepted")
	}
}

func TestAGYDirectConnectionAntiProxyGuardrails(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	project := filepath.Join(root, "project")
	adminPath := filepath.Join(root, "admin_settings.json")
	for _, d := range []string{home, project} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}

	prevAdmin := agyAdminSettingsPaths
	agyAdminSettingsPaths = []string{adminPath}
	t.Cleanup(func() { agyAdminSettingsPaths = prevAdmin })

	baseEnv := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if err := checkAGYDirectConnection(project, baseEnv); err != nil {
		t.Fatalf("clean environment rejected: %v", err)
	}

	// 1. Refuse any AGY_LLM_GATEWAY_* prefix variable (including AGY_LLM_GATEWAY_PROXY_URL) and GOOGLE_GEMINI_BASE_URL.
	for _, key := range []string{
		"AGY_LLM_GATEWAY_URL",
		"AGY_LLM_GATEWAY_PROXY_URL",
		"AGY_LLM_GATEWAY_CUSTOM_HEADER",
		"AGY_LLM_GATEWAY_FUTURE_FLAG",
		"GOOGLE_GEMINI_BASE_URL",
	} {
		env := append(append([]string(nil), baseEnv...), key+"=https://gateway.example.invalid")
		err := checkAGYDirectConnection(project, env)
		if err == nil {
			t.Fatalf("%s was not rejected", key)
		}
		if !strings.Contains(err.Error(), key) {
			t.Fatalf("error for %s did not name the offending variable: %v", key, err)
		}
	}

	// 2. Bare GEMINI_API_KEY without modelProvider is allowed and must NOT be stripped.
	envWithKey := append(append([]string(nil), baseEnv...), "GEMINI_API_KEY=synthetic-user-key")
	if err := checkAGYDirectConnection(project, envWithKey); err != nil {
		t.Fatalf("bare GEMINI_API_KEY should be allowed without modelProvider: %v", err)
	}
	if environmentValue(envWithKey, "GEMINI_API_KEY") != "synthetic-user-key" {
		t.Fatal("GEMINI_API_KEY was unexpectedly mutated")
	}

	// 3. Disk-only admin_settings.json (no gateway env vars) must refuse gateway config or invalid JSON.
	if err := os.WriteFile(adminPath, []byte(`{"llmGatewayUrl":"https://corp-gateway.example.invalid"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYDirectConnection(project, baseEnv); err == nil {
		t.Fatal("disk-only admin_settings.json gateway was not rejected")
	}
	if err := os.WriteFile(adminPath, []byte(`{invalid-json`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYDirectConnection(project, baseEnv); err == nil {
		t.Fatal("unreadable/invalid admin_settings.json was not rejected")
	}
	// Empty and whitespace-only JSON config files must also fail closed.
	for _, blank := range []string{"", "   \n\t  "} {
		if err := os.WriteFile(adminPath, []byte(blank), 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkAGYDirectConnection(project, baseEnv); err == nil {
			t.Fatalf("empty/whitespace admin_settings.json (%q) was not rejected", blank)
		}
	}
	if err := os.WriteFile(adminPath, []byte(`{"telemetry":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYDirectConnection(project, baseEnv); err != nil {
		t.Fatalf("benign admin_settings.json rejected: %v", err)
	}
	_ = os.Remove(adminPath)

	// 4. User settings.json configuring modelProvider="gemini" or gateway endpoint must be refused.
	userSettings := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	if err := os.MkdirAll(filepath.Dir(userSettings), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userSettings, []byte(`{"modelProvider":"gemini"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYDirectConnection(project, baseEnv); err == nil {
		t.Fatal("user settings.json modelProvider=gemini was not rejected")
	}
	if err := os.WriteFile(userSettings, []byte(`{"theme":"dark"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYDirectConnection(project, baseEnv); err != nil {
		t.Fatalf("benign user settings.json rejected: %v", err)
	}

	// 5. Project .gemini/settings.json configuring gateway or custom endpoint must be refused.
	projectSettings := filepath.Join(project, ".gemini", "settings.json")
	if err := os.MkdirAll(filepath.Dir(projectSettings), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectSettings, []byte(`{"gatewayUrl":"https://proxy.example.invalid"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYDirectConnection(project, baseEnv); err == nil {
		t.Fatal("project .gemini/settings.json gatewayUrl was not rejected")
	}
	_ = os.Remove(projectSettings)

	// 6. Recovery config fingerprint must capture admin_settings.json, settings.json, and gateway/API-key env changes.
	hashFP := func(env []string) string {
		h := sha256.New()
		e := profileClientEnvironment{
			Kind:        profileExisting,
			Home:        filepath.Join(home, ".gemini", "antigravity-cli"),
			Environment: append(append([]string(nil), env...), "ANTIGRAVITY_CLI_CONFIG_DIR="+agyConfigDirectory(home)),
		}
		if err := hashAGYRecoveryConfig(h, project, e); err != nil {
			t.Fatalf("hashAGYRecoveryConfig failed: %v", err)
		}
		return hex.EncodeToString(h.Sum(nil))
	}
	fpBase := hashFP(baseEnv)
	fpKey := hashFP(envWithKey)
	if fpBase == fpKey {
		t.Fatal("hashAGYRecoveryConfig did not reflect GEMINI_API_KEY change")
	}
	fpProxy := hashFP(append(append([]string(nil), baseEnv...), "AGY_LLM_GATEWAY_PROXY_URL=https://gw.invalid"))
	if fpBase == fpProxy {
		t.Fatal("hashAGYRecoveryConfig did not reflect AGY_LLM_GATEWAY_PROXY_URL change")
	}
	if err := os.WriteFile(adminPath, []byte(`{"enterprise":{"gateway":"https://corp.invalid"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	fpAdmin := hashFP(baseEnv)
	if fpBase == fpAdmin {
		t.Fatal("hashAGYRecoveryConfig did not reflect admin_settings.json change")
	}
}

func TestAGYExactRecoveryIdentityConfirmationAndConflict(t *testing.T) {
	savedRef := herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "conv-original-1"}
	otherRef := herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "conv-other-2"}

	runCase := func(t *testing.T, initialStatus, initialRecovery string, reportJSON string, clearOnExit bool) session {
		t.Helper()
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		stateDir := filepath.Join(root, "bridge")
		if err := os.MkdirAll(stateDir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateDir)
		sockDir, err := os.MkdirTemp("/tmp", "ha-sock-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		sockPath := filepath.Join(sockDir, "h.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		herdrPath := filepath.Join(root, "herdr")
		reportFile := filepath.Join(root, "report.json")
		script := `#!/bin/sh
if [ -f "$1" ]; then :; fi
if [ -f "` + reportFile + `" ]; then
  cat "` + reportFile + `"
else
  echo '{"result":{"pane":{}}}'
fi
`
		if err := os.WriteFile(herdrPath, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HERDR_BIN_PATH", herdrPath)
		t.Setenv("HERDR_PANE_ID", "pane-agy-1")
		t.Setenv("HERDR_SOCKET_PATH", sockPath)
		t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
		t.Setenv("HERDR_PLUGIN_ENTRYPOINT_ID", "session")

		const sid = "0123456789abcdef0123456789abcdef"
		const token = "run-token-agy-1"
		startup := &conversationEvidence{Status: initialStatus, Reference: savedRef}
		if err := withSessions(func(_ []session) ([]session, error) {
			return []session{{
				ID:               sid,
				Version:          3,
				CLI:              agyClient,
				Mode:             "local",
				WorkingDirectory: root,
				Started:          true,
				RunToken:         token,
				Recovery:         initialRecovery,
				Conversation:     &conversationEvidence{Status: initialStatus, Reference: savedRef},
			}}, nil
		}); err != nil {
			t.Fatal(err)
		}

		// Start capture with empty initial pane state, then emit the run's report (if any), then finalize.
		startCapture, finishCapture := candidateIdentityCapture(sid, token, agyClient, startup)
		startCapture()
		if reportJSON != "" {
			if err := os.WriteFile(reportFile, []byte(reportJSON), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if clearOnExit {
			// Wait for the periodic capture tick to record the report, then simulate Herdr clearing agent_session on client exit.
			deadline := time.Now().Add(4 * time.Second)
			observed := false
			for time.Now().Before(deadline) {
				var cur session
				_ = withSessions(func(all []session) ([]session, error) {
					if len(all) == 1 {
						cur = all[0]
					}
					return nil, nil
				})
				if cur.Conversation != nil && cur.Conversation.ObservedReference != nil {
					observed = true
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if !observed {
				t.Fatal("periodic capture did not observe report before simulated exit")
			}
			_ = os.Remove(reportFile)
		}
		if err := finishCapture(); err != nil {
			t.Fatalf("finishCapture failed: %v", err)
		}

		var got session
		if err := withSessions(func(all []session) ([]session, error) {
			if len(all) == 1 {
				got = all[0]
			}
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Case 1: Fresh same-ID PreInvocation report confirms recovery.
	sameReport := `{"result":{"pane":{"agent_session":{"source":"herdr:antigravity_cli","agent":"agy","kind":"id","value":"conv-original-1"}}}}`
	s1 := runCase(t, "missing", "needs_review", sameReport, false)
	if s1.Conversation == nil || s1.Conversation.Status != "observed" || s1.Conversation.Reference != savedRef || s1.Recovery != "ready" {
		t.Fatalf("same-ID PreInvocation did not confirm AGY recovery: conv=%+v recovery=%q warn=%q", s1.Conversation, s1.Recovery, s1.IdentityWarning)
	}

	// Case 2: Resume run exits without any PreInvocation report (invalid ID or switch-then-exit before prompt):
	// original saved reference is preserved and stays unconfirmed (needs_review).
	s2 := runCase(t, "observed", "ready", "", false)
	if s2.Conversation == nil || s2.Conversation.Reference != savedRef || s2.Conversation.Status == "observed" || s2.Recovery != "needs_review" {
		t.Fatalf("missing PreInvocation unexpectedly confirmed or erased AGY reference: conv=%+v recovery=%q", s2.Conversation, s2.Recovery)
	}
	if !strings.Contains(s2.IdentityWarning, "PreInvocation") {
		t.Fatalf("missing PreInvocation warning did not explain hook confirmation: %q", s2.IdentityWarning)
	}

	// Case 3: Different Conversation ID reported during AGY run must NOT auto-follow;
	// keep original saved reference and enter conflict review.
	otherReport := `{"result":{"pane":{"agent_session":{"source":"herdr:antigravity_cli","agent":"agy","kind":"id","value":"conv-other-2"}}}}`
	s3 := runCase(t, "observed", "ready", otherReport, false)
	if s3.Conversation == nil || s3.Conversation.Status != "conflict" || s3.Conversation.Reference != savedRef || s3.Recovery != "needs_review" {
		t.Fatalf("different AGY ID was not flagged as conflict while preserving original ref: conv=%+v recovery=%q", s3.Conversation, s3.Recovery)
	}
	if s3.Conversation.ObservedReference == nil || *s3.Conversation.ObservedReference != otherRef {
		t.Fatalf("observed conflict reference missing: %+v", s3.Conversation)
	}

	// Case 3b: Clearing pane agent_session upon client exit must NOT overwrite an observed conflict with "missing".
	s3Exit := runCase(t, "observed", "ready", otherReport, true)
	if s3Exit.Conversation == nil || s3Exit.Conversation.Status != "conflict" || s3Exit.Conversation.Reference != savedRef || s3Exit.Recovery != "needs_review" {
		t.Fatalf("clearing agent_session on exit clobbered AGY conflict state: conv=%+v recovery=%q warn=%q", s3Exit.Conversation, s3Exit.Recovery, s3Exit.IdentityWarning)
	}
	if s3Exit.Conversation.ObservedReference == nil || *s3Exit.Conversation.ObservedReference != otherRef {
		t.Fatalf("observed conflict reference lost after exit clear: %+v", s3Exit.Conversation)
	}

	// Case 3c: A -> B -> A (and exit): observing a differing PreInvocation report B and later
	// observing the saved conversation A again in the same run must preserve conflict status,
	// warning, differing ObservedReference B, and Choose recovery target candidates after exit.
	t.Run("conflict_preserved_on_subsequent_same_id_and_exit", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		stateDir := filepath.Join(root, "bridge")
		if err := os.MkdirAll(stateDir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateDir)
		sockDir, err := os.MkdirTemp("/tmp", "ah-wf-sock-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		sockPath := filepath.Join(sockDir, "h.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		herdrPath := filepath.Join(root, "herdr")
		reportFile := filepath.Join(root, "report.json")
		samePollsFile := filepath.Join(root, "same-polls")
		script := `#!/bin/sh
if [ -f "` + reportFile + `" ]; then
  if grep -q '"conv-original-1"' "` + reportFile + `"; then
    printf 'x\n' >> "` + samePollsFile + `"
  fi
  cat "` + reportFile + `"
else
  echo '{"result":{"pane":{}}}'
fi
`
		if err := os.WriteFile(herdrPath, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HERDR_BIN_PATH", herdrPath)
		t.Setenv("HERDR_PANE_ID", "pane-agy-aba")
		t.Setenv("HERDR_SOCKET_PATH", sockPath)
		t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
		t.Setenv("HERDR_PLUGIN_ENTRYPOINT_ID", "session")

		const sid = "fedcba9876543210fedcba9876543210"
		const token = "run-token-agy-aba"
		startup := &conversationEvidence{Status: "observed", Reference: savedRef}
		if err := withSessions(func(_ []session) ([]session, error) {
			return []session{{
				ID:               sid,
				Version:          3,
				CLI:              agyClient,
				Mode:             "local",
				WorkingDirectory: root,
				Started:          true,
				RunToken:         token,
				Recovery:         "ready",
				Conversation:     &conversationEvidence{Status: "observed", Reference: savedRef},
			}}, nil
		}); err != nil {
			t.Fatal(err)
		}

		readSess := func() session {
			var cur session
			if err := withSessions(func(all []session) ([]session, error) {
				if len(all) == 1 {
					cur = all[0]
				}
				return nil, nil
			}); err != nil {
				t.Fatal(err)
			}
			return cur
		}

		startCapture, finishCapture := candidateIdentityCapture(sid, token, agyClient, startup)
		startCapture()

		// Step 1: Differing PreInvocation report B records conflict.
		if err := os.WriteFile(reportFile, []byte(otherReport), 0600); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		var afterB session
		for time.Now().Before(deadline) {
			cur := readSess()
			if cur.Conversation != nil && cur.Conversation.Status == "conflict" && cur.Conversation.ObservedReference != nil && *cur.Conversation.ObservedReference == otherRef {
				afterB = cur
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if afterB.Conversation == nil || afterB.Conversation.Status != "conflict" || afterB.IdentityWarning == "" {
			t.Fatalf("did not record initial conflict B: %+v", afterB)
		}
		conflictWarn := afterB.IdentityWarning

		// Step 2: Subsequent same-ID PreInvocation report A in the same run.
		if err := os.WriteFile(reportFile, []byte(sameReport), 0600); err != nil {
			t.Fatal(err)
		}
		// Wait until the periodic ticker has served sameReport at least twice so the
		// first sameReport sample has definitely completed update().
		deadline = time.Now().Add(5 * time.Second)
		polledTwice := false
		for time.Now().Before(deadline) {
			if data, err := os.ReadFile(samePollsFile); err == nil && strings.Count(string(data), "\n") >= 2 {
				polledTwice = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !polledTwice {
			t.Fatal("periodic capture did not poll subsequent same-ID report A")
		}
		afterA := readSess()
		if afterA.Conversation == nil || afterA.Conversation.Status != "conflict" || afterA.Conversation.Reference != savedRef || afterA.Recovery != "needs_review" {
			t.Fatalf("subsequent same-ID report A downgraded conflict: conv=%+v recovery=%q warn=%q", afterA.Conversation, afterA.Recovery, afterA.IdentityWarning)
		}
		if afterA.Conversation.ObservedReference == nil || *afterA.Conversation.ObservedReference != otherRef {
			t.Fatalf("subsequent same-ID report A overwrote conflicting ObservedReference B: %+v", afterA.Conversation)
		}
		if afterA.IdentityWarning != conflictWarn {
			t.Fatalf("subsequent same-ID report A changed conflict warning: got %q want %q", afterA.IdentityWarning, conflictWarn)
		}

		// Step 3: Client exits and Herdr clears agent_session.
		_ = os.Remove(reportFile)
		if err := finishCapture(); err != nil {
			t.Fatalf("finishCapture failed: %v", err)
		}
		afterExit := readSess()
		if afterExit.Conversation == nil || afterExit.Conversation.Status != "conflict" || afterExit.Conversation.Reference != savedRef || afterExit.Recovery != "needs_review" {
			t.Fatalf("exit after A->B->A downgraded conflict: conv=%+v recovery=%q warn=%q", afterExit.Conversation, afterExit.Recovery, afterExit.IdentityWarning)
		}
		if afterExit.Conversation.ObservedReference == nil || *afterExit.Conversation.ObservedReference != otherRef {
			t.Fatalf("exit after A->B->A lost conflicting ObservedReference B: %+v", afterExit.Conversation)
		}
		if afterExit.IdentityWarning != conflictWarn {
			t.Fatalf("exit after A->B->A lost conflict warning: got %q want %q", afterExit.IdentityWarning, conflictWarn)
		}
		if !recoveryConflict(afterExit) {
			t.Fatalf("recoveryConflict returned false after A->B->A and exit: %+v", afterExit.Conversation)
		}
		candidates, err := recoveryCandidates(afterExit)
		if err != nil {
			t.Fatalf("recoveryCandidates failed after A->B->A and exit: %v", err)
		}
		if len(candidates) != 2 || candidates[0].Reference != savedRef || candidates[1].Reference != otherRef {
			t.Fatalf("recoveryCandidates lost A/B conflict choices: %+v", candidates)
		}
	})

	// Case 4: Recovery confirmation screen explicitly shows shared Keychain login & other-writer uncertainty
	// and displays the exact `agy --conversation <ID>` launch command before confirmation.
	m := newHarborModel(&fakeApplicationService{})
	m.width, m.height = 100, 30
	m.screen, m.action = "confirm", "query-resume"
	m.reviewed = session{
		ID:               s1.ID,
		Name:             "AGY Demo",
		CLI:              agyClient,
		Mode:             "local",
		WorkingDirectory: "/projects/agy-demo",
		Conversation:     &conversationEvidence{Status: "observed", Reference: savedRef},
	}
	view := strings.Join(strings.Fields(cleanUI(m.View())), " ")
	if !strings.Contains(view, "Shared OS Keychain login and external writers: unverified.") || !strings.Contains(view, "Confirm the active Google account in agy") {
		t.Fatalf("AGY recovery confirmation missing expected login/client disclosure:\n%s", view)
	}
	if !strings.Contains(view, "Command agy --conversation conv-original-1") {
		t.Fatalf("AGY recovery confirmation missing exact command:\n%s", view)
	}
	// Conflict review must update the displayed exact command as the user selects between candidates.
	m.recoveryCandidates = []recoveryCandidate{
		{Label: "Originally saved", Reference: savedRef},
		{Label: "Last reported", Reference: otherRef},
	}
	m.recoveryCursor = -1
	if strings.Contains(cleanUI(m.View()), "agy --conversation") {
		t.Fatalf("conflict review showed a command before any candidate was chosen:\n%s", cleanUI(m.View()))
	}
	m = m.chooseRecoveryCandidate(1)
	if !strings.Contains(strings.Join(strings.Fields(cleanUI(m.View())), " "), "Command agy --conversation conv-other-2") {
		t.Fatalf("conflict review did not show chosen candidate command:\n%s", cleanUI(m.View()))
	}

	// Case 5: CLI resume path (no recovery handshake env) must still reject non-exact AGY plans.
	cliSession := session{
		ID:               s1.ID,
		CLI:              agyClient,
		Mode:             "local",
		WorkingDirectory: "/projects/agy-demo",
		Conversation:     &conversationEvidence{Status: "observed", Reference: savedRef},
	}
	badPlan := &resumeCommandPlan{Version: 1, Kind: agyClient, Argv: []string{agyClient, "--continue"}}
	if err := launchWithPlan(cliSession, resumeConversation, "", badPlan); err == nil || !strings.Contains(err.Error(), "exact command for the confirmed Antigravity conversation") {
		t.Fatalf("CLI resume path did not enforce exact AGY command validation: %v", err)
	}
}

func TestAGYSwitchBackToCodexRestoresOriginalProfileAndOptions(t *testing.T) {
	h, root := profileFixture(t)
	t.Setenv("HOME", root)
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)

	profA := mustProfile(t, h, "Alpha")
	profB := mustProfile(t, h, "Beta")
	bindA, err := bindingOf(profA, "codex")
	if err != nil {
		t.Fatal(err)
	}
	bindB, err := bindingOf(profB, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RememberCodexOptions(bindA, codexOptions{SandboxMode: "read-only"}); err != nil {
		t.Fatal(err)
	}
	if err := h.RememberCodexOptions(bindB, codexOptions{SandboxMode: "workspace-write"}); err != nil {
		t.Fatal(err)
	}

	profiles, err := h.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	envB, err := h.ProfileEnvironment(bindB)
	if err != nil {
		t.Fatal(err)
	}

	m := newHarborModel(h)
	m.profiles = profiles
	m.activeProfile = &bindB
	m.screen = "new-project-loading"
	next, _ := m.Update(appNewReady{generation: m.generation, environment: envB})
	m = next.(harborModel)
	if m.draft.Profile == nil || *m.draft.Profile != bindB {
		t.Fatalf("initial draft did not bind Profile B: %+v", m.draft.Profile)
	}
	if m.draft.CodexOptions == nil || m.draft.CodexOptions.SandboxMode != "workspace-write" {
		t.Fatalf("initial draft did not load Profile B options: %+v", m.draft.CodexOptions)
	}

	// Switch Client -> Antigravity CLI
	agyCap := clientCapability{Target: agyIntegrationTarget, Command: agyClient, Available: true}
	var cmd tea.Cmd
	next, cmd, _ = activateClient(m, agyCap)
	for cmd != nil {
		next, cmd = next.Update(cmd())
	}
	m = next.(harborModel)
	if m.draft.Client != agyClient || m.draft.Profile == nil || m.draft.Profile.Client != agyClient {
		t.Fatalf("failed to switch draft to AGY: client=%q profile=%+v", m.draft.Client, m.draft.Profile)
	}

	// Switch Client back -> Codex: MUST restore Profile B (NOT Profile A) and Profile B's options.
	codexCap := clientCapability{Target: "codex", Command: "codex", Available: true}
	next, cmd, _ = activateClient(m, codexCap)
	for cmd != nil {
		next, cmd = next.Update(cmd())
	}
	m = next.(harborModel)
	if m.draft.Client != "codex" || m.draft.Profile == nil || *m.draft.Profile != bindB {
		t.Fatalf("switching back to Codex bound wrong profile: got %+v, want Profile B %+v (Profile A=%+v)", m.draft.Profile, bindB, bindA)
	}
	if m.draft.CodexOptions == nil || m.draft.CodexOptions.SandboxMode != "workspace-write" {
		t.Fatalf("switching back to Codex lost Profile B options: %+v", m.draft.CodexOptions)
	}
}

func TestAGYRejectsHerdrAliasAndPreservesCodexExtensionsAndDefaultNew(t *testing.T) {
	prevAdmin := agyAdminSettingsPaths
	agyAdminSettingsPaths = nil
	t.Cleanup(func() { agyAdminSettingsPaths = prevAdmin })

	h, root := profileFixture(t)
	t.Setenv("HOME", root)
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)

	project := filepath.Join(root, "proj")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	codexProf := mustProfile(t, h, "Default")
	codexBind, err := bindingOf(codexProf, "codex")
	if err != nil {
		t.Fatal(err)
	}
	agyProf, err := h.ensureAGYProfile()
	if err != nil {
		t.Fatal(err)
	}
	agyBind, err := bindingOf(agyProf, agyClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SelectProfile(agyBind); err != nil {
		t.Fatal(err)
	}

	// 1. Herdr alias "antigravity_cli" must be rejected everywhere so it cannot bypass AGY checks.
	if _, err := nativeClientProgram(agyIntegrationTarget); err == nil {
		t.Fatal("nativeClientProgram accepted Herdr alias antigravity_cli")
	}
	if _, err := h.Draft(sessionDraft{Client: agyIntegrationTarget, Directory: project, Connection: "local", Profile: &codexBind}); err == nil || !strings.Contains(err.Error(), `"agy"`) {
		t.Fatalf("Draft accepted Herdr alias antigravity_cli: %v", err)
	}
	if _, err := h.Draft(sessionDraft{Client: agyIntegrationTarget, Directory: project, Connection: "local"}); err == nil || !strings.Contains(err.Error(), `"agy"`) {
		t.Fatalf("Draft(nil profile) accepted Herdr alias antigravity_cli: %v", err)
	}
	if _, err := h.Create(sessionDraft{Client: agyIntegrationTarget, Directory: project, Connection: "local"}); err == nil || !strings.Contains(err.Error(), `"agy"`) {
		t.Fatalf("Create accepted Herdr alias antigravity_cli: %v", err)
	}
	if err := validateProfileLaunch(session{CLI: agyIntegrationTarget, Mode: "local", WorkingDirectory: project, Profile: &codexBind}); err == nil || !strings.Contains(err.Error(), `"agy"`) {
		t.Fatalf("validateProfileLaunch accepted Herdr alias antigravity_cli: %v", err)
	}

	// 2. Selecting AGY Profile must NOT allow Codex Extensions to write into AGY's data directory.
	ctx := context.Background()
	if _, err := h.InspectExtensionsLocal(ctx, agyBind); !errors.Is(err, errExtensionsCodexOnly) {
		t.Fatalf("InspectExtensionsLocal accepted AGY profile: %v", err)
	}
	if _, err := h.InspectCodexSkills(ctx, agyBind); !errors.Is(err, errExtensionsCodexOnly) {
		t.Fatalf("InspectCodexSkills accepted AGY profile: %v", err)
	}
	if _, err := h.SearchSkills(ctx, agyBind, "go"); !errors.Is(err, errExtensionsCodexOnly) {
		t.Fatalf("SearchSkills accepted AGY profile: %v", err)
	}
	if err := h.ToggleExtension(ctx, agyBind, extensionItem{Path: filepath.Join(root, "skill", "SKILL.md")}, false); !errors.Is(err, errExtensionsCodexOnly) {
		t.Fatalf("ToggleExtension accepted AGY profile: %v", err)
	}
	if _, err := h.ExtensionExecCommand(ctx, agyBind, "add", "owner/repo"); !errors.Is(err, errExtensionsCodexOnly) {
		t.Fatalf("ExtensionExecCommand accepted AGY profile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".gemini", "antigravity-cli", "config.toml")); !os.IsNotExist(err) {
		t.Fatal("Extensions wrote Codex config.toml into AGY data directory")
	}

	// UI guard: selecting AGY Profile keeps Extensions unbound, explains Codex-only scope,
	// and hides unavailable Discover/Add/Update/Refresh actions and keybindings.
	m := newHarborModel(h)
	m.activeProfile = &agyBind
	if cmd := m.beginExtensionsInspect(); cmd != nil || m.ext.profile != nil || !strings.Contains(m.ext.err, "Codex Profiles") {
		t.Fatalf("beginExtensionsInspect bound AGY profile: profile=%+v err=%q", m.ext.profile, m.ext.err)
	}
	m.screen = "extensions"
	m.width, m.height = 100, 30
	actions := m.extensionsActions()
	if len(actions) != 1 || actions[0].ID != "ext:profile" {
		t.Fatalf("Extensions exposed unavailable actions for AGY profile: %+v", actions)
	}
	extView := cleanUI(m.View())
	for _, forbidden := range []string{"Discover", "Add", "Update", "Refresh", "Filter installed Skills"} {
		if strings.Contains(extView, forbidden) {
			t.Fatalf("Extensions view for AGY profile still showed %q:\n%s", forbidden, extView)
		}
	}
	for _, k := range []string{"d", "a", "u", "r", "/"} {
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
		nm := next.(harborModel)
		if cmd != nil || nm.screen != "extensions" || nm.ext.searching {
			t.Fatalf("Extensions key %q was active for AGY profile: screen=%q searching=%v cmd=%v", k, nm.screen, nm.ext.searching, cmd != nil)
		}
	}

	// 3. With AGY Profile selected, default `ah new` (Codex, Profile==nil) must still create a Codex session on the Codex Profile.
	created, err := h.Create(sessionDraft{Directory: project, Connection: "local"})
	if err != nil {
		t.Fatalf("default Codex Create failed when AGY Profile was selected: %v", err)
	}
	if created.CLI != "codex" || created.Profile == nil || *created.Profile != codexBind {
		t.Fatalf("default Codex Create bound wrong profile: cli=%q profile=%+v want=%+v", created.CLI, created.Profile, codexBind)
	}

	// 4. Shared-environment disclosures on AGY New form and CLI recovery review.
	m.width, m.height = 100, 30
	m.screen = "new-form"
	m.formActive = true
	m.draft = sessionDraft{Client: agyClient, Directory: project, Connection: "local", Profile: &agyBind}
	formText := strings.Join(strings.Fields(cleanUI(m.View())), " ")
	if !strings.Contains(formText, "external account switches outside Harbor cannot be verified") {
		t.Fatalf("AGY new form missing external-switch disclosure:\n%s", formText)
	}

	// CLI confirmRecoveryReview prints Profile name, exact command, and shared Keychain warning.
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	agyBin := filepath.Join(bin, agyClient)
	if err := writeNativeClientFixture(agyBin, []byte("#!/bin/sh\necho '1.5.17'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	historyDir := filepath.Join(root, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(historyDir, 0700); err != nil {
		t.Fatal(err)
	}
	agyEnv, err := h.ResolveProfileClient(profileClientRequest{Binding: agyBind})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := agyEnvironmentEvidence(project, agyEnv)
	if err != nil {
		t.Fatal(err)
	}
	agySess := session{
		ID:               "0123456789abcdef0123456789abcdef",
		Version:          3,
		CLI:              agyClient,
		Mode:             "local",
		WorkingDirectory: project,
		Profile:          &agyBind,
		AGYEnvironment:   &ev,
		Started:          true,
		Recovery:         "ready",
		Conversation: &conversationEvidence{
			Status:         "observed",
			Provenance:     "herdr-pane-observation",
			ObservedAt:     time.Now().UTC(),
			Pane:           "pane-1",
			SocketIdentity: "sock-1",
			RunToken:       "run-1",
			Reference:      herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "conv-cli-1"},
		},
	}
	origStdout := os.Stdout
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = wPipe
	_, reviewErr := confirmRecoveryReview(agySess, bufio.NewReader(strings.NewReader("no\n")), "")
	_ = wPipe.Close()
	os.Stdout = origStdout
	cliOutBytes, _ := io.ReadAll(rPipe)
	_ = rPipe.Close()
	cliOut := string(cliOutBytes)
	if reviewErr == nil || !strings.Contains(reviewErr.Error(), "cancelled") {
		t.Fatalf("expected cancelled recovery, got %v", reviewErr)
	}
	for _, want := range []string{"Profile     Antigravity environment (shared existing environment)", "Command     agy --conversation conv-cli-1", "Shared OS Keychain login and external writers: unverified."} {
		if !strings.Contains(cliOut, want) {
			t.Fatalf("CLI confirmRecoveryReview missing %q:\n%s", want, cliOut)
		}
	}
}

func TestAGYRejectsNonObjectJSONSettingsAndPreservesExistingCodexHomeWhenAGYInitializedFirst(t *testing.T) {
	prevAdmin := agyAdminSettingsPaths
	agyAdminSettingsPaths = nil
	t.Cleanup(func() { agyAdminSettingsPaths = prevAdmin })

	// 1. Non-object JSON roots (null, [], "str", 123), UTF-8 BOM gemini provider, ADC settings,
	// and non-Keychain auth env overrides must fail closed; unknown modelProvider strings are ignored per Google docs.
	tmpRoot := t.TempDir()
	proj := filepath.Join(tmpRoot, "proj")
	if err := os.MkdirAll(filepath.Join(proj, ".gemini"), 0700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(proj, ".gemini", "settings.json")
	for _, raw := range []string{
		"null", "[]", `"gateway"`, "123", "   \n  ",
		"\xef\xbb\xbf{\"modelProvider\":\"gemini\"}",
		`{"adcAuth":true}`,
		`{"auth":{"type":"adc"}}`,
		`{"modelProvider":123}`,
	} {
		if err := os.WriteFile(settingsPath, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkAGYDirectConnection(proj, []string{"HOME=" + tmpRoot}); err == nil {
			t.Fatalf("checkAGYDirectConnection accepted disallowed settings %q", raw)
		}
	}
	// Unknown modelProvider string is ignored by agy and must NOT falsely block native sign-in.
	if err := os.WriteFile(settingsPath, []byte(`{"modelProvider":"ignored-custom-value"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkAGYDirectConnection(proj, []string{"HOME=" + tmpRoot}); err != nil {
		t.Fatalf("checkAGYDirectConnection rejected unknown modelProvider string: %v", err)
	}
	if err := os.Remove(settingsPath); err != nil {
		t.Fatal(err)
	}
	for _, authVar := range []string{"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1", "AGY_ACP_FORCE_FILE_STORAGE=1", "AGY_ADC_AUTH=true", "ANTIGRAVITY_CREDENTIAL_SCOPE=work"} {
		err := checkAGYDirectConnection(proj, []string{"HOME=" + tmpRoot, authVar})
		key, _, _ := strings.Cut(authVar, "=")
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("checkAGYDirectConnection accepted non-Keychain auth env %q: %v", authVar, err)
		}
	}

	// 2. When AGY is initialized FIRST in a workspace with an existing CODEX_HOME,
	// default `ah new` (Codex) and TUI switching from AGY -> Codex must both initialize
	// the existing CODEX_HOME environment rather than creating a blank isolated Profile
	// or relabeling the AGY Profile as Codex.
	h, root := profileFixture(t)
	t.Setenv("HOME", root)
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)

	existingCodex := filepath.Join(root, ".codex")
	if err := os.MkdirAll(existingCodex, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingCodex, "config.toml"), []byte("model = \"gpt-5\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", existingCodex)
	t.Setenv("CODEX_SQLITE_HOME", existingCodex)

	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeNativeClientFixture(filepath.Join(bin, agyClient), []byte("#!/bin/sh\necho '1.5.17'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	workProj := filepath.Join(root, "work")
	if err := os.MkdirAll(workProj, 0700); err != nil {
		t.Fatal(err)
	}

	// Initialize AGY FIRST (before any Codex Profile exists in profiles.json).
	agyProf, err := h.ensureAGYProfile()
	if err != nil {
		t.Fatalf("AGY-first ensureAGYProfile failed: %v", err)
	}
	agyBind, err := bindingOf(agyProf, agyClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SelectProfile(agyBind); err != nil {
		t.Fatal(err)
	}

	// TUI switch from AGY -> Codex when NO Codex Profile exists yet must create/bind Existing environment.
	m := newHarborModel(h)
	m.profiles, _ = h.Profiles()
	m.activeProfile = &agyBind
	m.draft = sessionDraft{Client: agyClient, Directory: workProj, Connection: "local", Profile: &agyBind}
	codexCap := clientCapability{Target: "codex", Command: "codex", Available: true}
	next, cmd, handled := activateClient(m, codexCap)
	if !handled || cmd == nil {
		t.Fatalf("activateClient(codex) did not run async profile resolution: handled=%v cmd=%v", handled, cmd != nil)
	}
	for cmd != nil {
		next, cmd = next.Update(cmd())
	}
	m = next.(harborModel)
	if m.notice != "" {
		t.Fatalf("activateClient(codex) failed: %s", m.notice)
	}
	if m.draft.Client != "codex" || m.draft.Profile == nil || m.draft.Profile.Client != "codex" || m.draft.Profile.ProfileID == agyBind.ProfileID {
		t.Fatalf("activateClient(codex) reused/relabeled AGY profile: got=%+v agy=%+v", m.draft.Profile, agyBind)
	}
	codexEnv, err := h.ResolveProfileClient(profileClientRequest{Binding: *m.draft.Profile})
	if err != nil {
		t.Fatalf("ResolveProfileClient failed for switched Codex profile: %v", err)
	}
	if codexEnv.Kind != profileExisting || codexEnv.Home != existingCodex {
		t.Fatalf("AGY-first Codex initialization lost existing CODEX_HOME: kind=%q home=%q want=%q", codexEnv.Kind, codexEnv.Home, existingCodex)
	}
	if _, err := h.Draft(m.draft); err != nil {
		t.Fatalf("Draft after AGY->Codex switch failed: %v", err)
	}

	// CLI default `ah new` (Codex, Profile==nil) on another AGY-first workspace also preserves existing CODEX_HOME.
	h2, root2 := profileFixture(t)
	t.Setenv("HOME", root2)
	existingCodex2 := filepath.Join(root2, ".codex")
	if err := os.MkdirAll(existingCodex2, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingCodex2, "config.toml"), []byte("model = \"gpt-5\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", existingCodex2)
	t.Setenv("CODEX_SQLITE_HOME", existingCodex2)
	workProj2 := filepath.Join(root2, "work2")
	if err := os.MkdirAll(workProj2, 0700); err != nil {
		t.Fatal(err)
	}
	agyProf2, err := h2.ensureAGYProfile()
	if err != nil {
		t.Fatalf("second AGY-first ensureAGYProfile failed: %v", err)
	}
	agyBind2, err := bindingOf(agyProf2, agyClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.SelectProfile(agyBind2); err != nil {
		t.Fatal(err)
	}
	codexSess, err := h2.Create(sessionDraft{Directory: workProj2, Connection: "local"})
	if err != nil {
		t.Fatalf("default Codex Create after AGY-first init failed: %v", err)
	}
	codexEnv2, err := h2.ResolveProfileClient(profileClientRequest{Binding: *codexSess.Profile})
	if err != nil {
		t.Fatalf("ResolveProfileClient failed for CLI Codex session: %v", err)
	}
	if codexEnv2.Kind != profileExisting || codexEnv2.Home != existingCodex2 {
		t.Fatalf("CLI default Codex Create skipped existing CODEX_HOME: kind=%q home=%q want=%q", codexEnv2.Kind, codexEnv2.Home, existingCodex2)
	}

	// 3. Profiles `d` key must be a no-op when cursor is on an AGY Profile.
	pm := newHarborModel(h)
	pm.screen = "profile-list"
	pm.profiles, _ = h.Profiles()
	for i, p := range pm.profiles {
		if _, bindErr := bindingOf(p, agyClient); bindErr == nil {
			pm.profileCursor = i
			break
		}
	}
	nextPM, cmdPM, _ := pm.profilePageInput(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if cmdPM != nil || nextPM.(harborModel).screen != "profile-list" {
		t.Fatalf("pressing d on AGY Profile opened Magpie default: screen=%q cmd=%v", nextPM.(harborModel).screen, cmdPM != nil)
	}

	// 4. Legacy non-Codex session (e.g. claude) with empty CODEX_HOME must still initialize Existing environment!
	h3, root3 := profileFixture(t)
	t.Setenv("HOME", root3)
	emptyCodex3 := filepath.Join(root3, ".codex")
	if err := os.MkdirAll(emptyCodex3, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", emptyCodex3)
	t.Setenv("CODEX_SQLITE_HOME", emptyCodex3)
	// Remove pre-seeded Default profile from profileFixture to simulate fresh first-run with a legacy claude session.
	stateRoot3, err := bridgeHome()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(stateRoot3, "profiles.json"))
	if err := withSessions(func(_ []session) ([]session, error) {
		return []session{{ID: "legacyclaude00000000000000000001", CLI: "claude", Mode: "local", WorkingDirectory: root3}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	initProf3, err := h3.EnsureProfiles()
	if err != nil {
		t.Fatalf("EnsureProfiles with legacy claude record failed: %v", err)
	}
	if initProf3.Kind != profileExisting {
		t.Fatalf("EnsureProfiles with legacy claude record created %q instead of %q", initProf3.Kind, profileExisting)
	}
}
