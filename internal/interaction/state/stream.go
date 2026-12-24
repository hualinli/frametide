package state

import (
	"context"
	"strconv"
	"time"

	"frametide/internal/interaction"
	"github.com/redis/go-redis/v9"
)

var initTail = redis.NewScript(`
local last=redis.call('XREVRANGE',KEYS[1],'+','-','COUNT',1)
local tail=redis.call('GET',KEYS[2])
if not tail and #last==0 and ARGV[1]=='0-0' then
 redis.call('SET',KEYS[2],'0-0')
 return 1
end
if #last==0 and tail=='0-0' and ARGV[1]=='0-0' then return 1 end
if #last>0 and last[1][1]==tail then return 1 end
return 0`)

func (s State) Init(ctx context.Context, p interaction.Progress) error {
	n, e := install.Run(ctx, s.Client, []string{s.prefix(p.PartitionID) + "policy"}, fence(p.Fence)).Int()
	if e != nil {
		return e
	}
	if n == 0 {
		return interaction.ErrFenced
	}
	return s.checkTail(ctx, p)
}
func (s State) checkTail(ctx context.Context, p interaction.Progress) error {
	k := s.prefix(p.PartitionID)
	ok, e := initTail.Run(ctx, s.Client, []string{k + "stream", k + "tail"}, p.Committed).Int()
	if e != nil {
		return e
	}
	if ok != 1 || p.Epoch != interaction.Epoch {
		return interaction.ErrGap
	}
	return nil
}
func (s State) parse(msg redis.XMessage) (interaction.Event, error) {
	field := func(key string) string { v, _ := msg.Values[key].(string); return v }
	actor, e1 := strconv.ParseInt(field("actor"), 10, 64)
	target, e2 := strconv.ParseInt(field(s.Kind.String()), 10, 64)
	at, e3 := strconv.ParseInt(field("at"), 10, 64)
	on := field("on")
	if e1 != nil || e2 != nil || e3 != nil || at <= 0 || (on != "1" && on != "0") {
		return interaction.Event{}, interaction.ErrGap
	}
	return interaction.Event{ID: msg.ID, Prev: field("prev"), Actor: actor, Target: target, At: time.UnixMicro(at).UTC(), On: on == "1"}, nil
}
func (s State) Read(ctx context.Context, p interaction.Progress) ([]interaction.Event, error) {
	k := s.prefix(p.PartitionID)
	msgs, e := s.Client.XRangeN(ctx, k+"stream", p.Committed, "+", interaction.Batch+1).Result()
	if e != nil {
		return nil, e
	}
	if p.Committed != "0-0" {
		if len(msgs) == 0 || msgs[0].ID != p.Committed {
			return nil, interaction.ErrGap
		}
		msgs = msgs[1:]
	}
	if len(msgs) == 0 {
		return nil, s.checkTail(ctx, p)
	}
	out := make([]interaction.Event, min(len(msgs), interaction.Batch))
	for i := range out {
		out[i], e = s.parse(msgs[i])
		if e != nil {
			return nil, e
		}
	}
	return out, s.Kind.Validate(p, out)
}

const clear = `
if redis.call('HGET',KEYS[1],ARGV[1])==ARGV[2] then redis.call('HDEL',KEYS[1],ARGV[1]) end
return 1`

// Only trim a prefix whose overlays were cleaned successfully. Keep the anchor.
func (s State) Cleanup(ctx context.Context, p interaction.Progress) error {
	if p.Committed == "0-0" {
		return nil
	}
	stream := s.prefix(p.PartitionID) + "stream"
	for {
		rows, e := s.Client.XRangeN(ctx, stream, "-", p.Committed, interaction.Batch+1).Result()
		if e != nil {
			return e
		}
		if len(rows) == 0 {
			return interaction.ErrGap
		}
		_, e = s.Client.Pipelined(ctx, func(pipe redis.Pipeliner) error {
			for _, msg := range rows {
				r, err := s.parse(msg)
				if err != nil {
					return err
				}
				marker := flag(r.On) + ":" + r.ID + ":" + strconv.FormatInt(r.At.UnixMicro(), 10)
				pipe.Eval(ctx, clear, []string{s.keys(r.Actor, p.PartitionID)[2]}, r.Target, marker)
			}
			return nil
		})
		if e != nil {
			return e
		}
		high := rows[len(rows)-1].ID
		if err := s.Client.XTrimMinID(ctx, stream, high).Err(); err != nil {
			return err
		}
		if high == p.Committed {
			return nil
		}
		if len(rows) < 2 {
			return interaction.ErrGap
		}
	}
}
