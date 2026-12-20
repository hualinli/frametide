package watch

import (
	"github.com/google/uuid"
	"testing"
	"time"
)

func TestCounting(t *testing.T) {
	now := time.Now().UnixMilli()
	s := Sample{SessionID: uuid.New(), VideoID: 1, Source: "latest", Started: now - 4000, Observed: now, Seq: 1}
	e := Event{Sample: s, Received: now, Duration: 8000}
	if !e.Valid() || e.Qualified() || e.Totals().Starts != 0 {
		t.Fatal(e)
	}
	frame := int64(50)
	e.FirstFrame = &frame
	e.Position = 8000
	if e.Qualified() {
		t.Fatal("seek counted as watch time")
	}
	e.Watched = 1999
	if e.Qualified() {
		t.Fatal("early view")
	}
	e.Watched++
	if !e.Qualified() {
		t.Fatal("missing view")
	}
	old := e
	e.Seq++
	e.Position = 10
	e.Replays = 1
	e.Completions = 1
	if !e.Supersedes(old) || old.Supersedes(e) || e.Supersedes(e) {
		t.Fatal("order")
	}
	var delta Totals
	delta.Apply(e.Totals(), old.Totals())
	if delta.Views != 0 || delta.Completed != 1 || delta.Replays != 1 {
		t.Fatal(delta)
	}
	e.Duration = 1000
	e.Watched = 799
	e.Finished = true
	if e.Qualified() || e.Totals().Skips != 1 {
		t.Fatal("short skip")
	}
	e.Watched = 800
	if !e.Qualified() {
		t.Fatal("short view")
	}
	e.Watched = 5000
	if e.Valid() {
		t.Fatal("inflated time")
	}
}
