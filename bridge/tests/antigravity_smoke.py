#!/usr/bin/env python3
"""Check the isolated AGY/Herdr/Harbor M1 popup, dual-client switch, Extensions, and recovery path across 4 sizes."""

import argparse
import datetime
import json
import os
import pathlib
import re
import shlex
import shutil
import stat
import subprocess
import tempfile
import time

NATIVE_MAGICS = (
    b"\x7fELF",
    b"\xfe\xed\xfa\xce",
    b"\xce\xfa\xed\xfe",
    b"\xfe\xed\xfa\xcf",
    b"\xcf\xfa\xed\xfe",
    b"\xca\xfe\xba\xbe",
    b"\xbe\xba\xfe\xca",
    b"\xca\xfe\xba\xbf",
    b"\xbf\xba\xfe\xca",
)

DEFAULT_FIXTURE_MARKER = "AGY_FIXTURE_READY"

AGY_RECOVERY_FIXTURE_GO = r'''package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type fixtureControl struct {
	ArgvLog           string `json:"argv_log"`
	HookLog           string `json:"hook_log"`
	StatusLineLog     string `json:"statusline_log"`
	StatusLinePayload string `json:"statusline_payload"`
	Mode              string `json:"mode"`
	ReportID          string `json:"report_id"`
	WaitMS            int    `json:"wait_ms"`
	Marker            string `json:"marker"`
}

func extractSettingsStatusLineCommand(args []string) string {
	for i := 1; i+1 < len(args); i++ {
		if args[i] == "--settings" {
			var parsed struct {
				StatusLine struct {
					Command string `json:"command"`
				} `json:"statusLine"`
			}
			if json.Unmarshal([]byte(args[i+1]), &parsed) == nil {
				return parsed.StatusLine.Command
			}
		}
	}
	return ""
}

func writeJSONAtomic(path string, v any) error {
	if path == "" {
		return nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "--version" {
		fmt.Println("1.5.18")
		return
	}
	if len(os.Args) >= 2 && os.Args[1] == "models" {
		fmt.Println("MODEL            NAME")
		fmt.Println("gemini-3-pro     Gemini 3 Pro")
		fmt.Println("gemini-2.5-flash Gemini 2.5 Flash")
		return
	}
	ctrlPath := os.Getenv("HARBOR_AGY_FIXTURE_CONTROL")
	if ctrlPath == "" {
		ctrlPath = filepath.Join(os.Getenv("HOME"), ".harbor-agy-fixture-control.json")
	}
	var ctrl fixtureControl
	if raw, err := os.ReadFile(ctrlPath); err == nil {
		_ = json.Unmarshal(raw, &ctrl)
	}
	if ctrl.Marker == "" {
		ctrl.Marker = "AGY_FIXTURE_READY"
	}
	if ctrl.ArgvLog != "" {
		_ = writeJSONAtomic(ctrl.ArgvLog, map[string]any{
			"args":      os.Args,
			"pane_id":   os.Getenv("HERDR_PANE_ID"),
			"herdr_env": os.Getenv("HERDR_ENV"),
			"run_token": os.Getenv("AH_SESSION_RUN_TOKEN"),
		})
	}
	fmt.Println(ctrl.Marker)
	if ctrl.StatusLinePayload != "" {
		if slCmd := extractSettingsStatusLineCommand(os.Args); slCmd != "" {
			cmd := exec.Command("/bin/sh", "-c", slCmd)
			cmd.Env = os.Environ()
			cmd.Stdin = strings.NewReader(ctrl.StatusLinePayload)
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			runErr := cmd.Run()
			exitCode := 0
			errText := ""
			if runErr != nil {
				errText = runErr.Error()
				exitCode = 1
				if ee, ok := runErr.(*exec.ExitError); ok {
					exitCode = ee.ExitCode()
				}
			}
			_ = writeJSONAtomic(ctrl.StatusLineLog, map[string]any{
				"command":   slCmd,
				"stdout":    stdout.String(),
				"stderr":    strings.TrimSpace(stderr.String()),
				"error":     errText,
				"exit_code": exitCode,
			})
			if stdout.Len() > 0 {
				fmt.Print(stdout.String())
			}
		}
	}

	switch ctrl.Mode {
	case "none":
		wait := ctrl.WaitMS
		if wait <= 0 {
			wait = 400
		}
		time.Sleep(time.Duration(wait) * time.Millisecond)
		return
	case "same", "other":
		configDir := os.Getenv("ANTIGRAVITY_CLI_CONFIG_DIR")
		if configDir == "" {
			configDir = filepath.Join(os.Getenv("HOME"), ".gemini", "config")
		}
		hooksPath := filepath.Join(configDir, "hooks.json")
		rawHooks, err := os.ReadFile(hooksPath)
		if err != nil {
			_ = writeJSONAtomic(ctrl.HookLog, map[string]any{"error": fmt.Sprintf("read hooks.json: %v", err), "exit_code": 1})
			os.Exit(1)
		}
		var hooks struct {
			Herdr struct {
				PreInvocation []struct {
					Type    string `json:"type"`
					Command string `json:"command"`
				} `json:"PreInvocation"`
			} `json:"herdr"`
		}
		if err := json.Unmarshal(rawHooks, &hooks); err != nil || len(hooks.Herdr.PreInvocation) == 0 || hooks.Herdr.PreInvocation[0].Command == "" {
			_ = writeJSONAtomic(ctrl.HookLog, map[string]any{"error": "missing herdr.PreInvocation hook command", "exit_code": 1})
			os.Exit(1)
		}
		hookCmd := hooks.Herdr.PreInvocation[0].Command
		payload, _ := json.Marshal(map[string]string{"conversationId": ctrl.ReportID})
		cmd := exec.Command("/bin/sh", "-c", hookCmd)
		cmd.Env = os.Environ()
		cmd.Stdin = bytes.NewReader(payload)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		exitCode := 0
		errText := ""
		if runErr != nil {
			errText = runErr.Error()
			exitCode = 1
			if ee, ok := runErr.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			}
		}
		_ = writeJSONAtomic(ctrl.HookLog, map[string]any{
			"command":   hookCmd,
			"report_id": ctrl.ReportID,
			"stdout":    strings.TrimSpace(stdout.String()),
			"stderr":    strings.TrimSpace(stderr.String()),
			"error":     errText,
			"exit_code": exitCode,
		})
		if runErr != nil {
			os.Exit(1)
		}
		wait := ctrl.WaitMS
		if wait <= 0 {
			wait = 1500
		}
		time.Sleep(time.Duration(wait) * time.Millisecond)
		return
	default:
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
		select {
		case <-sigs:
		case <-time.After(60 * time.Second):
		}
	}
}
'''


