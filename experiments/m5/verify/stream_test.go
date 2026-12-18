package verify

import (
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// One generation of one logical partition. Every key includes its generation.
// The pending overlay contains the latest change per (user,video).
const stream = "likes:{3}:e1"
const pending = "pending:{3}:e1"
const tail = "tail:{3}:e1"

var appendEvent = redis.NewScript(`
local prev=redis.call('GET',KEYS[3])
if not prev then return redis.error_reply('missing initialized tail') end
local id=redis.call('XADD',KEYS[1],'*','prev',prev,'actor',ARGV[1],'liked',ARGV[2])
redis.call('SET',KEYS[3],id)
redis.call('HSET',KEYS[2],ARGV[1],id..':'..ARGV[2])
return id`)

// Delayed cleanup must leave a newer pending entry alone.
var clear = redis.NewScript(`
local value=redis.call('HGET',KEYS[1],ARGV[1])
if value==ARGV[2] then return redis.call('HDEL',KEYS[1],ARGV[1]) end
return 0`)

type fixture struct {
	db *pgxpool.Pool
	c  *redis.Client
}
type cursor struct {
	epoch, fence int64
	id           string
}

var stale = errors.New("fenced or checkpoint changed")
var gap = errors.New("missing predecessor or anchor")
var crash = errors.New("interrupted before commit")

func setup(t *testing.T) fixture {
	f := fixture{database(t), cache(t)}
	execSQL(f.db, `CREATE TABLE progress(partition int PRIMARY KEY,epoch bigint,fence bigint,committed text);
 INSERT INTO progress VALUES(3,1,0,'0-0');
 CREATE TABLE likes(actor bigint,video bigint,PRIMARY KEY(actor,video));
 CREATE TABLE stats(video bigint PRIMARY KEY,n bigint NOT NULL CHECK(n>=0));
 INSERT INTO stats VALUES(1,0)`)
	check(f.c.Set(ctx, tail, "0-0", 0).Err())
	return f
}
func (f fixture) put(actor int, liked string) string {
	id, e := appendEvent.Run(ctx, f.c, []string{stream, pending, tail}, actor, liked).Text()
	check(e)
	return id
}
func (f fixture) position(claim bool) cursor {
	q := "SELECT epoch,fence,committed FROM progress WHERE partition=3"
	if claim {
		q = "UPDATE progress SET fence=fence+1 WHERE partition=3 RETURNING epoch,fence,committed"
	}
	var p cursor
	check(f.db.QueryRow(ctx, q).Scan(&p.epoch, &p.fence, &p.id))
	return p
}
func after(a, b string) bool {
	split := func(id string) (uint64, uint64) {
		m, s, _ := strings.Cut(id, "-")
		x, e := strconv.ParseUint(m, 10, 64)
		check(e)
		y, e := strconv.ParseUint(s, 10, 64)
		check(e)
		return x, y
	}
	m, s := split(a)
	n, t := split(b)
	return m > n || m == n && s > t
}
func chain(id string, rows []redis.XMessage) error {
	for _, r := range rows {
		if r.Values["prev"] != id || !after(r.ID, id) {
			return gap
		}
		id = r.ID
	}
	return nil
}
func (f fixture) read(p cursor, n int64) ([]redis.XMessage, error) {
	rows, e := f.c.XRangeN(ctx, stream, p.id, "+", n+1).Result()
	if e != nil {
		return nil, e
	}
	if p.id != "0-0" {
		if len(rows) == 0 || rows[0].ID != p.id {
			return nil, gap
		}
		rows = rows[1:]
	}
	if len(rows) > int(n) {
		rows = rows[:n]
	}
	if e := chain(p.id, rows); e != nil {
		return nil, e
	}
	if len(rows) == 0 {
		// A concurrent append may force a harmless retry of an empty poll.
		last, err := f.c.Get(ctx, tail).Result()
		if err != nil || last != p.id {
			return nil, gap
		}
	}
	return rows, nil
}
func (f fixture) next(p cursor, n int64) []redis.XMessage { r, e := f.read(p, n); check(e); return r }

// Validate the entire prefix before merging. CAS and all data changes commit together.
func (f fixture) apply(p cursor, rows []redis.XMessage, abort bool) error {
	if len(rows) == 0 {
		return nil
	}
	if err := chain(p.id, rows); err != nil {
		return err
	}
	final := map[int64]bool{}
	for _, r := range rows {
		actor, e := strconv.ParseInt(fmt.Sprint(r.Values["actor"]), 10, 64)
		if e != nil || actor <= 0 {
			return errors.New("invalid actor")
		}
		switch r.Values["liked"] {
		case "1":
			final[actor] = true
		case "0":
			final[actor] = false
		default:
			return errors.New("invalid state")
		}
	}
	tx, e := f.db.Begin(ctx)
	check(e)
	defer tx.Rollback(ctx)
	tag, e := tx.Exec(ctx, `UPDATE progress SET committed=$1 WHERE partition=3 AND epoch=$2 AND fence=$3 AND committed=$4`, rows[len(rows)-1].ID, p.epoch, p.fence, p.id)
	check(e)
	if tag.RowsAffected() != 1 {
		return stale
	}
	// One video per fixture. Multiple streams writing to the same video must serialize
	// net changes or increment atomically. Each relationship belongs to one stream.
	delta := 0
	for actor, liked := range final {
		var exists bool
		check(tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM likes WHERE actor=$1 AND video=1)", actor).Scan(&exists))
		if exists == liked {
			continue
		}
		if liked {
			_, e = tx.Exec(ctx, "INSERT INTO likes VALUES ($1,1)", actor)
			delta++
		} else {
			_, e = tx.Exec(ctx, "DELETE FROM likes WHERE actor=$1 AND video=1", actor)
			delta--
		}
		check(e)
	}
	_, e = tx.Exec(ctx, "UPDATE stats SET n=n+$1 WHERE video=1", delta)
	check(e)
	if abort {
		return crash
	}
	return tx.Commit(ctx)
}
func (f fixture) state(t *testing.T, n int, id string) {
	t.Helper()
	var total, actual int
	check(f.db.QueryRow(ctx, "SELECT n,(SELECT COUNT(*) FROM likes) FROM stats WHERE video=1").Scan(&total, &actual))
	if total != n || actual != n || f.position(false).id != id {
		t.Fatalf("expected n=%d pos=%s got %d,%d,%v", n, id, total, actual, f.position(false))
	}
}

// Recovery starts from the retained prefix if a crash followed COMMIT.
// Use bounded chunks and keep the last committed message as an anchor.
func (f fixture) gc() {
	p := f.position(false)
	if p.id == "0-0" || p.epoch != 1 {
		return
	}
	for {
		rows, err := f.c.XRangeN(ctx, stream, "-", p.id, 32).Result()
		check(err)
		if len(rows) == 0 {
			return
		}
		for _, r := range rows {
			check(clear.Run(ctx, f.c, []string{pending}, r.Values["actor"], r.ID+":"+r.Values["liked"].(string)).Err())
		}
		hi := rows[len(rows)-1].ID
		check(f.c.XTrimMinID(ctx, stream, hi).Err())
		if hi == p.id || len(rows) < 2 {
			return
		}
	}
}
func require(t *testing.T, ok bool) {
	t.Helper()
	if !ok {
		t.Fatal("check failed")
	}
}
func TestCursor(t *testing.T) {
	f := setup(t)
	a := f.position(true)
	one := f.put(1, "1")
	m := f.next(a, 1)
	require(t, after("100-10", "100-9") && f.apply(a, m, true) == crash)
	f.state(t, 0, "0-0")
	b := f.position(true)
	require(t, f.apply(a, m, false) == stale)
	check(f.apply(b, m, false))
	f.state(t, 1, one)
	t.Log("rollback + takeover: old worker fenced even at same cursor")
	// Interrupt after SQL commit, before cleanup.
	two := f.put(1, "0")
	f.gc()
	require(t, f.c.HGet(ctx, pending, "1").Val() == two+":0")
	c := f.position(true)
	cancel := f.next(c, 1)
	check(f.apply(c, cancel, false))
	f.state(t, 0, two)
	require(t, f.apply(c, cancel, false) == stale)
	require(t, f.apply(a, m, false) == stale)
	require(t, f.apply(f.position(false), m, false) == gap)
	f.state(t, 0, two)
	t.Log("committed then interrupted, newer pending retained; physical delete survived replay")
	three := f.put(1, "1")
	d := f.position(false)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); f.gc() }()
	go func() { defer wg.Done(); check(f.apply(d, f.next(d, 1), false)) }()
	wg.Wait()
	f.gc()
	f.state(t, 1, three)
	require(t, f.c.XLen(ctx, stream).Val() == 1 && f.c.HLen(ctx, pending).Val() == 0)
	t.Log("re-like concurrent with cleanup; trimmed stream kept checkpoint anchor")
	e := f.position(true)
	f.put(2, "1")
	f.put(1, "0")
	last := f.put(3, "1")
	batch := f.next(e, 5)
	require(t, len(batch) == 3)
	require(t, f.apply(e, batch[1:], false) == gap)
	require(t, f.apply(e, []redis.XMessage{batch[0], batch[2]}, false) == gap)
	bad := append([]redis.XMessage(nil), batch...)
	bad[1].Values = map[string]any{"prev": batch[0].ID, "actor": "1", "liked": "?"}
	require(t, f.apply(e, bad, false) != nil)
	f.state(t, 1, three)
	// Two copies race with the same expected cursor: one transaction must win.
	out := make(chan error, 2)
	for range 2 {
		go func() { out <- f.apply(e, batch, false) }()
	}
	r, s := <-out, <-out
	require(t, (r == stale && s == nil) || (s == stale && r == nil))
	f.state(t, 2, last)
	t.Log("skips, interior holes and poison rejected; duplicate concurrent commits serialized")
	for i := 0; i < 100; i++ {
		last = f.put(1, strconv.Itoa(i%2))
	}
	p := f.position(false)
	check(f.apply(p, f.next(p, 100), false))
	f.gc()
	f.state(t, 3, last)
	require(t, f.c.XLen(ctx, stream).Val() == 1 && f.c.HLen(ctx, pending).Val() == 0)
	p = f.position(true)
	require(t, len(f.next(p, 10)) == 0)
	lost := f.put(1, "0")
	f.put(2, "0")
	check(f.c.XDel(ctx, stream, lost).Err())
	_, err := f.read(p, 10)
	require(t, err == gap)
	f.state(t, 3, last)
	check(f.c.XDel(ctx, stream, last).Err())
	_, err = f.read(p, 10)
	require(t, err == gap)
	t.Log("100 toggles + chunked trim + restart; true missing entry and missing anchor stopped progress")
}
func TestAck(t *testing.T) {
	f := setup(t)
	c := f.c
	check(c.XGroupCreateMkStream(ctx, stream, "worker", "0").Err())
	id := f.put(1, "1")
	read := func() []redis.XMessage {
		res, e := c.XReadGroup(ctx, &redis.XReadGroupArgs{Streams: []string{stream, ">"}, Group: "worker", Consumer: "old", Count: 1, Block: -1}).Result()
		check(e)
		return res[0].Messages
	}
	a := f.position(true)
	m := read()
	check(f.apply(a, m, false))
	b := f.position(true)
	claimed, _, err := c.XAutoClaim(ctx, &redis.XAutoClaimArgs{Stream: stream, Group: "worker", Consumer: "new", MinIdle: 0, Start: "0-0", Count: 1}).Result()
	check(err)
	require(t, len(claimed) == 1 && claimed[0].ID == id && b.id == id && f.apply(b, claimed, false) == gap)
	check(c.XAck(ctx, stream, "worker", id).Err())
	f.state(t, 1, id)
	id2 := f.put(1, "0")
	cancel := read()
	check(f.apply(b, cancel, false))
	check(c.XAck(ctx, stream, "worker", id2).Err())
	// Restart after ACK before pending cleanup.
	f.position(true)
	f.gc()
	f.state(t, 0, id2)
	require(t, c.XPending(ctx, stream, "worker").Val().Count == 0 && c.HLen(ctx, pending).Val() == 0)
	require(t, f.apply(a, m, false) == stale)
	t.Log("consumer group control: interrupted before and after ACK, XAUTOCLAIM replay safely acknowledged")
}
