#!/usr/bin/env python3
"""Isolated Harbor backup, rollback, and cross-host restore over WebDAV or native S3."""

import argparse
import contextlib
import errno
import fcntl
import gzip
import http.server
import json
import os
import pathlib
import platform
import pty
import re
import select
import shlex
import shutil
import signal
import socket
import sqlite3
import stat
import struct
import subprocess
import sys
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
    parser.add_argument("--s3-endpoint", help="Disposable MinIO loopback URL with an empty harbor-e2e bucket")
    parser.add_argument("--sqlite3", type=pathlib.Path, default=None, help="Optional sqlite3 executable (defaults to PATH)")
    parser.add_argument("--codex", type=pathlib.Path, default=None, help="Optional native codex binary")
    parser.add_argument("--claude", type=pathlib.Path, default=None, help="Optional native claude binary")
    parser.add_argument("--magpie", type=pathlib.Path, default=None, help="Optional native magpie binary")
    parser.add_argument("--work-root", type=pathlib.Path, default=pathlib.Path("/tmp"), help="Parent directory for isolated fixture state")
    args = parser.parse_args()
    if args.s3_endpoint and not re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", args.s3_endpoint):
        parser.error("--s3-endpoint requires a disposable http://127.0.0.1:PORT endpoint")
    return args


def verify_executable(path: pathlib.Path, label: str) -> pathlib.Path:
    resolved = path.resolve(strict=True)
    if not resolved.is_file() or not os.access(resolved, os.X_OK):
        raise RuntimeError(f"{label} is not an executable regular file: {resolved}")
    return resolved


def is_native_binary(path: pathlib.Path) -> bool:
    try:
        if not path.is_file() or not os.access(path, os.X_OK):
            return False
        with path.open("rb") as fh:
            magic = fh.read(4)
        return magic in NATIVE_MAGICS
    except OSError:
        return False


def verify_native_executable(path: pathlib.Path, label: str) -> pathlib.Path:
    resolved = verify_executable(path, label)
    if not is_native_binary(resolved):
        with resolved.open("rb") as fh:
            magic = fh.read(4)
        raise RuntimeError(
            f"{label} ({resolved}) is not a native ELF/Mach-O binary (magic={magic!r}); refusing wrapper scripts"
        )
    return resolved


def platform_vendor_triples() -> tuple[str, ...]:
    mach = platform.machine().lower()
    if sys.platform.startswith("linux"):
        if mach in ("x86_64", "amd64"):
            return ("x86_64-unknown-linux-musl", "x86_64-unknown-linux-gnu", "linux-x64")
        if mach in ("aarch64", "arm64"):
            return ("aarch64-unknown-linux-musl", "aarch64-unknown-linux-gnu", "linux-arm64")
    elif sys.platform == "darwin":
        if mach in ("arm64", "aarch64"):
            return ("aarch64-apple-darwin", "darwin-arm64")
        if mach in ("x86_64", "amd64"):
            return ("x86_64-apple-darwin", "darwin-x64")
    return ()


def resolve_client_executable(path: pathlib.Path, client_name: str, label: str) -> tuple[pathlib.Path, bool]:
    """Resolve --codex / --claude to its underlying vendor native binary when given an npm wrapper,
    or return the wrapper cleanly if no native ELF/Mach-O binary exists."""
    resolved = verify_executable(path, label)
    if is_native_binary(resolved):
        return resolved, True

    triples = platform_vendor_triples()
    search_roots = []
    cur = resolved.parent
    for _ in range(4):
        search_roots.append(cur)
        if cur.parent == cur:
            break
        cur = cur.parent

    # 1. Direct vendor/<triple> layout (e.g. @openai/codex npm wrapper -> vendor/<triple>/codex/codex or bin/codex).
    for root_dir in search_roots:
        for triple in triples:
            for rel in (
                pathlib.Path("vendor") / triple / client_name / client_name,
                pathlib.Path("vendor") / triple / "bin" / client_name,
                pathlib.Path("vendor") / triple / client_name,
            ):
                cand = root_dir / rel
                if is_native_binary(cand):
                    return cand.resolve(strict=True), True

    # 2. Scoped optionalDependencies layout (e.g. node_modules/@openai/codex-linux-x64/vendor/.../codex).
    for root_dir in search_roots:
        nm_dirs = [root_dir]
        if (root_dir / "node_modules").is_dir():
            nm_dirs.append(root_dir / "node_modules")
        for nm in nm_dirs:
            for pattern in (
                f"**/vendor/*/{client_name}/{client_name}",
                f"**/vendor/*/bin/{client_name}",
                f"**/vendor/*/{client_name}",
            ):
                try:
                    for cand in sorted(nm.glob(pattern)):
                        if triples and not any(t in str(cand) for t in triples):
                            continue
                        if is_native_binary(cand):
                            return cand.resolve(strict=True), True
                except OSError:
                    continue

    # 3. Fallback: keep the executable wrapper cleanly (e.g. Node-based Claude CLI wrapper).
    return resolved, False


def install_client_executable(src: pathlib.Path, is_native: bool, dst: pathlib.Path) -> pathlib.Path:
    if is_native:
        shutil.copy2(src, dst)
        dst.chmod(0o700)
        return dst
    node_bin = shutil.which("node")
    extra_path = f"{pathlib.Path(node_bin).parent}:" if node_bin else ""
    shim = (
        "#!/bin/sh\n"
        + (f'export PATH={shlex.quote(extra_path)}"$PATH"\n' if extra_path else "")
        + f"exec {shlex.quote(str(src))} \"$@\"\n"
    )
    write_private_file(dst, shim, mode=0o700)
    return dst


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


CLAUDE_TURN1 = "HARBOR_E2E_CLAUDE_TURN1"
CLAUDE_TURN2 = "HARBOR_E2E_CLAUDE_TURN2"
CLAUDE_REPLY = "HARBOR_E2E_CLAUDE_MOCK_REPLY"
CODEX_TURN1 = "HARBOR_E2E_CODEX_TURN1"
CODEX_TURN2 = "HARBOR_E2E_CODEX_TURN2"
CODEX_REPLY = "HARBOR_E2E_CODEX_MOCK_REPLY"
UUID_RE = re.compile(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}", re.I)


def _decode_http_body(handler: http.server.BaseHTTPRequestHandler) -> bytes:
    raw = handler.rfile.read(int(handler.headers.get("Content-Length", "0")))
    enc = (handler.headers.get("Content-Encoding") or "").strip().lower()
    if enc == "gzip":
        return gzip.decompress(raw)
    if enc == "zstd":
        try:
            from compression import zstd  # Python 3.14+
        except ImportError:
            return subprocess.run(["zstd", "-d", "-q"], input=raw, capture_output=True, check=True).stdout
        return zstd.decompress(raw)
    return raw


class _AnthropicMessagesHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_GET(self):
        self.send_error(404)

    def do_POST(self):
        endpoint = self.path.split("?", 1)[0]
        if not (endpoint.endswith("/messages") or endpoint.endswith("/messages/count_tokens")):
            self.send_error(404)
            return
        body = json.loads(_decode_http_body(self).decode("utf-8"))
        if self.headers.get("x-api-key") != self.server.key:
            self.send_error(401, "Wrong fixture Anthropic API key")
            return
        if endpoint.endswith("/count_tokens"):
            self._respond_json({"input_tokens": 12})
            return
        messages_json = json.dumps(body.get("messages", []))
        with self.server.lock:
            self.server.observed.append(messages_json)
        message = {
            "id": "msg_harbor_backup_e2e",
            "type": "message",
            "role": "assistant",
            "model": body.get("model", "claude-sonnet-4-6"),
            "content": [{"type": "text", "text": CLAUDE_REPLY}],
            "stop_reason": "end_turn",
            "stop_sequence": None,
            "usage": {"input_tokens": 12, "output_tokens": 5},
        }
        if not body.get("stream"):
            self._respond_json(message)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        events = [
            ("message_start", {"message": dict(message, content=[], stop_reason=None)}),
            ("content_block_start", {"index": 0, "content_block": {"type": "text", "text": ""}}),
            ("content_block_delta", {"index": 0, "delta": {"type": "text_delta", "text": CLAUDE_REPLY}}),
            ("content_block_stop", {"index": 0}),
            ("message_delta", {"delta": {"stop_reason": "end_turn", "stop_sequence": None}, "usage": {"output_tokens": 5}}),
            ("message_stop", {}),
        ]
        try:
            for kind, fields in events:
                payload = json.dumps(dict(fields, type=kind))
                self.wfile.write(f"event: {kind}\ndata: {payload}\n\n".encode("utf-8"))
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass

    def _respond_json(self, payload):
        data = json.dumps(payload).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


class LoopbackAnthropicMessages:
    """Isolated loopback Anthropic Messages mock server on 127.0.0.1:0."""

    def __init__(self, key: str = "SYNTHETIC_HARBOR_E2E_CLAUDE_KEY"):
        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _AnthropicMessagesHandler)
        self.server.key = key
        self.server.observed = []
        self.server.lock = threading.Lock()
        self.key = key
        self.port = self.server.server_port
        self.url = f"http://127.0.0.1:{self.port}"
        self._thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self._thread.start()

    @property
    def observed(self) -> list[str]:
        with self.server.lock:
            return list(self.server.observed)

    def stop(self):
        self.server.shutdown()
        self._thread.join(timeout=5)
        self.server.server_close()


