package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const warm = 2 * time.Second
const ending = 7 * time.Second

type outcome struct {
	at    time.Duration
	class int
	state string
	us    int64
}
type trial struct {
	soft                                                      atomic.Bool
	low                                                       *rate.Limiter
	seconds                                                   int
	name, mode                                                string
	round                                                     int
	pool                                                      *pgxpool.Pool
	all, bulk                                                 chan struct{}
	active, peak, gor, blocked, peakResource, oldest, backlog atomic.Int64
	start                                                     time.Time
	payload                                                   string
}

func storeMax(v *atomic.Int64, n int64) {
	for {
		old := v.Load()
		if n <= old || v.CompareAndSwap(old, n) {
			return
		}
	}
}
func enter(ch chan struct{}) bool {
	select {
	case ch <- struct{}{}:
		return true
	default:
		return false
	}
}
func (t *trial) serve(i int, o *outcome) {
	start := time.Now()
	defer func() { o.us = time.Since(start).Microseconds() }()
	o.state = "rejected"
	if t.name == "pg" && t.mode != "off" {
		if strings.HasPrefix(t.mode, "reserve") && o.class == 1 {
			if !enter(t.bulk) {
				return
			}
			defer func() { <-t.bulk }()
		}
		if !enter(t.all) {
			return
		}
		defer func() { <-t.all }()
	}
	if t.soft.Load() && o.class == 1 && !t.low.Allow() {
		return
	}
	if t.blocked.Load()&(1<<o.class) != 0 {
		return
	}
	storeMax(&t.peak, t.active.Add(1))
	defer t.active.Add(-1)
	op, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	var e error
	switch t.name {
	case "pg":
		c, err := t.pool.Acquire(op)
		if err != nil {
			o.state = "timeout"
			return
		}
		defer c.Release()
		delay := .001
		if o.class == 1 && o.at >= warm && o.at < ending {
			delay = .025
		}
		_, e = c.Exec(op, "select pg_sleep($1)", delay)
	case "mem":
		data := "priority"
		if o.class == 1 {
			data = t.payload
		}
		e = rd.Set(op, fmt.Sprintf("op:%d", i), data, time.Minute).Err()
	case "queue":
		e = rd.XAdd(op, &redis.XAddArgs{Stream: fmt.Sprint("s", o.class), Values: []any{"i", i, "at", int64(o.at / time.Millisecond)}}).Err()
	}
	if e == nil {
		o.state = "ok"
	} else if strings.Contains(e.Error(), "OOM") {
		o.state = "oom"
	} else if op.Err() != nil {
		o.state = "timeout"
	} else {
		panic(e)
	}
}
func (t *trial) sample(now time.Duration) {
	storeMax(&t.gor, int64(runtime.NumGoroutine()))
	old := t.blocked.Load()
	var next int64
	switch t.name {
	case "pg":
		storeMax(&t.peakResource, int64(t.pool.Stat().AcquiredConns()))
	case "mem":
		used := mem()
		storeMax(&t.peakResource, used)
		if t.mode == "pace" {
			t.low = rate.NewLimiter(50, 4)
		}
		if t.mode == "staged" {
			t.soft.Store(used >= (64<<20)*80/100 || t.soft.Load() && used > (64<<20)*70/100)
			if used >= (64<<20)*90/100 || old != 0 && used > (64<<20)*80/100 {
				next = 2
			}
		} else if used >= 64<<20*80/100 || old != 0 && used > 64<<20*70/100 {
			next = 2
		}
	case "queue":
		for c := 0; c < 2; c++ {
			k := fmt.Sprint("s", c)
			n := 50
			if c == 1 && now >= warm && now < ending {
				n = 5
			}
			rows, e := rd.XRangeN(ctx, k, "-", "+", int64(n)).Result()
			check(e)
			if len(rows) > 0 {
				ids := make([]string, len(rows))
				for j, v := range rows {
					ids[j] = v.ID
				}
				check(rd.XDel(ctx, k, ids...).Err())
			}
			depth, e := rd.XLen(ctx, k).Result()
			check(e)
			storeMax(&t.peakResource, depth)
			head, e := rd.XRangeN(ctx, k, "-", "+", 1).Result()
			check(e)
			var age int64
			if len(head) > 0 {
				var ts int64
				_, e := fmt.Sscan(head[0].Values["at"].(string), &ts)
				check(e)
				age = now.Milliseconds() - ts
			}
			storeMax(&t.oldest, age)
			if t.mode == "pace" && c == 1 {
				// When backlog builds, refill at the last measured drain rate.
				if depth > 10 && !t.soft.Load() {
					t.low.SetLimit(rate.Limit(len(rows) * 10))
					t.soft.Store(true)
				}
				if depth == 0 {
					t.soft.Store(false)
				}
			}
			if now >= ending && depth > 30 {
				t.backlog.Store((now - ending).Milliseconds() + 100)
			}
			if depth >= 180 || age >= 600 || old&(1<<c) != 0 && (depth > 60 || age > 200) {
				next |= 1 << c
			}
		}
		if t.mode == "global" && next != 0 {
			next = 3
		}
	}
	if t.mode != "off" {
		t.blocked.Store(next)
	}
}
func (t *trial) run() {
	check(rd.FlushDB(ctx).Err())
	limit := "1gb"
	if t.name == "mem" {
		limit = "64mb"
	}
	check(rd.ConfigSet(ctx, "maxmemory", limit).Err())
	if t.name == "mem" {
		check(rd.Set(ctx, "ballast", strings.Repeat("x", 34<<20), 0).Err())
	}
	var wait0 int64
	if t.name == "pg" {
		wait0 = t.pool.Stat().EmptyAcquireCount()
	}
	rate := 400
	if t.name == "pg" {
		rate = 600
	}
	rows := make([]outcome, rate*t.seconds)
	t.start = time.Now()
	var wg sync.WaitGroup
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		removed := false
		for step := 0; step <= 10*t.seconds; step++ {
			time.Sleep(time.Until(t.start.Add(time.Duration(step) * 100 * time.Millisecond)))
			now := time.Since(t.start)
			if t.name == "mem" && now >= ending && !removed {
				check(rd.Del(ctx, "ballast").Err())
				removed = true
			}
			t.sample(now)
		}
	}()
	for i := range rows {
		at := time.Duration(i) * time.Second / time.Duration(rate)
		time.Sleep(time.Until(t.start.Add(at)))
		class := 1
		if i%4 == 0 {
			class = 0
		}
		rows[i] = outcome{at: at, class: class}
		wg.Add(1)
		go func() { defer wg.Done(); t.serve(i, &rows[i]) }()
	}
	wg.Wait()
	<-sampled
	var wait int64
	if t.name == "pg" {
		wait = t.pool.Stat().EmptyAcquireCount() - wait0
	}
	for c := range 2 {
		var lat []int64
		var offered, ok, good, rejected, fail int
		recovery := int64(0)
		for _, o := range rows {
			if o.class != c {
				continue
			}
			if o.at >= ending {
				if o.state != "ok" || o.us > 50000 {
					recovery = (o.at - ending).Milliseconds() + 1
				}
				continue
			}
			if o.at < warm {
				continue
			}
			offered++
			switch o.state {
			case "ok":
				ok++
				lat = append(lat, o.us)
				if o.us <= 100000 {
					good++
				}
			case "rejected":
				rejected++
			default:
				fail++
			}
		}
		fmt.Printf("%d,%s,%s,%d,%d,%d,%d,%d,%d,%.3f,%.3f,%d,%d,%d,%d,%d,%d,%d\n", t.round, t.name, t.mode, c, offered, ok, good, rejected, fail, pct(lat, 95), pct(lat, 99), t.peak.Load(), t.gor.Load(), t.peakResource.Load(), t.oldest.Load(), wait, recovery, t.backlog.Load())
	}
}
func overload() { suite(false) }
func suite(extra bool) {
	cfg, e := pgxpool.ParseConfig("postgres://postgres:" + os.Getenv("SECRET") + "@" + os.Args[2] + "/postgres?sslmode=disable")
	check(e)
	cfg.MaxConns = 8
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	check(e)
	defer pool.Close()
	check(pool.Ping(ctx))
	fmt.Println("round,resource,mode,class,offered,ok,ok100ms,rejected,errors,p95_ms,p99_ms,peak_inflight,peak_go,peak_resource,max_queue_age_ms,pg_waits,last_bad_after_ms,queue_recover_ms")
	for round := 1; round <= 2; round++ {
		type experiment struct {
			name  string
			modes []string
		}
		tests := []experiment{{"pg", []string{"off", "cap", "reserve"}}, {"mem", []string{"off", "watermark"}}, {"queue", []string{"off", "global", "partition"}}}
		if extra {
			tests = []experiment{{"mem", []string{"staged"}}, {"pg", []string{"reserve7"}}, {"queue", []string{"off"}}}
		}
		if os.Args[4] == "pace" {
			tests = []experiment{{"queue", []string{"pace"}}}
		}
		for _, test := range tests {
			for j := range test.modes {
				if round == 2 {
					j = len(test.modes) - 1 - j
				}
				t := trial{name: test.name, mode: test.modes[j], round: round, pool: pool, all: make(chan struct{}, 16), bulk: make(chan struct{}, 6), payload: strings.Repeat("z", 16384)}
				t.seconds = 12
				if t.mode == "pace" {
					t.low = rate.NewLimiter(50, 4)
				}
				if t.mode == "staged" {
					t.low = rate.NewLimiter(40, 4)
				}
				if t.mode == "reserve7" {
					t.bulk = make(chan struct{}, 7)
				}
				if extra && test.name == "queue" {
					t.seconds = 16
				}
				t.run()
			}
		}
	}
}
