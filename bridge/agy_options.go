package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const (
	agyOptionsSaved        = "Antigravity options saved for the next launch."
	agyAutoCompactEnv      = "AGY_CLI_AUTO_COMPACT_OVERRIDE"
	agyModelsQueryTimeout  = 30 * time.Second
	agyModelsCacheTTL      = 24 * time.Hour
	agyModelsCacheSchema   = 1
	agyModelsCacheMaxBytes = 256 << 10
)

// agyOptions holds Antigravity CLI launch overrides passed strictly via official
// CLI flags (--model, --effort, --mode, --dangerously-skip-permissions, --sandbox,
// repeatable --add-dir) and session env (AGY_CLI_AUTO_COMPACT_OVERRIDE).
// Completely decoupled from codexOptions and never writes to settings.json.
type agyOptions struct {
	Model           string   `json:"model,omitempty"`
	Effort          string   `json:"effort,omitempty"`
	Mode            string   `json:"mode,omitempty"`
	SkipPermissions bool     `json:"dangerously_skip_permissions,omitempty"`
	Sandbox         bool     `json:"sandbox,omitempty"`
	AutoCompact     string   `json:"auto_compact,omitempty"`
	AdditionalDirs  []string `json:"additional_dirs,omitempty"`
	StatusLine      string   `json:"status_line,omitempty"`
}

var (
	agyEfforts            = []string{"", "low", "medium", "high", "xhigh", "max"}
	agyModes              = []string{"", "accept-edits", "auto", "plan"}
	agyAutoCompactPresets = []string{"", "60%", "75%", "80%", "90%"}
	agyStatusLineModes    = []string{"", "harbor"}
)

type agyOptionError struct{ field, reason string }

func (err *agyOptionError) Error() string { return err.field + ": " + err.reason }

func (o agyOptions) empty() bool {
	return o.Model == "" && o.Effort == "" && o.Mode == "" && !o.SkipPermissions && !o.Sandbox && o.AutoCompact == "" && len(o.AdditionalDirs) == 0 && o.StatusLine == ""
}

func (o agyOptions) saved() *agyOptions {
	o.AutoCompact = normalizeAGYAutoCompact(o.AutoCompact)
	if o.empty() {
		return nil
	}
	copy := o
	copy.AdditionalDirs = slices.Clone(o.AdditionalDirs)
	return &copy
}

// remembered returns the cross-session Profile defaults for New session.
// Workspace-specific AdditionalDirs are intentionally excluded so --add-dir
// from one project never leaks into an unrelated project's session.
func (o agyOptions) remembered() *agyOptions {
	copy := o
	copy.AdditionalDirs = nil
	return copy.saved()
}

func agyOptionsValue(saved *agyOptions) agyOptions {
	if saved == nil {
		return agyOptions{}
	}
	copy := *saved
	copy.AdditionalDirs = slices.Clone(saved.AdditionalDirs)
	return copy
}

// agyModelEmbeddedEffort splits a model ID carrying an explicit effort suffix
// (such as "gemini-4-neon-high" or "gpt-oss-120b-medium") into its base model
// and effort level. Models without a known effort suffix return ("", "").
func agyModelEmbeddedEffort(model string) (string, string) {
	trimmed := strings.TrimSpace(model)
	lower := strings.ToLower(trimmed)
	for _, effort := range []string{"xhigh", "medium", "high", "low", "max"} {
		suffix := "-" + effort
		if strings.HasSuffix(lower, suffix) && len(trimmed) > len(suffix) {
			return trimmed[:len(trimmed)-len(suffix)], effort
		}
	}
	return "", ""
}

func validAGYModelID(model string) bool {
	if model == "" || len(model) > 256 || !utf8.ValidString(model) {
		return false
	}
	if strings.TrimSpace(model) != model || strings.HasPrefix(model, "-") {
		return false
	}
	hasAlphaNum := false
	for _, r := range model {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlphaNum = true
		}
	}
	return hasAlphaNum
}

func normalizeAGYAutoCompact(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") {
		return trimmed
	}
	last := trimmed[len(trimmed)-1]
	if last == 'k' || last == 'm' {
		return trimmed[:len(trimmed)-1] + strings.ToUpper(string(last))
	}
	return trimmed
}

