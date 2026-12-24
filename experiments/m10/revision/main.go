// Runs only against the disposable Redis created by run.sh.
package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"github.com/redis/go-redis/v9"
	"math/rand"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var ctx = context.Background()
var db *redis.Client

const base = uint64(129124918955606016)
const n = 131072
const batch = 256

type model struct {
	name    string
	buckets uint64
}

var models = []model{{"current", 0}, {"short", 0}, {"hash64", 128}, {"hash256", 32}, {"hash1024", 8}}

func check(e error) {
	if e != nil {
		panic(e)
	}
}
func pack(n uint64) string { return string(binary.BigEndian.AppendUint64(nil, n)) }
func mix(u uint64) uint64 {
	u ^= u >> 30
	u *= 0xbf58476d1ce4e5b9
	u ^= u >> 27
	u *= 0x94d049bb133111eb
	return u ^ (u >> 31)
}
func (m model) key(user uint64, p int, kind string) string {
	slot := fmt.Sprintf("{%d}", p)
	if m.name == "current" {
		prefix := "ft:like:"
		if kind == "c" {
			prefix = "ft:comment-like:"
		}
		return fmt.Sprintf("%s%s:e1:%d:revision", prefix, slot, user)
	}
	if m.buckets == 0 {
		return "r" + kind + slot + "1" + pack(user)
	}
	return "h" + kind + slot + "1" + pack(mix(user)%m.buckets)
}

const plain = `if (redis.call('GET',KEYS[1]) or '0-0')~=ARGV[1] then return -1 end
redis.call('SET',KEYS[1],ARGV[2],'PX',ARGV[3])
return 1`
const hash = `if (redis.call('HGET',KEYS[1],ARGV[4]) or '0-0')~=ARGV[1] then return -1 end
redis.call('HSETEX',KEYS[1],'PX',ARGV[3],'FIELDS',1,ARGV[4],ARGV[2])
return 1`

func (m model) load() string {
	s := plain
	if m.buckets > 0 {
		s = hash
	}
	sha, e := db.ScriptLoad(ctx, s).Result()
	check(e)
	return sha
}
func (m model) cas(pipe redis.Cmdable, sha string, u uint64, p int, k, old, next string, ttl int) *redis.Cmd {
	return pipe.EvalSha(ctx, sha, []string{m.key(u, p, k)}, old, next, ttl, pack(u))
}
func reset() { check(db.FlushDB(ctx).Err()); check(db.ConfigResetStat(ctx).Err()) }
func stat(key string) int64 {
	s, e := db.Info(ctx, "memory").Result()
	check(e)
	for _, l := range strings.Split(s, "\n") {
		var b int64
		if _, e := fmt.Sscanf(l, key+":%d", &b); e == nil {
			return b
		}
	}
	panic(key)
}
func mem() int64 { return stat("used_memory") - stat("mem_not_counted_for_evict") }
func cost(cmd string) float64 {
	s, e := db.Info(ctx, "commandstats").Result()
	check(e)
	for _, l := range strings.Split(s, "\n") {
		var calls, us int64
		if _, e := fmt.Sscanf(l, "cmdstat_"+cmd+":calls=%d,usec=%d,", &calls, &us); e == nil {
			return float64(us) / float64(calls)
		}
	}
	panic(cmd)
}
func position(i int, kind string) (uint64, int) {
	if kind == "c" {
		return base + uint64(i/16), i % 16
	}
	u := base + uint64(i)
	return u, int((u ^ u>>12 ^ u>>22 ^ u>>34 ^ u>>46 ^ u>>56) & 15)
}

const rev = "1800000000000-12"
const next = "1800000000000-13"

