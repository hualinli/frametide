// Exercise the actual state reader, revision check and GORM bulk lookups on isolated fixtures.
package main

import (
	"context"
	"fmt"
	"frametide/internal/interaction"
	pg "frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"math/rand"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const base int64 = 129124918955606016
const users = 1024
const history = 256
const parallel = 16

var ctx = context.Background()
var db *gorm.DB
var rd *redis.Client

func check(e error) {
	if e != nil {
		panic(e)
	}
}
func cpu() int64 {
	out, e := exec.Command("docker", "exec", os.Args[3], "cat", "/sys/fs/cgroup/cpu.stat").Output()
	check(e)
	var n int64
	_, e = fmt.Sscanf(string(out), "usage_usec %d", &n)
	check(e)
	return n
}
func mem() int64 {
	v, e := rd.Info(ctx, "memory").Result()
	check(e)
	var n int64
	for _, l := range strings.Split(v, "\r\n") {
		var b int64
		if _, e := fmt.Sscanf(l, "used_memory:%d", &b); e == nil {
			n += b
		}
		if _, e := fmt.Sscanf(l, "mem_not_counted_for_evict:%d", &b); e == nil {
			n -= b
		}
	}
	return n
}
func sql(q string) { check(db.Exec(q).Error) }
func initDB() {
	sql("CREATE EXTENSION pg_stat_statements")
	for _, kind := range []string{"video", "comment"} {
		col := kind + "_id"
		pk := "user_id,video_id"
		if kind == "comment" {
			pk = "comment_id,user_id"
		}
		table := kind + "_likes"
		sql("CREATE TABLE " + table + "(user_id bigint NOT NULL," + col + " bigint NOT NULL,created_at timestamptz NOT NULL,PRIMARY KEY(" + pk + "))")
		sql(fmt.Sprintf("INSERT INTO %s SELECT %d::bigint+u,%d::bigint+((u*257)%%65536)+i,now()-i*interval '1 second' FROM generate_series(0,%d) u CROSS JOIN generate_series(0,%d) i", table, base, base, users-1, history-1))
		if kind == "video" {
			sql("CREATE INDEX likes_history ON video_likes(user_id,created_at DESC,video_id DESC)")
		}
		sql("VACUUM ANALYZE " + table)
	}
}
func target(u, i int) int64 { return base + int64(u*257%65536+i) }
func seed(k interaction.Kind, cap int) int64 {
	check(rd.FlushDB(ctx).Err())
	start := mem()
	if cap == 0 {
		return 0
	}
	prefix := "ft:like:"
	if k == interaction.CommentLikes {
		prefix = "ft:comment-like:"
	}
	for u := 0; u < users; u++ {
		actor := base + int64(u)
		groups := map[int][]redis.Z{}
		for i := 0; i < history; i++ {
			id := target(u, i)
			p := k.Route(actor, id)
			if len(groups[p]) < cap {
				groups[p] = append(groups[p], redis.Z{Score: 1800000000000000 - float64(i)*1e6, Member: id})
			}
		}
		_, e := rd.Pipelined(ctx, func(pipe redis.Pipeliner) error {
			for p, entries := range groups {
				key := fmt.Sprintf("%s{%d}:e1:%d:recent", prefix, p, actor)
				pipe.ZAdd(ctx, key, entries...)
				pipe.Expire(ctx, key, 7*24*time.Hour)
			}
			return nil
		})
		check(e)
	}
	return mem() - start
}

type counted struct {
	interaction.Relations
	calls, ids atomic.Int64
}

func (c *counted) Liked(ctx context.Context, actor int64, ids []int64) (map[int64]bool, error) {
	c.calls.Add(1)
	c.ids.Add(int64(len(ids)))
	return c.Relations.Liked(ctx, actor, ids)
}

type request struct {
	actor int64
	ids   []int64
	liked int
}

func workload(name string, n, seed int) []request {
	rng := rand.New(rand.NewSource(int64(seed)))
	out := make([]request, n)
	for i := range out {
		u := rng.Intn(users)
		r := request{actor: base + int64(u)}
		size, positive := 1, 0
		switch name {
		case "mixed":
			if i%10 < 8 {
				size = 20
				positive = 1
			} else if i%10 == 8 {
				positive = 1
			}
		case "list":
			size = 20
			positive = 1
		case "library":
			size = 20
			positive = 20
		case "single10":
			if i%10 == 0 {
				positive = 1
			}
		case "single50":
			if i%2 == 0 {
				positive = 1
			}
		case "single90":
			if i%10 != 0 {
				positive = 1
			}
		}
		r.liked = positive
		offset := rng.Intn(20000) + history
		for j := 0; j < size; j++ {
			ix := offset + j
			if j < positive {
				ix = j
				if positive == 1 {
					ix = rng.Intn(32)
					if name == "mixed" && rng.Intn(5) == 0 {
						ix = 32 + rng.Intn(history-32)
					}
				}
			}
			r.ids = append(r.ids, target(u, ix))
		}
		out[i] = r
	}
	return out
}
func trial(round int, k interaction.Kind, cap int, bytes int64, name string, n int) {
	requests := workload(name, n, round)
	c := &counted{Relations: pg.New(db)}
	if k == interaction.CommentLikes {
		c.Relations = pg.NewComments(db)
	}
	engine := interaction.Engine{DB: c, Online: state.State{Client: rd, Kind: k}}
	delays := make([]int64, n)
	var wg sync.WaitGroup
	sql("SELECT pg_stat_statements_reset()")
	before := cpu()
	start := time.Now()
	for w := 0; w < parallel; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < n; i += parallel {
				r := requests[i]
				t := time.Now()
				res, e := engine.States(ctx, r.actor, r.ids)
				check(e)
				delays[i] = time.Since(t).Microseconds()
				for j, id := range r.ids {
					if res[id] != (j < r.liked) {
						panic("incorrect state")
					}
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	used := cpu() - before
	var calls, hits, reads int64
	var ms float64
	check(db.Raw("SELECT COALESCE(sum(calls),0),COALESCE(sum(shared_blks_hit),0),COALESCE(sum(shared_blks_read),0),COALESCE(sum(total_exec_time),0) FROM pg_stat_statements WHERE query LIKE 'SELECT%FROM %_likes%WHERE%'").Row().Scan(&calls, &hits, &reads, &ms))
	if calls != c.calls.Load() {
		panic(fmt.Sprint("SQL call mismatch ", calls, " ", c.calls.Load()))
	}
	sort.Slice(delays, func(i, j int) bool { return delays[i] < delays[j] })
	fmt.Printf("%d,%s,%d,%d,%s,%d,%d,%d,%d,%d,%.3f,%d,%d,%.0f\n", round, k.String(), cap, bytes, name, n, calls, c.ids.Load(), hits, reads, ms, used, delays[n*95/100], float64(n)/elapsed.Seconds())
}
func main() {
	pass := os.Getenv("SECRET")
	if len(os.Args) < 4 || pass == "" || !strings.HasPrefix(os.Args[1], "127.0.0.1:") || !strings.HasPrefix(os.Args[2], "127.0.0.1:") {
		panic("use run.sh")
	}
	var e error
	db, e = gorm.Open(postgres.Open("postgres://postgres:"+pass+"@"+os.Args[2]+"/postgres?sslmode=disable"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	check(e)
	pool, e := db.DB()
	check(e)
	defer pool.Close()
	pool.SetMaxOpenConns(16)
	pool.SetMaxIdleConns(16)
	rd = redis.NewClient(&redis.Options{Addr: os.Args[1], Password: pass})
	defer rd.Close()
	size, e := rd.DBSize(ctx).Result()
	check(e)
	if size != 0 {
		panic("expected empty Redis")
	}
	initDB()
	fmt.Println("round,kind,cap,recent_bytes,scenario,n,sql,ids,hits,reads,exec_ms,cpu_us,p95_us,requests_sec")
	for _, k := range []interaction.Kind{interaction.VideoLikes, interaction.CommentLikes} {
		trial(0, k, 0, 0, "list", 1500)
		caps := []int{1000, 8, 0}
		names := []string{"list", "single10", "single50", "single90", "library"}
		if len(os.Args) > 4 && os.Args[4] == "mixed" {
			caps = []int{1000, 32, 8, 0}
			names = []string{"mixed"}
		}
		for round := 1; round <= 3; round++ {
			for i := range caps {
				cap := caps[(i+round)%len(caps)]
				size := seed(k, cap)
				for _, name := range names {
					trial(round, k, cap, size, name, 6000)
				}
			}
		}
	}
}
