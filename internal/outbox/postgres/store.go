package postgres

import (
	"context"
	"gorm.io/gorm"

	"frametide/internal/outbox"
)

type Store struct{ db *gorm.DB }

func New(db *gorm.DB) *Store { return &Store{db} }

// The caller supplies its existing transaction, including any business writes.
func Append(ctx context.Context, tx *gorm.DB, e outbox.Event) error {
	return tx.WithContext(ctx).Exec(`INSERT INTO outbox_events(id,event_type,aggregate_id,schema_version,payload,created_at)
 VALUES(?,?,?,?,?::jsonb,?)`, e.ID, e.EventType, e.AggregateID, e.SchemaVersion, string(e.Payload), e.CreatedAt).Error
}
func (s *Store) Pending(ctx context.Context, limit int) ([]outbox.Event, error) {
	var events []outbox.Event
	err := s.db.WithContext(ctx).Table("outbox_events").Order("id").Limit(limit).Find(&events).Error
	return events, err
}
func (s *Store) Confirm(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Exec("DELETE FROM outbox_events WHERE id IN ?", ids).Error
}
