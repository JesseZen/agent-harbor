package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ikaleio/dubias/sdk/go"
)

type modelRaceCLIEvent struct {
	Type, Subtype string
	IsError       bool `json:"is_error"`
	Item          struct{ Type, Text string }
	Event         struct {
		Type  string
		Delta struct{ Type, Text string }
	}
	Result json.RawMessage
}

type modelRaceAGYEvent struct {
	Event          string
	ConversationID string `json:"conversation_id"`
	StepUpdate     struct {
		StepType  string `json:"step_type"`
		TextDelta string `json:"text_delta"`
	} `json:"step_update"`
	Result struct{ Status, Response string }
}

func (t modelRaceNativeTarget) probe(ctx context.Context, slot modelRaceSlot, challenge lmfpd.Challenge, update func(string)) (modelRaceRoute, string, error) {
	route := modelRaceRoute{Model: slot.Model, Effort: slot.Effort, finishedAt: time.Now()}
	dir, err := os.MkdirTemp("", "harbor-race-")
	if err != nil {
		return route, "", errors.New("could not create a private Native Race directory")
	}
	defer os.RemoveAll(dir)

	env := t.env.Environment
	prompt := challenge.Prompt
	var args []string
	switch t.ref.Client {
	case "codex":
		env, err = raceCodexEnvironment(t.env, dir)
		args = []string{"exec", "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules", "--sandbox", "read-only", "--json", "-m", slot.Model}
		if slot.Effort != "" {
			args = append(args, "-c", "model_reasoning_effort="+strconv.Quote(slot.Effort))
		}
		args = append(args, "-")
	case claudeClient:
		err = checkRaceClaudeSettings(dir, t.env.Home)
		env = raceCLIEnvironment(env, claudeRaceOverride, map[string]*string{"CLAUDE_CONFIG_DIR": &t.env.Home})
		args = []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--no-session-persistence", "--tools", "", "--system-prompt", "", "--model", slot.Model}
		if slot.Effort != "" {
			args = append(args, "--effort", slot.Effort)
		}
	case agyClient:
		err = checkAGYDirectConnection(dir, env)
		args = []string{"-p", prompt, "--output-format", "stream-json", "--disable-slash-commands", "--model", slot.Model}
		if strings.HasPrefix(prompt, "-") {
			args = append([]string{"--prompt=" + prompt}, args[2:]...)
		}
		prompt = ""
	}
	if err != nil {
		return route, "", err
	}

	var output, conversation string
	var terminal bool
	publish := func(text string) error {
		if len(text) > modelRaceResponseLimit {
			return errors.New("Native CLI response exceeded the Race output limit")
		}
		output = text
		update(text)
		return nil
	}
	err = runModelRaceCLI(ctx, t.binary, dir, env, prompt, args, func(line string) error {
		if t.ref.Client == agyClient {
			var e modelRaceAGYEvent
			if json.Unmarshal([]byte(line), &e) != nil {
				return nil
			}
			switch e.Event {
			case "init":
				if conversation == "" && validAGYAnnotationID(e.ConversationID) && !strings.HasPrefix(e.ConversationID, "-") {
					conversation = e.ConversationID
				}
			case "step_update":
				if e.StepUpdate.StepType == "agent_response" {
					return publish(output + e.StepUpdate.TextDelta)
				}
			case "result":
				if e.Result.Status != "SUCCESS" {
					return errors.New("AGY reported a failed result; check the Profile login and model")
				}
				terminal = true
				if e.Result.Response != "" {
					return publish(e.Result.Response)
				}
			}
			return nil
		}
		var e modelRaceCLIEvent
		if json.Unmarshal([]byte(line), &e) != nil {
			// Client diagnostics and progress can share stdout with JSONL.
			return nil
		}
		switch t.ref.Client {
		case "codex":
			switch {
			case e.Type == "error" || e.Type == "turn.failed":
				return errors.New("Codex reported a failed turn; check the Profile login and model")
			case e.Type == "item.completed" && e.Item.Type == "agent_message":
				if e.Item.Text != "" {
					terminal = true
					return publish(e.Item.Text)
				}
			}
		case claudeClient:
			switch e.Type {
			case "stream_event":
				if e.Event.Type == "content_block_delta" && e.Event.Delta.Type == "text_delta" {
					return publish(output + e.Event.Delta.Text)
				}
			case "result":
				if e.IsError || e.Subtype != "success" {
					return errors.New("Claude reported a failed result; check the Profile login, model and effort")
				}
				var final string
				if json.Unmarshal(e.Result, &final) != nil {
					return errors.New("Claude returned an invalid result")
				}
				terminal = true
				if final != "" {
					return publish(final)
				}
			}
		}
		return nil
	})

	route.finishedAt = time.Now()
	var warning string
	if t.ref.Client == agyClient {
		if conversation == "" {
			warning = "AGY cleanup unconfirmed because no conversation ID was received."
		} else {
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			cleanErr := runModelRaceCLI(cleanup, t.binary, dir, env, "", []string{"conversations", "clean", "--yes", conversation}, nil)
			cancel()
			if cleanErr != nil {
				warning = "AGY could not clean up this probe’s conversation."
			}
		}
	}
	if err == nil && (!terminal || strings.TrimSpace(output) == "") {
		err = errors.New("Native CLI exited without a complete text result")
	}
	return route, warning, err
}

