package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestTarGz(t *testing.T, files map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func validHarborTestFiles() map[string]string {
	return map[string]string{
		"agent-harbor": "#!/bin/sh\necho harbor\n",
		"herdr":        "#!/bin/sh\necho herdr\n",
		"magpie":       "#!/bin/sh\necho magpie\n",
		"install.sh":   "#!/bin/sh\nmkdir -p \"$3\"\ncp \"$(dirname \"$0\")/agent-harbor\" \"$3/agent-harbor\"\ntouch \"$3/.agent-harbor-package\"\n",
		"manage.sh":    "#!/bin/sh\necho manage\n",
		"README.md":    "# Harbor\n",
	}
}

func TestDownloadHarborReleaseLocallyVerifiesAndCaches(t *testing.T) {
	archive, sum := buildTestTarGz(t, validHarborTestFiles())
	var downloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_, _ = w.Write([]byte("v0.1.0-dev.99\n"))
		case "/releases/v0.1.0-dev.99/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  agent-harbor-v0.1.0-dev.99-linux-amd64.tar.gz\n", sum)
		case "/releases/v0.1.0-dev.99/agent-harbor-v0.1.0-dev.99-linux-amd64.tar.gz":
			downloads.Add(1)
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("AGENT_HARBOR_CHANNEL_URL", srv.URL+"/latest")
	t.Setenv("AGENT_HARBOR_DOWNLOAD_BASE", srv.URL+"/releases")

	p1, s1, tag1, err := downloadHarborReleaseLocally(context.Background(), "linux", "amd64")
	if err != nil {
		t.Fatalf("first download failed: %v", err)
	}
	if tag1 != "v0.1.0-dev.99" || s1 != sum || downloads.Load() != 1 {
		t.Fatalf("unexpected result: path=%s sum=%s tag=%s downloads=%d", p1, s1, tag1, downloads.Load())
	}

	// Second call must reuse verified cache without downloading again.
	p2, s2, tag2, err := downloadHarborReleaseLocally(context.Background(), "linux", "amd64")
	if err != nil {
		t.Fatalf("cached download failed: %v", err)
	}
	if p2 != p1 || s2 != sum || tag2 != tag1 || downloads.Load() != 1 {
		t.Fatalf("expected cache hit: downloads=%d", downloads.Load())
	}
}

func TestDownloadHarborReleaseLocallyRejectsBadChecksumAndUnexpectedEntries(t *testing.T) {
	files := validHarborTestFiles()
	files["../escape"] = "evil"
	badArchive, badSum := buildTestTarGz(t, files)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest-v1":
			_, _ = fmt.Fprintln(w, "v1")
		case "/latest-v2":
			_, _ = fmt.Fprintln(w, "v2")
		case "/releases/v1/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  agent-harbor-v1-linux-amd64.tar.gz\n", strings.Repeat("a", 64))
		case "/releases/v1/agent-harbor-v1-linux-amd64.tar.gz":
			_, _ = w.Write(badArchive)
		case "/releases/v2/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  agent-harbor-v2-linux-amd64.tar.gz\n", badSum)
		case "/releases/v2/agent-harbor-v2-linux-amd64.tar.gz":
			_, _ = w.Write(badArchive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("AGENT_HARBOR_DOWNLOAD_BASE", srv.URL+"/releases")

	t.Setenv("AGENT_HARBOR_CHANNEL_URL", srv.URL+"/latest-v1")
	if _, _, _, err := downloadHarborReleaseLocally(context.Background(), "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected checksum mismatch, got: %v", err)
	}
	t.Setenv("AGENT_HARBOR_CHANNEL_URL", srv.URL+"/latest-v2")
	if _, _, _, err := downloadHarborReleaseLocally(context.Background(), "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "unsafe archive path") {
		t.Fatalf("expected unsafe path rejection, got: %v", err)
	}
}

func TestProbeRemoteHostUsesAuthoritativeCLIProbe(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "ssh.log")
	sshStub := `#!/bin/sh
for last; do :; done
b64=$(printf '%s\n' "$last" | awk '{print $NF}')
decoded=$(printf '%s' "$b64" | base64 -d 2>/dev/null || printf '%s' "$b64" | base64 -D)
printf '%s\n' "$decoded" >> ` + shellQuote(logPath) + `
case "$last" in
  *"harbor-exec"*)
    printf '%s\n' '{"id":"codex","name":"Codex","installed":true,"source":"harbor-managed","path":"/srv/state/cli-bin/codex/current/codex","version":"0.172.0","compatibility":"compatible","can_manage_install":true}'
    ;;
  *)
    printf 'OS=linux\nARCH=amd64\nHOME=/home/dev\nHARBOR=/home/dev/.local/bin/agent-harbor\nHARBOR_VERSION=v0.1.0-dev.15\nCODEX=\nHAS_CURL=1\nHAS_TAR=1\nHAS_SHA256=1\n'
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(sshStub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	res, err := probeRemoteHost(context.Background(), "workbox", "2222", "/srv/state")
	if err != nil {
		t.Fatalf("probeRemoteHost failed: %v", err)
	}
	if res.Target != "ssh://workbox:2222" || res.OS != "linux" || res.Arch != "amd64" {
		t.Fatalf("unexpected probe target/platform: %+v", res)
	}
	if res.CodexStatus == nil || res.CodexStatus.Compatibility != "compatible" || res.CodexStatus.Version != "0.172.0" {
		t.Fatalf("expected authoritative CodexStatus, got: %+v", res.CodexStatus)
	}
	logged, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logged), "'cli' 'status' '--state' '/srv/state' '--json'") {
		t.Fatalf("expected authoritative cli status invocation with --state, got:\n%s", logged)
	}
}

func TestUploadAndInstallRemoteCodexArchivePreservesSuffixAndSHA256(t *testing.T) {
	dir := t.TempDir()
	archiveData, sum := buildTestTarGz(t, map[string]string{"codex": "binary"})
	archivePath := filepath.Join(dir, "codex-package-x86_64-unknown-linux-musl.tar.gz")
	if err := os.WriteFile(archivePath, archiveData, 0600); err != nil {
		t.Fatal(err)
	}
	scriptLog := filepath.Join(dir, "script.log")
	stdinCopy := filepath.Join(dir, "stdin.tar.gz")
	sshStub := `#!/bin/sh
