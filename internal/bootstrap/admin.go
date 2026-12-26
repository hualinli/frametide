package bootstrap

import (
	"context"
	"io"
	"time"

	"frametide/internal/delivery/admin"
	"github.com/jackc/pgx/v5"
	"github.com/twmb/franz-go/pkg/kgo"
)

func RunAdmin(ctx context.Context, source, action, id string, out io.Writer) error {
	db, err := pgx.Connect(ctx, databaseURL())
	if err != nil {
		return err
	}
	defer db.Close(ctx)
	return admin.Run(ctx, db, source, action, id, func(ctx context.Context, r *kgo.Record) error {
		client, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.RecordPartitioner(kgo.ManualPartitioner()), kgo.RequiredAcks(kgo.AllISRAcks()), kgo.RecordDeliveryTimeout(10*time.Second))
		if err != nil {
			return err
		}
		defer client.Close()
		return client.ProduceSync(ctx, r).FirstErr()
	}, out)
}
