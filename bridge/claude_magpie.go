package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
)

func claudeMagpieSession(s session) bool {
	return s.CLI == claudeClient && s.Mode == "magpie"
}

func requireClaudeMagpieIsolation(ctx context.Context, address string, isManaged bool) error {
	base, err := parseGatewayAddress(address)
	if err != nil {
		return err
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/hello", nil)
	if err != nil {
		return err
	}
	response, err := client.Do(req)
	if err != nil {
		return errors.New("Magpie instance offline; start the recorded gateway and retry")
	}
	defer response.Body.Close()
	var hello struct {
		Name                 string `json:"name"`
		AntigravityIsolation bool   `json:"antigravity_isolation"`
		NoAccountDiscovery   bool   `json:"no_account_discovery"`
	}
	const isolation = "Claude requires Magpie to report Antigravity isolation and disabled account discovery"
	const managedRestart = isolation + "; use the current Harbor build and restart managed Magpie with `ah magpie stop && ah magpie start`"
	hint := isolation + "; start a compatible Magpie with MAGPIE_NO_ACCOUNTS=1 and MAGPIE_ANTIGRAVITY_ISOLATION=1"
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&hello) != nil || hello.Name != "magpie" {
		return fmt.Errorf("Magpie instance %s; %s", instanceNotMagpie, hint)
	}
	if hello.AntigravityIsolation && hello.NoAccountDiscovery {
		return nil
	}
	if isManaged {
		if hello.NoAccountDiscovery {
			return errors.New(managedRestart)
		}
		if root, err := bridgeHome(); err == nil {
			record, err := readManagedRecord(managedLayoutFor(filepath.Join(root, "magpie")))
			if err == nil && record != nil && record.Address == base {
				if record.CodexCallerOnly {
					return errors.New(managedRestart)
				}
				return errors.New("managed Magpie uses legacy account pooling (no_account_discovery: false); Claude requires an isolated external or caller-only managed gateway started with MAGPIE_NO_ACCOUNTS=1 and MAGPIE_ANTIGRAVITY_ISOLATION=1")
			}
		}
	}
	return errors.New(hint)
}

func filterClaudeMagpieModels(models []catalogModel) []catalogModel {
	filtered := make([]catalogModel, 0, len(models))
	for _, model := range models {
		provider, name, _ := strings.Cut(model.ID, "/")
		if provider == "" || name == "" || isBlockedAntigravityModelID(model.ID) {
			continue
		}
		switch strings.ToLower(provider) {
		case "auto", "group":
			continue
		}
		if strings.EqualFold(model.OwnedBy, "group") || strings.Contains(strings.ToLower(model.MagpieLabel), "routing group") {
			continue
		}
		filtered = append(filtered, model)
	}
	return filtered
}

// ClaudeMagpieCatalog lists explicit API routes in an isolated gateway. An
// explicit address is sufficient for listing. Session creation binds an instance.
func (h harborService) ClaudeMagpieCatalog(ctx context.Context, binding *profileBinding, instanceOrAddr string) ([]catalogModel, error) {
	if binding != nil {
		if binding.Client != claudeClient {
			return nil, ErrProfileIdentity
		}
		if _, err := h.ResolveProfileClient(profileClientRequest{Binding: *binding}); err != nil {
			return nil, err
		}
	}
	if address, err := parseGatewayAddress(instanceOrAddr); err == nil {
		if err := requireClaudeMagpieIsolation(ctx, address, false); err != nil {
			return nil, err
		}
		return fetchClaudeMagpieCatalog(ctx, address, "")
	}
	if instanceOrAddr == "" {
		id, err := resolveDefaultMagpieInstance(binding, claudeClient)
		if err != nil {
			return nil, err
		}
		instanceOrAddr = id
	}
	instance, err := recordedClaudeMagpieInstance(instanceOrAddr)
	if err != nil {
		return nil, err
	}
	return claudeMagpieCatalogForInstance(ctx, instance, "")
}

