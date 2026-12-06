#!/usr/bin/env python3
"""Exercise account selection in real Herdr with only synthetic saved logins."""
import argparse
import base64
import contextlib
import datetime
import getpass
import http.server
import io
import json
import pathlib
import re
import shlex
import shutil
import socket
import subprocess
import sys
import threading
import time

sys.dont_write_bytecode = True
from e2e_local import ANSWER, MockResponses
from e2e_package import MockResponses as MockCompletions
from popup_harness import (
    OUTER_SIZES,
    find_owned_herdr_socket,
    make_canonical_tempdir,
    sanitize_ansi,
    str_cells,
    verify_native_binary,
)


class Discovery(MockResponses):
    def do_GET(self):
        path = self.path.split("?")[0]
        account = self.caller()
        if path.endswith("/accounts/check"):
            self.reply(json.dumps({"accounts": [{"id": "fixture-" + account,
                "name": "Workspace " + account.upper(),
                "workspace_backend_origin": "https://chatgpt.com", "account_routing_override": "NO_CONSTRAINT"}]}).encode(), "application/json")
        elif path.endswith("/wham/usage"):
            self.server.quota_calls.append(account)
            if account == self.server.revoked_workspace:
                self.send_response(401)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(b'{"error":{"code":"token_revoked"}}')
                return
            if self.server.renewal and account == "unknown":
                if self.server.quota_timeout:
                    time.sleep(5.5)
                    return
                if self.server.quota_transport_failure:
                    self.close_connection = True
                    self.connection.shutdown(socket.SHUT_RDWR)
                    return
                if pause := self.server.quota_pause:
                    started, release = pause
                    started.set()
                    release.wait(4)
                self.send_response(401)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(b'{"error":{"code":"token_expired"}}')
                return
            plan = "pro" if self.server.saved_only and account == "b" else "plus"
            self.reply(json.dumps({"account_id": "fixture-" + account, "plan_type": plan,
                "rate_limit": {"primary_window": {"used_percent": 20,
                    "limit_window_seconds": 18000, "reset_at": 4102444800},
                    "secondary_window": {"used_percent": 10,
                        "limit_window_seconds": 604800, "reset_at": 4102444800}}}).encode(), "application/json")
        elif path.endswith("/backend-api/accounts") or path.endswith("/wham/rate-limit-reset-credits"):
            self.reply(b'{}', "application/json")
        elif path.endswith("/models"):
            self.reply(b'{"models":[]}', "application/json")
        elif self.headers.get("Upgrade", "").lower() == "websocket":
            self.send_error(426)
        else:
            self.send_error(404)

    def caller(self):
        for label in ("a", "b", "c"):
            if self.headers.get("Authorization") == "Bearer " + account_token(label, shared=self.server.saved_only) and self.headers.get("chatgpt-account-id") == "fixture-" + label:
                return label
        return "unknown"

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        path = self.path.split("?")[0]
        if path == "/oauth/revoke" and self.server.saved_only:
            self.server.revocations.append(json.loads(raw)["token"])
            self.reply(b"{}", "application/json")
            return
        if path == "/oauth/token" and self.server.renewal:
            refresh_token = json.loads(raw).get("refresh_token", "")
            label = next((key for key, value in self.server.refresh_grants.items() if value == refresh_token), None)
            self.server.renewals.append(label or "unknown")
            if label is None:
                self.send_error(401)
                return
            rotated = f"fixture-rotated-{label}-{len(self.server.renewals)}"
            self.server.refresh_grants[label] = rotated
            self.reply(json.dumps({"id_token": account_token(label), "access_token": account_token(label),
                "refresh_token": rotated}).encode(), "application/json")
            return
        chat = path.endswith("/chat/completions")
        if not chat and not path.endswith("/responses"):
            self.send_error(404)
            return
        if self.headers.get("Content-Encoding") == "zstd":
            from compression import zstd
            raw = zstd.decompress(raw)
        body = json.loads(raw)
        latest = next((item for item in reversed(body.get("messages" if chat else "input", [])) if item.get("role") == "user"), {})
        match = re.search(r"\bAH_ACCOUNT_(?:FIRST|SECOND)\b", json.dumps(latest.get("content", [])))
        marker = match.group() if match else None
        if marker and not any(entry[0] == marker for entry in self.server.turns):
            identity = self.caller()
            if self.headers.get("Authorization") == "Bearer fixture-provider-key":
                identity = "provider"
            self.server.turns.append((marker, identity, body.get("model")))
            if marker == "AH_ACCOUNT_FIRST" and not self.server.release_turn.wait(40):
                self.send_error(503)
                return
        if chat:
            self.rfile = io.BytesIO(raw)
            MockCompletions.do_POST(self)
        else:
            self.respond(body)


