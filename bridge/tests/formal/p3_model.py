#!/usr/bin/env python3
"""Finite-state P3 design checks; stdlib only. No Codex, sockets, files or secrets."""
import json
from collections import deque
from itertools import product
from typing import NamedTuple


def replace(xs, i, value):
    return xs[:i] + (value,) + xs[i + 1:]


def explore(initial, successors, violation, milestones):
    """BFS to fixed point (no depth cutoff); failures have a shortest event trace."""
    q, parent, reached, edges = deque([initial]), {initial: None}, set(), 0
    while q:
        state = q.popleft()
        for event, new in successors(state):
            edges += 1
            msg = violation(state, event, new)
            if msg:
                trace = [event]
                while parent[state]:
                    state, prior = parent[state]
                    trace.append(prior)
                return {"failure": msg, "trace": trace[::-1]}
            reached.update(milestones(state, event, new))
            if new not in parent:
                parent[new] = state, event
                q.append(new)
    return {"states": len(parent), "transitions": edges, "milestones": sorted(reached)}


# Dimensions stand for *resolved effective values*, not input text. A production
# key can overpartition them or reject sharing. Hash collision resistance, path
# resolution, config discovery and unknown input detection are external premises.
DIMS = ("profile", "physical-home", "sqlite-root", "binary-release", "binary-identity",
        "effective-config", "ordered-flags", "cwd", "route", "policy", "daemon-env")


def key_model(omit=None):
    seen = {}
    for effective in product(range(2), repeat=len(DIMS)):
        wire = tuple(x for k, x in zip(DIMS, effective) if k != omit)
        if wire in seen and seen[wire] != effective:
            return {"failure": "incompatible launches share a bucket",
                    "trace": [list(seen[wire]), list(effective)]}
        seen[wire] = effective
    return {"effective_inputs": len(seen)}


# A projection of poolConfigFingerprint's eligibility gate, BEFORE keying.
# Unknown is not off. The spec labels are independent of the decoder below;
# the four integration bits mean nonempty or unsupported shape (i.e. not
# absent/null/empty list/empty object). Other launch/config gates are fixed.
PANE_INTEGRATIONS = ("notify", "hooks", "mcp_servers", "plugins")


def admission_model(mutant=None):
    class Object(list):  # retain ordered duplicate JSON members; [] is not {}
        pass
    absent = object()
    features = [(None, "unknown"), ('null', "unknown"), ('false', "unknown"), ('[]', "unknown"),
                ('{}', "unknown"), ('{"other":false}', "unknown"), ('{"hooks":false}', "off"),
                ('{"hooks":false,"other":true}', "off"), ('{"hooks":true}', "on"),
                ('{"hooks":true,"hooks":false}', "unknown"), ('{"hooks":false,"hooks":true}', "unknown"),
                ('{"hooks":false,"hooks":false}', "unknown"), (r'{"hooks":true,"h\u006foks":false}', "unknown"),
                ('{"HOOKS":false,"hooks":false}', "unknown")]
    for value in ('null', '0', '1', '"false"', '[]', '{}'):
        features.append(('{"hooks":' + value + '}', "unknown"))
    admitted = 0
    for wire, expected in features:
        obj = json.loads(wire, object_pairs_hook=Object) if wire is not None else absent
        pairs = obj if isinstance(obj, Object) else []
        hooks = [v for k, v in pairs if k == "hooks"]
        duplicate = len({k.lower() for k, _ in pairs}) != len(pairs)
        hook = hooks[0 if mutant == "first-wins" else -1] if hooks else absent
        # `is False`, not `== False`: in Python, integer zero equals False.
        disabled = hook is False and (not duplicate or mutant in ("first-wins", "last-wins"))
        if mutant == "null-as-false" and hook is None:
            disabled = True
        if mutant == "discard-type-error" and hook is not absent and hook is not None and not isinstance(hook, bool):
            disabled = True
        if mutant == "default-off" and hook is absent:
            disabled = True
        for mask in range(1 << len(PANE_INTEGRATIONS)):
            active = [flag for i, flag in enumerate(PANE_INTEGRATIONS) if mask & (1 << i)]
            share = disabled and all(mutant == "omit-" + flag for flag in active)
            if share != (expected == "off" and not active):
                return {"failure": "pool admission disagrees with explicit hook and integration evidence",
                        "trace": {"features_wire": wire, "hook_evidence": expected, "blocking_integrations": active,
                                  "admitted": share}}
            admitted += share
    return {"feature_shapes": len(features), "integration_masks": 1 << len(PANE_INTEGRATIONS),
            "observations": len(features) * (1 << len(PANE_INTEGRATIONS)), "admitted": admitted}


