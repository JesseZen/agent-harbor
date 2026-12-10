package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

const claudeFixtureFlags = "--effort <level>   Effort (low, medium, high, xhigh, max)\n--permission-mode <mode> Permission mode\n  (choices: \"manual\", \"plan\")\n--other <value>   (old-value)\n"

func fixtureClaudeOptionHelp(t *testing.T, f claudeStageFixture, help string) {
	t.Helper()
	path := filepath.Join(f.bin, "claude")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := "#!/bin/sh\n"
	stub := p + "if [ \"$1\" = --help ]; then\n/bin/cat <<'HELP'\n" + help + "\nHELP\nexit 0\nfi\n"
	writeClaudeFixture(t, path, stub+strings.TrimPrefix(string(b), p))
}

func TestClaudeOptionsBoundedStateModel(t *testing.T) {
	ops := []string{"E-", "E+", "M-", "M+", "reset", "save", "cancel"}
	// Full two-row product plus a saved snapshot; independent arithmetic oracle.
	for e := range claudeEfforts {
		for p := range claudeModes {
			for se := range claudeEfforts {
				for sp := range claudeModes {
					for _, op := range ops {
						ed := claudeLaunchEditor{value: claudeOptions{claudeEfforts[e], claudeModes[p]}, initial: claudeOptions{claudeEfforts[se], claudeModes[sp]}, returnScreen: "new-form"}
						m := newHarborModel(&fakeApplicationService{})
						m.screen = claudeOptionsScreen
						m.claudeLaunch = ed
						m.draft.ClaudeOptions = ed.initial.saved()
						key := ""
						we, wp, wsE, wsP := e, p, se, sp
						switch op {
						case "E-":
							key = "left"
							we = (e + 5) % 6
						case "E+":
							key = "right"
							we = (e + 1) % 6
						case "M-":
							key = "left"
							m.claudeLaunch.field = 1
							wp = (p + 2) % 3
						case "M+":
							key = "right"
							m.claudeLaunch.field = 1
							wp = (p + 1) % 3
						case "reset":
							key = "ctrl+r"
							we, wp = 0, 0
						case "save":
							key = "ctrl+s"
							wsE, wsP = e, p
						case "cancel":
							key = "esc"
						}
						n, _, ok := m.claudeOptionsInput(uiKey(key))
						if !ok {
							t.Fatal("key ignored", key)
						}
						next := n.(harborModel)
						want := claudeOptions{claudeEfforts[wsE], claudeModes[wsP]}
						if claudeOptionsValue(next.draft.ClaudeOptions) != want || ((next.draft.ClaudeOptions == nil) != (want == (claudeOptions{}))) {
							t.Fatalf("%v: saved %+v, want %+v", op, next.draft.ClaudeOptions, want)
						}
						if op != "save" && op != "cancel" {
							if next.claudeLaunch.value != (claudeOptions{claudeEfforts[we], claudeModes[wp]}) {
								t.Fatalf("%s transitions incorrectly: %+v", op, next.claudeLaunch)
							}
						} else if next.screen != "new-form" {
							t.Fatalf("%s returned to %s", op, next.screen)
						}
					}
				}
			}
		}
	}
}