def account_token(label, expired=False, rejected=False, shared=False):
    user = "ab" if shared and label in ("a", "b") else label
    claims = {"email": f"{user}@lab.test", "exp": 946684800 if expired else 4102444800, "https://api.openai.com/auth": {
        "chatgpt_plan_type": "pro" if shared and label == "b" else "plus",
        "chatgpt_account_id": f"fixture-{label}", "chatgpt_user_id": f"user-{user}",
    }}
    if rejected:
        claims["jti"] = "fixture-rejected"

    def encode(value):
        return base64.urlsafe_b64encode(json.dumps(value).encode()).decode().rstrip("=")

    return ".".join((encode({"alg": "none"}), encode(claims), "Zml4dHVyZQ"))


def seed_account(home, label, *, expired=False, shared=False):
    user = "ab" if shared and label in ("a", "b") else label
    key = f"user-{user}::fixture-{label}"
    directory = home / "accounts"
    directory.mkdir(mode=0o700, exist_ok=True)
    registry = directory / "registry.json"
    data = json.loads(registry.read_text()) if registry.exists() else {
        "schema_version": 4, "active_account_key": None,
        "previous_active_account_key": None, "active_account_activated_at_ms": None,
        "interval_seconds": 60, "accounts": [],
    }
    assert not any(row["account_key"] == key for row in data["accounts"])
    data["accounts"].append({
        "account_key": key, "chatgpt_user_id": f"user-{user}", "chatgpt_account_id": f"fixture-{label}",
        "email": f"{user}@lab.test", "alias": f"Fixture {label.upper()}",
        "plan": "pro" if shared and label == "b" else "plus", "auth_mode": "chatgpt",
        "access_token_expires_at": 946684800 if expired else 4102444800,
        "created_at": int(time.time()),
    })
    token = account_token(label, shared=shared)
    encoded = base64.urlsafe_b64encode(key.encode()).decode().rstrip("=")
    snapshot = directory / (encoded + ".auth.json")
    snapshot.write_text(json.dumps({"auth_mode": "chatgpt", "tokens": {
        "id_token": token, "access_token": account_token(label, expired, shared=shared),
        "refresh_token": f"fixture-renew-{label}", "account_id": f"fixture-{label}",
    }, "last_refresh": datetime.datetime.now(datetime.timezone.utc).isoformat()}))
    snapshot.chmod(0o600)
    registry.write_text(json.dumps(data))
    registry.chmod(0o600)
    return key, snapshot


def start_fixture_magpie(run, harbor, root, port):
    def available_port():
        with contextlib.closing(socket.socket()) as sock:
            sock.bind(("127.0.0.1", 0))
            return sock.getsockname()[1]

    run(harbor, "magpie", "start", "--port", available_port(), "--web-port", available_port())
    run(root / "harbor/magpie/bin/magpie", "provider", "add", "fixture",
        f"url=http://127.0.0.1:{port}/v1", "key=fixture-provider-key", "models=test-model")


