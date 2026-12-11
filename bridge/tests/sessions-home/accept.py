#!/usr/bin/env python3
"""Actual XTest device motion/click/keys → xterm → tmux → isolated Harbor.
Usage: accept.py <ah-home> <sessions-check> <new-evidence-dir> <cols> <rows> [plain]"""
import hashlib,json,os,pathlib,re,shlex,struct,subprocess,sys,tempfile,time,zlib
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]/"facet-finder"))
from xevents import XEvents

P=pathlib.Path
ah,checker,out=(P(i).absolute() for i in sys.argv[1:4])
cols,rows=map(int,sys.argv[4:6]);plain=len(sys.argv)>6 and sys.argv[6]=="plain"
out.mkdir()
base=P(tempfile.mkdtemp(prefix="harbor-sessions-layouts.facet-batch.sessions-home.",dir="/workspace"))
root=base/"sandbox-accept";root.mkdir(mode=0o700)
for name in ("home","state","data","config","cache","runtime","screen"):
    (root/name).mkdir(mode=0o700)
env=dict(PATH="/usr/local/bin:/usr/bin:/bin",TERM="xterm-256color",COLORTERM="truecolor",LANG="C.UTF-8",LC_ALL="C.UTF-8",
         HOME=str(root/"home"),XDG_STATE_HOME=str(root/"state"),XDG_CONFIG_HOME=str(root/"config"),XDG_DATA_HOME=str(root/"data"),
         XDG_CACHE_HOME=str(root/"cache"),XDG_RUNTIME_DIR=str(root/"runtime"),AGENT_HARBOR_BRIDGE_HOME=str(root/"db"),HERDR_BIN_PATH=str(root/"no-live-herdr"),AGENT_HARBOR_HERDR_BIN=str(root/"no-live-herdr"),
         HTTP_PROXY="http://127.0.0.1:1",HTTPS_PROXY="http://127.0.0.1:1")
