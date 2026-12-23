package feed

import (
	"context"
	"frametide/internal/outbox/kafka"
	"github.com/twmb/franz-go/pkg/kgo"
)

func (d Distributor) Run(ctx context.Context, client *kgo.Client) error {
	return kafka.Consume(ctx, client, d.Distribute)
}
