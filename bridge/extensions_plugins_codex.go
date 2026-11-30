package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

const codexPartialCatalogAuthNotice = "Official remote catalog requires Codex sign-in; showing local/Git marketplaces"

func isBundledSourceType(sourceType string) bool {
	switch strings.ToLower(strings.TrimSpace(sourceType)) {
	case "bundled", "builtin", "built-in":
		return true
	default:
		return false
	}
}

// ReadOnly reports whether a marketplace is built-in/bundled and cannot be
// upgraded or removed as a custom marketplace source.
func (m pluginMarketplaceItem) ReadOnly() bool {
	return m.BuiltIn || isBundledSourceType(m.SourceType)
}

// Upgradeable reports whether a marketplace is a custom Git source that
// supports `codex plugin marketplace upgrade`.
func (m pluginMarketplaceItem) Upgradeable() bool {
	return !m.ReadOnly() && strings.EqualFold(strings.TrimSpace(m.SourceType), "git")
}

func isCodexSourceDiscriminator(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "local", "git", "bundled", "remote", "url", "marketplace":
		return true
	default:
		return false
	}
}

// parseCodexPolymorphicSource parses Codex 0.172+ polymorphic source fields
// that may be encoded either as a plain string or as a structured object such
// as {"sourceType":"git"|"local"|"bundled","source":"..."},
// {"source":"local","path":"/abs/path"}, or {"type":"...","url":"..."}.
func parseCodexPolymorphicSource(raw json.RawMessage) (sourceType, source string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", ""
	}
	switch trimmed[0] {
	case '"':
		var s string
		if json.Unmarshal(trimmed, &s) != nil {
			return "", ""
		}
		s = strings.TrimSpace(s)
		return inferCodexSourceType(s), s
	case '{':
		var obj struct {
			SourceType      string `json:"sourceType"`
			SourceTypeSnake string `json:"source_type"`
			Type            string `json:"type"`
			Kind            string `json:"kind"`
			Source          string `json:"source"`
			URL             string `json:"url"`
			Path            string `json:"path"`
			Root            string `json:"root"`
			Repo            string `json:"repo"`
		}
		if json.Unmarshal(trimmed, &obj) != nil {
			return "", ""
		}
		st := normalizeCodexSourceType(pluginFirstNonEmpty(obj.SourceType, obj.SourceTypeSnake, obj.Type, obj.Kind))
		altLoc := pluginFirstNonEmpty(obj.Path, obj.URL, obj.Root, obj.Repo)
		var loc string
		if st == "" && isCodexSourceDiscriminator(obj.Source) && altLoc != "" {
			st = normalizeCodexSourceType(obj.Source)
			loc = altLoc
		} else {
			loc = pluginFirstNonEmpty(obj.Source, obj.URL, obj.Path, obj.Root, obj.Repo)
		}
		if st == "" && loc != "" {
			st = inferCodexSourceType(loc)
		}
		return st, loc
	default:
		return "", ""
	}
}

func normalizeCodexSourceType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "bundled", "builtin", "built-in":
		return "bundled"
	case "git", "github", "remote-git":
		return "git"
	case "local", "path", "directory", "dir", "file":
		return "local"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func inferCodexSourceType(location string) string {
	s := strings.TrimSpace(location)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if isBundledSourceType(lower) {
		return "bundled"
	}
	if strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "ssh://") ||
		strings.HasPrefix(lower, "git://") ||
		strings.HasPrefix(s, "git@") ||
		strings.HasSuffix(lower, ".git") {
		return "git"
	}
	if strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, "./") ||
		strings.HasPrefix(s, "../") ||
		strings.HasPrefix(s, "~") {
		return "local"
	}
	return ""
}

type rawCodexPluginItem struct {
	PluginID          string          `json:"pluginId"`
	PluginIDSnake     string          `json:"plugin_id"`
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	MarketplaceName   string          `json:"marketplaceName"`
	MarketplaceSnake  string          `json:"marketplace_name"`
	Marketplace       string          `json:"marketplace"`
	Description       string          `json:"description"`
	Version           string          `json:"version"`
	Path              string          `json:"path"`
	InstallPath       string          `json:"installPath"`
	InstallPathSnake  string          `json:"install_path"`
	Root              string          `json:"root"`
	SourceType        string          `json:"sourceType"`
	SourceTypeSnake   string          `json:"source_type"`
	Source            json.RawMessage `json:"source"`
	MarketplaceSource json.RawMessage `json:"marketplaceSource"`
	MarketplaceSrcSnk json.RawMessage `json:"marketplace_source"`
	Enabled           *bool           `json:"enabled"`
	Installed         *bool           `json:"installed"`
	Scope             string          `json:"scope"`
}

