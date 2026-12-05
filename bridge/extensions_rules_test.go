package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/BurntSushi/toml"
	"github.com/charmbracelet/x/ansi"
)

func rulesTestWrite(t *testing.T, path, contents string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func rulesTestCodex(t *testing.T, name string) (extensionScope, string) {
	t.Helper()
	svc := harborService{}
	p, err := svc.CreateProfile(profileCreateRequest{Name: name, Kind: profileIsolated})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := bindingOf(p, "codex")
	if err != nil {
		t.Fatal(err)
	}
	env, err := svc.ResolveProfileClient(profileClientRequest{Binding: binding})
	if err != nil {
		t.Fatal(err)
	}
	return extensionScope{EnvKind: extEnvCodex, Binding: &binding}, env.Home
}

func rulesTestInspect(t *testing.T, scope extensionScope) rulesSnapshot {
	t.Helper()
	snap, err := (harborService{}).InspectRulesV2(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func rulesTestEntry(t *testing.T, snap rulesSnapshot, path string) rulesEntry {
	t.Helper()
	for _, entry := range snap.Entries {
		if entry.Path == path {
			return entry
		}
	}
	t.Fatalf("missing %s in %+v", path, snap.Entries)
	return rulesEntry{}
}

func TestExtensionsRulesCodexAndGitChain(t *testing.T) {
	home, _, _, repo := setupIsolatedExtTestEnv(t)
	ctx := context.Background()
	svc := harborService{}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	worktree := filepath.Join(filepath.Dir(repo), "linked")
	runGit("worktree", "add", "--orphan", "-b", "linked", worktree)

	first, firstHome := rulesTestCodex(t, "First")
	second, secondHome := rulesTestCodex(t, "Second")
	firstRule := rulesTestWrite(t, filepath.Join(firstHome, rulesFileName), "first")
	firstOverride := rulesTestWrite(t, filepath.Join(firstHome, rulesOverride), "replacement")
	firstAgent := rulesTestWrite(t, filepath.Join(firstHome, "agents/review.toml"), "personal agent")
	secondAgent := rulesTestWrite(t, filepath.Join(secondHome, "agents/other.toml"), "second agent")
	rulesTestWrite(t, filepath.Join(home, ".agents", rulesFileName), "shared personal")
	rulesTestWrite(t, filepath.Join(home, ".agents/agents/review.md"), "shared agent")
	rulesTestWrite(t, filepath.Join(filepath.Dir(repo), rulesFileName), "outside")

	for _, root := range []string{repo, worktree} {
		t.Run(filepath.Base(root), func(t *testing.T) {
			rootRule := rulesTestWrite(t, filepath.Join(root, rulesFileName), "root")
			rootOverride := rulesTestWrite(t, filepath.Join(root, rulesOverride), "")
			midRule := rulesTestWrite(t, filepath.Join(root, "pkg", rulesFileName), "parent")
			rootAgent := rulesTestWrite(t, filepath.Join(root, ".codex/agents/review.toml"), "root agent")
			project := filepath.Join(root, "pkg/api")
			projectAgent := rulesTestWrite(t, filepath.Join(project, ".codex/agents/review.toml"), "current agent")
			rulesTestWrite(t, filepath.Join(root, "sibling", rulesFileName), "sibling")
			rulesTestWrite(t, filepath.Join(project, "deeper", rulesFileName), "descendant")
			rulesTestWrite(t, filepath.Join(project, ".codex/agents/deeper/tool.toml"), "nested")
			rulesTestWrite(t, filepath.Join(project, "GEMINI.md"), "other client")
			first.ProjectDir = project
			snap := rulesTestInspect(t, first)
			leaf := filepath.Join(project, rulesFileName)
			if len(snap.Entries) != 9 || rulesTestEntry(t, snap, leaf).Exists {
				t.Fatalf("unexpected selected chain: %+v", snap.Entries)
			}
			for path, want := range map[string]string{firstOverride: "Override active", firstRule: "Shadowed", rootOverride: "Override empty", rootRule: "Shadowed", midRule: ""} {
				if got := rulesTestEntry(t, snap, path).Priority; got != want {
					t.Fatalf("%s priority = %q, want %q", path, got, want)
				}
			}
			for path, source := range map[string]string{firstAgent: "Personal", rootAgent: "Project · .", projectAgent: "Project · pkg/api"} {
				if entry := rulesTestEntry(t, snap, path); entry.Name != "review" || entry.Source != source {
					t.Fatalf("incorrect agent identity: %+v", entry)
				}
			}
			shared := rulesTestInspect(t, extensionScope{EnvKind: extEnvShared, ProjectDir: project})
			if len(shared.Entries) != 3 || rulesTestEntry(t, shared, rootRule).Priority != "" {
				t.Fatalf("unexpected Shared entries: %+v", shared.Entries)
			}
			rulesTestEntry(t, shared, midRule)
			rulesTestEntry(t, shared, leaf)
		})
	}
	snap := rulesTestInspect(t, second)
	if len(snap.Entries) != 2 || rulesTestEntry(t, snap, filepath.Join(secondHome, rulesFileName)).Exists {
		t.Fatalf("second Profile leaked entries: %+v", snap.Entries)
	}
	rulesTestEntry(t, snap, secondAgent)
	if _, err := svc.ResolveExtensionConfigPathV2(ctx, second, extCatRules, firstRule); err == nil {
		t.Fatal("second Profile accepted first Profile's rule path")
	}

	plain := filepath.Join(filepath.Dir(repo), "plain")
	plainRule := rulesTestWrite(t, filepath.Join(plain, rulesFileName), "non-git project")
	snap = rulesTestInspect(t, extensionScope{ProjectDir: plain})
	if len(snap.Entries) != 1 || snap.Entries[0].Path != plainRule {
		t.Fatalf("non-Git directory searched above the project: %+v", snap.Entries)
	}
}

func TestExtensionsRulesAGYAndCLI(t *testing.T) {
	home, _, config, project := setupIsolatedExtTestEnv(t)
	scope := extensionScope{EnvKind: extEnvAGY, ProjectDir: project}
	rulesTestWrite(t, filepath.Join(project, ".git/HEAD"), "ref: refs/heads/main\n")
	leaf := filepath.Join(project, "pkg")
	legacy := rulesTestWrite(t, filepath.Join(home, ".gemini", rulesFileName), "private-rule-preview")
	projectRule := rulesTestWrite(t, filepath.Join(project, rulesFileName), "repo only")
	agentPaths := map[string]string{
		rulesTestWrite(t, filepath.Join(config, "agents/review.md"), "flat"):             "Personal · AGY config",
		rulesTestWrite(t, filepath.Join(config, "agents/review/agent.md"), "folder"):     "Personal · AGY config",
		rulesTestWrite(t, filepath.Join(project, ".agents/agents/review.md"), "project"): "Project · .",
		rulesTestWrite(t, filepath.Join(leaf, ".agents/agents/review/agent.md"), "leaf"): "Project · pkg",
	}
	rulesTestWrite(t, filepath.Join(project, ".agents/agents/ignored/sub/agent.md"), "too deep")
	rulesTestWrite(t, filepath.Join(project, ".agents/plugins/plugin/agents/ignored.md"), "plugin only")
	scope.ProjectDir = leaf
	snap := rulesTestInspect(t, scope)
	if len(snap.Entries) != 7 || !rulesTestEntry(t, snap, legacy).Exists {
		t.Fatalf("unexpected AGY entries: %+v", snap.Entries)
	}
	rulesTestEntry(t, snap, projectRule)
	for path, source := range agentPaths {
		if entry := rulesTestEntry(t, snap, path); entry.Kind != rulesKindAgent || entry.Name != "review" || entry.Source != source {
			t.Fatalf("unexpected agent: %+v", entry)
		}
	}
	defaultRule := rulesTestWrite(t, filepath.Join(config, rulesFileName), "default rule")
	snap = rulesTestInspect(t, scope)
	if !rulesTestEntry(t, snap, defaultRule).Exists || len(snap.Entries) != 8 {
		t.Fatalf("default and legacy rules were not both listed: %+v", snap.Entries)
	}

	svc := harborService{}
	run := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if err := runExtensionsCommandWithIO(context.Background(), svc, svc, args, &out, &stderr); err != nil {
			t.Fatalf("ah ext %v: %v\n%s", args, err, stderr.String())
		}
		if strings.Contains(out.String(), "private-rule-preview") {
			t.Fatal("CLI exposed file contents")
		}
		return out.String()
	}
	table := run("list", "rules", "--env", "agy", "--project", leaf)
	if !strings.Contains(table, defaultRule) || !strings.Contains(table, "Project · pkg") {
		t.Fatalf("rules table missing paths or sources:\n%s", table)
	}
	var fromCLI rulesSnapshot
	if err := json.Unmarshal([]byte(run("list", "rules", "--env", "agy", "--project", leaf, "--json")), &fromCLI); err != nil {
		t.Fatal(err)
	}
	if len(fromCLI.Entries) != len(snap.Entries) {
		t.Fatalf("CLI rows differ: %+v", fromCLI.Entries)
	}
	for _, entry := range snap.Entries {
		listed := rulesTestEntry(t, fromCLI, entry.Path)
		if listed.Source != entry.Source || listed.Exists != entry.Exists || listed.Kind != entry.Kind {
			t.Fatalf("CLI row differs from the inspected entry: %+v, %+v", listed, entry)
		}
	}
	var status extensionStatusSummary
	if err := json.Unmarshal([]byte(run("status", "--env", "agy", "--project", leaf, "--json")), &status); err != nil || status.RulesCount != 7 {
		t.Fatalf("expected seven existing entries in status: %+v, %v", status, err)
	}
	if table := run("list", "rules"); !strings.Contains(table, "--project") || !strings.Contains(table, "--env") {
		t.Fatalf("missing Shared CLI guidance:\n%s", table)
	}
	if table := run("list", "rules", "--project", leaf); !strings.Contains(table, projectRule) || strings.Contains(table, defaultRule) {
		t.Fatalf("unexpected shared list:\n%s", table)
	}
	custom := filepath.Join(filepath.Dir(home), "agy-custom", "config")
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", custom)
	scope = extensionScope{EnvKind: extEnvAGY}
	snap = rulesTestInspect(t, scope)
	if len(snap.Entries) != 1 || snap.Entries[0].Path != legacy {
		t.Fatalf("custom config exposed the default config: %+v", snap.Entries)
	}
	path, err := svc.CreateRulesV2(context.Background(), scope, snap.Targets[0], "")
	if err != nil || path != filepath.Join(custom, rulesFileName) {
		t.Fatalf("create in configured AGY directory: %q, %v", path, err)
	}
}

func rulesTestModel(t *testing.T, scope extensionScope) harborModel {
	t.Helper()
	m := newHarborModel(harborService{})
	t.Cleanup(m.cancelRefresh)
	m.screen = "extensions"
	m.ext = extensionState{initialized: true, category: extCatRules, scope: scope}
	load := m.beginCurrentCategoryLoad(false)
	return settleApp(m, load).(harborModel)
}

func rulesTestKey(m harborModel, key string) harborModel {
	next, cmd := m.Update(uiKey(key))
	return settleApp(next, cmd).(harborModel)
}

func TestExtensionsRulesCreateAndPreview(t *testing.T) {
	_, _, config, project := setupIsolatedExtTestEnv(t)
	scope, codexHome := rulesTestCodex(t, "Work")
	scope.ProjectDir = project
	m := rulesTestModel(t, extensionScope{EnvKind: extEnvShared})
	for _, width := range []int{41, 105} {
		m.width, m.height = width, 24
		view := ansi.Strip(m.View().Content)
		if !strings.Contains(view, "Press w to choose a project, or e") || !strings.Contains(view, "custom agents") {
			t.Fatalf("missing Shared guidance at width %d:\n%s", width, view)
		}
	}
	if m = rulesTestKey(m, "a"); m.screen != "extensions" {
		t.Fatal("Shared without a project offered a creation form")
	}
	nextScope := m.switchExtensionScope(extensionScope{EnvKind: extEnvShared, ProjectDir: project})
	m = settleApp(m, nextScope).(harborModel)
	m = rulesTestKey(m, "a")
	rulePath := filepath.Join(project, rulesFileName)
	if view := ansi.Strip(m.View().Content); m.screen != "extensions-add" || !strings.Contains(strings.Join(strings.Fields(view), ""), rulePath) {
		t.Fatalf("create form did not show Shared project destination:\n%s", view)
	}
	m = rulesTestKey(m, "esc")
	if _, err := os.Stat(rulePath); !os.IsNotExist(err) {
		t.Fatalf("cancel created a file: %v", err)
	}
	m = rulesTestKey(rulesTestKey(m, "a"), "enter")
	if !rulesTestEntry(t, *m.ext.rules, rulePath).Exists {
		t.Fatal("missing project rule after create refresh")
	}

	for _, tc := range []struct {
		scope extensionScope
		path  string
	}{
		{scope, filepath.Join(codexHome, "agents/reviewer.toml")},
		{extensionScope{EnvKind: extEnvAGY, ProjectDir: project}, filepath.Join(config, "agents/reviewer/agent.md")},
	} {
		m = rulesTestModel(t, tc.scope)
		m.width, m.height = 145, 32
		m = rulesTestKey(rulesTestKey(m, "a"), "tab")
		m = rulesTestKey(m, "../escape")
		m = rulesTestKey(m, "enter")
		if view := ansi.Strip(m.View().Content); m.screen != "extensions-add" || !strings.Contains(view, "enter an agent name") {
			t.Fatalf("unsafe name accepted:\n%s", view)
		}
		m.input.SetValue("reviewer")
		if view := ansi.Strip(m.View().Content); !strings.Contains(strings.Join(strings.Fields(view), ""), tc.path) {
			t.Fatalf("create form did not show full destination:\n%s", view)
		}
		m = rulesTestKey(m, "enter")
		entry := rulesTestEntry(t, *m.ext.rules, tc.path)
		if !entry.Exists || m.screen != "extensions" {
			t.Fatalf("agent missing after create: %+v", entry)
		}
		if tc.scope.EnvKind == extEnvCodex {
			var agent struct {
				Name, Description string
				Instructions      string `toml:"developer_instructions"`
			}
			if _, err := toml.Decode(entry.Preview, &agent); err != nil || agent.Name != "reviewer" || agent.Description == "" || agent.Instructions == "" {
				t.Fatalf("invalid native Codex template: %+v, %v", agent, err)
			}
		} else if !strings.HasPrefix(entry.Preview, "---\nname: \"reviewer\"\ndescription: ") || !strings.Contains(entry.Preview, "\n---\n\n# Instructions\n") {
			t.Fatalf("invalid native AGY template: %q", entry.Preview)
		}
		if tc.scope.EnvKind == extEnvAGY && m.ext.notice != "Created reviewer." {
			t.Fatalf("AGY creation notice lost the agent name: %q", m.ext.notice)
		}
		m.ext.cursor = slices.IndexFunc(m.ext.rules.Entries, func(e rulesEntry) bool { return e.Path == tc.path })
		if view := ansi.Strip(m.View().Content); !strings.Contains(view, "Describe this agent.") {
			t.Fatalf("wide preview missing file contents:\n%s", view)
		}
		m.width, m.height = 41, 20
		m = rulesTestKey(m, "enter")
		if view := ansi.Strip(m.View().Content); m.screen != "extensions-detail" || !strings.Contains(view, "Describe this agent.") {
			t.Fatalf("narrow details missing file contents:\n%s", view)
		}
	}

	svc := harborService{}
	ctx := context.Background()
	snap := rulesTestInspect(t, scope)
	personal := snap.Targets[slices.IndexFunc(snap.Targets, func(target rulesCreateTarget) bool { return target.suffix == ".toml" })]
	for _, name := range []string{"../escape", "/escape", "new/agent", ".."} {
		if _, err := svc.CreateRulesV2(ctx, scope, personal, name); err == nil {
			t.Fatalf("service accepted invalid agent name %q", name)
		}
	}
	if _, err := svc.CreateRulesV2(ctx, scope, personal, "reviewer"); !os.IsExist(err) {
		t.Fatalf("expected an existing agent to be preserved: %v", err)
	}
	if _, err := svc.CreateRulesV2(ctx, extensionScope{EnvKind: extEnvShared}, personal, "outside"); err == nil {
		t.Fatal("Shared accepted a Codex Profile destination")
	}

	projectAgent := snap.Targets[slices.IndexFunc(snap.Targets, func(target rulesCreateTarget) bool { return target.location.root == project })]
	outside := extTestRealTempDir(t)
	if err := os.Symlink(outside, filepath.Join(project, ".codex")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRulesV2(ctx, scope, projectAgent, "outside"); err == nil {
		t.Fatal("creation accepted a project directory symlink outside the scope")
	}
	outsideAgent := rulesTestWrite(t, filepath.Join(outside, "agents/outside.toml"), "outside")
	if _, err := svc.ResolveExtensionConfigPathV2(ctx, scope, extCatRules, filepath.Join(project, ".codex/agents/outside.toml")); err == nil {
		t.Fatalf("editor accepted a path pointing at %s", outsideAgent)
	}
}

type rulesEditorTestModel struct{ harborModel }

func (m rulesEditorTestModel) Init() tea.Cmd {
	return func() tea.Msg { return uiKey("E") }
}

func (m rulesEditorTestModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.harborModel.Update(msg)
	m.harborModel = next.(harborModel)
	if _, ok := msg.(appExtRulesLoaded); ok {
		return m, tea.Quit
	}
	return m, cmd
}

func rulesTestRunEditor(t *testing.T, m harborModel) harborModel {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p := tea.NewProgram(rulesEditorTestModel{m}, tea.WithoutRenderer(), tea.WithOutput(io.Discard),
		tea.WithInput(strings.NewReader("")), tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithWindowSize(m.width, m.height))
	final, err := p.Run()
	if err != nil {
		t.Fatal(err)
	}
	return final.(rulesEditorTestModel).harborModel
}

func TestExtensionsRulesEditorExitRefresh(t *testing.T) {
	home, _, config, _ := setupIsolatedExtTestEnv(t)
	t.Setenv("ANTIGRAVITY_CLI_CONFIG_DIR", "")
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	editor := rulesTestWrite(t, filepath.Join(home, "fake-editor"), "#!/bin/sh\n"+
		"test \"$#\" -eq 2 && test \"$1\" = --fixture || exit 2\n"+
		"printf '%s' \"$2\" > \"$HOME/edited-path\"\n"+
		"printf 'refreshed by editor\\n' > \"$2\"\n")
	if err := os.Chmod(editor, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", editor+" --fixture")
	t.Setenv("EDITOR", "/missing-editor")
	m := rulesTestModel(t, extensionScope{EnvKind: extEnvAGY})
	path := filepath.Join(config, rulesFileName)
	if rulesTestEntry(t, *m.ext.rules, path).Exists {
		t.Fatal("missing rule was reported present")
	}
	m = rulesTestKey(m, "enter")
	m = rulesTestRunEditor(t, m)
	got, err := os.ReadFile(filepath.Join(home, "edited-path"))
	if err != nil || string(got) != path {
		t.Fatalf("editor received %q, want %q (%v)", got, path, err)
	}
	if entry := rulesTestEntry(t, *m.ext.rules, path); !entry.Exists || entry.Preview != "refreshed by editor\n" {
		t.Fatalf("editor exit did not refresh cached preview: %+v", entry)
	}
	if m.screen != "extensions-detail" || !strings.Contains(ansi.Strip(m.View().Content), "refreshed by editor") {
		t.Fatalf("editor exit did not refresh the open detail:\n%s", m.View().Content)
	}
}

func TestExtensionsRulesProjectSymlinkEditor(t *testing.T) {
	home, _, _, repo := setupIsolatedExtTestEnv(t)
	rulesTestWrite(t, filepath.Join(repo, ".git/HEAD"), "ref: refs/heads/main\n")
	project := filepath.Join(repo, "pkg", "leaf")
	rulesTestWrite(t, filepath.Join(project, "README.md"), "project")
	target := rulesTestWrite(t, filepath.Join(repo, "team-rules.md"), "linked rule")
	outside := rulesTestWrite(t, filepath.Join(filepath.Dir(repo), "outside.md"), "outside")
	link := filepath.Join(project, rulesFileName)
	escape := filepath.Join(repo, "pkg", rulesFileName)
	for path, dest := range map[string]string{link: target, escape: outside} {
		rel, err := filepath.Rel(filepath.Dir(path), dest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(rel, path); err != nil {
			t.Fatal(err)
		}
	}
	scope := extensionScope{EnvKind: extEnvShared, ProjectDir: project}
	snap := rulesTestInspect(t, scope)
	if len(snap.Entries) != 1 || rulesTestEntry(t, snap, link).Preview != "linked rule" {
		t.Fatalf("repo-confined symlink was not the only listed rule: %+v", snap.Entries)
	}
	if _, err := (harborService{}).ResolveExtensionConfigPathV2(context.Background(), scope, extCatRules, escape); err == nil {
		t.Fatal("editor accepted a symlink outside the repository")
	}
	editor := rulesTestWrite(t, filepath.Join(home, "fake-editor"), "#!/bin/sh\n"+
		"printf '%s' \"$1\" > \"$HOME/edited-path\"\n"+
		"printf 'updated rule' > \"$1\"\n")
	if err := os.Chmod(editor, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", editor)
	m := rulesTestRunEditor(t, rulesTestModel(t, scope))
	got, err := os.ReadFile(filepath.Join(home, "edited-path"))
	if err != nil || string(got) != target {
		t.Fatalf("editor received %q, want symlink target %q (%v)", got, target, err)
	}
	if entry := rulesTestEntry(t, *m.ext.rules, link); entry.Preview != "updated rule" {
		t.Fatalf("symlink preview did not reload: %+v", entry)
	}
	if _, err := os.Readlink(link); err != nil {
		t.Fatalf("editing replaced the symlink: %v", err)
	}
}

func TestExtensionsRulesDeclaredAgentNames(t *testing.T) {
	_, _, config, _ := setupIsolatedExtTestEnv(t)
	codexScope, codexHome := rulesTestCodex(t, "Work")
	agyScope := extensionScope{EnvKind: extEnvAGY}
	for _, tc := range []struct {
		scope      extensionScope
		path, body string
		want       string
	}{
		{codexScope, filepath.Join(codexHome, "agents/long.toml"), "name = 'declared-review'\ndeveloper_instructions = '''" + strings.Repeat("x", rulesPreviewSize) + "'''", "declared-review"},
		{codexScope, filepath.Join(codexHome, "agents/other.toml"), "name = 'declared-review'", "declared-review"},
		{codexScope, filepath.Join(codexHome, "agents/bad.toml"), "name = 'wrong'\ninvalid = [", "bad"},
		{codexScope, filepath.Join(codexHome, "agents/missing.toml"), "description = 'missing name'", "missing"},
		{agyScope, filepath.Join(config, "agents/flat.md"), "---\r\nname: 'declared-review' # comment\r\n---\r\n# Agent", "declared-review"},
		{agyScope, filepath.Join(config, "agents/nested/agent.md"), "---\nsettings:\n  name: ignored\nname: declared-review # comment\n---\nname: ignored", "declared-review"},
		{agyScope, filepath.Join(config, "agents/quoted.md"), "---\nname: \"docs # triage\" # comment\n---\n", "docs # triage"},
		{agyScope, filepath.Join(config, "agents/broken/agent.md"), "---\nname: 'unclosed quote\n---\n", "broken"},
		{agyScope, filepath.Join(config, "agents/unclosed.md"), "---\nname: ignored\n", "unclosed"},
		{agyScope, filepath.Join(config, "agents/absent.md"), "---\nsettings:\n  name: ignored\n---\n", "absent"},
	} {
		rulesTestWrite(t, tc.path, tc.body)
		if entry := rulesTestEntry(t, rulesTestInspect(t, tc.scope), tc.path); entry.Name != tc.want {
			t.Fatalf("%s name = %q, want %q", tc.path, entry.Name, tc.want)
		}
	}
	for _, scope := range []extensionScope{codexScope, agyScope} {
		m := rulesTestModel(t, scope)
		m.ext.filter = "declared-review"
		entries, count, _ := m.extBuildEntries()
		if count != 2 || entries[0].rule.Path == entries[1].rule.Path || !strings.Contains(ansi.Strip(m.View().Content), "declared-review") {
			t.Fatalf("declared names did not render or retain both search matches: %+v", entries)
		}
	}
}

func TestExtensionsRulesRefreshRetainsSelection(t *testing.T) {
	_, _, config, _ := setupIsolatedExtTestEnv(t)
	const body = "---\nname: zzzzzz-x\n---\n"
	agents := filepath.Join(config, "agents")
	before := rulesTestWrite(t, filepath.Join(agents, "b.md"), body)
	selected := rulesTestWrite(t, filepath.Join(agents, "c.md"), body)
	m := rulesTestModel(t, extensionScope{EnvKind: extEnvAGY})
	m.ext.cursor = 2
	checkSelection := func(wantIndex int) {
		t.Helper()
		entry, ok := m.selectedExtEntry()
		if !ok || entry.rule.Path != selected || m.ext.cursor != wantIndex {
			t.Fatalf("refresh lost selected path %q at index %d: %+v", selected, wantIndex, entry.rule)
		}
	}
	refresh := func() {
		cmd := m.beginCurrentCategoryLoad(true)
		m = settleApp(m, cmd).(harborModel)
	}
	rulesTestWrite(t, filepath.Join(agents, "a.md"), body)
	refresh()
	checkSelection(3)
	m = rulesTestKey(m, "enter")
	if err := os.Remove(before); err != nil {
		t.Fatal(err)
	}
	refresh()
	checkSelection(2)
	m.ext.filter = "zzzzzz-x"
	entries, _, _ := m.extBuildEntries()
	m.ext.cursor = slices.IndexFunc(entries, func(entry extListEntry) bool { return entry.rule.Path == selected })
	checkSelection(m.ext.cursor)
	rulesTestWrite(t, selected, "---\nname: renamed\n---\n")
	refresh()
	checkSelection(2)
	if m.screen != "extensions-detail" {
		t.Fatal("refresh closed detail after only the agent name changed")
	}
	if err := os.Remove(selected); err != nil {
		t.Fatal(err)
	}
	refresh()
	if m.screen != "extensions" {
		t.Fatalf("detail stayed open after its file disappeared: %q", m.screen)
	}
}
