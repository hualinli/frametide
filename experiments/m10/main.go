// Run only via run.sh. All data lives in its disposable container.
package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"github.com/redis/go-redis/v9"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

var ctx = context.Background()
var db *redis.Client
var original string
var modes = []string{"current", "short", "userhash", "striped"}

func check(e error) {
	if e != nil {
		panic(e)
	}
}
func info(section, key string) int64 {
	s, e := db.Info(ctx, section).Result()
	check(e)
	for _, l := range strings.Split(s, "\r\n") {
		if v, ok := strings.CutPrefix(l, key+":"); ok {
			n, e := strconv.ParseInt(v, 10, 64)
			check(e)
			return n
		}
	}
	if key == "expired_subkeys" {
		return -1
	}
	panic(key)
}
func mem() int64 { return info("memory", "used_memory") - info("memory", "mem_not_counted_for_evict") }
func reset() {
	check(db.FlushDB(ctx).Err())
	for info("memory", "lazyfree_pending_objects") > 0 || info("persistence", "aof_rewrite_in_progress") > 0 {
		time.Sleep(50 * time.Millisecond)
	}
}
func pack(v uint64) string       { return string(binary.BigEndian.AppendUint64(nil, v)) }
func partition(id uint64) uint64 { return (id ^ id>>12 ^ id>>22 ^ id>>34 ^ id>>46 ^ id>>56) & 15 }
func script(mode string, ttl int) string {
	s := original
	if mode != "current" {
		s = strings.Replace(s, "local fingerprint=ARGV[3]..':'..ARGV[4]", "local fingerprint=ARGV[9]", 1)
	}
	if mode == "striped" || mode == "userhash" {
		s = strings.Replace(s, "'string','string'}", "'string','hash'}", 1)
		s = strings.Replace(s, "'GET',KEYS[6]", "'HGET',KEYS[6],ARGV[8]", 1)
		s = strings.ReplaceAll(s, "'SET',KEYS[6],fingerprint,'EX',600", "'HSETEX',KEYS[6],'EX',600,'FIELDS',1,ARGV[8],fingerprint")
	}
	return strings.ReplaceAll(s, "'EX',600", "'EX',"+strconv.Itoa(ttl))
}

type op struct {
	keys []string
	args []any
}

func makeOp(mode, kind string, u, t uint64, on, known int, rev, uuid string, buckets int) op {
	part := partition(u)
	prefix := "ft:like:"
	if kind == "comment" {
		part = partition(t)
		prefix = "ft:comment-like:"
	}
	slot := fmt.Sprintf("{%d}", part)
	k := prefix + slot + ":e1:"
	actor := strconv.FormatUint(u, 10)
	user := k + actor + ":"
	field := uuid
	tag := "v"
	if kind == "comment" {
		tag = "c"
	}
	id := tag + slot + "1"
	switch mode {
	case "current":
		id = user + "revision:" + fmt.Sprintf("%x-%x-%x-%x-%x", uuid[:4], uuid[4:6], uuid[6:8], uuid[8:10], uuid[10:])
	case "short":
		id += pack(u) + uuid
	case "userhash":
		id += pack(u)
	case "striped":
		id += pack(binary.BigEndian.Uint64([]byte(uuid)) % uint64(buckets))
		field = pack(u) + uuid
	}
	args := []any{rev, actor, strconv.FormatUint(t, 10), on, known, time.Now().UnixMicro(), kind}
	if mode != "current" {
		args = append(args, field, pack(t<<1|uint64(on)))
	}
	return op{[]string{k + "stream", k + "tail", user + "pending", user + "recent", user + "revision", id}, args}
}
func initTails() {
	for p := 0; p < 16; p++ {
		for _, k := range []string{"ft:like:", "ft:comment-like:"} {
			check(db.Set(ctx, fmt.Sprintf("%s{%d}:e1:tail", k, p), "0-0", 0).Err())
		}
	}
}
func verify() {
	reset()
	initTails()
	for i, m := range modes {
		sha, e := db.ScriptLoad(ctx, script(m, 2)).Result()
		check(e)
		actor := uint64(1<<60) + uint64(i)
		target := uint64(1<<63 - 1)
		call := func(t uint64, on, known int, key string, want int) {
			a := makeOp(m, "video", actor, t, on, known, "0-0", key, 32)
			rev, e := db.Get(ctx, a.keys[4]).Result()
			if e == nil {
				a.args[0] = rev
			}
			got, e := db.EvalSha(ctx, sha, a.keys, a.args...).Int()
			check(e)
			if got != want {
				panic(fmt.Sprint(m, got, want))
			}
		}
		a, b, c := "0123456789abcdef", "0123456789abcdeg", "0123456789abcdeh"
		call(target, 1, 0, a, 1)
		call(target, 1, 1, b, 0)
		call(target, 0, 1, c, 1)
		call(target, 1, 0, b, 0)
		call(target, 1, 0, a, 0)
		call(target-1, 1, 0, a, -2)
		call(target, 0, 0, a, -2)
		// A later field in the same bucket must neither extend nor inherit the older deadline.
		time.Sleep(time.Second)
		d := "0123456789abcdei"
		call(target, 0, 0, d, 0)
		call(target, 1, 0, a, 0)
		time.Sleep(1300 * time.Millisecond)
		call(target, 1, 0, d, -2)
		call(target, 1, 0, a, 1)
		fmt.Fprintln(os.Stderr, "PASS replay, no-op, conflict, expiry", m)
	}
}

