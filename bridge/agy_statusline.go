package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const (
	agyStatusSnapshotSchemaVersion = 1
	agyStatusMaxStdinBytes         = 2 << 20
	agyStatusMaxSnapshotBytes      = 256 << 10
	agyStatusChainTimeout          = 4 * time.Second
)

// agyStatusLineInput matches the official Antigravity CLI statusLine stdin JSON schema.
// Only allowlisted telemetry fields are decoded; message text, prompts, transcripts,
// and credentials are never read or stored.
type agyStatusLineInput struct {
	SessionID         string                    `json:"session_id"`
	ConversationID    string                    `json:"conversation_id"`
	ConversationTitle string                    `json:"conversation_title"`
	Version           string                    `json:"version"`
	Product           string                    `json:"product"`
	Model             *agyStatusLineModel       `json:"model"`
	ContextWindow     *agyStatusLineContext     `json:"context_window"`
	Exceeds200kTokens *bool                     `json:"exceeds_200k_tokens"`
	Quota             map[string]agyQuotaBucket `json:"quota"`
	AgentState        string                    `json:"agent_state"`
	Email             string                    `json:"email"`
	PlanTier          string                    `json:"plan_tier"`
	CycleMode         string                    `json:"cycle_mode"`
	TerminalWidth     int                       `json:"terminal_width"`
}

