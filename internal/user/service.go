package user

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alexedwards/argon2id"
	"golang.org/x/text/unicode/norm"

	"frametide/internal/platform/snowflake"
)

var (
	ErrInvalidUsername = errors.New("invalid username")
	ErrInvalidPassword = errors.New("invalid password")
	ErrUsernameTaken   = errors.New("username already taken")
	ErrCredentials     = errors.New("invalid username or password")
	ErrNotFound        = errors.New("user not found")
	ErrBusy            = errors.New("password worker limit reached")
)

var usernamePattern = regexp.MustCompile(`^[\p{L}\p{N}_]{1,32}$`)

func normalizeUsername(raw string) (string, error) {
	name := norm.NFC.String(strings.TrimSpace(raw))
	if !usernamePattern.MatchString(name) {
		return "", ErrInvalidUsername
	}
	return name, nil
}

var passwordParams = &argon2id.Params{
	Memory: 19 * 1024, Iterations: 2, Parallelism: 1, SaltLength: 16, KeyLength: 32,
}

type Service struct {
	repo      *Repository
	ids       *snowflake.Generator
	hashSlots chan struct{}
	dummyHash string
}

func NewService(repo *Repository, ids *snowflake.Generator) (*Service, error) {
	// Missing users must still pay the cost of one normal password check.
	dummy, err := argon2id.CreateHash("unused login placeholder", passwordParams)
	if err != nil {
		return nil, err
	}
	return &Service{repo: repo, ids: ids, hashSlots: make(chan struct{}, 4), dummyHash: dummy}, nil
}

// Bound the memory spent on simultaneous Argon2id calculations.
func (s *Service) acquire() bool {
	select {
	case s.hashSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Service) Register(ctx context.Context, raw, password string) (User, error) {
	name, err := normalizeUsername(raw)
	if err != nil {
		return User{}, err
	}
	if n := utf8.RuneCountInString(password); n < 8 || n > 128 || strings.TrimSpace(password) == "" {
		return User{}, ErrInvalidPassword
	}
	if !s.acquire() {
		return User{}, ErrBusy
	}
	hash, err := argon2id.CreateHash(password, passwordParams)
	<-s.hashSlots
	if err != nil {
		return User{}, err
	}
	id, err := s.ids.Next()
	if err != nil {
		return User{}, err
	}
	u := User{ID: id, Username: name}
	a := account{User: u, PasswordHash: hash, CreatedAt: time.Now().UTC()}
	err = s.repo.writeName(ctx, func(tx *Repository) error {
		owner, err := tx.nameOwner(ctx, name)
		if err != nil {
			return err
		}
		if owner != 0 {
			return ErrUsernameTaken
		}
		return tx.insert(ctx, a)
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}

func (s *Service) Authenticate(ctx context.Context, raw, password string) (User, error) {
	name, err := normalizeUsername(raw)
	if err != nil || password == "" || utf8.RuneCountInString(password) > 128 {
		return User{}, ErrCredentials
	}
	a, err := s.repo.byName(ctx, name)
	missing := errors.Is(err, ErrNotFound)
	if missing {
		a.PasswordHash = s.dummyHash
	} else if err != nil {
		return User{}, err
	}
	if !s.acquire() {
		return User{}, ErrBusy
	}
	defer func() { <-s.hashSlots }()
	ok, err := argon2id.ComparePasswordAndHash(password, a.PasswordHash)
	if err != nil {
		return User{}, err
	}
	if missing || !ok {
		return User{}, ErrCredentials
	}
	return a.User, nil
}

func (s *Service) Get(ctx context.Context, id int64) (User, error) {
	return s.repo.ByID(ctx, id)
}

func (s *Service) Rename(ctx context.Context, id int64, raw string) (User, error) {
	name, err := normalizeUsername(raw)
	if err != nil {
		return User{}, err
	}
	u := User{ID: id, Username: name}
	err = s.repo.writeName(ctx, func(tx *Repository) error {
		owner, err := tx.nameOwner(ctx, name)
		if err != nil {
			return err
		}
		if owner != 0 && owner != id {
			return ErrUsernameTaken
		}
		return tx.rename(ctx, u)
	})
	if err != nil {
		return User{}, err
	}
	return u, nil
}
