package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"frametide/internal/auth"
	"frametide/internal/httpapi"
	"frametide/internal/platform/monitor"
	"frametide/internal/platform/snowflake"
	"frametide/internal/user"
	userpg "frametide/internal/user/postgres"
)

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// Run assembles the HTTP process. Only local Compose uses the shared development secret.
func Run() error {
	addr := env("FT_ADDR", "127.0.0.1:8080")
	node, err := strconv.ParseInt(env("FT_NODE_ID", "0"), 10, 64)
	if err != nil {
		return errors.New("invalid FT_NODE_ID")
	}
	ids, err := snowflake.New(node)
	if err != nil {
		return err
	}

	pgDSN, redisURL := os.Getenv("FT_POSTGRES_DSN"), os.Getenv("FT_REDIS_URL")
	if pw := os.Getenv("FT_DEV_PASSWORD"); pw != "" {
		if pgDSN == "" {
			pgDSN = "postgres://" + url.UserPassword("frametide", pw).String() + "@127.0.0.1:15432/frametide?sslmode=disable"
		}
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
	cfg, err := pgx.ParseConfig(pgDSN)
	if err != nil {
		return errors.New("invalid PostgreSQL configuration")
	}
	cfg.Tracer = metrics
	pool := stdlib.OpenDB(*cfg)
	defer pool.Close()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
		DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return errors.New("cannot initialize GORM")
	}
	pool.SetMaxOpenConns(16)
	pool.SetMaxIdleConns(4)
	pool.SetConnMaxLifetime(30 * time.Minute)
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

	users, err := user.NewService(userpg.NewRepository(db), ids)
	if err != nil {
		return err
	}
	sessions := auth.NewSessions(rdb, 7*24*time.Hour, 30*24*time.Hour)
	metrics.RegisterPools(pool, rdb)
	stop, err := serveDiagnostics(metrics, env("FT_METRICS_ADDR", "127.0.0.1:9091"), os.Getenv("FT_PPROF") == "1")
	if err != nil {
		return err
	}
	defer stop()
	api := httpapi.New(addr, users, sessions, metrics)
	slog.Info("starting FrameTide", "addr", addr, "node", node)
	api.Spin()
	return nil
}
