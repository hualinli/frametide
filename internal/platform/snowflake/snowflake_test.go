package snowflake

import (
	"math"
	"sync"
	"testing"
	"time"
)

func TestBounds(t *testing.T) {
	for _, node := range []int64{-1, 1024} {
		if _, err := New(node); err == nil {
			t.Errorf("accepted invalid node %d", node)
		}
	}
	g, err := New(1023)
	if err != nil {
		t.Fatal(err)
	}
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	now := epoch - 1
	g.now = func() time.Time { return time.UnixMilli(now) }
	if _, err := g.Next(); err == nil {
		t.Fatal("accepted time before epoch")
	}
	now = epoch
	if id, err := g.Next(); err != nil || id != 1023<<12 {
		t.Fatalf("first millisecond: id=%d err=%v", id, err)
	}
	now = epoch + (1 << 41) - 1
	for seq := int64(0); seq < 4096; seq++ {
		if id, err := g.Next(); err != nil || id != math.MaxInt64-4095+seq {
			t.Fatalf("last millisecond: seq=%d id=%d err=%v", seq, id, err)
		}
	}
	now++
	if _, err := g.Next(); err == nil {
		t.Fatal("accepted timestamp requiring more than 41 bits")
	}
}

func TestRollbackAndSequenceExhaustion(t *testing.T) {
	g, err := New(0)
	if err != nil {
		t.Fatal(err)
	}
	now := epochMS + 1
	g.now = func() time.Time { return time.UnixMilli(now) }
	for seq := int64(0); seq < 4096; seq++ {
		if seq == 1 {
			now--
			if _, err := g.Next(); err == nil {
				t.Fatal("accepted clock rollback")
			}
			now++
		}
		if id, err := g.Next(); err != nil || id != (1<<22)+seq {
			t.Fatalf("seq=%d id=%d err=%v", seq, id, err)
		}
	}
	// First observation still has a full sequence, then the clock advances.
	g.now = func() time.Time {
		current := now
		now++
		return time.UnixMilli(current)
	}
	if id, err := g.Next(); err != nil || id != 2<<22 {
		t.Fatalf("after exhaustion: id=%d err=%v", id, err)
	}
}

func TestConcurrentNext(t *testing.T) {
	g, err := New(7)
	if err != nil {
		t.Fatal(err)
	}
	const workers, perWorker = 16, 512
	ids := make(chan int64, workers*perWorker)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range perWorker {
				id, err := g.Next()
				if err != nil {
					t.Error(err)
					return
				}
				ids <- id
			}
		})
	}
	wg.Wait()
	close(ids)
	seen := make(map[int64]bool, workers*perWorker)
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate ID %d", id)
		}
		seen[id] = true
	}
}
