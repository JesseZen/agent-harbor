#!/usr/bin/env python3
"""Check the Harbor sidebar entry in the Herdr shipped in a release package."""

import fcntl
import os
from pathlib import Path
import pty
import select
import signal
import struct
import subprocess
import sys
import tempfile
import termios
import time


binary = Path(sys.argv[1]).resolve()
with tempfile.TemporaryDirectory(prefix="ah-sidebar-", dir="/tmp") as work:
    root = Path(work).resolve()
    config = root / "herdr.toml"
    config.write_text("""
onboarding = false

[update]
version_check = false
manifest_check = false

[ui]
sidebar_width = 34
sidebar_start_collapsed = false
mouse_capture = true

[[keys.command]]
key = ["prefix+a", "f2"]
type = "popup"
command = "printf HARBOR_RELEASE_POPUP; sleep 10"
description = "Agent Harbor sessions"
""")
    env = {
        "HOME": str(root),
        "PATH": "/usr/bin:/bin",
        "SHELL": "/bin/sh",
        "TERM": "xterm-256color",
        "LANG": "en_US.UTF-8" if sys.platform == "darwin" else "C.UTF-8",
        "HERDR_CONFIG_PATH": str(config),
    }
    for name in ("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"):
        path = root / name.removeprefix("XDG_").lower()
        path.mkdir(mode=0o700)
        env[name] = str(path)
    args = [str(binary), "--session", "harbor-sidebar"]
    with (root / "server.log").open("wb") as log:
        server = subprocess.Popen(
            [*args, "server"], env=env, cwd=root, stdin=subprocess.DEVNULL,
            stdout=log, stderr=subprocess.STDOUT,
        )
    try:
        deadline = time.monotonic() + 10
        socket = Path(env["XDG_CONFIG_HOME"]) / "herdr/sessions/harbor-sidebar/herdr.sock"
        while not socket.is_socket():
            if server.poll() is not None or time.monotonic() > deadline:
                raise RuntimeError("Herdr server did not start: " + (root / "server.log").read_text())
            time.sleep(0.1)
        pid, fd = pty.fork()
        if pid == 0:
            os.chdir(root)
            os.execve(binary, args, env)
        try:
            fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 30, 120, 0, 0))
            output = bytearray()
            deadline = time.monotonic() + 10
            while time.monotonic() < deadline:
                if not select.select([fd], [], [], 0.2)[0]:
                    continue
                data = os.read(fd, 65536)
                if not data:
                    break
                output.extend(data)
                if "⚓".encode() in output:
                    print("PASS packaged Herdr displays the Harbor sidebar entry")
                    break
            if "⚓".encode() not in output:
                raise RuntimeError(
                    "Harbor sidebar entry missing from packaged Herdr\n"
                    + output[-2500:].decode(errors="replace")
                )
        finally:
            try:
                os.kill(pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
            os.close(fd)
            os.waitpid(pid, 0)
    finally:
        if server.poll() is None:
            server.terminate()
        try:
            server.wait(timeout=10)
        except subprocess.TimeoutExpired:
            server.kill()
            server.wait()
