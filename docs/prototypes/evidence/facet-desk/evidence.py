"""Instrument a real ah sessions desk PTY (tmux + xterm + private Xvfb)."""
import json, os, pathlib, re, subprocess as sp, sys,time,signal,shlex,hashlib
rd=pathlib.Path(sys.argv[1]);dim=sys.argv[2] if len(sys.argv)>2 else '120x30';W,H=map(int,dim.split('x'));sb=rd/('sandbox-'+dim+'-'+str(os.getpid()));sb.mkdir(mode=0o700);(sb/'home').mkdir();(sb/'run').mkdir(mode=0o700)
home=sb/'home'
env={**os.environ,'HOME':str(home),'XDG_RUNTIME_DIR':str(sb/'run'),'XDG_STATE_HOME':str(home/'state'),'XDG_CONFIG_HOME':str(home/'config'),'AGENT_HARBOR_BRIDGE_HOME':str(sb/'db'),'HERDR_SOCKET_PATH':'','HERDR_ACTIVE_PANE_ID':'','TERM':'xterm-256color','COLORTERM':'truecolor','LANG':'C.UTF-8'}
for k in list(env):
 if ('TOKEN' in k or 'KEY' in k) and k not in ('TERM','XDG_CONFIG_HOME'):env.pop(k)
conf=sb/'tmux.conf';conf.write_text('set -g status off\nset -g default-terminal "tmux-256color"\nset -as terminal-features ",xterm*:RGB"\n')
events=[];socket=str(sb/'tmux'); kept=[];eventlog=sb/'actions.ndjson'; resultroot=rd/('current-'+dim+'.txt');resultroot.write_text(str(sb))
def run(args,e=None,**kw):return sp.run(list(map(str,args)),env=e or env,check=True,capture_output=True,**kw)
def event(op,**kw):
 entry={'seq':len(events)+1,'action':op,**kw};events.append(entry);print(json.dumps(entry,ensure_ascii=False),flush=True);open(eventlog,'a').write(json.dumps(entry,ensure_ascii=False)+'\n')
def tc(*args):return run(['tmux','-f',conf,'-S',socket,*args]).stdout.decode()
def ptxt():return tc('capture-pane','-p','-t','desk:0.0')
def wait(s,t=8):
 end=time.monotonic()+t
 while time.monotonic()<end:
  try:
   b=ptxt()
   if s in b:return b
  except sp.CalledProcessError:pass
  time.sleep(.12)
 try:b=ptxt()
 except Exception:b='[no pane]'
 raise RuntimeError('Missing: '+s+'\n'+b)
def keys(*v):tc('send-keys','-t','desk:0.0',*v);event('keys',keys=v);time.sleep(.23)
def text(s):tc('send-keys','-t','desk:0.0','-l',s);event('text',text=s);time.sleep(.18)
def helper(mode,out=None):
 extra={'FACET_EVIDENCE':mode,'FACET_EVIDENCE_GID':str(sl.pid)}
 if out:extra['FACET_EVIDENCE_FILE']=str(sb/out)
 return run([rd/'bcheck','-test.run','^TestFacetDeskEvidenceHelper$'],{**env,**extra}).stdout
def state(name):
 f=name+'.json';helper('state',f);v=json.loads((sb/f).read_text());event(name,count=len(v),ids=[a['ID'] for a in v]);return v
def snap(label):
 time.sleep(.45);(sb/(label+'.txt')).write_text(ptxt());(sb/(label+'.ansi')).write_text(tc('capture-pane','-e','-p','-t','desk:0.0'))
 out=run(['xwininfo','-name','FacetDeskCapture']).stdout.decode();wid=re.search(r'Window id: (0x[0-9a-fA-F]+)',out)[1];w=re.search(r'Width: (\d+)',out)[1];h=re.search(r'Height: (\d+)',out)[1];run(['python3',rd/'xshot.py',wid,w,h,sb/(label+'.png')]);event('x11-frame',name=label,size=[int(w),int(h)],terminal=dim)
def session():
 # set-environment is explicit on the private server; no real sessions or stale env.
 cmd=shlex.join([str(rd/'ah'),'sessions','desk'])
 tc('new-session','-d','-x',str(W),'-y',str(H),'-s','desk',cmd)
def closeproc(p):
 if p and p.poll() is None:p.terminate();p.wait(timeout=3)
