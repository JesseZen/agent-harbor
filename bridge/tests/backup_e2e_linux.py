#!/usr/bin/env python3
"""Isolated end-to-end acceptance gate for Harbor backup, WebDAV cloud sync, rollback, and cross-host restore."""

import argparse
import errno
import fcntl
import json
import os
import pathlib
import pty
import re
import shutil
import signal
import sqlite3
import stat
import struct
import subprocess
import tempfile
import termios
import threading
import time
import urllib.error
import urllib.request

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

SYNTHETIC_CLAUDE_SSD_STUB = r'''#!/bin/sh
case "$*" in
--version) echo '2.1.332 (Claude Code)';;
'auth status --json')
    printf '{"loggedIn":false,"configDirectory":"%s"}\n' "${CLAUDE_CONFIG_DIR:-/tmp}"
    exit 1;;
'agents --json') echo '[]';;
*) exit 0;;
esac
'''


def parse_args():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=pathlib.Path, help="Candidate native agent-harbor binary")
    parser.add_argument("--herdr", required=True, type=pathlib.Path, help="Verified native herdr 0.9.5 binary")
    parser.add_argument("--restic", required=True, type=pathlib.Path, help="Real restic executable")
    parser.add_argument("--rclone", required=True, type=pathlib.Path, help="Real rclone executable")
    parser.add_argument("--sqlite3", type=pathlib.Path, default=None, help="Optional sqlite3 executable (defaults to PATH)")
    parser.add_argument("--codex", type=pathlib.Path, default=None, help="Optional native codex binary")
    parser.add_argument("--claude", type=pathlib.Path, default=None, help="Optional native claude binary")
    parser.add_argument("--magpie", type=pathlib.Path, default=None, help="Optional native magpie binary")
    parser.add_argument("--work-root", type=pathlib.Path, default=pathlib.Path("/tmp"), help="Parent directory for isolated fixture state")
    return parser.parse_args()


def verify_executable(path: pathlib.Path, label: str) -> pathlib.Path:
    resolved = path.resolve(strict=True)
    if not resolved.is_file() or not os.access(resolved, os.X_OK):
        raise RuntimeError(f"{label} is not an executable regular file: {resolved}")
    return resolved


def verify_native_executable(path: pathlib.Path, label: str) -> pathlib.Path:
    resolved = verify_executable(path, label)
    with resolved.open("rb") as fh:
        magic = fh.read(4)
    if magic not in NATIVE_MAGICS:
        raise RuntimeError(
            f"{label} ({resolved}) is not a native ELF/Mach-O binary (magic={magic!r}); refusing wrapper scripts"
        )
    return resolved


def canonical_pwd(directory: pathlib.Path) -> pathlib.Path:
    out = subprocess.check_output(["/bin/sh", "-c", "cd -- \"$1\" && pwd -P", "sh", str(directory)], text=True).strip()
    return pathlib.Path(out)


def write_private_file(path: pathlib.Path, content: str | bytes, mode: int = 0o600):
    path.parent.mkdir(parents=True, mode=0o700, exist_ok=True)
    if isinstance(content, bytes):
        path.write_bytes(content)
    else:
        path.write_text(content, encoding="utf-8")
    path.chmod(mode)


def write_private_json(path: pathlib.Path, payload, mode: int = 0o600):
    write_private_file(path, json.dumps(payload, indent=2) + "\n", mode=mode)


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


class LoopbackWebDAV:
    """Fixture-owned `rclone serve webdav` on 127.0.0.1:0."""

    def __init__(self, rclone_bin: pathlib.Path, serve_dir: pathlib.Path, env: dict[str, str]):
        self.rclone_bin = rclone_bin
        self.serve_dir = serve_dir
        self.env = env
        self.proc = None
        self.url = None
        self.logs = []
        self._ready = threading.Event()
        self._thread = None

    def start(self) -> str:
        self.serve_dir.mkdir(parents=True, mode=0o700, exist_ok=True)
        # Pre-create the backup subfolder on the WebDAV root so restic init works across rclone versions.
        (self.serve_dir / "harbor-backup").mkdir(mode=0o700, exist_ok=True)
        self.proc = subprocess.Popen(
            [
                str(self.rclone_bin),
                "serve",
                "webdav",
                "--addr",
                "127.0.0.1:0",
                "--no-modtime",
                str(self.serve_dir),
            ],
            env=self.env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
            start_new_session=True,
        )

        def reader():
            url_re = re.compile(r"http://127\.0\.0\.1:(\d+)/?")
            assert self.proc.stdout is not None
            for line in self.proc.stdout:
                self.logs.append(line.rstrip("\n"))
                if not self._ready.is_set():
                    m = url_re.search(line)
                    if m:
                        self.url = f"http://127.0.0.1:{m.group(1)}/"
                        self._ready.set()

        self._thread = threading.Thread(target=reader, daemon=True)
        self._thread.start()

        deadline = time.monotonic() + 20.0
        while time.monotonic() < deadline:
            if self._ready.is_set():
                break
            if self.proc.poll() is not None:
                raise RuntimeError(f"rclone serve webdav exited early ({self.proc.returncode}):\n" + "\n".join(self.logs))
            time.sleep(0.1)
        if not self.url:
            raise RuntimeError("timed out waiting for rclone serve webdav loopback URL:\n" + "\n".join(self.logs))

        # Verify HTTP reachability on loopback.
        http_deadline = time.monotonic() + 10.0
        while time.monotonic() < http_deadline:
            try:
                req = urllib.request.Request(self.url, method="OPTIONS")
                with urllib.request.urlopen(req, timeout=2.0) as resp:
                    if resp.status < 500:
                        return self.url
            except urllib.error.HTTPError as exc:
                if exc.code < 500:
                    return self.url
            except OSError:
                time.sleep(0.1)
        raise RuntimeError(f"rclone serve webdav did not respond at {self.url}")

    def stop(self):
        if self.proc is None:
            return
        try:
            if self.proc.poll() is None:
                os.killpg(self.proc.pid, signal.SIGTERM)
                try:
                    self.proc.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    os.killpg(self.proc.pid, signal.SIGKILL)
                    self.proc.wait(timeout=5)
        except ProcessLookupError:
            pass
        finally:
            if self.proc.stdout:
                try:
                    self.proc.stdout.close()
                except OSError:
                    pass
            self.proc = None


def make_workspace_env(
    root: pathlib.Path,
    name: str,
    bin_dir: pathlib.Path,
    herdr_bin: pathlib.Path,
    restic_bin: pathlib.Path,
    rclone_bin: pathlib.Path,
    sqlite3_bin: pathlib.Path,
    bridge_home: pathlib.Path,
) -> dict[str, str]:
    sub = root / f"env-{name}"
    sub.mkdir(mode=0o700, exist_ok=True)
    env = {
        "PATH": f"{bin_dir}:/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "LANG": "C.UTF-8",
        "AGENT_HARBOR_HERDR_BIN": str(herdr_bin),
        "AGENT_HARBOR_BRIDGE_HOME": str(bridge_home),
        "AGENT_HARBOR_RESTIC_BIN": str(restic_bin),
        "AGENT_HARBOR_RCLONE_BIN": str(rclone_bin),
        "AGENT_HARBOR_SQLITE3_BIN": str(sqlite3_bin),
        "DISABLE_AUTOUPDATER": "1",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
        "DISABLE_TELEMETRY": "1",
    }
    for key, leaf in (
        ("HOME", "home"),
        ("XDG_CONFIG_HOME", "config"),
        ("XDG_DATA_HOME", "data"),
        ("XDG_STATE_HOME", "state"),
        ("XDG_CACHE_HOME", "cache"),
        ("XDG_RUNTIME_DIR", "runtime"),
        ("TMPDIR", "tmp"),
        ("CODEX_HOME", "codex"),
        ("CODEX_SQLITE_HOME", "sqlite"),
        ("CLAUDE_CONFIG_DIR", "claude"),
    ):
        d = sub / leaf
        d.mkdir(mode=0o700, exist_ok=True)
        env[key] = str(d)
    write_private_file(sub / "codex/config.toml", "check_for_update_on_startup = false\n")
    return env


