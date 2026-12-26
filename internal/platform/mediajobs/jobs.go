package mediajobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"

	"frametide/internal/delivery"
	"frametide/internal/media"
	"frametide/internal/upload"
)

const topic = "frametide.media.jobs"

type Jobs struct {
	client *kgo.Client
	redis  *redis.Client
}

func New(brokers []string, rdb *redis.Client, worker bool) (*Jobs, error) {
	opts := []kgo.Opt{kgo.SeedBrokers(brokers...), kgo.MaxBufferedRecords(1000), kgo.RecordDeliveryTimeout(15 * time.Second)}
	if worker {
		opts = append(opts, kgo.ConsumerGroup("frametide-media-v1"), kgo.ConsumeTopics(topic), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll())
	}
	client, err := kgo.NewClient(opts...)
	if err != nil {
		return nil, err
	}
	return &Jobs{client, rdb}, nil
}

func (j *Jobs) Close() { j.client.CloseAllowingRebalance() }

func (j *Jobs) Queue(a media.Asset) {
	task := upload.Task{ID: a.ID, State: a.State, Generation: a.StateVersion}
	b, err := json.Marshal(task)
	if err != nil {
		return
	}
	j.client.TryProduce(context.Background(), &kgo.Record{Topic: topic, Key: []byte(strconv.FormatInt(a.ID, 10)), Value: b}, func(_ *kgo.Record, err error) {
		if err != nil {
			slog.Warn("media dispatch deferred to sweep", "media_id", a.ID)
		}
	})
}

func channel(id int64) string { return "frametide:upload:" + strconv.FormatInt(id, 10) }

func (j *Jobs) Changed(ctx context.Context, id int64) {
	if err := j.redis.Publish(ctx, channel(id), "refresh").Err(); err != nil {
		slog.Warn("media notification missed", "media_id", id)
	}
}

// Subscribe before reading the snapshot. Drop duplicates; a reconnect always reads PostgreSQL.
func (j *Jobs) Watch(ctx context.Context, id int64) (<-chan *redis.Message, func(), error) {
	sub := j.redis.Subscribe(ctx, channel(id))
	if _, err := sub.ReceiveTimeout(ctx, 2*time.Second); err != nil {
		sub.Close()
		return nil, nil, err
	}
	return sub.Channel(), func() { sub.Close() }, nil
}

func (j *Jobs) Run(ctx context.Context, service *upload.Service, probe upload.Inspector, archive delivery.Archive) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				timeout, cancel := context.WithTimeout(ctx, 4*time.Second)
				err := service.Sweep(timeout)
				cancel()
				if err != nil {
					slog.Warn("media compensation failed", "error", err)
				}
			}
		}
	}()
	defer func() { <-done }()
	for ctx.Err() == nil {
		f := j.client.PollRecords(ctx, 1)
		if err := f.Err(); err != nil && !errors.Is(err, context.Canceled) {
			slog.Warn("media poll failed", "error", err)
			time.Sleep(time.Second)
		}
		for _, r := range f.Records() {
			var task upload.Task
			if json.Unmarshal(r.Value, &task) != nil || task.ID <= 0 || (task.State != media.Verifying && task.State != media.Recycling) {
				if delivery.Quarantine(ctx, archive, "frametide-media-v1", r, "invalid_media_task") != nil {
					return
				}
			} else if err := service.Process(ctx, task, probe); err != nil {
				slog.Warn("media task deferred to sweep", "media_id", task.ID, "error", err)
			}
			// Unfinished uploads remain eligible for compensation even after this offset advances.
			if ctx.Err() == nil {
				commit, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := j.client.CommitRecords(commit, r)
				cancel()
				if err != nil {
					slog.Warn("media offset commit failed", "error", err)
				}
			}
		}
		j.client.AllowRebalance()
	}
}
