package main

import (
	"context"
	"fmt"
	"github.com/redis/go-redis/v9"
	"os"
	"strings"
	"time"
)

var ctx = context.Background()
var db *redis.Client

func check(e error) {
	if e != nil {
		panic(e)
	}
}

const clock = `local t=redis.call('TIME')
local now=t[1]*1000000+t[2]
`

// Debt in millionths of an event, so changing the rate preserves outstanding events.
const gate = `local rate=tonumber(redis.call('GET',KEYS[1]) or '-1')
if rate==0 then return 0 end
if rate>0 then
 local v=redis.call('HMGET',KEYS[2],'at','debt','rate')
 local debt=0
 if v[1] then debt=math.max(0,tonumber(v[2])-math.max(0,now-tonumber(v[1]))*tonumber(v[3])) end
 local cap=math.max(1,math.floor(rate/10))*1000000
 local yes=debt+1000000<=cap
 if yes then debt=debt+1000000 end
 if yes or tonumber(v[3])~=rate then
 redis.call('HSET',KEYS[2],'at',string.format('%.0f',now),'debt',debt,'rate',rate)
 redis.call('PEXPIRE',KEYS[2],math.ceil(debt/rate/1000)+1)
 end
 if not yes then return 0 end
end
`

var keys = []string{"ft:{3}:policy", "ft:{3}:gcra", "ft:{3}:stream"}

func wall(kind string, round int) {
	check(db.FlushDB(ctx).Err())
	sha, e := db.ScriptLoad(ctx, clock+gate+`redis.call('XADD',KEYS[3],'*','at',ARGV[1]);return 1`).Result()
	check(e)
	start := time.Now()
	c := newControl(kind)
	// Three logical producers with 90/5/5 split, all sharing the same admission key.
	for step := 0; step < 110; step++ {
		n, done, busy := 0, 0, 0
		quota := 250
		if step >= 10 && step < 60 {
			quota = 50
		}
		rate := c.rate
		for tick := 0; tick < 50; tick++ {
			at := (step*50 + tick) * 10
			time.Sleep(time.Until(start.Add(time.Duration(at) * time.Millisecond)))
			cmds, e := db.Pipelined(ctx, func(p redis.Pipeliner) error {
				for _, batch := range []int{36, 2, 2} {
					for range batch {
						p.EvalSha(ctx, sha, keys, at)
					}
				}
				return nil
			})
			check(e)
			for _, m := range cmds {
				if m.(*redis.Cmd).Val() == int64(1) {
					n++
				}
			}
			if tick%5 == 4 {
				rows, e := db.XRangeN(ctx, keys[2], "-", "+", int64(quota)).Result()
				check(e)
				if len(rows) == quota {
					busy++
				}
				done += len(rows)
				ids := []string{}
				for _, v := range rows {
					ids = append(ids, v.ID)
				}
				if len(ids) > 0 {
					check(db.XDel(ctx, keys[2], ids...).Err())
				}
			}
		}
		q, e := db.XLen(ctx, keys[2]).Result()
		check(e)
		first, e := db.XRangeN(ctx, keys[2], "-", "+", 1).Result()
		check(e)
		age := 0
		if len(first) > 0 {
			var ts int
			_, e = fmt.Sscan(first[0].Values["at"].(string), &ts)
			check(e)
			age = (step+1)*500 - ts
		}
		c.observe(sample{.5, float64(age) / 1000, 2000, n, done, int(q), busy >= 9, false})
		check(db.Set(ctx, keys[0], int(c.rate), 0).Err())
		fmt.Printf("%d,%s,%.1f,%d,%.0f,%d,%d,%d,%d,%.3f\n", round, kind, float64(step+1)/2, quota*20, rate, n, done, q, age, time.Since(start).Seconds())
	}
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "sweep" {
		sweep()
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "sim" {
		sim()
		return
	}
	if len(os.Args) != 3 || !strings.HasPrefix(os.Args[1], "127.0.0.1:") || os.Getenv("SECRET") == "" {
		panic("use run.sh")
	}
	db = redis.NewClient(&redis.Options{Addr: os.Args[1], Password: os.Getenv("SECRET")})
	defer db.Close()
	n, e := db.DBSize(ctx).Result()
	check(e)
	if n != 0 {
		panic("nonempty fixture")
	}
	switch os.Args[2] {
	case "fast":
		fmt.Println("round,kind,second,capacity,rate,accepted,done,q,age_ms,elapsed")
		wall("fast", 1)
		wall("fast", 2)
	case "wall":
		fmt.Println("round,kind,second,capacity,rate,accepted,done,q,age_ms,elapsed")
		for i, k := range []string{"C", "D", "D", "C"} {
			wall(k, i/2+1)
		}
	case "isolation":
		isolation()
	case "cost":
		cost()
	}
}
