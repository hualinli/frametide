package pressure

import (
	"testing"
	"time"
)

func TestTransitions(t *testing.T) {
	var c Controller
	sample := func(n, q int, age time.Duration) int { return c.Observe(Sample{time.Second / 2, n, q, age}) }
	for range 10 {
		if sample(1, 0, 0) != Normal {
			t.Fatal("idle cap")
		}
	}
	if sample(500, 1200, time.Second) != Normal || sample(500, 1200, time.Second) != 800 {
		t.Fatal("enter")
	}
	if sample(490, 1200, time.Second) != 800 {
		t.Fatal("deadband")
	}
	for range 4 {
		if sample(100, 0, 0) != 800 {
			t.Fatal("early exit")
		}
	}
	if sample(100, 0, 0) != Normal {
		t.Fatal("did not recover")
	}
	for range 5 {
		sample(0, 30, time.Second)
	}
	if sample(0, 30, time.Second) != Stop {
		t.Fatal("stuck worker")
	}
	if sample(30, 0, 0) != Normal {
		t.Fatal("no progress after restart")
	}
}
