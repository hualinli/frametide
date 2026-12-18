// Package followcache caches complete outgoing sets. PostgreSQL remains authoritative.
package followcache

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

type Source interface {
	All(context.Context, int64) ([]int64, error)
}
type Cache struct {
	client   *redis.Client
	source   Source
	loads    singleflight.Group
	outcomes *prometheus.CounterVec
}

func New(client *redis.Client, source Source, registry prometheus.Registerer) *Cache {
	outcomes := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "frametide_follow_cache_total", Help: "Follow cache operations by outcome."}, []string{"outcome"})
	registry.MustRegister(outcomes)
	return &Cache{client: client, source: source, outcomes: outcomes}
}
func (c *Cache) count(label string) { c.outcomes.WithLabelValues(label).Inc() }
func keys(id int64) []string {
	prefix := "following:{" + strconv.FormatInt(id, 10) + "}:"
	return []string{prefix + "generation", prefix + "members"}
}

// Missing generation means any remaining members are untrusted. Return the
// generation on misses only. IDs stay strings to preserve all 63 Snowflake bits.
var read = redis.NewScript(`
local gen = redis.call('GET', KEYS[1])
if not gen then
  redis.call('UNLINK', KEYS[2])
  redis.call('SET', KEYS[1], ARGV[1], 'EX', 900)
  return ARGV[1]
end
if redis.call('SISMEMBER', KEYS[2], '0') == 0 then return gen end
return redis.call('SMISMEMBER', KEYS[2], unpack(ARGV, 2))
`)
var invalidate = redis.NewScript(`
redis.call('SET', KEYS[1], ARGV[1], 'EX', 900)
return redis.call('UNLINK', KEYS[2])
`)

func (c *Cache) Invalidate(ctx context.Context, id int64) {
	var err error
	for range 2 {
		attempt, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		err = invalidate.Run(attempt, c.client, keys(id), uuid.NewString()).Err()
		cancel()
		if err == nil {
			c.count("invalidated")
			return
		}
	}
	c.count("invalidation_failed")
	slog.Warn("follow cache invalidation failed", "actor", id, "error", err)
}

var stale = errors.New("stale follow cache generation")

func (c *Cache) Lookup(ctx context.Context, id int64, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 100 {
		return nil, errors.New("follow lookup too large")
	}
	k := keys(id)
	args := []any{uuid.NewString()}
	for _, other := range ids {
		args = append(args, strconv.FormatInt(other, 10))
	}
	attempt, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	value, err := read.Run(attempt, c.client, k, args...).Result()
	cancel()
	if err != nil {
		c.count("fallback")
		return nil, err
	}
	var result []int64
	if flags, ok := value.([]any); ok && len(flags) == len(ids) {
		c.count("hit")
		for i, flag := range flags {
			if flag == int64(1) {
				result = append(result, ids[i])
			}
		}
		return result, nil
	}
	gen, ok := value.(string)
	if !ok {
		return nil, stale
	}
	c.count("miss")
	// Readers after an invalidation must never join an older in-flight load.
	done := c.loads.DoChan(k[0]+gen, func() (any, error) {
		work, stop := context.WithTimeout(context.WithoutCancel(ctx), 1500*time.Millisecond)
		defer stop()
		all, err := c.source.All(work, id)
		if err != nil {
			return nil, err
		}
		if err = c.publish(work, k, gen, all); err != nil {
			return nil, err
		}
		members := make(map[int64]bool, len(all))
		for _, target := range all {
			members[target] = true
		}
		return members, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case loaded := <-done:
		if loaded.Err != nil {
			c.count("fallback")
			return nil, loaded.Err
		}
		set := loaded.Val.(map[int64]bool)
		for _, other := range ids {
			if set[other] {
				result = append(result, other)
			}
		}
		return result, nil
	}
}

// Each chunk expires independently of the client finishing the pipeline.
// Eviction between chunks cannot restore either the marker or expected size.
const chunk = `
redis.call('SADD', KEYS[1], unpack(ARGV))
return redis.call('EXPIRE', KEYS[1], 60)
`

var publish = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] or
   redis.call('SISMEMBER', KEYS[3], '0') ~= 1 or
   redis.call('SCARD', KEYS[3]) ~= tonumber(ARGV[2]) then
   redis.call('UNLINK', KEYS[3])
   return 0
end
redis.call('UNLINK', KEYS[2])
redis.call('RENAME', KEYS[3], KEYS[2])
redis.call('EXPIRE', KEYS[2], ARGV[3])
return 1
`)

func (c *Cache) publish(ctx context.Context, k []string, gen string, ids []int64) error {
	tmp := k[1] + ":tmp:" + uuid.NewString()
	_, err := c.client.Pipelined(ctx, func(p redis.Pipeliner) error {
		batch := []any{"0"}
		for _, id := range ids {
			batch = append(batch, strconv.FormatInt(id, 10))
			if len(batch) == 256 {
				p.Eval(ctx, chunk, []string{tmp}, batch...)
				batch = nil
			}
		}
		if len(batch) > 0 {
			p.Eval(ctx, chunk, []string{tmp}, batch...)
		}
		return nil
	})
	if err != nil {
		return err
	}
	n, err := publish.Run(ctx, c.client, append(k, tmp), gen, len(ids)+1, 300+rand.IntN(61)).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		c.count("rejected")
		return stale
	}
	c.count("published")
	return nil
}
