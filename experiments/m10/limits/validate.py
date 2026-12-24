from pathlib import Path
import csv
root=Path(__file__).parent
for name,n in dict(local=27,redis=24,hybrid=504,overload=32,extra=12,pace=4,realtime=8).items():
    with (root/(name+'.csv')).open() as f:
        data=list(csv.DictReader(f))
    assert len(data)==n,(name,len(data))
    for r in data:
        if name in ('overload','pace','extra'):
            assert int(r['offered'])==sum(int(r[k]) for k in ('ok','rejected','errors'))
            assert int(r['ok'])>=int(r['ok100ms'])
        if name=='hybrid':
            assert int(r['accepted'])-int(r['reference'])==int(r['extra'])-int(r['miss'])
            if r['mode'] in ('redis','retry'):
                assert r['miss']==r['extra']=='0'
            if r['mode'] in ('redis','retry','hybrid','cooldown'):
                assert r['excess']=='0'
            if r['mode'].startswith('lease'):
                assert int(r['granted'])>=int(r['accepted'])
        if name in ('redis','local'):
            assert 0<=int(r.get('accepted',r.get('allowed')))<=int(r['requests'])
    print(name, n, 'ok')
