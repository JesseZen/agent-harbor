package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	backupPluginName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	backupOCITag     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	backupHostLabel  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
)

// ok identifies the plugin repository syntax, including malformed locators.
func parseBackupPluginRepository(repo string) (pluginName string, ok bool, err error) {
	if target, found := strings.CutPrefix(repo, "plugin:"); found {
		name, target, hasTarget := strings.Cut(target, "://")
		if !hasTarget || !backupPluginName.MatchString(name) || target == "" || invalidBackupPluginLocator(target) {
			return "", true, errors.New("expected plugin:<name>://<target> with a valid name and a credential-free target")
		}
		// A generic target can be scheme-specific. Check the authority of
		// the target and any URL it embeds without imposing OCI's grammar.
		for _, part := range strings.Split(target, "://") {
			authority, _, _ := strings.Cut(strings.TrimLeft(part, "/"), "/")
			if strings.ContainsRune(authority, '@') {
				return "", true, errors.New("plugin repository must not contain URL userinfo")
			}
		}
		return name, true, nil
	}
	if !strings.HasPrefix(repo, "oci:") {
		return "", false, nil
	}
	u, parseErr := url.Parse(repo)
	if parseErr != nil || invalidBackupPluginLocator(repo) || u.User != nil ||
		!validBackupOCIHost(u) {
		return "", true, errors.New("expected oci://<host>[:<port>]/<namespace>/<repository>[:<tag>] with no URL userinfo")
	}
	rawPath := strings.TrimPrefix(u.EscapedPath(), "/")
	tag := "latest"
	if colon := strings.LastIndexByte(rawPath, ':'); colon > strings.LastIndexByte(rawPath, '/') {
		rawPath, tag = rawPath[:colon], rawPath[colon+1:]
	}
	repository, _ := url.PathUnescape(rawPath)
	if !strings.ContainsRune(repository, '/') || repository != path.Clean(repository) ||
		strings.HasPrefix(repository, "/") || strings.HasPrefix(repository, "../") ||
		strings.ContainsAny(repository, `:\`) || invalidBackupPluginLocator(repository) ||
		strings.Count(rawPath, "/") != strings.Count(repository, "/") {
		return "", true, errors.New("OCI repository path must contain at least two clean path segments")
	}
	if !backupOCITag.MatchString(tag) {
		return "", true, errors.New("invalid OCI repository tag")
	}
	return "oci", true, nil
}

func invalidBackupPluginLocator(value string) bool {
	return !utf8.ValidString(value) || strings.ContainsAny(value, "?#") || strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
}

func validBackupOCIHost(u *url.URL) bool {
	host := u.Hostname()
	if host == "" || (u.Host != host && u.Host != "["+host+"]" && !validBackupPort(u.Port())) {
		return false
	}
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.Is6() && ip.Zone() == ""
	}
	if len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(strings.TrimSuffix(host, "."), ".") {
		if !backupHostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validBackupPort(port string) bool {
	value, err := strconv.ParseUint(port, 10, 16)
	return err == nil && value != 0
}

func resolveBackupPlugin(root, pluginName string) backupToolStatus {
	tool := backupToolStatus{Name: "plugin:" + pluginName, Required: true}
	if !backupPluginName.MatchString(pluginName) {
		tool.Error = "invalid backup plugin name"
		return tool
	}
	name := "ah-backup-" + pluginName
	override := "AGENT_HARBOR_BACKUP_PLUGIN_" + strings.ReplaceAll(strings.ToUpper(pluginName), "-", "_") + "_BIN"
	if path := backupPluginExecutable(os.Getenv(override)); path != "" {
		tool.Available, tool.Path = true, path
		return tool
	}
	dir := filepath.Join(root, "plugins")
	if parent, err := os.Lstat(dir); err == nil && parent.IsDir() {
		candidate := filepath.Join(dir, name)
		if file, err := os.Lstat(candidate); err == nil &&
			file.Mode().IsRegular() && file.Mode().Perm()&0022 == 0 {
			if path := backupPluginExecutable(candidate); path != "" {
				tool.Available, tool.Path = true, path
				return tool
			}
		}
	}
	exe, exeErr := resolvedExecutable()
	candidates := []string{name}
	if exeErr == nil {
		candidates = append([]string{filepath.Join(filepath.Dir(exe), name)}, candidates...)
	}
	for _, candidate := range candidates {
		if path := backupPluginExecutable(candidate); path != "" {
			tool.Available, tool.Path = true, path
			return tool
		}
	}
	if pluginName == "oci" && exeErr == nil {
		tool.Available, tool.Path, tool.args = true, exe, []string{"_backup-plugin-oci"}
		return tool
	}
	tool.Error = fmt.Sprintf("install %s or set %s to its executable", name, override)
	return tool
}

func backupPluginExecutable(candidate string) string {
	if candidate == "" {
		return ""
	}
	found, err := exec.LookPath(candidate)
	if err != nil {
		return ""
	}
	info, err := os.Stat(found)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return ""
	}
	absolute, _ := filepath.Abs(found)
	return absolute
}

func backupPluginReservedEnv(key string) bool {
	key = strings.ToUpper(key)
	return strings.HasPrefix(key, "RESTIC_") ||
		strings.HasPrefix(key, "AGENT_HARBOR_") && strings.Contains(key, "PASSWORD")
}

func backupPluginEnvironment(backend map[string]string) []string {
	values := make(map[string]string)
	for _, assignment := range os.Environ() {
		key, value, _ := strings.Cut(assignment, "=")
		switch key {
		case "PATH", "HOME", "USER", "LOGNAME", "TMPDIR", "TMP", "TEMP", "LANG", "LANGUAGE", "TZ",
			"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "DOCKER_CONFIG", "SSH_AUTH_SOCK",
			"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy",
			"OCI_INSECURE_HTTP":
			values[key] = value
		default:
			if strings.HasPrefix(key, "LC_") || strings.HasPrefix(key, "SSL_CERT_") || strings.HasPrefix(key, "GIT_") {
				values[key] = value
			}
		}
	}
	maps.Copy(values, backend)
	env := make([]string, 0, len(values))
	for key, value := range values {
		if !backupPluginReservedEnv(key) {
			env = append(env, key+"="+value)
		}
	}
	return env
}

type backupPluginProcess struct {
	name    string
	pid     int
	stdin   io.WriteCloser
	stdout  *os.File
	drained <-chan struct{}
	done    <-chan error
}

func startBackupPlugin(ctx context.Context, tool backupToolStatus, repository string, env []string) (*backupPluginProcess, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	args := append(append([]string(nil), tool.args...), "serve", "--target", repository)
	cmd := exec.Command(tool.Path, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", fmt.Errorf("could not open %s stdin", tool.Name)
	}
	stdout, writer, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, "", fmt.Errorf("could not open %s stdout", tool.Name)
	}
	cmd.Stdout = writer
	err = cmd.Start()
	writer.Close()
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, "", fmt.Errorf("could not start %s", tool.Name)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	hello := make(chan string, 1)
	drained := make(chan struct{})
	p := &backupPluginProcess{
		name: tool.Name, pid: cmd.Process.Pid, stdin: stdin, stdout: stdout, drained: drained, done: done,
	}
	go func() {
		defer close(drained)
		out := bufio.NewReaderSize(stdout, 16*1024)
		line, err := out.ReadSlice('\n')
		var rawURL string
		if err == nil {
			rawURL = backupPluginHandshake(line)
		}
		hello <- rawURL
		// A noisy child must still be able to exit on stdin EOF.
		_, _ = io.Copy(io.Discard, out)
	}()

	var failure error
	select {
	case restURL := <-hello:
		if err := ctx.Err(); err != nil {
			failure = fmt.Errorf("%s startup handshake: %w", tool.Name, err)
		} else if restURL != "" {
			return p, restURL, nil
		} else {
			failure = fmt.Errorf("%s sent an invalid startup handshake", tool.Name)
		}
	case <-ctx.Done():
		failure = fmt.Errorf("%s startup handshake: %w", tool.Name, ctx.Err())
	}
	// Give a child that rejected the target a brief chance to report its exit.
	cleanupCtx, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	return nil, "", errors.Join(failure, p.stop(cleanupCtx))
}

func backupPluginHandshake(line []byte) string {
	var hello struct {
		Version int    `json:"version"`
		RestURL string `json:"rest_url"`
	}
	if json.Unmarshal(line, &hello) != nil || hello.Version != 1 {
		return ""
	}
	u, err := url.Parse(hello.RestURL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" ||
		!validBackupPort(u.Port()) || u.Host != "127.0.0.1:"+u.Port() ||
		u.User == nil || u.User.Username() != "harbor" || u.EscapedPath() != "/" ||
		invalidBackupPluginLocator(hello.RestURL) {
		return ""
	}
	if password, _ := u.User.Password(); password == "" {
		return ""
	}
	return hello.RestURL
}

func (p *backupPluginProcess) stop(ctx context.Context) error {
	defer func() {
		p.stdout.Close()
		<-p.drained
	}()
	_ = p.stdin.Close()
	budget, cancel := context.WithTimeout(ctx, 10*time.Second)
	if ctx.Err() != nil {
		cancel()
		budget, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	}
	defer cancel()

	var err error
	select {
	case err = <-p.done:
	case <-budget.Done():
		// Prefer a completed exit over the deadline if both are ready.
		select {
		case err = <-p.done:
		default:
			_ = syscall.Kill(-p.pid, syscall.SIGTERM)
			time.Sleep(100 * time.Millisecond)
			_ = syscall.Kill(-p.pid, syscall.SIGKILL)
			<-p.done
			return fmt.Errorf("%s shutdown: %w", p.name, budget.Err())
		}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("%s failed (%s)", p.name, exit.ProcessState.String())
	}
	if err != nil {
		return fmt.Errorf("could not wait for %s", p.name)
	}
	return nil
}

func stageBackupPluginRepository(restURL string) (string, func(), error) {
	f, err := os.CreateTemp("", ".harbor-restic-repo-*")
	if err != nil {
		return "", nil, errors.New("could not stage a private restic repository file")
	}
	cleanup := func() { _ = os.Remove(f.Name()) }
	if err = f.Chmod(0600); err == nil {
		_, err = io.WriteString(f, "rest:"+restURL+"\n")
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		cleanup()
		return "", nil, errors.New("could not write a private restic repository file")
	}
	return f.Name(), cleanup, nil
}
