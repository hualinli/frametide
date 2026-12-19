package video

import (
	"context"
	"io"
	"time"

	"github.com/google/uuid"

	"frametide/internal/apperr"
	"frametide/internal/media"
	"frametide/internal/outbox"
	"frametide/internal/platform/uow"
)

type Tx interface {
	outbox.Appender
	LockVideo(context.Context, int64) (Video, error)
	SaveVideo(context.Context, Video, int64) error
	AdjustStats(context.Context, int64, int64, int64, bool) error
	ClaimCover(context.Context, time.Time, time.Time) (Video, error)
	Lock(context.Context, int64) (media.Asset, error)
	Insert(context.Context, media.Asset) error
	Save(context.Context, media.Asset, int64) error
	Bound(context.Context, int64) (bool, error)
}
type Store interface {
	PlaybackSources(context.Context, []int64) ([]Item, error)
	uow.UnitOfWork[Tx]
	Query(context.Context, Filter) ([]Item, error)
}
type Objects interface {
	Bucket() string
	Open(context.Context, media.Asset) (io.ReadCloser, error)
	GetURL(context.Context, media.Asset) (string, error)
	WriteCover(context.Context, media.Asset, []byte) (string, error)
}
type IDs interface{ Next() (int64, error) }
type Notifier interface{ Queue(media.Asset) }
type Service struct {
	store   Store
	objects Objects
	ids     IDs
	jobs    Notifier
	slots   chan struct{}
	limits  media.Limits
}

func NewService(store Store, objects Objects, ids IDs, jobs Notifier, limits media.Limits) *Service {
	return &Service{store, objects, ids, jobs, make(chan struct{}, 2), limits}
}
func owned(ctx context.Context, tx Tx, owner, id, expected int64) (Video, error) {
	v, err := tx.LockVideo(ctx, id)
	if err != nil {
		return Video{}, err
	}
	if v.AuthorID != owner || v.Status == Deleted {
		return Video{}, apperr.NotFound
	}
	if v.Version != expected {
		return Video{}, apperr.VideoConflict
	}
	return v, nil
}

type mutation func(Tx, *Video, time.Time) ([]int64, error)

// Detach first, mark all unused assets in the same transaction and notify after commit.
func (s *Service) change(ctx context.Context, owner, id, version int64, apply mutation) error {
	return s.mutate(ctx, owner, id, version, false, apply)
}
func (s *Service) mutate(ctx context.Context, owner, id, version int64, deleting bool, apply mutation) error {
	var tasks []media.Asset
	err := s.store.WithinTx(ctx, func(tx Tx) error {
		tasks = nil
		v, err := tx.LockVideo(ctx, id)
		if err == nil {
			if v.AuthorID != owner {
				return apperr.NotFound
			}
			if v.Status == Deleted {
				if deleting {
					return nil
				}
				return apperr.NotFound
			}
			if v.Version != version {
				return apperr.VideoConflict
			}
		}
		if err != nil {
			return err
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		wasPublic := !v.FirstPublicAt.IsZero()
		before := v.PublicContribution()
		detached, err := apply(tx, &v, now)
		if err != nil {
			return err
		}
		if v.Version == version {
			return nil
		}
		if err = tx.SaveVideo(ctx, v, version); err != nil {
			return err
		}
		if err = tx.AdjustStats(ctx, v.AuthorID, v.ID, v.PublicContribution()-before, v.Status == Deleted); err != nil {
			return err
		}
		if !wasPublic && !v.FirstPublicAt.IsZero() {
			eventID, err := s.ids.Next()
			if err != nil {
				return err
			}
			event, err := v.publication(eventID)
			if err != nil {
				return err
			}
			if err = tx.Append(ctx, event); err != nil {
				return err
			}
		}
		for _, aid := range detached {
			if aid == 0 {
				continue
			}
			a, e := tx.Lock(ctx, aid)
			if e != nil {
				return e
			}
			if a.TargetVideoID != id || a.OwnerID != owner {
				return apperr.VideoConflict
			}
			bound, e := tx.Bound(ctx, aid)
			if e != nil {
				return e
			}
			old := a.Revision
			if a.Recycle(bound, uuid.Nil, now, time.Minute) != nil {
				return apperr.VideoConflict
			}
			if e = tx.Save(ctx, a, old); e != nil {
				return e
			}
			if !a.DeleteNotBefore.After(now) {
				tasks = append(tasks, a)
			}
		}
		return nil
	})
	if err == nil {
		for _, a := range tasks {
			s.jobs.Queue(a)
		}
	}
	return err
}
func (s *Service) Edit(ctx context.Context, owner, id, version int64, title, description string) error {
	return s.change(ctx, owner, id, version, func(_ Tx, v *Video, now time.Time) ([]int64, error) {
		if v.Edit(owner, version, title, description, now) != nil {
			return nil, apperr.VideoInvalid
		}
		return nil, nil
	})
}

func (s *Service) Publish(ctx context.Context, owner, id, version int64, title, description string, scope Visibility) error {
	return s.change(ctx, owner, id, version, func(tx Tx, v *Video, now time.Time) ([]int64, error) {
		if v.Status != Draft {
			return nil, apperr.VideoConflict
		}
		if err := v.setText(title, description, true); err != nil {
			return nil, apperr.VideoInvalid
		}
		if v.ActiveCover() == 0 {
			return nil, apperr.CoverInvalid
		}
		cover, err := tx.Lock(ctx, v.ActiveCover())
		if err != nil {
			return nil, err
		}
		kind := media.Generated
		if v.CoverID != 0 {
			kind = media.Cover
		}
		if !v.matches(cover, kind) {
			return nil, apperr.CoverInvalid
		}
		source, err := tx.Lock(ctx, v.SourceID)
		if err != nil {
			return nil, err
		}
		if _, err = v.Publish(owner, version, scope, source, now); err != nil {
			return nil, apperr.VideoConflict
		}
		return nil, nil
	})
}
func (s *Service) Visibility(ctx context.Context, owner, id, version int64, scope Visibility) error {
	return s.change(ctx, owner, id, version, func(_ Tx, v *Video, now time.Time) ([]int64, error) {
		if v.SetVisibility(owner, version, scope, now) != nil {
			return nil, apperr.VideoConflict
		}
		return nil, nil
	})
}
func (s *Service) Restore(ctx context.Context, owner, id, version int64) error {
	return s.change(ctx, owner, id, version, func(tx Tx, v *Video, now time.Time) ([]int64, error) {
		if v.GeneratedID == 0 {
			return nil, apperr.CoverInvalid
		}
		a, err := tx.Lock(ctx, v.GeneratedID)
		if err != nil {
			return nil, err
		}
		if !v.matches(a, media.Generated) {
			return nil, apperr.CoverInvalid
		}
		old := v.CoverID
		if old != 0 {
			v.CoverID = 0
			v.touch(now)
		}
		return []int64{old}, nil
	})
}
func (s *Service) Delete(ctx context.Context, owner, id, version int64) error {
	return s.mutate(ctx, owner, id, version, true, func(_ Tx, v *Video, now time.Time) ([]int64, error) {
		ids, err := v.Delete(owner, version, now)
		if err != nil {
			return nil, apperr.VideoConflict
		}
		return ids, nil
	})
}

func (s *Service) Limits() media.Limits { return s.limits }
