package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	codexStatusSnapshotSchemaVersion = 1
	codexStatusMaxSnapshotBytes      = 256 << 10
	codexQuotaFreshnessWindow        = 10 * time.Minute
)

type codexStatusModelSnapshot struct {
	ID             string `json:"id,omitempty"`
	DisplayName    string `json:"display_name,omitempty"`
	Provider       string `json:"provider,omitempty"`
	ReasoningLevel string `json:"reasoning_level,omitempty"`
	ServiceTier    string `json:"service_tier,omitempty"`
	Fast           bool   `json:"fast,omitempty"`
}

type codexStatusContextSnapshot struct {
	UsedPercentage    *int   `json:"used_percentage,omitempty"`
	UsedTokens        *int64 `json:"used_tokens,omitempty"`
	ContextWindowSize int64  `json:"context_window_size,omitempty"`
}

type codexStatusCacheSnapshot struct {
	OverallAvailable bool `json:"overall_available,omitempty"`
	OverallPercent   int  `json:"overall_percent,omitempty"`
	TurnAvailable    bool `json:"turn_available,omitempty"`
	TurnPercent      int  `json:"turn_percent,omitempty"`
}

type codexStatusBillingSnapshot struct {
	Kind           string     `json:"kind,omitempty"` // "official", "magpie_balance", "magpie_quota", "magpie_unknown", "waiting"
	ProviderLabel  string     `json:"provider_label,omitempty"`
	BalanceText    string     `json:"balance_text,omitempty"`
	Rem5h          *float64   `json:"rem_5h,omitempty"`
	Rem7d          *float64   `json:"rem_7d,omitempty"`
	QuotaUpdatedAt *time.Time `json:"quota_updated_at,omitempty"`
	QuotaExhausted bool       `json:"quota_exhausted,omitempty"`
}

// QuotaExhaustedAt reports whether the snapshot has fresh, known official or
// Magpie quota telemetry showing an exhausted 5h or 7d window. Missing, stale,
// or balance-routed snapshots return false (unknown / not quota-limited).
// When Billing.QuotaUpdatedAt is present (e.g. cached Magpie quota across
// render retries), freshness is measured from the last successful quota fetch
// rather than the last status-line render time.
func (s *codexStatusSnapshot) QuotaExhaustedAt(now time.Time) bool {
	if s == nil {
		return false
	}
	refTime := s.UpdatedAt
	if s.Billing.QuotaUpdatedAt != nil && !s.Billing.QuotaUpdatedAt.IsZero() {
		refTime = *s.Billing.QuotaUpdatedAt
	}
	if refTime.IsZero() {
		return false
	}
	if now.Sub(refTime) > codexQuotaFreshnessWindow {
		return false
	}
	if s.Billing.Kind != "official" && s.Billing.Kind != "magpie_quota" {
		return false
	}
	if s.Billing.Rem5h != nil && *s.Billing.Rem5h <= 0 {
		return true
	}
	if s.Billing.Rem7d != nil && *s.Billing.Rem7d <= 0 {
		return true
	}
	return false
}

func (s *codexStatusSnapshot) QuotaExhausted() bool {
	return s.QuotaExhaustedAt(time.Now().UTC())
}

// codexStatusSnapshot is the strict allowlisted local snapshot stored at mode 0600
// under <bridgeHome>/runtime/codex-statusline/<workspace>/<session>/<run>.json.
// Never stores prompts, transcripts, API keys, or raw URLs.
type codexStatusSnapshot struct {
	SchemaVersion int                         `json:"schema_version"`
	WorkspaceID   string                      `json:"workspace_id"`
	SessionID     string                      `json:"session_id"`
	RunToken      string                      `json:"run_token"`
	UpdatedAt     time.Time                   `json:"updated_at"`
	ThreadID      string                      `json:"thread_id,omitempty"`
	AgentState    string                      `json:"agent_state,omitempty"`
	Model         *codexStatusModelSnapshot   `json:"model,omitempty"`
	Context       *codexStatusContextSnapshot `json:"context,omitempty"`
	Cache         codexStatusCacheSnapshot    `json:"cache"`
	Billing       codexStatusBillingSnapshot  `json:"billing"`
}

