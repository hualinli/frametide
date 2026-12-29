package integration

import (
	"encoding/json"
	"errors"
	"frametide/internal/outbox"
	outboxpg "frametide/internal/outbox/postgres"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"frametide/internal/apperr"
	"frametide/internal/comment"
	"frametide/internal/comment/postgres"
	"frametide/internal/interaction"
	ipg "frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"frametide/internal/platform/snowflake"
)

func TestDiscussion(t *testing.T) {
	db := interactionDB(t)
	ctx := t.Context()
	ddl, err := os.ReadFile("../db/migrations/000007_following.up.sql")
	ok(t, err)
	ok(t, db.Exec(string(ddl)).Error)
	delivery, readErr := os.ReadFile("../db/migrations/000011_delivery.up.sql")
	ok(t, readErr)
	ok(t, db.Exec(string(delivery)).Error)
	tr, readErr := os.ReadFile("../db/migrations/000012_trace.up.sql")
	ok(t, readErr)
	ok(t, db.Exec(string(tr)).Error)
	for _, ext := range []string{"up", "down", "up"} {
		sql, e := os.ReadFile("../db/migrations/000009_comments." + ext + ".sql")
		ok(t, e)
		ok(t, db.Exec(string(sql)).Error)
	}
	ids, e := snowflake.New(8)
	ok(t, e)
	store := postgres.New(db)
	svc := comment.Service{DB: store, IDs: ids}
	key := uuid.New()
	type result struct {
		id  int64
		err error
	}
	done := make(chan result, 10)
	for range 10 {
		go func() { id, e := svc.Create(ctx, 2, 11, 0, key, "hello"); done <- result{id, e} }()
	}
	var root int64
	for range 10 {
		r := <-done
		ok(t, r.err)
		if root != 0 && root != r.id {
			t.Fatal("duplicate")
		}
		root = r.id
	}
	if _, e = svc.Create(ctx, 2, 11, 0, key, "another"); !errors.Is(e, apperr.CommentConflict) {
		t.Fatal(e)
	}
	if _, e = svc.Create(ctx, 3, 12, root, uuid.New(), "bad"); !errors.Is(e, apperr.NotFound) {
		t.Fatal(e)
	}
	reply, e := svc.Create(ctx, 3, 11, root, uuid.New(), "one")
	ok(t, e)
	nested, e := svc.Create(ctx, 1, 11, reply, uuid.New(), "two")
	ok(t, e)
	second, e := svc.Create(ctx, 4, 11, 0, uuid.New(), "other")
	ok(t, e)
	ok(t, db.Exec("UPDATE comments SET created_at=?", time.Now().UTC()).Error)
	for _, ext := range []string{"up", "down", "up"} {
		ddl, err := os.ReadFile("../db/migrations/000013_reply_index." + ext + ".sql")
		ok(t, err)
		ok(t, db.Exec(string(ddl)).Error)
		index, want := "comments_live_replies", 2
		if ext == "down" {
			index, want = "comments_thread", 4
		}
		var entries int
		ok(t, db.Raw("SELECT reltuples::int FROM pg_class WHERE oid=?::regclass", index).Scan(&entries).Error)
		if entries != want {
			t.Fatalf("%s indexed %d rows, want %d", index, entries, want)
		}
	}
	queue := state.State{Client: likeRedis(t), Kind: interaction.CommentLikes}
	projection := ipg.NewComments(db)
	view := comment.Discussion{DB: store, Likes: interaction.Engine{DB: projection, Online: queue}}
	_, e = projection.Claim(ctx)
	ok(t, e)
	p, e := projection.Position(ctx, interaction.Partition(root))
	ok(t, e)
	ok(t, queue.Init(ctx, p))
	for range 10 {
		go func() { _, e := view.Like(ctx, 4, 11, root, true, uuid.New()); done <- result{err: e} }()
	}
	for range 10 {
		ok(t, (<-done).err)
	}
	events, e := queue.Read(ctx, p)
	ok(t, e)
	if len(events) != 1 {
		t.Fatal("double like", events)
	}
	before, e := view.List(ctx, comment.Page{Video: 11, Viewer: 4, Limit: 10})
	ok(t, e)
	if !before.Items[1].Liked || before.Items[1].Likes != 0 {
		t.Fatal("missing pending", before)
	}
	_, e = projection.Apply(ctx, p, events)
	ok(t, e)
	p.Committed = events[0].ID
	ok(t, queue.Cleanup(ctx, p))
	if _, e = view.Like(ctx, 4, 12, root, true, uuid.New()); !errors.Is(e, apperr.NotFound) {
		t.Fatal(e)
	}
	list := func(p comment.Page) comment.Listing {
		t.Helper()
		p.Video = 11
		p.Limit = 10
		v, e := view.List(ctx, p)
		ok(t, e)
		return v
	}
	hot := list(comment.Page{Hot: true, Viewer: 4})
	if hot.Total != 4 || len(hot.Items) != 2 || !hot.Items[0].Liked || hot.Items[0].ID != root || hot.Items[0].Replies != 2 {
		t.Fatal(hot)
	}
	if list(comment.Page{}).Items[0].ID != second {
		t.Fatal("latest order")
	}
	page2 := list(comment.Page{Hot: true, Time: hot.Items[0].CreatedAt, ID: root, Likes: 1})
	if len(page2.Items) != 1 || page2.Items[0].ID != second {
		t.Fatal(page2)
	}
	thread := list(comment.Page{Root: root})
	if len(thread.Items) != 2 || thread.Items[1].ParentID != reply || thread.Items[1].RootID != root || !thread.Items[1].IsCreator {
		t.Fatal(thread)
	}
	after := list(comment.Page{Root: root, Time: thread.Items[0].CreatedAt, ID: reply})
	if len(after.Items) != 1 || after.Items[0].ID != nested {
		t.Fatal(after)
	}
	if !errors.Is(svc.Remove(ctx, 4, 11, root), apperr.NotFound) {
		t.Fatal("unauthorized removal")
	}
	cleaner := comment.Cleaner{Store: store}
	encode := func(event outbox.Event) []byte { b, err := json.Marshal(event); ok(t, err); return b }
	count := func(want int) {
		t.Helper()
		var n int
		ok(t, db.Raw("SELECT count(*) FROM comment_likes WHERE comment_id=?", root).Scan(&n).Error)
		if n != want {
			t.Fatal("relations", n, want)
		}
	}
	ok(t, cleaner.Handle(ctx, encode(outbox.Event{ID: 1, EventType: comment.Deleted, SchemaVersion: 1, AggregateID: root})))
	count(1)
	ok(t, db.Exec("ALTER TABLE outbox_events RENAME TO unavailable_outbox").Error)
	if err := svc.Remove(ctx, 1, 11, root); err == nil {
		t.Fatal("expected append failure")
	}
	ok(t, db.Exec("ALTER TABLE unavailable_outbox RENAME TO outbox_events").Error)
	if list(comment.Page{Hot: true}).Items[0].Likes != 1 {
		t.Fatal("deletion not rolled back")
	}
	ok(t, db.Exec("INSERT INTO users(id,username,password_hash,created_at) SELECT i,'u'||i,'-',now() FROM generate_series(10,2010)i").Error)
	ok(t, db.Exec("INSERT INTO comment_likes SELECT ?,i,now() FROM generate_series(10,2010)i", root).Error)
	ok(t, svc.Remove(ctx, 1, 11, root))
	ok(t, svc.Remove(ctx, 1, 11, root))
	if _, e = svc.Create(ctx, 2, 11, root, uuid.New(), "late"); !errors.Is(e, apperr.NotFound) {
		t.Fatal(e)
	}
	if _, e = view.Like(ctx, 3, 11, root, true, uuid.New()); !errors.Is(e, apperr.NotFound) {
		t.Fatal(e)
	}
	v := list(comment.Page{Viewer: 4})
	if v.Total != 3 || v.Items[1].AuthorID != 0 || v.Items[1].Body != "" || v.Items[1].Liked || v.Items[1].Likes != 0 {
		t.Fatal(v)
	}
	count(2002)
	pending, err := outboxpg.New(db).Pending(ctx, 5)
	ok(t, err)
	if len(pending) != 1 || pending[0].AggregateID != root {
		t.Fatal(pending)
	}
	for range 2 {
		ok(t, cleaner.Handle(ctx, encode(pending[0])))
		count(0)
	}
	ok(t, svc.Remove(ctx, 3, 11, reply))
	thread = list(comment.Page{Root: root})
	if len(thread.Items) != 1 || thread.Items[0].ParentAuthor != 0 {
		t.Fatal(thread)
	}
	ok(t, svc.Remove(ctx, 1, 11, nested))
	v = list(comment.Page{})
	if len(v.Items) != 1 || v.Total != 1 {
		t.Fatal(v)
	}
	// A missing counter must roll back the preceding comment write.
	ok(t, db.Exec("ALTER TABLE comment_counts RENAME TO unavailable_counts").Error)
	if _, e = svc.Create(ctx, 2, 11, 0, uuid.New(), "rollback"); e == nil {
		t.Fatal("counter failure ignored")
	}
	ok(t, db.Exec("ALTER TABLE unavailable_counts RENAME TO comment_counts").Error)
	if len(list(comment.Page{}).Items) != 1 {
		t.Fatal("failed write leaked")
	}
	ok(t, db.Exec("UPDATE videos SET visibility='private' WHERE id=11").Error)
	if _, e = store.List(ctx, comment.Page{Video: 11, Limit: 2}); !errors.Is(e, apperr.NotFound) {
		t.Fatal(e)
	}
	if _, e = svc.Create(ctx, 2, 11, 0, uuid.New(), "private"); !errors.Is(e, apperr.NotFound) {
		t.Fatal(e)
	}
}
