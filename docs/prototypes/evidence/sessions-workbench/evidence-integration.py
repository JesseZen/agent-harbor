"""Drive the built Harbor executable in a private, synthetic CNB terminal."""
import json, os, pathlib, re, shlex, subprocess as sp, sys, time
rd=pathlib.Path(sys.argv[1]);dim=sys.argv[2];W,H=map(int,dim.split('x'))
sb=rd/('sandbox-'+dim+'-'+str(os.getpid()));sb.mkdir(mode=0o700);(sb/'home').mkdir();(sb/'run').mkdir(mode=0o700)
home=sb/'home'; eventlog=sb/'keys.ndjson'; socket=sb/'tmux'; events=[]
conf=sb/'tmux.conf';conf.write_text('set -g status off\nset -g default-terminal "tmux-256color"\nset -as terminal-features ",xterm*:RGB"\n')
env={'PATH':os.environ['PATH'],'HOME':str(home),'XDG_RUNTIME_DIR':str(sb/'run'),'XDG_STATE_HOME':str(home/'state'),'XDG_CONFIG_HOME':str(home/'config'),'AGENT_HARBOR_BRIDGE_HOME':str(sb/'db'),'TERM':'xterm-256color','COLORTERM':'truecolor','LANG':'C.UTF-8'}
(rd/('current-'+dim+'.txt')).write_text(str(sb))
def run(args,e=None):
 return sp.run(list(map(str,args)),env=e or env,check=True,capture_output=True)
def event(op,**kw):
 entry={'seq':len(events)+1,'action':op,**kw};events.append(entry);line=json.dumps(entry,ensure_ascii=False);print(line,flush=True)
 with open(eventlog,'a') as f:f.write(line+'\n')
def tc(*args):return run(['tmux','-f',conf,'-S',socket,*args]).stdout.decode()
def ptxt():return tc('capture-pane','-p','-t','desk:0.0')
def wait(text,timeout=10):
 end=time.monotonic()+timeout
 while time.monotonic()<end:
  try:
   f=ptxt()
   if text in f:return f
  except sp.CalledProcessError:pass
  time.sleep(.10)
 try:f=ptxt()
 except Exception:f='[no pane]'
 raise RuntimeError('Missing '+text+'\n'+f)
def keys(*v,delay=.22):
 tc('send-keys','-t','desk:0.0',*v);event('keys',keys=v);time.sleep(delay)
def text(v):
 tc('send-keys','-t','desk:0.0','-l',v);event('text',text=v);time.sleep(.20)
def helper(mode,path=None):
 cfg={'WORKBENCH_EVIDENCE':mode,'WORKBENCH_FIXTURE_GROUP':str(sl.pid)}
 if path:cfg['WORKBENCH_EVIDENCE_FILE']=str(path)
 return run([rd/'check','-test.run','^TestWorkbenchNativeEvidence$'],{**env,**cfg})
def state(name):
 path=sb/(name+'.json');helper('read',path);v=json.loads(path.read_text());event(name,layout=v['Layout'],rows=len(v['Rows']),ids=[r['ID'] for r in v['Rows']]);return v
def snap(name):
 time.sleep(.33)
 (sb/(name+'.txt')).write_text(ptxt())
 (sb/(name+'.ansi')).write_text(tc('capture-pane','-e','-p','-t','desk:0.0'))
 o=run(['xwininfo','-name','HarborWorkbenchCapture']).stdout.decode()
 win=re.search(r'Window id: (0x[0-9a-fA-F]+)',o)[1]
 w,h=[re.search(s+r': (\d+)',o)[1] for s in ('Width','Height')]
 run(['python3',rd/'xshot.py',win,w,h,sb/(name+'.png')])
 event('x11',name=name,viewport=dim,pixels=[int(w),int(h)])
def spawn_xterm():
 return sp.Popen(['xterm','-display',env['DISPLAY'],'-title','HarborWorkbenchCapture','-geometry',dim+'+0+0','-fa','DejaVu Sans Mono','-fs','13','-bg','#282A33','-fg','#ECECF2','-b','4','-xrm','*allowTitleOps: false','-e','tmux','-S',socket,'attach-session','-t','desk'],env=env,stdout=sp.DEVNULL,stderr=open(sb/'xterm.log','a'))
def open_main():
 tc('new-session','-d','-x',str(W),'-y',str(H),'-s','desk',cli)
def chooser(number,name,grab=False):
 keys('s');wait('Session layout')
 keys('Enter');wait('Sessions layout')
 if grab:snap('02-layout-picker')
 keys(str(number),'Enter');wait('Session layout saved')
 keys('Escape');wait('SESSION DESK')
 wait(name)
