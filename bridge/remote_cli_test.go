package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type remoteCLIFixture struct {
	testBridge
	machine remoteMachine
}

func newRemoteCLIFixture(t *testing.T) remoteCLIFixture {
	t.Helper()
	b := newTestBridge(t)
	writeExecScript(t, filepath.Join(b.root, "bin", "herdr"), `#!/bin/sh
test "$*" = "machine list --json" || { echo "unexpected local Herdr command: $*" >&2; exit 80; }
cat "$HOME/machines.json"
`)
	writeExecScript(t, filepath.Join(b.root, "bin", "ssh"), `#!/bin/sh
printf '%s\n' "$@" > "$HOME/ssh-args"
for command do :; done
eval "set -- $command"
printf '%s\n' "$@" > "$HOME/remote-args"
if test -f "$HOME/capture-ssh-stdin"; then
    cat > "$HOME/ssh-stdin"
elif IFS= read -r line || test -n "$line"; then
    echo "unexpected SSH stdin" >&2
    exit 81
fi
cat "$HOME/remote-stdout"
cat "$HOME/remote-stderr" >&2
if test -f "$HOME/wait-for-output"; then
    i=0
    while test ! -f "$HOME/output-read"; do
        i=$((i+1))
        test "$i" -lt 100 || exit 82
        sleep 0.05
    done
fi
exit "$(cat "$HOME/remote-exit")"
`)
	f := remoteCLIFixture{b, remoteMachine{
		ID: "build-id", Label: "Build Box", Target: "ssh://dev@build.example:2222",
		RemoteExecutable: "/srv/Harbor's workspace/herdr/bin/remote-herdr", Enabled: true,
	}}
	f.machines(f.machine)
	f.reply("", "", 0)
	return f
}

func (f remoteCLIFixture) write(name, data string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, name), []byte(data), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f remoteCLIFixture) machines(rows ...remoteMachine) {
	f.t.Helper()
	data, err := json.Marshal(rows)
	if err != nil {
		f.t.Fatal(err)
	}
	f.write("machines.json", string(data))
}

func (f remoteCLIFixture) reply(stdout, stderr string, code int) {
	f.t.Helper()
	f.write("remote-stdout", stdout)
	f.write("remote-stderr", stderr)
	f.write("remote-exit", fmt.Sprint(code))
}

func framedRemoteCLIOutput(stdout, stderr string) string {
	data := []byte(remoteCLIFrameMagic)
	for i, payload := range []string{stdout, stderr} {
		if payload != "" {
			data = append(data, '1'+byte(i))
			data = binary.BigEndian.AppendUint32(data, uint32(len(payload)))
			data = append(data, payload...)
		}
	}
	return string(data)
}

func (f remoteCLIFixture) process(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestBridgeProcess$", "--"}, args...)...)
	cmd.Env = f.env
	cmd.Stdin = strings.NewReader("must not be forwarded\n")
	return cmd
}

