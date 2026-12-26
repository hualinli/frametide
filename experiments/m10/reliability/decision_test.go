package main

import (
	"frametide/internal/interaction"
	"testing"
)

func TestReconcile(t *testing.T) {
	p := interaction.Progress{PartitionID: 2, Committed: "10-0", Epoch: 1, Fence: 9}
	for _, tc := range []struct {
		cursor       string
		epoch, fence int64
		part         int
		decision     string
	}{
		{"10-0", 1, 9, 2, "retry"}, {"11-0", 1, 9, 2, "clean"}, {"10-1", 1, 9, 2, "pause"}, {"12-0", 1, 9, 2, "pause"}, {"11-0", 2, 9, 2, "pause"}, {"11-0", 1, 10, 2, "fenced"}, {"11-0", 1, 9, 1, "pause"},
	} {
		now := interaction.Progress{PartitionID: tc.part, Committed: tc.cursor, Epoch: tc.epoch, Fence: tc.fence}
		if got := decide(p, "11-0", now); got != tc.decision {
			t.Fatalf("%+v: %s", tc, got)
		}
	}
}
