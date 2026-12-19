package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"os"
	"sort"
	"strconv"
	"time"
)

var ctx = context.Background()
var db *pgxpool.Pool
var rc *redis.Client

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func assert(ok bool, why string) {
	if !ok {
		panic(why)
	}
}
func sql(q string, args ...any) { _, err := db.Exec(ctx, q, args...); must(err) }
func quant(t []time.Duration, p int) float64 {
	sort.Slice(t, func(i, j int) bool { return t[i] < t[j] })
	return float64(t[(len(t)*p-1)/100]) / 1e6
}
func main() {
	pw := os.Getenv("FT_DEV_PASSWORD")
	assert(len(pw) == 36 && os.Getenv("PGPORT") != "", "use python3 run.py")
	var err error
	cfg, err := pgxpool.ParseConfig("postgres://frametide:" + pw + "@127.0.0.1:" + os.Getenv("PGPORT") + "/frametide?sslmode=disable&pool_max_conns=16")
	must(err)
	if plan := os.Getenv("PLAN"); plan != "" {
		cfg.ConnConfig.RuntimeParams["plan_cache_mode"] = plan
	}
	db, err = pgxpool.NewWithConfig(ctx, cfg)
	must(err)
	defer db.Close()
	rc = redis.NewClient(&redis.Options{Addr: "127.0.0.1:" + os.Getenv("REDPORT"), Password: pw, MaxRetries: -1, ReadTimeout: 10 * time.Second})
	defer rc.Close()
	must(rc.Ping(ctx).Err())
	switch os.Args[1] {
	case "seed":
		seed()
	case "read":
		readBench()
	default:
		extra(os.Args[1])
	}
}
func seed() {
	sql(`CREATE TABLE videos(id bigint primary key,author bigint not null,ts bigint not null,visible bool not null);
 CREATE TABLE follows(viewer bigint,author bigint,primary key(viewer,author));
 CREATE TABLE heads(author bigint primary key);
 INSERT INTO heads SELECT generate_series(1,50);
 INSERT INTO videos SELECT 127351700116730000+i,1+(i*7919::bigint%25000),1700000000000000+i/4,true FROM generate_series(1,1000000)i;
 CREATE INDEX latest ON videos(ts desc,id desc)WHERE visible;
 CREATE INDEX per_author ON videos(author,ts desc,id desc)WHERE visible;
 INSERT INTO follows SELECT n,i FROM (values(10),(100),(1000),(5000)) x(n)
 CROSS JOIN LATERAL generate_series(1,least(n/10,50))i;
 INSERT INTO follows SELECT n,51+(i*1357%24950) FROM (values(10),(100),(1000),(5000)) x(n)
 CROSS JOIN LATERAL generate_series(1,n-least(n/10,50))i;
 CREATE TABLE fans(actor bigint not null,ts bigint NOT NULL, follower bigint NOT NULL);
 INSERT INTO fans SELECT 1,1700000000000000+i/4,i FROM generate_series(1,1000000)i;
 CREATE INDEX fan_page ON fans(actor,ts desc,follower desc);
 CREATE TABLE outbox(id bigint primary key, event_type text not null, aggregate_id bigint not null,payload jsonb not null, created_at timestamptz not null);
 CREATE TABLE published(id bigint primary key,ts timestamptz not null);`)
	for _, name := range []string{"videos", "follows", "heads", "fans", "outbox"} {
		sql("VACUUM ANALYZE " + name)
	}
	fmt.Println("seeded")
}

type item struct{ ts, id int64 }

func (v item) member() string { return fmt.Sprintf("%020d:%020d", v.ts, v.id) }
func decode(s string) item {
	t, err := strconv.ParseInt(s[:20], 10, 64)
	must(err)
	id, err := strconv.ParseInt(s[21:], 10, 64)
	must(err)
	return item{t, id}
}

var top = item{1 << 60, 1 << 61}

const join = `SELECT v.ts,v.id FROM follows f JOIN videos v ON f.author=v.author
 WHERE f.viewer=$1 AND v.visible AND (v.ts,v.id)<($2,$3) ORDER BY v.ts DESC,v.id DESC LIMIT 20`
const lat = `SELECT x.ts,x.id FROM follows f CROSS JOIN LATERAL
 (SELECT ts,id FROM videos WHERE visible AND author=f.author AND (ts,id)<($2,$3)
 ORDER BY ts DESC,id DESC LIMIT 20)x WHERE f.viewer=$1`
const lateral = lat + " ORDER BY x.ts DESC,x.id DESC LIMIT 20"
const hybrid = `WITH inbox AS (
 SELECT v.ts,v.id FROM videos v JOIN follows f ON f.author=v.author
 WHERE f.viewer=$1 AND v.visible AND v.id=ANY($4::bigint[]) AND (v.ts,v.id)<($2,$3)
), pulled AS (
 SELECT x.ts,x.id FROM heads h JOIN follows f ON h.author=f.author
 CROSS JOIN LATERAL (SELECT ts,id FROM videos WHERE visible AND author=h.author AND (ts,id)<($2,$3)
 ORDER BY ts DESC,id DESC LIMIT 20)x WHERE f.viewer=$1)
 SELECT ts,id FROM (TABLE inbox UNION TABLE pulled) allrows ORDER BY ts DESC,id DESC LIMIT 20`

func query(q string, args ...any) []item {
	rows, e := db.Query(ctx, q, args...)
	must(e)
	defer rows.Close()
	var out []item
	for rows.Next() {
		var x item
		must(rows.Scan(&x.ts, &x.id))
		out = append(out, x)
	}
	must(rows.Err())
	return out
}
func build(viewer int, key string) []item {
	r := query(`SELECT ts,v.id FROM videos v JOIN follows f ON f.author=v.author WHERE f.viewer=$1 AND visible AND NOT EXISTS (SELECT FROM heads WHERE author=f.author) ORDER BY ts DESC,v.id DESC LIMIT 500`, viewer)
	vals := []redis.Z{{Member: "!"}}
	for _, v := range r {
		vals = append(vals, redis.Z{Member: v.member()})
	}
	must(rc.ZAdd(ctx, key, vals...).Err())
	return r
}
func page(mode string, user int, cur item, key string) []item {
	switch mode {
	case "join", "lateral":
		q := join
		if mode == "lateral" {
			q = lateral
		}
		return query(q, user, cur.ts, cur.id)
	case "go":
		// Each lateral result is already sorted. Incrementally merge the per-author blocks.
		rows, e := db.Query(ctx, lat, user, cur.ts, cur.id)
		must(e)
		defer rows.Close()
		var best []item
		for rows.Next() {
			var r item
			must(rows.Scan(&r.ts, &r.id))
			k := sort.Search(len(best), func(i int) bool { v := best[i]; return v.ts < r.ts || v.ts == r.ts && v.id < r.id })
			if k >= 20 {
				continue
			}
			if len(best) < 20 {
				best = append(best, r)
			}
			copy(best[k+1:], best[k:])
			best[k] = r
		}
		must(rows.Err())
		return best
	case "guarded":
		return guarded(user, cur, key)
	case "cold":
		return guarded(user, cur, key+":missing")
	case "hybrid":
		vs, err := rc.ZRevRangeByLex(ctx, key, &redis.ZRangeBy{Max: "(" + cur.member(), Min: "(!", Count: 40}).Result()
		must(err)
		ids := make([]int64, len(vs))
		for i, str := range vs {
			ids[i] = decode(str).id
		}
		return query(hybrid, user, cur.ts, cur.id, ids)
	}
	panic(mode)
}
