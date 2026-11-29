#!/usr/bin/env python3
"""Exercise isolated Claude Profiles with Claude Code 2.1.332 and Herdr 0.9.5."""
import argparse
from contextlib import contextmanager
from dataclasses import dataclass
import http.server
import json
import os
from pathlib import Path
import stat
import subprocess
import tempfile
import threading

from claude_smoke import ClaudeWorkspace
from second_client_real import TRUST, send, wait_identity

AMBIENT = {"ANTHROPIC_API_KEY": "AMBIENT_SHOULD_BE_STRIPPED",
           "ANTHROPIC_BASE_URL": "http://127.0.0.1:9"}
MESSAGES_PATH = "/v1/messages"

# Apply before starting tmux so its Herdr server and Claude children are
# sandboxed too. An isolated HOME alone does not isolate the macOS Keychain.
MAC_SANDBOX = """(version 1)
(allow default)
(deny mach-lookup (global-name-regex #"(securityd|secd|[Kk]eychain|[Ss]ecurity[Ss]erver)"))
(deny file-read* file-write* (regex #"/Library/Keychains(/|$)" #"/var/db/SystemKey(/|$)"))
(deny network-outbound (remote ip))
(allow network-outbound (remote ip "localhost:*"))
"""


class ProfileWorkspace(ClaudeWorkspace):
    def run(self, *args, check=True, **kwargs):
        command = ("/usr/bin/sandbox-exec", "-p", MAC_SANDBOX, *args)
        result = super().run(*command, check=False, stdin=subprocess.DEVNULL, **kwargs)
        if check and result.returncode:
            label = " ".join(map(str, args[:3]))
            raise RuntimeError(f"{label}: {result.stdout}{result.stderr}")
        return result

    def ah(self, *args, check=True):
        return self.run(self.binary, *args, check=check)

    def focus(self, opened):
        self.run(self.wrapper, "tab", "focus", opened["tab_id"])
        current = json.loads(self.run(self.wrapper, "pane", "current").stdout)
        assert current["result"]["pane"]["pane_id"] == opened["pane_id"]

    def ready(self, opened):
        self.focus(opened)

        def interactive():
            screen = self.screen()
            assert not any(marker in screen for marker in TRUST), "fixture project trust was not loaded"
            assert "Not logged in" not in screen, "Claude rejected the fixture authentication"
            if "Do you want to use this API key?" in screen:
                self.key("Up", "Enter")
                return False
            return "Claude Code v" in screen and any(
                line.rsplit("│", 1)[-1].strip().startswith("❯") for line in screen.splitlines()
            )

        self.wait(interactive, "Claude interactive input", timeout=75)

    def assert_selected(self, profile_id):
        registry = json.loads((self.state / "profiles.json").read_text())
        assert registry["selected_id"] == profile_id

    def stop(self):
        socket_path, _ = self.recorded_socket
        super().stop()
        assert socket_path is None or not socket_path.exists(), "fixture Herdr socket remained after stop"


class Messages(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        endpoint = self.path.split("?", 1)[0]
        if endpoint not in (MESSAGES_PATH, MESSAGES_PATH + "/count_tokens"):
            self.send_error(404)
            return
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        authenticated = self.headers.get("x-api-key") == self.server.key
        self.server.requests.append((endpoint, authenticated, body.get("messages", [])))
        if not authenticated:
            self.send_error(401, "Wrong fixture API key")
            return
        if endpoint.endswith("/count_tokens"):
            self.respond({"input_tokens": 10})
            return
        reply = self.server.reply
        message = {
            "id": "msg_harbor_profile_fixture", "type": "message", "role": "assistant",
            "model": body.get("model", "claude-sonnet-4-6"),
            "content": [{"type": "text", "text": reply}], "stop_reason": "end_turn",
            "stop_sequence": None, "usage": {"input_tokens": 10, "output_tokens": 4},
        }
        if not body.get("stream"):
            self.respond(message)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        events = [
            ("message_start", {"message": dict(message, content=[], stop_reason=None)}),
            ("content_block_start", {"index": 0, "content_block": {"type": "text", "text": ""}}),
            ("content_block_delta", {"index": 0, "delta": {"type": "text_delta", "text": reply}}),
            ("content_block_stop", {"index": 0}),
            ("message_delta", {"delta": {"stop_reason": "end_turn", "stop_sequence": None},
                               "usage": {"output_tokens": 4}}),
            ("message_stop", {}),
        ]
        try:
            for kind, fields in events:
                data = json.dumps(dict(fields, type=kind))
                self.wfile.write(f"event: {kind}\ndata: {data}\n\n".encode())
        except (BrokenPipeError, ConnectionResetError):
            pass

    def respond(self, payload):
        body = json.dumps(payload).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


@contextmanager
def loopback_messages(label):
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Messages) as server:
        server.key = f"SYNTHETIC_KEY_{label}"
        server.reply = f"REPLY_FROM_PROFILE_{label}"
        server.requests = []
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            yield server
        finally:
            server.shutdown()
            worker.join()


