package feed

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// Retry the same record before polling again. A failed offset commit may replay
// the entire fanout; inbox members retain the original publication timestamp.
func (d Distributor) Run(ctx context.Context, client *kgo.Client) error {
	for ctx.Err() == nil {
		fetched := client.PollRecords(ctx, 1)
		if ctx.Err() != nil {
			client.AllowRebalance()
			return nil
		}
		if err := fetched.Err(); err != nil {
			slog.Warn("feed poll failed", "error", err)
			if errors.Is(err, kgo.ErrClientClosed) {
				return err
			}
		}
		for _, rec := range fetched.Records() {
			delay := 100 * time.Millisecond
			for ctx.Err() == nil {
				work, cancel := context.WithTimeout(ctx, 20*time.Second)
				err := d.Distribute(work, rec.Value)
				cancel()
				if err == nil {
					break
				}
				slog.Error("feed delivery blocked", "partition", rec.Partition, "offset", rec.Offset, "error", err)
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
					slog.Warn("feed offset may replay", "error", err)
				}
			}
		}
		client.AllowRebalance()
	}
	return nil
}
