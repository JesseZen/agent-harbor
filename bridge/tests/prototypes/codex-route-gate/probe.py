
"""Native Codex 0.175 . Model selection protocol witness, isolated only.
TUI and server are real. The relay is transparent and records projected metadata, not prompts."""
import contextlib,ctypes,gzip,hashlib,http.server,json,os,pathlib,re,secrets,select,shlex,signal,socket,socketserver,struct,subprocess,sys,tempfile,threading,time,urllib.request
from collections import Counter
R=pathlib.Path(sys.argv[1]);lab=sys.argv[2];uid=int(sys.argv[3]);assert os.getuid()==uid and 49861<=uid<=49869
case=R/'private'/lab; root=pathlib.Path(tempfile.mkdtemp(prefix='cv-',dir='/tmp'));(case/'root').write_text(str(root))
A,B='aihub/Astra','shuaiapi/Astra'
codex=R/'bin/codex-0.175.0'; magpie=R/'bin/magpie-bd44abb'
H=lambda v:hashlib.sha256(str(v).encode()).hexdigest()[:16]
lock=threading.RLock()
signals=[];wire=[];marks={};rpc=[];seenReq={};origin=None
state=dict(scope='official 0.175.0 test-only transparent private UDS observation; no payload stored',native_binary='fa832e9d70ff4dd36ae29ac1fa3bfa58f37d4a54e5c0ebfa7b05829bdadf28b0',
           magpie_commit='bd44abb409f56448a8a1d87906f43b8100a2aa95',signals=signals,wire=wire,rpc=rpc,complete=False)
start=time.monotonic_ns();t=lambda:round((time.monotonic_ns()-start)/1e6,3)
def save():
 with lock:
  tmp=case/'latest.tmp';tmp.write_text(json.dumps(state,indent=2)+'\n');tmp.replace(case/'evidence.json')
def note(name,**kw):
 with lock:
  signals.append(dict(event=name,at_ms=t(),**kw));save()
 print(name,flush=True)
def wait(fn,label,sec=16):
 finish=time.monotonic()+sec
 while time.monotonic()<finish:
  val=fn()
  if val:return val
  time.sleep(.12)
 raise RuntimeError('timeout: '+label)
def cmd(a,cwd,env,check=True,timeout=20):
 p=subprocess.run(a,cwd=cwd,env=env,check=False,text=True,capture_output=True,timeout=timeout)
 if check and p.returncode:raise RuntimeError('fixture command exit: '+str(p.returncode)+' '+pathlib.Path(a[0]).name+' '+str(a[1] if len(a)>1 else ''))
 return p
def unpack(blob,e):
 if e=='gzip':return gzip.decompress(blob)
 if e=='zstd':
  z=ctypes.CDLL('libzstd.so.1');z.ZSTD_decompressBound.argtypes=[ctypes.c_void_p,ctypes.c_size_t];z.ZSTD_decompressBound.restype=ctypes.c_ulonglong
  n=z.ZSTD_decompressBound(blob,len(blob));assert n<(16<<20)
  b=ctypes.create_string_buffer(n);z.ZSTD_decompress.argtypes=[ctypes.c_void_p,ctypes.c_size_t,ctypes.c_void_p,ctypes.c_size_t];z.ZSTD_decompress.restype=ctypes.c_size_t
  m=z.ZSTD_decompress(b,n,blob,len(blob));assert m<=n;return b.raw[:m]
 return blob
def response(j,answer):
 m=dict(id='msg_'+secrets.token_hex(8),type='message',status='completed',role='assistant',content=[{'type':'output_text','text':answer,'annotations':[]}])
 r=dict(id='resp_'+secrets.token_hex(7),object='response',status='completed',model=j.get('model','Astra'),output=[m],usage={'input_tokens':10,'output_tokens':5,'total_tokens':15})
 ev=[('response.created',dict(response=dict(r,status='in_progress',output=[]))),('response.output_item.added',dict(output_index=0,item=dict(m,status='in_progress',content=[]))),('response.content_part.added',dict(output_index=0,content_index=0,item_id=m['id'],part=dict(m['content'][0],text=''))),('response.output_text.delta',dict(output_index=0,content_index=0,item_id=m['id'],delta=answer)),('response.output_text.done',dict(output_index=0,content_index=0,item_id=m['id'],text=answer)),('response.content_part.done',dict(output_index=0,content_index=0,item_id=m['id'],part=m['content'][0])),('response.output_item.done',dict(output_index=0,item=m)),('response.completed',dict(response=r))]
 return ''.join(f'event: {e}\ndata: {json.dumps(dict(p,type=e))}\n\n'for e,p in ev).encode(),'text/event-stream'
