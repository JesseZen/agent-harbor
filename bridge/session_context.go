package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	contextNoticeSchemaVersion   = 1
	contextNoticeMaxStdinBytes   = 2 << 20
	contextNoticeMaxStateBytes   = 64 << 10
	contextNoticeResetHysteresis = 10.0
	contextNoticeDefaultAt       = "90%"
)

// sessionContextReport is the concise, agent-friendly context usage and
// compaction-headroom summary returned by `ah context [--json] [SESSION_ID]`.
type sessionContextReport struct {
	SessionID              string     `json:"session_id"`
	Name                   string     `json:"name,omitempty"`
	Client                 string     `json:"client"`
	Model                  string     `json:"model,omitempty"`
	ConversationID         string     `json:"conversation_id,omitempty"`
	Status                 string     `json:"status,omitempty"`
	Available              bool       `json:"available"`
	UnavailableReason      string     `json:"unavailable_reason,omitempty"`
	UpdatedAt              *time.Time `json:"updated_at,omitempty"`
	ContextWindowTokens    int64      `json:"context_window_tokens,omitempty"`
	UsedTokens             *int64     `json:"used_tokens,omitempty"`
	UsedTokensEstimated    bool       `json:"used_tokens_estimated,omitempty"`
	UsedPercentage         *float64   `json:"used_percentage,omitempty"`
	RemainingWindowPct     *float64   `json:"remaining_window_percentage,omitempty"`
	AutoCompactSetting     string     `json:"auto_compact_setting,omitempty"`
	EffectiveLimitTokens   int64      `json:"effective_limit_tokens,omitempty"`
	EffectiveLimitSource   string     `json:"effective_limit_source,omitempty"`
	UsedOfLimitPercentage  *float64   `json:"used_of_limit_percentage,omitempty"`
	RemainingToLimitTokens *int64     `json:"remaining_to_limit_tokens,omitempty"`
	RemainingToLimitPct    *float64   `json:"remaining_to_limit_percentage,omitempty"`
	CacheHitRatePercent    *float64   `json:"cache_hit_rate_percent,omitempty"`
	TurnCacheHitPercent    *float64   `json:"turn_cache_hit_percent,omitempty"`
	QuotaExhausted         bool       `json:"quota_exhausted,omitempty"`
	usedOfLimitExact       *float64
}

type agyPreInvocationHookInput struct {
	ConversationID string `json:"conversationId"`
	HookEventName  string `json:"hookEventName"`
	ModelName      string `json:"modelName"`
	InvocationNum  int    `json:"invocationNum"`
}

type contextNoticeState struct {
	SchemaVersion   int       `json:"schema_version"`
	WorkspaceID     string    `json:"workspace_id"`
	SessionID       string    `json:"session_id"`
	RunToken        string    `json:"run_token"`
	ConversationID  string    `json:"conversation_id,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
	TriggeredLevels []float64 `json:"triggered_levels,omitempty"`
	LastUsedOfLimit float64   `json:"last_used_of_limit,omitempty"`
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

// resolveAGYAutoCompactTokens converts a validated AGY_CLI_AUTO_COMPACT_OVERRIDE
// value ("80%", "800K", "0.5M", "700000") into an absolute token count.
// Percentage values require windowTokens > 0.
func resolveAGYAutoCompactTokens(raw string, windowTokens int64) (int64, bool) {
	norm := normalizeAGYAutoCompact(raw)
	if norm == "" || !validAGYAutoCompact(norm) {
		return 0, false
	}
	last := norm[len(norm)-1]
	switch last {
	case '%':
		if windowTokens <= 0 {
			return 0, false
		}
		pct, ok := parsePositiveUnsignedDecimal(norm[:len(norm)-1])
		if !ok || pct <= 0 || pct > 100 {
			return 0, false
		}
		tokens := int64(math.Round(float64(windowTokens) * pct / 100.0))
		if tokens <= 0 {
			tokens = 1
		}
		if tokens > windowTokens {
			tokens = windowTokens
		}
		return tokens, true
	case 'K':
		val, ok := parsePositiveUnsignedDecimal(norm[:len(norm)-1])
		if !ok {
			return 0, false
		}
		tokens := int64(math.Round(val * 1_000))
		if tokens <= 0 {
			return 0, false
		}
		return tokens, true
	case 'M':
		val, ok := parsePositiveUnsignedDecimal(norm[:len(norm)-1])
		if !ok {
			return 0, false
		}
		tokens := int64(math.Round(val * 1_000_000))
		if tokens <= 0 {
			return 0, false
		}
		return tokens, true
	default:
		val, err := strconv.ParseInt(norm, 10, 64)
		if err != nil || val <= 0 {
			return 0, false
		}
		return val, true
	}
}

func readInheritedCodexCompactConfig(codexHome string) (*int64, *int64) {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" || !filepath.IsAbs(codexHome) {
		return nil, nil
	}
	path := filepath.Join(filepath.Clean(codexHome), "config.toml")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	var cfg struct {
		AutoCompactTokenLimit  *int64 `toml:"model_auto_compact_token_limit"`
		PostTurnCompactPercent *int64 `toml:"model_post_turn_compact_threshold_percent"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, nil
	}
	var autoLimit, postTurn *int64
	if cfg.AutoCompactTokenLimit != nil && *cfg.AutoCompactTokenLimit > 0 {
		v := *cfg.AutoCompactTokenLimit
		autoLimit = &v
	}
	if cfg.PostTurnCompactPercent != nil && *cfg.PostTurnCompactPercent > 0 && *cfg.PostTurnCompactPercent <= 100 {
		v := *cfg.PostTurnCompactPercent
		postTurn = &v
	}
	return autoLimit, postTurn
}

