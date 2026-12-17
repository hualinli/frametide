package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"frametide/internal/apperr"
	"frametide/internal/user"
)

type accountRow struct {
	ID           int64 `gorm:"primaryKey;autoIncrement:false"`
	Username     string
	PasswordHash string
	CreatedAt    time.Time `gorm:"autoCreateTime:false"`
}

func (accountRow) TableName() string { return "users" }

func (a accountRow) identity() user.User {
	return user.User{ID: a.ID, Username: a.Username}
}

type nameWriter struct{ db *gorm.DB }

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func mapError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return user.ErrNotFound
	}
	var public *apperr.Error
	if err == nil || errors.As(err, &public) || errors.Is(err, user.ErrNotFound) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	return apperr.Unavailable
}

// Run the ownership check and write against one serializable snapshot. The
// callback can be retried, so keep hashing, ID allocation and I/O outside it.
func (r *Repository) WithinTx(ctx context.Context, fn func(user.NameWriter) error) error {
	var err error
	for _, delay := range [...]time.Duration{0, 15 * time.Millisecond, 60 * time.Millisecond} {
		if delay > 0 {
			// A competing transaction may still be committing. Wait outside
			// the transaction before acquiring a fresh snapshot.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return fn(nameWriter{db: tx})
		}, &sql.TxOptions{Isolation: sql.LevelSerializable})
		var pg *pgconn.PgError
		if !errors.As(err, &pg) {
			return mapError(err)
		}
		// A uniqueness conflict can race the read. Re-read the owner in a fresh
		// snapshot rather than treating an index error as a business decision.
		if pg.Code != "40001" && pg.Code != "40P01" && !(pg.Code == "23505" && pg.ConstraintName == "users_username_key") {
			return mapError(err)
		}
	}
	return mapError(err)
}

func (r nameWriter) NameOwner(ctx context.Context, name string) (int64, error) {
	var u accountRow
	err := r.db.WithContext(ctx).Select("id").Where("lower(username) = lower(?)", name).Limit(1).Find(&u).Error
	return u.ID, err
}

func (r nameWriter) Insert(ctx context.Context, u user.User, hash string, createdAt time.Time) error {
	row := accountRow{ID: u.ID, Username: u.Username, PasswordHash: hash, CreatedAt: createdAt}
	return r.db.WithContext(ctx).Create(&row).Error
}

func (r *Repository) Credentials(ctx context.Context, name string) (user.User, string, error) {
	var a accountRow
	err := r.db.WithContext(ctx).Select("id", "username", "password_hash").Where("lower(username) = lower(?)", name).Take(&a).Error
	return a.identity(), a.PasswordHash, mapError(err)
}

func (r *Repository) ByID(ctx context.Context, id int64) (user.User, error) {
	var a accountRow
	err := r.db.WithContext(ctx).Select("id", "username").Where("id = ?", id).Take(&a).Error
	return a.identity(), mapError(err)
}

func (r nameWriter) Rename(ctx context.Context, u user.User) error {
	result := r.db.WithContext(ctx).Model(&accountRow{}).Where("id = ?", u.ID).Update("username", u.Username)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return user.ErrNotFound
	}
	return nil
}
