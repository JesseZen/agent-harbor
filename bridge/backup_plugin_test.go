package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const backupPluginTestRepo = "oci://registry.example/team/backups"

func TestBackupPluginRepository(t *testing.T) {
	valid := map[string]string{
		backupPluginTestRepo:                         "oci",
		"oci://localhost:5000/team/product:Tag_2.0":  "oci",
		"oci://[::1]:5000/team/product/sub:_release": "oci",
		"plugin:oci://host/team/product:latest":      "oci",
		"plugin:x://bucket:custom/path":              "x",
		"plugin:x-y_1://https://example.com/b/a@b":   "x-y_1",
	}
	for repo, want := range valid {
		name, ok, err := parseBackupPluginRepository(repo)
		if !ok || err != nil || name != want || !isRemoteBackupRepository(repo) ||
			validateBackupRepositoryURI(repo) != nil || checkBackupRepository(repo) != nil {
			t.Errorf("valid repository %q resolved to %q, %t, %v", repo, name, ok, err)
		}
	}
	invalid := []string{
		"plugin://bucket", "plugin:name://", "plugin:Upper://bucket", "plugin:-a://bucket",
		"plugin:" + strings.Repeat("a", 33) + "://bucket", "plugin:x://a b", "plugin:x://a\u00a0b",
		"plugin:x://a\x1fb", "plugin:x://host?secret", "plugin:x://host#secret",
		"plugin:x://user:secret@host", "plugin:x://https://user:secret@host",
		"oci:registry.example/team/backups", "oci:///team/backups", "oci://user:secret@host/a/b",
		"oci://bad_host/a/b", "oci://[example.com]/a/b", "oci://host:/a/b", "oci://host:65536/a/b",
		"oci://host/a", "oci://host/a//b", "oci://host/a/./b", "oci://host/a/../b",
		"oci://host/../b", "oci://host/a/%2e%2e/b", "oci://host/a%2fb",
		"oci://host/a/b/", "oci://host/a/b c", "oci://host/a/b%20c", "oci://host/a/b%00c",
		"oci://host/a/b?secret", "oci://host/a/b#secret", "oci://host/a/b%3fsecret",
		"oci://host/a:b/c", "oci://host/a/b:", "oci://host/a/b:-tag",
		"oci://host/a/b%3atag", "oci://host/a/b:%74ag",
		"oci://host./a/b", "oci://host/a/Upper", "oci://host/a/-b", "plugin:oci://host/a/b%2fc",
		"oci://host/a/b:" + strings.Repeat("a", 129), " " + backupPluginTestRepo,
	}
	for _, repo := range invalid {
		for _, validate := range []func(string) error{validateBackupRepositoryURI, checkBackupRepository} {
			if err := validate(repo); err == nil || strings.Contains(err.Error(), "secret") {
				t.Errorf("invalid repository %q accepted or exposed credentials: %v", repo, err)
			}
		}
	}
	if name, ok, err := parseBackupPluginRepository("rclone:fixture:path"); name != "" || ok || err != nil {
		t.Fatalf("ordinary backend parsed as a plugin: %q %t %v", name, ok, err)
	}
}