class Reply(http.server.BaseHTTPRequestHandler):
 def log_message(self,*_):pass
 def do_GET(self):
  self.send_response(404);self.send_header('Content-Length','0');self.end_headers()
 def do_POST(self):
  n=self.headers.get('content-length')
  if n is not None:body=self.rfile.read(int(n))
  elif self.headers.get('transfer-encoding','').lower()=='chunked':
   qs=bytearray()
   while True:
    k=int(self.rfile.readline().split(b';')[0],16)
    if not k:self.rfile.readline();break
    qs.extend(self.rfile.read(k));self.rfile.read(2)
   body=bytes(qs)
  else:body=b''
  body=unpack(body,self.headers.get('Content-Encoding',''));j=json.loads(body)
  provider=self.server.provider
  with lock:
   history=[k for k,v in marks.items()if v['prompt'].encode()in body]
   answers=[k for k,v in marks.items()if any(x.encode()in body for x in v['answer'].values())]
   seq=history[-1] if history else None
   row=dict(seq=len(wire)+1,at_ms=t(),provider=provider,path='/responses' if self.path.rstrip('/').endswith('/responses') else 'other',
            expected_credential=self.headers.get('Authorization')=='Bearer '+self.server.key,markers=history,prior_replies=answers,
            model=j.get('model')if j.get('model')in (A,B,'Astra')else 'other')
   wire.append(row);save()
   answer=marks[seq]['answer'][provider]if seq else 'SYNBACKGROUND'
  ans,ct=response(j,answer)
  self.send_response(200);self.send_header('Content-Type',ct);self.send_header('Content-Length',str(len(ans)));self.end_headers()
  self.wfile.write(ans)
def feed_proj(side,txt,conn,attributed):
 try:d=json.loads(txt)
 except (ValueError,UnicodeError):return
 if not isinstance(d,dict):return
 with lock:
  rid=d.get('id');typ=d.get('method')
  if typ and not re.fullmatch(r'[A-Za-z0-9_/-]{1,128}',str(typ)):typ='other'
  if side=='tui' and typ and rid is not None:seenReq[(conn,str(rid))]=typ
  if not typ and rid is not None:typ=seenReq.get((conn,str(rid)))
  if not typ:return
  part=d.get('params') or d.get('result') or {}
  models={};threads={};edits=[]
  def walk(x,loc='',depth=0):
   if depth>7:return
   if isinstance(x,dict):
    if x.get('keyPath') in ('model','model_reasoning_effort','service_tier'):
     kv=x.get('value');edits.append([x['keyPath'],kv if kv in (A,B,'low','medium','high','xhigh',None) else 'other'])
    for k,v in x.items():
     path=loc+'.'+k if loc else k
     if k in ('model','modelId','modelProvider')and isinstance(v,str)and v in (A,B,'owned_fixture'):models[path]=v
     if (k in ('threadId','thread_id')or path=='thread.id') and isinstance(v,str)and re.fullmatch(r'[a-f0-9-]{36}',v):threads[path]=H(v)
     if k not in ('input','items','output','models','transcript','history','message','delta')and isinstance(v,(list,dict)):walk(v,path,depth+1)
   elif isinstance(x,list):
    for i,v in enumerate(x[:12]):
     if isinstance(v,(list,dict)):walk(v,loc+'[]',depth+1)
  walk(part)
  rpc.append(dict(seq=len(rpc)+1,at_ms=t(),socket=conn,actual_native_peer=attributed,
   dir=side,kind='request'if 'method'in d and rid is not None else 'notification'if 'method'in d else 'response',
   id=rid if isinstance(rid,int) else H(rid) if isinstance(rid,str)else None,
   method=typ,success='result'in d,has_error='error'in d,
   top_fields=sorted(part) if isinstance(part,dict)else[],models=models,thread_hashes=threads,profile_edits=edits))
  save()