def compile_native_agy_fixture(out_path: pathlib.Path, work_root: pathlib.Path) -> pathlib.Path:
    go_bin = shutil.which("go")
    if not go_bin:
        raise RuntimeError("go toolchain is required to compile the native AGY recovery fixture")
    with tempfile.TemporaryDirectory(prefix="ha-fixbuild-", dir=work_root) as build_dir:
        src_dir = pathlib.Path(build_dir).resolve()
        src_file = src_dir / "main.go"
        src_file.write_text(AGY_RECOVERY_FIXTURE_GO)
        build_env = os.environ.copy()
        build_env["GOWORK"] = "off"
        if not build_env.get("GOCACHE"):
            cache_dir = src_dir / "gocache"
            cache_dir.mkdir(mode=0o700, exist_ok=True)
            build_env["GOCACHE"] = str(cache_dir)
        subprocess.run(
            [go_bin, "build", "-o", str(out_path), str(src_file)],
            cwd=src_dir,
            env=build_env,
            check=True,
            capture_output=True,
            text=True,
            timeout=60,
        )
    return verify_native_executable(out_path, "compiled recovery agy fixture")


def verify_native_executable(path: pathlib.Path, label: str) -> pathlib.Path:
    resolved = path.resolve(strict=True)
    if not resolved.is_file() or not os.access(resolved, os.X_OK):
        raise RuntimeError(f"{label} is not an executable regular file: {resolved}")
    with resolved.open("rb") as fh:
        magic = fh.read(4)
    if magic not in NATIVE_MAGICS:
        raise RuntimeError(
            f"{label} ({resolved}) is not a native ELF/Mach-O binary (magic={magic!r}); refusing wrapper scripts to protect the daily workspace"
        )
    return resolved


def find_owned_herdr_socket(root: pathlib.Path):
    root_resolved = root.resolve(strict=True)
    for sock in root_resolved.rglob("herdr.sock"):
        try:
            st = sock.lstat()
            if stat.S_ISSOCK(st.st_mode) and str(sock.parent.resolve(strict=True)).startswith(str(root_resolved) + os.sep):
                return sock, (st.st_dev, st.st_ino)
        except OSError:
            continue
    return None, None


def stop_owned_workspace(run_fn, binary: pathlib.Path, root: pathlib.Path, recorded_socket):
    sock_path, sock_id = recorded_socket
    if sock_path is None or sock_id is None or not sock_path.exists():
        return
    try:
        st = sock_path.lstat()
        sock_parent = sock_path.parent.resolve(strict=True)
        root_resolved = root.resolve(strict=True)
    except OSError:
        return
    if not stat.S_ISSOCK(st.st_mode) or (st.st_dev, st.st_ino) != sock_id:
        raise RuntimeError(f"Refusing to stop Herdr socket whose identity changed: {sock_path}")
    if not str(sock_parent).startswith(str(root_resolved) + os.sep):
        raise RuntimeError(f"Refusing to stop unowned Herdr socket outside fixture root: {sock_parent}")
    run_fn(binary, "stop", check=False)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for option in ("binary", "herdr", "agy"):
        parser.add_argument(f"--{option}", required=True, type=pathlib.Path)
    parser.add_argument("--codex", type=pathlib.Path, help="Optional native codex fixture for 4-size dual-client switch & Extensions checks.")
    parser.add_argument(
        "--recovery-fixture",
        type=pathlib.Path,
        help="Optional native AGY fixture executable for E2E recovery launch verification (compiled automatically from Go if omitted).",
    )
    parser.add_argument(
        "--fixture-launch",
        action="store_true",
        help="Verify --agy as a native binary (+ --version) without launching it interactively, using the compiled native Go fixture for pane launches to avoid host macOS Keychain.",
    )
    parser.add_argument("--work-root", default="/tmp", type=pathlib.Path)
    parser.add_argument("--evidence", type=pathlib.Path)
    parser.add_argument(
        "--expect-screen",
        default=None,
        help="Marker expected in the launched AGY pane (default: 'Google OAuth', or 'AGY_FIXTURE_READY' with --fixture-launch).",
    )
    args = parser.parse_args()
    if args.expect_screen is None:
        args.expect_screen = DEFAULT_FIXTURE_MARKER if args.fixture_launch else "Google OAuth"
    verified_binary = verify_native_executable(args.binary, "--binary")
    verified_herdr = verify_native_executable(args.herdr, "--herdr")
    verified_agy = verify_native_executable(args.agy, "--agy")
    verified_codex = verify_native_executable(args.codex, "--codex") if args.codex else None
    verified_recovery = verify_native_executable(args.recovery_fixture, "--recovery-fixture") if args.recovery_fixture else None

    if args.fixture_launch:
        ver = subprocess.run(
            [str(verified_agy), "--version"],
            capture_output=True,
            text=True,
            timeout=10,
            check=True,
        ).stdout.strip()
        print(f"VERIFIED native agy binary {verified_agy} (version {ver}) without interactive Keychain launch", flush=True)

    with tempfile.TemporaryDirectory(prefix="ha-bins-", dir=args.work_root) as tools:
        tools_dir = pathlib.Path(tools).resolve()
        if verified_recovery is None:
            recovery_bin = compile_native_agy_fixture(tools_dir / "agy-recovery-fixture", args.work_root)
        else:
            recovery_bin = tools_dir / "agy-recovery-fixture"
            shutil.copy2(verified_recovery, recovery_bin)
        args.recovery_fixture = recovery_bin

        launch_agy_src = recovery_bin if args.fixture_launch else verified_agy
        for attr, src, name in (
            ("binary", verified_binary, "agent-harbor"),
            ("herdr", verified_herdr, "herdr"),
            ("agy", launch_agy_src, "agy"),
        ):
            copy = tools_dir / name
            if src.resolve() != copy.resolve():
                shutil.copy2(src, copy)
            setattr(args, attr, copy)
        if verified_codex is not None:
            codex_copy = tools_dir / "codex"
            shutil.copy2(verified_codex, codex_copy)
            args.codex = codex_copy

        for width, height in ((160, 45), (100, 30), (80, 24), (60, 24)):
            for prepare in (True, False):
                with tempfile.TemporaryDirectory(prefix="ha-", dir=args.work_root) as scratch:
                    exercise(args, pathlib.Path(scratch).resolve(), width, height, prepare)
            if args.codex is not None:
                with tempfile.TemporaryDirectory(prefix="ha-dual-", dir=args.work_root) as scratch:
                    exercise_dual_client(args, pathlib.Path(scratch).resolve(), width, height)


