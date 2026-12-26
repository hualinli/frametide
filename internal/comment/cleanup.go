package comment

import (
	"context"
	"encoding/json"
	"frametide/internal/delivery"

	"frametide/internal/outbox"
)

const Deleted = "comment.deleted"
const cleanupBatch = 2000

type Cleaner struct {
	Store interface {
		PurgeBatch(context.Context, int64, int) (int64, error)
	}
}

func (c Cleaner) Handle(ctx context.Context, raw []byte) error {
	var event outbox.Event
	if err := json.Unmarshal(raw, &event); err != nil {
		return delivery.Invalid("invalid_json")
	}
	if event.EventType != Deleted || event.SchemaVersion != 1 || event.AggregateID <= 0 || event.ID <= 0 {
		return delivery.Invalid("invalid_comment_deletion")
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := c.Store.PurgeBatch(ctx, event.AggregateID, cleanupBatch)
		if err != nil || n < cleanupBatch {
			return err
		}
	}
}
