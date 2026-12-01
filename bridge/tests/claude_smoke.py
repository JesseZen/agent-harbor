#!/usr/bin/env python3
"""Exercise the Claude-only Harbor popup with isolated Herdr and synthetic Claude."""
import argparse
import json
import os
import getpass
import http.server
import re
from pathlib import Path
import shlex
import shutil
import stat
import subprocess
import sys
import tempfile
import time

from antigravity_smoke import find_owned_herdr_socket, make_fixture_env, popup_box_info, verify_native_executable


class ClaudeWorkspace:
    def __init__(self, root, args, width=160, height=45, synthetic=False):
        self.root, self.width, self.height = root, width, height
        self.bin = root / "bin"
        self.binary = self.bin / "agent-harbor"
        self.herdr = self.bin / "herdr"
        self.claude = self.bin / "claude"
        self.home, self.project, self.state, self.env = make_fixture_env(root, self.binary, self.herdr)
        for rc in (".profile", ".bash_profile", ".bashrc", ".zshrc"):
            (self.home / rc).write_text("export PS1='fixture$ '\n")
        self.config = root / "claude"
        for name, key in [("claude", "CLAUDE_CONFIG_DIR"), ("codex", "CODEX_HOME"), ("sqlite", "CODEX_SQLITE_HOME")]:
            directory = root / name
            directory.mkdir(mode=0o700)
            self.env[key] = str(directory)
        for source, destination, label in [(args.binary, self.binary, "Harbor"), (args.herdr, self.herdr, "Herdr")]:
            shutil.copy2(verify_native_executable(source, label), destination)
        if synthetic:
            self.claude.write_text(r"""#!/bin/sh
case "$*" in
--version) echo '2.1.332 (Claude Code)';;
'auth status --json')
    case "$CLAUDE_CONFIG_DIR" in
    */profiles/*)
        printf '{"loggedIn":false,"configDirectory":"%s"}\n' "$CLAUDE_CONFIG_DIR"
        exit 1;;
    *)
        printf '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty","configDirectory":"%s"}\n' "$CLAUDE_CONFIG_DIR";;
    esac;;
'agents --json') echo '[]';;
*)
    if [ "$1" = "--settings" ]; then
        cp "$2" "$(dirname "$0")/launch-settings.json"
        shift 2
        printf '%s\n' "$@" > "$(dirname "$0")/launch-args.txt"
    fi
    printf 'CLAUDE_FIXTURE_READY %s\n' "$*"
    read -r choice;;
esac
""")
            self.claude.chmod(0o700)
        else:
            shutil.copy2(verify_native_executable(args.claude, "Claude"), self.claude)
        if getattr(args, "codex", None):
            shutil.copy2(verify_native_executable(args.codex, "Codex"), self.bin / "codex")
        self.wrapper = self.state / "herdr/bin/herdr"
        self.tmux = shutil.which("tmux")
        if self.tmux is None:
            raise RuntimeError("tmux is required")
        self.tmux_socket = root / "tmux.sock"
        self.recorded_socket = (None, None)
        self.tmux_identity = None
        self.env.update(DISABLE_AUTOUPDATER="1", CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC="1",
                        DISABLE_TELEMETRY="1", CLAUDE_CODE_USE_NATIVE_FILE_SEARCH="1")
        if not getattr(args, "codex", None):
            assert shutil.which("codex", path=self.env["PATH"]) is None
        assert shutil.which("agy", path=self.env["PATH"]) is None

    def run(self, *args, check=True, **kwargs):
        result = subprocess.run(args, env=self.env, cwd=self.project, text=True, capture_output=True,
                                timeout=30, **kwargs)
        if check and result.returncode:
            raise RuntimeError(f"{args[0]} {' '.join(map(str,args[1:3]))}: {result.stdout}{result.stderr}")
        return result

    def tm(self, *args, check=True):
        return self.run(self.tmux, "-f", "/dev/null", "-S", self.tmux_socket, *args, check=check).stdout

    def screen(self, color=False):
        return self.tm("capture-pane", "-ep" if color else "-p", "-t", "fixture:0.0")

    def key(self, *keys):
        self.tm("send-keys", "-t", "fixture:0.0", *keys)
        time.sleep(.2)

    def wait(self, predicate, label, timeout=35):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            found = predicate()
            if found:
                return found
            time.sleep(.15)
        raise RuntimeError(f"{self.width}x{self.height}: {label}\n{self.screen()}")

    def wait_text(self, text, timeout=35):
        return self.wait(lambda: text in self.screen(), text, timeout)

    def records(self):
        path = self.state / "sessions.json"
        return json.loads(path.read_text()) if path.exists() else []

    def record(self, session_id):
        return next(s for s in self.records() if s["id"] == session_id)

    def panes(self):
        return json.loads(self.run(self.wrapper, "pane", "list").stdout)["result"]["panes"]

    def start(self):
        launcher = self.root / "launch"
        launcher.write_text("#!/bin/sh\nexec " + shlex.quote(str(self.binary)) + "\n")
        launcher.chmod(0o700)
        assert self.run(self.herdr, "--version").stdout.strip() == "herdr 0.9.5"
        self.tm("new-session", "-d", "-s", "fixture", "-x", str(self.width), "-y", str(self.height),
                "-c", self.project, str(launcher))
        info = self.tmux_socket.lstat()
        self.tmux_identity = (info.st_dev, info.st_ino)
        self.wait(self.workspace_ready, "Harbor workspace ready")
        self.wait(lambda: bool(self.screen().strip()), "Herdr terminal attached")

    def workspace_ready(self):
        if self.recorded_socket[0] is None:
            self.recorded_socket = find_owned_herdr_socket(self.root)
        return (self.recorded_socket[0] is not None and self.wrapper.exists() and
                self.run(self.wrapper, "pane", "list", check=False).returncode == 0)

    def stop(self):
        sock, identity = self.recorded_socket
        if sock is not None and sock.exists():
            info = sock.lstat()
            if not stat.S_ISSOCK(info.st_mode) or (info.st_dev, info.st_ino) != identity or not sock.resolve().is_relative_to(self.root):
                raise RuntimeError(f"Herdr fixture socket ownership changed: {sock}")
            self.run(self.binary, "stop")
        if self.tmux_identity is not None and self.tmux_socket.exists():
            info = self.tmux_socket.lstat()
            if not stat.S_ISSOCK(info.st_mode) or (info.st_dev, info.st_ino) != self.tmux_identity:
                raise RuntimeError(f"tmux fixture socket ownership changed: {self.tmux_socket}")
            self.tm("kill-server", check=False)
        self.tmux_identity = None
        self.recorded_socket = (None, None)

    def open_popup(self):
        self.key("C-b", "a")
        self.wait_text("Search sessions")

    def new_popup(self):
        self.open_popup()
        self.key("n")
        self.wait(lambda: "New session" in self.screen() and "Claude" in popup_box_info(self.screen())[0],
                  "Claude default form")

    def setup_popup(self):
        self.key("C-s")
        self.wait_text("Prepare updates settings.json")

    def snapshot(self, evidence, name):
        if evidence is not None:
            evidence.mkdir(parents=True, exist_ok=True)
            capture = self.screen(color=True)
            # Only synthetic projects and credentials enter this workspace.
            fixture_root = str(self.root)
            capture = capture.replace(fixture_root, "/fixture" + "x" * (len(fixture_root) - len("/fixture")))
            # Preserve terminal geometry when obscuring truncated paths and
            # host shell labels that may be rendered by the outer session.
            capture = re.sub(r"/private/tmp(?:/ah-s[0-9a-zA-Z-]*)?", lambda m: "/" + "x" * (len(m[0]) - 1), capture)
            for word in (os.uname().nodename.split(".")[0], getpass.getuser()):
                capture = re.sub(re.escape(word), lambda m: "x" * len(m[0]), capture, flags=re.I)
            (evidence / f"{name}-{self.width}.ansi").write_text(capture)


