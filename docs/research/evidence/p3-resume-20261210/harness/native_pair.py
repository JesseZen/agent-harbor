"""Two real Herdr-owned Codex TUIs through product pool and account switch. Only loopback synthetic requests."""
import sys, os, time, socket, json, subprocess, threading, secrets, hashlib, shlex, errno
from pathlib import Path
from types import SimpleNamespace
R=Path(os.environ['P3_NATIVE_ROOT']).resolve(); A=Path(os.environ['P3_NATIVE_SUPPORT']).resolve(); W=Path(os.environ['P3_HERDR_PREFIX']).resolve()
if R.parent!=Path('/workspace') or not R.name.startswith('harbor-p3-dot-resume-cnb.'):raise SystemExit('use a fresh disposable /workspace/harbor-p3-dot-resume-cnb.* lab')
check_busy=os.environ.get('P3_NATIVE_BUSY')=='1'
for inp,want in [(A/'src/lab.py','52af51cb5143d8dcbd722d46d9b276c4cf6591a24abbd3838ead075286f3de6a'),(A/'src/driver.py','1dfc7931ae0641e1e90a34ac6c12de97756e8e0e1cbfbd84a9f89b51f6137895'),(A/'bin/guard','930ef32c66e2ad465ce27a22eed537120126cf376df672d5f61bbef11c140ba9'),(A/'bin/codex-0.174.0','3ad531ae35b6619a9a6545d8d337aefb6efe9a63c7595da813a2c1e837944c1f'),(W/'bin/herdr','25786ad1f6069f78eea49c8cae7aa1442a3e48d3a169e2fd4adc278d5d6698a9')]:
 with open(inp,'rb') as f:
  h=hashlib.sha256()
  while block:=f.read(1<<20):h.update(block)
 if h.hexdigest()!=want:raise SystemExit('unexpected lab input: '+inp.name)
N=int(os.environ.get('P3_NATIVE_WINDOWS','2'))
if N not in (2,10) or (check_busy and N!=2):raise SystemExit('supported: N2, N2 busy, or N10')
uid=49423
assert subprocess.run(['getent','passwd',str(uid)],stdout=subprocess.DEVNULL).returncode!=0
assert subprocess.run(['pgrep','-u',str(uid)],stdout=subprocess.DEVNULL).returncode==1
sys.path.insert(0,str(A/'src'));import lab, driver
lab.UID=uid;lab.P=R;driver.P=R;driver.UID=uid;native=W/'bin/herdr';cx=(A/'bin/codex-0.174.0')
ref=sys.argv[1];mode=sys.argv[2] if len(sys.argv)>2 else 'pooled'
assert mode in ['pooled','private']
ev=[];started=time.monotonic()
def rec(phase,**kw):event=dict(t=round(time.monotonic()-started,4),phase=phase,**kw);print(json.dumps(event,sort_keys=True),flush=True);ev.append(event)
def eventually(check,msg,secs=18):
 end=time.monotonic()+secs;last=None
 while time.monotonic()<end:
  try:
   x=check()
   if x:return x
  except (FileNotFoundError,ConnectionRefusedError,socket.timeout,ConnectionResetError) as e:last=repr(e)
  time.sleep(.10)
 raise TimeoutError(msg,last)
