// Deterministic State traffic against throwaway Redis and PostgreSQL instances.
package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"frametide/internal/auth"
	"frametide/internal/interaction"
	pg "frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
)

const base int64 = 129124918955606016
const lanes = 24
const users = lanes * 128
const steps = 7500
const targets = 512

var ctx = context.Background()
var db *gorm.DB
var r *redis.Client

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func sql(q string)          { must(db.Exec(q).Error) }
func scalar(q string) int64 { var n int64; must(db.Raw(q).Scan(&n).Error); return n }
func seed() {
	files, e := filepath.Glob("../../../db/migrations/*.up.sql")
	must(e)
	if len(files) < 10 {
		panic("missing schema")
	}
	for _, name := range files {
		b, e := os.ReadFile(name)
		must(e)
		sql(string(b))
	}
	sql(fmt.Sprintf("INSERT INTO users(id,username,password_hash) SELECT %d+i,'u'||i,'-' FROM generate_series(0,%d)i", base, users-1))
	sql(fmt.Sprintf(`INSERT INTO videos(id,author_id,title,description,status,visibility,moderation,version,created_at,updated_at,published_at,first_public_at)
 SELECT %d+i,%d+i%%32,'v','','published','public','normal',1,now(),now(),now(),now() FROM generate_series(0,%d)i`, base, base, targets-1))
	sql(fmt.Sprintf("INSERT INTO comments(id,video_id,author_id,request_id,body,likes,created_at) SELECT %d+i,%d,%d,gen_random_uuid(),'hello',0,now() FROM generate_series(0,%d)i", base, base, base, targets-1))
}

type relations struct {
	interaction.Relations
	queries atomic.Int64
}

func (s *relations) Liked(c context.Context, a int64, ids []int64) (map[int64]bool, error) {
	s.queries.Add(1)
	return s.Relations.Liked(c, a, ids)
}

type backend interface {
	interaction.Relations
	interaction.Projection
}
type pair struct{ u, id int64 }

var engines [2]interaction.Engine
var readers [2]*relations
var sessions *auth.Sessions
var tokens [users]string
var want [lanes][2]map[pair]bool
var latency [lanes][2][]int
var counts [lanes][4]int
var completed atomic.Int64

