package feed

import (
	"context"
	"frametide/internal/delivery"
	"frametide/internal/outbox/kafka"
	"github.com/twmb/franz-go/pkg/kgo"
)

func (d Distributor) Run(ctx context.Context, client *kgo.Client, group string, a delivery.Archive) error {
	return (kafka.Consumer{Group: group, Archive: a, Handle: d.Distribute}).Run(ctx, client)
}
