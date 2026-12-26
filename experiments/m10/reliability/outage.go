package main

import (
	"fmt"
	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"os"
	"time"
)

// The supervising lab script stops and restarts only its own disposable Postgres.
func outage() {
	manual := newKafka(kgo.RecordPartitioner(kgo.ManualPartitioner()))
	defer manual.Close()
	const n = 300
	var rows []*kgo.Record
	for i := range n {
		rows = append(rows, &kgo.Record{Topic: "replay", Partition: 1, Value: []byte(fmt.Sprint(i))})
	}
	must(manual.ProduceSync(ctx, rows...).FirstErr())
	group := "outage-" + uuid.NewString()
	join := func() *kgo.Client {
		return newKafka(kgo.ConsumerGroup(group), kgo.ConsumeTopics("replay"), kgo.ConsumeResetOffset(kgo.NewOffset().At(rows[0].Offset)), kgo.DisableAutoCommit(), kgo.FetchMaxWait(100*time.Millisecond))
	}
	read := func(c *kgo.Client) []*kgo.Record {
		var batch []*kgo.Record
		for len(batch) < n {
			for _, r := range fetch(c, 1) {
				if r.Partition == 1 {
					assert(r.Offset == rows[0].Offset+int64(len(batch)), "offset gap")
					batch = append(batch, r)
				}
			}
		}
		return batch
	}
	sql("drop table if exists exp_normal;create table exp_normal(id bigint primary key)")
	c := join()
	read(c)
	before := count("select count(*) from exp_dead")
	f := file("outage")
	defer f.Close()
	fmt.Fprintln(f, "phase,offsets_advanced,archived,processed")
	signal := os.Getenv("LAB_DIR")
	must(os.WriteFile(signal+"/ready", []byte("ready"), 0600))
	deadline := time.Now().Add(35 * time.Second)
	for {
		if _, e := os.Stat(signal + "/down"); e == nil {
			break
		}
		assert(time.Now().Before(deadline), "fixture not stopped")
		time.Sleep(50 * time.Millisecond)
	}
	for range 3 {
		assert(db.Ping(ctx) != nil, "expected database outage")
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Fprintln(f, "pg_offline,0,0,0")
	c.Close()
	must(os.WriteFile(signal+"/resume", []byte("ok"), 0600))
	for db.Ping(ctx) != nil {
		assert(time.Now().Before(deadline), "database did not recover")
		time.Sleep(200 * time.Millisecond)
	}
	c = join()
	defer c.Close()
	batch := read(c)
	ids := make([]int64, len(batch))
	for i, r := range batch {
		ids[i] = r.Offset
	}
	sql("insert into exp_normal select unnest($1::bigint[]) on conflict do nothing", ids)
	must(c.CommitRecords(ctx, batch[n-1]))
	assert(count("select count(*) from exp_normal") == n && count("select count(*) from exp_dead") == before, "normal events lost or quarantined")
	fmt.Fprintln(f, "pg_restored,300,0,300")
}
