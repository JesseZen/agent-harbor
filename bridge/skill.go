package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	bundledSkillName          = "agent-harbor"
	bundledSkillRoot          = "skills/agent-harbor"
	bundledSkillMetadataFile  = ".harbor-skill.json"
	bundledSkillSourceID      = "bundled:agent-harbor"
	bundledSkillNotInstalled  = "not_installed"
	bundledSkillUpdateReady   = "update_available"
	bundledSkillUpToDate      = "up_to_date"
	maxSkillMetadataReadBytes = 64 * 1024
)

//go:embed skills/agent-harbor/SKILL.md
var harborAgentSkill string

//go:embed all:skills/agent-harbor
var harborAgentSkillFS embed.FS

type bundledSkillStatus struct {
	Status          string   `json:"status"`
	TargetDir       string   `json:"target_dir"`
	BundledDigest   string   `json:"bundled_digest"`
	InstalledDigest string   `json:"installed_digest,omitempty"`
	FileCount       int      `json:"file_count"`
	Files           []string `json:"files,omitempty"`
	ProjectOverride bool     `json:"project_override,omitempty"`
}

type bundledSkillSyncResult struct {
	Status      string   `json:"status"`
	TargetDir   string   `json:"target_dir"`
	Digest      string   `json:"digest"`
	Files       []string `json:"files"`
	PreviousSHA string   `json:"previous_sha,omitempty"`
}

func printAgentSkill() error {
	_, err := fmt.Print(harborAgentSkill)
	return err
}