for last; do :; done
b64=$(printf '%s\n' "$last" | awk '{print $NF}')
(printf '%s' "$b64" | base64 -d 2>/dev/null || printf '%s' "$b64" | base64 -D) > ` + shellQuote(scriptLog) + `
cat > ` + shellQuote(stdinCopy) + `
printf '%s\n' '{"id":"codex","name":"Codex","installed":true,"source":"harbor-managed","path":"/srv/state/cli-bin/codex/current/codex","version":"0.174.0","compatibility":"compatible","can_manage_install":true}'
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(sshStub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	st, err := uploadAndInstallRemoteCodexArchive(context.Background(), "workbox", "/home/dev/.local/bin/agent-harbor", "/srv/state", archivePath, sum)
	if err != nil {
		t.Fatalf("uploadAndInstallRemoteCodexArchive failed: %v", err)
	}
	if st.Version != "0.174.0" || st.Compatibility != "compatible" {
		t.Fatalf("unexpected codex status: %+v", st)
	}
	script, _ := os.ReadFile(scriptLog)
	if !strings.Contains(string(script), `archive="$stage/codex-package.tar.gz"`) {
		t.Fatalf("missing .tar.gz suffix in remote upload script:\n%s", script)
	}
	if !strings.Contains(string(script), `cli install codex --state '/srv/state' --from-archive "$archive" --sha256 '`+sum+`' --json`) {
		t.Fatalf("unexpected cli install command:\n%s", script)
	}
	uploadedSum, err := remoteFileSHA256(stdinCopy)
	if err != nil || uploadedSum != sum {
		t.Fatalf("uploaded stdin bytes did not match archive: %v %s != %s", err, uploadedSum, sum)
	}
}

type remoteSetupReleaseTransport map[string][]byte

func (releases remoteSetupReleaseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, ok := releases[req.URL.String()]
	if !ok || req.Method != http.MethodGet {
		return nil, fmt.Errorf("unexpected release request: %s %s", req.Method, req.URL)
	}
	return &http.Response{
		StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Request: req,
	}, nil
}

func TestRunRemoteSetupFullLocalUploadPipelineAndSteps(t *testing.T) {
	b := newTestBridge(t)
	harborTar, harborSum := buildTestTarGz(t, validHarborTestFiles())
	codexTar, codexSum := buildTestTarGz(t, map[string]string{"codex": "codex-elf"})
	codexArchivePath := filepath.Join(b.root, "codex-linux-amd64.tar.gz")
	if err := os.WriteFile(codexArchivePath, codexTar, 0600); err != nil {
		t.Fatal(err)
	}

	const releaseHost = "https://releases.example.invalid"
	originalTransport := http.DefaultTransport
	http.DefaultTransport = remoteSetupReleaseTransport{
		releaseHost + "/latest":                            []byte("v0.1.0-dev.16\n"),
		releaseHost + "/releases/v0.1.0-dev.16/SHA256SUMS": []byte(fmt.Sprintf("%s  agent-harbor-v0.1.0-dev.16-linux-amd64.tar.gz\n", harborSum)),
		releaseHost + "/releases/v0.1.0-dev.16/agent-harbor-v0.1.0-dev.16-linux-amd64.tar.gz": harborTar,
	}
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	origDownloader := remoteCodexDownloader
	remoteCodexDownloader = func(ctx context.Context, targetOS, targetArch string) (string, string, string, error) {
		if targetOS != "linux" || targetArch != "amd64" {
			return "", "", "", fmt.Errorf("unexpected platform %s/%s", targetOS, targetArch)
		}
		return codexArchivePath, codexSum, "0.174.0", nil
	}
	defer func() { remoteCodexDownloader = origDownloader }()

	herdrStub := `#!/bin/sh
case "$*" in
  *--version*) echo 'herdr 0.9.5' ;;
  *'machine add --help'*) echo 'Usage: herdr machine add --remote-executable PATH' ;;
  *'machine list --json'*) echo '[]' ;;
  *'machine add'*) echo 'saved' ;;
  *) echo '{}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(b.root, "bin", "herdr"), []byte(herdrStub), 0700); err != nil {
		t.Fatal(err)
	}

	wid := strings.Repeat("a", 32)
	stateDir := "/srv/harbor-state"
	execPath := filepath.Join(stateDir, "herdr", "bin", "remote-herdr-"+wid)
	sshStub := `#!/bin/sh
cmd="$*"
case "$cmd" in
  *"harbor-upload"*)
    cat >/dev/null
    echo '/home/dev/.local/bin/agent-harbor'
    ;;
  *"harbor-exec"*)
    echo '{"id":"codex","name":"Codex","installed":false,"compatibility":"missing","can_manage_install":true}'
    ;;
  *"codex-upload"*)
    cat >/dev/null
    echo '{"id":"codex","name":"Codex","installed":true,"source":"harbor-managed","version":"0.174.0","compatibility":"compatible","can_manage_install":true}'
    ;;
  *"remote' 'prepare"*)
    printf '{"version":1,"id":"%s","state":"%s","executable":"%s","session":"agent-harbor","herdr":"/usr/bin/herdr"}\n' ` + shellQuote(wid) + ` ` + shellQuote(stateDir) + ` ` + shellQuote(execPath) + `
    ;;
  *)
    printf 'OS=linux\nARCH=amd64\nHOME=/home/dev\nHARBOR=\nHARBOR_VERSION=\nCODEX=\nHAS_CURL=1\nHAS_TAR=1\nHAS_SHA256=1\n'
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(b.root, "bin", "ssh"), []byte(sshStub), 0700); err != nil {
		t.Fatal(err)
	}

	for _, pair := range b.env {
		if k, v, ok := strings.Cut(pair, "="); ok {
			t.Setenv(k, v)
		}
	}
	t.Setenv("AGENT_HARBOR_HERDR_BIN", filepath.Join(b.root, "bin", "herdr"))
	t.Setenv("AGENT_HARBOR_CHANNEL_URL", releaseHost+"/latest")
	t.Setenv("AGENT_HARBOR_DOWNLOAD_BASE", releaseHost+"/releases")
	req := remoteSetupRequest{
		Name:       "Build",
		Target:     "workbox",
		HarborMode: remoteInstallLocalUpload,
		CodexMode:  remoteInstallLocalUpload,
		StateDir:   stateDir,
		Native:     true,
	}
	attempt := recordRemoteSetup(t.Context(), harborService{}, req, nil)
	assertRemoteSetupAttempt(t, req, attempt, remoteSetupSucceeded, []string{
		"verify-ssh running", "verify-ssh done", "install-harbor running", "install-harbor done",
		"prepare-workspace running", "prepare-workspace done", "save-machine running", "save-machine done",
		"install-cli:codex running", "install-cli:codex done",
	})
	if attempt.result.Workspace.ID != wid || attempt.result.Workspace.Executable != execPath {
		t.Fatalf("unexpected workspace: %+v", attempt.result.Workspace)
	}
}

