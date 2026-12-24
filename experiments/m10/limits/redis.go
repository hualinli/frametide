package main

import (
	"fmt"
	"github.com/redis/go-redis/v9"
	"strings"
	"sync"
	"time"
)

const clock = `local t=redis.call('TIME')
local now=t[1]*1000000+t[2]
`
const gcra = `local tat=tonumber(redis.call('GET',KEYS[1])) or now
local next=math.max(now,tat)+tonumber(ARGV[1])*10000
if next>now+200000 then return -(next-now-200000) end
redis.call('SET',KEYS[1],string.format('%.0f',next),'PX',math.ceil((next-now)/1000))
return 1`

var scripts = map[string]string{
	"fixed": clock + `local untilNext=1000000-now%1000000
local count=tonumber(redis.call('GET',KEYS[1])) or 0
if count>=100 then return 0 end
redis.call('SET',KEYS[1],count+1,'PX',math.ceil(untilNext/1000))
return 1`,
	"sliding": clock + `redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now-1000000)
if redis.call('ZCARD',KEYS[1])>=100 then return 0 end
redis.call('ZADD',KEYS[1],now,ARGV[2])
redis.call('PEXPIRE',KEYS[1],1000)
return 1`,
	"token": clock + `local old=redis.call('HMGET',KEYS[1],'t','n')
local n=math.min(200000,(tonumber(old[2]) or 200000)+now-(tonumber(old[1]) or now))
if n<10000 then return 0 end
n=n-10000
redis.call('HSET',KEYS[1],'t',string.format('%.0f',now),'n',n)
redis.call('PEXPIRE',KEYS[1],math.ceil((200000-n)/1000))
return 1`,
	"gcra": clock + gcra,
}

func mem() int64 {
	s, e := rd.Info(ctx, "memory").Result()
	check(e)
	var m, x int64
	for _, l := range strings.Split(s, "\n") {
		fmt.Sscanf(l, "used_memory:%d", &m)
		fmt.Sscanf(l, "mem_not_counted_for_evict:%d", &x)
	}
	return m - x
}
func redisBench() {
	fmt.Println("round,mode,keys,requests,accepted,ops_sec,p95_ms,redis_us,bytes_per_key")
	for round := 1; round <= 3; round++ {
		for _, keys := range []int{1, 10000} {
			for i := range 4 {
				mode := []string{"fixed", "sliding", "token", "gcra"}[(round+i)%4]
				check(rd.FlushDB(ctx).Err())
				sha, e := rd.ScriptLoad(ctx, scripts[mode]).Result()
				check(e)
				for _, src := range scripts {
					_, e := rd.ScriptLoad(ctx, src).Result()
					check(e)
				}
				check(rd.ConfigResetStat(ctx).Err())
				const n = 24000
				delays := make([]int64, n)
				var yes [16]int
				var wg sync.WaitGroup
				start := time.Now()
				for w := range 16 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for j := w; j < n; j += 16 {
							t := time.Now()
							v, e := rd.EvalSha(ctx, sha, []string{fmt.Sprint("rl:", j%keys)}, 1, j).Int()
							check(e)
							delays[j] = time.Since(t).Microseconds()
							if v == 1 {
								yes[w]++
							}
						}
					}()
				}
				wg.Wait()
				d := time.Since(start)
				stats, e := rd.Info(ctx, "commandstats").Result()
				check(e)
				var calls, us int
				for _, l := range strings.Split(stats, "\n") {
					if strings.HasPrefix(l, "cmdstat_evalsha:") {
						_, e = fmt.Sscanf(l, "cmdstat_evalsha:calls=%d,usec=%d,", &calls, &us)
						check(e)
					}
				}
				if calls != n {
					panic(calls)
				}
				// Use a fixed 60 s key TTL only for the separate memory sample.
				check(rd.FlushDB(ctx).Err())
				src := strings.NewReplacer("math.ceil(untilNext/1000)", "60000", "KEYS[1],1000)", "KEYS[1],60000)", "math.ceil((200000-n)/1000)", "60000", "math.ceil((next-now)/1000)", "60000").Replace(scripts[mode])
				sha, e = rd.ScriptLoad(ctx, src).Result()
				check(e)
				before := mem()
				for j := 0; j < 10000; j += 500 {
					_, e = rd.Pipelined(ctx, func(p redis.Pipeliner) error {
						for k := j; k < j+500; k++ {
							p.EvalSha(ctx, sha, []string{fmt.Sprint("rl:", k)}, 1, k)
						}
						return nil
					})
					check(e)
				}
				sz, e := rd.DBSize(ctx).Result()
				check(e)
				if sz != 10000 {
					panic(sz)
				}
				delta := mem() - before
				total := 0
				for _, v := range yes {
					total += v
				}
				fmt.Printf("%d,%s,%d,%d,%d,%.0f,%.3f,%.3f,%.1f\n", round, mode, keys, n, total, n/d.Seconds(), pct(delays, 95), float64(us)/n, float64(delta)/10000)
			}
		}
	}
}
