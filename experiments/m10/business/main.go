// Run only against disposable fixtures with two local APIs and both like workers.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"frametide/internal/interaction"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

var ctx = context.Background()
var client = http.Client{Timeout: 6 * time.Second}
var urls []string
var db *pgx.Conn
var r *redis.Client
var video, hot, cold int64
var users [14]string

type item struct {
	phase, route string
	us           int64
	status       int
	changed      bool
}

var mu sync.Mutex
var results []item

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func request(node int, token, method, path, body, phase, label string) string {
	req, err := http.NewRequest(method, urls[node]+"/api/v1"+path, bytes.NewBufferString(body))
	must(err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.NewString())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	start := time.Now()
	res, e := client.Do(req)
	must(e)
	defer res.Body.Close()
	var out struct {
		Code int
		Data struct {
			Token, ID string
			Changed   bool
			User      struct{ ID string }
		}
	}
	must(json.NewDecoder(res.Body).Decode(&out))
	status := res.StatusCode
	switch status {
	case 200, 201:
		if out.Code != 0 {
			panic(out.Code)
		}
	case 429, 503:
		if phase == "" || res.Header.Get("Retry-After") == "" {
			panic(fmt.Sprintf("unexpected %d %d %s", status, out.Code, path))
		}
	default:
		panic(fmt.Sprintf("%d %d %s", status, out.Code, path))
	}
	if phase != "" {
		mu.Lock()
		results = append(results, item{phase, label, time.Since(start).Microseconds(), status, out.Data.Changed})
		mu.Unlock()
	}
	if out.Data.Token != "" {
		return out.Data.Token
	}
	if out.Data.User.ID != "" {
		return out.Data.User.ID
	}
	return out.Data.ID
}
func seed() {
	for i := range users {
		body := fmt.Sprintf(`{"username":"test_%s","password":"%s"}`, uuid.NewString()[:12], uuid.NewString())
		body = strings.ReplaceAll(body, "-", "_")
		id := request(i%2, "", "POST", "/auth/register", body, "", "")
		users[i] = request(i%2, "", "POST", "/auth/login", body, "", "")
		if i == 0 {
			var e error
			video, e = strconv.ParseInt(id, 10, 64)
			must(e)
		}
	}
	_, e := db.Exec(ctx, `WITH added AS (
 INSERT INTO videos(id,author_id,title,description,status,visibility,moderation,version,created_at,updated_at,published_at,first_public_at)
 VALUES($1,$1,'m10','','published','public','normal',1,now(),now(),now(),now()) RETURNING author_id)
 INSERT INTO user_counts(user_id,following,public_videos,received_likes) SELECT author_id,0,1,0 FROM added
 ON CONFLICT(user_id) DO UPDATE SET public_videos=user_counts.public_videos+1`, video)
	must(e)
	for i := 0; i < 20 && cold == 0; i++ {
		raw := request(i%2, users[i%12], "POST", fmt.Sprintf("/videos/%d/comments", video), `{"body":"fixture"}`, "", "")
		id, e := strconv.ParseInt(raw, 10, 64)
		must(e)
		if hot == 0 {
			hot = id
		} else if interaction.Partition(id) != interaction.Partition(hot) {
			cold = id
		}
	}
	if cold == 0 {
		panic("missing control partition")
	}
}
func hideFixture() {
	if video == 0 {
		return
	}
	_, e := db.Exec(ctx, `WITH hidden AS (
 UPDATE videos SET visibility='private' WHERE id=$1 AND author_id=$1 AND title='m10'
 AND source_media_id IS NULL AND visibility='public' RETURNING author_id
 ) UPDATE user_counts SET public_videos=public_videos-1 FROM hidden WHERE user_id=hidden.author_id`, video)
	must(e)
}
func traffic() {
	prefix := fmt.Sprintf("/videos/%d", video)
	for i := range 20 {
		request(i%2, users[13], "POST", prefix+"/comments", `{"body":"quota"}`, "burst", "comment")
	}
	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	start := time.Now()
	run(func() {
		for i := range 600 {
			time.Sleep(time.Until(start.Add(time.Duration(i) * 10 * time.Millisecond)))
			request(0, users[12], []string{"PUT", "DELETE"}[i%2], prefix+"/like", "", "flood", "video")
		}
	})
	run(func() {
		for i := range 240 {
			time.Sleep(time.Until(start.Add(time.Duration(i) * 25 * time.Millisecond)))
			request(0, users[13], "GET", "/users/me", "", "flood", "profile")
		}
	})
	wg.Wait()
	start = time.Now()
	run(func() {
		for i := 0; i <= 10; i++ {
			tx, e := db.Begin(ctx)
			must(e)
			_, e = tx.Exec(ctx, "SELECT id FROM comments WHERE id=$1 FOR UPDATE", hot)
			must(e)
			if i == 10 {
				time.Sleep(5 * time.Second)
			} else {
				time.Sleep(850 * time.Millisecond)
			}
			must(tx.Commit(ctx))
			time.Sleep(10 * time.Millisecond)
		}
	})
	for i := range 12 {
		run(func() {
			for j := range 230 {
				time.Sleep(time.Until(start.Add(time.Duration(j) * 100 * time.Millisecond)))
				phase := "slow"
				if j >= 86 {
					phase = "stalled"
				}
				if j >= 136 {
					phase = "recover"
				}
				id, label := hot, "hot"
				if i >= 10 {
					id, label = cold, "cold"
				}
				request(i%2, users[i], []string{"PUT", "DELETE"}[j%2], fmt.Sprintf("%s/comments/%d/like", prefix, id), "", phase, label)
			}
		})
	}
	run(func() {
		key := fmt.Sprintf("ft:comment-like:{%d}:e1:", interaction.Partition(hot))
		fmt.Fprintln(os.Stderr, "ms,rate,retained")
		for j := range 92 {
			time.Sleep(time.Until(start.Add(time.Duration(j) * 250 * time.Millisecond)))
			v, e := r.HGet(ctx, key+"policy", "rate").Result()
			if e == redis.Nil {
				v = "na"
			} else {
				must(e)
			}
			n, e := r.XLen(ctx, key+"stream").Result()
			must(e)
			fmt.Fprintf(os.Stderr, "%d,%s,%d\n", time.Since(start).Milliseconds(), v, n)
		}
	})
	wg.Wait()
}
func audit() {
	deadline := time.Now().Add(15 * time.Second)
	for {
		drained := true
		for _, prefix := range []string{"ft:like:", "ft:comment-like:"} {
			for p := range 16 {
				n, e := r.XLen(ctx, fmt.Sprintf("%s{%d}:e1:stream", prefix, p)).Result()
				must(e)
				if n > 1 {
					drained = false
				}
			}
		}
		if drained {
			break
		}
		if time.Now().After(deadline) {
			panic("not drained")
		}
		time.Sleep(time.Millisecond * 100)
	}
	var bad int
	must(db.QueryRow(ctx, `SELECT count(*) FROM comments c WHERE c.video_id=$1 AND c.likes<>(SELECT count(*) FROM comment_likes WHERE comment_id=c.id)`, video).Scan(&bad))
	if bad != 0 {
		panic("comments drift")
	}
	must(db.QueryRow(ctx, `SELECT count(*) FROM videos v LEFT JOIN video_like_counts l ON l.video_id=v.id WHERE v.id=$1 AND coalesce(l.n,0)<>(SELECT count(*) FROM video_likes WHERE video_id=v.id)`, video).Scan(&bad))
	if bad != 0 {
		panic("video drift")
	}
}
func main() {
	if os.Getenv("FT_DISPOSABLE") != "yes" {
		panic("use isolated fixtures only")
	}
	urls = strings.Split(os.Getenv("FT_TEST_APIS"), ",")
	if len(urls) != 2 {
		panic("need two APIs")
	}
	for _, url := range urls {
		if !strings.HasPrefix(url, "http://127.0.0.1:") {
			panic("local only")
		}
	}
	cfg, e := pgx.ParseConfig(os.Getenv("FT_POSTGRES_DSN"))
	must(e)
	opt, e := redis.ParseURL(os.Getenv("FT_REDIS_URL"))
	must(e)
	if cfg.Host != "127.0.0.1" || !strings.HasPrefix(opt.Addr, "127.0.0.1:") {
		panic("local only")
	}
	db, e = pgx.ConnectConfig(ctx, cfg)
	must(e)
	defer db.Close(ctx)
	r = redis.NewClient(opt)
	defer r.Close()
	defer hideFixture()
	seed()
	traffic()
	audit()
	fmt.Println("phase,route,requests,ok,429,503,changes,success_p95_ms,success_p99_ms")
	groups := map[string][]item{}
	var keys []string
	for _, v := range results {
		k := v.phase + "," + v.route
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], v)
	}
	sort.Strings(keys)
	for _, k := range keys {
		g := groups[k]
		var lat []int64
		var quota, busy, changed int
		for _, v := range g {
			switch v.status {
			case 429:
				quota++
			case 503:
				busy++
			default:
				lat = append(lat, v.us)
			}
			if v.changed {
				changed++
			}
		}
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		p := func(n int) float64 {
			if len(lat) == 0 {
				return 0
			}
			return float64(lat[(len(lat)*n-1)/100]) / 1000
		}
		fmt.Printf("%s,%d,%d,%d,%d,%d,%.3f,%.3f\n", k, len(g), len(lat), quota, busy, changed, p(95), p(99))
	}
}
