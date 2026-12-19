package main

import (
	"fmt"
	"github.com/redis/go-redis/v9"
	"slices"
	"time"
)

func small() {
	fmt.Println("follows,depth,path,samples,p50_ms,p95_ms")
	for _, u := range []int{10, 100, 1000, 5000} {
		key := fmt.Sprintf("small:%d", u)
		expected := query("SELECT v.ts,v.id FROM videos v JOIN follows f ON f.author=v.author WHERE f.viewer=$1 AND visible ORDER BY ts DESC,v.id DESC LIMIT 120", u)
		for _, depth := range []int{-1, 0, 80, 100} {
			cur := top
			if depth > 0 {
				cur = expected[depth-1]
			}
			times := []time.Duration{}
			path := "hit"
			for i := 0; i < 43; i++ {
				if depth < 0 {
					must(rc.Del(ctx, key).Err())
				}
				t := time.Now()
				if depth < 0 {
					path = "rebuild"
					r := query(`SELECT ts,v.id FROM videos v JOIN follows f ON f.author=v.author WHERE f.viewer=$1 AND visible AND NOT EXISTS (SELECT FROM heads WHERE author=f.author) ORDER BY ts DESC,v.id DESC LIMIT 120`, u)
					vals := []redis.Z{{Member: "!"}}
					for _, x := range r {
						vals = append(vals, redis.Z{Member: x.member()})
					}
					must(rc.ZAdd(ctx, key, vals...).Err())
				} else {
					rows := guarded(u, cur, key)
					assert(slices.Equal(rows, expected[depth:depth+20]), "bad small page")
				}
				elapsed := time.Since(t)
				if i >= 3 {
					times = append(times, elapsed)
				}
			}
			if depth >= 0 {
				vals, e := readWindow.Run(ctx, rc, []string{key}, "("+cur.member()).StringSlice()
				must(e)
				if len(vals) < 40 {
					path = "fallback"
				}
			}
			fmt.Printf("%d,%d,%s,%d,%.3f,%.3f\n", u, depth, path, len(times), quant(times, 50), quant(times, 95))
		}
	}
}
