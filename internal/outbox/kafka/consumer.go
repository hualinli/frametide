package kafka

import (
	"context"
	"errors"
	"frametide/internal/platform/tracing"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"frametide/internal/delivery"
	"frametide/internal/outbox"
)

type partition struct {
	topic string
	id    int32
}
type retry struct {
	offset   int64
	attempts int
	until    time.Time
}
type outcome struct {
	key          partition
	last, failed *kgo.Record
	attempts     int
	err          error
}

type Consumer struct {
	Group   string
	Archive delivery.Archive
	Handle  func(context.Context, []byte) error
}

func (c Consumer) process(ctx context.Context, k partition, rows []*kgo.Record, prev retry) outcome {
	result := outcome{key: k}
	work, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, r := range rows {
		n := 1
		if prev.offset == r.Offset {
			n += prev.attempts
		}
		err := work.Err()
		if err == nil {
			parent := work
			for _, h := range r.Headers {
				if h.Key == "traceparent" {
					parent = tracing.Parent(work, string(h.Value))
				}
			}
			spanctx, span := tracing.Start(parent, "kafka.consume "+r.Topic)
			err = c.Handle(spanctx, r.Value)
			span.End()
		}
		if reason := delivery.Reason(err, n); reason != "" {
			err = c.Archive.Save(work, c.Group, r, reason, n)
			if err == nil {
				slog.Warn("message archived", "group", c.Group, "partition", r.Partition, "offset", r.Offset, "reason", reason)
			}
		}
		if err != nil {
			result.failed = r
			result.err = err
			result.attempts = n
			break
		}
		result.last = r
	}
	return result
}

// Clients must disable auto-commit and block rebalances while a poll is owned.
// At most 64 records are in flight; all offset changes belong to the poller.
// A failed suffix is rewound before releasing the rebalance barrier.
func (c Consumer) Run(ctx context.Context, client *kgo.Client) error {
	defer client.AllowRebalance()
	retries := map[partition]retry{}
	for ctx.Err() == nil {
		var wake time.Time
		for k, v := range retries {
			if v.until.IsZero() {
				continue
			}
			if !time.Now().Before(v.until) {
				client.ResumeFetchPartitions(map[string][]int32{k.topic: {k.id}})
				v.until = time.Time{}
				retries[k] = v
			} else if wake.IsZero() || v.until.Before(wake) {
				wake = v.until
			}
		}
		poll, cancel := context.WithCancel(ctx)
		if !wake.IsZero() {
			cancel()
			poll, cancel = context.WithDeadline(ctx, wake)
		}
		fetched := client.PollRecords(poll, 64)
		cancel()
		if err := fetched.Err(); err != nil && !errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			if errors.Is(err, kgo.ErrClientClosed) {
				return err
			}
			slog.Warn("delivery poll failed", "group", c.Group, "error", err)
		}
		groups := map[partition][]*kgo.Record{}
		for _, r := range fetched.Records() {
			k := partition{r.Topic, r.Partition}
			groups[k] = append(groups[k], r)
		}
		done := make(chan outcome, len(groups))
		for k, rows := range groups {
			prev := retries[k]
			go func() { done <- c.process(ctx, k, rows, prev) }()
		}
		var ack []*kgo.Record
		rewind := map[string]map[int32]kgo.EpochOffset{}
		for range groups {
			res := <-done
			k := res.key
			if res.last != nil {
				ack = append(ack, res.last)
			}
			if r := res.failed; r != nil {
				if rewind[k.topic] == nil {
					rewind[k.topic] = map[int32]kgo.EpochOffset{}
				}
				rewind[k.topic][k.id] = kgo.EpochOffset{Epoch: r.LeaderEpoch, Offset: r.Offset}
				delay := outbox.Backoff(res.attempts)
				retries[k] = retry{r.Offset, res.attempts, time.Now().Add(delay)}
				client.PauseFetchPartitions(map[string][]int32{k.topic: {k.id}})
				slog.Warn("delivery partition deferred", "group", c.Group, "partition", k.id, "offset", r.Offset, "attempt", res.attempts, "error", res.err)
			} else {
				delete(retries, k)
			}
		}
		if len(ack) > 0 && ctx.Err() == nil {
			work, stop := context.WithTimeout(ctx, 5*time.Second)
			err := client.CommitRecords(work, ack...)
			stop()
			if err != nil {
				slog.Warn("offset may replay", "group", c.Group, "error", err)
			}
		}
		if len(rewind) > 0 {
			client.SetOffsets(rewind)
		}
		client.AllowRebalance()
	}
	return nil
}
