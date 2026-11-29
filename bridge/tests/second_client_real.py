#!/usr/bin/env python3
"""Verify exact Claude Code recovery against an isolated Anthropic Messages server."""
import argparse
from contextlib import contextmanager
import http.server
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import threading

from claude_smoke import ClaudeWorkspace

FIRST = "HARBOR_FIRST_NATIVE_CLAUDE"
SECOND = "HARBOR_SECOND_NATIVE_CLAUDE"
REPLY = "HARBOR_CLAUDE_REPLY"
TRUST = ("Do you trust the files in this folder?", "Yes, I trust this folder", "Quick safety check")
UUID = re.compile(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}", re.I)


class Messages(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        self.send_error(404)

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))))
        if self.path.split("?", 1)[0].endswith("/count_tokens"):
            self.respond({"input_tokens": 10})
            return
        if not self.path.split("?", 1)[0].endswith("/messages"):
            self.send_error(404)
            return
        text = json.dumps(body.get("messages", []))
        self.server.observed.append(text)
        if "HARBOR_FIXTURE_ACTIVE_WRITER" in text:
            self.server.release_writer.wait(timeout=55)
        message = {
            "id": "msg_harbor_fixture", "type": "message", "role": "assistant",
            "model": body.get("model", "claude-sonnet-4-6"), "content": [{"type": "text", "text": REPLY}],
            "stop_reason": "end_turn", "stop_sequence": None, "usage": {"input_tokens": 10, "output_tokens": 4},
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
            ("content_block_delta", {"index": 0, "delta": {"type": "text_delta", "text": REPLY}}),
            ("content_block_stop", {"index": 0}),
            ("message_delta", {"delta": {"stop_reason": "end_turn", "stop_sequence": None}, "usage": {"output_tokens": 4}}),
            ("message_stop", {}),
        ]
        try:
            for kind, fields in events:
                self.wfile.write(("event: " + kind + "\ndata: " + json.dumps(dict(fields, type=kind)) + "\n\n").encode())
            self.wfile.flush()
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
def loopback_messages():
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Messages) as server:
        server.observed = []
        server.release_writer = threading.Event()
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            yield server
        finally:
            server.release_writer.set()
            server.shutdown()
            worker.join()


def approve_api_key(workspace, stop_at_trust=False):
    def identify():
        view = workspace.screen()
        if "Do you want to use this API key?" in view:
            workspace.key("Up", "Enter")
            return False
        if any(marker in view for marker in TRUST):
            return "trust"
        if "Not logged in" in view:
            raise RuntimeError("Claude rejected the synthetic API key")
        if "Claude Code v" in view and any(line.rsplit("│", 1)[-1].strip().startswith("❯") for line in view.splitlines()):
            return "ready"
        return False

    state = workspace.wait(identify, "Claude interactive input or trust prompt", timeout=75)
    if stop_at_trust:
        assert state == "trust", "Claude folder trust was not requested"
    elif state == "trust":
        accept_trust(workspace)
        workspace.wait(lambda: identify() == "ready", "Claude after folder trust")


def accept_trust(workspace):
    if any("❯" in line and "No, exit" in line for line in workspace.screen().splitlines()):
        workspace.key("Down")
    workspace.key("Enter")


def send(workspace, text):
    workspace.key("-l", text)
    workspace.key("Enter")


def wait_identity(w, session_id, session_uuid=None):
    def observe():
        record = w.record(session_id)
        evidence = record.get("conversation", {})
        ref = evidence.get("reference", {})
        return (record if record.get("recovery") == "ready" and evidence.get("status") == "observed" and
                evidence.get("run_token") == record.get("run_token") and
                (session_uuid is None or ref.get("value") == session_uuid) else None)
    record = w.wait(observe, "same-run Claude SessionStart reference")
    ref = record["conversation"]["reference"]
    assert ref["source"] == "herdr:claude" and ref["agent"] == "claude" and ref["kind"] == "id" and UUID.fullmatch(ref["value"])
    return record


