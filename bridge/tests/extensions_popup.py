#!/usr/bin/env python3
"""Isolated Herdr 0.9.5 + tmux popup acceptance for Extensions across 4 outer sizes."""

from __future__ import annotations

import argparse
import contextlib
import http.server
import json
import os
import pathlib
import shutil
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


def start_mock_skills_server():
    skills_payload = json.dumps(
        {
            "skills": [
                {
                    "id": f"acme/skills-pack/skill-{i:02d}",
                    "source": "acme/skills-pack",
                    "skillId": f"skill-{i:02d}",
                    "name": f"Catalog Skill {i:02d}",
                    "installs": 100 - i,
                }
                for i in range(1, 15)
            ]
        }
    ).encode("utf-8")

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path.startswith("/api/search"):
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(skills_payload)))
                self.end_headers()
                self.wfile.write(skills_payload)
                return
            self.send_response(404)
            self.end_headers()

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


def count_interior_split_dividers(inner_lines: list[str], inner_cols: int, divider_tok: str) -> int:
    """Count body rows containing a true interior column divider (ignoring search box edges & right scrollRail)."""
    if inner_cols < 40:
        return 0
    rows_with_interior_div = 0
    min_col = 18
    max_col = inner_cols - 18
    for ln in inner_lines[1:-2]:
        start = 0
        while True:
            pos = ln.find(divider_tok, start)
            if pos < 0:
                break
            col_cells = str_cells(ln[:pos])
            if min_col <= col_cells <= max_col:
                rows_with_interior_div += 1
                break
            start = pos + 1
    return rows_with_interior_div


def assert_narrow_scroll_rail_gap(inner_lines: list[str], ascii_mode: bool, context: str) -> None:
    """Assert overflowing narrow popup rows render a scrollRail with >=1 space breathing gap before it."""
    rail_chars = ("|", ":") if ascii_mode else ("█", "│")
    rail_rows = 0
    # Skip row 0 (header with ✕) and last 2 rows (docked shortcut footer).
    body_candidates = inner_lines[1:-2] if len(inner_lines) > 4 else inner_lines
    for row_idx, raw_line in enumerate(body_candidates, start=1):
        stripped_right = raw_line.rstrip(" ")
        if not stripped_right:
            continue
        last_ch = stripped_right[-1]
        if last_ch in rail_chars:
            rail_rows += 1
            assert len(stripped_right) >= 2 and stripped_right[-2] == " ", (
                f"{context}: row {row_idx} missing 1-cell breathing gap before scrollRail {last_ch!r}: {raw_line!r}"
            )
    assert rail_rows >= 3, (
        f"{context}: expected overflowing narrow list to render >=3 scrollRail rows, got {rail_rows}:\n"
        + "\n".join(inner_lines)
    )


def seed_extensions_fixture(root: pathlib.Path, bin_dir: pathlib.Path) -> None:
    home = root / "home"
    shared_skills = home / ".agents" / "skills"
    shared_skills.mkdir(parents=True, exist_ok=True)
    # Seed 10 shared skills so narrow popups (15-21 rows) genuinely overflow and render scrollRail.
    for idx in range(1, 11):
        sdir = shared_skills / f"alpha-skill-{idx:02d}"
        sdir.mkdir(parents=True, exist_ok=True)
        (sdir / "SKILL.md").write_text(
            f"---\nname: alpha-skill-{idx:02d}\ndescription: Synthetic fixture skill {idx:02d} for popup viewport verification\n---\nBody {idx:02d}\n",
            encoding="utf-8",
        )

    codex_dir = root / "codex"
    (codex_dir / "AGENTS.md").write_text("Rules fixture before edit\n", encoding="utf-8")
    editor = bin_dir / "fixture-editor"
    editor.write_text(
        '#!/bin/sh\nprintf "%s" "$1" > "$HOME/edited-path"\n'
        'printf "Rules fixture after edit\\n" > "$1"\n',
        encoding="utf-8",
    )
    editor.chmod(0o700)
    npx = bin_dir / "npx"
    npx.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    npx.chmod(0o700)
    (codex_dir / "config.toml").write_text(
        'check_for_update_on_startup = false\n\n'
        '[mcp_servers.github]\n'
        'command = "sh"\n'
        'args = ["-c", "exit 0"]\n'
        'enabled = true\n',
        encoding="utf-8",
    )

    agy_cfg = home / ".gemini" / "config"
    (agy_cfg / "plugins" / "sample-agy-plugin").mkdir(parents=True, exist_ok=True)
    (agy_cfg / "plugins" / "sample-agy-plugin" / "plugin.json").write_text(
        json.dumps(
            {
                "id": "sample-agy-plugin",
                "name": "sample-agy-plugin",
                "version": "1.2.0",
                "description": "Fixture Antigravity plugin for Extensions popup verification",
            }
        ),
        encoding="utf-8",
    )
    (agy_cfg / "mcp_config.json").write_text(
        json.dumps(
            {
                "mcpServers": {
                    "agy-docs": {
                        "command": "sh",
                        "args": ["-c", "exit 0"],
                    }
                }
            }
        ),
        encoding="utf-8",
    )
    (agy_cfg / "hooks.json").write_text(
        json.dumps(
            {
                "lint-guard": {
                    "enabled": True,
                    "PostToolUse": [
                        {
                            "matcher": "edit_file",
                            "hooks": [{"type": "command", "command": "sh -c 'printf \"{}\\n\"'", "timeout": 5}],
                        }
                    ],
                }
            }
        ),
        encoding="utf-8",
    )


