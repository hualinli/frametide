package kafka

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/twmb/franz-go/pkg/kgo"

	"frametide/internal/outbox"
)

type Publisher struct {
	Client *kgo.Client
	Routes map[string]string
}

func (p Publisher) Publish(ctx context.Context, events []outbox.Event) ([]int64, error) {
	records := make([]*kgo.Record, 0, len(events))
	ids := make(map[*kgo.Record]int64, len(events))
	var first error
	for _, event := range events {
		topic := p.Routes[event.EventType]
		data, err := json.Marshal(event)
		if topic == "" || err != nil {
			if first == nil {
				first = fmt.Errorf("unroutable outbox event %d", event.ID)
			}
			continue
		}
		r := &kgo.Record{Topic: topic, Key: []byte(strconv.FormatInt(event.AggregateID, 10)), Value: data}
		records = append(records, r)
		ids[r] = event.ID
	}
	var confirmed []int64
	if len(records) == 0 {
		return nil, first
	}
	for _, result := range p.Client.ProduceSync(ctx, records...) {
		if result.Err != nil {
			if first == nil {
				first = result.Err
			}
			continue
		}
		confirmed = append(confirmed, ids[result.Record])
	}
	return confirmed, first
}
