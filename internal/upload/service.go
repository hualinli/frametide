// Package upload coordinates authenticated, single-part video uploads.
package upload

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"

	"frametide/internal/apperr"
	"frametide/internal/media"
	"frametide/internal/platform/uow"
	"frametide/internal/video"
)

type Store interface {
	uow.UnitOfWork[Tx]
	Get(ctx context.Context, id int64) (media.Asset, error)
	List(ctx context.Context, owner, before int64, limit int) ([]media.Asset, error)
	Draft(ctx context.Context, id int64) (video.Video, error)
}

type Tx interface {
	Usage(context.Context, int64) (int64, int64, error)
	LockOwner(context.Context, int64) error
	FindRequest(context.Context, int64, uuid.UUID) (media.Asset, error)
	Lock(context.Context, int64) (media.Asset, error)
	Insert(context.Context, media.Asset) error
	TakeReservation(context.Context, media.Asset) error
	Save(context.Context, media.Asset, int64) error
	CreateDraft(context.Context, video.Video) error
	Bound(context.Context, int64) (bool, error)
	Due(context.Context, time.Time, int) ([]media.Asset, error)
}

type Objects interface {
	Bucket() string
	WriteCover(context.Context, media.Asset, []byte) (string, error)
	WriteSource(context.Context, media.Asset, io.ReadSeeker) (string, error)
	PutURL(context.Context, media.Asset) (string, error)
	Head(context.Context, media.Asset) (int64, string, error)
	Open(context.Context, media.Asset) (io.ReadCloser, error)
	Delete(context.Context, media.Asset) error
	GetURL(context.Context, media.Asset) (string, error)
}

type IDs interface{ Next() (int64, error) }
type Notifier interface {
	Queue(media.Asset)
	Changed(context.Context, int64)
}

type Service struct {
	store   Store
	objects Objects
	jobs    Notifier
	ids     IDs
	limits  media.Limits
}

func New(store Store, objects Objects, jobs Notifier, ids IDs, limits media.Limits) *Service {
	return &Service{store, objects, jobs, ids, limits}
}

type Grant struct {
	Asset media.Asset
	URL   string
}

func (s *Service) Apply(ctx context.Context, owner int64, request uuid.UUID, size int64) (Grant, error) {
	if request == uuid.Nil || size <= 0 || size > int64(s.limits.MaxMB)*1_000_000 {
		return Grant{}, apperr.InvalidUpload
	}
	var a media.Asset
	err := s.store.WithinTx(ctx, func(tx Tx) error {
		// Serialize new allocations per account, including the first request for an absent key.
		if err := tx.LockOwner(ctx, owner); err != nil {
			return err
		}
		prev, err := tx.FindRequest(ctx, owner, request)
		if err == nil {
			if prev.DeclaredBytes != size || prev.Kind != media.Source {
				return apperr.UploadConflict
			}
			a = prev
			return nil
		}
		if !errors.Is(err, apperr.NotFound) {
			return err
		}
		active, drafts, err := tx.Usage(ctx, owner)
		if err != nil {
			return err
		}
		if active >= int64(s.limits.Active) || active+drafts >= int64(s.limits.Drafts) {
			return apperr.Quota
		}
		id, err := s.ids.Next()
		if err != nil {
			return err
		}
		target, err := s.ids.Next()
		if err != nil {
			return err
		}
		a, err = media.NewUpload(media.Upload{ID: id, OwnerID: owner, TargetVideoID: target, RequestID: request, Kind: media.Source,
			DeclaredBytes: size, Bucket: s.objects.Bucket(), ObjectKey: "source/" + uuid.NewString() + ".mp4"}, time.Now().UTC())
		if err != nil {
			return apperr.InvalidUpload
		}
		return tx.Insert(ctx, a)
	})
	if err != nil {
		return Grant{}, err
	}
	grant := Grant{Asset: a}
	if a.State == media.Pending {
		if time.Until(a.PutExpiresAt) < time.Second {
			return Grant{}, apperr.UploadExpired
		}
		grant.URL, err = s.objects.PutURL(ctx, a)
	}
	return grant, err
}

func (s *Service) Get(ctx context.Context, owner, id int64) (media.Asset, error) {
	a, err := s.store.Get(ctx, id)
	if err != nil {
		return media.Asset{}, err
	}
	if a.OwnerID != owner || a.Kind != media.Source {
		return media.Asset{}, apperr.NotFound
	}
	return a, nil
}

func (s *Service) List(ctx context.Context, owner, before int64, limit int) ([]media.Asset, error) {
	return s.store.List(ctx, owner, before, limit)
}

const fallbackDelay = 30 * time.Second
const reclaimMargin = time.Minute

func (s *Service) Confirm(ctx context.Context, owner, id int64) (media.Asset, error) {
	a, err := s.Get(ctx, owner, id)
	if err != nil || a.State != media.Pending {
		return a, err
	}
	if !time.Now().Before(a.ConfirmDeadline) {
		return a, apperr.UploadExpired
	}
	size, etag, err := s.objects.Head(ctx, a)
	if err != nil {
		return a, err
	}
	changed := false
	err = s.store.WithinTx(ctx, func(tx Tx) error {
		current, err := tx.Lock(ctx, id)
		if err != nil {
			return err
		}
		a = current
		if a.OwnerID != owner {
			return apperr.NotFound
		}
		if a.State != media.Pending {
			return nil
		}
		now := time.Now().UTC()
		if err := a.Confirm(owner, size, etag, now, now.Add(fallbackDelay)); err != nil {
			return apperr.UploadConflict
		}
		changed = true
		return tx.Save(ctx, a, current.Revision)
	})
	if err == nil && changed {
		if a.State == media.Verifying {
			s.jobs.Queue(a)
		}
		s.jobs.Changed(ctx, id)
	}
	return a, err
}

func (s *Service) Cancel(ctx context.Context, owner, id int64) error {
	err := s.store.WithinTx(ctx, func(tx Tx) error {
		a, err := tx.Lock(ctx, id)
		if err != nil {
			return err
		}
		if a.OwnerID != owner || a.Kind != media.Source {
			return apperr.NotFound
		}
		if a.State == media.Deleted || a.FailureCode == "cancelled" {
			return nil
		}
		old := a.Revision
		if err := a.Cancel(time.Now().UTC(), reclaimMargin); err != nil {
			return apperr.UploadConflict
		}
		return tx.Save(ctx, a, old)
	})
	if err == nil {
		s.jobs.Changed(ctx, id)
	}
	return err
}

func (s *Service) Preview(ctx context.Context, owner, id int64) (string, error) {
	a, err := s.Get(ctx, owner, id)
	if err != nil {
		return "", err
	}
	if a.State != media.Ready {
		return "", apperr.UploadConflict
	}
	v, err := s.store.Draft(ctx, a.TargetVideoID)
	if err != nil {
		return "", err
	}
	if v.AuthorID != owner || v.Status != video.Draft || !v.CanPlay(owner, a) {
		return "", apperr.NotFound
	}
	return s.objects.GetURL(ctx, a)
}
