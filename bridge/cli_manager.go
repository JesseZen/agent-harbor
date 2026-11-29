package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cliCompatibility string

const (
	cliCompatCompatible  cliCompatibility = "compatible"
	cliCompatLimited     cliCompatibility = "limited"
	cliCompatUnsupported cliCompatibility = "unsupported"
	cliCompatMissing     cliCompatibility = "missing"
)

type cliSource string

const (
	cliSourceNone       cliSource = "none"
	cliSourceCustom     cliSource = "custom"
	cliSourceManaged    cliSource = "harbor-managed"
	cliSourceHomebrew   cliSource = "homebrew"
	cliSourceNPM        cliSource = "npm"
	cliSourceStandalone cliSource = "standalone"
	cliSourceSystem     cliSource = "system"
)

type cliCapabilities struct {
	AppServer    bool `json:"app_server"`
	RemoteSocket bool `json:"remote_socket"`
	NoDaemon     bool `json:"no_daemon"`
}

type cliStatus struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	BinaryName       string           `json:"binary_name"`
	Installed        bool             `json:"installed"`
	Source           cliSource        `json:"source"`
	SourceDetail     string           `json:"source_detail,omitempty"`
	Path             string           `json:"path,omitempty"`
	ResolvedPath     string           `json:"resolved_path,omitempty"`
	CustomPath       string           `json:"custom_path,omitempty"`
	ManagedInstalled bool             `json:"managed_installed,omitempty"`
	Version          string           `json:"version,omitempty"`
	RawVersion       string           `json:"raw_version,omitempty"`
	SHA256           string           `json:"sha256,omitempty"`
	Compatibility    cliCompatibility `json:"compatibility"`
	Capabilities     *cliCapabilities `json:"capabilities,omitempty"`
	LatestVersion    string           `json:"latest_version,omitempty"`
	UpdateAvailable  bool             `json:"update_available"`
	CheckedAt        *time.Time       `json:"checked_at,omitempty"`
	CheckError       string           `json:"check_error,omitempty"`
	UpdateCommand    string           `json:"update_command,omitempty"`
	CanManageInstall bool             `json:"can_manage_install"`
	Warning          string           `json:"warning,omitempty"`
	Error            string           `json:"error,omitempty"`
	LaunchEnvNotes   string           `json:"launch_env_notes,omitempty"`
	// Inferred package metadata (populated automatically from Homebrew/npm paths).
	NPMPackage  string `json:"npm_package,omitempty"`
	BrewFormula string `json:"brew_formula,omitempty"`
	BrewCask    string `json:"brew_cask,omitempty"`
}

const (
	cliInstallSourceOfficial = "official"
	cliInstallSourceCNMirror = "cn-mirror"
	defaultCNNPMRegistry     = "https://registry.npmmirror.com"
)

func cnNPMRegistry() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_HARBOR_CN_NPM_REGISTRY")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return defaultCNNPMRegistry
}

func normalizeCLIInstallSource(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "official", "default":
		return cliInstallSourceOfficial, nil
	case "cn", "cn-mirror", "mirror", "china", "npmmirror":
		return cliInstallSourceCNMirror, nil
	default:
		return "", fmt.Errorf("unsupported install source %q (expected: official or cn-mirror)", raw)
	}
}

func cliInstallSourceLabel(src string) string {
	if src == cliInstallSourceCNMirror {
		return "China mirror (" + cnNPMRegistry() + ")"
	}
	return "Official"
}

type cliUpdatePlan struct {
	ClientID           string
	ClientName         string
	CurrentVersion     string
	TargetVersion      string
	Source             cliSource
	InstallSource      string // "official" or "cn-mirror"
	ExpectedCustomPath string
	Method             string // "managed" or "command"
	Command            []string
	Env                []string
	DisplayCommand     string
	CanSwitchToManaged bool
	CanSwitchToSystem  bool
	CanToggleSource    bool
	Note               string
	Warning            string
}

type cliPackageArtifact struct {
	ClientID    string `json:"client_id"`
	Version     string `json:"version"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	ArchivePath string `json:"archive_path"`
	SHA256      string `json:"sha256"`
	Format      string `json:"format"` // "tar.gz" or "binary"
	Cached      bool   `json:"cached"`
}

type cliClientRecord struct {
	Name             string     `json:"name,omitempty"`
	Binary           string     `json:"binary,omitempty"`
	CustomPath       string     `json:"custom_path,omitempty"`
	Managed          bool       `json:"managed,omitempty"`
	InstalledVersion string     `json:"installed_version,omitempty"`
	SHA256           string     `json:"sha256,omitempty"`
	UpdatedAt        *time.Time `json:"updated_at,omitempty"`
}

type cliClientsState struct {
	Version int                        `json:"version"`
	Clients map[string]cliClientRecord `json:"clients"`
}

type cliUpdateCacheEntry struct {
	LatestVersion string    `json:"latest_version,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
	Error         string    `json:"error,omitempty"`
}

type cliUpdateCache struct {
	Version int                            `json:"version"`
	Entries map[string]cliUpdateCacheEntry `json:"entries"`
}

const (
	cliUpdateCacheTTL  = 6 * time.Hour
	cliHTTPTimeout     = 8 * time.Second
	cliDownloadTimeout = 10 * time.Minute
	cliMaxMetadataSize = 4 << 20
)

// Declarative specification for zero-maintenance generic CLI clients.
// New clients discovered via Herdr integration.list or user set-path work
// automatically without adding Go adapter structs.
type cliClientSpec struct {
	ID             string
	Name           string
	Binary         string
	NPMPackage     string
	BrewFormula    string
	BrewCask       string
	SelfUpdateCmd  []string
	LatestURL      string // optional upstream latest version URL (otherwise npm registry)
	LaunchEnvNotes string
	DeprecatedNPM  string // optional deprecated npm package warning
	WarnMajorBelow int    // optional major-version migration warning (e.g. OpenCode V1 -> V2)
}

var builtinCLIClientSpecs = []cliClientSpec{
	{
		ID:             claudeClient,
		Name:           claudeLabel,
		Binary:         claudeClient,
		NPMPackage:     "@anthropic-ai/claude-code",
		BrewCask:       "claude-code",
		SelfUpdateCmd:  []string{"claude", "update"},
		LatestURL:      "https://downloads.claude.ai/claude-code-releases/latest",
		LaunchEnvNotes: "Set DISABLE_AUTOUPDATER=1 or DISABLE_UPDATES=1 to prevent background self-updates.",
	},
	{
		ID:            "pi",
		Name:          "Pi",
		Binary:        "pi",
		NPMPackage:    "@earendil-works/pi-coding-agent",
		SelfUpdateCmd: []string{"pi", "update"},
		LatestURL:     "https://pi.dev/api/installer/releases/latest",
		DeprecatedNPM: "@mariozechner/pi-coding-agent",
	},
	{
		ID:             "gemini",
		Name:           "Gemini CLI",
		Binary:         "gemini",
		NPMPackage:     "@google/gemini-cli",
		BrewFormula:    "gemini-cli",
		LaunchEnvNotes: "Uses GEMINI_CLI_HOME for user configuration root.",
	},
	{
		ID:             "opencode",
		Name:           "OpenCode",
		Binary:         "opencode",
		NPMPackage:     "@opencode/cli",
		BrewFormula:    "opencode",
		SelfUpdateCmd:  []string{"opencode", "upgrade"},
		WarnMajorBelow: 2,
	},
}

