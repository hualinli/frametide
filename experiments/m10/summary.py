import csv,sys,statistics,collections
for path in sys.argv[1:]:
    groups=collections.defaultdict(list)
    with open(path) as f:
        for r in csv.DictReader(f):
            groups[tuple(r[k] for k in ['mode','kind','users','buckets'])].append(r)
    print(path,'mode kind users buckets runs B/op exec_k/s P95ms stream pending revision recent residual')
    for key,rows in groups.items():
        def med(col):
            return statistics.median(float(r[col]) for r in rows)
        print(*key,len(rows),round(med('bytes_per_op'),1),round(med('ops_per_exec_sec')/1000,1),round(med('batch_p95_ms'),2),*(round(med(c)/med('n'),1) for c in ['stream','pending','revision','recent','residual']))
