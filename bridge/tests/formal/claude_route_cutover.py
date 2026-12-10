"""Bounded, standalone route-cutover specification. Stdlib only; no network/CLI.
Run on an isolated verification host: python3 claude_route_cutover.py.
Control and data planes are deliberately independent projections; see the contract.
"""
from collections import deque
from dataclasses import dataclass, replace
from itertools import product
import json


@dataclass(frozen=True)
class Ticket:
    run: int
    epoch: int
    old: int


@dataclass(frozen=True)
class Control:
    # Windows 0 and 1 start on provider A. Only window 0 is being edited.
    # Both providers expose exactly the same user-facing model name.
    active: int = 0
    disk: int = 0
    sibling: int = 0
    epoch: int = 0
    run: int = 0
    live: bool = True
    pending: int = -1
    tickets: tuple = (None, None)


def control_steps(s, mut):
    if s.live:
        for i, ticket in enumerate(s.tickets):
            if ticket is None:
                tickets = list(s.tickets)
                tickets[i] = Ticket(s.run, s.epoch, s.active)
                yield f"choose({i})", replace(s, tickets=tuple(tickets), pending=i), None
        if s.pending != -1:
            yield "cancel", replace(s, pending=-1), None
        if s.epoch < 3:
            # Another authorized write between preparation and acknowledgement;
            # the held callback can still physically be delivered.
            yield "other-owner-write", replace(s, active=1-s.active, disk=1-s.active, epoch=s.epoch+1), None
        if s.run == 0:
            yield "stop", replace(s, live=False), None
    elif s.run == 0:
        # Old TCP/callback results can be *delivered* after re-open; they do
        # not inherit the new run capability. Disk is the only model source.
        reopened = 0 if mut == "cold-default" else s.disk
        nxt = replace(s, live=True, run=1, active=reopened)
        yield "reopen", nxt, "cold restore ignored durable pair" if nxt.active != s.disk else None
    # A stopped process cannot physically initiate a fresh choice, but a
    # previously in-flight callback is modeled even while the process is gone.
    for i, t in enumerate(s.tickets):
        if t is None or s.epoch >= 3:
            continue
        for caller, result in product(("owner", "sibling"), ("ok", "failed")):
            event = f"finish({i},{caller},{result})"
            # Specification is independent of the mutated admission guards.
            authorized = (s.live and caller == "owner" and result == "ok"
                          and s.pending == i and t.run == s.run
                          and t.epoch == s.epoch and t.old == s.active)
            accepts = ((s.live or mut == "accept-stopped")
                       and (caller == "owner" or mut == "allow-sibling")
                       and (result == "ok" or mut == "ack-failed")
                       and (s.pending == i or mut == "ignore-cancel")
                       and (t.run == s.run or mut == "stale-run")
                       and (t.epoch == s.epoch or mut == "model-only-CAS")
                       and t.old == s.active)
            if accepts:
                new = 1-t.old
                nxt = replace(s, active=new, disk=(s.disk if mut == "ack-before-durable" else new),
                              sibling=(new if mut == "shared-default" else s.sibling),
                              epoch=s.epoch+1, pending=-1)
            else:
                # Failure of the current confirmed choice invalidates it. A
                # foreign/stale callback does not cancel another valid choice.
                clear = (s.live and caller == "owner" and result == "failed"
                         and s.pending == i and t.run == s.run)
                nxt = replace(s, pending=-1) if clear else s
            why = None
            if accepts != authorized:
                why = "ack without current successful owner choice"
            elif accepts and (nxt.disk != 1-t.old or nxt.active != 1-t.old):
                why = "ack not backed by matching durable and active route"
            elif nxt.sibling != s.sibling:
                why = "unselected sibling changed"
            yield event, nxt, why


@dataclass(frozen=True)
class Packet:
    window: int
    epoch: int
    route: int
    body: int  # bitset of opaque payload markers; initial/preexisting history omitted


@dataclass(frozen=True)
class Data:
    epoch: int = 0                  # window 0 only; A -> B -> A
    phase: str = 'open'             # switching/uncertain pause only window 0
    births: tuple = (-1, -1)        # one independent, opaque new prompt per window
    held: object = None             # paused pre-admitted transfer/retry


