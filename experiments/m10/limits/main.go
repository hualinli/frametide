package main

import (
	"context"
	"fmt"
	"github.com/redis/go-redis/v9"
	"os"
	"sort"
	"strings"
	"time"
)

var ctx = context.Background()
var rd *redis.Client

func check(e error) {
	if e != nil {
		panic(e)
	}
}
func pct(a []int64, p int) float64 {
	if len(a) == 0 {
		return 0
	}
	sort.Slice(a, func(i, j int) bool { return a[i] < a[j] })
	return float64(a[(len(a)*p-1)/100]) / 1000
}
func out(name string, fn func()) {
	f, e := os.Create(name + ".csv")
	check(e)
	previous := os.Stdout
	os.Stdout = f
	fn()
	os.Stdout = previous
	check(f.Close())
	fmt.Fprintln(os.Stderr, name, "done")
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "local" {
		out("local", local)
		return
	}
	pass := os.Getenv("SECRET")
	if len(os.Args) != 5 || pass == "" || !strings.HasPrefix(os.Args[1], "127.0.0.1:") || !strings.HasPrefix(os.Args[2], "127.0.0.1:") {
		panic("use bash run.sh limits or overload")
	}
	rd = redis.NewClient(&redis.Options{Addr: os.Args[1], Password: pass, ReadTimeout: 3 * time.Second, MaxRetries: -1})
	defer rd.Close()
	size, e := rd.DBSize(ctx).Result()
	check(e)
	if size != 0 {
		panic("expected disposable instance")
	}
	switch os.Args[4] {
	case "replay":
		out("hybrid", hybrid)
	case "limits":
		out("redis", redisBench)
		out("hybrid", hybrid)
	case "pace":
		out("pace", overload)
		out("realtime", realtime)
	case "extra":
		out("extra", func() { suite(true) })
	case "overload":
		out("overload", overload)
	default:
		panic("unknown suite")
	}
}
