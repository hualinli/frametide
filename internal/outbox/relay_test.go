package outbox

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type fixture struct{ acked []int64 }

func (f *fixture) Due(context.Context, string, int) ([]Event, error) {
	return []Event{{ID: 2}, {ID: 4}, {ID: 6}}, nil
}
func (f *fixture) Publish(context.Context, []Event) Result {
	return Result{Ack: []int64{6, 2}, Unavailable: errors.New("partial")}
}
func (f *fixture) Finish(_ context.Context, r Result) error { f.acked = r.Ack; return nil }
func TestPartialACK(t *testing.T) {
	f := &fixture{}
	n, err := (Relay{Store: f, Publisher: f, Batch: 200}).Once(t.Context())
	if n != 2 || err == nil || !slices.Equal(f.acked, []int64{6, 2}) {
		t.Fatal(n, err, f.acked)
	}
}
