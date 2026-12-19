package feed

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"frametide/internal/interaction"
	"frametide/internal/social"
	"frametide/internal/video"
	"golang.org/x/sync/errgroup"
)

type Videos interface {
	List(context.Context, int64, video.Filter) ([]video.Item, error)
}
type Interactions interface {
	Batch(context.Context, int64, []int64) ([]interaction.Summary, error)
}
type Aggregator struct {
	Following    *Reader
	Videos       Videos
	People       *social.Service
	Interactions Interactions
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
	var profiles []social.User
	var relations map[int64]social.Relationship
	var stats []interaction.Summary
	var g errgroup.Group
	g.SetLimit(3)
	g.Go(func() error {
		users, e := a.People.Store.Users(extra, authors)
		if e == nil {
			profiles = users
		}
		return e
	})
	g.Go(func() error {
		r, e := a.People.Relations(extra, user, authors)
		if e == nil {
			relations = r
		}
		return e
	})
	g.Go(func() error {
		rows, e := a.Interactions.Batch(extra, user, ids)
		if e == nil {
			stats = rows
		}
		return e
	})
	if e := g.Wait(); e != nil {
		slog.Warn("feed extras incomplete", "error", e)
	}
	if err := ctx.Err(); err != nil {
		return nil, next, err
	}
	people := map[int64]*social.User{}
	for i, u := range profiles {
		people[u.ID] = &profiles[i]
	}
	interactions := map[string]*interaction.Summary{}
	for i, r := range stats {
		interactions[r.ID] = &stats[i]
	}
	cards := make([]Card, len(videos))
	for i, v := range videos {
		cards[i] = Card{Video: v, Author: people[v.AuthorID], Interaction: interactions[strconv.FormatInt(v.ID, 10)]}
		if r, ok := relations[v.AuthorID]; ok {
			cards[i].Relationship = &r
		}
	}
	return cards, next, nil
}
