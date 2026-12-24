package main

import "testing"

func TestEnvelope(t *testing.T) {
	var b bucket
	for range 20 {
		if !b.allow(0) {
			t.Fatal("initial burst")
		}
	}
	if b.allow(0) || b.allow(9999) || !b.allow(10000) {
		t.Fatal("wrong refill or rejected request charged")
	}
	if !b.allow(5000000) {
		t.Fatal("idle bucket")
	}
}
func TestTryAcquire(t *testing.T) {
	ch := make(chan struct{}, 1)
	if !enter(ch) || enter(ch) {
		t.Fatal("capacity")
	}
	<-ch
	if !enter(ch) {
		t.Fatal("release")
	}
}
