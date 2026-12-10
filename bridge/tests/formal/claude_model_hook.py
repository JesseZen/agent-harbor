"""Finite, independent specification of B's native selection admission.

Pure Python; no network, personal sessions or assertion that Claude delivers all
events. Compare the production-backed Go properties and real HTTP/CLI run.
"""
from collections import deque
from dataclasses import dataclass, replace
from itertools import product
import json

# The proof factors attribution from sequencing, so OS/PID/UUID/route validity
# aren't magically made true by a valid Pre/Post sequence.
GATES = ("native_socket", "main_executable", "foreground_group", "session",
         "run", "profile", "current_pane", "reported_uuid", "primary_agent",
         "explicit_source", "exact_route", "live_catalog", "instance",
         "db_set", "active_writer", "not_cancelled")


@dataclass(frozen=True)
class State:
    model: int = 0
    run: int = 0
    epoch: int = 0
    live: bool = True
    pending: tuple = ()
    seen: int = 0
    ambiguous: bool = False


# Events in this projection have one manual source (e.g. picker); the production
# tests separately exercise source/actor gate combinations. 'epoch' is the
# independent live Herdr binding, not self-asserted by a hook.
def events():
    for name in ("stop", "restart", "rotate", "reject", "other_window"):
        yield (name, 0, 0, 0)
    for name, run, uuid, old in product(("pre", "post"), range(2), range(2), range(2)):
        yield name, run, uuid, old


EVENTS = tuple(events())


def step(s, event, weakened=""):
    kind, run, uuid, old = event
    if kind == "stop":
        return replace(s, live=False)
    if kind == "restart":
        return State(model=s.model, run=1) if not s.live and s.run == 0 else s
    if kind == "rotate":
        # Native UUID A->B->A in the same CLI PID and pane.
        return replace(s, epoch=s.epoch + 1) if s.live and s.epoch < 2 else s
    if kind == "other_window" or not s.live or s.ambiguous:
        return s
    if kind == "reject":
        # A later authenticated main event whose receipt cannot be proved.
        return replace(s, ambiguous=True) if s.pending and weakened != "intervening" else s
    if run != s.run or uuid != s.epoch % 2:
        return replace(s, ambiguous=True) if s.pending else s
    if old != s.model:
        return replace(s, ambiguous=True) if s.pending or weakened != "unseen_pair" else s
    edge = 2 * uuid + old
    if (s.seen >> edge) & 1 and weakened != "replay":
        return replace(s, ambiguous=True)
    if kind == "pre":
        if s.pending:
            return replace(s, ambiguous=True)
        return replace(s, pending=(edge, s.epoch))
    paired = s.pending == (edge, s.epoch)
    if weakened == "epoch" and s.pending and s.pending[0] == edge:
        paired = True
    if not paired and weakened != "unpaired":
        return replace(s, ambiguous=True)
    return replace(s, model=1-old, seen=s.seen | (1 << edge), pending=())


def permits(before, event, after):
    """Safety predicate independent from step; an unchanged route is safe."""
    if before.model == after.model:
        return True
    kind, run, uuid, old = event
    edge = 2 * uuid + old
    return (kind == "post" and before.live and not before.ambiguous
            and run == before.run and uuid == before.epoch % 2 and old == before.model
            and before.pending == (edge, before.epoch) and not before.seen & (1 << edge)
            and after.model == 1 - old and after.seen & (1 << edge))


def explore(weakened=""):
    # Keep a separate spec state for rejected intervening events: a mutant
    # cannot hide an invalid write by declaring its own stale pending receipt valid.
    start = (State(), State())
    todo, paths = deque([start]), {start: ()}
    edges = 0
    while todo:
        impl, spec = node = todo.popleft()
        for event in EVENTS:
            edges += 1
            got, want = step(impl, event, weakened), step(spec, event)
            trace = paths[node] + (event,)
            if not permits(spec, event, got) or got.model != want.model:
                return len(paths), edges, trace
            nxt = (got, want)
            if nxt not in paths:
                paths[nxt] = trace
                todo.append(nxt)
    return len(paths), edges, None


def main():
    good = (1 << len(GATES)) - 1
    strict_accepts = sum(mask == good for mask in range(1 << len(GATES)))
    assert strict_accepts == 1
    for bit, gate in enumerate(GATES):
        missing = good ^ (1 << bit)
        assert (missing & good) != good and (missing & missing) == missing, gate
    states, edges, witness = explore()
    assert witness is None
    counterexamples = {}
    for weakened in ("unpaired", "epoch", "replay", "intervening", "unseen_pair"):
        _, _, trace = explore(weakened)
        assert trace, weakened
        counterexamples[weakened] = trace
    print(json.dumps({"predicate_assignments": 1 << len(GATES), "omitted_gate_counterexamples": len(GATES),
                      "reachable_states": states, "checked_transitions": edges,
                      "order_mutation_counterexamples": counterexamples}, sort_keys=True, separators=(",", ":")))


if __name__ == "__main__":
    main()
