#!/usr/bin/env python3
"""Isolated Herdr 0.9.5 / tmux 4-size popup + local Race Web acceptance."""

from __future__ import annotations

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
import threading
import time
import urllib.parse
import urllib.request

from popup_harness import (
    OUTER_SIZES,
    PopupWorkspace,
    make_canonical_tempdir,
     str_cells,
    verify_native_binary,
)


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


MOCK_MODELS = [
    {"id": "auto/coding", "owned_by": "magpie", "magpie_label": "Coding · routing group"},
    {"id": "aihub/gpt-6.2-sol", "owned_by": "aihub", "supports_responses_lite": True},
    {"id": "aihub/gpt-6.1-codex", "owned_by": "aihub", "magpie_label": "GPT-6.1 Codex · fast coding specialist"},
    {"id": "aihub/o5-mini", "owned_by": "aihub", "magpie_label": "O5 Mini · compact reasoning model"},
    {"id": "anthropic/claude-sonnet", "owned_by": "anthropic", "magpie_label": "Claude Sonnet · balanced writing and code"},
    {"id": "anthropic/claude-opus", "owned_by": "anthropic", "magpie_label": "Claude Opus · deep synthesis"},
    {"id": "anthropic/claude-haiku", "owned_by": "anthropic", "magpie_label": "Claude Haiku · low latency"},
    {"id": "google/gemini-4-neon", "owned_by": "google", "magpie_label": "Gemini 4 Neon · multimodal long-context"},
    {"id": "google/gemini-4-flash", "owned_by": "google", "magpie_label": "Gemini 4 Flash · high throughput"},
]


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
                body = json.dumps({"data": MOCK_MODELS}).encode()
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
    assert len(cat["models"]) == len(MOCK_MODELS), cat

    # Start a free-mixed run: (Candy + Pelican SVG + Fingerprint + Custom)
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


