package postgres

import (
	"context"
	"time"

	"frametide/internal/feed"
	"gorm.io/gorm"
)

type Store struct{ db *gorm.DB }

func New(db *gorm.DB) *Store { return &Store{db} }
func (s *Store) Size(ctx context.Context, author int64) (int64, bool, error) {
	var row struct {
		Total int64
		Pull  bool
	}
	err := s.db.WithContext(ctx).Raw(`SELECT COALESCE(sum(n),0) AS total,
 EXISTS(SELECT 1 FROM feed_pull_authors WHERE author_id=?) AS pull
 FROM follower_counts WHERE target=?`, author, author).Scan(&row).Error
	return row.Total, row.Pull, err
}
func (s *Store) Promote(ctx context.Context, id int64, at time.Time) error {
	return s.db.WithContext(ctx).Exec("INSERT INTO feed_pull_authors(author_id,promoted_at) VALUES(?,?) ON CONFLICT(author_id) DO NOTHING", id, at).Error
}
func (s *Store) Fans(ctx context.Context, author int64, p feed.Fan, n int) ([]feed.Fan, error) {
	q := s.db.WithContext(ctx).Table("follows").Select("follower_id AS id,created_at").Where("followee_id=?", author)
	if p.ID != 0 {
		q = q.Where("(created_at,follower_id)<(?,?)", p.CreatedAt, p.ID)
	}
	var fans []feed.Fan
	err := q.Order("created_at DESC,follower_id DESC").Limit(n).Find(&fans).Error
	return fans, err
}
