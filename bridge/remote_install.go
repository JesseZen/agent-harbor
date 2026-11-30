package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	defaultHarborChannelURL    = "https://raw.githubusercontent.com/JesseZen/agent-harbor/main/distribution/latest"
	defaultHarborDownloadBase  = "https://github.com/JesseZen/agent-harbor/releases/download"
	defaultHarborInstallScript = "https://raw.githubusercontent.com/JesseZen/agent-harbor/main/distribution/install.sh"
	remoteMaxDownloadBytes     = 512 << 20
	remoteMaxMetadataBytes     = 2 << 20
)

type remoteInstallMode string

const (
	remoteInstallNone        remoteInstallMode = "none"
	remoteInstallRemote      remoteInstallMode = "remote"
	remoteInstallCNMirror    remoteInstallMode = "cn-mirror"
	remoteInstallLocalUpload remoteInstallMode = "local"
	remoteInstallAuto        remoteInstallMode = "auto"
)

type remoteMachine struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	Target           string `json:"target"`
	Session          string `json:"session"`
	Enabled          bool   `json:"enabled"`
	Selected         bool   `json:"selected"`
	RemoteExecutable string `json:"remote_executable,omitempty"`
	Status           string `json:"status,omitempty"`
	Error            string `json:"error,omitempty"`
	Hint             string `json:"hint,omitempty"`
}

// Mirrors cliStatus JSON from CLI Client Manager (`agent-harbor cli status --json`).
type remoteCodexStatus struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Installed        bool   `json:"installed"`
	Source           string `json:"source"`
	Path             string `json:"path"`
	ResolvedPath     string `json:"resolved_path"`
	Version          string `json:"version"`
	Compatibility    string `json:"compatibility"`
	CanManageInstall bool   `json:"can_manage_install"`
	Warning          string `json:"warning,omitempty"`
	Error            string `json:"error,omitempty"`
}

type remoteCLIStatus = remoteCodexStatus

type remoteCLIInstallSpec struct {
	ID             string
	Name           string
	Binary         string
	Primary        bool
	CanOfficial    bool
	CanCNMirror    bool
	CanLocalUpload bool
}

func remoteWizardCLICatalog() []remoteCLIInstallSpec {
	return []remoteCLIInstallSpec{
		{ID: "codex", Name: "Codex", Binary: "codex", Primary: true, CanOfficial: true, CanCNMirror: true, CanLocalUpload: true},
		{ID: "claude", Name: "Claude Code", Binary: "claude", Primary: true, CanOfficial: true, CanCNMirror: true, CanLocalUpload: false},
		{ID: "agy", Name: "Antigravity", Binary: "agy", Primary: true, CanOfficial: false, CanCNMirror: false, CanLocalUpload: false},
		{ID: "gemini", Name: "Gemini CLI", Binary: "gemini", Primary: false, CanOfficial: true, CanCNMirror: true, CanLocalUpload: false},
		{ID: "opencode", Name: "OpenCode", Binary: "opencode", Primary: false, CanOfficial: true, CanCNMirror: true, CanLocalUpload: false},
		{ID: "pi", Name: "Pi", Binary: "pi", Primary: false, CanOfficial: true, CanCNMirror: true, CanLocalUpload: false},
	}
}

func findRemoteCLISpec(id string) (remoteCLIInstallSpec, bool) {
	norm := normalizeCLIID(id)
	for _, spec := range remoteWizardCLICatalog() {
		if spec.ID == norm {
			return spec, true
		}
	}
	return remoteCLIInstallSpec{}, false
}

type remoteProbeResult struct {
	Target          string             `json:"target"`
	OS              string             `json:"os"`
	Arch            string             `json:"arch"`
	Home            string             `json:"home"`
	HarborPath      string             `json:"harbor_path,omitempty"`
	HarborVersion   string             `json:"harbor_version,omitempty"`
	CodexPath       string             `json:"codex_path,omitempty"`
	CodexVersion    string             `json:"codex_version,omitempty"`
	CodexStatus     *remoteCodexStatus `json:"codex_status,omitempty"`
	CLIStatuses     []remoteCLIStatus  `json:"cli_statuses,omitempty"`
	DetectedCLIs    map[string]string  `json:"detected_clis,omitempty"`
	HasCurl         bool               `json:"has_curl"`
	HasTar          bool               `json:"has_tar"`
	HasSHA256       bool               `json:"has_sha256"`
	HasNPM          bool               `json:"has_npm"`
	DefaultPrefix   string             `json:"default_prefix,omitempty"`
	DefaultBinDir   string             `json:"default_bin_dir,omitempty"`
	DefaultStateDir string             `json:"default_state_dir,omitempty"`
}

func (p *remoteProbeResult) cliStatusFor(id string) *remoteCLIStatus {
	if p == nil {
		return nil
	}
	norm := normalizeCLIID(id)
	for i := range p.CLIStatuses {
		if normalizeCLIID(p.CLIStatuses[i].ID) == norm {
			return &p.CLIStatuses[i]
		}
	}
	if norm == "codex" && p.CodexStatus != nil {
		return p.CodexStatus
	}
	return nil
}

func (p *remoteProbeResult) cliDetectedPath(id string) string {
	if p == nil {
		return ""
	}
	if st := p.cliStatusFor(id); st != nil && st.Installed {
		if st.Path != "" {
			return st.Path
		}
		return st.ResolvedPath
	}
	norm := normalizeCLIID(id)
	if p.DetectedCLIs != nil {
		if path := strings.TrimSpace(p.DetectedCLIs[norm]); path != "" {
			return path
		}
	}
	if norm == "codex" {
		return strings.TrimSpace(p.CodexPath)
	}
	return ""
}

func (p *remoteProbeResult) cliIsInstalled(id string) bool {
	if st := p.cliStatusFor(id); st != nil {
		return st.Installed && st.Compatibility != "unsupported"
	}
	return p.cliDetectedPath(id) != ""
}

type remoteSetupRequest struct {
	Name                string
	Target              string
	Port                string
	HarborMode          remoteInstallMode
	CodexMode           remoteInstallMode // legacy single-CLI caller support
	CLIs                []string          // selected CLI IDs to install (empty by default)
	CLISource           remoteInstallMode // remote (official), cn-mirror, or local
	Binary              string
	StateDir            string
	Prefix              string
	BinDir              string
	Version             string
	Native              bool
	Probe               *remoteProbeResult
	ResumeHarborPath    string
	ResumeWorkspace     *remoteWorkspace
	ResumeMachineSaved  bool
	ResumeCompletedCLIs map[string]bool
}

type remoteStepState string

const (
	remoteStepPending remoteStepState = "pending"
	remoteStepRunning remoteStepState = "running"
	remoteStepDone    remoteStepState = "done"
	remoteStepFailed  remoteStepState = "failed"
	remoteStepSkipped remoteStepState = "skipped"
)

type remoteStep struct {
	ID           string           `json:"id"`
	Label        string           `json:"label"`
	State        remoteStepState  `json:"state"`
	Detail       string           `json:"detail,omitempty"`
	ClientID     string           `json:"client_id,omitempty"`
	FullLog      string           `json:"full_log,omitempty"`
	IsNetwork    bool             `json:"is_network,omitempty"`
	HarborPath   string           `json:"harbor_path,omitempty"`
	Workspace    *remoteWorkspace `json:"workspace,omitempty"`
	MachineSaved bool             `json:"machine_saved,omitempty"`
}

type remoteSetupError struct {
	StepID    string
	ClientID  string
	Summary   string
	FullLog   string
	IsNetwork bool
	Cause     error
}

