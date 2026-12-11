package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

func claudeConfigRoot(env []string) string {
	if config := environmentValue(env, "CLAUDE_CONFIG_DIR"); config != "" {
		return config
	}
	if home := environmentValue(env, "HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, ".claude")
	}
	return ""
}

func (h harborService) ensureClaudeProfile() (profile, error) {
	var result profile
	unlock, err := lockProfileInitialization()
	if err != nil {
		return result, err
	}
	defer unlock()
	err = withProfiles(false, func(r *profileRegistry) (bool, error) {
		for _, p := range r.Profiles {
			if p.ID == r.SelectedID {
				if _, err := bindingOf(p, claudeClient); p.Kind == profileIsolated || err == nil {
					result = p
					return false, nil
				}
			}
		}
		for _, p := range r.Profiles {
			if _, err := bindingOf(p, claudeClient); err == nil && (p.Kind == profileExisting || r.SelectedID == "") {
				result = p
				return false, nil
			}
		}
		return false, nil
	})
	if errors.Is(err, ErrProfileNotFound) {
		env, envErr := userEnvironment()
		if envErr != nil {
			return profile{}, envErr
		}
		records, readErr := initialProfileSessions()
		if readErr != nil {
			return profile{}, readErr
		}
		if !hasClaudeProfileData(env, records) {
			result, err = h.createInitialCodexProfile(true)
			if err != nil {
				return profile{}, err
			}
			if _, err := bindingOf(result, claudeClient); err != nil {
				result = profile{}
			}
		}
	} else if err != nil {
		return profile{}, err
	}
	if result.ID != "" {
		return result, nil
	}
	return ensureExistingClaudeProfile()
}

// Called with the initialization lock held.
func ensureExistingClaudeProfile() (profile, error) {
	var result profile
	err := withProfiles(true, func(r *profileRegistry) (bool, error) {
		for _, p := range r.Profiles {
			if _, err := bindingOf(p, claudeClient); p.Kind == profileExisting && err == nil {
				result = p
				return false, nil
			}
		}
		env, err := userEnvironment()
		if err != nil {
			return false, err
		}
		result, err = registerClaudeProfile(r, "Claude environment", claudeConfigRoot(env), env, true)
		return err == nil, err
	})
	return result, err
}

func addIsolatedClaudeHome(profiles []profile, p *profile, base string, created *profileDirectories) error {
	id, err := opaqueProfileID()
	if err != nil {
		return err
	}
	home := profileClientHome{
		ID: id, Client: claudeClient,
		Home: filepath.Join(base, "claude"), Runtime: filepath.Join(base, "claude-runtime"),
	}
	if home.HomeIdentity, err = created.make(home.Home); err != nil {
		return err
	}
	if home.RuntimeIdentity, err = created.make(home.Runtime); err != nil {
		return err
	}
	if err := checkProfileAliases(profiles, p.ID, home); err != nil {
		return err
	}
	if err := checkProfileAliases([]profile{*p}, p.ID, home); err != nil {
		return err
	}
	p.Clients = append(p.Clients, home)
	return nil
}

// Called with the registry locked. Only default initialization may create the
// directory. Explicit registration and all resolution require an existing root.
func registerClaudeProfile(r *profileRegistry, name, config string, env []string, initialize bool) (profile, error) {
	if !filepath.IsAbs(config) || filepath.Clean(config) != config {
		return profile{}, fmt.Errorf("Claude configuration directory: %w", ErrProfileHome)
	}
	id, err := opaqueProfileID()
	if err != nil {
		return profile{}, err
	}
	envID, err := opaqueProfileID()
	if err != nil {
		return profile{}, err
	}
	home := profileClientHome{ID: envID, Client: claudeClient, Home: config}
	if err := checkProfileAliases(r.Profiles, id, home); err != nil {
		return profile{}, err
	}
	if _, err := os.Lstat(config); initialize && os.IsNotExist(err) {
		if _, err := profileDirectory(filepath.Dir(config), false); err != nil {
			return profile{}, fmt.Errorf("Claude configuration parent: %w", err)
		}
		if err := os.Mkdir(config, 0700); err != nil {
			return profile{}, fmt.Errorf("could not initialize Claude configuration directory: %w", err)
		}
	}
	home.HomeIdentity, err = profileDirectory(config, false)
	if err != nil {
		return profile{}, fmt.Errorf("Claude configuration directory: %w", err)
	}
	// Capture the resolved override, including explicit CLI registrations.
	paths := snapshotUserPaths(env)
	paths["CLAUDE_CONFIG_DIR"] = &config
	p := profile{ID: id, WorkspaceID: r.WorkspaceID, Kind: profileExisting, Name: name, Clients: []profileClientHome{home}, OriginalPaths: paths}
	r.Profiles = append(r.Profiles, p)
	return p, nil
}

