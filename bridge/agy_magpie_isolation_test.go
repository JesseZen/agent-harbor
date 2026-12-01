package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAGYMagpieEnvironmentScrubsGoogleAndAntigravityVars(t *testing.T) {
	_, root := profileFixture(t)
	t.Setenv("GEMINI_API_KEY", "synthetic-gemini-key")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "https://gateway.example.invalid")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(root, "adc.json"))
	t.Setenv("AGY_LLM_GATEWAY_URL", "https://gateway.example.invalid")
	t.Setenv("AGY_LLM_GATEWAY_PROXY_URL", "https://proxy.example.invalid")
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", filepath.Join(root, "agy-cfg"))
	t.Setenv("MAGPIE_ANTIGRAVITY_ISOLATION", "0")

	env := magpieBaseEnvironment()
	for _, key := range []string{
		"GEMINI_API_KEY",
		"GOOGLE_GEMINI_BASE_URL",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"AGY_LLM_GATEWAY_URL",
		"AGY_LLM_GATEWAY_PROXY_URL",
		"ANTIGRAVITY_CLI_CONFIG_DIR",
		"MAGPIE_ANTIGRAVITY_ISOLATION",
	} {
		if environmentValue(env, key) != "" {
			t.Fatalf("magpieBaseEnvironment retained %s", key)
		}
	}
}

func TestAGYBlockedProviderAndCatalogFiltering(t *testing.T) {
	for _, id := range []string{
		"antigravity/gemini-3.8-flash",
		"antigravity-2/gemini-3.8-flash",
		"agy-cli/gemini-3.8-flash",
		"agy-cli-2/gemini-3.8-flash",
		"antigravity-plugin/gemini-3.8-flash",
		"@magpie-community/opencode-agy-cli-auth",
		"@magpie-community/opencode-antigravity-auth",
	} {
		if !isBlockedAntigravityModelID(id) {
			t.Fatalf("expected %q to be blocked", id)
		}
	}
	for _, safe := range []string{"openai/gpt-5", "anthropic/claude-sonnet", "group/fast", "safe-api/gemini-3.8-flash"} {
		if isBlockedAntigravityModelID(safe) {
			t.Fatalf("safe model %q was unexpectedly blocked", safe)
		}
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hello" {
			_, _ = w.Write([]byte(`{"name":"magpie","version":"0.1.4786-harbor-dev"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"id":"antigravity/gemini-3.8-flash","owned_by":"antigravity"},
			{"id":"antigravity-2/gemini-3.8-flash","owned_by":"antigravity-2"},
			{"id":"agy-cli/gemini-3.8-flash","owned_by":"agy-cli"},
			{"id":"antigravity-plugin/gemini-3.8-flash","owned_by":"antigravity-plugin"},
			{"id":"alias/model","owned_by":"agy-cli"},
			{"id":"safe-api/model-a","owned_by":"safe-api"},
			{"id":"group/mixed","owned_by":"group"}
		]}`))
	}))
	defer server.Close()

	models, err := fetchCatalog(server.URL)
	if err != nil {
		t.Fatalf("fetchCatalog failed: %v", err)
	}
	if len(models) != 2 || models[0].ID != "safe-api/model-a" || models[1].ID != "group/mixed" {
		t.Fatalf("blocked Antigravity models were not filtered from catalog: %+v", models)
	}
	for _, blocked := range []string{"antigravity/gemini-3.8-flash", "agy-cli/gemini-3.8-flash", "antigravity-plugin/gemini-3.8-flash"} {
		if err := checkMagpieModel(server.URL, blocked); err == nil {
			t.Fatalf("checkMagpieModel accepted blocked route %q", blocked)
		}
	}
	if err := checkMagpieModel(server.URL, "safe-api/model-a"); err != nil {
		t.Fatalf("checkMagpieModel rejected safe model: %v", err)
	}
}

