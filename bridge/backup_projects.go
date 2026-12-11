package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

func backupWithin(path, root string) bool {
	if path == root || strings.HasPrefix(path, strings.TrimRight(root, "/")+"/") {
		return true
	}
	// macOS supports case-insensitive volumes, including the default APFS
	// format. Treat case aliases conservatively in path exclusion checks.
	return runtime.GOOS == "darwin" && (strings.EqualFold(path, root) ||
		len(path) > len(root) && path[len(root)] == '/' && strings.EqualFold(path[:len(root)], root))
}

type backupPaths []string

func (paths backupPaths) contains(path string) bool {
	return slices.ContainsFunc(paths, func(root string) bool { return backupWithin(path, root) })
}

func (paths backupPaths) overlaps(path string) bool {
	return paths.contains(path) || slices.ContainsFunc(paths, func(root string) bool { return backupWithin(root, path) })
}

func (paths *backupPaths) add(path string) {
	if !filepath.IsAbs(path) {
		return
	}
	path = filepath.Clean(path)
	if !slices.Contains(*paths, path) {
		*paths = append(*paths, path)
	}
	if target, err := filepath.EvalSymlinks(path); err == nil && !slices.Contains(*paths, target) {
		*paths = append(*paths, target)
	}
}

func backupSecretPaths(root string, cfg backupConfig) backupPaths {
	var paths backupPaths
	if !isRemoteBackupRepository(cfg.Repository) {
		paths.add(cfg.Repository)
	}
	for _, path := range []string{backupPasswordPath(root, cfg.PasswordFile), cfg.RcloneConfig, backupRepoKeyPath(root), backupBackendEnvPath(root)} {
		paths.add(path)
	}
	if strings.HasPrefix(cfg.Repository, "rclone:") && cfg.RcloneConfig == "" {
		if home, _ := os.UserHomeDir(); home != "" {
			paths.add(filepath.Join(home, ".config", "rclone", "rclone.conf"))
			paths.add(filepath.Join(home, ".rclone.conf"))
		}
		if config, _ := os.UserConfigDir(); config != "" {
			paths.add(filepath.Join(config, "rclone", "rclone.conf"))
		}
		paths.add(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "rclone", "rclone.conf"))
		if rclone := backupTool(root, "rclone", true); rclone.Available {
			paths.add(filepath.Join(filepath.Dir(rclone.Path), "rclone.conf"))
		}
	}
	return paths
}

func collectBackupProjects(ctx context.Context, root string, cfg backupConfig, protected backupPaths, sessions workspaceSessionRows, m *backupManifest, stage string, includeFiles bool, overwrites []restoreOverlay) error {
	roots := slices.Clone(cfg.ExtraProjectDirs)
	bindings := make(workspaceProjectBindings)
	projectRoots := sessions.projects.rootsByID()
	for _, session := range sessions.records {
		path := session.WorkingDirectory
		if session.ProjectID != "" {
			path = projectRoots[session.ProjectID]
			if path == "" || !restoreContains(path, session.WorkingDirectory) {
				return fmt.Errorf("session %s has an inconsistent workspace project binding", session.ID)
			}
			bindings[path] = session.ProjectID
		}
		if path != "" {
			roots = append(roots, path)
		}
	}
	requiredFiles, requiredDirs := map[string]bool{}, map[string]bool{}
	for _, overlay := range overwrites {
		roots = append(roots, overlay.target)
		for _, entry := range overlay.entries {
			if entry.mode.IsDir() {
				continue
			}
			path := filepath.Join(overlay.target, entry.rel)
			if _, err := os.Lstat(path); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return err
			}
			requiredFiles[path] = true
			for dir := filepath.Dir(path); dir != filepath.Dir(dir) && !requiredDirs[dir]; dir = filepath.Dir(dir) {
				requiredDirs[dir] = true
			}
		}
	}
	slices.Sort(roots)
	var excluded, broad backupPaths
	for _, path := range cfg.ExcludedProjectDirs {
		excluded.add(path)
	}
	for _, path := range []string{"/", "/Users", "/home", "/tmp", "/private/tmp", "/var", "/etc", "/usr", "/opt", "/Volumes", "/mnt", m.SourceHomeDir} {
		broad.add(path)
	}
	var visited backupPaths
	for _, path := range slices.Compact(roots) {
		if err := ctx.Err(); err != nil {
			return err
		}
		var reason string
		switch {
		case excluded.contains(path):
			reason = "excluded by backup configuration"
		case protected.overlaps(path):
			reason = "overlaps a protected path"
		case slices.ContainsFunc(broad, func(root string) bool { return backupWithin(path, root) && backupWithin(root, path) }):
			reason = "project root is too broad"
		case visited.contains(path):
			continue
		default:
			if err := restoreCheckPath(path); err != nil {
				reason = "project must be an accessible absolute directory without symlink components"
			}
		}
		if reason != "" {
			if includeFiles {
				m.SkippedProjects = append(m.SkippedProjects, backupSkippedProject{Path: path, Reason: reason})
			}
			continue
		}

		visited = append(visited, path)
		id := sessions.projects[path]
		if id == "" {
			if sessions.set == "" {
				// Workspaces still using the JSON Session store have no
				// project table. The checkpoint carries its IDs on restore.
				digest := sha256.Sum256([]byte(m.SourceWorkspaceID + "\x00" + path))
				id = fmt.Sprintf("%x", digest[:16])
			} else {
				err := writeWorkspaceState(root, func(tx *sql.Tx) error {
					var err error
					id, err = ensureWorkspaceProjectID(tx, sessions.set, path, false)
					return err
				})
				if err != nil {
					return err
				}
			}
		}
		bindings[path] = id
		if !includeFiles {
			continue
		}
		dir, _, _, err := openVerifiedDirectory(path, false)
		if err != nil {
			m.SkippedProjects = append(m.SkippedProjects, backupSkippedProject{Path: path,
				Reason: "project must be an accessible absolute directory without symlink components"})
			continue
		}
		err = stageBackupProject(ctx, cfg, protected, excluded, m, stage, path, id, dir, requiredFiles, requiredDirs)
		dir.Close()
		if err != nil {
			return err
		}
	}
	if len(requiredFiles) != 0 {
		return fmt.Errorf("cannot back up project file before overwrite: %s", slices.Sorted(maps.Keys(requiredFiles))[0])
	}
	if len(bindings) != 0 {
		m.ProjectBindings = bindings
	}
	return validateWorkspaceProjectBindings(*m)
}

