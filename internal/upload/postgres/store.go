// Package postgres binds the upload use case to one PostgreSQL transaction.
package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"frametide/internal/apperr"
	"frametide/internal/media"
	"frametide/internal/upload"
	"frametide/internal/video"
)

// Separate rows from the domain. Explicit column lists prevent automatic GORM writes.
type assetRow struct {
	ID, OwnerID, TargetVideoID, ExpectedVideoVersion    int64
	UploadRequestID                                     uuid.UUID
	Bucket, ObjectKey, Kind, State                      string
	StateVersion, Revision, DeclaredBytes, ActualBytes  int64
	ContentType, Etag                                   string
	Width, Height                                       int
	DurationMS                                          int `gorm:"column:duration_ms"`
	VideoCodec, AudioCodec, FailureCode                 string
	CreatedAt, UpdatedAt, PutExpiresAt, ConfirmDeadline time.Time
	VerifiedAt, DeleteNotBefore, DeletedAt, NextCheckAt time.Time
	LeaseToken                                          uuid.UUID
	LeaseUntil                                          time.Time
	Attempts                                            int
}

func (r assetRow) model() media.Asset {
	return media.Asset{
		Upload: media.Upload{ID: r.ID, OwnerID: r.OwnerID, TargetVideoID: r.TargetVideoID, ExpectedVideoVersion: r.ExpectedVideoVersion,
			RequestID: r.UploadRequestID, Bucket: r.Bucket, ObjectKey: r.ObjectKey, Kind: media.Kind(r.Kind), DeclaredBytes: r.DeclaredBytes},
		Metadata: media.Metadata{Bytes: r.ActualBytes, ETag: r.Etag, ContentType: r.ContentType, Width: r.Width, Height: r.Height, DurationMS: r.DurationMS, VideoCodec: r.VideoCodec, AudioCodec: r.AudioCodec},
		State:    media.State(r.State), StateVersion: r.StateVersion, Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, PutExpiresAt: r.PutExpiresAt, ConfirmDeadline: r.ConfirmDeadline,
		VerifiedAt: r.VerifiedAt, DeleteNotBefore: r.DeleteNotBefore, DeletedAt: r.DeletedAt, NextCheckAt: r.NextCheckAt, LeaseToken: r.LeaseToken, LeaseUntil: r.LeaseUntil, Attempts: r.Attempts, FailureCode: r.FailureCode}
}

func nullable[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

func dbError(err error) error {
	if err == nil {
		return nil
	}
	var known *apperr.Error
	if errors.As(err, &known) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, media.ErrLease) || errors.Is(err, media.ErrState) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.NotFound
	}
	return apperr.Unavailable
}

type Store struct{ db *gorm.DB }
type tx struct{ db *gorm.DB }

func New(db *gorm.DB) *Store { return &Store{db} }

func (s *Store) WithinTx(ctx context.Context, fn func(upload.Tx) error) error {
	return dbError(s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error { return fn(tx{db}) }))
}

var lock = clause.Locking{Strength: "UPDATE"}

func (t tx) LockOwner(ctx context.Context, id int64) error {
	var user struct{ ID int64 }
	return dbError(t.db.WithContext(ctx).Table("users").Clauses(lock).Select("id").Where("id=?", id).Take(&user).Error)
}

func read(db *gorm.DB) (media.Asset, error) {
	var row assetRow
	err := db.Table("media_assets").Take(&row).Error
	return row.model(), dbError(err)
}

func (t tx) FindRequest(ctx context.Context, owner int64, request uuid.UUID) (media.Asset, error) {
	return read(t.db.WithContext(ctx).Where("owner_id=? AND upload_request_id=?", owner, request))
}

func (t tx) Lock(ctx context.Context, id int64) (media.Asset, error) {
	return read(t.db.WithContext(ctx).Clauses(lock).Where("id=?", id))
}

func (s *Store) Get(ctx context.Context, id int64) (media.Asset, error) {
	return read(s.db.WithContext(ctx).Where("id=?", id))
}

func readMany(db *gorm.DB, limit int) ([]media.Asset, error) {
	var rows []assetRow
	if err := db.Table("media_assets").Limit(limit).Find(&rows).Error; err != nil {
		return nil, dbError(err)
	}
	result := make([]media.Asset, len(rows))
	for i, r := range rows {
		result[i] = r.model()
	}
	return result, nil
}

func (s *Store) List(ctx context.Context, owner, before int64, limit int) ([]media.Asset, error) {
	db := s.db.WithContext(ctx).Where("owner_id=? AND kind=? AND state NOT IN ?", owner, media.Source, []string{"deleted", "expired"}).
		Where("failure_code IS DISTINCT FROM 'cancelled' AND (state <> 'recycling' OR failure_code IS NOT NULL)").Where("state <> 'ready' OR EXISTS (SELECT 1 FROM videos WHERE source_media_id=media_assets.id AND status='draft')").Order("id DESC")
	if before > 0 {
		db = db.Where("id < ?", before)
	}
	return readMany(db, limit)
}

func (t tx) Due(ctx context.Context, now time.Time, limit int) ([]media.Asset, error) {
	return readMany(t.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where("next_check_at <= ? AND (lease_until IS NULL OR lease_until <= ?)", now, now).Order("next_check_at,id"), limit)
}

