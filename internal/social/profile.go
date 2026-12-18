package social

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"

	"frametide/internal/apperr"
	"frametide/internal/platform/picture"
)

type ProfileStore interface {
	SaveText(context.Context, int64, string, string, time.Time) error
	SaveAvatar(context.Context, int64, uuid.UUID, []byte, time.Time) error
	Avatar(context.Context, int64, uuid.UUID) ([]byte, error)
}
type Profiles struct {
	store ProfileStore
	slots chan struct{}
}

func NewProfiles(store ProfileStore) *Profiles {
	return &Profiles{store: store, slots: make(chan struct{}, 2)}
}
func (p *Profiles) Edit(ctx context.Context, id int64, nickname, bio string) error {
	nickname = norm.NFC.String(strings.TrimSpace(nickname))
	bio = strings.TrimSpace(bio)
	if utf8.RuneCountInString(nickname) > 32 || utf8.RuneCountInString(bio) > 200 || strings.ContainsAny(nickname, "\n\r\t\x00") || strings.ContainsRune(bio, 0) {
		return apperr.InvalidProfile
	}
	return p.store.SaveText(ctx, id, nickname, bio, time.Now().UTC())
}
func (p *Profiles) Upload(ctx context.Context, id int64, raw []byte) error {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		return apperr.Busy
	}
	data, _, _, err := picture.JPEG(raw, 256)
	if err != nil {
		return apperr.InvalidAvatar
	}
	return p.store.SaveAvatar(ctx, id, uuid.New(), data, time.Now().UTC())
}
func (p *Profiles) Avatar(ctx context.Context, id int64, key uuid.UUID) ([]byte, error) {
	return p.store.Avatar(ctx, id, key)
}