func parsePositiveUnsignedDecimal(s string) (float64, bool) {
	if s == "" || len(s) > 24 {
		return 0, false
	}
	dots := 0
	digits := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			digits++
		} else if c == '.' {
			dots++
			if dots > 1 {
				return 0, false
			}
		} else {
			return 0, false
		}
	}
	if digits == 0 {
		return 0, false
	}
	val, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, false
	}
	return val, true
}

// validAGYAutoCompact validates official AGY_CLI_AUTO_COMPACT_OVERRIDE values:
// a positive integer token count (700000), K/M shorthand (800K, 0.5M), or
// percentage (1%–100%, e.g. 80%).
func validAGYAutoCompact(raw string) bool {
	if raw == "" || len(raw) > 32 || strings.TrimSpace(raw) != raw {
		return false
	}
	if strings.ContainsAny(raw, " \t\x00\r\n+-") {
		return false
	}
	last := raw[len(raw)-1]
	switch last {
	case '%':
		val, ok := parsePositiveUnsignedDecimal(raw[:len(raw)-1])
		return ok && val > 0 && val <= 100
	case 'K', 'k', 'M', 'm':
		_, ok := parsePositiveUnsignedDecimal(raw[:len(raw)-1])
		return ok
	default:
		for i := 0; i < len(raw); i++ {
			if raw[i] < '0' || raw[i] > '9' {
				return false
			}
		}
		val, err := strconv.ParseInt(raw, 10, 64)
		return err == nil && val > 0
	}
}

func normalizeAGYAdditionalDir(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") {
		return trimmed
	}
	if !filepath.IsAbs(trimmed) {
		return trimmed
	}
	return filepath.Clean(trimmed)
}

func (o agyOptions) validate(client string, checkPaths bool) error {
	if !o.empty() && client != agyClient {
		return &agyOptionError{"Options", "Antigravity launch overrides are only supported for Antigravity CLI"}
	}
	if o.Model != "" && !validAGYModelID(o.Model) {
		return &agyOptionError{"Model", "enter a valid model ID without spaces, control characters or a leading '-'"}
	}
	if !slices.Contains(agyEfforts, o.Effort) {
		return &agyOptionError{"Effort", "choose Inherited, low, medium, high, xhigh or max"}
	}
	if o.Model != "" && o.Effort != "" {
		if _, embedded := agyModelEmbeddedEffort(o.Model); embedded != "" && embedded != o.Effort {
			return &agyOptionError{"Effort", "conflicts with model " + cleanUI(o.Model) + "; clear Effort or choose a matching model variant"}
		}
	}
	if !slices.Contains(agyModes, o.Mode) {
		return &agyOptionError{"Mode", "choose Inherited, Accept edits, Auto or Plan"}
	}
	if o.AutoCompact != "" && !validAGYAutoCompact(o.AutoCompact) {
		return &agyOptionError{"Auto compact", "enter a positive token count (700000), K/M shorthand (800K, 0.5M), or percentage (1%–100%)"}
	}
	if !slices.Contains(agyStatusLineModes, o.StatusLine) {
		return &agyOptionError{"Status line", "choose Inherit or Harbor"}
	}
	seen := make(map[string]bool, len(o.AdditionalDirs))
	for _, directory := range o.AdditionalDirs {
		if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory || strings.ContainsAny(directory, "\x00\r\n") {
			return &agyOptionError{"Additional dirs", "enter a clean, absolute directory path"}
		}
		if seen[directory] {
			return &agyOptionError{"Additional dirs", "duplicate directory " + directory}
		}
		seen[directory] = true
		if checkPaths {
			info, err := os.Stat(directory)
			if err != nil || !info.IsDir() {
				return &agyOptionError{"Additional dirs", "directory unavailable: " + directory}
			}
		}
	}
	return nil
}

