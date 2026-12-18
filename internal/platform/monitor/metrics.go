// Package monitor owns one private Prometheus registry per process.
package monitor

import (
	"database/sql"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
)

type Metrics struct {
	Registry        *prometheus.Registry
	Requests        *prometheus.CounterVec
	InFlight        prometheus.Gauge
	HTTPDuration    *prometheus.HistogramVec
	SessionDuration *prometheus.HistogramVec
	sqlDuration     *prometheus.HistogramVec
	redisDuration   *prometheus.HistogramVec
}

func latency(name, help string, labels ...string) *prometheus.HistogramVec {
	return prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "frametide", Name: name, Help: help,
		Buckets: []float64{.0001, .00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
	}, labels)
}

func New() *Metrics {
	m := &Metrics{
		Registry: prometheus.NewRegistry(),
		Requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "frametide_http_requests_total", Help: "Completed Hertz requests by route template.",
		}, []string{"method", "route", "status"}),
		InFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "frametide_http_requests_in_flight", Help: "Requests inside the Hertz middleware chain.",
		}),
		HTTPDuration:    latency("http_request_duration_seconds", "Hertz middleware and handler duration.", "method", "route"),
		SessionDuration: latency("session_resolve_duration_seconds", "Protected route session checks, including renewal.", "result"),
		sqlDuration:     latency("postgres_query_duration_seconds", "PostgreSQL query time measured by pgx.", "result"),
		redisDuration:   latency("redis_command_duration_seconds", "Redis client command or pipeline duration.", "command", "result"),
	}
	m.Registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.Requests, m.InFlight, m.HTTPDuration, m.SessionDuration, m.sqlDuration, m.redisDuration)
	return m
}

func (m *Metrics) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{}))
	return mux
}

// Register pools once after startup. A scrape only reads local pool statistics.
func (m *Metrics) RegisterPools(db *sql.DB, rdb *redis.Client, caches ...*redis.Client) {
	m.Registry.MustRegister(collectors.NewDBStatsCollector(db, "frametide"))
	m.redisPool("frametide_redis_", rdb)
	for _, cache := range caches {
		m.redisPool("frametide_redis_cache_", cache)
	}
}
func (m *Metrics) redisPool(prefix string, rdb *redis.Client) {
	for state, get := range map[string]func(*redis.PoolStats) uint32{
		"idle":  func(s *redis.PoolStats) uint32 { return s.IdleConns },
		"total": func(s *redis.PoolStats) uint32 { return s.TotalConns },
	} {
		m.Registry.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: prefix + "pool_" + state + "_connections", Help: "Redis " + state + " connections.",
		}, func() float64 { return float64(get(rdb.PoolStats())) }))
	}
	m.Registry.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: prefix + "pool_timeouts_total", Help: "Redis connection pool wait timeouts.",
	}, func() float64 { return float64(rdb.PoolStats().Timeouts) }))
}
