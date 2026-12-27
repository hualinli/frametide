package integration

import (
	"bytes"
	"context"
	"errors"
	"frametide/internal/video"
	videopg "frametide/internal/video/postgres"
	"image"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"frametide/internal/apperr"
	"frametide/internal/media"
	"frametide/internal/platform/snowflake"
	"frametide/internal/upload"
	"frametide/internal/upload/postgres"
)

type testStorage struct {
	upload.Objects
	tasks   []upload.Task
	removed []int64
	inspect func()
}

func (f *testStorage) WriteCover(context.Context, media.Asset, []byte) (string, error) {
	return "jpeg", nil
}
func (f *testStorage) Bucket() string                                      { return "fixture" }
func (f *testStorage) PutURL(context.Context, media.Asset) (string, error) { return "fixture", nil }
func (f *testStorage) Head(context.Context, media.Asset) (int64, string, error) {
	return 4, "etag", nil
}
func (f *testStorage) Open(context.Context, media.Asset) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("data")), nil
}
func (f *testStorage) Delete(_ context.Context, a media.Asset) error {
	f.removed = append(f.removed, a.ID)
	return nil
}
func (f *testStorage) Changed(context.Context, int64) {}
func (f *testStorage) Queue(a media.Asset) {
	f.tasks = append(f.tasks, upload.Task{ID: a.ID, State: a.State, Generation: a.StateVersion})
}
func (f *testStorage) Prepare(context.Context, io.Reader, media.Asset) (media.Prepared, error) {
	if f.inspect != nil {
		f.inspect()
	}
	return media.Prepared{Original: media.Metadata{ETag: "etag", Bytes: 4, Width: 640, Height: 360, ContentType: "video/mp4", VideoCodec: "h264", DurationMS: 4000}}, nil
}

