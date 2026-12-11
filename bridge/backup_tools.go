package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

func backupTool(root, name string, required bool) backupToolStatus {
	tool := backupToolStatus{Name: name, Required: required}
	override := "AGENT_HARBOR_" + strings.ToUpper(name) + "_BIN"
	candidates := []string{filepath.Join(root, "cli-bin", name, name)}
	if exe, err := resolvedExecutable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), name))
	}
	candidates = append(candidates, name)
	if value := os.Getenv(override); value != "" {
		candidates = []string{value}
	}
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			path, err = filepath.Abs(path)
			if err == nil {
				tool.Available, tool.Path = true, path
				return tool
			}
		}
	}
	tool.Error = fmt.Sprintf("install %s or set %s to its executable", name, override)
	return tool
}

// The shared validator checks locator shape. Enforce the additional rules for
// locators that will be passed to a tool or displayed from persisted state.
func checkBackupRepository(repo string) error {
	if _, ok, err := parseBackupPluginRepository(repo); ok {
		return err
	}
	if err := validateBackupRepositoryURI(repo); err != nil {
		return err
	}
	if strings.TrimSpace(repo) != repo || strings.ContainsFunc(repo, unicode.IsControl) {
		return errors.New("backup repository must not contain surrounding whitespace or control characters")
	}
	if strings.HasPrefix(repo, "rclone:") && strings.ContainsFunc(repo, unicode.IsSpace) {
		return errors.New("rclone repository must not contain whitespace")
	}
	if isRemoteBackupRepository(repo) {
		_, address, _ := strings.Cut(repo, ":")
		if strings.ContainsAny(address, "?#") {
			return errors.New("backup repository must not contain URL query parameters or fragments")
		}
		if i := strings.Index(repo, "://"); i >= 0 {
			u, err := url.Parse(repo[strings.LastIndex(repo[:i], ":")+1:])
			if err != nil || u.User != nil {
				return errors.New("backup repository URL must be valid and have no userinfo")
			}
		}
	}
	return nil
}

var backupEnvKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func backupResticReserved(key string) bool {
	return strings.HasPrefix(key, "RESTIC_PASSWORD") || strings.HasPrefix(key, "RESTIC_REPOSITORY")
}

const backupBackendRepositoryPrefix = "# agent-harbor repository: "

func backupBackendEnvApplies(data []byte, repository string) bool {
	first, _, _ := bytes.Cut(data, []byte("\n"))
	bound, ok := strings.CutPrefix(string(first), backupBackendRepositoryPrefix)
	return repository == "" || !ok || bound == repository
}

// An empty repository reads the file for protected-path inventory.
func readBackupBackendEnv(root, repository string) (map[string]string, []string, error) {
	data, err := readBackupBackendEnvData(root)
	if err != nil {
		return nil, nil, err
	}
	if !backupBackendEnvApplies(data, repository) {
		data = nil
	}
	return parseBackupBackendEnv(data)
}

const backupBackendEnvLimit = 65536

func readBackupBackendEnvData(root string) ([]byte, error) {
	f, err := openPrivateRegularReadOnly(backupBackendEnvPath(root), backupBackendEnvLimit)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("backend.env must be a private regular file of at most 65536 bytes")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, backupBackendEnvLimit+1))
	if err != nil || len(data) > backupBackendEnvLimit {
		return nil, errors.New("could not read backend.env within 65536 bytes")
	}
	return data, nil
}