def confirm(needle):
 keys('Enter');wait(needle);keys('y')
def stop(p):
 if p and p.poll() is None:p.terminate();p.wait(timeout=4)
cli=shlex.join([str(rd/'ah'),'_app'])
sl=sp.Popen(['sleep','600'],env=env,start_new_session=True);xv=xt=None
s1='0'*31+'1';s2='0'*31+'2'
try:
 helper('seed');initial=state('before');assert initial['Layout']=='facet' and len(initial['Rows'])==12
 with open(sb/'display','w') as fh:
  xv=sp.Popen(['Xvfb','-displayfd',str(fh.fileno()),'-screen','0','1920x1080x24','-nolisten','tcp','-noreset'],env=env,pass_fds=(fh.fileno(),),stdout=sp.DEVNULL,stderr=open(sb/'xvfb.log','w'))
 for _ in range(100):
  display=(sb/'display').read_text().strip()
  if display:break
  time.sleep(.05)
 env['DISPLAY']=':'+display
 open_main();xt=spawn_xterm()
 wait('Facet desk',15)
 dims=tc('display-message','-p','-t','desk:0.0','#{pane_width}x#{pane_height}').strip();assert dims==dim,dims
 snap('00-original-sessions')
 keys('b');wait('SESSION DESK');wait('Release notes')
 snap('01-default-facet')
 keys('2','Home','Space','Down','Space');wait('2 marked')
 keys('1','Home','Down','Down','Down','Down','Down','Enter');wait('1 hidden')
 keys('/');text('Release notes');keys('Enter');wait('Release notes')
 keys('t');text('signal');confirm('Apply label');wait('1 completed')
 keys('l','n');text('Atlas shelf');confirm('Save current filters');wait('Atlas shelf');keys('Escape')
 keys('f','n');text('Shipping');confirm('Create an empty folder');wait('Shipping')
 keys('End','m');wait('File reviewed sessions');keys('y');wait('Filed reviewed sessions');keys('Escape')
 keys('w','a');wait('Save visible marked IDs');keys('y');wait('Release notes');keys('Escape')
 shared=state('shared');assert shared['Tags'][s1]==['signal'] and shared['Folders']['ByID'][s1]=='Shipping'
 assert shared['Lenses'][0]['name']=='Atlas shelf' and shared['Journal'][0]['id']==s1
 chooser(2,'Facet Desk + Preview',True);wait('1 hidden')
 if W<112:keys('p')
 wait('ATLAS FIXTURE');snap('03-facet-preview')
 if W<112:keys('Escape')
 # Explicitly refocus the other stable ID; annotation should never lag here.
 keys('c','2','Home','Down')
 if W<112:keys('p')
 frame=wait('BEACON FIXTURE')
 assert 'ATLAS FIXTURE' not in frame
 if W<112:keys('Escape')
 keys('l','Home','Enter');wait('Atlas shelf')
 chooser(3,'Smart Lens');wait('1 hidden');snap('04-smart-lens')
 chooser(4,'Inbox');wait('1 hidden');snap('05-inbox')
 chooser(5,'Work Journal');wait('1 hidden');snap('06-journal')
 keys('x');view=wait('1 reviewed')
 assert s1 in view and s2 not in view
 snap('07-review-only-visible')
 before=state('before-cancel');keys('Enter');wait('Cancelled');after=state('after-cancel');assert before==after
 keys('x');wait('1 reviewed');keys('y');wait('1 completed')
 final=state('after-delete');assert len(final['Rows'])==11 and [r['ID'] for r in final['Rows']]==[r['ID'] for r in initial['Rows'] if r['ID']!=s1]
 assert final['Rows']==[r for r in initial['Rows'] if r['ID']!=s1]
 assert s1 not in final['Tags'] and s1 not in final['Folders']['ByID']
 assert final['Journal'][0]['id']==s1 and final['Lenses'][0]['name']=='Atlas shelf'
 snap('08-delete-receipt')
 keys('C-c',delay=.35)
 try:tc('has-session','-t','desk')
 except sp.CalledProcessError:open_main()
 else:tc('respawn-pane','-k','-t','desk:0.0',cli)
 if xt.poll() is not None:xt=spawn_xterm()
 wait('Facet desk',15);keys('b');wait('Work Journal');wait('0 marked')
 keys('w');wait('Missing');snap('09-journal-reopened')
 result=state('after-reopen');assert result==final
 event('PASS',lens_and_basket_unchanged=True,removed=['S01'],remaining=11,layout='journal',preview_focus_verified=True)
finally:
 try:tc('kill-server')
 except sp.CalledProcessError:pass
 for p in (xt,xv,sl):
  try:stop(p)
  except Exception:pass
