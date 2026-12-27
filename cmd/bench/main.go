// Command bench operates exclusively on the local bench Compose fixtures.
package main

import (
	"context"
	"encoding/binary"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"time"

	"github.com/alexedwards/argon2id"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ctx = context.Background()
var db *pgx.Conn
var scale = os.Getenv("BENCH_SCALE")

const base = int64(94000000000000000)

func id(i int) int64 { return base + int64(i) }
func uid(i int) uuid.UUID {
	var v uuid.UUID
	binary.BigEndian.PutUint64(v[8:], uint64(id(i)))
	return v
}
func check(e error) {
	if e != nil {
		panic(e)
	}
}
func exec(q string, args ...any) { _, e := db.Exec(ctx, q, args...); check(e) }
func copyRows(table, cols string, n int, row func(int) []any) {
	start := time.Now()
	for lo := 0; lo < n; lo += 50000 {
		size := min(50000, n-lo)
		m, e := db.CopyFrom(ctx, pgx.Identifier{table}, strings.Fields(cols), pgx.CopyFromSlice(size, func(i int) ([]any, error) { return row(lo + i), nil }))
		check(e)
		if m != int64(size) {
			panic("short COPY")
		}
	}
	fmt.Printf("%s %d %.2fs\n", table, n, time.Since(start).Seconds())
}
func main() {
	if scale != "small" && scale != "medium" {
		panic("use make bench-*")
	}
	cfg, e := pgx.ParseConfig(os.Getenv("FT_POSTGRES_DSN"))
	check(e)
	if cfg.Host != "127.0.0.1" || cfg.Port != map[string]uint16{"small": 25432, "medium": 25433}[scale] || cfg.Database != "bench_"+scale {
		panic("not a bench fixture")
	}
	db, e = pgx.ConnectConfig(ctx, cfg)
	check(e)
	defer db.Close(ctx)
	if len(os.Args) < 2 {
		panic("missing action")
	}
	switch os.Args[1] {
	case "probe":
		probe()
	case "media":
		materialize()
	case "ranges":
		ranges()
	case "run":
		load()
	case "seed":
		seed()
	default:
		panic("unknown action")
	}
}
func seed() {
	f := flag.NewFlagSet("seed", flag.ExitOnError)
	seed := f.Int64("seed", 42, "random seed")
	day := f.String("as-of", "2026-12-20", "fixed dataset day UTC")
	f.Parse(os.Args[2:])
	now, e := time.Parse("2006-01-02", *day)
	check(e)
	rng := rand.New(rand.NewSource(*seed))
	n, edges := 10000, 200000
	if scale == "medium" {
		n, edges = 100000, 3000000
	}
	var exists bool
	check(db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users)").Scan(&exists))
	if exists {
		panic("nonempty fixture; inspect instead of reseeding")
	}
	fmt.Println(scale, *seed, *day)
	password, e := argon2id.CreateHash(os.Getenv("FT_DEV_PASSWORD"), &argon2id.Params{Memory: 19 * 1024, Iterations: 2, Parallelism: 1, SaltLength: 16, KeyLength: 32})
	check(e)
	past := now.AddDate(0, 0, -181)
	copyRows("users", "id username password_hash created_at", n, func(i int) []any { return []any{id(i), fmt.Sprintf("bench_%d", i), password, past} })
	copyRows("profiles", "user_id nickname bio updated_at", n, func(i int) []any { return []any{id(i), fmt.Sprintf("作者%d", i), "测试资料", past} })
	// Rank 0 is newest. All interactive history refers to an already published work.
	at := func(i int) time.Time {
		rank := int64(i % (4 * n))
		return now.Add(-time.Hour - time.Duration(179*86400*rank*rank/int64(4*n)/int64(4*n))*time.Second)
	}
	author := func(i int) int64 { return id((i*7919 + 17) % n) }
	copyRows("media_assets", "id owner_id upload_request_id kind target_video_id bucket object_key state state_version revision declared_bytes actual_bytes content_type etag width height duration_ms video_codec audio_codec created_at updated_at put_expires_at confirm_deadline verified_at attempts", 10*n, func(i int) []any {
		v := i / 2
		t := at(v)
		kind, typ, size := "source", "video/mp4", 1000000+v%3000
		var dur, vc, ac any = 15000, "h264", "aac"
		if i%2 == 1 {
			kind, typ, size, dur, vc, ac = "generated_cover", "image/jpeg", 12000, nil, nil, nil
		}
		return []any{id(i), author(v), uid(i), kind, id(v), "frametide", fmt.Sprintf("synthetic/%d", i), "ready", 3, 3, size, size, typ, "bench", 720, 1280, dur, vc, ac, t.Add(-time.Minute), t, t.Add(time.Minute), t.Add(time.Minute), t, 0}
	})
	copyRows("videos", "id author_id source_media_id generated_cover_media_id title description status visibility moderation version created_at updated_at published_at first_public_at deleted_at", 5*n, func(i int) []any {
		t := at(i)
		st, vis, mod := "published", "public", "normal"
		var pub, first, del, src, cover any = t, t, nil, id(2 * i), id(2*i + 1)
		switch {
		case i >= 49*n/10:
			mod = "removed"
		case i >= 465*n/100:
			st, del, src, cover = "deleted", now, nil, nil
		case i >= 44*n/10:
			st, vis, pub, first = "draft", "private", nil, nil
		case i >= 4*n:
			vis, first = "private", nil
		}
		return []any{id(i), author(i), src, cover, fmt.Sprintf("短片 %d", i), "基准元数据", st, vis, mod, 2, t, t, pub, first, del}
	})
	exec("UPDATE media_assets m SET state='deleted',deleted_at=$1,updated_at=$1 FROM videos v WHERE v.id=m.target_video_id AND v.status='deleted'", now)
	// Exact edge budget with boundary accounts and weighted head authors.
	degrees := make([]int, n)
	copy(degrees, []int{0, 1, 99, 100, 101, 500, 1000, 4999, 5000})
	for _, v := range degrees {
		edges -= v
	}
	for i := 9; i < n; i++ {
		d := edges / (n - i)
		if i < n/20 {
			d = 150
		}
		degrees[i] = d
		edges -= d
	}
	if edges != 0 {
		panic("edge budget")
	}
	var graph [][2]int32
	fans := make([]int, n)
	for u, d := range degrees {
		seen := map[int]bool{u: true}
		add := func(v int) {
			if len(seen) <= d && !seen[v] {
				seen[v] = true
				graph = append(graph, [2]int32{int32(u), int32(v)})
				fans[v]++
			}
		}
		if u < n*9/10+1 {
			add(0)
		}
		if n > 10000 {
			for v := 1; v <= 4; v++ {
				if u >= 9 && fans[v] < 9997+v {
					add(v)
				}
			}
		}
		for len(seen) <= d {
			x := rng.Float64()
			add(5 + int(x*x*float64(n-5)))
		}
	}
	copyRows("follows", "follower_id followee_id created_at", len(graph), func(i int) []any { return []any{id(int(graph[i][0])), id(int(graph[i][1])), now} })
	exec("INSERT INTO feed_pull_authors SELECT followee_id,$1 FROM follows GROUP BY followee_id HAVING count(*)>=10000", now)
	zip := rand.NewZipf(rng, 1.12, 10, uint64(4*n-1))
	pairs := func(table, col string, per int, draw func() int) {
		seen := map[int]bool{}
		copyRows(table, "user_id "+col+" created_at", n*per, func(i int) []any {
			if i%per == 0 {
				clear(seen)
			}
			v := draw()
			for seen[v] {
				v = draw()
			}
			seen[v] = true
			return []any{id(i / per), id(v), now.Add(-time.Duration(i%per) * time.Second)}
		})
	}
	pairs("video_likes", "video_id", 50, func() int { return int(zip.Uint64()) })
	pairs("video_favorites", "video_id", 10, func() int { return int(zip.Uint64()) })
	roots := make([]int, 5*n)
	for i := range roots {
		roots[i] = int(zip.Uint64())
		if i < 4*n {
			roots[i] = i
		}
	}
	copyRows("comments", "id video_id author_id request_id root_id parent_id body likes created_at", 20*n, func(i int) []any {
		var root, parent any
		if i%4 != 0 {
			root = id(i - i%4)
			parent = root
			if i%4 == 3 {
				parent = id(i - 1)
			}
		}
		return []any{id(i), id(roots[i/4]), id(rng.Intn(n)), uid(i), root, parent, "基准评论", 0, now.Add(-time.Duration(3-i%4) * time.Second)}
	})
	hot := rand.NewZipf(rng, 1.12, 10, uint64(20*n-1))
	pairs("comment_likes", "comment_id", 30, func() int { return int(hot.Uint64()) })
	copyRows("watch_sessions", "session_id viewer_id video_id source started_at observed_at seq position_ms watched_ms first_frame_ms completions replays finished qualified", 100*n, func(i int) []any {
		u, j := i/100, i%100
		var actor any
		v := 0
		if j < 30 {
			actor = id(u)
			v = (u*97 + j) % (4 * n)
		} else {
			v = int(zip.Uint64())
		}
		t := now.Add(-time.Duration(j) * time.Second)
		return []any{uid(i), actor, id(v), "latest", t.Add(-4 * time.Second), t, 2, 3000, 3000, 50, 0, 0, true, true}
	})
	exec("SET work_mem='96MB';SET max_parallel_workers_per_gather=1")
	exec("INSERT INTO watch_history SELECT viewer_id,video_id,session_id,observed_at,position_ms,seq FROM watch_sessions WHERE viewer_id IS NOT NULL")
	exec("INSERT INTO video_view_counts SELECT video_id,count(*) FROM watch_sessions GROUP BY video_id")
	exec("INSERT INTO watch_minutes SELECT date_trunc('minute',started_at),video_id,source,count(*),count(*),count(*),0,0,0,sum(watched_ms) FROM watch_sessions GROUP BY 1,2,3")
	exec("ANALYZE")
	fmt.Println("history and playback aggregates ready")
}
