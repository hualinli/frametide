package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"frametide/internal/outbox"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
)

type Publisher struct {
	Client *kgo.Client
	Routes map[string]string
}

func Record(topic string, e outbox.Event) (*kgo.Record, error) {
	if topic == "" || e.ID <= 0 || e.AggregateID <= 0 || e.SchemaVersion != 1 || e.CreatedAt.IsZero() {
		return nil, errors.New("invalid envelope or unsupported route")
	}
	data, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	return &kgo.Record{Topic: topic, Key: []byte(strconv.FormatInt(e.AggregateID, 10)), Value: data}, nil
}
func (p Publisher) Publish(ctx context.Context, events []outbox.Event) outbox.Result {
	var result outbox.Result
	var records []*kgo.Record
	source := make(map[*kgo.Record]outbox.Event)
	fail := func(e outbox.Event, reason string, dead bool) {
		n := e.Attempts + 1
		result.Failures = append(result.Failures, outbox.Failure{ID: e.ID, Reason: reason, Attempts: n, Dead: dead, Due: time.Now().UTC().Add(outbox.Backoff(n))})
	}
	for _, e := range events {
		rec, err := Record(p.Routes[e.EventType], e)
		if err != nil {
			fail(e, "invalid_envelope", true)
			continue
		}
		records = append(records, rec)
		source[rec] = e
	}
	if len(records) == 0 {
		return result
	}
	var transient []outbox.Event
	for _, r := range p.Client.ProduceSync(ctx, records...) {
		e := source[r.Record]
		switch {
		case r.Err == nil:
			result.Ack = append(result.Ack, e.ID)
		case errors.Is(r.Err, kerr.MessageTooLarge), errors.Is(r.Err, kerr.InvalidRecord):
			fail(e, "record_rejected", e.Attempts >= 4)
		default:
			transient = append(transient, e)
			result.Unavailable = r.Err
		}
	}
	if len(result.Ack) > 0 {
		for _, e := range transient {
			fail(e, "delivery_uncertain", false)
		}
		result.Unavailable = nil
	}
	return result
}
