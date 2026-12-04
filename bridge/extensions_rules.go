package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	rulesFileName    = "AGENTS.md"
	rulesOverride    = "AGENTS.override.md"
	rulesKindRule    = "Rule"
	rulesKindAgent   = "Agent"
	rulesPreviewSize = 8 * 1024
)

type rulesSnapshot struct {
	Scope    extensionScope      `json:"scope"`
	Entries  []rulesEntry        `json:"entries"`
	Warnings []string            `json:"warnings,omitempty"`
	Targets  []rulesCreateTarget `json:"-"`
}

type rulesEntry struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Source   string `json:"source"`
	Path     string `json:"path"`
	Exists   bool   `json:"exists"`
	Priority string `json:"priority,omitempty"`
	Preview  string `json:"-"`

	location rulesLocation
	file     string
}

type rulesLocation struct {
	root, dir, source string
}

type rulesCreateTarget struct {
	location rulesLocation
	suffix   string
}

var rulesAgentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
var rulesAgentFrontmatter = regexp.MustCompile(`(?ms)\A---[ \t]*\r?\n(.*?)^---[ \t]*\r?$`)
var rulesAgentNameLine = regexp.MustCompile(`(?m)^name[ \t]*:[ \t]*(?:"([^"\r\n]*)"|'([^'\r\n]*)'|([^"'# \t\r\n][^\r\n]*?))(?:[ \t]+#[^\r\n]*)?[ \t]*\r?$`)

func (t rulesCreateTarget) label() string {
	kind := rulesKindRule
	if t.suffix != "" {
		kind = rulesKindAgent
	}
	return kind + " · " + t.location.source
}

func (t rulesCreateTarget) file(name string) (string, error) {
	file := rulesFileName
	if t.suffix != "" {
		if !rulesAgentName.MatchString(name) {
			return "", fmt.Errorf("enter an agent name using letters, digits, hyphens or underscores")
		}
		file = name + t.suffix
	}
	return filepath.Join(t.location.dir, file), nil
}

// Follow the selected directory's ancestors only, stopping at the first Git
// marker. A linked worktree has a .git file at its own root.
func rulesProjectDirs(project string) ([]string, error) {
	if project == "" {
		return nil, nil
	}
	dir, err := checkDirectory(project)
	if err != nil {
		return nil, err
	}
	dirs := []string{dir}
	for {
		info, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			return dirs, nil
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dirs[:1], nil
		}
		dir = parent
		dirs = append(dirs, dir)
	}
}

func rulesAGYLocation(home, dir string) (rulesLocation, error) {
	if dir == "" {
		return rulesLocation{}, fmt.Errorf("Antigravity configuration directory is unavailable")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return rulesLocation{}, err
	}
	if rel, err := filepath.Rel(home, dir); err == nil && filepath.IsLocal(rel) {
		return rulesLocation{home, rel, "Personal · AGY config"}, nil
	}
	// An explicit config override may be outside HOME and may not exist yet.
	base := filepath.Dir(dir)
	for {
		if _, err := os.Stat(base); !os.IsNotExist(err) {
			break
		}
		base = filepath.Dir(base)
	}
	rel, err := filepath.Rel(base, dir)
	return rulesLocation{base, rel, "Personal · AGY config"}, err
}

func (s *rulesSnapshot) warn(err error) {
	if !os.IsNotExist(err) {
		s.Warnings = append(s.Warnings, err.Error())
	}
}

func (s *rulesSnapshot) add(entry rulesEntry) {
	for _, existing := range s.Entries {
		if entry.Path == existing.Path {
			return
		}
	}
	s.Entries = append(s.Entries, entry)
}

