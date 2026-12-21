package postgres

import (
	"errors"
	"frametide/internal/counter"
	"gorm.io/gorm"
)

var errDrift = errors.New("counter missing or inconsistent")

// Only fixed adapter-owned identifiers are interpolated.
func shard(db *gorm.DB, table string, target, actor int64, add bool) error {
	k := counter.Shard(actor)
	if add {
		return db.Exec("INSERT INTO "+table+"(target,shard,n) VALUES(?,?,1) ON CONFLICT(target,shard) DO UPDATE SET n="+table+".n+1", target, k).Error
	}
	r := db.Exec("UPDATE "+table+" SET n=n-1 WHERE target=? AND shard=? AND n>0", target, k)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return errDrift
	}
	return nil
}
func Favorite(db *gorm.DB, target, actor int64, add bool) error {
	return shard(db, "favorite_counts", target, actor, add)
}
func Follow(db *gorm.DB, target, actor int64, add bool) error {
	if err := shard(db, "follower_counts", target, actor, add); err != nil {
		return err
	}
	delta := int64(1)
	if !add {
		delta = -1
	}
	return User(db, actor, delta, 0, 0)
}

// User applies a net delta. A new user may have no row until their first increment.
func User(db *gorm.DB, id, following, videos, likes int64) error {
	if following == 0 && videos == 0 && likes == 0 {
		return nil
	}
	if following >= 0 && videos >= 0 && likes >= 0 {
		return db.Exec(`INSERT INTO user_counts(user_id,following,public_videos,received_likes) VALUES(?,?,?,?)
 ON CONFLICT(user_id) DO UPDATE SET following=user_counts.following+excluded.following,
 public_videos=user_counts.public_videos+excluded.public_videos,
 received_likes=user_counts.received_likes+excluded.received_likes`, id, following, videos, likes).Error
	}
	r := db.Exec(`UPDATE user_counts SET following=following+?,public_videos=public_videos+?,received_likes=received_likes+?
 WHERE user_id=? AND following>=? AND public_videos>=? AND received_likes>=?`, following, videos, likes, id, -following, -videos, -likes)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return errDrift
	}
	return nil
}

func Comment(db *gorm.DB, video, root, actor int64, add bool) error {
	if err := shard(db, "comment_counts", video, actor, add); err != nil {
		return err
	}
	if root != 0 {
		return shard(db, "reply_counts", root, actor, add)
	}
	return nil
}