func TestFirstDiagnosticLineStripsSSHNoiseAndClassifiesNetworkErrors(t *testing.T) {
	sshNoiseOnly := "Warning: Permanently added 'cnb.space' (RSA) to the list of known hosts.\r\n"
	if got := firstDiagnosticLine(sshNoiseOnly); got != "" {
		t.Fatalf("SSH host-key warning alone should yield empty diagnostic so stdout is checked, got %q", got)
	}
	mixed := sshNoiseOnly + "\nError\n  failed to fetch Codex SHA256SUMS: dial tcp: i/o timeout\n\nRecovery\n  Check the session details and try again.\n"
	got := firstDiagnosticLine(mixed)
	if strings.Contains(got, "Permanently added") || !strings.Contains(got, "i/o timeout") {
		t.Fatalf("unexpected diagnostic line: %q", got)
	}
	if !classifyRemoteNetworkError(got) {
		t.Fatalf("expected timeout error to classify as network error: %q", got)
	}
	if classifyRemoteNetworkError("npm is required on PATH for China mirror install") {
		t.Fatalf("missing npm should not classify as network error")
	}
	if classifyRemoteNetworkError("HTTP 404 from https://github.com/JesseZen/agent-harbor/releases/download/bad-tag/SHA256SUMS") {
		t.Fatalf("HTTP 404 containing github.com URL must not classify as network error")
	}
	if classifyRemoteNetworkError("npm ERR! code EACCES permission denied https://registry.npmjs.org/@openai/codex") {
		t.Fatalf("EACCES containing registry.npmjs.org URL must not classify as network error")
	}
}

func TestInstallRemoteCodexLocalUploadUsesRealCLIDownloadPackage(t *testing.T) {
	codexTar, codexSum := buildTestTarGz(t, map[string]string{
		"codex-x86_64-unknown-linux-musl": "\x7fELFcodex-payload",
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/channels/latest":
			_, _ = w.Write([]byte("0.175.0\n"))
		case "/releases/0.175.0/codex-package_SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  codex-package-x86_64-unknown-linux-musl.tar.gz\n", codexSum)
		case "/releases/0.175.0/codex-package-x86_64-unknown-linux-musl.tar.gz":
			_, _ = w.Write(codexTar)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	scriptLog := filepath.Join(dir, "script.log")
	stdinCopy := filepath.Join(dir, "uploaded.tar.gz")
	sshStub := `#!/bin/sh
for last; do :; done
b64=$(printf '%s\n' "$last" | awk '{print $NF}')
(printf '%s' "$b64" | base64 -d 2>/dev/null || printf '%s' "$b64" | base64 -D) > ` + shellQuote(scriptLog) + `
cat > ` + shellQuote(stdinCopy) + `
printf '%s\n' '{"id":"codex","name":"Codex","installed":true,"source":"harbor-managed","path":"/srv/state/cli-bin/codex/current/codex","version":"0.175.0","compatibility":"compatible","can_manage_install":true}'
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(sshStub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("AGENT_HARBOR_CODEX_RELEASE_BASE", srv.URL)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	st, err := installRemoteCodexLocalUpload(context.Background(), "workbox", "/home/dev/.local/bin/agent-harbor", "/srv/state", "linux", "amd64")
	if err != nil {
		t.Fatalf("installRemoteCodexLocalUpload failed: %v", err)
	}
	if st.Version != "0.175.0" || st.Compatibility != "compatible" {
		t.Fatalf("unexpected codex status: %+v", st)
	}
	script, _ := os.ReadFile(scriptLog)
	if !strings.Contains(string(script), `--state '/srv/state' --from-archive "$archive" --sha256 '`+codexSum+`' --json`) {
		t.Fatalf("unexpected remote command:\n%s", script)
	}
	uploadedSum, err := remoteFileSHA256(stdinCopy)
	if err != nil || uploadedSum != codexSum {
		t.Fatalf("uploaded tarball checksum mismatch: %v %s != %s", err, uploadedSum, codexSum)
	}
}

func TestCheckRemoteMachinesStatusDecodesJSONOnExitOneAndReconnectAuthRequired(t *testing.T) {
	b := newTestBridge(t)
	herdrStub := `#!/bin/sh
case "$*" in
  *--version*) echo 'herdr 0.9.5' ;;
  *'machine status'*)
    echo '[{"id":"p1","label":"Build","target":"workbox","enabled":true,"status":"reachable"},{"id":"p2","label":"Lab","target":"lab","enabled":true,"status":"auth required","error":"Permission denied"}]'
    exit 1
    ;;
  *) echo '[]' ;;
esac
`
	if err := os.WriteFile(filepath.Join(b.root, "bin", "herdr"), []byte(herdrStub), 0700); err != nil {
		t.Fatal(err)
	}
	for _, pair := range b.env {
		if k, v, ok := strings.Cut(pair, "="); ok {
			t.Setenv(k, v)
		}
	}

	rows, err := checkRemoteMachinesStatus(context.Background(), "")
	if err != nil {
		t.Fatalf("checkRemoteMachinesStatus should decode JSON even on exit 1: %v", err)
	}
	if len(rows) != 2 || rows[0].Status != "reachable" || rows[1].Status != "auth required" {
		t.Fatalf("unexpected rows: %+v", rows)
	}

	msg, err := reconnectRemoteMachine(context.Background(), "p1")
	if err != nil || !strings.Contains(msg, "reachable") {
		t.Fatalf("expected non-interactive reconnect check to succeed for reachable host: msg=%q err=%v", msg, err)
	}
}

func TestRemoteSSHCommandsEnforceStrictHostKeyChecking(t *testing.T) {
	checkArgs := func(name string, args []string) {
		t.Helper()
		joined := strings.Join(args, " ")
		for _, want := range []string{"-o BatchMode=yes", "-o StrictHostKeyChecking=yes", "-o ControlMaster=no", "-o ControlPath=none"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("%s missing %q: %v", name, want, args)
			}
		}
	}
	checkArgs("remoteSSH", remoteSSH(context.Background(), "cnb", "echo", "ok").Args)
	checkArgs("remoteSSHPOSIXScript", remoteSSHPOSIXScript(context.Background(), "cnb", "probe", "echo ok").Args)
}

func TestProbeRemoteHostReportsActionableHostKeyGuidance(t *testing.T) {
	dir := t.TempDir()
	argsLog := filepath.Join(dir, "ssh-args.log")
	debugPrefix := strings.Repeat("debug1: Reading configuration data /etc/ssh/ssh_config\n", 12)
	sshStub := `#!/bin/sh
