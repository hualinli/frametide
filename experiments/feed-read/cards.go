package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"
)

const visible = "v.status='published' AND v.visibility='public' AND v.moderation='normal' AND v.first_public_at IS NOT NULL"
const ordering = "v.first_public_at DESC,v.id DESC"

type cursor struct {
	at time.Time
	id int64
}

func cards() {
	starts := get("select first_public_at,id from videos v where " + visible + " order by " + ordering + " limit 161")
	var curs []cursor
	for i := range 8 {
		curs = append(curs, cursor{starts[i*20][0].(time.Time), starts[i*20][1].(int64)})
	}
	// Include first page, with two folders belonging to one viewer.
	curs[0] = cursor{time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), base}
	pair := get("select user_id,video_id from video_favorites where video_id=any($1) order by video_id,user_id limit 1", func() []int64 {
		var ids []int64
		for _, v := range starts[:20] {
			ids = append(ids, v[1].(int64))
		}
		return ids
	}())[0]
	actor := pair[0].(int64)
	for i := range 2 {
		ex("insert into favorite_folders values($1,$2,$3,now()) on conflict do nothing", int64(900+i), actor, fmt.Sprint(i))
		ex("insert into favorite_items values($1,$2,$3) on conflict do nothing", actor, int64(900+i), pair[1])
	}
	var ref [8]string
	for r := range 3 {
		for _, k := range layout(r) {
			for m := range 4 {
				mode := (m + r) % 4
				count := func(t string) string {
					c := "sum(n)::bigint"
					if k == 1 {
						c = "n"
					}
					return "(select " + c + " from proto." + t + strconv.Itoa(k) + " where target=v.id)"
				}
				cols := "v.id,v.author_id,coalesce(" + count("comment") + ",0),u.username,coalesce(vc.views,0)"
				join := " JOIN users u ON u.id=v.author_id LEFT JOIN video_view_counts vc ON vc.video_id=v.id "
				if mode > 0 {
					cols += ",p.nickname,p.avatar_id"
					join += " LEFT JOIN profiles p ON p.user_id=v.author_id "
				}
				if mode >= 2 {
					cols += ",coalesce(" + count("favorite") + ",0),f.user_id is not null,array(select i.folder_id from favorite_items i where i.user_id=f.user_id and i.video_id=f.video_id order by 1)"
					join += " LEFT JOIN video_favorites f ON f.user_id=$3 AND f.video_id=v.id "
				}
				q := "select " + cols + ",v.* from videos v " + join + " where " + visible + " and (v.first_public_at,v.id)<($1,$2) order by " + ordering + " limit 21"
				if mode == 3 {
					q = "select " + cols + ",v.* from (select * from videos v where " + visible + " and (v.first_public_at,v.id)<($1,$2) order by " + ordering + " limit 21) v " + join + " order by " + ordering
				}
				fav := "SELECT v.id,coalesce(c.total,0),f.user_id is not null,i.folder_id FROM videos v LEFT JOIN (select target,sum(n)::bigint total from proto.favorite" + strconv.Itoa(k) + " where target=any($1) group by target)c ON c.target=v.id LEFT JOIN video_favorites f ON f.video_id=v.id AND f.user_id=$2 LEFT JOIN favorite_items i ON i.user_id=f.user_id AND i.video_id=f.video_id WHERE v.id=any($1) AND " + visible
				page := func(i int, verify bool) string {
					cur := curs[i%len(curs)]
					args := []any{cur.at, cur.id}
					if mode >= 2 {
						args = append(args, actor)
					}
					if r == 0 && i == 0 && verify && (k == 1 || k == 16 || k == 64) {
						fmt.Fprintln(os.Stderr, k, mode)
						for _, v := range get("explain (analyze,buffers,timing off) "+q, args...) {
							fmt.Fprintln(os.Stderr, v[0])
						}
					}
					rows := get(q, args...)
					check(len(rows) == 21)
					ids, authors := []int64{}, []int64{}
					for _, v := range rows[:20] {
						ids = append(ids, v[0].(int64))
						authors = append(authors, v[1].(int64))
					}
					var people, saved [][]any
					var wg sync.WaitGroup
					if mode == 0 {
						wg.Add(1)
						go func() {
							defer wg.Done()
							people = get("select u.id,u.username,p.nickname,p.bio,p.avatar_id from users u left join profiles p on p.user_id=u.id where u.id=any($1)", authors)
						}()
					}
					if mode < 2 {
						saved = get(fav, ids, actor)
					}
					wg.Wait()
					if !verify {
						return ""
					}
					result := fmt.Sprint(rows[20][0])
					for _, v := range rows[:20] {
						result += fmt.Sprint(v[:5])
						if mode > 0 {
							result += fmt.Sprint(v[5:7])
						} else {
							for _, u := range people {
								if u[0] == v[1] {
									result += fmt.Sprint([]any{u[2], u[4]})
								}
							}
						}
						var folders []string
						if mode >= 2 {
							result += fmt.Sprint(v[7:9])
							for _, x := range v[9].([]any) {
								folders = append(folders, fmt.Sprint(x))
							}
						} else {
							found := false
							for _, f := range saved {
								if f[0] == v[0] {
									if !found {
										result += fmt.Sprint(f[1:3])
										found = true
									}
									if f[3] != nil {
										folders = append(folders, fmt.Sprint(f[3]))
									}
								}
							}
							check(found)
						}
						if v[0] == pair[1] {
							check(len(folders) == 2)
						}
						sort.Strings(folders)
						result += fmt.Sprint(folders)
					}
					return result
				}
				for i := range ref {
					a := page(i, true)
					if ref[i] == "" {
						ref[i] = a
					}
					check(a == ref[i])
				}
				run(fmt.Sprintf("Bserial,%s,%d", []string{"split", "profile", "combined", "bounded"}[mode], k), r, 1, 80, func(i int) { page(i, false) })
				run(fmt.Sprintf("B,%s,%d", []string{"split", "profile", "combined", "bounded"}[mode], k), r, 8, 140, func(i int) { page(i, false) })
			}
		}
	}
}
