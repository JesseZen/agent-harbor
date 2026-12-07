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
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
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
	agyMaxSeenConversations        = 16
)

var agyStatusLockTimeout = 2 * time.Second

// agyStatusLineInput matches the official Antigravity CLI statusLine stdin JSON schema.
// Only allowlisted telemetry fields are decoded; message text, prompts, transcripts,
// and credentials are never read or stored.
type agyStatusLineInput struct {
	CWD               string                    `json:"cwd"`
	SessionID         string                    `json:"session_id"`
	ConversationID    string                    `json:"conversation_id"`
	ConversationTitle string                    `json:"conversation_title"`
	TranscriptPath    string                    `json:"transcript_path"`
	Version           string                    `json:"version"`
	Product           string                    `json:"product"`
	Model             *agyStatusLineModel       `json:"model"`
	Workspace         *agyStatusLineWorkspace   `json:"workspace"`
	ContextWindow     *agyStatusLineContext     `json:"context_window"`
	Exceeds200kTokens *bool                     `json:"exceeds_200k_tokens"`
	Quota             map[string]agyQuotaBucket `json:"quota"`
	AgentState        string                    `json:"agent_state"`
	VCS               *agyStatusLineVCS         `json:"vcs"`
	Sandbox           *agyStatusLineSandbox     `json:"sandbox"`
	Subagents         []agyStatusLineSubagent   `json:"subagents"`
	TaskCount         int                       `json:"task_count"`
	Vim               *agyStatusLineVim         `json:"vim"`
	Email             string                    `json:"email"`
	PlanTier          string                    `json:"plan_tier"`
	CycleMode         string                    `json:"cycle_mode"`
	TerminalWidth     int                       `json:"terminal_width"`
}

type agyStatusLineWorkspace struct {
	CurrentDir string `json:"current_dir,omitempty"`
	ProjectDir string `json:"project_dir,omitempty"`
}

type agyStatusLineVCS struct {
	Type   string `json:"type,omitempty"`
	Branch string `json:"branch,omitempty"`
	Dirty  bool   `json:"dirty,omitempty"`
}

type agyStatusLineSandbox struct {
	Enabled bool `json:"enabled,omitempty"`
}

type agyStatusLineSubagent struct {
	Status string `json:"status,omitempty"`
}

type agyStatusLineVim struct {
	Mode string `json:"mode,omitempty"`
}

