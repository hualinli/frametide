package user

import (
	"context"
	"time"

	"frametide/internal/platform/uow"
)

// User contains only the public identity. Credential data has a separate read path.
type User struct {
	ID       int64
	Username string
}

type NameWriter interface {
	NameOwner(ctx context.Context, name string) (int64, error)
	Insert(ctx context.Context, u User, hash string, createdAt time.Time) error
	Rename(ctx context.Context, u User) error
}

type Repository interface {
	uow.UnitOfWork[NameWriter]
	ByID(ctx context.Context, id int64) (User, error)
	Credentials(ctx context.Context, name string) (User, string, error)
}
