package feed

import (
	"context"
	"log/slog"
	"time"

	"frametide/internal/interaction"
	"frametide/internal/social"
	"frametide/internal/video"
	"golang.org/x/sync/errgroup"
)

type Videos interface {
	List(context.Context, int64, video.Filter) ([]video.Item, error)
}
type Likes interface {
	ReadLikes(context.Context, int64, []int64) (interaction.LikeBatch, error)
}
type Aggregator struct {
	Following *Reader
	Videos    Videos
	People    *social.Service
	Extras    ExtraReader
	Likes     Likes
}
type Card struct {
	Video        video.Item
	Author       *social.User
	Relationship *social.Relationship
	Interaction  *interaction.Summary
}

// Page returns at most limit items. Only initial pages carry playback grants.
func (a Aggregator) Page(ctx context.Context, user int64, following bool, cur Position, limit int) ([]Card, Position, error) {
	var next Position
	q := video.Filter{Limit: limit + 1, Before: cur.At, BeforeID: cur.ID}
	if cur.ID == 0 {
		q.GrantCount = min(2, limit)
	}
	if following {
		rows, e := a.Following.Page(ctx, user, cur, limit+1)
		if e != nil || len(rows) == 0 {
			return []Card{}, next, e
		}
		if len(rows) > limit {
			next = rows[limit-1]
			rows = rows[:limit]
		}
		q.Following = user
		q.IDs = make([]int64, len(rows))
		for i, r := range rows {
			q.IDs[i] = r.ID
		}
	}
	videos, err := a.Videos.List(ctx, user, q)
	if err != nil {
		return nil, next, err
	}
	if len(videos) > limit {
		videos = videos[:limit]
		last := videos[limit-1]
		next = Position{At: last.FirstPublicAt, ID: last.ID}
	}
	if len(videos) == 0 {
		return []Card{}, next, nil
	}
	ids := make([]int64, len(videos))
	seen := map[int64]bool{}
	authors := []int64{}
	for i, v := range videos {
		ids[i] = v.ID
		if !seen[v.AuthorID] {
			authors = append(authors, v.AuthorID)
			seen[v.AuthorID] = true
		}
	}
	// Optional data is isolated from core visibility and signing errors. Never
	// convert an unavailable personalized field to a negative answer.
	extra, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	var extras map[int64]Extra
	var relations map[int64]social.Relationship
	var likes interaction.LikeBatch
	var likesOK bool
	var g errgroup.Group
	g.Go(func() error {
		r, e := a.People.Relations(extra, user, authors)
		if e == nil {
			relations = r
		}
		return e
	})
	g.Go(func() error {
		rows, e := a.Extras.Extras(extra, user, ids)
		if e != nil {
			return e
		}
		extras = rows
		// A card may have become private since the core query.
		visible := make([]int64, 0, len(ids))
		for _, id := range ids {
			if _, ok := rows[id]; ok {
				visible = append(visible, id)
			}
		}
		if len(visible) == 0 {
			return nil
		}
		likes, e = a.Likes.ReadLikes(extra, user, visible)
		likesOK = e == nil
		return e
	})
	if e := g.Wait(); e != nil {
		slog.Warn("feed extras incomplete", "error", e)
	}
	if err := ctx.Err(); err != nil {
		return nil, next, err
	}

	cards := make([]Card, len(videos))
	for i, v := range videos {
		cards[i].Video = v
		if x, ok := extras[v.ID]; ok {
			cards[i].Author = &social.User{ID: v.AuthorID, Username: v.Username, Nickname: x.Nickname, AvatarID: x.AvatarID}
			if likesOK {
				summary := likes.Summary(v.ID, x.Favorite)
				cards[i].Interaction = &summary
			}
		}
		if r, ok := relations[v.AuthorID]; ok {
			cards[i].Relationship = &r
		}
	}
	return cards, next, nil
}
