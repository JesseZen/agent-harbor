#!/usr/bin/env python3
"""Exercise native Claude Code, isolated Magpie and session-scoped model selection."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack, contextmanager
from dataclasses import dataclass, field
import http.server
import json
import os
from pathlib import Path
import shutil
import socket
import stat
import subprocess
import tempfile
import threading
import time
from urllib.error import URLError
from urllib.request import ProxyHandler, build_opener

from claude_profiles_real import MAC_SANDBOX, Messages, ProfileWorkspace, has_messages
from claude_smoke import ClaudeWorkspace, find_owned_herdr_socket, verify_native_executable
from second_client_real import send, wait_identity

MESSAGES = "/v1/messages"
COUNT_TOKENS = MESSAGES + "/count_tokens"
CANARY = "CANARY_SUBSCRIPTION_DO_NOT_READ_OR_LEAK"
HEADER_CANARY = "CANARY_HEADER_DO_NOT_LEAK"
NATIVE_MODEL = "claude-native-override-canary"
NATIVE_KEY = "NATIVE_KEY"
SONNET = "claude-sonnet-4-6"
OPUS = "claude-opus-4-6"
HAIKU = "claude-haiku-4-5"
FIXTURE_TEXT = "HARBOR_READ_RESULT_79C9"
TOOL_ID = "toolu_stage3_fixture_read"
GROUP = "stage3-group"
MAGPIE_VERSION = "0.1.4786-harbor-dev"
DARWIN = os.uname().sysname == "Darwin"


def pass_check(message):
    print(f"PASS {message}", flush=True)


def sandboxed(*command):
    if not DARWIN:
        return command
    home = Path.home()
    protected = " ".join(f"(subpath {json.dumps(str(home / path))})" for path in
                         (".claude", ".codex", "Library/Keychains"))
    policy = MAC_SANDBOX + f"(deny file-read* file-write* {protected})"
    return ("/usr/bin/sandbox-exec", "-p", policy, *command)


class Workspace(ProfileWorkspace):
    def run(self, *args, check=True, **kwargs):
        result = ClaudeWorkspace.run(self, *sandboxed(*args), check=False,
                                     stdin=subprocess.DEVNULL, **kwargs)
        if check and result.returncode:
            raise RuntimeError(f"{' '.join(map(str, args[:3]))}: {result.stdout}{result.stderr}")
        return result

    def stop(self):
        # A startup failure can occur before the normal readiness probe records
        # the socket. Discover it only inside this run's private directory.
        if self.recorded_socket[0] is None:
            self.recorded_socket = find_owned_herdr_socket(self.root)
        super().stop()

    def record(self, session_id):
        # ah show queries the actual workspace. Never read the discontinued
        # JSON roster or mistake live health/snapshot timestamps for saved state.
        view = json.loads(self.ah("show", "--json", session_id).stdout)
        assert view["id"] == session_id
        return {k: view[k] for k in ("id", "name", "cli", "mode", "working_directory",
                "profile", "claude_environment", "process_group", "run_token", "conversation",
                "recovery", "last_exit_at", "last_exit_code", "instance_id", "instance_snapshot",
                "magpie_url", "magpie_model", "magpie_model_override") if k in view}

    def resume_command(self, session_id, *, check=True):
        return self.ah("resume", "--pane", "--yes", "--wait", "--json", session_id, check=check)


class FirstTurns:
    """Hold each first SSE response until every session has a request in flight."""

    def __init__(self):
        self.arrived = set()
        self.lock = threading.Lock()
        self.release = threading.Event()
        self.complete = False

    def arrive(self, marker):
        with self.lock:
            self.arrived.add(marker)
            if len(self.arrived) == 4 and not self.release.is_set():
                self.complete = True
                self.release.set()
        return self.release.wait(timeout=60)


@dataclass(frozen=True)
class Request:
    path: str
    headers: dict
    raw: str
    body: dict

    @property
    def messages(self):
        return self.body.get("messages", [])

    @property
    def model(self):
        return self.body.get("model")

    @property
    def streaming(self):
        return self.path.split("?", 1)[0] == MESSAGES and self.body.get("stream") is True

    def authenticated(self, key):
        return (self.headers.get("x-api-key") == [key] and
                self.headers.get("authorization", []) in ([], [f"Bearer {key}"]))


def tool_results(messages):
    for message in messages:
        content = message.get("content")
        if message.get("role") == "user" and isinstance(content, list):
            yield from (block for block in content if block["type"] == "tool_result")


class Stage3Messages(Messages):
    def record(self, raw=""):
        request = Request(self.path, {key.lower(): self.headers.get_all(key) for key in self.headers},
                          raw, json.loads(raw) if raw else {})
        self.server.requests.append(request)
        return request

    def do_GET(self):
        self.record()
        self.send_error(404)

    def do_POST(self):
        request = self.record(self.rfile.read(int(self.headers["Content-Length"])).decode())
        if not request.authenticated(self.server.key):
            self.send_error(401, "Wrong fixture API key")
            return
        endpoint = request.path.split("?", 1)[0]
        if endpoint == COUNT_TOKENS:
            self.respond({"input_tokens": 10})
            return
        if endpoint != MESSAGES:
            self.send_error(404)
            return

        latest = next(([message] for message in reversed(request.messages)
                       if message.get("role") == "user"), [])
        current = next((marker for marker in self.server.markers
                        if has_messages(latest, (("user", marker),))), None)
        if request.streaming and current and current.startswith("TURN1_"):
            if not self.server.first_turns.arrive(current):
                self.send_error(504, "The four first turns did not overlap")
                return

        if current and has_messages(latest, (("user", "RUN_TOOL_CHECK"),)):
            if not any(tool.get("name") == "Read" for tool in request.body.get("tools", [])):
                self.send_error(400, "Claude did not offer its built-in Read tool")
                return
            block = {"type": "tool_use", "id": TOOL_ID, "name": "Read",
                     "input": {"file_path": str(self.server.fixture)}}
            start = dict(block, input={})
            delta = {"type": "input_json_delta", "partial_json": json.dumps(block["input"])}
            stop = "tool_use"
        else:
            second = current is not None and current.startswith("TURN2_")
            block = {"type": "text", "text": reply(self.server, second)}
            start = dict(block, text="")
            delta = {"type": "text_delta", "text": block["text"]}
            stop = "end_turn"

        message = {
            "id": f"msg_stage3_{self.server.label}", "type": "message", "role": "assistant",
            "model": request.model, "content": [block], "stop_reason": stop, "stop_sequence": None,
            "usage": {"input_tokens": 10, "output_tokens": 4},
        }
        if not request.streaming:
            self.respond(message)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        events = [
            ("message_start", {"message": dict(message, content=[], stop_reason=None,
                                               usage={"input_tokens": 10, "output_tokens": 0})}),
            ("content_block_start", {"index": 0, "content_block": start}),
            ("content_block_delta", {"index": 0, "delta": delta}),
            ("content_block_stop", {"index": 0}),
            ("message_delta", {"delta": {"stop_reason": stop, "stop_sequence": None},
                               "usage": {"output_tokens": 4}}),
            ("message_stop", {}),
        ]
        try:
            for kind, fields in events:
                data = json.dumps(dict(fields, type=kind))
                self.wfile.write(f"event: {kind}\ndata: {data}\n\n".encode())
        except (BrokenPipeError, ConnectionResetError):
            pass


@contextmanager
def upstream(label, key, fixture, first_turns, markers):
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Stage3Messages) as server:
        server.label, server.key, server.fixture = label, key, fixture
        server.first_turns, server.markers = first_turns, markers
        server.requests = []
        server.url = f"http://127.0.0.1:{server.server_port}"
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            yield server
        except BaseException:
            for request in list(server.requests):
                matched = [marker for marker in sorted(markers)
                           if has_messages(request.messages, (("user", marker),))]
                print(f"Upstream {label}: {request.path} model={request.model} stream={request.streaming} "
                      f"markers={matched} results={len(list(tool_results(request.messages)))}", flush=True)
            raise
        finally:
            first_turns.release.set()
            server.shutdown()
            worker.join()


def reply(server, second=False):
    return f"STAGE3_{'SECOND' if second else 'FIRST'}_REPLY_FROM_{server.label}"


class Gateway:
    def __init__(self, w, label, server, provider, models):
        self.label = label
        self.root = w.root / label
        self.root.mkdir(mode=0o700)
        self.binary = w.bin / "magpie"
        self.env = dict(w.env, MAGPIE_NO_ACCOUNTS="1", MAGPIE_ANTIGRAVITY_ISOLATION="1")
        for key, name in (("HOME", "home"), ("XDG_CONFIG_HOME", "config"),
                          ("XDG_STATE_HOME", "state"), ("XDG_DATA_HOME", "data"),
                          ("XDG_CACHE_HOME", "cache"), ("XDG_RUNTIME_DIR", "runtime"),
                          ("TMPDIR", "tmp"), ("CLAUDE_CONFIG_DIR", "claude"),
                          ("CODEX_HOME", "codex"), ("CODEX_SQLITE_HOME", "sqlite")):
            path = self.root / name
            path.mkdir(mode=0o700)
            self.env[key] = str(path)
        with socket.socket() as reserved:
            reserved.bind(("127.0.0.1", 0))
            self.address = f"127.0.0.1:{reserved.getsockname()[1]}"
        self.url = f"http://{self.address}"
        self.env["MAGPIE_ADDR"] = self.address
        self.proc = None
        self.log = self.root / "serve.log"
        self.instance = None
        self.configure("provider", "add", provider, f"anthropic={server.url}",
                       f"key={server.key}", f"models={','.join(models)}")

    def configure(self, *args):
        result = subprocess.run(sandboxed(self.binary, *args), cwd=self.root, env=self.env,
                                capture_output=True, text=True, timeout=30)
        assert result.returncode == 0, result.stdout + result.stderr

    def get(self, path):
        opener = build_opener(ProxyHandler({}))
        with opener.open(self.url + path, timeout=1) as response:
            return json.load(response)

    def start(self):
        assert self.proc is None
        with self.log.open("a") as log:
            self.proc = subprocess.Popen(sandboxed(self.binary, "serve"), cwd=self.root, env=self.env,
                                         stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT)
        deadline = time.monotonic() + 25
        while time.monotonic() < deadline and self.proc.poll() is None:
            try:
                hello = self.get("/api/hello")
            except (URLError, TimeoutError):
                time.sleep(.15)
                continue
            assert hello["name"] == "magpie" and hello["no_account_discovery"] is True
            assert hello["antigravity_isolation"] is True
            return
        raise RuntimeError(f"Magpie {self.label} failed to start\n{self.log.read_text()[-3000:]}")

    def stop(self):
        if self.proc is None:
            return
        if self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait(timeout=5)
        self.proc = None

    def bind(self, w):
        w.ah("magpie", "bind", "--address", self.url)
        registry = json.loads((w.state / "magpie.json").read_text())
        self.instance, = [item for item in registry["instances"] if item["address"] == self.url]
        assert self.instance["kind"] == "external"
        assert Path(self.instance["config_dir"]).is_relative_to(self.root)
        assert self.instance["version"] == MAGPIE_VERSION, self.instance["version"]


@dataclass
class Session:
    label: str
    upstream: http.server.ThreadingHTTPServer
    gateway: Gateway = None
    model: str = None
    opened: dict = field(init=False)
    saved: dict = field(init=False)

    @property
    def first(self):
        return f"TURN1_STAGE3_{self.label}"

    @property
    def second(self):
        return f"TURN2_STAGE3_{self.label}"

    @property
    def id(self):
        return self.opened["session_id"]

    @property
    def uuid(self):
        return self.saved["conversation"]["reference"]["value"]

    def launch(self, w, profile):
        connection = ("local",) if self.gateway is None else (
            "magpie", "--instance", self.gateway.instance["id"], "--model", self.model, "--yes")
        self.opened = json.loads(w.ah("new", "--pane", "--no-focus", "--json", "--name", self.label,
                                     "--client", "claude", "--profile", profile["id"], "--dir", w.project,
                                     "--connection", *connection).stdout)

    def check_run(self, w, profile, binding, uuid=None):
        w.ready(self.opened)
        self.saved = wait_identity(w, self.id, uuid)
        record = self.saved
        assert record["name"] == self.label and record["working_directory"] == str(w.project)
        assert record["profile"]["profile_id"] == profile["id"]
        assert record["profile"]["environment_id"] == binding["id"]
        assert record["claude_environment"]["config_dir"] == binding["home"]
        assert record["process_group"], f"{self.label} has no live process group"
        files = list((Path(binding["runtime"]) / self.id).glob("settings-*.json"))
        if self.gateway is None:
            assert record["mode"] == "local" and not record.get("instance_id")
            assert not files
        else:
            assert record["mode"] == "magpie"
            assert record["instance_id"] == record["instance_snapshot"]["id"] == self.gateway.instance["id"]
            assert record["magpie_url"] == self.gateway.url and record["magpie_model"] == self.model
            settings, = files
            assert stat.S_IMODE(settings.stat().st_mode) == 0o600
            assert stat.S_IMODE(settings.parent.stat().st_mode) == 0o700
            data = json.loads(settings.read_text())
            assert data["model"] == self.model and data["env"]["ANTHROPIC_BASE_URL"] == self.gateway.url
            assert data["env"]["ANTHROPIC_API_KEY"] == data["env"]["CLAUDE_CODE_OAUTH_TOKEN"] == ""
            assert data["env"]["ANTHROPIC_MODEL"] == self.model
            assert data["env"]["ANTHROPIC_CUSTOM_HEADERS"] == ""

    def exit(self, w, binding):
        w.focus(self.opened)
        send(w, "/exit")

        def stopped():
            record = w.record(self.id)
            return (record.get("last_exit_at") and not record.get("process_group") and
                    not list((Path(binding["runtime"]) / self.id).glob("settings-*.json")))

        w.wait(stopped, f"{self.label} /exit and removal of temporary settings")
        record = w.record(self.id)
        assert record["last_exit_code"] == 0
        assert record["conversation"]["reference"]["value"] == self.uuid

    def stop_for_direct_edit(self, w, binding):
        # This is Harbor's public, reviewed Stop action. Native /exit is a
        # separate user gesture and is still exercised by the original suite.
        receipt = json.loads(w.ah("stop-session", "--yes", "--json", self.id).stdout)
        assert receipt.get("stopped") and receipt["session_id"] == self.id
        assert receipt["conversation_id"] == self.uuid
        def retired():
            record = w.record(self.id)
            return record if record.get("last_exit_at") and not record.get("process_group") else None

        record = w.wait(retired, f"{self.label}: stop did not publish exit_at/PGID=0")
        assert record["conversation"]["reference"]["value"] == self.uuid
        w.wait(lambda: not list((Path(binding["runtime"]) / self.id).glob("settings-*.json")),
               f"{self.label}: stopped run still has temporary settings")

    def resume(self, w, profile, binding):
        saved = self.saved
        self.opened = json.loads(w.resume_command(saved["id"]).stdout)
        assert self.id == saved["id"]
        self.check_run(w, profile, binding, saved["conversation"]["reference"]["value"])
        assert self.saved["run_token"] != saved["run_token"]


def fingerprint(path):
    info = path.lstat()
    assert stat.S_ISREG(info.st_mode) and stat.S_IMODE(info.st_mode) == 0o600, path.name
    return info.st_dev, info.st_ino, info.st_mtime_ns, info.st_ctime_ns, path.read_bytes()


def native_settings_env(native):
    return {"ANTHROPIC_API_KEY": native.key, "ANTHROPIC_BASE_URL": native.url,
            "ANTHROPIC_CUSTOM_HEADERS": f"X-Native-Canary: {HEADER_CANARY}",
            "ANTHROPIC_MODEL": NATIVE_MODEL}


def seed_profile(w, native):
    name = "Profile Shared-Stage3"
    profile = json.loads(w.ah("profiles", "new", name).stdout)
    assert profile["name"] == name and profile["kind"] == "isolated"
    binding, = [item for item in profile["clients"] if item["client"] == "claude"]
    home = Path(binding["home"])
    assert home == w.state / "profiles" / profile["id"] / "claude" and not any(home.iterdir())
    for filename, data in (
        ("settings.json", {"env": native_settings_env(native)}),
        (".credentials.json", {"claudeAiOauth": {"accessToken": CANARY, "refreshToken": CANARY,
                                               "expiresAt": int(time.time() * 1000) + 3600000,
                                               "scopes": ["user:inference"], "subscriptionType": "max"}}),
        (".claude.json", {"hasCompletedOnboarding": True, "theme": "dark",
                          "projects": {str(w.project): {"hasTrustDialogAccepted": True}}}),
    ):
        path = home / filename
        path.touch(mode=0o600, exist_ok=False)
        path.write_text(json.dumps(data))
    return profile, binding


def check_catalog(w, gateway, expected):
    raw = gateway.get("/v1/models")["data"]
    raw_ids = {item["id"] for item in raw}
    assert any(GROUP in model for model in raw_ids), f"routing group absent from raw catalog: {raw_ids}"
    catalog = json.loads(w.ah("models", "--client", "claude", "--instance", gateway.instance["id"],
                              "--json").stdout)
    assert {item["id"] for item in catalog} == expected, catalog


def wait_stream(w, session, expected, *, offset=0, tool_result=False):
    def observed():
        return next((request for request in session.upstream.requests[offset:] if request.streaming
                     and has_messages(request.messages, expected)
                     and bool(list(tool_results(request.messages))) == tool_result), None)

    return w.wait(observed, f"{session.label} streamed {expected[-1][1]} with expected history", timeout=75)


def assert_routes(sessions, model_offsets):
    for endpoint in {session.upstream for session in sessions}:
        allowed = [session for session in sessions if session.upstream is endpoint]
        for index, request in enumerate(list(endpoint.requests)):
            if request.path.split("?", 1)[0] in (MESSAGES, COUNT_TOKENS):
                assert request.authenticated(endpoint.key), f"Upstream {endpoint.label} received wrong authentication"
            wire = request.raw + json.dumps(request.body) + json.dumps(request.headers) + request.path
            if endpoint.label != "Native":
                assert CANARY not in wire and NATIVE_KEY not in wire, f"Native credential reached {endpoint.label}"
                assert HEADER_CANARY not in wire, f"Native custom header reached {endpoint.label}"
                assert NATIVE_MODEL not in wire, f"Native model override reached {endpoint.label}"
            for session in sessions:
                if session not in allowed:
                    assert session.first not in wire and session.second not in wire, (
                        f"{session.label} context reached Upstream {endpoint.label}")
                if (session in allowed and session.model and index >= model_offsets[endpoint] and
                        (session.first in wire or session.second in wire)):
                    assert request.model == session.model.split("/", 1)[1], (
                        f"{session.label} used wrong upstream model {request.model}")


def check_blocked(w, session):
    panes = {pane["pane_id"] for pane in w.panes()}
    saved = w.record(session.id)
    result = w.resume_command(session.id, check=False)
    assert result.returncode and "Magpie instance offline" in result.stderr, result.stdout + result.stderr
    assert {pane["pane_id"] for pane in w.panes()} == panes, "offline resume opened a pane"
    assert w.record(session.id) == saved, "offline resume changed the saved session record"
    assert saved["conversation"]["reference"]["value"] == session.uuid


def check_recovered_turn(w, session, first_request, *, tool_result=False):
    w.focus(session.opened)
    offset = len(session.upstream.requests)
    send(w, session.second)
    request = wait_stream(w, session, (("user", session.first), ("assistant", reply(session.upstream)),
                                      ("user", session.second)), offset=offset, tool_result=tool_result)
    expected_model = session.model.split("/", 1)[1] if session.model else first_request.model
    assert request.model == expected_model, f"{session.label} resumed using {request.model}"
    if tool_result:
        assert any(FIXTURE_TEXT in json.dumps(block) for block in tool_results(request.messages))
    w.wait_text(reply(session.upstream, second=True))
    return request.model


def edit_route(w, session, sibling, new_model):
    old, other = w.record(session.id), w.record(sibling.id)
    edited = json.loads(w.ah("edit", "--model", new_model, "--json", session.id).stdout)
    assert not edited["restarted"] and edited["session_id"] == session.id and edited["model"] == new_model
    saved = w.record(session.id)
    for key in ("profile", "mode", "instance_id", "instance_snapshot", "magpie_url", "run_token"):
        assert saved[key] == old[key], f"edit changed {key}"
    assert saved["conversation"]["reference"] == old["conversation"]["reference"]
    assert saved["magpie_model_override"] is True and saved["magpie_model"] == new_model
    assert saved["claude_environment"]["magpie_model"] == new_model
    assert w.record(sibling.id) == other, "editing one session changed the sibling"
    session.model = new_model
    return saved


def exercise(args, root):
    w = Workspace(root, args)
    shutil.copy2(verify_native_executable(args.magpie, "Magpie"), w.bin / "magpie")
    fixture = w.project / "fixture-note.txt"
    fixture.write_text(FIXTURE_TEXT + "\n")
    first_turns = FirstTurns()
    first_markers = {f"TURN1_STAGE3_{label}" for label in ("Native", "A1", "A2", "B1")}
    markers = first_markers | {marker.replace("TURN1_", "TURN2_") for marker in first_markers}

    with ExitStack() as cleanup:
        # A reserved, non-listening port rejects proxy-aware background requests.
        proxy_socket = cleanup.enter_context(socket.socket())
        proxy_socket.bind(("127.0.0.1", 0))
        proxy = f"http://127.0.0.1:{proxy_socket.getsockname()[1]}"
        w.env.update(HTTP_PROXY=proxy, HTTPS_PROXY=proxy, ALL_PROXY=proxy, NO_PROXY="127.0.0.1,localhost")
        version = w.run(w.claude, "--version").stdout.strip()
        assert version == f"{args.claude_version} (Claude Code)", version
        native, a, b = (cleanup.enter_context(upstream(label, key, fixture, first_turns, markers))
                        for label, key in (("Native", NATIVE_KEY), ("A", "KEY_A"), ("B", "KEY_B")))
        gateway_a = Gateway(w, "magpie-a", a, "relaya", (SONNET, OPUS))
        gateway_b = Gateway(w, "magpie-b", b, "relayb", (HAIKU,))
        gateway_a.configure("group", "add", GROUP, f"models=relaya/{SONNET},relaya/{OPUS}",
                            "routing=rotate", "stays=off")
        for gateway in (gateway_a, gateway_b):
            cleanup.callback(gateway.stop)
            gateway.start()
        cleanup.callback(w.stop)
        w.start()
        cleanup.callback(first_turns.release.set)
        for gateway in (gateway_a, gateway_b):
            gateway.bind(w)
        assert gateway_a.instance["id"] != gateway_b.instance["id"]
        assert gateway_a.instance["config_dir"] != gateway_b.instance["config_dir"]
        pass_check(f"{version}, Herdr 0.9.5 and two isolated Magpie {MAGPIE_VERSION} gateways")

        check_catalog(w, gateway_a, {f"relaya/{SONNET}", f"relaya/{OPUS}"})
        models_b = json.loads(w.ah("models", "--client", "claude", "--instance", gateway_b.instance["id"],
                                   "--json").stdout)
        assert {item["id"] for item in models_b} == {f"relayb/{HAIKU}"}, models_b
        pass_check("Claude catalogs contain only the pinned API models and exclude the configured routing group")

        profile, binding = seed_profile(w, native)
        config = Path(binding["home"])
        credentials, settings = config / ".credentials.json", config / "settings.json"
        initial_credentials = fingerprint(credentials)
        sessions = (local, a1, a2, b1) = (Session("Native", native), Session("A1", a, gateway_a, f"relaya/{SONNET}"),
                                        Session("A2", a, gateway_a, f"relaya/{OPUS}"),
                                        Session("B1", b, gateway_b, f"relayb/{HAIKU}"))
        # Let Native install the shared SessionStart hook before taking the
        # settings baseline. Keep its pane running while the other three start.
        local.launch(w, profile)
        local.check_run(w, profile, binding)
        hook = config / "hooks/herdr-agent-state.sh"
        assert hook.is_file() and os.access(hook, os.X_OK)
        assert json.loads(settings.read_text())["env"] == native_settings_env(native)
        initial_settings = fingerprint(settings)

        def check_profile_files():
            assert fingerprint(credentials) == initial_credentials, "Profile credentials changed"
            assert fingerprint(settings) == initial_settings, "Profile settings changed after SessionStart setup"

        with ThreadPoolExecutor(max_workers=3) as launches:
            list(launches.map(lambda session: session.launch(w, profile), (a1, a2, b1)))
        for session in (a1, a2, b1):
            session.check_run(w, profile, binding)
            check_profile_files()
        for values in ([session.opened["pane_id"] for session in sessions],
                       [session.saved["process_group"] for session in sessions],
                       [session.uuid for session in sessions]):
            assert len(set(values)) == 4
        pass_check("four live panes share one Claude Profile with distinct process groups and UUIDs")

        check_tool = not args.direct_models_only
        for session in sessions:
            w.focus(session.opened)
            send(w, session.first + (" RUN_TOOL_CHECK" if check_tool and session is a1 else ""))
        first_requests = {}
        for session in (local, a2, b1, a1):
            w.focus(session.opened)
            first_requests[session.label] = wait_stream(w, session, (("user", session.first),))
            if check_tool and session is a1:
                followup = wait_stream(w, a1, (("user", a1.first),), tool_result=True)
                assert any(block.get("tool_use_id") == TOOL_ID and not block.get("is_error") and
                           FIXTURE_TEXT in json.dumps(block.get("content"))
                           for block in tool_results(followup.messages)), "Read tool result missing fixture contents"
            w.wait_text(reply(session.upstream))
        assert first_turns.complete and first_turns.arrived == first_markers, "first streams did not overlap"
        assert first_requests[local.label].headers.get("x-native-canary") == [HEADER_CANARY]
        assert first_requests[local.label].model == NATIVE_MODEL
        assert_routes(sessions, dict.fromkeys((native, a, b), 0))
        check_profile_files()
        pass_check("four overlapping first turns used their own upstream keys and models")
        if check_tool:
            pass_check("A1 streamed a built-in Read tool call and returned fixture contents to Sonnet on Magpie A")

        for session in sessions:
            (session.stop_for_direct_edit if args.direct_models_only else session.exit)(w, binding)
        assert not list(Path(binding["runtime"]).rglob("settings-*.json"))
        check_profile_files()
        w.stop()
        w.start()
        pass_check("all four Claude sessions stopped, temporary settings were deleted, and Harbor restarted")

        gateway_b.stop()
        with socket.socket() as probe:
            probe.settimeout(1)
            assert probe.connect_ex(("127.0.0.1", int(gateway_b.address.rsplit(":", 1)[1]))) != 0
        check_blocked(w, b1)
        check_profile_files()
        pass_check("offline Magpie B blocked resume with no new pane and preserved the record and UUID")

        offsets = {server: len(server.requests) for server in (native, a, b)}
        assert_routes(sessions, dict.fromkeys((native, a, b), 0))
        # A valid route on B is deliberately invalid on A; don't silently
        # select a default or change either saved row on this failure.
        before_a, before_b = w.record(a1.id), w.record(a2.id)
        bad = w.ah("edit", "--model", b1.model, "--json", a1.id, check=False)
        assert bad.returncode and "unavailable" in bad.stderr, "foreign catalog entry accepted"
        assert w.record(a1.id) == before_a and w.record(a2.id) == before_b
        saved1 = edit_route(w, a1, a2, f"relaya/{OPUS}")
        saved2 = edit_route(w, a2, a1, f"relaya/{SONNET}")
        check_profile_files()
        w.stop()
        w.start()
        assert w.record(a1.id) == saved1 and w.record(a2.id) == saved2, "workspace reopen lost edited routes"

        gateway_b.start()
        actual = {}
        for session in (b1, a1, a2, local):
            session.resume(w, profile, binding)
            actual[session.label] = check_recovered_turn(w, session, first_requests[session.label],
                                                        tool_result=check_tool and session is a1)
            check_profile_files()
        assert_routes(sessions, offsets)
        pass_check("same-Profile sessions A1/A2 resumed their own UUIDs on independently swapped Opus/Sonnet routes")
        pass_check("separate Magpie and Native controls retained their routes, UUIDs and first-turn context")

        proof = {"scenario": "public ah edit --model on stopped Claude Magpie rows, reopen, exact resume",
                 "claude": version, "magpie": MAGPIE_VERSION, "herdr": "0.9.5",
                 "stop_path": "ah stop-session --yes" if args.direct_models_only else "native /exit",
                 "same_profile": True, "four_first_streams_overlapped": first_turns.complete,
                 "profile_settings_unchanged": True, "foreign_catalog_edit_rejected_without_write": True,
                 "clients": [{"label": x.label, "session": x.id, "uuid": x.uuid, "instance": x.gateway.instance["id"] if x.gateway else None,
                              "first_upstream_model": first_requests[x.label].model, "saved_route": x.model,
                              "resumed_upstream_model": actual[x.label], "same_uuid": True, "new_run": True,
                              "first_turn_carried_on_resumed_wire": True} for x in sessions]}

        for session in (b1, a1, a2, local):
            (session.stop_for_direct_edit if args.direct_models_only else session.exit)(w, binding)
        assert not list(Path(binding["runtime"]).rglob("settings-*.json"))
        assert_routes(sessions, offsets)
        check_profile_files()
        pass_check("Magpie upstreams received no Native credential, custom header or model canary and shared Profile files stayed unchanged")
        if args.receipt:
            with args.receipt.open("x", encoding="utf-8") as handle:
                json.dump(proof, handle, ensure_ascii=False, indent=2)
                handle.write("\n")
        print("DIRECT_MODEL_RECEIPT=" + json.dumps(proof, sort_keys=True), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("binary", "herdr", "claude", "magpie", "work-root"):
        parser.add_argument("--" + name, required=True, type=Path)
    parser.add_argument("--claude-version", default="2.1.341", help="required observed official Claude binary version")
    parser.add_argument("--direct-models-only", action="store_true", help="skip the independent Read-tool exercise")
    parser.add_argument("--receipt", type=Path, help="exclusive-create a redacted JSON proof after all assertions")
    args = parser.parse_args()
    work_root = args.work_root.resolve(strict=True)
    local_tmp = Path("/private/tmp" if DARWIN else "/tmp").resolve(strict=True)
    if not work_root.is_dir() or not work_root.is_relative_to(local_tmp):
        parser.error(f"--work-root must be an existing directory under {local_tmp}")
    with tempfile.TemporaryDirectory(prefix="s3", dir=work_root) as scratch:
        exercise(args, Path(scratch).resolve())
    pass_check("Claude Stage 3 concurrent Native and multi-Magpie real-client acceptance")


if __name__ == "__main__":
    main()