def assert_narrow_popup_scroll_rail(screen: str, outer_cols: int) -> None:
    """Verify popup renders a scroll rail and keeps a 1-cell breathing gap before it on narrow (<90 col) popups."""
    lines = screen.splitlines()
    top_idx = -1
    for idx, ln in enumerate(lines):
        if "┌popup" in ln:
            top_idx = idx
            break
    assert top_idx >= 0, f"missing popup frame at {outer_cols} cols:\n{screen}"

    thumb_cols: set[int] = set()
    popup_rows: list[str] = []
    for ln in lines[top_idx + 1 :]:
        if "└─" in ln and "┘" in ln:
            break
        popup_rows.append(ln)
        pos = ln.rfind("█")
        if pos >= 0:
            thumb_cols.add(str_cells(ln[:pos]))

    assert thumb_cols, f"expected active scroll rail thumb '█' in narrow popup at {outer_cols} cols:\n{screen}"
    rail_col = max(thumb_cols)

    for ln in popup_rows:
        # Locate character at rail_col in cell coordinates
        cells = 0
        prev_ch = ""
        for ch in ln:
            if cells == rail_col:
                if ch in ("█", "│") and ("/" in ln or "Efforts:" in ln):
                    assert prev_ch == " ", (
                        f"outer_cols={outer_cols}: row touched scroll rail without 1-cell gap: {ln!r}"
                    )
                break
            prev_ch = ch
            cells += str_cells(ch)


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True, help="Candidate agent-harbor native binary")
    p.add_argument("--herdr", required=True, help="Bundled native herdr 0.9.5 binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI frames")
    p.add_argument("--no-color", action="store_true", help="Run with NO_COLOR=1")
    args = p.parse_args()

    binary = verify_native_binary(args.binary, "agent-harbor")
    herdr = verify_native_binary(args.herdr, "herdr")
    codex = verify_native_binary(args.codex, "codex")

    magpie_srv = start_mock_magpie()
    trace_srv = start_mock_modeltrace()
    magpie_url = f"http://127.0.0.1:{magpie_srv.server_address[1]}"
    trace_url = f"http://127.0.0.1:{trace_srv.server_address[1]}"

    root = make_canonical_tempdir("harbor-race-popup-", "/tmp")
    out_dir = pathlib.Path(args.output).resolve() if args.output else None

    opened_log = root / "opened-urls.log"
    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "COLORTERM": "truecolor",
        "LANG": "en_US.UTF-8",
        "SHELL": "/bin/sh",
        "AGENT_HARBOR_MODELTRACE_URL": trace_url,
    }
    if args.no_color:
        env["NO_COLOR"] = "1"
        env.pop("COLORTERM", None)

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
    (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n", encoding="utf-8")

    bin_dir = root / "bin"
    bin_dir.mkdir(mode=0o700)
    harbor_bin = bin_dir / "agent-harbor"
    herdr_bin = bin_dir / "herdr"
    codex_bin = bin_dir / "codex"
    shutil.copy2(binary, harbor_bin)
    shutil.copy2(herdr, herdr_bin)
    shutil.copy2(codex, codex_bin)
    # Isolated browser opener stub so tests never open a real desktop browser window.
    opener_script = f"#!/bin/sh\nprintf '%s\\n' \"$1\" >> {shlex.quote(str(opened_log))}\n"
    for opener_name in ("open", "xdg-open"):
        op = bin_dir / opener_name
        op.write_text(opener_script, encoding="utf-8")
        op.chmod(0o700)
    for exe in (harbor_bin, herdr_bin, codex_bin):
        exe.chmod(0o700)

    bridge_home = root / "harbor"
    env["PATH"] = f"{bin_dir}:{env['PATH']}"
    env["AGENT_HARBOR_HERDR_BIN"] = str(herdr_bin)
    env["AGENT_HARBOR_BRIDGE_HOME"] = str(bridge_home)

    ws = PopupWorkspace(
        root=root,
        env=env,
        harbor_bin=harbor_bin,
        herdr_bin=herdr_bin,
        bridge_home=bridge_home,
        out_dir=out_dir,
        cwd=project,
    )

    try:
        bind_res = ws.run([harbor_bin, "magpie", "bind", "--address", magpie_url])
        assert "Magpie instance recorded" in bind_res.stdout, bind_res.stdout + bind_res.stderr

        ws.launch(cols=160, rows=45)

        # 1. Outer 160x45: Connections -> o Models -> Keyboard help scroll -> search -> Enter launches Race Web
        ws.keys("C-b", "a")
        ws.wait("Search sessions")
        ws.keys("m")
        ws.wait_for(
            lambda s: "Connections" in s and "Models" in s and "Manage selected providers" in s,
            "160x45 Connections with Models action",
        )
        ws.keys("o")
        ws.wait_for(
            lambda s: "Models ·" in s and "gpt-6.2-sol" in s and "aihub/gpt-6.2-sol" not in s and "Race (Web)" in s,
            "160x45 Models catalog",
        )
        ws.snapshot("race-models", 160)

        # Verify secondaryDocument Keyboard help viewport scrolling round-trip
        ws.keys("?")
        ws.wait_for(
            lambda s: "Keyboard help" in s and "Page actions" in s,
            "160x45 Models Keyboard help top",
        )
        ws.keys("PageDown")
        ws.wait_for(
            lambda s: "Keyboard help" in s and "Models & Race Web" in s,
            "160x45 Models Keyboard help scrolled to Models & Race Web",
        )
        ws.snapshot("race-models-help", 160)
        ws.keys("Escape")
        ws.wait_for(lambda s: "Models ·" in s and "Race (Web)" in s, "160x45 return from Help")

        # Search filter + arrow selection while search stays focused + layered Enter -> launches Race Web
        ws.keys("/")
        ws.keys("-l", "gpt")
        ws.wait_for(
            lambda s: "aihub/gpt-6.1-codex" in s and "aihub/gpt-6.2-sol" in s and "anthropic/claude-sonnet" not in s,
            "160x45 Models search filter",
        )
        ws.keys("Down")  # move cursor to aihub/gpt-6.2-sol while keeping search focused
        ws.wait_for(
            lambda s: "aihub/gpt-6.2-sol" in s and "Efforts: low" in s and "Type search" in s,
            "160x45 Models search-focused Down arrow",
        )
        ws.keys("Enter")  # blur search
        ws.keys("Enter")  # open Race (Web)
        ws.wait_for(lambda s: "Opened Model Race in browser" in s, "160x45 Race Web opened")
        ws.snapshot("race-models-opened", 160)

        # Layered Esc clears filter first while staying on Models, then top-right Back returns to Connections
        ws.keys("Escape")
        ws.wait_for(
            lambda s: "Models ·" in s and "claude-sonnet" in s,
            "160x45 Esc clears filter",
        )
        ws.click_header_glyph("<" if args.no_color and os.environ.get("AGENT_HARBOR_ASCII") == "1" else "←")
        ws.wait_for(lambda s: "Connections" in s and "Manage selected providers" in s, "160x45 header Back to Connections")

        assert opened_log.exists(), "stub browser opener was not invoked"
        opened_urls = [line.strip() for line in opened_log.read_text(encoding="utf-8").splitlines() if line.strip()]
        assert len(opened_urls) >= 1, opened_urls

        # Close popup and verify background Race Web daemon stays alive and serves free-mixing API!
        ws.keys("q")
        time.sleep(0.3)
        verify_race_web_via_redirect(opened_urls[-1])

        # 2. Verify Models catalog & narrow viewport scrolling cleanly across 100x30, 80x24, 60x24
        for cols, rows in OUTER_SIZES[1:]:
            ws.resize(cols, rows)
            ws.keys("C-b", "a")
            ws.wait("Sessions")
            ws.keys("m")
            ws.wait("Connections")
            ws.keys("o")
            top_screen = ws.wait_for(
                lambda s: "Models" in s and "gpt-6.2-sol" in s and "Race (Web)" in s,
                f"{cols}x{rows} Models top",
            )
            if not args.no_color:
                assert_narrow_popup_scroll_rail(top_screen, cols)
            ws.snapshot("race-models", cols)

            # Scroll down through grouped items via shared list viewport to the last group
            ws.keys(*(["Down"] * 8))
            scrolled_screen = ws.wait_for(
                lambda s: "gemini-4-flash" in s and "Race (Web)" in s,
                f"{cols}x{rows} Models scrolled to bottom",
            )
            if not args.no_color:
                assert_narrow_popup_scroll_rail(scrolled_screen, cols)
            ws.snapshot("race-models-scrolled", cols)

            # Verify secondaryDocument Keyboard help also scrolls cleanly on narrow 60x24
            if cols == 60:
                ws.keys("?")
                ws.wait("Keyboard help")
                ws.keys("PageDown", "PageDown")
                ws.snapshot("race-models-help", cols)
                ws.keys("Escape")
                ws.wait("Models")

            ws.keys("q")
            time.sleep(0.25)

        stop_res = ws.run([harbor_bin, "race", "stop"])
        assert "Stopped Harbor Race Web" in stop_res.stdout, stop_res.stdout + stop_res.stderr

        print("PASS: model_race_popup verified across 160x45, 100x30, 80x24, 60x24 + Race Web API")
    finally:
        try:
            ws.run([harbor_bin, "race", "stop"], check=False, timeout=10.0)
        except Exception:
            pass
        try:
            ws.close()
        finally:
            magpie_srv.shutdown()
            trace_srv.shutdown()
            shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
