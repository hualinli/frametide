// Package delivery classifies record-local failures independently of transports.
package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"gorm.io/gorm"
)

type Invalid string

func (i Invalid) Error() string { return string(i) }

// Only explicitly marked record failures may exhaust a retry budget.
// Unclassified errors (including infrastructure failures) never go to DLQ.
type RecordError struct{ Code string }

func (r RecordError) Error() string { return r.Code }
func Reason(err error, attempts int) string {
	var bad Invalid
	if errors.As(err, &bad) {
		return string(bad)
	}
	var record RecordError
	if attempts >= 5 && errors.As(err, &record) {
		return record.Code
	}
	return ""
}

type Archive interface {
	Save(context.Context, string, *kgo.Record, string, int) error
}
type Postgres struct{ DB *gorm.DB }

func (s Postgres) Save(ctx context.Context, group string, r *kgo.Record, reason string, attempts int) error {
	headers, err := json.Marshal(r.Headers)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	return s.DB.WithContext(ctx).Exec(`INSERT INTO kafka_dead_letters
 (id,consumer_group,topic,partition_id,message_offset,message_key,payload,headers,attempts,last_error,failed_at,status,updated_at,replay_count)
 VALUES(?,?,?,?,?,?,?,?::jsonb,?,?,?,'pending',?,0)
 ON CONFLICT(consumer_group,topic,partition_id,message_offset) DO NOTHING`,
		uuid.New(), group, r.Topic, r.Partition, r.Offset, r.Key, r.Value, string(headers), attempts, reason, now, now).Error
}

// Quarantine blocks offset advancement on a failed archive for dedicated
// consumers that cannot rewind a partially processed batch.
func Quarantine(ctx context.Context, a Archive, group string, r *kgo.Record, reason string) error {
	for delay := 100 * time.Millisecond; ctx.Err() == nil; delay = min(5*time.Second, delay*2) {
		work, stop := context.WithTimeout(ctx, 5*time.Second)
		err := a.Save(work, group, r, reason, 1)
		stop()
		if err == nil {
			return nil
		}
		slog.Warn("dead letter storage unavailable", "group", group, "partition", r.Partition, "offset", r.Offset, "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return ctx.Err()
}
