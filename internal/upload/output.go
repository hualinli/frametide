package upload

import (
	"context"
	"frametide/internal/media"
	"frametide/internal/platform/picture"
	"frametide/internal/video"
	"github.com/google/uuid"
	"log/slog"
	"time"
)

const staging media.Kind = "remux"

// Every server PUT is registered first. If cancelled or interrupted these
// pending reservations expire through the existing sweep and reclaim path.
func (s *Service) reserve(ctx context.Context, input media.Asset, kind media.Kind, size int64) (media.Asset, error) {
	id, err := s.ids.Next()
	if err != nil {
		return media.Asset{}, err
	}
	request := uuid.New()
	now := time.Now().UTC()
	deadline := now.Add(10 * time.Minute)
	key := "optimized/" + request.String() + ".mp4"
	if kind == media.Generated {
		key = "covers/" + request.String() + ".jpg"
	}
	a := media.Asset{Upload: media.Upload{ID: id, Kind: kind, OwnerID: input.OwnerID, TargetVideoID: input.TargetVideoID,
		RequestID: request, DeclaredBytes: size, Bucket: input.Bucket, ObjectKey: key, ExpectedVideoVersion: 1},
		State: media.Pending, Revision: 1, StateVersion: 1, CreatedAt: now, UpdatedAt: now,
		PutExpiresAt: deadline, ConfirmDeadline: deadline, NextCheckAt: deadline}
	if size <= 0 || size > media.MaxBytes {
		return media.Asset{}, media.ErrAsset
	}
	err = s.store.WithinTx(ctx, func(tx Tx) error { return tx.Insert(ctx, a) })
	return a, err
}

func (s *Service) cover(ctx context.Context, input media.Asset, frame []byte) (media.Asset, error) {
	data, w, h, err := picture.JPEG(frame, 1280)
	if err != nil {
		return media.Asset{}, err
	}
	a, err := s.reserve(ctx, input, media.Generated, int64(len(data)))
	if err != nil {
		return media.Asset{}, err
	}
	etag, err := s.objects.WriteCover(ctx, a, data)
	if err != nil {
		return media.Asset{}, err
	}
	err = a.CompleteCover(etag, w, h, time.Now().UTC())
	return a, err
}

type outputs struct {
	original         media.Metadata
	optimized, cover media.Asset
}

func (s *Service) prepare(ctx context.Context, source media.Asset, probe Inspector) (outputs, error) {
	var out outputs
	body, err := s.objects.Open(ctx, source)
	if err != nil {
		return out, err
	}
	result, err := probe.Prepare(ctx, body, source)
	body.Close()
	if result.Output != nil {
		defer result.Output.Close()
	}
	if err != nil {
		return out, err
	}
	out.original = result.Original
	if !out.original.ValidSource() {
		return out, nil
	}
	if result.Output != nil {
		a, e := s.reserve(ctx, source, staging, result.Optimized.Bytes)
		if e != nil {
			return out, e
		}
		a.Metadata = result.Optimized
		a.ETag, e = s.objects.WriteSource(ctx, a, result.Output)
		if e != nil {
			return out, e
		}
		if !a.ValidSource() {
			return out, media.ErrAsset
		}
		out.optimized = a
	}
	if len(result.Frame) > 0 {
		cover, e := s.cover(ctx, source, result.Frame)
		if e == nil {
			out.cover = cover
		} else {
			slog.Warn("initial cover deferred", "asset", source.ID, "error", e)
		}
	}
	return out, nil
}

// Preserve the upload ID, request ID and declared length for idempotent status
// reads. Only the storage key and actual metadata change. The obsolete key
// remains protected until the client's last PUT authorization expires.
func (o outputs) commit(ctx context.Context, tx Tx, a media.Asset, old int64, now time.Time) error {
	if a.State != media.Ready {
		return tx.Save(ctx, a, old)
	}
	if stage := o.optimized; stage.ID != 0 {
		if err := tx.TakeReservation(ctx, stage); err != nil {
			return err
		}
		obsolete := a
		obsolete.ID, obsolete.RequestID, obsolete.Kind = stage.ID, stage.RequestID, staging
		obsolete.Revision, obsolete.StateVersion = 1, 1
		if err := obsolete.Recycle(false, uuid.Nil, now, reclaimMargin); err != nil {
			return err
		}
		a.ObjectKey, a.Metadata = stage.ObjectKey, stage.Metadata
		if err := tx.Save(ctx, a, old); err != nil {
			return err
		}
		if err := tx.Insert(ctx, obsolete); err != nil {
			return err
		}
	} else if err := tx.Save(ctx, a, old); err != nil {
		return err
	}
	draft, err := video.NewDraft(a, now)
	if err != nil {
		return err
	}
	if c := o.cover; c.ID != 0 {
		if err = tx.Save(ctx, c, 1); err != nil {
			return err
		}
		if _, err = draft.Replace(a.OwnerID, media.Generated, c, now); err != nil {
			return err
		}
	}
	return tx.CreateDraft(ctx, draft)
}
