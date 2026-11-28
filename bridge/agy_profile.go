package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

func defaultAGYAdminSettingsPaths() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Library/Application Support/Antigravity/admin_settings.json"}
	case "linux":
		return []string{"/etc/antigravity/admin_settings.json"}
	default:
		return nil
	}
}

// agyAdminSettingsPaths names the OS-managed admin_settings.json locations that
// Antigravity CLI reads with higher precedence than environment variables.
// Tests may override this slice via setAGYAdminSettingsPaths to avoid data races
// with background health-check goroutines.
var (
	agyAdminSettingsMu    sync.RWMutex
	agyAdminSettingsPaths = defaultAGYAdminSettingsPaths()
)

func getAGYAdminSettingsPaths() []string {
	agyAdminSettingsMu.RLock()
	defer agyAdminSettingsMu.RUnlock()
	return append([]string(nil), agyAdminSettingsPaths...)
}

func setAGYAdminSettingsPaths(paths []string) []string {
	agyAdminSettingsMu.Lock()
	defer agyAdminSettingsMu.Unlock()
	prev := append([]string(nil), agyAdminSettingsPaths...)
	agyAdminSettingsPaths = append([]string(nil), paths...)
	return prev
}

func (harborService) ensureAGYProfile() (profile, error) {
	var result profile
	env, err := userEnvironment()
	if err != nil {
		return result, err
	}
	home := environmentValue(env, "HOME")
	identity, err := profileDirectory(home, false)
	if err != nil {
		return result, fmt.Errorf("Antigravity user home: %w", err)
	}
	err = withProfiles(true, func(registry *profileRegistry) (bool, error) {
		for _, candidate := range registry.Profiles {
			if _, err := bindingOf(candidate, agyClient); err == nil {
				result = candidate
				return false, nil
			}
		}
		id, err := opaqueProfileID()
		if err != nil {
			return false, err
		}
		environmentID, err := opaqueProfileID()
		if err != nil {
			return false, err
		}
		result = profile{
			ID: id, WorkspaceID: registry.WorkspaceID, Kind: profileExisting, Name: "Antigravity environment",
			Clients: []profileClientHome{{ID: environmentID, Client: agyClient, Home: home, HomeIdentity: identity}},
		}
		registry.Profiles = append(registry.Profiles, result)
		return true, nil
	})
	return result, err
}

func agyConfigDirectory(home string) string {
	return filepath.Join(home, ".gemini", "config")
}

func resolveAGYProfile(binding profileBinding, selected profile, home profileClientHome) (profileClientEnvironment, error) {
	if selected.Kind != profileExisting || home.Client != agyClient {
		return profileClientEnvironment{}, ErrProfileIdentity
	}
	identity, err := profileDirectory(home.Home, false)
	if err != nil || !directoryIdentityMatches(home.HomeIdentity, identity) {
		return profileClientEnvironment{}, fmt.Errorf("Antigravity user home: %w", ErrProfileHome)
	}
	env, err := userEnvironment()
	if err != nil {
		return profileClientEnvironment{}, err
	}
	config := agyConfigDirectory(home.Home)
	if override := environmentValue(env, "ANTIGRAVITY_CLI_CONFIG_DIR"); override != "" && override != config {
		return profileClientEnvironment{}, errors.New("Antigravity hook directory differs from the client's default; remove the Herdr override before using this Profile")
	}
	data := filepath.Join(home.Home, ".gemini", "antigravity-cli")
	for _, dir := range []string{filepath.Dir(data), data, config} {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			continue
		}
		if _, err := profileDirectory(dir, false); err != nil {
			return profileClientEnvironment{}, fmt.Errorf("Antigravity configuration or history directory: %w", err)
		}
	}
	return profileClientEnvironment{
		Binding: binding, ProfileName: selected.Name, Kind: selected.Kind, Home: data, Executable: true,
		Environment: replaceEnvironment(env, map[string]*string{"HOME": &home.Home, "ANTIGRAVITY_CLI_CONFIG_DIR": &config}),
	}, nil
}

type agySessionEnvironment struct {
	Executable      string `json:"executable"`
	Version         string `json:"version,omitempty"`
	ProjectIdentity string `json:"project_identity"`
	HistoryIdentity string `json:"history_identity"`
}

func agyEnvironmentEvidence(project string, environment profileClientEnvironment) (agySessionEnvironment, error) {
	program, err := nativeAGYPath()
	if err != nil {
		return agySessionEnvironment{}, err
	}
	projectIdentity, err := observedDirectoryIdentity(project)
	if err != nil {
		return agySessionEnvironment{}, fmt.Errorf("Antigravity project: %w", err)
	}
	historyIdentity, err := profileDirectory(environment.Home, false)
	if err != nil {
		return agySessionEnvironment{}, fmt.Errorf("Antigravity history root: %w", err)
	}
	return agySessionEnvironment{
		Executable:      program,
		Version:         agyVersion(environment.Environment),
		ProjectIdentity: projectIdentity,
		HistoryIdentity: historyIdentity,
	}, nil
}

func observedDirectoryIdentity(path string) (string, error) {
	canonical, err := checkDirectory(path)
	if err != nil || canonical != path {
		return "", errors.New("working directory changed")
	}
	f, stat, _, err := openVerifiedDirectory(path, true)
	if err != nil {
		return "", errors.New("working directory changed")
	}
	defer f.Close()
	return directoryIdentityFromFD(int(f.Fd()), stat)
}

func checkAGYEnvironment(s session, environment profileClientEnvironment) error {
	if s.AGYEnvironment == nil || s.Mode != "local" || environment.Kind != profileExisting {
		return errors.New("Antigravity requires its recorded shared environment and Native connection")
	}
	if err := checkAGYDirectConnection(s.WorkingDirectory, environment.Environment); err != nil {
		return err
	}
	current, err := agyEnvironmentEvidence(s.WorkingDirectory, environment)
	if err != nil {
		return err
	}
	switch {
	case !directoryIdentityMatches(s.AGYEnvironment.ProjectIdentity, current.ProjectIdentity):
		return errors.New("Antigravity project was replaced; restore the original directory before recovery")
	case !directoryIdentityMatches(s.AGYEnvironment.HistoryIdentity, current.HistoryIdentity):
		return errors.New("Antigravity history root was replaced; restore the original environment before recovery")
	}
	return nil
}

// checkAGYDirectConnection enforces Harbor's Antigravity native-only contract:
// sessions must use official Google / Gemini Enterprise sign-in directly, with
// no AGY_LLM_GATEWAY_* or GOOGLE_GEMINI_BASE_URL overrides, no OS-level
// admin_settings.json gateway, and no settings.json modelProvider/gateway override.
// Harbor refuses launch/recovery rather than silently stripping variables or
// changing the user's authentication method (GEMINI_API_KEY alone is untouched).
func checkAGYDirectConnection(project string, env []string) error {
	var badEnv []string
	var badAuthEnv []string
	for _, pair := range env {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		if strings.HasPrefix(key, "AGY_LLM_GATEWAY_") || key == "GOOGLE_GEMINI_BASE_URL" {
			badEnv = append(badEnv, key)
			continue
		}
		switch key {
		case "AGY_CLI_FORCE_FILE_TOKEN_STORAGE", "AGY_ACP_FORCE_FILE_STORAGE", "AGY_ADC_AUTH", "ANTIGRAVITY_CREDENTIAL_SCOPE", "AGY_CDE_ENTERPRISE_AUTH", "AGY_CDE_SEAMLESS_AUTH":
			badAuthEnv = append(badAuthEnv, key)
		}
	}
	if len(badEnv) > 0 {
		sort.Strings(badEnv)
		return fmt.Errorf("Antigravity native sessions forbid gateway/custom endpoint overrides; unset %s before continuing", strings.Join(badEnv, ", "))
	}
	if len(badAuthEnv) > 0 {
		sort.Strings(badAuthEnv)
		return fmt.Errorf("Antigravity M1 sessions require default shared OS Keychain Google sign-in; unset non-Keychain/ADC auth override %s before continuing", strings.Join(badAuthEnv, ", "))
	}

	for _, adminPath := range getAGYAdminSettingsPaths() {
		if err := inspectAGYConfigFile(adminPath, true); err != nil {
			return err
		}
	}

	home := environmentValue(env, "HOME")
	var settingsPaths []string
	if home != "" {
		settingsPaths = append(settingsPaths,
			filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
			filepath.Join(home, ".gemini", "config", "settings.json"),
		)
	}
	for dir := filepath.Clean(project); filepath.IsAbs(dir); dir = filepath.Dir(dir) {
		settingsPaths = append(settingsPaths, filepath.Join(dir, ".gemini", "settings.json"))
		if dir == filepath.Dir(dir) {
			break
		}
	}
	for _, path := range settingsPaths {
		if err := inspectAGYConfigFile(path, false); err != nil {
			return err
		}
	}
	return nil
}

