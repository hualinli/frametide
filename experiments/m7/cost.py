from pathlib import Path
import json,subprocess as sp,time,statistics,re
image=Path('.lab/internal/platform/probe/image.txt').read_text().strip()
cmd=['docker','run','--rm','-i','--pull=never','--network','none','--read-only','--cap-drop=ALL','--security-opt=no-new-privileges','--user','65534:65534','--cpus','1','--memory','768m','--tmpfs','/work:size=128m,mode=0700,uid=65534,gid=65534','--entrypoint','sh',image,'-ec']
script="""cd /work
cat >in.mp4
for i in 1 2 3 4 5 6 7 8 9 10 11; do
 ffmpeg -nostdin -loglevel info -benchmark -y -i in.mp4 -map 0 -c copy -movflags +faststart out.mp4
done
"""
out=sp.run(cmd+[script],input=Path('.lab/tail.mp4').read_bytes(),capture_output=True,check=True)
seconds=[float(x) for x in re.findall(r'rtime=([0-9.]+)s',out.stderr.decode())]
assert len(seconds)==11
print(json.dumps({'ffmpeg_seconds':seconds,'median_after_warmup_ms':statistics.median(seconds[1:])*1000}))
