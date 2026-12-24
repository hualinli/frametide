package main

import "testing"

func TestQuota(t *testing.T) {
	var b budget
	if b.take(100, 100) != 10 || b.take(100, 100) != 1 || b.take(10, 100) != 0 || b.take(0, 1) != 0 {
		t.Fatal("invalid debt")
	}
}
func TestIdleAndLostHeartbeat(t *testing.T) {
	for _, kind := range []string{"C", "D"} {
		c := newControl(kind)
		for range 20 {
			c.observe(sample{sec: .5, done: 5, arrivals: 5})
		}
		if c.rate != -1 {
			t.Fatal("idle observations capped rate")
		}
		for range 6 {
			c.observe(sample{sec: .5, offline: true})
		}
		if c.rate != 0 {
			t.Fatal("stale worker did not close")
		}
		c.observe(sample{sec: .5, q: 100, done: 500, busy: true})
		if c.rate <= 0 {
			t.Fatal("failed restart")
		}
	}
}