// Only PostgreSQL is real here. The inspector can pause between claim and completion.
func TestUploadLifecycle(t *testing.T) {
	if os.Getenv("FT_TEST_UPLOADS") != "1" {
		t.Skip("set FT_TEST_UPLOADS=1 to use a disposable PostgreSQL container")
	}
	db := temporaryDB(t)
	ddl, err := os.ReadFile("../db/migrations/000002_media.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.Exec(string(ddl)).Error)
	migration, err := os.ReadFile("../db/migrations/000003_video.up.sql")
	must(err)
	must(db.Exec(string(migration)).Error)
	covers, err := os.ReadFile("../db/migrations/000004_covers.up.sql")
	must(err)
	must(db.Exec(string(covers)).Error)
	migrate := func(file string) {
		data, e := os.ReadFile("../db/migrations/" + file + ".sql")
		must(e)
		must(db.Exec(string(data)).Error)
	}
	migrate("000005_social.up")
	migrate("000006_interactions.up")
	migrate("000007_following.up")
	migrate("000011_delivery.up")
	migrate("000011_delivery.down")
	migrate("000011_delivery.up")
	migrate("000012_trace.up")
	migrate("000008_watch.up")
	migrate("000009_comments.up")
	must(db.Exec("INSERT INTO users(id,username,password_hash,created_at) VALUES (1,'demo','unused',?)", time.Now()).Error)
	ctx := t.Context()
	ids, err := snowflake.New(2)
	must(err)
	store := postgres.New(db)
	f := &testStorage{}
	service := upload.New(store, f, f, ids, media.Defaults())
	create := func() upload.Task {
		t.Helper()
		key := uuid.New()
		grant, err := service.Apply(ctx, 1, key, 4)
		must(err)
		if _, err = service.Apply(ctx, 1, key, 5); !errors.Is(err, apperr.UploadConflict) {
			t.Fatal("different request reused same id")
		}
		_, err = service.Confirm(ctx, 1, grant.Asset.ID)
		must(err)
		return f.tasks[len(f.tasks)-1]
	}
	job := create()
	f.inspect = func() { must(service.Cancel(ctx, 1, job.ID)) }
	must(service.Process(ctx, job, f))
	f.inspect = nil
	a, err := store.Get(ctx, job.ID)
	must(err)
	if a.State != media.Recycling || a.FailureCode != "cancelled" {
		t.Fatal("cancelled upload resurrected")
	}
	if _, err = store.Draft(ctx, a.TargetVideoID); !errors.Is(err, apperr.NotFound) {
		t.Fatal("unexpected cancelled draft")
	}
	del := upload.Task{ID: a.ID, State: a.State, Generation: a.StateVersion}
	must(service.Process(ctx, del, f))
	if len(f.removed) != 0 {
		t.Fatal("deleted before PUT expired")
	}
	past := time.Now().Add(-time.Hour)
	must(db.Exec("UPDATE media_assets SET put_expires_at=?, delete_not_before=?, next_check_at=? WHERE id=?", past, past, past, a.ID).Error)
	must(service.Sweep(ctx))
	must(service.Process(ctx, del, f))
	must(service.Process(ctx, del, f))
	if len(f.removed) != 1 {
		t.Fatalf("deletes: %d", len(f.removed))
	}

	lost := create()
	f.tasks = nil
	must(db.Exec("UPDATE media_assets SET next_check_at=? WHERE id=?", past, lost.ID).Error)
	must(service.Sweep(ctx))
	if len(f.tasks) != 1 || f.tasks[0] != lost {
		t.Fatal("missing task was not redelivered")
	}
	must(service.Process(ctx, lost, f))
	must(service.Process(ctx, lost, f))
	a, err = store.Get(ctx, lost.ID)
	must(err)
	v, err := store.Draft(ctx, a.TargetVideoID)
	must(err)
	if a.State != media.Ready || !v.CanPlay(1, a) || v.CanPlay(2, a) {
		t.Fatal("draft access incorrect")
	}

	videos := video.NewService(videopg.New(db), f, ids, f, media.Defaults())
	if err := videos.Publish(ctx, 1, v.ID, 1, "title", "", video.Public); !errors.Is(err, apperr.CoverInvalid) {
		t.Fatalf("missing cover: %v", err)
	}
	var buf bytes.Buffer
	must(png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 100, 100))))
	must(videos.Cover(ctx, 1, v.ID, 1, buf.Bytes()))
	must(videos.Publish(ctx, 1, v.ID, 2, "title", "", video.Private))
	if err := videos.Edit(ctx, 1, v.ID, 2, "stale", ""); !errors.Is(err, apperr.VideoConflict) {
		t.Fatalf("stale edit: %v", err)
	}
	var n int64
	must(db.Table("outbox_events").Count(&n).Error)
	if n != 0 {
		t.Fatal("private distribution")
	}
	must(db.Exec("ALTER TABLE outbox_events RENAME TO missing_outbox").Error)
	if videos.Visibility(ctx, 1, v.ID, 3, video.Public) == nil {
		t.Fatal("committed without outbox")
	}
	must(db.Exec("ALTER TABLE missing_outbox RENAME TO outbox_events").Error)
	must(videos.Visibility(ctx, 1, v.ID, 3, video.Public))
	must(videos.Visibility(ctx, 1, v.ID, 4, video.Private))
	must(videos.Visibility(ctx, 1, v.ID, 5, video.Public))
	must(db.Table("outbox_events").Count(&n).Error)
	if n != 1 {
		t.Fatal("wrong delivery count", n)
	}
	must(videos.Delete(ctx, 1, v.ID, 6))
	must(videos.Delete(ctx, 1, v.ID, 6))
	a, err = store.Get(ctx, a.ID)
	must(err)
	if a.State != media.Recycling {
		t.Fatal("detached asset not scheduled")
	}
	// Simulate unavailable draft persistence after the update to ready.
	failed := create()
	must(db.Exec("ALTER TABLE videos RENAME TO unavailable_videos").Error)
	if err = service.Process(ctx, failed, f); err == nil {
		t.Fatal("expected draft insert error")
	}
	a, err = store.Get(ctx, failed.ID)
	must(err)
	if a.State != media.Verifying {
		t.Fatal("failed draft left a ready asset")
	}
	must(db.Exec("ALTER TABLE unavailable_videos RENAME TO videos").Error)
	results := make(chan error, 10)
	for range 10 {
		go func() { _, e := service.Apply(ctx, 1, uuid.New(), 4); results <- e }()
	}
	accepted := 0
	for range 10 {
		if e := <-results; e == nil {
			accepted++
		} else if !errors.Is(e, apperr.Quota) {
			t.Fatal(e)
		}
	}
	if accepted != 4 {
		t.Fatalf("one verifying plus %d new reservations", accepted)
	}
	migrate("000009_comments.down")
	migrate("000008_watch.down")
	migrate("000012_trace.down")
	migrate("000011_delivery.down")
	migrate("000007_following.down")
	migrate("000006_interactions.down")
	migrate("000005_social.down")
	down, err := os.ReadFile("../db/migrations/000002_media.down.sql")
	must(err)
	must(db.Exec(string(down)).Error)
	must(db.Exec(string(ddl)).Error)
}
