package integration

import (
	"encoding/binary"
	"errors"
	"fmt"
	"frametide/internal/counter"
	"frametide/internal/counter/cache"
	"frametide/internal/interaction"
	"frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func likeRedis(t *testing.T) *redis.Client {
	t.Helper()
	ctx := t.Context()
	secret := uuid.NewString()
	raw, err := exec.Command("docker", "run", "--rm", "-d", "-p", "127.0.0.1::6379", "redis:8.10.2-alpine", "redis-server", "--requirepass", secret).Output()
	ok(t, err)
	container := strings.TrimSpace(string(raw))
	t.Cleanup(func() {
		if err := exec.Command("docker", "stop", "-t", "3", container).Run(); err != nil {
			t.Error(err)
		}
	})
	addr, err := exec.Command("docker", "port", container, "6379/tcp").Output()
	ok(t, err)
	client := redis.NewClient(&redis.Options{Addr: strings.TrimSpace(string(addr)), Password: secret})
	t.Cleanup(func() { client.Close() })
	for i := 0; i < 50 && client.Ping(ctx).Err() != nil; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	return client
}
func TestLikeProjection(t *testing.T) {
	db := interactionDB(t)
	ctx := t.Context()
	client := likeRedis(t)
	store := postgres.New(db)
	online := state.State{Client: client}
	stats := cache.Cache{Client: client, DB: store}
	likes := interaction.Likes{DB: store, Online: online}
	claim := func() interaction.Progress {
		parts, err := store.Claim(ctx)
		ok(t, err)
		for _, p := range parts {
			if p.PartitionID == interaction.Partition(2) {
				ok(t, online.Init(ctx, p))
				return p
			}
		}
		t.Fatal("missing cursor")
		return interaction.Progress{}
	}
	p := claim()
	set := func(id int64, on bool, op uuid.UUID) bool {
		r, e := likes.Set(ctx, 2, id, on, op)
		ok(t, e)
		return r.Changed
	}
	ok(t, state.CheckOperationSupport(ctx, client))
	legacy := uuid.New()
	ok(t, client.Set(ctx, "ft:like:{2}:e1:2:revision:"+legacy.String(), "11:1", time.Minute).Err())
	if set(11, true, legacy) {
		t.Fatal("replayed pre-M10 operation")
	}
	key := uuid.New()
	if set(11, false, key) {
		t.Fatal("unexpected change")
	}
	conflicting := key
	conflicting[15] ^= 1
	if set(12, false, conflicting) {
		t.Fatal("same bucket collision")
	}
	bucket := fmt.Sprintf("ft:like:{2}:e1:ops:%d", binary.BigEndian.Uint64(key[:8])%2048)
	if n, e := client.HLen(ctx, bucket).Result(); e != nil || n != 2 {
		t.Fatal("operation bucket", n, e)
	}
	field := append(binary.BigEndian.AppendUint64(nil, 2), key[:]...)
	ttls, e := client.Do(ctx, "HPTTL", bucket, "FIELDS", 1, field).Int64Slice()
	ok(t, e)
	if len(ttls) != 1 || ttls[0] <= 0 || ttls[0] > 600000 {
		t.Fatal(ttls)
	}
	original := uuid.New()
	if !set(11, true, original) || set(11, true, uuid.New()) {
		t.Fatal("idempotency")
	}
	if set(11, false, key) {
		t.Fatal("no-op replay changed state")
	}
	before, e := online.Read(ctx, p)
	ok(t, e)
	old := p
	p = claim()
	if _, e = store.Apply(ctx, old, before); !errors.Is(e, interaction.ErrProgressConflict) {
		t.Fatal(e)
	}
	if !set(11, false, uuid.New()) || set(11, true, original) {
		t.Fatal("replayed")
	}
	set(12, true, uuid.New())
	set(13, true, uuid.New())
	page, e := likes.List(ctx, 2, interaction.Page{Limit: 10})
	ok(t, e)
	if len(page) != 2 {
		t.Fatal(page)
	}
	_, e = stats.Counts(ctx, []int64{11, 12, 13})
	ok(t, e)
	flush := func() []counter.Snapshot {
		events, e := online.Read(ctx, p)
		ok(t, e)
		if len(events) == 0 {
			t.Fatal("empty")
		}
		if len(events) > 1 {
			if _, e = store.Apply(ctx, p, events[1:]); !errors.Is(e, interaction.ErrGap) {
				t.Fatal(e)
			}
		}
		rows, e := store.Apply(ctx, p, events)
		ok(t, e)
		if _, e = store.Apply(ctx, p, events); !errors.Is(e, interaction.ErrProgressConflict) {
			t.Fatal("duplicate commit", e)
		}
		p.Committed = events[len(events)-1].ID
		ok(t, stats.Publish(ctx, rows))
		return rows
	}
	first := flush()
	set(12, false, uuid.New())
	ok(t, online.Cleanup(ctx, p))
	pending, e := online.Pending(ctx, 2)
	ok(t, e)
	if len(pending) != 1 || pending[12].On {
		t.Fatal(pending)
	}
	flush()
	ok(t, online.Cleanup(ctx, p))
	ok(t, stats.Publish(ctx, first))
	values, e := stats.Counts(ctx, []int64{11, 12, 13})
	ok(t, e)
	if values[11] != 0 || values[12] != 0 || values[13] != 1 {
		t.Fatal(values)
	}
	var n int64
	ok(t, db.Raw("SELECT received_likes FROM user_counts WHERE user_id=1").Scan(&n).Error)
	if n != 1 {
		t.Fatal(n)
	}
	ok(t, client.Del(ctx, "ft:like:{2}:e1:2:recent").Err())
	flags, e := likes.States(ctx, 2, []int64{11, 12, 13})
	ok(t, e)
	if !flags[13] || flags[12] {
		t.Fatal(flags)
	}
	// Clear a cached counter, simulate delayed publication, then force a cold read.
	ok(t, client.Del(ctx, "ft:likes:count:12").Err())
	ok(t, stats.Publish(ctx, first))
	if client.Exists(ctx, "ft:likes:count:12").Val() != 0 {
		t.Fatal("stale publisher created cold key")
	}
	values, e = stats.Counts(ctx, []int64{12})
	ok(t, e)
	if values[12] != 0 {
		t.Fatal("stale count", values)
	}
	if _, e = store.Apply(ctx, p, before); !errors.Is(e, interaction.ErrGap) {
		t.Fatal(e)
	}
}

