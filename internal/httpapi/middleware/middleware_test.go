package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/google/uuid"

	"frametide/internal/auth"
	"frametide/internal/platform/monitor"
)

type resolver struct{ calls int }

func (s *resolver) Resolve(_ context.Context, token string) (int64, error) {
	s.calls++
	switch token {
	case "private-token":
		return 9007199254740993, nil
	case "unavailable":
		return 0, errors.New("connection failed")
	default:
		return 0, auth.ErrInvalidSession
	}
}

func TestSessionAndHTTPMetrics(t *testing.T) {
	m := monitor.New()
	h := server.New()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	h.Use(RequestID(), AccessLog(logger), ObserveHTTP(m), Recovery(logger), Timeout(5*time.Second))
	ids := make(map[string]bool)
	var handlerCtx context.Context
	r := new(resolver)
	handled := 0
	h.GET("/protected/:id", RequireSession(r, m), func(ctx context.Context, c *app.RequestContext) {
		handled++
		handlerCtx = ctx
		if _, ok := ctx.Deadline(); !ok {
			t.Error("no request deadline")
		}
		if GetRequestID(ctx) == "" || GetRequestID(ctx) != c.Response.Header.Get(requestIDHeader) {
			t.Error("missing or mismatched request ID")
		}
		if UserID(c) != 9007199254740993 {
			t.Error("lost user ID")
		}
		c.Status(204)
	})
	h.GET("/panic", func(_ context.Context, c *app.RequestContext) {
		c.Header("Set-Cookie", "partial-header")
		c.String(200, "partial-response")
		panic(string(c.GetHeader("Authorization")))
	})
	for _, req := range []struct {
		path, header string
		status       int
	}{
		{"/protected/one-secret?name=alice", "bearer private-token", 204},
		{"/protected/two-secret", "", 401},
		{"/protected/three-secret", "Bearer unavailable", 503},
		{"/missing-secret", "", 404},
		{"/panic", "panic-secret", 500},
	} {
		w := ut.PerformRequest(h.Engine, "GET", req.path, nil, ut.Header{Key: "Authorization", Value: req.header},
			ut.Header{Key: requestIDHeader, Value: "untrusted-client-id"})
		id := w.Header().Get(requestIDHeader)
		if parsed, err := uuid.Parse(id); err != nil || parsed.Version() != 4 || ids[id] {
			t.Fatalf("invalid or reused request ID: %q", id)
		}
		ids[id] = true
		if req.status == 401 || req.status == 503 {
			var failure struct {
				Code int
				Data json.RawMessage
			}
			want := map[int]int{401: 11006, 503: 10004}[req.status]
			if json.Unmarshal(w.Body.Bytes(), &failure) != nil || failure.Code != want || string(failure.Data) != "null" {
				t.Fatalf("unexpected auth error: %s", w.Body.String())
			}
		}
		if req.status == 500 {
			if w.Body.String() != `{"code":10000,"message":"服务器内部错误，请稍后重试。","data":null}` || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("unexpected panic response: %s", w.Body.String())
			}
		}
		checkLogs(t, logs.Bytes(), id, req.status)
		logs.Reset()
		if w.Code != req.status {
			t.Fatalf("%s returned %d", req.path, w.Code)
		}
	}
	if handlerCtx == nil || !errors.Is(handlerCtx.Err(), context.Canceled) {
		t.Error("request context was not canceled")
	}
	if handled != 1 || r.calls != 3 {
		t.Fatalf("handler=%d, session reads=%d", handled, r.calls)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for id := range ids {
		if strings.Contains(body, id) {
			t.Error("request ID leaked into metrics")
		}
	}
	for _, line := range []string{
		`frametide_http_requests_in_flight 0`,
		`frametide_http_requests_total{method="GET",route="/protected/:id",status="401"} 1`,
		`frametide_http_requests_total{method="GET",route="/protected/:id",status="503"} 1`,
		`frametide_http_requests_total{method="GET",route="/panic",status="500"} 1`,
		`frametide_http_requests_total{method="GET",route="unmatched",status="404"} 1`,
		`frametide_http_request_duration_seconds_count{method="GET",route="/protected/:id"} 3`,
		`frametide_session_resolve_duration_seconds_count{result="ok"} 1`,
		`frametide_session_resolve_duration_seconds_count{result="invalid"} 1`,
		`frametide_session_resolve_duration_seconds_count{result="error"} 1`,
	} {
		if !strings.Contains(body, line+"\n") {
			t.Errorf("missing metric: %s", line)
		}
	}
	for _, secret := range []string{"-secret", "alice", "private-token", "9007199254740993", "connection failed"} {
		if strings.Contains(body, secret) {
			t.Errorf("leaked label %q", secret)
		}
	}
	rec = httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/debug/pprof/", nil))
	if rec.Code != 404 {
		t.Error("profiling routes exposed on metrics port")
	}
}

func checkLogs(t *testing.T, logs []byte, id string, status int) {
	t.Helper()
	for _, sensitive := range []string{"untrusted-client-id", "one-secret", "name=alice", "missing-secret", "private-token", "panic-secret"} {
		if bytes.Contains(logs, []byte(sensitive)) {
			t.Errorf("leaked request data %q in logs", sensitive)
		}
	}
	access, panics := 0, 0
	for _, line := range bytes.Split(bytes.TrimSpace(logs), []byte("\n")) {
		var record struct {
			ID     string `json:"request_id"`
			Msg    string
			Stack  string
			Status int
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record.ID != id {
			t.Errorf("log id %s, response id %s", record.ID, id)
		}
		switch record.Msg {
		case "http request":
			access++
			if record.Status != status {
				t.Errorf("logged status %d, want %d", record.Status, status)
			}
		case "http panic":
			panics++
			if record.Stack == "" {
				t.Error("no panic stack")
			}
		}
	}
	if access != 1 || panics != 0 && status != 500 || status == 500 && panics != 1 {
		t.Errorf("unexpected log counts: access %d, panic %d", access, panics)
	}
}
