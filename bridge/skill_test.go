package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundledAgentHarborSkillStructureAndSubagentRoutingRule(t *testing.T) {
	lines := strings.Split(strings.TrimRight(harborAgentSkill, "\n"), "\n")
	if len(lines) > 100 {
		t.Fatalf("main SKILL.md has %d lines; must be <= 100 lines", len(lines))
	}

	for _, want := range []string{
		"name: agent-harbor",
		"native built-in subagents",
		"ah new --pane",
		"ah show",
		"ah sessions --running --json",
		"ah context --json",
		"ah accounts list --usage --json",
		"ah remote list --json",
		"ah remote status <M> --json",
		"The returned `machine` is the immutable machine ID",
		"Cross-client",
		"Magpie model/routing group",
		"do NOT invoke nested orchestration or workflow skills and do NOT spawn internal subagents",
		"ah reassociate --yes",
		"references/orchestration-playbook.md",
		"references/codex-and-magpie.md",
		"references/antigravity-cli.md",
		"references/herdr-panes-and-messaging.md",
		"references/edit-resume-and-stop.md",
	} {
		if !strings.Contains(harborAgentSkill, want) {
			t.Fatalf("main SKILL.md missing required content %q", want)
		}
	}

	files, digest1, err := bundledAgentHarborSkillFiles()
	if err != nil {
		t.Fatalf("bundledAgentHarborSkillFiles failed: %v", err)
	}
	_, digest2, err := bundledAgentHarborSkillFiles()
	if err != nil || digest1 == "" || digest1 != digest2 {
		t.Fatalf("expected deterministic non-empty digest, got %q vs %q (%v)", digest1, digest2, err)
	}

	wantFiles := []string{
		"SKILL.md",
		"references/antigravity-cli.md",
		"references/codex-and-magpie.md",
		"references/edit-resume-and-stop.md",
		"references/herdr-panes-and-messaging.md",
		"references/orchestration-playbook.md",
	}
	if len(files) != len(wantFiles) {
		t.Fatalf("expected %d bundled files, got %d (%v)", len(wantFiles), len(files), sortedFileKeys(files))
	}
	for _, wf := range wantFiles {
		if len(files[wf]) == 0 {
			t.Fatalf("missing or empty bundled file %q", wf)
		}
	}

	allText := harborAgentSkillAllText()
	for _, want := range []string{
		"--role",
		"--standalone",
		"--parent",
		"Native-only",
		"agent send-keys",
		"pane send-text",
		"ah edit",
		"--restart --yes",
		"Do not drive interactive client menus",
		"--recovery-setup",
		"ah accounts switch",
		"usage_available",
		"quota_exhausted",
		"New activity",
		"git worktree",
		`ah --machine "$M" sessions --running --json`,
		`ah --machine "$M" show --json "$session_id"`,
		`ah --machine "$M" context --json "$session_id"`,
		`ah --machine "$M" new --pane --dir "$remote_dir" --placement tab --no-focus --wait --json`,
		`ah --machine "$M" stop-session --yes`,
		`ah --machine "$M" update`,
		`"$herdr_bin" --machine "$machine" agent prompt "$pane_id"`,
		`"$herdr_bin" --machine "$machine" agent read "$pane_id"`,
		`"$herdr_bin" --machine "$machine" agent wait "$pane_id"`,
		`"$herdr_bin" --machine "$machine" agent send-keys "$pane_id"`,
		"If `herdr_bin` is empty, open the updated Harbor on your local machine",
	} {
		if !strings.Contains(allText, want) {
			t.Fatalf("bundled agent-harbor skill bundle missing %q", want)
		}
	}
	remoteGuide := string(files["references/herdr-panes-and-messaging.md"])
	for _, want := range []string{
		"`machine` (the immutable machine ID)",
		"`--recovery-setup prepare|skip`",
		"applies to script installations",
		"`brew upgrade agent-harbor` on the server",
	} {
		if !strings.Contains(remoteGuide, want) {
			t.Errorf("remote pane guide missing %q", want)
		}
	}
}

func TestRemoteWorkspaceCLIDocumentation(t *testing.T) {
	doc, err := os.ReadFile("../docs/remote-workspaces.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ah --machine Build sessions --running --json",
		"ah --machine Build update",
		"`machine` (the immutable machine ID)",
		"`--recovery-setup prepare|skip`",
		"applies to script installations",
		"`brew upgrade agent-harbor` on the server",
		`"$herdr_bin" --machine "$machine" agent read "$pane_id"`,
		"saved `remote_executable`",
		"`_harbor-cli`",
		"require a Harbor upgrade",
		"herdr --machine Build",
	} {
		if !bytes.Contains(doc, []byte(want)) {
			t.Errorf("remote-workspaces.md missing %q", want)
		}
	}
}

