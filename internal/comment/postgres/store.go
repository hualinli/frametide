// Package postgres binds comment writes and derived counters to one transaction.
package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"frametide/internal/apperr"
	"frametide/internal/comment"
	counts "frametide/internal/counter/postgres"
	"frametide/internal/outbox"
	outboxpg "frametide/internal/outbox/postgres"
	"frametide/internal/video"
)

type Store struct{ db *gorm.DB }
type tx struct {
	db       *gorm.DB
	readOnly bool
}

func New(db *gorm.DB) *Store { return &Store{db} }
func failure(err error) error {
	var public *apperr.Error
	if err == nil || errors.As(err, &public) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.NotFound
	}
	return apperr.Unavailable
}
func (s *Store) WithinTx(ctx context.Context, fn func(comment.Tx) error) error {
	return failure(s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error { return fn(tx{db: db}) }))
}
func (t tx) LockActor(id int64) error {
	var actor struct{ ID int64 }
	r := t.db.Raw("SELECT id FROM users WHERE id=? FOR NO KEY UPDATE", id).Scan(&actor)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return apperr.NotFound
	}
	return nil
}

// SHARE allows independent commenters while serializing with moderation and visibility changes.
func (t tx) PublicAuthor(id int64) (int64, error) {
	var v video.Video
	q := t.db.Raw("SELECT author_id,status,visibility,moderation FROM videos WHERE id=?"+t.lock(false), id).Scan(&v)
	if q.Error != nil {
		return 0, q.Error
	}
	if q.RowsAffected != 1 || v.PublicContribution() != 1 {
		return 0, apperr.NotFound
	}
	return v.AuthorID, nil
}
func (t tx) Find(actor int64, key uuid.UUID) (comment.Comment, bool, error) {
	var c comment.Comment
	r := t.db.Raw("SELECT * FROM comments WHERE author_id=? AND request_id=?", actor, key).Scan(&c)
	return c, r.RowsAffected == 1, r.Error
}
func (t tx) lock(exclusive bool) string {
	if t.readOnly {
		return ""
	}
	if exclusive {
		return " FOR UPDATE"
	}
	return " FOR SHARE"
}
func (t tx) Target(video, id int64, exclusive bool) (comment.Comment, error) {
	var c comment.Comment
	r := t.db.Raw("SELECT * FROM comments WHERE video_id=? AND id=?"+t.lock(exclusive), video, id).Scan(&c)
	if r.Error != nil {
		return c, r.Error
	}
	if r.RowsAffected == 0 {
		return c, apperr.NotFound
	}
	return c, nil
}
func optional(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}
func (t tx) Insert(c comment.Comment) error {
	r := t.db.Exec(`INSERT INTO comments(id,author_id,video_id,request_id,root_id,parent_id,body,created_at,likes)
 VALUES(?,?,?,?,?,?,?,?,0)`, c.ID, c.AuthorID, c.VideoID, c.RequestID, optional(c.RootID), optional(c.ParentID), c.Body, c.CreatedAt)
	if r.Error != nil {
		return r.Error
	}
	return counts.Comment(t.db, c.VideoID, c.RootID, c.AuthorID, true)
}
func (t tx) Remove(c comment.Comment, now time.Time) error {
	r := t.db.Exec("UPDATE comments SET deleted_at=?,body='',likes=0 WHERE id=? AND deleted_at IS NULL", now, c.ID)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return apperr.CommentConflict
	}
	return counts.Comment(t.db, c.VideoID, c.RootID, c.AuthorID, false)
}

func (s *Store) Visible(ctx context.Context, video, id int64) (bool, error) {
	var visible bool
	err := s.db.WithContext(ctx).Raw(`SELECT EXISTS(SELECT 1 FROM comments c JOIN videos v ON v.id=c.video_id
 WHERE c.id=? AND c.video_id=? AND c.deleted_at IS NULL AND v.status='published' AND v.visibility='public' AND v.moderation='normal')`, id, video).Scan(&visible).Error
	return visible, failure(err)
}

func (t tx) Append(ctx context.Context, event outbox.Event) error {
	return outboxpg.Append(ctx, t.db, event)
}

// The deletion flag is irreversible. Rechecking it here protects live comments
// even if a malformed message carries a valid comment ID.
func (s *Store) PurgeBatch(ctx context.Context, id int64, limit int) (int64, error) {
	r := s.db.WithContext(ctx).Exec(`DELETE FROM comment_likes WHERE comment_id=? AND user_id IN (
 SELECT user_id FROM comment_likes WHERE comment_id=? ORDER BY user_id LIMIT ?)
 AND EXISTS (SELECT 1 FROM comments WHERE id=? AND deleted_at IS NOT NULL)`, id, id, limit, id)
	return r.RowsAffected, r.Error
}
