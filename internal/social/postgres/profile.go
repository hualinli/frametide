package postgres

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Text and avatar writes update disjoint fields even when both requests create the profile.
func (s *Store) SaveText(ctx context.Context, id int64, nickname, bio string, now time.Time) error {
	return failure(s.db.WithContext(ctx).Exec(`INSERT INTO profiles(user_id,nickname,bio,updated_at)
 VALUES(?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET nickname=excluded.nickname,bio=excluded.bio,updated_at=excluded.updated_at`, id, nickname, bio, now).Error)
}
func (s *Store) SaveAvatar(ctx context.Context, id int64, key uuid.UUID, data []byte, now time.Time) error {
	return failure(s.db.WithContext(ctx).Exec(`INSERT INTO profiles(user_id,nickname,bio,avatar_id,avatar_jpeg,updated_at)
 VALUES(?,'','',?,?,?) ON CONFLICT(user_id) DO UPDATE SET avatar_id=excluded.avatar_id,avatar_jpeg=excluded.avatar_jpeg,updated_at=excluded.updated_at`, id, key, data, now).Error)
}
func (s *Store) Avatar(ctx context.Context, id int64, key uuid.UUID) ([]byte, error) {
	var r struct {
		AvatarJPEG []byte `gorm:"column:avatar_jpeg"`
	}
	err := s.db.WithContext(ctx).Table("profiles").Select("avatar_jpeg").Where("user_id=? AND avatar_id=?", id, key).Take(&r).Error
	return r.AvatarJPEG, failure(err)
}
