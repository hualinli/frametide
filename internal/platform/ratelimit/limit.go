// Package ratelimit limits individual identities. It never queues HTTP requests.
package ratelimit

import (
	"context"
	"hash/maphash"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
)

type Rule struct {
	Name      string
	PerSecond int
	Burst     int
	Shared    bool
}

type entry struct {
	bucket        *rate.Limiter
	last, blocked time.Time
}
type shard struct {
	sync.Mutex
	items    map[string]*entry
	overflow map[Rule]*rate.Limiter
}
type Limiter struct {
	seed   maphash.Seed
	shards [64]shard
	client *redis.Client
}

func New(ctx context.Context, client *redis.Client) *Limiter {
	l := &Limiter{client: client, seed: maphash.MakeSeed()}
	for i := range l.shards {
		l.shards[i].items = make(map[string]*entry)
		l.shards[i].overflow = make(map[Rule]*rate.Limiter)
	}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				l.shards[i%64].sweep(now)
			}
		}
	}()
	return l
}

const maxEntries = 1024

func (s *shard) sweep(now time.Time) {
	s.Lock()
	defer s.Unlock()
	for k, v := range s.items {
		if now.Sub(v.last) > 2*time.Minute && !now.Before(v.blocked) && v.bucket.TokensAt(now) >= float64(v.bucket.Burst()) {
			delete(s.items, k)
		}
	}
}

// The clock and the outstanding debt are both in integer microseconds.
var gcra = redis.NewScript(`
local t=redis.call('TIME')
local now=t[1]*1000000+t[2]
local interval=tonumber(ARGV[1])
local next=math.max(now,tonumber(redis.call('GET',KEYS[1])) or now)+interval
local wait=next-now-tonumber(ARGV[2])*interval
if wait>0 then return wait end
redis.call('SET',KEYS[1],string.format('%.0f',next),'PX',math.ceil((next-now)/1000))
return 0`)

// Rules are a fixed catalogue. Full shards share a fallback per rule. They
// never replace an active identity with a freshly filled bucket.
func (l *Limiter) Allow(ctx context.Context, r Rule, identity string) (time.Duration, error) {
	key := "ft:rl:" + r.Name + ":" + identity
	s := &l.shards[maphash.String(l.seed, key)%64]
	s.Lock()
	now := time.Now()
	v := s.items[key]
	if v == nil && len(s.items) < maxEntries {
		v = &entry{bucket: rate.NewLimiter(rate.Limit(r.PerSecond), r.Burst)}
		s.items[key] = v
	}
	var b *rate.Limiter
	if v == nil {
		b = s.overflow[r]
		if b == nil {
			b = rate.NewLimiter(1, 1)
			s.overflow[r] = b
		}
	} else {
		v.last = now
		if now.Before(v.blocked) {
			wait := v.blocked.Sub(now)
			s.Unlock()
			return wait, nil
		}
		b = v.bucket
	}
	allowed := b.AllowN(now, 1)
	s.Unlock()
	if !allowed {
		return time.Second, nil
	}
	if !r.Shared {
		return 0, nil
	}
	bounded, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	interval := (1000000 + r.PerSecond - 1) / r.PerSecond
	us, err := gcra.Run(bounded, l.client, []string{key}, interval, r.Burst).Int64()
	if err != nil {
		return 0, err
	}
	wait := time.Duration(us) * time.Microsecond
	if wait > 0 && v != nil {
		s.Lock()
		if until := time.Now().Add(wait); until.After(v.blocked) {
			v.blocked = until
		}
		s.Unlock()
	}
	return wait, nil
}