// resolveCodexEffectiveCompactLimit computes Codex's effective compaction limit
// from session overrides (falling back to the bound Profile's config.toml only
// for unset fields; an explicit session post-turn value of 0 disables post-turn
// compaction and does not inherit).
func resolveCodexEffectiveCompactLimit(v sessionView, windowTokens int64) (tokens int64, source string, setting string) {
	var autoLimit, postTurn *int64
	hasExplicitAuto := false
	hasExplicitPostTurn := false
	if v.CodexOptions != nil {
		if v.CodexOptions.AutoCompactTokenLimit != nil {
			hasExplicitAuto = true
			if *v.CodexOptions.AutoCompactTokenLimit > 0 {
				val := *v.CodexOptions.AutoCompactTokenLimit
				autoLimit = &val
			}
		}
		if v.CodexOptions.PostTurnCompactPercent != nil {
			hasExplicitPostTurn = true
			if *v.CodexOptions.PostTurnCompactPercent > 0 && *v.CodexOptions.PostTurnCompactPercent <= 100 {
				val := *v.CodexOptions.PostTurnCompactPercent
				postTurn = &val
			}
		}
	}
	if !hasExplicitAuto || !hasExplicitPostTurn {
		inhAuto, inhPost := readInheritedCodexCompactConfig(v.CodexHome)
		if !hasExplicitAuto {
			autoLimit = inhAuto
		}
		if !hasExplicitPostTurn {
			postTurn = inhPost
		}
	}

	var autoTokens int64
	if autoLimit != nil && *autoLimit > 0 {
		autoTokens = *autoLimit
		if windowTokens > 0 && autoTokens > windowTokens {
			autoTokens = windowTokens
		}
	}
	var postTokens int64
	if postTurn != nil && *postTurn > 0 && *postTurn <= 100 && windowTokens > 0 {
		postTokens = int64(math.Round(float64(windowTokens) * float64(*postTurn) / 100.0))
		if postTokens <= 0 {
			postTokens = 1
		}
	}

	switch {
	case autoTokens > 0 && postTokens > 0:
		if postTokens < autoTokens {
			return postTokens, "post_turn_compact", fmt.Sprintf("%d%%", *postTurn)
		}
		return autoTokens, "auto_compact", strconv.FormatInt(*autoLimit, 10)
	case autoTokens > 0:
		return autoTokens, "auto_compact", strconv.FormatInt(*autoLimit, 10)
	case postTokens > 0:
		return postTokens, "post_turn_compact", fmt.Sprintf("%d%%", *postTurn)
	case postTurn != nil:
		return 0, "", fmt.Sprintf("%d%%", *postTurn)
	default:
		return 0, "", ""
	}
}

