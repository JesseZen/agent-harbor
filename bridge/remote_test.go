package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	pkg := newHomebrewUpgradeFixture(t, b.root, func(version string) string {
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
