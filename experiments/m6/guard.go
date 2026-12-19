package main

import "github.com/redis/go-redis/v9"

// One atomic read: a missing key or warmup marker is never a complete inbox.
var readWindow = redis.NewScript(`
if not redis.call('ZSCORE',KEYS[1],'!') then return {} end
return redis.call('ZREVRANGEBYLEX',KEYS[1],ARGV[1],'(!','LIMIT',0,40)
`)

func guarded(viewer int, cur item, key string) []item {
	pull := func() []item { return page("lateral", viewer, cur, key) }
	members, err := readWindow.Run(ctx, rc, []string{key}, "("+cur.member()).StringSlice()
	if err != nil || len(members) < 40 {
		return pull()
	}
	ids := make([]int64, len(members))
	for i, m := range members {
		ids[i] = decode(m).id
	}
	rows := query(hybrid, viewer, cur.ts, cur.id, ids)
	if len(rows) < 20 || rows[19].member() < members[39] {
		return pull()
	}
	return rows
}
