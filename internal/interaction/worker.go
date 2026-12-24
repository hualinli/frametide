package interaction

import (
	"context"
	"errors"
	"fmt"
	"frametide/internal/counter"
	"log/slog"
	"time"
)

type Projection interface {
	Claim(context.Context) ([]Progress, error)
	Position(context.Context, int) (Progress, error)
	Apply(context.Context, Progress, []Event) ([]counter.Snapshot, error)
}
type Stream interface {
	Reporter
	Init(context.Context, Progress) error
	Read(context.Context, Progress) ([]Event, error)
	Cleanup(context.Context, Progress) error
}
type Publisher interface {
	Publish(context.Context, []counter.Snapshot) error
}
type Worker struct {
	DB       Projection
	Queue    Stream
	Cache    Publisher
	Interval time.Duration
}

func (w Worker) Run(ctx context.Context) error {
	parts, err := w.DB.Claim(ctx)
	if err != nil {
		return err
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, len(parts)+1)
	meters := make([]*Meter, len(parts))
	for i, p := range parts {
		m := &Meter{}
		m.record(p.Committed, 0)
		meters[i] = m
		go func() { done <- w.consume(life, p, m) }()
	}
	go func() { done <- w.feedback(life, parts, meters) }()
	var first error
	for range len(parts) + 1 {
		if e := <-done; e != nil && first == nil {
			first = e
			cancel()
		}
	}
	return first
}
func (w Worker) consume(ctx context.Context, p Progress, m *Meter) error {
	dirty := true
	retry := time.Duration(0)
	for ctx.Err() == nil {
		if retry > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(retry):
			}
		}
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		n, err := w.step(work, &p, &dirty)
		cancel()
		retry = 100 * time.Millisecond
		if err == nil {
			if n > 0 {
				m.record(p.Committed, n)
			}
			if n >= Batch {
				retry = 0
			}
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrFenced) {
			return fmt.Errorf("partition %d: %w", p.PartitionID, err)
		}
		slog.Error("like projection paused", "partition", p.PartitionID, "cursor", p.Committed, "error", err)
		// A commit can succeed even if the connection dies before its response.
		current, e := w.DB.Position(ctx, p.PartitionID)
		if e == nil {
			if p.Fence != current.Fence || p.Epoch != current.Epoch {
				return ErrFenced
			}
			p = current
			m.record(p.Committed, 0)
			dirty = true
		}
		retry = 2 * time.Second
	}
	return nil
}
func (w Worker) step(ctx context.Context, p *Progress, dirty *bool) (int, error) {
	if *dirty {
		if err := w.Queue.Init(ctx, *p); err != nil {
			return 0, err
		}
		if err := w.Queue.Cleanup(ctx, *p); err != nil {
			return 0, err
		}
		*dirty = false
	}
	events, err := w.Queue.Read(ctx, *p)
	if err != nil || len(events) == 0 {
		return 0, err
	}
	snapshots, err := w.DB.Apply(ctx, *p, events)
	if err != nil {
		return 0, err
	}
	p.Committed = events[len(events)-1].ID
	*dirty = true
	if len(snapshots) > 0 && w.Cache != nil {
		if err = w.Cache.Publish(ctx, snapshots); err != nil {
			slog.Warn("like counts will refresh by TTL", "partition", p.PartitionID)
		}
	}
	return len(events), nil
}
