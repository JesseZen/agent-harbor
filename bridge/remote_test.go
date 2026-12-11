package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func remoteFixture(t *testing.T) (testBridge, remoteWorkspace) {
	t.Helper()
	b := newTestBridge(t)
	writeExecScript(t, filepath.Join(b.root, "bin", "herdr"), remoteFixtureHerdr)
	return b, prepareRemoteFixture(t, b)
}

const remoteFixtureHerdr = `#!/bin/sh
case "$*" in
 *--version*) echo 'herdr 0.9.5';;
 *'session list --json'*)
    if test -f "$HOME/server-started"; then
        echo '{"sessions":[{"name":"agent-harbor","running":true}]}'
    else
        echo '{"sessions":[]}'
    fi;;
 *' server') touch "$HOME/server-started";;
 *'plugin link'*) echo '{}';;
 *) printf '%s\n%s\n' "$XDG_CONFIG_HOME" "$AGENT_HARBOR_BRIDGE_HOME" > "$CAPTURE"; printf '%s\n' "$@" >> "$CAPTURE";;
esac
`

func prepareRemoteFixture(t *testing.T, b testBridge) remoteWorkspace {
	t.Helper()
	state := filepath.Join(b.root, "bridge")
	if out, err := b.command("remote", "prepare", "--state", state); err == nil || !strings.Contains(out, "--native") {
		t.Fatalf("initial prepare must require an explicit native choice: %s %v", out, err)
	}
	output, err := b.command("remote", "prepare", "--state", state, "--native")
	if err != nil {
		t.Fatalf("prepare: %s %v", output, err)
	}
	var w remoteWorkspace
	if err := json.Unmarshal([]byte(output), &w); err != nil {
		t.Fatalf("descriptor: %s %v", output, err)
	}
	return w
}

func TestRemoteBridgeFollowsBundledPackageUpgrade(t *testing.T) {
	b := newTestBridge(t)
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pkg := newScriptUpgradeFixture(t, b.root, func(version string) string {
		return "#!/bin/sh\nexport HARBOR_PACKAGE_VERSION=" + version + "\nexec " + shellQuote(testBinary) + " -test.run=^TestBridgeProcess$ -- \"$@\"\n"
	})
	writeExecScript(t, filepath.Join(filepath.Dir(pkg.oldBin), "herdr"), remoteFixtureHerdr)
	writeExecScript(t, filepath.Join(filepath.Dir(pkg.newBin), "herdr"), "#!/bin/sh\nprintf '%s\\n' \"$HARBOR_PACKAGE_VERSION\" 'new-herdr' \"$@\"\n")
	b.env = append(b.env, "AGENT_HARBOR_DEV_IDENTITY_EXECUTABLE="+pkg.oldBin)
	w := prepareRemoteFixture(t, b)
	if w.Herdr != workspacePackageEntry(w.State) {
		t.Fatalf("remote context uses a versioned Herdr path: %q", w.Herdr)
	}
	pkg.upgrade(t)
	cmd := exec.Command(w.Executable, "--session", herdrSession, "status", "client")
	cmd.Env = b.env
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "new\nnew-herdr\n--session\nagent-harbor\nstatus\nclient\n" {
		t.Fatalf("remote wrapper after upgrade: %q, %v", out, err)
	}
}

func TestRemotePreparationKeepsIdentityAndDoesNotExposeEnvironment(t *testing.T) {
	b, w := remoteFixture(t)
	if !validRemoteID(w.ID) || w.Environment != nil || !strings.HasSuffix(w.Executable, w.ID) {
		t.Fatalf("invalid descriptor: %+v", w)
	}
	output, err := b.command("remote", "prepare", "--state", w.State)
	if err != nil {
		t.Fatalf("second prepare: %s %v", output, err)
	}
	var second remoteWorkspace
	if err := json.Unmarshal([]byte(output), &second); err != nil {
		t.Fatal(err)
	}
	if second.ID != w.ID || second.Executable != w.Executable {
		t.Fatal("preparing existing state changed identity")
	}
	data, err := os.ReadFile(remoteContextPath(w.State))
	if err != nil {
		t.Fatal(err)
	}
	var stored remoteWorkspace
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Environment) == 0 {
		t.Fatal("missing server context")
	}
	info, err := os.Stat(remoteContextPath(w.State))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("context permissions: %v %v", info, err)
	}
}

