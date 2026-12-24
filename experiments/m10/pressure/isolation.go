package main

import (
	"fmt"
	"github.com/redis/go-redis/v9"
	"sync"
	"time"
)

const install = `
local fence=tonumber(redis.call('GET',KEYS[2]) or '-1')
local seq=tonumber(redis.call('GET',KEYS[3]) or '-1')
local f=tonumber(ARGV[1])
if f<fence or (f==fence and tonumber(ARGV[2])<=seq) then return 0 end
redis.call('SET',KEYS[2],ARGV[1])
redis.call('SET',KEYS[3],ARGV[2])
redis.call('SET',KEYS[1],ARGV[3])
return 1`

func isolation() {
	fmt.Println("load,video_allowed,comment_allowed,healthy_allowed,stale_fence,stale_seq")
	for _, caseName := range []string{"balanced", "skew"} {
		check(db.FlushDB(ctx).Err())
		sha, e := db.ScriptLoad(ctx, clock+gate+"return 1").Result()
		check(e)
		var streams [][]string
		for i, r := range []int{200, 100, -1} {
			k := fmt.Sprintf("mixed:{%d}:", i)
			ks := []string{k + "policy", k + "fence", k + "seq"}
			for _, v := range [][4]int{{10, 3, r, 1}, {11, 1, r, 1}, {10, 90, 5000, 0}, {11, 0, 5000, 0}} {
				n, e := db.Eval(ctx, install, ks, v[0], v[1], v[2]).Int()
				check(e)
				if n != v[3] {
					panic("ownership")
				}
			}
			streams = append(streams, []string{ks[0], k + "gcra"})
		}
		var wg sync.WaitGroup
		var counts [3][3]int
		start := time.Now().Add(50 * time.Millisecond)
		for node := 0; node < 3; node++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 3000; i++ {
					dest := i % 3
					if caseName == "skew" {
						dest = 0
						if i%20 == 18 {
							dest = 1
						}
						if i%20 == 19 {
							dest = 2
						}
					}
					if dest != node {
						continue
					}
					time.Sleep(time.Until(start.Add(time.Duration(i) * time.Millisecond)))
					p := db.Pipeline()
					for _, keys := range streams {
						p.EvalSha(ctx, sha, keys)
					}
					cmds, e := p.Exec(ctx)
					check(e)
					for j, c := range cmds {
						if c.(*redis.Cmd).Val() == int64(1) {
							counts[node][j]++
						}
					}
				}
			}()
		}
		wg.Wait()
		var total [3]int
		for _, c := range counts {
			for j, v := range c {
				total[j] += v
			}
		}
		if total[2] != 3000 {
			panic("healthy traffic blocked")
		}
		fmt.Printf("%s,%d,%d,%d,rejected,rejected\n", caseName, total[0], total[1], total[2])
	}
}
