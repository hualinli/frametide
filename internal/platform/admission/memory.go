// Package admission sheds work before shared resource exhaustion.
package admission

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
)

type Level int32

const (
	Normal Level = iota
	Warning
	High
	Critical
)

func next(old Level, ratio float64) Level {
	switch {
	case ratio >= .90 || old == Critical && ratio >= .80:
		return Critical
	case ratio >= .80 || old >= High && ratio >= .70:
		return High
	case ratio >= .70 || old >= Warning && ratio >= .65:
		return Warning
	default:
		return Normal
	}
}

type Memory struct {
	level atomic.Int32
	last  atomic.Int64
	slow  *rate.Limiter
}

func (m *Memory) Allow() bool {
	if time.Now().Unix()-m.last.Load() > 5 {
		return false
	}
	switch Level(m.level.Load()) {
	case Critical:
		return false
	case High:
		return m.slow.Allow()
	default:
		return true
	}
}
func ratio(raw string) (float64, error) {
	v := map[string]int64{}
	for _, line := range strings.Split(raw, "\r\n") {
		k, s, _ := strings.Cut(line, ":")
		if k == "used_memory" || k == "maxmemory" || k == "mem_not_counted_for_evict" {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return 0, err
			}
			v[k] = n
		}
	}
	if len(v) != 3 || v["maxmemory"] <= 0 {
		return 0, errors.New("State requires a positive maxmemory and INFO memory")
	}
	return float64(max(0, v["used_memory"]-v["mem_not_counted_for_evict"])) / float64(v["maxmemory"]), nil
}

func Watch(ctx context.Context, r *redis.Client, reg prometheus.Registerer, slow int) (*Memory, error) {
	m := &Memory{slow: rate.NewLimiter(rate.Limit(slow), max(1, slow/10))}
	gauge := func(name, help string) prometheus.Gauge {
		return prometheus.NewGauge(prometheus.GaugeOpts{Name: "frametide_state_" + name, Help: help})
	}
	utilization := gauge("memory_ratio", "State memory charged against maxmemory.")
	level := gauge("protection_level", "0 normal, 1 warning, 2 slowing, 3 critical.")
	stamp := gauge("memory_sample_timestamp_seconds", "Last successful State memory observation.")
	reg.MustRegister(utilization, level, stamp)
	sample := func() error {
		work, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		defer cancel()
		raw, err := r.Info(work, "memory").Result()
		if err != nil {
			return err
		}
		f, err := ratio(raw)
		if err != nil {
			return err
		}
		n := next(Level(m.level.Load()), f)
		m.level.Store(int32(n))
		m.last.Store(time.Now().Unix())
		utilization.Set(f)
		level.Set(float64(n))
		stamp.SetToCurrentTime()
		return nil
	}
	if err := sample(); err != nil {
		return nil, err
	}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				_ = sample()
			}
		}
	}()
	return m, nil
}
