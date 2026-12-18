// Command bench-likes compares three Redis placement strategies on disposable
// instances. Never connects to the application's Redis.
package main

import (
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	buckets     = 16
	users       = 8192
	videos      = 4096
	concurrency = 32
	writes      = 73728

	baseID = int64(127351700116730000)
)

var ctx = context.Background()

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func command(args ...string) string {
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		panic(string(out) + err.Error())
	}
	return strings.TrimSpace(string(out))
}

// This experiment assumes complete resident relations with no evictions.
// KEYS: membership, versions, counts, pending stream, operation receipt.
var change *redis.Script

const original = `
if redis.call('EXISTS',KEYS[5])==1 then return -1 end
local n
if ARGV[1]=='user' then
 if ARGV[4]=='1' then n=redis.call('ZADD',KEYS[1],'NX',ARGV[5],ARGV[3])
 else n=redis.call('ZREM',KEYS[1],ARGV[3]) end
else
 if ARGV[4]=='1' then n=redis.call('SADD',KEYS[1],ARGV[2])
 else n=redis.call('SREM',KEYS[1],ARGV[2]) end
end
if n==1 then
 local ver=redis.call('HINCRBY',KEYS[2],ARGV[2]..':'..ARGV[3],1)
 redis.call('HINCRBY',KEYS[3],ARGV[3],ARGV[4]=='1' and 1 or -1)
 redis.call('XADD',KEYS[4],'*','user',ARGV[2],'video',ARGV[3],'liked',ARGV[4],'version',ver,'op',ARGV[6],'time',ARGV[5])
end
redis.call('SET',KEYS[5],1,'EX',600)
return n
`

var prefix [buckets]string
var uid [users]string
var vid [videos]string

func init() {
	for i := range prefix {
		prefix[i] = fmt.Sprintf("like:{p%02d}:", i)
	}
	for i := range uid {
		uid[i] = strconv.FormatInt(baseID+int64(i), 10)
	}
	for i := range vid {
		vid[i] = strconv.FormatInt(baseID+int64(users+i), 10)
	}
}
func hash(x uint64) uint64 {
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

type bench struct {
	c    *redis.Client
	mode string
	hot  bool
}

func (b bench) location(u, v int) (int, string) {
	p := int(hash(uint64(u)) % buckets)
	return p, prefix[p] + "user:" + uid[u]
}
func (b bench) set(u, v, liked int, op string) int {
	p, key := b.location(u, v)
	s := prefix[p]
	versionKey := s + "versions"
	if b.mode == "overlay" {
		versionKey = s + "pending:" + uid[u]
	}
	n, err := change.EvalSha(ctx, b.c, []string{key, versionKey, s + "counts", s + "stream", s + "op:" + op}, "user", uid[u], vid[v], liked, time.Now().UnixMilli(), op).Int()
	must(err)
	return n
}
func op(i int) string { return fmt.Sprintf("%032x", i) }
func (b bench) check() {
	_, err := change.Load(ctx, b.c).Result()
	must(err)
	if b.set(0, 0, 1, "a") != 1 || b.set(0, 0, 1, "b") != 0 || b.set(0, 0, 0, "c") != 1 || b.set(0, 0, 1, "a") != -1 {
		panic("duplicate operation")
	}
	p, k := b.location(0, 0)
	if b.c.Exists(ctx, k).Val() != 0 || b.c.XLen(ctx, prefix[p]+"stream").Val() != 2 {
		panic("wrong final state")
	}
}

// Nonoverlapping users per goroutine guarantee ordered actions on a pair.
// A hot user alternates likes and unlikes on video 0. Other users add distinct likes.
func (b bench) action(i int) (int, int, int) {
	u, round := i%users, i/users
	if b.hot && hash(uint64(u))%5 != 0 {
		return u, 0, 1 - round%2
	}
	return u, 1 + int((hash(uint64(u+1))+uint64(round))%(videos-1)), 1
}
func run(n int, fn func(int)) []string {
	samples := make([]time.Duration, n)
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < n; i += concurrency {
				t := time.Now()
				fn(i)
				samples[i] = time.Since(t)
			}
		}()
	}
	wg.Wait()
	qps := float64(n) / time.Since(start).Seconds()
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	return []string{fmt.Sprintf("%.0f", qps), fmt.Sprintf("%.3f", float64(samples[n/2])/1e6), fmt.Sprintf("%.3f", float64(samples[n*99/100])/1e6)}
}
func trial(round int, mode string, hot bool, out *csv.Writer) {
	cid := command("run", "--rm", "-d", "-p", "127.0.0.1::6379", "redis:8.10.2-alpine", "redis-server", "--appendonly", "yes", "--appendfsync", "everysec", "--auto-aof-rewrite-percentage", "0", "--save", "", "--maxmemory-policy", "noeviction")
	defer command("stop", "-t", "3", cid)
	addr := command("port", cid, "6379/tcp")
	c := redis.NewClient(&redis.Options{Addr: addr, PoolSize: concurrency, MaxRetries: -1, ReadTimeout: 5 * time.Second})
	defer c.Close()
	deadline := time.Now().Add(10 * time.Second)
	for c.Ping(ctx).Err() != nil {
		if time.Now().After(deadline) {
			panic("redis timeout")
		}
		time.Sleep(100 * time.Millisecond)
	}
	b := bench{c, mode, hot}
	script := original
	if mode != "sync" {
		script = strings.Replace(script, " redis.call('HINCRBY',KEYS[3],ARGV[3],ARGV[4]=='1' and 1 or -1)", "", 1)
	}
	if mode == "stream" {
		script = strings.Replace(script, " local ver=redis.call('HINCRBY',KEYS[2],ARGV[2]..':'..ARGV[3],1)", "", 1)
		script = strings.Replace(script, "'version',ver,", "", 1)
	}
	if mode == "overlay" {
		script = overlay
	}
	change = redis.NewScript(script)
	b.check()
	run(2048, func(i int) { must(c.Ping(ctx).Err()) })
	wr := run(writes, func(i int) {
		u, v, x := b.action(i)
		if b.set(u, v, x, op(i)) != 1 {
			panic("unexpected noop")
		}
	})
	var total int64
	for _, p := range prefix {
		n, e := c.XLen(ctx, p+"stream").Result()
		must(e)
		total += n
	}
	if total != writes+2 {
		panic("event count")
	}
	row := []string{strconv.Itoa(round), mode, strconv.FormatBool(hot)}
	row = append(row, wr...)
	must(out.Write(row))
	out.Flush()
	must(out.Error())
}
func main() {
	out := csv.NewWriter(os.Stdout)
	must(out.Write([]string{"round", "mode", "hot", "qps", "p50_ms", "p99_ms"}))
	modes := []string{"sync", "nocount", "stream", "overlay"}
	for round := range modes {
		for j := range modes {
			for _, hot := range []bool{false, true} {
				trial(round+1, modes[(j+round)%len(modes)], hot, out)
			}
		}
	}
}