func (e *remoteSetupError) Error() string {
	if strings.TrimSpace(e.Summary) != "" {
		return e.Summary
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "remote setup failed"
}

func (e *remoteSetupError) Unwrap() error { return e.Cause }

func classifyRemoteNetworkError(text string) bool {
	lower := strings.ToLower(text)
	for _, nonNet := range []string{
		"eacces", "eperm", "permission denied", "http 404", "sha-256 mismatch", "checksum mismatch",
	} {
		if strings.Contains(lower, nonNet) {
			return false
		}
	}
	for _, needle := range []string{
		"dial tcp", "i/o timeout", "timed out", "timeout", "deadline exceeded",
		"connection refused", "connection reset", "network is unreachable", "no route to host",
		"could not resolve", "no such host", "temporary failure in name resolution",
		"eai_again", "enotfound", "etimedout", "econnreset", "econnrefused", "esockettimedout",
		"tls", "handshake", "unexpected eof", "ssl",
		"http 403", "http 429", "http 502", "http 503", "http 504",
		"curl: (6)", "curl: (7)", "curl: (28)", "curl: (35)", "curl: (56)",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// Uses CLI Client Manager's cross-platform verified package downloader; tests may override.
var remoteCodexDownloader = func(ctx context.Context, targetOS, targetArch string) (archivePath, sha256Hex, pkgVersion string, err error) {
	artifact, err := cliDownloadPackage(ctx, "codex", targetOS, targetArch)
	if err != nil {
		return "", "", "", err
	}
	return artifact.ArchivePath, artifact.SHA256, artifact.Version, nil
}

// Execute a POSIX sh script safely regardless of the remote account's login shell
// (sh, bash, zsh, fish, tcsh), while keeping stdin free for streaming binary archives.
// Enforce BatchMode=yes + StrictHostKeyChecking=yes and disable ControlMaster
// multiplexing to match Herdr's cold-reconnect SSH policy up front.
func remoteSSHPOSIXScript(ctx context.Context, target, tag, script string) *exec.Cmd {
	encoded := base64.StdEncoding.EncodeToString([]byte(script))
	wrapper := fmt.Sprintf(`/bin/sh -c 'eval "$(printf %%s "$1" | (base64 -d 2>/dev/null || base64 -D))"' %s %s`, tag, encoded)
	return exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ConnectTimeout=10", "--", target, wrapper)
}

func isRemoteServerWorkspace() bool {
	root, err := bridgeHome()
	if err != nil || root == "" {
		return false
	}
	_, err = os.Lstat(remoteContextPath(root))
	return err == nil
}

func sanitizeRemoteText(s string) string {
	return strings.TrimSpace(cleanUI(s))
}

func normalizeCodexCompatibility(c string) string {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "compatible":
		return "compatible"
	case "limited":
		return "limited"
	case "unsupported":
		return "unsupported"
	case "missing":
		return "missing"
	default:
		return "unknown"
	}
}

func sanitizeRemoteCodexStatus(st remoteCodexStatus) remoteCodexStatus {
	st.ID = sanitizeRemoteText(st.ID)
	st.Name = sanitizeRemoteText(st.Name)
	st.Source = sanitizeRemoteText(st.Source)
	st.Path = sanitizeRemoteText(st.Path)
	st.ResolvedPath = sanitizeRemoteText(st.ResolvedPath)
	st.Version = sanitizeRemoteText(st.Version)
	st.Compatibility = normalizeCodexCompatibility(st.Compatibility)
	st.Warning = sanitizeRemoteText(st.Warning)
	st.Error = sanitizeRemoteText(st.Error)
	return st
}

func sanitizeRemoteMachine(rm remoteMachine) remoteMachine {
	rm.ID = sanitizeRemoteText(rm.ID)
	rm.Label = sanitizeRemoteText(rm.Label)
	rm.Target = sanitizeRemoteText(rm.Target)
	rm.Session = sanitizeRemoteText(rm.Session)
	rm.RemoteExecutable = sanitizeRemoteText(rm.RemoteExecutable)
	rm.Status = sanitizeRemoteText(rm.Status)
	rm.Error = sanitizeRemoteText(rm.Error)
	rm.Hint = sanitizeRemoteText(rm.Hint)
	return rm
}

func runRemoteSSHCommand(ctx context.Context, target string, args ...string) ([]byte, error) {
	out, _, err := runRemoteSSHCommandDetailed(ctx, target, args...)
	return out, err
}

func runRemoteSSHCommandDetailed(ctx context.Context, target string, args ...string) ([]byte, string, error) {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuote(arg)
	}
	cmd := remoteSSHPOSIXScript(ctx, target, "harbor-exec", "exec "+strings.Join(quoted, " "))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		fullLog := combineRemoteLogs(stderr.String(), stdout.String())
		msg := firstDiagnosticLine(stderr.String())
		if msg == "" {
			msg = firstDiagnosticLine(stdout.String())
		}
		if msg != "" {
			return stdout.Bytes(), fullLog, fmt.Errorf("%w: %s", err, msg)
		}
		return stdout.Bytes(), fullLog, err
	}
	return stdout.Bytes(), "", nil
}

func isSSHNoiseLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "Warning: Permanently added ") ||
		strings.HasPrefix(trimmed, "Pseudo-terminal will not be allocated")
}

func cleanRemoteLogLines(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var kept []string
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(cleanUI(line))
		if trimmed == "" || isSSHNoiseLine(trimmed) {
			continue
		}
		kept = append(kept, trimmed)
	}
	return kept
}

func combineRemoteLogs(stderrStr, stdoutStr string) string {
	var sections []string
	if lines := cleanRemoteLogLines(stderrStr); len(lines) > 0 {
		sections = append(sections, strings.Join(lines, "\n"))
	}
	if lines := cleanRemoteLogLines(stdoutStr); len(lines) > 0 {
		sections = append(sections, strings.Join(lines, "\n"))
	}
	out := strings.Join(sections, "\n")
	if len(out) > 8192 {
		out = out[len(out)-8192:]
	}
	return out
}

func firstDiagnosticLine(s string) string {
	lines := cleanRemoteLogLines(s)
	if len(lines) == 0 {
		return ""
	}
	// Strip Harbor's CLI boilerplate wrapper lines ("Error", "Recovery",
	// "Check the session details and try again.") when extracting the core reason.
	var core []string
	for _, line := range lines {
		switch line {
		case "Error", "Recovery", "Check the session details and try again.":
			continue
		}
		core = append(core, line)
	}
	if len(core) > 0 {
		lines = core
	}
	out := strings.Join(lines, " | ")
	if len(out) > 400 {
		out = out[:400] + "…"
	}
	return out
}

// List saved Herdr remote machines without prompting or contacting servers.
func listRemoteMachines(ctx context.Context) ([]remoteMachine, error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	if err := ensureHome(root); err != nil {
		return nil, err
	}
	env, _, err := managedEnvironment(root)
	if err != nil {
		return nil, err
	}
	cmd := herdrCommandContext(ctx, env, "machine", "list", "--json")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("cannot read saved remote machines: %w", err)
	}
	var rows []remoteMachine
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("invalid saved remote machine list: %w", err)
	}
	for i := range rows {
		rows[i] = sanitizeRemoteMachine(rows[i])
		if !rows[i].Enabled {
			rows[i].Status = "disabled"
		}
	}
	return rows, nil
}

