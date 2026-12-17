package video

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestNormalize(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1600, 800))); err != nil {
		t.Fatal(err)
	}
	data, w, h, err := normalize(buf.Bytes())
	if err != nil || w != 1280 || h != 640 {
		t.Fatal(w, h, err)
	}
	if _, err = jpeg.Decode(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{nil, []byte("bad"), make([]byte, MaxCoverBytes+1)} {
		if _, _, _, err := normalize(bad); err == nil {
			t.Fatal("invalid accepted")
		}
	}
}
func TestText(t *testing.T) {
	v := Video{Version: 1, AuthorID: 1, Status: Draft}
	if v.Edit(1, 1, "  ", "", time.Now()) != nil {
		t.Fatal("empty draft")
	}
	v.Status = Published
	if v.Edit(1, 2, "  ", "", time.Now()) == nil || v.Edit(1, 2, strings.Repeat("帧", 101), "", time.Now()) == nil || v.Edit(1, 2, "好", strings.Repeat("a", 2001), time.Now()) == nil {
		t.Fatal("invalid text")
	}
	if v.Edit(1, 2, strings.Repeat("帧", 100), "", time.Now()) != nil {
		t.Fatal("boundary")
	}
}
