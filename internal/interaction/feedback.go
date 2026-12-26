package interaction

import (
	"context"
	"frametide/internal/interaction/pressure"
	"log/slog"
	"sync/atomic"
	"time"
)

// Counters are cumulative. A failed sampling round never loses a commit.
type Meter struct {
	value atomic.Pointer[reading]
	phase atomic.Int32
}
type reading struct {
	cursor string
	total  int64
}

func (m *Meter) record(cursor string, n int) {
	v := &reading{cursor: cursor, total: int64(n)}
	if old := m.value.Load(); old != nil {
		v.total += old.total
	}
	m.value.Store(v)
}

type Feedback struct {
	Progress
	Rate       int
	Phase      string
	Seq        int64
	Total      int64
	Controller pressure.Controller
}
type Reporter interface {
	Measure(context.Context, []Progress) ([]pressure.Sample, error)
	PublishPolicy(context.Context, []Feedback) error
}

func (w Worker) feedback(ctx context.Context, parts []Progress, meters []*Meter) error {
	period := w.Interval
	if period <= 0 {
		period = 500 * time.Millisecond
	}
	tick := time.NewTicker(period)
	defer tick.Stop()
	last := time.Now()
	policies := make([]Feedback, len(parts))
	for i, p := range parts {
		policies[i].Progress = p
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		now := time.Now()
		snapshot := make([]Progress, len(parts))
		totals := make([]int64, len(parts))
		for i, m := range meters {
			r := m.value.Load()
			snapshot[i] = parts[i]
			snapshot[i].Committed = r.cursor
			totals[i] = r.total
		}
		work, cancel := context.WithTimeout(ctx, period)
		samples, err := w.Queue.Measure(work, snapshot)
		if err == nil {
			for i, s := range samples {
				f := &policies[i]
				s.Elapsed = now.Sub(last)
				s.Committed = int(totals[i] - f.Total)
				f.Total = totals[i]
				f.Seq++
				f.Rate = f.Controller.Observe(s)
				phase := phase(meters[i].phase.Load())
				f.Phase = phase.String()
				if phase == paused {
					f.Rate = pressure.Stop
				}
			}
			last = now
			err = w.Queue.PublishPolicy(work, policies)
		}
		cancel()
		if err == ErrFenced {
			return err
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("like pressure sample failed", "error", err)
		}
	}
}
