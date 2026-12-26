package bootstrap

import (
	"context"
	"frametide/internal/delivery"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"frametide/internal/platform/monitor"
	"frametide/internal/watch"
	watchpg "frametide/internal/watch/postgres"
)

func RunWatchWorker(ctx context.Context) error {
	db, pool, err := openDB(databaseURL(), monitor.New(), "WATCH", 4)
	if err != nil {
		return err
	}
	defer pool.Close()
	if _, err = pool.ExecContext(ctx, "SELECT session_id FROM watch_sessions LIMIT 0"); err != nil {
		return err
	}
	consumer, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.ConsumerGroup("frametide-watch-v1"),
		kgo.ConsumeTopics(watch.Topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(), kgo.FetchMinBytes(16384), kgo.FetchMaxWait(100*time.Millisecond))
	if err != nil {
		return err
	}
	defer consumer.CloseAllowingRebalance()
	slog.Info("starting playback analytics worker")
	return (watch.Kafka{Client: consumer, Archive: delivery.Postgres{DB: db}}).Run(ctx, watchpg.New(db))
}
func watchProducer() (*kgo.Client, error) {
	return kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.MaxBufferedRecords(10000), kgo.RequiredAcks(kgo.AllISRAcks()), kgo.RecordDeliveryTimeout(3*time.Second))
}
