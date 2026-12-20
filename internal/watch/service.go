package watch

import (
	"context"
	"time"

	"frametide/internal/apperr"
)

type Publisher interface {
	Publish(context.Context, []Event) error
}
type HistoryItem struct {
	VideoID    int64
	PositionMS int64 `gorm:"column:position_ms"`
	ObservedAt time.Time
}
type Window struct {
	Minute      time.Time `json:"minute"`
	Source      string    `json:"source"`
	Impressions int64     `json:"impressions"`
	Starts      int64     `json:"starts"`
	Views       int64     `json:"views"`
	Completed   int64     `json:"completed"`
	Skips       int64     `json:"skips"`
	Replays     int64     `json:"replays"`
	WatchedMS   int64     `json:"watched_ms" gorm:"column:watched_ms"`
}
type Reader interface {
	Durations(context.Context, []int64) (map[int64]int64, error)
	History(context.Context, int64, time.Time, int64, int) ([]HistoryItem, error)
	Analytics(context.Context, int64, int64, time.Time) ([]Window, error)
}
type Service struct {
	DB   Reader
	Sink Publisher
}

func (s Service) Report(ctx context.Context, actor int64, input []Sample) (int, error) {
	if len(input) < 1 || len(input) > MaxBatch {
		return 0, apperr.InvalidWatch
	}
	now := time.Now().UTC()
	ids := make([]int64, len(input))
	for i, sample := range input {
		if !sample.Valid(now) || sample.Source == "following" && actor == 0 {
			return 0, apperr.InvalidWatch
		}
		ids[i] = sample.VideoID
	}
	durations, err := s.DB.Durations(ctx, ids)
	if err != nil {
		return 0, apperr.Unavailable
	}
	events := make([]Event, 0, len(input))
	for _, sample := range input {
		// A video can become private while the client is batching. Drop it
		// independently, without blocking valid samples in the same request.
		duration, ok := durations[sample.VideoID]
		if !ok {
			continue
		}
		e := Event{Sample: sample, Actor: actor, Duration: duration, Received: now.UnixMilli()}
		if !e.Valid() {
			return 0, apperr.InvalidWatch
		}
		events = append(events, e)
	}
	if err = s.Sink.Publish(ctx, events); err != nil {
		return 0, apperr.Unavailable
	}
	return len(events), nil
}
