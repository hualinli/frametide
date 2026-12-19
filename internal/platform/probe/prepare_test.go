package probe

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestBoxOrder(t *testing.T) {
	box := func(k string, l uint32) []byte { return append(binary.BigEndian.AppendUint32(nil, l), k...) }
	all := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	mdat, moov := box("mdat", 8), box("moov", 8)
	wide := all(box("moov", 1), binary.BigEndian.AppendUint64(nil, 16))
	for _, tc := range []struct {
		b             []byte
		fast, invalid bool
	}{
		{all(moov, mdat), true, false}, {all(mdat, moov), false, false}, {all(wide, box("mdat", 0)), true, false},
		{all(moov, moov, mdat), false, true}, {box("moov", 1), false, true}, {all(mdat, box("moov", 1024)), false, true},
		{all(mdat, box("moov", 7)), false, true}, {box("mdat", 0), false, true},
	} {
		got, err := fastStart(bytes.NewReader(tc.b), int64(len(tc.b)))
		if got != tc.fast || (err != nil) != tc.invalid {
			t.Fatal(tc, got, err)
		}
	}
}