func TestCommentProjection(t *testing.T) {
	db := interactionDB(t)
	ctx := t.Context()
	ddl, e := os.ReadFile("../db/migrations/000009_comments.up.sql")
	ok(t, e)
	ok(t, db.Exec(string(ddl)).Error)
	ok(t, db.Exec("INSERT INTO comments(id,video_id,author_id,request_id,body,likes,created_at) SELECT i,11,1,gen_random_uuid(),'text',0,now() FROM unnest(ARRAY[1,2,17]) i").Error)
	client := likeRedis(t)
	queue := state.State{Client: client, Kind: interaction.CommentLikes}
	store := postgres.NewComments(db)
	video := postgres.New(db)
	_, e = video.Claim(ctx)
	ok(t, e)
	v, e := video.Position(ctx, 1)
	ok(t, e)
	parts, e := store.Claim(ctx)
	ok(t, e)
	for _, p := range parts {
		ok(t, queue.Init(ctx, p))
	}
	old, e := store.Position(ctx, 1)
	ok(t, e)
	_, e = store.Claim(ctx)
	ok(t, e)
	current, e := video.Position(ctx, 1)
	ok(t, e)
	if v != current {
		t.Fatal("comment claim fenced video")
	}
	engine := interaction.Engine{DB: store, Online: queue}
	set := func(actor, id int64, on bool, key uuid.UUID) bool {
		t.Helper()
		res, e := engine.Set(ctx, actor, id, on, key)
		ok(t, e)
		return res.Changed
	}
	op := uuid.New()
	if !set(2, 1, true, op) || set(2, 1, true, op) {
		t.Fatal("duplicate")
	}
	if _, err := engine.Set(ctx, 2, 17, true, op); err == nil {
		t.Fatal("same-partition key collision accepted")
	}
	// A stalled partition must not reject writes in another partition.
	ok(t, client.Del(ctx, "ft:comment-like:{2}:e1:tail").Err())
	if _, err := engine.Set(ctx, 2, 2, true, uuid.New()); err == nil {
		t.Fatal("missing tail accepted")
	}
	set(4, 17, true, uuid.New())
	part2, e := store.Position(ctx, 2)
	ok(t, e)
	ok(t, queue.Init(ctx, part2))
	set(2, 2, true, uuid.New())
	set(2, 17, true, uuid.New())
	set(3, 1, true, uuid.New())
	set(3, 1, false, uuid.New())
	values, e := engine.States(ctx, 2, []int64{1, 2, 17})
	ok(t, e)
	if !values[1] || !values[2] || !values[17] {
		t.Fatal(values)
	}
	events, e := queue.Read(ctx, old)
	ok(t, e)
	if _, e = store.Apply(ctx, old, events); !errors.Is(e, interaction.ErrProgressConflict) {
		t.Fatal(e)
	}
	p, e := store.Position(ctx, 1)
	ok(t, e)
	ok(t, db.Exec("UPDATE comments SET deleted_at=now() WHERE id=17").Error)
	set(2, 1, false, uuid.New())
	apply := func() {
		t.Helper()
		_, e := store.Apply(ctx, p, events)
		ok(t, e)
		if _, e = store.Apply(ctx, p, events); !errors.Is(e, interaction.ErrProgressConflict) {
			t.Fatal("duplicate batch", e)
		}
		p.Committed = events[len(events)-1].ID
		ok(t, queue.Cleanup(ctx, p))
	}
	apply()
	verify := func(want int) {
		t.Helper()
		var n, likes int
		ok(t, db.Raw("SELECT count(*) FROM comment_likes").Scan(&n).Error)
		ok(t, db.Raw("SELECT likes FROM comments WHERE id=1").Scan(&likes).Error)
		if n != want || likes != want {
			t.Fatal(n, likes, want)
		}
	}
	verify(1)
	values, e = engine.States(ctx, 2, []int64{1, 2})
	ok(t, e)
	if values[1] || !values[2] {
		t.Fatal("stale cleanup", values)
	}
	events, e = queue.Read(ctx, p)
	ok(t, e)
	apply()
	verify(0)
	p, e = store.Position(ctx, 2)
	ok(t, e)
	events, e = queue.Read(ctx, p)
	ok(t, e)
	ok(t, db.Exec("UPDATE comments SET deleted_at=now() WHERE id=2").Error)
	apply()
	verify(0)
}

