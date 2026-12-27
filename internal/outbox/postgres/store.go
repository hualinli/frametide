package postgres

import (
	"context"
	"encoding/json"
	"frametide/internal/platform/tracing"
	"gorm.io/gorm"
	"time"

	"frametide/internal/outbox"
)

type Store struct{ db *gorm.DB }

func New(db *gorm.DB) *Store { return &Store{db} }

// The caller supplies its existing transaction, including any business writes.
func Append(ctx context.Context, tx *gorm.DB, e outbox.Event) error {
	return tx.WithContext(ctx).Exec(`INSERT INTO outbox_events(id,event_type,aggregate_id,schema_version,payload,created_at,attempts,next_attempt_at,trace_parent)
 VALUES(?,?,?,?,?::jsonb,?,0,?,NULLIF(?,''))`, e.ID, e.EventType, e.AggregateID, e.SchemaVersion, string(e.Payload), e.CreatedAt, time.Now().UTC(), tracing.Header(ctx)).Error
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
func (s *Store) Due(ctx context.Context, route string, limit int) ([]outbox.Event, error) {
	var events []outbox.Event
	err := s.db.WithContext(ctx).Table("outbox_events").Where("event_type=? AND next_attempt_at<=?", route, time.Now().UTC()).Order("next_attempt_at,id").Limit(limit).Find(&events).Error
	return events, err
}
func (s *Store) Finish(ctx context.Context, result outbox.Result) error {
	if len(result.Failures) == 0 {
		return s.Confirm(ctx, result.Ack)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := New(tx).Confirm(ctx, result.Ack); err != nil {
			return err
		}
		raw, err := json.Marshal(result.Failures)
		if err != nil {
			return err
		}
		// One statement for the failed subset, even if an entire batch is malformed.
		return tx.Exec(`WITH failures AS (
 SELECT * FROM jsonb_to_recordset(?::jsonb) AS x("ID" bigint,"Reason" text,"Attempts" int,"Due" timestamptz,"Dead" boolean)
 ), rescheduled AS (
 UPDATE outbox_events e SET attempts=f."Attempts",next_attempt_at=f."Due",last_error=f."Reason"
 FROM failures f WHERE e.id=f."ID" AND NOT f."Dead"
 ), moved AS (
 DELETE FROM outbox_events e USING failures f WHERE e.id=f."ID" AND f."Dead"
 RETURNING e.id,e.event_type,e.aggregate_id,e.schema_version,e.payload,e.created_at,f."Attempts",f."Reason"
 )
 INSERT INTO outbox_dead_letters(id,event_type,aggregate_id,schema_version,payload,created_at,attempts,last_error,failed_at,status,updated_at,replay_count)
 SELECT id,event_type,aggregate_id,schema_version,payload,created_at,"Attempts","Reason",?,'pending',?,0 FROM moved
 ON CONFLICT(id) DO UPDATE SET status='pending',last_error=excluded.last_error,updated_at=excluded.updated_at,attempts=excluded.attempts`, string(raw), time.Now().UTC(), time.Now().UTC()).Error
	})
}
