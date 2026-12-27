package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"
	"gorm.io/gorm"
	"io"
	"os"
	"sync/atomic"
	"time"

	"frametide/internal/bootstrap"
	"frametide/internal/comment"
	comments "frametide/internal/comment/postgres"
	"frametide/internal/counter"
	"frametide/internal/feed"
	"frametide/internal/feed/inbox"
	it "frametide/internal/interaction"
	pg "frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"frametide/internal/outbox"
	outpg "frametide/internal/outbox/postgres"
	"frametide/internal/platform/snowflake"
	"frametide/internal/video"
	"frametide/internal/watch"
)

type injection struct {
	projection
	cut          int32
	arm          *atomic.Int32
	reads, calls atomic.Int32
}

func (p *injection) Apply(c context.Context, pos it.Progress, ev []it.Event) ([]counter.Snapshot, error) {
	if p.calls.Add(1) == 1 {
		p.arm.Store(p.cut)
	}
	return p.projection.Apply(c, pos, ev)
}
func (p *injection) Position(c context.Context, id int) (it.Progress, error) {
	if p.reads.Add(1) <= 3 {
		return it.Progress{}, io.ErrUnexpectedEOF
	}
	return p.projection.Position(c, id)
}
func waitFor(fn func() bool) {
	deadline := time.Now().Add(30 * time.Second)
	for !fn() {
		assert(time.Now().Before(deadline), "condition timed out")
		time.Sleep(50 * time.Millisecond)
	}
}
func verifyProduction(g *gorm.DB, r *redis.Client, arm *atomic.Int32) {
	must(os.Setenv("FT_KAFKA_BROKERS", broker))
	must(os.Setenv("FT_POSTGRES_DSN", pgURL()))
	must(os.Setenv("FT_REDIS_CACHE_URL", "redis://default:"+os.Getenv("FT_DEV_PASSWORD")+"@127.0.0.1:"+os.Getenv("LAB_RD")+"/1"))
	f := file("production")
	defer f.Close()
	fmt.Fprintln(f, "check,result,detail")
	for _, kind := range []it.Kind{it.VideoLikes, it.CommentLikes} {
		var store projection = pg.New(g)
		prefix := "ft:like:"
		if kind == it.CommentLikes {
			store = pg.NewComments(g)
			prefix = "ft:comment-like:"
		}
		q := state.State{Kind: kind, Client: r}
		engine := it.Engine{DB: store, Online: q}
		for _, cut := range []int32{1, 2} {
			must(r.FlushDB(ctx).Err())
			sql("truncate video_likes,comment_likes,video_like_counts,user_counts;update comments set likes=0;update like_progress set committed='0-0'")
			_, e := store.Claim(ctx)
			must(e)
			p, e := store.Position(ctx, 2)
			must(e)
			must(q.Init(ctx, p))
			for id := int64(2); id <= 498; id += 16 {
				_, e = engine.Set(ctx, 2, id, true, uuid.New())
				must(e)
			}
			inject := &injection{projection: store, cut: cut, arm: arm}
			work, stop := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- (it.Worker{DB: inject, Queue: q}).Run(work) }()
			key := prefix + "{2}:e1:"
			drained := func() bool {
				n, e := r.HLen(ctx, key+"2:pending").Result()
				must(e)
				length, e := r.XLen(ctx, key+"stream").Result()
				must(e)
				return n == 0 && length == 1
			}
			waitFor(drained)
			assert(arm.Load() == 0 && inject.reads.Load() == 4 && inject.calls.Load() == 3-cut, "incorrect confirmation")
			res, e := engine.Set(ctx, 2, 2, false, uuid.New())
			must(e)
			assert(res.Changed, "not live")
			waitFor(drained)
			stop()
			must(<-done)
			p, e = store.Position(ctx, 2)
			must(e)
			ev, e := q.Read(ctx, p)
			must(e)
			assert(len(ev) == 0, "uncommitted events")
			if kind == it.VideoLikes {
				assert(count("select count(*) from video_likes") == 31 && count("select sum(n) from video_like_counts") == 31 && count("select received_likes from user_counts where user_id=1") == 31, "video drift")
			} else {
				assert(count("select count(*) from comment_likes") == 31 && count("select sum(likes) from comments") == 31, "comment drift")
			}
			fmt.Fprintf(f, "%s_cut_%d,PASS,initial_apply=%d reads=4 followup_cancel=1 likes=31 pending=0 anchor=1\n", kind, cut, inject.calls.Load()-1)
		}
	}
	// Use the production comment service to create a real cleanup job.
	ids, e := snowflake.New(9)
	must(e)
	svc := comment.Service{DB: comments.New(g), IDs: ids}
	id, e := svc.Create(ctx, 2, 2, 0, uuid.New(), "cleanup")
	must(e)
	sql("insert into comment_likes values($1,2,now())", id)
	sql("update comments set likes=1 where id=$1", id)
	must(svc.Remove(ctx, 2, 2, id))
	// Make cleanup temporarily unavailable. A different Feed route must advance.
	sql("alter table comment_likes rename to exp_blocked")
	cache := redis.NewClient(&redis.Options{Addr: r.Options().Addr, Password: r.Options().Password, DB: 1})
	defer cache.Close()
	boxes := inbox.Boxes{Client: cache, Config: feed.Defaults()}
	sql("insert into follows values(2,1,now())")
	token, e := boxes.Begin(ctx, 2)
	must(e)
	must(boxes.Finish(ctx, 2, token, nil))
	now := time.Now().UTC().Truncate(time.Microsecond)
	body, e := json.Marshal(video.Publication{VideoID: 2, AuthorID: 1, Micros: now.UnixMicro()})
	must(e)
	good := outbox.Event{ID: 100, AggregateID: 2, SchemaVersion: 1, CreatedAt: now, EventType: video.FirstPublished, Payload: body}
	bad := good
	bad.ID = 99
	bad.SchemaVersion = 77
	must(outpg.Append(ctx, g, bad))
	must(outpg.Append(ctx, g, good))
	run, stop := context.WithCancel(ctx)
	done := make(chan error, 3)
	for _, fn := range []func(context.Context) error{bootstrap.RunRelay, bootstrap.RunFeedWorker, bootstrap.RunCommentCleaner} {
		go func() { done <- fn(run) }()
	}
	waitFor(func() bool {
		return count("select count(*) from outbox_events") == 0 && count("select count(*) from outbox_dead_letters where id=99") == 1
	})
	waitFor(func() bool {
		rows, _, e := boxes.Read(ctx, 2, feed.Position{}, 10)
		must(e)
		return len(rows) == 1 && rows[0].ID == 2
	})
	fmt.Fprintln(f, "publication,PASS,healthy Feed inbox populated while cleanup blocked")
	time.Sleep(time.Second)
	assert(count("select count(*) from kafka_dead_letters") == 0, "dependency misclassified")
	sql("alter table exp_blocked rename to comment_likes")
	waitFor(func() bool { return count("select count(*) from comment_likes where comment_id=$1", id) == 0 })
	fmt.Fprintln(f, "cleanup,PASS,comment delete delivered after dependency restored")
	manual := newKafka(kgo.RecordPartitioner(kgo.ManualPartitioner()))
	defer manual.Close()
	raw := []byte{255, 0, 1}
	record := &kgo.Record{Topic: "frametide.video.public", Partition: 0, Value: raw, Key: []byte("test")}
	good.ID = 101
	good.AggregateID = 18
	good.Payload, e = json.Marshal(video.Publication{VideoID: 18, AuthorID: 1, Micros: now.UnixMicro()})
	must(e)
	data, e := json.Marshal(good)
	must(e)
	// Offset 0 must not advance past the poison while the archive is unavailable.
	sql("ALTER TABLE kafka_dead_letters RENAME TO exp_archive_offline")
	other := good
	other.ID = 102
	other.AggregateID = 34
	other.Payload, e = json.Marshal(video.Publication{VideoID: 34, AuthorID: 1, Micros: now.UnixMicro()})
	must(e)
	parallel, e := json.Marshal(other)
	must(e)
	must(manual.ProduceSync(ctx, record, &kgo.Record{Topic: record.Topic, Partition: 0, Value: data}, &kgo.Record{Topic: record.Topic, Partition: 1, Value: parallel}).FirstErr())
	waitFor(func() bool {
		rows, _, err := boxes.Read(ctx, 2, feed.Position{}, 10)
		must(err)
		for _, v := range rows {
			assert(v.ID != 18, "poison offset skipped")
		}
		return len(rows) == 2 && rows[0].ID == 34
	})
	time.Sleep(400 * time.Millisecond)
	assert(count("select count(*) from exp_archive_offline") == 0, "failed archive wrote data")
	sql("ALTER TABLE exp_archive_offline RENAME TO kafka_dead_letters")
	fmt.Fprintln(f, "archive_outage,PASS,other Feed partition advanced while failed suffix stayed pinned")
	waitFor(func() bool {
		rows, _, e := boxes.Read(ctx, 2, feed.Position{}, 10)
		must(e)
		return len(rows) == 3 && count("select count(*) from kafka_dead_letters where payload=$1", raw) == 1
	})
	fmt.Fprintln(f, "bad_record,PASS,invalid bytes archived and later same-partition publication delivered")
	var key string
	must(db.QueryRow(ctx, "select id::text from kafka_dead_letters where payload=$1", raw).Scan(&key))
	must(bootstrap.RunAdmin(ctx, "kafka", "replay", key, io.Discard))
	waitFor(func() bool { return count("select count(*) from kafka_dead_letters where payload=$1", raw) == 2 })
	assert(count("select count(*) from kafka_dead_letters where status='republished'") == 1, "replay status")
	fmt.Fprintln(f, "manual_kafka,PASS,unchanged poison replay archived once at new offset")
	must(bootstrap.RunAdmin(ctx, "outbox", "replay", "99", io.Discard))
	waitFor(func() bool {
		return count("select count(*) from outbox_dead_letters where id=99 and status='pending' and replay_count=1") == 1
	})
	must(bootstrap.RunAdmin(ctx, "outbox", "ignore", "99", io.Discard))
	fmt.Fprintln(f, "manual_outbox,PASS,original ID archived again then manually ignored")
	var batch []*kgo.Record
	for _, target := range []int64{2, 99999, 18} {
		ev := watch.Event{Sample: watch.Sample{SessionID: uuid.New(), VideoID: target, Source: "detail", Started: now.UnixMilli(), Observed: now.UnixMilli(), Seq: 1}, Duration: 4000, Received: now.UnixMilli()}
		data, err := json.Marshal(ev)
		must(err)
		batch = append(batch, &kgo.Record{Topic: watch.Topic, Partition: 0, Key: []byte(ev.SessionID.String()), Value: data})
	}
	must(manual.ProduceSync(ctx, batch...).FirstErr())
	go func() { done <- bootstrap.RunWatchWorker(run) }()
	waitFor(func() bool {
		return count("SELECT count(*) FROM watch_sessions") == 2 && count("SELECT count(*) FROM kafka_dead_letters WHERE last_error='missing_watch_reference'") == 1
	})
	fmt.Fprintln(f, "watch_split,PASS,two valid snapshots persisted and one missing video isolated")
	stop()
	for range 4 {
		must(<-done)
	}
}