func raceCodexEnvironment(env profileClientEnvironment, dir string) ([]string, error) {
	data, _, err := readCodexAccountFile(filepath.Join(env.Home, "auth.json"), false)
	if err != nil || len(data) == 0 {
		return nil, errors.New("could not read the Codex Profile auth.json; check the Profile login")
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), data, 0600); err != nil {
		return nil, errors.New("could not stage the Codex Profile login")
	}
	return raceCLIEnvironment(env.Environment, func(key string) bool {
		return strings.HasPrefix(key, "CODEX_") || strings.HasPrefix(key, "OPENAI_") || strings.HasPrefix(key, "CHATGPT_")
	}, map[string]*string{"CODEX_HOME": &dir, "CODEX_SQLITE_HOME": &dir, "TMPDIR": &dir, "XDG_RUNTIME_DIR": &dir}), nil
}

func raceCLIEnvironment(env []string, blocked func(string) bool, updates map[string]*string) []string {
	for _, pair := range env {
		key, _, _ := strings.Cut(pair, "=")
		if _, bound := updates[key]; bound {
			continue
		}
		if strings.EqualFold(key, "AGENT_HARBOR_MAGPIE_KEY") || blocked(key) {
			updates[key] = nil
		}
	}
	return replaceEnvironment(env, updates)
}

func claudeRaceOverride(key string) bool {
	return key != "CLAUDE_CONFIG_DIR" && (isolatedClaudeVariable(key) ||
		strings.HasPrefix(key, "CLAUDE_CODE_AWS_") || strings.HasPrefix(key, "CLAUDE_CODE_VERTEX_") ||
		strings.HasPrefix(key, "CLAUDE_CODE_BEDROCK_") || strings.HasPrefix(key, "CLAUDE_CODE_FOUNDRY_"))
}

func raceClaudeSettingsOverride(key string) bool {
	switch key {
	case "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS", "CLAUDE_CONFIG_DIR",
		"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
		"CLAUDE_CODE_USE_FOUNDRY", "AGENT_HARBOR_MAGPIE_KEY":
		return true
	}
	return strings.HasSuffix(key, "_BASE_URL") &&
		(strings.HasPrefix(key, "ANTHROPIC_") || strings.HasPrefix(key, "CLAUDE_CODE_"))
}

