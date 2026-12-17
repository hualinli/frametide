package video

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"frametide/internal/apperr"
	"frametide/internal/media"
)

const MaxCoverBytes = 5_000_000

// Decode dimensions before allocating pixels. Always emit a fresh JPEG.
func normalize(raw []byte) ([]byte, int, int, error) {
	if len(raw) == 0 || len(raw) > MaxCoverBytes {
		return nil, 0, 0, apperr.CoverInvalid
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "jpeg" && format != "png" && format != "webp") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16_000_000 {
		return nil, 0, 0, apperr.CoverInvalid
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, apperr.CoverInvalid
	}
	w, h := cfg.Width, cfg.Height
	if size := max(w, h); size > 1280 {
		w, h = max(1, 1280*w/size), max(1, 1280*h/size)
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		src = dst
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, src, &jpeg.Options{Quality: 86}) != nil {
		return nil, 0, 0, apperr.CoverInvalid
	}
	return buf.Bytes(), w, h, nil
}

type FrameExtractor interface {
	Frame(context.Context, io.Reader, int) ([]byte, error)
}

// Reserve a unique, expiring key before writing. A crash, failed PUT or stale
// video version leaves a pending asset that the regular sweeper can reclaim.
func (s *Service) Cover(ctx context.Context, owner, id, version int64, raw []byte) error {
	if len(raw) > s.limits.CoverMB*1_000_000 {
		return apperr.CoverInvalid
	}
	return s.attach(ctx, owner, id, version, media.Cover, raw)
}

func (s *Service) attach(ctx context.Context, owner, id, version int64, kind media.Kind, raw []byte) error {
	var v Video
	err := s.store.WithinTx(ctx, func(tx Tx) error {
		var e error
		v, e = owned(ctx, tx, owner, id, version)
		return e
	})
	if err != nil {
		return err
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		return apperr.Busy
	}
	data, w, h, err := normalize(raw)
	if err != nil {
		return err
	}
	key := uuid.New()
	aid, err := s.ids.Next()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	a, err := media.NewUpload(media.Upload{ID: aid, OwnerID: owner, Kind: kind, TargetVideoID: id, ExpectedVideoVersion: v.Version, RequestID: key, Bucket: s.objects.Bucket(), ObjectKey: "covers/" + key.String() + ".jpg", DeclaredBytes: int64(len(data))}, now)
	if err != nil {
		return apperr.CoverInvalid
	}
	a.PutExpiresAt = now.Add(2 * time.Minute)
	a.ConfirmDeadline = a.PutExpiresAt
	a.NextCheckAt = a.ConfirmDeadline
	if err = s.store.WithinTx(ctx, func(tx Tx) error { return tx.Insert(ctx, a) }); err != nil {
		return err
	}
	etag, err := s.objects.WriteCover(ctx, a, data)
	if err != nil {
		return err
	}
	return s.change(ctx, owner, id, version, func(tx Tx, v *Video, now time.Time) ([]int64, error) {
		current, e := tx.Lock(ctx, aid)
		if e != nil {
			return nil, e
		}
		old := current.Revision
		if e = current.CompleteCover(etag, w, h, now); e != nil {
			return nil, apperr.CoverInvalid
		}
		if e = tx.Save(ctx, current, old); e != nil {
			return nil, e
		}
		prior, e := v.Replace(owner, kind, current, now)
		if e != nil {
			return nil, apperr.VideoConflict
		}
		return []int64{prior}, nil
	})
}

func (s *Service) RunCovers(ctx context.Context, extract FrameExtractor) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		work, cancel := context.WithTimeout(ctx, 100*time.Second)
		found, err := s.generate(work, extract)
		cancel()
		delay := 2 * time.Second
		if err != nil {
			slog.Warn("cover generation deferred", "error", err)
		} else if found {
			delay = 0
		}
		timer.Reset(delay)
	}
}

func (s *Service) generate(ctx context.Context, extract FrameExtractor) (bool, error) {
	var v Video
	var a media.Asset
	err := s.store.WithinTx(ctx, func(tx Tx) error {
		var err error
		now := time.Now().UTC()
		v, err = tx.ClaimCover(ctx, now, now.Add(10*time.Minute))
		if err != nil || v.ID == 0 {
			return err
		}
		a, err = tx.Lock(ctx, v.SourceID)
		if err != nil {
			return err
		}
		if !v.matches(a, media.Source) {
			return apperr.VideoConflict
		}
		return nil
	})
	if err != nil || v.ID == 0 {
		return false, err
	}
	body, err := s.objects.Open(ctx, a)
	if err != nil {
		return true, err
	}
	defer body.Close()
	raw, err := extract.Frame(ctx, body, a.DurationMS)
	if err != nil {
		return true, err
	}
	return true, s.attach(ctx, v.AuthorID, v.ID, v.Version, media.Generated, raw)
}