type cliClientAdapter interface {
	id() string
	name() string
	binaryName() string
	canManageInstall() bool
	launchEnvNotes() string
	validateBinary(path string) (resolved string, meta installMeta, err error)
	detectVersion(ctx context.Context, binary string, env []string) (raw string, semver string, err error)
	checkCapabilities(ctx context.Context, binary, semver string, meta installMeta, env []string) (cliCompatibility, *cliCapabilities, string)
	fetchLatest(ctx context.Context, inferredNPMPkg string) (string, error)
	updateCommand(meta installMeta, semver string) (argv []string, display string, note string)
	downloadPackage(ctx context.Context, targetOS, targetArch string, onProgress cliProgressFunc) (cliPackageArtifact, error)
}

type installMeta struct {
	Source      cliSource
	Detail      string
	NPMPackage  string
	BrewFormula string
	BrewCask    string
}

var validCLIIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)

func normalizeCLIID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	switch id {
	case "claude-code":
		return "claude"
	case "gemini-cli":
		return "gemini"
	}
	return id
}

func isValidCLIID(id string) bool {
	return validCLIIDPattern.MatchString(id)
}

// Discover active CLI adapters in display order:
// 1. Codex (Harbor deep-integration flagship)
// 2. Core declarative specs (claude, pi, gemini, opencode)
// 3. Additional clients dynamically reported by Herdr integration.list (e.g. agy)
// 4. Additional user-registered custom clients in cli-clients.json (e.g. t3code)
func discoverCLIAdapters() []cliClientAdapter {
	seen := map[string]bool{"codex": true}
	out := []cliClientAdapter{codexCLIAdapter{}}
	for _, spec := range builtinCLIClientSpecs {
		seen[spec.ID] = true
		out = append(out, genericCLIAdapter{spec: spec})
	}
	if integrations, err := listHerdrIntegrations(); err == nil {
		for _, item := range integrations {
			id := normalizeCLIID(item.clientKind())
			if id == "" || seen[id] || !isValidCLIID(id) {
				continue
			}
			cmd := strings.TrimSpace(item.Command)
			if cmd == "" || strings.ContainsAny(cmd, " /\\\x00\r\n") {
				continue
			}
			label := strings.TrimSpace(item.Label)
			if label == "" {
				label = item.Target
			}
			seen[id] = true
			out = append(out, genericCLIAdapter{spec: cliClientSpec{
				ID:     id,
				Name:   label,
				Binary: cmd,
			}})
		}
	}
	if root, err := bridgeHome(); err == nil && root != "" {
		if state, err := readCLIClientsState(root); err == nil {
			extraIDs := make([]string, 0, len(state.Clients))
			for id := range state.Clients {
				norm := normalizeCLIID(id)
				if !seen[norm] && isValidCLIID(norm) {
					extraIDs = append(extraIDs, norm)
				}
			}
			sort.Strings(extraIDs)
			for _, id := range extraIDs {
				rec := state.Clients[id]
				name := strings.TrimSpace(rec.Name)
				if name == "" {
					name = id
				}
				bin := strings.TrimSpace(rec.Binary)
				if bin == "" {
					bin = id
				}
				seen[id] = true
				out = append(out, genericCLIAdapter{spec: cliClientSpec{
					ID:     id,
					Name:   name,
					Binary: bin,
				}})
			}
		}
	}
	return out
}

// Find an adapter for a known/discovered CLI, or synthesize a generic adapter
// for any valid CLI name when explicitly referenced (e.g. `cli set-path t3code ...`).
func findCLIAdapter(id string) (cliClientAdapter, bool) {
	norm := normalizeCLIID(id)
	if norm == "" || !isValidCLIID(norm) {
		return nil, false
	}
	if norm == "codex" {
		return codexCLIAdapter{}, true
	}
	for _, spec := range builtinCLIClientSpecs {
		if spec.ID == norm {
			return genericCLIAdapter{spec: spec}, true
		}
	}
	for _, a := range discoverCLIAdapters() {
		if a.id() == norm {
			return a, true
		}
	}
	return nil, false
}

func findStaticOrGenericCLIAdapter(st cliStatus) (cliClientAdapter, bool) {
	norm := normalizeCLIID(st.ID)
	if norm == "" || !isValidCLIID(norm) {
		return nil, false
	}
	if norm == "codex" {
		return codexCLIAdapter{}, true
	}
	for _, spec := range builtinCLIClientSpecs {
		if spec.ID == norm {
			return genericCLIAdapter{spec: spec}, true
		}
	}
	name := strings.TrimSpace(st.Name)
	if name == "" {
		name = norm
	}
	bin := strings.TrimSpace(st.BinaryName)
	if bin == "" {
		bin = norm
	}
	return genericCLIAdapter{spec: cliClientSpec{ID: norm, Name: name, Binary: bin}}, true
}

func findOrCreateCLIAdapter(id string) (cliClientAdapter, bool) {
	if a, ok := findCLIAdapter(id); ok {
		return a, true
	}
	norm := normalizeCLIID(id)
	if !isValidCLIID(norm) {
		return nil, false
	}
	return genericCLIAdapter{spec: cliClientSpec{ID: norm, Name: norm, Binary: norm}}, true
}

func cliClientIDs() []string {
	adapters := discoverCLIAdapters()
	out := make([]string, len(adapters))
	for i, a := range adapters {
		out[i] = a.id()
	}
	return out
}

func cliStatePath(root string) string       { return filepath.Join(root, "cli-clients.json") }
func cliUpdateCachePath(root string) string { return filepath.Join(root, "cli-update-cache.json") }
func cliManagedDir(root, id string) string  { return filepath.Join(root, "cli-bin", id) }
func cliManagedBinaryPath(root, id, bin string) string {
	return filepath.Join(cliManagedDir(root, id), "current", bin)
}

func readCLIClientsState(root string) (cliClientsState, error) {
	empty := cliClientsState{Version: 1, Clients: map[string]cliClientRecord{}}
	if root == "" {
		return empty, nil
	}
	path := cliStatePath(root)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return empty, errors.New("cli-clients.json is not a valid regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return empty, err
	}
	var state cliClientsState
	if err := json.Unmarshal(data, &state); err != nil {
		return empty, fmt.Errorf("invalid cli-clients.json: %w", err)
	}
	if state.Clients == nil {
		state.Clients = map[string]cliClientRecord{}
	}
	for id, rec := range state.Clients {
		if rec.CustomPath != "" && !filepath.IsAbs(rec.CustomPath) {
			return empty, fmt.Errorf("invalid cli-clients.json: relative custom_path for %q", id)
		}
	}
	if state.Version == 0 {
		state.Version = 1
	}
	return state, nil
}

