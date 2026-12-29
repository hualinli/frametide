package bootstrap

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"frametide/internal/auth"
	"frametide/internal/comment"
	commentpg "frametide/internal/comment/postgres"
	countcache "frametide/internal/counter/cache"
	"frametide/internal/delivery"
	"frametide/internal/feed"
	"frametide/internal/feed/inbox"
	feedpg "frametide/internal/feed/postgres"
	"frametide/internal/httpapi"
	"frametide/internal/httpapi/middleware"
	"frametide/internal/interaction"
	interactionpg "frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"frametide/internal/platform/admission"
	"frametide/internal/platform/mediajobs"
	"frametide/internal/platform/monitor"
	"frametide/internal/platform/objectstore"
	"frametide/internal/platform/probe"
	"frametide/internal/platform/ratelimit"
	"frametide/internal/platform/snowflake"
	"frametide/internal/social"
	"frametide/internal/social/followcache"
	socialpg "frametide/internal/social/postgres"
	"frametide/internal/upload"
	uploadpg "frametide/internal/upload/postgres"
	"frametide/internal/user"
	userpg "frametide/internal/user/postgres"
	"frametide/internal/video"
	videopg "frametide/internal/video/postgres"
	"frametide/internal/watch"
	watchpg "frametide/internal/watch/postgres"
)

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// Run assembles the HTTP process. Only local Compose uses the shared development secret.
func Run() error { return run(context.Background(), false, "") }

func RunMediaWorker(ctx context.Context) error { return run(ctx, true, "") }

