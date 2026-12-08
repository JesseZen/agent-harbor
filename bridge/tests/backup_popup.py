#!/usr/bin/env python3
"""Isolated Herdr 0.9.5 / tmux 4-size acceptance for Settings -> Snapshots & backup."""

import argparse
import getpass
import hashlib
import json
import os
import pathlib
import re
import shlex
import shutil
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time
import unicodedata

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

OUTER_SIZES = ((160, 45), (100, 30), (80, 24), (60, 24))

# Deterministic self-contained Python fake restic used only when neither --restic
# nor a system `restic` on PATH is available. Implements the exact commands and
# JSON envelopes exercised by Harbor's backup/restore engine and popup UI.
FAKE_RESTIC_SCRIPT = r'''#!/usr/bin/env python3
"""Deterministic local-repository restic fixture for Harbor popup smoke tests."""

import datetime
import hashlib
import json
import os
import pathlib
import shutil
import sys


def err_exit(code: int, message: str):
    sys.stderr.write(message + "\n")
    raise SystemExit(code)


def read_password() -> str:
    pw_file = os.environ.get("RESTIC_PASSWORD_FILE", "")
    if pw_file and os.path.isfile(pw_file):
        with open(pw_file, "r", encoding="utf-8") as fh:
            return fh.read().rstrip("\r\n")
    pw = os.environ.get("RESTIC_PASSWORD", "")
    if pw:
        return pw.rstrip("\r\n")
    err_exit(12, "missing RESTIC_PASSWORD_FILE")
    return ""


def parse_global(argv):
    repo = os.environ.get("RESTIC_REPOSITORY", "")
    rest = []
    i = 0
    while i < len(argv):
        arg = argv[i]
        if arg in ("-r", "--repo"):
            if i + 1 >= len(argv):
                err_exit(1, "missing -r argument")
            repo = argv[i + 1]
            i += 2
        elif arg.startswith("--repo="):
            repo = arg.split("=", 1)[1]
            i += 1
        elif arg in ("-o", "--option", "--cache-dir", "-p", "--password-file", "--password-command"):
            i += 2
        elif arg.startswith(("--option=", "--cache-dir=", "--password-file=", "--password-command=")):
            i += 1
        elif arg in ("--no-cache", "--no-lock", "--insecure-tls", "--quiet", "-q", "--verbose", "-v"):
            i += 1
        elif arg == "--json":
            rest.append(arg)
            i += 1
        else:
            rest.extend(argv[i:])
            break
    if not repo:
        err_exit(1, "missing repository")
    return pathlib.Path(repo), rest


def verify_repo(repo: pathlib.Path, password: str):
    cfg_path = repo / "config"
    if not cfg_path.is_file():
        err_exit(10, "repository does not exist")
    try:
        cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
    except Exception:
        err_exit(1, "corrupt repository config")
    pw_hash = hashlib.sha256(password.encode("utf-8")).hexdigest()
    if cfg.get("password_sha256") != pw_hash:
        err_exit(12, "wrong password")
    return cfg


def load_snapshots(repo: pathlib.Path):
    snaps_dir = repo / "snapshots"
    if not snaps_dir.is_dir():
        return []
    items = []
    for p in sorted(snaps_dir.glob("*.json")):
        try:
            items.append(json.loads(p.read_text(encoding="utf-8")))
        except Exception:
            continue
    items.sort(key=lambda s: (s.get("time", ""), s.get("id", "")))
    return items


def find_snapshot(repo: pathlib.Path, ref: str):
    snaps = load_snapshots(repo)
    if ref == "latest" and snaps:
        return snaps[-1]
    matches = [s for s in snaps if s.get("id", "").startswith(ref.lower())]
    if len(matches) == 1:
        return matches[0]
    err_exit(1, f"snapshot not found: {ref}")
    return None


def next_snapshot_id(repo: pathlib.Path, seed: str) -> str:
    counter_path = repo / ".counter"
    seq = 0
    if counter_path.is_file():
        try:
            seq = int(counter_path.read_text(encoding="utf-8").strip())
        except Exception:
            seq = 0
    seq += 1
    counter_path.write_text(f"{seq}\n", encoding="utf-8")
    raw = f"{seq}:{seed}:{os.getpid()}".encode("utf-8")
    return hashlib.sha256(raw).hexdigest()


def copy_entry(src: pathlib.Path, data_root: pathlib.Path):
    copied_files = 0
    copied_bytes = 0
    if not src.exists() and not src.is_symlink():
        return 0, 0
    abs_src = pathlib.Path(os.path.normpath(os.path.abspath(str(src))))
    rel = str(abs_src).lstrip("/")
    dst = data_root / rel
    if abs_src.is_symlink():
        dst.parent.mkdir(parents=True, exist_ok=True)
        if dst.exists() or dst.is_symlink():
            dst.unlink()
        os.symlink(os.readlink(abs_src), dst)
        return 1, 0
    if abs_src.is_dir():
        dst.mkdir(parents=True, exist_ok=True)
        for root, dirs, files in os.walk(abs_src, followlinks=False):
            root_path = pathlib.Path(root)
            rel_dir = str(root_path).lstrip("/")
            (data_root / rel_dir).mkdir(parents=True, exist_ok=True)
            real_dirs = []
            for dname in sorted(dirs):
                dpath = root_path / dname
                if dpath.is_symlink():
                    c_f, c_b = copy_entry(dpath, data_root)
                    copied_files += c_f
                    copied_bytes += c_b
                else:
                    real_dirs.append(dname)
            dirs[:] = real_dirs
            for name in sorted(files):
                fpath = root_path / name
                c_f, c_b = copy_entry(fpath, data_root)
                copied_files += c_f
                copied_bytes += c_b
        return copied_files, copied_bytes
    if abs_src.is_file():
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(abs_src, dst)
        return 1, abs_src.stat().st_size
    return 0, 0


def cmd_init(repo: pathlib.Path, password: str):
    if (repo / "config").is_file():
        err_exit(1, "repository already initialized")
    repo.mkdir(parents=True, exist_ok=True)
    (repo / "snapshots").mkdir(parents=True, exist_ok=True)
    (repo / "data").mkdir(parents=True, exist_ok=True)
    cfg = {
        "version": 2,
        "id": hashlib.sha256(str(repo).encode("utf-8")).hexdigest(),
        "password_sha256": hashlib.sha256(password.encode("utf-8")).hexdigest(),
    }
    (repo / "config").write_text(json.dumps(cfg, indent=2) + "\n", encoding="utf-8")
    print(f"created restic repository {cfg['id'][:10]} at {repo}")


def cmd_cat(repo: pathlib.Path, password: str, args):
    cfg = verify_repo(repo, password)
    if args and args[0] == "config":
        print(json.dumps({"version": cfg["version"], "id": cfg["id"]}))
        return
    err_exit(1, f"unsupported cat target: {args}")


def cmd_snapshots(repo: pathlib.Path, password: str, args):
    verify_repo(repo, password)
    tag_filters = []
    i = 0
    while i < len(args):
        if args[i] == "--tag" and i + 1 < len(args):
            tag_filters.append([t for t in args[i + 1].split(",") if t])
            i += 2
        elif args[i].startswith("--tag="):
            tag_filters.append([t for t in args[i].split("=", 1)[1].split(",") if t])
            i += 1
        else:
            i += 1
    snaps = load_snapshots(repo)
    if tag_filters:
        filtered = []
        for s in snaps:
            stags = set(s.get("tags", []))
            if any(all(t in stags for t in group) for group in tag_filters):
                filtered.append(s)
        snaps = filtered
    out = []
    for s in snaps:
        item = {
            "id": s["id"],
            "short_id": s["id"][:8],
            "time": s["time"],
            "hostname": s.get("hostname", "fixture-host"),
            "tags": s.get("tags", []),
            "paths": s.get("paths", []),
        }
        if s.get("original"):
            item["original"] = s["original"]
        out.append(item)
    print(json.dumps(out))


def cmd_backup(repo: pathlib.Path, password: str, args):
    verify_repo(repo, password)
    tags = []
    files_from_raw = []
    files_from_verbatim = []
    paths = []
    i = 0
    end_opts = False
    while i < len(args):
        a = args[i]
        if end_opts:
            paths.append(a)
            i += 1
        elif a == "--":
            end_opts = True
            i += 1
        elif a == "--json":
            i += 1
        elif a == "--tag" and i + 1 < len(args):
            tags.extend(t for t in args[i + 1].split(",") if t)
            i += 2
        elif a.startswith("--tag="):
            tags.extend(t for t in a.split("=", 1)[1].split(",") if t)
            i += 1
        elif a in ("--parent", "-H", "--host", "--cache-dir", "-o", "--option", "--exclude", "--exclude-file", "--iexclude") and i + 1 < len(args):
            i += 2
        elif a.startswith(("--parent=", "--host=", "--cache-dir=", "--option=", "--exclude=", "--exclude-file=", "--iexclude=")):
            i += 1
        elif a == "--files-from-raw" and i + 1 < len(args):
            files_from_raw.append(args[i + 1])
            i += 2
        elif a.startswith("--files-from-raw="):
            files_from_raw.append(a.split("=", 1)[1])
            i += 1
        elif a in ("--files-from-verbatim", "--files-from") and i + 1 < len(args):
            files_from_verbatim.append(args[i + 1])
            i += 2
        elif a.startswith("--files-from-verbatim="):
            files_from_verbatim.append(a.split("=", 1)[1])
            i += 1
        elif a.startswith("--files-from="):
            files_from_verbatim.append(a.split("=", 1)[1])
            i += 1
        elif a.startswith("-"):
            i += 1
        else:
            paths.append(a)
            i += 1

    now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ")
    snap_id = next_snapshot_id(repo, f"backup:{now}:{','.join(tags)}")
    data_root = repo / "data" / snap_id
    data_root.mkdir(parents=True, exist_ok=True)

    total_files = 0
    total_bytes = 0
    recorded_paths = []
    seen_recorded = set()

    def record_path(p_str: str):
        cleaned = os.path.normpath(os.path.abspath(p_str))
        if cleaned not in seen_recorded:
            seen_recorded.add(cleaned)
            recorded_paths.append(cleaned)
        return pathlib.Path(cleaned)

    for raw_list in files_from_raw:
        raw_bytes = pathlib.Path(raw_list).read_bytes()
        for entry in raw_bytes.split(b"\x00"):
            if not entry:
                continue
            p = record_path(entry.decode("utf-8"))
            c_f, c_b = copy_entry(p, data_root)
            total_files += c_f
            total_bytes += c_b

    for verb_list in files_from_verbatim:
        for line in pathlib.Path(verb_list).read_text(encoding="utf-8").splitlines():
            if not line:
                continue
            p = record_path(line)
            c_f, c_b = copy_entry(p, data_root)
            total_files += c_f
            total_bytes += c_b

    for p_str in paths:
        p = record_path(p_str)
        c_f, c_b = copy_entry(p, data_root)
        total_files += c_f
        total_bytes += c_b

    meta = {
        "id": snap_id,
        "short_id": snap_id[:8],
        "data_id": snap_id,
        "time": now,
        "hostname": os.uname().nodename,
        "tags": tags,
        "paths": recorded_paths,
    }
    (repo / "snapshots" / f"{snap_id}.json").write_text(json.dumps(meta, indent=2) + "\n", encoding="utf-8")
    summary = {
        "message_type": "summary",
        "snapshot_id": snap_id,
        "data_added": total_bytes,
        "total_files_processed": total_files,
    }
    print(json.dumps(summary))


def cmd_ls(repo: pathlib.Path, password: str, args):
    verify_repo(repo, password)
    positional = []
    end_opts = False
    for a in args:
        if end_opts:
            positional.append(a)
        elif a == "--":
            end_opts = True
        elif not a.startswith("-"):
            positional.append(a)
    if not positional:
        err_exit(1, "missing snapshot id for ls")
    snap = find_snapshot(repo, positional[0])
    filters = [p.rstrip("/") for p in positional[1:]]
    data_root = repo / "data" / snap.get("data_id", snap["id"])
    print(json.dumps({
        "message_type": "snapshot",
        "struct_type": "snapshot",
        "id": snap["id"],
        "short_id": snap["id"][:8],
        "time": snap.get("time", ""),
        "hostname": snap.get("hostname", "fixture-host"),
        "tags": snap.get("tags", []),
        "paths": snap.get("paths", []),
    }))
    if not data_root.is_dir():
        return
    for root, dirs, files in os.walk(data_root, followlinks=False):
        dirs.sort()
        files.sort()
        root_p = pathlib.Path(root)
        real_dirs = []
        for dname in dirs:
            full = root_p / dname
            rel = full.relative_to(data_root)
            abs_path = "/" + rel.as_posix()
            if full.is_symlink():
                if not filters or any(abs_path == f or abs_path.startswith(f + "/") for f in filters):
                    print(json.dumps({
                        "message_type": "node",
                        "struct_type": "node",
                        "name": dname,
                        "type": "symlink",
                        "path": abs_path,
                        "size": 0,
                    }))
            else:
                real_dirs.append(dname)
                if not filters or any(abs_path == f or abs_path.startswith(f + "/") for f in filters):
                    print(json.dumps({
                        "message_type": "node",
                        "struct_type": "node",
                        "name": dname,
                        "type": "dir",
                        "path": abs_path,
                    }))
        dirs[:] = real_dirs
        for name in files:
            full = root_p / name
            rel = full.relative_to(data_root)
            abs_path = "/" + rel.as_posix()
            if filters and not any(abs_path == f or abs_path.startswith(f + "/") for f in filters):
                continue
            node_type = "symlink" if full.is_symlink() else "file"
            size = 0 if full.is_symlink() else full.stat().st_size
            print(json.dumps({
                "message_type": "node",
                "struct_type": "node",
                "name": name,
                "type": node_type,
                "path": abs_path,
                "size": size,
            }))


def cmd_dump(repo: pathlib.Path, password: str, args):
    verify_repo(repo, password)
    positional = []
    end_opts = False
    for a in args:
        if end_opts:
            positional.append(a)
        elif a == "--":
            end_opts = True
        elif not a.startswith("-"):
            positional.append(a)
    if len(positional) < 2:
        err_exit(1, "dump requires snapshot id and file path")
    snap = find_snapshot(repo, positional[0])
    target_rel = positional[1].lstrip("/")
    data_root = repo / "data" / snap.get("data_id", snap["id"])
    target = data_root / target_rel
    if not target.is_file():
        err_exit(1, f"file not found in snapshot: {positional[1]}")
    sys.stdout.buffer.write(target.read_bytes())


def cmd_tag(repo: pathlib.Path, password: str, args):
    verify_repo(repo, password)
    add_tags = []
    remove_tags = []
    positional = []
    i = 0
    while i < len(args):
        a = args[i]
        if a == "--add" and i + 1 < len(args):
            add_tags.extend(t for t in args[i + 1].split(",") if t)
            i += 2
        elif a.startswith("--add="):
            add_tags.extend(t for t in a.split("=", 1)[1].split(",") if t)
            i += 1
        elif a == "--remove" and i + 1 < len(args):
            remove_tags.extend(t for t in args[i + 1].split(",") if t)
            i += 2
        elif a.startswith("--remove="):
            remove_tags.extend(t for t in a.split("=", 1)[1].split(",") if t)
            i += 1
        elif a.startswith("-"):
            i += 1
        else:
            positional.append(a)
            i += 1
    if not positional:
        err_exit(1, "tag requires snapshot id")
    snap = find_snapshot(repo, positional[0])
    old_id = snap["id"]
    tags = [t for t in snap.get("tags", []) if t not in remove_tags]
    for t in add_tags:
        if t not in tags:
            tags.append(t)
    new_id = next_snapshot_id(repo, f"tag:{old_id}:{','.join(tags)}")
    new_meta = dict(snap)
    new_meta["id"] = new_id
    new_meta["short_id"] = new_id[:8]
    new_meta["original"] = snap.get("original") or old_id
    new_meta["tags"] = tags
    (repo / "snapshots" / f"{new_id}.json").write_text(json.dumps(new_meta, indent=2) + "\n", encoding="utf-8")
    old_path = repo / "snapshots" / f"{old_id}.json"
    if old_path.exists():
        old_path.unlink()


def cmd_restore(repo: pathlib.Path, password: str, args):
    verify_repo(repo, password)
    target = ""
    positional = []
    i = 0
    while i < len(args):
        a = args[i]
        if a in ("-t", "--target") and i + 1 < len(args):
            target = args[i + 1]
            i += 2
        elif a.startswith("--target="):
            target = a.split("=", 1)[1]
            i += 1
        elif a.startswith("-"):
            i += 1
        else:
            positional.append(a)
            i += 1
    if not positional or not target:
        err_exit(1, "restore requires snapshot id and --target")
    snap = find_snapshot(repo, positional[0])
    data_root = repo / "data" / snap.get("data_id", snap["id"])
    dst_root = pathlib.Path(target)
    dst_root.mkdir(parents=True, exist_ok=True)
    if data_root.is_dir():
        for root, dirs, files in os.walk(data_root, followlinks=False):
            root_p = pathlib.Path(root)
            rel_dir = root_p.relative_to(data_root)
            (dst_root / rel_dir).mkdir(parents=True, exist_ok=True)
            real_dirs = []
            for dname in sorted(dirs):
                src_d = root_p / dname
                if src_d.is_symlink():
                    dst_d = dst_root / rel_dir / dname
                    if dst_d.exists() or dst_d.is_symlink():
                        dst_d.unlink()
                    os.symlink(os.readlink(src_d), dst_d)
                else:
                    real_dirs.append(dname)
            dirs[:] = real_dirs
            for name in sorted(files):
                src_f = root_p / name
                dst_f = dst_root / rel_dir / name
                if src_f.is_symlink():
                    if dst_f.exists() or dst_f.is_symlink():
                        dst_f.unlink()
                    os.symlink(os.readlink(src_f), dst_f)
                else:
                    shutil.copy2(src_f, dst_f)


def cmd_forget(repo: pathlib.Path, password: str, args):
    verify_repo(repo, password)
    print("[]")


def main():
    if len(sys.argv) >= 2 and sys.argv[1] == "version":
        print("restic 0.18.0-fixture (fake)")
        return
    repo, rest = parse_global(sys.argv[1:])
    if not rest:
        err_exit(1, "missing restic subcommand")
    cmd, sub_args = rest[0], rest[1:]
    password = read_password()
    if cmd == "init":
        cmd_init(repo, password)
    elif cmd == "cat":
        cmd_cat(repo, password, sub_args)
    elif cmd == "snapshots":
        cmd_snapshots(repo, password, sub_args)
    elif cmd == "backup":
        cmd_backup(repo, password, sub_args)
    elif cmd == "ls":
        cmd_ls(repo, password, sub_args)
    elif cmd == "dump":
        cmd_dump(repo, password, sub_args)
    elif cmd == "tag":
        cmd_tag(repo, password, sub_args)
    elif cmd == "restore":
        cmd_restore(repo, password, sub_args)
    elif cmd == "forget":
        cmd_forget(repo, password, sub_args)
    else:
        err_exit(1, f"unsupported restic command: {cmd}")


if __name__ == "__main__":
    main()
'''