def exercise_isolated(w, evidence, inner_width):
    w.key("Escape")
    w.wait_text("Search sessions")
    w.key("p")
    w.wait_text("Harbor · Profiles")
    for name in ("Profile A", "Profile B"):
        w.key("n")
        w.wait_text("Profile name")
        w.tm("send-keys", "-t", "fixture:0.0", "-l", name)
        w.key("Enter")
        w.wait_text(name)
    registry = w.state / "profiles.json"
    profiles = {p["name"]: p for p in json.loads(registry.read_text())["profiles"]}
    assert {"Claude environment", "Profile A", "Profile B"} <= profiles.keys(), profiles

    w.key("Escape")
    w.wait_text("Search sessions")
    w.key("n")
    w.wait_text("Shared Claude config:")
    w.key("Down", "Down", "Right")
    w.wait_text("Isolated Claude Profile:")
    w.wait_text("Profile A")
    if inner_width >= 90:
        w.key("Tab")
        w.wait_text("Claude Profiles")
        w.snapshot(evidence, "claude-profile-drawer")
        w.key("Down", "Enter")
    else:
        w.key("Right")
    w.wait_text("Profile B")
    w.key("Right")
    w.wait_text("Shared Claude config:")
    w.key("Left")
    w.wait_text("Isolated Claude Profile:")
    w.snapshot(evidence, "claude-profile-isolated")

    w.key("C-s")
    w.wait_text("CLAUDE_FIXTURE_READY")
    record = w.records()[-1]
    p = profiles["Profile B"]
    binding = next(c for c in p["clients"] if c["client"] == "claude")
    assert record["profile"]["profile_id"] == p["id"] and record["profile"]["environment_id"] == binding["id"], record
    assert Path(record["claude_environment"]["config_dir"]) == Path(binding["home"]), record
    assert (Path(binding["home"]) / "hooks/herdr-agent-state.sh").is_file()
    a = next(c for c in profiles["Profile A"]["clients"] if c["client"] == "claude")
    assert not list(Path(a["home"]).iterdir())
    w.key("Enter")
    w.wait(lambda: w.record(record["id"]).get("last_exit_at"), "isolated fixture exit")

    def wait_claude_status(text):
        def observed():
            lines = w.screen().splitlines()
            return any("Claude Code" in band and text in row for band, row in zip(lines, lines[1:]))
        w.wait(observed, f"Claude account status: {text}")

    w.open_popup()
    w.key("a")
    wait_claude_status("Signed in · api_key")
    w.key("p")
    w.wait_text("Harbor · Profiles")
    w.key("Up", "Up", "Down", "Down", "Enter")
    wait_claude_status("Not signed in")
    if inner_width >= 60:
        w.wait_text("Profile: Profile B · signed out")
    w.key("r")
    wait_claude_status("Not signed in")
    w.snapshot(evidence, "claude-account-isolated")


