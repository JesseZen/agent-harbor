#!/usr/bin/env python3
"""Finite Sessions viewport, selection/publication, and idle-motion contract. No dependencies or I/O except stdout."""
import bisect
import json
from collections import deque
from itertools import product
from typing import NamedTuple


def layout(mutant=None):
    checked = 0
    # Header grouping, fold-toggle, compact nonselected tree nodes, flat rows.
    for n in (1, 2, 3):
        for kinds, cut, cursor, rowh in product(product("FTX", repeat=n), range(1 << (n-1)), range(n), (1, 2)):
            rows, strip = [], []
            for i, kind in enumerate(kinds):
                if i == 0 or cut >> (i-1) & 1:
                    rows.append((None, 1))
                    strip.append((None, len(strip), 1))
                h = 1 if kind == "X" or kind == "T" and i != cursor else rowh
                label = ("toggle" if kind == "X" else "row") + str(i)
                strip += [(label, len(strip), h)] * h
                rows.append((label, rowh if mutant == "always-expand-tree" and kind == "T" else h))
            ends = []
            for _, h in rows:
                ends.append((ends[-1] if ends else 0) + h)
            for body in (1, 2, 3, 4):
                for pin in range(-1, len(strip)+2):
                    checked += 1
                    wanted_start = max(0, min(pin, len(strip)-body))
                    start = max(0, min(pin, ends[-1]-body + (mutant == "off-by-one-scroll")))
                    # Physically expanded reference: an item partially clipped
                    # when its entire height fits in the viewport has no hit.
                    want = [lab if body<h or (top >= wanted_start and top+h <= wanted_start+body) else None
                            for lab,top,h in strip[wanted_start:wanted_start+body]]
                    got = []
                    for position in range(start, min(ends[-1],start+body)):
                        idx = (bisect.bisect_left if mutant == "inclusive-end" else bisect.bisect_right)(ends, position)
                        lab,h = rows[idx]
                        top = ends[idx]-h
                        if lab is None and mutant == "select-header":
                            lab = "header"
                        if body >= h and not (start<=top and top+h<=start+body) and mutant != "half-row-hit":
                            lab = None
                        got.append(lab)
                    if (start,got)!=(wanted_start,want):
                        return dict(failure="wrong start or visible hit cells", kinds="".join(kinds), cut_mask=cut,
                                    cursor=cursor, row_height=rowh, pin=pin, body=body, expected=[wanted_start,want], actual=[start,got])
    return dict(cases=checked)


class UI(NamedTuple):
    rows: str = "AB"
    detail: int = 0           # content/run for A; not determined by its ID
    epoch: int = 0            # list request generation
    query: bool = False       # filter returning only B
    sel: str = "A"            # empty = no selection, never implicit neighbor
    wide: bool = True
    preview_epoch: int = 0
    frame: bool = False       # only possible completion is original A at epoch 0
    failed: bool = False


def visible(s):
    return [v for v in s.rows if not s.query or v == "B"]


def target(s):
    return (s.sel,s.detail if s.sel=="A" else 0) if s.wide and s.sel and not s.failed else None


def transition(s, action, mutant):
    rows = s.rows
    if action == "request":
        return s._replace(epoch=s.epoch+1)
    if action == "preview-0":
        valid = target(s)==("A",0) and (s.preview_epoch==0 or mutant=="preview-id-only")
        return s._replace(frame=s.frame or valid)
    if action == "obsolete-list" and s.epoch and mutant!="ignore-list-epoch":
        return s
    if action == "same":
        n=s._replace(failed=False)
        if mutant=="reset-on-nochange":
            n=n._replace(sel=visible(n)[0] if visible(n) else "")
    elif action in ("reverse","drop-A","replace-A","obsolete-list"):
        newrows={"reverse":rows[::-1], "drop-A":rows.replace("A",""), "replace-A":rows,"obsolete-list":"AB"}[action]
        detail=(1-s.detail) if action=="replace-A" else s.detail
        if mutant=="same-length-equals-data" and len(rows)==len(newrows):return s
        n=s._replace(rows=newrows,detail=detail,failed=False)
        vis=visible(n)
        if mutant=="cursor-by-index" and s.sel in visible(s):
            n=n._replace(sel=vis[min(visible(s).index(s.sel),len(vis)-1)] if vis else "")
        else:
            n=n._replace(sel=s.sel if s.sel in vis else "")
    elif action=="filter-B":
        n=s._replace(query=True)
        n=n._replace(sel="B" if "B" in rows else "")
    elif action=="clear":
        n=s._replace(query=False)
    elif action in ("key","wheel"):
        vis=visible(s)
        idx=vis.index(s.sel) if s.sel in vis else -1
        # A bounded explicit movement cycles across the two identities; these
        # are "choose the other row" actions, not a wraparound promise for ↓.
        n=s._replace(sel=vis[(idx+1)%len(vis)] if vis else "") if (action=="key" or mutant=="wheel-retargets") else s
    elif action=="resize":
        n=s._replace(wide=not s.wide)
    elif action=="discovery-error":
        n=s if mutant=="ignore-discovery-error" else s._replace(failed=True)
    else:
        raise ValueError(action)
    if target(n)!=target(s):
        n=n._replace(preview_epoch=s.preview_epoch+1,frame=False)
    return n