SYNTHETIC_CLAUDE_SCRIPT = r'''#!/bin/sh
case "$*" in
--version) echo '2.1.332 (Claude Code)';;
'auth status --json')
    printf '{"loggedIn":false,"configDirectory":"%s"}\n' "${CLAUDE_CONFIG_DIR:-/tmp}"
    exit 1;;
'agents --json') echo '[]';;
*)
    printf 'CLAUDE_FIXTURE_READY %s\n' "$*"
    read -r _;;
esac
'''


def parse_args():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=pathlib.Path, help="Candidate native agent-harbor binary")
    parser.add_argument("--herdr", required=True, type=pathlib.Path, help="Verified native herdr 0.9.5 binary")
    parser.add_argument("--codex", type=pathlib.Path, default=None, help="Optional native codex binary")
    parser.add_argument("--restic", type=pathlib.Path, default=None, help="Optional restic executable")
    parser.add_argument("--work-root", type=pathlib.Path, default=pathlib.Path("/tmp"), help="Parent directory for isolated fixture state")
    parser.add_argument("--output", type=pathlib.Path, default=None, help="Optional directory to save sanitized ANSI captures")
    return parser.parse_args()


def verify_native_executable(path: pathlib.Path, label: str) -> pathlib.Path:
    resolved = path.resolve(strict=True)
    if not resolved.is_file() or not os.access(resolved, os.X_OK):
        raise RuntimeError(f"{label} is not an executable regular file: {resolved}")
    with resolved.open("rb") as fh:
        magic = fh.read(4)
    if magic not in NATIVE_MAGICS:
        raise RuntimeError(
            f"{label} ({resolved}) is not a native ELF/Mach-O binary (magic={magic!r}); refusing wrapper scripts"
        )
    return resolved


