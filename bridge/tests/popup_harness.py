#!/usr/bin/env python3
"""Shared Herdr 0.9.5 + tmux popup acceptance harness for isolated TUI gates.

Centralizes native binary checks, canonical macOS temp-dir handling, AF_UNIX-safe
tmux socket setup, Herdr 0.9.5 readiness + owned `herdr.sock` verification, SGR
mouse header clicks, ANSI host/path sanitization, and simulated remote Herdr
`remote-client-bridge` handshakes so individual popup tests stay concise.
"""

from __future__ import annotations

import dataclasses
import getpass
import os
import pathlib
import re
import shlex
import shutil
import stat
import subprocess
import tempfile
import time
import unicodedata
from typing import Callable

OUTER_SIZES = ((160, 45), (100, 30), (80, 24), (60, 24))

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

ANSI_CSI_RE = re.compile(r"(\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\))")


def verify_native_binary(path: pathlib.Path | str, label: str = "binary") -> pathlib.Path:
    resolved = pathlib.Path(path).resolve(strict=True)
    if not resolved.is_file() or not os.access(resolved, os.X_OK):
        raise RuntimeError(f"{label} is not an executable regular file: {resolved}")
    magic = resolved.read_bytes()[:4]
    if magic not in NATIVE_MAGICS:
        raise RuntimeError(
            f"{label} ({resolved}) is not a native ELF/Mach-O binary (magic={magic!r}); refusing wrapper scripts"
        )
    return resolved


def canonical_pwd(directory: pathlib.Path | str) -> pathlib.Path:
    out = subprocess.check_output(
        ["/bin/sh", "-c", 'cd -- "$1" && pwd -P', "sh", str(directory)],
        text=True,
    ).strip()
    return pathlib.Path(out)


def make_canonical_tempdir(prefix: str, work_root: pathlib.Path | str = "/tmp") -> pathlib.Path:
    parent = canonical_pwd(work_root)
    raw = pathlib.Path(tempfile.mkdtemp(prefix=prefix, dir=str(parent)))
    raw.chmod(0o700)
    return canonical_pwd(raw)


def cell_width(ch: str) -> int:
    if unicodedata.combining(ch):
        return 0
    if unicodedata.east_asian_width(ch) in ("W", "F"):
        return 2
    return 1


def str_cells(text: str) -> int:
    total = 0
    i = 0
    while i < len(text):
        ch = text[i]
        if i + 1 < len(text) and ord(text[i + 1]) == 0xFE0F:
            total += 2
            i += 2
            continue
        if ord(ch) in (0x2693, 0x1F6A2, 0x1F9E9, 0x1F426, 0x1F464):
            total += 2
        else:
            total += cell_width(ch)
        i += 1
    return total


def sanitize_ansi(
    raw: str,
    replacements: list[tuple[str, str]],
    scrub_words: list[str] | None = None,
) -> str:
    """Replace host paths/identifiers outside ANSI escape sequences while preserving cell width."""
    words = scrub_words if scrub_words is not None else [os.uname().nodename.split(".")[0], getpass.getuser()]
    parts = ANSI_CSI_RE.split(raw)
    out: list[str] = []
    for idx, chunk in enumerate(parts):
        if idx % 2 == 1:
            out.append(chunk)
            continue
        text = chunk
        for old, new in replacements:
            if old:
                text = text.replace(old, new)
        for word in words:
            if word and len(word) >= 3:
                text = re.sub(re.escape(word), lambda m: "x" * len(m.group(0)), text, flags=re.IGNORECASE)
        out.append(text)
    return "".join(out)


def find_owned_herdr_socket(root: pathlib.Path) -> tuple[pathlib.Path | None, tuple[int, int] | None]:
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


@dataclasses.dataclass(frozen=True)
class SimulatedRemoteHerdr:
    rhost_dir: pathlib.Path
    state_dir: str
    remote_executable: str
    env_assign: str
    ssh_fallback_snippet: str


