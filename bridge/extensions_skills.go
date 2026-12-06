package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	maxSkillSingleFileBytes = 10 << 20 // 10 MiB per file
	maxSkillTotalCopyBytes  = 50 << 20 // 50 MiB total per skill
	maxSkillFileCount       = 2000
	maxTarballDownloadBytes = 50 << 20
)

var (
	lookPathGit          = exec.LookPath
	githubTarballBaseURL = "https://codeload.github.com"
	githubSlugPattern    = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

func parseSkillFrontmatterReader(r io.Reader) (name, description string) {
	br := bufio.NewReader(io.LimitReader(r, 65536))
	first, err := br.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", ""
	}
	if strings.TrimSpace(first) != "---" {
		return "", ""
	}
	for {
		line, err := br.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" || trimmed == "..." {
			break
		}
		if key, val, ok := strings.Cut(trimmed, ":"); ok {
			k := strings.ToLower(strings.TrimSpace(key))
			v := strings.TrimSpace(val)
			v = strings.Trim(v, `"'`)
			switch k {
			case "name":
				if name == "" {
					name = v
				}
			case "description":
				if description == "" {
					description = v
				}
			}
		}
		if err != nil {
			break
		}
	}
	return cleanUI(name), cleanUI(description)
}

func defaultAGYConfigDir(userHome, agyConfigDir string) string {
	if strings.TrimSpace(agyConfigDir) != "" {
		return filepath.Clean(agyConfigDir)
	}
	if strings.TrimSpace(userHome) != "" {
		return filepath.Join(filepath.Clean(userHome), ".gemini", "config")
	}
	return ""
}

