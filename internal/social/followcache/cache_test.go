package followcache

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

type sourceFunc func(context.Context, int64) ([]int64, error)

func (f sourceFunc) All(ctx context.Context, id int64) ([]int64, error) { return f(ctx, id) }

func TestCache(t *testing.T) {
	raw := os.Getenv("FT_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("set FT_TEST_REDIS_URL")
	}
	opts, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(opts)
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	id := int64(uuid.New().ID()) + 1
	k := keys(id)
	defer client.Del(ctx, k...)
	const target int64 = 9123456789012345678
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	cache := New(client, sourceFunc(func(ctx context.Context, _ int64) ([]int64, error) {
		switch calls.Add(1) {
		case 1:
			close(started)
			select {
			case <-release:
				return []int64{target}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case 2:
			return nil, nil
		default:
			ids := []int64{target}
			for i := 1; i < 5000; i++ {
				ids = append(ids, int64(i))
			}
			return ids, nil
		}
	}), prometheus.NewRegistry())
	old := make(chan error, 1)
	lookup := func() ([]int64, error) { return cache.Lookup(ctx, id, []int64{target}) }
	go func() { _, err := lookup(); old <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("old snapshot not started")
	}
	// Simulate a committed unfollow while the old SQL result is paused.
	cache.Invalidate(ctx, id)
	if got, err := lookup(); err != nil || len(got) != 0 {
		t.Fatal("new generation joined old read", got, err)
	}
	close(release)
	if err := <-old; !errors.Is(err, stale) {
		t.Fatalf("stale publish: %v", err)
	}
	if got, err := lookup(); err != nil || len(got) != 0 || calls.Load() != 2 {
		t.Fatal("empty set not cached", got, err)
	}
	client.Del(ctx, k[0])
	for range 2 {
		got, err := lookup()
		if err != nil || len(got) != 1 || got[0] != target {
			t.Fatal(got, err)
		}
	}
	if calls.Load() != 3 || client.SCard(ctx, k[1]).Val() != 5001 {
		t.Fatal("incomplete set")
	}
	gen := client.Get(ctx, k[0]).Val()
	if err := cache.publish(ctx, k, gen, []int64{1, 1}); !errors.Is(err, stale) {
		t.Fatal("incomplete publish succeeded")
	}
	if client.SCard(ctx, k[1]).Val() != 5001 {
		t.Fatal("valid set replaced")
	}
}
