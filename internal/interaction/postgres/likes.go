package postgres

import (
	"context"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"sort"
	"time"

	"frametide/internal/counter"
	"frametide/internal/interaction"
)

func (s *Store) Public(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := s.db.WithContext(ctx).Raw("SELECT EXISTS(SELECT 1 FROM videos WHERE id=? AND status='published' AND visibility='public' AND moderation='normal')", id).Scan(&ok).Error
	return ok, failure(err)
}
func (s *Store) Liked(ctx context.Context, actor int64, ids []int64) (map[int64]bool, error) {
	var liked []int64
	err := s.db.WithContext(ctx).Table("video_likes").Where("user_id=? AND video_id IN ?", actor, ids).Pluck("video_id", &liked).Error
	out := make(map[int64]bool, len(liked))
	for _, id := range liked {
		out[id] = true
	}
	return out, failure(err)
}
func (s *Store) Likes(ctx context.Context, actor int64, p interaction.Page) ([]interaction.Entry, error) {
	return history(s.db.WithContext(ctx).Table("video_likes").Where("user_id=?", actor), p)
}
func (s *Store) Claim(ctx context.Context) ([]interaction.Progress, error) {
	var rows []interaction.Progress
	err := s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		if err := db.Raw("UPDATE like_progress SET fence=fence+1 RETURNING *").Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) != interaction.Partitions {
			return interaction.ErrGap
		}
		for _, p := range rows {
			if p.Epoch != interaction.Epoch || p.PartitionID < 0 || p.PartitionID >= interaction.Partitions {
				return interaction.ErrGap
			}
		}
		return nil
	})
	return rows, err
}
func (s *Store) Position(ctx context.Context, id int) (interaction.Progress, error) {
	var p interaction.Progress
	err := s.db.WithContext(ctx).Table("like_progress").Where("partition_id=?", id).Take(&p).Error
	return p, err
}

type pair struct{ UserID, VideoID int64 }
type likeRow struct {
	UserID, VideoID int64
	CreatedAt       time.Time
}

