package postgres

import (
	"context"
	"strconv"

	"frametide/internal/interaction"
)

func (s *Store) PublicFavorites(ctx context.Context, actor int64, ids []int64) (map[int64]interaction.FavoriteInfo, error) {
	var rows []struct {
		VideoID, FolderID, Count int64
		Saved                    bool
	}
	err := s.db.WithContext(ctx).Raw(`SELECT v.id AS video_id, f.user_id IS NOT NULL AS saved,i.folder_id,c.total AS count
 FROM videos v
 LEFT JOIN (SELECT target,sum(n) AS total FROM favorite_counts WHERE target IN ? GROUP BY target)c ON c.target=v.id
 LEFT JOIN video_favorites f ON f.video_id=v.id AND f.user_id=?
 LEFT JOIN favorite_items i ON i.user_id=f.user_id AND i.video_id=f.video_id
 WHERE v.id IN ? AND v.status='published' AND v.visibility='public' AND v.moderation='normal'`, ids, actor, ids).Scan(&rows).Error
	if err != nil {
		return nil, failure(err)
	}
	out := map[int64]interaction.FavoriteInfo{}
	for _, r := range rows {
		v := out[r.VideoID]
		v.Count = r.Count
		v.Saved = r.Saved
		if r.FolderID > 0 {
			v.Folders = append(v.Folders, strconv.FormatInt(r.FolderID, 10))
		}
		out[r.VideoID] = v
	}
	return out, nil
}