func TestAGYLegacyManagedMagpieRefusalAndExternalDisclosure(t *testing.T) {
	h, root := profileFixture(t)
	prof := mustProfile(t, h, "Default")
	codexBinding, err := bindingOf(prof, "codex")
	if err != nil {
		t.Fatal(err)
	}

	var isolated atomic.Bool
	managedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hello" {
			if isolated.Load() {
				_, _ = w.Write([]byte(`{"name":"magpie","version":"0.1.4786-harbor-dev","codex_caller_only":true,"codex_profile_isolation":true,"antigravity_isolation":true}`))
			} else {
				_, _ = w.Write([]byte(`{"name":"magpie","version":"0.1.4786-harbor-dev","codex_caller_only":true,"codex_profile_isolation":true}`))
			}
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"safe-api/model-a","owned_by":"safe-api"}]}`))
	}))
	defer managedSrv.Close()

	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hello" {
			_, _ = w.Write([]byte(`{"name":"magpie","version":"0.1.4786"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"group/external","owned_by":"group"}]}`))
	}))
	defer extSrv.Close()

	// Register one legacy managed instance and one external user-managed instance.
	managedInst := magpieInstance{ID: "managed-legacy", Name: "Harbor managed", Kind: "managed", Address: managedSrv.URL, ConfigDir: filepath.Join(root, "magpie", "data")}
	externalInst := magpieInstance{ID: "external-user", Name: "User external", Kind: "external", Address: extSrv.URL}
	if err := withMagpieRegistry(func(reg *magpieRegistry) error {
		reg.Default = managedInst.ID
		reg.Instances = []magpieInstance{managedInst, externalInst}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Legacy managed instance lacking antigravity_isolation must refuse catalog, session checks, and management.
	if err := requireManagedAntigravityIsolation(managedSrv.URL); err == nil || !strings.Contains(err.Error(), "ah magpie stop && ah magpie start") {
		t.Fatalf("legacy managed gateway did not return explicit restart guidance: %v", err)
	}
	if _, err := h.Catalog("managed-legacy"); err == nil || !strings.Contains(err.Error(), "ah magpie stop && ah magpie start") {
		t.Fatalf("Catalog accepted legacy managed Magpie: %v", err)
	}
	// `ah models --url <managed-addr>` (including / and /v1 suffixes) must also refuse a legacy managed gateway.
	for _, urlVariant := range []string{managedSrv.URL, managedSrv.URL + "/", managedSrv.URL + "/v1", managedSrv.URL + "/v1/"} {
		if _, err := h.Catalog(urlVariant); err == nil || !strings.Contains(err.Error(), "ah magpie stop && ah magpie start") {
			t.Fatalf("Catalog(%q) bypassed legacy managed Magpie isolation guard: %v", urlVariant, err)
		}
	}
	// External caller-only gateway lacking antigravity_isolation must be refused for joined Codex (start/recovery/catalog).
	callerNoIsoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hello" {
			_, _ = w.Write([]byte(`{"name":"magpie","codex_caller_only":true,"codex_profile_isolation":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"antigravity/gemini-3.8-flash"}]}`))
	}))
	defer callerNoIsoSrv.Close()
	if err := requireCallerOnlyGateway(callerNoIsoSrv.URL); err == nil || !strings.Contains(err.Error(), "Antigravity isolation") {
		t.Fatalf("requireCallerOnlyGateway accepted unisolated caller-only gateway: %v", err)
	}
	obsConv := &conversationEvidence{
		Status:         "observed",
		Provenance:     "herdr-pane-observation",
		ObservedAt:     time.Now().UTC(),
		Pane:           "pane-1",
		SocketIdentity: "sock-1",
		RunToken:       "run-1",
		Reference: herdrIdentity{
			Source: "herdr:codex",
			Agent:  "codex",
			Kind:   "id",
			Value:  "019a0000-0000-7000-8000-000000000001",
		},
	}
	joinedSess := session{
		Version:          3,
		ID:               "fedcba9876543210fedcba9876543210",
		CLI:              "codex",
		Mode:             "magpie",
		CodexConnection:  "caller",
		WorkingDirectory: root,
		Profile:          &codexBinding,
		InstanceID:       "external-user",
		MagpieURL:        callerNoIsoSrv.URL,
		MagpieModel:      "@codex-default",
		Conversation:     obsConv,
	}
	if err := checkSessionBase(joinedSess, newConversation, "", false, ""); err == nil || !strings.Contains(err.Error(), "Antigravity isolation") {
		t.Fatalf("checkSessionBase(new) allowed joined Codex on unisolated external Magpie: %v", err)
	}
	if err := checkSessionBase(joinedSess, resumeConversation, "reviewed", false, ""); err == nil || !strings.Contains(err.Error(), "Antigravity isolation") {
		t.Fatalf("checkSessionBase(resume) allowed joined Codex on unisolated external Magpie: %v", err)
	}
	decision := planManagement(managedInst, gatewayProbe{State: gatewayVerified, Address: managedSrv.URL, ConfigDir: managedInst.ConfigDir}, "")
	if decision.Allowed || !strings.Contains(decision.Reason, "ah magpie stop && ah magpie start") {
		t.Fatalf("planManagement accepted legacy managed Magpie: %+v", decision)
	}
	s := session{
		Version:          3,
		ID:               "0123456789abcdef0123456789abcdef",
		CLI:              "codex",
		Mode:             "magpie",
		WorkingDirectory: root,
		Profile:          &codexBinding,
		InstanceID:       "managed-legacy",
		MagpieURL:        managedSrv.URL,
		MagpieModel:      "safe-api/model-a",
		Conversation:     obsConv,
	}
	if err := checkSessionBase(s, newConversation, "", false, ""); err == nil || !strings.Contains(err.Error(), "ah magpie stop && ah magpie start") {
		t.Fatalf("checkSessionBase(new) accepted legacy managed Magpie: %v", err)
	}
	if err := checkSessionBase(s, resumeConversation, "reviewed", false, ""); err == nil || !strings.Contains(err.Error(), "ah magpie stop && ah magpie start") {
		t.Fatalf("checkSessionBase(resume) accepted legacy managed Magpie: %v", err)
	}

	// Once restarted with antigravity_isolation: true, managed catalog succeeds.
	isolated.Store(true)
	models, err := h.Catalog("managed-legacy")
	foundSafe := false
	for _, model := range models {
		if model.ID == "safe-api/model-a" {
			foundSafe = true
		}
	}
	if err != nil || !foundSafe {
		t.Fatalf("isolated managed Magpie catalog failed: models=%+v err=%v", models, err)
	}

	// External instance allows catalog (filtering direct AGY models) and discloses unverified group/* members.
	extModels, err := h.Catalog("external-user")
	if err != nil || len(extModels) != 1 || extModels[0].ID != "group/external" {
		t.Fatalf("external Magpie catalog failed: models=%+v err=%v", extModels, err)
	}
	reports, err := h.InstanceReports()
	if err != nil {
		t.Fatalf("InstanceReports failed: %v", err)
	}
	foundDisclosure := false
	for _, r := range reports {
		if r.ID == "external-user" {
			for _, w := range r.Warnings {
				if strings.Contains(w, "routing group") && strings.Contains(w, "Antigravity") {
					foundDisclosure = true
				}
			}
		}
	}
	if !foundDisclosure {
		t.Fatalf("external Magpie report did not disclose unverified group/* members: %+v", reports)
	}
}

func TestAGYExternalMagpieCodexCatalogFiltersDirectModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/codex/models" {
			http.NotFound(w, r)
			return
		}
		format := ""
		if r.URL.Query().Get("responses_format") == "lite" {
			format = `"magpie_responses_format":"lite",`
		}
		_, _ = w.Write([]byte(`{` + format + `"models":[
			{"slug":"antigravity/gemini-3.8-flash","owned_by":"antigravity","use_responses_lite":true,"supported_reasoning_levels":[{"effort":"high"}]},
			{"slug":"antigravity-2/gemini-3.8-flash","owned_by":"antigravity-2"},
			{"slug":"agy-cli/gemini-3.8-flash","owned_by":"agy-cli"},
			{"slug":"antigravity-plugin/gemini-3.8-flash","owned_by":"antigravity-plugin"},
			{"slug":"alias/model","owned_by":"agy-cli"},
			{"slug":"safe-api/model-a","owned_by":"safe-api","use_responses_lite":true,"supported_reasoning_levels":[{"effort":"high"}]}
		]}`))
	}))
	defer server.Close()

	dir := t.TempDir()
	path, err := magpieCodexCatalog(server.URL, dir, "safe-api/model-a", "high", "")
	if err != nil {
		t.Fatalf("magpieCodexCatalog failed for safe model: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var written struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &written); err != nil {
		t.Fatal(err)
	}
	if len(written.Models) != 1 || written.Models[0].Slug != "safe-api/model-a" {
		t.Fatalf("private Codex catalog leaked Antigravity models: %s", string(raw))
	}

	// Lite variant must also filter Antigravity models while keeping safe-api/model-a.
	litePath, err := magpieCodexCatalog(server.URL, dir, "safe-api/model-a", "high", "safe-api/model-a")
	if err != nil {
		t.Fatalf("magpieCodexCatalog lite failed for safe model: %v", err)
	}
	liteRaw, err := os.ReadFile(litePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(liteRaw), "antigravity") || strings.Contains(string(liteRaw), "agy-cli") || strings.Contains(string(liteRaw), "alias/model") {
		t.Fatalf("lite Codex catalog leaked Antigravity models: %s", string(liteRaw))
	}

	// Attempting to launch with a blocked Antigravity model must be refused.
	for _, blocked := range []string{"antigravity/gemini-3.8-flash", "agy-cli/gemini-3.8-flash", "antigravity-plugin/gemini-3.8-flash", "alias/model"} {
		if _, err := magpieCodexCatalog(server.URL, dir, blocked, "", ""); err == nil {
			t.Fatalf("magpieCodexCatalog accepted blocked model %q", blocked)
		}
	}
}

func TestAGYManagedMagpieManagementAllowsDefaultHomeBesideAGYAndIsolatedCodex(t *testing.T) {
	// Place bridgeHome inside the user's HOME (matching production ~/.local/state/agent-harbor-bridge)
	// so we reproduce the exact layout where AGY's Home == userHome contains managed Magpie's home.
	userHome, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stateRoot := filepath.Join(userHome, ".local", "state", "agent-harbor-bridge")
	if err := os.MkdirAll(stateRoot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", userHome)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)

	var h harborService
	if _, err := h.CreateProfile(profileCreateRequest{Name: "Default", Kind: profileIsolated}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ensureAGYProfile(); err != nil {
		t.Fatal(err)
	}

	layout := managedLayoutFor(filepath.Join(stateRoot, "magpie"))
	if err := os.MkdirAll(layout.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":                  "magpie",
				"version":               "0.1.4786-harbor-dev",
				"pid":                   os.Getpid(),
				"serves":                "serve",
				"antigravity_isolation": true,
			})
		case "/api/hello":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":                    "magpie",
				"version":                 "0.1.4786-harbor-dev",
				"codex_caller_only":       true,
				"codex_profile_isolation": true,
				"antigravity_isolation":   true,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	inst := magpieInstance{ID: managedInstanceID, Name: "Harbor managed", Kind: "managed", Address: srv.URL, ConfigDir: layout.DataDir}
	probe := gatewayProbe{
		Address:              srv.URL,
		State:                gatewayVerified,
		Version:              "0.1.4786-harbor-dev",
		PID:                  os.Getpid(),
		Serves:               "serve",
		Executable:           layout.Executable,
		ConfigDir:            layout.DataDir,
		AntigravityIsolation: true,
		variables:            map[string]string{"MAGPIE_CODEX_CALLER_ONLY": "1", "MAGPIE_ANTIGRAVITY_ISOLATION": "1"},
	}
	decision := planManagement(inst, probe, "")
	if !decision.Allowed {
		t.Fatalf("planManagement rejected upgraded managed Magpie: %+v", decision)
	}
	env := mergedManagementEnvironment(&decision)
	if err := validateProfileManagementEnvironment(srv.URL, env); err != nil {
		t.Fatalf("validateProfileManagementEnvironment falsely flagged AGY HOME overlap: %v", err)
	}

	// Pointing Magpie's CODEX_HOME directly inside AGY's data dir must STILL be rejected!
	badEnv := replaceEnvironment(env, map[string]*string{"CODEX_HOME": new(filepath.Join(userHome, ".gemini", "antigravity-cli"))})
	if err := validateProfileManagementEnvironment(srv.URL, badEnv); err == nil {
		t.Fatal("validateProfileManagementEnvironment allowed Magpie CODEX_HOME overlapping AGY data dir")
	}
}

func TestAGYExternalMagpieManagementInheritsVerifiedIsolationSetting(t *testing.T) {
	_, root := profileFixture(t)
	t.Setenv("MAGPIE_ANTIGRAVITY_ISOLATION", "1")

	selected := selectProcessVariables([]string{
		"HOME=" + filepath.Join(root, "ext-home"),
		"MAGPIE_ANTIGRAVITY_ISOLATION=1",
		"UNRELATED_SECRET=nope",
	})
	if selected["MAGPIE_ANTIGRAVITY_ISOLATION"] != "1" {
		t.Fatalf("selectProcessVariables dropped MAGPIE_ANTIGRAVITY_ISOLATION: %+v", selected)
	}

	extInst := magpieInstance{ID: "ext-iso", Name: "External isolated", Kind: "external", Address: "http://127.0.0.1:19425"}
	isoProbe := gatewayProbe{
		Address:              extInst.Address,
		State:                gatewayVerified,
		PID:                  4321,
		Serves:               "serve",
		Executable:           "/usr/local/bin/magpie",
		ConfigDir:            filepath.Join(root, "ext-cfg"),
		AntigravityIsolation: true,
		variables:            selected,
	}
	decision := planManagement(extInst, isoProbe, "")
	if !decision.Allowed {
		t.Fatalf("planManagement rejected verified external isolated gateway: %+v", decision)
	}
	merged := mergedManagementEnvironment(&decision)
	if got := environmentValue(merged, "MAGPIE_ANTIGRAVITY_ISOLATION"); got != "1" {
		t.Fatalf("external isolated management environment lost MAGPIE_ANTIGRAVITY_ISOLATION: got %q in %v", got, merged)
	}

	// Conversely, if the serving external gateway does NOT set MAGPIE_ANTIGRAVITY_ISOLATION,
	// caller terminal env must not leak into its management process.
	plainProbe := isoProbe
	plainProbe.AntigravityIsolation = false
	plainProbe.variables = selectProcessVariables([]string{"HOME=" + filepath.Join(root, "ext-home")})
	plainDecision := planManagement(extInst, plainProbe, "")
	plainMerged := mergedManagementEnvironment(&plainDecision)
	if got := environmentValue(plainMerged, "MAGPIE_ANTIGRAVITY_ISOLATION"); got != "" {
		t.Fatalf("unisolated external management inherited caller MAGPIE_ANTIGRAVITY_ISOLATION=%q", got)
	}
}
