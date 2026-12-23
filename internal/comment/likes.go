package comment

import (
	"context"
	"frametide/internal/apperr"
	"frametide/internal/interaction"
	"github.com/google/uuid"
)

type Discussion struct {
	DB interface {
		Reader
		Visible(context.Context, int64, int64) (bool, error)
	}
	Likes interaction.Engine
}

func (d Discussion) Like(ctx context.Context, actor, video, id int64, on bool, op uuid.UUID) (interaction.Result, error) {
	visible, err := d.DB.Visible(ctx, video, id)
	if err != nil {
		return interaction.Result{}, err
	}
	if !visible {
		return interaction.Result{}, apperr.NotFound
	}
	return d.Likes.Set(ctx, actor, id, on, op)
}

func (d Discussion) List(ctx context.Context, p Page) (Listing, error) {
	page, err := d.DB.List(ctx, p)
	if err != nil || p.Viewer == 0 {
		return page, err
	}
	ids := make([]int64, 0, len(page.Items))
	for _, item := range page.Items {
		if item.DeletedAt.IsZero() {
			ids = append(ids, item.ID)
		}
	}
	liked, err := d.Likes.States(ctx, p.Viewer, ids)
	if err != nil {
		return Listing{}, err
	}
	for i := range page.Items {
		page.Items[i].Liked = liked[page.Items[i].ID]
	}
	return page, nil
}
