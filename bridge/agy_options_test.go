package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestAGYOptionsValidationNormalizationAndArguments(t *testing.T) {
	dir1 := filepath.Join(t.TempDir(), "extra one")
	dir2 := filepath.Join(t.TempDir(), "extra two")
	for _, dir := range []string{dir1, dir2} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if got := normalizeAGYAdditionalDir("  " + dir1 + "/sub/..  "); got != dir1 {
		t.Fatalf("normalizeAGYAdditionalDir = %q, want %q", got, dir1)
	}
	if got := (agyOptions{}).arguments(); len(got) != 0 {
		t.Fatalf("empty agyOptions changed invocation: %q", got)
	}
	if got := (agyOptions{}).summary(); got != "Inherited" {
		t.Fatalf("empty summary = %q, want Inherited", got)
	}

	opts := agyOptions{
		Model:          "gemini-3-pro",
		Effort:         "xhigh",
		Mode:           "plan",
		Sandbox:        true,
		AdditionalDirs: []string{dir1, dir2},
	}
	if err := opts.validate(agyClient, true); err != nil {
		t.Fatalf("valid agyOptions rejected: %v", err)
	}
	wantArgs := []string{
		"--model", "gemini-3-pro",
		"--effort", "xhigh",
		"--mode", "plan",
		"--sandbox",
		"--add-dir", dir1,
		"--add-dir", dir2,
	}
	if got := opts.arguments(); !slices.Equal(got, wantArgs) {
		t.Fatalf("arguments = %q, want %q", got, wantArgs)
	}
	if summary := opts.summary(); summary != "gemini-3-pro · xhigh · Plan · Sandbox · +2 dirs" {
		t.Fatalf("summary = %q", summary)
	}

	// Complete decoupling from codexOptions.
	if err := opts.validate("codex", true); err == nil {
		t.Fatal("agyOptions accepted for codex client")
	}
	if err := (codexOptions{SandboxMode: "read-only"}).validate(agyClient, true); err == nil {
		t.Fatal("codexOptions accepted for agy client")
	}

	// All documented efforts and modes must validate.
	for _, effort := range []string{"", "low", "medium", "high", "xhigh", "max"} {
		if err := (agyOptions{Effort: effort}).validate(agyClient, false); err != nil {
			t.Fatalf("effort %q rejected: %v", effort, err)
		}
	}
	for _, mode := range []string{"", "accept-edits", "auto", "plan"} {
		if err := (agyOptions{Mode: mode}).validate(agyClient, false); err != nil {
			t.Fatalf("mode %q rejected: %v", mode, err)
		}
	}

	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	if err := (agyOptions{AdditionalDirs: []string{missingDir}}).validate(agyClient, false); err != nil {
		t.Fatalf("missing dir rejected when checkPaths=false: %v", err)
	}
	if err := (agyOptions{AdditionalDirs: []string{missingDir}}).validate(agyClient, true); err == nil {
		t.Fatal("missing dir accepted when checkPaths=true")
	}

	for _, invalid := range []struct {
		opts  agyOptions
		field string
	}{
		{agyOptions{Model: "--sandbox"}, "Model"},
		{agyOptions{Model: "bad model"}, "Model"},
		{agyOptions{Model: "bad\nmodel"}, "Model"},
		{agyOptions{Model: strings.Repeat("a", 257)}, "Model"},
		{agyOptions{Effort: "ultra"}, "Effort"},
		{agyOptions{Effort: "none"}, "Effort"},
		{agyOptions{Mode: "yolo"}, "Mode"},
		{agyOptions{AdditionalDirs: []string{"relative/path"}}, "Additional dirs"},
		{agyOptions{AdditionalDirs: []string{dir1 + "/"}}, "Additional dirs"},
		{agyOptions{AdditionalDirs: []string{dir1, dir1}}, "Additional dirs"},
		{agyOptions{AdditionalDirs: []string{"/tmp/bad\npath"}}, "Additional dirs"},
	} {
		var optErr *agyOptionError
		err := invalid.opts.validate(agyClient, true)
		if !errors.As(err, &optErr) || optErr.field != invalid.field {
			t.Errorf("wrong validation for %+v: got %v, want field %q", invalid.opts, err, invalid.field)
		}
	}
}