func TestClaudeOptionsArgvAndHelpGuard(t *testing.T) {
	f := newClaudeStageFixture(t)
	bin := filepath.Join(f.bin, "claude")
	fixtureClaudeOptionHelp(t, f, claudeFixtureFlags)
	for _, e := range claudeEfforts {
		for _, p := range claudeModes {
			o := claudeOptions{e, p}
			args, err := o.launchArgs(bin, f.project, os.Environ())
			if err != nil {
				t.Fatal(o, err)
			}
			var want []string
			if e != "" {
				want = append(want, "--effort", e)
			}
			if p != "" {
				want = append(want, "--permission-mode", p)
			}
			if !reflect.DeepEqual(args, want) {
				t.Fatalf("%+v => %q want %q", o, args, want)
			}
			rec := session{CLI: claudeClient, ClaudeOptions: o.saved()}
			raw, err := json.Marshal(rec)
			var s session
			if err != nil || json.Unmarshal(raw, &s) != nil || claudeOptionsValue(s.ClaudeOptions) != o || bytes.Contains(raw, []byte("claude_options")) != (o != (claudeOptions{})) {
				t.Fatalf("record round trip %+v", o)
			}
		}
	}
	if args, err := (claudeOptions{}).launchArgs("/missing/program", f.project, nil); err != nil || len(args) != 0 {
		t.Fatal("inherited probed", args, err)
	}
	check := func(e, p string) bool {
		o := claudeOptions{e, p}
		if o.validate(claudeClient) != nil {
			a, err := o.launchArgs("/missing/program", f.project, nil)
			return len(a) == 0 && err != nil && !strings.Contains(err.Error(), "cannot verify")
		}
		return true
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"auto", "acceptEdits", "dontAsk", "bypassPermissions", "--flag", "plan\nextra"} {
		if (claudeOptions{PermissionMode: s}).validate(claudeClient) == nil {
			t.Fatalf("unsupported mode %q accepted", s)
		}
	}
	for _, tc := range []struct{ flag, value string }{{"--effort", "manual"}, {"--effort", "old-value"}, {"--permission-mode", "old-value"}, {"--permission-mode", "xhigh"}} {
		if claudeFlagAllows(claudeFixtureFlags, tc.flag, tc.value) {
			t.Fatalf("%s accepted unrelated value %s", tc.flag, tc.value)
		}
	}
}

func TestClaudeOptionsTUIFromNewAndStoppedSessions(t *testing.T) {
	f, b, s := claudeTUIFixture(t)
	for _, size := range [][2]int{{120, 36}, {77, 22}, {46, 15}} {
		m := newHarborModel(f)
		m.width, m.height = size[0], size[1]
		m.environment = *f.Env
		m.formActive = true
		m.formPane = "left"
		m.screen = "new-form"
		m.formFocus = formOptions
		m.draft = sessionDraft{Client: claudeClient, Directory: f.Env.Directory, Connection: "local", Profile: &b}
		m.profiles = f.ProfileRecords
		m = claudeTUIKey(m, "enter")
		requireClaudeTUIView(t, m, "Launch options", "Effort", "Permission mode")
		m = claudeTUIKey(m, "right")
		m = claudeTUIKey(m, "down")
		m = claudeTUIKey(m, "left")
		m = claudeTUIKey(m, "ctrl+s")
		want := claudeOptions{"low", "plan"}
		if m.screen != "new-form" || claudeOptionsValue(m.draft.ClaudeOptions) != want {
			t.Fatalf("draft %+v, screen %s", m.draft.ClaudeOptions, m.screen)
		}
		m = claudeTUIKey(m, "enter")
		m = claudeTUIKey(m, "ctrl+r")
		m = claudeTUIKey(m, "esc")
		if claudeOptionsValue(m.draft.ClaudeOptions) != want {
			t.Fatal("cancel mutated draft")
		}
		s.Runtime.Presence = "confirmed_exit"
		s.ClaudeOptions = want.saved()
		m.sessions = []sessionView{s}
		m.screen = "sessions"
		m = claudeTUIKey(m, "O")
		requireClaudeTUIView(t, m, "Launch options", "low", "plan")
		m = claudeTUIKey(m, "esc")
		if m.screen != "sessions" {
			t.Fatal("bad return", m.screen)
		}
	}
	for _, presence := range []string{"observed", "unknown", ""} {
		s.Runtime.Presence = presence
		if canEditClaudeOptions(s) {
			t.Fatal("not confirmed stopped", presence)
		}
	}
}

