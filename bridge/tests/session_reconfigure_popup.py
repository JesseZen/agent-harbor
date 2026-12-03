#!/usr/bin/env python3
"""Isolated Herdr 0.9.5 / tmux 4-size acceptance for session edit CLI & TUI Options."""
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
    p.add_argument("--binary", required=True, help="Candidate agent-harbor native binary")
    p.add_argument("--herdr", required=True, help="Bundled native herdr 0.9.5 binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI frames")
    p.add_argument("--no-color", action="store_true")
    p.add_argument("--ascii", action="store_true")
    return p.parse_args()


def is_native_binary(path: pathlib.Path) -> bool:
    head = path.read_bytes()[:4]
    return head in (b"\x7fELF", b"\xcf\xfa\xed\xfe", b"\xca\xfe\xba\xbe")


class MockMagpieHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        return

    def do_GET(self):
        if self.path == "/api/hello":
            body = json.dumps({
                "name": "magpie",
                "codex_caller_only": True,
                "codex_profile_isolation": True,
                "antigravity_isolation": True,
            }).encode()
        elif self.path == "/v1/models":
            body = json.dumps({
                "data": [
                    {"id": "aihub/gpt-6.2-sol", "owned_by": "aihub", "use_responses_lite": True},
                    {"id": "relay/alt-model", "owned_by": "relay", "use_responses_lite": False},
                ]
            }).encode()
        elif self.path.startswith("/v1/codex/models"):
            lite = "responses_format=lite" in self.path
            payload = {
                "models": [
                    {
                        "slug": "aihub/gpt-6.2-sol",
                        "owned_by": "aihub",
                        "description": "Primary model",
                        "use_responses_lite": True,
                        "supported_reasoning_levels": [{"effort": "low"}, {"effort": "high"}],
                    },
                    {
                        "slug": "relay/alt-model",
                        "owned_by": "relay",
                        "description": "Alternate route",
                        "use_responses_lite": False,
                        "supported_reasoning_levels": [{"effort": "medium"}],
                    },
                ]
            }
            if lite:
                payload["magpie_responses_format"] = "lite"
            body = json.dumps(payload).encode()
        else:
            self.send_response(404)
            self.end_headers()
            return
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def main():
    a = parse_args()
    binary = pathlib.Path(a.binary).resolve()
    herdr = pathlib.Path(a.herdr).resolve()
    codex = pathlib.Path(a.codex).resolve()
    assert is_native_binary(binary), f"harbor must be native binary: {binary}"
    assert is_native_binary(herdr), f"herdr must be native binary: {herdr}"
    assert is_native_binary(codex), f"codex must be native binary: {codex}"

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), MockMagpieHandler)
    magpie_url = f"http://127.0.0.1:{server.server_address[1]}"
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()

    root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-reconf-popup-", dir="/tmp")).resolve()
    root.chmod(0o700)
    out_dir = pathlib.Path(a.output).resolve() if a.output else None
    if out_dir:
        out_dir.mkdir(parents=True, exist_ok=True)

    ascii_mode = a.ascii or os.environ.get("AGENT_HARBOR_ASCII") == "1"
    no_color_mode = a.no_color or ascii_mode
    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "PS1": "$ ",
        "LANG": "en_US.UTF-8",
        "COLORTERM": "truecolor",
    }
    if no_color_mode:
        env["NO_COLOR"] = "1"
    if ascii_mode:
        env["AGENT_HARBOR_ASCII"] = "1"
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
    for name in ("agent-harbor", "herdr", "codex"):
        (root / "bin" / name).chmod(0o700)

    env["PATH"] = str(root / "bin") + ":" + env["PATH"]
    env["AGENT_HARBOR_HERDR_BIN"] = str(root / "bin/herdr")
    env["AGENT_HARBOR_BRIDGE_HOME"] = str(root / "harbor")

    tmux = shutil.which("tmux")
    assert tmux, "tmux is required"
    sock = str(root / "tmux.sock")
    recorded_herdr_inode = None
    recorded_herdr_sock = None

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

    def wait_absent(text, timeout=10.0):
        end = time.time() + timeout
        while time.time() < end:
            out = capture()
            if text not in out:
                return out
            time.sleep(0.15)
        raise RuntimeError(f"timed out waiting for {text!r} to disappear\n---\n{capture()}")

    def keys(*items):
        for k in items:
            tm("send-keys", "-t", "app:0.0", k)
            time.sleep(0.25 if k in ("Escape", "C-s") else 0.16)

    def snapshot(name, cols):
        if not out_dir:
            return
        raw = tm("capture-pane", "-e", "-p", "-t", "app:0.0")
        raw_root = str(root)
        padded_fixture = "/fixture" + "_" * max(0, len(raw_root) - len("/fixture"))
        raw = raw.replace(raw_root, padded_fixture)
        (out_dir / f"{name}-{cols}.ansi").write_text(raw)

    try:
        launcher = root / "launch.sh"
        launcher.write_text(
            "#!/bin/sh\n"
            + "".join(f"export {k}={shlex.quote(v)}\n" for k, v in env.items())
            + "agent-harbor\nprintf 'exit %s\\n' \"$?\"\nexec /bin/sh\n"
        )
        launcher.chmod(0o700)

        tm("new-session", "-d", "-s", "app", "-x", "160", "-y", "45", str(launcher))
        end_ready = time.time() + 25.0
        while time.time() < end_ready:
            out = capture()
            if recorded_herdr_sock is None and (root / "harbor/herdr").is_dir():
                for candidate in (root / "harbor/herdr").rglob("herdr.sock"):
                    try:
                        st = candidate.stat()
                        recorded_herdr_sock = candidate
                        recorded_herdr_inode = (st.st_dev, st.st_ino)
                        break
                    except OSError:
                        continue
            if recorded_herdr_sock is not None and any(tok in out for tok in ("Harbor ^B a", "⚓ F2", "agents")):
                break
            time.sleep(0.15)
        assert recorded_herdr_sock is not None, f"failed to locate fixture Herdr socket:\n{capture()}"

        # Create an isolated Codex Profile and register mock Magpie instance.
        prof_out = run([root / "bin/agent-harbor", "profiles", "new", "Fixture"]).stdout
        codex_prof = json.loads(prof_out)
        codex_client = next(c for c in codex_prof["clients"] if c["client"] == "codex")
        binding = {
            "workspace_id": codex_prof["workspace_id"],
            "profile_id": codex_prof["id"],
            "environment_id": codex_client["id"],
            "client": "codex",
        }
        (root / "harbor/magpie.json").write_text(json.dumps({
            "version": 1,
            "default": "mp-1",
            "instances": [{"id": "mp-1", "name": "Mock Magpie", "kind": "external", "address": magpie_url}],
        }))

        proj = root / "demo-project"
        proj.mkdir()
        sid = "00000000000000000000000000000099"
        thread_id = "01912345-6789-7abc-8def-0123456789ab"
        records = [{
            "version": 3,
            "id": sid,
            "name": "reconf-demo",
            "working_directory": str(proj),
            "cli": "codex",
            "mode": "magpie",
            "codex_connection": "caller",
            "instance_id": "mp-1",
            "magpie_url": magpie_url,
            "magpie_model": "aihub/gpt-6.2-sol",
            "responses_format": "automatic",
            "responses_lite_model": "aihub/gpt-6.2-sol",
            "profile": binding,
            "recovery": "ready",
            "started": True,
            "last_exit_at": "2026-11-29T10:00:00Z",
            "codex_session_id": thread_id,
            "conversation": {
                "reference": {"source": "herdr:codex", "agent": "codex", "kind": "id", "value": thread_id},
                "provenance": "herdr-pane-observation",
                "observed_at": "2026-11-29T09:55:00Z",
                "pane": "pane-old",
                "socket_identity": "1:2",
                "run_token": "tok-old",
                "status": "observed",
            },
            "created_at": "2026-11-29T09:50:00Z",
        }]
        (root / "harbor/sessions.json").write_text(json.dumps(records))

        # 1. Verify CLI `agent-harbor edit` against real compiled binary + mock Magpie.
        edit_res = run([
            root / "bin/agent-harbor", "edit",
            "--model", "relay/alt-model",
            "--sandbox", "workspace-write",
            "--approval", "never",
            "--json",
            sid,
        ])
        parsed = json.loads(edit_res.stdout)
        assert parsed["model"] == "relay/alt-model", f"unexpected CLI model: {parsed}"
        assert parsed["sandbox_mode"] == "workspace-write", f"unexpected CLI sandbox: {parsed}"
        assert parsed["restarted"] is False

        # Reset model back to aihub/gpt-6.2-sol so TUI tests switching to relay/alt-model.
        run([root / "bin/agent-harbor", "edit", "--model", "aihub/gpt-6.2-sol", "--json", sid])

        # 2. Verify TUI Sessions -> More (O Options) & direct Shift+O across all 4 viewport sizes.
        for idx, (cols, rows) in enumerate([(160, 45), (100, 30), (80, 24), (60, 24)]):
            tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
            time.sleep(0.35)

            keys("C-b", "a")
            wait("reconf-demo")

            if idx == 0:
                keys(".")
                wait("Options")
                snapshot("reconf-more", cols)
                keys("Escape")
                wait("reconf-demo")

            keys("O")
            wait("Execution")
            wait("Model")
            ansi_frame = tm("capture-pane", "-e", "-p", "-t", "app:0.0")
            if no_color_mode:
                assert "48;2;40;42;51" not in ansi_frame, f"emitted Harbor RGB SGR under NO_COLOR at {cols}x{rows}"
            else:
                assert "48;2;40;42;51" in ansi_frame, f"missing Harbor RGB SGR in color mode at {cols}x{rows}"
            if cols >= 100:
                wait("Codex options")
                wait("aihub/gpt-6.2-sol")
            snapshot("reconf-options", cols)

            if idx == 0:
                # Cycle model to relay/alt-model and apply via Ctrl+S.
                keys("Right")
                wait("relay/alt-model")
                snapshot("reconf-options-modified", cols)
                keys("C-s")
                wait("Codex options saved")
                saved = json.loads((root / "harbor/sessions.json").read_text())
                assert saved[0]["magpie_model"] == "relay/alt-model", f"TUI save failed: {saved}"
                assert saved[0].get("magpie_model_override") is True
                # Reset for remaining sizes.
                run([root / "bin/agent-harbor", "edit", "--model", "aihub/gpt-6.2-sol", "--json", sid])
            else:
                keys("Escape")
                wait("reconf-demo")

            keys("q")
            wait_absent("┌popup")

        print("PASS: session_reconfigure_popup verified across 160x45, 100x30, 80x24, 60x24")
    finally:
        server.shutdown()
        try:
            if (
                recorded_herdr_sock is not None
                and recorded_herdr_sock.exists()
                and str(recorded_herdr_sock.resolve()).startswith(str(root) + os.sep)
            ):
                st = recorded_herdr_sock.stat()
                if (st.st_dev, st.st_ino) == recorded_herdr_inode:
                    run([root / "bin/agent-harbor", "stop"], check=False)
        except Exception:
            pass
        try:
            run([tmux, "-S", sock, "kill-server"], check=False)
        except Exception:
            pass
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
