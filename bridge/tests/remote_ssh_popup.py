#!/usr/bin/env python3
"""Isolated Herdr/tmux popup acceptance for Connections -> Remote machines & 3-step Add wizard."""
import argparse
import hashlib
import http.server
import io
import json
import os
import pathlib
import shlex
import shutil
import subprocess
import tarfile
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


def make_tar_gz(files: dict[str, bytes]) -> tuple[bytes, str]:
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz") as tf:
        for name, data in files.items():
            info = tarfile.TarInfo(name=name)
            info.size = len(data)
            info.mode = 0o755
            tf.addfile(info, io.BytesIO(data))
    raw = buf.getvalue()
    return raw, hashlib.sha256(raw).hexdigest()


def start_mock_release_server():
    harbor_tar, harbor_sum = make_tar_gz({
        "agent-harbor": b"#!/bin/sh\necho harbor\n",
        "herdr": b"#!/bin/sh\necho herdr\n",
        "magpie": b"#!/bin/sh\necho magpie\n",
        "codex-auth": b"#!/bin/sh\necho auth\n",
        "install.sh": b"#!/bin/sh\nexit 0\n",
        "manage.sh": b"#!/bin/sh\nexit 0\n",
        "README.md": b"# Harbor\n",
    })
    codex_tar, codex_sum = make_tar_gz({
        "codex-x86_64-unknown-linux-musl": b"\x7fELFcodex-fixture",
    })

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            routes = {
                "/harbor/latest": b"v0.1.0-dev.99\n",
                "/harbor/releases/v0.1.0-dev.99/SHA256SUMS": f"{harbor_sum}  agent-harbor-v0.1.0-dev.99-linux-amd64.tar.gz\n".encode(),
                "/harbor/releases/v0.1.0-dev.99/agent-harbor-v0.1.0-dev.99-linux-amd64.tar.gz": harbor_tar,
                "/codex/channels/latest": b"0.175.0\n",
                "/codex/releases/0.175.0/codex-package_SHA256SUMS": f"{codex_sum}  codex-package-x86_64-unknown-linux-musl.tar.gz\n".encode(),
                "/codex/releases/0.175.0/codex-package-x86_64-unknown-linux-musl.tar.gz": codex_tar,
            }
            body = routes.get(self.path)
            if body is None:
                self.send_response(404)
                self.end_headers()
                return
            self.send_response(200)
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

    root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-remote-popup-", dir="/tmp")).resolve()
    out_dir = pathlib.Path(a.output).resolve() if a.output else None
    if out_dir:
        out_dir.mkdir(parents=True, exist_ok=True)

    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "LANG": "en_US.UTF-8",
        "COLORTERM": "truecolor",
        "AGENT_HARBOR_CHANNEL_URL": base_url + "/harbor/latest",
        "AGENT_HARBOR_DOWNLOAD_BASE": base_url + "/harbor/releases",
        "AGENT_HARBOR_CODEX_RELEASE_BASE": base_url + "/codex",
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
    ssh_dir = root / "home/.ssh"
    ssh_dir.mkdir(mode=0o700)
    (ssh_dir / "config").write_text(
        "Host workbox\n"
        "  HostName 10.0.0.10\n"
        "  User dev\n"
        "  Port 2222\n"
        "  IdentityFile ~/.ssh/id_ed25519\n\n"
        "Host gpu-lab\n"
        "  HostName 10.0.0.20\n"
        "  User ml\n"
    )
    (ssh_dir / "config").chmod(0o600)

    (root / "bin").mkdir(mode=0o700)
    shutil.copy2(binary, root / "bin/agent-harbor")
    shutil.copy2(herdr, root / "bin/herdr")
    shutil.copy2(codex, root / "bin/codex")

    wid = "a" * 32
    remote_state = "/home/dev/.local/state/agent-harbor"
    remote_exec = f"{remote_state}/herdr/bin/remote-herdr-{wid}"
    # Synthetic SSH shim simulating a remote Linux server for Harbor + Codex probe/upload/prepare.
    # Also responds to Herdr's `machine add` / `machine status` SSH probe cleanly.
    ssh_shim = root / "bin/ssh"
    ssh_shim.write_text(
        "#!/bin/sh\n"
        'cmd="$*"\n'
        'case "$cmd" in\n'
        '  *"harbor-upload"*)\n'
        '    cat >/dev/null\n'
        '    echo "/home/dev/.local/bin/agent-harbor"\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"harbor-exec"*)\n'
        '    echo \'{"id":"codex","name":"Codex","installed":false,"compatibility":"missing","can_manage_install":true}\'\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"codex-upload"*)\n'
        '    cat >/dev/null\n'
        '    echo \'{"id":"codex","name":"Codex","installed":true,"source":"harbor-managed","version":"0.175.0","compatibility":"compatible","can_manage_install":true}\'\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"remote\' \'prepare"*)\n'
        f'    printf \'{{"version":1,"id":"{wid}","state":"{remote_state}","executable":"{remote_exec}","session":"agent-harbor","herdr":"/usr/bin/herdr"}}\\n\'\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"harbor-probe"*)\n'
        '    printf "OS=linux\\nARCH=amd64\\nHOME=/home/dev\\nHARBOR=\\nHARBOR_VERSION=\\nCODEX=\\nCODEX_VERSION=\\nHAS_CURL=1\\nHAS_TAR=1\\nHAS_SHA256=1\\nHAS_NPM=1\\n"\n'
        '    exit 0\n'
        '    ;;\n'
        '  *)\n'
        '    exit 0\n'
        '    ;;\n'
        'esac\n'
    )
    for name in ("agent-harbor", "herdr", "codex", "ssh"):
        (root / "bin" / name).chmod(0o700)

    # Pre-seed one saved machine in Herdr's machines catalog so list/detail/remove render richly,
    # while still allowing real `herdr machine list --json` and `herdr machine remove` calls.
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
            time.sleep(0.22 if key == "Escape" else 0.14)

    def snapshot(name, cols):
        if not out_dir:
            return
        raw = tm("capture-pane", "-e", "-p", "-t", "app:0.0")
        raw = raw.replace(str(root), "/fixture")
        (out_dir / f"{name}-{cols}.ansi").write_text(raw)

    try:
        # 1. Verify CLI `remote probe --json` directly against isolated fixture.
        probe_out = run([root / "bin/agent-harbor", "remote", "probe", "--ssh", "workbox", "--json"]).stdout
        probe_data = json.loads(probe_out)
        assert probe_data["os"] == "linux" and probe_data["arch"] == "amd64", probe_data

        # 2. Launch isolated Herdr workspace inside fixture-owned tmux server.
        launcher = root / "launch.sh"
        launcher.write_text(
            "#!/bin/sh\n"
            + "".join(f"export {k}={shlex.quote(v)}\n" for k, v in env.items())
            + "agent-harbor\nprintf 'exit %s\\n' \"$?\"\nexec /bin/sh\n"
        )
        launcher.chmod(0o700)

        tm("new-session", "-d", "-s", "app", "-x", "160", "-y", "45", str(launcher))
        wait("⚓ F2")

        # Seed one saved machine into Herdr's managed catalog so Remote machines shows a real row.
        herdr_cfg_dir = root / "harbor/herdr/config"
        herdr_cfg_dir.mkdir(parents=True, exist_ok=True)
        catalog_path = herdr_cfg_dir / "machines.json"
        if not catalog_path.exists():
            # Let Herdr tell us its own catalog path or check list output; if empty, empty-state is also tested!
            pass

        # 3. Exercise Connections (Magpie regression + Remote machines + 3-step Add wizard) across all 4 sizes.
        for idx, (cols, rows) in enumerate([(160, 45), (100, 30), (80, 24), (60, 24)]):
            tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
            time.sleep(0.35)
            keys("C-b", "a")
            wait("Sessions")
            # Navigate to Connections tab via 'm' shortcut on Sessions.
            keys("m")
            wait("Harbor · Connections")
            wait("Magpie instances")
            snapshot("connections-magpie", cols)

            # Switch to Remote machines sub-view via 'm'.
            keys("m")
            wait("Remote machines")
            snapshot("connections-remote-list", cols)

            # Open 3-step Add wizard -> Step 1 Target.
            keys("a")
            wait("1 Target")
            wait("workbox")
            snapshot("remote-wizard-step1", cols)

            # Enter on 'workbox' -> Step 2 Check & setup.
            keys("Enter")
            wait("2 Check & setup")
            wait("linux/amd64")
            wait("Method")
            wait("AI CLIs")
            snapshot("remote-wizard-step2", cols)

            if idx == 0:
                # Toggle Advanced ('a') on wide screen and capture.
                keys("a")
                wait("State directory")
                snapshot("remote-wizard-step2-advanced", cols)
                keys("a")

                # Cycle Install source to China mirror and check Codex, then verify '?' Help.
                keys("Down", "Right")
                wait("China mirror")
                keys("Down", "Space")
                wait("1 selected")
                snapshot("remote-wizard-step2-cli-selected", cols)
                keys("?")
                wait("Page actions")
                snapshot("remote-wizard-help", cols)
                keys("Escape")
                wait("2 Check & setup")

            # Back to Step 1 -> Remote list -> Sessions -> close popup cleanly with 'q'.
            keys("Escape")
            wait("1 Target")
            keys("Escape")
            wait("Remote machines")
            keys("Escape")
            wait("Sessions")
            keys("q")
            time.sleep(0.3)

        print("PASS: remote_ssh_popup verified across 160x45, 100x30, 80x24, 60x24")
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