printf '%s\n' "$*" >> ` + shellQuote(argsLog) + `
if [ "$1" = "-G" ]; then
  printf 'hostname cnb.space\nport 22\nstricthostkeychecking false\nuserknownhostsfile /dev/null\n'
  exit 0
fi
printf '%sNo RSA host key is known for cnb.space and you have requested strict checking.\nHost key verification failed.\n' ` + shellQuote(debugPrefix) + ` >&2
exit 255
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(sshStub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	_, err := probeRemoteHost(context.Background(), "cnb", "", "")
	if err == nil {
		t.Fatal("expected probeRemoteHost to fail on strict host-key error")
	}
	msg := err.Error()
	for _, want := range []string{"SSH host key check failed for cnb", "Host key verification failed.", "UserKnownHostsFile /dev/null", "StrictHostKeyChecking no", "ssh cnb"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected %q in error:\n%s", want, msg)
		}
	}
	logged, _ := os.ReadFile(argsLog)
	if !strings.Contains(string(logged), "StrictHostKeyChecking=yes") || !strings.Contains(string(logged), "ControlPath=none") {
		t.Fatalf("probe did not pass StrictHostKeyChecking=yes and ControlPath=none:\n%s", logged)
	}
}

func TestCheckRemoteMachinesStatusEnrichesHostKeyHint(t *testing.T) {
	b := newTestBridge(t)
	sshStub := `#!/bin/sh
if [ "$1" = "-G" ]; then
  printf 'hostname cnb.space\nport 22\nstricthostkeychecking false\nuserknownhostsfile /dev/null\n'
  exit 0
fi
exit 1
`
	// Match real Herdr schema: `machine status --json` omits `target`, while
	// `machine list --json` supplies the saved target for each profile ID.
	herdrStub := `#!/bin/sh
case "$*" in
  *--version*) echo 'herdr 0.9.5' ;;
  *'machine list --json'*)
    echo '[{"id":"p1","label":"cnb","target":"cnb","session":"agent-harbor","enabled":true}]'
    ;;
  *'machine status'*)
    echo '[{"id":"p1","label":"cnb","status":"error","error":"remote platform detection failed: No RSA host key is known for cnb.space and you have requested strict checking. Host key verification failed."}]'
    exit 1
    ;;
  *) echo '[]' ;;
esac
`
	if err := os.WriteFile(filepath.Join(b.root, "bin", "ssh"), []byte(sshStub), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.root, "bin", "herdr"), []byte(herdrStub), 0700); err != nil {
		t.Fatal(err)
	}
	for _, pair := range b.env {
		if k, v, ok := strings.Cut(pair, "="); ok {
			t.Setenv(k, v)
		}
	}

	rows, err := checkRemoteMachinesStatus(context.Background(), "cnb")
	if err != nil || len(rows) != 1 {
		t.Fatalf("unexpected status rows: rows=%+v err=%v", rows, err)
	}
	if rows[0].Target != "cnb" {
		t.Fatalf("expected target backfilled from machine list, got: %+v", rows[0])
	}
	if !strings.Contains(rows[0].Hint, "UserKnownHostsFile /dev/null") || !strings.Contains(rows[0].Hint, "ssh cnb") {
		t.Fatalf("expected enriched host-key hint, got: %+v", rows[0])
	}
	_, recErr := reconnectRemoteMachine(context.Background(), "cnb")
	if recErr == nil || !strings.Contains(recErr.Error(), "UserKnownHostsFile /dev/null") {
		t.Fatalf("expected reconnect error to include host-key hint, got: %v", recErr)
	}
}

const remoteSetupStubHarborPath = "/home/dev/.local/bin/agent-harbor"

type remoteSetupStub struct {
	req       remoteSetupRequest
	workspace remoteWorkspace
	logPath   string
}

