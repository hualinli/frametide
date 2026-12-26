package main

import (
	"context"
	"fmt"
	it "frametide/internal/interaction"
	"frametide/internal/interaction/state"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"sync/atomic"
	"time"
)

type runner struct {
	db               projection
	queue            state.State
	arm              *atomic.Int32
	applies, lookups int
}

// Keep the exact batch pinned until its durable outcome is known.
func (w *runner) apply(p it.Progress, batch []it.Event, cut int32, reads int) (it.Progress, string) {
	after := batch[len(batch)-1].ID
	phase := "applying"
	for steps := 0; steps < 16; steps++ {
		switch phase {
		case "applying":
			w.applies++
			w.arm.Store(cut)
			_, err := w.db.Apply(ctx, p, batch)
			if cut != 0 {
				assert(err != nil && w.arm.Load() == 0, "commit fault missing")
				cut = 0
			}
			if err != nil {
				phase = "reconciling"
				continue
			}
			phase = "cleaning"
		case "reconciling":
			w.lookups++
			work, cancel := context.WithCancel(ctx)
			if reads > 0 {
				reads--
				cancel()
			}
			now, e := w.db.Position(work, p.PartitionID)
			cancel()
			if e != nil {
				time.Sleep(time.Millisecond)
				continue
			}
			switch decide(p, after, now) {
			case "retry":
				phase = "applying"
			case "clean":
				phase = "cleaning"
			case "fenced":
				return p, "fenced"
			default:
				return p, "paused"
			}
		case "cleaning":
			p.Committed = after
			if err := w.queue.Cleanup(ctx, p); err != nil {
				continue
			}
			return p, "ready"
		}
	}
	return p, "paused"
}

func continuous(k it.Kind, store projection, q state.State, engine it.Engine, claim func() it.Progress, arm *atomic.Int32, r *redis.Client, prefix string) {
	f := file("continuous_" + k.String())
	defer f.Close()
	fmt.Fprintln(f, "round,kind,fault_pct,events,apply_calls,position_reads,cut_before,cut_after,elapsed_ms,submit_and_cleanup_ms,events_sec")
	for round := 1; round <= 3; round++ {
		for i := range 3 {
			fault := []int{0, 10, 50}[(i+round)%3]
			must(r.FlushDB(ctx).Err())
			sql("truncate video_likes,comment_likes,video_like_counts,user_counts;update comments set likes=0;update like_progress set committed='0-0'")
			p := claim()
			w := runner{db: store, queue: q, arm: arm}
			var before, after int
			var tx float64
			t := time.Now()
			for j := 0; j < 100; j++ {
				must(q.PublishPolicy(ctx, []it.Feedback{{Progress: p, Seq: int64(j + 1), Rate: -1}}))
				for id := int64(2); id <= 498; id += 16 {
					result, e := engine.Set(ctx, 2, id, j%2 == 0, uuid.New())
					must(e)
					assert(result.Changed, "lost toggle")
				}
				batch, e := q.Read(ctx, p)
				must(e)
				assert(len(batch) == 32, "missing event")
				var cut int32
				var fail int
				if j*37%100 < fault {
					if (before+after)%2 == 0 {
						cut = 1
						before++
					} else {
						cut = 2
						after++
					}
					fail = 1
				}
				started := time.Now()
				var phase string
				p, phase = w.apply(p, batch, cut, fail)
				tx += ms(started)
				assert(phase == "ready", "not recovered")
			}
			elapsed := ms(t)
			assert(w.applies == 100+before && w.lookups == 2*fault, "redundant apply or missing reconciliation")
			cursor, e := store.Position(ctx, 2)
			must(e)
			assert(cursor.Committed == p.Committed, "cursor drift")
			n, e := r.HLen(ctx, prefix+"{2}:e1:2:pending").Result()
			must(e)
			assert(n == 0, "overlay leak")
			n, e = r.XLen(ctx, prefix+"{2}:e1:stream").Result()
			must(e)
			assert(n == 1, "anchor")
			assert(count("select (select count(*) from video_likes)+(select count(*) from comment_likes)+(select coalesce(sum(n),0) from video_like_counts)+(select sum(likes) from comments)+(select coalesce(sum(received_likes),0) from user_counts)") == 0, "state drift")
			fmt.Fprintf(f, "%d,%s,%d,3200,%d,%d,%d,%d,%.2f,%.2f,%.0f\n", round, k.String(), fault, w.applies, w.lookups, before, after, elapsed, tx, 3200000/elapsed)
		}
	}
}
