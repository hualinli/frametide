package inbox

import (
	"os"
	"testing"
	"time"

	"frametide/internal/feed"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestOrder(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Microsecond)
	a := feed.Position{At: at, ID: 9007199254740992}
	b := feed.Position{At: at, ID: a.ID + 1}
	r, e := decode(member(b))
	if e != nil || r.ID != b.ID || !r.At.Equal(at) || member(a) >= member(b) {
		t.Fatal(a, b, r, e)
	}
}
func TestRebuildAndPush(t *testing.T) {
	raw := os.Getenv("FT_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("requires test Redis")
	}
	opts, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	c := redis.NewClient(opts)
	defer c.Close()
	ctx := t.Context()
	cfg := feed.Defaults()
	cfg.Capacity = 3
	b := Boxes{Client: c, Config: cfg}
	u := int64(uuid.New().ID()) + 500000000000000000
	defer c.Del(ctx, key(u))
	fans := []feed.Fan{{ID: u}}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	at := time.Unix(1700000000, 0).UTC()
	pos := func(id int64) feed.Position { return feed.Position{ID: id, At: at} }
	must(b.Push(ctx, fans, pos(9)))
	if c.Exists(ctx, key(u)).Val() != 0 {
		t.Fatal("created absent key")
	}
	old, e := b.Begin(ctx, u)
	must(e)
	must(b.Invalidate(ctx, u))
	id, e := b.Begin(ctx, u)
	must(e)
	must(b.Push(ctx, fans, pos(5)))
	must(b.Finish(ctx, u, old, []feed.Position{pos(8)}))
	if _, ready, e := b.Read(ctx, u, feed.Position{}, 3); e != nil || ready {
		t.Fatal(ready, e)
	}
	must(b.Finish(ctx, u, id, []feed.Position{pos(2), pos(3), pos(4)}))
	must(b.Push(ctx, fans, pos(5)))
	rows, ready, e := b.Read(ctx, u, feed.Position{}, 10)
	must(e)
	if !ready || len(rows) != 3 || rows[0].ID != 5 || rows[2].ID != 3 {
		t.Fatal(rows, ready)
	}
	rows, _, e = b.Read(ctx, u, pos(5), 3)
	must(e)
	if len(rows) != 2 || rows[0].ID != 4 {
		t.Fatal(rows)
	}
}
