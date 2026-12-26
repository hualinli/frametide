package kafka

import (
	"context"
	"errors"
	"frametide/internal/delivery"
	"github.com/twmb/franz-go/pkg/kgo"
	"testing"
)

type sink struct {
	err error
	n   int
}

func (s *sink) Save(context.Context, string, *kgo.Record, string, int) error { s.n++; return s.err }
func TestContiguousPrefix(t *testing.T) {
	rows := []*kgo.Record{{Offset: 1}, {Offset: 2, Value: []byte("bad")}, {Offset: 3}}
	a := &sink{err: errors.New("disk")}
	c := Consumer{Archive: a, Handle: func(_ context.Context, v []byte) error {
		if len(v) > 0 {
			return delivery.Invalid("bad")
		}
		return nil
	}}
	res := c.process(t.Context(), partition{}, rows, retry{})
	if res.last != rows[0] || res.failed != rows[1] {
		t.Fatal(res)
	}
	a.err = nil
	res = c.process(t.Context(), partition{}, rows[1:], retry{})
	if res.last != rows[2] || res.failed != nil || a.n != 2 {
		t.Fatal(res)
	}
	c.Handle = func(context.Context, []byte) error { return errors.New("unavailable") }
	res = c.process(t.Context(), partition{}, rows, retry{offset: 1, attempts: 90})
	if res.last != nil || a.n != 2 {
		t.Fatal("dependency archived")
	}
	c.Handle = func(context.Context, []byte) error { return delivery.RecordError{Code: "specific"} }
	res = c.process(t.Context(), partition{}, rows, retry{offset: 1, attempts: 4})
	if res.last != rows[0] || res.failed != rows[1] || a.n != 3 {
		t.Fatal(res)
	}
}
