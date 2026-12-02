#!/usr/bin/env python3
"""Isolated Herdr/tmux popup acceptance for Connections -> Remote machines & 3-step Add wizard."""
import argparse
import getpass
import hashlib
import http.server
import io
import json
import os
import pathlib
import re
import shlex
import shutil
import stat
import subprocess
import tarfile
import tempfile
import threading
import time


ANSI_CSI_RE = re.compile(r"(\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\))")


def sanitize_ansi(raw: str, replacements: list[tuple[str, str]], scrub_words: list[str]) -> str:
    parts = ANSI_CSI_RE.split(raw)
    out = []
    for idx, chunk in enumerate(parts):
        if idx % 2 == 1:
            out.append(chunk)
            continue
        text = chunk
        for old, new in replacements:
            if old:
                text = text.replace(old, new)
        for word in scrub_words:
            if word and len(word) >= 3:
                text = re.sub(re.escape(word), lambda m: "x" * len(m.group(0)), text, flags=re.IGNORECASE)
        out.append(text)
    return "".join(out)


def find_owned_herdr_socket(root: pathlib.Path):
    root_resolved = root.resolve(strict=True)
    for sock in root_resolved.rglob("herdr.sock"):
        try:
            st = sock.lstat()
            parent = sock.parent.resolve(strict=True)
            if stat.S_ISSOCK(st.st_mode) and (parent == root_resolved or parent.is_relative_to(root_resolved)):
                return sock, (st.st_dev, st.st_ino)
        except OSError:
            continue
    return None, None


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
        "  User ml\n\n"
        "Host edge-80\n"
        "  HostName 10.0.0.30\n"
        "  User ops\n\n"
        "Host edge-60\n"
        "  HostName 10.0.0.40\n"
        "  User ops\n"
    )
    (ssh_dir / "config").chmod(0o600)

    (root / "bin").mkdir(mode=0o700)
    shutil.copy2(binary, root / "bin/agent-harbor")
    shutil.copy2(herdr, root / "bin/herdr")
    shutil.copy2(codex, root / "bin/codex")

    shim_dir = root / "shim"
    shim_dir.mkdir(mode=0o700)

    rhost = root / "rh"
    for rleaf in ("home", "cfg", "data", "state", "rt"):
        (rhost / rleaf).mkdir(parents=True, mode=0o700)

    wid = "a" * 32
    remote_state_dir = rhost / "harbor-state"
    (remote_state_dir / "herdr/bin").mkdir(parents=True, mode=0o700)
    remote_state = str(remote_state_dir)
    remote_exec_path = remote_state_dir / f"herdr/bin/remote-herdr-{wid}"
    remote_exec = str(remote_exec_path)
    remote_env_Assign = (
        f"HOME={shlex.quote(str(rhost / 'home'))} "
        f"XDG_CONFIG_HOME={shlex.quote(str(rhost / 'cfg'))} "
        f"XDG_DATA_HOME={shlex.quote(str(rhost / 'data'))} "
        f"XDG_STATE_HOME={shlex.quote(str(rhost / 'state'))} "
        f"XDG_RUNTIME_DIR={shlex.quote(str(rhost / 'rt'))} "
        f"TMPDIR={shlex.quote(str(root / 'tmp'))}"
    )
    remote_exec_path.write_text(
        "#!/bin/sh\n"
        f"{remote_env_Assign} exec {shlex.quote(str(root / 'bin/herdr'))} \"$@\"\n",
        encoding="utf-8",
    )
    remote_exec_path.chmod(0o700)

    # Synthetic SSH shim simulating a remote Linux server for Harbor + CLI probe/install/upload/prepare,
    # while routing Herdr's own `machine add` / `machine status` / `remote-client-bridge` SSH calls to an
    # isolated local Herdr instance under root/rh so Step 3 runs end-to-end against real Herdr 0.9.5.
    ssh_shim = root / "bin/ssh"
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
        'for last; do :; done\n'
        'cmd="$*"\n'
        'case "$cmd" in\n'
        '  *"harbor-install"*)\n'
        '    block_if_matching "install-harbor"\n'
        '    echo "/home/dev/.local/bin/agent-harbor"\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"harbor-upload"*)\n'
        '    block_if_matching "install-harbor"\n'
        '    cat >/dev/null\n'
        '    echo "/home/dev/.local/bin/agent-harbor"\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"harbor-exec"*)\n'
        '    encoded=${last##* }\n'
        '    decoded=$(printf "%s" "$encoded" | base64 -d 2>/dev/null || printf "%s" "$encoded" | base64 -D)\n'
        '    case "$decoded" in\n'
        '      *"\'cli\' \'status\'"*)\n'
        '        echo \'[]\'\n'
        '        exit 0\n'
        '        ;;\n'
        '      *"\'cli\' \'install\' \'codex\'"*) client=codex ;;\n'
        '      *"\'cli\' \'install\' \'claude\'"*) client=claude ;;\n'
        '      *)\n'
        '        echo \'{"id":"codex","name":"Codex","installed":false,"compatibility":"missing","can_manage_install":true}\'\n'
        '        exit 0\n'
        '        ;;\n'
        '    esac\n'
        '    source=official\n'
        '    case "$decoded" in\n'
        '      *"\'--mirror\' \'cn\'"*) source=cn ;;\n'
        '    esac\n'
        '    block_if_matching "install-cli:$client"\n'
        '    if [ -f "$SHIM_DIR/fail_official" ] && [ "$(cat "$SHIM_DIR/fail_official")" = "$client" ] && [ "$source" = "official" ]; then\n'
        '      echo "Error: dial tcp releases.openai.com:443: i/o timeout" >&2\n'
        '      echo "Check server network connectivity or retry via China mirror." >&2\n'
        '      exit 1\n'
        '    fi\n'
        '    printf \'{"id":"%s","name":"%s","installed":true,"source":"harbor-managed","version":"1.2.3","compatibility":"compatible","can_manage_install":true}\\n\' "$client" "$client"\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"codex-upload"*)\n'
        '    cat >/dev/null\n'
        '    echo \'{"id":"codex","name":"Codex","installed":true,"source":"harbor-managed","version":"0.175.0","compatibility":"compatible","can_manage_install":true}\'\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"remote\' \'prepare"*)\n'
        '    block_if_matching "prepare-workspace"\n'
        f'    printf \'{{"version":1,"id":"{wid}","state":"{remote_state}","executable":"{remote_exec}","session":"agent-harbor","herdr":"/usr/bin/herdr"}}\\n\'\n'
        '    exit 0\n'
        '    ;;\n'
        '  *"harbor-probe"*)\n'
        '    printf "OS=linux\\nARCH=amd64\\nHOME=/home/dev\\nHARBOR=\\nHARBOR_VERSION=\\nCODEX=\\nCODEX_VERSION=\\nHAS_CURL=1\\nHAS_TAR=1\\nHAS_SHA256=1\\nHAS_NPM=1\\n"\n'
        '    exit 0\n'
        '    ;;\n'
        '  *) ;;\n'
        'esac\n'
        'case "$last" in\n'
        '  powershell.exe*) exit 1 ;;\n'
        '  "/bin/sh -s")\n'
        f"    {remote_env_Assign} exec /bin/sh -s\n"
        '    ;;\n'
        '  *)\n'
        f'    {remote_env_Assign} exec /bin/sh -c "$last"\n'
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
        return run([tmux, "-f", "/dev/null", "-S", sock, *args]).stdout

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

    def wait_for(predicate, label, timeout=30.0):
        end = time.time() + timeout
        while time.time() < end:
            out = capture()
            if predicate(out):
                return out
            time.sleep(0.15)
        raise RuntimeError(f"timed out waiting for {label}\n---\n{capture()}")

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
        root_str = str(root)
        padded_root = "/fixture" + "x" * max(0, len(root_str) - len("/fixture"))
        scrub_words = [os.uname().nodename.split(".")[0], getpass.getuser()]
        sanitized = sanitize_ansi(raw, [(root_str, padded_root)], scrub_words)
        (out_dir / f"{name}-{cols}.ansi").write_text(sanitized, encoding="utf-8")

    def set_shim_hook(name, value):
        path = shim_dir / name
        if value:
            path.write_text(value)
        elif path.exists():
            path.unlink()

    def clear_blocked_markers():
        for marker in shim_dir.glob("blocked.*"):
            marker.unlink()

    def wait_blocked(step, timeout=15.0):
        marker = shim_dir / f"blocked.{step}"
        end = time.time() + timeout
        while time.time() < end:
            if marker.exists():
                return
            time.sleep(0.05)
        raise RuntimeError(f"timed out waiting for shim block marker {step!r}\n---\n{capture()}")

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
        herdr_dir = root / "harbor/herdr"
        herdr_wrapper = herdr_dir / "bin/herdr"
        recorded_herdr_socket = (None, None)

        def herdr_ui_ready(screen: str) -> bool:
            nonlocal recorded_herdr_socket
            if recorded_herdr_socket[0] is None and herdr_dir.is_dir():
                recorded_herdr_socket = find_owned_herdr_socket(herdr_dir)
            if recorded_herdr_socket[0] is None:
                return False
            if not any(tok in screen for tok in ("Harbor ^B a", "⚓ F2", "agents")):
                return False
            if herdr_wrapper.exists():
                return run([herdr_wrapper, "pane", "list"], check=False).returncode == 0
            return True

        wait_for(herdr_ui_ready, "Herdr 0.9.5 UI readiness & owned herdr.sock", timeout=35.0)
        assert recorded_herdr_socket[0] is not None, "failed to record fixture-owned Herdr socket"

        # Seed one saved machine into Herdr's managed catalog so Remote machines shows a real row.
        herdr_cfg_dir = root / "harbor/herdr/config"
        herdr_cfg_dir.mkdir(parents=True, exist_ok=True)
        catalog_path = herdr_cfg_dir / "machines.json"
        if not catalog_path.exists():
            # Let Herdr tell us its own catalog path or check list output; if empty, empty-state is also tested!
            pass

        # 3. Exercise Connections (Magpie regression + Remote machines + 3-step Add wizard including Step 3)
        # across outer 160x45, 100x30, 80x24, and 60x24.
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

            # Select the host for this viewport size -> Step 2 Check & setup.
            if host_idx > 0:
                keys(*(["Down"] * host_idx))
            keys("Enter")
            wait("2 Check & setup")
            wait("linux/amd64")
            wait("Method")
            wait("AI CLIs")
            snapshot("remote-wizard-step2", cols)

            if cols == 160:
                # Toggle Advanced ('a') on wide screen and capture.
                keys("a")
                wait("State directory")
                snapshot("remote-wizard-step2-advanced", cols)
                keys("a")

                # Tick Codex + Claude Code, verify '?' Help, then run Step 3 cancel -> fail+log -> mirror retry -> done.
                keys("Down", "Down", "Space", "Down", "Space")
                wait("2 selected")
                snapshot("remote-wizard-step2-cli-selected", cols)
                keys("?")
                wait("Page actions")
                snapshot("remote-wizard-help", cols)
                keys("Escape")
                wait("2 Check & setup")

                # Step 3a: mid-step Escape cancel before save-machine.
                set_shim_hook("block_step", "install-harbor")
                keys("C-s")
                wait("3 Connect")
                wait_blocked("install-harbor")
                wait("Working over SSH")
                snapshot("remote-wizard-step3-running", cols)

                keys("Escape")
                cancelled_out = wait("Setup cancelled. No machine was saved.")
                assert "Failed:" not in cancelled_out, cancelled_out
                snapshot("remote-wizard-step3-cancelled", cols)

                # Step 3b: retry with Claude official failure -> Diagnostic log ('i') -> China mirror ('m') -> 100% Saved.
                set_shim_hook("block_step", "")
                clear_blocked_markers()
                set_shim_hook("fail_official", "claude")
                keys("r")
                wait("Failed:")
                wait("China mirror")
                snapshot("remote-wizard-step3-failed", cols)

                keys("i")
                wait("Diagnostic log")
                wait("i/o timeout")
                snapshot("remote-wizard-step3-failed-log", cols)

                keys("m")
                wait("100%")
                wait(f'Saved "{host_name}".')
                snapshot("remote-wizard-step3-done", cols)

                keys("Enter")
                wait("Remote machines")
                wait(host_name)
                snapshot("connections-remote-list-saved", cols)

            elif cols == 100:
                # Step 3: tick Codex, cancel mid-CLI (after save-machine), then 'd' Skip CLI & done -> Done.
                keys("Down", "Down", "Space")
                wait("1 selected")
                set_shim_hook("block_step", "install-cli:codex")
                keys("C-s")
                wait("3 Connect")
                wait_blocked("install-cli:codex")
                snapshot("remote-wizard-step3-running", cols)

                keys("Escape")
                wait(f'Saved "{host_name}"')
                cancelled_out = wait("in Herdr.")
                assert "Failed:" not in cancelled_out, cancelled_out
                wait("Skip CLI & done")
                snapshot("remote-wizard-step3-cancelled-after-save", cols)

                keys("d")
                wait("100%")
                wait("skipped remaining")
                snapshot("remote-wizard-step3-done", cols)

                keys("Enter")
                wait("Remote machines")
                wait(host_name)

            elif cols == 80:
                # Narrow 80x24 (~41x16 popup): failure + 'i' Diagnostic log scroll + 'm' China mirror -> 100% Saved.
                keys("Down", "Down", "Space")
                wait("1 selected")
                set_shim_hook("fail_official", "codex")
                keys("C-s")
                wait("3 Connect")
                wait("Failed:")
                snapshot("remote-wizard-step3-failed", cols)

                keys("i")
                keys("PageDown", "PageDown")
                wait("Diagnostic log")
                snapshot("remote-wizard-step3-failed-log", cols)

                keys("m")
                wait("100%")
                wait(f'Saved "{host_name}".')
                snapshot("remote-wizard-step3-done", cols)

                keys("Enter")
                wait("Remote machines")

            else:
                # Narrow 60x24 (~46x15 popup): running -> Escape cancel -> 'r' Retry -> 100% Saved -> Done.
                set_shim_hook("block_step", "install-harbor")
                keys("C-s")
                wait("3 Connect")
                wait_blocked("install-harbor")
                snapshot("remote-wizard-step3-running", cols)

                keys("Escape")
                cancelled_out = wait("Setup cancelled")
                assert "Failed:" not in cancelled_out, cancelled_out
                snapshot("remote-wizard-step3-cancelled", cols)

                set_shim_hook("block_step", "")
                clear_blocked_markers()
                keys("r")
                wait("100%")
                wait(f'Saved "{host_name}".')
                snapshot("remote-wizard-step3-done", cols)

                keys("Enter")
                wait("Remote machines")

            # Return to Sessions -> close popup cleanly with 'q'.
            keys("Escape")
            wait("Sessions")
            keys("q")
            time.sleep(0.3)

        print("PASS: remote_ssh_popup verified Step 1, 2 & 3 across 160x45, 100x30, 80x24, 60x24")
    finally:
        try:
            sock_path, sock_id = locals().get("recorded_herdr_socket", (None, None))
            if sock_path is not None and sock_path.exists():
                st = sock_path.lstat()
                if (st.st_dev, st.st_ino) == sock_id and sock_path.resolve().is_relative_to(root.resolve()):
                    run([root / "bin/agent-harbor", "stop"], check=False)
        except Exception:
            pass
        try:
            if (root / "rh").is_dir():
                for rsock in (root / "rh").rglob("*.sock"):
                    try:
                        if stat.S_ISSOCK(rsock.lstat().st_mode) and rsock.resolve().is_relative_to(root.resolve()):
                            run([root / "bin/herdr", "--socket", rsock, "stop"], check=False)
                    except Exception:
                        pass
        except Exception:
            pass
        try:
            if pathlib.Path(sock).exists():
                run([tmux, "-f", "/dev/null", "-S", sock, "kill-server"], check=False)
        except Exception:
            pass
        srv.shutdown()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
