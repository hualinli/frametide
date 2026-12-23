import csv
import statistics
import sys
from collections import defaultdict

for name in sys.argv[1:]:
    groups = defaultdict(list)
    with open(name) as f:
        for row in csv.DictReader(f):
            if int(row["round"]):
                groups[int(row["hot_pct"]),int(row["batch"]),row["mode"]].append(row)
    print(name, 'hot batch mode max% events/s p95ms lock_query_p95ms sampled_lock% updates')
    for case, rows in sorted(groups.items()):
        def med(key):
            return statistics.median(float(r[key]) for r in rows)
        def total(key):
            return sum(int(r[key]) for r in rows)
        print(*case, med("max_part_pct"),round(med("events_sec")),med("commit_p95_ms"),med("lock_query_p95_ms"),round(100*total("lock_samples")/max(total("active_samples"),1),1),round(med("updated_rows")))
