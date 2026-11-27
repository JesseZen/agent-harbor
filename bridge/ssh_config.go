package main

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type sshConfigHost struct {
	Alias        string `json:"alias"`
	HostName     string `json:"hostname,omitempty"`
	User         string `json:"user,omitempty"`
	Port         string `json:"port,omitempty"`
	IdentityFile string `json:"identity_file,omitempty"`
	ProxyJump    string `json:"proxy_jump,omitempty"`
	SourceFile   string `json:"source_file,omitempty"`
}

type parsedSSHTarget struct {
	Target      string `json:"target"`
	Host        string `json:"host"`
	User        string `json:"user,omitempty"`
	Port        string `json:"port,omitempty"`
	DefaultName string `json:"default_name"`
}

type sshConfigRule struct {
	patterns []string
	values   map[string]string
	source   string
}

const (
	sshConfigMaxFileBytes = 512 << 10
	sshConfigMaxDepth     = 4
)

func loadSSHConfigHosts(home string) []sshConfigHost {
	if strings.TrimSpace(home) == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil || home == "" {
			return nil
		}
	}
	configPath := filepath.Join(home, ".ssh", "config")
	var rules []sshConfigRule
	visited := map[string]bool{}
	parseSSHConfigFile(configPath, filepath.Join(home, ".ssh"), 0, visited, &rules)

	order := []string{}
	seen := map[string]bool{}
	sourceOf := map[string]string{}
	for _, r := range rules {
		for _, pat := range r.patterns {
			if pat == "" || strings.HasPrefix(pat, "!") || strings.ContainsAny(pat, "*?") {
				continue
			}
			if !seen[pat] {
				seen[pat] = true
				order = append(order, pat)
				sourceOf[pat] = r.source
			}
		}
	}

	hosts := make([]sshConfigHost, 0, len(order))
	for _, alias := range order {
		h := sshConfigHost{Alias: alias, SourceFile: sourceOf[alias]}
		for _, r := range rules {
			if !sshHostPatternsMatch(r.patterns, alias) {
				continue
			}
			if h.HostName == "" {
				h.HostName = r.values["hostname"]
			}
			if h.User == "" {
				h.User = r.values["user"]
			}
			if h.Port == "" {
				h.Port = r.values["port"]
			}
			if h.IdentityFile == "" {
				h.IdentityFile = r.values["identityfile"]
			}
			if h.ProxyJump == "" {
				h.ProxyJump = r.values["proxyjump"]
			}
		}
		hosts = append(hosts, h)
	}
	return hosts
}

func parseSSHConfigFile(path, sshDir string, depth int, visited map[string]bool, rules *[]sshConfigRule) {
	if depth > sshConfigMaxDepth {
		return
	}
	clean := filepath.Clean(path)
	if visited[clean] {
		return
	}
	info, err := os.Stat(clean)
	if err != nil || !info.Mode().IsRegular() || info.Size() > sshConfigMaxFileBytes {
		return
	}
	visited[clean] = true

	data, err := os.ReadFile(clean)
	if err != nil {
		return
	}

	var current *sshConfigRule
	inMatch := false

	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := stripSSHComment(scanner.Text())
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := splitSSHDirective(line)
		if !ok {
			continue
		}
		lowerKey := strings.ToLower(key)
		switch lowerKey {
		case "match":
			inMatch = true
			current = nil
		case "host":
			inMatch = false
			patterns := splitSSHArgs(val)
			if len(patterns) == 0 {
				current = nil
				continue
			}
			*rules = append(*rules, sshConfigRule{
				patterns: patterns,
				values:   map[string]string{},
				source:   clean,
			})
			current = &(*rules)[len(*rules)-1]
		case "include":
			if inMatch {
				continue
			}
			for _, pattern := range splitSSHArgs(val) {
				expanded := expandSSHIncludePattern(pattern, sshDir)
				matches, globErr := filepath.Glob(expanded)
				if globErr != nil {
					continue
				}
				slices.Sort(matches)
				for _, match := range matches {
					parseSSHConfigFile(match, sshDir, depth+1, visited, rules)
				}
			}
		default:
			if inMatch {
				continue
			}
			if current == nil {
				*rules = append(*rules, sshConfigRule{
					patterns: []string{"*"},
					values:   map[string]string{},
					source:   clean,
				})
				current = &(*rules)[len(*rules)-1]
			}
			// OpenSSH uses first-obtained value for each option.
			if _, exists := current.values[lowerKey]; !exists {
				current.values[lowerKey] = unquoteSSHValue(val)
			}
		}
	}
}

func expandSSHIncludePattern(pattern, sshDir string) string {
	pattern = unquoteSSHValue(pattern)
	if strings.HasPrefix(pattern, "~/") {
		return filepath.Join(filepath.Dir(sshDir), pattern[2:])
	}
	if filepath.IsAbs(pattern) {
		return pattern
	}
	return filepath.Join(sshDir, pattern)
}

func stripSSHComment(line string) string {
	inQuotes := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuotes = !inQuotes
		case '#':
			if !inQuotes {
				return line[:i]
			}
		}
	}
	return line
}