func applyContextHeadroom(report *sessionContextReport, windowTokens int64, exactUsedTokens *int64, usedPct *float64, remainingWindowPct *float64, limitTokens int64, limitSource string) {
	if windowTokens > 0 {
		report.ContextWindowTokens = windowTokens
	}
	if limitTokens > 0 {
		limit := limitTokens
		if windowTokens > 0 && limit > windowTokens {
			limit = windowTokens
		}
		report.EffectiveLimitTokens = limit
		if limitSource == "" {
			limitSource = "auto_compact"
		}
		report.EffectiveLimitSource = limitSource
	} else if windowTokens > 0 {
		report.EffectiveLimitTokens = windowTokens
		report.EffectiveLimitSource = "context_window"
	}

	hasExactTokens := exactUsedTokens != nil && *exactUsedTokens >= 0
	hasUsedPct := usedPct != nil && !math.IsNaN(*usedPct) && !math.IsInf(*usedPct, 0)
	if !hasExactTokens && !hasUsedPct {
		return
	}

	var usedExact float64
	var usedTok int64
	if hasExactTokens && windowTokens > 0 {
		usedTok = *exactUsedTokens
		usedExact = float64(usedTok)
		rawPct := clampFloat(usedExact*100.0/float64(windowTokens), 0, 100)
		u := round1(rawPct)
		report.UsedPercentage = &u
		if remainingWindowPct != nil && !math.IsNaN(*remainingWindowPct) && !math.IsInf(*remainingWindowPct, 0) {
			r := round1(clampFloat(*remainingWindowPct, 0, 100))
			report.RemainingWindowPct = &r
		} else {
			r := round1(clampFloat(100.0-rawPct, 0, 100))
			report.RemainingWindowPct = &r
		}
		report.UsedTokens = &usedTok
		report.UsedTokensEstimated = false
		report.Available = true
	} else if hasUsedPct {
		rawPct := clampFloat(*usedPct, 0, 100)
		u := round1(rawPct)
		report.UsedPercentage = &u
		if remainingWindowPct != nil && !math.IsNaN(*remainingWindowPct) && !math.IsInf(*remainingWindowPct, 0) {
			r := round1(clampFloat(*remainingWindowPct, 0, 100))
			report.RemainingWindowPct = &r
		} else {
			r := round1(clampFloat(100.0-rawPct, 0, 100))
			report.RemainingWindowPct = &r
		}
		if windowTokens <= 0 {
			return
		}
		usedExact = float64(windowTokens) * rawPct / 100.0
		usedTok = int64(math.Round(usedExact))
		if usedTok < 0 {
			usedTok = 0
		}
		report.UsedTokens = &usedTok
		report.UsedTokensEstimated = true
		report.Available = true
	} else {
		return
	}

	if report.EffectiveLimitTokens > 0 {
		ofLimitExact := math.Max(0, usedExact*100.0/float64(report.EffectiveLimitTokens))
		report.usedOfLimitExact = &ofLimitExact
		ofLimit := round1(ofLimitExact)
		report.UsedOfLimitPercentage = &ofLimit
		remTok := report.EffectiveLimitTokens - usedTok
		if remTok < 0 {
			remTok = 0
		}
		report.RemainingToLimitTokens = &remTok
		remPct := round1(math.Max(0, 100.0-ofLimitExact))
		report.RemainingToLimitPct = &remPct
	}
}

func buildSessionContextReport(v sessionView, envAGYAutoCompact string) sessionContextReport {
	report := sessionContextReport{
		SessionID:      v.ID,
		Name:           v.Name,
		Client:         v.CLI,
		ConversationID: sessionConversationID(v.session),
		Status:         v.Status,
	}

	switch v.CLI {
	case agyClient:
		autoCompactRaw := ""
		if v.AGYOptions != nil {
			if v.AGYOptions.Model != "" {
				report.Model = v.AGYOptions.Model
			}
			autoCompactRaw = normalizeAGYAutoCompact(v.AGYOptions.AutoCompact)
		}
		if autoCompactRaw == "" && v.AGYStatus != nil && v.AGYStatus.Context != nil {
			if candidate := normalizeAGYAutoCompact(v.AGYStatus.Context.AutoCompactOverride); validAGYAutoCompact(candidate) {
				autoCompactRaw = candidate
			}
		}
		if autoCompactRaw == "" {
			if candidate := normalizeAGYAutoCompact(envAGYAutoCompact); validAGYAutoCompact(candidate) {
				autoCompactRaw = candidate
			}
		}
		report.AutoCompactSetting = autoCompactRaw

		if mismatch := agyStatusConversationMismatch(v); mismatch != "" {
			if tok, ok := resolveAGYAutoCompactTokens(autoCompactRaw, 0); ok {
				report.EffectiveLimitTokens = tok
				report.EffectiveLimitSource = "auto_compact"
			}
			report.UnavailableReason = mismatch
			return report
		}

		snap := v.AGYStatus
		if snap == nil {
			if tok, ok := resolveAGYAutoCompactTokens(autoCompactRaw, 0); ok {
				report.EffectiveLimitTokens = tok
				report.EffectiveLimitSource = "auto_compact"
			}
			report.UnavailableReason = "no context snapshot recorded yet (updates after the first model turn)"
			return report
		}
		if !snap.UpdatedAt.IsZero() {
			ts := snap.UpdatedAt.UTC()
			report.UpdatedAt = &ts
		}
		if snap.ConversationID != "" && report.ConversationID == "" {
			report.ConversationID = snap.ConversationID
		}
		if snap.Model != nil {
			if disp := formatAGYModelDisplay(snap.Model); disp != "" {
				report.Model = disp
			}
		}
		if snap.Cache.OverallAvailable && snap.Cache.OverallHitRatePercent != nil {
			p := round1(*snap.Cache.OverallHitRatePercent)
			report.CacheHitRatePercent = &p
		}
		if snap.Cache.Available && snap.Cache.HitRatePercent != nil {
			p := round1(*snap.Cache.HitRatePercent)
			report.TurnCacheHitPercent = &p
		}

		var windowTokens int64
		var usedPct, remPct *float64
		if snap.Context != nil {
			windowTokens = snap.Context.ContextWindowSize
			usedPct = snap.Context.UsedPercentage
			remPct = snap.Context.RemainingPercentage
		}
		compactTokens, _ := resolveAGYAutoCompactTokens(autoCompactRaw, windowTokens)
		applyContextHeadroom(&report, windowTokens, nil, usedPct, remPct, compactTokens, "auto_compact")
		if !report.Available {
			report.UnavailableReason = "no context snapshot recorded yet (updates after the first model turn)"
		}
		return report

	case "codex":
		if v.MagpieModel != "" {
			report.Model = v.MagpieModel
		}

		snap := v.CodexStatus
		var windowTokens int64
		var exactUsedTokens *int64
		var usedPct *float64
		if snap != nil {
			if !snap.UpdatedAt.IsZero() {
				ts := snap.UpdatedAt.UTC()
				report.UpdatedAt = &ts
			}
			if snap.ThreadID != "" && report.ConversationID == "" {
				report.ConversationID = snap.ThreadID
			}
			if snap.Model != nil {
				if disp := formatCodexStatusModelDisplay(snap.Model); disp != "" {
					report.Model = disp
				}
			}
			if snap.Cache.OverallAvailable {
				p := float64(snap.Cache.OverallPercent)
				report.CacheHitRatePercent = &p
			}
			if snap.Cache.TurnAvailable {
				p := float64(snap.Cache.TurnPercent)
				report.TurnCacheHitPercent = &p
			}
			report.QuotaExhausted = snap.QuotaExhausted()
			if snap.Context != nil {
				windowTokens = snap.Context.ContextWindowSize
				if snap.Context.UsedTokens != nil && *snap.Context.UsedTokens >= 0 {
					u := *snap.Context.UsedTokens
					exactUsedTokens = &u
				}
				if snap.Context.UsedPercentage != nil {
					u := float64(*snap.Context.UsedPercentage)
					usedPct = &u
				}
			}
		}

		limitTokens, limitSource, setting := resolveCodexEffectiveCompactLimit(v, windowTokens)
		report.AutoCompactSetting = setting
		applyContextHeadroom(&report, windowTokens, exactUsedTokens, usedPct, nil, limitTokens, limitSource)
		if !report.Available {
			report.UnavailableReason = "no context snapshot recorded yet (updates after the first model turn)"
		}
		return report

	default:
		report.UnavailableReason = "context telemetry is only available for codex and agy sessions"
		return report
	}
}

