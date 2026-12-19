package integration

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"frametide/internal/media"
	"frametide/internal/platform/snowflake"
	"frametide/internal/upload"
	"frametide/internal/upload/postgres"
)

type remuxStorage struct {
	testStorage
	written   string
	duringPut func()
}
type output struct{ *strings.Reader }

func (o output) Close() error { return nil }
func (f *remuxStorage) WriteSource(_ context.Context, a media.Asset, r io.ReadSeeker) (string, error) {
	f.written = a.ObjectKey
	if f.duringPut != nil {
		f.duringPut()
	}
	return "fast-etag", nil
}
func (f *remuxStorage) Prepare(ctx context.Context, r io.Reader, a media.Asset) (media.Prepared, error) {
	result, e := f.testStorage.Prepare(ctx, r, a)
	result.Optimized = result.Original
	result.Optimized.Bytes = 7
	result.Output = output{strings.NewReader("newfile")}
	return result, e
}

func TestRemuxOwnership(t *testing.T) {
	db := interactionDB(t)
	ctx := t.Context()
	ids, e := snowflake.New(12)
	ok(t, e)
	store := postgres.New(db)
	f := &remuxStorage{}
	svc := upload.New(store, f, f, ids, media.Defaults())
	for _, cancel := range []bool{false, true} {
		key := uuid.New()
		grant, e := svc.Apply(ctx, 1, key, 4)
		ok(t, e)
		id := grant.Asset.ID
		_, e = svc.Confirm(ctx, 1, id)
		ok(t, e)
		if cancel {
			f.duringPut = func() { ok(t, svc.Cancel(ctx, 1, id)) }
		}
		job := f.tasks[len(f.tasks)-1]
		ok(t, svc.Process(ctx, job, f))
		ok(t, svc.Process(ctx, job, f))
		a, e := svc.Get(ctx, 1, id)
		ok(t, e)
		var reservation struct {
			State           media.State
			ObjectKey       string
			DeleteNotBefore time.Time
		}
		ok(t, db.Table("media_assets").Where("target_video_id=? AND kind='remux'", a.TargetVideoID).Take(&reservation).Error)
		if !cancel {
			if a.State != media.Ready || a.Bytes != 7 || a.ETag != "fast-etag" || a.ObjectKey != f.written || a.DeclaredBytes != 4 {
				t.Fatal(a)
			}
			if reservation.State != media.Recycling || reservation.ObjectKey != grant.Asset.ObjectKey || reservation.DeleteNotBefore.Before(grant.Asset.PutExpiresAt) {
				t.Fatal(reservation)
			}
			retry, e := svc.Apply(ctx, 1, key, 4)
			ok(t, e)
			if retry.Asset.ID != id || retry.URL != "" {
				t.Fatal("duplicate PUT")
			}
		} else {
			if a.State != media.Recycling || reservation.State != media.Pending || reservation.ObjectKey != f.written {
				t.Fatal(a, reservation)
			}
			if _, e := store.Draft(ctx, a.TargetVideoID); e == nil {
				t.Fatal("resurrected")
			}
			past := time.Now().Add(-time.Hour)
			ok(t, db.Exec("UPDATE media_assets SET put_expires_at=?,confirm_deadline=?,next_check_at=? WHERE object_key=?", past, past, past, f.written).Error)
			ok(t, svc.Sweep(ctx))
			ok(t, db.Table("media_assets").Where("object_key=?", f.written).Take(&reservation).Error)
			if reservation.State != media.Recycling {
				t.Fatal("staged file not scheduled")
			}
		}
	}
}
