package main

import (
	"fmt"
	"github.com/twmb/franz-go/pkg/kgo"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const total = 8000
const batch = 200

func cpu() int64 {
	b, e := exec.Command("docker", "exec", os.Getenv("LAB_CONTAINER"), "cat", "/sys/fs/cgroup/cpu.stat").Output()
	must(e)
	var us int64
	_, e = fmt.Sscanf(string(b), "usage_usec %d", &us)
	must(e)
	return us
}

type stage struct {
	tries, acked, healthy, retried, batches int
	seen                                    map[int64]bool
}

func (a *stage) send(mode, route string, fault int, recovery bool) {
	a.seen = map[int64]bool{}
	q := "select id,event_type,payload from exp_events "
	switch mode {
	case "B":
		q += "where due<=now() order by due,id"
	case "E":
		sel := q + "where event_type='" + route + "' and "
		q = "(" + sel + "due is not null and due<=now() order by due,id limit 100) union all (" + sel + "due is null order by id limit 200)"
	case "D", "D1":
		q += "where event_type='" + route + "' and due<=now() order by due,id"
	default:
		q += "order by id"
	}
	if recovery {
		q = strings.ReplaceAll(q, "due<=now()", "due<=now()+interval '2 hour'")
	}
	if recovery && mode == "C" {
		q = "select id,event_type,payload from exp_retries where due<=now()+interval '2 hour' order by due,id"
	}
	for {
		rows, e := db.Query(ctx, q+" limit 200")
		must(e)
		var records []*kgo.Record
		var bad, ok []int64
		for rows.Next() {
			var id int64
			var kind string
			var payload []byte
			must(rows.Scan(&id, &kind, &payload))
			a.tries++
			if !recovery && (fault == 100 && kind == "cleanup" || fault != 100 && int((id-1)/2)%100 < fault) {
				bad = append(bad, id)
				continue
			}
			if kind == "video" {
				a.healthy++
			}
			assert(!a.seen[id], "duplicate ACK")
			a.seen[id] = true
			records = append(records, &kgo.Record{Topic: kind, Key: []byte(strconv.FormatInt(id, 10)), Value: payload})
			ok = append(ok, id)
		}
		must(rows.Err())
		rows.Close()
		if len(ok)+len(bad) == 0 {
			return
		}
		a.batches++
		if len(ok) > 0 {
			must(producer.ProduceSync(ctx, records...).FirstErr())
			table := "exp_events"
			if mode == "C" && recovery {
				table = "exp_retries"
			}
			sql("delete from "+table+" where id=any($1)", ok)
			a.acked += len(ok)
		}
		if len(bad) > 0 {
			// For a route outage, the independent dispatcher opens after one failed batch.
			if routed(mode) && fault == 100 {
				return
			}
			switch mode {
			case "A":
				if len(ok) == 0 {
					return
				}
			case "C":
				sql("with moved as (delete from exp_events where id=any($1) returning *) insert into exp_retries select *,now()+interval '1 hour',1,'retry' from moved", bad)
				a.retried += len(bad)
			default:
				sql("update exp_events set attempts=attempts+1,due=now()+interval '1 hour',last_error='retry' where id=any($1)", bad)
				a.retried += len(bad)
			}
		}
		if a.batches > 100 {
			panic("scheduler failed to converge")
		}
	}
}
func routed(mode string) bool { return mode == "D" || mode == "D1" || mode == "E" }
func phase(mode string, fault int, recovery bool) stage {
	if !routed(mode) {
		var a stage
		a.send(mode, "", fault, recovery)
		return a
	}
	var a, b stage
	if mode == "D1" {
		a.send(mode, "video", fault, recovery)
		b.send(mode, "cleanup", fault, recovery)
	} else {
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); a.send(mode, "video", fault, recovery) }()
		b.send(mode, "cleanup", fault, recovery)
		wg.Wait()
	}
	for id := range b.seen {
		assert(!a.seen[id], "cross-route duplicate")
		a.seen[id] = true
	}
	a.tries += b.tries
	a.acked += b.acked
	a.healthy += b.healthy
	a.batches += b.batches
	a.retried += b.retried
	return a
}
func outboxBench() {
	name := "outbox"
	modes := []string{"A", "B", "C", "D"}
	if os.Args[1] == "variants" {
		name = "variants"
		modes = []string{"D", "D1", "E"}
	}
	f := file(name)
	defer f.Close()
	fmt.Fprintln(f, "round,mode,fault_pct,insert_ms,dispatch_ms,first_ack,video_ack,attempts,deferred,backlog,recover_ms,recovered,pg_cpu_ms,wal_bytes,wal_first_bytes,batches")
	for _, kind := range []string{"video", "cleanup"} {
		must(producer.ProduceSync(ctx, &kgo.Record{Topic: kind, Value: []byte("warm")}).FirstErr())
	}
	for round := 0; round <= 3; round++ {
		for _, fault := range []int{0, 1, 10, 50, 100} {
			if round == 0 && fault != 0 {
				continue
			}
			for i := range modes {
				mode := modes[(i+round)%len(modes)]
				sql("drop table if exists exp_events,exp_retries")
				base := "id bigint primary key,event_type text not null,aggregate_id bigint not null,schema_version int not null,payload jsonb not null,created_at timestamptz not null"
				extra := ",due timestamptz not null,attempts int not null,last_error text"
				sql("create table exp_retries(" + base + extra + ")")
				sql("create index exp_retry on exp_retries(due,id)")
				fields := ""
				if mode == "E" {
					base += ",due timestamptz,attempts int not null,last_error text"
					fields = ",null,0,null"
				} else if mode == "B" || routed(mode) {
					base += extra
					fields = ",now(),0,null"
				}
				sql("create table exp_events(" + base + ")")
				if mode == "E" {
					sql("create index exp_due on exp_events(event_type,due,id) where due is not null")
				} else if routed(mode) {
					sql("create index exp_due on exp_events(event_type,due,id)")
				} else if mode == "B" {
					sql("create index exp_due on exp_events(due,id)")
				}
				kind := "i%2=1"
				if fault == 100 {
					kind = "i<=4000"
				}
				c := cpu()
				x := lsn()
				start := time.Now()
				sql("insert into exp_events select i,case when " + kind + " then 'cleanup' else 'video' end,i,1,jsonb_build_object('id',i,'body',repeat('x',160)),now()" + fields + " from generate_series(1,8000)i")
				insert := ms(start)
				sql("analyze exp_events")
				start = time.Now()
				a := phase(mode, fault, false)
				elapsed := ms(start)
				first := wal(x)
				pending := count("select (select count(*) from exp_events)+(select count(*) from exp_retries)")
				assert(int(pending)+a.acked == total, "first phase accounting")
				var b stage
				var recovery float64
				if pending > 0 {
					start = time.Now()
					b = phase(mode, fault, true)
					recovery = ms(start)
				}
				for id := range b.seen {
					assert(!a.seen[id], "redelivery after success")
				}
				assert(a.acked+b.acked == total && count("select (select count(*) from exp_events)+(select count(*) from exp_retries)") == 0, "pending after recovery")
				w := wal(x)
				used := float64(cpu()-c) / 1000
				fmt.Fprintf(f, "%d,%s,%d,%.2f,%.2f,%d,%d,%d,%d,%d,%.2f,%d,%.1f,%d,%d,%d\n", round, mode, fault, insert, elapsed, a.acked, a.healthy, a.tries, a.retried, pending, recovery, b.acked, used, w, first, a.batches)
			}
		}
		logf("outbox round %d complete", round)
	}
}