class ParseFrames:
 def __init__(self,side,conn,native):
  self.side,self.conn,self.native=side,conn,native
  self.h=False;self.b=bytearray();self.cont=None
 def more(self,x):
  self.b.extend(x)
  if not self.h:
   i=self.b.find(b'\r\n\r\n')
   if i<0:
    assert len(self.b)<65536
    return
   head=self.b[:i];del self.b[:i+4];self.h=True
   note('rpc-websocket-upgrade',side=self.side,expected=bool(head.startswith(b'GET /rpc '))if self.side=='tui' else bool(re.match(rb'HTTP/1\.[01] 101 ',head)),connection=self.conn)
  while len(self.b)>1:
   a,b=self.b[0],self.b[1]; masked=b&128;n=b&127;i=2
   if n==126:
    if len(self.b)<4:return
    n=int.from_bytes(self.b[2:4],'big');i=4
   elif n==127:
    if len(self.b)<10:return
    n=int.from_bytes(self.b[2:10],'big');i=10
   assert n<=(12<<20)
   off=i+(4 if masked else 0)
   if len(self.b)<off+n:return
   raw=bytes(self.b[off:off+n]);op=a&15;last=bool(a&128);key=self.b[i:off];del self.b[:off+n]
   if masked:raw=bytes(v^key[j%4]for j,v in enumerate(raw))
   if op==1:
    if last:feed_proj(self.side,raw,self.conn,self.native)
    else:self.cont=bytearray(raw)
   elif op==0 and self.cont is not None:
    self.cont.extend(raw)
    if last:feed_proj(self.side,self.cont,self.conn,self.native);self.cont=None
class Relay(socketserver.UnixStreamServer):
 allow_reuse_address=True
class ThRelay(socketserver.ThreadingMixIn,Relay):
 daemon_threads=True
class Handler(socketserver.BaseRequestHandler):
 def handle(self):
  p,u,g=struct.unpack('3i',self.request.getsockopt(socket.SOL_SOCKET,socket.SO_PEERCRED,12))
  native=(u==uid and pathlib.Path('/proc',str(p),'exe').resolve()==codex.resolve())
  c=H(str(time.monotonic_ns())+str(p));note('rpc-peer',id=c,actual_native_peer=native,same_fixture_uid=u==uid)
  if not native:return
  with socket.socket(socket.AF_UNIX,socket.SOCK_STREAM)as server:
   server.connect(str(root/'server.sock'))
   X=ParseFrames('tui',c,native);Y=ParseFrames('server',c,native)
   try:
    while True:
     rs,_,_=select.select([self.request,server],[],[],20)
     for sock in rs:
      raw=sock.recv(16384)
      if not raw:return
      other,p=(server,X)if sock is self.request else(self.request,Y)
      p.more(raw);other.sendall(raw)
   except (OSError,ValueError,AssertionError) as e:
    note('rpc-probe-error',category=type(e).__name__)

home=root/'home';proj=root/'project';ch=root/'codex';gh=root/'magpie'
for p in (home,proj,ch,gh,root/'child-tmp',root/'xdg-cache',root/'xdg-config',root/'xdg-state',root/'xdg-runtime',root/'codex-sqlite'):p.mkdir(mode=0o700)
env=dict(PATH='/usr/local/bin:/usr/bin:/bin',HOME=str(home),TMPDIR=str(root/'child-tmp'),CODEX_HOME=str(ch),CODEX_SQLITE_HOME=str(root/'codex-sqlite'),XDG_CONFIG_HOME=str(root/'xdg-config'),XDG_STATE_HOME=str(root/'xdg-state'),XDG_RUNTIME_DIR=str(root/'xdg-runtime'),XDG_CACHE_HOME=str(root/'xdg-cache'),LANG='C.UTF-8',TERM='xterm-256color',DO_NOT_TRACK='1',
          HTTP_PROXY='http://127.0.0.1:1',HTTPS_PROXY='http://127.0.0.1:1',ALL_PROXY='http://127.0.0.1:1',NO_PROXY='127.0.0.1,localhost',
          GIT_CONFIG_NOSYSTEM='1',GIT_CONFIG_GLOBAL='/dev/null',GIT_ALLOW_PROTOCOL='file',GIT_TERMINAL_PROMPT='0',TOKIO_WORKER_THREADS='2',
          HARBOR_SYNTH_WIRE='usermock_'+secrets.token_hex(12))
opener=urllib.request.build_opener(urllib.request.ProxyHandler({}))
def tm(*aa,check=True):
 return cmd(['/usr/bin/tmux','-f','/dev/null','-S',str(root/'tmux.sock'),*aa],proj,env,check=check).stdout
def key(*aa):
 tm('send-keys','-t','x:0.0',*aa);time.sleep(.16)
def screen():return tm('capture-pane','-p','-t','x:0.0')
def ready():
 def okay():
  s=screen()
  if 'trust'in s.lower() and 'Yes, continue' in s:key('Enter');return None
  if 'Sign in with ChatGPT' in s and not '› 'in s:raise RuntimeError('refused ambient sign-in')
  return s if any(('›'in l or '❯'in l) for l in s.splitlines())else None
 return wait(okay,'real Codex composer',17)
