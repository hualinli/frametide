package integration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"frametide/internal/feed"
	feedpg "frametide/internal/feed/postgres"
	"frametide/internal/outbox"
	"frametide/internal/video"
	"gorm.io/gorm"
)

type candidates struct {
	rows []feed.Position
	err  error
}

func (c *candidates) Read(_ context.Context, _ int64, p feed.Position, n int) ([]feed.Position, bool, error) {
	var result []feed.Position
	for _, r := range c.rows {
		if p.ID == 0 || r.Before(p) {
			result = append(result, r)
		}
	}
	return result[:min(len(result), n)], true, c.err
}
func (c *candidates) Begin(context.Context, int64) (string, error)                 { return "", nil }
func (c *candidates) Finish(context.Context, int64, string, []feed.Position) error { return nil }

func migrateFeed(t *testing.T, db *gorm.DB) {
	t.Helper()
	b, err := os.ReadFile("../db/migrations/000007_following.up.sql")
	ok(t, err)
	ok(t, db.Exec(string(b)).Error)
	delivery, readErr := os.ReadFile("../db/migrations/000011_delivery.up.sql")
	ok(t, readErr)
	ok(t, db.Exec(string(delivery)).Error)
	tr, readErr := os.ReadFile("../db/migrations/000012_trace.up.sql")
	ok(t, readErr)
	ok(t, db.Exec(string(tr)).Error)
}
func TestFollowing(t *testing.T) {
	db := interactionDB(t)
	migrateFeed(t, db)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	ok(t, db.Exec("INSERT INTO follows VALUES(2,1,?),(2,3,?),(2,4,?)", now, now, now).Error)
	ok(t, db.Exec("INSERT INTO user_counts VALUES(2,3,0,0)").Error)
	ok(t, db.Exec("UPDATE videos SET author_id=3 WHERE id=13").Error)
	ok(t, db.Exec(`INSERT INTO videos(id,author_id,title,description,status,visibility,moderation,version,created_at,updated_at,published_at,first_public_at)
 SELECT i,1,'test','','published','public','normal',1,?,?,?,? FROM generate_series(21,100)i`, now, now, now, now).Error)
	store := feedpg.New(db)
	cfg := feed.Defaults()
	cfg.Small = 1
	cfg.Window = 8
	box := &candidates{}
	var err error
	box.rows, err = store.Snapshot(ctx, 2, 48)
	ok(t, err)
	reader := feed.NewReader(store, box, cfg)
	verify := func() {
		t.Helper()
		var p feed.Position
		seen := map[int64]bool{}
		for {
			got, err := reader.Page(ctx, 2, p, 6)
			ok(t, err)
			want, err := store.Pull(ctx, 2, p, 6)
			ok(t, err)
			if !slices.Equal(got, want) {
				t.Fatalf("cursor=%v got %v want %v", p, got, want)
			}
			for _, r := range got {
				if seen[r.ID] {
					t.Fatal("duplicate", r)
				}
				seen[r.ID] = true
				p = r
			}
			if len(got) == 0 {
				break
			}
		}
		if len(seen) == 0 {
			t.Fatal("lost all works")
		}
	}
	verify()
	ok(t, store.Promote(ctx, 1, now))
	verify() // same sources in pull and push
	ok(t, db.Exec("UPDATE videos SET visibility='private' WHERE id>=70").Error)
	ok(t, db.Exec("UPDATE videos SET moderation='removed' WHERE id=69").Error)
	ok(t, db.Exec("UPDATE videos SET status='deleted' WHERE id=68").Error)
	verify()
	rows, err := reader.Page(ctx, 2, feed.Position{}, 6)
	ok(t, err)
	if rows[0].ID != 67 {
		t.Fatalf("visibility leaked: %v", rows)
	}
	box.err = errors.New("redis offline")
	verify()
	box.err = nil
	ok(t, db.Exec("DELETE FROM follows WHERE follower_id=2 AND followee_id=1").Error)
	rows, err = reader.Page(ctx, 2, feed.Position{}, 6)
	ok(t, err)
	if len(rows) != 1 || rows[0].ID != 13 {
		t.Fatal("unfollowed content", rows)
	}
}

type delivery struct {
	promoted bool
	calls    int
	got      []int64
}

func (x *delivery) Size(context.Context, int64) (int64, bool, error) { return 3, x.promoted, nil }
func (x *delivery) Promote(context.Context, int64, time.Time) error  { x.promoted = true; return nil }
func (x *delivery) Fans(_ context.Context, _ int64, p feed.Fan, _ int) ([]feed.Fan, error) {
	x.calls++
	if p.ID == 0 {
		return []feed.Fan{{ID: 3}, {ID: 2}}, nil
	}
	if p.ID != 2 {
		panic("wrong boundary")
	}
	return []feed.Fan{{ID: 1}}, nil
}
func (x *delivery) Push(_ context.Context, f []feed.Fan, _ feed.Position) error {
	for _, v := range f {
		x.got = append(x.got, v.ID)
	}
	return nil
}
func TestDistributionPolicy(t *testing.T) {
	x := &delivery{}
	d := feed.Distributor{DB: x, Boxes: x, Config: feed.Config{FanBatch: 2, Promote: 4}}
	now := time.Now()
	payload, e := json.Marshal(video.Publication{VideoID: 11, AuthorID: 4, Micros: now.UnixMicro()})
	ok(t, e)
	raw, e := json.Marshal(outbox.Event{ID: 12, EventType: video.FirstPublished, AggregateID: 11, SchemaVersion: 1, CreatedAt: now, Payload: payload})
	ok(t, e)
	ok(t, d.Distribute(t.Context(), raw))
	if !slices.Equal(x.got, []int64{3, 2, 1}) {
		t.Fatal(x.got)
	}
	d.Config.Promote = 3
	ok(t, d.Distribute(t.Context(), raw))
	d.Config.Promote = 4
	ok(t, d.Distribute(t.Context(), raw))
	if !x.promoted || x.calls != 2 {
		t.Fatal("promoted author scanned")
	}
	if !errors.Is(d.Distribute(t.Context(), []byte("{}")), feed.ErrInvalid) {
		t.Fatal("bad event accepted")
	}
}
