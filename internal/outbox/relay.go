package outbox

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

type Store interface {
	Pending(context.Context, int) ([]Event, error)
	Confirm(context.Context, []int64) error
}
type Publisher interface {
	// Partial success returns acknowledged IDs even when another record failed.
	Publish(context.Context, []Event) ([]int64, error)
}
type Relay struct {
	Store     Store
	Publisher Publisher
	Batch     int
	Poll      time.Duration
}

func (r Relay) Once(ctx context.Context) (int, error) {
	events, err := r.Store.Pending(ctx, r.Batch)
	if err != nil || len(events) == 0 {
		return 0, err
	}
	ids, sendErr := r.Publisher.Publish(ctx, events)
	if len(ids) == 0 {
		return 0, sendErr
	}
	return len(ids), errors.Join(sendErr, r.Store.Confirm(ctx, ids))
}

func (r Relay) Run(ctx context.Context) error {
	if r.Batch <= 0 || r.Poll <= 0 {
		return errors.New("invalid relay settings")
	}
	delay := time.Duration(0)
	for ctx.Err() == nil {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
		work, cancel := context.WithTimeout(ctx, 15*time.Second)
		n, err := r.Once(work)
		cancel()
		switch {
		case err != nil:
			if ctx.Err() == nil {
				slog.Warn("outbox batch will retry", "acknowledged", n, "error", err)
			}
			delay = min(5*time.Second, max(250*time.Millisecond, 2*delay))
		case n == 0:
			delay = r.Poll
		default:
			delay = 0
		}
	}
	return nil
}
