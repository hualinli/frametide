// Package inbox uses a single expiring sorted set per active reader.
package inbox

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"frametide/internal/feed"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type Boxes struct {
	Client *redis.Client
	Config feed.Config
}

func key(id int64) string           { return "ft:feed:{" + strconv.FormatInt(id, 10) + "}:inbox" }
func member(p feed.Position) string { return fmt.Sprintf("%020d:%020d", p.At.UnixMicro(), p.ID) }
func decode(s string) (feed.Position, error) {
	if len(s) == 41 && s[20] == ':' {
		us, e := strconv.ParseInt(s[:20], 10, 64)
		id, f := strconv.ParseInt(s[21:], 10, 64)
		if e == nil && f == nil && us > 0 && id > 0 {
			return feed.Position{At: time.UnixMicro(us).UTC(), ID: id}, nil
		}
	}
	return feed.Position{}, errors.New("invalid feed cursor")
}

const trim = `
local extra=redis.call('ZCARD',KEYS[1])-tonumber(ARGV[1])-1
if extra>0 then redis.call('ZREMRANGEBYRANK',KEYS[1],1,extra) end
`

var push = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])==0 then return 0 end
redis.call('ZADD',KEYS[1],'NX',0,ARGV[2])
` + trim + `
return 1`)

// Writers never create an inbox or extend its lifetime. A batch can be replayed.
func (b Boxes) Push(ctx context.Context, fans []feed.Fan, p feed.Position) error {
	value := member(p)
	for attempt := 0; attempt < 2; attempt++ {
		_, err := b.Client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
			for _, fan := range fans {
				push.EvalSha(ctx, pipe, []string{key(fan.ID)}, b.Config.Capacity, value)
			}
			return nil
		})
		if err == nil || !redis.HasErrorPrefix(err, "NOSCRIPT") || attempt == 1 {
			return err
		}
		if err = push.Load(ctx, b.Client).Err(); err != nil {
			return err
		}
	}
	return nil
}

var begin = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])==1 then return 0 end
redis.call('ZADD',KEYS[1],0,ARGV[1])
redis.call('EXPIRE',KEYS[1],ARGV[2])
return 1`)

func (b Boxes) Begin(ctx context.Context, user int64) (string, error) {
	token := "!" + uuid.NewString()
	n, err := begin.Run(ctx, b.Client, []string{key(user)}, token, int(b.Config.BuildTTL/time.Second)).Int()
	if n == 0 || err != nil {
		return "", err
	}
	return token, nil
}

var finish = redis.NewScript(`
if not redis.call('ZSCORE',KEYS[1],ARGV[2]) then return 0 end
for i=4,#ARGV do redis.call('ZADD',KEYS[1],'NX',0,ARGV[i]) end
` + trim + `
redis.call('ZREM',KEYS[1],ARGV[2])
redis.call('ZADD',KEYS[1],0,'!')
redis.call('EXPIRE',KEYS[1],ARGV[3])
return 1`)

func (b Boxes) Finish(ctx context.Context, user int64, token string, rows []feed.Position) error {
	if len(token) != 37 || token[0] != '!' {
		return errors.New("invalid build token")
	}
	args := []any{b.Config.Capacity, token, int(b.Config.TTL / time.Second)}
	for _, p := range rows {
		args = append(args, member(p))
	}
	// A replaced token means a newer build owns the key. Discard this snapshot.
	return finish.Run(ctx, b.Client, []string{key(user)}, args...).Err()
}

var read = redis.NewScript(`
if not redis.call('ZSCORE',KEYS[1],'!') then return nil end
return redis.call('ZREVRANGEBYLEX',KEYS[1],ARGV[1],'(!','LIMIT',0,ARGV[2])
`)

func (b Boxes) Read(ctx context.Context, user int64, cursor feed.Position, n int) ([]feed.Position, bool, error) {
	upper := "+"
	if cursor.ID > 0 {
		upper = "(" + member(cursor)
	}
	data, err := read.Run(ctx, b.Client, []string{key(user)}, upper, n).StringSlice()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	rows := make([]feed.Position, len(data))
	for i, s := range data {
		rows[i], err = decode(s)
		if err != nil {
			return nil, false, err
		}
	}
	return rows, true, nil
}
func (b Boxes) Invalidate(ctx context.Context, user int64) error {
	return b.Client.Unlink(ctx, key(user)).Err()
}
