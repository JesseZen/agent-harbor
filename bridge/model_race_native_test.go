package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Ikaleio/dubias/sdk/go"
)

const raceCredentialSentinel = "fixture-private-credential"

func raceFixtureWrite(t *testing.T, path, text string, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func raceFixtureCLI(t *testing.T, script string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "client")
	raceFixtureWrite(t, binary, "#!/bin/sh\nset -eu\n"+script, 0700)
	return binary
}

func raceFixtureProfiles(t *testing.T) []profile {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	h := harborService{}
	var profiles []profile
	for _, req := range []profileCreateRequest{
		{Name: "coding", Kind: profileIsolated, Client: "codex"},
		{Name: "parallel", Kind: profileIsolated},
	} {
		p, err := h.CreateProfile(req)
		if err != nil {
			t.Fatal(err)
		}
		profiles = append(profiles, p)
		raceFixtureWrite(t, filepath.Join(p.Clients[0].Home, "auth.json"), `{"token":"`+raceCredentialSentinel+"-"+p.Name+`"}`, 0600)
		raceFixtureWrite(t, filepath.Join(p.Clients[0].Home, "models_cache.json"),
			`{"models":[{"slug":"gpt-fixture","visibility":"list","supported_reasoning_levels":[{"effort":"high"}]},{"slug":"hidden","visibility":"hide"},{"slug":"relay/model","visibility":"list"}]}`, 0600)
	}
	p, err := h.ensureAGYProfile()
	if err != nil {
		t.Fatal(err)
	}
	return append(profiles, p)
}