func splitSSHDirective(line string) (string, string, bool) {
	i := 0
	for i < len(line) && line[i] != ' ' && line[i] != '\t' && line[i] != '=' {
		i++
	}
	if i == 0 {
		return "", "", false
	}
	key := line[:i]
	rest := strings.TrimSpace(line[i:])
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimSpace(rest[1:])
	}
	if rest == "" {
		return "", "", false
	}
	return key, rest, true
}

func splitSSHArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inQuotes := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '"':
			inQuotes = !inQuotes
		case (ch == ' ' || ch == '\t') && !inQuotes:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func unquoteSSHValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

func sshHostPatternsMatch(patterns []string, alias string) bool {
	matched := false
	for _, pat := range patterns {
		if pat == "" {
			continue
		}
		negated := strings.HasPrefix(pat, "!")
		if negated {
			pat = pat[1:]
		}
		if sshWildcardMatch(pat, alias) {
			if negated {
				return false
			}
			matched = true
		}
	}
	return matched
}

func sshWildcardMatch(pattern, text string) bool {
	pi, ti := 0, 0
	starIdx, matchIdx := -1, 0
	for ti < len(text) {
		switch {
		case pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == text[ti]):
			pi++
			ti++
		case pi < len(pattern) && pattern[pi] == '*':
			starIdx = pi
			matchIdx = ti
			pi++
		case starIdx != -1:
			pi = starIdx + 1
			matchIdx++
			ti = matchIdx
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

func validateSSHPort(port string) (string, error) {
	port = strings.TrimSpace(port)
	if port == "" {
		return "", nil
	}
	if strings.ContainsAny(port, "\x00\r\n \t") {
		return "", errors.New("invalid SSH port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("SSH port must be between 1 and 65535 (got %q)", port)
	}
	return strconv.Itoa(n), nil
}

// Parse a user-entered SSH target or pasted "ssh ..." command into a safe,
// normalized OpenSSH target suitable for both `ssh` and `herdr machine add`.
func parseSSHTargetInput(raw, explicitPort string) (parsedSSHTarget, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return parsedSSHTarget{}, errors.New("SSH target is required")
	}
	if strings.ContainsAny(raw, "\x00\r\n") {
		return parsedSSHTarget{}, errors.New("invalid SSH target")
	}

	var cmdUser, cmdPort string
	targetToken := raw

	if strings.HasPrefix(raw, "ssh ") || strings.HasPrefix(raw, "ssh\t") {
		tokens := splitSSHArgs(raw)
		if len(tokens) < 2 {
			return parsedSSHTarget{}, errors.New("SSH command is missing a target host")
		}
		var positionals []string
		for i := 1; i < len(tokens); i++ {
			tok := tokens[i]
			switch {
			case tok == "--":
				positionals = append(positionals, tokens[i+1:]...)
				i = len(tokens)
			case tok == "-p":
				if i+1 >= len(tokens) {
					return parsedSSHTarget{}, errors.New("missing value after -p")
				}
				if cmdPort != "" {
					return parsedSSHTarget{}, errors.New("duplicate -p flag in SSH command")
				}
				cmdPort = tokens[i+1]
				i++
			case strings.HasPrefix(tok, "-p") && len(tok) > 2:
				if cmdPort != "" {
					return parsedSSHTarget{}, errors.New("duplicate -p flag in SSH command")
				}
				cmdPort = tok[2:]
			case tok == "-l":
				if i+1 >= len(tokens) {
					return parsedSSHTarget{}, errors.New("missing value after -l")
				}
				if cmdUser != "" {
					return parsedSSHTarget{}, errors.New("duplicate -l flag in SSH command")
				}
				cmdUser = tokens[i+1]
				i++
			case strings.HasPrefix(tok, "-l") && len(tok) > 2:
				if cmdUser != "" {
					return parsedSSHTarget{}, errors.New("duplicate -l flag in SSH command")
				}
				cmdUser = tok[2:]
			case tok == "-i" || tok == "-F" || tok == "-J" || tok == "-o" ||
				strings.HasPrefix(tok, "-i") || strings.HasPrefix(tok, "-F") || strings.HasPrefix(tok, "-J") || strings.HasPrefix(tok, "-o"):
				return parsedSSHTarget{}, fmt.Errorf("flag %q cannot be preserved in saved machines; define a Host alias in ~/.ssh/config instead", tok)
			case strings.HasPrefix(tok, "-") && len(tok) > 1 && isSimpleSSHFlagCluster(tok[1:]):
				continue
			case strings.HasPrefix(tok, "-"):
				return parsedSSHTarget{}, fmt.Errorf("unsupported ssh flag %q; enter user@host or an ~/.ssh/config alias", tok)
			default:
				positionals = append(positionals, tok)
			}
		}
		if len(positionals) != 1 {
			return parsedSSHTarget{}, errors.New("enter a single SSH target (for example workbox or dev@host)")
		}
		targetToken = positionals[0]
	}

	if strings.HasPrefix(targetToken, "-") || strings.ContainsAny(targetToken, "\x00\r\n \t") {
		return parsedSSHTarget{}, errors.New("invalid SSH target")
	}

	hadScheme := strings.HasPrefix(targetToken, "ssh://")
	authority := strings.TrimPrefix(targetToken, "ssh://")
	if authority == "" || strings.ContainsAny(authority, "/?#") {
		return parsedSSHTarget{}, errors.New("invalid SSH target")
	}

	user := ""
	hostPort := authority
	if u, rest, ok := strings.Cut(authority, "@"); ok {
		if u == "" || rest == "" {
			return parsedSSHTarget{}, errors.New("invalid SSH target")
		}
		if strings.Contains(u, ":") {
			return parsedSSHTarget{}, errors.New("SSH target must not include a password")
		}
		user = u
		hostPort = rest
	}
	if cmdUser != "" {
		if strings.Contains(cmdUser, ":") || strings.HasPrefix(cmdUser, "-") || strings.ContainsAny(cmdUser, "@ \t\r\n\x00") {
			return parsedSSHTarget{}, errors.New("invalid SSH user")
		}
		if user != "" && user != cmdUser {
			return parsedSSHTarget{}, errors.New("conflicting SSH users specified (-l and user@host)")
		}
		user = cmdUser
	}

	host, inlinePort, err := splitSSHHostPort(hostPort)
	if err != nil {
		return parsedSSHTarget{}, err
	}
	if host == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(host, "@ \t\r\n\x00") {
		return parsedSSHTarget{}, errors.New("invalid SSH host")
	}

	pInline, err := validateSSHPort(inlinePort)
	if err != nil {
		return parsedSSHTarget{}, err
	}
	pCmd, err := validateSSHPort(cmdPort)
	if err != nil {
		return parsedSSHTarget{}, err
	}
	pExplicit, err := validateSSHPort(explicitPort)
	if err != nil {
		return parsedSSHTarget{}, err
	}

	port := pInline
	if pCmd != "" {
		if port != "" && port != pCmd {
			return parsedSSHTarget{}, errors.New("conflicting SSH ports specified")
		}
		port = pCmd
	}
	if pExplicit != "" {
		if port != "" && port != pExplicit {
			return parsedSSHTarget{}, errors.New("conflicting SSH ports specified")
		}
		port = pExplicit
	}

	// OpenSSH treats bracketed IPv6 URIs inconsistently across platforms; require a config alias for IPv6+custom port.
	if strings.Contains(host, ":") && (port != "" || hadScheme) {
		return parsedSSHTarget{}, errors.New("IPv6 targets with a custom port or ssh:// scheme must use a Host alias in ~/.ssh/config")
	}

	normalized := formatNormalizedSSHTarget(user, host, port, hadScheme)
	return parsedSSHTarget{
		Target:      normalized,
		Host:        host,
		User:        user,
		Port:        port,
		DefaultName: defaultRemoteMachineName(host),
	}, nil
}

func isSimpleSSHFlagCluster(flags string) bool {
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case 'q', 'T', 'v':
		default:
			return false
		}
	}
	return true
}

