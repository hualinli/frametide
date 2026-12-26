package state

import (
	"context"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"frametide/internal/interaction"
)

type Positions interface {
	Positions(context.Context) ([]interaction.Progress, error)
}

// Sample from the API, so a dead worker cannot mask its own backlog.
// Never query Postgres or Redis on the Prometheus scrape path.
func (s *State) Observe(ctx context.Context, db Positions, reg prometheus.Registerer) {
	prefix := "frametide_like_"
	if s.Kind == interaction.CommentLikes {
		prefix = "frametide_comment_like_"
	}
	length := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: prefix + "stream_entries", Help: "Retained stream entries, including the committed anchor."}, []string{"partition"})
	lag := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: prefix + "oldest_seconds", Help: "Age of first entry after the sampled committed cursor."}, []string{"partition"})
	sampled := prometheus.NewGauge(prometheus.GaugeOpts{Name: prefix + "sample_timestamp_seconds", Help: "Last successful progress sample."})
	s.writes = prometheus.NewCounterVec(prometheus.CounterOpts{Name: prefix + "mutations_total", Help: "Lua mutation attempts including revision retries."}, []string{"partition", "result"})
	budget := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: prefix + "partition_rate", Help: "Admission per second, -1 unrestricted, 0 stopped."}, []string{"partition"})
	heartbeat := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: prefix + "feedback_timestamp_seconds", Help: "Redis time of last accepted feedback."}, []string{"partition"})
	phase := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: prefix + "recovery_phase", Help: "0 normal, 1 reconciling, 2 paused."}, []string{"partition"})
	reg.MustRegister(length, lag, sampled, s.writes, budget, heartbeat, phase)
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			work, stop := context.WithTimeout(ctx, 2*time.Second)
			if s.sample(work, db, length, lag, budget, heartbeat, phase) {
				sampled.SetToCurrentTime()
			}
			stop()
		}
	}()
}
func (s State) sample(ctx context.Context, db Positions, length, lag, budget, heartbeat, phase *prometheus.GaugeVec) bool {
	parts, err := db.Positions(ctx)
	if err != nil || len(parts) != interaction.Partitions {
		return false
	}
	policies := make([]*redis.SliceCmd, len(parts))
	size := make([]*redis.IntCmd, len(parts))
	head := make([]*redis.XMessageSliceCmd, len(parts))
	_, err = s.Client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, p := range parts {
			key := s.prefix(p.PartitionID) + "stream"
			policies[i] = pipe.HMGet(ctx, s.prefix(p.PartitionID)+"policy", "rate", "at", "phase")
			size[i] = pipe.XLen(ctx, key)
			head[i] = pipe.XRangeN(ctx, key, "("+p.Committed, "+", 1)
		}
		return nil
	})
	if err != nil {
		return false
	}
	for i, p := range parts {
		label := strconv.Itoa(p.PartitionID)
		values := policies[i].Val()
		rate, stamp := 0., 0.
		if val, ok := values[0].(string); ok {
			rate, _ = strconv.ParseFloat(val, 64)
		}
		if val, ok := values[1].(string); ok {
			stamp, _ = strconv.ParseFloat(val, 64)
		}
		var value float64
		switch values[2] {
		case "reconciling":
			value = 1
		case "paused":
			value = 2
		}
		phase.WithLabelValues(label).Set(value)
		budget.WithLabelValues(label).Set(rate)
		heartbeat.WithLabelValues(label).Set(stamp / 1000)
		length.WithLabelValues(label).Set(float64(size[i].Val()))
		age := 0.0
		if rows := head[i].Val(); len(rows) > 0 {
			e, err := s.parse(rows[0])
			if err != nil {
				return false
			}
			age = max(0, time.Since(e.At).Seconds())
		}
		lag.WithLabelValues(label).Set(age)
	}
	return true
}
