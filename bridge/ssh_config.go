package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type sshConfigHost struct {
	Alias                 string `json:"alias"`
	HostName              string `json:"hostname,omitempty"`
	User                  string `json:"user,omitempty"`
	Port                  string `json:"port,omitempty"`
	IdentityFile          string `json:"identity_file,omitempty"`
	ProxyJump             string `json:"proxy_jump,omitempty"`
	StrictHostKeyChecking string `json:"strict_host_key_checking,omitempty"`
	UserKnownHostsFile    string `json:"user_known_hosts_file,omitempty"`
	SourceFile            string `json:"source_file,omitempty"`
}

type sshHostKeyConfig struct {
	HostName              string
	HostKeyAlias          string
	Port                  string
	BatchMode             string
	ControlMaster         string
	ControlPath           string
	StrictHostKeyChecking string
	UserKnownHostsFile    string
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
			if h.StrictHostKeyChecking == "" {
				h.StrictHostKeyChecking = r.values["stricthostkeychecking"]
			}
			if h.UserKnownHostsFile == "" {
				h.UserKnownHostsFile = r.values["userknownhostsfile"]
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

func sshStrictHostKeyDisabled(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "no", "false", "off":
		return true
	default:
		return false
	}
}

func sshOptionTruthy(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "yes", "true", "on":
		return true
	default:
		return false
	}
}

func sshKnownHostsFirstDisabled(val string) bool {
	tokens := splitSSHArgs(val)
	if len(tokens) == 0 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(tokens[0])) {
	case "/dev/null", "none":
		return true
	default:
		return false
	}
}

func sshKnownHostsDisabled(val string) bool {
	tokens := splitSSHArgs(val)
	if len(tokens) == 0 {
		return false
	}
	for _, tok := range tokens {
		switch strings.ToLower(strings.TrimSpace(tok)) {
		case "/dev/null", "none":
		default:
			return false
		}
	}
	return true
}

func sshHostKeyChangedError(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "remote host identification has changed") ||
		(strings.Contains(lower, "host key for ") && strings.Contains(lower, "has changed")) ||
		(strings.Contains(lower, "offending ") && strings.Contains(lower, " key in "))
}

func isSSHHostKeyError(msg string) bool {
	if sshHostKeyChangedError(msg) {
		return true
	}
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "host key verification failed") ||
		(strings.Contains(lower, "host key is known") && strings.Contains(lower, "strict checking"))
}

// Extract the host-key failure lines from full SSH output so verbose debug
// logs (for example LogLevel DEBUG) cannot crowd out the failure before the
// 400-byte diagnostic cap.
func sshHostKeyErrorSummary(stderrStr, stdoutStr string) string {
	var picked []string
	for _, raw := range []string{stderrStr, stdoutStr} {
		for _, line := range cleanRemoteLogLines(raw) {
			lower := strings.ToLower(line)
			if strings.HasPrefix(lower, "debug") && strings.Contains(lower, ":") {
				continue
			}
			if isSSHHostKeyError(line) ||
				strings.Contains(lower, "add correct host key") ||
				strings.Contains(lower, "requested strict checking") {
				picked = append(picked, line)
			}
		}
		if len(picked) > 0 {
			break
		}
	}
	if len(picked) == 0 {
		if msg := firstDiagnosticLine(stderrStr); msg != "" {
			return msg
		}
		return firstDiagnosticLine(stdoutStr)
	}
	out := strings.Join(picked, " | ")
	if len(out) > 400 {
		out = out[:400] + "…"
	}
	return out
}

func parseSSHConfigResolveOutput(out string) sshHostKeyConfig {
	var cfg sshHostKeyConfig
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		key, val, ok := strings.Cut(strings.TrimSpace(scanner.Text()), " ")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch key {
		case "hostname":
			if cfg.HostName == "" {
				cfg.HostName = val
			}
		case "hostkeyalias":
			if cfg.HostKeyAlias == "" && !strings.EqualFold(val, "none") {
				cfg.HostKeyAlias = val
			}
		case "port":
			if cfg.Port == "" {
				cfg.Port = val
			}
		case "batchmode":
			if cfg.BatchMode == "" {
				cfg.BatchMode = val
			}
		case "controlmaster":
			if cfg.ControlMaster == "" {
				cfg.ControlMaster = val
			}
		case "controlpath":
			if cfg.ControlPath == "" {
				cfg.ControlPath = val
			}
		case "stricthostkeychecking":
			if cfg.StrictHostKeyChecking == "" {
				cfg.StrictHostKeyChecking = val
			}
		case "userknownhostsfile":
			if cfg.UserKnownHostsFile == "" {
				cfg.UserKnownHostsFile = val
			}
		}
	}
	return cfg
}

type cappedBytesBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *cappedBytesBuffer) Write(p []byte) (int, error) {
	remain := c.max - c.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			_, _ = c.buf.Write(p[:remain])
		} else {
			_, _ = c.buf.Write(p)
		}
	}
	return len(p), nil
}

// Inspect only non-secret host-key directives from `ssh -G` when diagnosing a
// host-key verification failure. Uses process-group kill and WaitDelay so a
// lingering Match exec helper cannot hold pipes open past the timeout.
func resolveSSHHostKeyConfig(ctx context.Context, target string) sshHostKeyConfig {
	target = strings.TrimSpace(target)
	if target == "" || strings.HasPrefix(target, "-") || strings.ContainsAny(target, "\x00\r\n") {
		return sshHostKeyConfig{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(rctx, "ssh", "-G", "--", target)
	var out cappedBytesBuffer
	out.max = 256 << 10
	cmd.Stdout = &out
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return sshHostKeyConfig{}
	}
	return parseSSHConfigResolveOutput(out.buf.String())
}

func sshShellArg(value string) string {
	if value == "" || strings.HasPrefix(value, "-") {
		return shellQuote(value)
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.IndexByte("@%_+:,./-", c) >= 0
		if !ok {
			return shellQuote(value)
		}
	}
	return value
}

func sshInteractiveTrustCommand(target string, cfg sshHostKeyConfig) string {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return "ssh <target>"
	}
	var opts []string
	if cp := strings.TrimSpace(cfg.ControlPath); cp != "" && !strings.EqualFold(cp, "none") {
		opts = append(opts, "-o ControlMaster=no -o ControlPath=none")
	} else if cm := strings.ToLower(strings.TrimSpace(cfg.ControlMaster)); cm != "" && cm != "no" && cm != "false" {
		opts = append(opts, "-o ControlMaster=no -o ControlPath=none")
	}
	strictMode := strings.ToLower(strings.TrimSpace(cfg.StrictHostKeyChecking))
	if sshOptionTruthy(cfg.BatchMode) || sshOptionTruthy(strictMode) || strictMode == "accept-new" {
		opts = append(opts, "-o BatchMode=no -o StrictHostKeyChecking=ask")
	}
	if len(opts) == 0 {
		return fmt.Sprintf("ssh %s", sshShellArg(trimmed))
	}
	return fmt.Sprintf("ssh %s %s", strings.Join(opts, " "), sshShellArg(trimmed))
}

