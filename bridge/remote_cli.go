package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const remoteCLIFrameMagic = "AHRCLI1\x00"
const remoteCLIFrameLimit = 1 << 20

func writeRemoteCLIFrame(w io.Writer, channel byte, payload []byte) error {
	header := [5]byte{channel}
	binary.BigEndian.PutUint32(header[1:], uint32(len(payload)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func demuxRemoteOutput(r io.Reader, stdout, stderr io.Writer) (framed bool, rawStdoutBytes int64, err error) {
	var prefix [len(remoteCLIFrameMagic)]byte
	n, err := io.ReadFull(r, prefix[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false, 0, err
	}
	if string(prefix[:n]) != remoteCLIFrameMagic {
		n, err := io.Copy(stdout, io.MultiReader(bytes.NewReader(prefix[:n]), r))
		return false, n, err
	}
	var header [5]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			if err == io.EOF {
				return true, 0, nil
			}
			return true, 0, fmt.Errorf("incomplete frame header: %w", err)
		}
		var target io.Writer
		switch header[0] {
		case '1':
			target = stdout
		case '2':
			target = stderr
		default:
			return true, 0, fmt.Errorf("unknown frame channel %q", header[0])
		}
		length := binary.BigEndian.Uint32(header[1:])
		if length > remoteCLIFrameLimit {
			return true, 0, fmt.Errorf("frame length %d exceeds %d bytes", length, remoteCLIFrameLimit)
		}
		if _, err := io.CopyN(target, r, int64(length)); err != nil {
			return true, 0, fmt.Errorf("incomplete frame payload: %w", err)
		}
	}
}

type remoteExitError struct{ code int }

func (e remoteExitError) Error() string {
	return fmt.Sprintf("remote Harbor exited with status %d", e.code)
}

func isMachineFlag(arg string) bool {
	return arg == "--machine" || strings.HasPrefix(arg, "--machine=")
}

func remoteCLI(args []string) error {
	_, name, inline := strings.Cut(args[0], "=")
	args = args[1:]
	if !inline && len(args) > 0 {
		if isMachineFlag(args[0]) {
			return errors.New("--machine can only be specified once")
		}
		name, args = args[0], args[1:]
	}
	if strings.TrimSpace(name) == "" || strings.HasPrefix(name, "-") {
		return errors.New("--machine requires a saved machine name or ID")
	}
	if len(args) == 0 || args[0] == "" {
		return errors.New("--machine requires a Harbor subcommand")
	}
	if isMachineFlag(args[0]) {
		return errors.New("--machine can only be specified once")
	}
	rewrite, err := validateRemoteCLI(args)
	if err != nil {
		return err
	}
	for _, arg := range args {
		if !utf8.ValidString(arg) {
			return errors.New("remote Harbor arguments must be valid UTF-8")
		}
	}
	ctx := context.Background()
	rows, err := listRemoteMachines(ctx)
	if err != nil {
		return err
	}
	index, err := findRemoteMachine(rows, name)
	if err != nil {
		return err
	}
	machine := rows[index]
	if !machine.Enabled {
		return fmt.Errorf("remote machine %q is disabled", name)
	}
	if !validRemotePath(machine.RemoteExecutable) {
		return fmt.Errorf("remote machine %q has a missing or invalid remote_executable", name)
	}
	target := machine.Target
	if strings.HasPrefix(target, "ssh://") {
		target = strings.TrimSuffix(target, "/")
	}
	_, targetErr := parseSSHTargetInput(target, "")
	if targetErr != nil || strings.ContainsFunc(machine.Target, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return fmt.Errorf("remote machine %q has an invalid SSH target", name)
	}

	payload, err := json.Marshal(args)
	if err != nil {
		return err
	}
	cmd := remoteSSH(ctx, machine.Target, machine.RemoteExecutable, "_harbor-cli", base64.RawURLEncoding.EncodeToString(payload))
	cmd.Args = slices.Insert(cmd.Args, 1, "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4")
	cmd.WaitDelay = 2 * time.Second
	if remoteBackupReadsStdin(args) {
		cmd.Stdin = os.Stdin
	}
	var stdout bytes.Buffer
	var stderr remoteStderr
	var stdoutTarget io.Writer = os.Stdout
	if rewrite {
		stdoutTarget = &stdout
	}
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)
	r, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("SSH to remote machine %q failed: %w", name, err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("SSH to remote machine %q failed: %w", name, err)
	}
	framed, rawStdoutBytes, protocolErr := demuxRemoteOutput(r, stdoutTarget, cmd.Stderr)
	if protocolErr != nil {
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	if protocolErr != nil {
		return fmt.Errorf("remote Harbor protocol error: %w", protocolErr)
	}
	if err != nil {
		_, _ = stdout.WriteTo(os.Stdout)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() == 255 || exit.ExitCode() < 0 {
			return fmt.Errorf("SSH to remote machine %q failed: %w", name, err)
		}
		if !framed && (stderr.unknownRemoteCLI() || (exit.ExitCode() == 2 && len(stderr.tail) == 0 && rawStdoutBytes == 0)) {
			if len(stderr.tail) > 0 && stderr.tail[len(stderr.tail)-1] != '\n' {
				fmt.Fprintln(os.Stderr)
			}
			fmt.Fprintf(os.Stderr, "Upgrade Harbor on remote machine %q to use --machine CLI commands. Herdr commands are available now via herdr --machine %s ...\n", name, shellQuote(name))
		}
		return remoteExitError{code: exit.ExitCode()}
	}
	if rewrite {
		return writeRemotePaneJSON(stdout.Bytes(), machine.ID)
	}
	return nil
}

func findRemoteMachine(rows []remoteMachine, name string) (int, error) {
	if strings.TrimSpace(name) == "" || strings.HasPrefix(name, "-") || strings.ContainsFunc(name, unicode.IsControl) {
		return -1, fmt.Errorf("invalid remote machine name or ID %q", name)
	}
	for i, row := range rows {
		if row.ID == name {
			return i, nil
		}
	}
	index := -1
	for i, row := range rows {
		if row.Label == name {
			if index >= 0 {
				return -1, fmt.Errorf("remote machine label %q is ambiguous; use its ID", name)
			}
			index = i
		}
	}
	if index < 0 {
		return -1, fmt.Errorf("remote machine %q was not found", name)
	}
	return index, nil
}

func validateRemoteCLI(args []string) (rewriteJSON bool, err error) {
	if len(args) == 0 {
		return false, errors.New("a remote Harbor subcommand is required")
	}
	switch args[0] {
	case "new", "create", "resume":
		return remotePaneFlags(args)
	case "magpie":
		if len(args) > 1 && (args[1] == "manage" || args[1] == "web") {
			return false, fmt.Errorf("magpie %s requires an interactive local invocation on the server", args[1])
		}
	case "cli":
		if len(args) > 1 && strings.HasPrefix(args[1], "_") {
			return false, errors.New("internal cli subcommands are unavailable via --machine")
		}
		for _, arg := range args[1:] {
			flag, _, _ := strings.Cut(arg, "=")
			if flag == "--state" || flag == "-state" {
				return false, errors.New("cli --state is unavailable via --machine")
			}
		}
	case "update":
		for _, arg := range args[1:] {
			if flag, _, _ := strings.Cut(arg, "="); flag == "--version" {
				return false, errors.New("version selection is unavailable; ah update uses the current verified release")
			}
		}
	case "backup":
		if len(args) < 2 || !slices.Contains([]string{"init", "status", "now", "run", "snapshots", "replace-rollback"}, args[1]) {
			return false, errors.New("backup init, status, now, snapshots and replace-rollback are available via --machine")
		}
	case "workspace":
		if len(args) < 2 || !slices.Contains([]string{"restore-status", "backup-status", "stop-status", "launch-status"}, args[1]) {
			return false, errors.New("workspace restore-status, backup-status, stop-status and launch-status are available via --machine")
		}
	case "version", "--version", "sessions", "show", "context", "edit", "stop-session",
		"rename", "remove", "route", "verify", "bind", "reassociate", "profiles", "models",
		"accounts", "ext", "extensions", "restore":
	default:
		return false, fmt.Errorf("Harbor subcommand %q is unavailable via --machine", args[0])
	}
	return false, nil
}

// Only these commands can read a repository password from their input.
func remoteBackupReadsStdin(args []string) bool {
	return args[0] == "restore" || args[0] == "backup" && (args[1] == "init" || args[1] == "snapshots")
}

func remotePaneFlags(args []string) (bool, error) {
	var pane, jsonOutput bool
	// Match flag.FlagSet's option boundary and value consumption.
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
			break
		}
		name, value, inline := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		switch name {
		case "pane", "json":
			enabled := true
			if inline {
				var err error
				enabled, err = strconv.ParseBool(value)
				if err != nil {
					return false, fmt.Errorf("invalid --%s value %q", name, value)
				}
			}
			if name == "pane" {
				pane = enabled
			} else {
				jsonOutput = enabled
			}
		case "standalone", "dangerously-skip-permissions", "skip-permissions", "development-query", "no-focus", "wait", "yes":
		default:
			if !inline {
				i++
			}
		}
	}
	if !pane {
		return false, fmt.Errorf("remote %s requires --pane", args[0])
	}
	return jsonOutput, nil
}