const base = uint64(129124918955606016)

func bench(round, n, users, buckets int, mode, kind string) {
	reset()
	initTails()
	sha, e := db.ScriptLoad(ctx, script(mode, 600)).Result()
	check(e)
	rng := rand.New(rand.NewSource(int64(round)))
	changed := kind != "noop"
	rev := map[string]string{}
	var sample op
	var times []float64
	start := mem()
	total := 0.
	for lo := 0; lo < n; lo += 256 {
		pipe := db.Pipeline()
		var cmds []*redis.Cmd
		var keys []string
		for i := lo; i < min(n, lo+256); i++ {
			uuid := pack(rng.Uint64()) + pack(rng.Uint64())
			u := base + uint64(i%users)
			t := base + uint64(i) + 1
			name := "video"
			if kind == "comment" {
				name = kind
			}
			known := 1
			if changed {
				known = 0
			}
			a := makeOp(mode, name, u, t, 1, known, "0-0", uuid, buckets)
			if changed {
				if v := rev[a.keys[4]]; v != "" {
					a.args[0] = v
				}
			}
			if i == 0 {
				sample = a
			}
			cmds = append(cmds, pipe.EvalSha(ctx, sha, a.keys, a.args...))
			keys = append(keys, a.keys[4])
		}
		now := time.Now()
		_, e = pipe.Exec(ctx)
		if e != nil && strings.Contains(e.Error(), "OOM") {
			count, err := db.DBSize(ctx).Result()
			check(err)
			fmt.Printf("# OOM after %d completed pipeline writes, keys=%d, delta=%d bytes\n", lo, count, mem()-start)
			return
		}
		check(e)
		d := time.Since(now)
		total += d.Seconds()
		times = append(times, d.Seconds()*1000)
		for _, c := range cmds {
			v, e := c.Int()
			check(e)
			if v != intBool(changed) {
				panic(v)
			}
		}
		if changed {
			vals, e := db.MGet(ctx, keys...).Result()
			check(e)
			for j, k := range keys {
				rev[k] = vals[j].(string)
			}
		}
	}
	sort.Float64s(times)
	end := mem()
	enc, e := db.ObjectEncoding(ctx, sample.keys[5]).Result()
	check(e)
	count, e := db.DBSize(ctx).Result()
	check(e)
	// Attribute memory by removing one family at a time, with pipelines drained.
	var parts [5]int64
	if changed {
		before := end
		for i, pattern := range []string{"*:stream", "*:pending", "*:revision", "*:recent"} {
			var cursor uint64
			for {
				rows, next, e := db.Scan(ctx, cursor, pattern, 2048).Result()
				check(e)
				if len(rows) > 0 {
					check(db.Del(ctx, rows...).Err())
				}
				cursor = next
				if cursor == 0 {
					break
				}
			}
			after := mem()
			parts[i] = before - after
			before = after
		}
	}
	parts[4] = mem() - start
	fmt.Printf("%d,%s,%s,%d,%d,%d,%d,%s,%d,%.2f,%.0f,%.2f,%d,%d,%d,%d,%d\n", round, mode, kind, n, users, buckets, count, enc, end-start, float64(end-start)/float64(n), float64(n)/total, times[(95*len(times)-1)/100], parts[0], parts[1], parts[2], parts[3], parts[4])
}
func intBool(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Accelerated steady state: 6s TTL, 10k distinct no-op IDs/s for 18s.
func churn() {
	fmt.Println("mode,second,ops,elapsed_ms,bytes,keys,expired_fields,expired_keys")
	for _, mode := range []string{"current", "striped"} {
		reset()
		initTails()
		sha, e := db.ScriptLoad(ctx, script(mode, 6)).Result()
		check(e)
		rng := rand.New(rand.NewSource(11))
		fields := info("stats", "expired_subkeys")
		expired := info("stats", "expired_keys")
		baseline := mem()
		start := time.Now()
		n := 0
		for sec := 1; sec <= 27; sec++ {
			if sec <= 18 {
				for t := 0; t < 100; t++ {
					time.Sleep(time.Until(start.Add(time.Duration((sec-1)*100+t) * 10 * time.Millisecond)))
					pipe := db.Pipeline()
					for j := 0; j < 100; j++ {
						a := makeOp(mode, "video", base+uint64(n%6000), base+uint64(n), 1, 1, "0-0", pack(rng.Uint64())+pack(rng.Uint64()), 16)
						pipe.EvalSha(ctx, sha, a.keys, a.args...)
						n++
					}
					_, e := pipe.Exec(ctx)
					check(e)
				}
			}
			time.Sleep(time.Until(start.Add(time.Duration(sec) * time.Second)))
			keys, e := db.DBSize(ctx).Result()
			check(e)
			fmt.Printf("%s,%d,%d,%d,%d,%d,%d,%d\n", mode, sec, n, time.Since(start).Milliseconds(), mem()-baseline, keys, info("stats", "expired_subkeys")-fields, info("stats", "expired_keys")-expired)
		}
	}
}

func hot(full bool) {
	fmt.Println("round,hot_pct,buckets_per_partition,peak_partition_entries,hot_sample_encoding,bytes_per_op,redis_us_per_eval,pipeline_p95_ms,ops_per_exec_sec")
	n, rounds, cases, buckets := 375000, 3, []int{0, 90}, []int{128, 512, 2048}
	if full {
		n, rounds, cases, buckets = 6000000, 1, []int{90}, []int{2048}
	}
	for round := 1; round <= rounds; round++ {
		for _, hot := range cases {
			for i := range buckets {
				b := buckets[(round+i)%len(buckets)]
				reset()
				initTails()
				sha, e := db.ScriptLoad(ctx, script("striped", 600)).Result()
				check(e)
				check(db.ConfigResetStat(ctx).Err())
				rng := rand.New(rand.NewSource(int64(round)))
				var dist [16]int
				var sample string
				start := mem()
				total := 0.
				var times []float64
				for lo := 0; lo < n; lo += 256 {
					pipe := db.Pipeline()
					for j := lo; j < min(n, lo+256); j++ {
						t := base + uint64(j) + 1
						if rng.Intn(100) < hot {
							t = base
						}
						dist[partition(t)]++
						a := makeOp("striped", "comment", base+uint64(j), t, 1, 1, "0-0", pack(rng.Uint64())+pack(rng.Uint64()), b)
						if t == base || j == 0 {
							sample = a.keys[5]
						}
						pipe.EvalSha(ctx, sha, a.keys, a.args...)
					}
					now := time.Now()
					cmds, e := pipe.Exec(ctx)
					check(e)
					d := time.Since(now).Seconds()
					total += d
					times = append(times, 1000*d)
					for _, c := range cmds {
						if c.(*redis.Cmd).Val() != int64(0) {
							panic("unexpected mutation")
						}
					}
				}
				delta := mem() - start
				stats, e := db.Info(ctx, "commandstats").Result()
				check(e)
				var calls, usec int
				for _, l := range strings.Split(stats, "\n") {
					if strings.HasPrefix(l, "cmdstat_evalsha:") {
						_, e = fmt.Sscanf(l, "cmdstat_evalsha:calls=%d,usec=%d,", &calls, &usec)
						check(e)
					}
				}
				if calls != n {
					panic(stats)
				}
				enc, e := db.ObjectEncoding(ctx, sample).Result()
				check(e)
				sort.Float64s(times)
				sort.Ints(dist[:])
				fmt.Printf("%d,%d,%d,%d,%s,%.2f,%.3f,%.3f,%.0f\n", round, hot, b, dist[15], enc, float64(delta)/float64(n), float64(usec)/float64(n), times[len(times)*95/100], float64(n)/total)
			}
		}
	}
}
func main() {
	if os.Getenv("SECRET") == "" || len(os.Args) < 3 {
		panic("use run.sh")
	}
	db = redis.NewClient(&redis.Options{Addr: os.Args[1], Password: os.Getenv("SECRET"), ReadTimeout: 30 * time.Second})
	defer db.Close()
	if !strings.HasPrefix(os.Args[1], "127.0.0.1:") {
		panic("expected disposable loopback container")
	}
	size, err := db.DBSize(ctx).Result()
	check(err)
	if size != 0 {
		panic("expected empty benchmark instance")
	}
	src, e := os.ReadFile("baseline.lua")
	check(e)
	original = string(src)
	if os.Args[2] == "hot" || os.Args[2] == "hot-full" {
		hot(os.Args[2] == "hot-full")
		return
	}
	if os.Args[2] == "churn" {
		churn()
		return
	}
	if os.Args[2] == "verify" {
		verify()
		return
	}
	fmt.Println("round,mode,kind,n,users,buckets,keys,sample_encoding,bytes,bytes_per_op,ops_per_exec_sec,batch_p95_ms,stream,pending,revision,recent,residual")
	switch os.Args[2] {
	case "full":
		for _, kind := range []string{"video", "comment"} {
			for _, users := range []int{60000, 6000, 600} {
				for _, mode := range modes {
					bench(1, 60000, users, 16, mode, kind)
				}
			}
		}
		return
	case "density":
		for _, b := range []int{512, 128, 32, 16, 8, 4} {
			bench(1, 120000, 120000, b, "striped", "noop")
		}
		return
	case "baseline":
		bench(1, 6000000, 600000, 2048, "current", "noop")
		return
	case "scale":
		bench(1, 6000000, 600000, 2048, "striped", "noop")
		return
	case "noop":
	default:
		panic("expected verify/noop/full/density/scale/baseline/churn")
	}
	for round := 1; round <= 3; round++ {
		for _, users := range []int{120000, 12000, 1200} {
			for i := range modes {
				bench(round, 120000, users, 32, modes[(i+round)%4], "noop")
			}
		}
	}
}
