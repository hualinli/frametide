package main

import "testing"

func TestFixtureIDs(t *testing.T) {
	if id(0) <= 0 || uid(0) == uid(10000000) || id(1) <= id(0) {
		t.Fatal("unstable fixture identifiers")
	}
}
