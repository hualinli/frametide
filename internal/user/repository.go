package user

import (
	"context"
	"errors"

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
	PasswordHash string `json:"-"`
}

func (account) TableName() string { return "users" }

type Repository struct{ db *gorm.DB }

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func mapError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_username_key" {
		return ErrUsernameTaken
	}
	return err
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
