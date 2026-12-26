package interaction

import (
	"context"
	"frametide/internal/counter"
	"io"
	"testing"
)

type uncertain struct {
	Projection
	reads, writes int
}

func (u *uncertain) Apply(context.Context, Progress, []Event) ([]counter.Snapshot, error) {
	u.writes++
	return nil, io.ErrUnexpectedEOF
}
func (u *uncertain) Position(context.Context, int) (Progress, error) {
	u.reads++
	if u.reads < 4 {
		return Progress{}, io.EOF
	}
	return Progress{Committed: "2-0"}, nil
}
func TestUncertainCommit(t *testing.T) {
	u := &uncertain{}
	b := partition{p: Progress{Committed: "1-0"}, batch: []Event{{ID: "2-0"}}, phase: applying}
	for range 4 {
		if n, e := b.step(t.Context(), Worker{DB: u}); n != 0 || e == nil || b.phase != reconciling {
			t.Fatal(n, e, b.phase)
		}
	}
	if n, e := b.step(t.Context(), Worker{DB: u}); n != 1 || e != nil || u.writes != 1 || b.phase != cleaning || b.p.Committed != "2-0" {
		t.Fatal(n, e, b.phase)
	}
}
func TestReconcile(t *testing.T) {
	b := partition{p: Progress{Committed: "1-0"}, batch: []Event{{ID: "3-0"}}}
	for p, want := range map[Progress]phase{{Committed: "1-0"}: applying, {Committed: "3-0"}: cleaning, {Committed: "2-0"}: paused, {Epoch: 1}: paused, {Fence: 2}: fenced} {
		if got := b.reconcile(p); got != want {
			t.Fatal(got, want)
		}
	}
}