func resolveCurrentHarborSessionID() (string, error) {
	if envID := strings.TrimSpace(os.Getenv("AGENT_HARBOR_SESSION_ID")); validID(envID) {
		return envID, nil
	}
	if envID := strings.TrimSpace(os.Getenv("AGENT_HARBOR_BRIDGE_SESSION")); validID(envID) {
		return envID, nil
	}
	pane := strings.TrimSpace(os.Getenv("HERDR_PANE_ID"))
	sock := strings.TrimSpace(os.Getenv("HERDR_SOCKET_PATH"))
	if pane == "" || sock == "" {
		return "", errors.New("no active Harbor session detected; pass SESSION_ID or run inside a Harbor-managed session")
	}
	root, err := bridgeHome()
	if err != nil || !managedSocket(root, sock) {
		return "", errors.New("no active Harbor session detected; pass SESSION_ID or run inside a Harbor-managed session")
	}
	sockID := socketIdentity(sock)
	if sockID == "" {
		return "", errors.New("no active Harbor session detected; pass SESSION_ID or run inside a Harbor-managed session")
	}
	records, ok := readAllSessionRecordsReadOnly(root)
	if !ok {
		return "", errors.New("no active Harbor session detected; pass SESSION_ID or run inside a Harbor-managed session")
	}
	var matches []string
	for _, s := range records {
		if s.Archived || s.HerdrPane != pane || s.HerdrSocket != sock || s.HerdrSocketIdentity != sockID || s.RunToken == "" {
			continue
		}
		if processGroupActive(s.ProcessGroup) {
			matches = append(matches, s.ID)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return "", errors.New("no active Harbor session detected; pass SESSION_ID or run inside a Harbor-managed session")
}

// loadSingleSessionViewForContext reads only the requested session record and
// its local telemetry snapshot, avoiding unrelated Magpie gateway probes or
// Herdr workspace list RPCs.
func loadSingleSessionViewForContext(sessionID string) (sessionView, error) {
	root, err := bridgeHome()
	if err != nil {
		return sessionView{}, err
	}
	s, ok := readSessionRecordReadOnly(root, sessionID)
	if !ok {
		return sessionView{}, errors.New("session no longer available; refresh")
	}
	running := processGroupActive(s.ProcessGroup)
	status := "stopped"
	if running {
		status = "running"
	} else if !s.Started {
		status = "created"
	}
	v := sessionView{
		session: s,
		Running: running,
		Status:  status,
	}
	if s.CLI == agyClient && s.RunToken != "" {
		v.AGYStatus = loadSessionAGYStatus(s)
	} else if s.CLI == "codex" && s.RunToken != "" {
		v.CodexStatus = loadSessionCodexStatus(s)
	}
	return v, nil
}

func contextCommand(args []string) error {
	return runContextCommand(args, os.Stdout)
}

func runContextCommand(args []string, stdout io.Writer) error {
	var jsonOutput bool
	var positional []string
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		case "-h", "--help":
			return errors.New("usage: context [--json] [SESSION_ID]")
		default:
			if strings.HasPrefix(arg, "-") {
				return errors.New("usage: context [--json] [SESSION_ID]")
			}
			positional = append(positional, arg)
		}
	}
	if len(positional) > 1 {
		return errors.New("usage: context [--json] [SESSION_ID]")
	}

	var targetID string
	var inspectingSelf bool
	if len(positional) == 1 {
		targetID = strings.TrimSpace(positional[0])
		if !validID(targetID) {
			return errors.New("invalid session ID")
		}
		envID := strings.TrimSpace(os.Getenv("AGENT_HARBOR_SESSION_ID"))
		if envID == "" {
			envID = strings.TrimSpace(os.Getenv("AGENT_HARBOR_BRIDGE_SESSION"))
		}
		inspectingSelf = envID != "" && envID == targetID
	} else {
		var err error
		targetID, err = resolveCurrentHarborSessionID()
		if err != nil {
			return err
		}
		inspectingSelf = true
	}

	var (
		view sessionView
		err  error
	)
	if _, isReal := appService.(harborService); isReal {
		view, err = loadSingleSessionViewForContext(targetID)
	} else {
		view, err = appService.Get(targetID)
	}
	if err != nil {
		return err
	}
	envAutoCompact := ""
	if inspectingSelf {
		envAutoCompact = os.Getenv(agyAutoCompactEnv)
	}
	report := buildSessionContextReport(view, envAutoCompact)

	if jsonOutput {
		enc := json.NewEncoder(stdout)
		return enc.Encode(report)
	}
	return writeSessionContextText(stdout, report)
}

