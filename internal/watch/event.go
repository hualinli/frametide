// Package watch defines cumulative observations of one foreground viewing session.
package watch

import (
	"time"

	"github.com/google/uuid"
)

const Topic = "frametide.watch.v1"
const MaxBatch = 32

type Sample struct {
	SessionID   uuid.UUID `json:"session_id"`
	VideoID     int64     `json:"video_id,string"`
	Source      string    `json:"source"`
	Started     int64     `json:"started_ms"`
	Observed    int64     `json:"observed_ms"`
	Seq         int64     `json:"seq"`
	Position    int64     `json:"position_ms"`
	Watched     int64     `json:"watched_ms"`
	FirstFrame  *int64    `json:"first_frame_ms"`
	Completions int64     `json:"completions"`
	Replays     int64     `json:"replays"`
	Finished    bool      `json:"finished"`
}

// Actor and duration are supplied by the server, never by the browser.
type Event struct {
	Sample
	Actor    int64 `json:"actor,string"`
	Duration int64 `json:"duration_ms"`
	Received int64 `json:"received_ms"`
}

func (s Sample) Valid(now time.Time) bool {
	switch s.Source {
	case "latest", "following", "detail":
	default:
		return false
	}
	if s.SessionID == uuid.Nil || s.VideoID <= 0 || s.Seq < 1 || s.Seq > 1000000 || s.Position < 0 || s.Watched < 0 || s.Completions < 0 || s.Replays < 0 || s.Replays > s.Completions {
		return false
	}
	if s.Started < now.Add(-24*time.Hour).UnixMilli() || s.Observed > now.Add(30*time.Second).UnixMilli() || s.Started > s.Observed {
		return false
	}
	elapsed := s.Observed - s.Started
	if s.FirstFrame == nil {
		return s.Watched == 0 && s.Completions == 0
	}
	return *s.FirstFrame >= 0 && *s.FirstFrame <= elapsed && s.Watched <= elapsed-*s.FirstFrame && s.Completions <= 1+elapsed/400
}
func (e Event) Valid() bool {
	return e.Received > 0 && e.Actor >= 0 && (e.Actor > 0 || e.Source != "following") && e.Duration >= 1000 && e.Duration <= 300000 && e.Position <= e.Duration+250 && e.Sample.Valid(time.UnixMilli(e.Received))
}
func (e Event) Qualified() bool {
	return e.FirstFrame != nil && e.Watched >= min(int64(2000), (4*e.Duration+4)/5)
}

type Totals struct {
	Impressions, Starts, Views, Completed, Skips, Replays, WatchedMS int64
}

func bit(ok bool) int64 {
	if ok {
		return 1
	}
	return 0
}
func (e Event) Totals() Totals {
	if e.Seq == 0 {
		return Totals{}
	}
	return Totals{1, bit(e.FirstFrame != nil), bit(e.Qualified()), bit(e.Completions > 0), bit(e.Finished && !e.Qualified()), e.Replays, e.Watched}
}

// Later snapshots may seek backwards, but elapsed play and counters never shrink.
func (e Event) Supersedes(old Event) bool {
	if old.Seq == 0 {
		return true
	}
	return old.SessionID == e.SessionID && old.Actor == e.Actor && old.VideoID == e.VideoID && old.Started == e.Started && old.Source == e.Source && !old.Finished &&
		old.Seq < e.Seq && old.Observed <= e.Observed && old.Watched <= e.Watched && old.Completions <= e.Completions && old.Replays <= e.Replays &&
		(old.FirstFrame == nil || e.FirstFrame != nil && *old.FirstFrame == *e.FirstFrame)
}
func (t *Totals) Apply(now, old Totals) {
	t.Impressions += now.Impressions - old.Impressions
	t.Starts += now.Starts - old.Starts
	t.Views += now.Views - old.Views
	t.Completed += now.Completed - old.Completed
	t.Skips += now.Skips - old.Skips
	t.Replays += now.Replays - old.Replays
	t.WatchedMS += now.WatchedMS - old.WatchedMS
}
