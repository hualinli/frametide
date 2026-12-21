package comment

import (
	"strings"
	"testing"
)

func TestTextAndThread(t *testing.T) {
	for _, bad := range []string{" \t\n", "bad\x00", strings.Repeat("评", 501)} {
		if _, err := normalize(bad); err == nil {
			t.Fatal("invalid accepted")
		}
	}
	body := strings.Repeat("评", 500)
	if s, e := normalize(" " + body + " "); e != nil || s != body {
		t.Fatal(e)
	}
	c := Comment{AuthorID: 2, ID: 7}
	if c.root() != 7 || !c.CanRemove(2, 1) || !c.CanRemove(1, 1) || c.CanRemove(3, 1) || c.CanRemove(0, 0) {
		t.Fatal(c)
	}
	c.RootID = 1
	c.ParentID = 5
	if c.root() != 1 {
		t.Fatal(c)
	}
}