func parseBackupBackendEnv(data []byte) (map[string]string, []string, error) {
	values := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(nil, backupBackendEnvLimit+1)
	for line := 1; scanner.Scan(); line++ {
		raw := scanner.Text()
		if trimmed := strings.TrimSpace(raw); trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := strings.Cut(raw, "=")
		if !ok || !backupEnvKey.MatchString(key) || strings.ContainsAny(value, "\r\x00") {
			return nil, nil, fmt.Errorf("invalid backend.env assignment on line %d", line)
		}
		if backupResticReserved(key) || key == "RCLONE_CONFIG" {
			return nil, nil, fmt.Errorf("reserved backup environment variable on line %d of backend.env", line)
		}
		values[key] = value
	}
	if scanner.Err() != nil {
		return nil, nil, errors.New("could not read backend.env")
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return values, keys, nil
}

type backupBackendEnvChange struct {
	key, value   string
	unset        bool
	ociTokenFlag bool
}

type backupBackendEnvChanges []backupBackendEnvChange

func (changes backupBackendEnvChanges) prepare(root, repository string, reset bool) (values map[string]string, before, after []byte, err error) {
	before, err = readBackupBackendEnvData(root)
	if err != nil {
		return nil, nil, nil, err
	}
	if reset || !backupBackendEnvApplies(before, repository) {
		values = make(map[string]string)
	} else {
		values, _, err = parseBackupBackendEnv(before)
		if err != nil || len(changes) == 0 {
			return values, before, nil, err
		}
	}
	plugin, _, _ := parseBackupPluginRepository(repository)
	for _, change := range changes {
		if !backupEnvKey.MatchString(change.key) || backupResticReserved(change.key) ||
			change.key == "RCLONE_CONFIG" || strings.ContainsAny(change.value, "\r\n\x00") {
			return nil, nil, nil, errors.New("invalid or reserved backend environment assignment")
		}
		if change.unset {
			delete(values, change.key)
		} else {
			if change.ociTokenFlag && plugin != "oci" {
				return nil, nil, nil, errors.New("--oci-token-file requires an OCI repository")
			}
			if err := validateBackupBackendFile(change.key, change.value); err != nil {
				return nil, nil, nil, err
			}
			values[change.key] = change.value
		}
	}
	after, err = encodeBackupBackendEnv(repository, values)
	return values, before, after, err
}

func encodeBackupBackendEnv(repository string, values map[string]string) ([]byte, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var out strings.Builder
	// Bind the environment during atomic file replacement, independently of
	// whether a reader has observed the matching backup.json yet.
	fmt.Fprintln(&out, backupBackendRepositoryPrefix+repository)
	for _, key := range keys {
		fmt.Fprintf(&out, "%s=%s\n", key, values[key])
	}
	if out.Len() > backupBackendEnvLimit {
		return nil, errors.New("backend.env exceeds 65536 bytes")
	}
	return []byte(out.String()), nil
}

func validateBackupOCITokenFile(path string) error {
	return validateBackupBackendFile("OCI_TOKEN_FILE", path)
}

func validateBackupBackendFile(key, path string) error {
	if !strings.HasSuffix(key, "_FILE") {
		return nil
	}
	if !cleanRestorePath(path) || strings.ContainsAny(path, "\r\n") {
		return fmt.Errorf("%s requires a clean absolute path", key)
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		return fmt.Errorf("%s must point to a canonical private regular file (mode 0600 or 0400)", key)
	}
	f, err := openPrivateRegularReadOnly(path, 0)
	if err != nil {
		return fmt.Errorf("%s must point to a private regular file (mode 0600 or 0400)", key)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || (info.Mode() != 0600 && info.Mode() != 0400) {
		return fmt.Errorf("%s must point to a private regular file (mode 0600 or 0400)", key)
	}
	return nil
}

func backupBackendCredentialPaths(values map[string]string, home, tokenFile string) backupPaths {
	var paths backupPaths
	for key, value := range values {
		if strings.HasSuffix(key, "_FILE") && cleanRestorePath(value) {
			paths.add(value)
		}
	}
	paths.add(tokenFile)
	for _, dir := range []string{home, os.Getenv("HOME"), values["HOME"]} {
		if cleanRestorePath(dir) {
			paths.add(filepath.Join(dir, ".cnb", "token"))
			paths.add(filepath.Join(dir, ".docker", "config.json"))
		}
	}
	for _, dir := range []string{os.Getenv("DOCKER_CONFIG"), values["DOCKER_CONFIG"]} {
		if dir != "" {
			if absolute, err := filepath.Abs(dir); err == nil {
				paths.add(filepath.Join(absolute, "config.json"))
			}
		}
	}
	return paths
}

func backupPasswordPath(root, configured string) string {
	if configured != "" {
		return configured
	}
	managed := backupRepoKeyPath(root)
	if _, err := os.Lstat(managed); !os.IsNotExist(err) {
		return managed
	}
	for _, key := range []string{"AGENT_HARBOR_BACKUP_PASSWORD_FILE", "RESTIC_PASSWORD_FILE"} {
		if path := os.Getenv(key); path != "" {
			if absolute, err := filepath.Abs(path); err == nil {
				return absolute
			}
		}
	}
	return managed
}

type backupRestic struct {
	root, binary, repository, rclone string
	env                              []string
	password                         []byte
	plugin                           backupToolStatus
	pluginEnv                        []string
	s3Receipts                       *workspaceS3Receipts
	s3NeedsInit                      bool
}

func newBackupRestic(root string, cfg backupConfig, password []byte) (backupRestic, error) {
	return newBackupResticWithCallerEnv(root, cfg, password, nil)
}

func newBackupResticWithCallerEnv(root string, cfg backupConfig, password []byte, callerS3 map[string]string) (backupRestic, error) {
	values, _, err := readBackupBackendEnv(root, cfg.Repository)
	if err != nil {
		return backupRestic{}, err
	}
	return newBackupResticWithEnv(root, cfg, password, values, callerS3)
}

func newBackupResticWithBackendEnv(root string, cfg backupConfig, password []byte, values map[string]string) (backupRestic, error) {
	return newBackupResticWithEnv(root, cfg, password, values, nil)
}

func newBackupResticWithEnv(root string, cfg backupConfig, password []byte, values, callerS3 map[string]string) (backupRestic, error) {
	if err := checkBackupRepository(cfg.Repository); err != nil {
		return backupRestic{}, err
	}
	if err := checkBackupStorageLocations(root, cfg, password == nil); err != nil {
		return backupRestic{}, err
	}
	for key, path := range values {
		if err := validateBackupBackendFile(key, path); err != nil {
			return backupRestic{}, err
		}
	}
	restic := backupTool(root, "restic", true)
	if !restic.Available {
		return backupRestic{}, errors.New(restic.Error)
	}
	r := backupRestic{root: root, binary: restic.Path, repository: cfg.Repository}
	if name, ok, _ := parseBackupPluginRepository(cfg.Repository); ok {
		r.plugin = resolveBackupPlugin(root, name)
		if !r.plugin.Available {
			return backupRestic{}, errors.New(r.plugin.Error)
		}
		r.pluginEnv = backupPluginEnvironment(values)
		values = nil
	}
	if strings.HasPrefix(cfg.Repository, "rclone:") {
		rclone := backupTool(root, "rclone", true)
		if !rclone.Available {
			return backupRestic{}, errors.New(rclone.Error)
		}
		r.rclone = rclone.Path
	}
	// Rclone retains its ordinary default lookup when no config is selected.
	// An inherited explicit path is cleared along with restic's input settings.
	if cfg.RcloneConfig != "" {
		f, err := openPrivateRegularReadOnly(cfg.RcloneConfig, 0)
		if err != nil {
			return backupRestic{}, errors.New("rclone config must be a private regular file")
		}
		f.Close()
		if values == nil {
			values = make(map[string]string)
		}
		values["RCLONE_CONFIG"] = cfg.RcloneConfig
	}
	env := os.Environ()
	if callerS3 != nil {
		env = slices.DeleteFunc(env, func(assignment string) bool {
			key, _, _ := strings.Cut(assignment, "=")
			return slices.Contains(workspaceS3EnvironmentKeys[:], key)
		})
		for key, value := range callerS3 {
			env = append(env, key+"="+value)
		}
	}
	for _, assignment := range env {
		key, _, _ := strings.Cut(assignment, "=")
		if _, override := values[key]; !override && !backupResticReserved(key) && key != "RCLONE_CONFIG" {
			r.env = append(r.env, assignment)
		}
	}
	for key, value := range values {
		r.env = append(r.env, key+"="+value)
	}
	if target, scoped, err := parseWorkspaceS3(r.repository); err != nil {
		return backupRestic{}, err
	} else if scoped {
		r.s3NeedsInit = cfg.S3NeedsInit
		r.s3Receipts, err = openWorkspaceS3Receipts(target, r.env)
		if err != nil {
			return backupRestic{}, err
		}
	}
	if password == nil {
		var err error
		password, err = readValidatedPasswordBytes(backupPasswordPath(root, cfg.PasswordFile))
		if err != nil {
			return backupRestic{}, err
		}
	}
	password = bytes.TrimRight(password, "\r\n")
	if len(password) > 4096 || len(bytes.TrimSpace(password)) == 0 || bytes.ContainsAny(password, "\r\n\x00") {
		return backupRestic{}, errors.New("repository password must be a non-empty single line of at most 4096 bytes")
	}
	r.password = password
	return r, nil
}

type backupResticError struct {
	operation string
	code      int
}

func (e backupResticError) Error() string {
	switch e.code {
	case 3:
		if e.operation == "backup" {
			return "restic backup could not read all source files (exit 3)"
		}
	case 10:
		return "restic repository does not exist (exit 10)"
	case 11:
		return "restic repository is locked (exit 11)"
	case 12:
		return "restic rejected the repository password (exit 12)"
	}
	return fmt.Sprintf("restic %s failed (exit %d); check repository access and tool configuration", e.operation, e.code)
}

func backupChildCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(assignment string) bool {
		key, _, _ := strings.Cut(assignment, "=")
		return backupResticReserved(key)
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	cmd.WaitDelay = time.Second
	return cmd
}

func (r backupRestic) run(ctx context.Context, read func(io.Reader) error, operation string, args ...string) (runErr error) {
	argv := []string{"-r", r.repository}
	env := slices.Clone(r.env)
	if r.plugin.Available {
		process, restURL, err := startBackupPlugin(ctx, r.plugin, r.repository, r.pluginEnv)
		if err != nil {
			return err
		}
		defer func() {
			if err := process.stop(ctx); err != nil {
				// Initialization must not interpret a restic exit 10 as
				// an empty repository when the transport itself failed.
				runErr = err
			}
		}()
		repositoryFile, cleanup, err := stageBackupPluginRepository(restURL)
		if err != nil {
			return err
		}
		defer cleanup()
		env = append(env, "RESTIC_REPOSITORY_FILE="+repositoryFile)
		argv = nil
	}
	// Use a credential file per command. Repository readers also work against
	// an empty destination workspace, where backup/ may not exist yet.
	passwordFile, cleanup, err := stageEphemeralPasswordFile(os.TempDir(), r.password)
	if err != nil {
		return errors.New("could not stage a private repository password file")
	}
	defer cleanup()
	env = append(env, "RESTIC_PASSWORD_FILE="+passwordFile)
	if r.rclone != "" {
		program := r.rclone
		if strings.ContainsAny(program, " \t\n'\\\"") {
			program = "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(program) + "\""
		}
		// Restic parses -o as CSV before the rclone backend parses the
		// program as a shell-style argument list.
		var option strings.Builder
		encoder := csv.NewWriter(&option)
		if err := encoder.Write([]string{"rclone.program=" + program}); err != nil {
			return errors.New("could not encode the restic rclone program option")
		}
		encoder.Flush()
		if err := encoder.Error(); err != nil {
			return errors.New("could not encode the restic rclone program option")
		}
		argv = append(argv, "-o", strings.TrimSuffix(option.String(), "\n"))
	}
	argv = append(argv, operation)
	if isRemoteBackupRepository(r.repository) {
		switch operation {
		case "snapshots", "ls", "dump", "restore", "cat":
			argv = append(argv, "--no-lock")
		}
	}
	cmd := backupChildCommand(ctx, r.binary, append(argv, args...)...)
	cmd.Env = env
	// Child diagnostics can contain backend credentials. Only return the
	// operation, documented exit codes, and errors produced by our parsers.
	if read == nil {
		err = cmd.Run()
	} else {
		var stdout io.ReadCloser
		stdout, err = cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
			if err == nil {
				readErr := read(stdout)
				_, _ = io.Copy(io.Discard, stdout)
				err = cmd.Wait()
				if err == nil {
					return readErr
				}
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return backupResticError{operation, exit.ExitCode()}
	}
	if err != nil {
		return fmt.Errorf("could not execute restic %s", operation)
	}
	return nil
}

func (r backupRestic) readJSON(ctx context.Context, target any, operation string, args ...string) error {
	return r.run(ctx, func(out io.Reader) error {
		if err := json.NewDecoder(out).Decode(target); err != nil {
			return fmt.Errorf("invalid JSON from restic %s", operation)
		}
		return nil
	}, operation, args...)
}

// Verify through the opened directory, including the repository's config entry.
func backupRepositoryFilesystem(repo string, requireConfig bool) (string, error) {
	f, stat, _, err := openVerifiedDirectory(repo, false)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if requireConfig {
		var config unix.Stat_t
		if err := unix.Fstatat(int(f.Fd()), "config", &config, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return "", err
		}
		if config.Mode&unix.S_IFMT != unix.S_IFREG {
			return "", errors.New("repository config must be a regular file")
		}
	}
	return stableFilesystemIdentityFromFD(int(f.Fd()), stat)
}

func verifyBackupTarget(cfg backupConfig) error {
	if isRemoteBackupRepository(cfg.Repository) {
		return nil
	}
	id, err := backupRepositoryFilesystem(cfg.Repository, true)
	if err != nil || cfg.TargetFilesystemID != "" && id != cfg.TargetFilesystemID {
		return fmt.Errorf("%w; mount the backup disk or run 'ah backup init' to confirm the repository location", errBackupUnmounted)
	}
	return nil
}

// Only initialization may create a local repository. Check the nearest existing
// ancestor before letting either Harbor or restic create anything below it.
func prepareBackupRepositoryPath(path string) error {
	for parent := path; ; parent = filepath.Dir(parent) {
		f, _, _, err := openVerifiedDirectory(parent, false)
		if err == nil {
			f.Close()
			break
		}
		if !os.IsNotExist(err) || parent == "/" {
			return errors.New("local backup repository must be a directory with no symlink components")
		}
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return fmt.Errorf("create local repository directory: %w", err)
	}
	_, err := backupRepositoryFilesystem(path, false)
	return err
}