class _OpenAIResponsesHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_GET(self):
        body = json.dumps({"object": "list", "data": [{"id": "test-model", "object": "model", "owned_by": "mock"}]}).encode("utf-8")
        self._reply(body, "application/json")

    def do_POST(self):
        body = json.loads(_decode_http_body(self).decode("utf-8"))
        content = json.dumps(body)
        with self.server.lock:
            self.server.observed.append(content)
        message = {
            "id": "msg_harbor_backup_e2e",
            "type": "message",
            "status": "completed",
            "role": "assistant",
            "content": [{"type": "output_text", "text": CODEX_REPLY, "annotations": []}],
        }
        response = {
            "id": "resp_harbor_backup_e2e",
            "object": "response",
            "status": "completed",
            "model": body.get("model", "test-model"),
            "output": [message],
            "usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15},
        }
        events = [
            {"type": "response.created", "response": {"id": "resp_harbor_backup_e2e", "object": "response", "status": "in_progress", "model": response["model"], "output": []}},
            {"type": "response.output_item.added", "output_index": 0, "item": dict(message, status="in_progress", content=[])},
            {"type": "response.content_part.added", "item_id": "msg_harbor_backup_e2e", "output_index": 0, "content_index": 0, "part": {"type": "output_text", "text": "", "annotations": []}},
            {"type": "response.output_text.delta", "item_id": "msg_harbor_backup_e2e", "output_index": 0, "content_index": 0, "delta": CODEX_REPLY},
            {"type": "response.output_text.done", "item_id": "msg_harbor_backup_e2e", "output_index": 0, "content_index": 0, "text": CODEX_REPLY},
            {"type": "response.content_part.done", "item_id": "msg_harbor_backup_e2e", "output_index": 0, "content_index": 0, "part": message["content"][0]},
            {"type": "response.output_item.done", "output_index": 0, "item": message},
            {"type": "response.completed", "response": response},
        ]
        stream = "".join(f"event: {ev['type']}\ndata: {json.dumps(ev)}\n\n" for ev in events).encode("utf-8")
        self._reply(stream, "text/event-stream")

    def _reply(self, body: bytes, content_type: str):
        self.send_response(200)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        try:
            self.wfile.write(body)
        except (BrokenPipeError, ConnectionResetError):
            pass


class LoopbackOpenAIResponses:
    """Isolated loopback OpenAI Responses mock server on 127.0.0.1:0."""

    def __init__(self):
        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), _OpenAIResponsesHandler)
        self.server.observed = []
        self.server.lock = threading.Lock()
        self.port = self.server.server_port
        self.base_url = f"http://127.0.0.1:{self.port}/v1"
        self._thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self._thread.start()

    @property
    def observed(self) -> list[str]:
        with self.server.lock:
            return list(self.server.observed)

    def stop(self):
        self.server.shutdown()
        self._thread.join(timeout=5)
        self.server.server_close()


def isolated_client_env(base_env: dict[str, str], **overrides: str) -> dict[str, str]:
    env = dict(base_env)
    for key in list(env):
        if key.startswith(("ANTHROPIC_", "OPENAI_")) or key.upper() in ("HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"):
            env.pop(key, None)
    env.update(
        {
            "NO_PROXY": "127.0.0.1,localhost",
            "CLAUDE_CODE_USE_NATIVE_FILE_SEARCH": "1",
        }
    )
    env.update(overrides)
    return env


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
    kwargs = {}
    if stdin_text is None:
        kwargs["stdin"] = subprocess.DEVNULL
    else:
        kwargs["input"] = stdin_text
    res = subprocess.run(
        list(map(str, cmd)),
        env=env,
        cwd=str(cwd),
        text=True,
        capture_output=True,
        timeout=timeout,
        check=False,
        **kwargs,
    )
    if check and res.returncode != 0:
        raise RuntimeError(
            f"command failed ({res.returncode}): {' '.join(map(str, cmd))}\nstdout:\n{res.stdout}\nstderr:\n{res.stderr}"
        )
    return res


def stop_workspace_service(service):
    if service is not None and service.poll() is None:
        service.terminate()
        try:
            service.wait(timeout=10)
        except subprocess.TimeoutExpired:
            service.kill()
            service.wait(timeout=5)


def start_workspace_service(harbor, env, project, bridge):
    # The caller has the current credentials even when the service does not.
    worker_env = dict(env, AWS_ACCESS_KEY_ID="expired-fixture-access", AWS_SECRET_ACCESS_KEY="expired-fixture-secret")
    service = subprocess.Popen([harbor, "_workspace-service"], env=worker_env, cwd=project, stdin=subprocess.DEVNULL)
    try:
        path = bridge / "runtime/workspace.sock"
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline and service.poll() is None:
            with socket.socket(socket.AF_UNIX) as probe:
                if probe.connect_ex(str(path)) == 0:
                    return service
            time.sleep(0.05)
        raise RuntimeError("isolated workspace service did not become ready")
    except BaseException:
        stop_workspace_service(service)
        raise


def stop_bootstrapped_workspace_service(harbor, bridge):
    with socket.socket(socket.AF_UNIX) as probe:
        if probe.connect_ex(str(bridge / "runtime/workspace.sock")) != 0:
            return
        pid, uid, _ = struct.unpack("3i", probe.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, struct.calcsize("3i")))
    assert uid == os.getuid(), "unexpected workspace service user"
    stop_owned_restore_process(harbor, bridge, pid, ["_workspace-service"], signal.SIGTERM)


def stop_owned_restore_process(harbor, bridge, pid, argv, sig):
    with contextlib.closing(os.fdopen(os.pidfd_open(pid), "rb")) as peer:
        process = pathlib.Path(f"/proc/{pid}")
        assert (process / "exe").resolve(strict=True) == harbor, "unexpected workspace executable"
        assert (process / "cmdline").read_bytes().split(b"\x00")[1:-1] == [os.fsencode(arg) for arg in argv]
        assert os.fsencode(f"AGENT_HARBOR_BRIDGE_HOME={bridge}") in (process / "environ").read_bytes().split(b"\x00")
        signal.pidfd_send_signal(peer.fileno(), sig)
        exiting = select.poll()
        exiting.register(peer, select.POLLIN)
        assert exiting.poll(10000), "owned workspace process did not exit"


def restore_after_service_loss(command, harbor, bridge, environment, fixture, restic, operation):
    marker = fixture / f"cold-restore-worker-{operation}"
    resume = fixture / f"release-cold-restore-{operation}"
    shim = fixture / f"pause-cold-restore-{operation}"
    os.mkfifo(resume, 0o600)
    write_private_file(shim, (
        "#!/bin/sh\n"
        f"if [ \"${{AH_MANAGED_STARTED_AT:-}}\" = 'fresh-restore:{operation}' ] && [ \"$3\" = restore ]; then\n"
        f"  {shlex.quote(str(restic))} \"$@\" || exit $?\n"
        f"  printf '%s\n' \"$PPID\" > {shlex.quote(str(marker))}\n"
        f"  read -r _ < {shlex.quote(str(resume))}\n"
        "  exit 0\n"
        "fi\n"
        f"exec {shlex.quote(str(restic))} \"$@\"\n"
    ), mode=0o700)
    server = start_workspace_service(harbor, dict(environment, AGENT_HARBOR_RESTIC_BIN=str(shim)), fixture, bridge)
    try:
        with os.fdopen(os.open(resume, os.O_RDWR), "w", buffering=1) as gate, subprocess.Popen(
            command, env=environment, cwd=fixture, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE
        ) as cli:
            try:
                deadline = time.monotonic() + 60
                while cli.poll() is None and time.monotonic() < deadline:
                    pid = marker.read_text().strip() if marker.exists() else ""
                    if pid.isdecimal():
                        server.kill()
                        assert server.wait(timeout=10) == -signal.SIGKILL
                        stop_owned_restore_process(harbor, bridge, int(pid), ["_fresh-restore-worker", operation], signal.SIGKILL)
                        gate.write("release\n")
                        stdout, stderr = cli.communicate(timeout=90)
                        assert cli.returncode == 0, stderr
                        return json.loads(stdout)
                    time.sleep(0.05)
                raise RuntimeError(f"restore did not reach the extraction boundary (exit={cli.poll()})")
            finally:
                if cli.poll() is None:
                    cli.kill()
                    cli.wait(timeout=10)
                if marker.exists():
                    gate.write("release\n")
    finally:
        stop_workspace_service(server)


