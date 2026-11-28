#!/usr/bin/env python3
"""Isolated Herdr/tmux popup acceptance for Settings -> CLI clients across 4 sizes."""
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


def parse_args():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True, help="Candidate agent-harbor executable")
    p.add_argument("--herdr", required=True, help="Native herdr companion binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI captures")
    p.add_argument("--no-color", action="store_true")
    return p.parse_args()


def is_native_binary(path: pathlib.Path) -> bool:
    head = path.read_bytes()[:4]
    return head in (b"\x7fELF", b"\xcf\xfa\xed\xfe", b"\xca\xfe\xba\xbe")


def start_mock_release_server():
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path == "/codex/channels/latest":
                body = b'{"version":"0.999.0"}'
            elif self.path == "/claude/latest":
                body = b"2.1.331\n"
            elif self.path == "/pi/releases/latest":
                body = b'{"version":"1.6.0"}'
            else:
                body = b'{"version":"9.9.9"}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def main():
    a = parse_args()
    binary = pathlib.Path(a.binary).resolve()
    herdr = pathlib.Path(a.herdr).resolve()
    codex = pathlib.Path(a.codex).resolve()
    assert is_native_binary(binary), f"harbor must be native binary: {binary}"
    assert is_native_binary(herdr), f"herdr must be native binary: {herdr}"
    assert is_native_binary(codex), f"codex must be native binary: {codex}"

    srv = start_mock_release_server()
    base_url = f"http://127.0.0.1:{srv.server_address[1]}"

    root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-cli-popup-", dir="/tmp")).resolve()
    out_dir = pathlib.Path(a.output).resolve() if a.output else None
    if out_dir:
        out_dir.mkdir(parents=True, exist_ok=True)

    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "LANG": "en_US.UTF-8",
        "COLORTERM": "truecolor",
        "AGENT_HARBOR_CODEX_RELEASE_BASE": base_url + "/codex",
        "AGENT_HARBOR_CLAUDE_CDN_BASE": base_url + "/claude",
        "AGENT_HARBOR_PI_RELEASE_BASE": base_url + "/pi",
        "AGENT_HARBOR_NPM_REGISTRY_BASE": base_url + "/npm",
    }
    if a.no_color:
        env["NO_COLOR"] = "1"

    for key, leaf in [
        ("HOME", "home"),
        ("XDG_CONFIG_HOME", "config"),
        ("XDG_DATA_HOME", "data"),
        ("XDG_STATE_HOME", "state"),
        ("XDG_CACHE_HOME", "cache"),
        ("XDG_RUNTIME_DIR", "runtime"),
        ("TMPDIR", "tmp"),
        ("CODEX_HOME", "codex"),
        ("CODEX_SQLITE_HOME", "sqlite"),
    ]:
        (root / leaf).mkdir(mode=0o700)
        env[key] = str(root / leaf)

    (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n")
    (root / "bin").mkdir(mode=0o700)
    shutil.copy2(binary, root / "bin/agent-harbor")
    shutil.copy2(herdr, root / "bin/herdr")
    shutil.copy2(codex, root / "bin/codex")
    # Synthetic Claude CLI supporting both --version and self-update (>2.5s quiet period to catch liveness regressions!).
    fail_flag = root / "fail-claude-update"
    (root / "bin/claude").write_text(
        "#!/bin/sh\n"
        'if [ "$1" = "update" ]; then\n'
        '  echo "Checking Claude release channel..."\n'
        "  sleep 2.6\n"
        f'  if [ -f {shlex.quote(str(fail_flag))} ]; then\n'
        '    echo "Simulated network failure"\n'
        "    exit 1\n"
        "  fi\n"
        '  echo "Downloading 65%"\n'
        "  sleep 0.4\n"
        '  echo "Updated Claude Code cleanly"\n'
        "  exit 0\n"
        "fi\n"
        "echo '2.1.331 (Claude Code)'\n"
    )
    for name in ("agent-harbor", "herdr", "codex", "claude"):
        (root / "bin" / name).chmod(0o700)

    env["PATH"] = str(root / "bin") + ":" + env["PATH"]
    env["AGENT_HARBOR_HERDR_BIN"] = str(root / "bin/herdr")
    env["AGENT_HARBOR_BRIDGE_HOME"] = str(root / "harbor")

    tmux = shutil.which("tmux")
    assert tmux, "tmux is required"
    sock = str(root / "tmux.sock")

    def run(args, check=True):
        return subprocess.run(list(map(str, args)), env=env, text=True, capture_output=True, check=check)

    def tm(*args):
        return run([tmux, "-S", sock, *args]).stdout

    def capture():
        return tm("capture-pane", "-p", "-t", "app:0.0")

    def wait(text, timeout=20.0):
        end = time.time() + timeout
        while time.time() < end:
            out = capture()
            if text in out:
                return out
            time.sleep(0.15)
        raise RuntimeError(f"timed out waiting for {text!r}\n---\n{capture()}")

    def keys(*items):
        if items and items[0] == "-l":
            tm("send-keys", "-t", "app:0.0", *items)
            time.sleep(0.15)
            return
        for key in items:
            tm("send-keys", "-t", "app:0.0", key)
            time.sleep(0.2 if key == "Escape" else 0.12)

    def snapshot(name, cols):
        if not out_dir:
            return
        raw = tm("capture-pane", "-e", "-p", "-t", "app:0.0")
        raw = raw.replace(str(root), "/fixture")
        (out_dir / f"{name}-{cols}.ansi").write_text(raw)

    try:
        # 1. Verify CLI JSON subcommand against the isolated fixture first.
        probe_out = run([root / "bin/agent-harbor", "cli", "probe", "codex", "--json"]).stdout
        probe_data = json.loads(probe_out)
        assert probe_data["id"] == "codex", probe_data
        assert probe_data["installed"] is True, probe_data
        assert probe_data["compatibility"] == "compatible", probe_data

        # 2. Launch isolated Herdr workspace inside fixture-owned tmux server.
        launcher = root / "launch.sh"
        launcher.write_text(
            "#!/bin/sh\n"
            + "".join(f"export {k}={shlex.quote(v)}\n" for k, v in env.items())
            + "agent-harbor\nprintf 'exit %s\\n' \"$?\"\nexec /bin/sh\n"
        )
        launcher.chmod(0o700)

        tm("new-session", "-d", "-s", "app", "-x", "160", "-y", "45", str(launcher))
        wait("Harbor ^B a")

        # 3. Open Settings -> CLI clients across all 4 required outer sizes.
        for idx, (cols, rows) in enumerate([(160, 45), (100, 30), (80, 24), (60, 24)]):
            tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
            time.sleep(0.3)
            keys("C-b", ",")
            wait("Harbor · Settings")
            # Navigate from Harbor (item 1) down 5 times -> Magpie, New session, Settings, Profiles, CLI clients
            keys("Down", "Down", "Down", "Down", "Down")
            wait("Manage CLI clients")
            if idx == 0:
                snapshot("settings-cli-row", cols)
            keys("Enter")
            wait("CLI clients")
            wait("0.999.0")
            snapshot("cli-clients", cols)

            if idx == 0:
                # Exercise i Details, Enter primary Update (with m toggle), Set Path validation, and Help.
                keys("i")
                wait("details")
                wait("SHA-256:")
                snapshot("cli-detail", cols)
                keys("Escape")
                wait("CLI clients")

                keys("Enter")
                wait("Update Codex")
                wait("Start update")
                snapshot("cli-confirm", cols)
                keys("Escape")
                wait("CLI clients")

                # Verify real background Herdr tab update on Claude Code:
                # 1) Confirm -> live progress page -> Esc keeps running -> auto-closes tab on success.
                keys("Down")  # Select Claude Code
                keys("u")
                wait("Update Claude Code")
                wait("Start update")
                keys("Enter")
                wait("Updating Claude Code")
                wait("Checking Claude release channel")
                snapshot("cli-updating-live", cols)
                keys("Escape")
                wait("CLI clients")
                # Wait for background update job to complete and verify job state.
                job_file = root / "harbor/cli-jobs/claude.json"
                end = time.time() + 15.0
                job_data = {}
                while time.time() < end:
                    if job_file.exists():
                        job_data = json.loads(job_file.read_text())
                        if job_data.get("status") == "succeeded":
                            break
                    time.sleep(0.2)
                assert job_data.get("status") == "succeeded", f"expected succeeded job, got {job_data}"
                succ_tab_id = job_data.get("tab_id")
                assert succ_tab_id, f"expected real background Herdr tab_id, got {job_data}"
                herdr_sock = job_data.get("herdr_socket", "")

                def list_tab_ids():
                    h_env = dict(env)
                    if herdr_sock:
                        h_env["HERDR_SOCKET_PATH"] = herdr_sock
                    res = subprocess.run(
                        [str(root / "bin/herdr"), "tab", "list"],
                        env=h_env,
                        text=True,
                        capture_output=True,
                        check=True,
                    )
                    payload = json.loads(res.stdout)
                    tabs = payload.get("result", {}).get("tabs", [])
                    return {t.get("tab_id") or t.get("id") for t in tabs}

                # Verify background Herdr tab ACTUALLY auto-closed on success.
                end = time.time() + 6.0
                while time.time() < end and succ_tab_id in list_tab_ids():
                    time.sleep(0.25)
                assert succ_tab_id not in list_tab_ids(), f"success tab {succ_tab_id} leaked open: {list_tab_ids()}"

                # 2) Failure case: background Herdr tab MUST stay open for inspection.
                fail_flag.write_text("1")
                keys("u")
                wait("Update Claude Code")
                keys("Enter")
                wait("Updating Claude Code")
                end = time.time() + 15.0
                while time.time() < end:
                    if job_file.exists():
                        job_data = json.loads(job_file.read_text())
                        if job_data.get("status") == "failed":
                            break
                    time.sleep(0.2)
                assert job_data.get("status") == "failed", f"expected failed job, got {job_data}"
                fail_tab_id = job_data.get("tab_id")
                assert fail_tab_id, f"expected tab_id on failed job, got {job_data}"
                wait("Background tab kept open")
                assert fail_tab_id in list_tab_ids(), f"failed tab {fail_tab_id} was closed prematurely: {list_tab_ids()}"
                snapshot("cli-updating-failed", cols)

                # 3) Press 'f' to focus the failed background tab: popup MUST close cleanly so
                # reopening Harbor popup (`C-b a`) works immediately without "Action rejected: popup already open"!
                keys("f")
                wait("Simulated network failure")
                keys("C-b", "a")
                wait("Sessions")
                assert "popup already open" not in capture(), f"popup stuck open after focus:\n{capture()}"
                keys("Escape")
                time.sleep(0.2)

                # Re-enter CLI clients to finish remaining checks on idx == 0.
                keys("C-b", ",")
                wait("Harbor · Settings")
                keys("Down", "Down", "Down", "Down", "Down")
                keys("Enter")
                wait("CLI clients")
                wait("0.999.0")
                fail_flag.unlink(missing_ok=True)

                keys("p")
                wait("Set Codex path")
                keys("-l", "/nonexistent/codex")
                keys("Enter")
                wait("invalid Codex executable")
                keys("Escape")
                wait("CLI clients")

                keys("?")
                wait("Page actions")
                keys("Escape")
                wait("CLI clients")

            # Esc from CLI clients returns to Settings with CLI clients focused.
            keys("Escape")
            wait("Harbor · Settings")
            wait("Manage CLI clients")
            keys("Escape")
            time.sleep(0.2)

        print("PASS: cli_clients_popup verified across 160x45, 100x30, 80x24, 60x24")
    finally:
        try:
            run([root / "bin/agent-harbor", "stop"], check=False)
        except Exception:
            pass
        try:
            run([tmux, "-S", sock, "kill-server"], check=False)
        except Exception:
            pass
        srv.shutdown()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
