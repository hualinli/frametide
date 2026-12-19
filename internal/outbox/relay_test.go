package outbox

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type fixture struct{ acked []int64 }

func (f *fixture) Pending(context.Context, int) ([]Event, error) {
	return []Event{{ID: 2}, {ID: 4}, {ID: 6}}, nil
}
func (f *fixture) Publish(context.Context, []Event) ([]int64, error) {
	return []int64{6, 2}, errors.New("partial")
}
func (f *fixture) Confirm(_ context.Context, ids []int64) error { f.acked = ids; return nil }
func TestPartialACK(t *testing.T) {
	f := &fixture{}
	n, err := (Relay{Store: f, Publisher: f, Batch: 200}).Once(t.Context())
	if n != 2 || err == nil || !slices.Equal(f.acked, []int64{6, 2}) {
		t.Fatal(n, err, f.acked)
	}
}
