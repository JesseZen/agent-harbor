package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const codexPoolOptIn = "AGENT_HARBOR_EXPERIMENTAL_CODEX_DAEMON_POOL"
const codexPoolGenerationEnv = "AH_CODEX_POOL_GENERATION"

var errCodexPool = errors.New("experimental Codex daemon pool")

type codexPoolKey struct {
	Profile                                                                                   profileBinding
	Binary, BinaryID, WorkingDirectory, CodexHome, SQLiteHome, Route, ConfigDigest, EnvDigest string
	Settings                                                                                  []string
}

func codexPoolHash(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]), nil
}
func codexPoolDigest(k codexPoolKey) (string, error) {
	if k.Profile.ProfileID == "" || k.Profile.WorkspaceID == "" || k.Profile.EnvironmentID == "" || k.Profile.Client != "codex" ||
		k.Binary == "" || k.BinaryID == "" || k.WorkingDirectory == "" || k.CodexHome == "" || k.SQLiteHome == "" || k.Route == "" || k.ConfigDigest == "" || k.EnvDigest == "" {
		return "", errors.New("incomplete Codex pool key")
	}
	for _, value := range append([]string{k.Profile.WorkspaceID, k.Profile.ProfileID, k.Profile.EnvironmentID, k.Profile.Client, k.Binary, k.BinaryID, k.WorkingDirectory, k.CodexHome, k.SQLiteHome, k.Route, k.ConfigDigest, k.EnvDigest}, k.Settings...) {
		if !utf8.ValidString(value) {
			return "", errors.New("non-UTF-8 Codex pool input")
		}
	}
	return codexPoolHash(k)
}

func poolBinaryIdentity(binary string) (string, string, error) {
	path, err := filepath.EvalSymlinks(binary)
	if err != nil || !filepath.IsAbs(path) {
		return "", "", errors.New("cannot verify the physical Codex binary")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	id, err := poolExecutableFingerprint(f)
	return path, id, err
}

// Hash the descriptor, not a second lookup of its filename.
func poolExecutableFingerprint(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("not a regular Codex binary")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("unsupported executable identity")
	}
	h := sha256.New()
	_, err = io.Copy(h, io.NewSectionReader(f, 0, info.Size()))
	after, e := f.Stat()
	if err != nil || e != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return "", errors.New("Codex binary changed during fingerprinting")
	}
	return fmt.Sprintf("%d:%d:%x", st.Dev, st.Ino, h.Sum(nil)), nil
}

func poolPhysicalDirectory(path string) (string, error) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(canonical) {
		return "", errors.New("cannot verify a pool directory")
	}
	id, err := profileDirectory(canonical, false)
	if err != nil {
		return "", err
	}
	return canonical + "\x00" + id, nil
}

// A shared worker cannot inherit one terminal's hook, callback or selection
// context. All remaining variables (including auth selectors/route) affect the
// hash, but their values are never persisted or logged.
func neutralCodexPoolEnvironment(src []string) ([]string, error) {
	env := make([]string, 0, len(src))
	seen := map[string]bool{}
	for _, v := range src {
		k, _, ok := strings.Cut(v, "=")
		if !ok || k == "" {
			return nil, errors.New("ambiguous daemon environment")
		}
		switch {
		case strings.HasPrefix(k, "HERDR_"), strings.HasPrefix(k, "AH_SESSION_"), strings.HasPrefix(k, "AH_CODEX_"), strings.HasPrefix(k, "AGENT_HARBOR_BRIDGE_"),
			k == "AGENT_HARBOR_SESSION_ID", k == workspacePaneLaunchEnv, k == retiredCodexSelectionOptInEnv, k == retiredCodexSelectionSocketEnv, k == "PWD", k == "OLDPWD", k == "SHLVL", k == "_":
			continue
		}
		if !utf8.ValidString(v) || seen[k] {
			return nil, errors.New("ambiguous daemon environment")
		}
		seen[k] = true
		env = append(env, v)
	}
	slices.Sort(env)
	return env, nil
}

func poolConfigFingerprint(read codexConfigRead, requirements json.RawMessage) (string, bool, error) {
	if len(read.Config) == 0 || len(requirements) == 0 {
		return "", false, errors.New("Codex did not report its effective configuration and requirements")
	}
	// Never detach pane-scoped integrations from their environment. Unknown
	// hook defaults are not evidence that hooks are off.
	// Decoding null or a type mismatch into bool can leave false in the map.
	// Only the literal on the wire is positive evidence for shared admission.
	var features map[string]json.RawMessage
	rawFeatures := read.Config["features"]
	share := json.Unmarshal(rawFeatures, &features) == nil && string(features["hooks"]) == "false" && checkCodexJSON(rawFeatures) == nil
	for _, key := range []string{"notify", "hooks", "mcp_servers", "plugins"} {
		if raw := read.Config[key]; len(raw) > 0 {
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				return "", false, err
			}
			switch x := v.(type) {
			case nil:
			case []any:
				share = share && len(x) == 0
			case map[string]any:
				share = share && len(x) == 0
			default:
				share = false
			}
		}
	}
	var constraints any
	if err := json.Unmarshal(requirements, &constraints); err != nil {
		return "", false, err
	}
	h, err := codexPoolHash([]any{read, constraints})
	return h, share, err
}

