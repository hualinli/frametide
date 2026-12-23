// Package state is the non-evicting Redis adapter for partitioned likes.
package state

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/interaction"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

type State struct {
	Client *redis.Client
	writes *prometheus.CounterVec
	Kind   interaction.Kind
}

func (s State) prefix(p int) string {
	if s.Kind == interaction.CommentLikes {
		return fmt.Sprintf("ft:comment-like:{%d}:e%d:", p, interaction.Epoch)
	}
	return fmt.Sprintf("ft:like:{%d}:e%d:", p, interaction.Epoch)
}
func (s State) keys(actor int64, part int) []string {
	k := s.prefix(part)
	u := k + strconv.FormatInt(actor, 10) + ":"
	return []string{k + "stream", k + "tail", u + "pending", u + "recent", u + "revision"}
}

const states = `
local out={redis.call('GET',KEYS[5]) or '0-0'}
if #ARGV==0 then return out end
local overlay=redis.call('HMGET',KEYS[3],unpack(ARGV))
local recent=redis.call('ZMSCORE',KEYS[4],unpack(ARGV))
for i=1,#ARGV do
 out[i+1]=overlay[i] and string.sub(overlay[i],1,1) or (recent[i] and '1' or '?')
end
return out`

func (s State) States(ctx context.Context, actor int64, ids []int64) (map[int64]bool, string, error) {
	var groups [interaction.Partitions][]int64
	for _, id := range ids {
		p := s.Kind.Route(actor, id)
		groups[p] = append(groups[p], id)
	}
	// EVAL avoids NOSCRIPT retries inside a pipeline, including after Redis restart.
	var cmds [interaction.Partitions]*redis.Cmd
	_, err := s.Client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for p, g := range groups {
			if len(g) == 0 && !(s.Kind == interaction.VideoLikes && p == interaction.Partition(actor)) {
				continue
			}
			args := make([]any, len(g))
			for i, v := range g {
				args[i] = v
			}
			cmds[p] = pipe.Eval(ctx, states, s.keys(actor, p), args...)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	out := map[int64]bool{}
	var revisions []string
	for p, cmd := range cmds {
		if cmd == nil {
			continue
		}
		r, err := cmd.StringSlice()
		if err != nil || len(r) != len(groups[p])+1 {
			return nil, "", interaction.ErrGap
		}
		revisions = append(revisions, r[0])
		for i, v := range r[1:] {
			if v != "?" {
				out[groups[p][i]] = v == "1"
			}
		}
	}
	return out, strings.Join(revisions, ","), nil
}

func (s State) Revision(ctx context.Context, actor int64, ids []int64) (string, error) {
	var used [interaction.Partitions]bool
	for _, id := range ids {
		used[s.Kind.Route(actor, id)] = true
	}
	var keys []string
	for p, v := range used {
		if v {
			keys = append(keys, s.keys(actor, p)[4])
		}
	}
	vals, err := s.Client.MGet(ctx, keys...).Result()
	if err != nil {
		return "", err
	}
	revisions := make([]string, len(vals))
	for i, v := range vals {
		revisions[i] = "0-0"
		if v != nil {
			revisions[i] = v.(string)
		}
	}
	return strings.Join(revisions, ","), nil
}

// Compare the per-user revision after a possible SQL read. Stream IDs never
// pass through floating point. All state-changing keys share one Redis slot.
var mutate = redis.NewScript(`
local expected={'stream','string','hash','zset','string','string'}
for i,k in ipairs(KEYS) do
 local kind=redis.call('TYPE',k).ok
 if kind~='none' and kind~=expected[i] then return -3 end
end
if (redis.call('GET',KEYS[5]) or '0-0')~=ARGV[1] then return -1 end
local fingerprint=ARGV[3]..':'..ARGV[4]
local old=redis.call('GET',KEYS[6])
if old then
 if old~=fingerprint then return -2 end
 return 0
end
if ARGV[4]==ARGV[5] then
 redis.call('SET',KEYS[6],fingerprint,'EX',600)
 return 0
end
local prev=redis.call('GET',KEYS[2])
if not prev or redis.call('XLEN',KEYS[1])>=100000 or
 (redis.call('HLEN',KEYS[3])>=2048 and redis.call('HEXISTS',KEYS[3],ARGV[3])==0) then return -3 end
local id=redis.call('XADD',KEYS[1],'*','prev',prev,'actor',ARGV[2],ARGV[7],ARGV[3],'on',ARGV[4],'at',ARGV[6])
redis.call('SET',KEYS[2],id)
redis.call('HSET',KEYS[3],ARGV[3],ARGV[4]..':'..id..':'..ARGV[6])
if ARGV[4]=='1' then
 redis.call('ZADD',KEYS[4],ARGV[6],ARGV[3])
 redis.call('ZREMRANGEBYRANK',KEYS[4],0,-1001)
 redis.call('EXPIRE',KEYS[4],604800)
else redis.call('ZREM',KEYS[4],ARGV[3]) end
redis.call('SET',KEYS[5],id,'EX',86400)
redis.call('SET',KEYS[6],fingerprint,'EX',600)
return 1`)

func flag(on bool) string {
	if on {
		return "1"
	}
	return "0"
}
func (s State) Mutate(ctx context.Context, actor, id int64, on, known bool, gen, op string) (bool, error) {
	part := s.Kind.Route(actor, id)
	k := s.keys(actor, part)
	k = append(k, k[4]+":"+op)
	n, e := mutate.Run(ctx, s.Client, k, gen, actor, id, flag(on), flag(known), time.Now().UnixMicro(), s.Kind.String()).Int()
	if s.writes != nil {
		result := "rejected"
		if e != nil {
			result = "error"
		} else {
			switch n {
			case -1:
				result = "retry"
			case -2:
				result = "conflict"
			case 0:
				result = "unchanged"
			case 1:
				result = "changed"
			}
		}
		s.writes.WithLabelValues(strconv.Itoa(part), result).Inc()
	}
	if e != nil {
		return false, apperr.LikeBusy
	}
	switch n {
	case -1:
		return false, interaction.ErrRetry
	case -2:
		return false, apperr.InvalidOperation
	case 0:
		return false, nil
	case 1:
		return true, nil
	}
	return false, apperr.LikeBusy
}
func (s State) Pending(ctx context.Context, actor int64) (map[int64]interaction.Event, error) {
	data, e := s.Client.HGetAll(ctx, s.keys(actor, interaction.Partition(actor))[2]).Result()
	if e != nil {
		return nil, e
	}
	out := map[int64]interaction.Event{}
	for raw, val := range data {
		id, err := strconv.ParseInt(raw, 10, 64)
		p := strings.Split(val, ":")
		if err != nil || len(p) != 3 {
			return nil, interaction.ErrGap
		}
		at, err := strconv.ParseInt(p[2], 10, 64)
		if err != nil {
			return nil, err
		}
		out[id] = interaction.Event{Actor: actor, Target: id, On: p[0] == "1", ID: p[1], At: time.UnixMicro(at).UTC()}
	}
	return out, nil
}