func (f remoteCLIFixture) run(args ...string) (int, string, string) {
	f.t.Helper()
	cmd := f.process(f.t.Context(), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			f.t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return code, stdout.String(), stderr.String()
}

func TestRemoteCLIResolution(t *testing.T) {
	f := newRemoteCLIFixture(t)
	sameLabel := f.machine
	sameLabel.ID, sameLabel.Enabled = "disabled-id", false
	idCollision := f.machine
	idCollision.ID, idCollision.Label, idCollision.Target = f.machine.Label, "Other", "other.example"
	f.machines(sameLabel, f.machine, idCollision)
	if code, _, stderr := f.run("--machine", f.machine.Label, "version"); code != 0 {
		t.Fatalf("exact ID: %d %s", code, stderr)
	}
	sshArgs := filepath.Join(f.root, "ssh-args")
	if got, err := os.ReadFile(sshArgs); err != nil || !strings.Contains(string(got), "\n--\nother.example\n") {
		t.Fatalf("ID lost to label: %s %v", got, err)
	}
	withSlash := f.machine
	withSlash.Target = "ssh://dev@build.example:2222/"
	f.machines(withSlash)
	if code, _, stderr := f.run("--machine", withSlash.ID, "version"); code != 0 {
		t.Fatalf("SSH URI with trailing slash: %d %s", code, stderr)
	}
	if got, err := os.ReadFile(sshArgs); err != nil || !strings.Contains(string(got), "\n--\n"+withSlash.Target+"\n") {
		t.Fatalf("SSH URI was changed: %s %v", got, err)
	}

	for _, tc := range []struct {
		name, selector, want string
		change               func(*remoteMachine)
	}{
		{"ambiguous even with disabled row", f.machine.Label, "ambiguous", func(*remoteMachine) {}},
		{"missing", "missing", "not found", func(*remoteMachine) {}},
		{"disabled", sameLabel.ID, "disabled", func(*remoteMachine) {}},
		{"missing executable", f.machine.ID, "remote_executable", func(m *remoteMachine) { m.RemoteExecutable = "" }},
		{"relative executable", f.machine.ID, "remote_executable", func(m *remoteMachine) { m.RemoteExecutable = "bin/herdr" }},
		{"executable newline", f.machine.ID, "remote_executable", func(m *remoteMachine) { m.RemoteExecutable += "\n" }},
		{"executable NUL", f.machine.ID, "remote_executable", func(m *remoteMachine) { m.RemoteExecutable += "\x00" }},
		{"executable leading whitespace", f.machine.ID, "remote_executable", func(m *remoteMachine) { m.RemoteExecutable = " " + m.RemoteExecutable }},
		{"target control", f.machine.ID, "invalid SSH target", func(m *remoteMachine) { m.Target += "\r" }},
		{"target option", f.machine.ID, "invalid SSH target", func(m *remoteMachine) { m.Target = "-oProxyCommand=bad" }},
		{"target pasted command", f.machine.ID, "invalid SSH target", func(m *remoteMachine) { m.Target = "ssh build.example" }},
		{"target bad port", f.machine.ID, "invalid SSH target", func(m *remoteMachine) { m.Target = "ssh://build.example:65536" }},
		{"target with two slashes", f.machine.ID, "invalid SSH target", func(m *remoteMachine) { m.Target += "//" }},
		{"bare target with slash", f.machine.ID, "invalid SSH target", func(m *remoteMachine) { m.Target = "build.example/" }},
		{"label remains raw", "Raw", "not found", func(m *remoteMachine) { m.Label = "Raw\r" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := f.machine
			tc.change(&row)
			f.machines(row, sameLabel)
			_ = os.Remove(sshArgs)
			code, stdout, stderr := f.run("--machine="+tc.selector, "version")
			if code != 1 || stdout != "" || !strings.Contains(stderr, tc.want) {
				t.Fatalf("preflight = %d %q %q", code, stdout, stderr)
			}
			if _, err := os.Stat(sshArgs); !os.IsNotExist(err) {
				t.Fatalf("preflight contacted SSH: %v", err)
			}
		})
	}
}

func TestRemoteCLIPreflight(t *testing.T) {
	f := newRemoteCLIFixture(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--machine"}, "requires a saved machine"},
		{[]string{"--machine", "", "version"}, "requires a saved machine"},
		{[]string{"--machine=", "version"}, "requires a saved machine"},
		{[]string{"--machine", "--version"}, "requires a saved machine"},
		{[]string{"--machine", "Build Box"}, "requires a Harbor subcommand"},
		{[]string{"--machine=Build Box", ""}, "requires a Harbor subcommand"},
		{[]string{"--machine=Build Box", "--machine", "Other", "version"}, "only be specified once"},
		{[]string{"--machine", "Build Box", "--machine=Other", "version"}, "only be specified once"},
		{[]string{"--machine", "--machine=Other", "version"}, "only be specified once"},
	} {
		if code, stdout, stderr := f.run(tc.args...); code != 1 || stdout != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("%q = %d %q %q", tc.args, code, stdout, stderr)
		}
	}
	if code, stdout, stderr := f.run("version", "--machine", "missing"); code != 0 || !strings.HasPrefix(stdout, "agent-harbor-bridge ") || stderr != "" {
		t.Fatalf("non-leading flag dispatched remotely: %d %q %q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(f.root, "ssh-args")); !os.IsNotExist(err) {
		t.Fatalf("preflight contacted SSH: %v", err)
	}
}

func TestRemoteCLIWorkspaceBackupAndRestore(t *testing.T) {
	f := newRemoteCLIFixture(t)
	f.write("capture-ssh-stdin", "")
	f.reply(framedRemoteCLIOutput("ok\n", ""), "", 0)
	for _, tc := range []struct {
		args  []string
		stdin bool
	}{
		{[]string{"backup", "init", "--password-stdin"}, true},
		{[]string{"backup", "snapshots", "--password-stdin"}, true},
		{[]string{"restore", "--dry-run", "--password-stdin"}, true},
		{[]string{"backup", "now", "--detach"}, false},
		{[]string{"backup", "replace-rollback", "--job-id", "fixture"}, false},
		{[]string{"workspace", "restore-status"}, false},
		{[]string{"workspace", "stop-status", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}, false},
		{[]string{"workspace", "launch-status", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}, false},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			args := append([]string{"--machine", f.machine.Label}, tc.args...)
			if code, out, stderr := f.run(args...); code != 0 || out != "ok\n" || stderr != "" {
				t.Fatalf("could not forward %q: %d %q %q", tc.args, code, out, stderr)
			}
			data, err := os.ReadFile(filepath.Join(f.root, "ssh-stdin"))
			if err != nil || (len(data) != 0) != tc.stdin {
				t.Fatal("unexpected SSH stdin behavior")
			}
			wire, err := os.ReadFile(filepath.Join(f.root, "remote-args"))
			if err != nil {
				t.Fatal(err)
			}
			forwarded := strings.Split(strings.TrimSuffix(string(wire), "\n"), "\n")
			if len(forwarded) != 3 {
				t.Fatalf("unexpected remote arguments: %d", len(forwarded))
			}
			encoded, err := base64.RawURLEncoding.DecodeString(forwarded[2])
			var got []string
			if err != nil || json.Unmarshal(encoded, &got) != nil || !slices.Equal(got, tc.args) {
				t.Fatal("remote invocation did not preserve the exact request")
			}
		})
	}
	if code, _, stderr := f.run("--machine", f.machine.Label, "backup", "prune"); code != 1 ||
		!strings.Contains(stderr, "are available via --machine") {
		t.Fatal("an unsupported backup command was accepted")
	}
}