type agyStatusLineModel struct {
	ID          string `json:"id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Effort      string `json:"effort,omitempty"`
}

type agyStatusLineContext struct {
	TotalInputTokens    int64                      `json:"total_input_tokens"`
	TotalOutputTokens   *int64                     `json:"total_output_tokens"`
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
	TotalOutputTokens   *int64   `json:"total_output_tokens,omitempty"`
	Exceeds200kTokens   *bool    `json:"exceeds_200k_tokens,omitempty"`
	AutoCompactOverride string   `json:"auto_compact_override,omitempty"`
}

type agyOutputRate struct {
	ActiveTime time.Duration `json:"active_time_ns,omitempty"`
	TurnTokens int64         `json:"turn_tokens,omitempty"`
	TPS        int64         `json:"tps,omitempty"`
}

type agyCacheSnapshot struct {
	Available                bool     `json:"available"`
	HitRatePercent           *float64 `json:"hit_rate_percent,omitempty"`
	UnavailableReason        string   `json:"unavailable_reason,omitempty"`
	InputTokens              int64    `json:"input_tokens,omitempty"`
	CacheReadTokens          int64    `json:"cache_read_tokens,omitempty"`
	CacheCreateTokens        int64    `json:"cache_creation_tokens,omitempty"`
	OverallAvailable         bool     `json:"overall_available,omitempty"`
	OverallHitRatePercent    *float64 `json:"overall_hit_rate_percent,omitempty"`
	OverallUnavailableReason string   `json:"overall_unavailable_reason,omitempty"`
	TotalEvalInputTokens     int64    `json:"total_eval_input_tokens,omitempty"`
	TotalCacheReadTokens     int64    `json:"total_cache_read_tokens,omitempty"`
	TranscriptSize           int64    `json:"transcript_size,omitempty"`
	TranscriptMtimeNs        int64    `json:"transcript_mtime_ns,omitempty"`
	LastAccumulatedStepKey   string   `json:"last_accumulated_step_key,omitempty"`
}

// agyStatusSnapshot is the strict allowlisted local snapshot stored at mode 0600
// under <bridgeHome>/runtime/agy-statusline/<workspace>/<session>/<run>.json.
type agyStatusSnapshot struct {
	SchemaVersion       int                       `json:"schema_version"`
	WorkspaceID         string                    `json:"workspace_id"`
	SessionID           string                    `json:"session_id"`
	RunToken            string                    `json:"run_token"`
	UpdatedAt           time.Time                 `json:"updated_at"`
	ConversationID      string                    `json:"conversation_id,omitempty"`
	SeenConversationIDs []string                  `json:"seen_conversation_ids,omitempty"`
	ConversationTitle   string                    `json:"conversation_title,omitempty"`
	WorkingDir          string                    `json:"working_dir,omitempty"`
	VCSBranch           string                    `json:"vcs_branch,omitempty"`
	VCSDirty            bool                      `json:"vcs_dirty,omitempty"`
	SandboxEnabled      bool                      `json:"sandbox_enabled,omitempty"`
	VimMode             string                    `json:"vim_mode,omitempty"`
	RunningSubagents    int                       `json:"running_subagents,omitempty"`
	TaskCount           int                       `json:"task_count,omitempty"`
	Model               *agyStatusLineModel       `json:"model,omitempty"`
	Context             *agyContextSnapshot       `json:"context,omitempty"`
	OutputRate          agyOutputRate             `json:"output_rate,omitzero"`
	Cache               agyCacheSnapshot          `json:"cache"`
	Quota               map[string]agyQuotaBucket `json:"quota,omitempty"`
	Email               string                    `json:"email,omitempty"`
	PlanTier            string                    `json:"plan_tier,omitempty"`
	AgentState          string                    `json:"agent_state,omitempty"`
	CycleMode           string                    `json:"cycle_mode,omitempty"`
	ClientVersion       string                    `json:"client_version,omitempty"`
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
	quiet := flags.Bool("quiet", false, "Record snapshot passively without printing Harbor status line")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: _agy-statusline --workspace ID --session ID --run TOKEN [--state-dir DIR] [--chain CMD] [--quiet]")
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
	sidClean := strings.TrimSpace(*sessionID)
	runClean := strings.TrimSpace(*runToken)
	root := strings.TrimSpace(*stateDir)
	if root == "" {
		root, _ = bridgeHome()
	}
	var snap agyStatusSnapshot
	if root != "" && sidClean != "" && runClean != "" {
		lockFile, lockErr := lockAGYStatusSnapshotRun(root, ws, sidClean, runClean)
		if lockErr != nil {
			if stderr != nil {
				fmt.Fprintf(stderr, "agy-statusline snapshot warning: %v\n", lockErr)
			}
			// Render from the current input without overwriting a locked/newer on-disk snapshot.
			snap = buildAGYStatusSnapshotWithPrev(ws, sidClean, runClean, input, nil, ts)
		} else {
			var prevSnap *agyStatusSnapshot
			prevSnap, _ = readAGYStatusSnapshot(root, ws, sidClean, runClean)
			candidate := buildAGYStatusSnapshotWithPrev(ws, sidClean, runClean, input, prevSnap, ts)
			var writeErr error
			if prevSnap != nil && !prevSnap.UpdatedAt.IsZero() && ts.Before(prevSnap.UpdatedAt) {
				// Out-of-order late writer: preserve the newer snapshot and only merge SeenConversationIDs.
				snap = *prevSnap
				merged := mergeSeenConversationIDs(prevSnap, candidate.ConversationID)
				if !slices.Equal(snap.SeenConversationIDs, merged) {
					snap.SeenConversationIDs = merged
					writeErr = writeAGYStatusSnapshot(root, snap)
				}
			} else {
				snap = candidate
				if snap.SessionID != "" && snap.RunToken != "" {
					writeErr = writeAGYStatusSnapshot(root, snap)
				}
			}
			unlockAGYStatusSnapshotRun(lockFile)
			if writeErr != nil && stderr != nil {
				fmt.Fprintf(stderr, "agy-statusline snapshot warning: %v\n", writeErr)
			} else if writeErr == nil && snap.SessionID != "" && snap.RunToken != "" {
				maybeRearmContextNoticeFromAGYSnapshot(root, snap, snap.UpdatedAt)
			}
		}
	} else {
		snap = buildAGYStatusSnapshotWithPrev(ws, sidClean, runClean, input, nil, ts)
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
	if *quiet {
		return nil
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
	return buildAGYStatusSnapshotWithPrev(workspaceID, sessionID, runToken, in, nil, now)
}

func buildAGYStatusSnapshotWithPrev(workspaceID, sessionID, runToken string, in agyStatusLineInput, prev *agyStatusSnapshot, now time.Time) agyStatusSnapshot {
	convID := sanitizeSnapshotToken(in.ConversationID, 256)
	if convID == "" {
		convID = sanitizeSnapshotToken(in.SessionID, 256)
	}
	title := sanitizeSnapshotString(in.ConversationTitle, 200)
	if title == "" && prev != nil && prev.ConversationID != "" && prev.ConversationID == convID {
		title = prev.ConversationTitle
	}
	workDir := ""
	if in.Workspace != nil && strings.TrimSpace(in.Workspace.CurrentDir) != "" {
		workDir = sanitizeSnapshotString(in.Workspace.CurrentDir, 512)
	} else if strings.TrimSpace(in.CWD) != "" {
		workDir = sanitizeSnapshotString(in.CWD, 512)
	}
	runningSubs := 0
	for _, sa := range in.Subagents {
		if strings.EqualFold(strings.TrimSpace(sa.Status), "running") {
			runningSubs++
		}
	}
	snap := agyStatusSnapshot{
		SchemaVersion:       agyStatusSnapshotSchemaVersion,
		WorkspaceID:         sanitizeSnapshotToken(workspaceID, 128),
		SessionID:           sanitizeSnapshotToken(sessionID, 128),
		RunToken:            sanitizeSnapshotToken(runToken, 128),
		UpdatedAt:           now.UTC(),
		ConversationID:      convID,
		SeenConversationIDs: mergeSeenConversationIDs(prev, convID),
		ConversationTitle:   title,
		WorkingDir:          workDir,
		RunningSubagents:    runningSubs,
		TaskCount:           max(0, in.TaskCount),
		Cache:               computeAGYDualCache(in, prev, convID),
		Email:               sanitizeSnapshotString(in.Email, 160),
		PlanTier:            sanitizeSnapshotString(in.PlanTier, 80),
		AgentState:          sanitizeSnapshotToken(strings.ToLower(in.AgentState), 40),
		CycleMode:           sanitizeSnapshotToken(strings.ToLower(in.CycleMode), 40),
		ClientVersion:       sanitizeSnapshotToken(in.Version, 80),
	}
	if in.VCS != nil && strings.TrimSpace(in.VCS.Branch) != "" {
		snap.VCSBranch = sanitizeSnapshotString(in.VCS.Branch, 80)
		snap.VCSDirty = in.VCS.Dirty
	}
	if in.Sandbox != nil {
		snap.SandboxEnabled = in.Sandbox.Enabled
	}
	if in.Vim != nil && strings.TrimSpace(in.Vim.Mode) != "" {
		snap.VimMode = sanitizeSnapshotToken(strings.ToLower(in.Vim.Mode), 32)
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
			if in.ContextWindow.TotalOutputTokens != nil && *in.ContextWindow.TotalOutputTokens >= 0 {
				ctxSnap.TotalOutputTokens = in.ContextWindow.TotalOutputTokens
			}
		}
		if in.Exceeds200kTokens != nil {
			v := *in.Exceeds200kTokens
			ctxSnap.Exceeds200kTokens = &v
		}
		if override := normalizeAGYAutoCompact(os.Getenv(agyAutoCompactEnv)); validAGYAutoCompact(override) {
			ctxSnap.AutoCompactOverride = override
		}
		snap.Context = ctxSnap
	}
	snap.OutputRate = measureAGYOutputRate(snap, prev)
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

func measureAGYOutputRate(snap agyStatusSnapshot, prev *agyStatusSnapshot) agyOutputRate {
	if prev == nil || snap.ConversationID == "" || snap.ConversationID != prev.ConversationID ||
		snap.Model == nil || prev.Model == nil || *snap.Model != *prev.Model ||
		snap.Context == nil || prev.Context == nil ||
		snap.Context.TotalOutputTokens == nil || prev.Context.TotalOutputTokens == nil {
		return agyOutputRate{}
	}
	delta := *snap.Context.TotalOutputTokens - *prev.Context.TotalOutputTokens
	if delta < 0 {
		return agyOutputRate{}
	}

	rate := prev.OutputRate
	// AGY calls the footer on state changes. Count time until the next sample
	// only when the previous sample was working, including the final update.
	if prev.AgentState == "working" {
		rate.ActiveTime += max(0, snap.UpdatedAt.Sub(prev.UpdatedAt))
	}
	if delta > 0 && rate.ActiveTime > 0 {
		rate.TurnTokens += delta
		seconds := max(time.Second, rate.ActiveTime).Seconds()
		rate.TPS = max(1, int64(math.Round(float64(rate.TurnTokens)/seconds)))
	}
	if !isBusyAGYAgentState(snap.AgentState) {
		rate.ActiveTime, rate.TurnTokens = 0, 0
	}
	return rate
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

func computeAGYCacheMetrics(in agyStatusLineInput) agyCacheSnapshot {
	return computeAGYDualCache(in, nil, sanitizeSnapshotToken(in.ConversationID, 256))
}

// computeAGYSingleTurnCache calculates single-turn cache hit rate strictly from the
// current payload (never carrying over prior turns).
func computeAGYSingleTurnCache(in agyStatusLineInput) agyCacheSnapshot {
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

func mergeSeenConversationIDs(prev *agyStatusSnapshot, current string) []string {
	var seen []string
	appendID := func(raw string) {
		id := sanitizeSnapshotToken(raw, 256)
		if id == "" || slices.Contains(seen, id) {
			return
		}
		if len(seen) < agyMaxSeenConversations {
			seen = append(seen, id)
			return
		}
		// Keep the initial foreground ID in seen[0] and slide recent distinct IDs.
		seen = append(seen[:1], append(seen[2:], id)...)
	}
	if prev != nil {
		for _, id := range prev.SeenConversationIDs {
			appendID(id)
		}
		appendID(prev.ConversationID)
	}
	appendID(current)
	return seen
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

func lockAGYStatusSnapshotRun(stateRoot, workspaceID, sessionID, runToken string) (*os.File, error) {
	snapPath, err := agyStatusSnapshotPath(stateRoot, workspaceID, sessionID, runToken)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(snapPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lockPath := strings.TrimSuffix(snapPath, ".json") + ".lock"
	if info, statErr := os.Lstat(lockPath); statErr == nil && !info.Mode().IsRegular() {
		return nil, errors.New("invalid AGY status lock file")
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	_ = f.Chmod(0600)
	deadline := time.Now().Add(agyStatusLockTimeout)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, errors.New("timed out acquiring AGY status snapshot lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func unlockAGYStatusSnapshotRun(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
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
	return buildAGYStatusLineSettingsFor(workspaceLaunchExecutable(root, ahBin), root, s, runToken, env)
}

func buildAGYStatusLineSettingsFor(ahBin, stateRoot string, s session, runToken string, env []string) (string, error) {
	ws := sessionWorkspaceID(s)
	if !validAGYSnapshotSegment(ws) || !validAGYSnapshotSegment(s.ID) || !validAGYSnapshotSegment(runToken) {
		return "", errors.New("invalid AGY statusLine routing metadata")
	}
	statusLineMode := ""
	if s.AGYOptions != nil {
		statusLineMode = strings.TrimSpace(s.AGYOptions.StatusLine)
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
	padding := 0
	stackWithDefault := false
	if statusLineMode == "harbor" {
		// Explicit Harbor AGY status line: replace built-in bar with Harbor's
		// single-stream AGY-native status line without mutating settings.json.
		stackWithDefault = false
	} else if userActive && chainCmd != "" && !strings.Contains(chainCmd, "_agy-statusline") {
		// Inherit with user's configured statusLine: record snapshot then chain-forward.
		cmdParts = append(cmdParts, "--chain", shellQuote(chainCmd))
		if userCfg.Padding != nil && *userCfg.Padding >= 0 {
			padding = *userCfg.Padding
		}
		if userCfg.StackWithDefault != nil {
			stackWithDefault = *userCfg.StackWithDefault
		}
	} else {
		// Inherit (default): keep AGY's built-in status line via stack_with_default=true
		// and silent stdout (--quiet) while still recording passive snapshots for Harbor.
		cmdParts = append(cmdParts, "--quiet")
		stackWithDefault = true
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

func formatAGYOverallCacheSummary(c agyCacheSnapshot) string {
	if c.OverallAvailable && c.OverallHitRatePercent != nil {
		return fmt.Sprintf("%d%%", int(math.Round(clampFloat(*c.OverallHitRatePercent, 0, 100))))
	}
	return "--"
}

func formatAGYOverallOrTurnCacheSummary(c agyCacheSnapshot, includeReason bool) string {
	if c.OverallAvailable && c.OverallHitRatePercent != nil {
		return fmt.Sprintf("%d%%", int(math.Round(clampFloat(*c.OverallHitRatePercent, 0, 100))))
	}
	return formatAGYCacheSummary(c, includeReason)
}

func formatAGYCachePreview(c agyCacheSnapshot, expanded bool) string {
	if !expanded {
		return "Cache " + formatAGYOverallOrTurnCacheSummary(c, false)
	}
	overall := "--"
	if c.OverallAvailable && c.OverallHitRatePercent != nil {
		overall = fmt.Sprintf("%d%%", int(math.Round(clampFloat(*c.OverallHitRatePercent, 0, 100))))
	}
	turn := formatAGYCacheSummary(c, false)
	if overall == "--" && turn == "--" {
		return "Cache --"
	}
	return fmt.Sprintf("Cache %s (turn %s)", overall, turn)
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
	ID        string
	Name      string
	Compact   string
	ShortKey  string
	Short     *agyQuotaBucket
	WeeklyKey string
	Weekly    *agyQuotaBucket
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

const (
	agyRGBHint       = "102;104;109" // #66686d (? for shortcuts)
	agyRGBSep        = "104;106;111" // #686a6f (· separator & — unknown)
	agyRGBLabel      = "122;125;132" // #7a7d84 (ctx / cache / window labels)
	agyRGBModel      = "151;153;156" // #97999c (Gemini 4 Neon · high)
	agyRGBPath       = "139;155;176" // #8b9bb0 (directory)
	agyRGBTitle      = "143;170;196" // #8faac4 (conversation title)
	agyRGBModeAuto   = "236;200;122" // #ecc87a (auto mode & warning quota)
	agyRGBModePlan   = "137;196;232" // #89c4e8 (plan mode)
	agyRGBModeAccept = "159;208;150" // #9fd096 (accept-edits & sandbox)
	agyRGBCache      = "143;191;185" // #8fbfb9 (overall cache %)
	agyRGBHealthy    = "156;207;151" // #9ccf97 (>=70% quota)
	agyRGBCritical   = "229;143;140" // #e58f8c (<30% quota / >=90% ctx)
	agyRGBActivity   = "168;156;200" // #a89cc8 (running subagents / tasks)
)

func agyPaintRGB(rgb, text string, noColor bool) string {
	if noColor || text == "" || rgb == "" {
		return text
	}
	return "\x1b[38;2;" + rgb + "m" + text + "\x1b[0m"
}

func formatAGYNativeModelAndEffort(m *agyStatusLineModel) (modelName, effort string) {
	if m == nil {
		return "", ""
	}
	name := strings.TrimSpace(cleanUI(m.DisplayName))
	if name == "" {
		name = strings.TrimSpace(cleanUI(m.ID))
	}
	effort = strings.ToLower(strings.TrimSpace(cleanUI(m.Effort)))
	// Strip trailing " (High)" / " (Medium)" / etc. from DisplayName to mirror
	// AGY's native `Gemini 4 Neon · high` separation without duplicating effort.
	for _, known := range []string{"xhigh", "medium", "high", "low", "max"} {
		suffix := " (" + known + ")"
		if len(name) > len(suffix) && strings.EqualFold(name[len(name)-len(suffix):], suffix) {
			name = strings.TrimSpace(name[:len(name)-len(suffix)])
			if effort == "" {
				effort = known
			}
			break
		}
	}
	if effort == "" && m.ID != "" {
		if _, emb := agyModelEmbeddedEffort(m.ID); emb != "" {
			effort = emb
		}
	}
	return name, effort
}

func formatAGYStatusLineDir(cwd string, narrow bool) string {
	cwd = strings.TrimSpace(cleanUI(cwd))
	if cwd == "" {
		return ""
	}
	cleaned := filepath.Clean(cwd)
	if narrow {
		base := filepath.Base(cleaned)
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := filepath.Clean(home)
		if cleaned == cleanHome {
			return "~"
		}
		if strings.HasPrefix(cleaned, cleanHome+string(filepath.Separator)) {
			rel := "~" + cleaned[len(cleanHome):]
			if len([]rune(rel)) <= 38 {
				return rel
			}
		}
	}
	if len([]rune(cleaned)) <= 38 {
		return cleaned
	}
	base := filepath.Base(cleaned)
	if base != "" && base != "." && base != "/" {
		return base
	}
	return cleaned
}

func formatAGYNativeQuotaBucket(b agyQuotaBucket, noColor bool) string {
	switch {
	case b.Disabled:
		return agyPaintRGB(agyRGBSep, "disabled", noColor)
	case b.RemainingFraction != nil:
		pct := agyQuotaFractionPercent(*b.RemainingFraction)
		pctText := fmt.Sprintf("%d%%", pct)
		rgb := agyRGBCritical
		switch {
		case pct >= 70:
			rgb = agyRGBHealthy
		case pct >= 30:
			rgb = agyRGBModeAuto
		}
		return agyPaintRGB(rgb, pctText, noColor)
	case b.RemainingAmount != nil:
		return agyPaintRGB(agyRGBModel, formatAGYQuotaAmount(*b.RemainingAmount, b.Unit), noColor)
	default:
		return ""
	}
}

// renderAGYStatusLine renders Harbor's single-stream status line matching
// Antigravity CLI's native minimalist palette (`auto · Gemini 4 Neon · high`),
// keeping `? for shortcuts` on the left when wide and wrapping cleanly at
// segment boundaries on narrow terminals so Cache and Quota are never chopped off.
func renderAGYStatusLine(snap agyStatusSnapshot, terminalWidth int, noColor, ascii bool) string {
	rawSep := " · "
	unknownDash := "—"
	ellipsis := "…"
	if ascii {
		rawSep = " | "
		unknownDash = "--"
		ellipsis = "..."
	}
	styledSep := agyPaintRGB(agyRGBSep, rawSep, noColor)
	narrow := terminalWidth > 0 && terminalWidth < 88

	segments := make([]string, 0, 10)

	// 1. Mode / Sandbox / Vim tokens (matching native `auto · Gemini 4 Neon · high` order)
	if mode := strings.ToLower(strings.TrimSpace(cleanUI(snap.CycleMode))); mode != "" {
		modeRGB := agyRGBModeAuto
		switch mode {
		case "plan":
			modeRGB = agyRGBModePlan
		case "accept-edits":
			modeRGB = agyRGBModeAccept
		}
		segments = append(segments, agyPaintRGB(modeRGB, mode, noColor))
	}
	if snap.SandboxEnabled {
		segments = append(segments, agyPaintRGB(agyRGBModeAccept, "sandbox", noColor))
	}
	if snap.VimMode != "" {
		segments = append(segments, agyPaintRGB(agyRGBModel, "vim:"+cleanUI(snap.VimMode), noColor))
	}

	// 2. Model & Effort (`Gemini 4 Neon · high`)
	if modelName, effort := formatAGYNativeModelAndEffort(snap.Model); modelName != "" {
		segments = append(segments, agyPaintRGB(agyRGBModel, modelName, noColor))
		if effort != "" {
			segments = append(segments, agyPaintRGB(agyRGBModel, effort, noColor))
		}
	}

	// 3. Directory (+ optional VCS branch) & Conversation title
	if dir := formatAGYStatusLineDir(snap.WorkingDir, narrow); dir != "" {
		dirSeg := agyPaintRGB(agyRGBPath, dir, noColor)
		if snap.VCSBranch != "" && !narrow {
			br := cleanUI(snap.VCSBranch)
			if snap.VCSDirty {
				br += "*"
			}
			dirSeg += " " + agyPaintRGB(agyRGBLabel, br, noColor)
		}
		segments = append(segments, dirSeg)
	}
	if title := strings.TrimSpace(cleanUI(snap.ConversationTitle)); title != "" {
		if narrow && len([]rune(title)) > 20 {
			r := []rune(title)
			title = string(r[:19]) + ellipsis
		}
		segments = append(segments, agyPaintRGB(agyRGBTitle, title, noColor))
	}

	// 4. Active subagents / background tasks (only when > 0)
	if snap.RunningSubagents > 0 {
		word := "agents"
		if snap.RunningSubagents == 1 {
			word = "agent"
		}
		segments = append(segments, agyPaintRGB(agyRGBActivity, fmt.Sprintf("%d %s", snap.RunningSubagents, word), noColor))
	}
	if snap.TaskCount > 0 {
		word := "tasks"
		if snap.TaskCount == 1 {
			word = "task"
		}
		segments = append(segments, agyPaintRGB(agyRGBActivity, fmt.Sprintf("%d %s", snap.TaskCount, word), noColor))
	}

	// 5. Context (`ctx 42%` or `ctx —`)
	if snap.Context != nil && snap.Context.UsedPercentage != nil {
		pct := int(math.Round(clampFloat(*snap.Context.UsedPercentage, 0, 100)))
		ctxRGB := agyRGBModel
		if pct >= 90 {
			ctxRGB = agyRGBCritical
		} else if pct >= 75 {
			ctxRGB = agyRGBModeAuto
		}
		valTxt := fmt.Sprintf("%d%%", pct)
		if !narrow && snap.Context.ContextWindowSize > 0 && terminalWidth == 0 {
			valTxt += " (" + formatCompactTokenCount(snap.Context.ContextWindowSize) + ")"
		}
		segments = append(segments, agyPaintRGB(agyRGBLabel, "ctx ", noColor)+agyPaintRGB(ctxRGB, valTxt, noColor))
	} else {
		segments = append(segments, agyPaintRGB(agyRGBLabel, "ctx ", noColor)+agyPaintRGB(agyRGBSep, unknownDash, noColor))
	}

	// 6. Overall session Cache (`cache 74%` or `cache —`)
	cacheSummary := formatAGYOverallOrTurnCacheSummary(snap.Cache, false)
	if cacheSummary == "--" {
		segments = append(segments, agyPaintRGB(agyRGBLabel, "cache ", noColor)+agyPaintRGB(agyRGBSep, unknownDash, noColor))
	} else {
		segments = append(segments, agyPaintRGB(agyRGBLabel, "cache ", noColor)+agyPaintRGB(agyRGBCache, cacheSummary, noColor))
	}
	if snap.OutputRate.TPS > 0 {
		segments = append(segments, agyPaintRGB(agyRGBActivity, formatCompactTokenCount(snap.OutputRate.TPS)+" TPS", noColor))
	}

	// 7. Active model's Quota (`gemini 5h 96% / 7d 92%` + any credit/extra buckets)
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
			if val := formatAGYNativeQuotaBucket(*g.Short, noColor); val != "" {
				windowParts = append(windowParts, agyPaintRGB(agyRGBLabel, "5h ", noColor)+val)
			}
		}
		if g.Weekly != nil {
			if val := formatAGYNativeQuotaBucket(*g.Weekly, noColor); val != "" {
				windowParts = append(windowParts, agyPaintRGB(agyRGBLabel, "7d ", noColor)+val)
			}
		}
		if len(windowParts) > 0 {
			groupName := strings.ToLower(g.Compact)
			qSeg := agyPaintRGB(agyRGBLabel, groupName+" ", noColor) + strings.Join(windowParts, agyPaintRGB(agyRGBLabel, " / ", noColor))
			if noColor {
				qSeg += " left"
			}
			segments = append(segments, qSeg)
		}
	}
	for _, key := range extras {
		b := snap.Quota[key]
		label := strings.ToLower(agyQuotaBucketLabel(key, b))
		if val := formatAGYNativeQuotaBucket(b, noColor); val != "" {
			segments = append(segments, agyPaintRGB(agyRGBLabel, label+" ", noColor)+val)
		}
	}

	stream := strings.Join(segments, styledSep)
	if terminalWidth <= 0 {
		return stream
	}
	streamW := ansi.StringWidth(stream)
	const leftHint = "? for shortcuts"
	if streamW+len(leftHint)+3 <= terminalWidth {
		pad := terminalWidth - len(leftHint) - streamW
		return agyPaintRGB(agyRGBHint, leftHint, noColor) + strings.Repeat(" ", pad) + stream
	}
	if streamW <= terminalWidth {
		return strings.Repeat(" ", terminalWidth-streamW) + stream
	}
	return wrapAGYStatusSegments(segments, styledSep, rawSep, terminalWidth, ellipsis)
}

func wrapAGYStatusSegments(segments []string, styledSep, rawSep string, width int, ellipsis string) string {
	if width <= 0 || len(segments) == 0 {
		return strings.Join(segments, styledSep)
	}
	sepW := ansi.StringWidth(rawSep)
	var lines []string
	cur := ""
	curW := 0
	for _, seg := range segments {
		segW := ansi.StringWidth(seg)
		if segW > width {
			seg = ansi.Truncate(seg, width, ellipsis)
			segW = ansi.StringWidth(seg)
		}
		if cur == "" {
			cur = seg
			curW = segW
			continue
		}
		if curW+sepW+segW <= width {
			cur += styledSep + seg
			curW += sepW + segW
		} else {
			lines = append(lines, cur)
			cur = seg
			curW = segW
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return strings.Join(lines, "\n")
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
