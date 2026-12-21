package postgres

import (
	"context"
	"database/sql"
	"strings"

	"gorm.io/gorm"

	"frametide/internal/apperr"
	"frametide/internal/comment"
)

type row struct {
	comment.Comment              `gorm:"embedded"`
	Username, Nickname, AvatarID string
	ParentAuthor                 int64
	ParentName                   string
	Liked                        bool
	Replies                      int64
}

func (s *Store) List(ctx context.Context, p comment.Page) (comment.Listing, error) {
	var page comment.Listing
	err := s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		// The total, visibility and enriched rows must describe the same snapshot.
		t := tx{db: db, readOnly: true}
		owner, err := t.PublicAuthor(p.Video)
		if err != nil {
			return err
		}
		if p.Root != 0 {
			root, err := t.Target(p.Video, p.Root, false)
			if err != nil {
				return err
			}
			if root.RootID != 0 {
				return apperr.NotFound
			}
		}
		if err = db.Raw("SELECT COALESCE(sum(n),0) FROM comment_counts WHERE target=?", p.Video).Scan(&page.Total).Error; err != nil {
			return err
		}
		// Page keys first. Enrich only this page with people, counts and viewer state.
		q := db.Table("comments").Where("video_id=?", p.Video)
		order := "created_at DESC,id DESC"
		if p.Root != 0 {
			q = q.Where("root_id=? AND deleted_at IS NULL", p.Root)
			order = "created_at ASC,id ASC"
			if p.ID != 0 {
				q = q.Where("(created_at,id)>(?,?)", p.Time, p.ID)
			}
		} else {
			q = q.Where("root_id IS NULL AND (deleted_at IS NULL OR EXISTS(SELECT 1 FROM reply_counts rc WHERE rc.target=comments.id AND rc.n>0))")
			if p.Hot {
				order = "likes DESC,created_at DESC,id DESC"
				if p.ID != 0 {
					q = q.Where("(likes,created_at,id)<(?,?,?)", p.Likes, p.Time, p.ID)
				}
			} else if p.ID != 0 {
				q = q.Where("(created_at,id)<(?,?)", p.Time, p.ID)
			}
		}
		var rows []row
		err = db.Table("(?) AS c", q.Order(order).Limit(p.Limit)).
			Select(`c.*,u.username,p.nickname,p.avatar_id,cl.user_id IS NOT NULL AS liked,
 par.author_id AS parent_author,COALESCE(NULLIF(pp.nickname,''),pu.username) AS parent_name,
 COALESCE((SELECT sum(n) FROM reply_counts rc WHERE rc.target=c.id),0) AS replies`).
			Joins("JOIN users u ON u.id=c.author_id").
			Joins("LEFT JOIN profiles p ON p.user_id=c.author_id").
			Joins("LEFT JOIN comment_likes cl ON cl.comment_id=c.id AND cl.user_id=?", p.Viewer).
			Joins("LEFT JOIN comments par ON par.id=c.parent_id AND par.deleted_at IS NULL").
			Joins("LEFT JOIN users pu ON pu.id=par.author_id").
			Joins("LEFT JOIN profiles pp ON pp.user_id=par.author_id").
			Order("c." + strings.ReplaceAll(order, ",", ",c.")).Find(&rows).Error
		if err != nil {
			return err
		}
		for _, r := range rows {
			item := comment.Item{Comment: r.Comment, Replies: r.Replies}
			if r.DeletedAt.IsZero() {
				item.Username, item.Nickname, item.AvatarID = r.Username, r.Nickname, r.AvatarID
				item.ParentAuthor, item.ParentName = r.ParentAuthor, r.ParentName
				item.Liked, item.CanDelete, item.IsCreator = r.Liked, r.CanRemove(p.Viewer, owner), r.AuthorID == owner
			} else {
				item.AuthorID = 0
				item.Body = ""
			}
			page.Items = append(page.Items, item)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return page, failure(err)
}