@dataclass
class Profile:
    id: str
    environment_id: str
    config: Path
    server: http.server.ThreadingHTTPServer


def seed_profile(w, label, server):
    name = f"Claude-{label}"
    profile = json.loads(w.ah("profiles", "new", name).stdout)
    assert profile["name"] == name and profile["kind"] == "isolated"
    binding, = [client for client in profile["clients"] if client["client"] == "claude"]
    base = w.state / "profiles" / profile["id"]
    config, runtime = base / "claude", base / "claude-runtime"
    assert Path(binding["home"]) == config and Path(binding["runtime"]) == runtime
    for directory in (config, runtime):
        assert directory.resolve(strict=True) == directory
        assert stat.S_IMODE(directory.stat().st_mode) == 0o700
        assert not any(directory.iterdir()), f"{name} imported data into {directory.name}"

    settings = {"env": {"ANTHROPIC_API_KEY": server.key,
                        "ANTHROPIC_BASE_URL": f"http://127.0.0.1:{server.server_port}"}}
    onboarding = {"hasCompletedOnboarding": True, "theme": "dark",
                  "projects": {str(w.project): {"hasTrustDialogAccepted": True}}}
    for filename, data in (("settings.json", settings), (".claude.json", onboarding)):
        path = config / filename
        path.touch(mode=0o600, exist_ok=False)
        path.write_text(json.dumps(data))

    # Scope this direct native probe like a Profile launch. The managed
    # launch below independently checks Harbor's actual environment and route.
    unsets = [arg for key in AMBIENT for arg in ("-u", key)]
    result = w.run("/usr/bin/env", *unsets, f"CLAUDE_CONFIG_DIR={config}",
                   f"TMPDIR={runtime}", f"XDG_RUNTIME_DIR={runtime}",
                   w.claude, "auth", "status", "--json")
    status = json.loads(result.stdout)
    assert status["configDirectory"] == str(config), name
    assert status["projectsDirectory"] == str(config / "projects"), name
    assert status["loggedIn"] is True and status["authMethod"] == "api_key", name
    assert AMBIENT["ANTHROPIC_API_KEY"] not in result.stdout, name
    return Profile(profile["id"], binding["id"], config, server)


def open_session(w, profile):
    opened = json.loads(w.ah("new", "--pane", "--json", "--client", "claude",
                             "--profile", profile.id, "--dir", w.project).stdout)
    hook = profile.config / "hooks/herdr-agent-state.sh"
    assert hook.is_file() and os.access(hook, os.X_OK), f"Missing automatic hook under {profile.config}"
    assert not w.record(opened["session_id"]).get("recovery_setup_skipped")
    w.ready(opened)
    return opened


def assert_binding(record, profile):
    binding = record["profile"]
    assert binding["client"] == "claude" and binding["profile_id"] == profile.id
    assert binding["environment_id"] == profile.environment_id
    environment = record["claude_environment"]
    assert environment["config_dir"] == str(profile.config)
    assert environment["auth_method"] == "api_key"
    assert set(AMBIENT).isdisjoint(environment.get("connection_env", [])), "Harbor inherited ambient Anthropic settings"


def has_messages(messages, expected):
    remaining = iter(messages)
    return all(any(message.get("role") == role and text in json.dumps(message.get("content"))
                   for message in remaining) for role, text in expected)


def transcript_messages(transcript):
    if not transcript.exists():
        return []
    try:
        return [record["message"] for line in transcript.read_text().splitlines()
                if "message" in (record := json.loads(line))]
    except json.JSONDecodeError:
        return []  # A polling read can overlap Claude's latest append.