def choose(target):
 ready();before=len(rpc);note('native-model-command-open',target=target)
 key('-l','/model');key('Enter')
 wait(lambda:'Select Model'in screen() or 'Select model'in screen(),'native model menu',10)
 provider=target.split('/')[0]
 def find(pred):
  ss=screen()
  lines=[l for l in ss.splitlines()if re.match(r'\s*[›❯>]?\s*\d+\.',l)]
  a=next((i for i,l in enumerate(lines)if l.lstrip().startswith(('›','❯','>'))),None)
  b=next((i for i,l in enumerate(lines)if pred(l)),None)
  if a is None or b is None:return False
  if a==b:return True
  key('Down'if b>a else 'Up');return False
 wait(lambda:find(lambda l: bool(re.search(r'Astra\s*[·|]\s*'+provider,l,re.I) or target in l)),'actual qualified row '+target,8)
 mark=t();key('Enter')
 def typed():
  recent=rpc[before:]
  pending=[x for x in recent if x['dir']=='tui' and x['method']=='thread/settings/update' and x['models'].get('model')==target and 'threadId'in x['thread_hashes']]
  return [x for x in pending if any(y['dir']=='server' and y['socket']==x['socket'] and y['id']==x['id'] and y['kind']=='response' and y['success'] for y in recent)]
 def fresh():
  found=typed()
  if found:return found
  frame=screen()
  if re.search(r'Select (?:Reasoning|reasoning)|effort.*available',frame,re.I) or (re.search(r'^\s*[›❯>]\s*\d+\.\s*(?:Low|Medium|High)',frame,re.M) and 'Medium'in frame):
   if find(lambda l: bool(re.search(r'\bMedium\b',l,re.I))):key('Enter')
  return None
 matched=wait(fresh,'fresh native typed acknowledgement before user text '+target,14)
 note('native-model-ui-selected',target=target,selection_key_ms=mark,before_rpc=before,matched_rpc_sequences=[q['seq']for q in matched])
 time.sleep(1.1)
 chosen=[q for q in rpc[before:] if q['dir']=='tui'and q['kind']=='request' and target in q['models'].values() and q['method']!='turn/start']
 note('no-prompt-control-window',target=target,candidates=[q['seq']for q in chosen],methods=[q['method']for q in chosen],
      egress_count_since_picker=sum(w['at_ms']>=mark for w in wire),matched_models_exact=[q['seq']for q in matched],profile_model_fields=[str(__import__('tomllib').loads(x.read_text()).get('model','unset')) for x in (ch/'config.toml',ch/'owned.config.toml') if x.is_file()])
 return chosen
def turn(phase,provider):
 ready()
 d=dict(prompt='PROMPT'+secrets.token_hex(12).upper(),answer={k:'REPLY'+secrets.token_hex(8).upper()for k in ('aihub','shuaiapi')})
 marks[phase]=d
 note('actual-prompt',phase=phase,canary_h=H(d['prompt']))
 key('-l',d['prompt']);key('Enter')
 found=wait(lambda:next((k for k,v in d['answer'].items()if v in screen()),None),'native response unique '+phase,22)
 assert found==provider,'wrong physical synthetic response'
 rr=[x for x in wire if phase in x['markers']and x['provider']==provider]
 assert rr
 note('actual-response',phase=phase,physical=found,records=[r['seq']for r in rr],includes_prior=bool(rr[-1]['prior_replies']))
def configs(rows,data_port):
 def lit(s):return json.dumps(str(s))
 cat=ch/'models.json';cat.write_text(json.dumps({'models':rows}))
 config=f'''model = "{A}"
model_provider = "owned_fixture"
model_catalog_json = {lit(cat)}
check_for_update_on_startup = false
approval_policy = "never"
sandbox_mode = "read-only"
[model_providers.owned_fixture]
name = "Harbor synthetic verified loopback"
base_url = "http://127.0.0.1:{data_port}/v1"
env_key = "HARBOR_SYNTH_WIRE"
wire_api = "responses"
supports_websockets = false
[projects.{lit(proj)}]
trust_level = "trusted"
'''
 (ch/'config.toml').write_text(config)
 (ch/'owned.config.toml').write_text(f'model = "{A}"\n')
def start_proc(args,cwd,extra,name):
 return subprocess.Popen(args,cwd=cwd,env=extra,stdin=subprocess.DEVNULL,stdout=(case/(name+'.stdout')).open('wb'),stderr=(case/(name+'.stderr')).open('wb'))