type remoteStderr struct {
	mu   sync.Mutex
	tail []byte
}

func (s *remoteStderr) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	const limit = 4096
	size := len(p)
	p = p[max(0, size-limit):]
	keep := min(len(s.tail), limit-len(p))
	copy(s.tail, s.tail[len(s.tail)-keep:])
	s.tail = append(s.tail[:keep], p...)
	return size, nil
}

func (s *remoteStderr) unknownRemoteCLI() bool {
	for line := range strings.SplitSeq(strings.ToLower(string(s.tail)), "\n") {
		if strings.Contains(line, "_harbor-cli") && (strings.Contains(line, "unknown command") ||
			strings.Contains(line, "unrecognized subcommand")) {
			return true
		}
	}
	return false
}

func writeRemotePaneJSON(data []byte, machineID string) error {
	var result map[string]json.RawMessage
	if err := json.Unmarshal(data, &result); err != nil || result == nil {
		return errors.New("remote Harbor protocol error: expected one pane JSON object")
	}
	root, err := bridgeHome()
	if err != nil {
		return err
	}
	herdr := filepath.Join(root, "herdr", "bin", "herdr")
	if info, err := os.Stat(herdr); err != nil || !info.Mode().IsRegular() {
		herdr = ""
	} else if _, err := exec.LookPath(herdr); err != nil {
		herdr = ""
	} else if script, err := os.ReadFile(herdr); err != nil || !bytes.Contains(script, []byte("--machine|--machine=*)")) {
		herdr = ""
	}
	result["machine"], _ = json.Marshal(machineID)
	result["herdr_bin"], _ = json.Marshal(herdr)
	return json.NewEncoder(os.Stdout).Encode(result)
}