func (m model) write(kind, old, val string) float64 {
	check(db.ConfigResetStat(ctx).Err())
	sha := m.load()
	for i := 0; i < n; i += batch {
		pipe := db.Pipeline()
		for j := i; j < i+batch; j++ {
			u, p := position(j, kind)
			m.cas(pipe, sha, u, p, kind, old, val, 86400000)
		}
		cmds, e := pipe.Exec(ctx)
		check(e)
		for _, c := range cmds {
			if c.(*redis.Cmd).Val() != int64(1) {
				panic("CAS")
			}
		}
	}
	return cost("evalsha")
}
func (m model) read(kind string, fan int, seed int) (float64, float64, float64) {
	const requests = 4096
	check(db.ConfigResetStat(ctx).Err())
	elapsed := make([]int64, requests)
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < 16; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(seed*100 + w)))
			for i := w; i < requests; i += 16 {
				u, p := position(rng.Intn(n), kind)
				keys := make([]string, fan)
				for j := range keys {
					keys[j] = m.key(u, (p+j)%16, kind)
				}
				t := time.Now()
				if m.buckets == 0 {
					vals, e := db.MGet(ctx, keys...).Result()
					check(e)
					for _, v := range vals {
						if v != next {
							panic("mget")
						}
					}
				} else {
					rows, e := db.Pipelined(ctx, func(pipe redis.Pipeliner) error {
						for _, key := range keys {
							pipe.HGet(ctx, key, pack(u))
						}
						return nil
					})
					check(e)
					for _, v := range rows {
						if v.(*redis.StringCmd).Val() != next {
							panic("hget")
						}
					}
				}
				elapsed[i] = time.Since(t).Microseconds()
			}
		}()
	}
	wg.Wait()
	d := time.Since(start).Seconds()
	sort.Slice(elapsed, func(i, j int) bool { return elapsed[i] < elapsed[j] })
	cmd := "mget"
	if m.buckets > 0 {
		cmd = "hget"
	}
	us := cost(cmd)
	if m.buckets > 0 {
		us *= float64(fan)
	}
	return us, float64(elapsed[requests*95/100]) / 1000, requests / d
}
func compare() {
	fmt.Println("round,kind,mode,entries,keys,encoding,bytes_per_rev,create_us,update_us,fanout,read_us,p95_ms,reads_sec")
	for r := 1; r <= 3; r++ {
		for _, kind := range []string{"v", "c"} {
			for i := range models {
				m := models[(r*2+i)%len(models)]
				reset()
				start := mem()
				create := m.write(kind, "0-0", rev)
				update := m.write(kind, rev, next)
				used := mem() - start
				count, e := db.DBSize(ctx).Result()
				check(e)
				u, p := position(0, kind)
				enc, e := db.ObjectEncoding(ctx, m.key(u, p, kind)).Result()
				check(e)
				fan := 1
				if kind == "c" {
					fan = 12
				}
				cpu, p95, qps := m.read(kind, fan, r)
				fmt.Printf("%d,%s,%s,%d,%d,%s,%.2f,%.3f,%.3f,%d,%.3f,%.3f,%.0f\n", r, kind, m.name, n, count, enc, float64(used)/n, create, update, fan, cpu, p95, qps)
			}
		}
	}
}