// Check saved remote machines non-interactively. Herdr exits 1 when any machine
// is unreachable while still printing valid JSON status rows on stdout.
func checkRemoteMachinesStatus(ctx context.Context, labelOrID string) ([]remoteMachine, error) {
	root, err := bridgeHome()
	if err != nil {
		return nil, err
	}
	if err := ensureHome(root); err != nil {
		return nil, err
	}
	env, _, err := managedEnvironment(root)
	if err != nil {
		return nil, err
	}
	args := []string{"machine", "status"}
	if strings.TrimSpace(labelOrID) != "" {
		args = append(args, labelOrID)
	}
	args = append(args, "--json")
	cmd := herdrCommandContext(ctx, env, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	var rows []remoteMachine
	if len(bytes.TrimSpace(stdout.Bytes())) > 0 {
		if jsonErr := json.Unmarshal(stdout.Bytes(), &rows); jsonErr == nil {
			var savedTargets map[string]string
			loadSavedTargets := func() map[string]string {
				if savedTargets != nil {
					return savedTargets
				}
				savedTargets = map[string]string{}
				listCmd := herdrCommandContext(ctx, env, "machine", "list", "--json")
				if listOut, listErr := listCmd.Output(); listErr == nil {
					var saved []remoteMachine
					if json.Unmarshal(listOut, &saved) == nil {
						for _, s := range saved {
							s = sanitizeRemoteMachine(s)
							if s.ID != "" && s.Target != "" {
								savedTargets[s.ID] = s.Target
							}
						}
					}
				}
				return savedTargets
			}
			for i := range rows {
				rows[i] = sanitizeRemoteMachine(rows[i])
				if rows[i].Error != "" && isSSHHostKeyError(rows[i].Error) {
					if rows[i].Target == "" && rows[i].ID != "" {
						rows[i].Target = loadSavedTargets()[rows[i].ID]
					}
					if rows[i].Target != "" {
						cfg := resolveSSHHostKeyConfig(ctx, rows[i].Target)
						rows[i].Hint = sanitizeRemoteText(sshHostKeyRecoveryHint(rows[i].Target, rows[i].Error, cfg))
					}
				}
			}
			return rows, nil
		}
	}
	if runErr != nil {
		msg := firstDiagnosticLine(strings.TrimSpace(stderr.String()))
		if msg == "" {
			msg = runErr.Error()
		}
		return nil, fmt.Errorf("cannot check remote machine status: %s", msg)
	}
	return nil, errors.New("invalid remote machine status response")
}

// Non-interactive reachability check for TUI popups (Herdr's `machine reconnect`
// requires a controlling terminal stdin and fails inside popup subprocesses).
func reconnectRemoteMachine(ctx context.Context, labelOrID string) (string, error) {
	if strings.TrimSpace(labelOrID) == "" {
		return "", errors.New("machine identifier is required")
	}
	rows, err := checkRemoteMachinesStatus(ctx, labelOrID)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "", fmt.Errorf("remote machine %q not found", labelOrID)
	}
	rm := rows[0]
	label := rm.Label
	if label == "" {
		label = labelOrID
	}
	switch strings.ToLower(strings.TrimSpace(rm.Status)) {
	case "reachable", "online":
		return fmt.Sprintf("Machine %q is reachable. Open Herdr clients retry within 30 seconds.", label), nil
	case "disabled":
		return "", fmt.Errorf("machine %q is disabled; enable it with `agent-harbor remote enable %s`", label, label)
	case "auth required", "auth_required", "auth_failed":
		return "", fmt.Errorf("SSH authentication required for %q; run `agent-harbor remote reconnect %s` in a terminal", label, label)
	default:
		if rm.Error != "" {
			if isSSHHostKeyError(rm.Error) {
				hint := rm.Hint
				if hint == "" {
					hint = sshHostKeyRecoveryHint(rm.Target, rm.Error, sshHostKeyConfig{})
				}
				return "", fmt.Errorf("%s (%s): %s — %s", label, orUnknown(rm.Status), rm.Error, hint)
			}
			return "", fmt.Errorf("%s (%s): %s", label, orUnknown(rm.Status), rm.Error)
		}
		return "", fmt.Errorf("machine %q is unreachable (%s); run `agent-harbor remote reconnect %s` in a terminal", label, orUnknown(rm.Status), label)
	}
}

func removeRemoteMachine(ctx context.Context, profileID string) error {
	if strings.TrimSpace(profileID) == "" {
		return errors.New("machine profile ID is required")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	if err := ensureHome(root); err != nil {
		return err
	}
	env, _, err := managedEnvironment(root)
	if err != nil {
		return err
	}
	cmd := herdrCommandContext(ctx, env, "machine", "remove", profileID)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if text := strings.TrimSpace(string(out)); text != "" {
			return errors.New(firstDiagnosticLine(text))
		}
		return err
	}
	return nil
}

func herdrCommandContext(ctx context.Context, env []string, args ...string) *exec.Cmd {
	base := herdrCommand(env, args...)
	cmd := exec.CommandContext(ctx, base.Path, base.Args[1:]...)
	cmd.Env = base.Env
	return cmd
}

const remoteShellProbeScript = `set -eu
os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
esac
harbor=""
for candidate in "$HOME/.local/bin/agent-harbor" "$HOME/.local/share/agent-harbor/current/agent-harbor" "$(command -v agent-harbor 2>/dev/null || true)"; do
  if [ -n "$candidate" ] && [ -x "$candidate" ]; then
    harbor="$candidate"
    break
  fi
done
harbor_ver=""
if [ -n "$harbor" ]; then
  harbor_ver=$("$harbor" --version 2>/dev/null | head -n 1 || true)
fi
codex=$(command -v codex 2>/dev/null || true)
has_curl=0; command -v curl >/dev/null 2>&1 && has_curl=1 || true
has_tar=0; command -v tar >/dev/null 2>&1 && has_tar=1 || true
has_sha=0; (command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1) && has_sha=1 || true
has_npm=0; command -v npm >/dev/null 2>&1 && has_npm=1 || true
printf 'OS=%s\nARCH=%s\nHOME=%s\nHARBOR=%s\nHARBOR_VERSION=%s\nCODEX=%s\nHAS_CURL=%s\nHAS_TAR=%s\nHAS_SHA256=%s\nHAS_NPM=%s\n' \
  "$os" "$arch" "$HOME" "$harbor" "$harbor_ver" "$codex" "$has_curl" "$has_tar" "$has_sha" "$has_npm"
for cli in codex claude agy gemini opencode pi; do
  cli_path=$(command -v "$cli" 2>/dev/null || true)
  if [ -n "$cli_path" ]; then
    printf 'CLI_%s=%s\n' "$cli" "$cli_path"
  fi
done
`

// Probe SSH reachability, remote OS/arch, installed Harbor, npm availability,
// and installed AI CLIs via `<harbor> cli status --json` (falling back to
// lightweight PATH detection when Harbor is not installed yet).
func probeRemoteHost(ctx context.Context, rawTarget, port, stateDir string) (remoteProbeResult, error) {
	parsed, err := parseSSHTargetInput(rawTarget, port)
	if err != nil {
		return remoteProbeResult{}, err
	}
	if stateDir != "" && !validRemotePath(stateDir) {
		return remoteProbeResult{}, errors.New("remote state directory must be an absolute path")
	}

	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	cmd := remoteSSHPOSIXScript(probeCtx, parsed.Target, "harbor-probe", remoteShellProbeScript)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		stderrStr, stdoutStr := stderr.String(), stdout.String()
		if isSSHHostKeyError(stderrStr + "\n" + stdoutStr) {
			msg := sshHostKeyErrorSummary(stderrStr, stdoutStr)
			if msg == "" {
				msg = err.Error()
			}
			cfg := resolveSSHHostKeyConfig(ctx, parsed.Target)
			hint := sshHostKeyRecoveryHint(parsed.Target, stderrStr+"\n"+stdoutStr, cfg)
			return remoteProbeResult{}, fmt.Errorf("SSH host key check failed for %s: %s\n%s", parsed.Target, msg, hint)
		}
		msg := firstDiagnosticLine(stderrStr)
		if msg == "" {
			msg = firstDiagnosticLine(stdoutStr)
		}
		if msg == "" {
			msg = err.Error()
		}
		return remoteProbeResult{}, fmt.Errorf("SSH check failed for %s: %s", parsed.Target, msg)
	}

	res := remoteProbeResult{
		Target:       parsed.Target,
		DetectedCLIs: map[string]string{},
	}
	scanner := bufio.NewScanner(bytes.NewReader(stdout.Bytes()))
	for scanner.Scan() {
		k, v, ok := strings.Cut(scanner.Text(), "=")
		if !ok {
			continue
		}
		v = sanitizeRemoteText(v)
		switch {
		case k == "OS":
			res.OS = v
		case k == "ARCH":
			res.Arch = v
		case k == "HOME":
			res.Home = v
		case k == "HARBOR":
			res.HarborPath = v
		case k == "HARBOR_VERSION":
			res.HarborVersion = v
		case k == "CODEX":
			res.CodexPath = v
			if v != "" {
				res.DetectedCLIs["codex"] = v
			}
		case k == "CODEX_VERSION":
			res.CodexVersion = v
		case k == "HAS_CURL":
			res.HasCurl = v == "1"
		case k == "HAS_TAR":
			res.HasTar = v == "1"
		case k == "HAS_SHA256":
			res.HasSHA256 = v == "1"
		case k == "HAS_NPM":
			res.HasNPM = v == "1"
		case strings.HasPrefix(k, "CLI_") && v != "":
			id := normalizeCLIID(strings.TrimPrefix(k, "CLI_"))
			if id != "" {
				res.DetectedCLIs[id] = v
			}
		}
	}
	if res.OS != "linux" && res.OS != "darwin" {
		return res, fmt.Errorf("unsupported remote OS %q (supported: linux, darwin)", res.OS)
	}
	if res.Arch != "amd64" && res.Arch != "arm64" {
		return res, fmt.Errorf("unsupported remote architecture %q (supported: amd64, arm64)", res.Arch)
	}
	if res.Home != "" && strings.HasPrefix(res.Home, "/") {
		res.DefaultPrefix = path.Join(res.Home, ".local/share/agent-harbor")
		res.DefaultBinDir = path.Join(res.Home, ".local/bin")
		res.DefaultStateDir = path.Join(res.Home, ".local/state/agent-harbor")
	}

	if res.HarborPath != "" {
		statuses, probeErr := probeRemoteCLIs(probeCtx, parsed.Target, res.HarborPath, stateDir)
		if probeErr != nil {
			res.CodexStatus = &remoteCodexStatus{
				ID:            "codex",
				Name:          "Codex",
				Compatibility: "unknown",
				Warning:       fmt.Sprintf("Remote Harbor could not run 'cli status' (may be an older release): %s. Choose Download or Upload to upgrade Harbor.", sanitizeRemoteText(probeErr.Error())),
			}
			return res, nil
		}
		res.CLIStatuses = statuses
		for i := range statuses {
			st := statuses[i]
			if st.Installed && st.Path != "" {
				res.DetectedCLIs[normalizeCLIID(st.ID)] = st.Path
			}
			if normalizeCLIID(st.ID) == "codex" {
				cp := st
				res.CodexStatus = &cp
				if st.Path != "" {
					res.CodexPath = st.Path
				}
				if st.Version != "" {
					res.CodexVersion = st.Version
				}
			}
		}
	}
	return res, nil
}

