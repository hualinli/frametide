// Isolated M10.2 prototypes. Use lab.py to supply random fixture credentials.
package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"os"
	"time"
)

var ctx = context.Background()
var db *pgxpool.Pool
var producer *kgo.Client
var broker string

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func sql(q string, args ...any) { _, err := db.Exec(ctx, q, args...); must(err) }
func count(q string, args ...any) int64 {
	var n int64
	must(db.QueryRow(ctx, q, args...).Scan(&n))
	return n
}
func lsn() string {
	var x string
	must(db.QueryRow(ctx, "select pg_current_wal_insert_lsn()::text").Scan(&x))
	return x
}
func wal(x string) int64 {
	return count("select pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1::pg_lsn)::bigint", x)
}
func pgURL() string {
	return "postgres://frametide:" + os.Getenv("FT_DEV_PASSWORD") + "@127.0.0.1:" + os.Getenv("LAB_PG") + "/frametide?sslmode=disable"
}
func main() {
	if len(os.Args) != 2 || os.Getenv("LAB_CONTAINER") == "" {
		panic("use lab.py")
	}
	var e error
	db, e = pgxpool.New(ctx, pgURL())
	must(e)
	defer db.Close()
	broker = "127.0.0.1:" + os.Getenv("LAB_KAFKA")
	producer, e = kgo.NewClient(kgo.SeedBrokers(broker), kgo.RecordDeliveryTimeout(10*time.Second), kgo.RequiredAcks(kgo.AllISRAcks()))
	must(e)
	defer producer.Close()
	switch os.Args[1] {
	case "outbox", "variants":
		outboxBench()
	case "outage":
		outage()
	case "scale":
		scale()
	case "production", "likes", "continuous":
		likesBench()
	case "kafka":
		kafkaBench()
	case "dlq":
		dlqBench()
	default:
		panic("unknown")
	}
}
func ms(t time.Time) float64    { return float64(time.Since(t)) / 1e6 }
func file(name string) *os.File { f, e := os.Create(name + ".csv"); must(e); return f }
func assert(ok bool, reason string) {
	if !ok {
		panic(reason)
	}
}
func logf(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }
