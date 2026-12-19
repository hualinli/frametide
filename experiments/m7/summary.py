import json,statistics as st
from pathlib import Path
rows=list(map(json.loads,open('frames.jsonl')))
for p in ['local','good','mobile','slow']:
 for fast in [0,1]:
  group=[r for r in rows if r['profile']==p and r['fast']==fast]
  print(p,fast,len(group),*[round(st.median(r[k] for r in group),1) for k in ['ms','requests','bytes']])
if Path('switch.jsonl').exists():
 pools=list(map(json.loads,open('switch.jsonl')))
 for p in ['mobile','slow']:
  for m in ['single','pair','three','adaptive']:
   g=[r for r in pools if r['mode']==m and r['profile']==p]
   if not g:continue
   times=[a for r in g for a in r['out'][1:] if a['id'] not in (5,6,7)]
   print(p,m,len(g),len(times),round(st.median(a['ms'] for a in times),1),sum(a['hit'] for a in times),*[round(st.mean(r[k] for r in g)/1e6,2) for k in ['bytes','waste']],sum(r['stalls'] for r in g))
for profile in ('mobile','slow'):
 for name in ('switch','revised'):
  pool=list(map(json.loads,open(name+'.jsonl')))
  for mode in sorted(set(x['mode'] for x in pool if x['profile']==profile)):
   data=[x for x in pool if x['profile']==profile and x['mode']==mode]
   frames=[f for r in data for f in r['out'][1:]]
   assert len(frames)==16 and all(r['remaining']==0 and r['high']<=3 and sum(r['perId'].values())==r['bytes'] for r in data)
   ms=[f['ms'] for f in frames]
   print(profile,mode,'ms %.1f max %.1f hits %d/16 mean MB %.2f unused MB %.2f' %(st.median(ms),max(ms),sum(f['hit'] for f in frames),st.mean(r['bytes'] for r in data)/1e6,st.mean(r['waste'] for r in data)/1e6))
