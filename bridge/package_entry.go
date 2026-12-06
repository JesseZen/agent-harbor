package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type packageEntry struct {
	selector string
	versions string
	suffix   string
	marker   bool
}

var packageVersionName = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func (p packageEntry) ownsVersion(path string) bool {
	relative, err := filepath.Rel(p.versions, path)
	if p.selector == "" || err != nil || filepath.Clean(path) != path {
		return false
	}
	version, _, _ := strings.Cut(relative, string(filepath.Separator))
	return version != "." && version != ".." && packageVersionName.MatchString(version) && relative == filepath.Join(version, p.suffix)
}

func regularContent(path, content string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(content)) {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && string(data) == content
}

func packageEntryFor(executable string) (packageEntry, error) {
	p := packageEntryLayout(executable)
	if p.selector != "" {
		if err := p.verify(executable); err != nil {
			return packageEntry{}, err
		}
	}
	return p, nil
}

func packageEntryLayout(executable string) packageEntry {
	dir := filepath.Dir(executable)
	versions := filepath.Dir(dir)
	root := filepath.Dir(versions)
	switch {
	case filepath.Base(versions) == "releases" && regularContent(filepath.Join(root, ".agent-harbor-distribution"), "agent-harbor-distribution-v1\n"):
		return packageEntry{filepath.Join(root, "current", "agent-harbor"), versions, "agent-harbor", true}
	case filepath.Base(dir) == "libexec" && filepath.Base(root) == "agent-harbor" && filepath.Base(filepath.Dir(root)) == "Cellar":
		prefix := filepath.Dir(filepath.Dir(root))
		return packageEntry{filepath.Join(prefix, "opt", "agent-harbor", "libexec", "agent-harbor"), root, filepath.Join("libexec", "agent-harbor"), false}
	default:
		return packageEntry{}
	}
}

// Direct package commands bypass the workspace launcher. Commands validate
// the inherited path when they need to execute Herdr.
func normalizeHerdrBinPath() {
	inherited := os.Getenv("HERDR_BIN_PATH")
	if !filepath.IsAbs(inherited) {
		return
	}
	executable, err := runningExecutable()
	if err != nil {
		return
	}
	if sibling := packagedHerdrReplacement(executable, inherited); sibling != "" {
		_ = os.Setenv("HERDR_BIN_PATH", sibling)
	}
}

func packagedHerdr(executable string) (packageEntry, string) {
	entry := packageEntryLayout(executable)
	dir := filepath.Dir(executable)
	if !entry.ownsVersion(executable) || entry.marker && !hasPackageMarker(dir) {
		return packageEntry{}, ""
	}
	entry.suffix = filepath.Join(filepath.Dir(entry.suffix), "herdr")
	return entry, filepath.Join(dir, "herdr")
}

func packagedHerdrReplacement(executable, inherited string) string {
	entry, sibling := packagedHerdr(executable)
	if sibling == "" || inherited == sibling {
		return ""
	}
	// Match the existing versions root by identity. The version directory
	// below it may already have been removed by package cleanup.
	old := entry
	old.versions = filepath.Dir(filepath.Dir(inherited))
	if filepath.Dir(entry.suffix) == "libexec" {
		old.versions = filepath.Dir(old.versions)
	}
	if !old.ownsVersion(inherited) || !samePackageDirectory(old.versions, entry.versions) ||
		samePackageDirectory(filepath.Dir(inherited), filepath.Dir(sibling)) {
		return ""
	}
	if info, err := os.Lstat(inherited); !os.IsNotExist(err) && (err != nil || !info.Mode().IsRegular()) {
		return ""
	}
	for dir := filepath.Dir(inherited); dir != old.versions; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(dir); !os.IsNotExist(err) && (err != nil || !info.IsDir()) {
			return ""
		}
	}
	if info, err := os.Lstat(sibling); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	if _, err := exec.LookPath(sibling); err != nil {
		return ""
	}
	return sibling
}

func samePackageDirectory(left, right string) bool {
	a, err := os.Stat(left)
	if err != nil || !a.IsDir() {
		return false
	}
	b, err := os.Stat(right)
	return err == nil && os.SameFile(a, b)
}

func validateHerdrBinPath(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("HERDR_BIN_PATH %q must be an absolute executable path", path)
	}
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		// The bundled sibling must be a regular file, including when the
		// inherited spelling reaches that same link through a directory alias.
		if executable, exeErr := runningExecutable(); exeErr == nil {
			if _, sibling := packagedHerdr(executable); sibling != "" {
				if bundled, statErr := os.Lstat(sibling); statErr == nil && os.SameFile(info, bundled) {
					return fmt.Errorf("HERDR_BIN_PATH %q: bundled Herdr must be a regular file, not a symlink", path)
				}
			}
		}
		info, err = os.Stat(path)
	}
	if err != nil {
		return fmt.Errorf("HERDR_BIN_PATH %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("HERDR_BIN_PATH %q must be a regular executable file", path)
	}
	if _, err := exec.LookPath(path); err != nil {
		return fmt.Errorf("HERDR_BIN_PATH %q: %w", path, err)
	}
	return nil
}

func hasPackageMarker(dir string) bool {
	return regularContent(filepath.Join(dir, ".agent-harbor-package"), "agent-harbor-package-v1\n")
}

