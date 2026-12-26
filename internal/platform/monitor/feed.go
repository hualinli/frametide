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
	dead := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "frametide_dead_letters", Help: "Unresolved archives per source, capped at 10000."}, []string{"source"})
	retries := prometheus.NewGauge(prometheus.GaugeOpts{Name: "frametide_outbox_retries", Help: "Deferred events among first 10000 pending IDs."})
	m.Registry.MustRegister(reads, pending, age, sampled, dead, retries)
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
			var count, delayed, kafkaDLQ, outboxDLQ int
			var first sql.NullTime
			err := pool.QueryRowContext(work, `SELECT count(*),min(created_at),count(*) filter(where attempts>0),
 (select count(*) from (select 1 from kafka_dead_letters where status in ('pending','replaying') limit 10000) k),
 (select count(*) from (select 1 from outbox_dead_letters where status='pending' limit 10000) o) FROM
 (SELECT created_at,attempts FROM outbox_events ORDER BY id LIMIT 10000) sample`).Scan(&count, &first, &delayed, &kafkaDLQ, &outboxDLQ)
			cancel()
			if err != nil {
				continue
			}
			dead.WithLabelValues("kafka").Set(float64(kafkaDLQ))
			dead.WithLabelValues("outbox").Set(float64(outboxDLQ))
			retries.Set(float64(delayed))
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
