from pathlib import Path
import csv, statistics as s
from collections import defaultdict
root=Path(__file__).parent
def show(path,keys,metrics,func=s.median):
    groups=defaultdict(list)
    with (root/(path+'.csv')).open() as f:
        for row in csv.DictReader(f):
            groups[tuple(row[k] for k in keys.split())].append(row)
    print(path,keys,metrics)
    for k,rows in groups.items():
        print(*k,*(round(func(float(r[m]) for r in rows),3) for m in metrics.split()))
show('local','keys mode','ops_sec retained_bytes allocated_bytes gcs')
show('redis','keys mode','accepted ops_sec p95_ms redis_us bytes_per_key')
show('hybrid','scene mode','requests reference accepted redis_calls granted excess miss extra',s.mean)
show('overload','resource mode class','offered ok ok100ms rejected errors p95_ms p99_ms peak_inflight peak_go peak_resource max_queue_age_ms pg_waits last_bad_after_ms queue_recover_ms',s.mean)
for path in ['extra','pace']:
    show(path,'resource mode class','offered ok ok100ms rejected errors p95_ms p99_ms peak_inflight peak_go peak_resource max_queue_age_ms pg_waits last_bad_after_ms queue_recover_ms',s.mean)
show('realtime','mode','requests allowed calls p95_ms elapsed_ms',s.mean)