def make_fixture_env(root: pathlib.Path, binary: pathlib.Path, herdr: pathlib.Path):
    home = root / "home"
    project = root / "project"
    state = root / "state"
    for directory in (binary.parent, home, project, state):
        directory.mkdir(parents=True, mode=0o700, exist_ok=True)
    ownership = state / ".agent-harbor-bridge"
    ownership.write_text("agent-harbor-bridge-state-v1\n")
    ownership.chmod(0o600)
    environment = {
        "PATH": f"{binary.parent}:/usr/bin:/bin",
        "HOME": str(home),
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "LANG": "C.UTF-8",
        "AGENT_HARBOR_HERDR_BIN": str(herdr),
        "AGENT_HARBOR_BRIDGE_HOME": str(state),
    }
    for key, name in (
        ("XDG_CONFIG_HOME", "config"),
        ("XDG_STATE_HOME", "xdgstate"),
        ("XDG_DATA_HOME", "data"),
        ("XDG_CACHE_HOME", "cache"),
        ("XDG_RUNTIME_DIR", "runtime"),
        ("TMPDIR", "tmp"),
    ):
        directory = root / name
        directory.mkdir(mode=0o700, exist_ok=True)
        environment[key] = str(directory)
    return home, project, state, environment


def popup_box_info(screen_text: str):
    lines = screen_text.splitlines()
    top_idx = next((i for i, l in enumerate(lines) if "┌popup" in l and "┐" in l), None)
    if top_idx is None:
        return "", (0, 0)
    top = lines[top_idx]
    left, right = top.index("┌popup") + 1, top.index("┐")
    bot_idx = next(
        (i for i in range(top_idx + 1, len(lines)) if left - 1 < len(lines[i]) and lines[i][left - 1] == "└"),
        len(lines),
    )
    inner = [lines[i][left:right].rstrip(" │█") for i in range(top_idx + 1, bot_idx) if len(lines[i]) >= right]
    return " ".join(" ".join(inner).split()), (right - left, max(0, bot_idx - top_idx - 1))


