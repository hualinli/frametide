package user

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

type User struct {
	ID       int64  `json:"id,string" gorm:"primaryKey;autoIncrement:false"`
	Username string `json:"username"`
}

// Only credential queries load the password hash.
type account struct {
	User         `gorm:"embedded"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"-" gorm:"autoCreateTime:false"`
}

func (account) TableName() string { return "users" }

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func mapError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

// Run the ownership check and write against one serializable snapshot. The
// callback can be retried, so keep hashing, ID allocation and I/O outside it.
func (r *Repository) writeName(ctx context.Context, fn func(*Repository) error) error {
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
			return fn(NewRepository(tx))
		}, &sql.TxOptions{Isolation: sql.LevelSerializable})
		var pg *pgconn.PgError
		if !errors.As(err, &pg) {
			return err
		}
		// A uniqueness conflict can race the read. Re-read the owner in a fresh
		// snapshot rather than treating an index error as a business decision.
		if pg.Code != "40001" && pg.Code != "40P01" && !(pg.Code == "23505" && pg.ConstraintName == "users_username_key") {
			return err
		}
	}
	return err
}

func (r *Repository) nameOwner(ctx context.Context, name string) (int64, error) {
	var u User
	err := r.db.WithContext(ctx).Select("id").Where("lower(username) = lower(?)", name).Limit(1).Find(&u).Error
	return u.ID, err
}

func (r *Repository) insert(ctx context.Context, a account) error {
	return mapError(r.db.WithContext(ctx).Create(&a).Error)
}

func (r *Repository) byName(ctx context.Context, name string) (account, error) {
	var a account
	err := r.db.WithContext(ctx).Where("lower(username) = lower(?)", name).Take(&a).Error
	return a, mapError(err)
}

func (r *Repository) ByID(ctx context.Context, id int64) (User, error) {
	var u User
	err := r.db.WithContext(ctx).Select("id", "username").Where("id = ?", id).Take(&u).Error
	return u, mapError(err)
}

func (r *Repository) rename(ctx context.Context, u User) error {
	result := r.db.WithContext(ctx).Model(&account{}).Where("id = ?", u.ID).Update("username", u.Username)
	if result.Error != nil {
		return mapError(result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
