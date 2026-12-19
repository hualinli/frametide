package bootstrap

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"frametide/internal/outbox"
	"frametide/internal/outbox/kafka"
	outboxpg "frametide/internal/outbox/postgres"
	"frametide/internal/platform/monitor"
	"frametide/internal/video"
)

const publicationTopic = "frametide.video.public"

func setting(key string, value, limit int) (int, error) {
	n, err := strconv.Atoi(env(key, strconv.Itoa(value)))
	if err != nil || n < 1 || n > limit {
		return 0, fmt.Errorf("%s must be in 1..%d", key, limit)
	}
	return n, nil
}
func brokers() []string { return strings.Split(env("FT_KAFKA_BROKERS", "127.0.0.1:9092"), ",") }
func RunRelay(ctx context.Context) error {
	batch, err := setting("FT_OUTBOX_BATCH", 200, 5000)
	if err != nil {
		return err
	}
	ms, err := setting("FT_OUTBOX_POLL_MS", 50, 60000)
	if err != nil {
		return err
	}
	db, pool, err := openDB(databaseURL(), monitor.New())
	if err != nil {
		return err
	}
	defer pool.Close()
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.RequiredAcks(kgo.AllISRAcks()), kgo.RecordDeliveryTimeout(10*time.Second))
	if err != nil {
		return err
	}
	defer client.Close()
	publisher := kafka.Publisher{Client: client, Routes: map[string]string{video.FirstPublished: publicationTopic}}
	return (outbox.Relay{Store: outboxpg.New(db), Publisher: publisher, Batch: batch, Poll: time.Duration(ms) * time.Millisecond}).Run(ctx)
}
