#!/usr/bin/env python3
"""Isolated Herdr 0.9.5 / tmux 4-size popup + local Race Web acceptance."""

import argparse
import http.cookiejar
import http.server
import json
import os
import pathlib
import re
import shlex
import shutil
import stat
import subprocess
import tempfile
import threading
import time
import urllib.parse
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


def is_native_binary(path: pathlib.Path) -> bool:
    return path.is_file() and path.read_bytes()[:4] in NATIVE_MAGICS


def start_mock_modeltrace():
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path == "/api/challenges":
                body = json.dumps({
                    "challenges": [
                        {"prompt": "Probe 1: list 3 colors", "expected_count": 3},
                        {"prompt": "Probe 2: list 3 cities", "expected_count": 3},
                        {"prompt": "Probe 3: list 3 rivers", "expected_count": 3},
                    ]
                }).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            self.send_response(404)
            self.end_headers()

        def do_POST(self):
            length = int(self.headers.get("Content-Length", "0"))
            _ = self.rfile.read(length)
            if self.path == "/api/analyze":
                body = json.dumps({
                    "decision": "accept",
                    "accepted_model": "gpt-6.2-sol",
                    "accepted_model_name": "GPT-6.2 Sol",
                    "used_outputs": 3,
                    "bank": {"model_count": 12},
                }).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            self.send_response(404)
            self.end_headers()

        def log_message(self, *args):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def start_mock_magpie():
    srv_holder = {}
    state = {"lock": threading.Lock(), "routes": {}}

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            parsed = urllib.parse.urlparse(self.path)
            if parsed.path in ("/", "/api/hello"):
                body = json.dumps({
                    "name": "magpie",
                    "version": "0.1.4786-harbor-dev",
                    "pid": os.getpid(),
                    "serves": srv_holder["url"],
                    "antigravity_isolation": True,
                    "codex_caller_only": True,
                }).encode()
            elif parsed.path == "/v1/codex/models":
                body = json.dumps({
                    "models": [
                        {
                            "slug": "aihub/gpt-6.2-sol",
                            "description": "Balanced reasoning model via magpie",
                            "default_reasoning_level": "medium",
                            "supported_reasoning_levels": [
                                {"effort": "low", "description": "Fast responses"},
                                {"effort": "medium", "description": "Balanced depth"},
                                {"effort": "high", "description": "Greater reasoning depth"},
                            ],
                        }
                    ]
                }).encode()
            elif parsed.path == "/v1/models":
                body = json.dumps({
                    "data": [
                        {"id": "auto/coding", "owned_by": "magpie", "magpie_label": "Coding · routing group"},
                        {"id": "aihub/gpt-6.2-sol", "owned_by": "aihub", "supports_responses_lite": True},
                        {"id": "anthropic/claude-sonnet", "owned_by": "anthropic", "magpie_label": "Claude Sonnet · anthropic"},
                    ]
                }).encode()
            elif parsed.path == "/v1/magpie/route":
                qs = urllib.parse.parse_qs(parsed.query)
                sess = (qs.get("session") or [""])[0]
                with state["lock"]:
                    route = state["routes"].get(sess)
                body = json.dumps({"session": sess, "route": route}).encode()
            else:
                self.send_response(404)
                self.end_headers()
                return
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_POST(self):
            if self.path != "/v1/responses":
                self.send_response(404)
                self.end_headers()
                return
            length = int(self.headers.get("Content-Length", "0"))
            payload = json.loads(self.rfile.read(length).decode("utf-8"))
            model = payload.get("model", "")
            prompt = payload.get("input", "")
            effort = (payload.get("reasoning") or {}).get("effort", "")
            sess = self.headers.get("X-Magpie-Session", "")

            with state["lock"]:
                state["routes"][sess] = {
                    "asked": model,
                    "done": True,
                    "model": model,
                    "effort": effort,
                    "served": model,
                    "tries": [{"model": model, "status": 200}],
                }

            if "苹果糖" in prompt:
                chunks = [f"方案（{effort or 'default'}）：至少准备取 17 颗糖。"]
            elif "pelican" in prompt.lower():
                chunks = [
                    '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 120">',
                    '<circle cx="60" cy="90" r="20" fill="none" stroke="black"/>',
                    '<circle cx="140" cy="90" r="20" fill="none" stroke="black"/>',
                    "</svg>",
                ]
            else:
                chunks = [f"custom-ok:{prompt[:16]}"]

            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-cache")
            self.end_headers()

            full_text = ""
            for ch in chunks:
                full_text += ch
                ev = json.dumps({"type": "response.output_text.delta", "delta": ch})
                self.wfile.write(f"data: {ev}\n\n".encode("utf-8"))
                self.wfile.flush()
            done = json.dumps({
                "type": "response.completed",
                "response": {
                    "status": "completed",
                    "output": [{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": full_text}]}],
                },
            })
            self.wfile.write(f"data: {done}\n\n".encode("utf-8"))
            self.wfile.flush()

        def log_message(self, *args):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    srv_holder["url"] = f"http://127.0.0.1:{srv.server_address[1]}"
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def find_owned_socket(root: pathlib.Path):
    for sock in root.rglob("*.sock"):
        if sock.name == "tmux.sock":
            continue
        try:
            st = sock.stat()
            return sock, (st.st_dev, st.st_ino)
        except OSError:
            continue
    return None, None


def verify_race_web_via_redirect(redirect_file_url: str):
    parsed = urllib.parse.urlparse(redirect_file_url)
    assert parsed.scheme == "file", f"expected file:// redirect, got {redirect_file_url}"
    redirect_path = pathlib.Path(urllib.parse.unquote(parsed.path))
    mode = stat.S_IMODE(redirect_path.stat().st_mode)
    assert mode == 0o600, f"expected 0600 redirect file, got {oct(mode)}"

    html_doc = redirect_path.read_text(encoding="utf-8")
    m = re.search(r'url=([^"]+)"', html_doc)
    assert m, f"missing redirect URL in {html_doc!r}"
    auth_url = m.group(1).replace("&amp;", "&")
    assert "/auth?" in auth_url and "k=" in auth_url, auth_url

    jar = http.cookiejar.CookieJar()
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

    # Follow /auth -> sets HttpOnly cookie and serves index.html
    with opener.open(auth_url, timeout=5) as resp:
        index_html = resp.read().decode("utf-8")
        assert resp.status == 200 and "Model Race" in index_html, resp.status
        assert "k=" not in resp.geturl(), f"token leaked into final URL: {resp.geturl()}"
        base = f"{urllib.parse.urlparse(resp.geturl()).scheme}://{urllib.parse.urlparse(resp.geturl()).netloc}"

    def api_json(path, method="GET", body=None):
        data = json.dumps(body).encode("utf-8") if body is not None else None
        headers = {"X-Harbor-Race": "1"} if method != "GET" else {}
        if data is not None:
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
        with opener.open(req, timeout=8) as r:
            return json.loads(r.read().decode("utf-8"))

    presets = api_json("/api/presets")
    assert presets["modeltrace"]["reachable"] is True, presets
    instances = api_json("/api/instances")["instances"]
    verified = [i for i in instances if i["health"] == "verified"]
    assert len(verified) == 1, instances
    inst_id = verified[0]["id"]
    cat = api_json(f"/api/instances/{urllib.parse.quote(inst_id)}/catalog")
    assert len(cat["models"]) == 3, cat

    # Start a free-mixed run: 1 model x (Candy + Pelican SVG + Fingerprint + Custom)
    started = api_json(
        f"/api/instances/{urllib.parse.quote(inst_id)}/runs",
        method="POST",
        body={
            "identity": cat["identity"],
            "slots": [
                {"model": "aihub/gpt-6.2-sol", "effort": "low", "mode": "candy", "number": 1},
                {"model": "aihub/gpt-6.2-sol", "effort": "low", "mode": "pelican", "max_output_tokens": 8192, "number": 2},
                {"model": "aihub/gpt-6.2-sol", "mode": "fingerprint", "number": 3},
                {"model": "anthropic/claude-sonnet", "mode": "custom", "prompt": "Say hello custom", "number": 4},
            ],
        },
    )
    run_id = started["run_id"]
    deadline = time.time() + 10.0
    final_run = None
    while time.time() < deadline:
        runs = api_json(f"/api/instances/{urllib.parse.quote(inst_id)}/runs")["runs"]
        for r in runs:
            if r["id"] == run_id and not r["active"]:
                final_run = r
                break
        if final_run:
            break
        time.sleep(0.1)
    assert final_run is not None, "Race Web run did not complete"
    assert final_run["mode"] == "mixed", final_run
    assert final_run["results"][0]["state"] == "completed" and "17" in final_run["results"][0]["output"], final_run["results"][0]
    assert final_run["results"][1]["state"] == "completed" and final_run["results"][1]["svg_data_url"].startswith("data:image/svg+xml;base64,"), final_run["results"][1]
    assert final_run["results"][2]["state"] == "completed" and final_run["results"][2]["fingerprint"] == "Likely GPT-6.2 Sol", final_run["results"][2]
    assert final_run["results"][3]["state"] == "completed" and "custom-ok:Say hello" in final_run["results"][3]["output"], final_run["results"][3]


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True, help="Candidate agent-harbor native binary")
    p.add_argument("--herdr", required=True, help="Bundled native herdr 0.9.5 binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI frames")
    args = p.parse_args()

    binary = pathlib.Path(args.binary).resolve(strict=True)
    herdr = pathlib.Path(args.herdr).resolve(strict=True)
    codex = pathlib.Path(args.codex).resolve(strict=True)
    assert is_native_binary(binary), f"binary must be native Mach-O/ELF: {binary}"
    assert is_native_binary(herdr), f"herdr must be native Mach-O/ELF: {herdr}"
    assert is_native_binary(codex), f"codex must be native Mach-O/ELF: {codex}"

    tmux_bin = shutil.which("tmux")
    assert tmux_bin, "tmux is required"

    magpie_srv = start_mock_magpie()
    trace_srv = start_mock_modeltrace()
    magpie_url = f"http://127.0.0.1:{magpie_srv.server_address[1]}"
    trace_url = f"http://127.0.0.1:{trace_srv.server_address[1]}"

    root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-race-popup-", dir="/private/tmp")).resolve()
    out_dir = pathlib.Path(args.output).resolve() if args.output else None
    if out_dir:
        out_dir.mkdir(parents=True, exist_ok=True)

    opened_log = root / "opened-urls.log"
    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "COLORTERM": "truecolor",
        "LANG": "en_US.UTF-8",
        "SHELL": "/bin/sh",
        "AGENT_HARBOR_MODELTRACE_URL": trace_url,
    }
    for key, leaf in [
        ("HOME", "home"),
        ("XDG_CONFIG_HOME", "config"),
        ("XDG_DATA_HOME", "data"),
        ("XDG_STATE_HOME", "state"),
        ("XDG_CACHE_HOME", "cache"),
        ("XDG_RUNTIME_DIR", "runtime"),
        ("TMPDIR", "tmp"),
        ("CODEX_HOME", "codex"),
        ("CODEX_SQLITE_HOME", "sqlite"),
    ]:
        d = root / leaf
        d.mkdir(mode=0o700)
        env[key] = str(d)

    project = root / "workspace-race"
    project.mkdir(mode=0o700)
    (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n")

    bin_dir = root / "bin"
    bin_dir.mkdir(mode=0o700)
    shutil.copy2(binary, bin_dir / "agent-harbor")
    shutil.copy2(herdr, bin_dir / "herdr")
    shutil.copy2(codex, bin_dir / "codex")
    # Isolated browser opener stub so tests never open a real desktop browser window.
    opener_script = f"#!/bin/sh\nprintf '%s\\n' \"$1\" >> {shlex.quote(str(opened_log))}\n"
    for opener_name in ("open", "xdg-open"):
        op = bin_dir / opener_name
        op.write_text(opener_script)
        op.chmod(0o700)
    for name in ("agent-harbor", "herdr", "codex"):
        (bin_dir / name).chmod(0o700)

    env["PATH"] = f"{bin_dir}:{env['PATH']}"
    env["AGENT_HARBOR_HERDR_BIN"] = str(bin_dir / "herdr")
    env["AGENT_HARBOR_BRIDGE_HOME"] = str(root / "harbor")

    tmux_sock = root / "tmux.sock"
    recorded_sock = (None, None)

    def run(cmd, check=True):
        return subprocess.run(list(map(str, cmd)), env=env, cwd=project, text=True, capture_output=True, check=check)

    def tm(*args):
        return run([tmux_bin, "-f", "/dev/null", "-S", str(tmux_sock), *args]).stdout

    def capture(ansi_mode=False):
        flags = ["-ep"] if ansi_mode else ["-p"]
        return tm("capture-pane", *flags, "-t", "race:0.0")

    def wait(pred_or_str, timeout=20.0, label=""):
        end = time.time() + timeout
        while time.time() < end:
            out = capture()
            ok = pred_or_str(out) if callable(pred_or_str) else (pred_or_str in out)
            if ok:
                return out
            time.sleep(0.15)
        raise RuntimeError(f"Timed out waiting for {label or pred_or_str!r}:\n{capture()}")

    def keys(*items):
        if items and items[0] == "-l":
            tm("send-keys", "-t", "race:0.0", *items)
            time.sleep(0.18)
            return
        for k in items:
            tm("send-keys", "-t", "race:0.0", k)
            time.sleep(0.24 if k in ("Escape", "Enter", "Tab") else 0.14)

    def snapshot(name, cols):
        if not out_dir:
            return
        raw = capture(ansi_mode=True).replace(str(root), "/fixture")
        (out_dir / f"{name}-{cols}.ansi").write_text(raw)

    try:
        bind_res = run([bin_dir / "agent-harbor", "magpie", "bind", "--address", magpie_url])
        assert "Magpie instance recorded" in bind_res.stdout, bind_res.stdout + bind_res.stderr

        launcher = root / "launch.sh"
        launcher.write_text(
            "#!/bin/sh\n"
            + "".join(f"export {k}={shlex.quote(v)}\n" for k, v in env.items())
            + f"cd {shlex.quote(str(project))}\n"
            + "agent-harbor\nprintf 'exit %s\\n' \"$?\"\nexec /bin/sh\n"
        )
        launcher.chmod(0o700)

        tm("new-session", "-d", "-s", "race", "-x", "160", "-y", "45", str(launcher))
        wait(lambda s: "Harbor ^B a" in s or "⚓ F2" in s or ("spaces" in s and "agents" in s), label="Herdr workspace bar")
        recorded_sock = find_owned_socket(root)
        assert recorded_sock[0] is not None, "Expected fixture-owned Herdr socket inside root"

        # 1. Outer 160x45: Connections -> o Models -> search -> Enter launches Race Web
        keys("C-b", "a")
        wait("Search sessions", label="160x45 Sessions")
        keys("m")
        wait(lambda s: "Connections" in s and "Models" in s and "Manage selected providers" in s, label="160x45 Connections with Models action")
        keys("o")
        wait(lambda s: "Models ·" in s and "aihub/gpt-6.2-sol" in s and "Race (Web)" in s, label="160x45 Models catalog")
        snapshot("race-models", 160)

        keys("/")
        keys("-l", "gpt")
        wait(lambda s: "aihub/gpt-6.2-sol" in s and "Efforts: low" in s, label="160x45 Models search filter")
        keys("Enter")  # blur search
        keys("Enter")  # open Race (Web)
        wait(lambda s: "Opened Model Race in browser" in s, label="160x45 Race Web opened")
        snapshot("race-models-opened", 160)

        assert opened_log.exists(), "stub browser opener was not invoked"
        opened_urls = [line.strip() for line in opened_log.read_text().splitlines() if line.strip()]
        assert len(opened_urls) >= 1, opened_urls

        # Close popup and verify background Race Web daemon stays alive and serves free-mixing API!
        keys("q")
        time.sleep(0.3)
        verify_race_web_via_redirect(opened_urls[-1])

        # 2. Verify Models catalog renders cleanly across 100x30, 80x24, 60x24
        for cols, rows in [(100, 30), (80, 24), (60, 24)]:
            tm("resize-window", "-t", "race:0", "-x", str(cols), "-y", str(rows))
            time.sleep(0.35)
            keys("C-b", "a")
            wait("Sessions", label=f"{cols}x{rows} Sessions")
            keys("m")
            wait("Connections", label=f"{cols}x{rows} Connections")
            keys("o")
            wait(lambda s: "Models" in s and "aihub/gpt-6.2-sol" in s and "Race (Web)" in s, label=f"{cols}x{rows} Models")
            snapshot("race-models", cols)
            keys("q")
            time.sleep(0.25)

        stop_res = run([bin_dir / "agent-harbor", "race", "stop"])
        assert "Stopped Harbor Race Web" in stop_res.stdout, stop_res.stdout + stop_res.stderr

        print("PASS: model_race_popup verified across 160x45, 100x30, 80x24, 60x24 + Race Web API")
    finally:
        run([bin_dir / "agent-harbor", "race", "stop"], check=False)
        sock_path, sock_id = recorded_sock
        if sock_path and sock_path.exists():
            try:
                cur_st = sock_path.stat()
                if (cur_st.st_dev, cur_st.st_ino) == sock_id and str(sock_path).startswith(str(root)):
                    run([bin_dir / "agent-harbor", "stop"], check=False)
            except OSError:
                pass
        run([tmux_bin, "-f", "/dev/null", "-S", str(tmux_sock), "kill-server"], check=False)
        magpie_srv.shutdown()
        trace_srv.shutdown()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