func (p packageEntry) verify(executable string) error {
	selectorDir := filepath.Dir(p.selector)
	if !p.marker {
		selectorDir = filepath.Dir(selectorDir)
	}
	if _, err := os.Readlink(selectorDir); err != nil {
		return errors.New("package current or opt must be an installation symlink")
	}
	selectedDir, err := filepath.EvalSymlinks(selectorDir)
	if err != nil || filepath.Dir(selectedDir) != p.versions || !p.ownsVersion(executable) || executable != filepath.Join(selectedDir, p.suffix) {
		return errors.New("package current or opt does not select this Harbor installation")
	}
	if p.marker && !hasPackageMarker(selectedDir) {
		return errors.New("package current lacks the Harbor package ownership marker")
	}
	leafDir := filepath.Dir(executable)
	if real, err := filepath.EvalSymlinks(leafDir); err != nil || real != leafDir {
		return errors.New("package executable directory is redirected")
	}
	for _, name := range []string{"agent-harbor", "herdr", "magpie"} {
		info, err := os.Lstat(filepath.Join(leafDir, name))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("package companion %s is missing or redirected", name)
		}
	}
	return nil
}

func workspacePackageEntry(root string) string {
	return filepath.Join(root, "herdr", "bin", "agent-harbor")
}

// Callbacks can outlive the executable that registered them. Reuse the
// verified launcher already installed by this workspace when available.
func workspaceLaunchExecutable(root, executable string) string {
	if entry, err := packageEntryFor(executable); err == nil && entry.selector != "" {
		launcher := workspacePackageEntry(root)
		if regularContent(launcher, entry.workspaceScript()) && workspaceEntryMode(launcher) == nil {
			return launcher
		}
	}
	return executable
}

func resolveHarborCallbackExecutable() (string, error) {
	executable, err := resolvedExecutable()
	if err != nil {
		return "", err
	}
	if root, err := bridgeHome(); err == nil {
		executable = workspaceLaunchExecutable(root, executable)
	}
	return executable, nil
}

func (p packageEntry) installWorkspaceEntry(path string) error {
	contents := p.workspaceScript()
	if regularContent(path, contents) {
		return workspaceEntryMode(path)
	}
	if err := workspaceEntryMode(path); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if !regularContent(path, p.previousWorkspaceScript()) {
		return workspaceEntryError{path, "is owned by another installation or was modified"}
	}
	return writeOwnedFile(path, []byte(contents), 0700)
}

type workspaceEntryError struct {
	path   string
	reason string
}

func (e workspaceEntryError) Error() string {
	return fmt.Sprintf("workspace Harbor entry %q %s", e.path, e.reason)
}

func (e workspaceEntryError) RecoveryHint() string {
	return fmt.Sprintf("Inspect %q. To let Harbor recreate it, move the launcher aside and rerun ah.", e.path)
}

func workspaceEntryMode(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return workspaceEntryError{path, "is a symlink"}
	}
	if !info.Mode().IsRegular() {
		return workspaceEntryError{path, "is not a regular file"}
	}
	if info.Mode() != 0700 {
		return workspaceEntryError{path, fmt.Sprintf("has permissions %s (expected 0700)", info.Mode())}
	}
	return nil
}

func (p packageEntry) workspaceScript() string {
	return p.workspaceScriptWithCompanions("agent-harbor herdr magpie")
}

func (p packageEntry) previousWorkspaceScript() string {
	return p.workspaceScriptWithCompanions("agent-harbor herdr magpie codex-auth")
}

func (p packageEntry) workspaceScriptWithCompanions(companions string) string {
	selector := filepath.Dir(p.selector)
	herdrSuffix := filepath.Join(filepath.Dir(p.suffix), "herdr")
	checks := `test ! -L "$release/libexec" || fail`
	if p.marker {
		root := filepath.Dir(p.versions)
		checks = fmt.Sprintf(`test ! -L %s && test "$(/bin/cat %s)" = agent-harbor-distribution-v1 || fail
test ! -L "$release/.agent-harbor-package" && test "$(/bin/cat "$release/.agent-harbor-package")" = agent-harbor-package-v1 || fail`, shellQuote(filepath.Join(root, ".agent-harbor-distribution")), shellQuote(filepath.Join(root, ".agent-harbor-distribution")))
	} else {
		selector = filepath.Dir(selector)
	}
	return fmt.Sprintf(`#!/bin/sh
fail() { printf 'agent-harbor: workspace package selector is invalid\n' >&2; exit 1; }
selector=%s
versions=%s
test -L "$selector" || fail
release=$(CDPATH= cd -P -- "$selector" 2>/dev/null && pwd -P) || fail
test "${release%%/*}" != "$release" || fail
test "${release%%/*}" = "$versions" || fail
case "${release##*/}" in ''|.|..|*[!a-zA-Z0-9._-]*) fail;; esac
%s
bin="$release"/%s
for name in %s; do
    test -f "${bin%%/*}/$name" && test -x "${bin%%/*}/$name" && test ! -L "${bin%%/*}/$name" || fail
done
case "${HERDR_BIN_PATH:-}" in
    "$versions"/*/%s) HERDR_BIN_PATH="${bin%%/*}/herdr"; export HERDR_BIN_PATH;;
esac
if test "${1:-}" = _workspace-herdr; then
    shift
    exec "${bin%%/*}/herdr" "$@"
fi
exec "$bin" "$@"
`, shellQuote(selector), shellQuote(p.versions), checks, shellQuote(p.suffix), companions, shellQuote(herdrSuffix))
}
