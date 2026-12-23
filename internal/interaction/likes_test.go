package interaction

import (
	"context"
	"testing"
	"time"
)

func TestChain(t *testing.T) {
	p := Progress{Epoch: Epoch, Committed: "100-9", PartitionID: Partition(1)}
	e := Event{ID: "100-10", Prev: p.Committed, Actor: 1, Target: 1, At: time.Now()}
	if VideoLikes.Validate(p, []Event{e}) != nil {
		t.Fatal("numeric order")
	}
	for _, id := range []string{"100-9", "99-99", "bad"} {
		v := e
		v.ID = id
		if VideoLikes.Validate(p, []Event{v}) == nil {
			t.Fatal(id)
		}
	}
	e.Prev = "100-8"
	if VideoLikes.Validate(p, []Event{e}) == nil {
		t.Fatal("gap")
	}
}

type archive struct{ History }

func (archive) Likes(_ context.Context, _ int64, p Page) ([]Entry, error) {
	if p.Limit != 4 {
		panic("missing backfill")
	}
	return []Entry{{3, time.Unix(3, 0)}, {2, time.Unix(2, 0)}, {1, time.Unix(1, 0)}}, nil
}

type overlay struct{ Online }

func (overlay) Pending(context.Context, int64) (map[int64]Event, error) {
	return map[int64]Event{3: {On: false}, 1: {On: true, At: time.Unix(4, 0)}}, nil
}
func TestMerge(t *testing.T) {
	rows, e := (Likes{archive{}, overlay{}}).List(t.Context(), 1, Page{Limit: 2})
	if e != nil || len(rows) != 2 || rows[0].VideoID != 1 || rows[1].VideoID != 2 {
		t.Fatal(rows, e)
	}
}

func TestRouting(t *testing.T) {
	p := Progress{Epoch: Epoch, Committed: "0-0", PartitionID: Partition(2)}
	events := []Event{{ID: "1-0", Prev: "0-0", Actor: 1, Target: 2, At: time.Now()}}
	if CommentLikes.Validate(p, events) != nil || VideoLikes.Validate(p, events) != ErrGap {
		t.Fatal("misrouted event")
	}
}
