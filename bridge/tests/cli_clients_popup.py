#!/usr/bin/env python3
"""Isolated Herdr/tmux popup acceptance for Settings -> CLI clients across 4 sizes."""

from __future__ import annotations

import argparse
import http.server
import json
import pathlib
import shlex
import shutil
import subprocess
import threading
import time

from popup_harness import (
    OUTER_SIZES,
    PopupWorkspace,
    make_canonical_tempdir,
    str_cells,
    verify_native_binary,
)


def parse_args():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True, help="Candidate agent-harbor executable")
    p.add_argument("--herdr", required=True, help="Native herdr companion binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI captures")
    p.add_argument("--no-color", action="store_true")
    p.add_argument("--ascii", action="store_true")
    return p.parse_args()


def start_mock_release_server():
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path == "/codex/channels/latest":
                body = b'{"version":"0.999.0"}'
            elif self.path == "/claude/latest":
                body = b"2.1.331\n"
            elif self.path == "/pi/releases/latest":
                body = b'{"version":"1.6.0"}'
            else:
                body = b'{"version":"9.9.9"}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def popup_inner_region(screen: str) -> tuple[int, int, int, list[str]]:
    """Return (inner_x_cells, inner_y_row, inner_cols, inner_lines) for the active Herdr popup."""
    lines = screen.splitlines()
    for idx, line in enumerate(lines):
        pos = line.find("┌popup")
        if pos < 0:
            continue
        end = line.find("┐", pos + 1)
        if end <= pos:
            continue
        inner_lines: list[str] = []
        for row_line in lines[idx + 1 :]:
            if pos < len(row_line) and row_line[pos] == "└":
                break
            seg = row_line[pos + 1 : end] if end <= len(row_line) else row_line[pos + 1 :]
            inner_lines.append(seg)
        inner_cols = str_cells(line[pos + 1 : end])
        inner_x = str_cells(line[: pos + 1])
        return inner_x, idx + 1, inner_cols, inner_lines
    return 0, 0, max((str_cells(ln) for ln in lines), default=0), lines


def click_inner_text(ws: PopupWorkspace, needle: str) -> None:
    """Send an SGR left mouse click targeting the first occurrence of needle inside the popup."""
    screen = ws.capture()
    inner_x, inner_y, _, inner_lines = popup_inner_region(screen)
    for rel_y, line in enumerate(inner_lines):
        pos = line.find(needle)
        if pos >= 0:
            col_1based = inner_x + str_cells(line[:pos]) + 1
            row_1based = inner_y + rel_y + 1
            ws.tm(
                "send-keys",
                "-t",
                "app:0.0",
                "-l",
                f"\x1b[<0;{col_1based};{row_1based}M\x1b[<0;{col_1based};{row_1based}m",
            )
            time.sleep(0.3)
            return
    raise AssertionError(f"text {needle!r} not found inside popup:\n{screen}")


def focus_settings_cli_clients(ws: PopupWorkspace) -> str:
    """Step Down in Settings until the CLI clients row is focused."""
    for _ in range(12):
        screen = ws.capture()
        if "Manage CLI clients" in screen or "> CLI clients" in screen:
            return screen
        ws.keys("Down")
    return ws.wait("Manage CLI clients")