func TestRemoteBridgePinsWorkspaceAndPreservesPayloadArguments(t *testing.T) {
	b, w := remoteFixture(t)
	output, err := b.command("_remote-herdr", w.State, w.ID, "--session", herdrSession, "pane", "run", "w1:p1", "--session")
	if err != nil {
		t.Fatalf("bridge: %s %v", output, err)
	}
	data, err := os.ReadFile(filepath.Join(b.root, "capture"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\n--session\nagent-harbor\npane\nrun\nw1:p1\n--session\n") {
		t.Fatalf("payload changed: %s", data)
	}
	before := string(data)
	for _, args := range [][]string{
		{"_remote-herdr", w.State, strings.Repeat("a", 32), "status", "client"},
		{"_remote-herdr", w.State, w.ID, "--session", "foreign", "status", "client"},
	} {
		if output, err := b.command(args...); err == nil {
			t.Fatalf("unsafe bridge accepted: %s", output)
		}
		after, _ := os.ReadFile(filepath.Join(b.root, "capture"))
		if string(after) != before {
			t.Fatal("invalid identity/session invoked Herdr")
		}
	}
	// A new context at the same path cannot satisfy an old saved executable.
	var stored remoteWorkspace
	context, _ := os.ReadFile(remoteContextPath(w.State))
	json.Unmarshal(context, &stored)
	stored.ID = strings.Repeat("b", 32)
	changed, _ := json.Marshal(stored)
	os.WriteFile(remoteContextPath(w.State), changed, 0600)
	if _, err := b.command("_remote-herdr", w.State, w.ID, "status", "client"); err == nil {
		t.Fatal("old bridge crossed workspace replacement")
	}
}

func TestRemoteAddSavesExactServerWorkspaceAndQuotesPreparation(t *testing.T) {
	b := newTestBridge(t)
	id := strings.Repeat("c", 32)
	state := "/srv/remote state"
	w := remoteWorkspace{Version: 1, ID: id, State: state, Session: herdrSession, Executable: filepath.Join(state, "herdr", "bin", "remote-herdr-"+id)}
	data, _ := json.Marshal(w)
	os.WriteFile(filepath.Join(b.root, "descriptor.json"), data, 0600)
	ssh := `#!/bin/sh
printf '%s\n' "$@" > "$HOME/ssh-arguments"
cat "$HOME/descriptor.json"
`
	herdr := `#!/bin/sh
case "$*" in
 *'machine add --help'*) echo '--remote-executable';;
 *'machine list --json'*) echo '[]';;
 *'machine add'*) printf '%s\n' "$@" > "$CAPTURE";;
 *) exit 1;;
esac
`
	os.WriteFile(filepath.Join(b.root, "bin", "ssh"), []byte(ssh), 0700)
	os.WriteFile(filepath.Join(b.root, "bin", "herdr"), []byte(herdr), 0700)
	binary := "/srv/Harbor's install/agent-harbor"
	out, err := b.command("remote", "add", "Build", "--ssh", "workbox", "--binary", binary, "--state", state, "--native")
	if err != nil {
		t.Fatalf("add: %s %v", out, err)
	}
	captured, _ := os.ReadFile(filepath.Join(b.root, "capture"))
	if !strings.Contains(string(captured), "--remote-executable\n"+w.Executable+"\n") {
		t.Fatalf("wrong endpoint: %s", captured)
	}
	sshArgs, _ := os.ReadFile(filepath.Join(b.root, "ssh-arguments"))
	if !strings.Contains(string(sshArgs), shellQuote(binary)+" 'remote' 'prepare' '--state' "+shellQuote(state)+" '--native'") {
		t.Fatalf("unsafe preparation: %s", sshArgs)
	}
	os.Remove(filepath.Join(b.root, "capture"))
	w.ID = "invalid"
	data, _ = json.Marshal(w)
	os.WriteFile(filepath.Join(b.root, "descriptor.json"), data, 0600)
	if _, err := b.command("remote", "add", "Build", "--ssh", "workbox", "--binary", binary); err == nil {
		t.Fatal("invalid descriptor saved")
	}
	if _, err := os.Stat(filepath.Join(b.root, "capture")); !os.IsNotExist(err) {
		t.Fatal("Herdr targeted with invalid workspace")
	}
}

func TestRemoteBridgeRestoresSetAndUnsetClientPaths(t *testing.T) {
	b, w := remoteFixture(t)
	stub := "#!/bin/sh\nprintf '%s\\n%s\\n' \"$CODEX_HOME\" \"${CLAUDE_CONFIG_DIR-unset}\" > \"$CAPTURE\"\n"
	if err := os.WriteFile(w.Herdr, []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	b.env = append(b.env, "CODEX_HOME=/later/codex", "CLAUDE_CONFIG_DIR=/later/claude")
	if out, err := b.command("_remote-herdr", w.State, w.ID, "status", "client"); err != nil {
		t.Fatalf("bridge: %s %v", out, err)
	}
	data, err := os.ReadFile(filepath.Join(b.root, "capture"))
	if err != nil || string(data) != filepath.Join(b.root, "codex")+"\nunset\n" {
		t.Fatalf("later login changed client paths: %q %v", data, err)
	}
}

func TestRemoteHarborCLIRejectsInvalidWorkspaceAndCommands(t *testing.T) {
	b, w := remoteFixture(t)
	encode := func(payload string) string { return base64.RawURLEncoding.EncodeToString([]byte(payload)) }
	for _, tc := range []struct {
		id   string
		args []string
		want string
	}{
		{strings.Repeat("a", 32), []string{"_harbor-cli", "!"}, "workspace identity changed"},
		{w.ID, []string{"--session", "foreign", "_harbor-cli", "!"}, "session mismatch"},
		{w.ID, []string{"_harbor-cli"}, "invalid remote Harbor CLI invocation"},
		{w.ID, []string{"_harbor-cli", encode(`["version"]`), "extra"}, "invalid remote Harbor CLI invocation"},
		{w.ID, []string{"_harbor-cli", "!"}, "invalid remote Harbor CLI arguments"},
		{w.ID, []string{"_harbor-cli", encode(`{"command":"version"}`)}, "invalid remote Harbor CLI arguments"},
		{w.ID, []string{"_harbor-cli", encode(`["version",null]`)}, "invalid remote Harbor CLI argument"},
		{w.ID, []string{"_harbor-cli", encode(`["version","\u0000"]`)}, "invalid remote Harbor CLI argument"},
		{w.ID, []string{"_harbor-cli", encode(`[]`)}, "subcommand is required"},
		{w.ID, []string{"_harbor-cli", encode(`["open"]`)}, "unavailable via --machine"},
		{w.ID, []string{"_harbor-cli", encode(`["_remote-herdr"]`)}, "unavailable via --machine"},
		{w.ID, []string{"_harbor-cli", encode(`["cli","_run-job"]`)}, "internal cli subcommands"},
		{w.ID, []string{"_harbor-cli", encode(`["cli","status","--state","/foreign"]`)}, "cli --state"},
		{w.ID, []string{"_harbor-cli", encode(`["cli","update","codex","--state=/foreign"]`)}, "cli --state"},
		{w.ID, []string{"_harbor-cli", encode(`["cli","status","-state=/foreign"]`)}, "cli --state"},
		{w.ID, []string{"_harbor-cli", encode(`["magpie","manage"]`)}, "interactive local invocation"},
		{w.ID, []string{"_harbor-cli", encode(`["magpie","web"]`)}, "interactive local invocation"},
		{w.ID, []string{"_harbor-cli", encode(`["new","--pane=false"]`)}, "requires --pane"},
	} {
		args := append([]string{"_remote-herdr", w.State, tc.id}, tc.args...)
		if out, err := b.command(args...); err == nil || !strings.Contains(out, tc.want) {
			t.Errorf("dispatch %q = %q, %v; want %q", tc.args, out, err, tc.want)
		}
	}
}

func TestRemoteHarborCLIReexecUpdatesScriptInstallation(t *testing.T) {
	b := newTestBridge(t)
	prefix := filepath.Join(b.root, "script install")
	old := filepath.Join(prefix, "releases", "old", "agent-harbor")
	next := filepath.Join(prefix, "releases", "next", "agent-harbor")
	current := filepath.Join(prefix, "current")
	for _, bin := range []string{old, next} {
		dir := filepath.Dir(bin)
		writeExecScript(t, filepath.Join(dir, "herdr"), remoteFixtureHerdr)
		writeExecScript(t, filepath.Join(dir, "magpie"), "#!/bin/sh\nexit 0\n")
		if err := os.WriteFile(filepath.Join(dir, ".agent-harbor-package"), []byte("agent-harbor-package-v1\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command("go", "build", "-p=1", "-trimpath", "-o", old, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build native Harbor: %s %v", out, err)
	}
	binary, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(next, binary, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefix, ".agent-harbor-distribution"), []byte("agent-harbor-distribution-v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("releases/old", current); err != nil {
		t.Fatal(err)
	}

	state := filepath.Join(b.root, "bridge")
	writeExecScript(t, filepath.Join(prefix, "manage.sh"), `#!/bin/sh
set -eu
if env | grep -Eq '^(HERDR_PANE_ID|HERDR_TAB_ID|HERDR_PLUGIN_ID|HERDR_PLUGIN_ENTRYPOINT_ID|AGENT_HARBOR_SESSION_ID|AGENT_HARBOR_BRIDGE_SESSION)='; then
    echo 'inherited a caller pane or session' >&2
    exit 9
fi
test "$AGENT_HARBOR_BRIDGE_HOME" = `+shellQuote(state)+`
test "$CODEX_HOME" = `+shellQuote(filepath.Join(b.root, "codex"))+`
test "$XDG_STATE_HOME" = `+shellQuote(filepath.Join(state, "herdr", "state"))+`
test "$#" -eq 3
test "$1" = update
test "$2" = --prefix
test "$3" = `+shellQuote(prefix)+`
mode=$(cat "$HOME/update-mode" 2>/dev/null || printf next)
case "$mode" in
    hold-stderr)
        sleep 30 >/dev/null &
        exit 0
        ;;
    broken-stdout)
        printf '%s\n' "$PPID" > "$HOME/remote-child-pid"
        while test ! -f "$HOME/remote-stdout-closed"; do sleep 0.01; done
        printf 'remote stderr after stdout closed\n' >&2
        exec sleep 30
        ;;
esac
test "$mode" = next
rm "$3/current"
ln -s releases/next "$3/current"
printf 'updated fixture\n'
printf 'update diagnostic\n' >&2
`)
	prepare := exec.Command(filepath.Join(current, "agent-harbor"), "remote", "prepare", "--state", state, "--native")
	prepare.Env = b.env
	out, err := prepare.CombinedOutput()
	if err != nil {
		t.Fatalf("prepare packaged workspace: %s %v", out, err)
	}
	var w remoteWorkspace
	if err := json.Unmarshal(out, &w); err != nil {
		t.Fatalf("workspace descriptor: %s %v", out, err)
	}
	command := func(ctx context.Context, args string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, w.Executable, "_harbor-cli", base64.RawURLEncoding.EncodeToString([]byte(args)))
		cmd.Env = append(b.env, "HERDR_PANE_ID=foreign", "HERDR_TAB_ID=foreign", "HERDR_PLUGIN_ID=foreign",
			"HERDR_PLUGIN_ENTRYPOINT_ID=foreign", "AGENT_HARBOR_SESSION_ID=foreign", "CODEX_HOME=/wrong",
			"AGENT_HARBOR_BRIDGE_SESSION=0123456789abcdef0123456789abcdef", "AGENT_HARBOR_BRIDGE_HOME=/wrong")
		return cmd
	}
	run := func(args string) (string, string, error) {
		t.Helper()
		cmd := command(t.Context(), args)
		var stdout, stderr, wrapperStderr bytes.Buffer
		cmd.Stderr = &wrapperStderr
		wire, err := cmd.Output()
		if !bytes.HasPrefix(wire, []byte("AHRCLI1\x00")) || wrapperStderr.Len() != 0 {
			t.Fatalf("remote wire output: %q, wrapper stderr: %q, exit: %v", wire, &wrapperStderr, err)
		}
		if framed, rawBytes, err := demuxRemoteOutput(bytes.NewReader(wire), &stdout, &stderr); err != nil || !framed || rawBytes != 0 {
			t.Fatalf("remote output decode: framed=%v rawBytes=%d err=%v", framed, rawBytes, err)
		}
		return stdout.String(), stderr.String(), err
	}
	if out, stderr, err := run(`["update","--skip-backup"]`); err != nil || out != "updated fixture\n" || stderr != "update diagnostic\n" {
		t.Fatalf("remote update: %q %q %v", out, stderr, err)
	}
	if got, err := filepath.EvalSymlinks(filepath.Join(current, "agent-harbor")); err != nil || got != next {
		t.Fatalf("selector after update: %q %v", got, err)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if out, stderr, err := run(`["--version"]`); err != nil || out != "agent-harbor-bridge "+version+"\n" || stderr != "" {
		t.Fatalf("saved wrapper after removing previous release: %q %q %v", out, stderr, err)
	}
	outText, stderr, err := run(`["update","--invalid-flag"]`)
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || outText != "" ||
		!strings.Contains(stderr, "usage: update") || strings.Count(stderr, "\nError\n") != 1 {
		t.Fatalf("remote update error: %q %q %v", outText, stderr, err)
	}

	t.Run("restore reads password through the server wrapper", func(t *testing.T) {
		cmd := command(t.Context(), `["restore","--dry-run","--password-stdin"]`)
		cmd.Stdin = strings.NewReader("fixture-line-one\nfixture-line-two\n")
		wire, err := cmd.Output()
		var stdout, stderr bytes.Buffer
		framed, _, protocolErr := demuxRemoteOutput(bytes.NewReader(wire), &stdout, &stderr)
		if err == nil || !framed || protocolErr != nil || stdout.Len() != 0 ||
			!strings.Contains(stderr.String(), "repository password must be a non-empty single line") ||
			strings.Contains(stderr.String(), "fixture-line") {
			t.Fatal("server wrapper did not deliver the password privately to restore")
		}
	})

	t.Run("inherited stderr", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := os.WriteFile(filepath.Join(b.root, "update-mode"), []byte("hold-stderr"), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := command(ctx, `["update","--skip-backup"]`)
		var wire, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &wire, &stderr
		startRemoteCLIFixtureProcess(t, cmd)
		if err := cmd.Wait(); err != nil || wire.String() != remoteCLIFrameMagic || stderr.Len() != 0 {
			t.Fatalf("remote exit with inherited stderr: exit=%v stdout=%q stderr=%q", err, &wire, &stderr)
		}
	})

	t.Run("broken stdout reaps child", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := os.WriteFile(filepath.Join(b.root, "update-mode"), []byte("broken-stdout"), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := command(ctx, `["update","--skip-backup"]`)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer pipe.Close()
		startRemoteCLIFixtureProcess(t, cmd)
		var magic [len(remoteCLIFrameMagic)]byte
		if _, err := io.ReadFull(pipe, magic[:]); err != nil || string(magic[:]) != remoteCLIFrameMagic {
			t.Fatalf("remote magic: %q %v", magic, err)
		}
		if err := pipe.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(b.root, "remote-stdout-closed"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		err = cmd.Wait()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || !strings.Contains(stderr.String(), "broken pipe") {
			t.Fatalf("remote broken stdout: exit=%v stderr=%q", err, &stderr)
		}
		data, err := os.ReadFile(filepath.Join(b.root, "remote-child-pid"))
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || pid <= 1 {
			t.Fatalf("invalid direct child PID: %q %v", data, err)
		}
		if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
			t.Fatalf("remote Harbor child %d was not reaped: %v", pid, err)
		}
	})
}

func startRemoteCLIFixtureProcess(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Only descendants of this fixture may belong to this process group.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
}
