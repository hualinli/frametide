package main

import (
	"fmt"
	"github.com/redis/go-redis/v9"
	"strconv"
	"time"
)

const add = `
if ARGV[3]=='1' and redis.call('EXISTS',KEYS[1])==0 then return 0 end
if ARGV[3]=='0' then redis.call('ZADD',KEYS[1],0,'!') end
local n=redis.call('ZADD',KEYS[1],'NX',0,ARGV[1])
local extra=redis.call('ZCARD',KEYS[1])-tonumber(ARGV[2])-1
if extra>0 then redis.call('ZREMRANGEBYRANK',KEYS[1],1,extra) end
return n`

var push = redis.NewScript(add)

func box(i int64) string { return "box:" + strconv.FormatInt(i, 10) }
func fans(n, batch int, active bool, value string, namespace string) (int, time.Duration) {
	return withLimit(n, batch, active, value, namespace, 500)
}
func withLimit(n, batch int, active bool, value string, namespace string, capacity int) (int, time.Duration) {
	begin := time.Now()
	flag := "0"
	if active {
		flag = "1"
	}
	cursor := top
	sent := 0
	for scanned := 0; scanned < n; {
		page := query("SELECT ts,follower FROM fans WHERE actor=1 AND (ts,follower)<($1,$2) ORDER BY ts DESC,follower DESC LIMIT $3", cursor.ts, cursor.id, min(batch, n-scanned))
		assert(len(page) > 0, "fan page")
		cursor = page[len(page)-1]
		scanned += len(page)
		pipe := rc.Pipeline()
		for _, v := range page {
			push.EvalSha(ctx, pipe, []string{namespace + box(v.id)}, value, capacity, flag)
		}
		commands, err := pipe.Exec(ctx)
		must(err)
		for _, cmd := range commands {
			sent += int(cmd.(*redis.Cmd).Val().(int64))
		}
	}
	return sent, time.Since(begin)
}
func fanBench() {
	must(push.Load(ctx, rc).Err())
	for i := 1; i <= 1000000; i += 1000 {
		pipe := rc.Pipeline()
		for j := i; j < i+1000; j += 10 {
			pipe.ZAdd(ctx, box(int64(j)), redis.Z{Member: "!"})
		}
		_, err := pipe.Exec(ctx)
		must(err)
	}
	fmt.Println("active_pct,fans,batch,writes,elapsed_ms")
	seq := int64(0)
	for _, active := range []bool{true, false} {
		pct := 100
		if active {
			pct = 10
		}
		for _, n := range []int{100, 1000, 10000, 100000, 1000000} {
			sizes := []int{500}
			if n == 100000 {
				sizes = []int{100, 500, 2000}
			}
			for _, size := range sizes {
				for range 3 {
					seq++
					count, d := fans(n, size, active, item{1700000000000000 + seq, 127351700000000000 + seq}.member(), "")
					assert(count == n*pct/100, "wrong fanout")
					fmt.Printf("%d,%d,%d,%d,%.2f\n", pct, n, size, count, float64(d)/1e6)
				}
			}
		}
	}
	for _, n := range []int{200, 500, 1000} {
		var total int64
		for j := 0; j < 100; j++ {
			key := fmt.Sprintf("sizing:%d:%d", n, j)
			values := []redis.Z{{Member: "!"}}
			for i := range n {
				values = append(values, redis.Z{Member: item{1700000000000000 + int64(i), 127351700000000000 + int64(i)}.member()})
			}
			must(rc.ZAdd(ctx, key, values...).Err())
			usage, err := rc.MemoryUsage(ctx, key, 0).Result()
			must(err)
			total += usage
		}
		fmt.Printf("memory,%d,0,%.0f,0\n", n, float64(total)/100)
	}
}
