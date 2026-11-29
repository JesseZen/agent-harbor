#!/usr/bin/env python3
"""Isolated Herdr 0.9.5 / tmux 4-size acceptance for popup top-right Back/Close controls."""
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
    # Account for emoji presentation sequences used in Harbor titles.
    total = 0
    i = 0
    while i < len(text):
        ch = text[i]
        if i + 1 < len(text) and ord(text[i + 1]) == 0xFE0F:
            total += 2
            i += 2
            continue
        if ord(ch) in (0x2693, 0x1F6A2, 0x1F9E9, 0x1F426, 0x1F464):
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

    root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-header-popup-", dir="/tmp")).resolve()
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
            time.sleep(0.18)
            return
        for k in items:
            tm("send-keys", "-t", "app:0.0", k)
            time.sleep(0.2 if k == "Escape" else 0.12)

    def popup_header_row():
        lines = capture().splitlines()
        for idx, line in enumerate(lines):
            if "┌popup" in line and idx + 1 < len(lines):
                return idx + 1, lines[idx + 1]
        raise AssertionError(f"popup border not found in:\n{capture()}")

    def click_header_glyph(glyph: str, row_offset: int = 0):
        row_idx, line = popup_header_row()
        pos = line.rfind(glyph)
        assert pos >= 0, f"glyph {glyph!r} not found in popup header row: {line!r}"
        col_1based = str_cells(line[:pos]) + 1
        row_1based = row_idx + 1 + row_offset
        tm(
            "send-keys",
            "-t",
            "app:0.0",
            "-l",
            f"\x1b[<0;{col_1based};{row_1based}M\x1b[<0;{col_1based};{row_1based}m",
        )
        time.sleep(0.35)

    def snapshot(name, cols):
        if not out_dir:
            return
        raw = tm("capture-pane", "-e", "-p", "-t", "app:0.0")
        raw_root = str(root)
        padded_fixture = "/fixture" + "_" * max(0, len(raw_root) - len("/fixture"))
        raw = raw.replace(raw_root, padded_fixture)
        (out_dir / f"{name}-{cols}.ansi").write_text(raw)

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

        # Record owned Herdr socket inode inside fixture namespace before any stop/cleanup.
        for candidate in (root / "harbor/herdr/config").rglob("herdr.sock"):
            st = candidate.stat()
            recorded_herdr_sock = candidate
            recorded_herdr_inode = (st.st_dev, st.st_ino)
            break
        assert recorded_herdr_sock is not None, "failed to locate fixture Herdr socket"

        # Seed active/stopped + archived sessions so Sessions, Details, Confirm, and Archived all have real content.
        records = []
        for i, (name, archived) in enumerate([
            ("Header Controls Verification", False),
            ("Secondary Review Target", False),
            ("Archived Old Experiment", True),
        ]):
            proj = root / f"project-{i}"
            proj.mkdir()
            rec = {
                "version": 2,
                "id": f"{i + 1:032x}",
                "name": name,
                "working_directory": str(proj),
                "cli": "codex",
                "mode": "local",
                "recovery": "ready",
                "started": False,
                "archived": archived,
                "created_at": "2026-11-28T00:00:00Z",
            }
            if archived:
                rec["archived_at"] = "2026-11-28T01:00:00Z"
            records.append(rec)
        (root / "harbor/sessions.json").write_text(json.dumps(records))

        for idx, (cols, rows) in enumerate([(160, 45), (100, 30), (80, 24), (60, 24)]):
            tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
            time.sleep(0.35)

            # 1. Open Sessions root tab: only ✕, no ←.
            keys("C-b", "a")
            wait("Header Cont")
            _, hline = popup_header_row()
            assert "✕" in hline and "←" not in hline, f"{cols}x{rows} sessions header wrong: {hline!r}"
            snapshot("header-sessions", cols)

            # On 160x45, verify New session workbench renders both ← and ✕ and ← returns to Sessions.
            if idx == 0:
                keys("n")
                wait("New session")
                _, new_hline = popup_header_row()
                assert "←" in new_hline and "✕" in new_hline, f"New session missing ←/✕: {new_hline!r}"
                click_header_glyph("←")
                wait("Header Cont")

            # 2. Open Session details (`i`), scroll down, verify header stays pinned and click `←` returns to Sessions.
            keys("i")
            wait("Session details")
            keys("Down", "Down", "Down")
            _, dline = popup_header_row()
            assert "Session details" in dline or "Session" in dline, f"{cols}x{rows} detail title scrolled away: {dline!r}"
            assert "←" in dline and "✕" in dline, f"{cols}x{rows} detail missing ←/✕: {dline!r}"
            snapshot("header-details", cols)
            click_header_glyph("←")
            wait("Header Cont")

            # 3. Open Archived (`g`), activate `/` search and type text, click `←` -> 1-click return to Sessions.
            keys("g")
            wait("Archived")
            _, aline = popup_header_row()
            assert "←" in aline and "✕" in aline, f"{cols}x{rows} archived missing ←/✕: {aline!r}"
            keys("/")
            keys("-l", "Old")
            snapshot("header-archived", cols)
            click_header_glyph("←")
            wait("Header Cont")

            # 4. Open Remove record confirm (`x`), click `✕` -> closes ENTIRE popup without deleting session!
            keys("x")
            wait("Remove")
            _, cline = popup_header_row()
            assert "←" in cline and "✕" in cline, f"{cols}x{rows} confirm missing ←/✕: {cline!r}"
            snapshot("header-confirm", cols)
            click_header_glyph("✕")
            wait_absent("┌popup")
            assert len(json.loads((root / "harbor/sessions.json").read_text())) == 3, "✕ unexpectedly deleted session!"

            # 5. Reopen popup (`C-b a`), switch to Settings (`,`), test `✕` close (including unsaved-changes guard on 160x45).
            keys("C-b", "a")
            wait("Header Cont")
            keys(",")
            wait("Herdr prefix")
            _, sline = popup_header_row()
            assert "✕" in sline and "←" not in sline, f"{cols}x{rows} settings overview wrong: {sline!r}"
            snapshot("header-settings", cols)

            if idx == 0:
                # Open Harbor shortcut bindings subpage (`←` + `✕` present).
                keys("Enter")
                wait("Add shortcut")
                _, sbline = popup_header_row()
                assert "←" in sbline and "✕" in sbline, f"settings bindings missing ←/✕: {sbline!r}"
                snapshot("header-settings-sub", cols)
                # Click `←` to return to Settings overview.
                click_header_glyph("←")
                wait("Workspace shortcuts")
                # Move down to Mobile width threshold (7 downs from Prefix -> Harbor -> Magpie -> New -> Settings -> Profiles -> CLI -> Mobile)
                # Easier: search "Mobile", Enter, press Enter to toggle preset (marks unsaved!), then open `?` Help and click `✕`!
                keys("/")
                keys("-l", "Mobile")
                keys("Enter")
                keys("Enter")  # toggles Mobile width threshold -> unsaved change!
                keys("?")
                wait("Settings help")
                click_header_glyph("✕")
                # 1st click on ✕ with unsaved changes returns to overview and shows red Unsaved changes warning!
                wait("Unsaved changes")
                assert "┌popup" in capture(), "1st ✕ click discarded unsaved settings without warning!"
                snapshot("header-settings-unsaved", cols)
                # 2nd click on ✕ discards and closes the entire Harbor popup!
                click_header_glyph("✕")
                wait_absent("┌popup")
            else:
                # Verify row-1 blank touch-tolerance click directly below ✕ closes popup on narrow/mobile sizes.
                click_header_glyph("✕", row_offset=1)
                wait_absent("┌popup")

        print("PASS: header_controls_popup verified across 160x45, 100x30, 80x24, 60x24")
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