def exercise_turn(w, opened, profile, prompt, history=()):
    w.focus(opened)
    offset = len(profile.server.requests)
    send(w, prompt)
    expected = (*history, ("user", prompt))
    w.wait(lambda: any(endpoint == MESSAGES_PATH and valid and has_messages(messages, expected)
                       for endpoint, valid, messages in profile.server.requests[offset:]),
           f"Profile {profile.id} request with {prompt} and its context")
    w.wait_text(profile.server.reply)


def assert_route(server, *foreign_lines):
    requests = tuple(server.requests)
    assert requests and all(valid for _, valid, _ in requests), "Messages endpoint received a wrong API key"
    assert not any(text in json.dumps(messages) for _, _, messages in requests for text in foreign_lines), (
        f"{server.reply} endpoint received another Profile's context"
    )


def saved_transcript(w, profile, uuid):
    transcript, = (profile.config / "projects").glob(f"*/{uuid}.jsonl")
    assert set(w.root.rglob(f"{uuid}.jsonl")) == {transcript}
    return transcript


def exit_session(w, opened):
    w.focus(opened)
    send(w, "/exit")
    w.wait(lambda: (record := w.record(opened["session_id"])).get("last_exit_at")
           and not record.get("process_group"), "normal Claude exit")


def snapshot(root):
    entries = {}
    for path in (root, *root.rglob("*")):
        info = path.lstat()
        assert stat.S_ISDIR(info.st_mode) or stat.S_ISREG(info.st_mode), f"unexpected fixture entry {path}"
        entries[path.relative_to(root)] = (info.st_mode, info.st_ino, info.st_mtime_ns, info.st_ctime_ns,
                                          path.read_bytes() if stat.S_ISREG(info.st_mode) else None)
    return entries


def blocked(w, saved, marker, *command):
    panes = {pane["pane_id"] for pane in w.panes()}
    result = w.ah(*command, check=False)
    assert result.returncode and marker in result.stderr, result.stdout + result.stderr
    assert {pane["pane_id"] for pane in w.panes()} == panes
    current = w.record(saved["id"])
    for field in ("profile", "run_token", "last_started_at"):
        assert current[field] == saved[field], f"Blocked command changed {field}"
    assert current["conversation"]["reference"] == saved["conversation"]["reference"]
    assert not current.get("process_group")


def recover(w, saved, profile, transcript, first, second):
    session_id = saved["id"]
    uuid = saved["conversation"]["reference"]["value"]
    opened = json.loads(w.ah("resume", "--pane", "--yes", "--json", session_id).stdout)
    assert opened["session_id"] == session_id
    w.ready(opened)
    resumed = wait_identity(w, session_id, uuid)
    assert resumed["run_token"] != saved["run_token"]
    assert_binding(resumed, profile)
    history = (("user", first), ("assistant", profile.server.reply))
    exercise_turn(w, opened, profile, second, history)
    expected = (*history, ("user", second), ("assistant", profile.server.reply))
    w.wait(lambda: has_messages(transcript_messages(transcript), expected), f"{second} in resumed transcript")
    assert saved_transcript(w, profile, uuid) == transcript


