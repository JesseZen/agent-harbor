package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Opt-in E2E for a locally installed Claude executable. Run in an empty,
// network-isolated test account. Only loopback synthetic replies are used.
// The launcher adapter captures what Harbor actually supplied, and appends the
// print/JSON framing needed to observe permissionMode without a human terminal.
func TestClaudeOptionsNativeLoopback(t *testing.T) {
	bin := os.Getenv("AH_TEST_CLAUDE_OPTIONS_BINARY")
	if bin == "" {
		t.Skip("set AH_TEST_CLAUDE_OPTIONS_BINARY in an isolated CNB fixture")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("expected absolute path to stock Claude Code")
	}
	f := newClaudeStageFixture(t)
	const marker = "options-fixture-ok"
	var lock sync.Mutex
	var efforts []string
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/count_tokens") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"input_tokens":8}`)
			return
		}
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Model        string
			Stream       bool
			OutputConfig struct{ Effort string } `json:"output_config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid fixture request", 400)
			return
		}
		lock.Lock()
		efforts = append(efforts, req.OutputConfig.Effort)
		lock.Unlock()
		base := map[string]any{"id": "msg_options_fixture", "role": "assistant", "type": "message", "model": req.Model, "usage": map[string]int{"input_tokens": 8, "output_tokens": 1}}
		if !req.Stream {
			base["content"] = []any{map[string]any{"type": "text", "text": marker}}
			base["stop_reason"] = "end_turn"
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(base)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		ev := func(kind string, data map[string]any) {
			data["type"] = kind
			b, _ := json.Marshal(data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		}
		base["content"] = []any{}
		base["stop_reason"] = nil
		ev("message_start", map[string]any{"message": base})
		ev("content_block_start", map[string]any{"index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
		ev("content_block_delta", map[string]any{"index": 0, "delta": map[string]string{"type": "text_delta", "text": marker}})
		ev("content_block_stop", map[string]any{"index": 0})
		ev("message_delta", map[string]any{"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 1}})
		ev("message_stop", map[string]any{})
	}))
	defer local.Close()
	t.Setenv("ANTHROPIC_API_KEY", "synthetic-options-loopback")
	t.Setenv("ANTHROPIC_BASE_URL", local.URL)
	t.Setenv("ANTHROPIC_MODEL", "claude-opus-4-6")
	for _, key := range []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "DISABLE_TELEMETRY", "DISABLE_AUTOUPDATER"} {
		t.Setenv(key, "1")
	}
	wrapper := `#!/bin/sh
case "$1" in
--effort)
  printf '%s\n' "$@" > "$HOME/options.argv"
  exec ` + shellQuote(bin) + ` "$@" --print --verbose --output-format stream-json --tools "" --no-session-persistence 'Reply options-fixture-ok.' > "$HOME/native-output.jsonl";;
*) exec ` + shellQuote(bin) + ` "$@";;
esac`
	writeClaudeFixture(t, filepath.Join(f.bin, "claude"), wrapper)
	profile := f.createProfile(t)
	cli := f.cli(t)
	out, err := cli.command("new", "--client", "claude", "--profile", profile.ProfileID, "--dir", f.project, "--recovery-setup", "skip", "--effort", "high", "--permission-mode", "plan", "--yes")
	if err != nil {
		t.Fatalf("actual client launch: %v %s", err, out)
	}
	argv, err := os.ReadFile(filepath.Join(f.root, "options.argv"))
	if err != nil || string(argv) != "--effort\nhigh\n--permission-mode\nplan\n" {
		t.Fatalf("Harbor argv %q: %v", argv, err)
	}
	output, err := os.Open(filepath.Join(f.root, "native-output.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	mode, reply := "", ""
	sc := bufio.NewScanner(output)
	sc.Buffer(make([]byte, 8192), 1<<20)
	for sc.Scan() {
		var event struct{ Type, Subtype, PermissionMode, Result string }
		if json.Unmarshal(sc.Bytes(), &event) != nil {
			continue
		}
		if event.Type == "system" && event.Subtype == "init" {
			mode = event.PermissionMode
		}
		if event.Type == "result" {
			reply = event.Result
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	lock.Lock()
	defer lock.Unlock()
	if mode != "plan" || !strings.Contains(reply, marker) {
		t.Fatalf("native init mode=%q result=%q, request efforts=%q", mode, reply, efforts)
	}
	found := false
	for _, e := range efforts {
		if e == "high" {
			found = true
		}
	}
	if !found {
		t.Fatalf("upstream did not receive high effort (native mode %q, observed %q)", mode, efforts)
	}
	t.Logf("Compiled Harbor → actual Claude Code → loopback: argv=[--effort high --permission-mode plan], native init permissionMode=%s, requested effort=%v, synthetic result=%q", mode, efforts, reply)
}

// Isolated, interactive Bubble Tea entry point for terminal replay. Starts on
// the real New session page, with a synthetic client/profile fixture only.
func TestClaudeOptionsTerminalFixture(t *testing.T) {
	if os.Getenv("AH_TEST_CLAUDE_OPTIONS_TUI") != "1" {
		t.Skip("isolated PTY walkthrough")
	}
	f, b, _ := claudeTUIFixture(t)
	m := newHarborModel(f)
	m.environment = *f.Env
	m.profiles = f.ProfileRecords
	m.formActive = true
	m.formPane = "left"
	m.formFocus = formOptions
	m.screen = "new-form"
	m.draft = sessionDraft{Client: claudeClient, Directory: f.Env.Directory, Connection: "local", Profile: &b}
	runWalkthrough(t, m)
}