func formatTokenCountOrZero(n int64) string {
	if n <= 0 {
		return "0"
	}
	return formatCompactTokenCount(n)
}

func formatPercentCompact(v float64) string {
	r := round1(v)
	if math.Abs(r-math.Round(r)) < 0.05 {
		return fmt.Sprintf("%.0f%%", math.Round(r))
	}
	return fmt.Sprintf("%.1f%%", r)
}

func writeSessionContextText(w io.Writer, r sessionContextReport) error {
	fmt.Fprintf(w, "Session    %s\n", r.SessionID)
	if r.Name != "" {
		fmt.Fprintf(w, "Name       %s\n", r.Name)
	}
	fmt.Fprintf(w, "Client     %s\n", r.Client)
	if r.Model != "" {
		fmt.Fprintf(w, "Model      %s\n", r.Model)
	}
	if r.Status != "" {
		fmt.Fprintf(w, "Status     %s\n", r.Status)
	}
	if !r.Available {
		reason := r.UnavailableReason
		if reason == "" {
			reason = "unavailable"
		}
		fmt.Fprintf(w, "Context    unavailable (%s)\n", reason)
		if r.EffectiveLimitTokens > 0 {
			fmt.Fprintf(w, "Limit      %s (%s)\n", formatTokenCountOrZero(r.EffectiveLimitTokens), r.EffectiveLimitSource)
		}
		return nil
	}
	if r.UsedPercentage != nil && r.UsedTokens != nil && r.ContextWindowTokens > 0 {
		fmt.Fprintf(w, "Context    %s (~%s / %s)\n",
			formatPercentCompact(*r.UsedPercentage),
			formatTokenCountOrZero(*r.UsedTokens),
			formatTokenCountOrZero(r.ContextWindowTokens))
	}
	if r.EffectiveLimitTokens > 0 && r.UsedOfLimitPercentage != nil && r.RemainingToLimitTokens != nil {
		label := "Window"
		switch r.EffectiveLimitSource {
		case "auto_compact":
			if r.AutoCompactSetting != "" {
				label = "Auto-compact (" + r.AutoCompactSetting + ")"
			} else {
				label = "Auto-compact"
			}
		case "post_turn_compact":
			if r.AutoCompactSetting != "" {
				label = "Post-turn compact (" + r.AutoCompactSetting + ")"
			} else {
				label = "Post-turn compact"
			}
		}
		fmt.Fprintf(w, "Limit      %s · %s (%s of limit, ~%s remaining)\n",
			label,
			formatTokenCountOrZero(r.EffectiveLimitTokens),
			formatPercentCompact(*r.UsedOfLimitPercentage),
			formatTokenCountOrZero(*r.RemainingToLimitTokens))
	}
	if r.CacheHitRatePercent != nil || r.TurnCacheHitPercent != nil {
		var parts []string
		if r.CacheHitRatePercent != nil {
			parts = append(parts, "session "+formatPercentCompact(*r.CacheHitRatePercent))
		}
		if r.TurnCacheHitPercent != nil {
			parts = append(parts, "turn "+formatPercentCompact(*r.TurnCacheHitPercent))
		}
		fmt.Fprintf(w, "Cache      %s\n", strings.Join(parts, ", "))
	}
	if r.UpdatedAt != nil {
		fmt.Fprintf(w, "Updated    %s\n", r.UpdatedAt.Format(time.RFC3339))
	}
	return nil
}

