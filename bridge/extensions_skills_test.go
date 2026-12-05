package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestExtensionScopeKeyAndCategories(t *testing.T) {
	if len(allExtensionCategories) != 5 {
		t.Fatalf("expected 5 extension categories, got %d", len(allExtensionCategories))
	}
	if extCatRules.Number() != 5 || extCatRules.Label() != "Instructions & Agents" || extCatRules.ShortLabel() != "Instructions" {
		t.Fatalf("unexpected rules category metadata")
	}

	b1 := &profileBinding{WorkspaceID: "ws", ProfileID: "p1", Client: "codex", EnvironmentID: "env1"}
	b2 := &profileBinding{WorkspaceID: "ws", ProfileID: "p2", Client: "codex", EnvironmentID: "env2"}
	s1 := extensionScope{EnvKind: extEnvCodex, Binding: b1, ProjectDir: "/tmp/repo/"}
	s1Same := extensionScope{EnvKind: extEnvCodex, Binding: b1, ProjectDir: "/tmp/repo"}
	s2 := extensionScope{EnvKind: extEnvCodex, Binding: b2, ProjectDir: "/tmp/repo"}
	if !s1.Equal(s1Same) {
		t.Fatalf("equivalent scopes produced different keys: %q vs %q", s1.scopeKey(), s1Same.scopeKey())
	}
	if s1.Equal(s2) {
		t.Fatalf("distinct profile scopes collided: %q", s1.scopeKey())
	}
	if got := s1.EnvLabel("Work"); got != "Codex · Work" {
		t.Fatalf("unexpected EnvLabel: %q", got)
	}
}

func TestScanSkillsForScopeMultiRootVisibilityAndDeduplication(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	codexHome := filepath.Join(root, "codex-profile")
	agyConfig := filepath.Join(home, ".gemini", "config")
	projectDir := filepath.Join(root, "repo")

	writeSkill := func(dir, name, desc string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: " + desc + "\n---\n# " + name + "\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	writeSkill(filepath.Join(projectDir, ".agents", "skills", "proj-helper"), "proj-helper", "Project helper")
	writeSkill(filepath.Join(home, ".agents", "skills", "shared-skill"), "shared-skill", "Shared across clients")
	writeSkill(filepath.Join(codexHome, "skills", "codex-only"), "codex-only", "Only in Codex profile")
	writeSkill(filepath.Join(agyConfig, "skills", "agy-only"), "agy-only", "Only in AGY")

	// Symlink shared-skill into both Codex and AGY roots to verify deduplication.
	if err := os.Symlink(filepath.Join(home, ".agents", "skills", "shared-skill"), filepath.Join(codexHome, "skills", "shared-skill")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".agents", "skills", "shared-skill"), filepath.Join(agyConfig, "skills", "shared-skill")); err != nil {
		t.Fatal(err)
	}

	// Disable shared-skill in Codex profile.
	if err := writeCodexSkillConfigFallback(codexHome, filepath.Join(home, ".agents", "skills", "shared-skill", "SKILL.md"), false); err != nil {
		t.Fatal(err)
	}

	scopeCodex := extensionScope{EnvKind: extEnvCodex, ProjectDir: projectDir}
	items, warnings := scanSkillsForScope(scopeCodex, home, codexHome, agyConfig)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if len(items) != 5 {
		t.Fatalf("expected 5 items (1 built-in + 4 deduplicated skills), got %d: %+v", len(items), items)
	}
	if !items[0].IsBuiltIn || items[0].Name != "agent-harbor" || items[0].BuiltInStatus != bundledSkillNotInstalled {
		t.Fatalf("expected built-in agent-harbor first (not_installed), got %+v", items[0])
	}

	byName := map[string]skillEntry{}
	for _, it := range items {
		byName[it.Name] = it
	}

	if s := byName["shared-skill"]; s.Scope != "shared" || s.Enabled || !s.Toggleable || s.Shareable || !s.Visibility.CodexVisible || !s.Visibility.AGYVisible {
		t.Fatalf("unexpected shared-skill entry: %+v", s)
	}
	if s := byName["agy-only"]; s.Scope != "agy-global" || !s.Shareable || s.Toggleable || s.Visibility.CodexVisible || !s.Visibility.AGYVisible {
		t.Fatalf("unexpected agy-only entry in Codex env: %+v", s)
	}
	if s := byName["codex-only"]; s.Scope != "codex-profile" || !s.Shareable || !s.Toggleable || !s.Enabled || !s.Visibility.CodexVisible || s.Visibility.AGYVisible {
		t.Fatalf("unexpected codex-only entry: %+v", s)
	}
	if s := byName["proj-helper"]; s.Scope != "project" || s.Shareable || !s.Visibility.ProjectScoped || !s.Visibility.CodexVisible || !s.Visibility.AGYVisible {
		t.Fatalf("unexpected proj-helper entry: %+v", s)
	}

	// Sync built-in agent-harbor and confirm it deduplicates into index 0 (not duplicated in installed list).
	if _, err := syncBundledAgentHarborSkill(filepath.Join(home, ".agents", "skills", "agent-harbor")); err != nil {
		t.Fatal(err)
	}
	itemsAfterSync, _ := scanSkillsForScope(extensionScope{EnvKind: extEnvAGY, ProjectDir: projectDir}, home, codexHome, agyConfig)
	if len(itemsAfterSync) != 5 {
		t.Fatalf("expected built-in agent-harbor to stay deduplicated (5 total), got %d", len(itemsAfterSync))
	}
	if !itemsAfterSync[0].IsBuiltIn || itemsAfterSync[0].BuiltInStatus != bundledSkillUpToDate || !itemsAfterSync[0].Visibility.AGYVisible {
		t.Fatalf("unexpected built-in entry after sync: %+v", itemsAfterSync[0])
	}
	// In AGY env, shared-skill has an explicit symlink in agyConfig/skills so it is toggleable.
	for _, it := range itemsAfterSync {
		if it.Name == "shared-skill" && !it.Toggleable {
			t.Fatalf("expected AGY symlinked shared-skill to be toggleable: %+v", it)
		}
	}
}