func readRulesEntry(loc rulesLocation, file, kind, name string, root *os.Root, preview bool) (rulesEntry, error) {
	file = filepath.Join(loc.dir, file)
	entry := rulesEntry{
		Name: name, Kind: kind, Source: loc.source, Path: filepath.Join(loc.root, file),
		location: loc, file: file,
	}
	info, err := root.Stat(file)
	if err != nil {
		return entry, err
	}
	if !info.Mode().IsRegular() {
		return entry, fmt.Errorf("%s is not a regular file", entry.Path)
	}
	entry.Exists = true
	if name == rulesOverride && info.Size() > 0 {
		entry.Priority = "Override active"
	}
	if preview {
		f, err := root.Open(file)
		if err != nil {
			return entry, err
		}
		defer f.Close()
		ext := filepath.Ext(file)
		limit := rulesPreviewSize
		if kind == rulesKindAgent && ext == ".toml" {
			limit = 1 << 20
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
		entry.Preview = strings.ToValidUTF8(string(data[:min(len(data), rulesPreviewSize)]), "�")
		if len(data) > rulesPreviewSize {
			entry.Preview += "\n…"
		}
		if err == nil && kind == rulesKindAgent && (ext != ".toml" || len(data) <= limit) {
			if declared := rulesDeclaredAgentName(data, ext); declared != "" {
				entry.Name = declared
			}
		}
		return entry, err
	}
	return entry, nil
}

func rulesDeclaredAgentName(data []byte, ext string) string {
	if ext != ".toml" {
		frontmatter := rulesAgentFrontmatter.FindSubmatch(data)
		if frontmatter != nil {
			if match := rulesAgentNameLine.FindStringSubmatch(string(frontmatter[1])); match != nil {
				return strings.TrimSpace(match[1] + match[2] + match[3])
			}
		}
		return ""
	}
	var agent struct {
		Name string `toml:"name"`
	}
	if _, err := toml.Decode(string(data), &agent); err != nil {
		return ""
	}
	return strings.TrimSpace(agent.Name)
}

func (s *rulesSnapshot) scanRules(loc rulesLocation, codex, offerMissing, showMissing, preview bool) bool {
	root, err := os.OpenRoot(loc.root)
	if err != nil {
		s.warn(err)
		return false
	}
	defer root.Close()
	entry, err := readRulesEntry(loc, rulesFileName, rulesKindRule, rulesFileName, root, preview)
	missing := os.IsNotExist(err) && !entry.Exists
	if err != nil {
		s.warn(err)
	}
	if missing && offerMissing {
		s.Targets = append(s.Targets, rulesCreateTarget{location: loc})
	}
	if codex {
		override, err := readRulesEntry(loc, rulesOverride, rulesKindRule, rulesOverride, root, preview)
		if err != nil {
			s.warn(err)
		}
		if override.Exists {
			if override.Priority == "" {
				override.Priority = "Override empty"
			}
			entry.Priority = "Shadowed"
			s.add(override)
		}
	}
	if entry.Exists || (missing && showMissing) {
		s.add(entry)
	}
	return entry.Exists
}

func (s *rulesSnapshot) scanAgents(loc rulesLocation, codex, offerCreate, preview bool) {
	ext, suffix := ".md", "/agent.md"
	if codex {
		ext, suffix = ".toml", ".toml"
	}
	root, err := os.OpenRoot(loc.root)
	if err != nil {
		s.warn(err)
		return
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), loc.dir)
	if err != nil && !os.IsNotExist(err) {
		s.warn(err)
		return
	}
	if offerCreate {
		s.Targets = append(s.Targets, rulesCreateTarget{location: loc, suffix: suffix})
	}
	for _, file := range files {
		path, name := file.Name(), file.Name()
		switch {
		case !codex && file.IsDir():
			path = filepath.Join(path, "agent.md")
		case !file.IsDir() && strings.HasSuffix(path, ext):
			name = strings.TrimSuffix(path, ext)
		default:
			continue
		}
		entry, err := readRulesEntry(loc, path, rulesKindAgent, name, root, preview)
		if err != nil {
			s.warn(err)
		}
		if entry.Exists {
			s.add(entry)
		}
	}
}

func (h harborService) InspectRulesV2(ctx context.Context, scope extensionScope) (rulesSnapshot, error) {
	return h.inspectRules(ctx, scope, true)
}

func (h harborService) inspectRules(ctx context.Context, scope extensionScope, preview bool) (rulesSnapshot, error) {
	var snap rulesSnapshot
	err := h.withRulesInventory(ctx, scope, profileInspect, preview, func(result rulesSnapshot) error {
		snap = result
		return nil
	})
	return snap, err
}

func (h harborService) withRulesInventory(ctx context.Context, scope extensionScope, op profileClientOperation, preview bool, use func(rulesSnapshot) error) error {
	scope = normalizeExtensionScope(scope)
	scan := func(codexHome string) error {
		snap, err := h.scanRulesScope(scope, codexHome, preview)
		if err != nil {
			return err
		}
		return use(snap)
	}
	if scope.EnvKind != extEnvCodex {
		return scan("")
	}
	binding, err := requireCodexScopeBinding(scope)
	if err != nil {
		return err
	}
	return h.WithProfileClient(ctx, profileClientRequest{Binding: binding}, op, func(pScope profileClientScope) error {
		if err := scan(pScope.Environment.Home); err != nil {
			return err
		}
		if op == profileConfig {
			return validateIsolatedProfileAfterWrite(pScope.Environment)
		}
		return nil
	})
}

