package main

import (
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"
)

const member = " f.follower_id=$1 AND f.followee_id<>f.follower_id "
const pull = "select x.first_public_at,x.id from follows f cross join lateral (select v.first_public_at,v.id from videos v where v.author_id=f.followee_id and " + visible + " %s order by " + ordering + " limit 21)x where " + member + " order by 1 desc,2 desc limit 21"
const snapshot = "select v.first_public_at,v.id from follows f join videos v on v.author_id=f.followee_id where " + member + " and v.status='published' and v.first_public_at is not null and not exists(select 1 from feed_pull_authors h where h.author_id=v.author_id) order by " + ordering + " limit 120"
const scan = "select w.first_public_at,w.id from (select v.first_public_at,v.id,v.author_id from videos v where " + visible + " %s order by " + ordering + " limit 4096) w join follows f on f.followee_id=w.author_id where " + member + " order by 1 desc,2 desc limit 21"

func same(a, b [][]any) {
	if !reflect.DeepEqual(a, b) {
		fmt.Fprintln(os.Stderr, "different", len(a), len(b))
		panic("output")
	}
}
func explain(h, q string, params ...any) {
	fmt.Fprintln(os.Stderr, h)
	for _, r := range get("explain (analyze,buffers,timing off) "+q, params...) {
		fmt.Fprintln(os.Stderr, r[0])
	}
}
func feeds() {
	for _, rank := range []int64{5211, 10, 6, 8} {
		user := base + rank
		f := get("select count(*) from follows where follower_id=$1", user)[0][0].(int64)
		for _, offset := range []int{0, 100, 1000} {
			args := []any{user}
			bound := ""
			if offset > 0 {
				a := get("select v.first_public_at,v.id from follows f join videos v on f.followee_id=v.author_id where "+member+" and "+visible+" order by "+ordering+" limit 1 offset "+fmt.Sprint(offset-1), user)
				if len(a) == 0 {
					continue
				}
				args = append(args, a[0]...)
				bound = "and (v.first_public_at,v.id)<($2,$3)"
			}
			p, s := fmt.Sprintf(pull, bound), fmt.Sprintf(scan, bound)
			truth := get(p, args...)
			cand := get(s, args...)
			label := fmt.Sprintf("rank%d_f%d_off%d", rank, f, offset)
			fmt.Fprintln(os.Stderr, "rows", label, len(truth), len(cand))
			if len(cand) < 21 {
				same(cand, truth[:len(cand)])
			} else {
				same(cand, truth)
			}
			if offset == 0 {
				explain("pull "+label, p, args...)
				explain("scan "+label, s, args...)
			}
			for r := range 3 {
				for j := range 2 {
					alt := (r+j)%2 == 1
					variant := "pull"
					if alt {
						variant = "scan"
						if len(cand) < 21 {
							variant = "fallback"
						}
					}
					run("C,"+variant+"_"+label+",4096", r, 1, 12, func(i int) {
						if !alt || len(get(s, args...)) < 21 {
							get(p, args...)
						}
					})
				}
			}
		}
		if f > 100 {
			cold(user, fmt.Sprint(f))
		}
	}
	// Create a worst case only in this disposable clone. Keep hidden IDs in the inbox.
	user := base + 10
	a := get(snapshot, user)
	check(len(a) == 120)
	var ids []int64
	for _, v := range a[:110] {
		ids = append(ids, v[1].(int64))
	}
	ex("update videos set visibility='private' where id=any($1)", ids)
	ex("update videos set moderation='blocked' where id=$1", a[110][1])
	cold(user, "hidden")
}
func sharedSQL(p string) string {
	vip := strings.Replace(p, "from follows f", "from follows f join feed_pull_authors h on h.author_id=f.followee_id", 1)
	q := "with ordinary as materialized (" + strings.Replace(snapshot, "v.id from", "v.id,(v.visibility='public' and v.moderation='normal') ok from", 1) + "),vip as (" + vip + ") select first_public_at,id,ok,false as star from ordinary union all select first_public_at,id,true,true from vip order by 1 desc,2 desc"
	return q
}
func postPlans() {
	for _, u := range []int64{base + 10, base + 6, base + 8} {
		explain(fmt.Sprint("snapshot ", u), snapshot, u)
		explain(fmt.Sprint("shared ", u), sharedSQL(fmt.Sprintf(pull, "")), u)
	}
}
func cold(user int64, label string) {
	p := fmt.Sprintf(pull, "")
	q := sharedSQL(p)
	if os.Args[1] == "late" {
		vip := strings.Replace(p, "from follows f", "from follows f join feed_pull_authors h on h.author_id=f.followee_id", 1)
		q = "with ordinary as materialized (" + snapshot + "),vip as (" + vip + ") select o.first_public_at,o.id,(v.visibility='public' and v.moderation='normal') ok,false as star from ordinary o join videos v on v.id=o.id union all select first_public_at,id,true,true from vip order by 1 desc,2 desc"
		explain("late "+label, q, user)
		label = "lateRank" + label
	}
	truth, box := get(p, user), get(snapshot, user)
	fallback := false
	shared := func() ([][]any, [][]any) {
		var page, snap [][]any
		normal := 0
		for _, v := range get(q, user) {
			if !v[3].(bool) {
				snap = append(snap, v[:2])
				if v[2].(bool) {
					normal++
				}
			}
			if v[2].(bool) && len(page) < 21 {
				page = append(page, v[:2])
			}
		}
		if len(snap) == 120 && normal < 21 {
			fallback = true
			page = get(p, user)
		}
		return page, snap
	}
	x, y := shared()
	same(x, truth)
	same(y, box)
	fmt.Fprintln(os.Stderr, "cold", label, len(x), len(y), fallback)
	if label == "hidden" {
		check(fallback)
	}
	for r := range 3 {
		for j := range 2 {
			alt := (r+j)%2 == 1
			variant := "parallel"
			if alt {
				variant = "shared"
			}
			var front []float64
			run("D,"+variant+"_"+label+",120", r, 1, 20, func(i int) {
				a := time.Now()
				if alt {
					shared()
					front = append(front, float64(time.Since(a))/1e6)
					return
				}
				done := make(chan struct{})
				go func() { get(snapshot, user); close(done) }()
				get(p, user)
				front = append(front, float64(time.Since(a))/1e6)
				<-done
			})
			sort.Float64s(front)
			fmt.Fprintf(os.Stderr, "front %s %s %d %.4f\n", label, variant, r, front[len(front)/2])
		}
	}
}