func TestInspectAndSyncBundledAgentHarborSkill(t *testing.T) {
	home := t.TempDir()
	projectDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}

	st := inspectBundledAgentHarborSkill(home, projectDir)
	if st.Status != bundledSkillNotInstalled {
		t.Fatalf("expected not_installed initially, got %+v", st)
	}
	if st.FileCount != 6 || st.BundledDigest == "" {
		t.Fatalf("unexpected initial bundled skill status: %+v", st)
	}

	targetDir := filepath.Join(home, ".agents", "skills", "agent-harbor")
	res, err := syncBundledAgentHarborSkill(targetDir)
	if err != nil {
		t.Fatalf("syncBundledAgentHarborSkill failed: %v", err)
	}
	if res.Status != "installed" || res.Digest != st.BundledDigest || len(res.Files) != 6 {
		t.Fatalf("unexpected sync result: %+v", res)
	}

	probe := filepath.Join(projectDir, "mode-probe")
	if err := os.WriteFile(probe, nil, 0644); err != nil {
		t.Fatal(err)
	}
	probeInfo, err := os.Stat(probe)
	if err != nil {
		t.Fatal(err)
	}
	wantFileMode := probeInfo.Mode().Perm()
	dirInfo, err := os.Stat(targetDir)
	if err != nil || dirInfo.Mode().Perm() != 0755 {
		t.Fatalf("expected target dir 0755, got %v %v", dirInfo, err)
	}
	skillInfo, err := os.Stat(filepath.Join(targetDir, "SKILL.md"))
	if err != nil || skillInfo.Mode().Perm() != wantFileMode {
		t.Fatalf("expected SKILL.md %04o, got %v %v", wantFileMode, skillInfo, err)
	}
	metaInfo, err := os.Stat(filepath.Join(targetDir, bundledSkillMetadataFile))
	if err != nil || metaInfo.Mode().Perm() != wantFileMode {
		t.Fatalf("expected metadata %04o, got %v %v", wantFileMode, metaInfo, err)
	}
	meta, err := readSkillSourceMetadata(targetDir)
	if err != nil || !meta.Bundled || meta.CommitOrHash != res.Digest || meta.Source != bundledSkillSourceID {
		t.Fatalf("unexpected bundled metadata: %+v %v", meta, err)
	}

	st = inspectBundledAgentHarborSkill(home, projectDir)
	if st.Status != bundledSkillUpToDate || st.InstalledDigest != st.BundledDigest {
		t.Fatalf("expected up_to_date after sync, got %+v", st)
	}

	// Re-syncing unchanged tree reports up_to_date.
	res2, err := syncBundledAgentHarborSkill(targetDir)
	if err != nil || res2.Status != bundledSkillUpToDate {
		t.Fatalf("expected up_to_date on second sync, got %+v %v", res2, err)
	}

	// Simulate an older single-file install or drift -> update_available.
	if err := os.Remove(filepath.Join(targetDir, "references", "antigravity-cli.md")); err != nil {
		t.Fatal(err)
	}
	st = inspectBundledAgentHarborSkill(home, projectDir)
	if st.Status != bundledSkillUpdateReady {
		t.Fatalf("expected update_available after removing reference file, got %+v", st)
	}

	res3, err := syncBundledAgentHarborSkill(targetDir)
	if err != nil || res3.Status != "updated" {
		t.Fatalf("expected updated on re-sync after drift, got %+v %v", res3, err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "references", "antigravity-cli.md")); err != nil {
		t.Fatalf("sync did not restore missing reference file: %v", err)
	}
}

func TestRunSkillCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := runSkillCommandWithIO(nil, &stdout, &stderr); err != nil {
		t.Fatalf("ah skill failed: %v", err)
	}
	if stdout.String() != harborAgentSkill {
		t.Fatalf("ah skill output did not match harborAgentSkill")
	}

	// ah skill sync --dir <root> --json
	skillsRoot := filepath.Join(t.TempDir(), "custom-skills")
	stdout.Reset()
	stderr.Reset()
	if err := runSkillCommandWithIO([]string{"sync", "--dir", skillsRoot, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ah skill sync --dir failed: %v (%s)", err, stderr.String())
	}
	var syncRes bundledSkillSyncResult
	if err := json.Unmarshal(stdout.Bytes(), &syncRes); err != nil {
		t.Fatalf("invalid JSON from ah skill sync: %v\n%s", err, stdout.String())
	}
	wantDir := filepath.Join(skillsRoot, "agent-harbor")
	if syncRes.TargetDir != wantDir || syncRes.Status != "installed" {
		t.Fatalf("unexpected sync --dir result: %+v", syncRes)
	}

	// ah skill sync --project <repo> --json
	projDir := filepath.Join(t.TempDir(), "my-repo")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := runSkillCommandWithIO([]string{"sync", "--project", projDir, "--json"}, &stdout, &stderr); err != nil {
		t.Fatalf("ah skill sync --project failed: %v (%s)", err, stderr.String())
	}
	var projRes bundledSkillSyncResult
	if err := json.Unmarshal(stdout.Bytes(), &projRes); err != nil {
		t.Fatal(err)
	}
	if projRes.TargetDir != filepath.Join(projDir, ".agents", "skills", "agent-harbor") {
		t.Fatalf("unexpected project target dir: %+v", projRes)
	}

	// Mutually exclusive flags and unknown subcommand.
	if err := runSkillCommandWithIO([]string{"sync", "--dir", skillsRoot, "--project", projDir}, &stdout, &stderr); err == nil {
		t.Fatal("expected error when passing both --dir and --project")
	}
	if err := runSkillCommandWithIO([]string{"bogus"}, &stdout, &stderr); err == nil {
		t.Fatal("expected error for unknown skill subcommand")
	}
}
