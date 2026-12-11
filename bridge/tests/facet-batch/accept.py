#!/usr/bin/env python3
"""Actual XTest device motion/click/keys → xterm → tmux → isolated Harbor.
Usage: accept.py <ah-batch> <batch-check> <new-evidence-dir> <cols> <rows> [plain]"""
import hashlib,json,os,pathlib,re,shlex,struct,subprocess,sys,tempfile,time,zlib
from xevents import XEvents

P=pathlib.Path
ah,checker,out=(P(i).absolute() for i in sys.argv[1:4])
cols,rows=map(int,sys.argv[4:6]);plain=len(sys.argv)>6 and sys.argv[6]=="plain"
out.mkdir()
base=P(tempfile.mkdtemp(prefix="harbor-sessions-layouts.facet-batch.",dir="/workspace"))
root=base/"sandbox-accept";root.mkdir(mode=0o700)
for name in ("home","state","data","config","cache","runtime","screen"):
    (root/name).mkdir(mode=0o700)
env=dict(PATH="/usr/local/bin:/usr/bin:/bin",TERM="xterm-256color",COLORTERM="truecolor",LANG="C.UTF-8",LC_ALL="C.UTF-8",
         HOME=str(root/"home"),XDG_STATE_HOME=str(root/"state"),XDG_CONFIG_HOME=str(root/"config"),XDG_DATA_HOME=str(root/"data"),
         XDG_CACHE_HOME=str(root/"cache"),XDG_RUNTIME_DIR=str(root/"runtime"),AGENT_HARBOR_BRIDGE_HOME=str(root/"db"),
         HTTP_PROXY="http://127.0.0.1:1",HTTPS_PROXY="http://127.0.0.1:1")
