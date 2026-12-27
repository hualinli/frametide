package watch

import (
	"context"
	"encoding/json"
	"errors"
	"frametide/internal/delivery"
	"frametide/internal/platform/tracing"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

type Kafka struct {
	Client  *kgo.Client
	Archive delivery.Archive
}

// Results can be partially acknowledged. A retry uses the original session and sequence.
func (k Kafka) Publish(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	records := make([]*kgo.Record, 0, len(events))
	for _, event := range events {
		data, e := json.Marshal(event)
		if e != nil {
			return e
		}
		record := &kgo.Record{Topic: Topic, Key: []byte(event.SessionID.String()), Value: data}
		if h := tracing.Header(ctx); h != "" {
			record.Headers = []kgo.RecordHeader{{Key: "traceparent", Value: []byte(h)}}
		}
		records = append(records, record)
	}
	return k.Client.ProduceSync(ctx, records...).FirstErr()
}

type Projection interface {
	Apply(context.Context, []Event) error
}

// Apply halves in original order. Earlier successful halves are safe to
// replay on retry because the projection persists cumulative sequence numbers.
func (k Kafka) project(ctx context.Context, store Projection, events []Event, records []*kgo.Record) error {
	if len(events) == 0 {
		return nil
	}
	err := store.Apply(ctx, events)
	var bad delivery.Invalid
	var record delivery.RecordError
	if !errors.As(err, &bad) && !errors.As(err, &record) {
		return err
	}
	if len(events) == 1 {
		if bad == "" {
			return err
		}
		return k.Archive.Save(ctx, "frametide-watch-v1", records[0], string(bad), 1)
	}
	mid := len(events) / 2
	if err = k.project(ctx, store, events[:mid], records[:mid]); err != nil {
		return err
	}
	return k.project(ctx, store, events[mid:], records[mid:])
}
func (k Kafka) Run(ctx context.Context, store Projection) error {
	defer k.Client.AllowRebalance()
	for ctx.Err() == nil {
		fetch := k.Client.PollRecords(ctx, 500)
		if ctx.Err() != nil {
			return nil
		}
		if err := fetch.Err(); err != nil {
			if errors.Is(err, kgo.ErrClientClosed) {
				return err
			}
			slog.Warn("watch fetch retry", "error", err)
		}
		records := fetch.Records()
		if len(records) == 0 {
			k.Client.AllowRebalance()
			continue
		}
		events := make([]Event, 0, len(records))
		valid := make([]*kgo.Record, 0, len(records))
		for _, r := range records {
			var event Event
			if json.Unmarshal(r.Value, &event) != nil || !event.Valid() || event.SessionID.String() != string(r.Key) {
				if delivery.Quarantine(ctx, k.Archive, "frametide-watch-v1", r, "invalid_watch_snapshot") != nil {
					return nil
				}
				continue
			}
			events = append(events, event)
			valid = append(valid, r)
		}
		// Don't poll past an uncommitted batch. Offset failures can replay the
		// transaction safely because Apply compares session sequence numbers.
		for delay := 100 * time.Millisecond; ctx.Err() == nil; delay = min(delay*2, 5*time.Second) {
			work, cancel := context.WithTimeout(ctx, 10*time.Second)
			var links []trace.Link
			for _, r := range valid {
				for _, h := range r.Headers {
					if h.Key == "traceparent" {
						sc := trace.SpanContextFromContext(tracing.Parent(work, string(h.Value)))
						if sc.IsValid() {
							links = append(links, trace.Link{SpanContext: sc})
						}
					}
				}
			}
			spanCtx, span := otel.Tracer("frametide").Start(work, "watch.project", trace.WithLinks(links...))
			err := k.project(spanCtx, store, events, valid)
			span.End()
			cancel()
			if err == nil {
				break
			}
			slog.Warn("watch batch will retry", "events", len(events), "error", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		commit, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := k.Client.CommitRecords(commit, records...)
		cancel()
		if err != nil {
			slog.Warn("watch batch may replay", "error", err)
		}
		k.Client.AllowRebalance()
	}
	return nil
}
