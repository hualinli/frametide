import os, socket, subprocess as sp, secrets, sys, json
from pathlib import Path
folder=Path(__file__).parent.resolve()
settings=folder/'.local'
def addr():
 with socket.socket() as s:
  s.bind(('127.0.0.1',0))
  return str(s.getsockname()[1])
if not settings.exists():
 settings.write_text(json.dumps([secrets.token_hex(18),addr(),addr(),addr()]))
 settings.chmod(0o600)
pw,pg,red,kafka=json.loads(settings.read_text())
env=dict(os.environ,FT_DEV_PASSWORD=pw,PGPORT=pg,REDPORT=red,BROKER='127.0.0.1:'+kafka,PGPASSWORD=pw)
def run(*args): sp.run(args,check=True,env=env,cwd=folder)
def compose(*args):run('docker','compose','-p','ft6test'+pw[:8],'-f','compose.yaml','--profile','kafka',*args)
if sys.argv[1]=='up':
 compose('up','-d','--wait','--wait-timeout','120')
 compose('exec','-T','kafka','/opt/kafka/bin/kafka-topics.sh','--bootstrap-server','kafka:29092','--create','--if-not-exists','--topic','outbox.feed','--partitions','1','--replication-factor','1')
elif sys.argv[1]=='down':compose('down','--volumes')
else:run('go','run','.',*sys.argv[1:])