func TestRemoteCLITransport(t *testing.T) {
	f := newRemoteCLIFixture(t)
	f.reply(framedRemoteCLIOutput("remote output\n", "remote own error\n"), "", 23)
	f.write("wait-for-output", "")
	payload := []string{"edit", "--name", "spaces 'quotes' \n中文 ; $HOME", "--", "--machine=literal", ""}
	cmd := f.process(t.Context(), append([]string{"--machine", f.machine.Label}, payload...)...)
	stdout, err := os.CreateTemp(f.root, "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	stderr, err := os.CreateTemp(f.root, "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var liveOut, liveErr []byte
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		liveOut, _ = os.ReadFile(stdout.Name())
		liveErr, _ = os.ReadFile(stderr.Name())
		if string(liveOut) == "remote output\n" && string(liveErr) == "remote own error\n" {
			break
		}
	}
	f.write("output-read", "")
	exit, ok := cmd.Wait().(*exec.ExitError)
	finalErr, _ := os.ReadFile(stderr.Name())
	if !ok || exit.ExitCode() != 23 || string(liveOut) != "remote output\n" || string(liveErr) != "remote own error\n" ||
		string(finalErr) != string(liveErr) {
		t.Fatalf("streaming or exit failure: exit=%v live=%q %q final=%q", exit, liveOut, liveErr, finalErr)
	}

	sshArgs, err := os.ReadFile(filepath.Join(f.root, "ssh-args"))
	if err != nil {
		t.Fatal(err)
	}
	wantSSH := []string{"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4",
		"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o",
		"ControlMaster=no", "-o", "ControlPath=none", "-o", "ConnectTimeout=10", "--", f.machine.Target}
	if !strings.HasPrefix(string(sshArgs), strings.Join(wantSSH, "\n")+"\n") {
		t.Fatalf("SSH arguments = %s", sshArgs)
	}
	remoteArgs, err := os.ReadFile(filepath.Join(f.root, "remote-args"))
	if err != nil {
		t.Fatal(err)
	}
	forwarded := strings.Split(strings.TrimSuffix(string(remoteArgs), "\n"), "\n")
	if len(forwarded) != 3 || forwarded[0] != f.machine.RemoteExecutable || forwarded[1] != "_harbor-cli" ||
		strings.HasPrefix(forwarded[2], "-") {
		t.Fatalf("remote invocation = %q", forwarded)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(forwarded[2])
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal(decoded, &got); err != nil || !slices.Equal(got, payload) {
		t.Fatalf("payload round trip = %q %v", got, err)
	}

	for _, diagnostic := range []string{"error: unknown command '_harbor-cli'\n", "error: unrecognized subcommand '_harbor-cli'\n"} {
		f.reply("", diagnostic, 2)
		code, out, stderr := f.run("--machine", f.machine.Label, "--version")
		if code != 2 || out != "" || !strings.HasPrefix(stderr, diagnostic) ||
			!strings.Contains(stderr, "Upgrade Harbor") || !strings.Contains(stderr, "herdr --machine 'Build Box'") {
			t.Fatalf("old server = %d %q %q", code, out, stderr)
		}
	}
	for _, tc := range []struct {
		name, remoteOut, wantOut, wantStderr string
		upgrade                              bool
	}{
		{"silent old server", "", "", "", true},
		{"silent framed command", remoteCLIFrameMagic, "", "", false},
		{"framed unknown command", framedRemoteCLIOutput("", "unknown command: _harbor-cli\n"), "", "unknown command: _harbor-cli\n", false},
		{"short raw output", "oops\n", "oops\n", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.reply(tc.remoteOut, "", 2)
			code, stdout, stderr := f.run("--machine", f.machine.Label, "version")
			if code != 2 || stdout != tc.wantOut ||
				(tc.upgrade && !strings.HasPrefix(stderr, `Upgrade Harbor on remote machine "Build Box"`)) ||
				(!tc.upgrade && stderr != tc.wantStderr) {
				t.Fatalf("exit 2 = %d %q %q", code, stdout, stderr)
			}
		})
	}
	f.reply("", "unknown command 'other'; see logs\ninvocation: _harbor-cli\n", 1)
	if code, _, stderr := f.run("--machine", f.machine.Label, "version"); code != 1 || strings.Contains(stderr, "Upgrade Harbor") {
		t.Fatalf("unrelated diagnostic = %d %q", code, stderr)
	}
	f.reply("", "ssh: connect to host build.example: timed out\n", 255)
	if code, _, stderr := f.run("--machine", f.machine.Label, "version"); code != 1 ||
		!strings.Contains(stderr, "SSH to remote machine") || strings.Count(stderr, "timed out") != 1 {
		t.Fatalf("SSH connection failure = %d %q", code, stderr)
	}
}

