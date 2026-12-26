package main

import (
	"bytes"
	"fmt"
	"github.com/twmb/franz-go/pkg/kgo"
	"strconv"
	"time"
)

func dlqBench() {
	f := file("dlq")
	defer f.Close()
	fmt.Fprintln(f, "round,sink,batch,unique,submitted,stored,write_ms,attempts_sec,scan_ms,wal_bytes")
	manual := newKafka(kgo.RecordPartitioner(kgo.ManualPartitioner()))
	defer manual.Close()
	must(manual.ProduceSync(ctx, &kgo.Record{Topic: "dead", Value: []byte("warm")}).FirstErr())
	raw := func(i int) []byte { return append([]byte(fmt.Sprintf("%09d", i)), bytes.Repeat([]byte{0xff}, 503)...) }
	for round := 1; round <= 3; round++ {
		for _, size := range []int{1, 100} {
			n := 600
			if size == 100 {
				n = 6000
			}
			for i := range 2 {
				sink := []string{"pg", "kafka"}[(i+round)%2]
				sql("drop table if exists exp_archive;create table exp_archive(g text,src text,p integer,off bigint,raw bytea,reason text,primary key(g,src,p,off))")
				submitted := n + n/10
				var records []*kgo.Record
				for j := 0; j < submitted; j++ {
					id := j % n
					records = append(records, &kgo.Record{Topic: "dead", Partition: 0, Key: []byte(fmt.Sprintf("trial|inbox|0|%d", id)), Value: raw(id), Headers: []kgo.RecordHeader{{Key: "reason", Value: []byte("json")}}})
				}
				x := lsn()
				start := time.Now()
				for j := 0; j < submitted; j += size {
					if sink == "pg" {
						ids := make([]int64, size)
						payload := make([][]byte, size)
						for k, r := range records[j : j+size] {
							ids[k] = int64((j + k) % n)
							payload[k] = r.Value
						}
						sql("insert into exp_archive select 'trial','inbox',0,id,b,'json' from unnest($1::bigint[],$2::bytea[]) t(id,b) on conflict do nothing", ids, payload)
					} else {
						must(manual.ProduceSync(ctx, records[j:j+size]...).FirstErr())
					}
				}
				written := ms(start)
				w := wal(x)
				seen := map[int]bool{}
				var stored int
				start = time.Now()
				if sink == "pg" {
					rows, e := db.Query(ctx, "select off,raw from exp_archive order by off")
					must(e)
					for rows.Next() {
						var id int
						var b []byte
						must(rows.Scan(&id, &b))
						assert(bytes.Equal(raw(id), b), "pg bytes")
						seen[id] = true
						stored++
					}
					must(rows.Err())
					rows.Close()
				} else {
					c := newKafka(kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{"dead": {0: kgo.NewOffset().At(records[0].Offset)}}))
					rows := fetch(c, submitted)
					for j, r := range rows {
						id, e := strconv.Atoi(string(r.Value[:9]))
						must(e)
						assert(id == j%n && bytes.Equal(r.Value, raw(id)) && bytes.Equal(r.Key, records[j].Key), "kafka bytes")
						seen[id] = true
						stored++
					}
					c.Close()
				}
				scan := ms(start)
				assert(len(seen) == n, "DLQ loss")
				fmt.Fprintf(f, "%d,%s,%d,%d,%d,%d,%.3f,%.0f,%.3f,%d\n", round, sink, size, n, submitted, stored, written, float64(submitted)*1000/written, scan, w)
			}
		}
	}
	// Re-publish the same event ID twice after an ambiguous ACK. A unique
	// business receipt in the projection transaction must absorb the replay.
	sql("drop table if exists exp_receipt;create table exp_receipt(event_id bigint primary key)")
	first := &kgo.Record{Topic: "replay", Partition: 0, Value: []byte("941")}
	must(manual.ProduceSync(ctx, first, &kgo.Record{Topic: "replay", Partition: 0, Value: []byte("941")}).FirstErr())
	c := newKafka(kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{"replay": {0: kgo.NewOffset().At(first.Offset)}}))
	defer c.Close()
	for _, v := range fetch(c, 2) {
		id, e := strconv.Atoi(string(v.Value))
		must(e)
		sql("insert into exp_receipt values($1) on conflict do nothing", id)
	}
	assert(count("select count(*) from exp_receipt") == 1, "duplicate effect")
	logf("replay: 2 deliveries, 1 business receipt")
}