// Build the exact live set at a simulated day boundary, then measure its Redis allocation.
// This measures logical retention, not the speed of active expiry.
func live() {
	fmt.Println("kind,mode,ttl_s,users,rate,live,keys,bytes,bytes_per_rev")
	const users = 50000
	for _, kind := range []string{"v", "c"} {
		rng := rand.New(rand.NewSource(42))
		last := make([]int, users*16)
		for sec := 1; sec <= 86400; sec++ {
			for i := 0; i < 100; i++ {
				u := rng.Intn(users)
				_, p := position(u, "v")
				if kind == "c" {
					p = rng.Intn(16)
				}
				last[u*16+p] = sec
			}
		}
		for _, ttl := range []int{60, 600, 86400} {
			for _, m := range []model{models[0], models[1], {"hash1024b", 1024}} {
				reset()
				sha := m.load()
				start := mem()
				total := 0
				pipe := db.Pipeline()
				drain := func() {
					cmds, e := pipe.Exec(ctx)
					check(e)
					for _, c := range cmds {
						if c.(*redis.Cmd).Val() != int64(1) {
							panic("duplicate")
						}
					}
				}
				for id, t := range last {
					if t <= 86400-ttl {
						continue
					}
					m.cas(pipe, sha, base+uint64(id/16), id%16, kind, "0-0", rev, ttl*1000)
					total++
					if total%256 == 0 {
						drain()
					}
				}
				drain()
				used := mem() - start
				count, e := db.DBSize(ctx).Result()
				check(e)
				fmt.Printf("%s,%s,%d,%d,100,%d,%d,%d,%.2f\n", kind, m.name, ttl, users, total, count, used, float64(used)/float64(total))
			}
		}
	}
}
func verify() {
	for _, m := range models {
		reset()
		sha := m.load()
		const u = base
		a := m.key(u, 3, "c")
		other := u + 1
		if m.buckets > 0 {
			for m.key(other, 3, "c") != a {
				other++
			}
		}
		invoke := func(actor uint64, old, val string, ttl int) int {
			v, e := m.cas(db, sha, actor, 3, "c", old, val, ttl).Int()
			check(e)
			return v
		}
		var won atomic.Int64
		var wg sync.WaitGroup
		for range 32 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if invoke(u, "0-0", rev, 30000) == 1 {
					won.Add(1)
				}
			}()
		}
		wg.Wait()
		if won.Load() != 1 || invoke(u, "0-0", next, 30000) != -1 {
			panic("race")
		}
		if invoke(u, rev, next, 400) != 1 || invoke(other, "0-0", rev, 30000) != 1 {
			panic("refresh")
		}
		time.Sleep(650 * time.Millisecond)
		if invoke(u, next, rev, 30000) != -1 || invoke(other, rev, next, 30000) != 1 {
			panic("expiry isolation")
		}
		// Force an ABA: a paused request observed absence before an intervening update expired.
		if invoke(u, "0-0", rev, 400) != 1 {
			panic("expected ABA demonstration")
		}
		time.Sleep(650 * time.Millisecond)
		// Reject the same stale observation in Redis even after a caller-side pause.
		guarded := "local t=redis.call('TIME'); if tonumber(t[1])*1000+math.floor(tonumber(t[2])/1000)>=tonumber(ARGV[5]) then return -2 end; "
		src := plain
		if m.buckets > 0 {
			src = hash
		}
		now, e := db.Time(ctx).Result()
		check(e)
		guard := func(deadline int64) int {
			x, e := db.Eval(ctx, guarded+src, []string{a}, "0-0", next, 30000, pack(u), deadline).Int()
			check(e)
			return x
		}
		if guard(now.UnixMilli()-1) != -2 || guard(now.UnixMilli()+5000) != 1 {
			panic("deadline guard")
		}
		fmt.Println(m.name, "one winner; expiry isolated; unguarded ABA reproduced; stale deadline rejected")
	}
}

// Accelerated churn: unique user/partition pairs put the most pressure on TTL.
func churn() {
	fmt.Println("strategy,sec,elapsed_ms,writes,keys,bytes")
	for _, m := range []model{models[1], {"hash1024b", 1024}} {
		reset()
		sha := m.load()
		start := mem()
		t := time.Now()
		i := 0
		for sec := 1; sec <= 26; sec++ {
			if sec <= 18 {
				for tick := 0; tick < 100; tick++ {
					time.Sleep(time.Until(t.Add(time.Duration((sec-1)*100+tick) * 10 * time.Millisecond)))
					pipe := db.Pipeline()
					for j := 0; j < 100; j++ {
						m.cas(pipe, sha, base+uint64(i), i%16, "c", "0-0", rev, 6000)
						i++
					}
					rows, e := pipe.Exec(ctx)
					check(e)
					for _, row := range rows {
						if row.(*redis.Cmd).Val() != int64(1) {
							panic("lost write")
						}
					}
				}
			}
			time.Sleep(time.Until(t.Add(time.Duration(sec) * time.Second)))
			count, e := db.DBSize(ctx).Result()
			check(e)
			fmt.Printf("%s,%d,%d,%d,%d,%d\n", m.name, sec, time.Since(t).Milliseconds(), i, count, mem()-start)
		}
	}
}

func main() {
	if len(os.Args) != 3 || !strings.HasPrefix(os.Args[1], "127.0.0.1:") || os.Getenv("SECRET") == "" {
		panic("use run.sh")
	}
	db = redis.NewClient(&redis.Options{Addr: os.Args[1], Password: os.Getenv("SECRET"), ReadTimeout: 15 * time.Second})
	defer db.Close()
	size, e := db.DBSize(ctx).Result()
	check(e)
	if size != 0 {
		panic("nonempty instance")
	}
	switch os.Args[2] {
	case "churn":
		churn()
	case "live":
		live()
	case "verify":
		verify()
	case "compare":
		compare()
	default:
		panic("unknown experiment")
	}
}