# Both panes passed the original Profile preflight. Model ONE later observation
# per still-live pane under the credential locks; this does not freeze a pane
# between its observation and a write, enumerate new launches or model the FS.
def prewrite_model(mutant=None):
    general = ("idle", "done", "busy", "launch-pending", "unverified", "closed")
    native = ("idle", "working", "blocked", "missing", "wrong-pgid", "stale-revision", "launch-pending")
    checked = writes = 0
    for action, pooled, private, cancelled in product(("switch", "logout"), general, general, (False, True)):
        for observation in native if pooled != "closed" else ("not queried",):
            checked += 1
            no_veto = {"idle", "done", "closed"}
            expect = (pooled in no_veto and private in no_veto and not cancelled
                      and (pooled == "closed" or observation == "idle"))
            gates = [("fresh general activity", all(v in no_veto for v in
                      ((pooled,) if mutant == "skip-private" else (pooled, private)))),
                     ("bound native pooled activity", pooled == "closed" or observation == "idle" or
                      mutant == "skip-native" or mutant == "accept-stale-pgid" and observation == "wrong-pgid")]
            if mutant == "preflight-only" or action == "logout" and mutant == "skip-logout-guard":
                gates = []
            gates.append(("final cancellation gate", not cancelled or mutant == "ignore-cancel"))
            trace = ["initial preflight passed", "credential locks held"]
            wrote = mutant == "write-before-guard"
            if wrote:
                trace.append("first durable mutation")
            for name, passed in gates:
                trace.append(name + (": pass" if passed else ": veto"))
                if not passed:
                    break
            else:
                if not wrote:
                    trace.append("first durable mutation")
                wrote = True
            if wrote != expect:
                return {"failure": "first durable mutation disagrees with observed prewrite evidence",
                        "trace": {"action": action, "general_pooled": pooled, "general_private": private,
                                  "native_pooled": observation, "cancelled": cancelled, "events": trace}}
            writes += wrote
    return {"observations": checked, "allowed_first_writes": writes, "vetoed_without_write": checked - writes}


# Two compatible/incompatible keys and two distinct allocations total. Slots
# are *generations*, not PID integers. Death is irreversible; the ID includes
# the generation even if the OS reuses the same PID or socket pathname.
class Pool(NamedTuple):
    slots: tuple             # (key, phase): free, starting, up, draining or dead
    members: tuple           # two independent runner-held lease generations (-1=none)
    past: tuple              # previously issued membership generations per runner
    reap: int                # outstanding last-use/idle checks by generation


EMPTY = Pool(((-1, "free"),) * 2, (-1, -1), (0, 0), 0)