sl=sp.Popen(['sleep','600'],start_new_session=True,env=env);xv=xt=None
try:
 helper('seed');initial=state('before')
 with open(sb/'display','w') as of:
  xv=sp.Popen(['Xvfb','-displayfd',str(of.fileno()),'-screen','0','1920x1080x24','-nolisten','tcp','-noreset'],pass_fds=(of.fileno(),),env=env,stdout=sp.DEVNULL,stderr=open(sb/'xvfb.log','w'))
 for _ in range(80):
  display=(sb/'display').read_text().strip()
  if display:break
  time.sleep(.08)
 env['DISPLAY']=':'+display
 session();xt=sp.Popen(['xterm','-display',env['DISPLAY'],'-title','FacetDeskCapture','-geometry',dim+'+0+0','-fa','DejaVu Sans Mono','-fs','13','-bg','#282A33','-fg','#ECECF2','-b','4','-xrm','*allowTitleOps: false','-e','tmux','-S',socket,'attach-session','-t','desk'],env=env,stdout=sp.DEVNULL,stderr=open(sb/'xterm.log','w'))
 wait('Release notes',12);actual=tc('display-message','-p','-t','desk:0.0','#{pane_width}x#{pane_height}').strip();assert actual==dim,(actual,dim);event('initial',cols=W,rows=H)
 # Choose status "Stopped" and mark duplicate titles across Atlas and Beacon.
 keys('1','Down','Down','Enter');wait('Stopped');keys('Home','Space','Down','Space');wait('2 marked')
 snap('01-basket')
 # Status + project. Rail still points at Stopped (index 2); Atlas index 5.
 keys('1','Home','Down','Down','Down','Down','Down','Enter');wait('1 hidden');snap('02-hidden')
 keys('x');wait('hidden marks excluded');snap('03-review-one');review=ptxt();assert '00000000000000000000000000000001' in review and '00000000000000000000000000000002' not in review
 keys('Enter');wait('Cancelled');after=state('after-cancel');assert initial==after
 keys('t');text('Signal');keys('Enter');wait('Apply label');keys('y');wait('completed');tagged=state('after-label');assert [a['ID'] for a in tagged if 'signal' in (a['Tags'] or [])]==['0'*31+'1']
 # Kill ONLY our owned terminal-client process; clean start into the same private fixture,
 # proving a persisted label and a non-persisted transient basket.
 keys('C-c');time.sleep(.5)
 try:tc('has-session','-t','desk')
 except sp.CalledProcessError:session()
 else:
  # ctrl+c can return to a parent popup; use our private tmux pane's exit, not user sessions.
  tc('respawn-pane','-k','-t','desk:0.0',shlex.join([str(rd/'ah'),'sessions','desk']))
 if xt.poll() is not None:
  xt=sp.Popen(['xterm','-display',env['DISPLAY'],'-title','FacetDeskCapture','-geometry',dim+'+0+0','-fa','DejaVu Sans Mono','-fs','13','-bg','#282A33','-fg','#ECECF2','-b','4','-xrm','*allowTitleOps: false','-e','tmux','-S',socket,'attach-session','-t','desk'],env=env,stdout=sp.DEVNULL,stderr=open(sb/'xterm2.log','w'))
 wait('Release notes',12);keys('1','End','Enter');wait('#signal');snap('04-label-reopened');assert 'Perf audit' not in ptxt()
 keys('c','1','Home','Down','Down','Enter','Home','Space','Down','Space');wait('2 marked');keys('x');wait('hidden marks excluded');rv=ptxt();assert '00000000000000000000000000000001' in rv and '00000000000000000000000000000002' in rv
 snap('05-review-two');keys('y');wait('2 completed');final=state('after-delete');assert len(final)==10 and {a['ID'] for a in initial}-{a['ID'] for a in final}=={'0'*31+'1','0'*31+'2'};assert [a for a in initial if a['ID'] not in {'0'*31+'1','0'*31+'2'}]==final;snap('06-receipt')
 keys('c','1','Home','Down','Down','Enter','Home','Space','Down','Space','t');text('follow-up');keys('Enter');wait('Apply label');keys('y');wait('2 completed')
 keys('c','1','End');snap('07-custom-labels');event('PASS',only_removed=['S01','S02'],hidden_safeguard=True,tag_restart=True)
finally:
 try:tc('kill-server')
 except:pass
 for p in (xt,xv,sl):
  try:closeproc(p)
  except:pass

