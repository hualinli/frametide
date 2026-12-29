package feed

import (
	"context"
	"errors"
	"slices"
	"testing"

	"frametide/internal/interaction"
	"frametide/internal/social"
	"frametide/internal/video"
)

type pageFixture struct {
	extraErr, likeErr error
	queried, visible  []int64
}

func (p *pageFixture) List(_ context.Context, _ int64, q video.Filter) ([]video.Item, error) {
	if q.Limit != 3 || q.GrantCount != 2 {
		return nil, errors.New("bad page bounds")
	}
	return []video.Item{
		{Video: video.Video{ID: 9, AuthorID: 3}},
		{Video: video.Video{ID: 8, AuthorID: 3}},
		{Video: video.Video{ID: 7, AuthorID: 5}},
	}, nil
}
func (p *pageFixture) Extras(_ context.Context, _ int64, ids []int64) (map[int64]Extra, error) {
	p.queried = ids
	return map[int64]Extra{9: {Nickname: "profile", Favorite: interaction.FavoriteInfo{Count: 5}}}, p.extraErr
}
func (p *pageFixture) ReadLikes(_ context.Context, _ int64, ids []int64) (interaction.LikeBatch, error) {
	p.visible = ids
	return interaction.LikeBatch{Counts: map[int64]int64{9: 4}}, p.likeErr
}
func TestPageExtras(t *testing.T) {
	unavailable := errors.New("unavailable")
	for _, tc := range []struct {
		name              string
		extraErr, likeErr error
	}{
		{"complete", nil, nil}, {"extras unavailable", unavailable, nil}, {"likes unavailable", nil, unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &pageFixture{extraErr: tc.extraErr, likeErr: tc.likeErr}
			a := Aggregator{Videos: p, People: &social.Service{}, Extras: p, Likes: p}
			rows, next, err := a.Page(t.Context(), 0, false, Position{}, 2)
			if err != nil || len(rows) != 2 || rows[0].Video.ID != 9 || rows[1].Video.ID != 8 || next.ID != 8 || !slices.Equal(p.queried, []int64{9, 8}) {
				t.Fatalf("bad page: %v %v %v", rows, next, err)
			}
			if rows[0].Relationship == nil || rows[1].Author != nil || rows[1].Interaction != nil {
				t.Fatal("unexpected extras for stale card or missing independent relationship")
			}
			if tc.extraErr != nil {
				if p.visible != nil || rows[0].Author != nil || rows[0].Interaction != nil {
					t.Fatal("used partial extras")
				}
				return
			}
			if !slices.Equal(p.visible, []int64{9}) || rows[0].Author == nil || rows[0].Author.Nickname != "profile" {
				t.Fatal("wrong visibility or profile")
			}
			x := rows[0].Interaction
			if tc.likeErr != nil {
				if x != nil {
					t.Fatal("unavailable likes presented as known")
				}
				return
			}
			if x == nil || x.ID != "9" || x.Likes != 4 || x.Favorites != 5 || x.Folders == nil {
				t.Fatalf("summary: %+v", x)
			}
		})
	}
}