func codexStatusSnapshotPath(stateRoot, workspaceID, sessionID, runToken string) (string, error) {
	if !filepath.IsAbs(stateRoot) {
		return "", errors.New("state root must be absolute")
	}
	if workspaceID == "" {
		workspaceID = "local"
	}
	if !validAGYSnapshotSegment(workspaceID) || !validAGYSnapshotSegment(sessionID) || !validAGYSnapshotSegment(runToken) {
		return "", errors.New("invalid Codex snapshot index key")
	}
	return filepath.Join(filepath.Clean(stateRoot), "runtime", "codex-statusline", workspaceID, sessionID, runToken+".json"), nil
}

func writeCodexStatusSnapshot(stateRoot string, snap codexStatusSnapshot) error {
	if !snap.UpdatedAt.IsZero() {
		snap.Billing.QuotaExhausted = snap.QuotaExhaustedAt(snap.UpdatedAt)
	}
	path, err := codexStatusSnapshotPath(stateRoot, snap.WorkspaceID, snap.SessionID, snap.RunToken)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(path, append(data, '\n'))
}

func readCodexStatusSnapshot(stateRoot, workspaceID, sessionID, runToken string) (*codexStatusSnapshot, error) {
	path, err := codexStatusSnapshotPath(stateRoot, workspaceID, sessionID, runToken)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > codexStatusMaxSnapshotBytes {
		return nil, errors.New("invalid Codex status snapshot file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap codexStatusSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, err
	}
	ws := workspaceID
	if ws == "" {
		ws = "local"
	}
	if snap.SchemaVersion != codexStatusSnapshotSchemaVersion || snap.WorkspaceID != ws || snap.SessionID != sessionID || snap.RunToken != runToken {
		return nil, errors.New("Codex status snapshot index mismatch")
	}
	snap.Billing.QuotaExhausted = snap.QuotaExhausted()
	return &snap, nil
}

func confirmedCodexThreadID(s session) string {
	if s.Conversation != nil && s.Conversation.Reference.Agent == "codex" && s.Conversation.Reference.Kind == "id" && validCodexID(s.Conversation.Reference.Value) {
		return s.Conversation.Reference.Value
	}
	if validCodexID(s.CodexSessionID) {
		return s.CodexSessionID
	}
	return ""
}

func loadSessionCodexStatus(s session) *codexStatusSnapshot {
	if s.CLI != "codex" || s.ID == "" || s.RunToken == "" || recoveryConflict(s) || retiredCodexIdentity(s) {
		return nil
	}
	expectedThread := confirmedCodexThreadID(s)
	root, err := bridgeHome()
	if err == nil {
		if snap, readErr := readCodexStatusSnapshot(root, sessionWorkspaceID(s), s.ID, s.RunToken); readErr == nil {
			if expectedThread != "" && snap.ThreadID != "" && snap.ThreadID != expectedThread {
				return nil
			}
			return snap
		}
	}
	// Passive fallback for Inherit Codex sessions: inspect only the bound Profile's
	// rollout tail for a verified (same-run or observed/reviewed resumed) conversation.
	if harborStatusLineSelected(s) || s.CodexHome == "" || s.Conversation == nil {
		return nil
	}
	if s.Conversation.RunToken != s.RunToken && s.Conversation.Status != "observed" && s.Conversation.Status != "reviewed" {
		return nil
	}
	ref := s.Conversation.Reference
	if ref.Agent != "codex" || ref.Kind != "id" || !validCodexID(ref.Value) {
		return nil
	}
	path := locateCodexRolloutPath(s.CodexHome, ref.Value)
	if path == "" {
		return nil
	}
	obs := readRolloutDualAndContext(s.CodexHome, path, ref.Value, "")
	if obs.Model == "" && !obs.OverallCache.Known && !obs.LastTurnCache.Known && obs.ContextWindowSize <= 0 {
		return nil
	}
	if s.LastStartedAt != nil && !obs.UpdatedAt.IsZero() && obs.UpdatedAt.Before(*s.LastStartedAt) {
		return nil
	}
	snap := &codexStatusSnapshot{
		SchemaVersion: codexStatusSnapshotSchemaVersion,
		WorkspaceID:   sessionWorkspaceID(s),
		SessionID:     s.ID,
		RunToken:      s.RunToken,
		UpdatedAt:     obs.UpdatedAt,
		ThreadID:      ref.Value,
		Cache: codexStatusCacheSnapshot{
			OverallAvailable: obs.OverallCache.Known,
			OverallPercent:   obs.OverallCache.Percent,
			TurnAvailable:    obs.LastTurnCache.Known,
			TurnPercent:      obs.LastTurnCache.Percent,
		},
	}
	if obs.Model != "" {
		snap.Model = &codexStatusModelSnapshot{ID: obs.Model, DisplayName: obs.Model}
	}
	if obs.ContextWindowSize > 0 {
		ctx := &codexStatusContextSnapshot{ContextWindowSize: obs.ContextWindowSize}
		if obs.UsedTokens > 0 {
			tok := obs.UsedTokens
			ctx.UsedTokens = &tok
			pct := int(math.Round(clampFloat(float64(obs.UsedTokens)*100.0/float64(obs.ContextWindowSize), 0, 100)))
			ctx.UsedPercentage = &pct
		}
		snap.Context = ctx
	}
	return snap
}

func cleanupSessionCodexSnapshots(s session) {
	if s.CLI != "codex" || s.ID == "" {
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
	_ = os.RemoveAll(filepath.Join(filepath.Clean(root), "runtime", "codex-statusline", ws, s.ID))
}

func formatCodexStatusModelDisplay(m *codexStatusModelSnapshot) string {
	if m == nil {
		return ""
	}
	name := strings.TrimSpace(cleanUI(m.DisplayName))
	if name == "" {
		name = strings.TrimSpace(cleanUI(m.ID))
	}
	if name == "" {
		return ""
	}
	if lvl := strings.TrimSpace(cleanUI(m.ReasoningLevel)); lvl != "" {
		name += " " + lvl
	}
	if m.Fast {
		name += " · Fast"
	}
	return name
}

func formatCodexStatusContextSummary(ctx *codexStatusContextSnapshot, includeWindow bool) string {
	if ctx == nil || ctx.UsedPercentage == nil {
		return "Ctx --"
	}
	if includeWindow && ctx.ContextWindowSize > 0 {
		return fmt.Sprintf("Ctx %d%% (%s)", *ctx.UsedPercentage, formatCompactTokenCount(ctx.ContextWindowSize))
	}
	return fmt.Sprintf("Ctx %d%%", *ctx.UsedPercentage)
}

func formatCodexStatusCachePreview(c codexStatusCacheSnapshot, expanded bool) string {
	if !expanded {
		if c.OverallAvailable {
			return fmt.Sprintf("Cache %d%%", c.OverallPercent)
		}
		if c.TurnAvailable {
			return fmt.Sprintf("Cache %d%%", c.TurnPercent)
		}
		return "Cache --"
	}
	overall := "--"
	if c.OverallAvailable {
		overall = fmt.Sprintf("%d%%", c.OverallPercent)
	}
	turn := "--"
	if c.TurnAvailable {
		turn = fmt.Sprintf("%d%%", c.TurnPercent)
	}
	if !c.OverallAvailable && !c.TurnAvailable {
		return "Cache --"
	}
	return fmt.Sprintf("Cache %s (turn %s)", overall, turn)
}

func codexQuotaRemainingRole(rem float64) string {
	switch {
	case rem >= 70.0:
		return "ok"
	case rem >= 30.0:
		return "warn"
	default:
		return "bad"
	}
}