func (s *Store) Apply(ctx context.Context, p interaction.Progress, events []interaction.Event) ([]counter.Snapshot, error) {
	if len(events) == 0 {
		return nil, nil
	}
	if err := interaction.Validate(p, events); err != nil {
		return nil, err
	}
	last := make(map[pair]interaction.Event)
	var tuples [][]any
	var ids []int64
	for _, e := range events {
		key := pair{e.Actor, e.Video}
		if _, ok := last[key]; !ok {
			tuples = append(tuples, []any{e.Actor, e.Video})
			ids = append(ids, e.Video)
		}
		last[key] = e
	}
	var snapshots []counter.Snapshot
	err := s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		r := db.Exec(`UPDATE like_progress SET committed=? WHERE partition_id=? AND epoch=? AND fence=? AND committed=?`, events[len(events)-1].ID, p.PartitionID, p.Epoch, p.Fence, p.Committed)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return interaction.ErrFenced
		}
		// Share locks serialize with deletion, not with other consumers. Update all
		// video counters in ID order, then all authors in ID order.
		var videos []struct {
			ID, AuthorID int64
			Status       string
		}
		if err := db.Table("videos").Select("id,author_id,status").Clauses(clause.Locking{Strength: "SHARE"}).Where("id IN ?", ids).Order("id").Find(&videos).Error; err != nil {
			return err
		}
		var stored []pair
		if err := db.Table("video_likes").Select("user_id,video_id").Where("(user_id,video_id) IN ?", tuples).Find(&stored).Error; err != nil {
			return err
		}
		known := map[pair]bool{}
		for _, k := range stored {
			known[k] = true
		}
		var insert []likeRow
		var remove [][]any
		changes := map[int64]int64{}
		for k, e := range last {
			if e.On {
				insert = append(insert, likeRow{e.Actor, e.Video, e.At})
				if !known[k] {
					changes[e.Video]++
				}
			} else if known[k] {
				remove = append(remove, []any{e.Actor, e.Video})
				changes[e.Video]--
			}
		}
		if len(insert) > 0 {
			if err := db.Table("video_likes").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "video_id"}}, DoUpdates: clause.AssignmentColumns([]string{"created_at"})}).Create(&insert).Error; err != nil {
				return err
			}
		}
		if len(remove) > 0 {
			if err := db.Exec("DELETE FROM video_likes WHERE (user_id,video_id) IN ?", remove).Error; err != nil {
				return err
			}
		}
		authors := map[int64]int64{}
		var counts []counter.Snapshot
		for _, v := range videos {
			delta := changes[v.ID]
			if delta == 0 {
				continue
			}
			counts = append(counts, counter.Snapshot{VideoID: v.ID, N: delta})
			if v.Status != "deleted" {
				authors[v.AuthorID] += delta
			}
		}
		if len(counts) == 0 {
			return nil
		}
		// Create absent snapshots at zero before applying signed deltas.
		var seeds []map[string]any
		var values [][]any
		for _, v := range counts {
			seeds = append(seeds, map[string]any{"video_id": v.VideoID, "version": 1, "n": 0})
			values = append(values, []any{v.VideoID, v.N})
		}
		if err := db.Table("video_like_counts").Clauses(clause.OnConflict{DoNothing: true}).Create(&seeds).Error; err != nil {
			return err
		}
		if err := db.Exec("SELECT video_id FROM video_like_counts WHERE video_id IN ? ORDER BY video_id FOR UPDATE", ids).Error; err != nil {
			return err
		}
		return applyDeltas(db, values, authors, &snapshots)
	})
	return snapshots, err
}
func applyDeltas(db *gorm.DB, values [][]any, authors map[int64]int64, out *[]counter.Snapshot) error {
	var data []any
	var placeholders string
	for i, pair := range values {
		if i != 0 {
			placeholders += ","
		}
		placeholders += "(?::bigint,?::bigint)"
		data = append(data, pair...)
	}
	if err := db.Raw(`UPDATE video_like_counts c SET n=c.n+d.delta,version=c.version+1
 FROM (VALUES `+placeholders+`) d(id,delta)
 WHERE c.video_id=d.id AND c.n+d.delta>=0 RETURNING c.video_id,c.n,c.version`, data...).Scan(out).Error; err != nil {
		return err
	}
	if len(*out) != len(values) {
		return interaction.ErrGap
	}
	var ordered []int64
	for id, delta := range authors {
		if delta != 0 {
			ordered = append(ordered, id)
		}
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	if len(ordered) == 0 {
		return nil
	}
	var seeds []map[string]any
	data = nil
	placeholders = ""
	for i, id := range ordered {
		seeds = append(seeds, map[string]any{"user_id": id, "following": 0, "public_videos": 0, "received_likes": 0})
		if i != 0 {
			placeholders += ","
		}
		placeholders += "(?::bigint,?::bigint)"
		data = append(data, id, authors[id])
	}
	if err := db.Table("user_counts").Clauses(clause.OnConflict{DoNothing: true}).Create(&seeds).Error; err != nil {
		return err
	}
	if err := db.Exec("SELECT user_id FROM user_counts WHERE user_id IN ? ORDER BY user_id FOR UPDATE", ordered).Error; err != nil {
		return err
	}
	r := db.Exec(`UPDATE user_counts u SET received_likes=u.received_likes+d.delta
 FROM (VALUES `+placeholders+`) d(id,delta)
 WHERE u.user_id=d.id AND u.received_likes+d.delta>=0`, data...)
	if r.Error != nil {
		return r.Error
	}
	if int(r.RowsAffected) != len(ordered) {
		return interaction.ErrGap
	}
	return nil
}

func (s *Store) Snapshots(ctx context.Context, ids []int64) ([]counter.Snapshot, error) {
	var rows []counter.Snapshot
	err := s.db.WithContext(ctx).Table("video_like_counts").Where("video_id IN ?", ids).Find(&rows).Error
	return rows, failure(err)
}

func (s *Store) Positions(ctx context.Context) ([]interaction.Progress, error) {
	var rows []interaction.Progress
	err := s.db.WithContext(ctx).Table("like_progress").Find(&rows).Error
	return rows, err
}