func recordedClaudeMagpieInstance(id string) (magpieInstance, error) {
	registry, err := loadMagpieRegistry()
	if err != nil {
		return magpieInstance{}, err
	}
	instance, ok := registry.find(id)
	if !ok {
		return magpieInstance{}, errors.New("recorded Magpie instance not found")
	}
	return instance, nil
}

func claudeMagpieCatalogForInstance(ctx context.Context, instance magpieInstance, gatewayKey string) ([]catalogModel, error) {
	// The root report can build Magpie's model catalog, so check isolation
	// through hello before asking for serving-process evidence.
	if err := requireClaudeMagpieIsolation(ctx, instance.Address, instance.Kind == "managed"); err != nil {
		return nil, err
	}
	health := instance.health(probeGatewayContext(ctx, instance.Address))
	if health.State != instanceVerified {
		return nil, fmt.Errorf("Magpie instance %s; verify the recorded gateway and retry", health.State)
	}
	if instance.ConfigDir == "" {
		return nil, errors.New("Magpie instance configuration is unverified; verify the recorded gateway and retry")
	}
	return fetchClaudeMagpieCatalog(ctx, instance.Address, gatewayKey)
}

func fetchClaudeMagpieCatalog(ctx context.Context, address, gatewayKey string) ([]catalogModel, error) {
	models, err := fetchGatewayCatalog(ctx, address, nil, claudeMagpieGatewayToken(gatewayKey))
	if err != nil {
		return nil, err
	}
	return filterClaudeMagpieModels(models), nil
}

func requireClaudeMagpieModel(models []catalogModel, model string) error {
	if !slices.ContainsFunc(models, func(m catalogModel) bool { return m.ID == model }) {
		return fmt.Errorf("Claude Magpie model %q is unavailable in the recorded gateway", model)
	}
	return nil
}

// Both the registration and the serving process must agree with the session's
// saved address and configuration. A gateway restart may change its PID.
func claudeSessionMagpieCatalog(ctx context.Context, s session, gatewayKey string) ([]catalogModel, error) {
	snapshot := s.InstanceSnapshot
	if !claudeMagpieSession(s) || s.Profile == nil || snapshot == nil || s.InstanceID == "" {
		return nil, errors.New("Claude Magpie requires a recorded Profile and verified Magpie instance")
	}
	instance, err := recordedClaudeMagpieInstance(s.InstanceID)
	if err != nil {
		return nil, err
	}
	if instance.ID != snapshot.ID || instance.Kind != snapshot.Kind || instance.Address != snapshot.Address ||
		instance.Address != s.MagpieURL || instance.ConfigDir != snapshot.ConfigDir {
		return nil, errors.New("Magpie instance changed; restore the recorded instance before retrying")
	}
	return claudeMagpieCatalogForInstance(ctx, instance, gatewayKey)
}

func checkClaudeMagpieModel(s session, gatewayKey string) error {
	// Fail at the public preflight, before opening a pane or waiting for
	// readiness. The private startup check repeats this under its own scope.
	if wantsStrictClaude(s, os.Getenv(claudeModelHookOptIn)) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rows, err := strictClaudeCatalog(ctx, s, gatewayKey)
		if err != nil {
			return err
		}
		_, err = reviewedStrictBinding(s, s.MagpieModel, rows, false)
		return err
	}
	models, err := claudeSessionMagpieCatalog(context.Background(), s, gatewayKey)
	if err != nil {
		return err
	}
	return requireClaudeMagpieModel(models, s.MagpieModel)
}

func confirmClaudeMagpieAuxiliary(instanceID string, yes, jsonOutput bool, in io.Reader, out io.Writer) error {
	instance, err := recordedClaudeMagpieInstance(instanceID)
	if err != nil {
		return err
	}
	if yes || instance.AuxiliaryAcknowledged {
		return nil
	}
	const disclosure = "Magpie may send auxiliary requests containing parts of this conversation to other models or providers"
	if input, ok := in.(*os.File); jsonOutput || ok && !term.IsTerminal(input.Fd()) {
		return errors.New(disclosure + "; review the instance and model, then pass --yes to confirm")
	}
	fmt.Fprintln(out, disclosure+".")
	fmt.Fprint(out, "Type yes to start: ")
	reply, _ := bufio.NewReader(in).ReadString('\n')
	if strings.TrimSpace(reply) != "yes" {
		return errors.New("start cancelled")
	}
	return nil
}

