package interaction

import (
	"context"
	"errors"
	"fmt"
	"frametide/internal/counter"
	"frametide/internal/platform/tracing"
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

var ErrProgressConflict = errors.New("progress CAS missed")

type phase int32

const (
	cleaning phase = iota
	ready
	applying
	reconciling
	paused
	fenced
)

func (p phase) String() string {
	return [...]string{"cleaning", "ready", "applying", "reconciling", "paused", "fenced"}[p]
}

// Only a changed owner is a fence. Neither a transport error nor a CAS miss
// proves that the old batch failed. Hold it until Position is conclusive.
type partition struct {
	p     Progress
	phase phase
	batch []Event
}

func (b *partition) reconcile(current Progress) phase {
	switch {
	case current.Fence != b.p.Fence:
		return fenced
	case current.Epoch != b.p.Epoch || current.PartitionID != b.p.PartitionID:
		return paused
	case current.Committed == b.p.Committed:
		return applying
	case current.Committed == b.batch[len(b.batch)-1].ID:
		return cleaning
	default:
		return paused
	}
}
func (b *partition) step(ctx context.Context, w Worker) (int, error) {
	switch b.phase {
	case cleaning:
		if err := w.Queue.Init(ctx, b.p); err != nil {
			return 0, err
		}
		if err := w.Queue.Cleanup(ctx, b.p); err != nil {
			return 0, err
		}
		b.phase = ready
	case ready:
		events, err := w.Queue.Read(ctx, b.p)
		if err != nil || len(events) == 0 {
			return 0, err
		}
		b.batch = events
		b.phase = applying
	case applying:
		ctx, span := tracing.Start(ctx, "likes.apply")
		defer span.End()
		snapshots, err := w.DB.Apply(ctx, b.p, b.batch)
		if err != nil {
			b.phase = reconciling
			return 0, err
		}
		if len(snapshots) > 0 && w.Cache != nil {
			if err = w.Cache.Publish(ctx, snapshots); err != nil {
				slog.Warn("like counts will refresh by TTL", "partition", b.p.PartitionID)
			}
		}
		return b.committed(), nil
	case reconciling:
		current, err := w.DB.Position(ctx, b.p.PartitionID)
		if err != nil {
			return 0, err
		}
		b.phase = b.reconcile(current)
		slog.Info("like progress confirmed", "partition", b.p.PartitionID, "decision", b.phase.String())
		if b.phase == cleaning {
			return b.committed(), nil
		}
	}
	return 0, nil
}
func (b *partition) committed() int {
	n := len(b.batch)
	b.p.Committed = b.batch[n-1].ID
	b.phase = cleaning
	b.batch = nil
	return n
}
func (w Worker) consume(ctx context.Context, p Progress, m *Meter) error {
	b := partition{p: p}
	var delay time.Duration
	backoff := 100 * time.Millisecond
	for ctx.Err() == nil {
		m.phase.Store(int32(b.phase))
		switch b.phase {
		case fenced:
			return fmt.Errorf("partition %d: %w", p.PartitionID, ErrFenced)
		case paused:
			slog.Error("like partition requires inspection", "partition", p.PartitionID, "cursor", b.p.Committed)
			<-ctx.Done()
			return nil
		}
		if delay > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
		work, cancel := context.WithTimeout(ctx, 10*time.Second)
		prior := b.phase
		n, err := b.step(work, w)
		cancel()
		delay = 0
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			slog.Warn("like step failed", "partition", p.PartitionID, "phase", prior.String(), "error", err)
			switch {
			case errors.Is(err, ErrGap):
				b.phase = paused
			case errors.Is(err, ErrFenced):
				b.phase = fenced
			default:
				delay = backoff
				backoff = min(5*time.Second, 2*backoff)
			}
			continue
		}
		if n > 0 {
			m.record(b.p.Committed, n)
			backoff = 100 * time.Millisecond
		}
		if prior == ready && b.phase == ready {
			delay = 100 * time.Millisecond
			backoff = 100 * time.Millisecond
		}
	}
	return nil
}