def setup_simulated_remote_herdr(root: pathlib.Path, herdr_bin: pathlib.Path, wid: str) -> SimulatedRemoteHerdr:
    """Create an isolated simulated remote Herdr instance so real `herdr machine add` succeeds over an SSH shim."""
    rhost = root / "rh"
    for leaf in ("home", "cfg", "data", "state", "rt"):
        (rhost / leaf).mkdir(parents=True, exist_ok=True, mode=0o700)
    remote_state_dir = rhost / "harbor-state"
    (remote_state_dir / "herdr/bin").mkdir(parents=True, exist_ok=True, mode=0o700)
    remote_exec_path = remote_state_dir / f"herdr/bin/remote-herdr-{wid}"
    env_assign = (
        f"HOME={shlex.quote(str(rhost / 'home'))} "
        f"XDG_CONFIG_HOME={shlex.quote(str(rhost / 'cfg'))} "
        f"XDG_DATA_HOME={shlex.quote(str(rhost / 'data'))} "
        f"XDG_STATE_HOME={shlex.quote(str(rhost / 'state'))} "
        f"XDG_RUNTIME_DIR={shlex.quote(str(rhost / 'rt'))} "
        f"TMPDIR={shlex.quote(str(root / 'tmp'))}"
    )
    remote_exec_path.write_text(
        "#!/bin/sh\n"
        f'{env_assign} exec {shlex.quote(str(herdr_bin))} "$@"\n',
        encoding="utf-8",
    )
    remote_exec_path.chmod(0o700)
    fallback = (
        'case "$last" in\n'
        "  powershell.exe*) exit 1 ;;\n"
        '  "/bin/sh -s")\n'
        f"    {env_assign} exec /bin/sh -s\n"
        "    ;;\n"
        "  *)\n"
        f'    {env_assign} exec /bin/sh -c "$last"\n'
        "    ;;\n"
        "esac\n"
    )
    return SimulatedRemoteHerdr(
        rhost_dir=rhost,
        state_dir=str(remote_state_dir),
        remote_executable=str(remote_exec_path),
        env_assign=env_assign,
        ssh_fallback_snippet=fallback,
    )