def interrupt_before_publication(harbor, restic, env, project, fixture, bridge):
    marker = fixture / "unpublished-snapshot-id"
    resume = fixture / "release-restic-dump"
    shim = fixture / "pause-restic-dump"
    os.mkfifo(resume, 0o600)
    write_private_file(shim, (
        "#!/bin/sh\n"
        "if [ \"$3\" = dump ] && [ \"$4\" = --no-lock ]; then\n"
        f"  printf '%s\\n' \"$5\" > {shlex.quote(str(marker))}\n"
        f"  read -r _ < {shlex.quote(str(resume))}\n"
        "  exit 78\n"
        "fi\n"
        f"exec {shlex.quote(str(restic))} \"$@\"\n"
    ), mode=0o700)
    with os.fdopen(os.open(resume, os.O_RDWR), "w") as gate:
        service = start_workspace_service(harbor, dict(env, AGENT_HARBOR_RESTIC_BIN=str(shim)), project, bridge)
        proc = None
        try:
            proc = subprocess.Popen([harbor, "backup", "now", "--json"], env=env, cwd=project,
                                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            deadline = time.monotonic() + 90
            while time.monotonic() < deadline and proc.poll() is None:
                snapshot = marker.read_text().strip() if marker.exists() else ""
                if re.fullmatch(r"[0-9a-f]{64}", snapshot):
                    proc.kill()
                    assert proc.wait(timeout=10) == -signal.SIGKILL
                    service.kill()
                    assert service.wait(timeout=10) == -signal.SIGKILL
                    with contextlib.closing(sqlite3.connect(bridge / "runtime/workspace.sqlite")) as db:
                        job = db.execute("SELECT id, phase, result FROM backup_jobs ORDER BY rowid DESC LIMIT 1").fetchone()
                    assert job and job[1:] == ("running", None), job
                    return snapshot, job[0]
                time.sleep(0.05)
            raise RuntimeError(f"source backup did not reach the publication boundary (exit={proc.poll()})")
        finally:
            if proc is not None and proc.poll() is None:
                proc.kill()
                proc.wait(timeout=10)
            gate.write("release\n")
            stop_workspace_service(service)


def first_durable_backup(harbor, env, project):
    operation = "0123456789abcdef0123456789abcdef"
    command = [harbor, "backup", "now", "--allow-new-writer", "--operation-id", operation, "--json"]
    submitted = json.loads(run_cmd([*command, "--detach"], env, project).stdout)
    assert submitted["operation_id"] == operation and submitted["phase"] in ("queued", "running"), submitted
    completed = json.loads(run_cmd(command, env, project, timeout=120).stdout)
    status = json.loads(run_cmd([harbor, "workspace", "backup-status", operation], env, project).stdout)
    assert status["phase"] == "completed" and status["result"] == completed, status
    assert completed["manifest"]["backup_operation_id"] == operation, completed
    return completed


def verify_workspace_schedule(harbor, env, project, bridge):
    command = [harbor, "backup", "daemon"]
    run_cmd([harbor, "backup", "config", "--schedule", "5", "--json"], env, project)
    initial = json.loads(run_cmd([*command, "status", "--json"], env, project).stdout)
    assert initial["running"] and initial["interval_minutes"] == 5, initial
    stop_bootstrapped_workspace_service(harbor, bridge)
    database = bridge / "runtime/workspace.sqlite"
    with contextlib.closing(sqlite3.connect(database)) as db, db:
        epoch, = db.execute("SELECT epoch FROM backup_schedule").fetchone()
        db.execute("UPDATE backup_schedule SET next_at = 0")
    service = start_workspace_service(harbor, env, project, bridge)
    try:
        assert service.pid != initial["pid"], initial
        deadline = time.monotonic() + 30
        operation = None
        while time.monotonic() < deadline:
            with contextlib.closing(sqlite3.connect(database)) as db:
                jobs = db.execute(
                    "SELECT id, phase FROM backup_jobs WHERE json_extract(CAST(request AS TEXT), '$.schedule_epoch') = ?",
                    (epoch,),
                ).fetchall()
            if jobs:
                assert len(jobs) == 1 and jobs[0][1] == "queued", jobs
                operation = jobs[0][0]
                break
            time.sleep(0.1)
        assert operation is not None, "overdue schedule did not enqueue after restarting the service"
        waiting = json.loads(run_cmd([*command, "status", "--json"], env, project).stdout)
        assert waiting["running"] and waiting["awaiting_credentials"], waiting
        started = json.loads(run_cmd([*command, "start", "--json"], env, project).stdout)
        assert started["pid"] == service.pid and not started.get("awaiting_credentials"), started
        query = [harbor, "workspace", "backup-status", operation]
        deadline = time.monotonic() + 90
        while time.monotonic() < deadline:
            job = json.loads(run_cmd(query, env, project).stdout)
            if job["phase"] in ("completed", "failed"):
                break
            time.sleep(0.1)
        assert job["phase"] == "completed" and job["result"]["trigger"] == "schedule", job
        assert job["result"]["manifest"]["backup_operation_id"] == operation, job
        stopped = json.loads(run_cmd([*command, "stop", "--json"], env, project).stdout)
        assert not stopped["running"] and service.poll() is None, stopped
        assert json.loads(run_cmd(query, env, project).stdout) == job
        config = json.loads((bridge / "backup/backup.json").read_text())
        assert config["schedule_minutes"] == 5, config
        print("PASS S3: service restart retained one overdue scheduled backup; schedule stop kept the service and receipt", flush=True)
    finally:
        stop_workspace_service(service)


def verify_workspace_update_barrier(harbor, env, project, bridge, fixture, sqlite):
    prefix = fixture / "update-fixture"
    managed = prefix / "releases/fixture/agent-harbor"
    managed.parent.mkdir(parents=True)
    shutil.copy2(harbor, managed)
    write_private_file(prefix / ".agent-harbor-distribution", "agent-harbor-distribution-v1\n")
    trace = prefix / "update-receipt"
    database = bridge / "runtime/workspace.sqlite"
    write_private_file(prefix / "manage.sh", """set -eu
test "$1" = update
receipt=$("$HARBOR_TEST_SQLITE" "$HARBOR_TEST_WORKSPACE_DB" "
    SELECT json_extract(CAST(result AS TEXT), '$.snapshot_id')
    FROM backup_jobs WHERE phase = 'completed'
        AND json_extract(CAST(request AS TEXT), '$.trigger') = 'pre-update'
    ORDER BY rowid DESC LIMIT 1")
test ${#receipt} -eq 64
printf '%s\n' "$receipt" > "$HARBOR_TEST_UPDATE_TRACE"
""")
    child_env = dict(env, HARBOR_TEST_WORKSPACE_DB=str(database), HARBOR_TEST_UPDATE_TRACE=str(trace),
                     HARBOR_TEST_SQLITE=str(sqlite))
    service = start_workspace_service(harbor, env, project, bridge)
    try:
        expired_env = {key: value for key, value in child_env.items() if not key.startswith("AWS_")}
        refused = run_cmd([managed, "update"], expired_env, project, check=False)
        assert refused.returncode != 0 and "update blocked by pre-update backup" in refused.stderr, refused.stderr
        assert not trace.exists(), "installer ran before obtaining a backup receipt"
        run_cmd([managed, "update"], child_env, project, timeout=120)
        task = json.loads(run_cmd([harbor, "workspace", "backup-status"], env, project).stdout)
        assert task["phase"] == "completed" and task["result"]["trigger"] == "pre-update", task
        assert task["result"]["snapshot_id"] == trace.read_text().strip(), task
        print("PASS S3: update waited for its durable checkpoint and blocked the installer when credentials were missing", flush=True)
    finally:
        stop_workspace_service(service)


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

    codex_resolved = resolve_client_executable(args.codex, "codex", "--codex") if args.codex else None
    claude_resolved = resolve_client_executable(args.claude, "claude", "--claude") if args.claude else None
    magpie_src = verify_native_executable(args.magpie, "--magpie") if args.magpie else None

    work_root = canonical_pwd(args.work_root)
    if not work_root.is_dir():
        raise RuntimeError(f"--work-root is not a directory: {work_root}")

    raw_root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-backup-e2e-", dir=str(work_root)))
    raw_root.chmod(0o700)
    root = canonical_pwd(raw_root)

    webdav = None
    codex_mock = None
    claude_mock = None
    ssd_pty = None
    ssd_recorded_socket = (None, None)
    ssd_env = None
    ssd_bridge = None
    harbor_bin = None
    source_workspace_service = None
    target_workspace_service = None
    mapped_workspace = None
    bridge_2 = None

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
        if codex_resolved is not None:
            codex_src, codex_native = codex_resolved
            codex_bin = install_client_executable(codex_src, codex_native, bin_dir / "codex")
            print(f"CLIENT codex resolved: {codex_src} (native={codex_native})", flush=True)

        claude_bin = None
        if claude_resolved is not None:
            claude_src, claude_native = claude_resolved
            claude_bin = install_client_executable(claude_src, claude_native, bin_dir / "claude")
            print(f"CLIENT claude resolved: {claude_src} (native={claude_native})", flush=True)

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

        s3_env = {}
        if args.s3_endpoint:
            cloud_repo = f"s3:{args.s3_endpoint}/harbor-e2e/checkpoints"
            init_backend_args = ["--isolated-s3"]
            s3_env = {"AWS_ACCESS_KEY_ID": "harbor-fixture", "AWS_SECRET_ACCESS_KEY": "harbor-fixture-secret",
                      "AWS_DEFAULT_REGION": "us-east-1"}
            # Keep a fixture rclone config so the protected path assertions still run.
            rclone_conf_text = "[fixture]\ntype = local\n"
        else:
            webdav_dir = root / "webdav-store"
            webdav_env = {"PATH": f"{bin_dir}:/usr/bin:/bin", "HOME": str(root / "webdav-home"), "TMPDIR": str(root / "webdav-tmp")}
            (root / "webdav-home").mkdir(mode=0o700)
            (root / "webdav-tmp").mkdir(mode=0o700)
            webdav = LoopbackWebDAV(rclone_bin, webdav_dir, webdav_env)
            webdav_url = webdav.start()
            print(f"PASS loopback WebDAV server started at {webdav_url}", flush=True)
            cloud_repo = "rclone:cloud:harbor-backup"
            init_backend_args = []
            rclone_conf_text = f"[cloud]\ntype = webdav\nurl = {webdav_url}\nvendor = other\n"

        # Prepare protected secret files inside a dedicated project tree (`nested_secret_proj`)
        # to prove protected-path exclusion even when password_file / rclone.conf sit inside a project tree,
        # plus keep a separate copy under `cloud_creds` for Gate 6 after container destruction.
        nested_secret_proj = root / "nested-secret-project"
        nested_secret_proj.mkdir(mode=0o700)
        pw_file = nested_secret_proj / "repo.pw"
        rclone_conf = nested_secret_proj / "rclone.conf"
        passphrase = "harbor-e2e-fixture-passphrase-2026\n"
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

        # Source workspace (bridge_home_1) & main project tree located under $HOME
        # so an AGY existing-environment Profile registered at $HOME exercises the
        # scoped .gemini protection without blocking projects inside $HOME.
        bridge_1 = root / "bridge1"
        bridge_1.mkdir(mode=0o700)
        write_private_file(bridge_1 / ".agent-harbor-bridge", "agent-harbor-bridge-state-v1\n", mode=0o600)
        env_1 = make_workspace_env(root, "ws1", bin_dir, herdr_bin, restic_bin, rclone_bin, sqlite3_bin, bridge_1)
        env_1.update(s3_env)
        ws1_home = pathlib.Path(env_1["HOME"])

        main_project = ws1_home / "project-alpha"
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
        os.symlink(os.path.relpath(pw_file, main_project), main_project / "leak_pw")

        # Create isolated Profile via real CLI.
        prof = json.loads(run_cmd([harbor_bin, "profiles", "new", "BackupE2E"], env_1, main_project).stdout)
        profile_id = prof["id"]
        source_ws_id = prof["workspace_id"]
        codex_binding = next(c for c in prof["clients"] if c["client"] == "codex")
        claude_binding = next(c for c in prof["clients"] if c["client"] == "claude")
        codex_home = pathlib.Path(codex_binding["home"])
        codex_sqlite = pathlib.Path(codex_binding["sqlite"])
        claude_home = pathlib.Path(claude_binding["home"])
        claude_runtime = pathlib.Path(claude_binding["runtime"])

        # Register an AGY existing-environment Profile at $HOME alongside .gemini client state.
        agy_profile_id = "dddddddddddddddddddddddddddddddd"
        agy_env_id = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
        write_private_file(ws1_home / ".gemini/antigravity-cli/state.txt", "AGY_STATE_CANARY\n", mode=0o600)
        write_private_file(ws1_home / ".gemini/config/settings.json", json.dumps({"theme": "dark"}) + "\n", mode=0o600)
        profiles_json_path = bridge_1 / "profiles.json"
        profiles_reg = json.loads(profiles_json_path.read_text(encoding="utf-8"))
        profiles_reg["profiles"].append(
            {
                "id": agy_profile_id,
                "workspace_id": source_ws_id,
                "name": "Antigravity environment",
                "kind": "existing-environment",
                "clients": [
                    {
                        "id": agy_env_id,
                        "client": "agy",
                        "home": str(ws1_home),
                        "sqlite": "",
                        "home_identity": f"ino:{ws1_home.stat().st_ino}",
                        "sqlite_identity": "",
                    }
                ],
            }
        )
        write_private_json(profiles_json_path, profiles_reg)
        initial_profiles = json.loads(run_cmd([harbor_bin, "profiles", "list"], env_1, main_project).stdout)
        assert any(p["id"] == agy_profile_id and p["kind"] == "existing-environment" for p in initial_profiles), initial_profiles

        # Seed Profile files: credentials (excluded when include_credentials=false) + normal state.
        write_private_file(codex_home / "auth.json", json.dumps({"access_token": "CODEX_AUTH_CANARY"}) + "\n", mode=0o600)
        write_private_file(
            codex_home / "accounts/acc1.auth.json",
            json.dumps({"access_token": "CODEX_SAVED_ACCOUNT_CANARY"}) + "\n",
            mode=0o600,
        )
        write_private_file(codex_home / "oauth_cache.json", json.dumps({"token": "OAUTH_CANARY"}) + "\n", mode=0o600)
        write_private_file(codex_home / "history.jsonl", json.dumps({"prompt": "codex turn 1"}) + "\n", mode=0o600)
        write_private_file(claude_home / ".credentials.json", json.dumps({"token": "CLAUDE_CREDS_CANARY"}) + "\n", mode=0o600)

        # Seed exact conversation transcripts for Codex & Claude (using real isolated Turn 1
        # against loopback mock servers whenever --codex / --claude are provided).
        codex_uuid = "11111111-2222-4333-8444-555555555555"
        claude_uuid = "66666666-7777-4888-8999-aaaaaaaaaaaa"
        claude_version = "2.1.332"

        if codex_bin is not None:
            codex_mock = LoopbackOpenAIResponses()
            write_private_file(
                codex_home / "config.toml",
                'check_for_update_on_startup = false\n'
                'model = "test-model"\n'
                'model_provider = "isolated"\n'
                'cli_auth_credentials_store = "file"\n'
                '[model_providers.isolated]\n'
                'name = "isolated"\n'
                f'base_url = "{codex_mock.base_url}"\n'
                'requires_openai_auth = false\n'
                'wire_api = "responses"\n'
                f'[projects.{json.dumps(str(main_project))}]\n'
                'trust_level = "trusted"\n',
                mode=0o600,
            )
            codex_env_1 = isolated_client_env(
                env_1,
                CODEX_HOME=str(codex_home),
                CODEX_SQLITE_HOME=str(codex_sqlite),
            )
            codex_t1 = run_cmd(
                [codex_bin, "exec", "--skip-git-repo-check", "--json", CODEX_TURN1],
                codex_env_1,
                main_project,
                timeout=90,
            )
            found_codex_uuid = None
            for line in codex_t1.stdout.splitlines():
                line = line.strip()
                if not line.startswith("{"):
                    continue
                try:
                    ev = json.loads(line)
                except json.JSONDecodeError:
                    continue
                if ev.get("type") == "thread.started" and ev.get("thread_id"):
                    found_codex_uuid = ev["thread_id"]
                    break
            if not found_codex_uuid:
                rollouts = sorted((codex_home / "sessions").rglob("rollout-*.jsonl"))
                for rp in reversed(rollouts):
                    m = UUID_RE.search(rp.name)
                    if m:
                        found_codex_uuid = m.group(0)
                        break
            assert found_codex_uuid and UUID_RE.fullmatch(found_codex_uuid), (
                f"failed to extract real Codex thread UUID from Turn 1:\n{codex_t1.stdout}\n{codex_t1.stderr}"
            )
            assert any(CODEX_TURN1 in req for req in codex_mock.observed), (
                f"Codex loopback mock did not observe Turn 1: {codex_mock.observed}"
            )
            codex_uuid = found_codex_uuid
            print(f"PASS real isolated Codex Turn 1 seeded UUID {codex_uuid}", flush=True)
        else:
            write_private_file(
                codex_home / "sessions/2026/12/02" / f"rollout-2026-12-02T00-00-00-{codex_uuid}.jsonl",
                json.dumps({"id": codex_uuid, "cwd": str(main_project), "type": "session_meta"}) + "\n",
                mode=0o600,
            )

        if claude_bin is not None:
            claude_mock = LoopbackAnthropicMessages()
            claude_ver_out = run_cmd([claude_bin, "--version"], isolated_client_env(env_1), main_project, timeout=20).stdout.strip()
            if claude_ver_out:
                claude_version = claude_ver_out.split()[0]
            write_private_json(
                claude_home / "settings.json",
                {
                    "theme": "dark",
                    "env": {
                        "ANTHROPIC_API_KEY": claude_mock.key,
                        "ANTHROPIC_BASE_URL": claude_mock.url,
                    },
                },
                mode=0o600,
            )
            write_private_json(
                claude_home / ".claude.json",
                {
                    "hasCompletedOnboarding": True,
                    "theme": "dark",
                    "projects": {str(main_project): {"hasTrustDialogAccepted": True}},
                },
                mode=0o600,
            )
            claude_env_1 = isolated_client_env(
                env_1,
                CLAUDE_CONFIG_DIR=str(claude_home),
                TMPDIR=str(claude_runtime),
                XDG_RUNTIME_DIR=str(claude_runtime),
                ANTHROPIC_API_KEY=claude_mock.key,
                ANTHROPIC_BASE_URL=claude_mock.url,
            )
            claude_t1 = run_cmd(
                [claude_bin, "-p", "--output-format", "json", "--session-id", claude_uuid, CLAUDE_TURN1],
                claude_env_1,
                main_project,
                timeout=90,
            )
            try:
                t1_json = json.loads(claude_t1.stdout.strip().splitlines()[-1])
                if isinstance(t1_json, dict) and t1_json.get("session_id"):
                    claude_uuid = t1_json["session_id"]
            except Exception:
                pass
            assert list((claude_home / "projects").glob(f"*/{claude_uuid}.jsonl")), (
                f"real Claude Turn 1 did not write transcript for {claude_uuid} under {claude_home / 'projects'}"
            )
            assert any(CLAUDE_TURN1 in req for req in claude_mock.observed), (
                f"Claude loopback mock did not observe Turn 1: {claude_mock.observed}"
            )
            print(f"PASS real isolated Claude Turn 1 seeded UUID {claude_uuid}", flush=True)
        else:
            write_private_file(claude_home / "settings.json", json.dumps({"theme": "dark"}) + "\n", mode=0o600)
            write_private_file(
                claude_home / "projects/project-alpha" / f"{claude_uuid}.jsonl",
                json.dumps({"cwd": str(main_project), "type": "user", "message": {"role": "user", "content": CLAUDE_TURN1}}) + "\n",
                mode=0o600,
            )

        # Install Herdr official hooks into the isolated Codex & Claude Profile roots on bridge_1
        # so source sessions have authentic recovery integration before snapshotting.
        run_cmd(
            [herdr_bin, "integration", "install", "codex"],
            isolated_client_env(env_1, CODEX_HOME=str(codex_home), CODEX_SQLITE_HOME=str(codex_sqlite)),
            main_project,
            timeout=20,
        )
        run_cmd(
            [herdr_bin, "integration", "install", "claude"],
            isolated_client_env(env_1, CLAUDE_CONFIG_DIR=str(claude_home)),
            main_project,
            timeout=20,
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
                "codex_session_id": codex_uuid,
                "conversation_id_source": "observed",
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
                    "pane": "w2:p1",
                    "socket_identity": "dev:1:ino:2",
                    "run_token": "run-e2e-codex-001",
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
                "run_token": "run-e2e-claude-001",
                "herdr_tab": "t2",
                "herdr_pane": "w2:p2",
                "herdr_socket_identity": "dev:1:ino:2",
                "profile": {
                    "workspace_id": source_ws_id,
                    "profile_id": profile_id,
                    "client": "claude",
                    "environment_id": claude_binding["id"],
                },
                "claude_environment": {
                    "executable": str(claude_bin) if claude_bin else "/usr/bin/claude",
                    "version": claude_version,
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
                    "pane": "w2:p2",
                    "socket_identity": "dev:1:ino:2",
                    "run_token": "run-e2e-claude-001",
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

        # Initialize the restic repository via Harbor CLI.
        init_cfg = json.loads(
            run_cmd(
                [
                    harbor_bin,
                    "backup",
                    "init",
                    "--repo",
                    cloud_repo,
                    *init_backend_args,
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
        if args.s3_endpoint:
            assert init_cfg["repository"] == f"{cloud_repo}/.harbor-workspaces/v1/{source_ws_id}/{source_ws_id}/repo", init_cfg
            cloud_repo = init_cfg["repository"]
        else:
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
        if args.s3_endpoint:
            source_workspace_service = start_workspace_service(harbor_bin, env_1, main_project, bridge_1)
        conn_writer = sqlite3.connect(str(db_path), isolation_level=None)
        conn_reader = None
        try:
            conn_writer.execute("PRAGMA journal_mode=WAL;")
            conn_writer.execute("PRAGMA wal_autocheckpoint=0;")
            conn_writer.execute("CREATE TABLE IF NOT EXISTS harbor_e2e_wal_threads (id INTEGER PRIMARY KEY, body TEXT NOT NULL);")
            conn_writer.execute("DELETE FROM harbor_e2e_wal_threads;")
            conn_writer.execute("BEGIN;")
            for idx in range(1, 11):
                conn_writer.execute("INSERT INTO harbor_e2e_wal_threads (id, body) VALUES (?, ?);", (idx, f"base-row-{idx}"))
            conn_writer.execute("COMMIT;")

            # Hold an active reader transaction open so WAL frames cannot be checkpointed away.
            conn_reader = sqlite3.connect(str(db_path), isolation_level=None)
            conn_reader.execute("BEGIN;")
            assert conn_reader.execute("SELECT count(*) FROM harbor_e2e_wal_threads;").fetchone()[0] == 10

            # Write 40 fresh committed rows strictly into the uncheckpointed WAL file.
            conn_writer.execute("BEGIN;")
            for idx in range(11, 51):
                conn_writer.execute("INSERT INTO harbor_e2e_wal_threads (id, body) VALUES (?, ?);", (idx, f"wal-row-{idx}"))
            conn_writer.execute("COMMIT;")

            wal_path = pathlib.Path(str(db_path) + "-wal")
            assert wal_path.is_file() and wal_path.stat().st_size > 0, "expected non-empty uncheckpointed SQLite -wal file"

            # Leave an uncommitted write open in the writer connection while Harbor snapshots live!
            conn_writer.execute("BEGIN;")
            conn_writer.execute("INSERT INTO harbor_e2e_wal_threads (id, body) VALUES (?, ?);", (999, "uncommitted-should-not-appear"))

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
        if args.s3_endpoint:
            operation = run_no_creds["manifest"]["backup_operation_id"]
            status = json.loads(run_cmd([harbor_bin, "workspace", "backup-status", operation], env_1, main_project).stdout)
            assert status["phase"] == "completed" and status["result"] == run_no_creds, status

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
        checkpoint_state = extract_g1 / stage_rel / "state"
        checkpoint = checkpoint_state / "workspace.sqlite"
        assert run_no_creds["manifest"]["session_store"] == "sqlite-v1"
        assert checkpoint.is_file(), "workspace session checkpoint missing from the restic payload"
        for filename in ("sessions.json", "session_organization.json", "session_responses.json"):
            assert not (checkpoint_state / filename).exists(), f"duplicated session state in checkpoint: {filename}"
        checkpoint_db = sqlite3.connect(checkpoint.as_uri() + "?mode=ro", uri=True)
        try:
            checkpoint_ids = [row[0] for row in checkpoint_db.execute("SELECT id FROM sessions ORDER BY position")]
        finally:
            checkpoint_db.close()
        assert checkpoint_ids == [session["id"] for session in sessions_payload], "session checkpoint changed record identity or order"
        print("PASS SQLite workspace checkpoint preserved session identity and order", flush=True)
        restored_db = extract_g1 / stage_rel / "profiles" / profile_id / "sqlite" / "state_5.sqlite"
        assert restored_db.is_file(), f"backed-up SQLite DB missing at {restored_db}"
        for suffix in ("-wal", "-shm", "-journal"):
            assert not pathlib.Path(str(restored_db) + suffix).exists(), f"SQLite sidecar {suffix} leaked into snapshot"

        integrity = run_cmd([sqlite3_bin, str(restored_db), "PRAGMA integrity_check;"], base_probe_env, root).stdout.strip()
        assert integrity == "ok", f"PRAGMA integrity_check failed: {integrity!r}"
        row_count = int(run_cmd([sqlite3_bin, str(restored_db), "SELECT count(*) FROM harbor_e2e_wal_threads;"], base_probe_env, root).stdout.strip())
        assert row_count == 50, f"expected 50 committed WAL rows in backed-up DB, got {row_count}"
        uncommitted_rows = int(
            run_cmd([sqlite3_bin, str(restored_db), "SELECT count(*) FROM harbor_e2e_wal_threads WHERE id = 999;"], base_probe_env, root).stdout.strip()
        )
        assert uncommitted_rows == 0, "uncommitted SQLite write unexpectedly appeared in backup"
        print(f"PASS Gate 1: Live WAL SQLite .backup integrity verified (50 rows, integrity_check=ok, snapshot={snap_no_creds[:8]})", flush=True)

        # =====================================================================
        # GATE 2: Credential & protected-path boundary (`false` vs `true`)
        # =====================================================================
        paths_no_creds = restic_ls_paths(restic_bin, rclone_bin, cloud_repo, snap_no_creds, env_1, pw_file, rclone_conf, root)
        for forbidden in (
            "/codex/auth.json",
            "/codex/accounts/acc1.auth.json",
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

        assert any(p.endswith("/codex/history.jsonl") for p in paths_no_creds), "codex/history.jsonl missing"
        assert any(p.endswith("/claude/settings.json") for p in paths_no_creds), "claude/settings.json missing"

        manifest_no_creds = run_no_creds["manifest"]
        skipped_paths = {item["path"] for item in manifest_no_creds.get("skipped_projects", [])}
        assert str(nested_secret_proj) in skipped_paths, f"nested secret project should be skipped: {manifest_no_creds}"
        assert str(main_project) not in skipped_paths, f"project under $HOME must not be skipped when AGY Profile is registered at $HOME: {manifest_no_creds}"
        proj_manifest = next(p for p in manifest_no_creds["projects"] if p["original_path"] == str(main_project))
        staged_project = bridge_1 / "backup/stage/projects" / proj_manifest["id"]
        assert str(staged_project / ".env") in paths_no_creds, ".harbor-backup-include did not preserve .env"
        assert str(staged_project / "src/main.txt") in paths_no_creds, "normal project file under $HOME missing (AGY profile overlap bug?)"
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
        assert any(p.endswith("/codex/accounts/acc1.auth.json") for p in paths_with_creds), (
            "codex/accounts/acc1.auth.json missing when include_credentials=true"
        )
        assert any(p.endswith("/claude/.credentials.json") for p in paths_with_creds), "claude/.credentials.json missing when include_credentials=true"
        assert any(p.endswith("/magpie/bin/data/providers.json") for p in paths_with_creds), "magpie/bin/data missing when include_credentials=true"
        assert any(p.endswith("/magpie/web.key") for p in paths_with_creds), "magpie/web.key missing when include_credentials=true"
        for still_forbidden in ("/repo.key", "/backend.env", "/repo.pw", "/rclone.conf", "/leak_pw", "/node_modules/keep.txt", "/big.bin"):
            leaked = [p for p in paths_with_creds if p.endswith(still_forbidden) or still_forbidden in p]
            assert not leaked, f"Gate 2 (include_credentials=true) leaked protected path {still_forbidden!r}: {leaked}"
        print(f"PASS Gate 2: Credential (incl. accounts/acc1.auth.json) & AGY $HOME boundary verified (no-creds={snap_no_creds[:8]}, with-creds={snap_with_creds[:8]})", flush=True)

        # =====================================================================
        # GATE 3: Incomplete `harbor-pending` snapshot rejection & `--dry-run` on non-empty project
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

        # Verify `ah restore --dry-run --snapshot latest --json` succeeds on non-empty existing project,
        # selects latest `harbor-complete` (ignoring `harbor-pending`), and reports existing_non_empty=true, will_write=false.
        dry_latest = json.loads(
            run_cmd([harbor_bin, "restore", "--dry-run", "--snapshot", "latest", "--json"], env_1, main_project).stdout
        )
        assert dry_latest["dry_run"] is True, dry_latest
        assert dry_latest["snapshot_id"] == snap_with_creds, (
            f"expected latest to select complete snapshot {snap_with_creds}, got {dry_latest}"
        )
        dry_main_proj = next(
            (p for p in dry_latest.get("projects", []) if p.get("target_path") == str(main_project)),
            None,
        )
        assert dry_main_proj is not None, f"missing {main_project} in restore --dry-run projects: {dry_latest}"
        assert dry_main_proj.get("existing_non_empty") is True, dry_main_proj
        assert dry_main_proj.get("will_write") is False, dry_main_proj

        # Also verify `ah restore --harbor-only --dry-run --snapshot latest --json`.
        dry_harbor_only = json.loads(
            run_cmd([harbor_bin, "restore", "--harbor-only", "--dry-run", "--snapshot", "latest", "--json"], env_1, main_project).stdout
        )
        assert dry_harbor_only["dry_run"] is True, dry_harbor_only
        assert dry_harbor_only["snapshot_id"] == snap_with_creds, dry_harbor_only
        ho_main_proj = next(
            (p for p in dry_harbor_only.get("projects", []) if p.get("target_path") == str(main_project)),
            None,
        )
        assert ho_main_proj is not None, f"missing {main_project} in --harbor-only --dry-run projects: {dry_harbor_only}"
        assert ho_main_proj.get("existing_non_empty") is True, ho_main_proj
        assert ho_main_proj.get("will_write") is False, ho_main_proj
        print(f"PASS Gate 3: Incomplete harbor-pending ({pending_id[:8]}) rejected; --dry-run & --harbor-only --dry-run verified on non-empty project", flush=True)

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
        # On OverlayFS / tmpfs containers, stableFilesystemIdentityFromFD intentionally returns ""
        # (ino:<ino> without a persistent volume UUID), so target_filesystem_id may legitimately be "".
        initial_fsid = ssd_init.get("target_filesystem_id", "")
        assert isinstance(initial_fsid, str), ssd_init
        assert ssd_init.get("auto_on_stop") is True, ssd_init

        ssd_first = json.loads(run_cmd([ssd_bin_dir / "agent-harbor", "backup", "now", "--json"], ssd_env, root, timeout=60).stdout)
        assert len(ssd_first["snapshot_id"]) == 64

        # Start a fixture-owned Herdr workspace for bridge-ssd so we exercise the real `ah stop` hook.
        ssd_pty = start_pty_herdr_workspace(ssd_bin_dir / "agent-harbor", ssd_env, ssd_bridge, root)
        ssd_proc, ssd_master_fd, ssd_stop_drain, ssd_recorded_socket = ssd_pty

        # Hide the config for the manual check, keeping the initialized file intact.
        ssd_repo_config = ssd_repo / "config"
        detached_ssd_config = root / "detached-ssd-config"
        ssd_repo_config.rename(detached_ssd_config)
        unmounted_manual = run_cmd([ssd_bin_dir / "agent-harbor", "backup", "now", "--json"], ssd_env, root, check=False, timeout=30)
        detached_ssd_config.rename(ssd_repo_config)
        assert unmounted_manual.returncode != 0, "manual `ah backup now` must fail when <repo>/config is missing"
        assert "unmount" in (unmounted_manual.stderr + unmounted_manual.stdout).lower() or "unavailable" in (unmounted_manual.stderr + unmounted_manual.stdout).lower(), (
            unmounted_manual.stdout + unmounted_manual.stderr
        )

        # Move the entire repository away before stop to verify zero recreation.
        detached_ssd_repo = root / "detached-ssd-repo"
        ssd_repo.rename(detached_ssd_repo)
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

        # Verify mismatched target_filesystem_id guard even when `<repo>/config` exists (works on
        # both persistent-UUID filesystems and OverlayFS/tmpfs containers where initial_fsid == "").
        detached_ssd_repo.rename(ssd_repo)
        ssd_cfg_path = ssd_bridge / "backup/backup.json"
        ssd_cfg_data = json.loads(ssd_cfg_path.read_text(encoding="utf-8"))
        ssd_cfg_data["target_filesystem_id"] = "fsid:deadbeefcafebabe"
        write_private_json(ssd_cfg_path, ssd_cfg_data)
        fsid_fail = run_cmd([ssd_bin_dir / "agent-harbor", "backup", "now", "--json"], ssd_env, root, check=False, timeout=30)
        assert fsid_fail.returncode != 0, "backup now must fail when target_filesystem_id mismatches"
        fsid_output = fsid_fail.stdout + fsid_fail.stderr
        assert "backup repository path is unavailable or unmounted; mount the backup disk" in fsid_output, fsid_output
        print(
            f"PASS Gate 4: Removable SSD unmount (skipped_unmounted, zero repo recreation) & filesystem-ID guard verified "
            f"(host_fsid={initial_fsid or '<none/overlayfs>'})",
            flush=True,
        )

        # =====================================================================
        # GATE 5: Same-host Time Machine rollback (`pre-rollback`)
        # =====================================================================
        # Mutate sessions.json and project files while leaving node_modules/keep.txt intact.
        mutated_sessions = [dict(sessions_payload[0], name="MUTATED_CORRUPT_NAME")]
        write_private_json(bridge_1 / "sessions.json", mutated_sessions)
        (main_project / "src/main.txt").unlink()
        write_private_file(main_project / ".env", "CORRUPTED_DOTENV=1\n", mode=0o600)
        assert (main_project / "node_modules/keep.txt").read_text(encoding="utf-8") == "KEEP_NODE_MODULES\n"

        rollback_args = [
            harbor_bin, "restore", "--snapshot", snap_with_creds, "--overwrite-projects", "--yes", "--json",
        ]
        if args.s3_endpoint:
            stop_workspace_service(source_workspace_service)
            operation = "acbdacbdacbdacbdacbdacbdacbdacbd"
            rollback_args.extend(["--operation-id", operation])
            rollback_res = restore_after_service_loss(
                rollback_args, harbor_bin, bridge_1, env_1, root, restic_bin, operation,
            )
            stop_bootstrapped_workspace_service(harbor_bin, bridge_1)
            source_workspace_service = start_workspace_service(harbor_bin, env_1, main_project, bridge_1)
            receipt = json.loads(run_cmd(
                [harbor_bin, "workspace", "restore-status", operation], env_1, main_project,
            ).stdout)
            assert receipt["attempt"] == 2 and receipt["job_id"] == operation and receipt["result"] == rollback_res, receipt
            replay = run_cmd(rollback_args, dict(env_1, AGENT_HARBOR_RESTIC_BIN=str(root / "missing-restic")), main_project)
            assert json.loads(replay.stdout) == rollback_res
            assert not (bridge_1 / "backup/rollback-stage").exists()
            print("PASS Gate 5: rollback resumed after losing its service and worker and replayed the original receipt", flush=True)
        else:
            rollback_res = json.loads(run_cmd(rollback_args, env_1, main_project, timeout=120).stdout)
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
        sessions_after_rb = json.loads(run_cmd([harbor_bin, "sessions", "--json", "--full"], env_1, main_project).stdout)
        rb_by_id = {s["id"]: s for s in sessions_after_rb}
        assert set(rb_by_id.keys()) == {codex_sess_id, claude_sess_id, magpie_sess_id}, rb_by_id
        assert rb_by_id[codex_sess_id]["name"] == "E2E Codex Local"
        assert (bridge_1 / "session-set").exists() and not (bridge_1 / "sessions.json").exists()
        assert rb_by_id[codex_sess_id]["project_id"] == run_with_creds["manifest"]["project_bindings"][str(main_project)]
        print(f"PASS Gate 5: Same-host Time Machine rollback verified (pre-rollback={pre_rb_id[:8]})", flush=True)

        # Publish a clean post-rollback snapshot as the source recovery point.
        final_clean = json.loads(run_cmd([harbor_bin, "backup", "now", "--json"], env_1, main_project, timeout=120).stdout)
        snap_final_clean = final_clean["snapshot_id"]
        assert len(snap_final_clean) == 64
        if args.s3_endpoint:
            write_private_file(main_project / "src/main.txt", "UNPUBLISHED_SOURCE_CONTENT\n")
            stop_workspace_service(source_workspace_service)
            interrupted, operation = interrupt_before_publication(harbor_bin, restic_bin, env_1, main_project, root, bridge_1)
            raw = json.loads(run_cmd([harbor_bin, "backup", "snapshots", "--all-raw", "--json"], env_1, main_project).stdout)
            assert any(s["id"] == interrupted and not s["complete"] for s in raw), raw
            complete = json.loads(run_cmd([harbor_bin, "backup", "snapshots", "--limit", "1", "--json"], env_1, main_project).stdout)
            assert [snap["id"] for snap in complete] == [snap_final_clean], complete
            source_workspace_service = start_workspace_service(harbor_bin, env_1, main_project, bridge_1)
            pending = json.loads(run_cmd([harbor_bin, "workspace", "backup-status", operation], env_1, main_project).stdout)
            assert pending["phase"] == "running" and pending["awaiting_credentials"], pending
            resumed = json.loads(run_cmd(
                [harbor_bin, "backup", "now", "--operation-id", operation, "--json"], env_1, main_project, timeout=120
            ).stdout)
            assert resumed["manifest"]["backup_operation_id"] == operation and resumed["snapshot_id"] != interrupted, resumed
            stop_workspace_service(source_workspace_service)
            print(f"PASS S3: interrupted upload ({interrupted[:8]}) stayed unpublished, and the same operation resumed", flush=True)

        # =====================================================================
        # GATE 6: Simulated 18h container destruction and cross-host restore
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
        env_foreign.update(s3_env)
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
        env_2.update(s3_env)
        # S3 published a newer checkpoint in the replay test. Restore the
        # checkpoint that had been visible at the time of interruption.
        restore_selection = ["--snapshot", snap_final_clean] if args.s3_endpoint else []

        dry_xhost = json.loads(
            run_cmd(
                [
                    harbor_bin,
                    "restore",
                    *restore_selection,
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

        restore_args = [harbor_bin, "restore", *restore_selection, "--repo", cloud_repo,
                        "--rclone-config", str(cloud_rclone_conf), "--password-file", str(cloud_pw_file),
                        "--save-password", "--yes", "--json"]
        restore_operation = "fedcba9876543210fedcba9876543210"
        if args.s3_endpoint:
            restore_args.extend(["--operation-id", restore_operation])
            crash_marker = root / "restore-worker-interrupted"
            restore_shim = root / "restic-interrupt-restore"
            write_private_file(restore_shim, (
                "#!/bin/sh\n"
                "case ${AH_MANAGED_STARTED_AT:-} in\n"
                "  fresh-restore:*)\n"
                f"    if [ \"$3\" = restore ] && (set -C; : > {shlex.quote(str(crash_marker))}) 2>/dev/null; then\n"
                f"      {shlex.quote(str(restic_bin))} \"$@\" || exit $?\n"
                "      kill -KILL \"$PPID\"\n"
                "      exit 0\n"
                "    fi ;;\n"
                "esac\n"
                f"exec {shlex.quote(str(restic_bin))} \"$@\"\n"
            ), mode=0o700)
            restore_env = dict(env_2, AGENT_HARBOR_RESTIC_BIN=str(restore_shim))
        else:
            restore_env = env_2
        xhost_res = json.loads(run_cmd(restore_args, restore_env, root, timeout=120).stdout)
        assert xhost_res["mode"] == "cross_host_restore", xhost_res
        assert xhost_res["snapshot_id"] == snap_final_clean, xhost_res
        target_ws_id = xhost_res["target_workspace_id"]
        assert target_ws_id and target_ws_id != source_ws_id, xhost_res
        assert xhost_res["write_authorized"] is False, xhost_res
        assert xhost_res["restored_sessions"] == 3, xhost_res
        assert (bridge_2 / "session-set").is_file()
        assert (bridge_2 / "runtime/workspace.sqlite").is_file()
        assert not (bridge_2 / "sessions.json").exists()

        b2_cfg = json.loads((bridge_2 / "backup/backup.json").read_text(encoding="utf-8"))
        assert b2_cfg["write_authorized"] is False and b2_cfg["schedule_minutes"] == 0, b2_cfg

        # Single-writer guard: accidental `ah backup now` MUST fail until `--allow-new-writer` is passed.
        if args.s3_endpoint:
            stop_bootstrapped_workspace_service(harbor_bin, bridge_2)
            target_workspace_service = start_workspace_service(harbor_bin, env_2, main_project, bridge_2)
            # The replacement service starts with invalid credentials, and the
            # replay caller cannot start restic. The recorded result is enough.
            replay_env = dict(env_2, AGENT_HARBOR_RESTIC_BIN=str(root / "absent-restic"))
            status = json.loads(run_cmd([harbor_bin, "workspace", "restore-status", restore_operation], replay_env, root).stdout)
            assert status["phase"] == "committed" and status["result"] == xhost_res, status
            assert status["target_workspace_id"] == target_ws_id and status["attempt"] == 2 and crash_marker.exists(), status
            assert json.loads(run_cmd(restore_args, replay_env, root).stdout) == xhost_res
            conflict = run_cmd([*restore_args, "--harbor-only"], replay_env, root, check=False)
            assert conflict.returncode != 0 and "already belongs to a different request" in conflict.stderr, conflict
            print("PASS S3: CLI restore receipt recovered after restarting the workspace service", flush=True)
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

        # Exact conversation metadata & `ah show` health == "ready" at canonical project path,
        # plus real isolated resume verification against loopback mock servers when --codex / --claude are passed.
        show_codex = json.loads(run_cmd([harbor_bin, "show", codex_sess_id, "--json"], env_2, main_project).stdout)
        assert show_codex["health"] == "ready", show_codex
        assert show_codex["conversation"]["reference"]["value"] == codex_uuid, show_codex
        assert show_codex["working_directory"] == str(main_project), show_codex
        restored_codex_home = bridge_2 / "profiles" / profile_id / "codex"
        restored_codex_sqlite = bridge_2 / "profiles" / profile_id / "sqlite"
        assert list((restored_codex_home / "sessions").rglob(f"*{codex_uuid}.jsonl")), (
            f"restored Codex rollout for {codex_uuid} missing under {restored_codex_home / 'sessions'}"
        )
        if codex_bin is not None:
            assert codex_mock is not None
            run_cmd([codex_bin, "--version"], isolated_client_env(env_2), main_project, timeout=15)
            obs_before = len(codex_mock.observed)
            codex_env_2 = isolated_client_env(
                env_2,
                CODEX_HOME=str(restored_codex_home),
                CODEX_SQLITE_HOME=str(restored_codex_sqlite),
            )
            run_cmd(
                [codex_bin, "exec", "resume", "--skip-git-repo-check", "--json", codex_uuid, CODEX_TURN2],
                codex_env_2,
                main_project,
                timeout=90,
            )
            codex_resumed_reqs = codex_mock.observed[obs_before:]
            assert any(CODEX_TURN1 in req and CODEX_TURN2 in req for req in codex_resumed_reqs), (
                f"real Codex resume did not send prior Turn 1 history alongside Turn 2: {codex_resumed_reqs}"
            )
            print(f"PASS Gate 6b (real Codex): resumed UUID {codex_uuid} carried Turn 1 + Turn 2 to loopback mock", flush=True)

        show_claude = json.loads(run_cmd([harbor_bin, "show", claude_sess_id, "--json"], env_2, main_project).stdout)
        assert show_claude["health"] == "ready", show_claude
        assert show_claude["conversation"]["reference"]["value"] == claude_uuid, show_claude
        assert show_claude["working_directory"] == str(main_project), show_claude
        restored_claude_home = bridge_2 / "profiles" / profile_id / "claude"
        restored_claude_runtime = bridge_2 / "profiles" / profile_id / "claude-runtime"
        assert show_claude["claude_environment"]["config_dir"] == str(restored_claude_home), show_claude
        assert show_claude["claude_environment"]["config_identity"], show_claude
        assert show_claude["claude_environment"]["project_identity"], show_claude
        assert list((restored_claude_home / "projects").glob(f"*/{claude_uuid}.jsonl")), (
            f"restored Claude transcript for {claude_uuid} missing under {restored_claude_home / 'projects'}"
        )
        if claude_bin is not None:
            assert claude_mock is not None
            run_cmd([claude_bin, "--version"], isolated_client_env(env_2), main_project, timeout=15)
            obs_before = len(claude_mock.observed)
            claude_env_2 = isolated_client_env(
                env_2,
                CLAUDE_CONFIG_DIR=str(restored_claude_home),
                TMPDIR=str(restored_claude_runtime),
                XDG_RUNTIME_DIR=str(restored_claude_runtime),
                ANTHROPIC_API_KEY=claude_mock.key,
                ANTHROPIC_BASE_URL=claude_mock.url,
            )
            claude_t2 = run_cmd(
                [claude_bin, "-p", "--output-format", "json", "--resume", claude_uuid, CLAUDE_TURN2],
                claude_env_2,
                main_project,
                timeout=90,
            )
            try:
                t2_json = json.loads(claude_t2.stdout.strip().splitlines()[-1])
                if isinstance(t2_json, dict) and t2_json.get("session_id"):
                    assert t2_json["session_id"] == claude_uuid, (
                        f"resumed Claude session_id drifted: expected {claude_uuid}, got {t2_json}"
                    )
            except AssertionError:
                raise
            except Exception:
                pass
            claude_resumed_reqs = claude_mock.observed[obs_before:]
            assert any(CLAUDE_TURN1 in req and CLAUDE_TURN2 in req for req in claude_resumed_reqs), (
                f"real Claude resume did not send prior Turn 1 history alongside Turn 2: {claude_resumed_reqs}"
            )
            print(f"PASS Gate 6b (real Claude): resumed UUID {claude_uuid} carried Turn 1 + Turn 2 to loopback mock", flush=True)

        # Verify profiles list passes directory identity verification on bridge_2 (including AGY existing-environment Profile).
        b2_profiles = json.loads(run_cmd([harbor_bin, "profiles", "list"], env_2, main_project).stdout)
        b2_prof = next(p for p in b2_profiles if p["id"] == profile_id)
        assert b2_prof["workspace_id"] == target_ws_id, b2_prof
        assert all(str(c["home"]).startswith(str(bridge_2 / "profiles" / profile_id)) for c in b2_prof["clients"]), b2_prof
        assert any(p["id"] == agy_profile_id and p["workspace_id"] == target_ws_id for p in b2_profiles), b2_profiles

        # Explicitly claim write ownership via `--allow-new-writer`.
        if args.s3_endpoint:
            claimed = first_durable_backup(harbor_bin, env_2, main_project)
        else:
            claimed = json.loads(
                run_cmd([harbor_bin, "backup", "now", "--allow-new-writer", "--json"], env_2, main_project, timeout=120).stdout
            )
        assert len(claimed["snapshot_id"]) == 64
        b2_cfg_after = json.loads((bridge_2 / "backup/backup.json").read_text(encoding="utf-8"))
        assert b2_cfg_after["write_authorized"] is True and b2_cfg_after["writer_workspace_id"] == target_ws_id
        if args.s3_endpoint:
            destination_repo = b2_cfg_after["repository"]
            assert destination_repo == xhost_res["backup_repository"] and destination_repo != cloud_repo, b2_cfg_after
            assert claimed["manifest"]["logical_workspace_id"] == source_ws_id, claimed
            assert claimed["manifest"]["parent_checkpoint"] == {"instance_id": source_ws_id, "snapshot_id": snap_final_clean}, claimed
            history = json.loads(run_cmd([harbor_bin, "backup", "snapshots", "--workspace-history", "--json"], env_2, main_project).stdout)
            by_id = {s["id"]: s["repository"] for s in history}
            assert interrupted not in by_id and by_id[snap_final_clean] == cloud_repo, history
            assert by_id[claimed["snapshot_id"]] == destination_repo, history
        print("PASS Gate 6b: Cross-host restore, first backup, Magpie rebind, previews & show health verified", flush=True)

        # 6c. Prepared remote workspace (`remote-context.json`) WorkspaceID alignment + mapped Claude project manual_steps warning.
        bridge_3 = root / "bridge3"
        ws3_bin_dir = ssd_bin_dir if (codex_bin is None and claude_bin is None) else bin_dir
        env_3 = make_workspace_env(root, "ws3", ws3_bin_dir, ws3_bin_dir / "herdr", restic_bin, rclone_bin, sqlite3_bin, bridge_3)
        env_3.update(s3_env)
        remote_prep = json.loads(
            run_cmd([ws3_bin_dir / "agent-harbor", "remote", "prepare", "--state", str(bridge_3), "--native"], env_3, root, timeout=30).stdout
        )
        remote_ws_id = remote_prep["id"]
        assert remote_ws_id and len(remote_ws_id) == 32, remote_prep
        assert (bridge_3 / "remote-context.json").is_file(), "remote prepare did not write remote-context.json"
        mapped_project = root / "project-alpha-relocated"
        mapped_harbor = ws3_bin_dir / "agent-harbor"
        mapped_args = [mapped_harbor, "restore", "--snapshot", snap_final_clean, "--repo", cloud_repo,
                       "--rclone-config", str(cloud_rclone_conf), "--password-file", str(cloud_pw_file),
                       "--map-dir", f"{main_project}={mapped_project}", "--yes", "--json"]
        if args.s3_endpoint:
            mapped_workspace = (mapped_harbor, bridge_3)
            mapped_operation = "0123456789abcdef0123456789abcdef"
            mapped_args.extend(["--operation-id", mapped_operation, "--save-password"])
            mapped_res = restore_after_service_loss(mapped_args, mapped_harbor, bridge_3, env_3, root, restic_bin, mapped_operation)
            mapped_status = json.loads(run_cmd([mapped_harbor, "workspace", "restore-status", mapped_operation], env_3, root).stdout)
            assert mapped_status["phase"] == "committed" and mapped_status["attempt"] == 2, mapped_status
            assert mapped_status["target_workspace_id"] == remote_ws_id and mapped_status["result"] == mapped_res, mapped_status
            print("PASS S3: CLI resupplied credentials after losing both the service and the restore worker", flush=True)
        else:
            mapped_res = json.loads(run_cmd(mapped_args, env_3, root, timeout=120).stdout)
        assert mapped_res["mode"] == "cross_host_restore", mapped_res
        assert mapped_res["target_workspace_id"] == remote_ws_id, (
            f"expected target_workspace_id to align with remote-context.json ({remote_ws_id}), got {mapped_res}"
        )
        assert mapped_res["write_authorized"] is False, mapped_res
        assert (mapped_project / "src/main.txt").read_text(encoding="utf-8") == "ORIGINAL_MAIN_V1\n"
        manual_steps = mapped_res.get("manual_steps") or []
        assert not any(claude_sess_id in step and str(mapped_project) in step for step in manual_steps), manual_steps
        mapped_claude = json.loads(run_cmd([mapped_harbor, "show", claude_sess_id, "--json"], env_3, mapped_project).stdout)
        assert mapped_claude["claude_transcript_project"] == {
            "conversation_id": claude_uuid, "directory": str(mapped_project), "previous": [str(main_project)],
        }, mapped_claude["claude_transcript_project"]
        if claude_bin is not None:
            obs_before = len(claude_mock.observed)
            moved_environment = isolated_client_env(
                env_3, CLAUDE_CONFIG_DIR=str(bridge_3 / "profiles" / profile_id / "claude"),
                ANTHROPIC_API_KEY=claude_mock.key, ANTHROPIC_BASE_URL=claude_mock.url,
            )
            moved_turn = run_cmd([claude_bin, "-p", "--output-format", "json", "--resume", claude_uuid, CLAUDE_TURN2],
                                 moved_environment, mapped_project)
            moved_result = json.loads(moved_turn.stdout.strip().splitlines()[-1])
            assert moved_result["session_id"] == claude_uuid and not moved_result.get("is_error"), moved_result.get("is_error")
            assert any(CLAUDE_TURN1 in req and CLAUDE_TURN2 in req for req in claude_mock.observed[obs_before:])
            print("PASS mapped Claude project: original UUID and history reached the loopback provider", flush=True)
        b3_profiles = json.loads(run_cmd([ws3_bin_dir / "agent-harbor", "profiles", "list"], env_3, mapped_project).stdout)
        b3_prof = next(p for p in b3_profiles if p["id"] == profile_id)
        assert b3_prof["workspace_id"] == remote_ws_id, b3_prof
        if args.s3_endpoint:
            project_id = final_clean["manifest"]["project_bindings"][str(main_project)]
            moved_backup = first_durable_backup(mapped_harbor, env_3, mapped_project)
            assert moved_backup["manifest"]["project_bindings"][str(mapped_project)] == project_id, moved_backup
            moved_payload = next(p for p in moved_backup["manifest"]["projects"] if p["original_path"] == str(mapped_project))
            assert moved_payload["id"] == project_id, moved_payload
            print("PASS S3: first backup after relocating the project preserved its project ID", flush=True)
            verify_workspace_schedule(mapped_harbor, env_3, mapped_project, bridge_3)
            verify_workspace_update_barrier(mapped_harbor, env_3, mapped_project, bridge_3, root, sqlite3_bin)
        run_cmd([ws3_bin_dir / "agent-harbor", "stop"], env_3, root, check=False, timeout=15)
        print(f"PASS Gate 6c: remote-context WorkspaceID alignment ({remote_ws_id[:8]}) & mapped Claude manual_steps verified", flush=True)

        print("PASS backup_e2e_linux all 6 acceptance gates complete", flush=True)
    finally:
        stop_workspace_service(source_workspace_service)
        stop_workspace_service(target_workspace_service)
        if mapped_workspace is not None:
            stop_bootstrapped_workspace_service(*mapped_workspace)
        if bridge_2 is not None and args.s3_endpoint:
            stop_bootstrapped_workspace_service(harbor_bin, bridge_2)
        # Clean up strictly fixture-owned Herdr workspace, PTY process, loopback servers, and temp dir.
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
        if codex_mock is not None:
            codex_mock.stop()
        if claude_mock is not None:
            claude_mock.stop()
        if webdav is not None:
            webdav.stop()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