def run_cmd(cmd, env, cwd, check=True, timeout=90, stdin_text=None):
    res = subprocess.run(
        list(map(str, cmd)),
        env=env,
        cwd=str(cwd),
        input=stdin_text,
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


def restic_env(base_env: dict[str, str], pw_file: pathlib.Path, rclone_conf: pathlib.Path | None = None) -> dict[str, str]:
    env = dict(base_env)
    for k in list(env):
        if k.startswith("RESTIC_") or k == "RCLONE_CONFIG":
            env.pop(k, None)
    env["RESTIC_PASSWORD_FILE"] = str(pw_file)
    if rclone_conf is not None:
        env["RCLONE_CONFIG"] = str(rclone_conf)
    return env


def restic_ls_paths(
    restic_bin: pathlib.Path,
    rclone_bin: pathlib.Path,
    repo: str,
    snapshot_id: str,
    base_env: dict[str, str],
    pw_file: pathlib.Path,
    rclone_conf: pathlib.Path,
    cwd: pathlib.Path,
) -> set[str]:
    cmd = [restic_bin, "-r", repo, "-o", f"rclone.program={rclone_bin}", "ls", "--json", snapshot_id]
    out = run_cmd(cmd, restic_env(base_env, pw_file, rclone_conf), cwd, timeout=60).stdout
    paths = set()
    for line in out.splitlines():
        line = line.strip()
        if not line:
            continue
        obj = json.loads(line)
        if obj.get("path"):
            paths.add(obj["path"])
    return paths


def start_pty_herdr_workspace(harbor_bin: pathlib.Path, env: dict[str, str], bridge_home: pathlib.Path, cwd: pathlib.Path):
    """Launch an isolated Harbor/Herdr workspace in a real PTY and record its owned Herdr socket."""
    master_fd, slave_fd = pty.openpty()
    fcntl.ioctl(slave_fd, termios.TIOCSWINSZ, struct.pack("HHHH", 24, 80, 0, 0))
    proc = subprocess.Popen(
        [str(harbor_bin)],
        stdin=slave_fd,
        stdout=slave_fd,
        stderr=slave_fd,
        env=env,
        cwd=str(cwd),
        start_new_session=True,
    )
    os.close(slave_fd)

    stop_drain = threading.Event()

    def drain():
        while not stop_drain.is_set():
            try:
                data = os.read(master_fd, 4096)
                if not data:
                    break
            except OSError as exc:
                if exc.errno in (errno.EIO, errno.EBADF):
                    break
                time.sleep(0.05)

    drain_thread = threading.Thread(target=drain, daemon=True)
    drain_thread.start()

    wrapper = bridge_home / "herdr/bin/herdr"
    recorded_socket = (None, None)
    deadline = time.monotonic() + 25.0
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            stop_drain.set()
            try:
                os.close(master_fd)
            except OSError:
                pass
            raise RuntimeError(f"Harbor PTY workspace exited early ({proc.returncode})")
        if recorded_socket[0] is None:
            recorded_socket = find_owned_herdr_socket(bridge_home)
        if recorded_socket[0] is not None and wrapper.exists():
            probe = run_cmd([wrapper, "pane", "list"], env, cwd, check=False, timeout=10)
            if probe.returncode == 0:
                return proc, master_fd, stop_drain, recorded_socket
        time.sleep(0.15)

    stop_drain.set()
    try:
        os.killpg(proc.pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    try:
        os.close(master_fd)
    except OSError:
        pass
    raise RuntimeError(f"timed out waiting for isolated Herdr workspace under {bridge_home}")


def stop_owned_herdr_socket(
    harbor_bin: pathlib.Path,
    env: dict[str, str],
    cwd: pathlib.Path,
    bridge_home: pathlib.Path,
    recorded_socket,
    check: bool = True,
):
    sock_path, sock_id = recorded_socket
    if sock_path is None or sock_id is None or not sock_path.exists():
        return None
    st = sock_path.lstat()
    sock_parent = sock_path.parent.resolve(strict=True)
    bridge_resolved = bridge_home.resolve(strict=True)
    if not stat.S_ISSOCK(st.st_mode) or (st.st_dev, st.st_ino) != sock_id:
        raise RuntimeError(f"Refusing to stop Herdr socket whose identity changed: {sock_path}")
    if not str(sock_parent).startswith(str(bridge_resolved) + os.sep):
        raise RuntimeError(f"Refusing to stop unowned Herdr socket outside fixture: {sock_parent}")
    return run_cmd([harbor_bin, "stop"], env, cwd, check=check, timeout=45)


def main():
    args = parse_args()
    binary_src = verify_native_executable(args.binary, "--binary")
    herdr_src = verify_native_executable(args.herdr, "--herdr")
    restic_src = verify_executable(args.restic, "--restic")
    rclone_src = verify_executable(args.rclone, "--rclone")

    if args.sqlite3 is not None:
        sqlite3_src = verify_executable(args.sqlite3, "--sqlite3")
    else:
        found_sqlite3 = shutil.which("sqlite3")
        if not found_sqlite3:
            raise RuntimeError("sqlite3 executable is required (pass --sqlite3 or install sqlite3 on PATH)")
        sqlite3_src = verify_executable(pathlib.Path(found_sqlite3), "PATH sqlite3")

    codex_src = verify_native_executable(args.codex, "--codex") if args.codex else None
    claude_src = verify_native_executable(args.claude, "--claude") if args.claude else None
    magpie_src = verify_native_executable(args.magpie, "--magpie") if args.magpie else None

    work_root = canonical_pwd(args.work_root)
    if not work_root.is_dir():
        raise RuntimeError(f"--work-root is not a directory: {work_root}")

    raw_root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-backup-e2e-", dir=str(work_root)))
    raw_root.chmod(0o700)
    root = canonical_pwd(raw_root)

    webdav = None
    ssd_pty = None
    ssd_recorded_socket = (None, None)
    ssd_env = None
    ssd_bridge = None
    harbor_bin = None

    try:
        bin_dir = root / "bin"
        bin_dir.mkdir(mode=0o700)
        harbor_bin = bin_dir / "agent-harbor"
        herdr_bin = bin_dir / "herdr"
        restic_bin = bin_dir / "restic"
        rclone_bin = bin_dir / "rclone"
        sqlite3_bin = bin_dir / "sqlite3"

        for src, dst in (
            (binary_src, harbor_bin),
            (herdr_src, herdr_bin),
            (restic_src, restic_bin),
            (rclone_src, rclone_bin),
            (sqlite3_src, sqlite3_bin),
        ):
            shutil.copy2(src, dst)
            dst.chmod(0o700)

        codex_bin = None
        if codex_src is not None:
            codex_bin = bin_dir / "codex"
            shutil.copy2(codex_src, codex_bin)
            codex_bin.chmod(0o700)

        claude_bin = None
        if claude_src is not None:
            claude_bin = bin_dir / "claude"
            shutil.copy2(claude_src, claude_bin)
            claude_bin.chmod(0o700)

        magpie_bin = None
        if magpie_src is not None:
            magpie_bin = bin_dir / "magpie"
            shutil.copy2(magpie_src, magpie_bin)
            magpie_bin.chmod(0o700)

        # Verify tool versions in isolated env.
        base_probe_env = {"PATH": f"{bin_dir}:/usr/bin:/bin", "HOME": str(root)}
        herdr_ver = run_cmd([herdr_bin, "--version"], base_probe_env, root, timeout=15).stdout.strip()
        assert herdr_ver == "herdr 0.9.5", f"expected native herdr 0.9.5, got {herdr_ver!r}"
        restic_ver = run_cmd([restic_bin, "version"], base_probe_env, root, timeout=15).stdout.strip()
        rclone_ver = run_cmd([rclone_bin, "version"], base_probe_env, root, timeout=15).stdout.splitlines()[0].strip()
        sqlite_ver = run_cmd([sqlite3_bin, "--version"], base_probe_env, root, timeout=15).stdout.strip()
        print(f"TOOLS verified: {herdr_ver} | {restic_ver} | {rclone_ver} | sqlite3 {sqlite_ver}", flush=True)

        # Start loopback `rclone serve webdav` server on 127.0.0.1:0.
        webdav_dir = root / "webdav-store"
        webdav_env = {"PATH": f"{bin_dir}:/usr/bin:/bin", "HOME": str(root / "webdav-home"), "TMPDIR": str(root / "webdav-tmp")}
        (root / "webdav-home").mkdir(mode=0o700)
        (root / "webdav-tmp").mkdir(mode=0o700)
        webdav = LoopbackWebDAV(rclone_bin, webdav_dir, webdav_env)
        webdav_url = webdav.start()
        print(f"PASS loopback WebDAV server started at {webdav_url}", flush=True)

        # Prepare protected secret files inside a dedicated project tree (`nested_secret_proj`)
        # to prove protected-path exclusion even when password_file / rclone.conf sit inside a project tree,
        # plus keep a separate copy under `cloud_creds` for Gate 6 after container destruction.
        nested_secret_proj = root / "nested-secret-project"
        nested_secret_proj.mkdir(mode=0o700)
        pw_file = nested_secret_proj / "repo.pw"
        rclone_conf = nested_secret_proj / "rclone.conf"
        passphrase = "harbor-e2e-webdav-passphrase-2026\n"
        rclone_conf_text = f"[cloud]\ntype = webdav\nurl = {webdav_url}\nvendor = other\n"
        write_private_file(pw_file, passphrase, mode=0o600)
        write_private_file(rclone_conf, rclone_conf_text, mode=0o600)
        # Attempt to force-include secrets via .harbor-backup-include; protected-path rules must win.
        write_private_file(nested_secret_proj / ".harbor-backup-include", "repo.pw\nrclone.conf\n", mode=0o600)
        write_private_file(nested_secret_proj / "notes.txt", "nested project note\n", mode=0o600)

        cloud_creds_dir = root / "cloud-creds"
        cloud_creds_dir.mkdir(mode=0o700)
        cloud_pw_file = cloud_creds_dir / "cloud.pw"
        cloud_rclone_conf = cloud_creds_dir / "cloud-rclone.conf"
        write_private_file(cloud_pw_file, passphrase, mode=0o600)
        write_private_file(cloud_rclone_conf, rclone_conf_text, mode=0o600)

        cloud_repo = "rclone:cloud:harbor-backup"

        # Source workspace (bridge_home_1) & main project tree.
        bridge_1 = root / "bridge1"
        bridge_1.mkdir(mode=0o700)
        write_private_file(bridge_1 / ".agent-harbor-bridge", "agent-harbor-bridge-state-v1\n", mode=0o600)
        env_1 = make_workspace_env(root, "ws1", bin_dir, herdr_bin, restic_bin, rclone_bin, sqlite3_bin, bridge_1)

        main_project = root / "project-alpha"
        main_project.mkdir(mode=0o700)
        write_private_file(main_project / ".gitignore", "*.log\n.env\n", mode=0o600)
        write_private_file(main_project / ".harbor-backup-include", ".env\n", mode=0o600)
        write_private_file(main_project / ".env", "PROJECT_DOTENV_INCLUDED=1\n", mode=0o600)
        write_private_file(main_project / "debug.log", "SHOULD_BE_GITIGNORED\n", mode=0o600)
        write_private_file(main_project / "src/main.txt", "ORIGINAL_MAIN_V1\n", mode=0o600)
        write_private_file(main_project / "node_modules/keep.txt", "KEEP_NODE_MODULES\n", mode=0o600)
        write_private_file(main_project / "big.bin", b"Z" * (2 * 1024 * 1024), mode=0o600)
        (main_project / "empty-subdir").mkdir(mode=0o700)
        # Escaping relative symlink pointing to nearby password_file; must be excluded.
        os.symlink("../nested-secret-project/repo.pw", main_project / "leak_pw")

        # Create isolated Profile via real CLI.
        prof = json.loads(run_cmd([harbor_bin, "profiles", "new", "BackupE2E"], env_1, main_project).stdout)
        profile_id = prof["id"]
        source_ws_id = prof["workspace_id"]
        codex_binding = next(c for c in prof["clients"] if c["client"] == "codex")
        claude_binding = next(c for c in prof["clients"] if c["client"] == "claude")
        codex_home = pathlib.Path(codex_binding["home"])
        codex_sqlite = pathlib.Path(codex_binding["sqlite"])
        claude_home = pathlib.Path(claude_binding["home"])

        # Seed Profile files: credentials (excluded when include_credentials=false) + normal state.
        write_private_file(codex_home / "auth.json", json.dumps({"access_token": "CODEX_AUTH_CANARY"}) + "\n", mode=0o600)
        write_private_file(codex_home / "oauth_cache.json", json.dumps({"token": "OAUTH_CANARY"}) + "\n", mode=0o600)
        write_private_file(codex_home / "history.jsonl", json.dumps({"prompt": "codex turn 1"}) + "\n", mode=0o600)
        write_private_file(claude_home / ".credentials.json", json.dumps({"token": "CLAUDE_CREDS_CANARY"}) + "\n", mode=0o600)
        write_private_file(claude_home / "settings.json", json.dumps({"theme": "dark"}) + "\n", mode=0o600)

        # Seed exact conversation transcripts for Codex & Claude so restored `ah show` is ready.
        codex_uuid = "11111111-2222-4333-8444-555555555555"
        claude_uuid = "66666666-7777-4888-8999-aaaaaaaaaaaa"
        write_private_file(
            codex_home / "sessions/2026/12/02" / f"rollout-2026-12-02T00-00-00-{codex_uuid}.jsonl",
            json.dumps({"id": codex_uuid, "cwd": str(main_project), "type": "session_meta"}) + "\n",
            mode=0o600,
        )
        write_private_file(
            claude_home / "projects/project-alpha" / f"{claude_uuid}.jsonl",
            json.dumps({"cwd": str(main_project), "type": "user", "message": {"role": "user", "content": "E2E_CLAUDE_TURN1"}}) + "\n",
            mode=0o600,
        )

        # Seed Managed Magpie state (`instance.json`, `bin/data`, `home`, `web.key`) + `magpie.json`.
        magpie_root = bridge_1 / "magpie"
        magpie_data = magpie_root / "bin/data"
        magpie_home = magpie_root / "home"
        magpie_data.mkdir(parents=True, mode=0o700, exist_ok=True)
        magpie_home.mkdir(parents=True, mode=0o700, exist_ok=True)
        write_private_json(
            magpie_root / "instance.json",
            {
                "address": "127.0.0.1:43210",
                "web_address": "127.0.0.1:43211",
                "config_dir": str(magpie_data),
                "executable": str(magpie_bin) if magpie_bin else "",
                "version": "0.1.4786-harbor-dev",
                "codex_caller_only": True,
                "pid": 0,
                "started_at": "2026-12-01T09:00:00Z",
            },
        )
        write_private_json(magpie_data / "providers.json", {"providers": [{"name": "e2e", "secret": "MAGPIE_DATA_CANARY"}]})
        write_private_file(magpie_home / "state.txt", "MAGPIE_HOME_CANARY\n")
        write_private_file(magpie_root / "web.key", "MAGPIE_WEBKEY_CANARY\n")
        write_private_json(
            bridge_1 / "magpie.json",
            {
                "default": "managed",
                "instances": [
                    {
                        "id": "managed",
                        "kind": "managed",
                        "name": "Managed Magpie",
                        "address": "127.0.0.1:43210",
                        "config_dir": str(magpie_data),
                    }
                ],
            },
        )

        # Seed 3 stopped sessions (Codex local, Claude local, Codex managed Magpie) + stopped-preview.
        codex_sess_id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
        claude_sess_id = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
        magpie_sess_id = "cccccccccccccccccccccccccccccccc"
        sessions_payload = [
            {
                "version": 3,
                "id": codex_sess_id,
                "name": "E2E Codex Local",
                "working_directory": str(main_project),
                "cli": "codex",
                "mode": "local",
                "codex_home": str(codex_home),
                "recovery": "ready",
                "started": True,
                "created_at": "2026-12-01T10:00:00Z",
                "last_started_at": "2026-12-01T10:00:00Z",
                "last_exit_at": "2026-12-01T10:05:00Z",
                "run_token": "run-e2e-codex-001",
                "herdr_tab": "t1",
                "herdr_pane": "w2:p1",
                "herdr_socket_identity": "dev:1:ino:2",
                "herdr_agent_name": "stale-agent-name",
                "profile": {
                    "workspace_id": source_ws_id,
                    "profile_id": profile_id,
                    "client": "codex",
                    "environment_id": codex_binding["id"],
                },
                "conversation": {
                    "reference": {"source": "herdr:codex", "agent": "codex", "kind": "id", "value": codex_uuid},
                    "status": "observed",
                    "provenance": "herdr-pane-observation",
                    "observed_at": "2026-12-01T10:01:00Z",
                },
            },
            {
                "version": 3,
                "id": claude_sess_id,
                "name": "E2E Claude Local",
                "working_directory": str(main_project),
                "cli": "claude",
                "mode": "local",
                "recovery": "ready",
                "started": True,
                "created_at": "2026-12-01T10:00:00Z",
                "last_started_at": "2026-12-01T10:00:00Z",
                "last_exit_at": "2026-12-01T10:06:00Z",
                "profile": {
                    "workspace_id": source_ws_id,
                    "profile_id": profile_id,
                    "client": "claude",
                    "environment_id": claude_binding["id"],
                },
                "claude_environment": {
                    "executable": str(claude_bin) if claude_bin else "/usr/bin/claude",
                    "version": "2.1.332",
                    "config_dir": str(claude_home),
                    "config_identity": claude_binding.get("home_identity", ""),
                    "project_identity": "",
                    "auth_method": "api_key",
                },
                "conversation": {
                    "reference": {"source": "herdr:claude", "agent": "claude", "kind": "id", "value": claude_uuid},
                    "status": "observed",
                    "provenance": "herdr-pane-observation",
                    "observed_at": "2026-12-01T10:02:00Z",
                },
            },
            {
                "version": 3,
                "id": magpie_sess_id,
                "name": "E2E Codex Magpie",
                "working_directory": str(main_project),
                "cli": "codex",
                "mode": "magpie",
                "codex_home": str(codex_home),
                "instance_id": "managed",
                "instance_snapshot": {
                    "id": "managed",
                    "kind": "managed",
                    "name": "Managed Magpie",
                    "address": "127.0.0.1:43210",
                    "config_dir": str(magpie_data),
                },
                "magpie_url": "http://127.0.0.1:43210",
                "magpie_model": "auto/coding",
                "recovery": "ready",
                "started": True,
                "created_at": "2026-12-01T10:00:00Z",
                "last_started_at": "2026-12-01T10:00:00Z",
                "last_exit_at": "2026-12-01T10:07:00Z",
                "profile": {
                    "workspace_id": source_ws_id,
                    "profile_id": profile_id,
                    "client": "codex",
                    "environment_id": codex_binding["id"],
                },
            },
        ]
        write_private_json(bridge_1 / "sessions.json", sessions_payload)
        write_private_json(
            bridge_1 / "stopped-previews" / f"{codex_sess_id}.json",
            {
                "version": 1,
                "session_id": codex_sess_id,
                "run_token": "run-e2e-codex-001",
                "captured_at": "2026-12-01T10:05:00Z",
                "socket_identity": "dev:1:ino:2",
                "workspace_id": "w2",
                "tab_id": "t1",
                "pane_id": "w2:p1",
                "terminal_id": "term-e2e-1",
                "cli": "codex",
                "profile_id": profile_id,
                "text": "CODEX_STOPPED_PREVIEW_MARKER\n",
            },
        )

        # Initialize WebDAV restic repository via Harbor CLI.
        init_cfg = json.loads(
            run_cmd(
                [
                    harbor_bin,
                    "backup",
                    "init",
                    "--repo",
                    cloud_repo,
                    "--password-file",
                    str(pw_file),
                    "--rclone-config",
                    str(rclone_conf),
                    "--json",
                ],
                env_1,
                main_project,
                timeout=120,
            ).stdout
        )
        assert init_cfg["repository"] == cloud_repo, init_cfg
        assert init_cfg["write_authorized"] is True, init_cfg

        # Place managed repo.key and backend.env sentinels in bridge_1/backup/ so Gate 2 proves both are never backed up.
        write_private_file(bridge_1 / "backup/repo.key", "MANAGED_REPO_KEY_CANARY\n", mode=0o600)
        write_private_file(bridge_1 / "backup/backend.env", "HARBOR_E2E_BACKEND_MARKER=BACKEND_ENV_CANARY\n", mode=0o600)

        run_cmd(
            [
                harbor_bin,
                "backup",
                "config",
                "--max-file-size-mb",
                "1",
                "--add-project",
                str(nested_secret_proj),
                "--json",
            ],
            env_1,
            main_project,
        )

        # =====================================================================
        # GATE 1: Live WAL SQLite `.backup` integrity + GATE 2a (`include_credentials=false`)
        # =====================================================================
        db_path = codex_sqlite / "state_5.sqlite"
        conn_writer = sqlite3.connect(str(db_path), isolation_level=None)
        conn_reader = None
        try:
            conn_writer.execute("PRAGMA journal_mode=WAL;")
            conn_writer.execute("PRAGMA wal_autocheckpoint=0;")
            conn_writer.execute("CREATE TABLE threads (id INTEGER PRIMARY KEY, body TEXT NOT NULL);")
            conn_writer.execute("BEGIN;")
            for idx in range(1, 11):
                conn_writer.execute("INSERT INTO threads (id, body) VALUES (?, ?);", (idx, f"base-row-{idx}"))
            conn_writer.execute("COMMIT;")

            # Hold an active reader transaction open so WAL frames cannot be checkpointed away.
            conn_reader = sqlite3.connect(str(db_path), isolation_level=None)
            conn_reader.execute("BEGIN;")
            assert conn_reader.execute("SELECT count(*) FROM threads;").fetchone()[0] == 10

            # Write 40 fresh committed rows strictly into the uncheckpointed WAL file.
            conn_writer.execute("BEGIN;")
            for idx in range(11, 51):
                conn_writer.execute("INSERT INTO threads (id, body) VALUES (?, ?);", (idx, f"wal-row-{idx}"))
            conn_writer.execute("COMMIT;")

            wal_path = pathlib.Path(str(db_path) + "-wal")
            assert wal_path.is_file() and wal_path.stat().st_size > 0, "expected non-empty uncheckpointed SQLite -wal file"

            # Leave an uncommitted write open in the writer connection while Harbor snapshots live!
            conn_writer.execute("BEGIN;")
            conn_writer.execute("INSERT INTO threads (id, body) VALUES (?, ?);", (999, "uncommitted-should-not-appear"))

            run_no_creds = json.loads(run_cmd([harbor_bin, "backup", "now", "--json"], env_1, main_project, timeout=120).stdout)
        finally:
            try:
                conn_writer.execute("ROLLBACK;")
            except sqlite3.Error:
                pass
            conn_writer.close()
            if conn_reader is not None:
                try:
                    conn_reader.execute("END;")
                except sqlite3.Error:
                    pass
                conn_reader.close()

        snap_no_creds = run_no_creds["snapshot_id"]
        assert len(snap_no_creds) == 64, run_no_creds

        # Extract snapshot using real restic and verify WAL SQLite backup integrity with real sqlite3.
        extract_g1 = root / "extract-gate1"
        extract_g1.mkdir(mode=0o700)
        run_cmd(
            [
                restic_bin,
                "-r",
                cloud_repo,
                "-o",
                f"rclone.program={rclone_bin}",
                "restore",
                snap_no_creds,
                "--target",
                str(extract_g1),
            ],
            restic_env(env_1, pw_file, rclone_conf),
            root,
            timeout=120,
        )
        stage_rel = str(bridge_1 / "backup/stage/harbor").lstrip("/")
        restored_db = extract_g1 / stage_rel / "profiles" / profile_id / "sqlite" / "state_5.sqlite"
        assert restored_db.is_file(), f"backed-up SQLite DB missing at {restored_db}"
        for suffix in ("-wal", "-shm", "-journal"):
            assert not pathlib.Path(str(restored_db) + suffix).exists(), f"SQLite sidecar {suffix} leaked into snapshot"

        integrity = run_cmd([sqlite3_bin, str(restored_db), "PRAGMA integrity_check;"], base_probe_env, root).stdout.strip()
        assert integrity == "ok", f"PRAGMA integrity_check failed: {integrity!r}"
        row_count = int(run_cmd([sqlite3_bin, str(restored_db), "SELECT count(*) FROM threads;"], base_probe_env, root).stdout.strip())
        assert row_count == 50, f"expected 50 committed WAL rows in backed-up DB, got {row_count}"
        uncommitted_rows = int(
            run_cmd([sqlite3_bin, str(restored_db), "SELECT count(*) FROM threads WHERE id = 999;"], base_probe_env, root).stdout.strip()
        )
        assert uncommitted_rows == 0, "uncommitted SQLite write unexpectedly appeared in backup"
        print(f"PASS Gate 1: Live WAL SQLite .backup integrity verified (50 rows, integrity_check=ok, snapshot={snap_no_creds[:8]})", flush=True)

        # =====================================================================
        # GATE 2: Credential & protected-path boundary (`false` vs `true`)
        # =====================================================================
        paths_no_creds = restic_ls_paths(restic_bin, rclone_bin, cloud_repo, snap_no_creds, env_1, pw_file, rclone_conf, root)
        for forbidden in (
            "/codex/auth.json",
            "/codex/oauth_cache.json",
            "/claude/.credentials.json",
            "/magpie/bin/data",
            "/magpie/home",
            "/magpie/web.key",
            "/repo.key",
            "/backend.env",
            "/repo.pw",
            "/rclone.conf",
            "/leak_pw",
            "/node_modules/keep.txt",
            "/debug.log",
            "/big.bin",
        ):
            leaked = [p for p in paths_no_creds if p.endswith(forbidden) or forbidden in p]
            assert not leaked, f"Gate 2 (include_credentials=false) leaked forbidden path {forbidden!r}: {leaked}"

        assert str(main_project / ".env") in paths_no_creds, ".harbor-backup-include did not preserve .env"
        assert str(main_project / "src/main.txt") in paths_no_creds, "normal project file missing"
        assert any(p.endswith("/codex/history.jsonl") for p in paths_no_creds), "codex/history.jsonl missing"
        assert any(p.endswith("/claude/settings.json") for p in paths_no_creds), "claude/settings.json missing"

        manifest_no_creds = run_no_creds["manifest"]
        skipped_paths = {item["path"] for item in manifest_no_creds.get("skipped_projects", [])}
        assert str(nested_secret_proj) in skipped_paths, f"nested secret project should be skipped: {manifest_no_creds}"
        proj_manifest = next(p for p in manifest_no_creds["projects"] if p["original_path"] == str(main_project))
        assert "big.bin" in proj_manifest.get("skipped_large_files", []), proj_manifest
        assert "empty-subdir" in proj_manifest.get("empty_dirs", []), proj_manifest
        assert manifest_no_creds["managed_magpie"]["codex_caller_only"] is True
        assert manifest_no_creds["managed_magpie"]["data_included"] is False

        # Flip --include-credentials=true and take a new snapshot.
        run_cmd([harbor_bin, "backup", "config", "--include-credentials=true", "--json"], env_1, main_project)
        run_with_creds = json.loads(run_cmd([harbor_bin, "backup", "now", "--json"], env_1, main_project, timeout=120).stdout)
        snap_with_creds = run_with_creds["snapshot_id"]
        assert len(snap_with_creds) == 64 and snap_with_creds != snap_no_creds

        paths_with_creds = restic_ls_paths(restic_bin, rclone_bin, cloud_repo, snap_with_creds, env_1, pw_file, rclone_conf, root)
        assert any(p.endswith("/codex/auth.json") for p in paths_with_creds), "codex/auth.json missing when include_credentials=true"
        assert any(p.endswith("/claude/.credentials.json") for p in paths_with_creds), "claude/.credentials.json missing when include_credentials=true"
        assert any(p.endswith("/magpie/bin/data/providers.json") for p in paths_with_creds), "magpie/bin/data missing when include_credentials=true"
        assert any(p.endswith("/magpie/web.key") for p in paths_with_creds), "magpie/web.key missing when include_credentials=true"
        for still_forbidden in ("/repo.key", "/backend.env", "/repo.pw", "/rclone.conf", "/leak_pw", "/node_modules/keep.txt", "/big.bin"):
            leaked = [p for p in paths_with_creds if p.endswith(still_forbidden) or still_forbidden in p]
            assert not leaked, f"Gate 2 (include_credentials=true) leaked protected path {still_forbidden!r}: {leaked}"
        print(f"PASS Gate 2: Credential & protected-path boundary verified (no-creds={snap_no_creds[:8]}, with-creds={snap_with_creds[:8]})", flush=True)

        # =====================================================================
        # GATE 3: Incomplete `harbor-pending` snapshot rejection
        # =====================================================================
        pending_src = root / "pending-dummy"
        pending_src.mkdir(mode=0o700)
        write_private_file(pending_src / "partial.txt", "incomplete snapshot payload\n")
        raw_backup = run_cmd(
            [
                restic_bin,
                "-r",
                cloud_repo,
                "-o",
                f"rclone.program={rclone_bin}",
                "backup",
                "--json",
                "--tag",
                "agent-harbor",
                "--tag",
                "harbor-pending",
                "--tag",
                "trigger:manual",
                "--tag",
                f"ws:{source_ws_id}",
                str(pending_src),
            ],
            restic_env(env_1, pw_file, rclone_conf),
            root,
            timeout=120,
        ).stdout
        pending_id = None
        for line in raw_backup.splitlines():
            obj = json.loads(line)
            if obj.get("message_type") == "summary":
                pending_id = obj["snapshot_id"]
        assert pending_id and len(pending_id) == 64, f"failed to create raw pending snapshot: {raw_backup}"

        raw_snaps = json.loads(run_cmd([harbor_bin, "backup", "snapshots", "--all-raw", "--json"], env_1, main_project).stdout)
        pending_entry = next((s for s in raw_snaps if s["id"] == pending_id), None)
        assert pending_entry is not None and pending_entry["complete"] is False, raw_snaps

        complete_snaps = json.loads(run_cmd([harbor_bin, "backup", "snapshots", "--json"], env_1, main_project).stdout)
        assert all(s["id"] != pending_id and s["complete"] is True for s in complete_snaps), complete_snaps

        dry_latest = json.loads(
            run_cmd([harbor_bin, "restore", "--dry-run", "--snapshot", "latest", "--json"], env_1, main_project).stdout
        )
        assert dry_latest["snapshot_id"] == snap_with_creds, (
            f"expected latest to select complete snapshot {snap_with_creds}, got {dry_latest}"
        )
        print(f"PASS Gate 3: Incomplete harbor-pending snapshot ({pending_id[:8]}) rejected by snapshots & latest restore", flush=True)

        # =====================================================================
        # GATE 4: Removable SSD unmount / filesystem-ID guard
        # =====================================================================
        ssd_bridge = root / "bridge-ssd"
        ssd_bridge.mkdir(mode=0o700)
        write_private_file(ssd_bridge / ".agent-harbor-bridge", "agent-harbor-bridge-state-v1\n", mode=0o600)

        ssd_bin_dir = root / "ssd-bin"
        ssd_bin_dir.mkdir(mode=0o700)
        for item in bin_dir.iterdir():
            shutil.copy2(item, ssd_bin_dir / item.name)
            (ssd_bin_dir / item.name).chmod(0o700)
        if codex_bin is None and claude_bin is None:
            # Ensure isolated onboarding passes for Gate 4's Herdr start when neither codex nor claude was passed.
            write_private_file(ssd_bin_dir / "claude", SYNTHETIC_CLAUDE_SSD_STUB, mode=0o700)

        ssd_env = make_workspace_env(root, "ssd", ssd_bin_dir, ssd_bin_dir / "herdr", restic_bin, rclone_bin, sqlite3_bin, ssd_bridge)
        ssd_repo = root / "ssd-mount/harbor-ssd-repo"
        ssd_pw = root / "ssd.pw"
        write_private_file(ssd_pw, "harbor-ssd-passphrase-2026\n", mode=0o600)

        ssd_init = json.loads(
            run_cmd(
                [
                    ssd_bin_dir / "agent-harbor",
                    "backup",
                    "init",
                    "--repo",
                    str(ssd_repo),
                    "--password-file",
                    str(ssd_pw),
                    "--schedule",
                    "5",
                    "--json",
                ],
                ssd_env,
                root,
                timeout=60,
            ).stdout
        )
        assert ssd_init.get("target_filesystem_id"), f"expected non-empty target_filesystem_id on local repo: {ssd_init}"
        assert ssd_init.get("auto_on_stop") is True, ssd_init

        ssd_first = json.loads(run_cmd([ssd_bin_dir / "agent-harbor", "backup", "now", "--json"], ssd_env, root, timeout=60).stdout)
        assert len(ssd_first["snapshot_id"]) == 64

        # Start a fixture-owned Herdr workspace for bridge-ssd so we exercise the real `ah stop` hook.
        ssd_pty = start_pty_herdr_workspace(ssd_bin_dir / "agent-harbor", ssd_env, ssd_bridge, root)
        ssd_proc, ssd_master_fd, ssd_stop_drain, ssd_recorded_socket = ssd_pty

        # Simulate unplugged drive: remove `<repo>/config` first.
        (ssd_repo / "config").unlink()
        unmounted_manual = run_cmd([ssd_bin_dir / "agent-harbor", "backup", "now", "--json"], ssd_env, root, check=False, timeout=30)
        assert unmounted_manual.returncode != 0, "manual `ah backup now` must fail when <repo>/config is missing"
        assert "unmount" in (unmounted_manual.stderr + unmounted_manual.stdout).lower() or "unavailable" in (unmounted_manual.stderr + unmounted_manual.stdout).lower(), (
            unmounted_manual.stdout + unmounted_manual.stderr
        )

        # Remove `<repo>` entirely before triggering stop hook so we also verify zero recreation.
        shutil.rmtree(ssd_repo)
        assert not ssd_repo.exists()

        stop_res = stop_owned_herdr_socket(ssd_bin_dir / "agent-harbor", ssd_env, root, ssd_bridge, ssd_recorded_socket, check=True)
        assert stop_res is not None and stop_res.returncode == 0
        ssd_recorded_socket = (None, None)
        try:
            ssd_proc.wait(timeout=15)
        except subprocess.TimeoutExpired:
            os.killpg(ssd_proc.pid, signal.SIGTERM)
            ssd_proc.wait(timeout=5)
        ssd_stop_drain.set()
        try:
            os.close(ssd_master_fd)
        except OSError:
            pass
        ssd_pty = None

        assert not ssd_repo.exists(), "stop hook recreated unmounted local backup repository directory!"
        ssd_status = json.loads(run_cmd([ssd_bin_dir / "agent-harbor", "backup", "status", "--json"], ssd_env, root).stdout)
        assert ssd_status["repository_ready"] is False, ssd_status
        assert ssd_status["status"]["last_state"] == "skipped_unmounted", ssd_status
        assert ssd_status["status"]["last_trigger"] == "stop", ssd_status

        # Also verify filesystem-ID mismatch guard even when `<repo>/config` exists.
        ssd_repo.mkdir(parents=True, mode=0o700)
        write_private_file(ssd_repo / "config", "{}\n", mode=0o600)
        ssd_cfg_path = ssd_bridge / "backup/backup.json"
        ssd_cfg_data = json.loads(ssd_cfg_path.read_text(encoding="utf-8"))
        ssd_cfg_data["target_filesystem_id"] = "fsid:deadbeef-mismatched-volume"
        write_private_json(ssd_cfg_path, ssd_cfg_data)
        fsid_fail = run_cmd([ssd_bin_dir / "agent-harbor", "backup", "now", "--json"], ssd_env, root, check=False, timeout=30)
        assert fsid_fail.returncode != 0, "backup now must fail when target_filesystem_id mismatches"
        print("PASS Gate 4: Removable SSD unmount (skipped_unmounted, zero repo recreation) & filesystem-ID guard verified", flush=True)

        # =====================================================================
        # GATE 5: Same-host Time Machine rollback (`pre-rollback`)
        # =====================================================================
        # Mutate sessions.json and project files while leaving node_modules/keep.txt intact.
        mutated_sessions = [dict(sessions_payload[0], name="MUTATED_CORRUPT_NAME")]
        write_private_json(bridge_1 / "sessions.json", mutated_sessions)
        (main_project / "src/main.txt").unlink()
        write_private_file(main_project / ".env", "CORRUPTED_DOTENV=1\n", mode=0o600)
        assert (main_project / "node_modules/keep.txt").read_text(encoding="utf-8") == "KEEP_NODE_MODULES\n"

        rollback_res = json.loads(
            run_cmd(
                [
                    harbor_bin,
                    "restore",
                    "--snapshot",
                    snap_with_creds,
                    "--overwrite-projects",
                    "--yes",
                    "--json",
                ],
                env_1,
                main_project,
                timeout=120,
            ).stdout
        )
        assert rollback_res["mode"] == "rollback", rollback_res
        assert rollback_res["dry_run"] is False, rollback_res
        assert rollback_res["write_authorized"] is True, rollback_res
        pre_rb_id = rollback_res.get("pre_rollback_snapshot", "")
        assert len(pre_rb_id) == 64, f"missing pre-rollback snapshot ID: {rollback_res}"

        post_rb_snaps = json.loads(run_cmd([harbor_bin, "backup", "snapshots", "--json"], env_1, main_project).stdout)
        pre_rb_entry = next((s for s in post_rb_snaps if s["id"] == pre_rb_id), None)
        assert pre_rb_entry is not None and pre_rb_entry["trigger"] == "pre-rollback" and pre_rb_entry["complete"] is True, post_rb_snaps

        assert (main_project / "src/main.txt").read_text(encoding="utf-8") == "ORIGINAL_MAIN_V1\n"
        assert (main_project / ".env").read_text(encoding="utf-8") == "PROJECT_DOTENV_INCLUDED=1\n"
        assert (main_project / "node_modules/keep.txt").read_text(encoding="utf-8") == "KEEP_NODE_MODULES\n", (
            "rollback unexpectedly deleted ignored node_modules/keep.txt!"
        )

        # Verify directory identities pass `ah profiles list` and `ah sessions --json`.
        profiles_after_rb = json.loads(run_cmd([harbor_bin, "profiles", "list"], env_1, main_project).stdout)
        assert isinstance(profiles_after_rb, list) and any(p["id"] == profile_id for p in profiles_after_rb), profiles_after_rb
        sessions_after_rb = json.loads(run_cmd([harbor_bin, "sessions", "--json"], env_1, main_project).stdout)
        rb_by_id = {s["id"]: s for s in sessions_after_rb}
        assert set(rb_by_id.keys()) == {codex_sess_id, claude_sess_id, magpie_sess_id}, rb_by_id
        assert rb_by_id[codex_sess_id]["name"] == "E2E Codex Local"
        print(f"PASS Gate 5: Same-host Time Machine rollback verified (pre-rollback={pre_rb_id[:8]})", flush=True)

        # Publish one clean post-rollback snapshot as the new `latest` so Gate 6 tests default `latest` WebDAV restore!
        final_clean = json.loads(run_cmd([harbor_bin, "backup", "now", "--json"], env_1, main_project, timeout=120).stdout)
        snap_final_clean = final_clean["snapshot_id"]
        assert len(snap_final_clean) == 64

        # =====================================================================
        # GATE 6: Simulated 18h container destruction & Cross-host WebDAV cloud restore
        # =====================================================================
        shutil.rmtree(bridge_1)
        shutil.rmtree(main_project)
        shutil.rmtree(nested_secret_proj)
        assert not bridge_1.exists() and not main_project.exists()

        # 6a. Refusal on non-empty foreign bridgeHome.
        foreign_bridge = root / "foreign-bridge"
        foreign_bridge.mkdir(mode=0o700)
        write_private_file(foreign_bridge / ".agent-harbor-bridge", "agent-harbor-bridge-state-v1\n", mode=0o600)
        env_foreign = make_workspace_env(root, "foreign", bin_dir, herdr_bin, restic_bin, rclone_bin, sqlite3_bin, foreign_bridge)
        run_cmd([harbor_bin, "profiles", "new", "ForeignWorkspace"], env_foreign, root)
        foreign_profiles_before = run_cmd([harbor_bin, "profiles", "list"], env_foreign, root).stdout
        foreign_refusal = run_cmd(
            [
                harbor_bin,
                "restore",
                "--repo",
                cloud_repo,
                "--rclone-config",
                str(cloud_rclone_conf),
                "--password-file",
                str(cloud_pw_file),
                "--yes",
                "--json",
            ],
            env_foreign,
            root,
            check=False,
            timeout=90,
        )
        assert foreign_refusal.returncode != 0, "restore MUST refuse non-empty foreign bridgeHome"
        assert run_cmd([harbor_bin, "profiles", "list"], env_foreign, root).stdout == foreign_profiles_before
        print("PASS Gate 6a: Cross-host restore refused non-empty foreign bridgeHome without modifying it", flush=True)

        # 6b. Cross-host restore into brand-new bridge_2 at canonical project path.
        bridge_2 = root / "bridge2"
        env_2 = make_workspace_env(root, "ws2", bin_dir, herdr_bin, restic_bin, rclone_bin, sqlite3_bin, bridge_2)

        dry_xhost = json.loads(
            run_cmd(
                [
                    harbor_bin,
                    "restore",
                    "--repo",
                    cloud_repo,
                    "--rclone-config",
                    str(cloud_rclone_conf),
                    "--password-file",
                    str(cloud_pw_file),
                    "--dry-run",
                    "--json",
                ],
                env_2,
                root,
                timeout=90,
            ).stdout
        )
        assert dry_xhost["dry_run"] is True and dry_xhost["mode"] == "cross_host_restore", dry_xhost
        assert dry_xhost["snapshot_id"] == snap_final_clean, dry_xhost
        assert not (bridge_2 / "sessions.json").exists() and not main_project.exists()

        xhost_res = json.loads(
            run_cmd(
                [
                    harbor_bin,
                    "restore",
                    "--repo",
                    cloud_repo,
                    "--rclone-config",
                    str(cloud_rclone_conf),
                    "--password-file",
                    str(cloud_pw_file),
                    "--save-password",
                    "--yes",
                    "--json",
                ],
                env_2,
                root,
                timeout=120,
            ).stdout
        )
        assert xhost_res["mode"] == "cross_host_restore", xhost_res
        assert xhost_res["snapshot_id"] == snap_final_clean, xhost_res
        target_ws_id = xhost_res["target_workspace_id"]
        assert target_ws_id and target_ws_id != source_ws_id, xhost_res
        assert xhost_res["write_authorized"] is False, xhost_res
        assert xhost_res["restored_sessions"] == 3, xhost_res

        b2_cfg = json.loads((bridge_2 / "backup/backup.json").read_text(encoding="utf-8"))
        assert b2_cfg["write_authorized"] is False and b2_cfg["schedule_minutes"] == 0, b2_cfg

        # Single-writer guard: accidental `ah backup now` MUST fail until `--allow-new-writer` is passed.
        blocked_write = run_cmd([harbor_bin, "backup", "now", "--json"], env_2, main_project, check=False, timeout=60)
        assert blocked_write.returncode != 0, "backup now must fail on restored host while write_authorized=false"
        assert "allow-new-writer" in (blocked_write.stderr + blocked_write.stdout).lower(), (
            blocked_write.stdout + blocked_write.stderr
        )

        # Verify restored files, sessions, stopped-previews, managed Magpie, and exact show health.
        assert (main_project / "src/main.txt").read_text(encoding="utf-8") == "ORIGINAL_MAIN_V1\n"
        assert (main_project / ".env").read_text(encoding="utf-8") == "PROJECT_DOTENV_INCLUDED=1\n"
        assert (main_project / "empty-subdir").is_dir()

        restored_sessions = json.loads(run_cmd([harbor_bin, "sessions", "--json", "--full"], env_2, main_project).stdout)
        r_by_id = {s["id"]: s for s in restored_sessions}
        assert set(r_by_id.keys()) == {codex_sess_id, claude_sess_id, magpie_sess_id}, r_by_id
        for sid, s in r_by_id.items():
            assert s["running"] is False, f"restored session {sid} should not be running: {s}"
            assert s["runtime"]["presence"] == "historical_exit", f"restored session {sid} presence wrong: {s}"
            assert s["profile"]["workspace_id"] == target_ws_id, s
            assert not s.get("herdr_agent_name"), f"stale herdr_agent_name not cleared: {s}"

        # Stopped preview preserved with original Herdr window workspace_id ("w2").
        restored_preview = json.loads((bridge_2 / "stopped-previews" / f"{codex_sess_id}.json").read_text(encoding="utf-8"))
        assert restored_preview["workspace_id"] == "w2", restored_preview
        assert restored_preview["run_token"] == "run-e2e-codex-001", restored_preview
        assert restored_preview["text"] == "CODEX_STOPPED_PREVIEW_MARKER\n", restored_preview

        # Managed Magpie instance.json keeps CodexCallerOnly=true, PID=0, and updated ConfigDir.
        restored_magpie_inst = json.loads((bridge_2 / "magpie/instance.json").read_text(encoding="utf-8"))
        assert restored_magpie_inst["codex_caller_only"] is True, restored_magpie_inst
        assert restored_magpie_inst["pid"] == 0, restored_magpie_inst
        assert restored_magpie_inst["address"] == "127.0.0.1:43210", restored_magpie_inst
        assert restored_magpie_inst["config_dir"] == str(bridge_2 / "magpie/bin/data"), restored_magpie_inst
        assert (bridge_2 / "magpie/bin/data/providers.json").is_file()
        assert r_by_id[magpie_sess_id]["instance_snapshot"]["config_dir"] == str(bridge_2 / "magpie/bin/data")

        # Exact conversation metadata & `ah show` health == "ready" at canonical project path.
        show_codex = json.loads(run_cmd([harbor_bin, "show", codex_sess_id, "--json"], env_2, main_project).stdout)
        assert show_codex["health"] == "ready", show_codex
        assert show_codex["conversation"]["reference"]["value"] == codex_uuid, show_codex
        assert show_codex["working_directory"] == str(main_project), show_codex
        restored_codex_home = bridge_2 / "profiles" / profile_id / "codex"
        assert (restored_codex_home / "sessions/2026/12/02" / f"rollout-2026-12-02T00-00-00-{codex_uuid}.jsonl").is_file()
        if codex_bin is not None:
            run_cmd([codex_bin, "--version"], env_2, main_project, timeout=15)

        show_claude = json.loads(run_cmd([harbor_bin, "show", claude_sess_id, "--json"], env_2, main_project).stdout)
        assert show_claude["health"] == "ready", show_claude
        assert show_claude["conversation"]["reference"]["value"] == claude_uuid, show_claude
        assert show_claude["working_directory"] == str(main_project), show_claude
        restored_claude_home = bridge_2 / "profiles" / profile_id / "claude"
        assert show_claude["claude_environment"]["config_dir"] == str(restored_claude_home), show_claude
        assert show_claude["claude_environment"]["config_identity"], show_claude
        assert show_claude["claude_environment"]["project_identity"], show_claude
        assert (restored_claude_home / "projects/project-alpha" / f"{claude_uuid}.jsonl").is_file()
        if claude_bin is not None:
            run_cmd([claude_bin, "--version"], env_2, main_project, timeout=15)

        # Verify profiles list passes directory identity verification on bridge_2.
        b2_profiles = json.loads(run_cmd([harbor_bin, "profiles", "list"], env_2, main_project).stdout)
        b2_prof = next(p for p in b2_profiles if p["id"] == profile_id)
        assert b2_prof["workspace_id"] == target_ws_id, b2_prof
        assert all(str(c["home"]).startswith(str(bridge_2 / "profiles" / profile_id)) for c in b2_prof["clients"]), b2_prof

        # Explicitly claim write ownership via `--allow-new-writer`.
        claimed = json.loads(
            run_cmd([harbor_bin, "backup", "now", "--allow-new-writer", "--json"], env_2, main_project, timeout=120).stdout
        )
        assert len(claimed["snapshot_id"]) == 64
        b2_cfg_after = json.loads((bridge_2 / "backup/backup.json").read_text(encoding="utf-8"))
        assert b2_cfg_after["write_authorized"] is True and b2_cfg_after["writer_workspace_id"] == target_ws_id
        print("PASS Gate 6b: Cross-host WebDAV restore, single-writer guard, Magpie rebind, previews & show health verified", flush=True)

        # 6c. Prepared remote workspace (`remote-context.json`) WorkspaceID alignment + mapped Claude project manual_steps warning.
        bridge_3 = root / "bridge3"
        env_3 = make_workspace_env(root, "ws3", bin_dir, herdr_bin, restic_bin, rclone_bin, sqlite3_bin, bridge_3)
        remote_prep = json.loads(
            run_cmd([harbor_bin, "remote", "prepare", "--state", str(bridge_3)], env_3, root, timeout=30).stdout
        )
        remote_ws_id = remote_prep["id"]
        assert remote_ws_id and len(remote_ws_id) == 32, remote_prep

        mapped_project = root / "project-alpha-relocated"
        mapped_res = json.loads(
            run_cmd(
                [
                    harbor_bin,
                    "restore",
                    "--snapshot",
                    snap_final_clean,
                    "--repo",
                    cloud_repo,
                    "--rclone-config",
                    str(cloud_rclone_conf),
                    "--password-file",
                    str(cloud_pw_file),
                    "--map-dir",
                    f"{main_project}={mapped_project}",
                    "--yes",
                    "--json",
                ],
                env_3,
                root,
                timeout=120,
            ).stdout
        )
        assert mapped_res["mode"] == "cross_host_restore", mapped_res
        assert mapped_res["target_workspace_id"] == remote_ws_id, (
            f"expected target_workspace_id to align with remote-context.json ({remote_ws_id}), got {mapped_res}"
        )
        assert mapped_res["write_authorized"] is False, mapped_res
        assert (mapped_project / "src/main.txt").read_text(encoding="utf-8") == "ORIGINAL_MAIN_V1\n"
        manual_steps = mapped_res.get("manual_steps") or []
        assert any(claude_sess_id in step and str(mapped_project) in step for step in manual_steps), (
            f"expected Claude mapped-path warning in manual_steps, got: {manual_steps}"
        )
        b3_profiles = json.loads(run_cmd([harbor_bin, "profiles", "list"], env_3, mapped_project).stdout)
        b3_prof = next(p for p in b3_profiles if p["id"] == profile_id)
        assert b3_prof["workspace_id"] == remote_ws_id, b3_prof
        print(f"PASS Gate 6c: remote-context WorkspaceID alignment ({remote_ws_id[:8]}) & mapped Claude manual_steps verified", flush=True)

        print("PASS backup_e2e_linux all 6 acceptance gates complete", flush=True)
    finally:
        # Clean up strictly fixture-owned Herdr workspace, PTY process, WebDAV server, and temp dir.
        if ssd_recorded_socket[0] is not None and ssd_env is not None and ssd_bridge is not None and harbor_bin is not None:
            try:
                stop_owned_herdr_socket(harbor_bin, ssd_env, root, ssd_bridge, ssd_recorded_socket, check=False)
            except Exception:
                pass
        if ssd_pty is not None:
            proc, master_fd, stop_drain, _ = ssd_pty
            stop_drain.set()
            try:
                if proc.poll() is None:
                    os.killpg(proc.pid, signal.SIGTERM)
                    proc.wait(timeout=5)
            except Exception:
                pass
            try:
                os.close(master_fd)
            except OSError:
                pass
        if webdav is not None:
            webdav.stop()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
