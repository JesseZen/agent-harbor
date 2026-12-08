package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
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

		warmFixtureExecutable(t, herdrPath, "pane", "get", "pane-agy-1")
		// Start capture with empty initial pane state, then emit the run's report (if any), then finalize.
		startCapture, finishCapture := candidateIdentityCaptureWithReader(sid, token, agyClient, startup, false, fixturePaneIdentity)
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

		startCapture, finishCapture := candidateIdentityCaptureWithReader(sid, token, agyClient, startup, false, fixturePaneIdentity)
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
	view := strings.Join(strings.Fields(cleanUI(m.View().Content)), " ")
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
	if strings.Contains(cleanUI(m.View().Content), "agy --conversation") {
		t.Fatalf("conflict review showed a command before any candidate was chosen:\n%s", cleanUI(m.View().Content))
	}
	m = m.chooseRecoveryCandidate(1)
	if !strings.Contains(strings.Join(strings.Fields(cleanUI(m.View().Content)), " "), "Command agy --conversation conv-other-2") {
		t.Fatalf("conflict review did not show chosen candidate command:\n%s", cleanUI(m.View().Content))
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

	// 2. Selecting AGY Profile is supported in Extensions v2 (bound to Antigravity scope)
	// while still never writing Codex config.toml into AGY's data directory.
	ctx := context.Background()
	agyScope := extensionScope{EnvKind: extEnvAGY, Binding: &agyBind}
	if _, err := h.InspectSkillsV2(ctx, agyScope); err != nil {
		t.Fatalf("InspectSkillsV2 rejected AGY scope: %v", err)
	}
	if _, err := h.InspectHooksV2(ctx, agyScope); err != nil {
		t.Fatalf("InspectHooksV2 rejected AGY scope: %v", err)
	}
	if _, err := h.InspectMCPV2(ctx, agyScope); err != nil {
		t.Fatalf("InspectMCPV2 rejected AGY scope: %v", err)
	}
	if _, err := h.InspectPluginsV2(ctx, agyScope); err != nil {
		t.Fatalf("InspectPluginsV2 rejected AGY scope: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".gemini", "antigravity-cli", "config.toml")); !os.IsNotExist(err) {
		t.Fatal("Extensions wrote Codex config.toml into AGY data directory")
	}

	// Extensions v2 UI: selecting AGY Profile binds cleanly to Antigravity scope
	// and enables all 5 categories, Discover, Add, Refresh, and Search.
	m := newHarborModel(h)
	m.activeProfile = &agyBind
	cmd := m.beginExtensionsInspect()
	if cmd == nil || m.ext.scope.EnvKind != extEnvAGY || m.ext.scope.Binding == nil || *m.ext.scope.Binding != agyBind {
		t.Fatalf("beginExtensionsInspect did not bind AGY scope: scope=%+v cmd=%v err=%q", m.ext.scope, cmd != nil, m.ext.err)
	}
	m.screen = "extensions"
	m.width, m.height = 100, 30
	extView := cleanUI(m.View().Content)
	for _, want := range []string{"Antigravity", "1 Skills", "2 Hooks", "3 MCP", "4 Plugins", "5 Instructions & Agents"} {
		if !strings.Contains(extView, want) {
			t.Fatalf("Extensions v2 view for AGY profile missing %q:\n%s", want, extView)
		}
	}
	if strings.Contains(extView, "available only for Codex Profiles") {
		t.Fatalf("Extensions v2 view still showed legacy Codex-only block:\n%s", extView)
	}
	// Verify `/` opens search and `d` opens Discover for AGY scope.
	next, _ := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !next.(harborModel).ext.searching {
		t.Fatal("Extensions `/` search did not activate for AGY profile")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if next.(harborModel).screen != "extensions-discover" {
		t.Fatalf("Extensions `d` did not open Discover for AGY profile: screen=%q", next.(harborModel).screen)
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
	formText := strings.Join(strings.Fields(cleanUI(m.View().Content)), " ")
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
	nextPM, cmdPM, _ := pm.profilePageInput(tea.KeyPressMsg{Code: 'd', Text: "d"})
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

func TestAGYSubagentAndWorkflowSuppressionVsRealSwitches(t *testing.T) {
	refOf := func(id string) herdrIdentity {
		return herdrIdentity{Source: "herdr:antigravity_cli", Agent: agyClient, Kind: "id", Value: id}
	}
	reportJSON := func(id string) string {
		return fmt.Sprintf(`{"result":{"pane":{"agent_session":{"source":"herdr:antigravity_cli","agent":"agy","kind":"id","value":%q}}}}`, id)
	}

	setupHarness := func(t *testing.T, sid, token string, initialConv *conversationEvidence, initialRecovery string) (stateDir, reportFile, pollsFile string, writeSnap func(convID string, seen ...string), readSess func() session, start func(), finish func() error) {
		t.Helper()
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		stateDir = filepath.Join(root, "bridge")
		if err := os.MkdirAll(stateDir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateDir)

		sockDir, err := os.MkdirTemp("/tmp", "ah-agy-sub-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
		sockPath := filepath.Join(sockDir, "h.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		herdrPath := filepath.Join(root, "herdr")
		reportFile = filepath.Join(root, "report.json")
		pollsFile = filepath.Join(root, "polls.log")
		script := fmt.Sprintf(`#!/bin/sh
if [ -f %q ]; then
  data=$(cat %q 2>/dev/null || true)
  if [ -n "$data" ]; then
    printf '%%s\n' "$data"
    printf '%%s\n' "$data" >> %q
    exit 0
  fi
fi
echo '{"result":{"pane":{}}}'
printf 'empty\n' >> %q
`, reportFile, reportFile, pollsFile, pollsFile)
		if err := os.WriteFile(herdrPath, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HERDR_BIN_PATH", herdrPath)
		t.Setenv("HERDR_PANE_ID", "pane-agy-sub")
		t.Setenv("HERDR_SOCKET_PATH", sockPath)
		t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
		t.Setenv("HERDR_PLUGIN_ENTRYPOINT_ID", "session")

		var startup *conversationEvidence
		if initialConv != nil {
			cp := *initialConv
			startup = &cp
		}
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
				Conversation:     initialConv,
			}}, nil
		}); err != nil {
			t.Fatal(err)
		}

		writeSnap = func(convID string, seen ...string) {
			t.Helper()
			if len(seen) == 0 && convID != "" {
				seen = []string{convID}
			}
			snap := agyStatusSnapshot{
				SchemaVersion:       agyStatusSnapshotSchemaVersion,
				WorkspaceID:         "local",
				SessionID:           sid,
				RunToken:            token,
				UpdatedAt:           time.Now().UTC(),
				ConversationID:      convID,
				SeenConversationIDs: seen,
			}
			if err := writeAGYStatusSnapshot(stateDir, snap); err != nil {
				t.Fatal(err)
			}
		}
		readSess = func() session {
			t.Helper()
			cur, err := getSession(sid)
			if err != nil {
				t.Fatal(err)
			}
			return cur
		}
		start, finish = candidateIdentityCaptureWithReader(sid, token, agyClient, startup, false, fixturePaneIdentity)
		return
	}

	waitPolls := func(t *testing.T, pollsFile string, minLines int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if data, err := os.ReadFile(pollsFile); err == nil && strings.Count(string(data), "\n") >= minLines {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d polls in %s", minLines, pollsFile)
	}

	// 1. In-process subagent & workflow reports (A -> subagent B -> workflow C -> A -> exit)
	// must NOT mark conflict when foreground statusLine stays exclusively on A.
	t.Run("subagent_and_workflow_suppressed_without_conflict", func(t *testing.T) {
		const sid = "11111111111111111111111111111111"
		const token = "run-agy-sub-ok"
		savedRef := refOf("conv-main-a")
		stateDir, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, &conversationEvidence{Status: "observed", Reference: savedRef}, "ready",
		)
		writeSnap("conv-main-a", "conv-main-a")
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-main-a")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		waitPolls(t, pollsFile, 1)
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if cur := readSess(); cur.Recovery == "ready" && cur.Conversation != nil && cur.Conversation.Status == "observed" {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}

		sessionsPath := workspaceStatePath(stateDir)
		infoBefore, err := os.Stat(sessionsPath)
		if err != nil {
			t.Fatal(err)
		}

		// Subagent B reports PreInvocation while statusLine remains on conv-main-a.
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-subagent-b")), 0600); err != nil {
			t.Fatal(err)
		}
		waitPolls(t, pollsFile, 2)
		duringB := readSess()
		if duringB.Conversation == nil || duringB.Conversation.Status != "observed" || duringB.Conversation.Reference != savedRef || duringB.Recovery != "ready" || duringB.IdentityWarning != "" {
			t.Fatalf("subagent B falsely flagged conflict: conv=%+v recovery=%q warn=%q", duringB.Conversation, duringB.Recovery, duringB.IdentityWarning)
		}
		infoDuringB, err := os.Stat(sessionsPath)
		if err != nil {
			t.Fatal(err)
		}
		if !infoBefore.ModTime().Equal(infoDuringB.ModTime()) {
			t.Fatalf("suppressed subagent B rewrote unchanged SQLite state (%v -> %v)", infoBefore.ModTime(), infoDuringB.ModTime())
		}

		// Workflow C reports PreInvocation while statusLine still remains on conv-main-a.
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-workflow-c")), 0600); err != nil {
			t.Fatal(err)
		}
		waitPolls(t, pollsFile, 2)
		duringC := readSess()
		if duringC.Conversation == nil || duringC.Conversation.Status != "observed" || duringC.Conversation.Reference != savedRef || duringC.Recovery != "ready" {
			t.Fatalf("workflow C falsely flagged conflict: conv=%+v recovery=%q", duringC.Conversation, duringC.Recovery)
		}

		// Exit mid-workflow (Herdr clears agent_session) still preserves ready recovery for main A.
		_ = os.Remove(reportFile)
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		afterExit := readSess()
		if afterExit.Conversation == nil || afterExit.Conversation.Status != "observed" || afterExit.Conversation.Reference != savedRef || afterExit.Recovery != "ready" || afterExit.IdentityWarning != "" {
			t.Fatalf("mid-subagent/workflow exit degraded main A: conv=%+v recovery=%q warn=%q", afterExit.Conversation, afterExit.Recovery, afterExit.IdentityWarning)
		}
	})

	// 2. Real TUI switch where PreInvocation(B) beats debounced statusLine(B), then user switches back to A and exits:
	// delayed statusLine(B) arrival must promote B into a sticky conflict!
	t.Run("debounced_statusline_after_preinvocation_promotes_conflict", func(t *testing.T) {
		const sid = "22222222222222222222222222222222"
		const token = "run-agy-debounce-race"
		savedRef := refOf("conv-main-a")
		otherRef := refOf("conv-switched-b")
		_, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, &conversationEvidence{Status: "observed", Reference: savedRef}, "ready",
		)
		writeSnap("conv-main-a", "conv-main-a")
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-main-a")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		waitPolls(t, pollsFile, 1)

		// PreInvocation(B) arrives BEFORE statusLine updates from A to B.
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-switched-b")), 0600); err != nil {
			t.Fatal(err)
		}
		waitPolls(t, pollsFile, 2)

		// Pane already clears (or returns to A) as debounced statusLine records B then A (Seen=[A, B], Current=A).
		_ = os.Remove(reportFile)
		writeSnap("conv-main-a", "conv-main-a", "conv-switched-b")
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		got := readSess()
		if got.Conversation == nil || got.Conversation.Status != "conflict" || got.Conversation.Reference != savedRef || got.Recovery != "needs_review" {
			t.Fatalf("delayed statusLine confirmation failed to promote conflict: conv=%+v recovery=%q warn=%q", got.Conversation, got.Recovery, got.IdentityWarning)
		}
		if got.Conversation.ObservedReference == nil || *got.Conversation.ObservedReference != otherRef {
			t.Fatalf("promoted conflict ObservedReference = %+v, want %+v", got.Conversation.ObservedReference, otherRef)
		}
	})

	// 3. Initial bind (Conversation == nil): waits when snapshot is missing, ignores child B when snapshot=A,
	// and binds A cleanly once PreInvocation(A) and statusLine(A) agree (even on fast exit after buffered A).
	t.Run("initial_bind_waits_for_statusline_and_ignores_child", func(t *testing.T) {
		const sid = "33333333333333333333333333333333"
		const token = "run-agy-init-bind"
		mainRef := refOf("conv-init-a")
		_, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, nil, "needs_id",
		)
		// Report A while snapshot is still missing -> must hold pending without binding unverified ID.
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-init-a")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cur := readSess(); strings.Contains(cur.IdentityWarning, "Waiting for foreground Antigravity statusLine") {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		unconfirmed := readSess()
		if unconfirmed.Conversation != nil || unconfirmed.Recovery == "ready" || !strings.Contains(unconfirmed.IdentityWarning, "Waiting for foreground Antigravity statusLine") {
			t.Fatalf("initial bind accepted ID without foreground statusLine snapshot: %+v", unconfirmed)
		}

		// If statusLine(A) arrives while pane already moved to child B (A never reports a second time!),
		// seenHookAGYRefs must still confirm and bind A while ignoring child B!
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-child-b")), 0600); err != nil {
			t.Fatal(err)
		}
		writeSnap("conv-init-a", "conv-init-a")
		deadline = time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cur := readSess(); cur.Conversation != nil && cur.Conversation.Status == "observed" && cur.Recovery == "ready" {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		_ = os.Remove(reportFile)
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		bound := readSess()
		if bound.Conversation == nil || bound.Conversation.Reference != mainRef || bound.Conversation.Status != "observed" || bound.Recovery != "ready" {
			t.Fatalf("initial bind lost single hook A when pane moved to child B: conv=%+v recovery=%q warn=%q", bound.Conversation, bound.Recovery, bound.IdentityWarning)
		}
	})

	t.Run("promoted_conflict_b_not_clobbered_by_subagent_c", func(t *testing.T) {
		const sid = "35353535353535353535353535353535"
		const token = "run-agy-promote-no-clobber"
		savedRef := refOf("conv-main-a")
		switchedRef := refOf("conv-switched-b")
		_, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, &conversationEvidence{Status: "observed", Reference: savedRef}, "ready",
		)
		writeSnap("conv-main-a", "conv-main-a")
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-main-a")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		waitPolls(t, pollsFile, 2)

		// PreInvocation(B) arrives first while statusLine still says [A] (buffered in ignoredAGYRefs).
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-switched-b")), 0600); err != nil {
			t.Fatal(err)
		}
		waitPolls(t, pollsFile, 2)

		// Next: statusLine confirms Seen=[A, B], Current=A, while pane simultaneously reports subagent C!
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-subagent-c")), 0600); err != nil {
			t.Fatal(err)
		}
		writeSnap("conv-main-a", "conv-main-a", "conv-switched-b")
		waitPolls(t, pollsFile, 2)

		_ = os.Remove(reportFile)
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		got := readSess()
		if got.Conversation == nil || got.Conversation.Status != "conflict" || got.Conversation.Reference != savedRef || got.Recovery != "needs_review" {
			t.Fatalf("expected conflict on A vs B: conv=%+v recovery=%q", got.Conversation, got.Recovery)
		}
		if got.Conversation.ObservedReference == nil || *got.Conversation.ObservedReference != switchedRef {
			t.Fatalf("subagent C clobbered promoted conflict ObservedReference: got %+v, want %+v", got.Conversation.ObservedReference, switchedRef)
		}
	})

	t.Run("long_idle_pause_with_residual_subagent_in_pane_stays_clean", func(t *testing.T) {
		const sid = "36363636363636363636363636363636"
		const token = "run-agy-long-idle"
		savedRef := refOf("conv-main-a")
		stateDir, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, &conversationEvidence{Status: "observed", Reference: savedRef}, "ready",
		)
		writeSnap("conv-main-a", "conv-main-a")
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-main-a")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		waitPolls(t, pollsFile, 2)

		// User cancels subagent B (pane still holds B) and leaves terminal idle for 1 hour:
		// older UpdatedAt on the same live run's snapshot must NOT falsely flip B into conflict!
		idleSnap := agyStatusSnapshot{
			SchemaVersion:       agyStatusSnapshotSchemaVersion,
			WorkspaceID:         "local",
			SessionID:           sid,
			RunToken:            token,
			UpdatedAt:           time.Now().UTC().Add(-time.Hour),
			ConversationID:      "conv-main-a",
			SeenConversationIDs: []string{"conv-main-a"},
			AgentState:          "idle",
		}
		if err := writeAGYStatusSnapshot(stateDir, idleSnap); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-interrupted-subagent-b")), 0600); err != nil {
			t.Fatal(err)
		}
		waitPolls(t, pollsFile, 2)
		duringIdle := readSess()
		if duringIdle.Conversation == nil || duringIdle.Conversation.Status != "observed" || duringIdle.Conversation.Reference != savedRef || duringIdle.Recovery != "ready" {
			t.Fatalf("long idle pause falsely flipped residual subagent B into conflict: conv=%+v recovery=%q", duringIdle.Conversation, duringIdle.Recovery)
		}

		_ = os.Remove(reportFile)
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		afterExit := readSess()
		if afterExit.Conversation == nil || afterExit.Conversation.Status != "observed" || afterExit.Conversation.Reference != savedRef || afterExit.Recovery != "ready" {
			t.Fatalf("exit after long idle pause degraded main A: conv=%+v recovery=%q", afterExit.Conversation, afterExit.Recovery)
		}
	})

	t.Run("missing_snapshot_after_conflict_does_not_clobber_with_subagent_c", func(t *testing.T) {
		const sid = "38383838383838383838383838383838"
		const token = "run-agy-missing-snap-conflict"
		savedRef := refOf("conv-main-a")
		conflictB := refOf("conv-conflict-b")
		stateDir, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, &conversationEvidence{Status: "observed", Reference: savedRef}, "ready",
		)
		writeSnap("conv-conflict-b", "conv-main-a", "conv-conflict-b")
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-conflict-b")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		waitPolls(t, pollsFile, 2)

		// Snapshot disappears/fails to read while subagent C reports: must preserve conflictB!
		snapPath, err := agyStatusSnapshotPath(stateDir, "local", sid, token)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(snapPath)
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-subagent-c")), 0600); err != nil {
			t.Fatal(err)
		}
		waitPolls(t, pollsFile, 2)
		_ = os.Remove(reportFile)
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		got := readSess()
		if got.Conversation == nil || got.Conversation.Status != "conflict" || got.Conversation.ObservedReference == nil || *got.Conversation.ObservedReference != conflictB {
			t.Fatalf("missing snapshot allowed subagent C to clobber conflictB: conv=%+v", got.Conversation)
		}
	})

	t.Run("duplicate_active_agy_conversation_stays_blocked_across_ticks", func(t *testing.T) {
		const sid = "39393939393939393939393939393939"
		const token = "run-agy-dup-active"
		dupRef := refOf("conv-dup-active")
		_, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, nil, "needs_id",
		)
		sleeper := exec.Command("/bin/sleep", "30")
		sleeper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := sleeper.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = syscall.Kill(-sleeper.Process.Pid, syscall.SIGKILL)
			_ = sleeper.Wait()
		})
		if err := withSessions(func(all []session) ([]session, error) {
			return append(all, session{
				ID:           "99999999999999999999999999999999",
				Version:      3,
				CLI:          agyClient,
				Mode:         "local",
				Started:      true,
				RunToken:     "other-active-run",
				ProcessGroup: sleeper.Process.Pid,
				Conversation: &conversationEvidence{Reference: dupRef, Status: "observed"},
			}), nil
		}); err != nil {
			t.Fatal(err)
		}
		writeSnap("conv-dup-active", "conv-dup-active")
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-dup-active")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		// Wait for at least 3 ticks to verify tick 2+ does NOT upgrade initial_unverified -> observed/ready!
		waitPolls(t, pollsFile, 3)
		during := readSess()
		if during.Conversation == nil || during.Conversation.Status != "initial_unverified" || during.Recovery == "ready" {
			t.Fatalf("duplicate active conversation upgraded to ready across ticks: conv=%+v recovery=%q", during.Conversation, during.Recovery)
		}
		_ = os.Remove(reportFile)
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		after := readSess()
		if after.Recovery == "ready" {
			t.Fatalf("duplicate active conversation became ready on exit: conv=%+v recovery=%q", after.Conversation, after.Recovery)
		}
	})

	t.Run("initial_bind_buffered_fast_exit_confirms_after_statusline", func(t *testing.T) {
		const sid = "34343434343434343434343434343434"
		const token = "run-agy-init-fast-exit"
		mainRef := refOf("conv-fast-a")
		_, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, nil, "needs_id",
		)
		_ = os.Remove(pollsFile)
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-fast-a")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cur := readSess(); strings.Contains(cur.IdentityWarning, "Waiting for foreground Antigravity statusLine") {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		// Write statusLine(A) BEFORE clearing reportFile so any intervening tick sees statusLine(A) too,
		// then clear reportFile and run finish() to verify fast-exit buffered confirmation.
		writeSnap("conv-fast-a", "conv-fast-a")
		_ = os.Remove(reportFile)
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		bound := readSess()
		if bound.Conversation == nil || bound.Conversation.Reference != mainRef || bound.Conversation.Status != "observed" || bound.Recovery != "ready" {
			t.Fatalf("buffered fast-exit initial bind failed: conv=%+v recovery=%q warn=%q", bound.Conversation, bound.Recovery, bound.IdentityWarning)
		}
	})

	// 4. StatusLine-only switch at exit (user viewed/opened B without prompting in B, then exited):
	// keeps Reference=A without fabricating Conflict, but gates Recovery="needs_review".
	t.Run("statusline_only_switch_at_exit_gates_recovery_review", func(t *testing.T) {
		const sid = "44444444444444444444444444444444"
		const token = "run-agy-sl-only"
		savedRef := refOf("conv-main-a")
		_, reportFile, pollsFile, writeSnap, readSess, start, finish := setupHarness(
			t, sid, token, &conversationEvidence{Status: "observed", Reference: savedRef}, "ready",
		)
		writeSnap("conv-main-a", "conv-main-a")
		if err := os.WriteFile(reportFile, []byte(reportJSON("conv-main-a")), 0600); err != nil {
			t.Fatal(err)
		}
		start()
		waitPolls(t, pollsFile, 2)

		// User switches TUI screen to B without running a prompt in B, then exits.
		_ = os.Remove(reportFile)
		writeSnap("conv-unprompted-b", "conv-main-a", "conv-unprompted-b")
		if err := finish(); err != nil {
			t.Fatal(err)
		}
		got := readSess()
		if got.Conversation == nil || got.Conversation.Reference != savedRef || got.Conversation.Status == "conflict" {
			t.Fatalf("statusLine-only switch altered Reference or fabricated conflict: %+v", got.Conversation)
		}
		if got.Recovery != "needs_review" || !strings.Contains(got.IdentityWarning, "statusLine conversation") {
			t.Fatalf("statusLine-only switch at exit did not gate recovery review: recovery=%q warn=%q", got.Recovery, got.IdentityWarning)
		}
	})
}

