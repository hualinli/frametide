package integration

import (
	"frametide/internal/outbox"
	pg "frametide/internal/outbox/postgres"
	"testing"
	"time"
)

func TestOutboxRoutes(t *testing.T) {
	db := interactionDB(t)
	migrateFeed(t, db)
	ctx := t.Context()
	s := pg.New(db)
	for i := int64(1); i <= 5; i++ {
		route := "video"
		if i == 4 {
			route = "comment"
		}
		ok(t, pg.Append(ctx, db, outbox.Event{ID: i, AggregateID: 42, SchemaVersion: 1, EventType: route, Payload: []byte("{}"), CreatedAt: time.Now()}))
	}
	result := outbox.Result{Ack: []int64{1}, Failures: []outbox.Failure{{ID: 2, Reason: "wait", Attempts: 1, Due: time.Now().Add(time.Hour)}, {ID: 3, Dead: true, Reason: "bad", Attempts: 5}}}
	ok(t, db.Exec("ALTER TABLE outbox_dead_letters RENAME TO unavailable").Error)
	if s.Finish(ctx, result) == nil {
		t.Fatal("expected rollback")
	}
	all, e := s.Pending(ctx, 10)
	ok(t, e)
	if len(all) != 5 {
		t.Fatal("lost ACK")
	}
	ok(t, db.Exec("ALTER TABLE unavailable RENAME TO outbox_dead_letters").Error)
	ok(t, s.Finish(ctx, result))
	for route, want := range map[string]int64{"video": 5, "comment": 4} {
		due, e := s.Due(ctx, route, 10)
		ok(t, e)
		if len(due) != 1 || due[0].ID != want {
			t.Fatal(due)
		}
	}
	var n int
	ok(t, db.Raw("select count(*) from outbox_dead_letters where id=3 and status='pending'").Scan(&n).Error)
	if n != 1 {
		t.Fatal(n)
	}
}
