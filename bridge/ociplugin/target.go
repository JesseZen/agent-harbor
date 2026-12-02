package ociplugin

import (
	"errors"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	repoComponent = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
	tagPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	hostLabel     = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
)

type target struct {
	origin   url.URL
	repo     string
	tag      string
	insecure bool
}

// ParseTarget validates an OCI repository locator and resolves its transport.
func ParseTarget(raw string) (target, error) {
	raw = strings.TrimPrefix(raw, "plugin:")
	invalid := errors.New("expected oci://host[:port]/namespace/repository[:tag]")
	if strings.ContainsAny(raw, "?#%") || strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return target{}, invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "oci" || u.User != nil || !validHost(u) {
		return target{}, invalid
	}
	repo := strings.TrimPrefix(u.Path, "/")
	tag := "latest"
	if i := strings.LastIndexByte(repo, ':'); i > strings.LastIndexByte(repo, '/') {
		repo, tag = repo[:i], repo[i+1:]
	}
	parts := strings.Split(repo, "/")
	if len(parts) < 2 || len(repo) > 255 || !tagPattern.MatchString(tag) {
		return target{}, invalid
	}
	for _, part := range parts {
		if !repoComponent.MatchString(part) {
			return target{}, invalid
		}
	}
	insecure := os.Getenv("OCI_INSECURE_HTTP") == "1"
	scheme := "https"
	if insecure || isLoopback(u.Hostname()) {
		scheme = "http"
	}
	return target{origin: url.URL{Scheme: scheme, Host: strings.ToLower(u.Host)}, repo: repo, tag: tag, insecure: insecure}, nil
}

func validHost(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return false
		}
	}
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		return strings.HasPrefix(u.Host, "[") && strings.Contains(host, ":") && net.ParseIP(host) != nil
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func (t target) isCNB() bool {
	host := t.origin.Hostname()
	return host == "cnb.cool" || strings.HasSuffix(host, ".cnb.cool")
}

func (t target) endpoint(path string) *url.URL {
	u := t.origin
	u.Path = "/v2/" + t.repo + "/" + path
	return &u
}

func (t target) allowURL(u, from *url.URL) bool {
	if u.User != nil || u.Opaque != "" || !validHost(u) {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && from.Scheme != "https" &&
		(t.insecure || isLoopback(strings.ToLower(u.Hostname()))))
}

func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}
