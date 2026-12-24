package main

import (
	"math"
	"testing"
)

func TestIdempotencyScope(t *testing.T) {
	const uuid = "0123456789abcdef"
	for _, mode := range modes {
		mk := func(actor, target uint64, on int, kind string) op {
			return makeOp(mode, kind, actor, target, on, 0, "0-0", uuid, 2048)
		}
		a := mk(base, math.MaxInt64, 1, "video")
		if a.keys[5] == mk(base, math.MaxInt64, 1, "comment").keys[5] {
			t.Fatal(mode, "shared target namespace")
		}
		if a.keys[5] != mk(base, 1, 0, "video").keys[5] {
			t.Fatal(mode, "target must not be part of the operation key")
		}
		if mode != "current" {
			if a.args[8] == mk(base, math.MaxInt64, 0, "video").args[8] || a.args[8] == mk(base, math.MaxInt64-1, 1, "video").args[8] {
				t.Fatal(mode, "fingerprint collision")
			}
			b := mk(base+16, math.MaxInt64, 1, "video")
			if a.keys[5] == b.keys[5] && a.args[7] == b.args[7] {
				t.Fatal(mode, "operation must be scoped by actor")
			}
		}
	}
}
