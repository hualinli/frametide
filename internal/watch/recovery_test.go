package watch

import (
	"context"
	"errors"
	"frametide/internal/delivery"
	"github.com/twmb/franz-go/pkg/kgo"
	"testing"
)

type exampleProjection struct {
	processed []int64
	offline   bool
	calls     int
}

func (p *exampleProjection) Apply(_ context.Context, b []Event) error {
	p.calls++
	if p.offline {
		return errors.New("offline")
	}
	for _, e := range b {
		if e.VideoID == 2 {
			return delivery.Invalid("missing")
		}
	}
	for _, e := range b {
		p.processed = append(p.processed, e.VideoID)
	}
	return nil
}

type exampleArchive struct{ offset int64 }

func (a *exampleArchive) Save(_ context.Context, _ string, r *kgo.Record, _ string, _ int) error {
	a.offset = r.Offset
	return nil
}
func TestSplitOnlyKnownBadData(t *testing.T) {
	a := &exampleArchive{}
	k := Kafka{Archive: a}
	p := &exampleProjection{offline: true}
	rows := []Event{{Sample: Sample{VideoID: 1}}, {Sample: Sample{VideoID: 2}}, {Sample: Sample{VideoID: 3}}}
	raw := []*kgo.Record{{Offset: 10}, {Offset: 11}, {Offset: 12}}
	if k.project(t.Context(), p, rows, raw) == nil || p.calls != 1 || a.offset != 0 {
		t.Fatal("split infrastructure failure")
	}
	p.offline = false
	if err := k.project(t.Context(), p, rows, raw); err != nil || a.offset != 11 || len(p.processed) != 2 || p.processed[0] != 1 || p.processed[1] != 3 {
		t.Fatal(err, a, p)
	}
}
