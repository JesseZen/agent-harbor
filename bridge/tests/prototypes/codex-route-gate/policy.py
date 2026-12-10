
"""Proof-of-concept shared Harbor-gated route policy, not a production listener.

The adapter must independently establish the pane's native thread and authenticate
both control and data peers. A request-body model never authorizes a transition.
"""
from __future__ import annotations

import json
import os
import re
import secrets
import stat
import threading
from pathlib import Path

MODEL = re.compile(r"[a-z0-9][a-z0-9._+-]{0,159}/[A-Za-z0-9][A-Za-z0-9._+-]{0,159}\Z")
SHA = re.compile(r"[a-f0-9]{64}\Z")
THREAD = re.compile(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}\Z")
FORBIDDEN = {
    "base_url", "api_base", "api_key", "provider", "provider_options",
    "routing", "fallback", "fallbacks", "models", "previous_response_id",
}


class Rejected(ValueError):
    pass


def parse_object(body):
    def pairs(x):
        out = {}
        for k, v in x:
            if k in out:
                raise Rejected("duplicate JSON field")
            out[k] = v
        return out

    def special(_):
        raise Rejected("nonstandard JSON number")

    try:
        v = json.loads(body, object_pairs_hook=pairs, parse_constant=special)
    except (TypeError, ValueError, UnicodeError, RecursionError) as exc:
        raise Rejected("invalid route object") from exc
    if not isinstance(v, dict):
        raise Rejected("expected object")
    return v


def pinned_body(body, route, known_models):
    obj = parse_object(body)
    if any(k.casefold() in FORBIDDEN or (k.casefold() == "model" and k != "model")
           for k in obj):
        raise Rejected("alternate routing or server-owned continuation is unsupported")
    if not isinstance(obj.get("model"), str) or obj["model"] not in known_models:
        raise Rejected("unqualified native model hint")
    if not isinstance(obj.get("input"), (list, str)):
        raise Rejected("expected native Responses input")
    # Strings and number spellings in the user's other wire fields should not
    # pass through Python's float conversion. Splice only the verified top-level
    # model value, preserving the rest of the original UTF-8 bytes.
    decoder = json.JSONDecoder()
    src = body.decode("utf-8")
    pos = re.match(r"\s*\{", src).end()
    while pos < len(src):
        pos += len(src[pos:]) - len(src[pos:].lstrip())
        key, end = decoder.raw_decode(src, pos)
        colon = end + len(src[end:]) - len(src[end:].lstrip())
        start = colon + 1 + len(src[colon+1:]) - len(src[colon+1:].lstrip())
        _, stop = decoder.raw_decode(src, start)
        if key == "model":
            result = (src[:start]+json.dumps(route)+src[stop:]).encode()
            return result, obj["model"]
        pos = stop + len(src[stop:]) - len(src[stop:].lstrip()) + 1
    raise Rejected("no model to pin")


class ReviewedRoute:
    """One owned run's route with a durable, destination-bound session record."""
    def __init__(self, path, catalog, initial):
        self.path = Path(path)
        self.catalog = catalog
        self.lock = threading.RLock()
        self.pending = None
        self.closed = False
        if not catalog or any(not MODEL.fullmatch(name) or
                              not SHA.fullmatch(row["binding"]) or
                              not SHA.fullmatch(row["token"])
                              for name, row in catalog.items()):
            raise Rejected("invalid reviewed catalog")
        if self.path.exists():
            self.saved = self._read()
        else:
            self._allow(initial)
            self.saved = dict(thread=None, route=initial,
                              binding=catalog[initial]["binding"], epoch=0)
            self._write(self.saved)
        if (self.saved["route"] not in catalog
                or catalog[self.saved["route"]]["binding"] != self.saved["binding"]):
            raise Rejected("persisted destination changed; explicit review required")

    def _allow(self, selected):
        if not isinstance(selected, str) or selected not in self.catalog:
            raise Rejected("route is not reviewed")

    def _read(self):
        fd = os.open(self.path, os.O_RDONLY | os.O_NOFOLLOW)
        with os.fdopen(fd, "rb") as f:
            i = os.fstat(f.fileno())
            if not stat.S_ISREG(i.st_mode) or i.st_uid != os.getuid() or i.st_mode & 0o077:
                raise Rejected("record is not private")
            raw = f.read(4097)
        d = parse_object(raw)
        if (len(raw) > 4096 or set(d) != {"thread", "route", "binding", "epoch"}
                or not isinstance(d["epoch"], int) or d["epoch"] < 0
                or (d["thread"] is not None and
                    (not isinstance(d["thread"], str) or not THREAD.fullmatch(d["thread"])))):
            raise Rejected("invalid saved route record")
        return d

    def _write(self, value):
        tmp = self.path.with_name(self.path.name + "." + secrets.token_hex(8))
        fd = os.open(tmp, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
        try:
            with os.fdopen(fd, "w") as f:
                json.dump(value, f)
                f.flush()
                os.fsync(f.fileno())
            os.replace(tmp, self.path)
            d = os.open(self.path.parent, os.O_DIRECTORY | os.O_RDONLY)
            try:
                os.fsync(d)
            finally:
                os.close(d)
        finally:
            if tmp.exists():
                tmp.unlink()

    def register_qualified_thread(self, thread):
        """Call only once, from an independent, authoritative primary mount receipt."""
        with self.lock:
            if not isinstance(thread, str) or not THREAD.fullmatch(thread):
                raise Rejected("thread identity unavailable")
            if self.saved["thread"] not in (None, thread):
                raise Rejected("different reviewed thread")
            if self.saved["thread"] is None:
                new = dict(self.saved, thread=thread)
                self._write(new)
                self.saved = new

    def begin(self, action, thread, current, target):
        with self.lock:
            self._allow(target)
            if (self.closed or self.pending or not self.saved["thread"]
                    or self.saved["thread"] != thread or self.saved["route"] != current):
                raise Rejected("route selection is busy, stale, or not scoped to the mounted thread")
            if target == current:
                return False
            self.pending = (action, current, target, self.saved["epoch"])
            return True

    def finish(self, action, ok):
        with self.lock:
            if self.pending is None or action != self.pending[0]:
                raise Rejected("unmatched route selection confirmation")
            _, current, target, epoch = self.pending
            # On any ambiguity do not release more live requests.
            if not ok or self._read() != self.saved or self.saved["epoch"] != epoch or self.saved["route"] != current:
                self.closed = True
                self.pending = None
                raise Rejected("route selection did not commit")
            value = dict(self.saved, route=target,
                         binding=self.catalog[target]["binding"], epoch=epoch + 1)
            try:
                self._write(value)
            except OSError:
                self.closed = True
                self.pending = None
                raise
            self.saved = value
            self.pending = None
            return value.copy()

    def ready_snapshot(self):
        with self.lock:
            if self.closed or self.pending or self._read() != self.saved:
                raise Rejected("route is not ready")
            return self.saved.copy()

    def validate(self, ticket):
        if self.ready_snapshot() != ticket:
            raise Rejected("route changed while accepting body")

    def disarm(self):
        with self.lock:
            self.closed = True
