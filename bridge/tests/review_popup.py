#!/usr/bin/env python3
"""Real Herdr 0.9.5 4-size popup regression for confirmation & conflict recovery UI."""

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
    make_canonical_tempdir,
    str_cells,
    verify_native_binary,
)

LEGACY_FIELD_EMOJIS = ("📂", "🤖", "🔌", "🧠", "💬")
HARBOR_BG_SGR = "48;2;40;42;51"


def parse_args():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True, help="Candidate agent-harbor native binary")
    p.add_argument("--herdr", required=True, help="Bundled native herdr 0.9.5 binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI frames")
    p.add_argument("--no-color", action="store_true")
    p.add_argument("--ascii", action="store_true")
    return p.parse_args()


class DiscoveryHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_error(404)

    def log_message(self, *args):
        pass


def main():
    a = parse_args()
    binary = verify_native_binary(a.binary, "--binary")
    herdr = verify_native_binary(a.herdr, "--herdr")
    codex = verify_native_binary(a.codex, "--codex")

    try:
        discovery = http.server.ThreadingHTTPServer(("127.0.0.1", 3425), DiscoveryHandler)
    except OSError:
        print("SKIP: standard discovery port is in use; no existing service contacted")
        raise SystemExit(77)
    threading.Thread(target=discovery.serve_forever, daemon=True).start()

    root: pathlib.Path | None = None
    ws: PopupWorkspace | None = None
    ascii_mode = a.ascii or os.environ.get("AGENT_HARBOR_ASCII") == "1"
    no_color_mode = a.no_color or ascii_mode

    try:
        root = make_canonical_tempdir("harbor-review-popup-", "/tmp")
        out_dir = pathlib.Path(a.output).resolve() if a.output else None

        env = {
            "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
            "TERM": "xterm-256color",
            "SHELL": "/bin/sh",
            "PS1": "$ ",
            "LANG": "en_US.UTF-8",
            "COLORTERM": "truecolor",
        }
        if no_color_mode:
            env["NO_COLOR"] = "1"
        if ascii_mode:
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
        )

        def click(label: str, button: int = 0, from_bottom: bool = False) -> None:
            assert ws is not None
            lines = ws.capture().splitlines()
            indexed = list(enumerate(lines))
            if from_bottom:
                indexed.reverse()
            y = next((i for i, line in indexed if label in line), -1)
            if y < 0:
                raise RuntimeError(f"click target {label!r} not found in:\n{ws.capture()}")
            prefix = lines[y][: lines[y].index(label)]
            x = str_cells(prefix) + 1
            seq = f"\x1b[<{button};{x};{y + 1}M"
            if button == 0:
                seq += f"\x1b[<0;{x};{y + 1}m"
            ws.tm("send-keys", "-t", "app:0.0", "-l", seq)
            time.sleep(0.35)

        def assert_clean_confirm(context: str) -> str:
            assert ws is not None
            frame = ws.capture()
            for emoji in LEGACY_FIELD_EMOJIS:
                assert emoji not in frame, f"{context} leaked legacy decorative emoji {emoji!r}:\n{frame}"
            ansi_frame = ws.capture(color=True)
            if no_color_mode:
                assert HARBOR_BG_SGR not in ansi_frame, f"{context} emitted Harbor RGB SGR under NO_COLOR"
            else:
                assert HARBOR_BG_SGR in ansi_frame, f"{context} missing Harbor RGB surface SGR in color mode"
            if ascii_mode:
                assert "AH Harbor >" in frame, f"{context} missing ASCII title prefix:\n{frame}"
            return frame

        ws.launch(cols=160, rows=45)

        prof_out = ws.run([harbor_bin, "profiles", "new", "Fixture"]).stdout
        codex_prof = json.loads(prof_out)
        codex_client = next(c for c in codex_prof["clients"] if c["client"] == "codex")
        binding = {
            "workspace_id": codex_prof["workspace_id"],
            "profile_id": codex_prof["id"],
            "environment_id": codex_client["id"],
            "client": "codex",
        }
        (bridge_home / "magpie.json").write_text(json.dumps({"version": 1, "default": "", "instances": []}), encoding="utf-8")

        conflict_proj = root / "project-conflict"
        conflict_proj.mkdir()
        codex_home = pathlib.Path(codex_client["home"])
        codex_home.mkdir(parents=True, exist_ok=True)
        (codex_home / "config.toml").write_text(
            "check_for_update_on_startup = false\n\n[features]\nhooks = true\n",
            encoding="utf-8",
        )
        prof_env = dict(env, CODEX_HOME=str(codex_home))
        subprocess.run(
            [str(herdr_bin), "integration", "install", "codex"],
            env=prof_env,
            cwd=str(conflict_proj),
            check=True,
            capture_output=True,
        )

        saved_id = "11111111-1111-4111-8111-111111111111"
        reported_id = "22222222-2222-4222-8222-222222222222"

        records = [
            {
                "version": 3,
                "id": "%032x" % 99,
                "name": "Conflict",
                "working_directory": str(conflict_proj),
                "cli": "codex",
                "mode": "local",
                "codex_connection": "caller",
                "profile": binding,
                "recovery": "ready",
                "started": True,
                "last_exit_at": "2026-11-29T10:00:00Z",
                "codex_session_id": saved_id,
                "reported_codex_id": reported_id,
                "conversation": {
                    "reference": {"source": "herdr:codex", "agent": "codex", "kind": "id", "value": saved_id},
                    "observed_reference": {"source": "herdr:codex", "agent": "codex", "kind": "id", "value": reported_id},
                    "provenance": "herdr-pane-observation",
                    "observed_at": "2026-11-29T09:55:00Z",
                    "status": "conflict",
                },
                "created_at": "2026-11-29T09:50:00Z",
            }
        ]
        for i, name in enumerate(["Harbor 日本語 🚢", "Docs review", "UI cleanup"]):
            project = root / f"project-{i}"
            project.mkdir()
            records.append(
                {
                    "version": 2,
                    "id": "%032x" % (i + 1),
                    "name": name,
                    "working_directory": str(project),
                    "cli": "codex",
                    "mode": "local",
                    "recovery": "ready",
                    "started": False,
                    "created_at": f"2026-11-16T00:0{i}:00Z",
                }
            )
        sessions_path = bridge_home / "sessions.json"
        sessions_path.write_text(json.dumps(records), encoding="utf-8")

        for cols, rows in OUTER_SIZES:
            ws.resize(cols, rows)
            ws.keys("C-b", "a")
            ws.wait("Search sessions")
            ws.wait("Conflict")

            # 1. Conflict recovery target selection + Details round-trip + Cancel across all 4 sizes.
            ws.keys("Enter")
            ws.wait("[1]")
            ws.wait("[2]")
            ws.wait("Originally saved")
            conflict = assert_clean_confirm(f"conflict-before-{cols}x{rows}")
            suffixes = ("11111111.1111", "22222222.2222") if ascii_mode else ("11111111…1111", "22222222…2222")
            assert all(suffix in conflict for suffix in suffixes), conflict
            assert "herdr:codex" in conflict and "Nov 29" in conflict, conflict
            ws.snapshot("review-conflict-before", cols)

            ws.keys("1")
            ws.wait("Target selected")
            assert_clean_confirm(f"conflict-selected-{cols}x{rows}")
            ws.snapshot("review-conflict-selected", cols)

            click("Details", from_bottom=True)
            details = ws.wait("Back to decision")
            assert all(suffix in details for suffix in suffixes) and "herdr:codex" in details, details
            ws.snapshot("review-conflict-details", cols)
            click("Back to decision", from_bottom=True)
            ws.wait("[1]")
            ws.wait("Target selected")
            time.sleep(0.25)
            click("Cancel", from_bottom=True)
            ws.wait("Search sessions")
            assert len(json.loads(sessions_path.read_text(encoding="utf-8"))) == 4

            # 2. Remove record confirmation + mouse Details round-trip + Cancel across all 4 sizes.
            ws.keys("Down")
            if cols >= 100:
                click("More", from_bottom=True)
            else:
                ws.keys(".")
            ws.wait("Actions for")
            click("Remove record")
            ws.wait("Codex history is kept.")
            ws.wait("Cancel")
            assert_clean_confirm(f"remove-{cols}x{rows}")
            ws.snapshot("review-remove", cols)
            assert len(json.loads(sessions_path.read_text(encoding="utf-8"))) == 4

            click("Details", from_bottom=True)
            ws.wait("Back to decision")
            ws.snapshot("review-remove-details", cols)
            click("Back to decision", from_bottom=True)
            ws.wait("Codex history is kept.")
            time.sleep(0.25)
            click("Cancel", from_bottom=True)
            ws.wait("Search sessions")
            assert len(json.loads(sessions_path.read_text(encoding="utf-8"))) == 4

            ws.keys("q")
            time.sleep(0.3)

        # 3. Verify mouse footer confirmation and Enter confirmation remove only Harbor records while preserving project dirs.
        ws.resize(160, 45)
        ws.keys("C-b", "a")
        ws.wait("Search sessions")
        ws.keys("Down")
        click("More", from_bottom=True)
        ws.wait("Actions for")
        click("Remove record")
        ws.wait("Codex history is kept.")
        time.sleep(0.3)
        click("Remove record", from_bottom=True)
        ws.wait("Search sessions")
        assert len(json.loads(sessions_path.read_text(encoding="utf-8"))) == 3
        assert (root / "project-0").is_dir()
        assert (root / "project-2").is_dir()

        ws.keys("Down")
        ws.keys("x")
        ws.wait("Codex history is kept.")
        time.sleep(0.3)
        ws.keys("Enter")
        ws.wait("Search sessions")
        assert len(json.loads(sessions_path.read_text(encoding="utf-8"))) == 2
        assert (root / "project-1").is_dir()

        print("PASS: review_popup verified across 160x45, 100x30, 80x24, 60x24")
    finally:
        try:
            if ws is not None:
                ws.close()
        except Exception:
            pass
        try:
            discovery.shutdown()
            discovery.server_close()
        except Exception:
            pass
        if root is not None:
            shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