func TestBackupPluginDiscovery(t *testing.T) {
	dir := backupTestDir(t)
	root := filepath.Join(dir, "state")
	exe := filepath.Join(dir, "bundle", "ah")
	t.Setenv("AGENT_HARBOR_DEV_IDENTITY_EXECUTABLE", exe)
	t.Setenv("PATH", filepath.Join(dir, "path"))
	t.Setenv("AGENT_HARBOR_BACKUP_PLUGIN_BLOB_STORE_BIN", filepath.Join(dir, "override"))
	t.Setenv("AGENT_HARBOR_BACKUP_PLUGIN_OCI_BIN", "")
	backupTestWrite(t, exe, "#!/bin/sh\nexit 0\n", 0700)
	name := "ah-backup-blob-store"
	local := filepath.Join(root, "plugins", name)
	sibling := filepath.Join(filepath.Dir(exe), name)
	path := filepath.Join(dir, "path", name)
	override := os.Getenv("AGENT_HARBOR_BACKUP_PLUGIN_BLOB_STORE_BIN")
	for _, file := range []string{local, sibling, path, override} {
		backupTestWrite(t, file, "#!/bin/sh\nexit 0\n", 0755)
	}
	assertPath := func(want string) {
		t.Helper()
		got := resolveBackupPlugin(root, "blob-store")
		if !got.Available || !got.Required || got.Name != "plugin:blob-store" || got.Path != want || len(got.args) != 0 {
			t.Fatalf("plugin discovery = %+v, want %s", got, want)
		}
	}
	assertPath(override)
	t.Setenv("AGENT_HARBOR_BACKUP_PLUGIN_BLOB_STORE_BIN", "")
	assertPath(local)
	if err := os.Chmod(local, 0775); err != nil {
		t.Fatal(err)
	}
	assertPath(sibling)
	if err := os.Remove(sibling); err != nil {
		t.Fatal(err)
	}
	assertPath(path)
	if err := os.Remove(local); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, local); err != nil {
		t.Fatal(err)
	}
	assertPath(path)
	symlinkRoot := filepath.Join(dir, "symlink-parent")
	if err := os.Mkdir(symlinkRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(path), filepath.Join(symlinkRoot, "plugins")); err != nil {
		t.Fatal(err)
	}
	if tool := resolveBackupPlugin(symlinkRoot, "blob-store"); tool.Path != path {
		t.Fatalf("resolved through a symlinked plugins directory: %+v", tool)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if tool := resolveBackupPlugin(root, "blob-store"); tool.Available || tool.Error == "" {
		t.Fatalf("missing generic plugin: %+v", tool)
	}
	if tool := resolveBackupPlugin(root, "oci"); !tool.Available || tool.Path != exe ||
		tool.Name != "plugin:oci" || !slices.Equal(tool.args, []string{"_backup-plugin-oci"}) {
		t.Fatalf("built-in fallback: %+v", tool)
	}
}

