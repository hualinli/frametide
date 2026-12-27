// Package outbox defines the publication envelope and a transaction-bound append port.
package outbox

import (
	"context"
	"encoding/json"
	"time"
)

type Event struct {
	TraceParent   string          `json:"-"`
	Attempts      int             `json:"-"`
	ID            int64           `json:"event_id,string"`
	EventType     string          `json:"event_type"`
	AggregateID   int64           `json:"aggregate_id,string"`
	SchemaVersion int             `json:"schema_version"`
	Payload       json.RawMessage `json:"payload"`
	CreatedAt     time.Time       `json:"created_at"`
}
type Appender interface {
	Append(context.Context, Event) error
}
