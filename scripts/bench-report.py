"""Report successful end-to-end latency and separate shed/missed load."""
import csv, sys
from pathlib import Path
from collections import Counter
def metrics(path):
    m=Counter()
    for line in path.read_text().splitlines():
        if line.startswith('#') or not line:continue
        label,value=line.split()[:2]
        m[label.split('{')[0]]+=float(value)
    return m
def summarize(root):
    w=csv.writer(sys.stdout,lineterminator='\n')
    w.writerow('stage ops_s ok rejected failed dropped wait99_ms service99_ms p50_ms p95_ms p99_ms sql_per_op redis_per_op pg_waits api_cpu_s peak_heap_mib state_pct oldest_s'.split())
    for path in sorted(root.glob('*.csv')):
        if not path.with_suffix('.after').exists():continue
        rows=list(csv.DictReader(path.open()))
        row=next(r for r in rows if r['route']=='total')
        a,b=(metrics(path.with_suffix(ext)) for ext in ('.before','.after'))
        diff=b-a
        peaks=Counter()
        for line in path.with_suffix('.samples').read_text().splitlines():
            for pair in line.split():
                k,v=pair.split('=')
                peaks[k]=max(peaks[k],float(v))
        n=sum(int(row[k]) for k in ['ok','rejected','failed'])
        vals=[diff['frametide_postgres_query_duration_seconds_count']/max(1,n),diff['frametide_redis_command_duration_seconds_count']/max(1,n),
              diff['go_sql_wait_count_total'],diff['process_cpu_seconds_total'],peaks['go_memstats_heap_alloc_bytes']/2**20,
              peaks['frametide_state_memory_ratio']*100,max(peaks['frametide_like_oldest_seconds'],peaks['frametide_comment_like_oldest_seconds'])]
        w.writerow([path.stem,round(int(row['ok'])/int(row['seconds']),2),*list(row.values())[2:],*(round(x,3) for x in vals)])
if __name__=='__main__':summarize(Path(sys.argv[1]))
