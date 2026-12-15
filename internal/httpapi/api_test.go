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
	h := New("127.0.0.1:0", &user.Service{}, auth.NewSessions(nil, time.Minute, time.Hour), monitor.New())
	for _, tc := range []struct {
		method, path, body, mediaType string
		status                        int
		code                          string
	}{
		{"POST", "/auth/register", `{}`, "text/plain", 415, "expected_json"},
		{"POST", "/auth/register", `{"username":"帧潮","password":"abcd1234","id":"42"}`, "application/json", 400, "invalid_json"},
		{"POST", "/auth/register", `{} {}`, "application/json", 400, "invalid_json"},
		{"POST", "/auth/register", `{"username":"帧潮","password":"abc"}`, "application/json; charset=utf-8", 400, "invalid_password"},
		{"POST", "/auth/login", `{"username":"admin"}`, "application/json", 400, "missing_credentials"},
		{"POST", "/auth/logout", "", "", 401, "invalid_session"},
		{"GET", "/users/me", "", "", 401, "invalid_session"},
		{"PATCH", "/users/me/username", `{"username":"abc"}`, "application/json", 401, "invalid_session"},
	} {
		t.Run(tc.path+"/"+tc.code, func(t *testing.T) {
			r := ut.PerformRequest(h.Engine, tc.method, "/api/v1"+tc.path,
				&ut.Body{Body: strings.NewReader(tc.body), Len: len(tc.body)},
				ut.Header{Key: "Content-Type", Value: tc.mediaType})
			if r.Header().Get("X-Request-ID") == "" {
				t.Fatal("missing request ID")
			}
			var resp struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(r.Body.Bytes(), &resp); err != nil || r.Code != tc.status || resp.Error != tc.code {
				t.Fatalf("got %d %s, want %d %s", r.Code, r.Body.String(), tc.status, tc.code)
			}
		})
	}
}
