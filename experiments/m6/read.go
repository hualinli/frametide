package main

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
)

func readBench() {
	fmt.Println("follows,depth,mode,samples,pages_s,p50_ms,p95_ms,p99_ms")
	for _, u := range []int{10, 100, 1000, 5000} {
		key := fmt.Sprintf("read:%d", u)
		rc.Del(ctx, key)
		build(u, key)
		expected := query("SELECT v.ts,v.id FROM videos v JOIN follows f ON f.author=v.author WHERE f.viewer=$1 AND visible ORDER BY ts DESC,v.id DESC LIMIT 120", u)
		for _, depth := range []int{0, 100} {
			c := top
			if depth > 0 {
				c = expected[depth-1]
			}
			modes := []string{"join", "lateral", "go", "hybrid"}
			if os.Getenv("GUARD") != "" {
				modes = []string{"lateral", "hybrid", "guarded", "cold"}
			}
			for _, mode := range modes {
				exec := func() {
					out := page(mode, u, c, key)
					if !slices.Equal(out, expected[depth:depth+20]) {
						panic(fmt.Sprintf("%d %s %v", u, mode, out))
					}
				}
				for range 6 {
					exec()
				}
				n := 120
				if os.Getenv("SPARSE") != "" {
					n = 40
				}
				times := make([]time.Duration, n)
				var wg sync.WaitGroup
				start := time.Now()
				for w := 0; w < 4; w++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for i := w; i < n; i += 4 {
							t := time.Now()
							exec()
							times[i] = time.Since(t)
						}
					}()
				}
				wg.Wait()
				fmt.Printf("%d,%d,%s,%d,%.0f,%.3f,%.3f,%.3f\n", u, depth, mode, n, float64(n)/time.Since(start).Seconds(), quant(times, 50), quant(times, 95), quant(times, 99))
				if os.Getenv("GUARD") == "" && depth == 0 && (mode == "join" || mode == "lateral") {
					rows, e := db.Query(ctx, "EXPLAIN (ANALYZE,BUFFERS,TIMING OFF) "+map[string]string{"join": join, "lateral": lateral}[mode], u, c.ts, c.id)
					must(e)
					f, e := os.Create(fmt.Sprintf(os.Getenv("PLAN")+os.Getenv("SPARSE")+"plan-%d-%s.txt", u, mode))
					must(e)
					for rows.Next() {
						var line string
						must(rows.Scan(&line))
						fmt.Fprintln(f, line)
					}
					must(rows.Err())
					rows.Close()
					f.Close()
				}
			}
		}
	}
}
