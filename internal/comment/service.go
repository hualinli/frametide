// Package comment owns discussion rules and transaction boundaries.
package comment

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"frametide/internal/apperr"
	"frametide/internal/platform/uow"
)

type Comment struct {
	ID, VideoID, AuthorID, RootID, ParentID int64
	RequestID                               uuid.UUID
	Body                                    string
	Likes                                   int64
	CreatedAt, DeletedAt                    time.Time
}
type Tx interface {
	LockActor(int64) error
	PublicAuthor(int64) (int64, error)
	Find(int64, uuid.UUID) (Comment, bool, error)
	Target(videoID, id int64, exclusive bool) (Comment, error)
	Insert(Comment) error
	Remove(Comment, time.Time) error
	Liked(int64, int64) (bool, error)
	SetLike(Comment, int64, bool, time.Time) error
}
type IDs interface{ Next() (int64, error) }
type Service struct {
	DB  uow.UnitOfWork[Tx]
	IDs IDs
}

func (c Comment) CanRemove(actor, owner int64) bool {
	return actor > 0 && (actor == owner || actor == c.AuthorID)
}
func (c Comment) root() int64 {
	if c.RootID > 0 {
		return c.RootID
	}
	return c.ID
}
func normalize(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" || !utf8.ValidString(body) || utf8.RuneCountInString(body) > 500 || strings.ContainsRune(body, 0) {
		return "", apperr.InvalidComment
	}
	return body, nil
}
func (s Service) Create(ctx context.Context, actor, video, parent int64, key uuid.UUID, raw string) (int64, error) {
	body, err := normalize(raw)
	if err != nil || key == uuid.Nil || actor <= 0 || video <= 0 || parent < 0 {
		return 0, apperr.InvalidComment
	}
	var id int64
	err = s.DB.WithinTx(ctx, func(tx Tx) error {
		if err := tx.LockActor(actor); err != nil {
			return err
		}
		if _, err := tx.PublicAuthor(video); err != nil {
			return err
		}
		existing, found, err := tx.Find(actor, key)
		if err != nil {
			return err
		}
		if found {
			if !existing.DeletedAt.IsZero() || existing.VideoID != video || existing.ParentID != parent || existing.Body != body {
				return apperr.CommentConflict
			}
			id = existing.ID
			return nil
		}
		var root int64
		if parent > 0 {
			target, err := tx.Target(video, parent, false)
			if err != nil {
				return err
			}
			if !target.DeletedAt.IsZero() || target.VideoID != video {
				return apperr.NotFound
			}
			root = target.root()
		}
		id, err = s.IDs.Next()
		if err != nil {
			return err
		}
		return tx.Insert(Comment{ID: id, AuthorID: actor, VideoID: video, RootID: root, ParentID: parent, Body: body, RequestID: key, CreatedAt: time.Now().UTC().Truncate(time.Microsecond)})
	})
	return id, err
}
func (s Service) Remove(ctx context.Context, actor, video, id int64) error {
	return s.DB.WithinTx(ctx, func(tx Tx) error {
		owner, err := tx.PublicAuthor(video)
		if err != nil {
			return err
		}
		c, err := tx.Target(video, id, true)
		if err != nil {
			return err
		}
		if !c.CanRemove(actor, owner) || c.VideoID != video {
			return apperr.NotFound
		}
		if !c.DeletedAt.IsZero() {
			return nil
		}
		return tx.Remove(c, time.Now().UTC())
	})
}
func (s Service) Like(ctx context.Context, actor, video, id int64, on bool) (int64, error) {
	var count int64
	err := s.DB.WithinTx(ctx, func(tx Tx) error {
		if _, err := tx.PublicAuthor(video); err != nil {
			return err
		}
		c, err := tx.Target(video, id, true)
		if err != nil {
			return err
		}
		if !c.DeletedAt.IsZero() || c.VideoID != video {
			return apperr.NotFound
		}
		count = c.Likes
		liked, err := tx.Liked(actor, id)
		if err != nil || liked == on {
			return err
		}
		if on {
			count++
		} else {
			if count == 0 {
				return apperr.CommentConflict
			}
			count--
		}
		c.Likes = count
		return tx.SetLike(c, actor, on, time.Now().UTC())
	})
	return count, err
}