func newRemoteSetupStub(t *testing.T) remoteSetupStub {
	t.Helper()
	b := newTestBridge(t)
	fixture := remoteSetupStub{
		req: remoteSetupRequest{
			Name: "Build", Target: "workbox", HarborMode: remoteInstallRemote,
			StateDir: "/srv/harbor-state", Native: true,
		},
		logPath: filepath.Join(b.root, "setup-calls"),
	}
	id := strings.Repeat("b", 32)
	fixture.workspace = remoteWorkspace{
		Version: 1, ID: id, State: fixture.req.StateDir, Session: herdrSession, Herdr: "/usr/bin/herdr",
		Executable: filepath.Join(fixture.req.StateDir, "herdr", "bin", "remote-herdr-"+id),
	}
	workspaceJSON, err := json.Marshal(fixture.workspace)
	if err != nil {
		t.Fatal(err)
	}

	const record = `#!/bin/sh
set -eu
record() {
    printf '%s\n' "$*" >> "$AH_SETUP_TEST_LOG"
    if [ "${AH_SETUP_TEST_BLOCK:-}" = "$1" ]; then
        exec /bin/sleep 60
    fi
}
`
	herdrStub := record + `
case "$*" in
    'machine add --help') record herdr-help; echo 'Usage: herdr machine add --remote-executable PATH' ;;
    'machine list --json') record herdr-list; printf '%s\n' "${AH_SETUP_TEST_MACHINES:-[]}" ;;
    'machine add '*) record save-machine; echo 'saved' ;;
    *) echo "unexpected herdr command: $*" >&2; exit 2 ;;
esac
`
	sshStub := record + `
for last; do :; done
case "$last" in
    *' harbor-probe '*)
        record verify-ssh
        printf 'OS=linux\nARCH=amd64\nHOME=/home/dev\nHARBOR=%s\nHAS_NPM=1\n' "${AH_SETUP_TEST_EXISTING_HARBOR:-}"
        ;;
    *' harbor-install '*)
        record install-harbor
        echo ` + shellQuote(remoteSetupStubHarborPath) + `
        ;;
    *"'remote' 'prepare'"*)
        record prepare-workspace "$last"
        echo ` + shellQuote(string(workspaceJSON)) + `
        ;;
    *' harbor-exec '*)
        encoded=${last##* }
        decoded=$(printf '%s' "$encoded" | base64 -d 2>/dev/null || printf '%s' "$encoded" | base64 -D)
        case "$decoded" in
            *"'cli' 'status'"*) record cli-status; echo '[]'; exit ;;
            *"'cli' 'install' 'codex'"*) client=codex ;;
            *"'cli' 'install' 'claude'"*) client=claude ;;
            *) echo "unexpected Harbor command: $decoded" >&2; exit 2 ;;
        esac
        source=official
        case "$decoded" in
            *"'--mirror' 'cn'"*) source=cn ;;
        esac
        record "install-cli:$client" "$source"
        if [ "${AH_SETUP_TEST_FAIL_OFFICIAL:-}" = "$client" ] && [ "$source" = official ]; then
            echo "Warning: Permanently added 'workbox' (RSA) to the list of known hosts." >&2
            echo 'Error: dial tcp: i/o timeout' >&2
            exit 1
        fi
        printf '{"id":"%s","installed":true,"version":"1.2.3","compatibility":"compatible"}\n' "$client"
        ;;
    *) echo "unexpected ssh command: $*" >&2; exit 2 ;;
esac
`
	for name, script := range map[string]string{"herdr": herdrStub, "ssh": sshStub} {
		if err := os.WriteFile(filepath.Join(b.root, "bin", name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(fixture.logPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, pair := range b.env {
		key, value, _ := strings.Cut(pair, "=")
		t.Setenv(key, value)
	}
	t.Setenv("AGENT_HARBOR_HERDR_BIN", filepath.Join(b.root, "bin", "herdr"))
	t.Setenv("AH_SETUP_TEST_LOG", fixture.logPath)
	t.Setenv("AH_SETUP_TEST_BLOCK", "")
	t.Setenv("AH_SETUP_TEST_EXISTING_HARBOR", "")
	t.Setenv("AH_SETUP_TEST_FAIL_OFFICIAL", "")
	t.Setenv("AH_SETUP_TEST_MACHINES", "[]")
	return fixture
}

func (f remoteSetupStub) calls(t *testing.T) []string {
	t.Helper()
	log, err := os.ReadFile(f.logPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(log) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(log)), "\n")
}

type remoteSetupAttempt struct {
	result  remoteSetupResult
	err     error
	updates []remoteStep
}

func recordRemoteSetup(ctx context.Context, service remoteMachineService, req remoteSetupRequest, onUpdate func(remoteStep)) remoteSetupAttempt {
	var attempt remoteSetupAttempt
	attempt.result, attempt.err = service.RunRemoteSetup(ctx, req, func(step remoteStep) {
		attempt.updates = append(attempt.updates, step)
		if onUpdate != nil {
			onUpdate(step)
		}
	})
	return attempt
}

func assertRemoteSetupAttempt(t *testing.T, req remoteSetupRequest, attempt remoteSetupAttempt, outcome remoteSetupOutcome, want []string) []remoteSetupProgress {
	t.Helper()
	result := attempt.result
	if result.Outcome != outcome || (attempt.err == nil) != (outcome == remoteSetupSucceeded) {
		t.Fatalf("outcome = %q, error = %v, want %q", result.Outcome, attempt.err, outcome)
	}
	steps := buildRemoteSetupSteps(req)
	var transitions []string
	var progress []remoteSetupProgress
	completed := 0
	for _, step := range attempt.updates {
		transitions = append(transitions, step.ID+" "+string(step.State))
		index := slices.IndexFunc(steps, func(planned remoteStep) bool { return planned.ID == step.ID })
		if index < 0 {
			t.Fatalf("unexpected step: %+v", step)
		}
		steps[index] = step
		if step.State == remoteStepDone || step.State == remoteStepSkipped {
			completed++
		}
		summary := summarizeRemoteSetupProgress(steps)
		if summary.Completed != completed || summary.Total != len(steps) || summary.Fraction != float64(completed)/float64(len(steps)) {
			t.Fatalf("progress after %s %s = %+v", step.ID, step.State, summary)
		}
		if step.State == remoteStepRunning {
			if summary.ActiveStep == nil || summary.ActiveStep.ID != step.ID {
				t.Fatalf("active step after starting %s = %+v", step.ID, summary.ActiveStep)
			}
		} else if summary.ActiveStep != nil {
			t.Fatalf("active step after %s %s = %+v", step.ID, step.State, summary.ActiveStep)
		}
		progress = append(progress, summary)
	}
	if !slices.Equal(transitions, want) {
		t.Fatalf("transitions = %v, want %v", transitions, want)
	}
	if !reflect.DeepEqual(steps, result.Steps) {
		t.Fatalf("final steps = %+v, want %+v from emitted updates", result.Steps, steps)
	}
	final := summarizeRemoteSetupProgress(result.Steps)
	if final.ActiveStep != nil || (outcome == remoteSetupSucceeded && final.Fraction != 1) {
		t.Fatalf("unexpected final progress: %+v", final)
	}
	return append(progress, final)
}

func assertRemoteSetupCancellation(t *testing.T, attempt remoteSetupAttempt, stepID string) {
	t.Helper()
	var failure *remoteSetupError
	if attempt.result.Outcome != remoteSetupCancelled || !errors.Is(attempt.err, context.Canceled) ||
		!errors.As(attempt.err, &failure) || !failure.Cancelled || failure.IsNetwork || failure.StepID != stepID {
		t.Fatalf("unexpected cancellation: outcome=%q error=%#v", attempt.result.Outcome, attempt.err)
	}
	if stepID == "" {
		if len(attempt.updates) != 0 {
			t.Fatalf("unexpected progress before cancellation: %+v", attempt.updates)
		}
		return
	}
	index := slices.IndexFunc(attempt.result.Steps, func(step remoteStep) bool { return step.ID == stepID })
	if index < 0 {
		t.Fatalf("missing interrupted step %s", stepID)
	}
	active := attempt.result.Steps[index]
	if active.State != remoteStepCancelled || active.Detail != "cancelled by user" || active.IsNetwork {
		t.Fatalf("unexpected interrupted step: %+v", active)
	}
	for _, step := range attempt.result.Steps[index+1:] {
		if step.State != remoteStepPending {
			t.Fatalf("unstarted step changed on cancel: %+v", step)
		}
	}
}

func TestRunRemoteSetupUsesDiscoveredHarbor(t *testing.T) {
	fixture := newRemoteSetupStub(t)
	t.Setenv("AH_SETUP_TEST_EXISTING_HARBOR", remoteSetupStubHarborPath)

	for _, mode := range []remoteInstallMode{remoteInstallAuto, remoteInstallNone} {
		t.Run(string(mode), func(t *testing.T) {
			req := fixture.req
			req.HarborMode = mode
			start := len(fixture.calls(t))
			attempt := recordRemoteSetup(t.Context(), harborService{}, req, nil)
			want := []string{"verify-ssh running", "verify-ssh done"}
			if mode == remoteInstallAuto {
				want = append(want, "install-harbor skipped")
			}
			want = append(want, "prepare-workspace running", "prepare-workspace done", "save-machine running", "save-machine done")
			assertRemoteSetupAttempt(t, req, attempt, remoteSetupSucceeded, want)
			if mode == remoteInstallAuto {
				step := attempt.result.Steps[1]
				if step.Detail != remoteSetupStubHarborPath || step.HarborPath != remoteSetupStubHarborPath {
					t.Fatalf("skip update lost the discovered executable: %+v", step)
				}
			}
			if cp := attempt.result.Checkpoints; cp.HarborPath != remoteSetupStubHarborPath || !cp.MachineSaved || !reflect.DeepEqual(cp.Workspace, &fixture.workspace) {
				t.Fatalf("unexpected checkpoints: %+v", cp)
			}
			calls := fixture.calls(t)[start:]
			if len(calls) != 6 || !slices.Equal(calls[:4], []string{"herdr-help", "herdr-list", "verify-ssh", "cli-status"}) ||
				!strings.HasPrefix(calls[4], "prepare-workspace '"+remoteSetupStubHarborPath+"' ") || calls[5] != "save-machine" {
				t.Fatalf("unexpected subprocess calls: %v", calls)
			}
		})
	}
}

func TestRunRemoteSetupPreflightFailures(t *testing.T) {
	fixture := newRemoteSetupStub(t)
	for _, tc := range []struct {
		name   string
		adjust func(*remoteSetupRequest)
		phrase string
		calls  []string
	}{
		{name: "invalid name", adjust: func(r *remoteSetupRequest) { r.Name = "-invalid" }, phrase: "invalid machine name"},
		{name: "invalid target", adjust: func(r *remoteSetupRequest) { r.Target = "-invalid" }, phrase: "invalid SSH target"},
		{name: "invalid state", adjust: func(r *remoteSetupRequest) { r.StateDir = "relative" }, phrase: "state directory must be an absolute path"},
		{name: "duplicate name", adjust: func(r *remoteSetupRequest) {}, phrase: "machine name already exists", calls: []string{"herdr-help", "herdr-list"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AH_SETUP_TEST_MACHINES", `[{"label":"Build"}]`)
			req := fixture.req
			tc.adjust(&req)
			start := len(fixture.calls(t))
			attempt := recordRemoteSetup(t.Context(), harborService{}, req, nil)
			assertRemoteSetupAttempt(t, req, attempt, remoteSetupFailed, nil)
			if !strings.Contains(attempt.err.Error(), tc.phrase) {
				t.Fatalf("error = %v, want %q", attempt.err, tc.phrase)
			}
			if cp := attempt.result.Checkpoints; !reflect.DeepEqual(cp, remoteSetupCheckpoints{Key: remoteSetupCheckpointKey(req)}) {
				t.Fatalf("unexpected checkpoints before setup: %+v", cp)
			}
			if calls := fixture.calls(t)[start:]; !slices.Equal(calls, tc.calls) {
				t.Fatalf("preflight calls = %v, want %v", calls, tc.calls)
			}
		})
	}

	t.Run("pre-cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		start := len(fixture.calls(t))
		attempt := recordRemoteSetup(ctx, harborService{}, fixture.req, nil)
		assertRemoteSetupAttempt(t, fixture.req, attempt, remoteSetupCancelled, nil)
		assertRemoteSetupCancellation(t, attempt, "")
		if calls := fixture.calls(t)[start:]; len(calls) != 0 {
			t.Fatalf("pre-cancelled setup started subprocesses: %v", calls)
		}
	})
}

func cancelRemoteSetupSubprocess(t *testing.T, fixture remoteSetupStub, req remoteSetupRequest, blocked string) remoteSetupAttempt {
	t.Helper()
	t.Setenv("AH_SETUP_TEST_BLOCK", blocked)
	start := len(fixture.calls(t))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	var attempt remoteSetupAttempt
	go func() {
		defer close(done)
		attempt = recordRemoteSetup(ctx, harborService{}, req, nil)
	}()
	defer func() {
		cancel()
		<-done
	}()

	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			t.Fatalf("setup returned before reaching blocked subprocess %q: %v, calls=%v", blocked, attempt.err, fixture.calls(t)[start:])
		case <-ctx.Done():
			t.Fatalf("waiting for subprocess %q: %v, calls=%v", blocked, ctx.Err(), fixture.calls(t)[start:])
		case <-tick.C:
			for _, call := range fixture.calls(t)[start:] {
				if command, _, _ := strings.Cut(call, " "); command == blocked {
					cancel()
					<-done
					return attempt
				}
			}
		}
	}
}

