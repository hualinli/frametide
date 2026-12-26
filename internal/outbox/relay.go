package outbox

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"
)

type Failure struct {
	ID       int64
	Reason   string
	Attempts int
	Due      time.Time
	Dead     bool
}
type Result struct {
	Ack         []int64
	Failures    []Failure
	Unavailable error
}
type Store interface {
	Due(context.Context, string, int) ([]Event, error)
	Finish(context.Context, Result) error
}
type Publisher interface {
	Publish(context.Context, []Event) Result
}
type Relay struct {
	Store     Store
	Publisher Publisher
	Route     string
	Batch     int
	Poll      time.Duration
}

func (r Relay) Once(ctx context.Context) (int, error) {
	events, err := r.Store.Due(ctx, r.Route, r.Batch)
	if err != nil || len(events) == 0 {
		return 0, err
	}
	result := r.Publisher.Publish(ctx, events)
	// Transport-wide errors leave the unacknowledged rows untouched. No mass
	// retry updates while a broker is offline.
	if len(result.Failures) > 0 || len(result.Ack) > 0 {
		if err = r.Store.Finish(ctx, result); err != nil {
			return 0, err
		}
	}
	return len(result.Ack), result.Unavailable
}
func Backoff(attempt int) time.Duration {
	delay := 100 * time.Millisecond << min(max(0, attempt-1), 6)
	return delay/2 + rand.N(delay/2)
}
func (r Relay) Run(ctx context.Context) error {
	if r.Batch <= 0 || r.Poll <= 0 || r.Route == "" {
		return errors.New("invalid relay settings")
	}
	failures := 0
	var delay time.Duration
	for ctx.Err() == nil {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
		work, cancel := context.WithTimeout(ctx, 15*time.Second)
		probe := r
		if failures >= 3 {
			probe.Batch = 1
		}
		n, err := probe.Once(work)
		cancel()
		if err != nil {
			failures++
			delay = Backoff(failures)
			if ctx.Err() == nil {
				slog.Warn("outbox route backing off", "route", r.Route, "failures", failures, "delay", delay, "error", err)
			}
			continue
		}
		failures = 0
		delay = 0
		if n == 0 {
			delay = r.Poll
		}
	}
	return nil
}