func sshOffendingKnownHostsFile(errMsg string) string {
	for _, line := range strings.Split(strings.ReplaceAll(errMsg, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(cleanUI(line))
		lower := strings.ToLower(trimmed)
		idx := strings.Index(lower, " key in ")
		if idx < 0 || !strings.Contains(lower[:idx], "offending ") {
			continue
		}
		rest := strings.TrimSpace(trimmed[idx+len(" key in "):])
		if colon := strings.LastIndex(rest, ":"); colon > 0 {
			if _, err := strconv.Atoi(strings.TrimSpace(rest[colon+1:])); err == nil {
				return strings.TrimSpace(rest[:colon])
			}
		}
	}
	return ""
}

func isDefaultPrimaryKnownHostsPath(p string) bool {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "~/.ssh/known_hosts" {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return clean == filepath.Join(home, ".ssh", "known_hosts")
	}
	return false
}

func sshKeygenRemoveAction(target, errMsg string, cfg sshHostKeyConfig) string {
	entry := ""
	if alias := strings.TrimSpace(cfg.HostKeyAlias); alias != "" && !strings.EqualFold(alias, "none") {
		entry = sshShellArg(alias)
	} else {
		host := strings.TrimSpace(cfg.HostName)
		port := strings.TrimSpace(cfg.Port)
		if parsed, err := parseSSHTargetInput(target, ""); err == nil {
			if host == "" {
				host = parsed.Host
			}
			if port == "" {
				port = parsed.Port
			}
		}
		if host == "" {
			host = strings.TrimSpace(target)
		}
		host = strings.TrimPrefix(host, "[")
		host = strings.TrimSuffix(host, "]")
		if host != "" {
			if port != "" && port != "22" {
				entry = sshShellArg(fmt.Sprintf("[%s]:%s", host, port))
			} else {
				entry = sshShellArg(host)
			}
		}
	}
	if entry == "" {
		return "remove the stale entry from your known_hosts file"
	}
	if offending := sshOffendingKnownHostsFile(errMsg); offending != "" {
		if isDefaultPrimaryKnownHostsPath(offending) {
			return fmt.Sprintf("remove the stale entry with `ssh-keygen -R %s`", entry)
		}
		return fmt.Sprintf("remove the stale entry with `ssh-keygen -f %s -R %s`", sshShellArg(offending), entry)
	}
	raw := strings.TrimSpace(cfg.UserKnownHostsFile)
	if raw == "" {
		return fmt.Sprintf("remove the stale entry with `ssh-keygen -R %s`", entry)
	}
	if sshKnownHostsDisabled(raw) {
		return fmt.Sprintf("remove the stale %s entry from your known_hosts file", entry)
	}
	// OpenSSH `ssh -G` prints UserKnownHostsFile entries unquoted, so only use
	// default `ssh-keygen -R` when the resolved file is strictly ~/.ssh/known_hosts.
	if isDefaultPrimaryKnownHostsPath(raw) {
		return fmt.Sprintf("remove the stale entry with `ssh-keygen -R %s`", entry)
	}
	tokens := splitSSHArgs(raw)
	if len(tokens) == 1 {
		return fmt.Sprintf("remove the stale entry with `ssh-keygen -f %s -R %s`", sshShellArg(tokens[0]), entry)
	}
	if len(tokens) == 2 && isDefaultPrimaryKnownHostsPath(tokens[0]) && strings.HasSuffix(filepath.Clean(tokens[1]), string(filepath.Separator)+"known_hosts2") {
		return fmt.Sprintf("remove the stale entry with `ssh-keygen -R %s` (or check %s)", entry, cleanUI(tokens[1]))
	}
	return fmt.Sprintf("remove the stale %s entry from your configured known_hosts file (%s)", entry, cleanUI(raw))
}

func sshHostKeyRecoveryHint(target, errMsg string, cfg sshHostKeyConfig) string {
	trimmed := strings.TrimSpace(target)
	displayTarget := cleanUI(trimmed)
	if displayTarget == "" {
		displayTarget = "this host"
	}
	trustCmd := sshInteractiveTrustCommand(trimmed, cfg)
	if sshHostKeyChangedError(errMsg) {
		return fmt.Sprintf("Host key changed for %s. Verify fingerprint, %s, then run `%s`.", displayTarget, sshKeygenRemoveAction(trimmed, errMsg, cfg), trustCmd)
	}
	knownHostsOff := sshKnownHostsDisabled(cfg.UserKnownHostsFile) || sshKnownHostsFirstDisabled(cfg.UserKnownHostsFile)
	strictOff := sshStrictHostKeyDisabled(cfg.StrictHostKeyChecking)
	switch {
	case knownHostsOff && strictOff:
		return fmt.Sprintf("Remove UserKnownHostsFile %s and StrictHostKeyChecking no for %s in ~/.ssh/config, then run `%s` once to save its host key.", cleanUI(cfg.UserKnownHostsFile), displayTarget, trustCmd)
	case knownHostsOff:
		return fmt.Sprintf("Remove UserKnownHostsFile %s for %s in ~/.ssh/config, then run `%s` once to save its host key.", cleanUI(cfg.UserKnownHostsFile), displayTarget, trustCmd)
	case strictOff:
		return fmt.Sprintf("Herdr overrides StrictHostKeyChecking no. Remove it (or use accept-new) for %s in ~/.ssh/config and run `%s` once to save its host key.", displayTarget, trustCmd)
	default:
		return fmt.Sprintf("Host key for %s is not in known_hosts. Run `%s` once to verify and save it (remove UserKnownHostsFile /dev/null if set).", displayTarget, trustCmd)
	}
}