class Native:
 def __init__(self,l):
  self.l=l; self.n=0; self.clients={}; self.counts={}
  base=lab.allow(lab.allow(l.run/'ahhome')/'herdr');self.path=base/'h.sock'
  conf=l.run/'herdr.toml';lab.put(conf,'onboarding = false\n[update]\nversion_check=false\nmanifest_check=false\n')
  l.env.update(SHELL='/bin/bash',HERDR_SOCKET_PATH=str(self.path),HERDR_CONFIG_PATH=str(conf),AH_PROFILE_WORKSPACE='p3lab-space',AH_PROFILE_ID='p3lab-profile',AH_PROFILE_ENVIRONMENT='p3lab-env')
  self.server=lab.Proc(l,[str(A/'bin/guard'),str(l.run),str(l.api.port),'--',str(native),'server'],'real-herdr')
  eventually(lambda:self.path.is_socket() and self.rpc('pane.list') is not None,'real Herdr start')
  if not self.rpc('pane.list')['panes']: self.rpc('workspace.create',cwd=str(l.cwd),focus=True)
  self.initial=eventually(lambda:self.rpc('pane.list')['panes'],'real Herdr initial pane')[0]['pane_id']
 def rpc(self,m,**qs):
  self.n+=1; self.counts[m]=self.counts.get(m,0)+1
  with socket.socket(socket.AF_UNIX) as c:
   c.settimeout(3);c.connect(str(self.path));c.sendall((json.dumps(dict(id='p3pair-'+str(self.n),method=m,params=qs))+'\n').encode())
   d=json.loads(c.makefile('rb').readline(2<<20))
  if 'error' in d:raise RuntimeError(m,str(d['error'])[:280])
  return d['result']
 def split(self,token,k):
  prev={p['pane_id'] for p in self.rpc('pane.list')['panes']}
  target=self.initial
  if N>2 and len(prev)>2:
   self.rpc('workspace.create',cwd=str(self.l.cwd),focus=True)
   target=eventually(lambda:next((v['pane_id'] for v in self.rpc('pane.list')['panes'] if v['pane_id'] not in prev),None),'new Herdr workspace')
   prev={p['pane_id'] for p in self.rpc('pane.list')['panes']}
  self.rpc('pane.split',target_pane_id=target,direction='right',cwd=str(self.l.cwd),focus=True,env={'AH_CODEX_PROGRAM_THREAD':'','AGENT_HARBOR_SESSION_ID':k,'AH_SESSION_RUN_TOKEN':token})
  p=eventually(lambda:next((v for v in self.rpc('pane.list')['panes'] if v['pane_id'] not in prev),None),'new native pane')
  return p['pane_id'],p['tab_id']
 def sample(self,p):
  one=self.rpc('pane.get',pane_id=p)['pane']; two=self.rpc('pane.process_info',pane_id=p)['process_info']; group=two.get('foreground_process_group_id');pr=one.get('codex_program') or {}
  return dict(phase_agent=one.get('agent_status'),status=pr.get('status'),group=pr.get('group'),fg=group,revision=one.get('revision'),agent=one.get('agent'),pane=p,terminal=one.get('terminal_id'),pid_matches_binary=bool(group and Path('/proc',str(group),'exe').resolve()==cx.resolve()))
 def lines(self,p):
  d=self.rpc('pane.read',pane_id=p,source='visible',lines=50);return json.dumps(d)
 def idle(self,p):
  s=self.sample(p);return s if s['pid_matches_binary'] and s['fg']==s['group'] and s['status']=='idle' and s['phase_agent'] in ('idle','done') else None
 def close(self):
  if self.server.p.poll() is None and self.path.is_socket():self.rpc('server.stop')
 def send(self,p,mark):
  self.rpc('pane.send_text',pane_id=p,text=mark);time.sleep(.32);self.rpc('pane.send_keys',pane_id=p,keys=['Enter'])
