import csv,statistics as st
from pathlib import Path
from collections import defaultdict
root=Path(__file__).parent
def show(name,keys,cols):
 groups=defaultdict(list)
 path=root/(name+'.csv')
 if not path.exists():return
 for row in csv.DictReader(path.open()):
    if row.get('round')=='0':continue
    groups[tuple(row[k] for k in keys.split())].append(row)
 print(name,keys,cols)
 for key,rows in sorted(groups.items()):
    print(*key,*(round(st.median(float(r[k]) for r in rows),3) for k in cols.split()))
show('outbox','fault_pct mode','insert_ms dispatch_ms first_ack video_ack attempts deferred backlog recover_ms pg_cpu_ms wal_bytes')
show('likes','kind case','apply_calls position_attempts elapsed_ms likes pending retained')
show('variants','fault_pct mode','insert_ms dispatch_ms first_ack recover_ms pg_cpu_ms wal_bytes')
show('dlq','batch sink','unique submitted stored write_ms attempts_sec scan_ms wal_bytes')
show('topic','mode','healthy_ms failed_ms')
for k in ('video','comment'):
 show('continuous_'+k,'kind fault_pct','events apply_calls position_reads elapsed_ms submit_and_cleanup_ms events_sec')