def data_steps(s, mut):
    route = lambda w: s.epoch % 2 if w == 0 else 0
    epoch = lambda w: s.epoch if w == 0 else 0
    body = lambda w: 1 << w if s.births[w] >= 0 else 0
    if s.phase == "open" and s.epoch < 2:
        yield "begin(w0)", replace(s, phase="switching"), None
    if s.phase == "switching":
        yield "ack(w0,next)", replace(s, phase="open", epoch=s.epoch+1), None
        yield "confirmed-no-switch", replace(s, phase="open"), None
        yield "ambiguous-or-failed", replace(s, phase="uncertain"), None
    if s.phase == "uncertain":
        # Only an independently verified new owner can re-open admission;
        # a late or purportedly successful old hook cannot resume old traffic.
        yield "verified-restart-from-disk", replace(s, phase="open"), None
    for w in range(2):
        if s.births[w] == -1:
            b = list(s.births)
            b[w] = epoch(w)
            yield f"input(marker{w},w{w})", replace(s, births=tuple(b)), None
        current = Packet(w, epoch(w), route(w), body(w))
        gap = w == 0 and s.phase != "open"
        if s.held is None and not gap:
            yield f"admit-and-hold(w{w})", replace(s, held=current), None
        # Main and auxiliary launch hints can lag an acknowledged route;
        # an unknown path may be refused entirely. A failed target never
        # authorizes a second target. Health is an explicit input.
        for k in ("main", "aux-stream", "count", "unknown", "selected-unavailable"):
            observed_route, observed_body = current.route, current.body
            if k == "unknown" or k == "selected-unavailable":
                observed_route = None
            if mut == "aux-pins-launch" and k == "aux-stream":
                observed_route = 0
            if mut == "count-pins-launch" and k == "count":
                observed_route = 0
            if mut == "trust-body-hint" and k == "main":
                observed_route = 0  # synthetic stale wire hint
            if mut == "passthrough-unknown" and k == "unknown":
                observed_route = 0
            if mut == "fallback-provider" and k == "selected-unavailable":
                observed_route = 1-current.route
            if mut == "process-global-route" and w == 1 and observed_route is not None:
                observed_route = route(0)
            if mut == "process-global-body":
                observed_body = body(0) | body(1)
            if mut == "drop-all" and k == "main":
                observed_route = None
            bypass = ((mut == "admit-while-switching" and s.phase == "switching")
                      or (mut == "reopen-on-uncertain" and s.phase == "uncertain"))
            if gap and not bypass:
                observed_route = None
            why = None
            if gap and observed_route is not None and observed_body:
                why = "new data sent while active route was uncertain"
            elif observed_route is not None and observed_body & ~(1 << w):
                why = "sibling data crossed session"
            elif observed_body and observed_route is not None and observed_route != current.route:
                why = "concrete endpoint saw prompt not authorized for admission"
            elif k == "main" and not gap and current.body and observed_route is None:
                why = "healthy foreground prompt never delivered"
            yield f"submit(w{w},{k})", s, why
    if s.held is not None:
        p = s.held
        out = body(p.window) if mut == "retry-rereads-transcript" else p.body
        # The old request's retry can be rejected or replay immutable bytes;
        # erasing old provider traffic is not required. Permit fresh authorized
        # dispatch of prior history after a later user-initiated switch.
        new_epoch_marker = s.births[p.window] > p.epoch and out & (1 << p.window)
        why = "old transfer gained post-ack data" if new_epoch_marker and out != p.body else None
        yield "complete/retry-held", replace(s, held=None), why


def explore(initial, steps, mut=""):
    seen, q = {initial: None}, deque([initial])
    edges = 0
    while q:
        s = q.popleft()
        for action, nxt, why in steps(s, mut):
            edges += 1
            if why:
                trace = [action]
                while seen[s] is not None:
                    s, a = seen[s]
                    trace.append(a)
                return len(seen), edges, {"why": why, "trace": trace[::-1]}
            if nxt not in seen:
                seen[nxt] = (s, action)
                q.append(nxt)
    return len(seen), edges, None


# Catalog projection: IDs are exact (never reconstructed from label or model
# alone); same-name providers exist together; only concrete non-fallback rows
# in a currently trusted instance authorize a candidate. A snapshot of names
# alone is explicitly insufficient to prove what a gateway actually sends.
A, B = "provider-a/shared", "provider-b/shared"
CATALOG_ROWS = ((A, 0, True), (B, 1, True), (B, 0, True),
                (B, 1, False), ("group/shared", 1, False))


def catalog(mut=""):
    n = 0
    for mask, candidate, trusted in product(range(32), (A, B, "shared", "group/shared"), (False, True)):
        rows = [r for i, r in enumerate(CATALOG_ROWS) if mask >> i & 1]
        matches = [r for r in rows if r[0] == candidate]
        expected_route = {A: 0, B: 1}.get(candidate)
        want = (trusted and expected_route is not None and len(matches) == 1
                and matches[0][1:] == (expected_route, True))
        got = matches
        if mut == "by-model-label" and not got:
            got = [r for r in rows if r[0].split("/")[-1] == candidate]
        if mut == "first-match":
            got = got[:1]
        expected = expected_route
        if expected is None and mut == "by-model-label" and got:
            expected = got[0][1]
        accepted = (bool(got) and len(got) == 1 and (trusted or mut == "unverified-instance")
                    and expected is not None and (got[0][1] == expected or mut == "ignore-binding")
                    and (got[0][2] or mut == "ignore-fallback"))
        n += 1
        if accepted != want:
            return n, {"rows": rows, "candidate": candidate, "trusted": trusted}
    return n, None


def main():
    report = {}
    for name, init, step, mutants in (
            ("control", Control(), control_steps, ("cold-default", "accept-stopped", "allow-sibling", "ack-failed",
                 "ignore-cancel", "stale-run", "model-only-CAS", "ack-before-durable", "shared-default")),
            ("data", Data(), data_steps, ("aux-pins-launch", "count-pins-launch", "trust-body-hint",
                 "passthrough-unknown", "fallback-provider", "process-global-route", "process-global-body",
                 "retry-rereads-transcript", "admit-while-switching", "reopen-on-uncertain", "drop-all"))):
        states, edges, bad = explore(init, step)
        assert bad is None, bad
        witnesses = {}
        for m in mutants:
            _, _, bad = explore(init, step, m)
            assert bad, m
            witnesses[m] = bad
        report[name] = {"reachable": states, "transitions": edges, "mutants": witnesses}
    cases, wrong = catalog()
    assert not wrong
    cat_mutants = {}
    for m in ("by-model-label", "first-match", "unverified-instance", "ignore-binding", "ignore-fallback"):
        _, wrong = catalog(m)
        assert wrong, m
        cat_mutants[m] = wrong
    report["catalog"] = {"assignments": cases, "mutants": cat_mutants}
    print(json.dumps(report, sort_keys=True, separators=(",", ":")))


if __name__ == "__main__":
    main()