def main():
    a = parse_args()
    binary = verify_native_binary(a.binary, "--binary")
    herdr = verify_native_binary(a.herdr, "--herdr")
    codex = verify_native_binary(a.codex, "--codex")

    srv = start_mock_release_server()
    base_url = f"http://127.0.0.1:{srv.server_address[1]}"

    root = make_canonical_tempdir("harbor-cli-popup-", "/tmp")
    out_dir = pathlib.Path(a.output).resolve() if a.output else None

    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "PS1": "$ ",
        "LANG": "en_US.UTF-8",
        "COLORTERM": "truecolor",
        "AGENT_HARBOR_CODEX_RELEASE_BASE": base_url + "/codex",
        "AGENT_HARBOR_CLAUDE_CDN_BASE": base_url + "/claude",
        "AGENT_HARBOR_PI_RELEASE_BASE": base_url + "/pi",
        "AGENT_HARBOR_NPM_REGISTRY_BASE": base_url + "/npm",
    }
    if a.no_color:
        env["NO_COLOR"] = "1"
    if a.ascii:
        env["AGENT_HARBOR_ASCII"] = "1"

    for key, leaf in [
        ("HOME", "home"),
        ("XDG_CONFIG_HOME", "config"),
        ("XDG_DATA_HOME", "data"),
        ("XDG_STATE_HOME", "state"),
        ("XDG_CACHE_HOME", "cache"),
        ("XDG_RUNTIME_DIR", "runtime"),
        ("TMPDIR", "tmp"),
        ("TMUX_TMPDIR", "tmux-tmp"),
        ("CODEX_HOME", "codex"),
        ("CODEX_SQLITE_HOME", "sqlite"),
    ]:
        (root / leaf).mkdir(mode=0o700)
        env[key] = str(root / leaf)

    (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n", encoding="utf-8")
    bin_dir = root / "bin"
    bin_dir.mkdir(mode=0o700)
    harbor_bin = bin_dir / "agent-harbor"
    herdr_bin = bin_dir / "herdr"
    codex_bin = bin_dir / "codex"
    shutil.copy2(binary, harbor_bin)
    shutil.copy2(herdr, herdr_bin)
    shutil.copy2(codex, codex_bin)

    # Synthetic Claude CLI supporting --version and self-update (>2.5s quiet period to verify liveness).
    fail_flag = root / "fail-claude-update"
    (bin_dir / "claude").write_text(
        "#!/bin/sh\n"
        'if [ "$1" = "update" ]; then\n'
        '  echo "Checking Claude release channel..."\n'
        "  sleep 2.6\n"
        f'  if [ -f {shlex.quote(str(fail_flag))} ]; then\n'
        '    echo "Simulated network failure"\n'
        "    exit 1\n"
        "  fi\n"
        '  echo "Downloading 65%"\n'
        "  sleep 0.4\n"
        '  echo "Updated Claude Code cleanly"\n'
        "  exit 0\n"
        "fi\n"
        "echo '2.1.331 (Claude Code)'\n",
        encoding="utf-8",
    )
    for name in ("agent-harbor", "herdr", "codex", "claude"):
        (bin_dir / name).chmod(0o700)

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
    )

    divider_tok = " | " if a.ascii else " │ "
    active_codex_hdr = "> Codex" if a.ascii else "▸ Codex"
    settings_title = "Harbor . Settings" if a.ascii else "Harbor · Settings"

    try:
        # 1. Verify CLI JSON subcommand against the isolated fixture first.
        probe_out = ws.run([harbor_bin, "cli", "probe", "codex", "--json"]).stdout
        probe_data = json.loads(probe_out)
        assert probe_data["id"] == "codex", probe_data
        assert probe_data["installed"] is True, probe_data
        assert probe_data["compatibility"] == "compatible", probe_data

        # 2. Launch isolated Herdr workspace inside fixture-owned tmux server.
        ws.launch(cols=160, rows=45)

        # 3. Exercise Settings -> CLI clients across all 4 OUTER_SIZES.
        for idx, (cols, rows) in enumerate(OUTER_SIZES):
            ws.resize(cols, rows)
            ws.keys("C-b", ",")
            ws.wait(settings_title)
            focus_settings_cli_clients(ws)
            if idx == 0:
                ws.snapshot("settings-cli-row", cols)
            ws.keys("Enter")
            ws.wait("CLI clients")
            screen = ws.wait("0.999.0")
            ws.snapshot("cli-clients", cols)

            _, _, inner_cols, inner_lines = popup_inner_region(screen)
            if inner_cols >= 90:
                div_rows = sum(1 for ln in inner_lines if divider_tok in ln)
                assert div_rows >= 5, f"wide popup ({cols}x{rows}, inner={inner_cols}) missing split divider {divider_tok!r}:\n{screen}"

                # Tab switches focus to right pane (active header ▸ / >), Tab returns to left pane.
                ws.keys("Tab")
                right_screen = ws.wait(active_codex_hdr)
                ws.snapshot("cli-clients-right-pane", cols)
                assert active_codex_hdr in right_screen, right_screen
                ws.keys("Tab")
                ws.wait_for(lambda s: active_codex_hdr not in s and "Codex" in s, "left pane refocused after Tab")

                # SGR mouse click on Claude Code row focuses it in the split list.
                claude_cursor_tok = "> * Claude Code" if a.ascii else "> ● Claude Code"
                click_inner_text(ws, "Claude Code")
                ws.wait(claude_cursor_tok)
                ws.keys("Up")
                ws.wait("0.999.0")
            else:
                split_rows = [ln for ln in inner_lines if divider_tok in ln]
                assert not split_rows, f"narrow popup ({cols}x{rows}, inner={inner_cols}) unexpectedly rendered split divider:\n{screen}"

                # Compatibility stays on the opening frame; the fingerprint is in the technical details below.
                ws.keys("Enter")
                detail = ws.wait("Status:")
                ws.snapshot("cli-detail", cols)
                if "SHA-256:" not in detail:
                    ws.keys("PageDown")
                ws.wait("SHA-256:")
                ws.keys("Escape")
                ws.wait("CLI clients")

            if idx == 0:
                # Exercise i Details, Enter primary Update, live updating, failure tab focus, Set Path, and Help.
                ws.keys("i")
                ws.wait("details")
                ws.wait("SHA-256:")
                ws.snapshot("cli-detail", cols)
                ws.keys("Escape")
                ws.wait("CLI clients")

                ws.keys("Enter")
                ws.wait("Update Codex")
                ws.wait("Start update")
                ws.snapshot("cli-confirm", cols)
                ws.keys("Escape")
                ws.wait("CLI clients")

                # Verify real background Herdr tab update on Claude Code:
                # 1) Confirm -> live command phase -> Esc keeps running -> auto-closes tab on success.
                ws.keys("Down")  # Select Claude Code
                ws.keys("u")
                ws.wait("Update Claude Code")
                ws.wait("Start update")
                ws.keys("Enter")
                ws.wait("Updating Claude Code")
                live_out = ws.wait("Checking Claude release channel")
                assert "Running command" in live_out and "0%" not in live_out and "Starting: claude update" not in live_out, live_out
                ws.snapshot("cli-updating-live", cols)
                ws.keys("Escape")
                ws.wait("CLI clients")

                job_file = bridge_home / "cli-jobs/claude.json"
                end = time.monotonic() + 15.0
                job_data: dict = {}
                while time.monotonic() < end:
                    if job_file.exists():
                        job_data = json.loads(job_file.read_text(encoding="utf-8"))
                        if job_data.get("status") == "succeeded":
                            break
                    time.sleep(0.2)
                assert job_data.get("status") == "succeeded", f"expected succeeded job, got {job_data}"
                succ_tab_id = job_data.get("tab_id")
                assert succ_tab_id, f"expected real background Herdr tab_id, got {job_data}"
                herdr_sock = job_data.get("herdr_socket", "")
                owned_sock = ws.recorded_herdr_socket[0]
                assert owned_sock is not None, "PopupWorkspace must record owned herdr.sock"
                if herdr_sock:
                    assert pathlib.Path(herdr_sock).resolve(strict=True) == owned_sock.resolve(strict=True), (
                        f"job herdr_socket {herdr_sock} does not match fixture owned socket {owned_sock}"
                    )

                def list_tab_ids() -> set[str]:
                    h_env = dict(ws.env)
                    h_env["HERDR_SOCKET_PATH"] = str(owned_sock)
                    res = subprocess.run(
                        [str(herdr_bin), "tab", "list"],
                        env=h_env,
                        text=True,
                        capture_output=True,
                        check=True,
                    )
                    payload = json.loads(res.stdout)
                    tabs = payload.get("result", {}).get("tabs", [])
                    return {t.get("tab_id") or t.get("id") for t in tabs}

                # Verify background Herdr tab auto-closed on success.
                end = time.monotonic() + 6.0
                while time.monotonic() < end and succ_tab_id in list_tab_ids():
                    time.sleep(0.25)
                assert succ_tab_id not in list_tab_ids(), f"success tab {succ_tab_id} leaked open: {list_tab_ids()}"

                # 2) Failure case: background Herdr tab must stay open for inspection.
                fail_flag.write_text("1", encoding="utf-8")
                ws.keys("u")
                ws.wait("Update Claude Code")
                ws.keys("Enter")
                ws.wait("Updating Claude Code")
                end = time.monotonic() + 15.0
                while time.monotonic() < end:
                    if job_file.exists():
                        job_data = json.loads(job_file.read_text(encoding="utf-8"))
                        if job_data.get("status") == "failed":
                            break
                    time.sleep(0.2)
                assert job_data.get("status") == "failed", f"expected failed job, got {job_data}"
                fail_tab_id = job_data.get("tab_id")
                assert fail_tab_id, f"expected tab_id on failed job, got {job_data}"
                ws.wait("Background tab kept open")
                assert fail_tab_id in list_tab_ids(), f"failed tab {fail_tab_id} was closed prematurely: {list_tab_ids()}"
                ws.snapshot("cli-updating-failed", cols)

                # 3) Press 'f' to focus the failed background tab: popup closes cleanly.
                ws.keys("f")
                ws.wait("Simulated network failure")
                ws.keys("C-b", "a")
                ws.wait("Sessions")
                assert "popup already open" not in ws.capture(), f"popup stuck open after focus:\n{ws.capture()}"
                ws.keys("Escape")
                time.sleep(0.2)

                # Re-enter CLI clients to exercise Set Path validation and Help.
                ws.keys("C-b", ",")
                ws.wait(settings_title)
                focus_settings_cli_clients(ws)
                ws.keys("Enter")
                ws.wait("CLI clients")
                ws.wait("0.999.0")
                fail_flag.unlink(missing_ok=True)

                ws.keys("p")
                ws.wait("Set Codex path")
                ws.keys("-l", "/nonexistent/codex")
                ws.keys("Enter")
                ws.wait("invalid Codex executable")
                ws.keys("Escape")
                ws.wait("CLI clients")

                ws.keys("?")
                ws.wait("Page actions")
                ws.keys("Escape")
                ws.wait("CLI clients")

            # Esc from CLI clients returns to Settings with CLI clients focused.
            ws.keys("Escape")
            ws.wait(settings_title)
            ws.wait("Manage CLI clients")
            ws.keys("Escape")
            time.sleep(0.2)

        print("PASS: cli_clients_popup verified across 160x45, 100x30, 80x24, 60x24")
    finally:
        ws.close()
        srv.shutdown()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
