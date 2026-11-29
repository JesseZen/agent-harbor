#!/usr/bin/env python3
"""Isolated Herdr/tmux 4-size popup acceptance for New session Workbench, Options steppers, and CLI clients jump."""

import argparse
import http.server
import json
import os
import pathlib
import shlex
import shutil
import subprocess
import tempfile
import threading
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


def is_native_binary(path: pathlib.Path) -> bool:
    return path.is_file() and path.read_bytes()[:4] in NATIVE_MAGICS


def start_mock_magpie():
    srv_holder = {}

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path in ("/", "/api/hello"):
                body = json.dumps({
                    "name": "magpie",
                    "version": "0.1.4786-harbor-dev",
                    "pid": os.getpid(),
                    "serves": srv_holder["url"],
                    "antigravity_isolation": True,
                    "codex_caller_only": True,
                }).encode()
            elif self.path.startswith("/v1/codex/models"):
                body = json.dumps({
                    "models": [
                        {
                            "slug": "aihub/gpt-6.2-sol",
                            "description": "Flagship coding model via magpie",
                            "default_reasoning_level": "medium",
                            "supported_reasoning_levels": [
                                {"effort": "low", "description": "Fast responses"},
                                {"effort": "medium", "description": "Balanced depth"},
                                {"effort": "high", "description": "Greater reasoning depth"},
                            ],
                        }
                    ]
                }).encode()
            elif self.path.startswith("/v1/models"):
                body = json.dumps({
                    "data": [
                        {"id": "auto/coding", "owned_by": "magpie", "magpie_label": "Coding · routing group"},
                        {"id": "aihub/gpt-6.2-sol", "owned_by": "aihub", "supports_responses_lite": True},
                    ]
                }).encode()
            else:
                body = b'{"version":"0.999.0"}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    srv_holder["url"] = f"http://127.0.0.1:{srv.server_address[1]}"
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def build_native_stub(go_bin: str, dst: pathlib.Path, version_out: str, models_out: str = ""):
    src = dst.parent / (dst.name + "_stub.go")
    src.write_text(
        "package main\n"
        'import ("fmt"; "os")\n'
        "func main() {\n"
        f"  if len(os.Args) >= 2 && os.Args[1] == \"models\" && {json.dumps(bool(models_out))} {{\n"
        f"    fmt.Print({json.dumps(models_out)})\n"
        "    return\n"
        "  }\n"
        f"  fmt.Println({json.dumps(version_out)})\n"
        "}\n"
    )
    subprocess.run([go_bin, "build", "-o", str(dst), str(src)], check=True)
    src.unlink(missing_ok=True)
    dst.chmod(0o700)


