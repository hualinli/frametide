package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// Single-video fixture. Only events for the same user and video are compared.
// In this fixture all users share stream p00, with no stream resets.
type event struct {
	user int
	on   bool
	id   string
}
type snapshot struct{ count, version int64 }

func (s snapshot) String() string { return fmt.Sprintf("%020d:%d", s.version, s.count) }
func parts(id string) (uint64, uint64) {
	left, right, ok := strings.Cut(id, "-")
	if !ok {
		panic(id)
	}
	m, err := strconv.ParseUint(left, 10, 64)
	must(err)
	n, err := strconv.ParseUint(right, 10, 64)
	must(err)
	return m, n
}
func newer(a, b string) bool {
	if b == "" {
		return true
	}
	x, i := parts(a)
	y, j := parts(b)
	return x > y || x == y && i > j
}

type fixture struct {
	db *pgxpool.Pool
	c  *redis.Client
}

func (f fixture) current() snapshot {
	var s snapshot
	must(f.db.QueryRow(ctx, "SELECT n,ver FROM stats WHERE video=1").Scan(&s.count, &s.version))
	return s
}

// Lock one stats row per video per batch. Load the old relationship states after
// acquiring it (READ COMMITTED); compute net deltas in Go. The SQL loop below is
// a correctness oracle, not a throughput benchmark of batched persistence.
func (f fixture) apply(events []event, abort bool) snapshot {
	tx, err := f.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	must(err)
	defer tx.Rollback(ctx)
	var s snapshot
	must(tx.QueryRow(ctx, "SELECT n,ver FROM stats WHERE video=1 FOR UPDATE").Scan(&s.count, &s.version))
	last := map[int]event{}
	for _, e := range events {
		if newer(e.id, last[e.user].id) {
			last[e.user] = e
		}
	}
	changed := false
	for _, e := range last {
		var id string
		var liked bool
		err = tx.QueryRow(ctx, "SELECT id,liked FROM likes WHERE actor=$1 AND video=1", e.user).Scan(&id, &liked)
		if err != pgx.ErrNoRows {
			must(err)
		}
		if !newer(e.id, id) {
			continue
		}
		changed = true
		if liked != e.on {
			if e.on {
				s.count++
			} else {
				s.count--
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO likes(actor,video,id,liked) VALUES($1,1,$2,$3)
 ON CONFLICT(actor,video) DO UPDATE SET id=excluded.id,liked=excluded.liked`, e.user, e.id, e.on)
		must(err)
	}
	if abort {
		return s
	}
	if changed {
		s.version++
		_, err = tx.Exec(ctx, "UPDATE stats SET n=$1,ver=$2 WHERE video=1", s.count, s.version)
		must(err)
	}
	must(tx.Commit(ctx))
	return s
}

// A delayed publisher cannot initialize an evicted key. Invalidate an in-flight
// loader's token rather than putting a potentially old snapshot into its place.
var refresh = redis.NewScript(`
local old=redis.call('GET',KEYS[1])
if not old then return 0 end
if string.sub(old,1,1)=='?' then redis.call('DEL',KEYS[1]);return 0 end
if string.sub(old,1,20)>=string.sub(ARGV[1],1,20) then return 0 end
redis.call('SET',KEYS[1],ARGV[1],'PX',ARGV[2])
return 1`)
var fill = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
redis.call('SET',KEYS[1],ARGV[2],'PX',ARGV[3]);return 1`)

const key = "count:video:1"

func (f fixture) publish(s snapshot) bool {
	n, err := refresh.Run(ctx, f.c, []string{key}, s.String(), 30000).Int()
	must(err)
	return n == 1
}
func (f fixture) load(token string, ttl int, interrupt func()) bool {
	ok, err := f.c.SetNX(ctx, key, "?"+token, time.Second).Result()
	must(err)
	if !ok {
		return false
	}
	s := f.current()
	if interrupt != nil {
		interrupt()
	}
	n, err := fill.Run(ctx, f.c, []string{key}, "?"+token, s.String(), ttl).Int()
	must(err)
	return n == 1
}

func start(t *testing.T) fixture {
	t.Helper()
	if os.Getenv("TEST_LIKES") != "1" {
		t.Skip("TEST_LIKES=1 uses disposable Docker instances")
	}
	secret := make([]byte, 18)
	_, err := rand.Read(secret)
	must(err)
	pw := hex.EncodeToString(secret)
	startDB := func(port string, args ...string) string {
		cid := command(append([]string{"run", "--rm", "-d", "-p", "127.0.0.1::" + port}, args...)...)
		t.Cleanup(func() { command("stop", "-t", "3", cid) })
		return command("port", cid, port+"/tcp")
	}
	addr := startDB("5432", "-e", "POSTGRES_PASSWORD="+pw, "postgres:18.6")
	r := startDB("6379", "redis:8.10.2-alpine", "redis-server", "--appendonly", "yes", "--requirepass", pw)
	db, err := pgxpool.New(ctx, "postgres://postgres:"+pw+"@"+addr+"/postgres?sslmode=disable")
	must(err)
	c := redis.NewClient(&redis.Options{Addr: r, Password: pw})
	t.Cleanup(db.Close)
	t.Cleanup(func() { c.Close() })
	deadline := time.Now().Add(45 * time.Second)
	for db.Ping(ctx) != nil || c.Ping(ctx).Err() != nil {
		if time.Now().After(deadline) {
			t.Fatal("fixture timeout")
		}
		time.Sleep(100 * time.Millisecond)
	}
	_, err = db.Exec(ctx, `CREATE TABLE likes(actor bigint, video bigint, id text NOT NULL, liked boolean NOT NULL, PRIMARY KEY(actor,video));
 CREATE TABLE stats(video bigint PRIMARY KEY,n bigint NOT NULL CHECK(n>=0),ver bigint NOT NULL);
 INSERT INTO stats VALUES(1,0,0)`)
	must(err)
	return fixture{db, c}
}
func TestProjection(t *testing.T) {
	f := start(t)
	c := f.c
	check := func(ok bool, desc string) {
		t.Helper()
		if !ok {
			t.Fatal(desc)
		}
	}
	check(newer("1700000000000-10", "1700000000000-9"), "numeric order")
	const k = "like:{p00}:stream"
	must(c.XGroupCreateMkStream(ctx, k, "db", "0").Err())
	change = redis.NewScript(overlay)
	_, err := change.Load(ctx, c).Result()
	must(err)
	b := bench{c, "overlay", false}
	put := func(x int, op string) event {
		check(b.set(0, 0, x, op) == 1, "changed")
		streams, err := c.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "db", Consumer: "A", Streams: []string{k, ">"}, Count: 1, Block: time.Second}).Result()
		must(err)
		msg := streams[0].Messages[0]
		return event{1, msg.Values["liked"] == "1", msg.ID}
	}
	ack := func(e event) {
		// Redis transaction is local to this stream partition. Never clear a newer pending operation.
		_, err := c.Eval(ctx, `local v=redis.call('HGET',KEYS[1],ARGV[1])
 if v and string.sub(v,3)==ARGV[2] then redis.call('HDEL',KEYS[1],ARGV[1]) end
 return redis.call('XACK',KEYS[2],'db',ARGV[2])`, []string{prefix[0] + "pending:" + uid[0], k}, vid[0], e.id).Result()
		must(err)
	}
	cache := func() string { v, err := c.Get(ctx, key).Result(); must(err); return v }
	check(f.load("first", 30000, nil), "seed")
	a := put(1, "a")
	f.apply([]event{a}, true)
	check(f.current() == (snapshot{}), "rollback")
	s1 := f.apply([]event{a}, false)
	check(s1 == (snapshot{1, 1}) && cache() == (snapshot{}).String(), "commit interrupted before cache")
	// Abandon consumer A and reclaim its pending entry without waiting.
	claimed, _, err := c.XAutoClaim(ctx, &redis.XAutoClaimArgs{Stream: k, Group: "db", Consumer: "B", MinIdle: 0, Start: "0-0", Count: 10}).Result()
	must(err)
	check(len(claimed) == 1 && claimed[0].ID == a.id, "claim")
	replay := f.apply([]event{a}, false)
	check(replay == s1 && f.publish(replay), "recover from committed snapshot")
	cancel := put(0, "b")
	ack(a)
	check(c.HGet(ctx, prefix[0]+"pending:"+uid[0], vid[0]).Val() == "0:"+cancel.id, "old ack cleared cancellation")
	check(b.set(0, 0, 1, "a") == -1, "old retry")
	s2 := f.apply([]event{cancel}, false)
	check(s2 == (snapshot{0, 2}) && f.publish(s2) && !f.publish(s1), "out-of-order cache")
	ack(cancel)
	t.Log("PASS rollback, commit/claim/replay, pending cancellation, delayed publish")
	c.Del(ctx, key)
	check(!f.publish(s1) && f.load("rebuild", 30000, nil) && cache() == s2.String(), "resurrection after cache eviction")
	c.Del(ctx, key)
	again := put(1, "c")
	var s3 snapshot
	check(!f.load("racing", 30000, func() { s3 = f.apply([]event{again}, false); f.publish(s3) }), "late fill overwrote snapshot")
	ack(again)
	check(f.load("retry", 250, nil) && cache() == s3.String(), "reload")
	// Simulate a dropped refresh and an ACK. Nothing retries; expiry repairs the read path.
	off := put(0, "d")
	s4 := f.apply([]event{off}, false)
	ack(off)
	check(cache() != s4.String(), "expected stale window")
	time.Sleep(350 * time.Millisecond)
	check(f.load("ttl", 30000, nil) && cache() == s4.String(), "TTL repair")
	check(c.XPending(ctx, k, "db").Val().Count == 0, "pending stream items")
	t.Log("PASS eviction, stale fill, lost refresh + TTL repair")
	x := put(1, "e")
	y := put(0, "f")
	s5 := f.apply([]event{y, x, y}, false)
	check(s5.count == 0 && f.apply([]event{x}, false) == s5, "cancel tombstone")
	ack(x)
	ack(y)
	// Synthetic events for multiple partitions; each actor's version belongs to that actor only.
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var batch []event
			for actor := 2; actor <= 65; actor++ {
				batch = append(batch, event{actor, i%2 == 1, fmt.Sprintf("1000-%d", i)})
			}
			s := f.apply(batch, false)
			f.publish(s)
		}()
	}
	wg.Wait()
	var actual int64
	must(f.db.QueryRow(ctx, "SELECT count(*) FROM likes WHERE liked").Scan(&actual))
	check(actual == 64 && f.current().count == actual && cache() == f.current().String(), "concurrent convergence")
	t.Log("PASS same batch cancellation, stale replay, 12 concurrent batches: SQL relations = SQL count = Redis count = 64")
}
