#!/usr/bin/env python3
"""Synthetic read-only Herdr observer. Never launches or acknowledges control actions."""
import json,pathlib,socket,sys
p=pathlib.Path(sys.argv[1])
assert p.is_absolute() and "/harbor-sessions-layouts.facet-batch." in str(p) and p.name=="herdr.sock"
with socket.socket(socket.AF_UNIX) as listener:
    listener.bind(str(p));listener.listen()
    while True:
        conn,_=listener.accept()
        with conn:
            try:
                conn.settimeout(2)
                req=json.loads(conn.makefile("rb").readline())
                answer={"id":req.get("id")}
                if req.get("method")=="agent.list":answer["result"]={"agents":[]}
                else:answer["error"]={"code":"pane_not_found","message":"Synthetic fixture, no live panes"}
                conn.sendall((json.dumps(answer)+"\n").encode())
            except (OSError,ValueError):pass