// A trimmed recent entry is unknown after cleanup and must resolve through SQL.
func TestRecentBound(t *testing.T) {
	db := interactionDB(t)
	ctx := t.Context()
	client := likeRedis(t)
	ddl, err := os.ReadFile("../db/migrations/000009_comments.up.sql")
	ok(t, err)
	ok(t, db.Exec(string(ddl)).Error)
	ok(t, db.Exec(`INSERT INTO videos(id,author_id,title,description,status,visibility,moderation,version,created_at,updated_at,published_at,first_public_at)
 SELECT i,1,'test','','published','public','normal',1,now(),now(),now(),now() FROM generate_series(100,140)i`).Error)
	ok(t, db.Exec("INSERT INTO comments(id,video_id,author_id,request_id,body,likes,created_at) SELECT i,11,1,gen_random_uuid(),'text',0,now() FROM generate_series(2,162,16)i").Error)
	type backend interface {
		interaction.Projection
		interaction.Relations
	}
	for _, tc := range []struct {
		kind        interaction.Kind
		db          backend
		limit       int
		first, step int64
		key         string
	}{
		{interaction.VideoLikes, postgres.New(db), 32, 100, 1, "ft:like:{2}:e1:2:recent"},
		{interaction.CommentLikes, postgres.NewComments(db), 8, 2, 16, "ft:comment-like:{2}:e1:2:recent"},
	} {
		queue := state.State{Client: client, Kind: tc.kind}
		engine := interaction.Engine{DB: tc.db, Online: queue}
		_, err := tc.db.Claim(ctx)
		ok(t, err)
		p, err := tc.db.Position(ctx, 2)
		ok(t, err)
		ok(t, queue.Init(ctx, p))
		var ids []int64
		for i := 0; i <= tc.limit; i++ {
			id := tc.first + int64(i)*tc.step
			ids = append(ids, id)
			_, err := engine.Set(ctx, 2, id, true, uuid.New())
			ok(t, err)
		}
		if n, err := client.ZCard(ctx, tc.key).Result(); err != nil || n != int64(tc.limit) {
			t.Fatal(tc.kind, n, err)
		}
		events, err := queue.Read(ctx, p)
		ok(t, err)
		if len(events) != len(ids) {
			t.Fatal("lost pending event")
		}
		_, err = tc.db.Apply(ctx, p, events)
		ok(t, err)
		p.Committed = events[len(events)-1].ID
		ok(t, queue.Cleanup(ctx, p))
		cached, _, err := queue.States(ctx, 2, ids)
		ok(t, err)
		if len(cached) != tc.limit || cached[tc.first] {
			t.Fatal("trim order", cached)
		}
		all, err := engine.States(ctx, 2, ids)
		ok(t, err)
		for _, id := range ids {
			if !all[id] {
				t.Fatal("missing SQL fallback", id)
			}
		}
	}
}