const (
	claudeMagpieKeyEnv        = "AGENT_HARBOR_MAGPIE_KEY"
	claudeMagpieHandoffEnv    = "AGENT_HARBOR_BRIDGE_CLAUDE_KEY_ID"
	claudeMagpieKeyFilePrefix = "gateway-key-"
	claudeMagpieLocalToken    = "magpie-local"
	claudeMagpieHandoffWait   = 3 * time.Second
)

func claudeMagpieGatewayToken(handoffKey string) string {
	if handoffKey != "" {
		return handoffKey
	}
	// Magpie's loopback listener accepts a placeholder when no gateway key
	// is needed. Named gateway keys are supplied explicitly by the caller.
	if key := strings.TrimSpace(os.Getenv(claudeMagpieKeyEnv)); key != "" {
		return key
	}
	return claudeMagpieLocalToken
}

func claudeMagpieEnvironment(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(pair string) bool {
		key, _, _ := strings.Cut(pair, "=")
		return strings.HasPrefix(key, "ANTHROPIC_") || strings.HasPrefix(key, "CLAUDE_CODE_USE_") ||
			key == "CLAUDE_CODE_OAUTH_TOKEN" || key == claudeMagpieKeyEnv || key == claudeMagpieHandoffEnv
	})
}

func claudeMagpieRuntime(s session, e profileClientEnvironment) (string, error) {
	if !validID(s.ID) {
		return "", errors.New("invalid Claude Magpie session ID")
	}
	root := e.Runtime
	if e.Kind != profileIsolated {
		home, err := bridgeHome()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, "claude-magpie-sessions")
		if err := ensureHome(home); err != nil {
			return "", err
		}
		if err := os.Mkdir(root, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
	}
	if _, err := profileDirectory(root, true); err != nil {
		return "", err
	}
	runtime := filepath.Join(root, s.ID)
	if err := os.Mkdir(runtime, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	if _, err := profileDirectory(runtime, true); err != nil {
		return "", err
	}
	return runtime, nil
}

// The pane receives the local marker or a random ID for a one-use key file.
func stageClaudeMagpieKey(s session) (id, stagedPath string, err error) {
	return stageClaudeMagpieKeyFor(s, "")
}

func stageClaudeMagpieKeyFor(s session, supplied string) (id, stagedPath string, err error) {
	key := claudeMagpieGatewayToken(supplied)
	if key == claudeMagpieLocalToken {
		return claudeMagpieLocalToken, "", nil
	}
	e, err := sessionClientEnvironment(s)
	if err != nil {
		return "", "", err
	}
	runtime, err := claudeMagpieRuntime(s, e)
	if err != nil {
		return "", "", err
	}
	pruneClaudeMagpieKeys(filepath.Dir(runtime))
	id = claudeMagpieKeyFilePrefix + randomHexToken(24)
	stagedPath = filepath.Join(runtime, id)
	if err := writePrivate(stagedPath, []byte(key)); err != nil {
		return "", "", err
	}
	return id, stagedPath, nil
}

func pruneClaudeMagpieKeys(root string) {
	dirs, _ := os.ReadDir(root)
	cutoff := time.Now().Add(-time.Minute)
	for _, dir := range dirs {
		if !dir.IsDir() || !validID(dir.Name()) {
			continue
		}
		runtime := filepath.Join(root, dir.Name())
		if _, err := profileDirectory(runtime, true); err != nil {
			continue
		}
		entries, _ := os.ReadDir(runtime)
		for _, entry := range entries {
			suffix, found := strings.CutPrefix(entry.Name(), claudeMagpieKeyFilePrefix)
			token, err := hex.DecodeString(suffix)
			if !found || len(suffix) != 48 || err != nil || len(token) != 24 || strings.ToLower(suffix) != suffix {
				continue
			}
			if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
				_ = os.Remove(filepath.Join(runtime, entry.Name()))
			}
		}
	}
}

