package postgres

import (
	"context"

	"frametide/internal/media"
	assetpg "frametide/internal/upload/postgres"
	"frametide/internal/video"
)

// Bound the read cost to two queries per page, independent of the card count.
func (s *Store) Query(ctx context.Context, q video.Filter) ([]video.Item, error) {
	db := s.db.WithContext(ctx).Table("videos AS v").Select("v.*, u.username, COALESCE(vc.views,0) AS views, COALESCE((SELECT sum(n) FROM comment_counts WHERE target=v.id),0) AS comment_count").Joins("LEFT JOIN video_view_counts vc ON vc.video_id=v.id").Joins("JOIN users u ON u.id=v.author_id").Where("v.status <> 'deleted'")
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
		items[i] = video.Item{Video: v, Username: r.Username, Views: r.Views, CommentCount: r.CommentCount}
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

// PlaybackSources reads the current authorization inputs and immutable media binding
// in a single statement. Do not fetch descriptions, covers, or profile columns.
func (s *Store) PlaybackSources(ctx context.Context, ids []int64) ([]video.Item, error) {
	var rows []struct {
		ID, AuthorID, SourceID, AssetID, OwnerID, TargetVideoID int64
		Status                                                  video.Status
		Visibility                                              video.Visibility
		Moderation                                              video.Moderation
		State                                                   media.State
		Kind                                                    media.Kind
		Bucket, ObjectKey                                       string
	}
	err := s.db.WithContext(ctx).Raw(`SELECT v.id,v.author_id,v.source_media_id AS source_id,v.status,v.visibility,v.moderation,
 m.id AS asset_id,m.owner_id,m.target_video_id,m.kind,m.state,m.bucket,m.object_key
 FROM videos v JOIN media_assets m ON m.id=v.source_media_id WHERE v.id IN ?`, ids).Scan(&rows).Error
	if err != nil {
		return nil, dbError(err)
	}
	out := make([]video.Item, 0, len(rows))
	for _, r := range rows {
		out = append(out, video.Item{
			Video:  video.Video{ID: r.ID, AuthorID: r.AuthorID, SourceID: r.SourceID, Status: r.Status, Visibility: r.Visibility, Moderation: r.Moderation},
			Source: media.Asset{Upload: media.Upload{ID: r.AssetID, OwnerID: r.OwnerID, TargetVideoID: r.TargetVideoID, Kind: r.Kind, Bucket: r.Bucket, ObjectKey: r.ObjectKey}, State: r.State},
		})
	}
	return out, nil
}
