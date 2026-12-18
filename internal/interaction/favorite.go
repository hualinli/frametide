// Package interaction owns private libraries and interaction semantics.
package interaction

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"frametide/internal/apperr"
	"frametide/internal/platform/uow"
)

type Folder struct {
	ID    int64  `json:"id,string"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
}
type Entry struct {
	VideoID   int64
	CreatedAt time.Time
}
type Page struct {
	Before time.Time
	ID     int64
	Limit  int
}
type FolderTx interface {
	LockActor(int64) error
	Public(int64) (bool, error)
	Contains(int64, int64) (bool, error)
	Save(int64, int64, bool, time.Time) error
	Folders(int64) ([]Folder, error)
	Assign(int64, int64, []int64) error
	Create(int64, Folder, time.Time) error
	Rename(int64, Folder) error
	Delete(int64, int64) error
}
type Library interface {
	uow.UnitOfWork[FolderTx]
	Folders(context.Context, int64) ([]Folder, error)
	Favorites(context.Context, int64, int64, Page) ([]Entry, error)
}
type IDs interface{ Next() (int64, error) }
type Favorites struct {
	DB  Library
	IDs IDs
}

func find(folders []Folder, id int64) bool {
	for _, f := range folders {
		if f.ID == id {
			return true
		}
	}
	return false
}
func (s Favorites) write(ctx context.Context, actor int64, fn func(FolderTx) error) error {
	return s.DB.WithinTx(ctx, func(tx FolderTx) error {
		if err := tx.LockActor(actor); err != nil {
			return err
		}
		return fn(tx)
	})
}

// A nil selection preserves existing assignments. An explicit empty selection
// removes all categories without removing the favorite.
func (s Favorites) Set(ctx context.Context, actor, id int64, on bool, selection []int64) error {
	return s.write(ctx, actor, func(tx FolderTx) error {
		exists, err := tx.Contains(actor, id)
		if err != nil {
			return err
		}
		if on {
			public, err := tx.Public(id)
			if err != nil {
				return err
			}
			if !public {
				return apperr.NotFound
			}
			if selection != nil {
				folders, err := tx.Folders(actor)
				if err != nil {
					return err
				}
				seen := map[int64]bool{}
				for _, fid := range selection {
					if seen[fid] || !find(folders, fid) {
						return apperr.InvalidFolder
					}
					seen[fid] = true
				}
			}
		}
		if exists != on {
			if err := tx.Save(actor, id, on, time.Now().UTC()); err != nil {
				return err
			}
		}
		if on && selection != nil {
			return tx.Assign(actor, id, selection)
		}
		return nil
	})
}
func (s Favorites) Folder(ctx context.Context, actor, id int64, name string, remove bool) (int64, error) {
	name = strings.TrimSpace(name)
	if !remove && (name == "" || utf8.RuneCountInString(name) > 50 || strings.ContainsAny(name, "\x00\n\r")) {
		return 0, apperr.InvalidFolder
	}
	result := id
	err := s.write(ctx, actor, func(tx FolderTx) error {
		folders, err := tx.Folders(actor)
		if err != nil {
			return err
		}
		if id != 0 && !find(folders, id) {
			return apperr.NotFound
		}
		if remove {
			return tx.Delete(actor, id)
		}
		for _, f := range folders {
			if f.ID != id && f.Name == name {
				return apperr.InvalidFolder
			}
		}
		if id != 0 {
			return tx.Rename(actor, Folder{ID: id, Name: name})
		}
		result, err = s.IDs.Next()
		if err != nil {
			return err
		}
		return tx.Create(actor, Folder{ID: result, Name: name}, time.Now().UTC())
	})
	return result, err
}
