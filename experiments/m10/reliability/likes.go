package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"frametide/internal/counter"
	it "frametide/internal/interaction"
	pg "frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Only intercept the experiment's own pgx socket to its throwaway database.
// Arm after Claim, immediately before calling the actual projection.
type faultConn struct {
	net.Conn
	arm *atomic.Int32
}

func (c *faultConn) Write(b []byte) (int, error) {
	if c.arm.Load() == 1 && bytes.Contains(bytes.ToUpper(b), []byte("COMMIT")) && c.arm.CompareAndSwap(1, 0) {
		c.Close()
		return 0, io.ErrClosedPipe
	}
	return c.Conn.Write(b)
}
func (c *faultConn) Read(b []byte) (int, error) {
	n, e := c.Conn.Read(b)
	if c.arm.Load() == 2 && bytes.Contains(b[:n], []byte("COMMIT\x00")) && c.arm.CompareAndSwap(2, 0) {
		c.Close()
		return 0, io.ErrUnexpectedEOF
	}
	return n, e
}

type hook struct{ mode string }

var stopped = errors.New("injected stop")

func (h *hook) DialHook(n redis.DialHook) redis.DialHook { return n }
func (h *hook) ProcessHook(n redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, c redis.Cmder) error {
		if c.Name() == "xtrim" && h.mode == "before_trim" {
			h.mode = ""
			return stopped
		}
		e := n(ctx, c)
		if c.Name() == "xtrim" && h.mode == "after_trim" {
			h.mode = ""
			must(e)
			return stopped
		}
		return e
	}
}
func (h *hook) ProcessPipelineHook(n redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, rows []redis.Cmder) error {
		if h.mode == "half_cleanup" && len(rows) > 1 {
			h.mode = ""
			must(n(ctx, rows[:len(rows)/2]))
			return stopped
		}
		return n(ctx, rows)
	}
}

type projection interface {
	it.Projection
	it.Relations
}
type broken struct {
	projection
	arm           *atomic.Int32
	first, lookup atomic.Bool
}