// On case-insensitive filesystems two differently spelled paths can refer to
// the same root or an ancestor of that root.
func claudePathAliases(a, b string) bool {
	contains := func(root, path string) bool {
		rootInfo, err := os.Stat(root)
		if err != nil {
			return false
		}
		for dir := path; ; dir = filepath.Dir(dir) {
			if info, err := os.Stat(dir); err == nil && os.SameFile(rootInfo, info) {
				return true
			}
			if dir == filepath.Dir(dir) {
				return false
			}
		}
	}
	return contains(a, b) || contains(b, a)
}

func resolveClaudeProfile(b profileBinding, p profile, h profileClientHome) (profileClientEnvironment, error) {
	if p.Kind == profileIsolated {
		root, err := bridgeHome()
		if err != nil {
			return profileClientEnvironment{}, err
		}
		base := filepath.Join(root, "profiles", p.ID)
		if h.Home != filepath.Join(base, "claude") || h.Runtime != filepath.Join(base, "claude-runtime") || h.SQLite != "" {
			return profileClientEnvironment{}, ErrProfileIdentity
		}
	}
	homeID, runtimeID, err := claudeDirectories(p.Kind, h.Home, h.Runtime)
	if err != nil {
		return profileClientEnvironment{}, err
	}
	if !directoryIdentityMatches(h.HomeIdentity, homeID) {
		return profileClientEnvironment{}, fmt.Errorf("Claude configuration directory: %w", ErrProfileIdentity)
	}
	if p.Kind == profileIsolated && !directoryIdentityMatches(h.RuntimeIdentity, runtimeID) {
		return profileClientEnvironment{}, fmt.Errorf("Claude runtime directory: %w", ErrProfileIdentity)
	}
	profiles, err := (harborService{}).Profiles()
	if err != nil {
		return profileClientEnvironment{}, err
	}
	if err := checkProfileAliases(profiles, p.ID, h); err != nil {
		return profileClientEnvironment{}, err
	}
	env, err := userEnvironment()
	if err != nil {
		return profileClientEnvironment{}, err
	}
	paths := make(map[string]*string, len(p.OriginalPaths)+1)
	if p.Kind == profileIsolated {
		for _, pair := range env {
			key, _, _ := strings.Cut(pair, "=")
			if isolatedClaudeVariable(key) {
				paths[key] = nil
			}
		}
		paths["TMPDIR"], paths["XDG_RUNTIME_DIR"] = &h.Runtime, &h.Runtime
	} else {
		for _, key := range userPathKeys {
			if value, ok := p.OriginalPaths[key]; ok {
				paths[key] = value
			}
		}
	}
	paths["CLAUDE_CONFIG_DIR"] = &h.Home
	return profileClientEnvironment{
		Binding: b, ProfileName: p.Name, Kind: p.Kind, Home: h.Home, Runtime: h.Runtime,
		Environment: replaceEnvironment(env, paths), Executable: true,
	}, nil
}

func isolatedClaudeVariable(key string) bool {
	switch key {
	case "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_API_KEY_HELPER_TTL_MS",
		"AGENT_HARBOR_MAGPIE_KEY":
		return true
	default:
		return strings.HasPrefix(key, "ANTHROPIC_") || strings.HasPrefix(key, "CLAUDE_CODE_USE_")
	}
}

func claudeDirectories(kind profileKind, home, runtime string) (homeID, runtimeID string, err error) {
	if kind != profileExisting && kind != profileIsolated {
		return "", "", ErrProfileUnsupported
	}
	private := kind == profileIsolated
	homeID, err = profileDirectory(home, private)
	if err != nil {
		return "", "", fmt.Errorf("Claude configuration directory: %w", err)
	}
	if private || runtime != "" {
		runtimeID, err = profileDirectory(runtime, private)
		if err != nil {
			return "", "", fmt.Errorf("Claude runtime directory: %w", err)
		}
	}
	return homeID, runtimeID, nil
}

var errClaudeProfileReview = errors.New("legacy Claude session requires review of its original configuration directory; use ah profiles review")