def exercise(args, root, server_a, server_b):
    w = ProfileWorkspace(root, args)
    w.env.update(AMBIENT)
    assert w.run(w.claude, "--version").stdout.strip() == "2.1.332 (Claude Code)"
    try:
        w.start()
        print("PASS Claude-only workspace with Claude Code 2.1.332 and Herdr 0.9.5", flush=True)
        a, b = seed_profile(w, "A", server_a), seed_profile(w, "B", server_b)
        assert a.config != b.config and a.environment_id != b.environment_id and a.id != b.id
        assert server_a.server_port != server_b.server_port
        print("PASS two empty 0700 Profiles with distinct native auth and projects directories", flush=True)

        opened_a = open_session(w, a)
        assert not (b.config / "hooks/herdr-agent-state.sh").exists()
        opened_b = open_session(w, b)
        assert opened_a["pane_id"] != opened_b["pane_id"]
        saved_a = wait_identity(w, opened_a["session_id"])
        saved_b = wait_identity(w, opened_b["session_id"])
        for saved, profile in ((saved_a, a), (saved_b, b)):
            assert saved["process_group"] and saved["working_directory"] == str(w.project)
            assert_binding(saved, profile)
        assert saved_a["process_group"] != saved_b["process_group"]
        assert not (w.config / "hooks/herdr-agent-state.sh").exists()
        print("PASS automatic scoped hooks and concurrent runs without ambient Anthropic settings", flush=True)

        exercise_turn(w, opened_a, a, "TURN1_ALPHA")
        exercise_turn(w, opened_b, b, "TURN1_BRAVO")
        assert_route(server_a, "TURN1_BRAVO", server_b.reply)
        assert_route(server_b, "TURN1_ALPHA", server_a.reply)
        uuid_a = saved_a["conversation"]["reference"]["value"]
        uuid_b = saved_b["conversation"]["reference"]["value"]
        assert uuid_a != uuid_b

        w.ah("profiles", "select", b.id)
        exit_session(w, opened_a)
        exit_session(w, opened_b)
        transcript_a = saved_transcript(w, a, uuid_a)
        transcript_b = saved_transcript(w, b, uuid_b)
        assert has_messages(transcript_messages(transcript_a), (("user", "TURN1_ALPHA"), ("assistant", server_a.reply)))
        assert has_messages(transcript_messages(transcript_b), (("user", "TURN1_BRAVO"), ("assistant", server_b.reply)))
        print("PASS TURN1_ALPHA and TURN1_BRAVO use separate keys, endpoints and UUID transcripts", flush=True)

        w.stop()
        w.start()
        w.assert_selected(b.id)
        before_b = snapshot(b.config)
        requests_before = (len(server_a.requests), len(server_b.requests))
        resume_a = ("resume", "--pane", "--yes", "--json", saved_a["id"])
        blocked(w, saved_a, "profile or client environment identity changed",
                "profiles", "review", saved_a["id"], b.id, "--confirm")
        hidden = transcript_a.with_suffix(".saved")
        transcript_a.rename(hidden)
        try:
            blocked(w, saved_a, "is missing in the recorded configuration directory", *resume_a)
        finally:
            hidden.rename(transcript_a)
        a.config.chmod(0o755)
        try:
            blocked(w, saved_a, "Claude configuration directory: profile home", *resume_a)
        finally:
            a.config.chmod(0o700)
        assert (len(server_a.requests), len(server_b.requests)) == requests_before
        print("PASS wrong Profile claim, missing transcript and mode 0755 block recovery", flush=True)

        recover(w, saved_a, a, transcript_a, "TURN1_ALPHA", "TURN2_ALPHA")
        w.assert_selected(b.id)
        assert snapshot(b.config) == before_b, "Profile B configuration or history changed during A recovery"
        assert len(server_b.requests) == requests_before[1], "Profile B endpoint was contacted during A recovery"
        print("PASS A resumes its UUID and sends TURN1_ALPHA + TURN2_ALPHA after restart and 0700 restore with B untouched",
              flush=True)

        w.ah("profiles", "select", a.id)
        recover(w, saved_b, b, transcript_b, "TURN1_BRAVO", "TURN2_BRAVO")
        w.assert_selected(a.id)
        assert_route(server_a, "TURN1_BRAVO", "TURN2_BRAVO", server_b.reply)
        assert_route(server_b, "TURN1_ALPHA", "TURN2_ALPHA", server_a.reply)
        print("PASS B resumes its UUID and sends TURN1_BRAVO + TURN2_BRAVO with A selected and both routes isolated",
              flush=True)
    finally:
        w.stop()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("binary", "herdr", "claude", "work-root"):
        parser.add_argument("--" + name, required=True, type=Path)
    args = parser.parse_args()
    if os.uname().sysname != "Darwin":
        parser.error("this gate requires the macOS sandbox; see the separate Linux acceptance criteria")
    work_root = args.work_root.resolve(strict=True)
    if not work_root.is_relative_to(Path("/private/tmp")):
        parser.error("--work-root must resolve under /private/tmp")
    with tempfile.TemporaryDirectory(prefix="p", dir=work_root) as scratch, \
            loopback_messages("A") as server_a, loopback_messages("B") as server_b:
        exercise(args, Path(scratch).resolve(), server_a, server_b)
    print("PASS Claude Stage 2 dual-Profile real-client acceptance", flush=True)


if __name__ == "__main__":
    main()
