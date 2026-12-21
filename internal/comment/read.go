package comment

import (
	"context"
	"time"
)

type Page struct {
	Video, Root, Viewer int64
	Hot                 bool
	Time                time.Time
	ID, Likes           int64
	Limit               int
}
type Item struct {
	Comment
	Username, Nickname, AvatarID string
	ParentAuthor                 int64
	ParentName                   string
	Liked                        bool
	Replies                      int64
	CanDelete, IsCreator         bool
}
type Listing struct {
	Items []Item
	Total int64
}
type Reader interface {
	List(context.Context, Page) (Listing, error)
}