func lane(w int, start time.Time) {
	rng := rand.New(rand.NewSource(100 + int64(w)))
	for k := range 2 {
		want[w][k] = map[pair]bool{}
	}
	for i := 0; i < steps; i++ {
		time.Sleep(time.Until(start.Add(time.Duration(i) * 10 * time.Millisecond)))
		t := time.Now()
		// 80% of requests use the busiest 1/8 of accounts. A single lane owns each actor.
		u := rng.Intn(128)
		if rng.Intn(10) < 8 {
			u = rng.Intn(16)
		}
		idx := w + u*lanes
		actor, e := sessions.Resolve(ctx, tokens[idx])
		must(e)
		if actor != base+int64(idx) {
			panic("invalid session")
		}
		k := rng.Intn(2)
		id := rng.Intn(targets)
		// Last third concentrates comment writes on a single target.
		if k == 1 && i >= steps*2/3 && rng.Intn(10) < 9 {
			id = 0
		}
		key := pair{actor, base + int64(id)}
		history := want[w][k]
		mode := rng.Intn(10)
		read := 0
		if mode < 3 {
			read = 1
			ids := make([]int64, 20)
			for j := range ids {
				ids[j] = base + int64((id+j)%targets)
			}
			values, e := engines[k].States(ctx, actor, ids)
			must(e)
			for _, v := range ids {
				if values[v] != history[pair{actor, v}] {
					panic("read drift")
				}
			}
			counts[w][0]++
		} else {
			old := history[key]
			on := !old
			if mode == 3 {
				on = old
			}
			op := uuid.UUID{}
			binary.BigEndian.PutUint64(op[:8], rng.Uint64())
			binary.BigEndian.PutUint64(op[8:], uint64(i*lanes+w+1))
			result, e := engines[k].Set(ctx, actor, key.id, on, op)
			must(e)
			if result.Liked != on || result.Changed != (old != on) {
				panic("mutation drift")
			}
			history[key] = on
			if on != old {
				counts[w][1]++
			} else {
				counts[w][2]++
			}
			if mode == 4 {
				again, e := engines[k].Set(ctx, actor, key.id, on, op)
				must(e)
				if again.Changed || again.Liked != on {
					panic("retry drift")
				}
				counts[w][3]++
			}
		}
		latency[w][read] = append(latency[w][read], int(time.Since(t).Microseconds()))
		completed.Add(1)
	}
}
func sample(stage string, started time.Time) {
	info, e := r.Info(ctx, "memory").Result()
	must(e)
	var used, excluded, rss int64
	for _, v := range strings.Split(info, "\r\n") {
		fmt.Sscanf(v, "used_memory:%d", &used)
		fmt.Sscanf(v, "mem_not_counted_for_evict:%d", &excluded)
		fmt.Sscanf(v, "used_memory_rss:%d", &rss)
	}
	n, e := r.DBSize(ctx).Result()
	must(e)
	fmt.Printf("%s,%.3f,%d,%d,%d,%d,%d,%d\n", stage, time.Since(started).Seconds(), completed.Load(), used-excluded, rss, n, readers[0].queries.Load(), readers[1].queries.Load())
}
func drained() bool {
	for _, s := range []string{"ft:like:", "ft:comment-like:"} {
		for p := 0; p < 16; p++ {
			n, e := r.XLen(ctx, fmt.Sprintf("%s{%d}:e1:stream", s, p)).Result()
			must(e)
			if n > 1 {
				return false
			}
		}
	}
	return true
}
func audit() {
	for k, q := range []string{"SELECT user_id,video_id FROM video_likes", "SELECT user_id,comment_id FROM comment_likes"} {
		expected := map[pair]bool{}
		for w := range lanes {
			for key, on := range want[w][k] {
				if on {
					expected[key] = true
				}
			}
		}
		rows, e := db.Raw(q).Rows()
		must(e)
		for rows.Next() {
			var key pair
			must(rows.Scan(&key.u, &key.id))
			if !expected[key] {
				panic("extra relation")
			}
			delete(expected, key)
		}
		must(rows.Err())
		rows.Close()
		if len(expected) != 0 {
			panic("missing relation")
		}
	}
	for _, q := range []string{
		"SELECT count(*) FROM comments c WHERE likes<>(SELECT count(*) FROM comment_likes WHERE comment_id=c.id)",
		"SELECT count(*) FROM videos v LEFT JOIN video_like_counts c ON c.video_id=v.id WHERE coalesce(c.n,0)<>(SELECT count(*) FROM video_likes WHERE video_id=v.id)",
		"SELECT count(*) FROM users u LEFT JOIN user_counts c ON c.user_id=u.id LEFT JOIN (SELECT author_id,count(*) n FROM videos JOIN video_likes ON video_id=id GROUP BY author_id) s ON s.author_id=u.id WHERE coalesce(c.received_likes,0)<>coalesce(s.n,0)",
	} {
		if scalar(q) != 0 {
			panic("counter drift")
		}
	}
	for _, token := range tokens {
		_, e := sessions.Resolve(ctx, token)
		must(e)
	}
}
func main() {
	pass := os.Getenv("SECRET")
	if len(os.Args) != 4 || pass == "" || !strings.HasPrefix(os.Args[1], "127.0.0.1:") || !strings.HasPrefix(os.Args[2], "127.0.0.1:") {
		panic("use run.sh")
	}
	var e error
	db, e = gorm.Open(postgres.Open("postgres://postgres:"+pass+"@"+os.Args[2]+"/postgres?sslmode=disable"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	must(e)
	pool, e := db.DB()
	must(e)
	defer pool.Close()
	pool.SetMaxOpenConns(48)
	pool.SetMaxIdleConns(32)
	r = redis.NewClient(&redis.Options{Addr: os.Args[1], Password: pass})
	defer r.Close()
	n, e := r.DBSize(ctx).Result()
	must(e)
	if n != 0 {
		panic("expected empty fixture")
	}
	seed()
	life, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 2)
	for i, store := range []backend{pg.New(db), pg.NewComments(db)} {
		queue := state.State{Client: r, Kind: interaction.Kind(i)}
		readers[i] = &relations{Relations: store}
		engines[i] = interaction.Engine{DB: readers[i], Online: queue}
		go func() { done <- (interaction.Worker{DB: store, Queue: queue}).Run(life) }()
	}
	sessions = auth.NewSessions(r, time.Hour, 24*time.Hour)
	for i := range tokens {
		tokens[i], e = sessions.Create(ctx, base+int64(i))
		must(e)
	}
	start := time.Now()
	fmt.Println("phase,seconds,requests,bytes,rss,keys,video_sql,comment_sql")
	sample("start", start)
	var wg sync.WaitGroup
	for w := range lanes {
		wg.Add(1)
		go func() { defer wg.Done(); lane(w, start) }()
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
wait:
	for {
		select {
		case <-tick.C:
			sample("load", start)
		case <-finished:
			break wait
		case e := <-done:
			panic(fmt.Sprint("worker stopped ", e))
		}
	}
	sample("end", start)
	for !drained() {
		if time.Since(start) > 3*time.Minute {
			panic("not drained")
		}
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	must(<-done)
	must(<-done)
	audit()
	sample("verified", start)
	var sums [4]int
	for w := range lanes {
		for i, v := range counts[w] {
			sums[i] += v
		}
	}
	fmt.Fprintln(os.Stderr, "verified lists,changes,noops,replays:", sums)
	for i := range 2 {
		var times []int
		for w := range lanes {
			times = append(times, latency[w][i]...)
		}
		sort.Ints(times)
		fmt.Fprintf(os.Stderr, "read=%d p50=%d p95=%d p99=%d us\n", i, times[len(times)/2], times[len(times)*95/100], times[len(times)*99/100])
	}
	time.Sleep(65 * time.Second)
	sample("idle", start)
}