func writeCLIClientsState(root string, state cliClientsState) error {
	if err := ensureHome(root); err != nil {
		return err
	}
	if state.Version == 0 {
		state.Version = 1
	}
	if state.Clients == nil {
		state.Clients = map[string]cliClientRecord{}
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writePrivate(cliStatePath(root), data)
}

func readCLIUpdateCache(root string) cliUpdateCache {
	empty := cliUpdateCache{Version: 1, Entries: map[string]cliUpdateCacheEntry{}}
	if root == "" {
		return empty
	}
	path := cliUpdateCachePath(root)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return empty
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var cache cliUpdateCache
	if err := json.Unmarshal(data, &cache); err != nil || cache.Entries == nil {
		return empty
	}
	if cache.Version == 0 {
		cache.Version = 1
	}
	return cache
}

func writeCLIUpdateCache(root string, cache cliUpdateCache) {
	if root == "" {
		return
	}
	if err := ensureHome(root); err != nil {
		return
	}
	cache.Version = 1
	if cache.Entries == nil {
		cache.Entries = map[string]cliUpdateCacheEntry{}
	}
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = writePrivate(cliUpdateCachePath(root), data)
}

// Semver parsing & comparison (major.minor.patch[-prerelease]), supporting
// optional "v"/"V" prefixes such as "opencode v2.3.0" or "rust-v0.172.0".
var semverPattern = regexp.MustCompile(`(?:^|[\s/:-])[vV]?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:$|[^0-9A-Za-z.-])`)

type parsedSemver struct {
	major, minor, patch int
	prerelease          string
	valid               bool
}

func parseSemver(text string) parsedSemver {
	m := semverPattern.FindStringSubmatch(text)
	if len(m) < 4 {
		return parsedSemver{}
	}
	maj, err1 := strconv.Atoi(m[1])
	minV, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return parsedSemver{}
	}
	return parsedSemver{major: maj, minor: minV, patch: pat, prerelease: m[4], valid: true}
}

func (v parsedSemver) String() string {
	if !v.valid {
		return ""
	}
	base := fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
	if v.prerelease != "" {
		return base + "-" + v.prerelease
	}
	return base
}

func compareSemver(a, b parsedSemver) int {
	if a.major != b.major {
		if a.major < b.major {
			return -1
		}
		return 1
	}
	if a.minor != b.minor {
		if a.minor < b.minor {
			return -1
		}
		return 1
	}
	if a.patch != b.patch {
		if a.patch < b.patch {
			return -1
		}
		return 1
	}
	if a.prerelease == b.prerelease {
		return 0
	}
	if a.prerelease == "" {
		return 1
	}
	if b.prerelease == "" {
		return -1
	}
	if a.prerelease < b.prerelease {
		return -1
	}
	return 1
}

func isNewerVersion(current, latest string) bool {
	c := parseSemver(current)
	l := parseSemver(latest)
	if !c.valid || !l.valid {
		return false
	}
	if c.prerelease == "" && l.prerelease != "" {
		return false
	}
	return compareSemver(c, l) < 0
}

// Lookup regular executable in an explicit env PATH (never relative directories).
func lookPathInEnv(name string, env []string) (string, error) {
	if strings.ContainsRune(name, filepath.Separator) {
		info, err := os.Stat(name)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return "", os.ErrNotExist
		}
		return filepath.Abs(name)
	}
	pathVal := environmentValue(env, "PATH")
	if pathVal == "" {
		return "", exec.ErrNotFound
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			continue
		}
		return filepath.Abs(candidate)
	}
	return "", exec.ErrNotFound
}

// Extract segment immediately after marker (e.g. "cellar" -> "<formula>").
// Compares path components case-insensitively without slicing by lowercased byte offsets.
func pathSegmentAfter(slashPath, marker string) string {
	want := strings.Trim(marker, "/")
	if want == "" {
		return ""
	}
	parts := strings.Split(slashPath, "/")
	for i := 0; i+1 < len(parts); i++ {
		if strings.EqualFold(parts[i], want) {
			seg := parts[i+1]
			if seg == "" || strings.ContainsAny(seg, " \t\r\n\x00") || strings.HasPrefix(seg, "-") {
				return ""
			}
			return seg
		}
	}
	return ""
}

// Automatically infer install source and package name from filesystem layout
// for ANY CLI (Homebrew Cellar/Caskroom, npm node_modules, standalone, system).
func inferInstallMeta(origPath, resolvedPath string) installMeta {
	slashOrig := filepath.ToSlash(origPath)
	slashRes := filepath.ToSlash(resolvedPath)
	lowerOrig := strings.ToLower(slashOrig)
	lowerRes := strings.ToLower(slashRes)

	// 1. Explicit Homebrew Cellar / Caskroom (must precede /node_modules/ because
	// Homebrew formulas like gemini-cli bundle node_modules inside Cellar/<formula>/libexec).
	for _, s := range []string{slashRes, slashOrig} {
		if formula := pathSegmentAfter(s, "/cellar/"); formula != "" {
			return installMeta{Source: cliSourceHomebrew, Detail: "Homebrew (" + formula + ")", BrewFormula: formula}
		}
		if cask := pathSegmentAfter(s, "/caskroom/"); cask != "" {
			return installMeta{Source: cliSourceHomebrew, Detail: "Homebrew cask (" + cask + ")", BrewCask: cask}
		}
	}

	// 2. npm global installs (must precede generic /homebrew/ because Homebrew
	// Node installs global npm packages into /opt/homebrew/lib/node_modules/).
	for _, candidate := range []string{lowerRes, lowerOrig} {
		if strings.Contains(candidate, "/node_modules/") || strings.Contains(candidate, "/.nvm/") || strings.Contains(candidate, "/.npm/") || strings.Contains(candidate, "/pnpm/") || strings.Contains(candidate, "/yarn/") || strings.Contains(candidate, "/.volta/") || strings.Contains(candidate, "/.bun/") {
			pkg := detectNPMPackageName(resolvedPath)
			detail := "npm"
			if pkg != "" {
				detail = "npm (" + pkg + ")"
			}
			return installMeta{Source: cliSourceNPM, Detail: detail, NPMPackage: pkg}
		}
	}

	// 3. Known vendor standalone install roots.
	for _, candidate := range []string{lowerRes, lowerOrig} {
		if strings.Contains(candidate, "/.codex/packages/standalone/") || strings.Contains(candidate, "/.local/share/claude/versions/") || strings.Contains(candidate, "/.opencode/bin/") || strings.Contains(candidate, "/.pi/") {
			return installMeta{Source: cliSourceStandalone, Detail: "Official standalone"}
		}
	}

	// 4. Generic Homebrew prefix fallback.
	for _, candidate := range []string{lowerRes, lowerOrig} {
		if strings.Contains(candidate, "/homebrew/") || strings.Contains(candidate, "/linuxbrew/") {
			return installMeta{Source: cliSourceHomebrew, Detail: "Homebrew"}
		}
	}

	return installMeta{Source: cliSourceSystem, Detail: "System PATH"}
}

// Keep classifyInstallSource helper for compatibility with tests.
func classifyInstallSource(origPath, resolvedPath string) (cliSource, string) {
	m := inferInstallMeta(origPath, resolvedPath)
	return m.Source, m.Detail
}

