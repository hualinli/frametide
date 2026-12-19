package postgres

import (
	"context"

	"frametide/internal/media"
	assetpg "frametide/internal/upload/postgres"
	"frametide/internal/video"
)

// Bound the read cost to two queries per page, independent of the card count.
func (s *Store) Query(ctx context.Context, q video.Filter) ([]video.Item, error) {
	db := s.db.WithContext(ctx).Table("videos AS v").Select("v.*, u.username").Joins("JOIN users u ON u.id=v.author_id").Where("v.status <> 'deleted'")
	sort := "v.first_public_at"
	if q.ID > 0 {
		db = db.Where("v.id=?", q.ID)
	} else if q.Mine {
		sort = "v.updated_at"
	} else {
		db = db.Where("v.status='published' AND v.visibility='public' AND v.moderation='normal' AND v.first_public_at IS NOT NULL")
	}
	if q.Following > 0 {
		db = db.Where("v.author_id<>? AND EXISTS(SELECT 1 FROM follows f WHERE f.follower_id=? AND f.followee_id=v.author_id)", q.Following, q.Following)
	}
	if len(q.IDs) > 0 {
		db = db.Where("v.id IN ?", q.IDs)
	}
	if q.AuthorID != 0 {
		db = db.Where("v.author_id=?", q.AuthorID)
	}
	if q.BeforeID > 0 {
		db = db.Where("("+sort+",v.id)<(?,?)", q.Before, q.BeforeID)
	}
	var rows []row
	if err := db.Order(sort + " DESC,v.id DESC").Limit(q.Limit).Find(&rows).Error; err != nil {
		return nil, dbError(err)
	}
	items := make([]video.Item, len(rows))
	if len(items) == 0 {
		return items, nil
	}
	ids := make([]int64, 0, len(rows)*2)
	for i, r := range rows {
		v := r.model()
		items[i] = video.Item{Video: v, Username: r.Username}
		ids = append(ids, v.SourceID, v.ActiveCover())
	}
	assets, err := assetpg.Assets(s.db.WithContext(ctx), ids)
	if err != nil {
		return nil, err
	}
	mapped := make(map[int64]media.Asset, len(assets))
	for _, a := range assets {
		mapped[a.ID] = a
	}
	for i := range items {
		r := &items[i]
		r.Source, r.Cover = mapped[r.SourceID], mapped[r.ActiveCover()]
	}
	return items, nil
}
