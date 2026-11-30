package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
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
		"codex-auth":   "#!/bin/sh\necho auth\n",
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

	p1, s1, tag1, err := downloadHarborReleaseLocally(context.Background(), "linux", "amd64", "")
	if err != nil {
		t.Fatalf("first download failed: %v", err)
	}
	if tag1 != "v0.1.0-dev.99" || s1 != sum || downloads.Load() != 1 {
		t.Fatalf("unexpected result: path=%s sum=%s tag=%s downloads=%d", p1, s1, tag1, downloads.Load())
	}

	// Second call must reuse verified cache without downloading again.
	p2, s2, tag2, err := downloadHarborReleaseLocally(context.Background(), "linux", "amd64", "")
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

	if _, _, _, err := downloadHarborReleaseLocally(context.Background(), "linux", "amd64", "v1"); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected checksum mismatch, got: %v", err)
	}
	if _, _, _, err := downloadHarborReleaseLocally(context.Background(), "linux", "amd64", "v2"); err == nil || !strings.Contains(err.Error(), "unsafe archive path") {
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

func TestRunRemoteSetupFullLocalUploadPipelineAndSteps(t *testing.T) {
	b := newTestBridge(t)
	harborTar, harborSum := buildTestTarGz(t, validHarborTestFiles())
	codexTar, codexSum := buildTestTarGz(t, map[string]string{"codex": "codex-elf"})
	codexArchivePath := filepath.Join(b.root, "codex-linux-amd64.tar.gz")
	if err := os.WriteFile(codexArchivePath, codexTar, 0600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_, _ = w.Write([]byte("v0.1.0-dev.16\n"))
		case "/releases/v0.1.0-dev.16/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  agent-harbor-v0.1.0-dev.16-linux-amd64.tar.gz\n", harborSum)
		case "/releases/v0.1.0-dev.16/agent-harbor-v0.1.0-dev.16-linux-amd64.tar.gz":
			_, _ = w.Write(harborTar)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("AGENT_HARBOR_CHANNEL_URL", srv.URL+"/latest")
	t.Setenv("AGENT_HARBOR_DOWNLOAD_BASE", srv.URL+"/releases")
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
	t.Setenv("AGENT_HARBOR_CHANNEL_URL", srv.URL+"/latest")
	t.Setenv("AGENT_HARBOR_DOWNLOAD_BASE", srv.URL+"/releases")
	var doneIDs []string
	w, err := runRemoteSetup(context.Background(), remoteSetupRequest{
		Name:       "Build",
		Target:     "workbox",
		HarborMode: remoteInstallLocalUpload,
		CodexMode:  remoteInstallLocalUpload,
		StateDir:   stateDir,
		Native:     true,
	}, func(step remoteStep) {
		if step.State == remoteStepDone {
			doneIDs = append(doneIDs, step.ID)
		}
	})
	if err != nil {
		t.Fatalf("runRemoteSetup failed: %v", err)
	}
	if w.ID != wid || w.Executable != execPath {
		t.Fatalf("unexpected workspace: %+v", w)
	}
	want := "verify-ssh,install-harbor,prepare-workspace,save-machine,install-cli:codex"
	if strings.Join(doneIDs, ",") != want {
		t.Fatalf("steps = %v, want %s", doneIDs, want)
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

func TestRunRemoteSetupSavesMachineBeforeCLIsAndReusesCheckpointsOnMirrorRetry(t *testing.T) {
	b := newTestBridge(t)
	herdrStub := `#!/bin/sh
case "$*" in
  *--version*) echo 'herdr 0.9.5' ;;
  *'machine add --help'*) echo 'Usage: herdr machine add --remote-executable PATH' ;;
  *'machine list --json'*) echo '[]' ;;
  *'machine add'*) echo "add" >> ` + shellQuote(filepath.Join(b.root, "herdr-add.log")) + `; echo 'saved' ;;
  *) echo '{}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(b.root, "bin", "herdr"), []byte(herdrStub), 0700); err != nil {
		t.Fatal(err)
	}

	wid := strings.Repeat("b", 32)
	stateDir := "/srv/harbor-state"
	execPath := filepath.Join(stateDir, "herdr", "bin", "remote-herdr-"+wid)
	sshLog := filepath.Join(b.root, "ssh-calls.log")
	sshStub := `#!/bin/sh
cmd="$*"
printf '%s\n' "$cmd" >> ` + shellQuote(sshLog) + `
for last; do :; done
b64=$(printf '%s\n' "$last" | awk '{print $NF}')
decoded=$(printf '%s' "$b64" | base64 -d 2>/dev/null || printf '%s' "$b64" | base64 -D)
case "$cmd" in
  *"harbor-install"*)
    echo '/home/dev/.local/bin/agent-harbor'
    ;;
  *"remote' 'prepare"*)
    printf '{"version":1,"id":"%s","state":"%s","executable":"%s","session":"agent-harbor","herdr":"/usr/bin/herdr"}\n' ` + shellQuote(wid) + ` ` + shellQuote(stateDir) + ` ` + shellQuote(execPath) + `
    ;;
  *"harbor-exec"*)
    case "$decoded" in
      *"--mirror"*'cn'*)
        if printf '%s' "$decoded" | grep -q "'claude'"; then
          echo '{"id":"claude","name":"Claude Code","installed":true,"source":"npm","version":"2.1.0","compatibility":"compatible"}'
        else
          echo '{"id":"codex","name":"Codex","installed":true,"source":"npm","version":"0.175.0","compatibility":"compatible"}'
        fi
        ;;
      *)
        echo "Warning: Permanently added 'cnb.space' (RSA) to the list of known hosts." >&2
        echo "Error: dial tcp releases.openai.com:443: i/o timeout"
        exit 1
        ;;
    esac
    ;;
  *)
    printf 'OS=linux\nARCH=amd64\nHOME=/home/dev\nHARBOR=\nHARBOR_VERSION=\nCODEX=\nHAS_CURL=1\nHAS_TAR=1\nHAS_SHA256=1\nHAS_NPM=1\n'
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

	var savedHarbor string
	var savedWS *remoteWorkspace
	var machineSaved bool
	ws, err := runRemoteSetup(context.Background(), remoteSetupRequest{
		Name:       "CNB",
		Target:     "cnb",
		HarborMode: remoteInstallRemote,
		CLIs:       []string{"codex", "claude"},
		CLISource:  remoteInstallRemote,
		StateDir:   stateDir,
		Native:     true,
	}, func(step remoteStep) {
		if step.State == remoteStepDone {
			if step.HarborPath != "" {
				savedHarbor = step.HarborPath
			}
			if step.Workspace != nil {
				cp := *step.Workspace
				savedWS = &cp
			}
			if step.MachineSaved {
				machineSaved = true
			}
		}
	})
	if err == nil {
		t.Fatal("expected official CLI install to fail with timeout")
	}
	var rErr *remoteSetupError
	if !strings.Contains(err.Error(), "i/o timeout") || strings.Contains(err.Error(), "Permanently added") {
		t.Fatalf("expected clean timeout error without SSH warning, got: %v", err)
	}
	if !machineSaved || savedHarbor == "" || savedWS == nil || ws.ID != wid {
		t.Fatalf("expected machine saved before CLI failure: saved=%v harbor=%q ws=%+v", machineSaved, savedHarbor, ws)
	}
	if ok := func() bool {
		if re, ok := err.(*remoteSetupError); ok {
			rErr = re
			return true
		}
		return false
	}(); !ok || !rErr.IsNetwork || rErr.ClientID != "codex" {
		t.Fatalf("expected network remoteSetupError for codex, got: %#v", err)
	}

	// Retry with China mirror reusing checkpoints: must NOT re-install Harbor or re-run herdr machine add.
	_ = os.WriteFile(sshLog, nil, 0600)
	ws2, err := runRemoteSetup(context.Background(), remoteSetupRequest{
		Name:               "CNB",
		Target:             "cnb",
		HarborMode:         remoteInstallRemote,
		CLIs:               []string{"codex", "claude"},
		CLISource:          remoteInstallCNMirror,
		StateDir:           stateDir,
		Native:             true,
		Probe:              &remoteProbeResult{Target: "cnb", OS: "linux", Arch: "amd64", HasNPM: true},
		ResumeHarborPath:   savedHarbor,
		ResumeWorkspace:    savedWS,
		ResumeMachineSaved: true,
	}, nil)
	if err != nil {
		t.Fatalf("China mirror resume retry failed: %v", err)
	}
	if ws2.ID != wid {
		t.Fatalf("unexpected resumed workspace: %+v", ws2)
	}
	retrySSH, _ := os.ReadFile(sshLog)
	if strings.Contains(string(retrySSH), "harbor-install") || strings.Contains(string(retrySSH), "remote' 'prepare") {
		t.Fatalf("checkpoint resume should not re-run harbor install or remote prepare:\n%s", retrySSH)
	}
	addLog, _ := os.ReadFile(filepath.Join(b.root, "herdr-add.log"))
	if strings.Count(string(addLog), "add") != 1 {
		t.Fatalf("expected herdr machine add to run only once across retries, log=%q", addLog)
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