func TestParseAGYModelsOutputAndQueryFallbacks(t *testing.T) {
	table := "\x1b[1mAvailable models:\x1b[0m\n" +
		"MODEL                 NAME\n" +
		"--------------------  --------------------\n" +
		"  gemini-3-pro        Gemini 3 Pro (default)\n" +
		"• gemini-2.5-flash    Gemini 2.5 Flash\n" +
		"* claude-sonnet-4-5 - Claude Sonnet 4.5\n" +
		"  gemini-3-pro        duplicate ignored\n" +
		"Use --model <id> to select a model.\n"
	got := parseAGYModelsOutput(table)
	want := []agyModelCandidate{
		{ID: "gemini-3-pro", DisplayName: "Gemini 3 Pro (default)"},
		{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash"},
		{ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("table parse:\ngot  %+v\nwant %+v", got, want)
	}

	pipeTable := "| MODEL | DISPLAY |\n|---|---|\n| gemini-3-pro | Gemini 3 Pro |\n"
	if got := parseAGYModelsOutput(pipeTable); !reflect.DeepEqual(got, []agyModelCandidate{{ID: "gemini-3-pro", DisplayName: "Gemini 3 Pro"}}) {
		t.Fatalf("pipe table parse: %+v", got)
	}

	jsonObj := `{"models":[{"id":"gemini-3-pro","display_name":"Gemini 3 Pro"},{"model":"gemini-2.5-flash","displayName":"Gemini 2.5 Flash"}]}`
	if got := parseAGYModelsOutput(jsonObj); !reflect.DeepEqual(got, []agyModelCandidate{
		{ID: "gemini-3-pro", DisplayName: "Gemini 3 Pro"},
		{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash"},
	}) {
		t.Fatalf("json object parse: %+v", got)
	}

	jsonStrings := `["gemini-3-pro", "gemini-2.5-pro", "--bad"]`
	if got := parseAGYModelsOutput(jsonStrings); !reflect.DeepEqual(got, []agyModelCandidate{
		{ID: "gemini-3-pro"},
		{ID: "gemini-2.5-pro"},
	}) {
		t.Fatalf("json string list parse: %+v", got)
	}

	// Build a native fake agy binary to test real exec success, unauthenticated error, and timeout fallback.
	fakeAGY := buildFakeAGYModelsBinary(t)

	okChoices := queryAGYModels(context.Background(), fakeAGY, []string{"FAKE_AGY_MODELS_MODE=ok"}, "")
	if okChoices.Notice != "" || len(okChoices.Models) != 2 || okChoices.Models[0].ID != "gemini-3-pro" {
		t.Fatalf("ok query: %+v", okChoices)
	}

	unauth := queryAGYModels(context.Background(), fakeAGY, []string{"FAKE_AGY_MODELS_MODE=unauth"}, "")
	if len(unauth.Models) != 0 || !strings.Contains(strings.ToLower(unauth.Notice), "sign in") {
		t.Fatalf("unauth fallback: %+v", unauth)
	}

	failed := queryAGYModels(context.Background(), fakeAGY, []string{"FAKE_AGY_MODELS_MODE=fail"}, "")
	if len(failed.Models) != 0 || !strings.Contains(failed.Notice, "Inherited") {
		t.Fatalf("generic failure fallback: %+v", failed)
	}

	shortCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	timedOut := queryAGYModels(shortCtx, fakeAGY, []string{"FAKE_AGY_MODELS_MODE=hang"}, "")
	if len(timedOut.Models) != 0 || !strings.Contains(strings.ToLower(timedOut.Notice), "timed out") {
		t.Fatalf("timeout fallback: %+v", timedOut)
	}
}

func buildFakeAGYModelsBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	bin := filepath.Join(dir, "agy")
	code := `package main
import (
	"fmt"
	"os"
	"time"
)
func main() {
	if len(os.Args) >= 2 && os.Args[1] == "--version" {
		fmt.Println("1.5.18")
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "models" {
		switch os.Getenv("FAKE_AGY_MODELS_MODE") {
		case "ok":
			fmt.Println("MODEL          NAME")
			fmt.Println("gemini-3-pro   Gemini 3 Pro")
			fmt.Println("gemini-2.5-pro Gemini 2.5 Pro")
		case "unauth":
			fmt.Fprintln(os.Stderr, "Error: Please sign in to view available models.")
			os.Exit(1)
		case "hang":
			time.Sleep(5 * time.Second)
		default:
			fmt.Fprintln(os.Stderr, "Error: network unreachable")
			os.Exit(1)
		}
		return
	}
	if logPath := os.Getenv("FAKE_AGY_ARGV_LOG"); logPath != "" {
		_ = os.WriteFile(logPath, []byte(fmt.Sprintf("%q", os.Args)), 0600)
	}
}
`
	if err := os.WriteFile(src, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake agy: %v\n%s", err, out)
	}
	return bin
}

func TestAGYOptionsPersistenceDraftMemoryAndCodexIsolation(t *testing.T) {
	prevAdmin := setAGYAdminSettingsPaths(nil)
	t.Cleanup(func() { setAGYAdminSettingsPaths(prevAdmin) })

	rawRoot, err := os.MkdirTemp("", "ah-m3-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rawRoot) })
	root, err := filepath.EvalSymlinks(rawRoot)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	project := filepath.Join(root, "project")
	extraDir := filepath.Join(root, "extra")
	state := filepath.Join(root, "state")
	for _, dir := range []string{home, project, extraDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	fakeAGY := buildFakeAGYModelsBinary(t)
	binDir := filepath.Dir(fakeAGY)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", state)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)

	service := harborService{}
	codexProfile := mustProfile(t, service, "Codex Isolated")
	codexBinding := bindingFor(codexProfile)
	agyProf, err := service.ensureAGYProfile()
	if err != nil {
		t.Fatal(err)
	}
	agyBinding, err := bindingOf(agyProf, agyClient)
	if err != nil {
		t.Fatal(err)
	}

	codexOpts := codexOptions{SandboxMode: "workspace-write", ApprovalPolicy: "never"}
	if err := service.RememberCodexOptions(codexBinding, codexOpts); err != nil {
		t.Fatal(err)
	}
	agyOpts := agyOptions{
		Model:          "gemini-3-pro",
		Effort:         "high",
		Mode:           "accept-edits",
		Sandbox:        true,
		AdditionalDirs: []string{extraDir},
	}
	if err := service.RememberAGYOptions(agyBinding, agyOpts); err != nil {
		t.Fatal(err)
	}

	// Wrong bindings must be refused.
	if err := service.RememberAGYOptions(codexBinding, agyOpts); !errors.Is(err, ErrProfileUnsupported) {
		t.Fatalf("RememberAGYOptions accepted codex binding: %v", err)
	}
	wrongWS := agyBinding
	wrongWS.WorkspaceID = "00000000000000000000000000000000"
	if err := service.RememberAGYOptions(wrongWS, agyOpts); err == nil {
		t.Fatal("RememberAGYOptions accepted mismatched workspace")
	}

	// Verify ProfileEnvironment keeps CodexOptions and AGYOptions strictly isolated.
	codexEnv, err := service.ProfileEnvironment(codexBinding)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(codexEnv.CodexOptions, codexOpts) || !codexEnv.AGYOptions.empty() {
		t.Fatalf("Codex ProfileEnvironment polluted: codex=%+v agy=%+v", codexEnv.CodexOptions, codexEnv.AGYOptions)
	}
	agyEnv, err := service.ProfileEnvironment(agyBinding)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(agyEnv.AGYOptions, agyOpts) || !agyEnv.CodexOptions.empty() {
		t.Fatalf("AGY ProfileEnvironment polluted: agy=%+v codex=%+v", agyEnv.AGYOptions, agyEnv.CodexOptions)
	}

	// Session record stores an independent copy of AGYOptions.
	rec, err := createSessionIntent(sessionDraft{
		Client:     agyClient,
		Profile:    &agyBinding,
		Connection: "local",
		Directory:  project,
		AGYOptions: agyOpts.saved(),
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec.CodexOptions != nil || !reflect.DeepEqual(rec.AGYOptions, agyOpts.saved()) {
		t.Fatalf("created AGY session options mismatch: agy=%+v codex=%+v", rec.AGYOptions, rec.CodexOptions)
	}

	// Resetting Profile draft memory must NOT mutate the already-created session record.
	if err := service.RememberAGYOptions(agyBinding, agyOptions{}); err != nil {
		t.Fatal(err)
	}
	agyEnvAfter, err := service.ProfileEnvironment(agyBinding)
	if err != nil || !agyEnvAfter.AGYOptions.empty() {
		t.Fatalf("AGY draft memory reset failed: %+v %v", agyEnvAfter.AGYOptions, err)
	}
	persisted, err := getSession(rec.ID)
	if err != nil || !reflect.DeepEqual(persisted.AGYOptions, agyOpts.saved()) {
		t.Fatalf("resetting draft memory mutated saved session: %+v %v", persisted.AGYOptions, err)
	}

	// Stopped-session editing (`SaveSessionAGYOptions`) updates the session without touching settings.json or Codex defaults.
	stoppedView := sessionView{session: persisted, Runtime: runtimeObservation{Presence: "not_started"}}
	if !canEditAGYOptions(stoppedView) {
		t.Fatal("expected not_started AGY session to be editable")
	}
	runningView := sessionView{session: persisted, Running: true, Runtime: runtimeObservation{Presence: "observed"}}
	if canEditAGYOptions(runningView) {
		t.Fatal("running AGY session must not be editable")
	}
	archivedView := stoppedView
	archivedView.Archived = true
	if canEditAGYOptions(archivedView) {
		t.Fatal("archived AGY session must not be editable")
	}
	updatedOpts := agyOptions{Model: "gemini-2.5-pro", Effort: "low", Mode: "plan"}
	if err := service.SaveSessionAGYOptions(stoppedView, updatedOpts); err != nil {
		t.Fatalf("SaveSessionAGYOptions failed: %v", err)
	}
	reloaded, err := getSession(rec.ID)
	if err != nil || !reflect.DeepEqual(reloaded.AGYOptions, updatedOpts.saved()) || reloaded.CodexOptions != nil {
		t.Fatalf("SaveSessionAGYOptions did not persist: %+v %v", reloaded.AGYOptions, err)
	}
	// Stale expected session must be rejected.
	if err := service.SaveSessionAGYOptions(stoppedView, agyOptions{}); err == nil {
		t.Fatal("SaveSessionAGYOptions accepted stale session snapshot")
	}
	// settings.json must never be created or touched.
	if _, err := os.Stat(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("Harbor unexpectedly created settings.json: %v", err)
	}
}

func TestAGYOptionsLaunchAndResumeArgvAndNoSettingsMutation(t *testing.T) {
	prevAdmin := setAGYAdminSettingsPaths(nil)
	t.Cleanup(func() { setAGYAdminSettingsPaths(prevAdmin) })

	rawRoot, err := os.MkdirTemp("", "ah-m3-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(rawRoot) })
	root, err := filepath.EvalSymlinks(rawRoot)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	project := filepath.Join(root, "project")
	extra1 := filepath.Join(root, "extra1")
	extra2 := filepath.Join(root, "extra2")
	state := filepath.Join(root, "state")
	for _, dir := range []string{home, project, extra1, extra2, filepath.Join(home, ".gemini", "antigravity-cli")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Seed user global settings.json and verify launch & resume NEVER modify it.
	settingsPath := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	originalSettings := `{"theme":"dark","customFlag":true}` + "\n"
	if err := os.WriteFile(settingsPath, []byte(originalSettings), 0600); err != nil {
		t.Fatal(err)
	}

	// Build a native fake agy binary that dumps JSON os.Args to FAKE_AGY_ARGV_JSON.
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(binDir, "main.go")
	agyBin := filepath.Join(binDir, "agy")
	code := `package main
import (
	"encoding/json"
	"fmt"
	"os"
)
func main() {
	if len(os.Args) >= 2 && os.Args[1] == "--version" {
		fmt.Println("1.5.18")
		return
	}
	if out := os.Getenv("FAKE_AGY_ARGV_JSON"); out != "" {
		data, _ := json.Marshal(os.Args)
		_ = os.WriteFile(out, data, 0600)
	}
}
`
	if err := os.WriteFile(src, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", agyBin, src).CombinedOutput(); err != nil {
		t.Fatalf("build fake agy: %v\n%s", err, out)
	}

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", home)
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", state)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	t.Setenv(originalEnvKey, "")
	_ = os.Unsetenv(originalEnvKey)

	if err := ensureHome(state); err != nil {
		t.Fatal(err)
	}
	// Prepare a real Unix domain socket under state/herdr/runtime/herdr.sock and a fake herdr binary
	// so launchWithSelection runs through the full neutral native launch & resume path.
	sockDir := filepath.Join(state, "herdr", "runtime")
	if err := os.MkdirAll(sockDir, 0700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "herdr.sock")
	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req struct {
					ID     string `json:"id"`
					Method string `json:"method"`
				}
				if json.NewDecoder(c).Decode(&req) != nil {
					return
				}
				var resp map[string]any
				switch req.Method {
				case "integration.list":
					resp = map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"integrations": []map[string]any{
								{"target": agyIntegrationTarget, "label": agyLabel, "command": agyClient, "available": true},
							},
						},
					}
				case "agent.list":
					resp = map[string]any{"id": req.ID, "result": map[string]any{"agents": []any{}}}
				default:
					resp = map[string]any{"id": req.ID, "result": map[string]any{}}
				}
				_ = json.NewEncoder(c).Encode(resp)
			}(conn)
		}
	}()
	fakeHerdr := filepath.Join(binDir, "herdr")
	herdrScript := "#!/bin/sh\nif [ \"$1\" = \"integration\" ] && [ \"$2\" = \"status\" ]; then\n  echo \"antigravity-cli: current\"\n  exit 0\nfi\nexit 0\n"
	if err := os.WriteFile(fakeHerdr, []byte(herdrScript), 0700); err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(filepath.Join(configDir, "hooks"), 0700); err != nil {
		t.Fatal(err)
	}
	hookJSON, _ := json.Marshal(map[string]any{
		"herdr": map[string]any{
			"PreInvocation": []map[string]any{
				{"type": "command", "command": "bash " + shellQuote(filepath.Join(configDir, "hooks", "herdr-agent-state.sh")) + " session"},
			},
		},
	})
	if err := os.WriteFile(filepath.Join(configDir, "hooks.json"), hookJSON, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_PLUGIN_ID", "agent-harbor.bridge")
	t.Setenv("HERDR_PLUGIN_ENTRYPOINT_ID", "session")
	t.Setenv("HERDR_PANE_ID", "pane-m3-test")
	t.Setenv("HERDR_SOCKET_PATH", sockPath)
	t.Setenv("HERDR_BIN_PATH", fakeHerdr)

	service := harborService{}
	agyProf, err := service.ensureAGYProfile()
	if err != nil {
		t.Fatal(err)
	}
	agyBinding, err := bindingOf(agyProf, agyClient)
	if err != nil {
		t.Fatal(err)
	}
	opts := agyOptions{
		Model:          "gemini-3-pro",
		Effort:         "max",
		Mode:           "auto",
		Sandbox:        true,
		AdditionalDirs: []string{extra1, extra2},
	}
	rec, err := createSessionIntent(sessionDraft{
		Client:         agyClient,
		Profile:        &agyBinding,
		Connection:     "local",
		Directory:      project,
		RecoveryChoice: "skip",
		AGYOptions:     opts.saved(),
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. New launch argv check.
	launchLog := filepath.Join(root, "launch-argv.json")
	t.Setenv("FAKE_AGY_ARGV_JSON", launchLog)
	if err := launchWithSelection(rec, newConversation, "", nil, nil); err != nil {
		t.Fatalf("new AGY launch failed: %v", err)
	}
	var launchArgs []string
	rawLaunch, err := os.ReadFile(launchLog)
	if err != nil || json.Unmarshal(rawLaunch, &launchArgs) != nil {
		t.Fatalf("read launch argv: %v %s", err, rawLaunch)
	}
	if len(launchArgs) < 3 || launchArgs[1] != "--settings" {
		t.Fatalf("launch argv missing --settings: %q", launchArgs)
	}
	wantTail := []string{"--model", "gemini-3-pro", "--effort", "max", "--mode", "auto", "--sandbox", "--add-dir", extra1, "--add-dir", extra2}
	if !slices.Equal(launchArgs[3:], wantTail) {
		t.Fatalf("launch flags = %q, want %q", launchArgs[3:], wantTail)
	}

	// 2. Resume (--conversation <ID>) argv check after editing stopped-session options.
	updatedOpts := agyOptions{
		Model:          "gemini-2.5-pro",
		Effort:         "medium",
		Mode:           "plan",
		Sandbox:        false,
		AdditionalDirs: []string{extra2},
	}
	const convID = "conv-m3-resume-42"
	if err := withSessions(func(all []session) ([]session, error) {
		for i := range all {
			if all[i].ID == rec.ID {
				all[i].Version = 3
				all[i].Recovery = "ready"
				all[i].Conversation = &conversationEvidence{
					Reference:      herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: convID},
					Provenance:     "herdr-pane-observation",
					ObservedAt:     time.Now().UTC(),
					Pane:           "pane-m3-test",
					SocketIdentity: socketIdentity(sockPath),
					RunToken:       all[i].RunToken,
					Status:         "observed",
				}
				all[i].AGYOptions = updatedOpts.saved()
				return all, nil
			}
		}
		return nil, errors.New("session not found")
	}); err != nil {
		t.Fatal(err)
	}
	resumedRec, err := getSession(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	resumeLog := filepath.Join(root, "resume-argv.json")
	t.Setenv("FAKE_AGY_ARGV_JSON", resumeLog)
	plan := &resumeCommandPlan{Version: 1, Kind: agyClient, Argv: []string{agyClient, "--conversation", convID}}
	if err := launchWithSelection(resumedRec, resumeConversation, "", plan, nil); err != nil {
		t.Fatalf("resume AGY launch failed: %v", err)
	}
	var resumeArgs []string
	rawResume, err := os.ReadFile(resumeLog)
	if err != nil || json.Unmarshal(rawResume, &resumeArgs) != nil {
		t.Fatalf("read resume argv: %v %s", err, rawResume)
	}
	wantResumeTail := []string{"--model", "gemini-2.5-pro", "--effort", "medium", "--mode", "plan", "--add-dir", extra2, "--conversation", convID}
	if len(resumeArgs) < 3 || resumeArgs[1] != "--settings" || !slices.Equal(resumeArgs[3:], wantResumeTail) {
		t.Fatalf("resume argv = %q, want --settings <json> %q", resumeArgs, wantResumeTail)
	}

	// Global settings.json must remain byte-for-byte untouched.
	afterSettings, err := os.ReadFile(settingsPath)
	if err != nil || string(afterSettings) != originalSettings {
		t.Fatalf("global settings.json modified: %q", string(afterSettings))
	}
}

type agyOptionUIService struct {
	*fakeApplicationService
	codexSaved   codexOptions
	codexBinding profileBinding
	agySaved     agyOptions
	agyBinding   profileBinding
	sessionSaved agyOptions
	sessionID    string
	modelChoices agyModelChoices
	modelErr     error
}

func (s *agyOptionUIService) RememberCodexOptions(binding profileBinding, options codexOptions) error {
	s.codexSaved, s.codexBinding = options, binding
	return nil
}
func (s *agyOptionUIService) CodexReasoningChoices(sessionDraft) (codexReasoningChoices, error) {
	return codexReasoningChoices{}, nil
}
func (s *agyOptionUIService) SessionCodexReasoningChoices(session) (codexReasoningChoices, error) {
	return codexReasoningChoices{}, nil
}
func (s *agyOptionUIService) SaveSessionCodexOptions(sessionView, codexOptions) error { return nil }
func (s *agyOptionUIService) ProfileCodexDefaults(profileBinding, string) (profileCodexDefaults, error) {
	return profileCodexDefaults{}, nil
}
func (s *agyOptionUIService) SaveProfileCodexDefaults(profileCodexDefaults, codexOptions) (profileCodexDefaults, error) {
	return profileCodexDefaults{}, nil
}
func (s *agyOptionUIService) RememberAGYOptions(binding profileBinding, options agyOptions) error {
	s.agySaved, s.agyBinding = options, binding
	for i := range s.ProfileRecords {
		if s.ProfileRecords[i].ID == binding.ProfileID {
			for j := range s.ProfileRecords[i].Clients {
				if s.ProfileRecords[i].Clients[j].ID == binding.EnvironmentID {
					s.ProfileRecords[i].Clients[j].LastAGYOptions = options.saved()
				}
			}
		}
	}
	return nil
}
func (s *agyOptionUIService) AGYModelChoices(profileBinding, string) (agyModelChoices, error) {
	return s.modelChoices, s.modelErr
}
func (s *agyOptionUIService) SaveSessionAGYOptions(expected sessionView, options agyOptions) error {
	s.sessionSaved, s.sessionID = options, expected.ID
	for i := range s.Sessions {
		if s.Sessions[i].ID == expected.ID {
			s.Sessions[i].AGYOptions = options.saved()
		}
	}
	return nil
}
func (s *agyOptionUIService) EnsureAGYProfileBinding() (profileBinding, error) {
	for _, p := range s.ProfileRecords {
		if b, err := bindingOf(p, agyClient); err == nil {
			return b, nil
		}
	}
	return profileBinding{}, ErrProfileNotFound
}

func TestAGYOptionsTUIEditorNewFormStoppedSessionAndCodexSwitchIsolation(t *testing.T) {
	model, fake := formFixture()
	agyBinding := profileBinding{WorkspaceID: "ws", ProfileID: "prof-agy", Client: agyClient, EnvironmentID: "env-agy"}
	codexBinding := profileBinding{WorkspaceID: "ws", ProfileID: "prof-codex", Client: "codex", EnvironmentID: "env-codex"}
	codexInitial := codexOptions{SandboxMode: "workspace-write", ApprovalPolicy: "never"}
	fake.ProfileRecords = []profile{
		{ID: "prof-codex", WorkspaceID: "ws", Name: "Codex B", Kind: profileIsolated, Clients: []profileClientHome{{ID: "env-codex", Client: "codex", Home: "/tmp/codex", LastCodexOptions: codexInitial.saved()}}},
		{ID: "prof-agy", WorkspaceID: "ws", Name: "Antigravity environment", Kind: profileExisting, Clients: []profileClientHome{{ID: "env-agy", Client: agyClient, Home: "/tmp/agy"}}},
	}
	fixture := &agyOptionUIService{
		fakeApplicationService: fake,
		modelChoices: agyModelChoices{
			Models: []agyModelCandidate{
				{ID: "gemini-3-pro", DisplayName: "Gemini 3 Pro"},
				{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash"},
			},
		},
	}
	model.service = fixture
	model.profiles = fake.ProfileRecords
	model.environment.Profile = &agyBinding
	model.environment.AGYVersion = "1.5.18"
	model.environment.Clients = []clientCapability{{Target: agyIntegrationTarget, Label: agyLabel, Command: agyClient, Available: true}}
	model.draft = sessionDraft{
		Profile:    &agyBinding,
		Client:     agyClient,
		Connection: "local",
		Directory:  "/tmp/project",
	}
	model.formFocus = formOptions

	var state tea.Model = model
	press := func(keys ...string) {
		for _, key := range keys {
			updated, cmd := state.Update(uiKey(key))
			state = settleApp(updated, cmd)
		}
	}
	pressKey := func(msg tea.KeyMsg) {
		updated, cmd := state.Update(msg)
		state = settleApp(updated, cmd)
	}

	// 1. Open AGY Options, make edits, then Cancel (Esc) -> must leave draft & saved memory untouched!
	press("enter")
	if current := state.(harborModel); current.screen != agyOptionsScreen {
		t.Fatalf("did not open agy options screen: %s", current.screen)
	}
	press("right", "down", "right", "esc")
	if current := state.(harborModel); current.screen != "new-form" || current.formFocus != formOptions || current.draft.AGYOptions != nil || fixture.agyBinding != (profileBinding{}) {
		t.Fatalf("cancel applied draft or lost focus: screen=%s focus=%d draft=%+v saved=%+v", current.screen, current.formFocus, current.draft.AGYOptions, fixture.agyBinding)
	}

	// 2. Open AGY Options, set Model (from agy models list), Effort (low), Mode (accept-edits), Sandbox (On), Additional dir (/tmp/extra-dir).
	press("enter")
	// Field 0: Model -> Enter opens choose -> down picks gemini-3-pro -> Enter selects.
	press("enter", "down", "enter")
	// Field 1: Effort -> right picks low -> right picks medium.
	press("down", "right", "right")
	// Field 2: Mode -> right picks accept-edits -> right picks auto -> right picks plan.
	press("down", "right", "right", "right")
	// Field 3: Sandbox -> right toggles On.
	press("down", "right")
	// Field 4: Additional dirs -> Enter opens dirs -> n opens path input -> type /tmp/extra-dir/ -> Enter adds -> Enter Done.
	press("down", "enter", "n")
	for _, r := range "/tmp/extra-dir/" {
		pressKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	press("enter", "enter")

	// Render check across all 5 sizes (including split pane at 160x45 and narrow single-column at 60x24 & 48x12).
	for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {48, 12}} {
		state, _ = state.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		frame := state.View()
		for _, want := range []string{"Options", "Execution", "Workspace", "Model", "gemini-3-pro", "Effort", "medium", "Mode", "Plan", "Sandbox", "On", "Additional dirs", "/tmp/extra-dir", "Apply", "Cancel"} {
			if !strings.Contains(frame, want) {
				t.Fatalf("size %v missing %q:\n%s", size, want, frame)
			}
		}
		for _, line := range strings.Split(frame, "\n") {
			if ansi.StringWidth(line) > size[0] {
				t.Fatalf("size %v line overflow (%d > %d): %q", size, ansi.StringWidth(line), size[0], line)
			}
		}
	}

	// Resize back to standard width before checking full New session Options summary.
	state, _ = state.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	// Apply (Ctrl+S) persists draft memory and updates New session summary without creating a session.
	pressKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	current := state.(harborModel)
	wantOpts := agyOptions{
		Model:          "gemini-3-pro",
		Effort:         "medium",
		Mode:           "plan",
		Sandbox:        true,
		AdditionalDirs: []string{"/tmp/extra-dir"},
	}
	if current.screen != "new-form" || current.formFocus != formOptions || len(fake.Sessions) != 0 {
		t.Fatalf("Apply wrong state: screen=%s focus=%d sessions=%d", current.screen, current.formFocus, len(fake.Sessions))
	}
	if fixture.agyBinding != agyBinding || !reflect.DeepEqual(fixture.agySaved, wantOpts) || !reflect.DeepEqual(current.draft.AGYOptions, wantOpts.saved()) {
		t.Fatalf("Apply mismatch: binding=%+v saved=%+v draft=%+v", fixture.agyBinding, fixture.agySaved, current.draft.AGYOptions)
	}
	if !strings.Contains(current.View(), "gemini-3-pro · medium · Plan · Sandbox · +1 dir") {
		t.Fatalf("New session form missing AGY options summary:\n%s", current.View())
	}

	// 3. Switch AGY -> Codex -> AGY: Codex keeps its CodexOptions and never sees AGYOptions; switching back restores AGYOptions!
	current.formCodexProfile = &codexBinding
	state = current
	updated, cmd, _ := activateClient(current, clientCapability{Target: "codex", Label: "Codex", Available: true})
	state = settleApp(updated, cmd)
	afterCodex := state.(harborModel)
	if afterCodex.selectedClient() != "codex" || afterCodex.draft.AGYOptions != nil || !reflect.DeepEqual(afterCodex.draft.CodexOptions, codexInitial.saved()) {
		t.Fatalf("switching AGY->Codex leaked or lost options: client=%s codex=%+v agy=%+v", afterCodex.selectedClient(), afterCodex.draft.CodexOptions, afterCodex.draft.AGYOptions)
	}
	updated, cmd, _ = activateClient(afterCodex, clientCapability{Target: agyIntegrationTarget, Label: agyLabel, Command: agyClient, Available: true})
	state = settleApp(updated, cmd)
	afterAGY := state.(harborModel)
	if afterAGY.selectedClient() != agyClient || afterAGY.draft.CodexOptions != nil || !reflect.DeepEqual(afterAGY.draft.AGYOptions, wantOpts.saved()) {
		t.Fatalf("switching Codex->AGY leaked or lost options: client=%s codex=%+v agy=%+v", afterAGY.selectedClient(), afterAGY.draft.CodexOptions, afterAGY.draft.AGYOptions)
	}

	// 4. Custom model fallback when `agy models` is unauthenticated (returns 0 models + Notice).
	fixture.modelChoices = agyModelChoices{Notice: "Sign in to agy to list models; Inherited or Custom model ID is available."}
	afterAGY.formFocus = formOptions
	state = afterAGY
	press("enter")
	if !strings.Contains(state.View(), "Sign in to agy to list models") {
		t.Fatalf("unauthenticated fallback notice not displayed:\n%s", state.View())
	}
	// Open Model choose -> cursor is on Custom... (since gemini-3-pro is not in empty list) -> Enter opens text input -> replace with custom-model-1 -> Enter -> Ctrl+S.
	press("enter", "enter")
	cur := state.(harborModel)
	cur.input.SetValue("custom-model-1")
	state = cur
	press("enter")
	pressKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if fixture.agySaved.Model != "custom-model-1" {
		t.Fatalf("custom model not applied: %+v", fixture.agySaved)
	}

	// 5. Reset to inherited (Ctrl+R then Ctrl+S).
	press("enter")
	pressKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	pressKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !fixture.agySaved.empty() || state.(harborModel).draft.AGYOptions != nil {
		t.Fatalf("Reset did not clear AGY options: saved=%+v draft=%+v", fixture.agySaved, state.(harborModel).draft.AGYOptions)
	}

	// 6. Stopped-session editing from Session details (`o` key).
	stopped := sessionView{
		session: session{
			ID:               "0123456789abcdef0123456789abcdef",
			Name:             "AGY Stopped",
			CLI:              agyClient,
			Mode:             "local",
			WorkingDirectory: "/tmp/project",
			Profile:          &agyBinding,
			Started:          true,
			Recovery:         "ready",
			AGYOptions:       (&agyOptions{Effort: "low"}).saved(),
		},
		Runtime: runtimeObservation{Presence: "confirmed_exit"},
		Status:  "Stopped",
	}
	fake.Sessions = []sessionView{stopped}
	detailModel := newHarborModel(fixture)
	detailModel.width, detailModel.height = 100, 30
	detailModel.sessions = []sessionView{stopped}
	detailModel.screen = "detail"
	if !strings.Contains(detailModel.View(), "Antigravity options") {
		t.Fatalf("stopped AGY Details missing `o Antigravity options` shortcut:\n%s", detailModel.View())
	}
	state = detailModel
	press("o")
	if state.(harborModel).screen != agyOptionsScreen {
		t.Fatalf("pressing o on stopped AGY session did not open editor: %s", state.(harborModel).screen)
	}
	// Move to Effort (already low), cycle right -> medium, Ctrl+S to save.
	press("down", "right")
	pressKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	savedState := state.(harborModel)
	if savedState.screen != "detail" || fixture.sessionID != stopped.ID || fixture.sessionSaved.Effort != "medium" {
		t.Fatalf("stopped session save failed: screen=%s id=%s saved=%+v", savedState.screen, fixture.sessionID, fixture.sessionSaved)
	}
	if !strings.Contains(savedState.View(), agyOptionsSaved) {
		t.Fatalf("Details missing saved confirmation banner:\n%s", savedState.View())
	}
}

func TestAGYDetailsAndRecoveryConfirmationSeparation(t *testing.T) {
	agyBinding := profileBinding{WorkspaceID: "ws", ProfileID: "prof-agy", Client: agyClient, EnvironmentID: "env-agy"}
	used := 38.5
	snap := &agyStatusSnapshot{
		SchemaVersion: agyStatusSnapshotSchemaVersion,
		WorkspaceID:   "ws",
		SessionID:     "0123456789abcdef0123456789abcdef",
		RunToken:      "run-9",
		UpdatedAt:     time.Now().Add(-1 * time.Minute),
		Model:         &agyStatusLineModel{ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash", Effort: "medium"},
		CycleMode:     "auto",
		Context:       &agyContextSnapshot{UsedPercentage: &used, ContextWindowSize: 200000},
	}
	savedOpts := agyOptions{
		Model:          "gemini-3-pro",
		Effort:         "xhigh",
		Mode:           "plan",
		Sandbox:        true,
		AdditionalDirs: []string{"/tmp/shared-docs"},
	}
	convRef := herdrIdentity{Source: agyIdentitySource, Agent: agyClient, Kind: "id", Value: "conv-m3-sep-1"}
	view := sessionView{
		session: session{
			ID:               "0123456789abcdef0123456789abcdef",
			Name:             "AGY Separation Check",
			CLI:              agyClient,
			Mode:             "local",
			WorkingDirectory: "/tmp/project",
			Profile:          &agyBinding,
			Started:          true,
			Recovery:         "ready",
			RunToken:         "run-9",
			AGYOptions:       savedOpts.saved(),
			Conversation: &conversationEvidence{
				Reference:  convRef,
				Provenance: "herdr-pane-observation",
				Status:     "observed",
			},
		},
		AGYStatus: snap,
		Runtime:   runtimeObservation{Presence: "confirmed_exit"},
		Status:    "Stopped",
	}

	m := newHarborModel(&fakeApplicationService{})
	m.width, m.height = 110, 34
	m.profiles = []profile{{ID: "prof-agy", WorkspaceID: "ws", Name: "Antigravity environment", Kind: profileExisting}}
	m.sessions = []sessionView{view}

	// 1. Details view clearly separates SAVED LAUNCH OVERRIDES from ANTIGRAVITY STATUS (observed).
	details := cleanUI(m.details(view))
	for _, want := range []string{
		"SAVED LAUNCH OVERRIDES",
		"gemini-3-pro",
		"xhigh",
		"Plan",
		"On",
		"/tmp/shared-docs",
		"ANTIGRAVITY STATUS",
		"Observed model",
		"Gemini 2.5 Flash (gemini-2.5-flash) · effort medium",
		"Observed mode",
		"auto",
	} {
		if !strings.Contains(details, want) {
			t.Fatalf("Details missing %q:\n%s", want, details)
		}
	}
	if strings.Index(details, "SAVED LAUNCH OVERRIDES") >= strings.Index(details, "ANTIGRAVITY STATUS") {
		t.Fatalf("expected SAVED LAUNCH OVERRIDES section before ANTIGRAVITY STATUS:\n%s", details)
	}

	// 2. Resume conversation confirmation clearly separates Saved overrides from Last observed.
	m.screen = "confirm"
	m.action = "query-resume"
	m.reviewed = view.session
	m.reviewedAGYStatus = snap
	m.recoveryCandidates = []recoveryCandidate{{Label: "Saved conversation", Reference: convRef}}
	m.recoveryCursor = 0

	confirmFrame := cleanUI(m.reviewLayout().view())
	for _, want := range []string{
		"Resume conversation",
		"Command",
		"agy --conversation conv-m3-sep-1",
		"Saved overrides",
		"gemini-3-pro · xhigh · Plan · Sandbox · +1 dir",
		"Last observed",
		"Gemini 2.5 Flash · effort medium · mode auto",
		"Shared OS Keychain login",
	} {
		if !strings.Contains(confirmFrame, want) {
			t.Fatalf("Recovery confirmation missing %q:\n%s", want, confirmFrame)
		}
	}

	evidence := cleanUI(m.confirmView())
	for _, want := range []string{
		"Saved overrides",
		"/tmp/shared-docs",
		"Last observed",
		"Gemini 2.5 Flash · effort medium · mode auto",
	} {
		if !strings.Contains(evidence, want) {
			t.Fatalf("Recovery confirmation Details missing %q:\n%s", want, evidence)
		}
	}
}