func (h harborService) scanRulesScope(scope extensionScope, codexHome string, preview bool) (rulesSnapshot, error) {
	snap := rulesSnapshot{Scope: scope, Entries: []rulesEntry{}}
	dirs, err := rulesProjectDirs(scope.ProjectDir)
	if err != nil {
		return snap, err
	}
	codex := scope.EnvKind == extEnvCodex
	switch scope.EnvKind {
	case extEnvCodex:
		snap.scanRules(rulesLocation{codexHome, ".", "Personal"}, true, true, true, preview)
		snap.scanAgents(rulesLocation{codexHome, "agents", "Personal"}, true, true, preview)
	case extEnvAGY:
		_, home, _, config, err := h.resolveNonCodexScopeEnv(scope)
		if err != nil {
			return snap, err
		}
		loc, err := rulesAGYLocation(home, config)
		if err != nil {
			return snap, err
		}
		legacy := snap.scanRules(rulesLocation{home, ".gemini", "Personal · ~/.gemini"}, false, false, false, preview)
		snap.scanRules(loc, false, true, !legacy, preview)
		loc.dir = filepath.Join(loc.dir, "agents")
		snap.scanAgents(loc, false, true, preview)
	}
	for i, dir := range dirs {
		root := dirs[len(dirs)-1]
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return snap, err
		}
		source := "Project · " + rel
		snap.scanRules(rulesLocation{root, rel, source}, codex, i == 0, i == 0, preview)
		switch scope.EnvKind {
		case extEnvCodex:
			snap.scanAgents(rulesLocation{root, filepath.Join(rel, ".codex/agents"), source}, true, i == 0, preview)
		case extEnvAGY:
			snap.scanAgents(rulesLocation{root, filepath.Join(rel, ".agents/agents"), source}, false, i == 0, preview)
		}
	}
	return snap, nil
}

func (h harborService) CreateRulesV2(ctx context.Context, scope extensionScope, target rulesCreateTarget, name string) (string, error) {
	var path string
	err := h.withRulesInventory(ctx, scope, profileConfig, false, func(snap rulesSnapshot) error {
		if !slices.Contains(snap.Targets, target) {
			return fmt.Errorf("creation target is unavailable in this scope")
		}
		var err error
		path, err = target.create(name)
		return err
	})
	return path, err
}

func (target rulesCreateTarget) create(name string) (string, error) {
	file, err := target.file(name)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(target.location.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return "", err
	}
	content := "# Instructions\n"
	switch target.suffix {
	case ".toml":
		content = fmt.Sprintf("name = %q\ndescription = \"Describe this agent.\"\ndeveloper_instructions = \"Describe what this agent should do.\"\n", name)
	case "/agent.md":
		content = fmt.Sprintf("---\nname: %q\ndescription: Describe this agent.\n---\n\n# Instructions\n\nDescribe what this agent should do.\n", name)
	}
	f, err := root.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := io.WriteString(f, content)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = root.Remove(file)
		if writeErr != nil {
			return "", writeErr
		}
		return "", closeErr
	}
	return filepath.Join(target.location.root, file), nil
}

func (h harborService) prepareRulesEditorPath(ctx context.Context, scope extensionScope, path string) (string, error) {
	var resolved string
	err := h.withRulesInventory(ctx, scope, profileConfig, false, func(snap rulesSnapshot) error {
		for _, entry := range snap.Entries {
			if entry.Path != path {
				continue
			}
			if entry.Exists {
				var err error
				resolved, err = filepath.EvalSymlinks(path)
				if err != nil {
					return err
				}
				base, err := filepath.EvalSymlinks(entry.location.root)
				if err != nil {
					return err
				}
				rel, err := filepath.Rel(base, resolved)
				if err != nil || !filepath.IsLocal(rel) {
					return fmt.Errorf("editor path is outside %s", base)
				}
				return nil
			}
			root, err := os.OpenRoot(entry.location.root)
			if err != nil {
				return err
			}
			defer root.Close()
			resolved = path
			return root.MkdirAll(filepath.Dir(entry.file), 0700)
		}
		return fmt.Errorf("select a rule or custom agent in this scope to edit")
	})
	if err != nil {
		return "", err
	}
	return resolved, nil
}