def main(args, discovery):
    binary = verify_native_binary(args.binary, "--binary")
    herdr = verify_native_binary(args.herdr, "--herdr")
    codex = verify_native_binary(args.codex, "--codex")
    magpie_src = verify_native_binary(args.magpie, "--magpie") if args.magpie else None

    out_dir = pathlib.Path(args.output).resolve() if args.output else None
    if out_dir is not None:
        out_dir.mkdir(parents=True, exist_ok=True)
    active_mark = "+" if args.ascii else "✓"

    root = make_canonical_tempdir("ahacct-", "/tmp")
    harbor = None
    tmux = shutil.which("tmux")
    project = root / "project"
    env = {
        "TERM": "xterm-256color", "SHELL": "/bin/sh", "LANG": "en_US.UTF-8",
        "HTTP_PROXY": "http://127.0.0.1:1", "HTTPS_PROXY": "http://127.0.0.1:1", "NO_PROXY": "127.0.0.1,localhost",
    }
    env.update({"NO_COLOR": "1"} if args.no_color else {"COLORTERM": "truecolor"})
    if args.ascii:
        env["AGENT_HARBOR_ASCII"] = "1"
    recorded_herdr_socket = (None, None)

    def run(*command, child_env=env, check=True):
        cwd = project if project.is_dir() else root
        process = subprocess.run(list(map(str, command)), env=child_env, cwd=cwd, text=True, capture_output=True, timeout=30)
        if check and process.returncode:
            raise RuntimeError(f"fixture command failed: {command[0]} {process.stderr}")
        return process.stdout

    def tm(*command, check=True):
        return run(tmux, "-S", root / "tmux.sock", "-f", "/dev/null", *command, check=check)

    try:
        print(f"fixture: {root}", flush=True)
        for key, folder in (("HOME", "home"), ("XDG_CONFIG_HOME", "config"), ("XDG_DATA_HOME", "data"),
                            ("XDG_STATE_HOME", "state"), ("XDG_CACHE_HOME", "cache"), ("XDG_RUNTIME_DIR", "runtime"),
                            ("TMPDIR", "tmp"), ("CODEX_HOME", "codex"), ("CODEX_SQLITE_HOME", "sqlite")):
            (root / folder).mkdir(mode=0o700)
            env[key] = str(root / folder)
        discovery_config = root / "config/magpie"
        discovery_config.mkdir()
        (discovery_config / "settings.json").write_text(json.dumps({"port": discovery.server_port}))
        bin_dir = root / "bin"
        bin_dir.mkdir()
        for name, source in (("agent-harbor", binary), ("herdr", herdr), ("codex", codex)):
            shutil.copy2(source, bin_dir / name)
            (bin_dir / name).chmod(0o700)
        env["AGENT_HARBOR_TEST_CODEX_USAGE_PORT"] = str(discovery.server_port)
        if args.renewal:
            env["CODEX_REFRESH_TOKEN_URL_OVERRIDE"] = f"http://127.0.0.1:{discovery.server_port}/oauth/token"
        if discovery.saved_only:
            env["CODEX_REVOKE_TOKEN_URL_OVERRIDE"] = f"http://127.0.0.1:{discovery.server_port}/oauth/revoke"
        if magpie_src:
            shutil.copy2(magpie_src, bin_dir / "magpie")
            (bin_dir / "magpie").chmod(0o700)
            env["AGENT_HARBOR_MAGPIE_BIN"] = str(bin_dir / "magpie")
        env.update(PATH=f"{bin_dir}:/usr/bin:/bin:/usr/sbin:/sbin", AGENT_HARBOR_HERDR_BIN=str(bin_dir / "herdr"),
                   AGENT_HARBOR_BRIDGE_HOME=str(root / "harbor"))
        project.mkdir()

        def capture(*flags):
            return tm("capture-pane", "-p", *flags, "-t", "app:0.0")

        def row(label):
            return next((line for line in capture().splitlines() if label in line), "")

        def account_block(label):
            lines = capture().splitlines()
            for index, line in enumerate(lines):
                if label in line:
                    # At narrow widths a focused email can have its own line.
                    if not re.search(r"\bplus\b", line, re.IGNORECASE) and index + 1 < len(lines):
                        quota_line = lines[index + 1]
                        if "@lab" not in quota_line and re.search(r"\bplus\b", quota_line, re.IGNORECASE):
                            return line + "\n" + quota_line
                    return line
            return ""

        def sanitize(screen):
            root_str = str(root)
            padded_root = "/fixture" + "x" * max(0, len(root_str) - len("/fixture"))
            cleaned = sanitize_ansi(screen, [(root_str, padded_root)])
            return cleaned.replace(socket.gethostname().split(".")[0], "fixture-host").replace(getpass.getuser() + "$", "fixture$")

        def wait(predicate, label):
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline:
                if predicate():
                    return
                time.sleep(0.1)
            raise RuntimeError(f"missing {label}\n{sanitize(capture())}")

        def see(label):
            wait(lambda: row(label), label)

        def keys(*items):
            tm("send-keys", "-t", "app:0.0", *items)
            time.sleep(0.25)

        def click(label, account=""):
            lines = capture().splitlines()
            offset, line = next((offset, line) for offset, line in enumerate(lines)
                                if label in line and (account in line or offset and account in lines[offset - 1]))
            column = str_cells(line[: line.index(label)]) + 1
            keys("-l", f"\x1b[<0;{column};{offset+1}M\x1b[<0;{column};{offset+1}m")

        def save(label, width):
            target_dir = out_dir if out_dir is not None else root
            (target_dir / f"{label}-{width}.ansi").write_text(sanitize(capture("-e")), encoding="utf-8")

        def resize(width, height):
            tm("resize-window", "-t", "app:0", "-x", width, "-y", height)
            time.sleep(0.7)

        harbor = bin_dir / "agent-harbor"
        profile_args = ("existing", "--home", root / "codex", "--sqlite", root / "sqlite") if args.renewal or discovery.saved_only else ("new",)
        profile = json.loads(run(harbor, "profiles", *profile_args, "Fixture"))
        run(harbor, "profiles", "select", profile["id"])
        home = pathlib.Path(profile["clients"][0]["home"])
        auth_path = home / "auth.json"
        base = f"http://127.0.0.1:{discovery.server_port}"
        if args.live_switch or args.renewal or discovery.saved_only:
            (home / "config.toml").write_text(
                'model = "gpt-5.5"\nopenai_base_url = ' + json.dumps(base + "/v1")
                + '\nchatgpt_base_url = ' + json.dumps(base + "/backend-api")
                + '\ncheck_for_update_on_startup = false'
                + ('' if discovery.saved_only else '\ncli_auth_credentials_store = "file"')
                + '\n[features]\napps = false\nplugins = false\n'
                + '\n[projects.' + json.dumps(str(project)) + ']\ntrust_level = "trusted"\n')

        def login_is(label):
            if not auth_path.exists():
                return label is None
            return json.loads(auth_path.read_text())["tokens"]["account_id"] == f"fixture-{label}"

        launcher = shlex.join(["env", *(key+"="+value for key, value in env.items()), str(harbor)]) + "; read fixture_exit"
        tm("new-session", "-d", "-s", "app", "-x", 160, "-y", 45, "-c", project, launcher)
        wrapper = root / "harbor/herdr/bin/herdr"
        wait(lambda: wrapper.exists() and run(wrapper, "pane", "list", check=False), "Herdr workspace")
        recorded_herdr_socket = find_owned_herdr_socket(root / "harbor/herdr")
        wait(lambda: any(label in capture() for label in ("Harbor ^B a", "⚓ F2", "agents")), "Herdr UI readiness")
        keys("C-b")
        keys("a")
        see("Search sessions")
        keys("a")
        see("No saved logins")
        assert active_mark in row("Not signed in") and login_is(None)
        save("accounts-empty", 160)
        def run_accounts(action, *args):
            return json.loads(run(harbor, "accounts", action, "--profile", profile["id"], *args, "--json"))

        def select_login(key):
            run_accounts("switch", key, "--yes")

        def verify_loopback_quota():
            result = run_accounts("list", "--usage")
            if not any(account.get("usage_available") for account in result["accounts"]):
                raise RuntimeError("loopback quota unavailable; build with -ldflags '-X main.codexUsageLoopbackFixture=enabled'")

        if discovery.saved_only:
            account_keys = {"a": "user-ab::fixture-a", "b": "user-ab::fixture-b", "c": "user-c::fixture-c"}

            def seed_shared(label):
                seed_account(home, label, shared=True)

            def saved_snapshot(label):
                encoded = base64.urlsafe_b64encode(account_keys[label].encode()).decode().rstrip("=")
                return (home / "accounts" / (encoded + ".auth.json")).read_bytes()

            for label in account_keys:
                seed_shared(label)
            control = root / "native-logout-control"
            control.mkdir(mode=0o700)
            (control / "auth.json").write_bytes(saved_snapshot("a"))
            (control / "auth.json").chmod(0o600)
            run(bin_dir / "codex", "logout", child_env=dict(env, CODEX_HOME=str(control)))
            assert discovery.revocations == ["fixture-renew-a"] and not (control / "auth.json").exists()

            def roster():
                data = run_accounts("list")
                return {account["account_key"] for account in data["accounts"]}

            verify_loopback_quota()
            for index, (width, height) in enumerate(OUTER_SIZES):
                revoked = index % 2 == 0
                discovery.revoked_workspace = "b" if revoked else None
                select_login(account_keys["a"])
                resize(width, height)
                keys("r")
                wait(lambda: "80%" in row("c@lab") and
                     ("HTTP 401" if revoked else "80%") in row(" pro "), "sibling quota before logout")
                saved_before = {label: saved_snapshot(label) for label in account_keys}
                click(" pro ")
                see("x Remove saved")
                save("accounts-saved-login-actions", width)
                keys("o")
                see("Workspace: fixture-a")
                save("accounts-local-logout-review", width)
                keys("Enter")
                assert login_is("a")
                keys("o")
                see("Workspace: fixture-a")
                if index % 2:
                    click("y Log out locally")
                else:
                    keys("y")
                see("Saved login: Not signed in")
                assert login_is(None) and roster() == set(account_keys.values())
                assert discovery.revocations == ["fixture-renew-a"], discovery.revocations
                assert all(saved_snapshot(label) == value for label, value in saved_before.items())
                keys("Escape")
                wait(lambda: active_mark in row("Not signed in") and "80%" in row("c@lab") and
                     ("HTTP 401" if revoked else "80%") in row(" pro "), "sibling quota after logout")

                target = "b" if revoked else "a"
                if revoked:
                    # Delete the rejected B login while A is current. The
                    # signed-out case below removes the stale registry active key.
                    select_login(account_keys["a"])
                    keys("r")
                    wait(lambda: any("ab@la" in line and active_mark in line for line in capture().splitlines()) and
                         "HTTP 401" in row(" pro "), "A current before removing B")
                    click(" pro ")
                else:
                    # Select A by its quota plan. A reinserted row can move in the roster.
                    click(" plus ", account="ab@la")
                before_remove = auth_path.read_bytes() if revoked else None
                before_inode = auth_path.stat().st_ino if revoked else None
                keys("x")
                see("Remove saved login")
                see("Email: ab@lab.test")
                see("Workspace:")
                see("Plan: " + ("pro" if revoked else "plus"))
                save("accounts-remove-saved-review", width)
                keys("Enter")
                assert account_keys[target] in roster()
                keys("Enter")
                see("Account details")
                keys("x")
                see("Email: ab@lab.test")
                click("Cancel")
                see("Account details")
                keys("x")
                see("Email: ab@lab.test")
                if index % 2:
                    keys("y")
                else:
                    click("y Remove saved login")
                see("Saved login removed.")
                save("accounts-remove-saved-result", width)
                assert login_is("a" if revoked else None) and roster() == set(account_keys.values()) - {account_keys[target]}
                if revoked:
                    assert auth_path.read_bytes() == before_remove and auth_path.stat().st_ino == before_inode
                assert all(saved_snapshot(label) == value for label, value in saved_before.items() if label != target)
                keys("Escape")
                wait(lambda: (any("ab@la" in line and active_mark in line for line in capture().splitlines()) if revoked else
                              active_mark in row("Not signed in")) and "80%" in row("c@lab"), "quota retained on surviving account")
                save("accounts-remove-saved-roster", width)
                seed_shared(target)

            select_login(account_keys["a"])
            before = auth_path.read_bytes()
            result = run_accounts("remove", account_keys["c"], "--yes")
            assert (result["removed"] and result["account_key"] == account_keys["c"] and result["selected"] == account_keys["a"]
                    and result["in_registry"] is False and result["snapshot_present"] is False
                    and result["registry_active_verified"] and result["new_active_account_key"] == account_keys["a"]), result
            assert auth_path.read_bytes() == before and account_keys["c"] not in roster()
            assert discovery.revocations == ["fixture-renew-a"]
            print("PASS four popup sizes: local logout, zero Harbor revocations, sibling quota, cancelled and confirmed saved-only removal, CLI JSON")
            return
        first, _ = seed_account(home, "a")
        seed_account(home, "b", expired=args.renewal)
        select_login(first)
        verify_loopback_quota()
        if args.renewal:
            keys("Escape")
            see("Search sessions")
            discovery.quota_transport_failure = True
            try:
                keys("a")
                wait(lambda: "Request failed" in account_block("b@lab") and "80%" in account_block("a@lab"), "initial transport failure")
                click("b@lab")
                for width, height in ((160, 45), (100, 30), (80, 24), (60, 24)):
                    resize(width, height)
                    assert "Request failed" in account_block("b@lab") and "80%" in account_block("a@lab"), sanitize(capture())
                    see("Quota help")
                    keys("Enter")
                    if width == 160:
                        see("without an HTTP status")
                    see("r Refresh all quotas")
                    save("accounts-quota-request-failed", width)
                    if width != 60:
                        keys("Escape")
            finally:
                discovery.quota_transport_failure = False
        keys("r")

        if args.renewal:
            resize(160, 45)
            usage = json.loads(run(harbor, "accounts", "list", "--profile", profile["id"], "--usage", "--json"))
            outcomes = [(a["email"], a.get("rem_5h"), a.get("usage_http_status")) for a in usage["accounts"]]
            assert outcomes == [("a@lab.test", 80, None), ("b@lab.test", None, 401)], outcomes
            wait(lambda: "HTTP 401" in account_block("b@lab"), "initial B quota rejection")
            click("a@lab")
            for width, height in ((160, 45), (100, 30), (80, 24), (60, 24)):
                resize(width, height)
                wait(lambda: "HTTP 401" in account_block("b@lab"), "inactive B quota rejection")
                quota = account_block("a@lab")
                assert "80%" in quota and "90%" in quota and active_mark in row("a@lab"), sanitize(capture())
                see("Refresh all")
                save("accounts-quota-401", width)
                started, release = threading.Event(), threading.Event()
                discovery.quota_pause = (started, release)
                try:
                    keys("r")
                    assert started.wait(2), "the inactive account's quota request did not start"
                    spinner = r"[-/|\\]" if args.ascii else r"[⠁-⣿]"
                    wait(lambda: re.search(spinner + " Refreshing all quotas", row("Refreshing all quotas")), "animated quota refresh")
                    assert "HTTP 401" in account_block("b@lab") and "80%" in account_block("a@lab"), sanitize(capture())
                    save("accounts-quota-refreshing", width)
                finally:
                    discovery.quota_pause = None
                    release.set()
                wait(lambda: "HTTP 401" in account_block("b@lab") and not row("Refreshing all quotas"), "rechecked inactive B")
            assert login_is("a") and not discovery.renewals
            discovery.quota_timeout = True
            try:
                keys("r")
                wait(lambda: "Timed out" in account_block("b@lab"), "single-account quota timeout")
                assert "80%" in account_block("a@lab") and not row("Refreshing all quotas"), sanitize(capture())
                save("accounts-quota-timeout", 60)
            finally:
                discovery.quota_timeout = False
            keys("r")
            wait(lambda: "HTTP 401" in account_block("b@lab") and not row("Refreshing all quotas"), "inactive B after retry")
            resize(160, 45)
            click("b@lab")
            for width, height in ((160, 45), (100, 30), (80, 24), (60, 24)):
                resize(width, height)
                see("Login help")
                keys("Enter")
                see("HTTP 401")
                see("s Use this login")
                assert login_is("a") and not discovery.renewals
                save("accounts-quota-401-details", width)
                if width != 60:
                    keys("Escape")
            resize(160, 45)
            see("Use this login to make it current for the Profile")
            keys("s")
            see("Saved login: b@lab.test")
            assert login_is("b") and discovery.renewals == ["b"], discovery.renewals
            keys("Escape")
            wait(lambda: "80%" in account_block("b@lab"), "B quota after official renewal")
            keys("Enter")
            see("Last checked")
            save("accounts-quota-last-checked", 160)
            keys("Escape")
            keys("Up", "s")
            see("Saved login: a@lab.test")
            keys("Escape")
            wait(lambda: "80%" in account_block("b@lab"), "renewed B still usable while inactive")
            def active_a_renewed(expected):
                return (discovery.renewals == expected and row("saved logins")
                        and "80%" in account_block("a@lab") and "90%" in account_block("a@lab")
                        and json.loads(auth_path.read_text())["tokens"]["access_token"] == account_token("a"))

            auth_data = json.loads(auth_path.read_text())
            auth_data["tokens"]["access_token"] = account_token("a", expired=True)
            auth_path.write_text(json.dumps(auth_data))
            keys("r")
            wait(lambda: active_a_renewed(["b", "a"]), "active A renewal and quota")
            save("accounts-renewed", 160)
            assert login_is("a")
            auth_data = json.loads(auth_path.read_text())
            auth_data["tokens"]["access_token"] = account_token("a", rejected=True)
            auth_path.write_text(json.dumps(auth_data))
            keys("r")
            wait(lambda: active_a_renewed(["b", "a", "a"]), "active A renewal when backend reports expiry")
            assert login_is("a")
            print(f"PASS isolated Herdr: 401 on inactive B, explicit B renewal, active A renewal for local and server-reported expiry: {root}")
            if args.magpie:
                start_fixture_magpie(run, harbor, root, discovery.server_port)
                auth_data = json.loads(auth_path.read_text())
                auth_data["tokens"]["access_token"] = account_token("a", expired=True)
                auth_path.write_text(json.dumps(auth_data))
                run(harbor, "new", "--profile", profile["id"], "--dir", project,
                    "--connection", "magpie", "--model", "fixture/test-model", "--yes",
                    "--recovery-setup", "skip", "--pane", "--no-focus", "--json")
                sessions = json.loads(run(harbor, "sessions", "--json", "--full", "--all"))
                assert len(sessions) == 1 and sessions[0]["codex_connection"] == "caller", sessions
                assert login_is("a") and discovery.renewals == ["b", "a", "a", "a"], discovery.renewals
                print("PASS new joined Magpie session renewed the same selected account")
            return

        if args.live_switch:
            exercise_live_switch(args, discovery, root, harbor, wrapper, run, wait, see, row, keys, click, login_is, save, resize, active_mark)
            return

        for width, height in ((160, 45), (100, 30), (80, 24), (60, 24)):
            resize(width, height)
            wait(lambda: active_mark in row("a@lab"), "account A selected")
            see("Not signed in")
            if "> Not signed in" in row("Not signed in"):
                keys("Down")
            save("accounts-selected", width)
            click("Not signed in")
            see("> Not signed in")
            assert login_is("a"), f"{width}x{height} expected login a:\n{sanitize(capture())}"
            keys("Enter")
            see("Log out locally")
            save("accounts-signout-confirm", width)
            keys("Escape")
            see("> Not signed in")
            assert login_is("a"), f"{width}x{height} expected login a:\n{sanitize(capture())}"
            click("Not signed in")
            see("Log out locally")
            keys("y")
            see("Account action result")
            assert login_is(None), f"{width}x{height} expected signed out:\n{sanitize(capture())}"
            keys("Escape")
            wait(lambda: active_mark in row("Not signed in"), "confirmed sign-out")
            assert row("a@lab") and row("b@lab")
            save("accounts-signed-out", width)
            keys("Down", "Down")
            see("> b@lab")
            save("accounts-use-login", width)
            keys("s")
            see("Account action result")
            assert login_is("b"), f"{width}x{height} expected login b:\n{sanitize(capture())}"
            keys("Escape")
            wait(lambda: active_mark in row("b@lab"), "account B selected")
            keys("Enter")
            see("Account details")
            see("b@lab.test")
            save("accounts-details", width)
            keys("Escape")
            see("> b@lab")
            keys("Up")
            see("> a@lab")
            keys("s")
            see("Account action result")
            assert login_is("a"), f"{width}x{height} expected login a:\n{sanitize(capture())}"
            keys("Escape")
        print(f"PASS isolated Herdr: A to Not signed in to B, cancel, selection and details at four sizes: {root}")
    finally:
        discovery.release_turn.set()
        if args.magpie and harbor is not None:
            try:
                run(harbor, "magpie", "stop", check=False)
            except Exception:
                pass
        sock_path, sock_id = recorded_herdr_socket
        if harbor is not None and sock_path is not None and sock_path.exists():
            try:
                st = sock_path.lstat()
                if (st.st_dev, st.st_ino) == sock_id and sock_path.resolve().is_relative_to(root):
                    run(harbor, "stop", check=False)
            except Exception:
                pass
        if tmux and (root / "tmux.sock").exists():
            try:
                tm("kill-server", check=False)
            except Exception:
                pass
        shutil.rmtree(root, ignore_errors=True)


