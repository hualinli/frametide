package main

import "testing"

func TestPartitionWidth(t *testing.T) {
	for mode, want := range map[string]int{"target": 1, "stripe": 4, "user": 16} {
		parts := map[int]bool{}
		for u := 1; u <= 4096; u++ {
			p := route(mode, u, 12345)
			if p < 0 || p >= 16 {
				t.Fatal(mode, p)
			}
			parts[p] = true
		}
		if len(parts) != want {
			t.Fatal(mode, len(parts))
		}
	}
}