driver.Herdr=Native
l=lab.Lab('pair'); d=None
try:
 rec('guarded_start',ref=ref,mode=mode,lab=l.run.name,uid=uid,transport='synthetic loopback TLS only')
 d=driver.Driver(l,ref,mode);d.install(); rec('registry',fixture='synthetic A + B only')
 panes=[]
 for i in range(N):
  k='m'+str(i);token=secrets.token_hex(12);p,tab=d.h.split(token,k)
  h=d.req('create',ID=k,Run=token,Pane=p,Tab=tab); rec('create',i=i,pane=p,tab=tab,pooled=bool(h['gen']),server=h['server_pid']); panes.append((k,p,h))
  assert bool(h['gen'])==(mode=='pooled')
  args=[str(A/'bin/codex'),'--remote','unix://'+h['target'],'-C',str(l.cwd),'--no-alt-screen']
  d.h.rpc('pane.send_input',pane_id=p,text=shlex.join(args),keys=['Enter'])
  def owned_foreground():
   q=d.h.sample(p); return q['fg'] if q['pid_matches_binary'] else None
  fg=eventually(owned_foreground,'native foreground PID before relay opens',4);d.req('bind',ID=k,PID=fg)
  def ready():
   q=d.h.idle(p)
   if q:return q
   scr=d.h.lines(p)
   if 'Try new model' in scr:d.h.rpc('pane.send_keys',pane_id=p,keys=['Escape'])
   return None
  try:q=eventually(ready,'real TUI owned native Herdr idle',18)
  except Exception:rec('not_idle',**d.h.sample(p));raise
  rec('native_idle',**q);assert q['fg']==fg;assert d.req('verify',ID=k)['verified']
  def request(mark):
   n=len(l.api.events);d.h.send(p,mark);return l.api.wait(lambda e:e.get('latest')==mark,n,12)
  m=f'P3MARK_pair_{i}_0';e=request(m);rec('before',pane=p,marker=m,fixture=e['fixture_id'],http=e['http']);assert e['fixture_id']=='A' and e['http']==200
  eventually(lambda:d.h.idle(p),'idle after genuine loopback fixture')
 assert len({h['server_pid'] for _,_,h in panes})==(1 if mode=='pooled' else N)
 if mode=='pooled':
  assert d.req('members',IDs=[k for k,p,h in panes])['members_verified'] and not d.req('members',IDs=['m0'])['members_verified']
 if check_busy:
  # While a genuine native turn is held at the synthetic HTTP endpoint, a switch must not change the on-disk credential.
  active=threading.Event();release=threading.Event();emit=l.api.emit
  def hold(e):
   emit(e)
   if e.get('latest')=='P3MARK_busy_0_0':
    active.set()
    if not release.wait(25): raise TimeoutError('held synthetic endpoint timed out')
  try:
   l.api.emit=hold;pa=panes[0][1];d.h.send(pa,'P3MARK_busy_0_0');assert active.wait(7)
   def busy():
    x=d.h.sample(pa);return x if x['status']=='working' and x['phase_agent']=='working' and x['group']==x['fg'] and x['pid_matches_binary'] else None
   x=eventually(busy,'real native working foreground',5); f=l.cx/'auth.json';bf=f.read_bytes();bstat=f.stat()
   blocked=d.req('switch',IDs=[k for k,p,h in panes],Tag='B',check=False);af=f.read_bytes();astat=f.stat()
   rec('real_busy_before_write',status=x['status'],foreground_verified=x['pid_matches_binary'] and x['group']==x['fg'],result_ok=blocked['ok'],reason=blocked.get('err',''),same_auth_bytes=bf==af,same_auth_inode=(bstat.st_dev,bstat.st_ino)==(astat.st_dev,astat.st_ino))
   assert not blocked['ok'] and bf==af and (bstat.st_dev,bstat.st_ino)==(astat.st_dev,astat.st_ino)
  finally:
   release.set();l.api.emit=emit
  eventually(lambda:d.h.idle(pa),'real foreground returns idle after synthetic endpoint release',10)
 sw=d.req('switch',IDs=[k for k,p,h in panes],Tag='B',check=False)
 rec('production_switch',ok=sw['ok'],state=sw.get('state'),outcomes=[{'state':x.get('State'),'detail':x.get('Detail')} for x in (sw.get('outcomes') or [])],err=sw.get('err',''),elapsed_ns=sw.get('elapsed_ns'))
 assert sw['ok'] and len(sw['outcomes'])==N and all(x['State']=='switched' for x in sw['outcomes'])
 for i,(k,p,h) in enumerate(panes):
  m=f'P3MARK_pair_{i}_1';e=request(m);rec('after',pane=p,marker=m,fixture=e['fixture_id'],http=e['http']);assert e['fixture_id']=='B' and e['http']==200
  assert all(f'P3MARK_pair_{j}_0' not in e['markers'] for j in range(N) if j!=i) and f'P3MARK_pair_{i}_0' in e['markers']
  eventually(lambda:d.h.idle(p),'idle after B')
 back=d.req('switch',IDs=[k for k,p,h in panes],Tag='A',check=False)
 rec('production_switch_back',ok=back['ok'],state=back.get('state'),outcomes=[x.get('State') for x in (back.get('outcomes') or [])],err=back.get('err',''),elapsed_ns=back.get('elapsed_ns'))
 assert back['ok'] and len(back['outcomes'])==N and all(x['State']=='switched' for x in back['outcomes'])
 for i,(k,p,h) in enumerate(panes):
  m=f'P3MARK_pair_{i}_2';e=request(m)
  own={f'P3MARK_pair_{i}_{n}' for n in range(3)}
  foreign={f'P3MARK_pair_{j}_{n}' for j in range(N) if j!=i for n in range(3)}
  rec('restored',pane=p,marker=m,fixture=e['fixture_id'],http=e['http'],own_history=sorted(own.intersection(e['markers'])),foreign_history_count=len(foreign.intersection(e['markers'])))
  assert e['fixture_id']=='A' and e['http']==200 and own.issubset(e['markers']) and not foreign.intersection(e['markers'])

 rec('PASS',product_entry='switchProfileCodexLogin',actual_TUIs=N,actual_Herdr=True,synthetic_requests=(3*N+(1 if check_busy else 0)),real_accounts=False)
finally:
 if d:d.close()
 l.close()
