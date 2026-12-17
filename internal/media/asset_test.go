package media

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

var start = time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)

func fresh(t *testing.T) Asset {
	t.Helper()
	a, err := NewUpload(Upload{ID: 1, OwnerID: 2, TargetVideoID: 3, RequestID: uuid.New(), Bucket: "files", ObjectKey: "one", Kind: Source, DeclaredBytes: MaxBytes}, start)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestConfirmation(t *testing.T) {
	a := fresh(t)
	if a.Expire(start) == nil || a.Confirm(99, 1, "x", start, start) == nil || a.Confirm(2, 1, "x", a.ConfirmDeadline, a.ConfirmDeadline) == nil {
		t.Fatal("invalid confirmation or premature expiry")
	}
	if err := a.Expire(a.ConfirmDeadline); err != nil || a.State != Expired {
		t.Fatal("deadline")
	}
	a = fresh(t)
	if a.ExtendPUT(2, start, start) == nil {
		t.Fatal("shortened capability")
	}
	if err := a.ExtendPUT(2, start.Add(time.Minute), start.Add(31*time.Minute)); err != nil || a.Revision != 2 || a.StateVersion != 1 {
		t.Fatal("extension")
	}
	if err := a.Confirm(2, MaxBytes+1, "x", start.Add(2*time.Minute), start.Add(time.Hour)); err != nil || a.State != Failed {
		t.Fatal("oversize accepted")
	}
	if a.Confirm(2, 1, "x", start, start) == nil {
		t.Fatal("repeated confirmation")
	}
}

func TestFencing(t *testing.T) {
	old, current, cleanup := uuid.New(), uuid.New(), uuid.New()
	a := fresh(t)
	if err := a.Confirm(2, MaxBytes, "x", start, start); err != nil {
		t.Fatal(err)
	}
	if err := a.Claim(Verifying, 2, old, start, start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	later := start.Add(time.Minute)
	if err := a.Claim(Verifying, 2, current, later, later.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	m := Metadata{Bytes: MaxBytes, ETag: "x", ContentType: "video/mp4", Width: 10, Height: 10, DurationMS: 600000, VideoCodec: "h264"}
	if a.Verify(old, m, later) == nil || a.Recycle(false, old, later, 0) == nil {
		t.Fatal("old worker accepted")
	}
	for _, wrong := range []Metadata{
		{}, {Bytes: MaxBytes, ETag: "x", ContentType: "video/mp4", Width: 10, Height: 10, DurationMS: 600001, VideoCodec: "h264"},
		{Bytes: MaxBytes, ETag: "x", ContentType: "video/mp4", Width: 10, Height: 10, DurationMS: 600000, VideoCodec: "hevc"},
	} {
		candidate := a
		if err := candidate.Verify(current, wrong, later); err != nil || candidate.State != Failed {
			t.Fatal("invalid metadata became ready")
		}
	}
	if err := a.Verify(current, m, later); err != nil || a.State != Ready || a.StateVersion != 3 || a.Revision != 5 || a.LeaseToken != uuid.Nil || a.Attempts != 0 {
		t.Fatal("verify transition")
	}
	if a.Recycle(true, uuid.Nil, later, 0) == nil {
		t.Fatal("recycled bound file")
	}
	if err := a.Recycle(false, uuid.Nil, later, time.Minute); err != nil {
		t.Fatal(err)
	}
	due := start.Add(31 * time.Minute)
	if !a.DeleteNotBefore.Equal(due) || a.Claim(Recycling, 4, cleanup, later, due) == nil || a.Claim(Recycling, 3, cleanup, due, due.Add(time.Minute)) == nil {
		t.Fatal("early or stale delete")
	}
	if err := a.Claim(Recycling, 4, cleanup, due, due.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if a.FinishReclaim(current, due) == nil || a.FinishReclaim(cleanup, due) != nil || a.State != Deleted || a.FinishReclaim(cleanup, due) == nil {
		t.Fatal("delete transition")
	}
}

func TestCompensationKeepsGeneration(t *testing.T) {
	a := fresh(t)
	if err := a.Confirm(2, a.DeclaredBytes, "checksum", start, start); err != nil {
		t.Fatal(err)
	}
	if err := a.Reschedule(start, start.Add(time.Minute)); err != nil || a.StateVersion != 2 || a.Revision != 3 {
		t.Fatal("invalid compensation")
	}
	if err := a.Claim(Verifying, 2, uuid.New(), start, start.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if a.Reschedule(start.Add(time.Minute), start.Add(time.Hour)) == nil {
		t.Fatal("replayed active work")
	}
}