def main():
    a = parse_args()
    binary = verify_native_binary(a.binary, "--binary")
    herdr = verify_native_binary(a.herdr, "--herdr")
    codex = verify_native_binary(a.codex, "--codex")

    with contextlib.ExitStack() as stack:
        srv = start_mock_skills_server()
        stack.callback(srv.shutdown)
        skills_api_url = f"http://127.0.0.1:{srv.server_address[1]}"

        root = make_canonical_tempdir("harbor-ext-popup-", "/tmp")
        stack.callback(lambda: shutil.rmtree(root, ignore_errors=True))
        out_dir = pathlib.Path(a.output).resolve() if a.output else None

        env = {
            "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
            "TERM": "xterm-256color",
            "SHELL": "/bin/sh",
            "PS1": "$ ",
            "LANG": "en_US.UTF-8",
            "COLORTERM": "truecolor",
            "AGENT_HARBOR_SKILLS_API_URL": skills_api_url,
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

        agy_cfg_dir = root / "home" / ".gemini" / "config"
        env["ANTIGRAVITY_CLI_CONFIG_DIR"] = str(agy_cfg_dir)

        bin_dir = root / "bin"
        bin_dir.mkdir(mode=0o700)
        harbor_bin = bin_dir / "agent-harbor"
        herdr_bin = bin_dir / "herdr"
        codex_bin = bin_dir / "codex"
        shutil.copy2(binary, harbor_bin)
        shutil.copy2(herdr, herdr_bin)
        shutil.copy2(codex, codex_bin)
        for exe in (harbor_bin, herdr_bin, codex_bin):
            exe.chmod(0o700)

        seed_extensions_fixture(root, bin_dir)
        env["VISUAL"] = str(bin_dir / "fixture-editor")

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
        stack.callback(ws.close)

        divider_tok = " | " if a.ascii else " │ "
        checked_idle_tok = "[x] idle" if a.ascii else "[✓] idle"
        unchecked_idle_tok = "[ ] idle"

        # Register and select an isolated fixture Codex profile so Codex, AGY, and Shared scopes are all populated.
        prof_out = ws.run(
            [
                harbor_bin,
                "profiles",
                "existing",
                "--home",
                str(root / "codex"),
                "--sqlite",
                str(root / "sqlite"),
                "Coding",
            ]
        ).stdout
        prof = json.loads(prof_out)
        ws.run([harbor_bin, "profiles", "select", prof["id"]])
        ws.launch(cols=160, rows=45)

        for idx, (cols, rows) in enumerate(OUTER_SIZES):
            ws.resize(cols, rows)
            ws.keys("C-b", "a")
            ws.wait("Search sessions")
            ws.keys("Right")
            screen = ws.wait("alpha-skill-01")
            ws.snapshot("extensions-skills", cols)

            _, _, inner_cols, inner_lines = popup_inner_region(screen)
            div_rows = count_interior_split_dividers(inner_lines, inner_cols, divider_tok)
            if inner_cols >= 90:
                assert div_rows >= 5, (
                    f"wide popup ({cols}x{rows}, inner={inner_cols}) missing split divider {divider_tok!r}:\n{screen}"
                )
                assert "Location" in screen and screen.count("Not installed") == 1, (
                    f"wide Skills should show the built-in status once with its preview:\n{screen}"
                )
            else:
                assert div_rows == 0, (
                    f"narrow popup ({cols}x{rows}, inner={inner_cols}) unexpectedly rendered split divider:\n{screen}"
                )
                assert_narrow_scroll_rail_gap(
                    inner_lines,
                    a.ascii,
                    f"Extensions Skills narrow {cols}x{rows} (inner={inner_cols})",
                )

            # Switch across 2 Hooks -> 3 MCP -> 4 Plugins -> 1 Skills on every size.
            ws.keys("2")
            ws.wait("Herdr")
            ws.snapshot("extensions-hooks", cols)

            ws.keys("3")
            ws.wait("github")
            ws.snapshot("extensions-mcp", cols)

            ws.keys("a")
            ws.wait("Custom MCP")
            ws.snapshot("extensions-mcp-presets", cols)
            ws.keys("Enter")
            ws.wait("Isolated Chrome")
            ws.snapshot("extensions-mcp-preset-setup", cols)
            ws.keys("Right")
            ws.wait("Existing Chrome")
            ws.keys("Left")
            ws.wait("Isolated Chrome")
            if idx == 0:
                ws.keys("Enter")
                ws.wait("Added MCP server chrome-devtools")
                cfg = (root / "codex" / "config.toml").read_text(encoding="utf-8")
                assert cfg.count("[mcp_servers.chrome-devtools]") == 1
                assert '"--headless", "--isolated"' in cfg
                ws.keys("v")
                ws.wait("Verify MCP in Codex")
                ws.keys("Escape")
            else:
                ws.keys("Escape", "Escape")
                ws.wait("github")

            ws.keys("4")
            ws.wait("Plugins")
            ws.snapshot("extensions-plugins", cols)

            ws.keys("5")
            ws.wait("AGENTS.md")
            if inner_cols < 90:
                ws.keys("Enter")
            ws.wait("Rules fixture before edit" if idx == 0 else "Rules fixture after edit")
            ws.snapshot("extensions-rules", cols)
            if inner_cols < 90:
                ws.keys("Escape")

            if idx == 0:
                ws.keys("E")
                ws.wait("Rules fixture after edit")
                assert (root / "home" / "edited-path").read_text() == str(root / "codex" / "AGENTS.md")
                ws.keys("a")
                ws.wait("Create Agent")
                ws.keys("-l", "reviewer")
                ws.wait("reviewer.toml")
                ws.snapshot("extensions-add-agent", cols)
                ws.keys("Enter")
                ws.wait("Created reviewer.toml")
                assert (root / "codex" / "agents" / "reviewer.toml").is_file()

            if idx == 0:
                # Exercise Skills Discover (`d`) against the local mock skills catalog server.
                ws.keys("1")
                ws.wait("alpha-skill-01")
                ws.keys("d")
                ws.wait("Discover")
                ws.keys("-l", "skill")
                ws.keys("Enter")
                ws.wait("Catalog Skill 01")
                ws.snapshot("extensions-discover-catalog", cols)
                for _ in range(3):
                    if "alpha-skill-01" in ws.capture():
                        break
                    ws.keys("Escape")
                    time.sleep(0.2)
                ws.wait("alpha-skill-01")

                # Verify D4 Option B Upgrade ②: unified Add Skill form shell.
                ws.keys("a")
                add_skill_screen = ws.wait("Add Skill")
                assert "Shared Global" in add_skill_screen, add_skill_screen
                ws.snapshot("extensions-add-skill", cols)
                ws.keys("Escape")
                ws.wait("alpha-skill-01")

                # Cycle Env (`e`) until Antigravity is active, then verify Plugins -> Marketplaces hides all 3 Codex-only actions.
                for _ in range(5):
                    cur = ws.capture()
                    if "Env: ‹ Antigravity ›" in cur or "Env: < Antigravity >" in cur or "Env: AGY" in cur:
                        break
                    ws.keys("e")
                    time.sleep(0.25)
                ws.keys("4")
                ws.wait("sample-agy-plugin")
                ws.keys("m")
                mkt_screen = ws.wait("Validate")
                for forbidden in ("Add source", "Upgrade", "Remove"):
                    assert forbidden not in mkt_screen, (
                        f"AGY Marketplaces leaked Codex-only {forbidden!r} action:\n{mkt_screen}"
                    )
                ws.snapshot("extensions-agy-marketplaces", cols)
                ws.keys("Escape")
                ws.wait("sample-agy-plugin")

                # Exercise D4 Option B Upgrade ①: Hooks -> Add Workspace Event Hook with uiMultiSelect Events.
                ws.keys("2")
                ws.wait("Herdr")
                ws.keys("A")
                wsh_screen = ws.wait("Add Workspace Event Hook")
                assert checked_idle_tok in wsh_screen, (
                    f"expected pre-checked uiMultiSelect {checked_idle_tok!r} on Workspace Hook form:\n{wsh_screen}"
                )
                ws.keys("-l", "notify-ci")
                ws.keys("Tab")
                ws.keys("-l", "/bin/true")
                ws.keys("Tab")  # Focus field 2: Events uiMultiSelect

                # Uncheck all 3 events (idle, blocked, exited) and verify explicit validation message on Ctrl+S.
                ws.keys("Space")
                ws.wait(unchecked_idle_tok)
                ws.keys("Down", "Space", "Down", "Space")
                ws.keys("C-s")
                val_screen = ws.wait("Select at least one workspace event")
                ws.snapshot("extensions-ws-hook-validation", cols)
                assert "Add Workspace Event Hook" in val_screen, val_screen

                # Re-check exited + blocked via Space & Up, then save with Ctrl+S.
                ws.keys("Space", "Up", "Space")
                selected = ws.wait("2 selected")
                assert "Select at least one workspace event" not in selected, selected
                ws.snapshot("extensions-ws-hook-multiselect", cols)
                ws.keys("C-s")
                saved_screen = ws.wait("notify-ci")
                assert "blocked,exited" in saved_screen, (
                    f"saved workspace hook did not persist custom checked subset:\n{saved_screen}"
                )

                ws_hooks_path = bridge_home / "workspace-hooks.json"
                assert ws_hooks_path.is_file(), f"expected {ws_hooks_path} on disk"
                ws_cfg = json.loads(ws_hooks_path.read_text(encoding="utf-8"))
                hooks = ws_cfg.get("hooks", [])
                assert len(hooks) == 1 and hooks[0]["events"] == ["blocked", "exited"], ws_cfg

            if idx == len(OUTER_SIZES) - 1:
                # Verify Workspace Hook uiMultiSelect AND 0-event validation message stay visible on 60x24 narrow floor.
                ws.keys("2")
                ws.wait("Herdr")
                ws.keys("End")
                ws.wait("notify-ci")
                ws.keys("A")
                ws.wait(checked_idle_tok)
                ws.snapshot("extensions-ws-hook-multiselect", cols)
                ws.keys("Tab", "Tab")
                ws.keys("Space", "Down", "Space", "Down", "Space")
                ws.keys("C-s")
                validation = ws.wait("Select at least one")
                assert "Only unfocused" in validation, validation
                ws.snapshot("extensions-ws-hook-validation", cols)
                ws.keys("Escape")
                ws.wait("notify-ci")

            # Close popup before resizing for the next iteration.
            ws.keys("q")
            time.sleep(0.25)

        mode_desc = []
        if a.no_color:
            mode_desc.append("NO_COLOR=1")
        if a.ascii:
            mode_desc.append("ASCII=1")
        suffix = f" ({', '.join(mode_desc)})" if mode_desc else " (color)"
        print(f"PASS: extensions_popup verified across 160x45, 100x30, 80x24, 60x24{suffix}")


if __name__ == "__main__":
    main()