func parseContextNoticeThresholds(raw string) ([]float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("threshold list cannot be empty")
	}
	parts := strings.Split(trimmed, ",")
	if len(parts) > 10 {
		return nil, errors.New("too many thresholds (maximum 10)")
	}
	levels := make([]float64, 0, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		token = strings.TrimSuffix(token, "%")
		val, ok := parsePositiveUnsignedDecimal(token)
		if !ok || val <= 0 || val > 100 {
			return nil, fmt.Errorf("invalid threshold %q; enter percentage(s) in (0, 100], e.g. 90%%", strings.TrimSpace(part))
		}
		levels = append(levels, val)
	}
	sort.Float64s(levels)
	dedup := levels[:0]
	for _, lvl := range levels {
		if len(dedup) == 0 || math.Abs(lvl-dedup[len(dedup)-1]) > 1e-6 {
			dedup = append(dedup, lvl)
		}
	}
	return dedup, nil
}

func contextNoticeStatePath(stateRoot, workspaceID, sessionID, runToken string) (string, error) {
	if !filepath.IsAbs(stateRoot) {
		return "", errors.New("state root must be absolute")
	}
	if workspaceID == "" {
		workspaceID = "local"
	}
	if !validAGYSnapshotSegment(workspaceID) || !validAGYSnapshotSegment(sessionID) || !validAGYSnapshotSegment(runToken) {
		return "", errors.New("invalid context notice index key")
	}
	return filepath.Join(filepath.Clean(stateRoot), "runtime", "context-notice", workspaceID, sessionID, runToken+".json"), nil
}

func lockContextNoticeRun(stateRoot, workspaceID, sessionID, runToken string) (*os.File, error) {
	statePath, err := contextNoticeStatePath(stateRoot, workspaceID, sessionID, runToken)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(statePath), 0700); err != nil {
		return nil, err
	}
	lockPath := strings.TrimSuffix(statePath, ".json") + ".lock"
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		_ = lockFile.Close()
		return nil, err
	}
	return lockFile, nil
}

func unlockContextNoticeRun(lockFile *os.File) {
	if lockFile == nil {
		return
	}
	_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
	_ = lockFile.Close()
}

