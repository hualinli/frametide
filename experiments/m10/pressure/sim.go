package main

import (
	"fmt"
	"math"
	"math/rand"
	"os"
)

const bound = 100000

type fifo struct {
	times   [bound]int
	head, n int
}

func (q *fifo) push(t, n int) {
	for range n {
		q.times[(q.head+q.n)%bound] = t
		q.n++
	}
}
func (q *fifo) pop(n int) int { n = min(n, q.n); q.n -= n; q.head = (q.head + n) % bound; return n }
func (q *fifo) age(t int) int {
	if q.n == 0 {
		return 0
	}
	return t - q.times[q.head]
}

// One aggregate GCRA budget. Units are 1/100 of a token, arrivals every 10 ms.
type budget struct{ debt, prev int }

func (b *budget) take(rate, ask int) int {
	b.debt = max(0, b.debt-b.prev)
	if rate < 0 {
		b.debt = 0
		b.prev = 0
		return ask
	}
	if rate == 0 {
		b.prev = 0
		return 0
	}
	b.prev = rate
	got := min(ask, max(0, (max(1, rate/10)*100-b.debt)/100))
	b.debt += got * 100
	return got
}

type series struct {
	rate, got, done, load, cap, age, q int
	mode                               string
}

func replay(kind, name string, period, seed, end int, trace *os.File) {
	rng := rand.New(rand.NewSource(int64(seed)))
	c := newControl(kind)
	var q fifo
	var b budget
	var data []series
	var credit, loadCredit int
	for t := 0; t < end+35000; t += period {
		cap, load := 5000, 4000
		stress := t >= 5000 && t < end
		switch name {
		case "step":
			if stress {
				cap = 1000
			}
		case "spike":
			load = 500
			cap = 2500
			if stress {
				load = 5000
			}
		case "jitter":
			if stress {
				cap = 2200 + rng.Intn(2401)
			}
		case "repeat":
			if stress && ((t-5000)/5000)%2 == 0 {
				cap = 1000
			}
		case "stop":
			if t >= 25000 && t < end {
				cap = 0
			}
		case "idle":
			if t < 5000 {
				load = 100
			}
		case "healthy":
			load = 1200
		case "both":
			if stress {
				cap = 2000
				load = 3000
			}
		}
		if cap > 0 && name != "jitter" && name != "healthy" {
			cap = cap * (97 + rng.Intn(7)) / 100
		}
		row := series{cap: cap, rate: int(c.rate), mode: c.mode}
		busy := 0
		for x := 0; x < period; x += 10 {
			loadCredit += load
			ask := loadCredit / 100
			loadCredit %= 100
			row.load += ask
			got := b.take(row.rate, min(ask, bound-q.n))
			q.push(t+x, got)
			row.got += got
			if x%50 == 40 {
				credit += cap
				quota := credit / 20
				credit %= 20
				n := q.pop(quota)
				row.done += n
				if n == quota && n > 0 {
					busy++
				}
			}
		}
		row.age = q.age(t + period)
		row.q = q.n
		c.observe(sample{float64(period) / 1000, float64(row.age) / 1000, row.load, row.got, row.done, q.n, busy*50*10 >= 9*period, cap == 0})
		data = append(data, row)
		if trace != nil && period == 500 && seed == 1 {
			fmt.Fprintf(trace, "%s,%s,%d,%s,%d,%d,%d,%d,%d,%d,%d\n", name, kind, t+period, row.mode, row.rate, row.cap, row.load, row.got, row.done, row.q, row.age)
		}
	}
	peak, age, sw, flip, dir, sum, done, requested, committed := 0, 0, 0, 0, 0, 0, 0, 0, 0
	rec, drain := -1, -1
	tv := 0.
	stable, low := 0, 0
	prev := -1
	var last string
	delivered, accepted := 0, 0
	for i, r := range data {
		t := i * period
		peak = max(peak, r.q)
		age = max(age, r.age)
		accepted += r.got
		committed += r.done
		if committed+r.q != accepted || r.q > bound {
			panic("invalid FIFO accounting")
		}
		if t >= 5000 && t < end {
			sum += r.got
			requested += r.load
			done += r.done
			if last != "" && r.mode != last {
				sw++
			}
			last = r.mode
			if prev >= 0 {
				d := r.got - prev
				tv += math.Abs(float64(d))
				if abs(d)*10 >= max(1, prev) && d != 0 {
					sign := 1
					if d < 0 {
						sign = -1
					}
					if dir*sign < 0 {
						flip++
					}
					dir = sign
				}
			}
			prev = r.got
		}
		if t >= end {
			if t < end+10000 {
				delivered += r.got
			}
			if r.age <= 100 {
				low += period
			} else {
				low = 0
			}
			if r.age <= 100 && r.got*100 >= 95*r.load {
				stable += period
			} else {
				stable = 0
			}
			if drain < 0 && low >= 1000 {
				drain = t + period - 1000 - end
			}
			if rec < 0 && stable >= 5000 {
				rec = t + period - 5000 - end
			}
		}
	}
	fmt.Printf("%s,%s,%d,%d,%d,%d,%d,%d,%d,%d,%d,%.3f,%d,%d,%d", name, kind, period, seed, requested, sum, done, peak, age, sw, flip, tv/float64(max(1, sum)), drain, rec, delivered)
	if trace == nil {
		fmt.Printf(",%d", end-5000)
	}
	fmt.Println()
}
func abs(x int) int { return max(x, -x) }
func sim() {
	f, e := os.Create("trace.csv")
	check(e)
	defer f.Close()
	fmt.Fprintln(f, "scenario,kind,end_ms,mode,rate,capacity,offered,accepted,committed,backlog,age_ms")
	fmt.Println("scenario,kind,period_ms,seed,offered,accepted,committed,peak,age_ms,switches,reversals,tv,drain_ms,recovery_ms,first10s")
	for _, name := range []string{"step", "spike", "jitter", "repeat", "stop", "idle", "healthy", "both"} {
		for _, period := range []int{250, 500, 1000} {
			for seed := 1; seed <= 12; seed++ {
				for _, kind := range []string{"A", "B", "C", "D", "C+", "D-", "fast"} {
					replay(kind, name, period, seed, 35000, f)
				}
			}
		}
	}
}
func sweep() {
	fmt.Println("scenario,kind,period_ms,seed,offered,accepted,committed,peak,age_ms,switches,reversals,tv,drain_ms,recovery_ms,first10s,duration_ms")
	for end := 20000; end < 50000; end += 500 {
		for seed := 1; seed <= 6; seed++ {
			for _, kind := range []string{"C", "D", "fast"} {
				replay(kind, "step", 500, seed, end, nil)
			}
		}
	}
}
