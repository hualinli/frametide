package integration

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"
	"gorm.io/gorm"

	"frametide/internal/feed"
	"frametide/internal/feed/inbox"
	feedpg "frametide/internal/feed/postgres"
	"frametide/internal/outbox"
	"frametide/internal/outbox/kafka"
	outboxpg "frametide/internal/outbox/postgres"
	"frametide/internal/video"
)

// Read our own offsets in the single-partition test topic, without changing
// any deployed consumer group's position. Use a disposable PostgreSQL database.
func TestFeedPipeline(t *testing.T) {
	broker, raw := os.Getenv("FT_TEST_KAFKA_BROKER"), os.Getenv("FT_TEST_REDIS_URL")
	if broker == "" || raw == "" {
		t.Skip("requires Kafka smoke topic and test Redis")
	}
	db := interactionDB(t)
	migrateFeed(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cfg := feed.Defaults()
	cfg.FanBatch = 1
	opts, err := redis.ParseURL(raw)
	ok(t, err)
	c := redis.NewClient(opts)
	defer c.Close()
	boxes := inbox.Boxes{Client: c, Config: cfg}
	actor := int64(uuid.New().ID()) + 500000000000000000
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []int64{actor, actor + 1} {
		ok(t, db.Exec("INSERT INTO users(id,username,password_hash,created_at) VALUES(?,?,?,?)", id, uuid.NewString()[:16], "-", now).Error)
		ok(t, db.Exec("INSERT INTO follows VALUES(?,?,?)", id, 1, now).Error)
	}
	token, e := boxes.Begin(ctx, actor)
	ok(t, e)
	if token == "" {
		t.Fatal("inbox already exists")
	}
	defer boxes.Invalidate(context.Background(), actor)
	ok(t, boxes.Finish(ctx, actor, token, nil))
	const topic = "frametide.smoke"
	producer, e := kgo.NewClient(kgo.SeedBrokers(broker))
	ok(t, e)
	defer producer.Close()
	marker := &kgo.Record{Topic: topic, Value: []byte(`{}`)}
	ok(t, producer.ProduceSync(ctx, marker).FirstErr())
	consumer, e := kgo.NewClient(kgo.SeedBrokers(broker), kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{topic: {0: kgo.NewOffset().At(marker.Offset + 1)}}))
	ok(t, e)
	defer consumer.Close()
	store := outboxpg.New(db)
	publisher := kafka.Publisher{Client: producer, Routes: map[string]string{video.FirstPublished: topic}}
	relay := outbox.Relay{Store: store, Publisher: publisher, Route: video.FirstPublished, Batch: 200}
	payload, e := json.Marshal(video.Publication{AuthorID: 1, VideoID: 14, Micros: now.UnixMicro()})
	ok(t, e)
	event := outbox.Event{ID: actor, AggregateID: 14, EventType: video.FirstPublished, SchemaVersion: 1, Payload: payload, CreatedAt: now}
	ok(t, db.Transaction(func(tx *gorm.DB) error { return outboxpg.Append(ctx, tx, event) }))
	// Send without cleanup to model interruption after ACK, then repeat via the relay.
	rows, e := store.Pending(ctx, 200)
	ok(t, e)
	result := publisher.Publish(ctx, rows)
	ok(t, result.Unavailable)
	if len(result.Ack) != 1 {
		t.Fatal(result)
	}
	n, e := relay.Once(ctx)
	ok(t, e)
	left, e := store.Pending(ctx, 200)
	ok(t, e)
	if n != 1 || len(left) > 0 {
		t.Fatal("wrong ACK handling", n, left)
	}
	dist := feed.Distributor{DB: feedpg.New(db), Boxes: boxes, Config: cfg}
	received := 0
	for received < 2 {
		records := consumer.PollRecords(ctx, 10)
		ok(t, records.Err())
		for _, r := range records.Records() {
			var got outbox.Event
			if json.Unmarshal(r.Value, &got) != nil || got.ID != actor {
				continue
			}
			ok(t, dist.Distribute(ctx, r.Value))
			received++
		}
	}
	got, ready, e := boxes.Read(ctx, actor, feed.Position{}, 40)
	ok(t, e)
	if !ready || len(got) != 1 || got[0].ID != 14 || !got[0].At.Equal(now) {
		t.Fatal("duplicate or missing delivery", ready, got)
	}
	_, ready, e = boxes.Read(ctx, actor+1, feed.Position{}, 40)
	ok(t, e)
	if ready {
		t.Fatal("cold reader was activated")
	}
}