// bundledAgentHarborSkillFiles returns the deterministic embedded file map
// (relative POSIX paths like "SKILL.md" and "references/codex-and-magpie.md")
// and a canonical SHA-256 hex digest over the sorted tree.
func bundledAgentHarborSkillFiles() (map[string][]byte, string, error) {
	files := map[string][]byte{}
	err := fs.WalkDir(harborAgentSkillFS, bundledSkillRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(p, bundledSkillRoot+"/")
		if rel == "" || rel == p {
			return nil
		}
		data, err := fs.ReadFile(harborAgentSkillFS, p)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(files) == 0 {
		return nil, "", errors.New("bundled agent-harbor skill is empty")
	}
	return files, hashSkillFileMap(files), nil
}

// harborAgentSkillAllText returns the main SKILL.md followed by all embedded
// reference documents in deterministic order.
func harborAgentSkillAllText() string {
	files, _, err := bundledAgentHarborSkillFiles()
	if err != nil {
		return harborAgentSkill
	}
	names := sortedFileKeys(files)
	var b strings.Builder
	if mainDoc, ok := files["SKILL.md"]; ok {
		b.Write(mainDoc)
	}
	for _, name := range names {
		if name == "SKILL.md" {
			continue
		}
		b.WriteString("\n\n")
		b.Write(files[name])
	}
	return b.String()
}

func sortedFileKeys(files map[string][]byte) []string {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func hashSkillFileMap(files map[string][]byte) string {
	keys := sortedFileKeys(files)
	h := sha256.New()
	for _, k := range keys {
		data := files[k]
		_, _ = fmt.Fprintf(h, "file:%s:%d\n", k, len(data))
		h.Write(data)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func hashInstalledSkillTree(dir string) (string, int, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", 0, err
	}
	defer root.Close()

	files := map[string][]byte{}
	var walk func(relDir string) error
	walk = func(relDir string) error {
		openTarget := relDir
		if openTarget == "" {
			openTarget = "."
		}
		f, err := root.Open(openTarget)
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
			if name == bundledSkillMetadataFile || name == ".DS_Store" || name == ".git" {
				continue
			}
			rel := name
			if relDir != "" {
				rel = path.Join(relDir, name)
			}
			info, err := root.Lstat(rel)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("unexpected symlink %q in installed skill", rel)
			}
			if info.IsDir() {
				if err := walk(rel); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("unexpected non-regular file %q in installed skill", rel)
			}
			if info.Size() > 2<<20 {
				return fmt.Errorf("file %q exceeds bundled skill size limit", rel)
			}
			data, err := root.ReadFile(rel)
			if err != nil {
				return err
			}
			files[rel] = data
		}
		return nil
	}
	if err := walk(""); err != nil {
		return "", 0, err
	}
	if _, ok := files["SKILL.md"]; !ok {
		return "", 0, os.ErrNotExist
	}
	return hashSkillFileMap(files), len(files), nil
}

func readSkillSourceMetadata(skillDir string) (*skillSourceMetadata, error) {
	if strings.TrimSpace(skillDir) == "" {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(skillDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(bundledSkillMetadataFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSkillMetadataReadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxSkillMetadataReadBytes {
		return nil, errors.New("skill metadata file exceeds size limit")
	}
	var meta skillSourceMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func bundledSkillTargetDir(userHome, projectDir string) string {
	if strings.TrimSpace(userHome) != "" {
		return filepath.Join(filepath.Clean(userHome), ".agents", "skills", bundledSkillName)
	}
	if strings.TrimSpace(projectDir) != "" {
		return filepath.Join(filepath.Clean(projectDir), ".agents", "skills", bundledSkillName)
	}
	return ""
}

// inspectBundledAgentHarborSkill compares the embedded agent-harbor skill tree
// against the installed files on disk.
func inspectBundledAgentHarborSkill(userHome, projectDir string) bundledSkillStatus {
	files, digest, err := bundledAgentHarborSkillFiles()
	if err != nil {
		return bundledSkillStatus{Status: bundledSkillNotInstalled}
	}
	fileNames := sortedFileKeys(files)
	targetDir := bundledSkillTargetDir(userHome, projectDir)
	status := bundledSkillStatus{
		Status:        bundledSkillNotInstalled,
		TargetDir:     targetDir,
		BundledDigest: digest,
		FileCount:     len(fileNames),
		Files:         fileNames,
	}
	if strings.TrimSpace(projectDir) != "" {
		projSkill := filepath.Join(filepath.Clean(projectDir), ".agents", "skills", bundledSkillName, "SKILL.md")
		if info, statErr := os.Stat(projSkill); statErr == nil && !info.IsDir() {
			if canonicalSkillPath(filepath.Dir(projSkill)) != canonicalSkillPath(targetDir) {
				status.ProjectOverride = true
			}
		}
	}
	if targetDir == "" {
		return status
	}
	if info, statErr := os.Stat(filepath.Join(targetDir, "SKILL.md")); statErr != nil || info.IsDir() {
		return status
	}
	installedDigest, _, hashErr := hashInstalledSkillTree(targetDir)
	if hashErr != nil {
		status.Status = bundledSkillUpdateReady
		return status
	}
	status.InstalledDigest = installedDigest
	if installedDigest == digest {
		status.Status = bundledSkillUpToDate
	} else {
		status.Status = bundledSkillUpdateReady
	}
	return status
}

// syncBundledAgentHarborSkill atomically writes the embedded agent-harbor
// directory tree and .harbor-skill.json metadata into targetDir using safe
// 0755/0644 permissions.
func syncBundledAgentHarborSkill(targetDir string) (bundledSkillSyncResult, error) {
	targetDir = strings.TrimSpace(targetDir)
	if targetDir == "" {
		return bundledSkillSyncResult{}, errors.New("target directory is required")
	}
	cleanTarget, err := filepath.Abs(filepath.Clean(targetDir))
	if err != nil {
		return bundledSkillSyncResult{}, err
	}
	if cleanTarget == string(filepath.Separator) || filepath.Base(cleanTarget) == "." || filepath.Base(cleanTarget) == ".." {
		return bundledSkillSyncResult{}, fmt.Errorf("refusing unsafe target directory %q", targetDir)
	}

	files, digest, err := bundledAgentHarborSkillFiles()
	if err != nil {
		return bundledSkillSyncResult{}, err
	}
	fileNames := sortedFileKeys(files)

	existed := false
	previousSHA := ""
	if info, statErr := os.Stat(filepath.Join(cleanTarget, "SKILL.md")); statErr == nil && !info.IsDir() {
		existed = true
		if curSHA, _, hashErr := hashInstalledSkillTree(cleanTarget); hashErr == nil {
			previousSHA = curSHA
		}
	}

	parentDir := filepath.Dir(cleanTarget)
	if err := os.MkdirAll(parentDir, 0755); err != nil {
		return bundledSkillSyncResult{}, err
	}

	stageDir, err := os.MkdirTemp(parentDir, ".agent-harbor-sync-*")
	if err != nil {
		return bundledSkillSyncResult{}, err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := os.Chmod(stageDir, 0755); err != nil {
		return bundledSkillSyncResult{}, err
	}

	stageRoot, err := os.OpenRoot(stageDir)
	if err != nil {
		return bundledSkillSyncResult{}, err
	}
	for _, rel := range fileNames {
		if dir := path.Dir(rel); dir != "." && dir != "" {
			if err := stageRoot.MkdirAll(dir, 0755); err != nil {
				_ = stageRoot.Close()
				return bundledSkillSyncResult{}, err
			}
		}
		if err := stageRoot.WriteFile(rel, files[rel], 0644); err != nil {
			_ = stageRoot.Close()
			return bundledSkillSyncResult{}, err
		}
	}

	meta := skillSourceMetadata{
		Name:         bundledSkillName,
		Source:       bundledSkillSourceID,
		CommitOrHash: digest,
		InstalledAt:  time.Now().UTC().Format(time.RFC3339),
		Bundled:      true,
		FileCount:    len(fileNames),
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		_ = stageRoot.Close()
		return bundledSkillSyncResult{}, err
	}
	metaBytes = append(metaBytes, '\n')
	if err := stageRoot.WriteFile(bundledSkillMetadataFile, metaBytes, 0644); err != nil {
		_ = stageRoot.Close()
		return bundledSkillSyncResult{}, err
	}
	if err := stageRoot.Close(); err != nil {
		return bundledSkillSyncResult{}, err
	}

	if err := atomicReplaceDir(stageDir, cleanTarget); err != nil {
		return bundledSkillSyncResult{}, err
	}
	cleanupStage = false

	action := "installed"
	if existed {
		if previousSHA == digest {
			action = bundledSkillUpToDate
		} else {
			action = "updated"
		}
	}
	return bundledSkillSyncResult{
		Status:      action,
		TargetDir:   cleanTarget,
		Digest:      digest,
		Files:       fileNames,
		PreviousSHA: previousSHA,
	}, nil
}

func atomicReplaceDir(stageDir, targetDir string) error {
	if _, err := os.Lstat(targetDir); os.IsNotExist(err) {
		return os.Rename(stageDir, targetDir)
	}
	backupDir := filepath.Join(
		filepath.Dir(targetDir),
		fmt.Sprintf(".%s-bak-%d", filepath.Base(targetDir), time.Now().UnixNano()),
	)
	if err := os.Rename(targetDir, backupDir); err != nil {
		return err
	}
	if err := os.Rename(stageDir, targetDir); err != nil {
		_ = os.Rename(backupDir, targetDir)
		return err
	}
	_ = os.RemoveAll(backupDir)
	return nil
}

func runSkillCommand(args []string) error {
	return runSkillCommandWithIO(args, os.Stdout, os.Stderr)
}

func runSkillCommandWithIO(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		_, err := io.WriteString(stdout, harborAgentSkill)
		return err
	}
	switch args[0] {
	case "-h", "--help", "help":
		_, err := io.WriteString(stdout, "Usage:\n  ah skill\n  ah skill sync [--dir /abs/skills/root] [--project /abs/repo] [--json]\n")
		return err
	case "sync":
		return runSkillSyncCommand(args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown skill subcommand %q (usage: ah skill | ah skill sync)", args[0])
	}
}

func runSkillSyncCommand(args []string, stdout, stderr io.Writer) error {
	fsFlags := flag.NewFlagSet("skill sync", flag.ContinueOnError)
	fsFlags.SetOutput(stderr)
	var targetRoot string
	var projectDir string
	var asJSON bool
	fsFlags.StringVar(&targetRoot, "dir", "", "target skills root directory (or .../agent-harbor)")
	fsFlags.StringVar(&projectDir, "project", "", "project repository directory (.agents/skills/agent-harbor)")
	fsFlags.BoolVar(&asJSON, "json", false, "emit JSON result")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	if fsFlags.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fsFlags.Args(), " "))
	}
	targetRoot = strings.TrimSpace(targetRoot)
	projectDir = strings.TrimSpace(projectDir)
	if targetRoot != "" && projectDir != "" {
		return errors.New("--dir and --project cannot be used together")
	}

	var targetDir string
	switch {
	case targetRoot != "":
		absRoot, err := filepath.Abs(expandUserPath(targetRoot))
		if err != nil {
			return err
		}
		if filepath.Base(absRoot) == bundledSkillName {
			targetDir = absRoot
		} else {
			targetDir = filepath.Join(absRoot, bundledSkillName)
		}
	case projectDir != "":
		absProj, err := filepath.Abs(expandUserPath(projectDir))
		if err != nil {
			return err
		}
		targetDir = filepath.Join(absProj, ".agents", "skills", bundledSkillName)
	default:
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return errors.New("could not determine user home directory; pass --dir explicitly")
		}
		targetDir = filepath.Join(home, ".agents", "skills", bundledSkillName)
	}

	res, err := syncBundledAgentHarborSkill(targetDir)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	_, err = fmt.Fprintf(stdout, "agent-harbor skill %s (%d files) at %s\n", res.Status, len(res.Files), res.TargetDir)
	return err
}

func expandUserPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
