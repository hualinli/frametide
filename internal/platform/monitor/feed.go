package monitor

import (
	"context"
	"database/sql"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// The API observes pending events even while Relay is unavailable. Cap the
// sample so an extended broker outage cannot turn monitoring into a full scan.
func (m *Metrics) WatchFeed(ctx context.Context, pool *sql.DB) func(string) {
	reads := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "frametide_following_reads_total", Help: "Following timeline requests by selected path."}, []string{"path"})
	pending := prometheus.NewGauge(prometheus.GaugeOpts{Name: "frametide_outbox_pending", Help: "Pending events, capped at 10000."})
	age := prometheus.NewGauge(prometheus.GaugeOpts{Name: "frametide_outbox_oldest_seconds", Help: "Age of oldest event in the first 10000 pending IDs."})
	sampled := prometheus.NewGauge(prometheus.GaugeOpts{Name: "frametide_outbox_sample_timestamp_seconds", Help: "Last successful outbox sample."})
	m.Registry.MustRegister(reads, pending, age, sampled)
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			work, cancel := context.WithTimeout(ctx, time.Second)
			var count int
			var first sql.NullTime
			err := pool.QueryRowContext(work, `SELECT count(*),min(created_at) FROM
 (SELECT created_at FROM outbox_events ORDER BY id LIMIT 10000) sample`).Scan(&count, &first)
			cancel()
			if err != nil {
				continue
			}
			pending.Set(float64(count))
			seconds := 0.0
			if first.Valid {
				seconds = max(0, time.Since(first.Time).Seconds())
			}
			age.Set(seconds)
			sampled.SetToCurrentTime()
		}
	}()
	return func(path string) { reads.WithLabelValues(path).Inc() }
}