func awaitClaudeMagpieKeyConsumed(ctx context.Context, stagedPath string, timeout time.Duration) error {
	if stagedPath == "" {
		return ctx.Err()
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, err := os.Lstat(stagedPath)
		if os.IsNotExist(err) {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("could not check the staged Claude Magpie gateway key: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("timed out waiting for the Herdr pane to consume the staged Claude Magpie gateway key")
		case <-ticker.C:
		}
	}
}

func takeClaudeMagpieKey(s session, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	if id == claudeMagpieLocalToken && claudeMagpieSession(s) {
		return claudeMagpieLocalToken, nil
	}
	suffix, found := strings.CutPrefix(id, claudeMagpieKeyFilePrefix)
	token, err := hex.DecodeString(suffix)
	if !claudeMagpieSession(s) || !found || err != nil || len(token) != 24 {
		return "", errors.New("invalid Claude Magpie gateway key handoff")
	}
	e, err := sessionClientEnvironment(s)
	if err != nil {
		return "", err
	}
	runtime, err := claudeMagpieRuntime(s, e)
	if err != nil {
		return "", err
	}
	path := filepath.Join(runtime, id)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("could not read the staged Claude Magpie gateway key: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return "", fmt.Errorf("could not consume the staged Claude Magpie gateway key: %w", err)
	}
	return string(data), nil
}

func writeClaudeMagpieSettings(s session, e profileClientEnvironment, runToken, gatewayKey string, modelUI *claudeModelHookSettings) (string, error) {
	if token, err := hex.DecodeString(runToken); err != nil || len(token) != 24 {
		return "", errors.New("invalid Claude Magpie run ID")
	}
	address, err := parseGatewayAddress(s.MagpieURL)
	if err != nil {
		return "", err
	}
	runtime, err := claudeMagpieRuntime(s, e)
	if err != nil {
		return "", err
	}
	settings := struct {
		*claudeModelHookSettings
		Model string            `json:"model"`
		Env   map[string]string `json:"env"`
	}{
		claudeModelHookSettings: modelUI,
		Model:                   s.MagpieModel,
		Env: map[string]string{
			"ANTHROPIC_BASE_URL":                     address,
			"ANTHROPIC_AUTH_TOKEN":                   claudeMagpieGatewayToken(gatewayKey),
			"ANTHROPIC_API_KEY":                      "",
			"ANTHROPIC_CUSTOM_HEADERS":               "",
			"ANTHROPIC_MODEL":                        s.MagpieModel,
			"CLAUDE_CODE_OAUTH_TOKEN":                "",
			"ANTHROPIC_DEFAULT_OPUS_MODEL":           s.MagpieModel,
			"ANTHROPIC_DEFAULT_SONNET_MODEL":         s.MagpieModel,
			"ANTHROPIC_DEFAULT_HAIKU_MODEL":          s.MagpieModel,
			"ANTHROPIC_SMALL_FAST_MODEL":             s.MagpieModel,
			"CLAUDE_CODE_SUBAGENT_MODEL":             s.MagpieModel,
			"CLAUDE_CODE_USE_BEDROCK":                "",
			"CLAUDE_CODE_USE_VERTEX":                 "",
			"CLAUDE_CODE_USE_FOUNDRY":                "",
			"CLAUDE_CODE_USE_ANTHROPIC_AWS":          "",
			"CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD": "",
			"CLAUDE_CODE_USE_MANTLE":                 "",
		},
	}
	if modelUI != nil {
		// The native client never gets the Magpie credential in guarded mode.
		settings.Env["ANTHROPIC_BASE_URL"] = modelUI.apiURL
		settings.Env["ANTHROPIC_AUTH_TOKEN"] = modelUI.apiSecret
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	path := filepath.Join(runtime, "settings-"+runToken+".json")
	if err := writePrivate(path, data); err != nil {
		return "", err
	}
	return path, nil
}
