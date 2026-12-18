from statistics import median
import csv,sys
with open(sys.argv[1] if len(sys.argv)>1 else 'counter.csv') as f: rows=list(csv.DictReader(f))
print('| 流量 | 分片 | TPS | P95 ms | P99 ms | 锁等待占比 | 峰值等待连接 | WAL B/次 | 读 µs |')
print('|---|---:|---:|---:|---:|---:|---:|---:|---:|')
for hot in ['false','true']:
 for s in sorted(set(int(r['shards']) for r in rows)):
  group=[r for r in rows if r['hot']==hot and int(r['shards'])==s]
  assert len(group)==3
  k=['tps','p95_ms','p99_ms','lock_sample_pct','peak_waiters','wal_B_per_tx','read_median_us']
  val=[median(float(r[i]) for r in group) for i in k]
  print('| %s | %s | %.0f | %.2f | %.2f | %.2f%% | %.0f | %.0f | %.1f |'%('热点' if hot=='true' else '均匀',s,*val))
