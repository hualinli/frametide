package main

import (
	"fmt"
	"golang.org/x/time/rate"
	"runtime"
	"sync"
	"time"
)

type shard struct {
	sync.Mutex
	tb  map[int]*rate.Limiter
	tat map[int]int64
}

func local() {
	fmt.Println("round,mode,keys,requests,ops_sec,retained_bytes,allocated_bytes,gcs,allowed")
	for round := 1; round <= 3; round++ {
		for _, keys := range []int{1, 1024, 100000} {
			for i := range 3 {
				mode := []string{"syncmap", "sharded", "gcra"}[(i+round)%3]
				benchLocal(round, keys, mode)
			}
		}
	}
}
func benchLocal(round, keys int, mode string) {
	const n = 600000
	var a, b, c runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	var sm sync.Map
	var ss [64]shard
	for i := range ss {
		ss[i].tb = map[int]*rate.Limiter{}
		ss[i].tat = map[int]int64{}
	}
	var wg sync.WaitGroup
	var hits [16]int
	start := time.Now()
	for w := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < n/16; j++ {
				key := (j*7919 + w*307) % keys
				s := &ss[key%64]
				var lim *rate.Limiter
				switch mode {
				case "syncmap":
					v, ok := sm.Load(key)
					if !ok {
						v, _ = sm.LoadOrStore(key, rate.NewLimiter(100, 20))
					}
					lim = v.(*rate.Limiter)
				case "sharded":
					s.Lock()
					lim = s.tb[key]
					if lim == nil {
						lim = rate.NewLimiter(100, 20)
						s.tb[key] = lim
					}
					s.Unlock()
				case "gcra":
					s.Lock()
					now := time.Since(start).Nanoseconds()
					next := max(now, s.tat[key]) + 10000000
					if next <= now+200000000 {
						s.tat[key] = next
						hits[w]++
					}
					s.Unlock()
					continue
				}
				if lim.Allow() {
					hits[w]++
				}
			}
		}()
	}
	wg.Wait()
	dur := time.Since(start)
	runtime.ReadMemStats(&b)
	runtime.GC()
	runtime.ReadMemStats(&c)
	runtime.KeepAlive(&sm)
	runtime.KeepAlive(&ss)
	count := 0
	for _, v := range hits {
		count += v
	}
	fmt.Printf("%d,%s,%d,%d,%.0f,%d,%d,%d,%d\n", round, mode, keys, n, n/dur.Seconds(), int64(c.HeapAlloc)-int64(a.HeapAlloc), b.TotalAlloc-a.TotalAlloc, b.NumGC-a.NumGC, count)
}