def controller(mutant=None):
    init=UI()
    q=deque([(init,())]);seen={init};edges=0
    actions=("request","same","reverse","drop-A","replace-A","filter-B","clear","key","wheel","resize",
             "obsolete-list","preview-0","discovery-error")
    # Check every reachable prefix through depth four. Keep shortest traces;
    # equivalent states reached later have no additional bounded suffixes.
    while q:
        s,path=q.popleft()
        if len(path)==4:continue
        for a in actions:
            edges+=1
            n=transition(s,a,mutant)
            # Assertions about observables are independent of the transition
            # mechanism. In particular, same identity does not validate old ink.
            failure=None
            if a=="wheel" and n.sel!=s.sel:failure="wheel retargeted selection"
            if a=="same" and n.sel!=s.sel:failure="identical roster moved selection"
            if a=="reverse" and (n.rows!=s.rows[::-1] or n.sel!=s.sel):failure="reordered roster lost stable ID or order"
            if a=="drop-A" and (n.rows!=s.rows.replace("A","") or s.sel=="A" and n.sel):failure="deletion silently retargeted"
            if a=="replace-A" and n.detail==s.detail:failure="stale detail with unchanged roster length"
            if a=="obsolete-list" and s.epoch and n!=s:failure="obsolete publication altered current state"
            if n.sel and n.sel not in visible(n):failure="selected invisible item"
            if n.frame and (n.preview_epoch!=0 or target(n)!=("A",0)):failure="stale frame, including A/B/A"
            if a=="discovery-error" and (not n.failed or target(n)):failure="error retained live preview"
            if failure:return dict(failure=failure,trace=path+(a,))
            if n not in seen:q.append((n,path+(a,)));seen.add(n)
    return dict(max_depth=4,states=len(seen),transitions=edges)


def motion(mutant=None):
    # Rows carry (resolved-is-working, fully visible). Not a new status parser.
    cases=0
    for bits in product((False,True),repeat=7):
        w0,w1,v0,v1,visible,enabled,previous=bits
        expect=visible and enabled and (w0 and v0 or w1 and v1)
        quick=(w0 or w1) and visible and enabled
        active=quick and (w0 and v0 or w1 and v1)
        if mutant=="animate-hidden":active=quick
        if mutant=="selected-only":active=quick and w0 and v0
        if mutant=="forget-cancel" and not quick:active=previous
        if active!=expect:return dict(failure="incorrect active clock",row_working=[w0,w1],row_visible=[v0,v1],
                                      page_visible=visible,enabled=enabled,previous=previous)
        cases+=1
    return dict(cases=cases)


if __name__=="__main__":
    tests=[(layout,("always-expand-tree","off-by-one-scroll","inclusive-end","select-header","half-row-hit")),
           (controller,("wheel-retargets","cursor-by-index","same-length-equals-data","preview-id-only","ignore-list-epoch",
                        "reset-on-nochange","ignore-discovery-error")),
           (motion,("animate-hidden","selected-only","forget-cancel"))]
    out={}
    for fn,mutants in tests:
        green=fn(); assert "failure" not in green,green
        red={mutant:fn(mutant) for mutant in mutants}
        assert all("failure" in v for v in red.values()),red
        out[fn.__name__]=dict(strict=green,counterexamples=red)
    print(json.dumps(out,indent=2,sort_keys=True))