func TestRunRemoteSetupSubprocessCancellation(t *testing.T) {
	fixture := newRemoteSetupStub(t)
	for _, tc := range []struct {
		blocked        string
		stepID         string
		harborRetained bool
		workspaceReady bool
		machineSaved   bool
	}{
		{blocked: "herdr-list"},
		{blocked: "verify-ssh", stepID: "verify-ssh"},
		{blocked: "cli-status", stepID: "verify-ssh"},
		{blocked: "prepare-workspace", stepID: "prepare-workspace", harborRetained: true},
		{blocked: "save-machine", stepID: "save-machine", harborRetained: true, workspaceReady: true},
		{blocked: "install-cli:codex", stepID: "install-cli:codex", harborRetained: true, workspaceReady: true, machineSaved: true},
	} {
		t.Run(tc.blocked, func(t *testing.T) {
			req := fixture.req
			req.CLIs = []string{"claude", "codex"}
			if tc.blocked == "cli-status" {
				t.Setenv("AH_SETUP_TEST_EXISTING_HARBOR", remoteSetupStubHarborPath)
			}
			attempt := cancelRemoteSetupSubprocess(t, fixture, req, tc.blocked)
			assertRemoteSetupCancellation(t, attempt, tc.stepID)
			if final := summarizeRemoteSetupProgress(attempt.result.Steps); final.ActiveStep != nil {
				t.Fatalf("step still running after cancellation: %+v", final.ActiveStep)
			}
			wantCheckpoints := remoteSetupCheckpoints{Key: remoteSetupCheckpointKey(req), MachineSaved: tc.machineSaved}
			if tc.harborRetained {
				wantCheckpoints.HarborPath = remoteSetupStubHarborPath
			}
			if tc.workspaceReady {
				wantCheckpoints.Workspace = &fixture.workspace
			}
			if tc.machineSaved {
				wantCheckpoints.CompletedCLIs = map[string]bool{"claude": true}
			}
			if cp := attempt.result.Checkpoints; !reflect.DeepEqual(cp, wantCheckpoints) {
				t.Fatalf("cancelled checkpoints = %+v, want %+v", cp, wantCheckpoints)
			}
			if !tc.machineSaved {
				return
			}

			t.Setenv("AH_SETUP_TEST_BLOCK", "")
			start := len(fixture.calls(t))
			req = withRemoteSetupCheckpoints(req, attempt.result.Checkpoints)
			retry := recordRemoteSetup(t.Context(), harborService{}, req, nil)
			assertRemoteSetupAttempt(t, req, retry, remoteSetupSucceeded, []string{
				"verify-ssh running", "verify-ssh done", "install-harbor done",
				"prepare-workspace done", "save-machine done", "install-cli:claude done",
				"install-cli:codex running", "install-cli:codex done",
			})
			if calls := fixture.calls(t)[start:]; !slices.Equal(calls, []string{"verify-ssh", "install-cli:codex official"}) {
				t.Fatalf("retry subprocess calls = %v", calls)
			}
			wantCheckpoints.CompletedCLIs["codex"] = true
			if cp := retry.result.Checkpoints; !reflect.DeepEqual(cp, wantCheckpoints) {
				t.Fatalf("retry checkpoints = %+v, want %+v", cp, wantCheckpoints)
			}
		})
	}
}

