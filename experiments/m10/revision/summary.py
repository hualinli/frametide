import csv
from statistics import median
from pathlib import Path
from collections import defaultdict
root=Path(__file__).resolve().parent
results=defaultdict(list)
with (root/'compare.csv').open() as f:
    for row in csv.DictReader(f):
        results[row['kind'],row['mode']].append(row)
print("kind mode B/revision create_us update_us read_us p95_ms reads/s")
for k,rows in results.items():
    assert len(rows)==3
    print(*k,*(round(median(float(r[m]) for r in rows),3) for m in ('bytes_per_rev','create_us','update_us','read_us','p95_ms','reads_sec')))
print("kind mode ttl live MiB")
with (root/'live.csv').open() as f:
    for r in csv.DictReader(f):
        print(r['kind'],r['mode'],r['ttl_s'],r['live'],round(int(r['bytes'])/2**20,3))
with (root/'churn.csv').open() as f:
    rows=list(csv.DictReader(f))
for name in ('short','hash1024b'):
    samples=[r for r in rows if r['strategy']==name]
    assert len(samples)==26
    mib=[int(r['bytes'])/2**20 for r in samples]
    print(name,'avg seconds 10..18, peak MiB, final keys',round(sum(mib[9:18])/9,3),round(max(mib),3),samples[-1]['keys'])
