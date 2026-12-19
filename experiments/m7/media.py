from pathlib import Path
import subprocess as sp, time,json,tarfile,io,struct,statistics
image=Path('.lab/internal/platform/probe/image.txt').read_text().strip()
cmd=['docker','run','--rm','--pull=never','--network','none','--read-only','--cap-drop=ALL','--security-opt=no-new-privileges','--user','65534:65534','--cpus','2','--memory','1g','--tmpfs','/work:size=300m,mode=0700,uid=65534,gid=65534','--entrypoint','sh',image,'-ec']
script="""cd /work
ffmpeg -loglevel error -f lavfi -i testsrc2=size=1280x720:rate=30 -f lavfi -i sine=frequency=440:sample_rate=48000 -t 18 -c:v libx264 -preset veryfast -threads 2 -pix_fmt yuv420p -g 60 -b:v 2400k -maxrate 2600k -bufsize 3M -c:a aac -b:a 96k tail.mp4
for i in 1 2 3 4 5 6; do
 ffmpeg -y -loglevel error -benchmark -i tail.mp4 -map 0 -c copy -movflags +faststart fast.mp4
done
for i in tail fast; do
 ffprobe -v error -show_entries stream=index,codec_name,width,height,duration,time_base,start_time,nb_frames,channels,sample_rate:format=duration,size,bit_rate -of json $i.mp4 > $i.json
 ffmpeg -v error -i $i.mp4 -map 0 -c copy -f streamhash -hash sha256 $i.hash
 ffprobe -v error -show_entries packet=stream_index,pts,dts,duration,size,flags -of csv $i.mp4 | sort | sha256sum > $i.timing
done
tar -cf - *.mp4 *.json *.hash *.timing
"""
t=time.perf_counter()
raw=sp.check_output(cmd+[script])
print('generation+validation seconds',time.perf_counter()-t)
def boxes(data):
 pos=0;out=[]
 while pos<len(data):
  n,tag=struct.unpack('>I4s',data[pos:pos+8]);assert n>=8
  out.append([tag.decode(),pos,n]);pos+=n
 assert pos==len(data)
 return out
result={}
with tarfile.open(fileobj=io.BytesIO(raw)) as f:
 for name in ('tail','fast'):
  data=f.extractfile(name+'.mp4').read()
  Path('.lab/'+name+'.mp4').write_bytes(data)
  result[name]=dict(probe=json.load(f.extractfile(name+'.json')),boxes=boxes(data),hash=f.extractfile(name+'.hash').read().decode(),timing=f.extractfile(name+'.timing').read().decode())
print(json.dumps(result,indent=2))
Path('media.json').write_text(json.dumps(result,indent=2))
assert result['tail']['hash']==result['fast']['hash']
assert result['tail']['timing']==result['fast']['timing']
assert result['tail']['probe']['streams']==result['fast']['probe']['streams']