// Recognize the registry entry without resolving a launch environment.
func legacyClaudeProfile(s session, profiles []profile) (profile, bool) {
	if s.CLI != claudeClient {
		return profile{}, false
	}
	if s.Profile == nil {
		return profile{}, true
	}
	b := s.Profile
	for _, p := range profiles {
		if p.ID != b.ProfileID || p.WorkspaceID != b.WorkspaceID || p.Kind != profileExisting {
			continue
		}
		for _, home := range p.Clients {
			if home.ID == b.EnvironmentID && home.Client != claudeClient {
				return p, true
			}
		}
	}
	return profile{}, false
}

func checkClaudeProfileClaim(s session, original profile, target string) error {
	if len(original.OriginalPaths) != 0 {
		root := claudeConfigRoot(replaceEnvironment(nil, original.OriginalPaths))
		if root == "" || root != target {
			return errors.New("selected Claude configuration directory differs from the original Profile paths")
		}
	}
	if s.ClaudeEnvironment != nil && s.ClaudeEnvironment.ConfigDir != target {
		return errors.New("selected Claude configuration directory differs from the saved session environment")
	}
	if s.Profile == nil && s.ClaudeEnvironment == nil && len(original.OriginalPaths) == 0 &&
		s.Conversation != nil && validClientReference(claudeClient, s.Conversation.Reference) {
		return checkClaudeTranscript(target, s.WorkingDirectory, s.Conversation.Reference.Value)
	}
	return nil
}

type claudeSessionEnvironment struct {
	Executable         string   `json:"executable"`
	Version            string   `json:"version,omitempty"`
	ConfigDir          string   `json:"config_dir"`
	ConfigIdentity     string   `json:"config_identity"`
	ProjectIdentity    string   `json:"project_identity"`
	AuthMethod         string   `json:"auth_method,omitempty"`
	APIProvider        string   `json:"api_provider,omitempty"`
	ConnectionEnv      []string `json:"connection_env,omitempty"`
	BaseURL            string   `json:"base_url,omitempty"`
	SettingsDigest     string   `json:"settings_digest,omitempty"`
	MagpieURL          string   `json:"magpie_url,omitempty"`
	MagpieModel        string   `json:"magpie_model,omitempty"`
	StrictRouteBinding string   `json:"strict_route_binding,omitempty"` // nonsecret destination evidence; not a second selection
}

type claudeAccountStatus struct {
	Binding     profileBinding `json:"binding"`
	ProfileName string         `json:"profile_name"`
	Kind        profileKind    `json:"kind"`
	ConfigDir   string         `json:"config_dir"`
	LoggedIn    bool           `json:"logged_in"`
	AuthMethod  string         `json:"auth_method,omitempty"`
	APIProvider string         `json:"api_provider,omitempty"`
	Checked     bool           `json:"checked"`
	Notice      string         `json:"notice,omitempty"`
}

type claudeAuthStatus struct {
	ConfigDirectory string `json:"configDirectory"`
	LoggedIn        *bool  `json:"loggedIn"`
	AuthMethod      string `json:"authMethod"`
	APIProvider     string `json:"apiProvider"`
}

var errClaudeAuthDirectory = errors.New("Claude Code auth status reported a different configuration directory; verify the recorded Profile")

func probeClaudeAuth(ctx context.Context, binary, dir, config string, env []string) (claudeAuthStatus, error) {
	out, _, err := claudeProbeContext(ctx, binary, dir, env, "auth", "status", "--json")
	var status claudeAuthStatus
	if json.Unmarshal(out, &status) != nil {
		return claudeAuthStatus{}, errors.New("Claude Code did not return a usable auth status")
	}
	// The documented signed-out result is JSON with exit status 1.
	var exitErr *exec.ExitError
	if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && status.LoggedIn != nil && !*status.LoggedIn) {
		return claudeAuthStatus{}, errors.New("Claude Code could not check auth status")
	}
	if status.ConfigDirectory != "" && status.ConfigDirectory != config {
		return claudeAuthStatus{}, errClaudeAuthDirectory
	}
	// Keep only known categories. Never return account, credential, or
	// arbitrary probe output to the caller.
	switch status.AuthMethod {
	case "", "claude.ai", "oauth", "oauth_token", "api_key", "api_key_helper", "apiKey", "api-key", "console", "bedrock", "vertex", "foundry", "third_party", "none":
	default:
		status.AuthMethod = "other"
	}
	switch status.APIProvider {
	case "", "firstParty", "anthropic", "bedrock", "vertex", "foundry", "awsBedrock", "vertexAi", "microsoftFoundry":
	default:
		status.APIProvider = "other"
	}
	return status, nil
}

