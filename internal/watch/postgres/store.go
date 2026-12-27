// Package postgres atomically projects cumulative playback snapshots. No
// application state is advanced outside the transaction before commit.
package postgres

import (
	"context"
	"errors"
	"frametide/internal/delivery"
	"github.com/jackc/pgx/v5/pgconn"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"frametide/internal/watch"
)

type Store struct{ db *gorm.DB }

func New(db *gorm.DB) *Store { return &Store{db} }

// The HTTP path looks up all permissions and authoritative durations in one read.
func (s *Store) Durations(ctx context.Context, ids []int64) (map[int64]int64, error) {
	var rows []struct{ ID, Duration int64 }
	err := s.db.WithContext(ctx).Raw(`SELECT v.id,m.duration_ms AS duration FROM videos v
 JOIN media_assets m ON m.id=v.source_media_id AND m.owner_id=v.author_id AND m.target_video_id=v.id
 WHERE v.id IN ? AND v.status='published' AND v.visibility='public' AND v.moderation='normal'
 AND m.kind='source' AND m.state='ready'`, ids).Scan(&rows).Error
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Duration
	}
	return out, err
}

type session struct {
	SessionID             uuid.UUID
	ViewerID              *int64
	VideoID               int64
	Source                string
	StartedAt, ObservedAt time.Time
	Seq                   int64
	Position              int64  `gorm:"column:position_ms"`
	Watched               int64  `gorm:"column:watched_ms"`
	FirstFrame            *int64 `gorm:"column:first_frame_ms"`
	Completions, Replays  int64
	Finished, Qualified   bool
}

func row(e watch.Event) session {
	r := session{SessionID: e.SessionID, VideoID: e.VideoID, Source: e.Source, StartedAt: time.UnixMilli(e.Started).UTC(), ObservedAt: time.UnixMilli(e.Observed).UTC(), Seq: e.Seq, Position: e.Position, Watched: e.Watched, FirstFrame: e.FirstFrame, Completions: e.Completions, Replays: e.Replays, Finished: e.Finished, Qualified: e.Qualified()}
	if e.Actor > 0 {
		r.ViewerID = &e.Actor
	}
	return r
}
func (r session) event(duration int64) watch.Event {
	e := watch.Event{Duration: duration, Sample: watch.Sample{SessionID: r.SessionID, VideoID: r.VideoID, Source: r.Source, Started: r.StartedAt.UnixMilli(), Observed: r.ObservedAt.UnixMilli(), Seq: r.Seq, Position: r.Position, Watched: r.Watched, FirstFrame: r.FirstFrame, Completions: r.Completions, Replays: r.Replays, Finished: r.Finished}}
	if r.ViewerID != nil {
		e.Actor = *r.ViewerID
	}
	return e
}

type bucket struct {
	VideoID int64
	Minute  time.Time
	Source  string
}
type pair struct{ User, Video int64 }
type historyRow struct {
	UserID, VideoID int64
	SessionID       uuid.UUID
	ObservedAt      time.Time
	Position        int64 `gorm:"column:position_ms"`
	Seq             int64
}

