package integration

import (
	"errors"
	dlq "frametide/internal/delivery"
	"os"
	"testing"
	"time"

	"frametide/internal/watch"
	watchpg "frametide/internal/watch/postgres"
	"github.com/google/uuid"
)

func TestPlaybackProjection(t *testing.T) {
	db := interactionDB(t)
	for _, ext := range []string{"up", "down", "up"} {
		b, e := os.ReadFile("../db/migrations/000008_watch." + ext + ".sql")
		ok(t, e)
		ok(t, db.Exec(string(b)).Error)
	}
	ctx := t.Context()
	store := watchpg.New(db)
	now := time.Now().UnixMilli()
	frame := int64(20)
	s := watch.Sample{SessionID: uuid.New(), VideoID: 11, Source: "detail", Seq: 1, Started: now - 10000, Observed: now - 9000}
	exposure := watch.Event{Sample: s, Actor: 2, Duration: 4000, Received: now}
	bad := exposure
	bad.SessionID = uuid.New()
	bad.VideoID = 999
	var batchFailure dlq.RecordError
	if err := store.Apply(ctx, []watch.Event{bad, exposure}); !errors.As(err, &batchFailure) {
		t.Fatalf("expected isolated batch failure: %v", err)
	}
	if err := store.Apply(ctx, []watch.Event{bad}); dlq.Reason(err, 1) != "missing_watch_reference" {
		t.Fatalf("unexpected missing reference result: %v", err)
	}
	start := exposure
	start.Seq++
	start.FirstFrame = &frame
	start.Watched = 500
	start.Position = 500
	view := start
	view.Seq++
	view.Observed = now - 6000
	view.Watched = 2700
	view.Position = 2700
	last := view
	last.Seq++
	last.Watched = 4800
	last.Position = 800
	last.Observed = now - 3000
	last.Completions = 1
	last.Replays = 1
	last.Finished = true
	ok(t, store.Apply(ctx, []watch.Event{exposure, start}))
	count := func(q string, want int64) {
		t.Helper()
		var got int64
		ok(t, db.Raw("SELECT "+q).Scan(&got).Error)
		if got != want {
			t.Fatalf("%s got %d want %d", q, got, want)
		}
	}
	count("count(*) FROM video_view_counts", 0)
	// Force a late failure and verify that advancing session, history, and window also rolls back.
	ok(t, db.Exec("ALTER TABLE video_view_counts RENAME TO missing_counts").Error)
	if store.Apply(ctx, []watch.Event{view}) == nil {
		t.Fatal("failed write was ignored")
	}
	count("seq FROM watch_sessions", 2)
	count("position_ms FROM watch_history", 500)
	count("views FROM watch_minutes", 0)
	ok(t, db.Exec("ALTER TABLE missing_counts RENAME TO video_view_counts").Error)
	results := make(chan error, 12)
	for i := range 12 {
		go func() {
			batch := []watch.Event{view, exposure, view}
			if i%2 == 0 {
				batch = append(batch, last)
			}
			results <- store.Apply(ctx, batch)
		}()
	}
	for range 12 {
		ok(t, <-results)
	}
	count("views FROM video_view_counts", 1)
	count("sum(watched_ms) FROM watch_minutes", 4800)
	count("sum(replays) FROM watch_minutes", 1)
	count("sum(completed) FROM watch_minutes", 1)
	count("position_ms FROM watch_history", 800)
	guest := last
	guest.SessionID = uuid.New()
	guest.Actor = 0
	earlier := start
	earlier.SessionID = uuid.New()
	earlier.Finished = true
	ok(t, store.Apply(ctx, []watch.Event{guest, earlier, view}))
	count("views FROM video_view_counts", 2)
	count("sum(skips) FROM watch_minutes", 1)
	count("sum(impressions) FROM watch_minutes", 3)
	count("sum(starts) FROM watch_minutes", 3)
	count("count(*) FROM watch_history", 1)
	count("position_ms FROM watch_history", 800)

	// A tied history timestamp must use the video ID as an exclusive second key.
	other := last
	other.VideoID = 12
	other.SessionID = uuid.New()
	ok(t, store.Apply(ctx, []watch.Event{other}))
	first, e := store.History(ctx, 2, time.Time{}, 0, 1)
	ok(t, e)
	if len(first) != 1 || first[0].VideoID != 12 {
		t.Fatal(first)
	}
	second, e := store.History(ctx, 2, first[0].ObservedAt, first[0].VideoID, 1)
	ok(t, e)
	if len(second) != 1 || second[0].VideoID != 11 {
		t.Fatal(second)
	}
	foreign, e := store.History(ctx, 3, time.Time{}, 0, 10)
	ok(t, e)
	if len(foreign) > 0 {
		t.Fatal("cross-account history")
	}
	startMinute := time.UnixMilli(s.Started).UTC().Truncate(time.Minute)
	excluded, e := store.Analytics(ctx, 1, 11, startMinute.Add(-time.Hour))
	ok(t, e)
	if len(excluded) > 0 {
		t.Fatal("window end must be exclusive")
	}
	included, e := store.Analytics(ctx, 1, 11, startMinute)
	ok(t, e)
	if len(included) != 1 || included[0].Views != 2 {
		t.Fatal(included)
	}
}
