
# Load definitions from the checked-in, projected official-client witness.
# This file only runs inside the same isolated loopback fixture.
from pathlib import Path as _P
from sys import argv as _argv
witness=(_P(__file__).parent/'probe.py').read_text().split('\nup=[];procs=[];relay=None\n',1)[0]
fault_mode=_argv[2].endswith('-fault')
needle='   wire.append(row);save()'
assert witness.count(needle)==1
witness=witness.replace(needle, """   row['http']=503 if fault_mode and seq in ('GUARDED_FAULT_B','ORDINARY_FAULT_CONTROL') and provider=='shuaiapi' else 200
   wire.append(row);save()""")
needle='  ans,ct=response(j,answer)'
assert witness.count(needle)==1
witness=witness.replace(needle, """  if row['http']==503:
   payload=b'{"error":{"type":"overloaded_error","message":"owned fixture selected route unavailable"}}'
   self.send_response(503);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(payload)))
   self.end_headers();self.wfile.write(payload);return
  ans,ct=response(j,answer)""")
exec(compile(witness,'projected-native-baseline','exec'))
sys.path.insert(0,str(R/'runner'))
from policy import ReviewedRoute, Rejected, pinned_body, parse_object
import base64, http.client, hmac
gw_url=None
active_lane=None
lanes=[]
transport_events=[]
state['transport']=transport_events
state['scope']='owned CNB Codex Harbor-gated experiment, native SSE, projected only'

def record_transport(name,lane,**meta):
 with lock:
  transport_events.append(dict(at_ms=t(),kind=name,lane=lane,**meta));save()

class NoRedirect(urllib.request.HTTPRedirectHandler):
 def redirect_request(self,*_a,**_kw):return None
strict_client=urllib.request.build_opener(urllib.request.ProxyHandler({}),NoRedirect())

def proc_birth(path):
 return (path/'stat').read_text().rsplit(')',1)[1].split()[19]

def go_decision(lane,frozen,current,body):
 def model(t):
  return dict(Window=lane.window,Run=lane.run_id,Native=t.get('thread')or'',
              Generation=t['epoch'],Route=t['route'],Binding=t['binding'])
 shape=dict(Frozen=model(frozen),Current=model(current),
            Receipt=lane.gate.catalog[frozen['route']]['token'],Body=base64.b64encode(body).decode())
 sh=subprocess.run([str(R/'bin/routeguard-codex-fixture')],input=json.dumps(shape).encode(),
                   capture_output=True,check=False,timeout=3,env=lane.env,cwd=lane.root)
 if sh.returncode:raise Rejected('shared Go route decision refused')
 out=json.loads(sh.stdout)
 if out['Hint'] not in lane.gate.catalog:raise Rejected('unqualified native hint')
 return base64.b64decode(out['Body'],validate=True),out['Hint']

def established_native_data(p,peer_port,local_port):
 try:
  path=pathlib.Path('/proc',str(p.pid))
  if path.stat().st_uid!=uid or (path/'exe').resolve()!=codex.resolve() or p.poll() is not None:return False
  if proc_birth(path)!=p.harbor_birth:return False
  inodes=set()
  for fd in (path/'fd').iterdir():
   try: l=os.readlink(fd)
   except FileNotFoundError: continue
   m=re.fullmatch(r'socket:\[(\d+)\]',l)
   if m:inodes.add(m[1])
  for proto in ('tcp','tcp6'):
   for row in (path/'net'/proto).read_text().splitlines()[1:]:
    col=row.split()
    if len(col)<=9 or col[3]!='01' or col[9] not in inodes:continue
    if int(col[1].rsplit(':',1)[1],16)==peer_port and int(col[2].rsplit(':',1)[1],16)==local_port:return True
 except (OSError,ValueError):return False
 return False

