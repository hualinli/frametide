// Package cache serves absolute, versioned snapshots. It never increments Redis.
package cache

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"frametide/internal/counter"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type Reader interface {
	Snapshots(context.Context, []int64) ([]counter.Snapshot, error)
}
type Cache struct {
	Client *redis.Client
	DB     Reader
}

func key(id int64) string              { return "ft:likes:count:" + strconv.FormatInt(id, 10) }
func encode(v counter.Snapshot) string { return fmt.Sprintf("%020d:%d", v.Version, v.N) }

// A cold loader owns a short marker. A simultaneous publication revokes it.
// Delayed workers cannot repopulate an evicted key or overwrite a newer version.
const publish = `
local old=redis.call('GET',KEYS[1])
if not old then return 0 end
if old:sub(1,1)=='?' then redis.call('DEL',KEYS[1]);return 0 end
if old:sub(1,20)>=ARGV[1]:sub(1,20) then return 0 end
redis.call('SET',KEYS[1],ARGV[1],'EX',30)
return 1`
const fill = `
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
redis.call('SET',KEYS[1],ARGV[2],'EX',30)
return 1`

func (c Cache) Publish(ctx context.Context, rows []counter.Snapshot) error {
	bounded, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	_, err := c.Client.Pipelined(bounded, func(p redis.Pipeliner) error {
		for _, v := range rows {
			p.Eval(bounded, publish, []string{key(v.VideoID)}, encode(v))
		}
		return nil
	})
	return err
}
func (c Cache) Counts(ctx context.Context, ids []int64) (map[int64]int64, error) {
	out := map[int64]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = key(id)
	}
	bounded, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	values, e := c.Client.MGet(bounded, keys...).Result()
	var missing []int64
	for i, id := range ids {
		if e == nil {
			if raw, ok := values[i].(string); ok && len(raw) > 21 && raw[20] == ':' {
				n, err := strconv.ParseInt(raw[21:], 10, 64)
				if err == nil && n >= 0 {
					out[id] = n
					continue
				}
			}
		}
		missing = append(missing, id)
	}
	if len(missing) == 0 {
		return out, nil
	}
	marker := "?" + uuid.NewString()
	if e == nil {
		_, e = c.Client.Pipelined(bounded, func(p redis.Pipeliner) error {
			for _, id := range missing {
				p.SetNX(bounded, key(id), marker, 2*time.Second)
			}
			return nil
		})
	}
	rows, err := c.DB.Snapshots(ctx, missing)
	if err != nil {
		return nil, err
	}
	byID := map[int64]counter.Snapshot{}
	for _, r := range rows {
		byID[r.VideoID] = r
		out[r.VideoID] = r.N
	}
	if e == nil {
		_, _ = c.Client.Pipelined(bounded, func(p redis.Pipeliner) error {
			for _, id := range missing {
				p.Eval(bounded, fill, []string{key(id)}, marker, encode(byID[id]))
			}
			return nil
		})
	}
	return out, nil
}
