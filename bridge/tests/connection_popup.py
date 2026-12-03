#!/usr/bin/env python3
"""Connection page popup: owns state; records offline synthetic gateways."""
import argparse, http.server, os, pathlib, shlex, shutil, subprocess, tempfile, threading, time

from popup_harness import find_owned_herdr_socket, make_canonical_tempdir

p=argparse.ArgumentParser();p.add_argument('--binary',required=True);p.add_argument('--herdr',required=True);p.add_argument('--codex',required=True);p.add_argument('--magpie',required=True);p.add_argument('--no-color',action='store_true');a=p.parse_args()
# Exclusively own the discovery address; never probe an existing service.
class DiscoveryHandler(http.server.BaseHTTPRequestHandler):
 def do_GET(self): self.send_error(404)
 def log_message(self,*args): pass
try:
 discovery=http.server.ThreadingHTTPServer(('127.0.0.1',3425),DiscoveryHandler)
except OSError:
 print('SKIP: standard discovery port is in use; no existing service contacted')
 raise SystemExit(77)
threading.Thread(target=discovery.serve_forever,daemon=True).start()
root=make_canonical_tempdir('harbor03-smoke-','/tmp')
env={'PATH':'/usr/bin:/bin:/usr/sbin:/sbin','TERM':'xterm-256color','SHELL':'/bin/sh','LANG':'en_US.UTF-8','COLORTERM':'truecolor'}
if a.no_color:env['NO_COLOR']='1'
for key,leaf in [('HOME','home'),('XDG_CONFIG_HOME','config'),('XDG_DATA_HOME','data'),('XDG_STATE_HOME','state'),('XDG_CACHE_HOME','cache'),('XDG_RUNTIME_DIR','runtime'),('TMPDIR','tmp'),('CODEX_HOME','codex'),('CODEX_SQLITE_HOME','sqlite')]:
 (root/leaf).mkdir(mode=0o700);env[key]=str(root/leaf)
(root/'codex/config.toml').write_text('check_for_update_on_startup = false\n')
(root/'bin').mkdir();shutil.copy2(a.binary,root/'bin/agent-harbor');shutil.copy2(a.herdr,root/'bin/herdr')
native=pathlib.Path(a.codex)
assert native.read_bytes()[:4] in (b'\x7fELF',b'\xcf\xfa\xed\xfe',b'\xca\xfe\xba\xbe'), 'use a native Codex binary, never the npm wrapper'
shutil.copy2(native,root/'bin/codex');(root/'bin/codex').chmod(0o700)
(root/'bin/herdr').chmod(0o700)
(root/'bin/agent-harbor').chmod(0o700)
env['PATH']=str(root/'bin')+':'+env['PATH'];env['AGENT_HARBOR_HERDR_BIN']=str(root/'bin/herdr');env['AGENT_HARBOR_BRIDGE_HOME']=str(root/'harbor')
shutil.copy2(a.magpie,root/'bin/magpie');env['AGENT_HARBOR_MAGPIE_BIN']=str(root/'bin/magpie')
external=None;provider=None
tmux=shutil.which('tmux');sock=str(root/'tmux.sock')
def run(args,check=True):return subprocess.run(list(map(str,args)),env=env,text=True,capture_output=True,check=check)
def tm(*args):return run([tmux,'-S',sock,*args]).stdout
def capture():return tm('capture-pane','-p','-t','app:0.0')
def wait(text):
 end=time.time()+20
 while time.time()<end:
  out=capture()
  if text in out:return out
  time.sleep(.2)
 raise RuntimeError('missing '+text+'\n'+capture())
