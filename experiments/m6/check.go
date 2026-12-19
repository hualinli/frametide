package main

import (
	"fmt"

	"slices"
	"time"
)

const begin = `
if redis.call("EXISTS",KEYS[1])==1 then return 0 end
redis.call("ZADD",KEYS[1],0,"!"..ARGV[1])
redis.call("EXPIRE",KEYS[1],60)
return 1`
const finish = `
if not redis.call('ZSCORE',KEYS[1],'!'..ARGV[1]) then return 0 end
for i=2,#ARGV do redis.call('ZADD',KEYS[1],'NX',0,ARGV[i]) end
local extra=redis.call('ZCARD',KEYS[1])-501
if extra>0 then redis.call('ZREMRANGEBYRANK',KEYS[1],1,extra) end
redis.call('ZREM',KEYS[1],'!'..ARGV[1])
redis.call('ZADD',KEYS[1],0,'!')
redis.call('EXPIRE',KEYS[1],3600)
return 1`

func verify() {
	// Scope all mutations to a test viewer, previously unused private authors and IDs.
	const viewer = 97001
	const a, b, h = 98001, 98002, 98003
	key := "check:inbox"
	reset := func() {
		sql("DELETE FROM follows WHERE viewer=97001;DELETE FROM videos WHERE author BETWEEN 98001 AND 98003;DELETE FROM heads WHERE author BETWEEN 98001 AND 98003")
		must(rc.Del(ctx, key).Err())
	}
	reset()
	defer reset()
	sql("INSERT INTO heads VALUES(98003); INSERT INTO follows VALUES(97001,98001),(97001,98003)")
	create := func(i, author int) item {
		x := item{1800000000000000 + int64(i/4), 200000000000000000 + int64(i)}
		sql("INSERT INTO videos VALUES($1,$2,$3,true)", x.id, author, x.ts)
		return x
	}
	var newest item
	for i := 1; i <= 610; i++ {
		author := a
		if i%10 == 0 {
			author = h
		}
		newest = create(i, author)
	}
	post := func(v item) int64 {
		n, err := push.Run(ctx, rc, []string{key}, v.member(), 500, "1").Int64()
		must(err)
		return n
	}
	start := func(gen string) {
		n, e := rc.Eval(ctx, begin, []string{key}, gen).Int()
		must(e)
		assert(n == 1, "unexpected existing")
	}
	complete := func(gen string, rows []item) bool {
		args := []any{gen}
		for _, x := range rows {
			args = append(args, x.member())
		}
		n, e := rc.Eval(ctx, finish, []string{key}, args...).Int()
		must(e)
		return n == 1
	}
	snapshot := func() []item {
		return query(`SELECT ts,id FROM videos JOIN follows ON videos.author=follows.author WHERE viewer=$1 AND visible AND NOT EXISTS (SELECT FROM heads WHERE author=videos.author) ORDER BY ts DESC,id DESC LIMIT 500`, viewer)
	}
	pull := func(c item) []item { return page("lateral", viewer, c, key) }
	hybridPage := func(c item) []item { return guarded(viewer, c, key) }
	equal := func() { assert(slices.Equal(hybridPage(top), pull(top)), "divergence") }
	assert(post(newest) == 0, "write resurrects cold key")
	equal()
	start("v1")
	old := snapshot()
	newest = create(611, a)
	assert(post(newest) == 1 && post(newest) == 0, "dedup")
	equal()
	assert(complete("v1", old), "warmup")
	assert(rc.ZCard(ctx, key).Val() == 501, "cap")
	equal()
	fmt.Println("PASS cold pull, no creation on push, delayed snapshot merged with live push, duplicate delivery, bounded length")
	cursor := top
	seen := map[int64]bool{}
	for range 32 {
		out := hybridPage(cursor)
		assert(slices.Equal(out, pull(cursor)), "paging mismatch")
		if len(out) == 0 {
			break
		}
		for _, v := range out {
			assert(!seen[v.id], "duplicate")
			seen[v.id] = true
		}
		cursor = out[len(out)-1]
	}
	assert(len(seen) == 611, "missing item")
	fmt.Println("PASS 611/611 across 31 pages, tied timestamps, inbox boundary fallback, zero duplicates")
	delayed := create(612, a)
	stale := hybridPage(top)
	assert(len(stale) == 20 && !slices.Equal(stale, pull(top)), "expected a demonstrated stale page")
	fmt.Println("COUNTEREXAMPLE delayed delivery: full 20 items yet latest item missing")
	post(delayed)
	equal()
	sql("UPDATE videos SET visible=false WHERE id=$1", delayed.id)
	equal()
	sql("UPDATE videos SET visible=true WHERE id=$1", delayed.id)
	equal()
	sql("DELETE FROM videos WHERE id=$1", delayed.id)
	post(delayed)
	equal()
	sql("DELETE FROM follows WHERE viewer=97001 AND author=98001")
	equal()
	sql("INSERT INTO follows VALUES(97001,98001)")
	newest = create(613, b)
	assert(post(newest) == 1, "fanout raced unfollow")
	equal()
	create(614, b)
	sql("INSERT INTO follows VALUES(97001,98002)")
	assert(!slices.Equal(hybridPage(top), pull(top)), "expected missing history")
	fmt.Println("PASS late stale candidate filtered after delete/unfollow, visibility recheck; new follow requires refill")
	must(rc.Del(ctx, key).Err())
	start("a")
	old = snapshot()
	must(rc.Del(ctx, key).Err())
	start("b")
	assert(!complete("a", old), "stale fill")
	assert(complete("b", snapshot()), "refill")
	equal()
	sql("INSERT INTO heads VALUES(98001)")
	create(615, a)
	equal()
	sql("DELETE FROM heads WHERE author=98001")
	assert(!slices.Equal(hybridPage(top), pull(top)), "expected reverse switch gap")
	must(rc.Del(ctx, key).Err())
	equal()
	fmt.Println("PASS stale generation rejected, push to pull overlap dedup; pull to push needs rebuild")
	start("c")
	assert(complete("c", snapshot()), "rebuild")
	x := create(616, b)
	sql("UPDATE videos SET visible=false WHERE id=$1", x.id)
	// Push first-public event even if now private. SQL filters it at read time.
	post(x)
	equal()
	sql("UPDATE videos SET visible=true WHERE id=$1", x.id)
	equal()
	must(rc.PExpire(ctx, key, time.Millisecond).Err())
	time.Sleep(10 * time.Millisecond)
	assert(rc.Exists(ctx, key).Val() == 0, "expiration did not occur")
	equal()
	fmt.Println("PASS private at delivery retains candidate, re-publication and expiration fallback")
}