func inspectPoolConfig(call func(string, any, any) error, cwd string) (string, bool, error) {
	var cfg codexConfigRead
	var req json.RawMessage
	if err := call("config/read", map[string]any{"cwd": cwd, "includeLayers": true}, &cfg); err != nil {
		return "", false, err
	}
	if err := call("configRequirements/read", map[string]any{}, &req); err != nil {
		return "", false, err
	}
	return poolConfigFingerprint(cfg, req)
}

// Native hooks/MCP/notify make the run private. Establish that before reading
// an entire binary for a key that would never be used. Eligible runs hash the
// descriptor while the pinned native config probe still owns its process.
func inspectPoolAdmission(call func(string, any, any) error, cwd string, image *os.File) (config, binaryID string, err error) {
	config, share, err := inspectPoolConfig(call, cwd)
	if err != nil || !share {
		return config, "", err
	}
	binaryID, err = poolExecutableFingerprint(image)
	return config, binaryID, err
}

// The default remains private. These are deliberately documented modes, not
// silent fallbacks from a failed pool startup. Errors after admission are fatal.
func codexServerForRun(s session, env profileClientEnvironment, binary string, settings, clientEnv []string, token string, needsThreadProof bool) (*ownedCodexServer, error) {
	private := func() (*ownedCodexServer, error) {
		return startOwnedCodexServer(binary, settings, s.WorkingDirectory, clientEnv)
	}
	if os.Getenv(codexPoolOptIn) != "1" {
		return private()
	}
	reason := ""
	switch {
	case runtime.GOOS != "linux":
		return nil, fmt.Errorf("%w: %s=1 requires Linux kernel process-ownership and child-death evidence; unset it to use private App Servers on %s", errCodexPool, codexPoolOptIn, runtime.GOOS)
	case needsThreadProof:
		reason = "reviewed resume needs private thread ownership"
	case harborStatusLineSelected(s):
		reason = "Harbor status callbacks belong to this run"
	case s.Profile == nil || env.Kind != profileIsolated || s.Mode != "local" || s.CLI != "codex":
		reason = "pooling requires a bound, isolated Native Codex Profile"
	}
	if reason != "" {
		fmt.Fprintln(os.Stderr, "Using a private Codex App Server:", reason)
		return private()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	key := codexPoolKey{Profile: *s.Profile, Route: s.Mode, Settings: settings}
	daemonEnv, err := neutralCodexPoolEnvironment(clientEnv)
	if err != nil {
		return nil, errors.Join(errCodexPool, err)
	}
	key.EnvDigest, err = codexPoolHash(daemonEnv)
	if err != nil {
		return nil, errors.Join(errCodexPool, err)
	}
	for dst, path := range map[*string]string{&key.WorkingDirectory: s.WorkingDirectory, &key.CodexHome: env.Home, &key.SQLiteHome: env.SQLite} {
		*dst, err = poolPhysicalDirectory(path)
		if err != nil {
			return nil, errors.Join(errCodexPool, err)
		}
	}
	key.Binary, err = filepath.EvalSymlinks(binary)
	if err != nil {
		return nil, errors.Join(errCodexPool, err)
	}
	if !filepath.IsAbs(key.Binary) {
		return nil, errors.Join(errCodexPool, errors.New("not an absolute Codex binary"))
	}
	image, err := os.Open(key.Binary)
	if err != nil {
		return nil, errors.Join(errCodexPool, err)
	}
	defer image.Close()
	probe := env
	probe.Environment = daemonEnv
	err = withCodexAppServerArgs(ctx, key.Binary, probe, s.WorkingDirectory, codexDaemonArgs("stdio://", settings), 12*time.Second, image, func(rpc *codexConfigPipe) error {
		var e error
		key.ConfigDigest, key.BinaryID, e = inspectPoolAdmission(rpc.call, s.WorkingDirectory, image)
		return e
	})
	if err != nil {
		return nil, errors.Join(errCodexPool, err)
	}
	still, err := os.Stat(key.Binary)
	pinned, e := image.Stat()
	if err != nil || e != nil || !os.SameFile(still, pinned) {
		return nil, errors.Join(errCodexPool, errors.New("Codex executable changed while checking eligibility"))
	}
	if key.BinaryID == "" {
		fmt.Fprintln(os.Stderr, "Using a private Codex App Server: effective hooks are not explicitly off or callback integrations are configured.")
		return private()
	}
	digest, err := codexPoolDigest(key)
	if err != nil {
		return nil, errors.Join(errCodexPool, err)
	}
	pooled, err := acquireCodexPool(ctx, env.Runtime, digest, key.Binary, s.WorkingDirectory, settings, daemonEnv, codexPoolMember{s.ID, token}, key.BinaryID)
	if err != nil {
		return nil, errors.Join(errCodexPool, err)
	}
	rpc, err := connectCodexRPC(ctx, pooled.socket)
	if err == nil {
		defer rpc.conn.CloseNow()
		var active string
		var allowed bool
		active, allowed, err = inspectPoolConfig(func(m string, p, v any) error { return rpc.call(ctx, m, p, v) }, s.WorkingDirectory)
		if err == nil && (!allowed || active != key.ConfigDigest) {
			err = errors.New("effective configuration changed before pool admission")
		}
	}
	if err != nil {
		pooled.Close()
		return nil, errors.Join(errCodexPool, err)
	}
	return pooled, nil
}