func RunInteractionWorker(ctx context.Context, target string) error {
	if target != "comment" && target != "video" {
		return errors.New("target must be video or comment")
	}
	return run(ctx, false, target)
}
func run(lifetime context.Context, worker bool, project string) error {
	limits, err := loadLimits()
	if err != nil {
		return err
	}
	addr := env("FT_ADDR", "127.0.0.1:8080")
	node, err := strconv.ParseInt(env("FT_NODE_ID", "0"), 10, 64)
	if err != nil {
		return errors.New("invalid FT_NODE_ID")
	}
	if worker {
		apiNode := node
		node, err = strconv.ParseInt(env("FT_WORKER_NODE_ID", "1"), 10, 64)
		if err != nil || node == apiNode {
			return errors.New("worker needs a distinct snowflake node")
		}
	}
	ids, err := snowflake.New(node)
	if err != nil {
		return err
	}

	pgDSN, redisURL := databaseURL(), os.Getenv("FT_REDIS_URL")
	if pw := os.Getenv("FT_DEV_PASSWORD"); pw != "" {
		if redisURL == "" {
			redisURL = "redis://" + url.UserPassword("default", pw).String() + "@127.0.0.1:16379/0"
		}
	}
	if pgDSN == "" || redisURL == "" {
		return errors.New("configure FT_POSTGRES_DSN and FT_REDIS_URL or use make dev")
	}
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return errors.New("invalid FT_REDIS_URL")
	}
	opts.ContextTimeoutEnabled = true
	metrics := monitor.New()
	rdb := redis.NewClient(opts)
	rdb.AddHook(metrics)
	defer rdb.Close()
	role, budget := "API", 24
	if worker {
		role, budget = "MEDIA", 4
	} else if project != "" {
		role, budget = "LIKE", 12
	}
	db, pool, err := openDB(pgDSN, metrics, role, budget)
	if err != nil {
		return err
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.PingContext(ctx); err != nil {
		return errors.New("cannot reach PostgreSQL")
	}
	if _, err := pool.ExecContext(ctx, "SELECT id, username, password_hash FROM users LIMIT 0"); err != nil {
		return errors.New("users table unavailable; apply database migrations first")
	}
	if err := rdb.Ping(ctx).Err(); err != nil {
		return errors.New("cannot reach Redis")
	}

	if _, err := pool.ExecContext(ctx, "SELECT cover_due_at FROM videos LIMIT 0"); err != nil {
		return errors.New("media tables unavailable; run make migrate")
	}
	interval, err := setting("FT_LIKE_FEEDBACK_MS", 500, 1000)
	if err != nil || interval < 100 {
		return errors.New("FT_LIKE_FEEDBACK_MS must be 100..1000")
	}
	if project == "comment" {
		slog.Info("starting comment like worker", "partitions", interaction.Partitions)
		return (interaction.Worker{Interval: time.Duration(interval) * time.Millisecond, DB: interactionpg.NewComments(db), Queue: state.State{Client: rdb, Kind: interaction.CommentLikes}}).Run(lifetime)
	}
	if project == "video" {
		cache, err := cacheClient()
		if err != nil {
			return err
		}
		defer cache.Close()
		store := interactionpg.New(db)
		w := interaction.Worker{Interval: time.Duration(interval) * time.Millisecond, DB: store, Queue: state.State{Client: rdb}, Cache: countcache.Cache{Client: cache, DB: store}}
		slog.Info("starting interaction worker", "partitions", interaction.Partitions)
		return w.Run(lifetime)
	}
	setup, finish := context.WithTimeout(lifetime, 10*time.Second)
	objects, err := objectstore.New(setup, limits, env("FT_S3_ENDPOINT", "http://127.0.0.1:9000"), env("FT_S3_BUCKET", "frametide"), env("FT_S3_ACCESS_KEY", "frametide-local"), env("FT_S3_SECRET_KEY", os.Getenv("FT_DEV_PASSWORD")))
	finish()
	if err != nil {
		return err
	}
	jobs, err := mediajobs.New(strings.Split(env("FT_KAFKA_BROKERS", "127.0.0.1:9092"), ","), rdb, worker)
	if err != nil {
		return err
	}
	defer jobs.Close()
	uploads := upload.New(uploadpg.New(db), objects, jobs, ids, limits)
	videos := video.NewService(videopg.New(db), objects, ids, jobs, limits)
	if worker {
		done := make(chan struct{})
		go func() { defer close(done); videos.RunCovers(lifetime, probe.FFprobe{Limits: limits}) }()
		defer func() { <-done }()
		slog.Info("starting media worker")
		jobs.Run(lifetime, uploads, probe.FFprobe{Limits: limits}, delivery.Postgres{DB: db})
		return nil
	}
	cache, err := cacheClient()
	if err != nil {
		return err
	}
	defer cache.Close()
	users, err := user.NewService(userpg.NewRepository(db), ids)
	if err != nil {
		return err
	}
	sessions := auth.NewSessions(rdb, 7*24*time.Hour, 30*24*time.Hour)
	metrics.RegisterPools(pool, rdb, cache)
	stop, err := serveDiagnostics(metrics, env("FT_METRICS_ADDR", "127.0.0.1:9091"), os.Getenv("FT_PPROF") == "1")
	if err != nil {
		return err
	}
	defer stop()
	limit, err := strconv.ParseInt(env("FT_FOLLOW_LIMIT", "5000"), 10, 64)
	if err != nil || limit < 1 || limit > 100000 {
		return errors.New("FT_FOLLOW_LIMIT must be 1..100000")
	}
	enabled, err := strconv.ParseBool(env("FT_FOLLOW_CACHE", "true"))
	if err != nil {
		return errors.New("invalid FT_FOLLOW_CACHE")
	}
	if _, err := pool.ExecContext(lifetime, "SELECT follower_id,avatar_id,committed,aggregate_id,next_attempt_at FROM follows,profiles,like_progress,outbox_events,feed_pull_authors LIMIT 0"); err != nil {
		return errors.New("social tables unavailable; run make migrate")
	}
	store := socialpg.New(db)
	feedCfg, err := feedConfig()
	if err != nil {
		return err
	}
	boxes := inbox.Boxes{Client: cache, Config: feedCfg}
	feedStore := feedpg.New(db)
	following := feed.NewReader(feedStore, boxes, feedCfg)
	relationships := &social.Service{Store: store, Stats: store, Limit: limit, Inbox: boxes}
	if enabled {
		relationships.Cache = followcache.New(cache, store, metrics.Registry)
	}
	if _, err := pool.ExecContext(lifetime, "SELECT views FROM video_view_counts LIMIT 0"); err != nil {
		return errors.New("watch tables unavailable; run make migrate")
	}
	producer, err := watchProducer()
	if err != nil {
		return err
	}
	defer producer.Close()
	if _, err := pool.ExecContext(lifetime, "SELECT c.id,cc.n,p.target_type FROM comments c,comment_counts cc,like_progress p LIMIT 0"); err != nil {
		return errors.New("comment tables unavailable; run make migrate")
	}
	if err := state.CheckOperationSupport(lifetime, rdb); err != nil {
		return err
	}
	observe, stopObserve := context.WithCancel(lifetime)
	defer stopObserve()
	total, err := setting("FT_HTTP_MAX", 128, 10000)
	if err != nil {
		return err
	}
	heavy, err := setting("FT_HTTP_HEAVY", min(16, total), total)
	if err != nil {
		return err
	}
	sse, err := setting("FT_SSE_MAX", 128, 10000)
	if err != nil {
		return err
	}
	slow, err := setting("FT_STATE_SLOW_RATE", 100, 100000)
	if err != nil {
		return err
	}
	memory, err := admission.Watch(observe, rdb, metrics.Registry, slow)
	if err != nil {
		return err
	}
	guard := middleware.NewGuard(ratelimit.New(observe, rdb), memory, metrics.Registry, total, heavy, sse)
	guard.IPFactor, err = setting("FT_IP_RATE_FACTOR", 1, 100)
	if err != nil {
		return err
	}
	api := httpapi.New(addr, users, sessions, metrics, guard)
	comments := commentpg.New(db)
	commentLikes := interactionpg.NewComments(db)
	commentState := state.State{Client: rdb, Kind: interaction.CommentLikes}
	interactions := interactionpg.New(db)
	commentState.Observe(observe, commentLikes, metrics.Registry)
	videoState := state.State{Client: rdb}
	videoState.Observe(observe, interactions, metrics.Registry)
	view := comment.Discussion{DB: comments, Likes: interaction.Engine{DB: commentLikes, Online: commentState}}
	httpapi.RegisterComments(api, comment.Service{DB: comments, IDs: ids}, view, middleware.RequireSession(sessions, metrics))
	httpapi.RegisterWatch(api, watch.Service{DB: watchpg.New(db), Sink: watch.Kafka{Client: producer}}, videos, middleware.RequireSession(sessions, metrics), metrics.Registry)
	following.Observe = metrics.WatchFeed(observe, pool)
	interactive := interaction.Service{
		Favorites: interaction.Favorites{DB: interactions, IDs: ids},
		Likes:     interaction.Likes{DB: interactions, Online: videoState},
		Reader:    interactions, Counts: countcache.Cache{Client: cache, DB: interactions},
	}
	httpapi.RegisterInteractions(api, interactive, videos, middleware.RequireSession(sessions, metrics))
	httpapi.RegisterFeed(api, feed.Aggregator{Following: following, Videos: videos, People: relationships, Extras: feedStore, Likes: interactive}, middleware.RequireSession(sessions, metrics))
	httpapi.RegisterSocial(api, relationships, social.NewProfiles(store), middleware.RequireSession(sessions, metrics))
	httpapi.RegisterVideos(api, videos, middleware.RequireSession(sessions, metrics))
	httpapi.RegisterUploads(api, uploads, jobs, middleware.RequireSession(sessions, metrics))
	slog.Info("starting FrameTide", "addr", addr, "node", node)
	api.Spin()
	return nil
}

func databaseURL() string {
	if dsn := os.Getenv("FT_POSTGRES_DSN"); dsn != "" {
		return dsn
	}
	if pw := os.Getenv("FT_DEV_PASSWORD"); pw != "" {
		return "postgres://" + url.UserPassword("frametide", pw).String() + "@127.0.0.1:15432/frametide?sslmode=disable"
	}
	return ""
}
func openDB(pgDSN string, metrics *monitor.Metrics, role string, budget int) (*gorm.DB, *sql.DB, error) {
	if pgDSN == "" {
		return nil, nil, errors.New("missing FT_POSTGRES_DSN")
	}
	cfg, err := pgx.ParseConfig(pgDSN)
	if err != nil {
		return nil, nil, errors.New("invalid PostgreSQL configuration")
	}
	cfg.Tracer = metrics
	pool := stdlib.OpenDB(*cfg)

	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		pool.Close()
		return nil, nil, errors.New("cannot initialize GORM")
	}
	limit, err := setting("FT_DB_"+role+"_MAX", budget, 512)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	pool.SetMaxOpenConns(limit)
	pool.SetMaxIdleConns(min(limit, 4))
	pool.SetConnMaxLifetime(30 * time.Minute)
	return db, pool, nil
}
