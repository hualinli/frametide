package bootstrap

import (
	"context"
	"fmt"
	"frametide/internal/delivery"
	"golang.org/x/sync/errgroup"
	"strconv"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"frametide/internal/comment"
	commentpg "frametide/internal/comment/postgres"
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
	db, pool, err := openDB(databaseURL(), monitor.New(), "RELAY", 2)
	if err != nil {
		return err
	}
	defer pool.Close()
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.RequiredAcks(kgo.AllISRAcks()), kgo.RecordDeliveryTimeout(10*time.Second))
	if err != nil {
		return err
	}
	defer client.Close()
	publisher := kafka.Publisher{Client: client, Routes: map[string]string{video.FirstPublished: publicationTopic, comment.Deleted: cleanupTopic}}
	group, life := errgroup.WithContext(ctx)
	for route := range publisher.Routes {
		r := outbox.Relay{Store: outboxpg.New(db), Publisher: publisher, Route: route, Batch: batch, Poll: time.Duration(ms) * time.Millisecond}
		group.Go(func() error { return r.Run(life) })
	}
	return group.Wait()
}

const cleanupTopic = "frametide.comment.deleted"

func RunCommentCleaner(ctx context.Context) error {
	db, pool, err := openDB(databaseURL(), monitor.New(), "CLEANER", 2)
	if err != nil {
		return err
	}
	defer pool.Close()
	const group = "frametide-comment-cleaner-v1"
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers()...), kgo.ConsumerGroup(group), kgo.ConsumeTopics(cleanupTopic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll())
	if err != nil {
		return err
	}
	defer client.CloseAllowingRebalance()
	cleaner := comment.Cleaner{Store: commentpg.New(db)}
	return (kafka.Consumer{Group: group, Archive: delivery.Postgres{DB: db}, Handle: cleaner.Handle}).Run(ctx, client)
}