func backupPluginFixture(t *testing.T) (dir, root string, cfg backupConfig) {
	t.Helper()
	dir, root, cfg = backupTestWorkspaceSetup(t)
	cfg.Repository = backupPluginTestRepo
	plugin, restic := filepath.Join(dir, "ah-backup-oci"), filepath.Join(dir, "restic")
	t.Setenv("AGENT_HARBOR_BACKUP_PLUGIN_OCI_BIN", plugin)
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	t.Setenv("RESTIC_PASSWORD", "ambient-restic-password")
	t.Setenv("RESTIC_PASSWORD_FILE", cfg.PasswordFile)
	t.Setenv("RESTIC_REPOSITORY_FILE", filepath.Join(dir, "ambient-repo"))
	t.Setenv("RESTIC_OTHER_SETTING", "ambient-restic-setting")
	t.Setenv("AGENT_HARBOR_BACKUP_PASSWORD", "ambient-harbor-password")
	t.Setenv("AGENT_HARBOR_OTHER_PASSWORD_FILE", cfg.PasswordFile)
	t.Setenv("UNRELATED_FIXTURE_SECRET", "ambient-unrelated")
	t.Setenv("OCI_INSECURE_HTTP", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_VALUE_0", "http.extraheader=Authorization: Basic secret")
	t.Setenv("RESTIC_TRACE_DIR", dir)
	t.Setenv("BACKUP_FIXTURE_PW", cfg.PasswordFile)

	backupTestWrite(t, backupBackendEnvPath(root), fmt.Sprintf("PLUGIN_TRACE_DIR=%s\nRESTIC_CACHE_DIR=backend-restic-setting\nAGENT_HARBOR_BACKUP_PASSWORD_FILE=%s\n", dir, cfg.PasswordFile), 0600)
	backupTestWrite(t, plugin, fmt.Sprintf(`#!/bin/sh
set -eu
[ "$#" = 3 ] && [ "$1" = serve ] && [ "$2" = --target ]
case "$3" in
    oci://registry.example/team/backups|oci://registry.example/team/backups:other) ;;
    *) exit 90 ;;
esac
if env | grep -qE '^(RESTIC_|AGENT_HARBOR_.*PASSWORD|UNRELATED_FIXTURE_SECRET|OCI_INSECURE_HTTP=|GIT_CONFIG_)'; then
    exit 91
fi
[ "$GIT_TERMINAL_PROMPT" = 0 ] && [ -n "$HOME" ] && [ -n "$PATH" ]
trace=${PLUGIN_TRACE_DIR:-%s}
printf '%%s\n' "${OCI_TOKEN_FILE:-}" "${BACKEND_FIXTURE:-}" > "$trace/plugin-$$"
printf '%%s\n' '{"version":1,"rest_url":"http://harbor:fixture-loopback-token@127.0.0.1:12345/"}'
cat >/dev/null
if [ -f "$trace/plugin-fails" ]; then
    echo 'http://harbor:fixture-loopback-token@127.0.0.1:12345/?signed=private-query' >&2
    exit 7
fi
`, shellSingleQuote(dir)), 0700)
	backupTestWrite(t, restic, `#!/bin/sh
set -eu
operation=$1; shift
have_lock_flag=0
case "$operation $*" in
    'forget '*--dry-run*) have_lock_flag=1 ;;
esac
case "$operation" in
    snapshots|ls|dump|restore|cat) [ "$1" = --no-lock ]; shift ;;
    init|backup|tag|forget) ;;
    *) exit 92 ;;
esac
for arg do
    case "$arg" in
        --no-lock) [ "$have_lock_flag" = 1 ]; have_lock_flag=2 ;;
        -r|--repo|*fixture-loopback-token*|*127.0.0.1*) exit 93 ;;
    esac
done
[ "$have_lock_flag" != 1 ]
[ "$(cat "$RESTIC_REPOSITORY_FILE")" = rest:http://harbor:fixture-loopback-token@127.0.0.1:12345/ ]
[ "$RESTIC_PASSWORD_FILE" != "$BACKUP_FIXTURE_PW" ]
[ "$(cat "$RESTIC_PASSWORD_FILE")" = test-repo-password ]
[ -z "${RESTIC_PASSWORD+x}${OCI_TOKEN_FILE+x}${AGENT_HARBOR_BACKUP_PASSWORD_FILE:-}" ]
for file in "$RESTIC_PASSWORD_FILE" "$RESTIC_REPOSITORY_FILE"; do
    mode=$(stat -c %a "$file" 2>/dev/null || stat -f %Lp "$file")
    [ "$mode" = 600 ]
done
printf '%s\n' "$operation" "$RESTIC_REPOSITORY_FILE" "$RESTIC_PASSWORD_FILE" > "$RESTIC_TRACE_DIR/restic-$$"
if [ "${BACKUP_FIXTURE_RESTIC_EXIT:-0}" != 0 ]; then
    exit "$BACKUP_FIXTURE_RESTIC_EXIT"
fi
if [ "$operation" = snapshots ] || [ "$operation" = forget ]; then printf '[]\n'; fi
`, 0700)
	return dir, root, cfg
}

func TestBackupPluginResticLifecycle(t *testing.T) {
	dir, root, cfg := backupPluginFixture(t)
	r, err := newBackupRestic(root, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	operations := []string{"snapshots", "ls", "dump", "restore", "cat", "init", "backup", "tag", "forget"}
	errs := make(chan error, len(operations))
	for _, operation := range operations {
		go func() { errs <- r.run(ctx, nil, operation, "fixture") }()
	}
	for range operations {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	traces, err := filepath.Glob(filepath.Join(dir, "restic-*"))
	if err != nil || len(traces) != len(operations) {
		t.Fatalf("restic traces = %v, %v", traces, err)
	}
	var observed []string
	for _, trace := range traces {
		fields := strings.Split(strings.TrimSpace(string(backupTestRead(t, trace))), "\n")
		if len(fields) != 3 {
			t.Fatalf("invalid restic trace: %v", fields)
		}
		observed = append(observed, fields[0])
		for _, file := range fields[1:] {
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Errorf("temporary credential file survived restic: %s (%v)", file, err)
			}
		}
	}
	slices.Sort(observed)
	slices.Sort(operations)
	if !slices.Equal(observed, operations) {
		t.Fatalf("restic operations = %v, want %v", observed, operations)
	}
	backupTestWrite(t, filepath.Join(dir, "plugin-fails"), "", 0600)
	for _, resticExit := range []string{"0", "10"} {
		t.Setenv("BACKUP_FIXTURE_RESTIC_EXIT", resticExit)
		r, err := newBackupRestic(root, cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = r.run(ctx, nil, "snapshots")
		var resticErr backupResticError
		if err == nil || !strings.Contains(err.Error(), "plugin:oci failed (exit status 7)") ||
			strings.Contains(err.Error(), "fixture-loopback-token") || strings.Contains(err.Error(), "private-query") || errors.As(err, &resticErr) {
			t.Fatalf("plugin failure was not safely propagated after restic exit %s: %v", resticExit, err)
		}
	}
}

func TestBackupPluginHandshakeAndShutdown(t *testing.T) {
	valid := "http://harbor:test-token@127.0.0.1:12345/"
	for _, test := range []struct {
		version int
		url     string
		ok      bool
	}{
		{1, valid, true}, {2, valid, false},
		{1, "https://harbor:test-token@127.0.0.1:12345/", false},
		{1, "http://harbor:test-token@localhost:12345/", false},
		{1, "http://harbor:test-token@127.0.0.2:12345/", false},
		{1, "http://harbor:test-token@127.0.0.1/", false},
		{1, "http://harbor:test-token@127.0.0.1:0/", false},
		{1, "http://harbor:test-token@127.0.0.1:12345/path", false},
		{1, valid + "?secret", false}, {1, valid + "#secret", false},
		{1, "http://harbor:@127.0.0.1:12345/", false},
		{1, "http://other:test-token@127.0.0.1:12345/", false},
	} {
		data := fmt.Appendf(nil, `{"version":%d,"rest_url":%q}`, test.version, test.url)
		if got := backupPluginHandshake(data); (got != "") != test.ok {
			t.Errorf("handshake %s yielded %q", data, got)
		}
	}
	dir := backupTestDir(t)
	tool := backupToolStatus{Name: "plugin:fixture", Path: filepath.Join(dir, "plugin")}
	backupTestWrite(t, tool.Path, "#!/bin/sh\ncat >/dev/null\n", 0700)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := startBackupPlugin(ctx, tool, backupPluginTestRepo, os.Environ()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("silent startup did not obey context deadline: %v", err)
	}
	backupTestWrite(t, tool.Path, `#!/bin/sh
trap '' TERM
sleep 60 &
printf '%s\n' "$TMPDIR" "$!" > "$FIXTURE_TRACE"
touch "$TMPDIR/staged"
printf '{"version":1,"rest_url":"http://harbor:test-token@127.0.0.1:12345/"}\n'
if [ "$FIXTURE_FORCED" = 1 ]; then exec sleep 60; fi
cat >/dev/null
`, 0700)
	for _, forced := range []string{"0", "1"} {
		t.Run("forced="+forced, func(t *testing.T) {
			trace := filepath.Join(dir, "trace")
			env := append(os.Environ(), "FIXTURE_TRACE="+trace, "FIXTURE_FORCED="+forced, "TMPDIR="+dir)
			p, url, err := startBackupPlugin(t.Context(), tool, backupPluginTestRepo, env)
			if err != nil || url != valid {
				t.Fatalf("start plugin: %s, %v", url, err)
			}
			stopped := false
			defer func() {
				if !stopped {
					_ = p.stop(context.Background())
				}
			}()
			pgid, err := syscall.Getpgid(p.pid)
			if err != nil || pgid != p.pid {
				t.Fatalf("plugin process group = %d, want %d, error %v", pgid, p.pid, err)
			}
			fields := strings.Split(strings.TrimSpace(string(backupTestRead(t, trace))), "\n")
			tmpDir, childPID := fields[0], fields[1]
			if info, err := os.Stat(tmpDir); err != nil || tmpDir == dir || info.Mode().Perm() != 0700 {
				t.Fatalf("plugin did not receive a private TMPDIR: %v, %v", info, err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
			defer cancel()
			err = p.stop(ctx)
			stopped = true
			if (forced == "1" && !errors.Is(err, context.DeadlineExceeded)) || (forced == "0" && err != nil) {
				t.Fatalf("plugin shutdown: %v", err)
			}
			if err := syscall.Kill(p.pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("plugin leader was not reaped: %v", err)
			}
			if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
				t.Fatalf("plugin TMPDIR survived shutdown: %v", err)
			}
			assertBackupPluginHelperExited(t, childPID)
		})
	}
}

func assertBackupPluginHelperExited(t *testing.T, pid string) {
	t.Helper()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		state, err := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
		// A killed orphan can briefly remain as a zombie until its adopter reaps it.
		if err != nil && len(state) == 0 || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("plugin helper %s survived shutdown", pid)
}

func TestBackupPluginRemoteResticWithoutPlugin(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	cfg.Repository = "rest:https://example.com/repo"
	restic := filepath.Join(dir, "restic")
	t.Setenv("AGENT_HARBOR_RESTIC_BIN", restic)
	backupTestWrite(t, restic, `#!/bin/sh
set -eu
[ "$1" = -r ] && [ "$2" = rest:https://example.com/repo ] && [ -z "${RESTIC_REPOSITORY_FILE+x}" ]
shift 2
case "$1" in
    snapshots|ls|dump|restore) [ "$2" = --no-lock ] ;;
    init|backup|tag|forget) [ "$2" = fixture ] ;;
    *) exit 1 ;;
esac
`, 0700)
	r, err := newBackupRestic(root, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"snapshots", "ls", "dump", "restore", "init", "backup", "tag", "forget"} {
		if err := r.run(context.Background(), nil, operation, "fixture"); err != nil {
			t.Error(err)
		}
	}
}

func TestBackupPluginPruneDryRunDoesNotLock(t *testing.T) {
	_, root, cfg := backupPluginFixture(t)
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	for _, dryRun := range []bool{true, false} {
		if _, err := (harborService{}).BackupPrune(t.Context(), backupPruneOptions{DryRun: dryRun}); err != nil {
			t.Fatalf("prune with dry-run=%t: %v", dryRun, err)
		}
	}
}

func TestBackupPluginCredentialsStayWithRepository(t *testing.T) {
	dir, root, cfg := backupPluginFixture(t)
	oldToken := filepath.Join(dir, "old-token")
	newToken := filepath.Join(dir, "new-token")
	backupTestWrite(t, oldToken, "old fixture credential", 0600)
	backupTestWrite(t, newToken, "new fixture credential", 0400)
	backupTestWrite(t, backupBackendEnvPath(root), "BACKEND_FIXTURE=old\nOCI_TOKEN_FILE="+oldToken+"\n", 0600)
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	other := cfg.Repository + ":other"
	t.Setenv("AGENT_HARBOR_BACKUP_PLUGIN_OTHER_BIN", filepath.Join(dir, "ah-backup-oci"))
	assertReaderEnv := func(repo, token, wantBackend, wantToken string) {
		t.Helper()
		r, err := backupReader(backupListOptions{Repository: repo, PasswordFile: cfg.PasswordFile, OCITokenFile: token})
		if err != nil {
			t.Fatal(err)
		}
		if got := environmentValue(r.pluginEnv, "BACKEND_FIXTURE"); got != wantBackend {
			t.Errorf("%q got backend setting %q, want %q", repo, got, wantBackend)
		}
		if got := environmentValue(r.pluginEnv, "OCI_TOKEN_FILE"); got != wantToken {
			t.Errorf("%q got token path %q, want %q", repo, got, wantToken)
		}
	}
	assertReaderEnv("", "", "old", oldToken)
	assertReaderEnv(cfg.Repository, newToken, "old", newToken)
	assertReaderEnv(other, "", "", "")
	assertReaderEnv(other, newToken, "", newToken)
	assertReaderEnv("plugin:other://fixture", newToken, "", "")

	if err := backupCommand([]string{"init", "--repo", other, "--password-file", cfg.PasswordFile,
		"--set-backend-env", "BACKEND_FIXTURE=new"}); err != nil {
		t.Fatal(err)
	}
	values, _, err := readBackupBackendEnv(root, "")
	if err != nil || len(values) != 1 || values["BACKEND_FIXTURE"] != "new" {
		t.Fatalf("repository switch retained previous backend settings: %v, %v", values, err)
	}
	assertReaderEnv("", "", "new", "")
	// A concurrent reader can have the previous config just after env replacement.
	if err := writeBackupConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	assertReaderEnv("", "", "", "")
	// Switching with no environment flags clears even a legacy unbound file.
	backupTestWrite(t, backupBackendEnvPath(root), "BACKEND_FIXTURE=old\n", 0600)
	if err := backupCommand([]string{"init", "--repo", other, "--password-file", cfg.PasswordFile}); err != nil {
		t.Fatal(err)
	}
	assertReaderEnv("", "", "", "")
}

func TestBackupPluginBackendEnvCLI(t *testing.T) {
	dir, root, cfg := backupPluginFixture(t)
	path := backupBackendEnvPath(root)
	before := backupTestRead(t, path)
	token := filepath.Join(dir, "token file")
	transient := filepath.Join(dir, "transient")
	backupTestWrite(t, token, "fixture", 0400)
	backupTestWrite(t, transient, "transient", 0600)
	initArgs := []string{"init", "--repo", cfg.Repository, "--password-file", cfg.PasswordFile,
		"--set-backend-env", "BACKEND_FIXTURE=first=second", "--set-backend-env", "REMOVE_ME=unused", "--oci-token-file", token}

	backupTestWrite(t, filepath.Join(dir, "plugin-fails"), "", 0600)
	if err := backupCommand(initArgs); err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("init ignored plugin failure: %v", err)
	}
	if got := backupTestRead(t, path); !bytes.Equal(got, before) {
		t.Fatal("failed init changed backend.env")
	}
	if err := os.Remove(filepath.Join(dir, "plugin-fails")); err != nil {
		t.Fatal(err)
	}
	if err := backupCommand(initArgs); err != nil {
		t.Fatal(err)
	}
	assertPluginSaw := func(token, value string) {
		t.Helper()
		traces, err := filepath.Glob(filepath.Join(dir, "plugin-*"))
		if err != nil {
			t.Fatal(err)
		}
		for _, trace := range traces {
			if string(backupTestRead(t, trace)) == token+"\n"+value+"\n" {
				return
			}
		}
		t.Fatal("plugin did not receive the requested backend environment")
	}
	assertPluginSaw(token, "first=second")

	if err := backupCommand([]string{"config", "--unset-backend-env", "REMOVE_ME",
		"--unset-backend-env", "MISSING", "--set-backend-env", "BACKEND_FIXTURE=replaced", "--oci-token-file", token}); err != nil {
		t.Fatal(err)
	}
	values, _, err := readBackupBackendEnv(root, "")
	info, infoErr := os.Stat(path)
	if err != nil || infoErr != nil || info.Mode().Perm() != 0600 ||
		values["OCI_TOKEN_FILE"] != token || values["BACKEND_FIXTURE"] != "replaced" {
		t.Fatalf("backend.env update: %v, %v, %v", values, err, infoErr)
	}
	if _, ok := values["REMOVE_ME"]; ok {
		t.Fatal("backend.env still contains a removed key")
	}
	before = backupTestRead(t, path)
	if err := backupCommand([]string{"snapshots", "--oci-token-file", transient, "--json"}); err != nil {
		t.Fatal(err)
	}
	assertPluginSaw(transient, "replaced")
	if got := backupTestRead(t, path); !bytes.Equal(got, before) {
		t.Fatal("snapshots changed backend.env")
	}
	overview, err := (harborService{}).BackupOverview(context.Background())
	if err != nil || !overview.RepositoryReady || !slices.ContainsFunc(overview.Tools, func(tool backupToolStatus) bool {
		return tool.Name == "plugin:oci" && tool.Available && tool.Path == filepath.Join(dir, "ah-backup-oci")
	}) {
		t.Fatalf("status omitted the plugin tool: %+v, %v", overview, err)
	}

	nonPrivate := filepath.Join(dir, "world-readable")
	backupTestWrite(t, nonPrivate, "fixture", 0644)
	symlink := filepath.Join(dir, "symlink")
	if err := os.Symlink(token, symlink); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--set-backend-env", "RESTIC_PASSWORD=fixture"},
		{"--set-backend-env", "K=fixture\nINJECTED=bad"},
		{"--set-backend-env", "BAD-NAME=fixture"},
		{"--oci-token-file", ""}, {"--oci-token-file", "relative"},
		{"--oci-token-file", nonPrivate}, {"--oci-token-file", symlink},
		{"--set-backend-env", "OCI_TOKEN_FILE=relative"},
		{"--set-backend-env", "CUSTOM_CA_FILE=" + nonPrivate},
		{"--set-backend-env", "CUSTOM_CA_FILE=" + dir + "/../" + filepath.Base(dir) + "/token file"},
	} {
		if err := backupCommand(append([]string{"config"}, args...)); err == nil {
			t.Errorf("backup config accepted invalid %s", args[0])
		}
	}
	if got := backupTestRead(t, path); !bytes.Equal(got, before) {
		t.Fatal("rejected config changed backend.env")
	}

	// Config updates must read and replace backend.env under the same lock.
	const writers = 8
	errs := make(chan error, writers)
	for i := range writers {
		go func() {
			_, err := (harborService{}).backupUpdateConfig(func(*backupConfig) error { return nil },
				backupBackendEnvChanges{{key: "FIXTURE_" + strconv.Itoa(i), value: "saved"}})
			errs <- err
		}()
	}
	for range writers {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	values, _, err = readBackupBackendEnv(root, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range writers {
		if values["FIXTURE_"+strconv.Itoa(i)] != "saved" {
			t.Fatalf("lost backend.env update %d", i)
		}
	}
}

func TestBackupPluginProtectedCredentials(t *testing.T) {
	dir, root, cfg := backupTestWorkspaceSetup(t)
	home := os.Getenv("HOME")
	t.Chdir(dir)
	docker := filepath.Join(dir, "docker")
	dockerBackend := filepath.Join(dir, "docker-backend")
	t.Setenv("DOCKER_CONFIG", "docker")
	skills := filepath.Join(home, ".agents", "skills")
	token := filepath.Join(skills, "oci")
	transient := filepath.Join(skills, "transient")
	other := filepath.Join(skills, "custom-ca")
	cnb := filepath.Join(home, ".cnb", "token")
	defaultDocker := filepath.Join(home, ".docker", "config.json")
	dockerConfig := filepath.Join(docker, "config.json")
	dockerBackendConfig := filepath.Join(dockerBackend, "config.json")
	credentials := []string{token, transient, other, cnb, defaultDocker, dockerConfig, dockerBackendConfig}
	for _, path := range credentials {
		backupTestWrite(t, path, "fixture credential", 0600)
	}
	backupTestWrite(t, backupBackendEnvPath(root), fmt.Sprintf("OCI_TOKEN_FILE=%s\nCUSTOM_CA_FILE=%s\nDOCKER_CONFIG=docker-backend\n", token, other), 0600)
	ordinary := "visible"
	backupTestWrite(t, filepath.Join(skills, ordinary), "fixture content", 0600)
	cfg.IncludeCredentials = true
	cfg.ExtraProjectDirs = []string{filepath.Dir(cnb), filepath.Dir(defaultDocker), docker, dockerBackend}
	ctx := context.WithValue(context.Background(), backupStageTokenFileKey{}, transient)
	var manifest backupManifest
	cleanup, err := stageBackup(ctx, root, cfg, backupRunOptions{}, &manifest)
	defer cleanup()
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.SkippedProjects) != 4 {
		t.Fatalf("credential directories were selected for backup: %+v", manifest)
	}
	staged := filepath.Join(backupStageHarborDir(root), "shared", "skills")
	if got := string(backupTestRead(t, filepath.Join(staged, ordinary))); got != "fixture content" {
		t.Fatalf("ordinary staged file = %q", got)
	}
	for _, path := range []string{token, transient, other} {
		if _, err := os.Stat(filepath.Join(staged, filepath.Base(path))); !os.IsNotExist(err) {
			t.Errorf("protected credential was staged: %s (%v)", path, err)
		}
	}

	source := filepath.Join(dir, "source")
	restoreManifest := backupFixtureManifest(source)
	project := filepath.Join(dir, "project-from-snapshot")
	restoreManifest.Projects = []backupProjectManifest{{ID: "fixture", OriginalPath: project, FileCount: 1}}
	backupFixtureHooks(t, restoreManifest, nil)
	// A prepared test workspace is not a fresh target. Use its own manifest
	// and identity for rollback planning.
	restoreManifest.SourceBridgeHome, restoreManifest.StageHarborPath = root, backupStageHarborDir(root)
	restoreManifest.SourceWorkspaceID = backupTestWorkspace
	restoreReadManifestHook = func(context.Context, string, backupListOptions) (backupManifest, string, error) {
		return restoreManifest, restoreFixtureSnapshot, nil
	}
	opts := restoreOptions{Repository: backupPluginTestRepo, OCITokenFile: transient, DryRun: true}
	for _, path := range credentials {
		opts.MapDirs = map[string]string{project: filepath.Dir(path)}
		if _, err := (harborService{}).RestoreWorkspace(ctx, opts); err == nil || !strings.Contains(err.Error(), "overlaps") {
			t.Errorf("restore accepted a destination containing %s: %v", path, err)
		}
	}
	opts.MapDirs = nil
	internal := filepath.Join(root, "profiles", "fixture-token")
	backupTestWrite(t, internal, "fixture", 0600)
	opts.OCITokenFile = internal
	if _, err := (harborService{}).RestoreWorkspace(ctx, opts); err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Fatalf("restore accepted replacement of state containing the token: %v", err)
	}
}

func TestRestorePluginTokenPersistence(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		rollback  bool
		unrelated bool
		save      bool
	}{
		{name: "fresh without save"},
		{name: "fresh with save", save: true},
		{name: "rollback with save", rollback: true, save: true},
		{name: "unrelated rollback", rollback: true, unrelated: true, save: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir, root, _ := backupRestoreFixture(t)
			token := filepath.Join(dir, "restore-token")
			backupTestWrite(t, token, "fixture", 0600)
			backend := backupBackendEnvPath(root)
			const previous = "# retain existing settings\nOCI_TOKEN_FILE=/original/token\nEXISTING=keep\n"
			m := backupFixtureManifest(filepath.Join(dir, "source"))
			repo := backupPluginTestRepo
			if scenario.rollback {
				if err := ensureHome(root); err != nil {
					t.Fatal(err)
				}
				m = backupFixtureManifest(root)
				cfg := defaultBackupConfig()
				cfg.Repository = backupPluginTestRepo
				backupFixtureJSON(t, filepath.Join(root, "profiles.json"), profileRegistry{
					Version: 1, WorkspaceID: restoreFixtureWorkspace, Profiles: []profile{},
				})
				if err := writeBackupConfig(root, cfg); err != nil {
					t.Fatal(err)
				}
				backupTestWrite(t, backend, previous, 0600)
				if scenario.unrelated {
					repo += ":other"
				}
			}
			backupFixtureHooks(t, m, func(_, payload string) {
				backupFixtureStage(t, payload, repo, nil, nil)
			})
			checkOpts := func(opts backupListOptions) {
				t.Helper()
				if opts.Repository != repo || opts.OCITokenFile != token {
					t.Fatalf("restore reader options: %+v", opts)
				}
			}
			read, extract := restoreReadManifestHook, restoreExtractSnapshotHook
			restoreReadManifestHook = func(ctx context.Context, snapshot string, opts backupListOptions) (backupManifest, string, error) {
				checkOpts(opts)
				return read(ctx, snapshot, opts)
			}
			restoreExtractSnapshotHook = func(ctx context.Context, snapshot, dest string, opts backupListOptions) (backupManifest, string, error) {
				checkOpts(opts)
				return extract(ctx, snapshot, dest, opts)
			}
			args := []string{"--repo", repo, "--oci-token-file", token, "--harbor-only", "--skip-pre-snapshot", "--json"}
			if scenario.save {
				args = append(args, "--save-oci-token-file")
			}
			var out bytes.Buffer
			assertPrevious := func() {
				t.Helper()
				if scenario.rollback {
					if got := string(backupTestRead(t, backend)); got != previous {
						t.Fatal("existing backend.env changed")
					}
				} else if _, err := os.Stat(backend); !os.IsNotExist(err) {
					t.Fatalf("restore wrote backend.env: %v", err)
				}
			}
			if err := runRestoreCommand(append(slices.Clone(args), "--dry-run"), nil, &out); err != nil {
				t.Fatal(err)
			}
			assertPrevious()
			if err := runRestoreCommand(args, nil, &out); err == nil || !strings.Contains(err.Error(), "confirmation") {
				t.Fatalf("restore without confirmation: %v", err)
			}
			assertPrevious()
			if err := runRestoreCommand(append(args, "--yes"), nil, &out); err != nil {
				t.Fatal(err)
			}
			if !scenario.save || scenario.unrelated {
				assertPrevious()
				return
			}
			values, _, err := readBackupBackendEnv(root, "")
			info, infoErr := os.Stat(backend)
			if err != nil || infoErr != nil || info.Mode().Perm() != 0600 || values["OCI_TOKEN_FILE"] != token ||
				scenario.rollback && values["EXISTING"] != "keep" {
				t.Fatalf("saved restore token: %v, %v, %v", values, err, infoErr)
			}
		})
	}
}
