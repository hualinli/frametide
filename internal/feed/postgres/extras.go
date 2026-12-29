package postgres

import (
	"context"
	"strings"

	"frametide/internal/feed"
	"frametide/internal/interaction"
)

// Extras rechecks visibility after the candidate page and isolates the two
// one-to-many projections so neither folders nor shards multiply the result.
func (s *Store) Extras(ctx context.Context, viewer int64, ids []int64) (map[int64]feed.Extra, error) {
	out := make(map[int64]feed.Extra, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		VideoID, Total                int64
		Nickname, AvatarID, FolderIDs string
		Saved                         bool
	}
	err := s.db.WithContext(ctx).Raw(`SELECT v.id AS video_id, p.nickname, p.avatar_id,
 f.user_id IS NOT NULL AS saved,
 COALESCE((SELECT sum(n) FROM favorite_counts c WHERE c.target=v.id),0) AS total,
 (SELECT string_agg(i.folder_id::text,',' ORDER BY i.folder_id) FROM favorite_items i
  WHERE i.user_id=f.user_id AND i.video_id=f.video_id) AS folder_ids
 FROM videos v
 LEFT JOIN profiles p ON p.user_id=v.author_id
 LEFT JOIN video_favorites f ON f.user_id=? AND f.video_id=v.id
 WHERE v.id IN ? AND v.status='published' AND v.visibility='public'
 AND v.moderation='normal' AND v.first_public_at IS NOT NULL`, viewer, ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		fav := interaction.FavoriteInfo{Saved: r.Saved, Count: r.Total}
		if r.FolderIDs != "" {
			fav.Folders = strings.Split(r.FolderIDs, ",")
		}
		out[r.VideoID] = feed.Extra{Nickname: r.Nickname, AvatarID: r.AvatarID, Favorite: fav}
	}
	return out, nil
}
