#!/usr/bin/env python3
"""Isolated Herdr/tmux 4-size popup acceptance for New session Workbench, inline choice bars, Options steppers, and CLI clients jump."""

from __future__ import annotations

import argparse
import http.server
import json
import os
import pathlib
import shutil
import subprocess
import threading
import time

from popup_harness import (
    OUTER_SIZES,
    PopupWorkspace,
    cell_width,
    make_canonical_tempdir,
    str_cells,
    verify_native_binary,
)


def start_mock_magpie():
    srv_holder = {}

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path in ("/", "/api/hello"):
                body = json.dumps({
                    "name": "magpie",
                    "version": "0.1.4786-harbor-dev",
                    "pid": os.getpid(),
                    "serves": srv_holder["url"],
                    "antigravity_isolation": True,
                    "codex_caller_only": True,
                }).encode()
            elif self.path.startswith("/v1/codex/models"):
                body = json.dumps({
                    "models": [
                        {
                            "slug": "aihub/gpt-6.2-sol",
                            "description": "Flagship coding model via magpie",
                            "default_reasoning_level": "medium",
                            "supported_reasoning_levels": [
                                {"effort": "low", "description": "Fast responses"},
                                {"effort": "medium", "description": "Balanced depth"},
                                {"effort": "high", "description": "Greater reasoning depth"},
                            ],
                        }
                    ]
                }).encode()
            elif self.path.startswith("/v1/models"):
                body = json.dumps({
                    "data": [
                        {"id": "auto/coding", "owned_by": "magpie", "magpie_label": "Coding · routing group"},
                        {"id": "aihub/gpt-6.2-sol", "owned_by": "aihub", "supports_responses_lite": True},
                    ]
                }).encode()
            else:
                body = b'{"version":"0.999.0"}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    srv_holder["url"] = f"http://127.0.0.1:{srv.server_address[1]}"
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def build_native_stub(go_bin: str, dst: pathlib.Path, version_out: str, models_out: str = ""):
    src = dst.parent / (dst.name + "_stub.go")
    src.write_text(
        "package main\n"
        'import ("fmt"; "os")\n'
        "func main() {\n"
        f'  if len(os.Args) >= 2 && os.Args[1] == "models" && {json.dumps(bool(models_out))} {{\n'
        f"    fmt.Print({json.dumps(models_out)})\n"
        "    return\n"
        "  }\n"
        f"  fmt.Println({json.dumps(version_out)})\n"
        "}\n",
        encoding="utf-8",
    )
    subprocess.run([go_bin, "build", "-o", str(dst), str(src)], check=True)
    src.unlink(missing_ok=True)
    dst.chmod(0o700)


def slice_cells(text: str, start_cell: int, end_cell: int) -> str:
    col = 0
    i = 0
    start_idx: int | None = None
    end_idx = len(text)
    while i < len(text):
        if start_idx is None and col >= start_cell:
            start_idx = i
        if col >= end_cell:
            end_idx = i
            break
        ch = text[i]
        if i + 1 < len(text) and ord(text[i + 1]) == 0xFE0F:
            col += 2
            i += 2
            continue
        if ord(ch) in (0x2693, 0x1F6A2, 0x1F9E9, 0x1F426, 0x1F464):
            col += 2
        else:
            col += cell_width(ch)
        i += 1
    if start_idx is None:
        return ""
    return text[start_idx:end_idx]


def popup_inner_region(screen: str) -> tuple[int, int, int, list[str]]:
    lines = screen.splitlines()
    for idx, line in enumerate(lines):
        pos = line.find("┌popup")
        if pos < 0:
            continue
        end = line.find("┐", pos + 1)
        if end <= pos:
            continue
        border_left_col = str_cells(line[:pos])
        inner_x = str_cells(line[: pos + 1])
        inner_end_x = str_cells(line[:end])
        inner_cols = inner_end_x - inner_x
        inner_lines: list[str] = []
        for row_line in lines[idx + 1 :]:
            if slice_cells(row_line, border_left_col, border_left_col + 1) == "└":
                break
            inner_lines.append(slice_cells(row_line, inner_x, inner_end_x))
        return inner_x, idx + 1, inner_cols, inner_lines
    return 0, 0, max((str_cells(ln) for ln in lines), default=0), lines


