package postgres

import (
	"context"

	"frametide/internal/feed"
)

func (s *Store) Following(ctx context.Context, id int64) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Raw("SELECT following FROM user_counts WHERE user_id=?", id).Scan(&n).Error
	return n, err
}

// Use an exclusive (first_public_at,id) bound with the author index, even for
// tied timestamps. Keep visibility and membership checks inside the query.
func (s *Store) timeline(ctx context.Context, user int64, p feed.Position, n int, ids []int64) ([]feed.Position, error) {
	query := `SELECT x.first_public_at AS at,x.id FROM follows f `
	var args []any
	if ids != nil {
		query += " JOIN feed_pull_authors h ON h.author_id=f.followee_id "
	}
	query += ` CROSS JOIN LATERAL (SELECT first_public_at,id FROM videos
 WHERE author_id=f.followee_id AND status='published' AND first_public_at IS NOT NULL
 AND visibility='public' AND moderation='normal' `
	if p.ID != 0 {
		query += " AND (first_public_at,id)<(?,?) "
		args = append(args, p.At, p.ID)
	}
	query += ` ORDER BY first_public_at DESC,id DESC LIMIT ?) x
 WHERE f.follower_id=? AND f.followee_id<>f.follower_id `
	args = append(args, n, user)
	if ids != nil {
		query += ` UNION SELECT v.first_public_at AS at,v.id FROM videos v
 JOIN follows f ON f.followee_id=v.author_id
 WHERE f.follower_id=? AND f.followee_id<>f.follower_id AND v.id IN ?
 AND v.status='published' AND v.visibility='public' AND v.moderation='normal'
 AND v.first_public_at IS NOT NULL `
		args = append(args, user, ids)
		if p.ID != 0 {
			query += " AND (v.first_public_at,v.id)<(?,?) "
			args = append(args, p.At, p.ID)
		}
	}
	query += " ORDER BY at DESC,id DESC LIMIT ?"
	var rows []feed.Position
	err := s.db.WithContext(ctx).Raw(query, append(args, n)...).Scan(&rows).Error
	return rows, err
}
func (s *Store) Pull(ctx context.Context, user int64, p feed.Position, n int) ([]feed.Position, error) {
	return s.timeline(ctx, user, p, n, nil)
}
func (s *Store) Merge(ctx context.Context, user int64, p feed.Position, n int, ids []int64) ([]feed.Position, error) {
	return s.timeline(ctx, user, p, n, ids)
}

// Include hidden, previously public IDs so making them public again requires
// no second event. Never expose the unfiltered snapshot to callers.
func (s *Store) Snapshot(ctx context.Context, user int64, n int) ([]feed.Position, error) {
	var rows []feed.Position
	err := s.db.WithContext(ctx).Raw(`SELECT v.first_public_at AS at,v.id
 FROM follows f JOIN videos v ON f.followee_id=v.author_id
 WHERE f.follower_id=? AND f.followee_id<>f.follower_id AND v.status='published'
 AND v.first_public_at IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM feed_pull_authors h WHERE h.author_id=v.author_id)
 ORDER BY v.first_public_at DESC,v.id DESC LIMIT ?`, user, n).Scan(&rows).Error
	return rows, err
}