def resume(w, session_id):
    opened = json.loads(w.run(w.binary, "resume", "--pane", "--yes", "--json", session_id).stdout)
    w.run(w.wrapper, "tab", "focus", opened["tab_id"])


def blocked(w, session_id, session_uuid, marker):
    result = w.run(w.binary, "resume", "--pane", "--yes", "--json", session_id, check=False)
    assert result.returncode and marker in result.stderr, result.stdout + result.stderr
    assert w.record(session_id)["conversation"]["reference"]["value"] == session_uuid


def exercise(args, root, server):
    w = ClaudeWorkspace(root, args)
    if args.codex:
        profile = json.loads(w.run(w.binary, "profiles", "existing", "--client", "claude", "--home", w.config, "Claude environment").stdout)
        w.run(w.binary, "profiles", "select", profile["id"])
    w.env.update(
        ANTHROPIC_API_KEY="harbor-synthetic-fixture",
        ANTHROPIC_BASE_URL=f"http://127.0.0.1:{server.server_port}",
        HTTP_PROXY="http://127.0.0.1:1", HTTPS_PROXY="http://127.0.0.1:1",
        ALL_PROXY="http://127.0.0.1:1", NO_PROXY="127.0.0.1,localhost",
    )
    assert w.run(w.claude, "--version").stdout.strip() == "2.1.332 (Claude Code)"
    # Complete the cosmetic onboarding only. Project trust starts empty.
    (w.config / ".claude.json").write_text(json.dumps({"hasCompletedOnboarding": True, "theme": "dark"}))
    try:
        w.start()
        print("PASS Claude 2.1.332 workspace startup", flush=True)
        w.new_popup()
        before = {pane["pane_id"] for pane in w.panes()}
        w.setup_popup()
        w.key("Escape")
        w.wait_text("New session")
        assert not w.records() and not (w.config / "settings.json").exists()
        assert {pane["pane_id"] for pane in w.panes()} == before
        w.key("Escape")
        w.wait_text("Search sessions")
        w.key("q")
        w.wait(lambda: "┌popup" not in w.screen(), "popup closed before CLI launch")
        skipped = json.loads(w.run(w.binary, "new", "--pane", "--json", "--client", "claude",
                                   "--dir", w.project, "--recovery-setup", "skip").stdout)
        skip_id = skipped["session_id"]
        w.run(w.wrapper, "tab", "focus", skipped["tab_id"])
        approve_api_key(w, stop_at_trust=True)
        assert w.record(skip_id)["recovery_setup_skipped"] and "conversation" not in w.record(skip_id)
        w.run(w.binary, "stop-session", "--yes", skip_id)
        w.wait(lambda: w.record(skip_id).get("last_exit_at"), "skipped client exited")
        print("PASS Cancel and CLI Skip without inferred identity", flush=True)

        w.new_popup()
        w.setup_popup()
        w.key("y")
        approve_api_key(w, stop_at_trust=True)
        record = next(s for s in w.records() if s["id"] != skip_id)
        session_id = record["id"]
        assert (w.config / "hooks/herdr-agent-state.sh").is_file()
        assert "conversation" not in w.record(session_id), "identity recorded before folder trust"
        w.open_popup()
        w.wait_text("Pending ID")
        w.key("q")
        w.wait(lambda: "┌popup" not in w.screen(), "return to the trust prompt")
        accept_trust(w)
        approve_api_key(w)
        initial = wait_identity(w, session_id)
        uuid = initial["conversation"]["reference"]["value"]
        print("PASS Prepare, Pending ID during folder trust, and official SessionStart UUID", flush=True)

        send(w, FIRST)
        w.wait(lambda: any(FIRST in req for req in server.observed), "first Claude turn")
        w.wait_text(REPLY)
        send(w, "/exit")
        w.wait(lambda: w.record(session_id).get("last_exit_at") and not w.record(session_id).get("process_group"), "normal exit")
        resume(w, session_id)
        approve_api_key(w)
        wait_identity(w, session_id, uuid)
        send(w, SECOND)
        w.wait(lambda: any(FIRST in req and SECOND in req for req in server.observed), "normal exit restored first turn")
        w.wait_text(REPLY)
        print("PASS normal exit recovery restores exact UUID and Messages context", flush=True)

        w.stop()
        w.start()
        resume(w, session_id)
        approve_api_key(w)
        wait_identity(w, session_id, uuid)
        send(w, "HARBOR_AFTER_WORKSPACE_RESTART")
        w.wait(lambda: any(FIRST in req and SECOND in req and "HARBOR_AFTER_WORKSPACE_RESTART" in req
                           for req in server.observed), "restart restored both previous turns")
        w.wait_text(REPLY)
        print("PASS full workspace restart restores exact UUID and Messages context", flush=True)

        send(w, "/clear")
        fresh = w.wait(lambda: w.record(session_id) if w.record(session_id)["conversation"]["reference"]["value"] != uuid else None,
                       "/clear SessionStart changes target")
        cleared = fresh["conversation"]["reference"]["value"]
        transition = fresh["conversation"]["history"][-1]
        assert transition["from"]["value"] == uuid and transition["to"]["value"] == cleared
        send(w, "/resume " + uuid)
        resumed = wait_identity(w, session_id, uuid)
        transition = resumed["conversation"]["history"][-1]
        assert transition["from"]["value"] == cleared and transition["to"]["value"] == uuid
        send(w, "/exit")
        w.wait(lambda: not w.record(session_id).get("process_group"), "exited after /resume")
        print("PASS confirmed-run /clear and /resume transition history", flush=True)

        transcript, = (w.config / "projects").glob(f"*/{uuid}.jsonl")
        moved = transcript.with_suffix(".saved")
        transcript.rename(moved)
        try:
            blocked(w, session_id, uuid, "transcript")
        finally:
            moved.rename(transcript)
        moved_config = w.config.with_suffix(".saved")
        w.config.rename(moved_config)
        w.config.mkdir(mode=0o700)
        try:
            blocked(w, session_id, uuid, "identity changed")
        finally:
            w.config.rmdir()
            moved_config.rename(w.config)
        print("PASS missing transcript and replaced configuration preserve saved UUID", flush=True)

        writer = subprocess.Popen([w.claude, "-p", "--resume", uuid, "HARBOR_FIXTURE_ACTIVE_WRITER"], cwd=w.project,
                                  env=w.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            w.wait(lambda: any("HARBOR_FIXTURE_ACTIVE_WRITER" in req for req in server.observed), "active writer reached Messages")
            blocked(w, session_id, uuid, "already active in Claude Code")
        finally:
            server.release_writer.set()
            try:
                writer.wait(timeout=5)
            except subprocess.TimeoutExpired:
                writer.terminate()
                writer.wait(timeout=5)
        print("PASS active Claude writer blocks recovery", flush=True)

        # Inject one wrong report at the official hook boundary while Claude
        # still really starts with --resume and the original transcript.
        hook = w.config / "hooks/herdr-agent-state.sh"
        official = hook.read_text()
        target_line = 'session_id = hook_input.get("session_id")'
        assert official.count(target_line) == 1, "unrecognized bundled SessionStart hook"
        hook.write_text(official.replace(target_line, f'session_id = {cleared!r}'))
        try:
            resume(w, session_id)
            approve_api_key(w)
            conflict = w.wait(lambda: w.record(session_id) if w.record(session_id)["conversation"]["status"] == "conflict" else None,
                              "wrong first report entered conflict")
            assert conflict["conversation"]["reference"]["value"] == uuid
            assert conflict["conversation"]["observed_reference"]["value"] == cleared
            assert conflict["recovery"] == "needs_review"
        finally:
            hook.write_text(official)
        print("PASS wrong startup report preserves the original UUID for review", flush=True)
    finally:
        w.stop()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("binary", "herdr", "claude", "work-root"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--codex", type=Path, help="Optional native Codex companion")
    parser.add_argument("--replacement", action="store_true", help=argparse.SUPPRESS)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="real-", dir=args.work_root.resolve(strict=True)) as scratch, loopback_messages() as server:
        exercise(args, Path(scratch).resolve(), server)


if __name__ == "__main__":
    main()