def click_popup_text(ws: PopupWorkspace, needle: str, row_contains: str = "") -> None:
    screen = ws.capture()
    inner_x, inner_y, _, inner_lines = popup_inner_region(screen)
    for rel_y, line in enumerate(inner_lines):
        if row_contains and row_contains not in line:
            continue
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
    raise AssertionError(f"text {needle!r} (row={row_contains!r}) not found inside popup:\n{screen}")


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True)
    p.add_argument("--herdr", required=True)
    p.add_argument("--codex", required=True)
    p.add_argument("--codex-auth", required=True)
    p.add_argument("--output", default="")
    p.add_argument("--work-root", type=pathlib.Path, default=pathlib.Path("/tmp"))
    p.add_argument("--no-color", action="store_true")
    p.add_argument("--ascii", action="store_true")
    args = p.parse_args()

    binary = verify_native_binary(args.binary, "--binary")
    herdr = verify_native_binary(args.herdr, "--herdr")
    codex = verify_native_binary(args.codex, "--codex")
    codex_auth = verify_native_binary(args.codex_auth, "--codex-auth")

    go_bin = shutil.which("go")
    assert go_bin, "go is required to compile the isolated native agy fixture stub"

    srv = None
    ws: PopupWorkspace | None = None
    root: pathlib.Path | None = None
    out_dir = pathlib.Path(args.output).resolve() if args.output else None

    try:
        srv = start_mock_magpie()
        magpie_url = f"http://127.0.0.1:{srv.server_address[1]}"
        root = make_canonical_tempdir("harbor-wb-popup-", args.work_root)

        env = {
            "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
            "TERM": "xterm-256color",
            "COLORTERM": "truecolor",
            "LANG": "en_US.UTF-8",
            "SHELL": "/bin/sh",
            "AGENT_HARBOR_CODEX_RELEASE_BASE": magpie_url + "/codex",
        }
        if args.no_color:
            env["NO_COLOR"] = "1"
        if args.ascii:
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
            ("CLAUDE_CONFIG_DIR", "claude"),
            ("CODEX_HOME", "codex"),
            ("CODEX_SQLITE_HOME", "sqlite"),
        ]:
            d = root / leaf
            d.mkdir(mode=0o700)
            env[key] = str(d)

        project = root / "workspace-alpha"
        project_b = root / "workspace-beta"
        project.mkdir(mode=0o700)
        project_b.mkdir(mode=0o700)
        (project / "README.md").write_text("# alpha\n", encoding="utf-8")
        (project_b / "main.go").write_text("package main\n", encoding="utf-8")

        (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n", encoding="utf-8")
        bin_dir = root / "bin"
        bin_dir.mkdir(mode=0o700)
        harbor_bin = bin_dir / "agent-harbor"
        herdr_bin = bin_dir / "herdr"
        shutil.copy2(binary, harbor_bin)
        shutil.copy2(herdr, herdr_bin)
        shutil.copy2(codex, bin_dir / "codex")
        shutil.copy2(codex_auth, bin_dir / "codex-auth")
        for name in ("agent-harbor", "herdr", "codex", "codex-auth"):
            (bin_dir / name).chmod(0o700)

        # Build isolated native Mach-O/ELF stub for agy so host Keychain/accounts are never touched.
        build_native_stub(
            go_bin,
            bin_dir / "agy",
            "1.5.18",
            "MODEL                 NAME\ngemini-4-neon-high    Gemini 4 Neon (High)\ngemini-4-neon-xhigh   Gemini 4 Neon (XHigh)\nclaude-sonnet-4-6     Claude Sonnet 4.6 (Thinking)\n",
        )

        bridge_home = root / "harbor"
        env["PATH"] = f"{bin_dir}:{env['PATH']}"
        env["AGENT_HARBOR_HERDR_BIN"] = str(herdr_bin)
        env["AGENT_HARBOR_CODEX_AUTH_BIN"] = str(bin_dir / "codex-auth")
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

        active_prefix = "> " if args.ascii else "▸ "
        ready_tok = "Ready . ^S Create" if args.ascii else "Ready · ^S Create"
        stepper_inherit = "< Inherit" if args.ascii else "◀ Inherit"
        back_glyph = "<" if args.ascii else "←"
        close_glyph = "x" if args.ascii else "✕"

        bind_res = ws.run([harbor_bin, "magpie", "bind", "--address", magpie_url])
        assert "Magpie instance recorded" in bind_res.stdout, bind_res.stdout + bind_res.stderr

        ws.launch(cols=160, rows=45)

        # 1. Outer 160x45 (wide dual-pane workbench ~105x33)
        ws.keys("C-b", "a")
        ws.wait("Search sessions")
        ws.keys("n")
        out_160 = ws.wait_for(
            lambda s: "New session" in s and "Project directory" in s and ready_tok in s,
            "160x45 New session workbench",
        )
        for forbidden in ("📂", "🤖", "🔌", "🧠", "🎛️", "💬"):
            assert forbidden not in out_160, f"Found legacy field emoji {forbidden} in 160x45 workbench"
        ws.snapshot("wb-new-project", 160)

        # Tab into right Project drawer and back
        ws.keys("Tab")
        ws.wait(active_prefix + "Project directory")
        ws.keys("Tab")
        ws.wait("> Project")

        # Move to Client -> inline right switches to Antigravity CLI -> shows Keychain disclosure
        ws.keys("j")  # Client
        ws.keys("l")  # Antigravity CLI
        ws.wait_for(lambda s: "OS Keychain" in s and "external account switches" in s, "Inline switch to AGY")
        ws.snapshot("wb-new-agy", 160)

        # Focus AGY Model -> Enter opens right AGY Model drawer with grouped Gemini 4 Neon & Effort bar
        ws.keys("j")  # Skips readonly Connection -> lands on Model
        ws.keys("Enter")
        ws.wait_for(lambda s: active_prefix + "Antigravity model" in s and "Gemini 4 Neon" in s, "Right AGY Model drawer")
        ws.keys("j")  # Gemini 4 Neon
        ws.wait("[high]")
        effort_bar_row = "Effort  <" if args.ascii else "Effort  ◀"
        reasoning_bar_row = "Reasoning  <" if args.ascii else "Reasoning  ◀"
        # SGR mouse click on AGY inline Effort choice bar segment selects [xhigh], then click high back.
        click_popup_text(ws, "xhigh", row_contains=effort_bar_row)
        ws.wait("[xhigh]")
        click_popup_text(ws, "high ", row_contains=effort_bar_row)
        ws.wait("[high]")
        ws.snapshot("wb-new-agy-model-drawer", 160)
        ws.keys("Enter")
        ws.wait_for(lambda s: "> Model" in s and "Gemini 4 Neon (High)" in s, "Applied AGY model")

        ws.keys("j", "j", "Enter")
        ws.keys("-l", "agy-draft")
        ws.keys("Enter", "k", "k", "Enter", "/")
        ws.keys("-l", "neon")
        ws.resize(80, 24)
        ws.wait_for(lambda s: active_prefix + "Antigravity model" in s and "neon" in s, "Narrow model search")
        ws.snapshot("wb-narrow-model-search", 80)
        ws.keys("Escape")
        ws.wait("Filter models")
        ws.keys("Escape")
        ws.wait("Apply model")
        ws.keys("Escape")
        ws.wait("Gemini 4 Neon (High)")
        ws.keys("Escape")
        ws.wait("Discard session draft?")
        ws.snapshot("wb-narrow-discard", 80)
        ws.keys("Escape")
        ws.resize(160, 45)
        ws.wait_for(lambda s: "agy-draft" in s and "Gemini 4 Neon (High)" in s, "Draft retained after resize and cancel")

        # Switch Client back to Codex -> Connection inline -> Magpie -> Model drawer -> SGR click Reasoning bar
        ws.keys("k")  # Back to Client (skipping readonly Connection)
        ws.keys("h")  # Back to Codex
        ws.wait("[Codex]")
        ws.keys("j")  # Connection
        ws.keys("l")  # Magpie
        ws.wait("Select a Magpie model")
        ws.keys("j")  # Model
        ws.keys("Enter")
        ws.wait_for(lambda s: active_prefix + "Model" in s and "aihub/gpt-6.2-sol" in s, "Right Magpie Model drawer")
        ws.keys("j")  # aihub/gpt-6.2-sol
        # SGR mouse click on Codex inline Reasoning choice bar selects [high] directly!
        click_popup_text(ws, "high", row_contains=reasoning_bar_row)
        ws.wait("[high]")
        ws.snapshot("wb-new-magpie-model-drawer", 160)
        ws.keys("Enter")
        ws.wait_for(lambda s: "aihub/gpt-6.2-sol" in s and "high" in s and ready_tok in s, "Applied Magpie model")

        # Options page with steppers and Tab pane switch
        ws.keys("j")  # Options
        ws.snapshot("wb-new-options-preview", 160)
        ws.keys("Enter")
        ws.wait_for(lambda s: "Options" in s and stepper_inherit in s, "Codex Options steppers")
        ws.keys("l")  # Sandbox -> Read only
        ws.keys("Tab")  # Focus right choices pane
        ws.wait(active_prefix + "Sandbox")
        ws.snapshot("wb-options-split", 160)
        ws.keys("Tab")  # Back to left fields
        ws.keys("C-s")  # Apply Options
        ws.wait_for(lambda s: "New session" in s and "Read only" in s, "Applied Options back on workbench")

        # Inline Name editing
        ws.keys("j")  # Name
        ws.keys("Enter")
        ws.keys("-l", "modern-ui")
        ws.snapshot("wb-new-inline-name", 160)
        ws.keys("Enter")
        ws.wait("modern-ui")

        # Jump to CLI clients via 'c' on Client and return via header Back control (← / <) preserving draft
        ws.keys("j", "j")  # Wraps: Name -> Project -> Client
        ws.keys("c")
        ws.wait_for(lambda s: "CLI clients" in s and "Installed" in s, "Jumped to CLI clients")
        ws.snapshot("wb-cli-clients", 160)
        ws.click_header_glyph(back_glyph)
        ws.wait_for(lambda s: "New session" in s and "modern-ui" in s, "Returned from CLI clients via header Back")

        # Leaving the edited draft via header Back requires confirmation.
        ws.click_header_glyph(back_glyph)
        ws.wait("Discard session draft?")
        ws.keys("y")
        ws.wait("Search sessions")
        ws.click_header_glyph(close_glyph)
        ws.wait_for(lambda s: "┌popup" not in s, "Closed popup via header Close at 160x45")

        # 2. Verify responsive layouts across remaining OUTER_SIZES (100x30, 80x24, 60x24)
        for cols, rows in OUTER_SIZES[1:]:
            ws.resize(cols, rows)
            ws.keys("C-b", "a")
            ws.wait("Sessions")
            ws.keys("n")
            ws.wait_for(lambda s: "New session" in s and "Project" in s and "Create" in s, f"{cols}x{rows} New session")
            ws.snapshot("wb-new", cols)
            for _ in range(6):
                if "> Options" in ws.capture():
                    break
                ws.keys("j")
            ws.keys("Enter")
            ws.wait_for(lambda s: "Execution" in s and "Sandbox" in s, f"{cols}x{rows} Options")
            ws.snapshot("wb-options", cols)
            ws.click_header_glyph(back_glyph)
            ws.wait("New session")
            ws.click_header_glyph(back_glyph)
            ws.wait("Sessions")
            ws.click_header_glyph(close_glyph)
            ws.wait_for(lambda s: "┌popup" not in s, f"Closed popup via header Close at {cols}x{rows}")

        print("PASS: new_session_workbench_popup verified across 160x45, 100x30, 80x24, 60x24")
    finally:
        if ws is not None:
            try:
                ws.close()
            except Exception:
                pass
        if srv is not None:
            try:
                srv.shutdown()
            except Exception:
                pass
        if root is not None:
            shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