func TestShareSkillToGlobalPool(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	agySkill := filepath.Join(home, ".gemini", "config", "skills", "code-review")
	if err := os.MkdirAll(agySkill, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agySkill, "SKILL.md"), []byte("---\nname: code-review\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := shareSkillToGlobalPool(agySkill, home); err != nil {
		t.Fatalf("shareSkillToGlobalPool failed: %v", err)
	}
	linkPath := filepath.Join(home, ".agents", "skills", "code-review")
	info, err := os.Lstat(linkPath)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink at %s, got %v %v", linkPath, info, err)
	}
	// Idempotent re-share of the same skill succeeds.
	if err := shareSkillToGlobalPool(agySkill, home); err != nil {
		t.Fatalf("idempotent re-share failed: %v", err)
	}

	// Sharing a skill already inside ~/.agents/skills is rejected.
	if err := shareSkillToGlobalPool(filepath.Join(home, ".agents", "skills", "code-review"), home); err == nil {
		// Note: linkPath resolves to agySkill (outside global pool), so test a real dir inside global pool.
		t.Log("symlink resolved to agySkill (idempotent)")
	}
	directGlobal := filepath.Join(home, ".agents", "skills", "native-global")
	if err := os.MkdirAll(directGlobal, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directGlobal, "SKILL.md"), []byte("---\nname: native-global\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := shareSkillToGlobalPool(directGlobal, home); err == nil {
		t.Fatal("expected error when sharing skill already inside ~/.agents/skills")
	}

	// Collision with a different skill of the same name is rejected.
	otherSkill := filepath.Join(root, "other", "code-review")
	if err := os.MkdirAll(otherSkill, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherSkill, "SKILL.md"), []byte("---\nname: code-review\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := shareSkillToGlobalPool(otherSkill, home); err == nil {
		t.Fatal("expected collision error for different skill with same name")
	}

	// Escaping SKILL.md symlink is rejected by os.OpenRoot.
	outsideFile := filepath.Join(root, "outside.md")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}
	escapeSkill := filepath.Join(root, "escape-skill")
	if err := os.MkdirAll(escapeSkill, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(escapeSkill, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := shareSkillToGlobalPool(escapeSkill, home); err == nil {
		t.Fatal("expected escaping SKILL.md symlink to be rejected")
	}
}

func TestInstallUpdateRemoveSkillPureGoLocalAndGit(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	targetRoot := filepath.Join(root, "installed-skills")

	// 1. Local directory install & update.
	localSrc := filepath.Join(root, "src-local")
	if err := os.MkdirAll(filepath.Join(localSrc, "references"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localSrc, "SKILL.md"), []byte("---\nname: local-demo\ndescription: v1\n---\nhello v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localSrc, "references", "guide.md"), []byte("guide v1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := installSkillPureGo(ctx, localSrc, targetRoot)
	if err != nil {
		t.Fatalf("local installSkillPureGo failed: %v", err)
	}
	if res.Name != "local-demo" || res.Action != "installed" || res.Metadata.CommitOrHash == "" {
		t.Fatalf("unexpected local install result: %+v", res)
	}

	// Update local source and run updateSkillPureGo.
	if err := os.WriteFile(filepath.Join(localSrc, "SKILL.md"), []byte("---\nname: local-demo\ndescription: v2\n---\nhello v2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	upd, err := updateSkillPureGo(ctx, res.Dir)
	if err != nil {
		t.Fatalf("updateSkillPureGo (local) failed: %v", err)
	}
	if upd.Action != "updated" || upd.Metadata.CommitOrHash == res.Metadata.CommitOrHash {
		t.Fatalf("expected updated hash, before=%q after=%q", res.Metadata.CommitOrHash, upd.Metadata.CommitOrHash)
	}
	gotBody, err := os.ReadFile(filepath.Join(res.Dir, "SKILL.md"))
	if err != nil || !strings.Contains(string(gotBody), "hello v2") {
		t.Fatalf("updated skill content missing v2: %q %v", string(gotBody), err)
	}

	// 2. Local Git repository (file://...) with multiple skills + --skill + update.
	if _, err := exec.LookPath("git"); err == nil {
		repoDir := filepath.Join(root, "git-skills-repo")
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = repoDir
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		if err := os.MkdirAll(filepath.Join(repoDir, "skills", "alpha"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repoDir, "skills", "beta"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "skills", "alpha", "SKILL.md"), []byte("---\nname: alpha\ndescription: Alpha v1\n---\nalpha-v1\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "skills", "beta", "SKILL.md"), []byte("---\nname: beta\ndescription: Beta v1\n---\nbeta-v1\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGit("init")
		runGit("add", ".")
		runGit("commit", "-m", "initial")

		repoURL := "file://" + repoDir
		if _, err := installSkillPureGo(ctx, repoURL, targetRoot); err == nil || !strings.Contains(err.Error(), "multiple skills found") {
			t.Fatalf("expected ambiguity error for multi-skill repo, got: %v", err)
		}

		gitRes, err := installSkillPureGo(ctx, repoURL+" --skill alpha", targetRoot)
		if err != nil {
			t.Fatalf("git installSkillPureGo failed: %v", err)
		}
		if gitRes.Name != "alpha" || gitRes.Metadata.Subpath != "skills/alpha" || len(gitRes.Metadata.CommitOrHash) < 7 {
			t.Fatalf("unexpected git install result: %+v", gitRes)
		}

		// Commit v2 and update.
		if err := os.WriteFile(filepath.Join(repoDir, "skills", "alpha", "SKILL.md"), []byte("---\nname: alpha\ndescription: Alpha v2\n---\nalpha-v2\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".")
		runGit("commit", "-m", "v2")

		gitUpd, err := updateSkillPureGo(ctx, gitRes.Dir)
		if err != nil {
			t.Fatalf("git updateSkillPureGo failed: %v", err)
		}
		if gitUpd.Metadata.CommitOrHash == gitRes.Metadata.CommitOrHash {
			t.Fatalf("expected new git commit after update, still %q", gitUpd.Metadata.CommitOrHash)
		}
		data, err := os.ReadFile(filepath.Join(gitRes.Dir, "SKILL.md"))
		if err != nil || !strings.Contains(string(data), "alpha-v2") {
			t.Fatalf("git update did not refresh SKILL.md: %q %v", string(data), err)
		}

		// 3. Remove skill with root confinement.
		if err := removeSkillPureGo(gitRes.Dir); err != nil {
			t.Fatalf("removeSkillPureGo failed: %v", err)
		}
		if _, err := os.Stat(gitRes.Dir); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed", gitRes.Dir)
		}
	}

	// Removing a symlink removes only the symlink, preserving the target.
	symLink := filepath.Join(targetRoot, "sym-link")
	if err := os.Symlink(res.Dir, symLink); err != nil {
		t.Fatal(err)
	}
	if err := removeSkillPureGo(symLink); err != nil {
		t.Fatalf("removeSkillPureGo(symlink) failed: %v", err)
	}
	if _, err := os.Stat(res.Dir); err != nil {
		t.Fatalf("removing symlink deleted target dir: %v", err)
	}

	// Refuses non-skill directories (no SKILL.md or .harbor-skill.json) and relative paths.
	nonSkill := filepath.Join(root, "not-a-skill")
	if err := os.MkdirAll(nonSkill, 0755); err != nil {
		t.Fatal(err)
	}
	if err := removeSkillPureGo(nonSkill); err == nil {
		t.Fatal("expected removeSkillPureGo to refuse directory without SKILL.md")
	}
	if err := removeSkillPureGo("relative/path"); err == nil {
		t.Fatal("expected removeSkillPureGo to refuse relative path")
	}
}

func TestInstallSkillPureGoGitHubTarballFallback(t *testing.T) {
	makeTarGz := func(files map[string]string, extraEntries []tar.Header) []byte {
		t.Helper()
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for name, body := range files {
			hdr := &tar.Header{
				Name:     name,
				Mode:     0644,
				Size:     int64(len(body)),
				Typeflag: tar.TypeReg,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
		for _, hdr := range extraEntries {
			h := hdr
			if err := tw.WriteHeader(&h); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	goodTar := makeTarGz(map[string]string{
		"skills-repo-abc123/skills/review/SKILL.md":          "---\nname: review\ndescription: Tarball review skill\n---\nhello tarball\n",
		"skills-repo-abc123/skills/review/references/ref.md": "ref doc\n",
	}, nil)
	evilTar := makeTarGz(map[string]string{
		"evil-repo-1/../../escape.txt": "pwned",
	}, nil)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/skills-repo/tar.gz/HEAD":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(goodTar)
		case "/acme/evil-repo/tar.gz/HEAD":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(evilTar)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	origLookPath := lookPathGit
	origBaseURL := githubTarballBaseURL
	lookPathGit = func(string) (string, error) { return "", exec.ErrNotFound }
	githubTarballBaseURL = srv.URL
	defer func() {
		lookPathGit = origLookPath
		githubTarballBaseURL = origBaseURL
	}()

	targetRoot := filepath.Join(t.TempDir(), "skills")
	res, err := installSkillPureGo(context.Background(), "acme/skills-repo --skill review", targetRoot)
	if err != nil {
		t.Fatalf("GitHub tarball fallback install failed: %v", err)
	}
	if res.Name != "review" || res.Metadata.Subpath != "skills/review" {
		t.Fatalf("unexpected tarball install result: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(res.Dir, "references", "ref.md")); err != nil {
		t.Fatalf("missing extracted reference file: %v", err)
	}

	// Path traversal in tarball must be rejected.
	if _, err := installSkillPureGo(context.Background(), "acme/evil-repo", targetRoot); err == nil {
		t.Fatal("expected path traversal tarball to be rejected")
	}
}

func TestInstallSkillPureGoRejectsEscapingSymlinkAndNonRegularFile(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	targetRoot := filepath.Join(root, "skills")

	// 1. Escaping symlink inside skill directory.
	secretFile := filepath.Join(root, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	badSymlinkSrc := filepath.Join(root, "bad-symlink-skill")
	if err := os.MkdirAll(badSymlinkSrc, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badSymlinkSrc, "SKILL.md"), []byte("---\nname: bad-sym\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(badSymlinkSrc, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := installSkillPureGo(ctx, badSymlinkSrc, targetRoot); err == nil {
		t.Fatal("expected escaping symlink in skill dir to be rejected")
	}

	// 2. Non-regular file (FIFO) inside skill directory.
	badFifoSrc := filepath.Join(root, "bad-fifo-skill")
	if err := os.MkdirAll(badFifoSrc, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badFifoSrc, "SKILL.md"), []byte("---\nname: bad-fifo\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(badFifoSrc, "pipe"), 0600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	if _, err := installSkillPureGo(ctx, badFifoSrc, targetRoot); err == nil {
		t.Fatal("expected FIFO non-regular file in skill dir to be rejected")
	}
}

func TestInstallSkillPureGoRejectsSymlinkSkillDirEscape(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	targetRoot := filepath.Join(root, "installed-skills")

	// External directory outside any checkout/source root containing a valid SKILL.md + secret.
	outsideSkill := filepath.Join(root, "outside-secret-skill")
	if err := os.MkdirAll(outsideSkill, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideSkill, "SKILL.md"), []byte("---\nname: evil\n---\noutside\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideSkill, "secret.txt"), []byte("EXFILTRATED"), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. Local multi-skill root where skills/evil is a symlink pointing outside sourceRoot.
	repoLike := filepath.Join(root, "repo-like")
	if err := os.MkdirAll(filepath.Join(repoLike, "skills"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideSkill, filepath.Join(repoLike, "skills", "evil")); err != nil {
		t.Fatal(err)
	}
	if _, err := installSkillPureGo(ctx, repoLike+" --skill evil", targetRoot); err == nil {
		t.Fatal("expected symlink skill dir skills/evil pointing outside root to be rejected")
	}
	if _, err := installSkillPureGo(ctx, repoLike, targetRoot); err == nil {
		t.Fatal("expected auto-discover of symlink skill dir pointing outside root to be rejected")
	}

	// 2. Intermediate directory component (skills -> outside) is a symlink.
	outsideContainer := filepath.Join(root, "outside-container")
	if err := os.MkdirAll(filepath.Join(outsideContainer, "evil"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideContainer, "evil", "SKILL.md"), []byte("---\nname: evil\n---\noutside\n"), 0644); err != nil {
		t.Fatal(err)
	}
	parentSymRepo := filepath.Join(root, "parent-sym-repo")
	if err := os.MkdirAll(parentSymRepo, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideContainer, filepath.Join(parentSymRepo, "skills")); err != nil {
		t.Fatal(err)
	}
	if _, err := installSkillPureGo(ctx, parentSymRepo+" --skill evil", targetRoot); err == nil {
		t.Fatal("expected symlink parent dir skills -> outside to be rejected")
	}
	if _, err := installSkillPureGo(ctx, parentSymRepo, targetRoot); err == nil {
		t.Fatal("expected auto-discover through symlink skills dir to be rejected")
	}

	// 3. Real Git checkout containing a committed symlink skill directory escaping checkout root.
	if _, err := exec.LookPath("git"); err == nil {
		gitRepo := filepath.Join(root, "git-symlink-escape-repo")
		if err := os.MkdirAll(filepath.Join(gitRepo, "skills"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideSkill, filepath.Join(gitRepo, "skills", "evil")); err != nil {
			t.Fatal(err)
		}
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = gitRepo
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		runGit("init")
		runGit("add", ".")
		runGit("commit", "-m", "add escaping skill symlink")

		repoURL := "file://" + gitRepo
		if _, err := installSkillPureGo(ctx, repoURL+" --skill evil", targetRoot); err == nil {
			t.Fatal("expected git checkout with escaping symlink skill dir to be rejected")
		}
		if _, err := installSkillPureGo(ctx, repoURL, targetRoot); err == nil {
			t.Fatal("expected git checkout auto-discover with escaping symlink skill dir to be rejected")
		}
	}

	// Confirm nothing was installed into targetRoot.
	if entries, err := os.ReadDir(targetRoot); err == nil && len(entries) > 0 {
		t.Fatalf("expected targetRoot to remain empty after rejected symlink installs, got %d entries", len(entries))
	}
}

func TestInstallSkillPureGoRejectsSilentOverwriteWhileUpdateReplaces(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	targetRoot := filepath.Join(root, "skills")

	srcDir := filepath.Join(root, "src-collision")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: collide-demo\ndescription: v1\n---\nbody v1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Initial Add succeeds.
	first, err := installSkillPureGo(ctx, srcDir, targetRoot)
	if err != nil {
		t.Fatalf("initial installSkillPureGo failed: %v", err)
	}
	if first.Action != "installed" {
		t.Fatalf("Action = %q, want installed", first.Action)
	}

	// Mutate source to v2 and attempt Add again -> MUST fail with collision error and NOT overwrite v1!
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: collide-demo\ndescription: v2\n---\nbody v2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err = installSkillPureGo(ctx, srcDir, targetRoot)
	if err == nil {
		t.Fatal("expected second installSkillPureGo on existing skill dir to return collision error")
	}
	if !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "Update") {
		t.Fatalf("collision error = %q, want mention of 'already exists' and 'Update'", err.Error())
	}

	// Verify existing v1 content was preserved untouched.
	bodyAfterCollision, err := os.ReadFile(filepath.Join(first.Dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bodyAfterCollision), "body v1") || strings.Contains(string(bodyAfterCollision), "body v2") {
		t.Fatalf("collision modified existing skill contents: %q", string(bodyAfterCollision))
	}

	// Explicit Update path replaces v1 with v2 cleanly.
	upd, err := updateSkillPureGo(ctx, first.Dir)
	if err != nil {
		t.Fatalf("updateSkillPureGo failed: %v", err)
	}
	if upd.Action != "updated" {
		t.Fatalf("update Action = %q, want updated", upd.Action)
	}
	bodyAfterUpdate, err := os.ReadFile(filepath.Join(first.Dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bodyAfterUpdate), "body v2") {
		t.Fatalf("expected updated SKILL.md to contain body v2, got %q", string(bodyAfterUpdate))
	}
}

func TestScanSkillsForScopeCodexCachedPluginAndAGYNameFold(t *testing.T) {
	root := t.TempDir()
	userHome := filepath.Join(root, "home")
	codexHome := filepath.Join(root, "codex")
	agyDir := filepath.Join(userHome, ".gemini", "config")

	// AGY has its own copy of code-review and an exclusive agy-helper skill.
	for _, pair := range [][2]string{
		{filepath.Join(agyDir, "skills", "code-review", "SKILL.md"), "---\nname: code-review\ndescription: AGY copy\n---\n"},
		{filepath.Join(agyDir, "skills", "agy-helper", "SKILL.md"), "---\nname: agy-helper\ndescription: Only in AGY\n---\n"},
		{filepath.Join(codexHome, "plugins", "cache", "openai-curated-remote", "mattpocock-skills", "1.2.3", ".codex-plugin", "plugin.json"), `{"name":"mattpocock-skills","version":"1.2.3"}`},
		{filepath.Join(codexHome, "plugins", "cache", "openai-curated-remote", "mattpocock-skills", "1.2.3", "skills", "code-review", "SKILL.md"), "---\nname: code-review\ndescription: Codex plugin copy\n---\n"},
		{filepath.Join(codexHome, "plugins", "cache", "openai-curated-remote", "disabled-plug", "1.0.0", ".codex-plugin", "plugin.json"), `{"name":"disabled-plug","version":"1.0.0"}`},
		{filepath.Join(codexHome, "plugins", "cache", "openai-curated-remote", "disabled-plug", "1.0.0", "skills", "hidden-skill", "SKILL.md"), "---\nname: hidden-skill\ndescription: Should be skipped\n---\n"},
		{filepath.Join(codexHome, "config.toml"), "[plugins.\"disabled-plug@openai-curated-remote\"]\nenabled = false\n"},
	} {
		if err := os.MkdirAll(filepath.Dir(pair[0]), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pair[0], []byte(pair[1]), 0600); err != nil {
			t.Fatal(err)
		}
	}

	b := profileBinding{WorkspaceID: "ws1", ProfileID: "p1", Client: "codex", EnvironmentID: "env1"}
	items, warnings := scanSkillsForScope(extensionScope{EnvKind: extEnvCodex, Binding: &b}, userHome, codexHome, agyDir)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	var codeReviewCount int
	var codeReview skillEntry
	var agyHelperFound, hiddenFound bool
	for _, it := range items {
		switch it.Name {
		case "code-review":
			codeReviewCount++
			codeReview = it
		case "agy-helper":
			agyHelperFound = true
			if it.Visibility.CodexVisible || !it.Visibility.AGYVisible {
				t.Fatalf("agy-helper visibility wrong: %+v", it.Visibility)
			}
		case "hidden-skill":
			hiddenFound = true
		}
	}
	if codeReviewCount != 1 {
		t.Fatalf("expected 1 folded code-review row, got %d", codeReviewCount)
	}
	if !codeReview.Enabled || !codeReview.Toggleable || !codeReview.Visibility.CodexVisible || !codeReview.Visibility.AGYVisible {
		t.Fatalf("code-review should be enabled+toggleable+visible in Codex and AGY, got %+v", codeReview)
	}
	if codeReview.Source != "plugin (mattpocock-skills)" {
		t.Fatalf("code-review source = %q, want plugin (mattpocock-skills)", codeReview.Source)
	}
	if !agyHelperFound {
		t.Fatal("expected agy-helper row to remain listed")
	}
	if hiddenFound {
		t.Fatal("disabled Codex plugin skill should not be listed")
	}

	// Verify mergeSkillEntriesV2 also upgrades a same-named AGY-only local item when RPC supplies a Codex copy.
	local := []skillEntry{{
		ID:         "agy-id",
		Name:       "tdd",
		Source:     "agy (~/.gemini/config/skills)",
		Scope:      "agy-global",
		Path:       filepath.Join(agyDir, "skills", "tdd", "SKILL.md"),
		Enabled:    false,
		Toggleable: false,
		Visibility: skillVisibility{AGYVisible: true, Summary: "AGY"},
	}}
	rpc := []skillEntry{{
		ID:         "codex-id",
		Name:       "tdd",
		Source:     "plugin (mattpocock-skills)",
		Scope:      "codex-plugin",
		Path:       filepath.Join(codexHome, "plugins", "cache", "openai-curated-remote", "mattpocock-skills", "1.2.3", "skills", "tdd", "SKILL.md"),
		Enabled:    true,
		Toggleable: true,
		Clients:    []string{"codex"},
		Visibility: skillVisibility{CodexVisible: true, CodexEnabled: true, Summary: "Codex (Enabled)"},
	}}
	merged := mergeSkillEntriesV2(local, rpc)
	if len(merged) != 1 || !merged[0].Enabled || !merged[0].Toggleable || !merged[0].Visibility.CodexVisible || !merged[0].Visibility.AGYVisible {
		t.Fatalf("mergeSkillEntriesV2 failed to upgrade AGY-only row: %+v", merged)
	}
}

func TestInstallSkillPureGoNestedCategoryAndPluginLayoutWithRootSymlink(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "skills-repo")
	target := filepath.Join(root, "installed")
	for _, pair := range [][2]string{
		{filepath.Join(repo, "CLAUDE.md"), "# repo guide\n"},
		{filepath.Join(repo, "skills", "productivity", "handoff", "SKILL.md"), "---\nname: handoff\ndescription: Session handoff\n---\nbody\n"},
		{filepath.Join(repo, "plugins", "tui-design", "skills", "tui-design", "SKILL.md"), "---\nname: tui-design\ndescription: TUI design\n---\nbody\n"},
	} {
		if err := os.MkdirAll(filepath.Dir(pair[0]), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pair[0], []byte(pair[1]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Mirror mattpocock/skills root AGENTS.md -> CLAUDE.md symlink.
	if err := os.Symlink("CLAUDE.md", filepath.Join(repo, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}

	res1, err := installSkillPureGo(context.Background(), repo+" --skill handoff", target)
	if err != nil {
		t.Fatalf("expected nested category skill install to succeed despite root AGENTS.md symlink: %v", err)
	}
	if res1.Name != "handoff" || res1.Metadata.Subpath != "skills/productivity/handoff" {
		t.Fatalf("unexpected handoff install result: %+v", res1)
	}

	res2, err := installSkillPureGo(context.Background(), repo+" --skill tui-design", target)
	if err != nil {
		t.Fatalf("expected nested plugin skill install to succeed: %v", err)
	}
	if res2.Name != "tui-design" || res2.Metadata.Subpath != "plugins/tui-design/skills/tui-design" {
		t.Fatalf("unexpected tui-design install result: %+v", res2)
	}
}
