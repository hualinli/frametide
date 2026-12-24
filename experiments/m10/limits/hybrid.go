package main

import (
	"fmt"
	"math/rand"
	"strings"
	"sync"
)

type bucket int64

func (b *bucket) allow(now int64) bool {
	next := max(int64(*b), now) + 10000
	if next > now+200000 {
		return false
	}
	*b = bucket(next)
	return true
}

type ticket struct {
	credit         int
	until, blocked int64
	local          bucket
}
type result struct{ requests, reference, accepted, calls, granted, excess, miss, extra int }

func replay(sha, mode, scene string, seed int) result {
	key := fmt.Sprintf("h:%s:%s:%d", scene, mode, seed)
	rng := rand.New(rand.NewSource(int64(seed)))
	var instances [3]ticket
	var ref, shadow bucket
	var r result
	for i := 0; i < 4000; i++ {
		node := rng.Intn(3)
		switch scene {
		case "normal":
			if i%50 != 0 && i%50 != 17 && i%50 != 34 {
				continue
			}
		case "skew":
			if rng.Intn(10) < 9 {
				node = 0
			}
		case "rotate":
			node = i / 80 % 3
			if i%80 >= 8 {
				continue
			}
		case "sparse":
			if i%100 != 0 {
				continue
			}
		}
		now := int64(i) * 1000
		if scene == "burst" {
			if i >= 153 {
				break
			}
			node = i % 3
			if i < 3 {
				now = 0
			} else {
				now = 90000 + int64(i-3)*100
			}
		}
		r.requests++
		ideal := ref.allow(now)
		if ideal {
			r.reference++
		}
		a := &instances[node]
		pass := false
		switch {
		case mode == "local":
			pass = a.local.allow(now)
		case mode == "hybrid" && !a.local.allow(now):
		case mode == "cooldown" && (!a.local.allow(now) || now < a.blocked):
		default:
			cost := 1
			if mode == "lease5" {
				cost = 5
			}
			if mode == "lease10" {
				cost = 10
			}
			if now >= a.until {
				a.credit = 0
			}
			if a.credit == 0 && now >= a.blocked {
				r.calls++
				v, e := rd.EvalSha(ctx, sha, []string{key}, cost, now).Int64()
				check(e)
				if v == 1 {
					r.granted += cost
					a.credit = cost
					a.until = now + 100000
				} else if mode == "cooldown" || mode == "retry" || cost > 1 {
					a.blocked = now - v
				}
			}
			if a.credit > 0 {
				a.credit--
				pass = true
			}
		}
		if pass {
			r.accepted++
			if !shadow.allow(now) {
				r.excess++
			}
		}
		if !pass && ideal {
			r.miss++
		}
		if pass && !ideal {
			r.extra++
		}
	}
	return r
}
func hybrid() {
	// Inject identical logical arrivals. Do not expire a bucket on wall time during replay.
	src := "local now=tonumber(ARGV[2])\n" + strings.Replace(gcra, ",'PX',math.ceil((next-now)/1000)", "", 1)
	sha, e := rd.ScriptLoad(ctx, src).Result()
	check(e)
	fmt.Println("scene,mode,trace,requests,reference,accepted,redis_calls,granted,excess,miss,extra")
	for _, scene := range []string{"normal", "flood", "skew", "rotate", "sparse", "burst"} {
		for _, mode := range []string{"local", "redis", "hybrid", "cooldown", "retry", "lease5", "lease10"} {
			var rows [12]result
			var wg sync.WaitGroup
			for seed := range rows {
				wg.Add(1)
				go func() { defer wg.Done(); rows[seed] = replay(sha, mode, scene, seed) }()
			}
			wg.Wait()
			for i, r := range rows {
				if (mode == "redis" || mode == "retry") && (r.extra != 0 || r.miss != 0) {
					panic("reference mismatch")
				}
				fmt.Printf("%s,%s,%d,%d,%d,%d,%d,%d,%d,%d,%d\n", scene, mode, i, r.requests, r.reference, r.accepted, r.calls, r.granted, r.excess, r.miss, r.extra)
			}
		}
	}
}