func claudeEnvironmentEvidence(s session, e profileClientEnvironment) (claudeSessionEnvironment, error) {
	env := e.Environment
	if claudeMagpieSession(s) {
		env = claudeMagpieEnvironment(env)
	}
	binary, err := resolveNeutralCLIBinary(claudeClient, claudeClient, env)
	if err != nil {
		return claudeSessionEnvironment{}, err
	}
	return claudeEvidenceForBinary(s, e, binary, env)
}

func claudeEvidenceForBinary(s session, e profileClientEnvironment, binary string, env []string) (claudeSessionEnvironment, error) {
	if e.Home == "" || environmentValue(env, "CLAUDE_CONFIG_DIR") != e.Home {
		return claudeSessionEnvironment{}, ErrProfileIdentity
	}
	configID, _, err := claudeDirectories(e.Kind, e.Home, e.Runtime)
	if err != nil {
		return claudeSessionEnvironment{}, err
	}
	projectID, err := observedDirectoryIdentity(s.WorkingDirectory)
	if err != nil {
		return claudeSessionEnvironment{}, fmt.Errorf("Claude project: %w", err)
	}
	var result claudeSessionEnvironment
	if claudeMagpieSession(s) {
		result, err = claudeMagpieConnectionEvidence(s)
	} else {
		result, err = claudeConnectionEvidence(binary, s.WorkingDirectory, e.Home, env)
	}
	if err != nil {
		return claudeSessionEnvironment{}, err
	}
	result.Executable, result.Version = binary, claudeVersionForBinary(binary, env)
	result.ConfigDir, result.ConfigIdentity, result.ProjectIdentity = e.Home, configID, projectID
	return result, nil
}

func checkClaudeDirectories(s session, e profileClientEnvironment) error {
	if s.ClaudeEnvironment == nil || (s.Mode != "local" && !claudeMagpieSession(s)) ||
		e.Home == "" || environmentValue(e.Environment, "CLAUDE_CONFIG_DIR") != e.Home {
		return errors.New("Claude recovery requires its recorded Profile and connection")
	}
	saved := s.ClaudeEnvironment
	configID, _, err := claudeDirectories(e.Kind, e.Home, e.Runtime)
	if err != nil {
		return err
	}
	if saved.ConfigDir != e.Home || !directoryIdentityMatches(saved.ConfigIdentity, configID) {
		return fmt.Errorf("Claude configuration directory: %w", ErrProfileIdentity)
	}
	projectID, err := observedDirectoryIdentity(s.WorkingDirectory)
	if err != nil || !directoryIdentityMatches(saved.ProjectIdentity, projectID) {
		return errors.New("Claude project directory changed; restore the original directory before starting or recovering")
	}
	return nil
}

func checkClaudeEnvironment(s session, e profileClientEnvironment) error {
	if err := checkClaudeDirectories(s, e); err != nil {
		return err
	}
	_, err := currentClaudeConnection(s, e)
	return err
}

func claudeMagpieConnectionEvidence(s session) (claudeSessionEnvironment, error) {
	address, err := parseGatewayAddress(s.MagpieURL)
	if err != nil {
		return claudeSessionEnvironment{}, err
	}
	return claudeSessionEnvironment{AuthMethod: "magpie", BaseURL: address, MagpieURL: address, MagpieModel: s.MagpieModel}, nil
}

func currentClaudeConnection(s session, e profileClientEnvironment) (claudeSessionEnvironment, error) {
	if claudeMagpieSession(s) {
		return claudeMagpieConnectionEvidence(s)
	}
	binary, err := resolveNeutralCLIBinary(claudeClient, claudeClient, e.Environment)
	if err != nil {
		return claudeSessionEnvironment{}, err
	}
	return claudeConnectionEvidence(binary, s.WorkingDirectory, e.Home, e.Environment)
}

func claudeConnectionVariable(key string) bool {
	switch strings.ToUpper(key) {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	}
	switch key {
	case "ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS", "CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
		"CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_MANTLE", "ANTHROPIC_MODEL":
		return true
	default:
		return strings.HasPrefix(key, "ANTHROPIC_DEFAULT_")
	}
}

