package main

import (
	"strings"
	"testing"
)

func TestKeyScope(t *testing.T) {
	for _, m := range models {
		k := m.key(base, 7, "c")
		if k == m.key(base, 8, "c") || k == m.key(base, 7, "v") || !strings.Contains(k, "{7}") {
			t.Fatal(m.name, "scope")
		}
		if m.buckets == 0 && k == m.key(base+1, 7, "c") {
			t.Fatal(m.name, "actor collision")
		}
		if pack(base) == pack(base+1) {
			t.Fatal("lost Snowflake precision")
		}
	}
}
