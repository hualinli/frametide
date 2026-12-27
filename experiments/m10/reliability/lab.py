"""Launch only disposable containers. All state is local to a random Compose project."""
from pathlib import Path
import json,os,subprocess as sp,socket,secrets,sys,time
here=Path(__file__).resolve().parent
os.chdir(here)
def run(*argv):
    return sp.check_output(argv,env=env,text=True).strip()
def port():
    with socket.socket() as s:
        s.bind(('127.0.0.1',0))
        return str(s.getsockname()[1])
env={k:v for k,v in os.environ.items() if not k.startswith(('FT_','COMPOSE_','PG'))}
state=Path(os.environ['LAB_DIR'])
if sys.argv[1]=='up':
    state.mkdir(mode=0o700)
    (state/'data').write_text(json.dumps([secrets.token_hex(16),port(),port(),port()]))
pw,pg,rd,kafka=json.loads((state/'data').read_text())
env.update(FT_DEV_PASSWORD=pw,LAB_PG=pg,LAB_RD=rd,LAB_KAFKA=kafka,GOWORK='off')
cmd=['docker','compose','-p','ftlab'+pw[:10],'-f',str(state/'lab.yaml'),'--profile','kafka']
if sys.argv[1]=='up':
    s=(here.parents[2]/'compose.yaml').read_text()
    for old,new in [('15432:5432',pg+':5432'),('16379:6379',rd+':6379'),('127.0.0.1:9092','127.0.0.1:'+kafka)]:
        s=s.replace(old,new)
    (state/'lab.yaml').write_text(s)
    run(*cmd,'up','-d','--wait','--wait-timeout','120','postgres','redis','kafka')
    for topic in ['video','cleanup','inbox','dead','replay','frametide.video.public','frametide.comment.deleted','frametide.watch.v1']:
        run(*cmd,'exec','-T','kafka','/opt/kafka/bin/kafka-topics.sh','--bootstrap-server','kafka:29092','--topic',topic,'--create','--partitions','3','--replication-factor','1')
    print('ready')
elif sys.argv[1]=='down':
    run(*cmd,'down','--volumes')
else:
    env['LAB_CONTAINER']=run(*cmd,'ps','-q','postgres')
    if sys.argv[1]=="outage":
        for name in ["ready","down","resume"]:
            (state/name).unlink(missing_ok=True)
        proc=sp.Popen(["go","run","-mod=readonly",".","outage"],env=env)
        def wait_for(name):
            for _ in range(450):
                if (state/name).exists():return
                if proc.poll()!=None:break
                time.sleep(.1)
            raise RuntimeError(name)
        wait_for('ready')
        try:
            run(*cmd,'stop','-t','5','postgres')
            (state/'down').touch()
            wait_for('resume')
        finally:
            run(*cmd,'start','postgres')
        sys.exit(proc.wait(timeout=60))
    sp.run(['go','run' ,'-mod=readonly','.',*sys.argv[1:]],env=env,check=True)