if plain:env.update(NO_COLOR="1",AGENT_HARBOR_ASCII="1")
sl=subprocess.Popen(["sleep","180"],start_new_session=True,env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
tm=["tmux","-S",str(root/"tmux")]
log=[]; frames=[]; rpc=term=display=None
title="HarborFacetBatchCapture"

def run(cmd,e=None):
    p=subprocess.run(list(map(str,cmd)),env=e or env,capture_output=True,text=True,timeout=15)
    if p.returncode:raise RuntimeError(f"{cmd}\n{p.stdout}\n{p.stderr}")
    return p.stdout
def tc(*args):return run([*tm,*args])
def capture(color=False):return tc("capture-pane","-p",*(["-e"] if color else []),"-t","facet:0.0")
def snapshot(name):
    output=root/(name+".json")
    run([checker,"-test.run","^TestFacetBatchEvidenceSnapshot$"],dict(env,FACET_BATCH_SNAPSHOT=str(output)))
    data=output.read_bytes()
    (out/(name+".json")).write_bytes(data)
    return data
def wait(*need):
    f=""
    for _ in range(90):
        try:f=capture()
        except RuntimeError:pass
        if all(n in f for n in need):return f
        time.sleep(.08)
    (out/"failure.txt").write_text(f)
    raise RuntimeError(f"missing {need!r}\n{f}")
def logwith(name,**kw):log.append(dict(action=name,**kw))
def key(k,mod=None):
    ui.key(k,mod);logwith("X11-key",key=k,modifier=mod);time.sleep(.12)
def tm_text(v):
    tc("send-keys","-t","facet:0.0","-l",v);logwith("literal search text",text=v)
def cell(alias,which="title",where="title"):
    content=capture().splitlines()
    meta=next((i for i,s in enumerate(content) if f"…{alias:08x}" in s),None)
    if meta is None and which=="title" and alias==6:
        row=next(i for i,s in enumerate(content) if "Old draft" in s)
    else:
        assert meta is not None,(alias,which,content)
        row=meta if which=="meta" else meta-1
    # Widths from workbenchGeometry; positions checked against native rows.
    origin=1 if cols<80 else min(25,max(17,(cols-2)//5))+4
    return origin+(3 if where=="box" else 12),row
def mouse(alias,which="title",where="title",click=False,mod=None):
    x,y=cell(alias,which,where);ui.cell(x,y,cols,rows)
    logwith("X11-motion",record=alias,line=which,col=x,row=y)
    if click:
        ui.click(mod);logwith("X11-left",record=alias,line=which,zone=where,modifier=mod)
    time.sleep(.15)

def chunk(tag,data):return struct.pack(">I",len(data))+tag+data+struct.pack(">I",zlib.crc32(tag+data)&0xffffffff)
def save(name):
    time.sleep(.22)
    fb=(root/"screen"/"Xvfb_screen0").read_bytes();hdr=struct.unpack(">25I",fb[:100])
    assert hdr[1]==7 and hdr[7]==0 and hdr[11]==32
    x,y,w,h=ui.x0,ui.y0,ui.w,ui.h;off=hdr[0]+12*hdr[19];raw=[]
    for yy in range(y,y+h):
        pos=off+yy*hdr[12]+x*4; packed=fb[pos:pos+4*w];rgb=bytearray(3*w)
        rgb[::3],rgb[1::3],rgb[2::3]=packed[2::4],packed[1::4],packed[0::4]
        raw.append(b"\0"+rgb)
    png=b"\x89PNG\r\n\x1a\n"+chunk(b"IHDR",struct.pack(">IIBBBBB",w,h,8,2,0,0,0))+chunk(b"IDAT",zlib.compress(b"".join(raw),7))+chunk(b"IEND",b"")
    (out/(name+".png")).write_bytes(png)
    (out/(name+".ansi")).write_text(capture(True))
    (out/(name+".txt")).write_text(capture())
    frames.append(dict(name=name,width=w,height=h,sha256=hashlib.sha256(png).hexdigest()))
    def pixel(c,r):
        xx=int((c+.2)*w/cols);yy=int((r+.1)*h/rows);start=1+xx*3
        return tuple(raw[yy][start:start+3])
    return pixel

def near(actual,expected):return max(abs(a-b) for a,b in zip(actual,expected))<=1

def box(frame,s):
    vals=[line for line in frame.splitlines() if "Release notes" in line or "跨项目" in line]
    return any(s in line for line in vals)
def cursor_on(frame,alias):
    lines=frame.splitlines()
    for i,l in enumerate(lines):
        if f"…{alias:08x}" in l and i:return bool(re.search(r'(?:›|> )\s*(?:[□✓]|\[[ x]\])?\s*\S',lines[i-1]))
    return False
try:
    run([checker,"-test.run","^TestWorkbenchNativeEvidence$"],dict(env,WORKBENCH_EVIDENCE="seed",WORKBENCH_FIXTURE_GROUP=str(sl.pid)))
    path=root/"db"/"herdr"/"herdr.sock";path.parent.mkdir(mode=0o700,exist_ok=True)
    rpc=subprocess.Popen([sys.executable,str(P(__file__).with_name("fixture_rpc.py")),str(path)],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    for _ in range(50):
        if path.is_socket():break
        time.sleep(.04)
    assert path.is_socket()
    env["HERDR_SOCKET_PATH"]=str(path)
    before=snapshot("before")
    conf=root/"tmux.conf"
    conf.write_text("set -g status off\nset -g default-terminal tmux-direct\nset -as terminal-features ',xterm*:RGB'\nset -as terminal-overrides ',xterm*:Tc'\nset -sg escape-time 0\n")
    display=subprocess.Popen(["Xvfb","-displayfd","1","-screen","0","2100x1150x24","-nolisten","tcp","-fbdir",str(root/"screen")],stdout=subprocess.PIPE,stderr=subprocess.PIPE,env=env)
    env["DISPLAY"]=":"+display.stdout.readline().decode().strip()
    tc("-f",conf,"new-session","-d","-s","facet","-x",str(cols),"-y",str(rows),shlex.join([str(ah),"_app"]))
    term=subprocess.Popen(["xterm","-title",title,"-geometry",f"{cols}x{rows}+0+0","-b","0","-fa","DejaVu Sans Mono","-fw","WenQuanYi Zen Hei Mono","-fs","13","-bg","#282A33","-fg","#ECECF2","-xrm","*shiftEscape: always","-e",*tm,"attach-session","-t","facet"],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    ui=XEvents(env,title)
    assert tc("display-message","-p","-t","facet:0.0","#{pane_width} #{pane_height}").strip()==f"{cols} {rows}"
    wait("Facet desk");key("b")
    basic=wait("SESSION DESK","Batch selection","Release notes")
    assert not any(box(basic,v) for v in ["□","✓","[ ]","[x]"])
    baseline=save("01-browse")
    mouse(2)
    hovered=wait("Batch selection")
    assert cursor_on(hovered,1) and not cursor_on(hovered,2),hovered
    sample=save("02-hover-independent")
    x2,y2=cell(2)
    if not plain:
        assert sample(x2+2,y2)==sample(x2+2,y2+1) and near(sample(x2+2,y2),(58,59,66)),(sample(x2+2,y2),sample(x2+2,y2+1))
        assert baseline(x2+2,y2)!=sample(x2+2,y2)
    mouse(2,"meta",click=True)
    assert cursor_on(wait("Batch selection"),2)
    key("space");assert not box(wait("Batch selection"),"✓")
    key("Return");wait("Cancel")
    save("03-single-open")
    key("Escape");assert cursor_on(wait("Batch selection"),2)
    key("b");wait("BATCH MODE","No marks")
    empty=save("04-batch-empty")
    mouse(2,where="box",click=True);wait("1 marked")
    mouse(3,"meta")
    f=wait("1 marked");assert cursor_on(f,2) and not cursor_on(f,3)
    selected=save("05-checked-and-hover")
    hover_rgb=marked_rgb=None
    x2,y2=cell(2);x3,y3=cell(3)
    if not plain:
        marked_rgb=selected(x2+2,y2);hover_rgb=selected(x3+2,y3+1)
        assert near(marked_rgb,(56,51,72)) and near(hover_rgb,(58,59,66)),(marked_rgb,hover_rgb)
    mouse(3,"meta",click=True);assert cursor_on(wait("1 marked"),3)
    key("space");wait("2 marked")
    mouse(1,click=True)
    # S06 title may be the final visible physical line in a compact frame.
    mouse(6,click=True,mod="Shift_L");f=wait("5 marked")
    assert ("✓" if not plain else "[x]") not in next(z for z in f.splitlines() if "Detached recorder" in z)
    save("06-shift-range")
    key("Up","Shift_L");wait("4 marked")
    mouse(3,"meta",click=True,mod="Alt_L");wait("3 marked")
    mouse(3,click=True,mod="Super_L");wait("3 marked")
    key("1");key("Home")
    for i in range(5):key("Down")
    key("Return");wait("Lens  Atlas","3 marked","1 hidden")
    # The first Shift gesture after changing filters establishes a fresh
    # anchor rather than extending the stale cross-project one.
    key("Down","Shift_L");wait("Range reset","3 marked","1 hidden")
    key("x");f=wait("Active, launching")
    assert "REVIEW REMOVAL" not in f and snapshot("after-protected-refusal")==before
    save("07a-protected-refusal")
    assert cursor_on(f,4)
    key("space");wait("2 marked","1 hidden")
    key("x");f=wait("REVIEW REMOVAL","1 hidden marks excluded")
    assert "00000000000000000000000000000001" in f
    assert "00000000000000000000000000000002" not in f
    save("07b-reviewed-scope")
    key("Return");wait("Cancelled","2 marked");assert snapshot("after-review-cancel")==before
    key("Escape");wait("Batch ended","Batch selection")
    assert not any(box(capture(),v) for v in ["□","✓","[ ]","[x]"])
    key("b");wait("No marks")
    key("Escape");wait("Batch selection")
    save("08-batch-exit")
    key("Escape");wait("Facet desk")
    assert snapshot("after-exit")==before
    (out/"receipt.json").write_text(json.dumps(dict(size=f"{cols}x{rows}",monochrome=plain,backend="actual XTest device motion/click/keys into CNB xterm 398 + tmux 3.5a, real production Harbor _app with disposable 12-record SQLite",hover_rgb=hover_rgb,marked_rgb=marked_rgb,rows_before=12,exact_row_payload_unchanged=True,sha256_before=hashlib.sha256(before).hexdigest(),binary_sha256=hashlib.sha256(ah.read_bytes()).hexdigest(),actions=log,frames=frames),indent=2))
    print(out)
finally:
    if term:term.terminate()
    subprocess.run(tm+["kill-server"],env=env,capture_output=True)
    if display:display.terminate()
    if rpc:rpc.terminate()
    sl.terminate()
