package feed

import (
	"context"
	"log/slog"
	"time"
)

type Timeline interface {
	Following(context.Context, int64) (int64, error)
	Pull(context.Context, int64, Position, int) ([]Position, error)
	Merge(context.Context, int64, Position, int, []int64) ([]Position, error)
	Snapshot(context.Context, int64, int) ([]Position, error)
}
type Inbox interface {
	Read(context.Context, int64, Position, int) ([]Position, bool, error)
	Begin(context.Context, int64) (string, error)
	Finish(context.Context, int64, string, []Position) error
}
type Reader struct {
	db     Timeline
	boxes  Inbox
	cfg    Config
	builds chan struct{}
	// Observe is set at startup; labels are bounded and never contain user IDs.
	Observe func(string)
}

func NewReader(db Timeline, boxes Inbox, cfg Config) *Reader {
	return &Reader{db: db, boxes: boxes, cfg: cfg, builds: make(chan struct{}, 4)}
}

// Each page has a single exclusive bound. Rows older than the last returned
// entry are fetched again, never skipped because one source prefetched them.
func (r *Reader) Page(ctx context.Context, user int64, cur Position, n int) ([]Position, error) {
	path := "pull"
	if r.Observe != nil {
		defer func() { r.Observe(path) }()
	}
	count, err := r.db.Following(ctx, user)
	if err != nil || count == 0 {
		return nil, err
	}
	window := max(n, r.cfg.Window)
	if count <= int64(r.cfg.Small) || window > r.cfg.Capacity {
		return r.db.Pull(ctx, user, cur, n)
	}
	rows, ready, e := r.boxes.Read(ctx, user, cur, window)
	if e == nil && ready && len(rows) == window {
		ids := make([]int64, len(rows))
		for i, p := range rows {
			ids[i] = p.ID
		}
		merged, e := r.db.Merge(ctx, user, cur, n, ids)
		if e != nil {
			return nil, e
		}
		if len(merged) == n && !merged[n-1].Before(rows[len(rows)-1]) {
			path = "hybrid"
			return merged, nil
		}
	}
	switch {
	case e != nil:
		path = "cache_error"
	case !ready:
		path = "cold"
	default:
		path = "coverage"
	}
	if e == nil && !ready {
		r.warm(user)
	}
	return r.db.Pull(ctx, user, cur, n)
}

// Bound concurrent builds across readers. The Redis token scopes the work
// across processes; the snapshot must start after the token is installed.
func (r *Reader) warm(user int64) {
	select {
	case r.builds <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-r.builds }()
		ctx, cancel := context.WithTimeout(context.Background(), min(5*time.Second, r.cfg.BuildTTL))
		defer cancel()
		token, err := r.boxes.Begin(ctx, user)
		if err != nil || token == "" {
			return
		}
		rows, err := r.db.Snapshot(ctx, user, r.cfg.Capacity)
		if err == nil {
			err = r.boxes.Finish(ctx, user, token, rows)
		}
		if err != nil {
			slog.Warn("feed inbox build deferred", "error", err)
		}
	}()
}
