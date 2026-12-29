package feed

import (
	"context"
	"frametide/internal/interaction"
)

// Extras are optional, keyed by video ID. Missing entries are unavailable.
type Extra struct {
	Nickname, AvatarID string
	Favorite           interaction.FavoriteInfo
}

type ExtraReader interface {
	Extras(context.Context, int64, []int64) (map[int64]Extra, error)
}