func TestClaudeOptionsCapturedClientAndReset(t *testing.T) {
	f := newClaudeStageFixture(t)
	fixtureClaudeOptionHelp(t, f, claudeFixtureFlags)
	binding := f.createProfile(t)
	cli := f.cli(t)
	args := []string{"new", "--client", "claude", "--profile", binding.ProfileID, "--dir", f.project, "--recovery-setup", "skip", "--effort", "high", "--permission-mode", "plan", "--yes"}
	if out, err := cli.command(args...); err != nil {
		t.Fatalf("create: %s (%v)", out, err)
	}
	rec := cli.sessions()
	if len(rec) != 1 {
		t.Fatal("records", len(rec))
	}
	s := rec[0]
	want := claudeOptions{"high", "plan"}
	if claudeOptionsValue(s.ClaudeOptions) != want {
		t.Fatal("persisted", s.ClaudeOptions)
	}
	b, err := os.ReadFile(filepath.Join(f.root, "launched"))
	if err != nil || !strings.HasSuffix(string(b), "\n--effort high --permission-mode plan\n") {
		t.Fatalf("actual child invocation: %q %v", b, err)
	}
	t.Log("Captured Claude argv: --effort high --permission-mode plan")
	// Force a help mismatch: existing data, including routing, must remain unchanged.
	fixtureClaudeOptionHelp(t, f, strings.ReplaceAll(claudeFixtureFlags, "xhigh, ", ""))
	v, err := f.service.Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	v.Runtime.Presence = "confirmed_exit"
	err = f.service.SaveSessionClaudeOptions(v, claudeOptions{"xhigh", "manual"})
	if err == nil || !strings.Contains(err.Error(), "does not advertise") {
		t.Fatal("unadvertised option allowed", err)
	}
	same, err := getSession(s.ID)
	if err != nil || !sameSession(same, s) {
		t.Fatal("failed edit modified state", err)
	}
	// Reset remains possible with a binary that no longer advertises either option.
	if err := f.service.SaveSessionClaudeOptions(v, claudeOptions{}); err != nil {
		t.Fatal(err)
	}
	current, err := getSession(s.ID)
	if err != nil || current.ClaudeOptions != nil || current.MagpieModel != s.MagpieModel || !sameProfileBinding(current.Profile, s.Profile) {
		t.Fatal("reset damaged identity", err)
	}
}

func TestClaudeOptionsMagpiePreservesRouteAndResume(t *testing.T) {
	f := newClaudeStageFixture(t)
	_, instance := newClaudeStage3Gateway(t, "")
	s := f.stage3ReadySession(t, instance)
	// The real Harbor pane launcher constructs the model route and resume argv.
	// This fixture observes them without using accounts or running a model.
	path := filepath.Join(f.bin, "claude")
	writeClaudeFixture(t, path, `#!/bin/sh
case "$*" in
  --version) echo '2.1.337 (Claude Code)';exit 0;;
  'agents --json') echo '[]';exit 0;;
esac
[ "$1" = "--settings" ] && [ -f "$2" ] && [ "$3" = "--model" ] || exit 12
shift 2; printf '%s\n' "$@" > "$HOME/magpie-option-argv"
`)
	fixtureClaudeOptionHelp(t, f, claudeFixtureFlags)
	cli := f.cli(t)
	opts := claudeOptions{"medium", "manual"}
	out, err := cli.command("edit", "--effort", "medium", "--permission-mode", "manual", "--json", s.ID)
	var result editSessionOutput
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.ReasoningEffort != "medium" || result.PermissionMode != "manual" || result.Restarted {
		t.Fatalf("edit output: %s (%v)", out, err)
	}
	after, err := getSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	copy := after
	copy.ClaudeOptions = nil
	copy.MetadataUpdatedAt = s.MetadataUpdatedAt // all durable edits advance this stamp
	if !sameSession(copy, s) {
		t.Fatal("changing options unexpectedly modified the recorded route, conversation, profile, or other session state")
	}
	cli.env = append(cli.env, "AGENT_HARBOR_BRIDGE_SESSION="+s.ID, "AGENT_HARBOR_BRIDGE_ACTION=query", "AGENT_HARBOR_BRIDGE_EXPECTED="+sessionStamp(after))
	if out, err := cli.command("_pane"); err != nil {
		t.Fatal(out, err)
	}
	b, err := os.ReadFile(filepath.Join(f.root, "magpie-option-argv"))
	want := "--model\n" + s.MagpieModel + "\n--effort\nmedium\n--permission-mode\nmanual\n--resume\n" + claudeFixtureA + "\n"
	if err != nil || string(b) != want {
		t.Fatalf("incorrect Magpie resume argv: %q %v", b, err)
	}
	if (sessionOptionsEdit{ClaudeOptions: &opts, ClaudeModel: "example/model"}).client() != "" {
		t.Fatal("mixed reviewed model route and launch override edit")
	}
	t.Log("Magpie validated settings path + recorded model + launch options + exact resume UUID at child process")
}