def exercise(args, root, width, height):
    w = ClaudeWorkspace(root, args, width, height, synthetic=True)
    try:
        # Make the fixture an existing Claude environment before startup.
        settings = w.config / "settings.json"
        settings.write_text("{}\n")
        w.start()
        w.new_popup()
        inner = popup_box_info(w.screen())[1]
        assert all(inner), w.screen()
        w.snapshot(args.evidence, "claude-new")
        before = w.panes()
        w.setup_popup()
        w.snapshot(args.evidence, "claude-setup")
        w.key("Escape")
        w.wait_text("New session")
        assert w.records() == [] and {p["pane_id"] for p in w.panes()} == {p["pane_id"] for p in before}
        assert settings.read_text() == "{}\n"
        w.setup_popup()
        w.key("s")
        w.wait_text("CLAUDE_FIXTURE_READY")
        assert w.records()[0]["recovery_setup_skipped"] and "conversation" not in w.records()[0]
        w.key("Enter")
        w.wait(lambda: w.records()[0].get("last_exit_at"), "skipped fixture exit")
        w.new_popup()
        w.setup_popup()
        w.key("y")
        w.wait_text("CLAUDE_FIXTURE_READY")
        assert (w.config / "hooks/herdr-agent-state.sh").is_file()
        assert len(w.records()) == 2
        w.key("Enter")
        w.wait(lambda: all(s.get("last_exit_at") for s in w.records()), "prepared fixture exit")
        a = "02412345-6789-7abc-8def-0123456789ab"
        b = "02412345-6789-7abc-8def-0123456789bb"
        def reference(value):
            return {"source": "herdr:claude", "agent": "claude", "kind": "id", "value": value}

        history = w.config / "projects" / "fixture"
        history.mkdir(parents=True)
        for target in (a, b):
            (history / (target + ".jsonl")).write_text(json.dumps({"cwd": str(w.project)}) + "\n")
        records = w.records()
        prepared = next(s for s in records if not s.get("recovery_setup_skipped"))
        prepared.update(version=3, recovery="ready", conversation={
            "reference": reference(a), "status": "observed", "provenance": "herdr-pane-observation",
            "observed_at": prepared["last_started_at"], "pane": prepared["herdr_pane"],
            "socket_identity": prepared["herdr_socket_identity"], "run_token": prepared["run_token"],
        })
        state_file = w.state / "sessions.json"
        def commit_fixture():
            temp = state_file.with_suffix(".fixture")
            temp.write_text(json.dumps(records))
            temp.chmod(0o600)
            temp.replace(state_file)

        commit_fixture()
        w.open_popup()
        w.key("Enter")
        w.wait_text("claude --resume")
        w.snapshot(args.evidence, "claude-recovery")
        w.key("i")
        w.wait_text("Command")
        w.snapshot(args.evidence, "claude-details")
        w.key("Escape")
        w.wait_text("claude --resume")
        w.key("Escape")
        w.wait_text("Search sessions")
        w.key("q")
        w.wait(lambda: "┌popup" not in w.screen(), "popup closed before conflict fixture")
        prepared["conversation"].update(status="conflict", observed_reference=reference(b))
        prepared["recovery"] = "needs_review"
        commit_fixture()
        w.open_popup()
        w.key("Enter")
        w.wait_text("Originally saved")
        w.wait_text("Last reported")
        w.snapshot(args.evidence, "claude-conflict")
        exercise_isolated(w, args.evidence, inner[0])
        print(f"PASS Claude popup {width}x{height} -> {inner[0]}x{inner[1]} "
              "(shared setup and recovery, isolated Profiles, Accounts)", flush=True)
    finally:
        w.stop()