func checkRaceClaudeSettings(project, config string) error {
	paths := claudeSettingsPaths(project, config)
	managed := "/etc/claude-code"
	if runtime.GOOS == "darwin" {
		managed = "/Library/Application Support/ClaudeCode"
	}
	dropins, _ := filepath.Glob(filepath.Join(managed, "managed-settings.d", "*.json"))
	paths = append(paths, filepath.Join(managed, "managed-settings.json"))
	paths = append(paths, dropins...)
	for _, path := range paths {
		var settings struct {
			Env                                                 map[string]any
			APIKeyHelper                                        string
			AWSAuthRefresh, AWSCredentialExport, GCPAuthRefresh string
		}
		if err := readClaudeSettings(path, &settings); err != nil {
			return errors.New("could not safely inspect Claude settings for Native Race")
		}
		if settings.APIKeyHelper != "" || settings.AWSAuthRefresh != "" || settings.AWSCredentialExport != "" || settings.GCPAuthRefresh != "" {
			return errors.New("Claude settings select third-party credentials; choose an official Native Profile")
		}
		for key, value := range settings.Env {
			if raceClaudeSettingsOverride(key) && value != nil && value != "" && value != false && value != "0" {
				return errors.New("Claude settings override the official provider or credentials; choose an official Native Profile")
			}
		}
	}
	return nil
}

func validateRaceNativeSlot(client string, slot modelRaceSlot) error {
	if slot.MaxOutputTokens != 0 {
		return errors.New("Native CLI targets do not support max_output_tokens")
	}
	if !validAGYModelID(slot.Model) {
		return errors.New("enter a valid Native CLI model ID")
	}
	if slot.Effort == "" {
		return nil
	}
	switch client {
	case agyClient:
		return errors.New("AGY effort is part of the model ID")
	case "codex":
		if slices.Contains(codexEfforts, slot.Effort) {
			return nil
		}
	case claudeClient:
		if slices.Contains(raceClaudeEfforts, slot.Effort) {
			return nil
		}
	}
	return errors.New("unsupported Native CLI reasoning effort")
}

func (t modelRaceNativeTarget) agyCatalog(ctx context.Context) ([]catalogModel, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "harbor-race-")
	if err != nil {
		return nil, errors.New("could not create a private Native Race directory")
	}
	defer os.RemoveAll(dir)
	if err := checkAGYDirectConnection(dir, t.env.Environment); err != nil {
		return nil, err
	}
	var output strings.Builder
	if err := runModelRaceCLI(ctx, t.binary, dir, t.env.Environment, "", []string{"models"}, func(line string) error {
		output.WriteString(line)
		output.WriteByte('\n')
		return nil
	}); err != nil {
		return nil, err
	}
	models := make([]catalogModel, 0)
	for _, model := range parseAGYModelsOutput(output.String()) {
		models = append(models, catalogModel{ID: model.ID, DisplayName: model.DisplayName})
	}
	if len(models) == 0 {
		return nil, errors.New("AGY did not return a model catalog; check the Profile login")
	}
	return models, nil
}

// CLI diagnostics can include credentials. Only parsed answer text is published.
func runModelRaceCLI(ctx context.Context, binary, dir string, env []string, input string, args []string, line func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return errors.New("could not open the Native CLI output pipe")
	}
	defer reader.Close()
	cmd := exec.Command(binary, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout = strings.NewReader(input), writer
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	err = cmd.Start()
	writer.Close()
	if err != nil {
		return errors.New("could not start the Native CLI")
	}
	kill := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		kill()
		reader.Close()
		close(cancelled)
	})
	defer func() {
		if !stop() {
			<-cancelled
		}
	}()

	wire := &io.LimitedReader{R: reader, N: modelRaceWireLimit + 1}
	scanner := bufio.NewScanner(wire)
	scanner.Buffer(make([]byte, 4096), modelRaceWireLimit)
	for scanner.Scan() {
		if line != nil {
			if err = line(scanner.Text()); err != nil {
				break
			}
		}
	}
	if err == nil && (scanner.Err() != nil || wire.N == 0) {
		err = errors.New("Native CLI output exceeded the stream limit or could not be read")
	}
	if err != nil {
		kill()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) {
		return fmt.Errorf("Native CLI exited with status %d; check the Profile login and model", exit.ExitCode())
	}
	if waitErr != nil {
		return errors.New("could not finish the Native CLI process")
	}
	return nil
}
