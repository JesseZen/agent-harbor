#!/usr/bin/env python3
"""Physical loopback CountTokens acceptance; no CLI/model inference and no real account. Python 3.11+."""
import argparse
import hashlib
import json
from pathlib import Path
import socket
import tempfile
import threading
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from magpie_strict_boundary import fetch, gateway, MODEL, ROOT

class RecordingCount(BaseHTTPRequestHandler):
    def log_message(self,*_): pass
    def do_POST(self):
        body=json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.calls.append((self.path,body.get("model"),self.headers.get("X-Harbor-Strict-Route") is None))
        if self.server.status==307:
            self.send_response(307);self.send_header("Location",self.server.redirect);self.end_headers();return
        if self.server.status!=200:
            data=b'{"type":"error","error":{"type":"unavailable","message":"synthetic unavailable"}}'
        else:
            data=self.server.raw if self.server.raw is not None else json.dumps({"input_tokens":self.server.n,"context_management":{"original_input_tokens":self.server.n+41}}).encode()
        self.send_response(self.server.status);self.send_header("Content-Type",self.server.content_type)
        self.send_header("Content-Length",str(len(data)));self.end_headers();self.wfile.write(data)

@contextmanager
def recorder(n):
    s=ThreadingHTTPServer(("127.0.0.1",0),RecordingCount);s.n=n;s.calls=[];s.status=200;s.raw=None;s.content_type="application/json"
    t=threading.Thread(target=s.serve_forever,daemon=True);t.start()
    try: yield s
    finally: s.shutdown();t.join();s.server_close()

def run(binary,previous):
    result={}
    with tempfile.TemporaryDirectory(prefix="strict-count-") as td, recorder(317) as a,recorder(907) as b,socket.socket() as down:
        down.bind(("127.0.0.1",0))  # deliberately bound but not listening
        def cfg(id,port):
            return {"id":id,"name":id,"key":"fixture-"+id,"anthropic":f"http://127.0.0.1:{port}","models":[MODEL]}
        providers=[cfg("a",a.server_port),cfg("b",b.server_port),cfg("down",down.getsockname()[1])]
        providers[0]["fallback"]=["b/"+MODEL];providers[2]["fallback"]=["b/"+MODEL]
        a.redirect=f"http://127.0.0.1:{b.server_port}/v1/messages/count_tokens"
        body={"model":"a/"+MODEL,"messages":[{"role":"user","content":"harmless-count-marker"}],"system":"count-only"}
        def rowmap(port):
            code,doc=fetch(port,ROOT+"models")
            assert code==200
            return {x["id"].split("/",1)[0]:x for x in doc["data"]}
        with gateway(previous,Path(td)/"previous",providers) as (port,hello):
            assert hello.get("harbor_strict_messages_v1") is True and not hello.get("harbor_strict_count_v1")
            row=rowmap(port)["a"];assert not row.get("harbor_count_token")
            assert fetch(port,ROOT+"messages/count_tokens",body,row["harbor_route_token"])[0]==404
            assert not a.calls and not b.calls
            result["v1_no_capability"]={"http":404,"hits":[0,0]}
        with gateway(binary,Path(td)/"candidate",providers) as (port,hello):
            assert hello.get("harbor_strict_count_v1") is True
            rows=rowmap(port)
            for row in rows.values(): assert len(row["harbor_count_token"])==64 and row["harbor_count_token"]!=row["harbor_route_token"]
            for label,path,target,token,status in [
                    ("messages_token_on_count","messages/count_tokens","a",rows["a"]["harbor_route_token"],403),
                    ("count_token_on_messages","messages","a",rows["a"]["harbor_count_token"],403),
                    ("peer_token","messages/count_tokens","a",rows["b"]["harbor_count_token"],403),
                    ("unreachable","messages/count_tokens","down",rows["down"]["harbor_count_token"],502)]:
                before=len(a.calls),len(b.calls)
                rc,_=fetch(port,ROOT+path,{**body,"model":target+"/"+MODEL},token)
                assert rc==status and (len(a.calls),len(b.calls))==before
                result[label]={"http":rc,"hits":[0,0]}
            for id,srv in [("a",a),("b",b)]:
                before=len(a.calls),len(b.calls)
                rc,data=fetch(port,ROOT+"messages/count_tokens?beta=true",{**body,"model":id+"/"+MODEL},rows[id]["harbor_count_token"])
                delta=[len(a.calls)-before[0],len(b.calls)-before[1]]
                assert rc==200 and data=={"input_tokens":srv.n,"context_management":{"original_input_tokens":srv.n+41}}
                assert delta==([1,0] if id=="a" else [0,1]) and srv.calls[-1]==("/v1/messages/count_tokens?beta=true",MODEL,True)
                result["count_"+id]={"http":rc,"hits":delta,"native_count":srv.n,"pre_management_count":srv.n+41}
            for name,up,raw,ct,expected in [
                ("no_native_endpoint",404,None,"application/json",404),("provider_unavailable",503,None,"application/json",503),
                ("redirect",307,None,"application/json",502),("bad_number",200,b'{"input_tokens":null}',"application/json",502),
                ("ambiguous",200,b'{"input_tokens":19,"input_tokens":28}',"application/json",502),("bad_media",200,b'{"input_tokens":317}',"text/plain",502),
                ("oversized",200,b'{"input_tokens":317}'+b' '*17000,"application/json",502)]:
                a.status=up;a.raw=raw;a.content_type=ct
                before=len(a.calls),len(b.calls)
                rc,response=fetch(port,ROOT+"messages/count_tokens",body,rows["a"]["harbor_count_token"])
                delta=[len(a.calls)-before[0],len(b.calls)-before[1]]
                assert rc==expected and "input_tokens" not in response and delta==[1,0]
                result[name]={"http":rc,"hits":delta,"synthesized":False}
    for name,exe in [("count_binary",binary),("messages_only_binary",previous)]:
        with exe.open("rb") as f:result[name+"_sha256"]=hashlib.file_digest(f,"sha256").hexdigest()
    return result

if __name__=="__main__":
    p=argparse.ArgumentParser();p.add_argument("--count",type=Path,required=True);p.add_argument("--messages-only",type=Path,required=True)
    args=p.parse_args();print(json.dumps(run(args.count.resolve(),args.messages_only.resolve()),sort_keys=True))
