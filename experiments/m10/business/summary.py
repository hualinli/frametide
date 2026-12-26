"""Check request accounting and summarize the two real HTTP runs."""
import csv
from pathlib import Path

root=Path(__file__).resolve().parent
for tag in ("baseline","protected"):
    with (root/(tag+".csv")).open() as f:
        rows=list(csv.DictReader(f))
    with (root/(tag+"-stream.csv")).open() as f:
        trace=list(csv.DictReader(f))
    assert len(trace)==92
    assert sum(int(r["requests"]) for r in rows)==3620
    for row in rows:
        assert int(row["requests"])==sum(int(row[k]) for k in ("ok","429","503"))
    print(tag, "peak retained",max(int(s["retained"]) for s in trace))
    for route in ("comment","video","profile","cold","hot"):
        print(route, {k:sum(int(r[k]) for r in rows if r["route"]==route) for k in ("requests","ok","429","503","changes")})
    if tag=="protected":
        last=None
        for point in trace:
            if point["rate"]!=last:
                print(point["ms"],point["rate"])
                last=point["rate"]
