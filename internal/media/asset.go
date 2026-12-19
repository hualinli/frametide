// Package media contains storage-independent rules for one immutable upload.
package media

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

type State string
type Kind string

const (
	Source    Kind  = "source"
	Cover     Kind  = "custom_cover"
	Generated Kind  = "generated_cover"
	Pending   State = "pending"
	Verifying State = "verifying"
	Ready     State = "ready"
	Failed    State = "failed"
	Expired   State = "expired"
	Recycling State = "recycling"
	Deleted   State = "deleted"
	MaxBytes        = 500_000_000
)

var (
	ErrAsset = errors.New("invalid asset")
	ErrState = errors.New("invalid media transition")
	ErrLease = errors.New("invalid or expired media lease")
)

type Metadata struct {
	Bytes                     int64
	ETag, ContentType         string
	Width, Height, DurationMS int
	VideoCodec, AudioCodec    string
	Rotation, Tracks          int // transient probe values used for remux checks
}

func (m Metadata) valid(kind Kind) bool {
	if m.Bytes <= 0 || m.Bytes > MaxBytes || m.Width <= 0 || m.Height <= 0 || m.ETag == "" {
		return false
	}
	switch kind {
	case Source:
		return m.ContentType == "video/mp4" && m.DurationMS >= 1000 && m.DurationMS <= 300000 && max(m.Width, m.Height) <= 3840 && min(m.Width, m.Height) <= 2160 &&
			m.VideoCodec == "h264" && (m.AudioCodec == "" || m.AudioCodec == "aac")
	case Cover, Generated:
		return m.ContentType == "image/jpeg" || m.ContentType == "image/png" || m.ContentType == "image/webp"
	}
	return false
}

type Upload struct {
	ID, OwnerID, TargetVideoID int64
	ExpectedVideoVersion       int64 // Zero denotes the first upload, persisted as NULL.
	RequestID                  uuid.UUID
	Bucket, ObjectKey          string
	Kind                       Kind
	DeclaredBytes              int64
}

type Asset struct {
	Upload
	Metadata
	State                                               State
	Revision, StateVersion                              int64
	CreatedAt, UpdatedAt, PutExpiresAt, ConfirmDeadline time.Time
	VerifiedAt, DeleteNotBefore, DeletedAt, NextCheckAt time.Time
	LeaseToken                                          uuid.UUID
	FailureCode                                         string
	LeaseUntil                                          time.Time
	Attempts                                            int
}

func NewUpload(u Upload, now time.Time) (Asset, error) {
	if u.ID <= 0 || u.OwnerID <= 0 || u.TargetVideoID <= 0 || u.RequestID == uuid.Nil || u.Bucket == "" ||
		u.ObjectKey == "" || len(u.ObjectKey) > 1024 || u.DeclaredBytes <= 0 || u.DeclaredBytes > MaxBytes ||
		u.ExpectedVideoVersion < 0 || (u.Kind != Source && u.Kind != Cover && u.Kind != Generated) ||
		(u.Kind != Source && u.ExpectedVideoVersion == 0) {
		return Asset{}, ErrAsset
	}
	return Asset{Upload: u, State: Pending, Revision: 1, StateVersion: 1, CreatedAt: now, UpdatedAt: now,
		PutExpiresAt: now.Add(30 * time.Minute), ConfirmDeadline: now.Add(24 * time.Hour), NextCheckAt: now.Add(24 * time.Hour)}, nil
}

func (a *Asset) touch(now time.Time) {
	a.Revision++
	a.UpdatedAt = now
}

func (a *Asset) move(state State, now, next time.Time) {
	a.State = state
	a.StateVersion++
	a.touch(now)
	a.NextCheckAt = next
	a.LeaseToken, a.LeaseUntil, a.Attempts = uuid.Nil, time.Time{}, 0
}

func (a *Asset) ExtendPUT(owner int64, now, until time.Time) error {
	if owner != a.OwnerID || a.State != Pending || !now.Before(a.ConfirmDeadline) ||
		!until.After(now) || !until.After(a.PutExpiresAt) || until.After(a.ConfirmDeadline) || until.After(now.Add(30*time.Minute)) {
		return ErrState
	}
	a.PutExpiresAt = until
	a.touch(now)
	return nil
}

// Confirm takes trusted HEAD results. An invalid file is a persisted outcome.
func (a *Asset) Confirm(owner, size int64, etag string, now, checkAt time.Time) error {
	if owner != a.OwnerID || a.State != Pending || !now.Before(a.ConfirmDeadline) {
		return ErrState
	}
	if size < 0 || etag == "" || checkAt.Before(now) {
		return ErrAsset
	}
	a.Bytes, a.ETag = size, etag
	if size == 0 || size > MaxBytes || size != a.DeclaredBytes {
		a.FailureCode = "invalid_size"
		a.move(Failed, now, now)
	} else {
		a.move(Verifying, now, checkAt)
	}
	return nil
}

