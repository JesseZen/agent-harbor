#!/usr/bin/env python3
"""Isolated Herdr 0.9.5 / tmux 4-size acceptance for Sessions parent-child tree & roll-up."""
import argparse
import json
import os
import pathlib
import shlex
import shutil
import subprocess
import tempfile
import time
import unicodedata


def parse_args():
    p = argparse.ArgumentParser()
    p.add_argument("--binary", required=True, help="Candidate agent-harbor native binary")
    p.add_argument("--herdr", required=True, help="Bundled native herdr 0.9.5 binary")
    p.add_argument("--codex", required=True, help="Native codex binary")
    p.add_argument("--output", default="", help="Optional directory to save sanitized ANSI frames")
    return p.parse_args()


def is_native_binary(path: pathlib.Path) -> bool:
    head = path.read_bytes()[:4]
    return head in (b"\x7fELF", b"\xcf\xfa\xed\xfe", b"\xca\xfe\xba\xbe")


def cell_width(ch: str) -> int:
    if unicodedata.combining(ch):
        return 0
    if unicodedata.east_asian_width(ch) in ("W", "F"):
        return 2
    return 1


def str_cells(text: str) -> int:
    total = 0
    i = 0
    while i < len(text):
        ch = text[i]
        if i + 1 < len(text) and ord(text[i + 1]) == 0xFE0F:
            total += 2
            i += 2
            continue
        if ord(ch) in (0x2693, 0x1F6A2, 0x1F4CC):
            total += 2
        else:
            total += cell_width(ch)
        i += 1
    return total