func TestRemoteCLIProtocolErrors(t *testing.T) {
	f := newRemoteCLIFixture(t)
	for _, tc := range []struct{ name, frame, want string }{
		{"short header", "1\x00", "incomplete frame header"},
		{"short payload", "2\x00\x00\x00\x03x", "incomplete frame payload"},
		{"invalid channel", "3\x00\x00\x00\x00", "unknown frame channel"},
		{"oversized payload", "1\x00\x10\x00\x01", "frame length 1048577 exceeds 1048576 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.reply(remoteCLIFrameMagic+tc.frame, "", 2)
			code, stdout, stderr := f.run("--machine", f.machine.ID, "version")
			if code != 1 || stdout != "" || !strings.Contains(stderr, "remote Harbor protocol error: "+tc.want) ||
				strings.Contains(stderr, "Upgrade Harbor") {
				t.Fatalf("invalid frame = %d %q %q", code, stdout, stderr)
			}
		})
	}
}

func TestRemoteCLIProtocolErrorWithInheritedStderr(t *testing.T) {
	f := newRemoteCLIFixture(t)
	f.reply(remoteCLIFrameMagic+"3\x00\x00\x00\x00", "", 0)
	writeExecScript(t, filepath.Join(f.root, "bin", "ssh"), `#!/bin/sh
sleep 30 >/dev/null &
cat "$HOME/remote-stdout"
wait
`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := f.process(ctx, "--machine", f.machine.ID, "version")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	startRemoteCLIFixtureProcess(t, cmd)
	err := cmd.Wait()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || stdout.Len() != 0 ||
		!strings.Contains(stderr.String(), "remote Harbor protocol error: unknown frame channel") {
		t.Fatalf("protocol error with inherited stderr: exit=%v stdout=%q stderr=%q", err, &stdout, &stderr)
	}
}

func TestRemoteCLIPaneJSON(t *testing.T) {
	f := newRemoteCLIFixture(t)
	root := filepath.Join(f.root, "bridge")
	if err := ensureHome(root); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(root, "herdr", "bin", "herdr")
	t.Setenv("AGENT_HARBOR_HERDR_BIN", filepath.Join(f.root, "bin", "herdr"))
	env, _, err := managedEnvironment(root)
	if err != nil {
		t.Fatal(err)
	}
	if config := environmentValue(env, "XDG_CONFIG_HOME"); config != filepath.Join(root, "herdr", "config") {
		t.Cleanup(func() { _ = os.Remove(config) })
	}
	if err := writeHerdrWrapper(root, env, packageEntry{}); err != nil {
		t.Fatal(err)
	}
	response := `{"pane_id":"p1","machine":"server","herdr_bin":"/server/herdr","extra":{"large":12345678901234567890},"ready":true}`
	f.reply(framedRemoteCLIOutput(response, "launch note\n"), "", 0)

	rawLabel := f.machine
	rawLabel.Label = " " + rawLabel.Label + " "
	for _, tc := range []struct {
		name, selector string
		row            remoteMachine
		args           []string
		bin            string
	}{
		{"label", f.machine.Label, f.machine, []string{"new", "--pane", "--json"}, wrapper},
		{"ID with a unique label", f.machine.ID, f.machine, []string{"create", "--pane=true", "--json=1"}, wrapper},
		{"exact raw label", rawLabel.Label, rawLabel, []string{"resume", "-pane", "-json", "the-session"}, wrapper},
		{"non-executable wrapper", f.machine.ID, f.machine, []string{"new", "--pane", "--json"}, ""},
		{"old executable wrapper", f.machine.ID, f.machine, []string{"new", "--pane", "--json"}, ""},
		{"missing wrapper", f.machine.ID, f.machine, []string{"new", "--pane", "--json"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.machines(tc.row)
			switch tc.name {
			case "non-executable wrapper":
				if err := os.Chmod(wrapper, 0600); err != nil {
					t.Fatal(err)
				}
			case "old executable wrapper":
				writeExecScript(t, wrapper, "#!/bin/sh\nunset HERDR_SOCKET_PATH\nexec "+
					shellQuote(filepath.Join(f.root, "bin", "herdr"))+" --session 'agent-harbor' \"$@\"\n")
				if err := os.Chmod(wrapper, 0700); err != nil {
					t.Fatal(err)
				}
			case "missing wrapper":
				if err := os.Remove(wrapper); err != nil {
					t.Fatal(err)
				}
			}
			code, out, stderr := f.run(append([]string{"--machine", tc.selector}, tc.args...)...)
			var got map[string]json.RawMessage
			if code != 0 || stderr != "launch note\n" || json.Unmarshal([]byte(out), &got) != nil ||
				string(got["machine"]) != mustJSON(tc.row.ID) || string(got["herdr_bin"]) != mustJSON(tc.bin) ||
				string(got["pane_id"]) != `"p1"` || string(got["ready"]) != "true" ||
				string(got["extra"]) != `{"large":12345678901234567890}` || len(got) != 5 {
				t.Fatalf("launch output = %d %q %q", code, out, stderr)
			}
		})
	}

	for _, args := range [][]string{
		{"new", "--pane", "--json=false"},
		{"create", "--pane", "--json", "--json=false"},
		{"new", "--pane", "--name", "--json"},
		{"resume", "--pane", "--", "--json"},
		{"resume", "--pane", "session", "--json"},
		{"show", "--json", "session"},
	} {
		f.reply("verbatim stdout", "", 0)
		if code, out, stderr := f.run(append([]string{"--machine", f.machine.ID}, args...)...); code != 0 || out != "verbatim stdout" || stderr != "" {
			t.Errorf("unexpected rewrite for %q: %d %q %q", args, code, out, stderr)
		}
	}
	for _, args := range [][]string{
		{"new", "--pane=false"},
		{"new", "--pane", "--pane=false"},
		{"create", "--name", "--pane"},
		{"resume", "--target-pane", "--pane", "session"},
		{"resume", "--", "--pane"},
		{"resume", "session", "--pane"},
	} {
		if code, out, stderr := f.run(append([]string{"--machine", f.machine.ID}, args...)...); code != 1 ||
			out != "" || !strings.Contains(stderr, "requires --pane") {
			t.Errorf("invalid pane flag %q: %d %q %q", args, code, out, stderr)
		}
	}
	f.reply(framedRemoteCLIOutput("partial stdout\n", "launch failed\n"), "", 7)
	args := []string{"--machine", f.machine.ID, "new", "--pane", "--json"}
	if code, out, stderr := f.run(args...); code != 7 || out != "partial stdout\n" || stderr != "launch failed\n" {
		t.Fatalf("failed launch stdout replay = %d %q %q", code, out, stderr)
	}
	for _, invalid := range []string{"null", "[]", "{} {}", "oops"} {
		f.reply(framedRemoteCLIOutput(invalid, ""), "", 0)
		if code, out, stderr := f.run(args...); code != 1 || out != "" || !strings.Contains(stderr, "protocol error") {
			t.Errorf("invalid JSON %q = %d %q %q", invalid, code, out, stderr)
		}
	}
}
