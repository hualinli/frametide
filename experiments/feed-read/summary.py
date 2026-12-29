"""Run from the directory holding the raw CSV files."""
import csv
from statistics import median

print("group,variant,k,ops_s,p50_ms,p95_ms,p99_ms")
for phase in ("a", "b", "cd", "ab", "sat", "late"):
    groups = {}
    with open(phase + ".csv") as raw:
        readings = csv.reader(raw)
        next(readings)
        for row in readings:
            groups.setdefault(tuple(row[:3]), []).append(list(map(float, row[-4:])))
    for key, samples in groups.items():
        assert len(samples) == 3, key
        print(*key, *(median(column) for column in zip(*samples)), sep=",")