// arguments returns official agy CLI flags for non-inherited overrides.
// Returns nil when all options are inherited.
func (o agyOptions) arguments() []string {
	var args []string
	if o.Model != "" {
		args = append(args, "--model", o.Model)
	}
	if o.Effort != "" {
		_, embedded := agyModelEmbeddedEffort(o.Model)
		if embedded == "" || embedded != o.Effort {
			args = append(args, "--effort", o.Effort)
		}
	}
	if o.Mode != "" {
		args = append(args, "--mode", o.Mode)
	}
	if o.SkipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	if o.Sandbox {
		args = append(args, "--sandbox")
	}
	for _, directory := range o.AdditionalDirs {
		args = append(args, "--add-dir", directory)
	}
	return args
}

// envUpdates returns per-session environment overrides for non-inherited AGY
// options (currently AGY_CLI_AUTO_COMPACT_OVERRIDE). Returns nil when inherited.
func (o agyOptions) envUpdates() map[string]*string {
	value := normalizeAGYAutoCompact(o.AutoCompact)
	if value == "" {
		return nil
	}
	return map[string]*string{agyAutoCompactEnv: &value}
}

func agyOptionModeLabel(value string) string {
	switch value {
	case "":
		return "Inherited"
	case "accept-edits":
		return "Accept edits"
	case "auto":
		return "Auto"
	case "plan":
		return "Plan"
	default:
		return value
	}
}

func agyOptionPermissionsLabel(skip bool) string {
	if skip {
		return "Skip approvals"
	}
	return "Inherited"
}

func agyOptionSandboxLabel(enabled bool) string {
	if enabled {
		return "On"
	}
	return "Inherited"
}

func (o agyOptions) summaryParts(includeModel bool) []string {
	var values []string
	if includeModel && o.Model != "" {
		values = append(values, cleanUI(o.Model))
	}
	if o.Effort != "" {
		values = append(values, o.Effort)
	}
	if o.Mode != "" {
		values = append(values, agyOptionModeLabel(o.Mode))
	}
	if o.SkipPermissions {
		values = append(values, "Skip approvals")
	}
	if o.Sandbox {
		values = append(values, "Sandbox")
	}
	if o.AutoCompact != "" {
		values = append(values, "compact "+cleanUI(o.AutoCompact))
	}
	if len(o.AdditionalDirs) == 1 {
		values = append(values, "+1 dir")
	} else if len(o.AdditionalDirs) > 1 {
		values = append(values, fmt.Sprintf("+%d dirs", len(o.AdditionalDirs)))
	}
	if o.StatusLine == "harbor" {
		values = append(values, "Harbor status line")
	}
	return values
}

func (o agyOptions) summary() string {
	values := o.summaryParts(true)
	if len(values) == 0 {
		return "Inherited"
	}
	return strings.Join(values, " · ")
}

func (o agyOptions) summaryWithoutModel() string {
	values := o.summaryParts(false)
	if len(values) == 0 {
		return "Inherited"
	}
	return strings.Join(values, " · ")
}

type agyModelCandidate struct {
	ID          string
	DisplayName string
}

type agyModelVariant struct {
	ID          string
	DisplayName string
	Label       string // e.g. "low", "medium", "high", "xhigh", "Neon", "Carbon"
}

type agyModelFamily struct {
	Key            string
	Name           string
	VariantKind    string // "Effort" or "Variant"
	Variants       []agyModelVariant
	DefaultVariant int
}

type agyModelChoices struct {
	Models []agyModelCandidate
	Notice string
	Stale  bool
}

func agyDisplayFamilyAndVariant(displayName string) (family, variant string) {
	trimmed := strings.TrimSpace(displayName)
	open := strings.LastIndex(trimmed, "(")
	if open <= 0 || !strings.HasSuffix(trimmed, ")") {
		return trimmed, ""
	}
	family = strings.TrimSpace(trimmed[:open])
	variant = strings.TrimSpace(trimmed[open+1 : len(trimmed)-1])
	if family == "" || variant == "" {
		return trimmed, ""
	}
	return family, variant
}

