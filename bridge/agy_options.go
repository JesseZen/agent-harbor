package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const (
	agyOptionsSaved       = "Antigravity options saved for the next launch."
	agyModelsQueryTimeout = 4 * time.Second
)

// agyOptions holds Antigravity CLI launch overrides passed strictly via official
// CLI flags (--model, --effort, --mode, --sandbox, repeatable --add-dir).
// Completely decoupled from codexOptions and never writes to settings.json.
type agyOptions struct {
	Model          string   `json:"model,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	Mode           string   `json:"mode,omitempty"`
	Sandbox        bool     `json:"sandbox,omitempty"`
	AdditionalDirs []string `json:"additional_dirs,omitempty"`
}

var (
	agyEfforts = []string{"", "low", "medium", "high", "xhigh", "max"}
	agyModes   = []string{"", "accept-edits", "auto", "plan"}
)

type agyOptionError struct{ field, reason string }

func (err *agyOptionError) Error() string { return err.field + ": " + err.reason }

func (o agyOptions) empty() bool {
	return o.Model == "" && o.Effort == "" && o.Mode == "" && !o.Sandbox && len(o.AdditionalDirs) == 0
}

func (o agyOptions) saved() *agyOptions {
	if o.empty() {
		return nil
	}
	copy := o
	copy.AdditionalDirs = slices.Clone(o.AdditionalDirs)
	return &copy
}

func agyOptionsValue(saved *agyOptions) agyOptions {
	if saved == nil {
		return agyOptions{}
	}
	copy := *saved
	copy.AdditionalDirs = slices.Clone(saved.AdditionalDirs)
	return copy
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
	if !slices.Contains(agyModes, o.Mode) {
		return &agyOptionError{"Mode", "choose Inherited, Accept edits, Auto or Plan"}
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
		args = append(args, "--effort", o.Effort)
	}
	if o.Mode != "" {
		args = append(args, "--mode", o.Mode)
	}
	if o.Sandbox {
		args = append(args, "--sandbox")
	}
	for _, directory := range o.AdditionalDirs {
		args = append(args, "--add-dir", directory)
	}
	return args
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

func agyOptionSandboxLabel(enabled bool) string {
	if enabled {
		return "On"
	}
	return "Inherited"
}

func (o agyOptions) summary() string {
	var values []string
	if o.Model != "" {
		values = append(values, cleanUI(o.Model))
	}
	if o.Effort != "" {
		values = append(values, o.Effort)
	}
	if o.Mode != "" {
		values = append(values, agyOptionModeLabel(o.Mode))
	}
	if o.Sandbox {
		values = append(values, "Sandbox")
	}
	if len(o.AdditionalDirs) == 1 {
		values = append(values, "+1 dir")
	} else if len(o.AdditionalDirs) > 1 {
		values = append(values, fmt.Sprintf("+%d dirs", len(o.AdditionalDirs)))
	}
	if len(values) == 0 {
		return "Inherited"
	}
	return strings.Join(values, " · ")
}

type agyModelCandidate struct {
	ID          string
	DisplayName string
}

type agyModelChoices struct {
	Models []agyModelCandidate
	Notice string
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
						client.LastAGYOptions = options.saved()
						return true, nil
					}
				}
			}
			return false, ErrProfileIdentity
		})
	})
}

func (h harborService) AGYModelChoices(binding profileBinding, project string) (agyModelChoices, error) {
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
	return queryAGYModels(context.Background(), "", env.Environment, project), nil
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
