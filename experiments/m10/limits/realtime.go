package main

import (
	"fmt"
	"golang.org/x/time/rate"
	"sync"
	"time"
)

// Three concurrent logical nodes use independent limiter state and a single Redis clock.
func realtime() {
	sha, e := rd.ScriptLoad(ctx, scripts["gcra"]).Result()
	check(e)
	fmt.Println("round,mode,requests,allowed,calls,p95_ms,elapsed_ms")
	for round := 1; round <= 2; round++ {
		for i := range 4 {
			mode := []string{"redis", "hybrid", "retry", "cooldown"}[(round*2+i)%4]
			key := fmt.Sprintf("rt:%d:%s", round, mode)
			var wg sync.WaitGroup
			var allowed, calls [3]int
			times := make([]int64, 3000)
			start := time.Now()
			for w := range 3 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					l := rate.NewLimiter(100, 20)
					var until time.Time
					for j := w; j < 3000; j += 3 {
						time.Sleep(time.Until(start.Add(time.Duration(j) * time.Millisecond)))
						now := time.Now()
						if (mode != "hybrid" && mode != "cooldown" || l.Allow()) && !now.Before(until) {
							calls[w]++
							v, e := rd.EvalSha(ctx, sha, []string{key}, 1).Int64()
							check(e)
							if v == 1 {
								allowed[w]++
							} else if mode == "retry" || mode == "cooldown" {
								until = time.Now().Add(time.Duration(-v) * time.Microsecond)
							}
						}
						times[j] = time.Since(now).Microseconds()
					}
				}()
			}
			wg.Wait()
			fmt.Printf("%d,%s,3000,%d,%d,%.3f,%d\n", round, mode, allowed[0]+allowed[1]+allowed[2], calls[0]+calls[1]+calls[2], pct(times, 95), time.Since(start).Milliseconds())
		}
	}
}