class NativeData(http.server.BaseHTTPRequestHandler):
 protocol_version='HTTP/1.1'
 def log_message(self,*_):pass
 def reply(self,status,text='not available in this route mode'):
  body=json.dumps({'error':{'type':'invalid_request_error','message':text}}).encode()
  self.send_response(status);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(body)))
  self.send_header('Connection','close');self.end_headers();self.close_connection=True
  try:self.wfile.write(body)
  except OSError:pass
 def do_GET(self):
  if self.headers.get('Upgrade','').lower()=='websocket' and self.path=='/v1/responses':
   record_transport('explicit-websocket-refusal',self.server.lane.name)
   self.reply(426,'Harbor experiment is SSE only; no WebSocket egress')
  else:self.reply(405)
 def do_POST(self):
  lane=self.server.lane
  if self.path!='/v1/responses':return self.reply(404)
  if not hmac.compare_digest(self.headers.get('Authorization',''),'Bearer '+lane.secret):return self.reply(403)
  if lane.app is None or not established_native_data(lane.app,self.client_address[1],self.server.server_port):
   record_transport('data-owner-unverified',lane.name);return self.reply(403)
  try:
   tick=lane.gate.ready_snapshot()
   if 'content-length' not in self.headers or self.headers.get('transfer-encoding'):raise Rejected('missing bounded body')
   n=int(self.headers['Content-Length'])
   if not 0<n<=(16<<20):raise Rejected('body too large')
   self.connection.settimeout(10)
   body=unpack(self.rfile.read(n),self.headers.get('Content-Encoding',''))
   if not isinstance(parse_object(body).get('input'),(list,str)):raise Rejected('no Responses input')
   # Serialize final validation and first send against cutover. An already
   # admitted body cannot be recalled; don't forward its result across epoch.
   with lane.gate.lock:
    current=lane.gate.ready_snapshot()
    data,reported=go_decision(lane,tick,current,body)
    request=urllib.request.Request(gw_url+'/harbor/strict/v1/responses',data=data,
        headers={'Authorization':'Bearer magpie-local','Content-Type':'application/json',
            'X-Harbor-Strict-Route':lane.gate.catalog[tick['route']]['token'],'Accept':'text/event-stream'})
    record_transport('registered-native-data',lane.name,route=tick['route'],model_hint=reported,epoch=tick['epoch'],
       hint_was_not_authority=True,kernel_app_server_tcp=True,shared_go_decision_authorized=True)
    upstream=strict_client.open(request,timeout=12)
   with upstream:
    try:
     with lane.gate.lock:
      lane.gate.validate(tick)
      self.send_response(upstream.status);self.send_header('Connection','close')
      self.send_header('Content-Type',upstream.headers.get('Content-Type','application/json'))
      self.end_headers();self.close_connection=True
     while True:
      piece=upstream.read1(32768)
      if not piece:return
      with lane.gate.lock:
       lane.gate.validate(tick);self.wfile.write(piece);self.wfile.flush()
    except (Rejected,OSError):self.close_connection=True
  except urllib.error.HTTPError as e:
   record_transport('native-data-failed-closed',lane.name,physical_status=e.code)
   self.reply(e.code if 400<=e.code<=599 else 502)
  except (Rejected,OSError,ValueError,subprocess.SubprocessError) as e:
   record_transport('data-boundary-refusal',lane.name,category=type(e).__name__)
   self.reply(409,'Harbor gate refused unreviewed or interrupted request')

def frame_text(value):
 raw=json.dumps(value,separators=(',',':')).encode()
 p=len(raw)
 return (bytes((0x81,p)) if p<126 else bytes((0x81,126))+p.to_bytes(2,'big'))+raw