// scanSkillsForScope discovers built-in, project, shared, Codex Profile, and
// Antigravity skills in pure Go with EvalSymlinks deduplication and cross-client
// visibility metadata.
func scanSkillsForScope(scope extensionScope, userHome, codexHome, agyConfigDir string) ([]skillEntry, []string) {
	var warnings []string
	userHome = strings.TrimSpace(userHome)
	codexHome = strings.TrimSpace(codexHome)
	agyConfigDir = defaultAGYConfigDir(userHome, agyConfigDir)
	projectDir := scope.normalizedProjectDir()

	disabled := map[string]bool{}
	if codexHome != "" {
		m, err := readCodexSkillDisabledMap(codexHome)
		if err != nil {
			warnings = append(warnings, err.Error())
		} else {
			disabled = m
		}
	}

	// 1. Built-in agent-harbor entry (always prepended at index 0).
	builtInStatus := inspectBundledAgentHarborSkill(userHome, projectDir)
	builtInName, builtInDesc := parseSkillFrontmatterReader(strings.NewReader(harborAgentSkill))
	if builtInName == "" {
		builtInName = bundledSkillName
	}
	if builtInDesc == "" {
		builtInDesc = "Launch and coordinate Agent Harbor sessions inside Herdr"
	}
	builtInDir := builtInStatus.TargetDir
	builtInSkillFile := ""
	builtInCanonicalFile := ""
	if builtInDir != "" {
		builtInSkillFile = filepath.Join(builtInDir, "SKILL.md")
		builtInCanonicalFile = canonicalSkillPath(builtInSkillFile)
	}
	builtInInstalled := builtInStatus.Status != bundledSkillNotInstalled
	builtInCodexDisabled := builtInInstalled && (disabled[builtInSkillFile] || disabled[builtInCanonicalFile])
	var builtInMeta *skillSourceMetadata
	if builtInInstalled && builtInDir != "" {
		if m, err := readSkillSourceMetadata(builtInDir); err == nil {
			builtInMeta = m
		}
	}

	builtInEntry := skillEntry{
		ID:            "built-in:" + bundledSkillName,
		Name:          builtInName,
		Description:   builtInDesc,
		Source:        "built-in",
		Scope:         "built-in",
		Path:          builtInSkillFile,
		Dir:           builtInDir,
		CanonicalDir:  canonicalSkillPath(builtInDir),
		Enabled:       builtInInstalled && !builtInCodexDisabled,
		Toggleable:    scope.EnvKind == extEnvCodex && builtInInstalled,
		IsBuiltIn:     true,
		BuiltInStatus: builtInStatus.Status,
		BuiltInFiles:  builtInStatus.Files,
		Metadata:      builtInMeta,
		Updatable:     builtInStatus.Status != bundledSkillUpToDate,
		Removable:     builtInInstalled,
	}
	if builtInInstalled {
		builtInEntry.Clients = []string{"codex", "agy"}
		builtInEntry.Visibility = skillVisibility{
			CodexVisible:  true,
			CodexEnabled:  !builtInCodexDisabled,
			AGYVisible:    true,
			ProjectScoped: builtInStatus.ProjectOverride,
		}
		builtInEntry.Visibility.Summary = formatSkillVisibilitySummary(builtInEntry.Visibility, codexHome != "")
	} else {
		builtInEntry.Visibility = skillVisibility{Summary: "Not installed"}
	}
	if scope.EnvKind == extEnvAGY && builtInInstalled {
		builtInEntry.ToggleHint = "AGY auto-discovers skills in ~/.agents/skills; press x to remove from shared pool."
	}

	// 2. Scan all roots with canonical EvalSymlinks deduplication.
	type scannedSkill struct {
		entry        skillEntry
		inProject    bool
		inShared     bool
		inCodex      bool
		inAGY        bool
		codexSystem  bool
		pluginName   string
		agySymlinkTo string
		codexPaths   []string
	}

	byCanonical := map[string]*scannedSkill{}
	byCodexName := map[string]*scannedSkill{}
	byAGYName := map[string]*scannedSkill{}
	order := []string{}

	sharedRoot := ""
	if userHome != "" {
		sharedRoot = filepath.Join(filepath.Clean(userHome), ".agents", "skills")
	}
	canonicalSharedRoot := canonicalSkillPath(sharedRoot)

	projectRoot := ""
	if projectDir != "" {
		projectRoot = filepath.Join(projectDir, ".agents", "skills")
	}
	codexRoot := ""
	if codexHome != "" {
		codexRoot = filepath.Join(filepath.Clean(codexHome), "skills")
	}
	agyRoot := ""
	if agyConfigDir != "" {
		agyRoot = filepath.Join(agyConfigDir, "skills")
	}

	scanRootWithMeta := func(root, origin, pluginLabel string) {
		if root == "" {
			return
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, entry := range entries {
			entryName := entry.Name()
			if strings.HasPrefix(entryName, ".") {
				continue
			}
			dirPath := filepath.Join(root, entryName)
			linfo, lerr := os.Lstat(dirPath)
			if lerr != nil {
				continue
			}
			isSymlink := linfo.Mode()&os.ModeSymlink != 0
			skillFile := filepath.Join(dirPath, "SKILL.md")
			info, err := os.Stat(skillFile)
			if err != nil || info.IsDir() {
				continue
			}
			canonicalFile := canonicalSkillPath(skillFile)
			canonicalDir := filepath.Dir(canonicalFile)

			// Deduplicate global installed agent-harbor into the Built-in entry.
			if builtInInstalled && builtInCanonicalFile != "" && canonicalFile == builtInCanonicalFile {
				if (origin == "codex" || origin == "codex-plugin" || origin == "codex-system") && (disabled[skillFile] || disabled[canonicalFile]) {
					builtInEntry.Enabled = false
					builtInEntry.Visibility.CodexEnabled = false
					builtInEntry.Visibility.Summary = formatSkillVisibilitySummary(builtInEntry.Visibility, codexHome != "")
				}
				continue
			}

			rec, exists := byCanonical[canonicalFile]
			if !exists {
				parsedName, desc := parseSkillFrontmatter(skillFile)
				if parsedName == "" {
					parsedName = entryName
				}
				lowerName := strings.ToLower(parsedName)
				// When viewing a specific client environment, fold a secondary client's
				// same-named separate copy onto the primary client's row instead of
				// showing a duplicate misleading "AGY only" / "Codex only" row.
				if scope.EnvKind == extEnvCodex && origin == "agy" {
					if existing, ok := byCodexName[lowerName]; ok {
						existing.inAGY = true
						continue
					}
				}
				if scope.EnvKind == extEnvAGY && (origin == "codex" || origin == "codex-plugin" || origin == "codex-system") {
					if existing, ok := byAGYName[lowerName]; ok {
						existing.inCodex = true
						existing.codexPaths = append(existing.codexPaths, skillFile)
						continue
					}
				}

				var meta *skillSourceMetadata
				if m, merr := readSkillSourceMetadata(canonicalDir); merr == nil {
					meta = m
				}
				removable := origin != "codex-plugin" && origin != "codex-system"
				rec = &scannedSkill{
					entry: skillEntry{
						ID:           canonicalFile,
						Name:         parsedName,
						Description:  desc,
						Path:         skillFile,
						Dir:          dirPath,
						CanonicalDir: canonicalDir,
						Metadata:     meta,
						Updatable:    removable && meta != nil && strings.TrimSpace(meta.Source) != "",
						Removable:    removable,
						Symlink:      isSymlink,
					},
				}
				byCanonical[canonicalFile] = rec
				order = append(order, canonicalFile)
			}

			switch origin {
			case "project":
				rec.inProject = true
			case "shared":
				rec.inShared = true
				rec.entry.Path = skillFile
				rec.entry.Dir = dirPath
				rec.entry.Symlink = isSymlink
				rec.codexPaths = append(rec.codexPaths, skillFile)
			case "codex":
				rec.inCodex = true
				rec.codexPaths = append(rec.codexPaths, skillFile)
			case "codex-system":
				rec.inCodex = true
				rec.codexSystem = true
				rec.codexPaths = append(rec.codexPaths, skillFile)
			case "codex-plugin":
				rec.inCodex = true
				if rec.pluginName == "" {
					rec.pluginName = pluginLabel
				}
				rec.codexPaths = append(rec.codexPaths, skillFile)
			case "agy":
				rec.inAGY = true
				if isSymlink && canonicalSharedRoot != "" && isWithinDir(canonicalDir, canonicalSharedRoot) {
					rec.agySymlinkTo = dirPath
				}
			}

			if canonicalSharedRoot != "" && isWithinDir(canonicalDir, canonicalSharedRoot) {
				rec.inShared = true
			}
			lowerName := strings.ToLower(rec.entry.Name)
			if lowerName != "" {
				if rec.inProject || rec.inShared || rec.inCodex {
					if _, ok := byCodexName[lowerName]; !ok {
						byCodexName[lowerName] = rec
					}
				}
				if rec.inProject || rec.inShared || rec.inAGY {
					if _, ok := byAGYName[lowerName]; !ok {
						byAGYName[lowerName] = rec
					}
				}
			}
		}
	}

	scanCodexCachedPlugins := func() {
		if codexHome == "" {
			return
		}
		disabledPlugins := readCodexDisabledPluginsMap(codexHome)
		cacheRoot := filepath.Join(filepath.Clean(codexHome), "plugins", "cache")
		mkts, err := os.ReadDir(cacheRoot)
		if err != nil {
			return
		}
		for _, mkt := range mkts {
			mktName := mkt.Name()
			if strings.HasPrefix(mktName, ".") || !mkt.IsDir() {
				continue
			}
			plugins, err := os.ReadDir(filepath.Join(cacheRoot, mktName))
			if err != nil {
				continue
			}
			for _, plug := range plugins {
				plugName := plug.Name()
				if strings.HasPrefix(plugName, ".") || !plug.IsDir() {
					continue
				}
				plugID := strings.ToLower(plugName + "@" + mktName)
				if disabledPlugins[plugID] || disabledPlugins[strings.ToLower(plugName)] {
					continue
				}
				installDir := probeCodexCachedPluginDir(codexHome, mktName, plugName)
				if installDir == "" {
					continue
				}
				scanRootWithMeta(filepath.Join(installDir, "skills"), "codex-plugin", plugName)
			}
		}
	}

	scanRootWithMeta(projectRoot, "project", "")
	scanRootWithMeta(sharedRoot, "shared", "")
	if scope.EnvKind == extEnvAGY {
		scanRootWithMeta(agyRoot, "agy", "")
		scanRootWithMeta(codexRoot, "codex", "")
		if codexRoot != "" {
			scanRootWithMeta(filepath.Join(codexRoot, ".system"), "codex-system", "")
		}
		scanCodexCachedPlugins()
	} else {
		scanRootWithMeta(codexRoot, "codex", "")
		if codexRoot != "" {
			scanRootWithMeta(filepath.Join(codexRoot, ".system"), "codex-system", "")
		}
		scanCodexCachedPlugins()
		scanRootWithMeta(agyRoot, "agy", "")
	}

	installed := make([]skillEntry, 0, len(order))
	for _, key := range order {
		rec := byCanonical[key]
		item := rec.entry

		// Determine canonical scope & source label.
		switch {
		case rec.inProject:
			item.Scope = "project"
			item.Source = "project (.agents/skills)"
		case rec.inShared:
			item.Scope = "shared"
			item.Source = "shared (~/.agents/skills)"
		case rec.pluginName != "":
			item.Scope = "codex-plugin"
			item.Source = "plugin (" + cleanUI(rec.pluginName) + ")"
		case rec.codexSystem:
			item.Scope = "codex-system"
			item.Source = "codex (system)"
		case rec.inCodex:
			item.Scope = "codex-profile"
			item.Source = "profile ($CODEX_HOME/skills)"
		case rec.inAGY:
			item.Scope = "agy-global"
			item.Source = "agy (~/.gemini/config/skills)"
		}

		// Determine cross-client visibility.
		codexVisible := rec.inProject || rec.inShared || rec.inCodex
		agyVisible := rec.inProject || rec.inShared || rec.inAGY

		codexDisabled := disabled[item.Path] || disabled[item.ID]
		for _, p := range rec.codexPaths {
			if disabled[p] {
				codexDisabled = true
			}
		}
		codexEnabled := codexVisible && !codexDisabled

		var clients []string
		if codexVisible {
			clients = append(clients, "codex")
		}
		if agyVisible {
			clients = append(clients, "agy")
		}
		item.Clients = clients

		item.Visibility = skillVisibility{
			CodexVisible:  codexVisible,
			CodexEnabled:  codexEnabled,
			AGYVisible:    agyVisible,
			ProjectScoped: rec.inProject,
		}
		item.Visibility.Summary = formatSkillVisibilitySummary(item.Visibility, codexHome != "")

		// Single-client global skills (not in ~/.agents/skills, not project-scoped,
		// and not plugin/system-owned) can be shared to ~/.agents/skills via symlink.
		item.Shareable = !rec.inProject && !rec.inShared && rec.pluginName == "" && !rec.codexSystem && ((rec.inCodex && !rec.inAGY) || (rec.inAGY && !rec.inCodex))

		// Enabled & Toggleable semantics per active environment.
		switch scope.EnvKind {
		case extEnvCodex:
			item.Enabled = codexEnabled
			if codexVisible {
				item.Toggleable = true
			} else {
				item.Toggleable = false
				item.ToggleHint = "AGY only; press s to share to ~/.agents/skills for Codex."
			}
		case extEnvAGY:
			item.Enabled = agyVisible
			if rec.agySymlinkTo != "" {
				item.Toggleable = true
			} else if rec.inShared {
				item.Toggleable = false
				item.ToggleHint = "AGY auto-discovers skills in ~/.agents/skills; press x to remove from shared pool."
			} else if !agyVisible {
				item.Toggleable = false
				item.ToggleHint = "Codex only; press s to share to ~/.agents/skills for AGY."
			} else {
				item.Toggleable = false
				item.ToggleHint = "AGY auto-discovers skills in ~/.gemini/config/skills; press x to remove."
			}
		default: // extEnvShared
			item.Enabled = true
			if codexVisible && !agyVisible {
				item.Enabled = codexEnabled
			}
			item.Toggleable = false
			item.ToggleHint = "Switch to a Codex Profile to toggle per-profile availability."
		}

		installed = append(installed, item)
	}

	sort.Slice(installed, func(i, j int) bool {
		li := strings.ToLower(installed[i].Name)
		lj := strings.ToLower(installed[j].Name)
		if li != lj {
			return li < lj
		}
		if installed[i].Scope != installed[j].Scope {
			return installed[i].Scope < installed[j].Scope
		}
		return installed[i].CanonicalDir < installed[j].CanonicalDir
	})

	result := make([]skillEntry, 0, 1+len(installed))
	result = append(result, builtInEntry)
	result = append(result, installed...)
	return result, warnings
}

func formatSkillVisibilitySummary(v skillVisibility, hasCodex bool) string {
	parts := []string{}
	if v.ProjectScoped {
		parts = append(parts, "Project")
	}
	if v.CodexVisible {
		if hasCodex {
			if v.CodexEnabled {
				parts = append(parts, "Codex (Enabled)")
			} else {
				parts = append(parts, "Codex (Disabled)")
			}
		} else {
			parts = append(parts, "Codex")
		}
	}
	if v.AGYVisible {
		parts = append(parts, "AGY")
	}
	if len(parts) == 0 {
		return "Unavailable"
	}
	return strings.Join(parts, " · ")
}

func isWithinDir(target, root string) bool {
	if target == "" || root == "" {
		return false
	}
	cleanTarget := filepath.Clean(target)
	cleanRoot := filepath.Clean(root)
	if cleanTarget == cleanRoot {
		return true
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// shareSkillToGlobalPool creates a safe symlink in ~/.agents/skills/<name>
// pointing to the canonical skill directory, rejecting escaping paths and
// collisions with different skills.
func shareSkillToGlobalPool(skillDir, userHome string) error {
	skillDir = strings.TrimSpace(skillDir)
	userHome = strings.TrimSpace(userHome)
	if skillDir == "" || userHome == "" {
		return errors.New("skill directory and user home are required")
	}

	absSkill, err := filepath.Abs(expandUserPath(skillDir))
	if err != nil {
		return err
	}
	canonicalSkill, err := filepath.EvalSymlinks(absSkill)
	if err != nil {
		return fmt.Errorf("skill directory is not accessible: %w", err)
	}
	info, err := os.Stat(canonicalSkill)
	if err != nil || !info.IsDir() {
		return errors.New("skill path is not a directory")
	}

	// Confine SKILL.md verification inside canonicalSkill via os.OpenRoot.
	root, err := os.OpenRoot(canonicalSkill)
	if err != nil {
		return err
	}
	skillInfo, statErr := root.Stat("SKILL.md")
	_ = root.Close()
	if statErr != nil || !skillInfo.Mode().IsRegular() {
		return errors.New("skill directory does not contain a valid SKILL.md")
	}

	name := filepath.Base(canonicalSkill)
	if !isSafeSkillDirName(name) {
		return fmt.Errorf("unsafe skill directory name %q", name)
	}

	globalRoot := filepath.Join(filepath.Clean(userHome), ".agents", "skills")
	if err := os.MkdirAll(globalRoot, 0755); err != nil {
		return err
	}
	canonicalGlobalRoot := canonicalSkillPath(globalRoot)
	if isWithinDir(canonicalSkill, canonicalGlobalRoot) {
		return errors.New("skill is already inside ~/.agents/skills")
	}

	linkPath := filepath.Join(globalRoot, name)
	if existingInfo, lerr := os.Lstat(linkPath); lerr == nil {
		if existingInfo.Mode()&os.ModeSymlink != 0 {
			if resolved, rerr := filepath.EvalSymlinks(linkPath); rerr == nil && resolved == canonicalSkill {
				return nil // already linked to the exact same skill
			}
		}
		return fmt.Errorf("skill %q already exists in %s", name, globalRoot)
	} else if !os.IsNotExist(lerr) {
		return lerr
	}

	return os.Symlink(canonicalSkill, linkPath)
}

func isSafeSkillDirName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "\x00") {
		return false
	}
	return true
}

type parsedSkillSpec struct {
	RawSource       string
	SkillSubname    string
	IsLocal         bool
	LocalPath       string
	CloneURL        string
	GitHubOwnerRepo string // "owner/repo" when GitHub HTTPS/shorthand
}

func parseSkillInstallSpec(spec string) (parsedSkillSpec, error) {
	fields := strings.Fields(strings.TrimSpace(spec))
	if len(fields) == 0 {
		return parsedSkillSpec{}, errors.New("skill source is required")
	}

	var source string
	var subname string
	for i := 0; i < len(fields); i++ {
		tok := fields[i]
		switch {
		case tok == "--skill":
			if i+1 >= len(fields) {
				return parsedSkillSpec{}, errors.New("--skill requires a skill name")
			}
			i++
			subname = strings.TrimSpace(fields[i])
		case strings.HasPrefix(tok, "--skill="):
			subname = strings.TrimSpace(strings.TrimPrefix(tok, "--skill="))
		case strings.HasPrefix(tok, "-"):
			return parsedSkillSpec{}, fmt.Errorf("unsupported option %q in skill spec", tok)
		default:
			if source != "" {
				return parsedSkillSpec{}, fmt.Errorf("unexpected extra argument %q in skill spec", tok)
			}
			source = tok
		}
	}
	if source == "" {
		return parsedSkillSpec{}, errors.New("skill source is required")
	}
	if subname != "" && (filepath.IsAbs(subname) || strings.Contains(subname, "..") || strings.Contains(subname, `\`)) {
		return parsedSkillSpec{}, fmt.Errorf("invalid --skill subpath %q", subname)
	}

	parsed := parsedSkillSpec{
		RawSource:    source,
		SkillSubname: strings.Trim(subname, "/"),
	}

	// 1. Explicit URL / Git SSH schemes.
	if strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "http://") ||
		strings.HasPrefix(source, "ssh://") || strings.HasPrefix(source, "file://") ||
		strings.HasPrefix(source, "git@") {
		parsed.CloneURL = source
		parsed.GitHubOwnerRepo = extractGitHubOwnerRepo(source)
		return parsed, nil
	}

	// 2. Local filesystem path (absolute, ~/, ./, ../, or existing local directory).
	expanded := expandUserPath(source)
	if filepath.IsAbs(expanded) || strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../") || source == "." {
		abs, err := filepath.Abs(expanded)
		if err != nil {
			return parsedSkillSpec{}, err
		}
		parsed.IsLocal = true
		parsed.LocalPath = abs
		return parsed, nil
	}
	if info, err := os.Stat(expanded); err == nil && info.IsDir() {
		abs, err := filepath.Abs(expanded)
		if err != nil {
			return parsedSkillSpec{}, err
		}
		parsed.IsLocal = true
		parsed.LocalPath = abs
		return parsed, nil
	}

	// 3. GitHub shorthand: owner/repo or owner/repo/subpath.
	parts := strings.Split(strings.Trim(source, "/"), "/")
	if len(parts) >= 2 && isValidGitHubSegment(parts[0]) && isValidGitHubSegment(parts[1]) {
		repoName := strings.TrimSuffix(parts[1], ".git")
		parsed.GitHubOwnerRepo = parts[0] + "/" + repoName
		parsed.CloneURL = "https://github.com/" + parsed.GitHubOwnerRepo + ".git"
		if len(parts) > 2 && parsed.SkillSubname == "" {
			sub := strings.Join(parts[2:], "/")
			if strings.Contains(sub, "..") {
				return parsedSkillSpec{}, fmt.Errorf("invalid subpath %q", sub)
			}
			parsed.SkillSubname = sub
		}
		return parsed, nil
	}

	return parsedSkillSpec{}, fmt.Errorf("unsupported skill source %q (use local path, owner/repo, or Git URL)", source)
}

func isValidGitHubSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, "-") {
		return false
	}
	return githubSlugPattern.MatchString(seg)
}

func extractGitHubOwnerRepo(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	if !strings.EqualFold(u.Host, "github.com") {
		return ""
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	owner := parts[0]
	repo := strings.TrimSuffix(parts[1], ".git")
	if !isValidGitHubSegment(owner) || !isValidGitHubSegment(repo) {
		return ""
	}
	return owner + "/" + repo
}

// installSkillPureGo installs a skill from a local directory, owner/repo,
// owner/repo --skill <subname>, or Git URL into <targetRoot>/<skillName> using
// pure Go and os.OpenRoot safety validation (zero Node dependency).
func installSkillPureGo(ctx context.Context, spec, targetRoot string) (skillInstallResult, error) {
	return installSkillPureGoInternal(ctx, spec, targetRoot, "", false)
}

func installSkillPureGoInternal(ctx context.Context, spec, targetRoot, overrideDirName string, allowOverwrite bool) (skillInstallResult, error) {
	parsed, err := parseSkillInstallSpec(spec)
	if err != nil {
		return skillInstallResult{}, err
	}
	targetRoot = strings.TrimSpace(targetRoot)
	if targetRoot == "" {
		return skillInstallResult{}, errors.New("target skills root directory is required")
	}
	absTargetRoot, err := filepath.Abs(expandUserPath(targetRoot))
	if err != nil {
		return skillInstallResult{}, err
	}

	var sourceRoot string
	var commitOrHash string
	var sourceURL string

	if parsed.IsLocal {
		info, statErr := os.Stat(parsed.LocalPath)
		if statErr != nil || !info.IsDir() {
			return skillInstallResult{}, fmt.Errorf("local skill path %q is not an accessible directory", parsed.LocalPath)
		}
		sourceRoot = parsed.LocalPath
		sourceURL = parsed.LocalPath
	} else {
		tmpDir, tmpErr := os.MkdirTemp("", "harbor-skill-fetch-*")
		if tmpErr != nil {
			return skillInstallResult{}, tmpErr
		}
		defer os.RemoveAll(tmpDir)

		repoDir := filepath.Join(tmpDir, "repo")
		commit, fetchErr := fetchRemoteSkillRepo(ctx, parsed, repoDir)
		if fetchErr != nil {
			return skillInstallResult{}, fetchErr
		}
		sourceRoot = repoDir
		commitOrHash = commit
		sourceURL = parsed.CloneURL
	}

	checkoutRoot, err := os.OpenRoot(sourceRoot)
	if err != nil {
		return skillInstallResult{}, err
	}
	defer checkoutRoot.Close()

	subpath, detectedName, err := locateSkillDirInRoot(checkoutRoot, sourceRoot, parsed.SkillSubname)
	if err != nil {
		return skillInstallResult{}, err
	}

	if err := validateRealDirInRoot(checkoutRoot, subpath); err != nil {
		return skillInstallResult{}, err
	}
	skillRoot := checkoutRoot
	if subpath != "" {
		subRoot, openErr := checkoutRoot.OpenRoot(subpath)
		if openErr != nil {
			return skillInstallResult{}, fmt.Errorf("skill directory %q is not accessible inside source root: %w", subpath, openErr)
		}
		defer subRoot.Close()
		skillRoot = subRoot
	}

	dirName := detectedName
	if overrideDirName != "" {
		dirName = overrideDirName
	}
	if !isSafeSkillDirName(dirName) {
		return skillInstallResult{}, fmt.Errorf("unsafe skill name %q", dirName)
	}

	if err := os.MkdirAll(absTargetRoot, 0755); err != nil {
		return skillInstallResult{}, err
	}
	dstDir := filepath.Join(absTargetRoot, dirName)
	existed := false
	if _, lerr := os.Lstat(dstDir); lerr == nil {
		existed = true
		if !allowOverwrite {
			return skillInstallResult{}, fmt.Errorf("skill %q already exists in %s; use Update to replace it", dirName, absTargetRoot)
		}
	} else if !os.IsNotExist(lerr) {
		return skillInstallResult{}, lerr
	}

	stageDir, err := os.MkdirTemp(absTargetRoot, ".harbor-skill-stage-*")
	if err != nil {
		return skillInstallResult{}, err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := os.Chmod(stageDir, 0755); err != nil {
		return skillInstallResult{}, err
	}

	contentHash, fileCount, err := copySkillTreeFromRoot(skillRoot, stageDir)
	if err != nil {
		return skillInstallResult{}, err
	}
	if commitOrHash == "" {
		commitOrHash = contentHash
	}

	meta := skillSourceMetadata{
		Name:         dirName,
		Source:       parsed.RawSource,
		SourceURL:    sourceURL,
		Subpath:      subpath,
		CommitOrHash: commitOrHash,
		InstalledAt:  time.Now().UTC().Format(time.RFC3339),
		FileCount:    fileCount,
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return skillInstallResult{}, err
	}
	metaBytes = append(metaBytes, '\n')

	stageRoot, err := os.OpenRoot(stageDir)
	if err != nil {
		return skillInstallResult{}, err
	}
	writeErr := stageRoot.WriteFile(bundledSkillMetadataFile, metaBytes, 0644)
	closeErr := stageRoot.Close()
	if writeErr != nil {
		return skillInstallResult{}, writeErr
	}
	if closeErr != nil {
		return skillInstallResult{}, closeErr
	}

	if !allowOverwrite {
		if _, lerr := os.Lstat(dstDir); lerr == nil {
			return skillInstallResult{}, fmt.Errorf("skill %q already exists in %s; use Update to replace it", dirName, absTargetRoot)
		} else if !os.IsNotExist(lerr) {
			return skillInstallResult{}, lerr
		}
		if err := os.Rename(stageDir, dstDir); err != nil {
			if _, lerr := os.Lstat(dstDir); lerr == nil {
				return skillInstallResult{}, fmt.Errorf("skill %q already exists in %s; use Update to replace it", dirName, absTargetRoot)
			}
			return skillInstallResult{}, err
		}
	} else {
		if err := atomicReplaceDir(stageDir, dstDir); err != nil {
			return skillInstallResult{}, err
		}
	}
	cleanupStage = false

	action := "installed"
	if existed {
		action = "updated"
	}
	return skillInstallResult{
		Name:      dirName,
		Dir:       dstDir,
		SkillFile: filepath.Join(dstDir, "SKILL.md"),
		Action:    action,
		Metadata:  meta,
	}, nil
}

func fetchRemoteSkillRepo(ctx context.Context, parsed parsedSkillSpec, repoDir string) (string, error) {
	gitBin, gitErr := lookPathGit("git")
	if gitErr == nil {
		cmd := exec.CommandContext(ctx, gitBin, "clone", "--depth", "1", "--", parsed.CloneURL, repoDir)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			return "", fmt.Errorf("git clone failed: %s", msg)
		}
		revCmd := exec.CommandContext(ctx, gitBin, "-C", repoDir, "rev-parse", "HEAD")
		if revOut, revErr := revCmd.Output(); revErr == nil {
			return strings.TrimSpace(string(revOut)), nil
		}
		return "", nil
	}

	// Fallback: GitHub tarball download when git is unavailable.
	if parsed.GitHubOwnerRepo == "" {
		return "", errors.New("git is not installed and tarball fallback is only available for GitHub HTTPS repositories")
	}
	if err := downloadAndExtractGitHubTarball(ctx, parsed.GitHubOwnerRepo, repoDir); err != nil {
		return "", err
	}
	return "", nil
}

func downloadAndExtractGitHubTarball(ctx context.Context, ownerRepo, dstDir string) error {
	base := strings.TrimRight(githubTarballBaseURL, "/")
	tarURL := fmt.Sprintf("%s/%s/tar.gz/HEAD", base, ownerRepo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tarURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub tarball download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub tarball download returned HTTP %d", resp.StatusCode)
	}

	gz, err := gzip.NewReader(io.LimitReader(resp.Body, maxTarballDownloadBytes))
	if err != nil {
		return fmt.Errorf("invalid gzip tarball: %w", err)
	}
	defer gz.Close()

	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return err
	}
	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return err
	}
	defer dstRoot.Close()

	tr := tar.NewReader(gz)
	var totalBytes int64
	fileCount := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to read tarball entry: %w", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name == "" || name == "." {
			continue
		}
		if strings.HasPrefix(name, "/") || strings.Contains(name, `\`) {
			return fmt.Errorf("unsafe absolute path %q in tarball", hdr.Name)
		}
		// Strip GitHub's single top-level wrapper directory (<repo>-<sha>/...).
		slash := strings.IndexByte(name, '/')
		if slash < 0 {
			continue
		}
		rel := strings.TrimPrefix(name[slash+1:], "/")
		if rel == "" || rel == "." {
			continue
		}
		cleanRel := path.Clean(rel)
		if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, "../") || strings.HasPrefix(cleanRel, "/") {
			return fmt.Errorf("path traversal %q in tarball", hdr.Name)
		}
		if cleanRel == ".git" || strings.HasPrefix(cleanRel, ".git/") {
			continue
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := dstRoot.MkdirAll(cleanRel, 0755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			fileCount++
			if fileCount > maxSkillFileCount {
				return errors.New("tarball exceeds maximum file count")
			}
			if hdr.Size < 0 || hdr.Size > maxSkillSingleFileBytes {
				return fmt.Errorf("tarball file %q exceeds size limit", cleanRel)
			}
			totalBytes += hdr.Size
			if totalBytes > maxSkillTotalCopyBytes {
				return errors.New("tarball exceeds total extracted size limit")
			}
			if dir := path.Dir(cleanRel); dir != "." && dir != "" {
				if err := dstRoot.MkdirAll(dir, 0755); err != nil {
					return err
				}
			}
			mode := os.FileMode(0644)
			if hdr.Mode&0111 != 0 {
				mode = 0755
			}
			data, readErr := io.ReadAll(io.LimitReader(tr, maxSkillSingleFileBytes+1))
			if readErr != nil {
				return readErr
			}
			if int64(len(data)) > maxSkillSingleFileBytes {
				return fmt.Errorf("tarball file %q exceeds size limit", cleanRel)
			}
			if err := dstRoot.WriteFile(cleanRel, data, mode); err != nil {
				return err
			}
		case tar.TypeSymlink, tar.TypeLink:
			// Ignore repo-level symlinks (e.g. AGENTS.md -> CLAUDE.md) during
			// archive extraction; symlinks inside a selected skill remain blocked.
		case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			// Metadata headers handled by archive/tar.
		default:
			return fmt.Errorf("tarball contains disallowed non-regular entry %q", cleanRel)
		}
	}
	return nil
}

var errSkillSymlinkDisallowed = errors.New("disallowed symlink in skill path")

// validateRealDirInRoot verifies that rel (and every path component leading to
// it) exists inside root as a real directory, rejecting symlinks or traversal.
func validateRealDirInRoot(root *os.Root, rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	cleanRel := path.Clean(rel)
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, "../") || strings.HasPrefix(cleanRel, "/") {
		return fmt.Errorf("invalid skill subpath %q", rel)
	}
	parts := strings.Split(cleanRel, "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("invalid skill subpath %q", rel)
		}
		if cur == "" {
			cur = part
		} else {
			cur = path.Join(cur, part)
		}
		info, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %q is a symlink", errSkillSymlinkDisallowed, cur)
		}
		if !info.IsDir() {
			return fmt.Errorf("%q is not a directory", cur)
		}
	}
	return nil
}

func inspectSkillFileInRoot(root *os.Root) (exists bool, frontName string, err error) {
	linfo, lerr := root.Lstat("SKILL.md")
	if lerr != nil {
		if os.IsNotExist(lerr) {
			return false, "", nil
		}
		return false, "", lerr
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		sinfo, serr := root.Stat("SKILL.md")
		if serr != nil {
			return false, "", fmt.Errorf("%w: SKILL.md symlink escapes skill root: %v", errSkillSymlinkDisallowed, serr)
		}
		linfo = sinfo
	}
	if linfo.IsDir() || !linfo.Mode().IsRegular() {
		return false, "", nil
	}
	f, oerr := root.Open("SKILL.md")
	if oerr != nil {
		return false, "", oerr
	}
	defer f.Close()
	name, _ := parseSkillFrontmatterReader(f)
	return true, name, nil
}

func locateSkillDirInRoot(checkoutRoot *os.Root, sourceRootPath, subname string) (subpath, skillName string, err error) {
	deriveName := func(frontName, fallbackBase string) string {
		if isSafeSkillDirName(frontName) {
			return frontName
		}
		return fallbackBase
	}

	if subname != "" {
		cleanSub := path.Clean(subname)
		if cleanSub == "." || cleanSub == ".." || strings.HasPrefix(cleanSub, "../") || strings.HasPrefix(cleanSub, "/") {
			return "", "", fmt.Errorf("invalid skill subpath %q", subname)
		}
		candidates := []string{
			cleanSub,
			path.Join("skills", cleanSub),
			path.Join(".agents", "skills", cleanSub),
		}
		var symlinkErr error
		for _, rel := range candidates {
			if err := validateRealDirInRoot(checkoutRoot, rel); err != nil {
				if errors.Is(err, errSkillSymlinkDisallowed) && symlinkErr == nil {
					symlinkErr = err
				}
				continue
			}
			candRoot, openErr := checkoutRoot.OpenRoot(rel)
			if openErr != nil {
				continue
			}
			ok, frontName, serr := inspectSkillFileInRoot(candRoot)
			_ = candRoot.Close()
			if errors.Is(serr, errSkillSymlinkDisallowed) {
				if symlinkErr == nil {
					symlinkErr = serr
				}
				continue
			}
			if ok {
				return rel, deriveName(frontName, path.Base(rel)), nil
			}
		}

		// Search discovered skills for a frontmatter name match.
		discovered, symHits, discSymErr := discoverSkillsInRoot(checkoutRoot)
		for _, item := range discovered {
			if strings.EqualFold(item.name, subname) || strings.EqualFold(path.Base(item.rel), subname) {
				return item.rel, item.name, nil
			}
		}
		if symlinkErr != nil {
			return "", "", symlinkErr
		}
		for _, hit := range symHits {
			if strings.EqualFold(path.Base(hit.rel), subname) {
				return "", "", hit.err
			}
		}
		if len(discovered) == 0 && discSymErr != nil {
			return "", "", discSymErr
		}
		return "", "", fmt.Errorf("skill %q not found in source", subname)
	}

	ok, frontName, serr := inspectSkillFileInRoot(checkoutRoot)
	if errors.Is(serr, errSkillSymlinkDisallowed) {
		return "", "", serr
	}
	if ok {
		return "", deriveName(frontName, filepath.Base(sourceRootPath)), nil
	}

	discovered, _, discSymErr := discoverSkillsInRoot(checkoutRoot)
	switch len(discovered) {
	case 0:
		if discSymErr != nil {
			return "", "", discSymErr
		}
		return "", "", errors.New("no SKILL.md found in source")
	case 1:
		return discovered[0].rel, discovered[0].name, nil
	default:
		names := make([]string, 0, len(discovered))
		for _, d := range discovered {
			names = append(names, d.name)
		}
		sort.Strings(names)
		return "", "", fmt.Errorf("multiple skills found (%s); specify --skill <name>", strings.Join(names, ", "))
	}
}

type discoveredRepoSkill struct {
	rel  string
	name string
}

type discoveredSkillSymlink struct {
	rel string
	err error
}

const (
	maxSkillDiscoveryDepth = 5
	maxSkillDiscoveryDirs  = 2000
)

func shouldSkipSkillDiscoveryDir(name string) bool {
	switch name {
	case ".git", "node_modules", ".venv", "venv", "vendor", "dist", "build", "target":
		return true
	}
	return strings.HasPrefix(name, ".") && name != ".agents"
}

// discoverSkillsInRoot safely walks real subdirectories inside checkoutRoot
// (never following symlinks, bounded by depth and directory count) to find
// skills in flat, nested category (e.g. skills/productivity/handoff), or
// plugin (e.g. plugins/<name>/skills/<skill>) layouts.
func discoverSkillsInRoot(checkoutRoot *os.Root) ([]discoveredRepoSkill, []discoveredSkillSymlink, error) {
	seen := map[string]bool{}
	var found []discoveredRepoSkill
	var symHits []discoveredSkillSymlink
	var firstSymErr error
	visitedDirs := 0

	var walk func(relDir string, depth int)
	walk = func(relDir string, depth int) {
		if depth > maxSkillDiscoveryDepth || visitedDirs >= maxSkillDiscoveryDirs {
			return
		}
		visitedDirs++
		openTarget := relDir
		if openTarget == "" {
			openTarget = "."
		}
		dirFile, err := checkoutRoot.Open(openTarget)
		if err != nil {
			return
		}
		entries, readErr := dirFile.ReadDir(-1)
		_ = dirFile.Close()
		if readErr != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			if shouldSkipSkillDiscoveryDir(name) {
				continue
			}
			rel := name
			if relDir != "" {
				rel = path.Join(relDir, name)
			}
			linfo, lerr := checkoutRoot.Lstat(rel)
			if lerr != nil {
				continue
			}
			if linfo.Mode()&os.ModeSymlink != 0 {
				// Record symlink candidates (e.g. symlinked skill dirs) without letting
				// unrelated repo root files like AGENTS.md abort discovery of real skills.
				symErr := fmt.Errorf("%w: %q is a symlink", errSkillSymlinkDisallowed, rel)
				symHits = append(symHits, discoveredSkillSymlink{rel: rel, err: symErr})
				if firstSymErr == nil && path.Ext(name) == "" {
					firstSymErr = symErr
				}
				continue
			}
			if !linfo.IsDir() {
				continue
			}
			candRoot, openErr := checkoutRoot.OpenRoot(rel)
			if openErr != nil {
				continue
			}
			ok, frontName, serr := inspectSkillFileInRoot(candRoot)
			_ = candRoot.Close()
			if errors.Is(serr, errSkillSymlinkDisallowed) {
				symHits = append(symHits, discoveredSkillSymlink{rel: rel, err: serr})
				if firstSymErr == nil {
					firstSymErr = serr
				}
				continue
			}
			if ok {
				if !seen[rel] {
					seen[rel] = true
					if !isSafeSkillDirName(frontName) {
						frontName = name
					}
					found = append(found, discoveredRepoSkill{rel: rel, name: frontName})
				}
				continue
			}
			walk(rel, depth+1)
		}
	}

	walk("", 0)
	return found, symHits, firstSymErr
}

// copySkillTreeFromRoot copies a skill directory tree from an already-opened,
// root-confined *os.Root into stageDir, rejecting path traversal, symlinks
// escaping root, directory symlinks, and non-regular files.
func copySkillTreeFromRoot(srcRoot *os.Root, stageDir string) (contentHash string, fileCount int, err error) {
	dstRoot, err := os.OpenRoot(stageDir)
	if err != nil {
		return "", 0, err
	}
	defer dstRoot.Close()

	copiedFiles := map[string][]byte{}
	var totalBytes int64

	var walk func(relDir string) error
	walk = func(relDir string) error {
		openTarget := relDir
		if openTarget == "" {
			openTarget = "."
		}
		f, err := srcRoot.Open(openTarget)
		if err != nil {
			return err
		}
		entries, readErr := f.ReadDir(-1)
		_ = f.Close()
		if readErr != nil {
			return readErr
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == ".git" || name == bundledSkillMetadataFile || name == ".DS_Store" {
				continue
			}
			if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
				return fmt.Errorf("unsafe entry name %q", name)
			}
			rel := name
			if relDir != "" {
				rel = path.Join(relDir, name)
			}
			linfo, err := srcRoot.Lstat(rel)
			if err != nil {
				return err
			}
			if linfo.Mode()&os.ModeSymlink != 0 {
				// os.Root.Stat strictly refuses symlinks escaping the root or using absolute paths.
				targetInfo, statErr := srcRoot.Stat(rel)
				if statErr != nil {
					return fmt.Errorf("symlink %q escapes skill root: %w", rel, statErr)
				}
				if targetInfo.IsDir() {
					return fmt.Errorf("directory symlink %q is not allowed in skill package", rel)
				}
				if !targetInfo.Mode().IsRegular() {
					return fmt.Errorf("symlink %q points to non-regular file", rel)
				}
				// Materialize safe intra-root regular file symlink.
				linfo = targetInfo
			}
			if linfo.IsDir() {
				if err := dstRoot.MkdirAll(rel, 0755); err != nil {
					return err
				}
				if err := walk(rel); err != nil {
					return err
				}
				continue
			}
			if !linfo.Mode().IsRegular() {
				return fmt.Errorf("non-regular file %q is not allowed in skill package", rel)
			}
			fileCount++
			if fileCount > maxSkillFileCount {
				return errors.New("skill exceeds maximum file count")
			}
			if linfo.Size() > maxSkillSingleFileBytes {
				return fmt.Errorf("file %q exceeds size limit", rel)
			}
			totalBytes += linfo.Size()
			if totalBytes > maxSkillTotalCopyBytes {
				return errors.New("skill exceeds total size limit")
			}
			srcFile, err := srcRoot.Open(rel)
			if err != nil {
				return err
			}
			data, readErr := io.ReadAll(io.LimitReader(srcFile, maxSkillSingleFileBytes+1))
			_ = srcFile.Close()
			if readErr != nil {
				return readErr
			}
			if int64(len(data)) > maxSkillSingleFileBytes {
				return fmt.Errorf("file %q exceeds size limit", rel)
			}
			mode := os.FileMode(0644)
			if linfo.Mode()&0111 != 0 {
				mode = 0755
			}
			if err := dstRoot.WriteFile(rel, data, mode); err != nil {
				return err
			}
			copiedFiles[rel] = data
		}
		return nil
	}

	if err := walk(""); err != nil {
		return "", 0, err
	}
	if _, ok := copiedFiles["SKILL.md"]; !ok {
		return "", 0, errors.New("skill package is missing SKILL.md")
	}
	return hashSkillFileMap(copiedFiles), fileCount, nil
}

// updateSkillPureGo refreshes an installed skill in place using its
// .harbor-skill.json source metadata.
func updateSkillPureGo(ctx context.Context, skillDir string) (skillInstallResult, error) {
	skillDir = strings.TrimSpace(skillDir)
	if skillDir == "" {
		return skillInstallResult{}, errors.New("skill directory is required")
	}
	absDir, err := filepath.Abs(expandUserPath(skillDir))
	if err != nil {
		return skillInstallResult{}, err
	}
	meta, err := readSkillSourceMetadata(absDir)
	if err != nil {
		return skillInstallResult{}, fmt.Errorf("skill metadata unavailable (%s): %w", bundledSkillMetadataFile, err)
	}
	if meta.Bundled || meta.Source == bundledSkillSourceID {
		syncRes, syncErr := syncBundledAgentHarborSkill(absDir)
		if syncErr != nil {
			return skillInstallResult{}, syncErr
		}
		updatedMeta, _ := readSkillSourceMetadata(absDir)
		var outMeta skillSourceMetadata
		if updatedMeta != nil {
			outMeta = *updatedMeta
		}
		return skillInstallResult{
			Name:      filepath.Base(absDir),
			Dir:       syncRes.TargetDir,
			SkillFile: filepath.Join(syncRes.TargetDir, "SKILL.md"),
			Action:    "updated",
			Metadata:  outMeta,
		}, nil
	}

	source := strings.TrimSpace(meta.SourceURL)
	if source == "" {
		source = strings.TrimSpace(meta.Source)
	}
	if source == "" {
		return skillInstallResult{}, errors.New("skill metadata has no recorded update source")
	}
	spec := source
	if strings.TrimSpace(meta.Subpath) != "" {
		spec = source + " --skill " + strings.TrimSpace(meta.Subpath)
	}
	res, err := installSkillPureGoInternal(ctx, spec, filepath.Dir(absDir), filepath.Base(absDir), true)
	if err != nil {
		return skillInstallResult{}, err
	}
	res.Action = "updated"
	return res, nil
}

// removeSkillPureGo removes an installed skill directory or symlink with
// os.OpenRoot confinement, refusing arbitrary non-skill directories.
func removeSkillPureGo(skillDir string) error {
	skillDir = strings.TrimSpace(skillDir)
	if skillDir == "" {
		return errors.New("skill directory is required")
	}
	if !filepath.IsAbs(skillDir) {
		return errors.New("skill directory must be an absolute path")
	}
	cleanDir := filepath.Clean(skillDir)
	if cleanDir == string(filepath.Separator) || cleanDir == "." {
		return fmt.Errorf("refusing to remove root path %q", skillDir)
	}
	parentDir := filepath.Dir(cleanDir)
	base := filepath.Base(cleanDir)
	if !isSafeSkillDirName(base) {
		return fmt.Errorf("refusing to remove unsafe skill path %q", skillDir)
	}

	parentRoot, err := os.OpenRoot(parentDir)
	if err != nil {
		return err
	}
	defer parentRoot.Close()

	info, err := parentRoot.Lstat(base)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return parentRoot.Remove(base)
	}
	if !info.IsDir() {
		return fmt.Errorf("%q is not a skill directory", cleanDir)
	}

	childRoot, err := parentRoot.OpenRoot(base)
	if err != nil {
		return err
	}
	_, skillErr := childRoot.Lstat("SKILL.md")
	_, metaErr := childRoot.Lstat(bundledSkillMetadataFile)
	_ = childRoot.Close()
	if skillErr != nil && metaErr != nil {
		return fmt.Errorf("refusing to remove %q: directory does not contain SKILL.md or %s", cleanDir, bundledSkillMetadataFile)
	}

	return parentRoot.RemoveAll(base)
}

func skillIsCodexSystem(s skillEntry) bool {
	sc := strings.ToLower(strings.TrimSpace(s.Scope))
	src := strings.ToLower(strings.TrimSpace(s.Source))
	return sc == "codex-system" || sc == "system" || src == "codex (system)"
}

func skillPluginGroupName(s skillEntry) string {
	sc := strings.ToLower(strings.TrimSpace(s.Scope))
	src := strings.TrimSpace(s.Source)
	srcLower := strings.ToLower(src)
	if strings.HasPrefix(srcLower, "plugin (") && strings.HasSuffix(src, ")") {
		name := strings.TrimSpace(src[len("plugin (") : len(src)-1])
		if name != "" {
			return name
		}
	}
	if strings.HasPrefix(srcLower, "plugin:") {
		name := strings.TrimSpace(src[len("plugin:"):])
		if name != "" {
			return name
		}
	}
	if sc == "codex-plugin" {
		return "plugin"
	}
	return ""
}

func normalizedSkillFileKey(path, canonicalDir string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if strings.TrimSpace(canonicalDir) != "" {
		return filepath.Join(filepath.Clean(canonicalDir), filepath.Base(path))
	}
	return canonicalSkillPath(path)
}

func mergeSkillEntriesV2(local, rpc []skillEntry) []skillEntry {
	if len(rpc) == 0 {
		return local
	}
	merged := append([]skillEntry(nil), local...)
	byID := map[string]int{}
	byPath := map[string]int{}
	byName := map[string][]int{}
	indexEntry := func(idx int, s skillEntry) {
		if s.ID != "" {
			byID[s.ID] = idx
		}
		if s.Path != "" {
			byPath[s.Path] = idx
			if canon := normalizedSkillFileKey(s.Path, s.CanonicalDir); canon != "" {
				byPath[canon] = idx
			}
		}
		if s.CanonicalDir != "" {
			byPath[s.CanonicalDir] = idx
		}
		if s.Name != "" {
			key := strings.ToLower(strings.TrimSpace(s.Name))
			if !slices.Contains(byName[key], idx) {
				byName[key] = append(byName[key], idx)
			}
		}
	}
	for idx, s := range merged {
		indexEntry(idx, s)
	}
	hasClient := func(clients []string, want string) bool {
		for _, c := range clients {
			if strings.EqualFold(c, want) {
				return true
			}
		}
		return false
	}
	isPluginOrSystem := func(s skillEntry) bool {
		return skillPluginGroupName(s) != "" || skillIsCodexSystem(s)
	}
	mergeIntoExisting := func(idx int, r skillEntry) {
		existing := merged[idx]
		existing.Enabled = r.Enabled
		existing.Toggleable = existing.Toggleable || r.Toggleable
		existing.ToggleHint = ""
		existing.Visibility.CodexVisible = true
		existing.Visibility.CodexEnabled = r.Enabled
		existing.Visibility.Summary = formatSkillVisibilitySummary(existing.Visibility, true)
		if !hasClient(existing.Clients, "codex") {
			existing.Clients = append([]string{"codex"}, existing.Clients...)
		}
		if existing.Description == "" {
			existing.Description = r.Description
		}
		if existing.Name == "" {
			existing.Name = r.Name
		}
		if existing.Path == "" {
			existing.Path = r.Path
		}
		existing.Shareable = false
		merged[idx] = existing
		indexEntry(idx, existing)
		if r.ID != "" {
			byID[r.ID] = idx
		}
		if r.Path != "" {
			byPath[r.Path] = idx
			if canon := normalizedSkillFileKey(r.Path, r.CanonicalDir); canon != "" {
				byPath[canon] = idx
			}
		}
		if r.CanonicalDir != "" {
			byPath[r.CanonicalDir] = idx
		}
	}

	for _, r := range rpc {
		pathIdx := -1
		if r.ID != "" {
			if idx, ok := byID[r.ID]; ok {
				pathIdx = idx
			}
		}
		if pathIdx < 0 && r.Path != "" {
			if idx, ok := byPath[r.Path]; ok {
				pathIdx = idx
			} else if canon := normalizedSkillFileKey(r.Path, r.CanonicalDir); canon != "" {
				if idx, ok := byPath[canon]; ok {
					pathIdx = idx
				}
			}
		}
		if pathIdx < 0 && r.CanonicalDir != "" {
			if idx, ok := byPath[r.CanonicalDir]; ok {
				pathIdx = idx
			}
		}
		if pathIdx >= 0 {
			mergeIntoExisting(pathIdx, r)
			continue
		}

		// When an RPC skill does not match by exact ID/Path/CanonicalDir (e.g.
		// Codex bundled/symlink path vs cached plugin path), deduplicate against an
		// existing Codex-visible entry with the same lowercase Name and matching
		// Description, Scope, or plugin/system classification.
		if r.Name != "" {
			nameKey := strings.ToLower(strings.TrimSpace(r.Name))
			if candidates := byName[nameKey]; len(candidates) > 0 {
				matchedCodexIdx := -1
				matchedAGYIdx := -1
				rDesc := strings.TrimSpace(r.Description)
				rScope := strings.TrimSpace(r.Scope)
				for _, idx := range candidates {
					existing := merged[idx]
					codexVisible := existing.Visibility.CodexVisible || hasClient(existing.Clients, "codex")
					if codexVisible {
						eDesc := strings.TrimSpace(existing.Description)
						eScope := strings.TrimSpace(existing.Scope)
						sameDesc := rDesc != "" && eDesc != "" && strings.EqualFold(eDesc, rDesc)
						sameScope := rScope != "" && eScope != "" && strings.EqualFold(eScope, rScope)
						bothPluginOrSys := isPluginOrSystem(existing) && isPluginOrSystem(r)
						if sameDesc || sameScope || bothPluginOrSys {
							matchedCodexIdx = idx
							break
						}
					} else if matchedAGYIdx < 0 && !existing.IsBuiltIn && !existing.Visibility.CodexVisible && existing.Visibility.AGYVisible {
						matchedAGYIdx = idx
					}
				}
				if matchedCodexIdx >= 0 {
					mergeIntoExisting(matchedCodexIdx, r)
					continue
				}
				// If local disk scan only had an AGY-only copy with the same skill name
				// (e.g. ~/.gemini/config/skills/code-review) while Codex actually has its own
				// copy (e.g. from a Codex plugin or system skills), upgrade that row to Codex's
				// authoritative RPC entry while noting AGY also has it installed.
				if matchedAGYIdx >= 0 {
					existing := merged[matchedAGYIdx]
					upgraded := r
					upgraded.Visibility.CodexVisible = true
					upgraded.Visibility.CodexEnabled = r.Enabled
					upgraded.Visibility.AGYVisible = true
					upgraded.Visibility.Summary = formatSkillVisibilitySummary(upgraded.Visibility, true)
					upgraded.Clients = []string{"codex", "agy"}
					upgraded.Shareable = false
					upgraded.ToggleHint = ""
					if upgraded.Description == "" {
						upgraded.Description = existing.Description
					}
					merged[matchedAGYIdx] = upgraded
					indexEntry(matchedAGYIdx, upgraded)
					continue
				}
			}
		}

		merged = append(merged, r)
		indexEntry(len(merged)-1, r)
	}

	// Keep Built-in first and sort remaining skills alphabetically by name.
	builtIn := make([]skillEntry, 0, 1)
	rest := make([]skillEntry, 0, len(merged))
	for _, s := range merged {
		if s.IsBuiltIn {
			builtIn = append(builtIn, s)
		} else {
			rest = append(rest, s)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		li, lj := strings.ToLower(rest[i].Name), strings.ToLower(rest[j].Name)
		if li != lj {
			return li < lj
		}
		return rest[i].CanonicalDir < rest[j].CanonicalDir
	})
	return append(builtIn, rest...)
}
