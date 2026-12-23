package postgres

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"frametide/internal/apperr"
	counts "frametide/internal/counter/postgres"
	"frametide/internal/interaction"
)

type Store struct{ Cursors }

func New(db *gorm.DB) *Store { return &Store{Cursors{db, interaction.VideoLikes}} }

type folders struct{ db *gorm.DB }

func failure(err error) error {
	var public *apperr.Error
	if err == nil || errors.As(err, &public) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return apperr.NotFound
	}
	return apperr.Unavailable
}
func (s *Store) WithinTx(ctx context.Context, fn func(interaction.FolderTx) error) error {
	return failure(s.db.WithContext(ctx).Transaction(func(db *gorm.DB) error { return fn(folders{db}) }))
}
func (t folders) LockActor(id int64) error {
	return t.db.Table("users").Select("id").Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Where("id=?", id).Take(&struct{ ID int64 }{}).Error
}
func (t folders) Public(id int64) (bool, error) {
	var v struct{ Status, Visibility, Moderation string }
	err := t.db.Table("videos").Clauses(clause.Locking{Strength: "SHARE"}).Where("id=?", id).Take(&v).Error
	return v.Status == "published" && v.Visibility == "public" && v.Moderation == "normal", err
}
func (t folders) Contains(actor, id int64) (bool, error) {
	var yes bool
	err := t.db.Raw("SELECT EXISTS(SELECT 1 FROM video_favorites WHERE user_id=? AND video_id=?)", actor, id).Scan(&yes).Error
	return yes, err
}
func (t folders) Save(actor, id int64, on bool, at time.Time) error {
	if on {
		if err := t.db.Exec("INSERT INTO video_favorites(user_id,video_id,created_at) VALUES(?,?,?)", actor, id, at).Error; err != nil {
			return err
		}
	} else {
		if err := t.Assign(actor, id, nil); err != nil {
			return err
		}
		if err := t.db.Exec("DELETE FROM video_favorites WHERE user_id=? AND video_id=?", actor, id).Error; err != nil {
			return err
		}
	}
	return counts.Favorite(t.db, id, actor, on)
}
func (t folders) Assign(actor, id int64, ids []int64) error {
	if err := t.db.Exec("DELETE FROM favorite_items WHERE user_id=? AND video_id=?", actor, id).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	rows := make([]map[string]any, 0, len(ids))
	for _, f := range ids {
		rows = append(rows, map[string]any{"user_id": actor, "video_id": id, "folder_id": f})
	}
	return t.db.Table("favorite_items").CreateInBatches(rows, 200).Error
}
func (t folders) Folders(actor int64) ([]interaction.Folder, error) {
	rows := []interaction.Folder{}
	err := t.db.Table("favorite_folders").Select("id,name").Where("user_id=?", actor).Find(&rows).Error
	return rows, err
}
func (s *Store) Folders(ctx context.Context, actor int64) ([]interaction.Folder, error) {
	rows := []interaction.Folder{}
	err := s.db.WithContext(ctx).Raw(`SELECT f.id,f.name,count(i.video_id) AS count
 FROM favorite_folders f LEFT JOIN favorite_items i ON f.user_id=i.user_id AND f.id=i.folder_id
 WHERE f.user_id=? GROUP BY f.id ORDER BY f.id DESC`, actor).Scan(&rows).Error
	return rows, failure(err)
}
func (t folders) Create(actor int64, f interaction.Folder, now time.Time) error {
	return t.db.Exec("INSERT INTO favorite_folders(id,user_id,name,created_at) VALUES(?,?,?,?)", f.ID, actor, f.Name, now).Error
}
func (t folders) Rename(actor int64, f interaction.Folder) error {
	return t.db.Exec("UPDATE favorite_folders SET name=? WHERE user_id=? AND id=?", f.Name, actor, f.ID).Error
}
func (t folders) Delete(actor, id int64) error {
	if err := t.db.Exec("DELETE FROM favorite_items WHERE user_id=? AND folder_id=?", actor, id).Error; err != nil {
		return err
	}
	return t.db.Exec("DELETE FROM favorite_folders WHERE user_id=? AND id=?", actor, id).Error
}
func history(db *gorm.DB, p interaction.Page) ([]interaction.Entry, error) {
	if p.ID > 0 {
		db = db.Where("(created_at,video_id)<(?,?)", p.Before, p.ID)
	}
	var rows []interaction.Entry
	err := db.Select("video_id,created_at").Order("created_at DESC,video_id DESC").Limit(p.Limit).Find(&rows).Error
	return rows, failure(err)
}

// folder -1 selects uncategorized items.
func (s *Store) Favorites(ctx context.Context, actor, folder int64, p interaction.Page) ([]interaction.Entry, error) {
	db := s.db.WithContext(ctx).Table("video_favorites f").Where("f.user_id=?", actor)
	if folder > 0 {
		var n int64
		if err := s.db.WithContext(ctx).Table("favorite_folders").Where("user_id=? AND id=?", actor, folder).Count(&n).Error; err != nil {
			return nil, failure(err)
		}
		if n == 0 {
			return nil, apperr.NotFound
		}
		db = db.Where("EXISTS(SELECT 1 FROM favorite_items i WHERE i.user_id=f.user_id AND i.video_id=f.video_id AND i.folder_id=?)", folder)
	} else if folder < 0 {
		db = db.Where("NOT EXISTS(SELECT 1 FROM favorite_items i WHERE i.user_id=f.user_id AND i.video_id=f.video_id)")
	}
	return history(db, p)
}
