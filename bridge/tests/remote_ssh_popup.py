#!/usr/bin/env python3
"""Isolated Herdr/tmux popup acceptance for Connections -> Remote machines & 3-step Add wizard."""

from __future__ import annotations

import argparse
import hashlib
import http.server
import io
import json
import pathlib
import shlex
import shutil
import tarfile
import threading
import time

from popup_harness import (
    PopupWorkspace,
    make_canonical_tempdir,
    setup_simulated_remote_herdr,
    verify_native_binary,
)


def parse_args():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True, help="Candidate agent-harbor executable")
    p.add_argument("--herdr", required=True, help="Native herdr companion binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI captures")
    p.add_argument("--no-color", action="store_true")
    return p.parse_args()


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
    binary = verify_native_binary(a.binary, "--binary")
    herdr = verify_native_binary(a.herdr, "--herdr")
    codex = verify_native_binary(a.codex, "--codex")

    srv = start_mock_release_server()
    base_url = f"http://127.0.0.1:{srv.server_address[1]}"

    root = make_canonical_tempdir("harbor-remote-popup-", "/tmp")
    out_dir = pathlib.Path(a.output).resolve() if a.output else None

    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "PS1": "$ ",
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
        ("TMUX_TMPDIR", "tmux-tmp"),
        ("CODEX_HOME", "codex"),
        ("CODEX_SQLITE_HOME", "sqlite"),
    ]:
        (root / leaf).mkdir(mode=0o700)
        env[key] = str(root / leaf)

    (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n", encoding="utf-8")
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
        "  User ml\n\n"
        "Host edge-80\n"
        "  HostName 10.0.0.30\n"
        "  User ops\n\n"
        "Host edge-60\n"
        "  HostName 10.0.0.40\n"
        "  User ops\n",
        encoding="utf-8",
    )
    ssh_dir.joinpath("config").chmod(0o600)

    bin_dir = root / "bin"
    bin_dir.mkdir(mode=0o700)
    harbor_bin = bin_dir / "agent-harbor"
    herdr_bin = bin_dir / "herdr"
    codex_bin = bin_dir / "codex"
    shutil.copy2(binary, harbor_bin)
    shutil.copy2(herdr, herdr_bin)
    shutil.copy2(codex, codex_bin)
    for exe in (harbor_bin, herdr_bin, codex_bin):
        exe.chmod(0o700)

    shim_dir = root / "shim"
    shim_dir.mkdir(mode=0o700)

    wid = "a" * 32
    sim_remote = setup_simulated_remote_herdr(root, herdr_bin, wid)

    ssh_shim = bin_dir / "ssh"
    ssh_shim.write_text(
        "#!/bin/sh\n"
        f"SHIM_DIR={shlex.quote(str(shim_dir))}\n"
        "block_if_matching() {\n"
        '  step="$1"\n'
        '  printf "%s\\n" "$step" >> "$SHIM_DIR/calls.log"\n'
        '  if [ -f "$SHIM_DIR/block_step" ] && [ "$(cat "$SHIM_DIR/block_step")" = "$step" ]; then\n'
        '    touch "$SHIM_DIR/blocked.$step"\n'
        "    exec /bin/sleep 60\n"
        "  fi\n"
        "}\n"
        "for last; do :; done\n"
        'cmd="$*"\n'
        'case "$cmd" in\n'
        '  *"harbor-install"*)\n'
        '    block_if_matching "install-harbor"\n'
        '    echo "/home/dev/.local/bin/agent-harbor"\n'
        "    exit 0\n"
        "    ;;\n"
        '  *"harbor-upload"*)\n'
        '    block_if_matching "install-harbor"\n'
        "    cat >/dev/null\n"
        '    echo "/home/dev/.local/bin/agent-harbor"\n'
        "    exit 0\n"
        "    ;;\n"
        '  *"harbor-exec"*)\n'
        "    encoded=${last##* }\n"
        '    decoded=$(printf "%s" "$encoded" | base64 -d 2>/dev/null || printf "%s" "$encoded" | base64 -D)\n'
        '    case "$decoded" in\n'
        "      *\"'cli' 'status'\"*)\n"
        "        echo '[]'\n"
        "        exit 0\n"
        "        ;;\n"
        "      *\"'cli' 'install' 'codex'\"*) client=codex ;;\n"
        "      *\"'cli' 'install' 'claude'\"*) client=claude ;;\n"
        "      *)\n"
        '        echo \'{"id":"codex","name":"Codex","installed":false,"compatibility":"missing","can_manage_install":true}\'\n'
        "        exit 0\n"
        "        ;;\n"
        "    esac\n"
        "    source=official\n"
        '    case "$decoded" in\n'
        "      *\"'--mirror' 'cn'\"*) source=cn ;;\n"
        "    esac\n"
        '    block_if_matching "install-cli:$client"\n'
        '    if [ -f "$SHIM_DIR/fail_official" ] && [ "$(cat "$SHIM_DIR/fail_official")" = "$client" ] && [ "$source" = "official" ]; then\n'
        '      echo "Error: dial tcp releases.openai.com:443: i/o timeout" >&2\n'
        '      echo "Check server network connectivity or retry via China mirror." >&2\n'
        "      exit 1\n"
        "    fi\n"
        '    printf \'{"id":"%s","name":"%s","installed":true,"source":"harbor-managed","version":"1.2.3","compatibility":"compatible","can_manage_install":true}\\n\' "$client" "$client"\n'
        "    exit 0\n"
        "    ;;\n"
        '  *"codex-upload"*)\n'
        "    cat >/dev/null\n"
        '    echo \'{"id":"codex","name":"Codex","installed":true,"source":"harbor-managed","version":"0.175.0","compatibility":"compatible","can_manage_install":true}\'\n'
        "    exit 0\n"
        "    ;;\n"
        "  *\"remote' 'prepare\"*)\n"
        '    block_if_matching "prepare-workspace"\n'
        f'    printf \'{{"version":1,"id":"{wid}","state":"{sim_remote.state_dir}","executable":"{sim_remote.remote_executable}","session":"agent-harbor","herdr":"/usr/bin/herdr"}}\\n\'\n'
        "    exit 0\n"
        "    ;;\n"
        '  *"harbor-probe"*)\n'
        '    printf "OS=linux\\nARCH=amd64\\nHOME=/home/dev\\nHARBOR=\\nHARBOR_VERSION=\\nCODEX=\\nCODEX_VERSION=\\nHAS_CURL=1\\nHAS_TAR=1\\nHAS_SHA256=1\\nHAS_NPM=1\\n"\n'
        "    exit 0\n"
        "    ;;\n"
        "  *) ;;\n"
        "esac\n"
        + sim_remote.ssh_fallback_snippet,
        encoding="utf-8",
    )
    ssh_shim.chmod(0o700)

    bridge_home = root / "harbor"
    env["PATH"] = f"{bin_dir}:{env['PATH']}"
    env["AGENT_HARBOR_HERDR_BIN"] = str(herdr_bin)
    env["AGENT_HARBOR_BRIDGE_HOME"] = str(bridge_home)

    ws = PopupWorkspace(
        root=root,
        env=env,
        harbor_bin=harbor_bin,
        herdr_bin=herdr_bin,
        bridge_home=bridge_home,
        out_dir=out_dir,
    )

    def set_shim_hook(name: str, value: str) -> None:
        path = shim_dir / name
        if value:
            path.write_text(value, encoding="utf-8")
        elif path.exists():
            path.unlink()

    def clear_blocked_markers() -> None:
        for marker in shim_dir.glob("blocked.*"):
            marker.unlink()

    def wait_blocked(step: str, timeout: float = 15.0) -> None:
        marker = shim_dir / f"blocked.{step}"
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if marker.exists():
                return
            time.sleep(0.05)
        raise RuntimeError(f"timed out waiting for shim block marker {step!r}\n---\n{ws.capture()}")

    try:
        probe_out = ws.run([harbor_bin, "remote", "probe", "--ssh", "workbox", "--json"]).stdout
        probe_data = json.loads(probe_out)
        assert probe_data["os"] == "linux" and probe_data["arch"] == "amd64", probe_data

        ws.launch(cols=160, rows=45)

        host_plan = [
            (160, 45, "workbox", 0),
            (100, 30, "gpu-lab", 1),
            (80, 24, "edge-80", 2),
            (60, 24, "edge-60", 3),
        ]
        for cols, rows, host_name, host_idx in host_plan:
            set_shim_hook("block_step", "")
            set_shim_hook("fail_official", "")
            clear_blocked_markers()

            ws.resize(cols, rows)
            ws.keys("C-b", "a")
            ws.wait("Sessions")
            ws.keys("m")
            ws.wait("Harbor · Connections")
            ws.wait("Magpie instances")
            ws.snapshot("connections-magpie", cols)

            ws.keys("m")
            ws.wait("Remote machines")
            ws.snapshot("connections-remote-list", cols)

            ws.keys("a")
            ws.wait("1 Target")
            ws.wait("workbox")
            ws.snapshot("remote-wizard-step1", cols)

            if host_idx > 0:
                ws.keys(*(["Down"] * host_idx))
            ws.keys("Enter")
            ws.wait("2 Check & setup")
            ws.wait("linux/amd64")
            ws.wait("Method")
            ws.wait("AI CLIs")
            ws.snapshot("remote-wizard-step2", cols)

            if cols == 160:
                ws.keys("a")
                ws.wait("State directory")
                ws.snapshot("remote-wizard-step2-advanced", cols)
                ws.keys("a")

                ws.keys("Down", "Down", "Space", "Down", "Space")
                ws.wait("2 selected")
                ws.snapshot("remote-wizard-step2-cli-selected", cols)
                ws.keys("?")
                ws.wait("Page actions")
                ws.snapshot("remote-wizard-help", cols)
                ws.keys("Escape")
                ws.wait("2 Check & setup")

                set_shim_hook("block_step", "install-harbor")
                ws.keys("C-s")
                ws.wait("3 Connect")
                wait_blocked("install-harbor")
                ws.wait("Working over SSH")
                ws.snapshot("remote-wizard-step3-running", cols)

                ws.keys("Escape")
                cancelled_out = ws.wait("Setup cancelled. No machine was saved.")
                assert "Failed:" not in cancelled_out, cancelled_out
                ws.snapshot("remote-wizard-step3-cancelled", cols)

                set_shim_hook("block_step", "")
                clear_blocked_markers()
                set_shim_hook("fail_official", "claude")
                ws.keys("r")
                ws.wait("Failed:")
                ws.wait("China mirror")
                ws.snapshot("remote-wizard-step3-failed", cols)

                ws.keys("i")
                ws.wait("Diagnostic log")
                ws.wait("i/o timeout")
                ws.snapshot("remote-wizard-step3-failed-log", cols)

                ws.keys("m")
                ws.wait("100%")
                ws.wait(f'Saved "{host_name}".')
                ws.snapshot("remote-wizard-step3-done", cols)

                ws.keys("Enter")
                ws.wait("Remote machines")
                ws.wait(host_name)
                ws.snapshot("connections-remote-list-saved", cols)

            elif cols == 100:
                ws.keys("Down", "Down", "Space")
                ws.wait("1 selected")
                set_shim_hook("block_step", "install-cli:codex")
                ws.keys("C-s")
                ws.wait("3 Connect")
                wait_blocked("install-cli:codex")
                ws.snapshot("remote-wizard-step3-running", cols)

                ws.keys("Escape")
                ws.wait(f'Saved "{host_name}"')
                cancelled_out = ws.wait("in Herdr.")
                assert "Failed:" not in cancelled_out, cancelled_out
                ws.wait("Skip CLI & done")
                ws.snapshot("remote-wizard-step3-cancelled-after-save", cols)

                ws.keys("d")
                ws.wait("100%")
                ws.wait("skipped remaining")
                ws.snapshot("remote-wizard-step3-done", cols)

                ws.keys("Enter")
                ws.wait("Remote machines")
                ws.wait(host_name)

            elif cols == 80:
                ws.keys("Down", "Down", "Space")
                ws.wait("1 selected")
                set_shim_hook("fail_official", "codex")
                ws.keys("C-s")
                ws.wait("3 Connect")
                ws.wait("Failed:")
                ws.snapshot("remote-wizard-step3-failed", cols)

                ws.keys("i")
                ws.keys("PageDown", "PageDown")
                ws.wait("Diagnostic log")
                ws.snapshot("remote-wizard-step3-failed-log", cols)

                ws.keys("m")
                ws.wait("100%")
                ws.wait(f'Saved "{host_name}".')
                ws.snapshot("remote-wizard-step3-done", cols)

                ws.keys("Enter")
                ws.wait("Remote machines")

            else:
                set_shim_hook("block_step", "install-harbor")
                ws.keys("C-s")
                ws.wait("3 Connect")
                wait_blocked("install-harbor")
                ws.snapshot("remote-wizard-step3-running", cols)

                ws.keys("Escape")
                cancelled_out = ws.wait("Setup cancelled")
                assert "Failed:" not in cancelled_out, cancelled_out
                ws.snapshot("remote-wizard-step3-cancelled", cols)

                set_shim_hook("block_step", "")
                clear_blocked_markers()
                ws.keys("r")
                ws.wait("100%")
                ws.wait(f'Saved "{host_name}".')
                ws.snapshot("remote-wizard-step3-done", cols)

                ws.keys("Enter")
                ws.wait("Remote machines")

            ws.keys("Escape")
            ws.wait("Sessions")
            ws.keys("q")
            time.sleep(0.3)

        print("PASS: remote_ssh_popup verified Step 1, 2 & 3 across 160x45, 100x30, 80x24, 60x24")
    finally:
        ws.close()
        srv.shutdown()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
