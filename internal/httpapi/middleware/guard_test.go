package middleware

import "testing"

func TestClasses(t *testing.T) {
	for path, want := range map[string]string{"/media/:id/events": "sse", "/feed/latest": "heavy", "/videos/:id/comments": "heavy", "/auth/logout": "logout", "/users/me": "ordinary"} {
		if classify("GET", path) != want {
			t.Fatal(path)
		}
	}
	ch := make(chan struct{}, 1)
	if !take(ch) || take(ch) {
		t.Fatal("budget")
	}
}
