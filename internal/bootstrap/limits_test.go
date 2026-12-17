package bootstrap

import "testing"

func TestLimits(t *testing.T) {
	t.Setenv("FT_MIN_SECONDS", "30")
	t.Setenv("FT_MAX_SECONDS", "10")
	if _, err := loadLimits(); err == nil {
		t.Fatal("inverted duration")
	}
	t.Setenv("FT_MAX_SECONDS", "301")
	if _, err := loadLimits(); err == nil {
		t.Fatal("duration beyond sandbox")
	}
	t.Setenv("FT_MAX_SECONDS", "120")
	if l, err := loadLimits(); err != nil || l.MaxSeconds != 120 {
		t.Fatal(l, err)
	}
}