// groupAGYModels collapses raw `agy models` entries into family rows matching
// agy's own model switcher (e.g. Gemini 4 Neon with low/medium/high/xhigh,
// Orchestrator with Neon/Carbon/Argon), while keeping standalone models intact.
func groupAGYModels(models []agyModelCandidate) []agyModelFamily {
	if len(models) == 0 {
		return nil
	}
	// Pass 1: count effort-suffixed bases and parenthetical display families.
	effortBaseCount := map[string]int{}
	displayFamCount := map[string]int{}
	for _, m := range models {
		if base, eff := agyModelEmbeddedEffort(m.ID); eff != "" {
			effortBaseCount[strings.ToLower(base)]++
		}
		if fam, v := agyDisplayFamilyAndVariant(m.DisplayName); v != "" {
			displayFamCount[strings.ToLower(fam)]++
		}
	}

	effortOrder := map[string]int{"low": 0, "medium": 1, "high": 2, "xhigh": 3, "max": 4}
	var families []agyModelFamily
	byKey := map[string]int{}

	for _, m := range models {
		base, eff := agyModelEmbeddedEffort(m.ID)
		dispFam, dispVar := agyDisplayFamilyAndVariant(m.DisplayName)

		var key, name, kind, label string
		switch {
		case eff != "" && effortBaseCount[strings.ToLower(base)] >= 2:
			key = "effort:" + strings.ToLower(base)
			name = dispFam
			if name == "" {
				name = base
			}
			kind = "Effort"
			label = eff
		case dispVar != "" && displayFamCount[strings.ToLower(dispFam)] >= 2:
			key = "family:" + strings.ToLower(dispFam)
			name = dispFam
			kind = "Variant"
			label = dispVar
		default:
			key = "single:" + m.ID
			name = cleanUI(m.DisplayName)
			if name == "" {
				name = cleanUI(m.ID)
			}
		}

		idx, exists := byKey[key]
		if !exists {
			idx = len(families)
			byKey[key] = idx
			families = append(families, agyModelFamily{
				Key:         key,
				Name:        cleanUI(name),
				VariantKind: kind,
			})
		}
		families[idx].Variants = append(families[idx].Variants, agyModelVariant{
			ID:          m.ID,
			DisplayName: cleanUI(m.DisplayName),
			Label:       label,
		})
	}

	// Sort effort variants canonically (low -> medium -> high -> xhigh -> max),
	// remembering the first-listed ID from `agy models` as the default variant.
	for i := range families {
		f := &families[i]
		if len(f.Variants) <= 1 || f.VariantKind != "Effort" {
			continue
		}
		defaultID := f.Variants[0].ID
		slices.SortStableFunc(f.Variants, func(a, b agyModelVariant) int {
			ra, oka := effortOrder[a.Label]
			rb, okb := effortOrder[b.Label]
			if !oka {
				ra = 99
			}
			if !okb {
				rb = 99
			}
			if ra < rb {
				return -1
			}
			if ra > rb {
				return 1
			}
			return strings.Compare(a.ID, b.ID)
		})
		for vi, v := range f.Variants {
			if v.ID == defaultID {
				f.DefaultVariant = vi
				break
			}
		}
	}
	return families
}

// parseAGYModelsOutput parses official `agy models` output across JSON and
// tabular/bulleted plain-text formats. Invalid or header lines are ignored.
func parseAGYModelsOutput(raw string) []agyModelCandidate {
	trimmed := strings.TrimSpace(ansi.Strip(raw))
	if trimmed == "" {
		return nil
	}
	if candidates, ok := parseAGYModelsJSON(trimmed); ok {
		return candidates
	}
	seen := make(map[string]bool)
	var out []agyModelCandidate
	for _, rawLine := range strings.Split(trimmed, "\n") {
		if strings.ContainsRune(rawLine, '\r') {
			parts := strings.Split(rawLine, "\r")
			rawLine = ""
			for idx := len(parts) - 1; idx >= 0; idx-- {
				if strings.TrimSpace(parts[idx]) != "" {
					rawLine = parts[idx]
					break
				}
			}
		}
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if agyModelsSkipLine(line) {
			continue
		}
		// Strip common table/list prefixes.
		line = strings.TrimLeft(line, "•*-›>✓| \t")
		line = strings.TrimSpace(line)
		if line == "" || agyModelsSkipLine(line) {
			continue
		}
		id, display := splitAGYModelLine(line)
		if !validAGYModelID(id) || isAGYModelHeaderWord(id) {
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, agyModelCandidate{ID: id, DisplayName: display})
	}
	return out
}

