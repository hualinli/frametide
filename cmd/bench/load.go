package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"frametide/internal/auth"
	"frametide/internal/watch"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"io"
	"math/rand"
	"net/http"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"
)

type job struct {
	kind     string
	actor, v int
	when     time.Time
	cursor   string
}
type result struct {
	kind                 string
	status, code         int
	wait, service, total int64
}
type envelope struct {
	Code int
	Data struct {
		Items []struct{ ID string }
		Next  string `json:"next_cursor"`
		Asset struct{ ID string }
	}
}

var tokens []string
var client = http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConns: 512, MaxIdleConnsPerHost: 512}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func hit(j job) (result, envelope) {
	t := time.Now()
	v := strconv.FormatInt(id(j.v), 10)
	path := "/videos/" + v
	token := tokens[j.actor]
	method := "GET"
	var body any
	switch j.kind {
	case "me":
		path = "/users/me"
	case "latest", "following":
		path = "/feed/" + j.kind + "?limit=20&cursor=" + j.cursor
	case "play":
		method = "POST"
		path += "/playback"
	case "watch":
		path = "/playback/events"
		method = "POST"
		now := time.Now().UnixMilli()
		frame := int64(50)
		body = map[string]any{"samples": []watch.Sample{{SessionID: uuid.New(), VideoID: id(j.v), Source: "latest", Started: now - 4500, Observed: now, Seq: 1, Position: 3000, Watched: 3000, FirstFrame: &frame, Finished: true}}}
	case "detail":
	case "like":
		path += "/like"
		method = "PUT"
	case "comments":
		path += "/comments?sort=hot"
	case "comment_like":
		path += "/comments/" + strconv.FormatInt(id(j.v*4), 10) + "/like"
		method = "PUT"
	case "favorite":
		path += "/favorite"
		method = "PUT"
	case "profile", "follow":
		target := (j.v*7919 + 17) % len(tokens)
		if target == j.actor {
			target = (target + 1) % len(tokens)
		}
		path = fmt.Sprintf("/users/%d/%s", id(target), j.kind)
		if j.kind == "follow" {
			method = "PUT"
		}
	case "comment":
		path += "/comments"
		method = "POST"
		body = map[string]string{"body": "基准留言"}
	case "login":
		method = "POST"
		path = "/auth/login"
		token = ""
		body = map[string]string{"username": fmt.Sprintf("bench_%d", j.actor), "password": os.Getenv("FT_DEV_PASSWORD")}
	case "upload":
		method = "POST"
		path = "/media/uploads"
		body = map[string]any{"request_id": uuid.NewString(), "size": 1048576}
	default:
		panic("unknown scenario")
	}
	var raw []byte
	if body != nil {
		b, e := json.Marshal(body)
		check(e)
		raw = b
	}
	req, e := http.NewRequest(method, "http://127.0.0.1:28080/api/v1"+path, bytes.NewReader(raw))
	check(e)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Idempotency-Key", uuid.NewString())
	res, e := client.Do(req)
	var out envelope
	code := 0
	if e == nil {
		code = res.StatusCode
		if json.NewDecoder(res.Body).Decode(&out) != nil {
			code = 0
		}
		res.Body.Close()
	}
	if j.kind == "upload" && out.Data.Asset.ID != "" {
		del, _ := http.NewRequest("DELETE", "http://127.0.0.1:28080/api/v1/media/"+out.Data.Asset.ID, nil)
		del.Header.Set("Authorization", "Bearer "+token)
		if resp, e := client.Do(del); e == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode >= 400 {
				code = resp.StatusCode
			}
		} else {
			code = 0
		}
	}
	return result{j.kind, code, out.Code, t.Sub(j.when).Microseconds(), time.Since(t).Microseconds(), time.Since(j.when).Microseconds()}, out
}
func route(x int) string {
	for _, p := range []struct {
		name string
		n    int
	}{{"latest", 12}, {"following", 12}, {"play", 10}, {"watch", 25}, {"detail", 5}, {"like", 10}, {"comments", 8}, {"comment_like", 5}, {"favorite", 3}, {"follow", 2}, {"profile", 4}, {"comment", 2}, {"login", 1}, {"upload", 1}} {
		if x < p.n {
			return p.name
		}
		x -= p.n
	}
	panic(x)
}
func sessions() {
	opts, e := redis.ParseURL(os.Getenv("FT_REDIS_URL"))
	check(e)
	if opts.Addr != "127.0.0.1:26379" {
		panic("wrong state address")
	}
	r := redis.NewClient(opts)
	defer r.Close()
	svc := auth.NewSessions(r, 24*time.Hour, 48*time.Hour)
	var n int
	check(db.QueryRow(ctx, "select count(*) from users where username like 'bench\\_%'").Scan(&n))
	if n != 10000 && n != 100000 {
		panic("fixture missing")
	}
	tokens = make([]string, n)
	var wg sync.WaitGroup
	for w := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < n*4/10; i += 16 {
				key := fmt.Sprintf("bench:%s:%d", scale, i)
				tok, e := r.Get(ctx, key).Result()
				if e == redis.Nil {
					tok, e = svc.Create(ctx, id(i))
					check(e)
					check(r.Set(ctx, key, tok, 20*time.Hour).Err())
				}
				check(e)
				tokens[i] = tok
			}
		}()
	}
	wg.Wait()
}
func actor(rng *rand.Rand) int {
	x := rng.Intn(100)
	n := len(tokens) / 100
	switch {
	case x < 20:
		return 10 + rng.Intn(n-10)
	case x < 60:
		return n + rng.Intn(n*4)
	case x < 90:
		return 5*n + rng.Intn(10*n)
	default:
		return 15*n + rng.Intn(25*n)
	}
}
func load() {
	f := flag.NewFlagSet("run", flag.ExitOnError)
	mode := f.String("mode", "mix", "route or mix/behavior")
	qps := f.Int("qps", 100, "scheduled requests/s")
	seconds := f.Int("seconds", 30, "load duration")
	hot := f.Int("hot", 10, "traffic percent for rank zero")
	seed := f.Int64("seed", 42, "sequence seed")
	f.Parse(os.Args[2:])
	if *seconds <= 0 || *qps <= 0 || *qps > 50000 || *seconds > 3600 || *hot < 0 || *hot > 100 {
		panic("invalid load")
	}
	sessions()
	output := make(chan result, 2048)
	go func() {
		defer close(output)
		if *mode == "behavior" {
			behavior(*seconds, *qps, output)
			return
		}
		rng := rand.New(rand.NewSource(*seed))
		zip := rand.NewZipf(rng, 1.1, 10, uint64(len(tokens)*4-1))
		slots := make(chan struct{}, 256)
		var wg sync.WaitGroup
		start := time.Now()
		var seq []int
		for i := 0; i < *qps**seconds; i++ {
			if i%100 == 0 {
				seq = rng.Perm(100)
			}
			kind := *mode
			if kind == "mix" {
				kind = route(seq[i%100])
			}
			v := int(zip.Uint64())
			if rng.Intn(100) < *hot {
				v = 0
			}
			j := job{kind: kind, actor: actor(rng), v: v, when: start.Add(time.Duration(i) * time.Second / time.Duration(*qps))}
			time.Sleep(time.Until(j.when))
			select {
			case slots <- struct{}{}:
				wg.Add(1)
				go func() { defer wg.Done(); defer func() { <-slots }(); res, _ := hit(j); output <- res }()
			default:
				output <- result{kind: kind, status: -1}
			}
		}
		wg.Wait()
	}()
	report(output, *seconds)
}
func behavior(seconds, vu int, out chan<- result) {
	var wg sync.WaitGroup
	end := time.Now().Add(time.Duration(seconds) * time.Second)
	for i := 0; i < min(vu, 1000); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(i + 1)))
			user := actor(rng)
			tab := "latest"
			if i%2 == 1 {
				tab = "following"
			}
			cur := ""
			for time.Now().Before(end) {
				res, page := hit(job{kind: tab, actor: user, cursor: cur, when: time.Now()})
				out <- res
				cur = page.Data.Next
				if len(page.Data.Items) == 0 {
					time.Sleep(time.Second)
					continue
				}
				for _, item := range page.Data.Items {
					v, e := strconv.ParseInt(item.ID, 10, 64)
					check(e)
					if v < base || v >= base+int64(4*len(tokens)) {
						continue
					}
					for _, kind := range []string{"play", "watch", "like", "comments", "favorite", "follow"} {
						if time.Now().After(end) {
							return
						}
						if kind == "watch" {
							time.Sleep(time.Duration(300+rng.Intn(3000)) * time.Millisecond)
						} else if kind != "play" && rng.Intn(10) > 0 {
							continue
						}
						x, _ := hit(job{kind: kind, actor: user, v: int(v - base), when: time.Now()})
						out <- x
					}
				}
			}
		}()
	}
	wg.Wait()
}
func report(ch chan result, seconds int) {
	type stats struct {
		ok, reject, fail, drop int
		wait, service, all     []int64
	}
	m := map[string]*stats{}
	for r := range ch {
		for _, k := range []string{r.kind, "total"} {
			if m[k] == nil {
				m[k] = &stats{}
			}
			s := m[k]
			switch {
			case r.status == -1:
				s.drop++
			case r.status == 429 || r.status == 503:
				s.reject++
			case r.status < 200 || r.status >= 300 || r.code != 0:
				s.fail++
			default:
				s.ok++
				s.service = append(s.service, r.service)
				s.wait = append(s.wait, r.wait)
				s.all = append(s.all, r.total)
			}
		}
	}
	pct := func(v []int64, n int) float64 {
		if len(v) == 0 {
			return 0
		}
		sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
		return float64(v[(len(v)*n-1)/100]) / 1000
	}
	fmt.Println("route,seconds,ok,rejected,failed,dropped,wait99_ms,service99_ms,p50_ms,p95_ms,p99_ms")
	for k, s := range m {
		fmt.Printf("%s,%d,%d,%d,%d,%d,%.3f,%.3f,%.3f,%.3f,%.3f\n", k, seconds, s.ok, s.reject, s.fail, s.drop, pct(s.wait, 99), pct(s.service, 99), pct(s.all, 50), pct(s.all, 95), pct(s.all, 99))
	}
}
