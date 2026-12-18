package integration

import (
	"errors"
	"os"
	"testing"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/social"
	"frametide/internal/social/postgres"
)

func TestFollows(t *testing.T) {
	if os.Getenv("FT_TEST_FOLLOWS") != "1" {
		t.Skip("FT_TEST_FOLLOWS=1 uses disposable postgres")
	}
	db := temporaryDB(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	migrate := func(name string) {
		b, err := os.ReadFile("../db/migrations/" + name + ".sql")
		must(err)
		must(db.Exec(string(b)).Error)
	}
	for _, name := range []string{"000002_media.up", "000003_video.up", "000004_covers.up", "000005_social.up", "000005_social.down", "000005_social.up"} {
		migrate(name)
	}
	for i := 1; i <= 10; i++ {
		must(db.Exec("INSERT INTO users(id,username,password_hash,created_at) VALUES(?,?,?,?)", i, string(rune(96+i)), "test", time.Now()).Error)
	}
	must(db.Exec("INSERT INTO follows VALUES(9,10,?)", time.Now()).Error)
	migrate("000006_interactions.up")
	store := postgres.New(db)
	before, err := store.Get(ctx, 10)
	must(err)
	if before.Followers != 1 {
		t.Fatal("backfill", before)
	}
	must((&social.Service{Store: store, Limit: 2}).Set(ctx, 9, 10, false))
	svc := social.Service{Store: store, Stats: store, Limit: 2}
	if !errors.Is(svc.Set(ctx, 1, 1, true), apperr.InvalidFollow) || !errors.Is(svc.Set(ctx, 1, 11, true), apperr.NotFound) {
		t.Fatal("invalid target")
	}
	ch := make(chan error, 9)
	for i := 2; i <= 10; i++ {
		go func() { ch <- svc.Set(ctx, 1, int64(i), true) }()
	}
	n := 0
	for range 9 {
		e := <-ch
		if e == nil {
			n++
		} else if !errors.Is(e, apperr.FollowLimit) {
			t.Fatal(e)
		}
	}
	if n != 2 {
		t.Fatalf("accepted %d", n)
	}
	page := social.Page{UserID: 1, Limit: 1}
	list := func() social.User {
		t.Helper()
		rows, err := store.List(ctx, page)
		must(err)
		if len(rows) != 1 {
			t.Fatal(rows)
		}
		return rows[0]
	}
	first := list()
	must(svc.Set(ctx, 1, first.ID, true))
	if !list().FollowedAt.Equal(first.FollowedAt) {
		t.Fatal("duplicate reordered")
	}
	page.Before, page.BeforeID = first.FollowedAt, first.ID
	if list().ID == first.ID {
		t.Fatal("cursor repeated")
	}
	must(svc.Set(ctx, first.ID, 1, true))
	stats, err := store.BatchGet(ctx, []int64{1, first.ID})
	must(err)
	if stats[1].Following != 2 || stats[1].Followers != 1 || stats[first.ID].Followers != 1 {
		t.Fatal(stats)
	}
	rel, err := svc.Relations(ctx, 1, []int64{first.ID})
	must(err)
	if !rel[first.ID].Following || !rel[first.ID].FollowedBy {
		t.Fatal(rel)
	}
	page = social.Page{UserID: first.ID, Followers: true, Limit: 10}
	if list().ID != 1 {
		t.Fatal("wrong follower")
	}
	must(svc.Set(ctx, 1, first.ID, false))
	must(svc.Set(ctx, 1, first.ID, false))
	must(svc.Set(ctx, 1, first.ID, true))
	if !list().FollowedAt.After(first.FollowedAt) {
		t.Fatal("timestamp not renewed")
	}
}