def exercise(args, root, width, height, prepare):
    binary = root / "bin" / "agent-harbor"
    herdr = root / "bin" / "herdr"
    agy = root / "bin" / "agy"
    socket = root / "tmux"
    home, project, state, environment = make_fixture_env(root, binary, herdr)
    for source, target in ((args.binary, binary), (args.herdr, herdr), (args.agy, agy)):
        target.symlink_to(source.resolve(strict=True))

    def run(*command, check=True, env=None, **kwargs):
        return subprocess.run(
            command,
            env=env or environment,
            cwd=project,
            text=True,
            capture_output=True,
            timeout=20,
            check=check,
            **kwargs,
        )

    tmux_bin = shutil.which("tmux")
    assert tmux_bin, "tmux is required on PATH"

    def tmux(*command, check=True):
        return run(tmux_bin, "-f", "/dev/null", "-S", socket, *command, check=check).stdout

    def capture(color=False):
        return tmux("capture-pane", "-ep" if color else "-p", "-t", "fixture:0.0")

    def key(*keys):
        tmux("send-keys", "-t", "fixture:0.0", *keys)
        time.sleep(0.25)

    def wait(predicate, label):
        deadline = time.monotonic() + 45
        while time.monotonic() < deadline:
            if predicate():
                return
            time.sleep(0.2)
        raise RuntimeError(f"{label} was not observed at {width}x{height}\n{capture()}")

    def snapshot(label):
        if args.evidence is not None:
            args.evidence.mkdir(parents=True, exist_ok=True)
            name = f"{label}-{'prepare' if prepare else 'skip'}-{width}.ansi"
            (args.evidence / name).write_text(capture(color=True))

    def records():
        filename = state / "sessions.json"
        return json.loads(filename.read_text()) if filename.exists() else []

    wrapper = state / "herdr" / "bin" / "herdr"

    def panes():
        return json.loads(run(wrapper, "pane", "list").stdout)["result"]["panes"]

    def query_plan():
        reference = {
            "source": "herdr:antigravity_cli",
            "agent": "agy",
            "kind": "id",
            "value": "harbor-synthetic-reference",
        }
        output = run(herdr, "agent", "resume-command", input=json.dumps(reference)).stdout
        assert json.loads(output) == {
            "version": 1,
            "kind": "agy",
            "argv": ["agy", "--conversation", reference["value"]],
        }

    recorded_socket = (None, None)
    assert shutil.which("codex", path=environment["PATH"]) is None, "fixture needs an agy-only PATH"
    try:
        tmux(
            "new-session",
            "-d",
            "-s",
            "fixture",
            "-x",
            str(width),
            "-y",
            str(height),
            "-c",
            str(project),
            f"exec {shlex.quote(str(binary))}",
        )
        wait(
            lambda: wrapper.exists()
            and find_owned_herdr_socket(root)[0] is not None
            and run(wrapper, "pane", "list", check=False).returncode == 0,
            "agy-only Harbor startup",
        )
        recorded_socket = find_owned_herdr_socket(root)
        key("C-b", "a")
        wait(lambda: "Search sessions" in capture(), "Sessions popup")
        before = {pane["pane_id"] for pane in panes()}

        if args.fixture_launch and prepare:
            # M4 Tier-1: Accounts empty state & zero-running-panes guided switch handoff.
            key("a")
            wait(
                lambda: "Harbor · Accounts" in capture()
                and "Antigravity" in capture()
                and "No login" in popup_box_info(capture())[0]
                and "/usage" in popup_box_info(capture())[0]
                and "Switch account" in popup_box_info(capture())[0],
                "M4 Accounts empty state",
            )
            empty_box = popup_box_info(capture())[0]
            assert "Antigravity Not supported" not in empty_box, f"Antigravity still Not supported: {empty_box}"
            snapshot("m4-accounts-empty")
            key("s")
            wait(
                lambda: "Switch Antigravity account" in popup_box_info(capture())[0]
                and "None running" in popup_box_info(capture())[0]
                and "/logout" in popup_box_info(capture())[0],
                "M4 Accounts guided switch (none running)",
            )
            guide_box = popup_box_info(capture())[0]
            assert "cannot intercept external /logout" in guide_box or "external /logout" in guide_box, (
                f"M4 guided switch missing honest external /logout note: {guide_box}"
            )
            snapshot("m4-accounts-switch")
            key("Escape")
            wait(lambda: "Harbor · Accounts" in capture() and "Antigravity" in capture(), "M4 return from switch guide to Accounts")
            key("Escape")
            wait(lambda: "Search sessions" in capture(), "M4 return from Accounts to Sessions")

        key("n")
        wait(
            lambda: "New session" in capture()
            and "Antigravity" in capture()
            and "external account switches outside Harbor cannot be verified" in popup_box_info(capture())[0],
            "agy as default client with shared Keychain disclosure",
        )
        _, popup_size = popup_box_info(capture())
        snapshot("new")
        extra_dir = root / "extra-dir"
        extra_dir.mkdir(mode=0o700, exist_ok=True)
        m3_launch_argv = root / "m3-launch-argv.json"
        if args.fixture_launch and prepare:
            # M3: Open New session -> Options, make draft edits, press Esc (Cancel) -> must keep Inherited!
            for _ in range(8):
                focused_options = [
                    l for l in capture().splitlines()
                    if "Options" in l and ("│ › " in l or "│ > " in l)
                ]
                if focused_options:
                    break
                key("j")
            key("Enter")
            wait(
                lambda: "New session" in capture()
                and "Options" in capture()
                and "Execution" in capture()
                and "Workspace" in capture(),
                "M3 AGY Options screen opened",
            )
            # Wait for async `agy models` to populate.
            wait(
                lambda: "Loading models" not in capture(),
                "M3 agy models loaded",
            )
            # Edit Effort via quick-cycle, then Cancel (Esc) -> must NOT apply or save draft memory.
            key("j")  # Effort
            key("l")  # low
            key("Escape")
            wait(
                lambda: "New session" in capture()
                and "Inherited" in popup_box_info(capture())[0],
                "M3 Cancel left Options Inherited",
            )
            # Reopen Options, set Model=gemini-3-pro, Effort=high, Mode=plan, Sandbox=On, Additional dir=extra_dir.
            key("Enter")
            wait(
                lambda: "Options" in capture()
                and "Execution" in capture()
                and "Loading models" not in capture(),
                "M3 AGY Options reopened",
            )
            key("Enter")  # open Model choices
            wait(lambda: "gemini-3-pro" in capture(), "M3 Model choices loaded from agy models")
            key("j")  # gemini-3-pro
            key("Enter")
            key("j")  # Effort
            key("l")  # low
            key("l")  # medium
            key("l")  # high
            key("j")  # Mode
            key("l")  # accept-edits
            key("l")  # auto
            key("l")  # plan
            key("j")  # Sandbox
            key("l")  # On
            key("j")  # Additional dirs
            key("Enter")
            wait(lambda: "Add directory" in capture(), "M3 Additional dirs editor")
            key("n")
            wait(lambda: "/absolute/directory" in capture() or "Accept field" in capture(), "M3 path entry")
            tmux("send-keys", "-t", "fixture:0.0", "-l", str(extra_dir))
            time.sleep(0.2)
            key("Enter")
            wait(lambda: "Remove selected" in capture(), "M3 added extra dir")
            key("Enter")  # Done dirs
            wait(lambda: "Apply" in capture() and "Sandbox" in capture(), "M3 back to Options overview")
            snapshot("m3-options-new")
            key("C-s")  # Apply
            wait(
                lambda: "New session" in capture()
                and "gemini-3-pro" in popup_box_info(capture())[0],
                "M3 Options applied to New session form",
            )
            # Verify Profile draft memory persisted (LastAGYOptions in profiles.json) and settings.json untouched.
            profs = json.loads((state / "profiles.json").read_text())["profiles"]
            agy_clients = [c for p in profs for c in p.get("clients", []) if c.get("client") == "agy"]
            assert agy_clients and agy_clients[0].get("last_agy_options", {}).get("model") == "gemini-3-pro", (
                f"M3 draft memory not persisted in profiles.json: {profs}"
            )
        key("C-s")
        wait(lambda: "Conversation recovery" in capture(), "explicit setup choice")
        snapshot("setup")
        key("Escape")
        wait(lambda: "New session" in capture(), "cancel returns to draft")
        config = home / ".gemini" / "config" / "hooks.json"
        assert records() == [] and {pane["pane_id"] for pane in panes()} == before
        assert not config.exists(), "cancelling setup modified client hooks"
        key("C-s")
        wait(lambda: "Conversation recovery" in capture(), "reopened setup")
        sl_log = root / "m2-statusline.json"
        if args.fixture_launch and prepare:
            m2_payload = json.dumps(
                {
                    "conversation_id": "conv-m2-live-1",
                    "conversation_title": "M2 StatusLine Demo",
                    "transcript_path": "/tmp/forbidden-transcript.jsonl",
                    "oauth_token": "ya29.FORBIDDEN_SECRET",
                    "version": "1.5.18",
                    "product": "antigravity",
                    "agent_state": "idle",
                    "cycle_mode": "auto",
                    "email": "demo@example.com",
                    "plan_tier": "Google AI Ultra",
                    "model": {"id": "Gemini 4 Neon (High)", "display_name": "Gemini 4 Neon (High)", "effort": "high"},
                    "context_window": {
                        "used_percentage": 42.4,
                        "context_window_size": 1048576,
                        "current_usage": {
                            "input_tokens": 200,
                            "cache_read_input_tokens": 800,
                            "cache_creation_input_tokens": 0,
                        },
                    },
                    "quota": {
                        "3p-5h": {"remaining_fraction": 1.0, "reset_time": "1970-01-01T00:00:00Z", "reset_in_seconds": 0},
                        "3p-weekly": {"remaining_fraction": 1.0, "reset_time": "1970-01-01T00:00:00Z", "reset_in_seconds": 0},
                        "gemini-5h": {"remaining_fraction": 0.9562347, "reset_in_seconds": 14929},
                        "gemini-weekly": {"remaining_fraction": 0.92313814, "reset_in_seconds": 544205},
                        "enterprise-credits": {"remaining_amount": 320, "unit": "credits"},
                    },
                }
            )
            (home / ".harbor-agy-fixture-control.json").write_text(
                json.dumps(
                    {
                        "argv_log": str(m3_launch_argv),
                        "statusline_log": str(sl_log),
                        "statusline_payload": m2_payload,
                        "marker": args.expect_screen,
                    }
                )
            )
        key("y" if prepare else "s")
        wait(lambda: args.expect_screen in capture(), "launched agy screen")
        saved, = records()
        assert saved["cli"] == saved["profile"]["client"] == "agy" and saved["mode"] == "local"
        assert saved["working_directory"] == str(project) and saved["agy_environment"]["executable"] == str(agy)
        assert saved.get("recovery_setup_skipped", False) != prepare and not saved.get("conversation")
        assert config.exists() == prepare, "unexpected modification of the shared hook configuration"
        assert not (home / ".gemini" / "antigravity-cli" / "settings.json").exists(), "global AGY settings.json was created by --settings injection"
        if args.fixture_launch and prepare:
            wait(lambda: m3_launch_argv.exists(), "M3 launch argv log")
            launch_argv = json.loads(m3_launch_argv.read_text())["args"]
            assert launch_argv[1] == "--settings" and launch_argv[3:] == [
                "--model", "gemini-3-pro",
                "--effort", "high",
                "--mode", "plan",
                "--sandbox",
                "--add-dir", str(extra_dir),
            ], f"M3 launch argv mismatch: {launch_argv}"
        if prepare:
            registered = json.loads(config.read_text())["herdr"]["PreInvocation"]
            assert len(registered) == 1 and "herdr-agent-state.sh" in registered[0]["command"]
        snapshot("launched")
        if args.fixture_launch and prepare:
            wait(lambda: sl_log.exists(), "M2 statusLine execution log")
            sl_data = json.loads(sl_log.read_text())
            assert sl_data["exit_code"] == 0, f"M2 statusLine command failed: {sl_data}"
            sl_plain = re.sub(r"\x1b\[[0-9;]*m", "", sl_data["stdout"])
            for want in ("Gemini 4 Neon (High)", "Ctx 42% (1.0M)", "Cache 80%", "Gemini 5h 96% 7d 92%", "320 credits"):
                assert want in sl_plain, f"M2 statusLine stdout missing {want!r}: {sl_data}"
            assert "\x1b[32m96%\x1b[0m" in sl_data["stdout"] and "\x1b[32m92%\x1b[0m" in sl_data["stdout"], f"M2 statusLine missing green tier color: {sl_data}"
            assert "320%" not in sl_plain, f"M2 statusLine coerced remaining_amount to %: {sl_data}"
            assert "Claude/GPT" not in sl_plain, f"M2 statusLine should prioritize active Gemini group: {sl_data}"
            snap_files = list((state / "runtime" / "agy-statusline").rglob("*.json"))
            assert len(snap_files) == 1, f"expected 1 M2 snapshot file, got {snap_files}"
            snap_file = snap_files[0]
            assert (snap_file.stat().st_mode & 0o777) == 0o600, f"snapshot mode not 0600: {oct(snap_file.stat().st_mode)}"
            snap_text = snap_file.read_text()
            for forbidden in ("forbidden-transcript", "FORBIDDEN_SECRET", "oauth_token", "transcript_path"):
                assert forbidden not in snap_text, f"snapshot leaked forbidden token {forbidden!r}: {snap_text}"
            # Wait for auto-title sync via verified foreground run (without supplying recovery identity).
            wait(lambda: records()[0].get("name") == "M2 StatusLine Demo", "M2 auto-title sync")
            synced_rec = records()[0]
            assert not synced_rec.get("conversation") and synced_rec.get("recovery") in ("needs_id", "needs_review"), (
                f"M2 auto-title unexpectedly supplied recovery identity: {synced_rec}"
            )
            # Open Sessions popup and verify wide preview + Details across all 4 sizes.
            key("C-b", "a")
            wait(
                lambda: "Search sessions" in capture() and "M2 StatusLine" in popup_box_info(capture())[0],
                "Sessions popup with M2 auto-synced title",
            )
            if width >= 160:
                wait(
                    lambda: all(
                        tok in popup_box_info(capture())[0]
                        for tok in ("Gemini 4 Neon (High)", "Ctx 42%", "Cache 80%", "Gemini 5h 96% 7d 92%", "320 credits")
                    ),
                    "M2 wide right-pane preview telemetry",
                )
            snapshot("m2-sessions")
            key("i")
            wait(lambda: "Session details" in popup_box_info(capture())[0], "M2 Details opened")
            seen_details = []
            for _ in range(30):
                box = popup_box_info(capture())[0]
                seen_details.append(box)
                if "ANTIGRAVITY STATUS" in box and "42.4%" in box and "96%" in box and "92%" in box:
                    break
                key("Down")
            wait(
                lambda: "ANTIGRAVITY STATUS" in popup_box_info(capture())[0]
                and "42.4%" in popup_box_info(capture())[0]
                and "96%" in popup_box_info(capture())[0]
                and "92%" in popup_box_info(capture())[0],
                "M2 Details showing ANTIGRAVITY STATUS",
            )
            snapshot("m2-details")
            for _ in range(12):
                box = popup_box_info(capture())[0]
                seen_details.append(box)
                if "320 credits" in box and "Quota available" in box:
                    break
                key("Down")
            details_joined = "\n".join(seen_details)
            for want in ("ANTIGRAVITY STATUS", "42.4%", "96%", "92%", "100%", "Quota available", "320 credits"):
                assert want in details_joined, f"M2 Details missing {want!r} across scroll:\n{details_joined}"
            assert "Jan 1" not in details_joined, f"M2 Details leaked epoch-zero reset date:\n{details_joined}"
            key("Escape")
            wait(lambda: "Search sessions" in capture(), "return from M2 Details to Sessions")
            # M4 Tier-1: Accounts populated passive snapshot (4 real model-group buckets + remaining_amount + reset) + Details + live switch guard.
            key("a")
            wait(
                lambda: "Harbor · Accounts" in capture()
                and "demo@example" in popup_box_info(capture())[0]
                and "Gemini" in popup_box_info(capture())[0]
                and "96%" in popup_box_info(capture())[0]
                and "92%" in popup_box_info(capture())[0]
                and "100%" in popup_box_info(capture())[0]
                and "320 credits" in popup_box_info(capture())[0],
                "M4 Accounts populated passive snapshot",
            )
            pop_box = popup_box_info(capture())[0]
            assert "320%" not in pop_box, f"M4 Accounts coerced remaining_amount to %: {pop_box}"
            assert "Jan 1" not in pop_box and "1970" not in pop_box, f"M4 Accounts leaked epoch-zero reset date: {pop_box}"
            assert "Claude & GPT" in pop_box, f"M4 Accounts missing Claude & GPT group: {pop_box}"
            assert "ultra" in pop_box, f"M4 Accounts missing short plan label ultra: {pop_box}"
            assert "5h left" in pop_box and "7d left" in pop_box, f"M4 Accounts missing 5h/7d headers at {width}x{height}: {pop_box}"
            if width >= 100:
                assert "OS Keychain · single login" in pop_box, f"M4 Accounts missing OS Keychain · single login at {width}x{height}: {pop_box}"
            else:
                assert "Keychain · single" in pop_box, f"M4 Accounts missing Keychain · single at {width}x{height}: {pop_box}"
            snapshot("m4-accounts-populated")
            key("Enter")
            wait(
                lambda: "Antigravity account details" in popup_box_info(capture())[0]
                and "demo@example.com" in popup_box_info(capture())[0]
                and "zero Google API requests" in popup_box_info(capture())[0],
                "M4 Antigravity account details",
            )
            snapshot("m4-accounts-detail")
            key("Escape")
            wait(lambda: "Harbor · Accounts" in capture() and "demo@example" in popup_box_info(capture())[0], "return from M4 details to Accounts")
            # Live managed AGY pane switch guard check against real Herdr agent.list activity.
            key("s")
            wait(
                lambda: "Switch Antigravity account" in popup_box_info(capture())[0]
                or "Waiting to switch Antigravity account" in popup_box_info(capture())[0]
                or "Antigravity account switch was not started" in popup_box_info(capture())[0],
                "M4 live managed AGY pane switch guard response",
            )
            snapshot("m4-accounts-guard")
            key("Escape")
            wait(lambda: "Harbor · Accounts" in capture(), "return from M4 switch guard to Accounts")
            key("Escape")
            wait(lambda: "Search sessions" in capture(), "return from M4 Accounts to Sessions")
            key("Escape")
            time.sleep(0.25)
        query_plan()
        if prepare:
            for pane in panes():
                if pane["pane_id"] not in before:
                    run(wrapper, "pane", "close", pane["pane_id"], check=False)
            wait(
                lambda: {pane["pane_id"] for pane in panes()} == before,
                "launched agy fixture pane exit",
            )
            time.sleep(0.3)
            saved_list = records()
            rec = saved_list[0]
            conv_id = "harbor-synthetic-conv-1"
            now_iso = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=1)).strftime("%Y-%m-%dT%H:%M:%SZ")
            rec["version"] = 3
            rec["process_group"] = 0
            rec["herdr_pane"] = ""
            rec["herdr_socket"] = ""
            rec["last_exit_at"] = now_iso
            rec["recovery"] = "ready"
            rec["conversation_id_source"] = "herdr-hook"
            rec["conversation"] = {
                "reference": {
                    "source": "herdr:antigravity_cli",
                    "agent": "agy",
                    "kind": "id",
                    "value": conv_id,
                },
                "provenance": "herdr-pane-observation",
                "observed_at": now_iso,
                "pane": "pane-1",
                "socket_identity": "fixture-sock",
                "run_token": rec.get("run_token", "run-1"),
                "status": "observed",
            }
            (state / "sessions.json").write_text(json.dumps(saved_list))
            # Point bin/agy to the verified native Go recovery fixture (upgrade-safe replacement)
            # so recovery launches record exact os.Args and invoke the real installed PreInvocation hook.
            agy.unlink()
            agy.symlink_to(args.recovery_fixture.resolve(strict=True))
            control_file = home / ".harbor-agy-fixture-control.json"
            recovery_logs = root / "recovery-logs"
            recovery_logs.mkdir(mode=0o700, exist_ok=True)

            def write_control(payload):
                control_file.write_text(json.dumps(payload))

            def wait_recovery_exit(prev_token, argv_log: pathlib.Path, hook_log: pathlib.Path = None, label: str = "recovery run"):
                wait(
                    lambda: argv_log.exists()
                    and (hook_log is None or hook_log.exists())
                    and {pane["pane_id"] for pane in panes()} == before
                    and len(records()) == 1
                    and records()[0].get("process_group", 0) == 0
                    and records()[0].get("run_token", "") not in ("", prev_token)
                    and records()[0].get("last_exit_code") == 0,
                    label,
                )
                argv_data = json.loads(argv_log.read_text())
                hook_data = json.loads(hook_log.read_text()) if hook_log is not None else None
                return argv_data, hook_data, records()[0]

            def assert_agy_resume_argv(argv_data, expected_conv_id, label, expected_opts=None):
                argv = argv_data["args"]
                assert os.path.basename(argv[0]) == "agy", f"{label} wrong binary: {argv}"
                want_tail = list(expected_opts or []) + ["--conversation", expected_conv_id]
                assert len(argv) == 3 + len(want_tail) and argv[1] == "--settings" and argv[3:] == want_tail, (
                    f"{label} received wrong argv: {argv_data} (want tail {want_tail})"
                )
                settings_obj = json.loads(argv[2])
                sl = settings_obj.get("statusLine", {})
                assert sl.get("type") == "command" and sl.get("enabled") is True and "_agy-statusline" in sl.get("command", ""), (
                    f"{label} invalid --settings statusLine: {settings_obj}"
                )

            expected_resume_opts = []
            if args.fixture_launch:
                # M3: On confirmed-stopped AGY session, open Details (`i`), verify SAVED LAUNCH OVERRIDES vs ANTIGRAVITY STATUS,
                # press `o` to edit next-launch options (change Effort high->max, Sandbox On->Inherited), save, and return.
                key("C-b", "a")
                wait(lambda: "Search sessions" in capture(), "Sessions popup for stopped AGY options edit")
                key("i")
                wait(
                    lambda: "Session details" in capture()
                    and "Antigravity options" in capture(),
                    "Stopped AGY Details showing `o Antigravity options`",
                )
                for _ in range(15):
                    box = popup_box_info(capture())[0]
                    if "SAVED LAUNCH OVERRIDES" in box and "gemini-3-pro" in box:
                        break
                    key("Down")
                wait(
                    lambda: "SAVED LAUNCH OVERRIDES" in popup_box_info(capture())[0]
                    and "gemini-3-pro" in popup_box_info(capture())[0],
                    "Details showing SAVED LAUNCH OVERRIDES",
                )
                snapshot("m3-details-overrides")
                key("o")
                wait(
                    lambda: "Session details" in capture()
                    and "Execution" in capture()
                    and "Workspace" in capture(),
                    "Stopped session AGY options editor opened via o",
                )
                key("j")  # Effort (currently high)
                key("l")  # xhigh
                key("l")  # max
                key("j")  # Mode (currently plan)
                key("j")  # Sandbox (currently On)
                key("l")  # Inherited
                snapshot("m3-options-stopped")
                key("C-s")  # Save
                wait(
                    lambda: "Session details" in capture()
                    and "Antigravity options saved for the next launch." in popup_box_info(capture())[0],
                    "Stopped session AGY options saved",
                )
                key("Escape")
                wait(lambda: "Search sessions" in capture(), "return to Sessions after stopped options save")
                key("C-c")
                wait(lambda: "Search sessions" not in capture(), "close popup after stopped options save")
                time.sleep(0.25)
                expected_resume_opts = [
                    "--model", "gemini-3-pro",
                    "--effort", "max",
                    "--mode", "plan",
                    "--add-dir", str(extra_dir),
                ]

            # Branch A: Press Enter on Resume conversation -> exact argv handoff + NO PreInvocation report
            # -> Harbor must NOT claim confirmed recovery (stays unconfirmed/needs_review) and preserves <saved-ID>.
            branch_a_argv = recovery_logs / "branch-a-argv.json"
            write_control({"mode": "none", "argv_log": str(branch_a_argv), "wait_ms": 400})
            prev_token = rec.get("run_token", "")

            key("C-b", "a")
            wait(lambda: "Search sessions" in capture(), "Sessions popup for recovery")
            key("Enter")
            wait(
                lambda: "Resume conversation" in capture()
                and "Command" in capture()
                and "agy --convers" in capture()
                and (not args.fixture_launch or ("Saved overrides" in capture() and "Last observed" in capture())),
                "AGY recovery confirmation with exact command and separated overrides/observed",
            )
            if "Shared OS Keychain login" not in capture():
                for _ in range(4):
                    key("Down")
                    if "Shared OS Keychain login" in capture():
                        break
            wait(
                lambda: "Shared OS Keychain login" in capture(),
                "AGY recovery confirmation showing Shared OS Keychain login disclosure",
            )
            snapshot("recovery-confirm")
            key("i")

            def details_has_command():
                box_text, _ = popup_box_info(capture())
                compact = "".join(ch for ch in box_text if ch not in " \t\r\n")
                return "Back to decision" in box_text and f"agy--conversation{conv_id}" in compact

            wait(details_has_command, "AGY recovery details showing full exact command")
            key("Escape")
            wait(lambda: "Resume conversation" in capture(), "return from details to confirm")
            time.sleep(0.25)
            key("Enter")
            argv_a, _, rec_a = wait_recovery_exit(prev_token, branch_a_argv, label="Branch A (no PreInvocation report) exit")
            assert_agy_resume_argv(argv_a, conv_id, "Branch A", expected_resume_opts)
            assert argv_a.get("herdr_env") == "1" and argv_a.get("pane_id"), f"Branch A missing Herdr context: {argv_a}"
            assert rec_a.get("recovery") == "needs_review", f"Branch A unexpectedly confirmed recovery: {rec_a}"
            assert rec_a["conversation"]["reference"]["value"] == conv_id, f"Branch A lost saved conversation ID: {rec_a}"
            assert rec_a["conversation"]["status"] != "observed", f"Branch A marked unconfirmed run as observed: {rec_a}"
            assert "PreInvocation" in rec_a.get("identity_warning", ""), f"Branch A missing PreInvocation warning: {rec_a}"

            # Branch B: Press Enter on Resume conversation -> fixture runs REAL installed PreInvocation hook with <saved-ID>
            # -> Harbor confirms recovery ready with <saved-ID> in the new run.
            branch_b_argv = recovery_logs / "branch-b-argv.json"
            branch_b_hook = recovery_logs / "branch-b-hook.json"
            write_control(
                {
                    "mode": "same",
                    "report_id": conv_id,
                    "argv_log": str(branch_b_argv),
                    "hook_log": str(branch_b_hook),
                    "wait_ms": 1500,
                }
            )
            key("C-b", "a")
            wait(
                lambda: "Search sessions" in capture() and "Review" in popup_box_info(capture())[0],
                "Sessions popup showing Review after Branch A",
            )
            key("Enter")
            wait(
                lambda: "Resume conversation" in capture()
                and "agy --convers" in capture(),
                "AGY recovery confirmation for Branch B",
            )
            time.sleep(0.25)
            key("Enter")
            argv_b, hook_b, rec_b = wait_recovery_exit(
                rec_a["run_token"], branch_b_argv, branch_b_hook, label="Branch B (same-ID PreInvocation report) exit"
            )
            assert_agy_resume_argv(argv_b, conv_id, "Branch B", expected_resume_opts)
            assert hook_b["exit_code"] == 0 and hook_b["stdout"] == "{}" and "herdr-agent-state.sh" in hook_b["command"], (
                f"Branch B real PreInvocation hook failed: {hook_b}"
            )
            assert rec_b.get("recovery") == "ready", f"Branch B did not confirm recovery ready: {rec_b}"
            assert rec_b["conversation"]["status"] == "observed", f"Branch B status not observed: {rec_b}"
            assert rec_b["conversation"]["reference"]["value"] == conv_id, f"Branch B lost saved ID: {rec_b}"
            assert rec_b["conversation"]["run_token"] == rec_b["run_token"], f"Branch B run token mismatch: {rec_b}"
            assert rec_b.get("identity_warning", "") == "", f"Branch B left unexpected warning: {rec_b}"

            # Branch C: Press Enter on Resume conversation -> fixture runs REAL installed PreInvocation hook with <other-ID>
            # -> Harbor preserves original <saved-ID> without overwriting and enters explicit conflict state.
            other_id = "harbor-synthetic-conv-other-2"
            branch_c_argv = recovery_logs / "branch-c-argv.json"
            branch_c_hook = recovery_logs / "branch-c-hook.json"
            write_control(
                {
                    "mode": "other",
                    "report_id": other_id,
                    "argv_log": str(branch_c_argv),
                    "hook_log": str(branch_c_hook),
                    "wait_ms": 1500,
                }
            )
            key("C-b", "a")
            wait(
                lambda: "Search sessions" in capture() and "Conflict" not in popup_box_info(capture())[0],
                "Sessions popup ready before Branch C",
            )
            key("Enter")
            wait(
                lambda: "Resume conversation" in capture()
                and "agy --convers" in capture(),
                "AGY recovery confirmation for Branch C",
            )
            time.sleep(0.25)
            key("Enter")
            argv_c, hook_c, rec_c = wait_recovery_exit(
                rec_b["run_token"], branch_c_argv, branch_c_hook, label="Branch C (other-ID PreInvocation conflict) exit"
            )
            assert_agy_resume_argv(argv_c, conv_id, "Branch C", expected_resume_opts)
            assert hook_c["exit_code"] == 0 and hook_c["stdout"] == "{}" and "herdr-agent-state.sh" in hook_c["command"], (
                f"Branch C real PreInvocation hook failed: {hook_c}"
            )
            assert rec_c.get("recovery") == "needs_review", f"Branch C did not enter needs_review: {rec_c}"
            assert rec_c["conversation"]["status"] == "conflict", f"Branch C did not enter conflict status: {rec_c}"
            assert rec_c["conversation"]["reference"]["value"] == conv_id, f"Branch C overwrote original saved ID: {rec_c}"
            assert rec_c["conversation"].get("observed_reference", {}).get("value") == other_id, (
                f"Branch C missing conflicting observed_reference: {rec_c}"
            )
            key("C-b", "a")
            wait(
                lambda: "Search sessions" in capture() and "Conflict" in popup_box_info(capture())[0],
                "Sessions popup showing Conflict after Branch C",
            )
            key("Enter")
            wait(
                lambda: "Choose recovery target" in capture()
                and "Originally saved" in capture()
                and "Last reported" in capture(),
                "AGY conflict chooser showing Originally saved and Last reported",
            )
            snapshot("recovery-conflict")
            key("Escape")
            wait(lambda: "Search sessions" in capture(), "return to Sessions from conflict chooser")
            key("Escape")
        print(
            f"PASS AGY-only workspace, Cancel, {'Prepare + E2E Recovery (none/same/conflict)' if prepare else 'Skip'}, native launch, no inferred identity: {width}x{height} (popup {popup_size[0]}x{popup_size[1]})",
            flush=True,
        )
    finally:
        try:
            stop_owned_workspace(run, binary, root, recorded_socket)
        finally:
            tmux("kill-server", check=False)


