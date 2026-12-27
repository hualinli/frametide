package main

import "testing"

func TestFixtureIDs(t *testing.T) {
	if id(0) <= 0 || uid(0) == uid(10000000) || id(1) <= id(0) {
		t.Fatal("unstable fixture identifiers")
	}
}

func TestMix(t *testing.T) {
	counts := map[string]int{}
	for i := range 100 {
		counts[route(i)]++
	}
	if len(counts) != 14 || counts["latest"] != 12 || counts["following"] != 12 || counts["watch"] != 25 || counts["upload"] != 1 {
		t.Fatal(counts)
	}
}

func TestRankBounds(t *testing.T) {
	for _, n := range []int{10000, 100000} {
		if id((4*n-1)*4) >= id(n*20) {
			t.Fatal("missing comment target")
		}
	}
}
