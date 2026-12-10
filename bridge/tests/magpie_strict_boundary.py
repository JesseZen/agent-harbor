#!/usr/bin/env python3
"""Two disposable binaries, two recording loopback endpoints, no client/inference or real credentials.
Print only sanitized counts/digests/decisions; do not print settings, token, input, full URLs or headers.
"""
import argparse
import hashlib
import http.client
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import threading
import time
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = "/harbor/strict/v1/"
KEY = "magpie-local"
MODEL = "claude-boundary-check"
turn = {"messages": [{"role": "user", "content": "synthetic boundary marker"}], "max_tokens": 32}

def fetch(port, path, payload=None, token=None):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=12)
    hdr = {"Authorization": "Bearer "+KEY, "Content-Type":"application/json","Anthropic-Version":"2023-06-01"}
    if token is not None:
        hdr["X-Harbor-Strict-Route"] = token
    try:
        conn.request("GET" if payload is None else "POST",path, None if payload is None else json.dumps(payload), hdr)
        res = conn.getresponse()
        data = res.read()
        return res.status, json.loads(data)
    finally:
        conn.close()

class Endpoint(BaseHTTPRequestHandler):
    def log_message(self,*_):
        pass
    def do_POST(self):
        obj = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.calls.append((self.path, obj.get("model"), self.headers.get("X-Harbor-Strict-Route") is None))
        status=self.server.code
        if status == 307:
            self.send_response(307)
            self.send_header("Location", self.server.redirect)
            self.end_headers()
            return
        body = json.dumps({"id":"m","type":"message","role":"assistant","model":MODEL,"content":[{"type":"text","text":"ok"}],
                           "stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}} if status==200 else
                          {"type":"error","error":{"type":"rate_limit_error","message":"rate limit"}}).encode()
        self.send_response(status)
        self.send_header("Content-Type","application/json")
        self.send_header("Content-Length",str(len(body)))
        self.end_headers()
        self.wfile.write(body)

@contextmanager
def endpoint():
    srv=ThreadingHTTPServer(("127.0.0.1",0),Endpoint)
    srv.calls=[];srv.code=200
    th=threading.Thread(target=srv.serve_forever,daemon=True)
    th.start()
    try: yield srv
    finally: srv.shutdown();th.join();srv.server_close()

@contextmanager
def gateway(binary, root, providers):
    root.mkdir()
    env={"PATH":"/usr/local/bin:/usr/bin:/bin","HOME":str(root),"MAGPIE_NO_ACCOUNTS":"1",
         "MAGPIE_ANTIGRAVITY_ISOLATION":"1","HTTP_PROXY":"http://127.0.0.1:9","HTTPS_PROXY":"http://127.0.0.1:9","NO_PROXY":"127.0.0.1,localhost"}
    for var in ("XDG_CONFIG_HOME","XDG_STATE_HOME","XDG_DATA_HOME","XDG_CACHE_HOME","XDG_RUNTIME_DIR","TMPDIR","CLAUDE_CONFIG_DIR","CODEX_HOME"):
        dest=root/var.lower()
        dest.mkdir(mode=0o700)
        env[var]=str(dest)
    f=Path(env["XDG_CONFIG_HOME"])/"magpie"/"providers.json"
    f.parent.mkdir(mode=0o700)
    with socket.socket() as reserved:
        reserved.bind(("127.0.0.1",0));port=reserved.getsockname()[1]
    env["MAGPIE_ADDR"]="127.0.0.1:"+str(port)
    self_provider={"id":"self","name":"own listener","key":"not-used","anthropic":"http://127.0.0.1:"+str(port),"models":[MODEL]}
    f.write_text(json.dumps({"providers":providers+[self_provider]}),encoding="utf8")
    proc=subprocess.Popen([str(binary),"serve"],cwd=root,env=env,stdin=subprocess.DEVNULL,stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL,start_new_session=True)
    try:
        until=time.monotonic()+20
        while proc.poll() is None and time.monotonic()<until:
            try:
                code, hello=fetch(port,"/api/hello")
            except (OSError,ValueError): time.sleep(.07);continue
            if code==200:break
        else:raise RuntimeError("isolated gateway failed to start")
        assert hello.get("name")=="magpie" and hello.get("no_account_discovery") is True
        yield port,hello
    finally:
        if proc.poll() is None:
            proc.terminate()
            try:proc.wait(timeout=4)
            except subprocess.TimeoutExpired:proc.kill();proc.wait(timeout=4)

def run(strict,old):
    report={}
    with tempfile.TemporaryDirectory(prefix="magpie-strict-") as tmp, endpoint() as a,endpoint() as b:
        providers=[{"id":"a","name":"A","key":"mock-a","anthropic":"http://127.0.0.1:"+str(a.server_port),"models":[MODEL],"fallback":["b/"+MODEL]},
                   {"id":"b","name":"B","key":"mock-b","anthropic":"http://127.0.0.1:"+str(b.server_port),"models":[MODEL]}]
        a.redirect=providers[1]["anthropic"]+"/v1/messages"
        body={**turn,"model":"a/"+MODEL}
        before=(0,0)
        with gateway(old,Path(tmp)/"old",providers) as (port,h):
            assert not h.get("harbor_strict_messages_v1")
            assert fetch(port,ROOT+"models")[0]==404
            assert fetch(port,ROOT+"messages",body,"synthetic-no-authority")[0]==404
            assert (len(a.calls),len(b.calls))==before
            report["old_no_capability"]={"strict_GET":404,"strict_POST":404,"upstream_hits":[0,0]}
        with gateway(strict,Path(tmp)/"new",providers) as (port,h):
            assert h.get("harbor_strict_messages_v1") is True
            code,doc=fetch(port,ROOT+"models")
            assert code==200
            route={x["id"]:x for x in doc["data"]}
            assert set(route)=={"a/"+MODEL,"b/"+MODEL}
            report["self_origin_listed"]=False
            ar,br=route["a/"+MODEL],route["b/"+MODEL]
            assert ar["harbor_route_token"]!=br["harbor_route_token"] and ar["harbor_route_binding"]!=br["harbor_route_binding"]
            for name,up,expected in (("normal",200,200),("quota",429,429),("redirect",307,502)):
                a.code=up
                n=len(a.calls)
                code,_=fetch(port,ROOT+"messages",body,ar["harbor_route_token"])
                assert code==expected and len(a.calls)==n+1 and not b.calls and a.calls[-1]==("/v1/messages",MODEL,True)
                report["strict_"+name]={"status":code,"upstream_hits":[1,0],"exact_model":True}
            for name,path,which,token,expected in (("other_route","messages",body,br["harbor_route_token"],403),("tokens","messages/count_tokens",body,ar["harbor_route_token"],403 if h.get("harbor_strict_count_v1") else 404)):
                before=(len(a.calls),len(b.calls))
                assert fetch(port,ROOT+path,which,token)[0]==expected and (len(a.calls),len(b.calls))==before
                report["strict_"+name]={"status":expected,"upstream_hits":[0,0]}
            a.code=429
            before=(len(a.calls),len(b.calls))
            code,_=fetch(port,"/v1/messages",body)
            delta=[len(a.calls)-before[0],len(b.calls)-before[1]]
            assert code==200 and min(delta)>0
            report["ordinary_same_binary_quota"]={"status":code,"upstream_hits":delta}
    for kind,binary in (("strict",strict),("unpatched",old)):
        with binary.open("rb") as f:report[kind+"_sha256"]=hashlib.file_digest(f,"sha256").hexdigest()
    return report

if __name__=="__main__":
    p=argparse.ArgumentParser()
    p.add_argument("--strict",required=True,type=Path);p.add_argument("--unpatched",required=True,type=Path)
    args=p.parse_args()
    print(json.dumps(run(args.strict.resolve(),args.unpatched.resolve()),sort_keys=True))