def life_steps(s, mutant):
    slots, leases, past, tickets = s
    free = next((g for g, (_, x) in enumerate(slots) if x == "free"), None)
    for key in (0, 1):
        active = [p for k, p in slots if k == key and p in ("starting", "up")]
        if free is not None and (not active or mutant == "race-start" and "up" not in active):
            yield ("reserve", key, free), s._replace(slots=replace(slots, free, (key, "starting")))
    for g, (k, p) in enumerate(slots):
        if p == "free":
            continue
        if p == "starting" or (p == "dead" and mutant == "late-publish"):
            yield ("publish", g), s._replace(slots=replace(slots, g, (k, "up")))
        if p in ("starting", "up", "draining"):
            # Exit can happen with members still believing their old lease exists.
            tombs = tuple((a, "dead") if i == g or mutant == "kill-peer" and b == "up"
                          else (a, b) for i, (a, b) in enumerate(slots))
            yield ("server-exit", g), s._replace(slots=tombs)
        if p == "up" and g not in leases and not (tickets >> g & 1):
            yield ("check-empty", g), s._replace(reap=tickets | (1 << g))
        if tickets >> g & 1:
            dst = g
            if mutant == "late-reap" and p in ("dead", "draining"):
                dst = next((i for i, pair in enumerate(slots) if pair == (k, "up")), g)
            new = s._replace(reap=tickets & ~(1 << g))
            if slots[dst][1] == "up" and (dst not in leases or mutant == "reap-live"):
                new = new._replace(slots=replace(slots, dst, (slots[dst][0], "draining")))
            yield ("reap", g, dst), new
        for i, held in enumerate(leases):
            if held < 0 and (p == "up" or mutant == "half-open" and p == "starting"):
                yield ("attach", i, g), s._replace(members=replace(leases, i, g), past=replace(past, i, past[i] | (1 << g)))
            if held >= 0 and held != g and past[i] >> g & 1:
                yield ("late-close", i, g), s._replace(members=replace(leases, i, -1)) if mutant == "close-by-index" else s
            if held == g:
                yield ("release", i, g), s._replace(members=replace(leases, i, -1), reap=tickets | (1 << g))


def life_violation(s, e, new):
    for k in (0, 1):
        if sum(a == k and b in ("starting", "up") for a, b in new.slots) > 1:
            return "two admitting/reserved generations for the same key"
    if e[0] == "publish" and s.slots[e[1]][1] != "starting":
        return "late handshake resurrected an obsolete generation"
    if e[0] == "attach" and s.slots[e[2]][1] != "up":
        return "admitted without a published listener"
    if e[0] == "reap" and s.slots != new.slots:
        if e[1] != e[2]:
            return "old empty-check killed the replacement"
        if e[2] in s.members:
            return "retired a listener still leased by a member"
    if e[0] == "late-close" and new.members != s.members:
        return "a delayed close revoked the runner’s replacement lease"
    if e[0] == "server-exit":
        if any(s.slots[i] != new.slots[i] for i in range(len(s.slots)) if i != e[1]):
            return "one listener failure terminated another bucket"


def life_milestones(s, e, n):
    if n.members[0] != -1 and n.members[0] == n.members[1] and n.slots[n.members[0]][1] == "up":
        yield "two simultaneous members"
    if e[0] == "server-exit" and n.members.count(e[1]) == 2:
        yield "shared failure affects both stale leases"
    if e[0] == "server-exit" and any(p == "up" for _, p in n.slots):
        yield "sibling bucket survives"
    if e[0] == "attach" and n.slots[0] == (n.slots[e[2]][0], "dead"):
        yield "reattach to replacement"
    if e[0] == "server-exit" and s.slots[e[1]][1] == "draining":
        yield "empty bucket stopped"
    if e[0] == "attach" and (n.slots[e[2]][0], "draining") in n.slots:
        yield "new admission coexists with non-admitting old process in TERM grace"


FENCES = ("operation", "profile", "run", "pane-terminal", "herdr-socket",
          "revision-foreground", "server-generation", "deadline")


def b1_model(mutant=None):
    # Both panes may have asked to resume UUID X. Only the actual mount on the
    # reviewed pane matters, even when a sibling really mounted that same UUID.
    cases = positives = 0
    for shared, own, sibling, has_ref, native in product(
            (False, True), ("none", "X", "Y"), ("X", "none", "Y"), (False, True),
            ("idle", "blocked", "missing")):
        # Source assumptions: one explicitly resumed TUI on a *fresh private*
        # server; a trusted reference, if present, describes this run's mount.
        ref = own if has_ref and own != "none" else None
        loaded = own == "X" or shared and sibling == "X"
        for changed in range(1 << len(FENCES)):
            cases += 1
            # The production route is conservative: B1 --wait never joins.
            # The shared branch is a negative probe, NOT an opt-in capability.
            if shared and mutant != "shared-read":
                continue
            usable = ref == "X" if ref else loaded
            live = native == "idle" or mutant == "legacy-idle"
            mask = changed
            if mutant in FENCES:
                mask &= ~(1 << FENCES.index(mutant))
            if usable and live and mask == 0:
                positives += 1
                if own != "X" or native != "idle" or changed:
                    return {"failure": "reported reviewed pane ready without current mount/idle evidence",
                            "trace": {"shared": shared, "reviewed_mount": own, "sibling_mount": sibling,
                                      "wanted_by_both": "X", "reference": ref, "thread_read_idle": loaded,
                                      "native": native, "changed_during_observation":
                                      [f for i, f in enumerate(FENCES) if changed >> i & 1]}}
    return {"observations": cases, "accepted": positives}