func inspectAGYConfigFile(path string, admin bool) error {
	const limit = 2 << 20
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("Antigravity configuration %s cannot be inspected: %w", path, err)
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return fmt.Errorf("Antigravity configuration %s is not a readable regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("Antigravity configuration %s cannot be read: %w", path, err)
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(raw) > limit {
		return fmt.Errorf("Antigravity configuration %s cannot be read", path)
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("Antigravity configuration %s is invalid JSON; repair it before launching", path)
	}
	if _, ok := parsed.(map[string]any); !ok {
		return fmt.Errorf("Antigravity configuration %s must be a JSON object; repair it before launching", path)
	}
	if reason := findDisallowedAGYConfig(parsed, admin); reason != "" {
		return fmt.Errorf("Antigravity native sessions forbid gateway or non-account provider configuration (%s in %s); remove it before starting or recovering", reason, path)
	}
	return nil
}

func normalizeAGYConfigKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	key = strings.ReplaceAll(key, "_", "")
	key = strings.ReplaceAll(key, "-", "")
	return key
}

func isNonEmptyJSONValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return strings.TrimSpace(x) != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		for _, child := range x {
			if isNonEmptyJSONValue(child) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func findDisallowedAGYConfig(node any, admin bool) string {
	obj, ok := node.(map[string]any)
	if !ok {
		return ""
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := obj[k]
		norm := normalizeAGYConfigKey(k)
		switch norm {
		case "modelprovider":
			if v == nil {
				break
			}
			s, isStr := v.(string)
			if !isStr {
				return "modelProvider"
			}
			provider := strings.ToLower(strings.TrimSpace(s))
			if provider == "gemini" || strings.Contains(provider, "gateway") {
				return fmt.Sprintf("modelProvider=%q (official Google / Gemini Enterprise sign-in required)", strings.TrimSpace(s))
			}
		case "adcauth", "useadc":
			if isNonEmptyJSONValue(v) {
				if strVal, ok := v.(string); ok && (strings.EqualFold(strings.TrimSpace(strVal), "false") || strings.TrimSpace(strVal) == "0") {
					break
				}
				return k
			}
		case "wireprotocol", "custommodelsconfig", "custommodels", "baseurl", "apibase", "proxyurl":
			if isNonEmptyJSONValue(v) {
				return k
			}
		case "endpoint":
			if admin && isNonEmptyJSONValue(v) {
				return k
			}
		case "auth":
			if authMap, ok := v.(map[string]any); ok {
				authType := strings.ToLower(strings.TrimSpace(fmt.Sprint(authMap["type"])))
				if authType == "gateway" || authType == "adc" {
					return "auth.type=" + authType
				}
			}
		default:
			if strings.Contains(norm, "gateway") && isNonEmptyJSONValue(v) {
				return k
			}
		}
		if childReason := findDisallowedAGYConfig(v, admin); childReason != "" {
			return k + "." + childReason
		}
	}
	return ""
}
