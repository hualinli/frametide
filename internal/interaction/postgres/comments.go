package postgres

import (
	"context"
	"strings"

	"frametide/internal/counter"
	"frametide/internal/interaction"
	"gorm.io/gorm"
)

type Comments struct{ Cursors }

func NewComments(db *gorm.DB) *Comments { return &Comments{Cursors{db, interaction.CommentLikes}} }

func (s *Comments) Liked(ctx context.Context, actor int64, ids []int64) (map[int64]bool, error) {
	var found []int64
	err := s.db.WithContext(ctx).Table("comment_likes").Where("user_id=? AND comment_id IN ?", actor, ids).Pluck("comment_id", &found).Error
	out := make(map[int64]bool, len(found))
	for _, id := range found {
		out[id] = true
	}
	return out, failure(err)
}

// Serializing with Remove makes deletion final even for already queued events.
// Progress advances in the same transaction, including for discarded events.
func (s *Comments) Apply(ctx context.Context, p interaction.Progress, events []interaction.Event) ([]counter.Snapshot, error) {
	if len(events) == 0 {
		return nil, nil
	}
	if err := s.kind.Validate(p, events); err != nil {
		return nil, err
	}
	last := make(map[[2]int64]interaction.Event)
	var ids []int64
	for _, e := range events {
		ids = append(ids, e.Target)
		last[[2]int64{e.Target, e.Actor}] = e
	}
	err := s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		if err := s.advance(db, p, events[len(events)-1].ID); err != nil {
			return err
		}
		var live []int64
		if err := db.Raw("SELECT id FROM comments WHERE id IN ? AND deleted_at IS NULL ORDER BY id FOR UPDATE", ids).Scan(&live).Error; err != nil {
			return err
		}
		if len(live) == 0 {
			return nil
		}
		active := map[int64]bool{}
		for _, id := range live {
			active[id] = true
		}
		var insert []any
		var values []string
		var remove [][]any
		for _, e := range last {
			if !active[e.Target] {
				continue
			}
			if e.On {
				insert = append(insert, e.Target, e.Actor, e.At)
				values = append(values, "(?,?,?)")
			} else {
				remove = append(remove, []any{e.Target, e.Actor})
			}
		}
		delta := map[int64]int{}
		if len(insert) > 0 {
			var added []int64
			if err := db.Raw("INSERT INTO comment_likes(comment_id,user_id,created_at) VALUES "+strings.Join(values, ",")+" ON CONFLICT DO NOTHING RETURNING comment_id", insert...).Scan(&added).Error; err != nil {
				return err
			}
			for _, id := range added {
				delta[id]++
			}
		}
		if len(remove) > 0 {
			var removed []int64
			if err := db.Raw("DELETE FROM comment_likes WHERE (comment_id,user_id) IN ? RETURNING comment_id", remove).Scan(&removed).Error; err != nil {
				return err
			}
			for _, id := range removed {
				delta[id]--
			}
		}
		var rows []any
		values = nil
		for id, d := range delta {
			if d != 0 {
				rows = append(rows, id, d)
				values = append(values, "(?::bigint,?::bigint)")
			}
		}
		if len(rows) == 0 {
			return nil
		}
		return db.Exec("UPDATE comments c SET likes=c.likes+x.d FROM (VALUES "+strings.Join(values, ",")+") x(id,d) WHERE c.id=x.id", rows...).Error
	})
	return nil, err
}
