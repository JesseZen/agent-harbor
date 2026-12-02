package ociplugin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	tokenFileLimit  = 16 << 10
	authConfigLimit = 1 << 20
	helperTimeout   = 5 * time.Second
)

type credential struct {
	user   string
	secret string
}

func (c credential) valid() bool {
	return c.user != "" && c.secret != "" && !strings.Contains(c.user, ":") &&
		!strings.ContainsFunc(c.user+c.secret, unicode.IsControl)
}

func resolveCredentials(ctx context.Context, t target) (credential, error) {
	username := os.Getenv("OCI_USERNAME")
	if username == "" {
		username = "token"
		if t.isCNB() {
			username = "cnb"
		}
	}
	if path := os.Getenv("OCI_TOKEN_FILE"); path != "" {
		secret, err := readTokenFile(path)
		if err != nil {
			return credential{}, err
		}
		return explicitCredential(username, secret)
	}
	for _, key := range []string{"OCI_TOKEN", "OCI_PASSWORD"} {
		if secret := os.Getenv(key); secret != "" {
			return explicitCredential(username, secret)
		}
	}
	if t.isCNB() {
		if secret := os.Getenv("CNB_TOKEN"); secret != "" {
			if user := os.Getenv("CNB_TOKEN_USER_NAME"); user != "" && os.Getenv("OCI_USERNAME") == "" {
				username = user
			}
			return explicitCredential(username, secret)
		}
	}
	if git, err := exec.LookPath("git"); err == nil {
		for _, host := range credentialHosts(t) {
			if c := gitCredential(ctx, git, t.origin.Scheme, host); c.valid() {
				return c, nil
			}
		}
	}
	home, _ := os.UserHomeDir()
	docker := os.Getenv("DOCKER_CONFIG")
	if docker == "" && home != "" {
		docker = filepath.Join(home, ".docker")
	}
	if docker != "" {
		config := readAuthConfig(filepath.Join(docker, "config.json"))
		if c := config.Auths[t.origin.Host].credential(); c.valid() {
			return c, nil
		}
	}
	if home != "" && t.isCNB() {
		path := filepath.Join(home, ".cnb", "token")
		entry := readAuthConfig(path).Auths["cnb.cool"]
		if expires, ok := entry.expiry(); ok && time.Until(expires) <= 5*time.Minute {
			if cnb, err := exec.LookPath("cnb"); err == nil {
				refreshCtx, cancel := context.WithTimeout(ctx, helperTimeout)
				_ = exec.CommandContext(refreshCtx, cnb, "status", "--host", "cnb.cool").Run()
				cancel()
				entry = readAuthConfig(path).Auths["cnb.cool"]
			}
		}
		if c := entry.cnbCredential(); c.valid() {
			return c, nil
		}
	}
	return credential{}, nil
}

func explicitCredential(user, secret string) (credential, error) {
	c := credential{user, secret}
	if !c.valid() {
		return credential{}, errors.New("invalid OCI environment credential")
	}
	return c, nil
}

func readTokenFile(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		!utf8.ValidString(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", errors.New("OCI_TOKEN_FILE must be a clean absolute path")
	}
	if canonical, err := filepath.EvalSymlinks(path); err != nil || canonical != path {
		return "", errors.New("OCI_TOKEN_FILE must be a canonical path to a private regular file")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", errors.New("cannot open OCI_TOKEN_FILE")
	}
	f := os.NewFile(uintptr(fd), "OCI_TOKEN_FILE")
	defer f.Close()
	info, err := f.Stat()
	if err != nil || (info.Mode() != 0600 && info.Mode() != 0400) || info.Size() > tokenFileLimit {
		return "", errors.New("OCI_TOKEN_FILE must be a regular file of at most 16 KiB (mode 0600 or 0400)")
	}
	b, err := readLimited(f, tokenFileLimit)
	if err != nil {
		return "", errors.New("cannot read OCI_TOKEN_FILE")
	}
	return strings.TrimSpace(string(b)), nil
}

func credentialHosts(t target) []string {
	hosts := []string{t.origin.Host}
	host := t.origin.Hostname()
	if net.ParseIP(host) != nil {
		return hosts
	}
	_, parent, _ := strings.Cut(host, ".")
	if t.isCNB() && host != "cnb.cool" {
		parent = "cnb.cool"
	}
	if strings.Contains(parent, ".") {
		hosts = append(hosts, parent)
	}
	return hosts
}

func gitCredential(ctx context.Context, path, scheme, host string) credential {
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-c", "core.askPass=", "credential", "fill")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=")
	cmd.Stdin = strings.NewReader("protocol=" + scheme + "\nhost=" + host + "\n\n")
	cmd.WaitDelay = time.Second
	b, err := cmd.Output()
	if err != nil || len(b) > authConfigLimit {
		return credential{}
	}
	var c credential
	for line := range strings.SplitSeq(string(b), "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "username":
			c.user = value
		case "password":
			c.secret = value
		case "protocol":
			if value != scheme {
				return credential{}
			}
		case "host":
			if !strings.EqualFold(value, host) {
				return credential{}
			}
		}
	}
	return c
}

type authEntry struct {
	Auth        string          `json:"auth"`
	Username    string          `json:"username"`
	Password    string          `json:"password"`
	Token       string          `json:"token"`
	AccessToken string          `json:"access_token"`
	ExpiresAt   json.RawMessage `json:"expires_at"`
}

type authConfig struct {
	Auths map[string]authEntry `json:"auths"`
}

func readAuthConfig(path string) authConfig {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return authConfig{}
	}
	f := os.NewFile(uintptr(fd), "credential configuration")
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return authConfig{}
	}
	b, err := readLimited(f, authConfigLimit)
	var config authConfig
	if err != nil || json.Unmarshal(b, &config) != nil {
		return authConfig{}
	}
	return config
}

func (e authEntry) credential() credential {
	if decoded, err := base64.StdEncoding.DecodeString(e.Auth); err == nil {
		if user, secret, ok := strings.Cut(string(decoded), ":"); ok {
			return credential{user, secret}
		}
	}
	return credential{e.Username, e.Password}
}

func (e authEntry) cnbCredential() credential {
	if c := e.credential(); c.valid() {
		return c
	}
	user := e.Username
	if user == "" {
		user = "cnb"
	}
	secret := e.Token
	if secret == "" {
		secret = e.AccessToken
	}
	if secret == "" {
		secret = e.Password
	}
	return credential{user, secret}
}

func (e authEntry) expiry() (time.Time, bool) {
	value := strings.Trim(string(e.ExpiresAt), "\"")
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, true
	}
	if unix, err := strconv.ParseInt(value, 10, 64); err == nil {
		return time.Unix(unix, 0), true
	}
	return time.Time{}, false
}

func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, errors.New("could not read response within size limit")
	}
	return data, nil
}
