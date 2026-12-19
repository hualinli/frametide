from pathlib import Path
import subprocess as sp,sys,secrets,json,socket,os,shutil
root=Path(__file__).resolve().parent
src=root/'.lab'
repo=Path(os.environ['FT_REPO']).resolve()
settings=root/'.config'
def port():
 with socket.socket() as s:
  s.bind(('127.0.0.1',0))
  return str(s.getsockname()[1])
if not settings.exists():
 settings.write_text(json.dumps([secrets.token_hex(16)]+[port() for i in range(5)]))
 settings.chmod(0o600)
pw,pg,red,cache,obj,api=json.loads(settings.read_text())
env=dict(os.environ,FT_DEV_PASSWORD=pw,FT_POSTGRES_DSN=f'postgres://frametide:{pw}@127.0.0.1:{pg}/frametide?sslmode=disable',FT_REDIS_URL=f'redis://default:{pw}@127.0.0.1:{red}/0',FT_REDIS_CACHE_URL=f'redis://default:{pw}@127.0.0.1:{cache}/0',FT_S3_ENDPOINT='http://127.0.0.1:'+obj,FT_WEB_ORIGIN='http://127.0.0.1:'+api,ADDR='127.0.0.1:'+api,GOWORK='off')
def run(*args,cwd=root,data=None):
 sp.run(args,cwd=cwd,env=env,check=True,input=data)
def compose(*args,data=None):
 run('docker','compose','-p','ft7lab'+pw[:8],'-f',str(src/'test.yaml'),*args,data=data)
mode=sys.argv[1]
if mode=='up':
 src.mkdir(exist_ok=True)
 run('tar','xf','-',cwd=src,data=sp.check_output(['git','archive','2302878','go.mod','go.sum','internal','db','compose.yaml'],cwd=repo))
 y=(src/'compose.yaml').read_text().replace('15432:5432',pg+':5432').replace('16379:6379',red+':6379').replace('16380:6379',cache+':6379').replace('9000:9000',obj+':9000')
 (src/'test.yaml').write_text(y)
 compose('up','-d','--wait','postgres','redis','redis-cache','rustfs')
 for f in [*sorted((src/'db/migrations').glob('*.up.sql')),root/'seed.sql']:
  compose('exec','-T','postgres','psql','-v','ON_ERROR_STOP=1','-U','frametide',data=f.read_bytes())
elif mode=='down':compose('down','-v')
elif mode=='build':
 (src/'lab').mkdir(exist_ok=True)
 for f in root.glob('*.go'):shutil.copy(f,src/'lab'/f.name)
 run('go','vet','./lab',cwd=src)
 run('go','build','-o','bench','./lab',cwd=src)
elif mode=='ui':
 import time,urllib.request
 with (root/'media-server.log').open('w') as log:
  p=sp.Popen([str(src/'bench'),'server'],env=env,cwd=root,stdout=log,stderr=log)
  try:
   for _ in range(100):
    if p.poll()!=None:raise RuntimeError('see media-server.log')
    try: urllib.request.urlopen(env['FT_WEB_ORIGIN']+'/urls',timeout=1).close();break
    except OSError:time.sleep(.2)
   run('node','browser.cjs',*sys.argv[2:])
  finally:p.terminate();p.wait(10)
elif mode=='browser':run('node','browser.cjs',*sys.argv[2:])
else:run(str(src/'bench'),mode)
