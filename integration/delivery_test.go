package integration

import (
	"bytes"
	"context"
	"errors"
	dlq "frametide/internal/delivery"
	"frametide/internal/delivery/admin"
	"frametide/internal/outbox"
	pg "frametide/internal/outbox/postgres"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/twmb/franz-go/pkg/kgo"
	"io"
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

func TestManualDLQ(t *testing.T) {
	db := interactionDB(t)
	migrateFeed(t, db)
	ctx := t.Context()
	a := dlq.Postgres{DB: db}
	r := &kgo.Record{Topic: "events", Partition: 2, Offset: 11, Key: []byte("k"), Value: []byte{0xff, 0}, Headers: []kgo.RecordHeader{{Key: "ver", Value: []byte{1}}}}
	for range 2 {
		ok(t, a.Save(ctx, "group", r, "bad", 1))
	}
	var id string
	ok(t, db.Raw("SELECT id::text FROM kafka_dead_letters").Row().Scan(&id))
	ok(t, db.Exec("INSERT INTO outbox_dead_letters VALUES(17,'test',4,1,'{}',now(),1,'invalid',now(),'pending',now(),0)").Error)
	pool, e := db.DB()
	ok(t, e)
	conn, e := pool.Conn(ctx)
	ok(t, e)
	defer conn.Close()
	ok(t, conn.Raw(func(raw any) error {
		pgx := raw.(*stdlib.Conn).Conn()
		for _, action := range []string{"list", "inspect", "replay"} {
			if err := admin.Run(ctx, pgx, "outbox", action, "17", nil, io.Discard); err != nil {
				return err
			}
		}
		if !errors.Is(admin.Run(ctx, pgx, "outbox", "replay", "17", nil, io.Discard), admin.ErrState) {
			return errors.New("duplicate requeue")
		}
		fail := func(context.Context, *kgo.Record) error { return io.ErrUnexpectedEOF }
		if !errors.Is(admin.Run(ctx, pgx, "kafka", "replay", id, fail, io.Discard), io.ErrUnexpectedEOF) {
			return errors.New("unknown ACK")
		}
		if !errors.Is(admin.Run(ctx, pgx, "kafka", "replay", id, fail, io.Discard), admin.ErrState) {
			return errors.New("replayed without reset")
		}
		if err := admin.Run(ctx, pgx, "kafka", "reset", id, nil, io.Discard); err != nil {
			return err
		}
		return admin.Run(ctx, pgx, "kafka", "replay", id, func(_ context.Context, v *kgo.Record) error {
			if v.Topic != r.Topic || v.Partition != 2 || !bytes.Equal(v.Value, r.Value) || string(v.Key) != "k" || len(v.Headers) != 1 {
				return errors.New("corrupt replay")
			}
			return nil
		}, io.Discard)
	}))
	var n int
	ok(t, db.Raw("SELECT count(*) FROM kafka_dead_letters WHERE status='republished' AND replay_count=2").Scan(&n).Error)
	if n != 1 {
		t.Fatal(n)
	}
}