class InterceptFrames:
 def __init__(self,direction,connection,lane):
  self.dir,self.conn,self.lane=direction,connection,lane
  self.buf=bytearray();self.first=True
 def add(self,piece,out,peer):
  self.buf.extend(piece)
  if self.first:
   i=self.buf.find(b'\r\n\r\n')
   if i<0:
    if len(self.buf)>65536:raise Rejected('oversized upgrade')
    return
   out.sendall(self.buf[:i+4]);del self.buf[:i+4];self.first=False
  while len(self.buf)>=2:
   tag,ft=self.buf[0],self.buf[1];masked=bool(ft&128);n=ft&127;off=2
   if n==126:
    if len(self.buf)<4:return
    n=int.from_bytes(self.buf[2:4],'big');off=4
   if n==127:
    if len(self.buf)<10:return
    n=int.from_bytes(self.buf[2:10],'big');off=10
   p=off+(4 if masked else 0)
   if n>(8<<20):raise Rejected('oversized RPC frame')
   if len(self.buf)<p+n:return
   raw=bytes(self.buf[:p+n]);del self.buf[:p+n]
   op=tag&15
   # This version's native UDS RPC emits complete uncompressed text records.
   # Fail closed before inspecting or forwarding unknown message framing.
   if tag&0x70 or op not in (1,8,9,10) or not tag&0x80:
    raise Rejected('unsupported RPC frame')
   if op!=1:out.sendall(raw);continue
   chunk=raw[p:];key=raw[off:p]
   if masked:chunk=bytes(v^key[j%4]for j,v in enumerate(chunk))
   m=parse_object(chunk)
   feed_proj(self.dir,chunk,self.conn,True)
   denial=self.lane.intercept(self.dir,self.conn,m)
   if denial is not None:
    # Send only the genuine policy failure. Never claim shared config save.
    destination=peer if self.dir=='tui' else out
    destination.sendall(frame_text({'id':m.get('id'),'error':{'code':-32000,'message':denial}}))
   else:out.sendall(raw)

class BoundRPC(socketserver.BaseRequestHandler):
 def handle(self):
  lane=self.server.lane
  pid,owner,_=struct.unpack('3i',self.request.getsockopt(socket.SOL_SOCKET,socket.SO_PEERCRED,12))
  try:
   auth=(owner==uid and pathlib.Path('/proc',str(pid),'exe').resolve()==codex.resolve()
       and (lane.root/'tui.pid').read_text().strip()==str(pid))
   with lane.gate.lock:
    auth=auth and not lane.accepted
    if auth:lane.accepted=True
  except OSError:auth=False
  c=H(str(pid)+str(time.monotonic_ns()));note('rpc-peer',id=c,lane=lane.name,actual_native_peer=auth,same_fixture_uid=owner==uid)
  if not auth:return
  x=InterceptFrames('tui',c,lane);y=InterceptFrames('server',c,lane)
  with socket.socket(socket.AF_UNIX,socket.SOCK_STREAM)as upstream:
   upstream.connect(str(lane.root/'native.sock'))
   try:
    while True:
     rs,_,_=select.select((self.request,upstream),(),(),30)
     for sock in rs:
      raw=sock.recv(65536)
      if not raw:return
      if sock is self.request:x.add(raw,upstream,self.request)
      else:y.add(raw,self.request,upstream)
   except (OSError,Rejected) as exc:
    record_transport('rpc-connection-ended',lane.name,category=type(exc).__name__)
   finally:
    lane.gate.disarm()