func splitSSHHostPort(hostPort string) (string, string, error) {
	if strings.HasPrefix(hostPort, "[") {
		end := strings.Index(hostPort, "]")
		if end <= 1 {
			return "", "", errors.New("invalid bracketed SSH host")
		}
		host := hostPort[1:end]
		rest := hostPort[end+1:]
		if rest == "" {
			return host, "", nil
		}
		if !strings.HasPrefix(rest, ":") {
			return "", "", errors.New("invalid SSH host:port")
		}
		return host, rest[1:], nil
	}
	// Bare IPv6 address without brackets has >= 2 colons.
	if strings.Count(hostPort, ":") >= 2 {
		if ip := net.ParseIP(hostPort); ip != nil {
			return hostPort, "", nil
		}
		return "", "", errors.New("wrap IPv6 addresses in brackets when specifying a port")
	}
	if h, p, ok := strings.Cut(hostPort, ":"); ok {
		if h == "" || p == "" {
			return "", "", errors.New("invalid SSH host:port")
		}
		return h, p, nil
	}
	return hostPort, "", nil
}

func formatNormalizedSSHTarget(user, host, port string, hadScheme bool) string {
	if port != "" || hadScheme {
		out := "ssh://"
		if user != "" {
			out += user + "@"
		}
		out += host
		if port != "" {
			out += ":" + port
		}
		return out
	}
	if user != "" {
		return user + "@" + host
	}
	return host
}

func defaultRemoteMachineName(host string) string {
	name := strings.TrimSpace(host)
	name = strings.TrimPrefix(name, "[")
	name = strings.TrimSuffix(name, "]")
	name = strings.TrimLeft(name, "-")
	if name == "" {
		return "remote"
	}
	return name
}

func matchSSHConfigHost(target string, hosts []sshConfigHost) (sshConfigHost, bool) {
	parsed, err := parseSSHTargetInput(target, "")
	if err != nil {
		return sshConfigHost{}, false
	}
	for _, h := range hosts {
		if h.Alias == parsed.Host || h.Alias == target {
			return h, true
		}
	}
	return sshConfigHost{}, false
}
