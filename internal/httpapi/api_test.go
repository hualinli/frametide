package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/common/ut"

	"frametide/internal/auth"
	"frametide/internal/platform/monitor"
	"frametide/internal/user"
)

func TestRequestsRejectedBeforeAccessingStorage(t *testing.T) {
	h := New("127.0.0.1:0", &user.Service{}, auth.NewSessions(nil, time.Minute, time.Hour), monitor.New(), nil)
	for _, tc := range []struct {
		method, path, body, mediaType string
		status                        int
		code                          int
	}{
		{"GET", "/unknown", "", "", 404, 10005},
		{"GET", "/auth/login", "", "", 405, 10006},
		{"POST", "/auth/register", `{}`, "text/plain", 415, 10002},
		{"POST", "/auth/register", `{"username":"帧潮","password":"abcd1234","id":"42"}`, "application/json", 400, 10001},
		{"POST", "/auth/register", `{} {}`, "application/json", 400, 10001},
		{"POST", "/auth/register", `{"username":"帧潮","password":"abc"}`, "application/json; charset=utf-8", 400, 11002},
		{"POST", "/auth/login", `{"username":"admin"}`, "application/json", 400, 11004},
		{"POST", "/auth/logout", "", "", 401, 11006},
		{"GET", "/users/me", "", "", 401, 11006},
		{"PATCH", "/users/me/username", `{"username":"abc"}`, "application/json", 401, 11006},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			r := ut.PerformRequest(h.Engine, tc.method, "/api/v1"+tc.path,
				&ut.Body{Body: strings.NewReader(tc.body), Len: len(tc.body)},
				ut.Header{Key: "Content-Type", Value: tc.mediaType})
			if r.Header().Get("X-Request-ID") == "" {
				t.Fatal("missing request ID")
			}
			var resp struct {
				Code    int             `json:"code"`
				Message string          `json:"message"`
				Data    json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(r.Body.Bytes(), &resp); err != nil || r.Code != tc.status || resp.Code != tc.code || resp.Message == "" || string(resp.Data) != "null" {
				t.Fatalf("got %d %s, want %d %d", r.Code, r.Body.String(), tc.status, tc.code)
			}
		})
	}
}