func TestModelRaceNativeDiscoveryProfileIdentityAndDefaultClaude(t *testing.T) {
	race := raceTestRunner(t, "")
	profiles := raceFixtureProfiles(t)
	race.nativeBinary = func(profileClientEnvironment) (string, error) { return "/fixture", nil }
	h := harborService{}
	shared := filepath.Join(os.Getenv("HOME"), ".claude")
	if err := os.Mkdir(shared, 0700); err != nil {
		t.Fatal(err)
	}
	root, _ := bridgeHome()
	registry := filepath.Join(root, "profiles.json")
	before, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := race.nativeTargets(context.Background(), "")
	if err != nil || len(targets) != 5 {
		t.Fatalf("expected four registered targets and shared Claude, got %d (%v)", len(targets), err)
	}
	if after, err := os.ReadFile(registry); err != nil || string(after) != string(before) {
		t.Fatal("target discovery changed the Profile registry")
	}
	first := targets[0]
	models, err := first.catalog(context.Background())
	if err != nil || len(models) != 1 || models[0].ID != "gpt-fixture" || !slices.Equal(models[0].SupportedEfforts, []string{"high"}) {
		t.Fatalf("unexpected Codex catalog %+v (%v)", models, err)
	}
	if targets[4].ref.Label != "Claude · Default (shared)" {
		t.Fatalf("unexpected default label: %s", targets[4].ref.Label)
	}
	if _, err := h.CreateProfile(profileCreateRequest{Name: "Registered", Kind: profileExisting, Client: claudeClient, ExistingHome: shared}); err != nil {
		t.Fatal(err)
	}
	targets, err = race.nativeTargets(context.Background(), "")
	if err != nil || len(targets) != 5 || targets[4].ref.Label != "Claude · Registered" {
		t.Fatalf("registered Claude duplicated shared target: %d (%v)", len(targets), err)
	}
	binding, _ := bindingOf(profiles[0], "codex")
	if err := h.RenameProfile(binding, "renamed"); err != nil {
		t.Fatal(err)
	}
	renamed, err := race.resolveNativeTarget(context.Background(), first.ref.ID)
	if err != nil || renamed.ref.ID != first.ref.ID || renamed.ref.Identity != first.ref.Identity || renamed.ref.Label != "Codex · renamed" {
		t.Fatalf("renaming changed target identity: %+v (%v)", renamed.ref, err)
	}

	original := first.env.Home
	if err := os.Rename(original, original+"-replaced"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(original, 0700); err != nil {
		t.Fatal(err)
	}
	identity, err := profileDirectory(original, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := withProfiles(false, func(registry *profileRegistry) (bool, error) {
		registry.Profiles[0].Clients[0].HomeIdentity = identity
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	rebound, err := race.resolveNativeTarget(context.Background(), first.ref.ID)
	if err != nil || rebound.ref.ID != first.ref.ID || rebound.ref.Identity == first.ref.Identity {
		t.Fatalf("rebinding did not change target identity: %+v (%v)", rebound.ref, err)
	}
	if _, _, _, err := race.prepareTarget(context.Background(), first.ref); err == nil || !strings.Contains(err.Error(), "Native Profile changed") {
		t.Fatalf("expected old selection to be rejected: %v", err)
	}
}

func TestModelRaceNativeCodexConcurrentProfileIsolation(t *testing.T) {
	race := raceTestRunner(t, "")
	profiles := raceFixtureProfiles(t)
	capture := t.TempDir()
	t.Setenv("RACE_CAPTURE", capture)
	t.Setenv("OPENAI_API_KEY", raceCredentialSentinel)
	t.Setenv("OPENAI_BASE_URL", "https://fixture.invalid")
	t.Setenv("CODEX_API_KEY", raceCredentialSentinel)
	t.Setenv("CHATGPT_BASE_URL", "https://fixture.invalid")
	binary := raceFixtureCLI(t, `
test "$#" -eq 13
test "$1|$2|$3|$4|$5|$6|$7|$8|$9" = 'exec|--ephemeral|--skip-git-repo-check|--ignore-user-config|--ignore-rules|--sandbox|read-only|--json|-m'
model=${10}
test "${11}|${12}|${13}" = '-c|model_reasoning_effort="high"|-'
test -z "${OPENAI_API_KEY-}${OPENAI_BASE_URL-}${CODEX_API_KEY-}${CHATGPT_BASE_URL-}"
test "$CODEX_HOME" = "$PWD"
test "$CODEX_SQLITE_HOME" = "$PWD"
test "$TMPDIR" = "$PWD"
test "$XDG_RUNTIME_DIR" = "$PWD"
test "$(cat "$CODEX_HOME/auth.json")" = '{"token":"fixture-private-credential-'"$model"'"}'
test -n "$(cat)"
printf '%s\n' "$CODEX_HOME" > "$RACE_CAPTURE/$model"
printf 'runtime write' > "$CODEX_HOME/runtime-test"
while [ ! -f "$RACE_CAPTURE/coding" ] || [ ! -f "$RACE_CAPTURE/parallel" ]; do sleep 0.02; done
printf 'fixture-private-credential\n' >&2
printf '{"type":"item.completed","item":{"type":"agent_message","text":"answer %s"}}\n{"type":"turn.completed"}\n' "$model"
`)
	// exec plus its flags, model, the config pair, and stdin marker.
	snapshot := func(root string) map[string]string {
		t.Helper()
		out := map[string]string{}
		if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			var data []byte
			if !entry.IsDir() {
				data, err = os.ReadFile(path)
			}
			out[path] = fmt.Sprint(info.Mode(), " ", info.ModTime().UnixNano(), " ", string(data))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	root := filepath.Dir(filepath.Dir(profiles[0].Clients[0].Home))
	before := snapshot(root)
	race.nativeBinary = func(profileClientEnvironment) (string, error) { return binary, nil }
	targets, err := race.nativeTargets(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	for _, target := range targets {
		if target.ref.Client != "codex" {
			continue
		}
		workers.Go(func() {
			name := target.env.ProfileName
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var output string
			route, warning, err := target.probe(ctx, modelRaceSlot{Model: name, Effort: "high"}, lmfpd.Challenge{Prompt: "fixture"}, func(text string) { output = text })
			if err != nil || warning != "" || output != "answer "+name || route.Model != name {
				t.Errorf("Codex isolation probe failed for %s: output=%q warning=%q err=%v", name, output, warning, err)
			}
		})
	}
	workers.Wait()
	for _, name := range []string{"coding", "parallel"} {
		dir, err := os.ReadFile(filepath.Join(capture, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(strings.TrimSpace(string(dir))); !os.IsNotExist(err) {
			t.Fatalf("Codex temporary directory still exists: %v", err)
		}
	}
	if !reflect.DeepEqual(before, snapshot(root)) {
		t.Fatal("Codex probes changed a registered Profile directory")
	}
}

func TestModelRaceNativeClaudeStreamingAndRedaction(t *testing.T) {
	config := t.TempDir()
	base := `
test "$CLAUDE_CONFIG_DIR" = "$RACE_CONFIG"
test -z "${ANTHROPIC_API_KEY-}${ANTHROPIC_AUTH_TOKEN-}${ANTHROPIC_BASE_URL-}${CLAUDE_CODE_USE_VERTEX-}${CLAUDE_CODE_OAUTH_TOKEN-}"
test "$#" -eq 14
test "$1|$2|$3|$4|$5|$6|$7|$8|$9" = '-p|--output-format|stream-json|--verbose|--include-partial-messages|--no-session-persistence|--tools||--system-prompt'
test "${10}|${11}|${12}|${13}|${14}" = '|--model|sonnet|--effort|high'
test "$(cat)" = 'fixture prompt'
printf '%s\n' fixture-private-credential >&2
printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hello"}}}'
`
	t.Setenv("RACE_CONFIG", config)
	t.Setenv("ANTHROPIC_API_KEY", raceCredentialSentinel)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", raceCredentialSentinel)
	t.Setenv("ANTHROPIC_BASE_URL", "https://fixture.invalid")
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "1")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", raceCredentialSentinel)
	for _, test := range []struct{ name, script, problem string }{
		{"success", `printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"Hello world"}'`, ""},
		{"is_error", `printf '%s\n' '{"type":"result","subtype":"success","is_error":true,"result":"fixture-private-credential"}'`, "failed result"},
		{"missing_result", "", "without a complete text result"},
		{"nonzero_exit", `printf '%s\n' '{"type":"result","subtype":"success","result":"Hello world"}'; exit 7`, "status 7"},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := modelRaceNativeTarget{
				ref: modelRaceTargetRef{Client: claudeClient}, binary: raceFixtureCLI(t, base+test.script+"\n"),
				env: profileClientEnvironment{Home: config, Environment: os.Environ()},
			}
			var chunks []string
			_, _, err := target.probe(context.Background(), modelRaceSlot{Model: "sonnet", Effort: "high"},
				lmfpd.Challenge{Prompt: "fixture prompt"}, func(text string) { chunks = append(chunks, text) })
			if strings.Contains(fmt.Sprint(err, chunks), raceCredentialSentinel) {
				t.Fatal("Claude diagnostics exposed a credential sentinel")
			}
			if test.problem == "" {
				if err != nil || !slices.Equal(chunks, []string{"Hello", "Hello world"}) {
					t.Fatalf("Claude stream/terminal mismatch: %q (%v)", chunks, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.problem) {
				t.Fatalf("wanted %q, got %v", test.problem, err)
			}
		})
	}
	raceFixtureWrite(t, filepath.Join(config, "settings.json"), `{"env":{"ANTHROPIC_BASE_URL":"https://fixture-private-credential.invalid"}}`, 0600)
	if err := checkRaceClaudeSettings(t.TempDir(), config); err == nil || strings.Contains(err.Error(), raceCredentialSentinel) {
		t.Fatal("Claude gateway settings were accepted or leaked")
	}
}

func TestModelRaceNativeAGYCatalogStreamAndCleanup(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "cleaned")
	t.Setenv("RACE_CAPTURE", capture)
	target := modelRaceNativeTarget{
		ref: modelRaceTargetRef{Client: agyClient}, env: profileClientEnvironment{Environment: os.Environ()},
		binary: raceFixtureCLI(t, `
case "$1" in
  models) printf '%s\n' '[{"id":"gemini-4-neon-low"},{"id":"gemini-4-neon-high"}]'; exit ;;
  conversations)
    test "$#" -eq 4
    test "$2|$3|$4" = 'clean|--yes|race-id'
    test -f cwd-marker
    printf '%s\n' "$*" > "$RACE_CAPTURE"
    exit ;;
esac
test "$#" -eq 7
test "$*" = '-p fixture prompt --output-format stream-json --disable-slash-commands --model gemini-4-neon-low'
test -z "$(ls -A)"
touch cwd-marker
printf '%s\n' '{"event":"init","conversation_id":"race-id","init":{}}'
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"Hello"}}'
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"Hello AGY"}}'
`),
	}
	models, err := target.catalog(context.Background())
	if err != nil || len(models) != 2 || models[0].ID != "gemini-4-neon-low" || models[1].ID != "gemini-4-neon-high" || len(models[0].SupportedEfforts) != 0 {
		t.Fatalf("unexpected AGY model catalog: %+v (%v)", models, err)
	}
	var chunks []string
	_, warning, err := target.probe(context.Background(), modelRaceSlot{Model: models[0].ID},
		lmfpd.Challenge{Prompt: "fixture prompt"}, func(text string) { chunks = append(chunks, text) })
	if err != nil || warning != "" || !slices.Equal(chunks, []string{"Hello", "Hello AGY"}) {
		t.Fatalf("unexpected AGY stream: %q warning=%q err=%v", chunks, warning, err)
	}
	cleaned, err := os.ReadFile(capture)
	if err != nil || string(cleaned) != "conversations clean --yes race-id\n" {
		t.Fatalf("unexpected AGY cleanup: %q (%v)", cleaned, err)
	}
}

func TestModelRaceNativeAGYCancellationReapsProcessGroup(t *testing.T) {
	for _, id := range []string{"race-id", "--all"} {
		t.Run(id, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("RACE_CAPTURE", base)
			target := modelRaceNativeTarget{
				ref: modelRaceTargetRef{Client: agyClient}, env: profileClientEnvironment{Environment: os.Environ()},
				binary: raceFixtureCLI(t, `
if [ "$1" = conversations ]; then
  printf '%s\n' "$*" > "$RACE_CAPTURE/clean"
  exit
fi
sleep 30 &
printf '%s %s\n' "$$" "$!" > "$RACE_CAPTURE/pids"
printf '%s\n' '{"event":"init","conversation_id":"`+id+`"}'
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"partial"}}'
wait
`),
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, warning, err := target.probe(ctx, modelRaceSlot{Model: "model"}, lmfpd.Challenge{Prompt: "test"}, func(string) { cancel() })
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected callback to cancel the process group, got %v", err)
			}
			clean, cleanErr := os.ReadFile(filepath.Join(base, "clean"))
			if id == "race-id" {
				if warning != "" || cleanErr != nil || string(clean) != "conversations clean --yes race-id\n" {
					t.Fatalf("cancellation after ID did not clean precisely: %q %q %v", warning, clean, cleanErr)
				}
			} else if !strings.Contains(warning, "cleanup unconfirmed") || !os.IsNotExist(cleanErr) {
				t.Fatalf("invalid option-shaped ID reached cleanup: %q %q %v", warning, clean, cleanErr)
			}
			pids, err := os.ReadFile(filepath.Join(base, "pids"))
			if err != nil {
				t.Fatal(err)
			}
			for _, raw := range strings.Fields(string(pids)) {
				pid, err := strconv.Atoi(raw)
				if err != nil {
					t.Fatal(err)
				}
				deadline := time.Now().Add(time.Second)
				for syscall.Kill(pid, 0) == nil {
					state, err := exec.Command("ps", "-o", "stat=", "-p", raw).Output()
					if err != nil || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("process %d still running after cancellation: %s", pid, state)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		})
	}
}
