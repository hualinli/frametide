package verify

import (
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"os"
	"sort"
	"sync"
	"testing"
	"time"
)

const n = 3072
const parallel = 16

func mix(x uint64) uint64 {
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}
func execSQL(db *pgxpool.Pool, q string, args ...any) { _, e := db.Exec(ctx, q, args...); check(e) }
func TestCounters(t *testing.T)                       { trial(t, false) }
func TestLazy(t *testing.T)                           { trial(t, true) }
func trial(t *testing.T, lazy bool) {
	db := database(t)
	for _, file := range []string{"000001_users.up.sql", "000005_social.up.sql"} {
		b, e := os.ReadFile(file)
		check(e)
		execSQL(db, string(b))
	}
	execSQL(db, `INSERT INTO users(id,username,password_hash,created_at)
 SELECT i,'u'||i,'-',now() FROM generate_series(1,5000) i;
 CREATE TABLE counts(target bigint REFERENCES users(id),shard int,n bigint NOT NULL,PRIMARY KEY(target,shard)) WITH (fillfactor=80);`)
	name := "counter.csv"
	if lazy {
		name = "lazy.csv"
	}
	file, e := os.Create(name)
	check(e)
	defer file.Close()
	fmt.Fprintln(file, "round,hot,shards,tps,p50_ms,p95_ms,p99_ms,lock_sample_pct,peak_waiters,wal_B_per_tx,read_median_us")
	modes := []int{0, 1, 16, 64}
	for r := 0; r < 3; r++ {
		for i := range modes {
			for j := 0; j < 2; j++ {
				hot := (j+r)%2 == 1
				shards := modes[(i+r)%4]
				res := bench(db, hot, shards, lazy)
				t.Log(r+1, res)
				fmt.Fprintf(file, "%d,%s\n", r+1, res)
			}
		}
	}
}
func bench(db *pgxpool.Pool, hot bool, shards int, lazy bool) string {
	execSQL(db, "TRUNCATE follows,counts")
	targets := 256
	if hot {
		targets = 1
	}
	if shards > 0 && !lazy {
		execSQL(db, `INSERT INTO counts SELECT i,j,0 FROM generate_series(1,$1::int) i CROSS JOIN generate_series(0,$2::int-1) j`, targets, shards)
		execSQL(db, "ANALYZE counts")
	}
	// Each actor is unique. Keep the M4 actor lock and both FK checks.
	// Omit idempotency and quota queries shared by all paths.
	run := func(c *pgxpool.Conn, i int) {
		target := 1 + i%targets
		actor := 1000 + i
		tx, e := c.Begin(ctx)
		check(e)
		_, e = tx.Exec(ctx, "SELECT id FROM users WHERE id=$1 FOR NO KEY UPDATE", actor)
		check(e)
		_, e = tx.Exec(ctx, "INSERT INTO follows(follower_id,followee_id,created_at) VALUES($1,$2,$3)", actor, target, time.Now())
		check(e)
		if shards != 0 {
			shard := int(mix(uint64(actor)) % uint64(shards))
			stmt := "UPDATE counts SET n=n+1 WHERE target=$1 AND shard=$2"
			if lazy {
				stmt = "INSERT INTO counts(target,shard,n) VALUES($1,$2,1) ON CONFLICT(target,shard) DO UPDATE SET n=counts.n+1"
			}
			tag, e := tx.Exec(ctx, stmt, target, shard)
			check(e)
			if tag.RowsAffected() != 1 {
				panic("missing counter")
			}
		}
		check(tx.Commit(ctx))
	}
	conns := make([]*pgxpool.Conn, parallel)
	for i := range conns {
		c, e := db.Acquire(ctx)
		check(e)
		conns[i] = c
		defer c.Release()
		run(c, n+i)
	}
	execSQL(db, "TRUNCATE follows")
	if lazy {
		execSQL(db, "TRUNCATE counts")
	} else if shards > 0 {
		execSQL(db, "UPDATE counts SET n=0 WHERE n>0")
	}
	var startLSN string
	check(db.QueryRow(ctx, "SELECT pg_current_wal_insert_lsn()::text").Scan(&startLSN))
	done, stopped := make(chan struct{}), make(chan struct{})
	samples, waiting, peak := 0, 0, 0
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				var m int
				check(db.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE application_name='bench' AND wait_event_type='Lock'`).Scan(&m))
				samples++
				waiting += m
				peak = max(peak, m)
			}
		}
	}()
	times := make([]time.Duration, n)
	var wg sync.WaitGroup
	start := time.Now()
	for w, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := w; i < n; i += parallel {
				now := time.Now()
				run(c, i)
				times[i] = time.Since(now)
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	close(done)
	<-stopped
	var wal int64
	check(db.QueryRow(ctx, "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1::pg_lsn)::bigint", startLSN).Scan(&wal))
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	var actual int
	check(db.QueryRow(ctx, "SELECT COUNT(*) FROM follows").Scan(&actual))
	if actual != n {
		panic("missing relations")
	}
	if shards > 0 {
		var wrong int
		check(db.QueryRow(ctx, `SELECT COUNT(*) FROM (SELECT target,sum(n) AS total FROM counts GROUP BY target) c FULL JOIN (SELECT followee_id,count(*) AS num FROM follows GROUP BY followee_id) f ON c.target=f.followee_id WHERE total IS DISTINCT FROM num`).Scan(&wrong))
		if wrong != 0 {
			panic("wrong counts")
		}
	}
	execSQL(db, "ANALYZE follows")
	execSQL(db, "ANALYZE counts")
	q := "SELECT count(*) FROM follows WHERE followee_id=1"
	if shards != 0 {
		q = "SELECT sum(n)::bigint FROM counts WHERE target=1"
	}
	var us []float64
	for j := 0; j < 32; j++ {
		var plan []struct {
			Time float64 `json:"Execution Time"`
		}
		check(db.QueryRow(ctx, "EXPLAIN (ANALYZE,TIMING OFF,FORMAT JSON) "+q).Scan(&plan))
		if j > 0 {
			us = append(us, plan[0].Time*1000)
		}
	}
	sort.Float64s(us)
	return fmt.Sprintf("%t,%d,%.0f,%.3f,%.3f,%.3f,%.2f,%d,%.1f,%.1f", hot, shards, n/elapsed.Seconds(), float64(times[n/2])/1e6, float64(times[n*95/100])/1e6, float64(times[n*99/100])/1e6, 100*float64(waiting)/float64(max(samples, 1)*parallel), peak, float64(wal)/n, us[15])
}
