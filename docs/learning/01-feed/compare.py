"""Compare the same two pages, using the existing Medium data in one read-only snapshot."""
from pathlib import Path
import csv, json, statistics, subprocess

base = 94000000000000000
variants = ['lateral','join','window']
out = Path(__file__).resolve().parent / 'plans'

def queries(user, cursor=''):
    visible = """v.status='published' AND v.first_public_at IS NOT NULL
      AND v.visibility='public' AND v.moderation='normal'""" + cursor
    membership = f"f.follower_id={user} AND f.followee_id<>f.follower_id"
    order = 'v.first_public_at DESC, v.id DESC'
    common = f"""FROM follows f JOIN videos v ON v.author_id=f.followee_id
    WHERE {membership}
      AND {visible}"""
    return [
        f"""SELECT x.first_public_at AS at, x.id FROM follows f
CROSS JOIN LATERAL (
    SELECT v.first_public_at, v.id FROM videos v
    WHERE v.author_id=f.followee_id AND {visible}
    ORDER BY {order} LIMIT 21
) x
WHERE {membership}
ORDER BY at DESC, x.id DESC LIMIT 21""",
        f"""SELECT v.first_public_at AS at, v.id
    {common}
ORDER BY {order} LIMIT 21""",
        f"""SELECT ranked.first_public_at AS at, ranked.id FROM (
    SELECT v.first_public_at, v.id,
           row_number() OVER (PARTITION BY v.author_id ORDER BY {order}) AS rn
    {common}
) ranked
WHERE rn<=21 ORDER BY at DESC, ranked.id DESC LIMIT 21"""
    ]

def run():
    out.mkdir(exist_ok=True)
    p = subprocess.Popen(['docker','exec','-i','frametide-bench-medium-postgres-1','psql',
                          '-XqAt','-v','ON_ERROR_STOP=1','-U','frametide','-d','bench_medium'],
                         stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True)
    def sql(q):
        p.stdin.write(q+';\n\\echo __END__\n')
        p.stdin.flush()
        lines=[]
        for l in p.stdout:
            if l.strip()=='__END__':return ''.join(lines)
            lines.append(l)
        raise RuntimeError('psql exited before returning results')
    sql("BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY; SET LOCAL statement_timeout='20s'")
    print(sql("SELECT version(); SELECT max(n),count(*) FROM (SELECT author_id,count(*) n FROM videos WHERE status='published' AND visibility='public' AND moderation='normal' AND first_public_at IS NOT NULL GROUP BY author_id) a"))
    with (out/'runs.csv').open('w') as f:
        w=csv.writer(f,lineterminator='\n')
        w.writerow(['rank','following','page','method','round','ms','hits','reads','rows'])
        for rank in [5211,10,6,8]:
            u=base+rank
            followers=int(sql(f'SELECT count(*) FROM follows WHERE follower_id={u}'))
            cursor=''
            for page in [1,2]:
                qs=queries(u,cursor)
                rows=[sql(q).strip().splitlines() for q in qs]
                assert rows[0]==rows[1]==rows[2] and len(rows[0])==21
                if page==1:
                    ts,last=rows[0][19].split('|')
                    cursor=f" AND (v.first_public_at,v.id)<('{ts}'::timestamptz,{int(last)})"
                    first=rows[0]
                else:
                    assert first[20]==rows[0][0] and not set(first[:20]).intersection(rows[0])
                groups=[[] for _ in qs]
                for i in range(9):
                    for j in range(3):
                        k=(i+j)%3
                        r=json.loads(sql('EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) '+qs[k]))[0]
                        plan=r['Plan']
                        w.writerow([rank,followers,page,variants[k],i+1,r['Execution Time'],plan['Shared Hit Blocks'],plan['Shared Read Blocks'],plan['Actual Rows']])
                        groups[k].append(r)
                print(rank,followers,page,[statistics.median(x['Execution Time'] for x in g) for g in groups])
                for k,g in enumerate(groups):
                    r=sorted(g,key=lambda x:x['Execution Time'])[4]
                    (out/f'{rank}-{page}-{variants[k]}.json').write_text(json.dumps({'query':qs[k],'explain':r},indent=2)+'\n')
    sql('ROLLBACK')
    p.stdin.close()
    assert p.wait()==0

if __name__=='__main__':run()