func TestRunRemoteSetupSubprocessTimeoutIsFailure(t *testing.T) {
	fixture := newRemoteSetupStub(t)
	for _, tc := range []struct {
		blocked  string
		stepID   string
		deadline time.Duration
	}{
		{blocked: "verify-ssh", stepID: "verify-ssh", deadline: 20 * time.Second},
		{blocked: "cli-status", stepID: "verify-ssh", deadline: 20 * time.Second},
		{blocked: "prepare-workspace", stepID: "prepare-workspace", deadline: 45 * time.Second},
		{blocked: "save-machine", stepID: "save-machine", deadline: 30 * time.Second},
	} {
		t.Run(tc.blocked, func(t *testing.T) {
			original := remoteSetupWithTimeout
			t.Cleanup(func() { remoteSetupWithTimeout = original })
			var usedDeadline bool
			remoteSetupWithTimeout = func(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
				if timeout == tc.deadline {
					usedDeadline = true
					timeout = time.Second
				}
				return context.WithTimeout(parent, timeout)
			}
			t.Setenv("AH_SETUP_TEST_BLOCK", tc.blocked)
			if tc.blocked == "cli-status" {
				t.Setenv("AH_SETUP_TEST_EXISTING_HARBOR", remoteSetupStubHarborPath)
			}
			start := len(fixture.calls(t))
			ctx := t.Context()
			attempt := recordRemoteSetup(ctx, harborService{}, fixture.req, nil)
			var failure *remoteSetupError
			if ctx.Err() != nil || !usedDeadline || attempt.result.Outcome != remoteSetupFailed ||
				!errors.Is(attempt.err, context.DeadlineExceeded) || errors.Is(attempt.err, context.Canceled) ||
				!errors.As(attempt.err, &failure) || failure.Cancelled || failure.StepID != tc.stepID {
				t.Fatalf("unexpected timeout: parent=%v outcome=%q error=%#v", ctx.Err(), attempt.result.Outcome, attempt.err)
			}
			calls := fixture.calls(t)[start:]
			if len(calls) == 0 {
				t.Fatal("timeout fixture never started a subprocess")
			}
			lastCommand, _, _ := strings.Cut(calls[len(calls)-1], " ")
			if lastCommand != tc.blocked {
				t.Fatalf("last subprocess = %q, want %q", lastCommand, tc.blocked)
			}
			if len(attempt.updates) == 0 {
				t.Fatal("timeout did not emit a step")
			}
			last := attempt.updates[len(attempt.updates)-1]
			if last.ID != tc.stepID || last.State != remoteStepFailed || !strings.Contains(last.Detail, context.DeadlineExceeded.Error()) {
				t.Fatalf("unexpected timed-out step: %+v", last)
			}
			if final := summarizeRemoteSetupProgress(attempt.result.Steps); final.ActiveStep != nil {
				t.Fatalf("step still running after timeout: %+v", final.ActiveStep)
			}
		})
	}
}

func TestRunRemoteSetupPartialCLIFailureAndMirrorRetry(t *testing.T) {
	fixture := newRemoteSetupStub(t)
	t.Setenv("AH_SETUP_TEST_FAIL_OFFICIAL", "claude")
	req := fixture.req
	req.CLIs = []string{"codex", "claude"}
	attempt := recordRemoteSetup(t.Context(), harborService{}, req, nil)
	assertRemoteSetupAttempt(t, req, attempt, remoteSetupFailed, []string{
		"verify-ssh running", "verify-ssh done", "install-harbor running", "install-harbor done",
		"prepare-workspace running", "prepare-workspace done", "save-machine running", "save-machine done",
		"install-cli:codex running", "install-cli:codex done", "install-cli:claude running", "install-cli:claude failed",
	})
	var failure *remoteSetupError
	if !errors.As(attempt.err, &failure) || !failure.IsNetwork || failure.ClientID != "claude" ||
		!strings.Contains(failure.Error(), "i/o timeout") || strings.Contains(failure.Error(), "Permanently added") {
		t.Fatalf("unexpected Claude failure: %#v", attempt.err)
	}
	cp := attempt.result.Checkpoints
	want := remoteSetupCheckpoints{
		Key: remoteSetupCheckpointKey(req), HarborPath: remoteSetupStubHarborPath,
		Workspace: &fixture.workspace, MachineSaved: true, CompletedCLIs: map[string]bool{"codex": true},
	}
	if !reflect.DeepEqual(cp, want) {
		t.Fatalf("failure checkpoints = %+v, want %+v", cp, want)
	}
	start := len(fixture.calls(t))
	req.CLISource = remoteInstallCNMirror
	req = withRemoteSetupCheckpoints(req, cp)
	if !reflect.DeepEqual(req.Checkpoints, cp) {
		t.Fatalf("changing CLI source lost checkpoints: %+v", req.Checkpoints)
	}
	retry := recordRemoteSetup(t.Context(), harborService{}, req, nil)
	assertRemoteSetupAttempt(t, req, retry, remoteSetupSucceeded, []string{
		"verify-ssh running", "verify-ssh done", "install-harbor done", "prepare-workspace done",
		"save-machine done", "install-cli:codex done", "install-cli:claude running", "install-cli:claude done",
	})
	if calls := fixture.calls(t)[start:]; !slices.Equal(calls, []string{"verify-ssh", "install-cli:claude cn"}) {
		t.Fatalf("mirror retry subprocess calls = %v", calls)
	}
	if !reflect.DeepEqual(cp, want) || !reflect.DeepEqual(req.Checkpoints, want) {
		t.Fatal("retry mutated its input checkpoints")
	}
	want.CompletedCLIs["claude"] = true
	if !reflect.DeepEqual(retry.result.Checkpoints, want) {
		t.Fatalf("retry checkpoints = %+v, want %+v", retry.result.Checkpoints, want)
	}

	for _, tc := range []struct {
		name   string
		change func(*remoteSetupRequest)
	}{
		{"HarborMode", func(r *remoteSetupRequest) { r.HarborMode = remoteInstallLocalUpload }},
		{"Target", func(r *remoteSetupRequest) { r.Target = "elsewhere" }},
		{"Name", func(r *remoteSetupRequest) { r.Name = "Another machine" }},
		{"StateDir", func(r *remoteSetupRequest) { r.StateDir = "/srv/another-state" }},
		{"Binary", func(r *remoteSetupRequest) { r.Binary = "/srv/other-harbor" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := req
			tc.change(&changed)
			changed = withRemoteSetupCheckpoints(changed, cp)
			want := remoteSetupCheckpoints{Key: remoteSetupCheckpointKey(changed)}
			if want.Key == cp.Key || !reflect.DeepEqual(changed.Checkpoints, want) {
				t.Fatalf("%s change kept stale checkpoints: %+v", tc.name, changed.Checkpoints)
			}
		})
	}
}