recorded_herdr_socket=(None,None)
try:
 launcher=root/'launch.sh'
 launcher.write_text('#!/bin/sh\n'+''.join('export '+key+'='+shlex.quote(value)+'\n' for key,value in env.items())+'agent-harbor\nprintf \"exit %s\\n\" \"$?\"\nexec /bin/sh\n')
 launcher.chmod(0o700)
 tm('new-session','-d','-s','app','-x','160','-y','45',str(launcher))
 out=wait('Harbor ^B a')
 recorded_herdr_socket=find_owned_herdr_socket(root/'harbor/herdr')
 assert recorded_herdr_socket[0] is not None, 'failed to record fixture-owned herdr.sock'

 def keys(*items):tm('send-keys','-t','app:0.0',*items);time.sleep(.5)

 import json,unicodedata,socket
 def click(label):
  lines=capture().splitlines();y=next(i for i,line in enumerate(lines) if label in line)
  prefix=lines[y][:lines[y].index(label)];x=sum(2 if unicodedata.east_asian_width(c) in ('W','F') else 0 if unicodedata.combining(c) else 1 for c in prefix)+1
  tm('send-keys','-t','app:0.0','-l',f'\x1b[<0;{x};{y+1}M\x1b[<0;{x};{y+1}m');time.sleep(.4)
 def save(name):(root/(name+'.ansi')).write_text(tm('capture-pane','-e','-p','-t','app:0.0'))
 # Recorded offline external + managed fixtures test truthful failed operations.
 instances=[dict(id='managed',kind='managed',name='Harbor fixture',address='http://127.0.0.1:1',config_dir=str(root/'managed')),dict(id='external-fixture',kind='external',name='External fixture',address='http://127.0.0.1:2',config_dir=str(root/'external'))]
 (root/'harbor/magpie.json').write_text(json.dumps(dict(default='managed',instances=instances)))
 keys('C-b');keys('m');wait('Search gateways');click('External fixture');wait('Selected instance')
 save('connection-external-160')
 click('Start Harbor-managed');wait('Review connection · Start gateway');assert 'Instance  managed' in capture()
 click('Cancel / Back');wait('Search gateways')
 keys('x');wait('Review connection · Stop gateway');assert 'Instance  managed' in capture()
 keys('Escape');wait('Search gateways')
 keys('w');wait('Review connection · Open web management');assert 'Instance  managed' in capture()
 keys('Escape');wait('Search gateways')
 keys('u');assert 'Search gateways' in capture()
 assert json.loads((root/'harbor/magpie.json').read_text())['default']=='managed'
 # Run a genuine external candidate with a synthetic provider in a separate home.
 import urllib.request
 class Provider(http.server.BaseHTTPRequestHandler):
  def do_GET(self):
   data=json.dumps({'data':[{'id':'fixture-model','object':'model'}]}).encode()
   self.send_response(200);self.send_header('Content-Length',str(len(data)));self.end_headers();self.wfile.write(data)
  def log_message(self,*args):pass
 provider=http.server.ThreadingHTTPServer(('127.0.0.1',0),Provider)
 threading.Thread(target=provider.serve_forever,daemon=True).start()
 ext_env=dict(env)
 for key in ['HOME','XDG_CONFIG_HOME','XDG_DATA_HOME','XDG_STATE_HOME','XDG_CACHE_HOME','CODEX_HOME','TMPDIR']:
  directory=root/('external-'+key.lower());directory.mkdir();ext_env[key]=str(directory)
 with socket.socket() as sockport:
  sockport.bind(('127.0.0.1',0));port=sockport.getsockname()[1]
 ext_env.update(MAGPIE_ADDR='127.0.0.1:'+str(port),MAGPIE_NO_ACCOUNTS='1',MAGPIE_CODEX_CALLER_ONLY='1')
 subprocess.run([root/'bin/magpie','provider','add','fixture','url=http://127.0.0.1:'+str(provider.server_port)+'/v1','key=synthetic-only','models=fixture-model'],env=ext_env,check=True,capture_output=True)
 external=subprocess.Popen([root/'bin/magpie','serve'],env=ext_env,stdout=open(root/'external.log','w'),stderr=subprocess.STDOUT)
 address='http://127.0.0.1:'+str(port)
 for attempt in range(100):
  try:
   with urllib.request.urlopen(address+'/api/hello',timeout=1) as response:hello=json.load(response)
   break
  except Exception:time.sleep(.1)
 else:raise RuntimeError('external did not start')
 assert hello['codex_caller_only'] is True
 run([root/'bin/agent-harbor','magpie','bind','--address',address])
 registry=json.loads((root/'harbor/magpie.json').read_text())
 external_id=next(i['id'] for i in registry['instances'] if i['address']==address)
 keys('r');wait('Search gateways');keys('/');keys('-l',address);keys('Enter')
 # The selected verified external remains alive while the named managed target starts/stops.
 keys('s');wait('Review connection · Start gateway');keys('Enter');wait('Magpie action completed')
 assert external.poll() is None
 registry=json.loads((root/'harbor/magpie.json').read_text())
 managed=next(i for i in registry['instances'] if i['id']=='managed')
 assert managed['address']!=address
 keys('x');wait('Review connection · Stop gateway');keys('Enter');wait('Magpie action completed')
 assert external.poll() is None
 with urllib.request.urlopen(address+'/v1/models',timeout=3) as response:catalog=json.load(response)
 assert any('fixture-model' in i['id'] for i in catalog['data'])
 (root/'targets.json').write_text(json.dumps(dict(external=address,external_pid=external.pid,managed=managed['address'],hello=hello,catalog=catalog),indent=2))
 session_bytes=json.dumps([dict(version=2,id='1'*32,name='Preserved connection',working_directory=str(root),cli='codex',mode='magpie',magpie_instance='managed',magpie_model='fixture/fixture-model',started=False,created_at='2026-11-16T00:00:00Z')]).encode()
 (root/'harbor/sessions.json').write_bytes(session_bytes)
 run([root/'bin/agent-harbor','magpie','use',external_id])
 assert json.loads((root/'harbor/magpie.json').read_text())['default']==external_id
 assert (root/'harbor/sessions.json').read_bytes()==session_bytes
 # Enter the actual upstream management UI and return without stopping it.
 keys('Enter');wait('Review connection · Manage providers');keys('Enter')
 wait('1 agents');keys('2');wait('fixture');save('connection-upstream-160')
 keys('q');wait('Selected instance');assert external.poll() is None
 click('Details');wait('IDENTITY');keys('Escape');wait('Selected instance')
 with urllib.request.urlopen(address+'/v1/models',timeout=3) as response:assert 'fixture-model' in response.read().decode()
 save('connection-return-160')
 for cols,rows in [(160,45),(100,30),(80,24),(60,24)]:
  tm('resize-window','-t','app:0','-x',str(cols),'-y',str(rows));time.sleep(.5)
  frame=capture()
  assert '🔌' not in frame, f'legacy decorative emoji remained at {cols}x{rows}:\n{frame}'
  save('connection-'+str(cols))
  keys('s');wait('Review connection · Start gateway');save('connection-confirm-'+str(cols));keys('Escape');wait('Search gateways')
 print('PASS real popup external selected real managed start/stop/cancel/offline/future default preserves saved session across 160x45, 100x30, 80x24, 60x24')

finally:
 if external is not None:external.terminate();external.wait(timeout=10)
 if provider is not None:provider.shutdown();provider.server_close()
 sock_path,sock_id=recorded_herdr_socket
 if sock_path is not None and sock_path.exists():
  st=sock_path.lstat()
  if (st.st_dev,st.st_ino)==sock_id and sock_path.resolve().is_relative_to(root):
   run([root/'bin/agent-harbor','magpie','stop'],check=False)
   run([root/'bin/agent-harbor','stop'],check=False)
 run([tmux,'-S',sock,'kill-server'],check=False)
 discovery.shutdown();discovery.server_close()
 shutil.rmtree(root,ignore_errors=True)
