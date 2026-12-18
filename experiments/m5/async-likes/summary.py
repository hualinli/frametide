import csv,statistics
with open('results.csv') as f: rows=list(csv.DictReader(f))
print('| 流量 | 路径 | 变更/秒 | P50 ms | P99 ms | 相对 sync |')
print('| --- | --- | ---: | ---: | ---: | ---: |')
for hot in ['false','true']:
 for mode in ['sync','nocount','stream','overlay']:
  rs=[r for r in rows if r['hot']==hot and r['mode']==mode]
  assert len(rs)==4
  q,p50,p99=[statistics.median(float(r[k]) for r in rs) for k in ['qps','p50_ms','p99_ms']]
  if mode=='sync':base=q
  print('| %s | %s | %.0f | %.3f | %.3f | %+.1f%% |'%('热点' if hot=='true' else '均匀',mode,q,p50,p99,100*(q/base-1)))
