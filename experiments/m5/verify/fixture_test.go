package verify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func token() string {
	var buf [16]byte
	_, e := rand.Read(buf[:])
	check(e)
	return hex.EncodeToString(buf[:])
}
func docker(args ...string) string {
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		panic(string(out))
	}
	return strings.TrimSpace(string(out))
}
func instance(t *testing.T, port string, args ...string) string {
	if os.Getenv("VERIFY") != "1" {
		t.Skip("set VERIFY=1 for disposable Docker instances")
	}
	cid := docker(append([]string{"run", "--rm", "-d", "-p", "127.0.0.1::" + port}, args...)...)
	t.Cleanup(func() { docker("stop", "-t", "3", cid) })
	return docker("port", cid, port+"/tcp")
}
func wait(t *testing.T, fn func() error) {
	for range 300 {
		if fn() == nil {
			return
		}
		time.Sleep(time.Millisecond * 100)
	}
	t.Fatal("startup timeout")
}
func database(t *testing.T) *pgxpool.Pool {
	pw := token()
	addr := instance(t, "5432", "-e", "POSTGRES_PASSWORD="+pw, "postgres:18.6")
	db, e := pgxpool.New(ctx, "postgres://postgres:"+pw+"@"+addr+"/postgres?sslmode=disable&pool_max_conns=36&application_name=bench")
	check(e)
	t.Cleanup(db.Close)
	wait(t, func() error { return db.Ping(ctx) })
	return db
}
func cache(t *testing.T) *redis.Client {
	pw := token()
	addr := instance(t, "6379", "redis:8.10.2-alpine", "redis-server", "--appendonly", "yes", "--requirepass", pw)
	c := redis.NewClient(&redis.Options{Addr: addr, Password: pw})
	t.Cleanup(func() { c.Close() })
	wait(t, func() error { return c.Ping(ctx).Err() })
	return c
}