# Bounded A0 -> B1 -> A2; the account name can match after a stale reply.
# Scope is publication of a member outcome, not atomic revocation of turns
# already in flight in native Codex. One in-flight response, one replacement
# daemon and one replacement run suffice to expose the respective ABA races.
class Switch(NamedTuple):
    epoch: int
    daemon: int
    run: int
    pending: tuple | None
    expired: bool


def switch_steps(s, mutant):
    if s.epoch < 2:
        yield ("select", s.epoch + 1), s._replace(epoch=s.epoch + 1)
    if not s.daemon:
        yield ("replace-listener",), s._replace(daemon=1)
    if not s.run:
        yield ("replace-pane-run",), s._replace(run=1)
    if s.pending is None:
        yield ("dispatch", s.epoch, s.daemon, s.run), s._replace(pending=s[:3])
        return
    if not s.expired:
        yield ("deadline",), s._replace(expired=True)
    e, g, r = s.pending
    epoch_ok = (e % 2 == s.epoch % 2) if mutant == "account-name-only" else e == s.epoch
    for result in ("ok", "leader-denied", "disk-old", "wrong-profile", "sibling-only", "now-busy",
                   "stale-grant", "socket-mismatch"):
        ok = ((result == "ok" or mutant == result) and epoch_ok
              and (g == s.daemon or mutant == "unfenced-generation")
              and (r == s.run or mutant == "unfenced-run") and (not s.expired or mutant == "late-reply"))
        yield ("deliver", result, "switched" if ok else "unconfirmed"), s._replace(pending=None, expired=False)


def switch_violation(s, e, new):
    if len(e) == 3 and e[0] == "deliver" and e[2] == "switched":
        if s.pending != s[:3] or s.expired or e[1] != "ok":
            return "positive window outcome for wrong generation, expired or unproved evidence"


def switch_milestones(s, e, new):
    if e[0] == "deliver":
        if e[2] == "switched" and s.epoch == 2 and s.daemon == s.run == 1:
            yield "success after A/B/A + both replacements"
        if s.expired and e[2] == "unconfirmed":
            yield "timeout failed closed"
        if s.pending[0] + 2 == s.epoch and e[2] == "unconfirmed":
            yield "old A reply rejected after A/B/A"


# Two different active buckets in one profile. Abstract single-use refresh and
# durable credential replacement as separate steps: a cached subject echo can
# be true *before* persistence and after a denied grant (probe A).
class Grant(NamedTuple):
    disk: int                  # 0 expired, 1 verified successor, 2 unrelated generation
    attempts: int              # uses of the original grant, including rejected ones
    phase: tuple               # leader first, then one distinct follower


def grant_steps(s, mutant):
    if s.disk != 2:
        yield ("external-write",), s._replace(disk=2)
    for i, phase in enumerate(s.phase):
        def step(label, to, disk=s.disk, uses=s.attempts):
            return ((label, i), Grant(disk, uses, replace(s.phase, i, to)))
        if phase == "pending":
            may = (i == 0 or s.phase[0] == "confirmed" or mutant == "unordered"
                   or mutant == "after-leader-denied" and s.phase[0] == "failed" and s.attempts == 1)
            if may:
                yield step("read-credential", ("old-grant", "fresh", "failed")[s.disk])
        if phase == "old-grant":
            # Both rejection of the first use and refusal of a repeated use
            # are possible. Only a first accepted use creates a successor.
            yield step("oauth-401", "failed", uses=s.attempts + 1)
            if s.attempts == 0:
                yield step("oauth-200", "unpersisted", uses=1)
        if phase == "unpersisted":
            if s.disk == 0:
                yield step("atomic-persist", "fresh", disk=1)
            yield step("persist-failure", "failed")
        if phase == "fresh":
            yield step("verify-disk", "confirmed" if s.disk == 1 or mutant == "publish-after-drift" else "failed")
        if mutant == "cache-echo" and phase in ("old-grant", "unpersisted", "failed"):
            yield step("cache-subject-echo", "confirmed")