if plain:env.update(NO_COLOR="1",AGENT_HARBOR_ASCII="1")
sl=subprocess.Popen(["sleep","240"],start_new_session=True,env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
tm=["tmux","-S",str(root/"tmux")]
log=[]; frames=[]; rpc=term=display=None
title="HarborSessionsHomeCapture"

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
    if len(k) == 1 and k.isupper() and mod is None:
        k,mod=k.lower(),"Shift_L"
    ui.key(k,mod);logwith("X11-key",key=k,modifier=mod);time.sleep(.12)
def tm_text(v):
    tc("send-keys","-t","facet:0.0","-l",v);logwith("literal search text",text=v)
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

def title_case(expected, mod=None):
    for c in expected:
        key(c.lower(), "Shift_L" if c.isupper() else mod)
def click_text(s):
    for y,line in enumerate(capture().splitlines()):
        if s in line:
            x=len(line[:line.index(s)])
            ui.cell(x,y,cols,rows);ui.click()
            logwith("X11-click",target=s,x=x,y=y)
            return
    raise AssertionError("could not hit " + s)
def absent(*terms):
    frame=capture()
    assert all(x not in frame for x in terms),(terms,frame)
def begin():
    return subprocess.Popen(["xterm","-title",title,"-geometry",f"{cols}x{rows}+0+0","-b","0","-fa","DejaVu Sans Mono","-fw","WenQuanYi Zen Hei Mono","-fs","13","-bg","#282A33","-fg","#ECECF2","-xrm","*shiftEscape: always","-e",*tm,"-f",str(conf),"new-session","-s","facet",str(ah)+" _app"],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
try:
    run([checker,"-test.run","^TestWorkbenchNativeEvidence$"],dict(env,WORKBENCH_EVIDENCE="seed",WORKBENCH_FIXTURE_GROUP=str(sl.pid)))
    path=root/"db"/"herdr"/"herdr.sock";path.parent.mkdir(mode=0o700,exist_ok=True)
    rpc=subprocess.Popen([sys.executable,str(P(__file__).resolve().parents[1]/"facet-finder"/"fixture_rpc.py"),str(path)],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    for _ in range(60):
        if path.is_socket():break
        time.sleep(.05)
    assert path.is_socket()
    env["HERDR_SOCKET_PATH"]=str(path)
    before=snapshot("before")
    conf=root/"tmux.conf"
    conf.write_text("set -g status off\nset -g focus-events on\nset -g default-terminal tmux-direct\nset -as terminal-features ',xterm*:RGB'\nset -as terminal-overrides ',xterm*:Tc'\nset -sg escape-time 0\n")
    display=subprocess.Popen(["Xvfb","-displayfd","1","-screen","0","2100x1150x24","-nolisten","tcp","-fbdir",str(root/"screen")],stdout=subprocess.PIPE,stderr=subprocess.PIPE,env=env)
    env["DISPLAY"]=":"+display.stdout.readline().decode().strip()
    term=begin();ui=XEvents(env,title)
    assert tc("display-message","-p","-t","facet:0.0","#{pane_width} #{pane_height}").strip()==f"{cols} {rows}"
    wait("Sessions","New session","Release notes")
    key("equal");wait("Left pane","Search bar")
    key("Escape");wait("Search sessions")
    if cols>=100:
        wait("1 Lenses","3 Session context")
    save("01-home-direct")
    click_text("Search sessions");title_case("Release");wait("Release")
    key("Return");wait("Release notes")
    save("02-pinned-search")
    key("C");wait("Current sessions")
    key("equal");wait("Left pane","Right pane","Search bar","Right content")
    key("Right");key("Right");key("Down");key("Right");key("Down");key("Right")
    save("03-custom-layout")
    key("Return");wait("Sessions layout saved")
    absent("Search sessions, projects", "1 Lenses")
    prefs=root/"db"/"session-workbench-components.json"
    v=json.loads(prefs.read_text())
    assert (v["left"],v["right"],v["search_pinned"])==("hidden","collapsed",False),v
    save("04-minimal-latched")
    key("slash");wait("Search sessions")
    key("x");wait("x");absent("Remove record")
    key("Escape");key("Escape");wait("Current sessions")
    key("F");wait("Lenses","STATUS")
    key("x");absent("Remove record")
    save("05-reveal-filters")
    key("Escape");wait("Current sessions")
    key("p");wait("READ-ONLY PREVIEW")
    key("x");absent("Remove record")
    save("06-reveal-preview")
    key("Escape");wait("Current sessions")
    if cols < 65:
        key("3");wait("Session context")
        key("Escape");wait("Current sessions")
    for k,s in [("l","SMART LENS"),("f","SESSION FOLDERS"),("w","WORK JOURNAL")]:
        key(k);wait(s);key("Escape");wait("Current sessions")
    # The two copies of Release notes are identified by their stable catalog
    # order; stop at the first one and use a real visual click.
    key("slash");title_case("Release");key("Return");wait("Release notes")
    key("i");wait("WORKSPACE")
    save("07-native-details")
    key("Escape");wait("Release notes")
    key("b");wait("Batch")
    # Real mouse drag: extend across both same-title records, reverse to
    # contract, re-extend, then release. No shift modifier dependency.
    key("slash");title_case("Release");key("Return");wait("Release notes")
    rows_of_release=[i for i,line in enumerate(capture().splitlines()) if "Release notes" in line]
    assert len(rows_of_release)==2, capture()
    first,second=rows_of_release
    ui.cell(13,first,cols,rows);ui.press()
    ui.cell(13,second,cols,rows);wait("Drag preview","+2 marks")
    save("08a-drag-extend")
    ui.cell(13,first,cols,rows);wait("Drag preview","+1 marks")
    save("08b-drag-shrink")
    ui.cell(13,second,cols,rows);wait("Drag preview","+2 marks")
    ui.release();wait("2 marked")
    logwith("X11-press-motion-reverse-motion-release",first=first,second=second)
    wait("[x]" if plain else "■")
    key("F");wait("Lenses","Atlas");click_text("Atlas");wait("Atlas")
    key("x");wait("Remove","1 hidden")
    save("08c-exact-batch-review")
    key("Escape");wait("Cancelled")
    key("b")
    assert snapshot("after-review")==before
    key("q");assert term.wait(timeout=12)==0
    term=begin();ui=XEvents(env,title)
    wait("Sessions","Release notes")
    absent("Search sessions, projects", "1 Lenses","Batch ·")
    assert json.loads(prefs.read_text())==v
    key("equal");wait("hidden","collapsed","on demand")
    save("09-restarted-layout")
    key("Escape");key("q")
    assert term.wait(timeout=12)==0
    assert snapshot("after-restart")==before
    (out/"receipt.json").write_text(json.dumps(dict(size=f"{cols}x{rows}",monochrome=plain,
        transport="Native Harbor _app over xterm 398/tmux 3.5a with real X11 device events",
        binary_sha256=hashlib.sha256(ah.read_bytes()).hexdigest(), unchanged_12_row_payloads=True,
        restarted_same_private_fixture=True,prefs=v,actions=log,frames=frames),indent=2))
    print(out)
finally:
    if term and term.poll() is None:term.terminate()
    if rpc:rpc.terminate();rpc.wait(timeout=4)
    if display:display.terminate()
    sl.terminate();sl.wait(timeout=4)
