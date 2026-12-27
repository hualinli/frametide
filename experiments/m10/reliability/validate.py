import csv
from pathlib import Path
root=Path(__file__).parent
def data(name,n):
    with (root/(name+'.csv')).open() as f:
        rows=list(csv.DictReader(f))
    assert len(rows)==n,(name,len(rows))
    print(name,len(rows))
    return rows

for name,n in [('outbox',64),('variants',48)]:
    for row in data(name,n):
        assert int(row['first_ack'])+int(row['recovered'])==8000
        assert row['backlog']==row['recovered']
        if row['mode']!='A':
            pct=int(row['fault_pct'])
            assert int(row['first_ack'])==(4000 if pct==100 else 8000-80*pct)
for row in data('likes',92):
    assert row['retained']=='1' and row['pending']=='0'
    assert int(row['likes'])==(31 if row['case']=='newer_pending' else 32)
    if row['case']=='legacy':
        assert row['action'] in ('false_fence_then_restart','reconciled')
for kind in ['comment','video']:
    for row in data('continuous_'+kind,9):
        assert int(row['apply_calls'])==100+int(row['cut_before'])
        assert int(row['position_reads'])==int(row['fault_pct'])*2
for row in data('dlq',12):
    assert row['stored']==row['unique' if row['sink']=='pg' else 'submitted']
for row in data('topic',6):
    assert row['healthy_acks']=='200'
assert data('kafka',6)[-1]['offset_committed']=='verified'
assert data('outage',2)[-1]['processed']=='300'
data('prefix',6)
print('PASS')
