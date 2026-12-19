package video

import (
	"context"
	"frametide/internal/apperr"
	"time"
)

const MaxGrants = 5

type Grant struct {
	VideoID   int64     `json:"video_id,string"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (s *Service) sign(ctx context.Context, viewer int64, r Item) (*Grant, error) {
	if !r.CanPlay(viewer, r.Source) || r.Source.Bucket != s.objects.Bucket() || r.Source.ObjectKey == "" {
		return nil, nil
	}
	expires := time.Now().UTC().Truncate(time.Second).Add(time.Duration(s.limits.PlaybackSeconds) * time.Second)
	link, err := s.objects.GetURL(ctx, r.Source)
	if err != nil {
		return nil, err
	}
	return &Grant{r.ID, link, expires}, nil
}

// Grants omits inaccessible and nonexistent videos uniformly. Preserve request order.
func (s *Service) Grants(ctx context.Context, viewer int64, ids []int64) ([]Grant, error) {
	if len(ids) == 0 || len(ids) > MaxGrants {
		return nil, apperr.InvalidPage
	}
	for _, id := range ids {
		if id <= 0 {
			return nil, apperr.InvalidPage
		}
	}
	rows, err := s.store.PlaybackSources(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]Item, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	result := make([]Grant, 0, len(rows))
	for _, id := range ids {
		r, ok := byID[id]
		if !ok {
			continue
		}
		delete(byID, id)
		g, err := s.sign(ctx, viewer, r)
		if err != nil {
			return nil, err
		}
		if g != nil {
			result = append(result, *g)
		}
	}
	return result, nil
}
func (s *Service) Playback(ctx context.Context, viewer, id int64) (string, error) {
	if id <= 0 {
		return "", apperr.NotFound
	}
	grants, err := s.Grants(ctx, viewer, []int64{id})
	if err != nil {
		return "", err
	}
	if len(grants) == 0 {
		return "", apperr.NotFound
	}
	return grants[0].URL, nil
}
