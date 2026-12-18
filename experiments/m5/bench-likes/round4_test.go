package main

import (
	"encoding/csv"
	"os"
	"testing"
)

// Repeat the third round's order without concurrent builds.
func TestRepeat(t *testing.T) {
	if os.Getenv("BENCH_REPEAT") != "1" {
		t.Skip("set BENCH_REPEAT=1")
	}
	f, err := os.Create("repeat.csv")
	must(err)
	defer f.Close()
	out := csv.NewWriter(f)
	for _, mode := range []string{"pair", "user", "video"} {
		for _, hot := range []bool{false, true} {
			trial(4, mode, hot, out)
		}
	}
}