up=[];procs=[];relay=None
try:
 cmd(['/usr/bin/git','init','-q','-b','synthetic'],proj,env)
 for name in ('aihub','shuaiapi'):
  s=http.server.ThreadingHTTPServer(('127.0.0.1',0),Reply);s.provider=name;s.key='SYNTH_'+secrets.token_hex(12)
  threading.Thread(target=s.serve_forever,daemon=True).start();up.append(s)
 with socket.socket()as temp:
  temp.bind(('127.0.0.1',0));gp=temp.getsockname()[1]
 ge=dict(env,MAGPIE_ADDR=f'127.0.0.1:{gp}',MAGPIE_NO_ACCOUNTS='1',MAGPIE_ANTIGRAVITY_ISOLATION='1',MAGPIE_CODEX_CALLER_ONLY='1')
 for e in ('HOME','XDG_CONFIG_HOME','XDG_CACHE_HOME','XDG_RUNTIME_DIR','XDG_STATE_HOME','XDG_DATA_HOME','CODEX_HOME','CODEX_SQLITE_HOME'):
  v=gh/e.lower();v.mkdir(mode=0o700);ge[e]=str(v)
 for s in up:
  cmd([str(magpie),'provider','add',s.provider,f'responses=http://127.0.0.1:{s.server_port}/v1',f'key={s.key}','models=Astra'],gh,ge)
  cmd([str(magpie),'model','spec',s.provider+'/Astra','--reasoning','low-high'],gh,ge)
 p=start_proc([str(magpie),'serve'],gh,ge,'magpie');procs.append(p)
 def gw(path):
  with opener.open(urllib.request.Request(f'http://127.0.0.1:{gp}'+path,headers={'Authorization':'Bearer magpie-agent-harbor'}),timeout=.6)as h:
   return json.load(h)
 def api():
  try:return gw('/api/hello')
  except (OSError,ValueError):return None
 he=wait(api,'local bundled Magpie',12);assert he.get('no_account_discovery') is True
 catalog=gw('/v1/codex/models')['models'];rows=[q for q in catalog if q['slug']in (A,B)]
 assert {q['slug']for q in rows}=={A,B},'missing qualified same-name model options'
 configs(rows,gp)
 note('official_versions',codex=cmd([str(codex),'--version'],proj,env).stdout.strip(),native_model_ids=sorted(q['slug']for q in rows),magpie_account_discovery_disabled=True)
 p=start_proc([str(codex),'app-server','--listen','unix://'+str(root/'server.sock')],proj,env,'native-server');procs.append(p)
 wait(lambda:(root/'server.sock').is_socket(),'native app-server UDS',14)
 relay=ThRelay(str(root/'relay.sock'),Handler);threading.Thread(target=relay.serve_forever,daemon=True).start()
 argv=[str(codex),'--remote','unix://'+str(root/'relay.sock'),'--profile','owned','-C',str(proj)]
 tm('new-session','-d','-s','x','-x','151','-y','47','-c',str(proj),'exec '+shlex.join(argv))
 ready()
 turn('A0','aihub')
 e1=choose(B)
 turn('B1','shuaiapi')
 e2=choose(A)
 turn('A2','aihub')
 e3=choose(B)
 turn('B3','shuaiapi')
 s0=[r for r in rpc if r['method'] in ('thread/start','thread/resume') and r['kind']=='response' and r['success']]
 real=[r for r in rpc if r['method']=='turn/start'and r['dir']=='tui'and r['kind']=='request']
 # A negative or unsupported switch signal is an empirical result, not assumed away.
 state['model_control_summary']=dict(selection_request_counts=[len(i)for i in (e1,e2,e3)],selection_methods=[[q['method']for q in i]for i in (e1,e2,e3)],
   genuine_thread_response_hashes=[r['thread_hashes']for r in s0],turn_thread_hashes=[r['thread_hashes']for r in real])
 state['complete']=True;save()
except Exception as e:
 state['error']=type(e).__name__+': '+re.sub(r'/tmp/\S+|/workspace/\S+','<fixture>',str(e)[:260]);save()
 print('FAILED',state['error'],flush=True)
 try:(case/'private-screen.txt').write_text(screen())
 except Exception:pass
finally:
 tm('kill-server',check=False)
 if relay:relay.shutdown();relay.server_close()
 for x in procs:
  if x.poll()is None:
   x.terminate()
   try:x.wait(timeout=5)
   except subprocess.TimeoutExpired:x.kill();x.wait(timeout=5)
 for s in up:s.shutdown();s.server_close()
 save()
sys.exit(0 if state['complete']else 1)
