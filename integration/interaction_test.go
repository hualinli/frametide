package integration

import (
	"errors"
	"os"
	"testing"
	"time"

	"frametide/internal/apperr"
	"frametide/internal/counter/cache"
	"frametide/internal/interaction"
	"frametide/internal/interaction/postgres"
	"frametide/internal/interaction/state"
	"frametide/internal/platform/snowflake"
	"gorm.io/gorm"
)

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func interactionDB(t *testing.T) *gorm.DB {
	if os.Getenv("FT_TEST_UPLOADS") != "1" {
		t.Skip("set FT_TEST_UPLOADS=1 for disposable PostgreSQL")
	}
	db := temporaryDB(t)
	for _, name := range []string{"000002_media", "000003_video", "000004_covers", "000005_social", "000006_interactions", "000010_like_targets"} {
		data, err := os.ReadFile("../db/migrations/" + name + ".up.sql")
		ok(t, err)
		ok(t, db.Exec(string(data)).Error)
	}
	now := time.Now().UTC()
	ok(t, db.Exec("INSERT INTO users(id,username,password_hash,created_at) SELECT i,'u'||i,'-',? FROM generate_series(1,4)i", now).Error)
	ok(t, db.Exec(`INSERT INTO videos(id,author_id,title,description,status,visibility,moderation,version,created_at,updated_at,published_at,first_public_at)
 SELECT i,1,'test','','published','public','normal',1,?,?,?,? FROM generate_series(11,14)i`, now, now, now, now).Error)
	return db
}
func TestFavorites(t *testing.T) {
	db := interactionDB(t)
	ctx := t.Context()
	ids, e := snowflake.New(9)
	ok(t, e)
	s := interaction.Favorites{DB: postgres.New(db), IDs: ids}
	a, e := s.Folder(ctx, 2, 0, "Go", false)
	ok(t, e)
	b, e := s.Folder(ctx, 2, 0, "PG", false)
	ok(t, e)
	if !errors.Is(s.Set(ctx, 3, 11, true, []int64{a}), apperr.InvalidFolder) {
		t.Fatal("cross-owner")
	}
	ch := make(chan error, 8)
	for range 8 {
		go func() { ch <- s.Set(ctx, 2, 11, true, []int64{a, b}) }()
	}
	for range 8 {
		ok(t, <-ch)
	}
	check := func(n int) {
		t.Helper()
		var count int
		ok(t, db.Raw("SELECT coalesce(sum(n),0) FROM favorite_counts").Scan(&count).Error)
		if count != n {
			t.Fatal(count)
		}
	}
	check(1)
	folders, e := s.DB.Folders(ctx, 2)
	ok(t, e)
	if len(folders) != 2 || folders[0].Count != 1 || folders[1].Count != 1 {
		t.Fatal(folders)
	}
	_, e = s.Folder(ctx, 2, b, "", true)
	ok(t, e)
	check(1)
	ok(t, s.Set(ctx, 2, 11, true, []int64{}))
	items, e := s.DB.Favorites(ctx, 2, -1, interaction.Page{Limit: 5})
	ok(t, e)
	if len(items) != 1 {
		t.Fatal(items)
	}
	check(1)
	ok(t, db.Exec("UPDATE videos SET visibility='private'").Error)
	if !errors.Is(s.Set(ctx, 2, 12, true, nil), apperr.NotFound) {
		t.Fatal("private")
	}
	ok(t, s.Set(ctx, 2, 11, false, nil))
	ok(t, s.Set(ctx, 2, 11, false, nil))
	check(0)
}

func TestPublicInteractionBatch(t *testing.T) {
	db := interactionDB(t)
	ctx := t.Context()
	store := postgres.New(db)
	client := likeRedis(t)
	ids, err := snowflake.New(9)
	ok(t, err)
	s := interaction.Service{
		Reader: store, Counts: cache.Cache{Client: client, DB: store},
		Likes:     interaction.Likes{DB: store, Online: state.State{Client: client}},
		Favorites: interaction.Favorites{DB: store, IDs: ids},
	}
	a, err := s.Favorites.Folder(ctx, 2, 0, "Go", false)
	ok(t, err)
	b, err := s.Favorites.Folder(ctx, 2, 0, "PG", false)
	ok(t, err)
	ok(t, s.Favorites.Set(ctx, 2, 11, true, []int64{a, b}))
	ok(t, db.Exec("UPDATE videos SET visibility='private' WHERE id=13").Error)
	ok(t, db.Exec("UPDATE videos SET moderation='blocked' WHERE id=14").Error)
	input := []int64{13, 12, 11, 11, 14, 999}
	rows, err := s.Batch(ctx, 2, input)
	ok(t, err)
	if len(rows) != 2 || rows[0].ID != "12" || rows[0].Saved || rows[0].Folders == nil ||
		rows[1].ID != "11" || !rows[1].Saved || len(rows[1].Folders) != 2 || rows[1].Favorites != 1 {
		t.Fatalf("viewer: %+v", rows)
	}
	rows, err = s.Batch(ctx, 0, input)
	ok(t, err)
	if len(rows) != 2 || rows[1].Saved || len(rows[1].Folders) != 0 || rows[1].Favorites != 1 {
		t.Fatalf("guest: %+v", rows)
	}
	ok(t, db.Exec("UPDATE videos SET status='draft' WHERE id IN (11,12)").Error)
	// An empty public set must short-circuit before consulting Redis.
	rows, err = (interaction.Service{Reader: store}).Batch(ctx, 2, input)
	ok(t, err)
	if rows == nil || len(rows) != 0 {
		t.Fatalf("hidden: %+v", rows)
	}
}
