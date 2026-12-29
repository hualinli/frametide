package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var pool *pgxpool.Pool
var ctx = context.Background()

const base int64 = 94000000000000000

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func ex(q string, args ...any) { _, e := pool.Exec(ctx, q, args...); must(e) }
func get(q string, args ...any) [][]any {
	r, e := pool.Query(ctx, q, args...)
	must(e)
	defer r.Close()
	var rows [][]any
	for r.Next() {
		v, e := r.Values()
		must(e)
		rows = append(rows, v)
	}
	must(r.Err())
	return rows
}
func check(b bool) {
	if !b {
		panic("mismatch")
	}
}
func run(label string, round, w, n int, f func(int)) {
	var wg sync.WaitGroup
	times := make([]float64, w*n)
	gate := make(chan struct{})
	for j := range w {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			for i := range n {
				a := time.Now()
				f(i*w + j)
				times[i*w+j] = float64(time.Since(a)) / 1e6
			}
		}()
	}
	start := time.Now()
	close(gate)
	wg.Wait()
	s := time.Since(start).Seconds()
	sort.Float64s(times)
	l := len(times)
	fmt.Printf("%s,%d,%d,%d,%.1f,%.4f,%.4f,%.4f\n", label, round, w, l, float64(l)/s, times[l/2], times[l*95/100], times[l*99/100])
}
func main() {
	cfg, e := pgxpool.ParseConfig("host=127.0.0.1 port=" + os.Getenv("TESTPORT") + " user=frametide dbname=bench_medium sslmode=disable")
	must(e)
	cfg.MaxConns = 24
	cfg.ConnConfig.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "15000"
	pool, e = pgxpool.NewWithConfig(ctx, cfg)
	must(e)
	defer pool.Close()
	check(get("select to_regnamespace('proto') is not null")[0][0].(bool))
	fmt.Println("group,variant,k,round,clients,n,ops_s,p50_ms,p95_ms,p99_ms")
	switch os.Args[1] {
	case "late":
		for _, n := range []int64{10, 6, 8} {
			cold(base+n, fmt.Sprint(n))
		}
	case "plans":
		postPlans()
	case "a":
		readTest()
		writeTest()
	case "b":
		cards()
	case "sat", "ab":
		mixed()
	case "cd":
		feeds()
	}
}
func layout(r int) []int { return [][]int{{1, 4, 8, 16, 64}, {64, 16, 8, 4, 1}, {8, 1, 64, 4, 16}}[r] }
func writeTest() {
	for _, k := range layout(0) {
		t := "proto.w" + strconv.Itoa(k)
		ex("DROP TABLE IF EXISTS " + t)
		ex(fmt.Sprintf("CREATE TABLE %s (LIKE proto.comment%d INCLUDING ALL, FOREIGN KEY(target) REFERENCES videos(id)) WITH(fillfactor=80,autovacuum_enabled=false)", t, k))
	}
	for _, spread := range []int{1, 1000} {
		for r := range 3 {
			for _, k := range layout(r) {
				t := "proto.w" + strconv.Itoa(k)
				ex("TRUNCATE " + t)
				q := "INSERT INTO " + t + " AS t(target,shard,n) VALUES($1,$2,1) ON CONFLICT(target,shard) DO UPDATE SET n=t.n+1"
				if k == 1 {
					q = "INSERT INTO " + t + " AS t(target,n) VALUES($1,1) ON CONFLICT(target) DO UPDATE SET n=t.n+1"
				}
				f := func(i int) {
					a := base + int64((i*7919+3571)%100000)
					target := base + int64((i*7919)%spread)
					if k == 1 {
						ex(q, target)
					} else {
						ex(q, target, int((a^a>>12^a>>22^a>>34^a>>46^a>>56)&63)%k)
					}
				}
				for i := range 64 {
					f(i)
				}
				wal := get("select pg_current_wal_insert_lsn()::text")[0][0]
				run(fmt.Sprintf("A,targets%d,%d", spread, k), r, 16, 150, f)
				vals := get("select sum(n)::bigint,pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1::text::pg_lsn)::bigint from "+t, wal)
				check(vals[0][0].(int64) == 2464)
				fmt.Fprintln(os.Stderr, spread, k, r, vals[0][1])
			}
		}
	}
}

func readTest() {
	for _, src := range []string{"head", "tail"} {
		order := "desc"
		if src == "tail" {
			order = "asc"
		}
		rows := get("select id from videos where status='published' and visibility='public' and moderation='normal' and first_public_at is not null order by first_public_at " + order + ",id " + order + " limit 20")
		var ids []int64
		for _, v := range rows {
			ids = append(ids, v[0].(int64))
		}
		var ref string
		for r := range 3 {
			for _, k := range layout(r) {
				q := ""
				for _, name := range []string{"comment", "favorite"} {
					if q != "" {
						q += " UNION ALL "
					}
					col := "sum(n)::bigint"
					group := " group by target"
					if k == 1 {
						col = "n"
						group = ""
					}
					q += "select '" + name + "' as kind,target," + col + " from proto." + name + strconv.Itoa(k) + " where target=any($1)" + group
				}
				q += " order by 1,2"
				actual := fmt.Sprint(get(q, ids))
				if ref == "" {
					ref = actual
				}
				check(ref == actual)
				run(fmt.Sprintf("A,read%s,%d", src, k), r, 4, 100, func(i int) { get(q, ids) })
			}
		}
	}
}