func newer(a, b historyRow) bool {
	if !a.ObservedAt.Equal(b.ObservedAt) {
		return a.ObservedAt.After(b.ObservedAt)
	}
	if a.SessionID != b.SessionID {
		return a.SessionID.String() > b.SessionID.String()
	}
	return a.Seq > b.Seq
}
func (s *Store) Apply(ctx context.Context, events []watch.Event) error {
	err := s.apply(ctx, events)
	// Only isolate a known data problem. A missing table, lost connection or
	// ambiguous commit must leave the complete batch retryable.
	var constraint *pgconn.PgError
	if !errors.As(err, &constraint) || constraint.Code != "23503" {
		return err
	}
	if len(events) > 1 {
		return delivery.RecordError{Code: "watch_reference"}
	}
	if len(events) == 1 {
		e := events[0]
		var missing bool
		if check := s.db.WithContext(ctx).Raw(`SELECT NOT EXISTS(SELECT 1 FROM videos WHERE id=?) OR
 (?::bigint>0 AND NOT EXISTS(SELECT 1 FROM users WHERE id=?))`, e.VideoID, e.Actor, e.Actor).Scan(&missing).Error; check == nil && missing {
			return delivery.Invalid("missing_watch_reference")
		}
	}
	return err
}
func (s *Store) apply(ctx context.Context, events []watch.Event) error {
	// Sort every conflicting key consistently, including first sightings.
	grouped := map[uuid.UUID][]watch.Event{}
	var ids []uuid.UUID
	for _, e := range events {
		if !e.Valid() {
			continue
		}
		if _, ok := grouped[e.SessionID]; !ok {
			ids = append(ids, e.SessionID)
		}
		grouped[e.SessionID] = append(grouped[e.SessionID], e)
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	seeds := make([]session, 0, len(ids))
	for _, id := range ids {
		a := grouped[id]
		sort.SliceStable(a, func(i, j int) bool { return a[i].Seq < a[j].Seq })
		seed := row(a[0])
		seed.Seq = 0
		seeds = append(seeds, seed)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("watch_sessions").Clauses(clause.OnConflict{DoNothing: true}).Create(&seeds).Error; err != nil {
			return err
		}
		var stored []session
		if err := tx.Table("watch_sessions").Clauses(clause.Locking{Strength: "UPDATE"}).Where("session_id IN ?", ids).Order("session_id").Find(&stored).Error; err != nil {
			return err
		}
		var updates []session
		deltas := map[bucket]*watch.Totals{}
		views := map[int64]int64{}
		history := map[pair]historyRow{}
		for _, r := range stored {
			batch := grouped[r.SessionID]
			old := r.event(batch[0].Duration)
			current := old
			for _, e := range batch {
				if e.Supersedes(current) {
					current = e
				}
			}
			if current.Seq == old.Seq {
				continue
			}
			next := row(current)
			updates = append(updates, next)
			k := bucket{current.VideoID, next.StartedAt.Truncate(time.Minute), current.Source}
			if deltas[k] == nil {
				deltas[k] = &watch.Totals{}
			}
			previous := old.Totals()
			if old.Seq > 0 && r.Qualified {
				previous.Views = 1
			}
			total := current.Totals()
			deltas[k].Apply(total, previous)
			if total.Views > previous.Views {
				views[current.VideoID]++
			}
			if current.Actor != 0 && current.FirstFrame != nil {
				h := historyRow{current.Actor, current.VideoID, current.SessionID, next.ObservedAt, next.Position, next.Seq}
				key := pair{current.Actor, current.VideoID}
				if newer(h, history[key]) {
					history[key] = h
				}
			}
		}
		if len(updates) == 0 {
			return nil
		}
		fields := []string{"observed_at", "seq", "position_ms", "watched_ms", "first_frame_ms", "completions", "replays", "finished", "qualified"}
		if err := tx.Table("watch_sessions").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "session_id"}}, DoUpdates: clause.AssignmentColumns(fields)}).Create(&updates).Error; err != nil {
			return err
		}
		if err := applyHistory(tx, history); err != nil {
			return err
		}
		return applyCounts(tx, deltas, views)
	})
}
func applyHistory(tx *gorm.DB, history map[pair]historyRow) error {
	if len(history) == 0 {
		return nil
	}
	rows := make([]historyRow, 0, len(history))
	for _, h := range history {
		rows = append(rows, h)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].UserID != rows[j].UserID {
			return rows[i].UserID < rows[j].UserID
		}
		return rows[i].VideoID < rows[j].VideoID
	})
	// A different device can deliver an older session after the newest page.
	return tx.Table("watch_history").Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "video_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"session_id", "position_ms", "observed_at", "seq"}),
		Where: clause.Where{Exprs: []clause.Expression{gorm.Expr(`(excluded.observed_at,excluded.session_id,excluded.seq)>
 (watch_history.observed_at,watch_history.session_id,watch_history.seq)`)}},
	}).Create(&rows).Error
}
func applyCounts(tx *gorm.DB, deltas map[bucket]*watch.Totals, views map[int64]int64) error {
	keys := make([]bucket, 0, len(deltas))
	for k := range deltas {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.VideoID != b.VideoID {
			return a.VideoID < b.VideoID
		}
		if !a.Minute.Equal(b.Minute) {
			return a.Minute.Before(b.Minute)
		}
		return a.Source < b.Source
	})
	rows := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		d := deltas[k]
		if *d == (watch.Totals{}) {
			continue
		}
		rows = append(rows, map[string]any{"minute": k.Minute, "video_id": k.VideoID, "source": k.Source, "impressions": d.Impressions, "starts": d.Starts, "views": d.Views, "completed": d.Completed, "skips": d.Skips, "replays": d.Replays, "watched_ms": d.WatchedMS})
	}
	if len(rows) > 0 {
		inc := map[string]any{}
		for _, col := range []string{"impressions", "starts", "views", "completed", "skips", "replays", "watched_ms"} {
			inc[col] = gorm.Expr("watch_minutes." + col + "+excluded." + col)
		}
		if err := tx.Table("watch_minutes").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "video_id"}, {Name: "minute"}, {Name: "source"}}, DoUpdates: clause.Assignments(inc)}).Create(&rows).Error; err != nil {
			return err
		}
	}
	if len(views) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(views))
	for id := range views {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	counts := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		counts = append(counts, map[string]any{"video_id": id, "views": views[id]})
	}
	return tx.Table("video_view_counts").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "video_id"}}, DoUpdates: clause.Assignments(map[string]any{"views": gorm.Expr("video_view_counts.views+excluded.views")})}).Create(&counts).Error
}
