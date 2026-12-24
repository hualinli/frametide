package admission

import "testing"

func TestWatermarks(t *testing.T) {
	l := Normal
	for _, v := range []struct {
		f    float64
		want Level
	}{{.7, Warning}, {.8, High}, {.73, High}, {.9, Critical}, {.81, Critical}, {.79, High}, {.69, Warning}, {.64, Normal}} {
		l = next(l, v.f)
		if l != v.want {
			t.Fatal(v, l)
		}
	}
	f, e := ratio("used_memory:95\r\nmaxmemory:100\r\nmem_not_counted_for_evict:10\r\n")
	if e != nil || f != .85 {
		t.Fatal(f, e)
	}
	if _, e = ratio("maxmemory:0\r\n"); e == nil {
		t.Fatal("unknown capacity")
	}
}