func stageBackupProject(ctx context.Context, cfg backupConfig, protected, excluded backupPaths, m *backupManifest, stage, path, id string, dir *os.File, requiredFiles, requiredDirs map[string]bool) error {
	project := backupProjectManifest{ID: id, OriginalPath: path}
	if gitInfo, err := os.Lstat(filepath.Join(path, ".git")); err == nil &&
		!excluded.contains(filepath.Join(path, ".git")) && (gitInfo.IsDir() || gitInfo.Mode().IsRegular()) {
		project.LinkedGitWorktree = gitInfo.Mode().IsRegular()
		if project.LinkedGitWorktree {
			m.Warnings = append(m.Warnings, fmt.Sprintf("%s is a linked Git worktree; its external Git metadata is outside the backup", path))
		}
		project.GitHead = backupGitHead(ctx, path)
	}
	dest := filepath.Join(stage, project.ID)
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	walker := backupProjectWalker{ctx: ctx, cfg: cfg, protected: protected, excluded: excluded, stage: dest, project: &project,
		requiredFiles: requiredFiles, requiredDirs: requiredDirs}
	if err := walker.walk(dir, backupProjectRules{}); err != nil {
		return err
	}
	m.Projects = append(m.Projects, project)
	return nil
}

func backupGitHead(ctx context.Context, path string) string {
	git, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	cmd := backupChildCommand(ctx, git, "-C", path, "rev-parse", "--verify", "HEAD")
	cmd.Env = slices.DeleteFunc(cmd.Env, func(v string) bool { return strings.HasPrefix(v, "GIT_") })
	var head string
	if out, err := cmd.Output(); err == nil {
		head = strings.TrimSpace(string(out))
		if len(head) != 40 && len(head) != 64 || strings.ContainsFunc(head, func(c rune) bool { return !strings.ContainsRune("0123456789abcdef", c) }) {
			return ""
		}
	}
	return head
}

var backupBuildDirs = []string{
	"node_modules", ".venv", "venv", "__pycache__", "target", "dist", "build",
	".next", ".nuxt", "turbo", ".cache", ".gradle", ".terraform", ".tox", "pytest_cache", "mypy_cache",
}

type backupProjectWalker struct {
	ctx                         context.Context
	cfg                         backupConfig
	protected, excluded         backupPaths
	stage                       string
	project                     *backupProjectManifest
	requiredFiles, requiredDirs map[string]bool
}

type backupProjectRules struct {
	git, ignore, include      []backupIgnoreRule
	gitIgnored, harborIgnored bool
	included                  bool
}

