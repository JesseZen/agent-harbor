package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	claudeSettingsLimit   = 1 << 20
	claudeSetupDisclosure = "Prepare updates settings.json and hooks/herdr-agent-state.sh in the shared Claude configuration. Recovery requires Python 3."
)

func exactClaudeRecoveryCommand(s session) string {
	if s.CLI != claudeClient || s.Conversation == nil || !validClientReference(claudeClient, s.Conversation.Reference) {
		return ""
	}
	return "claude --resume " + s.Conversation.Reference.Value
}

func claudeHookPath(config string) string {
	return filepath.Join(config, "hooks", "herdr-agent-state.sh")
}

// Open only a regular file. O_NONBLOCK prevents a replaced path from making
// the preflight wait on a FIFO before it can check the opened descriptor.
func openClaudeRegularFile(path string) (*os.File, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("expected a regular file")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	current, err := file.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) {
		file.Close()
		return nil, nil, errors.New("file changed while opening")
	}
	return file, current, nil
}

func readClaudeFile(path string) ([]byte, error) {
	file, info, err := openClaudeRegularFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info.Size() > claudeSettingsLimit {
		return nil, errors.New("file exceeds 1 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, claudeSettingsLimit+1))
	if err != nil || len(data) > claudeSettingsLimit {
		return nil, errors.New("file could not be read within 1 MiB")
	}
	return data, nil
}

func readClaudeSettings(path string, settings any) error {
	data, err := readClaudeFile(path)
	if err != nil {
		return fmt.Errorf("cannot safely read Claude settings %q: %w", path, err)
	}
	if data == nil {
		return nil
	}
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, settings) != nil {
		return fmt.Errorf("Claude settings %q must be a valid JSON object", path)
	}
	return nil
}

func exactListCharsOnly(matcher string) bool {
	for _, char := range matcher {
		switch {
		case 'A' <= char && char <= 'Z', 'a' <= char && char <= 'z', '0' <= char && char <= '9':
		case char == '_', char == '-', char == ',', char == '|', char == ' ':
		default:
			return false
		}
	}
	return true
}

func claudeIntegrationReady(herdr, dir string, env []string) (bool, error) {
	current, err := recoveryIntegrationStatus(herdr, dir, env, claudeClient)
	if err != nil || !current {
		return false, err
	}
	config := environmentValue(env, "CLAUDE_CONFIG_DIR")
	var settings struct {
		Hooks struct {
			SessionStart []struct {
				Matcher string
				Hooks   []struct{ Type, Command string }
			}
		}
	}
	if err := readClaudeSettings(filepath.Join(config, "settings.json"), &settings); err != nil {
		return false, err
	}
	hook := claudeHookPath(config)
	// Herdr's POSIX quoting and Harbor's equivalent single-quote escaping.
	herdrQuote := "'" + strings.ReplaceAll(hook, "'", "'\"'\"'") + "'"
	for _, group := range settings.Hooks.SessionStart {
		matcher := group.Matcher
		switch {
		case matcher == "" || matcher == "*":
		case exactListCharsOnly(matcher):
			tokens := make(map[string]bool)
			for _, token := range strings.FieldsFunc(matcher, func(r rune) bool { return r == ',' || r == '|' }) {
				tokens[strings.TrimSpace(token)] = true
			}
			if !tokens["startup"] || !tokens["resume"] || !tokens["clear"] {
				continue
			}
		default:
			re, err := regexp.Compile("^(?:" + matcher + ")$")
			if err != nil || !re.MatchString("startup") || !re.MatchString("resume") || !re.MatchString("clear") {
				continue
			}
		}
		for _, entry := range group.Hooks {
			if entry.Type == "command" && (entry.Command == "bash "+herdrQuote+" session" || entry.Command == "bash "+shellQuote(hook)+" session") {
				return true, nil
			}
		}
	}
	return false, nil
}

func claudeSettingsPaths(project, config string) []string {
	var paths []string
	seen := map[string]bool{}
	add := func(dir string) {
		if !seen[dir] {
			seen[dir] = true
			paths = append(paths, filepath.Join(dir, "settings.json"), filepath.Join(dir, "settings.local.json"))
		}
	}
	add(config)
	for dir := filepath.Clean(project); filepath.IsAbs(dir); dir = filepath.Dir(dir) {
		add(filepath.Join(dir, ".claude"))
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return paths
}

func checkClaudeHooksDisabled(project string, env []string) error {
	for _, path := range claudeSettingsPaths(project, environmentValue(env, "CLAUDE_CONFIG_DIR")) {
		var settings struct{ DisableAllHooks bool }
		if err := readClaudeSettings(path, &settings); err != nil {
			return err
		}
		if settings.DisableAllHooks {
			return fmt.Errorf("Claude hooks are disabled in %q; re-enable hooks in settings or choose Skip when creating a session", path)
		}
	}
	return nil
}

func claudeHookEnvironment(s session, e profileClientEnvironment, herdr string, env []string) error {
	if s.Profile == nil || e.Binding != *s.Profile || e.Home == "" ||
		herdr == "" || environmentValue(env, "CLAUDE_CONFIG_DIR") != e.Home {
		return errors.New("cannot check Claude recovery hooks in the recorded Profile")
	}
	_, _, err := claudeDirectories(e.Kind, e.Home, e.Runtime)
	return err
}

func claudeHookPrerequisites(project string, env []string) error {
	if err := checkClaudeHooksDisabled(project, env); err != nil {
		return err
	}
	if _, err := lookPathInEnv("python3", env); err != nil {
		return errors.New("Claude recovery requires Python 3 on the Profile PATH; install it or choose Skip when creating a session")
	}
	return nil
}

func prepareClaudeRecovery(s session, e profileClientEnvironment, herdr string, env []string, choice string, in io.Reader, out io.Writer) error {
	if claudeMagpieSession(s) {
		env = claudeMagpieEnvironment(env)
	}
	if err := claudeHookEnvironment(s, e, herdr, env); err != nil {
		return err
	}
	if s.RecoverySetupSkipped || choice == "skip" {
		return nil
	}
	prerequisiteErr := claudeHookPrerequisites(s.WorkingDirectory, env)
	current, statusErr := claudeIntegrationReady(herdr, s.WorkingDirectory, env)
	if current && prerequisiteErr == nil {
		return nil
	}
	if choice == "" {
		if e.Kind == profileIsolated && prerequisiteErr == nil {
			choice = "yes"
		} else if in == nil {
			return errors.Join(errRecoveryChoice, prerequisiteErr, statusErr)
		} else {
			fmt.Fprintln(out, claudeSetupDisclosure)
			fmt.Fprint(out, "Type yes to prepare recovery, skip to open without automatic recovery, or Enter to cancel: ")
			choice, _ = bufio.NewReader(in).ReadString('\n')
		}
	}
	switch strings.TrimSpace(choice) {
	case "skip":
		return nil
	case "yes":
	default:
		return errors.New("recovery setup cancelled; no session was created")
	}
	if prerequisiteErr != nil {
		return prerequisiteErr
	}
	if statusErr != nil {
		return statusErr
	}
	binary, err := resolveNeutralCLIBinary(claudeClient, claudeClient, env)
	if err != nil {
		return err
	}
	if !claudeMagpieSession(s) {
		if _, err := claudeConnectionEvidence(binary, s.WorkingDirectory, e.Home, env); err != nil {
			return err
		}
	}
	hook := claudeHookPath(e.Home)
	if _, err := os.Lstat(filepath.Dir(hook)); !os.IsNotExist(err) {
		if _, err := profileDirectory(filepath.Dir(hook), false); err != nil {
			return errors.New("Claude hook directory is unsafe to update; repair the Profile configuration")
		}
	}
	for _, path := range []string{filepath.Join(e.Home, "settings.json"), hook} {
		if info, err := os.Lstat(path); !os.IsNotExist(err) && (err != nil || !info.Mode().IsRegular()) {
			return errors.New("Claude hook or settings path is unsafe to update; use a regular file")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, herdr, "integration", "install", claudeClient)
	cmd.Dir, cmd.Env = s.WorkingDirectory, env
	if err := cmd.Run(); err != nil {
		return errors.New("Herdr could not prepare Claude hooks in the recorded environment")
	}
	return checkClaudeRecoveryIntegration(s, e, herdr, env)
}

func checkClaudeRecoveryIntegration(s session, e profileClientEnvironment, herdr string, env []string) error {
	if err := claudeHookEnvironment(s, e, herdr, env); err != nil {
		return err
	}
	if err := claudeHookPrerequisites(s.WorkingDirectory, env); err != nil {
		return err
	}
	current, err := claudeIntegrationReady(herdr, s.WorkingDirectory, env)
	if err != nil {
		return err
	}
	if !current {
		return errors.New("prepare Herdr's Claude SessionStart hook in the recorded environment, then recheck")
	}
	return nil
}

func checkClaudeRecovery(s session, e profileClientEnvironment, herdr string, env []string) error {
	if err := checkClaudeEnvironment(s, e); err != nil {
		return err
	}
	if claudeMagpieSession(s) {
		if err := checkClaudeMagpieModel(s, ""); err != nil {
			return err
		}
		env = claudeMagpieEnvironment(env)
	}
	if recoveryConflict(s) {
		// Preview the shared environment before the user chooses a target.
		return checkClaudeRecoveryIntegration(s, e, herdr, env)
	}
	return checkClaudeRecoveryTarget(s, e, herdr, env)
}

func checkClaudeRecoveryTarget(s session, e profileClientEnvironment, herdr string, env []string) error {
	if err := checkClaudeRecoveryIntegration(s, e, herdr, env); err != nil {
		return err
	}
	if recoveryConflict(s) {
		return errors.New("choose the intended Claude conversation before recovery")
	}
	if s.Conversation == nil || !validClientReference(claudeClient, s.Conversation.Reference) {
		return errors.New(missingConversationRecovery)
	}
	id := s.Conversation.Reference.Value
	if err := checkClaudeTranscript(e.Home, s.WorkingDirectory, id, s.claudeTranscriptPreviousProjects(s.WorkingDirectory, id)...); err != nil {
		return err
	}
	return checkClaudeActiveWriter(s.WorkingDirectory, id, env, !claudeMagpieSession(s))
}

type claudeTranscriptProject struct {
	ConversationID string   `json:"conversation_id"`
	Directory      string   `json:"directory"`
	Previous       []string `json:"previous"`
}

func (s session) claudeTranscriptPreviousProjects(project, id string) []string {
	if b := s.ClaudeTranscriptProject; b != nil && b.Directory == project && b.ConversationID == id {
		return b.Previous
	}
	return nil
}

func checkClaudeTranscript(config, project, id string, previous ...string) error {
	if !claudeUUID.MatchString(id) {
		return errors.New("Claude recovery requires a complete conversation UUID")
	}
	const maxProjectEntries = 4096
	root := filepath.Join(config, "projects")
	directory, _, _, err := openVerifiedDirectory(root, false)
	if os.IsNotExist(err) {
		return fmt.Errorf("Claude transcript %s.jsonl is missing in the recorded configuration directory", id)
	}
	if err != nil {
		return errors.New("Claude projects directory cannot be verified")
	}
	defer directory.Close()
	entries, err := directory.ReadDir(maxProjectEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > maxProjectEntries {
		return errors.New("Claude projects directory exceeds the recovery scan limit or is unreadable")
	}
	found := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		path := filepath.Join(dir, id+".jsonl")
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			continue
		}
		projectDir, _, _, err := openVerifiedDirectory(dir, true)
		if err != nil {
			return errors.New("Claude transcript directory cannot be verified")
		}
		projectDir.Close()
		if err := checkClaudeTranscriptHeader(path, project, previous); err != nil {
			return err
		}
		if found {
			return fmt.Errorf("Claude transcript %s.jsonl exists in multiple project directories; review its original location", id)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("Claude transcript %s.jsonl is missing in the recorded configuration directory", id)
	}
	return nil
}

func checkClaudeTranscriptHeader(path, project string, previous []string) error {
	file, _, err := openClaudeRegularFile(path)
	if err != nil {
		return errors.New("Claude transcript is unreadable or is not a regular file")
	}
	defer file.Close()
	lines := bufio.NewScanner(io.LimitReader(file, 1<<20))
	lines.Buffer(nil, 1<<20)
	seenRecord := false
	for range 32 {
		if !lines.Scan() {
			break
		}
		var header *struct{ Cwd string }
		if json.Unmarshal(lines.Bytes(), &header) != nil || header == nil {
			return errors.New("Claude transcript header is invalid or exceeds the recovery scan limit")
		}
		seenRecord = true
		if header.Cwd != "" && header.Cwd != project && !slices.Contains(previous, header.Cwd) {
			return errors.New("Claude transcript working directory differs from the recorded project")
		}
	}
	if lines.Err() != nil {
		return errors.New("Claude transcript header could not be read within the recovery scan limit")
	}
	if !seenRecord {
		return errors.New("Claude transcript is empty; no conversation can be verified")
	}
	return nil
}

func checkClaudeActiveWriter(project, id string, env []string, allowUnsupported bool) error {
	binary, err := resolveNeutralCLIBinary(claudeClient, claudeClient, env)
	if err != nil {
		return err
	}
	out, stderr, err := claudeProbeWithStderr(binary, project, env, "agents", "--json")
	out = bytes.TrimSpace(out)
	failed := errors.New("could not verify active Claude sessions via claude agents --json; retry recovery")
	if errors.Is(err, context.DeadlineExceeded) {
		return failed
	}
	// Claude exits with status 1 when it returns an empty array. Parse the
	// output even after a nonzero exit so a reported writer still blocks.
	var entries []json.RawMessage
	if decodeErr := json.Unmarshal(out, &entries); decodeErr != nil || entries == nil {
		if allowUnsupported && err != nil && claudeAgentsUnsupported(bytes.Join([][]byte{out, stderr}, []byte("\n"))) {
			return nil
		}
		return failed
	}
	for _, raw := range entries {
		var entry struct {
			SessionID       string `json:"sessionId"`
			LegacySessionID string `json:"session_id"`
			PID             int    `json:"pid"`
			Active          *bool  `json:"active"`
			State           string `json:"state"`
			Status          string `json:"status"`
		}
		// A differently shaped entry must not hide another live UUID.
		_ = json.Unmarshal(raw, &entry)
		if !strings.EqualFold(entry.SessionID, id) && !strings.EqualFold(entry.LegacySessionID, id) {
			continue
		}
		// With no --all, the upstream list contains only live entries
		// and background jobs still working or blocked.
		if entry.PID > 0 {
			return fmt.Errorf("conversation %s is already active in Claude Code (PID %d)", id, entry.PID)
		}
		state := strings.ToLower(entry.State)
		status := strings.ToLower(entry.Status)
		if state == "working" || state == "blocked" || status == "busy" || status == "waiting" || status == "idle" ||
			entry.Active != nil && *entry.Active {
			return fmt.Errorf("conversation %s is already active in another Claude Code process", id)
		}
		if entry.Active == nil && !claudeAgentInactive(state) && !claudeAgentInactive(status) {
			return fmt.Errorf("conversation %s is already active in another Claude Code process", id)
		}
	}
	return nil
}

func claudeAgentsUnsupported(stderr []byte) bool {
	message := strings.ToLower(string(stderr))
	for _, diagnostic := range []string{
		"unknown command", "unknown subcommand", "unknown option",
		"unrecognized command", "unrecognized subcommand", "unrecognized option",
		"no such command", "invalid option", "unexpected argument",
	} {
		if strings.Contains(message, diagnostic) {
			return true
		}
	}
	return false
}

func claudeAgentInactive(state string) bool {
	switch state {
	case "done", "failed", "stopped", "exited", "inactive", "finished", "completed":
		return true
	default:
		return false
	}
}

func hashClaudeConfigFiles(digests hash.Hash, paths []string) error {
	encode := json.NewEncoder(digests)
	for _, path := range paths {
		data, err := readClaudeFile(path)
		if err != nil {
			return fmt.Errorf("Claude recovery configuration %q cannot be checked: %w", path, err)
		}
		var digest []byte
		if data != nil {
			sum := sha256.Sum256(data)
			digest = sum[:]
		}
		if err := encode.Encode([]any{path, digest}); err != nil {
			return err
		}
	}
	return nil
}

func hashClaudeRecoveryConfig(digests hash.Hash, project string, e profileClientEnvironment) error {
	paths := append(claudeSettingsPaths(project, e.Home), claudeHookPath(e.Home))
	if err := hashClaudeConfigFiles(digests, paths); err != nil {
		return err
	}
	encode := json.NewEncoder(digests)
	var pairs []string
	for _, pair := range e.Environment {
		key, _, _ := strings.Cut(pair, "=")
		if claudeConnectionVariable(key) {
			pairs = append(pairs, pair)
		}
	}
	sort.Strings(pairs)
	for _, pair := range pairs {
		key, value, _ := strings.Cut(pair, "=")
		if err := encode.Encode([]any{key, sha256.Sum256([]byte(value))}); err != nil {
			return err
		}
	}
	return nil
}
