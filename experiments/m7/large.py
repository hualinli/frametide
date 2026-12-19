from pathlib import Path
import json,subprocess as sp
image=Path('.lab/internal/platform/probe/image.txt').read_text().strip()
def bench(disk,mem):
 cmd=['docker','run','--rm','--pull=never','--network','none','--read-only','--cap-drop=ALL','--security-opt=no-new-privileges','--user','65534:65534','--cpus','1','--memory',mem,'--tmpfs',f'/work:size={disk},mode=0700,uid=65534,gid=65534','--entrypoint','sh',image,'-ec']
 script="""cd /work
 ffmpeg -loglevel error -f lavfi -i color=c=navy:size=1280x720:rate=30 -f lavfi -i sine=frequency=440:sample_rate=48000 -t 18 -c:v libx264 -preset ultrafast -threads 1 -pix_fmt yuv420p -g 60 -b:v 132M -maxrate 132M -minrate 132M -bufsize 24M -x264-params nal-hrd=cbr -c:a aac -b:a 96k in.mp4
 wc -c in.mp4
 ffprobe -v error -show_entries format=duration,bit_rate:stream=codec_name,avg_frame_rate -of csv in.mp4
 code=0
 ffmpeg -loglevel error -nostdin -y -i in.mp4 -map 0 -c copy -movflags +faststart out.mp4 || code=$?
 wc -c out.mp4
 if test "$code" = 0; then
  for i in in out; do
   ffmpeg -loglevel error -i $i.mp4 -map 0 -c copy -f streamhash -hash sha256 -
  done
 fi
 exit "$code"
 """
 res=sp.run(cmd+[script],capture_output=True,timeout=80)
 return dict(disk=disk,mem=mem,exit=res.returncode,stdout=res.stdout.decode(),stderr=res.stderr.decode()[-600:])
rows=[bench("512m","768m"),bench("1100m","1500m")]
print(json.dumps(rows,indent=2))
