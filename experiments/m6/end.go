package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"
	"os"
	"sync"
	"time"
)

func endBench() {
	must(push.Load(ctx, rc).Err())
	producer := kafka()
	defer producer.Close()
	fmt.Println("strategy,profile,events,fans,active,relay_batches,p50_ms,p95_ms,p99_ms,last_ms")
	for _, method := range []string{"poll", "notify"} {
		for _, burst := range []bool{false, true} {
			trace(method, burst, producer)
		}
	}
}
func trace(mode string, burst bool, k *kgo.Client) {
	assert(len(pending()) == 0, "outbox not empty")
	base := time.Now().UnixMicro()
	ns := fmt.Sprintf("trace:%d:", base)
	p := rc.Pipeline()
	for i := 990001; i <= 1000000; i += 10 {
		p.ZAdd(ctx, ns+box(int64(i)), redis.Z{Member: "!"})
	}
	_, e := p.Exec(ctx)
	must(e)
	notify := mode == "notify"
	master, e := db.Acquire(ctx)
	must(e)
	defer master.Release()
	if notify {
		_, e = master.Exec(ctx, "LISTEN outbox_ready")
		must(e)
		defer master.Exec(ctx, "UNLISTEN *")
	}
	const n = 50
	mark := send(k, []row{{base, []byte("{}")}}, false)
	consumer := kafka(kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{topic: {0: kgo.NewOffset().At(mark)}}), kgo.FetchMaxWait(50*time.Millisecond))
	defer consumer.Close()
	limit, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	warm := consumer.PollRecords(limit, 1)
	must(warm.Err())
	assert(warm.NumRecords() == 1, "warm-up")
	var starts sync.Map
	batches := make(chan int, 1)
	go func() {
		sent, attempts := 0, 0
		for sent < n {
			rows := pending()
			if len(rows) > 0 {
				send(k, rows, true)
				sent += len(rows)
				attempts++
				continue
			}
			if notify {
				t, stop := context.WithTimeout(limit, time.Second)
				_, err := master.Conn().WaitForNotification(t)
				stop()
				if err != nil && !pgxTimeout(err) {
					panic(err)
				}
			} else {
				time.Sleep(50 * time.Millisecond)
			}
		}
		batches <- attempts
	}()
	completed := make(chan []time.Duration, 1)
	go func() {
		times := []time.Duration{}
		seen := map[int64]bool{}
		for len(times) < n {
			res := consumer.PollRecords(limit, n)
			must(res.Err())
			for _, r := range res.Records() {
				var ev event
				must(json.Unmarshal(r.Value, &ev))
				assert(ev.ID > base && ev.ID <= base+n && !seen[ev.ID], "wrong event")
				seen[ev.ID] = true
				written, _ := fans(10000, 500, true, item{ev.At, ev.ID}.member(), ns)
				assert(written == 1000, "wrong recipients")
				start, _ := starts.Load(ev.ID)
				times = append(times, time.Since(start.(time.Time)))
			}
		}
		completed <- times
	}()
	profile := "normal"
	if burst {
		profile = "burst"
	}
	for i := 1; i <= n; i++ {
		id := base + int64(i)
		tx := insert(id, notify)
		_, e = tx.Exec(ctx, "INSERT INTO videos(id,author,ts,visible) SELECT id,1,(payload->>'first_public_us')::bigint,true FROM outbox WHERE id=$1", id)
		must(e)
		starts.Store(id, time.Now())
		must(tx.Commit(ctx))
		if !burst {
			time.Sleep(time.Duration(81+i%13) * time.Millisecond)
		}
	}
	ts := <-completed
	count := <-batches
	last := ts[n-1]
	assert(rc.ZCard(ctx, ns+box(990001)).Val() == n+1, "final membership")
	fmt.Printf("%s,%s,%d,10000,1000,%d,%.2f,%.2f,%.2f,%.2f\n", mode, profile, n, count, quant(ts, 50), quant(ts, 95), quant(ts, 99), float64(last)/1e6)
	fmt.Fprintln(os.Stderr, "verified", profile, mode)
	sql("DELETE FROM videos WHERE id>$1 AND id<=$2", base, base+n)
}