type rawCodexMarketplaceItem struct {
	Name              string            `json:"name"`
	MarketplaceName   string            `json:"marketplaceName"`
	MarketplaceSnake  string            `json:"marketplace_name"`
	ID                string            `json:"id"`
	SourceType        string            `json:"sourceType"`
	SourceTypeSnake   string            `json:"source_type"`
	Source            json.RawMessage   `json:"source"`
	MarketplaceSource json.RawMessage   `json:"marketplaceSource"`
	MarketplaceSrcSnk json.RawMessage   `json:"marketplace_source"`
	Root              string            `json:"root"`
	Path              string            `json:"path"`
	URL               string            `json:"url"`
	BuiltIn           *bool             `json:"builtIn"`
	BuiltInSnake      *bool             `json:"built_in"`
	ReadOnly          *bool             `json:"readOnly"`
	PluginCount       int               `json:"pluginCount"`
	PluginCountSnake  int               `json:"plugin_count"`
	Plugins           []json.RawMessage `json:"plugins"`
}

func isSafeCodexCacheSegment(seg string) bool {
	s := strings.TrimSpace(seg)
	if s == "" || s == "." || s == ".." {
		return false
	}
	return !strings.ContainsAny(s, `/\`)
}

func codexPluginDirHasManifest(dir string) bool {
	for _, rel := range []string{
		filepath.Join(".codex-plugin", "plugin.json"),
		"plugin.json",
	} {
		if info, err := os.Stat(filepath.Join(dir, rel)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// compareCodexVersionNames compares two version directory names (e.g. "0.9.0"
// vs "0.10.0") so numeric dot/hyphen segments sort numerically rather than
// lexicographically.
func compareCodexVersionNames(a, b string) int {
	pa := strings.FieldsFunc(strings.TrimPrefix(strings.TrimSpace(a), "v"), func(r rune) bool {
		return r == '.' || r == '-' || r == '+'
	})
	pb := strings.FieldsFunc(strings.TrimPrefix(strings.TrimSpace(b), "v"), func(r rune) bool {
		return r == '.' || r == '-' || r == '+'
	})
	n := len(pa)
	if len(pb) < n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		na, errA := strconv.Atoi(pa[i])
		nb, errB := strconv.Atoi(pb[i])
		if errA == nil && errB == nil {
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			continue
		}
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	if len(pa) != len(pb) {
		if len(pa) < len(pb) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// probeCodexCachedPluginDir looks for cached Codex plugin files under
// $CODEX_HOME/plugins/cache/<marketplace>/<pluginName>, returning either the
// direct directory (if it contains a manifest) or the single/latest version
// subdirectory containing .codex-plugin/plugin.json or plugin.json.
func probeCodexCachedPluginDir(codexHome, marketplace, pluginName string) string {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" || !isSafeCodexCacheSegment(marketplace) || !isSafeCodexCacheSegment(pluginName) {
		return ""
	}
	base := filepath.Join(filepath.Clean(codexHome), "plugins", "cache", marketplace, pluginName)
	info, err := os.Stat(base)
	if err != nil || !info.IsDir() {
		return ""
	}
	if codexPluginDirHasManifest(base) {
		return base
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	var versions []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		sub := filepath.Join(base, name)
		subInfo, statErr := os.Stat(sub)
		if statErr != nil || !subInfo.IsDir() {
			continue
		}
		if codexPluginDirHasManifest(sub) {
			versions = append(versions, name)
		}
	}
	if len(versions) == 0 {
		return ""
	}
	sort.Slice(versions, func(i, j int) bool {
		return compareCodexVersionNames(versions[i], versions[j]) < 0
	})
	return filepath.Join(base, versions[len(versions)-1])
}

func convertRawCodexPlugin(raw rawCodexPluginItem, defaultInstalled bool, codexHome string) (pluginEntry, bool) {
	// Preserve raw pluginId verbatim (e.g. "reviewer@harbor-fixture") for `codex plugin add/remove`.
	id := strings.TrimSpace(pluginFirstNonEmpty(raw.PluginID, raw.PluginIDSnake, raw.ID))
	marketplace := cleanUI(pluginFirstNonEmpty(raw.MarketplaceName, raw.MarketplaceSnake, raw.Marketplace))
	if marketplace == "" {
		if _, after, ok := strings.Cut(id, "@"); ok {
			marketplace = cleanUI(strings.TrimSpace(after))
		}
	}
	name := cleanUI(raw.Name)
	if name == "" {
		if before, _, ok := strings.Cut(id, "@"); ok {
			name = cleanUI(strings.TrimSpace(before))
		} else {
			name = cleanUI(id)
		}
	}
	if id == "" {
		if name == "" {
			return pluginEntry{}, false
		}
		if marketplace != "" {
			id = name + "@" + marketplace
		} else {
			id = name
		}
	}

	pluginSrcType, pluginSrc := parseCodexPolymorphicSource(raw.Source)
	srcType, src := pluginSrcType, pluginSrc
	mktSrcType, mktSrc := parseCodexPolymorphicSource(raw.MarketplaceSource)
	if mktSrcType == "" && mktSrc == "" {
		mktSrcType, mktSrc = parseCodexPolymorphicSource(raw.MarketplaceSrcSnk)
	}
	if srcType == "" {
		srcType = pluginFirstNonEmpty(
			normalizeCodexSourceType(raw.SourceType),
			normalizeCodexSourceType(raw.SourceTypeSnake),
			mktSrcType,
		)
	}
	if src == "" {
		src = mktSrc
	}

	installPath := strings.TrimSpace(pluginFirstNonEmpty(raw.Path, raw.InstallPath, raw.InstallPathSnake, raw.Root))
	if installPath == "" && srcType == "local" && pluginSrc != "" && filepath.IsAbs(pluginSrc) {
		if info, err := os.Stat(pluginSrc); err == nil && info.IsDir() {
			installPath = pluginSrc
		}
	}
	if installPath == "" && codexHome != "" && marketplace != "" && name != "" {
		installPath = probeCodexCachedPluginDir(codexHome, marketplace, name)
	}
	installed := defaultInstalled
	if raw.Installed != nil {
		installed = *raw.Installed
	}
	enabled := installed
	if raw.Enabled != nil {
		enabled = *raw.Enabled
	}

	entry := pluginEntry{
		ID:          id,
		Name:        name,
		Description: cleanUI(raw.Description),
		Version:     cleanUI(raw.Version),
		Client:      "codex",
		Marketplace: marketplace,
		SourceType:  srcType,
		Source:      cleanUI(src),
		InstallPath: installPath,
		Scope:       cleanUI(raw.Scope),
		Installed:   installed,
		Enabled:     enabled,
		Toggleable:  false,
	}
	if installPath != "" {
		if info, err := os.Stat(installPath); err == nil && info.IsDir() {
			b := inspectPluginBundle(installPath)
			entry.Bundle = &b
		}
	}
	return entry, true
}

func convertRawCodexMarketplace(raw rawCodexMarketplaceItem) (pluginMarketplaceItem, bool) {
	name := cleanUI(pluginFirstNonEmpty(raw.Name, raw.MarketplaceName, raw.MarketplaceSnake, raw.ID))
	if name == "" {
		return pluginMarketplaceItem{}, false
	}

	// Prefer marketplaceSource (Codex 0.172+), then source, then root/path/url.
	srcType, src := parseCodexPolymorphicSource(raw.MarketplaceSource)
	if srcType == "" && src == "" {
		srcType, src = parseCodexPolymorphicSource(raw.MarketplaceSrcSnk)
	}
	if srcType == "" && src == "" {
		srcType, src = parseCodexPolymorphicSource(raw.Source)
	}
	if srcType == "" {
		srcType = normalizeCodexSourceType(pluginFirstNonEmpty(raw.SourceType, raw.SourceTypeSnake))
	}
	if src == "" {
		src = pluginFirstNonEmpty(raw.URL, raw.Root, raw.Path)
	}
	if srcType == "" && src != "" {
		srcType = inferCodexSourceType(src)
	}

	builtIn := isBundledSourceType(srcType)
	if raw.BuiltIn != nil && *raw.BuiltIn {
		builtIn = true
	}
	if raw.BuiltInSnake != nil && *raw.BuiltInSnake {
		builtIn = true
	}
	if raw.ReadOnly != nil && *raw.ReadOnly {
		builtIn = true
	}
	if builtIn && srcType == "" {
		srcType = "bundled"
	}

	pluginCount := raw.PluginCount
	if pluginCount == 0 && raw.PluginCountSnake > 0 {
		pluginCount = raw.PluginCountSnake
	}
	if pluginCount == 0 && len(raw.Plugins) > 0 {
		pluginCount = len(raw.Plugins)
	}

	return pluginMarketplaceItem{
		Name:        name,
		SourceType:  srcType,
		Source:      cleanUI(src),
		BuiltIn:     builtIn,
		PluginCount: pluginCount,
	}, true
}

type parsedCodexPluginList struct {
	Installed    []pluginEntry
	Available    []pluginEntry
	Marketplaces []pluginMarketplaceItem
}

func parseCodexPluginListJSON(data []byte, defaultInstalled bool) (parsedCodexPluginList, error) {
	return parseCodexPluginListJSONWithHome(data, defaultInstalled, "")
}

func parseCodexPluginListJSONWithHome(data []byte, defaultInstalled bool, codexHome string) (parsedCodexPluginList, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return parsedCodexPluginList{}, errors.New("Codex plugin command returned empty output")
	}

	var result parsedCodexPluginList
	switch trimmed[0] {
	case '[':
		var items []rawCodexPluginItem
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return parsedCodexPluginList{}, errors.New("Codex plugin command returned invalid JSON")
		}
		for _, item := range items {
			entry, ok := convertRawCodexPlugin(item, defaultInstalled, codexHome)
			if !ok {
				continue
			}
			if defaultInstalled {
				result.Installed = append(result.Installed, entry)
			} else {
				result.Available = append(result.Available, entry)
			}
		}
	case '{':
		var payload struct {
			Installed    []rawCodexPluginItem      `json:"installed"`
			Available    []rawCodexPluginItem      `json:"available"`
			Plugins      []rawCodexPluginItem      `json:"plugins"`
			Marketplaces []rawCodexMarketplaceItem `json:"marketplaces"`
		}
		if err := json.Unmarshal(trimmed, &payload); err != nil {
			return parsedCodexPluginList{}, errors.New("Codex plugin command returned invalid JSON")
		}
		for _, item := range payload.Installed {
			if entry, ok := convertRawCodexPlugin(item, true, codexHome); ok {
				result.Installed = append(result.Installed, entry)
			}
		}
		for _, item := range payload.Plugins {
			if entry, ok := convertRawCodexPlugin(item, defaultInstalled, codexHome); ok {
				if defaultInstalled {
					result.Installed = append(result.Installed, entry)
				} else {
					result.Available = append(result.Available, entry)
				}
			}
		}
		for _, item := range payload.Available {
			if entry, ok := convertRawCodexPlugin(item, false, codexHome); ok {
				result.Available = append(result.Available, entry)
			}
		}
		for _, rawMkt := range payload.Marketplaces {
			if mkt, ok := convertRawCodexMarketplace(rawMkt); ok {
				result.Marketplaces = append(result.Marketplaces, mkt)
			}
		}
	default:
		return parsedCodexPluginList{}, errors.New("Codex plugin command returned invalid JSON")
	}

	result.Installed = dedupeCodexPlugins(result.Installed)
	result.Available = dedupeCodexPlugins(result.Available)
	sortPluginEntries(result.Installed)
	sortPluginEntries(result.Available)
	sortMarketplaceItems(result.Marketplaces)
	return result, nil
}

func codexPluginIdentityKey(entry pluginEntry) string {
	id := strings.TrimSpace(entry.ID)
	if strings.Contains(id, "@") {
		return id
	}
	if entry.Marketplace != "" {
		return id + "@" + entry.Marketplace
	}
	return id
}

func dedupeCodexPlugins(items []pluginEntry) []pluginEntry {
	if len(items) <= 1 {
		return items
	}
	seen := make(map[string]int, len(items))
	out := make([]pluginEntry, 0, len(items))
	for _, item := range items {
		key := codexPluginIdentityKey(item)
		if idx, dup := seen[key]; dup {
			// Merge richer metadata if the duplicate has more details.
			prev := out[idx]
			if prev.Description == "" {
				prev.Description = item.Description
			}
			if prev.InstallPath == "" {
				prev.InstallPath = item.InstallPath
			}
			if prev.Bundle == nil {
				prev.Bundle = item.Bundle
			}
			if prev.Source == "" {
				prev.Source = item.Source
			}
			if prev.SourceType == "" {
				prev.SourceType = item.SourceType
			}
			if item.Installed {
				prev.Installed = true
			}
			out[idx] = prev
			continue
		}
		seen[key] = len(out)
		out = append(out, item)
	}
	return out
}

func parseCodexMarketplacesJSON(data []byte) ([]pluginMarketplaceItem, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("Codex marketplace list returned empty output")
	}
	var rawItems []rawCodexMarketplaceItem
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &rawItems); err != nil {
			return nil, errors.New("Codex marketplace list returned invalid JSON")
		}
	case '{':
		var payload struct {
			Marketplaces []rawCodexMarketplaceItem `json:"marketplaces"`
		}
		if err := json.Unmarshal(trimmed, &payload); err != nil {
			return nil, errors.New("Codex marketplace list returned invalid JSON")
		}
		rawItems = payload.Marketplaces
	default:
		return nil, errors.New("Codex marketplace list returned invalid JSON")
	}

	seen := map[string]int{}
	out := make([]pluginMarketplaceItem, 0, len(rawItems))
	for _, raw := range rawItems {
		item, ok := convertRawCodexMarketplace(raw)
		if !ok {
			continue
		}
		key := strings.ToLower(item.Name)
		if idx, dup := seen[key]; dup {
			prev := out[idx]
			if prev.Source == "" {
				prev.Source = item.Source
			}
			if prev.SourceType == "" {
				prev.SourceType = item.SourceType
			}
			if item.BuiltIn {
				prev.BuiltIn = true
			}
			if item.PluginCount > prev.PluginCount {
				prev.PluginCount = item.PluginCount
			}
			out[idx] = prev
			continue
		}
		seen[key] = len(out)
		out = append(out, item)
	}
	sortMarketplaceItems(out)
	return out, nil
}

func sortMarketplaceItems(items []pluginMarketplaceItem) {
	sort.Slice(items, func(i, j int) bool {
		li, lj := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
		if li != lj {
			return li < lj
		}
		return items[i].Source < items[j].Source
	})
}

func isCodexRemoteAuthStderr(stderr string) bool {
	lower := strings.ToLower(stderr)
	if strings.TrimSpace(lower) == "" {
		return false
	}
	for _, needle := range []string{
		"401",
		"unauthorized",
		"sign in",
		"sign-in",
		"not signed in",
		"not logged in",
		"login required",
		"authentication required",
		"auth required",
		"requires codex login",
		"missing auth",
		"unauthenticated",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func isCodexRemoteWarningStderr(stderr string) bool {
	if isCodexRemoteAuthStderr(stderr) {
		return true
	}
	lower := strings.ToLower(stderr)
	for _, needle := range []string{
		"remote marketplace",
		"remote catalog",
		"failed to fetch",
		"could not fetch",
		"403",
		"forbidden",
		"warning:",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func codexCatalogNoticeForStderr(stderr string) string {
	if isCodexRemoteAuthStderr(stderr) {
		return codexPartialCatalogAuthNotice
	}
	return pluginCommandErrorSummary(stderr, nil)
}

func codexScopeFromEnv(env profileClientEnvironment) extensionScope {
	scope := extensionScope{EnvKind: extEnvCodex}
	if env.Binding.ProfileID != "" || env.Binding.WorkspaceID != "" || env.Binding.EnvironmentID != "" {
		b := env.Binding
		scope.Binding = &b
	}
	return scope
}

func codexHomeFromEnv(env profileClientEnvironment) string {
	if h := strings.TrimSpace(env.Home); h != "" {
		return h
	}
	return strings.TrimSpace(environmentValue(env.Environment, "CODEX_HOME"))
}

func readCodexDisabledPluginsMap(codexHome string) map[string]bool {
	disabled := map[string]bool{}
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" {
		return disabled
	}
	path := filepath.Join(filepath.Clean(codexHome), "config.toml")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return disabled
	}
	var cfg struct {
		Plugins map[string]struct {
			Enabled *bool `toml:"enabled"`
		} `toml:"plugins"`
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return disabled
	}
	for id, entry := range cfg.Plugins {
		if entry.Enabled != nil && !*entry.Enabled {
			disabled[strings.ToLower(strings.TrimSpace(id))] = true
		}
	}
	return disabled
}

func scanCodexPluginCache(codexHome string) []pluginEntry {
	codexHome = strings.TrimSpace(codexHome)
	if codexHome == "" {
		return nil
	}
	disabled := readCodexDisabledPluginsMap(codexHome)
	cacheRoot := filepath.Join(filepath.Clean(codexHome), "plugins", "cache")
	mkts, err := os.ReadDir(cacheRoot)
	if err != nil {
		return nil
	}
	var out []pluginEntry
	for _, mkt := range mkts {
		mktName := mkt.Name()
		if strings.HasPrefix(mktName, ".") || !mkt.IsDir() {
			continue
		}
		plugs, err := os.ReadDir(filepath.Join(cacheRoot, mktName))
		if err != nil {
			continue
		}
		for _, plug := range plugs {
			plugName := plug.Name()
			if strings.HasPrefix(plugName, ".") || !plug.IsDir() {
				continue
			}
			installDir := probeCodexCachedPluginDir(codexHome, mktName, plugName)
			if installDir == "" {
				continue
			}
			id := plugName + "@" + mktName
			if disabled[strings.ToLower(id)] || disabled[strings.ToLower(plugName)] {
				continue
			}
			manifest := readCodexCachedPluginManifest(installDir)
			name := cleanUI(manifest.Name)
			if name == "" {
				name = cleanUI(plugName)
			}
			bundle := inspectPluginBundle(installDir)
			out = append(out, pluginEntry{
				ID:          id,
				Name:        name,
				Description: cleanUI(manifest.Description),
				Version:     cleanUI(manifest.Version),
				Client:      "codex",
				Marketplace: cleanUI(mktName),
				SourceType:  "cached",
				Source:      installDir,
				InstallPath: installDir,
				Installed:   true,
				Enabled:     true,
				Toggleable:  false,
				Bundle:      &bundle,
			})
		}
	}
	sortPluginEntries(out)
	return out
}

func readCodexCachedPluginManifest(dir string) struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
} {
	var m struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
	}
	for _, rel := range []string{filepath.Join(".codex-plugin", "plugin.json"), "plugin.json"} {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err == nil && len(data) <= maxPluginManifestBytes {
			if json.Unmarshal(data, &m) == nil {
				return m
			}
		}
	}
	return m
}

// inspectCodexPluginsInstalled queries `codex plugin list --json` in the given
// Profile environment, preserves raw pluginIds and polymorphic sources, and
// populates pure-Go Bundle breakdowns whenever a plugin's local Path exists.
func inspectCodexPluginsInstalled(ctx context.Context, codexBin string, env profileClientEnvironment) (pluginsSnapshot, error) {
	snap := pluginsSnapshot{Scope: codexScopeFromEnv(env)}
	codexHome := codexHomeFromEnv(env)
	args := append([]string{"plugin", "list", "--json"}, profilePolicyArguments(env)...)
	outcome, err := runExtensionCommand(ctx, codexBin, args, env.Home, env.Environment)

	parsed, parseErr := parseCodexPluginListJSONWithHome([]byte(outcome.Stdout), true, codexHome)
	if parseErr != nil {
		if cached := scanCodexPluginCache(codexHome); len(cached) > 0 {
			snap.Plugins = cached
			if err != nil {
				snap.Warnings = append(snap.Warnings, "Codex plugin CLI failed or timed out; showing cached Profile plugins ("+pluginCommandErrorSummary(outcome.Stderr, err)+")")
			} else {
				snap.Warnings = append(snap.Warnings, "Codex plugin CLI returned unreadable output; showing cached Profile plugins")
			}
			return snap, nil
		}
		if err != nil {
			return snap, errors.New(pluginCommandErrorSummary(outcome.Stderr, err))
		}
		return snap, parseErr
	}
	if err != nil {
		// Stdout parsed cleanly despite a non-zero exit (e.g., partial remote 401):
		// preserve parsed local plugins and surface a clear warning.
		if isCodexRemoteAuthStderr(outcome.Stderr) {
			snap.Warnings = append(snap.Warnings, codexPartialCatalogAuthNotice)
		} else {
			snap.Warnings = append(snap.Warnings, pluginCommandErrorSummary(outcome.Stderr, err))
		}
	} else if isCodexRemoteWarningStderr(outcome.Stderr) {
		snap.Warnings = append(snap.Warnings, codexCatalogNoticeForStderr(outcome.Stderr))
	}

	snap.Plugins = parsed.Installed
	snap.Marketplaces = parsed.Marketplaces
	return snap, nil
}

// inspectCodexPluginsCatalog queries `codex plugin list --available --json`,
// separating stdout, stderr, and exit code into 4 distinct states:
// Loaded, Partial (e.g. remote 401 with valid local/Git entries), Empty, Error.
func inspectCodexPluginsCatalog(ctx context.Context, codexBin string, env profileClientEnvironment) (pluginCatalogResult, error) {
	args := append([]string{"plugin", "list", "--available", "--json"}, profilePolicyArguments(env)...)
	outcome, err := runExtensionCommand(ctx, codexBin, args, env.Home, env.Environment)

	parsed, parseErr := parseCodexPluginListJSONWithHome([]byte(outcome.Stdout), false, codexHomeFromEnv(env))
	if parseErr != nil {
		errText := parseErr.Error()
		if err != nil {
			errText = pluginCommandErrorSummary(outcome.Stderr, err)
		}
		res := pluginCatalogResult{
			State: pluginCatalogError,
			Error: errText,
		}
		return res, errors.New(errText)
	}

	// Mark available entries that are already installed (preserving distinct pluginId).
	installedByKey := make(map[string]pluginEntry, len(parsed.Installed))
	for _, inst := range parsed.Installed {
		installedByKey[codexPluginIdentityKey(inst)] = inst
	}
	for i := range parsed.Available {
		key := codexPluginIdentityKey(parsed.Available[i])
		if inst, ok := installedByKey[key]; ok {
			parsed.Available[i].Installed = true
			if parsed.Available[i].InstallPath == "" {
				parsed.Available[i].InstallPath = inst.InstallPath
			}
			if parsed.Available[i].Bundle == nil {
				parsed.Available[i].Bundle = inst.Bundle
			}
		}
	}

	marketplaces := synthesizeCatalogMarketplaces(parsed.Marketplaces, parsed.Available, parsed.Installed)
	res := pluginCatalogResult{
		Marketplaces: marketplaces,
		Available:    parsed.Available,
	}

	hasItems := len(res.Available) > 0 || len(res.Marketplaces) > 0
	if isCodexRemoteAuthStderr(outcome.Stderr) {
		res.State = pluginCatalogPartial
		res.Notice = codexPartialCatalogAuthNotice
		return res, nil
	}
	if err != nil {
		if hasItems {
			res.State = pluginCatalogPartial
			res.Notice = pluginCommandErrorSummary(outcome.Stderr, err)
			return res, nil
		}
		errText := pluginCommandErrorSummary(outcome.Stderr, err)
		res.State = pluginCatalogError
		res.Error = errText
		return res, errors.New(errText)
	}
	if isCodexRemoteWarningStderr(outcome.Stderr) {
		res.State = pluginCatalogPartial
		res.Notice = codexCatalogNoticeForStderr(outcome.Stderr)
		return res, nil
	}
	if !hasItems {
		res.State = pluginCatalogEmpty
		return res, nil
	}
	res.State = pluginCatalogLoaded
	return res, nil
}

func synthesizeCatalogMarketplaces(explicit []pluginMarketplaceItem, available, installed []pluginEntry) []pluginMarketplaceItem {
	byName := make(map[string]pluginMarketplaceItem, len(explicit))
	for _, m := range explicit {
		byName[strings.ToLower(m.Name)] = m
	}

	counts := map[string]int{}
	seenPlugin := map[string]bool{}
	addEntry := func(p pluginEntry) {
		if p.Marketplace == "" {
			return
		}
		key := strings.ToLower(p.Marketplace)
		m, ok := byName[key]
		if !ok {
			m = pluginMarketplaceItem{
				Name:       p.Marketplace,
				SourceType: p.SourceType,
				Source:     p.Source,
				BuiltIn:    isBundledSourceType(p.SourceType),
			}
		} else {
			if m.SourceType == "" {
				m.SourceType = p.SourceType
			}
			if m.Source == "" {
				m.Source = p.Source
			}
			if isBundledSourceType(m.SourceType) {
				m.BuiltIn = true
			}
		}
		byName[key] = m
		pKey := codexPluginIdentityKey(p)
		if !seenPlugin[pKey] {
			seenPlugin[pKey] = true
			counts[key]++
		}
	}
	for _, p := range available {
		addEntry(p)
	}
	for _, p := range installed {
		addEntry(p)
	}

	out := make([]pluginMarketplaceItem, 0, len(byName))
	for key, m := range byName {
		if m.PluginCount == 0 && counts[key] > 0 {
			m.PluginCount = counts[key]
		}
		out = append(out, m)
	}
	sortMarketplaceItems(out)
	return out
}

// listCodexMarketplaces queries `codex plugin marketplace list --json`,
// marking bundled sources read-only (BuiltIn: true) and Git sources upgradeable.
// Returns (marketplaces, warningNotice, error).
func listCodexMarketplaces(ctx context.Context, codexBin string, env profileClientEnvironment) ([]pluginMarketplaceItem, string, error) {
	args := append([]string{"plugin", "marketplace", "list", "--json"}, profilePolicyArguments(env)...)
	outcome, err := runExtensionCommand(ctx, codexBin, args, env.Home, env.Environment)

	items, parseErr := parseCodexMarketplacesJSON([]byte(outcome.Stdout))
	if parseErr != nil {
		if err != nil {
			return nil, "", errors.New(pluginCommandErrorSummary(outcome.Stderr, err))
		}
		return nil, "", parseErr
	}

	notice := ""
	if isCodexRemoteAuthStderr(outcome.Stderr) {
		notice = codexPartialCatalogAuthNotice
	} else if err != nil {
		if len(items) == 0 {
			return nil, "", errors.New(pluginCommandErrorSummary(outcome.Stderr, err))
		}
		notice = pluginCommandErrorSummary(outcome.Stderr, err)
	} else if isCodexRemoteWarningStderr(outcome.Stderr) {
		notice = codexCatalogNoticeForStderr(outcome.Stderr)
	}
	return items, notice, nil
}

// runCodexPluginAction executes Codex plugin and marketplace mutating commands
// asynchronously with profilePolicyArguments(env) applied.
// Supported actions: "add", "remove", "marketplace-add", "marketplace-upgrade", "marketplace-remove".
func runCodexPluginAction(ctx context.Context, codexBin string, env profileClientEnvironment, action, target string) (extensionCommandOutcome, error) {
	policy := profilePolicyArguments(env)
	var args []string
	switch strings.TrimSpace(action) {
	case "add":
		cleanTarget, err := validatePluginArg(target, "plugin ID")
		if err != nil {
			return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
		}
		args = append(append([]string{"plugin", "add"}, policy...), cleanTarget)
	case "remove":
		cleanTarget, err := validatePluginArg(target, "plugin ID")
		if err != nil {
			return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
		}
		args = append(append([]string{"plugin", "remove"}, policy...), cleanTarget)
	case "marketplace-add":
		cleanTarget, err := validatePluginArg(target, "marketplace source")
		if err != nil {
			return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
		}
		args = append(append([]string{"plugin", "marketplace", "add"}, policy...), cleanTarget)
	case "marketplace-upgrade":
		args = append([]string{"plugin", "marketplace", "upgrade"}, policy...)
		if strings.TrimSpace(target) != "" {
			cleanTarget, err := validatePluginArg(target, "marketplace name")
			if err != nil {
				return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
			}
			args = append(args, cleanTarget)
		}
	case "marketplace-remove":
		cleanTarget, err := validatePluginArg(target, "marketplace name")
		if err != nil {
			return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
		}
		args = append(append([]string{"plugin", "marketplace", "remove"}, policy...), cleanTarget)
	default:
		err := fmt.Errorf("unsupported Codex plugin action %q", action)
		return extensionCommandOutcome{ExitCode: -1, Err: err, ErrorText: err.Error()}, err
	}
	return runExtensionCommand(ctx, codexBin, args, env.Home, env.Environment)
}

// Declarative Cross-Profile Plugin Sync

type pluginSyncPlan struct {
	SourceProfile     profileBinding          `json:"source_profile"`
	TargetProfile     profileBinding          `json:"target_profile"`
	SourceName        string                  `json:"source_name"`
	TargetName        string                  `json:"target_name"`
	MarketplacesToAdd []pluginMarketplaceItem `json:"marketplaces_to_add,omitempty"`
	SkippedBuiltIn    []pluginMarketplaceItem `json:"skipped_built_in,omitempty"`
	PluginsToInstall  []pluginEntry           `json:"plugins_to_install,omitempty"`
	AlreadyInstalled  []pluginEntry           `json:"already_installed,omitempty"`
}

type pluginSyncOutcome struct {
	Kind     string `json:"kind"`   // "marketplace" or "plugin"
	Target   string `json:"target"` // marketplace source or pluginId
	Name     string `json:"name,omitempty"`
	Status   string `json:"status"` // "added", "installed", "skipped", "failed"
	Error    string `json:"error,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
}

type pluginSyncResult struct {
	Plan      pluginSyncPlan      `json:"plan"`
	Outcomes  []pluginSyncOutcome `json:"outcomes,omitempty"`
	Succeeded int                 `json:"succeeded"`
	Skipped   int                 `json:"skipped"`
	Failed    int                 `json:"failed"`
}

// buildCodexPluginSyncPlan computes the declarative delta needed to replicate
// custom Git/local marketplaces and installed pluginIds from srcProfile into
// dstProfile. Bundled/built-in marketplaces are always skipped.
func buildCodexPluginSyncPlan(
	srcProfile, dstProfile profileBinding,
	srcName, dstName string,
	srcPlugins, dstPlugins []pluginEntry,
	srcMarkets, dstMarkets []pluginMarketplaceItem,
) pluginSyncPlan {
	plan := pluginSyncPlan{
		SourceProfile: srcProfile,
		TargetProfile: dstProfile,
		SourceName:    cleanUI(srcName),
		TargetName:    cleanUI(dstName),
	}

	dstMarketNames := make(map[string]bool, len(dstMarkets))
	dstMarketSources := make(map[string]bool, len(dstMarkets))
	for _, m := range dstMarkets {
		if n := strings.ToLower(strings.TrimSpace(m.Name)); n != "" {
			dstMarketNames[n] = true
		}
		if s := strings.TrimSpace(m.Source); s != "" {
			dstMarketSources[s] = true
		}
	}

	seenAddMarket := map[string]bool{}
	for _, m := range srcMarkets {
		if m.ReadOnly() {
			plan.SkippedBuiltIn = append(plan.SkippedBuiltIn, m)
			continue
		}
		src := strings.TrimSpace(m.Source)
		if src == "" {
			continue
		}
		nameKey := strings.ToLower(strings.TrimSpace(m.Name))
		if (nameKey != "" && dstMarketNames[nameKey]) || dstMarketSources[src] {
			continue
		}
		dedupeKey := nameKey + "|" + src
		if seenAddMarket[dedupeKey] {
			continue
		}
		seenAddMarket[dedupeKey] = true
		plan.MarketplacesToAdd = append(plan.MarketplacesToAdd, m)
	}

	dstInstalledIDs := make(map[string]bool, len(dstPlugins))
	for _, p := range dstPlugins {
		if id := strings.TrimSpace(p.ID); id != "" {
			dstInstalledIDs[id] = true
		}
	}

	seenPluginID := map[string]bool{}
	for _, p := range srcPlugins {
		id := strings.TrimSpace(p.ID)
		if id == "" || seenPluginID[id] {
			continue
		}
		seenPluginID[id] = true
		if dstInstalledIDs[id] {
			plan.AlreadyInstalled = append(plan.AlreadyInstalled, p)
			continue
		}
		plan.PluginsToInstall = append(plan.PluginsToInstall, p)
	}

	sortMarketplaceItems(plan.MarketplacesToAdd)
	sortMarketplaceItems(plan.SkippedBuiltIn)
	sortPluginEntries(plan.PluginsToInstall)
	sortPluginEntries(plan.AlreadyInstalled)
	return plan
}

// executeCodexPluginSync replays missing custom marketplaces first, then
// missing pluginIds into targetEnv using declarative CLI invocations. It never
// aborts on a single item failure and never copies credentials, caches, or
// symlinks across Profiles.
func executeCodexPluginSync(ctx context.Context, codexBin string, targetEnv profileClientEnvironment, plan pluginSyncPlan) pluginSyncResult {
	res := pluginSyncResult{Plan: plan}

	for _, m := range plan.MarketplacesToAdd {
		src := strings.TrimSpace(m.Source)
		if m.ReadOnly() || src == "" {
			res.Outcomes = append(res.Outcomes, pluginSyncOutcome{
				Kind:   "marketplace",
				Target: src,
				Name:   m.Name,
				Status: "skipped",
			})
			res.Skipped++
			continue
		}
		outcome, err := runCodexPluginAction(ctx, codexBin, targetEnv, "marketplace-add", src)
		if err != nil {
			res.Outcomes = append(res.Outcomes, pluginSyncOutcome{
				Kind:     "marketplace",
				Target:   src,
				Name:     m.Name,
				Status:   "failed",
				Error:    pluginCommandErrorSummary(outcome.Stderr, err),
				ExitCode: outcome.ExitCode,
			})
			res.Failed++
			continue
		}
		res.Outcomes = append(res.Outcomes, pluginSyncOutcome{
			Kind:     "marketplace",
			Target:   src,
			Name:     m.Name,
			Status:   "added",
			ExitCode: outcome.ExitCode,
		})
		res.Succeeded++
	}

	for _, p := range plan.PluginsToInstall {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			res.Outcomes = append(res.Outcomes, pluginSyncOutcome{
				Kind:   "plugin",
				Name:   p.Name,
				Status: "skipped",
			})
			res.Skipped++
			continue
		}
		outcome, err := runCodexPluginAction(ctx, codexBin, targetEnv, "add", id)
		if err != nil {
			res.Outcomes = append(res.Outcomes, pluginSyncOutcome{
				Kind:     "plugin",
				Target:   id,
				Name:     p.Name,
				Status:   "failed",
				Error:    pluginCommandErrorSummary(outcome.Stderr, err),
				ExitCode: outcome.ExitCode,
			})
			res.Failed++
			continue
		}
		res.Outcomes = append(res.Outcomes, pluginSyncOutcome{
			Kind:     "plugin",
			Target:   id,
			Name:     p.Name,
			Status:   "installed",
			ExitCode: outcome.ExitCode,
		})
		res.Succeeded++
	}

	for _, p := range plan.AlreadyInstalled {
		res.Outcomes = append(res.Outcomes, pluginSyncOutcome{
			Kind:   "plugin",
			Target: strings.TrimSpace(p.ID),
			Name:   p.Name,
			Status: "skipped",
		})
		res.Skipped++
	}

	return res
}
