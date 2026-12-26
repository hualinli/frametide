package state

import (
	"context"
	"fmt"
	"github.com/redis/go-redis/v9"
	"time"

	"frametide/internal/interaction"
	"frametide/internal/interaction/pressure"
)

// Compare padded decimal strings so Lua never rounds a PostgreSQL bigint.
// The ownership marker survives heartbeat expiry. Initializing the same fence
// on idle polls must not refresh the heartbeat or reset a throttle.
var install = redis.NewScript(redisClock + `
local old=redis.call('HGET',KEYS[1],'fence')
if old and old>ARGV[1] then return 0 end
if not old or old<ARGV[1] then
 redis.call('HSET',KEYS[1],'fence',ARGV[1],'seq','0','rate','-1','at',now)
end
return 1`)

func fence(f int64) string { return fmt.Sprintf("%020d", f) }

const publishPolicy = redisClock + `
local old=redis.call('HMGET',KEYS[1],'fence','seq')
if old[1]~=ARGV[1] then return 0 end
if tonumber(old[2])>=tonumber(ARGV[2]) then return -1 end
redis.call('HSET',KEYS[1],'seq',ARGV[2],'rate',ARGV[3],'at',now,'phase',ARGV[4])
return 1`

func (s State) PublishPolicy(ctx context.Context, rows []interaction.Feedback) error {
	cmds, err := s.Client.Pipelined(ctx, func(p redis.Pipeliner) error {
		for _, r := range rows {
			p.Eval(ctx, publishPolicy, []string{s.prefix(r.PartitionID) + "policy"}, fence(r.Fence), r.Seq, r.Rate, r.Phase)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, cmd := range cmds {
		if cmd.(*redis.Cmd).Val() == int64(0) {
			return interaction.ErrFenced
		}
	}
	return nil
}

// XLEN can still include one committed batch before MINID cleanup. An empty
// exclusive range always means no backlog, even if the anchor is retained.
const measure = redisClock + `
local row=redis.call('XRANGE',KEYS[1],'('..ARGV[1],'+','COUNT',1)
if #row==0 then return {0,0} end
local ts=tonumber(string.match(row[1][1],'^%d+'))
local n=redis.call('XLEN',KEYS[1])
if ARGV[1]~='0-0' then n=n-1 end
return {math.max(n,1),math.max(0,now-ts)}`

func (s State) Measure(ctx context.Context, parts []interaction.Progress) ([]pressure.Sample, error) {
	cmds, err := s.Client.Pipelined(ctx, func(p redis.Pipeliner) error {
		for _, r := range parts {
			p.Eval(ctx, measure, []string{s.prefix(r.PartitionID) + "stream"}, r.Committed)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]pressure.Sample, len(parts))
	for i, cmd := range cmds {
		v, e := cmd.(*redis.Cmd).Int64Slice()
		if e != nil {
			return nil, e
		}
		out[i] = pressure.Sample{Backlog: int(v[0]), Oldest: time.Duration(v[1]) * time.Millisecond}
	}
	return out, nil
}

// Debt is measured in millionths of an event. A new rate does not mint tokens.
const admit = `
local policy=redis.call('HMGET',KEYS[8],'rate','at')
local rate=tonumber(policy[1])
if not rate or now-tonumber(policy[2])>=3000 or rate==0 then return -4 end
if rate>0 then
 local us=now*1000+tonumber(t[2])%1000
 local prev=redis.call('HMGET',KEYS[9],'at','debt','rate')
 local debt=0
 if prev[1] then debt=math.max(0,tonumber(prev[2])-math.max(0,us-tonumber(prev[1]))*tonumber(prev[3])) end
 local pass=debt+1000000<=math.max(1,math.floor(rate/10))*1000000
 if pass then debt=debt+1000000 end
 if pass or tonumber(prev[3])~=rate then
 redis.call('HSET',KEYS[9],'at',string.format('%.0f',us),'debt',debt,'rate',rate)
 redis.call('PEXPIRE',KEYS[9],math.ceil(debt/rate/1000)+1)
 end
 if not pass then return -4 end
end
`
