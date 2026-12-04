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

	tea "charm.land/bubbletea/v2"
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
		Model:           "gemini-3-pro",
		Effort:          "xhigh",
		Mode:            "plan",
		SkipPermissions: true,
		Sandbox:         true,
		AutoCompact:     "80%",
		AdditionalDirs:  []string{dir1, dir2},
	}
	if err := opts.validate(agyClient, true); err != nil {
		t.Fatalf("valid agyOptions rejected: %v", err)
	}
	wantArgs := []string{
		"--model", "gemini-3-pro",
		"--effort", "xhigh",
		"--mode", "plan",
		"--dangerously-skip-permissions",
		"--sandbox",
		"--add-dir", dir1,
		"--add-dir", dir2,
	}
	if got := opts.arguments(); !slices.Equal(got, wantArgs) {
		t.Fatalf("arguments = %q, want %q", got, wantArgs)
	}
	if env := opts.envUpdates(); env == nil || env[agyAutoCompactEnv] == nil || *env[agyAutoCompactEnv] != "80%" {
		t.Fatalf("envUpdates = %+v, want %s=80%%", env, agyAutoCompactEnv)
	}
	if env := (agyOptions{}).envUpdates(); env != nil {
		t.Fatalf("empty envUpdates = %+v, want nil", env)
	}
	if summary := opts.summary(); summary != "gemini-3-pro · xhigh · Plan · Skip approvals · Sandbox · compact 80% · +2 dirs" {
		t.Fatalf("summary = %q", summary)
	}
	if summary := opts.summaryWithoutModel(); summary != "xhigh · Plan · Skip approvals · Sandbox · compact 80% · +2 dirs" {
		t.Fatalf("summaryWithoutModel = %q", summary)
	}
	for _, validCompact := range []struct {
		raw, norm string
	}{
		{"700000", "700000"},
		{"800k", "800K"},
		{"0.5m", "0.5M"},
		{"80%", "80%"},
		{"85.5%", "85.5%"},
		{"100%", "100%"},
	} {
		if got := normalizeAGYAutoCompact("  " + validCompact.raw + "  "); got != validCompact.norm {
			t.Fatalf("normalizeAGYAutoCompact(%q) = %q, want %q", validCompact.raw, got, validCompact.norm)
		}
		if err := (agyOptions{AutoCompact: validCompact.norm}).validate(agyClient, false); err != nil {
			t.Fatalf("valid AutoCompact %q rejected: %v", validCompact.norm, err)
		}
	}

	// Embedded effort model: matching effort omits redundant --effort flag; conflicting effort is rejected.
	if base, eff := agyModelEmbeddedEffort("gemini-4-neon-xhigh"); base != "gemini-4-neon" || eff != "xhigh" {
		t.Fatalf("agyModelEmbeddedEffort = (%q, %q)", base, eff)
	}
	if base, eff := agyModelEmbeddedEffort("claude-sonnet-4-6"); base != "" || eff != "" {
		t.Fatalf("unexpected embedded effort for claude-sonnet-4-6: (%q, %q)", base, eff)
	}
	sameEff := agyOptions{Model: "gemini-4-neon-high", Effort: "high"}
	if err := sameEff.validate(agyClient, false); err != nil {
		t.Fatalf("matching embedded effort rejected: %v", err)
	}
	if got := sameEff.arguments(); !slices.Equal(got, []string{"--model", "gemini-4-neon-high"}) {
		t.Fatalf("redundant --effort emitted for embedded model: %q", got)
	}
	var conflictErr *agyOptionError
	if err := (agyOptions{Model: "gemini-4-neon-high", Effort: "low"}).validate(agyClient, false); !errors.As(err, &conflictErr) || conflictErr.field != "Effort" {
		t.Fatalf("conflicting embedded effort not rejected: %v", err)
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
		{agyOptions{AutoCompact: "0"}, "Auto compact"},
		{agyOptions{AutoCompact: "0%"}, "Auto compact"},
		{agyOptions{AutoCompact: "101%"}, "Auto compact"},
		{agyOptions{AutoCompact: "-50%"}, "Auto compact"},
		{agyOptions{AutoCompact: "+80%"}, "Auto compact"},
		{agyOptions{AutoCompact: "800G"}, "Auto compact"},
		{agyOptions{AutoCompact: "abc"}, "Auto compact"},
		{agyOptions{AutoCompact: "800K\n"}, "Auto compact"},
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

	// Carriage-return spinner prefix on first line must not swallow the first model.
	spinnerOutput := "\r⠋ Fetching available models...\r⠙ Fetching available models...\rgemini-4-neon-high             Gemini 4 Neon (High)\n" +
		"gemini-4-neon-xhigh            Gemini 4 Neon (XHigh)\n" +
		"claude-sonnet-4-6              Claude Sonnet 4.6 (Thinking)\n"
	if got := parseAGYModelsOutput(spinnerOutput); !reflect.DeepEqual(got, []agyModelCandidate{
		{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)"},
		{ID: "gemini-4-neon-xhigh", DisplayName: "Gemini 4 Neon (XHigh)"},
		{ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6 (Thinking)"},
	}) {
		t.Fatalf("spinner output parse:\ngot  %+v", got)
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
		Model:           "gemini-3-pro",
		Effort:          "high",
		Mode:            "accept-edits",
		SkipPermissions: true,
		Sandbox:         true,
		AdditionalDirs:  []string{extraDir},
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

	// Verify ProfileEnvironment keeps CodexOptions and AGYOptions strictly isolated,
	// and strips workspace-specific AdditionalDirs from cross-project remembered defaults.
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
	wantRemembered := agyOptionsValue(agyOpts.remembered())
	if !reflect.DeepEqual(agyEnv.AGYOptions, wantRemembered) || len(agyEnv.AGYOptions.AdditionalDirs) != 0 || !agyEnv.CodexOptions.empty() {
		t.Fatalf("AGY ProfileEnvironment polluted or leaked AdditionalDirs: agy=%+v want=%+v codex=%+v", agyEnv.AGYOptions, wantRemembered, agyEnv.CodexOptions)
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
	if out := os.Getenv("FAKE_AGY_COMPACT_OUT"); out != "" {
		_ = os.WriteFile(out, []byte(os.Getenv("AGY_CLI_AUTO_COMPACT_OVERRIDE")), 0600)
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
		AutoCompact:    "80%",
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

	// 1. New launch argv + AGY_CLI_AUTO_COMPACT_OVERRIDE env check (overrides any inherited value).
	launchLog := filepath.Join(root, "launch-argv.json")
	launchCompactLog := filepath.Join(root, "launch-compact.txt")
	t.Setenv("FAKE_AGY_ARGV_JSON", launchLog)
	t.Setenv("FAKE_AGY_COMPACT_OUT", launchCompactLog)
	t.Setenv(agyAutoCompactEnv, "10%")
	if err := launchWithSelection(rec, newConversation, "", nil, nil, ""); err != nil {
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
	if gotCompact, err := os.ReadFile(launchCompactLog); err != nil || string(gotCompact) != "80%" {
		t.Fatalf("launch %s = %q (err=%v), want 80%%", agyAutoCompactEnv, string(gotCompact), err)
	}

	// 2. Resume (--conversation <ID>) argv + env check after editing stopped-session options.
	updatedOpts := agyOptions{
		Model:          "gemini-2.5-pro",
		Effort:         "medium",
		Mode:           "plan",
		Sandbox:        false,
		AutoCompact:    "500K",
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
	resumeCompactLog := filepath.Join(root, "resume-compact.txt")
	t.Setenv("FAKE_AGY_ARGV_JSON", resumeLog)
	t.Setenv("FAKE_AGY_COMPACT_OUT", resumeCompactLog)
	plan := &resumeCommandPlan{Version: 1, Kind: agyClient, Argv: []string{agyClient, "--conversation", convID}}
	if err := launchWithSelection(resumedRec, resumeConversation, "", plan, nil, ""); err != nil {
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
	if gotCompact, err := os.ReadFile(resumeCompactLog); err != nil || string(gotCompact) != "500K" {
		t.Fatalf("resume %s = %q (err=%v), want 500K", agyAutoCompactEnv, string(gotCompact), err)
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

	// 1. Connection row is read-only for AGY (no dead-end subpage).
	model.formFocus = formConnection
	var state tea.Model = model
	press := func(keys ...string) {
		for _, key := range keys {
			updated, cmd := state.Update(uiKey(key))
			state = settleApp(updated, cmd)
		}
	}
	pressKey := func(msg tea.KeyPressMsg) {
		updated, cmd := state.Update(msg)
		state = settleApp(updated, cmd)
	}
	press("enter")
	if current := state.(harborModel); current.screen != "new-form" || !strings.Contains(current.notice, "Native sign-in only") {
		t.Fatalf("AGY Connection row unexpectedly opened subpage: screen=%s notice=%q", current.screen, current.notice)
	}

	// 2. Select Model directly from New session -> Model row (supports search + real agy models list).
	press("down", "enter")
	if current := state.(harborModel); current.screen != "new-agy-model" {
		t.Fatalf("Model row did not open AGY model picker: %s", current.screen)
	}
	// Rows: [0] Inherited, [1] gemini-3-pro, [2] gemini-2.5-flash, [3] Custom…
	press("down", "enter")
	if current := state.(harborModel); current.screen != "new-form" || current.draft.AGYOptions == nil || current.draft.AGYOptions.Model != "gemini-3-pro" {
		t.Fatalf("selecting AGY model from New session failed: screen=%s opts=%+v", current.screen, current.draft.AGYOptions)
	}

	// 3. Open AGY Options, make edits, then Cancel (Esc) -> must leave draft & saved memory untouched!
	press("down", "enter")
	if current := state.(harborModel); current.screen != agyOptionsScreen {
		t.Fatalf("did not open agy options screen: %s", current.screen)
	}
	press("right", "down", "right", "esc")
	if current := state.(harborModel); current.screen != "new-form" || current.formFocus != formOptions || current.draft.AGYOptions.Mode != "" || current.draft.AGYOptions.SkipPermissions {
		t.Fatalf("cancel applied draft or lost focus: screen=%s focus=%d draft=%+v", current.screen, current.formFocus, current.draft.AGYOptions)
	}

	// 4. Open AGY Options (New session fields: Mode, Permissions, Effort, Sandbox, Auto compact, Additional dirs).
	press("enter")
	// Field 0: Mode -> right picks accept-edits -> right picks auto -> right picks plan.
	press("right", "right", "right")
	// Field 1: Permissions -> right toggles Skip approvals (--dangerously-skip-permissions).
	press("down", "right")
	// Field 2: Effort -> right picks low -> right picks medium.
	press("down", "right", "right")
	// Field 3: Sandbox -> right toggles On.
	press("down", "right")
	// Field 4: Auto compact -> right picks 60% -> right picks 75% -> right picks 80%, then test Custom… ("0.5m" -> "0.5M").
	press("down", "right", "right", "right")
	if got := state.(harborModel).agyEditor.value.AutoCompact; got != "80%" {
		t.Fatalf("Auto compact quick cycle = %q, want 80%%", got)
	}
	// Open choices -> move to Custom… -> enter -> type invalid "150%" (rejected) -> replace with "80%" -> enter.
	press("enter", "down", "down", "enter")
	curCompact := state.(harborModel)
	curCompact.input.SetValue("150%")
	state = curCompact
	press("enter")
	if cur := state.(harborModel); cur.agyEditor.mode != "compact" || !strings.Contains(cur.notice, "Auto compact") {
		t.Fatalf("invalid Auto compact should stay in text mode with error: mode=%q notice=%q", cur.agyEditor.mode, cur.notice)
	}
	curCompact = state.(harborModel)
	curCompact.input.SetValue("0.5m")
	state = curCompact
	press("enter")
	if cur := state.(harborModel); cur.agyEditor.mode != "" || cur.agyEditor.value.AutoCompact != "0.5M" {
		t.Fatalf("custom Auto compact not normalized: mode=%q value=%q", cur.agyEditor.mode, cur.agyEditor.value.AutoCompact)
	}
	// Field 5: Additional dirs -> Enter opens dirs -> n opens path input -> type /tmp/extra-dir/ -> Enter adds -> Enter Done.
	press("down", "enter", "n")
	for _, r := range "/tmp/extra-dir/" {
		pressKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	press("enter", "enter")

	// Render check across all 5 sizes (including split pane at 160x45 and narrow single-column at 60x24 & 48x12).
	for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {48, 12}} {
		state, _ = state.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		frame := state.View().Content
		for _, want := range []string{"Options", "Execution", "Context", "Workspace", "Mode", "Plan", "Permissions", "Skip approvals", "Effort", "medium", "Sandbox", "On", "Auto compact", "0.5M", "Additional dirs", "/tmp/extra-dir", "Apply", "Cancel"} {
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
	// Apply (Ctrl+S) keeps AdditionalDirs in current draft, strips it from cross-project Profile memory, and never duplicates Model in Options summary.
	pressKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	current := state.(harborModel)
	wantOpts := agyOptions{
		Model:           "gemini-3-pro",
		Effort:          "medium",
		Mode:            "plan",
		SkipPermissions: true,
		Sandbox:         true,
		AutoCompact:     "0.5M",
		AdditionalDirs:  []string{"/tmp/extra-dir"},
	}
	wantRemembered := agyOptionsValue(wantOpts.remembered())
	if current.screen != "new-form" || current.formFocus != formOptions || len(fake.Sessions) != 0 {
		t.Fatalf("Apply wrong state: screen=%s focus=%d sessions=%d", current.screen, current.formFocus, len(fake.Sessions))
	}
	if fixture.agyBinding != agyBinding || !reflect.DeepEqual(fixture.agySaved, wantRemembered) || !reflect.DeepEqual(current.draft.AGYOptions, wantOpts.saved()) {
		t.Fatalf("Apply mismatch: binding=%+v saved=%+v wantRemembered=%+v draft=%+v", fixture.agyBinding, fixture.agySaved, wantRemembered, current.draft.AGYOptions)
	}
	formView := cleanUI(current.View().Content)
	if !strings.Contains(formView, "Gemini 3 Pro") {
		t.Fatalf("New session Model row missing selected model display name:\n%s", formView)
	}
	if summary := current.newSessionOptionsSummary(); summary != "medium · Plan · Skip approvals · Sandbox · compact 0.5M · +1 dir" {
		t.Fatalf("New session non-duplicate AGY options summary = %q", summary)
	}
	for _, want := range []string{"Plan", "Skip approvals", "medium", "On", "0.5M", "/tmp/extra-dir"} {
		if !strings.Contains(formView, want) {
			t.Fatalf("New session workbench missing AGY option %q:\n%s", want, formView)
		}
	}

	// 5. Switch AGY -> Codex -> AGY: Codex keeps its CodexOptions and never sees AGYOptions; switching back restores remembered AGYOptions (without AdditionalDirs)!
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
	if afterAGY.selectedClient() != agyClient || afterAGY.draft.CodexOptions != nil || !reflect.DeepEqual(afterAGY.draft.AGYOptions, wantRemembered.saved()) {
		t.Fatalf("switching Codex->AGY leaked or lost options: client=%s codex=%+v agy=%+v want=%+v", afterAGY.selectedClient(), afterAGY.draft.CodexOptions, afterAGY.draft.AGYOptions, wantRemembered.saved())
	}

	// 6. Custom model fallback from New session -> Model when `agy models` is unauthenticated (returns 0 models + Notice).
	fixture.modelChoices = agyModelChoices{Notice: "Sign in to agy to list models; Inherited or Custom model ID is available."}
	afterAGY.agyModels = nil
	afterAGY.agyModelsLoaded = false
	afterAGY.formFocus = formModel
	state = afterAGY
	press("enter")
	if !strings.Contains(state.View().Content, "Sign in to agy to list models") {
		t.Fatalf("unauthenticated fallback notice not displayed:\n%s", state.View().Content)
	}
	// Cursor is on Custom… (since gemini-3-pro is not in empty list) -> Enter opens text input -> replace with custom-model-1 -> Enter.
	press("enter")
	cur := state.(harborModel)
	cur.input.SetValue("custom-model-1")
	state = cur
	press("enter")
	if fixture.agySaved.Model != "custom-model-1" || state.(harborModel).draft.AGYOptions.Model != "custom-model-1" {
		t.Fatalf("custom model not applied: saved=%+v draft=%+v", fixture.agySaved, state.(harborModel).draft.AGYOptions)
	}

	// 7. Reset Options to inherited preserves Model (edited on main form) while clearing Mode/Permissions/Effort/Sandbox.
	cur = state.(harborModel)
	cur.formFocus = formOptions
	state = cur
	press("enter")
	pressKey(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	pressKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if got := state.(harborModel).draft.AGYOptions; got == nil || got.Model != "custom-model-1" || got.Mode != "" || got.Effort != "" || got.SkipPermissions || got.Sandbox || got.AutoCompact != "" {
		t.Fatalf("Options Reset should preserve Model and clear other fields: %+v", got)
	}

	// 8. Stopped-session editing from Session details (`o` key) includes Model + Effort variant switching + Permissions.
	fixture.modelChoices = agyModelChoices{
		Models: []agyModelCandidate{
			{ID: "gemini-4-neon-low", DisplayName: "Gemini 4 Neon (Low)"},
			{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)"},
			{ID: "gemini-4-neon-xhigh", DisplayName: "Gemini 4 Neon (XHigh)"},
		},
	}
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
			AGYOptions:       (&agyOptions{Model: "gemini-4-neon-high"}).saved(),
		},
		Runtime: runtimeObservation{Presence: "confirmed_exit"},
		Status:  "Stopped",
	}
	fake.Sessions = []sessionView{stopped}
	detailModel := newHarborModel(fixture)
	detailModel.width, detailModel.height = 100, 30
	detailModel.sessions = []sessionView{stopped}
	detailModel.screen = "detail"
	if !strings.Contains(detailModel.View().Content, "Antigravity options") {
		t.Fatalf("stopped AGY Details missing `o Antigravity options` shortcut:\n%s", detailModel.View().Content)
	}
	state = detailModel
	press("o")
	if state.(harborModel).screen != agyOptionsScreen {
		t.Fatalf("pressing o on stopped AGY session did not open editor: %s", state.(harborModel).screen)
	}
	// Move to Effort (gemini-4-neon-high embeds "high"), cycle right -> switches Model to gemini-4-neon-xhigh without setting conflicting Effort!
	press("down", "right")
	pressKey(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	savedState := state.(harborModel)
	if savedState.screen != "detail" || fixture.sessionID != stopped.ID || fixture.sessionSaved.Model != "gemini-4-neon-xhigh" || fixture.sessionSaved.Effort != "" {
		t.Fatalf("stopped session effort variant switch failed: screen=%s id=%s saved=%+v", savedState.screen, fixture.sessionID, fixture.sessionSaved)
	}
	if !strings.Contains(savedState.View().Content, agyOptionsSaved) {
		t.Fatalf("Details missing saved confirmation banner:\n%s", savedState.View().Content)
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
		Model:           "gemini-3-pro",
		Effort:          "xhigh",
		Mode:            "plan",
		SkipPermissions: true,
		Sandbox:         true,
		AutoCompact:     "80%",
		AdditionalDirs:  []string{"/tmp/shared-docs"},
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
		"Skip approvals",
		"On",
		"Auto compact",
		"80%",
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
		"gemini-3-pro · xhigh · Plan · Skip approvals · Sandbox · compact 80% · +1 dir",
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

func TestAGYModelsCacheAndNewSessionModelPickerSearchAndSizes(t *testing.T) {
	stateRoot := t.TempDir()
	t.Setenv("AGENT_HARBOR_BRIDGE_HOME", stateRoot)

	now := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	models := []agyModelCandidate{
		{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)"},
		{ID: "gemini-4-neon-xhigh", DisplayName: "Gemini 4 Neon (XHigh)"},
		{ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6 (Thinking)"},
		{ID: "gpt-oss-120b-medium", DisplayName: "GPT-OSS 120B (Medium)"},
	}
	saveAGYModelsCache("env-1", "1.5.18", models, now)

	cachePath, err := agyModelsCachePath()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(cachePath)
	if err != nil {
		t.Fatalf("cache file missing: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("cache file mode = %o, want 0600", info.Mode().Perm())
	}

	got, fresh, ok := loadAGYModelsCache("env-1", "1.5.18", now.Add(time.Hour))
	if !ok || !fresh || !reflect.DeepEqual(got, models) {
		t.Fatalf("cache fresh hit mismatch: ok=%v fresh=%v got=%+v", ok, fresh, got)
	}
	if _, _, ok := loadAGYModelsCache("env-other", "1.5.18", now.Add(time.Hour)); ok {
		t.Fatal("cache matched wrong environment ID")
	}
	gotStaleVer, freshVer, okVer := loadAGYModelsCache("env-1", "1.5.19", now.Add(time.Hour))
	if !okVer || freshVer || !reflect.DeepEqual(gotStaleVer, models) {
		t.Fatalf("version change should return stale-but-usable cache: ok=%v fresh=%v got=%+v", okVer, freshVer, gotStaleVer)
	}
	gotStaleTTL, freshTTL, okTTL := loadAGYModelsCache("env-1", "1.5.18", now.Add(agyModelsCacheTTL+time.Minute))
	if !okTTL || freshTTL || !reflect.DeepEqual(gotStaleTTL, models) {
		t.Fatalf("expired TTL should return stale-but-usable cache: ok=%v fresh=%v got=%+v", okTTL, freshTTL, gotStaleTTL)
	}

	// Verify grouped AGY model picker: ←/→ effort cycling, search, Name placeholder, and zero overflow across 5 sizes.
	agyBinding := profileBinding{WorkspaceID: "ws", ProfileID: "prof-agy", Client: agyClient, EnvironmentID: "env-1"}
	fake := &fakeApplicationService{
		ProfileRecords: []profile{{ID: "prof-agy", WorkspaceID: "ws", Name: "Antigravity environment", Kind: profileExisting, Clients: []profileClientHome{{ID: "env-1", Client: agyClient}}}},
	}
	fixture := &agyOptionUIService{
		fakeApplicationService: fake,
		modelChoices:           agyModelChoices{Models: models},
	}
	m := newHarborModel(fixture)
	m.screen = "new-form"
	m.formActive = true
	m.profiles = fake.ProfileRecords
	m.environment.Profile = &agyBinding
	m.environment.AGYVersion = "1.5.18"
	m.draft = sessionDraft{Profile: &agyBinding, Client: agyClient, Connection: "local", Directory: "/tmp/project"}
	m.formFocus = formName

	var state tea.Model = m
	press := func(keys ...string) {
		for _, key := range keys {
			updated, cmd := state.Update(uiKey(key))
			state = settleApp(updated, cmd)
		}
	}
	// Name screen shows Antigravity-specific placeholder.
	press("enter")
	if !strings.Contains(cleanUI(state.View().Content), "Automatic Antigravity title") {
		t.Fatalf("AGY Name screen missing Antigravity placeholder:\n%s", cleanUI(state.View().Content))
	}
	press("esc")

	// Open Model picker, move to Gemini 4 Neon (grouped family), inspect variant bar across 5 sizes.
	cur := state.(harborModel)
	cur.formFocus = formModel
	state = cur
	press("enter", "down")
	for _, size := range [][2]int{{160, 45}, {100, 30}, {80, 24}, {60, 24}, {48, 12}} {
		state, _ = state.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		frame := state.View().Content
		plain := cleanUI(frame)
		if !strings.Contains(plain, "Gemini 4 Neon") || !strings.Contains(plain, "[high]") {
			t.Fatalf("model picker at %v missing grouped family or variant bar:\n%s", size, plain)
		}
		for _, line := range strings.Split(frame, "\n") {
			if ansi.StringWidth(line) > size[0] {
				t.Fatalf("model picker at %v overflow (%d > %d): %q", size, ansi.StringWidth(line), size[0], line)
			}
		}
	}
	state, _ = state.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	// Cycle effort right (high -> xhigh) and press Enter -> applies gemini-4-neon-xhigh!
	press("right", "enter")
	afterVariant := state.(harborModel)
	if afterVariant.screen != "new-form" || afterVariant.draft.AGYOptions == nil || afterVariant.draft.AGYOptions.Model != "gemini-4-neon-xhigh" {
		t.Fatalf("variant cycling selection failed: screen=%s opts=%+v", afterVariant.screen, afterVariant.draft.AGYOptions)
	}

	// Re-open picker -> cursor should restore onto Gemini 4 Neon with [xhigh] selected, then search "claude".
	press("enter")
	if !strings.Contains(cleanUI(state.View().Content), "[xhigh]") {
		t.Fatalf("reopening picker did not restore [xhigh] variant:\n%s", cleanUI(state.View().Content))
	}
	press("/")
	for _, r := range "claude" {
		updated, cmd := state.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		state = settleApp(updated, cmd)
	}
	press("enter", "enter")
	finalModel := state.(harborModel)
	if finalModel.screen != "new-form" || finalModel.draft.AGYOptions == nil || finalModel.draft.AGYOptions.Model != "claude-sonnet-4-6" {
		t.Fatalf("filtered AGY model selection failed: screen=%s opts=%+v", finalModel.screen, finalModel.draft.AGYOptions)
	}
}

type agyRefreshUIService struct {
	*agyOptionUIService
	refreshChoices agyModelChoices
	refreshErr     error
	refreshCalls   int
}

func (s *agyRefreshUIService) RefreshAGYModelChoices(profileBinding, string) (agyModelChoices, error) {
	s.refreshCalls++
	return s.refreshChoices, s.refreshErr
}

func TestGroupAGYModelsAndStaleWhileRevalidate(t *testing.T) {
	real23 := []agyModelCandidate{
		{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)"},
		{ID: "gemini-4-neon-xhigh", DisplayName: "Gemini 4 Neon (XHigh)"},
		{ID: "gemini-4-neon-medium", DisplayName: "Gemini 4 Neon (Medium)"},
		{ID: "gemini-4-neon-low", DisplayName: "Gemini 4 Neon (Low)"},
		{ID: "gemini-4-carbon-medium", DisplayName: "Gemini 4 Carbon (Medium)"},
		{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)"},
		{ID: "gemini-4-carbon-low", DisplayName: "Gemini 4 Carbon (Low)"},
		{ID: "gemini-4-argon-medium", DisplayName: "Gemini 4 Argon (Medium)"},
		{ID: "gemini-4-argon-high", DisplayName: "Gemini 4 Argon (High)"},
		{ID: "gemini-4-argon-low", DisplayName: "Gemini 4 Argon (Low)"},
		{ID: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen (High)"},
		{ID: "gemini-4-hydrogen-xhigh", DisplayName: "Gemini 4 Hydrogen (XHigh)"},
		{ID: "gemini-4-hydrogen-medium", DisplayName: "Gemini 4 Hydrogen (Medium)"},
		{ID: "gemini-4-hydrogen-low", DisplayName: "Gemini 4 Hydrogen (Low)"},
		{ID: "gemini-pro-orchestrator-neon", DisplayName: "Orchestrator (Neon)"},
		{ID: "gemini-pro-orchestrator", DisplayName: "Orchestrator (Carbon)"},
		{ID: "gemini-pro-orchestrator-argon", DisplayName: "Orchestrator (Argon)"},
		{ID: "gemini-3.8-flash-high", DisplayName: "Gemini 3.8 Flash (High)"},
		{ID: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash (Medium)"},
		{ID: "gemini-3.8-flash-low", DisplayName: "Gemini 3.8 Flash (Low)"},
		{ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6 (Thinking)"},
		{ID: "claude-opus-4-6-thinking", DisplayName: "Claude Opus 4.6 (Thinking)"},
		{ID: "gpt-oss-120b-medium", DisplayName: "GPT-OSS 120B (Medium)"},
	}
	families := groupAGYModels(real23)
	if len(families) != 9 {
		t.Fatalf("expected 9 families from 23 models, got %d: %+v", len(families), families)
	}
	// Gemini 4 Neon sorted low/medium/high/xhigh with default=high (index 2).
	neon := families[0]
	if neon.Name != "Gemini 4 Neon" || neon.VariantKind != "Effort" || neon.DefaultVariant != 2 {
		t.Fatalf("unexpected Neon family: %+v", neon)
	}
	wantNeonLabels := []string{"low", "medium", "high", "xhigh"}
	for i, want := range wantNeonLabels {
		if neon.Variants[i].Label != want {
			t.Fatalf("Neon variant[%d] = %q, want %q", i, neon.Variants[i].Label, want)
		}
	}
	// Orchestrator grouped into 3 variants: Neon, Carbon, Argon.
	orch := families[4]
	if orch.Name != "Orchestrator" || orch.VariantKind != "Variant" || len(orch.Variants) != 3 {
		t.Fatalf("unexpected Orchestrator family: %+v", orch)
	}
	// Singletons preserved intact (including GPT-OSS 120B (Medium) which has only 1 variant).
	if families[6].Name != "Claude Sonnet 4.6 (Thinking)" || families[7].Name != "Claude Opus 4.6 (Thinking)" || families[8].Name != "GPT-OSS 120B (Medium)" {
		t.Fatalf("unexpected singletons: %+v", families[6:])
	}

	// Stale-while-revalidate: stale cache renders immediately and triggers silent background refresh;
	// if background refresh fails, cached models must remain intact (never blanked out).
	agyBinding := profileBinding{WorkspaceID: "ws", ProfileID: "prof-agy", Client: agyClient, EnvironmentID: "env-swr"}
	fake := &fakeApplicationService{
		ProfileRecords: []profile{{ID: "prof-agy", WorkspaceID: "ws", Name: "Antigravity environment", Kind: profileExisting, Clients: []profileClientHome{{ID: "env-swr", Client: agyClient}}}},
	}
	baseSvc := &agyOptionUIService{
		fakeApplicationService: fake,
		modelChoices: agyModelChoices{
			Models: real23[:4],
			Stale:  true,
		},
	}
	refreshSvc := &agyRefreshUIService{
		agyOptionUIService: baseSvc,
		refreshChoices:     agyModelChoices{Notice: "agy models timed out; Inherited or Custom model ID is available."},
	}
	m := newHarborModel(refreshSvc)
	m.width, m.height = 100, 30
	m.screen = "new-form"
	m.formActive = true
	m.profiles = fake.ProfileRecords
	m.environment.Profile = &agyBinding
	m.draft = sessionDraft{Profile: &agyBinding, Client: agyClient, Connection: "local", Directory: "/tmp/project"}
	m.formFocus = formModel

	// Step 1: open Model picker -> runs initial cached fetch (stale=true).
	updated, cmd := m.Update(uiKey("enter"))
	if cmd == nil {
		t.Fatal("expected initial AGY models fetch cmd")
	}
	// Deliver stale cache response WITHOUT running background refresh yet: models must already be visible AND loading=true!
	staleMsg := cmd()
	updated, bgCmd := updated.Update(staleMsg)
	mid := updated.(harborModel)
	if len(mid.agyModels) != 4 || !mid.agyModelsLoading || bgCmd == nil {
		t.Fatalf("stale cache should show models immediately and kick off background refresh: len=%d loading=%v bgCmd=%v", len(mid.agyModels), mid.agyModelsLoading, bgCmd != nil)
	}
	if !strings.Contains(cleanUI(mid.View().Content), "Refreshing models in background") {
		t.Fatalf("expected subtle background refresh indicator while showing cached models:\n%s", cleanUI(mid.View().Content))
	}
	// Step 2: deliver failed/empty background refresh -> cached models MUST remain intact and no noisy error notice overrides UI.
	updated, _ = updated.Update(bgCmd())
	afterFail := updated.(harborModel)
	if refreshSvc.refreshCalls != 1 || len(afterFail.agyModels) != 4 || afterFail.agyModelsLoading || afterFail.agyModelsNotice != "" {
		t.Fatalf("failed background refresh should preserve cached models silently: calls=%d len=%d loading=%v notice=%q", refreshSvc.refreshCalls, len(afterFail.agyModels), afterFail.agyModelsLoading, afterFail.agyModelsNotice)
	}
	// Step 3: manual refresh (`r`) with fresh models updates the list smoothly.
	refreshSvc.refreshChoices = agyModelChoices{Models: real23}
	updated, manualCmd := updated.Update(uiKey("r"))
	duringManual := updated.(harborModel)
	if len(duringManual.agyModels) != 4 || !duringManual.agyModelsLoading || manualCmd == nil {
		t.Fatalf("manual refresh should keep existing models visible while loading: len=%d loading=%v", len(duringManual.agyModels), duringManual.agyModelsLoading)
	}
	updated, _ = updated.Update(manualCmd())
	afterManual := updated.(harborModel)
	if refreshSvc.refreshCalls != 2 || len(afterManual.agyModels) != 23 || afterManual.agyModelsLoading {
		t.Fatalf("manual refresh did not update models: calls=%d len=%d loading=%v", refreshSvc.refreshCalls, len(afterManual.agyModels), afterManual.agyModelsLoading)
	}
	// Verify rendered view with all 23 real models grouped into 9 families (Neon + Orchestrator).
	updated, _ = afterManual.Update(uiKey("down")) // Gemini 4 Neon
	neonRaw := ansi.Strip(updated.View().Content)
	if !strings.Contains(neonRaw, "Gemini 4 Neon") || !strings.Contains(neonRaw, "[high]") || !strings.Contains(neonRaw, "--model gemini-4-neon-high") {
		t.Fatalf("grouped Neon view missing expected elements:\n%s", neonRaw)
	}
	t.Logf("RENDERED NEON (100x30):\n%s", neonRaw)
	for i := 0; i < 4; i++ {
		updated, _ = updated.Update(uiKey("down"))
	}
	orchRaw := ansi.Strip(updated.View().Content)
	if !strings.Contains(orchRaw, "Orchestrator") || !strings.Contains(orchRaw, "[Neon]") || !strings.Contains(orchRaw, "--model gemini-pro-orchestrator-neon") {
		t.Fatalf("grouped Orchestrator view missing expected elements:\n%s", orchRaw)
	}
	t.Logf("RENDERED ORCHESTRATOR (100x30):\n%s", orchRaw)
}
