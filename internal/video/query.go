package video

import (
	"context"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/media"
)

type Filter struct {
	Following              int64
	IDs                    []int64
	ID, AuthorID, BeforeID int64
	Before                 time.Time
	Limit                  int
	Mine                   bool
}
type Item struct {
	Video
	Username      string
	Source, Cover media.Asset
	CoverURL      string
}

func (s *Service) List(ctx context.Context, viewer int64, q Filter) ([]Item, error) {
	if q.Mine && (viewer <= 0 || q.AuthorID != viewer) {
		return nil, apperr.NotFound
	}
	rows, err := s.store.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		r := &rows[i]
		if !(r.AuthorID == viewer && viewer > 0) && !r.CanPlay(viewer, r.Source) {
			return nil, apperr.NotFound
		}
		if r.Moderation == Normal && r.ActiveCover() != 0 {
			kind := media.Generated
			if r.CoverID != 0 {
				kind = media.Cover
			}
			if r.ActiveCover() != r.Cover.ID || !r.matches(r.Cover, kind) {
				return nil, apperr.NotFound
			}
			r.CoverURL, err = s.objects.GetURL(ctx, r.Cover)
			if err != nil {
				return nil, err
			}
		}
	}
	return rows, nil
}

func (s *Service) Playback(ctx context.Context, viewer, id int64) (string, error) {
	if id <= 0 {
		return "", apperr.NotFound
	}
	rows, err := s.store.Query(ctx, Filter{ID: id, Limit: 1})
	if err != nil {
		return "", err
	}
	if len(rows) != 1 || !rows[0].CanPlay(viewer, rows[0].Source) {
		return "", apperr.NotFound
	}
	return s.objects.GetURL(ctx, rows[0].Source)
}