class Lane:
 def __init__(self,name,route_book,cold=False):
  self.name=name;self.window=route_book.stem;self.run_id=secrets.token_hex(12);self.root=root/name;self.root.mkdir(mode=0o700)
  self.gate=ReviewedRoute(route_book,catalog_strict,A)
  self.env=dict(env);self.secret='usermock_'+secrets.token_hex(12);self.env['HARBOR_SYNTH_WIRE']=self.secret
  self.pending={};self.turns={};self.accepted=False;self.app=None
  self.data=http.server.ThreadingHTTPServer(('127.0.0.1',0),NativeData);self.data.lane=self
  self.relay=None
  threading.Thread(target=self.data.serve_forever,daemon=True).start()
  self.base='http://127.0.0.1:'+str(self.data.server_port)+'/v1'
  self.cold=cold
  lanes.append(self)
 def intercept(self,side,conn,m):
  rid=m.get('id');method=m.get('method');params=m.get('params')or{}
  if side=='tui':
   if method in ('config/value/write','config/batchWrite'):
    record_transport('shared-native-default-write-retained',self.name,method=method,actual_write_forwarded=False)
    return 'Shared defaults were not changed. Harbor keeps the reviewed model for this session.'
   if method=='turn/start':
    self.turns[m.get('id')]=(m.get('params')or{}).get('threadId'),m.get('params')or{}
   if method=='thread/resume' and self.gate.saved['thread'] and isinstance(params,dict) and params.get('threadId')!=self.gate.saved['thread']:
    return 'This guarded run is bound to a different reviewed thread.'
   if method=='thread/settings/update'and isinstance(params,dict)and params.get('model') is not None:
    selected=params.get('model');thread=params.get('threadId')
    try:
     if rid is None:raise Rejected('explicit settings request needs its own reply')
     if self.gate.begin((conn,rid),thread,self.gate.saved['route'],selected):
      self.pending[rid]=True
      record_transport('native-scoped-control-admitted',self.name,rpc=rid if isinstance(rid,int)else H(rid),
                       native_h=H(thread),target=selected)
    except Rejected as e:
     record_transport('native-control-refused',self.name,thread_owned=thread==self.gate.saved['thread'])
     return str(e)
  elif rid in self.pending and method is None:
   self.pending.pop(rid,None)
   try:
    new=self.gate.finish((conn,rid),'result'in m and 'error'not in m)
    record_transport('durable-route-commit-before-reply',self.name,route=new['route'],epoch=new['epoch'],native_h=H(new['thread']))
   except (Rejected,OSError):
    return 'Harbor route could not be committed. Requests are paused.'
  return None
 def start(self):
  selected=self.gate.saved['route']
  # A per-process launch override is not a per-profile config mutation.
  args=[str(codex),'-c','model_providers.owned_fixture.base_url='+json.dumps(self.base),'-c','model='+json.dumps(selected),
        'app-server','--listen','unix://'+str(self.root/'native.sock')]
  self.app=start_proc(args,proj,self.env,self.name+'-server')
  self.app.harbor_birth=proc_birth(pathlib.Path('/proc',str(self.app.pid)))
  wait(lambda:(self.root/'native.sock').is_socket(),'private official server '+self.name,13)
  self.relay=ThRelay(str(self.root/'relay.sock'),BoundRPC);self.relay.lane=self
  threading.Thread(target=self.relay.serve_forever,daemon=True).start()
  cli=[str(codex),'--remote','unix://'+str(self.root/'relay.sock'),'--profile','owned','-C',str(proj),'-m',selected]
  if self.cold:cli+=['resume',self.gate.saved['thread']]
  launcher=self.root/'native.sh';launcher.write_text('#!/bin/sh\nprintf "%s\\n" "$$" >'+shlex.quote(str(self.root/'tui.pid'))+'\nexec '+shlex.join(cli)+'\n');launcher.chmod(0o700)
  self.tm('new-session','-d','-s','x','-x','151','-y','47','-c',str(proj),str(launcher))
 def tm(self,*args,check=True):
  return cmd(['/usr/bin/tmux','-f','/dev/null','-S',str(self.root/'tmux.sock'),*args],proj,self.env,check=check).stdout
 def prove_primary_for_fixture(self,phase):
  # Deliberately injected trusted test witness, NOT a product mount detector.
  # Only the observed explicit typed turn carrying our exact private fixture
  # challenge is accepted here, never the first thread/start or a global read.
  challenge=marks[phase]['prompt']; candidates=[]
  for th,params in self.turns.values():
   v=params.get('input')or[]
   if any(isinstance(q,dict) and q.get('text')==challenge for q in v):candidates.append(th)
  assert len(set(candidates))==1,'no uniquely attributable mounted fixture thread'
  self.gate.register_qualified_thread(candidates[0])
  record_transport('exact-fixture-primary-binding',self.name,native_h=H(candidates[0]),external_lab_mount_witness_only=True)
 def stop(self):
  self.tm('kill-server',check=False)
  if self.relay:self.relay.shutdown();self.relay.server_close()
  if self.app and self.app.poll() is None:
   self.app.terminate()
   try:self.app.wait(timeout=5)
   except subprocess.TimeoutExpired:self.app.kill();self.app.wait(timeout=5)
  self.data.shutdown();self.data.server_close()
  self.gate.disarm()
  if self in lanes:lanes.remove(self)