func TestAGYSubagentRuntimeBadgeAndPreviewStability(t *testing.T) {
	t.Parallel()
	const (
		sid   = "55555555555555555555555555555555"
		token = "run-agy-preview-stable"
		sock  = "/tmp/fake-agy-preview.sock"
		inst  = "1:2"
		pane  = "w1:p2"
		tab   = "w1:t2"
		term  = "term-1"
		ws    = "w1"
	)
	mainRef := herdrIdentity{Source: "herdr:antigravity_cli", Agent: agyClient, Kind: "id", Value: "conv-main-a"}
	subRef := herdrIdentity{Source: "herdr:antigravity_cli", Agent: agyClient, Kind: "id", Value: "conv-sub-b"}
	snapMain := &agyStatusSnapshot{
		SchemaVersion:       agyStatusSnapshotSchemaVersion,
		WorkspaceID:         "local",
		SessionID:           sid,
		RunToken:            token,
		UpdatedAt:           time.Now().UTC(),
		ConversationID:      "conv-main-a",
		SeenConversationIDs: []string{"conv-main-a"},
	}

	baseSession := session{
		ID:                  sid,
		Version:             3,
		CLI:                 agyClient,
		Mode:                "local",
		Started:             true,
		RunToken:            token,
		ProcessGroup:        4242,
		HerdrSocket:         sock,
		HerdrSocketIdentity: inst,
		HerdrPane:           pane,
		HerdrTab:            tab,
		Recovery:            "ready",
		Conversation: &conversationEvidence{
			Reference:      mainRef,
			Provenance:     "herdr-pane-observation",
			Pane:           pane,
			SocketIdentity: inst,
			RunToken:       token,
			Status:         "observed",
		},
	}

	viewMain := sessionView{
		session:   baseSession,
		Running:   true,
		Status:    "Working",
		AGYStatus: snapMain,
		Runtime: runtimeObservation{
			Presence:   "observed",
			Activity:   "working",
			Instance:   inst,
			Workspace:  ws,
			Terminal:   term,
			Associated: true,
			Reference:  &mainRef,
		},
	}
	viewDuringSubagent := sessionView{
		session:   baseSession,
		Running:   true,
		Status:    "Working",
		AGYStatus: snapMain,
		Runtime: runtimeObservation{
			Presence:    "observed",
			Activity:    "working",
			Instance:    inst,
			Workspace:   ws,
			Terminal:    term,
			Associated:  false,
			RunVerified: true,
			Reference:   &subRef,
		},
	}

	if warn := conversationAssociationWarningWithAGYStatus(viewDuringSubagent.session, &subRef, snapMain); warn != "" {
		t.Fatalf("unexpected association warning during suppressed subagent: %q", warn)
	}
	if badge, _ := sessionStatusBadge(viewDuringSubagent); badge != "" {
		t.Fatalf("unexpected badge %q during suppressed subagent", badge)
	}
	tMain, reasonMain := targetForPreview(viewMain)
	tSub, reasonSub := targetForPreview(viewDuringSubagent)
	if reasonMain != "" || reasonSub != "" || tMain != tSub {
		t.Fatalf("previewTarget changed across A -> subagent B: main=(%+v,%q) sub=(%+v,%q)", tMain, reasonMain, tSub, reasonSub)
	}
	if !sameRuntimeTargetForView(viewDuringSubagent, viewMain.Runtime, viewDuringSubagent.Runtime) {
		t.Fatal("sameRuntimeTargetForView rejected Stop/Rename approval across A -> suppressed subagent B")
	}

	// Without foreground confirmation (or if SeenConversationIDs contains subRef), must still surface Conflict!
	snapSwitched := &agyStatusSnapshot{
		SchemaVersion:       agyStatusSnapshotSchemaVersion,
		WorkspaceID:         "local",
		SessionID:           sid,
		RunToken:            token,
		UpdatedAt:           time.Now().UTC(),
		ConversationID:      "conv-main-a",
		SeenConversationIDs: []string{"conv-main-a", "conv-sub-b"},
	}
	viewRealSwitch := viewDuringSubagent
	viewRealSwitch.AGYStatus = snapSwitched
	if warn := conversationAssociationWarningWithAGYStatus(viewRealSwitch.session, &subRef, snapSwitched); warn == "" {
		t.Fatal("expected association warning when SeenConversationIDs includes B")
	}
	if badge, _ := sessionStatusBadge(viewRealSwitch); badge != "Conflict" {
		t.Fatalf("expected Conflict badge when SeenConversationIDs includes B, got %q", badge)
	}
	tSwitched, _ := targetForPreview(viewRealSwitch)
	if tSwitched == tMain {
		t.Fatalf("previewTarget unexpectedly normalized a real foreground switch: %+v", tSwitched)
	}
	if sameRuntimeTargetForView(viewRealSwitch, viewMain.Runtime, viewRealSwitch.Runtime) {
		t.Fatal("sameRuntimeTargetForView unexpectedly accepted real foreground switch")
	}
}