def find_owned_socket(root: pathlib.Path):
    for sock in root.rglob("*.sock"):
        if sock.name == "tmux.sock":
            continue
        try:
            st = sock.stat()
            return sock, (st.st_dev, st.st_ino)
        except OSError:
            continue
    return None, None


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True)
    p.add_argument("--herdr", required=True)
    p.add_argument("--codex", required=True)
    p.add_argument("--codex-auth", required=True)
    p.add_argument("--output", default="")
    p.add_argument("--work-root", type=pathlib.Path, default=pathlib.Path("/private/tmp"))
    args = p.parse_args()

    binary = pathlib.Path(args.binary).resolve(strict=True)
    herdr = pathlib.Path(args.herdr).resolve(strict=True)
    codex = pathlib.Path(args.codex).resolve(strict=True)
    codex_auth = pathlib.Path(args.codex_auth).resolve(strict=True)
    assert is_native_binary(binary), f"binary must be native Mach-O/ELF: {binary}"
    assert is_native_binary(herdr), f"herdr must be native Mach-O/ELF: {herdr}"
    assert is_native_binary(codex), f"codex must be native Mach-O/ELF: {codex}"
    assert is_native_binary(codex_auth), f"codex-auth must be native Mach-O/ELF: {codex_auth}"

    go_bin = shutil.which("go")
    tmux_bin = shutil.which("tmux")
    assert go_bin and tmux_bin, "go and tmux are required"

    srv = start_mock_magpie()
    magpie_url = f"http://127.0.0.1:{srv.server_address[1]}"

    root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-wb-popup-", dir=args.work_root.resolve(strict=True))).resolve()
    out_dir = pathlib.Path(args.output).resolve() if args.output else None
    if out_dir:
        out_dir.mkdir(parents=True, exist_ok=True)

    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "COLORTERM": "truecolor",
        "LANG": "en_US.UTF-8",
        "SHELL": "/bin/sh",
        "AGENT_HARBOR_CODEX_RELEASE_BASE": magpie_url + "/codex",
    }
    for key, leaf in [
        ("HOME", "home"),
        ("XDG_CONFIG_HOME", "config"),
        ("XDG_DATA_HOME", "data"),
        ("XDG_STATE_HOME", "state"),
        ("XDG_CACHE_HOME", "cache"),
        ("XDG_RUNTIME_DIR", "runtime"),
        ("TMPDIR", "tmp"),
        ("CLAUDE_CONFIG_DIR", "claude"),
        ("CODEX_HOME", "codex"),
        ("CODEX_SQLITE_HOME", "sqlite"),
    ]:
        d = root / leaf
        d.mkdir(mode=0o700)
        env[key] = str(d)

    project = root / "workspace-alpha"
    project_b = root / "workspace-beta"
    project.mkdir(mode=0o700)
    project_b.mkdir(mode=0o700)
    (project / "README.md").write_text("# alpha\n")
    (project_b / "main.go").write_text("package main\n")

    (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n")
    bin_dir = root / "bin"
    bin_dir.mkdir(mode=0o700)
    shutil.copy2(binary, bin_dir / "agent-harbor")
    shutil.copy2(herdr, bin_dir / "herdr")
    shutil.copy2(codex, bin_dir / "codex")
    shutil.copy2(codex_auth, bin_dir / "codex-auth")
    for name in ("agent-harbor", "herdr", "codex", "codex-auth"):
        (bin_dir / name).chmod(0o700)

    # Build isolated native Mach-O stub for agy so host Keychain/accounts are never touched.
    build_native_stub(
        go_bin,
        bin_dir / "agy",
        "1.5.18",
        "MODEL                 NAME\ngemini-4-neon-high    Gemini 4 Neon (High)\ngemini-4-neon-xhigh   Gemini 4 Neon (XHigh)\nclaude-sonnet-4-6     Claude Sonnet 4.6 (Thinking)\n",
    )

    harbor_state = root / "harbor"
    env["PATH"] = f"{bin_dir}:{env['PATH']}"
    env["AGENT_HARBOR_HERDR_BIN"] = str(bin_dir / "herdr")
    env["AGENT_HARBOR_CODEX_AUTH_BIN"] = str(bin_dir / "codex-auth")
    env["AGENT_HARBOR_BRIDGE_HOME"] = str(harbor_state)

    tmux_sock = root / "tmux.sock"
    recorded_sock = (None, None)

    def run(cmd, check=True):
        return subprocess.run(list(map(str, cmd)), env=env, cwd=project, text=True, capture_output=True, check=check)

    def tm(*args):
        return run([tmux_bin, "-f", "/dev/null", "-S", str(tmux_sock), *args]).stdout

    def capture(ansi_mode=False):
        flags = ["-ep"] if ansi_mode else ["-p"]
        return tm("capture-pane", *flags, "-t", "wb:0.0")

    def wait(pred_or_str, timeout=20.0, label=""):
        end = time.time() + timeout
        while time.time() < end:
            out = capture()
            ok = pred_or_str(out) if callable(pred_or_str) else (pred_or_str in out)
            if ok:
                return out
            time.sleep(0.15)
        raise RuntimeError(f"Timed out waiting for {label or pred_or_str!r}:\n{capture()}")

    def keys(*items):
        if items and items[0] == "-l":
            tm("send-keys", "-t", "wb:0.0", *items)
            time.sleep(0.18)
            return
        for k in items:
            tm("send-keys", "-t", "wb:0.0", k)
            time.sleep(0.22 if k in ("Escape", "Enter", "Tab") else 0.14)

    def snapshot(name, cols):
        if not out_dir:
            return
        raw = capture(ansi_mode=True).replace(str(root), "/fixture")
        (out_dir / f"{name}-{cols}.ansi").write_text(raw)

    try:
        bind_res = run([bin_dir / "agent-harbor", "magpie", "bind", "--address", magpie_url])
        assert "Magpie instance recorded" in bind_res.stdout, bind_res.stdout + bind_res.stderr

        launcher = root / "launch.sh"
        launcher.write_text(
            "#!/bin/sh\n"
            + "".join(f"export {k}={shlex.quote(v)}\n" for k, v in env.items())
            + f"cd {shlex.quote(str(project))}\n"
            + "agent-harbor\nprintf 'exit %s\\n' \"$?\"\nexec /bin/sh\n"
        )
        launcher.chmod(0o700)

        tm("new-session", "-d", "-s", "wb", "-x", "160", "-y", "45", str(launcher))
        deadline = time.monotonic() + 25
        while recorded_sock[0] is None and time.monotonic() < deadline:
            recorded_sock = find_owned_socket(root)
            if recorded_sock[0] is None:
                time.sleep(.15)
        assert recorded_sock[0] is not None, "Expected fixture-owned Herdr socket inside root"

        wait("spaces", label="Herdr attached")

        # 1. Outer 160x45 (wide dual-pane workbench ~105x33)
        keys("C-b", "a")
        wait("Search sessions", label="Sessions popup")
        keys("n")
        out_160 = wait(lambda s: "New session" in s and "Project directory" in s and "Ready · ^S Create" in s, label="160x45 New session workbench")
        for forbidden in ("📂", "🤖", "🔌", "🧠", "🎛️", "💬"):
            assert forbidden not in out_160, f"Found legacy field emoji {forbidden} in 160x45 workbench"
        snapshot("wb-new-project", 160)

        # Tab into right Project drawer and back
        keys("Tab")
        wait("▸ Project directory", label="Right Project drawer active")
        keys("Tab")
        wait(lambda s: "> Project" in s, label="Back to left Project row")

        # Move to Client -> inline right switches to Antigravity CLI -> shows Keychain disclosure -> left switches back to Codex
        keys("j")  # Client
        keys("l")  # Antigravity CLI
        wait(lambda s: "Native · OS Keychain" in s and "external account switches" in s, label="Inline switch to AGY")
        snapshot("wb-new-agy", 160)
        # Focus AGY Model -> Enter opens right AGY Model drawer with grouped Gemini 4 Neon & Effort bar!
        keys("j")  # Skips readonly Connection -> lands on Model!
        keys("Enter")
        wait(lambda s: "▸ Antigravity model" in s and "Gemini 4 Neon" in s, label="Right AGY Model drawer")
        keys("j")  # Gemini 4 Neon
        wait("[high]", label="AGY inline Effort bar")
        snapshot("wb-new-agy-model-drawer", 160)
        keys("Enter")
        wait(lambda s: "> Model" in s and "Gemini 4 Neon (High)" in s, label="Applied AGY model")

        # Switch Client back to Codex -> Connection inline -> Magpie -> Model drawer -> Options steppers -> inline Name -> CLI clients jump!
        keys("k")  # Back to Client (skipping readonly Connection!)
        keys("h")  # Back to Codex
        wait(lambda s: "[Codex]" in s, label="Switched back to Codex")
        keys("j")  # Connection
        keys("l")  # Magpie
        wait("Select a Magpie model", label="Magpie readiness check")
        keys("j")  # Model
        keys("Enter")
        wait(lambda s: "▸ Model ·" in s and "aihub/gpt-6.2-sol" in s, label="Right Magpie Model drawer")
        keys("j")  # aihub/gpt-6.2-sol
        keys("l", "l", "l")  # Inherited -> low -> medium -> high
        wait("[high]", label="Magpie inline Reasoning bar")
        snapshot("wb-new-magpie-model-drawer", 160)
        keys("Enter")
        wait(lambda s: "aihub/gpt-6.2-sol · high" in s and "Ready · ^S Create" in s, label="Applied Magpie model")

        # Options page with ◀ ... ▶ steppers and Tab pane switch
        keys("j")  # Options
        snapshot("wb-new-options-preview", 160)
        keys("Enter")
        wait(lambda s: "New session › Options" in s and "◀ Inherit" in s, label="Codex Options steppers")
        keys("l")  # Sandbox -> Read only
        keys("Tab")  # Focus right choices pane
        wait("▸ Sandbox", label="Options right pane active")
        snapshot("wb-options-split", 160)
        keys("Tab")  # Back to left fields
        keys("C-s")  # Apply Options
        wait(lambda s: "New session" in s and "Read only" in s, label="Applied Options back on workbench")

        # Inline Name editing
        keys("j")  # Name
        keys("Enter")
        keys("-l", "modern-ui")
        snapshot("wb-new-inline-name", 160)
        keys("Enter")
        wait("modern-ui", label="Saved inline Name")

        # Jump to CLI clients via 'c' on Client and return preserving draft
        keys("j", "j")  # Wraps: Name -> Project -> Client
        keys("c")
        wait(lambda s: "CLI clients" in s and "Installed" in s, label="Jumped to CLI clients")
        snapshot("wb-cli-clients", 160)
        keys("Escape")
        wait(lambda s: "New session" in s and "modern-ui" in s, label="Returned from CLI clients preserving draft")
        keys("Escape")
        wait("Search sessions", label="Cancelled New session at 160x45")

        # 2. Verify responsive layouts at 100x30, 80x24, and 60x24
        for cols, rows in [(100, 30), (80, 24), (60, 24)]:
            keys("q")
            time.sleep(0.25)
            tm("resize-window", "-t", "wb:0", "-x", str(cols), "-y", str(rows))
            time.sleep(0.35)
            keys("C-b", "a")
            wait("Sessions", label=f"{cols}x{rows} Sessions")
            keys("n")
            wait(lambda s: "New session" in s and "Project" in s and "Create" in s, label=f"{cols}x{rows} New session")
            snapshot("wb-new", cols)
            # Open Options at narrow sizes to verify ◀ ... ▶ steppers fit without overflow
            for _ in range(6):
                if "> Options" in capture():
                    break
                keys("j")
            keys("Enter")
            wait(lambda s: "Execution" in s and "Sandbox" in s, label=f"{cols}x{rows} Options")
            snapshot("wb-options", cols)
            keys("Escape")
            wait("New session", label=f"{cols}x{rows} back from Options")
            keys("Escape")
            wait("Sessions", label=f"{cols}x{rows} back to Sessions")

        print("PASS: new_session_workbench_popup verified across 160x45, 100x30, 80x24, 60x24")
    finally:
        sock_path, sock_id = recorded_sock
        if sock_path and sock_path.exists():
            try:
                cur_st = sock_path.stat()
                if (cur_st.st_dev, cur_st.st_ino) == sock_id and str(sock_path).startswith(str(root)):
                    run([bin_dir / "agent-harbor", "stop"], check=False)
            except OSError:
                pass
        run([tmux_bin, "-f", "/dev/null", "-S", str(tmux_sock), "kill-server"], check=False)
        srv.shutdown()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
