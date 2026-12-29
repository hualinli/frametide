package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func mixed() {
	// Starts after C/D. Simulate post-candidate hydration with obsolete IDs.
	user := base + 10
	var pages [][]int64
	cursorQ := "select v.id from videos v where " + visible + " order by " + ordering + " limit 160"
	followQ := "select v.id from follows f join videos v on v.author_id=f.followee_id where " + member + " and " + visible + " order by " + ordering + " limit 160"
	for _, q := range []string{cursorQ, followQ} {
		var args []any
		if q == followQ {
			args = []any{user}
		}
		vs := get(q, args...)
		check(len(vs) == 160)
		for i := range 8 {
			var page []int64
			for _, v := range vs[i*20 : i*20+20] {
				page = append(page, v[0].(int64))
			}
			pages = append(pages, page)
		}
	}
	hidden := get("select v.id from videos v join follows f on f.followee_id=v.author_id where "+member+" and (visibility='private' or moderation='blocked') limit 3", user)
	check(len(hidden) == 3)
	stranger := get("select v.id from videos v where "+visible+" and not exists(select from follows where follower_id=$1 and followee_id=v.author_id) limit 1", user)[0][0].(int64)
	for i := 8; i < 16; i++ {
		for _, v := range hidden {
			pages[i] = append(pages[i], v[0].(int64))
		}
		pages[i] = append(pages[i], stranger)
	}
	var starts [][]any
	for i := range 7 {
		starts = append(starts, get("select first_public_at,id from videos where id=$1", pages[i][19])[0])
	}
	type plan struct {
		mode string
		k    int
	}
	plans := []plan{{"split", 64}, {"bounded", 64}, {"bounded", 16}, {"bounded", 1}, {"extra", 64}}
	var ref [16]string
	for r := range 3 {
		for j := range plans {
			p := plans[(2*r+j)%len(plans)]
			k := strconv.Itoa(p.k)
			cnt := func(t string) string {
				col := "sum(n)::bigint"
				if k == "1" {
					col = "n"
				}
				return "coalesce((select " + col + " from proto." + t + k + " where target=v.id),0)"
			}
			core := "v.id,v.author_id,u.username,coalesce(vc.views,0)," + cnt("comment") + ",v.*"
			join := " join users u on u.id=v.author_id left join video_view_counts vc on vc.video_id=v.id "
			opt := "p.nickname,p.avatar_id," + cnt("favorite") + ",f.user_id is not null,array(select folder_id from favorite_items i where i.user_id=f.user_id and i.video_id=f.video_id order by 1)"
			extras := " left join profiles p on p.user_id=v.author_id left join video_favorites f on f.video_id=v.id and f.user_id=$1 "
			fav := "select v.id,coalesce(c.total,0),f.user_id is not null,i.folder_id from videos v left join (select target,sum(n)::bigint total from proto.favorite64 where target=any($2) group by target)c on c.target=v.id left join video_favorites f on f.video_id=v.id and f.user_id=$1 left join favorite_items i on i.user_id=f.user_id and i.video_id=f.video_id where v.id=any($2) and " + visible
			extra := "select v.id," + opt + " from videos v " + extras + "where v.id=any($2) and " + visible
			page := func(i int, verify bool) string {
				ix := i % 16
				filters := " where " + visible
				var args []any
				if ix >= 8 {
					filters += " and exists(select from follows s where s.follower_id=$1 and s.followee_id=v.author_id) and v.author_id<>$1 and v.id=any($2)"
					args = []any{user, pages[ix]}
				} else {
					if p.mode == "bounded" {
						args = []any{user}
					}
					if ix > 0 {
						filters += fmt.Sprintf(" and (v.first_public_at,v.id)<($%d,$%d)", len(args)+1, len(args)+2)
						args = append(args, starts[ix-1]...)
					}
				}
				filters += " order by " + ordering
				if ix < 8 {
					filters += " limit 21"
				} else {
					filters += " limit 20"
				}
				q := "select " + core + " from videos v " + join + filters
				if p.mode == "bounded" {
					q = "select " + core + "," + opt + " from (select * from videos v " + filters + ") v " + join + extras + " order by " + ordering
				}
				rows := get(q, args...)
				check(len(rows) >= 20)
				ids := []int64{}
				authors := []int64{}
				for _, v := range rows[:20] {
					ids = append(ids, v[0].(int64))
					authors = append(authors, v[1].(int64))
				}
				var a, b [][]any
				switch p.mode {
				case "split":
					var wg sync.WaitGroup
					wg.Add(1)
					go func() {
						defer wg.Done()
						a = get("select u.id,p.nickname,p.avatar_id from users u left join profiles p on p.user_id=u.id where u.id=any($1)", authors)
					}()
					b = get(fav, user, ids)
					wg.Wait()
				case "extra":
					b = get(extra, user, ids)
				}
				if !verify {
					return ""
				}
				var res strings.Builder
				for idx, v := range rows[:20] {
					check(ids[idx] == pages[ix][idx])
					l := len(v)
					var fields []any
					switch p.mode {
					case "bounded":
						fields = v[l-5:]
						v = v[:l-5]
					case "extra":
						for _, z := range b {
							if z[0] == v[0] {
								fields = z[1:]
							}
						}
					case "split":
						for _, z := range a {
							if z[0] == v[1] {
								fields = append(fields, z[1:]...)
							}
						}
						var folders []any
						for _, z := range b {
							if z[0] == v[0] {
								if len(fields) == 2 {
									fields = append(fields, z[1:3]...)
								}
								if z[3] != nil {
									folders = append(folders, z[3])
								}
							}
						}
						fields = append(fields, folders)
					}
					check(len(fields) == 5)
					fmt.Fprint(&res, v, fields)
				}
				return res.String()
			}
			for i := range 16 {
				a := page(i, true)
				if ref[i] == "" {
					ref[i] = a
				}
				check(a == ref[i])
			}
			if os.Args[1] == "sat" {
				run("Sat,"+p.mode+","+k, r, 8, 300, func(i int) { page(i, false) })
				continue
			}
			// 240 pages/s + 50 hot counter updates/s, independent database tables.
			const secs = 5
			table := "proto.w" + k
			before := get("select sum(n)::bigint from " + table)[0][0].(int64)
			var wg sync.WaitGroup
			read := make([]float64, secs*240)
			write := make([]float64, secs*50)
			begin := time.Now()
			for i := range secs * 290 {
				when := begin.Add(time.Second * time.Duration(i) / 290)
				time.Sleep(time.Until(when))
				wg.Add(1)
				go func() {
					defer wg.Done()
					if i%29 < 5 {
						n := i/29*5 + i%29
						if k == "1" {
							ex("update "+table+" set n=n+1 where target=$1", base)
						} else {
							ex("insert into "+table+" as t values($1,$2,1) on conflict(target,shard) do update set n=t.n+1", base, (n*17+n/7)%p.k)
						}
						write[n] = float64(time.Since(when)) / 1e6
					} else {
						n := i/29*24 + i%29 - 5
						page((n/2)%8+n%2*8, false)
						read[n] = float64(time.Since(when)) / 1e6
					}
				}()
			}
			wg.Wait()
			check(get("select sum(n)::bigint from " + table)[0][0].(int64) == before+secs*50)
			for n, x := range [][]float64{read, write} {
				sort.Float64s(x)
				l := len(x)
				fmt.Printf("AB%d,%s,%d,%d,0,%d,%d,%.4f,%.4f,%.4f\n", n, p.mode, p.k, r, l, l/secs, x[l/2], x[l*95/100], x[l*99/100])
			}
			fmt.Fprintln(os.Stderr, p, r, time.Since(begin))
		}
	}
}