func TestRemoteSetupServiceContractParity(t *testing.T) {
	fixture := newRemoteSetupStub(t)
	verify := []string{"verify-ssh running", "verify-ssh done"}
	download := []string{"install-harbor running", "install-harbor done"}
	save := []string{"prepare-workspace running", "prepare-workspace done", "save-machine running", "save-machine done"}
	codex := []string{"install-cli:codex running", "install-cli:codex done"}
	claude := []string{"install-cli:claude running", "install-cli:claude done"}
	throughCodex := slices.Concat(verify, download, save, codex)
	for _, tc := range []struct {
		name         string
		existing     bool
		fail         bool
		cancelAt     string
		outcome      remoteSetupOutcome
		transitions  []string
		completedCLI map[string]bool
	}{
		{
			name: "success", outcome: remoteSetupSucceeded, transitions: slices.Concat(throughCodex, claude),
			completedCLI: map[string]bool{"codex": true, "claude": true},
		},
		{
			name: "auto skip", existing: true, outcome: remoteSetupSucceeded,
			transitions:  slices.Concat(verify, []string{"install-harbor skipped"}, save, codex, claude),
			completedCLI: map[string]bool{"codex": true, "claude": true},
		},
		{
			name: "failure", fail: true, outcome: remoteSetupFailed, completedCLI: map[string]bool{"codex": true},
			transitions: append(slices.Clone(throughCodex), "install-cli:claude running", "install-cli:claude failed"),
		},
		{
			name: "cancelled", cancelAt: "install-cli:claude", outcome: remoteSetupCancelled, completedCLI: map[string]bool{"codex": true},
			transitions: append(slices.Clone(throughCodex), "install-cli:claude running", "install-cli:claude cancelled"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := fixture.req
			req.CLIs = []string{"codex", "claude"}
			mock := &mockRemoteMachineService{SetupWorkspace: fixture.workspace}
			if tc.existing {
				req.HarborMode = remoteInstallAuto
				t.Setenv("AH_SETUP_TEST_EXISTING_HARBOR", remoteSetupStubHarborPath)
				mock.probeResult.HarborPath = remoteSetupStubHarborPath
			}
			if tc.fail {
				t.Setenv("AH_SETUP_TEST_FAIL_OFFICIAL", "claude")
				mock.SetupError = &remoteSetupError{StepID: "install-cli:claude", Summary: "i/o timeout", IsNetwork: true}
			}
			check := func(service remoteMachineService) []remoteSetupProgress {
				t.Helper()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				attempt := recordRemoteSetup(ctx, service, req, func(step remoteStep) {
					if step.ID == tc.cancelAt && step.State == remoteStepRunning {
						cancel()
					}
				})
				progress := assertRemoteSetupAttempt(t, req, attempt, tc.outcome, tc.transitions)
				if tc.cancelAt != "" {
					assertRemoteSetupCancellation(t, attempt, tc.cancelAt)
				}
				if tc.fail {
					var failure *remoteSetupError
					if !errors.As(attempt.err, &failure) || failure.StepID != "install-cli:claude" || failure.ClientID != "claude" || !failure.IsNetwork || failure.Cancelled {
						t.Fatalf("unexpected failure from %T: %#v", service, attempt.err)
					}
				}
				want := remoteSetupCheckpoints{
					Key: remoteSetupCheckpointKey(req), HarborPath: remoteSetupStubHarborPath,
					Workspace: &fixture.workspace, MachineSaved: true, CompletedCLIs: tc.completedCLI,
				}
				if !reflect.DeepEqual(attempt.result.Checkpoints, want) || !reflect.DeepEqual(attempt.result.Workspace, fixture.workspace) {
					t.Fatalf("unexpected checkpoints/workspace from %T: %+v", service, attempt.result)
				}
				if tc.existing && attempt.result.Steps[1].HarborPath != remoteSetupStubHarborPath {
					t.Fatalf("skip update lost Harbor path from %T: %+v", service, attempt.result.Steps[1])
				}
				return progress
			}
			realProgress := check(harborService{})
			if mockProgress := check(mock); !reflect.DeepEqual(mockProgress, realProgress) {
				t.Fatalf("mock progress = %+v, real progress = %+v", mockProgress, realProgress)
			}
		})
	}
}

func TestRemoteHarborInstallArchiveLegacyCompanion(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		files := validHarborTestFiles()
		if legacy {
			files["codex-auth"] = "#!/bin/sh\nexit 0\n"
		}
		archive, _ := buildTestTarGz(t, files)
		path := filepath.Join(t.TempDir(), "release.tar.gz")
		if err := os.WriteFile(path, archive, 0600); err != nil {
			t.Fatal(err)
		}
		if err := validateHarborReleaseArchive(path); err != nil {
			t.Fatalf("archive with legacy companion=%v: %v", legacy, err)
		}
	}
	for _, kind := range []byte{tar.TypeSymlink, tar.TypeLink, tar.TypeDir} {
		var archive bytes.Buffer
		gz := gzip.NewWriter(&archive)
		tarWriter := tar.NewWriter(gz)
		header := &tar.Header{Name: "codex-auth", Mode: 0755, Typeflag: kind}
		if kind == tar.TypeSymlink || kind == tar.TypeLink {
			header.Linkname = "agent-harbor"
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if err := tarWriter.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "invalid.tar.gz")
		if err := os.WriteFile(path, archive.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		if err := validateHarborReleaseArchive(path); err == nil || !strings.Contains(err.Error(), "expected a regular archive entry") {
			t.Fatalf("archive accepted companion type %q: %v", kind, err)
		}
	}
}
