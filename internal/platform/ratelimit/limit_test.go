package ratelimit

import (
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBound(t *testing.T) {
	l := New(t.Context(), nil)
	rule := Rule{"test", 1, 5, false}
	var accepted atomic.Int64
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d, _ := l.Allow(t.Context(), rule, "x"); d == 0 {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 5 {
		t.Fatal(accepted.Load())
	}
	for i := range l.shards {
		s := &l.shards[i]
		s.sweep(time.Now().Add(3 * time.Minute))
		s.Lock()
		if len(s.items) != 0 {
			t.Fatal("inactive entry")
		}
		s.Unlock()
	}
}
func TestShared(t *testing.T) {
	raw := os.Getenv("FT_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("Redis integration")
	}
	opts, e := redis.ParseURL(raw)
	if e != nil {
		t.Fatal(e)
	}
	r := redis.NewClient(opts)
	defer r.Close()
	ctx := t.Context()
	a, b := New(ctx, r), New(ctx, r)
	id := uuid.NewString()
	rule := Rule{"test", 1, 2, true}
	for _, lim := range []*Limiter{a, b} {
		if d, e := lim.Allow(ctx, rule, id); d != 0 || e != nil {
			t.Fatal(d, e)
		}
	}
	c := New(ctx, r)
	if d, e := c.Allow(ctx, rule, id); d <= 0 || e != nil {
		t.Fatal(d, e)
	}
	r.Close()
	if d, e := c.Allow(ctx, rule, id); d <= 0 || e != nil {
		t.Fatal("denial not cached", d, e)
	}
	if _, e := a.Allow(ctx, rule, "different"); e == nil {
		t.Fatal("redis failure allowed")
	}
}
