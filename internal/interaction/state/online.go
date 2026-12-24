// Package state is the non-evicting Redis adapter for partitioned likes.
package state

import (
	"context"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/interaction"
	"github.com/google/uuid"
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
	return []string{k + "stream", k + "tail", u + "pending", u + "recent", s.revisionKey(actor, part)}
}

func (s State) revisionKey(actor int64, part int) string {
	tag := "v"
	if s.Kind == interaction.CommentLikes {
		tag = "c"
	}
	return fmt.Sprintf("r%s{%d}%d", tag, part, interaction.Epoch) + string(binary.BigEndian.AppendUint64(nil, uint64(actor)))
}

// Use the same Redis clock when capturing and checking an observation.
// A delayed write must not see an expired revision as the original absence.
const redisClock = `
local t=redis.call('TIME')
local now=tonumber(t[1])*1000+math.floor(tonumber(t[2])/1000)
`
const states = redisClock + `
local out={redis.call('GET',KEYS[5]) or '0-0',tostring(now+5000)}
if #ARGV==0 then return out end
local overlay=redis.call('HMGET',KEYS[3],unpack(ARGV))
local recent=redis.call('ZMSCORE',KEYS[4],unpack(ARGV))
for i=1,#ARGV do
 out[i+2]=overlay[i] and string.sub(overlay[i],1,1) or (recent[i] and '1' or '?')
end
return out`

func (s State) States(ctx context.Context, actor int64, ids []int64) (map[int64]bool, interaction.Observation, error) {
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
		return nil, interaction.Observation{}, err
	}
	out := map[int64]bool{}
	var revisions []string
	var deadline int64
	for p, cmd := range cmds {
		if cmd == nil {
			continue
		}
		r, err := cmd.StringSlice()
		if err != nil || len(r) != len(groups[p])+2 {
			return nil, interaction.Observation{}, interaction.ErrGap
		}
		revisions = append(revisions, r[0])
		until, err := strconv.ParseInt(r[1], 10, 64)
		if err != nil {
			return nil, interaction.Observation{}, err
		}
		if deadline == 0 || until < deadline {
			deadline = until
		}
		for i, v := range r[2:] {
			if v != "?" {
				out[groups[p][i]] = v == "1"
			}
		}
	}
	return out, interaction.Observation{Version: strings.Join(revisions, ","), DeadlineMS: deadline}, nil
}

// State uses a single Redis instance. Compare every partition in the same
// script as TIME so that even a stalled client cannot validate a stale read.
var current = redis.NewScript(redisClock + `
if now>=tonumber(ARGV[1]) then return 0 end
local versions=redis.call('MGET',unpack(KEYS))
for i=1,#KEYS do versions[i]=versions[i] or '0-0' end
if table.concat(versions,',')==ARGV[2] then return 1 end
return 0`)

func (s State) Current(ctx context.Context, actor int64, ids []int64, obs interaction.Observation) (bool, error) {
	var used [interaction.Partitions]bool
	for _, id := range ids {
		used[s.Kind.Route(actor, id)] = true
	}
	var keys []string
	for p, v := range used {
		if v {
			keys = append(keys, s.revisionKey(actor, p))
		}
	}
	if len(keys) == 0 {
		return false, nil
	}
	return current.Run(ctx, s.Client, keys, obs.DeadlineMS, obs.Version).Bool()
}

// Compare the per-user revision after a possible SQL read. Stream IDs never
// pass through floating point. All state-changing keys share one Redis slot.
var mutate = redis.NewScript(redisClock + `
if now>=tonumber(ARGV[11]) then return -1 end
local expected={'stream','string','hash','zset','string','hash','string','hash','hash'}
for i,k in ipairs(KEYS) do
 local kind=redis.call('TYPE',k).ok
 if kind~='none' and kind~=expected[i] then return -3 end
end
if (redis.call('GET',KEYS[5]) or '0-0')~=ARGV[1] then return -1 end
local old=redis.call('HGET',KEYS[6],ARGV[8])
if old then
 if old~=ARGV[9] then return -2 end
 return 0
end
-- Read pre-M10 records until their original deadline, without extending it.
local legacy=redis.call('GET',KEYS[7])
if legacy then
 if legacy~=ARGV[3]..':'..ARGV[4] then return -2 end
 return 0
end
local function remember()
 redis.call('HSETEX',KEYS[6],'EX',600,'FIELDS',1,ARGV[8],ARGV[9])
end
if ARGV[4]==ARGV[5] then
 remember()
 return 0
end
local prev=redis.call('GET',KEYS[2])
if not prev or redis.call('XLEN',KEYS[1])>=100000 or
 (redis.call('HLEN',KEYS[3])>=2048 and redis.call('HEXISTS',KEYS[3],ARGV[3])==0) then return -3 end
` + admit + `
local id=redis.call('XADD',KEYS[1],'*','prev',prev,'actor',ARGV[2],ARGV[7],ARGV[3],'on',ARGV[4],'at',ARGV[6])
redis.call('SET',KEYS[2],id)
redis.call('HSET',KEYS[3],ARGV[3],ARGV[4]..':'..id..':'..ARGV[6])
if ARGV[4]=='1' then
 redis.call('ZADD',KEYS[4],ARGV[6],ARGV[3])
 redis.call('ZREMRANGEBYRANK',KEYS[4],0,-tonumber(ARGV[10])-1)
 redis.call('EXPIRE',KEYS[4],604800)
else redis.call('ZREM',KEYS[4],ARGV[3]) end
redis.call('SET',KEYS[5],id,'EX',60)
remember()
return 1`)

// Comments spread one user's recent likes across up to 16 partitions.
func (s State) recentLimit() int {
	if s.Kind == interaction.CommentLikes {
		return 8
	}
	return 32
}

func flag(on bool) string {
	if on {
		return "1"
	}
	return "0"
}
func (s State) Mutate(ctx context.Context, actor, id int64, on, known bool, gen interaction.Observation, op uuid.UUID) (bool, error) {
	part := s.Kind.Route(actor, id)
	k := s.keys(actor, part)
	bucket, field, intent := s.operation(part, actor, id, on, op)
	legacy := s.prefix(part) + strconv.FormatInt(actor, 10) + ":revision:" + op.String()
	k = append(k, bucket, legacy, s.prefix(part)+"policy", s.prefix(part)+"gcra")
	n, e := mutate.Run(ctx, s.Client, k, gen.Version, actor, id, flag(on), flag(known), time.Now().UnixMicro(), s.Kind.String(), field, intent, s.recentLimit(), gen.DeadlineMS).Int()
	if s.writes != nil {
		result := "rejected"
		if e != nil {
			result = "error"
		} else {
			switch n {
			case -4:
				result = "pressure"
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
