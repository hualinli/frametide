import csv,statistics as st,sys
from collections import defaultdict
def table(name):
 g=defaultdict(list)
 for r in csv.DictReader(open(name+'.csv')):
  g[r['clients'],r['mode'],r['width']].append(r)
 with open(name+'-median.csv','w') as f:
  writer=csv.writer(f)
  fields=list(r.keys())[4:]
  writer.writerow(['clients','mode','width',*fields])
  for key,rows in g.items():
   vals=[st.median(float(r[k]) for r in rows) for k in fields]
   writer.writerow([*key,*vals])
   print(*key,*vals)
for arg in sys.argv[1:]:table(arg)
