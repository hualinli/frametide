package integration

import (
	"errors"
	"frametide/internal/counter"
	"frametide/internal/counter/cache"
	"frametide/internal/interaction"
	"frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestLikeProjection(t *testing.T) {
	db := interactionDB(t)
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
	defer client.Close()
	for i := 0; i < 50 && client.Ping(ctx).Err() != nil; i++ {
		time.Sleep(100 * time.Millisecond)
	}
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
	original := uuid.New()
	if !set(11, true, original) || set(11, true, uuid.New()) {
		t.Fatal("idempotency")
	}
	before, e := online.Read(ctx, p)
	ok(t, e)
	old := p
	p = claim()
	if _, e = store.Apply(ctx, old, before); !errors.Is(e, interaction.ErrFenced) {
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
		if _, e = store.Apply(ctx, p, events); !errors.Is(e, interaction.ErrFenced) {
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
