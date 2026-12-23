package kafka

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// Retry the same record before polling again. Handlers must be replay-safe.
func Consume(ctx context.Context, client *kgo.Client, handle func(context.Context, []byte) error) error {
	for ctx.Err() == nil {
		fetched := client.PollRecords(ctx, 1)
		if ctx.Err() != nil {
			client.AllowRebalance()
			return nil
		}
		if err := fetched.Err(); err != nil {
			slog.Warn("outbox poll failed", "error", err)
			if errors.Is(err, kgo.ErrClientClosed) {
				return err
			}
		}
		for _, rec := range fetched.Records() {
			delay := 100 * time.Millisecond
			for ctx.Err() == nil {
				work, cancel := context.WithTimeout(ctx, 20*time.Second)
				err := handle(work, rec.Value)
				cancel()
				if err == nil {
					break
				}
				slog.Error("outbox delivery blocked", "partition", rec.Partition, "offset", rec.Offset, "error", err)
				select {
				case <-ctx.Done():
				case <-time.After(delay):
				}
				delay = min(5*time.Second, delay*2)
			}
			if ctx.Err() == nil {
				commit, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := client.CommitRecords(commit, rec)
				cancel()
				if err != nil {
					slog.Warn("outbox offset may replay", "error", err)
				}
			}
		}
		client.AllowRebalance()
	}
	return nil
}