// Probe all AI CLIs on the remote host via `<harbor> cli status --json [--state ...]`,
// falling back gracefully if an older Harbor returns a single Codex JSON object.
func probeRemoteCLIs(ctx context.Context, target, harborPath, stateDir string) ([]remoteCLIStatus, error) {
	if !validRemotePath(harborPath) {
		return nil, errors.New("remote Harbor executable path must be absolute")
	}
	args := []string{harborPath, "cli", "status"}
	if stateDir != "" {
		if !validRemotePath(stateDir) {
			return nil, errors.New("remote state directory must be an absolute path")
		}
		args = append(args, "--state", stateDir)
	}
	args = append(args, "--json")

	out, err := runRemoteSSHCommand(ctx, target, args...)
	if err != nil {
		// Compatibility fallback for older Harbor binaries that only accept `cli probe codex`.
		st, codexErr := probeRemoteCodex(ctx, target, harborPath, stateDir)
		if codexErr != nil {
			return nil, err
		}
		return []remoteCLIStatus{st}, nil
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var list []remoteCLIStatus
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("invalid cli status JSON: %w", err)
		}
		for i := range list {
			list[i] = sanitizeRemoteCodexStatus(list[i])
		}
		return list, nil
	}
	var single remoteCLIStatus
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return nil, fmt.Errorf("invalid cli status JSON: %w", err)
	}
	return []remoteCLIStatus{sanitizeRemoteCodexStatus(single)}, nil
}

// Authoritative remote Codex check aligned with CLI Client Manager contract.
func probeRemoteCodex(ctx context.Context, target, harborPath, stateDir string) (remoteCodexStatus, error) {
	if !validRemotePath(harborPath) {
		return remoteCodexStatus{}, errors.New("remote Harbor executable path must be absolute")
	}
	args := []string{harborPath, "cli", "probe", "codex"}
	if stateDir != "" {
		if !validRemotePath(stateDir) {
			return remoteCodexStatus{}, errors.New("remote state directory must be an absolute path")
		}
		args = append(args, "--state", stateDir)
	}
	args = append(args, "--json")

	out, err := runRemoteSSHCommand(ctx, target, args...)
	if err != nil {
		return remoteCodexStatus{}, err
	}
	var st remoteCodexStatus
	if err := json.Unmarshal(out, &st); err != nil {
		return remoteCodexStatus{}, fmt.Errorf("invalid cli probe JSON: %w", err)
	}
	return sanitizeRemoteCodexStatus(st), nil
}

func validateReleaseTag(tag string) error {
	if tag == "" || tag == "." || tag == ".." {
		return errors.New("invalid release tag")
	}
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("invalid release tag %q", tag)
		}
	}
	return nil
}

func harborChannelURL() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_HARBOR_CHANNEL_URL")); v != "" {
		return v
	}
	return defaultHarborChannelURL
}

func harborDownloadBase() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_HARBOR_DOWNLOAD_BASE")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return defaultHarborDownloadBase
}

func harborInstallScriptURL() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_HARBOR_INSTALL_SCRIPT_URL")); v != "" {
		return v
	}
	return defaultHarborInstallScript
}

func remoteHarborCacheDir() (string, error) {
	cacheHome := os.Getenv("XDG_CACHE_HOME")
	if cacheHome == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", errors.New("HOME is required to locate package cache")
		}
		cacheHome = filepath.Join(home, ".cache")
	}
	return filepath.Join(cacheHome, "agent-harbor", "remote-packages"), nil
}

func httpGetBounded(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agent-harbor/"+version)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response from %s exceeded %d bytes", rawURL, maxBytes)
	}
	return data, nil
}

func parseRemoteSHA256Sums(data []byte, filename string) (string, bool) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		name := strings.TrimPrefix(strings.TrimPrefix(fields[1], "*"), "./")
		if len(sum) == 64 && isLowerHex(sum) && (name == filename || path.Base(name) == filename) {
			return sum, true
		}
	}
	return "", false
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return len(s) > 0
}

func remoteFileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func validateHarborReleaseArchive(archivePath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	required := map[string]bool{
		"agent-harbor": false,
		"herdr":        false,
		"magpie":       false,
		"codex-auth":   false,
		"install.sh":   false,
		"manage.sh":    false,
		"README.md":    false,
	}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("corrupt tar archive: %w", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			return fmt.Errorf("unsafe archive path: %q", hdr.Name)
		}
		allowed := name == "agent-harbor" || name == "herdr" || name == "magpie" || name == "codex-auth" ||
			name == "README.md" || name == "install.sh" || name == "manage.sh" ||
			name == "licenses" || name == "licenses/" || strings.HasPrefix(name, "licenses/")
		if !allowed {
			return fmt.Errorf("unexpected archive entry: %q", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA && hdr.Typeflag != tar.TypeDir {
			return fmt.Errorf("unsupported archive entry type for %q", hdr.Name)
		}
		if _, ok := required[name]; ok && (hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA) {
			required[name] = true
		}
	}
	for file, found := range required {
		if !found {
			return fmt.Errorf("archive missing required file %q", file)
		}
	}
	return nil
}

// Download, verify SHA-256, and validate entry allowlist for a remote Harbor
// release tarball into the local package cache.
func downloadHarborReleaseLocally(ctx context.Context, targetOS, targetArch, releaseTag string) (archivePath, sha256Hex, resolvedTag string, err error) {
	if targetOS != "linux" && targetOS != "darwin" {
		return "", "", "", fmt.Errorf("unsupported platform OS %q", targetOS)
	}
	if targetArch != "amd64" && targetArch != "arm64" {
		return "", "", "", fmt.Errorf("unsupported platform arch %q", targetArch)
	}
	tag := strings.TrimSpace(releaseTag)
	if tag == "" {
		raw, fetchErr := httpGetBounded(ctx, harborChannelURL(), 4096)
		if fetchErr != nil {
			return "", "", "", fmt.Errorf("failed to resolve latest Harbor release: %w", fetchErr)
		}
		tag = strings.TrimSpace(string(raw))
	}
	if err := validateReleaseTag(tag); err != nil {
		return "", "", "", err
	}

	asset := fmt.Sprintf("agent-harbor-%s-%s-%s.tar.gz", tag, targetOS, targetArch)
	base := harborDownloadBase()
	sumsData, err := httpGetBounded(ctx, fmt.Sprintf("%s/%s/SHA256SUMS", base, tag), remoteMaxMetadataBytes)
	if err != nil {
		return "", "", "", fmt.Errorf("failed to fetch Harbor SHA256SUMS for %s: %w", tag, err)
	}
	expectedSHA, ok := parseRemoteSHA256Sums(sumsData, asset)
	if !ok {
		return "", "", "", fmt.Errorf("checksum for %s missing in SHA256SUMS", asset)
	}

	cacheRoot, err := remoteHarborCacheDir()
	if err != nil {
		return "", "", "", err
	}
	destDir := filepath.Join(cacheRoot, tag)
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return "", "", "", err
	}
	destPath := filepath.Join(destDir, asset)
	if info, statErr := os.Stat(destPath); statErr == nil && info.Mode().IsRegular() {
		if actual, sumErr := remoteFileSHA256(destPath); sumErr == nil && strings.EqualFold(actual, expectedSHA) {
			if err := validateHarborReleaseArchive(destPath); err == nil {
				return destPath, actual, tag, nil
			}
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/%s/%s", base, tag, asset), nil)
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("User-Agent", "agent-harbor/"+version)
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("download failed: HTTP %d for %s", resp.StatusCode, asset)
	}

	tmp, err := os.CreateTemp(destDir, ".harbor-dl-*")
	if err != nil {
		return "", "", "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, remoteMaxDownloadBytes+1))
	if err != nil {
		return "", "", "", err
	}
	if n > remoteMaxDownloadBytes {
		return "", "", "", fmt.Errorf("archive exceeded %d byte limit", remoteMaxDownloadBytes)
	}
	if err := tmp.Close(); err != nil {
		return "", "", "", err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actual, expectedSHA) {
		return "", "", "", fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", asset, expectedSHA, actual)
	}
	if err := validateHarborReleaseArchive(tmpPath); err != nil {
		return "", "", "", err
	}
	if err := os.Chmod(tmpPath, 0600); err != nil {
		return "", "", "", err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", "", "", err
	}
	cleanup = false
	return destPath, actual, tag, nil
}

// Install Harbor directly on the remote host via the official distribution/install.sh.
func installHarborRemoteDirect(ctx context.Context, target, prefix, binDir, releaseTag string) (string, error) {
	p, _, err := installHarborRemoteDirectDetailed(ctx, target, prefix, binDir, releaseTag)
	return p, err
}

func installHarborRemoteDirectDetailed(ctx context.Context, target, prefix, binDir, releaseTag string) (string, string, error) {
	if prefix != "" && !validRemotePath(prefix) {
		return "", "", errors.New("install prefix must be an absolute path")
	}
	if binDir != "" && !validRemotePath(binDir) {
		return "", "", errors.New("bin directory must be an absolute path")
	}
	if releaseTag != "" {
		if err := validateReleaseTag(releaseTag); err != nil {
			return "", "", err
		}
	}

	var installArgs []string
	installArgs = append(installArgs, "install")
	if prefix != "" {
		installArgs = append(installArgs, "--prefix", shellQuote(prefix))
	}
	if binDir != "" {
		installArgs = append(installArgs, "--bin-dir", shellQuote(binDir))
	}
	if releaseTag != "" {
		installArgs = append(installArgs, "--version", shellQuote(releaseTag))
	}

	var envExports []string
	if v := strings.TrimSpace(os.Getenv("AGENT_HARBOR_CHANNEL_URL")); v != "" {
		envExports = append(envExports, "AGENT_HARBOR_CHANNEL_URL="+shellQuote(v))
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_HARBOR_DOWNLOAD_BASE")); v != "" {
		envExports = append(envExports, "AGENT_HARBOR_DOWNLOAD_BASE="+shellQuote(v))
	}
	envPrefix := ""
	if len(envExports) > 0 {
		envPrefix = strings.Join(envExports, " ") + " "
	}

	resolvedBinExpr := `"$HOME/.local/bin/agent-harbor"`
	if binDir != "" {
		resolvedBinExpr = shellQuote(path.Join(binDir, "agent-harbor"))
	}
	script := fmt.Sprintf(`set -eu
umask 077
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT HUP INT TERM
curl --fail --location --silent --show-error --retry 3 --connect-timeout 15 %s -o "$tmp"
%ssh "$tmp" %s >&2
printf '%%s\n' %s
`, shellQuote(harborInstallScriptURL()), envPrefix, strings.Join(installArgs, " "), resolvedBinExpr)

	cmd := remoteSSHPOSIXScript(ctx, target, "harbor-install", script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		fullLog := combineRemoteLogs(stderr.String(), stdout.String())
		msg := firstDiagnosticLine(stderr.String())
		if msg == "" {
			msg = firstDiagnosticLine(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fullLog, fmt.Errorf("remote Harbor download/install failed: %s", msg)
	}
	installedPath := strings.TrimSpace(stdout.String())
	if !validRemotePath(installedPath) {
		return "", combineRemoteLogs(stderr.String(), stdout.String()), fmt.Errorf("remote installer returned unexpected path %q", installedPath)
	}
	return installedPath, "", nil
}

// Upload a locally downloaded & verified Harbor release tarball over SSH and
// install it with the exact distribution/install.sh directory layout.
func installHarborLocalUpload(ctx context.Context, target, targetOS, targetArch, prefix, binDir, releaseTag string) (string, error) {
	p, _, err := installHarborLocalUploadDetailed(ctx, target, targetOS, targetArch, prefix, binDir, releaseTag)
	return p, err
}

func installHarborLocalUploadDetailed(ctx context.Context, target, targetOS, targetArch, prefix, binDir, releaseTag string) (string, string, error) {
	if prefix != "" && !validRemotePath(prefix) {
		return "", "", errors.New("install prefix must be an absolute path")
	}
	if binDir != "" && !validRemotePath(binDir) {
		return "", "", errors.New("bin directory must be an absolute path")
	}
	archivePath, expectedSHA, resolvedTag, err := downloadHarborReleaseLocally(ctx, targetOS, targetArch, releaseTag)
	if err != nil {
		return "", err.Error(), err
	}
	return uploadAndInstallHarborArchiveDetailed(ctx, target, targetOS, archivePath, expectedSHA, resolvedTag, prefix, binDir)
}

func uploadAndInstallHarborArchive(ctx context.Context, target, targetOS, archivePath, expectedSHA, releaseTag, prefix, binDir string) (string, error) {
	p, _, err := uploadAndInstallHarborArchiveDetailed(ctx, target, targetOS, archivePath, expectedSHA, releaseTag, prefix, binDir)
	return p, err
}

func uploadAndInstallHarborArchiveDetailed(ctx context.Context, target, targetOS, archivePath, expectedSHA, releaseTag, prefix, binDir string) (string, string, error) {
	if err := validateReleaseTag(releaseTag); err != nil {
		return "", "", err
	}
	if len(expectedSHA) != 64 || !isLowerHex(strings.ToLower(expectedSHA)) {
		return "", "", errors.New("invalid SHA-256 checksum")
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	prefixExpr := `"$HOME/.local/share/agent-harbor"`
	if prefix != "" {
		prefixExpr = shellQuote(prefix)
	}
	binDirExpr := `"$HOME/.local/bin"`
	if binDir != "" {
		binDirExpr = shellQuote(binDir)
	}

	script := fmt.Sprintf(`set -eu
umask 077
prefix=%s
bin_dir=%s
release=%s
expected=%s
platform=%s
prefix=${prefix%%/}
bin_dir=${bin_dir%%/}
[ ! -L "$prefix" ] || { echo 'installation root must not be a symlink' >&2; exit 1; }
marker=$prefix/.agent-harbor-distribution
owned=false
if [ -f "$marker" ] && [ "$(cat "$marker")" = agent-harbor-distribution-v1 ]; then
  owned=true
  bin_dir=$(cat "$prefix/bin-dir")
elif [ -e "$prefix" ]; then
  [ -d "$prefix" ] && [ -z "$(ls -A "$prefix")" ] || { echo 'installation root is not an owned installation or empty directory' >&2; exit 1; }
fi
for name in ah agent-harbor; do
  link=$bin_dir/$name
  if [ -e "$link" ] || [ -L "$link" ]; then
    [ -L "$link" ] && [ "$(readlink "$link")" = "$prefix/current/agent-harbor" ] && "$owned" || { echo "command already exists: $link" >&2; exit 1; }
  fi
done
mkdir -p "$prefix"
mkdir "$prefix/.install-lock" 2>/dev/null || { echo 'another installation is running' >&2; exit 1; }
stage=$(mktemp -d "$prefix/.upload.XXXXXX")
cleanup() { rm -rf "$stage"; rmdir "$prefix/.install-lock" 2>/dev/null || true; }
trap cleanup EXIT HUP INT TERM
cat > "$stage/archive.tar.gz"
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$stage/archive.tar.gz" | cut -d ' ' -f 1)
else
  actual=$(shasum -a 256 "$stage/archive.tar.gz" | cut -d ' ' -f 1)
fi
[ "$actual" = "$expected" ] || { echo 'uploaded archive checksum mismatch' >&2; exit 1; }
mkdir "$stage/package"
tar -xzf "$stage/archive.tar.gz" -C "$stage/package"
mkdir -p "$prefix/releases" "$bin_dir"
destination=$prefix/releases/$release
if [ -d "$destination" ] && [ ! -f "$destination/agent-harbor" ]; then
  destination=$(mktemp -d "$prefix/releases/$release.XXXXXX")
fi
if [ ! -f "$destination/agent-harbor" ]; then
  sh "$stage/package/install.sh" install --prefix "$destination" >&2
  cp "$stage/package/manage.sh" "$destination/manage.sh"
else
  [ ! -L "$destination" ] && [ -f "$destination/.agent-harbor-package" ] || { echo 'release directory is not owned' >&2; exit 1; }
  cmp "$stage/package/agent-harbor" "$destination/agent-harbor" >/dev/null || { echo 'release tag changed; refusing replacement' >&2; exit 1; }
fi
cp "$stage/package/manage.sh" "$prefix/manage.sh.next"
mv -f "$prefix/manage.sh.next" "$prefix/manage.sh"
printf '%%s\n' "$bin_dir" > "$prefix/bin-dir"
printf '%%s\n' agent-harbor-distribution-v1 > "$marker"
ln -s "releases/${destination##*/}" "$stage/current"
case "$platform" in darwin) mv -fh "$stage/current" "$prefix/current" ;; *) mv -fT "$stage/current" "$prefix/current" ;; esac
for name in ah agent-harbor; do
  if [ ! -L "$bin_dir/$name" ]; then ln -s "$prefix/current/agent-harbor" "$bin_dir/$name"; fi
done
printf '%%s\n' "$bin_dir/agent-harbor"
`, prefixExpr, binDirExpr, shellQuote(releaseTag), shellQuote(strings.ToLower(expectedSHA)), shellQuote(targetOS))

	cmd := remoteSSHPOSIXScript(ctx, target, "harbor-upload", script)
	cmd.Stdin = f
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		fullLog := combineRemoteLogs(stderr.String(), stdout.String())
		msg := firstDiagnosticLine(stderr.String())
		if msg == "" {
			msg = firstDiagnosticLine(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fullLog, fmt.Errorf("local upload & install of Harbor failed: %s", msg)
	}
	installedPath := strings.TrimSpace(stdout.String())
	if !validRemotePath(installedPath) {
		return "", combineRemoteLogs(stderr.String(), stdout.String()), fmt.Errorf("remote upload install returned unexpected path %q", installedPath)
	}
	return installedPath, "", nil
}

// Install a CLI client directly on the remote host via `<harbor> cli install <client> [--mirror cn] [--state ...] --json`.
func installRemoteCLIDirect(ctx context.Context, target, harborPath, stateDir, clientID, installSource string) (remoteCLIStatus, string, error) {
	if !validRemotePath(harborPath) {
		return remoteCLIStatus{}, "", errors.New("remote Harbor executable path must be absolute")
	}
	norm := normalizeCLIID(clientID)
	if !isValidCLIID(norm) {
		return remoteCLIStatus{}, "", fmt.Errorf("invalid CLI client %q", clientID)
	}
	args := []string{harborPath, "cli", "install", norm}
	if installSource == cliInstallSourceCNMirror {
		args = append(args, "--mirror", "cn")
	}
	if stateDir != "" {
		if !validRemotePath(stateDir) {
			return remoteCLIStatus{}, "", errors.New("remote state directory must be an absolute path")
		}
		args = append(args, "--state", stateDir)
	}
	args = append(args, "--json")

	out, fullLog, err := runRemoteSSHCommandDetailed(ctx, target, args...)
	if err != nil {
		label := norm
		if spec, ok := findRemoteCLISpec(norm); ok {
			label = spec.Name
		}
		return remoteCLIStatus{}, fullLog, fmt.Errorf("remote %s install failed: %w", label, err)
	}
	var st remoteCLIStatus
	if err := json.Unmarshal(out, &st); err != nil {
		return remoteCLIStatus{}, combineRemoteLogs("", string(out)), fmt.Errorf("invalid cli install JSON: %w", err)
	}
	return sanitizeRemoteCodexStatus(st), "", nil
}

// Install Codex directly on the remote host via `<harbor> cli install codex [--mirror cn] [--state ...] --json`.
func installRemoteCodexDirect(ctx context.Context, target, harborPath, stateDir string) (remoteCodexStatus, error) {
	return installRemoteCodexWithMirror(ctx, target, harborPath, stateDir, cliInstallSourceOfficial)
}

func installRemoteCodexWithMirror(ctx context.Context, target, harborPath, stateDir, installSource string) (remoteCodexStatus, error) {
	st, _, err := installRemoteCLIDirect(ctx, target, harborPath, stateDir, "codex", installSource)
	return st, err
}

// Download Codex locally for (targetOS, targetArch), stream the verified .tar.gz
// over SSH into a private remote temp dir, and invoke remote
// `<harbor> cli install codex [--state ...] --from-archive <tmp.tar.gz> --sha256 <hex> --json`.
func installRemoteCodexLocalUpload(ctx context.Context, target, harborPath, stateDir, targetOS, targetArch string) (remoteCodexStatus, error) {
	st, _, err := installRemoteCodexLocalUploadDetailed(ctx, target, harborPath, stateDir, targetOS, targetArch)
	return st, err
}

func installRemoteCodexLocalUploadDetailed(ctx context.Context, target, harborPath, stateDir, targetOS, targetArch string) (remoteCodexStatus, string, error) {
	if !validRemotePath(harborPath) {
		return remoteCodexStatus{}, "", errors.New("remote Harbor executable path must be absolute")
	}
	if stateDir != "" && !validRemotePath(stateDir) {
		return remoteCodexStatus{}, "", errors.New("remote state directory must be an absolute path")
	}
	archivePath, expectedSHA, _, err := remoteCodexDownloader(ctx, targetOS, targetArch)
	if err != nil {
		return remoteCodexStatus{}, err.Error(), err
	}
	return uploadAndInstallRemoteCodexArchiveDetailed(ctx, target, harborPath, stateDir, archivePath, expectedSHA)
}

func uploadAndInstallRemoteCodexArchive(ctx context.Context, target, harborPath, stateDir, archivePath, expectedSHA string) (remoteCodexStatus, error) {
	st, _, err := uploadAndInstallRemoteCodexArchiveDetailed(ctx, target, harborPath, stateDir, archivePath, expectedSHA)
	return st, err
}

func uploadAndInstallRemoteCodexArchiveDetailed(ctx context.Context, target, harborPath, stateDir, archivePath, expectedSHA string) (remoteCodexStatus, string, error) {
	expectedSHA = strings.ToLower(strings.TrimSpace(expectedSHA))
	if len(expectedSHA) != 64 || !isLowerHex(expectedSHA) {
		return remoteCodexStatus{}, "", errors.New("invalid Codex archive SHA-256")
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return remoteCodexStatus{}, "", err
	}
	defer f.Close()

	// Preserve .tar.gz suffix so remote `cli install --from-archive` detects tar.gz format.
	fileName := "codex-package.tar.gz"
	if !strings.HasSuffix(strings.ToLower(archivePath), ".tar.gz") && !strings.HasSuffix(strings.ToLower(archivePath), ".tgz") {
		fileName = "codex-package.bin"
	}
	stateFlag := ""
	if stateDir != "" {
		stateFlag = " --state " + shellQuote(stateDir)
	}
	script := fmt.Sprintf(`set -eu
umask 077
stage=$(mktemp -d "${TMPDIR:-/tmp}/harbor-codex.XXXXXX")
trap 'rm -rf "$stage"' EXIT HUP INT TERM
archive="$stage/%s"
cat > "$archive"
%s cli install codex%s --from-archive "$archive" --sha256 %s --json
`, fileName, shellQuote(harborPath), stateFlag, shellQuote(expectedSHA))

	cmd := remoteSSHPOSIXScript(ctx, target, "codex-upload", script)
	cmd.Stdin = f
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		fullLog := combineRemoteLogs(stderr.String(), stdout.String())
		msg := firstDiagnosticLine(stderr.String())
		if msg == "" {
			msg = firstDiagnosticLine(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return remoteCodexStatus{}, fullLog, fmt.Errorf("offline Codex upload/install failed: %s", msg)
	}
	var st remoteCodexStatus
	if err := json.Unmarshal(stdout.Bytes(), &st); err != nil {
		return remoteCodexStatus{}, combineRemoteLogs(stderr.String(), stdout.String()), fmt.Errorf("invalid remote cli install JSON: %w", err)
	}
	return sanitizeRemoteCodexStatus(st), "", nil
}

type remoteCLIPlanItem struct {
	ID    string
	Name  string
	Mode  remoteInstallMode
	Label string
}

func effectiveRemoteCLIPlan(req remoteSetupRequest) []remoteCLIPlanItem {
	source := req.CLISource
	if source == "" || source == remoteInstallAuto {
		source = remoteInstallRemote
	}
	ids := req.CLIs
	// Backwards compatibility for callers using legacy CodexMode.
	if len(ids) == 0 && req.CodexMode != "" && req.CodexMode != remoteInstallNone && req.CodexMode != remoteInstallAuto {
		ids = []string{"codex"}
		source = req.CodexMode
	}
	seen := map[string]bool{}
	var out []remoteCLIPlanItem
	for _, raw := range ids {
		id := normalizeCLIID(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		spec, ok := findRemoteCLISpec(id)
		if !ok {
			spec = remoteCLIInstallSpec{ID: id, Name: id, Binary: id, CanOfficial: true, CanCNMirror: true}
		}
		mode := source
		if mode == remoteInstallLocalUpload && !spec.CanLocalUpload {
			// Only Codex supports cross-platform verified tarball upload; fall back to official for others.
			mode = remoteInstallRemote
		}
		srcTag := "official"
		switch mode {
		case remoteInstallCNMirror:
			srcTag = "China mirror"
		case remoteInstallLocalUpload:
			srcTag = "local upload"
		}
		out = append(out, remoteCLIPlanItem{
			ID:    spec.ID,
			Name:  spec.Name,
			Mode:  mode,
			Label: fmt.Sprintf("Install %s (%s)", spec.Name, srcTag),
		})
	}
	return out
}

// Build the ordered setup steps shown in Step 3 of the Add wizard.
// Machine preparation and saving always run BEFORE optional CLI installs so a
// CLI download/network failure never blocks saving a reachable Harbor host.
func buildRemoteSetupSteps(req remoteSetupRequest) []remoteStep {
	steps := []remoteStep{
		{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepPending},
	}
	if req.HarborMode == remoteInstallRemote {
		steps = append(steps, remoteStep{ID: "install-harbor", Label: "Download & install Harbor on server", State: remoteStepPending})
	} else if req.HarborMode == remoteInstallLocalUpload {
		steps = append(steps, remoteStep{ID: "install-harbor", Label: "Download Harbor locally & upload over SSH", State: remoteStepPending})
	}
	steps = append(steps,
		remoteStep{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepPending},
		remoteStep{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepPending},
	)
	for _, item := range effectiveRemoteCLIPlan(req) {
		steps = append(steps, remoteStep{
			ID:       "install-cli:" + item.ID,
			Label:    item.Label,
			State:    remoteStepPending,
			ClientID: item.ID,
		})
	}
	return steps
}

// Execute end-to-end remote machine setup with live step progress reporting
// and checkpoint reuse so retries never re-run already succeeded steps.
func runRemoteSetup(ctx context.Context, req remoteSetupRequest, emit func(remoteStep)) (remoteWorkspace, error) {
	if emit == nil {
		emit = func(remoteStep) {}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || strings.ContainsAny(name, "\x00\r\n") || strings.HasPrefix(name, "-") {
		return remoteWorkspace{}, errors.New("invalid machine name")
	}
	parsed, err := parseSSHTargetInput(req.Target, req.Port)
	if err != nil {
		return remoteWorkspace{}, err
	}
	if req.StateDir != "" && !validRemotePath(req.StateDir) {
		return remoteWorkspace{}, errors.New("remote state directory must be an absolute path")
	}

	root, err := bridgeHome()
	if err != nil {
		return remoteWorkspace{}, err
	}
	if err := ensureHome(root); err != nil {
		return remoteWorkspace{}, err
	}
	env, _, err := managedEnvironment(root)
	if err != nil {
		return remoteWorkspace{}, err
	}
	if !req.ResumeMachineSaved {
		if err := validateHerdrRemoteSupportAndUniqueName(ctx, env, name); err != nil {
			return remoteWorkspace{}, err
		}
	}

	// Step 1: Verify SSH access (reuse preflight probe or probe now).
	emit(remoteStep{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepRunning})
	var probe remoteProbeResult
	if req.Probe != nil && req.Probe.Target == parsed.Target && req.Probe.OS != "" && req.Probe.Arch != "" {
		probe = *req.Probe
	} else {
		probe, err = probeRemoteHost(ctx, parsed.Target, "", req.StateDir)
		if err != nil {
			rErr := &remoteSetupError{
				StepID:    "verify-ssh",
				Summary:   err.Error(),
				FullLog:   err.Error(),
				IsNetwork: classifyRemoteNetworkError(err.Error()),
				Cause:     err,
			}
			emit(remoteStep{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepFailed, Detail: rErr.Summary, FullLog: rErr.FullLog, IsNetwork: rErr.IsNetwork})
			return remoteWorkspace{}, rErr
		}
	}
	emit(remoteStep{ID: "verify-ssh", Label: "Verify SSH access", State: remoteStepDone, Detail: probe.OS + "/" + probe.Arch})

	// Step 2: Resolve or install Harbor binary (reusing checkpoint if already completed).
	binary := strings.TrimSpace(req.ResumeHarborPath)
	if binary == "" {
		binary = strings.TrimSpace(req.Binary)
	}
	if binary == "" {
		binary = probe.HarborPath
	}
	harborMode := req.HarborMode
	if harborMode == remoteInstallAuto {
		if binary != "" {
			harborMode = remoteInstallNone
		} else {
			harborMode = remoteInstallRemote
		}
	}
	if req.ResumeHarborPath != "" && (harborMode == remoteInstallRemote || harborMode == remoteInstallLocalUpload) {
		label := "Download & install Harbor on server"
		if harborMode == remoteInstallLocalUpload {
			label = "Download Harbor locally & upload over SSH"
		}
		emit(remoteStep{ID: "install-harbor", Label: label, State: remoteStepDone, Detail: binary, HarborPath: binary})
	} else {
		switch harborMode {
		case remoteInstallRemote:
			emit(remoteStep{ID: "install-harbor", Label: "Download & install Harbor on server", State: remoteStepRunning})
			var fullLog string
			binary, fullLog, err = installHarborRemoteDirectDetailed(ctx, parsed.Target, req.Prefix, req.BinDir, req.Version)
			if err != nil {
				if fullLog == "" {
					fullLog = err.Error()
				}
				rErr := &remoteSetupError{
					StepID:    "install-harbor",
					Summary:   err.Error(),
					FullLog:   fullLog,
					IsNetwork: classifyRemoteNetworkError(err.Error() + "\n" + fullLog),
					Cause:     err,
				}
				emit(remoteStep{ID: "install-harbor", Label: "Download & install Harbor on server", State: remoteStepFailed, Detail: rErr.Summary, FullLog: rErr.FullLog, IsNetwork: rErr.IsNetwork})
				return remoteWorkspace{}, rErr
			}
			emit(remoteStep{ID: "install-harbor", Label: "Download & install Harbor on server", State: remoteStepDone, Detail: binary, HarborPath: binary})
		case remoteInstallLocalUpload:
			emit(remoteStep{ID: "install-harbor", Label: "Download Harbor locally & upload over SSH", State: remoteStepRunning})
			var fullLog string
			binary, fullLog, err = installHarborLocalUploadDetailed(ctx, parsed.Target, probe.OS, probe.Arch, req.Prefix, req.BinDir, req.Version)
			if err != nil {
				if fullLog == "" {
					fullLog = err.Error()
				}
				rErr := &remoteSetupError{
					StepID:    "install-harbor",
					Summary:   err.Error(),
					FullLog:   fullLog,
					IsNetwork: classifyRemoteNetworkError(err.Error() + "\n" + fullLog),
					Cause:     err,
				}
				emit(remoteStep{ID: "install-harbor", Label: "Download Harbor locally & upload over SSH", State: remoteStepFailed, Detail: rErr.Summary, FullLog: rErr.FullLog, IsNetwork: rErr.IsNetwork})
				return remoteWorkspace{}, rErr
			}
			emit(remoteStep{ID: "install-harbor", Label: "Download Harbor locally & upload over SSH", State: remoteStepDone, Detail: binary, HarborPath: binary})
		case remoteInstallNone, "":
			if !validRemotePath(binary) {
				return remoteWorkspace{}, errors.New("remote Harbor executable path is required")
			}
		default:
			return remoteWorkspace{}, fmt.Errorf("unsupported Harbor install mode %q", harborMode)
		}
	}

	// Step 3: Prepare isolated remote workspace (reusing checkpoint if already completed).
	var w remoteWorkspace
	if req.ResumeWorkspace != nil && req.ResumeWorkspace.ID != "" {
		w = *req.ResumeWorkspace
		wCopy := w
		emit(remoteStep{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepDone, Detail: w.State, Workspace: &wCopy})
	} else {
		emit(remoteStep{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepRunning})
		var fullLog string
		w, fullLog, err = runRemotePrepareDetailed(ctx, parsed.Target, binary, req.StateDir, req.Native)
		if err != nil {
			if fullLog == "" {
				fullLog = err.Error()
			}
			rErr := &remoteSetupError{
				StepID:    "prepare-workspace",
				Summary:   err.Error(),
				FullLog:   fullLog,
				IsNetwork: classifyRemoteNetworkError(err.Error() + "\n" + fullLog),
				Cause:     err,
			}
			emit(remoteStep{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepFailed, Detail: rErr.Summary, FullLog: rErr.FullLog, IsNetwork: rErr.IsNetwork})
			return remoteWorkspace{}, rErr
		}
		wCopy := w
		emit(remoteStep{ID: "prepare-workspace", Label: "Prepare isolated remote workspace", State: remoteStepDone, Detail: w.State, Workspace: &wCopy})
	}

	// Step 4: Save machine in Herdr before optional CLI installs so the host is
	// immediately usable even if a CLI download hits network issues.
	if req.ResumeMachineSaved {
		emit(remoteStep{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepDone, Detail: name, MachineSaved: true})
	} else {
		emit(remoteStep{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepRunning})
		saveCtx, saveCancel := context.WithTimeout(ctx, 30*time.Second)
		defer saveCancel()
		save := herdrCommandContext(saveCtx, env, "machine", "add", parsed.Target, "--label", name, "--remote-session", w.Session, "--remote-executable", w.Executable)
		save.Stdin = nil
		save.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		emptyDisplay := ""
		neverAskpass := "never"
		save.Env = replaceEnvironment(save.Env, map[string]*string{
			"DISPLAY":             &emptyDisplay,
			"SSH_ASKPASS_REQUIRE": &neverAskpass,
		})
		saveOut, saveErr := save.CombinedOutput()
		if saveErr != nil {
			detail := firstDiagnosticLine(strings.TrimSpace(string(saveOut)))
			if detail == "" {
				detail = saveErr.Error()
			}
			rErr := &remoteSetupError{
				StepID:    "save-machine",
				Summary:   fmt.Sprintf("remote workspace prepared, but machine was not saved: %s", detail),
				FullLog:   combineRemoteLogs(string(saveOut), ""),
				IsNetwork: classifyRemoteNetworkError(detail),
				Cause:     saveErr,
			}
			emit(remoteStep{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepFailed, Detail: detail, FullLog: rErr.FullLog, IsNetwork: rErr.IsNetwork})
			return w, rErr
		}
		emit(remoteStep{ID: "save-machine", Label: "Save machine in Herdr", State: remoteStepDone, Detail: name, MachineSaved: true})
	}

	// Step 5: Optional selected AI CLI installs (reusing already-completed CLIs on retry).
	for _, item := range effectiveRemoteCLIPlan(req) {
		stepID := "install-cli:" + item.ID
		if req.ResumeCompletedCLIs != nil && req.ResumeCompletedCLIs[item.ID] {
			emit(remoteStep{ID: stepID, Label: item.Label, State: remoteStepDone, Detail: "installed", ClientID: item.ID})
			continue
		}
		emit(remoteStep{ID: stepID, Label: item.Label, State: remoteStepRunning, ClientID: item.ID})
		var st remoteCLIStatus
		var fullLog string
		switch item.Mode {
		case remoteInstallCNMirror:
			st, fullLog, err = installRemoteCLIDirect(ctx, parsed.Target, binary, req.StateDir, item.ID, cliInstallSourceCNMirror)
		case remoteInstallLocalUpload:
			if item.ID == "codex" {
				st, fullLog, err = installRemoteCodexLocalUploadDetailed(ctx, parsed.Target, binary, req.StateDir, probe.OS, probe.Arch)
			} else {
				err = fmt.Errorf("local upload is only available for Codex; use Official or China mirror for %s", item.Name)
				fullLog = err.Error()
			}
		default:
			st, fullLog, err = installRemoteCLIDirect(ctx, parsed.Target, binary, req.StateDir, item.ID, cliInstallSourceOfficial)
		}
		if err != nil {
			if fullLog == "" {
				fullLog = err.Error()
			}
			isNet := classifyRemoteNetworkError(err.Error() + "\n" + fullLog)
			rErr := &remoteSetupError{
				StepID:    stepID,
				ClientID:  item.ID,
				Summary:   err.Error(),
				FullLog:   fullLog,
				IsNetwork: isNet,
				Cause:     err,
			}
			emit(remoteStep{ID: stepID, Label: item.Label, State: remoteStepFailed, Detail: rErr.Summary, ClientID: item.ID, FullLog: rErr.FullLog, IsNetwork: rErr.IsNetwork})
			return w, rErr
		}
		detail := st.Version
		if detail == "" {
			detail = "installed"
		}
		emit(remoteStep{ID: stepID, Label: item.Label, State: remoteStepDone, Detail: detail, ClientID: item.ID})
	}

	return w, nil
}

func validateHerdrRemoteSupportAndUniqueName(ctx context.Context, env []string, name string) error {
	help, err := herdrCommandContext(ctx, env, "machine", "add", "--help").Output()
	if err != nil || !strings.Contains(string(help), "--remote-executable") {
		return errors.New("native remote setup requires the Herdr remote-executable candidate; install the matching Harbor package")
	}
	rows, err := herdrCommandContext(ctx, env, "machine", "list", "--json").Output()
	if err != nil {
		return errors.New("cannot read saved machines")
	}
	var profiles []struct {
		Label string `json:"label"`
	}
	if err := json.Unmarshal(rows, &profiles); err != nil {
		return errors.New("invalid saved machine list")
	}
	for _, p := range profiles {
		if p.Label == name {
			return errors.New("machine name already exists; review or remove that profile before adding another workspace")
		}
	}
	return nil
}

func runRemotePrepare(ctx context.Context, target, binary, state string, native bool) (remoteWorkspace, error) {
	w, _, err := runRemotePrepareDetailed(ctx, target, binary, state, native)
	return w, err
}

func runRemotePrepareDetailed(ctx context.Context, target, binary, state string, native bool) (remoteWorkspace, string, error) {
	remoteArgs := []string{binary, "remote", "prepare"}
	if state != "" {
		remoteArgs = append(remoteArgs, "--state", state)
	}
	if native {
		remoteArgs = append(remoteArgs, "--native")
	}
	prepCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := remoteSSH(prepCtx, target, remoteArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		stderrStr, stdoutStr := stderr.String(), stdout.String()
		fullLog := combineRemoteLogs(stderrStr, stdoutStr)
		if isSSHHostKeyError(stderrStr + "\n" + stdoutStr) {
			msg := sshHostKeyErrorSummary(stderrStr, stdoutStr)
			if msg == "" {
				msg = err.Error()
			}
			cfg := resolveSSHHostKeyConfig(ctx, target)
			hint := sshHostKeyRecoveryHint(target, stderrStr+"\n"+stdoutStr, cfg)
			return remoteWorkspace{}, fullLog, fmt.Errorf("remote preparation failed (SSH host key check): %s\n%s", msg, hint)
		}
		msg := firstDiagnosticLine(stderrStr)
		if msg == "" {
			msg = firstDiagnosticLine(stdoutStr)
		}
		if msg != "" {
			return remoteWorkspace{}, fullLog, fmt.Errorf("remote preparation failed: %s", msg)
		}
		return remoteWorkspace{}, fullLog, fmt.Errorf("remote preparation failed; check SSH access, the installed package and remote onboarding: %w", err)
	}
	var w remoteWorkspace
	if err := json.Unmarshal(stdout.Bytes(), &w); err != nil || w.Version != 1 || !validRemoteID(w.ID) || w.Session != herdrSession || !validRemotePath(w.State) || w.Executable != filepath.Join(w.State, "herdr", "bin", "remote-herdr-"+w.ID) || len(w.Environment) != 0 {
		return remoteWorkspace{}, combineRemoteLogs(stderr.String(), stdout.String()), errors.New("remote returned an invalid workspace description; no machine was saved")
	}
	return w, "", nil
}
