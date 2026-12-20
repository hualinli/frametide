package postgres

import (
	"context"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/watch"
)

func (s *Store) History(ctx context.Context, user int64, before time.Time, id int64, limit int) ([]watch.HistoryItem, error) {
	q := s.db.WithContext(ctx).Table("watch_history h").Select("h.video_id,h.position_ms,h.observed_at").
		Joins("JOIN videos v ON v.id=h.video_id").
		Where("h.user_id=? AND v.status='published' AND v.visibility='public' AND v.moderation='normal'", user)
	if id > 0 {
		q = q.Where("(h.observed_at,h.video_id)<(?,?)", before, id)
	}
	var items []watch.HistoryItem
	err := q.Order("h.observed_at DESC,h.video_id DESC").Limit(limit).Find(&items).Error
	if err != nil {
		return nil, apperr.Unavailable
	}
	return items, nil
}
func (s *Store) Analytics(ctx context.Context, user, id int64, since time.Time) ([]watch.Window, error) {
	db := s.db.WithContext(ctx)
	var exists bool
	if err := db.Raw("SELECT EXISTS(SELECT 1 FROM videos WHERE id=? AND author_id=? AND status='published')", id, user).Scan(&exists).Error; err != nil {
		return nil, apperr.Unavailable
	}
	if !exists {
		return nil, apperr.NotFound
	}
	rows := []watch.Window{}
	if err := db.Table("watch_minutes").Where("video_id=? AND minute>=? AND minute<?", id, since, since.Add(time.Hour)).Order("minute DESC,source").Find(&rows).Error; err != nil {
		return nil, apperr.Unavailable
	}
	return rows, nil
}
