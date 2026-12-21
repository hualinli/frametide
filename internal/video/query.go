package video

import (
	"context"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/media"
)

type Filter struct {
	GrantCount             int
	Following              int64
	IDs                    []int64
	ID, AuthorID, BeforeID int64
	Before                 time.Time
	Limit                  int
	Mine                   bool
}
type Item struct {
	Views, CommentCount int64
	Playback            *Grant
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
		if i < min(q.GrantCount, MaxGrants) {
			r.Playback, err = s.sign(ctx, viewer, *r)
			if err != nil {
				return nil, err
			}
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
