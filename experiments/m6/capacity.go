package main

import (
	"fmt"
	"github.com/redis/go-redis/v9"
	"time"
)

func capacity() {
	must(push.Load(ctx, rc).Err())
	fmt.Println("capacity,encoding,avg_bytes,median_ms,p95_ms,duplicates_ms")
	for _, n := range []int{100, 120, 126, 127, 128, 200, 500, 1000} {
		ns := fmt.Sprintf("filled:%d:", n)
		ref := ns + "template"
		vals := []redis.Z{{Member: "!"}}
		for i := range n {
			vals = append(vals, redis.Z{Member: item{1700000000000000 + int64(i), 127351700000000000 + int64(i)}.member()})
		}
		must(rc.ZAdd(ctx, ref, vals...).Err())
		for start := 990001; start <= 1000000; start += 1000 {
			pipe := rc.Pipeline()
			for j := start; j < start+1000; j += 10 {
				pipe.Copy(ctx, ref, ns+box(int64(j)), 0, true)
			}
			_, e := pipe.Exec(ctx)
			must(e)
		}
		var times []time.Duration
		var last string
		for i := range 21 {
			last = item{1800000000000000 + int64(i), 127351800000000000 + int64(i)}.member()
			count, t := withLimit(10000, 500, true, last, ns, n)
			assert(count == 1000, "active write count")
			if i > 0 {
				times = append(times, t)
			}
		}
		count, dup := withLimit(10000, 500, true, last, ns, n)
		assert(count == 0, "replayed event")
		total := int64(0)
		for i := 990001; i < 991001; i += 10 {
			k := ns + box(int64(i))
			assert(rc.ZCard(ctx, k).Val() == int64(n+1), "cap violation")
			mem, e := rc.MemoryUsage(ctx, k, 0).Result()
			must(e)
			total += mem
		}
		enc, err := rc.ObjectEncoding(ctx, ns+box(990001)).Result()
		must(err)
		fmt.Printf("%d,%s,%d,%.2f,%.2f,%.2f\n", n, enc, total/100, quant(times, 50), quant(times, 95), float64(dup)/1e6)
	}
}
