import csv,statistics
with open('results.csv') as f,open('repeat.csv') as extra:
    reader=csv.DictReader(f)
    rows=list(reader)+list(csv.DictReader(extra,fieldnames=reader.fieldnames))
print('| 流量 | 布局 | 写 QPS | 写 P99 | 状态页 QPS | 状态 P99 | 完整页 QPS | 完整页 P99 | 最忙分区 % |')
print('| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |')
for hot in ['false','true']:
    for mode in ['user','video','pair']:
        sample=[r for r in rows if r['layout']==mode and r['hot']==hot]
        assert len(sample)==4
        fields='write_qps write_p99 flags_qps flags_p99 full_qps full_p99 max_partition_pct'.split()
        data=[statistics.median(float(r[field]) for r in sample) for field in fields]
        print('| %s | %s | %.0f | %.3f | %.0f | %.3f | %.0f | %.3f | %.2f |' % ('热点' if hot=='true' else '均匀',mode,*data))