def main():
    a = parse_args()
    binary = pathlib.Path(a.binary).resolve()
    herdr = pathlib.Path(a.herdr).resolve()
    codex = pathlib.Path(a.codex).resolve()
    assert is_native_binary(binary), f"harbor must be native binary: {binary}"
    assert is_native_binary(herdr), f"herdr must be native binary: {herdr}"
    assert is_native_binary(codex), f"codex must be native binary: {codex}"

    root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-hier-popup-", dir="/tmp")).resolve()
    root.chmod(0o700)
    out_dir = pathlib.Path(a.output).resolve() if a.output else None
    if out_dir:
        out_dir.mkdir(parents=True, exist_ok=True)

    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "PS1": "$ ",
        "LANG": "en_US.UTF-8",
        "COLORTERM": "truecolor",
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
        (root / leaf).mkdir(mode=0o700)
        env[key] = str(root / leaf)

    (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n")
    (root / "bin").mkdir(mode=0o700)
    shutil.copy2(binary, root / "bin/agent-harbor")
    shutil.copy2(herdr, root / "bin/herdr")
    shutil.copy2(codex, root / "bin/codex")
    for name in ("agent-harbor", "herdr", "codex"):
        (root / "bin" / name).chmod(0o700)

    env["PATH"] = str(root / "bin") + ":" + env["PATH"]
    env["AGENT_HARBOR_HERDR_BIN"] = str(root / "bin/herdr")
    env["AGENT_HARBOR_BRIDGE_HOME"] = str(root / "harbor")

    tmux = shutil.which("tmux")
    assert tmux, "tmux is required"
    sock = str(root / "tmux.sock")
    recorded_herdr_inode = None
    recorded_herdr_sock = None

    def run(args, check=True):
        return subprocess.run(list(map(str, args)), env=env, text=True, capture_output=True, check=check)

    def tm(*args):
        return run([tmux, "-S", sock, *args]).stdout

    def capture():
        return tm("capture-pane", "-p", "-t", "app:0.0")

    def wait(text, timeout=20.0):
        end = time.time() + timeout
        while time.time() < end:
            out = capture()
            if text in out:
                return out
            time.sleep(0.15)
        raise RuntimeError(f"timed out waiting for {text!r}\n---\n{capture()}")

    def wait_absent(text, timeout=10.0):
        end = time.time() + timeout
        while time.time() < end:
            out = capture()
            if text not in out:
                return out
            time.sleep(0.15)
        raise RuntimeError(f"timed out waiting for {text!r} to disappear\n---\n{capture()}")

    def keys(*items):
        if items and items[0] == "-l":
            tm("send-keys", "-t", "app:0.0", *items)
            time.sleep(0.22)
            return
        for k in items:
            tm("send-keys", "-t", "app:0.0", k)
            time.sleep(0.25 if k in ("Escape", "Space") else 0.14)

    def snapshot(name, cols):
        if not out_dir:
            return
        raw = tm("capture-pane", "-e", "-p", "-t", "app:0.0")
        raw_root = str(root)
        padded_fixture = "/fixture" + "_" * max(0, len(raw_root) - len("/fixture"))
        raw = raw.replace(raw_root, padded_fixture)
        (out_dir / f"{name}-{cols}.ansi").write_text(raw)

    def find_row_with(needle: str):
        for idx, line in enumerate(capture().splitlines()):
            # Prefer rows inside the popup box where needle appears in the left list area.
            if "Stopped" in line and needle in line and "📌" not in line and "▸" not in line and "▾" not in line:
                continue
            if needle in line:
                return idx, line
        raise AssertionError(f"row containing {needle!r} not found in:\n{capture()}")

    def click_glyph_on_row(needle: str, glyph: str):
        row_idx, line = find_row_with(needle)
        pos = line.find(glyph)
        assert pos >= 0, f"glyph {glyph!r} not found on row {line!r}"
        col_1based = str_cells(line[:pos]) + 1
        row_1based = row_idx + 1
        tm(
            "send-keys",
            "-t",
            "app:0.0",
            "-l",
            f"\x1b[<0;{col_1based};{row_1based}M\x1b[<0;{col_1based};{row_1based}m",
        )
        time.sleep(0.35)

    try:
        launcher = root / "launch.sh"
        launcher.write_text(
            "#!/bin/sh\n"
            + "".join(f"export {k}={shlex.quote(v)}\n" for k, v in env.items())
            + "agent-harbor\nprintf 'exit %s\\n' \"$?\"\nexec /bin/sh\n"
        )
        launcher.chmod(0o700)

        tm("new-session", "-d", "-s", "app", "-x", "160", "-y", "45", str(launcher))
        wait("Harbor ^B a")

        for candidate in (root / "harbor/herdr/config").rglob("herdr.sock"):
            st = candidate.stat()
            recorded_herdr_sock = candidate
            recorded_herdr_inode = (st.st_dev, st.st_ino)
            break
        assert recorded_herdr_sock is not None, "failed to locate fixture Herdr socket"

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
        (root / "harbor/sessions.json").write_text(json.dumps(records))
        (root / "harbor/session_organization.json").write_text(json.dumps({
            "version": 1,
            "entries": {id_solo: {"pinned": True}},
        }))

        for idx, (cols, rows) in enumerate([(160, 45), (100, 30), (80, 24), (60, 24)]):
            tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
            time.sleep(0.35)

            keys("C-b", "a")
            wait("支付模块重构")

            # Verify vertical alignment of top-level solo and parent status glyphs (`□`).
            _, solo_line = find_row_with("线上报警排查")
            _, pay_line = find_row_with("支付模块重构")
            solo_col = str_cells(solo_line[:solo_line.index("□")])
            pay_col = str_cells(pay_line[:pay_line.index("□")])
            assert solo_col == pay_col, f"{cols}x{rows} misaligned dots: solo={solo_col} pay={pay_col}\n{solo_line}\n{pay_line}"
            assert "▸" in pay_line, f"{cols}x{rows} stopped parent should start collapsed: {pay_line!r}"
            snapshot("hier-collapsed", cols)

            # Move down to 支付模块重构 and expand via Space (revealing children).
            keys("Down", "Space")
            wait("重写下")
            out_exp = capture()
            assert "├─" in out_exp, f"{cols}x{rows} missing ├─ tree connector:\n{out_exp}"
            if cols >= 100:
                assert "└▸" in out_exp, f"{cols}x{rows} missing └▸ nested fold connector:\n{out_exp}"
            snapshot("hier-expanded", cols)

            if idx == 0:
                # Expand @audit -> @log, verify nested ▾ and depth-2 └─, then open Details on @log.
                keys("Down", "Down", "Space")  # b1 -> b2 (@audit), expand @audit -> @log
                wait("拉取审计日志")
                out_deep = capture()
                assert "└▾" in out_deep and "└─" in out_deep, f"missing nested expand connectors:\n{out_deep}"
                keys("Down", "i")
                wait("Session details")
                det = capture()
                assert "Lineage" in det and "支付模块重构" in det and "@log" in det, f"details missing lineage:\n{det}"
                snapshot("hier-details", cols)
                keys("Escape")
                wait("拉取审计日志")

                # Toggle Flat view (`t`) and back to Tree (`t`).
                keys("t")
                wait("Sessions: flat view")
                flat_out = capture()
                assert "├─" not in flat_out, f"flat view still showed tree connectors:\n{flat_out}"
                snapshot("hier-flat", cols)
                keys("t")
                wait("Sessions: tree view")
                wait("├─")

                # Move back to 支付模块重构 and click its fold glyph ▾ -> folds WITHOUT opening confirm!
                keys("Up", "Up", "Up")
                click_glyph_on_row("支付模块重构", "▾")
                wait("⚠1 +3")
                assert "┌popup" in capture() and "Confirm" not in capture(), "clicking fold glyph opened session!"

            # Close popup cleanly with q.
            keys("q")
            wait_absent("┌popup")

        print("PASS: sessions_hierarchy_popup verified across 160x45, 100x30, 80x24, 60x24")
    finally:
        try:
            if (
                recorded_herdr_sock is not None
                and recorded_herdr_sock.exists()
                and str(recorded_herdr_sock.resolve()).startswith(str(root) + os.sep)
            ):
                st = recorded_herdr_sock.stat()
                if (st.st_dev, st.st_ino) == recorded_herdr_inode:
                    run([root / "bin/agent-harbor", "stop"], check=False)
        except Exception:
            pass
        try:
            run([tmux, "-S", sock, "kill-server"], check=False)
        except Exception:
            pass
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