func parseAGYModelsJSON(trimmed string) ([]agyModelCandidate, bool) {
	if !strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "{") {
		return nil, false
	}
	seen := make(map[string]bool)
	var out []agyModelCandidate
	add := func(id, name string) {
		id = strings.TrimSpace(id)
		name = strings.TrimSpace(name)
		if !validAGYModelID(id) || seen[id] {
			return
		}
		seen[id] = true
		if name == id {
			name = ""
		}
		out = append(out, agyModelCandidate{ID: id, DisplayName: name})
	}
	var strList []string
	if json.Unmarshal([]byte(trimmed), &strList) == nil {
		for _, id := range strList {
			add(id, "")
		}
		return out, true
	}
	type jsonModel struct {
		ID          string `json:"id"`
		Model       string `json:"model"`
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
		DisplayAlt  string `json:"displayName"`
	}
	parseItems := func(items []jsonModel) {
		for _, item := range items {
			id := item.ID
			if id == "" {
				id = item.Model
			}
			if id == "" {
				id = item.Name
			}
			display := item.DisplayName
			if display == "" {
				display = item.DisplayAlt
			}
			if display == "" && item.Name != id {
				display = item.Name
			}
			add(id, display)
		}
	}
	var objList []jsonModel
	if json.Unmarshal([]byte(trimmed), &objList) == nil {
		parseItems(objList)
		return out, true
	}
	var wrapper struct {
		Models []jsonModel `json:"models"`
		Data   []jsonModel `json:"data"`
	}
	if json.Unmarshal([]byte(trimmed), &wrapper) == nil && (wrapper.Models != nil || wrapper.Data != nil) {
		parseItems(wrapper.Models)
		parseItems(wrapper.Data)
		return out, true
	}
	return nil, false
}

func agyModelsSkipLine(line string) bool {
	lower := strings.ToLower(line)
	for _, prefix := range []string{
		"error:", "warning:", "note:", "usage:", "use --model", "available models",
		"please sign in", "sign in", "launch the cli", "no models", "default model",
		"fetching available models",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	// Border/separator lines (ASCII or Unicode box drawing).
	onlyRule := true
	for _, r := range line {
		if !strings.ContainsRune("-=_─━═┌┐└┘├┤┬┴┼|+ \t", r) {
			onlyRule = false
			break
		}
	}
	return onlyRule
}

func isAGYModelHeaderWord(word string) bool {
	switch strings.ToLower(strings.TrimSuffix(word, ":")) {
	case "model", "models", "id", "name", "display", "description", "available",
		"provider", "alias", "tier", "status", "default", "error", "warning", "note", "usage":
		return true
	}
	return false
}

func splitAGYModelLine(line string) (string, string) {
	if strings.Contains(line, "|") {
		parts := strings.Split(line, "|")
		id := strings.TrimSpace(parts[0])
		display := ""
		if len(parts) > 1 {
			display = strings.TrimSpace(parts[1])
		}
		if display == id {
			display = ""
		}
		return id, display
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", ""
	}
	id := strings.TrimRight(fields[0], ",:")
	rest := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
	rest = strings.TrimLeft(rest, " \t:-–—·|")
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "(") && strings.HasSuffix(rest, ")") && len(rest) > 2 {
		inner := strings.TrimSpace(rest[1 : len(rest)-1])
		if inner != "" {
			rest = inner
		}
	}
	if rest == id {
		rest = ""
	}
	return id, rest
}

