package main

import (
	"context"
	"encoding/json"
	"fmt"
	"frametide/internal/auth"
	"frametide/internal/counter/cache"
	"frametide/internal/interaction"
	ipg "frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"frametide/internal/media"
	"frametide/internal/social"
	"frametide/internal/social/followcache"
	spg "frametide/internal/social/postgres"
	"frametide/internal/video"
	vpg "frametide/internal/video/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var queries atomic.Int64

type tracer struct{}

func (tracer) TraceQueryStart(c context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	queries.Add(1)
	return c
}
func (tracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func cpu() float64 {
	var s syscall.Rusage
	must(syscall.Getrusage(syscall.RUSAGE_SELF, &s))
	return float64(s.Utime.Nano()+s.Stime.Nano()) / 1e6
}

var db *gorm.DB
var kv *redis.Client

const viewer = 1024

type meta struct {
	ID, AuthorID, Version, SourceID, CoverID int64
	Username, Title, Description             string
	Width, Height, Duration                  int
	Cover                                    string
}

const allowed = ` FROM videos v JOIN media_assets m ON v.source_media_id=m.id AND m.owner_id=v.author_id AND m.target_video_id=v.id
 WHERE v.status='published' AND v.visibility='public' AND v.moderation='normal'
 AND m.state='ready' AND m.kind='source' AND v.id IN ?`

type source struct {
	ID, AuthorID, SourceID int64
	Bucket, ObjectKey      string
}

func batch(ids []int64) []string {
	var mediaRows []source
	must(db.Raw("SELECT v.id,v.author_id,v.source_media_id AS source_id,m.bucket,m.object_key"+allowed, ids).Scan(&mediaRows).Error)
	return sign(mediaRows)
}
func sign(rows []source) []string {
	var out []string
	for _, r := range rows {
		a := media.Asset{Upload: media.Upload{ID: r.SourceID, OwnerID: r.AuthorID, TargetVideoID: r.ID, Kind: media.Source, Bucket: r.Bucket, ObjectKey: r.ObjectKey}, State: media.Ready}
		v := video.Video{ID: r.ID, AuthorID: r.AuthorID, SourceID: r.SourceID, Status: video.Published, Visibility: video.Public, Moderation: video.Normal}
		ensure(v.CanPlay(viewer, a))
		url, e := objects.GetURL(ctx, a)
		must(e)
		out = append(out, url)
	}
	return out
}
func metadata(ids []int64, mode string) []meta {
	var rows []meta
	if mode == "join" {
		must(db.Raw(`SELECT v.id,v.author_id,v.version,v.source_media_id AS source_id,v.generated_cover_media_id AS cover_id,u.username,v.title,v.description,m.width,m.height,m.duration_ms AS duration,c.object_key AS cover FROM videos v
 JOIN users u ON u.id=v.author_id JOIN media_assets c ON c.id=v.generated_cover_media_id AND c.target_video_id=v.id AND c.owner_id=v.author_id AND c.kind='generated_cover' AND c.state='ready'
 JOIN media_assets m ON m.id=v.source_media_id AND m.target_video_id=v.id AND m.owner_id=v.author_id AND m.kind='source' AND m.state='ready'
 WHERE v.id IN ? AND v.status='published' AND v.visibility='public' AND v.moderation='normal' ORDER BY v.first_public_at DESC,v.id DESC`, ids).Scan(&rows).Error)
	} else {
		var versions []struct {
			ID, Version int64
			Username    string
		}
		must(db.Raw(`SELECT v.id,v.version,u.username FROM videos v JOIN users u ON u.id=v.author_id WHERE v.id IN ? AND v.status='published' AND v.visibility='public' AND v.moderation='normal' ORDER BY v.first_public_at DESC,v.id DESC`, ids).Scan(&versions).Error)
		keys := []string{}
		for _, v := range versions {
			keys = append(keys, fmt.Sprintf("lab:meta:%d:%d", v.ID, v.Version))
		}
		data, e := kv.MGet(ctx, keys...).Result()
		must(e)
		for i, raw := range data {
			var v meta
			must(json.Unmarshal([]byte(raw.(string)), &v))
			ensure(v.ID == versions[i].ID && v.Version == versions[i].Version)
			v.Username = versions[i].Username
			rows = append(rows, v)
		}
	}
	return rows
}
func benchmark() {
	cfg, e := pgx.ParseConfig(os.Getenv("FT_POSTGRES_DSN"))
	must(e)
	cfg.Tracer = tracer{}
	pool := stdlib.OpenDB(*cfg)
	defer pool.Close()
	pool.SetMaxOpenConns(16)
	pool.SetMaxIdleConns(16)
	db, e = gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	must(e)
	client := func(s string) *redis.Client {
		opt, e := redis.ParseURL(os.Getenv(s))
		must(e)
		return redis.NewClient(opt)
	}
	kv = client("FT_REDIS_CACHE_URL")
	defer kv.Close()
	st := client("FT_REDIS_URL")
	defer st.Close()
	sessions := auth.NewSessions(st, time.Hour, 24*time.Hour)
	token, e := sessions.Create(ctx, viewer)
	must(e)
	store := vpg.New(db)
	videos := video.NewService(store, objects, nil, nil, media.Defaults())
	prof := spg.New(db)
	socialService := social.Service{Store: prof, Stats: prof, Cache: followcache.New(kv, prof, prometheus.NewRegistry())}
	istore := ipg.New(db)
	interactions := interaction.Service{Reader: istore, Counts: cache.Cache{Client: kv, DB: istore}, Likes: interaction.Likes{DB: istore, Online: state.State{Client: st}}}
	ensure(len(batch([]int64{1, 19998, 19999, 99999})) == 1)
	for _, id := range []int64{19998, 19999, 99999} {
		_, err := videos.Playback(ctx, viewer, id)
		ensure(err != nil)
	}
	// The same 20 public IDs, split by a varying page number, for all arms.
	pages := make([][]int64, 32)
	for i := range pages {
		for j := range 20 {
			pages[i] = append(pages[i], int64(1+i*20+j))
		}
		rows := metadata(pages[i], "join")
		ensure(len(rows) == 20)
		pipe := kv.Pipeline()
		for _, r := range rows {
			data, e := json.Marshal(r)
			must(e)
			pipe.Set(ctx, fmt.Sprintf("lab:meta:%d:%d", r.ID, r.Version), data, time.Hour)
		}
		_, e := pipe.Exec(ctx)
		must(e)
		a, _ := json.Marshal(rows)
		b, _ := json.Marshal(metadata(pages[i], "cache"))
		ensure(string(a) == string(b))
	}
	type page struct {
		Videos       []meta
		Users        []social.User
		Relations    map[int64]social.Relationship
		Interactions []interaction.Summary
		URLs         []string
	}
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		actor, err := sessions.Resolve(ctx, r.Header.Get("X-Session"))
		must(err)
		ensure(actor == viewer)
		m := r.URL.Path[1:]
		var index, idx int
		fmt.Sscanf(r.URL.RawQuery, "%d,%d", &index, &idx)
		ids := pages[index]
		write := func(x any) { must(json.NewEncoder(w).Encode(x)) }
		switch m {
		case "one":
			url, e := videos.Playback(ctx, actor, ids[idx])
			must(e)
			write(url)
			return
		case "oneLean":
			urls := batch(ids[idx : idx+1])
			ensure(len(urls) == 1)
			write(urls[0])
			return
		case "batch":
			urls := batch(ids[:idx])
			ensure(len(urls) == idx)
			write(urls)
			return
		case "join", "cache":
			write(metadata(ids, m))
			return
		}
		var p page
		authors := ids // fixture matches user ID to video ID for the first 640 works.
		loadPeople := func() error {
			u, e := prof.Users(ctx, authors)
			must(e)
			ensure(len(u) == 20)
			p.Users = u
			rel, e := socialService.Relations(ctx, actor, authors)
			must(e)
			p.Relations = rel
			return nil
		}
		loadStats := func() error {
			rows, e := interactions.Batch(ctx, actor, ids)
			must(e)
			ensure(len(rows) == 20)
			p.Interactions = rows
			return nil
		}
		if m == "people" {
			loadPeople()
			write(p)
			return
		}
		if m == "stats" {
			loadStats()
			write(p)
			return
		}
		rows, e := videos.List(ctx, actor, video.Filter{IDs: ids, Limit: 20})
		must(e)
		ensure(len(rows) == 20)
		for _, v := range rows {
			p.Videos = append(p.Videos, meta{v.ID, v.AuthorID, v.Version, v.SourceID, v.GeneratedID, v.Username, v.Title, v.Description, v.Source.Width, v.Source.Height, v.Source.DurationMS, v.CoverURL})
		}
		if m == "serial" {
			loadPeople()
			loadStats()
		}
		if m == "parallel" || m == "inline" {
			var g errgroup.Group
			g.Go(loadPeople)
			g.Go(loadStats)
			if m == "inline" {
				g.Go(func() error {
					for _, r := range rows[:idx] {
						ensure(r.CanPlay(actor, r.Source))
						u, e := objects.GetURL(ctx, r.Source)
						must(e)
						p.URLs = append(p.URLs, u)
					}
					return nil
				})
			}
			must(g.Wait())
		}
		write(p)
	}))
	defer server.Close()
	tr := &http.Transport{MaxIdleConnsPerHost: 100}
	defer tr.CloseIdleConnections()
	httpClient := http.Client{Transport: tr, Timeout: 10 * time.Second}
	run := func(mode string, width, index int) {
		get := func(m string, i int) error {
			if os.Args[1] == "rtt" {
				time.Sleep(40 * time.Millisecond)
			}
			req, e := http.NewRequest("GET", fmt.Sprintf("%s/%s?%d,%d", server.URL, m, index, i), nil)
			must(e)
			req.Header.Set("X-Session", token)
			res, e := httpClient.Do(req)
			must(e)
			ensure(res.StatusCode == 200)
			_, e = io.Copy(io.Discard, res.Body)
			must(e)
			must(res.Body.Close())
			if os.Args[1] == "rtt" {
				time.Sleep(40 * time.Millisecond)
			}
			return nil
		}
		switch mode {
		case "lean_grant":
			var g errgroup.Group
			for i := range width {
				g.Go(func() error { return get("oneLean", i) })
			}
			must(g.Wait())
		case "seq_grant", "parallel_grant":
			var g errgroup.Group
			for i := range width {
				if mode == "seq_grant" {
					get("one", i)
				} else {
					g.Go(func() error { return get("one", i) })
				}
			}
			must(g.Wait())
		case "split":
			get("videos", 0)
			var g errgroup.Group
			for _, path := range []string{"people", "stats"} {
				g.Go(func() error { return get(path, 0) })
			}
			must(g.Wait())
		case "feed_then_batch":
			get("parallel", 0)
			get("batch", width)
		default:
			get(mode, width)
		}
	}
	fmt.Println("round,clients,mode,width,ops_s,p50_ms,p95_ms,p99_ms,sql_per_op,http_per_op,process_cpu_ms_per_op,pool_wait_ms_per_op")
	concs := []int{1, 12}
	rounds := 3
	if os.Args[1] == "rtt" {
		concs = []int{8}
		rounds = 1
	}
	for _, clients := range concs {
		for round := range rounds {
			modes := strings.Fields("seq_grant parallel_grant batch split serial parallel feed_then_batch inline join cache")
			if os.Args[1] == "rtt" {
				modes = strings.Fields("split parallel feed_then_batch inline")
			}
			if os.Args[1] == "recheck" {
				modes = strings.Fields("lean_grant batch join cache")
			}
			for j := range modes {
				mode := modes[(j+round*3)%len(modes)]
				widths := []int{2}
				if j := strings.Index(mode, "grant"); j >= 0 || mode == "batch" {
					widths = []int{2, 5}
				}
				for _, width := range widths {
					warm := 32
					if os.Args[1] == "rtt" {
						warm = 2
					}
					for i := range warm {
						run(mode, width, i)
					}
					n := 96
					if clients == 12 {
						n = 240
					}
					if os.Args[1] == "rtt" {
						n = 64
					}
					if os.Args[1] == "recheck" {
						n = 480
					}
					times := make([]time.Duration, n)
					var wg sync.WaitGroup
					requests.Store(0)
					queries.Store(0)
					stats := pool.Stats()
					c0 := cpu()
					begin := time.Now()
					for w := range clients {
						wg.Add(1)
						go func() {
							defer wg.Done()
							for i := w; i < n; i += clients {
								t := time.Now()
								run(mode, width, i%32)
								times[i] = time.Since(t)
							}
						}()
					}
					wg.Wait()
					elapsed := time.Since(begin)
					cost := cpu() - c0
					sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
					den := float64(n)
					fmt.Printf("%d,%d,%s,%d,%.0f,%.3f,%.3f,%.3f,%.2f,%.2f,%.4f,%.4f\n", round+1, clients, mode, width, den/elapsed.Seconds(), float64(times[n/2])/1e6, float64(times[(n*95-1)/100])/1e6, float64(times[(n*99-1)/100])/1e6, float64(queries.Load())/den, float64(requests.Load())/den, cost/den, float64(pool.Stats().WaitDuration-stats.WaitDuration)/1e6/den)
				}
			}
		}
	}
}