func (w backupProjectWalker) walk(source *os.File, rules backupProjectRules) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	dir := source.Name()
	entries, err := source.ReadDir(-1)
	if err != nil {
		return err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	if len(entries) == 0 && dir != w.project.OriginalPath && !rules.gitIgnored && !rules.harborIgnored {
		rel, _ := filepath.Rel(w.project.OriginalPath, dir)
		w.project.EmptyDirs = append(w.project.EmptyDirs, rel)
	}
	for _, rulesFile := range []struct {
		name  string
		rules *[]backupIgnoreRule
	}{
		{".gitignore", &rules.git}, {".harbor-backup-ignore", &rules.ignore}, {".harbor-backup-include", &rules.include},
	} {
		path := filepath.Join(dir, rulesFile.name)
		if rulesFile.name == ".gitignore" && !w.cfg.RespectGitignore || w.protected.contains(path) || w.excluded.contains(path) {
			continue
		}
		local, err := readBackupIgnoreRules(source, path)
		if err != nil {
			return err
		}
		if len(local) != 0 {
			*rulesFile.rules = append(slices.Clone(*rulesFile.rules), local...)
		}
	}
	gitRoot := filepath.Join(w.project.OriginalPath, ".git")
	for _, entry := range entries {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		path := filepath.Join(dir, name)
		if w.protected.contains(path) || w.excluded.contains(path) {
			continue
		}
		if path == gitRoot && w.project.LinkedGitWorktree {
			continue
		}
		isDir := entry.IsDir()
		gitIgnored := rules.gitIgnored || backupRuleMatches(rules.git, path, isDir)
		harborIgnored := rules.harborIgnored || backupRuleMatches(rules.ignore, path, isDir)
		included, explicit := backupRuleDecision(rules.include, path, isDir)
		if !explicit {
			included = rules.included
		}
		if backupWithin(path, gitRoot) {
			gitIgnored = false
		}
		if isDir && path == gitRoot {
			harborIgnored = false
		}
		if isDir {
			if !w.requiredDirs[path] && (slices.Contains(backupBuildDirs, name) || (gitIgnored || harborIgnored) && len(rules.include) == 0) {
				continue
			}
			nested := rules
			nested.gitIgnored, nested.harborIgnored = gitIgnored, harborIgnored
			nested.included = included
			child, err := openBackupProjectEntry(source, path, unix.O_DIRECTORY)
			if err != nil {
				return err
			}
			err = w.walk(child, nested)
			child.Close()
			if err != nil {
				return err
			}
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		regular := info.Mode().IsRegular()
		if !regular && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		// Include rules can opt in files ignored by either policy, including
		// dotenv files. The path guard, link checks and size limit still apply.
		dotenv := name == ".env" || strings.HasPrefix(name, ".env.")
		required := w.requiredFiles[path]
		if !required && (gitIgnored || harborIgnored || dotenv) && (!regular || !included) {
			continue
		}
		if regular && !required && w.cfg.MaxFileSizeMB > 0 && (info.Size()-1)/(1024*1024) >= int64(w.cfg.MaxFileSizeMB) {
			rel, _ := filepath.Rel(w.project.OriginalPath, path)
			w.project.SkippedLargeFiles = append(w.project.SkippedLargeFiles, rel)
			continue
		}
		rel, _ := filepath.Rel(w.project.OriginalPath, path)
		target := filepath.Join(w.stage, rel)
		if regular {
			if err := stageBackupProjectFile(w.ctx, source, path, target, info); err != nil {
				return err
			}
			w.project.TotalBytes += info.Size()
		} else {
			link, err := readBackupProjectLink(source, path)
			if err != nil {
				return err
			}
			if !w.internalLink(path, link) {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err := os.Symlink(link, target); err != nil {
				return err
			}
		}
		w.project.FileCount++
		delete(w.requiredFiles, path)
	}
	return nil
}

func openBackupProjectEntry(dir *os.File, path string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), filepath.Base(path), flags|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func stageBackupProjectFile(ctx context.Context, dir *os.File, source, target string, approved os.FileInfo) error {
	f, err := openBackupProjectEntry(dir, source, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || !os.SameFile(approved, info) || !sameBackupProjectFile(approved, info) {
		return fmt.Errorf("project file changed while staging: %s", source)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	// The stage must own its bytes while restic reads it, even when the live
	// project and stage share a filesystem.
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, backupContextReader{ctx: ctx, Reader: f}, info.Size())
	if errors.Is(err, io.EOF) {
		err = fmt.Errorf("project file changed while staging: %s", source)
	}
	if err == nil {
		after, statErr := f.Stat()
		err = statErr
		if err == nil && !sameBackupProjectFile(info, after) {
			err = fmt.Errorf("project file changed while staging: %s", source)
		}
	}
	if err == nil {
		err = out.Chmod(info.Mode().Perm())
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Chtimes(target, info.ModTime(), info.ModTime())
}

func sameBackupProjectFile(before, after os.FileInfo) bool {
	return before.Size() == after.Size() && before.Mode() == after.Mode() && before.ModTime().Equal(after.ModTime())
}

func readBackupProjectLink(dir *os.File, path string) (string, error) {
	for size := 256; ; size *= 2 {
		buf := make([]byte, size)
		n, err := unix.Readlinkat(int(dir.Fd()), filepath.Base(path), buf)
		if err != nil {
			return "", &os.PathError{Op: "readlink", Path: path, Err: err}
		}
		if n < len(buf) {
			return string(buf[:n]), nil
		}
	}
}

func (w backupProjectWalker) internalLink(path, link string) bool {
	if filepath.IsAbs(link) {
		return false
	}
	target := filepath.Clean(filepath.Join(filepath.Dir(path), link))
	if !backupWithin(target, w.project.OriginalPath) || w.protected.contains(target) || w.excluded.contains(target) {
		return false
	}
	// EvalSymlinks must see the original components, including any ".."
	// after a symlink. Join would simplify them before resolution.
	target, err := filepath.EvalSymlinks(filepath.Dir(path) + "/" + link)
	return err == nil && backupWithin(target, w.project.OriginalPath) && !w.protected.contains(target) && !w.excluded.contains(target)
}

type backupIgnoreRule struct {
	base     string
	match    *regexp.Regexp
	basename bool
	dirs     bool
	negate   bool
}

func readBackupIgnoreRules(dir *os.File, path string) ([]backupIgnoreRule, error) {
	var before unix.Stat_t
	err := unix.Fstatat(int(dir.Fd()), filepath.Base(path), &before, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) || err == nil && before.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, nil
	}
	if err != nil {
		return nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	f, err := openBackupProjectEntry(dir, path, 0)
	if os.IsNotExist(err) || errors.Is(err, unix.ELOOP) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, err
	}
	var rules []backupIgnoreRule
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		for strings.HasSuffix(line, " ") {
			prefix := strings.TrimRight(line[:len(line)-1], "\\")
			if (len(line)-1-len(prefix))%2 != 0 {
				break
			}
			line = line[:len(line)-1]
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pattern, negate := strings.CutPrefix(line, "!")
		dirs := strings.HasSuffix(pattern, "/")
		pattern = strings.TrimSuffix(pattern, "/")
		anchored := strings.HasPrefix(pattern, "/")
		pattern = strings.TrimPrefix(pattern, "/")
		if pattern == "" {
			continue
		}
		match, err := regexp.Compile("^" + backupGlobRegex(pattern) + "$")
		if err == nil {
			rules = append(rules, backupIgnoreRule{
				base: filepath.Dir(path), match: match, basename: !anchored && !strings.Contains(pattern, "/"), dirs: dirs, negate: negate,
			})
		}
	}
	return rules, scanner.Err()
}

func backupRuleMatches(rules []backupIgnoreRule, path string, dir bool) bool {
	matched, _ := backupRuleDecision(rules, path, dir)
	return matched
}

func backupRuleDecision(rules []backupIgnoreRule, path string, dir bool) (matched, explicit bool) {
	for _, rule := range rules {
		if rule.dirs && !dir {
			continue
		}
		rel := strings.TrimPrefix(path, rule.base+"/")
		if rel == path {
			continue
		}
		if rule.basename {
			rel = filepath.Base(rel)
		}
		if rule.match.MatchString(rel) {
			matched, explicit = !rule.negate, true
		}
	}
	return matched, explicit
}

// Git's ** only crosses slashes when it occupies an entire path component.
// Ordinary wildcards and bracket expressions stay within one component.
func backupGlobRegex(pattern string) string {
	var expression strings.Builder
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			if i+1 < len(pattern) {
				i++
			}
			expression.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		case '*':
			end := i + 1
			for end < len(pattern) && pattern[end] == '*' {
				end++
			}
			switch {
			case end-i > 1 && (i == 0 || pattern[i-1] == '/') && end == len(pattern):
				expression.WriteString("(?s:.*)")
			case end-i > 1 && (i == 0 || pattern[i-1] == '/') && pattern[end] == '/':
				expression.WriteString("(?s:.*/)?")
				end++
			default:
				expression.WriteString("[^/]*")
			}
			i = end - 1
		case '?':
			expression.WriteString("[^/]")
		case '[':
			// RE2 supports POSIX character classes as used by Git wildmatch.
			end := i + 1
			if end < len(pattern) && (pattern[end] == '!' || pattern[end] == '^') {
				end++
			}
			if end < len(pattern) && pattern[end] == ']' {
				end++
			}
			for end < len(pattern) && pattern[end] != ']' {
				if strings.HasPrefix(pattern[end:], "[:") {
					if n := strings.Index(pattern[end+2:], ":]"); n >= 0 {
						end += n + 4
						continue
					}
				}
				end++
			}
			if end == len(pattern) {
				expression.WriteString(`\[`)
				continue
			}
			class := pattern[i+1 : end]
			if strings.HasPrefix(class, "!") || strings.HasPrefix(class, "^") {
				class = "^/" + class[1:]
			}
			expression.WriteString("[" + class + "]")
			i = end
		default:
			expression.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	return expression.String()
}