def exercise_live_switch(args, provider, root, harbor, wrapper, run, wait, see, row, keys, click, login_is, save, resize, active_mark="✓"):
    joined = args.live_switch == "magpie"
    if joined:
        start_fixture_magpie(run, harbor, root, provider.server_port)
    wait(lambda: active_mark in row("a@lab"), "initial login A")
    keys("Escape")
    see("Search sessions")
    keys("n")
    see("New session")
    if joined:
        click("Connection")
        if not row("Choose instance and model"):
            keys("Enter")
        see("Choose instance and model")
        click("Choose instance and model")
        if row("Choose instance and model"):
            keys("Enter")
        wait(lambda: row("Choose instance") or row("Model or routing group"), "Magpie selector")
        if row("Choose instance"):
            keys("/")
            keys("-l", "managed")
            keys("Enter", "Enter")
        see("Model or routing group")
        keys("-l", "fixture/test-model")
        keys("Enter")
        see("New session")
    keys("C-s")
    wait(
        lambda: row("Conversation recovery") or row("Trust all and continue") or row("Use existing model") or row("Ask Codex"),
        "Codex launch",
    )
    if row("Conversation recovery"):
        keys("y")
    ready_since = None

    def startup_ready():
        nonlocal ready_since
        trust = row("Trust all and continue")
        existing = row("Use existing model")
        if existing:
            if re.search(r"[›>]\s+2\. Use existing model", existing):
                keys("Enter")
            else:
                keys("Down")
        elif trust:
            if re.search(r"[›>]\s+2\. Trust all and continue", trust):
                keys("Enter")
            else:
                keys("Down")
        elif row("Ask Codex"):
            ready_since = ready_since or time.monotonic()
            return time.monotonic() - ready_since > 1.5
        ready_since = None
        return False

    wait(startup_ready, "Codex startup")

    def record():
        return next(iter(json.loads(run(harbor, "sessions", "--json", "--full", "--all"))), {})

    wait(lambda: record().get("process_group"), "Harbor recorded the running Codex")
    started = record()
    assert started.get("codex_server_pid"), "eligible launch did not start its own App Server"
    if joined:
        assert started["codex_connection"] == "caller", "not a signed-in Magpie connection"
    def status():
        agents = json.loads(run(wrapper, "agent", "list"))["result"]["agents"]
        return next((agent.get("agent_status") for agent in agents if agent.get("pane_id") == started["herdr_pane"]), "unknown")

    def turn(marker):
        keys("-l", marker)
        see(marker)
        keys("Enter")
        wait(lambda: any(entry[0] == marker for entry in provider.turns), marker)

    def choose_backup():
        keys("C-b", "a")
        wait(lambda: row("Search sessions") or row("b@lab"), "Harbor popup")
        if not row("b@lab"):
            keys("a")
        see("b@lab")
        click("b@lab")
        keys("s")
        see("Waiting to change login")
        assert login_is("a"), "login changed during active turn"

    turn("AH_ACCOUNT_FIRST")
    wait(lambda: status() == "working", "Herdr Working while provider holds the turn")
    choose_backup()
    sizes = ((160, 45), (100, 30), (80, 24), (60, 24))
    for width, height in sizes:
        resize(width, height)
        see("Waiting to change login")
        see("Cancel")
        save(f"{args.live_switch}-waiting", width)
    keys("Escape")
    resize(160, 45)
    see("b@lab")
    assert login_is("a")
    keys("o")
    see("Log out locally")
    keys("y")
    see("Waiting to change login")
    assert login_is("a"), "local logout changed login during an active turn"
    keys("Escape")
    see("b@lab")
    assert login_is("a"), "cancelling local logout changed the login"
    keys("s")
    see("Waiting to change login")
    provider.release_turn.set()
    see("Saved login: b@lab.test")
    see("Selected login verified in this window")
    assert login_is("b")
    for width, height in sizes:
        resize(width, height)
        see("Saved login: b@lab.test")
        see("Back to accounts")
        save(f"{args.live_switch}-switched", width)
    resize(160, 45)
    keys("Escape")
    see("b@lab.test")
    keys("q")
    if row("Search sessions"):
        keys("q")
    wait(lambda: not row("Harbor · Accounts") and not row("Search sessions"), "return to the same Codex window")
    see(ANSWER)
    wait(lambda: status() in ("idle", "done"), "Herdr finished")
    conversation = record().get("codex_session_id")
    turn("AH_ACCOUNT_SECOND")
    wait(lambda: status() in ("idle", "done"), "second turn completed")
    after = record()
    for field in ("id", "herdr_pane", "process_group", "codex_server_pid"):
        assert after[field] == started[field], f"{field} changed during live switch"
    assert conversation and after.get("codex_session_id") == conversation, "Codex changed its Conversation"
    first, second = provider.turns[:2]
    assert first[2] == second[2], "switch changed the model"
    assert (first[1], second[1]) == (("provider", "provider") if joined else ("a", "b")), provider.turns
    if joined:
        assert "b" in provider.quota_calls, "running server did not use B for official quota"
    keys("C-b", "a")
    wait(lambda: row("Search sessions") or row("b@lab"), "Harbor popup for local logout")
    if not row("b@lab"):
        keys("a")
    wait(lambda: active_mark in row("b@lab"), "B current before local logout")
    keys("o")
    see("Log out locally")
    keys("y")
    see("Saved login: Not signed in")
    see("Live sign-out was not verified")
    assert login_is(None)
    logged_out = record()
    for field in ("id", "herdr_pane", "process_group", "codex_server_pid", "codex_session_id"):
        assert logged_out[field] == after[field], f"{field} changed during local logout"
    save(f"{args.live_switch}-logged-out", 160)
    print(f"PASS {args.live_switch}: Working → cancel → wait → B, same window, verified requests: {root}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for dependency in ("binary", "herdr", "codex"):
        parser.add_argument(f"--{dependency}", required=True)
    parser.add_argument("--no-color", action="store_true")
    parser.add_argument("--ascii", action="store_true")
    parser.add_argument("--output", default="", help="Optional directory to save sanitized ANSI frames")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--renewal", action="store_true", help="real official Codex renewal against a loopback token endpoint")
    mode.add_argument("--live-switch", choices=("native", "magpie"))
    mode.add_argument("--saved-only", action="store_true", help="exercise native saved-login removal at four popup sizes")
    parser.add_argument("--magpie", help="native Magpie caller-only candidate for --live-switch magpie or --renewal")
    args = parser.parse_args()
    if args.live_switch == "magpie" and not args.magpie:
        parser.error("--live-switch magpie requires --magpie")
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Discovery) as server:
        server.observed, server.events, server.turns, server.quota_calls = [], [], [], []
        server.renewal, server.renewals = args.renewal, []
        server.saved_only = args.saved_only
        server.revoked_workspace, server.revocations = None, []
        server.quota_pause = None
        server.quota_timeout = False
        server.quota_transport_failure = False
        server.refresh_grants = {label: f"fixture-renew-{label}" for label in ("a", "b")}
        server.release_turn = threading.Event()
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            main(args, server)
        finally:
            server.shutdown()
