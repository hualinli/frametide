package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
)

func newKafka(opts ...kgo.Opt) *kgo.Client {
	c, e := kgo.NewClient(append([]kgo.Opt{kgo.SeedBrokers(broker)}, opts...)...)
	must(e)
	return c
}
func unavailable() {
	f := file("topic")
	defer f.Close()
	fmt.Fprintln(f, "round,mode,healthy_acks,healthy_ms,failed_ms")
	for round := 1; round <= 3; round++ {
		for _, mode := range []string{"combined", "independent"} {
			c := newKafka(kgo.RecordDeliveryTimeout(1200*time.Millisecond), kgo.RecordRetries(2))
			must(c.ProduceSync(ctx, &kgo.Record{Topic: "video", Value: []byte("warm")}).FirstErr())
			miss := &kgo.Record{Topic: "absent", Value: []byte("invalid route")}
			var good []*kgo.Record
			for range 200 {
				good = append(good, &kgo.Record{Topic: "video", Value: []byte("healthy")})
			}
			t := time.Now()
			var first, end float64
			if mode == "combined" {
				results := c.ProduceSync(ctx, append(good, miss)...)
				first = ms(t)
				end = first
				for _, r := range results {
					assert((r.Err != nil) == (r.Record.Topic == "absent"), "delivery mismatch")
				}
			} else {
				done := make(chan error, 1)
				c.Produce(ctx, miss, func(_ *kgo.Record, e error) { done <- e })
				must(c.ProduceSync(ctx, good...).FirstErr())
				first = ms(t)
				assert(<-done != nil, "missing topic accepted")
				end = ms(t)
			}
			fmt.Fprintf(f, "%d,%s,200,%.2f,%.2f\n", round, mode, first, end)
			c.Close()
		}
	}
}
func fetch(c *kgo.Client, n int) []*kgo.Record {
	work, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var rows []*kgo.Record
	for len(rows) < n {
		poll := c.PollRecords(work, n-len(rows))
		must(poll.Err())
		must(work.Err())
		rows = append(rows, poll.Records()...)
	}
	return rows
}
func kafkaBench() {
	unavailable()
	sql("drop table if exists exp_dead;create table exp_dead (grp text,topic text,p int,off bigint,reason text,raw bytea,primary key(grp,topic,p,off))")
	group := "trial-" + uuid.NewString()
	manual := newKafka(kgo.RecordPartitioner(kgo.ManualPartitioner()))
	defer manual.Close()
	const per = 1000
	var input []*kgo.Record
	for p := range 3 {
		for i := range per {
			value := []byte(fmt.Sprintf(`{"id":%d,"version":1}`, p*per+i+1))
			if p == 0 {
				switch i {
				case 0:
					value = []byte{0xff, 0, 1}
				case 1:
					value = []byte(`{"version":99}`)
				case 2:
					value = []byte(`{"version":1,"id":-3}`)
				}
			}
			input = append(input, &kgo.Record{Topic: "inbox", Partition: int32(p), Value: value})
		}
	}
	must(manual.ProduceSync(ctx, input...).FirstErr())
	base := input[0].Offset
	for p := range 3 {
		assert(input[p*per].Offset == base, "fixture needs equally sized partitions")
	}
	join := func() *kgo.Client {
		return newKafka(kgo.ConsumerGroup(group), kgo.ConsumeTopics("inbox"), kgo.ConsumeResetOffset(kgo.NewOffset().At(base)), kgo.DisableAutoCommit(), kgo.FetchMaxWait(100*time.Millisecond))
	}
	c := join()
	var parts [3][]*kgo.Record
	for _, r := range fetch(c, len(input)) {
		parts[r.Partition] = append(parts[r.Partition], r)
	}
	for p := range parts {
		assert(len(parts[p]) == per && parts[p][0].Offset == base, "inbox ordering")
	}
	f := file("kafka")
	defer f.Close()
	fmt.Fprintln(f, "phase,partition,handled,archived,offset_committed,elapsed_ms")
	// Dependency outage: transaction is rolled back; never commit Kafka offset.
	tx, e := db.Begin(ctx)
	must(e)
	const insert = "insert into exp_dead values($1,$2,$3,$4,$5,$6) on conflict do nothing"
	poison := parts[0][0]
	_, e = tx.Exec(ctx, insert, group, "inbox", 0, base, "json", poison.Value)
	must(e)
	must(tx.Rollback(ctx))
	assert(count("select count(*) from exp_dead") == 0, "failed archive leaked")
	fmt.Fprintln(f, "archive_rollback,0,0,0,no,0")
	archive := func(r *kgo.Record, kind string) { sql(insert, group, r.Topic, r.Partition, r.Offset, kind, r.Value) }
	// Partition 0 waits on its sink while the other two continue.
	t := time.Now()
	type result struct {
		p        int
		duration float64
	}
	done := make(chan result, 3)
	var wg sync.WaitGroup
	for p := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if p == 0 {
				time.Sleep(400 * time.Millisecond)
				archive(poison, "json") // stop before offset commit
			} else {
				for j, r := range parts[p] {
					assert(r.Offset == base+int64(j) && json.Valid(r.Value), "record")
				}
				must(c.CommitRecords(ctx, parts[p][per-1]))
			}
			done <- result{p, ms(t)}
		}()
	}
	wg.Wait()
	for range 3 {
		x := <-done
		if x.p == 0 {
			fmt.Fprintf(f, "archive_then_stop,0,0,1,no,%.2f\n", x.duration)
		} else {
			fmt.Fprintf(f, "independent,%d,1000,0,yes,%.2f\n", x.p, x.duration)
		}
	}
	c.Close()
	c = join()
	defer c.Close()
	received := fetch(c, per)
	t = time.Now()
	ok := 0
	for j, r := range received {
		assert(r.Partition == 0 && r.Offset == base+int64(j), "rejoin skipped or duplicated an offset")
		var msg struct{ ID, Version int }
		switch {
		case json.Unmarshal(r.Value, &msg) != nil:
			archive(r, "json")
		case msg.Version != 1:
			archive(r, "version")
		case msg.ID < 0:
			// Simulated deterministic handler failure, bounded retries with shortened delays.
			for i := range 3 {
				time.Sleep((1 << i) * time.Millisecond)
			}
			archive(r, "permanent")
		default:
			ok++
		}
	}
	must(c.CommitRecords(ctx, received[per-1]))
	assert(ok == per-3 && count("select count(*) from exp_dead") == 3 && count("select count(*) from exp_dead where raw=$1", poison.Value) == 1, "DLQ replay")
	fmt.Fprintf(f, "resume,0,%d,3,yes,%.2f\n", ok, ms(t))
	// Rejoin again with a marker in each partition to verify broker offsets.
	c.Close()
	var markers []*kgo.Record
	for p := range 3 {
		markers = append(markers, &kgo.Record{Topic: "inbox", Partition: int32(p), Value: []byte("marker")})
	}
	must(manual.ProduceSync(ctx, markers...).FirstErr())
	end := join()
	defer end.Close()
	for _, m := range fetch(end, 3) {
		assert(m.Offset == base+per && string(m.Value) == "marker", "unexpected replay")
	}
	fmt.Fprintln(f, "final_markers,all,3,0,verified,0")
	logf("Kafka rejoin and archive integrity passed, %s", os.Args[1])
}
