package postgres

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"frametide/internal/apperr"
	"frametide/internal/social"
)

type Store struct{ db *gorm.DB }

func New(db *gorm.DB) *Store { return &Store{db} }

func failure(err error) error {
	var known *apperr.Error
	if err == nil || errors.As(err, &known) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.NotFound
	}
	return apperr.Unavailable
}

type tx struct{ db *gorm.DB }

func (s *Store) WithinTx(ctx context.Context, fn func(social.Tx) error) error {
	return failure(s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error { return fn(tx{db}) }))
}
func (t tx) user(ctx context.Context, id int64, lock bool) error {
	db := t.db.WithContext(ctx).Table("users").Select("id").Where("id=?", id)
	if lock {
		db = db.Clauses(clause.Locking{Strength: "NO KEY UPDATE"})
	}
	return failure(db.Take(&struct{ ID int64 }{}).Error)
}
func (t tx) LockActor(ctx context.Context, id int64) error { return t.user(ctx, id, true) }
func (t tx) Exists(ctx context.Context, id int64) error    { return t.user(ctx, id, false) }
func (t tx) Has(ctx context.Context, a, b int64) (bool, error) {
	var found bool
	err := t.db.WithContext(ctx).Raw("SELECT EXISTS(SELECT 1 FROM follows WHERE follower_id=? AND followee_id=?)", a, b).Scan(&found).Error
	return found, failure(err)
}
func (t tx) Count(ctx context.Context, a int64) (int64, error) {
	var n int64
	err := t.db.WithContext(ctx).Table("follows").Where("follower_id=?", a).Count(&n).Error
	return n, failure(err)
}
func (t tx) Insert(ctx context.Context, a, b int64, at time.Time) error {
	return failure(t.db.WithContext(ctx).Exec("INSERT INTO follows(follower_id,followee_id,created_at) VALUES(?,?,?)", a, b, at).Error)
}
func (t tx) Remove(ctx context.Context, a, b int64) error {
	return failure(t.db.WithContext(ctx).Exec("DELETE FROM follows WHERE follower_id=? AND followee_id=?", a, b).Error)
}

func direction(incoming bool) (string, string) {
	if incoming {
		return "followee_id", "follower_id"
	}
	return "follower_id", "followee_id"
}
func (s *Store) Targets(ctx context.Context, id int64, ids []int64, incoming bool) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	from, to := direction(incoming)
	var out []int64
	err := s.db.WithContext(ctx).Table("follows").Where(from+"=? AND "+to+" IN ?", id, ids).Pluck(to, &out).Error
	return out, failure(err)
}
func (s *Store) All(ctx context.Context, id int64) ([]int64, error) {
	var out []int64
	err := s.db.WithContext(ctx).Table("follows").Where("follower_id=?", id).Pluck("followee_id", &out).Error
	return out, failure(err)
}

const fields = "u.id,u.username,p.nickname,p.bio,p.avatar_id"

func (s *Store) profiles(ctx context.Context) *gorm.DB {
	return s.db.WithContext(ctx).Table("users AS u").Joins("LEFT JOIN profiles p ON p.user_id=u.id")
}
func (s *Store) Users(ctx context.Context, ids []int64) ([]social.User, error) {
	var rows []social.User
	err := s.profiles(ctx).Select(fields).Where("u.id IN ?", ids).Find(&rows).Error
	return rows, failure(err)
}
func (s *Store) List(ctx context.Context, p social.Page) ([]social.User, error) {
	from, to := direction(p.Followers)
	db := s.profiles(ctx).Select(fields+",f.created_at AS followed_at").Joins("JOIN follows f ON f."+to+"=u.id").Where("f."+from+"=?", p.UserID)
	if p.BeforeID != 0 {
		db = db.Where("(f.created_at,f."+to+") < (?,?)", p.Before, p.BeforeID)
	}
	var rows []social.User
	err := db.Order("f.created_at DESC,f." + to + " DESC").Limit(p.Limit).Find(&rows).Error
	return rows, failure(err)
}

func (s *Store) Get(ctx context.Context, id int64) (social.Stats, error) {
	values, err := s.BatchGet(ctx, []int64{id})
	return values[id], err
}
func (s *Store) BatchGet(ctx context.Context, ids []int64) (map[int64]social.Stats, error) {
	out := make(map[int64]social.Stats, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		ID           int64
		social.Stats `gorm:"embedded"`
	}
	err := s.db.WithContext(ctx).Raw(`SELECT u.id,
 (SELECT count(*) FROM follows WHERE follower_id=u.id) AS following,
 (SELECT count(*) FROM follows WHERE followee_id=u.id) AS followers,
 (SELECT count(*) FROM videos WHERE author_id=u.id AND status='published' AND visibility='public' AND moderation='normal') AS videos
 FROM users u WHERE u.id IN ?`, ids).Scan(&rows).Error
	if err != nil {
		return nil, failure(err)
	}
	for _, r := range rows {
		out[r.ID] = r.Stats
	}
	return out, nil
}
