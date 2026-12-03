#!/usr/bin/env python3
"""Isolated Herdr 0.9.5 / tmux 4-size acceptance for Sessions parent-child tree, roll-up, fold click, and header controls."""

from __future__ import annotations

import argparse
import json
import pathlib
import shutil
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
    p.add_argument("--binary", required=True, help="Candidate agent-harbor native binary")
    p.add_argument("--herdr", required=True, help="Bundled native herdr 0.9.5 binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI frames")
    p.add_argument("--no-color", action="store_true")
    p.add_argument("--ascii", action="store_true")
    return p.parse_args()


def main():
    a = parse_args()
    binary = verify_native_binary(a.binary, "--binary")
    herdr = verify_native_binary(a.herdr, "--herdr")
    codex = verify_native_binary(a.codex, "--codex")

    root: pathlib.Path | None = None
    ws: PopupWorkspace | None = None
    out_dir = pathlib.Path(a.output).resolve() if a.output else None

    try:
        root = make_canonical_tempdir("harbor-hier-popup-", "/tmp")

        env = {
            "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
            "TERM": "xterm-256color",
            "SHELL": "/bin/sh",
            "PS1": "$ ",
            "LANG": "en_US.UTF-8",
            "COLORTERM": "truecolor",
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
        shutil.copy2(binary, harbor_bin)
        shutil.copy2(herdr, herdr_bin)
        shutil.copy2(codex, bin_dir / "codex")
        for name in ("agent-harbor", "herdr", "codex"):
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

        collapsed_glyph = ">" if a.ascii else "▸"
        expanded_glyph = "v" if a.ascii else "▾"
        branch_tok = "|-" if a.ascii else "├─"
        nested_collapsed_tok = "`>" if a.ascii else "└▸"
        nested_expanded_tok = "`v" if a.ascii else "└▾"
        leaf_last_tok = "`-" if a.ascii else "└─"
        rollup_tok = "!1 +3" if a.ascii else "⚠1 +3"
        back_glyph = "<" if a.ascii else "←"
        close_glyph = "x" if a.ascii else "✕"

        def find_row_with(needle: str):
            for idx, line in enumerate(ws.capture().splitlines()):
                if "Stopped" in line and needle in line and "📌" not in line and collapsed_glyph not in line and expanded_glyph not in line:
                    continue
                if needle in line:
                    return idx, line
            raise AssertionError(f"row containing {needle!r} not found in:\n{ws.capture()}")

        def click_glyph_on_row(needle: str, glyph: str):
            lines = ws.capture().splitlines()
            popup_left_col = 0
            for ln in lines:
                bpos = ln.find("┌popup")
                if bpos >= 0:
                    popup_left_col = str_cells(ln[: bpos + 1])
                    break
            row_idx, line = find_row_with(needle)
            inner_start = 0
            for i in range(len(line)):
                if str_cells(line[:i]) >= popup_left_col:
                    inner_start = i
                    break
            needle_idx = line.index(needle, inner_start)
            # rfind between popup left edge and session name selects the fold glyph rather than any leading '>' cursor.
            pos = line.rfind(glyph, inner_start, needle_idx)
            assert pos >= 0, f"glyph {glyph!r} not found before {needle!r} on row {line!r}"
            col_1based = str_cells(line[:pos]) + 1
            row_1based = row_idx + 1
            ws.tm(
                "send-keys",
                "-t",
                "app:0.0",
                "-l",
                f"\x1b[<0;{col_1based};{row_1based}M\x1b[<0;{col_1based};{row_1based}m",
            )
            time.sleep(0.35)

        ws.launch(cols=160, rows=45)

        proj_pay = root / "pay-service"
        proj_web = root / "web-app"
        proj_pay.mkdir()
        proj_web.mkdir()

        def mk(sid, name, proj, created, parent="", root_id="", role="", pinned=False, recovery="ready", started=False):
            r = {
                "version": 2,
                "id": sid,
                "name": name,
                "working_directory": str(proj),
                "cli": "codex",
                "mode": "local",
                "recovery": recovery,
                "started": started,
                "pinned": pinned,
                "created_at": created,
            }
            if parent:
                r["parent_session_id"] = parent
            if root_id:
                r["root_session_id"] = root_id
            if role:
                r["role"] = role
            return r

        id_solo = "00000000000000000000000000000001"
        id_pay = "00000000000000000000000000000010"
        id_api = "00000000000000000000000000000011"
        id_audit = "00000000000000000000000000000012"
        id_log = "00000000000000000000000000000013"
        id_web = "00000000000000000000000000000020"
        id_css = "00000000000000000000000000000021"
        id_docs = "00000000000000000000000000000022"

        records = [
            mk(id_solo, "线上报警排查", proj_pay, "2026-11-28T05:00:00Z", pinned=True),
            mk(id_pay, "支付模块重构", proj_pay, "2026-11-28T04:00:00Z"),
            mk(id_api, "重写下单接口", proj_pay, "2026-11-28T03:50:00Z", parent=id_pay, root_id=id_pay, role="api"),
            mk(id_audit, "安全审查", proj_pay, "2026-11-28T03:40:00Z", parent=id_pay, root_id=id_pay, role="audit", recovery="needs_review", started=True),
            mk(id_log, "拉取审计日志", proj_pay, "2026-11-28T03:30:00Z", parent=id_audit, root_id=id_pay, role="log"),
            mk(id_web, "登录页改版", proj_web, "2026-11-28T02:00:00Z"),
            mk(id_css, "样式调整", proj_web, "2026-11-28T01:50:00Z", parent=id_web, root_id=id_web, role="css"),
            mk(id_docs, "接口文档", proj_web, "2026-11-28T01:40:00Z", parent=id_web, root_id=id_web, role="docs"),
        ]
        (bridge_home / "sessions.json").write_text(json.dumps(records), encoding="utf-8")
        (bridge_home / "session_organization.json").write_text(
            json.dumps({"version": 1, "entries": {id_solo: {"pinned": True}}}),
            encoding="utf-8",
        )

        for idx, (cols, rows) in enumerate(OUTER_SIZES):
            ws.resize(cols, rows)

            ws.keys("C-b", "a")
            ws.wait("支付模块重构")

            # Verify vertical alignment of top-level solo and parent status glyphs (`□` in Unicode).
            _, solo_line = find_row_with("线上报警排查")
            _, pay_line = find_row_with("支付模块重构")
            if not a.ascii:
                solo_col = str_cells(solo_line[: solo_line.index("□")])
                pay_col = str_cells(pay_line[: pay_line.index("□")])
                assert solo_col == pay_col, f"{cols}x{rows} misaligned dots: solo={solo_col} pay={pay_col}\n{solo_line}\n{pay_line}"
            assert collapsed_glyph in pay_line, f"{cols}x{rows} stopped parent should start collapsed: {pay_line!r}"
            ws.snapshot("hier-collapsed", cols)

            # Move down to 支付模块重构 and expand via Space (revealing children).
            ws.keys("Down", "Space")
            ws.wait("重写下")
            out_exp = ws.capture()
            assert branch_tok in out_exp, f"{cols}x{rows} missing {branch_tok!r} tree connector:\n{out_exp}"
            if cols >= 100:
                assert nested_collapsed_tok in out_exp, f"{cols}x{rows} missing {nested_collapsed_tok!r} nested fold connector:\n{out_exp}"
            ws.snapshot("hier-expanded", cols)

            if idx == 0:
                # Expand @audit -> @log, verify nested connectors, open Details on @log, return via header Back (← / <).
                ws.keys("Down", "Down", "Space")  # b1 -> b2 (@audit), expand @audit -> @log
                ws.wait("拉取审计日志")
                out_deep = ws.capture()
                assert nested_expanded_tok in out_deep and leaf_last_tok in out_deep, f"missing nested expand connectors:\n{out_deep}"
                ws.keys("Down", "i")
                ws.wait("Session details")
                det = ws.capture()
                assert "Lineage" in det and "支付模块重构" in det and "@log" in det, f"details missing lineage:\n{det}"
                detail_lines = det.splitlines()
                border_col = next(str_cells(row[: row.rindex("│")]) for row in detail_lines if "Herdr agent" in row)
                recovery_row = next(row for row in detail_lines if "RECOVERY" in row)
                assert str_cells(recovery_row[: recovery_row.rindex("│")]) == border_col, recovery_row
                assert "Not started" in det and "not_started" not in det, det
                ws.snapshot("hier-details", cols)
                ws.click_header_glyph(back_glyph)
                ws.wait("拉取审计日志")

                # Toggle Flat view (`t`) and back to Tree (`t`).
                ws.keys("t")
                ws.wait("Sessions: flat view")
                flat_out = ws.capture()
                assert branch_tok not in flat_out, f"flat view still showed tree connectors:\n{flat_out}"
                ws.snapshot("hier-flat", cols)
                ws.keys("t")
                ws.wait("Sessions: tree view")
                ws.wait(branch_tok)

                # Move back to 支付模块重构 and click its fold glyph -> folds WITHOUT opening confirm!
                ws.keys("Up", "Up", "Up")
                click_glyph_on_row("支付模块重构", expanded_glyph)
                ws.wait(rollup_tok)
                assert "┌popup" in ws.capture() and "Confirm" not in ws.capture(), "clicking fold glyph opened session!"

            # Close popup cleanly via header Close control (✕ / x).
            ws.click_header_glyph(close_glyph)
            ws.wait_for(lambda s: "┌popup" not in s, f"popup closed via header Close at {cols}x{rows}")

        print("PASS: sessions_hierarchy_popup verified across 160x45, 100x30, 80x24, 60x24")
    finally:
        if ws is not None:
            try:
                ws.close()
            except Exception:
                pass
        if root is not None:
            shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