type agyStatusLineModel struct {
	ID          string `json:"id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Effort      string `json:"effort,omitempty"`
}

type agyStatusLineContext struct {
	TotalInputTokens    int64                      `json:"total_input_tokens"`
	TotalOutputTokens   int64                      `json:"total_output_tokens"`
	ContextWindowSize   int64                      `json:"context_window_size"`
	UsedPercentage      *float64                   `json:"used_percentage"`
	RemainingPercentage *float64                   `json:"remaining_percentage"`
	CurrentUsage        *agyStatusLineCurrentUsage `json:"current_usage"`
}

type agyStatusLineCurrentUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

type agyQuotaBucket struct {
	RemainingFraction *float64 `json:"remaining_fraction,omitempty"`
	RemainingAmount   *float64 `json:"remaining_amount,omitempty"`
	Unit              string   `json:"unit,omitempty"`
	Label             string   `json:"label,omitempty"`
	ResetTime         string   `json:"reset_time,omitempty"`
	ResetInSeconds    *int64   `json:"reset_in_seconds,omitempty"`
	Disabled          bool     `json:"disabled,omitempty"`
}

type agyContextSnapshot struct {
	UsedPercentage      *float64 `json:"used_percentage,omitempty"`
	RemainingPercentage *float64 `json:"remaining_percentage,omitempty"`
	ContextWindowSize   int64    `json:"context_window_size,omitempty"`
	TotalInputTokens    int64    `json:"total_input_tokens,omitempty"`
	TotalOutputTokens   int64    `json:"total_output_tokens,omitempty"`
	Exceeds200kTokens   *bool    `json:"exceeds_200k_tokens,omitempty"`
}

type agyCacheSnapshot struct {
	Available         bool     `json:"available"`
	HitRatePercent    *float64 `json:"hit_rate_percent,omitempty"`
	UnavailableReason string   `json:"unavailable_reason,omitempty"`
	InputTokens       int64    `json:"input_tokens,omitempty"`
	CacheReadTokens   int64    `json:"cache_read_tokens,omitempty"`
	CacheCreateTokens int64    `json:"cache_creation_tokens,omitempty"`
}

// agyStatusSnapshot is the strict allowlisted local snapshot stored at mode 0600
// under <bridgeHome>/runtime/agy-statusline/<workspace>/<session>/<run>.json.
type agyStatusSnapshot struct {
	SchemaVersion     int                       `json:"schema_version"`
	WorkspaceID       string                    `json:"workspace_id"`
	SessionID         string                    `json:"session_id"`
	RunToken          string                    `json:"run_token"`
	UpdatedAt         time.Time                 `json:"updated_at"`
	ConversationID    string                    `json:"conversation_id,omitempty"`
	ConversationTitle string                    `json:"conversation_title,omitempty"`
	Model             *agyStatusLineModel       `json:"model,omitempty"`
	Context           *agyContextSnapshot       `json:"context,omitempty"`
	Cache             agyCacheSnapshot          `json:"cache"`
	Quota             map[string]agyQuotaBucket `json:"quota,omitempty"`
	Email             string                    `json:"email,omitempty"`
	PlanTier          string                    `json:"plan_tier,omitempty"`
	AgentState        string                    `json:"agent_state,omitempty"`
	CycleMode         string                    `json:"cycle_mode,omitempty"`
	ClientVersion     string                    `json:"client_version,omitempty"`
}

type agyUserStatusLineConfig struct {
	Type             string `json:"type,omitempty"`
	Command          string `json:"command,omitempty"`
	Padding          *int   `json:"padding,omitempty"`
	Enabled          *bool  `json:"enabled,omitempty"`
	StackWithDefault *bool  `json:"stack_with_default,omitempty"`
}

func agyStatusLineCommand(args []string) error {
	return runAGYStatusLine(context.Background(), args, os.Stdin, os.Stdout, os.Stderr, time.Now)
}

func runAGYStatusLine(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, now func() time.Time) error {
	flags := flag.NewFlagSet("_agy-statusline", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	stateDir := flags.String("state-dir", "", "Harbor state directory")
	workspaceID := flags.String("workspace", "", "Harbor workspace ID")
	sessionID := flags.String("session", "", "Harbor session ID")
	runToken := flags.String("run", "", "Harbor run token")
	chainCmd := flags.String("chain", "", "Existing user statusLine command to chain-forward")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: _agy-statusline --workspace ID --session ID --run TOKEN [--state-dir DIR] [--chain CMD]")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, agyStatusMaxStdinBytes+1))
	if err != nil {
		return fmt.Errorf("read statusLine input: %w", err)
	}
	if len(raw) > agyStatusMaxStdinBytes {
		return errors.New("statusLine payload exceeds size limit")
	}

	var input agyStatusLineInput
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("empty statusLine payload")
	}
	if err := json.Unmarshal(trimmed, &input); err != nil {
		return fmt.Errorf("parse statusLine JSON: %w", err)
	}

	ts := time.Now().UTC()
	if now != nil {
		ts = now().UTC()
	}
	ws := strings.TrimSpace(*workspaceID)
	if ws == "" {
		ws = "local"
	}
	snap := buildAGYStatusSnapshot(ws, strings.TrimSpace(*sessionID), strings.TrimSpace(*runToken), input, ts)

	root := strings.TrimSpace(*stateDir)
	if root == "" {
		root, _ = bridgeHome()
	}
	if root != "" && snap.SessionID != "" && snap.RunToken != "" {
		if writeErr := writeAGYStatusSnapshot(root, snap); writeErr != nil && stderr != nil {
			fmt.Fprintf(stderr, "agy-statusline snapshot warning: %v\n", writeErr)
		}
	}

	chain := strings.TrimSpace(*chainCmd)
	if chain != "" && os.Getenv("AH_AGY_STATUSLINE_CHAINING") != "1" && !strings.Contains(chain, "_agy-statusline") {
		chainedOut, chainErr := executeChainedStatusLine(ctx, chain, raw)
		if chainErr == nil {
			_, writeErr := stdout.Write(chainedOut)
			return writeErr
		}
		if len(chainedOut) > 0 {
			_, writeErr := stdout.Write(chainedOut)
			return writeErr
		}
	}

	rendered := renderAGYStatusLine(snap, input.TerminalWidth, statusLineColorOff(), asciiUI())
	if rendered != "" {
		_, err = io.WriteString(stdout, rendered+"\n")
		return err
	}
	return nil
}

func executeChainedStatusLine(ctx context.Context, command string, rawStdin []byte) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, agyStatusChainTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", command)
	cmd.Stdin = bytes.NewReader(rawStdin)
	cmd.Env = append(os.Environ(), "AH_AGY_STATUSLINE_CHAINING=1")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	err := cmd.Run()
	return out.Bytes(), err
}

func sanitizeSnapshotString(s string, maxRunes int) string {
	s = strings.TrimSpace(cleanUI(s))
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func sanitizeSnapshotToken(s string, maxLen int) string {
	s = strings.TrimSpace(cleanUI(s))
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

func buildAGYStatusSnapshot(workspaceID, sessionID, runToken string, in agyStatusLineInput, now time.Time) agyStatusSnapshot {
	convID := sanitizeSnapshotToken(in.ConversationID, 256)
	if convID == "" {
		convID = sanitizeSnapshotToken(in.SessionID, 256)
	}
	snap := agyStatusSnapshot{
		SchemaVersion:     agyStatusSnapshotSchemaVersion,
		WorkspaceID:       sanitizeSnapshotToken(workspaceID, 128),
		SessionID:         sanitizeSnapshotToken(sessionID, 128),
		RunToken:          sanitizeSnapshotToken(runToken, 128),
		UpdatedAt:         now.UTC(),
		ConversationID:    convID,
		ConversationTitle: sanitizeSnapshotString(in.ConversationTitle, 200),
		Cache:             computeAGYCacheMetrics(in),
		Email:             sanitizeSnapshotString(in.Email, 160),
		PlanTier:          sanitizeSnapshotString(in.PlanTier, 80),
		AgentState:        sanitizeSnapshotToken(strings.ToLower(in.AgentState), 40),
		CycleMode:         sanitizeSnapshotToken(strings.ToLower(in.CycleMode), 40),
		ClientVersion:     sanitizeSnapshotToken(in.Version, 80),
	}
	if in.Model != nil {
		m := &agyStatusLineModel{
			ID:          sanitizeSnapshotString(in.Model.ID, 160),
			DisplayName: sanitizeSnapshotString(in.Model.DisplayName, 160),
			Effort:      sanitizeSnapshotToken(strings.ToLower(in.Model.Effort), 32),
		}
		if m.ID != "" || m.DisplayName != "" || m.Effort != "" {
			snap.Model = m
		}
	}
	if in.ContextWindow != nil || in.Exceeds200kTokens != nil {
		ctxSnap := &agyContextSnapshot{}
		if in.ContextWindow != nil {
			if in.ContextWindow.UsedPercentage != nil && !math.IsNaN(*in.ContextWindow.UsedPercentage) && !math.IsInf(*in.ContextWindow.UsedPercentage, 0) {
				v := clampFloat(*in.ContextWindow.UsedPercentage, 0, 100)
				ctxSnap.UsedPercentage = &v
			}
			if in.ContextWindow.RemainingPercentage != nil && !math.IsNaN(*in.ContextWindow.RemainingPercentage) && !math.IsInf(*in.ContextWindow.RemainingPercentage, 0) {
				v := clampFloat(*in.ContextWindow.RemainingPercentage, 0, 100)
				ctxSnap.RemainingPercentage = &v
			}
			if in.ContextWindow.ContextWindowSize > 0 {
				ctxSnap.ContextWindowSize = in.ContextWindow.ContextWindowSize
			}
			if in.ContextWindow.TotalInputTokens >= 0 {
				ctxSnap.TotalInputTokens = in.ContextWindow.TotalInputTokens
			}
			if in.ContextWindow.TotalOutputTokens >= 0 {
				ctxSnap.TotalOutputTokens = in.ContextWindow.TotalOutputTokens
			}
		}
		if in.Exceeds200kTokens != nil {
			v := *in.Exceeds200kTokens
			ctxSnap.Exceeds200kTokens = &v
		}
		snap.Context = ctxSnap
	}
	if len(in.Quota) > 0 {
		quota := make(map[string]agyQuotaBucket, len(in.Quota))
		for key, bucket := range in.Quota {
			k := sanitizeSnapshotString(key, 80)
			if k == "" {
				continue
			}
			cleaned := agyQuotaBucket{
				Unit:      sanitizeSnapshotString(bucket.Unit, 32),
				Label:     sanitizeSnapshotString(bucket.Label, 80),
				ResetTime: sanitizeSnapshotToken(bucket.ResetTime, 64),
				Disabled:  bucket.Disabled,
			}
			if bucket.RemainingFraction != nil && !math.IsNaN(*bucket.RemainingFraction) && !math.IsInf(*bucket.RemainingFraction, 0) {
				v := clampFloat(*bucket.RemainingFraction, 0, 1)
				cleaned.RemainingFraction = &v
			}
			if bucket.RemainingAmount != nil && !math.IsNaN(*bucket.RemainingAmount) && !math.IsInf(*bucket.RemainingAmount, 0) {
				v := *bucket.RemainingAmount
				cleaned.RemainingAmount = &v
			}
			if bucket.ResetInSeconds != nil && *bucket.ResetInSeconds >= 0 {
				v := *bucket.ResetInSeconds
				cleaned.ResetInSeconds = &v
			}
			quota[k] = cleaned
		}
		if len(quota) > 0 {
			snap.Quota = quota
		}
	}
	return snap
}

func clampFloat(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

// isVerifiedAGYCacheModel returns true only for first-party model families with
// verified independent cache-read vs input token accounting (Gemini, Claude, GPT-OSS).
func isVerifiedAGYCacheModel(modelID, displayName string) bool {
	for _, raw := range []string{modelID, displayName} {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		if strings.Contains(s, "gemini") ||
			strings.Contains(s, "claude") ||
			strings.Contains(s, "gpt-oss") ||
			strings.Contains(s, "gpt_oss") ||
			strings.Contains(s, "gpt oss") {
			return true
		}
	}
	return false
}

func isBusyAGYAgentState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "working", "tool_use", "reviewing", "initializing", "authenticating":
		return true
	default:
		return false
	}
}

// computeAGYCacheMetrics calculates single-turn cache hit rate strictly from the
// current payload (never carrying over prior turns).
func computeAGYCacheMetrics(in agyStatusLineInput) agyCacheSnapshot {
	if in.ContextWindow == nil || in.ContextWindow.CurrentUsage == nil {
		return agyCacheSnapshot{Available: false, UnavailableReason: "no_current_usage"}
	}
	u := in.ContextWindow.CurrentUsage
	res := agyCacheSnapshot{
		InputTokens:       u.InputTokens,
		CacheReadTokens:   u.CacheReadInputTokens,
		CacheCreateTokens: u.CacheCreationInputTokens,
	}
	if u.InputTokens < 0 || u.CacheReadInputTokens < 0 || u.CacheCreationInputTokens < 0 {
		res.UnavailableReason = "invalid_tokens"
		return res
	}
	if in.Model == nil || !isVerifiedAGYCacheModel(in.Model.ID, in.Model.DisplayName) {
		res.UnavailableReason = "unsupported_model_family"
		return res
	}
	if u.CacheCreationInputTokens > 0 {
		res.UnavailableReason = "cache_creation_active"
		return res
	}
	if isBusyAGYAgentState(in.AgentState) && u.CacheReadInputTokens == 0 {
		res.UnavailableReason = "busy_zero_read"
		return res
	}
	denom := u.InputTokens + u.CacheReadInputTokens
	if denom <= 0 {
		res.UnavailableReason = "zero_denominator"
		return res
	}
	rate := clampFloat(float64(u.CacheReadInputTokens)/float64(denom)*100.0, 0, 100)
	res.Available = true
	res.HitRatePercent = &rate
	return res
}

func agyCacheReasonText(reason string) string {
	switch reason {
	case "no_current_usage":
		return "no current turn usage"
	case "unsupported_model_family":
		return "unsupported model family"
	case "cache_creation_active":
		return "cache creation active"
	case "busy_zero_read":
		return "busy turn with zero cache read"
	case "zero_denominator":
		return "zero input tokens"
	case "invalid_tokens":
		return "invalid token counts"
	default:
		if reason == "" {
			return "unavailable"
		}
		return cleanUI(reason)
	}
}

func validAGYSnapshotSegment(seg string) bool {
	if seg == "" || len(seg) > 128 || seg == "." || seg == ".." {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func agyStatusSnapshotPath(stateRoot, workspaceID, sessionID, runToken string) (string, error) {
	if !filepath.IsAbs(stateRoot) {
		return "", errors.New("state root must be absolute")
	}
	if workspaceID == "" {
		workspaceID = "local"
	}
	if !validAGYSnapshotSegment(workspaceID) || !validAGYSnapshotSegment(sessionID) || !validAGYSnapshotSegment(runToken) {
		return "", errors.New("invalid AGY snapshot index key")
	}
	return filepath.Join(filepath.Clean(stateRoot), "runtime", "agy-statusline", workspaceID, sessionID, runToken+".json"), nil
}

func writeAGYStatusSnapshot(stateRoot string, snap agyStatusSnapshot) error {
	path, err := agyStatusSnapshotPath(stateRoot, snap.WorkspaceID, snap.SessionID, snap.RunToken)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(path, append(data, '\n'))
}

func readAGYStatusSnapshot(stateRoot, workspaceID, sessionID, runToken string) (*agyStatusSnapshot, error) {
	path, err := agyStatusSnapshotPath(stateRoot, workspaceID, sessionID, runToken)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > agyStatusMaxSnapshotBytes {
		return nil, errors.New("invalid AGY status snapshot file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap agyStatusSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, err
	}
	ws := workspaceID
	if ws == "" {
		ws = "local"
	}
	if snap.SchemaVersion != agyStatusSnapshotSchemaVersion || snap.WorkspaceID != ws || snap.SessionID != sessionID || snap.RunToken != runToken {
		return nil, errors.New("AGY status snapshot index mismatch")
	}
	return &snap, nil
}

func sessionWorkspaceID(s session) string {
	if s.Profile != nil && s.Profile.WorkspaceID != "" {
		return s.Profile.WorkspaceID
	}
	return "local"
}

func loadSessionAGYStatus(s session) *agyStatusSnapshot {
	if s.CLI != agyClient || s.ID == "" || s.RunToken == "" {
		return nil
	}
	root, err := bridgeHome()
	if err != nil {
		return nil
	}
	snap, err := readAGYStatusSnapshot(root, sessionWorkspaceID(s), s.ID, s.RunToken)
	if err != nil {
		return nil
	}
	return snap
}

func cleanupSessionAGYSnapshots(s session) {
	if s.CLI != agyClient || s.ID == "" {
		return
	}
	root, err := bridgeHome()
	if err != nil {
		return
	}
	ws := sessionWorkspaceID(s)
	if !validAGYSnapshotSegment(ws) || !validAGYSnapshotSegment(s.ID) {
		return
	}
	_ = os.RemoveAll(filepath.Join(filepath.Clean(root), "runtime", "agy-statusline", ws, s.ID))
}

func agyStatusLineSettingsPaths(project string, env []string) []string {
	var paths []string
	// Highest precedence first: closest project .gemini/settings.json walking upward,
	// then user ~/.gemini/antigravity-cli/settings.json, then ~/.gemini/config/settings.json.
	for dir := filepath.Clean(project); filepath.IsAbs(dir); dir = filepath.Dir(dir) {
		paths = append(paths, filepath.Join(dir, ".gemini", "settings.json"))
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if home := environmentValue(env, "HOME"); home != "" {
		paths = append(paths,
			filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
			filepath.Join(home, ".gemini", "config", "settings.json"),
		)
	}
	return paths
}

func discoverAGYUserStatusLine(project string, env []string) agyUserStatusLineConfig {
	const limit = 2 << 20
	for _, path := range agyStatusLineSettingsPaths(project, env) {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
		var doc map[string]json.RawMessage
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		rawSL, ok := doc["statusLine"]
		if !ok || len(bytes.TrimSpace(rawSL)) == 0 || string(bytes.TrimSpace(rawSL)) == "null" {
			continue
		}
		var cfg agyUserStatusLineConfig
		if json.Unmarshal(rawSL, &cfg) != nil {
			continue
		}
		return cfg
	}
	return agyUserStatusLineConfig{}
}

func buildAGYStatusLineSettings(s session, runToken string, env []string) (string, error) {
	root, err := bridgeHome()
	if err != nil {
		return "", err
	}
	ahBin, err := resolvedExecutable()
	if err != nil {
		return "", err
	}
	return buildAGYStatusLineSettingsFor(ahBin, root, s, runToken, env)
}

func buildAGYStatusLineSettingsFor(ahBin, stateRoot string, s session, runToken string, env []string) (string, error) {
	ws := sessionWorkspaceID(s)
	if !validAGYSnapshotSegment(ws) || !validAGYSnapshotSegment(s.ID) || !validAGYSnapshotSegment(runToken) {
		return "", errors.New("invalid AGY statusLine routing metadata")
	}
	userCfg := discoverAGYUserStatusLine(s.WorkingDirectory, env)
	cmdParts := []string{
		shellQuote(ahBin),
		"_agy-statusline",
		"--state-dir", shellQuote(stateRoot),
		"--workspace", shellQuote(ws),
		"--session", shellQuote(s.ID),
		"--run", shellQuote(runToken),
	}
	userActive := userCfg.Enabled == nil || *userCfg.Enabled
	chainCmd := strings.TrimSpace(userCfg.Command)
	if userActive && chainCmd != "" && !strings.Contains(chainCmd, "_agy-statusline") {
		cmdParts = append(cmdParts, "--chain", shellQuote(chainCmd))
	}
	padding := 0
	if userActive && userCfg.Padding != nil && *userCfg.Padding >= 0 {
		padding = *userCfg.Padding
	}
	stackWithDefault := false
	if userActive && userCfg.StackWithDefault != nil {
		stackWithDefault = *userCfg.StackWithDefault
	}
	payload := struct {
		StatusLine struct {
			Type             string `json:"type"`
			Command          string `json:"command"`
			Enabled          bool   `json:"enabled"`
			Padding          int    `json:"padding"`
			StackWithDefault bool   `json:"stack_with_default"`
		} `json:"statusLine"`
	}{}
	payload.StatusLine.Type = "command"
	payload.StatusLine.Command = strings.Join(cmdParts, " ")
	payload.StatusLine.Enabled = true
	payload.StatusLine.Padding = padding
	payload.StatusLine.StackWithDefault = stackWithDefault
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func statusLineColorOff() bool {
	_, off := os.LookupEnv("NO_COLOR")
	return off || os.Getenv("TERM") == "dumb"
}

func agyQuotaFractionPercent(frac float64) int {
	return int(math.Round(clampFloat(frac, 0, 1) * 100.0))
}

func agyQuotaFractionRole(frac float64) string {
	pct := agyQuotaFractionPercent(frac)
	switch {
	case pct >= 70:
		return "ok"
	case pct >= 30:
		return "warn"
	default:
		return "bad"
	}
}

func ansiStatusColor(role, text string, noColor bool) string {
	if noColor || text == "" {
		return text
	}
	switch role {
	case "ok":
		return "\x1b[32m" + text + "\x1b[0m"
	case "warn":
		return "\x1b[33m" + text + "\x1b[0m"
	case "bad":
		return "\x1b[31m" + text + "\x1b[0m"
	case "muted":
		return "\x1b[90m" + text + "\x1b[0m"
	default:
		return text
	}
}

func formatCompactTokenCount(n int64) string {
	if n <= 0 {
		return ""
	}
	if n >= 1_000_000 {
		if n%1_000_000 == 0 {
			return fmt.Sprintf("%dM", n/1_000_000)
		}
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000.0)
	}
	if n >= 1_000 {
		if n%1_000 == 0 {
			return fmt.Sprintf("%dk", n/1_000)
		}
		return fmt.Sprintf("%.1fk", float64(n)/1_000.0)
	}
	return strconv.FormatInt(n, 10)
}

func formatAGYModelDisplay(m *agyStatusLineModel) string {
	if m == nil {
		return ""
	}
	if m.DisplayName != "" {
		return cleanUI(m.DisplayName)
	}
	return cleanUI(m.ID)
}

func formatAGYContextSummary(ctx *agyContextSnapshot, includeWindow bool) string {
	if ctx == nil || ctx.UsedPercentage == nil {
		return "Ctx --"
	}
	pct := int(math.Round(clampFloat(*ctx.UsedPercentage, 0, 100)))
	if includeWindow && ctx.ContextWindowSize > 0 {
		return fmt.Sprintf("Ctx %d%% (%s)", pct, formatCompactTokenCount(ctx.ContextWindowSize))
	}
	return fmt.Sprintf("Ctx %d%%", pct)
}

func formatAGYCacheSummary(c agyCacheSnapshot, includeReason bool) string {
	if !c.Available || c.HitRatePercent == nil {
		if includeReason && c.UnavailableReason != "" {
			return fmt.Sprintf("-- (%s)", agyCacheReasonText(c.UnavailableReason))
		}
		return "--"
	}
	return fmt.Sprintf("%d%%", int(math.Round(clampFloat(*c.HitRatePercent, 0, 100))))
}

func formatAGYQuotaAmount(amount float64, unit string) string {
	num := strconv.FormatFloat(amount, 'f', -1, 64)
	unit = strings.TrimSpace(cleanUI(unit))
	if unit != "" {
		return num + " " + unit
	}
	return num
}

type agyQuotaGroup struct {
	ID         string
	Name       string
	Compact    string
	ShortKey   string
	Short      *agyQuotaBucket
	WeeklyKey  string
	Weekly     *agyQuotaBucket
}

func agyCanonicalQuotaKey(key string) (groupID, window string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "gemini-5h", "gemini-five-hour":
		return "gemini", "5h", true
	case "gemini-weekly", "gemini-7d":
		return "gemini", "7d", true
	case "3p-5h", "3p-five-hour":
		return "3p", "5h", true
	case "3p-weekly", "3p-7d":
		return "3p", "7d", true
	default:
		return "", "", false
	}
}

func agyQuotaGroupMeta(groupID string) (name, compact string) {
	switch groupID {
	case "gemini":
		return "Gemini", "Gemini"
	case "3p":
		return "Claude & GPT", "Claude/GPT"
	default:
		return cleanUI(groupID), cleanUI(groupID)
	}
}

func agyModelQuotaGroup(m *agyStatusLineModel) string {
	if m == nil {
		return ""
	}
	for _, raw := range []string{m.ID, m.DisplayName} {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		if strings.Contains(s, "claude") || strings.Contains(s, "gpt") || strings.Contains(s, "sonnet") || strings.Contains(s, "opus") || strings.Contains(s, "haiku") {
			return "3p"
		}
		if strings.Contains(s, "gemini") || strings.Contains(s, "orchestrator") {
			return "gemini"
		}
	}
	return ""
}

func partitionAGYQuota(quota map[string]agyQuotaBucket) ([]agyQuotaGroup, []string) {
	if len(quota) == 0 {
		return nil, nil
	}
	byGroup := map[string]*agyQuotaGroup{}
	var extras []string
	// Iterate in sorted key order for deterministic canonical bucket selection.
	keys := make([]string, 0, len(quota))
	for k := range quota {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b := quota[k]
		if b.Label != "" {
			// Explicit upstream labels are rendered verbatim as standalone buckets.
			extras = append(extras, k)
			continue
		}
		groupID, window, ok := agyCanonicalQuotaKey(k)
		if !ok {
			extras = append(extras, k)
			continue
		}
		g := byGroup[groupID]
		if g == nil {
			name, compact := agyQuotaGroupMeta(groupID)
			g = &agyQuotaGroup{ID: groupID, Name: name, Compact: compact}
			byGroup[groupID] = g
		}
		copyB := b
		if window == "5h" && g.Short == nil {
			g.ShortKey = k
			g.Short = &copyB
		} else if window == "7d" && g.Weekly == nil {
			g.WeeklyKey = k
			g.Weekly = &copyB
		} else {
			extras = append(extras, k)
		}
	}
	var groups []agyQuotaGroup
	for _, id := range []string{"gemini", "3p"} {
		if g := byGroup[id]; g != nil {
			groups = append(groups, *g)
		}
	}
	return groups, extras
}

func agyQuotaBucketLabel(key string, b agyQuotaBucket) string {
	if b.Label != "" {
		return cleanUI(b.Label)
	}
	if groupID, window, ok := agyCanonicalQuotaKey(key); ok {
		name, _ := agyQuotaGroupMeta(groupID)
		return name + " (" + window + ")"
	}
	return cleanUI(key)
}

func sortedAGYQuotaKeys(quota map[string]agyQuotaBucket) []string {
	keys := make([]string, 0, len(quota))
	for k := range quota {
		keys = append(keys, k)
	}
	rank := func(k string) int {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "gemini-5h", "gemini-five-hour":
			return 0
		case "gemini-weekly", "gemini-7d":
			return 1
		case "3p-5h", "3p-five-hour":
			return 2
		case "3p-weekly", "3p-7d":
			return 3
		default:
			return 10
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		ri, rj := rank(keys[i]), rank(keys[j])
		if ri != rj {
			return ri < rj
		}
		return keys[i] < keys[j]
	})
	return keys
}

func parseAGYQuotaResetTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
	}
	if err != nil || t.Unix() <= 0 {
		return time.Time{}, false
	}
	return t, true
}

func agyEffectiveResetTime(b agyQuotaBucket, snapUpdatedAt time.Time) (time.Time, bool) {
	if t, ok := parseAGYQuotaResetTime(b.ResetTime); ok {
		return t, true
	}
	if b.ResetInSeconds != nil && *b.ResetInSeconds > 0 {
		base := snapUpdatedAt
		if base.IsZero() {
			base = time.Now()
		}
		return base.Add(time.Duration(*b.ResetInSeconds) * time.Second), true
	}
	return time.Time{}, false
}

func agyShortPlan(plan string) string {
	clean := strings.TrimSpace(cleanUI(plan))
	if clean == "" {
		return "—"
	}
	low := strings.ToLower(clean)
	switch {
	case strings.Contains(low, "ultra"):
		return "ultra"
	case strings.Contains(low, "pro"):
		return "pro"
	case strings.Contains(low, "free"):
		return "free"
	case strings.Contains(low, "enterprise"):
		return "ent."
	case strings.Contains(low, "team"):
		return "team"
	case strings.Contains(low, "business"):
		return "biz"
	default:
		return strings.ToLower(clean)
	}
}

func formatAGYDurationCompact(secs int64) string {
	if secs <= 0 {
		return ""
	}
	days := secs / 86400
	hours := (secs % 86400) / 3600
	mins := (secs % 3600) / 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh %dm", hours, mins)
	case mins > 0:
		return fmt.Sprintf("%dm", mins)
	default:
		return fmt.Sprintf("%ds", secs)
	}
}

// formatAGYQuotaResetCompact formats a short reset indicator ("in 4h 8m" / "Nov 27 18:50")
// suitable for tabular Accounts columns. Unix epoch 0 ("1970-01-01T00:00:00Z") is treated
// as no active reset window (empty string).
func formatAGYQuotaResetCompact(b agyQuotaBucket, snapUpdatedAt, now time.Time) string {
	if t, ok := parseAGYQuotaResetTime(b.ResetTime); ok {
		if !now.IsZero() {
			if rem := int64(math.Round(t.Sub(now).Seconds())); rem > 0 {
				return "in " + formatAGYDurationCompact(rem)
			}
		}
		return t.Local().Format("Jan 2 15:04")
	}
	if b.ResetInSeconds != nil && *b.ResetInSeconds > 0 {
		secs := *b.ResetInSeconds
		if !snapUpdatedAt.IsZero() && !now.IsZero() {
			elapsed := int64(math.Round(now.Sub(snapUpdatedAt).Seconds()))
			if elapsed > 0 {
				secs -= elapsed
			}
		}
		if secs > 0 {
			return "in " + formatAGYDurationCompact(secs)
		}
		if !snapUpdatedAt.IsZero() {
			return snapUpdatedAt.Add(time.Duration(*b.ResetInSeconds) * time.Second).Local().Format("Jan 2 15:04")
		}
	}
	if raw := strings.TrimSpace(b.ResetTime); raw != "" {
		// Reject zero/negative RFC3339 timestamps such as 1970-01-01T00:00:00Z.
		if _, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return ""
		}
		if _, err := time.Parse(time.RFC3339, raw); err == nil {
			return ""
		}
		return cleanUI(raw)
	}
	return ""
}

func formatAGYQuotaResetAt(b agyQuotaBucket, snapUpdatedAt, now time.Time) string {
	compact := formatAGYQuotaResetCompact(b, snapUpdatedAt, now)
	if compact == "" {
		return ""
	}
	return "resets " + compact
}

func formatAGYQuotaReset(b agyQuotaBucket) string {
	return formatAGYQuotaResetAt(b, time.Time{}, time.Now())
}

func agyQuotaIsFullAvailable(b agyQuotaBucket, snapUpdatedAt, now time.Time) bool {
	if b.Disabled || b.RemainingFraction == nil {
		return false
	}
	if agyQuotaFractionPercent(*b.RemainingFraction) < 100 {
		return false
	}
	return formatAGYQuotaResetCompact(b, snapUpdatedAt, now) == ""
}

func formatAGYStatusLineBucketValue(b agyQuotaBucket, noColor bool) string {
	switch {
	case b.Disabled:
		return ansiStatusColor("muted", "disabled", noColor)
	case b.RemainingFraction != nil:
		pctText := fmt.Sprintf("%d%%", agyQuotaFractionPercent(*b.RemainingFraction))
		return ansiStatusColor(agyQuotaFractionRole(*b.RemainingFraction), pctText, noColor)
	case b.RemainingAmount != nil:
		return formatAGYQuotaAmount(*b.RemainingAmount, b.Unit)
	default:
		return ""
	}
}

func renderAGYStatusLine(snap agyStatusSnapshot, terminalWidth int, noColor, ascii bool) string {
	sep := " · "
	ellipsis := "…"
	if ascii {
		sep = " | "
		ellipsis = "..."
	}
	parts := make([]string, 0, 8)
	if model := formatAGYModelDisplay(snap.Model); model != "" {
		parts = append(parts, model)
	}
	parts = append(parts, formatAGYContextSummary(snap.Context, true))
	parts = append(parts, "Cache "+formatAGYCacheSummary(snap.Cache, false))

	groups, extras := partitionAGYQuota(snap.Quota)
	activeGroup := agyModelQuotaGroup(snap.Model)
	selectedGroups := groups
	if activeGroup != "" && len(groups) > 1 {
		for _, g := range groups {
			if g.ID == activeGroup {
				selectedGroups = []agyQuotaGroup{g}
				break
			}
		}
	}
	for _, g := range selectedGroups {
		var windowParts []string
		if g.Short != nil {
			if val := formatAGYStatusLineBucketValue(*g.Short, noColor); val != "" {
				windowParts = append(windowParts, "5h "+val)
			}
		}
		if g.Weekly != nil {
			if val := formatAGYStatusLineBucketValue(*g.Weekly, noColor); val != "" {
				windowParts = append(windowParts, "7d "+val)
			}
		}
		if len(windowParts) > 0 {
			parts = append(parts, g.Compact+" "+strings.Join(windowParts, " "))
		}
	}
	for _, key := range extras {
		b := snap.Quota[key]
		label := agyQuotaBucketLabel(key, b)
		if val := formatAGYStatusLineBucketValue(b, noColor); val != "" {
			parts = append(parts, label+" "+val)
		}
	}
	line := strings.Join(parts, sep)
	if terminalWidth > 0 && ansi.StringWidth(line) > terminalWidth {
		line = ansi.Truncate(line, terminalWidth, ellipsis)
	}
	return line
}

func formatAGYUpdatedTime(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return t.Local().Format("Jan 2 15:04")
	}
}

// agyStatusConversationMismatch returns a non-empty review warning when the
// current run's statusLine snapshot reports a conversation_id that differs from
// the session's saved Herdr conversation reference. It never mutates the saved
// reference or overrides Herdr's official PreInvocation hook authority.
func agyStatusConversationMismatch(s sessionView) string {
	if s.External || s.CLI != agyClient || s.AGYStatus == nil {
		return ""
	}
	if s.RunToken != "" && s.AGYStatus.RunToken != "" && s.AGYStatus.RunToken != s.RunToken {
		return ""
	}
	reported := strings.TrimSpace(s.AGYStatus.ConversationID)
	if reported == "" || s.Conversation == nil || s.Conversation.Reference.Value == "" {
		return ""
	}
	if reported == s.Conversation.Reference.Value {
		return ""
	}
	return fmt.Sprintf("statusLine conversation %s differs from saved %s; review recovery before continuing.", shortConversationID(reported), shortConversationID(s.Conversation.Reference.Value))
}

func sanitizeAGYAutoTitle(title string) string {
	title = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(title)))
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return ""
	}
	runes := []rune(title)
	if len(runes) > 80 {
		title = strings.TrimSpace(string(runes[:80]))
	}
	if validateSessionName(title) != nil {
		return ""
	}
	return title
}
