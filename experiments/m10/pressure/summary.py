import csv,statistics as st,sys
from collections import defaultdict
from pathlib import Path
root=Path(__file__).resolve().parent
def read(f):
 with (root/f).open() as file:return list(csv.DictReader(file))
g=defaultdict(list)
for row in read("sim.csv"):
 g[row['scenario'],row['kind'],int(row['period_ms'])].append(row)
print("scenario kind period accepted/s peak age_ms switches flips TV drain recovery first10s recovered")
for (scene,k,p),group in g.items():
 if p!=500 and "all" not in sys.argv: continue
 def med(key):
  return st.median(float(row[key]) for row in group)
 def recovery(key):
  valid=[int(row[key])/1000 for row in group if int(row[key])>=0]
  return round(st.median(valid),2) if valid else "-"
 print(scene,k,p,round(med("accepted")/30),*(med(x) for x in ["peak","age_ms","switches","reversals","tv"]),recovery("drain_ms"),recovery("recovery_ms"),round(med("first10s")),sum(int(x['recovery_ms'])>=0 for x in group))
print("duration sweep: kind median recovery P95 recovery first 10s accepted TV")
for k in ('C','D','fast'):
 rows=[r for r in read('sweep.csv') if r['kind']==k]
 assert len(rows)==360
 rec=sorted(int(r['recovery_ms'])/1000 for r in rows)
 print(k,st.median(rec),rec[341],st.median(int(r['first10s']) for r in rows),st.median(float(r['tv']) for r in rows),"not recovered",rec.count(-.001))
print("Redis EVALSHA us")
for k in ('baseline','normal','active','reject'):
 print(k,st.median(float(r['redis_us']) for r in read('cost.csv') if r['mode']==k))
print("Redis round,kind,peak,age,TV,first10s,recovery,elapsed")
for k in ('C','D','fast'):
 for i in ('1','2'):
  rows=[r for r in read('fast.csv' if k=='fast' else 'wall.csv') if r['round']==i and r['kind']==k]
  if len(rows)!=110:continue
  backlog=0
  for r in rows:
   backlog+=int(r['accepted'])-int(r['done'])
   assert backlog==int(r['q'])
  acc=[int(r['accepted']) for r in rows[10:60]]
  tv=sum(abs(x-y) for x,y in zip(acc,acc[1:]))/sum(acc)
  recovered=next((j/2 for j in range(41) if all(int(r['age_ms'])<=100 and int(r['accepted'])>=1900 for r in rows[60+j:70+j])),None)
  print(i,k,max(int(r['q']) for r in rows),max(int(r['age_ms']) for r in rows),round(tv,3),sum(int(r['accepted']) for r in rows[60:80]),recovered,rows[-1]['elapsed'])
