package integration

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
)

// TestKafkaBacklog starts the consumer only after Kafka has acknowledged the entire burst.
func TestKafkaBacklog(t *testing.T) {
	broker := os.Getenv("FT_TEST_KAFKA_BROKER")
	if broker == "" {
		t.Skip("run make kafka-smoke with the local broker")
	}
	const topic = "frametide.smoke"
	const count = 100
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	producer, err := kgo.NewClient(kgo.SeedBrokers(broker))
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	type message struct {
		Run string `json:"run"`
		Seq int    `json:"seq"`
	}
	run := uuid.NewString()
	records := make([]*kgo.Record, count)
	for i := range records {
		data, err := json.Marshal(message{Run: run, Seq: i})
		if err != nil {
			t.Fatal(err)
		}
		records[i] = &kgo.Record{Topic: topic, Key: []byte(run), Value: data}
	}
	if err := producer.ProduceSync(ctx, records...).FirstErr(); err != nil {
		t.Fatal(err)
	}
	first := records[0]
	t.Logf("Kafka acknowledged %d records before the consumer started", count)

	// Start at this run's offset so previous smoke tests need no topic reset.
	consumer, err := kgo.NewClient(kgo.SeedBrokers(broker),
		kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{
			topic: {first.Partition: kgo.NewOffset().At(first.Offset)},
		}))
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()
	received := 0
	for received < count {
		batch := consumer.PollRecords(ctx, 10)
		if errs := batch.Errors(); len(errs) != 0 {
			t.Fatal(errs)
		}
		for _, record := range batch.Records() {
			if string(record.Key) != run {
				continue
			}
			var got message
			if err := json.Unmarshal(record.Value, &got); err != nil {
				t.Fatal(err)
			}
			if got.Run != run || got.Seq != received {
				t.Fatalf("got %+v, expected run %s sequence %d", got, run, received)
			}
			received++
		}
	}
	t.Logf("read %d records in order, at most 10 per poll", received)
}