func (a *Asset) Expire(now time.Time) error {
	if a.State != Pending || now.Before(a.ConfirmDeadline) {
		return ErrState
	}
	a.move(Expired, now, now)
	return nil
}

// Reschedule records a compensation deadline without changing the Kafka generation.
func (a *Asset) Reschedule(now, next time.Time) error {
	if (a.State != Verifying && a.State != Recycling) || a.NextCheckAt.IsZero() ||
		now.Before(a.NextCheckAt) || now.Before(a.LeaseUntil) || !next.After(now) ||
		(a.State == Recycling && (a.DeleteNotBefore.IsZero() || now.Before(a.DeleteNotBefore))) {
		return ErrState
	}
	a.NextCheckAt = next
	a.touch(now)
	return nil
}

func (a *Asset) Claim(task State, generation int64, token uuid.UUID, now, until time.Time) error {
	if (task != Verifying && task != Recycling) || task != a.State || generation != a.StateVersion ||
		token == uuid.Nil || token == a.LeaseToken || !until.After(now) || now.Before(a.LeaseUntil) ||
		(task == Recycling && (a.DeleteNotBefore.IsZero() || now.Before(a.DeleteNotBefore))) {
		return ErrLease
	}
	a.LeaseToken, a.LeaseUntil = token, until
	a.Attempts++
	a.touch(now)
	return nil
}

func (a Asset) holds(token uuid.UUID, now time.Time) bool {
	return token != uuid.Nil && a.LeaseToken == token && now.Before(a.LeaseUntil)
}

// Verify records a definitive probe result. Transport failures must be retried separately.
func (a *Asset) Verify(token uuid.UUID, m Metadata, now time.Time) error {
	if a.State != Verifying || !a.holds(token, now) {
		return ErrLease
	}
	if !m.valid(a.Kind) || m.ETag != a.ETag || m.Bytes != a.Bytes {
		a.FailureCode = "invalid_media"
		a.move(Failed, now, now)
		return nil
	}
	a.Metadata = m
	a.VerifiedAt = now
	a.move(Ready, now, time.Time{})
	return nil
}

// Recycle requires a locked snapshot and a binding check in the same transaction.
// A late verification result must present its current lease token.
func (a *Asset) Recycle(bound bool, token uuid.UUID, now time.Time, margin time.Duration) error {
	if bound || margin < 0 || a.PutExpiresAt.IsZero() {
		return ErrState
	}
	switch a.State {
	case Ready, Failed, Expired:
	case Verifying:
		if !a.holds(token, now) {
			return ErrLease
		}
		a.FailureCode = "stale_target"
	default:
		return ErrState
	}
	a.scheduleRemoval(now, margin)
	return nil
}

// Cancel fences any in-flight verification. A bound draft requires a separate delete operation.
func (a *Asset) Cancel(now time.Time, margin time.Duration) error {
	if margin < 0 || a.PutExpiresAt.IsZero() {
		return ErrState
	}
	switch a.State {
	case Recycling:
		if a.FailureCode != "cancelled" {
			a.FailureCode = "cancelled"
			a.touch(now)
		}
		return nil
	case Pending, Verifying, Failed, Expired:
		a.FailureCode = "cancelled"
		a.scheduleRemoval(now, margin)
		return nil
	default:
		return ErrState
	}
}

func (a *Asset) scheduleRemoval(now time.Time, margin time.Duration) {
	earliest := a.PutExpiresAt.Add(margin)
	if now.After(earliest) {
		earliest = now
	}
	a.DeleteNotBefore = earliest
	a.move(Recycling, now, earliest)
}

func (a *Asset) FinishReclaim(token uuid.UUID, now time.Time) error {
	if a.State != Recycling || !a.holds(token, now) || a.DeleteNotBefore.IsZero() || now.Before(a.DeleteNotBefore) {
		return ErrLease
	}
	a.DeletedAt = now
	a.move(Deleted, now, time.Time{})
	return nil
}

// CompleteCover finalizes an internal, server-encoded JPEG; clients never receive a PUT grant.
func (a *Asset) CompleteCover(etag string, w, h int, now time.Time) error {
	if a.State != Pending || !now.Before(a.ConfirmDeadline) || (a.Kind != Cover && a.Kind != Generated) {
		return ErrState
	}
	m := Metadata{Bytes: a.DeclaredBytes, ETag: etag, ContentType: "image/jpeg", Width: w, Height: h}
	if !m.valid(a.Kind) {
		return ErrAsset
	}
	a.Metadata = m
	a.VerifiedAt = now
	a.move(Ready, now, time.Time{})
	return nil
}