def exercise_dual_client(args, root, width, height):
    binary = root / "bin" / "agent-harbor"
    herdr = root / "bin" / "herdr"
    agy = root / "bin" / "agy"
    codex = root / "bin" / "codex"
    socket = root / "tmux"
    home, project, state, environment = make_fixture_env(root, binary, herdr)
    for source, target in ((args.binary, binary), (args.herdr, herdr), (args.agy, agy), (args.codex, codex)):
        target.symlink_to(source.resolve(strict=True))

    def run(*command, check=True, env=None, **kwargs):
        return subprocess.run(
            command,
            env=env or environment,
            cwd=project,
            text=True,
            capture_output=True,
            timeout=20,
            check=check,
            **kwargs,
        )

    tmux_bin = shutil.which("tmux")
    assert tmux_bin, "tmux is required on PATH"

    def tmux(*command, check=True):
        return run(tmux_bin, "-f", "/dev/null", "-S", socket, *command, check=check).stdout

    def capture(color=False):
        return tmux("capture-pane", "-ep" if color else "-p", "-t", "dual:0.0")

    def key(*keys):
        tmux("send-keys", "-t", "dual:0.0", *keys)
        time.sleep(0.25)

    def wait(predicate, label):
        deadline = time.monotonic() + 45
        while time.monotonic() < deadline:
            if predicate():
                return
            time.sleep(0.2)
        raise RuntimeError(f"{label} was not observed at {width}x{height}\n{capture()}")

    def snapshot(label):
        if args.evidence is not None:
            args.evidence.mkdir(parents=True, exist_ok=True)
            (args.evidence / f"{label}-{width}.ansi").write_text(capture(color=True))

    recorded_socket = (None, None)
    wrapper = state / "herdr" / "bin" / "herdr"
    try:
        tmux(
            "new-session",
            "-d",
            "-s",
            "dual",
            "-x",
            str(width),
            "-y",
            str(height),
            "-c",
            str(project),
            f"exec {shlex.quote(str(binary))}",
        )
        wait(
            lambda: wrapper.exists()
            and find_owned_herdr_socket(root)[0] is not None
            and run(wrapper, "pane", "list", check=False).returncode == 0,
            "dual-client Harbor startup",
        )
        recorded_socket = find_owned_herdr_socket(root)
        key("C-b", "a")
        wait(lambda: "Search sessions" in capture(), "dual-client Sessions popup")

        # Create a second Codex Profile ("B") and select it ("Profile: B" fits without ellipsis even at 41-col 80x24).
        key("p")
        wait(lambda: "Harbor · Profiles" in capture(), "Profiles page")
        key("n")
        wait(lambda: "Create isolated Profile" in capture(), "Create Profile page")
        key("B")
        key("Enter")
        wait(lambda: "B · isolated" in capture() and "Harbor · Profiles" in capture(), "Profile B created")
        for _ in range(5):
            box = popup_box_info(capture())[0]
            if "> B ·" in box or "› B ·" in box:
                break
            key("j")
        key("Enter")
        wait(lambda: "Search sessions" in capture(), "selected Profile B")

        # Open New session -> switch Client Codex -> Antigravity CLI -> Codex, verify Profile B is preserved.
        key("n")
        wait(lambda: "New session" in capture() and "Profile: B" in popup_box_info(capture())[0], "New session on Profile B")
        key("j")  # Client field
        key("Enter")
        wait(lambda: "Choose client" in popup_box_info(capture())[0], "Client selector")
        key("/")
        key("antigravity")
        key("Enter")
        wait(lambda: "antigravity-cli" in popup_box_info(capture())[0], "filtered to antigravity-cli")
        key("Enter")
        wait(
            lambda: "New session" in capture()
            and "Antigravity CLI" in popup_box_info(capture())[0]
            and "external account switches" in popup_box_info(capture())[0],
            "switched to Antigravity CLI",
        )
        # Switch back to Codex -> must restore Profile B (not Default!).
        key("Enter")
        wait(lambda: "Choose client" in popup_box_info(capture())[0], "Client selector back to Codex")
        key("/")
        key("codex")
        key("Enter")
        wait(lambda: "Codex" in popup_box_info(capture())[0], "filtered to Codex")
        key("Enter")
        wait(
            lambda: "New session" in capture()
            and "Profile: B" in popup_box_info(capture())[0]
            and "codex" in popup_box_info(capture())[0].lower(),
            "switched back to Codex restoring Profile B",
        )
        snapshot("switch-codex")
        key("Escape")
        wait(lambda: "Search sessions" in capture(), "back to Sessions")

        # Select Antigravity environment Profile -> check `d` is ignored on Profiles -> open Extensions -> verify unavailable actions are hidden.
        key("p")
        wait(lambda: "Harbor · Profiles" in capture() and "Antigravity" in capture(), "Profiles with AGY")
        for _ in range(5):
            if "> Antigravity" in popup_box_info(capture())[0] or "› Antigravity" in popup_box_info(capture())[0]:
                break
            key("j")
        key("d")
        time.sleep(0.25)
        assert "Profile Magpie default" not in capture(), "pressing d on AGY Profile unexpectedly opened Magpie default"
        key("Enter")
        wait(lambda: "Search sessions" in capture(), "selected AGY Profile")
        key("l")  # Extensions tab
        wait(
            lambda: "Codex Profiles" in popup_box_info(capture())[0]
            and "p Profile" in popup_box_info(capture())[0],
            "Extensions Codex-only message on AGY Profile",
        )
        ext_box, popup_size = popup_box_info(capture())
        for forbidden in ("Discover", "Update", "Refresh", "Filter installed Skills"):
            assert forbidden not in ext_box, f"Extensions on AGY Profile still showed {forbidden!r}: {ext_box}"
        snapshot("extensions-agy")
        print(
            f"PASS Dual-client Codex<->AGY ProfileB switch, Profiles d guard, Extensions AGY action hiding: {width}x{height} (popup {popup_size[0]}x{popup_size[1]})",
            flush=True,
        )
    finally:
        try:
            stop_owned_workspace(run, binary, root, recorded_socket)
        finally:
            tmux("kill-server", check=False)


if __name__ == "__main__":
    main()