class PopupWorkspace:
    """Isolated tmux + Herdr 0.9.5 workspace driver with socket-ownership-verified cleanup."""

    def __init__(
        self,
        root: pathlib.Path,
        env: dict[str, str],
        harbor_bin: pathlib.Path,
        herdr_bin: pathlib.Path,
        bridge_home: pathlib.Path,
        out_dir: pathlib.Path | None = None,
        cwd: pathlib.Path | None = None,
    ):
        self.root = canonical_pwd(root)
        self.env = dict(env)
        self.harbor_bin = harbor_bin
        self.herdr_bin = herdr_bin
        self.bridge_home = bridge_home
        self.out_dir = out_dir.resolve() if out_dir else None
        if self.out_dir is not None:
            self.out_dir.mkdir(parents=True, exist_ok=True)
        self.cwd = cwd or self.root
        self.tmux = shutil.which("tmux")
        if not self.tmux:
            raise RuntimeError("tmux is required")

        self.short_sock_dir: pathlib.Path | None = None
        if len(str(self.root / "tmux.sock")) > 80:
            self.short_sock_dir = make_canonical_tempdir("ahpw-", "/tmp")
            self.tmux_socket = self.short_sock_dir / "t.sock"
            short_rt = self.short_sock_dir / "rt"
            short_rt.mkdir(mode=0o700)
            self.env["XDG_RUNTIME_DIR"] = str(short_rt)
            self.env["TMUX_TMPDIR"] = str(self.short_sock_dir)
        else:
            self.tmux_socket = self.root / "tmux.sock"

        self.recorded_herdr_socket: tuple[pathlib.Path | None, tuple[int, int] | None] = (None, None)
        self.recorded_tmux_socket: tuple[pathlib.Path | None, tuple[int, int] | None] = (None, None)

    def run(self, cmd: list[str | pathlib.Path], check: bool = True, timeout: float = 30.0) -> subprocess.CompletedProcess[str]:
        res = subprocess.run(
            [str(x) for x in cmd],
            env=self.env,
            cwd=str(self.cwd),
            text=True,
            capture_output=True,
            timeout=timeout,
            check=False,
        )
        if check and res.returncode != 0:
            raise RuntimeError(
                f"command failed ({res.returncode}): {' '.join(map(str, cmd))}\nstdout:\n{res.stdout}\nstderr:\n{res.stderr}"
            )
        return res

    def tm(self, *tmux_args: str, check: bool = True) -> str:
        return self.run([self.tmux, "-f", "/dev/null", "-S", str(self.tmux_socket), *tmux_args], check=check).stdout

    def launch(self, cols: int = 160, rows: int = 45, timeout: float = 35.0) -> None:
        launcher = self.root / "launch.sh"
        launcher.write_text(
            "#!/bin/sh\n"
            + "".join(f"export {k}={shlex.quote(v)}\n" for k, v in self.env.items())
            + f"{shlex.quote(str(self.harbor_bin))}\n"
            + 'printf \'exit %s\\n\' "$?"\n'
            + "exec /bin/sh\n",
            encoding="utf-8",
        )
        launcher.chmod(0o700)
        self.tm("new-session", "-d", "-s", "app", "-x", str(cols), "-y", str(rows), "-c", str(self.cwd), str(launcher))
        t_st = self.tmux_socket.lstat()
        if not stat.S_ISSOCK(t_st.st_mode):
            raise RuntimeError(f"expected isolated tmux socket at {self.tmux_socket}")
        self.recorded_tmux_socket = (self.tmux_socket, (t_st.st_dev, t_st.st_ino))

        herdr_dir = self.bridge_home / "herdr"
        herdr_wrapper = herdr_dir / "bin" / "herdr"

        def ready(screen: str) -> bool:
            if self.recorded_herdr_socket[0] is None and herdr_dir.is_dir():
                self.recorded_herdr_socket = find_owned_herdr_socket(herdr_dir)
            if self.recorded_herdr_socket[0] is None:
                return False
            if not any(tok in screen for tok in ("Harbor ^B a", "⚓ F2", "agents")):
                return False
            if herdr_wrapper.exists():
                return self.run([herdr_wrapper, "pane", "list"], check=False, timeout=10.0).returncode == 0
            return True

        self.wait_for(ready, "Herdr 0.9.5 UI readiness & owned herdr.sock", timeout=timeout)
        if self.recorded_herdr_socket[0] is None:
            raise RuntimeError("failed to record fixture-owned Herdr socket")

    def capture(self, color: bool = False) -> str:
        return self.tm("capture-pane", "-ep" if color else "-p", "-t", "app:0.0")

    def wait_for(self, predicate: Callable[[str], bool], label: str, timeout: float = 25.0) -> str:
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            screen = self.capture()
            if predicate(screen):
                return screen
            time.sleep(0.15)
        raise RuntimeError(f"timed out waiting for {label}\n---\n{self.capture()}")

    def wait(self, text: str, timeout: float = 20.0) -> str:
        return self.wait_for(lambda s: text in s, f"text {text!r}", timeout=timeout)

    def resize(self, cols: int, rows: int) -> None:
        self.tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
        time.sleep(0.35)

    def keys(self, *items: str) -> None:
        if items and items[0] == "-l":
            self.tm("send-keys", "-t", "app:0.0", *items)
            time.sleep(0.15)
            return
        for key in items:
            self.tm("send-keys", "-t", "app:0.0", key)
            time.sleep(0.22 if key in ("Escape", "Enter") else 0.14)

    def popup_header_row(self) -> tuple[int, str]:
        lines = self.capture().splitlines()
        for idx, line in enumerate(lines):
            if "┌popup" in line and idx + 1 < len(lines):
                return idx + 1, lines[idx + 1]
        raise AssertionError(f"popup border not found in:\n{self.capture()}")

    def click_header_glyph(self, glyph: str) -> None:
        row_idx, line = self.popup_header_row()
        pos = line.rfind(glyph)
        if pos < 0:
            raise AssertionError(f"glyph {glyph!r} not found in popup header row: {line!r}")
        col_1based = str_cells(line[:pos]) + 1
        row_1based = row_idx + 1
        self.tm(
            "send-keys",
            "-t",
            "app:0.0",
            "-l",
            f"\x1b[<0;{col_1based};{row_1based}M\x1b[<0;{col_1based};{row_1based}m",
        )
        time.sleep(0.35)

    def snapshot(self, name: str, cols: int, extra_replacements: list[tuple[str, str]] | None = None) -> None:
        if self.out_dir is None:
            return
        raw = self.capture(color=True)
        root_str = str(self.root)
        padded_root = "/fixture" + "x" * max(0, len(root_str) - len("/fixture"))
        replacements = [(root_str, padded_root)]
        if extra_replacements:
            replacements.extend(extra_replacements)
        sanitized = sanitize_ansi(raw, replacements)
        (self.out_dir / f"{name}-{cols}.ansi").write_text(sanitized, encoding="utf-8")

    def close(self) -> None:
        try:
            sock_path, sock_id = self.recorded_herdr_socket
            if sock_path is not None and sock_path.exists():
                st = sock_path.lstat()
                if (st.st_dev, st.st_ino) == sock_id and sock_path.resolve().is_relative_to(self.root):
                    self.run([self.harbor_bin, "stop"], check=False, timeout=15.0)
        except Exception:
            pass
        try:
            rhost = self.root / "rh"
            if rhost.is_dir():
                for rsock in rhost.rglob("*.sock"):
                    try:
                        if stat.S_ISSOCK(rsock.lstat().st_mode) and rsock.resolve().is_relative_to(self.root):
                            self.run([self.herdr_bin, "--socket", rsock, "stop"], check=False, timeout=10.0)
                    except Exception:
                        pass
        except Exception:
            pass
        try:
            tsock, tid = self.recorded_tmux_socket
            if tsock is not None and tsock.exists():
                st = tsock.lstat()
                if (st.st_dev, st.st_ino) == tid:
                    self.tm("kill-server", check=False)
        except Exception:
            pass
        if self.short_sock_dir is not None:
            shutil.rmtree(self.short_sock_dir, ignore_errors=True)