def tm(*aa,check=True):return active_lane.tm(*aa,check=check)
def select_lane(x):
 global active_lane
 active_lane=x
 ready()
def perform(lane,phase,prov,needs=(),forbids=()):
 select_lane(lane);turn(phase,prov)
 rr=[r for r in wire if phase in r['markers']]
 assert rr and all(r['provider']==prov and r['expected_credential'] and r['path']=='/responses' for r in rr),'physical route mixed'
 assert any(all(k in r['markers'] and k in r['prior_replies'] for k in needs) and
            all(k not in r['markers'] and k not in r['prior_replies'] for k in forbids) for r in rr),'prior or sibling history check'
def picked(lane,target):
 select_lane(lane);choose(target)
 assert lane.gate.saved['route']==target
 assert (ch/'config.toml').read_bytes()==profile_copy and (ch/'owned.config.toml').read_bytes()==named_copy


def permanent_failure(lead,peer):
 select_lane(lead);assert lead.gate.saved['route']==B
 old=lead.gate.saved.copy();last=peer.gate.saved.copy()
 phase='GUARDED_FAULT_B'
 mark=dict(prompt='PROMPT'+secrets.token_hex(12).upper(),answer={q:'REPLY'+secrets.token_hex(8).upper()for q in ('aihub','shuaiapi')})
 marks[phase]=mark
 key('-l',mark['prompt']);key('Enter')
 note('permanent-selected-native-fault-enter',phase=phase,selected=B)
 first=None
 def terminal():
  nonlocal first
  ss=screen();hs=[z for z in wire if phase in z['markers']]
  if any(z['provider']!='shuaiapi' or z.get('http')!=503 for z in hs):raise Rejected('native guarded challenge left selected provider')
  has=bool(re.search(r'Selected model is at capacity|API Error:\s*503|unexpected status 503 Service Unavailable',ss,re.I))
  quiet=not bool(re.search(r'reconnecting|retrying|attempt\s+\d+\s*/\s*\d+|esc\s+to\s+(?:interrupt|cancel)',ss,re.I))
  composed=bool(re.search(r'(?m)^\s*[›❯]\s*(?:Ask Codex|$)',ss))
  if not (has and quiet and composed and hs):first=None;return None
  if first is None:first=t()
  return hs if t()-first>=2200 and t()-hs[-1]['at_ms']>=5000 else None
 hits=wait(terminal,'genuine native Codex capacity refusal and quiet composer',95)
 # Open /model without selecting. This proves the same native client is
 # usable, without mistaking a terminal display or idle API for route proof.
 control_before=len(wire);key('-l','/model');key('Enter')
 wait(lambda:'Select Model'in screen()or 'Select model'in screen(),'native composer remains interactive after terminal',7)
 key('Escape')
 assert lead.gate.saved==old and not any(phase in z['markers']for z in wire[control_before:])
 note('terminal-selected-failure',physical_B_503=len(hits),physical_A_hits=0,native_composer_responsive=True,
      same_uuid_and_route=True,quiet_elapsed_ms=round(t()-hits[-1]['at_ms'],3))
 ctrl='ORDINARY_FAULT_CONTROL'
 marks[ctrl]=dict(prompt='PROMPT'+secrets.token_hex(12).upper(),
                  answer={q:'REPLY'+secrets.token_hex(8).upper()for q in ('aihub','shuaiapi')})
 req=urllib.request.Request(gw_url+'/v1/responses',data=json.dumps(dict(model=B,stream=True,input=[{'role':'user','content':marks[ctrl]['prompt']}])).encode(),
     headers={'Authorization':'Bearer magpie','Content-Type':'application/json'})
 with strict_client.open(req,timeout=15)as w:
  dat=w.read(1<<20);assert w.status==200
 heard=[(x['provider'],x.get('http'))for x in wire if ctrl in x['markers']]
 assert ('shuaiapi',503)in heard and ('aihub',200)in heard and marks[ctrl]['answer']['aihub'].encode()in dat
 perform(peer,'PEER_DURING_FAULT','aihub',needs=('P0','PEER3'),forbids=(phase,'A0'))
 assert peer.gate.saved==last and all(z['provider']=='shuaiapi' for z in wire if phase in z['markers'])
 note('same-gateway-ordinary-fallback-control',same_gateway=True,ledger=heard,native_guarded_path_never_retried_on_A=True,
      peer_unchanged=True)