func (b *broken) Apply(ctx context.Context, p it.Progress, ev []it.Event) ([]counter.Snapshot, error) {
	if !b.first.Swap(true) {
		b.arm.Store(2)
	}
	return b.projection.Apply(ctx, p, ev)
}
func (b *broken) Position(c context.Context, id int) (it.Progress, error) {
	if !b.lookup.Swap(true) {
		return it.Progress{}, io.ErrUnexpectedEOF
	}
	return b.projection.Position(c, id)
}
func decide(p it.Progress, after string, now it.Progress) string {
	if now.Fence != p.Fence {
		return "fenced"
	}
	if now.Epoch != p.Epoch || p.PartitionID != now.PartitionID {
		return "pause"
	}
	switch now.Committed {
	case after:
		return "clean"
	case p.Committed:
		return "retry"
	default:
		return "pause"
	}
}
func likesBench() {
	cfg, e := pgx.ParseConfig(pgURL())
	must(e)
	var arm atomic.Int32
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, e := (&net.Dialer{}).DialContext(ctx, network, addr)
		if e != nil {
			return nil, e
		}
		return &faultConn{c, &arm}, nil
	}
	pool := stdlib.OpenDB(*cfg)
	defer pool.Close()
	pool.SetMaxOpenConns(2)
	g, e := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	must(e)
	r := redis.NewClient(&redis.Options{Addr: "127.0.0.1:" + os.Getenv("LAB_RD"), Password: os.Getenv("FT_DEV_PASSWORD")})
	defer r.Close()
	h := &hook{}
	r.AddHook(h)
	if count("select count(*) from pg_tables where schemaname='public' and tablename='users'") == 0 {
		files, e := filepath.Glob("../../../db/migrations/*.up.sql")
		must(e)
		for _, name := range files {
			raw, e := os.ReadFile(name)
			must(e)
			sql(string(raw))
		}
		sql("insert into users(id,username,password_hash) values(1,'test1','x'),(2,'test2','x')")
		sql("insert into videos(id,author_id,title,description,status,visibility,moderation,version,created_at,updated_at,published_at,first_public_at) select i,1,'test','','published','public','normal',1,now(),now(),now(),now() from generate_series(2,498,16)i")
		sql("insert into comments(id,video_id,author_id,request_id,body,likes,created_at) select i,2,1,gen_random_uuid(),'test',0,now() from generate_series(2,498,16)i")
	}
	if os.Args[1] == "production" {
		verifyProduction(g, r, &arm)
		return
	}
	var f *os.File
	if os.Args[1] == "likes" {
		f = file("likes")
		defer f.Close()
		fmt.Fprintln(f, "kind,case,round,apply_calls,position_attempts,action,elapsed_ms,likes,pending,retained")
	}
	for _, k := range []it.Kind{it.VideoLikes, it.CommentLikes} {
		var store projection = pg.New(g)
		prefix := "ft:like:"
		if k == it.CommentLikes {
			store = pg.NewComments(g)
			prefix = "ft:comment-like:"
		}
		q := state.State{Kind: k, Client: r}
		engine := it.Engine{DB: store, Online: q}
		claim := func() it.Progress {
			_, e := store.Claim(ctx)
			must(e)
			p, e := store.Position(ctx, 2)
			must(e)
			must(q.Init(ctx, p))
			return p
		}
		if os.Args[1] == "continuous" {
			continuous(k, store, q, engine, claim, &arm, r, prefix)
			continue
		}
		for _, scenario := range []string{"legacy", "clean", "pre_commit", "lost_ack", "lost_ack_read3", "takeover", "half_cleanup", "before_trim", "after_trim", "newer_pending"} {
			loops := 5
			if scenario == "legacy" {
				loops = 1
			}
			for round := 1; round <= loops; round++ {
				must(r.FlushDB(ctx).Err())
				sql("truncate video_likes,comment_likes,video_like_counts,user_counts;update comments set likes=0;update like_progress set committed='0-0'")
				p := claim()
				for id := int64(2); id <= 498; id += 16 {
					res, e := engine.Set(ctx, 2, id, true, uuid.New())
					must(e)
					assert(res.Changed, "seed")
				}
				ev, e := q.Read(ctx, p)
				must(e)
				assert(len(ev) == 32, "input size")
				after := ev[31].ID
				calls, reads := 0, 0
				action := "clean"
				want := 32
				t := time.Now()
				if scenario == "legacy" {
					b := &broken{projection: store, arm: &arm}
					work, cancel := context.WithTimeout(ctx, 6*time.Second)
					err := (it.Worker{DB: b, Queue: q}).Run(work)
					cancel()
					assert(b.lookup.Load() && arm.Load() == 0, "fault not injected")
					if errors.Is(err, it.ErrFenced) {
						calls, reads, action = 2, 1, "false_fence_then_restart"
					} else {
						must(err)
						assert(count("select count(*) from like_progress where target_type=$1 and partition_id=2 and committed=$2", k.String(), after) == 1, "not recovered")
						calls, reads, action = 1, 2, "reconciled"
					}
					current, e := store.Position(ctx, 2)
					must(e)
					assert(current.Fence == p.Fence+1 && current.Committed == after, "wrong legacy state")

					p = claim()
				} else {
					if scenario == "pre_commit" {
						arm.Store(1)
					}
					if scenario == "lost_ack" || scenario == "lost_ack_read3" || scenario == "takeover" {
						arm.Store(2)
					}
					calls++
					_, e = store.Apply(ctx, p, ev)
					assert(arm.Load() == 0, "COMMIT not intercepted")
					if scenario == "pre_commit" || scenario == "lost_ack" || scenario == "lost_ack_read3" || scenario == "takeover" {
						assert(e != nil, "missing fault")
						if scenario == "takeover" {
							claim()
						}
						for {
							reads++
							if scenario == "lost_ack_read3" && reads <= 3 {
								// Simulate 3 failed progress reads via already cancelled DB requests.
								dead, stop := context.WithCancel(ctx)
								stop()
								_, e := store.Position(dead, 2)
								assert(e != nil, "expected unavailable cursor")
								time.Sleep(time.Duration(1<<reads) * time.Millisecond)
								continue
							}
							current, e := store.Position(ctx, 2)
							must(e)
							action = decide(p, after, current)
							switch action {
							case "fenced":
								assert(scenario == "takeover", "unexpected takeover")
								p = current
							case "retry":
								calls++
								_, e = store.Apply(ctx, p, ev)
								must(e)
								p.Committed = after
							case "clean":
								p = current
							default:
								panic(action)
							}
							break
						}
					} else {
						must(e)
						p.Committed = after
					}
				}
				if scenario == "newer_pending" {
					res, e := engine.Set(ctx, 2, 2, false, uuid.New())
					must(e)
					assert(res.Changed, "cancel")
					must(q.Cleanup(ctx, p))
					flags, e := engine.States(ctx, 2, []int64{2})
					must(e)
					assert(!flags[2], "newer overlay lost")
					newer, e := q.Read(ctx, p)
					must(e)
					assert(len(newer) == 1, "missing cancellation")
					_, e = store.Apply(ctx, p, newer)
					must(e)
					calls++
					p.Committed = newer[0].ID
					want--
				}
				if scenario == "before_trim" || scenario == "after_trim" || scenario == "half_cleanup" {
					h.mode = scenario
					e = q.Cleanup(ctx, p)
					assert(errors.Is(e, stopped), "missing cleanup failure")
					p = claim()
					action = "restart_clean"
				}
				must(q.Cleanup(ctx, p))
				elapsed := ms(t)
				key := prefix + "{2}:e1:"
				pend, e := r.HLen(ctx, key+"2:pending").Result()
				must(e)
				length, e := r.XLen(ctx, key+"stream").Result()
				must(e)
				last, e := store.Position(ctx, 2)
				must(e)
				assert(last.Committed == p.Committed && pend == 0 && length == 1, "bad cursor or cleanup")
				tail, e := q.Read(ctx, p)
				must(e)
				assert(len(tail) == 0, "anchor")
				var n int64
				if k == it.VideoLikes {
					n = count("select count(*) from video_likes")
					assert(n == count("select received_likes from user_counts where user_id=1") && count("select count(*) from videos v left join video_like_counts c on v.id=c.video_id where coalesce(c.n,0)<>(select count(*) from video_likes where video_id=v.id)") == 0, "video drift")
				} else {
					n = count("select count(*) from comment_likes")
					assert(count("select count(*) from comments c where likes<>(select count(*) from comment_likes where comment_id=c.id)") == 0, "comment drift")
				}
				assert(strconv.Itoa(want) == fmt.Sprint(n), "count")
				fmt.Fprintf(f, "%s,%s,%d,%d,%d,%s,%.3f,%d,%d,%d\n", k.String(), scenario, round, calls, reads, action, elapsed, n, pend, length)
			}
			logf("%s %s OK", k.String(), scenario)
		}
	}
}
