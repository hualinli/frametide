package main

import (
	"fmt"
	"sort"
	"time"
)

// Same healthy read, increasingly long prefix of blocked messages on the other route.
func scale() {
	f := file("prefix")
	defer f.Close()
	fmt.Fprintln(f, "mode,blocked,median_ms,p95_ms,index_bytes")
	for _, n := range []int{4000, 50000, 250000} {
		for _, mode := range []string{"D", "E"} {
			sql("drop table if exists exp_prefix")
			sql("create table exp_prefix(id bigint primary key,route text,due timestamptz,payload text)")
			sql("insert into exp_prefix select i,case when i<=$1 then 'cleanup' else 'video' end,case when $2 then now() else null end,repeat('x',160) from generate_series(1,$1+2000)i", n, mode == "D")
			q := "select id,payload from exp_prefix where route='video' and due is null order by id limit 200"
			if mode == "D" {
				sql("create index exp_target on exp_prefix(route,due,id)")
				q = "select id,payload from exp_prefix where route='video' and due<=now() order by due,id limit 200"
			} else {
				sql("create index exp_target on exp_prefix(route,due,id) where due is not null")
			}
			sql("analyze exp_prefix")
			var d []float64
			for i := 0; i <= 20; i++ {
				t := time.Now()
				rows, e := db.Query(ctx, q)
				must(e)
				k := 0
				for rows.Next() {
					k++
				}
				must(rows.Err())
				rows.Close()
				assert(k == 200, "prefix read")
				if i != 0 {
					d = append(d, ms(t))
				}
			}
			sort.Float64s(d)
			fmt.Fprintf(f, "%s,%d,%.3f,%.3f,%d\n", mode, n, (d[9]+d[10])/2, d[18], count("select pg_relation_size('exp_target')"))
		}
	}
}