def verify_executable(path: pathlib.Path, label: str) -> pathlib.Path:
    resolved = path.resolve(strict=True)
    if not resolved.is_file() or not os.access(resolved, os.X_OK):
        raise RuntimeError(f"{label} is not an executable regular file: {resolved}")
    return resolved


def canonical_pwd(directory: pathlib.Path) -> pathlib.Path:
    out = subprocess.check_output(["/bin/sh", "-c", "cd -- \"$1\" && pwd -P", "sh", str(directory)], text=True).strip()
    return pathlib.Path(out)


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
        if ord(ch) in (0x2693, 0x1F6A2, 0x1F9E9, 0x1F426, 0x1F464):
            total += 2
        else:
            total += cell_width(ch)
        i += 1
    return total


ANSI_CSI_RE = re.compile(r"(\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\))")


def sanitize_ansi(raw: str, replacements: list[tuple[str, str]], scrub_words: list[str]) -> str:
    """Replace host paths/identifiers outside ANSI escape sequences while preserving cell width."""
    parts = ANSI_CSI_RE.split(raw)
    out = []
    for idx, chunk in enumerate(parts):
        if idx % 2 == 1:
            out.append(chunk)
            continue
        text = chunk
        for old, new in replacements:
            if old:
                text = text.replace(old, new)
        for word in scrub_words:
            if word and len(word) >= 3:
                text = re.sub(re.escape(word), lambda m: "x" * len(m.group(0)), text, flags=re.IGNORECASE)
        out.append(text)
    return "".join(out)