func queryAGYModels(ctx context.Context, binary string, env []string, project string) agyModelChoices {
	if binary == "" {
		resolved, err := nativeAGYPath()
		if err != nil {
			return agyModelChoices{Notice: "Official agy binary unavailable; Inherited or Custom model ID is available."}
		}
		binary = resolved
	}
	queryCtx, cancel := context.WithTimeout(ctx, agyModelsQueryTimeout)
	defer cancel()
	cmd := exec.CommandContext(queryCtx, binary, "models")
	cmd.Env = env
	if project != "" {
		if info, err := os.Stat(project); err == nil && info.IsDir() {
			cmd.Dir = project
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if queryCtx.Err() == context.DeadlineExceeded {
		return agyModelChoices{Notice: "agy models timed out; Inherited or Custom model ID is available."}
	}
	combined := strings.ToLower(ansi.Strip(stdout.String() + "\n" + stderr.String()))
	if err != nil {
		if strings.Contains(combined, "sign in") || strings.Contains(combined, "authenticate") || strings.Contains(combined, "login") {
			return agyModelChoices{Notice: "Sign in to agy to list models; Inherited or Custom model ID is available."}
		}
		return agyModelChoices{Notice: "Could not load models from agy models; Inherited or Custom model ID is available."}
	}
	models := parseAGYModelsOutput(stdout.String())
	if len(models) == 0 {
		if strings.Contains(combined, "sign in") || strings.Contains(combined, "authenticate") || strings.Contains(combined, "login") {
			return agyModelChoices{Notice: "Sign in to agy to list models; Inherited or Custom model ID is available."}
		}
		return agyModelChoices{Notice: "No models returned by agy models; Inherited or Custom model ID is available."}
	}
	return agyModelChoices{Models: models}
}

func canEditAGYOptions(v sessionView) bool {
	return !v.External && !v.Archived && v.CLI == agyClient && v.Profile != nil && !v.Running &&
		(v.Runtime.Presence == "not_started" || v.Runtime.Presence == "confirmed_exit" || v.Runtime.Presence == "historical_exit")
}

func (h harborService) RememberAGYOptions(binding profileBinding, options agyOptions) error {
	if binding.Client != agyClient {
		return ErrProfileUnsupported
	}
	if err := options.validate(agyClient, true); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return withProfileClientLock(ctx, binding, func() error {
		if _, err := h.ResolveProfileClient(profileClientRequest{binding}); err != nil {
			return err
		}
		return withProfiles(false, func(registry *profileRegistry) (bool, error) {
			if registry.WorkspaceID != binding.WorkspaceID {
				return false, ErrProfileIdentity
			}
			for profileIndex := range registry.Profiles {
				profile := &registry.Profiles[profileIndex]
				if profile.ID != binding.ProfileID || profile.WorkspaceID != binding.WorkspaceID {
					continue
				}
				for clientIndex := range profile.Clients {
					client := &profile.Clients[clientIndex]
					if client.Client == binding.Client && client.ID == binding.EnvironmentID {
						client.LastAGYOptions = options.remembered()
						return true, nil
					}
				}
			}
			return false, ErrProfileIdentity
		})
	})
}

type agyModelsCacheFile struct {
	SchemaVersion int                 `json:"schema_version"`
	EnvironmentID string              `json:"environment_id"`
	ClientVersion string              `json:"client_version,omitempty"`
	UpdatedAt     time.Time           `json:"updated_at"`
	Models        []agyModelCandidate `json:"models"`
}

func agyModelsCachePath() (string, error) {
	root, err := bridgeHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Clean(root), "runtime", "agy-models-cache.json"), nil
}

// loadAGYModelsCache returns cached models, whether the cache is still fresh
// (within TTL and matching agy version), and whether usable cached models exist.
// Stale-but-valid entries return (models, false, true) so the UI can render
// immediately while refreshing in the background.
func loadAGYModelsCache(envID, clientVersion string, now time.Time) ([]agyModelCandidate, bool, bool) {
	if envID == "" {
		return nil, false, false
	}
	path, err := agyModelsCachePath()
	if err != nil {
		return nil, false, false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > agyModelsCacheMaxBytes {
		return nil, false, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, false
	}
	var cached agyModelsCacheFile
	if json.Unmarshal(raw, &cached) != nil {
		return nil, false, false
	}
	if cached.SchemaVersion != agyModelsCacheSchema || cached.EnvironmentID != envID || len(cached.Models) == 0 {
		return nil, false, false
	}
	valid := make([]agyModelCandidate, 0, len(cached.Models))
	for _, m := range cached.Models {
		if validAGYModelID(m.ID) {
			valid = append(valid, agyModelCandidate{ID: m.ID, DisplayName: sanitizeSnapshotString(m.DisplayName, 160)})
		}
	}
	if len(valid) == 0 {
		return nil, false, false
	}
	versionMatch := clientVersion == "" || cached.ClientVersion == "" || cached.ClientVersion == clientVersion
	fresh := versionMatch && !cached.UpdatedAt.IsZero() && now.Sub(cached.UpdatedAt) <= agyModelsCacheTTL
	return valid, fresh, true
}

func saveAGYModelsCache(envID, clientVersion string, models []agyModelCandidate, now time.Time) {
	if envID == "" || len(models) == 0 {
		return
	}
	path, err := agyModelsCachePath()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return
	}
	payload := agyModelsCacheFile{
		SchemaVersion: agyModelsCacheSchema,
		EnvironmentID: envID,
		ClientVersion: clientVersion,
		UpdatedAt:     now.UTC(),
		Models:        models,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	_ = writePrivate(path, append(data, '\n'))
}

func (h harborService) agyModelChoices(binding profileBinding, project string, forceRefresh bool) (agyModelChoices, error) {
	if binding.Client != agyClient {
		return agyModelChoices{}, ErrProfileUnsupported
	}
	env, err := h.ResolveProfileClient(profileClientRequest{Binding: binding})
	if err != nil {
		return agyModelChoices{Notice: "Antigravity Profile unavailable; Inherited or Custom model ID is available."}, nil
	}
	if err := checkAGYDirectConnection(project, env.Environment); err != nil {
		return agyModelChoices{Notice: "Native Antigravity environment check failed; Inherited or Custom model ID is available."}, nil
	}
	version := agyVersion(env.Environment)
	if !forceRefresh {
		if cached, fresh, ok := loadAGYModelsCache(binding.EnvironmentID, version, time.Now().UTC()); ok {
			return agyModelChoices{Models: cached, Stale: !fresh}, nil
		}
	}
	choices := queryAGYModels(context.Background(), "", env.Environment, project)
	if len(choices.Models) > 0 {
		saveAGYModelsCache(binding.EnvironmentID, version, choices.Models, time.Now().UTC())
	}
	return choices, nil
}

func (h harborService) AGYModelChoices(binding profileBinding, project string) (agyModelChoices, error) {
	return h.agyModelChoices(binding, project, false)
}

func (h harborService) RefreshAGYModelChoices(binding profileBinding, project string) (agyModelChoices, error) {
	return h.agyModelChoices(binding, project, true)
}

func (h harborService) SaveSessionAGYOptions(expected sessionView, options agyOptions) error {
	if !canEditAGYOptions(expected) {
		return errors.New("only stopped, Profile-bound Antigravity sessions can change options")
	}
	if err := options.validate(expected.CLI, true); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return h.WithProfileClient(ctx, profileClientRequest{*expected.Profile}, profileConfig, func(profileClientScope) error {
		lock, err := lockSession(expected.ID)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := validateLaunchState(expected.session); err != nil {
			return err
		}
		return withSessions(func(records []session) ([]session, error) {
			for index := range records {
				if records[index].ID == expected.ID && sameSession(records[index], expected.session) {
					records[index].AGYOptions = options.saved()
					return records, nil
				}
			}
			return nil, errors.New("session changed; review it again")
		})
	})
}

func formatAGYObservedModelMode(snap *agyStatusSnapshot) string {
	if snap == nil {
		return ""
	}
	var parts []string
	if snap.Model != nil {
		model := formatAGYModelDisplay(snap.Model)
		if model != "" {
			if snap.Model.Effort != "" {
				model += " · effort " + cleanUI(snap.Model.Effort)
			}
			parts = append(parts, model)
		}
	}
	if mode := strings.TrimSpace(cleanUI(snap.CycleMode)); mode != "" {
		parts = append(parts, "mode "+mode)
	}
	return strings.Join(parts, " · ")
}
