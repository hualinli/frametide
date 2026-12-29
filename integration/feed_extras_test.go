package integration

import (
	"frametide/internal/feed/postgres"
	"slices"
	"testing"
)

func TestFeedExtras(t *testing.T) {
	db := interactionDB(t)
	ctx := t.Context()
	s := postgres.New(db)
	ok(t, db.Exec(`INSERT INTO profiles(user_id,nickname,bio,avatar_id,avatar_jpeg,updated_at)
 VALUES(1,'name','','00000000-0000-0000-0000-000000000001','x',now());
 UPDATE videos SET author_id=4 WHERE id=12;
 UPDATE videos SET visibility='private' WHERE id=13;
 UPDATE videos SET moderation='blocked' WHERE id=14;
 INSERT INTO video_favorites VALUES(2,11,now()),(3,11,now()),(2,12,now());
 INSERT INTO favorite_counts VALUES(11,1,1),(11,2,1),(12,1,1);
 INSERT INTO favorite_folders VALUES(31,2,'a',now()),(32,2,'b',now()),(33,3,'c',now());
 INSERT INTO favorite_items VALUES(2,32,11),(2,31,11),(3,33,11)`).Error)
	ids := []int64{11, 12, 11, 13, 14, 404}
	m, e := s.Extras(ctx, 2, ids)
	ok(t, e)
	a, b := m[11], m[12]
	if len(m) != 2 || a.Nickname != "name" || a.AvatarID != "00000000-0000-0000-0000-000000000001" || !a.Favorite.Saved || a.Favorite.Count != 2 || !slices.Equal(a.Favorite.Folders, []string{"31", "32"}) || !b.Favorite.Saved || b.Nickname != "" || len(b.Favorite.Folders) != 0 {
		t.Fatalf("viewer: %+v", m)
	}
	m, e = s.Extras(ctx, 0, ids)
	ok(t, e)
	if len(m) != 2 || m[11].Favorite.Count != 2 || m[11].Favorite.Saved || len(m[11].Favorite.Folders) != 0 {
		t.Fatalf("anonymous: %+v", m)
	}
	ok(t, db.Exec("UPDATE videos SET status='draft' WHERE id=11").Error)
	m, e = s.Extras(ctx, 3, ids)
	ok(t, e)
	if len(m) != 1 || m[12].Favorite.Count != 1 {
		t.Fatalf("after visibility change: %+v", m)
	}
}
