package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/twmb/franz-go/pkg/kgo"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const topic = "outbox.feed"

type event struct {
	ID        int64  `json:"event_id,string"`
	Kind      string `json:"event_type"`
	Aggregate int64  `json:"aggregate_id,string"`
	Author    int64  `json:"author_id,string"`
	V         int    `json:"schema_version"`
	At        int64  `json:"first_public_us"`
}

func insert(id int64, notify bool) pgx.Tx {
	tx, e := db.Begin(ctx)
	must(e)
	x := event{id, "video.first_published", id, 1, 1, time.Now().UnixMicro()}
	b, e := json.Marshal(x)
	must(e)
	_, e = tx.Exec(ctx, "INSERT INTO published VALUES($1,$2)", id, time.UnixMicro(x.At))
	must(e)
	_, e = tx.Exec(ctx, "INSERT INTO outbox VALUES($1,$2,$3,$4,$5)", id, x.Kind, x.Aggregate, b, time.UnixMicro(x.At))
	must(e)
	if notify {
		_, e = tx.Exec(ctx, "SELECT pg_notify('outbox_ready','')")
		must(e)
	}
	return tx
}
func kafka(opts ...kgo.Opt) *kgo.Client {
	opts = append(opts, kgo.SeedBrokers(os.Getenv("BROKER")), kgo.DefaultProduceTopic(topic))
	k, err := kgo.NewClient(opts...)
	must(err)
	return k
}

type row struct {
	id   int64
	data []byte
}

func pending() []row {
	rows, e := db.Query(ctx, "SELECT id,payload FROM outbox ORDER BY id LIMIT 200")
	must(e)
	defer rows.Close()
	var out []row
	for rows.Next() {
		var x row
		must(rows.Scan(&x.id, &x.data))
		out = append(out, x)
	}
	must(rows.Err())
	return out
}
func send(k *kgo.Client, rows []row, clean bool) int64 {
	var records []*kgo.Record
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.id
		records = append(records, &kgo.Record{Key: []byte(strconv.FormatInt(r.id, 10)), Value: r.data})
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	result := k.ProduceSync(deadline, records...)
	must(result.FirstErr())
	if clean {
		sql("DELETE FROM outbox WHERE id=ANY($1)", ids)
	}
	return result[0].Record.Offset
}
func lsn() string {
	var s string
	must(db.QueryRow(ctx, "SELECT pg_current_wal_insert_lsn()::text").Scan(&s))
	return s
}
func relayBench() {
	producer := kafka()
	defer producer.Close()
	base := time.Now().UnixMicro()
	var last int64
	assert(len(pending()) == 0, "outbox not empty")
	// Lower id is deliberately committed later. Stop before send, then after broker ACK.
	delayed := insert(base, false)
	must(insert(base+1, false).Commit(ctx))
	old := pending()
	assert(len(old) == 1 && old[0].id == base+1, "unexpected uncommitted row")
	producer.Close()
	producer = kafka()
	start := send(producer, pending(), false)
	producer.Close()
	producer = kafka()
	defer producer.Close()
	must(delayed.Commit(ctx))
	must(insert(base+2, false).Rollback(ctx))
	last = send(producer, pending(), true)
	assert(last == start+1 && len(pending()) == 0, "relay retry")
	consumer := kafka(kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{topic: {0: kgo.NewOffset().At(start)}}))
	defer consumer.Close()
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	seen := map[int64]int{}
	key := "replay:" + strconv.FormatInt(base, 10)
	for seen[base]+seen[base+1] < 3 {
		f := consumer.PollRecords(c, 3)
		must(f.Err())
		for _, r := range f.Records() {
			var ev event
			must(json.Unmarshal(r.Value, &ev))
			seen[ev.ID]++
			must(push.Run(ctx, rc, []string{key}, item{ev.At, ev.ID}.member(), 500, "0").Err())
		}
	}
	assert(seen[base] == 1 && seen[base+1] == 2 && len(seen) == 2 && rc.ZCard(ctx, key).Val() == 3, "failed idempotency")
	fmt.Fprintln(os.Stderr, "PASS delayed lower ID, rollback, pre-send and post-ack restarts: Kafka 3 messages -> 2 unique candidates")
	fmt.Println("round,method,idle_queries_2s,active_queries,events,relay_batches,p50_ms,p95_ms,p99_ms,wal_bytes_per_event")
	modes := []string{"poll", "backoff", "notify"}
	for round := range 3 {
		for j := range modes {
			base += 1000
			runRelay(round+1, modes[(round+j)%3], producer, base)
		}
	}
}
func runRelay(round int, mode string, k *kgo.Client, base int64) {
	l, e := db.Acquire(ctx)
	must(e)
	defer l.Release()
	if mode == "notify" {
		_, e = l.Exec(ctx, "LISTEN outbox_ready")
		must(e)
		defer l.Exec(ctx, "UNLISTEN *")
	}
	const n = 160
	var starts sync.Map
	var queries atomic.Int64
	var samples []time.Duration
	batches := 0
	finish := make(chan struct{})
	go func() {
		defer close(finish)
		delay := 5 * time.Millisecond
		for len(samples) < n {
			queries.Add(1)
			rows := pending()
			if len(rows) == 0 {
				switch mode {
				case "poll":
					time.Sleep(50 * time.Millisecond)
				case "backoff":
					time.Sleep(delay)
					delay = min(250*time.Millisecond, 2*delay)
				case "notify":
					t, cancel := context.WithTimeout(ctx, time.Second)
					_, err := l.Conn().WaitForNotification(t)
					cancel()
					if err != nil && !pgxTimeout(err) {
						panic(err)
					}
				}
				continue
			}
			delay = 5 * time.Millisecond
			send(k, rows, true)
			completed := time.Now()
			batches++
			for _, r := range rows {
				sent, ok := starts.Load(r.id)
				assert(ok, "unexpected outbox row")
				samples = append(samples, completed.Sub(sent.(time.Time)))
			}
		}
	}()
	time.Sleep(2 * time.Second)
	idle := queries.Load()
	before := lsn()
	for i := range n {
		id := base + int64(i)
		tx := insert(id, mode == "notify")
		starts.Store(id, time.Now())
		must(tx.Commit(ctx))
		if i%40 == 39 && i < n-1 {
			time.Sleep(390 * time.Millisecond)
		} else {
			time.Sleep(time.Duration((i*17)%13+3) * time.Millisecond)
		}
	}
	select {
	case <-finish:
	case <-time.After(10 * time.Second):
		panic("relay timeout")
	}
	var wal int64
	must(db.QueryRow(ctx, "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1::pg_lsn)::bigint", before).Scan(&wal))
	fmt.Printf("%d,%s,%d,%d,%d,%d,%.2f,%.2f,%.2f,%.0f\n", round, mode, idle, queries.Load()-idle, len(samples), batches, quant(samples, 50), quant(samples, 95), quant(samples, 99), float64(wal)/n)
}
func pgxTimeout(e error) bool { return errors.Is(e, context.DeadlineExceeded) || pgconn.Timeout(e) }
