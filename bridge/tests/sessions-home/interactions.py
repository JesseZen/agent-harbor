#!/usr/bin/env python3
"""Actual XTest device motion/click/keys → xterm → tmux → isolated Harbor.
Usage: interactions.py <ah-home> <sessions-check> <new-evidence-dir> <cols> <rows> [plain]"""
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
def save(name, delay=.22):
    time.sleep(delay)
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
def fast_x_key(keycode, modifier=None):
    if modifier:
        mod = ui.x.XKeysymToKeycode(ui.d,ui.x.XStringToKeysym(modifier.encode()))
        ui.t.XTestFakeKeyEvent(ui.d,mod,1,0)
    k=ui.x.XKeysymToKeycode(ui.d,ui.x.XStringToKeysym(keycode.encode()))
    ui.t.XTestFakeKeyEvent(ui.d,k,1,0)
    ui.t.XTestFakeKeyEvent(ui.d,k,0,0)
    if modifier:
        ui.t.XTestFakeKeyEvent(ui.d,mod,0,0)
    ui.x.XSync(ui.d,0)
def trend(probe, n=10):
    values=[]
    for _ in range(n):
        t0=time.monotonic_ns();probe()
        deadline=time.monotonic()+.5
        found=False
        while time.monotonic()<deadline:
            frame=capture(True)
            if cols>=90:
                line=next((s for s in frame.splitlines()[-2:] if "o*Context" in s or "o Context" in re.sub(r"\x1b\[[0-9;?]*[A-Za-z]","",s)),"")
                found=bool(line and ("48;2;190;183;242" in line or "o*Context" in line))
            else:
                found="Find a saved tag" in capture()
            if found:break
            time.sleep(.002)
        if not found:raise AssertionError(("feedback was not rendered", capture(True)))
        values.append((time.monotonic_ns()-t0)/1e6)
        if cols>=90:
            time.sleep(.16)
        else:
            fast_x_key("Escape")
            # Wait for the redraw acknowledging the canceled inline input.
            for attempt in range(12):
                if "Find a saved tag" not in capture():break
                time.sleep(.006)
    return values
def stepper_hit(label,direction):
    for y,line in enumerate(capture().splitlines()):
        if label in line:
            choices=("<","‹","◀") if direction=="prev" else (">","›","▶")
            lower=line.index(label)+len(label)
            x=next((i for i,c in enumerate(line) if i>lower and c in choices),None)
            assert x is not None,(label,direction,line)
            return (x,y)
    raise AssertionError(label)
def click_at(xy):
    ui.cell(*xy,cols,rows)
    ui.click()
def archived_caret(frame,marker):
    for line in frame.splitlines():
        parts=line.split("│")
        center=parts[1] if len(parts)==3 else parts[0]
        if "Milestone" in center:
            return center.lstrip().startswith(marker)
    return False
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
    if cols>=90:
        assert capture().count("= Layout")==1
    key("g");wait("Old draft","Milestone","Archived")
    for _ in range(3):
        if archived_caret(capture(),"> "):break
        key("Down")
    assert archived_caret(capture(),"> "),capture()
    if cols>=90:
        key("3");wait("Milestone","Session context")
        assert archived_caret(capture(),"> "),capture()
        save("01-archived-confirmed-caret")
        key("1");wait("Lenses","Milestone")
        assert archived_caret(capture(),"› " if not plain else ": "),capture()
        save("02-live-rail-retained-caret")
        key("2");assert archived_caret(capture(),"> "),capture()
    key("equal");wait("Left pane","Right pane","Search bar","Right content")
    right=stepper_hit("Left pane","next")
    click_at(stepper_hit("Left pane","prev"));wait("hidden")
    assert stepper_hit("Left pane","next")==right,capture()
    click_at(right);wait("expanded")
    assert all(stepper_hit(label,"next")[0]==right[0] for label in ["Right pane","Search bar","Left content","Right content"])
    click_at(stepper_hit("Search bar","next"));wait("on demand")
    assert "w Journal" not in capture() and "1 Left" not in capture()
    save("03-shared-layout-stepper")
    key("Return");wait("Sessions layout saved","Milestone")
    assert archived_caret(capture(),"> "),capture()
    key("Escape");wait("Current sessions")
    if cols>=90:
        # Focus a valid stopped managed record with enough context to expand.
        key("slash");title_case("Release");key("Return");wait("Release notes")
        latency=trend(lambda:fast_x_key("o"),6)
        key("Escape");wait("Current sessions")
    else:
        key("slash");title_case("Release");key("Return");wait("Release notes")
        latency=trend(lambda:fast_x_key("t","Shift_L"),6)
    if "Search: Release" not in capture():
        key("slash");title_case("Release");key("Return");wait("Release notes")
    fast_x_key("t","Shift_L")
    wait("Find a saved tag","Release notes")
    absent("SESSION TAGS")
    save("04-inline-tags-hidden-search")
    key("x");key("w");key("p");wait("xwp")
    absent("READ-ONLY PREVIEW","Remove record","WORK JOURNAL")
    key("Escape");wait("Search: Release","Release notes")
    absent("Find a saved tag")
    key("T");wait("Find a saved tag");key("Tab");wait("Type a tag to add")
    title_case("audit")
    key("Return");wait("audit")
    # A typed label is only reviewed, not written before confirmation.
    assert not (root/"db"/"session-labels-v1.json").exists()
    key("Escape");wait("Cancelled")
    key("w");wait("WORK JOURNAL","No saved entries")
    frame=capture().splitlines()
    assert any("Back" in line for line in frame[rows-2:]),frame
    assert not any("Enter jump" in line or "Esc Back" in line for line in frame[:rows-2]),frame
    save("05-journal-docked-empty")
    key("Escape");key("q");assert term.wait(timeout=12)==0
    assert snapshot("after")==before
    r=dict(size=f"{cols}x{rows}",monochrome=plain,binary_sha256=hashlib.sha256(ah.read_bytes()).hexdigest(),
           exact_synthetic_rows_unchanged=True,physical_actions=log,frames=frames,
           probe="o (footer paint on same route)" if cols>=90 else "T (inline search visible)",latency_samples_ms=latency)
    (out/"receipt.json").write_text(json.dumps(r,indent=2))
    print(out,r["probe"],latency)

finally:
    if term and term.poll() is None:term.terminate()
    if rpc:rpc.terminate();rpc.wait(timeout=4)
    if display:display.terminate()
    sl.terminate();sl.wait(timeout=4)
