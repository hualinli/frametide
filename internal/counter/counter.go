// Package counter defines stable routing and the public statistics read model.
package counter

// Shard is persisted. Changing it requires migrating existing counts too.
func Shard(id int64) int {
	return int((id ^ id>>12 ^ id>>22 ^ id>>34 ^ id>>46 ^ id>>56) & 63)
}

type Snapshot struct {
	VideoID int64
	N       int64
	Version int64
}
