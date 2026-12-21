package postgres

import (
	"context"
	"errors"
	"time"

	"frametide/internal/apperr"
	counts "frametide/internal/counter/postgres"
	"frametide/internal/outbox"
	outboxpg "frametide/internal/outbox/postgres"
	"frametide/internal/upload"
	assetpg "frametide/internal/upload/postgres"
	"frametide/internal/video"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Store struct{ db *gorm.DB }

func New(db *gorm.DB) *Store { return &Store{db} }

type tx struct {
	upload.Tx
	db *gorm.DB
}

func (t tx) Append(ctx context.Context, event outbox.Event) error {
	return outboxpg.Append(ctx, t.db, event)
}
func dbError(err error) error {
	var public *apperr.Error
	if err == nil || errors.As(err, &public) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.NotFound
	}
	return apperr.Unavailable
}
func (s *Store) WithinTx(ctx context.Context, f func(video.Tx) error) error {
	return dbError(s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error { return f(tx{assetpg.Bind(db), db}) }))
}

type row struct {
	CommentCount                                       int64
	Views                                              int64
	video.Video                                        `gorm:"embedded"`
	SourceMediaID, CoverMediaID, GeneratedCoverMediaID int64
	Username                                           string
}

func (r row) model() video.Video {
	v := r.Video
	v.SourceID, v.CoverID, v.GeneratedID = r.SourceMediaID, r.CoverMediaID, r.GeneratedCoverMediaID
	return v
}
func (t tx) LockVideo(ctx context.Context, id int64) (video.Video, error) {
	var r row
	err := t.db.WithContext(ctx).Table("videos").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", id).Take(&r).Error
	return r.model(), dbError(err)
}
func (t tx) ClaimCover(ctx context.Context, now, next time.Time) (video.Video, error) {
	var r row
	db := t.db.WithContext(ctx).Table("videos")
	err := db.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where("cover_due_at<=?", now).Order("cover_due_at,id").Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return video.Video{}, nil
	}
	if err != nil {
		return video.Video{}, dbError(err)
	}
	return r.model(), dbError(t.db.WithContext(ctx).Table("videos").Where("id=?", r.ID).Update("cover_due_at", next).Error)
}
func nullable[T comparable](v T) any {
	var z T
	if v == z {
		return nil
	}
	return v
}
func (t tx) SaveVideo(ctx context.Context, v video.Video, expected int64) error {
	values := map[string]any{"source_media_id": nullable(v.SourceID), "cover_media_id": nullable(v.CoverID), "generated_cover_media_id": nullable(v.GeneratedID), "status": v.Status, "visibility": v.Visibility, "title": v.Title, "description": v.Description, "version": v.Version, "updated_at": v.UpdatedAt, "published_at": nullable(v.PublishedAt), "first_public_at": nullable(v.FirstPublicAt), "deleted_at": nullable(v.DeletedAt)}
	if v.GeneratedID != 0 || v.Status == video.Deleted {
		values["cover_due_at"] = nil
	}
	result := t.db.WithContext(ctx).Table("videos").Where("id=? AND version=?", v.ID, expected).Updates(values)
	if result.Error != nil {
		return dbError(result.Error)
	}
	if result.RowsAffected != 1 {
		return apperr.VideoConflict
	}
	return nil
}

// The caller holds the video row lock, shared with the like projection.
func (t tx) AdjustStats(ctx context.Context, author, id, visibleDelta int64, deleting bool) error {
	var n int64
	db := t.db.WithContext(ctx)
	if deleting {
		if err := db.Raw("SELECT n FROM video_like_counts WHERE video_id=?", id).Scan(&n).Error; err != nil {
			return err
		}
	}
	return counts.User(db, author, 0, visibleDelta, -n)
}
