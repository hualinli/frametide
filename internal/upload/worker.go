package upload

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"

	"frametide/internal/apperr"
	"frametide/internal/media"
	"frametide/internal/video"
)

type Inspector interface {
	Inspect(context.Context, io.Reader, media.Asset) (media.Metadata, error)
}

// A task is only a hint. The current state, object key and lease come from PostgreSQL.
type Task struct {
	ID         int64       `json:"media_id,string"`
	State      media.State `json:"state"`
	Generation int64       `json:"generation"`
}

func (s *Service) Process(ctx context.Context, task Task, probe Inspector) error {
	var a media.Asset
	token := uuid.New()
	err := s.store.WithinTx(ctx, func(tx Tx) error {
		current, err := tx.Lock(ctx, task.ID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		a = current
		if (a.Kind != media.Source && task.State != media.Recycling) || a.Bucket != s.objects.Bucket() {
			return media.ErrState
		}
		if err := a.Claim(task.State, task.Generation, token, now, now.Add(2*time.Minute)); err != nil {
			return err
		}
		if task.State == media.Recycling {
			bound, err := tx.Bound(ctx, a.ID)
			if err != nil {
				return err
			}
			if bound {
				return media.ErrState
			}
		}
		return tx.Save(ctx, a, current.Revision)
	})
	if errors.Is(err, media.ErrLease) || errors.Is(err, apperr.NotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	// Perform remote I/O after releasing the row lock. Transient failures leave a
	// durable due time and a bounded lease so the scanner can recover the work.
	var metadata media.Metadata
	work, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	switch a.State {
	case media.Verifying:
		body, err := s.objects.Open(work, a)
		if err != nil {
			return err
		}
		metadata, err = probe.Inspect(work, body, a)
		body.Close()
		if err != nil {
			return err
		}
	case media.Recycling:
		if err := s.objects.Delete(work, a); err != nil {
			return err
		}
	default:
		return media.ErrState
	}
	err = s.store.WithinTx(ctx, func(tx Tx) error {
		current, err := tx.Lock(ctx, a.ID)
		if err != nil {
			return err
		}
		if current.State != task.State || current.StateVersion != task.Generation {
			return media.ErrLease
		}
		old := current.Revision
		now := time.Now().UTC()
		if current.State == media.Recycling {
			if err := current.FinishReclaim(token, now); err != nil {
				return err
			}
		} else {
			if err := current.Verify(token, metadata, now); err != nil {
				return err
			}
		}
		if err := tx.Save(ctx, current, old); err != nil {
			return err
		}
		if current.State != media.Ready {
			return nil
		}
		draft, err := video.NewDraft(current, now)
		if err != nil {
			return err
		}
		return tx.CreateDraft(ctx, draft)
	})
	if errors.Is(err, media.ErrLease) {
		return nil
	}
	if err == nil {
		s.jobs.Changed(ctx, a.ID)
	}
	return err
}

// Sweep repairs missing notifications and advances failed/expired uploads.
// Calls to Kafka occur only after the batch's state changes have committed.
func (s *Service) Sweep(ctx context.Context) error {
	var tasks []media.Asset
	err := s.store.WithinTx(ctx, func(tx Tx) error {
		now := time.Now().UTC()
		rows, err := tx.Due(ctx, now, 50)
		if err != nil {
			return err
		}
		tasks = nil
		for _, a := range rows {
			old := a.Revision
			if a.State == media.Pending {
				if err := a.Expire(now); err != nil {
					return err
				}
			}
			if a.State == media.Failed || a.State == media.Expired {
				if err := a.Recycle(false, uuid.Nil, now, reclaimMargin); err != nil {
					return err
				}
			}
			if a.State == media.Verifying || (a.State == media.Recycling && !now.Before(a.DeleteNotBefore)) {
				delay := fallbackDelay << min(a.Attempts, 4)
				if err := a.Reschedule(now, now.Add(delay)); err != nil {
					return err
				}
				tasks = append(tasks, a)
			}
			if old != a.Revision {
				if err := tx.Save(ctx, a, old); err != nil {
					return err
				}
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