def find_owned_herdr_socket(root: pathlib.Path):
    root_resolved = root.resolve(strict=True)
    for sock in root_resolved.rglob("herdr.sock"):
        try:
            st = sock.lstat()
            parent = sock.parent.resolve(strict=True)
            if stat.S_ISSOCK(st.st_mode) and (parent == root_resolved or parent.is_relative_to(root_resolved)):
                return sock, (st.st_dev, st.st_ino)
        except OSError:
            continue
    return None, None


RESTIC_GATE_WRAPPER = r'''#!__PYTHON__
"""Fixture-only restic wrapper that optionally pauses one subcommand for busy/pending UI checks."""

import json
import os
import pathlib
import sys
import time

REAL_BIN = __REAL_BIN__
GATE_FILE = __GATE_FILE__


def extract_subcommand(argv):
    i = 0
    while i < len(argv):
        a = argv[i]
        if a in ("-r", "--repo", "-o", "--option", "--cache-dir", "-p", "--password-file", "--password-command"):
            i += 2
        elif a.startswith("-"):
            i += 1
        else:
            return a
    return ""


def main():
    gate_path = pathlib.Path(GATE_FILE)
    if gate_path.is_file():
        try:
            gate = json.loads(gate_path.read_text(encoding="utf-8"))
        except Exception:
            gate = None
        if isinstance(gate, dict) and extract_subcommand(sys.argv[1:]) == gate.get("cmd"):
            entered = gate.get("entered")
            if entered:
                try:
                    pathlib.Path(entered).write_text("entered\n", encoding="utf-8")
                except OSError:
                    pass
            release = gate.get("release")
            deadline = time.monotonic() + float(gate.get("timeout", 15.0))
            while release and not pathlib.Path(release).exists() and time.monotonic() < deadline:
                time.sleep(0.05)
    os.execv(REAL_BIN, [REAL_BIN, *sys.argv[1:]])


if __name__ == "__main__":
    main()
'''