func (t tx) Bound(ctx context.Context, id int64) (bool, error) {
	var exists bool
	err := t.db.WithContext(ctx).Raw("SELECT EXISTS(SELECT 1 FROM videos WHERE source_media_id=? OR cover_media_id=? OR generated_cover_media_id=?)", id, id, id).Scan(&exists).Error
	return exists, dbError(err)
}

func (t tx) Insert(ctx context.Context, a media.Asset) error {
	return dbError(t.db.WithContext(ctx).Table("media_assets").Create(map[string]any{
		"id": a.ID, "owner_id": a.OwnerID, "target_video_id": a.TargetVideoID, "upload_request_id": a.RequestID, "kind": a.Kind, "bucket": a.Bucket, "object_key": a.ObjectKey,
		"expected_video_version": nullable(a.ExpectedVideoVersion), "declared_bytes": a.DeclaredBytes, "state": a.State, "revision": a.Revision, "state_version": a.StateVersion, "created_at": a.CreatedAt, "updated_at": a.UpdatedAt,
		"put_expires_at": a.PutExpiresAt, "confirm_deadline": a.ConfirmDeadline, "next_check_at": nullable(a.NextCheckAt), "delete_not_before": nullable(a.DeleteNotBefore), "attempts": a.Attempts,
	}).Error)
}

func (t tx) Save(ctx context.Context, a media.Asset, old int64) error {
	result := t.db.WithContext(ctx).Table("media_assets").Where("id=? AND revision=?", a.ID, old).Updates(map[string]any{
		"object_key": a.ObjectKey, "state": a.State, "state_version": a.StateVersion, "revision": a.Revision, "updated_at": a.UpdatedAt,
		"put_expires_at": a.PutExpiresAt, "next_check_at": nullable(a.NextCheckAt), "lease_token": nullable(a.LeaseToken), "lease_until": nullable(a.LeaseUntil), "attempts": a.Attempts,
		"delete_not_before": nullable(a.DeleteNotBefore), "deleted_at": nullable(a.DeletedAt), "failure_code": nullable(a.FailureCode), "actual_bytes": nullable(a.Bytes),
		"content_type": nullable(a.ContentType), "etag": nullable(a.ETag), "width": nullable(a.Width), "height": nullable(a.Height), "duration_ms": nullable(a.DurationMS),
		"video_codec": nullable(a.VideoCodec), "audio_codec": nullable(a.AudioCodec), "verified_at": nullable(a.VerifiedAt),
	})
	if result.Error != nil {
		return dbError(result.Error)
	}
	if result.RowsAffected != 1 {
		return apperr.UploadConflict
	}
	return nil
}

func (t tx) CreateDraft(ctx context.Context, v video.Video) error {
	var due any = v.CreatedAt
	if v.GeneratedID != 0 {
		due = nil
	}
	return dbError(t.db.WithContext(ctx).Table("videos").Create(map[string]any{
		"id": v.ID, "author_id": v.AuthorID, "cover_due_at": due, "generated_cover_media_id": nullable(v.GeneratedID), "source_media_id": v.SourceID, "title": v.Title, "description": v.Description, "status": v.Status, "visibility": v.Visibility,
		"moderation": v.Moderation, "version": v.Version, "created_at": v.CreatedAt, "updated_at": v.UpdatedAt,
	}).Error)
}

func (s *Store) Draft(ctx context.Context, id int64) (video.Video, error) {
	var r struct {
		ID, AuthorID, SourceMediaID    int64
		Status, Visibility, Moderation string
	}
	err := s.db.WithContext(ctx).Table("videos").Select("id,author_id,source_media_id,status,visibility,moderation").Where("id=?", id).Take(&r).Error
	return video.Video{ID: r.ID, AuthorID: r.AuthorID, SourceID: r.SourceMediaID, Status: video.Status(r.Status), Visibility: video.Visibility(r.Visibility), Moderation: video.Moderation(r.Moderation)}, dbError(err)
}

// One statement takes a consistent snapshot across the worker's verifying-to-draft transition.
func (t tx) Usage(ctx context.Context, id int64) (int64, int64, error) {
	var r struct{ Active, Drafts int64 }
	err := t.db.WithContext(ctx).Raw(`SELECT
 (SELECT count(*) FROM media_assets WHERE owner_id=? AND kind='source' AND state IN ('pending','verifying')) AS active,
 (SELECT count(*) FROM videos WHERE author_id=? AND status='draft') AS drafts`, id, id).Scan(&r).Error
	return r.Active, r.Drafts, dbError(err)
}

// Bind the asset repository to an existing transaction owned by the video adapter.
func Bind(db *gorm.DB) upload.Tx { return tx{db} }
func Assets(db *gorm.DB, ids []int64) ([]media.Asset, error) {
	return readMany(db.Where("id IN ?", ids), len(ids))
}

// The reservation is deleted only within the transaction that binds the
// optimized key and registers the old key for deferred cleanup.
func (t tx) TakeReservation(ctx context.Context, a media.Asset) error {
	r := t.db.WithContext(ctx).Exec(`DELETE FROM media_assets WHERE id=? AND owner_id=? AND target_video_id=? AND state=? AND revision=? AND bucket=? AND object_key=? AND kind=?`, a.ID, a.OwnerID, a.TargetVideoID, media.Pending, a.Revision, a.Bucket, a.ObjectKey, a.Kind)
	if r.Error != nil {
		return dbError(r.Error)
	}
	if r.RowsAffected != 1 {
		return apperr.UploadConflict
	}
	return nil
}
