package interaction

import (
	"context"
	"strconv"
)

type FavoriteInfo struct {
	Saved   bool
	Folders []string
	Count   int64
}
type Reader interface {
	PublicIDs(context.Context, []int64) ([]int64, error)
	FavoriteInfo(context.Context, int64, []int64) (map[int64]FavoriteInfo, error)
}
type Counts interface {
	Counts(context.Context, []int64) (map[int64]int64, error)
}
type Service struct {
	Favorites Favorites
	Likes     Likes
	Reader    Reader
	Counts    Counts
}
type Summary struct {
	ID        string   `json:"id"`
	Liked     bool     `json:"liked"`
	Saved     bool     `json:"favorited"`
	Folders   []string `json:"folder_ids"`
	Likes     int64    `json:"like_count"`
	Favorites int64    `json:"favorite_count"`
}

func (s Service) Batch(ctx context.Context, actor int64, ids []int64) ([]Summary, error) {
	allowed, err := s.Reader.PublicIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(allowed))
	if len(allowed) == 0 {
		return out, nil
	}
	flags, err := s.Likes.States(ctx, actor, allowed)
	if err != nil {
		return nil, err
	}
	counts, err := s.Counts.Counts(ctx, allowed)
	if err != nil {
		return nil, err
	}
	saved, err := s.Reader.FavoriteInfo(ctx, actor, allowed)
	if err != nil {
		return nil, err
	}
	for _, id := range allowed {
		info := saved[id]
		folders := info.Folders
		if folders == nil {
			folders = []string{}
		}
		out = append(out, Summary{ID: strconv.FormatInt(id, 10), Liked: flags[id], Saved: info.Saved, Folders: folders, Likes: counts[id], Favorites: info.Count})
	}
	return out, nil
}