def serve_fixture_magpie(root):
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path in ("/", "/api/hello"):
                if self.path == "/":
                    # Keep evidence that Harbor checks hello before requesting the catalog.
                    (root / "gateway-root-probed").touch()
                payload = {"name": "magpie", "version": "0.1.4786-harbor-dev", "pid": os.getpid(),
                           "serves": "gateway", "antigravity_isolation": True,
                           "no_account_discovery": not (root / "unisolated").exists()}
            elif self.path == "/v1/models":
                payload = {"data": [
                    {"id": model, "owned_by": provider}
                    for model, provider in [
                        ("api/alpha", "api"), ("api/beta", "api"),
                        ("gpt-official", "openai"), ("antigravity/blocked", "antigravity"),
                        ("auto/coding", "group"),
                    ] if model != "api/beta" or not (root / "missing-model").exists()
                ]}
            else:
                self.send_error(404)
                return
            body = json.dumps(payload).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        print(f"http://127.0.0.1:{server.server_port}", flush=True)
        server.serve_forever()


def exercise_magpie(args, root, width, height):
    w = ClaudeWorkspace(root, args, width, height, synthetic=True)
    gateway = subprocess.Popen(
        [sys.executable, "-B", __file__, "--fixture-magpie", str(root)],
        env=w.env, cwd=w.project, text=True, stdout=subprocess.PIPE,
    )
    try:
        address = gateway.stdout.readline().strip()
        assert address.startswith("http://127.0.0.1:"), address
        (w.config / "settings.json").write_text("{}\n")
        w.run(w.binary, "magpie", "bind", "--address", address)
        registry = w.state / "magpie.json"
        instance = json.loads(registry.read_text())["instances"][0]
        instance_id = instance["id"]
        assert not instance.get("auxiliary_acknowledged")

        w.start()
        w.new_popup()
        inner = popup_box_info(w.screen())[1]
        assert all(inner), w.screen()
        wide = inner[0] >= 90
        w.wait_text("Native Claude config")
        w.snapshot(args.evidence, "claude-s3-native")

        w.key("Down", "Enter")
        w.wait_text("Native + Magpie")
        w.snapshot(args.evidence, "claude-s3-client")
        w.key("Tab" if wide else "Escape")
        w.key("Down", "Right")
        w.wait_text("Instance")
        w.wait(lambda: (root / "gateway-root-probed").exists(), "gateway checked")
        w.snapshot(args.evidence, "claude-s3-magpie")

        # Verify the inline blocker, then revisit the same gateway after repair.
        (root / "unisolated").touch()
        (root / "gateway-root-probed").unlink(missing_ok=True)
        w.key("Down", "Enter")
        w.wait_text("Magpie gateways" if wide else "Filter instances")
        w.snapshot(args.evidence, "claude-s3-instance")
        w.key("Enter")
        w.wait_text("Claude requires Magpie")
        assert not (root / "gateway-root-probed").exists()
        w.snapshot(args.evidence, "claude-s3-isolation")
        (root / "unisolated").unlink()
        w.key("Enter")
        w.wait_text("Acknowledge & apply")
        w.wait_text("api/alpha")
        picker = w.screen()
        assert "api/beta" in picker and all(text not in picker for text in ("gpt-official", "antigravity/blocked", "auto/coding", "Responses", "Options")), picker
        assert "Auxiliary" in picker and "Acknowledge" in picker, picker
        w.snapshot(args.evidence, "claude-s3-models")
        w.key("Enter")
        w.wait_text("New session")
        w.wait_text("api/alpha")
        assert json.loads(registry.read_text())["instances"][0]["auxiliary_acknowledged"]
        assert w.records() == []
        w.snapshot(args.evidence, "claude-s3-ready")
        w.setup_popup()
        w.key("y")
        w.wait_text("CLAUDE_FIXTURE_READY")
        settings = json.loads((w.bin / "launch-settings.json").read_text())
        record = w.records()[0]
        assert (record["cli"], record["mode"], record["instance_id"], record["magpie_model"]) == (
            "claude", "magpie", instance_id, "api/alpha"), record
        assert settings["model"] == "api/alpha" and settings["env"]["ANTHROPIC_BASE_URL"] == address, settings
        w.key("Enter")
        w.wait(lambda: w.record(record["id"]).get("last_exit_at"), "Magpie fixture exit")

        session_id = record["id"]
        record = w.record(session_id)
        conversation = "02412345-6789-7abc-8def-0123456789ab"
        history = w.config / "projects" / "fixture"
        history.mkdir(parents=True)
        (history / (conversation + ".jsonl")).write_text(json.dumps({"cwd": str(w.project)}) + "\n")
        record.update(version=3, recovery="ready", conversation={
            "reference": {"source": "herdr:claude", "agent": "claude", "kind": "id", "value": conversation},
            "status": "observed", "provenance": "herdr-pane-observation",
            "observed_at": record["last_started_at"], "pane": record["herdr_pane"],
            "socket_identity": record["herdr_socket_identity"], "run_token": record["run_token"],
        })
        staged = w.state / "sessions.fixture"
        staged.write_text(json.dumps([record]))
        staged.chmod(0o600)
        staged.replace(w.state / "sessions.json")

        w.open_popup()
        w.key("O")
        w.wait_text("api/beta")
        w.snapshot(args.evidence, "claude-s3-edit")
        w.key("Down", "Enter")
        w.wait(lambda: w.record(session_id)["magpie_model"] == "api/beta", "saved same-instance model")
        w.wait_text("Search sessions")

        (root / "missing-model").touch()
        w.key("Enter")
        w.wait_text("unavailable")
        w.wait_text("Recheck")
        w.snapshot(args.evidence, "claude-s3-recovery-blocked")
        (root / "missing-model").unlink()
        w.key("r")
        w.wait_text("claude --resume")
        w.wait_text("api/beta")
        w.snapshot(args.evidence, "claude-s3-recovery")
        time.sleep(.25)  # The review ignores Enter briefly after opening.
        w.key("Enter")
        w.wait_text("CLAUDE_FIXTURE_READY --model")
        assert (w.bin / "launch-args.txt").read_text().splitlines() == ["--model", "api/beta", "--resume", conversation]
        assert json.loads((w.bin / "launch-settings.json").read_text())["model"] == "api/beta"
        w.key("Enter")
        print(f"PASS Claude Magpie popup {width}x{height} -> {inner[0]}x{inner[1]} "
              "(isolation, model filtering, disclosure, launch, edit and Recheck)", flush=True)
    finally:
        try:
            w.stop()
        finally:
            gateway.terminate()
            gateway.wait(timeout=5)
            gateway.stdout.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--herdr", required=True, type=Path)
    parser.add_argument("--work-root", required=True, type=Path)
    parser.add_argument("--evidence", type=Path)
    parser.add_argument("--stage3", action="store_true", help="Exercise the Claude Magpie popup")
    args = parser.parse_args()
    for width, height in ((160, 45), (100, 30), (80, 24), (60, 24)):
        with tempfile.TemporaryDirectory(prefix="c", dir=args.work_root.resolve(strict=True)) as scratch:
            run = exercise_magpie if args.stage3 else exercise
            run(args, Path(scratch).resolve(), width, height)


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--fixture-magpie":
        serve_fixture_magpie(Path(sys.argv[2]))
    else:
        main()