def main():
    args = parse_args()
    binary_src = verify_native_executable(args.binary, "--binary")
    herdr_src = verify_native_executable(args.herdr, "--herdr")
    codex_src = verify_native_executable(args.codex, "--codex") if args.codex else None

    work_root = canonical_pwd(args.work_root)
    if not work_root.is_dir():
        raise RuntimeError(f"--work-root is not a directory: {work_root}")

    out_dir = args.output.resolve() if args.output else None
    if out_dir is not None:
        out_dir.mkdir(parents=True, exist_ok=True)

    raw_root = pathlib.Path(tempfile.mkdtemp(prefix="harbor-backup-popup-", dir=str(work_root)))
    raw_root.chmod(0o700)
    root = canonical_pwd(raw_root)

    # Keep tmux socket & runtime paths well below macOS 104-byte AF_UNIX limit.
    short_sock_dir = None
    if len(str(root / "tmux.sock")) > 80:
        raw_short = pathlib.Path(tempfile.mkdtemp(prefix="ahbp-", dir="/tmp"))
        raw_short.chmod(0o700)
        short_sock_dir = canonical_pwd(raw_short)
        tmux_socket = short_sock_dir / "t.sock"
        sock_owner_root = short_sock_dir
    else:
        tmux_socket = root / "tmux.sock"
        sock_owner_root = root

    tmux = shutil.which("tmux")
    if not tmux:
        shutil.rmtree(root, ignore_errors=True)
        if short_sock_dir is not None:
            shutil.rmtree(short_sock_dir, ignore_errors=True)
        raise RuntimeError("tmux is required")

    env = {
        "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
        "TERM": "xterm-256color",
        "SHELL": "/bin/sh",
        "PS1": "$ ",
        "LANG": "en_US.UTF-8",
        "COLORTERM": "truecolor",
        "DISABLE_AUTOUPDATER": "1",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
        "DISABLE_TELEMETRY": "1",
    }
    for key, leaf in (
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
        ("CLAUDE_CONFIG_DIR", "claude"),
    ):
        d = root / leaf
        d.mkdir(mode=0o700)
        env[key] = str(d)

    if short_sock_dir is not None:
        short_rt = short_sock_dir / "rt"
        short_rt.mkdir(mode=0o700)
        env["XDG_RUNTIME_DIR"] = str(short_rt)
        env["TMUX_TMPDIR"] = str(short_sock_dir)

    (root / "codex/config.toml").write_text("check_for_update_on_startup = false\n", encoding="utf-8")
    bin_dir = root / "bin"
    bin_dir.mkdir(mode=0o700)

    harbor_bin = bin_dir / "agent-harbor"
    herdr_bin = bin_dir / "herdr"
    shutil.copy2(binary_src, harbor_bin)
    shutil.copy2(herdr_src, herdr_bin)
    harbor_bin.chmod(0o700)
    herdr_bin.chmod(0o700)

    if codex_src is not None:
        codex_bin = bin_dir / "codex"
        shutil.copy2(codex_src, codex_bin)
        codex_bin.chmod(0o700)
    else:
        claude_stub = bin_dir / "claude"
        claude_stub.write_text(SYNTHETIC_CLAUDE_SCRIPT, encoding="utf-8")
        claude_stub.chmod(0o700)

    # Resolve restic: explicit --restic -> real restic on ambient PATH -> deterministic Python fake.
    restic_kind = "fake"
    restic_real_bin = bin_dir / "restic-real"
    if args.restic is not None:
        restic_src = verify_executable(args.restic, "--restic")
        shutil.copy2(restic_src, restic_real_bin)
        restic_real_bin.chmod(0o700)
        restic_kind = f"explicit ({restic_src})"
    else:
        system_restic = shutil.which("restic")
        if system_restic:
            restic_src = verify_executable(pathlib.Path(system_restic), "PATH restic")
            shutil.copy2(restic_src, restic_real_bin)
            restic_real_bin.chmod(0o700)
            restic_kind = f"system ({restic_src})"
        else:
            fake_text = FAKE_RESTIC_SCRIPT.replace("#!/usr/bin/env python3", f"#!{sys.executable}", 1)
            restic_real_bin.write_text(fake_text, encoding="utf-8")
            restic_real_bin.chmod(0o700)
            restic_kind = "deterministic Python fake"

    gate_file = root / "restic-gate.json"
    restic_bin = bin_dir / "restic"
    restic_bin.write_text(
        RESTIC_GATE_WRAPPER.replace("__PYTHON__", sys.executable)
        .replace("__REAL_BIN__", repr(str(restic_real_bin)))
        .replace("__GATE_FILE__", repr(str(gate_file))),
        encoding="utf-8",
    )
    restic_bin.chmod(0o700)

    bridge_home = root / "harbor"
    bridge_home.mkdir(mode=0o700)
    marker = bridge_home / ".agent-harbor-bridge"
    marker.write_text("agent-harbor-bridge-state-v1\n", encoding="utf-8")
    marker.chmod(0o600)

    project_dir = root / "project"
    project_dir.mkdir(mode=0o700)
    (project_dir / "README.md").write_text("# Backup Popup Fixture\n", encoding="utf-8")

    secrets_dir = root / "secrets"
    secrets_dir.mkdir(mode=0o700)
    pw_file = secrets_dir / "repo.pw"
    pw_file.write_text("harbor-popup-smoke-passphrase-v1\n", encoding="utf-8")
    pw_file.chmod(0o600)

    repo_dir = root / "backup-repo"

    env["PATH"] = f"{bin_dir}:{env['PATH']}"
    env["AGENT_HARBOR_HERDR_BIN"] = str(herdr_bin)
    env["AGENT_HARBOR_BRIDGE_HOME"] = str(bridge_home)
    env["AGENT_HARBOR_RESTIC_BIN"] = str(restic_bin)

    recorded_herdr_socket = (None, None)
    recorded_tmux_socket = (None, None)
    workspace_service = None

    def run(cmd, check=True, timeout=30, env_overrides=None):
        res = subprocess.run(
            list(map(str, cmd)),
            env=env | (env_overrides or {}),
            cwd=str(project_dir),
            text=True,
            capture_output=True,
            timeout=timeout,
            check=False,
        )
        if check and res.returncode != 0:
            raise RuntimeError(
                f"command failed ({res.returncode}): {' '.join(map(str, cmd))}\nstdout:\n{res.stdout}\nstderr:\n{res.stderr}"
            )
        return res

    def tm(*tmux_args, check=True):
        return run([tmux, "-f", "/dev/null", "-S", str(tmux_socket), *tmux_args], check=check).stdout

    def capture(color=False):
        return tm("capture-pane", "-ep" if color else "-p", "-t", "app:0.0")

    def wait_for(predicate, label, timeout=25.0):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            screen = capture()
            if predicate(screen):
                return screen
            time.sleep(0.15)
        raise RuntimeError(f"timed out waiting for {label}\n---\n{capture()}")

    def wait_text(text, timeout=25.0):
        return wait_for(lambda s: text in s, f"text {text!r}", timeout=timeout)

    def wait_absent(text, timeout=15.0):
        return wait_for(lambda s: text not in s, f"absence of {text!r}", timeout=timeout)

    def keys(*items):
        if items and items[0] == "-l":
            tm("send-keys", "-t", "app:0.0", *items)
            time.sleep(0.18)
            return
        for k in items:
            tm("send-keys", "-t", "app:0.0", k)
            time.sleep(0.22 if k in ("Escape", "Enter") else 0.14)

    def popup_header_row():
        lines = capture().splitlines()
        for idx, line in enumerate(lines):
            if "┌popup" in line and idx + 1 < len(lines):
                return idx + 1, lines[idx + 1]
        raise AssertionError(f"popup border not found in:\n{capture()}")

    def click_header_glyph(glyph: str):
        row_idx, line = popup_header_row()
        pos = line.rfind(glyph)
        assert pos >= 0, f"glyph {glyph!r} not found in popup header row: {line!r}"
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

    def save_ansi(name: str, cols: int):
        if out_dir is None:
            return
        raw = capture(color=True)
        root_str = str(root)
        padded_root = "/fixture" + "x" * max(0, len(root_str) - len("/fixture"))
        work_str = str(work_root)
        padded_work = "/work" + "x" * max(0, len(work_str) - len("/work"))
        replacements = [(root_str, padded_root)]
        if work_str != root_str and len(work_str) > 4:
            replacements.append((work_str, padded_work))
        scrub_words = [os.uname().nodename.split(".")[0], getpass.getuser()]
        sanitized = sanitize_ansi(raw, replacements, scrub_words)
        (out_dir / f"{name}-{cols}.ansi").write_text(sanitized, encoding="utf-8")

    def open_snapshots_from_settings():
        keys("C-b", ",")
        wait_for(lambda s: "Search settings" in s or "Workspace shortcuts" in s, "Settings overview")
        keys("/")
        keys("-l", "Snapshots")
        wait_text("Snapshots & bac")
        keys("Enter")
        keys("Enter")
        wait_text("Configuration")
        wait_text("Repository")

    try:
        herdr_ver = run([herdr_bin, "--version"]).stdout.strip()
        assert herdr_ver == "herdr 0.9.5", f"expected native herdr 0.9.5, got {herdr_ver!r}"

        launcher = root / "launch.sh"
        launcher.write_text(
            "#!/bin/sh\n"
            + "".join(f"export {k}={shlex.quote(v)}\n" for k, v in env.items())
            + f"{shlex.quote(str(harbor_bin))}\n"
            + "printf 'exit %s\\n' \"$?\"\n"
            + "exec /bin/sh\n",
            encoding="utf-8",
        )
        launcher.chmod(0o700)

        tm("new-session", "-d", "-s", "app", "-x", "160", "-y", "45", "-c", str(project_dir), str(launcher))
        t_st = tmux_socket.lstat()
        assert stat.S_ISSOCK(t_st.st_mode), f"expected isolated tmux socket at {tmux_socket}"
        recorded_tmux_socket = (tmux_socket, (t_st.st_dev, t_st.st_ino))

        herdr_dir = bridge_home / "herdr"
        herdr_wrapper = herdr_dir / "bin" / "herdr"

        def herdr_ui_ready(screen: str) -> bool:
            nonlocal recorded_herdr_socket
            if recorded_herdr_socket[0] is None and herdr_dir.is_dir():
                recorded_herdr_socket = find_owned_herdr_socket(herdr_dir)
            if recorded_herdr_socket[0] is None:
                return False
            if not any(tok in screen for tok in ("Harbor ^B a", "⚓ F2", "agents")):
                return False
            if herdr_wrapper.exists():
                return run([herdr_wrapper, "pane", "list"], check=False, timeout=10).returncode == 0
            return True

        wait_for(herdr_ui_ready, "Herdr 0.9.5 UI readiness & owned herdr.sock", timeout=35.0)
        assert recorded_herdr_socket[0] is not None, "failed to record fixture-owned Herdr socket under <bridgeHome>/herdr/"

        # 1. Open Settings -> Snapshots & backup -> verify unconfigured state.
        open_snapshots_from_settings()
        wait_text("Not configured")
        wait_text("Configure a repository above")
        _, uncfg_header = popup_header_row()
        assert "←" in uncfg_header and "✕" in uncfg_header, f"missing ←/✕ in unconfigured backup header: {uncfg_header!r}"
        save_ansi("backup-unconfigured", 160)
        click_header_glyph("✕")
        wait_absent("┌popup")
        print(f"PASS unconfigured Snapshots & backup view verified (restic: {restic_kind})", flush=True)

        # 2. Configure repository via CLI (`ah backup init`) + create a snapshot (`ah backup now`).
        init_res = json.loads(
            run(
                [
                    harbor_bin,
                    "backup",
                    "init",
                    "--repo",
                    str(repo_dir),
                    "--password-file",
                    str(pw_file),
                    "--json",
                ],
                timeout=60,
            ).stdout
        )
        assert init_res["repository"] == str(repo_dir), init_res
        run([harbor_bin, "backup", "config", "--add-project", str(project_dir), "--json"], timeout=30)

        now_res = json.loads(run([harbor_bin, "backup", "now", "--json"], timeout=60).stdout)
        snap_short_id = now_res.get("short_id") or now_res.get("snapshot_id", "")[:8]
        assert len(snap_short_id) == 8, f"unexpected snapshot result: {now_res}"
        print(f"PASS CLI backup init + snapshot {snap_short_id} created", flush=True)

        # 3. Exercise all 4 outer viewport sizes: 160x45, 100x30, 80x24, 60x24.
        for cols, rows in OUTER_SIZES:
            tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
            time.sleep(0.35)

            open_snapshots_from_settings()
            # Ensure async overview & snapshots load completes; refresh once if needed.
            wait_for(
                lambda s: "Loading…" not in s and "Loading snapshots…" not in s and "Recent snapshots" in s,
                f"{cols}x{rows} Snapshots & backup loaded",
                timeout=25.0,
            )
            screen_main = capture()
            if "1 snapshot" not in screen_main and snap_short_id not in screen_main:
                keys("r")
                wait_for(
                    lambda s: "1 snapshot" in s or snap_short_id in s,
                    f"{cols}x{rows} snapshot list populated",
                    timeout=20.0,
                )

            _, main_header = popup_header_row()
            assert "←" in main_header and "✕" in main_header, f"{cols}x{rows} main header missing ←/✕: {main_header!r}"
            save_ansi("backup-main", cols)

            # Step Schedule: cursor starts on Repository (row 0) -> Down to Schedule (row 1) -> Right (5m) -> Right (15m).
            keys("Down")
            keys("Right")
            wait_text("5m")
            keys("Right")
            wait_text("15m")
            # Return Schedule to Manual so navigation / ← / Esc stays clean across all 4 sizes.
            keys("Left")
            keys("Left")
            wait_text("Manual")

            # Move cursor from Schedule (row 1) down 5 rows to snapshot 0 (AutoStop -> PreUpdate -> Projects -> Creds -> snap:0).
            keys("Down", "Down", "Down", "Down", "Down")
            wait_text(snap_short_id, timeout=15.0)
            keys("Enter")

            # Inspect snapshot rollback confirmation showing [1] and [2].
            wait_for(
                lambda s: "[1]" in s and "[2]" in s and "Inspecting snapshot manifest" not in s,
                f"{cols}x{rows} rollback confirmation preview",
                timeout=25.0,
            )
            inspect_screen = capture()
            assert "Preview failed" not in inspect_screen, f"{cols}x{rows} rollback preview failed:\n{inspect_screen}"
            impact = " ".join(" ".join(line.split("│")[-2].split()) for line in inspect_screen.splitlines() if line.count("│") >= 2)
            assert "Restore Harbor state & Profiles only" in impact, inspect_screen
            assert "Overwrite project files and restore Harbor state & Profiles" in impact, inspect_screen
            _, inspect_header = popup_header_row()
            assert "←" in inspect_header and "✕" in inspect_header, f"{cols}x{rows} inspect header missing ←/✕: {inspect_header!r}"
            save_ansi("backup-inspect", cols)

            # Cancel rollback confirmation with Esc -> back to Snapshots & backup main.
            keys("Escape")
            wait_text("Configuration")
            wait_text("Repository")

            # Test top-right ← returns to Settings overview (no ←, only ✕).
            click_header_glyph("←")
            wait_for(lambda s: "Snapshots & bac" in s and "Configuration" not in s, f"{cols}x{rows} Settings after ←")
            _, settings_header = popup_header_row()
            assert "✕" in settings_header and "←" not in settings_header, (
                f"{cols}x{rows} Settings overview header wrong after ←: {settings_header!r}"
            )

            # Re-enter Snapshots & backup and verify top-right ✕ closes entire popup.
            keys("Enter")
            wait_text("Configuration")
            click_header_glyph("✕")
            wait_absent("┌popup")
            print(f"PASS Snapshots & backup popup verified at {cols}x{rows}", flush=True)

        # 4. P2-2: Verify clicking ✕ while busy (backup mutation in flight) does NOT kill the popup,
        #    and resizing across all 4 viewport sizes while rollback preview is pending keeps layout intact.
        tm("resize-window", "-t", "app:0", "-x", "160", "-y", "45")
        time.sleep(0.35)
        open_snapshots_from_settings()
        wait_for(
            lambda s: "Loading…" not in s and "Loading snapshots…" not in s and "Recent snapshots" in s,
            "Snapshots & backup ready before busy-close check",
            timeout=25.0,
        )

        def arm_restic_gate(cmd_name: str):
            entered = root / f"gate-{cmd_name}.entered"
            release = root / f"gate-{cmd_name}.release"
            for p in (entered, release, gate_file):
                if p.exists():
                    p.unlink()
            gate_file.write_text(
                json.dumps({"cmd": cmd_name, "entered": str(entered), "release": str(release), "timeout": 15.0}),
                encoding="utf-8",
            )
            return entered, release

        def clear_restic_gate(*paths):
            for p in (*paths, gate_file):
                if p.exists():
                    try:
                        p.unlink()
                    except OSError:
                        pass

        # 4a. Slow backup mutation in flight (`busy`): clicking ✕ must NOT close the popup mid-mutation.
        bkp_entered, bkp_release = arm_restic_gate("backup")
        try:
            keys("b")
            wait_for(
                lambda s: "Running backup snapshot" in s and bkp_entered.exists(),
                "slow backup mutation in flight",
                timeout=20.0,
            )
            click_header_glyph("✕")
            time.sleep(0.45)
            busy_screen = capture()
            assert "┌popup" in busy_screen, f"clicking ✕ killed popup while backup mutation was busy:\n{busy_screen}"
            assert "Running backup snapshot" in busy_screen or "Snapshots & backup" in busy_screen, (
                f"popup left busy backup state prematurely after ✕:\n{busy_screen}"
            )
            bkp_release.write_text("go\n", encoding="utf-8")
            wait_for(
                lambda s: "Running backup snapshot" not in s and "Loading…" not in s and ("2 snapshots" in s or "Snapshot " in s),
                "slow backup mutation completed cleanly",
                timeout=25.0,
            )
        finally:
            bkp_release.write_text("go\n", encoding="utf-8")
            clear_restic_gate(bkp_entered, bkp_release)
        print("PASS busy-close guard verified: ✕ ignored while backup mutation is in flight", flush=True)

        # 4b. Pending preview resize check across all 4 sizes (160x45, 100x30, 80x24, 60x24).
        # Re-open cleanly to guarantee cursor starts at row 0 (Repository), then open snapshot 0 while `dump` is paused.
        click_header_glyph("✕")
        wait_absent("┌popup")
        open_snapshots_from_settings()
        wait_for(
            lambda s: "Loading…" not in s and "Loading snapshots…" not in s and "Recent snapshots" in s,
            "Snapshots & backup ready before pending-preview resize check",
            timeout=25.0,
        )
        # Cursor starts on Repository (0) -> 6 downs to snapshot 0 (Schedule, AutoStop, PreUpdate, Projects, Creds, snap:0).
        keys("Down", "Down", "Down", "Down", "Down", "Down")
        prev_entered, prev_release = arm_restic_gate("dump")
        try:
            keys("Enter")
            wait_for(
                lambda s: "Inspecting snapshot manifest" in s and prev_entered.exists(),
                "pending rollback preview in flight",
                timeout=20.0,
            )
            for cols, rows in OUTER_SIZES:
                tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
                time.sleep(0.35)
                pending_screen = capture()
                assert "┌popup" in pending_screen, f"popup disappeared during pending preview resize to {cols}x{rows}:\n{pending_screen}"
                _, pending_header = popup_header_row()
                assert "←" in pending_header and "✕" in pending_header, (
                    f"{cols}x{rows} pending preview header missing ←/✕: {pending_header!r}"
                )
                assert "Preview failed" not in pending_screen, (
                    f"{cols}x{rows} pending preview failed during resize:\n{pending_screen}"
                )
                assert "Inspecting snapshot manifest" in pending_screen or "[1]" in pending_screen, (
                    f"{cols}x{rows} pending preview layout broken during resize:\n{pending_screen}"
                )
            prev_release.write_text("go\n", encoding="utf-8")
            wait_for(
                lambda s: "[1]" in s and "[2]" in s and "Inspecting snapshot manifest" not in s,
                "rollback preview completed cleanly after 4-size pending resize",
                timeout=25.0,
            )
            finished_screen = capture()
            assert "Preview failed" not in finished_screen, f"rollback preview failed after pending resize:\n{finished_screen}"
        finally:
            prev_release.write_text("go\n", encoding="utf-8")
            clear_restic_gate(prev_entered, prev_release)
        keys("Escape")
        wait_text("Configuration")
        click_header_glyph("✕")
        wait_absent("┌popup")
        print("PASS pending-preview 4-size resize verified across 160x45, 100x30, 80x24, 60x24", flush=True)

        # An old workspace owns a second repository, as after rebuilding a devbox.
        old_bridge = root / "old-harbor"
        old_bridge.mkdir(mode=0o700)
        old_marker = old_bridge / marker.name
        shutil.copy2(marker, old_marker)
        old_env = {"AGENT_HARBOR_BRIDGE_HOME": str(old_bridge)}
        old_repo = root / "foreign-backups" / "devbox-main"
        run([harbor_bin, "backup", "init", "--repo", old_repo, "--password-file", pw_file], env_overrides=old_env)

        def old_snapshot():
            return json.loads(run([harbor_bin, "backup", "now", "--json"], env_overrides=old_env).stdout)["short_id"]

        first = old_snapshot()
        cfg_path = bridge_home / "backup" / "backup.json"
        original = cfg_path.read_bytes()
        tm("resize-window", "-t", "app:0", "-x", "160", "-y", "45")
        open_snapshots_from_settings()
        keys("c")
        wait_text("Initialize repo")
        keys("End", "C-u")
        keys("-l", str(old_repo))
        keys("Tab", "Tab", "End", "C-u")
        keys("-l", str(pw_file))
        keys("Enter")
        wait_text("Take over backup writes")
        wait_text(first)
        wait_text("ah restore first")
        keys("Enter")
        assert cfg_path.read_bytes() == original
        for cols, rows in OUTER_SIZES:
            tm("resize-window", "-t", "app:0", "-x", str(cols), "-y", str(rows))
            wait_for(
                lambda screen: first in screen
                and "Stop backups on the old workspace" in screen
                and "Take over writes" in screen
                and any(
                    "Take over backup writes" in line and "←" in line and "✕" in line
                    for line in screen.splitlines()
                ),
                f"{cols}x{rows} writer review and fixed footer",
            )
            save_ansi("backup-writer-review", cols)
        keys("Escape")
        wait_text("Initialize repo")
        assert cfg_path.read_bytes() == original
        keys("Enter")
        wait_text(first)
        newer = old_snapshot()
        keys("y")
        wait_text(newer)
        assert cfg_path.read_bytes() == original
        keys("y")
        wait_text("Configuration")
        cfg = json.loads(cfg_path.read_bytes())
        assert cfg["repository"] == str(old_repo) and cfg["write_authorized"], cfg
        print("PASS foreign repository takeover at four sizes, cancel, and review after a new snapshot", flush=True)

        # Replacing the workspace through the popup suspends the writer.
        workspace_service = subprocess.Popen(
            [harbor_bin, "_workspace-service"], env=env, cwd=project_dir, stdin=subprocess.DEVNULL,
        )
        service_socket = bridge_home / "runtime/workspace.sock"
        if len(os.fsencode(service_socket)) >= 104:
            digest = hashlib.sha256(os.fsencode(bridge_home)).hexdigest()[:32]
            service_socket = pathlib.Path("/tmp").resolve() / f"ah-{os.getuid()}" / f"workspace-{digest}.sock"
        deadline = time.monotonic() + 8
        while time.monotonic() < deadline and not service_socket.is_socket() and workspace_service.poll() is None:
            time.sleep(0.05)
        assert workspace_service.poll() is None and service_socket.is_socket(), "isolated workspace service did not start"
        tm("resize-window", "-t", "app:0", "-x", "160", "-y", "45")
        wait_text("2 snapshots")
        keys(*(["Down"] * 6))
        wait_text("Replace workspace")
        keys("w")
        wait_text("Workspace replacement")
        keys("1")
        wait_text("Sessions to stop: none")
        keys("Enter")
        wait_text("Workspace replaced", timeout=60.0)
        db_path = bridge_home / "runtime/workspace.sqlite"
        with sqlite3.connect(db_path) as db:
            (replacement_id,) = db.execute(
                "SELECT id FROM restore_jobs WHERE json_extract(CAST(request AS TEXT), '$.mode') = ? AND phase = ?",
                ("replace_current_workspace", "committed"),
            ).fetchone()
        replacement = json.loads(run([harbor_bin, "workspace", "restore-status", replacement_id]).stdout)
        old_state = pathlib.Path(replacement["result"]["old_state_archive"])
        assert old_state.is_relative_to(bridge_home) and (old_state / "state/profiles.json").exists()
        assert not (bridge_home / "backup/replace-jobs").exists()
        assert not json.loads(cfg_path.read_bytes())["write_authorized"]
        wait_text("Take over & back up")
        keys("b")
        wait_text("Take over backup writes")
        wait_text(newer)
        latest = old_snapshot()
        keys("y")
        wait_text(latest)
        assert not json.loads(cfg_path.read_bytes())["write_authorized"]
        keys("y")
        wait_for(lambda screen: "Snapshot " in screen and " created (" in screen, "takeover snapshot created")
        cfg = json.loads(cfg_path.read_bytes())
        assert cfg["write_authorized"], cfg
        snapshots = json.loads(run([harbor_bin, "backup", "snapshots", "--json"]).stdout)
        assert len(snapshots) == 4, snapshots
        assert snapshots[0]["workspace_id"] == cfg["writer_workspace_id"], snapshots[0]
        print("PASS workspace replacement pauses writes and takeover creates a snapshot after a fresh confirmation", flush=True)

        rollback_id = "1234567890abcdef1234567890abcdef"
        command = [harbor_bin, "backup", "replace-rollback", "--job-id", replacement_id, "--operation-id", rollback_id, "--yes", "--json"]
        rollback = json.loads(run(command).stdout)
        assert rollback["request"]["job_id"] == rollback_id
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            receipt = json.loads(run([harbor_bin, "workspace", "restore-status", rollback_id]).stdout)
            if receipt["phase"] not in ("checking", "extracting", "restoring_projects", "switching"):
                break
            time.sleep(0.1)
        assert receipt["phase"] == "committed", receipt
        assert receipt["result"]["target_workspace_id"] == replacement["result"]["target_workspace_id"]
        assert not json.loads(cfg_path.read_bytes())["write_authorized"]
        replay = json.loads(run(command).stdout)
        assert replay["status"] == "succeeded" and replay["result"] == receipt["result"], replay
        print("PASS replaced workspace archive restored and replayed through the shared SQLite operation API", flush=True)

        print("PASS backup_popup 4-size acceptance complete", flush=True)
    finally:
        if workspace_service is not None and workspace_service.poll() is None:
            workspace_service.terminate()
            try:
                workspace_service.wait(timeout=5)
            except subprocess.TimeoutExpired:
                workspace_service.kill()
                workspace_service.wait(timeout=5)
        # Verify Herdr socket ownership strictly inside fixture root before stopping.
        try:
            sock_path, sock_id = recorded_herdr_socket
            if sock_path is not None and sock_id is not None and sock_path.exists():
                st = sock_path.lstat()
                sock_parent = sock_path.parent.resolve(strict=True)
                if (
                    stat.S_ISSOCK(st.st_mode)
                    and (st.st_dev, st.st_ino) == sock_id
                    and sock_parent.is_relative_to(root)
                ):
                    run([harbor_bin, "stop"], check=False, timeout=20)
        except Exception:
            pass
        # Verify tmux server socket ownership strictly inside fixture socket root before killing server.
        try:
            t_sock, t_id = recorded_tmux_socket
            if t_sock is not None and t_id is not None and t_sock.exists():
                st = t_sock.lstat()
                t_parent = t_sock.parent.resolve(strict=True)
                if (
                    stat.S_ISSOCK(st.st_mode)
                    and (st.st_dev, st.st_ino) == t_id
                    and (t_parent == sock_owner_root or t_parent.is_relative_to(sock_owner_root))
                ):
                    run([tmux, "-f", "/dev/null", "-S", str(tmux_socket), "kill-server"], check=False, timeout=10)
        except Exception:
            pass
        shutil.rmtree(root, ignore_errors=True)
        if short_sock_dir is not None:
            shutil.rmtree(short_sock_dir, ignore_errors=True)


if __name__ == "__main__":
    main()