func TestRevisionWindow(t *testing.T) {
	if os.Getenv("FT_TEST_UPLOADS") != "1" {
		t.Skip("set FT_TEST_UPLOADS=1 for disposable Redis")
	}
	ctx := t.Context()
	client := likeRedis(t)
	s := state.State{Client: client, Kind: interaction.CommentLikes}
	for _, p := range []int{1, 2} {
		ok(t, s.Init(ctx, interaction.Progress{PartitionID: p, Epoch: interaction.Epoch, Committed: "0-0"}))
	}
	ids := []int64{1, 2}
	const actor int64 = 129124918955606016
	_, batch, err := s.States(ctx, actor, ids)
	ok(t, err)
	_, absent, err := s.States(ctx, actor, ids[:1])
	ok(t, err)
	if valid, err := s.Current(ctx, actor, ids, batch); err != nil || !valid {
		t.Fatal(valid, err)
	}
	_, err = s.Mutate(ctx, actor, 1, true, false, absent, uuid.New())
	ok(t, err)
	if valid, err := s.Current(ctx, actor, ids, batch); err != nil || valid {
		t.Fatal("missed update", valid, err)
	}
	key := "rc{1}1" + string(binary.BigEndian.AppendUint64(nil, uint64(actor)))
	ttl, err := client.PTTL(ctx, key).Result()
	ok(t, err)
	if ttl <= 0 || ttl > time.Minute {
		t.Fatal("revision ttl", ttl)
	}
	// Simulate the missing -> written -> missing sequence without sleeping 60 seconds.
	ok(t, client.Del(ctx, key).Err())
	absent.DeadlineMS = 1
	batch.DeadlineMS = 1
	if valid, err := s.Current(ctx, actor, ids, batch); err != nil || valid {
		t.Fatal("expired read", valid, err)
	}
	op := uuid.New()
	if _, err = s.Mutate(ctx, actor, 1, false, true, absent, op); !errors.Is(err, interaction.ErrRetry) {
		t.Fatal("expired write", err)
	}
	values, fresh, err := s.States(ctx, actor, ids[:1])
	ok(t, err)
	if !values[1] {
		t.Fatal("lost pending state")
	}
	changed, err := s.Mutate(ctx, actor, 1, false, true, fresh, op)
	ok(t, err)
	if !changed {
		t.Fatal("failed CAS consumed the idempotency key")
	}
}

func TestPolicyFeedback(t *testing.T) {
	if os.Getenv("FT_TEST_UPLOADS") != "1" {
		t.Skip("set FT_TEST_UPLOADS=1 for disposable Redis")
	}
	ctx := t.Context()
	client := likeRedis(t)
	q := state.State{Client: client}
	p := interaction.Progress{PartitionID: 2, Epoch: 1, Fence: 10, Committed: "0-0"}
	ok(t, q.Init(ctx, p))
	write := func(id int64, on bool, op uuid.UUID) error {
		vals, obs, e := q.States(ctx, 2, []int64{id})
		ok(t, e)
		_, err := q.Mutate(ctx, 2, id, on, vals[id], obs, op)
		return err
	}
	send := func(seq int64, rate int) error {
		return q.PublishPolicy(ctx, []interaction.Feedback{{Progress: p, Seq: seq, Rate: rate}})
	}
	first := uuid.New()
	ok(t, write(11, true, first))
	ok(t, send(2, 0))
	ok(t, send(1, -1))
	ok(t, write(11, true, first))
	ok(t, write(11, true, uuid.New()))
	retry := uuid.New()
	if e := write(12, true, retry); e == nil {
		t.Fatal("paused queue accepted")
	}
	ok(t, send(3, 1))
	ok(t, write(12, true, retry))
	if e := write(13, true, uuid.New()); e == nil {
		t.Fatal("over budget")
	}
	events, e := q.Read(ctx, p)
	ok(t, e)
	if len(events) != 2 {
		t.Fatal(events)
	}
	samples, e := q.Measure(ctx, []interaction.Progress{p})
	ok(t, e)
	if samples[0].Backlog != 2 {
		t.Fatal(samples)
	}
	newer := p
	newer.Fence++
	ok(t, q.Init(ctx, newer))
	if e = send(4, 0); !errors.Is(e, interaction.ErrFenced) {
		t.Fatal("stale feedback", e)
	}
	if e = q.Init(ctx, p); !errors.Is(e, interaction.ErrFenced) {
		t.Fatal("stale install", e)
	}
	ok(t, write(13, true, uuid.New()))
	ok(t, client.HSet(ctx, "ft:like:{2}:e1:policy", "at", 0).Err())
	if e = write(14, true, uuid.New()); e == nil {
		t.Fatal("expired heartbeat")
	}
}