func claudeConnectionEvidence(binary, project, config string, env []string) (claudeSessionEnvironment, error) {
	var result claudeSessionEnvironment
	digests := sha256.New()
	if err := hashClaudeConfigFiles(digests, claudeSettingsPaths(project, config)); err != nil {
		return result, err
	}
	var pairs []string
	for _, pair := range env {
		key, _, _ := strings.Cut(pair, "=")
		if claudeConnectionVariable(key) {
			pairs = append(pairs, pair)
			result.ConnectionEnv = append(result.ConnectionEnv, key)
		}
	}
	slices.Sort(pairs)
	for _, pair := range pairs {
		digest := sha256.Sum256([]byte(pair))
		digests.Write(digest[:])
	}
	result.SettingsDigest = hex.EncodeToString(digests.Sum(nil))
	slices.Sort(result.ConnectionEnv)
	result.ConnectionEnv = slices.Compact(result.ConnectionEnv)
	if endpoint, err := url.Parse(environmentValue(env, "ANTHROPIC_BASE_URL")); err == nil && (endpoint.Scheme == "http" || endpoint.Scheme == "https") && endpoint.Hostname() != "" {
		result.BaseURL = endpoint.Scheme + "://" + endpoint.Host
	}
	status, err := probeClaudeAuth(context.Background(), binary, project, config, env)
	if errors.Is(err, errClaudeAuthDirectory) {
		return result, err
	}
	result.AuthMethod, result.APIProvider = status.AuthMethod, status.APIProvider
	return result, nil
}

func (h harborService) ClaudeRecoveryConnectionChanged(s session) (bool, error) {
	e, err := sessionClientEnvironment(s)
	if err != nil {
		return false, err
	}
	current, err := currentClaudeConnection(s, e)
	return claudeConnectionSummaryChanged(s.ClaudeEnvironment, current), err
}

func claudeConnectionSummaryChanged(saved *claudeSessionEnvironment, current claudeSessionEnvironment) bool {
	if saved != nil && current.AuthMethod == "magpie" {
		return saved.AuthMethod != current.AuthMethod || saved.MagpieURL != current.MagpieURL || saved.MagpieModel != current.MagpieModel
	}
	return saved != nil && saved.Executable != "" && (saved.SettingsDigest == "" || saved.SettingsDigest != current.SettingsDigest ||
		saved.AuthMethod != current.AuthMethod || saved.APIProvider != current.APIProvider ||
		saved.BaseURL != current.BaseURL || !slices.Equal(saved.ConnectionEnv, current.ConnectionEnv))
}

func (h harborService) reviewClaudeSessionProfile(s session, binding profileBinding) error {
	profiles, err := h.Profiles()
	if err != nil {
		return err
	}
	original, legacy := legacyClaudeProfile(s, profiles)
	if !legacy {
		return errors.New("session already has a dedicated Claude Profile or its original Profile is unavailable")
	}
	if s.HerdrPane != "" {
		view, err := h.Get(s.ID)
		if err != nil {
			return err
		}
		if !sameSession(view.session, s) {
			return errors.New("session changed; review its original environment again")
		}
		if _, err := inspectRecoveryEnd(view, h.PreviousPane); err != nil {
			return fmt.Errorf("confirm the Claude session is stopped before claiming its Profile: %w", err)
		}
	}
	return withProfileClientLock(context.Background(), binding, func() error {
		e, err := h.ResolveProfileClient(profileClientRequest{Binding: binding})
		if err != nil {
			return err
		}
		if err := checkClaudeProfileClaim(s, original, e.Home); err != nil {
			return err
		}
		evidence := s.ClaudeEnvironment
		if evidence == nil {
			configID, err := profileDirectory(e.Home, false)
			if err != nil {
				return err
			}
			projectID, err := observedDirectoryIdentity(s.WorkingDirectory)
			if err != nil {
				return fmt.Errorf("verify the original Claude project before claiming its Profile: %w", err)
			}
			evidence = &claudeSessionEnvironment{ConfigDir: e.Home, ConfigIdentity: configID, ProjectIdentity: projectID}
		}
		return changeSessionRecord(s.ID, func(current session) (*session, error) {
			if !sameSession(current, s) {
				return nil, errors.New("session changed; review its original environment again")
			}
			if processGroupActive(current.ProcessGroup) {
				return nil, errors.New("stop the owned session before reviewing its Profile binding")
			}
			current.Profile, current.ClaudeEnvironment = &binding, evidence
			return &current, nil
		})
	})
}
