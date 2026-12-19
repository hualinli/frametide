// Package social owns follower relationships and public profile reads.
package social

import (
	"context"
	"log/slog"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/platform/uow"
)

type User struct {
	ID                                int64
	Username, Nickname, Bio, AvatarID string
	FollowedAt                        time.Time
}
type Stats struct {
	ReceivedLikes int64 `json:"received_like_count"`
	Following     int64 `json:"following_count"`
	Followers     int64 `json:"follower_count"`
	Videos        int64 `json:"video_count"`
}
type UserStatsReader interface {
	Get(context.Context, int64) (Stats, error)
	BatchGet(context.Context, []int64) (map[int64]Stats, error)
}
type Relationship struct {
	Following  bool `json:"following"`
	FollowedBy bool `json:"followed_by"`
}

type Tx interface {
	LockActor(context.Context, int64) error
	Exists(context.Context, int64) error
	Has(context.Context, int64, int64) (bool, error)
	Count(context.Context, int64) (int64, error)
	Insert(context.Context, int64, int64, time.Time) error
	Remove(context.Context, int64, int64) error
}

type Page struct {
	UserID, BeforeID int64
	Before           time.Time
	Followers        bool
	Limit            int
}
type Store interface {
	uow.UnitOfWork[Tx]
	Users(context.Context, []int64) ([]User, error)
	List(context.Context, Page) ([]User, error)
	Targets(context.Context, int64, []int64, bool) ([]int64, error)
}
type Cache interface {
	Lookup(context.Context, int64, []int64) ([]int64, error)
	Invalidate(context.Context, int64)
}
type Service struct {
	Inbox interface {
		Invalidate(context.Context, int64) error
	}
	Store Store
	Stats UserStatsReader
	Cache Cache
	Limit int64
}

// Set serializes changes by actor. The target's popularity cannot serialize unrelated writers.
func (s *Service) Set(ctx context.Context, actor, target int64, follow bool) error {
	if actor <= 0 || target <= 0 || actor == target {
		return apperr.InvalidFollow
	}
	changed := false
	err := s.Store.WithinTx(ctx, func(tx Tx) error {
		changed = false
		if err := tx.LockActor(ctx, actor); err != nil {
			return err
		}
		if err := tx.Exists(ctx, target); err != nil {
			return err
		}
		exists, err := tx.Has(ctx, actor, target)
		if err != nil || exists == follow {
			return err
		}
		changed = true
		if !follow {
			return tx.Remove(ctx, actor, target)
		}
		count, err := tx.Count(ctx, actor)
		if err != nil {
			return err
		}
		if count >= s.Limit {
			return apperr.FollowLimit
		}
		return tx.Insert(ctx, actor, target, time.Now().UTC())
	})
	if err == nil && changed && s.Inbox != nil {
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 400*time.Millisecond)
		if e := s.Inbox.Invalidate(work, actor); e != nil {
			slog.Warn("feed invalidation deferred to expiry", "error", e)
		}
		cancel()
	}
	if err == nil && changed && s.Cache != nil {
		s.Cache.Invalidate(context.WithoutCancel(ctx), actor)
	}
	return err
}

// Only the outgoing side is bounded. Never materialize an entire audience.
func (s *Service) Relations(ctx context.Context, actor int64, ids []int64) (map[int64]Relationship, error) {
	result := make(map[int64]Relationship, len(ids))
	for _, id := range ids {
		result[id] = Relationship{}
	}
	if actor <= 0 || len(ids) == 0 {
		return result, nil
	}
	var following []int64
	var err error
	if s.Cache != nil {
		following, err = s.Cache.Lookup(ctx, actor, ids)
	}
	if s.Cache == nil || err != nil {
		following, err = s.Store.Targets(ctx, actor, ids, false)
		if err != nil {
			return nil, err
		}
	}
	followers, err := s.Store.Targets(ctx, actor, ids, true)
	if err != nil {
		return nil, err
	}
	for _, id := range following {
		result[id] = Relationship{Following: true}
	}
	for _, id := range followers {
		r := result[id]
		r.FollowedBy = true
		result[id] = r
	}
	return result, nil
}