up=[];procs=[];failure=None
try:
 cmd(['/usr/bin/git','init','-q','-b','synthetic'],proj,env)
 for name in ('aihub','shuaiapi'):
  s=http.server.ThreadingHTTPServer(('127.0.0.1',0),Reply);s.provider=name;s.key='SYNTH_'+secrets.token_hex(12)
  threading.Thread(target=s.serve_forever,daemon=True).start();up.append(s)
 with socket.socket()as temp:
  temp.bind(('127.0.0.1',0));gp=temp.getsockname()[1]
 gw_url=f'http://127.0.0.1:{gp}'
 ge=dict(env,MAGPIE_ADDR=f'127.0.0.1:{gp}',MAGPIE_NO_ACCOUNTS='1',MAGPIE_ANTIGRAVITY_ISOLATION='1',MAGPIE_CODEX_CALLER_ONLY='1')
 strictmag=R/'bin/magpie-strict-responses'
 for e in ('HOME','XDG_CONFIG_HOME','XDG_CACHE_HOME','XDG_RUNTIME_DIR','XDG_STATE_HOME','XDG_DATA_HOME','CODEX_HOME','CODEX_SQLITE_HOME'):
  v=gh/e.lower();v.mkdir(mode=0o700);ge[e]=str(v)
 for s in up:
  cmd([str(strictmag),'provider','add',s.provider,f'responses=http://127.0.0.1:{s.server_port}/v1',f'key={s.key}','models=Astra'],gh,ge)
  cmd([str(strictmag),'model','spec',s.provider+'/Astra','--reasoning','low-high'],gh,ge)
 if fault_mode:
  cmd([str(strictmag),'provider','fallback','shuaiapi',A],gh,ge)
 p=start_proc([str(strictmag),'serve'],gh,ge,'magpie');procs.append(p)
 def gateway_query(path):
  key='magpie-local' if path.startswith('/harbor/strict/') else 'magpie-agent-harbor'
  with opener.open(urllib.request.Request(gw_url+path,headers={'Authorization':'Bearer '+key}),timeout=.7)as h:
   return json.load(h)
 def api():
  try:return gateway_query('/api/hello')
  except (OSError,ValueError):return None
 hello=wait(api,'loopback strict Responses Magpie',12)
 assert hello.get('no_account_discovery') is True and hello.get('harbor_strict_responses_v1') is True
 rows=[q for q in gateway_query('/v1/codex/models')['models'] if q['slug']in (A,B)]
 strict=gateway_query('/harbor/strict/v1/responses/models')['data']
 catalog_strict={q['id']:dict(token=q['harbor_responses_token'],binding=q['harbor_responses_binding'])for q in strict}
 assert set(catalog_strict)=={A,B},'exact reviewed catalog missing'
 assert {q['slug']for q in rows}=={A,B}
 pz=root/'profile-routes';pz.mkdir(mode=0o700)
 configs(rows,1)
 profile_copy=(ch/'config.toml').read_bytes();named_copy=(ch/'owned.config.toml').read_bytes()
 lead=Lane('lead',pz/'lead.json');peer=Lane('peer',pz/'peer.json')
 lead.start();peer.start()
 perform(lead,'A0','aihub');lead.prove_primary_for_fixture('A0')
 perform(peer,'P0','aihub',forbids=('A0',));peer.prove_primary_for_fixture('P0')
 assert lead.gate.saved['thread']!=peer.gate.saved['thread']
 # Stock TUI writes a harmless screen-reader-detection stamp at startup.
 # Freeze both shared baseline files only after both initial native turns.
 profile_copy=(ch/'config.toml').read_bytes()
 named_copy=(ch/'owned.config.toml').read_bytes()
 note('same-native-profile-two-distinct-threads',two_distinct=True,same_home=True,configured_mode='Responses SSE')
 prev='A0';p_prev='P0'
 for ix,target in enumerate((B,A,B),1):
  picked(lead,target)
  assert peer.gate.saved['route']==A
  mark='LEAD'+str(ix);pmark='PEER'+str(ix)
  perform(lead,mark,target.split('/')[0],needs=('A0',prev),forbids=('P0',p_prev) if p_prev!='P0' else ('P0',))
  perform(peer,pmark,'aihub',needs=('P0',p_prev),forbids=(mark,'A0'))
  prev,p_prev=mark,pmark
 if fault_mode:
  permanent_failure(lead,peer)
 else:
  old={name:v.gate.saved.copy()for name,v in (('lead',lead),('peer',peer))}
  old_plead=lead.app.pid;old_ppeer=peer.app.pid
  # If an upgraded native client appears, this prototype does not forward it.
  q=http.client.HTTPConnection('127.0.0.1',lead.data.server_port,timeout=3)
  q.request('GET','/v1/responses',headers={'Upgrade':'websocket','Connection':'Upgrade'})
  assert q.getresponse().status==426
  q.close()
  lead.stop();peer.stop()
  lead=Lane('coldlead',pz/'lead.json',cold=True);peer=Lane('coldpeer',pz/'peer.json',cold=True)
  lead.start();peer.start()
  assert lead.app.pid!=old_plead and peer.app.pid!=old_ppeer and lead.gate.saved==old['lead'] and peer.gate.saved==old['peer']
  perform(lead,'COLD_B','shuaiapi',needs=('A0','LEAD1','LEAD2','LEAD3'),forbids=('P0','PEER3'))
  perform(peer,'COLD_A','aihub',needs=('P0','PEER1','PEER2','PEER3'),forbids=('A0','LEAD3','COLD_B'))
  assert (ch/'config.toml').read_bytes()==profile_copy and (ch/'owned.config.toml').read_bytes()==named_copy
  note('cold-durable-restored',same_both_native_uuid=True,both_new_native_app_servers=True,shared_codex_settings_unchanged=True)
 state['complete']=True;save()
except Exception as e:
 state['error']=type(e).__name__+': '+re.sub(r'/tmp/\S+|/workspace/\S+','<fixture>',str(e)[:390]);save()
 import traceback
 state['failure_locations']=[(pathlib.Path(x.filename).name,x.lineno,x.name)for x in traceback.extract_tb(e.__traceback__)]
 print('FAILED',state['error'],state['failure_locations'],flush=True)
 if active_lane:
  try:(case/'private-screen.txt').write_text(screen())
  except Exception:pass
finally:
 for ll in lanes[:]:ll.stop()
 for x in procs:
  if x.poll()is None:
   x.terminate()
   try:x.wait(timeout=5)
   except subprocess.TimeoutExpired:x.kill();x.wait(timeout=5)
 for s in up:s.shutdown();s.server_close()
 save()
sys.exit(0 if state['complete']else 1)
