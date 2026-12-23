package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"
)

var ctx = context.Background()
var population int
var db *pgxpool.Pool
var r *redis.Client

func check(e error) {
	if e != nil {
		panic(e)
	}
}
func sql(q string)     { _, e := db.Exec(ctx, q); check(e) }
func num(s string) int { n, e := strconv.Atoi(s); check(e); return n }
func hash(id int) int  { return (id ^ id>>12 ^ id>>22 ^ id>>34 ^ id>>46 ^ id>>56) & 15 }
func route(mode string, u, c int) int {
	switch mode {
	case "user":
		return hash(u)
	case "target":
		return hash(c)
	case "stripe":
		return (hash(c) + 4*(hash(u)%4)) % 16
	}
	panic(mode)
}

type stats struct {
	lock, lag []float64
	updates   int
}

func ms(t time.Time) float64  { return float64(time.Since(t)) / 1e6 }
func p95(a []float64) float64 { sort.Float64s(a); return a[(len(a)*95-1)/100] }
func key(p int) string        { return fmt.Sprintf("s:{%d}", p) }
func run(round, n, hot, batch int, mode string) {
	sql("truncate comment_likes; update comments set likes=0 where likes>0; update progress set cursor='0-0'")
	rng := rand.New(rand.NewSource(int64(42 + round)))
	expected := make([]int, population+1)
	counts := [16]int{}
	pipe := r.Pipeline()
	for p := range counts {
		pipe.Del(ctx, key(p), key(p)+":pending")
	}
	for u := 1; u <= n; u++ {
		c := rng.Intn(population) + 1
		if rng.Intn(100) < hot {
			c = 1
		}
		expected[c]++
		p := route(mode, u, c)
		counts[p]++
		k := key(p)
		pipe.XAdd(ctx, &redis.XAddArgs{Stream: k, Values: []any{"actor", u, "comment", c, "on", 1, "at", time.Now().UnixMicro()}})
		pipe.HSet(ctx, k+":pending", u, c)
		if u%2000 == 0 || u == n {
			_, e := pipe.Exec(ctx)
			check(e)
		}
	}
	maxP := 0
	for _, v := range counts {
		maxP = max(maxP, v)
	}
	var wg sync.WaitGroup
	parts := [16]stats{}
	stop := make(chan struct{})
	samples := make(chan [2]int)
	go func() {
		var s [2]int
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				samples <- s
				return
			case <-tick.C:
				var w, a int
				check(db.QueryRow(ctx, "select count(*) filter(where wait_event_type='Lock'),count(*) from pg_stat_activity where datname=current_database() and pid<>pg_backend_pid() and state='active'").Scan(&w, &a))
				s[0] += w
				s[1] += a
			}
		}
	}()
	start := time.Now()
	for p, total := range counts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := &parts[p]
			k := key(p)
			last := "0-0"
			for total > 0 {
				rows, e := r.XRangeN(ctx, k, "("+last, "+", int64(batch)).Result()
				check(e)
				if len(rows) == 0 {
					panic("missing events")
				}
				var users, targets []int64
				fields := []string{}
				for _, m := range rows {
					u := m.Values["actor"].(string)
					fields = append(fields, u)
					users = append(users, int64(num(u)))
					targets = append(targets, int64(num(m.Values["comment"].(string))))
				}
				tx, e := db.Begin(ctx)
				check(e)
				next := rows[len(rows)-1].ID
				result, e := tx.Exec(ctx, "update progress set cursor=$1 where part=$2 and cursor=$3", next, p, last)
				check(e)
				if result.RowsAffected() != 1 {
					panic("cursor")
				}
				t := time.Now()
				locked, e := tx.Query(ctx, "select id,deleted_at is null from comments where id=any($1) order by id for update", targets)
				check(e)
				likes := map[int64]int64{}
				for locked.Next() {
					var id int64
					var live bool
					check(locked.Scan(&id, &live))
					if !live {
						panic("unexpected deletion")
					}
					likes[id] = 0
				}
				check(locked.Err())
				st.lock = append(st.lock, ms(t))
				inserted, e := tx.Query(ctx, "insert into comment_likes select c,u,now() from unnest($1::bigint[],$2::bigint[]) x(c,u) on conflict do nothing returning comment_id", targets, users)
				check(e)
				for inserted.Next() {
					var id int64
					check(inserted.Scan(&id))
					likes[id]++
				}
				check(inserted.Err())
				var ids, delta []int64
				for id, d := range likes {
					ids = append(ids, id)
					delta = append(delta, d)
				}
				_, e = tx.Exec(ctx, "update comments set likes=likes+x.d from unnest($1::bigint[],$2::bigint[]) x(cid,d) where id=x.cid", ids, delta)
				check(e)
				check(tx.Commit(ctx))
				st.updates += len(ids)
				lag := ms(start)
				for range rows {
					st.lag = append(st.lag, lag)
				}
				_, e = r.Pipelined(ctx, func(pl redis.Pipeliner) error {
					pl.HDel(ctx, k+":pending", fields...)
					pl.XTrimMinID(ctx, k, next)
					return nil
				})
				check(e)
				last = next
				total -= len(rows)
			}
		}()
	}
	wg.Wait()
	elapsed := ms(start)
	close(stop)
	sample := <-samples
	var all stats
	for p, s := range parts {
		left, e := r.HLen(ctx, key(p)+":pending").Result()
		check(e)
		if left != 0 {
			panic("pending")
		}
		all.lock = append(all.lock, s.lock...)
		all.lag = append(all.lag, s.lag...)
		all.updates += s.updates
	}
	rows, e := db.Query(ctx, "select c.id,c.likes,count(l.user_id) from comments c left join comment_likes l on c.id=l.comment_id group by c.id")
	check(e)
	seen := 0
	for rows.Next() {
		var id, a, b int
		check(rows.Scan(&id, &a, &b))
		if a != b || a != expected[id] {
			panic("drift")
		}
		seen += b
	}
	check(rows.Err())
	if seen != n {
		panic("missing")
	}
	fmt.Printf("%d,%d,%d,%d,%s,%.1f,%.0f,%.1f,%.1f,%.2f,%d,%d,%d,%d\n", round, n, hot, batch, mode, 100*float64(maxP)/float64(n), float64(n)*1000/elapsed, elapsed, p95(all.lag), p95(all.lock), sample[0], sample[1], len(all.lock), all.updates)
}
func main() {
	if len(os.Args) != 7 || os.Getenv("SECRET") == "" {
		panic("use bash run.sh with disposable containers")
	}

	pass := os.Getenv("SECRET")
	var e error
	db, e = pgxpool.New(ctx, "postgres://postgres:"+pass+"@"+os.Args[1]+"/postgres?sslmode=disable&pool_max_conns=20")
	check(e)
	defer db.Close()
	r = redis.NewClient(&redis.Options{Addr: os.Args[2], Password: pass})
	defer r.Close()
	schema, e := os.ReadFile(os.Args[3])
	check(e)
	n := num(os.Args[4])
	rounds := num(os.Args[5])
	population = num(os.Args[6])
	hotCases := []int{0, 50, 100}
	if population > 2048 {
		hotCases = []int{0, 10, 90}
	}

	sql(fmt.Sprintf("create table users(id bigint primary key);insert into users select generate_series(1,%d);create table videos(id bigint primary key);insert into videos values(1);create table progress(part int primary key,cursor text);insert into progress select generate_series(0,15),'0-0';", n))
	sql(string(schema))
	sql(fmt.Sprintf("insert into comments(id,video_id,author_id,request_id,body,likes,created_at) select i,1,1,gen_random_uuid(),repeat('x',100),0,now() from generate_series(1,%d) i;analyze", population))
	fmt.Println("round,n,hot_pct,batch,mode,max_part_pct,events_sec,drain_ms,commit_p95_ms,lock_query_p95_ms,lock_samples,active_samples,batches,updated_rows")
	modes := []string{"user", "target", "stripe"}
	run(0, min(n, 4000), 0, 250, "user")
	for round := 1; round <= rounds; round++ {
		for _, hot := range hotCases {
			for _, b := range []int{100, 500} {
				for i := range modes {
					run(round, n, hot, b, modes[(i+round)%3])
				}
			}
		}
	}
}
