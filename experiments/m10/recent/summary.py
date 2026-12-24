import csv
import statistics
from collections import defaultdict
from pathlib import Path

root=Path(__file__).resolve().parent

def read(path,keys,metrics):
    groups=defaultdict(list)
    with path.open() as data:
        for row in csv.DictReader(data):
            if int(row["round"]):
                groups[tuple(row[k] for k in keys)].append(row)
    for group,rows in sorted(groups.items()):
        assert len(rows)==3,group
        yield group,[statistics.median(float(r[k]) for r in rows) for k in metrics]

print("hot% buckets peak_entries bytes/op redis_us batch_p95_ms")
for key,values in read(root.parent/"hot.csv",["hot_pct","buckets_per_partition"],["peak_partition_entries","bytes_per_op","redis_us_per_eval","pipeline_p95_ms"]):
    print(*key,*values)

print("kind scenario cap recent_MiB SQL/1k ids/1k logical_pages/1k reads/1k exec_ms/1k cpu_ms/1k p95_ms")
for key,v in read(root/"results.csv",["kind","scenario","cap"],["recent_bytes","sql","ids","hits","reads","exec_ms","cpu_us","p95_us"]):
    m,q,k,h,r,x,c,p=v
    print(*key,*[round(a,2) for a in (m/2**20,q/6,k/6,(h+r)/6,r/6,x/6,c/6000,p/1000)])

print("Mixed, same units")
for key,v in read(root/"mixed.csv",["kind","scenario","cap"],["recent_bytes","sql","ids","hits","reads","exec_ms","cpu_us","p95_us"]):
    m,q,k,h,r,x,c,p=v
    print(*key,*[round(a,2) for a in (m/2**20,q/6,k/6,(h+r)/6,r/6,x/6,c/6000,p/1000)])