var validNPMPackagePattern = regexp.MustCompile(`^(@[a-z0-9._-]+/)?[a-z0-9._-]+$`)

func detectNPMPackageName(resolvedPath string) string {
	dir := filepath.Dir(resolvedPath)
	for i := 0; i < 8; i++ {
		pkgPath := filepath.Join(dir, "package.json")
		if info, statErr := os.Stat(pkgPath); statErr == nil && info.Mode().IsRegular() && info.Size() <= 256<<10 {
			if data, err := os.ReadFile(pkgPath); err == nil {
				var pkg struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(data, &pkg) == nil && validNPMPackagePattern.MatchString(pkg.Name) {
					return pkg.Name
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func fileSHA256(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Pin a Harbor-managed binary path through its immutable release directory
// (cli-bin/<id>/releases/<token>/<bin> or releases/<token>/bin/<bin>) while
// preserving the canonical executable basename and sibling package resources
// (such as codex-code-mode-host next to bin/codex).
func pinManagedBinaryPath(root, id, bin string) string {
	currentLink := filepath.Join(cliManagedDir(root, id), "current")
	if target, err := filepath.EvalSymlinks(currentLink); err == nil && target != "" {
		pinned := filepath.Join(target, bin)
		if resolved, rErr := filepath.EvalSymlinks(pinned); rErr == nil && resolved != "" {
			if rel, relErr := filepath.Rel(target, resolved); relErr == nil && rel != "" && !strings.HasPrefix(rel, "..") && filepath.Base(resolved) == bin {
				if info, statErr := os.Stat(resolved); statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
					return resolved
				}
			}
		}
		if info, statErr := os.Stat(pinned); statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return pinned
		}
	}
	return cliManagedBinaryPath(root, id, bin)
}

func hasHarborManagedOrCustomCLI(clientID string) bool {
	// Pure local disk check — never invoke discoverCLIAdapters / Herdr RPC on UI render paths!
	adapter, ok := findStaticOrGenericCLIAdapter(cliStatus{ID: clientID})
	if !ok {
		return false
	}
	root, err := bridgeHome()
	if err != nil || root == "" {
		return false
	}
	state, err := readCLIClientsState(root)
	if err != nil {
		return false
	}
	rec := state.Clients[adapter.id()]
	if strings.TrimSpace(rec.CustomPath) == "" && !rec.Managed {
		managedBin := pinManagedBinaryPath(root, adapter.id(), adapter.binaryName())
		if _, _, vErr := adapter.validateBinary(managedBin); vErr != nil {
			return false
		}
	}
	_, resolved, _, _, _, err := resolveCLIBinary(adapter, os.Environ())
	return err == nil && resolved != ""
}

type limitedBuffer struct {
	limit int
	data  []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	remaining := b.limit - len(b.data)
	if remaining > 0 {
		if len(p) <= remaining {
			b.data = append(b.data, p...)
		} else {
			b.data = append(b.data, p[:remaining]...)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return string(b.data) }

// Resolve a client's active binary:
// 1. Custom path override (fail closed if configured and invalid)
// 2. Harbor-managed binary (when managed=true, or fallback when not on PATH)
// 3. System PATH
func resolveCLIBinary(a cliClientAdapter, env []string) (origPath, resolvedPath string, meta installMeta, customPath string, managedExists bool, err error) {
	root, _ := bridgeHome()
	state, stateErr := readCLIClientsState(root)
	if stateErr != nil {
		return "", "", installMeta{Source: cliSourceNone}, "", false, fmt.Errorf("cannot read CLI client configuration: %w", stateErr)
	}
	rec := state.Clients[a.id()]
	customPath = strings.TrimSpace(rec.CustomPath)
	managedBin := ""
	if root != "" {
		managedBin = pinManagedBinaryPath(root, a.id(), a.binaryName())
		if info, statErr := os.Stat(managedBin); statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			managedExists = true
		}
	}

	// 1. Custom path override (fail closed).
	if customPath != "" {
		res, m, vErr := a.validateBinary(customPath)
		if vErr != nil {
			return customPath, "", installMeta{Source: cliSourceCustom, Detail: "Custom path"}, customPath, managedExists, fmt.Errorf("configured custom path %q is invalid: %w", customPath, vErr)
		}
		m.Source = cliSourceCustom
		m.Detail = "Custom path"
		return customPath, res, m, customPath, managedExists, nil
	}

	// 2. Explicitly selected Harbor-managed binary.
	if rec.Managed && managedBin != "" {
		res, _, vErr := a.validateBinary(managedBin)
		if vErr == nil {
			return managedBin, res, installMeta{Source: cliSourceManaged, Detail: "Harbor-managed"}, "", true, nil
		}
		return managedBin, "", installMeta{Source: cliSourceManaged, Detail: "Harbor-managed"}, "", false, fmt.Errorf("Harbor-managed %s binary is missing or invalid: %w", a.name(), vErr)
	}

	// 3. System PATH.
	if found, lookErr := lookPathInEnv(a.binaryName(), env); lookErr == nil {
		res, m, vErr := a.validateBinary(found)
		if vErr != nil {
			if managedExists {
				if mRes, _, mErr := a.validateBinary(managedBin); mErr == nil {
					return managedBin, mRes, installMeta{Source: cliSourceManaged, Detail: "Harbor-managed"}, "", true, nil
				}
			}
			return found, "", m, "", managedExists, vErr
		}
		return found, res, m, "", managedExists, nil
	}

	// 4. Fallback to Harbor-managed copy if present on disk.
	if managedExists {
		if mRes, _, mErr := a.validateBinary(managedBin); mErr == nil {
			return managedBin, mRes, installMeta{Source: cliSourceManaged, Detail: "Harbor-managed"}, "", true, nil
		}
	}

	return "", "", installMeta{Source: cliSourceNone}, "", managedExists, os.ErrNotExist
}

// Resolve a non-Codex ("neutral") client executable for launch using the
// session's captured environment while honoring Harbor custom/managed overrides.
func resolveNeutralCLIBinary(clientID, program string, env []string) (string, error) {
	// Claude Code also ships an official npm entry point. Use the CLI manager
	// for its PATH executable as well as custom and managed installations.
	if clientID == claudeClient && program == claudeClient {
		adapter, _ := findCLIAdapter(claudeClient)
		_, binary, _, _, _, err := resolveCLIBinary(adapter, env)
		if err != nil {
			return "", fmt.Errorf("Claude Code executable unavailable: %w", err)
		}
		return binary, nil
	}
	if adapter, ok := findCLIAdapter(clientID); ok {
		root, _ := bridgeHome()
		state, stateErr := readCLIClientsState(root)
		if stateErr != nil {
			return "", fmt.Errorf("cannot read CLI client configuration: %w", stateErr)
		}
		rec := state.Clients[adapter.id()]
		if strings.TrimSpace(rec.CustomPath) != "" || rec.Managed {
			_, resolved, _, _, _, err := resolveCLIBinary(adapter, env)
			if err != nil {
				return "", err
			}
			return resolved, nil
		}
	}
	resolved, err := lookPathInEnv(program, env)
	if err != nil {
		resolved, err = exec.LookPath(program)
	}
	if err != nil {
		return "", fmt.Errorf("client %q was not found on PATH", program)
	}
	if !nativeExecutable(resolved) {
		return "", errors.New("replacement discovery requires a native executable on PATH; install the supported client native binary explicitly")
	}
	return resolved, nil
}

func probeCLIClient(ctx context.Context, id string, env []string) (cliStatus, error) {
	adapter, ok := findOrCreateCLIAdapter(id)
	if !ok {
		return cliStatus{}, fmt.Errorf("invalid CLI client %q (known: %s)", id, strings.Join(cliClientIDs(), ", "))
	}
	return probeCLIAdapter(ctx, adapter, env, true), nil
}

func probeAllCLIClients(ctx context.Context, env []string) []cliStatus {
	adapters := discoverCLIAdapters()
	out := make([]cliStatus, len(adapters))
	var wg sync.WaitGroup
	for i, a := range adapters {
		wg.Add(1)
		go func(idx int, adapter cliClientAdapter) {
			defer wg.Done()
			out[idx] = probeCLIAdapter(ctx, adapter, env, true)
		}(i, a)
	}
	wg.Wait()
	return out
}

func probeCLIAdapter(ctx context.Context, a cliClientAdapter, env []string, includeCache bool) cliStatus {
	st := cliStatus{
		ID:               a.id(),
		Name:             a.name(),
		BinaryName:       a.binaryName(),
		Source:           cliSourceNone,
		Compatibility:    cliCompatMissing,
		CanManageInstall: a.canManageInstall(),
		LaunchEnvNotes:   a.launchEnvNotes(),
	}
	origPath, resolvedPath, meta, customPath, managedExists, err := resolveCLIBinary(a, env)
	st.CustomPath = customPath
	st.ManagedInstalled = managedExists
	st.Path = origPath
	st.ResolvedPath = resolvedPath
	st.Source = meta.Source
	st.SourceDetail = meta.Detail
	st.NPMPackage = meta.NPMPackage
	st.BrewFormula = meta.BrewFormula
	st.BrewCask = meta.BrewCask

	if err != nil {
		if errors.Is(err, os.ErrNotExist) && origPath == "" {
			st.Compatibility = cliCompatMissing
			_, display, _ := a.updateCommand(installMeta{Source: cliSourceNone}, "")
			st.UpdateCommand = display
		} else {
			st.Compatibility = cliCompatUnsupported
			st.Error = err.Error()
			_, display, _ := a.updateCommand(meta, "")
			st.UpdateCommand = display
		}
	} else {
		st.Installed = true
		st.SHA256 = fileSHA256(resolvedPath)
		raw, semver, vErr := a.detectVersion(ctx, resolvedPath, env)
		st.RawVersion = raw
		st.Version = semver
		if vErr != nil {
			st.Compatibility = cliCompatUnsupported
			st.Error = vErr.Error()
		} else {
			compat, caps, warn := a.checkCapabilities(ctx, resolvedPath, semver, meta, env)
			st.Compatibility = compat
			st.Capabilities = caps
			st.Warning = warn
		}
		_, display, _ := a.updateCommand(meta, semver)
		st.UpdateCommand = display
	}

	if includeCache {
		if root, rootErr := bridgeHome(); rootErr == nil {
			cache := readCLIUpdateCache(root)
			if entry, ok := cache.Entries[a.id()]; ok && !entry.CheckedAt.IsZero() {
				ts := entry.CheckedAt
				st.CheckedAt = &ts
				st.LatestVersion = entry.LatestVersion
				st.CheckError = entry.Error
				if st.Installed && entry.LatestVersion != "" {
					st.UpdateAvailable = isNewerVersion(st.Version, entry.LatestVersion)
				}
			}
		}
	}
	return st
}

// Check remote latest version for one or all clients. When force=false, uses 6h cache.
func checkCLIUpdates(ctx context.Context, clientID string, env []string, force bool) ([]cliStatus, error) {
	var targets []cliClientAdapter
	if clientID != "" {
		a, ok := findOrCreateCLIAdapter(clientID)
		if !ok {
			return nil, fmt.Errorf("invalid CLI client %q (known: %s)", clientID, strings.Join(cliClientIDs(), ", "))
		}
		targets = []cliClientAdapter{a}
	} else {
		targets = discoverCLIAdapters()
	}

	root, _ := bridgeHome()
	cache := readCLIUpdateCache(root)
	var mu sync.Mutex
	results := make([]cliStatus, len(targets))

	var wg sync.WaitGroup
	for i, a := range targets {
		wg.Add(1)
		go func(idx int, adapter cliClientAdapter) {
			defer wg.Done()
			st := probeCLIAdapter(ctx, adapter, env, false)
			var entry cliUpdateCacheEntry
			var hasCached bool
			mu.Lock()
			entry, hasCached = cache.Entries[adapter.id()]
			mu.Unlock()
			prevLatest := entry.LatestVersion

			fresh := hasCached && !force && time.Since(entry.CheckedAt) < cliUpdateCacheTTL && entry.Error == ""
			if !fresh {
				checkCtx, cancel := context.WithTimeout(ctx, cliHTTPTimeout)
				latest, err := adapter.fetchLatest(checkCtx, st.NPMPackage)
				cancel()
				now := time.Now().UTC()
				entry = cliUpdateCacheEntry{CheckedAt: now}
				if err != nil {
					if errors.Is(err, errCLINoUpstreamSource) {
						// No configured or inferred upstream source (e.g. unknown custom binary): leave empty without alarming error.
						entry.Error = ""
					} else {
						entry.Error = err.Error()
						if hasCached && prevLatest != "" {
							entry.LatestVersion = prevLatest
						}
					}
				} else {
					entry.LatestVersion = latest
				}
				mu.Lock()
				cache.Entries[adapter.id()] = entry
				mu.Unlock()
			}

			ts := entry.CheckedAt
			st.CheckedAt = &ts
			st.LatestVersion = entry.LatestVersion
			st.CheckError = entry.Error
			if st.Installed && st.LatestVersion != "" {
				st.UpdateAvailable = isNewerVersion(st.Version, st.LatestVersion)
			}
			results[idx] = st
		}(i, a)
	}
	wg.Wait()

	// Merge newly checked entries under an interprocess lock so concurrent single-client
	// checks never overwrite each other's fresh cache entries.
	if root != "" && ensureHome(root) == nil {
		_ = withCLIFileLock(filepath.Join(root, "cli-update-cache.lock"), func() error {
			disk := readCLIUpdateCache(root)
			for _, a := range targets {
				if entry, ok := cache.Entries[a.id()]; ok {
					disk.Entries[a.id()] = entry
				}
			}
			writeCLIUpdateCache(root, disk)
			return nil
		})
	}
	return results, nil
}

var errCLINoUpstreamSource = errors.New("no upstream release source configured")

// Fast local summary for Settings row without network calls.
func cliClientsSummaryText(statuses []cliStatus) string {
	if len(statuses) == 0 {
		return "Inspect & update CLIs"
	}
	installed := 0
	updates := 0
	codexLabel := ""
	for _, s := range statuses {
		if s.Installed {
			installed++
		}
		if s.UpdateAvailable {
			updates++
		}
		if s.ID == "codex" {
			if s.Installed && s.Version != "" {
				codexLabel = "Codex " + s.Version
			} else if s.Installed {
				codexLabel = "Codex installed"
			} else {
				codexLabel = "Codex missing"
			}
		}
	}
	parts := []string{}
	if codexLabel != "" {
		parts = append(parts, codexLabel)
	}
	if updates > 0 {
		if updates == 1 {
			parts = append(parts, "1 update")
		} else {
			parts = append(parts, fmt.Sprintf("%d updates", updates))
		}
	} else {
		parts = append(parts, fmt.Sprintf("%d/%d installed", installed, len(statuses)))
	}
	return strings.Join(parts, " · ")
}

// Build an explicit update/install confirmation plan from already-probed status metadata.
// Never performs synchronous Herdr RPCs so it is safe to call during TUI rendering.
func buildCLIUpdatePlan(st cliStatus, preferManaged bool) (cliUpdatePlan, error) {
	return buildCLIUpdatePlanWithSource(st, preferManaged, cliInstallSourceOfficial)
}

func cliMirrorNPMPackage(st cliStatus, adapter cliClientAdapter) string {
	if adapter.id() == "codex" {
		return "@openai/codex"
	}
	if g, ok := adapter.(genericCLIAdapter); ok && g.spec.NPMPackage != "" {
		return g.spec.NPMPackage
	}
	if st.NPMPackage != "" && validNPMPackagePattern.MatchString(st.NPMPackage) {
		return st.NPMPackage
	}
	return ""
}

func buildCLIUpdatePlanWithSource(st cliStatus, preferManaged bool, rawInstallSource string) (cliUpdatePlan, error) {
	installSource, err := normalizeCLIInstallSource(rawInstallSource)
	if err != nil {
		return cliUpdatePlan{}, err
	}
	if st.Error != "" && st.Compatibility == cliCompatUnsupported && st.Source != cliSourceCustom {
		return cliUpdatePlan{}, fmt.Errorf("cannot update %s while configuration or installation is invalid: %s", st.Name, st.Error)
	}
	adapter, ok := findStaticOrGenericCLIAdapter(st)
	if !ok {
		return cliUpdatePlan{}, fmt.Errorf("invalid CLI client %q", st.ID)
	}
	meta := installMeta{
		Source:      st.Source,
		Detail:      st.SourceDetail,
		NPMPackage:  st.NPMPackage,
		BrewFormula: st.BrewFormula,
		BrewCask:    st.BrewCask,
	}
	plan := cliUpdatePlan{
		ClientID:           st.ID,
		ClientName:         st.Name,
		CurrentVersion:     st.Version,
		TargetVersion:      st.LatestVersion,
		Source:             st.Source,
		InstallSource:      installSource,
		ExpectedCustomPath: st.CustomPath,
	}
	if plan.TargetVersion == "" {
		plan.TargetVersion = "latest"
	}
	mirrorPkg := cliMirrorNPMPackage(st, adapter)
	plan.CanToggleSource = mirrorPkg != ""

	if installSource == cliInstallSourceCNMirror && mirrorPkg != "" {
		reg := cnNPMRegistry()
		plan.Method = "command"
		plan.Command = []string{"npm", "install", "--global", mirrorPkg + "@latest"}
		plan.Env = []string{"npm_config_registry=" + reg}
		plan.DisplayCommand = fmt.Sprintf("npm_config_registry=%s npm install --global %s@latest", reg, mirrorPkg)
		plan.CanSwitchToManaged = adapter.canManageInstall()
		plan.Note = fmt.Sprintf("Installs %s via China npm mirror (%s). Requires npm on PATH and switches Harbor to the installed package. Running sessions keep their current binary.", mirrorPkg, reg)
		if st.Source == cliSourceCustom {
			plan.Warning = "Installing via China mirror will clear the active custom path setting for " + st.Name + "."
		} else if st.Source == cliSourceManaged {
			plan.Warning = "Installing via China mirror will switch " + st.Name + " from Harbor-managed to the global npm installation."
		}
		return plan, nil
	}

	argv, display, note := adapter.updateCommand(meta, st.Version)
	canSystem := len(argv) > 0 && st.Source != cliSourceCustom && st.Source != cliSourceManaged
	canManaged := adapter.canManageInstall()

	useManaged := preferManaged
	if !useManaged {
		if st.Source == cliSourceManaged || !st.Installed || st.Source == cliSourceCustom {
			if canManaged {
				useManaged = true
			}
		} else if !canSystem && canManaged {
			useManaged = true
		}
	}

	if useManaged && canManaged {
		plan.Method = "managed"
		plan.DisplayCommand = fmt.Sprintf("Download verified %s package (%s/%s) into Harbor state", st.Name, runtime.GOOS, runtime.GOARCH)
		plan.CanSwitchToSystem = canSystem && st.Installed
		plan.Note = "Installs a Harbor-managed copy without touching global Homebrew/npm binaries. Running sessions keep their current binary."
		if st.Source == cliSourceCustom {
			plan.Warning = "Installing a Harbor-managed copy will replace the active custom path setting for " + st.Name + "."
		}
		return plan, nil
	}

	if len(argv) > 0 {
		plan.Method = "command"
		plan.Command = argv
		plan.DisplayCommand = display
		plan.CanSwitchToManaged = canManaged
		plan.Note = note
		if plan.Note == "" {
			plan.Note = "Updates your system installation. Running sessions keep their current binary."
		}
		if st.ID == "opencode" && parseSemver(st.Version).valid && parseSemver(st.Version).major < 2 {
			plan.Warning = "OpenCode V1→V2 shares config paths; back up your V1 config before upgrading."
		}
		return plan, nil
	}

	return cliUpdatePlan{}, fmt.Errorf("automatic update is unavailable for %s (%s); update manually or set a custom executable path", st.Name, st.Source)
}

// --- Shared HTTP & version helpers ---

func cliHTTPGet(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agent-harbor/"+version)
	req.Header.Set("Accept", "application/json, text/plain;q=0.9, */*;q=0.8")
	client := &http.Client{Timeout: cliHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response from %s exceeded %d bytes", rawURL, maxBytes)
	}
	return data, nil
}

func fetchNPMRegistryLatest(ctx context.Context, pkg string) (string, error) {
	if pkg == "" {
		return "", errCLINoUpstreamSource
	}
	base := strings.TrimRight(os.Getenv("AGENT_HARBOR_NPM_REGISTRY_BASE"), "/")
	if base == "" {
		base = "https://registry.npmjs.org"
	}
	escaped := strings.ReplaceAll(pkg, "/", "%2f")
	data, err := cliHTTPGet(ctx, base+"/"+escaped+"/latest", cliMaxMetadataSize)
	if err != nil {
		return "", err
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", err
	}
	v := parseSemver(payload.Version)
	if !v.valid {
		return "", fmt.Errorf("invalid version %q from npm registry", payload.Version)
	}
	return v.String(), nil
}

func runCLIVersionCmd(ctx context.Context, binary string, env []string, args ...string) (string, error) {
	vCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(vCtx, binary, args...)
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	out := &limitedBuffer{limit: 64 << 10}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	text := strings.TrimSpace(out.String())
	if err != nil {
		return text, err
	}
	return text, nil
}

// --- Capability cache for Codex help probes ---

type codexCapCacheKey struct {
	path  string
	size  int64
	mtime int64
}

var (
	codexCapCacheMu sync.Mutex
	codexCapCache   = map[codexCapCacheKey]cliCapabilities{}
)

func probeCodexCapabilities(ctx context.Context, binary string, env []string) cliCapabilities {
	var key codexCapCacheKey
	if info, err := os.Stat(binary); err == nil {
		key = codexCapCacheKey{path: binary, size: info.Size(), mtime: info.ModTime().UnixNano()}
		codexCapCacheMu.Lock()
		if cached, ok := codexCapCache[key]; ok {
			codexCapCacheMu.Unlock()
			return cached
		}
		codexCapCacheMu.Unlock()
	}

	var caps cliCapabilities
	if helpOut, err := runCLIVersionCmd(ctx, binary, env, "--help"); err == nil {
		caps.RemoteSocket = strings.Contains(helpOut, "--remote")
		caps.NoDaemon = strings.Contains(helpOut, "--no-daemon")
	}
	if appOut, err := runCLIVersionCmd(ctx, binary, env, "app-server", "--help"); err == nil {
		caps.AppServer = strings.Contains(appOut, "--listen")
	}
	if key.path != "" {
		codexCapCacheMu.Lock()
		codexCapCache[key] = caps
		codexCapCacheMu.Unlock()
	}
	return caps
}

// =========================================================================
// 1. Generic Zero-Maintenance CLI Adapter (covers Claude, Pi, Gemini,
//    OpenCode, Herdr-discovered clients like Agy, and user-added CLIs)
// =========================================================================

type genericCLIAdapter struct {
	spec cliClientSpec
}

func (g genericCLIAdapter) id() string             { return g.spec.ID }
func (g genericCLIAdapter) name() string           { return g.spec.Name }
func (g genericCLIAdapter) binaryName() string     { return g.spec.Binary }
func (g genericCLIAdapter) canManageInstall() bool { return false }
func (g genericCLIAdapter) launchEnvNotes() string { return g.spec.LaunchEnvNotes }

func (g genericCLIAdapter) validateBinary(path string) (string, installMeta, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", installMeta{Source: cliSourceNone}, err
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", installMeta{Source: cliSourceNone}, errors.New("path is not a regular executable file")
	}
	absPath, absErr := filepath.Abs(path)
	if absErr != nil {
		absPath = resolved
	}
	return absPath, inferInstallMeta(path, resolved), nil
}

func (g genericCLIAdapter) detectVersion(ctx context.Context, binary string, env []string) (string, string, error) {
	out, err := runCLIVersionCmd(ctx, binary, env, "--version")
	if err != nil {
		return out, "", fmt.Errorf("%s --version failed: %w", g.spec.Binary, err)
	}
	sv := parseSemver(out)
	if !sv.valid {
		return out, "", fmt.Errorf("unrecognized %s version output: %q", g.spec.Name, out)
	}
	return out, sv.String(), nil
}

func (g genericCLIAdapter) checkCapabilities(_ context.Context, _, semver string, meta installMeta, _ []string) (cliCompatibility, *cliCapabilities, string) {
	if g.spec.DeprecatedNPM != "" && (meta.NPMPackage == g.spec.DeprecatedNPM || strings.Contains(meta.Detail, g.spec.DeprecatedNPM)) {
		return cliCompatLimited, nil, fmt.Sprintf("Installed from deprecated %s; switch to %s.", g.spec.DeprecatedNPM, g.spec.NPMPackage)
	}
	if g.spec.WarnMajorBelow > 0 {
		if sv := parseSemver(semver); sv.valid && sv.major < g.spec.WarnMajorBelow {
			return cliCompatLimited, nil, fmt.Sprintf("%s V%d detected; upgrading to V%d shares config paths — back up config first.", g.spec.Name, sv.major, g.spec.WarnMajorBelow)
		}
	}
	return cliCompatCompatible, nil, ""
}

func (g genericCLIAdapter) fetchLatest(ctx context.Context, inferredNPMPkg string) (string, error) {
	latestURL := g.spec.LatestURL
	// Allow test overrides for known upstream endpoints.
	if g.spec.ID == "claude" {
		if base := strings.TrimRight(os.Getenv("AGENT_HARBOR_CLAUDE_CDN_BASE"), "/"); base != "" {
			latestURL = base + "/latest"
		}
	} else if g.spec.ID == "pi" {
		if base := strings.TrimRight(os.Getenv("AGENT_HARBOR_PI_RELEASE_BASE"), "/"); base != "" {
			latestURL = base + "/releases/latest"
		}
	}
	if latestURL != "" {
		if data, err := cliHTTPGet(ctx, latestURL, cliMaxMetadataSize); err == nil {
			if v := extractReleaseVersion(data); v != "" {
				return v, nil
			}
		}
	}
	pkg := g.spec.NPMPackage
	if pkg == "" {
		pkg = inferredNPMPkg
	}
	if pkg != "" {
		return fetchNPMRegistryLatest(ctx, pkg)
	}
	return "", errCLINoUpstreamSource
}

func (g genericCLIAdapter) updateCommand(meta installMeta, semver string) ([]string, string, string) {
	// 1. Auto-inferred Homebrew formula or cask (works for any CLI!).
	if meta.Source == cliSourceHomebrew {
		if meta.BrewCask != "" {
			argv := []string{"brew", "upgrade", "--cask", meta.BrewCask}
			return argv, strings.Join(argv, " "), fmt.Sprintf("Updates %s via Homebrew cask.", g.spec.Name)
		}
		if meta.BrewFormula != "" {
			argv := []string{"brew", "upgrade", meta.BrewFormula}
			return argv, strings.Join(argv, " "), fmt.Sprintf("Updates %s via Homebrew.", g.spec.Name)
		}
		if g.spec.BrewCask != "" {
			argv := []string{"brew", "upgrade", "--cask", g.spec.BrewCask}
			return argv, strings.Join(argv, " "), fmt.Sprintf("Updates %s via Homebrew cask.", g.spec.Name)
		}
		if g.spec.BrewFormula != "" {
			argv := []string{"brew", "upgrade", g.spec.BrewFormula}
			return argv, strings.Join(argv, " "), fmt.Sprintf("Updates %s via Homebrew.", g.spec.Name)
		}
	}

	// 2. Auto-inferred npm package (works for any npm CLI!).
	if meta.Source == cliSourceNPM {
		pkg := g.spec.NPMPackage
		if pkg == "" || (g.spec.DeprecatedNPM != "" && meta.NPMPackage != g.spec.DeprecatedNPM && meta.NPMPackage != "") {
			pkg = meta.NPMPackage
		}
		if pkg == "" {
			pkg = meta.NPMPackage
		}
		if pkg != "" && validNPMPackagePattern.MatchString(pkg) {
			argv := []string{"npm", "install", "-g", "--", pkg + "@latest"}
			return argv, "npm install -g " + pkg + "@latest", fmt.Sprintf("Updates global %s via npm.", pkg)
		}
	}

	// 3. Client's own built-in updater (for standalone / system installs).
	if (meta.Source == cliSourceStandalone || meta.Source == cliSourceSystem) && len(g.spec.SelfUpdateCmd) > 0 {
		if g.spec.WarnMajorBelow > 0 {
			if sv := parseSemver(semver); sv.valid && sv.major < g.spec.WarnMajorBelow && g.spec.NPMPackage != "" {
				argv := []string{"npm", "install", "-g", g.spec.NPMPackage + "@latest"}
				return argv, strings.Join(argv, " "), fmt.Sprintf("Upgrades %s to V%d via npm. Back up V%d config first.", g.spec.Name, g.spec.WarnMajorBelow, sv.major)
			}
		}
		argv := append([]string(nil), g.spec.SelfUpdateCmd...)
		return argv, strings.Join(argv, " "), fmt.Sprintf("Runs %s's built-in updater.", g.spec.Name)
	}

	// 4. Not installed yet: suggest npm install if known.
	if meta.Source == cliSourceNone && g.spec.NPMPackage != "" {
		argv := []string{"npm", "install", "-g", g.spec.NPMPackage + "@latest"}
		return argv, strings.Join(argv, " "), fmt.Sprintf("Installs %s globally via npm.", g.spec.NPMPackage)
	}

	return nil, "", ""
}

func (g genericCLIAdapter) downloadPackage(_ context.Context, _, _ string, _ cliProgressFunc) (cliPackageArtifact, error) {
	return cliPackageArtifact{}, fmt.Errorf("Harbor-managed binary download is only used for Codex; update %s via its own updater or package manager", g.spec.Name)
}

func extractReleaseVersion(data []byte) string {
	var obj struct {
		Version string `json:"version"`
		TagName string `json:"tag_name"`
		Release string `json:"release"`
	}
	if json.Unmarshal(data, &obj) == nil {
		for _, cand := range []string{obj.Version, obj.TagName, obj.Release} {
			if sv := parseSemver(cand); sv.valid {
				return sv.String()
			}
		}
	}
	if sv := parseSemver(string(data)); sv.valid {
		return sv.String()
	}
	return ""
}

// =========================================================================
// 2. Codex Special Adapter (Harbor's deep-integration client:
//    native/npm payload resolution, App Server capability probe,
//    and cross-platform verified package download/import for SSH)
// =========================================================================

type codexCLIAdapter struct{}

func (codexCLIAdapter) id() string             { return "codex" }
func (codexCLIAdapter) name() string           { return "Codex" }
func (codexCLIAdapter) binaryName() string     { return "codex" }
func (codexCLIAdapter) canManageInstall() bool { return true }
func (codexCLIAdapter) launchEnvNotes() string {
	return "Harbor launches Codex with check_for_update_on_startup=false."
}

func (codexCLIAdapter) validateBinary(path string) (string, installMeta, error) {
	resolved, err := resolveNativeCodex(path)
	if err != nil {
		evalTarget, _ := filepath.EvalSymlinks(path)
		if evalTarget == "" {
			evalTarget = path
		}
		return "", inferInstallMeta(path, evalTarget), err
	}
	evalOrig, _ := filepath.EvalSymlinks(path)
	classifyTarget := resolved
	if evalOrig != "" {
		classifyTarget = evalOrig
	}
	meta := inferInstallMeta(path, classifyTarget)
	if evalOrig != "" && strings.HasSuffix(evalOrig, "codex.js") {
		meta.Source = cliSourceNPM
		meta.Detail = "npm (@openai/codex)"
		meta.NPMPackage = "@openai/codex"
	}
	return resolved, meta, nil
}

func (codexCLIAdapter) detectVersion(ctx context.Context, binary string, env []string) (string, string, error) {
	v := codexVersionForBinary(ctx, binary, env)
	if v == "unknown" {
		return "", "", errors.New("codex --version did not return a recognized codex-cli version")
	}
	sv := parseSemver(v)
	if !sv.valid {
		return v, strings.TrimPrefix(v, "codex-cli "), nil
	}
	return v, sv.String(), nil
}

func (codexCLIAdapter) checkCapabilities(ctx context.Context, binary, _ string, _ installMeta, env []string) (cliCompatibility, *cliCapabilities, string) {
	caps := probeCodexCapabilities(ctx, binary, env)
	if !caps.AppServer || !caps.RemoteSocket {
		missing := []string{}
		if !caps.AppServer {
			missing = append(missing, "app-server --listen")
		}
		if !caps.RemoteSocket {
			missing = append(missing, "--remote")
		}
		return cliCompatLimited, &caps, fmt.Sprintf("Missing %s; live account switching and remote App Server features are unavailable.", strings.Join(missing, ", "))
	}
	if !caps.NoDaemon {
		return cliCompatLimited, &caps, "Missing --no-daemon fallback flag."
	}
	return cliCompatCompatible, &caps, ""
}

func (codexCLIAdapter) fetchLatest(ctx context.Context, _ string) (string, error) {
	base := strings.TrimRight(os.Getenv("AGENT_HARBOR_CODEX_RELEASE_BASE"), "/")
	if base == "" {
		base = "https://releases.openai.com/codex"
	}
	if data, err := cliHTTPGet(ctx, base+"/channels/latest", cliMaxMetadataSize); err == nil {
		if v := extractReleaseVersion(data); v != "" {
			return v, nil
		}
	}
	if os.Getenv("AGENT_HARBOR_CODEX_RELEASE_BASE") == "" {
		if data, err := cliHTTPGet(ctx, "https://api.github.com/repos/openai/codex/releases/latest", cliMaxMetadataSize); err == nil {
			if v := extractReleaseVersion(data); v != "" {
				return v, nil
			}
		}
	}
	return fetchNPMRegistryLatest(ctx, "@openai/codex")
}

func (codexCLIAdapter) updateCommand(meta installMeta, _ string) ([]string, string, string) {
	switch meta.Source {
	case cliSourceHomebrew:
		if meta.BrewFormula != "" {
			argv := []string{"brew", "upgrade", meta.BrewFormula}
			return argv, strings.Join(argv, " "), "Updates Codex via Homebrew. Running sessions keep their current binary."
		}
		cask := meta.BrewCask
		if cask == "" {
			cask = "codex"
		}
		argv := []string{"brew", "upgrade", "--cask", cask}
		return argv, strings.Join(argv, " "), "Updates Codex via Homebrew cask. Running sessions keep their current binary."
	case cliSourceNPM:
		return []string{"npm", "install", "-g", "@openai/codex@latest"}, "npm install -g @openai/codex@latest", "Updates global @openai/codex via npm. Running sessions keep their current binary."
	case cliSourceStandalone:
		return []string{"codex", "update"}, "codex update", "Runs Codex's built-in updater. Running sessions keep their current binary."
	default:
		return nil, "", ""
	}
}

func (codexCLIAdapter) downloadPackage(ctx context.Context, targetOS, targetArch string, onProgress cliProgressFunc) (cliPackageArtifact, error) {
	return downloadCodexPackage(ctx, targetOS, targetArch, onProgress)
}