func readContextNoticeState(stateRoot, workspaceID, sessionID, runToken string) (*contextNoticeState, error) {
	path, err := contextNoticeStatePath(stateRoot, workspaceID, sessionID, runToken)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > contextNoticeMaxStateBytes {
		return nil, errors.New("invalid context notice state file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st contextNoticeState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	ws := workspaceID
	if ws == "" {
		ws = "local"
	}
	if st.SchemaVersion != contextNoticeSchemaVersion || st.WorkspaceID != ws || st.SessionID != sessionID || st.RunToken != runToken {
		return nil, errors.New("context notice state index mismatch")
	}
	return &st, nil
}

func writeContextNoticeState(stateRoot string, st contextNoticeState) error {
	path, err := contextNoticeStatePath(stateRoot, st.WorkspaceID, st.SessionID, st.RunToken)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(path, append(data, '\n'))
}

func cleanupSessionContextNotices(s session) {
	if s.ID == "" {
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
	_ = os.RemoveAll(filepath.Join(filepath.Clean(root), "runtime", "context-notice", ws, s.ID))
}

func readAllSessionRecordsReadOnly(stateRoot string) ([]session, bool) {
	if stateRoot == "" {
		return nil, false
	}
	if records, live, err := readLiveSessionList(stateRoot, false); live || err != nil {
		return records, err == nil
	}
	path := filepath.Join(filepath.Clean(stateRoot), "sessions.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var records []session
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, false
	}
	return records, true
}

func readSessionRecordReadOnly(stateRoot, sessionID string) (session, bool) {
	if stateRoot == "" || !validID(sessionID) {
		return session{}, false
	}
	if record, live, err := lookupLiveSession(stateRoot, sessionID); live || err != nil {
		return record, err == nil
	}
	records, ok := readAllSessionRecordsReadOnly(stateRoot)
	if !ok {
		return session{}, false
	}
	for _, s := range records {
		if s.ID == sessionID {
			return s, true
		}
	}
	return session{}, false
}

func formatContextNoticeMessage(r sessionContextReport) string {
	usedPct := formatPercentCompact(*r.UsedPercentage)
	usedTok := formatTokenCountOrZero(*r.UsedTokens)
	winTok := formatTokenCountOrZero(r.ContextWindowTokens)
	remTok := formatTokenCountOrZero(*r.RemainingToLimitTokens)
	if r.EffectiveLimitSource == "auto_compact" {
		ofLimit := formatPercentCompact(*r.UsedOfLimitPercentage)
		limitTok := formatTokenCountOrZero(r.EffectiveLimitTokens)
		limitDesc := "auto-compact limit"
		if r.AutoCompactSetting != "" {
			limitDesc = r.AutoCompactSetting + " auto-compact limit"
		}
		return fmt.Sprintf("[Harbor context] ~%s of window used (~%s / %s), reaching ~%s of the %s (~%s; ~%s remaining before auto-compact). Informational only — continue normally unless the user asked for a handoff or wrap-up.",
			usedPct, usedTok, winTok, ofLimit, limitDesc, limitTok, remTok)
	}
	return fmt.Sprintf("[Harbor context] ~%s of context window used (~%s / %s; ~%s remaining). Informational only — continue normally unless the user asked for a handoff or wrap-up.",
		usedPct, usedTok, winTok, remTok)
}

func contextNoticeResetMargin(level float64) float64 {
	return math.Min(contextNoticeResetHysteresis, level*0.5)
}

// maybeRearmContextNoticeFromAGYSnapshot prunes triggered context-notice levels
// immediately when _agy-statusline observes a post-compaction low sample, so an
// intervening jump back above threshold cannot mask the compaction reset.
// Fast-paths out with a single Lstat when no notice state exists for the run.
func maybeRearmContextNoticeFromAGYSnapshot(stateRoot string, snap agyStatusSnapshot, ts time.Time) {
	if stateRoot == "" || snap.SessionID == "" || snap.RunToken == "" || snap.Context == nil {
		return
	}
	ws := snap.WorkspaceID
	if ws == "" {
		ws = "local"
	}
	statePath, err := contextNoticeStatePath(stateRoot, ws, snap.SessionID, snap.RunToken)
	if err != nil {
		return
	}
	if _, err := os.Lstat(statePath); err != nil {
		return
	}
	snapConvID := strings.TrimSpace(snap.ConversationID)
	if snapConvID == "" {
		return
	}
	s, ok := readSessionRecordReadOnly(stateRoot, snap.SessionID)
	if !ok || s.CLI != agyClient {
		return
	}
	if strings.TrimSpace(s.RunToken) != snap.RunToken {
		return
	}
	view := sessionView{session: s, AGYStatus: &snap}
	report := buildSessionContextReport(view, "")
	if !report.Available || report.usedOfLimitExact == nil {
		return
	}

	lockFile, err := lockContextNoticeRun(stateRoot, ws, snap.SessionID, snap.RunToken)
	if err != nil {
		return
	}
	defer unlockContextNoticeRun(lockFile)

	prevState, err := readContextNoticeState(stateRoot, ws, snap.SessionID, snap.RunToken)
	if err != nil || prevState == nil || len(prevState.TriggeredLevels) == 0 {
		return
	}
	currentPct := *report.usedOfLimitExact
	var kept []float64
	changed := false
	if prevState.ConversationID != "" && prevState.ConversationID != snapConvID {
		changed = true
	} else {
		for _, lvl := range prevState.TriggeredLevels {
			if currentPct >= lvl-contextNoticeResetMargin(lvl) {
				kept = append(kept, lvl)
			} else {
				changed = true
			}
		}
	}
	if !changed {
		return
	}
	nextState := contextNoticeState{
		SchemaVersion:   contextNoticeSchemaVersion,
		WorkspaceID:     ws,
		SessionID:       snap.SessionID,
		RunToken:        snap.RunToken,
		ConversationID:  snapConvID,
		UpdatedAt:       ts.UTC(),
		TriggeredLevels: kept,
		LastUsedOfLimit: round1(currentPct),
	}
	_ = writeContextNoticeState(stateRoot, nextState)
}

func contextNoticeCommand(args []string) error {
	return runContextNotice(args, os.Stdin, os.Stdout, os.Stderr, time.Now)
}

func runContextNotice(args []string, stdin io.Reader, stdout, stderr io.Writer, now func() time.Time) error {
	fs := flag.NewFlagSet("_context-notice", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	atFlag := fs.String("at", contextNoticeDefaultAt, "comma-separated percentage threshold(s) of effective limit, e.g. 90%")
	stateDirFlag := fs.String("state-dir", "", "Harbor bridge state directory override")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return errors.New("usage: _context-notice [--at 90%] [--state-dir PATH]")
	}
	thresholds, err := parseContextNoticeThresholds(*atFlag)
	if err != nil {
		return err
	}

	emitEmpty := func() error {
		_, writeErr := io.WriteString(stdout, "{}\n")
		return writeErr
	}

	if stdin == nil {
		return emitEmpty()
	}
	raw, readErr := io.ReadAll(io.LimitReader(stdin, contextNoticeMaxStdinBytes+1))
	if readErr != nil || len(raw) == 0 || len(raw) > contextNoticeMaxStdinBytes {
		return emitEmpty()
	}
	var input agyPreInvocationHookInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return emitEmpty()
	}
	inputConvID := strings.TrimSpace(input.ConversationID)
	if inputConvID == "" || os.Getenv("AH_DRY_RUN") == "1" || strings.HasPrefix(inputConvID, "dry-run-") {
		return emitEmpty()
	}

	sessionID := strings.TrimSpace(os.Getenv("AGENT_HARBOR_SESSION_ID"))
	if sessionID == "" {
		sessionID = strings.TrimSpace(os.Getenv("AGENT_HARBOR_BRIDGE_SESSION"))
	}
	if !validID(sessionID) {
		return emitEmpty()
	}

	stateRoot := strings.TrimSpace(*stateDirFlag)
	if stateRoot == "" {
		root, rootErr := bridgeHome()
		if rootErr != nil {
			return emitEmpty()
		}
		stateRoot = root
	}
	stateRoot = filepath.Clean(stateRoot)

	s, ok := readSessionRecordReadOnly(stateRoot, sessionID)
	if !ok || s.CLI != agyClient {
		return emitEmpty()
	}

	recordRunToken := strings.TrimSpace(s.RunToken)
	envRunToken := strings.TrimSpace(os.Getenv("AH_SESSION_RUN_TOKEN"))
	if recordRunToken == "" {
		return emitEmpty()
	}
	if envRunToken != "" && envRunToken != recordRunToken {
		return emitEmpty()
	}
	runToken := recordRunToken
	if !validAGYSnapshotSegment(runToken) {
		return emitEmpty()
	}
	ws := sessionWorkspaceID(s)
	if !validAGYSnapshotSegment(ws) {
		return emitEmpty()
	}

	lockFile, lockErr := lockContextNoticeRun(stateRoot, ws, s.ID, runToken)
	if lockErr != nil {
		if stderr != nil {
			fmt.Fprintf(stderr, "context-notice lock warning: %v\n", lockErr)
		}
		return emitEmpty()
	}
	defer unlockContextNoticeRun(lockFile)

	snap, snapErr := readAGYStatusSnapshot(stateRoot, ws, s.ID, runToken)
	if snapErr != nil || snap == nil {
		return emitEmpty()
	}
	snapConvID := strings.TrimSpace(snap.ConversationID)
	if snapConvID == "" || snapConvID != inputConvID {
		return emitEmpty()
	}

	view := sessionView{session: s, AGYStatus: snap}
	report := buildSessionContextReport(view, os.Getenv(agyAutoCompactEnv))
	if !report.Available || report.usedOfLimitExact == nil || report.UsedOfLimitPercentage == nil || report.UsedPercentage == nil || report.UsedTokens == nil || report.RemainingToLimitTokens == nil || report.EffectiveLimitTokens <= 0 {
		return emitEmpty()
	}

	currentPct := *report.usedOfLimitExact
	prevState, _ := readContextNoticeState(stateRoot, ws, s.ID, runToken)
	var keptLevels []float64
	stateChanged := false
	if prevState != nil {
		if prevState.ConversationID != "" && prevState.ConversationID != snapConvID {
			if len(prevState.TriggeredLevels) > 0 {
				stateChanged = true
			}
		} else {
			for _, lvl := range prevState.TriggeredLevels {
				if currentPct >= lvl-contextNoticeResetMargin(lvl) {
					keptLevels = append(keptLevels, lvl)
				} else {
					stateChanged = true
				}
			}
		}
	}

	alreadyTriggered := func(lvl float64) bool {
		for _, k := range keptLevels {
			if math.Abs(k-lvl) < 1e-6 {
				return true
			}
		}
		return false
	}

	newlyCrossed := false
	for _, lvl := range thresholds {
		if currentPct >= lvl && !alreadyTriggered(lvl) {
			keptLevels = append(keptLevels, lvl)
			newlyCrossed = true
			stateChanged = true
		}
	}
	sort.Float64s(keptLevels)

	if stateChanged {
		nextState := contextNoticeState{
			SchemaVersion:   contextNoticeSchemaVersion,
			WorkspaceID:     ws,
			SessionID:       s.ID,
			RunToken:        runToken,
			ConversationID:  snapConvID,
			UpdatedAt:       now().UTC(),
			TriggeredLevels: keptLevels,
			LastUsedOfLimit: currentPct,
		}
		if writeErr := writeContextNoticeState(stateRoot, nextState); writeErr != nil {
			if stderr != nil {
				fmt.Fprintf(stderr, "context-notice state warning: %v\n", writeErr)
			}
			// Fail open without emitting a notice so a persistent write error
			// cannot spam the model on every invocation.
			return emitEmpty()
		}
	}

	if !newlyCrossed {
		return emitEmpty()
	}

	out := struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}{
		InjectSteps: []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		}{
			{
				SystemMessage: struct {
					SystemMessage string `json:"systemMessage"`
				}{
					SystemMessage: formatContextNoticeMessage(report),
				},
			},
		},
	}
	data, err := json.Marshal(out)
	if err != nil {
		return emitEmpty()
	}
	_, err = stdout.Write(append(data, '\n'))
	return err
}