def grant_violation(s, e, n):
    if n.attempts > 1:
        return "controlled clients attempted the same expired grant twice"
    if len(e) == 2 and n.phase[e[1]] == "confirmed" and s.disk != 1:
        return "confirmed without the selected, durable successor"
    if e == ("read-credential", 1) and s.phase[0] == "failed":
        return "failed leader released a follower"


def grant_milestones(s, e, n):
    if n.phase == ("confirmed", "confirmed") and n.attempts == 1:
        yield "two verified buckets, one refresh"
    if n.phase == ("failed", "pending") and e == ("oauth-401", 0):
        yield "leader rejection"
    if n.phase == ("confirmed", "failed") and n.disk == 2:
        yield "post-leader drift stopped follower"


def suite():
    life = lambda m: explore(EMPTY, lambda s: life_steps(s, m), life_violation, life_milestones)
    switch = lambda m: explore(Switch(0, 0, 0, None, False), lambda s: switch_steps(s, m),
                               switch_violation, switch_milestones)
    grants = lambda m: explore(Grant(0, 0, ("pending", "pending")), lambda s: grant_steps(s, m),
                               grant_violation, grant_milestones)
    specs = {"expired-grant": (grants, ("unordered", "after-leader-denied", "cache-echo", "publish-after-drift")),
             "config-admission": (admission_model, ("null-as-false", "discard-type-error", "default-off", "first-wins", "last-wins",
                                                    *("omit-" + flag for flag in PANE_INTEGRATIONS))),
             "profile-prewrite": (prewrite_model, ("write-before-guard", "preflight-only", "skip-private", "skip-native",
                                                   "accept-stale-pgid", "ignore-cancel", "skip-logout-guard")),
             "key": (key_model, DIMS), "pool": (life, ("race-start", "late-publish", "late-reap",
             "reap-live", "kill-peer", "half-open", "close-by-index")), "B1": (b1_model, ("shared-read", "legacy-idle", *FENCES)),
             "switch": (switch, ("account-name-only", "unfenced-generation", "unfenced-run", "late-reply",
             "leader-denied", "disk-old", "wrong-profile", "sibling-only", "now-busy", "stale-grant", "socket-mismatch"))}
    report = {}
    for name, (check, mutations) in specs.items():
        green = check(None)
        if "failure" in green:
            raise AssertionError((name, green))
        red = {m: check(m) for m in mutations}
        if any("failure" not in result for result in red.values()):
            raise AssertionError(("surviving mutant", name, red))
        report[name] = {"strict": green, "counterexamples": red}
    # The first failing property for unordered refresh need not be the double
    # use itself. Independently search for that specific 200-then-401 witness.
    def double_use(s, event, new):
        if event[0] == "oauth-401" and new.attempts == 2 and "unpersisted" in s.phase:
            return "both buckets used one grant; second attempted before first success was persisted"
    double = explore(Grant(0, 0, ("pending", "pending")), lambda s: grant_steps(s, "unordered"),
                     double_use, lambda *_: ())
    if "failure" not in double:
        raise AssertionError("missing 200-before-persist / subsequent 401 counterexample")
    report["expired-grant"]["unordered_collision_witness"] = double
    if (len(report["pool"]["strict"]["milestones"]) != 6 or len(report["switch"]["strict"]["milestones"]) != 3
            or len(report["expired-grant"]["strict"]["milestones"]) != 3 or not report["B1"]["strict"]["accepted"]):
        raise AssertionError("strict checks vacuously excluded a required success or failure scenario")
    return report


if __name__ == "__main__":
    print(json.dumps(suite(), indent=2))
